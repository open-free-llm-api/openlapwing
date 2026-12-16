package router

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/open-free-llm-api/lapwing/internal/adapter"
	"github.com/open-free-llm-api/lapwing/internal/config"
	"github.com/open-free-llm-api/lapwing/internal/model"
)

func TestPoolCooldownSkips429AndSoftFallbackWhenAllCooled(t *testing.T) {
	var p1Calls, p2Calls atomic.Int32
	client := &http.Client{
		Transport: mockRoundTripper(func(req *http.Request) (*http.Response, error) {
			if strings.Contains(req.URL.Host, "p1.example") {
				p1Calls.Add(1)
				return &http.Response{
					StatusCode: http.StatusTooManyRequests,
					Header:     make(http.Header),
					Body:       io.NopCloser(strings.NewReader(`{"error":{"message":"rate limit"}}`)),
				}, nil
			}
			p2Calls.Add(1)
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     make(http.Header),
				Body:       io.NopCloser(strings.NewReader(`{"choices":[{"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}]}`)),
			}, nil
		}),
	}

	cfg := &config.Config{
		ActiveProviders: []string{"p1", "p2"},
		Providers: []config.ProviderConfig{
			{Name: "p1", Type: "openai_compatible", BaseURL: "https://p1.example/v1", APIKey: "k1", Models: []string{"llama-3.3-70b"}},
			{Name: "p2", Type: "openai_compatible", BaseURL: "https://p2.example/v1", APIKey: "k2", Models: []string{"llama-3.3-70b"}},
		},
	}

	r := NewRouter(cfg, client, nil, adapter.NewRegistry())

	// First request hits p1 -> 429 -> falls back to p2 -> succeeds, and p1 enters cooldown
	res1, err := r.ExecuteWithRouting(context.Background(), "llama-3.3-70b", model.CodexRequest{
		Model:    "llama-3.3-70b",
		Messages: []model.ChatMessage{{Role: "user", Content: "first"}},
	})
	if err != nil || res1.ProviderUsed != "p2" {
		t.Fatalf("expected p2 on first request, got res=%+v err=%v", res1, err)
	}
	if p1Calls.Load() != 1 || p2Calls.Load() != 1 {
		t.Fatalf("unexpected call counts after req 1: p1=%d p2=%d", p1Calls.Load(), p2Calls.Load())
	}

	// Second request (even with different affinity key) should skip cooled-down p1 and go directly to p2
	res2, err := r.ExecuteWithRouting(context.Background(), "llama-3.3-70b", model.CodexRequest{
		Model:    "llama-3.3-70b",
		Messages: []model.ChatMessage{{Role: "user", Content: "second"}},
	})
	if err != nil || res2.ProviderUsed != "p2" {
		t.Fatalf("expected p2 on second request, got res=%+v err=%v", res2, err)
	}
	if p1Calls.Load() != 1 || p2Calls.Load() != 2 {
		t.Fatalf("expected p1 to be skipped in cooldown (p1=1, p2=2), got p1=%d p2=%d", p1Calls.Load(), p2Calls.Load())
	}

	// Soft fallback check: even if all candidates are marked cooled down, router must still attempt rather than deadlocking
	r.pool.markFailure("p2", "llama-3.3-70b", errors.New("HTTP 429: too many requests"))
	res3, err := r.ExecuteWithRouting(context.Background(), "llama-3.3-70b", model.CodexRequest{
		Model:    "llama-3.3-70b",
		Messages: []model.ChatMessage{{Role: "user", Content: "third"}},
	})
	if err != nil || res3 == nil {
		t.Fatalf("expected soft fallback to still try candidates instead of deadlocking, got err=%v", err)
	}
}

