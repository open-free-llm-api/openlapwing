package agent

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func writeSkill(t *testing.T, dir, name, desc string) string {
	t.Helper()
	p := filepath.Join(dir, name)
	if err := os.MkdirAll(p, 0o755); err != nil {
		t.Fatal(err)
	}
	body := "---\nname: " + name + "\ndescription: \"" + desc + "\"\n---\n# " + name + "\n"
	if err := os.WriteFile(filepath.Join(p, "SKILL.md"), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestSkillsDiscoverEnableDisable(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlink semantics differ on windows")
	}
	home := isolateMCPEnv(t)
	t.Setenv("GATEWAY_DATA_DIR", filepath.Join(home, "gw"))

	// A CC-Switch-style shared source symlinked into claude; a real folder in codex; noise entries.
	shared := writeSkill(t, filepath.Join(home, ".cc-switch", "skills"), "seo", "SEO helper")
	claude := SkillsDir("claude")
	_ = os.MkdirAll(claude, 0o755)
	if err := os.Symlink(shared, filepath.Join(claude, "seo")); err != nil {
		t.Fatal(err)
	}
	codex := SkillsDir("codex")
	writeSkill(t, codex, "local-only", "Only in codex")
	_ = os.MkdirAll(filepath.Join(codex, ".system", "x"), 0o755)
	_ = os.MkdirAll(filepath.Join(codex, "not-a-skill"), 0o755)
	_ = os.WriteFile(filepath.Join(codex, "stray.txt"), []byte("x"), 0o644)
	_ = os.Symlink(filepath.Join(home, "missing"), filepath.Join(codex, "dangling"))

	agents, skills := ScanSkills()
	if len(agents) != 7 {
		t.Fatalf("agents: %+v", agents)
	}
	idx := map[string]SkillInfo{}
	for _, s := range skills {
		idx[s.Name] = s
	}
	if _, ok := idx["not-a-skill"]; ok {
		t.Fatal("folder without SKILL.md must be ignored")
	}
	if _, ok := idx[".system"]; ok {
		t.Fatal("dot entries must be ignored")
	}
	seo := idx["seo"]
	if seo.ManagedBy != "cc-switch" || seo.Description != "SEO helper" || !seo.Cells["claude"].Present || seo.Cells["claude"].Kind != "symlink" || seo.Cells["codex"].Present {
		t.Fatalf("seo: %+v", seo)
	}
	if d := idx["dangling"]; !d.Cells["codex"].Broken {
		t.Fatalf("dangling should be flagged broken: %+v", d)
	}

	// Enable seo for codex => symlink to the same shared source.
	if err := EnableSkill("seo", "codex"); err != nil {
		t.Fatal(err)
	}
	tgt, _ := filepath.EvalSymlinks(filepath.Join(codex, "seo"))
	want, _ := filepath.EvalSymlinks(shared)
	if tgt != want {
		t.Fatalf("link target %q want %q", tgt, want)
	}
	if err := EnableSkill("seo", "codex"); err != nil { // idempotent
		t.Fatal(err)
	}
	// Enable a codex-only real folder for agy: links to the real folder.
	if err := EnableSkill("local-only", "agy"); err != nil {
		t.Fatal(err)
	}
	// Errors.
	if err := EnableSkill("ghost", "agy"); err == nil {
		t.Fatal("unknown skill must fail")
	}
	if err := EnableSkill("../x", "agy"); err == nil {
		t.Fatal("bad name must fail")
	}
	if err := EnableSkill("seo", "cursor"); err == nil {
		t.Fatal("unsupported agent must fail")
	}
	writeSkill(t, SkillsDir("agy"), "seo-conflict", "c")
	_ = os.MkdirAll(filepath.Join(SkillsDir("agy"), "seo2"), 0o755)

	// Disable: symlink is just unlinked, source untouched.
	if err := DisableSkill("seo", "codex", false); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(shared, "SKILL.md")); err != nil {
		t.Fatal("source must survive unlink")
	}
	if err := DisableSkill("seo", "codex", false); err != nil { // already gone
		t.Fatal(err)
	}
	// Real folder needs confirmation and is backed up, not deleted.
	if err := DisableSkill("local-only", "codex", false); !errors.Is(err, ErrSkillIsRealDir) {
		t.Fatalf("want ErrSkillIsRealDir, got %v", err)
	}
	if err := DisableSkill("local-only", "codex", true); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(filepath.Join(codex, "local-only")); !os.IsNotExist(err) {
		t.Fatal("real folder should be moved away")
	}
	baks, _ := filepath.Glob(filepath.Join(getGatewayPrivateDir(), "skill-backups", "codex-local-only-*", "SKILL.md"))
	if len(baks) != 1 {
		t.Fatalf("backup missing: %v", baks)
	}
	if err := DisableSkill("x/y", "codex", true); err == nil {
		t.Fatal("bad name must fail")
	}
	if err := DisableSkill("seo", "cursor", false); err == nil {
		t.Fatal("unsupported agent must fail")
	}
	// Destination conflict: a non-skill folder with the same name blocks enable.
	_ = os.MkdirAll(filepath.Join(codex, "seo"), 0o755)
	if err := EnableSkill("seo", "codex"); err == nil {
		// A bare folder (no SKILL.md) is not reported as present, so linking must refuse to clobber it.
		t.Fatal("expected conflict")
	} else if !errors.Is(err, ErrSkillConflict) {
		t.Fatalf("want conflict, got %v", err)
	}
}

