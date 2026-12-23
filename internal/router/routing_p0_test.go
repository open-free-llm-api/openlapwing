package router

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/open-free-llm-api/lapwing/internal/adapter"
	"github.com/open-free-llm-api/lapwing/internal/config"
	"github.com/open-free-llm-api/lapwing/internal/model"
)

func TestExplicitSessionIDPinsSideQueryAndSubagent(t *testing.T) {
	cfg := &config.Config{
		ActiveProviders: []string{"p1", "p2"},
		AffinityPolicy:  "sticky",
		Providers: []config.ProviderConfig{
			{
				Name:   "p1",
				Type:   "openai_compatible",
				APIKey: "k1",
				Models: []string{"m1"},
				ModelStatus: map[string]config.ModelHealth{
					"m1": {Available: true, LatencyMs: 500},
				},
			},
			{
				Name:   "p2",
				Type:   "openai_compatible",
				APIKey: "k2",
				Models: []string{"m2"},
				ModelStatus: map[string]config.ModelHealth{
					"m2": {Available: true, LatencyMs: 100},
				},
			},
		},
	}

	r := NewRouter(cfg, http.DefaultClient, nil, adapter.NewRegistry())

	mainReq := model.CodexRequest{
		Client:    "Claude Code",
		SessionID: "sess-alpha",
		Model:     "auto",
		Messages: []model.ChatMessage{
			{Role: "system", Content: "Main coding agent system prompt with lots of context"},
			{Role: "user", Content: "Refactor internal/router/router.go"},
		},
	}
	mainKey, _ := computeAffinityKeys(mainReq)
	// Suppose the main session was pinned to p1/m1.
	r.recordAffinity(mainKey, "p1", "m1")

	// Side-query has completely different system/user messages, but shares SessionID.
	sideReq := model.CodexRequest{
		Client:    "Claude Code",
		SessionID: "sess-alpha",
		Model:     "auto",
		Messages: []model.ChatMessage{
			{Role: "system", Content: "Summarize this commit title concisely."},
			{Role: "user", Content: "diff --git a/foo.go b/foo.go"},
		},
	}
	sideKey, sideLead := computeAffinityKeys(sideReq)
	cands, chosenModel, err := r.resolveRouteWithOptions("auto", false, sideKey, routeOptions{leadAffinityKey: sideLead})
	if err != nil {
		t.Fatalf("resolve side-query failed: %v", err)
	}
	if cands[0].Name != "p1" || chosenModel != "m1" {
		t.Fatalf("expected side-query with same SessionID to stick to p1/m1, got %s/%s", cands[0].Name, chosenModel)
	}

	// Subagent with distinct SubagentID inherits parent session's p1/m1 on first turn.
	subReq := model.CodexRequest{
		Client:     "Claude Code",
		SessionID:  "sess-alpha",
		SubagentID: "agent-explore-1",
		Model:      "auto",
		Messages: []model.ChatMessage{
			{Role: "user", Content: "Search files in internal/"},
		},
	}
	subKey, subLead := computeAffinityKeys(subReq)
	if subKey == mainKey || subLead != mainKey {
		t.Fatalf("expected subagent key distinct from mainKey and lead==mainKey, got sub=%q lead=%q main=%q", subKey, subLead, mainKey)
	}
	subCands, subModel, err := r.resolveRouteWithOptions("auto", false, subKey, routeOptions{leadAffinityKey: subLead})
	if err != nil {
		t.Fatalf("resolve subagent failed: %v", err)
	}
	if subCands[0].Name != "p1" || subModel != "m1" {
		t.Fatalf("expected subagent to inherit parent session p1/m1, got %s/%s", subCands[0].Name, subModel)
	}
}

