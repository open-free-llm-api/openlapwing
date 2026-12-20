package gateway

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"
)

// TestGatewayFullBootEmbeddedUIAndAllV017Features verifies a complete isolated
// gateway boot lifecycle from config.toml -> SQLite secret migration -> live TCP
// HTTP listener -> embedded React dashboard & assets -> multimodal providers,
// routes, models, MCP library & Hub, Skills discovery, and graceful shutdown.
func TestGatewayFullBootEmbeddedUIAndAllV017Features(t *testing.T) {
	root := t.TempDir()
	fakeHome := filepath.Join(root, "home")
	fakeXDG := filepath.Join(fakeHome, ".config")
	fakeData := filepath.Join(root, "data")
	t.Setenv("HOME", fakeHome)
	t.Setenv("XDG_CONFIG_HOME", fakeXDG)
	t.Setenv("GATEWAY_DATA_DIR", fakeData)

	// Mock upstream HTTP MCP server so we can verify MCP Hub aggregation end-to-end.
	upstreamMCP := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		var req struct {
			ID     any    `json:"id"`
			Method string `json:"method"`
		}
		_ = json.Unmarshal(body, &req)
		w.Header().Set("Content-Type", "application/json")
		switch req.Method {
		case "initialize":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"jsonrpc": "2.0",
				"id":      req.ID,
				"result": map[string]any{
					"protocolVersion": "2025-03-26",
					"capabilities":    map[string]any{"tools": map[string]any{}},
					"serverInfo":      map[string]any{"name": "demo-upstream", "version": "1.0.0"},
				},
			})
		case "notifications/initialized":
			w.WriteHeader(http.StatusAccepted)
		case "tools/list":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"jsonrpc": "2.0",
				"id":      req.ID,
				"result": map[string]any{
					"tools": []map[string]any{
						{
							"name":        "echo_weather",
							"description": "Returns mock weather for E2E verification",
							"inputSchema": map[string]any{"type": "object"},
						},
					},
				},
			})
		case "tools/call":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"jsonrpc": "2.0",
				"id":      req.ID,
				"result": map[string]any{
					"content": []map[string]any{{"type": "text", "text": "sunny-22C"}},
				},
			})
		default:
			w.WriteHeader(http.StatusBadRequest)
		}
	}))
	defer upstreamMCP.Close()

	// Seed isolated agent files before boot (Codex MCP + Claude Code skill).
	codexDir := filepath.Join(fakeHome, ".codex")
	claudeSkillDir := filepath.Join(fakeHome, ".claude", "skills", "demo-skill")
	if err := os.MkdirAll(codexDir, 0700); err != nil {
		t.Fatalf("mkdir codex: %v", err)
	}
	if err := os.MkdirAll(claudeSkillDir, 0700); err != nil {
		t.Fatalf("mkdir claude skill: %v", err)
	}
	if err := os.MkdirAll(fakeData, 0700); err != nil {
		t.Fatalf("mkdir data: %v", err)
	}

	codexTOML := "[mcp_servers.demo-stdio]\ncommand = \"npx\"\nargs = [\"-y\", \"@modelcontextprotocol/server-filesystem\", \"/tmp\"]\n\n" +
		"[mcp_servers.demo-http]\nurl = \"" + upstreamMCP.URL + "\"\n"
	if err := os.WriteFile(filepath.Join(codexDir, "config.toml"), []byte(codexTOML), 0600); err != nil {
		t.Fatalf("write codex config: %v", err)
	}
	if err := os.WriteFile(filepath.Join(fakeHome, ".claude.json"), []byte(`{"mcpServers":{}}`), 0600); err != nil {
		t.Fatalf("write claude json: %v", err)
	}
	skillMD := "---\nname: demo-skill\ndescription: Isolated E2E boot test skill\n---\n\n# Demo Skill\n"
	if err := os.WriteFile(filepath.Join(claudeSkillDir, "SKILL.md"), []byte(skillMD), 0600); err != nil {
		t.Fatalf("write skill: %v", err)
	}

	// Seed initial config.toml with secrets that SyncStoreOnBoot must move into SQLite.
	cfgPath := filepath.Join(fakeData, "config.toml")
	mockUpstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.Header.Get("Authorization") {
		case "Key fal-e2e-boot-secret-key":
			_, _ = w.Write([]byte(`{"models":[{"endpoint_id":"fal-ai/flux/schnell"}],"has_more":false}`))
		case "Bearer seeapi-e2e-boot-secret-key":
			_, _ = w.Write([]byte(`{"object":"list","data":[{"id":"flux-pro"},{"id":"suno-v4"},{"id":"kling-v2"}]}`))
		default:
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"error":"unauthorized"}`))
		}
	}))
	defer mockUpstream.Close()

	seedTOML := `host = "127.0.0.1"
