package agent

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func isolateMCPEnv(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("CODEX_HOME", filepath.Join(home, ".codex"))
	t.Setenv("CLAUDE_CONFIG_DIR", filepath.Join(home, ".claude"))
	t.Setenv("OPENCODE_CONFIG_DIR", filepath.Join(home, ".config", "opencode"))
	t.Setenv("PI_CODING_AGENT_DIR", filepath.Join(home, ".pi", "agent"))
	t.Setenv("HERMES_HOME", filepath.Join(home, ".hermes"))
	t.Setenv("OPENCLAW_CONFIG_PATH", filepath.Join(home, ".openclaw", "openclaw.json"))
	return home
}

func TestApplyReadRemoveMCPServerAllAgents(t *testing.T) {
	home := isolateMCPEnv(t)

	// Pre-existing unrelated content must survive.
	codexPath := MCPAgentConfigPath("codex")
	_ = os.MkdirAll(filepath.Dir(codexPath), 0700)
	_ = os.WriteFile(codexPath, []byte("model = \"o3\"\n\n[mcp_servers.keepme]\ncommand = \"keep\"\n"), 0600)
	ocPath := MCPAgentConfigPath("opencode")
	_ = os.MkdirAll(filepath.Dir(ocPath), 0700)
	_ = os.WriteFile(ocPath, []byte("{\n  // user comment\n  \"theme\": \"dark\"\n}\n"), 0600)

	stdio := MCPServerSpec{
		Name: "fs-tools", Transport: "stdio", Command: "npx",
		Args: []string{"-y", "@modelcontextprotocol/server-filesystem", "/tmp"},
		Env:  map[string]string{"TOKEN": "s3cr3t", "weird key": "v"},
	}
	httpSpec := MCPServerSpec{
		Name: "remote-docs", Transport: "http", URL: "https://mcp.example.com/mcp",
		Headers: map[string]string{"Authorization": "Bearer abc"},
	}

	for _, id := range SupportedMCPAgents() {
		if id == "claude" {
			_ = os.MkdirAll(home, 0700)
		}
		for _, spec := range []MCPServerSpec{stdio, httpSpec} {
			if err := ApplyMCPServer(id, spec); err != nil {
				t.Fatalf("ApplyMCPServer(%s,%s): %v", id, spec.Name, err)
			}
			// Idempotent re-apply.
			if err := ApplyMCPServer(id, spec); err != nil {
				t.Fatalf("re-apply(%s,%s): %v", id, spec.Name, err)
			}
		}
		specs, err := ReadAgentMCPServers(id)
		if err != nil {
			t.Fatalf("ReadAgentMCPServers(%s): %v", id, err)
		}
		got := map[string]MCPServerSpec{}
		for _, sp := range specs {
			got[sp.Name] = sp
		}
		if !SpecsEquivalent(got["fs-tools"], stdio) || !SpecsEquivalent(got["remote-docs"], httpSpec) {
			t.Fatalf("%s round-trip mismatch: %+v", id, got)
		}
		if got["fs-tools"].Env["TOKEN"] != "s3cr3t" {
			t.Fatalf("%s env not round-tripped: %+v", id, got["fs-tools"].Env)
		}
		if got["remote-docs"].Headers["Authorization"] != "Bearer abc" {
			t.Fatalf("%s headers not round-tripped: %+v", id, got["remote-docs"].Headers)
		}
	}

	codexRaw, _ := os.ReadFile(codexPath)
	if !strings.Contains(string(codexRaw), `model = "o3"`) || !strings.Contains(string(codexRaw), "[mcp_servers.keepme]") {
		t.Fatalf("unrelated Codex content lost:\n%s", codexRaw)
	}
	ocRaw, _ := os.ReadFile(ocPath)
	if !strings.Contains(string(ocRaw), "// user comment") || !strings.Contains(string(ocRaw), `"theme"`) {
		t.Fatalf("OpenCode comment/field lost:\n%s", ocRaw)
	}
	if _, err := os.Stat(filepath.Join(getGatewayPrivateDir(), "mcp_backups", "codex.orig")); err != nil {
		t.Fatalf("expected first-write backup for codex: %v", err)
	}

	for _, id := range SupportedMCPAgents() {
		if err := RemoveMCPServerByName(id, "fs-tools"); err != nil {
			t.Fatalf("RemoveMCPServerByName(%s): %v", id, err)
		}
		specs, _ := ReadAgentMCPServers(id)
		names := []string{}
		for _, sp := range specs {
			names = append(names, sp.Name)
		}
		joined := strings.Join(names, ",")
		if strings.Contains(joined, "fs-tools") || !strings.Contains(joined, "remote-docs") {
			t.Fatalf("%s after remove = %v", id, names)
		}
		// Removing a missing server is a no-op.
		if err := RemoveMCPServerByName(id, "does-not-exist"); err != nil {
			t.Fatalf("remove missing (%s): %v", id, err)
		}
	}
	codexRaw, _ = os.ReadFile(codexPath)
	if !strings.Contains(string(codexRaw), "[mcp_servers.keepme]") {
		t.Fatalf("keepme lost after removal:\n%s", codexRaw)
	}
}

