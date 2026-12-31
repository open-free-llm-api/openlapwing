package adapter

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"

	"github.com/open-free-llm-api/lapwing/internal/config"
	"github.com/open-free-llm-api/lapwing/internal/model"
)

type OpenAIResponsesAdapter struct{}

func resolveResponsesURL(baseURL string) string {
	if baseURL == "" {
		baseURL = "https://api.openai.com/v1"
	}
	baseURL = strings.TrimRight(strings.TrimSpace(baseURL), "/")
	baseURL = strings.TrimSuffix(baseURL, "/chat/completions")
	baseURL = strings.TrimRight(baseURL, "/")
	if strings.HasSuffix(baseURL, "/responses") {
		return baseURL
	}
	lower := strings.ToLower(baseURL)
	for _, ver := range []string{"/v1", "/v2", "/v3", "/v4"} {
		if strings.HasSuffix(lower, ver) || strings.Contains(lower, ver+"/") {
			return baseURL + "/responses"
		}
	}
	return baseURL + "/v1/responses"
}

func convertPartsToResponsesInputContent(parts []map[string]interface{}) []map[string]interface{} {
	contentParts := make([]map[string]interface{}, 0, len(parts))
	for _, p := range parts {
		pType, _ := p["type"].(string)
		switch pType {
		case "text", "input_text", "output_text":
			txt, _ := p["text"].(string)
			if txt == "" {
				txt, _ = p["input_text"].(string)
			}
			contentParts = append(contentParts, map[string]interface{}{
				"type": "input_text",
				"text": txt,
			})
		case "refusal":
			if rf, ok := p["refusal"].(string); ok && rf != "" {
				contentParts = append(contentParts, map[string]interface{}{
					"type": "input_text",
					"text": rf,
				})
			}
		case "input_audio":
			contentParts = append(contentParts, map[string]interface{}{
				"type": "input_text",
				"text": "[Audio attachment omitted: unsupported by Responses API]",
			})
		case "image_url", "input_image":
			var urlStr string
			var detail string
			if u, ok := p["image_url"].(string); ok {
				urlStr = u
			} else if uMap, ok := p["image_url"].(map[string]interface{}); ok {
				urlStr, _ = uMap["url"].(string)
				detail, _ = uMap["detail"].(string)
			} else if u, ok := p["url"].(string); ok {
				urlStr = u
			}
			if detail == "" {
				detail, _ = p["detail"].(string)
			}
			urlStr = strings.TrimSpace(urlStr)
			if urlStr != "" {
				if dURI, mt, _, _, _, ok := model.NormalizeDataURIOrRawBase64(urlStr, "", "image/png"); ok && strings.HasPrefix(mt, "image/") {
					urlStr = dURI
				}
				imgPart := map[string]interface{}{
					"type":      "input_image",
					"image_url": urlStr,
				}
				if detail != "" {
					imgPart["detail"] = detail
				}
				contentParts = append(contentParts, imgPart)
			} else if fid, ok := p["file_id"].(string); ok && strings.TrimSpace(fid) != "" {
				// OpenAI Responses ResponseInputImage accepts either image_url or a Files API file_id
				// (plus optional detail) per https://platform.openai.com/docs/guides/images-vision
				// and https://platform.openai.com/docs/api-reference/responses/create.
				imgPart := map[string]interface{}{
					"type":    "input_image",
					"file_id": strings.TrimSpace(fid),
				}
				if detail != "" {
					imgPart["detail"] = detail
				}
				contentParts = append(contentParts, imgPart)
			}
		case "file", "input_file":
			filename, fileData, fileID, fileURL := model.ExtractFileFieldsFromPart(p)
			sourceData := fileData
			if sourceData == "" && strings.HasPrefix(fileURL, "data:") {
				sourceData = fileURL
				fileURL = ""
			}
			if sourceData != "" {
				if dURI, mt, _, textDoc, isText, ok := model.NormalizeDataURIOrRawBase64(sourceData, filename, "application/pdf"); ok {
					if strings.HasPrefix(mt, "image/") {
						contentParts = append(contentParts, map[string]interface{}{
							"type":      "input_image",
							"image_url": dURI,
						})
					} else if isText {
						contentParts = append(contentParts, map[string]interface{}{
							"type": "input_text",
							"text": model.FormatInlinedTextAttachment(filename, textDoc),
						})
					} else {
						if filename == "" {
							filename = "document.pdf"
						} else if !strings.Contains(filename, ".") && mt == "application/pdf" {
							filename += ".pdf"
						}
						contentParts = append(contentParts, map[string]interface{}{
							"type":      "input_file",
							"filename":  filename,
							"file_data": dURI,
						})
					}
					continue
				}
			}
			if fileID != "" {
				contentParts = append(contentParts, map[string]interface{}{
					"type":    "input_file",
					"file_id": fileID,
				})
			} else if fileURL != "" {
				if strings.HasPrefix(fileURL, "http://") || strings.HasPrefix(fileURL, "https://") {
					contentParts = append(contentParts, map[string]interface{}{
						"type":     "input_file",
						"file_url": fileURL,
					})
				} else {
					contentParts = append(contentParts, map[string]interface{}{
						"type": "input_text",
						"text": fmt.Sprintf("[Attached File: %s]", fileURL),
					})
				}
			}
		default:
			contentParts = append(contentParts, p)
		}
	}
	return contentParts
}

