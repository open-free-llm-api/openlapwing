package agent

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestBuiltinMultimodalSkillLifecycle(t *testing.T) {
	home := t.TempDir()
	dataDir := filepath.Join(home, "lapwing-data")
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	t.Setenv("GATEWAY_DATA_DIR", dataDir)

	if err := os.MkdirAll(filepath.Join(home, ".codex"), 0o700); err != nil {
		t.Fatal(err)
	}

	// 1. ScanSkillsWithBuiltin & RefreshBuiltinMultimodalSkillIfPresent pin lapwing-multimodal first WITHOUT touching disk prematurely.
	RefreshBuiltinMultimodalSkillIfPresent("http://127.0.0.1:8399", false)
	_, skills := ScanSkillsWithBuiltin("http://127.0.0.1:8399", false)
	if len(skills) == 0 || skills[0].Name != BuiltinMultimodalSkillName || !skills[0].Builtin {
		t.Fatalf("expected built-in skill pinned first, got %+v", skills)
	}
	mdPath := filepath.Join(LapwingSkillsDir(), BuiltinMultimodalSkillName, "SKILL.md")
	if _, err := os.Stat(mdPath); !os.IsNotExist(err) {
		t.Fatalf("read-only scan must not materialize SKILL.md prematurely, err=%v", err)
	}

	// 2. Enabling materializes SKILL.md (including embeddings & decisions MCP + HTTP docs) and symlinks it across all supported coding agents.
	if _, err := EnsureBuiltinMultimodalSkill("http://127.0.0.1:8399", true); err != nil {
		t.Fatalf("EnsureBuiltinMultimodalSkill: %v", err)
	}
	raw, err := os.ReadFile(mdPath)
	if err != nil {
		t.Fatalf("read SKILL.md: %v", err)
	}
	text := string(raw)
	for _, required := range []string{
		"/v1/images/generations",
		"generate_image",
		"create_embeddings",
		"evaluate_decisions",
		"/v1/embeddings",
		"/v1/decisions",
		"return_vectors",
		"$LAPWING_API_KEY",
	} {
		if !strings.Contains(text, required) {
			t.Fatalf("expected SKILL.md to contain %q, got:\n%s", required, text)
		}
	}
	for _, agID := range SupportedSkillAgents() {
		if err := EnableSkill(BuiltinMultimodalSkillName, agID); err != nil {
			t.Fatalf("EnableSkill(%s): %v", agID, err)
		}
		agLink := filepath.Join(SkillsDir(agID), BuiltinMultimodalSkillName)
		fi, lErr := os.Lstat(agLink)
		if lErr != nil || fi.Mode()&os.ModeSymlink == 0 {
			t.Fatalf("expected %s symlink at %s, err=%v", agID, agLink, lErr)
		}
	}
	linkPath := filepath.Join(home, ".codex", "skills", BuiltinMultimodalSkillName)

	// 3. Boot-time RefreshBuiltinMultimodalSkillIfPresent updates already-installed SKILL.md atomically.
	if err := os.WriteFile(mdPath, []byte("stale skill content"), 0o644); err != nil {
		t.Fatal(err)
	}
	RefreshBuiltinMultimodalSkillIfPresent("http://127.0.0.1:9555", false)
	refreshed, err := os.ReadFile(mdPath)
	if err != nil || !strings.Contains(string(refreshed), "http://127.0.0.1:9555/v1/embeddings") || !strings.Contains(string(refreshed), "http://127.0.0.1:9555/v1/decisions") {
		t.Fatalf("expected RefreshBuiltinMultimodalSkillIfPresent to update SKILL.md, got err=%v body=%s", err, string(refreshed))
	}

	// 3b. Port change also updates materialized SKILL.md automatically on next scan.
	_, skillsAfter := ScanSkillsWithBuiltin("http://127.0.0.1:9444", false)
	if !skillsAfter[0].Cells["codex"].Present || skillsAfter[0].Cells["codex"].Kind != "symlink" {
		t.Fatalf("expected codex cell symlinked, got %+v", skillsAfter[0].Cells["codex"])
	}
	updated, err := os.ReadFile(mdPath)
	if err != nil || !strings.Contains(string(updated), "http://127.0.0.1:9444/v1/images/generations") {
		t.Fatalf("expected port refresh in SKILL.md, err=%v", err)
	}

	// 4. Built-in skill cannot be uninstalled; disabling cleanly unlinks all agents.
	if err := UninstallLapwingSkill(BuiltinMultimodalSkillName); err == nil {
		t.Fatalf("expected UninstallLapwingSkill to reject built-in skill")
	}
	for _, agID := range SupportedSkillAgents() {
		if err := DisableSkill(BuiltinMultimodalSkillName, agID, false); err != nil {
			t.Fatalf("DisableSkill(%s): %v", agID, err)
		}
	}
	if _, err := os.Lstat(linkPath); !os.IsNotExist(err) {
		t.Fatalf("expected codex symlink removed after disable")
	}
}
