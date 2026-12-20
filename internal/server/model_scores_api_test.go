package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"testing"

	"github.com/open-free-llm-api/lapwing/internal/config"
)

func TestHandleAPIModelScoresConfiguredAndQuery(t *testing.T) {
	tmpDir := t.TempDir()
	cfg := &config.Config{
		DBPath: filepath.Join(tmpDir, "gateway.db"),
		Providers: []config.ProviderConfig{
			{
				Name:   "google-gemini",
				Type:   "gemini",
				APIKey: "test-key",
				Models: []string{
					"gemini-helium",
					"models/gemini-2.5-flash",
					"deepseek-r1-distill-qwen-32b",
				},
			},
			{
				Name: "cloudflare-workers-ai",
				Type: "openai",
				Models: []string{
					"@cf/deepseek-ai/deepseek-v4.1-flash-1214",
					"@cf/thinkingmachines/inkling-2-small",
				},
			},
		},
	}

	srv := NewServer(cfg, nil, nil, &http.Client{}, nil, filepath.Join(tmpDir, "config.toml"))
	handler := srv.Routes()

	// 1. Default query resolves all configured provider models
	req := httptest.NewRequest(http.MethodGet, "/api/models/scores", nil)
	req.RemoteAddr = "127.0.0.1:54321"
	req.Host = "127.0.0.1:8399"
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/models/scores status = %d, body = %s", rec.Code, rec.Body.String())
	}

	var body apiModelScoresResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("failed decoding response: %v", err)
	}
	if body.ModelCount < 200 {
		t.Fatalf("expected >= 200 catalog models, got %d", body.ModelCount)
	}
	helium, ok := body.Scores["gemini-helium"]
	if !ok || helium.AAIntelligence == nil || *helium.AAIntelligence != 55 || helium.Tier != "S" {
		t.Fatalf("expected gemini-helium score 55 tier S, got ok=%v %+v", ok, helium)
	}
	if _, ok := body.Scores["models/gemini-2.5-flash"]; !ok {
		t.Fatalf("expected models/gemini-2.5-flash to resolve")
	}
	if _, ok := body.Scores["@cf/deepseek-ai/deepseek-v4.1-flash-1214"]; !ok {
		t.Fatalf("expected cloudflare deepseek-v4.1-flash-1214 to resolve")
	}
	if _, ok := body.Scores["deepseek-r1-distill-qwen-32b"]; ok {
		t.Fatalf("distilled model must NOT match flagship score")
	}

	// 2. Explicit ?models=... lookup works for arbitrary unsaved provider lists
	q := url.Values{}
	q.Set("models", "openrouter/google/gemini-helium:free,moonshotai/kimi-k3.1-pro,unknown-model-xyz")
	req2 := httptest.NewRequest(http.MethodGet, "/api/models/scores?"+q.Encode(), nil)
	req2.RemoteAddr = "127.0.0.1:54321"
	req2.Host = "127.0.0.1:8399"
	rec2 := httptest.NewRecorder()
	handler.ServeHTTP(rec2, req2)

	if rec2.Code != http.StatusOK {
		t.Fatalf("GET /api/models/scores?models=... status = %d", rec2.Code)
	}
	var body2 apiModelScoresResponse
	if err := json.Unmarshal(rec2.Body.Bytes(), &body2); err != nil {
		t.Fatalf("failed decoding query response: %v", err)
	}
	if len(body2.Scores) != 2 {
		t.Fatalf("expected 2 matched scores, got %d: %+v", len(body2.Scores), body2.Scores)
	}
	if kimi, ok := body2.Scores["moonshotai/kimi-k3.1-pro"]; !ok || kimi.Tier != "A" {
		t.Fatalf("expected kimi-k3.1-pro tier A, got ok=%v %+v", ok, kimi)
	}

	// 3. Localhost guard blocks non-local requests
	reqRemote := httptest.NewRequest(http.MethodGet, "/api/models/scores", nil)
	reqRemote.RemoteAddr = "198.51.100.42:12345"
	reqRemote.Host = "127.0.0.1:8399"
	recRemote := httptest.NewRecorder()
	handler.ServeHTTP(recRemote, reqRemote)
	if recRemote.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for non-local /api/models/scores, got %d", recRemote.Code)
	}

	// 4. Non-GET method returns 405
	reqPost := httptest.NewRequest(http.MethodPost, "/api/models/scores", nil)
	reqPost.RemoteAddr = "127.0.0.1:54321"
	reqPost.Host = "127.0.0.1:8399"
	recPost := httptest.NewRecorder()
	handler.ServeHTTP(recPost, reqPost)
	if recPost.Code != http.StatusMethodNotAllowed {
		t.Fatalf("expected 405 for POST /api/models/scores, got %d", recPost.Code)
	}
}