func TestMCPServerSyncFailClosedAndValidation(t *testing.T) {
	isolateMCPEnv(t)

	codexPath := MCPAgentConfigPath("codex")
	_ = os.MkdirAll(filepath.Dir(codexPath), 0700)
	bad := "model = [\n"
	_ = os.WriteFile(codexPath, []byte(bad), 0600)
	ok := MCPServerSpec{Name: "a", Transport: "stdio", Command: "x"}
	if err := ApplyMCPServer("codex", ok); err == nil {
		t.Fatalf("expected malformed Codex config to fail closed")
	}
	if err := RemoveMCPServerByName("codex", "a"); err == nil {
		t.Fatalf("expected malformed Codex config removal to fail closed")
	}
	if raw, _ := os.ReadFile(codexPath); string(raw) != bad {
		t.Fatalf("malformed Codex file was modified: %q", raw)
	}

	ocPath := MCPAgentConfigPath("opencode")
	_ = os.MkdirAll(filepath.Dir(ocPath), 0700)
	_ = os.WriteFile(ocPath, []byte("{ not json"), 0600)
	if err := ApplyMCPServer("opencode", ok); err == nil {
		t.Fatalf("expected malformed OpenCode config to fail closed")
	}
	if _, err := ReadAgentMCPServers("opencode"); err == nil {
		t.Fatalf("expected read error on malformed OpenCode config")
	}

	cases := []MCPServerSpec{
		{Name: "bad name!", Transport: "stdio", Command: "x"},
		{Name: "nocmd", Transport: "stdio"},
		{Name: "badurl", Transport: "http", URL: "ftp://x"},
		{Name: "weird", Transport: "carrier-pigeon", Command: "x"},
	}
	for _, c := range cases {
		if err := ApplyMCPServer("claude", c); err == nil {
			t.Errorf("expected validation error for %+v", c)
		}
	}
	if err := ApplyMCPServer("cursor", ok); err == nil {
		t.Fatalf("expected unsupported agent error")
	}
	if err := RemoveMCPServerByName("cursor", "a"); err == nil {
		t.Fatalf("expected unsupported agent error on remove")
	}
	if err := RemoveMCPServerByName("claude", "bad name"); err == nil {
		t.Fatalf("expected invalid name error on remove")
	}
	if _, err := ReadAgentMCPServers("cursor"); err == nil {
		t.Fatalf("expected unsupported agent error on read")
	}
	if name := MCPAgentDisplayName("claude"); name != "Claude Code" {
		t.Fatalf("display name = %q", name)
	}
}

