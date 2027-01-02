package router

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/open-free-llm-api/lapwing/internal/adapter"
	"github.com/open-free-llm-api/lapwing/internal/config"
	"github.com/open-free-llm-api/lapwing/internal/metrics"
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

func TestRateLimitFreezeEscalationLadder24h(t *testing.T) {
	ps := newPoolState()
	base := time.Now()
	prov := config.ProviderConfig{Name: "Gemini", Type: "google_ai_studio", BaseURL: "https://generativelanguage.googleapis.com"}

	// Hit 1: model cooldown only, not provider-frozen yet.
	if out := ps.noteProviderRateLimitAt(prov, errors.New("HTTP 429: too many requests"), false, base); out.Froze {
		t.Fatalf("froze on first 429: %+v", out)
	}
	if rem := ps.frozenRemaining("Gemini", base.Add(30*time.Second)); rem != 0 {
		t.Fatalf("expected not frozen after hit 1, got %v", rem)
	}

	// Hit 2 -> Level 1 (5m).
	t2 := base.Add(time.Minute)
	out2 := ps.noteProviderRateLimitAt(prov, errors.New("HTTP 429: too many requests"), false, t2)
	if !out2.Froze || out2.Duration != 5*time.Minute || out2.Level != 1 {
		t.Fatalf("hit 2 = %+v, want Froze=true 5m level 1", out2)
	}
	// Concurrent 429s arriving while already frozen must NOT climb the ladder.
	if outConc := ps.noteProviderRateLimitAt(prov, errors.New("HTTP 429: too many requests"), false, t2.Add(time.Second)); outConc.Froze {
		t.Fatalf("concurrent 429 climbed ladder while frozen: %+v", outConc)
	}
	// Cooldown view reflects the freeze.
	if cd := ps.cooldownRemaining("Gemini", "any-model", t2.Add(time.Minute)); cd < 3*time.Minute {
		t.Fatalf("cooldown does not reflect freeze: %v", cd)
	}

	// Hit 3 (after 5m expires) -> Level 2 (30m).
	t3 := t2.Add(5*time.Minute + time.Second)
	out3 := ps.noteProviderRateLimitAt(prov, errors.New("HTTP 429"), false, t3)
	if !out3.Froze || out3.Duration != 30*time.Minute || out3.Level != 2 {
		t.Fatalf("hit 3 = %+v, want 30m level 2", out3)
	}

	// Hit 4 (after 30m expires) -> Level 3 (2h).
	t4 := t3.Add(30*time.Minute + time.Second)
	out4 := ps.noteProviderRateLimitAt(prov, errors.New("HTTP 429"), false, t4)
	if !out4.Froze || out4.Duration != 2*time.Hour || out4.Level != 3 {
		t.Fatalf("hit 4 = %+v, want 2h level 3", out4)
	}

	// Hit 5 (after 2h expires) -> Level 4 (24h).
	t5 := t4.Add(2*time.Hour + time.Second)
	out5 := ps.noteProviderRateLimitAt(prov, errors.New("HTTP 429"), false, t5)
	if !out5.Froze || out5.Duration != 24*time.Hour || out5.Level != 4 {
		t.Fatalf("hit 5 = %+v, want 24h level 4", out5)
	}

	// Auto-unfreeze after 24h.
	if rem := ps.frozenRemaining("Gemini", t5.Add(24*time.Hour+time.Second)); rem != 0 {
		t.Fatalf("freeze did not auto-expire after 24h: %v", rem)
	}
}

