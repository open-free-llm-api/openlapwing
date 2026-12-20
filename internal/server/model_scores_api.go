package server

import (
	"encoding/json"
	"flag"
	"net/http"
	"path/filepath"
	"strings"

	"github.com/open-free-llm-api/lapwing/internal/catalog"
	"github.com/open-free-llm-api/lapwing/internal/config"
)

const maxScoreQueryModels = 500

// SetScoreRemoteURL overrides the remote URL used by the model score catalog
// refresh. Passing "" disables background remote fetches (offline baseline only).
func (s *Server) SetScoreRemoteURL(rawURL string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.scoreRemoteURL = strings.TrimSpace(rawURL)
	s.scoreRemoteURLSet = true
	s.scoreStore = nil
}

func isRunningUnderGoTest() bool {
	return flag.Lookup("test.v") != nil
}

func (s *Server) ensureScoreStore() *catalog.ScoreStore {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.scoreStore != nil {
		return s.scoreStore
	}

	baseDir := ""
	if s.metrics != nil && s.metrics.DBPath() != "" && s.metrics.DBPath() != ":memory:" && !strings.HasPrefix(s.metrics.DBPath(), "file::memory:") {
		baseDir = filepath.Dir(s.metrics.DBPath())
	} else if s.cfg != nil && s.cfg.DBPath != "" && s.cfg.DBPath != ":memory:" {
		baseDir = filepath.Dir(s.cfg.DBPath)
	} else if s.configPath != "" {
		baseDir = filepath.Dir(s.configPath)
	} else if !isRunningUnderGoTest() {
		baseDir = config.GetDefaultDataDir()
	}

	remoteURL := catalog.DefaultScoresRemoteURL
	if s.scoreRemoteURLSet {
		remoteURL = s.scoreRemoteURL
	} else if isRunningUnderGoTest() {
		remoteURL = ""
	}

	s.scoreStore = catalog.NewScoreStore(baseDir, s.client, remoteURL)
	return s.scoreStore
}

type apiModelScoresResponse struct {
	Version    string                             `json:"version"`
	Source     string                             `json:"source"`
	ModelCount int                                `json:"model_count"`
	Scores     map[string]catalog.ModelScoreEntry `json:"scores"`
}

func (s *Server) handleAPIModelScores(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeJSONError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}

	store := s.ensureScoreStore()
	store.MaybeRefreshAsync()

	var requested []string
	if rawParams, hasParam := r.URL.Query()["models"]; hasParam {
		for _, chunk := range rawParams {
			for _, part := range strings.Split(chunk, ",") {
				id := strings.TrimSpace(part)
				if id != "" {
					requested = append(requested, id)
					if len(requested) >= maxScoreQueryModels {
						break
					}
				}
			}
			if len(requested) >= maxScoreQueryModels {
				break
			}
		}
	} else {
		cfg := s.GetConfig()
		seen := make(map[string]struct{})
		addID := func(id string) {
			id = strings.TrimSpace(id)
			if id == "" {
				return
			}
			if _, ok := seen[id]; ok {
				return
			}
			seen[id] = struct{}{}
			requested = append(requested, id)
		}
		for _, prov := range cfg.Providers {
			for _, m := range prov.Models {
				addID(m)
			}
			for m := range prov.ModelStatus {
				addID(m)
			}
		}
		for _, rt := range cfg.Routes {
			for _, t := range rt.Targets {
				addID(t.Model)
			}
		}
	}

	meta := store.Meta()
	resp := apiModelScoresResponse{
		Version:    meta.Version,
		Source:     meta.Source,
		ModelCount: meta.ModelCount,
		Scores:     store.ResolveMap(requested),
	}

	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(resp)
}