func TestSkillDescriptionVariants(t *testing.T) {
	dir := t.TempDir()
	for name, body := range map[string]string{
		"a": "no frontmatter\n",
		"b": "---\ndescription: >\n  folded\n---\n",
		"c": "---\nname: c\n---\n",
		"d": "---\ndescription: plain text\n---\n",
	} {
		_ = os.MkdirAll(filepath.Join(dir, name), 0o755)
		_ = os.WriteFile(filepath.Join(dir, name, "SKILL.md"), []byte(body), 0o644)
	}
	if skillDescription(filepath.Join(dir, "a")) != "" || skillDescription(filepath.Join(dir, "b")) != "" || skillDescription(filepath.Join(dir, "c")) != "" {
		t.Fatal("expected empty descriptions")
	}
	if skillDescription(filepath.Join(dir, "d")) != "plain text" || skillDescription(filepath.Join(dir, "none")) != "" {
		t.Fatal("plain description / missing file")
	}
}

func TestSkillsSourceCopyDependentsAndExtraAgents(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlink semantics differ on windows")
	}
	home := isolateMCPEnv(t)
	t.Setenv("GATEWAY_DATA_DIR", filepath.Join(home, "gw"))

	// 1. Source with dependents + standalone copy detection.
	// codex has an unlinked copy; claude has the folder that agy & opencode link to.
	writeSkill(t, SkillsDir("codex"), "review", "Code review")
	claudeDir := writeSkill(t, SkillsDir("claude"), "review", "Code review")
	for _, id := range []string{"agy", "opencode"} {
		_ = os.MkdirAll(SkillsDir(id), 0o755)
		if err := os.Symlink(claudeDir, filepath.Join(SkillsDir(id), "review")); err != nil {
			t.Fatal(err)
		}
	}

	// 2. Shared CC Switch source in claude + independent real-dir copy in pi.
	shared := writeSkill(t, filepath.Join(home, ".cc-switch", "skills"), "seo", "SEO")
	if err := os.Symlink(shared, filepath.Join(SkillsDir("claude"), "seo")); err != nil {
		t.Fatal(err)
	}
	writeSkill(t, SkillsDir("pi"), "seo", "SEO local copy")

	// 3. Round-trip on all 4 extra agents: opencode, pi, openclaw, hermes.
	for _, id := range []string{"opencode", "pi", "openclaw", "hermes"} {
		if SkillsDir(id) == "" {
			t.Fatalf("empty SkillsDir for %s", id)
		}
		if err := EnableSkill("review", id); err != nil {
			t.Fatalf("%s enable: %v", id, err)
		}
	}

	agents, skills := ScanSkills()
	det := map[string]bool{}
	for _, a := range agents {
		det[a.ID] = a.Detected
	}
	for _, id := range []string{"codex", "claude", "opencode", "agy", "pi", "openclaw", "hermes"} {
		if !det[id] {
			t.Fatalf("expected %s detected", id)
		}
	}
	byName := map[string]SkillInfo{}
	for _, s := range skills {
		byName[s.Name] = s
	}

	rev := byName["review"]
	if !rev.Cells["claude"].IsSource || rev.Cells["claude"].IsCopy {
		t.Fatalf("claude should be source: %+v", rev.Cells["claude"])
	}
	if len(rev.Cells["claude"].Dependents) != 5 { // agy, hermes, openclaw, opencode, pi
		t.Fatalf("unexpected claude dependents: %+v", rev.Cells["claude"].Dependents)
	}
	if !rev.Cells["codex"].IsCopy || rev.Cells["codex"].IsSource {
		t.Fatalf("codex should be flagged as copy: %+v", rev.Cells["codex"])
	}

	seo := byName["seo"]
	if seo.ManagedBy != "cc-switch" || !seo.Cells["pi"].IsCopy || seo.Cells["pi"].IsSource {
		t.Fatalf("pi seo should be copy: %+v", seo.Cells["pi"])
	}

	// Disable on extra agents removes symlinks cleanly.
	for _, id := range []string{"openclaw", "hermes", "pi"} {
		if err := DisableSkill("review", id, false); err != nil {
			t.Fatalf("%s disable: %v", id, err)
		}
	}

	// Direct copySkillDir check (nested subdir + file).
	src := filepath.Join(t.TempDir(), "src")
	dst := filepath.Join(t.TempDir(), "dst")
	_ = os.MkdirAll(filepath.Join(src, "scripts"), 0o755)
	_ = os.WriteFile(filepath.Join(src, "SKILL.md"), []byte("# ok\n"), 0o644)
	_ = os.WriteFile(filepath.Join(src, "scripts", "run.sh"), []byte("#!/bin/sh\n"), 0o755)
	if err := copySkillDir(src, dst); err != nil {
		t.Fatalf("copySkillDir: %v", err)
	}
	if raw, err := os.ReadFile(filepath.Join(dst, "scripts", "run.sh")); err != nil || string(raw) != "#!/bin/sh\n" {
		t.Fatalf("copied file mismatch: %v %q", err, raw)
	}

	// RelinkSkill converts standalone copy in pi into a symlink to shared CC Switch source and backs up the copy.
	if err := RelinkSkill("seo", "pi"); err != nil {
		t.Fatalf("RelinkSkill copy: %v", err)
	}
	tgt, err := filepath.EvalSymlinks(filepath.Join(SkillsDir("pi"), "seo"))
	wantShared, _ := filepath.EvalSymlinks(shared)
	if err != nil || tgt != wantShared {
		t.Fatalf("pi seo should now link to shared: %v %q vs %q", err, tgt, wantShared)
	}
	baks, _ := filepath.Glob(filepath.Join(getGatewayPrivateDir(), "skill-backups", "pi-seo-relink-*", "SKILL.md"))
	if len(baks) != 1 {
		t.Fatalf("expected relink backup, got %v", baks)
	}
	// RelinkSkill on an already-correct symlink is a no-op; on broken symlink repairs it; on source dir fails.
	if err := RelinkSkill("seo", "pi"); err != nil {
		t.Fatalf("idempotent relink: %v", err)
	}
	_ = os.Remove(filepath.Join(SkillsDir("pi"), "seo"))
	_ = os.Symlink(filepath.Join(home, "dead-target"), filepath.Join(SkillsDir("pi"), "seo"))
	if err := RelinkSkill("seo", "pi"); err != nil {
		t.Fatalf("repair broken symlink: %v", err)
	}
	if err := RelinkSkill("review", "claude"); err == nil {
		t.Fatalf("relinking the source folder itself should error")
	}
	if err := RelinkSkill("bad/name", "pi"); err == nil {
		t.Fatalf("invalid name must error")
	}
	if err := RelinkSkill("seo", "cursor"); err == nil {
		t.Fatalf("unsupported agent must error")
	}
}

