// Package mcphub implements the Lapwing MCP Hub: a single Streamable-HTTP MCP endpoint that lets any
// agent discover and call tools from the user's HTTP MCP servers on demand (find_tools / call_tool),
// instead of loading every upstream tool schema into the model context.
package mcphub

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"path"
	"sort"
	"strings"
	"sync"
	"time"
)

const (
	ServerName        = "openlapwing-hub"
	ProtocolVersion   = "2025-06-18"
	maxUpstreamBytes  = 8 << 20
	maxRPCBodyBytes   = 4 << 20
	toolCacheTTL      = 60 * time.Second
	maxFindResults    = 25
	perUpstreamRPCTTO = 15 * time.Second
)

// Upstream is one HTTP MCP server reachable through the hub.
type Upstream struct {
	Name    string
	URL     string
	Headers map[string]string
}

// ToolInfo is a tool advertised by an upstream server.
type ToolInfo struct {
	Server      string                 `json:"server"`
	Name        string                 `json:"name"`
	Description string                 `json:"description"`
	InputSchema map[string]interface{} `json:"inputSchema,omitempty"`
}

type cacheEntry struct {
	tools   []ToolInfo
	expires time.Time
}

// Hub aggregates upstream MCP servers.
type Hub struct {
	list    func() []Upstream
	client  *http.Client
	version string

	mu    sync.Mutex
	cache map[string]cacheEntry
	now   func() time.Time
}

func canonicalOrigin(u *url.URL) string {
	if u == nil {
		return ""
	}
	scheme := strings.ToLower(strings.TrimSpace(u.Scheme))
	host := strings.ToLower(strings.TrimSpace(u.Hostname()))
	port := u.Port()
	if (scheme == "https" && port == "443") || (scheme == "http" && port == "80") {
		port = ""
	}
	if port != "" {
		return scheme + "://" + net.JoinHostPort(host, port)
	}
	return scheme + "://" + host
}

var blockedHubPrefixes = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"),
	netip.MustParsePrefix("100.64.0.0/10"),
	netip.MustParsePrefix("169.254.0.0/16"),
	netip.MustParsePrefix("240.0.0.0/4"),
	netip.MustParsePrefix("64:ff9b::/96"),
	netip.MustParsePrefix("64:ff9b:1::/48"),
	netip.MustParsePrefix("fe80::/10"),
	netip.MustParsePrefix("fd00:ec2::254/128"),
}

func isHubLoopbackHost(host string) bool {
	h := strings.TrimRight(strings.Trim(strings.ToLower(strings.TrimSpace(host)), "[]"), ".")
	if h == "localhost" || strings.HasSuffix(h, ".localhost") {
		return true
	}
	if ip := net.ParseIP(h); ip != nil {
		return ip.IsLoopback()
	}
	return false
}

func isBlockedHubIP(ip net.IP, allowLoopback bool) bool {
	if ip == nil {
		return true
	}
	if addr, ok := netip.AddrFromSlice(ip); ok {
		addr = addr.Unmap()
		if addr.IsLoopback() {
			return !allowLoopback
		}
		if addr.IsLinkLocalUnicast() || addr.IsLinkLocalMulticast() || addr.IsUnspecified() || addr.IsMulticast() {
			return true
		}
		for _, pfx := range blockedHubPrefixes {
			if pfx.Contains(addr) {
				return true
			}
		}
		if addr.IsPrivate() {
			return true
		}
		return false
	}
	return true
}

