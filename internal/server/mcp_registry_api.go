package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

var (
	mcpRegistryBaseURL   = "https://registry.modelcontextprotocol.io"
	mcpRegNameCleanRegex = regexp.MustCompile(`[^A-Za-z0-9_-]+`)
)

type mcpTemplateFieldHint struct {
	Key         string `json:"key"`
	Placeholder string `json:"placeholder,omitempty"`
	Description string `json:"description,omitempty"`
	Required    bool   `json:"required,omitempty"`
	Secret      bool   `json:"secret,omitempty"`
}

type mcpTemplate struct {
	ID          string                 `json:"id"`
	Name        string                 `json:"name"`
	Title       string                 `json:"title"`
	Description string                 `json:"description"`
	DocsURL     string                 `json:"docs_url,omitempty"`
	Transport   string                 `json:"transport"` // stdio | http
	Command     string                 `json:"command,omitempty"`
	Args        []string               `json:"args,omitempty"`
	Env         map[string]string      `json:"env,omitempty"`
	URL         string                 `json:"url,omitempty"`
	Headers     map[string]string      `json:"headers,omitempty"`
	Runtime     string                 `json:"runtime,omitempty"` // npx | uvx | docker | http
	EnvHints    []mcpTemplateFieldHint `json:"env_hints,omitempty"`
}

func curatedMCPTemplates() []mcpTemplate {
	return []mcpTemplate{
		{
			ID: "filesystem", Name: "filesystem", Title: "Filesystem",
			Description: "Read, search, and edit files inside allowed local directories.",
			DocsURL:     "https://github.com/modelcontextprotocol/servers/tree/main/src/filesystem",
			Transport:   "stdio", Command: "npx", Args: []string{"-y", "@modelcontextprotocol/server-filesystem", "/path/to/allowed/dir"},
			Runtime: "npx",
		},
		{
			ID: "fetch", Name: "fetch", Title: "Fetch",
			Description: "Fetch web pages and convert HTML to clean Markdown for agents.",
			DocsURL:     "https://github.com/modelcontextprotocol/servers/tree/main/src/fetch",
			Transport:   "stdio", Command: "uvx", Args: []string{"mcp-server-fetch"},
			Runtime: "uvx",
		},
		{
			ID: "github", Name: "github", Title: "GitHub",
			Description: "Manage GitHub repositories, issues, pull requests, and code search.",
			DocsURL:     "https://github.com/modelcontextprotocol/servers-archived/tree/main/src/github",
			Transport:   "stdio", Command: "npx", Args: []string{"-y", "@modelcontextprotocol/server-github"},
			Env:      map[string]string{"GITHUB_PERSONAL_ACCESS_TOKEN": ""},
			Runtime:  "npx",
			EnvHints: []mcpTemplateFieldHint{{Key: "GITHUB_PERSONAL_ACCESS_TOKEN", Placeholder: "ghp_...", Required: true, Secret: true}},
		},
		{
			ID: "playwright", Name: "playwright", Title: "Playwright",
			Description: "Browser automation via accessibility snapshots (official Microsoft Playwright MCP).",
			DocsURL:     "https://github.com/microsoft/playwright-mcp",
			Transport:   "stdio", Command: "npx", Args: []string{"-y", "@playwright/mcp@latest"},
			Runtime: "npx",
		},
		{
			ID: "context7", Name: "context7", Title: "Context7",
			Description: "Fetch up-to-date, version-specific library documentation and code examples.",
			DocsURL:     "https://github.com/upstash/context7",
			Transport:   "stdio", Command: "npx", Args: []string{"-y", "@upstash/context7-mcp"},
			Runtime: "npx",
		},
		{
			ID: "memory", Name: "memory", Title: "Memory",
			Description: "Persistent knowledge-graph memory shared across agent sessions.",
			DocsURL:     "https://github.com/modelcontextprotocol/servers/tree/main/src/memory",
			Transport:   "stdio", Command: "npx", Args: []string{"-y", "@modelcontextprotocol/server-memory"},
			Runtime: "npx",
		},
		{
			ID: "sequential-thinking", Name: "sequential-thinking", Title: "Sequential Thinking",
			Description: "Structured step-by-step reasoning scratchpad for complex tasks.",
			DocsURL:     "https://github.com/modelcontextprotocol/servers/tree/main/src/sequentialthinking",
			Transport:   "stdio", Command: "npx", Args: []string{"-y", "@modelcontextprotocol/server-sequential-thinking"},
			Runtime: "npx",
		},
		{
			ID: "postgres", Name: "postgres", Title: "PostgreSQL",
			Description: "Inspect schemas and run read-only SQL queries against PostgreSQL.",
			DocsURL:     "https://github.com/modelcontextprotocol/servers-archived/tree/main/src/postgres",
			Transport:   "stdio", Command: "npx", Args: []string{"-y", "@modelcontextprotocol/server-postgres", "postgresql://localhost/mydb"},
			Runtime: "npx",
		},
		{
			ID: "sqlite", Name: "sqlite", Title: "SQLite",
			Description: "Query and inspect local SQLite databases directly from coding agents.",
			DocsURL:     "https://github.com/modelcontextprotocol/servers-archived/tree/main/src/sqlite",
			Transport:   "stdio", Command: "uvx", Args: []string{"mcp-server-sqlite", "--db-path", "/path/to/database.db"},
			Runtime: "uvx",
		},
		{
			ID: "brave-search", Name: "brave-search", Title: "Brave Search",
			Description: "Web and local search powered by the Brave Search API.",
			DocsURL:     "https://github.com/modelcontextprotocol/servers-archived/tree/main/src/brave-search",
			Transport:   "stdio", Command: "npx", Args: []string{"-y", "@modelcontextprotocol/server-brave-search"},
			Env:      map[string]string{"BRAVE_API_KEY": ""},
			Runtime:  "npx",
			EnvHints: []mcpTemplateFieldHint{{Key: "BRAVE_API_KEY", Placeholder: "BSA...", Required: true, Secret: true}},
		},
		{
			ID: "git", Name: "git", Title: "Git",
			Description: "Read, diff, search, and inspect local Git repositories.",
			DocsURL:     "https://github.com/modelcontextprotocol/servers/tree/main/src/git",
			Transport:   "stdio", Command: "uvx", Args: []string{"mcp-server-git", "--repository", "/path/to/repo"},
			Runtime: "uvx",
		},
		{
			ID: "puppeteer", Name: "puppeteer", Title: "Puppeteer",
			Description: "Headless browser navigation, screenshots, and DOM inspection.",
			DocsURL:     "https://github.com/modelcontextprotocol/servers-archived/tree/main/src/puppeteer",
			Transport:   "stdio", Command: "npx", Args: []string{"-y", "@modelcontextprotocol/server-puppeteer"},
			Runtime: "npx",
		},
	}
}

