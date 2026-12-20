package server

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/open-free-llm-api/lapwing/internal/adapter"
	"github.com/open-free-llm-api/lapwing/internal/agent"
	"github.com/open-free-llm-api/lapwing/internal/config"
	"github.com/open-free-llm-api/lapwing/internal/metrics"
	"github.com/open-free-llm-api/lapwing/internal/model"
	"github.com/open-free-llm-api/lapwing/internal/router"
)

func newMCPLibraryTestServer(t *testing.T) (*Server, http.Handler, func(method, path, body string) *httptest.ResponseRecorder) {
	t.Helper()
	home := t.TempDir()
	dataDir := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("GATEWAY_DATA_DIR", dataDir)
	t.Setenv("CODEX_HOME", filepath.Join(home, ".codex"))
	t.Setenv("CLAUDE_CONFIG_DIR", filepath.Join(home, ".claude"))
	t.Setenv("OPENCODE_CONFIG_DIR", filepath.Join(home, ".config", "opencode"))
	t.Setenv("PI_CODING_AGENT_DIR", filepath.Join(home, ".pi", "agent"))
	t.Setenv("HERMES_HOME", filepath.Join(home, ".hermes"))
	t.Setenv("OPENCLAW_CONFIG_PATH", filepath.Join(home, ".openclaw", "openclaw.json"))

	dbPath := filepath.Join(dataDir, "gateway.db")
	mm, err := metrics.InitMetrics(dbPath)
	if err != nil {
		t.Fatalf("InitMetrics: %v", err)
	}
	t.Cleanup(func() { mm.Close() })
	cfg := &config.Config{Host: "127.0.0.1", Port: "8399", DBPath: dbPath}
	rt := router.NewRouter(cfg, http.DefaultClient, mm, adapter.NewRegistry())
	srv := NewServer(cfg, rt, mm, http.DefaultClient, adapter.NewRegistry(), filepath.Join(dataDir, "config.toml"))
	handler := srv.Routes()
	do := func(method, path, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.RemoteAddr = "127.0.0.1:54321"
		req.Host = "127.0.0.1:8399"
		req.Header.Set("Content-Type", "application/json")
		rr := httptest.NewRecorder()
		handler.ServeHTTP(rr, req)
		return rr
	}
	return srv, handler, do
}

func decodeBody(t *testing.T, rr *httptest.ResponseRecorder) map[string]interface{} {
	t.Helper()
	var out map[string]interface{}
	if err := json.Unmarshal(rr.Body.Bytes(), &out); err != nil {
		t.Fatalf("decode %q: %v", rr.Body.String(), err)
	}
	return out
}