func TestWebSearchCapabilityRoutingBypassesNonSearchStickyWithoutClobberingMainSession(t *testing.T) {
	cfg := &config.Config{
		ActiveProviders: []string{"groq", "aistudio"},
		AffinityPolicy:  "sticky",
		Providers: []config.ProviderConfig{
			{
				Name:    "groq",
				Type:    "openai_compatible",
				BaseURL: "https://api.groq.com/openai/v1",
				APIKey:  "gsk-test",
				Models:  []string{"openai/gpt-oss-120b"},
				ModelStatus: map[string]config.ModelHealth{
					"openai/gpt-oss-120b": {Available: true, LatencyMs: 80},
				},
			},
			{
				Name:   "aistudio",
				Type:   "google_ai_studio",
				APIKey: "AIza-test",
				Models: []string{"gemini-2.5-flash"},
				ModelStatus: map[string]config.ModelHealth{
					"gemini-2.5-flash": {Available: true, LatencyMs: 900},
				},
			},
		},
	}

	client := &http.Client{
		Transport: mockRoundTripper(func(req *http.Request) (*http.Response, error) {
			if strings.Contains(req.URL.Host, "groq.com") {
				return &http.Response{
					StatusCode: http.StatusOK,
					Header:     make(http.Header),
					Body:       io.NopCloser(strings.NewReader(`{"choices":[{"message":{"role":"assistant","content":"main chat reply"},"finish_reason":"stop"}]}`)),
				}, nil
			}
			// Google AI Studio Gemini native JSON response
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     make(http.Header),
				Body:       io.NopCloser(strings.NewReader(`{"candidates":[{"content":{"role":"model","parts":[{"text":"grounded search reply"}]},"finishReason":"STOP"}]}`)),
			}, nil
		}),
	}

	r := NewRouter(cfg, client, nil, adapter.NewRegistry())

	// 1. Main chat turn (no web_search): auto pool picks faster groq/gpt-oss-120b.
	res1, err := r.ExecuteWithRouting(context.Background(), "auto", model.CodexRequest{
		Client:    "Claude Code",
		SessionID: "sess-web-1",
		Model:     "auto",
		Messages:  []model.ChatMessage{{Role: "user", Content: "explain this function"}},
	})
	if err != nil {
		t.Fatalf("main chat failed: %v", err)
	}
	if res1.ProviderUsed != "groq" {
		t.Fatalf("expected faster groq for main chat, got %s", res1.ProviderUsed)
	}

	// 2. Claude Code WebSearch side-query (same SessionID, pure web_search tool):
	// must prefer search-capable aistudio/gemini-2.5-flash instead of groq.
	resSearch, err := r.ExecuteWithRouting(context.Background(), "auto", model.CodexRequest{
		Client:    "Claude Code",
		SessionID: "sess-web-1",
		Model:     "auto",
		Tools:     []model.OpenAITool{{Type: "web_search"}},
		Messages:  []model.ChatMessage{{Role: "user", Content: "search latest Go release"}},
	})
	if err != nil {
		t.Fatalf("web search turn failed: %v", err)
	}
	if resSearch.ProviderUsed != "aistudio" {
		t.Fatalf("expected web_search request routed to aistudio, got %s", resSearch.ProviderUsed)
	}

	// 3. Follow-up main chat turn must still stay pinned to groq (prompt cache preserved).
	res2, err := r.ExecuteWithRouting(context.Background(), "auto", model.CodexRequest{
		Client:    "Claude Code",
		SessionID: "sess-web-1",
		Model:     "auto",
		Messages:  []model.ChatMessage{{Role: "user", Content: "now write tests for it"}},
	})
	if err != nil {
		t.Fatalf("follow-up main chat failed: %v", err)
	}
	if res2.ProviderUsed != "groq" {
		t.Fatalf("expected main session to remain pinned to groq after search side-query, got %s", res2.ProviderUsed)
	}
}

