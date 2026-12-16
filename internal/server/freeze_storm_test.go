package server

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/open-free-llm-api/lapwing/internal/adapter"
	"github.com/open-free-llm-api/lapwing/internal/config"
	"github.com/open-free-llm-api/lapwing/internal/metrics"
	"github.com/open-free-llm-api/lapwing/internal/router"
	"github.com/open-free-llm-api/lapwing/internal/telemetry"
)

type freezeMockRoundTripper func(*http.Request) (*http.Response, error)

func (f freezeMockRoundTripper) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func newFreezeTestServer(t *testing.T, cfg *config.Config, rt http.RoundTripper) (*Server, *metrics.Manager) {
	t.Helper()
	dbPath := filepath.Join(t.TempDir(), "gateway.db")
	m, err := metrics.InitMetrics(dbPath)
	if err != nil {
		t.Fatalf("InitMetrics: %v", err)
	}
	t.Cleanup(func() { m.Close() })
	client := &http.Client{Transport: rt}
	adps := adapter.NewRegistry()
	rtr := router.NewRouter(cfg, client, m, adps)
	srv := NewServer(cfg, rtr, m, client, adps, filepath.Join(t.TempDir(), "config.toml"))
	srv.SetFrozenBackoffDelay(0) // fast by default unless explicitly tested
	return srv, m
}