func TestAutoPoolingRespectsQuotaHeadroomAndInFlightLease(t *testing.T) {
	cfg := &config.Config{
		DefaultModel:    "gpt-4o",
		ActiveProviders: []string{"low-rpm", "high-rpm"},
		Providers: []config.ProviderConfig{
			{
				Name:   "low-rpm",
				Type:   "openai_chat",
				Models: []string{"llama-3.3-70b"},
				ModelStatus: map[string]config.ModelHealth{
					"llama-3.3-70b": {Available: true},
				},
				QuotaSpec: &config.QuotaSpec{
					QuotaType: "recurring",
					RPM:       5,
				},
			},
			{
				Name:   "high-rpm",
				Type:   "openai_chat",
				Models: []string{"llama-3.3-70b"},
				ModelStatus: map[string]config.ModelHealth{
					"llama-3.3-70b": {Available: true},
				},
				QuotaSpec: &config.QuotaSpec{
					QuotaType: "recurring",
					RPM:       60,
				},
			},
		},
	}

	r := NewRouter(cfg, http.DefaultClient, nil, adapter.NewRegistry())

	// Simulate low-rpm having 4/5 requests used (<20% headroom) + 1 in-flight lease
	for i := 0; i < 4; i++ {
		rel := r.pool.acquireLease(cfg.Providers[0], "llama-3.3-70b")
		if i < 3 {
			rel()
		} else {
			defer rel()
		}
	}

	cands, chosenModel, err := r.ResolveRouteWithAffinityKey("auto", false, "session-pool-1")
	if err != nil {
		t.Fatalf("ResolveRouteWithAffinityKey auto failed: %v", err)
	}
	if chosenModel != "llama-3.3-70b" || len(cands) != 2 {
		t.Fatalf("unexpected auto pool result: model=%s len=%d", chosenModel, len(cands))
	}
	if cands[0].Name != "high-rpm" {
		t.Fatalf("expected high-rpm to rank above low-headroom busy low-rpm, got %s", cands[0].Name)
	}

	// Concurrent lease race test
	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			rel := r.pool.acquireLease(cfg.Providers[1], "llama-3.3-70b")
			time.Sleep(2 * time.Millisecond)
			rel()
		}()
	}
	wg.Wait()
}

func TestPoolCooldownDoesNotShortenLongerCooldownAndHandlesTransportFailure(t *testing.T) {
	ps := newPoolState()
	now := time.Now()

	// 1. 410 sets 30m cooldown; subsequent 502 (20s) must NOT shorten it
	ps.markFailure("p1", "m1", errors.New("HTTP 410 Gone"))
	rem1 := ps.cooldownRemaining("p1", "m1", now)
	if rem1 < 25*time.Minute {
		t.Fatalf("expected ~30m cooldown for 410, got %v", rem1)
	}
	ps.markFailure("p1", "m1", errors.New("HTTP 502 Bad Gateway"))
	rem2 := ps.cooldownRemaining("p1", "m1", now)
	if rem2 < 25*time.Minute {
		t.Fatalf("expected 30m cooldown to be preserved, got %v", rem2)
	}

	// 2. Transport failure (connection refused) triggers 30s cooldown
	ps.markFailure("p2", "m1", errors.New("dial tcp 127.0.0.1:9999: connection refused"))
	if rem := ps.cooldownRemaining("p2", "m1", now); rem < 20*time.Second {
		t.Fatalf("expected transport failure cooldown >= 20s, got %v", rem)
	}
}

func TestAutoRoutingWithProviderPrefixedDefaultModel(t *testing.T) {
	cfg := &config.Config{
		DefaultModel:    "p2/gemini-2.5-pro",
		ActiveProviders: []string{"p1", "p2"},
		Providers: []config.ProviderConfig{
			{Name: "p1", Type: "google_ai_studio", Models: []string{"gemini-2.5-pro"}, ModelStatus: map[string]config.ModelHealth{"gemini-2.5-pro": {Available: true}}},
			{Name: "p2", Type: "gcp_vertex", Models: []string{"gemini-2.5-pro"}, ModelStatus: map[string]config.ModelHealth{"gemini-2.5-pro": {Available: true}}},
		},
	}
	r := NewRouter(cfg, http.DefaultClient, nil, adapter.NewRegistry())
	cands, resolvedModel, err := r.ResolveRouteWithAffinityKey("auto", false, "test-prefixed-default")
	if err != nil {
		t.Fatalf("ResolveRouteWithAffinityKey failed: %v", err)
	}
	if resolvedModel != "gemini-2.5-pro" {
		t.Fatalf("expected stripped default model gemini-2.5-pro, got %q", resolvedModel)
	}
	if len(cands) == 0 || cands[0].Name != "p2" {
		t.Fatalf("expected p2 to win +12 default boost for p2/gemini-2.5-pro, got %+v", cands)
	}
	if m, ok := r.getCheapFallbackAvailableModel(cfg, cfg.Providers[1]); !ok || m != "gemini-2.5-pro" {
		t.Fatalf("expected getCheapFallbackAvailableModel to match p2/gemini-2.5-pro on p2, got (%q, %v)", m, ok)
	}
}

