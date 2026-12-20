package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path"
	"sort"
	"strings"

	"github.com/open-free-llm-api/lapwing/internal/agent"
	"github.com/open-free-llm-api/lapwing/internal/mcphub"
	"github.com/open-free-llm-api/lapwing/internal/model"
)

const hubServerName = "lapwing-hub"

func (s *Server) canonicalMCPHubEndpoint() string {
	return strings.TrimSuffix(s.canonicalMCPEndpoint(), "/mcp") + "/mcp/hub"
}

func serverToSpec(srv model.MCPServer) agent.MCPServerSpec {
	return agent.MCPServerSpec{
		Name: srv.Name, Transport: srv.Transport, Command: srv.Command, Args: srv.Args,
		Env: srv.Env, URL: srv.URL, Headers: srv.Headers,
	}
}

func specToServer(spec agent.MCPServerSpec) model.MCPServer {
	srv := model.MCPServer{
		Name: spec.Name, Transport: spec.Transport, Command: spec.Command, Args: spec.Args,
		Env: spec.Env, URL: spec.URL, Headers: spec.Headers,
		HubEnabled: false,
		Agents:     map[string]bool{},
	}
	srv.Normalize()
	return srv
}

func maskSecretMap(in map[string]string) map[string]string {
	if len(in) == 0 {
		return nil
	}
	out := make(map[string]string, len(in))
	for k, v := range in {
		out[k] = maskSecretKey(v)
	}
	return out
}

func isSensitiveQueryParam(name string) bool {
	k := strings.ToLower(strings.TrimSpace(name))
	for _, tok := range []string{"token", "key", "secret", "auth", "password", "passwd", "sig", "signature", "credential", "bearer"} {
		if strings.Contains(k, tok) {
			return true
		}
	}
	return false
}

// maskSensitiveURLQuery redacts secret-bearing query parameters (e.g. ?token=...)
// and URL userinfo passwords (e.g. https://user:secret@host) for UI/API responses.
func maskSensitiveURLQuery(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || (!strings.Contains(trimmed, "?") && !strings.Contains(trimmed, "@")) {
		return trimmed
	}
	u, err := url.Parse(trimmed)
	if err != nil {
		return trimmed
	}
	changed := false
	userPrefix := ""
	if u.User != nil {
		if pass, hasPass := u.User.Password(); hasPass && pass != "" {
			userPrefix = u.User.Username() + ":" + maskSecretKey(pass) + "@"
			u.User = nil
			changed = true
		} else if uname := u.User.Username(); uname != "" {
			userPrefix = maskSecretKey(uname) + "@"
			u.User = nil
			changed = true
		}
	}
	if u.RawQuery != "" {
		q := u.Query()
		queryChanged := false
		for k, vals := range q {
			if !isSensitiveQueryParam(k) {
				continue
			}
			for i, v := range vals {
				if v != "" {
					vals[i] = maskSecretKey(v)
					queryChanged = true
					changed = true
				}
			}
			q[k] = vals
		}
		if queryChanged {
			// Format cleanly without percent-encoding the mask bullet '•' so UI shows readable Bear••••d1a3.
			parts := make([]string, 0, len(q))
			keys := make([]string, 0, len(q))
			for k := range q {
				keys = append(keys, k)
			}
			sort.Strings(keys)
			for _, k := range keys {
				for _, v := range q[k] {
					if isSensitiveQueryParam(k) {
						parts = append(parts, url.QueryEscape(k)+"="+v)
					} else {
						parts = append(parts, url.QueryEscape(k)+"="+url.QueryEscape(v))
					}
				}
			}
			u.RawQuery = strings.Join(parts, "&")
		}
	}
	if !changed {
		return trimmed
	}
	rendered := u.String()
	if userPrefix != "" && u.Scheme != "" {
		prefix := u.Scheme + "://"
		if strings.HasPrefix(rendered, prefix) {
			rendered = prefix + userPrefix + strings.TrimPrefix(rendered, prefix)
		}
	}
	return rendered
}

func parsePossiblyMaskedURL(raw string) (*url.URL, error) {
	// net/url rejects raw UTF-8 bullets '•' in userinfo; percent-encoding them first lets
	// url.Parse succeed and transparently unescape them back in User.Username()/User.Password().
	encoded := strings.ReplaceAll(strings.TrimSpace(raw), "•", "%E2%80%A2")
	return url.Parse(encoded)
}

func sameMCPOrigin(a, b string) bool {
	ua, err1 := parsePossiblyMaskedURL(a)
	ub, err2 := parsePossiblyMaskedURL(b)
	if err1 != nil || err2 != nil {
		return false
	}
	return strings.EqualFold(ua.Scheme, ub.Scheme) && strings.EqualFold(ua.Host, ub.Host)
}

