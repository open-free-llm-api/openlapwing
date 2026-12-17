package updater

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"
)

const (
	// WaitPIDEnvVar carries the predecessor PID across an in-app update restart so
	// the new process can wait briefly for the old process to release locks & ports.
	WaitPIDEnvVar = "LAPWING_WAIT_PID"

	// UpgradedFromEnvVar carries the previous version string across an in-app
	// update restart so the new version can display an upgrade confirmation toast.
	UpgradedFromEnvVar = "LAPWING_UPGRADED_FROM"

	stagingDirName = ".lapwing-update-staging"
	retiredDirName = ".lapwing-retired"
)

// Phase represents the lifecycle state of a desktop self-update operation.
type Phase string

const (
	PhaseIdle        Phase = "idle"
	PhaseDownloading Phase = "downloading"
	PhaseVerifying   Phase = "verifying"
	PhasePreparing   Phase = "preparing"
	PhaseReady       Phase = "ready"
	PhaseApplying    Phase = "applying"
	PhaseRestarting  Phase = "restarting"
	PhaseError       Phase = "error"
)

// Status is returned by GET /api/update/status.
type Status struct {
	Phase             Phase  `json:"phase"`
	TargetVersion     string `json:"target_version,omitempty"`
	AssetName         string `json:"asset_name,omitempty"`
	BytesDownloaded   int64  `json:"bytes_downloaded,omitempty"`
	BytesTotal        int64  `json:"bytes_total,omitempty"`
	Percent           int    `json:"percent"`
	SpeedBytesPerSec  int64  `json:"speed_bytes_per_sec,omitempty"`
	Error             string `json:"error,omitempty"`
	Supported         bool   `json:"supported"`
	UnsupportedReason string `json:"unsupported_reason,omitempty"`
	UnsupportedDetail string `json:"unsupported_detail,omitempty"`
}

// ReleaseTarget identifies the exact release files to download and verify.
type ReleaseTarget struct {
	Version         string
	AssetName       string
	AssetURL        string
	AssetSize       int64
	ChecksumsURL    string
	SignatureURL    string
	AllowCustomHost bool
	SigningPubKey   string // defaults to ReleaseSigningPubKey when empty
}

// Manager coordinates single-flight download, verification, staging, DB backup,
// atomic replacement, and restart handoff for the desktop app.
type Manager struct {
	mu           sync.Mutex
	runID        uint64 // monotonically incremented on every StartDownload/Cancel to isolate stale goroutines
	status       Status
	support      SupportInfo
	stagedPath   string
	stageDir     string
	targetVer    string
	cancelDL     context.CancelFunc
	currentVer   string
	dbProvider   func() (*sql.DB, string)
	onRestart    func()
	skipRelaunch bool // test hook to verify Apply without spawning a subprocess
}

// NewManager initializes a Manager with detected support info.
func NewManager(currentVersion string, support SupportInfo) *Manager {
	return &Manager{
		currentVer: currentVersion,
		support:    support,
		status: Status{
			Phase:             PhaseIdle,
			Supported:         support.Supported,
			UnsupportedReason: support.Reason,
			UnsupportedDetail: support.Detail,
		},
	}
}

// SetSupport updates detected support info (e.g., when AppMode is set after NewServer).
func (m *Manager) SetSupport(support SupportInfo) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.support = support
	m.status.Supported = support.Supported
	m.status.UnsupportedReason = support.Reason
	m.status.UnsupportedDetail = support.Detail
}

// SetDBProvider supplies the active SQLite handle & path for pre-update snapshot backup.
func (m *Manager) SetDBProvider(fn func() (*sql.DB, string)) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.dbProvider = fn
}

// SetOnRestart registers the callback invoked after binary replacement + relaunch
// so the current desktop process shuts down cleanly without restoring agent configs.
func (m *Manager) SetOnRestart(fn func()) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.onRestart = fn
}

// Support returns the current SupportInfo snapshot.
func (m *Manager) Support() SupportInfo {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.support
}

// Status returns a snapshot of the current update progress state.
func (m *Manager) Status() Status {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.status
}