func TestRateLimitFreezeSuccessAndManualUnfreezeClearCooldowns(t *testing.T) {
	ps := newPoolState()
	base := time.Now()
	prov := config.ProviderConfig{Name: "p2", Type: "openai_compatible", BaseURL: "https://api.example.com/v1"}

	// Success resets the 24h escalation ladder.
	ps.noteProviderRateLimitAt(prov, errors.New("HTTP 429"), false, base)
	ps.markSuccessAt("p2", "m1", base.Add(time.Minute))
	if out := ps.noteProviderRateLimitAt(prov, errors.New("HTTP 429"), false, base.Add(2*time.Minute)); out.Froze {
		t.Fatalf("success did not reset ladder: %+v", out)
	}

	// Record model cooldown + 2nd hit -> freezes 5m.
	ps.markProviderFailureAt(prov, "m1", errors.New("HTTP 429: too many requests"), base.Add(3*time.Minute))
	out := ps.noteProviderRateLimitAt(prov, errors.New("HTTP 429"), false, base.Add(3*time.Minute))
	if !out.Froze {
		t.Fatal("expected freeze on 2nd hit")
	}

	// Manual unfreeze clears BOTH the freeze AND lingering 60s model cooldowns.
	if !ps.unfreezeProviderAt("P2", base.Add(3*time.Minute+5*time.Second)) {
		t.Fatal("unfreeze reported not frozen")
	}
	if rem := ps.frozenRemaining("p2", base.Add(3*time.Minute+5*time.Second)); rem != 0 {
		t.Fatalf("manual unfreeze left freeze active: %v", rem)
	}
	if cd := ps.cooldownRemaining("p2", "m1", base.Add(3*time.Minute+5*time.Second)); cd != 0 {
		t.Fatalf("manual unfreeze left model cooldown active: %v", cd)
	}
	// Already-expired freeze returns wasFrozen=false.
	if ps.unfreezeProviderAt("p2", base.Add(10*time.Minute)) {
		t.Fatal("expected wasFrozen=false when already unfrozen")
	}
}

func TestRateLimitFreezeDirectDailyQuotaPaymentRetryAfterAndLocalExempt(t *testing.T) {
	ps := newPoolState()
	base := time.Date(2026, 12, 16, 18, 0, 0, 0, time.UTC)

	// 1. Explicit daily quota on Google AI Studio -> freezes directly until Pacific midnight.
	aistudio := config.ProviderConfig{Name: "aistudio", Type: "google_ai_studio"}
	outDaily := ps.noteProviderRateLimitAt(aistudio, errors.New("HTTP 429: exceeded your daily quota limit"), false, base)
	if !outDaily.Froze || outDaily.Reason != FreezeReasonDailyQuota || outDaily.Duration < time.Hour {
		t.Fatalf("daily quota outcome = %+v, want immediate daily_quota freeze", outDaily)
	}

	// 2. HTTP 402 payment required -> freezes directly for 24h.
	paid := config.ProviderConfig{Name: "openrouter", Type: "openai_compatible", BaseURL: "https://openrouter.ai/api/v1"}
	out402 := ps.noteProviderRateLimitAt(paid, errors.New("HTTP 402: Payment Required insufficient_quota"), false, base)
	if !out402.Froze || out402.Reason != FreezeReasonPaymentRequired || out402.Duration != 24*time.Hour {
		t.Fatalf("402 outcome = %+v, want 24h payment_required freeze", out402)
	}

	// 3. Upstream Retry-After >= 2m honored immediately on Hit 1, and never shortens higher ladder steps.
	groq := config.ProviderConfig{Name: "groq", Type: "openai_compatible", BaseURL: "https://api.groq.com/openai/v1"}
	raErr := &adapter.UpstreamHTTPError{StatusCode: 429, Message: "HTTP 429", RetryAfter: 15 * time.Minute}
	outRA := ps.noteProviderRateLimitAt(groq, raErr, false, base)
	if !outRA.Froze || outRA.Duration != 15*time.Minute {
		t.Fatalf("Retry-After outcome = %+v, want immediate 15m freeze", outRA)
	}
	// Hit 2 after 15m (5m step) -> Hit 3 after 20m with shorter Retry-After=3m must still escalate to 30m (not shorten to 3m).
	ps.noteProviderRateLimitAt(groq, errors.New("HTTP 429"), false, base.Add(16*time.Minute))
	shortRA := &adapter.UpstreamHTTPError{StatusCode: 429, Message: "HTTP 429", RetryAfter: 3 * time.Minute}
	outStep3 := ps.noteProviderRateLimitAt(groq, shortRA, false, base.Add(22*time.Minute))
	if !outStep3.Froze || outStep3.Duration != 30*time.Minute || outStep3.Level != 2 {
		t.Fatalf("shorter Retry-After shortened ladder step: got %+v, want 30m level 2", outStep3)
	}

	// 4. Local inference endpoint (Ollama on 127.0.0.1) is exempt from freeze and capped at 5s cooldown.
	ollama := config.ProviderConfig{Name: "ollama", Type: "openai_compatible", BaseURL: "http://127.0.0.1:11434/v1"}
	for i := 0; i < 6; i++ {
		ts := base.Add(time.Duration(i) * time.Minute)
		ps.markProviderFailureAt(ollama, "llama3", errors.New("HTTP 429: busy"), ts)
		if out := ps.noteProviderRateLimitAt(ollama, errors.New("HTTP 429: busy"), true, ts); out.Froze {
			t.Fatalf("local ollama endpoint unexpectedly froze: %+v", out)
		}
	}
	if cd := ps.cooldownRemaining("ollama", "llama3", base.Add(5*time.Minute+time.Second)); cd > localEndpointCooldown {
		t.Fatalf("local endpoint cooldown = %v, want <= %v", cd, localEndpointCooldown)
	}
}