func TestProviderWideAuthCooldownAndDecayedReliability(t *testing.T) {
	ps := newPoolState()
	base := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)

	// 401/403/402 must trigger provider-wide cooldown across all models on that provider
	// without poisoning model-level reliability.
	ps.markFailureAt("badkey", "model-a", errors.New("HTTP 401 Unauthorized: invalid_api_key"), base)
	if rem := ps.cooldownRemaining("badkey", "model-b", base.Add(time.Minute)); rem < 8*time.Minute {
		t.Fatalf("expected provider-wide 401 cooldown for sibling model-b, got %v", rem)
	}
	if rel := ps.reliabilityAt("badkey", "model-a", base); rel != 1.0 {
		t.Fatalf("expected key-scoped 401 not to poison model reliability, got %.3f", rel)
	}

	// Clearing provider cooldowns (e.g. after credential edit) immediately unbenches all models.
	ps.clearProviderCooldowns()
	if rem := ps.cooldownRemaining("badkey", "model-b", base.Add(time.Minute)); rem != 0 {
		t.Fatalf("expected cooldown cleared after credential update, got %v", rem)
	}

	// 403 forbidden also triggers provider-wide cooldown.
	ps.markFailureAt("forbidden-prov", "m1", errors.New("HTTP 403 Forbidden: account_suspended"), base)
	if rem := ps.cooldownRemaining("forbidden-prov", "m2", base.Add(time.Minute)); rem < 8*time.Minute {
		t.Fatalf("expected provider-wide 403 cooldown, got %v", rem)
	}

	// Model-scoped failures lower reliability immediately and decay over 48h half-life.
	for i := 0; i < 4; i++ {
		ps.markFailureAt("flaky", "m1", errors.New("HTTP 502 Bad Gateway"), base)
	}
	relNow := ps.reliabilityAt("flaky", "m1", base)
	if relNow >= 0.4 {
		t.Fatalf("expected recent failures to lower reliability below 0.4, got %.3f", relNow)
	}
	relLater := ps.reliabilityAt("flaky", "m1", base.Add(6*24*time.Hour))
	if relLater <= 0.75 {
		t.Fatalf("expected 6-day decayed reliability to rebound above 0.75, got %.3f", relLater)
	}
	// A subsequent success clears cooldown and boosts score.
	ps.markSuccessAt("flaky", "m1", base.Add(6*24*time.Hour))
	if rem := ps.cooldownRemaining("flaky", "m1", base.Add(6*24*time.Hour)); rem != 0 {
		t.Fatalf("expected success to clear cooldown, got %v", rem)
	}
}