// StartDownload begins downloading, verifying, and staging target asynchronously.
// Calling StartDownload while the same version is already downloading or ready is idempotent.
func (m *Manager) StartDownload(target ReleaseTarget, primaryClient, fallbackClient *http.Client) (Status, error) {
	m.mu.Lock()
	if !m.support.Supported {
		st := m.status
		reason := m.support.Reason
		m.mu.Unlock()
		return st, fmt.Errorf("in-app self-update is not supported (%s)", reason)
	}
	if m.status.Phase == PhaseApplying || m.status.Phase == PhaseRestarting {
		st := m.status
		m.mu.Unlock()
		return st, errors.New("update is already being applied")
	}
	targetVer := strings.TrimPrefix(strings.TrimSpace(target.Version), "v")
	if targetVer == "" || strings.TrimSpace(target.AssetURL) == "" || strings.TrimSpace(target.AssetName) == "" {
		st := m.status
		m.mu.Unlock()
		return st, errors.New("incomplete release target metadata")
	}
	if strings.TrimSpace(target.ChecksumsURL) == "" {
		st := m.status
		m.mu.Unlock()
		return st, errors.New("release is missing checksums.sha256 for integrity verification")
	}
	if (m.status.Phase == PhaseDownloading || m.status.Phase == PhaseVerifying || m.status.Phase == PhasePreparing || m.status.Phase == PhaseReady) &&
		m.targetVer == targetVer {
		if m.status.Phase == PhaseReady && m.stagedPath != "" {
			if _, err := os.Stat(m.stagedPath); err == nil {
				st := m.status
				m.mu.Unlock()
				return st, nil
			}
		} else if m.status.Phase != PhaseReady {
			st := m.status
			m.mu.Unlock()
			return st, nil
		}
	}

	// Cancel any prior download and advance runID so stale goroutines cannot touch new state.
	if m.cancelDL != nil {
		m.cancelDL()
		m.cancelDL = nil
	}
	if m.stageDir != "" {
		_ = os.RemoveAll(m.stageDir)
		m.stageDir = ""
		m.stagedPath = ""
	}

	m.runID++
	runID := m.runID
	dlCtx, cancel := context.WithCancel(context.Background())
	m.cancelDL = cancel
	m.targetVer = targetVer
	support := m.support
	m.status = Status{
		Phase:             PhaseDownloading,
		TargetVersion:     targetVer,
		AssetName:         target.AssetName,
		BytesTotal:        target.AssetSize,
		Percent:           0,
		Supported:         support.Supported,
		UnsupportedReason: support.Reason,
		UnsupportedDetail: support.Detail,
	}
	st := m.status
	m.mu.Unlock()

	go m.runDownloadPipeline(dlCtx, runID, target, support, primaryClient, fallbackClient)
	return st, nil
}

