package updater

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	_ "modernc.org/sqlite"
)

func TestValidateDownloadURL(t *testing.T) {
	allowed := []string{
		"https://github.com/open-free-llm-api/openlapwing/releases/download/v0.2.0/openlapwing-desktop-macos.zip",
		"https://objects.githubusercontent.com/github-production-release-asset-123/file",
		"https://release-assets.githubusercontent.com/file",
	}
	for _, u := range allowed {
		if err := ValidateDownloadURL(u, false); err != nil {
			t.Errorf("expected allowed URL %q, got error: %v", u, err)
		}
	}

	blocked := []string{
		"",
		"http://github.com/open-free-llm-api/openlapwing/releases/download/v0.2.0/file",
		"https://evil.example.com/openlapwing-desktop-macos.zip",
		"file:///etc/passwd",
		"https://github.com.evil.com/file",
	}
	for _, u := range blocked {
		if err := ValidateDownloadURL(u, false); err == nil {
			t.Errorf("expected blocked URL %q to fail", u)
		}
	}

	if err := ValidateDownloadURL("http://127.0.0.1:18080/test.bin", true); err != nil {
		t.Errorf("expected custom test host allowed when allowCustomHost=true: %v", err)
	}
}

func TestParseChecksumsAndSignature(t *testing.T) {
	payload := []byte("openlapwing binary bytes v0.2.0")
	sum := sha256.Sum256(payload)
	hexSum := hex.EncodeToString(sum[:])

	checksumsText := fmt.Sprintf("# release checksums\n%s  openlapwing-cli-linux-x64\n%s *openlapwing-desktop-macos.zip\n", hexSum, hexSum)
	parsed := ParseChecksums(checksumsText)
	if parsed["openlapwing-cli-linux-x64"] != hexSum {
		t.Fatalf("missing cli checksum: %+v", parsed)
	}
	if parsed["openlapwing-desktop-macos.zip"] != hexSum {
		t.Fatalf("missing macos zip checksum: %+v", parsed)
	}

	// Verify file SHA-256 pass and mismatch
	tmp := filepath.Join(t.TempDir(), "bin")
	if err := os.WriteFile(tmp, payload, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := VerifyFileSHA256(tmp, hexSum); err != nil {
		t.Fatalf("VerifyFileSHA256 failed: %v", err)
	}
	if err := VerifyFileSHA256(tmp, strings.Repeat("0", 64)); err == nil {
		t.Fatal("expected mismatch to fail VerifyFileSHA256")
	}

	// Ed25519 signature verification
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	pubB64 := base64.StdEncoding.EncodeToString(pub)
	sig := ed25519.Sign(priv, ChecksumsSigningPayload("0.2.0", checksumsText))
	sigB64 := base64.StdEncoding.EncodeToString(sig)

	if err := VerifyChecksumsSignature("0.2.0", checksumsText, sigB64, pubB64); err != nil {
		t.Fatalf("expected valid signature to pass: %v", err)
	}
	if err := VerifyChecksumsSignature("0.2.1", checksumsText, sigB64, pubB64); err == nil {
		t.Fatal("expected version mismatch replay to fail signature verification")
	}
	if err := VerifyChecksumsSignature("0.2.0", checksumsText+"tamper", sigB64, pubB64); err == nil {
		t.Fatal("expected tampered checksums to fail signature verification")
	}
	if err := VerifyChecksumsSignature("0.2.0", checksumsText, "", pubB64); err == nil {
		t.Fatal("expected missing signature to fail closed when pubkey is configured")
	}
	if err := VerifyChecksumsSignature("0.2.0", checksumsText, "", ""); err != nil {
		t.Fatalf("expected empty pubkey to skip signature verification: %v", err)
	}
}

func TestDetectSupportScenarios(t *testing.T) {
	tmp := t.TempDir()

	// 1. CLI mode via Web UI is always blocked
	info := DetectSupport(DetectOptions{
		AppMode:        "cli",
		AllowCLIWebUI:  false,
		CurrentVersion: "0.2.0",
		ExecutablePath: filepath.Join(tmp, "lapwing"),
		GOOS:           "linux",
		GOARCH:         "amd64",
	})
	if info.Supported || info.Reason != ReasonCLIMode {
		t.Fatalf("expected cli_mode unsupported, got %+v", info)
	}

	// 2. CLI mode via `lapwing upgrade` (AllowCLIWebUI=true) in writable dir is supported
	info = DetectSupport(DetectOptions{
		AppMode:        "cli",
		AllowCLIWebUI:  true,
		CurrentVersion: "0.2.0",
		ExecutablePath: filepath.Join(tmp, "lapwing"),
		GOOS:           "linux",
		GOARCH:         "amd64",
		RootFS:         tmp,
	})
	if !info.Supported || info.TargetPath != filepath.Join(tmp, "lapwing") {
		t.Fatalf("expected writable CLI binary supported, got %+v", info)
	}

	// 3. Dev build blocked unless AllowDev
	info = DetectSupport(DetectOptions{
		AppMode:        "desktop",
		CurrentVersion: "0.2.0-dev",
		ExecutablePath: filepath.Join(tmp, "OpenLapwing.exe"),
		GOOS:           "windows",
		GOARCH:         "amd64",
	})
	if info.Supported || info.Reason != ReasonDevBuild {
		t.Fatalf("expected dev build unsupported, got %+v", info)
	}

	// 4. macOS desktop inside writable .app bundle -> supported
	macBundle := filepath.Join(tmp, "OpenLapwing.app")
	macExe := filepath.Join(macBundle, "Contents", "MacOS", "OpenLapwing")
	if err := os.MkdirAll(filepath.Dir(macExe), 0o755); err != nil {
		t.Fatal(err)
	}
	info = DetectSupport(DetectOptions{
		AppMode:        "desktop",
		CurrentVersion: "0.2.0",
		ExecutablePath: macExe,
		GOOS:           "darwin",
		GOARCH:         "arm64",
	})
	if !info.Supported || !info.IsBundle || info.TargetPath != macBundle {
		t.Fatalf("expected macOS .app bundle supported, got %+v", info)
	}

	// 5. macOS running from /Volumes DMG -> read_only_volume
	info = DetectSupport(DetectOptions{
		AppMode:        "desktop",
		CurrentVersion: "0.2.0",
		ExecutablePath: "/Volumes/OpenLapwing/OpenLapwing.app/Contents/MacOS/OpenLapwing",
		GOOS:           "darwin",
		GOARCH:         "arm64",
	})
	if info.Supported || info.Reason != ReasonReadOnlyVolume {
		t.Fatalf("expected /Volumes DMG unsupported, got %+v", info)
	}

	// 6. macOS AppTranslocation -> read_only_volume
	info = DetectSupport(DetectOptions{
		AppMode:        "desktop",
		CurrentVersion: "0.2.0",
		ExecutablePath: "/private/var/folders/xx/T/AppTranslocation/ABC/d/OpenLapwing.app/Contents/MacOS/OpenLapwing",
		GOOS:           "darwin",
		GOARCH:         "arm64",
	})
	if info.Supported || info.Reason != ReasonReadOnlyVolume {
		t.Fatalf("expected AppTranslocation unsupported, got %+v", info)
	}

	// 7. Linux desktop (.deb) -> package_manager
	t.Setenv("APPIMAGE", "")
	info = DetectSupport(DetectOptions{
		AppMode:        "desktop",
		CurrentVersion: "0.2.0",
		ExecutablePath: filepath.Join(tmp, "lapwing-desktop"),
		GOOS:           "linux",
		GOARCH:         "amd64",
		RootFS:         tmp,
	})
	if info.Supported || info.Reason != ReasonPackageManager || info.Detail != "deb" {
		t.Fatalf("expected linux desktop .deb unsupported, got %+v", info)
	}

	// 7b. Linux desktop (AppImage) -> package_manager with AppImage detail
	t.Setenv("APPIMAGE", "/home/user/OpenLapwing.AppImage")
	info = DetectSupport(DetectOptions{
		AppMode:        "desktop",
		CurrentVersion: "0.2.0",
		ExecutablePath: filepath.Join(tmp, "lapwing-desktop"),
		GOOS:           "linux",
		GOARCH:         "amd64",
		RootFS:         tmp,
	})
	if info.Supported || info.Reason != ReasonPackageManager || info.Detail != "AppImage" {
		t.Fatalf("expected linux desktop AppImage unsupported, got %+v", info)
	}
	t.Setenv("APPIMAGE", "")

	// 8. Linux CLI owned by dpkg -> package_manager
	fakeRoot := t.TempDir()
	dpkgDir := filepath.Join(fakeRoot, "var", "lib", "dpkg", "info")
	if err := os.MkdirAll(dpkgDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dpkgDir, "lapwing.list"), []byte("/usr/bin/lapwing\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	info = DetectSupport(DetectOptions{
		AppMode:        "cli",
		AllowCLIWebUI:  true,
		CurrentVersion: "0.2.0",
		ExecutablePath: "/usr/bin/lapwing",
		GOOS:           "linux",
		GOARCH:         "amd64",
		RootFS:         fakeRoot,
	})
	if info.Supported || info.Reason != ReasonPackageManager || info.Detail != "dpkg" {
		t.Fatalf("expected dpkg-owned CLI unsupported, got %+v", info)
	}

	// 9. Linux Docker container -> docker
	dockerRoot := t.TempDir()
	if err := os.WriteFile(filepath.Join(dockerRoot, ".dockerenv"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	info = DetectSupport(DetectOptions{
		AppMode:        "cli",
		AllowCLIWebUI:  true,
		CurrentVersion: "0.2.0",
		ExecutablePath: filepath.Join(tmp, "lapwing"),
		GOOS:           "linux",
		GOARCH:         "amd64",
		RootFS:         dockerRoot,
	})
	if info.Supported || info.Reason != ReasonDocker {
		t.Fatalf("expected docker unsupported, got %+v", info)
	}

	// 10. Homebrew Cellar -> package_manager
	info = DetectSupport(DetectOptions{
		AppMode:        "cli",
		AllowCLIWebUI:  true,
		CurrentVersion: "0.2.0",
		ExecutablePath: "/opt/homebrew/Cellar/lapwing/0.2.0/bin/lapwing",
		GOOS:           "darwin",
		GOARCH:         "arm64",
	})
	if info.Supported || info.Reason != ReasonPackageManager || info.Detail != "homebrew" {
		t.Fatalf("expected homebrew unsupported, got %+v", info)
	}

	// 11. Windows single exe in writable dir -> supported
	info = DetectSupport(DetectOptions{
		AppMode:        "desktop",
		CurrentVersion: "0.2.0",
		ExecutablePath: filepath.Join(tmp, "OpenLapwing.exe"),
		GOOS:           "windows",
		GOARCH:         "amd64",
	})
	if !info.Supported || info.IsBundle {
		t.Fatalf("expected Windows desktop exe supported, got %+v", info)
	}
}

func TestDownloadFileProgressAndCancel(t *testing.T) {
	payload := bytes.Repeat([]byte("A"), 256*1024)
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Length", fmt.Sprintf("%d", len(payload)))
		for off := 0; off < len(payload); off += 16 * 1024 {
			end := off + 16*1024
			if end > len(payload) {
				end = len(payload)
			}
			_, _ = w.Write(payload[off:end])
			if f, ok := w.(http.Flusher); ok {
				f.Flush()
			}
		}
	}))
	defer ts.Close()

	dest := filepath.Join(t.TempDir(), "downloaded.bin")
	var lastPct atomic.Int32
	var calls atomic.Int32
	n, err := DownloadFile(context.Background(), ts.URL+"/asset.bin", dest, DownloadOptions{
		Client:          ts.Client(),
		AllowCustomHost: true,
		ExpectedSize:    int64(len(payload)),
		OnProgress: func(p ProgressUpdate) {
			calls.Add(1)
			lastPct.Store(int32(p.Percent))
		},
	})
	if err != nil {
		t.Fatalf("DownloadFile failed: %v", err)
	}
	if n != int64(len(payload)) {
		t.Fatalf("downloaded bytes = %d, want %d", n, len(payload))
	}
	if lastPct.Load() != 100 || calls.Load() < 1 {
		t.Fatalf("expected final progress 100%%, got pct=%d calls=%d", lastPct.Load(), calls.Load())
	}

	// Test redirect blocking in strict GitHub mode
	redirTS := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "https://evil.example.com/malware.exe", http.StatusFound)
	}))
	defer redirTS.Close()
	if _, err := DownloadFile(context.Background(), redirTS.URL, dest+".2", DownloadOptions{
		Client:          redirTS.Client(),
		AllowCustomHost: false,
	}); err == nil {
		t.Fatal("expected non-GitHub URL to be rejected")
	}
}

