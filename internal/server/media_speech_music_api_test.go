package server

import (
	"encoding/base64"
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

func TestMediaEndpointsSpeechMusicAuthPauseAndErrors(t *testing.T) {
	home := t.TempDir()
	dataDir := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("GATEWAY_DATA_DIR", dataDir)

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]interface{}
		_ = json.NewDecoder(r.Body).Decode(&body)
		switch r.URL.Path {
		case "/v1/audio/speech":
			if body["input"] == "limited" {
				http.Error(w, "rate limited", http.StatusTooManyRequests)
				return
			}
			w.Header().Set("Content-Type", "audio/mpeg")
			_, _ = w.Write([]byte("SPEECH_BYTES"))
		case "/v1/audio/generations":
			w.Header().Set("Content-Type", "application/json")
			switch body["prompt"] {
			case "async":
				_ = json.NewEncoder(w).Encode(map[string]string{"task_id": "mus_9", "status": "processing"})
			case "limited":
				http.Error(w, "rate limited", http.StatusTooManyRequests)
			default:
				_ = json.NewEncoder(w).Encode(map[string]string{"b64_json": base64.StdEncoding.EncodeToString([]byte("WAVDATA")), "mime_type": "audio/wav"})
			}
		case "/v1/images/generations":
			http.Error(w, "forbidden", http.StatusForbidden)
		default:
			http.NotFound(w, r)
		}
	}))
	defer upstream.Close()

	dbPath := filepath.Join(dataDir, "gateway.db")
	mm, err := metrics.InitMetrics(dbPath)
	if err != nil {
		t.Fatalf("InitMetrics: %v", err)
	}
	defer mm.Close()
	cfg := &config.Config{
		Host: "127.0.0.1", Port: "8399", DBPath: dbPath, APIKey: "gw-key",
		ActiveProviders: []string{"oai"},
		Providers: []config.ProviderConfig{
			{Name: "oai", Type: "openai_compatible", BaseURL: upstream.URL + "/v1", APIKey: "sk", Models: []string{"tts-1", "musicgen-large", "gpt-image-1"}},
		},
	}
	rt := router.NewRouter(cfg, upstream.Client(), mm, adapter.NewRegistry())
	srv := NewServer(cfg, rt, mm, upstream.Client(), adapter.NewRegistry(), filepath.Join(dataDir, "config.toml"))
	handler := srv.Routes()

	do := func(method, path, body string, hdr map[string]string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.RemoteAddr = "127.0.0.1:54321"
		req.Host = "127.0.0.1:8399"
		req.Header.Set("Content-Type", "application/json")
		for k, v := range hdr {
			req.Header.Set(k, v)
		}
		rr := httptest.NewRecorder()
		handler.ServeHTTP(rr, req)
		return rr
	}
	auth := map[string]string{"Authorization": "Bearer gw-key"}

	// Method / auth / validation.
	for _, p := range []string{"/v1/audio/speech", "/v1/audio/music", "/v1/images/generations"} {
		if rr := do(http.MethodGet, p, "", auth); rr.Code != http.StatusMethodNotAllowed {
			t.Fatalf("GET %s = %d", p, rr.Code)
		}
		if rr := do(http.MethodPost, p, `{}`, nil); rr.Code != http.StatusUnauthorized {
			t.Fatalf("unauth POST %s = %d", p, rr.Code)
		}
		if rr := do(http.MethodPost, p, `{broken`, auth); rr.Code != http.StatusBadRequest {
			t.Fatalf("broken JSON %s = %d", p, rr.Code)
		}
		if rr := do(http.MethodPost, p, `{}`, auth); rr.Code != http.StatusBadRequest {
			t.Fatalf("empty body %s = %d", p, rr.Code)
		}
	}

	// Speech success (binary) with provider header and legacy "text" field.
	rr := do(http.MethodPost, "/v1/audio/speech", `{"model":"tts-1","text":"hello"}`, map[string]string{"Authorization": "Bearer gw-key", "X-Target-Provider": "oai", "X-No-Fallback": "true"})
	if rr.Code != 200 || rr.Body.String() != "SPEECH_BYTES" || rr.Header().Get("X-Provider") != "oai" {
		t.Fatalf("speech: %d %q hdr=%v", rr.Code, rr.Body.String(), rr.Header())
	}
	if rr := do(http.MethodPost, "/v1/audio/speech", `{"model":"tts-1","input":"limited"}`, auth); rr.Code != http.StatusTooManyRequests {
		t.Fatalf("speech upstream 429 should map to 429, got %d %s", rr.Code, rr.Body.String())
	}

	// Music: JSON (base64 default), raw audio via Accept, async task => 202, upstream 429.
	rr = do(http.MethodPost, "/v1/audio/music", `{"model":"musicgen-large","prompt":"calm"}`, auth)
	if rr.Code != 200 || !strings.Contains(rr.Body.String(), base64.StdEncoding.EncodeToString([]byte("WAVDATA"))) {
		t.Fatalf("music json: %d %s", rr.Code, rr.Body.String())
	}
	rr = do(http.MethodPost, "/v1/audio/music", `{"model":"musicgen-large","prompt":"calm"}`, map[string]string{"Authorization": "Bearer gw-key", "Accept": "audio/wav"})
	if rr.Code != 200 || rr.Body.String() != "WAVDATA" || rr.Header().Get("Content-Type") != "audio/wav" {
		t.Fatalf("music raw: %d %q ct=%q", rr.Code, rr.Body.String(), rr.Header().Get("Content-Type"))
	}
	rr = do(http.MethodPost, "/v1/audio/music", `{"model":"musicgen-large","prompt":"async"}`, auth)
	if rr.Code != http.StatusAccepted || !strings.Contains(rr.Body.String(), `"/v1/tasks/`) {
		t.Fatalf("music async: %d %s", rr.Code, rr.Body.String())
	}
	if rr := do(http.MethodPost, "/v1/audio/music", `{"model":"musicgen-large","prompt":"limited"}`, auth); rr.Code != http.StatusTooManyRequests {
		t.Fatalf("music upstream 429 = %d", rr.Code)
	}
	// Playground alias works without API key (admin alias).
	if rr := do(http.MethodPost, "/api/playground/audio/music", `{"model":"musicgen-large","prompt":"calm"}`, nil); rr.Code != 200 {
		t.Fatalf("playground music alias = %d %s", rr.Code, rr.Body.String())
	}
	// Image upstream 403 maps to 403.
	if rr := do(http.MethodPost, "/v1/images/generations", `{"prompt":"x"}`, auth); rr.Code != http.StatusForbidden {
		t.Fatalf("image upstream 403 = %d %s", rr.Code, rr.Body.String())
	}

	// Paused gateway rejects media calls.
	srv.mu.Lock()
	srv.paused = true
	srv.mu.Unlock()
	for _, p := range []string{"/v1/audio/speech", "/v1/audio/music", "/v1/images/generations"} {
		if rr := do(http.MethodPost, p, `{"prompt":"x","input":"x"}`, auth); rr.Code != http.StatusServiceUnavailable {
			t.Fatalf("paused %s = %d", p, rr.Code)
		}
	}
	_ = io.Discard
}
