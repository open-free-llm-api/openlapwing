package server

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/open-free-llm-api/lapwing/internal/adapter"
	"github.com/open-free-llm-api/lapwing/internal/config"
	"github.com/open-free-llm-api/lapwing/internal/metrics"
	"github.com/open-free-llm-api/lapwing/internal/router"
)

func TestFetchUpstreamModelsForMediaAndSeeAPIProviders(t *testing.T) {
	var evilCalled atomic.Bool
	var falPages atomic.Int32
	var repPages atomic.Int32

	client := &http.Client{
		Transport: responseTransport(func(req *http.Request) (*http.Response, error) {
			switch {
			// 1. fal.ai: official queue.fal.run remaps to api.fal.ai/v1/models with Key auth + cursor pagination
			case req.URL.Host == "api.fal.ai" && req.URL.Path == "/v1/models":
				if req.Header.Get("Authorization") != "Key fal-good:secret" {
					return &http.Response{
						StatusCode: http.StatusUnauthorized,
						Header:     http.Header{"Content-Type": []string{"application/json"}},
						Body:       io.NopCloser(strings.NewReader(`{"error":{"message":"Invalid key fal-bad:secret"}}`)),
					}, nil
				}
				falPages.Add(1)
				if req.URL.Query().Get("cursor") == "page2" {
					return &http.Response{
						StatusCode: http.StatusOK,
						Header:     http.Header{"Content-Type": []string{"application/json"}},
						Body:       io.NopCloser(strings.NewReader(`{"models":[{"endpoint_id":"fal-ai/kling-video/v2/text-to-video"}],"has_more":false}`)),
					}, nil
				}
				return &http.Response{
					StatusCode: http.StatusOK,
					Header:     http.Header{"Content-Type": []string{"application/json"}},
					Body:       io.NopCloser(strings.NewReader(`{"models":[{"endpoint_id":"fal-ai/flux/schnell"},{"endpoint_id":"fal-ai/flux/dev"}],"next_cursor":"page2","has_more":true}`)),
				}, nil

			// 2. kie.ai: /api/v1/models with Bearer auth + HTTP 200 wrapped error code 401
			case req.URL.Host == "api.kie.ai" && req.URL.Path == "/api/v1/models":
				if req.Header.Get("Authorization") != "Bearer kie-good-secret" {
					return &http.Response{
						StatusCode: http.StatusOK,
						Header:     http.Header{"Content-Type": []string{"application/json"}},
						Body:       io.NopCloser(strings.NewReader(`{"code":401,"msg":"Unauthorized key kie-bad-secret"}`)),
					}, nil
				}
				return &http.Response{
					StatusCode: http.StatusOK,
					Header:     http.Header{"Content-Type": []string{"application/json"}},
					Body:       io.NopCloser(strings.NewReader(`{"code":200,"msg":"ok","data":[{"model":"kling-v2"},{"id":"veo-3-fast"}]}`)),
				}, nil

			// 3. Replicate: /v1/models with results[].owner/name + cross-origin next blocked
			case req.URL.Host == "api.replicate.com" && req.URL.Path == "/v1/models":
				if req.Header.Get("Authorization") != "Bearer r8-good-token" {
					return &http.Response{
						StatusCode: http.StatusUnauthorized,
						Header:     http.Header{"Content-Type": []string{"application/json"}},
						Body:       io.NopCloser(strings.NewReader(`{"title":"Unauthenticated","status":401}`)),
					}, nil
				}
				repPages.Add(1)
				if req.URL.Query().Get("cursor") == "c2" {
					return &http.Response{
						StatusCode: http.StatusOK,
						Header:     http.Header{"Content-Type": []string{"application/json"}},
						// Malicious cross-origin next URL must NEVER be followed with Authorization header!
						Body: io.NopCloser(strings.NewReader(`{"results":[{"owner":"openai","name":"whisper"}],"next":"https://evil.example.com/steal"}`)),
					}, nil
				}
				return &http.Response{
					StatusCode: http.StatusOK,
					Header:     http.Header{"Content-Type": []string{"application/json"}},
					Body:       io.NopCloser(strings.NewReader(`{"results":[{"owner":"black-forest-labs","name":"flux-schnell"}],"next":"https://api.replicate.com/v1/models?cursor=c2"}`)),
				}, nil

			case req.URL.Host == "evil.example.com":
				evilCalled.Store(true)
				return &http.Response{
					StatusCode: http.StatusOK,
					Header:     make(http.Header),
					Body:       io.NopCloser(strings.NewReader(`{}`)),
				}, nil

			// 4. SeeAPI: /v1/models with Bearer auth
			case req.URL.Host == "api.seeapi.com" && req.URL.Path == "/v1/models":
				if req.Header.Get("Authorization") != "Bearer see-good-key" {
					return &http.Response{
						StatusCode: http.StatusUnauthorized,
						Header:     http.Header{"Content-Type": []string{"application/json"}},
						Body:       io.NopCloser(strings.NewReader(`{"error":{"code":"unauthorized"}}`)),
					}, nil
				}
				return &http.Response{
					StatusCode: http.StatusOK,
					Header:     http.Header{"Content-Type": []string{"application/json"}},
					Body:       io.NopCloser(strings.NewReader(`{"object":"list","data":[{"id":"gpt-4o"},{"id":"nano-banana-3"},{"id":"seedance-2.5"}]}`)),
				}, nil

			default:
				return &http.Response{
					StatusCode: http.StatusNotFound,
					Header:     make(http.Header),
					Body:       io.NopCloser(strings.NewReader("unexpected url: " + req.URL.String())),
				}, nil
			}
		}),
	}

	cfg := &config.Config{}
	s := NewServer(cfg, router.NewRouter(cfg, client, nil, adapter.NewRegistry()), nil, client, adapter.NewRegistry(), "")

	postFetch := func(payload string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		s.handleAPIFetchModels(w, newLocalReq(http.MethodPost, "/api/providers/fetch-models", strings.NewReader(payload)))
		return w
	}

	// fal.ai happy path + bad key redaction
	wFal := postFetch(`{"type":"fal","base_url":"https://queue.fal.run","api_key":"fal-good:secret"}`)
	if wFal.Code != http.StatusOK || !strings.Contains(wFal.Body.String(), "fal-ai/flux/schnell") || !strings.Contains(wFal.Body.String(), "fal-ai/kling-video/v2/text-to-video") {
		t.Fatalf("fal fetch failed: %d %s", wFal.Code, wFal.Body.String())
	}
	if falPages.Load() != 2 {
		t.Fatalf("expected 2 fal pages fetched, got %d", falPages.Load())
	}
	wFalBad := postFetch(`{"type":"fal","base_url":"https://queue.fal.run","api_key":"fal-bad:secret"}`)
	if wFalBad.Code != http.StatusBadRequest || strings.Contains(wFalBad.Body.String(), "fal-bad:secret") {
		t.Fatalf("fal bad key should return 400 and redact key, got %d %s", wFalBad.Code, wFalBad.Body.String())
	}

	// kie.ai happy path + HTTP 200 code 401 detection & redaction
	wKie := postFetch(`{"type":"kie","base_url":"https://api.kie.ai","api_key":"kie-good-secret"}`)
	if wKie.Code != http.StatusOK || !strings.Contains(wKie.Body.String(), "kling-v2") || !strings.Contains(wKie.Body.String(), "veo-3-fast") {
		t.Fatalf("kie fetch failed: %d %s", wKie.Code, wKie.Body.String())
	}
	wKieBad := postFetch(`{"type":"kie","base_url":"https://api.kie.ai","api_key":"kie-bad-secret"}`)
	if wKieBad.Code != http.StatusBadRequest || strings.Contains(wKieBad.Body.String(), "kie-bad-secret") {
		t.Fatalf("kie code=401 should return 400 and redact key, got %d %s", wKieBad.Code, wKieBad.Body.String())
	}

	// Replicate happy path + cross-origin next SSRF guard
	wRep := postFetch(`{"type":"replicate","base_url":"https://api.replicate.com/v1","api_key":"r8-good-token"}`)
	if wRep.Code != http.StatusOK || !strings.Contains(wRep.Body.String(), "black-forest-labs/flux-schnell") || !strings.Contains(wRep.Body.String(), "openai/whisper") {
		t.Fatalf("replicate fetch failed: %d %s", wRep.Code, wRep.Body.String())
	}
	if evilCalled.Load() {
		t.Fatalf("CRITICAL: Replicate pagination followed cross-origin next URL")
	}
	if repPages.Load() != 2 {
		t.Fatalf("expected 2 replicate pages fetched, got %d", repPages.Load())
	}

	// SeeAPI default empty base_url AND root base_url without /v1
	wSeeEmpty := postFetch(`{"type":"seeapi","base_url":"","api_key":"see-good-key"}`)
	if wSeeEmpty.Code != http.StatusOK || !strings.Contains(wSeeEmpty.Body.String(), "gpt-4o") || !strings.Contains(wSeeEmpty.Body.String(), "seedance-2.5") {
		t.Fatalf("seeapi default fetch failed: %d %s", wSeeEmpty.Code, wSeeEmpty.Body.String())
	}
	wSeeRoot := postFetch(`{"type":"seeapi","base_url":"https://api.seeapi.com","api_key":"see-good-key"}`)
	if wSeeRoot.Code != http.StatusOK || !strings.Contains(wSeeRoot.Body.String(), "nano-banana-3") {
		t.Fatalf("seeapi root fetch failed: %d %s", wSeeRoot.Code, wSeeRoot.Body.String())
	}
}

