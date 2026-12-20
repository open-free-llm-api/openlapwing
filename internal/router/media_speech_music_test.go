package router

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/open-free-llm-api/lapwing/internal/adapter"
	"github.com/open-free-llm-api/lapwing/internal/config"
	"github.com/open-free-llm-api/lapwing/internal/metrics"
	"github.com/open-free-llm-api/lapwing/internal/model"
)

func TestRouterSpeechAndMusicFailoverTasksAndErrors(t *testing.T) {
	down := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "down", http.StatusInternalServerError)
	}))
	defer down.Close()

	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]interface{}
		_ = json.NewDecoder(r.Body).Decode(&body)
		switch r.URL.Path {
		case "/v1/audio/speech":
			w.Header().Set("Content-Type", "audio/mpeg")
			_, _ = w.Write([]byte("SPEECH"))
		case "/v1/audio/generations":
			w.Header().Set("Content-Type", "application/json")
			if body["prompt"] == "async" {
				_ = json.NewEncoder(w).Encode(map[string]string{"task_id": "mus_async", "status": "processing"})
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]string{"b64_json": base64.StdEncoding.EncodeToString([]byte("MUSIC")), "mime_type": "audio/wav"})
		default:
			http.NotFound(w, r)
		}
	}))
	defer up.Close()

	dbPath := filepath.Join(t.TempDir(), "gateway.db")
	mm, err := metrics.InitMetrics(dbPath)
	if err != nil {
		t.Fatalf("InitMetrics: %v", err)
	}
	defer mm.Close()
	cfg := &config.Config{
		DBPath:          dbPath,
		ActiveProviders: []string{"bad", "good"},
		Providers: []config.ProviderConfig{
			{Name: "bad", Type: "openai_compatible", BaseURL: down.URL + "/v1", APIKey: "k1", Models: []string{"tts-1", "musicgen-large"}},
			{Name: "good", Type: "openai_compatible", BaseURL: up.URL + "/v1", APIKey: "k2", Models: []string{"tts-1", "musicgen-large"}},
		},
	}
	r := NewRouter(cfg, http.DefaultClient, mm, adapter.NewRegistry())
	ctx := context.Background()

	// Speech: first candidate fails (500) → failover to "good".
	sp, err := r.ExecuteSpeechGen(ctx, model.SpeechRequest{Model: "tts-1", Input: "hello", Client: "t"})
	if err != nil || sp.ProviderUsed != "good" || !sp.FailoverUsed || string(sp.AudioBytes) != "SPEECH" {
		t.Fatalf("speech failover: %+v %v", sp, err)
	}
	// NoFallback surfaces the first provider's error without trying the second.
	if _, err := r.ExecuteSpeechGen(ctx, model.SpeechRequest{Model: "tts-1", Input: "hello", NoFallback: true, TargetProvider: "bad"}); err == nil {
		t.Fatalf("expected NoFallback speech error from bad provider")
	}
	// No credentials / providers → no-candidate error.
	empty := NewRouter(&config.Config{DBPath: dbPath}, http.DefaultClient, mm, adapter.NewRegistry())
	if _, err := empty.ExecuteSpeechGen(ctx, model.SpeechRequest{Model: "tts-1", Input: "x"}); err == nil || !strings.Contains(err.Error(), "no active provider") {
		t.Fatalf("expected no-provider error, got %v", err)
	}
	// Cancelled context aborts after the first failing attempt.
	cctx, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := r.ExecuteSpeechGen(cctx, model.SpeechRequest{Model: "tts-1", Input: "x", TargetProvider: "bad"}); err == nil {
		t.Fatalf("expected cancelled-context speech error")
	}

	// Music: sync success after failover, then async task persisted with generated local ID.
	mu, err := r.ExecuteMusicGen(ctx, model.MusicGenRequest{Model: "musicgen-large", Prompt: "calm", Client: "t"})
	if err != nil || mu.ProviderUsed != "good" || !mu.FailoverUsed || string(mu.AudioBytes) != "MUSIC" {
		t.Fatalf("music failover: %+v %v", mu, err)
	}
	asyncMu, err := r.ExecuteMusicGen(ctx, model.MusicGenRequest{Model: "musicgen-large", Prompt: "async", Client: "mcp", TargetProvider: "good"})
	if err != nil || asyncMu.Task == nil || asyncMu.Task.ID == "" || asyncMu.Task.Client != "mcp" {
		t.Fatalf("async music task: %+v %v", asyncMu, err)
	}
	if saved, gerr := mm.GetMediaTask(asyncMu.Task.ID); gerr != nil || saved.UpstreamTaskID != "mus_async" {
		t.Fatalf("async task not persisted: %+v %v", saved, gerr)
	}
	if _, err := r.ExecuteMusicGen(ctx, model.MusicGenRequest{Model: "musicgen-large", Prompt: "x", NoFallback: true, TargetProvider: "bad"}); err == nil {
		t.Fatalf("expected NoFallback music error")
	}
	if _, err := empty.ExecuteMusicGen(ctx, model.MusicGenRequest{Model: "musicgen-large", Prompt: "x"}); err == nil {
		t.Fatalf("expected no-provider music error")
	}
	if _, err := r.ExecuteMusicGen(cctx, model.MusicGenRequest{Model: "musicgen-large", Prompt: "x", TargetProvider: "bad"}); err == nil {
		t.Fatalf("expected cancelled-context music error")
	}
}
