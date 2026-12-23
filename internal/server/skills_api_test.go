package server

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/open-free-llm-api/lapwing/internal/agent"
)

func TestSkillsAPI(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip()
	}
	_, _, do := newMCPLibraryTestServer(t)
	dir := agent.SkillsDir("claude")
	_ = os.MkdirAll(filepath.Join(dir, "demo"), 0o755)
	_ = os.WriteFile(filepath.Join(dir, "demo", "SKILL.md"), []byte("---\ndescription: d\n---\n"), 0o644)

	v := decodeBody(t, do(http.MethodGet, "/api/skills", ""))
	skillsList := v["skills"].([]interface{})
	if len(v["agents"].([]interface{})) != 7 || len(skillsList) != 2 {
		t.Fatalf("view: %+v", v)
	}
	if first := skillsList[0].(map[string]interface{}); first["name"] != agent.BuiltinMultimodalSkillName || first["builtin"] != true {
		t.Fatalf("expected built-in skill pinned first, got %+v", first)
	}
	// Built-in skill can be toggled on/off per agent and cannot be uninstalled.
	if rr := do(http.MethodPost, "/api/skills/toggle", `{"name":"lapwing-multimodal","agent_id":"codex","enabled":true}`); rr.Code != 200 {
		t.Fatalf("enable built-in skill: %d %s", rr.Code, rr.Body.String())
	}
	if rr := do(http.MethodPost, "/api/skills/uninstall", `{"name":"lapwing-multimodal"}`); rr.Code != http.StatusBadRequest {
		t.Fatalf("uninstall built-in skill should return 400, got %d", rr.Code)
	}
	if rr := do(http.MethodPost, "/api/skills/toggle", `{"name":"lapwing-multimodal","agent_id":"codex","enabled":false}`); rr.Code != 200 {
		t.Fatalf("disable built-in skill: %d %s", rr.Code, rr.Body.String())
	}
	if rr := do(http.MethodPost, "/api/skills", ""); rr.Code != http.StatusMethodNotAllowed {
		t.Fatalf("POST /api/skills: %d", rr.Code)
	}
	if rr := do(http.MethodPost, "/api/skills/toggle", `{"name":"demo","agent_id":"codex","enabled":true}`); rr.Code != 200 {
		t.Fatalf("enable: %s", rr.Body.String())
	}
	if rr := do(http.MethodPost, "/api/skills/toggle", `{"name":"demo","agent_id":"codex","enabled":false}`); rr.Code != 200 {
		t.Fatalf("disable: %s", rr.Body.String())
	}
	// Real folder needs confirmation (409), then succeeds with confirm.
	if rr := do(http.MethodPost, "/api/skills/toggle", `{"name":"demo","agent_id":"claude","enabled":false}`); rr.Code != http.StatusConflict {
		t.Fatalf("expected 409: %d", rr.Code)
	}
	if rr := do(http.MethodPost, "/api/skills/toggle", `{"name":"demo","agent_id":"claude","enabled":false,"confirm":true}`); rr.Code != 200 {
		t.Fatalf("confirmed disable: %s", rr.Body.String())
	}
	// Real folder adopted into ~/.lapwing/skills/ stays visible, keeps dependents intact, and can be re-enabled.
	adoptDir := filepath.Join(agent.SkillsDir("claude"), "adopt-demo")
	_ = os.MkdirAll(adoptDir, 0o755)
	_ = os.WriteFile(filepath.Join(adoptDir, "SKILL.md"), []byte("---\ndescription: adopt\n---\n"), 0o644)
	_ = os.MkdirAll(agent.SkillsDir("codex"), 0o755)
	if err := os.Symlink(adoptDir, filepath.Join(agent.SkillsDir("codex"), "adopt-demo")); err != nil {
		t.Fatal(err)
	}
	if rr := do(http.MethodPost, "/api/skills/toggle", `{"name":"adopt-demo","agent_id":"claude","enabled":false}`); rr.Code != http.StatusConflict {
		t.Fatalf("expected 409 before adopt: %d", rr.Code)
	}
	if rr := do(http.MethodPost, "/api/skills/toggle", `{"name":"adopt-demo","agent_id":"claude","enabled":false,"adopt":true}`); rr.Code != 200 {
		t.Fatalf("adopt disable failed: %d %s", rr.Code, rr.Body.String())
	}
	afterAdopt := decodeBody(t, do(http.MethodGet, "/api/skills", ""))
	foundAdopted := false
	for _, raw := range afterAdopt["skills"].([]interface{}) {
		item := raw.(map[string]interface{})
		if item["name"] == "adopt-demo" {
			foundAdopted = true
			cells := item["cells"].(map[string]interface{})
			claudeCell := cells["claude"].(map[string]interface{})
			codexCell := cells["codex"].(map[string]interface{})
			if item["managed_by"] != "lapwing" || claudeCell["present"] != false || codexCell["present"] != true || codexCell["broken"] == true {
				t.Fatalf("unexpected adopted view: %+v", item)
			}
		}
	}
	if !foundAdopted {
		t.Fatal("adopt-demo disappeared from /api/skills after adopt")
	}
	if rr := do(http.MethodPost, "/api/skills/toggle", `{"name":"adopt-demo","agent_id":"claude","enabled":true}`); rr.Code != 200 {
		t.Fatalf("re-enable adopted skill failed: %d %s", rr.Code, rr.Body.String())
	}
	// Disabling with adopt:true on a symlink unlinks cleanly; conflict returns 409; bad agent returns 400.
	if rr := do(http.MethodPost, "/api/skills/toggle", `{"name":"adopt-demo","agent_id":"claude","enabled":false,"adopt":true}`); rr.Code != 200 {
		t.Fatalf("adopt disable on symlink failed: %d %s", rr.Code, rr.Body.String())
	}
	dupDir := filepath.Join(agent.SkillsDir("claude"), "adopt-demo")
	_ = os.MkdirAll(dupDir, 0o755)
	_ = os.WriteFile(filepath.Join(dupDir, "SKILL.md"), []byte("---\ndescription: conflict\n---\n"), 0o644)
	if rr := do(http.MethodPost, "/api/skills/toggle", `{"name":"adopt-demo","agent_id":"claude","enabled":false,"adopt":true}`); rr.Code != http.StatusConflict {
		t.Fatalf("expected 409 on adopt conflict, got %d %s", rr.Code, rr.Body.String())
	}
	if rr := do(http.MethodPost, "/api/skills/toggle", `{"name":"adopt-demo","agent_id":"cursor","enabled":false,"adopt":true}`); rr.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 on unsupported agent, got %d %s", rr.Code, rr.Body.String())
	}
	for body, want := range map[string]int{
		`{"name":"demo","agent_id":"cursor","enabled":true}`: 400,
		`{"name":"ghost","agent_id":"codex","enabled":true}`: 400,
		`{bad`: 400,
	} {
		if rr := do(http.MethodPost, "/api/skills/toggle", body); rr.Code != want {
			t.Fatalf("%s = %d want %d", body, rr.Code, want)
		}
	}
	if rr := do(http.MethodGet, "/api/skills/toggle", ""); rr.Code != http.StatusMethodNotAllowed {
		t.Fatalf("GET toggle: %d", rr.Code)
	}

	// Relink endpoint: standalone copy in claude -> symlink to codex source.
	writeFile := func(dir, name string) {
		_ = os.MkdirAll(filepath.Join(dir, name), 0o755)
		_ = os.WriteFile(filepath.Join(dir, name, "SKILL.md"), []byte("---\ndescription: x\n---\n"), 0o644)
	}
	writeFile(agent.SkillsDir("codex"), "copy-skill")
	writeFile(agent.SkillsDir("claude"), "copy-skill")
	// Make codex the source via a dependent symlink in agy.
	_ = agent.EnableSkill("copy-skill", "agy")
	if rr := do(http.MethodPost, "/api/skills/relink", `{"name":"copy-skill","agent_id":"claude"}`); rr.Code != 200 {
		t.Fatalf("relink claude failed: %d %s", rr.Code, rr.Body.String())
	}
	if rr := do(http.MethodGet, "/api/skills/relink", ""); rr.Code != http.StatusMethodNotAllowed {
		t.Fatalf("GET relink: %d", rr.Code)
	}
	for body, want := range map[string]int{
		`{"name":"copy-skill","agent_id":"cursor"}`: 400,
		`{"name":"missing","agent_id":"codex"}`:     400,
		`{bad`:                                      400,
	} {
		if rr := do(http.MethodPost, "/api/skills/relink", body); rr.Code != want {
			t.Fatalf("relink %s = %d want %d", body, rr.Code, want)
		}
	}
}

