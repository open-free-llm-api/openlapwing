package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestMCPTemplatesAndRegistryAPI(t *testing.T) {
	_, _, do := newMCPLibraryTestServer(t)

	// 1. Curated templates + local runtime map.
	if rr := do(http.MethodPost, "/api/mcp/templates", ""); rr.Code != http.StatusMethodNotAllowed {
		t.Fatalf("POST /api/mcp/templates = %d want 405", rr.Code)
	}
	rrTpl := do(http.MethodGet, "/api/mcp/templates", "")
	if rrTpl.Code != http.StatusOK {
		t.Fatalf("GET /api/mcp/templates = %d %s", rrTpl.Code, rrTpl.Body.String())
	}
	var tplResp struct {
		Templates []mcpTemplate   `json:"templates"`
		Runtimes  map[string]bool `json:"runtimes"`
	}
	if err := json.Unmarshal(rrTpl.Body.Bytes(), &tplResp); err != nil {
		t.Fatalf("decode templates: %v", err)
	}
	if len(tplResp.Templates) < 10 {
		t.Fatalf("expected at least 10 curated templates, got %d", len(tplResp.Templates))
	}
	for _, bin := range []string{"npx", "node", "uvx", "python3", "docker"} {
		if _, ok := tplResp.Runtimes[bin]; !ok {
			t.Fatalf("expected runtime check entry for %q", bin)
		}
	}

	// 2. Official MCP Registry proxy (mocked offline).
	mockReg := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v0.1/servers" {
			http.NotFound(w, r)
			return
		}
		if r.URL.Query().Get("search") == "upstream-error" {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
			"servers": [
				{
					"server": {
						"name": "io.github.modelcontextprotocol/github",
						"title": "GitHub MCP",
						"description": "GitHub tools",
						"version": "1.0.0",
						"repository": {"url": "https://github.com/modelcontextprotocol/servers"},
						"packages": [{
							"registryType": "npm",
							"identifier": "@modelcontextprotocol/server-github",
							"runtimeHint": "npx",
							"environmentVariables": [{
								"name": "GITHUB_PERSONAL_ACCESS_TOKEN",
								"description": "PAT",
								"isRequired": true,
								"isSecret": true
							}]
						}]
					}
				},
				{
					"server": {
						"name": "io.github.modelcontextprotocol/fetch",
						"title": "Fetch MCP",
						"description": "Fetch web pages",
						"version": "0.5.0",
						"packages": [{
							"registryType": "pypi",
							"identifier": "mcp-server-fetch"
						}]
					}
				},
				{
					"server": {
						"name": "io.github.example/postgres-oci",
						"description": "Docker postgres",
						"packages": [{
							"registryType": "oci",
							"identifier": "mcp/postgres:latest"
						}]
					}
				},
				{
					"server": {
						"name": "com.example/remote-api",
						"title": "Remote HTTP",
						"description": "Hosted MCP",
						"remotes": [{
							"type": "streamable-http",
							"url": "https://mcp.example.com/v1",
							"headers": [{
								"name": "Authorization",
								"isRequired": true,
								"isSecret": true
							}]
						}]
					}
				}
			]
		}`))
	}))
	defer mockReg.Close()

	origBase := mcpRegistryBaseURL
	mcpRegistryBaseURL = mockReg.URL
	defer func() { mcpRegistryBaseURL = origBase }()

	// Method guard & min 3 chars guard.
	if rr := do(http.MethodPost, "/api/mcp/registry/search?q=git", ""); rr.Code != http.StatusMethodNotAllowed {
		t.Fatalf("POST registry search = %d want 405", rr.Code)
	}
	if rr := do(http.MethodGet, "/api/mcp/registry/search?q=ab", ""); rr.Code != http.StatusBadRequest {
		t.Fatalf("short query = %d want 400", rr.Code)
	}
	if rr := do(http.MethodGet, "/api/mcp/registry/search?q=upstream-error", ""); rr.Code != http.StatusBadGateway {
		t.Fatalf("upstream 500 = %d want 502", rr.Code)
	}

	rrSearch := do(http.MethodGet, "/api/mcp/registry/search?q=github", "")
	if rrSearch.Code != http.StatusOK {
		t.Fatalf("GET registry search = %d %s", rrSearch.Code, rrSearch.Body.String())
	}
	var regResp struct {
		Servers []registryServerHit `json:"servers"`
	}
	if err := json.Unmarshal(rrSearch.Body.Bytes(), &regResp); err != nil {
		t.Fatalf("decode registry search: %v", err)
	}
	if len(regResp.Servers) != 4 {
		t.Fatalf("expected 4 servers, got %d: %+v", len(regResp.Servers), regResp.Servers)
	}

	// Verify npm -> npx, pypi -> uvx, oci -> docker, remote -> http.
	npmSrv := regResp.Servers[0]
	if npmSrv.Transport != "stdio" || npmSrv.Command != "npx" || npmSrv.Runtime != "npx" || len(npmSrv.EnvHints) != 1 {
		t.Fatalf("unexpected npm hit: %+v", npmSrv)
	}
	pySrv := regResp.Servers[1]
	if pySrv.Transport != "stdio" || pySrv.Command != "uvx" || pySrv.Runtime != "uvx" {
		t.Fatalf("unexpected pypi hit: %+v", pySrv)
	}
	ociSrv := regResp.Servers[2]
	if ociSrv.Transport != "stdio" || ociSrv.Command != "docker" || ociSrv.Runtime != "docker" {
		t.Fatalf("unexpected oci hit: %+v", ociSrv)
	}
	httpSrv := regResp.Servers[3]
	if httpSrv.Transport != "http" || httpSrv.URL != "https://mcp.example.com/v1" || len(httpSrv.HeaderHints) != 1 {
		t.Fatalf("unexpected remote hit: %+v", httpSrv)
	}
}