// mergeMaskedURL restores original sensitive query parameter and userinfo values when the UI echoes back masked URLs.
func mergeMaskedURL(incoming, existing string) string {
	if incoming == "" || existing == "" || !strings.Contains(incoming, "•") {
		return incoming
	}
	inU, err1 := parsePossiblyMaskedURL(incoming)
	exU, err2 := url.Parse(strings.TrimSpace(existing))
	if err1 != nil || err2 != nil {
		return incoming
	}
	if !strings.EqualFold(inU.Scheme, exU.Scheme) || !strings.EqualFold(inU.Host, exU.Host) || inU.Path != exU.Path {
		return incoming
	}
	restored := false
	if inU.User != nil && exU.User != nil {
		if inPass, ok := inU.User.Password(); ok && strings.Contains(inPass, "•") {
			if exPass, exOk := exU.User.Password(); exOk && inU.User.Username() == exU.User.Username() {
				inU.User = url.UserPassword(exU.User.Username(), exPass)
				restored = true
			}
		} else if !ok && strings.Contains(inU.User.Username(), "•") {
			if _, exHasPass := exU.User.Password(); !exHasPass && exU.User.Username() != "" {
				inU.User = url.User(exU.User.Username())
				restored = true
			}
		}
	}
	inQ := inU.Query()
	exQ := exU.Query()
	for k, vals := range inQ {
		for i, v := range vals {
			if isMaskedSecret(v) {
				if exVals := exQ[k]; i < len(exVals) {
					vals[i] = exVals[i]
					restored = true
				}
			}
		}
		inQ[k] = vals
	}
	if !restored {
		return incoming
	}
	inU.RawQuery = inQ.Encode()
	return inU.String()
}

func maskedServer(srv model.MCPServer) model.MCPServer {
	srv.URL = maskSensitiveURLQuery(srv.URL)
	srv.Env = maskSecretMap(srv.Env)
	srv.Headers = maskSecretMap(srv.Headers)
	return srv
}

// mergeMaskedSecrets keeps existing secret values when the UI echoes back masked placeholders.
func mergeMaskedSecrets(incoming, existing map[string]string) map[string]string {
	if len(incoming) == 0 {
		return nil
	}
	out := make(map[string]string, len(incoming))
	for k, v := range incoming {
		if isMaskedSecret(v) {
			if old, ok := existing[k]; ok {
				out[k] = old
			}
			continue
		}
		out[k] = v
	}
	return out
}

type mcpCellState struct {
	Desired    bool                 `json:"desired"`
	Actual     bool                 `json:"actual"`
	InSync     bool                 `json:"in_sync"`
	Error      string               `json:"error,omitempty"`
	ActualSpec *agent.MCPServerSpec `json:"actual_spec,omitempty"`
}

func maskedAgentSpec(sp agent.MCPServerSpec) *agent.MCPServerSpec {
	cp := sp
	cp.URL = maskSensitiveURLQuery(sp.URL)
	cp.Env = maskSecretMap(sp.Env)
	cp.Headers = maskSecretMap(sp.Headers)
	return &cp
}

type mcpApplyResult struct {
	Name     string `json:"name"`
	AgentID  string `json:"agent_id"`
	OK       bool   `json:"ok"`
	Conflict bool   `json:"conflict,omitempty"`
	Error    string `json:"error,omitempty"`
}

const builtinMCPName = "lapwing"

func isReservedMCPName(name string) bool {
	n := strings.ToLower(strings.TrimSpace(name))
	return n == builtinMCPName || n == hubServerName
}

func (s *Server) builtinMCPSpec() agent.MCPServerSpec {
	spec := agent.MCPServerSpec{
		Name:      builtinMCPName,
		Transport: model.MCPTransportHTTP,
		URL:       s.canonicalMCPEndpoint(),
	}
	if cfg := s.GetConfig(); cfg != nil && strings.TrimSpace(cfg.APIKey) != "" {
		spec.Headers = map[string]string{"Authorization": "Bearer " + strings.TrimSpace(cfg.APIKey)}
	}
	return spec
}

func findAgentMCPByName(agentID, name string) (agent.MCPServerSpec, bool, error) {
	specs, err := agent.ReadAgentMCPServers(agentID)
	if err != nil {
		return agent.MCPServerSpec{}, false, err
	}
	for _, sp := range specs {
		if strings.EqualFold(sp.Name, name) {
			return sp, true, nil
		}
	}
	return agent.MCPServerSpec{}, false, nil
}

