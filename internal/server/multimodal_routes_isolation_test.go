package server

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/open-free-llm-api/lapwing/internal/adapter"
	"github.com/open-free-llm-api/lapwing/internal/config"
	"github.com/open-free-llm-api/lapwing/internal/metrics"
	"github.com/open-free-llm-api/lapwing/internal/router"
)

func TestProviderHasNoAvailableModelsPreservesMultimodalOnlyProvider(t *testing.T) {
	// 1. Multimodal-only provider (e.g. fal) with one disabled model and two active media models stays alive.
	falProv := config.ProviderConfig{
		Name:   "fal",
		Type:   "fal",
		Models: []string{"fal-ai/flux/schnell", "fal-ai/veo3", "fal-ai/flux/dev"},
		ModelStatus: map[string]config.ModelHealth{
			"fal-ai/flux/dev": {Available: false, Disabled: true},
		},
	}
	if providerHasNoAvailableModels(falProv) {
		t.Fatalf("expected multimodal-only provider with enabled media models to remain active")
	}

	// 2. Mixed provider where user disabled all chat models and kept only an image model stays alive.
	mediaOnlySelection := config.ProviderConfig{
		Name:   "openai-images",
		Type:   "openai_chat",
		Models: []string{"gpt-4o", "gpt-image-1"},
		ModelStatus: map[string]config.ModelHealth{
			"gpt-4o":      {Available: false, Disabled: true, Error: "HTTP 403"},
			"gpt-image-1": {Available: false, Disabled: false, Error: "legacy chat probe error"},
		},
	}
	if providerHasNoAvailableModels(mediaOnlySelection) {
		t.Fatalf("expected provider with enabled image model (even with stale chat probe error) to remain active")
	}

	// 3. All multimodal models explicitly disabled -> no available models.
	allDisabledMedia := config.ProviderConfig{
		Name:   "fal-off",
		Type:   "fal",
		Models: []string{"fal-ai/flux/schnell", "fal-ai/veo3"},
		ModelStatus: map[string]config.ModelHealth{
			"fal-ai/flux/schnell": {Available: false, Disabled: true},
			"fal-ai/veo3":         {Available: false, Disabled: true},
		},
	}
	if !providerHasNoAvailableModels(allDisabledMedia) {
		t.Fatalf("expected provider with all multimodal models disabled to report no available models")
	}
}

