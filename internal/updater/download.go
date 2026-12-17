package updater

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"
)

const (
	defaultStallTimeout = 30 * time.Second
	maxMetadataBytes    = 2 << 20 // 2 MiB for checksums / sig files
)

// ProgressUpdate reports streaming download progress.
type ProgressUpdate struct {
	BytesDownloaded  int64
	BytesTotal       int64
	Percent          int
	SpeedBytesPerSec int64
}

// DownloadOptions configures a file download.
type DownloadOptions struct {
	Client          *http.Client
	FallbackClient  *http.Client // optional direct client when custom proxy fails before receiving bytes
	UserAgent       string
	AllowCustomHost bool
	StallTimeout    time.Duration
	ExpectedSize    int64
	OnProgress      func(ProgressUpdate)
	OnPhase         func(Phase)
}

// FetchSmallText downloads a small text asset (such as checksums.sha256 or checksums.sha256.sig)
// enforcing URL validation and strict redirect host checks.
func FetchSmallText(ctx context.Context, rawURL string, opts DownloadOptions) (string, int, error) {
	if err := ValidateDownloadURL(rawURL, opts.AllowCustomHost); err != nil {
		return "", 0, err
	}
	client := cloneDownloadClient(opts.Client, opts.AllowCustomHost, 20*time.Second)
	resp, err := doValidatedGet(ctx, client, rawURL, opts.UserAgent)
	if err != nil && opts.FallbackClient != nil && ctx.Err() == nil {
		fb := cloneDownloadClient(opts.FallbackClient, opts.AllowCustomHost, 20*time.Second)
		resp, err = doValidatedGet(ctx, fb, rawURL, opts.UserAgent)
	}
	if err != nil {
		return "", 0, err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		return "", resp.StatusCode, fmt.Errorf("HTTP %d fetching %s", resp.StatusCode, rawURL)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxMetadataBytes))
	if err != nil {
		return "", resp.StatusCode, err
	}
	return string(data), resp.StatusCode, nil
}

// DownloadFile streams rawURL to destPath with redirect validation, stall detection,
// and throttled progress callbacks.
func DownloadFile(ctx context.Context, rawURL, destPath string, opts DownloadOptions) (int64, error) {
	if err := ValidateDownloadURL(rawURL, opts.AllowCustomHost); err != nil {
		return 0, err
	}
	stallTimeout := opts.StallTimeout
	if stallTimeout <= 0 {
		stallTimeout = defaultStallTimeout
	}

	// Never impose a fixed total Timeout on large binary downloads; rely on ctx + stall timer instead.
	client := cloneDownloadClient(opts.Client, opts.AllowCustomHost, 0)
	resp, err := doValidatedGet(ctx, client, rawURL, opts.UserAgent)
	if err != nil && opts.FallbackClient != nil && ctx.Err() == nil {
		fb := cloneDownloadClient(opts.FallbackClient, opts.AllowCustomHost, 0)
		resp, err = doValidatedGet(ctx, fb, rawURL, opts.UserAgent)
	}
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		return 0, fmt.Errorf("download server returned HTTP %d", resp.StatusCode)
	}

	total := resp.ContentLength
	if total <= 0 && opts.ExpectedSize > 0 {
		total = opts.ExpectedSize
	}
	if total > maxDownloadBytes {
		return 0, fmt.Errorf("update asset size (%d bytes) exceeds safety limit", total)
	}

	out, err := os.OpenFile(destPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return 0, fmt.Errorf("create staged download file: %w", err)
	}
	cleanup := true
	defer func() {
		_ = out.Close()
		if cleanup {
			_ = os.Remove(destPath)
		}
	}()

	reader := newStallReader(ctx, resp.Body, stallTimeout)
	defer reader.Close()

	buf := make([]byte, 32*1024)
	var downloaded int64
	startedAt := time.Now()
	lastReport := startedAt

	emitProgress := func(force bool) {
		if opts.OnProgress == nil {
			return
		}
		now := time.Now()
		if !force && now.Sub(lastReport) < 100*time.Millisecond {
			return
		}
		lastReport = now
		pct := 0
		if total > 0 {
			pct = int(downloaded * 100 / total)
			if pct > 100 {
				pct = 100
			}
			if pct < 0 {
				pct = 0
			}
		}
		elapsed := now.Sub(startedAt).Seconds()
		var speed int64
		if elapsed > 0.05 {
			speed = int64(float64(downloaded) / elapsed)
		}
		opts.OnProgress(ProgressUpdate{
			BytesDownloaded:  downloaded,
			BytesTotal:       total,
			Percent:          pct,
			SpeedBytesPerSec: speed,
		})
	}

	emitProgress(true)

	for {
		n, readErr := reader.Read(buf)
		if n > 0 {
			downloaded += int64(n)
			if downloaded > maxDownloadBytes {
				return downloaded, fmt.Errorf("download exceeded safety limit (%d bytes)", maxDownloadBytes)
			}
			if _, wErr := out.Write(buf[:n]); wErr != nil {
				return downloaded, fmt.Errorf("write staged download: %w", wErr)
			}
			emitProgress(false)
		}
		if readErr != nil {
			if errors.Is(readErr, io.EOF) {
				break
			}
			return downloaded, readErr
		}
	}

	if downloaded == 0 {
		return 0, errors.New("downloaded update file is empty")
	}
	if resp.ContentLength > 0 && downloaded != resp.ContentLength {
		return downloaded, fmt.Errorf("incomplete download: received %d of %d bytes", downloaded, resp.ContentLength)
	}
	if err := out.Sync(); err != nil {
		return downloaded, fmt.Errorf("sync staged download: %w", err)
	}
	if err := out.Close(); err != nil {
		return downloaded, fmt.Errorf("close staged download: %w", err)
	}

	if total <= 0 {
		total = downloaded
	}
	emitProgress(true)
	cleanup = false
	return downloaded, nil
}

