package config

import (
	"database/sql"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	_ "modernc.org/sqlite"
)

func TestFileAPIKey(t *testing.T) {
	t.Setenv("GATEWAY_API_KEY", "")
	dst := &Config{}
	mergeConfig(dst, Config{APIKey: "test"})
	if dst.APIKey != "test" {
		t.Fatal("key dropped")
	}
}

func TestProviderConfigEffectiveAuthType(t *testing.T) {
	tests := []struct {
		name string
		prov ProviderConfig
		want string
	}{
		{"explicit credentials_json", ProviderConfig{AuthType: "CREDENTIALS_JSON", APIKey: "k"}, "credentials_json"},
		{"explicit api_key", ProviderConfig{AuthType: "api_key", CredentialsJSON: `{"type":"service_account"}`}, "api_key"},
		{"inferred credentials_json", ProviderConfig{CredentialsJSON: `{"type":"service_account"}`}, "credentials_json"},
		{"both present without auth_type", ProviderConfig{APIKey: "k", CredentialsJSON: `{"type":"service_account"}`}, "api_key"},
		{"empty defaults to api_key", ProviderConfig{}, "api_key"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.prov.EffectiveAuthType(); got != tc.want {
				t.Fatalf("got %q, want %q", got, tc.want)
			}
		})
	}
}

