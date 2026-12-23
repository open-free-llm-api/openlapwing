package adapter

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/open-free-llm-api/lapwing/internal/config"
	"github.com/open-free-llm-api/lapwing/internal/model"
)

func TestGeminiReusedCallIDMultiTurnPairing(t *testing.T) {
	rememberGeminiCallWithOrigin("call_dup_0", model.GeminiPart{
		ThoughtSignature: "sig_valid",
		FunctionCall:     &model.GeminiFunctionCall{ID: "g_0", Name: "run_cmd"},
	}, "gcp", "gemini-4-carbon")

	req := model.CodexRequest{
		Model: "gemini-4-carbon",
		Messages: []model.ChatMessage{
			{Role: "user", Content: "step 1"},
			{Role: "assistant", ToolCalls: []model.OpenAIToolCall{{ID: "call_dup_0", Type: "function", Function: model.OpenAIFunctionCallDesc{Name: "run_cmd", Arguments: `{"cmd":"ls"}`}}}},
			{Role: "tool", ToolCallID: "call_dup_0", Content: "file1.go"},
			{Role: "user", Content: "step 2"},
			{Role: "assistant", ToolCalls: []model.OpenAIToolCall{{ID: "call_dup_0", Type: "function", Function: model.OpenAIFunctionCallDesc{Name: "run_cmd", Arguments: `{"cmd":"pwd"}`}}}},
			{Role: "tool", ToolCallID: "call_dup_0", Content: "/workspace"},
		},
	}

	g, _ := BuildGeminiRequestForProvider(req, "gemini-4-carbon", true, "gcp")
	fcCount := 0
	frCount := 0
	for i, c := range g.Contents {
		hasFC := false
		for _, p := range c.Parts {
			if p.FunctionCall != nil {
				fcCount++
				hasFC = true
			}
			if p.FunctionResponse != nil {
				frCount++
			}
		}
		if hasFC {
			if i+1 >= len(g.Contents) || g.Contents[i+1].Role != "user" {
				t.Fatalf("FunctionCall turn at %d not followed by user turn: %+v", i, g.Contents)
			}
			nextHasFR := false
			for _, np := range g.Contents[i+1].Parts {
				if np.FunctionResponse != nil {
					nextHasFR = true
					break
				}
			}
			if !nextHasFR {
				t.Fatalf("dangling FunctionCall at turn %d without FunctionResponse in turn %d: %+v", i, i+1, g.Contents)
			}
		}
	}
	if fcCount != 2 || frCount != 2 {
		t.Fatalf("expected 2 paired FunctionCall and 2 FunctionResponse, got fc=%d fr=%d: %+v", fcCount, frCount, g.Contents)
	}
}

func TestGeminiToolNameCollisionDisambiguation(t *testing.T) {
	req := model.CodexRequest{
		Messages:   []model.ChatMessage{{Role: "user", Content: "read it"}},
		ToolChoice: json.RawMessage(`{"type":"function","function":{"name":"mcp@read_file"}}`),
		Tools: []model.OpenAITool{
			{Type: "function", Function: model.OpenAIFunction{Name: "mcp/read_file", Description: "slash read"}},
			{Type: "function", Function: model.OpenAIFunction{Name: "mcp@read_file", Description: "at read"}},
			{Type: "function", Function: model.OpenAIFunction{Name: "mcp/read_file", Description: "exact duplicate"}},
		},
	}

	g, nameMap := BuildGeminiRequestWithOptions(req, "gemini-4-carbon", false)
	decls := g.Tools[0].FunctionDeclarations
	if len(decls) != 2 {
		t.Fatalf("expected 2 deduplicated declarations, got %d: %+v", len(decls), decls)
	}
	if decls[0].Name == decls[1].Name {
		t.Fatalf("colliding sanitized tool names were not disambiguated: %+v", decls)
	}
	if restoreGeminiFunctionName(decls[0].Name, nameMap) != "mcp/read_file" ||
		restoreGeminiFunctionName(decls[1].Name, nameMap) != "mcp@read_file" {
		t.Fatalf("unexpected reverse name mapping: %+v", nameMap)
	}
	fcCfg := g.ToolConfig["functionCallingConfig"].(map[string]interface{})
	allowed := fcCfg["allowedFunctionNames"].([]string)
	if len(allowed) != 1 || allowed[0] != decls[1].Name {
		t.Fatalf("expected tool_choice allowedFunctionNames=[%s], got %v", decls[1].Name, allowed)
	}
}