func TestStreamMidReasoningInBandErrorFailsOverCleanly(t *testing.T) {
	// Reproduces Groq gpt-oss-120b emitting HTTP 200 SSE delta.reasoning followed by
	// an in-band {"error": {"message":"Tool choice is none, but model called a tool", ...}}.
	groqSSE := strings.Join([]string{
		`data: {"choices":[{"delta":{"reasoning":"Let me search news with web.run..."}}]}`,
		`data: {"error":{"message":"Tool choice is none, but model called a tool","type":"invalid_request_error","code":"tool_use_failed","failed_generation":"{\"name\": \"web.run\", \"source\": \"news\"}"}}`,
		"",
	}, "\n\n")
	backupSSE := strings.Join([]string{
		`data: {"choices":[{"delta":{"content":"Recovered answer from backup"},"finish_reason":"stop"}]}`,
		`data: [DONE]`,
		"",
	}, "\n\n")

	client := &http.Client{
		Transport: mockRoundTripper(func(req *http.Request) (*http.Response, error) {
			if strings.Contains(req.URL.Host, "groq.example") {
				return &http.Response{
					StatusCode: http.StatusOK,
					Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
					Body:       io.NopCloser(strings.NewReader(groqSSE)),
				}, nil
			}
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
				Body:       io.NopCloser(strings.NewReader(backupSSE)),
			}, nil
		}),
	}

	cfg := &config.Config{
		ActiveProviders: []string{"groq", "backup"},
		Providers: []config.ProviderConfig{
			{
				Name:    "groq",
				Type:    "openai_compatible",
				BaseURL: "https://groq.example/v1",
				APIKey:  "k1",
				Models:  []string{"openai/gpt-oss-120b"},
				ModelStatus: map[string]config.ModelHealth{
					"openai/gpt-oss-120b": {Available: true, LatencyMs: 50},
				},
			},
			{
				Name:    "backup",
				Type:    "openai_compatible",
				BaseURL: "https://backup.example/v1",
				APIKey:  "k2",
				Models:  []string{"deepseek-chat"},
				ModelStatus: map[string]config.ModelHealth{
					"deepseek-chat": {Available: true, LatencyMs: 400},
				},
			},
		},
	}

	r := NewRouter(cfg, client, nil, adapter.NewRegistry())
	var chunks []model.StreamChunk
	res, err := r.ExecuteStreamWithRouting(context.Background(), "auto", model.CodexRequest{
		Client:   "Claude Code",
		Model:    "auto",
		Stream:   true,
		Tools:    []model.OpenAITool{{Type: "function", Function: model.OpenAIFunction{Name: "read_file"}}},
		Messages: []model.ChatMessage{{Role: "user", Content: "check news"}},
	}, func(chunk model.StreamChunk) error {
		chunks = append(chunks, chunk)
		return nil
	})
	if err != nil {
		t.Fatalf("expected seamless failover after mid-reasoning in-band error, got err=%v", err)
	}
	if res.ProviderUsed != "backup" || !res.FailoverUsed {
		t.Fatalf("expected failover to backup, got provider=%s failover=%v", res.ProviderUsed, res.FailoverUsed)
	}
	for _, c := range chunks {
		if c.ProviderUsed == "groq" || strings.Contains(c.ReasoningText, "web.run") {
			t.Fatalf("leaked failed primary reasoning chunk to client: %+v", c)
		}
	}
	if res.Text != "Recovered answer from backup" {
		t.Fatalf("unexpected final text: %q", res.Text)
	}
}

