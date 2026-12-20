package agent

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"github.com/pelletier/go-toml/v2"
)

// MCPServerSpec is the agent-neutral description of an MCP server that can be written into
// Codex (TOML), Claude Code / OpenCode / Antigravity CLI / Pi / OpenClaw (JSON/JSONC) and Hermes (YAML).
type MCPServerSpec struct {
	Name      string            `json:"name"`
	Transport string            `json:"transport"` // stdio | http
	Command   string            `json:"command,omitempty"`
	Args      []string          `json:"args,omitempty"`
	Env       map[string]string `json:"env,omitempty"`
	URL       string            `json:"url,omitempty"`
	Headers   map[string]string `json:"headers,omitempty"`
}

var mcpSpecNameRegex = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{0,63}$`)
var tomlBareKeyRegex = regexp.MustCompile(`^[A-Za-z0-9_-]+$`)

// SupportedMCPAgents lists agent IDs whose MCP config can be managed (display order).
func SupportedMCPAgents() []string {
	return []string{"codex", "claude", "opencode", "agy", "pi", "openclaw", "hermes"}
}

// MCPAgentDisplayName returns the human label of a managed agent.
func MCPAgentDisplayName(agentID string) string { return mcpAgentDisplayName(agentID) }

// MCPAgentConfigPath returns the config file Lapwing reads/writes for an agent's MCP servers.
func MCPAgentConfigPath(agentID string) string { return mcpConfigPathFor(agentID) }

// MCPAgentDetected reports whether the agent looks installed/used on this machine
// (its MCP config file or its own config directory exists — never treating $HOME itself as detected).
func MCPAgentDetected(agentID string) bool {
	id := normalizeAgentID(agentID)
	p := mcpConfigPathFor(id)
	if p == "" {
		return false
	}
	if _, err := os.Stat(p); err == nil {
		return true
	}
	dir := filepath.Dir(p)
	if id == "claude" {
		// ~/.claude.json lives directly under $HOME; check ~/.claude instead of $HOME.
		dir = filepath.Dir(GetClaudeConfigPath())
	}
	if st, err := os.Stat(dir); err == nil && st.IsDir() {
		return true
	}
	return false
}

func isLegacyMCPAgent(id string) bool {
	switch id {
	case "codex", "claude", "opencode":
		return true
	}
	return false
}

// mcpJSONServersPath returns the JSON object path that holds MCP servers for JSON-based agents.
func mcpJSONServersPath(id string) []string {
	switch id {
	case "opencode":
		return []string{"mcp"}
	case "openclaw":
		return []string{"mcp", "servers"}
	default: // claude, agy, pi
		return []string{"mcpServers"}
	}
}

func (s MCPServerSpec) validate() error {
	if !mcpSpecNameRegex.MatchString(s.Name) {
		return fmt.Errorf("invalid MCP server name %q", s.Name)
	}
	switch s.Transport {
	case "stdio":
		if strings.TrimSpace(s.Command) == "" {
			return fmt.Errorf("MCP server %q requires a command", s.Name)
		}
	case "http":
		u := strings.TrimSpace(s.URL)
		if !strings.HasPrefix(u, "http://") && !strings.HasPrefix(u, "https://") {
			return fmt.Errorf("MCP server %q requires an http(s) URL", s.Name)
		}
	default:
		return fmt.Errorf("MCP server %q has unsupported transport %q", s.Name, s.Transport)
	}
	return nil
}

func tomlQuote(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}

func tomlKey(k string) string {
	if tomlBareKeyRegex.MatchString(k) {
		return k
	}
	return tomlQuote(k)
}

func sortedKeys(m map[string]string) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

func renderCodexMCPServer(spec MCPServerSpec) string {
	var sb strings.Builder
	sb.WriteString("[mcp_servers." + spec.Name + "]\n")
	if spec.Transport == "http" {
		sb.WriteString("url = " + tomlQuote(strings.TrimSpace(spec.URL)) + "\n")
	} else {
		sb.WriteString("command = " + tomlQuote(strings.TrimSpace(spec.Command)) + "\n")
		if len(spec.Args) > 0 {
			parts := make([]string, 0, len(spec.Args))
			for _, a := range spec.Args {
				parts = append(parts, tomlQuote(a))
			}
			sb.WriteString("args = [" + strings.Join(parts, ", ") + "]\n")
		}
	}
	if spec.Transport == "stdio" && len(spec.Env) > 0 {
		sb.WriteString("\n[mcp_servers." + spec.Name + ".env]\n")
		for _, k := range sortedKeys(spec.Env) {
			sb.WriteString(tomlKey(k) + " = " + tomlQuote(spec.Env[k]) + "\n")
		}
	}
	if spec.Transport == "http" && len(spec.Headers) > 0 {
		sb.WriteString("\n[mcp_servers." + spec.Name + ".http_headers]\n")
		for _, k := range sortedKeys(spec.Headers) {
			sb.WriteString(tomlKey(k) + " = " + tomlQuote(spec.Headers[k]) + "\n")
		}
	}
	return sb.String()
}

func jsonEntryForAgent(agentID string, spec MCPServerSpec) map[string]interface{} {
	stdio := func() map[string]interface{} {
		entry := map[string]interface{}{"command": strings.TrimSpace(spec.Command)}
		if len(spec.Args) > 0 {
			entry["args"] = spec.Args
		}
		if len(spec.Env) > 0 {
			entry["env"] = spec.Env
		}
		return entry
	}
	withHeaders := func(entry map[string]interface{}) map[string]interface{} {
		if len(spec.Headers) > 0 {
			entry["headers"] = spec.Headers
		}
		return entry
	}
	url := strings.TrimSpace(spec.URL)
	switch normalizeAgentID(agentID) {
	case "claude":
		if spec.Transport == "http" {
			return withHeaders(map[string]interface{}{"type": "http", "url": url})
		}
		e := stdio()
		e["type"] = "stdio"
		return e
	case "agy":
		if spec.Transport == "http" {
			return withHeaders(map[string]interface{}{"serverUrl": url})
		}
		return stdio()
	case "pi":
		if spec.Transport == "http" {
			return withHeaders(map[string]interface{}{"url": url})
		}
		return stdio()
	case "openclaw":
		if spec.Transport == "http" {
			return withHeaders(map[string]interface{}{"url": url, "transport": "streamable-http"})
		}
		return stdio()
	default: // opencode
		if spec.Transport == "http" {
			return withHeaders(map[string]interface{}{"type": "remote", "url": url, "enabled": true})
		}
		cmd := append([]string{strings.TrimSpace(spec.Command)}, spec.Args...)
		entry := map[string]interface{}{"type": "local", "command": cmd, "enabled": true}
		if len(spec.Env) > 0 {
			entry["environment"] = spec.Env
		}
		return entry
	}
}

// mutateAgentMCP applies a surgical edit to an agent's MCP-bearing config file with fail-closed
// parsing, first-write backup under ~/.lapwing/mcp_backups/, BOM preservation and atomic write.
func mutateAgentMCP(id string, mutate func(raw []byte, existed bool) ([]byte, error)) error {
	agentMu.Lock()
	defer agentMu.Unlock()

	targetPath := resolveWritableTargetPath(mcpConfigPathFor(id))
	var raw []byte
	var hasBOM, existed bool
	if data, err := os.ReadFile(targetPath); err == nil {
		existed = true
		raw, hasBOM = splitUTF8BOM(data)
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}

	updated, err := mutate(raw, existed)
	if err != nil {
		return err
	}
	if existed && bytes.Equal(updated, raw) {
		return nil
	}

	if existed {
		if err := archiveMCPConfigFirstWrite(id, raw, hasBOM); err != nil {
			return fmt.Errorf("failed to archive original %s MCP config before write: %w", id, err)
		}
	}

	final := updated
	if hasBOM {
		final = append(append([]byte{}, utf8BOM...), updated...)
	}
	if err := os.MkdirAll(filepath.Dir(targetPath), 0700); err != nil {
		return err
	}
	return writeFileAtomic(targetPath, final, 0600)
}

// ApplyMCPServer adds or replaces one named MCP server in an agent config without touching any other entry.
func ApplyMCPServer(agentID string, spec MCPServerSpec) error {
	id := normalizeAgentID(agentID)
	if !mcpAgentSupported(id) {
		return fmt.Errorf("automatic MCP setup is not supported for agent %q", agentID)
	}
	spec.Name = strings.TrimSpace(spec.Name)
	spec.Transport = strings.ToLower(strings.TrimSpace(spec.Transport))
	if err := spec.validate(); err != nil {
		return err
	}
	return mutateAgentMCP(id, func(raw []byte, existed bool) ([]byte, error) {
		switch id {
		case "codex":
			content := string(raw)
			if existed && len(bytes.TrimSpace(raw)) > 0 {
				var parsed map[string]interface{}
				if err := toml.Unmarshal(raw, &parsed); err != nil {
					return nil, fmt.Errorf("refusing to modify malformed Codex config.toml: %w", err)
				}
			}
			content = replaceTomlSection(content, "[mcp_servers."+spec.Name+"]", "")
			content = strings.TrimRight(content, "\n")
			if content != "" {
				content += "\n\n"
			}
			content += renderCodexMCPServer(spec)
			var check map[string]interface{}
			if err := toml.Unmarshal([]byte(content), &check); err != nil {
				return nil, fmt.Errorf("aborted Codex MCP patch due to invalid TOML: %w", err)
			}
			return []byte(content), nil
		case "hermes":
			return applyHermesMCPYAML(raw, spec)
		default:
			return patchJSONCMCP(raw, existed, append(append([]string{}, mcpJSONServersPath(id)...), spec.Name), jsonEntryForAgent(id, spec), "")
		}
	})
}

// deleteJSONCServer removes parentPath.name and prunes now-empty parent objects (innermost first).
func deleteJSONCServer(raw []byte, parentPath []string, name string) ([]byte, error) {
	if len(bytes.TrimSpace(raw)) == 0 {
		return raw, nil
	}
	var parsed map[string]interface{}
	if err := unmarshalJSONC(raw, &parsed); err != nil || parsed == nil {
		return nil, fmt.Errorf("refusing to modify malformed JSON/JSONC config: %v", err)
	}
	full := append(append([]string{}, parentPath...), name)
	updated, err := deleteJSONCPath(raw, full...)
	if err != nil {
		return nil, err
	}
	for depth := len(parentPath); depth >= 1; depth-- {
		p := parentPath[:depth]
		if isJSONObjectEmpty(updated, p...) {
			if cleaned, dErr := deleteJSONCPath(updated, p...); dErr == nil {
				updated = cleaned
			}
		} else {
			break
		}
	}
	return updated, nil
}

// RemoveMCPServerByName deletes only the named MCP server from an agent config.
func RemoveMCPServerByName(agentID, name string) error {
	id := normalizeAgentID(agentID)
	if !mcpAgentSupported(id) {
		return fmt.Errorf("automatic MCP setup is not supported for agent %q", agentID)
	}
	name = strings.TrimSpace(name)
	if !mcpSpecNameRegex.MatchString(name) {
		return fmt.Errorf("invalid MCP server name %q", name)
	}
	targetPath := resolveWritableTargetPath(mcpConfigPathFor(id))
	if _, err := os.Stat(targetPath); errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return mutateAgentMCP(id, func(raw []byte, existed bool) ([]byte, error) {
		if !existed || len(bytes.TrimSpace(raw)) == 0 {
			return raw, nil
		}
		switch id {
		case "codex":
			var parsed map[string]interface{}
			if err := toml.Unmarshal(raw, &parsed); err != nil {
				return nil, fmt.Errorf("refusing to modify malformed Codex TOML: %w", err)
			}
			updated := replaceTomlSection(string(raw), "[mcp_servers."+name+"]", "")
			var check map[string]interface{}
			if err := toml.Unmarshal([]byte(updated), &check); err != nil {
				return nil, fmt.Errorf("aborted MCP removal due to invalid resulting TOML: %w", err)
			}
			return []byte(updated), nil
		case "hermes":
			return removeHermesMCPYAML(raw, name)
		default:
			return deleteJSONCServer(raw, mcpJSONServersPath(id), name)
		}
	})
}

func toStringMap(v interface{}) map[string]string {
	m, ok := v.(map[string]interface{})
	if !ok || len(m) == 0 {
		return nil
	}
	out := make(map[string]string, len(m))
	for k, val := range m {
		switch tv := val.(type) {
		case string:
			out[k] = tv
		case nil:
		default:
			out[k] = fmt.Sprint(tv)
		}
	}
	return out
}

func toStringSlice(v interface{}) []string {
	arr, ok := v.([]interface{})
	if !ok {
		return nil
	}
	out := make([]string, 0, len(arr))
	for _, it := range arr {
		out = append(out, fmt.Sprint(it))
	}
	return out
}

func firstString(entry map[string]interface{}, keys ...string) string {
	for _, k := range keys {
		if s, ok := entry[k].(string); ok && strings.TrimSpace(s) != "" {
			return strings.TrimSpace(s)
		}
	}
	return ""
}

func specFromGenericEntry(name string, entry map[string]interface{}) (MCPServerSpec, bool) {
	spec := MCPServerSpec{Name: name}
	typ, _ := entry["type"].(string)
	typ = strings.ToLower(typ)
	urlStr := firstString(entry, "url", "serverUrl", "httpUrl")
	switch {
	case typ == "local":
		spec.Transport = "stdio"
		cmd := toStringSlice(entry["command"])
		if len(cmd) == 0 {
			return spec, false
		}
		spec.Command, spec.Args = cmd[0], cmd[1:]
		spec.Env = toStringMap(entry["environment"])
	case urlStr != "" || typ == "http" || typ == "sse" || typ == "remote" || typ == "streamable-http":
		if urlStr == "" {
			return spec, false
		}
		spec.Transport = "http"
		spec.URL = urlStr
		spec.Headers = toStringMap(entry["headers"])
		if spec.Headers == nil {
			spec.Headers = toStringMap(entry["http_headers"])
		}
	default:
		cmd, _ := entry["command"].(string)
		if strings.TrimSpace(cmd) == "" {
			return spec, false
		}
		spec.Transport = "stdio"
		spec.Command = strings.TrimSpace(cmd)
		spec.Args = toStringSlice(entry["args"])
		spec.Env = toStringMap(entry["env"])
	}
	return spec, mcpSpecNameRegex.MatchString(name)
}

func specsFromServersMap(servers map[string]interface{}) []MCPServerSpec {
	names := make([]string, 0, len(servers))
	for n := range servers {
		names = append(names, n)
	}
	sort.Strings(names)
	out := make([]MCPServerSpec, 0, len(names))
	for _, n := range names {
		entry, ok := servers[n].(map[string]interface{})
		if !ok {
			continue
		}
		if spec, ok := specFromGenericEntry(n, entry); ok {
			out = append(out, spec)
		}
	}
	return out
}

func jsonObjectAt(parsed map[string]interface{}, path []string) map[string]interface{} {
	cur := parsed
	for _, key := range path {
		next, ok := cur[key].(map[string]interface{})
		if !ok {
			return nil
		}
		cur = next
	}
	return cur
}

func specsFromAgentConfig(id string, raw []byte) ([]MCPServerSpec, error) {
	body, _ := splitUTF8BOM(raw)
	if len(bytes.TrimSpace(body)) == 0 {
		return nil, nil
	}
	switch id {
	case "codex":
		var parsed map[string]interface{}
		if err := toml.Unmarshal(body, &parsed); err != nil {
			return nil, fmt.Errorf("malformed Codex config.toml: %w", err)
		}
		servers, _ := parsed["mcp_servers"].(map[string]interface{})
		return specsFromServersMap(servers), nil
	case "hermes":
		return parseHermesMCPSpecs(body)
	default:
		var parsed map[string]interface{}
		if err := unmarshalJSONC(body, &parsed); err != nil {
			return nil, fmt.Errorf("malformed %s config: %w", mcpAgentDisplayName(id), err)
		}
		return specsFromServersMap(jsonObjectAt(parsed, mcpJSONServersPath(id))), nil
	}
}

// ReadAgentMCPServers lists every MCP server currently declared in an agent config (read-only).
func ReadAgentMCPServers(agentID string) ([]MCPServerSpec, error) {
	id := normalizeAgentID(agentID)
	if !mcpAgentSupported(id) {
		return nil, fmt.Errorf("automatic MCP setup is not supported for agent %q", agentID)
	}
	agentMu.Lock()
	defer agentMu.Unlock()
	data, err := os.ReadFile(resolveWritableTargetPath(mcpConfigPathFor(id)))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return specsFromAgentConfig(id, data)
}

// ParseMCPServersText parses pasted Claude/Cursor JSON ({"mcpServers":{}}), OpenCode ({"mcp":{}}),
// a bare name->entry JSON object, or Codex TOML ([mcp_servers.name]) into agent-neutral specs.
func ParseMCPServersText(text string) ([]MCPServerSpec, error) {
	trimmed := strings.TrimSpace(text)
	if trimmed == "" {
		return nil, errors.New("empty MCP configuration text")
	}
	if strings.HasPrefix(trimmed, "{") {
		var parsed map[string]interface{}
		if err := unmarshalJSONC([]byte(trimmed), &parsed); err != nil {
			return nil, fmt.Errorf("invalid JSON: %w", err)
		}
		for _, key := range []string{"mcpServers", "mcp", "servers", "mcp_servers"} {
			if servers, ok := parsed[key].(map[string]interface{}); ok {
				return specsFromServersMap(servers), nil
			}
		}
		if specs := specsFromServersMap(parsed); len(specs) > 0 {
			return specs, nil
		}
		return nil, errors.New("no MCP servers found in JSON (expected an mcpServers/mcp object)")
	}
	var parsed map[string]interface{}
	if err := toml.Unmarshal([]byte(trimmed), &parsed); err == nil {
		servers, _ := parsed["mcp_servers"].(map[string]interface{})
		if specs := specsFromServersMap(servers); len(specs) > 0 {
			return specs, nil
		}
	}
	if specs, ok := parseMCPCommandText(trimmed); ok {
		return specs, nil
	}
	return nil, errors.New("unrecognized MCP configuration format (expected JSON, Codex TOML, or an npx/uvx/claude/codex mcp command)")
}

func splitShellWords(line string) []string {
	var out []string
	var cur strings.Builder
	inSingle, inDouble, escaped := false, false, false
	flush := func() {
		if cur.Len() > 0 {
			out = append(out, cur.String())
			cur.Reset()
		}
	}
	for i := 0; i < len(line); i++ {
		ch := line[i]
		switch {
		case escaped:
			cur.WriteByte(ch)
			escaped = false
		case inSingle:
			if ch == '\'' {
				inSingle = false
			} else {
				cur.WriteByte(ch)
			}
		case inDouble:
			if ch == '\\' {
				escaped = true
			} else if ch == '"' {
				inDouble = false
			} else {
				cur.WriteByte(ch)
			}
		case ch == '\\':
			escaped = true
		case ch == '\'':
			inSingle = true
		case ch == '"':
			inDouble = true
		case ch == ' ' || ch == '\t' || ch == '\r' || ch == '\n':
			flush()
		default:
			cur.WriteByte(ch)
		}
	}
	flush()
	return out
}

func inferMCPNameFromArgs(cmd string, args []string) string {
	for _, a := range args {
		if strings.HasPrefix(a, "-") || strings.HasPrefix(a, "/") || strings.Contains(a, "://") {
			continue
		}
		seg := a
		if idx := strings.LastIndexByte(seg, '/'); idx >= 0 {
			seg = seg[idx+1:]
		}
		if at := strings.IndexByte(seg, '@'); at > 0 {
			seg = seg[:at]
		}
		seg = strings.TrimPrefix(seg, "mcp-server-")
		seg = strings.TrimPrefix(seg, "server-")
		seg = strings.TrimSuffix(seg, "-mcp")
		seg = regexp.MustCompile(`[^A-Za-z0-9_-]+`).ReplaceAllString(seg, "-")
		seg = strings.Trim(seg, "-_")
		if len(seg) > 64 {
			seg = seg[:64]
		}
		if mcpSpecNameRegex.MatchString(seg) {
			return strings.ToLower(seg)
		}
	}
	base := regexp.MustCompile(`[^A-Za-z0-9_-]+`).ReplaceAllString(filepath.Base(cmd), "-")
	base = strings.Trim(base, "-_")
	if mcpSpecNameRegex.MatchString(base) {
		return strings.ToLower(base)
	}
	return "mcp-server"
}

// parseMCPCommandText parses pasted CLI commands such as `npx -y @pkg`, `uvx pkg`, `claude mcp add ...`, or `codex mcp add ...`.
func parseMCPCommandText(text string) ([]MCPServerSpec, bool) {
	// Support line continuations (`\` + newline).
	joined := strings.ReplaceAll(text, "\\\r\n", " ")
	joined = strings.ReplaceAll(joined, "\\\n", " ")
	words := splitShellWords(strings.TrimSpace(joined))
	if len(words) < 2 {
		return nil, false
	}
	if words[0] == "$" || words[0] == ">" {
		words = words[1:]
		if len(words) < 2 {
			return nil, false
		}
	}

	// `claude mcp add ...` / `codex mcp add ...`
	if (words[0] == "claude" || words[0] == "codex") && len(words) >= 4 && words[1] == "mcp" && words[2] == "add" {
		rest := words[3:]
		env := map[string]string{}
		headers := map[string]string{}
		transport := ""
		urlFlag := ""
		var pos []string
		var afterDash []string
		for i := 0; i < len(rest); i++ {
			w := rest[i]
			if w == "--" {
				afterDash = rest[i+1:]
				break
			}
			switch {
			case (w == "--transport" || w == "-t") && i+1 < len(rest):
				transport = strings.ToLower(rest[i+1])
				i++
			case (w == "--env" || w == "-e") && i+1 < len(rest):
				if eq := strings.IndexByte(rest[i+1], '='); eq > 0 {
					env[strings.TrimSpace(rest[i+1][:eq])] = rest[i+1][eq+1:]
				}
				i++
			case (w == "--header" || w == "-H") && i+1 < len(rest):
				if col := strings.IndexByte(rest[i+1], ':'); col > 0 {
					headers[strings.TrimSpace(rest[i+1][:col])] = strings.TrimSpace(rest[i+1][col+1:])
				}
				i++
			case w == "--url" && i+1 < len(rest):
				urlFlag = strings.TrimSpace(rest[i+1])
				transport = "http"
				i++
			case (w == "--scope" || w == "-s") && i+1 < len(rest):
				i++
			case strings.HasPrefix(w, "-"):
				continue
			default:
				pos = append(pos, w)
			}
		}
		if len(pos) == 0 {
			return nil, false
		}
		name := pos[0]
		if !mcpSpecNameRegex.MatchString(name) {
			return nil, false
		}
		if urlFlag != "" {
			spec := MCPServerSpec{Name: name, Transport: "http", URL: urlFlag}
			if len(headers) > 0 {
				spec.Headers = headers
			}
			if spec.validate() == nil {
				return []MCPServerSpec{spec}, true
			}
		}
		if len(afterDash) > 0 {
			spec := MCPServerSpec{Name: name, Transport: "stdio", Command: afterDash[0], Args: afterDash[1:]}
			if len(env) > 0 {
				spec.Env = env
			}
			return []MCPServerSpec{spec}, true
		}
		if len(pos) >= 2 && (strings.HasPrefix(pos[1], "http://") || strings.HasPrefix(pos[1], "https://") || transport == "http" || transport == "sse") {
			spec := MCPServerSpec{Name: name, Transport: "http", URL: pos[1]}
			if len(headers) > 0 {
				spec.Headers = headers
			}
			if spec.validate() == nil {
				return []MCPServerSpec{spec}, true
			}
		}
		if len(pos) >= 2 {
			spec := MCPServerSpec{Name: name, Transport: "stdio", Command: pos[1], Args: pos[2:]}
			if len(env) > 0 {
				spec.Env = env
			}
			return []MCPServerSpec{spec}, true
		}
		return nil, false
	}

	// Direct runner commands: npx / uvx / pnpx / bunx / docker / node / python / python3
	switch filepath.Base(words[0]) {
	case "npx", "uvx", "pnpx", "bunx", "docker", "node", "python", "python3":
		spec := MCPServerSpec{
			Name:      inferMCPNameFromArgs(words[0], words[1:]),
			Transport: "stdio",
			Command:   words[0],
			Args:      words[1:],
		}
		return []MCPServerSpec{spec}, true
	}
	return nil, false
}

// SpecsEquivalent reports whether two specs describe the same MCP launch/connection config
// (including auth headers for HTTP and environment variables for stdio).
func SpecsEquivalent(a, b MCPServerSpec) bool {
	if a.Transport != b.Transport {
		return false
	}
	if a.Transport == "http" {
		return strings.TrimSpace(a.URL) == strings.TrimSpace(b.URL) && mapsEqual(a.Headers, b.Headers)
	}
	if strings.TrimSpace(a.Command) != strings.TrimSpace(b.Command) || len(a.Args) != len(b.Args) {
		return false
	}
	for i := range a.Args {
		if a.Args[i] != b.Args[i] {
			return false
		}
	}
	return mapsEqual(a.Env, b.Env)
}