func TestCleanGeminiSchemaAllowlistEnumAndTypelessFallback(t *testing.T) {
	raw := map[string]interface{}{
		"type":                "object",
		"markdownDescription": "should be stripped",
		"x-custom-extension":  true,
		"dependencies":        map[string]interface{}{},
		"properties": map[string]interface{}{
			"tags": map[string]interface{}{
				"type":        "array",
				"uniqueItems": true,
				"contains":    map[string]interface{}{"type": "string"},
				"items":       map[string]interface{}{},
			},
			"step": map[string]interface{}{
				"type":       "number",
				"multipleOf": 0.5,
				"enum":       []interface{}{0.5, 1.0},
			},
			"version": map[string]interface{}{
				"const": 2,
			},
			"mode": map[string]interface{}{
				"enum": []interface{}{"fast", "accurate", nil},
			},
			"any_payload": map[string]interface{}{},
			"self_ref": map[string]interface{}{
				"$ref": "#",
			},
		},
	}

	cleaned := cleanGeminiSchema(raw).(map[string]interface{})
	for _, forbidden := range []string{"markdownDescription", "x-custom-extension", "dependencies"} {
		if _, ok := cleaned[forbidden]; ok {
			t.Fatalf("unknown keyword %q leaked into root schema: %+v", forbidden, cleaned)
		}
	}
	props := cleaned["properties"].(map[string]interface{})

	tags := props["tags"].(map[string]interface{})
	if _, hasUnique := tags["uniqueItems"]; hasUnique {
		t.Fatalf("uniqueItems must be stripped: %+v", tags)
	}
	tagItems := tags["items"].(map[string]interface{})
	if tagItems["type"] != "string" {
		t.Fatalf("empty items {} must receive fallback type:string, got: %+v", tagItems)
	}

	step := props["step"].(map[string]interface{})
	if _, hasMult := step["multipleOf"]; hasMult {
		t.Fatalf("multipleOf must be stripped: %+v", step)
	}
	if _, hasEnum := step["enum"]; hasEnum {
		t.Fatalf("numeric enum must be stripped for Gemini string-only enum proto: %+v", step)
	}

	ver := props["version"].(map[string]interface{})
	if ver["type"] != "integer" {
		t.Fatalf("numeric const:2 should infer type:integer, got: %+v", ver)
	}
	if _, hasEnum := ver["enum"]; hasEnum {
		t.Fatalf("numeric const:2 must not produce non-string enum: %+v", ver)
	}

	mode := props["mode"].(map[string]interface{})
	if mode["type"] != "string" || mode["nullable"] != true {
		t.Fatalf("nullable string enum should set type:string and nullable:true, got: %+v", mode)
	}
	modeEnum, ok := mode["enum"].([]string)
	if !ok || len(modeEnum) != 2 {
		t.Fatalf("expected nil stripped from string enum, got: %+v", mode["enum"])
	}

	for _, k := range []string{"any_payload", "self_ref"} {
		sub := props[k].(map[string]interface{})
		if sub["type"] != "string" {
			t.Fatalf("typeless schema %q must get fallback type:string, got: %+v", k, sub)
		}
	}
}

func TestRequestMessagesNullInputDoesNotCreateEmptyUserTurn(t *testing.T) {
	var req model.CodexRequest
	if err := json.Unmarshal([]byte(`{"instructions":"System prompt","input":null}`), &req); err != nil {
		t.Fatal(err)
	}
	msgs := RequestMessages(req)
	if len(msgs) != 1 || msgs[0].Role != "system" {
		t.Fatalf("expected only system message when input is null, got: %+v", msgs)
	}
	if got := ParseInputText(req); got != "Hello" {
		t.Fatalf("expected ParseInputText fallback 'Hello' on null input, got %q", got)
	}
}

func TestOpenAICompatibleToolBeforeTextMergeOpenRouterReasoningAndNonStreamDefaults(t *testing.T) {
	var req model.CodexRequest
	raw := `{
		"model": "deepseek-chat",
		"input": [
			{"type": "input_text", "text": "check"},
			{"type": "input_image", "image_url": "data:image/png;base64,YQ=="},
			{"type": "function_call", "call_id": "c1", "name": "read_file", "arguments": "{\"path\":\"a.go\"}"},
			{"type": "message", "role": "assistant", "content": [{"type": "output_text", "text": "reading file"}]},
			{"type": "function_call_output", "call_id": "c1", "output": "package a"}
		]
	}`
	if err := json.Unmarshal([]byte(raw), &req); err != nil {
		t.Fatal(err)
	}
	payload := buildOpenAIChatPayload("deepseek-chat", req, false)
	msgs := payload["messages"].([]model.ChatMessage)
	if len(msgs) != 3 {
		t.Fatalf("expected 3 messages (merged user, merged assistant, tool), got %d: %+v", len(msgs), msgs)
	}
	if msgs[1].Role != "assistant" || len(msgs[1].ToolCalls) != 1 || msgs[1].Content != "reading file" {
		t.Fatalf("expected tool_call and text merged on assistant turn, got: %+v", msgs[1])
	}
	if msgs[2].Role != "tool" || msgs[2].ToolCallID != "c1" {
		t.Fatalf("expected tool message immediately after assistant tool_calls, got: %+v", msgs[2])
	}

	adp := &OpenAICompatibleAdapter{}
	nonStreamClient := &http.Client{Transport: reviewTransport(func(r *http.Request) (*http.Response, error) {
		body := `{"choices":[{"finish_reason":"function_call","message":{"role":"assistant","content":"","reasoning":"openrouter thought","tool_calls":[{"id":"","type":"","function":{"name":"ping","arguments":""}}]}}]}`
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body)), Header: make(http.Header)}, nil
	})}
	res, err := adp.Execute(context.Background(), nonStreamClient, config.ProviderConfig{Name: "openrouter"}, "anthropic/claude-sonnet-4-5", model.CodexRequest{
		Messages: []model.ChatMessage{{Role: "user", Content: "ping"}},
	})
	if err != nil {
		t.Fatalf("Execute failed: %v", err)
	}
	if res.ReasoningText != "openrouter thought" {
		t.Fatalf("expected OpenRouter reasoning captured, got %q", res.ReasoningText)
	}
	if res.FinishReason != "tool_calls" || len(res.ToolCalls) != 1 || res.ToolCalls[0].ID == "" || res.ToolCalls[0].Type != "function" || res.ToolCalls[0].Function.Arguments != "{}" {
		t.Fatalf("expected normalized non-stream tool_call, got: %+v (finish=%s)", res.ToolCalls, res.FinishReason)
	}
}