func TestDualModel429ProvesProviderExhaustionVsSingleModelOk(t *testing.T) {
	// Case A: pro returns 429, flash succeeds -> provider stays unfrozen.
	clientA := &http.Client{
		Transport: mockRoundTripper(func(req *http.Request) (*http.Response, error) {
			bodyBytes, _ := io.ReadAll(req.Body)
			if strings.Contains(string(bodyBytes), "gemini-3-pro") {
				return &http.Response{
					StatusCode: http.StatusTooManyRequests,
					Header:     make(http.Header),
					Body:       io.NopCloser(strings.NewReader(`{"error":{"message":"rate limit"}}`)),
				}, nil
			}
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     make(http.Header),
				Body:       io.NopCloser(strings.NewReader(`{"choices":[{"message":{"role":"assistant","content":"ok from flash"}}]}`)),
			}, nil
		}),
	}
	cfgA := &config.Config{
		ActiveProviders: []string{"p1"},
		Providers: []config.ProviderConfig{
			{Name: "p1", Type: "openai_compatible", BaseURL: "https://p1.example/v1", APIKey: "k1", Models: []string{"gemini-3-pro", "gemini-3-flash"}},
		},
	}
	rA := NewRouter(cfgA, clientA, nil, adapter.NewRegistry())
	reqA := model.CodexRequest{Model: "gemini-3-pro", Messages: []model.ChatMessage{{Role: "user", Content: "hi"}}}
	resA, err := rA.ExecuteWithRouting(context.Background(), "gemini-3-pro", reqA)
	if err != nil || resA == nil || resA.ExecutedModel != "gemini-3-flash" {
		t.Fatalf("expected flash fallback success, got res=%+v err=%v", resA, err)
	}
	if rem := rA.pool.frozenRemaining("p1", time.Now()); rem != 0 {
		t.Fatalf("provider should NOT freeze when flash succeeded, rem=%v", rem)
	}

	// Case B: BOTH pro and flash return 429 -> dual-model confirmation immediately freezes p1 on Request 1!
	var p1Calls atomic.Int32
	clientB := &http.Client{
		Transport: mockRoundTripper(func(req *http.Request) (*http.Response, error) {
			p1Calls.Add(1)
			return &http.Response{
				StatusCode: http.StatusTooManyRequests,
				Header:     make(http.Header),
				Body:       io.NopCloser(strings.NewReader(`{"error":{"message":"RESOURCE_EXHAUSTED quota"}}`)),
			}, nil
		}),
	}
	rB := NewRouter(cfgA, clientB, nil, adapter.NewRegistry())
	_, err = rB.ExecuteWithRouting(context.Background(), "gemini-3-pro", reqA)
	var ferr1 *RateLimitFrozenError
	if !errors.As(err, &ferr1) || ferr1.LocalFastFail {
		t.Fatalf("request 1 should return upstream-triggered RateLimitFrozenError (LocalFastFail=false), got %v", err)
	}
	callsAfterFreeze := p1Calls.Load()

	// Request 2 fast-fails locally with 0 upstream calls.
	_, err = rB.ExecuteWithRouting(context.Background(), "gemini-3-pro", reqA)
	var ferr2 *RateLimitFrozenError
	if !errors.As(err, &ferr2) || !ferr2.LocalFastFail || ferr2.RetryAfterDuration() <= 0 {
		t.Fatalf("request 2 should local fast-fail with Retry-After, got %v", err)
	}
	if p1Calls.Load() != callsAfterFreeze {
		t.Fatalf("frozen provider hit upstream: %d -> %d", callsAfterFreeze, p1Calls.Load())
	}

	// Manual unfreeze lets traffic through again.
	if !rB.UnfreezeProvider("p1") {
		t.Fatal("unfreeze failed")
	}
	_, _ = rB.ExecuteWithRouting(context.Background(), "gemini-3-pro", reqA)
	if p1Calls.Load() == callsAfterFreeze {
		t.Fatal("unfrozen provider received no traffic")
	}
}

