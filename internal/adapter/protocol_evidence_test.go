package adapter

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/open-free-llm-api/lapwing/internal/config"
	"github.com/open-free-llm-api/lapwing/internal/model"
)

func TestGeminiMultimodalFunctionResponseModernVs25AndOrphanMedia(t *testing.T) {
	rememberGeminiCallWithOrigin("call_shot_1", model.GeminiPart{
		ThoughtSignature: "sig_a",
		FunctionCall:     &model.GeminiFunctionCall{ID: "g_1", Name: "take_screenshot"},
	}, "studio", "gemini-4-carbon")
	rememberGeminiCallWithOrigin("call_log_2", model.GeminiPart{
		ThoughtSignature: "sig_b",
		FunctionCall:     &model.GeminiFunctionCall{ID: "g_2", Name: "read_logs"},
	}, "studio", "gemini-4-carbon")

	rawPDFB64 := base64.StdEncoding.EncodeToString([]byte("%PDF-1.5\n%test\n"))
	req := model.CodexRequest{
		Messages: []model.ChatMessage{
			{Role: "system", Content: "Top system rule"},
			{
				Role:    "user",
				Content: "Inspect attachment",
				Parts: []map[string]interface{}{
					{"type": "text", "text": "Inspect attachment"},
					{"type": "file", "file": map[string]interface{}{"filename": "manual.pdf", "file_data": rawPDFB64}},
				},
			},
			// Unpaired historical tool call from another provider: media must still survive degradation.
			{
				Role:       "tool",
				ToolCallID: "orphan_foreign_call",
				Content:    "old screenshot",
				Parts: []map[string]interface{}{
					{"type": "image_url", "image_url": map[string]interface{}{"url": "data:image/jpg;base64,iVBORw0K\nGgo="}},
				},
			},
			{
				Role: "assistant",
				ToolCalls: []model.OpenAIToolCall{
					{ID: "call_shot_1", Type: "function", Function: model.OpenAIFunctionCallDesc{Name: "take_screenshot", Arguments: `{}`}},
					{ID: "call_log_2", Type: "function", Function: model.OpenAIFunctionCallDesc{Name: "read_logs", Arguments: `{}`}},
				},
			},
			{Role: "developer", Content: "Mid-turn environment update"},
			{
				Role:       "tool",
				ToolCallID: "call_shot_1",
				Content:    "captured",
				Parts: []map[string]interface{}{
					{"type": "image_url", "image_url": map[string]interface{}{"url": "data:image/png;base64,iVBORw0KGgo="}},
				},
			},
			{Role: "developer", Content: "Between-tool-results reminder"},
			{
				Role:       "tool",
				ToolCallID: "call_log_2",
				Content:    "all green",
			},
		},
	}

	// 1. Gemini 4 / Gemini 3+ spec: media nests inside functionResponse.parts, preserving 1:1 FunctionCall == FunctionResponse parts.
	gModern, _ := BuildGeminiRequestForProvider(req, "gemini-4-carbon", false, "studio")
	if gModern.SystemInstruction == nil || len(gModern.SystemInstruction.Parts) != 1 || gModern.SystemInstruction.Parts[0].Text != "Top system rule" {
		t.Fatalf("expected only leading system message in SystemInstruction, got %+v", gModern.SystemInstruction)
	}
	// Verify raw base64 PDF became inlineData (not invalid fileData.fileUri) and orphan tool media survived.
	rawModernJSON, _ := json.Marshal(gModern)
	if strings.Contains(string(rawModernJSON), `"fileUri":"JVBERi`) {
		t.Fatalf("raw base64 PDF leaked into fileData.fileUri: %s", string(rawModernJSON))
	}
	if !strings.Contains(string(rawModernJSON), `"mimeType":"image/jpeg"`) {
		t.Fatalf("expected orphan tool image normalized from image/jpg to image/jpeg and preserved: %s", string(rawModernJSON))
	}

	var frTurn *model.GeminiContent
	for i := range gModern.Contents {
		if hasFunctionResponsePart(gModern.Contents[i].Parts) {
			frTurn = &gModern.Contents[i]
			break
		}
	}
	if frTurn == nil || len(frTurn.Parts) != 2 {
		t.Fatalf("expected single merged user turn with exactly 2 FunctionResponse parts matching 2 FunctionCalls, got %+v", frTurn)
	}
	if len(frTurn.Parts[0].FunctionResponse.Parts) != 1 || frTurn.Parts[0].FunctionResponse.Parts[0].InlineData["data"] != "iVBORw0KGgo=" {
		t.Fatalf("expected Gemini 3+/4 tool image nested inside functionResponse.parts, got %+v", frTurn.Parts[0].FunctionResponse)
	}

	// 2. Gemini 2.5 spec: functionResponse.parts is unsupported and sibling media inside functionResponse turn causes HTTP 400;
	// media must be emitted in a separate immediately-following user turn after the 2 pure FunctionResponse parts.
	rememberGeminiCallWithOrigin("call_shot_1", model.GeminiPart{
		ThoughtSignature: "sig_25_a",
		FunctionCall:     &model.GeminiFunctionCall{ID: "g_1", Name: "take_screenshot"},
	}, "gcp", "gemini-2.5-pro")
	rememberGeminiCallWithOrigin("call_log_2", model.GeminiPart{
		ThoughtSignature: "sig_25_b",
		FunctionCall:     &model.GeminiFunctionCall{ID: "g_2", Name: "read_logs"},
	}, "gcp", "gemini-2.5-pro")

	g25, _ := BuildGeminiRequestForProvider(req, "gemini-2.5-pro", true, "gcp")
	frIdx := -1
	for i := range g25.Contents {
		if hasFunctionResponsePart(g25.Contents[i].Parts) {
			frIdx = i
			break
		}
	}
	if frIdx < 0 {
		t.Fatalf("expected FunctionResponse turn on Gemini 2.5: %+v", g25.Contents)
	}
	if len(g25.Contents[frIdx].Parts) != 2 {
		t.Fatalf("Gemini 2.5 FunctionResponse turn must have strictly 2 FunctionResponse parts (no sibling inlineData), got %+v", g25.Contents[frIdx].Parts)
	}
	for _, p := range g25.Contents[frIdx].Parts {
		if p.FunctionResponse == nil || len(p.FunctionResponse.Parts) != 0 {
			t.Fatalf("Gemini 2.5 must not emit nested functionResponse.parts: %+v", p)
		}
	}
	if frIdx+1 >= len(g25.Contents) || g25.Contents[frIdx+1].Role != "user" {
		t.Fatalf("expected follow-up user turn carrying deferred tool media on Gemini 2.5, got %+v", g25.Contents)
	}
	foundDeferredImg := false
	for _, p := range g25.Contents[frIdx+1].Parts {
		if p.InlineData["data"] == "iVBORw0KGgo=" {
			foundDeferredImg = true
		}
	}
	if !foundDeferredImg {
		t.Fatalf("expected deferred tool image in follow-up user turn on Gemini 2.5, got %+v", g25.Contents[frIdx+1].Parts)
	}
}