func TestOpenAIResponsesSanitizeInputCustomToolChoiceRefusalAndStreamFinishReason(t *testing.T) {
	var req model.CodexRequest
	rawReq := `{
		"model": "gpt-5-codex",
		"input": [
			{"role": "user", "content": "apply patch"},
			{"id": "rs_1760000000_1", "type": "reasoning", "status": "completed", "summary": [{"type": "summary_text", "text": "local synthetic reasoning"}]},
			{"id": "rs_enc_1", "type": "reasoning", "encrypted_content": "enc_blob_xyz", "summary": []},
			{"id": "ctc_call_1", "call_id": "call_1", "type": "custom_tool_call", "status": "completed", "name": "apply_patch", "input": "*** Begin Patch"},
			{"call_id": "call_1", "type": "custom_tool_call_output", "output": "ok"}
		],
		"tools": [{"type": "custom", "name": "apply_patch", "description": "patch"}],
		"tool_choice": {"type": "custom", "name": "apply_patch"}
	}`
	if err := json.Unmarshal([]byte(rawReq), &req); err != nil {
		t.Fatal(err)
	}
	payload := buildOpenAIResponsesPayload("gpt-5-codex", req, false)
	inArr := payload["input"].([]interface{})
	if len(inArr) != 4 {
		t.Fatalf("expected unencrypted synthetic reasoning stripped (leaving 4 items), got %d: %+v", len(inArr), inArr)
	}
	for idx, item := range inArr {
		m := item.(map[string]interface{})
		if _, hasID := m["id"]; hasID {
			t.Fatalf("input[%d] leaked local item id: %+v", idx, m)
		}
	}
	tcSent := payload["tool_choice"].(map[string]interface{})
	if tcSent["type"] != "custom" || tcSent["name"] != "apply_patch" {
		t.Fatalf("expected tool_choice type 'custom' preserved, got: %+v", tcSent)
	}

	adp := &OpenAIResponsesAdapter{}
	refusalClient := &http.Client{Transport: reviewTransport(func(r *http.Request) (*http.Response, error) {
		body := `{"id":"resp_ref","status":"completed","output":[{"type":"message","role":"assistant","content":[{"type":"refusal","refusal":"Cannot assist with that."}]}]}`
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body)), Header: make(http.Header)}, nil
	})}
	refRes, err := adp.Execute(context.Background(), refusalClient, config.ProviderConfig{Name: "oai"}, "gpt-5", req)
	if err != nil {
		t.Fatal(err)
	}
	if refRes.Text != "Cannot assist with that." || refRes.FinishReason != "content_filter" {
		t.Fatalf("expected refusal text and content_filter finishReason, got: %+v", refRes)
	}

	sse := strings.Join([]string{
		`event: response.output_item.added`,
		`data: {"type":"response.output_item.added","item":{"id":"fc_1","call_id":"call_1","type":"function_call","name":"read_file","arguments":""}}`,
		``,
		`event: response.function_call_arguments.delta`,
		`data: {"type":"response.function_call_arguments.delta","item_id":"fc_1","delta":"{\"path\":\"a.go\"}"}`,
		``,
		`event: response.completed`,
		`data: {"type":"response.completed","response":{"status":"completed"}}`,
		``,
	}, "\n")
	streamClient := &http.Client{Transport: reviewTransport(func(r *http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(sse)), Header: make(http.Header)}, nil
	})}
	sRes, err := adp.ExecuteStream(context.Background(), streamClient, config.ProviderConfig{Name: "oai"}, "gpt-5", model.CodexRequest{Input: json.RawMessage(`"hi"`)}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(sRes.ToolCalls) != 1 || sRes.FinishReason != "tool_calls" {
		t.Fatalf("expected FinishReason=tool_calls with 1 tool call, got: %+v", sRes)
	}
}