func TestAutoRouteAllFrozenReturns429WithRetryAfter(t *testing.T) {
	var calls atomic.Int32
	client := &http.Client{
		Transport: mockRoundTripper(func(req *http.Request) (*http.Response, error) {
			calls.Add(1)
			return &http.Response{
				StatusCode: http.StatusTooManyRequests,
				Header:     make(http.Header),
				Body:       io.NopCloser(strings.NewReader(`{"error":{"message":"too many requests"}}`)),
			}, nil
		}),
	}
	cfg := &config.Config{
		DefaultModel:    "auto",
		ActiveProviders: []string{"p1"},
		Providers: []config.ProviderConfig{
			{
				Name:    "p1",
				Type:    "openai_compatible",
				BaseURL: "https://p1.example/v1",
				APIKey:  "k1",
				Models:  []string{"m1"},
				ModelStatus: map[string]config.ModelHealth{
					"m1": {Available: true, LatencyMs: 50},
				},
			},
		},
	}
	r := NewRouter(cfg, client, nil, adapter.NewRegistry())
	req := model.CodexRequest{Model: "auto", Messages: []model.ChatMessage{{Role: "user", Content: "hi"}}}

	// 2 single-model 429s freeze p1 (5m).
	_, _ = r.ExecuteWithRouting(context.Background(), "auto", req)
	_, err2 := r.ExecuteWithRouting(context.Background(), "auto", req)
	var ferr2 *RateLimitFrozenError
	if !errors.As(err2, &ferr2) {
		t.Fatalf("expected 2nd auto request to trigger freeze error, got %v", err2)
	}
	before := calls.Load()

	// 3rd auto request MUST return local RateLimitFrozenError (429 + Retry-After), NOT "no verified available model"!
	_, err3 := r.ExecuteWithRouting(context.Background(), "auto", req)
	var ferr3 *RateLimitFrozenError
	if !errors.As(err3, &ferr3) || !ferr3.LocalFastFail || ferr3.RetryAfterDuration() <= 0 {
		t.Fatalf("auto all-frozen returned %v, want local RateLimitFrozenError with Retry-After", err3)
	}
	if calls.Load() != before {
		t.Fatalf("auto all-frozen still called upstream: %d -> %d", before, calls.Load())
	}
}

func TestCrossProviderAutoFallbackWhenPrimaryFrozen(t *testing.T) {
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
				Body:       io.NopCloser(strings.NewReader(`{"choices":[{"message":{"role":"assistant","content":"saved by p2"}}]}`)),
			}, nil
		}),
	}
	autoFB := true
	cfg := &config.Config{
		ActiveProviders: []string{"p1", "p2"},
		AutoFallback:    &autoFB,
		Providers: []config.ProviderConfig{
			{Name: "p1", Type: "openai_compatible", BaseURL: "https://p1.example/v1", APIKey: "k1", Models: []string{"only-on-p1"}},
			{Name: "p2", Type: "openai_compatible", BaseURL: "https://p2.example/v1", APIKey: "k2", Models: []string{"only-on-p2"}},
		},
	}
	r := NewRouter(cfg, client, nil, adapter.NewRegistry())
	req := model.CodexRequest{Model: "only-on-p1", Messages: []model.ChatMessage{{Role: "user", Content: "hi"}}}

	// Requests 1 & 2 hit p1 (429), freeze p1 on Request 2, and succeed via p2.
	for i := 0; i < 2; i++ {
		res, err := r.ExecuteWithRouting(context.Background(), "only-on-p1", req)
		if err != nil || res == nil || res.ProviderUsed != "p2" {
			t.Fatalf("request %d failed failover to p2: res=%+v err=%v", i+1, res, err)
		}
	}
	if r.pool.frozenRemaining("p1", time.Now()) == 0 {
		t.Fatal("expected p1 frozen after 2nd 429")
	}
	p1FrozenCalls := p1Calls.Load()

	// Request 3: p1 is frozen -> must skip p1 (0 upstream calls to p1) and STILL succeed via p2!
	res3, err3 := r.ExecuteWithRouting(context.Background(), "only-on-p1", req)
	if err3 != nil || res3 == nil || res3.ProviderUsed != "p2" {
		t.Fatalf("request 3 with frozen p1 should failover to p2, got res=%+v err=%v", res3, err3)
	}
	if p1Calls.Load() != p1FrozenCalls {
		t.Fatalf("frozen p1 was called again: %d -> %d", p1FrozenCalls, p1Calls.Load())
	}
	if p2Calls.Load() != 3 {
		t.Fatalf("expected p2 called 3 times, got %d", p2Calls.Load())
	}
}