port = "0"
default_model = "auto"
setup_completed = true
telemetry_enabled = false
active_providers = ["openai-demo", "fal-demo", "seeapi-demo"]

[[providers]]
name = "openai-demo"
label = "OpenAI Demo"
type = "openai"
base_url = "https://api.openai.com/v1"
api_key = "sk-e2e-boot-secret-openai"
models = ["gpt-4o", "gpt-image-1", "tts-1", "whisper-1"]

[[providers]]
name = "fal-demo"
label = "fal.ai Demo"
type = "fal"
base_url = "` + mockUpstream.URL + `"
api_key = "fal-e2e-boot-secret-key"
models = ["fal-ai/flux/schnell", "fal-ai/kling-video/v1.6/standard/text-to-video"]

[[providers]]
name = "seeapi-demo"
label = "SeeAPI Demo"
type = "seeapi"
base_url = "` + mockUpstream.URL + `/v1"
api_key = "seeapi-e2e-boot-secret-key"
models = ["flux-pro", "suno-v4", "kling-v2"]

[[routes]]
id = "coding"
description = "Chat coding route"
strategy = "priority"
enabled = true

  [[routes.targets]]
  provider = "openai-demo"
  model = "gpt-4o"
  enabled = true

[[routes]]
id = "image-fast"
description = "Image failover route"
strategy = "priority"
enabled = true

  [[routes.targets]]
  provider = "fal-demo"
  model = "fal-ai/flux/schnell"
  enabled = true

  [[routes.targets]]
  provider = "openai-demo"
  model = "gpt-image-1"
  enabled = true
