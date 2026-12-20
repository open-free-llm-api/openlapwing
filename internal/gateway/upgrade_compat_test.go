package gateway

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/open-free-llm-api/lapwing/internal/adapter"
	"github.com/open-free-llm-api/lapwing/internal/config"
	"github.com/open-free-llm-api/lapwing/internal/model"
	"github.com/open-free-llm-api/lapwing/internal/updater"

	_ "modernc.org/sqlite"
)

// TestUpgradeFromV0116DatabaseAndConfig verifies that an existing v0.1.16 user
// installation (legacy SQLite schema without modality/media_tasks/mcp_servers,
// legacy config.toml without telemetry_enabled/setup_completed, legacy
// ui_settings.json, legacy chat-probe failures on multimodal models, and a
// v0.1.16 encrypted backup without mcp_servers) upgrades cleanly without data
// loss or regressions.
func TestUpgradeFromV0116DatabaseAndConfig(t *testing.T) {
	tmpHome := t.TempDir()
	dataDir := filepath.Join(tmpHome, ".lapwing")
	if err := os.MkdirAll(dataDir, 0o700); err != nil {
		t.Fatalf("mkdir dataDir: %v", err)
	}
	t.Setenv("HOME", tmpHome)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(tmpHome, ".config"))
	t.Setenv("GATEWAY_DATA_DIR", dataDir)
	t.Setenv("GATEWAY_API_KEY", "")

	// 1. Seed exact v0.1.16 config.toml (no telemetry_enabled, no setup_completed).
	cfgPath := filepath.Join(dataDir, "config.toml")
	legacyConfigToml := `host = '127.0.0.1'
port = '18416'
proxy_url = ''
db_path = 'data/gateway.db'
default_model = 'auto'
active_providers = []
affinity_policy = 'sticky'
allow_lan = false
auto_fallback = true
log_retention_days = 90
verbose_logging = false
launch_at_login = true
minimize_to_tray = true
providers = []
`
	if err := os.WriteFile(cfgPath, []byte(legacyConfigToml), 0o600); err != nil {
		t.Fatalf("write legacy config.toml: %v", err)
	}

	// 2. Seed v0.1.16 ui_settings.json.
	if err := os.WriteFile(filepath.Join(dataDir, "ui_settings.json"), []byte(`{"language":"zh"}`), 0o600); err != nil {
		t.Fatalf("write legacy ui_settings.json: %v", err)
	}

	// 3. Seed exact v0.1.16 SQLite gateway.db (no modality/media_count/task_id, no media_tasks, no mcp_servers).
	dbPath := filepath.Join(dataDir, "gateway.db")
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatalf("open legacy db: %v", err)
	}
	legacySchema := `
	CREATE TABLE requests (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		timestamp DATETIME NOT NULL,
		date TEXT NOT NULL,
		hour TEXT NOT NULL,
		provider TEXT NOT NULL,
		model TEXT NOT NULL,
		prompt_tokens INTEGER DEFAULT 0,
		completion_tokens INTEGER DEFAULT 0,
		cached_tokens INTEGER DEFAULT 0,
		cache_hit INTEGER DEFAULT 0,
		reasoning_tokens INTEGER DEFAULT 0,
		total_tokens INTEGER DEFAULT 0,
		duration_ms INTEGER DEFAULT 0,
		success INTEGER NOT NULL,
		error_msg TEXT,
		client TEXT DEFAULT 'Unknown',
		requested_model TEXT DEFAULT '',
		ttft_ms INTEGER DEFAULT 0,
		status_code INTEGER DEFAULT 0,
		source TEXT DEFAULT 'gateway',
		external_id TEXT DEFAULT '',
		attempts_json TEXT DEFAULT ''
	);
	CREATE TABLE providers (
		id TEXT PRIMARY KEY,
		name TEXT NOT NULL,
		provider_type TEXT NOT NULL,
		enabled INTEGER NOT NULL DEFAULT 1,
		sort_order INTEGER NOT NULL DEFAULT 0,
		settings_config TEXT NOT NULL,
		updated_at INTEGER NOT NULL
	);
	CREATE TABLE gateway_secrets (
		key TEXT PRIMARY KEY,
		value TEXT NOT NULL,
		updated_at INTEGER NOT NULL
	);
	`
	if _, err := db.Exec(legacySchema); err != nil {
		t.Fatalf("create legacy schema: %v", err)
	}

	now := time.Now().UTC()
	_, err = db.Exec(`
		INSERT INTO requests (timestamp, date, hour, provider, model, prompt_tokens, completion_tokens, total_tokens, duration_ms, success, client, requested_model, status_code, source)
		VALUES (?, ?, ?, 'google-gemini', 'gemini-2.5-flash', 120, 48, 168, 412, 1, 'Claude Code', 'auto', 200, 'gateway')
	`, now.Format("2006-01-02 15:04:05"), now.Format("2006-01-02"), now.Format("2006-01-02 15"))
	if err != nil {
		t.Fatalf("insert legacy request: %v", err)
	}

	// Simulate v0.1.16 provider where chat model passed and multimodal models recorded legacy chat-probe failures.
	legacySettings := map[string]interface{}{
		"auth_type": "api_key",
		"api_key":   "AIza-legacy-upgrade-secret",
		"models":    []string{"gemini-2.5-flash", "imagen-3.0-generate-002", "gemini-2.5-flash-preview-tts"},
		"model_status": map[string]interface{}{
			"gemini-2.5-flash":             map[string]interface{}{"available": true, "latency_ms": 210},
			"imagen-3.0-generate-002":      map[string]interface{}{"available": false, "disabled": false, "error": "HTTP 400: model does not support generateContent"},
			"gemini-2.5-flash-preview-tts": map[string]interface{}{"available": false, "disabled": false, "error": ""},
		},
	}
	settingsBytes, _ := json.Marshal(legacySettings)
	if _, err := db.Exec(`INSERT INTO providers (id, name, provider_type, enabled, sort_order, settings_config, updated_at) VALUES ('google-gemini', 'google-gemini', 'google_ai_studio', 1, 0, ?, ?)`, string(settingsBytes), now.Unix()); err != nil {
		t.Fatalf("insert legacy provider: %v", err)
	}
	for k, v := range map[string]string{
		"providers_migrated": "1",
		"gateway_api_key":    "lpw-legacy-master-key",
		"active_providers":   `["google-gemini"]`,
	} {
		if _, err := db.Exec(`INSERT INTO gateway_secrets (key, value, updated_at) VALUES (?, ?, ?)`, k, v, now.Unix()); err != nil {
			t.Fatalf("insert legacy secret %s: %v", k, err)
		}
	}
	_ = db.Close()

	// 4. Boot current Gateway against the v0.1.16 directory.
	gw, err := SetupWithOptions(cfgPath, Options{AppMode: "desktop", UpgradedFrom: "0.1.16"})
	if err != nil {
		t.Fatalf("SetupWithOptions failed on v0.1.16 data dir: %v", err)
	}
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_ = gw.Shutdown(ctx)
	}()

	// Verify secrets & config survived upgrade intact.
	if gw.Config.APIKey != "lpw-legacy-master-key" {
		t.Fatalf("gateway API key lost on upgrade: got %q", gw.Config.APIKey)
	}
	if len(gw.Config.Providers) != 1 || gw.Config.Providers[0].APIKey != "AIza-legacy-upgrade-secret" {
		t.Fatalf("provider secrets lost on upgrade: %+v", gw.Config.Providers)
	}
	if gotLang := config.LoadUISettings().Language; gotLang != "zh" {
		t.Fatalf("ui language changed on upgrade: got %q, want zh", gotLang)
	}
	// Verify config.toml remained free of plaintext secrets.
	if rawToml, err := os.ReadFile(cfgPath); err == nil {
		if strings.Contains(string(rawToml), "AIza-legacy-upgrade-secret") || strings.Contains(string(rawToml), "lpw-legacy-master-key") {
			t.Fatal("plaintext secret leaked into config.toml during upgrade")
		}
	}

	// Verify historical v0.1.16 request migrated cleanly with default modality='chat' and preserves SetupActivity.
	logsRes := gw.MetricsMgr.QueryLogsWithFilters(1, 20, "", "", "", "", "", "chat", "all", "")
	if logsRes.Total != 1 || len(logsRes.Items) != 1 {
		t.Fatalf("expected 1 migrated chat log row, got total=%d items=%d", logsRes.Total, len(logsRes.Items))
	}
	if logsRes.Items[0].Modality != "chat" || logsRes.Items[0].Model != "gemini-2.5-flash" {
		t.Fatalf("unexpected migrated log row: %+v", logsRes.Items[0])
	}
	dash := gw.MetricsMgr.GetDashboardData(gw.Config)
	if dash.SetupActivity == nil || !dash.SetupActivity.ClientSucceeded {
		t.Fatalf("expected legacy client traffic to mark SetupActivity.ClientSucceeded=true, got %+v", dash.SetupActivity)
	}

	// Verify new SQLite tables (media_tasks & mcp_servers) were created and are writable.
	if err := gw.MetricsMgr.SaveMediaTask(&model.MediaTask{
		ID:       "upgrade-task-1",
		Modality: "video",
		Provider: "google-gemini",
		Model:    "veo-2.0-generate-001",
		Status:   "queued",
	}); err != nil {
		t.Fatalf("media_tasks table failed after upgrade: %v", err)
	}
	if list, err := gw.MetricsMgr.ListMCPServers(); err != nil || len(list) != 0 {
		t.Fatalf("mcp_servers table failed after upgrade: list=%v err=%v", list, err)
	}

	// Verify legacy chat-probe failures on multimodal models do NOT block multimodal availability in /api/models.
	req := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:18416/api/models", nil)
	req.Host = "127.0.0.1:18416"
	req.RemoteAddr = "127.0.0.1:54321"
	rec := httptest.NewRecorder()
	gw.HttpServer.Handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/models status = %d: %s", rec.Code, rec.Body.String())
	}
	var modelsResp struct {
		Data []struct {
			ID        string `json:"id"`
			Available bool   `json:"available"`
			Modality  string `json:"modality"`
		} `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &modelsResp); err != nil {
		t.Fatalf("decode /api/models: %v", err)
	}
	availByID := make(map[string]bool, len(modelsResp.Data))
	for _, m := range modelsResp.Data {
		availByID[m.ID] = m.Available
	}
	for _, wantID := range []string{"gemini-2.5-flash", "imagen-3.0-generate-002", "gemini-2.5-flash-preview-tts"} {
		if !availByID[wantID] {
			t.Fatalf("expected %q to be available after v0.1.16 upgrade, got map=%v", wantID, availByID)
		}
	}

	// Verify v0.1.16 backup (without mcp_servers) parses and merges cleanly without error.
	legacyBackupBytes, _, err := config.ExportEncryptedBackup(gw.Config, "upgrade-pass-1234", true)
	if err != nil {
		t.Fatalf("export backup: %v", err)
	}
	if _, payload, err := config.ParseAndDecryptBackup(legacyBackupBytes, "upgrade-pass-1234"); err != nil {
		t.Fatalf("decrypt v0.1.16 backup: %v", err)
	} else if len(payload.Providers) != 1 {
		t.Fatalf("expected 1 provider in decrypted backup, got %d", len(payload.Providers))
	}

	// Verify TriggerHealthCheck skips pure-media providers without probing them as chat.
	cfgWithMedia := gw.Config.Clone()
	cfgWithMedia.Providers = append(cfgWithMedia.Providers, config.ProviderConfig{
		Name:   "fal-media",
		Type:   "fal",
		APIKey: "fal-key",
		Models: []string{"fal-ai/flux/schnell"},
	})
	cfgWithMedia.ActiveProviders = append(cfgWithMedia.ActiveProviders, "fal-media")
	hcRes := gw.MetricsMgr.TriggerHealthCheck(context.Background(), cfgWithMedia, &http.Client{Timeout: 50 * time.Millisecond}, map[string]adapter.UpstreamAdapter{})
	if !strings.Contains(hcRes["fal-media"], "SKIPPED") {
		t.Fatalf("expected pure-media provider to be SKIPPED in TriggerHealthCheck, got %q", hcRes["fal-media"])
	}

	// Verify updater asset names expected by installed v0.1.16 clients remain intact.
	expectedAssets := map[[3]string]string{
		{"desktop", "darwin", "arm64"}:  "openlapwing-desktop-macos.zip",
		{"desktop", "darwin", "amd64"}:  "openlapwing-desktop-macos.zip",
		{"desktop", "windows", "amd64"}: "openlapwing-desktop-windows-x64.exe",
		{"cli", "darwin", "arm64"}:      "openlapwing-cli-macos",
		{"cli", "linux", "amd64"}:       "openlapwing-cli-linux-x64",
		{"cli", "windows", "amd64"}:     "openlapwing-cli-windows-x64.exe",
	}
	for k, want := range expectedAssets {
		if got := updater.ExpectedAssetName(k[0], k[1], k[2]); got != want {
			t.Fatalf("ExpectedAssetName(%v) = %q, want %q", k, got, want)
		}
	}
}