func TestStoreRoundTripAndClonePreservesVertexAuthFields(t *testing.T) {
	tmpDir := t.TempDir()
	dbPath := filepath.Join(tmpDir, "gateway.db")
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	creds := `{"type":"service_account","project_id":"demo-proj","client_email":"sa@demo-proj.iam.gserviceaccount.com","private_key":"pem"}`
	orig := &Config{
		Port:            "8088",
		ActiveProviders: []string{"gcp"},
		Providers: []ProviderConfig{
			{
				Name:            "gcp",
				Type:            "gcp_vertex_ai",
				AuthType:        "credentials_json",
				ProjectID:       "demo-proj",
				Location:        "us-central1",
				CredentialsJSON: creds,
				Models:          []string{"gemini-2.5-flash"},
			},
		},
	}

	cloned := orig.Clone()
	if cloned.Providers[0].AuthType != "credentials_json" ||
		cloned.Providers[0].CredentialsJSON != creds ||
		cloned.Providers[0].Location != "us-central1" {
		t.Fatalf("Clone dropped vertex fields: %+v", cloned.Providers[0])
	}
	cloned.Providers[0].Location = "eu"
	if orig.Providers[0].Location != "us-central1" {
		t.Fatal("Clone mutated original config")
	}

	if err := SaveSecretsAndProvidersToDB(db, dbPath, orig, false); err != nil {
		t.Fatalf("SaveSecretsAndProvidersToDB failed: %v", err)
	}

	loaded := &Config{}
	if err := LoadSecretsAndProvidersFromDB(db, loaded); err != nil {
		t.Fatalf("LoadSecretsAndProvidersFromDB failed: %v", err)
	}
	if len(loaded.Providers) != 1 {
		t.Fatalf("expected 1 provider, got %d", len(loaded.Providers))
	}
	got := loaded.Providers[0]
	if got.AuthType != "credentials_json" || got.CredentialsJSON != creds || got.Location != "us-central1" {
		t.Fatalf("DB roundtrip lost vertex fields: %+v", got)
	}

	legacyToml := filepath.Join(tmpDir, "legacy.toml")
	if err := os.WriteFile(legacyToml, []byte("credentials_json = 'secret'\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if !fileHasLegacySecrets(legacyToml) {
		t.Fatal("expected fileHasLegacySecrets to detect credentials_json =")
	}
}

func TestDefaultProxyURLEmptyAutoAndNoHardcodedProjectID(t *testing.T) {
	tmpDir := t.TempDir()
	t.Setenv("HTTP_PROXY_URL", "")
	t.Setenv("GCP_PROJECT_ID", "")
	t.Setenv("GATEWAY_HOME", tmpDir)
	t.Setenv("GATEWAY_DATA_DIR", tmpDir)
	t.Setenv("GATEWAY_CONFIG", filepath.Join(tmpDir, "nonexistent.toml"))

	cfg, err := LoadConfig("")
	if err != nil {
		t.Fatalf("LoadConfig failed: %v", err)
	}
	if cfg.ProxyURL != "" {
		t.Fatalf("expected empty default ProxyURL (auto system/env/direct), got %q", cfg.ProxyURL)
	}
	for _, p := range cfg.Providers {
		if p.Name == "gcp" && p.ProjectID != "" {
			t.Fatalf("expected empty default ProjectID for gcp provider, got %q", p.ProjectID)
		}
	}

	// Explicit HTTP_PROXY_URL env override continues to work.
	t.Setenv("HTTP_PROXY_URL", "http://127.0.0.1:7890")
	cfgEnv, err := LoadConfig("")
	if err != nil {
		t.Fatalf("LoadConfig with HTTP_PROXY_URL failed: %v", err)
	}
	if cfgEnv.ProxyURL != "http://127.0.0.1:7890" {
		t.Fatalf("expected HTTP_PROXY_URL override preserved, got %q", cfgEnv.ProxyURL)
	}
}

func TestSaveConfigOmitsEmptyAPIKeyAndLegacySecretDetection(t *testing.T) {
	tmpDir := t.TempDir()
	t.Setenv("GATEWAY_DATA_DIR", tmpDir)
	cfgPath := filepath.Join(tmpDir, "config.toml")

	cfg := &Config{
		Host:         "127.0.0.1",
		Port:         "8088",
		ProxyURL:     "http://127.0.0.1:7890",
		APIKey:       "sk-secret-must-not-write",
		DefaultModel: "gemini-3.8-flash",
	}
	if err := SaveConfig(cfgPath, cfg); err != nil {
		t.Fatalf("SaveConfig failed: %v", err)
	}
	b, err := os.ReadFile(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	content := string(b)
	if strings.Contains(content, "api_key") {
		t.Fatalf("expected SaveConfig to omit empty api_key, got:\n%s", content)
	}
	if fileHasLegacySecrets(cfgPath) {
		t.Fatalf("saved clean config.toml should not trigger fileHasLegacySecrets:\n%s", content)
	}

	emptyKeyToml := filepath.Join(tmpDir, "empty_key.toml")
	if err := os.WriteFile(emptyKeyToml, []byte("host = '127.0.0.1'\napi_key = ''\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if fileHasLegacySecrets(emptyKeyToml) {
		t.Fatal("empty api_key = '' must not trigger fileHasLegacySecrets")
	}

	realKeyToml := filepath.Join(tmpDir, "real_key.toml")
	if err := os.WriteFile(realKeyToml, []byte("api_key = 'sk-real'\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if !fileHasLegacySecrets(realKeyToml) {
		t.Fatal("non-empty api_key must trigger fileHasLegacySecrets")
	}
}

func TestSaveSecretsUsesLightweightJSONSnapshotsMax10(t *testing.T) {
	tmpDir := t.TempDir()
	dbPath := filepath.Join(tmpDir, "gateway.db")
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	cfg := &Config{
		Port:            "8088",
		APIKey:          "sk-gw-123",
		ActiveProviders: []string{"aistudio"},
		Providers: []ProviderConfig{
			{
				Name:   "aistudio",
				Type:   "google_ai_studio",
				APIKey: "sk-ai-456",
				Models: []string{"gemini-2.5-flash"},
			},
		},
	}

	for i := 0; i < 12; i++ {
		if err := SaveSecretsAndProvidersToDB(db, dbPath, cfg, true); err != nil {
			t.Fatalf("SaveSecretsAndProvidersToDB #%d failed: %v", i, err)
		}
	}

	backupsDir := GetBackupsDir(dbPath)
	entries, err := os.ReadDir(backupsDir)
	if err != nil {
		t.Fatalf("ReadDir backups failed: %v", err)
	}
	var jsonCount, dbCount int
	var latestPath string
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), "providers-") && strings.HasSuffix(e.Name(), ".json") {
			jsonCount++
			latestPath = filepath.Join(backupsDir, e.Name())
		}
		if strings.HasSuffix(e.Name(), ".db") {
			dbCount++
		}
	}
	if dbCount != 0 {
		t.Fatalf("expected 0 full-DB VACUUM INTO backups from SaveSecretsAndProvidersToDB, got %d", dbCount)
	}
	if jsonCount != MaxDBBackups {
		t.Fatalf("expected %d lightweight JSON snapshot backups, got %d", MaxDBBackups, jsonCount)
	}
	if runtime.GOOS != "windows" {
		info, err := os.Stat(latestPath)
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode().Perm() != 0600 {
			t.Fatalf("expected 0600 perms on JSON backup, got %o", info.Mode().Perm())
		}
	}
	raw, err := os.ReadFile(latestPath)
	if err != nil {
		t.Fatal(err)
	}
	var snap configSnapshotBackup
	if err := json.Unmarshal(raw, &snap); err != nil {
		t.Fatalf("invalid JSON backup: %v", err)
	}
	if snap.APIKey != "sk-gw-123" || len(snap.Providers) != 1 || snap.Providers[0].APIKey != "sk-ai-456" {
		t.Fatalf("unexpected JSON backup contents: %+v", snap)
	}
}

func TestSaveUISettingsAtomicAndHomeDirFallback(t *testing.T) {
	tmpDir := t.TempDir()
	t.Setenv("GATEWAY_ENV", "")
	t.Setenv("GATEWAY_HOME", "")
	t.Setenv("GATEWAY_DATA_DIR", tmpDir)

	for _, lang := range SupportedUILanguages {
		if err := SaveUISettings(UISettings{Language: lang}); err != nil {
			t.Fatalf("SaveUISettings(%q) failed: %v", lang, err)
		}
		got := LoadUISettings()
		if got.Language != lang {
			t.Fatalf("expected %q, got %q", lang, got.Language)
		}
	}

	if err := SaveUISettings(UISettings{Language: "pt-BR"}); err != nil {
		t.Fatalf("SaveUISettings(pt-BR) failed: %v", err)
	}
	if got := LoadUISettings().Language; got != "pt" {
		t.Fatalf("expected normalized pt, got %q", got)
	}

	if err := SaveUISettings(UISettings{Language: "de-DE"}); err != nil {
		t.Fatalf("SaveUISettings(de-DE) failed: %v", err)
	}
	if got := LoadUISettings().Language; got != "de" {
		t.Fatalf("expected normalized de, got %q", got)
	}

	for _, rawTW := range []string{"zh-TW", "zh-HK", "zh-MO", "zh-Hant", "zh-Hant-TW", "zh_HK.UTF-8"} {
		if err := SaveUISettings(UISettings{Language: rawTW}); err != nil {
			t.Fatalf("SaveUISettings(%q) failed: %v", rawTW, err)
		}
		if got := LoadUISettings().Language; got != "zh-TW" {
			t.Fatalf("expected normalized zh-TW for %q, got %q", rawTW, got)
		}
	}

	if err := SaveUISettings(UISettings{Language: "zh-CN"}); err != nil {
		t.Fatalf("SaveUISettings(zh-CN) failed: %v", err)
	}
	if got := LoadUISettings().Language; got != "zh" {
		t.Fatalf("expected normalized zh for zh-CN, got %q", got)
	}

	if err := SaveUISettings(UISettings{Language: "sv-SE"}); err != nil {
		t.Fatalf("SaveUISettings(sv-SE) failed: %v", err)
	}
	if got := LoadUISettings().Language; got != "en" {
		t.Fatalf("expected unsupported language fallback to en, got %q", got)
	}

	t.Setenv("LC_ALL", "ru_RU.UTF-8")
	if got := DetectSystemLanguage(); got != "ru" {
		t.Fatalf("expected DetectSystemLanguage ru, got %q", got)
	}
	t.Setenv("LC_ALL", "ja_JP.UTF-8")
	if got := DetectSystemLanguage(); got != "ja" {
		t.Fatalf("expected DetectSystemLanguage ja, got %q", got)
	}
	t.Setenv("LC_ALL", "tr_TR.UTF-8")
	if got := DetectSystemLanguage(); got != "tr" {
		t.Fatalf("expected DetectSystemLanguage tr, got %q", got)
	}
	for _, tc := range []struct {
		env  string
		want string
	}{
		{"zh_TW.UTF-8", "zh-TW"},
		{"zh_HK.UTF-8", "zh-TW"},
		{"zh-Hant-TW", "zh-TW"},
		{"zh_CN.UTF-8", "zh"},
		{"de_DE.UTF-8", "de"},
		{"nl_NL.UTF-8", "nl"},
		{"id_ID.UTF-8", "id"},
		{"fi_FI.UTF-8", "fi"},
	} {
		t.Setenv("LC_ALL", tc.env)
		if got := DetectSystemLanguage(); got != tc.want {
			t.Fatalf("expected DetectSystemLanguage(%q) = %q, got %q", tc.env, tc.want, got)
		}
	}

	t.Setenv("LC_ALL", "")
	t.Setenv("LC_MESSAGES", "")
	t.Setenv("LANG", "")
	t.Setenv("LANGUAGE", "sv_SE:zh_HK:en_US")
	if got := DetectSystemLanguage(); got != "zh-TW" {
		t.Fatalf("expected DetectSystemLanguage via LANGUAGE=sv_SE:zh_HK:en_US to return zh-TW, got %q", got)
	}

	t.Setenv("HOME", "")
	t.Setenv("USERPROFILE", filepath.Join(tmpDir, "winprofile"))
	if h := getHomeDir(); h == "" {
		t.Fatal("expected getHomeDir to fall back to USERPROFILE when HOME is empty")
	}
}

func TestLaunchAtLoginEscapingAndLabelAlignment(t *testing.T) {
	tmpHome := t.TempDir()
	plistDir := filepath.Join(tmpHome, "Library", "LaunchAgents")
	if err := os.MkdirAll(plistDir, 0755); err != nil {
		t.Fatal(err)
	}

	exeWithSpecials := `/Applications/Lapwing & <Gateway>.app/Contents/MacOS/Lapwing`
	if err := syncDarwinLaunchAtLogin(tmpHome, exeWithSpecials, true); err != nil {
		t.Fatalf("syncDarwinLaunchAtLogin enable failed: %v", err)
	}
	plistPath := filepath.Join(plistDir, macLaunchAgentLabel+".plist")
	plistBytes, err := os.ReadFile(plistPath)
	if err != nil {
		t.Fatal(err)
	}
	plistStr := string(plistBytes)
	if !strings.Contains(plistStr, "<string>net.freellm.lapwing</string>") {
		t.Fatalf("plist Label not aligned with CFBundleIdentifier:\n%s", plistStr)
	}
	if !strings.Contains(plistStr, "<key>AssociatedBundleIdentifiers</key>") {
		t.Fatalf("plist missing AssociatedBundleIdentifiers for macOS Login Items icon association:\n%s", plistStr)
	}
	if !isBundledDarwinAppExecutable(exeWithSpecials) || isBundledDarwinAppExecutable("/opt/lapwing/bin/lapwing-desktop") {
		t.Fatalf("unexpected isBundledDarwinAppExecutable classification")
	}
	if !strings.Contains(plistStr, "Lapwing &amp; &lt;Gateway&gt;.app") {
		t.Fatalf("plist exe path not XML-escaped:\n%s", plistStr)
	}
	if err := syncDarwinLaunchAtLogin(tmpHome, exeWithSpecials, false); err != nil {
		t.Fatalf("syncDarwinLaunchAtLogin disable failed: %v", err)
	}
	if _, err := os.Stat(plistPath); !os.IsNotExist(err) {
		t.Fatal("expected plist to be removed when disabled")
	}

	xdgDir := filepath.Join(tmpHome, ".xdg")
	if err := syncLinuxLaunchAtLogin(tmpHome, xdgDir, "/opt/ai%gateway/bin", true); err != nil {
		t.Fatalf("syncLinuxLaunchAtLogin enable failed: %v", err)
	}
	desktopPath := filepath.Join(xdgDir, "autostart", "lapwing.desktop")
	desktopBytes, err := os.ReadFile(desktopPath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(desktopBytes), `Exec="/opt/ai%%gateway/bin"`) {
		t.Fatalf("expected %% escaped as %%%% in Linux desktop entry, got:\n%s", string(desktopBytes))
	}
	if err := syncLinuxLaunchAtLogin(tmpHome, xdgDir, "/opt/ai%gateway/bin", false); err != nil {
		t.Fatalf("syncLinuxLaunchAtLogin disable failed: %v", err)
	}
	if _, err := os.Stat(desktopPath); !os.IsNotExist(err) {
		t.Fatal("expected desktop file removed when disabled")
	}
}

func TestLaunchAtLoginSkipsRewriteWhenUnchangedAndUpdatesOnMove(t *testing.T) {
	tmpHome := t.TempDir()
	past := time.Date(2024, 1, 2, 3, 4, 5, 0, time.UTC)

	// macOS LaunchAgent: second sync with same exe must be a no-op (same file & mtime).
	exe1 := `/Applications/Lapwing.app/Contents/MacOS/Lapwing`
	if err := syncDarwinLaunchAtLogin(tmpHome, exe1, true); err != nil {
		t.Fatalf("initial darwin sync failed: %v", err)
	}
	plistPath := filepath.Join(tmpHome, "Library", "LaunchAgents", macLaunchAgentLabel+".plist")
	if err := os.Chtimes(plistPath, past, past); err != nil {
		t.Fatalf("chtimes plist failed: %v", err)
	}
	beforeDarwin, err := os.Stat(plistPath)
	if err != nil {
		t.Fatalf("stat plist before failed: %v", err)
	}

	if err := syncDarwinLaunchAtLogin(tmpHome, exe1, true); err != nil {
		t.Fatalf("repeat darwin sync failed: %v", err)
	}
	afterDarwin, err := os.Stat(plistPath)
	if err != nil {
		t.Fatalf("stat plist after failed: %v", err)
	}
	if !os.SameFile(beforeDarwin, afterDarwin) || !afterDarwin.ModTime().Equal(past) {
		t.Fatalf("expected unchanged darwin plist not to be rewritten (sameFile=%v, modTime=%v vs %v)",
			os.SameFile(beforeDarwin, afterDarwin), afterDarwin.ModTime(), past)
	}

	// Moving app to a new path must update the plist.
	exe2 := `/Users/tester/Applications/Lapwing.app/Contents/MacOS/Lapwing`
	if err := syncDarwinLaunchAtLogin(tmpHome, exe2, true); err != nil {
		t.Fatalf("moved darwin sync failed: %v", err)
	}
	updatedPlist, err := os.ReadFile(plistPath)
	if err != nil {
		t.Fatalf("read updated plist failed: %v", err)
	}
	if !strings.Contains(string(updatedPlist), exe2) {
		t.Fatalf("expected updated plist to contain new exe %q, got:\n%s", exe2, string(updatedPlist))
	}

	// Linux XDG autostart: second sync with same exe must be a no-op (same file & mtime).
	xdgDir := filepath.Join(tmpHome, ".xdg")
	linuxExe1 := "/usr/local/bin/lapwing-desktop"
	if err := syncLinuxLaunchAtLogin(tmpHome, xdgDir, linuxExe1, true); err != nil {
		t.Fatalf("initial linux sync failed: %v", err)
	}
	desktopPath := filepath.Join(xdgDir, "autostart", "lapwing.desktop")
	if err := os.Chtimes(desktopPath, past, past); err != nil {
		t.Fatalf("chtimes desktop failed: %v", err)
	}
	beforeLinux, err := os.Stat(desktopPath)
	if err != nil {
		t.Fatalf("stat desktop before failed: %v", err)
	}

	if err := syncLinuxLaunchAtLogin(tmpHome, xdgDir, linuxExe1, true); err != nil {
		t.Fatalf("repeat linux sync failed: %v", err)
	}
	afterLinux, err := os.Stat(desktopPath)
	if err != nil {
		t.Fatalf("stat desktop after failed: %v", err)
	}
	if !os.SameFile(beforeLinux, afterLinux) || !afterLinux.ModTime().Equal(past) {
		t.Fatalf("expected unchanged linux desktop file not to be rewritten (sameFile=%v, modTime=%v vs %v)",
			os.SameFile(beforeLinux, afterLinux), afterLinux.ModTime(), past)
	}

	// Moving Linux binary must update the desktop entry.
	linuxExe2 := "/opt/lapwing/lapwing-desktop"
	if err := syncLinuxLaunchAtLogin(tmpHome, xdgDir, linuxExe2, true); err != nil {
		t.Fatalf("moved linux sync failed: %v", err)
	}
	updatedDesktop, err := os.ReadFile(desktopPath)
	if err != nil {
		t.Fatalf("read updated desktop failed: %v", err)
	}
	if !strings.Contains(string(updatedDesktop), linuxExe2) {
		t.Fatalf("expected updated desktop entry to contain new exe %q, got:\n%s", linuxExe2, string(updatedDesktop))
	}
}

func TestTelemetryEnabledDefaultsCloneSaveLoadAndBackup(t *testing.T) {
	var nilCfg *Config
	if !nilCfg.IsTelemetryEnabled() {
		t.Fatal("nil Config.IsTelemetryEnabled() must default to true")
	}
	emptyCfg := &Config{}
	if !emptyCfg.IsTelemetryEnabled() {
		t.Fatal("nil TelemetryEnabled field must default to true")
	}

	orig := &Config{
		Host:             "127.0.0.1",
		Port:             "8399",
		DefaultModel:     "auto",
		TelemetryEnabled: BoolPtr(false),
	}
	if orig.IsTelemetryEnabled() {
		t.Fatal("expected IsTelemetryEnabled() == false when explicitly disabled")
	}
	cloned := orig.Clone()
	if cloned.IsTelemetryEnabled() {
		t.Fatal("Clone() dropped TelemetryEnabled=false")
	}
	*cloned.TelemetryEnabled = true
	if orig.IsTelemetryEnabled() {
		t.Fatal("Clone() aliased TelemetryEnabled pointer with original config")
	}

	tmpDir := t.TempDir()
	t.Setenv("GATEWAY_HOME", tmpDir)
	t.Setenv("GATEWAY_DATA_DIR", tmpDir)
	cfgPath := filepath.Join(tmpDir, "config.toml")
	t.Setenv("GATEWAY_CONFIG", cfgPath)

	// Missing file defaults TelemetryEnabled to true.
	defaultLoaded, err := LoadConfig(cfgPath)
	if err != nil {
		t.Fatalf("LoadConfig default failed: %v", err)
	}
	if !defaultLoaded.IsTelemetryEnabled() {
		t.Fatal("expected LoadConfig default TelemetryEnabled to be true")
	}

	// Save false and reload -> must persist as false.
	defaultLoaded.TelemetryEnabled = BoolPtr(false)
	if err := SaveConfig(cfgPath, defaultLoaded); err != nil {
		t.Fatalf("SaveConfig(false) failed: %v", err)
	}
	reloadedFalse, err := LoadConfig(cfgPath)
	if err != nil {
		t.Fatalf("LoadConfig after false save failed: %v", err)
	}
	if reloadedFalse.IsTelemetryEnabled() {
		t.Fatal("expected reloaded TelemetryEnabled to be false")
	}

	// Backup round-trip in replace mode preserves TelemetryEnabled=false.
	rawBackup, _, err := ExportEncryptedBackup(reloadedFalse, "", false)
	if err != nil {
		t.Fatalf("ExportEncryptedBackup failed: %v", err)
	}
	_, payload, err := ParseAndDecryptBackup(rawBackup, "")
	if err != nil {
		t.Fatalf("ParseAndDecryptBackup failed: %v", err)
	}
	merged, err := MergeImportedConfig(&Config{TelemetryEnabled: BoolPtr(true)}, payload, "replace", false)
	if err != nil {
		t.Fatalf("MergeImportedConfig failed: %v", err)
	}
	if merged.IsTelemetryEnabled() {
		t.Fatal("expected backup replace to preserve TelemetryEnabled=false")
	}
}

func TestProviderHasRequiredCredentialsAndSanitizeActiveProviders(t *testing.T) {
	cases := []struct {
		name string
		prov ProviderConfig
		want bool
	}{
		{"empty gcp api_key", ProviderConfig{Name: "gcp", Type: "gcp_vertex_ai", AuthType: "api_key"}, false},
		{"empty gcp credentials_json", ProviderConfig{Name: "gcp", Type: "gcp_vertex_ai", AuthType: "credentials_json"}, false},
		{"gcp with api_key but credentials_json mode", ProviderConfig{Name: "gcp", Type: "gcp_vertex_ai", AuthType: "credentials_json", APIKey: "sk-1"}, false},
		{"gcp with credentials_json", ProviderConfig{Name: "gcp", Type: "gcp_vertex_ai", AuthType: "credentials_json", CredentialsJSON: `{"type":"service_account"}`}, true},
		{"gcp with api_key", ProviderConfig{Name: "gcp", Type: "gcp_vertex_ai", AuthType: "api_key", APIKey: "AIza-test"}, true},
		{"empty aistudio", ProviderConfig{Name: "aistudio", Type: "google_ai_studio"}, false},
		{"empty aistudio with localhost url still rejected", ProviderConfig{Name: "aistudio", Type: "google_ai_studio", BaseURL: "http://127.0.0.1:11434"}, false},
		{"keyed aistudio", ProviderConfig{Name: "aistudio", Type: "google_ai_studio", APIKey: "AIza-test"}, true},
		{"keyless remote openai", ProviderConfig{Name: "nim", Type: "openai_chat", Source: SourceFreeLLMCurated, BaseURL: "https://integrate.api.nvidia.com/v1"}, false},
		{"keyed remote openai", ProviderConfig{Name: "nim", Type: "openai_chat", Source: SourceFreeLLMCurated, BaseURL: "https://integrate.api.nvidia.com/v1", APIKey: "nvapi-123"}, true},
		{"local ollama 127.0.0.1 no auth", ProviderConfig{Name: "ollama", Type: "openai_chat", BaseURL: "http://127.0.0.1:11434/v1"}, true},
		{"local lmstudio localhost no auth", ProviderConfig{Name: "lmstudio", Type: "openai_chat", BaseURL: "http://localhost:1234/v1"}, true},
		{"local ipv6 loopback no auth", ProviderConfig{Name: "vllm", Type: "openai_chat", BaseURL: "http://[::1]:8000/v1"}, true},
		{"local dot-local mdns no auth", ProviderConfig{Name: "macmini", Type: "openai_chat", BaseURL: "http://studio.local:11434/v1"}, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.prov.HasRequiredCredentials(); got != tc.want {
				t.Fatalf("HasRequiredCredentials() = %v, want %v (prov=%+v)", got, tc.want, tc.prov)
			}
		})
	}

	// Explicit ActiveProviders strips keyless entries while preserving keyed and local loopback providers.
	cfg := &Config{
		ActiveProviders: []string{"gcp", "aistudio", "nim-empty", "nim-keyed", "ollama"},
		Providers: []ProviderConfig{
			{Name: "gcp", Type: "gcp_vertex_ai"},
			{Name: "aistudio", Type: "google_ai_studio"},
			{Name: "nim-empty", Type: "openai_chat", Source: SourceFreeLLMCurated, BaseURL: "https://integrate.api.nvidia.com/v1"},
			{Name: "nim-keyed", Type: "openai_chat", Source: SourceFreeLLMCurated, BaseURL: "https://integrate.api.nvidia.com/v1", APIKey: "nvapi-ok"},
			{Name: "ollama", Type: "openai_chat", BaseURL: "http://127.0.0.1:11434/v1"},
		},
	}
	if !cfg.SanitizeActiveProviders() {
		t.Fatal("expected SanitizeActiveProviders to report changed=true")
	}
	if got := strings.Join(cfg.ActiveProviders, ","); got != "nim-keyed,ollama" {
		t.Fatalf("expected ActiveProviders=[nim-keyed ollama], got %v", cfg.ActiveProviders)
	}
	if cfg.SanitizeActiveProviders() {
		t.Fatal("second SanitizeActiveProviders should be idempotent (changed=false)")
	}

	// ActiveProviders == nil materializes an explicit slice excluding keyless providers.
	cfgNil := &Config{
		ActiveProviders: nil,
		Providers: []ProviderConfig{
			{Name: "gcp", Type: "gcp_vertex_ai"},
			{Name: "ok", Type: "openai_chat", BaseURL: "https://api.example.com/v1", APIKey: "sk-1"},
		},
	}
	if !cfgNil.SanitizeActiveProviders() {
		t.Fatal("expected nil ActiveProviders with unconfigured provider to materialize and report changed=true")
	}
	if cfgNil.ActiveProviders == nil || len(cfgNil.ActiveProviders) != 1 || cfgNil.ActiveProviders[0] != "ok" {
		t.Fatalf("expected ActiveProviders=[ok], got %#v", cfgNil.ActiveProviders)
	}
}

