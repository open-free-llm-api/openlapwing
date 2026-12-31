package adapter

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"

	"github.com/open-free-llm-api/lapwing/internal/config"
	"github.com/open-free-llm-api/lapwing/internal/model"
)

type OpenAICompatibleAdapter struct{}

// IsGroqGPTOSS reports whether the upstream target is an OpenAI gpt-oss model on Groq,
// which natively supports Groq's server-side {"type":"browser_search"} built-in tool.
func isGroqHost(baseURL string) bool {
	u, err := url.Parse(strings.TrimSpace(baseURL))
	if err != nil {
		return false
	}
	host := strings.ToLower(strings.TrimSuffix(u.Hostname(), "."))
	return host == "api.groq.com" || strings.HasSuffix(host, ".groq.com")
}

func IsGroqGPTOSS(baseURL, targetModel string) bool {
	if !strings.Contains(strings.ToLower(strings.TrimSpace(targetModel)), "gpt-oss") {
		return false
	}
	return isGroqHost(baseURL)
}

func resolveProviderChatBaseURL(prov config.ProviderConfig) string {
	pt := strings.ToLower(strings.TrimSpace(prov.Type))
	if pt == "seeapi" || pt == "see_api" {
		u := strings.TrimRight(strings.TrimSpace(prov.BaseURL), "/")
		if u == "" {
			return defaultSeeAPIBaseURL
		}
		if strings.HasSuffix(u, "/chat/completions") {
			return u
		}
		u = strings.TrimSuffix(u, "/responses")
		u = strings.TrimSuffix(u, "/generations")
		u = strings.TrimRight(u, "/")
		if !strings.HasSuffix(strings.ToLower(u), "/v1") {
			u += "/v1"
		}
		return u
	}
	return prov.BaseURL
}

func resolveChatCompletionsURL(baseURL string) string {
	if baseURL == "" {
		baseURL = "https://api.openai.com/v1"
	}
	baseURL = strings.TrimRight(baseURL, "/")
	if strings.HasSuffix(baseURL, "/chat/completions") {
		return baseURL
	}
	return baseURL + "/chat/completions"
}

func extractThoughtSignatureFromExtra(extra map[string]interface{}) string {
	if len(extra) == 0 {
		return ""
	}
	if googleMap, ok := extra["google"].(map[string]interface{}); ok {
		if sig, ok := googleMap["thought_signature"].(string); ok && sig != "" {
			return sig
		}
		if sig, ok := googleMap["thoughtSignature"].(string); ok && sig != "" {
			return sig
		}
	}
	if sig, ok := extra["thought_signature"].(string); ok && sig != "" {
		return sig
	}
	return ""
}

func mergeExtraContent(dst, src map[string]interface{}) map[string]interface{} {
	if len(src) == 0 {
		return dst
	}
	if dst == nil {
		dst = make(map[string]interface{}, len(src))
	}
	for k, v := range src {
		if srcSub, ok := v.(map[string]interface{}); ok {
			dstSub, _ := dst[k].(map[string]interface{})
			dst[k] = mergeExtraContent(dstSub, srcSub)
			continue
		}
		dst[k] = v
	}
	return dst
}

func rememberOpenAICompatToolSignatures(calls []model.OpenAIToolCall, providerName, modelName string) {
	for _, tc := range calls {
		if tc.ID == "" {
			continue
		}
		if sig := extractThoughtSignatureFromExtra(tc.ExtraContent); sig != "" {
			rememberGeminiCallWithOrigin(tc.ID, model.GeminiPart{
				ThoughtSignature: sig,
				FunctionCall: &model.GeminiFunctionCall{
					ID:   tc.ID,
					Name: tc.Function.Name,
				},
			}, providerName, modelName)
		}
	}
}

