package adapter

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/open-free-llm-api/lapwing/internal/config"
	"github.com/open-free-llm-api/lapwing/internal/model"
)

const (
	MaxMediaDownloadBytes int64 = 128 << 20 // 128 MiB streaming cap
	MaxImageResponseBytes int64 = 64 << 20  // 64 MiB JSON response cap for multi-image b64
	MaxAudioBytes         int64 = 64 << 20  // 64 MiB audio buffer cap
)

// ImageGenerator creates images synchronously (or returns a Task when an upstream only supports async jobs).
type ImageGenerator interface {
	GenerateImages(ctx context.Context, client *http.Client, prov config.ProviderConfig, targetModel string, req model.ImageGenRequest) (*model.ImageGenResponse, error)
}

// AudioSynthesizer performs text-to-speech (TTS).
type AudioSynthesizer interface {
	GenerateSpeech(ctx context.Context, client *http.Client, prov config.ProviderConfig, targetModel string, req model.SpeechRequest) (*model.SpeechResponse, error)
}

// AudioTranscriber performs speech-to-text (STT).
type AudioTranscriber interface {
	TranscribeAudio(ctx context.Context, client *http.Client, prov config.ProviderConfig, targetModel string, req model.AudioTranscribeRequest) (*model.AudioTranscribeResponse, error)
}

// MusicGenerator creates music/audio clips synchronously or returns an async Task.
type MusicGenerator interface {
	GenerateMusic(ctx context.Context, client *http.Client, prov config.ProviderConfig, targetModel string, req model.MusicGenRequest) (*model.MusicGenResponse, error)
}

// EmbeddingGenerator computes text or multimodal vector embeddings (/v1/embeddings, :embedContent).
type EmbeddingGenerator interface {
	GenerateEmbeddings(ctx context.Context, client *http.Client, prov config.ProviderConfig, targetModel string, req model.EmbeddingRequest) (*model.EmbeddingResponse, error)
}

// DecisionEvaluator evaluates calibrated binary, choice, and rubric score decisions (/v1/decisions, /v1beta/decisions).
type DecisionEvaluator interface {
	EvaluateDecisions(ctx context.Context, client *http.Client, prov config.ProviderConfig, targetModel string, req model.DecisionRequest) (*model.DecisionResponse, error)
}

// MediaTaskAdapter submits, polls, and streams asynchronous media jobs (video, async music, async image).
type MediaTaskAdapter interface {
	CreateTask(ctx context.Context, client *http.Client, prov config.ProviderConfig, targetModel string, req model.MediaTaskRequest) (*model.MediaTask, error)
	GetTask(ctx context.Context, client *http.Client, prov config.ProviderConfig, task *model.MediaTask) (*model.MediaTask, error)
	FetchTaskContent(ctx context.Context, client *http.Client, prov config.ProviderConfig, task *model.MediaTask) (io.ReadCloser, string, error)
}

// MediaAdapter bundles optional multimodal capabilities for a provider type.
type MediaAdapter interface {
	ImageGenerator
	AudioSynthesizer
	AudioTranscriber
	MusicGenerator
	MediaTaskAdapter
}

// NewMediaRegistry returns multimodal adapters keyed by provider type.
func NewMediaRegistry() map[string]MediaAdapter {
	oai := &OpenAIMediaAdapter{}
	gemStudio := &GeminiMediaAdapter{isVertex: false}
	gemVertex := &GeminiMediaAdapter{isVertex: true}
	fal := &FalMediaAdapter{}
	kie := &KieMediaAdapter{}
	rep := &ReplicateMediaAdapter{}
	see := &SeeAPIMediaAdapter{}
	return map[string]MediaAdapter{
		"openai_compatible": oai,
		"openai_chat":       oai,
		"openai_responses":  oai,
		"openrouter":        oai,
		"nvidia":            oai,
		"google_ai_studio":  gemStudio,
		"ai_studio":         gemStudio,
		"gcp_vertex_ai":     gemVertex,
		"vertex_ai":         gemVertex,
		"gcp":               gemVertex,
		"fal":               fal,
		"fal_ai":            fal,
		"kie":               kie,
		"kie_ai":            kie,
		"replicate":         rep,
		"seeapi":            see,
		"see_api":           see,
	}
}