func TestAnthropicMessagesUpstreamAdapterNonStreamAndStream(t *testing.T) {
	reg := NewRegistry()
	adp, ok := reg["anthropic"]
	if !ok {
		t.Fatal("expected anthropic adapter registered in NewRegistry()")
	}

	var seenHeader http.Header
	var seenPayload map[string]interface{}
	temp := 0.5
	req := model.CodexRequest{
		Instructions:    "Be concise.",
		ReasoningEffort: "low",
		Temperature:     &temp,
		Messages: []model.ChatMessage{
			{Role: "user", Content: "check weather"},
			{
				Role: "assistant",
				Parts: []map[string]interface{}{
					{"type": "thinking", "thinking": "let me check weather", "signature": "sig_ant_123"},
				},
				ToolCalls: []model.OpenAIToolCall{{ID: "toolu_1", Type: "function", Function: model.OpenAIFunctionCallDesc{Name: "get_weather", Arguments: `{"city":"Beijing"}`}}},
			},
			{Role: "tool", ToolCallID: "toolu_1", Content: "Sunny"},
		},
		Tools: []model.OpenAITool{
			{Type: "function", Function: model.OpenAIFunction{Name: "get_weather", Description: "weather"}},
		},
	}

	nonStreamClient := &http.Client{Transport: reviewTransport(func(r *http.Request) (*http.Response, error) {
		seenHeader = r.Header.Clone()
		b, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(b, &seenPayload)
		resp := `{
			"id":"msg_1",
			"type":"message",
			"role":"assistant",
			"stop_reason":"end_turn",
			"content":[{"type":"thinking","thinking":"analyzing"},{"type":"text","text":"Beijing is sunny."}],
			"usage":{"input_tokens":50,"cache_read_input_tokens":200,"cache_creation_input_tokens":30,"output_tokens":12}
		}`
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(resp)), Header: make(http.Header)}, nil
	})}

	res, err := adp.Execute(context.Background(), nonStreamClient, config.ProviderConfig{Name: "anth", Type: "anthropic", APIKey: "sk-ant-test"}, "claude-sonnet-4-5", req)
	if err != nil {
		t.Fatalf("Anthropic Execute failed: %v", err)
	}
	if seenHeader.Get("x-api-key") != "sk-ant-test" || seenHeader.Get("anthropic-version") == "" {
		t.Fatalf("missing Anthropic auth/version headers: %+v", seenHeader)
	}
	if _, hasTemp := seenPayload["temperature"]; hasTemp {
		t.Fatalf("temperature must be omitted when Anthropic thinking is enabled: %+v", seenPayload)
	}
	if res.InputTokens != 280 || res.CachedTokens != 200 || res.OutputTokens != 12 || res.ReasoningText != "analyzing" || res.Text != "Beijing is sunny." {
		t.Fatalf("unexpected Anthropic Execute result: %+v", res)
	}

	sse := strings.Join([]string{
		`event: message_start`,
		`data: {"type":"message_start","message":{"usage":{"input_tokens":25,"cache_read_input_tokens":100,"output_tokens":0}}}`,
		``,
		`event: content_block_start`,
		`data: {"type":"content_block_start","index":0,"content_block":{"type":"thinking","thinking":""}}`,
		``,
		`event: content_block_delta`,
		`data: {"type":"content_block_delta","index":0,"delta":{"type":"thinking_delta","thinking":"step"}}`,
		``,
		`event: content_block_stop`,
		`data: {"type":"content_block_stop","index":0}`,
		``,
		`event: content_block_start`,
		`data: {"type":"content_block_start","index":1,"content_block":{"type":"tool_use","id":"toolu_9","name":"get_weather","input":{}}}`,
		``,
		`event: content_block_delta`,
		`data: {"type":"content_block_delta","index":1,"delta":{"type":"input_json_delta","partial_json":"{\"city\":\"Tokyo\"}"}}`,
		``,
		`event: content_block_stop`,
		`data: {"type":"content_block_stop","index":1}`,
		``,
		`event: message_delta`,
		`data: {"type":"message_delta","delta":{"stop_reason":"tool_use"},"usage":{"output_tokens":18}}`,
		``,
		`event: message_stop`,
		`data: {"type":"message_stop"}`,
		``,
	}, "\n")
	streamClient := &http.Client{Transport: reviewTransport(func(r *http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(sse)), Header: make(http.Header)}, nil
	})}
	sRes, err := adp.ExecuteStream(context.Background(), streamClient, config.ProviderConfig{Name: "anth", Type: "anthropic", APIKey: "sk-ant-test"}, "claude-sonnet-4-5", req, nil)
	if err != nil {
		t.Fatalf("Anthropic ExecuteStream failed: %v", err)
	}
	if sRes.InputTokens != 125 || sRes.CachedTokens != 100 || sRes.OutputTokens != 18 || sRes.FinishReason != "tool_calls" || len(sRes.ToolCalls) != 1 || sRes.ToolCalls[0].Function.Arguments != `{"city":"Tokyo"}` {
		t.Fatalf("unexpected Anthropic ExecuteStream result: %+v", sRes)
	}
}

func TestGeminiSchemaConstraintOnlyAndNonObjectPruning(t *testing.T) {
	// Constraint-only oneOf branches (only required) must not produce anyOf alongside properties.
	schemaWithOneOfReq := map[string]interface{}{
		"type": "object",
		"properties": map[string]interface{}{
			"path": map[string]interface{}{"type": "string"},
			"url":  map[string]interface{}{"type": "string"},
		},
		"oneOf": []interface{}{
			map[string]interface{}{"required": []interface{}{"path"}},
			map[string]interface{}{"required": []interface{}{"url"}},
		},
	}
	cleanedObj := cleanGeminiSchema(schemaWithOneOfReq).(map[string]interface{})
	if _, hasAnyOf := cleanedObj["anyOf"]; hasAnyOf {
		t.Fatalf("object schema with properties must not retain conflicting anyOf: %+v", cleanedObj)
	}
	if cleanedObj["type"] != "object" {
		t.Fatalf("expected type object, got: %+v", cleanedObj)
	}

	schemaStrWithReq := map[string]interface{}{
		"type":     "string",
		"required": []interface{}{"name"},
	}
	cleanedStr := cleanGeminiSchema(schemaStrWithReq).(map[string]interface{})
	if _, hasReq := cleanedStr["required"]; hasReq {
		t.Fatalf("non-object schema must not retain required field: %+v", cleanedStr)
	}
}