func extractCustomInputForResponses(args string) string {
	var obj map[string]interface{}
	if json.Unmarshal([]byte(args), &obj) == nil && obj != nil {
		if s, ok := obj["input"].(string); ok {
			return s
		}
	}
	var rawStr string
	if json.Unmarshal([]byte(args), &rawStr) == nil {
		return rawStr
	}
	return args
}

func convertMessagesToResponsesInput(messages []model.ChatMessage) []map[string]interface{} {
	return convertMessagesToResponsesInputWithOptions(messages, nil, true)
}

func convertMessagesToResponsesInputWithOptions(messages []model.ChatMessage, customToolNames map[string]bool, allowDeveloperRole bool) []map[string]interface{} {
	items := make([]map[string]interface{}, 0, len(messages))
	callIDToCustom := make(map[string]bool)
	for _, m := range messages {
		switch m.Role {
		case "system", "developer":
			role := m.Role
			if role == "developer" && !allowDeveloperRole {
				role = "system"
			}
			if len(m.Parts) > 0 {
				items = append(items, map[string]interface{}{
					"role":    role,
					"content": convertPartsToResponsesInputContent(m.Parts),
				})
			} else if m.Content != "" {
				items = append(items, map[string]interface{}{
					"role":    role,
					"content": m.Content,
				})
			}
		case "user":
			if len(m.Parts) == 0 {
				items = append(items, map[string]interface{}{
					"role":    "user",
					"content": m.Content,
				})
				continue
			}
			contentParts := convertPartsToResponsesInputContent(m.Parts)
			items = append(items, map[string]interface{}{
				"role":    "user",
				"content": contentParts,
			})
		case "assistant":
			assistantText := m.Content
			if assistantText == "" && len(m.Parts) > 0 {
				var texts []string
				for _, p := range m.Parts {
					if t, ok := p["text"].(string); ok && t != "" {
						texts = append(texts, t)
					} else if t, ok := p["input_text"].(string); ok && t != "" {
						texts = append(texts, t)
					}
				}
				assistantText = strings.Join(texts, "\n")
			}
			if assistantText != "" || (len(m.Parts) > 0 && len(m.ToolCalls) == 0) {
				items = append(items, map[string]interface{}{
					"role": "assistant",
					"content": []map[string]interface{}{
						{"type": "output_text", "text": assistantText},
					},
				})
			}
			for _, tc := range m.ToolCalls {
				callID := tc.ID
				if callID == "" {
					callID = nextCallID()
				}
				if customToolNames[tc.Function.Name] {
					callIDToCustom[callID] = true
					items = append(items, map[string]interface{}{
						"type":    "custom_tool_call",
						"call_id": callID,
						"name":    tc.Function.Name,
						"input":   extractCustomInputForResponses(tc.Function.Arguments),
					})
					continue
				}
				args := tc.Function.Arguments
				if strings.TrimSpace(args) == "" {
					args = "{}"
				}
				items = append(items, map[string]interface{}{
					"type":      "function_call",
					"call_id":   callID,
					"name":      tc.Function.Name,
					"arguments": args,
				})
			}
		case "tool":
			var outputVal interface{} = m.Content
			if len(m.Parts) > 0 {
				var outParts []map[string]interface{}
				if m.Content != "" && m.Content != "[Media attached in tool output]" {
					outParts = append(outParts, map[string]interface{}{
						"type": "input_text",
						"text": m.Content,
					})
				}
				outParts = append(outParts, convertPartsToResponsesInputContent(m.Parts)...)
				if len(outParts) > 0 {
					outputVal = outParts
				}
			}
			outType := "function_call_output"
			if callIDToCustom[m.ToolCallID] {
				outType = "custom_tool_call_output"
			}
			items = append(items, map[string]interface{}{
				"type":    outType,
				"call_id": m.ToolCallID,
				"output":  outputVal,
			})
		}
	}
	return items
}

// sanitizeResponsesInput strips statelessly incompatible fields from replayed Responses input:
// synthetic reasoning items lacking encrypted_content, plus gateway-generated item id/status fields.
func toMapSliceForResponses(raw interface{}) ([]map[string]interface{}, bool) {
	switch arr := raw.(type) {
	case []map[string]interface{}:
		return arr, true
	case []interface{}:
		out := make([]map[string]interface{}, 0, len(arr))
		for _, it := range arr {
			m, ok := it.(map[string]interface{})
			if !ok {
				return nil, false
			}
			out = append(out, m)
		}
		return out, true
	default:
		return nil, false
	}
}

func sanitizeResponsesInput(rawInput interface{}) interface{} {
	return sanitizeResponsesInputForTarget(rawInput, true)
}