func TestOpenAIChatVsDeepSeekVisionAndVolcengineArkSpecs(t *testing.T) {
	temp := 0.4
	topP := 0.85
	baseMessages := []model.ChatMessage{
		{Role: "developer", Content: "Follow workspace instructions"},
		{Role: "user", Content: "Run both tools"},
		{
			Role: "assistant",
			ToolCalls: []model.OpenAIToolCall{
				{ID: "c_img", Type: "function", Function: model.OpenAIFunctionCallDesc{Name: "capture", Arguments: `{}`}},
				{ID: "c_txt", Type: "function", Function: model.OpenAIFunctionCallDesc{Name: "status", Arguments: `{}`}},
			},
		},
		{
			Role:       "tool",
			ToolCallID: "c_img",
			Content:    "screen ok",
			Parts: []map[string]interface{}{
				{"type": "image_url", "image_url": map[string]interface{}{"url": "data:image/png;base64,iVBORw0KGgo="}},
			},
		},
		{
			Role:       "tool",
			ToolCallID: "c_txt",
			Content:    "healthy",
		},
	}

	// 1. OpenAI GPT-6 reasoning model (https://developers.openai.com/api/reference/resources/chat/subresources/completions/methods/create/):
	// - Uses max_completion_tokens, strips temperature/top_p while reasoning_effort != "none"
	// - Keeps both role="tool" messages pure string immediately after assistant, then appends synthetic user turn with image_url.
	oaiPayload, _ := buildOpenAIChatPayloadWithTarget("openai", "https://api.openai.com/v1", "gpt-6-luna", model.CodexRequest{
		MaxTokens:       2048,
		Temperature:     &temp,
		TopP:            &topP,
		ReasoningEffort: "xhigh",
		Messages:        baseMessages,
		Tools: []model.OpenAITool{
			{Type: "function", Function: model.OpenAIFunction{Name: "capture"}},
			{Type: "function", Function: model.OpenAIFunction{Name: "status"}},
		},
	}, false)

	if oaiPayload["max_completion_tokens"] != 2048 || oaiPayload["max_tokens"] != nil {
		t.Fatalf("gpt-6-luna must use max_completion_tokens, got %+v", oaiPayload)
	}
	if oaiPayload["reasoning_effort"] != "xhigh" {
		t.Fatalf("gpt-6-luna expected reasoning_effort=xhigh, got %v", oaiPayload["reasoning_effort"])
	}
	if _, hasTemp := oaiPayload["temperature"]; hasTemp {
		t.Fatalf("gpt-6-luna with active reasoning must omit temperature: %+v", oaiPayload)
	}
	if _, hasTopP := oaiPayload["top_p"]; hasTopP {
		t.Fatalf("gpt-6-luna with active reasoning must omit top_p: %+v", oaiPayload)
	}
	oaiJSON, _ := json.Marshal(oaiPayload)
	var oaiWire struct {
		Messages []struct {
			Role    string          `json:"role"`
			Content json.RawMessage `json:"content"`
		} `json:"messages"`
	}
	_ = json.Unmarshal(oaiJSON, &oaiWire)
	if len(oaiWire.Messages) != 6 {
		t.Fatalf("expected 6 messages (developer, user, assistant, tool1, tool2, synthetic user media), got %d: %s", len(oaiWire.Messages), string(oaiJSON))
	}
	if oaiWire.Messages[0].Role != "developer" {
		t.Fatalf("official api.openai.com should preserve developer role, got %q", oaiWire.Messages[0].Role)
	}
	if oaiWire.Messages[3].Role != "tool" || oaiWire.Messages[4].Role != "tool" || strings.Contains(string(oaiWire.Messages[3].Content), "image_url") {
		t.Fatalf("OpenAI role=tool messages must stay pure text and contiguous: %s", string(oaiJSON))
	}
	if oaiWire.Messages[5].Role != "user" || !strings.Contains(string(oaiWire.Messages[5].Content), `"image_url"`) {
		t.Fatalf("expected trailing synthetic user message carrying deferred tool image: %s", string(oaiWire.Messages[5].Content))
	}

	// 2. DeepSeek Official V4.1-Flash (https://api-docs.deepseek.com/guides/vision/ & create-chat-completion):
	// - Rewrites developer -> system
	// - Maps MaxCompletionTokens -> max_tokens
	// - Keeps image_url natively inside role="tool" on deepseek-flash
	// - Disables thinking when tool_choice="required" to avoid HTTP 400.
	dsPayload, _ := buildOpenAIChatPayloadWithTarget("deepseek", "https://api.deepseek.com", "deepseek-flash", model.CodexRequest{
		MaxCompletionTokens: 4096,
		ReasoningEffort:     "medium",
		ToolChoice:          json.RawMessage(`"required"`),
		Messages:            baseMessages,
		Tools: []model.OpenAITool{
			{Type: "function", Function: model.OpenAIFunction{Name: "capture"}},
			{Type: "function", Function: model.OpenAIFunction{Name: "status"}},
		},
	}, false)

	if dsPayload["max_tokens"] != 4096 || dsPayload["max_completion_tokens"] != nil {
		t.Fatalf("official DeepSeek API expected max_tokens=4096, got %+v", dsPayload)
	}
	thMap, _ := dsPayload["thinking"].(map[string]interface{})
	if thMap["type"] != "disabled" || dsPayload["reasoning_effort"] != nil {
		t.Fatalf("DeepSeek forced tool_choice=required must set thinking.type=disabled and omit reasoning_effort: %+v", dsPayload)
	}
	dsJSON, _ := json.Marshal(dsPayload)
	var dsWire struct {
		Messages []struct {
			Role    string          `json:"role"`
			Content json.RawMessage `json:"content"`
		} `json:"messages"`
	}
	_ = json.Unmarshal(dsJSON, &dsWire)
	if len(dsWire.Messages) != 5 {
		t.Fatalf("DeepSeek deepseek-flash must keep tool image inline without synthetic user message (5 msgs), got %d: %s", len(dsWire.Messages), string(dsJSON))
	}
	if dsWire.Messages[0].Role != "system" {
		t.Fatalf("DeepSeek API must rewrite unsupported developer role to system, got %q", dsWire.Messages[0].Role)
	}
	if !strings.Contains(string(dsWire.Messages[3].Content), `"image_url"`) {
		t.Fatalf("DeepSeek deepseek-flash must retain native image_url inside role=tool: %s", string(dsWire.Messages[3].Content))
	}
	if cnt := strings.Count(string(dsWire.Messages[3].Content), "screen ok"); cnt != 1 {
		t.Fatalf("DeepSeek deepseek-flash role=tool must emit text block once, got %d in %s", cnt, string(dsWire.Messages[3].Content))
	}

	// Vendor-prefixed OpenAI reasoning models (e.g. openai/o3 on OpenRouter) must also omit unsupported stop sequences.
	orO3, _ := buildOpenAIChatPayloadWithTarget("openrouter", "https://openrouter.ai/api/v1", "openai/o3", model.CodexRequest{
		StopSequences: []string{"END"},
		Messages:      []model.ChatMessage{{Role: "user", Content: "solve"}},
	}, false)
	if _, hasStop := orO3["stop"]; hasStop {
		t.Fatalf("vendor-prefixed openai/o3 must omit unsupported stop parameter: %+v", orO3)
	}

	// 3. Volcengine Ark Doubao-Seed & Kimi-K3 (https://ark.volcengine.com/region:cn-beijing/docs/chat-api & deep-thinking):
	arkNone, _ := buildOpenAIChatPayloadWithTarget("ark", "https://ark.cn-beijing.volces.com/api/v3", "doubao-seed-2-0-pro-260215", model.CodexRequest{
		ReasoningEffort: "none",
		StopSequences:   []string{"S1", "S2", "S3", "S4", "S5"},
		Messages:        []model.ChatMessage{{Role: "developer", Content: "sys"}, {Role: "user", Content: "hi"}},
	}, false)
	arkTh, _ := arkNone["thinking"].(map[string]interface{})
	if arkTh["type"] != "disabled" || arkNone["reasoning_effort"] != nil {
		t.Fatalf("Doubao-Seed effort=none must emit thinking.type=disabled and omit invalid reasoning_effort=none: %+v", arkNone)
	}
	if stops, ok := arkNone["stop"].([]string); !ok || len(stops) != 4 {
		t.Fatalf("expected stop sequences capped at 4 on Ark Doubao-Seed when thinking disabled, got %+v", arkNone["stop"])
	}

	arkKimi, _ := buildOpenAIChatPayloadWithTarget("ark", "https://ark.cn-beijing.volces.com/api/v3", "kimi-k3-1-pro-260301", model.CodexRequest{
		Temperature: &temp,
		Messages:    []model.ChatMessage{{Role: "user", Content: "hi"}},
	}, false)
	if _, hasTemp := arkKimi["temperature"]; hasTemp {
		t.Fatalf("Ark kimi-k3-1-pro must omit temperature != 1.0 to avoid HTTP 400: %+v", arkKimi)
	}
}