func TestGeminiMultiTurnToolCallNamePreservedAcrossTurns(t *testing.T) {
	rememberGeminiCallWithOrigin("call_disambig_1", model.GeminiPart{
		ThoughtSignature: "sig_verified_123",
		FunctionCall: &model.GeminiFunctionCall{
			ID:   "call_disambig_1",
			Name: "mcp_read_file_2",
			Args: map[string]interface{}{"path": "test.txt"},
		},
	}, "gcp", "gemini-2.5-flash")

	// Turn 2 replays history without req.Tools; the disambiguated name from sigStore must be reused.
	req := model.CodexRequest{
		Model: "gemini-2.5-flash",
		Messages: []model.ChatMessage{
			{Role: "user", Content: "read it"},
			{
				Role: "assistant",
				ToolCalls: []model.OpenAIToolCall{
					{
						ID:   "call_disambig_1",
						Type: "function",
						Function: model.OpenAIFunctionCallDesc{
							Name:      "mcp@read_file",
							Arguments: `{"path":"test.txt"}`,
						},
					},
				},
			},
			{
				Role:       "tool",
				ToolCallID: "call_disambig_1",
				Content:    "file content",
			},
		},
	}

	g, _ := BuildGeminiRequestForProvider(req, "gemini-2.5-flash", false, "gcp")
	var foundFCName, foundFRName string
	for _, c := range g.Contents {
		for _, p := range c.Parts {
			if p.FunctionCall != nil {
				foundFCName = p.FunctionCall.Name
			}
			if p.FunctionResponse != nil {
				foundFRName = p.FunctionResponse.Name
			}
		}
	}

	if foundFCName != "mcp_read_file_2" {
		t.Fatalf("expected FunctionCall name mcp_read_file_2 preserved from saved call, got: %s", foundFCName)
	}
	if foundFRName != "mcp_read_file_2" {
		t.Fatalf("expected FunctionResponse name mcp_read_file_2 preserved from saved call, got: %s", foundFRName)
	}
}

func TestAnthropicTurnOrderingAndThinkingFallback(t *testing.T) {
	req := model.CodexRequest{
		Model: "claude-3-7-sonnet-latest",
		Messages: []model.ChatMessage{
			{Role: "user", Content: "hello"},
			{
				Role: "assistant",
				ToolCalls: []model.OpenAIToolCall{
					{ID: "call_order_1", Type: "function", Function: model.OpenAIFunctionCallDesc{Name: "fetch_data", Arguments: `{}`}},
				},
			},
			{Role: "tool", ToolCallID: "orphan_call", Content: "unpaired fallback"},
			{Role: "tool", ToolCallID: "call_order_1", Content: "valid result"},
		},
	}

	payload := buildAnthropicUpstreamPayload("claude-3-7-sonnet-latest", req, false)
	messages := payload["messages"].([]anthTurn)
	for _, m := range messages {
		if m.Role == "user" {
			seenNonTool := false
			for _, b := range m.Content {
				bType, _ := b["type"].(string)
				if bType == "tool_result" {
					if seenNonTool {
						t.Fatalf("found tool_result after non-tool block in user turn: %+v", m.Content)
					}
				} else {
					seenNonTool = true
				}
			}
		}
	}

	reqWithThinking := model.CodexRequest{
		Model:           "claude-3-7-sonnet-latest",
		ReasoningEffort: "medium",
		Messages: []model.ChatMessage{
			{Role: "user", Content: "step 1"},
			{
				Role: "assistant",
				ToolCalls: []model.OpenAIToolCall{
					{ID: "call_history_1", Type: "function", Function: model.OpenAIFunctionCallDesc{Name: "search", Arguments: `{}`}},
				},
			},
			{Role: "tool", ToolCallID: "call_history_1", Content: "result"},
			{Role: "user", Content: "step 2"},
		},
	}
	payloadThinking := buildAnthropicUpstreamPayload("claude-3-7-sonnet-latest", reqWithThinking, false)
	if _, hasThinking := payloadThinking["thinking"]; hasThinking {
		t.Fatalf("thinking must be disabled when historical assistant turns contain unsigned tool_use: %+v", payloadThinking)
	}

	reqTrailingAssistant := model.CodexRequest{
		Model: "claude-3-7-sonnet-latest",
		Messages: []model.ChatMessage{
			{Role: "user", Content: "start"},
			{Role: "assistant", Content: "I am ready"},
		},
	}
	payloadTrailing := buildAnthropicUpstreamPayload("claude-3-7-sonnet-latest", reqTrailingAssistant, false)
	trailingMsgs := payloadTrailing["messages"].([]anthTurn)
	lastTurn := trailingMsgs[len(trailingMsgs)-1]
	if lastTurn.Role != "user" || len(lastTurn.Content) == 0 || lastTurn.Content[0]["text"] != "Continue." {
		t.Fatalf("expected trailing assistant to be followed by user: Continue., got: %+v", lastTurn)
	}
}

func TestAnthropicExecuteStreamEmitToolCarriesUsage(t *testing.T) {
	adp := &AnthropicMessagesAdapter{}
	sse := strings.Join([]string{
		`event: message_start`,
		`data: {"type":"message_start","message":{"usage":{"input_tokens":50,"cache_read_input_tokens":120,"output_tokens":0}}}`,
		``,
		`event: content_block_start`,
		`data: {"type":"content_block_start","index":0,"content_block":{"type":"tool_use","id":"toolu_fast","name":"ping","input":{}}}`,
		``,
		`event: content_block_delta`,
		`data: {"type":"content_block_delta","index":0,"delta":{"type":"input_json_delta","partial_json":"{\"echo\":1}"}}`,
		``,
		`event: content_block_stop`,
		`data: {"type":"content_block_stop","index":0}`,
		``,
		`event: message_delta`,
		`data: {"type":"message_delta","delta":{"stop_reason":"tool_use"},"usage":{"output_tokens":5}}`,
		``,
		`event: message_stop`,
		`data: {"type":"message_stop"}`,
		``,
	}, "\n")

	var chunkReceived model.StreamChunk
	streamClient := &http.Client{Transport: reviewTransport(func(r *http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(sse)), Header: make(http.Header)}, nil
	})}

	req := model.CodexRequest{Model: "claude-3-7-sonnet-latest", Messages: []model.ChatMessage{{Role: "user", Content: "ping"}}}
	_, err := adp.ExecuteStream(context.Background(), streamClient, config.ProviderConfig{Name: "anth", Type: "anthropic", APIKey: "test"}, "claude-3-7-sonnet-latest", req, func(chunk model.StreamChunk) error {
		if len(chunk.ToolCalls) > 0 {
			chunkReceived = chunk
		}
		return nil
	})
	if err != nil {
		t.Fatalf("ExecuteStream failed: %v", err)
	}
	if chunkReceived.InputTokens != 170 || chunkReceived.CachedTokens != 120 {
		t.Fatalf("tool chunk missing input/cached tokens: %+v", chunkReceived)
	}
}