func TestLaunchAtLoginDefaultsTrueAndPreservesExplicitFalse(t *testing.T) {
	tmpDir := t.TempDir()
	t.Setenv("GATEWAY_DATA_DIR", tmpDir)
	cfgPath := filepath.Join(tmpDir, "config.toml")

	// Fresh config with no config.toml defaults launch_at_login to true.
	fresh, err := LoadConfig(cfgPath)
	if err != nil {
		t.Fatalf("LoadConfig failed: %v", err)
	}
	if !fresh.IsLaunchAtLoginEnabled() {
		t.Fatalf("expected fresh config LaunchAtLogin default to true, got false (%v)", fresh.LaunchAtLogin)
	}

	// Explicit false persists across SaveConfig -> LoadConfig and Clone.
	fresh.LaunchAtLogin = BoolPtr(false)
	cloned := fresh.Clone()
	if cloned.IsLaunchAtLoginEnabled() {
		t.Fatal("Clone() dropped LaunchAtLogin=false")
	}
	if err := SaveConfig(cfgPath, fresh); err != nil {
		t.Fatalf("SaveConfig failed: %v", err)
	}
	reloaded, err := LoadConfig(cfgPath)
	if err != nil {
		t.Fatalf("LoadConfig reload failed: %v", err)
	}
	if reloaded.IsLaunchAtLoginEnabled() {
		t.Fatalf("expected persisted launch_at_login=false to stay false after reload")
	}
}