func (m *Manager) runDownloadPipeline(ctx context.Context, runID uint64, target ReleaseTarget, support SupportInfo, primaryClient, fallbackClient *http.Client) {
	defer func() {
		m.mu.Lock()
		if m.runID == runID {
			m.cancelDL = nil
		}
		m.mu.Unlock()
	}()

	fail := func(err error) {
		m.mu.Lock()
		defer m.mu.Unlock()
		if m.runID != runID {
			return
		}
		if errors.Is(err, context.Canceled) {
			if m.status.Phase != PhaseIdle {
				m.status = Status{
					Phase:             PhaseIdle,
					Supported:         m.support.Supported,
					UnsupportedReason: m.support.Reason,
					UnsupportedDetail: m.support.Detail,
				}
			}
			return
		}
		log.Printf("[Updater] update download/prepare failed: %v", err)
		m.status.Phase = PhaseError
		m.status.Error = err.Error()
		m.status.SpeedBytesPerSec = 0
	}

	// Allocate a unique staging directory inside the target's parent directory so:
	//  1. Final swap stays on the same volume (atomic rename / RENAME_SWAP).
	//  2. Rapid cancel -> retry cannot have a winding-down goroutine delete the new attempt's files.
	parentDir := filepath.Dir(support.TargetPath)
	stageDir, err := os.MkdirTemp(parentDir, stagingDirName+"-*")
	if err != nil {
		fail(fmt.Errorf("prepare staging directory: %w", err))
		return
	}
	cleanupStage := true
	defer func() {
		if cleanupStage {
			_ = os.RemoveAll(stageDir)
		}
	}()

	dlOpts := DownloadOptions{
		Client:          primaryClient,
		FallbackClient:  fallbackClient,
		UserAgent:       "OpenLapwing/" + m.currentVer,
		AllowCustomHost: target.AllowCustomHost,
		ExpectedSize:    target.AssetSize,
		OnProgress: func(p ProgressUpdate) {
			m.mu.Lock()
			if m.runID == runID && m.status.Phase == PhaseDownloading {
				m.status.BytesDownloaded = p.BytesDownloaded
				m.status.BytesTotal = p.BytesTotal
				m.status.Percent = p.Percent
				m.status.SpeedBytesPerSec = p.SpeedBytesPerSec
			}
			m.mu.Unlock()
		},
	}

	// 1. Download checksums.sha256 (and optional .sig) first so we fail fast on missing integrity files.
	checksumsText, _, err := FetchSmallText(ctx, target.ChecksumsURL, dlOpts)
	if err != nil {
		fail(fmt.Errorf("fetch checksums.sha256: %w", err))
		return
	}
	pubKey := strings.TrimSpace(target.SigningPubKey)
	if pubKey == "" {
		pubKey = strings.TrimSpace(ReleaseSigningPubKey)
	}
	if pubKey != "" {
		if strings.TrimSpace(target.SignatureURL) == "" {
			fail(fmt.Errorf("release %s is missing checksums.sha256.sig", target.Version))
			return
		}
		sigText, _, err := FetchSmallText(ctx, target.SignatureURL, dlOpts)
		if err != nil {
			fail(fmt.Errorf("fetch checksums.sha256.sig: %w", err))
			return
		}
		if err := VerifyChecksumsSignature(target.Version, checksumsText, sigText, pubKey); err != nil {
			fail(err)
			return
		}
	}
	checksums := ParseChecksums(checksumsText)
	expectedSHA, ok := checksums[target.AssetName]
	if !ok {
		fail(fmt.Errorf("checksums.sha256 does not contain entry for %s", target.AssetName))
		return
	}

	// 2. Stream download binary / zip archive.
	downloadPath := filepath.Join(stageDir, target.AssetName)
	downloadedBytes, err := DownloadFile(ctx, target.AssetURL, downloadPath, dlOpts)
	if err != nil {
		fail(err)
		return
	}

	// 3. Verify SHA-256 digest.
	m.mu.Lock()
	if m.runID != runID {
		m.mu.Unlock()
		return
	}
	m.status.Phase = PhaseVerifying
	m.status.BytesDownloaded = downloadedBytes
	if m.status.BytesTotal <= 0 {
		m.status.BytesTotal = downloadedBytes
	}
	m.status.Percent = 100
	m.status.SpeedBytesPerSec = 0
	m.mu.Unlock()

	if err := VerifyFileSHA256(downloadPath, expectedSHA); err != nil {
		fail(err)
		return
	}

	// 4. Prepare platform artifact (macOS ditto extract / Windows pre-flight trial / Unix pre-flight).
	m.mu.Lock()
	if m.runID != runID {
		m.mu.Unlock()
		return
	}
	m.status.Phase = PhasePreparing
	m.mu.Unlock()

	stagedFinal := downloadPath
	if support.IsBundle {
		stagedFinal, err = extractMacAppZip(ctx, downloadPath, stageDir)
		if err != nil {
			fail(err)
			return
		}
	} else {
		if err := trialRunStagedBinary(ctx, downloadPath); err != nil {
			fail(err)
			return
		}
	}

	m.mu.Lock()
	if m.runID != runID {
		m.mu.Unlock()
		return
	}
	cleanupStage = false
	m.stagedPath = stagedFinal
	m.stageDir = stageDir
	m.status.Phase = PhaseReady
	m.status.Percent = 100
	m.status.Error = ""
	m.mu.Unlock()
	log.Printf("[Updater] OpenLapwing v%s downloaded, verified, and staged at %s", target.Version, stagedFinal)
}

// Cancel aborts an in-flight download or clears a staged/error state back to idle.
func (m *Manager) Cancel() Status {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.status.Phase == PhaseApplying || m.status.Phase == PhaseRestarting {
		return m.status
	}
	m.runID++
	if m.cancelDL != nil {
		m.cancelDL()
		m.cancelDL = nil
	}
	if m.stageDir != "" {
		_ = os.RemoveAll(m.stageDir)
		m.stageDir = ""
		m.stagedPath = ""
	}
	m.targetVer = ""
	m.status = Status{
		Phase:             PhaseIdle,
		Supported:         m.support.Supported,
		UnsupportedReason: m.support.Reason,
		UnsupportedDetail: m.support.Detail,
	}
	return m.status
}

