package mcphub

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// fakeUpstream is a minimal Streamable-HTTP MCP server. mode "sse" answers in text/event-stream.
func fakeUpstream(t *testing.T, mode string, calls *int32) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer up-secret" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		var req struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
			Params json.RawMessage `json:"params"`
		}
		body, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(body, &req)
		write := func(result interface{}, rpcErr map[string]interface{}) {
			resp := map[string]interface{}{"jsonrpc": "2.0", "id": req.ID}
			if rpcErr != nil {
				resp["error"] = rpcErr
			} else {
				resp["result"] = result
			}
			b, _ := json.Marshal(resp)
			if mode == "sse" {
				w.Header().Set("Content-Type", "text/event-stream")
				_, _ = w.Write([]byte("event: message\ndata: " + string(b) + "\n\n"))
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write(b)
		}
		switch req.Method {
		case "initialize":
			w.Header().Set("Mcp-Session-Id", "sess-1")
			write(map[string]interface{}{"protocolVersion": ProtocolVersion}, nil)
		case "notifications/initialized":
			w.WriteHeader(http.StatusAccepted)
		case "tools/list":
			if calls != nil {
				atomic.AddInt32(calls, 1)
			}
			write(map[string]interface{}{"tools": []map[string]interface{}{
				{"name": "search_docs", "description": "Search the product documentation", "inputSchema": map[string]interface{}{"type": "object"}},
				{"name": "create_issue", "description": "Create a tracker issue"},
			}}, nil)
		case "tools/call":
			var p struct {
				Name string `json:"name"`
			}
			_ = json.Unmarshal(req.Params, &p)
			if p.Name == "boom" {
				write(nil, map[string]interface{}{"code": -32000, "message": "kaboom"})
				return
			}
			write(map[string]interface{}{"content": []map[string]interface{}{{"type": "text", "text": "called " + p.Name}}}, nil)
		default:
			write(nil, map[string]interface{}{"code": -32601, "message": "nope"})
		}
	}))
}

func TestHubFindAndCallToolsJSONAndSSE(t *testing.T) {
	for _, mode := range []string{"json", "sse"} {
		var listCalls int32
		up := fakeUpstream(t, mode, &listCalls)
		defer up.Close()
		hub := New(func() []Upstream {
			return []Upstream{
				{Name: "docs", URL: up.URL, Headers: map[string]string{"Authorization": "Bearer up-secret"}},
				{Name: "dead", URL: "http://127.0.0.1:1/mcp"},
			}
		}, up.Client(), "test")

		matches, errs := hub.FindTools(context.Background(), "documentation search", "")
		if len(matches) == 0 || matches[0].Name != "search_docs" || matches[0].Server != "docs" {
			t.Fatalf("[%s] FindTools matches: %+v", mode, matches)
		}
		if len(errs) != 1 || !strings.Contains(errs[0], "dead") {
			t.Fatalf("[%s] expected 1 error for dead upstream, got %v", mode, errs)
		}
		// Cached second search must not re-list the healthy upstream.
		before := atomic.LoadInt32(&listCalls)
		_, _ = hub.FindTools(context.Background(), "issue", "docs")
		if atomic.LoadInt32(&listCalls) != before {
			t.Fatalf("[%s] expected tools/list cache hit", mode)
		}
		all, _ := hub.FindTools(context.Background(), "", "docs")
		if len(all) != 2 {
			t.Fatalf("[%s] empty query should list all tools, got %d", mode, len(all))
		}

		raw, err := hub.CallTool(context.Background(), "DOCS", "search_docs", map[string]interface{}{"q": "x"})
		if err != nil || !strings.Contains(string(raw), "called search_docs") {
			t.Fatalf("[%s] CallTool: %s %v", mode, raw, err)
		}
		if _, err := hub.CallTool(context.Background(), "docs", "boom", nil); err == nil || !strings.Contains(err.Error(), "kaboom") {
			t.Fatalf("[%s] expected upstream rpc error, got %v", mode, err)
		}
		if _, err := hub.CallTool(context.Background(), "ghost", "t", nil); err == nil {
			t.Fatalf("[%s] expected unknown server error", mode)
		}
		if _, err := hub.CallTool(context.Background(), "docs", " ", nil); err == nil {
			t.Fatalf("[%s] expected empty tool name error", mode)
		}
	}
}

func TestHubCacheExpiryAndUpstreamAuthFailure(t *testing.T) {
	var listCalls int32
	up := fakeUpstream(t, "json", &listCalls)
	defer up.Close()
	now := time.Now()
	hub := New(func() []Upstream {
		return []Upstream{{Name: "docs", URL: up.URL, Headers: map[string]string{"Authorization": "Bearer up-secret"}}}
	}, nil, "test")
	hub.now = func() time.Time { return now }
	_, _ = hub.FindTools(context.Background(), "x", "")
	_, _ = hub.FindTools(context.Background(), "x", "")
	if atomic.LoadInt32(&listCalls) != 1 {
		t.Fatalf("expected single list call before expiry, got %d", listCalls)
	}
	now = now.Add(toolCacheTTL + time.Second)
	_, _ = hub.FindTools(context.Background(), "x", "")
	if atomic.LoadInt32(&listCalls) != 2 {
		t.Fatalf("expected relist after expiry, got %d", listCalls)
	}

	noAuth := New(func() []Upstream { return []Upstream{{Name: "docs", URL: up.URL}} }, nil, "test")
	if _, errs := noAuth.FindTools(context.Background(), "x", ""); len(errs) != 1 || !strings.Contains(errs[0], "401") {
		t.Fatalf("expected 401 error, got %v", errs)
	}
}

