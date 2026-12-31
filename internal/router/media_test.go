package router

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/open-free-llm-api/lapwing/internal/adapter"
	"github.com/open-free-llm-api/lapwing/internal/config"
	"github.com/open-free-llm-api/lapwing/internal/metrics"
	"github.com/open-free-llm-api/lapwing/internal/model"
)

func TestRouterMediaFailoverPinsRoutesAndSTTFallback(t *testing.T) {
	var primaryHits atomic.Int32
	primary := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		primaryHits.Add(1)
		http.Error(w, `{"error":"upstream down"}`, http.StatusInternalServerError)
	}))
	defer primary.Close()

	var backupHits atomic.Int32
	backup := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		backupHits.Add(1)
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/v1/images/generations":
			_ = json.NewEncoder(w).Encode(map[string]interface{}{
				"created": 1,
				"data":    []map[string]string{{"b64_json": base64.StdEncoding.EncodeToString([]byte("BACKUP"))}},
			})
		case "/v1/videos/up_term":
			t.Errorf("RefreshMediaTask must not hit upstream for terminal task")
		default:
			http.NotFound(w, r)
		}
	}))
	defer backup.Close()

	gemini := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]interface{}{
			"candidates": []map[string]interface{}{
				{"content": map[string]interface{}{"parts": []map[string]string{{"text": "gemini fallback transcript"}}}},
			},
		})
	}))
	defer gemini.Close()

	dbPath := filepath.Join(t.TempDir(), "gateway.db")
	mm, err := metrics.InitMetrics(dbPath)
	if err != nil {
		t.Fatalf("InitMetrics: %v", err)
	}
	defer mm.Close()

	cfg := &config.Config{
		DBPath:          dbPath,
		ActiveProviders: []string{"primary", "backup", "studio"},
		Providers: []config.ProviderConfig{
			{Name: "primary", Type: "openai_compatible", BaseURL: primary.URL + "/v1", APIKey: "sk-1", Models: []string{"gpt-image-1"}},
			{Name: "backup", Type: "openai_compatible", BaseURL: backup.URL + "/v1", APIKey: "sk-2", Models: []string{"gpt-image-1"}},
			{Name: "disabled-prov", Type: "openai_compatible", BaseURL: backup.URL + "/v1", APIKey: "sk-3", Models: []string{"gpt-image-1"}},
			{Name: "studio", Type: "google_ai_studio", BaseURL: gemini.URL, APIKey: "gk", Models: []string{"gemini-2.5-flash"}},
			{Name: "keyless", Type: "openai_compatible", BaseURL: "https://api.openai.com/v1", Models: []string{"gpt-image-1"}},
		},
		Routes: []config.RouteConfig{
			{
				ID:       "image-chain",
				Strategy: config.RouteStrategyPriority,
				Targets: []config.RouteTarget{
					{Provider: "primary", Model: "gpt-image-1"},
					{Provider: "backup", Model: "gpt-image-1"},
				},
			},
		},
	}

	rt := NewRouter(cfg, backup.Client(), mm, adapter.NewRegistry())

	// 1. Failover across primary -> backup
	res, err := rt.ExecuteImageGen(context.Background(), model.ImageGenRequest{Prompt: "cat", Model: "gpt-image-1"})
	if err != nil || !res.FailoverUsed || res.ProviderUsed != "backup" {
		t.Fatalf("expected failover to backup, got resp=%+v err=%v", res, err)
	}

	// 2. NoFallback stops after first failure
	primaryHits.Store(0)
	backupHits.Store(0)
	if _, err := rt.ExecuteImageGen(context.Background(), model.ImageGenRequest{Prompt: "cat", Model: "gpt-image-1", TargetProvider: "primary", NoFallback: true}); err == nil {
		t.Fatalf("expected error with NoFallback on primary")
	}
	if primaryHits.Load() != 1 || backupHits.Load() != 0 {
		t.Fatalf("expected only primary hit, got primary=%d backup=%d", primaryHits.Load(), backupHits.Load())
	}

	// 3. provider/model prefix syntax routes directly to backup
	resPref, err := rt.ExecuteImageGen(context.Background(), model.ImageGenRequest{Prompt: "dog", Model: "backup/gpt-image-1"})
	if err != nil || resPref.ProviderUsed != "backup" || resPref.ExecutedModel != "gpt-image-1" {
		t.Fatalf("provider/model prefix failed: %+v %v", resPref, err)
	}

	// 4. Custom virtual route chain fails over cleanly (clear prior cooldown so primary is tried first).
	rt.pool.markSuccess("primary", "gpt-image-1")
	resRoute, err := rt.ExecuteImageGen(context.Background(), model.ImageGenRequest{Prompt: "tree", Model: "image-chain"})
	if err != nil || resRoute.ProviderUsed != "backup" || !resRoute.FailoverUsed {
		t.Fatalf("custom route chain failed: %+v %v", resRoute, err)
	}

	// 5. Frozen primary is placed behind healthy backup so primary isn't even tried first.
	primaryHits.Store(0)
	rt.pool.noteRateLimit429At("primary", time.Now())
	rt.pool.noteRateLimit429At("primary", time.Now())
	rt.pool.noteRateLimit429At("primary", time.Now())
	resFrozen, err := rt.ExecuteImageGen(context.Background(), model.ImageGenRequest{Prompt: "lake", Model: "auto"})
	if err != nil || resFrozen.ProviderUsed != "backup" {
		t.Fatalf("expected healthy backup chosen over frozen primary: %+v %v", resFrozen, err)
	}

	// 6. Disabled model is skipped.
	cfg2 := cfg.Clone()
	cfg2.Providers[1].ModelStatus = map[string]config.ModelHealth{"gpt-image-1": {Available: true, Disabled: true}}
	rt.UpdateConfig(cfg2)
	if _, err := rt.resolveMediaCandidates(config.ModalityImage, "auto", "backup", true); err == nil {
		t.Fatalf("expected disabled image model rejected on backup")
	}

	// 7. audio_stt auto falls back to active Gemini chat model when no whisper model exists.
	stRes, err := rt.ExecuteTranscribe(context.Background(), model.AudioTranscribeRequest{FileData: []byte("raw"), FileName: "voice.mp3"})
	if err != nil || stRes.ProviderUsed != "studio" || !strings.Contains(stRes.Text, "gemini fallback") {
		t.Fatalf("expected Gemini STT fallback, got %+v %v", stRes, err)
	}

	// 8. RefreshMediaTask is a no-op for terminal tasks.
	termTask := &model.MediaTask{ID: "t_term", Provider: "backup", UpstreamTaskID: "up_term", Status: model.MediaTaskStatusCompleted}
	outTerm, err := rt.RefreshMediaTask(context.Background(), termTask)
	if err != nil || outTerm.Status != model.MediaTaskStatusCompleted {
		t.Fatalf("RefreshMediaTask terminal failed: %+v %v", outTerm, err)
	}

	// 9. Explicitly disabled model is NOT re-added by Step 4 fallback, and unknown model is NOT broadcast to generic openai_compatible.
	if _, err := rt.resolveMediaCandidates(config.ModalityImage, "gpt-image-1", "backup", true); err == nil {
		t.Fatalf("expected explicitly disabled gpt-image-1 rejected even when requested by name")
	}
	if cands, err := rt.resolveMediaCandidates(config.ModalityImage, "totally-unknown-custom-img-model", "", false); err == nil {
		t.Fatalf("expected unknown model NOT blindly broadcast to generic openai_compatible providers, got %+v", cands)
	}
}