func TestSanitizeResponsesInputPreservesEncryptedReasoning(t *testing.T) {
	inputWithEncryptedReasoning := []interface{}{
		map[string]interface{}{
			"type":              "reasoning",
			"id":                "rs_orig_123",
			"encrypted_content": "ciphertext_xyz",
			"status":            "completed",
		},
		map[string]interface{}{
			"type":    "message",
			"id":      "msg_local_456",
			"status":  "completed",
			"content": []interface{}{map[string]interface{}{"type": "text", "text": "ok"}},
		},
	}

	cleaned := sanitizeResponsesInput(inputWithEncryptedReasoning).([]interface{})
	if len(cleaned) != 2 {
		t.Fatalf("expected 2 items, got: %d", len(cleaned))
	}
	rsItem := cleaned[0].(map[string]interface{})
	if rsItem["encrypted_content"] != "ciphertext_xyz" {
		t.Fatalf("encrypted_content must be preserved, got: %+v", rsItem)
	}
	if _, hasID := rsItem["id"]; hasID {
		t.Fatalf("local id must be stripped for stateless replay, got: %+v", rsItem)
	}
	if _, hasStatus := rsItem["status"]; hasStatus {
		t.Fatalf("status field must be stripped from reasoning: %+v", rsItem)
	}

	msgItem := cleaned[1].(map[string]interface{})
	if _, hasID := msgItem["id"]; hasID {
		t.Fatalf("local message id must be stripped for stateless replay: %+v", msgItem)
	}
}

func TestOpenAICompatibleToolNameSanitizationAndRestore(t *testing.T) {
	req := model.CodexRequest{
		Messages: []model.ChatMessage{
			{Role: "user", Content: "run command"},
			{Role: "assistant", ToolCalls: []model.OpenAIToolCall{
				{ID: "call_1", Type: "function", Function: model.OpenAIFunctionCallDesc{Name: "tools/execute_command", Arguments: `{"cmd":"ls"}`}},
			}},
			{Role: "tool", ToolCallID: "call_1", Content: "file.txt"},
		},
		ToolChoice: json.RawMessage(`{"type":"function","function":{"name":"tools/execute_command"}}`),
		Tools: []model.OpenAITool{
			{Type: "function", Function: model.OpenAIFunction{Name: "tools/execute_command", Description: "run command"}},
			{Type: "function", Function: model.OpenAIFunction{Name: "normal_func", Description: "normal"}},
		},
	}

	payload, nameMap := buildOpenAIChatPayloadWithOptions("openrouter", "deepseek-chat", req, false)
	tools := payload["tools"].([]model.OpenAITool)
	if tools[0].Function.Name != "tools_execute_command" {
		t.Fatalf("expected tools/execute_command sanitized to tools_execute_command, got %s", tools[0].Function.Name)
	}
	if tools[1].Function.Name != "normal_func" {
		t.Fatalf("expected normal_func preserved, got %s", tools[1].Function.Name)
	}

	tc := payload["tool_choice"].(map[string]interface{})["function"].(map[string]string)
	if tc["name"] != "tools_execute_command" {
		t.Fatalf("expected tool_choice name mapped to tools_execute_command, got %s", tc["name"])
	}

	msgs := payload["messages"].([]model.ChatMessage)
	if msgs[1].ToolCalls[0].Function.Name != "tools_execute_command" {
		t.Fatalf("expected history tool call mapped to tools_execute_command, got %s", msgs[1].ToolCalls[0].Function.Name)
	}

	if nameMap["tools_execute_command"] != "tools/execute_command" {
		t.Fatalf("expected nameMap to map back to tools/execute_command, got %s", nameMap["tools_execute_command"])
	}
}

