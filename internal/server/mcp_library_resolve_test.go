package server

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/open-free-llm-api/lapwing/internal/agent"
	"github.com/open-free-llm-api/lapwing/internal/config"
)

func TestMCPLibraryBuiltinReservedAndConflicts(t *testing.T) {
	srv, _, do := newMCPLibraryTestServer(t)

	// Reserved names are rejected.
	for _, n := range []string{"lapwing", "lapwing-hub"} {
		if rr := do(http.MethodPost, "/api/mcp/library", `{"name":"`+n+`","command":"x"}`); rr.Code != 400 {
			t.Fatalf("reserved %s: %d", n, rr.Code)
		}
	}

	// Built-in row is present and toggleable on a new agent.
	view := decodeBody(t, do(http.MethodGet, "/api/mcp/library", ""))
	b, ok := view["builtin"].(map[string]interface{})
	if !ok || b["name"] != "lapwing" {
		t.Fatalf("builtin missing: %+v", view["builtin"])
	}
	for _, a := range view["agents"].([]interface{}) {
		if _, has := a.(map[string]interface{})["detected"]; !has {
			t.Fatalf("agent without detected flag: %+v", a)
		}
	}
	if rr := do(http.MethodPost, "/api/mcp/library/toggle", `{"name":"lapwing","agent_id":"pi","enabled":true}`); rr.Code != 200 {
		t.Fatalf("builtin on: %s", rr.Body.String())
	}
	view = decodeBody(t, do(http.MethodGet, "/api/mcp/library", ""))
	cell := view["builtin"].(map[string]interface{})["cells"].(map[string]interface{})["pi"].(map[string]interface{})
	if cell["actual"] != true || cell["in_sync"] != true {
		t.Fatalf("builtin cell: %+v", cell)
	}
	if rr := do(http.MethodPost, "/api/mcp/library/toggle", `{"name":"lapwing","agent_id":"pi","enabled":false}`); rr.Code != 200 {
		t.Fatalf("builtin off: %s", rr.Body.String())
	}

	// Library server + pre-existing differing agent entry => 409 on toggle, sync reports conflict.
	if rr := do(http.MethodPost, "/api/mcp/library", `{"name":"fs","command":"npx","args":["a"]}`); rr.Code != 200 {
		t.Fatalf("create: %s", rr.Body.String())
	}
	if err := agent.ApplyMCPServer("codex", agent.MCPServerSpec{Name: "fs", Transport: "stdio", Command: "other"}); err != nil {
		t.Fatal(err)
	}
	if rr := do(http.MethodPost, "/api/mcp/library/toggle", `{"name":"fs","agent_id":"codex","enabled":true}`); rr.Code != http.StatusConflict {
		t.Fatalf("expected 409, got %d %s", rr.Code, rr.Body.String())
	}
	stored, _ := srv.metrics.GetMCPServer("fs")
	stored.Agents = map[string]bool{"codex": true}
	if err := srv.metrics.UpsertMCPServer(stored); err != nil {
		t.Fatal(err)
	}
	sync := decodeBody(t, do(http.MethodPost, "/api/mcp/library/sync", `{}`))
	if sync["conflicts"].(float64) < 1 {
		t.Fatalf("sync should report conflict: %+v", sync)
	}
	if specs, _ := agent.ReadAgentMCPServers("codex"); specs[0].Command != "other" {
		t.Fatalf("sync must not overwrite: %+v", specs)
	}

	// Resolve: errors.
	for body, want := range map[string]int{
		`{"name":"fs","agent_id":"codex","prefer":"x"}`:          400,
		`{"name":"ghost","agent_id":"codex","prefer":"library"}`: 404,
		`{"name":"fs","agent_id":"cursor","prefer":"library"}`:   400,
		`{bad`: 400,
	} {
		if rr := do(http.MethodPost, "/api/mcp/library/resolve", body); rr.Code != want {
			t.Fatalf("resolve %s = %d want %d (%s)", body, rr.Code, want, rr.Body.String())
		}
	}
	if rr := do(http.MethodGet, "/api/mcp/library/resolve", ""); rr.Code != http.StatusMethodNotAllowed {
		t.Fatalf("GET resolve: %d", rr.Code)
	}
	// Prefer agent: library adopts agent version.
	if rr := do(http.MethodPost, "/api/mcp/library/resolve", `{"name":"fs","agent_id":"codex","prefer":"agent"}`); rr.Code != 200 {
		t.Fatalf("prefer agent: %s", rr.Body.String())
	}
	if s, _ := srv.metrics.GetMCPServer("fs"); s.Command != "other" {
		t.Fatalf("library should adopt agent entry: %+v", s)
	}
	// Prefer library: overwrite agent.
	_ = agent.ApplyMCPServer("codex", agent.MCPServerSpec{Name: "fs", Transport: "stdio", Command: "third"})
	if rr := do(http.MethodPost, "/api/mcp/library/resolve", `{"name":"fs","agent_id":"codex","prefer":"library"}`); rr.Code != 200 {
		t.Fatalf("prefer library: %s", rr.Body.String())
	}
	if specs, _ := agent.ReadAgentMCPServers("codex"); specs[0].Command != "other" {
		t.Fatalf("agent should be overwritten by library: %+v", specs)
	}
}

