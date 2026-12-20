package agent

import (
	"os"
	"strings"
	"testing"
)

func TestNewAgentsRoundTripAndPreserve(t *testing.T) {
	isolateMCPEnv(t)
	spec := MCPServerSpec{Name: "docs", Transport: "http", URL: "https://mcp.example.com/mcp", Headers: map[string]string{"Authorization": "Bearer x"}}
	stdio := MCPServerSpec{Name: "fs", Transport: "stdio", Command: "npx", Args: []string{"-y", "pkg"}, Env: map[string]string{"K": "v"}}

	for _, id := range []string{"agy", "pi", "openclaw", "hermes"} {
		path := MCPAgentConfigPath(id)
		_ = os.MkdirAll(dirOf(path), 0o700)
		switch id {
		case "hermes":
			_ = os.WriteFile(path, []byte("# my comment\nmodel: x\n\nother:\n  a: 1\n"), 0o600)
		default:
			_ = os.WriteFile(path, []byte("{\n  // keep\n  \"theme\": \"dark\"\n}\n"), 0o600)
		}
		for _, sp := range []MCPServerSpec{spec, stdio} {
			if err := ApplyMCPServer(id, sp); err != nil {
				t.Fatalf("%s apply %s: %v", id, sp.Name, err)
			}
		}
		got, err := ReadAgentMCPServers(id)
		if err != nil || len(got) != 2 {
			t.Fatalf("%s read: %v %+v", id, err, got)
		}
		for _, g := range got {
			want := spec
			if g.Name == "fs" {
				want = stdio
			}
			if !SpecsEquivalent(g, want) {
				t.Fatalf("%s %s mismatch: %+v vs %+v", id, g.Name, g, want)
			}
		}
		// Re-apply is idempotent.
		if err := ApplyMCPServer(id, spec); err != nil {
			t.Fatalf("%s reapply: %v", id, err)
		}
		if got, _ := ReadAgentMCPServers(id); len(got) != 2 {
			t.Fatalf("%s duplicate after reapply: %+v", id, got)
		}
		for _, n := range []string{"docs", "fs", "missing"} {
			if err := RemoveMCPServerByName(id, n); err != nil {
				t.Fatalf("%s remove %s: %v", id, n, err)
			}
		}
		if got, _ := ReadAgentMCPServers(id); len(got) != 0 {
			t.Fatalf("%s should be empty: %+v", id, got)
		}
		raw, _ := os.ReadFile(path)
		body := string(raw)
		if id == "hermes" {
			if !strings.Contains(body, "# my comment") || !strings.Contains(body, "other:") || strings.Contains(body, "mcp_servers") {
				t.Fatalf("hermes not restored cleanly: %q", body)
			}
		} else if !strings.Contains(body, "// keep") || !strings.Contains(body, `"theme"`) {
			t.Fatalf("%s lost user content: %q", id, body)
		}
	}
}

func dirOf(p string) string {
	i := strings.LastIndexAny(p, `/\`)
	if i < 0 {
		return "."
	}
	return p[:i]
}

func TestHermesYAMLEdgeCases(t *testing.T) {
	isolateMCPEnv(t)
	path := MCPAgentConfigPath("hermes")
	_ = os.MkdirAll(dirOf(path), 0o700)

	// Empty-map header gets expanded.
	_ = os.WriteFile(path, []byte("mcp_servers: {}\nmodel: y\n"), 0o600)
	if err := ApplyMCPServer("hermes", MCPServerSpec{Name: "a", Transport: "stdio", Command: "c", Args: []string{"x y", "z"}}); err != nil {
		t.Fatal(err)
	}
	raw, _ := os.ReadFile(path)
	if !strings.Contains(string(raw), "model: y") || strings.Contains(string(raw), "{}") {
		t.Fatalf("bad expansion: %q", raw)
	}
	// Block-style args are parsed.
	_ = os.WriteFile(path, []byte("mcp_servers:\n  b:\n    command: run\n    args:\n      - one\n      - \"two words\"\n    env:\n      A: \"1\"\n"), 0o600)
	got, err := ReadAgentMCPServers("hermes")
	if err != nil || len(got) != 1 || len(got[0].Args) != 2 || got[0].Args[1] != "two words" || got[0].Env["A"] != "1" {
		t.Fatalf("block parse: %v %+v", err, got)
	}
	// Flow list args & inline flow maps.
	_ = os.WriteFile(path, []byte("mcp_servers:\n  c:\n    url: https://h/x\n    headers: {Authorization: \"Bearer t\", X-Mode: 'it''s'}\n  d:\n    command: z\n    args: [\"-y\", 'it''s', pkg]\n    env: {TOKEN: \"abc\", TAG: plain}\n"), 0o600)
	got, err = ReadAgentMCPServers("hermes")
	if err != nil || len(got) != 2 {
		t.Fatalf("flow parse: %v %+v", err, got)
	}
	if got[0].Headers["Authorization"] != "Bearer t" || got[0].Headers["X-Mode"] != "it's" {
		t.Fatalf("inline flow headers not parsed: %+v", got[0])
	}
	if len(got[1].Args) != 3 || got[1].Args[1] != "it's" || got[1].Env["TOKEN"] != "abc" || got[1].Env["TAG"] != "plain" {
		t.Fatalf("inline flow env/args not parsed: %+v", got[1])
	}
	// Removing the last entry drops the header.
	if err := RemoveMCPServerByName("hermes", "c"); err != nil {
		t.Fatal(err)
	}
	if err := RemoveMCPServerByName("hermes", "d"); err != nil {
		t.Fatal(err)
	}
	raw, _ = os.ReadFile(path)
	if strings.Contains(string(raw), "mcp_servers") {
		t.Fatalf("header should be dropped: %q", raw)
	}
	// Malformed config fails closed and stays untouched.
	bad := "mcp_servers:\n\t- broken\n  x: [unterminated\n"
	_ = os.WriteFile(path, []byte(bad), 0o600)
	_ = ApplyMCPServer("hermes", MCPServerSpec{Name: "n", Transport: "stdio", Command: "c"})
	if after, _ := os.ReadFile(path); !strings.HasPrefix(string(after), "mcp_servers:") {
		t.Fatalf("file was clobbered: %q", after)
	}
}

func TestBuiltinLapwingForNewAgentsAndStatuses(t *testing.T) {
	isolateMCPEnv(t)
	for _, id := range []string{"agy", "pi", "openclaw", "hermes"} {
		if err := ApplyAgentMCP(id, "http://127.0.0.1:8399/mcp", "key123"); err != nil {
			t.Fatalf("%s apply: %v", id, err)
		}
		specs, _ := ReadAgentMCPServers(id)
		if len(specs) != 1 || specs[0].Name != "lapwing" || specs[0].URL != "http://127.0.0.1:8399/mcp" {
			t.Fatalf("%s lapwing entry: %+v", id, specs)
		}
		if err := RemoveAgentMCP(id); err != nil {
			t.Fatalf("%s remove: %v", id, err)
		}
	}
	if n := len(ListMCPStatuses()); n != 7 {
		t.Fatalf("expected 7 statuses, got %d", n)
	}
	if MCPAgentDetected("nope") {
		t.Fatal("unknown agent must not be detected")
	}
	_ = MCPAgentDetected("pi")
}