func SanitizeOpenAIFunctionName(name string) string {
	name = strings.TrimSpace(name)
	if name == "" {
		return "fn_unnamed"
	}
	var b strings.Builder
	for i, r := range name {
		isAlpha := (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z')
		isDigit := (r >= '0' && r <= '9')
		isAllowedSpecial := r == '_' || r == '-'

		if i == 0 {
			if isAlpha || r == '_' {
				b.WriteRune(r)
			} else if isDigit || isAllowedSpecial {
				b.WriteString("fn_")
				b.WriteRune(r)
			} else {
				b.WriteString("fn_")
			}
		} else {
			if isAlpha || isDigit || isAllowedSpecial {
				b.WriteRune(r)
			} else {
				b.WriteRune('_')
			}
		}
	}
	res := b.String()
	if len(res) > 64 {
		res = res[:64]
	}
	return res
}

func isOfficialOpenAIHost(baseURL string) bool {
	trimmed := strings.TrimSpace(baseURL)
	if trimmed == "" {
		return true
	}
	u, err := url.Parse(trimmed)
	if err != nil {
		return false
	}
	host := strings.ToLower(strings.TrimSuffix(u.Hostname(), "."))
	return host == "api.openai.com"
}

func isDeepSeekHost(baseURL string) bool {
	u, err := url.Parse(strings.TrimSpace(baseURL))
	if err != nil {
		return false
	}
	host := strings.ToLower(strings.TrimSuffix(u.Hostname(), "."))
	return host == "api.deepseek.com" || strings.HasSuffix(host, ".deepseek.com")
}

func isVolcengineArkHost(baseURL string) bool {
	u, err := url.Parse(strings.TrimSpace(baseURL))
	if err != nil {
		return false
	}
	host := strings.ToLower(strings.TrimSuffix(u.Hostname(), "."))
	return strings.HasSuffix(host, ".volces.com") || strings.HasSuffix(host, ".bytepluses.com")
}

func isDeepSeekModelName(modelName string) bool {
	return strings.Contains(strings.ToLower(strings.TrimSpace(modelName)), "deepseek")
}

func isDoubaoThinkingModelName(modelName string) bool {
	m := strings.ToLower(strings.TrimSpace(modelName))
	return strings.Contains(m, "doubao-seed") || strings.Contains(m, "ark-code")
}

// supportsDeepSeekNativeToolMedia reports whether the target endpoint natively accepts
// multimodal image parts inside role="tool" messages (DeepSeek V4.1-Flash / deepseek-flash
// on api.deepseek.com per https://api-docs.deepseek.com/guides/vision/).
func supportsDeepSeekNativeToolMedia(baseURL, targetModel string) bool {
	return isDeepSeekHost(baseURL) && config.InferModelSupportsVision(targetModel)
}

func supportsChatReasoningEffort(baseURL, targetModel string) bool {
	m := strings.ToLower(strings.TrimSpace(targetModel))
	if idx := strings.LastIndex(m, "/"); idx != -1 {
		m = m[idx+1:]
	}
	if isOpenAIReasoningModelName(m) {
		return true
	}
	if isOfficialOpenAIHost(baseURL) && strings.TrimSpace(baseURL) != "" {
		return false
	}
	for _, nonReasoning := range []string{"gpt-4o", "gpt-4-turbo", "gpt-4.1", "gpt-4.5", "gpt-3.5", "deepseek-coder", "deepseek-v2"} {
		if strings.HasPrefix(m, nonReasoning) {
			return false
		}
	}
	return true
}

func normalizeOpenAIModelEffort(targetModel, effort string) string {
	m := strings.ToLower(strings.TrimSpace(targetModel))
	if idx := strings.LastIndex(m, "/"); idx != -1 {
		m = m[idx+1:]
	}
	eff := strings.ToLower(strings.TrimSpace(effort))
	if eff == "off" || eff == "0" {
		eff = "none"
	}
	switch {
	case strings.HasPrefix(m, "o1"), strings.HasPrefix(m, "o3"), strings.HasPrefix(m, "o4"):
		switch eff {
		case "none", "minimal", "low":
			return "low"
		case "medium":
			return "medium"
		case "high", "xhigh", "max":
			return "high"
		}
	case strings.HasPrefix(m, "gpt-6"):
		return eff
	case strings.HasPrefix(m, "gpt-5.1"), strings.HasPrefix(m, "gpt-5.2"), strings.HasPrefix(m, "gpt-5.3"), strings.HasPrefix(m, "gpt-5.4"), strings.Contains(m, "codex"):
		if eff == "max" {
			return "xhigh"
		}
		return eff
	case strings.HasPrefix(m, "gpt-5"):
		if eff == "none" {
			return "minimal"
		}
		if eff == "xhigh" || eff == "max" {
			return "high"
		}
		return eff
	}
	return eff
}

func parseFlexibleChatContent(raw json.RawMessage) (text string, reasoning string) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return "", ""
	}
	var s string
	if err := json.Unmarshal(trimmed, &s); err == nil {
		return s, ""
	}
	var parts []map[string]interface{}
	if err := json.Unmarshal(trimmed, &parts); err == nil {
		var textBuf, reasonBuf strings.Builder
		for _, p := range parts {
			pType, _ := p["type"].(string)
			switch pType {
			case "thinking", "reasoning":
				if th, ok := p["thinking"].(string); ok && th != "" {
					reasonBuf.WriteString(th)
				} else if rt, ok := p["text"].(string); ok && rt != "" {
					reasonBuf.WriteString(rt)
				}
			case "refusal":
				if rf, ok := p["refusal"].(string); ok && rf != "" {
					textBuf.WriteString(rf)
				}
			default:
				if t, ok := p["text"].(string); ok && t != "" {
					textBuf.WriteString(t)
				}
			}
		}
		return textBuf.String(), reasonBuf.String()
	}
	return "", ""
}

func extractNonTextToolMediaParts(parts []map[string]interface{}) (mediaParts []map[string]interface{}, inlinedTexts []string) {
	converted := model.ConvertPartsToOpenAIChatContent(parts)
	for _, p := range converted {
		pType, _ := p["type"].(string)
		if pType == "text" {
			if t, _ := p["text"].(string); strings.HasPrefix(t, "[File: ") || strings.HasPrefix(t, "[Attached File:") {
				inlinedTexts = append(inlinedTexts, t)
			}
			continue
		}
		mediaParts = append(mediaParts, p)
	}
	return mediaParts, inlinedTexts
}

func isDeepSeekReasoningTarget(baseURL, targetModel, effort string) bool {
	eff := strings.ToLower(strings.TrimSpace(effort))
	if eff == "none" || eff == "off" || eff == "0" {
		return false
	}
	lowerModel := strings.ToLower(strings.TrimSpace(targetModel))
	// DeepSeek V4 (deepseek-v4*, deepseek-flash*), V3.2 thinking, R1, and deepseek-reasoner enable thinking mode by default.
	for _, tok := range []string{"deepseek-reasoner", "deepseek-r1", "deepseek-v4", "deepseek-flash", "deepseek-v3.2"} {
		if strings.Contains(lowerModel, tok) {
			return true
		}
	}
	if strings.Contains(lowerModel, "deepseek") && (strings.Contains(lowerModel, "thinking") || eff != "") {
		return true
	}
	if u, err := url.Parse(strings.TrimSpace(baseURL)); err == nil {
		host := strings.ToLower(strings.TrimSuffix(u.Hostname(), "."))
		if (host == "api.deepseek.com" || strings.HasSuffix(host, ".deepseek.com")) &&
			!strings.Contains(lowerModel, "deepseek-chat") &&
			!strings.Contains(lowerModel, "deepseek-coder") &&
			!strings.Contains(lowerModel, "deepseek-v2") {
			return true
		}
	}
	return false
}

func normalizeOpenAIChatMessages(rawMsgs []model.ChatMessage, targetModel string) []model.ChatMessage {
	return normalizeOpenAIChatMessagesForProvider(rawMsgs, "", targetModel, nil)
}

func normalizeOpenAIChatMessagesForProvider(rawMsgs []model.ChatMessage, providerName, targetModel string, origToSanitized map[string]string) []model.ChatMessage {
	return normalizeOpenAIChatMessagesWithTarget(rawMsgs, providerName, "https://chat.compat.local/v1", targetModel, "", false, origToSanitized)
}

