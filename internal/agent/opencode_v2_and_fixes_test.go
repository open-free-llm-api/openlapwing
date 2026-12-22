package agent

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func setMockOpenCodeMajorVersion(t *testing.T, major int) {
	t.Helper()
	prev := opencodeMajorVersionDetector
	opencodeMajorVersionDetector = func() int { return major }
	t.Cleanup(func() { opencodeMajorVersionDetector = prev })
}

func TestParseOpenCodeMajorVersionFormats(t *testing.T) {
	cases := map[string]int{
		"1.19.6":                1,
		"opencode v2.6.4":       2,
		"v2.6.4":                2,
		"opencode 2.0.0-beta.1": 2,
		"unknown":               0,
	}
	for input, want := range cases {
		if got := parseOpenCodeMajorVersion(input); got != want {
			t.Fatalf("parseOpenCodeMajorVersion(%q) = %d, want %d", input, got, want)
		}
	}
}

func TestOpenCodeEmptyLegacyConfigDoesNotHijackXDGPath(t *testing.T) {
	tmpDir := t.TempDir()
	t.Setenv("HOME", tmpDir)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(tmpDir, ".config"))
	t.Setenv("GATEWAY_DATA_DIR", filepath.Join(tmpDir, ".lapwing"))
	t.Setenv("GATEWAY_DISABLE_SHELL_PATH_PROBE", "1")
	t.Setenv("GATEWAY_DISABLE_RUNNING_PROCESS_PROBE", "1")
	t.Setenv("OPENCODE_CONFIG", "")
	t.Setenv("OPENCODE_CONFIG_DIR", "")

	legacyPath := filepath.Join(tmpDir, ".opencode", "config.json")
	if err := os.MkdirAll(filepath.Dir(legacyPath), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(legacyPath, []byte("{}"), 0600); err != nil {
		t.Fatal(err)
	}

	wantPrimary := filepath.Join(tmpDir, ".config", "opencode", "opencode.json")
	if got := GetOpenCodeConfigPath(); got != wantPrimary {
		t.Fatalf("empty legacy ~/.opencode/config.json should not hijack XDG path: got %s, want %s", got, wantPrimary)
	}

	// An already-managed legacy ~/.opencode/config.json IS still detected so it can be restored.
	managedLegacy := `{"model":"lapwing/auto","provider":{"lapwing":{"options":{"baseURL":"http://127.0.0.1:8399/v1","apiKey":"PROXY_MANAGED"}}}}`
	if err := os.WriteFile(legacyPath, []byte(managedLegacy), 0600); err != nil {
		t.Fatal(err)
	}
	if got := GetOpenCodeConfigPath(); got != legacyPath {
		t.Fatalf("already-managed legacy config should still resolve to %s, got %s", legacyPath, got)
	}
}