func TestToolRejectionSoftBenchOnlyAffectsToolRequests(t *testing.T) {
	groqHits := 0
	backupHits := 0
	client := &http.Client{
		Transport: mockRoundTripper(func(req *http.Request) (*http.Response, error) {
			if strings.Contains(req.URL.Host, "p1.example") {
				groqHits++
				bodyBytes, _ := io.ReadAll(req.Body)
				if strings.Contains(string(bodyBytes), `"tools"`) {
					return &http.Response{
						StatusCode: http.StatusBadRequest,
						Header:     make(http.Header),
						Body:       io.NopCloser(strings.NewReader(`{"error":{"message":"Tool choice is none, but model called a tool","code":"tool_use_failed"}}`)),
					}, nil
				}
				return &http.Response{
					StatusCode: http.StatusOK,
					Header:     make(http.Header),
					Body:       io.NopCloser(strings.NewReader(`{"choices":[{"message":{"role":"assistant","content":"plain ok"},"finish_reason":"stop"}]}`)),
				}, nil
			}
			backupHits++
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     make(http.Header),
				Body:       io.NopCloser(strings.NewReader(`{"choices":[{"message":{"role":"assistant","content":"backup ok"},"finish_reason":"stop"}]}`)),
			}, nil
		}),
	}

	cfg := &config.Config{
		ActiveProviders: []string{"p1", "p2"},
		AffinityPolicy:  "sticky",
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
			{
				Name:    "p2",
				Type:    "openai_compatible",
				BaseURL: "https://p2.example/v1",
				APIKey:  "k2",
				Models:  []string{"m2"},
				ModelStatus: map[string]config.ModelHealth{
					"m2": {Available: true, LatencyMs: 500},
				},
			},
		},
	}

	r := NewRouter(cfg, client, nil, adapter.NewRegistry())
	tools := []model.OpenAITool{{Type: "function", Function: model.OpenAIFunction{Name: "read_file"}}}

	// 3 distinct tool requests rejected by p1 -> soft-benches p1/m1 for tool requests.
	for i := 0; i < toolRejectionLimit; i++ {
		res, err := r.ExecuteWithRouting(context.Background(), "auto", model.CodexRequest{
			Model:     "auto",
			SessionID: "tool-sess-" + string(rune('a'+i)),
			Tools:     tools,
			Messages:  []model.ChatMessage{{Role: "user", Content: "run tool"}},
		})
		if err != nil || res.ProviderUsed != "p2" {
			t.Fatalf("attempt %d: expected failover to p2, got res=%+v err=%v", i+1, res, err)
		}
	}

	beforeGroq := groqHits
	// 4th tool request (brand new session) must skip soft-benched p1 and go straight to p2.
	res4, err := r.ExecuteWithRouting(context.Background(), "auto", model.CodexRequest{
		Model:     "auto",
		SessionID: "tool-sess-fresh",
		Tools:     tools,
		Messages:  []model.ChatMessage{{Role: "user", Content: "run another tool"}},
	})
	if err != nil || res4.ProviderUsed != "p2" {
		t.Fatalf("expected direct routing to p2 after soft-bench, got res=%+v err=%v", res4, err)
	}
	if groqHits != beforeGroq {
		t.Fatalf("expected soft-benched p1 to be skipped on 4th tool request, groqHits jumped %d -> %d", beforeGroq, groqHits)
	}

	// Plain text request (no tools) must still use faster p1.
	resPlain, err := r.ExecuteWithRouting(context.Background(), "auto", model.CodexRequest{
		Model:     "auto",
		SessionID: "plain-sess",
		Messages:  []model.ChatMessage{{Role: "user", Content: "hello"}},
	})
	if err != nil || resPlain.ProviderUsed != "p1" {
		t.Fatalf("expected non-tool request to still use p1, got res=%+v err=%v", resPlain, err)
	}
	if backupHits == 0 {
		t.Fatalf("expected backup hits > 0")
	}
}

func TestInBandServerOutageNotMisclassifiedAsToolRejection(t *testing.T) {
	if isToolRejectionError(io.EOF, true) {
		t.Fatalf("EOF must not be classified as tool rejection")
	}
	overloaded := &mockErr{msg: `upstream error: {"message":"Service temporarily overloaded","type":"server_error"}`}
	if isToolRejectionError(overloaded, true) {
		t.Fatalf("in-band server_error/overloaded must not be classified as tool rejection")
	}
	groqToolErr := &mockErr{msg: `upstream error: {"message":"Tool choice is none, but model called a tool","type":"invalid_request_error","code":"tool_use_failed"}`}
	if !isToolRejectionError(groqToolErr, true) {
		t.Fatalf("Groq tool_use_failed must be classified as tool rejection")
	}
}

type mockErr struct{ msg string }

func (e *mockErr) Error() string { return e.msg }