func cloneDownloadClient(base *http.Client, allowCustomHost bool, timeout time.Duration) *http.Client {
	var c http.Client
	if base != nil {
		c = *base
	}
	c.Timeout = timeout
	c.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if len(via) >= 10 {
			return errors.New("stopped after 10 redirects")
		}
		if err := ValidateDownloadURL(req.URL.String(), allowCustomHost); err != nil {
			return err
		}
		return nil
	}
	return &c
}

func doValidatedGet(ctx context.Context, client *http.Client, rawURL, userAgent string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, err
	}
	ua := strings.TrimSpace(userAgent)
	if ua == "" {
		ua = "OpenLapwing-Updater"
	}
	req.Header.Set("User-Agent", ua)
	return client.Do(req)
}

type stallReader struct {
	ctx     context.Context
	rc      io.ReadCloser
	timeout time.Duration
	timer   *time.Timer
	mu      sync.Mutex
	stalled bool
	closed  bool
	stopCh  chan struct{}
}

func newStallReader(ctx context.Context, rc io.ReadCloser, timeout time.Duration) *stallReader {
	sr := &stallReader{
		ctx:     ctx,
		rc:      rc,
		timeout: timeout,
		stopCh:  make(chan struct{}),
	}
	sr.timer = time.AfterFunc(timeout, func() {
		sr.mu.Lock()
		if !sr.closed {
			sr.stalled = true
			_ = sr.rc.Close()
		}
		sr.mu.Unlock()
	})
	go func() {
		select {
		case <-ctx.Done():
			sr.mu.Lock()
			if !sr.closed {
				_ = sr.rc.Close()
			}
			sr.mu.Unlock()
		case <-sr.stopCh:
		}
	}()
	return sr
}

func (sr *stallReader) Read(p []byte) (int, error) {
	n, err := sr.rc.Read(p)
	if n > 0 {
		sr.mu.Lock()
		if !sr.closed && sr.timer != nil {
			sr.timer.Reset(sr.timeout)
		}
		sr.mu.Unlock()
	}
	if err != nil {
		sr.mu.Lock()
		stalled := sr.stalled
		sr.mu.Unlock()
		if stalled {
			return n, fmt.Errorf("download stalled (no data received for %s)", sr.timeout)
		}
		if sr.ctx.Err() != nil {
			return n, sr.ctx.Err()
		}
	}
	return n, err
}

func (sr *stallReader) Close() {
	sr.mu.Lock()
	if !sr.closed {
		sr.closed = true
		if sr.timer != nil {
			sr.timer.Stop()
		}
		close(sr.stopCh)
	}
	sr.mu.Unlock()
}