func TestParseMCPServersTextFormats(t *testing.T) {
	claudeJSON := `{"mcpServers":{"fs":{"command":"npx","args":["-y","pkg"],"env":{"A":"1"}},"web":{"type":"http","url":"https://x.example/mcp","headers":{"Authorization":"Bearer t"}}}}`
	specs, err := ParseMCPServersText(claudeJSON)
	if err != nil || len(specs) != 2 {
		t.Fatalf("claude JSON parse: %+v %v", specs, err)
	}
	if specs[0].Name != "fs" || specs[0].Transport != "stdio" || specs[0].Args[1] != "pkg" || specs[0].Env["A"] != "1" {
		t.Fatalf("unexpected stdio spec: %+v", specs[0])
	}
	if specs[1].Transport != "http" || specs[1].Headers["Authorization"] != "Bearer t" {
		t.Fatalf("unexpected http spec: %+v", specs[1])
	}

	oc := `{"mcp":{"loc":{"type":"local","command":["node","srv.js","--x"],"environment":{"K":"v"}},"rem":{"type":"remote","url":"https://r.example/mcp"}}}`
	specs, err = ParseMCPServersText(oc)
	if err != nil || len(specs) != 2 {
		t.Fatalf("opencode parse: %+v %v", specs, err)
	}
	for _, sp := range specs {
		if sp.Name == "loc" && (sp.Command != "node" || len(sp.Args) != 2 || sp.Env["K"] != "v") {
			t.Fatalf("opencode local mismatch: %+v", sp)
		}
	}

	bare := `{"solo":{"command":"uvx","args":["tool"]}}`
	if specs, err = ParseMCPServersText(bare); err != nil || len(specs) != 1 || specs[0].Name != "solo" {
		t.Fatalf("bare map parse: %+v %v", specs, err)
	}

	toml := "[mcp_servers.cx]\ncommand = \"bin\"\nargs = [\"a\"]\n\n[mcp_servers.cx.env]\nX = \"y\"\n\n[mcp_servers.hx]\nurl = \"https://h.example/mcp\"\n\n[mcp_servers.hx.http_headers]\nAuthorization = \"Bearer z\"\n"
	specs, err = ParseMCPServersText(toml)
	if err != nil || len(specs) != 2 {
		t.Fatalf("toml parse: %+v %v", specs, err)
	}
	for _, sp := range specs {
		if sp.Name == "hx" && sp.Headers["Authorization"] != "Bearer z" {
			t.Fatalf("toml headers mismatch: %+v", sp)
		}
		if sp.Name == "cx" && sp.Env["X"] != "y" {
			t.Fatalf("toml env mismatch: %+v", sp)
		}
	}

	for _, bad := range []string{"", "   ", "{broken", `{"mcpServers":{}}x`, `{"unrelated": 1}`, "just text", "[other]\nx=1\n"} {
		if _, err := ParseMCPServersText(bad); err == nil {
			t.Errorf("expected parse error for %q", bad)
		}
	}
}

func TestSpecsEquivalent(t *testing.T) {
	a := MCPServerSpec{Transport: "stdio", Command: "x", Args: []string{"1", "2"}}
	if !SpecsEquivalent(a, MCPServerSpec{Transport: "stdio", Command: "x", Args: []string{"1", "2"}}) {
		t.Fatalf("identical specs should be equivalent")
	}
	for _, b := range []MCPServerSpec{
		{Transport: "http", URL: "https://a"},
		{Transport: "stdio", Command: "y", Args: []string{"1", "2"}},
		{Transport: "stdio", Command: "x", Args: []string{"1"}},
		{Transport: "stdio", Command: "x", Args: []string{"1", "3"}},
	} {
		if SpecsEquivalent(a, b) {
			t.Errorf("expected non-equivalent: %+v", b)
		}
	}
	if !SpecsEquivalent(MCPServerSpec{Transport: "http", URL: " https://a "}, MCPServerSpec{Transport: "http", URL: "https://a"}) {
		t.Fatalf("http specs should compare trimmed URLs")
	}
	if SpecsEquivalent(
		MCPServerSpec{Transport: "http", URL: "https://a", Headers: map[string]string{"Authorization": "Bearer 1"}},
		MCPServerSpec{Transport: "http", URL: "https://a"},
	) {
		t.Fatalf("http specs with different headers must not be equivalent")
	}
	if SpecsEquivalent(
		MCPServerSpec{Transport: "stdio", Command: "x", Env: map[string]string{"A": "1"}},
		MCPServerSpec{Transport: "stdio", Command: "x", Env: map[string]string{"A": "2"}},
	) {
		t.Fatalf("stdio specs with different env must not be equivalent")
	}
	if !SpecsEquivalent(
		MCPServerSpec{Transport: "http", URL: "https://a", Headers: map[string]string{}},
		MCPServerSpec{Transport: "http", URL: "https://a"},
	) {
		t.Fatalf("empty map and nil map should be equivalent")
	}
}

