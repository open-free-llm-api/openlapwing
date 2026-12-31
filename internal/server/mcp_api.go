package server

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"

	"github.com/open-free-llm-api/lapwing/internal/adapter"
	"github.com/open-free-llm-api/lapwing/internal/agent"
	"github.com/open-free-llm-api/lapwing/internal/config"
	"github.com/open-free-llm-api/lapwing/internal/mcp"
	"github.com/open-free-llm-api/lapwing/internal/media"
	"github.com/open-free-llm-api/lapwing/internal/model"
)

type serverMCPBackend struct {
	s *Server
}

func (b serverMCPBackend) Version() string {
	return Version
}

func (b serverMCPBackend) PublicBaseURL(r *http.Request) string {
	return b.s.localBaseURLForRequest(r)
}

func (b serverMCPBackend) MediaStore() *media.Store {
	return b.s.ensureMediaStore()
}

func (b serverMCPBackend) ListModels(modality string) []mcp.ModelInfo {
	cfg := b.s.GetConfig()
	if cfg == nil {
		return nil
	}
	want := strings.ToLower(strings.TrimSpace(modality))
	seen := make(map[string]*mcp.ModelInfo)
	order := make([]string, 0)

	for _, prov := range cfg.Providers {
		active := cfg.IsProviderNameActive(prov.Name) && prov.HasRequiredCredentials()
		if !active {
			continue
		}
		for _, m := range prov.Models {
			mTrim := strings.TrimSpace(m)
			if mTrim == "" {
				continue
			}
			mod := string(config.DetectModelModality(mTrim))
			lm := strings.ToLower(mTrim)
			// OpenAI's gpt-6-luna is primarily a general chat model (/v1/responses & /v1/chat/completions)
			// that also natively serves POST /v1/decisions on official OpenAI endpoints (https://platform.openai.com/docs/api-reference/decisions).
			// Expose it when an MCP coding agent queries list_models({"modality":"decision"}).
			rawBase := strings.ToLower(strings.TrimSpace(prov.BaseURL))
			isOfficialOAI := rawBase == "" || strings.Contains(rawBase, "api.openai.com") || strings.Contains(rawBase, "127.0.0.1") || strings.Contains(rawBase, "localhost")
			isDualDecision := want == "decision" && isOfficialOAI && (lm == "gpt-6-luna" || strings.HasSuffix(lm, "/gpt-6-luna") || strings.HasPrefix(lm, "gpt-6-luna-20"))
			if want != "" && want != "all" && mod != want && !isDualDecision {
				continue
			}
			st, hasSt := config.LookupModelStatus(prov.ModelStatus, mTrim)
			if hasSt && st.IsServingDisabledForModel(mTrim) {
				continue
			}
			effMod := mod
			if isDualDecision {
				effMod = "decision"
			}
			avail := mod != "chat" || isDualDecision || (hasSt && st.IsVerifiedHealthyAndEnabled())
			key := strings.ToLower(mTrim)
			if existing, ok := seen[key]; ok {
				found := false
				for _, pn := range existing.Providers {
					if pn == prov.Name {
						found = true
						break
					}
				}
				if !found {
					existing.Providers = append(existing.Providers, prov.Name)
				}
				if avail {
					existing.Available = true
				}
				continue
			}
			seen[key] = &mcp.ModelInfo{
				ID:        mTrim,
				Modality:  effMod,
				Providers: []string{prov.Name},
				Available: avail,
			}
			order = append(order, key)
		}
	}

	out := make([]mcp.ModelInfo, 0, len(order))
	for _, k := range order {
		out = append(out, *seen[k])
	}

	// Include enabled virtual routes (matching the requested modality) at the top, overriding duplicate real IDs.
	routeItems := b.s.currentRoutesStatus(cfg)
	routeModels := make([]mcp.ModelInfo, 0, len(routeItems))
	overridden := make(map[string]bool, len(routeItems))
	for _, ri := range routeItems {
		if !ri.Enabled {
			continue
		}
		if ri.Builtin {
			if want != "" && want != "all" && want != "chat" {
				continue
			}
			if !ri.Available && len(out) == 0 && len(cfg.Routes) == 0 {
				continue
			}
			routeModels = append(routeModels, mcp.ModelInfo{
				ID:        ri.ID,
				Modality:  "chat",
				Providers: append([]string(nil), cfg.ActiveProviders...),
				Available: ri.Available,
				IsRoute:   true,
			})
			overridden[strings.ToLower(ri.ID)] = true
			continue
		}
		provSet := map[string]bool{}
		provs := make([]string, 0)
		routeMod := ""
		matchedMod := want == "" || want == "all"
		for _, t := range ri.Targets {
			if !t.Enabled {
				continue
			}
			tm := string(config.DetectModelModality(t.Model))
			if routeMod == "" {
				routeMod = tm
			}
			if want != "" && want != "all" && tm == want {
				matchedMod = true
				routeMod = want
			}
			for _, pn := range t.MatchedProviders {
				if pn != "" && !provSet[pn] {
					provSet[pn] = true
					provs = append(provs, pn)
				}
			}
			if t.Provider != "" && !provSet[t.Provider] {
				provSet[t.Provider] = true
				provs = append(provs, t.Provider)
			}
		}
		if !matchedMod {
			continue
		}
		if routeMod == "" {
			routeMod = "chat"
		}
		routeModels = append(routeModels, mcp.ModelInfo{
			ID:        ri.ID,
			Modality:  routeMod,
			Providers: provs,
			Available: ri.Available,
			IsRoute:   true,
		})
		overridden[strings.ToLower(ri.ID)] = true
	}
	if len(routeModels) > 0 {
		merged := make([]mcp.ModelInfo, 0, len(routeModels)+len(out))
		merged = append(merged, routeModels...)
		for _, item := range out {
			if overridden[strings.ToLower(item.ID)] {
				continue
			}
			merged = append(merged, item)
		}
		out = merged
	}
	return out
}

