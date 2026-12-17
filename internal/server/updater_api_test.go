package server

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/open-free-llm-api/lapwing/internal/config"
	"github.com/open-free-llm-api/lapwing/internal/updater"
)

func TestSelfUpdateAPIDisabledInCLIMode(t *testing.T) {
	origVersion := Version
	Version = "0.1.15"
	defer func() { Version = origVersion }()

	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"tag_name":     "v0.2.0",
			"html_url":     "https://github.com/open-free-llm-api/openlapwing/releases/tag/v0.2.0",
			"body":         "Release notes",
			"published_at": "2026-12-17T00:00:00Z",
			"assets": []map[string]any{
				{"name": "openlapwing-desktop-macos.zip", "browser_download_url": "https://example.com/mac.zip", "size": 100},
				{"name": "checksums.sha256", "browser_download_url": "https://example.com/checksums.sha256", "size": 64},
			},
		})
	}))
	defer ts.Close()

	srv := NewServer(&config.Config{}, nil, nil, ts.Client(), nil, "")
	srv.updateEndpointURL = ts.URL
	srv.updateHTTPClient = ts.Client()
	srv.SetAppMode("cli")

	handler := srv.Routes()

	// 1. /api/update/check reports cli_mode and self_update_supported=false
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/update/check?force=1", nil)
	req.RemoteAddr = "127.0.0.1:54321"
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("check status = %d, want 200", rec.Code)
	}
	var checkRes UpdateCheckResult
	if err := json.Unmarshal(rec.Body.Bytes(), &checkRes); err != nil {
		t.Fatal(err)
	}
	if checkRes.AppMode != "cli" || checkRes.SelfUpdateSupported || checkRes.SelfUpdateReason != updater.ReasonCLIMode {
		t.Fatalf("unexpected CLI check metadata: %+v", checkRes)
	}

	// 2. /api/update/download is strictly forbidden in CLI mode
	recDL := httptest.NewRecorder()
	reqDL := httptest.NewRequest(http.MethodPost, "/api/update/download", nil)
	reqDL.RemoteAddr = "127.0.0.1:54321"
	handler.ServeHTTP(recDL, reqDL)
	if recDL.Code != http.StatusForbidden {
		t.Fatalf("CLI /api/update/download status = %d, want 403", recDL.Code)
	}

	// 3. /api/update/apply is strictly forbidden in CLI mode
	recApply := httptest.NewRecorder()
	reqApply := httptest.NewRequest(http.MethodPost, "/api/update/apply", nil)
	reqApply.RemoteAddr = "127.0.0.1:54321"
	handler.ServeHTTP(recApply, reqApply)
	if recApply.Code != http.StatusForbidden {
		t.Fatalf("CLI /api/update/apply status = %d, want 403", recApply.Code)
	}

	// 4. Remote LAN request is blocked by localhost admin guard
	recLAN := httptest.NewRecorder()
	reqLAN := httptest.NewRequest(http.MethodPost, "/api/update/download", nil)
	reqLAN.RemoteAddr = "192.168.1.55:54321"
	handler.ServeHTTP(recLAN, reqLAN)
	if recLAN.Code != http.StatusForbidden {
		t.Fatalf("LAN /api/update/download status = %d, want 403", recLAN.Code)
	}
}