func TestCodexQuotedTableHeaderAndClaudeDetected(t *testing.T) {
	home := isolateMCPEnv(t)
	// Without ~/.claude or ~/.claude.json, claude must NOT be considered detected (even though $HOME exists).
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	if MCPAgentDetected("claude") {
		t.Fatalf("claude must not be detected solely because $HOME exists")
	}
	_ = os.MkdirAll(filepath.Join(home, ".claude"), 0o700)
	if !MCPAgentDetected("claude") {
		t.Fatalf("claude should be detected once ~/.claude exists")
	}

	// Codex TOML with quoted table header [mcp_servers."computer-use"] and subtable must update & remove cleanly.
	codexPath := MCPAgentConfigPath("codex")
	_ = os.MkdirAll(filepath.Dir(codexPath), 0o700)
	initial := "model = \"o3\"\n\n[mcp_servers.\"computer-use\"]\ncommand = \"old-bin\"\n\n[mcp_servers.\"computer-use\".env]\nOLD = \"1\"\n"
	_ = os.WriteFile(codexPath, []byte(initial), 0o600)

	updatedSpec := MCPServerSpec{Name: "computer-use", Transport: "stdio", Command: "new-bin", Env: map[string]string{"NEW": "2"}}
	if err := ApplyMCPServer("codex", updatedSpec); err != nil {
		t.Fatalf("ApplyMCPServer on quoted Codex table: %v", err)
	}
	specs, err := ReadAgentMCPServers("codex")
	if err != nil || len(specs) != 1 || specs[0].Command != "new-bin" || specs[0].Env["NEW"] != "2" || specs[0].Env["OLD"] != "" {
		t.Fatalf("unexpected specs after quoted update: %v %+v", err, specs)
	}
	if err := RemoveMCPServerByName("codex", "computer-use"); err != nil {
		t.Fatalf("RemoveMCPServerByName: %v", err)
	}
	if specs, _ := ReadAgentMCPServers("codex"); len(specs) != 0 {
		t.Fatalf("expected empty codex after remove: %+v", specs)
	}
}

