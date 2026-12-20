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