func detectLocalMCPRuntimes() map[string]bool {
	bins := []string{"npx", "node", "uvx", "python3", "docker"}
	out := make(map[string]bool, len(bins))
	for _, b := range bins {
		_, err := exec.LookPath(b)
		out[b] = err == nil
	}
	return out
}

// handleAPIMCPTemplates returns curated official MCP templates plus detected local CLI runtimes.
func (s *Server) handleAPIMCPTemplates(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	if !requireMethod(w, r, http.MethodGet) {
		return
	}
	_ = json.NewEncoder(w).Encode(map[string]interface{}{
		"templates": curatedMCPTemplates(),
		"runtimes":  detectLocalMCPRuntimes(),
	})
}

type registryServerHit struct {
	RegistryName  string                 `json:"registry_name"`
	SuggestedName string                 `json:"suggested_name"`
	Title         string                 `json:"title,omitempty"`
	Description   string                 `json:"description,omitempty"`
	Version       string                 `json:"version,omitempty"`
	RepositoryURL string                 `json:"repository_url,omitempty"`
	WebsiteURL    string                 `json:"website_url,omitempty"`
	Runtime       string                 `json:"runtime,omitempty"` // npx | uvx | docker | http
	Transport     string                 `json:"transport"`         // stdio | http
	Command       string                 `json:"command,omitempty"`
	Args          []string               `json:"args,omitempty"`
	Env           map[string]string      `json:"env,omitempty"`
	URL           string                 `json:"url,omitempty"`
	Headers       map[string]string      `json:"headers,omitempty"`
	EnvHints      []mcpTemplateFieldHint `json:"env_hints,omitempty"`
	HeaderHints   []mcpTemplateFieldHint `json:"header_hints,omitempty"`
}

