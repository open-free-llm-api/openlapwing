package agent

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/pelletier/go-toml/v2"
)

const lapwingMCPServerName = "lapwing"

// MCPAgentStatus summarizes whether OpenLapwing's built-in MCP server is registered in a supported agent.
type MCPAgentStatus struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	ConfigPath string `json:"config_path"`
	Supported  bool   `json:"supported"`
	Configured bool   `json:"configured"`
	Detected   bool   `json:"detected"`
	URL        string `json:"url,omitempty"`
}

func mcpAgentSupported(agentID string) bool {
	switch normalizeAgentID(agentID) {
	case "codex", "claude", "opencode", "agy", "pi", "openclaw", "hermes":
		return true
	default:
		return false
	}
}

func mcpConfigPathFor(agentID string) string {
	switch normalizeAgentID(agentID) {
	case "codex":
		return GetCodexConfigPath()
	case "claude":
		return getClaudeOnboardingStatePath()
	case "opencode":
		return resolveOpenCodeActiveTargetPath()
	case "agy":
		return filepath.Join(getHomeDir(), ".gemini", "config", "mcp_config.json")
	case "pi":
		return filepath.Join(GetPiAgentDir(), "mcp.json")
	case "openclaw":
		return GetOpenClawConfigPath()
	case "hermes":
		return GetHermesConfigPath()
	default:
		return ""
	}
}

func mcpAgentDisplayName(agentID string) string {
	switch normalizeAgentID(agentID) {
	case "codex":
		return "Codex"
	case "claude":
		return "Claude Code"
	case "opencode":
		return "OpenCode"
	case "agy":
		return "Antigravity CLI"
	case "pi":
		return "Pi"
	case "openclaw":
		return "OpenClaw"
	case "hermes":
		return "Hermes"
	default:
		return agentID
	}
}

// ListMCPStatuses inspects supported agent config files without modifying them.
func ListMCPStatuses() []MCPAgentStatus {
	agentMu.Lock()
	defer agentMu.Unlock()

	ids := SupportedMCPAgents()
	out := make([]MCPAgentStatus, 0, len(ids))
	for _, id := range ids {
		st := MCPAgentStatus{
			ID:         id,
			Name:       mcpAgentDisplayName(id),
			ConfigPath: mcpConfigPathFor(id),
			Supported:  true,
			Detected:   MCPAgentDetected(id),
		}
		if raw, err := os.ReadFile(st.ConfigPath); err == nil {
			configured, urlStr := inspectAgentMCP(id, raw)
			st.Configured = configured
			st.URL = urlStr
		}
		out = append(out, st)
	}
	return out
}

func inspectAgentMCP(agentID string, raw []byte) (bool, string) {
	body, _ := splitUTF8BOM(raw)
	if len(bytes.TrimSpace(body)) == 0 {
		return false, ""
	}
	if id := normalizeAgentID(agentID); !isLegacyMCPAgent(id) {
		specs, err := specsFromAgentConfig(id, body)
		if err != nil {
			return false, ""
		}
		for _, sp := range specs {
			if sp.Name == lapwingMCPServerName {
				return true, sp.URL
			}
		}
		return false, ""
	}
	switch normalizeAgentID(agentID) {
	case "codex":
		var parsed map[string]interface{}
		if toml.Unmarshal(body, &parsed) != nil || parsed == nil {
			return false, ""
		}
		servers, ok := parsed["mcp_servers"].(map[string]interface{})
		if !ok {
			return false, ""
		}
		entry, ok := servers[lapwingMCPServerName].(map[string]interface{})
		if !ok {
			return false, ""
		}
		urlStr, _ := entry["url"].(string)
		return true, strings.TrimSpace(urlStr)

	case "claude":
		var parsed map[string]interface{}
		if unmarshalJSONC(body, &parsed) != nil || parsed == nil {
			return false, ""
		}
		servers, ok := parsed["mcpServers"].(map[string]interface{})
		if !ok {
			return false, ""
		}
		entry, ok := servers[lapwingMCPServerName].(map[string]interface{})
		if !ok {
			return false, ""
		}
		urlStr, _ := entry["url"].(string)
		return true, strings.TrimSpace(urlStr)

	case "opencode":
		var parsed map[string]interface{}
		if unmarshalJSONC(body, &parsed) != nil || parsed == nil {
			return false, ""
		}
		servers, ok := parsed["mcp"].(map[string]interface{})
		if !ok {
			return false, ""
		}
		entry, ok := servers[lapwingMCPServerName].(map[string]interface{})
		if !ok {
			return false, ""
		}
		urlStr, _ := entry["url"].(string)
		return true, strings.TrimSpace(urlStr)
	}
	return false, ""
}