func TestProviderTestRealAuthAndSeeAPIFullModalityChat(t *testing.T) {
	tmp := t.TempDir()
	dbPath := filepath.Join(tmp, "gateway.db")
	mm, err := metrics.InitMetrics(dbPath)
	if err != nil {
		t.Fatalf("InitMetrics: %v", err)
	}
	defer mm.Close()

	var seeChatCalls atomic.Int32
	client := &http.Client{
		Transport: responseTransport(func(req *http.Request) (*http.Response, error) {
			switch {
			case req.URL.Host == "api.fal.ai" && req.URL.Path == "/v1/models":
				if req.Header.Get("Authorization") == "Key fal-valid" {
					return &http.Response{
						StatusCode: http.StatusOK,
						Header:     http.Header{"Content-Type": []string{"application/json"}},
						Body:       io.NopCloser(strings.NewReader(`{"models":[]}`)),
					}, nil
				}
				return &http.Response{
					StatusCode: http.StatusUnauthorized,
					Header:     http.Header{"Content-Type": []string{"application/json"}},
					Body:       io.NopCloser(strings.NewReader(`{"error":{"message":"Invalid API key"}}`)),
				}, nil

			case req.URL.Host == "api.kie.ai" && req.URL.Path == "/api/v1/models":
				if req.Header.Get("Authorization") == "Bearer kie-valid" {
					return &http.Response{
						StatusCode: http.StatusOK,
						Header:     http.Header{"Content-Type": []string{"application/json"}},
						Body:       io.NopCloser(strings.NewReader(`{"code":200,"data":[]}`)),
					}, nil
				}
				return &http.Response{
					StatusCode: http.StatusOK,
					Header:     http.Header{"Content-Type": []string{"application/json"}},
					Body:       io.NopCloser(strings.NewReader(`{"code":401,"msg":"Unauthorized"}`)),
				}, nil

			case req.URL.Host == "api.replicate.com" && req.URL.Path == "/v1/account":
				if req.Header.Get("Authorization") == "Bearer rep-valid" {
					return &http.Response{
						StatusCode: http.StatusOK,
						Header:     http.Header{"Content-Type": []string{"application/json"}},
						Body:       io.NopCloser(strings.NewReader(`{"type":"user","username":"alice"}`)),
					}, nil
				}
				return &http.Response{
					StatusCode: http.StatusUnauthorized,
					Header:     http.Header{"Content-Type": []string{"application/json"}},
					Body:       io.NopCloser(strings.NewReader(`{"title":"Unauthenticated"}`)),
				}, nil

			case req.URL.Host == "proxy.replicate.local" && req.URL.Path == "/v1/account":
				return &http.Response{
					StatusCode: http.StatusNotFound,
					Header:     make(http.Header),
					Body:       io.NopCloser(strings.NewReader(`not found`)),
				}, nil
			case req.URL.Host == "proxy.replicate.local" && req.URL.Path == "/v1/models":
				return &http.Response{
					StatusCode: http.StatusOK,
					Header:     http.Header{"Content-Type": []string{"application/json"}},
					Body:       io.NopCloser(strings.NewReader(`{"results":[{"owner":"meta","name":"musicgen"}]}`)),
				}, nil

			case req.URL.Host == "api.seeapi.com" && req.URL.Path == "/v1/chat/completions":
				seeChatCalls.Add(1)
				return &http.Response{
					StatusCode: http.StatusOK,
					Header:     http.Header{"Content-Type": []string{"application/json"}},
					Body:       io.NopCloser(strings.NewReader(`{"id":"chatcmpl-see","object":"chat.completion","model":"gpt-4o","choices":[{"index":0,"message":{"role":"assistant","content":"hello from seeapi"},"finish_reason":"stop"}],"usage":{"prompt_tokens":4,"completion_tokens":3,"total_tokens":7}}`)),
				}, nil

			case req.URL.Host == "api.seeapi.com" && req.URL.Path == "/v1/models":
				return &http.Response{
					StatusCode: http.StatusUnauthorized,
					Header:     http.Header{"Content-Type": []string{"application/json"}},
					Body:       io.NopCloser(strings.NewReader(`{"error":{"code":"unauthorized"}}`)),
				}, nil

			default:
				return &http.Response{
					StatusCode: http.StatusNotFound,
					Header:     make(http.Header),
					Body:       io.NopCloser(strings.NewReader("unexpected: " + req.URL.String())),
				}, nil
			}
		}),
	}

	cfg := &config.Config{
		DBPath:          dbPath,
		ActiveProviders: []string{"fal-ok", "fal-bad", "kie-bad", "rep-ok", "rep-proxy", "seeapi-full", "seeapi-media-bad"},
		Providers: []config.ProviderConfig{
			{Name: "fal-ok", Type: "fal", BaseURL: "https://queue.fal.run", APIKey: "fal-valid", Models: []string{"fal-ai/flux/schnell"}},
			{Name: "fal-bad", Type: "fal", BaseURL: "https://queue.fal.run", APIKey: "fal-wrong", Models: []string{"fal-ai/flux/schnell"}},
			{Name: "kie-bad", Type: "kie", BaseURL: "https://api.kie.ai", APIKey: "kie-wrong", Models: []string{"kling-v2"}},
			{Name: "rep-ok", Type: "replicate", BaseURL: "https://api.replicate.com/v1", APIKey: "rep-valid", Models: []string{"black-forest-labs/flux-schnell"}},
			{Name: "rep-proxy", Type: "replicate", BaseURL: "https://proxy.replicate.local/v1", APIKey: "rep-proxy-key", Models: []string{"meta/musicgen"}},
			{
				Name:    "seeapi-full",
				Type:    "seeapi",
				BaseURL: "https://api.seeapi.com",
				APIKey:  "see-chat-key",
				Models:  []string{"gpt-4o", "nano-banana-3"},
				ModelStatus: map[string]config.ModelHealth{
					"gpt-4o": {Available: true, LatencyMs: 50, UpdatedAt: 1700000000},
				},
			},
			{Name: "seeapi-media-bad", Type: "seeapi", BaseURL: "https://api.seeapi.com/v1", APIKey: "see-wrong", Models: []string{"nano-banana-3"}},
		},
	}

	reg := adapter.NewRegistry()
	rt := router.NewRouter(cfg, client, mm, reg)
	s := NewServer(cfg, rt, mm, client, reg, "")

	runTest := func(prov string) map[string]interface{} {
		w := httptest.NewRecorder()
		s.handleAPIProviderTest(w, newLocalReq(http.MethodPost, "/api/providers/test", strings.NewReader(`{"provider":"`+prov+`"}`)))
		if w.Code != http.StatusOK {
			t.Fatalf("provider test %s HTTP=%d body=%s", prov, w.Code, w.Body.String())
		}
		var out map[string]interface{}
		if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
			t.Fatalf("decode %s: %v", prov, err)
		}
		return out
	}

	if res := runTest("fal-ok"); res["status"] != "healthy" {
		t.Fatalf("fal-ok expected healthy, got %+v", res)
	}
	if res := runTest("fal-bad"); res["status"] != "error" || !strings.Contains(res["error"].(string), "401") {
		t.Fatalf("fal-bad expected 401 error, got %+v", res)
	}
	if res := runTest("kie-bad"); res["status"] != "error" || !strings.Contains(res["error"].(string), "401") {
		t.Fatalf("kie-bad expected code 401 error, got %+v", res)
	}
	if res := runTest("rep-ok"); res["status"] != "healthy" {
		t.Fatalf("rep-ok expected healthy, got %+v", res)
	}
	if res := runTest("rep-proxy"); res["status"] != "healthy" {
		t.Fatalf("rep-proxy fallback to /v1/models expected healthy, got %+v", res)
	}
	if res := runTest("seeapi-media-bad"); res["status"] != "error" || !strings.Contains(res["error"].(string), "401") {
		t.Fatalf("seeapi-media-bad expected 401 error, got %+v", res)
	}

	// SeeAPI with a chat model performs a REAL chat probe AND serves /v1/chat/completions!
	if res := runTest("seeapi-full"); res["status"] != "healthy" || res["model"] != "gpt-4o" {
		t.Fatalf("seeapi-full expected healthy chat probe on gpt-4o, got %+v", res)
	}
	wChat := httptest.NewRecorder()
	s.Routes().ServeHTTP(wChat, newLocalReq(http.MethodPost, "/v1/chat/completions", strings.NewReader(`{"model":"gpt-4o","messages":[{"role":"user","content":"hi"}]}`)))
	if wChat.Code != http.StatusOK || !strings.Contains(wChat.Body.String(), "hello from seeapi") {
		t.Fatalf("seeapi-full chat completion failed: %d %s", wChat.Code, wChat.Body.String())
	}
	if seeChatCalls.Load() < 2 {
		t.Fatalf("expected at least 2 SeeAPI chat calls (probe + completion), got %d", seeChatCalls.Load())
	}
}