func TestBackupDatabaseBeforeUpdate(t *testing.T) {
	tmp := t.TempDir()
	dbPath := filepath.Join(tmp, "gateway.db")
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	if _, err := db.Exec(`PRAGMA journal_mode=WAL; CREATE TABLE secrets (k TEXT PRIMARY KEY, v TEXT); INSERT INTO secrets VALUES ('api_key', 'sk-test-123');`); err != nil {
		t.Fatal(err)
	}

	backupPath, err := BackupDatabaseBeforeUpdate(context.Background(), db, dbPath, "0.1.15")
	if err != nil {
		t.Fatalf("BackupDatabaseBeforeUpdate failed: %v", err)
	}
	if backupPath == "" {
		t.Fatal("expected non-empty backup path")
	}
	info, err := os.Stat(backupPath)
	if err != nil {
		t.Fatalf("stat backup failed: %v", err)
	}
	if runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
		t.Fatalf("expected 0600 backup perms, got %o", info.Mode().Perm())
	}

	// Verify backup DB is readable and contains the committed secret
	bdb, err := sql.Open("sqlite", backupPath)
	if err != nil {
		t.Fatal(err)
	}
	defer bdb.Close()
	var val string
	if err := bdb.QueryRow(`SELECT v FROM secrets WHERE k = 'api_key'`).Scan(&val); err != nil || val != "sk-test-123" {
		t.Fatalf("backup DB content check failed: val=%q err=%v", val, err)
	}

	// Test pruning keeps at most 3 files
	backupDir := filepath.Dir(backupPath)
	for i := 0; i < 5; i++ {
		p := filepath.Join(backupDir, fmt.Sprintf("pre-update-v0.1.%d-20260101-00000%d.db", i, i))
		_ = os.WriteFile(p, []byte("x"), 0o600)
		ts := time.Now().Add(-time.Duration(10-i) * time.Minute)
		_ = os.Chtimes(p, ts, ts)
	}
	prunePreUpdateBackups(backupDir, 3)
	entries, err := os.ReadDir(backupDir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 3 {
		t.Fatalf("expected 3 retained backups after prune, got %d", len(entries))
	}
}