// IsMediaOnlyProviderType reports whether a provider type serves media APIs rather than chat completions.
func IsMediaOnlyProviderType(provType string) bool {
	switch strings.ToLower(strings.TrimSpace(provType)) {
	case "fal", "fal_ai", "kie", "kie_ai", "replicate":
		return true
	default:
		return false
	}
}

// ValidateSafeMediaURLString validates a raw HTTP(S) URL against SSRF rules.
func ValidateSafeMediaURLString(rawURL string) (*url.URL, error) {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return nil, fmt.Errorf("invalid media URL: %w", err)
	}
	if err := validateSafeMediaURL(u); err != nil {
		return nil, err
	}
	return u, nil
}

func isLoopbackHostname(host string) bool {
	h := strings.Trim(strings.ToLower(strings.TrimSpace(host)), "[]")
	if h == "localhost" || strings.HasSuffix(h, ".localhost") {
		return true
	}
	if ip := net.ParseIP(h); ip != nil {
		return ip.IsLoopback()
	}
	return false
}

func isCloudMetadataHost(host string) bool {
	h := strings.TrimRight(strings.Trim(strings.ToLower(strings.TrimSpace(host)), "[]"), ".")
	if h == "metadata.google.internal" || h == "metadata" || h == "instance-data" {
		return true
	}
	if ip := net.ParseIP(h); ip != nil {
		if ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() || ip.String() == "fd00:ec2::254" {
			return true
		}
	}
	return false
}

// NewSafeUpstreamHTTPClient clones baseClient with a bounded timeout and an SSRF-safe
// CheckRedirect policy that strips auth headers on cross-origin redirects, always blocks
// cloud-metadata endpoints, and blocks redirects into private/loopback networks whenever
// the initial upstream URL is non-loopback.
func NewSafeUpstreamHTTPClient(baseClient *http.Client, initialRawURL string) *http.Client {
	cp := http.Client{Timeout: 2 * time.Minute}
	if baseClient != nil {
		cp = *baseClient
		if cp.Timeout <= 0 {
			cp.Timeout = 2 * time.Minute
		}
	}
	origURL, _ := url.Parse(strings.TrimSpace(initialRawURL))
	origLoopback := origURL != nil && isLoopbackHostname(origURL.Hostname())
	cp.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if len(via) >= 5 {
			return errors.New("too many redirects")
		}
		if req.URL == nil || (req.URL.Scheme != "http" && req.URL.Scheme != "https") {
			return errors.New("blocked non-http redirect")
		}
		if isCloudMetadataHost(req.URL.Hostname()) {
			return errors.New("blocked redirect to cloud metadata endpoint")
		}
		if !origLoopback {
			if err := validateSafeMediaURL(req.URL); err != nil {
				return err
			}
			if dnsErr := checkHostDNSNotInternal(req.Context(), req.URL.Hostname()); dnsErr != nil && strings.HasPrefix(dnsErr.Error(), "blocked ") {
				return dnsErr
			}
		}
		if len(via) > 0 && via[0].URL != nil {
			orig := via[0].URL
			if !strings.EqualFold(req.URL.Scheme, orig.Scheme) || !strings.EqualFold(req.URL.Host, orig.Host) {
				req.Header.Del("Authorization")
				req.Header.Del("x-goog-api-key")
				req.Header.Del("x-api-key")
				req.Header.Del("X-Goog-User-Project")
			}
		}
		return nil
	}
	return &cp
}