func TestGeminiPost38ThinkingLevelsAndMixedToolsFix(t *testing.T) {
	// 1. Thinking levels across gemini-helium, gemini-3.8-flash, gemini-4-hydrogen/neon/carbon, gemma-4, decision-1.
	thinkingCases := []struct {
		model      string
		effort     string
		wantLevel  string
		wantAbsent bool
	}{
		{"gemini-helium", "minimal", "MINIMAL", false},
		{"gemini-helium", "xhigh", "XHIGH", false},
		{"gemini-helium", "none", "MINIMAL", false},
		{"gemini-3.8-flash", "minimal", "LOW", false}, // 3.8-flash rejects MINIMAL -> must floor at LOW
		{"gemini-3.8-flash", "none", "", true},
		{"gemini-4-hydrogen", "xhigh", "XHIGH", false},
		{"gemini-4-neon", "xhigh", "XHIGH", false},
		{"gemini-4-carbon", "xhigh", "HIGH", false}, // Carbon caps at HIGH
		{"gemini-4-carbon", "minimal", "LOW", false},
		{"gemma-4-27b-it", "high", "", true},
		{"gemini-decision-1", "low", "", true},
	}
	for _, tc := range thinkingCases {
		gReq, _ := BuildGeminiRequestForProvider(model.CodexRequest{
			Model:           tc.model,
			ReasoningEffort: tc.effort,
			Messages:        []model.ChatMessage{{Role: "user", Content: "hi"}},
		}, tc.model, false, "aistudio")
		rawTC, hasTC := gReq.GenerationConfig["thinkingConfig"]
		if tc.wantAbsent {
			if hasTC {
				t.Fatalf("%s: expected no thinkingConfig, got %+v", tc.model, rawTC)
			}
			continue
		}
		if !hasTC {
			t.Fatalf("%s (%s): expected thinkingConfig", tc.model, tc.effort)
		}
		tcMap := rawTC.(map[string]interface{})
		if tcMap["thinkingLevel"] != tc.wantLevel {
			t.Fatalf("%s (%s): expected thinkingLevel=%s, got %+v", tc.model, tc.effort, tc.wantLevel, tcMap)
		}
	}

	// 2. Codex mixed built-in web_search + function calling must enable includeServerSideToolInvocations=true
	// and omit explicit AUTO mode.
	mixedReq := model.CodexRequest{
		Model:      "gemini-4-hydrogen",
		ToolChoice: json.RawMessage(`"auto"`),
		Messages:   []model.ChatMessage{{Role: "user", Content: "inspect repo"}},
		Tools: []model.OpenAITool{
			{Type: "web_search"},
			{Type: "function", Function: model.OpenAIFunction{Name: "shell", Parameters: map[string]interface{}{"type": "object", "properties": map[string]interface{}{"cmd": map[string]interface{}{"type": "string"}}}}},
		},
	}
	gMixed, _ := BuildGeminiRequestForProvider(mixedReq, "gemini-4-hydrogen", false, "Aistudio-tools")
	if len(gMixed.Tools) != 2 {
		t.Fatalf("expected both functionDeclarations and googleSearch tools, got %+v", gMixed.Tools)
	}
	if gMixed.ToolConfig == nil || gMixed.ToolConfig["includeServerSideToolInvocations"] != true {
		t.Fatalf("expected toolConfig.includeServerSideToolInvocations=true, got %+v", gMixed.ToolConfig)
	}
	if _, hasAutoFC := gMixed.ToolConfig["functionCallingConfig"]; hasAutoFC {
		t.Fatalf("expected redundant AUTO functionCallingConfig omitted when mixing googleSearch, got %+v", gMixed.ToolConfig)
	}
	// Vertex AI (stripCallIDs=true) rejects unknown field includeServerSideToolInvocations in v1 ToolConfig.
	gVertexMixed, _ := BuildGeminiRequestForProvider(mixedReq, "gemini-4-hydrogen", true, "gcp-vertex")
	if gVertexMixed.ToolConfig != nil {
		if _, hasFlag := gVertexMixed.ToolConfig["includeServerSideToolInvocations"]; hasFlag {
			t.Fatalf("expected Vertex AI request (stripCallIDs=true) to omit includeServerSideToolInvocations, got %+v", gVertexMixed.ToolConfig)
		}
	}

	// 3. Server-side toolCall + toolResponse parts emitted before a functionCall round-trip on Turn 2.
	respJSON := []byte(`{
		"candidates": [{
			"finishReason": "STOP",
			"content": {
				"role": "model",
				"parts": [
					{"thoughtSignature": "sig_srv_1", "toolCall": {"id": "srv_1", "toolType": "GOOGLE_SEARCH_WEB", "args": {"queries": ["go 1.27"]}}},
					{"toolResponse": {"id": "srv_1", "toolType": "GOOGLE_SEARCH_WEB", "response": {"results": []}}},
					{"thoughtSignature": "sig_fn_1", "functionCall": {"id": "fc_1", "name": "shell", "args": {"cmd": "go version"}}}
				]
			}
		}]
	}`)
	parsed, err := ParseGeminiResponseWithOrigin(respJSON, "Aistudio-tools", "gemini-4-hydrogen", nil)
	if err != nil || len(parsed.ToolCalls) != 1 {
		t.Fatalf("ParseGeminiResponseWithOrigin failed: err=%v calls=%+v", err, parsed)
	}
	callID := parsed.ToolCalls[0].ID
	turn2Req := model.CodexRequest{
		Model: "gemini-4-hydrogen",
		Messages: []model.ChatMessage{
			{Role: "user", Content: "check go version"},
			{Role: "assistant", ToolCalls: parsed.ToolCalls},
			{Role: "tool", ToolCallID: callID, Content: "go1.27.3"},
		},
	}
	gTurn2, _ := BuildGeminiRequestForProvider(turn2Req, "gemini-4-hydrogen", false, "Aistudio-tools")
	if len(gTurn2.Contents) < 2 || len(gTurn2.Contents[1].Parts) != 3 {
		t.Fatalf("expected 3 replayed model parts (toolCall, toolResponse, functionCall), got %+v", gTurn2.Contents)
	}
	if len(gTurn2.Contents[1].Parts[0].ToolCall) == 0 || len(gTurn2.Contents[1].Parts[1].ToolResponse) == 0 || gTurn2.Contents[1].Parts[2].FunctionCall == nil {
		t.Fatalf("unexpected replayed parts order: %+v", gTurn2.Contents[1].Parts)
	}
}