func TestNonTool400CooledDownImmediatelyAndUnknownModelFallbackHonorsStickyAndFastestScore(t *testing.T) {
	cfGuardHits := 0
	nvFastHits := 0
	nvSlowHits := 0
	client := &http.Client{
		Transport: mockRoundTripper(func(req *http.Request) (*http.Response, error) {
			bodyBytes, _ := io.ReadAll(req.Body)
			bodyStr := string(bodyBytes)
			if strings.Contains(req.URL.Host, "cf.example") {
				cfGuardHits++
				return &http.Response{
					StatusCode: http.StatusBadRequest,
					Header:     make(http.Header),
					Body:       io.NopCloser(strings.NewReader(`{"errors":[{"message":"AiError: Bad input: Error: enum system not in user,assistant at '/messages/0/role'","code":5006}]}`)),
				}, nil
			}
			if strings.Contains(bodyStr, `"thinkingmachines/inkling-2-small"`) {
				nvSlowHits++
			} else if strings.Contains(bodyStr, `"nvidia/nemotron-3-nano"`) {
				nvFastHits++
			}
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     make(http.Header),
				Body:       io.NopCloser(strings.NewReader(`{"choices":[{"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}]}`)),
			}, nil
		}),
	}

	cfg := &config.Config{
		ActiveProviders: []string{"cloudflare-workers-ai", "nvidia-nim"},
		AffinityPolicy:  "sticky",
		Providers: []config.ProviderConfig{
			{
				Name:    "cloudflare-workers-ai",
				Type:    "openai_compatible",
				BaseURL: "https://cf.example/v1",
				APIKey:  "cf-key",
				Models:  []string{"@cf/custom/broken-chat-8b"},
				ModelStatus: map[string]config.ModelHealth{
					"@cf/custom/broken-chat-8b": {Available: true, LatencyMs: 120},
				},
			},
			{
				Name:    "nvidia-nim",
				Type:    "openai_compatible",
				BaseURL: "https://nv.example/v1",
				APIKey:  "nv-key",
				Models:  []string{"nvidia/nemotron-3-nano", "thinkingmachines/inkling-2-small"},
				ModelStatus: map[string]config.ModelHealth{
					"nvidia/nemotron-3-nano":           {Available: true, LatencyMs: 900},
					"thinkingmachines/inkling-2-small": {Available: true, LatencyMs: 38000},
				},
			},
		},
	}

	r := NewRouter(cfg, client, nil, adapter.NewRegistry())
	tools := []model.OpenAITool{{Type: "function", Function: model.OpenAIFunction{Name: "bash"}}}

	// Turn 1: Pi requests unknown/unconfigured "gemini-4-helium" with tools + system prompt.
	// 1) cf fails once with enum system not in user,assistant (HTTP 400) -> immediately cooled down (NOT misclassified as 3-strike tool rejection!).
	// 2) Cross-provider failover picks latency-ranked "nvidia/nemotron-3-nano" (900ms) over slow tail model "thinkingmachines/inkling-2-small" (38000ms).
	res1, err := r.ExecuteWithRouting(context.Background(), "gemini-4-helium", model.CodexRequest{
		Client:    "Pi",
		Model:     "gemini-4-helium",
		SessionID: "pi-sess-1",
		Tools:     tools,
		Messages: []model.ChatMessage{
			{Role: "system", Content: "You are Pi."},
			{Role: "user", Content: "hello"},
		},
	})
	if err != nil {
		t.Fatalf("turn 1 unexpected error: %v", err)
	}
	if res1.ProviderUsed != "nvidia-nim" || res1.ExecutedModel != "nvidia/nemotron-3-nano" {
		t.Fatalf("turn 1 expected failover to fast nvidia/nemotron-3-nano, got provider=%s model=%s", res1.ProviderUsed, res1.ExecutedModel)
	}
	if cfGuardHits != 1 || nvFastHits != 1 || nvSlowHits != 0 {
		t.Fatalf("turn 1 unexpected hit counts: cf=%d nvFast=%d nvSlow=%d", cfGuardHits, nvFastHits, nvSlowHits)
	}

	// Turn 2 & Turn 3 (same session + brand new session): cf must NEVER be hit again (both sticky affinity and 15m model_incompatible cooldown protect it!).
	for turn, sess := range []string{"pi-sess-1", "pi-sess-brand-new"} {
		resNext, err := r.ExecuteWithRouting(context.Background(), "gemini-4-helium", model.CodexRequest{
			Client:    "Pi",
			Model:     "gemini-4-helium",
			SessionID: sess,
			Tools:     tools,
			Messages: []model.ChatMessage{
				{Role: "system", Content: "You are Pi."},
				{Role: "user", Content: "follow up"},
			},
		})
		if err != nil || resNext.ProviderUsed != "nvidia-nim" || resNext.ExecutedModel != "nvidia/nemotron-3-nano" {
			t.Fatalf("turn %d (%s) expected direct routing to nvidia/nemotron-3-nano, got res=%+v err=%v", turn+2, sess, resNext, err)
		}
	}
	if cfGuardHits != 1 {
		t.Fatalf("expected broken 400 model to be hit at most ONCE (not 3 times!), got cfGuardHits=%d", cfGuardHits)
	}
}