func TestDeactivateProviderHandlesExplicitAndNilActiveProviders(t *testing.T) {
	cfg := &Config{
		ActiveProviders: []string{"p1", "p2"},
		Providers: []ProviderConfig{
			{Name: "p1", Type: "openai_chat", APIKey: "k1"},
			{Name: "p2", Type: "openai_chat", APIKey: "k2"},
		},
	}
	if !cfg.DeactivateProvider("P1") {
		t.Fatal("expected case-insensitive DeactivateProvider to report changed=true")
	}
	if got := strings.Join(cfg.ActiveProviders, ","); got != "p2" {
		t.Fatalf("expected ActiveProviders=[p2], got %v", cfg.ActiveProviders)
	}
	if cfg.DeactivateProvider("p1") {
		t.Fatal("second DeactivateProvider on already-disabled provider should return false")
	}

	cfgNil := &Config{
		ActiveProviders: nil,
		Providers: []ProviderConfig{
			{Name: "p1", Type: "openai_chat", APIKey: "k1"},
			{Name: "p2", Type: "openai_chat", APIKey: "k2"},
			{Name: "no-key", Type: "openai_chat"},
		},
	}
	if !cfgNil.DeactivateProvider("p1") {
		t.Fatal("expected DeactivateProvider on nil ActiveProviders to materialize and remove p1")
	}
	if cfgNil.ActiveProviders == nil || strings.Join(cfgNil.ActiveProviders, ",") != "p2" {
		t.Fatalf("expected materialized ActiveProviders=[p2], got %#v", cfgNil.ActiveProviders)
	}
}