func (s *Server) mcpHubInstance() *mcphub.Hub {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.mcpHub == nil {
		s.mcpHub = mcphub.New(func() []mcphub.Upstream {
			if s.metrics == nil {
				return nil
			}
			servers, err := s.metrics.ListMCPServers()
			if err != nil {
				return nil
			}
			ups := make([]mcphub.Upstream, 0, len(servers))
			for _, srv := range servers {
				if srv.Transport != model.MCPTransportHTTP || !srv.HubEnabled {
					continue
				}
				if u, perr := url.Parse(strings.TrimSpace(srv.URL)); perr == nil {
					cleanP := strings.ToLower(path.Clean("/" + u.Path))
					// Always block self-recursion into our own /mcp/hub or loopback admin /api/* routes,
					// while permitting legitimate external MCP servers whose URL path starts with /api/ (e.g. /api/mcp).
					if cleanP == "/mcp/hub" || strings.HasPrefix(cleanP, "/mcp/hub/") || (isLoopback(u.Hostname()) && strings.HasPrefix(cleanP, "/api/")) {
						continue
					}
				} else {
					continue
				}
				ups = append(ups, mcphub.Upstream{Name: srv.Name, URL: srv.URL, Headers: srv.Headers})
			}
			return ups
		}, s.client, Version)
	}
	return s.mcpHub
}

func (s *Server) handleMCPHub(w http.ResponseWriter, r *http.Request) {
	if !s.authenticate(r) {
		s.writeUnauthorized(w)
		return
	}
	if s.isPaused() {
		writeOpenAIError(w, http.StatusServiceUnavailable, "server_error", "gateway_paused", "Gateway is paused")
		return
	}
	// The hub can invoke the user's private MCP tools (with stored credentials): never expose it to the LAN
	// unless the gateway API key is configured.
	if !isLocalRequest(r) {
		if cfg := s.GetConfig(); cfg == nil || strings.TrimSpace(cfg.APIKey) == "" {
			writeJSONError(w, http.StatusForbidden, "MCP hub requires a gateway API key for non-local access")
			return
		}
	}
	s.mcpHubInstance().ServeHTTP(w, r)
}

func decodeMCPBody(w http.ResponseWriter, r *http.Request, v interface{}) bool {
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(v); err != nil {
		writeJSONError(w, http.StatusBadRequest, "Invalid JSON: "+err.Error())
		return false
	}
	return true
}

func requireMethod(w http.ResponseWriter, r *http.Request, method string) bool {
	if r.Method != method {
		writeJSONError(w, http.StatusMethodNotAllowed, "Method Not Allowed")
		return false
	}
	return true
}

func isSupportedMCPAgent(id string) bool {
	for _, a := range agent.SupportedMCPAgents() {
		if a == id {
			return true
		}
	}
	return false
}

// buildMCPLibraryView assembles the matrix: servers x agents with desired/actual/in-sync cell states.
func (s *Server) buildMCPLibraryView() (map[string]interface{}, error) {
	servers, err := s.metrics.ListMCPServers()
	if err != nil {
		return nil, err
	}
	agentIDs := agent.SupportedMCPAgents()
	actual := map[string]map[string]agent.MCPServerSpec{}
	readErrors := map[string]string{}
	for _, id := range agentIDs {
		specs, rerr := agent.ReadAgentMCPServers(id)
		if rerr != nil {
			readErrors[id] = rerr.Error()
			continue
		}
		m := make(map[string]agent.MCPServerSpec, len(specs))
		for _, sp := range specs {
			m[strings.ToLower(sp.Name)] = sp
		}
		actual[id] = m
	}

	known := map[string]bool{}
	rows := make([]map[string]interface{}, 0, len(servers))
	for _, srv := range servers {
		known[strings.ToLower(srv.Name)] = true
		cells := map[string]mcpCellState{}
		for _, id := range agentIDs {
			cs := mcpCellState{Desired: srv.Agents[id]}
			if msg, bad := readErrors[id]; bad {
				cs.Error = msg
			} else if sp, ok := actual[id][strings.ToLower(srv.Name)]; ok {
				cs.Actual = true
				cs.InSync = agent.SpecsEquivalent(sp, serverToSpec(srv))
				if !cs.InSync {
					cs.ActualSpec = maskedAgentSpec(sp)
				}
			}
			if !cs.Desired && !cs.Actual {
				cs.InSync = true
			}
			cells[id] = cs
		}
		rows = append(rows, map[string]interface{}{
			"server":        maskedServer(srv),
			"cells":         cells,
			"hub_supported": srv.Transport == model.MCPTransportHTTP,
		})
	}

	type unmanaged struct {
		AgentID string          `json:"agent_id"`
		Server  model.MCPServer `json:"server"`
	}
	unmanagedList := []unmanaged{}
	for _, id := range agentIDs {
		names := make([]string, 0, len(actual[id]))
		for n := range actual[id] {
			names = append(names, n)
		}
		sort.Strings(names)
		for _, n := range names {
			if known[n] || n == "lapwing" {
				continue
			}
			unmanagedList = append(unmanagedList, unmanaged{AgentID: id, Server: maskedServer(specToServer(actual[id][n]))})
		}
	}

	agents := make([]map[string]interface{}, 0, len(agentIDs))
	for _, id := range agentIDs {
		cfgPath := agent.MCPAgentConfigPath(id)
		var mtime int64
		if st, serr := os.Stat(cfgPath); serr == nil {
			mtime = st.ModTime().Unix()
		}
		agents = append(agents, map[string]interface{}{
			"id": id, "name": agent.MCPAgentDisplayName(id), "config_path": cfgPath,
			"detected": agent.MCPAgentDetected(id), "config_mtime": mtime,
		})
	}
	builtinSpec := s.builtinMCPSpec()
	builtinCells := map[string]mcpCellState{}
	for _, id := range agentIDs {
		cs := mcpCellState{}
		if msg, bad := readErrors[id]; bad {
			cs.Error = msg
		} else if sp, ok := actual[id][builtinMCPName]; ok {
			cs.Desired, cs.Actual = true, true
			cs.InSync = agent.SpecsEquivalent(sp, builtinSpec)
			if !cs.InSync {
				cs.ActualSpec = maskedAgentSpec(sp)
			}
		} else {
			cs.InSync = true
		}
		builtinCells[id] = cs
	}
	cfg := s.GetConfig()
	return map[string]interface{}{
		"agents":           agents,
		"builtin":          map[string]interface{}{"name": builtinMCPName, "endpoint": s.canonicalMCPEndpoint(), "cells": builtinCells},
		"servers":          rows,
		"unmanaged":        unmanagedList,
		"read_errors":      readErrors,
		"hub_endpoint":     s.canonicalMCPHubEndpoint(),
		"builtin_endpoint": s.canonicalMCPEndpoint(),
		"has_api_key":      cfg != nil && strings.TrimSpace(cfg.APIKey) != "",
	}, nil
}