func validateHubTargetURL(ctx context.Context, rawURL string) error {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" {
		return errors.New("invalid upstream MCP URL")
	}
	host := strings.TrimRight(strings.Trim(strings.ToLower(strings.TrimSpace(u.Hostname())), "[]"), ".")
	if host == "metadata.google.internal" || host == "metadata" || host == "instance-data" {
		return errors.New("blocked cloud metadata host")
	}
	cleanPath := path.Clean("/" + u.Path)
	if cleanPath == "/mcp/hub" || strings.HasPrefix(cleanPath, "/mcp/hub/") {
		return errors.New("blocked recursive /mcp/hub upstream URL")
	}
	allowLoopback := isHubLoopbackHost(host)
	if allowLoopback && (cleanPath == "/api" || strings.HasPrefix(cleanPath, "/api/")) {
		return errors.New("blocked loopback /api/ upstream MCP URL")
	}
	if ip := net.ParseIP(host); ip != nil {
		if isBlockedHubIP(ip, allowLoopback) {
			return fmt.Errorf("blocked upstream MCP IP %s", ip.String())
		}
		return nil
	}
	ips, err := net.DefaultResolver.LookupIPAddr(ctx, host)
	if err != nil {
		if allowLoopback {
			return nil
		}
		return nil // Let transport/proxy handle DNS errors when using custom proxy.
	}
	for _, addr := range ips {
		if allowLoopback {
			if !addr.IP.IsLoopback() {
				return fmt.Errorf("blocked non-loopback resolution %s for localhost upstream", addr.IP.String())
			}
		} else if isBlockedHubIP(addr.IP, false) {
			return fmt.Errorf("blocked DNS resolution to private/internal IP %s", addr.IP.String())
		}
	}
	return nil
}

// InvalidateCache clears cached upstream tool schemas (call after MCP library or backup changes).
func (h *Hub) InvalidateCache() {
	if h == nil {
		return
	}
	h.mu.Lock()
	h.cache = map[string]cacheEntry{}
	h.mu.Unlock()
}

func New(list func() []Upstream, client *http.Client, version string) *Hub {
	safeClient := &http.Client{Timeout: 60 * time.Second}
	if client != nil {
		cp := *client
		if cp.Timeout <= 0 || cp.Timeout > 60*time.Second {
			cp.Timeout = 60 * time.Second
		}
		safeClient = &cp
	}
	// Restrict redirects strictly to same-origin (normalized scheme + host + port) and block
	// internal/metadata pivots so a compromised upstream MCP server cannot steal headers or SSRF.
	safeClient.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if len(via) >= 5 {
			return errors.New("too many redirects")
		}
		if len(via) > 0 {
			if canonicalOrigin(req.URL) != canonicalOrigin(via[0].URL) {
				return errors.New("blocked cross-origin or scheme-changing redirect from upstream MCP server")
			}
		}
		return validateHubTargetURL(req.Context(), req.URL.String())
	}
	return &Hub{list: list, client: safeClient, version: version, cache: map[string]cacheEntry{}, now: time.Now}
}

func redactUpstreamErr(err error, up Upstream) error {
	if err == nil {
		return nil
	}
	msg := err.Error()
	if up.URL != "" {
		if u, perr := url.Parse(up.URL); perr == nil {
			redactedURL := u.Scheme + "://" + u.Host + u.Path
			msg = strings.ReplaceAll(msg, up.URL, redactedURL)
			if u.RawQuery != "" {
				msg = strings.ReplaceAll(msg, u.RawQuery, "[REDACTED]")
			}
			if u.User != nil {
				if pass, ok := u.User.Password(); ok && pass != "" {
					msg = strings.ReplaceAll(msg, pass, "[REDACTED]")
				}
			}
		}
	}
	for _, v := range up.Headers {
		if trimmed := strings.TrimSpace(v); len(trimmed) >= 6 {
			msg = strings.ReplaceAll(msg, trimmed, "[REDACTED]")
		}
	}
	return errors.New(msg)
}

type rpcResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
	} `json:"error,omitempty"`
}

func (h *Hub) upstreamByName(name string) (Upstream, bool) {
	for _, u := range h.list() {
		if strings.EqualFold(u.Name, strings.TrimSpace(name)) {
			return u, true
		}
	}
	return Upstream{}, false
}

func isProtectedProtocolHeader(k string) bool {
	switch strings.ToLower(strings.TrimSpace(k)) {
	case "host", "content-length", "content-type", "accept", "mcp-protocol-version", "mcp-session-id", "transfer-encoding":
		return true
	default:
		return false
	}
}