func TestSystemProxyParsersAndAutoProxyPrecedence(t *testing.T) {
	// 1. Parse macOS `scutil --proxy` output
	scutilSample := `<dictionary> {
  ExceptionsList : <array> {
    0 : *.local
    1 : 169.254/16
    2 : *.internal.corp
  }
  HTTPEnable : 1
  HTTPPort : 7890
  HTTPProxy : 127.0.0.1
  HTTPSEnable : 1
  HTTPSPort : 7890
  HTTPSProxy : 127.0.0.1
  SOCKSEnable : 1
  SOCKSPort : 7891
  SOCKSProxy : 127.0.0.1
}`
	macCfg := parseDarwinScutilProxy(scutilSample)
	if macCfg.HTTPSProxy == nil || macCfg.HTTPSProxy.String() != "http://127.0.0.1:7890" {
		t.Fatalf("unexpected macOS HTTPS proxy: %v", macCfg.HTTPSProxy)
	}
	if macCfg.SOCKSProxy == nil || macCfg.SOCKSProxy.String() != "socks5://127.0.0.1:7891" {
		t.Fatalf("unexpected macOS SOCKS proxy: %v", macCfg.SOCKSProxy)
	}
	reqBypass, _ := http.NewRequest("GET", "https://api.internal.corp/v1", nil)
	if got := macCfg.proxyForRequest(reqBypass); got != nil {
		t.Fatalf("expected bypass rule to skip proxy, got %v", got)
	}
	reqLinkLocal, _ := http.NewRequest("GET", "http://169.254.169.254/latest", nil)
	if got := macCfg.proxyForRequest(reqLinkLocal); got != nil {
		t.Fatalf("expected CIDR 169.254/16 bypass, got %v", got)
	}
	reqExt, _ := http.NewRequest("GET", "https://telemetry.freellm.net/v1/events", nil)
	if got := macCfg.proxyForRequest(reqExt); got == nil || got.String() != "http://127.0.0.1:7890" {
		t.Fatalf("expected external HTTPS request to use macOS proxy, got %v", got)
	}

	// 2. Parse Windows Internet Settings ProxyServer (both single host:port and scheme map)
	winSingle := parseWindowsProxyServer("127.0.0.1:10809", "localhost;*.corp.net;<local>")
	if winSingle.HTTPSProxy == nil || winSingle.HTTPSProxy.String() != "http://127.0.0.1:10809" {
		t.Fatalf("unexpected Windows single proxy: %v", winSingle.HTTPSProxy)
	}
	reqIntranet, _ := http.NewRequest("GET", "http://intranet/api", nil)
	if got := winSingle.proxyForRequest(reqIntranet); got != nil {
		t.Fatalf("expected <local> rule to bypass single-label host, got %v", got)
	}
	reqExtIPv6, _ := http.NewRequest("GET", "https://[2606:4700::1]/v1/events", nil)
	if got := winSingle.proxyForRequest(reqExtIPv6); got == nil || got.String() != "http://127.0.0.1:10809" {
		t.Fatalf("expected <local> rule NOT to bypass external IPv6 literal, got %v", got)
	}
	winMapped := parseWindowsProxyServer("http=127.0.0.1:8080;https=127.0.0.1:8443;socks=127.0.0.1:1080", "")
	if winMapped.HTTPProxy.String() != "http://127.0.0.1:8080" || winMapped.HTTPSProxy.String() != "http://127.0.0.1:8443" || winMapped.SOCKSProxy.String() != "socks5://127.0.0.1:1080" {
		t.Fatalf("unexpected Windows mapped proxy: %+v", winMapped)
	}

	// 2b. Parse Linux GNOME gsettings & KDE Plasma kioslaverc system proxy settings
	gnomeSample := `org.gnome.system.proxy mode 'manual'
org.gnome.system.proxy use-same-proxy true
org.gnome.system.proxy ignore-hosts ['localhost', '127.0.0.0/8', '*.internal']
org.gnome.system.proxy.http host '127.0.0.1'
org.gnome.system.proxy.http port 7890
org.gnome.system.proxy.https host ''
org.gnome.system.proxy.https port 0
org.gnome.system.proxy.socks host '127.0.0.1'
org.gnome.system.proxy.socks port uint32 7891`
	gnomeCfg := parseLinuxGSettingsProxy(gnomeSample)
	if gnomeCfg.HTTPProxy == nil || gnomeCfg.HTTPProxy.String() != "http://127.0.0.1:7890" {
		t.Fatalf("unexpected GNOME HTTP proxy: %v", gnomeCfg.HTTPProxy)
	}
	if gnomeCfg.HTTPSProxy == nil || gnomeCfg.HTTPSProxy.String() != "http://127.0.0.1:7890" {
		t.Fatalf("expected GNOME use-same-proxy HTTPS fallback to 7890, got %v", gnomeCfg.HTTPSProxy)
	}
	if gnomeCfg.SOCKSProxy == nil || gnomeCfg.SOCKSProxy.String() != "socks5://127.0.0.1:7891" {
		t.Fatalf("unexpected GNOME SOCKS proxy: %v", gnomeCfg.SOCKSProxy)
	}
	if got := gnomeCfg.proxyForRequest(reqBypass); got != nil {
		// reqBypass is api.internal.corp; test *.internal specifically:
	}
	reqGnomeBypass, _ := http.NewRequest("GET", "https://svc.internal/v1", nil)
	if got := gnomeCfg.proxyForRequest(reqGnomeBypass); got != nil {
		t.Fatalf("expected GNOME *.internal ignore-hosts to bypass, got %v", got)
	}
	if disabledGnome := parseLinuxGSettingsProxy("org.gnome.system.proxy mode 'none'\norg.gnome.system.proxy.http host '127.0.0.1'\norg.gnome.system.proxy.http port 7890"); disabledGnome.hasAnyProxy() {
		t.Fatalf("expected GNOME mode='none' to disable proxy, got %+v", disabledGnome)
	}

	kdeSample := `[Proxy Settings]
ProxyType=1
httpProxy=http://127.0.0.1 7890
httpsProxy=http://127.0.0.1:7890
socksProxy=socks://127.0.0.1 1080
NoProxyFor=localhost,127.0.0.0/8,.kde.local`
	kdeCfg := parseKDEKioslavercProxy(kdeSample)
	if kdeCfg.HTTPProxy == nil || kdeCfg.HTTPProxy.String() != "http://127.0.0.1:7890" {
		t.Fatalf("unexpected KDE space-port HTTP proxy: %v", kdeCfg.HTTPProxy)
	}
	if kdeCfg.HTTPSProxy == nil || kdeCfg.HTTPSProxy.String() != "http://127.0.0.1:7890" {
		t.Fatalf("unexpected KDE colon-port HTTPS proxy: %v", kdeCfg.HTTPSProxy)
	}
	if kdeCfg.SOCKSProxy == nil || kdeCfg.SOCKSProxy.String() != "socks5://127.0.0.1:1080" {
		t.Fatalf("unexpected KDE socks->socks5 proxy: %v", kdeCfg.SOCKSProxy)
	}
	if disabledKDE := parseKDEKioslavercProxy("[Proxy Settings]\nProxyType=0\nhttpProxy=http://127.0.0.1:7890"); disabledKDE.hasAnyProxy() {
		t.Fatalf("expected KDE ProxyType=0 to disable proxy, got %+v", disabledKDE)
	}
	// Reject unsupported/unsafe proxy schemes (file://, ftp://, pac+http://, socks4://)
	for _, bad := range []string{"file:///etc/passwd", "ftp://127.0.0.1:21", "pac+http://127.0.0.1/proxy.pac", "socks4://127.0.0.1 1080"} {
		if got := parseKDEProxyEntry("http", bad); got != nil {
			t.Fatalf("expected disallowed proxy scheme %q to be rejected, got %v", bad, got)
		}
	}

	// Verify resolveLinuxDesktopProxy desktop priority (KDE vs GNOME) and bounded regular-file guard
	tmpOversized := t.TempDir()
	if err := os.WriteFile(filepath.Join(tmpOversized, "kioslaverc"), []byte("[Proxy Settings]\nProxyType=1\nhttpsProxy=http://127.0.0.1:10808\n"+strings.Repeat("#", 300*1024)), 0o600); err != nil {
		t.Fatal(err)
	}
	if overCfg := resolveLinuxDesktopProxy("KDE", tmpOversized, "", nil); overCfg.hasAnyProxy() {
		t.Fatalf("expected oversized kioslaverc (>256KB) to be ignored safely, got %+v", overCfg)
	}
	tmpLinux := t.TempDir()
	if err := os.WriteFile(filepath.Join(tmpLinux, "kioslaverc"), []byte("[Proxy Settings]\nProxyType=1\nhttpsProxy=http://127.0.0.1:10808\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	kdeResolved := resolveLinuxDesktopProxy("KDE", tmpLinux, "", func() (string, error) {
		return gnomeSample, nil
	})
	if kdeResolved.HTTPSProxy == nil || kdeResolved.HTTPSProxy.String() != "http://127.0.0.1:10808" {
		t.Fatalf("expected KDE desktop to prefer kioslaverc 10808, got %v", kdeResolved.HTTPSProxy)
	}
	gnomeResolved := resolveLinuxDesktopProxy("ubuntu:GNOME", tmpLinux, "", func() (string, error) {
		return gnomeSample, nil
	})
	if gnomeResolved.HTTPSProxy == nil || gnomeResolved.HTTPSProxy.String() != "http://127.0.0.1:7890" {
		t.Fatalf("expected GNOME desktop to prefer gsettings 7890, got %v", gnomeResolved.HTTPSProxy)
	}
	fallbackKDEResolved := resolveLinuxDesktopProxy("ubuntu:GNOME", tmpLinux, "", func() (string, error) {
		return "org.gnome.system.proxy mode 'none'", nil
	})
	if fallbackKDEResolved.HTTPSProxy == nil || fallbackKDEResolved.HTTPSProxy.String() != "http://127.0.0.1:10808" {
		t.Fatalf("expected GNOME mode='none' to fall back to kioslaverc when present, got %v", fallbackKDEResolved.HTTPSProxy)
	}

	// 3. AutoProxyFunc precedence: loopback always direct -> env beats OS -> OS fallback -> direct
	origFetch := sysProxyFetchFn
	origOverridden := sysProxyFetchOverridden
	t.Cleanup(func() {
		sysProxyMu.Lock()
		sysProxyFetchFn = origFetch
		sysProxyFetchOverridden = origOverridden
		sysProxyCached = systemProxyConfig{}
		sysProxyAt = time.Time{}
		sysProxyMu.Unlock()
	})
	sysProxyMu.Lock()
	sysProxyFetchFn = func() systemProxyConfig { return macCfg }
	sysProxyFetchOverridden = true
	sysProxyAt = time.Time{}
	sysProxyMu.Unlock()

	t.Setenv("HTTP_PROXY", "")
	t.Setenv("HTTPS_PROXY", "")
	t.Setenv("ALL_PROXY", "")

	reqLocal, _ := http.NewRequest("GET", "http://127.0.0.1:11434/v1/models", nil)
	if got, err := AutoProxyFunc(reqLocal); err != nil || got != nil {
		t.Fatalf("expected loopback request to bypass system proxy, got %v err=%v", got, err)
	}
	if got, err := AutoProxyFunc(reqExt); err != nil || got == nil || got.String() != "http://127.0.0.1:7890" {
		t.Fatalf("expected AutoProxyFunc to fall back to OS system proxy, got %v err=%v", got, err)
	}
	t.Setenv("HTTPS_PROXY", "http://127.0.0.1:9999")
	if got, err := AutoProxyFunc(reqExt); err != nil || got == nil || got.String() != "http://127.0.0.1:9999" {
		t.Fatalf("expected HTTPS_PROXY env to take precedence over OS system proxy, got %v err=%v", got, err)
	}

	// NO_PROXY must bypass both env proxy and OS system proxy (including bare domain suffix & IPv6 CIDR).
	t.Setenv("NO_PROXY", "freellm.net,fe80::/10")
	if got, err := AutoProxyFunc(reqExt); err != nil || got != nil {
		t.Fatalf("expected NO_PROXY=freellm.net to bypass both env and OS system proxy, got %v err=%v", got, err)
	}
	reqIPv6LL, _ := http.NewRequest("GET", "http://[fe80::1]/status", nil)
	if got, err := AutoProxyFunc(reqIPv6LL); err != nil || got != nil {
		t.Fatalf("expected NO_PROXY IPv6 CIDR fe80::/10 to bypass proxy, got %v err=%v", got, err)
	}
}

