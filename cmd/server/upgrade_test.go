package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/open-free-llm-api/lapwing/internal/server"
	"github.com/open-free-llm-api/lapwing/internal/updater"
)

func TestExecuteCLIUpgradeEndToEnd(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("unix CLI binary swap test")
	}
	assetName := updater.ExpectedAssetName("cli", runtime.GOOS, runtime.GOARCH)
	if assetName == "" {
		t.Skipf("no CLI asset for %s/%s", runtime.GOOS, runtime.GOARCH)
	}

	origVersion := server.Version
	server.Version = "0.1.15"
	defer func() { server.Version = origVersion }()

	tmp := t.TempDir()
	fakeBin := filepath.Join(tmp, "lapwing")
	if err := os.WriteFile(fakeBin, []byte("#!/bin/sh\necho old\n"), 0o755); err != nil {
		t.Fatal(err)
	}

	newPayload := []byte("#!/bin/sh\necho v0.2.0\n")
	sum := sha256.Sum256(newPayload)
	checksumsText := fmt.Sprintf("%s  %s\n", hex.EncodeToString(sum[:]), assetName)

	var ts *httptest.Server
	ts = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/latest":
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"tag_name":     "v0.2.0",
				"html_url":     "https://github.com/open-free-llm-api/openlapwing/releases/tag/v0.2.0",
				"body":         "CLI upgrade notes",
				"published_at": "2026-12-17T00:00:00Z",
				"assets": []map[string]any{
					{"name": assetName, "browser_download_url": ts.URL + "/dl/" + assetName, "size": len(newPayload)},
					{"name": "checksums.sha256", "browser_download_url": ts.URL + "/dl/checksums.sha256", "size": len(checksumsText)},
				},
			})
		case "/dl/" + assetName:
			w.Header().Set("Content-Length", fmt.Sprintf("%d", len(newPayload)))
			_, _ = w.Write(newPayload)
		case "/dl/checksums.sha256":
			_, _ = w.Write([]byte(checksumsText))
		default:
			http.NotFound(w, r)
		}
	}))
	defer ts.Close()

	t.Setenv("LAPWING_UPDATE_URL", ts.URL+"/latest")

	// 1. --check should report availability without mutating binary
	var checkOut bytes.Buffer
	if err := executeCLIUpgrade(context.Background(), upgradeRunOptions{
		CheckOnly:      true,
		ExecutablePath: fakeBin,
		PrimaryClient:  ts.Client(),
		Stdout:         &checkOut,
		SkipPortProbe:  true,
	}); err != nil {
		t.Fatalf("check-only upgrade failed: %v", err)
	}
	if !strings.Contains(checkOut.String(), "v0.1.15 -> v0.2.0") {
		t.Fatalf("unexpected check output: %s", checkOut.String())
	}
	afterCheck, _ := os.ReadFile(fakeBin)
	if !strings.Contains(string(afterCheck), "old") {
		t.Fatalf("--check should not modify binary")
	}

	// 2. Full upgrade replaces binary on disk
	var runOut bytes.Buffer
	if err := executeCLIUpgrade(context.Background(), upgradeRunOptions{
		CheckOnly:      false,
		ExecutablePath: fakeBin,
		PrimaryClient:  ts.Client(),
		Stdout:         &runOut,
		SkipPortProbe:  true,
	}); err != nil {
		t.Fatalf("full CLI upgrade failed: %v\noutput:\n%s", err, runOut.String())
	}
	if !strings.Contains(runOut.String(), "Successfully upgraded OpenLapwing to v0.2.0") {
		t.Fatalf("unexpected upgrade output: %s", runOut.String())
	}
	afterRun, err := os.ReadFile(fakeBin)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(afterRun, newPayload) {
		t.Fatalf("binary was not replaced: got %q", string(afterRun))
	}
}