func normalizeOpenAIChatMessagesWithTarget(rawMsgs []model.ChatMessage, providerName, baseURL, targetModel, effort string, hasTools bool, origToSanitized map[string]string) []model.ChatMessage {
	if len(rawMsgs) == 0 {
		return rawMsgs
	}
	cleanTarget := NormalizeModel(targetModel)
	isGeminiTarget := strings.Contains(strings.ToLower(targetModel), "gemini")
	stripReasoning := (isOfficialOpenAIHost(baseURL) && strings.TrimSpace(baseURL) != "") || isGroqHost(baseURL)
	if strings.TrimSpace(baseURL) == "" && !isDeepSeekModelName(targetModel) && !isDoubaoThinkingModelName(targetModel) {
		stripReasoning = true
	}
	requireReasoningField := !stripReasoning && (isDeepSeekReasoningTarget(baseURL, targetModel, effort) ||
		(isVolcengineArkHost(baseURL) && isDoubaoThinkingModelName(targetModel) && effort != "none" && effort != "off" && effort != "0"))
	allowNativeToolMedia := supportsDeepSeekNativeToolMedia(baseURL, targetModel)
	rewriteDeveloperRole := strings.TrimSpace(baseURL) != "" && !isOfficialOpenAIHost(baseURL)
	hasToolHistory := hasTools
	if !hasToolHistory {
		for _, m := range rawMsgs {
			if len(m.ToolCalls) > 0 || m.Role == "tool" {
				hasToolHistory = true
				break
			}
		}
	}
	merged := make([]model.ChatMessage, 0, len(rawMsgs)+2)
	var pendingToolMedia []map[string]interface{}
	flushPendingToolMedia := func() {
		if len(pendingToolMedia) == 0 {
			return
		}
		userParts := make([]map[string]interface{}, 0, len(pendingToolMedia)+1)
		userParts = append(userParts, map[string]interface{}{
			"type": "text",
			"text": "[Media returned by preceding tool execution]",
		})
		userParts = append(userParts, pendingToolMedia...)
		merged = append(merged, model.ChatMessage{
			Role:    "user",
			Content: "[Media returned by preceding tool execution]",
			Parts:   userParts,
		})
		pendingToolMedia = nil
	}
	for msgIdx, m := range rawMsgs {
		msg := m
		if msg.Role != "tool" {
			flushPendingToolMedia()
		}
		if msg.Role == "developer" && rewriteDeveloperRole {
			msg.Role = "system"
		}
		if msg.Role == "assistant" && len(msg.Parts) > 0 {
			// OpenAI Chat & DeepSeek reject image/file parts inside assistant messages (HTTP 400).
			msg.Parts = nil
		}
		if msg.Role == "tool" && len(msg.Parts) > 0 {
			mediaParts, inlinedTexts := extractNonTextToolMediaParts(msg.Parts)
			if len(inlinedTexts) > 0 {
				joined := strings.Join(inlinedTexts, "\n")
				if strings.TrimSpace(msg.Content) == "" || msg.Content == "[Media attached in tool output]" {
					msg.Content = joined
				} else {
					msg.Content = msg.Content + "\n" + joined
				}
			}
			if allowNativeToolMedia {
				// DeepSeek vision models natively support image_url parts (not PDF file blocks) inside role="tool"
				// per https://api-docs.deepseek.com/guides/vision. Skip synthesized placeholder text when building tParts.
				var imgOnly []map[string]interface{}
				for _, mp := range mediaParts {
					if mpType, _ := mp["type"].(string); mpType == "image_url" {
						imgOnly = append(imgOnly, mp)
					}
				}
				if len(imgOnly) > 0 {
					tParts := make([]map[string]interface{}, 0, len(imgOnly)+1)
					if strings.TrimSpace(msg.Content) != "" && msg.Content != "[Media attached in tool output]" {
						tParts = append(tParts, map[string]interface{}{"type": "text", "text": msg.Content})
					}
					tParts = append(tParts, imgOnly...)
					msg.Parts = tParts
					msg.AllowToolMediaParts = true
				} else {
					msg.Parts = nil
				}
			} else {
				// OpenAI ChatCompletionToolMessageParam only permits string/text in role="tool";
				// defer image_url and file parts to an immediately following user message after all sibling tool responses.
				if len(mediaParts) > 0 {
					pendingToolMedia = append(pendingToolMedia, mediaParts...)
				}
				msg.Parts = nil
				msg.AllowToolMediaParts = false
			}
		}
		if msg.Role == "assistant" && msg.ReasoningContent == "" && !stripReasoning {
			if len(msg.ToolCalls) > 0 {
				for _, tc := range msg.ToolCalls {
					if recalled := recalledToolCallReasoning(tc.ID, providerName, targetModel); recalled != "" {
						msg.ReasoningContent = recalled
						break
					}
				}
			} else if key := assistantTextReasoningKey(rawMsgs[:msgIdx], msg.Content); key != "" {
				if recalled := recalledToolCallReasoning(key, providerName, targetModel); recalled != "" {
					msg.ReasoningContent = recalled
				}
			}
		}
		if len(msg.ToolCalls) > 0 {
			copiedCalls := make([]model.OpenAIToolCall, len(msg.ToolCalls))
			copy(copiedCalls, msg.ToolCalls)
			if isGeminiTarget {
				for i := range copiedCalls {
					if extractThoughtSignatureFromExtra(copiedCalls[i].ExtraContent) != "" {
						continue
					}
					saved, savedProv, savedMdl := recalledGeminiCallWithOrigin(copiedCalls[i].ID)
					sameOrigin := (providerName == "" || savedProv == "" || savedProv == providerName) &&
						(savedMdl == "" || savedMdl == cleanTarget)
					if sameOrigin && saved.ThoughtSignature != "" {
						copiedCalls[i].ExtraContent = map[string]interface{}{
							"google": map[string]interface{}{
								"thought_signature": saved.ThoughtSignature,
							},
						}
					}
				}
			} else {
				for i := range copiedCalls {
					copiedCalls[i].ExtraContent = nil
				}
			}
			if len(origToSanitized) > 0 {
				for i := range copiedCalls {
					if san, ok := origToSanitized[copiedCalls[i].Function.Name]; ok {
						copiedCalls[i].Function.Name = san
					}
				}
			}
			msg.ToolCalls = copiedCalls
		}

		// Merge adjacent assistant turns when either carries tool_calls so tool responses immediately follow.
		if len(merged) > 0 &&
			merged[len(merged)-1].Role == "assistant" &&
			msg.Role == "assistant" &&
			(len(merged[len(merged)-1].ToolCalls) > 0 || len(msg.ToolCalls) > 0) {
			prev := &merged[len(merged)-1]
			if msg.Content != "" {
				if prev.Content == "" {
					prev.Content = msg.Content
				} else {
					prev.Content = prev.Content + "\n" + msg.Content
				}
			}
			if msg.ReasoningContent != "" && !stripReasoning {
				if prev.ReasoningContent == "" {
					prev.ReasoningContent = msg.ReasoningContent
				} else {
					prev.ReasoningContent = prev.ReasoningContent + "\n" + msg.ReasoningContent
				}
			}
			if len(msg.Parts) > 0 {
				prev.Parts = append(prev.Parts, msg.Parts...)
			}
			if len(msg.ToolCalls) > 0 {
				prev.ToolCalls = append(prev.ToolCalls, msg.ToolCalls...)
			}
			continue
		}

		// Merge adjacent multimodal user turns split from flat Responses API input.
		if len(merged) > 0 &&
			merged[len(merged)-1].Role == "user" &&
			msg.Role == "user" &&
			len(merged[len(merged)-1].Parts) > 0 &&
			len(msg.Parts) > 0 {
			prev := &merged[len(merged)-1]
			prev.Parts = append(prev.Parts, msg.Parts...)
			if msg.Content != "" {
				if prev.Content == "" {
					prev.Content = msg.Content
				} else {
					prev.Content = prev.Content + "\n" + msg.Content
				}
			}
			continue
		}
		if stripReasoning {
			msg.ReasoningContent = ""
			msg.ForceEmptyReasoning = false
		} else if msg.Role == "assistant" && requireReasoningField && hasToolHistory && msg.ReasoningContent == "" {
			msg.ForceEmptyReasoning = true
		}
		merged = append(merged, msg)
	}
	flushPendingToolMedia()
	return merged
}