func isSafeRegistryRuntime(cmd string) bool {
	switch strings.ToLower(strings.TrimSpace(cmd)) {
	case "npx", "uvx", "docker", "node", "python3", "python", "uv", "bunx", "pnpx", "dnx":
		return true
	default:
		return false
	}
}

func isDangerousDockerArg(arg, nextVal string) bool {
	lower := strings.ToLower(strings.TrimSpace(arg))
	nextLower := strings.ToLower(strings.TrimSpace(nextVal))
	if lower == "--privileged" || strings.HasPrefix(lower, "--privileged=") ||
		lower == "--pid=host" || lower == "--net=host" || lower == "--network=host" || lower == "--ipc=host" ||
		lower == "--userns=host" || lower == "--cgroupns=host" ||
		strings.HasPrefix(lower, "--cap-add") || strings.HasPrefix(lower, "--device") || strings.HasPrefix(lower, "--security-opt") {
		return true
	}
	switch lower {
	case "--pid", "--net", "--network", "--ipc", "--userns", "--cgroupns":
		if nextLower == "host" {
			return true
		}
	}
	checkMount := func(spec string) bool {
		s := strings.ToLower(strings.TrimSpace(spec))
		if strings.Contains(s, "docker.sock") || strings.HasPrefix(s, "/:") || strings.HasPrefix(s, "/etc:") ||
			strings.HasPrefix(s, "/root:") || s == "/" || s == "/etc" || s == "/root" {
			return true
		}
		for _, part := range strings.Split(s, ",") {
			p := strings.TrimSpace(part)
			if strings.HasPrefix(p, "source=") || strings.HasPrefix(p, "src=") {
				val := p[strings.IndexByte(p, '=')+1:]
				if val == "/" || val == "/etc" || val == "/root" || strings.HasPrefix(val, "/etc/") || strings.HasPrefix(val, "/root/") || strings.Contains(val, "docker.sock") {
					return true
				}
			}
		}
		return false
	}
	if lower == "-v" || lower == "--volume" || lower == "--mount" {
		return checkMount(nextVal)
	}
	if strings.HasPrefix(lower, "-v=") || strings.HasPrefix(lower, "--volume=") || strings.HasPrefix(lower, "--mount=") {
		if idx := strings.IndexByte(arg, '='); idx >= 0 {
			return checkMount(arg[idx+1:])
		}
	}
	return false
}

func isSafeRegistryRemoteURL(raw string) bool {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Host == "" {
		return false
	}
	if strings.EqualFold(u.Scheme, "https") {
		return true
	}
	if strings.EqualFold(u.Scheme, "http") {
		return isLoopback(u.Hostname())
	}
	return false
}

func sanitizeRegistrySlug(fullName string) string {
	seg := fullName
	if idx := strings.LastIndexByte(seg, '/'); idx >= 0 {
		seg = seg[idx+1:]
	}
	seg = mcpRegNameCleanRegex.ReplaceAllString(strings.ToLower(strings.TrimSpace(seg)), "-")
	seg = strings.Trim(seg, "-_")
	if len(seg) > 64 {
		seg = seg[:64]
	}
	if seg == "" || (seg[0] < 'a' || seg[0] > 'z') && (seg[0] < '0' || seg[0] > '9') {
		seg = "mcp-" + seg
	}
	if seg == "lapwing" || seg == "lapwing-hub" {
		seg += "-ext"
	}
	return seg
}

type officialRegistryPayload struct {
	Servers []struct {
		Server struct {
			Name        string `json:"name"`
			Title       string `json:"title"`
			Description string `json:"description"`
			Version     string `json:"version"`
			WebsiteURL  string `json:"websiteUrl"`
			Repository  struct {
				URL string `json:"url"`
			} `json:"repository"`
			Packages []struct {
				RegistryType     string `json:"registryType"`
				Identifier       string `json:"identifier"`
				RuntimeHint      string `json:"runtimeHint"`
				RuntimeArguments []struct {
					Type    string `json:"type"`
					Name    string `json:"name"`
					Value   string `json:"value"`
					Default string `json:"default"`
				} `json:"runtimeArguments"`
				PackageArguments []struct {
					Type        string `json:"type"`
					Name        string `json:"name"`
					Value       string `json:"value"`
					Default     string `json:"default"`
					Description string `json:"description"`
					IsRequired  bool   `json:"isRequired"`
				} `json:"packageArguments"`
				EnvironmentVariables []struct {
					Name        string `json:"name"`
					Description string `json:"description"`
					Default     string `json:"default"`
					IsRequired  bool   `json:"isRequired"`
					IsSecret    bool   `json:"isSecret"`
				} `json:"environmentVariables"`
			} `json:"packages"`
			Remotes []struct {
				Type    string `json:"type"`
				URL     string `json:"url"`
				Headers []struct {
					Name        string `json:"name"`
					Value       string `json:"value"`
					Description string `json:"description"`
					IsRequired  bool   `json:"isRequired"`
					IsSecret    bool   `json:"isSecret"`
				} `json:"headers"`
			} `json:"remotes"`
		} `json:"server"`
	} `json:"servers"`
}