func TestMCPLibraryBuiltinConflictEditUncheckAndSecurity(t *testing.T) {
	srv, handler, do := newMCPLibraryTestServer(t)

	// 1. Built-in lapwing conflict (wrong URL or missing API key header) -> 409 on toggle, resolvable via /resolve.
	srv.cfg.APIKey = "secret-gw"
	if err := agent.ApplyMCPServer("codex", agent.MCPServerSpec{Name: "lapwing", Transport: "http", URL: "http://127.0.0.1:9999/mcp"}); err != nil {
		t.Fatal(err)
	}
	view := decodeBody(t, do(http.MethodGet, "/api/mcp/library", ""))
	bCell := view["builtin"].(map[string]interface{})["cells"].(map[string]interface{})["codex"].(map[string]interface{})
	if bCell["actual"] != true || bCell["in_sync"] != false {
		t.Fatalf("expected builtin mismatch, got %+v", bCell)
	}
	if rr := do(http.MethodPost, "/api/mcp/library/toggle", `{"name":"lapwing","agent_id":"codex","enabled":false}`); rr.Code != http.StatusConflict {
		t.Fatalf("toggle off mismatched builtin should 409, got %d", rr.Code)
	}
	if rr := do(http.MethodPost, "/api/mcp/library/resolve", `{"name":"lapwing","agent_id":"codex","prefer":"agent"}`); rr.Code != http.StatusBadRequest {
		t.Fatalf("builtin prefer=agent must 400, got %d", rr.Code)
	}
	if rr := do(http.MethodPost, "/api/mcp/library/resolve", `{"name":"lapwing","agent_id":"codex","prefer":"library"}`); rr.Code != 200 {
		t.Fatalf("builtin prefer=library failed: %d %s", rr.Code, rr.Body.String())
	}
	view = decodeBody(t, do(http.MethodGet, "/api/mcp/library", ""))
	bCell = view["builtin"].(map[string]interface{})["cells"].(map[string]interface{})["codex"].(map[string]interface{})
	if bCell["actual"] != true || bCell["in_sync"] != true {
		t.Fatalf("builtin should be in sync with API key header after resolve: %+v", bCell)
	}
	// Changing gateway API key makes builtin out-of-sync; force toggle off removes it cleanly.
	srv.cfg.APIKey = "rotated-key"
	view = decodeBody(t, do(http.MethodGet, "/api/mcp/library", ""))
	bCell = view["builtin"].(map[string]interface{})["cells"].(map[string]interface{})["codex"].(map[string]interface{})
	if bCell["in_sync"] != false {
		t.Fatalf("rotated API key must trigger builtin drift: %+v", bCell)
	}
	if rr := do(http.MethodPost, "/api/mcp/library/toggle", `{"name":"lapwing","agent_id":"codex","enabled":false,"force":true}`); rr.Code != 200 {
		t.Fatalf("force toggle off builtin failed: %d %s", rr.Code, rr.Body.String())
	}
	srv.cfg.APIKey = ""

	// 2. Edit drawer unchecking an agent removes it from the agent config; conflicting entries are NOT overwritten.
	if rr := do(http.MethodPost, "/api/mcp/library", `{"name":"svc","transport":"http","url":"https://a.example/mcp","headers":{"Authorization":"Bearer 1"},"agents":{"codex":true,"claude":true}}`); rr.Code != 200 {
		t.Fatalf("create svc: %s", rr.Body.String())
	}
	// Mutate claude externally to create a conflict (including a sensitive ?token=... query param).
	if err := agent.ApplyMCPServer("claude", agent.MCPServerSpec{Name: "svc", Transport: "http", URL: "https://a.example/mcp?token=wc_secret_1234567890", Headers: map[string]string{"Authorization": "Bearer customsecret99"}}); err != nil {
		t.Fatal(err)
	}
	// GET /api/mcp/library exposes masked actual_spec and config_mtime without leaking plaintext header or query token.
	rawView := do(http.MethodGet, "/api/mcp/library", "").Body.String()
	if strings.Contains(rawView, "customsecret99") || strings.Contains(rawView, "wc_secret_1234567890") {
		t.Fatalf("actual_spec leaked plaintext secret: %s", rawView)
	}
	if !strings.Contains(rawView, `"actual_spec"`) || !strings.Contains(rawView, `"config_mtime"`) {
		t.Fatalf("conflicted cell should include actual_spec and config_mtime: %s", rawView)
	}
	// Adopt agent version (with query token), then edit with masked URL echoed back: real token must be preserved.
	if rr := do(http.MethodPost, "/api/mcp/library/resolve", `{"name":"svc","agent_id":"claude","prefer":"agent"}`); rr.Code != 200 {
		t.Fatalf("adopt agent url token: %s", rr.Body.String())
	}
	viewAfterAdopt := decodeBody(t, do(http.MethodGet, "/api/mcp/library", ""))
	svcMaskedURL := viewAfterAdopt["servers"].([]interface{})[0].(map[string]interface{})["server"].(map[string]interface{})["url"].(string)
	if strings.Contains(svcMaskedURL, "wc_secret_1234567890") || !strings.Contains(svcMaskedURL, "••••") {
		t.Fatalf("server URL token should be masked: %q", svcMaskedURL)
	}
	if rr := do(http.MethodPost, "/api/mcp/library", `{"name":"svc","transport":"http","url":"`+svcMaskedURL+`","description":"edited"}`); rr.Code != 200 {
		t.Fatalf("edit with masked URL: %s", rr.Body.String())
	}
	if saved, _ := srv.metrics.GetMCPServer("svc"); !strings.Contains(saved.URL, "wc_secret_1234567890") {
		t.Fatalf("masked URL edit lost original query token: %+v", saved)
	}
	// Sync codex with library so codex is in sync, and give claude a differing entry to verify toggle-off conflict + edit uncheck protection.
	if rr := do(http.MethodPost, "/api/mcp/library/resolve", `{"name":"svc","agent_id":"codex","prefer":"library"}`); rr.Code != 200 {
		t.Fatalf("resync codex: %s", rr.Body.String())
	}
	if err := agent.ApplyMCPServer("claude", agent.MCPServerSpec{Name: "svc", Transport: "http", URL: "https://a.example/mcp", Headers: map[string]string{"Authorization": "Bearer customsecret99"}}); err != nil {
		t.Fatal(err)
	}
	// Toggle off claude without force must 409 (not silently delete custom auth token!).
	if rr := do(http.MethodPost, "/api/mcp/library/toggle", `{"name":"svc","agent_id":"claude","enabled":false}`); rr.Code != http.StatusConflict {
		t.Fatalf("toggle off conflicted entry must 409, got %d", rr.Code)
	}
	// Edit svc: uncheck codex (was in sync -> removed), keep claude checked (conflicted -> NOT overwritten).
	editRR := do(http.MethodPost, "/api/mcp/library", `{"name":"svc","transport":"http","url":"https://b.example/mcp","headers":{"Authorization":"Bearer 2"},"agents":{"codex":false,"claude":true}}`)
	if editRR.Code != 200 {
		t.Fatalf("edit svc: %s", editRR.Body.String())
	}
	if specs, _ := agent.ReadAgentMCPServers("codex"); len(specs) != 0 {
		t.Fatalf("unchecking codex in edit must remove codex entry: %+v", specs)
	}
	if specs, _ := agent.ReadAgentMCPServers("claude"); len(specs) != 1 || specs[0].Headers["Authorization"] != "Bearer customsecret99" {
		t.Fatalf("edit must not silently overwrite conflicted claude entry: %+v", specs)
	}

	// 3. /mcp security: block cross-port localhost Origin and DNS-rebound Host header.
	for name, buildReq := range map[string]func() *http.Request{
		"cross-port-origin": func() *http.Request {
			req := httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"ping"}`))
			req.RemoteAddr = "127.0.0.1:54321"
			req.Host = "127.0.0.1:8399"
			req.Header.Set("Origin", "http://localhost:3000")
			return req
		},
		"dns-rebinding-host": func() *http.Request {
			req := httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"ping"}`))
			req.RemoteAddr = "127.0.0.1:54321"
			req.Host = "evil.example:8399"
			return req
		},
	} {
		rr := httptest.NewRecorder()
		handler.ServeHTTP(rr, buildReq())
		if rr.Code != http.StatusForbidden {
			t.Fatalf("%s expected 403, got %d %s", name, rr.Code, rr.Body.String())
		}
	}

	// 4. list_models includes enabled virtual routes with is_route=true.
	srv.cfg.Providers = []config.ProviderConfig{{
		Name: "oai", Type: "openai_compatible", BaseURL: "https://api.openai.com/v1", APIKey: "sk-test",
		Models: []string{"gpt-image-1"},
	}}
	srv.cfg.ActiveProviders = []string{"oai"}
	srv.cfg.Routes = []config.RouteConfig{{
		ID:      "img-fast",
		Enabled: config.BoolPtr(true),
		Targets: []config.RouteTarget{{Provider: "oai", Model: "gpt-image-1"}},
	}}
	lm := do(http.MethodPost, "/mcp", `{"jsonrpc":"2.0","id":9,"method":"tools/call","params":{"name":"list_models","arguments":{"modality":"image"}}}`)
	if lm.Code != 200 || !strings.Contains(lm.Body.String(), `"img-fast"`) || !strings.Contains(lm.Body.String(), `"is_route":true`) {
		t.Fatalf("list_models should include virtual route: %d %s", lm.Code, lm.Body.String())
	}
}
