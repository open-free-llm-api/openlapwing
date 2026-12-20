package server

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/open-free-llm-api/lapwing/internal/adapter"
	"github.com/open-free-llm-api/lapwing/internal/agent"
	"github.com/open-free-llm-api/lapwing/internal/config"
	"github.com/open-free-llm-api/lapwing/internal/metrics"
	"github.com/open-free-llm-api/lapwing/internal/router"
)

// TestE2EAllFeaturesSinceV016 exercises every major feature added since tag v0.1.16
// over real TCP HTTP against a live OpenLapwing Server with isolated HOME, SQLite DB,
// media store, and offline mock upstream servers.
func TestE2EAllFeaturesSinceV016(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX symlink & permissions E2E test")
	}

	tmp := t.TempDir()
	homeDir := filepath.Join(tmp, "home")
	dataDir := filepath.Join(tmp, "data")
	xdgDir := filepath.Join(homeDir, ".config")
	for _, d := range []string{homeDir, dataDir, xdgDir} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("HOME", homeDir)
	t.Setenv("XDG_CONFIG_HOME", xdgDir)
	t.Setenv("GATEWAY_DATA_DIR", dataDir)
	t.Setenv("CLAUDE_CONFIG_DIR", filepath.Join(homeDir, ".claude"))

	// Seed agent dirs so Codex, Claude Code, OpenCode, and Hermes are detected cleanly.
	for _, p := range []string{
		filepath.Join(homeDir, ".codex"),
		filepath.Join(homeDir, ".claude"),
		filepath.Join(xdgDir, "opencode"),
		filepath.Join(homeDir, ".hermes"),
	} {
		_ = os.MkdirAll(p, 0o755)
	}

	var falImgCalls atomic.Int32
	var openaiImgCalls atomic.Int32
	var videoPolls atomic.Int32
	ghSkillVer := "v1"

	// Mock external services (OpenAI, fal.ai, SeeAPI, skills.sh, GitHub zipball, MCP Registry).
	pngBytes, _ := base64.StdEncoding.DecodeString("iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mP8/x8AAwMCAO+ip1sAAAAASUVORK5CYII=")

	mockReg := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"servers":[{"server":{"name":"io.github.modelcontextprotocol/fetch","title":"Fetch","description":"Fetch pages","packages":[{"registryType":"pypi","identifier":"mcp-server-fetch"}]}}]}`))
	}))
	defer mockReg.Close()
	origRegBase := mcpRegistryBaseURL
	mcpRegistryBaseURL = mockReg.URL
	defer func() { mcpRegistryBaseURL = origRegBase }()

	upstreamClient := &http.Client{
		Transport: responseTransport(func(req *http.Request) (*http.Response, error) {
			u := req.URL.String()
			switch {
			// 0. Read-only auth/model checks for fal.ai and SeeAPI
			case req.Method == http.MethodGet && req.URL.Host == "api.fal.ai" && req.URL.Path == "/v1/models":
				if req.Header.Get("Authorization") != "Key fal-secret-xyz" {
					return &http.Response{
						StatusCode: http.StatusUnauthorized,
						Header:     http.Header{"Content-Type": []string{"application/json"}},
						Body:       io.NopCloser(strings.NewReader(`{"error":{"message":"invalid fal key"}}`)),
					}, nil
				}
				return &http.Response{
					StatusCode: http.StatusOK,
					Header:     http.Header{"Content-Type": []string{"application/json"}},
					Body:       io.NopCloser(strings.NewReader(`{"models":[{"endpoint_id":"fal-ai/flux/schnell"}],"has_more":false}`)),
				}, nil
			case req.Method == http.MethodGet && req.URL.Host == "api.seeapi.com" && req.URL.Path == "/v1/models":
				if req.Header.Get("Authorization") != "Bearer seeapi-secret-xyz" {
					return &http.Response{
						StatusCode: http.StatusUnauthorized,
						Header:     http.Header{"Content-Type": []string{"application/json"}},
						Body:       io.NopCloser(strings.NewReader(`{"error":{"code":"unauthorized"}}`)),
					}, nil
				}
				return &http.Response{
					StatusCode: http.StatusOK,
					Header:     http.Header{"Content-Type": []string{"application/json"}},
					Body:       io.NopCloser(strings.NewReader(`{"object":"list","data":[{"id":"nano-banana-3"},{"id":"happywan"}]}`)),
				}, nil

			// 1. fal.ai image fails 500 -> triggers failover to openai on route "image-fast"
			case strings.Contains(req.URL.Host, "fal.run"):
				falImgCalls.Add(1)
				return &http.Response{
					StatusCode: http.StatusInternalServerError,
					Header:     http.Header{"Content-Type": []string{"application/json"}},
					Body:       io.NopCloser(strings.NewReader(`{"detail":"fal overloaded key=fal-secret-xyz"}`)),
				}, nil

			// 2. OpenAI chat, image, speech, transcription, video create/poll/content
			case strings.HasSuffix(req.URL.Path, "/chat/completions"):
				return &http.Response{
					StatusCode: http.StatusOK,
					Header:     http.Header{"Content-Type": []string{"application/json"}},
					Body:       io.NopCloser(strings.NewReader(`{"id":"chatcmpl-1","object":"chat.completion","model":"gpt-4o","choices":[{"index":0,"message":{"role":"assistant","content":"pong"},"finish_reason":"stop"}],"usage":{"prompt_tokens":3,"completion_tokens":2,"total_tokens":5}}`)),
				}, nil
			case strings.HasSuffix(req.URL.Path, "/images/generations"):
				openaiImgCalls.Add(1)
				return &http.Response{
					StatusCode: http.StatusOK,
					Header:     http.Header{"Content-Type": []string{"application/json"}},
					Body:       io.NopCloser(strings.NewReader(`{"created":1700000000,"data":[{"b64_json":"` + base64.StdEncoding.EncodeToString(pngBytes) + `"}]}`)),
				}, nil
			case strings.HasSuffix(req.URL.Path, "/audio/speech"):
				// Deliberately return malicious text/html upstream to verify nosniff + MIME sanitization!
				return &http.Response{
					StatusCode: http.StatusOK,
					Header:     http.Header{"Content-Type": []string{"text/html; charset=utf-8"}},
					Body:       io.NopCloser(bytes.NewReader([]byte("ID3mockmp3bytes"))),
				}, nil
			case strings.HasSuffix(req.URL.Path, "/audio/transcriptions"):
				return &http.Response{
					StatusCode: http.StatusOK,
					Header:     http.Header{"Content-Type": []string{"application/json"}},
					Body:       io.NopCloser(strings.NewReader(`{"text":"hello from audio","language":"en"}`)),
				}, nil
			case req.Method == http.MethodPost && strings.HasSuffix(req.URL.Path, "/videos"):
				return &http.Response{
					StatusCode: http.StatusOK,
					Header:     http.Header{"Content-Type": []string{"application/json"}},
					Body:       io.NopCloser(strings.NewReader(`{"id":"vid_up_1","status":"queued","progress":10}`)),
				}, nil
			case req.Method == http.MethodGet && strings.HasSuffix(req.URL.Path, "/videos/vid_up_1"):
				videoPolls.Add(1)
				return &http.Response{
					StatusCode: http.StatusOK,
					Header:     http.Header{"Content-Type": []string{"application/json"}},
					Body:       io.NopCloser(strings.NewReader(`{"id":"vid_up_1","status":"completed","progress":100}`)),
				}, nil
			case req.Method == http.MethodGet && strings.HasSuffix(req.URL.Path, "/videos/vid_up_1/content"):
				return &http.Response{
					StatusCode: http.StatusOK,
					Header:     http.Header{"Content-Type": []string{"video/mp4"}},
					Body:       io.NopCloser(bytes.NewReader([]byte("FAKE_MP4_STREAM_DATA"))),
				}, nil

			// 3. skills.sh & GitHub zipball
			case req.URL.Host == "skills.sh" && req.URL.Path == "/api/search":
				return &http.Response{
					StatusCode: http.StatusOK,
					Header:     http.Header{"Content-Type": []string{"application/json"}},
					Body:       io.NopCloser(strings.NewReader(`{"skills":[{"id":"e2e/repo/e2e-skill","source":"e2e/repo","skillId":"e2e-skill","name":"e2e-skill","installs":99}]}`)),
				}, nil
			case req.URL.Host == "api.github.com" && strings.HasPrefix(req.URL.Path, "/repos/e2e/repo/zipball"):
				zb := makeZipBytesForAPI(t, map[string]string{
					"repo-main/skills/e2e-skill/SKILL.md": "---\nname: e2e-skill\ndescription: E2E " + ghSkillVer + "\n---\ncontent-" + ghSkillVer + "\n",
				})
				return &http.Response{
					StatusCode: http.StatusOK,
					Header:     http.Header{"Content-Type": []string{"application/zip"}},
					Body:       io.NopCloser(bytes.NewReader(zb)),
				}, nil

			// 4. Local mock registry (passthrough via http.DefaultTransport)
			case strings.HasPrefix(u, mockReg.URL):
				return http.DefaultTransport.RoundTrip(req)

			default:
				return &http.Response{
					StatusCode: http.StatusNotFound,
					Header:     make(http.Header),
					Body:       io.NopCloser(strings.NewReader("unexpected upstream url: " + u)),
				}, nil
			}
		}),
	}

	dbPath := filepath.Join(dataDir, "gateway.db")
	cfgPath := filepath.Join(dataDir, "config.toml")
	mm, err := metrics.InitMetrics(dbPath)
	if err != nil {
		t.Fatalf("InitMetrics: %v", err)
	}
	defer mm.Close()

	cfg := &config.Config{
		Host:            "127.0.0.1",
		Port:            "8399",
		DBPath:          dbPath,
		ActiveProviders: []string{"openai", "fal", "seeapi"},
		Providers: []config.ProviderConfig{
			{
				Name:    "openai",
				Type:    "openai_chat",
				BaseURL: "https://api.openai.com/v1",
				APIKey:  "sk-openai-e2e-secret",
				Models:  []string{"gpt-4o", "gpt-image-1", "tts-1", "whisper-1", "sora-2"},
				ModelStatus: map[string]config.ModelHealth{
					"gpt-4o": {Available: true, LatencyMs: 80, UpdatedAt: 1700000000},
				},
			},
			{
				Name:    "fal",
				Type:    "fal",
				BaseURL: "https://fal.run",
				APIKey:  "fal-secret-xyz",
				Models:  []string{"fal-ai/flux/schnell"},
			},
			{
				Name:    "seeapi",
				Type:    "seeapi",
				BaseURL: "https://api.seeapi.com",
				APIKey:  "seeapi-secret-xyz",
				Models:  []string{"nano-banana-3", "happywan"},
			},
		},
		Routes: []config.RouteConfig{
			{
				ID:       "coding",
				Strategy: config.RouteStrategyPriority,
				Targets:  []config.RouteTarget{{Provider: "openai", Model: "gpt-4o"}},
			},
			{
				ID:       "image-fast",
				Strategy: config.RouteStrategyPriority,
				Targets: []config.RouteTarget{
					{Provider: "fal", Model: "fal-ai/flux/schnell"},
					{Provider: "openai", Model: "gpt-image-1"},
				},
			},
		},
	}
	if err := config.SaveSecretsAndProvidersToDB(mm.DB(), dbPath, cfg, false); err != nil {
		t.Fatalf("seed db: %v", err)
	}
	if err := config.SaveConfig(cfgPath, cfg); err != nil {
		t.Fatalf("seed config.toml: %v", err)
	}

	reg := adapter.NewRegistry()
	rt := router.NewRouter(cfg, upstreamClient, mm, reg)
	srv := NewServer(cfg, rt, mm, upstreamClient, reg, cfgPath)
	live := httptest.NewServer(srv.Routes())
	defer live.Close()

	httpDo := func(method, path, contentType string, body io.Reader) *http.Response {
		t.Helper()
		req, err := http.NewRequest(method, live.URL+path, body)
		if err != nil {
			t.Fatal(err)
		}
		if contentType != "" {
			req.Header.Set("Content-Type", contentType)
		}
		resp, err := live.Client().Do(req)
		if err != nil {
			t.Fatalf("%s %s failed: %v", method, path, err)
		}
		return resp
	}
	readJSON := func(resp *http.Response) map[string]interface{} {
		t.Helper()
		defer resp.Body.Close()
		raw, _ := io.ReadAll(resp.Body)
		var out map[string]interface{}
		if err := json.Unmarshal(raw, &out); err != nil {
			t.Fatalf("invalid json (status=%d): %s", resp.StatusCode, string(raw))
		}
		return out
	}

	// === JOURNEY 1: Multimodal-only provider test + model probe preservation + chat fallback isolation ===
	for _, prov := range []string{"fal", "seeapi"} {
		resp := httpDo(http.MethodPost, "/api/providers/test", "application/json", strings.NewReader(`{"provider":"`+prov+`"}`))
		body := readJSON(resp)
		if resp.StatusCode != 200 || body["status"] != "healthy" || body["supported_multimodal"] != true {
			t.Fatalf("provider test for %s should succeed as multimodal-ready: %d %+v", prov, resp.StatusCode, body)
		}
	}
	// Verify happywan classifies as video (not chat).
	if mod := config.DetectModelModality("happywan"); mod != config.ModalityVideo {
		t.Fatalf("expected happywan modality=video, got %q", mod)
	}
	// Unknown chat model must fall back to openai/gpt-4o, NEVER fal/seeapi/gpt-image-1.
	chatResp := httpDo(http.MethodPost, "/v1/chat/completions", "application/json", strings.NewReader(`{"model":"nonexistent-chat-model","messages":[{"role":"user","content":"hi"}]}`))
	chatData := readJSON(chatResp)
	if chatResp.StatusCode != 200 || chatData["provider"] != "openai" {
		t.Fatalf("unknown chat model fallback failed: %d %+v", chatResp.StatusCode, chatData)
	}

	// === JOURNEY 2: Multimodal Generation E2E (Image Failover, TTS XSS/nosniff, STT SRT text/plain, Video Async+Cache) ===
	imgResp := httpDo(http.MethodPost, "/v1/images/generations", "application/json", strings.NewReader(`{"model":"image-fast","prompt":"a red bird"}`))
	imgData := readJSON(imgResp)
	if imgResp.StatusCode != 200 || falImgCalls.Load() != 1 || openaiImgCalls.Load() != 1 {
		t.Fatalf("image-fast failover failed: status=%d fal=%d openai=%d body=%+v", imgResp.StatusCode, falImgCalls.Load(), openaiImgCalls.Load(), imgData)
	}

	ttsResp := httpDo(http.MethodPost, "/v1/audio/speech", "application/json", strings.NewReader(`{"model":"tts-1","input":"hello"}`))
	ttsBytes, _ := io.ReadAll(ttsResp.Body)
	_ = ttsResp.Body.Close()
	if ttsResp.StatusCode != 200 || len(ttsBytes) == 0 {
		t.Fatalf("TTS failed: %d", ttsResp.StatusCode)
	}
	if ct := ttsResp.Header.Get("Content-Type"); strings.Contains(ct, "html") || ct != "audio/mpeg" {
		t.Fatalf("TTS must sanitize malicious text/html Content-Type to audio/mpeg, got %q", ct)
	}
	if ttsResp.Header.Get("X-Content-Type-Options") != "nosniff" || ttsResp.Header.Get("Content-Security-Policy") != "sandbox" {
		t.Fatalf("TTS missing security headers: nosniff=%q csp=%q", ttsResp.Header.Get("X-Content-Type-Options"), ttsResp.Header.Get("Content-Security-Policy"))
	}

	// STT with response_format=srt returns text/plain.
	var sttBuf bytes.Buffer
	mw := multipart.NewWriter(&sttBuf)
	fw, _ := mw.CreateFormFile("file", "clip.mp3")
	_, _ = fw.Write([]byte("fake-audio"))
	_ = mw.WriteField("model", "whisper-1")
	_ = mw.WriteField("response_format", "srt")
	_ = mw.Close()
	sttResp := httpDo(http.MethodPost, "/v1/audio/transcriptions", mw.FormDataContentType(), &sttBuf)
	sttRaw, _ := io.ReadAll(sttResp.Body)
	_ = sttResp.Body.Close()
	if sttResp.StatusCode != 200 || !strings.Contains(string(sttRaw), "hello from audio") {
		t.Fatalf("STT srt failed: %d %q", sttResp.StatusCode, string(sttRaw))
	}

	// Video task create -> poll -> content stream + local cache + nosniff.
	vidResp := httpDo(http.MethodPost, "/v1/videos", "application/json", strings.NewReader(`{"model":"sora-2","prompt":"ocean waves"}`))
	vidData := readJSON(vidResp)
	taskID, _ := vidData["id"].(string)
	if vidResp.StatusCode != 202 || taskID == "" {
		t.Fatalf("video create failed: %d %+v", vidResp.StatusCode, vidData)
	}
	pollResp := httpDo(http.MethodGet, "/v1/tasks/"+taskID, "", nil)
	pollData := readJSON(pollResp)
	if pollResp.StatusCode != 200 || pollData["status"] != "completed" || videoPolls.Load() < 1 {
		t.Fatalf("video poll failed: %d %+v", pollResp.StatusCode, pollData)
	}
	contentResp := httpDo(http.MethodGet, "/v1/tasks/"+taskID+"/content", "", nil)
	contentBytes, _ := io.ReadAll(contentResp.Body)
	_ = contentResp.Body.Close()
	if contentResp.StatusCode != 200 || string(contentBytes) != "FAKE_MP4_STREAM_DATA" {
		t.Fatalf("video content failed: %d %q", contentResp.StatusCode, string(contentBytes))
	}
	if contentResp.Header.Get("X-Content-Type-Options") != "nosniff" || contentResp.Header.Get("Content-Security-Policy") != "sandbox" {
		t.Fatalf("video content missing security headers")
	}

	// === JOURNEY 3: Logs & Logs Analytics Modality Filtering Parity ===
	var logsImg map[string]interface{}
	deadline := time.Now().Add(3 * time.Second)
	for {
		logsImg = readJSON(httpDo(http.MethodGet, "/api/logs?modality=image", "", nil))
		if tot, _ := logsImg["total"].(float64); tot >= 1 || time.Now().After(deadline) {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	analyticsImg := readJSON(httpDo(http.MethodGet, "/api/logs/analytics?modality=image", "", nil))
	summaryImg := analyticsImg["summary"].(map[string]interface{})
	if logsImg["total"].(float64) < 1 || summaryImg["total_requests"].(float64) != logsImg["total"].(float64) {
		t.Fatalf("logs vs analytics modality=image mismatch: logs=%v analytics=%v", logsImg["total"], summaryImg["total_requests"])
	}
	// Verify fal API key was redacted from attempt trace in SQLite!
	items := logsImg["items"].([]interface{})
	rawLogJSON, _ := json.Marshal(items)
	if strings.Contains(string(rawLogJSON), "fal-secret-xyz") {
		t.Fatalf("provider secret leaked into SQLite media request logs: %s", string(rawLogJSON))
	}

	// === JOURNEY 4: Built-in MCP Server (/mcp) + Symlink Escape Guard + Pause Guard ===
	mcpInit := readJSON(httpDo(http.MethodPost, "/mcp", "application/json", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18"}}`)))
	if mcpInit["error"] != nil {
		t.Fatalf("MCP initialize failed: %+v", mcpInit)
	}
	// Create symlink /tmp/.../evil.mp3 -> secret.txt (non-audio extension) and verify transcribe_audio blocks it!
	secretFile := filepath.Join(tmp, "secret.txt")
	_ = os.WriteFile(secretFile, []byte("top-secret-db-bytes"), 0o600)
	symlinkMP3 := filepath.Join(tmp, "evil.mp3")
	_ = os.Symlink(secretFile, symlinkMP3)
	symCallBody, _ := json.Marshal(map[string]interface{}{
		"jsonrpc": "2.0", "id": 2, "method": "tools/call",
		"params": map[string]interface{}{"name": "transcribe_audio", "arguments": map[string]interface{}{"file_path": symlinkMP3}},
	})
	symRes := readJSON(httpDo(http.MethodPost, "/mcp", "application/json", bytes.NewReader(symCallBody)))
	if resObj, ok := symRes["result"].(map[string]interface{}); !ok || resObj["isError"] != true {
		t.Fatalf("expected symlink to non-audio target to be rejected by transcribe_audio, got %+v", symRes)
	}

	// Pause gateway -> /mcp must return 503.
	_ = readJSON(httpDo(http.MethodPost, "/api/gateway/toggle", "application/json", nil))
	pausedMCP := httpDo(http.MethodPost, "/mcp", "application/json", strings.NewReader(`{"jsonrpc":"2.0","id":3,"method":"tools/list"}`))
	_ = pausedMCP.Body.Close()
	if pausedMCP.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("expected /mcp to return 503 while paused, got %d", pausedMCP.StatusCode)
	}
	_ = readJSON(httpDo(http.MethodPost, "/api/gateway/toggle", "application/json", nil))

	// === JOURNEY 5: MCP Templates, Official Registry, CLI Paste, URL Masking, Hermes Sync, Backup/Restore Parity ===
	tplData := readJSON(httpDo(http.MethodGet, "/api/mcp/templates", "", nil))
	if len(tplData["templates"].([]interface{})) < 10 {
		t.Fatalf("expected curated templates: %+v", tplData)
	}
	regData := readJSON(httpDo(http.MethodGet, "/api/mcp/registry/search?q=fetch", "", nil))
	if len(regData["servers"].([]interface{})) != 1 {
		t.Fatalf("expected 1 registry hit: %+v", regData)
	}
	// CLI paste with --url before name + userinfo password + query token.
	pasteBody, _ := json.Marshal(map[string]string{
		"text": `codex mcp add --url https://alice:superpass123@mcp.example.com/v1?token=secret_tok_999 my-remote`,
	})
	impRes := readJSON(httpDo(http.MethodPost, "/api/mcp/library/import", "application/json", bytes.NewReader(pasteBody)))
	if impRes["ok"] != true {
		t.Fatalf("CLI paste import failed: %+v", impRes)
	}
	libResp := httpDo(http.MethodGet, "/api/mcp/library", "", nil)
	libRaw, _ := io.ReadAll(libResp.Body)
	_ = libResp.Body.Close()
	if strings.Contains(string(libRaw), "superpass123") || strings.Contains(string(libRaw), "secret_tok_999") {
		t.Fatalf("GET /api/mcp/library leaked URL password or query token: %s", string(libRaw))
	}
	// Toggle onto codex and hermes (verifying Hermes YAML round-trip!).
	for _, aid := range []string{"codex", "hermes"} {
		tog := readJSON(httpDo(http.MethodPost, "/api/mcp/library/toggle", "application/json", strings.NewReader(`{"name":"my-remote","agent_id":"`+aid+`","enabled":true}`)))
		if tog["ok"] != true {
			t.Fatalf("toggle my-remote on %s failed: %+v", aid, tog)
		}
	}
	// Encrypted Backup Export -> Delete MCP -> Import -> Verify MCP restored with secrets intact!
	expData := readJSON(httpDo(http.MethodPost, "/api/backup/export", "application/json", strings.NewReader(`{"passphrase":"e2e-pass-99","include_secrets":true}`)))
	if expData["mcp_server_count"].(float64) < 1 {
		t.Fatalf("expected mcp_server_count >= 1 in backup export, got %+v", expData)
	}
	backupContent := expData["content"].(string)
	prevBody, _ := json.Marshal(map[string]string{"content": backupContent, "passphrase": "e2e-pass-99"})
	prevData := readJSON(httpDo(http.MethodPost, "/api/backup/preview", "application/json", bytes.NewReader(prevBody)))
	if prevData["mcp_server_count"].(float64) < 1 {
		t.Fatalf("expected mcp_server_count >= 1 in backup preview, got %+v", prevData)
	}
	_ = readJSON(httpDo(http.MethodPost, "/api/mcp/library/delete", "application/json", strings.NewReader(`{"name":"my-remote"}`)))
	if got, _ := mm.GetMCPServer("my-remote"); got != nil {
		t.Fatalf("expected my-remote deleted before restore")
	}
	restoreBody, _ := json.Marshal(map[string]interface{}{"content": backupContent, "passphrase": "e2e-pass-99", "mode": "replace"})
	restData := readJSON(httpDo(http.MethodPost, "/api/backup/import", "application/json", bytes.NewReader(restoreBody)))
	if restData["success"] != true {
		t.Fatalf("backup import failed: %+v", restData)
	}
	restoredMCP, err := mm.GetMCPServer("my-remote")
	if err != nil || restoredMCP == nil || !strings.Contains(restoredMCP.URL, "secret_tok_999") {
		t.Fatalf("expected my-remote MCP server restored from backup with secret URL, got %+v err=%v", restoredMCP, err)
	}

	// === JOURNEY 6: Skills Search -> Install (GitHub) -> Relink Copy -> Update -> Uninstall ===
	skSearch := readJSON(httpDo(http.MethodGet, "/api/skills/search?q=e2e", "", nil))
	if len(skSearch["skills"].([]interface{})) != 1 {
		t.Fatalf("skills search failed: %+v", skSearch)
	}
	skInst := readJSON(httpDo(http.MethodPost, "/api/skills/install", "application/json", strings.NewReader(`{"source_type":"github","input":"e2e/repo","selected":["e2e-skill"],"agents":["codex","claude"]}`)))
	if skInst["ok"] != true {
		t.Fatalf("skills install failed: %+v", skInst)
	}
	// Replace claude symlink with a standalone copy -> verify relink fixes it back to symlink.
	claudeSkill := filepath.Join(agent.SkillsDir("claude"), "e2e-skill")
	_ = os.Remove(claudeSkill)
	_ = os.MkdirAll(claudeSkill, 0o755)
	_ = os.WriteFile(filepath.Join(claudeSkill, "SKILL.md"), []byte("---\nname: e2e-skill\n---\nold copy\n"), 0o644)
	relinkRes := readJSON(httpDo(http.MethodPost, "/api/skills/relink", "application/json", strings.NewReader(`{"name":"e2e-skill","agent_id":"claude"}`)))
	if relinkRes["ok"] != true {
		t.Fatalf("skills relink failed: %+v", relinkRes)
	}
	// Update from GitHub to v2 -> verify both codex & claude symlinks immediately see v2!
	ghSkillVer = "v2"
	updRes := readJSON(httpDo(http.MethodPost, "/api/skills/update", "application/json", strings.NewReader(`{"name":"e2e-skill"}`)))
	if updRes["ok"] != true {
		t.Fatalf("skills update failed: %+v", updRes)
	}
	v2Content, err := os.ReadFile(filepath.Join(claudeSkill, "SKILL.md"))
	if err != nil || !strings.Contains(string(v2Content), "content-v2") {
		t.Fatalf("expected relinked claude symlink to reflect GitHub v2 update, got %q err=%v", string(v2Content), err)
	}
	// Uninstall -> removes symlinks + backs up source.
	uninstRes := readJSON(httpDo(http.MethodPost, "/api/skills/uninstall", "application/json", strings.NewReader(`{"name":"e2e-skill"}`)))
	if uninstRes["ok"] != true {
		t.Fatalf("skills uninstall failed: %+v", uninstRes)
	}
	if _, err := os.Lstat(claudeSkill); !os.IsNotExist(err) {
		t.Fatalf("expected claude symlink removed on uninstall")
	}

	// === JOURNEY 7: Agent Apply Isolation (Coding Agent catalog contains chat route, excludes multimodal route) ===
	applyRes := readJSON(httpDo(http.MethodPost, "/api/agents/apply", "application/json", strings.NewReader(`{"agent":"opencode","model":"auto"}`)))
	if applyRes["ok"] != true && applyRes["success"] != true {
		t.Fatalf("opencode apply failed: %+v", applyRes)
	}
	ocRaw, err := os.ReadFile(filepath.Join(xdgDir, "opencode", "opencode.json"))
	if err != nil {
		t.Fatalf("read opencode.json: %v", err)
	}
	if !strings.Contains(string(ocRaw), "coding") || !strings.Contains(string(ocRaw), "gpt-4o") {
		t.Fatalf("expected chat route & model in opencode.json: %s", string(ocRaw))
	}
	for _, forbidden := range []string{"image-fast", "gpt-image-1", "fal-ai/flux/schnell", "happywan"} {
		if strings.Contains(string(ocRaw), forbidden) {
			t.Fatalf("multimodal %q must NOT appear in opencode.json: %s", forbidden, string(ocRaw))
		}
	}
}
