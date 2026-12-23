package server

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"

	"github.com/open-free-llm-api/lapwing/internal/agent"
)

func (s *Server) canonicalGatewayBaseURL() (string, bool) {
	base := strings.TrimSuffix(s.canonicalMCPEndpoint(), "/mcp")
	cfg := s.GetConfig()
	hasAPIKey := cfg != nil && strings.TrimSpace(cfg.APIKey) != ""
	return base, hasAPIKey
}

// handleAPISkills returns the discovered skills matrix (skills x agents) with the built-in multimodal skill pinned first.
func (s *Server) handleAPISkills(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	if !requireMethod(w, r, http.MethodGet) {
		return
	}
	baseURL, hasAPIKey := s.canonicalGatewayBaseURL()
	agents, skills := agent.ScanSkillsWithBuiltin(baseURL, hasAPIKey)
	_ = json.NewEncoder(w).Encode(map[string]interface{}{
		"agents":                agents,
		"skills":                skills,
		"builtin_skill_name":    agent.BuiltinMultimodalSkillName,
		"builtin_skill_content": agent.RenderBuiltinMultimodalSkillMD(baseURL, hasAPIKey),
	})
}

// handleAPISkillsToggle links/unlinks one skill for one agent.
func (s *Server) handleAPISkillsToggle(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	if !requireMethod(w, r, http.MethodPost) {
		return
	}
	var req struct {
		Name    string `json:"name"`
		AgentID string `json:"agent_id"`
		Enabled bool   `json:"enabled"`
		Confirm bool   `json:"confirm"`
		Adopt   bool   `json:"adopt"`
	}
	if !decodeMCPBody(w, r, &req) {
		return
	}
	if agent.SkillsDir(req.AgentID) == "" {
		writeJSONError(w, http.StatusBadRequest, fmt.Sprintf("unsupported agent %q", req.AgentID))
		return
	}
	var err error
	if req.Enabled {
		if req.Name == agent.BuiltinMultimodalSkillName {
			baseURL, hasAPIKey := s.canonicalGatewayBaseURL()
			if _, ensureErr := agent.EnsureBuiltinMultimodalSkill(baseURL, hasAPIKey); ensureErr != nil {
				writeJSONError(w, http.StatusInternalServerError, ensureErr.Error())
				return
			}
		}
		err = agent.EnableSkill(req.Name, req.AgentID)
	} else if req.Adopt {
		err = agent.AdoptAndDisableSkill(req.Name, req.AgentID)
	} else {
		err = agent.DisableSkill(req.Name, req.AgentID, req.Confirm)
	}
	switch {
	case err == nil:
		_ = json.NewEncoder(w).Encode(map[string]interface{}{"ok": true})
	case errors.Is(err, agent.ErrSkillIsRealDir), errors.Is(err, agent.ErrSkillConflict):
		writeJSONError(w, http.StatusConflict, err.Error())
	default:
		writeJSONError(w, http.StatusBadRequest, err.Error())
	}
}

// handleAPISkillsRelink converts a standalone copy (or broken symlink) into a symlink to the canonical source.
func (s *Server) handleAPISkillsRelink(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	if !requireMethod(w, r, http.MethodPost) {
		return
	}
	var req struct {
		Name    string `json:"name"`
		AgentID string `json:"agent_id"`
	}
	if !decodeMCPBody(w, r, &req) {
		return
	}
	if agent.SkillsDir(req.AgentID) == "" {
		writeJSONError(w, http.StatusBadRequest, fmt.Sprintf("unsupported agent %q", req.AgentID))
		return
	}
	if req.Name == agent.BuiltinMultimodalSkillName {
		baseURL, hasAPIKey := s.canonicalGatewayBaseURL()
		if _, ensureErr := agent.EnsureBuiltinMultimodalSkill(baseURL, hasAPIKey); ensureErr != nil {
			writeJSONError(w, http.StatusInternalServerError, ensureErr.Error())
			return
		}
	}
	if err := agent.RelinkSkill(req.Name, req.AgentID); err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	_ = json.NewEncoder(w).Encode(map[string]interface{}{"ok": true})
}

const maxUploadSkillZipBytes = 25 << 20

func readMultipartZip(w http.ResponseWriter, r *http.Request) ([]byte, error) {
	r.Body = http.MaxBytesReader(w, r.Body, maxUploadSkillZipBytes+1<<20)
	if err := r.ParseMultipartForm(8 << 20); err != nil {
		return nil, fmt.Errorf("invalid multipart upload: %w", err)
	}
	f, _, err := r.FormFile("file")
	if err != nil {
		return nil, errors.New("missing ZIP file field \"file\"")
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, maxUploadSkillZipBytes+1))
	if err != nil {
		return nil, err
	}
	if len(data) > maxUploadSkillZipBytes {
		return nil, fmt.Errorf("ZIP archive exceeds %d MiB limit", maxUploadSkillZipBytes>>20)
	}
	return data, nil
}

// handleAPISkillsSearch queries the public skills.sh catalog.
func (s *Server) handleAPISkillsSearch(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	if !requireMethod(w, r, http.MethodGet) {
		return
	}
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	hits, err := agent.SearchSkillsRegistry(r.Context(), s.client, q, limit)
	if err != nil {
		writeJSONError(w, http.StatusBadGateway, err.Error())
		return
	}
	_ = json.NewEncoder(w).Encode(map[string]interface{}{"skills": hits})
}