func TestMCPLibraryMatrixFlow(t *testing.T) {
	srv, _, do := newMCPLibraryTestServer(t)

	// Empty library.
	view := decodeBody(t, do(http.MethodGet, "/api/mcp/library", ""))
	if len(view["agents"].([]interface{})) != 7 || len(view["servers"].([]interface{})) != 0 {
		t.Fatalf("unexpected empty view: %+v", view)
	}
	if !strings.HasSuffix(view["hub_endpoint"].(string), "/mcp/hub") {
		t.Fatalf("hub endpoint: %v", view["hub_endpoint"])
	}

	// Create stdio server enabled on codex.
	create := `{"name":"fs","command":"npx","args":["-y","pkg"],"env":{"TOKEN":"supersecret123"},"agents":{"codex":true,"cursor":true}}`
	rr := do(http.MethodPost, "/api/mcp/library", create)
	if rr.Code != 200 {
		t.Fatalf("create failed: %d %s", rr.Code, rr.Body.String())
	}
	res := decodeBody(t, rr)["results"].([]interface{})
	if len(res) != 1 || res[0].(map[string]interface{})["ok"] != true {
		t.Fatalf("expected 1 successful codex apply: %+v", res)
	}
	stored, _ := srv.metrics.GetMCPServer("fs")
	if stored.Agents["cursor"] {
		t.Fatalf("unsupported agent should be dropped: %+v", stored.Agents)
	}

	body := do(http.MethodGet, "/api/mcp/library", "").Body.String()
	if strings.Contains(body, "supersecret123") {
		t.Fatalf("library API leaked secret env value: %s", body)
	}
	view = decodeBody(t, do(http.MethodGet, "/api/mcp/library", ""))
	row := view["servers"].([]interface{})[0].(map[string]interface{})
	codex := row["cells"].(map[string]interface{})["codex"].(map[string]interface{})
	if codex["desired"] != true || codex["actual"] != true || codex["in_sync"] != true {
		t.Fatalf("codex cell: %+v", codex)
	}
	claude := row["cells"].(map[string]interface{})["claude"].(map[string]interface{})
	if claude["desired"] != false || claude["actual"] != false || claude["in_sync"] != true {
		t.Fatalf("claude cell: %+v", claude)
	}

	// Editing with masked secret echo keeps the stored secret; empty agents keeps existing.
	masked := row["server"].(map[string]interface{})["env"].(map[string]interface{})["TOKEN"].(string)
	edit := `{"name":"fs","command":"uvx","args":["pkg2"],"env":{"TOKEN":"` + masked + `"}}`
	if rr := do(http.MethodPost, "/api/mcp/library", edit); rr.Code != 200 {
		t.Fatalf("edit failed: %s", rr.Body.String())
	}
	stored, _ = srv.metrics.GetMCPServer("fs")
	if stored.Env["TOKEN"] != "supersecret123" || stored.Command != "uvx" || !stored.Agents["codex"] {
		t.Fatalf("edit did not preserve secret/agents: %+v", stored)
	}
	specs, _ := agent.ReadAgentMCPServers("codex")
	if len(specs) != 1 || specs[0].Command != "uvx" {
		t.Fatalf("edit not propagated to codex: %+v", specs)
	}

	// Toggle claude on/off; error paths.
	if rr := do(http.MethodPost, "/api/mcp/library/toggle", `{"name":"fs","agent_id":"claude","enabled":true}`); rr.Code != 200 {
		t.Fatalf("toggle on: %s", rr.Body.String())
	}
	if specs, _ := agent.ReadAgentMCPServers("claude"); len(specs) != 1 {
		t.Fatalf("claude should have fs: %+v", specs)
	}
	if rr := do(http.MethodPost, "/api/mcp/library/toggle", `{"name":"fs","agent_id":"claude","enabled":false}`); rr.Code != 200 {
		t.Fatalf("toggle off: %s", rr.Body.String())
	}
	if specs, _ := agent.ReadAgentMCPServers("claude"); len(specs) != 0 {
		t.Fatalf("claude should be empty: %+v", specs)
	}
	for body, want := range map[string]int{
		`{"name":"fs","agent_id":"cursor","enabled":true}`:   400,
		`{"name":"ghost","agent_id":"codex","enabled":true}`: 404,
		`{broken`: 400,
	} {
		if rr := do(http.MethodPost, "/api/mcp/library/toggle", body); rr.Code != want {
			t.Fatalf("toggle %s = %d, want %d", body, rr.Code, want)
		}
	}

	// Drift detection + sync repairs it.
	if err := agent.RemoveMCPServerByName("codex", "fs"); err != nil {
		t.Fatal(err)
	}
	view = decodeBody(t, do(http.MethodGet, "/api/mcp/library", ""))
	codex = view["servers"].([]interface{})[0].(map[string]interface{})["cells"].(map[string]interface{})["codex"].(map[string]interface{})
	if codex["desired"] != true || codex["actual"] != false || codex["in_sync"] != false {
		t.Fatalf("drift cell: %+v", codex)
	}
	sync := decodeBody(t, do(http.MethodPost, "/api/mcp/library/sync", `{}`))
	if sync["ok"] != true || sync["failed"] != float64(0) || len(sync["results"].([]interface{})) != 1 {
		t.Fatalf("sync result: %+v", sync)
	}
	if specs, _ := agent.ReadAgentMCPServers("codex"); len(specs) != 1 {
		t.Fatalf("sync did not restore codex entry: %+v", specs)
	}

	// Delete removes from agents too.
	if rr := do(http.MethodPost, "/api/mcp/library/delete", `{"name":"fs"}`); rr.Code != 200 {
		t.Fatalf("delete: %s", rr.Body.String())
	}
	if specs, _ := agent.ReadAgentMCPServers("codex"); len(specs) != 0 {
		t.Fatalf("delete did not clean codex: %+v", specs)
	}
	if rr := do(http.MethodPost, "/api/mcp/library/delete", `{"name":"fs"}`); rr.Code != 404 {
		t.Fatalf("second delete = %d", rr.Code)
	}

	// Method / validation errors.
	for _, tc := range []struct {
		method, path string
		want         int
	}{
		{http.MethodPut, "/api/mcp/library", 405},
		{http.MethodGet, "/api/mcp/library/delete", 405},
		{http.MethodGet, "/api/mcp/library/toggle", 405},
		{http.MethodGet, "/api/mcp/library/sync", 405},
		{http.MethodGet, "/api/mcp/library/import", 405},
		{http.MethodGet, "/api/mcp/library/add-hub", 405},
	} {
		if rr := do(tc.method, tc.path, ""); rr.Code != tc.want {
			t.Fatalf("%s %s = %d, want %d", tc.method, tc.path, rr.Code, tc.want)
		}
	}
	if rr := do(http.MethodPost, "/api/mcp/library", `{"name":"bad name","command":"x"}`); rr.Code != 400 {
		t.Fatalf("invalid name = %d", rr.Code)
	}
	if rr := do(http.MethodPost, "/api/mcp/library", `{broken`); rr.Code != 400 {
		t.Fatalf("broken JSON = %d", rr.Code)
	}
}