func (s *Server) handleAPIMCPLibrary(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	if s.metrics == nil {
		writeJSONError(w, http.StatusServiceUnavailable, "metrics database unavailable")
		return
	}
	switch r.Method {
	case http.MethodGet:
		view, err := s.buildMCPLibraryView()
		if err != nil {
			writeJSONError(w, http.StatusInternalServerError, err.Error())
			return
		}
		_ = json.NewEncoder(w).Encode(view)
	case http.MethodPost:
		var in model.MCPServer
		if !decodeMCPBody(w, r, &in) {
			return
		}
		in.Normalize()
		existing, _ := s.metrics.GetMCPServer(in.Name)
		// Always block the built-in "lapwing" name, and block creating a brand-new reserved name
		// (while permitting updates to an already-created "lapwing-hub" entry).
		if strings.EqualFold(in.Name, builtinMCPName) || (isReservedMCPName(in.Name) && existing == nil) {
			writeJSONError(w, http.StatusBadRequest, fmt.Sprintf("%q is a reserved name used by Lapwing's built-in MCP entries", in.Name))
			return
		}
		if existing != nil {
			in.Name = existing.Name
			in.URL = mergeMaskedURL(in.URL, existing.URL)
			// Preserve stdio env secrets across local runner edits (e.g. npx -> uvx),
			// but only inherit HTTP auth headers when the target origin (scheme + host) is unchanged
			// so repointing a remote MCP URL to a new host can never exfiltrate stored credentials.
			var prevHeaders map[string]string
			if sameMCPOrigin(in.URL, existing.URL) {
				prevHeaders = existing.Headers
			}
			in.Env = mergeMaskedSecrets(in.Env, existing.Env)
			in.Headers = mergeMaskedSecrets(in.Headers, prevHeaders)
			if r.URL.Query().Get("keep_agents") != "0" && len(in.Agents) == 0 {
				in.Agents = existing.Agents
			}
		} else {
			in.Env = mergeMaskedSecrets(in.Env, nil)
			in.Headers = mergeMaskedSecrets(in.Headers, nil)
		}
		for id := range in.Agents {
			if !isSupportedMCPAgent(id) {
				delete(in.Agents, id)
			}
		}
		if err := s.metrics.UpsertMCPServer(&in); err != nil {
			writeJSONError(w, http.StatusBadRequest, err.Error())
			return
		}
		if s.mcpHub != nil {
			s.mcpHub.InvalidateCache()
		}
		// Propagate changes safely: update enabled agents without overwriting conflicts, and remove unchecked ones.
		results := []mcpApplyResult{}
		newSpec := serverToSpec(in)
		for _, id := range agent.SupportedMCPAgents() {
			wasOn := existing != nil && existing.Agents[id]
			nowOn := in.Agents[id]
			if !wasOn && !nowOn {
				continue
			}
			res := mcpApplyResult{Name: in.Name, AgentID: id, OK: true}
			sp, found, rerr := findAgentMCPByName(id, in.Name)
			if rerr != nil {
				res.OK, res.Error = false, rerr.Error()
				results = append(results, res)
				continue
			}
			if !nowOn {
				// Unchecked in edit drawer: remove only if it matches the previous library entry (never delete conflicting user edits silently).
				if found {
					if !agent.SpecsEquivalent(sp, serverToSpec(*existing)) {
						res.OK, res.Conflict, res.Error = false, true, "entry differs from the library; resolve the conflict explicitly"
					} else if err := agent.RemoveMCPServerByName(id, sp.Name); err != nil {
						res.OK, res.Error = false, err.Error()
					}
				}
				results = append(results, res)
				continue
			}
			oldNameToRemove := ""
			if found {
				if agent.SpecsEquivalent(sp, newSpec) {
					results = append(results, res)
					continue
				}
				// Only overwrite automatically when this agent was already managed and in sync with the previous library version.
				if !wasOn || !agent.SpecsEquivalent(sp, serverToSpec(*existing)) {
					res.OK, res.Conflict, res.Error = false, true, "entry differs from the library; resolve the conflict explicitly"
					results = append(results, res)
					continue
				}
				if sp.Name != in.Name {
					oldNameToRemove = sp.Name
				}
			}
			if err := agent.ApplyMCPServer(id, newSpec); err != nil {
				res.OK, res.Error = false, err.Error()
			} else if oldNameToRemove != "" {
				_ = agent.RemoveMCPServerByName(id, oldNameToRemove)
			}
			results = append(results, res)
		}
		_ = json.NewEncoder(w).Encode(map[string]interface{}{"ok": true, "name": in.Name, "results": results})
	default:
		writeJSONError(w, http.StatusMethodNotAllowed, "Method Not Allowed")
	}
}