func sanitizeResponsesInputForTarget(rawInput interface{}, allowDeveloperRole bool) interface{} {
	arr, ok := rawInput.([]interface{})
	if !ok {
		return rawInput
	}
	cleaned := make([]interface{}, 0, len(arr))
	for _, elem := range arr {
		m, isMap := elem.(map[string]interface{})
		if !isMap {
			cleaned = append(cleaned, elem)
			continue
		}
		itemType, _ := m["type"].(string)
		if itemType == "reasoning" {
			enc, _ := m["encrypted_content"].(string)
			if strings.TrimSpace(enc) == "" {
				continue
			}
		}
		cp := make(map[string]interface{}, len(m))
		for k, v := range m {
			if k == "id" || k == "status" {
				continue
			}
			cp[k] = v
		}
		role, _ := cp["role"].(string)
		if role == "developer" && !allowDeveloperRole {
			cp["role"] = "system"
			role = "system"
		}
		if role != "assistant" {
			if contentMaps, isPartArr := toMapSliceForResponses(cp["content"]); isPartArr {
				cp["content"] = convertPartsToResponsesInputContent(contentMaps)
			}
		} else if contentMaps, isPartArr := toMapSliceForResponses(cp["content"]); isPartArr {
			// Assistant history content in Responses API requires output_text/refusal, never input_text.
			normAssistant := make([]map[string]interface{}, 0, len(contentMaps))
			for _, part := range contentMaps {
				pType, _ := part["type"].(string)
				if pType == "text" || pType == "input_text" {
					txt, _ := part["text"].(string)
					if txt == "" {
						txt, _ = part["input_text"].(string)
					}
					normAssistant = append(normAssistant, map[string]interface{}{"type": "output_text", "text": txt})
				} else {
					normAssistant = append(normAssistant, part)
				}
			}
			cp["content"] = normAssistant
		}
		if itemType == "function_call_output" || itemType == "custom_tool_call_output" {
			if outMaps, isPartArr := toMapSliceForResponses(cp["output"]); isPartArr {
				cp["output"] = convertPartsToResponsesInputContent(outMaps)
			}
		}
		cleaned = append(cleaned, cp)
	}
	return cleaned
}

func buildOpenAIResponsesPayload(targetModel string, req model.CodexRequest, stream bool) map[string]interface{} {
	return buildOpenAIResponsesPayloadWithBaseURL("", targetModel, req, stream)
}