func TestMCPLibraryImportAndHub(t *testing.T) {
	srv, _, do := newMCPLibraryTestServer(t)

	// Existing, unmanaged servers in agent configs (plus lapwing which must be skipped).
	_ = agent.ApplyMCPServer("opencode", agent.MCPServerSpec{Name: "oc-tool", Transport: "stdio", Command: "node", Args: []string{"x.js"}})
	_ = agent.ApplyMCPServer("codex", agent.MCPServerSpec{Name: "oc-tool", Transport: "stdio", Command: "node", Args: []string{"x.js"}})
	_ = agent.ApplyMCPServer("codex", agent.MCPServerSpec{Name: "cx-web", Transport: "http", URL: "https://cx.example/mcp"})
	_ = agent.ApplyMCPServer("claude", agent.MCPServerSpec{Name: "lapwing", Transport: "http", URL: "http://127.0.0.1:8399/mcp"})

	view := decodeBody(t, do(http.MethodGet, "/api/mcp/library", ""))
	if n := len(view["unmanaged"].([]interface{})); n != 3 {
		t.Fatalf("expected 3 unmanaged entries (lapwing excluded), got %d: %+v", n, view["unmanaged"])
	}

	imp := decodeBody(t, do(http.MethodPost, "/api/mcp/library/import", `{}`))
	imported := imp["imported"].([]interface{})
	if len(imported) != 2 {
		t.Fatalf("imported: %+v", imp)
	}
	oc, _ := srv.metrics.GetMCPServer("oc-tool")
	if !oc.Agents["codex"] || !oc.Agents["opencode"] {
		t.Fatalf("oc-tool should be enabled on both agents: %+v", oc.Agents)
	}
	cx, _ := srv.metrics.GetMCPServer("cx-web")
	if cx.HubEnabled || cx.Transport != "http" {
		t.Fatalf("cx-web should default hub_enabled=false on import: %+v", cx)
	}
	again := decodeBody(t, do(http.MethodPost, "/api/mcp/library/import", `{"agent_id":"codex"}`))
	if len(again["imported"].([]interface{})) != 0 || len(again["skipped"].([]interface{})) == 0 {
		t.Fatalf("second import should skip: %+v", again)
	}

	// Paste import (JSON + TOML) and errors.
	paste := decodeBody(t, do(http.MethodPost, "/api/mcp/library/import", `{"text":"{\"mcpServers\":{\"pasted\":{\"command\":\"uvx\",\"args\":[\"t\"]}}}"}`))
	if len(paste["imported"].([]interface{})) != 1 {
		t.Fatalf("paste import: %+v", paste)
	}
	tomlText := "[mcp_servers.tomlsrv]\\nurl = \\\"https://t.example/mcp\\\"\\n"
	if rr := do(http.MethodPost, "/api/mcp/library/import", `{"text":"`+tomlText+`"}`); rr.Code != 200 {
		t.Fatalf("toml paste: %s", rr.Body.String())
	}
	if rr := do(http.MethodPost, "/api/mcp/library/import", `{"text":"garbage"}`); rr.Code != 400 {
		t.Fatalf("garbage paste = %d", rr.Code)
	}
	if rr := do(http.MethodPost, "/api/mcp/library/import", `{"agent_id":"cursor"}`); rr.Code != 400 {
		t.Fatalf("unsupported agent import = %d", rr.Code)
	}
	if rr := do(http.MethodPost, "/api/mcp/library/import", `{broken`); rr.Code != 400 {
		t.Fatalf("broken import JSON = %d", rr.Code)
	}

	// Add-hub is idempotent and never hub-enables itself (no recursion).
	h1 := decodeBody(t, do(http.MethodPost, "/api/mcp/library/add-hub", `{}`))
	h2 := decodeBody(t, do(http.MethodPost, "/api/mcp/library/add-hub", `{}`))
	if h1["name"] != "lapwing-hub" || h2["existed"] != true {
		t.Fatalf("add-hub: %+v %+v", h1, h2)
	}
	hub, _ := srv.metrics.GetMCPServer("lapwing-hub")
	if hub.HubEnabled || !strings.HasSuffix(hub.URL, "/mcp/hub") {
		t.Fatalf("hub entry: %+v", hub)
	}
	srv.cfg.APIKey = "gw-key"
	_ = srv.metrics.DB().QueryRow(`DELETE FROM mcp_servers WHERE name='lapwing-hub'`)
	do(http.MethodPost, "/api/mcp/library/add-hub", `{}`)
	hub, _ = srv.metrics.GetMCPServer("lapwing-hub")
	if hub.Headers["Authorization"] != "Bearer gw-key" {
		t.Fatalf("hub should carry gateway API key header: %+v", hub.Headers)
	}
	srv.cfg.APIKey = ""

	// Hub: register a real upstream and call through /mcp/hub.
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
		}
		b, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(b, &req)
		w.Header().Set("Content-Type", "application/json")
		switch req.Method {
		case "tools/list":
			_ = json.NewEncoder(w).Encode(map[string]interface{}{"jsonrpc": "2.0", "id": req.ID, "result": map[string]interface{}{
				"tools": []map[string]interface{}{{"name": "ping_tool", "description": "pings things"}},
			}})
		case "notifications/initialized":
			w.WriteHeader(http.StatusAccepted)
		default:
			_ = json.NewEncoder(w).Encode(map[string]interface{}{"jsonrpc": "2.0", "id": req.ID, "result": map[string]interface{}{"protocolVersion": "2025-06-18"}})
		}
	}))
	defer upstream.Close()
	srv.metrics.UpsertMCPServer(&model.MCPServer{Name: "up1", Transport: "http", URL: upstream.URL, HubEnabled: true})
	srv.metrics.UpsertMCPServer(&model.MCPServer{Name: "up-off", Transport: "http", URL: upstream.URL, HubEnabled: false})
	srv.metrics.UpsertMCPServer(&model.MCPServer{Name: "stdio1", Command: "x", HubEnabled: true})

	findReq := `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"find_tools","arguments":{"query":"ping"}}}`
	rr := do(http.MethodPost, "/mcp/hub", findReq)
	if rr.Code != 200 || !strings.Contains(rr.Body.String(), "ping_tool") || strings.Contains(rr.Body.String(), "up-off") {
		t.Fatalf("hub find_tools: %d %s", rr.Code, rr.Body.String())
	}
	listReq := `{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"list_mcp_servers"}}`
	body := do(http.MethodPost, "/mcp/hub", listReq).Body.String()
	if !strings.Contains(body, "up1") || strings.Contains(body, "stdio1") || strings.Contains(body, "lapwing-hub") {
		t.Fatalf("hub list should include only http hub-enabled servers: %s", body)
	}

	// Non-local access without a gateway API key is refused by the hub itself.
	remote := httptest.NewRequest(http.MethodPost, "/mcp/hub", strings.NewReader(listReq))
	remote.RemoteAddr = "192.0.2.1:1234"
	remote.Host = "gateway.lan:8399"
	rrRemote := httptest.NewRecorder()
	srv.Routes().ServeHTTP(rrRemote, remote)
	if rrRemote.Code != http.StatusForbidden {
		t.Fatalf("remote hub without API key = %d %s", rrRemote.Code, rrRemote.Body.String())
	}
	_ = os.Stdout
}