func TestSelfUpdateAPIDesktopDownloadLifecycle(t *testing.T) {
	expectedAsset := updater.ExpectedAssetName("desktop", runtime.GOOS, runtime.GOARCH)
	if expectedAsset == "" {
		t.Skipf("no desktop self-update asset for %s/%s", runtime.GOOS, runtime.GOARCH)
	}

	origVersion := Version
	Version = "0.1.15"
	defer func() { Version = origVersion }()

	tmp := t.TempDir()
	var assetBytes []byte
	var targetPath string
	var isBundle bool

	if runtime.GOOS == "darwin" {
		if _, err := exec.LookPath("ditto"); err != nil {
			t.Skip("ditto not available")
		}
		targetPath = filepath.Join(tmp, "OpenLapwing.app")
		v1Exe := filepath.Join(targetPath, "Contents", "MacOS", "OpenLapwing")
		if err := os.MkdirAll(filepath.Dir(v1Exe), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(v1Exe, []byte("#!/bin/sh\necho v1\n"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(targetPath, "Contents", "Info.plist"), []byte("<plist/>"), 0o644); err != nil {
			t.Fatal(err)
		}
		isBundle = true

		srcDir := t.TempDir()
		v2App := filepath.Join(srcDir, "OpenLapwing.app")
		v2Exe := filepath.Join(v2App, "Contents", "MacOS", "OpenLapwing")
		if err := os.MkdirAll(filepath.Dir(v2Exe), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(v2Exe, []byte("#!/bin/sh\necho v2\n"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(v2App, "Contents", "Info.plist"), []byte("<plist/>"), 0o644); err != nil {
			t.Fatal(err)
		}
		zipPath := filepath.Join(srcDir, expectedAsset)
		if out, err := exec.Command("ditto", "-c", "-k", "--sequesterRsrc", "--keepParent", v2App, zipPath).CombinedOutput(); err != nil {
			t.Fatalf("ditto zip failed: %v (%s)", err, string(out))
		}
		var err error
		assetBytes, err = os.ReadFile(zipPath)
		if err != nil {
			t.Fatal(err)
		}
	} else {
		targetPath = filepath.Join(tmp, "OpenLapwing")
		assetBytes = []byte("#!/bin/sh\necho v0.2.0\n")
		if err := os.WriteFile(targetPath, []byte("#!/bin/sh\necho old\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}

	sum := sha256.Sum256(assetBytes)
	checksumsText := fmt.Sprintf("%s  %s\n", hex.EncodeToString(sum[:]), expectedAsset)

	var ts *httptest.Server
	ts = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/latest":
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"tag_name":     "v0.2.0",
				"html_url":     "https://github.com/open-free-llm-api/openlapwing/releases/tag/v0.2.0",
				"body":         "Desktop update notes",
				"published_at": "2026-12-17T00:00:00Z",
				"assets": []map[string]any{
					{"name": expectedAsset, "browser_download_url": ts.URL + "/assets/" + expectedAsset, "size": len(assetBytes)},
					{"name": "checksums.sha256", "browser_download_url": ts.URL + "/assets/checksums.sha256", "size": len(checksumsText)},
				},
			})
		case "/assets/" + expectedAsset:
			w.Header().Set("Content-Length", fmt.Sprintf("%d", len(assetBytes)))
			_, _ = w.Write(assetBytes)
		case "/assets/checksums.sha256":
			_, _ = w.Write([]byte(checksumsText))
		default:
			http.NotFound(w, r)
		}
	}))
	defer ts.Close()

	srv := NewServer(&config.Config{}, nil, nil, ts.Client(), nil, "")
	srv.updateEndpointURL = ts.URL + "/latest"
	srv.updateHTTPClient = ts.Client()
	srv.SetAppMode("desktop")
	srv.updaterSupportOverride = &updater.SupportInfo{
		Supported:  true,
		TargetPath: targetPath,
		IsBundle:   isBundle,
	}

	handler := srv.Routes()

	// 1. Check reports self_update_supported=true and asset metadata
	recCheck := httptest.NewRecorder()
	reqCheck := httptest.NewRequest(http.MethodGet, "/api/update/check?force=1", nil)
	reqCheck.RemoteAddr = "127.0.0.1:54321"
	handler.ServeHTTP(recCheck, reqCheck)
	if recCheck.Code != http.StatusOK {
		t.Fatalf("check status = %d, want 200", recCheck.Code)
	}
	var checkRes UpdateCheckResult
	if err := json.Unmarshal(recCheck.Body.Bytes(), &checkRes); err != nil {
		t.Fatal(err)
	}
	if !checkRes.SelfUpdateSupported || checkRes.AssetName != expectedAsset || checkRes.AssetSize != int64(len(assetBytes)) {
		t.Fatalf("unexpected desktop check metadata: %+v", checkRes)
	}

	// 2. Start download
	recDL := httptest.NewRecorder()
	reqDL := httptest.NewRequest(http.MethodPost, "/api/update/download", nil)
	reqDL.RemoteAddr = "127.0.0.1:54321"
	handler.ServeHTTP(recDL, reqDL)
	if recDL.Code != http.StatusAccepted {
		t.Fatalf("download status = %d, want 202: %s", recDL.Code, recDL.Body.String())
	}

	// 3. Poll /api/update/status until ready
	var status updater.Status
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		recSt := httptest.NewRecorder()
		reqSt := httptest.NewRequest(http.MethodGet, "/api/update/status", nil)
		reqSt.RemoteAddr = "127.0.0.1:54321"
		handler.ServeHTTP(recSt, reqSt)
		if err := json.Unmarshal(recSt.Body.Bytes(), &status); err != nil {
			t.Fatal(err)
		}
		if status.Phase == updater.PhaseReady || status.Phase == updater.PhaseError {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	if status.Phase != updater.PhaseReady || status.Percent != 100 || status.TargetVersion != "0.2.0" {
		t.Fatalf("expected ready/100%%/0.2.0, got %+v", status)
	}

	// 4. Cancel clears back to idle
	recCancel := httptest.NewRecorder()
	reqCancel := httptest.NewRequest(http.MethodPost, "/api/update/cancel", nil)
	reqCancel.RemoteAddr = "127.0.0.1:54321"
	handler.ServeHTTP(recCancel, reqCancel)
	if recCancel.Code != http.StatusOK {
		t.Fatalf("cancel status = %d, want 200", recCancel.Code)
	}
	if err := json.Unmarshal(recCancel.Body.Bytes(), &status); err != nil {
		t.Fatal(err)
	}
	if status.Phase != updater.PhaseIdle {
		t.Fatalf("expected idle after cancel, got %+v", status)
	}
}