func makeZipBytesForAPI(t *testing.T, files map[string]string) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for name, content := range files {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = w.Write([]byte(content))
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestSkillsInstallUpdateUninstallAPI(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip()
	}
	srv, handler, do := newMCPLibraryTestServer(t)

	// Stub srv.client so skills.sh and github.com zipball calls run fully offline.
	ghVersion := "v1"
	srv.client = &http.Client{
		Transport: responseTransport(func(req *http.Request) (*http.Response, error) {
			switch {
			case req.URL.Host == "skills.sh" && req.URL.Path == "/api/search":
				return &http.Response{
					StatusCode: http.StatusOK,
					Header:     http.Header{"Content-Type": []string{"application/json"}},
					Body:       io.NopCloser(strings.NewReader(`{"skills":[{"id":"demo/repo/seo","source":"demo/repo","skillId":"seo","name":"seo","installs":42}]}`)),
				}, nil
			case req.URL.Host == "api.github.com" && strings.HasPrefix(req.URL.Path, "/repos/demo/repo/zipball"):
				zb := makeZipBytesForAPI(t, map[string]string{
					"repo-main/skills/seo/SKILL.md": "---\nname: seo\ndescription: SEO " + ghVersion + "\n---\nbody-" + ghVersion + "\n",
				})
				return &http.Response{
					StatusCode: http.StatusOK,
					Header:     http.Header{"Content-Type": []string{"application/zip"}},
					Body:       io.NopCloser(bytes.NewReader(zb)),
				}, nil
			default:
				return &http.Response{
					StatusCode: http.StatusNotFound,
					Header:     make(http.Header),
					Body:       io.NopCloser(strings.NewReader("not found")),
				}, nil
			}
		}),
	}

	// 1. Search endpoint
	if rr := do(http.MethodPost, "/api/skills/search?q=seo", ""); rr.Code != http.StatusMethodNotAllowed {
		t.Fatalf("POST search = %d want 405", rr.Code)
	}
	rrSearch := do(http.MethodGet, "/api/skills/search?q=seo", "")
	if rrSearch.Code != http.StatusOK || !strings.Contains(rrSearch.Body.String(), `"installable":true`) {
		t.Fatalf("GET /api/skills/search = %d %s", rrSearch.Code, rrSearch.Body.String())
	}

	// 2. Preview & Install from GitHub
	rrPrev := do(http.MethodPost, "/api/skills/preview", `{"source_type":"github","input":"demo/repo"}`)
	if rrPrev.Code != http.StatusOK || !strings.Contains(rrPrev.Body.String(), `"name":"seo"`) {
		t.Fatalf("preview github = %d %s", rrPrev.Code, rrPrev.Body.String())
	}
	rrInst := do(http.MethodPost, "/api/skills/install", `{"source_type":"github","input":"demo/repo","selected":["seo"],"agents":["codex"]}`)
	if rrInst.Code != http.StatusOK || !strings.Contains(rrInst.Body.String(), `"installed":["seo"]`) {
		t.Fatalf("install github = %d %s", rrInst.Code, rrInst.Body.String())
	}

	// 3. Update from GitHub
	ghVersion = "v2"
	rrUpd := do(http.MethodPost, "/api/skills/update", `{"name":"seo"}`)
	if rrUpd.Code != http.StatusOK {
		t.Fatalf("update = %d %s", rrUpd.Code, rrUpd.Body.String())
	}
	rawMD, err := os.ReadFile(filepath.Join(agent.SkillsDir("codex"), "seo", "SKILL.md"))
	if err != nil || !strings.Contains(string(rawMD), "body-v2") {
		t.Fatalf("expected updated body-v2, got %q err=%v", string(rawMD), err)
	}

	// 4. Uninstall
	rrUninst := do(http.MethodPost, "/api/skills/uninstall", `{"name":"seo"}`)
	if rrUninst.Code != http.StatusOK {
		t.Fatalf("uninstall = %d %s", rrUninst.Code, rrUninst.Body.String())
	}

	// 5. Multipart ZIP preview + install
	zipBytes := makeZipBytesForAPI(t, map[string]string{
		"bundle/zip-skill/SKILL.md": "---\nname: zip-skill\ndescription: from zip\n---\n",
	})
	postMultipart := func(path string, extra map[string]string) *httptest.ResponseRecorder {
		var body bytes.Buffer
		mw := multipart.NewWriter(&body)
		fw, err := mw.CreateFormFile("file", "skills.zip")
		if err != nil {
			t.Fatal(err)
		}
		_, _ = fw.Write(zipBytes)
		for k, v := range extra {
			_ = mw.WriteField(k, v)
		}
		_ = mw.Close()
		req := newLocalReq(http.MethodPost, path, &body)
		req.Header.Set("Content-Type", mw.FormDataContentType())
		rr := httptest.NewRecorder()
		handler.ServeHTTP(rr, req)
		return rr
	}
	rrZipPrev := postMultipart("/api/skills/preview", nil)
	if rrZipPrev.Code != http.StatusOK || !strings.Contains(rrZipPrev.Body.String(), `"zip-skill"`) {
		t.Fatalf("zip preview = %d %s", rrZipPrev.Code, rrZipPrev.Body.String())
	}
	rrZipInst := postMultipart("/api/skills/install", map[string]string{
		"selected": `["zip-skill"]`,
		"agents":   `["claude"]`,
	})
	if rrZipInst.Code != http.StatusOK {
		t.Fatalf("zip install = %d %s", rrZipInst.Code, rrZipInst.Body.String())
	}
	var zipRes struct {
		OK        bool     `json:"ok"`
		Installed []string `json:"installed"`
	}
	if err := json.Unmarshal(rrZipInst.Body.Bytes(), &zipRes); err != nil || !zipRes.OK || len(zipRes.Installed) != 1 {
		t.Fatalf("unexpected zip install response: %s", rrZipInst.Body.String())
	}

	// 6. Local folder preview + install
	localDir := filepath.Join(t.TempDir(), "local-skill")
	_ = os.MkdirAll(localDir, 0o755)
	_ = os.WriteFile(filepath.Join(localDir, "SKILL.md"), []byte("---\nname: local-skill\ndescription: local\n---\n"), 0o644)
	bodyLocal, _ := json.Marshal(map[string]interface{}{
		"source_type": "local",
		"input":       localDir,
		"selected":    []string{"local-skill"},
		"agents":      []string{"codex"},
	})
	rrLocPrev := do(http.MethodPost, "/api/skills/preview", string(bodyLocal))
	if rrLocPrev.Code != http.StatusOK || !strings.Contains(rrLocPrev.Body.String(), `"local-skill"`) {
		t.Fatalf("local preview = %d %s", rrLocPrev.Code, rrLocPrev.Body.String())
	}
	rrLocInst := do(http.MethodPost, "/api/skills/install", string(bodyLocal))
	if rrLocInst.Code != http.StatusOK || !strings.Contains(rrLocInst.Body.String(), `"installed":["local-skill"]`) {
		t.Fatalf("local install = %d %s", rrLocInst.Code, rrLocInst.Body.String())
	}
}