func (s *Server) requireMCPMetrics(w http.ResponseWriter) bool {
	if s.metrics == nil {
		writeJSONError(w, http.StatusServiceUnavailable, "metrics database unavailable")
		return false
	}
	return true
}

func (s *Server) handleAPIMCPLibraryDelete(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	if !requireMethod(w, r, http.MethodPost) || !s.requireMCPMetrics(w) {
		return
	}
	var req struct {
		Name string `json:"name"`
	}
	if !decodeMCPBody(w, r, &req) {
		return
	}
	existing, err := s.metrics.GetMCPServer(req.Name)
	if err != nil || existing == nil {
		writeJSONError(w, http.StatusNotFound, "MCP server not found")
		return
	}
	expectedSpec := serverToSpec(*existing)
	results := []mcpApplyResult{}
	for _, id := range agent.SupportedMCPAgents() {
		if !existing.Agents[id] {
			continue
		}
		specs, rerr := agent.ReadAgentMCPServers(id)
		if rerr != nil {
			continue
		}
		for _, sp := range specs {
			if strings.EqualFold(sp.Name, existing.Name) {
				res := mcpApplyResult{Name: existing.Name, AgentID: id, OK: true}
				if !agent.SpecsEquivalent(sp, expectedSpec) {
					res.OK, res.Conflict, res.Error = false, true, "agent entry differs from library; preserved on delete"
				} else if err := agent.RemoveMCPServerByName(id, sp.Name); err != nil {
					res.OK, res.Error = false, err.Error()
				}
				results = append(results, res)
			}
		}
	}
	if _, err := s.metrics.DeleteMCPServer(existing.Name); err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if s.mcpHub != nil {
		s.mcpHub.InvalidateCache()
	}
	_ = json.NewEncoder(w).Encode(map[string]interface{}{"ok": true, "results": results})
}

