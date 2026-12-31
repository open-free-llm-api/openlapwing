package server

import (
	"context"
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

func TestAnthropicStreamNoDuplicateToolUseOnSanitizedIDAndCustomWebSearchTool(t *testing.T) {
	cfg := &config.Config{
		ActiveProviders: []string{"kimi"},
		Providers: []config.ProviderConfig{
			{
				Name:    "kimi",
				Type:    "openai_compatible",
				BaseURL: "https://api.moonshot.cn/v1",
				APIKey:  "sk-kimi",
				Models:  []string{"kimi-k2.5"},
			},
		},
	}

	var capturedUpstream map[string]interface{}
	client := &http.Client{Transport: responseTransport(func(r *http.Request) (*http.Response, error) {
		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, &capturedUpstream)

		// Upstream emits Kimi-style tool ID containing '.' and ':' ("functions.web_search:0").
		sse := strings.Join([]string{
			`data: {"id":"cmpl-1","choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"id":"functions.web_search:0","type":"function","function":{"name":"web_search","arguments":"{\"query\":\"golang\"}"}}]}}]}`,
			`data: {"id":"cmpl-1","choices":[{"index":0,"delta":{},"finish_reason":"tool_calls"}]}`,
			`data: [DONE]`,
			"",
		}, "\n\n")
		h := make(http.Header)
		h.Set("Content-Type", "text/event-stream")
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(sse)), Header: h}, nil
	})}

	srv := NewServer(cfg, router.NewRouter(cfg, client, nil, adapter.NewRegistry()), nil, client, adapter.NewRegistry(), "")
	handler := srv.Routes()

	// Client sends custom MCP function tool named "web_search" WITH input_schema + output_config.effort + output_config.format.
	reqBody := `{
		"model": "kimi-k2.5",
		"max_tokens": 1024,
		"stream": true,
		"thinking": {"type": "adaptive"},
		"output_config": {
			"effort": "high",
			"format": {
				"type": "json_schema",
				"schema": {"type": "object", "properties": {"answer": {"type": "string"}}}
			}
		},
		"tools": [{
			"name": "web_search",
			"description": "Custom SearXNG MCP tool",
			"input_schema": {
				"type": "object",
				"properties": {"query": {"type": "string"}},
				"required": ["query"]
			}
		}],
		"messages": [{"role": "user", "content": "search golang"}]
	}`

	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/v1/messages", strings.NewReader(reqBody))
	req.RemoteAddr = "127.0.0.1:54321"
	handler.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", w.Code, w.Body.String())
	}

	// 1. Custom MCP tool named "web_search" with input_schema must be forwarded as a function tool, NOT stripped as built-in web_search.
	tools, _ := capturedUpstream["tools"].([]interface{})
	if len(tools) != 1 {
		t.Fatalf("expected custom MCP web_search function tool preserved, got tools=%+v", capturedUpstream["tools"])
	}
	if capturedUpstream["reasoning_effort"] != "high" {
		t.Fatalf("expected output_config.effort=high bridged to reasoning_effort=high, got %v", capturedUpstream["reasoning_effort"])
	}
	if rf, _ := capturedUpstream["response_format"].(map[string]interface{}); rf["type"] != "json_schema" {
		t.Fatalf("expected output_config.format bridged to response_format=json_schema, got %+v", capturedUpstream["response_format"])
	}

	// 2. Verify sanitized tool_use block ("functions_web_search_0") is emitted ONCE, not duplicated at stream end.
	sseOut := w.Body.String()
	if cnt := strings.Count(sseOut, `"type":"tool_use"`); cnt != 1 {
		t.Fatalf("expected exactly 1 tool_use block in SSE stream, got %d:\n%s", cnt, sseOut)
	}
	if !strings.Contains(sseOut, `"id":"functions_web_search_0"`) {
		t.Fatalf("expected sanitized tool_use id functions_web_search_0 in SSE stream:\n%s", sseOut)
	}
}