func buildOpenAIResponsesPayloadWithBaseURL(baseURL, targetModel string, req model.CodexRequest, stream bool) map[string]interface{} {
	payload := map[string]interface{}{
		"model":  targetModel,
		"stream": stream,
	}
	if req.Instructions != "" {
		payload["instructions"] = req.Instructions
	}

	isArk := isVolcengineArkHost(baseURL)
	allowDeveloper := !isArk && (strings.TrimSpace(baseURL) == "" || isOfficialOpenAIHost(baseURL))

	customToolNames := make(map[string]bool)
	for _, t := range req.Tools {
		if t.Type == "custom" && strings.TrimSpace(t.Function.Name) != "" {
			customToolNames[strings.TrimSpace(t.Function.Name)] = true
		}
	}

	if len(req.Input) > 0 && strings.TrimSpace(string(req.Input)) != "null" {
		var rawInput interface{}
		if json.Unmarshal(req.Input, &rawInput) == nil {
			payload["input"] = sanitizeResponsesInputForTarget(rawInput, allowDeveloper)
		}
	} else if len(req.Messages) > 0 {
		payload["input"] = convertMessagesToResponsesInputWithOptions(req.Messages, customToolNames, allowDeveloper)
	}
	if _, ok := payload["input"]; !ok {
		payload["input"] = ""
	}

	if len(req.Tools) > 0 {
		respTools := make([]map[string]interface{}, 0, len(req.Tools))
		for _, t := range req.Tools {
			if t.Type == "web_search" || t.Type == "google_search" || strings.HasPrefix(t.Type, "web_search_preview") {
				typeName := t.Type
				if typeName == "google_search" {
					typeName = "web_search"
				}
				respTools = append(respTools, map[string]interface{}{"type": typeName})
				continue
			}
			name := strings.TrimSpace(t.Function.Name)
			if name == "" {
				continue
			}
			if t.Type == "custom" {
				customToolNames[name] = true
				tm := map[string]interface{}{
					"type": "custom",
					"name": name,
				}
				if t.Function.Description != "" {
					tm["description"] = t.Function.Description
				}
				if t.Format != nil {
					tm["format"] = t.Format
				}
				respTools = append(respTools, tm)
				continue
			}
			params := t.Function.Parameters
			if params == nil {
				params = map[string]interface{}{
					"type":       "object",
					"properties": map[string]interface{}{},
				}
			}
			tm := map[string]interface{}{
				"type":       "function",
				"name":       name,
				"parameters": params,
			}
			if t.Function.Description != "" {
				tm["description"] = t.Function.Description
			}
			respTools = append(respTools, tm)
		}
		if len(respTools) > 0 {
			payload["tools"] = respTools
			if len(req.ToolChoice) > 0 {
				var choiceObj struct {
					Type     string `json:"type"`
					Name     string `json:"name"`
					Function *struct {
						Name string `json:"name"`
					} `json:"function"`
				}
				if json.Unmarshal(req.ToolChoice, &choiceObj) == nil && choiceObj.Type != "" {
					fnName := choiceObj.Name
					if fnName == "" && choiceObj.Function != nil {
						fnName = choiceObj.Function.Name
					}
					if fnName != "" {
						tcType := "function"
						if choiceObj.Type == "custom" || customToolNames[fnName] {
							tcType = "custom"
						}
						payload["tool_choice"] = map[string]interface{}{
							"type": tcType,
							"name": fnName,
						}
					} else if choiceObj.Type == "auto" || choiceObj.Type == "none" || choiceObj.Type == "required" {
						payload["tool_choice"] = choiceObj.Type
					} else {
						payload["tool_choice"] = req.ToolChoice
					}
				} else {
					payload["tool_choice"] = req.ToolChoice
				}
			}
		}
	}

	maxOut := req.MaxOutputTokens
	if maxOut <= 0 {
		maxOut = req.MaxCompletionTokens
	}
	if maxOut <= 0 {
		maxOut = req.MaxTokens
	}
	if IsProbeRequest(req) {
		maxOut = 16
	}
	if maxOut > 0 {
		payload["max_output_tokens"] = maxOut
	}

	effort := strings.ToLower(strings.TrimSpace(req.ReasoningEffort))
	if effort == "" && len(req.Reasoning) > 0 {
		var rEff struct {
			Effort string `json:"effort"`
		}
		if json.Unmarshal(req.Reasoning, &rEff) == nil && rEff.Effort != "" {
			effort = strings.ToLower(strings.TrimSpace(rEff.Effort))
		}
	}
	if effort == "" && len(req.OutputConfig) > 0 {
		var oc struct {
			Effort string `json:"effort"`
		}
		if json.Unmarshal(req.OutputConfig, &oc) == nil && oc.Effort != "" {
			effort = strings.ToLower(strings.TrimSpace(oc.Effort))
		}
	}

	isReasoning := isOpenAIReasoningModelName(targetModel)
	normEffort := effort
	if isReasoning {
		normEffort = normalizeOpenAIModelEffort(targetModel, effort)
	}
	reasoningActive := isReasoning && normEffort != "none"

	if req.Temperature != nil && !reasoningActive {
		payload["temperature"] = *req.Temperature
	}
	if req.TopP != nil && !reasoningActive {
		payload["top_p"] = *req.TopP
	}

	if IsProbeRequest(req) {
		if isReasoning || len(req.Reasoning) > 0 || effort != "" {
			payload["reasoning"] = map[string]interface{}{"effort": "low"}
		}
	} else if isArk && isDoubaoThinkingModelName(targetModel) {
		// Volcengine Ark Responses API uses thinking: {"type":"enabled"|"disabled"} + reasoning: {"effort": "minimal"|"low"|"medium"|"high"}.
		switch effort {
		case "none", "off", "0":
			payload["thinking"] = map[string]interface{}{"type": "disabled"}
		case "minimal", "low", "medium", "high":
			payload["thinking"] = map[string]interface{}{"type": "enabled"}
			payload["reasoning"] = map[string]interface{}{"effort": effort}
		case "xhigh", "max":
			payload["thinking"] = map[string]interface{}{"type": "enabled"}
			payload["reasoning"] = map[string]interface{}{"effort": "high"}
		}
	} else if len(req.Reasoning) > 0 {
		var rMap map[string]interface{}
		if json.Unmarshal(req.Reasoning, &rMap) == nil && rMap != nil {
			if isReasoning && normEffort != "" {
				rMap["effort"] = normEffort
			}
			payload["reasoning"] = rMap
		}
	} else if effort != "" && supportsChatReasoningEffort(baseURL, targetModel) {
		effVal := effort
		if isReasoning {
			effVal = normEffort
		}
		payload["reasoning"] = map[string]interface{}{"effort": effVal}
	}

	if len(req.Text) > 0 {
		var tObj interface{}
		if json.Unmarshal(req.Text, &tObj) == nil && tObj != nil {
			payload["text"] = tObj
		}
	} else if len(req.ResponseFormat) > 0 {
		var rf struct {
			Type       string                 `json:"type"`
			JSONSchema map[string]interface{} `json:"json_schema"`
		}
		if json.Unmarshal(req.ResponseFormat, &rf) == nil && rf.Type != "" {
			switch rf.Type {
			case "json_object", "text":
				payload["text"] = map[string]interface{}{
					"format": map[string]interface{}{"type": rf.Type},
				}
			case "json_schema":
				fmtObj := map[string]interface{}{"type": "json_schema"}
				for _, k := range []string{"name", "schema", "strict", "description"} {
					if v, ok := rf.JSONSchema[k]; ok {
						fmtObj[k] = v
					}
				}
				if _, ok := fmtObj["name"]; !ok {
					fmtObj["name"] = "response"
				}
				payload["text"] = map[string]interface{}{"format": fmtObj}
			}
		}
	} else if len(req.OutputConfig) > 0 {
		var oc struct {
			Format map[string]interface{} `json:"format"`
		}
		if json.Unmarshal(req.OutputConfig, &oc) == nil && oc.Format != nil {
			if fType, _ := oc.Format["type"].(string); fType == "json_schema" {
				fmtObj := map[string]interface{}{
					"type": "json_schema",
					"name": "response",
				}
				if sc, ok := oc.Format["schema"]; ok {
					fmtObj["schema"] = sc
				}
				payload["text"] = map[string]interface{}{"format": fmtObj}
			}
		}
	}

	return payload
}