func (s *Server) handleAPIMCPLibraryToggle(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	if !requireMethod(w, r, http.MethodPost) || !s.requireMCPMetrics(w) {
		return
	}
	var req struct {
		Name    string `json:"name"`
		AgentID string `json:"agent_id"`
		Enabled bool   `json:"enabled"`
		Force   bool   `json:"force"`
	}
	if !decodeMCPBody(w, r, &req) {
		return
	}
	if !isSupportedMCPAgent(req.AgentID) {
		writeJSONError(w, http.StatusBadRequest, fmt.Sprintf("unsupported agent %q", req.AgentID))
		return
	}
	if strings.EqualFold(strings.TrimSpace(req.Name), builtinMCPName) {
		if !req.Force {
			if sp, found, rerr := findAgentMCPByName(req.AgentID, builtinMCPName); rerr == nil && found && !agent.SpecsEquivalent(sp, s.builtinMCPSpec()) {
				writeJSONError(w, http.StatusConflict, fmt.Sprintf("%s already has a %q entry with different settings; resolve the conflict first", agent.MCPAgentDisplayName(req.AgentID), builtinMCPName))
				return
			}
		}
		var err error
		if req.Enabled {
			apiKey := ""
			if cfg := s.GetConfig(); cfg != nil {
				apiKey = strings.TrimSpace(cfg.APIKey)
			}
			err = agent.ApplyAgentMCP(req.AgentID, s.canonicalMCPEndpoint(), apiKey)
		} else {
			err = agent.RemoveAgentMCP(req.AgentID)
		}
		if err != nil {
			writeJSONError(w, http.StatusBadRequest, err.Error())
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]interface{}{"ok": true, "name": builtinMCPName, "agent_id": req.AgentID, "enabled": req.Enabled})
		return
	}
	srv, err := s.metrics.GetMCPServer(req.Name)
	if err != nil || srv == nil {
		writeJSONError(w, http.StatusNotFound, "MCP server not found")
		return
	}
	sp, found, rerr := findAgentMCPByName(req.AgentID, srv.Name)
	if req.Enabled {
		// Never silently overwrite a same-named entry the user (or the agent itself) configured differently.
		if !req.Force && rerr == nil && found && !agent.SpecsEquivalent(sp, serverToSpec(*srv)) {
			writeJSONError(w, http.StatusConflict, fmt.Sprintf("%s already has a %q entry with different settings; resolve the conflict first", agent.MCPAgentDisplayName(req.AgentID), srv.Name))
			return
		}
		if err := agent.ApplyMCPServer(req.AgentID, serverToSpec(*srv)); err != nil {
			writeJSONError(w, http.StatusBadRequest, err.Error())
			return
		}
		if rerr == nil && found && sp.Name != srv.Name {
			_ = agent.RemoveMCPServerByName(req.AgentID, sp.Name)
		}
	} else {
		if rerr == nil && found {
			if !req.Force && !agent.SpecsEquivalent(sp, serverToSpec(*srv)) {
				writeJSONError(w, http.StatusConflict, fmt.Sprintf("%s has a %q entry with different settings; resolve the conflict first", agent.MCPAgentDisplayName(req.AgentID), srv.Name))
				return
			}
			if err := agent.RemoveMCPServerByName(req.AgentID, sp.Name); err != nil {
				writeJSONError(w, http.StatusBadRequest, err.Error())
				return
			}
		} else if rerr != nil {
			writeJSONError(w, http.StatusBadRequest, rerr.Error())
			return
		}
	}
	if srv.Agents == nil {
		srv.Agents = map[string]bool{}
	}
	srv.Agents[req.AgentID] = req.Enabled
	if err := s.metrics.UpsertMCPServer(srv); err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	_ = json.NewEncoder(w).Encode(map[string]interface{}{"ok": true, "name": srv.Name, "agent_id": req.AgentID, "enabled": req.Enabled})
}

func (s *Server) handleAPIMCPLibrarySync(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	if !requireMethod(w, r, http.MethodPost) || !s.requireMCPMetrics(w) {
		return
	}
	servers, err := s.metrics.ListMCPServers()
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	actual := map[string]map[string]agent.MCPServerSpec{}
	for _, id := range agent.SupportedMCPAgents() {
		if specs, rerr := agent.ReadAgentMCPServers(id); rerr == nil {
			m := make(map[string]agent.MCPServerSpec, len(specs))
			for _, sp := range specs {
				m[strings.ToLower(sp.Name)] = sp
			}
			actual[id] = m
		}
	}
	results := []mcpApplyResult{}
	failed, conflicts := 0, 0
	for _, srv := range servers {
		for _, id := range agent.SupportedMCPAgents() {
			if !srv.Agents[id] {
				continue
			}
			res := mcpApplyResult{Name: srv.Name, AgentID: id, OK: true}
			if sp, ok := actual[id][strings.ToLower(srv.Name)]; ok {
				if agent.SpecsEquivalent(sp, serverToSpec(srv)) {
					results = append(results, res)
					continue
				}
				// Existing entry differs: never overwrite without an explicit choice.
				res.OK, res.Conflict, res.Error = false, true, "entry differs from the library; resolve the conflict explicitly"
				conflicts++
				results = append(results, res)
				continue
			}
			if err := agent.ApplyMCPServer(id, serverToSpec(srv)); err != nil {
				res.OK, res.Error = false, err.Error()
				failed++
			}
			results = append(results, res)
		}
	}
	_ = json.NewEncoder(w).Encode(map[string]interface{}{"ok": failed == 0 && conflicts == 0, "failed": failed, "conflicts": conflicts, "results": results})
}