func TestPartialFreezeDoesNotEmitFalseLongRetryAfter(t *testing.T) {
	ps := newPoolState()
	base := time.Now()
	p1 := config.ProviderConfig{Name: "p1", Type: "openai_compatible", BaseURL: "https://p1.example/v1"}
	ps.noteProviderRateLimitAt(p1, errors.New("HTTP 429"), false, base)
	ps.noteProviderRateLimitAt(p1, errors.New("HTTP 429"), false, base.Add(time.Second))

	r := &Router{pool: ps}
	// p1 is frozen, p2 is NOT frozen (only had 1 transient 429).
	if ferr := r.frozenErrorIfQuotaFrozen(errors.New("HTTP 429"), map[string]bool{"p1": true, "p2": true}); ferr != nil {
		t.Fatalf("partial freeze must NOT emit RateLimitFrozenError, got %v", ferr)
	}
	// Once p2 is also frozen, every tried provider is frozen -> emit RateLimitFrozenError.
	p2 := config.ProviderConfig{Name: "p2", Type: "openai_compatible", BaseURL: "https://p2.example/v1"}
	ps.noteProviderRateLimitAt(p2, errors.New("HTTP 429"), false, base)
	ps.noteProviderRateLimitAt(p2, errors.New("HTTP 429"), false, base.Add(time.Second))
	if ferr := r.frozenErrorIfQuotaFrozen(errors.New("HTTP 429"), map[string]bool{"p1": true, "p2": true}); ferr == nil {
		t.Fatal("expected RateLimitFrozenError once all tried providers are frozen")
	}
}

func TestTargetProviderBlockedWhenFrozenUnlessPlayground(t *testing.T) {
	var calls atomic.Int32
	client := &http.Client{
		Transport: mockRoundTripper(func(req *http.Request) (*http.Response, error) {
			n := calls.Add(1)
			if n <= 2 {
				return &http.Response{
					StatusCode: http.StatusTooManyRequests,
					Header:     make(http.Header),
					Body:       io.NopCloser(strings.NewReader(`{"error":{"message":"rate limit"}}`)),
				}, nil
			}
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     make(http.Header),
				Body:       io.NopCloser(strings.NewReader(`{"choices":[{"message":{"role":"assistant","content":"recovered"}}]}`)),
			}, nil
		}),
	}
	cfg := &config.Config{
		ActiveProviders: []string{"p1"},
		Providers: []config.ProviderConfig{
			{Name: "p1", Type: "openai_compatible", BaseURL: "https://p1.example/v1", APIKey: "k1", Models: []string{"m1"}},
		},
	}
	r := NewRouter(cfg, client, nil, adapter.NewRegistry())
	agentReq := model.CodexRequest{Client: "claude", Model: "p1/m1", Messages: []model.ChatMessage{{Role: "user", Content: "hi"}}}

	// Two 429s freeze p1 even with explicit provider/model syntax.
	_, _ = r.ExecuteWithRouting(context.Background(), "p1/m1", agentReq)
	_, _ = r.ExecuteWithRouting(context.Background(), "p1/m1", agentReq)
	// 3rd agent request to p1/m1 is blocked locally!
	_, err := r.ExecuteWithRouting(context.Background(), "p1/m1", agentReq)
	var ferr *RateLimitFrozenError
	if !errors.As(err, &ferr) || !ferr.LocalFastFail {
		t.Fatalf("expected agent p1/m1 request to be blocked by freeze, got %v", err)
	}
	if calls.Load() != 2 {
		t.Fatalf("expected 2 upstream calls, got %d", calls.Load())
	}

	// Interactive Playground bypasses freeze and auto-unfreezes on success.
	pgReq := model.CodexRequest{Client: "playground", TargetProvider: "p1", Model: "m1", Messages: []model.ChatMessage{{Role: "user", Content: "hi"}}}
	res, err := r.ExecuteWithRouting(context.Background(), "m1", pgReq)
	if err != nil || res == nil || res.Text != "recovered" {
		t.Fatalf("playground probe failed: res=%+v err=%v", res, err)
	}
	if r.pool.frozenRemaining("p1", time.Now()) != 0 {
		t.Fatal("expected playground success to auto-unfreeze p1")
	}
}