func rpcPost(t *testing.T, h http.Handler, body string) map[string]interface{} {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/mcp/hub", strings.NewReader(body))
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, req)
	var out map[string]interface{}
	if rr.Body.Len() > 0 {
		_ = json.Unmarshal(rr.Body.Bytes(), &out)
	}
	if out == nil {
		out = map[string]interface{}{}
	}
	out["_status"] = float64(rr.Code)
	return out
}

func TestHubServeHTTPProtocol(t *testing.T) {
	up := fakeUpstream(t, "json", nil)
	defer up.Close()
	hub := New(func() []Upstream {
		return []Upstream{{Name: "docs", URL: up.URL, Headers: map[string]string{"Authorization": "Bearer up-secret"}}}
	}, nil, "v1")

	if r := rpcPost(t, hub, `{"jsonrpc":"2.0","id":1,"method":"initialize"}`); r["result"].(map[string]interface{})["serverInfo"].(map[string]interface{})["name"] != ServerName {
		t.Fatalf("initialize: %+v", r)
	}
	if r := rpcPost(t, hub, `{"jsonrpc":"2.0","id":2,"method":"ping"}`); r["result"] == nil {
		t.Fatalf("ping: %+v", r)
	}
	r := rpcPost(t, hub, `{"jsonrpc":"2.0","id":3,"method":"tools/list"}`)
	if tools := r["result"].(map[string]interface{})["tools"].([]interface{}); len(tools) != 3 {
		t.Fatalf("expected 3 meta-tools, got %d", len(tools))
	}
	// Notification (no id) acknowledged with 202.
	if r := rpcPost(t, hub, `{"jsonrpc":"2.0","method":"notifications/initialized"}`); r["_status"] != float64(202) {
		t.Fatalf("notification status: %+v", r)
	}

	text := func(r map[string]interface{}) string {
		res := r["result"].(map[string]interface{})
		return res["content"].([]interface{})[0].(map[string]interface{})["text"].(string)
	}
	if s := text(rpcPost(t, hub, `{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"list_mcp_servers"}}`)); !strings.Contains(s, "docs") {
		t.Fatalf("list_mcp_servers: %s", s)
	}
	if s := text(rpcPost(t, hub, `{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"find_tools","arguments":{"query":"issue"}}}`)); !strings.Contains(s, "create_issue") {
		t.Fatalf("find_tools: %s", s)
	}
	pass := rpcPost(t, hub, `{"jsonrpc":"2.0","id":6,"method":"tools/call","params":{"name":"call_tool","arguments":{"server":"docs","tool":"search_docs","arguments":{}}}}`)
	if s := text(pass); !strings.Contains(s, "called search_docs") {
		t.Fatalf("call_tool passthrough: %s", s)
	}
	bad := rpcPost(t, hub, `{"jsonrpc":"2.0","id":7,"method":"tools/call","params":{"name":"call_tool","arguments":{"server":"ghost","tool":"x"}}}`)
	if bad["result"].(map[string]interface{})["isError"] != true {
		t.Fatalf("call_tool unknown server should be isError: %+v", bad)
	}
	unk := rpcPost(t, hub, `{"jsonrpc":"2.0","id":8,"method":"tools/call","params":{"name":"nope"}}`)
	if unk["result"].(map[string]interface{})["isError"] != true {
		t.Fatalf("unknown meta tool should be isError: %+v", unk)
	}
	for body, wantCode := range map[string]float64{
		`{"jsonrpc":"2.0","id":9,"method":"resources/list"}`:              -32601,
		`{"jsonrpc":"2.0","id":10,"method":"tools/call","params":"oops"}`: -32602,
		`{broken`: -32700,
	} {
		e := rpcPost(t, hub, body)
		if e["error"] == nil || e["error"].(map[string]interface{})["code"] != wantCode {
			t.Fatalf("body %s expected code %v, got %+v", body, wantCode, e)
		}
	}

	// GET info, DELETE no-op, unsupported method.
	for method, want := range map[string]int{http.MethodGet: 200, http.MethodDelete: 200, http.MethodPut: 405} {
		rr := httptest.NewRecorder()
		hub.ServeHTTP(rr, httptest.NewRequest(method, "/mcp/hub", nil))
		if rr.Code != want {
			t.Fatalf("%s = %d, want %d", method, rr.Code, want)
		}
	}
}

func TestParseRPCBodyEdgeCases(t *testing.T) {
	if _, err := parseRPCBody("text/event-stream", []byte("event: ping\n\n")); err == nil {
		t.Fatalf("expected SSE without data to fail")
	}
	r, err := parseRPCBody("text/event-stream", []byte("data: {\"jsonrpc\":\"2.0\",\"id\":2,\"result\":{\"ok\":true}}"))
	if err != nil || len(r.Result) == 0 {
		t.Fatalf("SSE without trailing blank line: %+v %v", r, err)
	}
	if _, err := parseRPCBody("application/json", []byte("{nope")); err == nil {
		t.Fatalf("expected invalid JSON error")
	}
}