func TestMCPLibraryImportDryRunAndTargetAgents(t *testing.T) {
	srv, _, do := newMCPLibraryTestServer(t)

	// 1. Dry-run parses CLI text & masks URL token without persisting anything.
	dry := decodeBody(t, do(http.MethodPost, "/api/mcp/library/import", `{
		"dry_run": true,
		"text": "claude mcp add --transport http sample-http https://example.com/mcp?token=supersecret123456"
	}`))
	preview, _ := dry["preview"].([]interface{})
	if len(preview) != 1 {
		t.Fatalf("expected 1 preview item, got %+v", dry)
	}
	first := preview[0].(map[string]interface{})
	if first["name"] != "sample-http" || first["transport"] != "http" {
		t.Fatalf("unexpected preview entry: %+v", first)
	}
	if strings.Contains(fmt.Sprint(first["url"]), "supersecret123456") {
		t.Fatalf("dry-run preview leaked secret token: %v", first["url"])
	}
	if cur, _ := srv.metrics.GetMCPServer("sample-http"); cur != nil {
		t.Fatalf("dry-run must not write to SQLite")
	}

	// 2. Real import with target agents writes to SQLite and enables for requested agent.
	imp := decodeBody(t, do(http.MethodPost, "/api/mcp/library/import", `{
		"text": "claude mcp add --transport http sample-http https://example.com/mcp",
		"agents": ["codex"]
	}`))
	imported, _ := imp["imported"].([]interface{})
	if len(imported) != 1 || imported[0] != "sample-http" {
		t.Fatalf("unexpected import result: %+v", imp)
	}
	stored, err := srv.metrics.GetMCPServer("sample-http")
	if err != nil || stored == nil || !stored.Agents["codex"] {
		t.Fatalf("expected sample-http enabled for codex, got %+v (err=%v)", stored, err)
	}
}
