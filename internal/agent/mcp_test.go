package agent

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestApplyAndRemoveAgentMCPNonDestructive(t *testing.T) {
	home := t.TempDir()
	dataDir := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("GATEWAY_DATA_DIR", dataDir)
	t.Setenv("CODEX_HOME", filepath.Join(home, ".codex"))
	t.Setenv("CLAUDE_CONFIG_DIR", filepath.Join(home, ".claude"))
	t.Setenv("OPENCODE_CONFIG_DIR", filepath.Join(home, ".config", "opencode"))

	// Validation: unsupported agents & invalid URLs rejected.
	if err := ApplyAgentMCP("cursor", "http://127.0.0.1:8399/mcp", ""); err == nil {
		t.Fatalf("expected unsupported agent rejected")
	}
	if err := RemoveAgentMCP("cursor"); err == nil {
		t.Fatalf("expected unsupported agent removal rejected")
	}
	for _, badURL := range []string{"", "ftp://127.0.0.1/mcp", "javascript:alert(1)"} {
		if err := ApplyAgentMCP("codex", badURL, ""); err == nil {
			t.Fatalf("expected bad URL %q rejected", badURL)
		}
	}

	// Removing when files do not exist is a safe no-op.
	if err := RemoveAgentMCP("codex"); err != nil {
		t.Fatalf("RemoveAgentMCP missing file should succeed: %v", err)
	}

	// Seed Codex config with UTF-8 BOM + comment + existing MCP server.
	codexPath := GetCodexConfigPath()
	_ = os.MkdirAll(filepath.Dir(codexPath), 0700)
	codexOrig := append([]byte{0xEF, 0xBB, 0xBF}, []byte("# user note\nmodel = \"o3\"\n\n[mcp_servers.sqlite]\ncommand = \"npx\"\n")...)
	_ = os.WriteFile(codexPath, codexOrig, 0600)

	if err := ApplyAgentMCP("codex", "http://127.0.0.1:8399/mcp", "gw-key"); err != nil {
		t.Fatalf("ApplyAgentMCP(codex): %v", err)
	}
	// Idempotent re-apply without API key updates URL and removes stale http_headers without duplicating section.
	if err := ApplyAgentMCP("codex", "http://127.0.0.1:9000/mcp", ""); err != nil {
		t.Fatalf("ApplyAgentMCP(codex) second pass: %v", err)
	}
	afterCodex, _ := os.ReadFile(codexPath)
	if !bytes.HasPrefix(afterCodex, []byte{0xEF, 0xBB, 0xBF}) {
		t.Fatalf("UTF-8 BOM was dropped from Codex config")
	}
	sCodex := string(afterCodex)
	if strings.Count(sCodex, "[mcp_servers.lapwing]") != 1 {
		t.Fatalf("expected single [mcp_servers.lapwing] section:\n%s", sCodex)
	}
	if strings.Contains(sCodex, "http_headers") || !strings.Contains(sCodex, "127.0.0.1:9000/mcp") {
		t.Fatalf("expected updated URL and stale http_headers removed:\n%s", sCodex)
	}
	if !strings.Contains(sCodex, "# user note") || !strings.Contains(sCodex, "[mcp_servers.sqlite]") {
		t.Fatalf("Codex patch lost existing content:\n%s", sCodex)
	}
	// Original backup archived under ~/.lapwing/mcp_backups/codex.orig.
	if _, err := os.Stat(filepath.Join(dataDir, "mcp_backups", "codex.orig")); err != nil {
		t.Fatalf("expected first-write backup created: %v", err)
	}

	statuses := ListMCPStatuses()
	foundCodex := false
	for _, st := range statuses {
		if st.ID == "codex" && st.Configured && st.URL == "http://127.0.0.1:9000/mcp" {
			foundCodex = true
		}
	}
	if !foundCodex {
		t.Fatalf("ListMCPStatuses did not reflect configured Codex: %+v", statuses)
	}

	if err := RemoveAgentMCP("codex"); err != nil {
		t.Fatalf("RemoveAgentMCP(codex): %v", err)
	}
	removedCodex, _ := os.ReadFile(codexPath)
	if strings.Contains(string(removedCodex), "mcp_servers.lapwing") || !strings.Contains(string(removedCodex), "[mcp_servers.sqlite]") {
		t.Fatalf("Codex removal wrong:\n%s", string(removedCodex))
	}

	// Claude Code: preserves existing mcpServers.fs, and removes empty mcpServers parent when lapwing is the sole entry.
	claudePath := getClaudeOnboardingStatePath()
	_ = os.MkdirAll(filepath.Dir(claudePath), 0700)
	_ = os.WriteFile(claudePath, []byte(`{"mcpServers":{"fs":{"command":"npx"}}}`), 0600)
	if err := ApplyAgentMCP("claude", "http://127.0.0.1:8399/mcp", "secret"); err != nil {
		t.Fatalf("ApplyAgentMCP(claude): %v", err)
	}
	afterClaude, _ := os.ReadFile(claudePath)
	if !strings.Contains(string(afterClaude), `"fs"`) || !strings.Contains(string(afterClaude), `"lapwing"`) || !strings.Contains(string(afterClaude), "Bearer secret") {
		t.Fatalf("Claude patch wrong: %s", string(afterClaude))
	}
	if err := RemoveAgentMCP("claude"); err != nil {
		t.Fatalf("RemoveAgentMCP(claude): %v", err)
	}
	removedClaude, _ := os.ReadFile(claudePath)
	if strings.Contains(string(removedClaude), `"lapwing"`) || !strings.Contains(string(removedClaude), `"fs"`) {
		t.Fatalf("Claude remove wrong: %s", string(removedClaude))
	}
	_ = os.WriteFile(claudePath, []byte(`{"theme":"dark"}`), 0600)
	_ = ApplyAgentMCP("claude", "http://127.0.0.1:8399/mcp", "")
	_ = RemoveAgentMCP("claude")
	cleanedClaude, _ := os.ReadFile(claudePath)
	if strings.Contains(string(cleanedClaude), "mcpServers") || !strings.Contains(string(cleanedClaude), `"theme"`) {
		t.Fatalf("expected empty mcpServers cleaned up: %s", string(cleanedClaude))
	}

	// OpenCode JSONC config with comment + trailing comma + existing mcp.fetch.
	ocPath := filepath.Join(home, ".config", "opencode", "opencode.jsonc")
	_ = os.MkdirAll(filepath.Dir(ocPath), 0700)
	_ = os.WriteFile(ocPath, []byte("{\n  // user comment\n  \"mcp\": { \"fetch\": { \"type\": \"local\", }, },\n}\n"), 0600)
	if err := ApplyAgentMCP("opencode", "http://127.0.0.1:8399/mcp", ""); err != nil {
		t.Fatalf("ApplyAgentMCP(opencode): %v", err)
	}
	afterOC, _ := os.ReadFile(ocPath)
	if !strings.Contains(string(afterOC), "// user comment") || !strings.Contains(string(afterOC), `"fetch"`) || !strings.Contains(string(afterOC), `"lapwing"`) {
		t.Fatalf("OpenCode patch wrong:\n%s", string(afterOC))
	}
	if err := RemoveAgentMCP("opencode"); err != nil {
		t.Fatalf("RemoveAgentMCP(opencode): %v", err)
	}
	removedOC, _ := os.ReadFile(ocPath)
	if strings.Contains(string(removedOC), `"lapwing"`) || !strings.Contains(string(removedOC), `"fetch"`) {
		t.Fatalf("OpenCode remove wrong:\n%s", string(removedOC))
	}

	// Fail closed on malformed TOML and malformed JSONC.
	_ = os.WriteFile(codexPath, []byte("model = [unclosed"), 0600)
	if err := ApplyAgentMCP("codex", "http://127.0.0.1:8399/mcp", ""); err == nil {
		t.Fatalf("expected malformed TOML to fail closed")
	}
	stillBad, _ := os.ReadFile(codexPath)
	if string(stillBad) != "model = [unclosed" {
		t.Fatalf("malformed TOML was mutated: %q", string(stillBad))
	}

	_ = os.WriteFile(claudePath, []byte("{not-json"), 0600)
	if err := ApplyAgentMCP("claude", "http://127.0.0.1:8399/mcp", ""); err == nil {
		t.Fatalf("expected malformed JSON to fail closed")
	}
	stillBadJSON, _ := os.ReadFile(claudePath)
	if string(stillBadJSON) != "{not-json" {
		t.Fatalf("malformed JSON was mutated: %q", string(stillBadJSON))
	}
}