func TestOpenAICompatibleStreamParallelZeroIndexToolsAndArrayContent(t *testing.T) {
	sse := strings.Join([]string{
		`data: {"choices":[{"delta":{"content":[{"type":"thinking","thinking":"step 1"},{"type":"text","text":"Checking both files."}]}}]}`,
		`data: {"choices":[{"delta":{"tool_calls":[{"index":0,"id":"call_a","type":"function","function":{"name":"read_file","arguments":"{\"path\":\"a.go\"}"}}]}}]}`,
		`data: {"choices":[{"delta":{"tool_calls":[{"index":0,"id":"call_b","type":"function","function":{"name":"read_file","arguments":"{\"path\":\"b.go\"}"}}]}}]}`,
		`data: {"choices":[{"delta":{},"finish_reason":"tool_use"}]}`,
		`data: [DONE]`,
		"",
	}, "\n\n")

	client := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		h := make(http.Header)
		h.Set("Content-Type", "text/event-stream")
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(sse)), Header: h}, nil
	})}

	adp := &OpenAICompatibleAdapter{}
	res, err := adp.ExecuteStream(context.Background(), client, config.ProviderConfig{
		Name:    "proxy",
		Type:    "openai_compatible",
		BaseURL: "https://proxy.example/v1",
		APIKey:  "sk-test",
	}, "qwen3-coder", model.CodexRequest{
		Messages: []model.ChatMessage{{Role: "user", Content: "read a and b"}},
	}, nil)
	if err != nil {
		t.Fatalf("ExecuteStream failed: %v", err)
	}
	if res.Text != "Checking both files." || res.ReasoningText != "step 1" {
		t.Fatalf("unexpected array delta parse: text=%q reasoning=%q", res.Text, res.ReasoningText)
	}
	if res.FinishReason != "tool_calls" {
		t.Fatalf("expected finish_reason=tool_use normalized to tool_calls, got %q", res.FinishReason)
	}
	if len(res.ToolCalls) != 2 || res.ToolCalls[0].ID != "call_a" || res.ToolCalls[1].ID != "call_b" {
		t.Fatalf("expected 2 distinct tool calls even when upstream sent index=0 for both, got %+v", res.ToolCalls)
	}
	if res.ToolCalls[0].Function.Arguments != `{"path":"a.go"}` || res.ToolCalls[1].Function.Arguments != `{"path":"b.go"}` {
		t.Fatalf("tool call arguments collided: %+v", res.ToolCalls)
	}
}