// handleAPISkillsPreview inspects skills in a GitHub repo, local folder, or uploaded ZIP without writing to disk.
func (s *Server) handleAPISkillsPreview(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	if !requireMethod(w, r, http.MethodPost) {
		return
	}
	if strings.HasPrefix(strings.ToLower(r.Header.Get("Content-Type")), "multipart/form-data") {
		defer func() {
			if r.MultipartForm != nil {
				_ = r.MultipartForm.RemoveAll()
			}
		}()
		zipBytes, err := readMultipartZip(w, r)
		if err != nil {
			writeJSONError(w, http.StatusBadRequest, err.Error())
			return
		}
		skills, err := agent.PreviewZipSkills(zipBytes)
		if err != nil {
			writeJSONError(w, http.StatusBadRequest, err.Error())
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]interface{}{"source_type": "zip", "skills": skills})
		return
	}

	var req struct {
		SourceType string `json:"source_type"` // "github" | "local"
		Input      string `json:"input"`
	}
	if !decodeMCPBody(w, r, &req) {
		return
	}
	switch strings.ToLower(strings.TrimSpace(req.SourceType)) {
	case "github", "":
		repo, ref, skills, err := agent.PreviewGitHubSkills(r.Context(), s.client, req.Input)
		if err != nil {
			writeJSONError(w, http.StatusBadRequest, err.Error())
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]interface{}{"source_type": "github", "repo": repo, "ref": ref, "skills": skills})
	case "local":
		skills, err := agent.PreviewLocalSkills(req.Input)
		if err != nil {
			writeJSONError(w, http.StatusBadRequest, err.Error())
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]interface{}{"source_type": "local", "skills": skills})
	default:
		writeJSONError(w, http.StatusBadRequest, "unsupported source_type (expected github, local, or multipart zip)")
	}
}

// handleAPISkillsInstall installs selected skills into ~/.lapwing/skills/ and symlinks them into selected agents.
func (s *Server) handleAPISkillsInstall(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	if !requireMethod(w, r, http.MethodPost) {
		return
	}
	if strings.HasPrefix(strings.ToLower(r.Header.Get("Content-Type")), "multipart/form-data") {
		defer func() {
			if r.MultipartForm != nil {
				_ = r.MultipartForm.RemoveAll()
			}
		}()
		zipBytes, err := readMultipartZip(w, r)
		if err != nil {
			writeJSONError(w, http.StatusBadRequest, err.Error())
			return
		}
		var selected, agents []string
		if raw := strings.TrimSpace(r.FormValue("selected")); raw != "" {
			if err := json.Unmarshal([]byte(raw), &selected); err != nil {
				writeJSONError(w, http.StatusBadRequest, "invalid selected JSON array")
				return
			}
		}
		if raw := strings.TrimSpace(r.FormValue("agents")); raw != "" {
			if err := json.Unmarshal([]byte(raw), &agents); err != nil {
				writeJSONError(w, http.StatusBadRequest, "invalid agents JSON array")
				return
			}
		}
		overwrite := strings.EqualFold(strings.TrimSpace(r.FormValue("overwrite")), "true")
		res, err := agent.InstallSkillsFromZip(zipBytes, agent.SkillOrigin{Type: "zip"}, selected, agents, overwrite)
		if err != nil {
			writeJSONError(w, http.StatusBadRequest, err.Error())
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]interface{}{
			"ok":           true,
			"installed":    res.Installed,
			"skipped":      res.Skipped,
			"agent_errors": res.AgentErrors,
		})
		return
	}

	var req struct {
		SourceType string   `json:"source_type"` // "github" | "local"
		Input      string   `json:"input"`
		Selected   []string `json:"selected"`
		Agents     []string `json:"agents"`
		Overwrite  bool     `json:"overwrite"`
	}
	if !decodeMCPBody(w, r, &req) {
		return
	}
	var res *agent.SkillInstallResult
	var err error
	switch strings.ToLower(strings.TrimSpace(req.SourceType)) {
	case "github", "":
		res, err = agent.InstallSkillsFromGitHub(r.Context(), s.client, req.Input, req.Selected, req.Agents, req.Overwrite)
	case "local":
		res, err = agent.InstallSkillsFromLocal(req.Input, req.Selected, req.Agents, req.Overwrite)
	default:
		writeJSONError(w, http.StatusBadRequest, "unsupported source_type")
		return
	}
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	_ = json.NewEncoder(w).Encode(map[string]interface{}{
		"ok":           true,
		"installed":    res.Installed,
		"skipped":      res.Skipped,
		"agent_errors": res.AgentErrors,
	})
}

// handleAPISkillsUpdate re-downloads a GitHub-installed Lapwing skill in place.
func (s *Server) handleAPISkillsUpdate(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	if !requireMethod(w, r, http.MethodPost) {
		return
	}
	var req struct {
		Name string `json:"name"`
	}
	if !decodeMCPBody(w, r, &req) {
		return
	}
	if err := agent.UpdateLapwingSkill(r.Context(), s.client, req.Name); err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	_ = json.NewEncoder(w).Encode(map[string]interface{}{"ok": true, "name": req.Name})
}

// handleAPISkillsUninstall unlinks a Lapwing-managed skill from all agents and archives it under ~/.lapwing/skill-backups/.
func (s *Server) handleAPISkillsUninstall(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	if !requireMethod(w, r, http.MethodPost) {
		return
	}
	var req struct {
		Name string `json:"name"`
	}
	if !decodeMCPBody(w, r, &req) {
		return
	}
	if err := agent.UninstallLapwingSkill(req.Name); err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	_ = json.NewEncoder(w).Encode(map[string]interface{}{"ok": true, "name": req.Name})
}