func TestOpenCodeV2GatewayAndDirectLifecycleAndV1Upgrade(t *testing.T) {
	tmpDir := t.TempDir()
	t.Setenv("HOME", tmpDir)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(tmpDir, ".config"))
	t.Setenv("GATEWAY_DATA_DIR", filepath.Join(tmpDir, ".lapwing"))
	t.Setenv("GATEWAY_DISABLE_SHELL_PATH_PROBE", "1")
	t.Setenv("GATEWAY_DISABLE_RUNNING_PROCESS_PROBE", "1")
	t.Setenv("OPENCODE_CONFIG", "")
	t.Setenv("OPENCODE_CONFIG_DIR", "")

	// Mock local gateway server for TestAgentWithAuth.
	gwSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/health":
			_, _ = w.Write([]byte(`{"ok":true,"paused":false}`))
		case "/v1/models":
			if r.Header.Get("Authorization") != "Bearer sk-gw-v2" {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			_, _ = w.Write([]byte(`{"data":[{"id":"auto","providers":["gcp"]}]}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer gwSrv.Close()

	// 1. Start on OpenCode 1.x -> writes v1 schema ("provider", "npm", "options", "modalities").
	setMockOpenCodeMajorVersion(t, 1)
	if err := ApplyAgentWithOptions("opencode", ApplyOptions{
		GatewayURL:   gwSrv.URL,
		DefaultModel: "auto",
		APIKey:       "sk-gw-v2",
		Models:       []string{"gemini-3.8-flash"},
	}); err != nil {
		t.Fatalf("v1 ApplyAgent failed: %v", err)
	}

	ocPath := GetOpenCodeConfigPath()
	rawV1, err := os.ReadFile(ocPath)
	if err != nil {
		t.Fatal(err)
	}
	var mV1 map[string]interface{}
	if err := json.Unmarshal(rawV1, &mV1); err != nil {
		t.Fatalf("v1 config invalid JSON: %v", err)
	}
	if _, hasV1 := mV1["provider"]; !hasV1 {
		t.Fatalf("expected v1 'provider' key, got: %s", string(rawV1))
	}
	if _, hasV2 := mV1["providers"]; hasV2 {
		t.Fatalf("did not expect v2 'providers' key under OpenCode 1.x, got: %s", string(rawV1))
	}

	// 2. User upgrades CLI to OpenCode 2.x -> re-applying seamlessly migrates to v2 schema ("providers", "package", "settings", "discovery", "capabilities").
	setMockOpenCodeMajorVersion(t, 2)
	if err := ApplyAgentWithOptions("opencode", ApplyOptions{
		GatewayURL:   gwSrv.URL,
		DefaultModel: "auto",
		APIKey:       "sk-gw-v2",
		Models:       []string{"gemini-3.8-flash"},
	}); err != nil {
		t.Fatalf("v2 ApplyAgent failed: %v", err)
	}

	rawV2, err := os.ReadFile(ocPath)
	if err != nil {
		t.Fatal(err)
	}
	var mV2 map[string]interface{}
	if err := json.Unmarshal(rawV2, &mV2); err != nil {
		t.Fatalf("v2 config invalid JSON: %v", err)
	}
	if _, hasOld := mV2["provider"]; hasOld {
		t.Fatalf("expected old empty v1 'provider' cleaned up after v2 migration, got: %s", string(rawV2))
	}
	provs, _ := mV2["providers"].(map[string]interface{})
	gwProv, _ := provs[opencodeProviderKey].(map[string]interface{})
	if gwProv == nil {
		t.Fatalf("expected providers.lapwing in v2 config, got: %s", string(rawV2))
	}
	if gwProv["package"] != opencodeV2Package {
		t.Fatalf("expected v2 package %q, got %v", opencodeV2Package, gwProv["package"])
	}
	settings, _ := gwProv["settings"].(map[string]interface{})
	if settings["baseURL"] != gwSrv.URL+"/v1" || settings["apiKey"] != "sk-gw-v2" {
		t.Fatalf("unexpected v2 settings: %+v", settings)
	}
	discovery, _ := gwProv["discovery"].(map[string]interface{})
	if discovery["format"] != "openai" || discovery["path"] != "/v1/models" {
		t.Fatalf("expected v2 discovery block, got %+v", discovery)
	}
	modelsMap, _ := gwProv["models"].(map[string]interface{})
	autoModel, _ := modelsMap["auto"].(map[string]interface{})
	autoCaps, hasCaps := autoModel["capabilities"].(map[string]interface{})
	if !hasCaps {
		t.Fatalf("expected v2 model capabilities, got %+v", autoModel)
	}
	if rCap, ok := autoCaps["reasoning"].(map[string]interface{}); !ok || rCap["supported"] != true {
		t.Fatalf("expected v2 auto model capabilities.reasoning.supported=true, got %+v", autoCaps)
	}
	if compat, ok := gwProv["compatibility"].(map[string]interface{}); !ok || compat["reasoningField"] != "reasoning_content" {
		t.Fatalf("expected v2 provider compatibility.reasoningField=reasoning_content, got %+v", gwProv["compatibility"])
	}

	// Verify ListAgents + TestAgentWithAuth work cleanly on v2 Gateway Mode.
	agents, err := ListAgents(gwSrv.URL)
	if err != nil {
		t.Fatal(err)
	}
	foundOC := false
	for _, a := range agents {
		if a.ID == "opencode" {
			foundOC = true
			if a.ActiveMode != "gateway" || a.ActiveModel != "auto" || a.ActiveBaseURL != gwSrv.URL+"/v1" {
				t.Fatalf("unexpected ListAgents for v2 gateway opencode: %+v", a)
			}
		}
	}
	if !foundOC {
		t.Fatal("opencode not found in ListAgents")
	}
	if ok, msg, err := TestAgentWithAuth("opencode", gwSrv.URL, "sk-gw-v2"); err != nil || !ok {
		t.Fatalf("TestAgentWithAuth(opencode v2 gateway) failed: ok=%v msg=%q err=%v", ok, msg, err)
	}

	// 3. Verify v2 object-form model ({"providerID":"lapwing","model":"gemini-3.8-flash"}) is also recognized.
	objModelCfg, err := setJSONCPath(rawV2, map[string]interface{}{"providerID": "lapwing", "model": "gemini-3.8-flash"}, "model")
	if err != nil {
		t.Fatal(err)
	}
	if !isAgentPointedAtGateway("opencode", objModelCfg, gwSrv.URL) {
		t.Fatalf("expected v2 object-form model to be detected as gateway-managed")
	}

	// 4. Switch OpenCode v2 to Direct Mode -> writes providers.direct_provider, removes providers.lapwing.
	if err := ApplyDirectProvider("opencode", DirectProviderOptions{
		ProviderName: "mistral-ai",
		ProviderType: "openai_chat",
		APIKey:       "sk-mistral-direct",
		BaseURL:      "https://api.mistral.ai/v1",
		GatewayURL:   gwSrv.URL,
		Model:        "open-mistral-7b",
		Models:       []string{"open-mistral-7b"},
	}); err != nil {
		t.Fatalf("v2 ApplyDirectProvider(opencode) failed: %v", err)
	}
	rawDirect, _ := os.ReadFile(ocPath)
	var mDirect map[string]interface{}
	if err := json.Unmarshal(rawDirect, &mDirect); err != nil {
		t.Fatal(err)
	}
	provsDirect, _ := mDirect["providers"].(map[string]interface{})
	if provsDirect[opencodeProviderKey] != nil {
		t.Fatalf("expected providers.lapwing removed in direct mode, got: %s", string(rawDirect))
	}
	dp, _ := provsDirect[opencodeDirectProviderKey].(map[string]interface{})
	if dp == nil || dp["package"] != opencodeV2Package {
		t.Fatalf("expected v2 providers.direct_provider, got: %s", string(rawDirect))
	}
	if ok, msg, err := TestAgentWithAuth("opencode", gwSrv.URL, "sk-gw-v2"); err != nil || !ok {
		t.Fatalf("TestAgentWithAuth(opencode v2 direct) failed: ok=%v msg=%q err=%v", ok, msg, err)
	}

	// 5. Mid-session edit + Restore rolls back v2 providers cleanly while keeping user's custom key.
	editedDirect, err := setJSONCPath(rawDirect, "custom-user-value", "username")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(ocPath, editedDirect, 0600); err != nil {
		t.Fatal(err)
	}
	if err := RestoreAgent("opencode"); err != nil {
		t.Fatalf("RestoreAgent(opencode v2) failed: %v", err)
	}
	afterRestore, err := os.ReadFile(ocPath)
	if err != nil {
		t.Fatal(err)
	}
	var mAfter map[string]interface{}
	if err := json.Unmarshal(afterRestore, &mAfter); err != nil {
		t.Fatal(err)
	}
	if mAfter["username"] != "custom-user-value" {
		t.Fatalf("expected mid-session user field preserved, got: %s", string(afterRestore))
	}
	if _, hasProvs := mAfter["providers"]; hasProvs {
		t.Fatalf("expected managed providers removed on restore, got: %s", string(afterRestore))
	}
}

func TestClaudeOtherLocalProxyWithProxyManagedTokenIsPreservedOnRestore(t *testing.T) {
	tmpDir := t.TempDir()
	t.Setenv("HOME", tmpDir)
	t.Setenv("GATEWAY_DATA_DIR", filepath.Join(tmpDir, ".lapwing"))
	t.Setenv("GATEWAY_DISABLE_SHELL_PATH_PROBE", "1")
	t.Setenv("GATEWAY_DISABLE_RUNNING_PROCESS_PROBE", "1")

	claudePath := GetClaudeConfigPath()
	if err := os.MkdirAll(filepath.Dir(claudePath), 0755); err != nil {
		t.Fatal(err)
	}
	// Simulate another local proxy tool (e.g. CC-Switch on :15721) that happens to set ANTHROPIC_AUTH_TOKEN="PROXY_MANAGED".
	otherProxyCfg := `{
  "model": "claude-sonnet-5[1M]",
  "env": {
    "ANTHROPIC_BASE_URL": "http://127.0.0.1:15721",
    "ANTHROPIC_AUTH_TOKEN": "PROXY_MANAGED"
  },
  "theme": "auto"
}`
	if err := os.WriteFile(claudePath, []byte(otherProxyCfg), 0600); err != nil {
		t.Fatal(err)
	}

	if isAlreadyGatewayManaged("claude", []byte(otherProxyCfg), "http://127.0.0.1:8399") {
		t.Fatalf("other local proxy on :15721 must NOT be treated as already managed by :8399")
	}

	if err := ApplyAgentWithOptions("claude", ApplyOptions{
		GatewayURL:   "http://127.0.0.1:8399",
		DefaultModel: "auto",
		APIKey:       "sk-gw-local",
	}); err != nil {
		t.Fatalf("ApplyAgent(claude) failed: %v", err)
	}

	if err := RestoreAgent("claude"); err != nil {
		t.Fatalf("RestoreAgent(claude) failed: %v", err)
	}
	restored, err := os.ReadFile(claudePath)
	if err != nil {
		t.Fatal(err)
	}
	if string(restored) != otherProxyCfg {
		t.Fatalf("expected original :15721 Claude config restored byte-for-byte;\ngot:\n%s\nwant:\n%s", string(restored), otherProxyCfg)
	}
}

func TestAgyActiveEnvScriptLifecycle(t *testing.T) {
	tmpDir := t.TempDir()
	t.Setenv("HOME", tmpDir)
	t.Setenv("GATEWAY_DATA_DIR", filepath.Join(tmpDir, ".lapwing"))
	t.Setenv("GATEWAY_DISABLE_SHELL_PATH_PROBE", "1")
	t.Setenv("GATEWAY_DISABLE_RUNNING_PROCESS_PROBE", "1")

	if err := ApplyAgentWithOptions("agy", ApplyOptions{
		GatewayURL:   "http://127.0.0.1:8399",
		DefaultModel: "auto",
		APIKey:       "sk-agy-gw-123",
	}); err != nil {
		t.Fatalf("ApplyAgent(agy) failed: %v", err)
	}

	envScript := activeAgyEnvScriptPath()
	rawScript, err := os.ReadFile(envScript)
	if err != nil {
		t.Fatalf("expected agy_active_env.sh created at %s: %v", envScript, err)
	}
	scriptText := string(rawScript)
	if !strings.Contains(scriptText, "export GEMINI_API_KEY='sk-agy-gw-123'") {
		t.Fatalf("missing GEMINI_API_KEY export in %s:\n%s", envScript, scriptText)
	}
	if !strings.Contains(scriptText, "export GOOGLE_GEMINI_BASE_URL='http://127.0.0.1:8399'") {
		t.Fatalf("missing GOOGLE_GEMINI_BASE_URL export in %s:\n%s", envScript, scriptText)
	}

	// Switch to AI Studio Direct Mode -> env script updates to direct key and unsets GOOGLE_GEMINI_BASE_URL.
	if err := ApplyDirectProvider("agy", DirectProviderOptions{
		ProviderName: "aistudio-1",
		ProviderType: "google_ai_studio",
		AuthType:     "api_key",
		APIKey:       "AIzaDirectTestKey",
		GatewayURL:   "http://127.0.0.1:8399",
		Model:        "gemini-2.5-flash",
	}); err != nil {
		t.Fatalf("ApplyDirectProvider(agy) failed: %v", err)
	}
	rawDirect, err := os.ReadFile(envScript)
	if err != nil {
		t.Fatalf("expected updated agy_active_env.sh: %v", err)
	}
	directText := string(rawDirect)
	if !strings.Contains(directText, "export GEMINI_API_KEY='AIzaDirectTestKey'") || !strings.Contains(directText, "unset GOOGLE_GEMINI_BASE_URL") {
		t.Fatalf("unexpected direct agy_active_env.sh:\n%s", directText)
	}

	// Restore removes agy_active_env.sh cleanly.
	if err := RestoreAgent("agy"); err != nil {
		t.Fatalf("RestoreAgent(agy) failed: %v", err)
	}
	if fileExists(envScript) {
		t.Fatalf("expected %s removed after RestoreAgent(agy)", envScript)
	}
}

func TestInferModelSupportsReasoningTokenBoundaries(t *testing.T) {
	cases := []struct {
		model string
		want  bool
	}{
		{"o1-preview", true},
		{"o3-mini", true},
		{"openai/o4-mini", true},
		{"deepseek-r1", true},
		{"deepseek-r1-distill-qwen-32b", true},
		{"deepseek-chat", false},
		{"gemini-4-hydrogen", true},
		{"gemini-helium", true},
		{"gemma-4-27b-it", false},
		{"codegemma-7b", false},
		{"diffusiongemma-26b-a4b", false},
		{"llama-3-coder1", false},
		{"llama-3-tier1", false},
		{"llama-3-video3", false},
		{"llama-3-studio4", false},
		{"qwen2.5-demo1", false},
		{"qwen2.5-pro3", false},
		{"qwen2.5-o10", false},
	}
	for _, tc := range cases {
		if got := inferModelSupportsReasoning(tc.model); got != tc.want {
			t.Fatalf("inferModelSupportsReasoning(%q) = %v, want %v", tc.model, got, tc.want)
		}
	}
	if hasModelTokenBoundary("solar-pro4", "o4") {
		t.Fatalf("solar-pro4 must not match token boundary o4")
	}
	containsEffort := func(efforts []string, target string) bool {
		for _, e := range efforts {
			if e == target {
				return true
			}
		}
		return false
	}
	if containsEffort(inferModelReasoningEfforts("longcat-flash-lite"), "minimal") {
		t.Fatalf("longcat-flash-lite must not receive Gemini minimal effort")
	}
	if !containsEffort(inferModelReasoningEfforts("gemini-3.5-flash-lite"), "minimal") {
		t.Fatalf("gemini-3.5-flash-lite should include minimal effort")
	}

	// OpenCode v2 direct compatibility must match parsed hostname, not raw URL substrings.
	dsDirect := buildOpenCodeDirectProviderObject(true, "ds", "https://api.deepseek.com/v1", "sk-ds", []string{"deepseek-flash"})
	if compat, _ := dsDirect["compatibility"].(map[string]interface{}); compat["requireReasoning"] != true {
		t.Fatalf("expected api.deepseek.com requireReasoning=true, got %+v", dsDirect["compatibility"])
	}
	proxyDS := buildOpenCodeDirectProviderObject(true, "proxy", "https://my-proxy.example/deepseek/v1", "sk-p", []string{"gpt-5"})
	if compat, _ := proxyDS["compatibility"].(map[string]interface{}); compat["requireReasoning"] != false || compat["reasoningField"] != "reasoning_content" {
		t.Fatalf("expected proxy URL containing /deepseek requireReasoning=false, got %+v", proxyDS["compatibility"])
	}
	oaDirect := buildOpenCodeDirectProviderObject(true, "oa", "https://api.openai.com/v1", "sk-oa", []string{"gpt-5"})
	if _, hasCompat := oaDirect["compatibility"]; hasCompat {
		t.Fatalf("expected api.openai.com to omit compatibility, got %+v", oaDirect["compatibility"])
	}
	proxyOA := buildOpenCodeDirectProviderObject(true, "proxy-oa", "https://my-proxy.example/api.openai.com/v1", "sk-p", []string{"deepseek-flash"})
	if _, hasCompat := proxyOA["compatibility"]; !hasCompat {
		t.Fatalf("expected proxy URL containing /api.openai.com to keep compatibility, got %+v", proxyOA)
	}
}