// handleAPIMCPLibraryResolve settles a drift/conflict cell: prefer="library" overwrites the agent entry,
// prefer="agent" adopts the agent's entry into the library.
func (s *Server) handleAPIMCPLibraryResolve(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	if !requireMethod(w, r, http.MethodPost) || !s.requireMCPMetrics(w) {
		return
	}
	var req struct {
		Name    string `json:"name"`
		AgentID string `json:"agent_id"`
		Prefer  string `json:"prefer"`
	}
	if !decodeMCPBody(w, r, &req) {
		return
	}
	if !isSupportedMCPAgent(req.AgentID) {
		writeJSONError(w, http.StatusBadRequest, fmt.Sprintf("unsupported agent %q", req.AgentID))
		return
	}
	if strings.EqualFold(strings.TrimSpace(req.Name), builtinMCPName) {
		switch req.Prefer {
		case "library":
			apiKey := ""
			if cfg := s.GetConfig(); cfg != nil {
				apiKey = strings.TrimSpace(cfg.APIKey)
			}
			if err := agent.ApplyAgentMCP(req.AgentID, s.canonicalMCPEndpoint(), apiKey); err != nil {
				writeJSONError(w, http.StatusBadRequest, err.Error())
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]interface{}{"ok": true, "name": builtinMCPName, "agent_id": req.AgentID, "prefer": req.Prefer})
			return
		case "agent":
			writeJSONError(w, http.StatusBadRequest, "built-in \"lapwing\" entry cannot be replaced by an agent config; choose \"library\" to update the agent or remove it instead")
			return
		default:
			writeJSONError(w, http.StatusBadRequest, "prefer must be \"library\" or \"agent\"")
			return
		}
	}
	srv, err := s.metrics.GetMCPServer(req.Name)
	if err != nil || srv == nil {
		writeJSONError(w, http.StatusNotFound, "MCP server not found")
		return
	}
	if srv.Agents == nil {
		srv.Agents = map[string]bool{}
	}
	switch req.Prefer {
	case "library":
		var oldNameToRemove string
		if sp, found, rerr := findAgentMCPByName(req.AgentID, srv.Name); rerr == nil && found && sp.Name != srv.Name {
			oldNameToRemove = sp.Name
		}
		if err := agent.ApplyMCPServer(req.AgentID, serverToSpec(*srv)); err != nil {
			writeJSONError(w, http.StatusBadRequest, err.Error())
			return
		}
		if oldNameToRemove != "" {
			_ = agent.RemoveMCPServerByName(req.AgentID, oldNameToRemove)
		}
	case "agent":
		specs, rerr := agent.ReadAgentMCPServers(req.AgentID)
		if rerr != nil {
			writeJSONError(w, http.StatusBadRequest, rerr.Error())
			return
		}
		found := false
		for _, sp := range specs {
			if strings.EqualFold(sp.Name, srv.Name) {
				srv.Transport, srv.Command, srv.Args, srv.Env, srv.URL, srv.Headers = sp.Transport, sp.Command, sp.Args, sp.Env, sp.URL, sp.Headers
				found = true
				break
			}
		}
		if !found {
			writeJSONError(w, http.StatusNotFound, fmt.Sprintf("%s has no %q entry to adopt", agent.MCPAgentDisplayName(req.AgentID), srv.Name))
			return
		}
	default:
		writeJSONError(w, http.StatusBadRequest, "prefer must be \"library\" or \"agent\"")
		return
	}
	srv.Agents[req.AgentID] = true
	if err := s.metrics.UpsertMCPServer(srv); err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	_ = json.NewEncoder(w).Encode(map[string]interface{}{"ok": true, "name": srv.Name, "agent_id": req.AgentID, "prefer": req.Prefer})
}