func TestManagerDownloadVerifyAndApplyBinary(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("unix binary swap test")
	}
	tmp := t.TempDir()
	installedExe := filepath.Join(tmp, "lapwing-test")
	if err := os.WriteFile(installedExe, []byte("#!/bin/sh\necho old\n"), 0o755); err != nil {
		t.Fatal(err)
	}

	newBytes := []byte("#!/bin/sh\necho v0.2.0\n")
	sum := sha256.Sum256(newBytes)
	hexSum := hex.EncodeToString(sum[:])

	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	pubB64 := base64.StdEncoding.EncodeToString(pub)
	checksumsText := fmt.Sprintf("%s  openlapwing-cli-test\n", hexSum)
	sigB64 := base64.StdEncoding.EncodeToString(ed25519.Sign(priv, ChecksumsSigningPayload("0.2.0", checksumsText)))

	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/checksums.sha256":
			_, _ = w.Write([]byte(checksumsText))
		case "/checksums.sha256.sig":
			_, _ = w.Write([]byte(sigB64))
		case "/openlapwing-cli-test":
			w.Header().Set("Content-Length", fmt.Sprintf("%d", len(newBytes)))
			_, _ = w.Write(newBytes)
		default:
			http.NotFound(w, r)
		}
	}))
	defer ts.Close()

	mgr := NewManager("0.1.15", SupportInfo{
		Supported:  true,
		TargetPath: installedExe,
		IsBundle:   false,
	})
	mgr.skipRelaunch = true
	var restarted atomic.Bool
	mgr.SetOnRestart(func() { restarted.Store(true) })

	st, err := mgr.StartDownload(ReleaseTarget{
		Version:         "0.2.0",
		AssetName:       "openlapwing-cli-test",
		AssetURL:        ts.URL + "/openlapwing-cli-test",
		AssetSize:       int64(len(newBytes)),
		ChecksumsURL:    ts.URL + "/checksums.sha256",
		SignatureURL:    ts.URL + "/checksums.sha256.sig",
		AllowCustomHost: true,
		SigningPubKey:   pubB64,
	}, ts.Client(), nil)
	if err != nil {
		t.Fatalf("StartDownload failed: %v", err)
	}
	if st.Phase != PhaseDownloading {
		t.Fatalf("expected downloading phase, got %s", st.Phase)
	}

	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		cur := mgr.Status()
		if cur.Phase == PhaseReady {
			break
		}
		if cur.Phase == PhaseError {
			t.Fatalf("download entered error phase: %s", cur.Error)
		}
		time.Sleep(20 * time.Millisecond)
	}
	if cur := mgr.Status(); cur.Phase != PhaseReady || cur.Percent != 100 {
		t.Fatalf("expected ready/100%%, got %+v", cur)
	}

	applySt, err := mgr.ApplyAndRestart(context.Background())
	if err != nil {
		t.Fatalf("ApplyAndRestart failed: %v", err)
	}
	if applySt.Phase != PhaseRestarting {
		t.Fatalf("expected restarting phase, got %+v", applySt)
	}

	gotBytes, err := os.ReadFile(installedExe)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(gotBytes, newBytes) {
		t.Fatalf("installed binary not replaced: got %q", string(gotBytes))
	}

	time.Sleep(250 * time.Millisecond)
	if !restarted.Load() {
		t.Fatal("expected onRestart callback to be invoked")
	}
}