func TestFreezePersistsAcrossRestartInSQLiteAndClearsOnKeyChange(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "gateway.db")
	m, err := metrics.InitMetrics(dbPath)
	if err != nil {
		t.Fatalf("InitMetrics failed: %v", err)
	}
	defer m.Close()

	cfg := &config.Config{
		ActiveProviders: []string{"p1"},
		Providers: []config.ProviderConfig{
			{Name: "p1", Label: "My P1", Type: "openai_compatible", BaseURL: "https://p1.example/v1", APIKey: "old-key", Models: []string{"m1"}},
		},
	}
	r1 := NewRouter(cfg, http.DefaultClient, m, adapter.NewRegistry())
	r1.pool.noteProviderRateLimit(cfg.Providers[0], errors.New("HTTP 429"), false)
	out := r1.pool.noteProviderRateLimit(cfg.Providers[0], errors.New("HTTP 429"), false)
	if !out.Froze {
		t.Fatal("expected p1 frozen on r1")
	}

	// Simulate restart: new Router attached to the same SQLite DB.
	r2 := NewRouter(cfg, http.DefaultClient, m, adapter.NewRegistry())
	frozen := r2.FrozenProviders()
	if len(frozen) != 1 || frozen[0].Provider != "p1" || frozen[0].Label != "My P1" || frozen[0].Level != 1 {
		raw, _ := json.Marshal(frozen)
		t.Fatalf("expected persisted freeze on r2, got %s", raw)
	}

	// Changing API key via UpdateConfig auto-unfreezes p1 and clears SQLite.
	cfgNewKey := cfg.Clone()
	cfgNewKey.Providers[0].APIKey = "fresh-key"
	r2.UpdateConfig(cfgNewKey)
	if len(r2.FrozenProviders()) != 0 {
		t.Fatalf("expected key change to unfreeze p1, got %+v", r2.FrozenProviders())
	}
	r3 := NewRouter(cfgNewKey, http.DefaultClient, m, adapter.NewRegistry())
	if len(r3.FrozenProviders()) != 0 {
		t.Fatalf("expected unfreeze persisted in SQLite, got %+v", r3.FrozenProviders())
	}
}