// OpenSafeMediaStream fetches a remote HTTP(S) media URL with SSRF protections, returning a bounded ReadCloser.
func OpenSafeMediaStream(ctx context.Context, baseClient *http.Client, rawURL string, maxBytes int64, extraHeaders map[string]string) (io.ReadCloser, string, error) {
	if maxBytes <= 0 {
		maxBytes = MaxMediaDownloadBytes
	}
	parsedURL, err := ValidateSafeMediaURLString(rawURL)
	if err != nil {
		return nil, "", err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, parsedURL.String(), nil)
	if err != nil {
		return nil, "", err
	}
	for k, v := range extraHeaders {
		if strings.TrimSpace(k) != "" && strings.TrimSpace(v) != "" {
			req.Header.Set(k, v)
		}
	}

	var tr *http.Transport
	var customRT http.RoundTripper
	if baseClient != nil && baseClient.Transport != nil {
		if dt, ok := baseClient.Transport.(*config.DynamicTransport); ok {
			if curTr := dt.Current(); curTr != nil {
				tr = curTr.Clone()
			}
		} else if sharedTr, ok := baseClient.Transport.(*http.Transport); ok {
			tr = sharedTr.Clone()
		} else {
			customRT = baseClient.Transport
		}
	}
	if tr == nil && customRT == nil {
		if shared := mediaHTTPClient.Load(); shared != nil && shared.Transport != nil {
			if dt, ok := shared.Transport.(*config.DynamicTransport); ok {
				if curTr := dt.Current(); curTr != nil {
					tr = curTr.Clone()
				}
			} else if sharedTr, ok := shared.Transport.(*http.Transport); ok {
				tr = sharedTr.Clone()
			} else {
				customRT = shared.Transport
			}
		}
	}
	if tr == nil && customRT == nil {
		tr = &http.Transport{Proxy: http.ProxyFromEnvironment}
	}

	usesProxy := false
	if tr != nil && tr.Proxy != nil {
		if pURL, pErr := tr.Proxy(req); pErr == nil && pURL != nil {
			usesProxy = true
		}
	}

	if customRT != nil || usesProxy {
		if dnsErr := checkHostDNSNotInternal(ctx, parsedURL.Hostname()); dnsErr != nil && strings.HasPrefix(dnsErr.Error(), "blocked ") {
			return nil, "", dnsErr
		}
	} else if tr != nil {
		tr.DialContext = newSafeMediaDialContext(&net.Dialer{Timeout: 10 * time.Second})
	}

	var activeRT http.RoundTripper = tr
	if customRT != nil {
		activeRT = customRT
	}

	client := &http.Client{
		Transport: activeRT,
		Timeout:   2 * time.Minute,
		CheckRedirect: func(redirectReq *http.Request, via []*http.Request) error {
			if len(via) >= 5 {
				return errors.New("too many redirects")
			}
			if err := validateSafeMediaURL(redirectReq.URL); err != nil {
				return err
			}
			// Never leak auth or extra headers across origins or on scheme downgrade during redirect.
			if !strings.EqualFold(redirectReq.URL.Host, parsedURL.Host) || !strings.EqualFold(redirectReq.URL.Scheme, parsedURL.Scheme) {
				redirectReq.Header.Del("Authorization")
				redirectReq.Header.Del("x-goog-api-key")
				redirectReq.Header.Del("x-api-key")
				for k := range extraHeaders {
					redirectReq.Header.Del(k)
				}
			}
			if usesProxy && tr != nil && tr.Proxy != nil {
				if pURL, pErr := tr.Proxy(redirectReq); pErr != nil || pURL == nil {
					return errors.New("blocked redirect bypassing media proxy")
				}
			}
			if customRT != nil || usesProxy {
				if dnsErr := checkHostDNSNotInternal(redirectReq.Context(), redirectReq.URL.Hostname()); dnsErr != nil && strings.HasPrefix(dnsErr.Error(), "blocked ") {
					return dnsErr
				}
			}
			return nil
		},
	}

	resp, err := client.Do(req)
	if err != nil {
		if tr != nil {
			tr.CloseIdleConnections()
		}
		return nil, "", err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		errBody := readUpstreamErrorBody(resp.Body)
		_ = resp.Body.Close()
		if tr != nil {
			tr.CloseIdleConnections()
		}
		return nil, "", newUpstreamHTTPError(resp, "media download returned HTTP %d: %s", resp.StatusCode, errBody)
	}

	ct := strings.TrimSpace(strings.Split(resp.Header.Get("Content-Type"), ";")[0])
	if ct == "" || strings.EqualFold(ct, "application/octet-stream") {
		ct = inferMimeTypeFromURI(rawURL, "application/octet-stream")
	}
	return &boundedReadCloser{
		rc:    resp.Body,
		limit: maxBytes,
		onClose: func() {
			if tr != nil {
				tr.CloseIdleConnections()
			}
		},
	}, ct, nil
}