func TestMacOSDittoExtractAndAtomicSwap(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("darwin-only macOS bundle test")
	}
	if _, err := exec.LookPath("ditto"); err != nil {
		t.Skip("ditto not available")
	}

	tmp := t.TempDir()
	// Create existing v1 OpenLapwing.app
	installedApp := filepath.Join(tmp, "OpenLapwing.app")
	v1Exe := filepath.Join(installedApp, "Contents", "MacOS", "OpenLapwing")
	if err := os.MkdirAll(filepath.Dir(v1Exe), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(v1Exe, []byte("#!/bin/sh\necho v1-binary\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(installedApp, "Contents", "Info.plist"), []byte("<plist/>"), 0o644); err != nil {
		t.Fatal(err)
	}

	// Create v2 OpenLapwing.app and zip it using ditto
	srcDir := t.TempDir()
	v2App := filepath.Join(srcDir, "OpenLapwing.app")
	v2Exe := filepath.Join(v2App, "Contents", "MacOS", "OpenLapwing")
	if err := os.MkdirAll(filepath.Dir(v2Exe), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(v2Exe, []byte("#!/bin/sh\necho v2-binary\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(v2App, "Contents", "Info.plist"), []byte("<plist/>"), 0o644); err != nil {
		t.Fatal(err)
	}
	zipPath := filepath.Join(tmp, "openlapwing-desktop-macos.zip")
	if out, err := exec.Command("ditto", "-c", "-k", "--sequesterRsrc", "--keepParent", v2App, zipPath).CombinedOutput(); err != nil {
		t.Fatalf("ditto zip failed: %v (%s)", err, string(out))
	}

	stageDir := filepath.Join(tmp, stagingDirName)
	if err := os.MkdirAll(stageDir, 0o755); err != nil {
		t.Fatal(err)
	}
	stagedBundle, err := extractMacAppZip(context.Background(), zipPath, stageDir)
	if err != nil {
		t.Fatalf("extractMacAppZip failed: %v", err)
	}
	if strings.HasSuffix(stagedBundle, ".app") {
		t.Fatalf("staged bundle must not end in .app to avoid Spotlight indexing: %s", stagedBundle)
	}

	retired, err := swapMacAppBundle(stagedBundle, installedApp)
	if err != nil {
		t.Fatalf("swapMacAppBundle failed: %v", err)
	}
	if retired == "" {
		t.Fatal("expected non-empty retired path")
	}

	got, err := os.ReadFile(v1Exe)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(got), "v2-binary") {
		t.Fatalf("expected v2-binary after atomic swap, got %q", string(got))
	}

	// Verify atomic rollback restores v1 cleanly if relaunch fails
	if err := rollbackMacAppBundle(retired, installedApp); err != nil {
		t.Fatalf("rollbackMacAppBundle failed: %v", err)
	}
	rolledBack, err := os.ReadFile(v1Exe)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(rolledBack), "v1-binary") {
		t.Fatalf("expected v1-binary after rollback, got %q", string(rolledBack))
	}

	// Verify cleanup removes retired and staging dirs
	CleanupOldArtifacts(installedApp, true)
	if _, err := os.Stat(filepath.Join(tmp, retiredDirName)); !os.IsNotExist(err) {
		t.Fatal("expected retired dir to be removed on CleanupOldArtifacts")
	}
}

func TestPreflightRejectsCorruptBinaryWithoutTouchingOriginal(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("unix pre-flight test")
	}
	tmp := t.TempDir()
	installedExe := filepath.Join(tmp, "lapwing-test")
	origBytes := []byte("#!/bin/sh\necho v1-good\n")
	if err := os.WriteFile(installedExe, origBytes, 0o755); err != nil {
		t.Fatal(err)
	}

	// Simulate a corrupt binary (valid SHA-256 on server, but fails `--version` pre-flight check)
	badBytes := []byte("#!/bin/sh\necho broken >&2\nexit 1\n")
	sum := sha256.Sum256(badBytes)
	checksumsText := fmt.Sprintf("%s  bad-bin\n", hex.EncodeToString(sum[:]))

	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/checksums.sha256":
			_, _ = w.Write([]byte(checksumsText))
		case "/bad-bin":
			_, _ = w.Write(badBytes)
		default:
			http.NotFound(w, r)
		}
	}))
	defer ts.Close()

	err := ReplaceSelfBinary(context.Background(), installedExe, ReleaseTarget{
		Version:         "0.2.0",
		AssetName:       "bad-bin",
		AssetURL:        ts.URL + "/bad-bin",
		ChecksumsURL:    ts.URL + "/checksums.sha256",
		AllowCustomHost: true,
	}, DownloadOptions{Client: ts.Client(), AllowCustomHost: true})
	if err == nil {
		t.Fatal("expected pre-flight verification to reject broken binary")
	}

	// Original binary MUST remain completely untouched
	stillThere, err := os.ReadFile(installedExe)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(stillThere, origBytes) {
		t.Fatalf("original binary was mutated despite pre-flight failure: %q", string(stillThere))
	}
}

