package server

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/open-free-llm-api/lapwing/internal/adapter"
	"github.com/open-free-llm-api/lapwing/internal/config"
	"github.com/open-free-llm-api/lapwing/internal/router"
)

type cfRoundTripFunc func(*http.Request) (*http.Response, error)

func (f cfRoundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}

func TestResolveCloudflareWorkersAIModelsURL(t *testing.T) {
	got, isCF, errMsg := resolveCloudflareWorkersAIModelsURL("https://api.cloudflare.com/client/v4/accounts/abc123def456/ai/v1")
	if !isCF || errMsg != "" || got != "https://api.cloudflare.com/client/v4/accounts/abc123def456/ai/models/search" {
		t.Fatalf("unexpected result: got=%q isCF=%v err=%q", got, isCF, errMsg)
	}

	_, isCF, errMsg = resolveCloudflareWorkersAIModelsURL("https://api.cloudflare.com/client/v4/accounts/{account_id}/ai/v1")
	if !isCF || errMsg == "" {
		t.Fatalf("expected validation error for placeholder {account_id}, got isCF=%v err=%q", isCF, errMsg)
	}

	got, isCF, errMsg = resolveCloudflareWorkersAIModelsURL("http://api.cloudflare.com/client/v4/accounts/abc123def456/ai/v1")
	if !isCF || errMsg != "" || got != "https://api.cloudflare.com/client/v4/accounts/abc123def456/ai/models/search" {
		t.Fatalf("expected https upgrade for api.cloudflare.com, got=%q isCF=%v err=%q", got, isCF, errMsg)
	}

	_, isCF, errMsg = resolveCloudflareWorkersAIModelsURL("https://api.openai.com/v1")
	if isCF || errMsg != "" {
		t.Fatalf("non-Cloudflare URL should not match: isCF=%v err=%q", isCF, errMsg)
	}
}

func TestHandleAPIFetchModelsCloudflareWorkersAI(t *testing.T) {
	var seenURLs []string
	var seenAuth string
	mockClient := &http.Client{
		Transport: cfRoundTripFunc(func(req *http.Request) (*http.Response, error) {
			seenURLs = append(seenURLs, req.URL.String())
			seenAuth = req.Header.Get("Authorization")
			body := `{
				"success": true,
				"result": [
					{"id": "uuid-1", "name": "@cf/meta/llama-3.3-70b-instruct-fp8-fast"},
					{"id": "uuid-2", "name": "@cf/openai/gpt-oss-120b"},
					{"id": "uuid-3", "name": "@cf/meta/llama-3.3-70b-instruct-fp8-fast"}
				]
			}`
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     make(http.Header),
				Body:       io.NopCloser(strings.NewReader(body)),
			}, nil
		}),
	}
	cfg := &config.Config{}
	s := NewServer(cfg, router.NewRouter(cfg, mockClient, nil, adapter.NewRegistry()), nil, mockClient, nil, "")

	reqBody := `{"type":"openai_chat","base_url":"https://api.cloudflare.com/client/v4/accounts/acct_998877/ai/v1","api_key":"cf-token-test"}`
	req := httptest.NewRequest(http.MethodPost, "/api/providers/fetch-models", strings.NewReader(reqBody))
	req.RemoteAddr = "127.0.0.1:54321"
	w := httptest.NewRecorder()
	s.Routes().ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", w.Code, w.Body.String())
	}
	if len(seenURLs) != 1 || seenURLs[0] != "https://api.cloudflare.com/client/v4/accounts/acct_998877/ai/models/search?task=Text+Generation&per_page=100" {
		t.Fatalf("unexpected upstream request URLs: %v", seenURLs)
	}
	if seenAuth != "Bearer cf-token-test" {
		t.Fatalf("unexpected Authorization header: %q", seenAuth)
	}

	var resp struct {
		Models []string `json:"models"`
		Count  int      `json:"count"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("invalid JSON response: %v", err)
	}
	if resp.Count != 2 || len(resp.Models) != 2 {
		t.Fatalf("expected 2 deduplicated models, got %+v", resp)
	}

	// Placeholder account_id returns 400 Bad Request without calling upstream.
	badReq := httptest.NewRequest(http.MethodPost, "/api/providers/fetch-models", strings.NewReader(`{"type":"openai_chat","base_url":"https://api.cloudflare.com/client/v4/accounts/{account_id}/ai/v1","api_key":"cf-token-test"}`))
	badReq.RemoteAddr = "127.0.0.1:54321"
	wBad := httptest.NewRecorder()
	s.Routes().ServeHTTP(wBad, badReq)
	if wBad.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for placeholder account_id, got %d: %s", wBad.Code, wBad.Body.String())
	}
}

func TestCloudflareDeepLinkNormalizationAndAccountIDSubstitution(t *testing.T) {
	cfg := &config.Config{Host: "127.0.0.1", Port: "8399"}
	s := NewServer(cfg, router.NewRouter(cfg, http.DefaultClient, nil, adapter.NewRegistry()), nil, http.DefaultClient, nil, t.TempDir()+"/config.toml")

	// Legacy /ai/run with placeholder {account_id} is normalized to /ai/v1 and requires account_id on confirm.
	rawLink := "lapwing://v1/import?name=Cloudflare+Workers+AI&provider_type=openai_chat&base_url=https%3A%2F%2Fapi.cloudflare.com%2Fclient%2Fv4%2Faccounts%2F%7Baccount_id%7D%2Fai%2Frun&models=%40cf%2Fmeta%2Fllama-3.3-70b-instruct-fp8-fast&api_key=cfut_secret123"
	if err := s.EnqueueDeepLink(rawLink); err != nil {
		t.Fatalf("EnqueueDeepLink failed: %v", err)
	}
	if s.pendingDeepLink == nil || !strings.HasSuffix(s.pendingDeepLink.BaseURL, "/ai/v1") {
		t.Fatalf("expected /ai/run normalized to /ai/v1, got %+v", s.pendingDeepLink)
	}
	id := s.pendingDeepLink.ID

	// Missing account_id -> 400 Bad Request.
	wMissing := httptest.NewRecorder()
	reqMissing := httptest.NewRequest(http.MethodPost, "/api/cloud/deeplink/confirm", strings.NewReader(`{"id":"`+id+`"}`))
	reqMissing.RemoteAddr = "127.0.0.1:54321"
	s.Routes().ServeHTTP(wMissing, reqMissing)
	if wMissing.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 without account_id, got %d: %s", wMissing.Code, wMissing.Body.String())
	}

	// Valid account_id -> 200 OK with resolved Cloudflare /ai/v1 URL.
	wOK := httptest.NewRecorder()
	reqOK := httptest.NewRequest(http.MethodPost, "/api/cloud/deeplink/confirm", strings.NewReader(`{"id":"`+id+`","account_id":"0123456789abcdef0123456789abcdef"}`))
	reqOK.RemoteAddr = "127.0.0.1:54321"
	s.Routes().ServeHTTP(wOK, reqOK)
	if wOK.Code != http.StatusOK {
		t.Fatalf("expected 200 with valid account_id, got %d: %s", wOK.Code, wOK.Body.String())
	}
	provs := s.GetConfig().Providers
	if len(provs) != 1 || provs[0].BaseURL != "https://api.cloudflare.com/client/v4/accounts/0123456789abcdef0123456789abcdef/ai/v1" {
		t.Fatalf("unexpected imported provider: %+v", provs)
	}
}