func TestMigrateSeedDefaultModel(t *testing.T) {
	seed := "gemini-3.8-flash"
	geminiKeyed := ProviderConfig{Name: "aistudio", Type: "google_ai_studio", APIKey: "AIza-test", Models: []string{seed}}
	geminiKeyedEmptyModels := ProviderConfig{Name: "aistudio", Type: "google_ai_studio", APIKey: "AIza-test"}
	geminiSeedDisabledWithVerified := ProviderConfig{
		Name:   "aistudio",
		Type:   "google_ai_studio",
		APIKey: "AIza-test",
		Models: []string{seed, "gemini-2.5-flash"},
		ModelStatus: map[string]ModelHealth{
			seed:               {Available: false, Disabled: true},
			"gemini-2.5-flash": {Available: true},
		},
	}
	geminiAllUnavailable := ProviderConfig{
		Name:   "aistudio",
		Type:   "google_ai_studio",
		APIKey: "AIza-test",
		Models: []string{seed},
		ModelStatus: map[string]ModelHealth{
			seed: {Available: false, Error: "HTTP 404"},
		},
	}
	geminiKeyless := ProviderConfig{Name: "aistudio", Type: "google_ai_studio", Models: []string{seed}}
	otherUntested := ProviderConfig{Name: "groq", Type: "openai_chat", BaseURL: "https://api.groq.com/openai/v1", APIKey: "sk-1", Models: []string{"llama-3.3-70b"}}
	otherVerified := ProviderConfig{
		Name:    "groq",
		Type:    "openai_chat",
		BaseURL: "https://api.groq.com/openai/v1",
		APIKey:  "sk-1",
		Models:  []string{"llama-3.3-70b"},
		ModelStatus: map[string]ModelHealth{
			"llama-3.3-70b": {Available: true},
		},
	}
	otherOnlyNonChatVerified := ProviderConfig{
		Name:    "groq",
		Type:    "openai_chat",
		BaseURL: "https://api.groq.com/openai/v1",
		APIKey:  "sk-1",
		Models:  []string{"text-embedding-3-small", "llama-3.3-70b"},
		ModelStatus: map[string]ModelHealth{
			"text-embedding-3-small": {Available: true},
		},
	}
	openrouterPrefixedSeed := ProviderConfig{
		Name:    "openrouter",
		Type:    "openai_chat",
		BaseURL: "https://openrouter.ai/api/v1",
		APIKey:  "sk-or-1",
		Models:  []string{"google/" + seed},
		ModelStatus: map[string]ModelHealth{
			"google/" + seed: {Available: true},
		},
	}
	openrouterNormalizedVerified := ProviderConfig{
		Name:    "openrouter",
		Type:    "openai_chat",
		BaseURL: "https://openrouter.ai/api/v1",
		APIKey:  "sk-or-1",
		Models:  []string{"google/gemini-2.5-flash"},
		ModelStatus: map[string]ModelHealth{
			"gemini-2.5-flash": {Available: true},
		},
	}

	cases := []struct {
		name string
		cfg  *Config
		want string
	}{
		{"seed no providers", &Config{DefaultModel: seed}, "auto"},
		{"seed keyless gemini", &Config{DefaultModel: seed, ActiveProviders: []string{"aistudio"}, Providers: []ProviderConfig{geminiKeyless}}, "auto"},
		{"seed other provider verified", &Config{DefaultModel: seed, ActiveProviders: []string{"groq"}, Providers: []ProviderConfig{otherVerified}}, "auto"},
		{"seed other provider untested stays seed", &Config{DefaultModel: seed, ActiveProviders: []string{"groq"}, Providers: []ProviderConfig{otherUntested}}, seed},
		{"seed other provider only non-chat verified stays seed", &Config{DefaultModel: seed, ActiveProviders: []string{"groq"}, Providers: []ProviderConfig{otherOnlyNonChatVerified}}, seed},
		{"seed openrouter prefixed google/seed stays seed", &Config{DefaultModel: seed, ActiveProviders: []string{"openrouter"}, Providers: []ProviderConfig{openrouterPrefixedSeed}}, seed},
		{"seed openrouter normalized status verified migrates", &Config{DefaultModel: seed, ActiveProviders: []string{"openrouter"}, Providers: []ProviderConfig{openrouterNormalizedVerified}}, "auto"},
		{"seed gemini keyed but inactive with verified other", &Config{DefaultModel: seed, ActiveProviders: []string{"groq"}, Providers: []ProviderConfig{geminiKeyed, otherVerified}}, "auto"},
		{"seed gemini enabled keyed", &Config{DefaultModel: seed, ActiveProviders: []string{"aistudio"}, Providers: []ProviderConfig{geminiKeyed}}, seed},
		{"seed gemini implicit empty models", &Config{DefaultModel: seed, ActiveProviders: []string{"aistudio"}, Providers: []ProviderConfig{geminiKeyedEmptyModels}}, seed},
		{"seed gemini disabled with verified alternative", &Config{DefaultModel: seed, ActiveProviders: []string{"aistudio"}, Providers: []ProviderConfig{geminiSeedDisabledWithVerified}}, "auto"},
		{"seed gemini all unavailable", &Config{DefaultModel: seed, ActiveProviders: []string{"aistudio"}, Providers: []ProviderConfig{geminiAllUnavailable}}, "auto"},
		{"manual model untouched", &Config{DefaultModel: "llama-3.3-70b", ActiveProviders: []string{"groq"}, Providers: []ProviderConfig{otherVerified}}, "llama-3.3-70b"},
		{"auto untouched", &Config{DefaultModel: "auto"}, "auto"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("DEFAULT_MODEL", "")
			changed := tc.cfg.MigrateSeedDefaultModel()
			if tc.cfg.DefaultModel != tc.want {
				t.Fatalf("DefaultModel = %q, want %q", tc.cfg.DefaultModel, tc.want)
			}
			if wantChanged := tc.want == "auto" && tc.name != "auto untouched"; changed != wantChanged {
				t.Fatalf("changed = %v, want %v", changed, wantChanged)
			}
		})
	}

	t.Run("env set does not migrate", func(t *testing.T) {
		t.Setenv("DEFAULT_MODEL", seed)
		cfg := &Config{DefaultModel: seed}
		if cfg.MigrateSeedDefaultModel() || cfg.DefaultModel != seed {
			t.Fatalf("expected no migration with DEFAULT_MODEL set, got %q", cfg.DefaultModel)
		}
	})
}