type boundedReadCloser struct {
	rc      io.ReadCloser
	read    int64
	limit   int64
	onClose func()
}

func (b *boundedReadCloser) Read(p []byte) (int, error) {
	n, err := b.rc.Read(p)
	b.read += int64(n)
	if b.read > b.limit {
		return 0, fmt.Errorf("media stream exceeds max size (%d bytes)", b.limit)
	}
	return n, err
}

func (b *boundedReadCloser) Close() error {
	err := b.rc.Close()
	if b.onClose != nil {
		b.onClose()
	}
	return err
}

// FetchSafeMediaBytes downloads a remote media URL into memory up to maxBytes.
func FetchSafeMediaBytes(ctx context.Context, client *http.Client, rawURL string, maxBytes int64, extraHeaders map[string]string) ([]byte, string, error) {
	rc, ct, err := OpenSafeMediaStream(ctx, client, rawURL, maxBytes, extraHeaders)
	if err != nil {
		return nil, "", err
	}
	defer rc.Close()
	data, err := io.ReadAll(rc)
	if err != nil {
		return nil, "", err
	}
	return data, ct, nil
}

// AudioFormatToContentType maps OpenAI audio response_format names to MIME types.
func AudioFormatToContentType(format string) string {
	switch strings.ToLower(strings.TrimSpace(format)) {
	case "mp3", "mpeg":
		return "audio/mpeg"
	case "wav", "wave":
		return "audio/wav"
	case "opus", "ogg":
		return "audio/ogg"
	case "aac":
		return "audio/aac"
	case "flac":
		return "audio/flac"
	case "pcm":
		return "audio/pcm"
	default:
		return "audio/mpeg"
	}
}

// WrapPCMAsWAV wraps raw little-endian linear PCM bytes into a RIFF/WAVE container.
func WrapPCMAsWAV(pcm []byte, sampleRate, numChannels, bitsPerSample int) []byte {
	if sampleRate <= 0 {
		sampleRate = 24000
	}
	if numChannels <= 0 {
		numChannels = 1
	}
	if bitsPerSample <= 0 {
		bitsPerSample = 16
	}
	blockAlign := numChannels * bitsPerSample / 8
	byteRate := sampleRate * blockAlign
	dataLen := uint32(len(pcm))

	out := make([]byte, 44+len(pcm))
	copy(out[0:4], "RIFF")
	binary.LittleEndian.PutUint32(out[4:8], 36+dataLen)
	copy(out[8:12], "WAVE")
	copy(out[12:16], "fmt ")
	binary.LittleEndian.PutUint32(out[16:20], 16) // PCM chunk size
	binary.LittleEndian.PutUint16(out[20:22], 1)  // AudioFormat = PCM
	binary.LittleEndian.PutUint16(out[22:24], uint16(numChannels))
	binary.LittleEndian.PutUint32(out[24:28], uint32(sampleRate))
	binary.LittleEndian.PutUint32(out[28:32], uint32(byteRate))
	binary.LittleEndian.PutUint16(out[32:34], uint16(blockAlign))
	binary.LittleEndian.PutUint16(out[34:36], uint16(bitsPerSample))
	copy(out[36:40], "data")
	binary.LittleEndian.PutUint32(out[40:44], dataLen)
	copy(out[44:], pcm)
	return out
}

func parsePCMRate(mimeType string) int {
	lower := strings.ToLower(mimeType)
	for _, part := range strings.Split(lower, ";") {
		part = strings.TrimSpace(part)
		if strings.HasPrefix(part, "rate=") {
			if n, err := strconv.Atoi(strings.TrimPrefix(part, "rate=")); err == nil && n >= 8000 && n <= 192000 {
				return n
			}
		}
	}
	return 24000
}