func TestResponsesURLVolcengineArkAndInputNormalization(t *testing.T) {
	if got := resolveResponsesURL("https://ark.cn-beijing.volces.com/api/v3"); got != "https://ark.cn-beijing.volces.com/api/v3/responses" {
		t.Fatalf("Volcengine Ark v3 URL resolved to %q, want .../api/v3/responses", got)
	}
	if got := resolveResponsesURL("https://ark.cn-beijing.volces.com/api/coding/v3"); got != "https://ark.cn-beijing.volces.com/api/coding/v3/responses" {
		t.Fatalf("Volcengine Ark coding v3 URL resolved to %q", got)
	}
	if got := resolveResponsesURL("https://ark.ap-southeast.bytepluses.com/api/v3/"); got != "https://ark.ap-southeast.bytepluses.com/api/v3/responses" {
		t.Fatalf("BytePlus Ark v3 URL resolved to %q", got)
	}

	rawPDF := base64.StdEncoding.EncodeToString([]byte("%PDF-1.4\n%ark\n"))
	rawCSV := base64.StdEncoding.EncodeToString([]byte("col1,col2\n1,2\n"))
	req := model.CodexRequest{
		ReasoningEffort: "xhigh",
		Input: json.RawMessage(`[
			{"id":"msg_1","status":"completed","role":"developer","content":"ark rule"},
			{"id":"rs_1","type":"reasoning","summary":[{"type":"summary_text","text":"unencrypted"}]},
			{"role":"user","content":[
				{"type":"input_file","filename":"table.csv","file_data":"data:text/csv;base64,` + rawCSV + `"},
				{"type":"file","file":{"file_data":"` + rawPDF + `"}},
				{"type":"input_image","file_id":"file-vision-123","detail":"high"},
				{"type":"input_audio","input_audio":{"data":"UklGRg==","format":"wav"}}
			]},
			{"id":"msg_2","status":"completed","role":"assistant","content":[{"type":"output_text","text":"prev reply"}]}
		]`),
	}
	payload := buildOpenAIResponsesPayloadWithBaseURL("https://ark.cn-beijing.volces.com/api/v3", "doubao-seed-2-0-pro-260215", req, true)
	th, _ := payload["thinking"].(map[string]interface{})
	rMap, _ := payload["reasoning"].(map[string]interface{})
	if th["type"] != "enabled" || rMap["effort"] != "high" {
		t.Fatalf("expected Ark Doubao-Seed Responses thinking=enabled & reasoning.effort=high, got thinking=%+v reasoning=%+v", th, rMap)
	}

	rawBytes, _ := json.Marshal(payload["input"])
	rawStr := string(rawBytes)
	if strings.Contains(rawStr, `"role":"developer"`) {
		t.Fatalf("expected developer role mapped to system on Ark Responses: %s", rawStr)
	}
	if strings.Contains(rawStr, `"input_audio"`) {
		t.Fatalf("expected unsupported input_audio degraded to input_text on Responses API: %s", rawStr)
	}
	if !strings.Contains(rawStr, `[File: table.csv]`) {
		t.Fatalf("expected CSV file inlined as input_text: %s", rawStr)
	}
	if !strings.Contains(rawStr, `"filename":"document.pdf"`) || !strings.Contains(rawStr, `"file_data":"data:application/pdf;base64,`) {
		t.Fatalf("expected raw base64 PDF normalized with mandatory filename and data: URI prefix: %s", rawStr)
	}
	if !strings.Contains(rawStr, `"type":"output_text"`) {
		t.Fatalf("assistant history content in Responses API must retain output_text: %s", rawStr)
	}
	if !strings.Contains(rawStr, `"file_id":"file-vision-123"`) || !strings.Contains(rawStr, `"detail":"high"`) {
		t.Fatalf("Responses API input_image with file_id + detail must be preserved: %s", rawStr)
	}
}