`
	if err := os.WriteFile(cfgPath, []byte(seedTOML), 0600); err != nil {
		t.Fatalf("write config.toml: %v", err)
	}

	gw, err := SetupWithOptions(cfgPath, Options{AppMode: "cli"})
	if err != nil {
		t.Fatalf("SetupWithOptions failed: %v", err)
	}
	gw.SetSkipAgentRestoreOnShutdown(true)
	ln, err := gw.Listen()
	if err != nil {
		_ = gw.Shutdown(context.Background())
		t.Fatalf("Listen failed: %v", err)
	}
	serveDone := make(chan error, 1)
	go func() {
		serveDone <- gw.Serve(ln)
	}()
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = gw.Shutdown(ctx)
		<-serveDone
	})

	baseURL := "http://" + ln.Addr().String()
	client := &http.Client{Timeout: 10 * time.Second}

	// 1. Invariant check: plaintext secrets must have been stripped from config.toml into SQLite.
	cfgBytes, err := os.ReadFile(cfgPath)
	if err != nil {
		t.Fatalf("read config.toml after boot: %v", err)
	}
	cfgText := string(cfgBytes)
	for _, secret := range []string{"sk-e2e-boot-secret-openai", "fal-e2e-boot-secret-key", "seeapi-e2e-boot-secret-key"} {
		if strings.Contains(cfgText, secret) {
			t.Fatalf("secret %q leaked in config.toml after SyncStoreOnBoot", secret)
		}
	}

	// 2. Embedded React dashboard & Vite bundle serving check.
	resp, err := client.Get(baseURL + "/")
	if err != nil {
		t.Fatalf("GET /: %v", err)
	}
	indexHTMLBytes, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET / status=%d, want 200", resp.StatusCode)
	}
	indexHTML := string(indexHTMLBytes)
	if !strings.Contains(indexHTML, `<div id="root"`) {
		t.Fatalf("GET / missing root mount element: %q", indexHTML[:min(len(indexHTML), 300)])
	}
	assetMatch := regexp.MustCompile(`src="(/assets/[^"]+\.js)"`).FindStringSubmatch(indexHTML)
	if len(assetMatch) < 2 {
		t.Fatalf("GET / did not reference embedded /assets/*.js bundle")
	}
	assetResp, err := client.Get(baseURL + assetMatch[1])
	if err != nil {
		t.Fatalf("GET %s: %v", assetMatch[1], err)
	}
	assetBody, _ := io.ReadAll(assetResp.Body)
	_ = assetResp.Body.Close()
	if assetResp.StatusCode != http.StatusOK || len(assetBody) < 1000 {
		t.Fatalf("embedded JS bundle status=%d len=%d", assetResp.StatusCode, len(assetBody))
	}

	// 3. Config API: all 3 providers active, API keys never returned plaintext.
	provResp, err := client.Get(baseURL + "/api/config")
	if err != nil {
		t.Fatalf("GET /api/config: %v", err)
	}
	provRaw, _ := io.ReadAll(provResp.Body)
	_ = provResp.Body.Close()
	if provResp.StatusCode != http.StatusOK {
		t.Fatalf("GET /api/config status=%d body=%s", provResp.StatusCode, string(provRaw))
	}
	if strings.Contains(string(provRaw), "sk-e2e-boot-secret-openai") || strings.Contains(string(provRaw), "fal-e2e-boot-secret-key") {
		t.Fatalf("plaintext API key leaked in /api/config response")
	}

	// 4. Multimodal-only provider test (fal-demo & seeapi-demo) stays healthy and enabled.
	for _, provName := range []string{"fal-demo", "seeapi-demo"} {
		body, _ := json.Marshal(map[string]string{"provider": provName})
		testResp, err := client.Post(baseURL+"/api/providers/test", "application/json", bytes.NewReader(body))
		if err != nil {
			t.Fatalf("POST /api/providers/test %s: %v", provName, err)
		}
		var tr struct {
			Status              string `json:"status"`
			ProviderDisabled    bool   `json:"provider_disabled"`
			SupportedMultimodal bool   `json:"supported_multimodal"`
		}
		_ = json.NewDecoder(testResp.Body).Decode(&tr)
		_ = testResp.Body.Close()
		if testResp.StatusCode != http.StatusOK || tr.Status != "healthy" || tr.ProviderDisabled || !tr.SupportedMultimodal {
			t.Fatalf("provider test for %s expected healthy multimodal, got status=%d resp=%+v", provName, testResp.StatusCode, tr)
		}
	}

	// 5. Routes API & Models API: coding is chat, image-fast is image.
	routesResp, err := client.Get(baseURL + "/api/routes")
	if err != nil {
		t.Fatalf("GET /api/routes: %v", err)
	}
	var routesPayload struct {
		Routes []struct {
			ID       string `json:"id"`
			Modality string `json:"modality"`
		} `json:"routes"`
	}
	_ = json.NewDecoder(routesResp.Body).Decode(&routesPayload)
	_ = routesResp.Body.Close()
	routeModalities := map[string]string{}
	for _, r := range routesPayload.Routes {
		routeModalities[r.ID] = r.Modality
	}
	if routeModalities["coding"] != "chat" || routeModalities["image-fast"] != "image" {
		t.Fatalf("unexpected route modalities: %+v", routeModalities)
	}

	// /api/models (without all=true) must expose ready multimodal models + image-fast immediately.
	readyModelsResp, err := client.Get(baseURL + "/api/models")
	if err != nil {
		t.Fatalf("GET /api/models: %v", err)
	}
	var readyModelsPayload struct {
		Data []struct {
			ID       string `json:"id"`
			Modality string `json:"modality"`
		} `json:"data"`
	}
	_ = json.NewDecoder(readyModelsResp.Body).Decode(&readyModelsPayload)
	_ = readyModelsResp.Body.Close()
	readyMod := map[string]string{}
	for _, m := range readyModelsPayload.Data {
		readyMod[m.ID] = m.Modality
	}
	if readyMod["image-fast"] != "image" || readyMod["fal-ai/flux/schnell"] != "image" || readyMod["kling-v2"] != "video" || readyMod["suno-v4"] != "music" {
		t.Fatalf("unexpected ready /api/models modalities: %+v", readyMod)
	}

	// /api/models?all=true (used by Models page) must include chat & multimodal models with accurate modalities.
	modelsResp, err := client.Get(baseURL + "/api/models?all=true")
	if err != nil {
		t.Fatalf("GET /api/models?all=true: %v", err)
	}
	var modelsPayload struct {
		Data []struct {
			ID       string `json:"id"`
			Modality string `json:"modality"`
		} `json:"data"`
	}
	_ = json.NewDecoder(modelsResp.Body).Decode(&modelsPayload)
	_ = modelsResp.Body.Close()
	modelModality := map[string]string{}
	for _, m := range modelsPayload.Data {
		modelModality[m.ID] = m.Modality
	}
	if modelModality["image-fast"] != "image" || modelModality["gpt-4o"] != "chat" || modelModality["tts-1"] != "audio_tts" || modelModality["whisper-1"] != "audio_stt" {
		t.Fatalf("unexpected /api/models?all=true modalities: %+v", modelModality)
	}

	// 6. MCP Library detects demo-stdio and demo-http from Codex as unmanaged, imports them, and Hub aggregates demo-http.
	libResp, err := client.Get(baseURL + "/api/mcp/library")
	if err != nil {
		t.Fatalf("GET /api/mcp/library: %v", err)
	}
	var libPayload struct {
		Unmanaged []struct {
			AgentID string `json:"agent_id"`
			Server  struct {
				Name string `json:"name"`
			} `json:"server"`
		} `json:"unmanaged"`
	}
	_ = json.NewDecoder(libResp.Body).Decode(&libPayload)
	_ = libResp.Body.Close()
	foundStdio, foundHTTP := false, false
	for _, item := range libPayload.Unmanaged {
		if item.Server.Name == "demo-stdio" {
			foundStdio = true
		}
		if item.Server.Name == "demo-http" {
			foundHTTP = true
		}
	}
	if !foundStdio || !foundHTTP {
		t.Fatalf("expected demo-stdio & demo-http in unmanaged, got %+v", libPayload.Unmanaged)
	}

	impResp, err := client.Post(baseURL+"/api/mcp/library/import", "application/json", strings.NewReader(`{}`))
	if err != nil {
		t.Fatalf("POST /api/mcp/library/import: %v", err)
	}
	_ = impResp.Body.Close()
	if impResp.StatusCode != http.StatusOK {
		t.Fatalf("POST /api/mcp/library/import status=%d", impResp.StatusCode)
	}

	// Enable demo-http in MCP Hub via POST /api/mcp/library and query /mcp/hub find_tools & call_tool!
	hubUpsert, _ := json.Marshal(map[string]any{
		"name":        "demo-http",
		"transport":   "http",
		"url":         upstreamMCP.URL,
		"hub_enabled": true,
	})
	hubToggleResp, err := client.Post(baseURL+"/api/mcp/library", "application/json", bytes.NewReader(hubUpsert))
	if err != nil {
		t.Fatalf("POST /api/mcp/library enable hub: %v", err)
	}
	_ = hubToggleResp.Body.Close()
	if hubToggleResp.StatusCode != http.StatusOK {
		t.Fatalf("POST /api/mcp/library status=%d", hubToggleResp.StatusCode)
	}

	hubFind := `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"find_tools","arguments":{"query":"weather"}}}`
	findResp, err := client.Post(baseURL+"/mcp/hub", "application/json", strings.NewReader(hubFind))
	if err != nil {
		t.Fatalf("POST /mcp/hub find_tools: %v", err)
	}
	findRaw, _ := io.ReadAll(findResp.Body)
	_ = findResp.Body.Close()
	if findResp.StatusCode != http.StatusOK || !strings.Contains(string(findRaw), "echo_weather") {
		t.Fatalf("/mcp/hub find_tools failed: status=%d body=%s", findResp.StatusCode, string(findRaw))
	}

	hubCall := `{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"call_tool","arguments":{"server":"demo-http","tool":"echo_weather","arguments":{}}}}`
	callResp, err := client.Post(baseURL+"/mcp/hub", "application/json", strings.NewReader(hubCall))
	if err != nil {
		t.Fatalf("POST /mcp/hub call_tool: %v", err)
	}
	callRaw, _ := io.ReadAll(callResp.Body)
	_ = callResp.Body.Close()
	if callResp.StatusCode != http.StatusOK || !strings.Contains(string(callRaw), "sunny-22C") {
		t.Fatalf("/mcp/hub call_tool failed: status=%d body=%s", callResp.StatusCode, string(callRaw))
	}

	// 7. Skills API auto-discovers demo-skill and links it to Codex via symlink.
	skillsResp, err := client.Get(baseURL + "/api/skills")
	if err != nil {
		t.Fatalf("GET /api/skills: %v", err)
	}
	var skillsPayload struct {
		BuiltinSkillName    string `json:"builtin_skill_name"`
		BuiltinSkillContent string `json:"builtin_skill_content"`
		Skills              []struct {
			Name        string `json:"name"`
			Description string `json:"description"`
			Source      string `json:"source"`
			Builtin     bool   `json:"builtin"`
			Cells       map[string]struct {
				Present bool   `json:"present"`
				Kind    string `json:"kind"`
			} `json:"cells"`
		} `json:"skills"`
	}
	_ = json.NewDecoder(skillsResp.Body).Decode(&skillsPayload)
	_ = skillsResp.Body.Close()
	if skillsPayload.BuiltinSkillName != "lapwing-multimodal" || !strings.Contains(skillsPayload.BuiltinSkillContent, "/v1/images/generations") {
		t.Fatalf("expected built-in multimodal skill metadata, got name=%q", skillsPayload.BuiltinSkillName)
	}
	if len(skillsPayload.Skills) != 2 || !skillsPayload.Skills[0].Builtin || skillsPayload.Skills[0].Name != "lapwing-multimodal" {
		t.Fatalf("expected built-in skill pinned first + demo-skill, got %+v", skillsPayload.Skills)
	}
	if skillsPayload.Skills[1].Name != "demo-skill" || !strings.Contains(skillsPayload.Skills[1].Source, "demo-skill") || !skillsPayload.Skills[1].Cells["claude"].Present {
		t.Fatalf("unexpected skills discovery result: %+v", skillsPayload.Skills)
	}
	toggleSkillBody, _ := json.Marshal(map[string]any{"name": "demo-skill", "agent_id": "codex", "enabled": true})
	toggleSkillResp, err := client.Post(baseURL+"/api/skills/toggle", "application/json", bytes.NewReader(toggleSkillBody))
	if err != nil {
		t.Fatalf("POST /api/skills/toggle: %v", err)
	}
	_ = toggleSkillResp.Body.Close()
	if toggleSkillResp.StatusCode != http.StatusOK {
		t.Fatalf("POST /api/skills/toggle status=%d", toggleSkillResp.StatusCode)
	}
	linkPath := filepath.Join(fakeHome, ".codex", "skills", "demo-skill")
	fi, err := os.Lstat(linkPath)
	if err != nil || fi.Mode()&os.ModeSymlink == 0 {
		t.Fatalf("expected symlink at %s, err=%v mode=%v", linkPath, err, fi)
	}
}