func (b serverMCPBackend) GenerateImage(ctx context.Context, req model.ImageGenRequest) (*model.ImageGenResponse, error) {
	return b.s.router.ExecuteImageGen(ctx, req)
}

func (b serverMCPBackend) GenerateSpeech(ctx context.Context, req model.SpeechRequest) (*model.SpeechResponse, error) {
	return b.s.router.ExecuteSpeechGen(ctx, req)
}

func (b serverMCPBackend) TranscribeAudio(ctx context.Context, req model.AudioTranscribeRequest) (*model.AudioTranscribeResponse, error) {
	return b.s.router.ExecuteTranscribe(ctx, req)
}

func (b serverMCPBackend) GenerateMusic(ctx context.Context, req model.MusicGenRequest) (*model.MusicGenResponse, error) {
	return b.s.router.ExecuteMusicGen(ctx, req)
}

func (b serverMCPBackend) GenerateEmbeddings(ctx context.Context, req model.EmbeddingRequest) (*model.EmbeddingResponse, error) {
	return b.s.router.ExecuteEmbeddings(ctx, req)
}

func (b serverMCPBackend) EvaluateDecisions(ctx context.Context, req model.DecisionRequest) (*model.DecisionResponse, error) {
	return b.s.router.ExecuteDecisions(ctx, req)
}

func (b serverMCPBackend) CreateMediaTask(ctx context.Context, req model.MediaTaskRequest) (*model.MediaTask, error) {
	task, err := b.s.router.ExecuteCreateMediaTask(ctx, req)
	if err != nil {
		return nil, err
	}
	b.s.cacheInlineBytesIfPresent(task)
	return task, nil
}

func (b serverMCPBackend) GetMediaTask(ctx context.Context, taskID string) (*model.MediaTask, error) {
	return b.s.GetOrRefreshMediaTask(ctx, taskID)
}

func (b serverMCPBackend) FetchRemoteBytes(ctx context.Context, rawURL string, maxBytes int64) ([]byte, string, error) {
	return adapter.FetchSafeMediaBytes(ctx, b.s.client, rawURL, maxBytes, nil)
}