func TestVolcengineArkModelsFetchAndChatStreamIncludeUsageFalse(t *testing.T) {
	var gotModelsPaths []string
	var gotAuthHeader string
	failCodingModels404 := false
	client := &http.Client{Transport: responseTransport(func(r *http.Request) (*http.Response, error) {
		if r.Method == http.MethodGet {
			gotModelsPaths = append(gotModelsPaths, r.URL.Path)
			gotAuthHeader = r.Header.Get("Authorization")
			if failCodingModels404 && (r.URL.Path == "/api/coding/v3/models" || r.URL.Path == "/api/plan/v3/models") {
				return &http.Response{StatusCode: http.StatusNotFound, Body: io.NopCloser(strings.NewReader("not found")), Header: make(http.Header)}, nil
			}
			body := `{"data":[{"id":"doubao-seed-2-0-pro-260215","status":"Active"},{"id":"deepseek-v4-1-flash-260115","status":"Active"},{"id":"retired-ep","status":"Shutdown"}]}`
			return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(body)), Header: make(http.Header)}, nil
		}
		sse := strings.Join([]string{
			`data: {"id":"c1","choices":[{"index":0,"delta":{"content":"hello"}}]}`,
			`data: {"id":"c1","choices":[{"index":0,"delta":{},"finish_reason":"stop"}],"usage":{"prompt_tokens":10,"completion_tokens":2,"total_tokens":12}}`,
			`data: [DONE]`,
			"",
		}, "\n\n")
		h := make(http.Header)
		h.Set("Content-Type", "text/event-stream")
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(sse)), Header: h}, nil
	})}

	cfg := &config.Config{
		ActiveProviders: []string{"ark"},
		Providers: []config.ProviderConfig{
			{
				Name:    "ark",
				Type:    "openai_compatible",
				BaseURL: "https://ark.cn-beijing.volces.com/api/v3",
				APIKey:  "ark-secret-key",
				Models:  []string{"doubao-seed-2-0-pro-260215"},
			},
		},
	}
	srv := NewServer(cfg, router.NewRouter(cfg, client, nil, adapter.NewRegistry()), nil, client, adapter.NewRegistry(), "")

	// 1. Fetching models for Volcengine Ark configured under /api/compatible (anthropic_compatible)
	// must query GET /api/v3/models with Bearer auth and filter out Shutdown models.
	models, code, errMsg := srv.fetchUpstreamModels(context.Background(), "anthropic_compatible", "https://ark.cn-beijing.volces.com/api/compatible", "ark-secret-key")
	if code != http.StatusOK || errMsg != "" {
		t.Fatalf("fetchUpstreamModels failed: code=%d err=%s", code, errMsg)
	}
	if len(gotModelsPaths) != 1 || gotModelsPaths[0] != "/api/v3/models" || gotAuthHeader != "Bearer ark-secret-key" {
		t.Fatalf("expected GET /api/v3/models with Bearer auth, got paths=%+v auth=%q", gotModelsPaths, gotAuthHeader)
	}
	if len(models) != 2 || models[0] != "doubao-seed-2-0-pro-260215" || models[1] != "deepseek-v4-1-flash-260115" {
		t.Fatalf("expected Shutdown models filtered out, got %+v", models)
	}

	// 1b. Volcengine Ark Coding Plan (/api/coding or /api/coding/v3) queries /api/coding/v3/models first
	// (respecting Coding Plan key isolation) and falls back to /api/v3/models on HTTP 404.
	gotModelsPaths = nil
	codingModels, cCode, cErr := srv.fetchUpstreamModels(context.Background(), "anthropic_compatible", "https://ark.cn-beijing.volces.com/api/coding", "ark-coding-key")
	if cCode != http.StatusOK || cErr != "" || len(codingModels) != 2 {
		t.Fatalf("Coding Plan fetchUpstreamModels failed: code=%d err=%s models=%+v", cCode, cErr, codingModels)
	}
	if len(gotModelsPaths) != 1 || gotModelsPaths[0] != "/api/coding/v3/models" || gotAuthHeader != "Bearer ark-coding-key" {
		t.Fatalf("expected GET /api/coding/v3/models with Bearer auth, got paths=%+v auth=%q", gotModelsPaths, gotAuthHeader)
	}

	gotModelsPaths = nil
	failCodingModels404 = true
	fbModels, fbCode, fbErr := srv.fetchUpstreamModels(context.Background(), "openai_compatible", "https://ark.cn-beijing.volces.com/api/coding/v3", "ark-coding-key")
	if fbCode != http.StatusOK || fbErr != "" || len(fbModels) != 2 {
		t.Fatalf("Coding Plan 404 fallback failed: code=%d err=%s models=%+v", fbCode, fbErr, fbModels)
	}
	if len(gotModelsPaths) != 2 || gotModelsPaths[0] != "/api/coding/v3/models" || gotModelsPaths[1] != "/api/v3/models" {
		t.Fatalf("expected /api/coding/v3/models -> /api/v3/models fallback on 404, got paths=%+v", gotModelsPaths)
	}

	// 1c. Volcengine Ark Agent Plan (/api/plan or /api/plan/v3) queries /api/plan/v3/models first and falls back on 404.
	gotModelsPaths = nil
	failCodingModels404 = false
	planModels, pCode, pErr := srv.fetchUpstreamModels(context.Background(), "openai_compatible", "https://ark.cn-beijing.volces.com/api/plan/v3", "ark-plan-key")
	if pCode != http.StatusOK || pErr != "" || len(planModels) != 2 || len(gotModelsPaths) != 1 || gotModelsPaths[0] != "/api/plan/v3/models" {
		t.Fatalf("Agent Plan fetchUpstreamModels failed: code=%d err=%s paths=%+v", pCode, pErr, gotModelsPaths)
	}
	gotModelsPaths = nil
	failCodingModels404 = true
	planFbModels, pfCode, pfErr := srv.fetchUpstreamModels(context.Background(), "anthropic_compatible", "https://ark.cn-beijing.volces.com/api/plan", "ark-plan-key")
	if pfCode != http.StatusOK || pfErr != "" || len(planFbModels) != 2 || len(gotModelsPaths) != 2 || gotModelsPaths[0] != "/api/plan/v3/models" || gotModelsPaths[1] != "/api/v3/models" {
		t.Fatalf("Agent Plan 404 fallback failed: code=%d err=%s paths=%+v", pfCode, pfErr, gotModelsPaths)
	}

	// 2. stream_options.include_usage=false must suppress the trailing usage chunk in /v1/chat/completions SSE.
	handler := srv.Routes()
	wFalse := httptest.NewRecorder()
	reqFalse := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(`{
		"model":"doubao-seed-2-0-pro-260215",
		"stream":true,
		"stream_options":{"include_usage":false},
		"messages":[{"role":"user","content":"hi"}]
	}`))
	reqFalse.RemoteAddr = "127.0.0.1:54321"
	handler.ServeHTTP(wFalse, reqFalse)
	if wFalse.Code != http.StatusOK {
		t.Fatalf("chat stream failed: %d %s", wFalse.Code, wFalse.Body.String())
	}
	if strings.Contains(wFalse.Body.String(), `"usage":`) {
		t.Fatalf("expected usage chunk omitted when stream_options.include_usage=false, got:\n%s", wFalse.Body.String())
	}
}