// ApplyAndRestart backs up gateway.db, atomically replaces the installed app/binary,
// launches the new version, and schedules graceful shutdown of the current process.
func (m *Manager) ApplyAndRestart(ctx context.Context) (Status, error) {
	m.mu.Lock()
	if !m.support.Supported {
		st := m.status
		m.mu.Unlock()
		return st, fmt.Errorf("in-app self-update is not supported (%s)", m.support.Reason)
	}
	if m.status.Phase != PhaseReady || m.stagedPath == "" {
		st := m.status
		m.mu.Unlock()
		return st, errors.New("no verified update is ready to install")
	}
	if _, err := os.Stat(m.stagedPath); err != nil {
		m.status.Phase = PhaseError
		m.status.Error = "staged update file is no longer available; please download again"
		st := m.status
		m.mu.Unlock()
		return st, errors.New(m.status.Error)
	}
	m.status.Phase = PhaseApplying
	m.status.Error = ""
	support := m.support
	stagedPath := m.stagedPath
	stageDir := m.stageDir
	dbProvider := m.dbProvider
	onRestart := m.onRestart
	skipRelaunch := m.skipRelaunch
	currentVer := m.currentVer
	m.mu.Unlock()

	failApply := func(err error) (Status, error) {
		log.Printf("[Updater] apply failed: %v", err)
		m.mu.Lock()
		m.status.Phase = PhaseError
		m.status.Error = err.Error()
		st := m.status
		m.mu.Unlock()
		return st, err
	}

	// 1. Pre-update SQLite snapshot backup (0600).
	if dbProvider != nil {
		if db, dbPath := dbProvider(); db != nil && dbPath != "" {
			backupPath, err := BackupDatabaseBeforeUpdate(ctx, db, dbPath, currentVer)
			if err != nil {
				return failApply(fmt.Errorf("pre-update database backup failed: %w", err))
			}
			if backupPath != "" {
				log.Printf("[Updater] pre-update database backup saved to %s", backupPath)
			}
		}
	}

	// 2. Replace installed bundle or binary atomically.
	var oldAside string
	var err error
	if support.IsBundle {
		oldAside, err = swapMacAppBundle(stagedPath, support.TargetPath)
	} else {
		oldAside, err = swapBinary(stagedPath, support.TargetPath)
	}
	if err != nil {
		return failApply(err)
	}

	// 3. Launch updated application/binary; roll back immediately if launch fails.
	if !skipRelaunch {
		if support.IsBundle {
			if err := relaunchMacApp(support.TargetPath, os.Getpid(), currentVer); err != nil {
				if rbErr := rollbackMacAppBundle(oldAside, support.TargetPath); rbErr == nil {
					return failApply(fmt.Errorf("failed to launch updated app (previous version restored): %w", err))
				}
				return failApply(fmt.Errorf("update was installed, but automatic restart failed (%w) — please quit and reopen OpenLapwing", err))
			}
		} else {
			if err := relaunchBinary(support.TargetPath, oldAside, os.Getpid(), currentVer); err != nil {
				return failApply(err)
			}
		}
	}

	// Clean up staging container directory now that swap & relaunch succeeded.
	if stageDir != "" {
		_ = os.RemoveAll(stageDir)
	}

	m.mu.Lock()
	m.stagedPath = ""
	m.stageDir = ""
	m.status.Phase = PhaseRestarting
	m.status.Error = ""
	st := m.status
	m.mu.Unlock()

	// 4. Trigger graceful shutdown shortly after HTTP response flushes.
	if onRestart != nil {
		go func() {
			time.Sleep(150 * time.Millisecond)
			onRestart()
		}()
	}
	return st, nil
}