func TestParseMCPServersTextCLICommands(t *testing.T) {
	// 1. npx command
	specs, err := ParseMCPServersText(`npx -y @modelcontextprotocol/server-filesystem /tmp/work`)
	if err != nil || len(specs) != 1 || specs[0].Transport != "stdio" || specs[0].Command != "npx" || specs[0].Name != "filesystem" {
		t.Fatalf("npx parse failed: specs=%+v err=%v", specs, err)
	}

	// 2. uvx command
	specs, err = ParseMCPServersText(`uvx mcp-server-fetch`)
	if err != nil || len(specs) != 1 || specs[0].Command != "uvx" || specs[0].Name != "fetch" {
		t.Fatalf("uvx parse failed: specs=%+v err=%v", specs, err)
	}

	// 3. claude mcp add HTTP with headers & line continuation
	claudeHTTP := "claude mcp add --transport http \\\n  sentry https://mcp.sentry.dev/mcp \\\n  --header \"Authorization: Bearer tok123\""
	specs, err = ParseMCPServersText(claudeHTTP)
	if err != nil || len(specs) != 1 || specs[0].Name != "sentry" || specs[0].Transport != "http" || specs[0].URL != "https://mcp.sentry.dev/mcp" || specs[0].Headers["Authorization"] != "Bearer tok123" {
		t.Fatalf("claude http parse failed: specs=%+v err=%v", specs, err)
	}

	// 4. claude mcp add stdio with -e env var and -- separator
	specs, err = ParseMCPServersText(`claude mcp add myfs -e API_KEY=secret -- npx -y @modelcontextprotocol/server-filesystem /tmp`)
	if err != nil || len(specs) != 1 || specs[0].Name != "myfs" || specs[0].Command != "npx" || specs[0].Env["API_KEY"] != "secret" {
		t.Fatalf("claude stdio parse failed: specs=%+v err=%v", specs, err)
	}

	// 5. codex mcp add
	specs, err = ParseMCPServersText(`codex mcp add context7 -- npx -y @upstash/context7-mcp`)
	if err != nil || len(specs) != 1 || specs[0].Name != "context7" || specs[0].Command != "npx" {
		t.Fatalf("codex parse failed: specs=%+v err=%v", specs, err)
	}

	// 6. docker run with -e
	specs, err = ParseMCPServersText(`docker run -i --rm -e PG_URL=postgres://localhost/db mcp/postgres`)
	if err != nil || len(specs) != 1 || specs[0].Command != "docker" || specs[0].Transport != "stdio" {
		t.Fatalf("docker parse failed: specs=%+v err=%v", specs, err)
	}

	// 7. Random non-MCP text must fail
	if _, err := ParseMCPServersText(`hello world not a config`); err == nil {
		t.Fatalf("expected error for unrecognized snippet")
	}
}

func TestSecurityFixesPermissionsHermesFlowAndJSONCFailClosed(t *testing.T) {
	_ = isolateMCPEnv(t)

	// 1. Pre-existing 0644 Claude config must be tightened to 0600 on MCP write.
	claudePath := MCPAgentConfigPath("claude")
	_ = os.MkdirAll(filepath.Dir(claudePath), 0o700)
	if err := os.WriteFile(claudePath, []byte(`{"mcpServers":{}}`), 0o644); err != nil {
		t.Fatalf("seed claude.json: %v", err)
	}
	if err := ApplyMCPServer("claude", MCPServerSpec{
		Name: "secret-mcp", Transport: "http", URL: "https://example.com/mcp",
		Headers: map[string]string{"Authorization": "Bearer secret-tok"},
	}); err != nil {
		t.Fatalf("ApplyMCPServer claude: %v", err)
	}
	st, err := os.Stat(claudePath)
	if err != nil {
		t.Fatalf("stat claude.json: %v", err)
	}
	if st.Mode().Perm()&0o077 != 0 {
		t.Fatalf("claude.json permissions not tightened to 0600: got %o", st.Mode().Perm())
	}

	// 2. Hermes inline flow-mapping must be parsed so conflict detection sees it.
	hermesPath := MCPAgentConfigPath("hermes")
	_ = os.MkdirAll(filepath.Dir(hermesPath), 0o700)
	hermesYAML := "mcp_servers:\n  github: { command: npx, args: [\"-y\", \"@modelcontextprotocol/server-github\"] }\n"
	if err := os.WriteFile(hermesPath, []byte(hermesYAML), 0o600); err != nil {
		t.Fatalf("seed hermes config: %v", err)
	}
	hSpecs, err := ReadAgentMCPServers("hermes")
	if err != nil || len(hSpecs) != 1 || hSpecs[0].Name != "github" || hSpecs[0].Command != "npx" || len(hSpecs[0].Args) != 2 {
		t.Fatalf("expected Hermes inline flow mapping parsed, got specs=%+v err=%v", hSpecs, err)
	}

	// 3. setJSONCPath must fail closed when mcpServers is a non-object (e.g. array) instead of clobbering it.
	if _, err := setJSONCPath([]byte(`{"mcpServers": ["keep-me"]}`), map[string]interface{}{"url": "https://x"}, "mcpServers", "demo"); err == nil {
		t.Fatalf("expected setJSONCPath to fail closed on non-object parent")
	}
}