type responsesUsagePayload struct {
	InputTokens        int `json:"input_tokens"`
	OutputTokens       int `json:"output_tokens"`
	TotalTokens        int `json:"total_tokens"`
	InputTokensDetails struct {
		CachedTokens int `json:"cached_tokens"`
	} `json:"input_tokens_details"`
	OutputTokensDetails struct {
		ReasoningTokens int `json:"reasoning_tokens"`
	} `json:"output_tokens_details"`
	LegacyInputDetails struct {
		CachedTokens int `json:"cached_tokens"`
	} `json:"input_token_details"`
	LegacyOutputDetails struct {
		ReasoningTokens int `json:"reasoning_tokens"`
	} `json:"output_token_details"`
}

func (u responsesUsagePayload) cachedTokens() int {
	if u.InputTokensDetails.CachedTokens > 0 {
		return u.InputTokensDetails.CachedTokens
	}
	return u.LegacyInputDetails.CachedTokens
}

func (u responsesUsagePayload) reasoningTokens() int {
	if u.OutputTokensDetails.ReasoningTokens > 0 {
		return u.OutputTokensDetails.ReasoningTokens
	}
	return u.LegacyOutputDetails.ReasoningTokens
}

func (a *OpenAIResponsesAdapter) Execute(ctx context.Context, client *http.Client, prov config.ProviderConfig, targetModel string, req model.CodexRequest) (*model.ModelResult, error) {
	targetURL := resolveResponsesURL(prov.BaseURL)

	payload := buildOpenAIResponsesPayloadWithBaseURL(prov.BaseURL, targetModel, req, false)
	bodyBytes, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}

	httpReq, err := http.NewRequestWithContext(ctx, "POST", targetURL, bytes.NewReader(bodyBytes))
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(prov.APIKey) != "" {
		httpReq.Header.Set("Authorization", "Bearer "+strings.TrimSpace(prov.APIKey))
	}
	httpReq.Header.Set("Content-Type", "application/json")
	applyForwardUserAgent(ctx, httpReq)
	ApplyOpenCodeGoHeaders(ctx, httpReq)

	resp, err := client.Do(httpReq)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, newUpstreamHTTPError(resp, "[%s] Responses API returned HTTP %d: %s", prov.Name, resp.StatusCode, readUpstreamErrorBody(resp.Body))
	}
	respBytes, err := readUpstreamBody(resp.Body, maxUpstreamResponseBytes)
	if err != nil {
		return nil, fmt.Errorf("[%s] failed to read Responses response: %w", prov.Name, err)
	}
	if err := checkUpstreamJSON(respBytes); err != nil {
		return nil, err
	}

	var respObj struct {
		ID                string `json:"id"`
		Status            string `json:"status"`
		IncompleteDetails *struct {
			Reason string `json:"reason"`
		} `json:"incomplete_details"`
		Error *struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
		Output []struct {
			Type      string `json:"type"`
			Role      string `json:"role"`
			Name      string `json:"name"`
			Arguments string `json:"arguments"`
			Input     string `json:"input"`
			CallID    string `json:"call_id"`
			Summary   []struct {
				Type string `json:"type"`
				Text string `json:"text"`
			} `json:"summary"`
			Content []struct {
				Type    string `json:"type"`
				Text    string `json:"text"`
				Refusal string `json:"refusal"`
			} `json:"content"`
		} `json:"output"`
		Usage responsesUsagePayload `json:"usage"`
	}

	if err := json.Unmarshal(respBytes, &respObj); err != nil {
		return nil, fmt.Errorf("failed to parse [%s] Responses response: %w", prov.Name, err)
	}
	if respObj.Status == "failed" {
		msg := "response failed"
		if respObj.Error != nil && respObj.Error.Message != "" {
			msg = respObj.Error.Message
		}
		return nil, fmt.Errorf("[%s] Responses API failed: %s", prov.Name, msg)
	}

	cached := respObj.Usage.cachedTokens()
	reasoningToks := respObj.Usage.reasoningTokens()
	result := &model.ModelResult{
		InputTokens:     respObj.Usage.InputTokens,
		OutputTokens:    respObj.Usage.OutputTokens,
		CachedTokens:    cached,
		ReasoningTokens: reasoningToks,
		CacheHit:        cached > 0,
		ProviderUsed:    prov.Name,
	}

	var textParts []string
	var reasoningParts []string
	hasRefusal := false
	for _, item := range respObj.Output {
		switch item.Type {
		case "reasoning":
			for _, s := range item.Summary {
				if s.Text != "" {
					reasoningParts = append(reasoningParts, s.Text)
				}
			}
			for _, c := range item.Content {
				if c.Text != "" {
					reasoningParts = append(reasoningParts, c.Text)
				}
			}
		case "message":
			for _, c := range item.Content {
				if c.Type == "refusal" {
					hasRefusal = true
					if c.Refusal != "" {
						textParts = append(textParts, c.Refusal)
					}
				}
				if c.Text != "" {
					textParts = append(textParts, c.Text)
				}
			}
		case "function_call":
			callID := item.CallID
			if callID == "" {
				callID = nextCallID()
			}
			args := item.Arguments
			if strings.TrimSpace(args) == "" {
				args = "{}"
			}
			result.ToolCalls = append(result.ToolCalls, model.OpenAIToolCall{
				ID:   callID,
				Type: "function",
				Function: model.OpenAIFunctionCallDesc{
					Name:      item.Name,
					Arguments: args,
				},
			})
		case "custom_tool_call":
			callID := item.CallID
			if callID == "" {
				callID = nextCallID()
			}
			argsBytes, _ := json.Marshal(map[string]string{"input": item.Input})
			result.ToolCalls = append(result.ToolCalls, model.OpenAIToolCall{
				ID:   callID,
				Type: "function",
				Function: model.OpenAIFunctionCallDesc{
					Name:      item.Name,
					Arguments: string(argsBytes),
				},
			})
		}
	}
	result.Text = strings.Join(textParts, "")
	result.ReasoningText = strings.Join(reasoningParts, "")

	switch {
	case respObj.Status == "incomplete":
		if respObj.IncompleteDetails != nil && respObj.IncompleteDetails.Reason == "content_filter" {
			result.FinishReason = "content_filter"
		} else {
			result.FinishReason = "length"
		}
	case hasRefusal && len(result.ToolCalls) == 0:
		result.FinishReason = "content_filter"
	case len(result.ToolCalls) > 0:
		result.FinishReason = "tool_calls"
	default:
		result.FinishReason = "stop"
	}

	return result, nil
}