func TestAutoPoolCaseAndPrefixNormalizedModelStatus(t *testing.T) {
	cfg := &config.Config{
		DefaultModel:    "gemini-3.8-flash",
		ActiveProviders: []string{"groq", "openrouter"},
		Providers: []config.ProviderConfig{
			{
				Name:   "groq",
				Type:   "openai_chat",
				APIKey: "sk-groq",
				Models: []string{" Llama-3.3-70B "},
				ModelStatus: map[string]config.ModelHealth{
					"llama-3.3-70b": {Available: true, LatencyMs: 90},
				},
			},
			{
				Name:   "openrouter",
				Type:   "openai_chat",
				APIKey: "sk-or",
				Models: []string{"google/gemini-2.5-flash"},
				ModelStatus: map[string]config.ModelHealth{
					"gemini-2.5-flash": {Available: true, LatencyMs: 120},
				},
			},
		},
	}

	if !cfg.MigrateSeedDefaultModel() || cfg.DefaultModel != "auto" {
		t.Fatalf("expected MigrateSeedDefaultModel to migrate to auto, got %q", cfg.DefaultModel)
	}
	provs, models := CountVerifiedAutoPool(cfg)
	if provs != 2 || models != 2 {
		t.Fatalf("CountVerifiedAutoPool = (%d, %d), want (2, 2)", provs, models)
	}

	r := NewRouter(cfg, http.DefaultClient, nil, adapter.NewRegistry())
	cands, resolvedModel, err := r.ResolveRouteWithAffinityKey("auto", false, "case-and-prefix-test")
	if err != nil || len(cands) != 1 || cands[0].Name != "groq" || resolvedModel != "Llama-3.3-70B" {
		t.Fatalf("ResolveRouteWithAffinityKey(auto) primary failed: cands=%+v model=%q err=%v", cands, resolvedModel, err)
	}
	if mapped := r.mapToSupportedModel(cfg, cands[0], resolvedModel); mapped != "Llama-3.3-70B" {
		t.Fatalf("mapToSupportedModel = %q, want trimmed Llama-3.3-70B", mapped)
	}

	// Deactivate groq and verify openrouter's google/-prefixed model with normalized ModelStatus key also routes cleanly.
	cfg.ActiveProviders = []string{"openrouter"}
	r.UpdateConfig(cfg)
	cands2, resolvedModel2, err := r.ResolveRouteWithAffinityKey("auto", false, "prefix-only-test")
	if err != nil || len(cands2) != 1 || cands2[0].Name != "openrouter" || resolvedModel2 != "google/gemini-2.5-flash" {
		t.Fatalf("ResolveRouteWithAffinityKey(auto) openrouter failed: cands=%+v model=%q err=%v", cands2, resolvedModel2, err)
	}
}

func TestRateLimitFreezeAfterThree429s(t *testing.T) {
	ps := newPoolState()
	base := time.Now()
	if ps.noteRateLimit429At("Gemini", base) || ps.noteRateLimit429At("Gemini", base.Add(time.Minute)) {
		t.Fatal("froze before limit")
	}
	if rem := ps.frozenRemaining("Gemini", base.Add(2*time.Minute)); rem != 0 {
		t.Fatalf("frozen early: %v", rem)
	}
	if !ps.noteRateLimit429At("Gemini", base.Add(2*time.Minute)) {
		t.Fatal("third 429 did not freeze")
	}
	if rem := ps.frozenRemaining("gemini", base.Add(3*time.Minute)); rem < 55*time.Minute {
		t.Fatalf("freeze remaining too short: %v", rem)
	}
	// Cooldown view includes the freeze.
	if cd := ps.cooldownRemaining("Gemini", "any-model", base.Add(3*time.Minute)); cd < 55*time.Minute {
		t.Fatalf("cooldown does not reflect freeze: %v", cd)
	}
	// Auto-unfreeze after the freeze duration.
	if rem := ps.frozenRemaining("Gemini", base.Add(2*time.Minute+rateLimitFreezeDuration+time.Second)); rem != 0 {
		t.Fatalf("freeze did not auto-expire: %v", rem)
	}
}