func TestRouterExecuteEmbeddingsAndDecisionsFailoverAndDualMode(t *testing.T) {
	p1Srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte(`{"error":"down"}`))
	}))
	defer p1Srv.Close()

	p2Srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/v1/embeddings":
			_, _ = w.Write([]byte(`{"object":"list","model":"text-embedding-3-small","data":[{"object":"embedding","index":0,"embedding":[0.5,0.5]}],"usage":{"prompt_tokens":4,"total_tokens":4}}`))
		case "/v1/decisions":
			_, _ = w.Write([]byte(`{"model":"gpt-6-luna","answers":{"q1":{"type":"predicate","probability":0.85}},"usage":{"input_tokens":15,"output_tokens":0}}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer p2Srv.Close()

	enabled := true
	cfg := &config.Config{
		ActiveProviders: []string{"fal-media", "emb-fail", "oai-good"},
		Providers: []config.ProviderConfig{
			{
				// Media-only fal adapter must be skipped by supportsModalityAdapter for embedding/decision.
				Name:   "fal-media",
				Type:   "fal",
				APIKey: "fal-key",
				Models: []string{"fal-ai/custom-embedding", "fal-ai/custom-decision"},
			},
			{
				Name:    "emb-fail",
				Type:    "openai_chat",
				BaseURL: p1Srv.URL + "/v1",
				APIKey:  "sk-1",
				Models:  []string{"text-embedding-3-small", "openai/gpt-6-luna-decisions"},
			},
			{
				Name:    "oai-good",
				Type:    "openai_chat",
				BaseURL: p2Srv.URL + "/v1",
				APIKey:  "sk-2",
				Models:  []string{"text-embedding-3-small", "gpt-6-luna"},
				ModelStatus: map[string]config.ModelHealth{
					"gpt-6-luna": {Available: true},
				},
			},
		},
		Routes: []config.RouteConfig{
			{
				ID:       "decide-route",
				Strategy: "priority",
				Enabled:  &enabled,
				Targets: []config.RouteTarget{
					{Provider: "emb-fail", Model: "openai/gpt-6-luna-decisions", Enabled: &enabled},
					{Provider: "oai-good", Model: "gpt-6-luna", Enabled: &enabled},
				},
			},
		},
	}

	rt := NewRouter(cfg, p2Srv.Client(), nil, adapter.NewRegistry())

	// 1. ExecuteEmbeddings skips fal-media, tries emb-fail (500), fails over to oai-good.
	embRes, err := rt.ExecuteEmbeddings(context.Background(), model.EmbeddingRequest{
		Model:  "auto",
		Inputs: []string{"router test"},
	})
	if err != nil || embRes.ProviderUsed != "oai-good" || !embRes.FailoverUsed {
		t.Fatalf("ExecuteEmbeddings failover failed: err=%v res=%+v", err, embRes)
	}

	// 2. ExecuteEmbeddings NoFallback error branch.
	if _, err := rt.ExecuteEmbeddings(context.Background(), model.EmbeddingRequest{
		Model:          "text-embedding-3-small",
		TargetProvider: "emb-fail",
		NoFallback:     true,
		Inputs:         []string{"fail fast"},
	}); err == nil {
		t.Fatal("expected NoFallback ExecuteEmbeddings to return error")
	}

	// 3. ExecuteDecisions via custom route with dual-mode gpt-6-luna target + failover.
	decRes, err := rt.ExecuteDecisions(context.Background(), model.DecisionRequest{
		Model:     "decide-route",
		InputText: "check",
		Questions: []model.DecisionQuestion{{Name: "q1", Type: "noul", Instructions: "ok?"}},
	})
	if err != nil || decRes.ProviderUsed != "oai-good" || decRes.ExecutedModel != "gpt-6-luna" || !decRes.FailoverUsed {
		t.Fatalf("ExecuteDecisions route failover failed: err=%v res=%+v", err, decRes)
	}

	// 4. ExecuteDecisions NoFallback error branch.
	if _, err := rt.ExecuteDecisions(context.Background(), model.DecisionRequest{
		Model:          "openai/gpt-6-luna-decisions",
		TargetProvider: "emb-fail",
		NoFallback:     true,
		InputText:      "fail fast",
		Questions:      []model.DecisionQuestion{{Name: "q1", Type: "noul", Instructions: "ok?"}},
	}); err == nil {
		t.Fatal("expected NoFallback ExecuteDecisions to return error")
	}

	// 5. ExecuteDecisions Model="auto" pinned to provider owning only dual-mode gpt-6-luna (exercises isProviderModelDualDecisionReady).
	autoPinnedRes, err := rt.ExecuteDecisions(context.Background(), model.DecisionRequest{
		Model:          "auto",
		TargetProvider: "oai-good",
		InputText:      "auto dual mode",
		Questions:      []model.DecisionQuestion{{Name: "q1", Type: "noul", Instructions: "ok?"}},
	})
	if err != nil || autoPinnedRes.ExecutedModel != "gpt-6-luna" {
		t.Fatalf("expected auto pinned to oai-good to select dual-mode gpt-6-luna, err=%v res=%+v", err, autoPinnedRes)
	}

	// 6. Failed-probe gpt-6-luna (Available: false) or third-party non-OpenAI chat proxy must NOT be treated as decision-ready.
	deadProv := config.ProviderConfig{
		Name:    "dead-luna",
		BaseURL: "https://api.openai.com/v1",
		Models:  []string{"gpt-6-luna"},
		ModelStatus: map[string]config.ModelHealth{
			"gpt-6-luna": {Available: false, Error: "401 Unauthorized"},
		},
	}
	if isProviderModelDualDecisionReady(deadProv, "gpt-6-luna") {
		t.Fatal("expected failed-probe gpt-6-luna to be rejected by isProviderModelDualDecisionReady")
	}
	thirdPartyRelay := config.ProviderConfig{
		Name:    "opencode-zen",
		Type:    "openai_chat",
		BaseURL: "https://opencode.ai/zen/v1",
		Models:  []string{"gpt-6-luna"},
		ModelStatus: map[string]config.ModelHealth{
			"gpt-6-luna": {Available: true},
		},
	}
	if isProviderModelDualDecisionReady(thirdPartyRelay, "gpt-6-luna") {
		t.Fatal("expected third-party chat-only relay (opencode.ai) gpt-6-luna to be excluded from dual-mode /decisions")
	}
}