func TestGeminiInboundScopedUnnamedFunctionCallsAndThoughtPreservation(t *testing.T) {
	in := geminiInboundRequest{
		Contents: []geminiInboundContent{
			{Role: "user", Parts: []geminiInboundPart{{Text: "turn 1"}}},
			// Truncated turn 1 unnamed functionCall with no functionResponse
			{Role: "model", Parts: []geminiInboundPart{
				{Thought: true, Text: "turn 1 reasoning"},
				{FunctionCall: &geminiInboundFunctionCall{Name: "run_cmd", Args: map[string]interface{}{"cmd": "ls"}}},
			}},
			{Role: "user", Parts: []geminiInboundPart{{Text: "turn 2"}}},
			{Role: "model", Parts: []geminiInboundPart{
				{Thought: true, Text: "turn 2 reasoning"},
				{FunctionCall: &geminiInboundFunctionCall{Name: "run_cmd", Args: map[string]interface{}{"cmd": "pwd"}}},
			}},
			{Role: "user", Parts: []geminiInboundPart{
				{FunctionResponse: &geminiInboundFunctionResponse{Name: "run_cmd", Response: map[string]interface{}{"result": "/app"}}},
			}},
		},
	}

	codexReq := convertGeminiToCodexRequest(in, "deepseek-v4", "deepseek-v4")
	var secondAssistantCallID, toolRespCallID, secondReasoning string
	assistantIdx := 0
	for _, m := range codexReq.Messages {
		if m.Role == "assistant" {
			assistantIdx++
			if assistantIdx == 2 && len(m.ToolCalls) == 1 {
				secondAssistantCallID = m.ToolCalls[0].ID
				secondReasoning = m.ReasoningContent
			}
		}
		if m.Role == "tool" {
			toolRespCallID = m.ToolCallID
		}
	}
	if secondAssistantCallID == "" || toolRespCallID != secondAssistantCallID {
		t.Fatalf("expected turn 2 functionResponse paired to turn 2 functionCall (%q), got %q", secondAssistantCallID, toolRespCallID)
	}
	if secondReasoning != "turn 2 reasoning" {
		t.Fatalf("expected inbound Gemini thought text preserved in ReasoningContent, got %q", secondReasoning)
	}
}