func TestSkillsCCSwitchAndExternalSourcePersistWhenAllDisabled(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlink semantics differ on windows")
	}
	home := isolateMCPEnv(t)
	t.Setenv("GATEWAY_DATA_DIR", filepath.Join(home, "gw"))

	// 1. CC Switch skill enabled in claude & codex -> disable all -> still discoverable & re-enableable.
	ccSrc := writeSkill(t, filepath.Join(home, ".cc-switch", "skills"), "adsense-audit", "AdSense helper")
	for _, id := range []string{"claude", "codex"} {
		_ = os.MkdirAll(SkillsDir(id), 0o755)
		if err := os.Symlink(ccSrc, filepath.Join(SkillsDir(id), "adsense-audit")); err != nil {
			t.Fatal(err)
		}
	}
	if err := DisableSkill("adsense-audit", "claude", false); err != nil {
		t.Fatal(err)
	}
	if err := DisableSkill("adsense-audit", "codex", false); err != nil {
		t.Fatal(err)
	}
	_, skills := ScanSkills()
	idx := map[string]SkillInfo{}
	for _, s := range skills {
		idx[s.Name] = s
	}
	ad, ok := idx["adsense-audit"]
	if !ok {
		t.Fatal("CC Switch skill disappeared after disabling all agents")
	}
	if ad.ManagedBy != "cc-switch" || ad.Cells["claude"].Present || ad.Cells["codex"].Present {
		t.Fatalf("unexpected CC Switch skill state: %+v", ad)
	}
	if err := EnableSkill("adsense-audit", "claude"); err != nil {
		t.Fatalf("re-enable CC Switch skill failed: %v", err)
	}
	if tgt, err := filepath.EvalSymlinks(filepath.Join(SkillsDir("claude"), "adsense-audit")); err != nil || tgt != canonicalPath(ccSrc) {
		t.Fatalf("expected symlink back to %q, got %q err=%v", ccSrc, tgt, err)
	}

	// 2. Arbitrary external symlink skill (outside CC Switch, Lapwing, and agent dirs) -> persists when disabled.
	extSrc := writeSkill(t, filepath.Join(home, "my-skills"), "ext-skill", "External helper")
	if err := os.Symlink(extSrc, filepath.Join(SkillsDir("claude"), "ext-skill")); err != nil {
		t.Fatal(err)
	}
	if err := DisableSkill("ext-skill", "claude", false); err != nil {
		t.Fatal(err)
	}
	_, skills = ScanSkills()
	idx = map[string]SkillInfo{}
	for _, s := range skills {
		idx[s.Name] = s
	}
	ext, ok := idx["ext-skill"]
	if !ok {
		t.Fatal("external symlink skill disappeared after disabling all agents")
	}
	if canonicalPath(ext.Source) != canonicalPath(extSrc) || ext.Cells["claude"].Present {
		t.Fatalf("unexpected external skill state: %+v", ext)
	}
	if err := EnableSkill("ext-skill", "codex"); err != nil {
		t.Fatalf("re-enable external skill failed: %v", err)
	}
	if tgt, err := filepath.EvalSymlinks(filepath.Join(SkillsDir("codex"), "ext-skill")); err != nil || tgt != canonicalPath(extSrc) {
		t.Fatalf("expected symlink back to %q, got %q err=%v", extSrc, tgt, err)
	}

	// Stale external source removed from disk is cleanly skipped.
	_ = DisableSkill("ext-skill", "codex", false)
	_ = os.RemoveAll(extSrc)
	_, skills = ScanSkills()
	for _, s := range skills {
		if s.Name == "ext-skill" {
			t.Fatalf("stale external skill should not be returned after source deletion: %+v", s)
		}
	}
}