func TestRateLimitFreezeWindowAndSuccessReset(t *testing.T) {
	ps := newPoolState()
	base := time.Now()
	// 429s spread beyond the 1h window never accumulate to the limit.
	ps.noteRateLimit429At("p1", base)
	ps.noteRateLimit429At("p1", base.Add(40*time.Minute))
	ps.noteRateLimit429At("p1", base.Add(80*time.Minute))
	if rem := ps.frozenRemaining("p1", base.Add(80*time.Minute)); rem != 0 {
		t.Fatalf("window spread froze provider: %v", rem)
	}
	// Success clears the counter.
	ps.noteRateLimit429At("p2", base)
	ps.noteRateLimit429At("p2", base.Add(time.Minute))
	ps.markSuccessAt("p2", "m1", base.Add(2*time.Minute))
	ps.noteRateLimit429At("p2", base.Add(3*time.Minute))
	ps.noteRateLimit429At("p2", base.Add(4*time.Minute))
	if rem := ps.frozenRemaining("p2", base.Add(5*time.Minute)); rem != 0 {
		t.Fatalf("success did not reset counter: %v", rem)
	}
	// Manual unfreeze.
	ps.noteRateLimit429At("p2", base.Add(6*time.Minute))
	if rem := ps.frozenRemaining("p2", base.Add(7*time.Minute)); rem == 0 {
		t.Fatal("expected frozen after third post-reset 429")
	}
	if !ps.unfreezeProvider("P2") {
		t.Fatal("unfreeze reported not frozen")
	}
	if rem := ps.frozenRemaining("p2", base.Add(7*time.Minute)); rem != 0 {
		t.Fatalf("manual unfreeze failed: %v", rem)
	}
}

func TestFrozenProviderSkippedAndFastFail(t *testing.T) {
	var p1Calls atomic.Int32
	client := &http.Client{
		Transport: mockRoundTripper(func(req *http.Request) (*http.Response, error) {
			p1Calls.Add(1)
			return &http.Response{
				StatusCode: http.StatusTooManyRequests,
				Header:     make(http.Header),
				Body:       io.NopCloser(strings.NewReader(`{"error":{"message":"RESOURCE_EXHAUSTED quota"}}`)),
			}, nil
		}),
	}
	cfg := &config.Config{
		ActiveProviders: []string{"p1"},
		Providers: []config.ProviderConfig{
			{Name: "p1", Type: "openai_compatible", BaseURL: "https://p1.example/v1", APIKey: "k1", Models: []string{"gemini-3-flash", "gemini-3-flash-lite"}},
		},
	}
	r := NewRouter(cfg, client, nil, adapter.NewRegistry())
	req := model.CodexRequest{Model: "gemini-3-flash", Messages: []model.ChatMessage{{Role: "user", Content: "hi"}}}

	// Three client requests 429 -> provider freezes. Each request fans out to
	// the in-provider alt model but must count only once.
	for i := 0; i < 3; i++ {
		if _, err := r.ExecuteWithRouting(context.Background(), "gemini-3-flash", req); err == nil {
			t.Fatalf("request %d unexpectedly succeeded", i)
		}
	}
	if rem := r.pool.frozenRemaining("p1", time.Now()); rem == 0 {
		t.Fatal("provider not frozen after 3 requests")
	}
	callsAfterFreeze := p1Calls.Load()

	// Next request fast-fails locally with Retry-After, no upstream call.
	_, err := r.ExecuteWithRouting(context.Background(), "gemini-3-flash", req)
	var ferr *RateLimitFrozenError
	if !errors.As(err, &ferr) {
		t.Fatalf("expected RateLimitFrozenError, got %v", err)
	}
	if ferr.RetryAfterDuration() <= 0 {
		t.Fatalf("missing Retry-After: %v", ferr.RetryAfterDuration())
	}
	if p1Calls.Load() != callsAfterFreeze {
		t.Fatalf("frozen provider still hit upstream: %d -> %d", callsAfterFreeze, p1Calls.Load())
	}

	// Manual unfreeze lets traffic through again.
	if !r.UnfreezeProvider("p1") {
		t.Fatal("unfreeze failed")
	}
	if _, err := r.ExecuteWithRouting(context.Background(), "gemini-3-flash", req); err == nil {
		t.Fatal("expected upstream 429 after unfreeze")
	}
	if p1Calls.Load() == callsAfterFreeze {
		t.Fatal("unfrozen provider received no traffic")
	}
}