// ApplyAgentMCP surgically adds or updates only the "lapwing" MCP entry in an agent's config file.
// Fails closed on malformed existing files and preserves all unrelated plugins, hooks, comments, and other MCP servers.
func ApplyAgentMCP(agentID, mcpURL, apiKey string) error {
	id := normalizeAgentID(agentID)
	if !mcpAgentSupported(id) {
		return fmt.Errorf("automatic MCP setup is not supported for agent %q", agentID)
	}
	trimmedURL := strings.TrimSpace(mcpURL)
	if trimmedURL == "" || (!strings.HasPrefix(trimmedURL, "http://") && !strings.HasPrefix(trimmedURL, "https://")) {
		return errors.New("MCP URL must be a valid http:// or https:// endpoint")
	}
	if !isLegacyMCPAgent(id) {
		spec := MCPServerSpec{Name: lapwingMCPServerName, Transport: "http", URL: trimmedURL}
		if key := strings.TrimSpace(apiKey); key != "" {
			spec.Headers = map[string]string{"Authorization": "Bearer " + key}
		}
		return ApplyMCPServer(id, spec)
	}

	agentMu.Lock()
	defer agentMu.Unlock()

	targetPath := resolveWritableTargetPath(mcpConfigPathFor(id))
	var raw []byte
	var hasBOM bool
	existed := false
	if data, err := os.ReadFile(targetPath); err == nil {
		existed = true
		raw, hasBOM = splitUTF8BOM(data)
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}

	var updated []byte
	var err error
	switch id {
	case "codex":
		updated, err = patchCodexMCP(raw, existed, trimmedURL, strings.TrimSpace(apiKey))
	case "claude":
		updated, err = patchJSONCMCP(raw, existed, []string{"mcpServers", lapwingMCPServerName}, map[string]interface{}{
			"type": "http",
			"url":  trimmedURL,
		}, strings.TrimSpace(apiKey))
	case "opencode":
		updated, err = patchJSONCMCP(raw, existed, []string{"mcp", lapwingMCPServerName}, map[string]interface{}{
			"type":    "remote",
			"url":     trimmedURL,
			"enabled": true,
		}, strings.TrimSpace(apiKey))
	}
	if err != nil {
		return err
	}

	// Archive untouched original on first MCP write under ~/.lapwing/mcp_backups/ to avoid colliding with gateway takeover backups.
	if existed {
		if err := archiveMCPConfigFirstWrite(id, raw, hasBOM); err != nil {
			return fmt.Errorf("failed to archive original %s MCP config before write: %w", id, err)
		}
	}

	finalData := updated
	if hasBOM {
		finalData = append(append([]byte{}, utf8BOM...), updated...)
	}
	if err := os.MkdirAll(filepath.Dir(targetPath), 0700); err != nil {
		return err
	}
	return writeFileAtomic(targetPath, finalData, 0600)
}

// RemoveAgentMCP surgically deletes only the "lapwing" MCP entry, leaving all other user MCP servers untouched.
func RemoveAgentMCP(agentID string) error {
	id := normalizeAgentID(agentID)
	if !mcpAgentSupported(id) {
		return fmt.Errorf("automatic MCP setup is not supported for agent %q", agentID)
	}
	if !isLegacyMCPAgent(id) {
		return RemoveMCPServerByName(id, lapwingMCPServerName)
	}

	agentMu.Lock()
	defer agentMu.Unlock()

	targetPath := resolveWritableTargetPath(mcpConfigPathFor(id))
	data, err := os.ReadFile(targetPath)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	raw, hasBOM := splitUTF8BOM(data)

	var updated []byte
	switch id {
	case "codex":
		if len(bytes.TrimSpace(raw)) == 0 {
			return nil
		}
		var parsed map[string]interface{}
		if err := toml.Unmarshal(raw, &parsed); err != nil {
			return fmt.Errorf("refusing to modify malformed Codex TOML: %w", err)
		}
		updated = []byte(replaceTomlSection(string(raw), "[mcp_servers."+lapwingMCPServerName+"]", ""))
		// Also clean up optional headers subtable if present.
		updated = []byte(replaceTomlSection(string(updated), "[mcp_servers."+lapwingMCPServerName+".http_headers]", ""))
		var check map[string]interface{}
		if err := toml.Unmarshal(updated, &check); err != nil {
			return fmt.Errorf("aborted MCP removal due to invalid resulting TOML: %w", err)
		}
	case "claude":
		updated, err = deleteJSONCMCP(raw, "mcpServers", lapwingMCPServerName)
		if err != nil {
			return err
		}
	case "opencode":
		updated, err = deleteJSONCMCP(raw, "mcp", lapwingMCPServerName)
		if err != nil {
			return err
		}
	}

	if err := archiveMCPConfigFirstWrite(id, raw, hasBOM); err != nil {
		return fmt.Errorf("failed to archive original %s MCP config before removal: %w", id, err)
	}
	finalData := updated
	if hasBOM {
		finalData = append(append([]byte{}, utf8BOM...), updated...)
	}
	return writeFileAtomic(targetPath, finalData, 0600)
}