func TestMultimodalRoutesAndAgentCatalogIsolation(t *testing.T) {
	tmp := t.TempDir()
	dbPath := filepath.Join(tmp, "gateway.db")
	metricsMgr, err := metrics.InitMetrics(dbPath)
	if err != nil {
		t.Fatalf("InitMetrics: %v", err)
	}
	defer metricsMgr.Close()

	// Mock upstream: fal returns HTTP 500, openai returns a valid image JSON -> proves failover on virtual multimodal route.
	falCalls := 0
	openaiCalls := 0
	client := &http.Client{
		Transport: responseTransport(func(req *http.Request) (*http.Response, error) {
			if strings.Contains(req.URL.Host, "fal.run") {
				falCalls++
				return &http.Response{
					StatusCode: http.StatusInternalServerError,
					Header:     http.Header{"Content-Type": []string{"application/json"}},
					Body:       io.NopCloser(strings.NewReader(`{"detail":"fal temporary outage"}`)),
				}, nil
			}
			openaiCalls++
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": []string{"application/json"}},
				Body:       io.NopCloser(strings.NewReader(`{"created":1700000000,"data":[{"b64_json":"iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mP8/x8AAwMCAO+ip1sAAAAASUVORK5CYII="}]}`)),
			}, nil
		}),
	}

	cfg := &config.Config{
		DBPath:          dbPath,
		ActiveProviders: []string{"openai", "fal"},
		Providers: []config.ProviderConfig{
			{
				Name:    "openai",
				Type:    "openai_chat",
				BaseURL: "https://api.openai.com/v1",
				APIKey:  "sk-openai-test",
				Models:  []string{"gpt-4o", "gpt-image-1"},
				ModelStatus: map[string]config.ModelHealth{
					"gpt-4o": {Available: true, LatencyMs: 110, UpdatedAt: 1700000000},
				},
			},
			{
				Name:    "fal",
				Type:    "fal",
				BaseURL: "https://fal.run",
				APIKey:  "fal-key-test",
				Models:  []string{"fal-ai/flux/schnell"},
			},
		},
		Routes: []config.RouteConfig{
			{
				ID:       "coding",
				Strategy: config.RouteStrategyPriority,
				Targets: []config.RouteTarget{
					{Provider: "openai", Model: "gpt-4o"},
				},
			},
			{
				ID:       "image-fast",
				Strategy: config.RouteStrategyPriority,
				Targets: []config.RouteTarget{
					{Provider: "fal", Model: "fal-ai/flux/schnell"},
					{Provider: "openai", Model: "gpt-image-1"},
				},
			},
		},
	}

	r := router.NewRouter(cfg, client, metricsMgr, adapter.NewRegistry())
	s := NewServer(cfg, r, metricsMgr, client, adapter.NewRegistry(), "")
	h := s.Routes()

	// 1. Agent static catalog MUST include chat route "coding" and "gpt-4o",
	// and MUST exclude multimodal route "image-fast" and multimodal models.
	agentCatalog := collectAvailableModelNames(cfg)
	hasModel := func(list []string, target string) bool {
		for _, item := range list {
			if item == target {
				return true
			}
		}
		return false
	}
	if !hasModel(agentCatalog, "coding") || !hasModel(agentCatalog, "gpt-4o") {
		t.Fatalf("expected chat route & chat model in agent catalog, got %v", agentCatalog)
	}
	for _, forbidden := range []string{"image-fast", "gpt-image-1", "fal-ai/flux/schnell"} {
		if hasModel(agentCatalog, forbidden) {
			t.Fatalf("multimodal item %q must NOT pollute coding agent chat catalog: %v", forbidden, agentCatalog)
		}
	}

	// 2. GET /api/routes reports modality="image" and available=true on image-fast.
	wRoutes := httptest.NewRecorder()
	h.ServeHTTP(wRoutes, newLocalReq(http.MethodGet, "/api/routes", nil))
	if wRoutes.Code != http.StatusOK {
		t.Fatalf("GET /api/routes = %d %s", wRoutes.Code, wRoutes.Body.String())
	}
	var routesResp struct {
		Routes     []RouteStatusItem          `json:"routes"`
		MediaPools map[string]MediaPoolStatus `json:"media_pools"`
	}
	if err := json.Unmarshal(wRoutes.Body.Bytes(), &routesResp); err != nil {
		t.Fatalf("decode /api/routes: %v", err)
	}
	imgPool, ok := routesResp.MediaPools["image"]
	if !ok || imgPool.AvailableModels != 2 || imgPool.PoolProviders != 2 || imgPool.Endpoint != "/v1/images/generations" || len(imgPool.Targets) != 2 {
		t.Fatalf("unexpected image media_pool: %+v", imgPool)
	}
	var imgRoute *RouteStatusItem
	for i := range routesResp.Routes {
		if routesResp.Routes[i].ID == "image-fast" {
			imgRoute = &routesResp.Routes[i]
			break
		}
	}
	if imgRoute == nil || !imgRoute.Available || imgRoute.Modality != "image" || len(imgRoute.Modalities) != 1 || imgRoute.Modalities[0] != "image" {
		t.Fatalf("unexpected image-fast route status: %+v", imgRoute)
	}

	// 3. GET /v1/models lists image-fast (modality=image, available=true) AND active multimodal models as available=true.
	wModels := httptest.NewRecorder()
	h.ServeHTTP(wModels, newLocalReq(http.MethodGet, "/v1/models", nil))
	if wModels.Code != http.StatusOK {
		t.Fatalf("GET /v1/models = %d %s", wModels.Code, wModels.Body.String())
	}
	var modelsResp struct {
		Data []map[string]interface{} `json:"data"`
	}
	if err := json.Unmarshal(wModels.Body.Bytes(), &modelsResp); err != nil {
		t.Fatalf("decode /v1/models: %v", err)
	}
	byID := map[string]map[string]interface{}{}
	for _, entry := range modelsResp.Data {
		if id, ok := entry["id"].(string); ok {
			byID[id] = entry
		}
	}
	if m, ok := byID["image-fast"]; !ok || m["modality"] != "image" || m["available"] != true || m["is_route"] != true {
		t.Fatalf("expected image-fast route in /v1/models with modality=image available=true, got %+v", m)
	}
	if m, ok := byID["gpt-image-1"]; !ok || m["modality"] != "image" || m["available"] != true {
		t.Fatalf("expected gpt-image-1 available=true in /v1/models, got %+v", m)
	}
	if m, ok := byID["fal-ai/flux/schnell"]; !ok || m["modality"] != "image" || m["available"] != true {
		t.Fatalf("expected fal-ai/flux/schnell available=true in /v1/models, got %+v", m)
	}

	// 4. POST /api/models/test on gpt-image-1 returns skipped + supported_multimodal=true without disabling it.
	wProbe := httptest.NewRecorder()
	h.ServeHTTP(wProbe, newLocalReq(http.MethodPost, "/api/models/test", strings.NewReader(`{"provider":"openai","type":"openai_chat","model":"gpt-image-1","persist":true}`)))
	if wProbe.Code != http.StatusOK || !strings.Contains(wProbe.Body.String(), `"status":"skipped"`) || !strings.Contains(wProbe.Body.String(), `"supported_multimodal":true`) {
		t.Fatalf("unexpected probe response for multimodal model: %d %s", wProbe.Code, wProbe.Body.String())
	}

	// 5. End-to-end multimodal failover through virtual route "image-fast": fal (500) -> openai (200).
	wImg := httptest.NewRecorder()
	h.ServeHTTP(wImg, newLocalReq(http.MethodPost, "/v1/images/generations", strings.NewReader(`{"model":"image-fast","prompt":"sunset over mountains"}`)))
	if wImg.Code != http.StatusOK {
		t.Fatalf("POST /v1/images/generations via image-fast failed: %d %s", wImg.Code, wImg.Body.String())
	}
	if falCalls != 1 || openaiCalls != 1 {
		t.Fatalf("expected failover fal(1) -> openai(1), got fal=%d openai=%d", falCalls, openaiCalls)
	}
}