func buildOpenAIChatPayload(targetModel string, req model.CodexRequest, stream bool) map[string]interface{} {
	return buildOpenAIChatPayloadForProvider("", targetModel, req, stream)
}

func buildOpenAIChatPayloadForProvider(providerName, targetModel string, req model.CodexRequest, stream bool) map[string]interface{} {
	payload, _ := buildOpenAIChatPayloadWithOptions(providerName, targetModel, req, stream)
	return payload
}

func buildOpenAIChatPayloadWithOptions(providerName, targetModel string, req model.CodexRequest, stream bool) (map[string]interface{}, map[string]string) {
	return buildOpenAIChatPayloadWithTarget(providerName, "", targetModel, req, stream)
}

func buildOpenAIChatPayloadWithTarget(providerName, baseURL, targetModel string, req model.CodexRequest, stream bool) (map[string]interface{}, map[string]string) {
	origToSanitized := make(map[string]string)
	sanitizedToOrig := make(map[string]string)
	usedSanitized := make(map[string]bool)

	for _, t := range req.Tools {
		fnName := strings.TrimSpace(t.Function.Name)
		if fnName == "" {
			continue
		}
		if _, exists := origToSanitized[fnName]; exists {
			continue
		}
		san := SanitizeOpenAIFunctionName(fnName)
		if usedSanitized[san] {
			for suffix := 2; ; suffix++ {
				cand := fmt.Sprintf("%s_%d", san, suffix)
				if len(cand) > 64 {
					cand = fmt.Sprintf("%.*s_%d", 64-len(fmt.Sprintf("_%d", suffix)), san, suffix)
				}
				if !usedSanitized[cand] {
					san = cand
					break
				}
			}
		}
		usedSanitized[san] = true
		origToSanitized[fnName] = san
		sanitizedToOrig[san] = fnName
	}

	effort := strings.ToLower(strings.TrimSpace(req.ReasoningEffort))
	if effort == "" && len(req.Reasoning) > 0 {
		var rObj struct {
			Effort string `json:"effort"`
		}
		if json.Unmarshal(req.Reasoning, &rObj) == nil && rObj.Effort != "" {
			effort = strings.ToLower(strings.TrimSpace(rObj.Effort))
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
	if IsProbeRequest(req) {
		if isOpenAIReasoningModelName(targetModel) || effort != "" {
			effort = "low"
		}
	}

	forcesToolChoice := false
	if len(req.Tools) > 0 && len(req.ToolChoice) > 0 {
		var tcStr string
		var tcObj struct {
			Type     string `json:"type"`
			Name     string `json:"name"`
			Function *struct {
				Name string `json:"name"`
			} `json:"function"`
		}
		if json.Unmarshal(req.ToolChoice, &tcStr) == nil {
			if tcStr == "required" {
				forcesToolChoice = true
			}
		} else if json.Unmarshal(req.ToolChoice, &tcObj) == nil {
			if tcObj.Type == "required" || tcObj.Type == "any" || tcObj.Name != "" || (tcObj.Function != nil && tcObj.Function.Name != "") {
				forcesToolChoice = true
			}
		}
	}

	lowerTarget := strings.ToLower(strings.TrimSpace(targetModel))
	isDSHost := isDeepSeekHost(baseURL)
	isArkHost := isVolcengineArkHost(baseURL)
	isDSModel := isDeepSeekModelName(lowerTarget)
	isDoubaoThinking := isDoubaoThinkingModelName(lowerTarget)

	// DeepSeek thinking mode rejects tool_choice="required" or named function with HTTP 400 unless thinking is disabled.
	forceDisableThinking := false
	if forcesToolChoice && (isDSHost || isDSModel || (isArkHost && isDoubaoThinking)) &&
		!strings.Contains(lowerTarget, "deepseek-reasoner") && !strings.Contains(lowerTarget, "deepseek-r1") {
		forceDisableThinking = true
		effort = "none"
	}

	messages := normalizeOpenAIChatMessagesWithTarget(RequestMessages(req), providerName, baseURL, targetModel, effort, len(req.Tools) > 0, origToSanitized)

	payload := map[string]interface{}{
		"model":    targetModel,
		"messages": messages,
		"stream":   stream,
	}
	if stream {
		payload["stream_options"] = map[string]interface{}{
			"include_usage": true,
		}
	}

	isReasoning := isOpenAIReasoningModelName(targetModel)
	if req.MaxOutputTokens > 0 {
		if isReasoning {
			payload["max_completion_tokens"] = req.MaxOutputTokens
		} else {
			payload["max_tokens"] = req.MaxOutputTokens
		}
	} else if req.MaxCompletionTokens > 0 {
		if isDSHost {
			// Official DeepSeek Chat API documents max_tokens ([1, 393216]), not max_completion_tokens.
			payload["max_tokens"] = req.MaxCompletionTokens
		} else {
			payload["max_completion_tokens"] = req.MaxCompletionTokens
		}
	} else if req.MaxTokens > 0 {
		if isReasoning {
			payload["max_completion_tokens"] = req.MaxTokens
		} else {
			payload["max_tokens"] = req.MaxTokens
		}
	}
	if IsProbeRequest(req) {
		if isReasoning {
			delete(payload, "max_tokens")
			payload["max_completion_tokens"] = 16
		} else {
			delete(payload, "max_completion_tokens")
			payload["max_tokens"] = 4
		}
	}

	normEffort := effort
	if isReasoning {
		normEffort = normalizeOpenAIModelEffort(targetModel, effort)
	}
	openAIReasoningActive := isReasoning && normEffort != "none"
	if req.TopP != nil && !openAIReasoningActive {
		payload["top_p"] = *req.TopP
	}

	if len(req.Tools) > 0 {
		var validTools []model.OpenAITool
		hasWebSearch := false
		for _, t := range req.Tools {
			if t.Type == "web_search" || t.Type == "google_search" || strings.HasPrefix(t.Type, "web_search_preview") {
				hasWebSearch = true
				continue
			}
			if strings.TrimSpace(t.Function.Name) == "" {
				continue
			}
			cleanTool := t
			if san, ok := origToSanitized[cleanTool.Function.Name]; ok {
				cleanTool.Function.Name = san
			}
			if cleanTool.Type == "custom" && cleanTool.Function.Parameters == nil {
				cleanTool.Function.Parameters = cleanTool.SynthesizedCustomParameters()
			} else if cleanTool.Function.Parameters == nil {
				cleanTool.Function.Parameters = map[string]interface{}{
					"type":       "object",
					"properties": map[string]interface{}{},
				}
			}
			validTools = append(validTools, cleanTool)
		}
		if len(validTools) > 0 {
			payload["tools"] = validTools
			if len(req.ToolChoice) > 0 {
				var choice struct {
					Type     string `json:"type"`
					Name     string `json:"name"`
					Function *struct {
						Name string `json:"name"`
					} `json:"function"`
				}
				if json.Unmarshal(req.ToolChoice, &choice) == nil && choice.Type != "" {
					chosenName := choice.Name
					if chosenName == "" && choice.Function != nil {
						chosenName = choice.Function.Name
					}
					if chosenName != "" {
						if san, ok := origToSanitized[chosenName]; ok {
							chosenName = san
						}
						payload["tool_choice"] = map[string]interface{}{
							"type":     "function",
							"function": map[string]string{"name": chosenName},
						}
					} else if choice.Function == nil && (choice.Type == "auto" || choice.Type == "none" || choice.Type == "required") {
						payload["tool_choice"] = choice.Type
					} else {
						payload["tool_choice"] = req.ToolChoice
					}
				} else {
					payload["tool_choice"] = req.ToolChoice
				}
			}
		} else if hasWebSearch && IsGroqGPTOSS(baseURL, targetModel) && len(req.ResponseFormat) == 0 && len(req.Text) == 0 {
			// Groq gpt-oss models support server-side browser_search (incompatible with response_format).
			// Honor explicit tool_choice="none" by leaving tools omitted; otherwise send browser_search
			// so Groq does not reject a search prompt with "Tool choice is none, but model called a tool".
			explicitNone := false
			forwardedChoice := ""
			if len(req.ToolChoice) > 0 {
				var choiceStr string
				var choiceObj struct {
					Type string `json:"type"`
				}
				if json.Unmarshal(req.ToolChoice, &choiceStr) == nil {
					switch choiceStr {
					case "none":
						explicitNone = true
					case "auto", "required":
						forwardedChoice = choiceStr
					}
				} else if json.Unmarshal(req.ToolChoice, &choiceObj) == nil {
					switch choiceObj.Type {
					case "none":
						explicitNone = true
					case "auto", "required":
						forwardedChoice = choiceObj.Type
					}
				}
			}
			if !explicitNone {
				payload["tools"] = []map[string]interface{}{{"type": "browser_search"}}
				if forwardedChoice != "" {
					payload["tool_choice"] = forwardedChoice
				}
			}
		}
	}

	kimiFixedTemp := strings.Contains(lowerTarget, "kimi-k3") || strings.Contains(lowerTarget, "kimi-k2.5") || strings.Contains(lowerTarget, "kimi-k2-5")
	if req.Temperature != nil && !openAIReasoningActive {
		if !(kimiFixedTemp && *req.Temperature != 1.0) {
			payload["temperature"] = *req.Temperature
		}
	}

	if len(req.ResponseFormat) > 0 {
		var rf interface{}
		if json.Unmarshal(req.ResponseFormat, &rf) == nil && rf != nil {
			payload["response_format"] = rf
		}
	} else if len(req.Text) > 0 {
		var textCfg struct {
			Format map[string]interface{} `json:"format"`
		}
		if json.Unmarshal(req.Text, &textCfg) == nil && textCfg.Format != nil {
			fType, _ := textCfg.Format["type"].(string)
			switch fType {
			case "json_object", "text":
				payload["response_format"] = map[string]interface{}{"type": fType}
			case "json_schema":
				jsObj := map[string]interface{}{}
				for _, k := range []string{"name", "schema", "strict", "description"} {
					if v, ok := textCfg.Format[k]; ok {
						jsObj[k] = v
					}
				}
				if _, ok := jsObj["name"]; !ok {
					jsObj["name"] = "response"
				}
				payload["response_format"] = map[string]interface{}{
					"type":        "json_schema",
					"json_schema": jsObj,
				}
			}
		}
	} else if len(req.OutputConfig) > 0 {
		var oc struct {
			Format map[string]interface{} `json:"format"`
		}
		if json.Unmarshal(req.OutputConfig, &oc) == nil && oc.Format != nil {
			if fType, _ := oc.Format["type"].(string); fType == "json_schema" {
				jsObj := map[string]interface{}{"name": "response"}
				if sc, ok := oc.Format["schema"]; ok {
					jsObj["schema"] = sc
				}
				payload["response_format"] = map[string]interface{}{
					"type":        "json_schema",
					"json_schema": jsObj,
				}
			}
		}
	}

	// OpenAI reasoning models (o1, o3, o4, and reasoning-active gpt-5) reject the "stop" parameter with HTTP 400
	// ("Unsupported parameter: 'stop' is not supported with this model", see https://platform.openai.com/docs/guides/reasoning
	// and https://platform.openai.com/docs/api-reference/chat/create); strip vendor prefixes (e.g. "openai/o3" on OpenRouter)
	// before matching. Volcengine Ark Doubao-Seed also disallows stop sequences while deep thinking is active
	// (https://www.volcengine.com/docs/82379).
	bareTarget := lowerTarget
	if idx := strings.LastIndex(bareTarget, "/"); idx != -1 {
		bareTarget = bareTarget[idx+1:]
	}
	doubaoThinkingActive := isArkHost && isDoubaoThinking && !forceDisableThinking && effort != "none" && effort != "off" && effort != "0"
	openAINoStop := isReasoning && (strings.HasPrefix(bareTarget, "o1") || strings.HasPrefix(bareTarget, "o3") || strings.HasPrefix(bareTarget, "o4") || (strings.HasPrefix(bareTarget, "gpt-5") && normEffort != "none"))
	if !openAINoStop && !doubaoThinkingActive {
		maxStops := 4
		if (isDSHost || isArkHost) && strings.Contains(lowerTarget, "deepseek-v4") {
			maxStops = 16
		} else if isArkHost && strings.Contains(lowerTarget, "doubao-seed") && strings.Contains(lowerTarget, "turbo") {
			maxStops = 64
		}
		if len(req.StopSequences) > 0 {
			stops := req.StopSequences
			if len(stops) > maxStops {
				stops = stops[:maxStops]
			}
			payload["stop"] = stops
		} else if len(req.Stop) > 0 {
			var stStr string
			var stArr []string
			if json.Unmarshal(req.Stop, &stStr) == nil && stStr != "" {
				payload["stop"] = stStr
			} else if json.Unmarshal(req.Stop, &stArr) == nil && len(stArr) > 0 {
				if len(stArr) > maxStops {
					stArr = stArr[:maxStops]
				}
				payload["stop"] = stArr
			}
		}
	}

	if forceDisableThinking {
		payload["thinking"] = map[string]interface{}{"type": "disabled"}
	} else if isDoubaoThinking {
		// Volcengine Doubao-Seed accepts thinking.type="enabled"|"disabled" and reasoning_effort in minimal|low|medium|high ("none" is invalid).
		switch effort {
		case "none", "off", "0":
			payload["thinking"] = map[string]interface{}{"type": "disabled"}
		case "minimal", "low", "medium", "high":
			payload["thinking"] = map[string]interface{}{"type": "enabled"}
			payload["reasoning_effort"] = effort
		case "xhigh", "max":
			payload["thinking"] = map[string]interface{}{"type": "enabled"}
			payload["reasoning_effort"] = "high"
		}
	} else if isDSHost || (isArkHost && isDSModel) {
		// DeepSeek Chat API supports thinking: {"type":"enabled"|"disabled"} and reasoning_effort: none|low|high|max.
		switch effort {
		case "none", "off", "0":
			if !strings.Contains(lowerTarget, "deepseek-reasoner") && !strings.Contains(lowerTarget, "deepseek-r1") {
				payload["thinking"] = map[string]interface{}{"type": "disabled"}
				if strings.Contains(lowerTarget, "deepseek-v4") || strings.Contains(lowerTarget, "deepseek-flash") {
					payload["reasoning_effort"] = "none"
				}
			}
		case "minimal", "low":
			if strings.Contains(lowerTarget, "deepseek-chat") {
				payload["thinking"] = map[string]interface{}{"type": "enabled"}
			} else {
				payload["reasoning_effort"] = "low"
			}
		case "medium", "high", "xhigh":
			if strings.Contains(lowerTarget, "deepseek-chat") {
				payload["thinking"] = map[string]interface{}{"type": "enabled"}
			} else {
				payload["reasoning_effort"] = "high"
			}
		case "max":
			if strings.Contains(lowerTarget, "deepseek-chat") {
				payload["thinking"] = map[string]interface{}{"type": "enabled"}
			} else {
				payload["reasoning_effort"] = "max"
			}
		}
	} else if effort != "" && supportsChatReasoningEffort(baseURL, targetModel) {
		if isReasoning {
			payload["reasoning_effort"] = normEffort
		} else {
			payload["reasoning_effort"] = effort
		}
	}

	return payload, sanitizedToOrig
}

func (a *OpenAICompatibleAdapter) Execute(ctx context.Context, client *http.Client, prov config.ProviderConfig, targetModel string, req model.CodexRequest) (*model.ModelResult, error) {
	targetURL := resolveChatCompletionsURL(resolveProviderChatBaseURL(prov))

	payload, nameMap := buildOpenAIChatPayloadWithTarget(prov.Name, prov.BaseURL, targetModel, req, false)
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
		return nil, newUpstreamHTTPError(resp, "[%s] returned HTTP %d: %s", prov.Name, resp.StatusCode, readUpstreamErrorBody(resp.Body))
	}
	respBytes, err := readUpstreamBody(resp.Body, maxUpstreamResponseBytes)
	if err != nil {
		return nil, fmt.Errorf("[%s] failed to read response: %w", prov.Name, err)
	}

	if err := checkUpstreamJSON(respBytes); err != nil {
		return nil, err
	}
	var chatResp struct {
		Choices []struct {
			FinishReason string `json:"finish_reason"`
			Message      struct {
				Role             string                 `json:"role"`
				Content          json.RawMessage        `json:"content"`
				Refusal          string                 `json:"refusal"`
				ReasoningContent string                 `json:"reasoning_content"`
				Reasoning        string                 `json:"reasoning"`
				ToolCalls        []model.OpenAIToolCall `json:"tool_calls"`
			} `json:"message"`
		} `json:"choices"`
		Usage struct {
			PromptTokens        int `json:"prompt_tokens"`
			CompletionTokens    int `json:"completion_tokens"`
			PromptTokensDetails struct {
				CachedTokens int `json:"cached_tokens"`
			} `json:"prompt_tokens_details"`
			CompletionTokensDetails struct {
				ReasoningTokens int `json:"reasoning_tokens"`
			} `json:"completion_tokens_details"`
		} `json:"usage"`
	}

	if err := json.Unmarshal(respBytes, &chatResp); err != nil {
		return nil, fmt.Errorf("failed to parse [%s] response: %w", prov.Name, err)
	}

	result := &model.ModelResult{
		InputTokens:     chatResp.Usage.PromptTokens,
		OutputTokens:    chatResp.Usage.CompletionTokens,
		CachedTokens:    chatResp.Usage.PromptTokensDetails.CachedTokens,
		ReasoningTokens: chatResp.Usage.CompletionTokensDetails.ReasoningTokens,
		CacheHit:        chatResp.Usage.PromptTokensDetails.CachedTokens > 0,
		ProviderUsed:    prov.Name,
	}

	if len(chatResp.Choices) > 0 {
		msg := chatResp.Choices[0].Message
		parsedText, parsedReasoning := parseFlexibleChatContent(msg.Content)
		if parsedText == "" && msg.Refusal != "" {
			parsedText = msg.Refusal
		}
		result.Text = parsedText
		if msg.ReasoningContent != "" {
			result.ReasoningText = msg.ReasoningContent
		} else if msg.Reasoning != "" {
			result.ReasoningText = msg.Reasoning
		} else if parsedReasoning != "" {
			result.ReasoningText = parsedReasoning
		}
		for i := range msg.ToolCalls {
			if orig, ok := nameMap[msg.ToolCalls[i].Function.Name]; ok {
				msg.ToolCalls[i].Function.Name = orig
			}
			if msg.ToolCalls[i].ID == "" {
				msg.ToolCalls[i].ID = nextCallID()
			}
			if msg.ToolCalls[i].Type == "" {
				msg.ToolCalls[i].Type = "function"
			}
			if strings.TrimSpace(msg.ToolCalls[i].Function.Arguments) == "" {
				msg.ToolCalls[i].Function.Arguments = "{}"
			}
		}
		result.ToolCalls = msg.ToolCalls
		rememberOpenAICompatToolSignatures(result.ToolCalls, prov.Name, targetModel)
		rememberAssistantReasoning(RequestMessages(req), result.ToolCalls, result.Text, result.ReasoningText, prov.Name, targetModel)
		if chatResp.Choices[0].FinishReason != "" {
			rLower := strings.ToLower(chatResp.Choices[0].FinishReason)
			if rLower == "function_call" || rLower == "tool_use" {
				rLower = "tool_calls"
			}
			result.FinishReason = rLower
		}
		if len(result.ToolCalls) > 0 && (result.FinishReason == "" || result.FinishReason == "stop") {
			result.FinishReason = "tool_calls"
		}
	}

	return result, nil
}

func (a *OpenAICompatibleAdapter) ExecuteStream(ctx context.Context, client *http.Client, prov config.ProviderConfig, targetModel string, req model.CodexRequest, onChunk func(chunk model.StreamChunk) error) (*model.ModelResult, error) {
	targetURL := resolveChatCompletionsURL(resolveProviderChatBaseURL(prov))

	payload, nameMap := buildOpenAIChatPayloadWithTarget(prov.Name, prov.BaseURL, targetModel, req, true)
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
		return nil, newUpstreamHTTPError(resp, "[%s] returned HTTP %d: %s", prov.Name, resp.StatusCode, readUpstreamErrorBody(resp.Body))
	}

	finalRes := &model.ModelResult{
		ProviderUsed: prov.Name,
	}

	scanner := bufio.NewScanner(resp.Body)
	scanner.Buffer(make([]byte, 4096), 16*1024*1024)
	positions := map[int]int{}
	positionsByID := map[string]int{}
	completed := false
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if !strings.HasPrefix(line, "data:") {
			continue
		}
		raw := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
		if raw == "[DONE]" {
			completed = true
			break
		}
		if raw == "" {
			continue
		}

		if err := checkUpstreamJSON([]byte(raw)); err != nil {
			return nil, err
		}
		var chunk struct {
			Choices []struct {
				FinishReason string `json:"finish_reason"`
				Delta        struct {
					Content          json.RawMessage        `json:"content"`
					Refusal          string                 `json:"refusal"`
					ReasoningContent string                 `json:"reasoning_content"`
					Reasoning        string                 `json:"reasoning"`
					ToolCalls        []model.OpenAIToolCall `json:"tool_calls"`
				} `json:"delta"`
			} `json:"choices"`
			Usage *struct {
				PromptTokens        int `json:"prompt_tokens"`
				CompletionTokens    int `json:"completion_tokens"`
				PromptTokensDetails struct {
					CachedTokens int `json:"cached_tokens"`
				} `json:"prompt_tokens_details"`
				CompletionTokensDetails struct {
					ReasoningTokens int `json:"reasoning_tokens"`
				} `json:"completion_tokens_details"`
			} `json:"usage"`
		}

		if err := json.Unmarshal([]byte(raw), &chunk); err == nil {
			deltaChunk := model.StreamChunk{}
			if len(chunk.Choices) > 0 {
				if reason := chunk.Choices[0].FinishReason; reason != "" {
					rLower := strings.ToLower(reason)
					switch rLower {
					case "function_call", "tool_use":
						rLower = "tool_calls"
					case "end_turn", "stop_sequence", "eos":
						rLower = "stop"
					}
					finalRes.FinishReason = rLower
					if rLower != "stop" && rLower != "tool_calls" && rLower != "length" && rLower != "max_tokens" && rLower != "content_filter" {
						return nil, fmt.Errorf("upstream stopped: %s", reason)
					}
				}
				cText, cReasoning := parseFlexibleChatContent(chunk.Choices[0].Delta.Content)
				if cText == "" && chunk.Choices[0].Delta.Refusal != "" {
					cText = chunk.Choices[0].Delta.Refusal
				}
				rDelta := chunk.Choices[0].Delta.ReasoningContent
				if rDelta == "" {
					rDelta = chunk.Choices[0].Delta.Reasoning
				}
				if rDelta == "" {
					rDelta = cReasoning
				}
				if rDelta != "" {
					deltaChunk.ReasoningText = rDelta
					finalRes.ReasoningText += deltaChunk.ReasoningText
				}
				if cText != "" {
					deltaChunk.Text = cText
					finalRes.Text += deltaChunk.Text
				}
				if len(chunk.Choices[0].Delta.ToolCalls) > 0 {
					deltaChunk.ToolCalls = chunk.Choices[0].Delta.ToolCalls
					for _, tc := range deltaChunk.ToolCalls {
						var pos int
						var ok bool
						if tc.ID != "" {
							if existingPos, byID := positionsByID[tc.ID]; byID {
								pos, ok = existingPos, true
								positions[tc.Index] = pos
							} else if idxPos, byIdx := positions[tc.Index]; byIdx && finalRes.ToolCalls[idxPos].ID == "" {
								pos, ok = idxPos, true
								positionsByID[tc.ID] = pos
							} else {
								pos = len(finalRes.ToolCalls)
								positions[tc.Index] = pos
								positionsByID[tc.ID] = pos
								finalRes.ToolCalls = append(finalRes.ToolCalls, model.OpenAIToolCall{Index: pos})
								ok = true
							}
						} else {
							pos, ok = positions[tc.Index]
						}
						if !ok {
							pos = len(finalRes.ToolCalls)
							positions[tc.Index] = pos
							finalRes.ToolCalls = append(finalRes.ToolCalls, model.OpenAIToolCall{Index: pos})
						}
						dst := &finalRes.ToolCalls[pos]
						if tc.ID != "" {
							dst.ID = tc.ID
						}
						if tc.Type != "" {
							dst.Type = tc.Type
						}
						dst.Function.Name += tc.Function.Name
						dst.Function.Arguments += tc.Function.Arguments
						if len(tc.ExtraContent) > 0 {
							dst.ExtraContent = mergeExtraContent(dst.ExtraContent, tc.ExtraContent)
						}
					}
				}
			}
			if chunk.Usage != nil {
				finalRes.InputTokens = chunk.Usage.PromptTokens
				finalRes.OutputTokens = chunk.Usage.CompletionTokens
				finalRes.CachedTokens = chunk.Usage.PromptTokensDetails.CachedTokens
				finalRes.ReasoningTokens = chunk.Usage.CompletionTokensDetails.ReasoningTokens
				finalRes.CacheHit = finalRes.CachedTokens > 0
			}
			deltaChunk.ToolCalls = nil // Emit complete calls after all argument fragments arrive.
			if (deltaChunk.Text != "" || deltaChunk.ReasoningText != "" || len(deltaChunk.ToolCalls) > 0) && onChunk != nil {
				if err := onChunk(deltaChunk); err != nil {
					return nil, err
				}
			}
		}
	}

	if err := scanner.Err(); err != nil {
		return nil, err
	}
	if !completed && finalRes.FinishReason == "" {
		return nil, fmt.Errorf("upstream stream ended before [DONE]")
	}
	for i := range finalRes.ToolCalls {
		if orig, ok := nameMap[finalRes.ToolCalls[i].Function.Name]; ok {
			finalRes.ToolCalls[i].Function.Name = orig
		}
		if finalRes.ToolCalls[i].ID == "" {
			finalRes.ToolCalls[i].ID = nextCallID()
		}
		if finalRes.ToolCalls[i].Type == "" {
			finalRes.ToolCalls[i].Type = "function"
		}
		if strings.TrimSpace(finalRes.ToolCalls[i].Function.Arguments) == "" {
			finalRes.ToolCalls[i].Function.Arguments = "{}"
		}
		call := finalRes.ToolCalls[i]
		if strings.TrimSpace(call.Function.Name) == "" || !json.Valid([]byte(call.Function.Arguments)) {
			return nil, fmt.Errorf("upstream returned an incomplete tool call")
		}
	}
	if len(finalRes.ToolCalls) > 0 && (finalRes.FinishReason == "" || finalRes.FinishReason == "stop") {
		finalRes.FinishReason = "tool_calls"
	}
	rememberOpenAICompatToolSignatures(finalRes.ToolCalls, prov.Name, targetModel)
	rememberAssistantReasoning(RequestMessages(req), finalRes.ToolCalls, finalRes.Text, finalRes.ReasoningText, prov.Name, targetModel)
	if len(finalRes.ToolCalls) > 0 && onChunk != nil {
		if err := onChunk(model.StreamChunk{ToolCalls: finalRes.ToolCalls}); err != nil {
			return nil, err
		}
	}
	return finalRes, nil
}