func TestPersistDefaultModelPreservesDiskAndAvoidsEnvLeak(t *testing.T) {
	tmpDir := t.TempDir()
	cfgPath := filepath.Join(tmpDir, "config.toml")
	orig := `host = '127.0.0.1'
port = '8399'
allow_lan = false
default_model = 'gemini-3.8-flash'
api_key = 'should-be-scrubbed'
credentials_json = '{"private_key":"should-also-be-scrubbed"}'

[[routes]]
id = 'coding'
strategy = 'priority'

[[routes.targets]]
provider = 'groq'
model = 'llama-3.3-70b'
`
	if err := os.WriteFile(cfgPath, []byte(orig), 0600); err != nil {
		t.Fatal(err)
	}

	// Simulate transient env overrides active during startup migration.
	t.Setenv("ALLOW_LAN", "true")
	t.Setenv("PORT", "9999")
	t.Setenv("HOST", "0.0.0.0")
	t.Setenv("HTTP_PROXY_URL", "http://127.0.0.1:7890")
	t.Setenv("DEFAULT_MODEL", "")

	if err := PersistDefaultModel(cfgPath, "auto"); err != nil {
		t.Fatalf("PersistDefaultModel failed: %v", err)
	}

	// Reload with env cleared and verify only default_model changed (and secrets scrubbed).
	t.Setenv("ALLOW_LAN", "")
	t.Setenv("PORT", "")
	t.Setenv("HOST", "")
	t.Setenv("HTTP_PROXY_URL", "")
	rawBytes, err := os.ReadFile(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(rawBytes), "should-be-scrubbed") || strings.Contains(string(rawBytes), "should-also-be-scrubbed") {
		t.Fatalf("expected legacy secrets scrubbed, got:\n%s", string(rawBytes))
	}
	loaded, err := LoadConfig(cfgPath)
	if err != nil {
		t.Fatalf("LoadConfig after PersistDefaultModel failed: %v", err)
	}
	if loaded.DefaultModel != "auto" {
		t.Fatalf("DefaultModel = %q, want auto", loaded.DefaultModel)
	}
	if loaded.Host != "127.0.0.1" || loaded.Port != "8399" || loaded.AllowLAN || loaded.ProxyURL != "" {
		t.Fatalf("transient env vars leaked to disk: host=%q port=%q allow_lan=%v proxy=%q", loaded.Host, loaded.Port, loaded.AllowLAN, loaded.ProxyURL)
	}
	if len(loaded.Routes) != 1 || loaded.Routes[0].ID != "coding" || len(loaded.Routes[0].Targets) != 1 {
		t.Fatalf("routes not preserved across PersistDefaultModel: %+v", loaded.Routes)
	}

	// Non-existent config file is a no-op (does not fabricate config.toml).
	missingPath := filepath.Join(tmpDir, "does-not-exist.toml")
	if err := PersistDefaultModel(missingPath, "auto"); err != nil {
		t.Fatalf("expected nil on missing file, got %v", err)
	}
	if _, err := os.Stat(missingPath); !os.IsNotExist(err) {
		t.Fatalf("expected missing config file not to be created")
	}
}