func TestAnthropicOutboundPlainTextDocDeepSeekEffortAndBetaFiltering(t *testing.T) {
	rawTxt := base64.StdEncoding.EncodeToString([]byte("package main\nfunc main() {}\n"))
	rawPDF := base64.StdEncoding.EncodeToString([]byte("%PDF-1.4\n"))

	req := model.CodexRequest{
		ReasoningEffort: "max",
		ResponseFormat:  json.RawMessage(`{"type":"json_schema","json_schema":{"name":"out","schema":{"type":"object","properties":{"ok":{"type":"boolean"}}}}}`),
		Tools: []model.OpenAITool{
			{Type: "function", Function: model.OpenAIFunction{Name: "mcp/read.file"}},
		},
		Messages: []model.ChatMessage{
			{
				Role: "user",
				Parts: []map[string]interface{}{
					{"type": "redacted_thinking", "data": "opaque"},
					{"type": "file", "file": map[string]interface{}{"filename": "main.go", "file_data": "data:text/plain;base64," + rawTxt}},
					{"type": "file", "file": map[string]interface{}{"filename": "doc.pdf", "file_data": "data:application/pdf;base64," + rawPDF}},
					{"type": "image_url", "image_url": map[string]interface{}{"url": "data:image/jpg;base64,iVBORw0K\nGgo="}},
				},
			},
			{
				Role: "assistant",
				Parts: []map[string]interface{}{
					{"type": "thinking", "thinking": "checking", "signature": "sig_1"},
				},
				ToolCalls: []model.OpenAIToolCall{
					{ID: "functions.read:0", Type: "function", Function: model.OpenAIFunctionCallDesc{Name: "mcp/read.file", Arguments: `{}`}},
				},
			},
			{
				Role:       "tool",
				ToolCallID: "functions.read:0",
				Content:    "ok",
			},
		},
	}

	// 1. Official Anthropic: PlainTextSource for main.go, Base64PDFSource for doc.pdf, image/jpeg, output_config.format, sanitized tool ID/name.
	offPayload, nameMap := buildAnthropicUpstreamPayloadWithOptions("https://api.anthropic.com", "claude-opus-4-6", req, false)
	if nameMap["mcp_read_file"] != "mcp/read.file" {
		t.Fatalf("expected sanitized tool name reverse map, got %+v", nameMap)
	}
	offJSONBytes, _ := json.Marshal(offPayload)
	offJSON := string(offJSONBytes)
	if !strings.Contains(offJSON, `"type":"text","media_type":"text/plain"`) && !strings.Contains(offJSON, `"media_type":"text/plain","type":"text"`) {
		t.Fatalf("expected PlainTextSource document block for UTF-8 code file on Anthropic: %s", offJSON)
	}
	if !strings.Contains(offJSON, `"media_type":"application/pdf"`) {
		t.Fatalf("expected Base64PDFSource document block for PDF on official Anthropic: %s", offJSON)
	}
	if !strings.Contains(offJSON, `"media_type":"image/jpeg"`) {
		t.Fatalf("expected image/jpg normalized to image/jpeg on Anthropic: %s", offJSON)
	}
	if !strings.Contains(offJSON, `"id":"functions_read_0"`) || !strings.Contains(offJSON, `"tool_use_id":"functions_read_0"`) {
		t.Fatalf("expected tool_use.id and tool_use_id sanitized to ^[a-zA-Z0-9_-]+$: %s", offJSON)
	}
	if !strings.Contains(offJSON, `"output_config":{"format":{"schema":`) {
		t.Fatalf("expected ResponseFormat json_schema bridged to Anthropic output_config.format: %s", offJSON)
	}

	// 2. DeepSeek /anthropic (https://api-docs.deepseek.com/guides/anthropic_api/):
	// - Strips redacted_thinking
	// - Emits thinking: {"type":"enabled"} without budget_tokens + output_config: {"effort":"max"}
	// - Degrades base64 PDF (unsupported on DeepSeek /anthropic) while keeping PlainTextSource
	// - Strips images on text-only deepseek-v4-pro
	reqDS := req
	reqDS.OutputConfig = json.RawMessage(`{"effort":"max","format":{"type":"json_schema","schema":{"type":"object"}}}`)
	dsPayload, _ := buildAnthropicUpstreamPayloadWithOptions("https://api.deepseek.com/anthropic", "deepseek-v4-pro", reqDS, false)
	dsJSONBytes, _ := json.Marshal(dsPayload)
	dsJSON := string(dsJSONBytes)
	if strings.Contains(dsJSON, "redacted_thinking") {
		t.Fatalf("DeepSeek /anthropic must strip unsupported redacted_thinking: %s", dsJSON)
	}
	if strings.Contains(dsJSON, "budget_tokens") || !strings.Contains(dsJSON, `"output_config":{"effort":"max"}`) {
		t.Fatalf("DeepSeek /anthropic must omit ignored budget_tokens and set output_config.effort=max: %s", dsJSON)
	}
	if strings.Contains(dsJSON, `"media_type":"application/pdf"`) {
		t.Fatalf("DeepSeek /anthropic rejects base64 PDF document blocks with 400; expected graceful text fallback: %s", dsJSON)
	}
	if strings.Contains(dsJSON, `"type":"image"`) {
		t.Fatalf("text-only deepseek-v4-pro must not receive image content blocks: %s", dsJSON)
	}

	// Verify anthropic-beta filtering for DeepSeek vs Volcengine vs official Anthropic
	ctx := WithForwardHeaders(context.Background(), ForwardHeaders{
		AnthropicBeta: "claude-code-20250219,files-api-2025-04-14,interleaved-thinking-2025-05-14",
	})
	dsHTTPReq, _ := http.NewRequest("POST", "https://api.deepseek.com/anthropic/v1/messages", nil)
	applyForwardAnthropicBeta(ctx, dsHTTPReq)
	if got := dsHTTPReq.Header.Get("anthropic-beta"); got != "files-api-2025-04-14" {
		t.Fatalf("DeepSeek anthropic-beta = %q, want only files-api-2025-04-14", got)
	}
	arkHTTPReq, _ := http.NewRequest("POST", "https://ark.cn-beijing.volces.com/api/compatible/v1/messages", nil)
	applyForwardAnthropicBeta(ctx, arkHTTPReq)
	if got := arkHTTPReq.Header.Get("anthropic-beta"); got != "" {
		t.Fatalf("Volcengine Ark anthropic-beta = %q, want empty", got)
	}
}