func TestDeepSeekReasoningContentPreservationAndRecall(t *testing.T) {
	// 1. Direct ChatMessage JSON round-trip preserves inbound reasoning_content (OpenCode / Pi).
	var inboundMsg model.ChatMessage
	if err := json.Unmarshal([]byte(`{"role":"assistant","content":"","reasoning_content":"step-by-step CoT","tool_calls":[{"id":"call_ds_1","type":"function","function":{"name":"read_file","arguments":"{}"}}]}`), &inboundMsg); err != nil {
		t.Fatal(err)
	}
	if inboundMsg.ReasoningContent != "step-by-step CoT" {
		t.Fatalf("expected ReasoningContent preserved on unmarshal, got %q", inboundMsg.ReasoningContent)
	}

	// 2. Cross-protocol (Codex / Claude Code) where client drops reasoning_content: recalled from cache by tool_call_id
	// and by conversation-scoped assistant text hash, while uncached prior assistant turns get explicit "reasoning_content":"" on DeepSeek V4 / reasoner targets.
	priorMsgs := []model.ChatMessage{
		{Role: "user", Content: "hi"},
		{Role: "assistant", Content: "hello"}, // uncached prior assistant turn
		{Role: "user", Content: "q2"},
	}
	rememberToolCallReasoning([]model.OpenAIToolCall{{ID: "call_ds_cached"}}, "cached deepseek thought", "ds-prov", "deepseek-flash")
	rememberAssistantReasoning(priorMsgs, nil, "first answer", "turn1 text thought", "ds-prov", "deepseek-flash")
	req := model.CodexRequest{
		Model: "deepseek-flash",
		Messages: []model.ChatMessage{
			{Role: "user", Content: "hi"},
			{Role: "assistant", Content: "hello"}, // uncached prior assistant turn
			{Role: "user", Content: "q2"},
			{Role: "assistant", Content: "first answer"}, // cached text-only assistant turn
			{Role: "user", Content: "run ls"},
			{Role: "assistant", ToolCalls: []model.OpenAIToolCall{{ID: "call_ds_cached", Type: "function", Function: model.OpenAIFunctionCallDesc{Name: "shell", Arguments: `{"cmd":"ls"}`}}}},
			{Role: "tool", ToolCallID: "call_ds_cached", Content: "main.go"},
		},
		Tools: []model.OpenAITool{{Type: "function", Function: model.OpenAIFunction{Name: "shell"}}},
	}
	payload, _ := buildOpenAIChatPayloadWithTarget("ds-prov", "https://api.deepseek.com/v1", "deepseek-flash", req, true)
	rawJSON, err := json.Marshal(payload)
	if err != nil {
		t.Fatal(err)
	}
	s := string(rawJSON)
	if !strings.Contains(s, `"reasoning_content":"cached deepseek thought"`) || !strings.Contains(s, `"reasoning_content":"turn1 text thought"`) {
		t.Fatalf("expected cached tool & text reasoning_content restored in payload: %s", s)
	}
	if !strings.Contains(s, `"content":"hello","reasoning_content":""`) && !strings.Contains(s, `"reasoning_content":"","role":"assistant"`) {
		t.Fatalf("expected explicit empty reasoning_content on uncached assistant turn for deepseek-reasoner: %s", s)
	}

	// 2b. Identical assistant text in a different conversation must not leak cached reasoning_content.
	otherConvPayload, _ := buildOpenAIChatPayloadWithTarget("ds-prov", "https://api.deepseek.com/v1", "deepseek-flash", model.CodexRequest{
		Model: "deepseek-flash",
		Messages: []model.ChatMessage{
			{Role: "user", Content: "different question"},
			{Role: "assistant", Content: "first answer"},
		},
	}, false)
	otherBytes, _ := json.Marshal(otherConvPayload)
	if strings.Contains(string(otherBytes), "turn1 text thought") {
		t.Fatalf("expected text reasoning cache not to leak across conversations, got: %s", string(otherBytes))
	}

	// 2c. Non-thinking deepseek-chat on api.deepseek.com without explicit reasoning effort should not force empty reasoning_content.
	chatPayload, _ := buildOpenAIChatPayloadWithTarget("ds-prov", "https://api.deepseek.com/v1", "deepseek-chat", model.CodexRequest{
		Model: "deepseek-chat",
		Messages: []model.ChatMessage{
			{Role: "user", Content: "hi"},
			{Role: "assistant", Content: "hello"},
			{Role: "user", Content: "run ls"},
		},
		Tools: []model.OpenAITool{{Type: "function", Function: model.OpenAIFunction{Name: "shell"}}},
	}, false)
	chatBytes, _ := json.Marshal(chatPayload)
	if strings.Contains(string(chatBytes), `"reasoning_content":""`) {
		t.Fatalf("expected deepseek-chat without reasoning effort not to inject empty reasoning_content, got: %s", string(chatBytes))
	}

	// 3. Official api.openai.com must strip reasoning_content to avoid OpenAI strict schema 400.
	oaPayload, _ := buildOpenAIChatPayloadWithTarget("oa", "https://api.openai.com/v1", "gpt-5", model.CodexRequest{
		Model:    "gpt-5",
		Messages: []model.ChatMessage{inboundMsg},
	}, false)
	oaBytes, _ := json.Marshal(oaPayload)
	if strings.Contains(string(oaBytes), "reasoning_content") {
		t.Fatalf("expected reasoning_content stripped for official api.openai.com, got: %s", string(oaBytes))
	}

	// 4. Groq (api.groq.com) also rejects inbound reasoning_content with HTTP 400.
	groqPayload, _ := buildOpenAIChatPayloadWithTarget("groq", "https://api.groq.com/openai/v1", "openai/gpt-oss-120b", model.CodexRequest{
		Model:    "openai/gpt-oss-120b",
		Messages: []model.ChatMessage{inboundMsg},
	}, false)
	groqBytes, _ := json.Marshal(groqPayload)
	if strings.Contains(string(groqBytes), "reasoning_content") {
		t.Fatalf("expected reasoning_content stripped for api.groq.com, got: %s", string(groqBytes))
	}
}