func (a *OpenAIResponsesAdapter) ExecuteStream(ctx context.Context, client *http.Client, prov config.ProviderConfig, targetModel string, req model.CodexRequest, onChunk func(chunk model.StreamChunk) error) (*model.ModelResult, error) {
	targetURL := resolveResponsesURL(prov.BaseURL)

	payload := buildOpenAIResponsesPayloadWithBaseURL(prov.BaseURL, targetModel, req, true)
	bodyBytes, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}

	httpReq, err := http.NewRequestWithContext(ctx, "POST", targetURL, bytes.NewReader(bodyBytes))
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(prov.APIKey) != "" {
		httpReq.Header.Set("Authorization", "Bearer "+strings.TrimSpace(prov.APIKey))
	}
	httpReq.Header.Set("Content-Type", "application/json")
	applyForwardUserAgent(ctx, httpReq)
	ApplyOpenCodeGoHeaders(ctx, httpReq)
	httpReq.Header.Set("Accept", "text/event-stream")

	resp, err := client.Do(httpReq)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, newUpstreamHTTPError(resp, "[%s] Responses API stream returned HTTP %d: %s", prov.Name, resp.StatusCode, readUpstreamErrorBody(resp.Body))
	}

	result := &model.ModelResult{
		ProviderUsed: prov.Name,
	}
	var fullText strings.Builder
	var fullReasoning strings.Builder
	scanner := bufio.NewScanner(resp.Body)
	scanner.Buffer(make([]byte, 64*1024), 16*1024*1024)

	type pendingCall struct {
		id     string
		callID string
		typ    string
		name   string
		args   strings.Builder
		input  strings.Builder
		done   bool
	}
	var callOrder []string
	callsByItemID := map[string]*pendingCall{}

	emitCompletedCall := func(pc *pendingCall) error {
		if pc == nil || pc.done {
			return nil
		}
		pc.done = true
		callID := pc.callID
		if callID == "" {
			callID = nextCallID()
		}
		argsStr := pc.args.String()
		if pc.typ == "custom_tool_call" {
			b, _ := json.Marshal(map[string]string{"input": pc.input.String()})
			argsStr = string(b)
		} else {
			if strings.TrimSpace(argsStr) == "" {
				argsStr = "{}"
			}
			if !json.Valid([]byte(argsStr)) {
				return fmt.Errorf("upstream returned an incomplete tool call")
			}
		}
		tc := model.OpenAIToolCall{
			Index: len(result.ToolCalls),
			ID:    callID,
			Type:  "function",
			Function: model.OpenAIFunctionCallDesc{
				Name:      pc.name,
				Arguments: argsStr,
			},
		}
		result.ToolCalls = append(result.ToolCalls, tc)
		if onChunk != nil {
			if err := onChunk(model.StreamChunk{ToolCalls: []model.OpenAIToolCall{tc}}); err != nil {
				return err
			}
		}
		return nil
	}

	var currentEvent string
	completed := false
	isIncomplete := false
	incompleteReason := ""
	hasRefusal := false
	for scanner.Scan() {
		line := scanner.Text()
		if strings.TrimSpace(line) == "" {
			currentEvent = ""
			continue
		}
		if strings.HasPrefix(line, "event:") {
			currentEvent = strings.TrimSpace(strings.TrimPrefix(line, "event:"))
			continue
		}
		if !strings.HasPrefix(line, "data:") {
			continue
		}

		data := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
		if data == "[DONE]" {
			break
		}
		if data == "" {
			continue
		}

		var eventPayload struct {
			Type   string `json:"type"`
			ItemID string `json:"item_id"`
			Delta  string `json:"delta"`
			Error  *struct {
				Code    string `json:"code"`
				Message string `json:"message"`
			} `json:"error"`
			Item struct {
				ID        string `json:"id"`
				CallID    string `json:"call_id"`
				Type      string `json:"type"`
				Name      string `json:"name"`
				Arguments string `json:"arguments"`
				Input     string `json:"input"`
			} `json:"item"`
			Response struct {
				Status            string `json:"status"`
				IncompleteDetails *struct {
					Reason string `json:"reason"`
				} `json:"incomplete_details"`
				Error *struct {
					Code    string `json:"code"`
					Message string `json:"message"`
				} `json:"error"`
				Output []struct {
					ID        string `json:"id"`
					CallID    string `json:"call_id"`
					Type      string `json:"type"`
					Name      string `json:"name"`
					Arguments string `json:"arguments"`
					Input     string `json:"input"`
					Summary   []struct {
						Text string `json:"text"`
					} `json:"summary"`
					Content []struct {
						Type    string `json:"type"`
						Text    string `json:"text"`
						Refusal string `json:"refusal"`
					} `json:"content"`
				} `json:"output"`
				Usage responsesUsagePayload `json:"usage"`
			} `json:"response"`
		}
		if err := json.Unmarshal([]byte(data), &eventPayload); err != nil {
			continue
		}

		evType := eventPayload.Type
		if evType == "" {
			evType = currentEvent
		}
		if evType == "" && (eventPayload.Error != nil || eventPayload.Response.Error != nil) {
			evType = "error"
		}

		switch evType {
		case "response.output_text.delta":
			if eventPayload.Delta != "" {
				fullText.WriteString(eventPayload.Delta)
				if onChunk != nil {
					if err := onChunk(model.StreamChunk{Text: eventPayload.Delta}); err != nil {
						return nil, err
					}
				}
			}
		case "response.refusal.delta":
			hasRefusal = true
			if eventPayload.Delta != "" {
				fullText.WriteString(eventPayload.Delta)
				if onChunk != nil {
					if err := onChunk(model.StreamChunk{Text: eventPayload.Delta}); err != nil {
						return nil, err
					}
				}
			}
		case "response.reasoning_summary_text.delta", "response.reasoning_text.delta":
			if eventPayload.Delta != "" {
				fullReasoning.WriteString(eventPayload.Delta)
				if onChunk != nil {
					if err := onChunk(model.StreamChunk{ReasoningText: eventPayload.Delta}); err != nil {
						return nil, err
					}
				}
			}
		case "response.output_item.added":
			it := eventPayload.Item
			if (it.Type == "function_call" || it.Type == "custom_tool_call") && it.ID != "" {
				pc := &pendingCall{
					id:     it.ID,
					callID: it.CallID,
					typ:    it.Type,
					name:   it.Name,
				}
				if it.Arguments != "" {
					pc.args.WriteString(it.Arguments)
				}
				if it.Input != "" {
					pc.input.WriteString(it.Input)
				}
				callsByItemID[it.ID] = pc
				callOrder = append(callOrder, it.ID)
			}
		case "response.function_call_arguments.delta":
			if pc, ok := callsByItemID[eventPayload.ItemID]; ok && eventPayload.Delta != "" {
				pc.args.WriteString(eventPayload.Delta)
			}
		case "response.custom_tool_call_input.delta":
			if pc, ok := callsByItemID[eventPayload.ItemID]; ok && eventPayload.Delta != "" {
				pc.input.WriteString(eventPayload.Delta)
			}
		case "response.output_item.done":
			it := eventPayload.Item
			if it.Type == "function_call" || it.Type == "custom_tool_call" {
				pc, ok := callsByItemID[it.ID]
				if !ok {
					pc = &pendingCall{
						id:     it.ID,
						callID: it.CallID,
						typ:    it.Type,
						name:   it.Name,
					}
					if it.ID != "" {
						callsByItemID[it.ID] = pc
						callOrder = append(callOrder, it.ID)
					}
				}
				if it.CallID != "" {
					pc.callID = it.CallID
				}
				if it.Name != "" {
					pc.name = it.Name
				}
				if it.Arguments != "" {
					pc.args.Reset()
					pc.args.WriteString(it.Arguments)
				}
				if it.Input != "" {
					pc.input.Reset()
					pc.input.WriteString(it.Input)
				}
				if err := emitCompletedCall(pc); err != nil {
					return nil, err
				}
			}
		case "response.failed", "error":
			msg := "upstream response stream failed"
			if eventPayload.Response.Error != nil && eventPayload.Response.Error.Message != "" {
				msg = eventPayload.Response.Error.Message
			} else if eventPayload.Error != nil && eventPayload.Error.Message != "" {
				msg = eventPayload.Error.Message
			}
			return nil, fmt.Errorf("[%s] %s", prov.Name, msg)
		case "response.completed", "response.incomplete":
			completed = true
			if evType == "response.incomplete" || eventPayload.Response.Status == "incomplete" {
				isIncomplete = true
				if eventPayload.Response.IncompleteDetails != nil {
					incompleteReason = eventPayload.Response.IncompleteDetails.Reason
				}
			}
			// Fallback for upstreams that emit output only in the final completed snapshot without prior deltas.
			if len(eventPayload.Response.Output) > 0 {
				needReasoningFallback := fullReasoning.Len() == 0
				needTextFallback := fullText.Len() == 0
				for outIdx, outItem := range eventPayload.Response.Output {
					switch outItem.Type {
					case "reasoning":
						if needReasoningFallback {
							for _, s := range outItem.Summary {
								if s.Text != "" {
									fullReasoning.WriteString(s.Text)
									if onChunk != nil {
										if err := onChunk(model.StreamChunk{ReasoningText: s.Text}); err != nil {
											return nil, err
										}
									}
								}
							}
						}
					case "message":
						if needTextFallback {
							for _, c := range outItem.Content {
								if c.Type == "refusal" {
									hasRefusal = true
									if c.Refusal != "" {
										fullText.WriteString(c.Refusal)
										if onChunk != nil {
											if err := onChunk(model.StreamChunk{Text: c.Refusal}); err != nil {
												return nil, err
											}
										}
									}
								}
								if c.Text != "" {
									fullText.WriteString(c.Text)
									if onChunk != nil {
										if err := onChunk(model.StreamChunk{Text: c.Text}); err != nil {
											return nil, err
										}
									}
								}
							}
						}
					case "function_call", "custom_tool_call":
						alreadyTracked := false
						if outItem.ID != "" {
							_, alreadyTracked = callsByItemID[outItem.ID]
						}
						if !alreadyTracked && outItem.CallID != "" {
							for _, existing := range callsByItemID {
								if existing != nil && existing.callID == outItem.CallID {
									alreadyTracked = true
									break
								}
							}
						}
						if alreadyTracked {
							continue
						}
						key := outItem.ID
						if key == "" {
							key = outItem.CallID
						}
						if key == "" {
							key = fmt.Sprintf("completed_call_%d", outIdx)
						}
						if key != "" {
							if _, seen := callsByItemID[key]; !seen {
								pc := &pendingCall{
									id:     key,
									callID: outItem.CallID,
									typ:    outItem.Type,
									name:   outItem.Name,
								}
								pc.args.WriteString(outItem.Arguments)
								pc.input.WriteString(outItem.Input)
								callsByItemID[key] = pc
								callOrder = append(callOrder, key)
							}
						}
					}
				}
			}
		}

		u := eventPayload.Response.Usage
		if u.InputTokens > 0 {
			result.InputTokens = u.InputTokens
		}
		if u.OutputTokens > 0 {
			result.OutputTokens = u.OutputTokens
		}
		if cached := u.cachedTokens(); cached > 0 {
			result.CachedTokens = cached
			result.CacheHit = true
		}
		if rToks := u.reasoningTokens(); rToks > 0 {
			result.ReasoningTokens = rToks
		}
		currentEvent = ""
	}

	if err := scanner.Err(); err != nil {
		return nil, err
	}
	if !completed {
		return nil, fmt.Errorf("upstream stream ended before response.completed")
	}
	for _, id := range callOrder {
		if pc := callsByItemID[id]; pc != nil && !pc.done {
			if err := emitCompletedCall(pc); err != nil {
				return nil, err
			}
		}
	}
	switch {
	case isIncomplete:
		if incompleteReason == "content_filter" {
			result.FinishReason = "content_filter"
		} else {
			result.FinishReason = "length"
		}
	case hasRefusal && len(result.ToolCalls) == 0:
		result.FinishReason = "content_filter"
	case len(result.ToolCalls) > 0:
		result.FinishReason = "tool_calls"
	default:
		result.FinishReason = "stop"
	}

	result.Text = fullText.String()
	result.ReasoningText = fullReasoning.String()
	return result, nil
}