func TestDownloadURLAsInlineDataUTF8TextVsMislabeledBinaryPNG(t *testing.T) {
	prev := mediaHTTPClient.Load()
	t.Cleanup(func() { SetMediaHTTPClient(prev) })

	pngBytes := []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n', 0x00, 0x00, 0x00, 0x0d, 'I', 'H', 'D', 'R', 0xff, 0xfe}
	SetMediaHTTPClient(&http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		h := make(http.Header)
		switch r.URL.Path {
		case "/notes.md":
			h.Set("Content-Type", "text/markdown; charset=utf-8")
			return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader("# Spec\nValid UTF-8\n")), Header: h}, nil
		case "/mislabeled.bin":
			// Misconfigured CDN serving raw binary PNG bytes with Content-Type: text/plain.
			h.Set("Content-Type", "text/plain")
			return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(string(pngBytes))), Header: h}, nil
		default:
			return &http.Response{StatusCode: http.StatusNotFound, Body: io.NopCloser(strings.NewReader("404")), Header: h}, nil
		}
	})})

	txtPart := downloadURLAsInlineData("https://93.184.216.34/notes.md")
	if txtPart == nil || len(txtPart.InlineData) != 0 || !strings.Contains(txtPart.Text, "[File: /notes.md]") || !strings.Contains(txtPart.Text, "Valid UTF-8") {
		t.Fatalf("expected valid UTF-8 text attachment inlined into Part.Text, got %+v", txtPart)
	}

	binPart := downloadURLAsInlineData("https://93.184.216.34/mislabeled.bin")
	if binPart == nil || binPart.Text != "" || binPart.InlineData["mimeType"] != "image/png" || binPart.InlineData["data"] != base64.StdEncoding.EncodeToString(pngBytes) {
		t.Fatalf("expected binary PNG mislabeled as text/plain to fall back to image/png inlineData, got %+v", binPart)
	}
}