func TestAutoAllFrozenReturns429RetryAfterAndCleanTelemetry(t *testing.T) {
	var upstreamCalls atomic.Int32
	var posthogMu sync.Mutex
	var posthogEvents []map[string]interface{}

	phSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		var batch struct {
			Batch []map[string]interface{} `json:"batch"`
		}
		if json.Unmarshal(body, &batch) == nil && len(batch.Batch) > 0 {
			posthogMu.Lock()
			posthogEvents = append(posthogEvents, batch.Batch...)
			posthogMu.Unlock()
		} else {
			var single map[string]interface{}
			if json.Unmarshal(body, &single) == nil && len(single) > 0 {
				posthogMu.Lock()
				posthogEvents = append(posthogEvents, single)
				posthogMu.Unlock()
			}
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"status":1}`))
	}))
	defer phSrv.Close()

	enabled := true
	cfg := &config.Config{
		DefaultModel:     "auto",
		TelemetryEnabled: &enabled,
		ActiveProviders:  []string{"p1"},
		Providers: []config.ProviderConfig{
			{
				Name:    "p1",
				Label:   "Primary Free",
				Type:    "openai_compatible",
				BaseURL: "https://p1.example/v1",
				APIKey:  "k1",
				Models:  []string{"m1"},
				ModelStatus: map[string]config.ModelHealth{
					"m1": {Available: true, LatencyMs: 40},
				},
			},
		},
	}

	srv, m := newFreezeTestServer(t, cfg, freezeMockRoundTripper(func(req *http.Request) (*http.Response, error) {
		upstreamCalls.Add(1)
		return &http.Response{
			StatusCode: http.StatusTooManyRequests,
			Header:     make(http.Header),
			Body:       io.NopCloser(strings.NewReader(`{"error":{"message":"too many requests"}}`)),
		}, nil
	}))
	// Wire a real telemetry client pointing at our mock PostHog server.
	tc := telemetry.New(telemetry.Options{
		DB:             m.DB(),
		Endpoint:       phSrv.URL,
		AppMode:        "desktop",
		Version:        "0.1.16",
		HTTPClient:     phSrv.Client(),
		StartupDelay:   time.Hour,
		LLMFlushPeriod: time.Hour,
		SnapshotFn:     srv.telemetrySnapshot,
		LiteSnapshotFn: srv.telemetryLiteSnapshot,
	})
	srv.AttachTelemetry(tc)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	srv.StartTelemetry(ctx)
	t.Cleanup(srv.CloseTelemetry)
	srv.SetProxyRateLimitRPM(0) // isolate freeze + telemetry behavior
	h := srv.Routes()

	sendChat := func() *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(`{"model":"auto","messages":[{"role":"user","content":"hi"}]}`))
		req.Header.Set("Content-Type", "application/json")
		req.RemoteAddr = "127.0.0.1:12345"
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		return w
	}

	// Request 1: upstream 429 (model cooldown 60s).
	w1 := sendChat()
	if w1.Code != http.StatusTooManyRequests {
		t.Fatalf("req 1 status = %d, want 429; body=%s", w1.Code, w1.Body.String())
	}
	// Request 2: upstream 429 -> freezes p1 for 5m and returns 429 + Retry-After.
	w2 := sendChat()
	if w2.Code != http.StatusTooManyRequests {
		t.Fatalf("req 2 status = %d, want 429; body=%s", w2.Code, w2.Body.String())
	}
	if ra, _ := strconv.Atoi(w2.Header().Get("Retry-After")); ra < 250 {
		t.Fatalf("req 2 Retry-After = %q, want >= 250s", w2.Header().Get("Retry-After"))
	}

	// Simulate a 30-request client retry storm while frozen!
	for i := 0; i < 30; i++ {
		w := sendChat()
		if w.Code != http.StatusTooManyRequests {
			t.Fatalf("frozen storm req %d status = %d, want 429 (NOT 502!); body=%s", i, w.Code, w.Body.String())
		}
		if ra, _ := strconv.Atoi(w.Header().Get("Retry-After")); ra < 250 {
			t.Fatalf("frozen storm req %d Retry-After = %q, want >= 250s", i, w.Header().Get("Retry-After"))
		}
	}

	// Upstream must have been hit ONLY twice (zero calls during the 30-request storm).
	if got := upstreamCalls.Load(); got != 2 {
		t.Fatalf("upstream calls = %d, want 2", got)
	}

	// Verify /api/stats and /api/routes both expose frozen provider metadata cleanly.
	statsReq := httptest.NewRequest(http.MethodGet, "/api/stats", nil)
	statsReq.RemoteAddr = "127.0.0.1:12345"
	statsW := httptest.NewRecorder()
	h.ServeHTTP(statsW, statsReq)
	var statsBody struct {
		FrozenProviders []router.FrozenProviderStatus `json:"frozen_providers"`
		Providers       []struct {
			Name   string `json:"name"`
			Frozen bool   `json:"frozen"`
		} `json:"providers"`
	}
	if err := json.Unmarshal(statsW.Body.Bytes(), &statsBody); err != nil {
		t.Fatalf("decode /api/stats: %v", err)
	}
	if len(statsBody.FrozenProviders) != 1 || statsBody.FrozenProviders[0].Provider != "p1" || statsBody.FrozenProviders[0].UntilUnixMs == 0 {
		t.Fatalf("/api/stats frozen_providers = %+v", statsBody.FrozenProviders)
	}
	foundFrozenProv := false
	for _, p := range statsBody.Providers {
		if p.Name == "p1" && p.Frozen {
			foundFrozenProv = true
		}
	}
	if !foundFrozenProv {
		t.Fatalf("/api/stats providers did not mark p1 frozen: %+v", statsBody.Providers)
	}

	routesReq := httptest.NewRequest(http.MethodGet, "/api/routes", nil)
	routesReq.RemoteAddr = "127.0.0.1:12345"
	routesW := httptest.NewRecorder()
	h.ServeHTTP(routesW, routesReq)
	var routesBody struct {
		Routes []RouteStatusItem `json:"routes"`
	}
	if err := json.Unmarshal(routesW.Body.Bytes(), &routesBody); err != nil {
		t.Fatalf("decode /api/routes: %v", err)
	}
	if len(routesBody.Routes) == 0 || !routesBody.Routes[0].AllFrozen || routesBody.Routes[0].Available {
		t.Fatalf("expected built-in auto route marked all_frozen=true available=false, got %+v", routesBody.Routes)
	}

	// Flush telemetry and verify PostHog did NOT record the 30 local fast-fails!
	srv.CloseTelemetry()
	posthogMu.Lock()
	defer posthogMu.Unlock()
	totalReportedReqs := 0
	sawFrozenCode := false
	for _, ev := range posthogEvents {
		name, _ := ev["event"].(string)
		props, _ := ev["properties"].(map[string]interface{})
		if name == "lapwing_llm_request" {
			if rc, ok := props["request_count"].(float64); ok {
				totalReportedReqs += int(rc)
			}
		}
		if name == "lapwing_llm_error" && props["error_code"] == "rate_limit_frozen" {
			sawFrozenCode = true
		}
	}
	if totalReportedReqs != 2 {
		t.Fatalf("PostHog reported request_count = %d (expected 2 real upstream calls, NOT 32); events=%+v", totalReportedReqs, posthogEvents)
	}
	if !sawFrozenCode {
		t.Fatalf("expected PostHog lapwing_llm_error with error_code=rate_limit_frozen; events=%+v", posthogEvents)
	}
}

func TestInboundProxyRateLimiterAndFrozenWallBackoff(t *testing.T) {
	var upstreamCalls atomic.Int32
	cfg := &config.Config{
		ActiveProviders: []string{"p1"},
		Providers: []config.ProviderConfig{
			{Name: "p1", Type: "openai_compatible", BaseURL: "https://p1.example/v1", APIKey: "k1", Models: []string{"m1"}},
		},
	}
	srv, _ := newFreezeTestServer(t, cfg, freezeMockRoundTripper(func(req *http.Request) (*http.Response, error) {
		upstreamCalls.Add(1)
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     make(http.Header),
			Body:       io.NopCloser(strings.NewReader(`{"choices":[{"message":{"role":"assistant","content":"ok"}}]}`)),
		}, nil
	}))
	srv.SetProxyRateLimitRPM(3)
	h := srv.Routes()

	for i := 0; i < 3; i++ {
		req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(`{"model":"m1","messages":[{"role":"user","content":"hi"}]}`))
		req.RemoteAddr = "127.0.0.1:22222"
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		if w.Code != http.StatusOK {
			t.Fatalf("req %d status = %d, want 200", i+1, w.Code)
		}
	}
	// 4th request exceeds 3 RPM -> blocked at gateway edge with 429 + Retry-After, 0 extra upstream calls.
	req4 := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(`{"model":"m1","messages":[{"role":"user","content":"hi"}]}`))
	req4.RemoteAddr = "127.0.0.1:22222"
	w4 := httptest.NewRecorder()
	h.ServeHTTP(w4, req4)
	if w4.Code != http.StatusTooManyRequests {
		t.Fatalf("req 4 status = %d, want 429", w4.Code)
	}
	if w4.Header().Get("Retry-After") == "" || w4.Header().Get("X-RateLimit-Limit") != "3" {
		t.Fatalf("missing rate-limit headers: %+v", w4.Header())
	}
	if upstreamCalls.Load() != 3 {
		t.Fatalf("inbound rate-limited request reached upstream: %d", upstreamCalls.Load())
	}

	// /v1/models GET must NOT be affected by the inference POST rate limiter.
	mReq := httptest.NewRequest(http.MethodGet, "/v1/models", nil)
	mReq.RemoteAddr = "127.0.0.1:22222"
	mW := httptest.NewRecorder()
	h.ServeHTTP(mW, mReq)
	if mW.Code != http.StatusOK {
		t.Fatalf("/v1/models should not be rate limited, got %d", mW.Code)
	}

	// Verify frozen-wall short backoff kicks in after the 3 free burst hits.
	b := newFrozenWallBackoff(35 * time.Millisecond)
	startBurst := time.Now()
	for i := 0; i < 3; i++ {
		b.maybeDelay(context.Background(), "127.0.0.1", 5*time.Minute)
	}
	if time.Since(startBurst) >= 30*time.Millisecond {
		t.Fatalf("first 3 frozen hits should return without delay, took %v", time.Since(startBurst))
	}
	start4 := time.Now()
	b.maybeDelay(context.Background(), "127.0.0.1", 5*time.Minute)
	if elapsed := time.Since(start4); elapsed < 25*time.Millisecond {
		t.Fatalf("4th frozen hit should apply backoff delay, took only %v", elapsed)
	}
}

func TestProviderTestAndUnfreezeAllLiftFreeze(t *testing.T) {
	shouldSucceed := atomic.Bool{}
	cfg := &config.Config{
		ActiveProviders: []string{"p1", "p2"},
		Providers: []config.ProviderConfig{
			{Name: "p1", Type: "openai_compatible", BaseURL: "https://p1.example/v1", APIKey: "k1", Models: []string{"m1"}},
			{Name: "p2", Type: "openai_compatible", BaseURL: "https://p2.example/v1", APIKey: "k2", Models: []string{"m2"}},
		},
	}
	srv, _ := newFreezeTestServer(t, cfg, freezeMockRoundTripper(func(req *http.Request) (*http.Response, error) {
		if shouldSucceed.Load() {
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     make(http.Header),
				Body:       io.NopCloser(strings.NewReader(`{"choices":[{"message":{"role":"assistant","content":"pong"}}]}`)),
			}, nil
		}
		return &http.Response{
			StatusCode: http.StatusTooManyRequests,
			Header:     make(http.Header),
			Body:       io.NopCloser(strings.NewReader(`{"error":{"message":"rate limit"}}`)),
		}, nil
	}))
	h := srv.Routes()

	// Freeze both p1 and p2 via direct router hits.
	for _, mName := range []string{"m1", "m2"} {
		for i := 0; i < 2; i++ {
			req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", bytes.NewBufferString(`{"model":"`+mName+`","messages":[{"role":"user","content":"hi"}]}`))
			req.Header.Set("X-No-Fallback", "true")
			req.RemoteAddr = "127.0.0.1:33333"
			h.ServeHTTP(httptest.NewRecorder(), req)
		}
	}
	if len(srv.frozenProviders()) != 2 {
		t.Fatalf("expected 2 frozen providers, got %+v", srv.frozenProviders())
	}

	// Passing /api/providers/test on p1 auto-unfreezes p1!
	shouldSucceed.Store(true)
	testReq := httptest.NewRequest(http.MethodPost, "/api/providers/test", strings.NewReader(`{"provider":"p1"}`))
	testReq.RemoteAddr = "127.0.0.1:33333"
	testW := httptest.NewRecorder()
	h.ServeHTTP(testW, testReq)
	if testW.Code != http.StatusOK {
		t.Fatalf("/api/providers/test status=%d body=%s", testW.Code, testW.Body.String())
	}
	if rem := srv.router.FrozenRemainingMs("p1"); rem != 0 {
		t.Fatalf("expected p1 auto-unfrozen after passing provider test, rem=%dms", rem)
	}
	if rem := srv.router.FrozenRemainingMs("p2"); rem == 0 {
		t.Fatal("expected p2 to remain frozen")
	}

	// POST /api/providers/unfreeze with {"all": true} unfreezes all remaining.
	ufReq := httptest.NewRequest(http.MethodPost, "/api/providers/unfreeze", strings.NewReader(`{"all":true}`))
	ufReq.RemoteAddr = "127.0.0.1:33333"
	ufW := httptest.NewRecorder()
	h.ServeHTTP(ufW, ufReq)
	if ufW.Code != http.StatusOK {
		t.Fatalf("/api/providers/unfreeze all status=%d body=%s", ufW.Code, ufW.Body.String())
	}
	if len(srv.frozenProviders()) != 0 {
		t.Fatalf("expected 0 frozen providers after unfreeze-all, got %+v", srv.frozenProviders())
	}
}