func (s *Server) localBaseURLForRequest(r *http.Request) string {
	if r != nil && r.Host != "" {
		scheme := "http"
		if r.TLS != nil {
			scheme = "https"
		}
		return fmt.Sprintf("%s://%s", scheme, r.Host)
	}
	port := s.listenPort
	if port == "" {
		port = config.DefaultPort
	}
	return "http://127.0.0.1:" + port
}

func (s *Server) canonicalMCPEndpoint() string {
	port := s.listenPort
	if port == "" {
		if cfg := s.GetConfig(); cfg != nil && cfg.Port != "" {
			port = cfg.Port
		} else {
			port = config.DefaultPort
		}
	}
	return fmt.Sprintf("http://127.0.0.1:%s/mcp", port)
}

func (s *Server) mcpServer() *mcp.Server {
	return mcp.NewServer(serverMCPBackend{s: s})
}

func (s *Server) handleMCP(w http.ResponseWriter, r *http.Request) {
	isAdminAlias := strings.HasPrefix(r.URL.Path, "/api/mcp/")
	if !isAdminAlias {
		// Never expose billable MCP tools over LAN without an explicit gateway API key.
		if !isLocalRequest(r) {
			cfg := s.GetConfig()
			if cfg == nil || strings.TrimSpace(cfg.APIKey) == "" {
				writeOpenAIError(w, http.StatusForbidden, "invalid_request_error", "mcp_lan_requires_api_key", "MCP endpoint requires a configured gateway API key for LAN access")
				return
			}
		}
		if !s.authenticate(r) {
			s.writeUnauthorized(w)
			return
		}
		if s.isPaused() {
			writeOpenAIError(w, http.StatusServiceUnavailable, "server_error", "gateway_paused", "Gateway is paused")
			return
		}
	}
	ctx := mcp.WithLocalCaller(r.Context(), isLocalRequest(r))
	s.mcpServer().ServeHTTP(w, r.WithContext(ctx))
}

func (s *Server) handleAPIMCPAgentStatus(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	if r.Method != http.MethodGet {
		writeJSONError(w, http.StatusMethodNotAllowed, "Method Not Allowed")
		return
	}
	endpoint := s.canonicalMCPEndpoint()
	cfg := s.GetConfig()
	hasAPIKey := cfg != nil && strings.TrimSpace(cfg.APIKey) != ""
	_ = json.NewEncoder(w).Encode(map[string]interface{}{
		"endpoint":    endpoint,
		"has_api_key": hasAPIKey,
		"tools":       s.mcpServer().ToolDefinitions(),
		"agents":      agent.ListMCPStatuses(),
	})
}

func (s *Server) handleAPIMCPAgentApply(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	if r.Method != http.MethodPost {
		writeJSONError(w, http.StatusMethodNotAllowed, "Method Not Allowed")
		return
	}
	var req struct {
		AgentID string `json:"agent_id"`
	}
	r.Body = http.MaxBytesReader(w, r.Body, 64<<10)
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSONError(w, http.StatusBadRequest, "Invalid JSON: "+err.Error())
		return
	}
	endpoint := s.canonicalMCPEndpoint()
	apiKey := ""
	if cfg := s.GetConfig(); cfg != nil {
		apiKey = strings.TrimSpace(cfg.APIKey)
	}
	if err := agent.ApplyAgentMCP(req.AgentID, endpoint, apiKey); err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	_ = json.NewEncoder(w).Encode(map[string]interface{}{
		"ok":       true,
		"agent_id": req.AgentID,
		"endpoint": endpoint,
		"agents":   agent.ListMCPStatuses(),
	})
}

func (s *Server) handleAPIMCPAgentRemove(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	if r.Method != http.MethodPost {
		writeJSONError(w, http.StatusMethodNotAllowed, "Method Not Allowed")
		return
	}
	var req struct {
		AgentID string `json:"agent_id"`
	}
	r.Body = http.MaxBytesReader(w, r.Body, 64<<10)
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSONError(w, http.StatusBadRequest, "Invalid JSON: "+err.Error())
		return
	}
	if err := agent.RemoveAgentMCP(req.AgentID); err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	_ = json.NewEncoder(w).Encode(map[string]interface{}{
		"ok":       true,
		"agent_id": req.AgentID,
		"agents":   agent.ListMCPStatuses(),
	})
}
