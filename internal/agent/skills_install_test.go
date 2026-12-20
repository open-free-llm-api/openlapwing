package agent

import (
	"archive/zip"
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func buildTestSkillZip(t *testing.T, entries map[string]string, symlinks map[string]string) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for name, content := range entries {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatalf("zip create %s: %v", name, err)
		}
		if _, err := w.Write([]byte(content)); err != nil {
			t.Fatalf("zip write %s: %v", name, err)
		}
	}
	for name, target := range symlinks {
		hdr := &zip.FileHeader{Name: name}
		hdr.SetMode(os.ModeSymlink | 0o777)
		w, err := zw.CreateHeader(hdr)
		if err != nil {
			t.Fatalf("zip create symlink %s: %v", name, err)
		}
		_, _ = w.Write([]byte(target))
	}
	if err := zw.Close(); err != nil {
		t.Fatalf("zip close: %v", err)
	}
	return buf.Bytes()
}

func TestParseGitHubSource(t *testing.T) {
	cases := []struct {
		in      string
		repo    string
		ref     string
		subpath string
		wantErr bool
	}{
		{"anthropics/skills", "anthropics/skills", "", "", false},
		{"anthropics/skills@v1.2.0", "anthropics/skills", "v1.2.0", "", false},
		{"anthropics/skills/skills/pdf", "anthropics/skills", "", "skills/pdf", false},
		{"github.com/vercel-labs/agent-skills.git", "vercel-labs/agent-skills", "", "", false},
		{"https://github.com/cloudflare/skills", "cloudflare/skills", "", "", false},
		{"https://github.com/cloudflare/skills/tree/main/skills/workers", "cloudflare/skills", "main", "skills/workers", false},
		{"https://github.com/cloudflare/skills/blob/main/skills/workers/SKILL.md", "cloudflare/skills", "main", "skills/workers", false},
		{"", "", "", "", true},
		{"open.feishu.cn/docs", "", "", "", true},
		{"https://gitlab.com/owner/repo", "", "", "", true},
		{"only-one-segment", "", "", "", true},
	}
	for _, tc := range cases {
		repo, ref, sub, err := ParseGitHubSource(tc.in)
		if tc.wantErr {
			if err == nil {
				t.Errorf("ParseGitHubSource(%q): expected error, got (%q, %q, %q)", tc.in, repo, ref, sub)
			}
			continue
		}
		if err != nil {
			t.Errorf("ParseGitHubSource(%q): unexpected error: %v", tc.in, err)
			continue
		}
		if repo != tc.repo || ref != tc.ref || sub != tc.subpath {
			t.Errorf("ParseGitHubSource(%q) = (%q, %q, %q), want (%q, %q, %q)", tc.in, repo, ref, sub, tc.repo, tc.ref, tc.subpath)
		}
	}
}