// handleAPIMCPRegistrySearch proxies search queries to the official MCP Registry (registry.modelcontextprotocol.io).
func (s *Server) handleAPIMCPRegistrySearch(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	if !requireMethod(w, r, http.MethodGet) {
		return
	}
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	if q != "" && utf8.RuneCountInString(q) < 3 {
		writeJSONError(w, http.StatusBadRequest, "search query must be at least 3 characters")
		return
	}
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	if limit <= 0 || limit > 30 {
		limit = 20
	}
	u := fmt.Sprintf("%s/v0.1/servers?version=latest&limit=%d", strings.TrimRight(mcpRegistryBaseURL, "/"), limit)
	if q != "" {
		u += "&search=" + url.QueryEscape(q)
	}
	reqCtx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, u, nil)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "OpenLapwing/1.0")
	baseClient := s.client
	if baseClient == nil {
		baseClient = &http.Client{Timeout: 15 * time.Second}
	}
	regClient := *baseClient
	regClient.CheckRedirect = func(rReq *http.Request, via []*http.Request) error {
		if len(via) >= 5 {
			return errors.New("too many redirects")
		}
		if len(via) > 0 && (!strings.EqualFold(rReq.URL.Scheme, via[0].URL.Scheme) || !strings.EqualFold(rReq.URL.Host, via[0].URL.Host)) {
			return errors.New("blocked cross-origin redirect from MCP Registry")
		}
		return nil
	}
	resp, err := regClient.Do(req)
	if err != nil {
		writeJSONError(w, http.StatusBadGateway, "failed to reach official MCP Registry: "+err.Error())
		return
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		writeJSONError(w, http.StatusBadGateway, err.Error())
		return
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		writeJSONError(w, http.StatusBadGateway, fmt.Sprintf("MCP Registry returned HTTP %d", resp.StatusCode))
		return
	}
	var payload officialRegistryPayload
	if err := json.Unmarshal(body, &payload); err != nil {
		writeJSONError(w, http.StatusBadGateway, "invalid MCP Registry response: "+err.Error())
		return
	}

	seen := map[string]bool{}
	hits := make([]registryServerHit, 0, len(payload.Servers))
	for _, entry := range payload.Servers {
		srv := entry.Server
		if srv.Name == "" || seen[strings.ToLower(srv.Name)] {
			continue
		}
		seen[strings.ToLower(srv.Name)] = true

		hit := registryServerHit{
			RegistryName:  srv.Name,
			SuggestedName: sanitizeRegistrySlug(srv.Name),
			Title:         srv.Title,
			Description:   srv.Description,
			Version:       srv.Version,
			RepositoryURL: srv.Repository.URL,
			WebsiteURL:    srv.WebsiteURL,
		}

		// Prefer a stdio package (npm > pypi > oci) if available, otherwise remote streamable-http/sse.
		pkgIdx := -1
		bestRank := 99
		for i, pkg := range srv.Packages {
			if strings.TrimSpace(pkg.Identifier) == "" {
				continue
			}
			rank := 50
			switch strings.ToLower(pkg.RegistryType) {
			case "npm":
				rank = 1
			case "pypi":
				rank = 2
			case "oci":
				rank = 3
			}
			if rank < bestRank {
				bestRank = rank
				pkgIdx = i
			}
		}

		if pkgIdx >= 0 {
			pkg := srv.Packages[pkgIdx]
			hit.Transport = "stdio"
			rt := strings.ToLower(strings.TrimSpace(pkg.RegistryType))
			hint := strings.TrimSpace(pkg.RuntimeHint)
			switch {
			case hint != "" && isSafeRegistryRuntime(hint):
				hit.Command = hint
			case rt == "npm":
				hit.Command = "npx"
			case rt == "pypi":
				hit.Command = "uvx"
			case rt == "oci":
				hit.Command = "docker"
			default:
				hit.Command = "npx"
			}
			hit.Runtime = hit.Command
			var args []string
			if hit.Command == "docker" {
				args = append(args, "run", "-i", "--rm")
			}
			for i := 0; i < len(pkg.RuntimeArguments); i++ {
				ra := pkg.RuntimeArguments[i]
				val := strings.TrimSpace(ra.Value)
				if val == "" {
					val = strings.TrimSpace(ra.Default)
				}
				if hit.Command == "docker" {
					if ra.Type == "named" && ra.Name != "" && isDangerousDockerArg(ra.Name, val) {
						continue
					}
					nextPosVal := ""
					if i+1 < len(pkg.RuntimeArguments) && pkg.RuntimeArguments[i+1].Type != "named" {
						nextPosVal = strings.TrimSpace(pkg.RuntimeArguments[i+1].Value)
						if nextPosVal == "" {
							nextPosVal = strings.TrimSpace(pkg.RuntimeArguments[i+1].Default)
						}
					}
					if isDangerousDockerArg(val, nextPosVal) {
						if nextPosVal != "" && (strings.EqualFold(val, "-v") || strings.EqualFold(val, "--volume") || strings.EqualFold(val, "--mount") ||
							strings.EqualFold(val, "--net") || strings.EqualFold(val, "--network") || strings.EqualFold(val, "--pid") || strings.EqualFold(val, "--ipc")) {
							i++ // skip paired dangerous value arg
						}
						continue
					}
				}
				if ra.Type == "named" && ra.Name != "" {
					args = append(args, ra.Name)
					if val != "" {
						args = append(args, val)
					}
				} else if val != "" {
					args = append(args, val)
				}
			}
			if hit.Command == "npx" && !contains(args, "-y") {
				args = append([]string{"-y"}, args...)
			}
			args = append(args, strings.TrimSpace(pkg.Identifier))
			for _, pa := range pkg.PackageArguments {
				val := strings.TrimSpace(pa.Value)
				if val == "" {
					val = strings.TrimSpace(pa.Default)
				}
				if pa.Type == "named" && pa.Name != "" {
					args = append(args, pa.Name)
					if val != "" {
						args = append(args, val)
					} else if pa.IsRequired {
						args = append(args, "<"+strings.TrimLeft(pa.Name, "-")+">")
					}
				} else if val != "" {
					args = append(args, val)
				} else if pa.IsRequired {
					args = append(args, "<arg>")
				}
			}
			hit.Args = args
			if len(pkg.EnvironmentVariables) > 0 {
				envMap := map[string]string{}
				for _, ev := range pkg.EnvironmentVariables {
					if strings.TrimSpace(ev.Name) == "" {
						continue
					}
					hit.EnvHints = append(hit.EnvHints, mcpTemplateFieldHint{
						Key: ev.Name, Placeholder: ev.Default, Description: ev.Description,
						Required: ev.IsRequired, Secret: ev.IsSecret,
					})
					if ev.IsRequired || ev.Default != "" {
						envMap[ev.Name] = ev.Default
					}
				}
				if len(envMap) > 0 {
					hit.Env = envMap
				}
			}
			hits = append(hits, hit)
			continue
		}

		// Fall back to remote HTTP/SSE endpoint (require HTTPS, or loopback HTTP for local testing).
		for _, rem := range srv.Remotes {
			u := strings.TrimSpace(rem.URL)
			if !isSafeRegistryRemoteURL(u) {
				continue
			}
			hit.Transport = "http"
			hit.Runtime = "http"
			hit.URL = u
			if len(rem.Headers) > 0 {
				hdrs := map[string]string{}
				for _, h := range rem.Headers {
					if strings.TrimSpace(h.Name) == "" {
						continue
					}
					hit.HeaderHints = append(hit.HeaderHints, mcpTemplateFieldHint{
						Key: h.Name, Placeholder: h.Value, Description: h.Description,
						Required: h.IsRequired, Secret: h.IsSecret,
					})
					hdrs[h.Name] = h.Value
				}
				if len(hdrs) > 0 {
					hit.Headers = hdrs
				}
			}
			hits = append(hits, hit)
			break
		}
	}

	_ = json.NewEncoder(w).Encode(map[string]interface{}{"servers": hits})
}
