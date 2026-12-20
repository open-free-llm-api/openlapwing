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

	// 1. ScanSkillsWithBuiltin pins lapwing-multimodal first WITHOUT touching disk prematurely.
	_, skills := ScanSkillsWithBuiltin("http://127.0.0.1:8399", false)
	if len(skills) == 0 || skills[0].Name != BuiltinMultimodalSkillName || !skills[0].Builtin {
		t.Fatalf("expected built-in skill pinned first, got %+v", skills)
	}
	mdPath := filepath.Join(LapwingSkillsDir(), BuiltinMultimodalSkillName, "SKILL.md")
	if _, err := os.Stat(mdPath); !os.IsNotExist(err) {
		t.Fatalf("read-only scan must not materialize SKILL.md prematurely, err=%v", err)
	}

	// 2. Enabling materializes SKILL.md and symlinks it into Codex cleanly without leaking secrets.
	if _, err := EnsureBuiltinMultimodalSkill("http://127.0.0.1:8399", true); err != nil {
		t.Fatalf("EnsureBuiltinMultimodalSkill: %v", err)
	}
	raw, err := os.ReadFile(mdPath)
	if err != nil {
		t.Fatalf("read SKILL.md: %v", err)
	}
	text := string(raw)
	if !strings.Contains(text, "/v1/images/generations") || !strings.Contains(text, "generate_image") || !strings.Contains(text, "$LAPWING_API_KEY") {
		t.Fatalf("unexpected SKILL.md content: %s", text)
	}
	if err := EnableSkill(BuiltinMultimodalSkillName, "codex"); err != nil {
		t.Fatalf("EnableSkill: %v", err)
	}
	linkPath := filepath.Join(home, ".codex", "skills", BuiltinMultimodalSkillName)
	fi, err := os.Lstat(linkPath)
	if err != nil || fi.Mode()&os.ModeSymlink == 0 {
		t.Fatalf("expected codex symlink at %s, err=%v", linkPath, err)
	}

	// 3. Port change updates materialized SKILL.md automatically on next scan.
	_, skillsAfter := ScanSkillsWithBuiltin("http://127.0.0.1:9444", false)
	if !skillsAfter[0].Cells["codex"].Present || skillsAfter[0].Cells["codex"].Kind != "symlink" {
		t.Fatalf("expected codex cell symlinked, got %+v", skillsAfter[0].Cells["codex"])
	}
	updated, err := os.ReadFile(mdPath)
	if err != nil || !strings.Contains(string(updated), "http://127.0.0.1:9444/v1/images/generations") {
		t.Fatalf("expected port refresh in SKILL.md, err=%v", err)
	}

	// 4. Built-in skill cannot be uninstalled; disabling cleanly unlinks agent.
	if err := UninstallLapwingSkill(BuiltinMultimodalSkillName); err == nil {
		t.Fatalf("expected UninstallLapwingSkill to reject built-in skill")
	}
	if err := DisableSkill(BuiltinMultimodalSkillName, "codex", false); err != nil {
		t.Fatalf("DisableSkill: %v", err)
	}
	if _, err := os.Lstat(linkPath); !os.IsNotExist(err) {
		t.Fatalf("expected codex symlink removed after disable")
	}
}