func archiveMCPConfigFirstWrite(id string, raw []byte, hasBOM bool) error {
	backupDir := filepath.Join(getGatewayPrivateDir(), "mcp_backups")
	if err := os.MkdirAll(backupDir, 0700); err != nil {
		return err
	}
	bakPath := filepath.Join(backupDir, id+".orig")
	if _, statErr := os.Stat(bakPath); errors.Is(statErr, os.ErrNotExist) {
		origToSave := raw
		if hasBOM {
			origToSave = append(append([]byte{}, utf8BOM...), raw...)
		}
		return writeFileAtomic(bakPath, origToSave, 0600)
	}
	return nil
}

func patchCodexMCP(raw []byte, existed bool, mcpURL, apiKey string) ([]byte, error) {
	content := string(raw)
	if existed && len(bytes.TrimSpace(raw)) > 0 {
		var parsed map[string]interface{}
		if err := toml.Unmarshal(raw, &parsed); err != nil {
			return nil, fmt.Errorf("refusing to modify malformed Codex config.toml: %w", err)
		}
	}
	// Quote strings safely for TOML.
	quotedURL, _ := json.Marshal(mcpURL)
	var sec strings.Builder
	sec.WriteString("[mcp_servers." + lapwingMCPServerName + "]\n")
	sec.WriteString("url = " + string(quotedURL) + "\n")
	// Delete any prior [mcp_servers.lapwing] and all subtables (.env, .http_headers) cleanly first.
	content = replaceTomlSection(content, "[mcp_servers."+lapwingMCPServerName+"]", "")
	updated := replaceTomlSection(content, "[mcp_servers."+lapwingMCPServerName+"]", sec.String())
	if apiKey != "" {
		quotedAuth, _ := json.Marshal("Bearer " + apiKey)
		hdrSec := "[mcp_servers." + lapwingMCPServerName + ".http_headers]\nAuthorization = " + string(quotedAuth) + "\n"
		updated = replaceTomlSection(updated, "[mcp_servers."+lapwingMCPServerName+".http_headers]", hdrSec)
	}
	var check map[string]interface{}
	if err := toml.Unmarshal([]byte(updated), &check); err != nil {
		return nil, fmt.Errorf("aborted Codex MCP patch due to invalid TOML: %w", err)
	}
	return []byte(updated), nil
}

func patchJSONCMCP(raw []byte, existed bool, path []string, entry map[string]interface{}, apiKey string) ([]byte, error) {
	if apiKey != "" {
		entry["headers"] = map[string]string{
			"Authorization": "Bearer " + apiKey,
		}
	}
	var base []byte
	if !existed || len(bytes.TrimSpace(raw)) == 0 {
		base = []byte("{}\n")
	} else {
		var parsed map[string]interface{}
		if err := unmarshalJSONC(raw, &parsed); err != nil || parsed == nil {
			return nil, fmt.Errorf("refusing to modify malformed JSON/JSONC config: %w", err)
		}
		base = raw
	}
	updated, err := setJSONCPath(base, entry, path...)
	if err != nil {
		return nil, err
	}
	var verify map[string]interface{}
	if err := unmarshalJSONC(updated, &verify); err != nil {
		return nil, fmt.Errorf("aborted MCP patch due to invalid resulting JSONC: %w", err)
	}
	return updated, nil
}

func deleteJSONCMCP(raw []byte, parentKey, childKey string) ([]byte, error) {
	if len(bytes.TrimSpace(raw)) == 0 {
		return raw, nil
	}
	var parsed map[string]interface{}
	if err := unmarshalJSONC(raw, &parsed); err != nil || parsed == nil {
		return nil, fmt.Errorf("refusing to modify malformed JSON/JSONC config: %w", err)
	}
	updated, err := deleteJSONCPath(raw, parentKey, childKey)
	if err != nil {
		return nil, err
	}
	if isJSONObjectEmpty(updated, parentKey) {
		if cleaned, dErr := deleteJSONCPath(updated, parentKey); dErr == nil {
			updated = cleaned
		}
	}
	return updated, nil
}
