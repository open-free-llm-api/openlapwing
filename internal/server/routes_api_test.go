package server

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"github.com/open-free-llm-api/lapwing/internal/adapter"
	"github.com/open-free-llm-api/lapwing/internal/config"
	"github.com/open-free-llm-api/lapwing/internal/router"
)

func TestRoutesCRUDAndModelsExposure(t *testing.T) {
	cfgPath := filepath.Join(t.TempDir(), "config.toml")
	cfg := &config.Config{
		Host:            "127.0.0.1",
		Port:            "8399",
		DefaultModel:    "gemini-2.5-flash",
		ActiveProviders: []string{"openrouter", "groq"},
		Providers: []config.ProviderConfig{
			{
				Name:   "openrouter",
				Type:   "openai_chat",
				APIKey: "sk-openrouter",
				Models: []string{"claude-sonnet-4-6", "qwen/qwen3-coder:free", "untested-model"},
				ModelStatus: map[string]config.ModelHealth{
					"claude-sonnet-4-6":     {Available: true},
					"qwen/qwen3-coder:free": {Available: true},
				},
			},
			{
				Name:   "groq",
				Type:   "openai_chat",
				APIKey: "sk-groq",
				Models: []string{"llama-3.3-70b"},
				ModelStatus: map[string]config.ModelHealth{
					"llama-3.3-70b": {Available: true},
				},
			},
		},
	}
	if err := config.SaveConfig(cfgPath, cfg); err != nil {
		t.Fatalf("save initial config: %v", err)
	}

	client := &http.Client{}
	s := NewServer(cfg, router.NewRouter(cfg, client, nil, adapter.NewRegistry()), nil, client, adapter.NewRegistry(), cfgPath)
	h := s.Routes()

	// 1. GET /api/routes always includes built-in auto first.
	w := httptest.NewRecorder()
	h.ServeHTTP(w, newLocalReq(http.MethodGet, "/api/routes", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("GET /api/routes status=%d body=%s", w.Code, w.Body.String())
	}
	var listResp struct {
		Routes []RouteStatusItem `json:"routes"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &listResp); err != nil {
		t.Fatalf("decode GET /api/routes: %v", err)
	}
	if len(listResp.Routes) != 1 || listResp.Routes[0].ID != "auto" || !listResp.Routes[0].Builtin {
		t.Fatalf("expected built-in auto route first, got %+v", listResp.Routes)
	}
	if len(listResp.Routes[0].Targets) != 3 || listResp.Routes[0].PoolProviders != 2 || listResp.Routes[0].PoolModels != 3 {
		t.Fatalf("expected auto route to expose all live ranked pool targets (3) and pool counts (2 providers, 3 models), got %+v", listResp.Routes[0])
	}

	// 2. POST /api/routes creates custom route + override route.
	body, _ := json.Marshal(config.RouteConfig{
		ID:          "coding",
		Description: "Coding chain",
		Strategy:    config.RouteStrategyPriority,
		Enabled:     config.BoolPtr(true),
		Targets: []config.RouteTarget{
			{Provider: "openrouter", Model: "qwen/qwen3-coder:free", Enabled: config.BoolPtr(true)},
			{Provider: "", Model: "llama-3.3-70b", Enabled: config.BoolPtr(true)},
		},
	})
	w = httptest.NewRecorder()
	h.ServeHTTP(w, newLocalReq(http.MethodPost, "/api/routes", bytes.NewReader(body)))
	if w.Code != http.StatusCreated {
		t.Fatalf("POST /api/routes status=%d body=%s", w.Code, w.Body.String())
	}

	// Duplicate ID must return 409.
	wDup := httptest.NewRecorder()
	h.ServeHTTP(wDup, newLocalReq(http.MethodPost, "/api/routes", bytes.NewReader(body)))
	if wDup.Code != http.StatusConflict {
		t.Fatalf("expected 409 on duplicate route, got %d", wDup.Code)
	}

	// Create route overriding existing real model claude-sonnet-4-6.
	overrideBody, _ := json.Marshal(config.RouteConfig{
		ID:       "claude-sonnet-4-6",
		Strategy: config.RouteStrategyRoundRobin,
		Enabled:  config.BoolPtr(true),
		Targets: []config.RouteTarget{
			{Provider: "groq", Model: "llama-3.3-70b", Enabled: config.BoolPtr(true)},
		},
	})
	wOvr := httptest.NewRecorder()
	h.ServeHTTP(wOvr, newLocalReq(http.MethodPost, "/api/routes", bytes.NewReader(overrideBody)))
	if wOvr.Code != http.StatusCreated {
		t.Fatalf("POST override route status=%d body=%s", wOvr.Code, wOvr.Body.String())
	}

	// 3. GET /v1/models lists auto + custom routes at top and deduplicates overridden real model.
	wMod := httptest.NewRecorder()
	h.ServeHTTP(wMod, newLocalReq(http.MethodGet, "/v1/models", nil))
	if wMod.Code != http.StatusOK {
		t.Fatalf("GET /v1/models status=%d", wMod.Code)
	}
	var modResp struct {
		HasMore *bool                    `json:"has_more"`
		FirstID string                   `json:"first_id"`
		LastID  string                   `json:"last_id"`
		Data    []map[string]interface{} `json:"data"`
	}
	if err := json.Unmarshal(wMod.Body.Bytes(), &modResp); err != nil {
		t.Fatalf("decode /v1/models: %v", err)
	}
	if modResp.HasMore == nil || *modResp.HasMore {
		t.Fatalf("expected Anthropic-compatible has_more=false, got %v", modResp.HasMore)
	}
	if len(modResp.Data) > 0 {
		wantFirst, _ := modResp.Data[0]["id"].(string)
		wantLast, _ := modResp.Data[len(modResp.Data)-1]["id"].(string)
		if modResp.FirstID != wantFirst || modResp.LastID != wantLast {
			t.Fatalf("expected first_id=%q last_id=%q, got first_id=%q last_id=%q", wantFirst, wantLast, modResp.FirstID, modResp.LastID)
		}
	}
	claudeCount := 0
	foundCoding := false
	foundAuto := false
	for _, m := range modResp.Data {
		id, _ := m["id"].(string)
		if m["type"] != "model" || m["display_name"] != id {
			t.Fatalf("expected Anthropic-compatible type=model and display_name=%q on %+v", id, m)
		}
		if createdAt, _ := m["created_at"].(string); createdAt == "" {
			t.Fatalf("expected non-empty RFC3339 created_at on %q", id)
		}
		if id == "auto" {
			foundAuto = true
		}
		if id == "coding" {
			foundCoding = true
			if m["is_route"] != true {
				t.Fatalf("expected coding to have is_route=true")
			}
		}
		if id == "claude-sonnet-4-6" {
			claudeCount++
			if m["overrides_model"] != true || m["is_route"] != true {
				t.Fatalf("expected claude-sonnet-4-6 to be marked as overriding route, got %+v", m)
			}
		}
	}
	if !foundAuto || !foundCoding || claudeCount != 1 {
		t.Fatalf("unexpected /v1/models: foundAuto=%v foundCoding=%v claudeCount=%d", foundAuto, foundCoding, claudeCount)
	}

	// 4. DELETE auto must be rejected; DELETE coding succeeds.
	wDelAuto := httptest.NewRecorder()
	h.ServeHTTP(wDelAuto, newLocalReq(http.MethodDelete, "/api/routes?id=auto", nil))
	if wDelAuto.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 deleting auto, got %d", wDelAuto.Code)
	}

	wDel := httptest.NewRecorder()
	h.ServeHTTP(wDel, newLocalReq(http.MethodDelete, "/api/routes?id=coding", nil))
	if wDel.Code != http.StatusOK {
		t.Fatalf("expected 200 deleting coding, got %d: %s", wDel.Code, wDel.Body.String())
	}

	// 5. Saving /api/config without "routes" preserves existing routes.
	cfgPatch, _ := json.Marshal(map[string]interface{}{"verbose_logging": true})
	wCfg := httptest.NewRecorder()
	h.ServeHTTP(wCfg, newLocalReq(http.MethodPost, "/api/config", bytes.NewReader(cfgPatch)))
	if wCfg.Code != http.StatusOK {
		t.Fatalf("POST /api/config status=%d body=%s", wCfg.Code, wCfg.Body.String())
	}
	if _, ok := s.GetConfig().FindRoute("claude-sonnet-4-6"); !ok {
		t.Fatalf("expected existing route claude-sonnet-4-6 to survive /api/config update without routes field")
	}

	// 6. Reloading from TOML disk preserves routes.
	reloaded, err := config.LoadConfig(cfgPath)
	if err != nil {
		t.Fatalf("reload config from disk: %v", err)
	}
	if _, ok := reloaded.FindRoute("claude-sonnet-4-6"); !ok {
		t.Fatalf("expected route claude-sonnet-4-6 to persist in TOML config")
	}

	// 7. Disabled providers' exclusive models must not appear in auto pool or trigger overrides_model.
	cfgWithDisabled := s.GetConfig().Clone()
	cfgWithDisabled.Providers = append(cfgWithDisabled.Providers, config.ProviderConfig{
		Name:   "disabled-prov",
		Type:   "openai_chat",
		APIKey: "sk-dis",
		Models: []string{"disabled-only-model"},
		ModelStatus: map[string]config.ModelHealth{
			"disabled-only-model": {Available: true, LatencyMs: 50},
		},
	})
	cfgWithDisabled.Routes = append(cfgWithDisabled.Routes, config.RouteConfig{
		ID:       "disabled-only-model",
		Strategy: config.RouteStrategyPriority,
		Enabled:  config.BoolPtr(true),
		Targets:  []config.RouteTarget{{Provider: "groq", Model: "llama-3.3-70b", Enabled: config.BoolPtr(true)}},
	})
	statuses := evaluateRoutesStatus(cfgWithDisabled, router.NewRouter(cfgWithDisabled, client, nil, adapter.NewRegistry()).PreviewAutoPool()...)
	for _, st := range statuses {
		if st.ID == "auto" {
			for _, tgt := range st.Targets {
				if tgt.Provider == "disabled-prov" {
					t.Fatalf("disabled provider leaked into auto pool targets: %+v", st.Targets)
				}
			}
		}
		if st.ID == "disabled-only-model" && st.OverridesModel {
			t.Fatalf("model exclusive to disabled provider must not set overrides_model=true")
		}
	}

	// 8. When all providers are disabled, auto_pool returns zero targets even if legacy targets existed.
	cfgAllOff := cfgWithDisabled.Clone()
	cfgAllOff.ActiveProviders = []string{}
	cfgAllOff.Routes = []config.RouteConfig{{
		ID:       "auto",
		Strategy: config.RouteStrategyAutoPool,
		Targets:  []config.RouteTarget{{Provider: "groq", Model: "llama-3.3-70b", Enabled: config.BoolPtr(true)}},
	}}
	offStatuses := evaluateRoutesStatus(cfgAllOff)
	if len(offStatuses) != 1 || len(offStatuses[0].Targets) != 0 || offStatuses[0].Available {
		t.Fatalf("expected empty unavailable auto route when all providers disabled, got %+v", offStatuses)
	}

	// 9. Agent model sync includes only verified chat models from active credentialed providers.
	cfgAgentSync := &config.Config{
		ActiveProviders: []string{"openrouter"},
		Providers: []config.ProviderConfig{
			{
				Name:   "openrouter",
				Type:   "openai_chat",
				APIKey: "sk-or",
				Models: []string{"qwen3-coder", "untested-chat-model", "text-embedding-3-small"},
				ModelStatus: map[string]config.ModelHealth{
					"qwen3-coder":            {Available: true},
					"text-embedding-3-small": {Available: true},
				},
			},
			{
				Name:   "disabled-prov",
				Type:   "openai_chat",
				APIKey: "sk-dis",
				Models: []string{"secret-disabled-model"},
				ModelStatus: map[string]config.ModelHealth{
					"secret-disabled-model": {Available: true},
				},
			},
		},
	}
	syncedModels := collectAvailableModelNames(cfgAgentSync)
	if len(syncedModels) != 1 || syncedModels[0] != "qwen3-coder" {
		t.Fatalf("expected only active verified chat model [qwen3-coder] synced to agents, got %v", syncedModels)
	}
}