func (s *Server) handleAPIMCPLibraryImport(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	if !requireMethod(w, r, http.MethodPost) || !s.requireMCPMetrics(w) {
		return
	}
	var req struct {
		AgentID string   `json:"agent_id"`
		Text    string   `json:"text"`
		DryRun  bool     `json:"dry_run"`
		Agents  []string `json:"agents"`
	}
	if !decodeMCPBody(w, r, &req) {
		return
	}
	existing, err := s.metrics.ListMCPServers()
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	known := map[string]bool{}
	for _, e := range existing {
		known[strings.ToLower(e.Name)] = true
	}

	validTargetAgents := []string{}
	seenAgents := map[string]bool{}
	for _, aid := range req.Agents {
		if isSupportedMCPAgent(aid) && !seenAgents[aid] {
			seenAgents[aid] = true
			validTargetAgents = append(validTargetAgents, aid)
		}
	}

	if req.DryRun && strings.TrimSpace(req.Text) != "" {
		specs, perr := agent.ParseMCPServersText(req.Text)
		if perr != nil {
			writeJSONError(w, http.StatusBadRequest, perr.Error())
			return
		}
		preview := make([]model.MCPServer, 0, len(specs))
		skipped := make([]string, 0)
		previewSeen := map[string]bool{}
		for _, sp := range specs {
			key := strings.ToLower(sp.Name)
			if isReservedMCPName(sp.Name) || known[key] || previewSeen[key] {
				skipped = append(skipped, sp.Name)
				continue
			}
			previewSeen[key] = true
			preview = append(preview, maskedServer(specToServer(sp)))
		}
		_ = json.NewEncoder(w).Encode(map[string]interface{}{
			"ok":      true,
			"preview": preview,
			"skipped": skipped,
		})
		return
	}

	imported := []string{}
	skipped := []string{}
	add := func(spec agent.MCPServerSpec, agentID string, targetAgents []string) {
		key := strings.ToLower(spec.Name)
		if isReservedMCPName(spec.Name) || known[key] {
			skipped = append(skipped, spec.Name)
			return
		}
		srv := specToServer(spec)
		if agentID != "" {
			srv.Agents[agentID] = true
		}
		for _, aid := range targetAgents {
			srv.Agents[aid] = true
		}
		if err := s.metrics.UpsertMCPServer(&srv); err != nil {
			skipped = append(skipped, spec.Name)
			return
		}
		newSpec := serverToSpec(srv)
		for _, aid := range targetAgents {
			sp, found, rerr := findAgentMCPByName(aid, srv.Name)
			if rerr != nil {
				continue
			}
			if found && !agent.SpecsEquivalent(sp, newSpec) {
				// Leave conflicting user entry untouched; matrix will surface the conflict for explicit resolution.
				continue
			}
			_ = agent.ApplyMCPServer(aid, newSpec)
		}
		known[key] = true
		imported = append(imported, srv.Name)
	}

	if strings.TrimSpace(req.Text) != "" {
		specs, err := agent.ParseMCPServersText(req.Text)
		if err != nil {
			writeJSONError(w, http.StatusBadRequest, err.Error())
			return
		}
		for _, sp := range specs {
			add(sp, "", validTargetAgents)
		}
	} else {
		ids := agent.SupportedMCPAgents()
		if req.AgentID != "" {
			if !isSupportedMCPAgent(req.AgentID) {
				writeJSONError(w, http.StatusBadRequest, fmt.Sprintf("unsupported agent %q", req.AgentID))
				return
			}
			ids = []string{req.AgentID}
		}
		for _, id := range ids {
			specs, err := agent.ReadAgentMCPServers(id)
			if err != nil {
				continue
			}
			for _, sp := range specs {
				key := strings.ToLower(sp.Name)
				if known[key] {
					// Already imported from another agent in this run: just mark enablement.
					if cur, gerr := s.metrics.GetMCPServer(sp.Name); gerr == nil && cur != nil && contains(imported, cur.Name) {
						cur.Agents[id] = true
						_ = s.metrics.UpsertMCPServer(cur)
						continue
					}
				}
				add(sp, id, nil)
			}
		}
	}
	sort.Strings(imported)
	_ = json.NewEncoder(w).Encode(map[string]interface{}{"ok": true, "imported": imported, "skipped": skipped})
}

func contains(list []string, v string) bool {
	for _, x := range list {
		if x == v {
			return true
		}
	}
	return false
}

// handleAPIMCPLibraryAddHub registers the Lapwing MCP Hub endpoint as a library server in one click.
func (s *Server) handleAPIMCPLibraryAddHub(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	if !requireMethod(w, r, http.MethodPost) || !s.requireMCPMetrics(w) {
		return
	}
	if cur, err := s.metrics.GetMCPServer(hubServerName); err == nil && cur != nil {
		_ = json.NewEncoder(w).Encode(map[string]interface{}{"ok": true, "name": cur.Name, "existed": true})
		return
	}
	srv := model.MCPServer{
		Name: hubServerName, Transport: model.MCPTransportHTTP, URL: s.canonicalMCPHubEndpoint(),
		Description: "Lapwing MCP Hub (find_tools / call_tool across your MCP servers)",
		HubEnabled:  false, Agents: map[string]bool{},
	}
	if cfg := s.GetConfig(); cfg != nil && strings.TrimSpace(cfg.APIKey) != "" {
		srv.Headers = map[string]string{"Authorization": "Bearer " + strings.TrimSpace(cfg.APIKey)}
	}
	if err := s.metrics.UpsertMCPServer(&srv); err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	_ = json.NewEncoder(w).Encode(map[string]interface{}{"ok": true, "name": srv.Name})
}