// WaitForPredecessorFromEnv waits up to maxWait for the previous OpenLapwing process
// named in LAPWING_WAIT_PID to exit cleanly after an in-app update restart, and
// returns the previous version from LAPWING_UPGRADED_FROM if present.
func WaitForPredecessorFromEnv(maxWait time.Duration) string {
	upgradedFrom := strings.TrimSpace(os.Getenv(UpgradedFromEnvVar))
	if upgradedFrom != "" {
		_ = os.Unsetenv(UpgradedFromEnvVar)
	}
	raw := strings.TrimSpace(os.Getenv(WaitPIDEnvVar))
	if raw == "" {
		return upgradedFrom
	}
	_ = os.Unsetenv(WaitPIDEnvVar)
	pid := parseWaitPID(raw)
	if pid <= 0 {
		return upgradedFrom
	}
	waitForPIDExit(pid, maxWait)
	return upgradedFrom
}

// CleanupOldArtifactsForSelf removes leftover staging directories, retired macOS bundles,
// and Windows .old executables left behind by a completed self-update.
func CleanupOldArtifactsForSelf(appMode string) {
	exe, err := ResolveExecutable()
	if err != nil || exe == "" {
		return
	}
	target := exe
	isBundle := false
	if runtime.GOOS == "darwin" && strings.EqualFold(appMode, "desktop") {
		if bundle := ResolveMacAppBundle(exe); bundle != "" {
			target = bundle
			isBundle = true
		}
	}
	CleanupOldArtifacts(target, isBundle)
}

// CleanupOldArtifacts removes leftover update files next to targetPath.
func CleanupOldArtifacts(targetPath string, isBundle bool) {
	parentDir := filepath.Dir(targetPath)
	_ = os.RemoveAll(filepath.Join(parentDir, retiredDirName))
	_ = os.RemoveAll(filepath.Join(parentDir, stagingDirName))
	if matches, err := filepath.Glob(filepath.Join(parentDir, stagingDirName+"-*")); err == nil {
		for _, m := range matches {
			_ = os.RemoveAll(m)
		}
	}
	if !isBundle {
		_ = os.Remove(targetPath + ".old")
		if matches, err := filepath.Glob(targetPath + ".old-*"); err == nil {
			for _, m := range matches {
				_ = os.Remove(m)
			}
		}
	}
}

// ReplaceSelfBinary downloads, verifies, and atomically replaces exePath in place.
// Used directly by the `lapwing upgrade` CLI command.
func ReplaceSelfBinary(ctx context.Context, exePath string, target ReleaseTarget, opts DownloadOptions) error {
	parentDir := filepath.Dir(exePath)
	stageDir, err := os.MkdirTemp(parentDir, stagingDirName+"-*")
	if err != nil {
		return fmt.Errorf("prepare staging directory: %w", err)
	}
	defer func() { _ = os.RemoveAll(stageDir) }()

	notifyPhase := func(p Phase) {
		if opts.OnPhase != nil {
			opts.OnPhase(p)
		}
	}

	notifyPhase(PhaseDownloading)
	checksumsText, _, err := FetchSmallText(ctx, target.ChecksumsURL, opts)
	if err != nil {
		return fmt.Errorf("fetch checksums.sha256: %w", err)
	}
	pubKey := strings.TrimSpace(target.SigningPubKey)
	if pubKey == "" {
		pubKey = strings.TrimSpace(ReleaseSigningPubKey)
	}
	if pubKey != "" {
		if strings.TrimSpace(target.SignatureURL) == "" {
			return fmt.Errorf("release %s is missing checksums.sha256.sig", target.Version)
		}
		sigText, _, err := FetchSmallText(ctx, target.SignatureURL, opts)
		if err != nil {
			return fmt.Errorf("fetch checksums.sha256.sig: %w", err)
		}
		if err := VerifyChecksumsSignature(target.Version, checksumsText, sigText, pubKey); err != nil {
			return err
		}
	}
	checksums := ParseChecksums(checksumsText)
	expectedSHA, ok := checksums[target.AssetName]
	if !ok {
		return fmt.Errorf("checksums.sha256 does not contain entry for %s", target.AssetName)
	}

	downloadPath := filepath.Join(stageDir, target.AssetName)
	if _, err := DownloadFile(ctx, target.AssetURL, downloadPath, opts); err != nil {
		return err
	}
	notifyPhase(PhaseVerifying)
	if err := VerifyFileSHA256(downloadPath, expectedSHA); err != nil {
		return err
	}
	notifyPhase(PhaseApplying)
	if err := trialRunStagedBinary(ctx, downloadPath); err != nil {
		return err
	}
	if _, err := swapBinary(downloadPath, exePath); err != nil {
		return err
	}
	return nil
}