func TestRapidCancelAndRetryStartsCleanWithoutLeftoverInterference(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("unix retry isolation test")
	}
	tmp := t.TempDir()
	installedExe := filepath.Join(tmp, "lapwing-test")
	if err := os.WriteFile(installedExe, []byte("#!/bin/sh\necho old\n"), 0o755); err != nil {
		t.Fatal(err)
	}

	goodBytes := []byte("#!/bin/sh\necho v0.2.0\n")
	sum := sha256.Sum256(goodBytes)
	checksumsText := fmt.Sprintf("%s  asset-bin\n", hex.EncodeToString(sum[:]))

	var attempt atomic.Int32
	firstStarted := make(chan struct{}, 1)

	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/checksums.sha256":
			_, _ = w.Write([]byte(checksumsText))
		case "/asset-bin":
			n := attempt.Add(1)
			if n == 1 {
				// First attempt sends half the bytes and stalls so Cancel interrupts mid-stream.
				w.Header().Set("Content-Length", fmt.Sprintf("%d", len(goodBytes)+1024))
				_, _ = w.Write(goodBytes[:5])
				if f, ok := w.(http.Flusher); ok {
					f.Flush()
				}
				select {
				case firstStarted <- struct{}{}:
				default:
				}
				<-r.Context().Done()
				return
			}
			// Second attempt returns a truncated/corrupt stream (triggers failure), third succeeds cleanly!
			if n == 2 {
				w.Header().Set("Content-Length", fmt.Sprintf("%d", len(goodBytes)))
				_, _ = w.Write(bytes.Repeat([]byte("X"), len(goodBytes)))
				return
			}
			w.Header().Set("Content-Length", fmt.Sprintf("%d", len(goodBytes)))
			_, _ = w.Write(goodBytes)
		default:
			http.NotFound(w, r)
		}
	}))
	defer ts.Close()

	mgr := NewManager("0.1.15", SupportInfo{
		Supported:  true,
		TargetPath: installedExe,
		IsBundle:   false,
	})
	mgr.skipRelaunch = true

	target := ReleaseTarget{
		Version:         "0.2.0",
		AssetName:       "asset-bin",
		AssetURL:        ts.URL + "/asset-bin",
		AssetSize:       int64(len(goodBytes)),
		ChecksumsURL:    ts.URL + "/checksums.sha256",
		AllowCustomHost: true,
	}

	// Attempt 1: cancel mid-stream, immediately retry (Attempt 2)
	if _, err := mgr.StartDownload(target, ts.Client(), nil); err != nil {
		t.Fatal(err)
	}
	select {
	case <-firstStarted:
	case <-time.After(3 * time.Second):
		t.Fatal("attempt 1 did not start")
	}
	mgr.Cancel()

	// Attempt 2: corrupt bytes -> SHA-256 mismatch -> error phase, temp cleaned up
	if _, err := mgr.StartDownload(target, ts.Client(), nil); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if mgr.Status().Phase == PhaseError {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if st := mgr.Status(); st.Phase != PhaseError {
		t.Fatalf("expected error on attempt 2, got %+v", st)
	}

	// Attempt 3: click retry -> starts fresh from 0% and succeeds cleanly
	if _, err := mgr.StartDownload(target, ts.Client(), nil); err != nil {
		t.Fatal(err)
	}
	deadline = time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		st := mgr.Status()
		if st.Phase == PhaseReady || st.Phase == PhaseError {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if st := mgr.Status(); st.Phase != PhaseReady || st.Percent != 100 {
		t.Fatalf("expected attempt 3 to reach ready/100%%, got %+v", st)
	}

	// Verify only 1 staging directory exists once the canceled attempt's defer cleanup finishes
	var stagingDirs []string
	cleanDeadline := time.Now().Add(2 * time.Second)
	for {
		stagingDirs, _ = filepath.Glob(filepath.Join(tmp, stagingDirName+"-*"))
		if len(stagingDirs) == 1 || time.Now().After(cleanDeadline) {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if len(stagingDirs) != 1 {
		t.Fatalf("expected exactly 1 active staging dir, got %v", stagingDirs)
	}
}