func TestAdoptAndDisableSkill(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlink semantics differ on windows")
	}
	home := isolateMCPEnv(t)
	t.Setenv("GATEWAY_DATA_DIR", filepath.Join(home, "gw"))

	// 1. Source real folder in claude with dependents in codex & agy.
	claudeDir := writeSkill(t, SkillsDir("claude"), "shared-real", "Shared real folder")
	for _, id := range []string{"codex", "agy"} {
		_ = os.MkdirAll(SkillsDir(id), 0o755)
		if err := os.Symlink(claudeDir, filepath.Join(SkillsDir(id), "shared-real")); err != nil {
			t.Fatal(err)
		}
	}
	if err := AdoptAndDisableSkill("shared-real", "claude"); err != nil {
		t.Fatalf("AdoptAndDisableSkill failed: %v", err)
	}
	lwTarget := filepath.Join(LapwingSkillsDir(), "shared-real")
	if _, err := os.Lstat(claudeDir); !os.IsNotExist(err) {
		t.Fatalf("expected claude folder moved away, got err=%v", err)
	}
	if !isValidSkillDir(lwTarget) {
		t.Fatalf("expected adopted skill in %s", lwTarget)
	}
	for _, id := range []string{"codex", "agy"} {
		tgt, err := filepath.EvalSymlinks(filepath.Join(SkillsDir(id), "shared-real"))
		if err != nil || tgt != canonicalPath(lwTarget) {
			t.Fatalf("dependent %s symlink broken or wrong target: %q err=%v", id, tgt, err)
		}
	}
	_, skills := ScanSkills()
	idx := map[string]SkillInfo{}
	for _, s := range skills {
		idx[s.Name] = s
	}
	sr := idx["shared-real"]
	if sr.ManagedBy != "lapwing" || sr.Cells["claude"].Present || !sr.Cells["codex"].Present || sr.Cells["codex"].Broken {
		t.Fatalf("unexpected adopted skill state: %+v", sr)
	}
	if sr.Origin == nil || sr.Origin.Type != "local" {
		t.Fatalf("expected local origin metadata, got %+v", sr.Origin)
	}
	// Re-enable on claude creates symlink pointing at ~/.lapwing/skills/shared-real.
	if err := EnableSkill("shared-real", "claude"); err != nil {
		t.Fatalf("re-enable adopted skill failed: %v", err)
	}
	li, err := os.Lstat(claudeDir)
	if err != nil || li.Mode()&os.ModeSymlink == 0 {
		t.Fatalf("expected symlink after re-enable, err=%v mode=%v", err, li)
	}

	// 2. Solo real folder in agy stays visible and re-enableable after adoption.
	writeSkill(t, SkillsDir("agy"), "solo-real", "Solo folder")
	if err := AdoptAndDisableSkill("solo-real", "agy"); err != nil {
		t.Fatal(err)
	}
	_, skills = ScanSkills()
	foundSolo := false
	for _, s := range skills {
		if s.Name == "solo-real" {
			foundSolo = true
			if s.ManagedBy != "lapwing" || s.Cells["agy"].Present {
				t.Fatalf("unexpected solo-real state: %+v", s)
			}
		}
	}
	if !foundSolo {
		t.Fatal("solo-real vanished after adoption")
	}
	if err := EnableSkill("solo-real", "agy"); err != nil {
		t.Fatalf("re-enable solo-real failed: %v", err)
	}

	// 3. Conflict: existing folder in ~/.lapwing/skills/<name> must fail closed without overwriting.
	writeSkill(t, LapwingSkillsDir(), "dup", "Lapwing copy")
	writeSkill(t, SkillsDir("claude"), "dup", "Claude copy")
	if err := AdoptAndDisableSkill("dup", "claude"); !errors.Is(err, ErrSkillConflict) {
		t.Fatalf("expected ErrSkillConflict, got %v", err)
	}
	if !isValidSkillDir(filepath.Join(SkillsDir("claude"), "dup")) {
		t.Fatal("conflicting claude folder must remain intact")
	}

	// 4. Symlink passed to AdoptAndDisableSkill: external source is remembered; CC Switch source is not duplicated into skill-sources.json.
	extSrc := writeSkill(t, filepath.Join(home, "ext-root"), "ext-adopt", "Ext adopt")
	if err := os.Symlink(extSrc, filepath.Join(SkillsDir("claude"), "ext-adopt")); err != nil {
		t.Fatal(err)
	}
	if err := AdoptAndDisableSkill("ext-adopt", "claude"); err != nil {
		t.Fatalf("adopt on external symlink failed: %v", err)
	}
	if got := loadExternalSkillSources()["ext-adopt"]; !sameCanonicalPath(got, extSrc) {
		t.Fatalf("expected ext-adopt recorded in skill-sources.json, got %q", got)
	}
	ccSrc := writeSkill(t, filepath.Join(home, ".cc-switch", "skills"), "cc-adopt", "CC adopt")
	if err := os.Symlink(ccSrc, filepath.Join(SkillsDir("claude"), "cc-adopt")); err != nil {
		t.Fatal(err)
	}
	if err := AdoptAndDisableSkill("cc-adopt", "claude"); err != nil {
		t.Fatalf("adopt on CC Switch symlink failed: %v", err)
	}
	if _, exists := loadExternalSkillSources()["cc-adopt"]; exists {
		t.Fatal("CC Switch skill must not be recorded in skill-sources.json")
	}

	// 5. rememberExternalSkillSource ignores targets inside another agent's skills dir.
	otherAgentSkill := writeSkill(t, SkillsDir("codex"), "agent-owned", "Codex owned")
	if err := os.Symlink(otherAgentSkill, filepath.Join(SkillsDir("claude"), "agent-owned")); err != nil {
		t.Fatal(err)
	}
	if err := DisableSkill("agent-owned", "claude", false); err != nil {
		t.Fatal(err)
	}
	if _, exists := loadExternalSkillSources()["agent-owned"]; exists {
		t.Fatal("agent-owned skill must not be recorded in skill-sources.json")
	}

	// 6. Broken symlink in an agent recovers Source from CC Switch so it can be repaired.
	recoverSrc := writeSkill(t, filepath.Join(home, ".cc-switch", "skills"), "recover-me", "Recover")
	brokenLink := filepath.Join(SkillsDir("claude"), "recover-me")
	if err := os.Symlink(filepath.Join(home, "gone-target"), brokenLink); err != nil {
		t.Fatal(err)
	}
	_, skills = ScanSkills()
	for _, s := range skills {
		if s.Name == "recover-me" {
			if !s.Cells["claude"].Broken || !sameCanonicalPath(s.Source, recoverSrc) {
				t.Fatalf("expected broken cell with recovered CC Switch source, got %+v", s)
			}
		}
	}
	if err := RelinkSkill("recover-me", "claude"); err != nil {
		t.Fatalf("RelinkSkill using recovered CC Switch source failed: %v", err)
	}
	if tgt, err := filepath.EvalSymlinks(brokenLink); err != nil || !sameCanonicalPath(tgt, recoverSrc) {
		t.Fatalf("expected repaired link to %q, got %q err=%v", recoverSrc, tgt, err)
	}
}