func TestGeminiHeliumOfficialDualIDsStayIndependentWithSiblingFallback(t *testing.T) {
	var requestedPaths []string
	client := &http.Client{
		Transport: mockRoundTripper(func(req *http.Request) (*http.Response, error) {
			requestedPaths = append(requestedPaths, req.URL.Path)
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     make(http.Header),
				Body:       io.NopCloser(strings.NewReader(`{"candidates":[{"content":{"role":"model","parts":[{"text":"ok"}]},"finishReason":"STOP"}]}`)),
			}, nil
		}),
	}

	cfg := &config.Config{
		ActiveProviders: []string{"aistudio"},
		Providers: []config.ProviderConfig{
			{
				Name:   "aistudio",
				Type:   "google_ai_studio",
				APIKey: "ai-key",
				Models: []string{"gemini-helium", "gemini-4-helium"},
				ModelStatus: map[string]config.ModelHealth{
					"gemini-helium":   {Available: true, LatencyMs: 3200},
					"gemini-4-helium": {Available: true, LatencyMs: 3099},
				},
			},
		},
	}
	r := NewRouter(cfg, client, nil, adapter.NewRegistry())

	// 1) When both official IDs are enabled on AI Studio, requesting gemini-4-helium calls models/gemini-4-helium directly.
	if _, err := r.ExecuteWithRouting(context.Background(), "gemini-4-helium", model.CodexRequest{
		Model:    "gemini-4-helium",
		Messages: []model.ChatMessage{{Role: "user", Content: "hi"}},
	}); err != nil {
		t.Fatalf("expected gemini-4-helium direct execution to succeed: %v", err)
	}
	if len(requestedPaths) != 1 || !strings.Contains(requestedPaths[0], "models/gemini-4-helium:") {
		t.Fatalf("expected upstream call to preserve models/gemini-4-helium, got %v", requestedPaths)
	}

	// 2) Disabling gemini-4-helium does NOT disable gemini-helium, and requesting gemini-4-helium cleanly falls back to sibling gemini-helium.
	cfg.Providers[0].ModelStatus["gemini-4-helium"] = config.ModelHealth{Available: true, Disabled: true, LatencyMs: 3099}
	r.UpdateConfig(cfg)
	if _, err := r.ExecuteWithRouting(context.Background(), "gemini-4-helium", model.CodexRequest{
		Model:    "gemini-4-helium",
		Messages: []model.ChatMessage{{Role: "user", Content: "hi"}},
	}); err != nil {
		t.Fatalf("expected sibling fallback to gemini-helium to succeed: %v", err)
	}
	if len(requestedPaths) != 2 || !strings.Contains(requestedPaths[1], "models/gemini-helium:") {
		t.Fatalf("expected sibling fallback to call models/gemini-helium, got %v", requestedPaths)
	}

	// 3) Explicit noFallback or disabled auto_fallback must not silently fall back to the sibling ID.
	cfgNoExact := &config.Config{
		ActiveProviders: []string{"aistudio"},
		Providers: []config.ProviderConfig{
			{
				Name:   "aistudio",
				Type:   "google_ai_studio",
				APIKey: "ai-key",
				Models: []string{"gemini-helium"},
				ModelStatus: map[string]config.ModelHealth{
					"gemini-helium": {Available: true, LatencyMs: 3200},
				},
			},
		},
	}
	rNoFB := NewRouter(cfgNoExact, client, nil, adapter.NewRegistry())
	if _, err := rNoFB.ResolveRoute("gemini-4-helium", true); err == nil {
		t.Fatalf("expected noFallback=true to reject sibling fallback from gemini-4-helium to gemini-helium")
	}
	autoFBOff := false
	cfgNoExact.AutoFallback = &autoFBOff
	rNoFB.UpdateConfig(cfgNoExact)
	if _, err := rNoFB.ResolveRoute("gemini-4-helium", false); err == nil {
		t.Fatalf("expected AutoFallback=false to reject sibling fallback from gemini-4-helium to gemini-helium")
	}
}