func (h *Hub) post(ctx context.Context, up Upstream, session string, payload interface{}) (*http.Response, error) {
	if err := validateHubTargetURL(ctx, up.URL); err != nil {
		return nil, err
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, up.URL, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	for k, v := range up.Headers {
		if isProtectedProtocolHeader(k) {
			continue
		}
		req.Header.Set(k, v)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	req.Header.Set("MCP-Protocol-Version", ProtocolVersion)
	if session != "" {
		req.Header.Set("Mcp-Session-Id", session)
	}
	return h.client.Do(req)
}

// parseRPCBody extracts the JSON-RPC response matching expectedID (if non-empty) from a JSON or SSE body.
func parseRPCBody(contentType string, body []byte, expectedID ...string) (*rpcResponse, error) {
	wantID := ""
	if len(expectedID) > 0 {
		wantID = strings.TrimSpace(expectedID[0])
	}
	matchesID := func(r *rpcResponse) bool {
		if wantID == "" {
			return true
		}
		got := strings.TrimSpace(string(r.ID))
		return got == wantID || got == `"`+wantID+`"`
	}
	if strings.Contains(strings.ToLower(contentType), "text/event-stream") {
		sc := bufio.NewScanner(bytes.NewReader(body))
		sc.Buffer(make([]byte, 0, 64*1024), maxUpstreamBytes)
		var data strings.Builder
		var fallback *rpcResponse
		flush := func() (*rpcResponse, bool) {
			if data.Len() == 0 {
				return nil, false
			}
			var r rpcResponse
			err := json.Unmarshal([]byte(data.String()), &r)
			data.Reset()
			if err == nil && (len(r.Result) > 0 || r.Error != nil) {
				if matchesID(&r) {
					return &r, true
				}
				if fallback == nil {
					cp := r
					fallback = &cp
				}
			}
			return nil, false
		}
		for sc.Scan() {
			line := sc.Text()
			switch {
			case line == "":
				if r, ok := flush(); ok {
					return r, nil
				}
			case strings.HasPrefix(line, "data:"):
				if data.Len() > 0 {
					data.WriteByte('\n')
				}
				data.WriteString(strings.TrimPrefix(strings.TrimPrefix(line, "data:"), " "))
			}
		}
		if err := sc.Err(); err != nil {
			return nil, fmt.Errorf("upstream SSE stream read error: %w", err)
		}
		if r, ok := flush(); ok {
			return r, nil
		}
		if wantID == "" && fallback != nil {
			return fallback, nil
		}
		return nil, errors.New("upstream SSE stream contained no JSON-RPC response")
	}
	var r rpcResponse
	if err := json.Unmarshal(body, &r); err != nil {
		return nil, fmt.Errorf("invalid upstream JSON-RPC response: %w", err)
	}
	return &r, nil
}

// rpc runs initialize -> notifications/initialized -> method against one upstream (stateless per call).
func (h *Hub) rpc(ctx context.Context, up Upstream, method string, params interface{}) (json.RawMessage, error) {
	initPayload := map[string]interface{}{
		"jsonrpc": "2.0", "id": 1, "method": "initialize",
		"params": map[string]interface{}{
			"protocolVersion": ProtocolVersion,
			"capabilities":    map[string]interface{}{},
			"clientInfo":      map[string]interface{}{"name": ServerName, "version": h.version},
		},
	}
	resp, err := h.post(ctx, up, "", initPayload)
	if err != nil {
		return nil, fmt.Errorf("upstream %q unreachable: %w", up.Name, redactUpstreamErr(err, up))
	}
	initBody, readInitErr := io.ReadAll(io.LimitReader(resp.Body, maxUpstreamBytes+1))
	_ = resp.Body.Close()
	if readInitErr != nil {
		return nil, fmt.Errorf("upstream %q initialize read error: %w", up.Name, readInitErr)
	}
	if len(initBody) > maxUpstreamBytes {
		return nil, fmt.Errorf("upstream %q initialize response exceeds %d bytes", up.Name, maxUpstreamBytes)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("upstream %q initialize returned HTTP %d", up.Name, resp.StatusCode)
	}
	session := resp.Header.Get("Mcp-Session-Id")
	if session != "" {
		defer func(sid string) {
			delCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			if validateHubTargetURL(delCtx, up.URL) != nil {
				return
			}
			delReq, dErr := http.NewRequestWithContext(delCtx, http.MethodDelete, up.URL, nil)
			if dErr != nil {
				return
			}
			for k, v := range up.Headers {
				if !isProtectedProtocolHeader(k) {
					delReq.Header.Set(k, v)
				}
			}
			delReq.Header.Set("MCP-Protocol-Version", ProtocolVersion)
			delReq.Header.Set("Mcp-Session-Id", sid)
			if dr, err := h.client.Do(delReq); err == nil {
				_, _ = io.Copy(io.Discard, io.LimitReader(dr.Body, 4096))
				_ = dr.Body.Close()
			}
		}(session)
	}
	if r, perr := parseRPCBody(resp.Header.Get("Content-Type"), initBody, "1"); perr != nil {
		return nil, fmt.Errorf("upstream %q: %w", up.Name, perr)
	} else if r.Error != nil {
		return nil, fmt.Errorf("upstream %q initialize error: %s", up.Name, r.Error.Message)
	}

	if nr, nerr := h.post(ctx, up, session, map[string]interface{}{"jsonrpc": "2.0", "method": "notifications/initialized"}); nerr == nil {
		_, _ = io.Copy(io.Discard, io.LimitReader(nr.Body, 1<<20))
		_ = nr.Body.Close()
	}

	callPayload := map[string]interface{}{"jsonrpc": "2.0", "id": 2, "method": method}
	if params != nil {
		callPayload["params"] = params
	}
	cr, err := h.post(ctx, up, session, callPayload)
	if err != nil {
		return nil, fmt.Errorf("upstream %q call failed: %w", up.Name, redactUpstreamErr(err, up))
	}
	defer cr.Body.Close()
	body, err := io.ReadAll(io.LimitReader(cr.Body, maxUpstreamBytes+1))
	if err != nil {
		return nil, err
	}
	if len(body) > maxUpstreamBytes {
		return nil, fmt.Errorf("upstream %q response exceeds %d bytes", up.Name, maxUpstreamBytes)
	}
	if cr.StatusCode < 200 || cr.StatusCode >= 300 {
		return nil, fmt.Errorf("upstream %q %s returned HTTP %d", up.Name, method, cr.StatusCode)
	}
	r, err := parseRPCBody(cr.Header.Get("Content-Type"), body, "2")
	if err != nil {
		return nil, fmt.Errorf("upstream %q: %w", up.Name, err)
	}
	if r.Error != nil {
		return nil, fmt.Errorf("upstream %q %s error: %s", up.Name, method, r.Error.Message)
	}
	return r.Result, nil
}

func upstreamCacheKey(up Upstream) string {
	h := sha256.New()
	if len(up.Headers) > 0 {
		keys := make([]string, 0, len(up.Headers))
		for k := range up.Headers {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			_, _ = h.Write([]byte(k))
			_, _ = h.Write([]byte{0})
			_, _ = h.Write([]byte(up.Headers[k]))
			_, _ = h.Write([]byte{0})
		}
	}
	return strings.ToLower(up.Name) + "|" + up.URL + "|" + hex.EncodeToString(h.Sum(nil)[:8])
}

func (h *Hub) toolsFor(ctx context.Context, up Upstream) ([]ToolInfo, error) {
	key := upstreamCacheKey(up)
	now := h.now()
	h.mu.Lock()
	if ce, ok := h.cache[key]; ok && now.Before(ce.expires) {
		h.mu.Unlock()
		return ce.tools, nil
	}
	h.mu.Unlock()

	raw, err := h.rpc(ctx, up, "tools/list", nil)
	if err != nil {
		return nil, err
	}
	var res struct {
		Tools []struct {
			Name        string                 `json:"name"`
			Description string                 `json:"description"`
			InputSchema map[string]interface{} `json:"inputSchema"`
		} `json:"tools"`
	}
	if err := json.Unmarshal(raw, &res); err != nil {
		return nil, fmt.Errorf("upstream %q returned invalid tools/list: %w", up.Name, err)
	}
	tools := make([]ToolInfo, 0, len(res.Tools))
	for _, t := range res.Tools {
		tools = append(tools, ToolInfo{Server: up.Name, Name: t.Name, Description: t.Description, InputSchema: t.InputSchema})
	}
	now = h.now()
	h.mu.Lock()
	for k, ce := range h.cache {
		if !now.Before(ce.expires) {
			delete(h.cache, k)
		}
	}
	h.cache[key] = cacheEntry{tools: tools, expires: now.Add(toolCacheTTL)}
	h.mu.Unlock()
	return tools, nil
}

// FindTools searches upstream tool names/descriptions. Per-server failures are returned in errs, not fatal.
func (h *Hub) FindTools(ctx context.Context, query, server string) (matches []ToolInfo, errs []string) {
	q := strings.ToLower(strings.TrimSpace(query))
	matches = make([]ToolInfo, 0)
	terms := strings.Fields(q)
	type scored struct {
		t     ToolInfo
		score int
	}
	var all []scored
	for _, up := range h.list() {
		if server != "" && !strings.EqualFold(up.Name, server) {
			continue
		}
		upCtx, upCancel := context.WithTimeout(ctx, perUpstreamRPCTTO)
		tools, err := h.toolsFor(upCtx, up)
		upCancel()
		if err != nil {
			errs = append(errs, err.Error())
			continue
		}
		for _, t := range tools {
			hay := strings.ToLower(t.Server + " " + t.Name + " " + t.Description)
			score := 0
			if len(terms) == 0 {
				score = 1
			}
			for _, term := range terms {
				if strings.Contains(strings.ToLower(t.Name), term) {
					score += 3
				} else if strings.Contains(hay, term) {
					score++
				}
			}
			if score > 0 {
				all = append(all, scored{t, score})
			}
		}
	}
	sort.SliceStable(all, func(i, j int) bool { return all[i].score > all[j].score })
	for i, s := range all {
		if i >= maxFindResults {
			break
		}
		matches = append(matches, s.t)
	}
	return matches, errs
}

// CallTool forwards a tools/call to the named upstream and returns its raw result object.
func (h *Hub) CallTool(ctx context.Context, server, tool string, args map[string]interface{}) (json.RawMessage, error) {
	up, ok := h.upstreamByName(server)
	if !ok {
		return nil, fmt.Errorf("unknown or hub-disabled MCP server %q", server)
	}
	if strings.TrimSpace(tool) == "" {
		return nil, errors.New("tool name is required")
	}
	if args == nil {
		args = map[string]interface{}{}
	}
	return h.rpc(ctx, up, "tools/call", map[string]interface{}{"name": tool, "arguments": args})
}

// ToolDefinitions returns the three meta-tools the hub exposes.
func (h *Hub) ToolDefinitions() []map[string]interface{} {
	return []map[string]interface{}{
		{
			"name":        "list_mcp_servers",
			"description": "List the MCP servers available through the OpenLapwing hub.",
			"inputSchema": map[string]interface{}{"type": "object", "properties": map[string]interface{}{}},
		},
		{
			"name":        "find_tools",
			"description": "Search tools across the user's MCP servers by keyword. Call this first, then use call_tool with the returned server and name.",
			"inputSchema": map[string]interface{}{
				"type": "object",
				"properties": map[string]interface{}{
					"query":  map[string]interface{}{"type": "string", "description": "Keywords describing the capability you need."},
					"server": map[string]interface{}{"type": "string", "description": "Optional MCP server name to restrict the search."},
				},
			},
		},
		{
			"name":        "call_tool",
			"description": "Call a tool on one of the hub's MCP servers (use find_tools to discover server, name and inputSchema).",
			"inputSchema": map[string]interface{}{
				"type":     "object",
				"required": []string{"server", "tool"},
				"properties": map[string]interface{}{
					"server":    map[string]interface{}{"type": "string"},
					"tool":      map[string]interface{}{"type": "string"},
					"arguments": map[string]interface{}{"type": "object", "description": "Arguments matching the tool's inputSchema."},
				},
			},
		},
	}
}

func textResult(payload interface{}, isError bool) map[string]interface{} {
	b, _ := json.MarshalIndent(payload, "", "  ")
	res := map[string]interface{}{"content": []map[string]interface{}{{"type": "text", "text": string(b)}}}
	if isError {
		res["isError"] = true
	}
	return res
}

func (h *Hub) callMetaTool(ctx context.Context, name string, args map[string]interface{}) map[string]interface{} {
	switch name {
	case "list_mcp_servers":
		ups := h.list()
		names := make([]string, 0, len(ups))
		for _, u := range ups {
			names = append(names, u.Name)
		}
		sort.Strings(names)
		return textResult(map[string]interface{}{"servers": names, "count": len(names)}, false)
	case "find_tools":
		q, _ := args["query"].(string)
		srv, _ := args["server"].(string)
		matches, errs := h.FindTools(ctx, q, srv)
		out := map[string]interface{}{"tools": matches, "count": len(matches)}
		if len(errs) > 0 {
			out["errors"] = errs
		}
		return textResult(out, false)
	case "call_tool":
		srv, _ := args["server"].(string)
		tool, _ := args["tool"].(string)
		toolArgs, _ := args["arguments"].(map[string]interface{})
		raw, err := h.CallTool(ctx, srv, tool, toolArgs)
		if err != nil {
			return textResult(map[string]string{"error": err.Error()}, true)
		}
		var passthrough map[string]interface{}
		if json.Unmarshal(raw, &passthrough) == nil && passthrough != nil {
			return passthrough
		}
		return textResult(json.RawMessage(raw), false)
	default:
		return textResult(map[string]string{"error": "unknown tool: " + name}, true)
	}
}

type inboundRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params"`
}

func writeJSON(w http.ResponseWriter, status int, v interface{}) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func rpcError(w http.ResponseWriter, id json.RawMessage, code int, msg string) {
	if len(id) == 0 {
		id = json.RawMessage("null")
	}
	writeJSON(w, http.StatusOK, map[string]interface{}{
		"jsonrpc": "2.0", "id": id, "error": map[string]interface{}{"code": code, "message": msg},
	})
}

// ServeHTTP implements the Streamable HTTP MCP transport (POST JSON-RPC) for the hub.
func (h *Hub) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodDelete:
		w.WriteHeader(http.StatusOK)
		return
	case http.MethodGet:
		if strings.Contains(strings.ToLower(r.Header.Get("Accept")), "text/event-stream") {
			w.Header().Set("Allow", "POST, DELETE")
			http.Error(w, "SSE stream not offered on GET /mcp/hub; send JSON-RPC requests via POST", http.StatusMethodNotAllowed)
			return
		}
		writeJSON(w, http.StatusOK, map[string]interface{}{
			"name": ServerName, "version": h.version, "transport": "streamable-http",
			"protocol": ProtocolVersion, "servers": len(h.list()),
		})
		return
	case http.MethodPost:
	default:
		w.Header().Set("Allow", "GET, POST, DELETE")
		http.Error(w, "Method Not Allowed", http.StatusMethodNotAllowed)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxRPCBodyBytes)
	body, err := io.ReadAll(r.Body)
	if err != nil {
		rpcError(w, nil, -32700, "failed to read body: "+err.Error())
		return
	}
	var req inboundRequest
	if err := json.Unmarshal(body, &req); err != nil {
		rpcError(w, nil, -32700, "invalid JSON-RPC payload: "+err.Error())
		return
	}
	if len(req.ID) == 0 || string(req.ID) == "null" {
		w.WriteHeader(http.StatusAccepted)
		return
	}
	var result interface{}
	negotiatedProto := ProtocolVersion
	switch req.Method {
	case "initialize":
		var initParams struct {
			ProtocolVersion string `json:"protocolVersion"`
		}
		if len(req.Params) > 0 && json.Unmarshal(req.Params, &initParams) == nil {
			switch strings.TrimSpace(initParams.ProtocolVersion) {
			case "2024-11-05", "2025-03-26", "2025-06-18":
				negotiatedProto = strings.TrimSpace(initParams.ProtocolVersion)
			}
		}
		result = map[string]interface{}{
			"protocolVersion": negotiatedProto,
			"capabilities":    map[string]interface{}{"tools": map[string]interface{}{"listChanged": false}},
			"serverInfo":      map[string]interface{}{"name": ServerName, "version": h.version},
		}
	case "ping":
		result = map[string]interface{}{}
	case "tools/list":
		result = map[string]interface{}{"tools": h.ToolDefinitions()}
	case "tools/call":
		var call struct {
			Name      string                 `json:"name"`
			Arguments map[string]interface{} `json:"arguments"`
		}
		if err := json.Unmarshal(req.Params, &call); err != nil {
			rpcError(w, req.ID, -32602, "invalid tools/call params: "+err.Error())
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 2*time.Minute)
		defer cancel()
		result = h.callMetaTool(ctx, strings.TrimSpace(call.Name), call.Arguments)
	default:
		rpcError(w, req.ID, -32601, "Method not found: "+req.Method)
		return
	}
	w.Header().Set("MCP-Protocol-Version", negotiatedProto)
	writeJSON(w, http.StatusOK, map[string]interface{}{"jsonrpc": "2.0", "id": req.ID, "result": result})
}