func TestCustomRouteSameProviderStopsAfterFreezeAndDedupsNames(t *testing.T) {
	var calls atomic.Int32
	client := &http.Client{
		Transport: mockRoundTripper(func(req *http.Request) (*http.Response, error) {
			calls.Add(1)
			return &http.Response{
				StatusCode: http.StatusTooManyRequests,
				Header:     make(http.Header),
				Body:       io.NopCloser(strings.NewReader(`{"error":{"message":"rate limit"}}`)),
			}, nil
		}),
	}
	cfg := &config.Config{
		ActiveProviders: []string{"p1"},
		Providers: []config.ProviderConfig{
			{Name: "p1", Type: "openai_compatible", BaseURL: "https://p1.example/v1", APIKey: "k1", Models: []string{"m1", "m2"}},
		},
		Routes: []config.RouteConfig{
			{
				ID:       "my-route",
				Strategy: config.RouteStrategyPriority,
				Targets: []config.RouteTarget{
					{Provider: "p1", Model: "m1"},
					{Provider: "p1", Model: "m2"},
				},
			},
		},
	}
	r := NewRouter(cfg, client, nil, adapter.NewRegistry())
	req := model.CodexRequest{Model: "my-route", Messages: []model.ChatMessage{{Role: "user", Content: "hi"}}}

	// Pre-seed Hit 1 so the next 429 on m1 immediately freezes p1.
	r.pool.noteProviderRateLimit(cfg.Providers[0], errors.New("HTTP 429"), false)

	// Request 1: m1 returns 429 -> freezes p1 -> m2 on the same p1 must be skipped!
	_, _ = r.ExecuteWithRouting(context.Background(), "my-route", req)
	if calls.Load() != 1 {
		t.Fatalf("expected custom route to stop calling p1/m2 after p1 froze on m1, got %d calls", calls.Load())
	}

	// Request 2: fast-fail must deduplicate provider names (["p1"], not ["p1", "p1"]).
	_, err := r.ExecuteWithRouting(context.Background(), "my-route", req)
	var ferr *RateLimitFrozenError
	if !errors.As(err, &ferr) {
		t.Fatalf("expected RateLimitFrozenError, got %v", err)
	}
	if len(ferr.Providers) != 1 || ferr.Providers[0] != "p1" {
		t.Fatalf("expected deduplicated providers [p1], got %+v", ferr.Providers)
	}
}

func TestScopedFreezeKeyIsolatesAccounts(t *testing.T) {
	dbPath := t.TempDir() + "/freeze_scope.db"
	mm, err := metrics.InitMetrics(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer mm.Close()

	cfgA := &config.Config{
		ActiveProviders: []string{"openrouter"},
		Providers: []config.ProviderConfig{{
			Name: "openrouter", Type: "openai_chat", Source: config.SourceFreeLLMVault,
			CloudID: "UserA:vault:or", CloudOwnerUID: "UserA", BaseURL: "https://or.example/v1", APIKey: "sk-a", Models: []string{"m1"},
		}},
	}
	r := NewRouter(cfgA, nil, mm, adapter.NewRegistry())
	r.pool.noteProviderRateLimit(cfgA.Providers[0], errors.New("HTTP 429"), false)
	if out := r.pool.noteProviderRateLimit(cfgA.Providers[0], errors.New("HTTP 429"), false); !out.Froze {
		t.Fatalf("expected UserA openrouter frozen on 2nd 429, got %+v", out)
	}
	if r.FrozenRemainingMs("openrouter") <= 0 {
		t.Fatal("expected UserA openrouter to report positive freeze remainder")
	}

	// Switch to account B with a same-named provider (and case-variant UID "usera"): must NOT inherit A's freeze.
	cfgB := &config.Config{
		ActiveProviders: []string{"openrouter"},
		Providers: []config.ProviderConfig{{
			Name: "openrouter", Type: "openai_chat", Source: config.SourceFreeLLMVault,
			CloudID: "usera:vault:or", CloudOwnerUID: "usera", BaseURL: "https://or.example/v1", APIKey: "sk-b", Models: []string{"m1"},
		}},
	}
	r.UpdateConfig(cfgB)
	if rem := r.FrozenRemainingMs("openrouter"); rem != 0 {
		t.Fatalf("expected usera openrouter unaffected by UserA freeze (case-sensitive UID), got %dms", rem)
	}
	if fps := r.FrozenProviders(); len(fps) != 0 {
		t.Fatalf("expected no frozen providers under usera, got %+v", fps)
	}

	// H-04: UnfreezeProvider with another account's raw freeze key or UnfreezeAllProviders MUST NOT delete UserA's persisted freeze.
	if r.UnfreezeProvider("cloud:UserA:openrouter") {
		t.Fatal("SECURITY BREACH: UnfreezeProvider allowed cross-account raw freeze key")
	}
	if lifted := r.UnfreezeAllProviders(); lifted != 0 {
		t.Fatalf("expected 0 freezes lifted under usera, got %d", lifted)
	}

	// Switch back to UserA: UserA's persisted freeze must still be intact.
	r.UpdateConfig(cfgA)
	if r.FrozenRemainingMs("openrouter") <= 0 {
		t.Fatal("expected UserA openrouter freeze restored when switching back to UserA")
	}
}
