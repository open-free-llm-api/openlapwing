package main

import (
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
)

func TestRunMCPBridgeForwardsAndSkips202(t *testing.T) {
	var seenAuth, seenClient, seenUA []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seenAuth = append(seenAuth, r.Header.Get("Authorization"))
		seenClient = append(seenClient, r.Header.Get("X-Lapwing-Client"))
		seenUA = append(seenUA, r.Header.Get("User-Agent"))
		body, _ := io.ReadAll(r.Body)
		if strings.Contains(string(body), "notifications/initialized") {
			w.WriteHeader(http.StatusAccepted)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(body)
	}))
	defer srv.Close()

	origStdin := os.Stdin
	origStdout := os.Stdout
	defer func() {
		os.Stdin = origStdin
		os.Stdout = origStdout
	}()

	inR, inW, _ := os.Pipe()
	outR, outW, _ := os.Pipe()
	os.Stdin = inR
	os.Stdout = outW

	input := strings.Join([]string{
		`{"jsonrpc":"2.0","id":1,"method":"initialize"}`,
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/list"}`,
	}, "\n") + "\n"
	go func() {
		_, _ = inW.WriteString(input)
		_ = inW.Close()
	}()

	err := runMCPBridge([]string{"--url", srv.URL + "/mcp", "--api-key", "bridge-key"})
	_ = outW.Close()
	var outBuf bytes.Buffer
	_, _ = io.Copy(&outBuf, outR)
	_ = outR.Close()
	_ = inR.Close()

	if err != nil {
		t.Fatalf("runMCPBridge failed: %v", err)
	}
	lines := strings.Split(strings.TrimSpace(outBuf.String()), "\n")
	if len(lines) != 2 {
		t.Fatalf("expected 2 stdout lines (skipping 202 notification), got %d: %q", len(lines), outBuf.String())
	}
	for i := range seenAuth {
		if seenAuth[i] != "Bearer bridge-key" || seenClient[i] != "mcp" || !strings.HasPrefix(seenUA[i], "lapwing-mcp-bridge") {
			t.Fatalf("unexpected headers[%d]: auth=%q client=%q ua=%q", i, seenAuth[i], seenClient[i], seenUA[i])
		}
	}
}

func TestRunMCPBridgeErrorFramingAndCompaction(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		if strings.Contains(string(body), `"id":1`) {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"error":"Unauthorized"}`))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		// Pretty multi-line JSON must be compacted to single-line NDJSON on stdout.
		_, _ = w.Write([]byte("{\n  \"jsonrpc\": \"2.0\",\n  \"id\": 2,\n  \"result\": {}\n}\n"))
	}))
	defer srv.Close()

	runWithInput := func(url, input string) string {
		origIn, origOut := os.Stdin, os.Stdout
		defer func() { os.Stdin, os.Stdout = origIn, origOut }()
		inR, inW, _ := os.Pipe()
		outR, outW, _ := os.Pipe()
		os.Stdin, os.Stdout = inR, outW
		go func() {
			_, _ = inW.WriteString(input)
			_ = inW.Close()
		}()
		if err := runMCPBridge([]string{"--url", url}); err != nil {
			t.Fatalf("runMCPBridge: %v", err)
		}
		_ = outW.Close()
		var buf bytes.Buffer
		_, _ = io.Copy(&buf, outR)
		_ = outR.Close()
		_ = inR.Close()
		return buf.String()
	}

	out := runWithInput(srv.URL+"/mcp",
		`{"jsonrpc":"2.0","id":1,"method":"ping"}`+"\n"+
			`{"jsonrpc":"2.0","id":2,"method":"ping"}`+"\n",
	)
	lines := strings.Split(strings.TrimSpace(out), "\n")
	if len(lines) != 2 {
		t.Fatalf("expected 2 compacted JSON-RPC lines, got %d: %q", len(lines), out)
	}
	if !strings.Contains(lines[0], `"jsonrpc":"2.0"`) || !strings.Contains(lines[0], `"id":1`) || !strings.Contains(lines[0], "401") {
		t.Fatalf("401 must be wrapped as JSON-RPC error: %q", lines[0])
	}
	if !strings.Contains(lines[1], `"id":2`) || !strings.Contains(lines[1], `"result":{}`) {
		t.Fatalf("multi-line JSON must be compacted: %q", lines[1])
	}

	// Unreachable endpoint emits JSON-RPC error frame for requests with id (and nothing for notifications).
	unreachOut := runWithInput("http://127.0.0.1:1/mcp",
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`+"\n"+
			`{"jsonrpc":"2.0","id":"req-9","method":"ping"}`+"\n",
	)
	uLines := strings.Split(strings.TrimSpace(unreachOut), "\n")
	if len(uLines) != 1 || !strings.Contains(uLines[0], `"id":"req-9"`) || !strings.Contains(uLines[0], `"error"`) {
		t.Fatalf("unreachable endpoint must emit single JSON-RPC error: %q", unreachOut)
	}

	// Empty-body HTTP 502 must still emit a JSON-RPC error frame instead of hanging the stdio client.
	emptyErrSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadGateway)
	}))
	defer emptyErrSrv.Close()
	emptyErrOut := runWithInput(emptyErrSrv.URL+"/mcp",
		`{"jsonrpc":"2.0","id":77,"method":"ping"}`+"\n",
	)
	if !strings.Contains(emptyErrOut, `"id":77`) || !strings.Contains(emptyErrOut, "502") {
		t.Fatalf("empty-body 502 must emit JSON-RPC error frame: %q", emptyErrOut)
	}

	// SSE response framing + Mcp-Session-Id propagation + 202 on request with id returning error.
	var gotSessionHeader string
	sseSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		if strings.Contains(string(body), `"id":10`) {
			w.Header().Set("Content-Type", "text/event-stream")
			w.Header().Set("Mcp-Session-Id", "sess-abc-123")
			_, _ = w.Write([]byte("event: message\ndata: {\"jsonrpc\":\"2.0\",\"id\":10,\"result\":{\"ok\":true}}\n\n"))
			return
		}
		gotSessionHeader = r.Header.Get("Mcp-Session-Id")
		// Unexpected 202 for a request that has an id must emit an error frame instead of hanging.
		w.WriteHeader(http.StatusAccepted)
	}))
	defer sseSrv.Close()

	sseOut := runWithInput(sseSrv.URL+"/mcp",
		`{"jsonrpc":"2.0","id":10,"method":"initialize"}`+"\n"+
			`{"jsonrpc":"2.0","id":11,"method":"ping"}`+"\n",
	)
	sLines := strings.Split(strings.TrimSpace(sseOut), "\n")
	if len(sLines) != 2 {
		t.Fatalf("expected 2 lines from SSE + 202 error, got %d: %q", len(sLines), sseOut)
	}
	if !strings.Contains(sLines[0], `"id":10`) || !strings.Contains(sLines[0], `"ok":true`) {
		t.Fatalf("SSE frame not extracted: %q", sLines[0])
	}
	if gotSessionHeader != "sess-abc-123" {
		t.Fatalf("Mcp-Session-Id not forwarded: got %q", gotSessionHeader)
	}
	if !strings.Contains(sLines[1], `"id":11`) || !strings.Contains(sLines[1], `"error"`) {
		t.Fatalf("202 with id must emit JSON-RPC error frame: %q", sLines[1])
	}
}