func TestSkillsRealDirCrossPlatform(t *testing.T) {
	home := isolateMCPEnv(t)
	t.Setenv("GATEWAY_DATA_DIR", filepath.Join(home, "gw"))

	// Malformed skill-sources.json fails gracefully to empty map.
	if err := os.WriteFile(skillSourcesFilePath(), []byte("{not-json"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := loadExternalSkillSources(); len(got) != 0 {
		t.Fatalf("expected empty map on malformed JSON, got %+v", got)
	}

	// Path helper boundary checks (including sibling prefix protection).
	base := filepath.Join(home, "skills-root")
	sibling := filepath.Join(home, "skills-root-extra")
	child := filepath.Join(base, "demo")
	if !isPathWithin(child, base) || isPathWithin(sibling, base) || isPathWithin("", base) || isPathWithin(child, "") {
		t.Fatalf("isPathWithin boundary mismatch for base=%q sibling=%q child=%q", base, sibling, child)
	}
	if sameCanonicalPath("", base) || !sameCanonicalPath(base, base) {
		t.Fatal("sameCanonicalPath boundary mismatch")
	}

	// Real-folder discovery across agent dir, ~/.lapwing/skills/, and ~/.cc-switch/skills/ (no symlinks required).
	writeSkill(t, SkillsDir("claude"), "real-one", "Real one")
	writeSkill(t, filepath.Join(home, ".cc-switch", "skills"), "cc-only", "CC only")
	writeSkill(t, LapwingSkillsDir(), "lw-only", "Lapwing only")

	_, skills := ScanSkills()
	byName := map[string]SkillInfo{}
	for _, s := range skills {
		byName[s.Name] = s
	}
	if byName["cc-only"].ManagedBy != "cc-switch" || byName["lw-only"].ManagedBy != "lapwing" || !byName["real-one"].Cells["claude"].Present {
		t.Fatalf("unexpected cross-platform discovery: %+v", byName)
	}

	// DisableSkill requires confirmation for real folders, then backs up.
	if err := DisableSkill("real-one", "claude", false); !errors.Is(err, ErrSkillIsRealDir) {
		t.Fatalf("want ErrSkillIsRealDir, got %v", err)
	}
	if err := DisableSkill("real-one", "claude", true); err != nil {
		t.Fatal(err)
	}
	baks, _ := filepath.Glob(filepath.Join(getGatewayPrivateDir(), "skill-backups", "claude-real-one-*", "SKILL.md"))
	if len(baks) != 1 {
		t.Fatalf("expected backup after confirmed disable, got %v", baks)
	}

	// AdoptAndDisableSkill validation and real-folder adoption (no symlinks required).
	if err := AdoptAndDisableSkill("../bad", "claude"); err == nil {
		t.Fatal("invalid skill name must fail")
	}
	if err := AdoptAndDisableSkill("ok-name", "cursor"); err == nil {
		t.Fatal("unsupported agent must fail")
	}
	if err := AdoptAndDisableSkill("never-existed", "claude"); err != nil {
		t.Fatalf("adopting non-existent skill should be no-op, got %v", err)
	}
	notSkill := filepath.Join(SkillsDir("claude"), "bare-dir")
	_ = os.MkdirAll(notSkill, 0o755)
	if err := AdoptAndDisableSkill("bare-dir", "claude"); err == nil {
		t.Fatal("adopting folder without SKILL.md must fail")
	}
	writeSkill(t, SkillsDir("codex"), "adopt-me", "Adoptable")
	if err := AdoptAndDisableSkill("adopt-me", "codex"); err != nil {
		t.Fatalf("adopt-me failed: %v", err)
	}
	if !isValidSkillDir(filepath.Join(LapwingSkillsDir(), "adopt-me")) {
		t.Fatal("adopt-me should now exist in LapwingSkillsDir")
	}
	if err := AdoptAndDisableSkill("adopt-me", "codex"); err != nil {
		t.Fatalf("repeat adopt should be idempotent no-op, got %v", err)
	}
	// Conflict check when ~/.lapwing/skills/<name> already exists.
	writeSkill(t, SkillsDir("claude"), "adopt-me", "Conflicting copy")
	if err := AdoptAndDisableSkill("adopt-me", "claude"); !errors.Is(err, ErrSkillConflict) {
		t.Fatalf("expected ErrSkillConflict, got %v", err)
	}
}