func TestFallbackWebSearchOverrideResetsHasVerified(t *testing.T) {
	cfg := &config.Config{
		ActiveProviders: []string{"unverified-ws", "verified-ws"},
		Providers: []config.ProviderConfig{
			{
				Name:   "unverified-ws",
				Type:   "google_ai_studio",
				APIKey: "k1",
				Models: []string{"gemma-3-27b", "gemini-2.5-flash"},
				ModelStatus: map[string]config.ModelHealth{
					"gemma-3-27b": {Available: true, LatencyMs: 100},
				},
			},
			{
				Name:   "verified-ws",
				Type:   "google_ai_studio",
				APIKey: "k2",
				Models: []string{"gemini-2.5-pro"},
				ModelStatus: map[string]config.ModelHealth{
					"gemini-2.5-pro": {Available: true, LatencyMs: 200},
				},
			},
		},
	}
	r := NewRouter(cfg, nil, nil, adapter.NewRegistry())
	got := r.getFallbackCandidatesForOptions(cfg, map[string]bool{}, false, routeOptions{wantWebSearch: true})
	if len(got) != 2 {
		t.Fatalf("expected 2 fallback candidates, got %d", len(got))
	}
	if got[0].Provider.Name != "verified-ws" || got[0].Model != "gemini-2.5-pro" {
		t.Fatalf("expected verified web-search provider first, got %s/%s (second=%s/%s)", got[0].Provider.Name, got[0].Model, got[1].Provider.Name, got[1].Model)
	}
}

func TestClassifyCooldownAndHardToolGuardsAvoidFalsePositives(t *testing.T) {
	// Client payload 400/422 errors must not cool down healthy models for 60s.
	for _, msg := range []string{
		"HTTP 400: invalid base64 image payload",
		"HTTP 400: duplicate call id in messages",
		"HTTP 422: invalid json schema",
	} {
		if dur, reason, _ := classifyCooldownForError(&mockErr{msg: msg}); dur != 0 {
			t.Fatalf("expected no cooldown for client payload error %q, got dur=%s reason=%s", msg, dur, reason)
		}
	}

	// Tool-call parameter errors mentioning "function id " must not be misclassified as 15m model_incompatible.
	if dur, reason, _ := classifyCooldownForError(&mockErr{msg: "HTTP 400: invalid function id in tool_call"}); dur != 0 {
		t.Fatalf("expected no model_incompatible cooldown for tool_call function id error, got dur=%s reason=%s", dur, reason)
	}

	// Genuine non-tool incompatible 400 still cools down immediately (including /temperature model errors).
	if dur, reason, _ := classifyCooldownForError(&mockErr{msg: "HTTP 400: Function id 'abc' is disabled"}); dur != 15*time.Minute || reason != "model_incompatible" {
		t.Fatalf("expected 15m model_incompatible cooldown, got dur=%s reason=%s", dur, reason)
	}
	for _, msg := range []string{
		"HTTP 400: AiError: unexpected model input",
		"HTTP 400: AiError: Bad input at /temperature",
	} {
		if dur, reason, _ := classifyCooldownForError(&mockErr{msg: msg}); dur != 60*time.Second || reason != "bad_request_4xx" {
			t.Fatalf("expected 60s bad_request_4xx cooldown for %q, got dur=%s reason=%s", msg, dur, reason)
		}
	}

	// Conditional tools+feature rejection must not trigger an immediate 2h tool bench.
	if isHardToolUnsupportedError(&mockErr{msg: "HTTP 400: this model does not support tools with response_format"}) {
		t.Fatalf("expected conditional tools+response_format error not to be treated as hard tool unsupported")
	}
	if !isHardToolUnsupportedError(&mockErr{msg: "HTTP 400: this model does not support tools"}) {
		t.Fatalf("expected unconditional tools-unsupported error to remain hard unsupported")
	}

	// Updating a provider's BaseURL/credentials clears its model-level 404 cooldown immediately.
	cfg := &config.Config{
		ActiveProviders: []string{"nim"},
		Providers: []config.ProviderConfig{
			{Name: "nim", Type: "openai_compatible", BaseURL: "https://bad.example", APIKey: "k", Models: []string{"m1"}},
		},
	}
	r := NewRouter(cfg, nil, nil, adapter.NewRegistry())
	r.pool.markProviderFailure(cfg.Providers[0], "m1", &mockErr{msg: "HTTP 404: page not found"})
	if r.pool.cooldownRemaining("nim", "m1", time.Now()) <= 0 {
		t.Fatalf("expected 404 to set model-level cooldown")
	}
	cfg.Providers[0].BaseURL = "https://good.example/v1"
	r.UpdateConfig(cfg)
	if rem := r.pool.cooldownRemaining("nim", "m1", time.Now()); rem != 0 {
		t.Fatalf("expected BaseURL fix in UpdateConfig to clear model-level cooldown, got %s", rem)
	}
}