func TestSearchSkillsRegistry(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/search" {
			http.NotFound(w, r)
			return
		}
		q := r.URL.Query().Get("q")
		if q == "fail" {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
			"skills": [
				{"id":"anthropics/skills/pdf","source":"anthropics/skills","skillId":"pdf","name":"pdf","installs":12345},
				{"id":"feishu/doc","source":"open.feishu.cn","skillId":"doc","name":"doc","installs":50}
			]
		}`))
	}))
	defer srv.Close()

	orig := skillsRegistryBaseURL
	skillsRegistryBaseURL = srv.URL
	defer func() { skillsRegistryBaseURL = orig }()

	hits, err := SearchSkillsRegistry(context.Background(), srv.Client(), "pdf", 10)
	if err != nil {
		t.Fatalf("SearchSkillsRegistry: %v", err)
	}
	if len(hits) != 2 {
		t.Fatalf("expected 2 hits, got %d", len(hits))
	}
	if !hits[0].Installable || hits[0].Source != "anthropics/skills" {
		t.Fatalf("expected first hit installable github repo, got %+v", hits[0])
	}
	if hits[1].Installable {
		t.Fatalf("expected non-github domain hit not installable, got %+v", hits[1])
	}
	if _, err := SearchSkillsRegistry(context.Background(), srv.Client(), "fail", 10); err == nil {
		t.Fatalf("expected error on HTTP 500")
	}
}

func TestSkillsZipPreviewInstallSecurityAndScan(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip()
	}
	tmp := t.TempDir()
	t.Setenv("HOME", tmp)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(tmp, ".config"))
	t.Setenv("GATEWAY_DATA_DIR", filepath.Join(tmp, ".lapwing"))

	// 1. Zip Slip must be rejected.
	evilZip := buildTestSkillZip(t, map[string]string{
		"repo-main/skills/alpha/SKILL.md":  "---\nname: alpha\ndescription: a\n---\n",
		"repo-main/../../outside-evil.txt": "pwn",
	}, nil)
	if _, err := PreviewZipSkills(evilZip); err == nil {
		t.Fatalf("expected Zip Slip archive to fail preview")
	}

	// 2. Valid multi-skill ZIP containing a symlink inside skill folder (must be ignored safely).
	goodZip := buildTestSkillZip(t, map[string]string{
		"repo-abc/skills/alpha/SKILL.md":   "---\nname: alpha\ndescription: Alpha skill\n---\nHello v1\n",
		"repo-abc/skills/alpha/helper.txt": "helper",
		"repo-abc/skills/beta/SKILL.md":    "---\nname: beta\ndescription: Beta skill\n---\n",
	}, map[string]string{
		"repo-abc/skills/alpha/escape-link": "/etc/passwd",
	})

	discovered, err := PreviewZipSkills(goodZip)
	if err != nil {
		t.Fatalf("PreviewZipSkills: %v", err)
	}
	if len(discovered) != 2 {
		t.Fatalf("expected 2 discovered skills, got %+v", discovered)
	}

	res, err := InstallSkillsFromZip(goodZip, SkillOrigin{Type: "zip"}, []string{"alpha"}, []string{"codex", "claude"}, false)
	if err != nil {
		t.Fatalf("InstallSkillsFromZip: %v", err)
	}
	if len(res.Installed) != 1 || res.Installed[0] != "alpha" {
		t.Fatalf("unexpected install result: %+v", res)
	}

	// Symlink entry inside zip must NOT have been extracted.
	if _, err := os.Lstat(filepath.Join(LapwingSkillsDir(), "alpha", "escape-link")); !os.IsNotExist(err) {
		t.Fatalf("expected zip symlink entry to be ignored, got err=%v", err)
	}
	// Agent symlinks must exist and point into ~/.lapwing/skills/alpha.
	for _, agentID := range []string{"codex", "claude"} {
		link := filepath.Join(SkillsDir(agentID), "alpha")
		info, err := os.Lstat(link)
		if err != nil || info.Mode()&os.ModeSymlink == 0 {
			t.Fatalf("expected symlink at %s, info=%v err=%v", link, info, err)
		}
	}

	// Second install without overwrite must skip alpha.
	resSkip, err := InstallSkillsFromZip(goodZip, SkillOrigin{Type: "zip"}, []string{"alpha"}, []string{"codex"}, false)
	if err != nil || len(resSkip.Skipped) != 1 || resSkip.Skipped[0] != "alpha" {
		t.Fatalf("expected alpha skipped without overwrite, got %+v err=%v", resSkip, err)
	}

	// Overwrite must succeed and archive previous copy to skill-backups/.
	resOver, err := InstallSkillsFromZip(goodZip, SkillOrigin{Type: "zip"}, []string{"alpha"}, []string{"codex"}, true)
	if err != nil || len(resOver.Installed) != 1 {
		t.Fatalf("expected alpha overwritten, got %+v err=%v", resOver, err)
	}
	backups, _ := os.ReadDir(filepath.Join(tmp, ".lapwing", "skill-backups"))
	if len(backups) == 0 {
		t.Fatalf("expected backup entry created on overwrite")
	}

	// Unlinking from all agents still keeps the Lapwing-managed skill visible in ScanSkills().
	if err := DisableSkill("alpha", "codex", false); err != nil {
		t.Fatalf("disable codex: %v", err)
	}
	if err := DisableSkill("alpha", "claude", false); err != nil {
		t.Fatalf("disable claude: %v", err)
	}
	_, scanned := ScanSkills()
	var found *SkillInfo
	for i := range scanned {
		if scanned[i].Name == "alpha" {
			found = &scanned[i]
			break
		}
	}
	if found == nil || found.ManagedBy != "lapwing" || found.Origin == nil || found.Origin.Type != "zip" {
		t.Fatalf("expected Lapwing-managed skill visible even when unlinked from agents, got %+v", found)
	}
}

func TestSkillsGitHubInstallUpdateAndUninstall(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip()
	}
	tmp := t.TempDir()
	t.Setenv("HOME", tmp)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(tmp, ".config"))
	t.Setenv("GATEWAY_DATA_DIR", filepath.Join(tmp, ".lapwing"))

	version := "v1"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.URL.Path, "/repos/demo-org/demo-skills/zipball") {
			http.NotFound(w, r)
			return
		}
		zb := buildTestSkillZip(t, map[string]string{
			"demo-skills-sha/skills/my-skill/SKILL.md": "---\nname: my-skill\ndescription: " + version + "\n---\nbody-" + version + "\n",
		}, nil)
		w.Header().Set("Content-Type", "application/zip")
		_, _ = w.Write(zb)
	}))
	defer srv.Close()

	orig := githubAPIBaseURL
	githubAPIBaseURL = srv.URL
	defer func() { githubAPIBaseURL = orig }()

	repo, _, preview, err := PreviewGitHubSkills(context.Background(), srv.Client(), "demo-org/demo-skills")
	if err != nil || repo != "demo-org/demo-skills" || len(preview) != 1 || preview[0].Name != "my-skill" {
		t.Fatalf("PreviewGitHubSkills: repo=%q preview=%+v err=%v", repo, preview, err)
	}

	res, err := InstallSkillsFromGitHub(context.Background(), srv.Client(), "demo-org/demo-skills", []string{"my-skill"}, []string{"codex"}, false)
	if err != nil || len(res.Installed) != 1 {
		t.Fatalf("InstallSkillsFromGitHub: res=%+v err=%v", res, err)
	}

	// Update to v2 in place while preserving agent symlink.
	version = "v2"
	if err := UpdateLapwingSkill(context.Background(), srv.Client(), "my-skill"); err != nil {
		t.Fatalf("UpdateLapwingSkill: %v", err)
	}
	body, err := os.ReadFile(filepath.Join(SkillsDir("codex"), "my-skill", "SKILL.md"))
	if err != nil || !strings.Contains(string(body), "body-v2") {
		t.Fatalf("expected updated v2 content via codex symlink, got %q err=%v", string(body), err)
	}

	// Uninstall must unlink codex and move source dir to skill-backups/.
	if err := UninstallLapwingSkill("my-skill"); err != nil {
		t.Fatalf("UninstallLapwingSkill: %v", err)
	}
	if _, err := os.Lstat(filepath.Join(SkillsDir("codex"), "my-skill")); !os.IsNotExist(err) {
		t.Fatalf("expected codex symlink removed on uninstall, err=%v", err)
	}
	if _, err := os.Stat(filepath.Join(LapwingSkillsDir(), "my-skill")); !os.IsNotExist(err) {
		t.Fatalf("expected ~/.lapwing/skills/my-skill removed on uninstall, err=%v", err)
	}
}

func TestSkillsLocalPreviewAndInstall(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip()
	}
	tmp := t.TempDir()
	t.Setenv("HOME", tmp)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(tmp, ".config"))
	t.Setenv("GATEWAY_DATA_DIR", filepath.Join(tmp, ".lapwing"))

	srcDir := filepath.Join(tmp, "local-src", "custom-skill")
	if err := os.MkdirAll(srcDir, 0o755); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(filepath.Join(srcDir, "SKILL.md"), []byte("---\nname: custom-skill\ndescription: Local demo\n---\n"), 0o644)

	found, err := PreviewLocalSkills(filepath.Join(tmp, "local-src"))
	if err != nil || len(found) != 1 || found[0].Name != "custom-skill" {
		t.Fatalf("PreviewLocalSkills: found=%+v err=%v", found, err)
	}
	res, err := InstallSkillsFromLocal(filepath.Join(tmp, "local-src"), []string{"custom-skill"}, []string{"claude"}, false)
	if err != nil || len(res.Installed) != 1 || res.Installed[0] != "custom-skill" {
		t.Fatalf("InstallSkillsFromLocal: res=%+v err=%v", res, err)
	}
	if _, err := os.Stat(filepath.Join(SkillsDir("claude"), "custom-skill", "SKILL.md")); err != nil {
		t.Fatalf("expected skill readable through claude symlink: %v", err)
	}
}
