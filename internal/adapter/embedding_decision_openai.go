package adapter

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"net/url"
	"strings"

	"github.com/open-free-llm-api/lapwing/internal/config"
	"github.com/open-free-llm-api/lapwing/internal/model"
)

const MaxEmbeddingResponseBytes int64 = 64 << 20

// GenerateEmbeddings calls OpenAI-compatible POST /embeddings across:
//   - OpenAI Embeddings API: https://platform.openai.com/docs/api-reference/embeddings/create
//   - NVIDIA NIM Embeddings API (input_type query/passage): https://docs.api.nvidia.com/nim/reference/nvidia-nv-embedqa-e5-v5-infer
//   - Volcengine Ark Text (/api/v3/embeddings) & Multimodal (/api/v3/embeddings/multimodal) Embeddings API:
//     https://www.volcengine.com/docs/82379/1302003 & https://www.volcengine.com/docs/82379/1409290
//   - Mistral AI Embeddings API (output_dimension, strict Pydantic schema): https://docs.mistral.ai/capabilities/embeddings/
//   - Voyage AI Embeddings API (output_dimension, input_type query/document): https://docs.voyageai.com/reference/embeddings-api
//   - Cohere OpenAI-Compatibility Embeddings API (/compatibility/v1/embeddings): https://docs.cohere.com/docs/compatibility-api
//   - Cloudflare Workers AI OpenAI Compatibility (/ai/v1/embeddings) & native result.data:
//     https://developers.cloudflare.com/workers-ai/configuration/open-ai-compatibility/
//   - OpenRouter / Alibaba DashScope / SiliconFlow / Zhipu BigModel / Jina AI OpenAI-compatible /embeddings:
//     https://openrouter.ai/docs/api-reference/embeddings
func (a *OpenAIMediaAdapter) GenerateEmbeddings(
	ctx context.Context,
	client *http.Client,
	prov config.ProviderConfig,
	targetModel string,
	req model.EmbeddingRequest,
) (*model.EmbeddingResponse, error) {
	base := resolveOpenAIEmbeddingsBaseURL(prov)
	endpoint := base + "/embeddings"
	isMistral := isMistralEmbeddingUpstream(prov, base)
	isVoyage := isVoyageEmbeddingUpstream(prov, base, targetModel)
	isCohere := isCohereEmbeddingUpstream(prov, base)
	isArkVision := isVolcengineArkHost(base) &&
		(len(req.MultimodalParts) > 0 || strings.Contains(strings.ToLower(strings.TrimSpace(targetModel)), "embedding-vision"))

	// Volcengine Ark doubao-embedding-vision-* models require POST /embeddings/multimodal with
	// structured [{"type":"text","text":"..."}] items even for pure-text inputs, and each call
	// aggregates its input array into a single embedding vector. For multi-string pure-text batches,
	// execute one /embeddings/multimodal call per text item so each input yields its own vector.
	if isArkVision && len(req.MultimodalParts) == 0 && len(req.Inputs) > 1 {
		combined := make([]model.EmbeddingData, 0, len(req.Inputs))
		promptTok := 0
		totalTok := 0
		repModel := strings.TrimSpace(targetModel)
		for idx, singleText := range req.Inputs {
			subReq := req
			subReq.Inputs = []string{singleText}
			subResp, err := a.GenerateEmbeddings(ctx, client, prov, targetModel, subReq)
			if err != nil {
				return nil, err
			}
			if subResp.Model != "" {
				repModel = subResp.Model
			}
			promptTok += subResp.Usage.PromptTokens
			totalTok += subResp.Usage.TotalTokens
			if len(subResp.Data) > 0 {
				item := subResp.Data[0]
				item.Index = idx
				combined = append(combined, item)
			}
		}
		return &model.EmbeddingResponse{
			Object: "list",
			Data:   combined,
			Model:  repModel,
			Usage: model.EmbeddingUsage{
				PromptTokens: promptTok,
				TotalTokens:  totalTok,
			},
			ProviderUsed:  prov.Name,
			ExecutedModel: targetModel,
		}, nil
	}

	payload := map[string]interface{}{
		"model": strings.TrimSpace(targetModel),
	}

	switch {
	case len(req.MultimodalParts) > 0:
		if isArkVision {
			endpoint = base + "/embeddings/multimodal"
		}
		items := make([]map[string]interface{}, 0, len(req.MultimodalParts))
		for _, p := range req.MultimodalParts {
			if p.Type == "image" {
				imgURL := p.ImageURL
				if imgURL == "" && p.DataB64 != "" {
					mime := p.MimeType
					if mime == "" {
						mime = "image/png"
					}
					imgURL = fmt.Sprintf("data:%s;base64,%s", mime, p.DataB64)
				}
				items = append(items, map[string]interface{}{
					"type":      "image_url",
					"image_url": map[string]interface{}{"url": imgURL},
				})
			} else {
				items = append(items, map[string]interface{}{
					"type": "text",
					"text": p.Text,
				})
			}
		}
		payload["input"] = items
	case isArkVision && len(req.Inputs) == 1:
		// Volcengine Ark multimodal embeddings spec requires structured object[] input even for single text:
		// https://www.volcengine.com/docs/82379/1409290
		endpoint = base + "/embeddings/multimodal"
		payload["input"] = []map[string]interface{}{
			{
				"type": "text",
				"text": req.Inputs[0],
			},
		}
	case len(req.Inputs) == 1:
		if isCohere || isVoyage {
			// Cohere Compatibility API (https://docs.cohere.com/docs/compatibility-api) and Voyage AI
			// (https://docs.voyageai.com/reference/embeddings-api) canonically take input as []string.
			payload["input"] = req.Inputs
		} else {
			payload["input"] = req.Inputs[0]
		}
	case len(req.Inputs) > 1:
		payload["input"] = req.Inputs
	case len(req.RawInput) > 0:
		payload["input"] = json.RawMessage(req.RawInput)
	default:
		return nil, errors.New("embedding input is required")
	}

	if req.Dimensions > 0 {
		if isMistral || isVoyage {
			// Mistral (/v1/embeddings) and Voyage AI (/v1/embeddings) name their Matryoshka
			// dimension parameter "output_dimension" (Mistral rejects unknown "dimensions" with HTTP 422).
			payload["output_dimension"] = req.Dimensions
		} else {
			payload["dimensions"] = req.Dimensions
		}
	}
	if strings.EqualFold(strings.TrimSpace(req.EncodingFormat), "base64") && !isVoyage {
		// Voyage AI accepts "base64" or nil, while ApplyEncodingFormat below always ensures exact
		// OpenAI IEEE-754 little-endian float32 base64 output even when upstream returns floats.
		payload["encoding_format"] = "base64"
	}
	if req.User != "" && !isMistral && !isVoyage {
		payload["user"] = req.User
	}
	for k, v := range req.Extra {
		if _, exists := payload[k]; !exists {
			payload[k] = v
		}
	}
	// Voyage AI supports optional "input_type" ("query" | "document"):
	// https://docs.voyageai.com/reference/embeddings-api
	if _, hasInputType := payload["input_type"]; !hasInputType && isVoyage && req.TaskType != "" {
		if strings.EqualFold(req.TaskType, "RETRIEVAL_DOCUMENT") || strings.EqualFold(req.TaskType, "document") {
			payload["input_type"] = "document"
		} else if strings.EqualFold(req.TaskType, "RETRIEVAL_QUERY") || strings.EqualFold(req.TaskType, "query") {
			payload["input_type"] = "query"
		}
	}
	// NVIDIA NIM asymmetric embedding models (e.g. nvidia/nv-embedqa-*, nvidia/llama-*-nv-embedqa-*)
	// require "input_type" ("query" | "passage") unless "-query"/"-passage" is suffixed on the model ID:
	// https://docs.api.nvidia.com/nim/reference/nvidia-nv-embedqa-e5-v5-infer
	if _, hasInputType := payload["input_type"]; !hasInputType && isNvidiaEmbeddingUpstream(prov, base, targetModel) {
		lm := strings.ToLower(strings.TrimSpace(targetModel))
		if !strings.HasSuffix(lm, "-query") && !strings.HasSuffix(lm, "-passage") {
			if strings.EqualFold(req.TaskType, "RETRIEVAL_DOCUMENT") {
				payload["input_type"] = "passage"
			} else if req.TaskType != "" || strings.Contains(lm, "embedqa") || strings.Contains(lm, "nv-embed") {
				payload["input_type"] = "query"
			}
		}
	}

	bodyBytes, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(bodyBytes))
	if err != nil {
		return nil, err
	}
	httpReq.Header.Set("Content-Type", "application/json")
	applyOpenAIAuth(ctx, httpReq, prov)

	resp, err := NewSafeUpstreamHTTPClient(client, httpReq.URL.String()).Do(httpReq)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, newUpstreamHTTPError(resp, "[%s] embeddings returned HTTP %d: %s", prov.Name, resp.StatusCode, readUpstreamErrorBody(resp.Body))
	}
	raw, err := readUpstreamBody(resp.Body, MaxEmbeddingResponseBytes)
	if err != nil {
		return nil, fmt.Errorf("[%s] failed to read embeddings response: %w", prov.Name, err)
	}

	var env struct {
		Object string          `json:"object"`
		Model  string          `json:"model"`
		Data   json.RawMessage `json:"data"`
		Usage  struct {
			PromptTokens int `json:"prompt_tokens"`
			TotalTokens  int `json:"total_tokens"`
		} `json:"usage"`
		// Cloudflare Workers AI native envelope fallback
		Result struct {
			Data [][]float64 `json:"data"`
		} `json:"result"`
	}
	if err := json.Unmarshal(raw, &env); err != nil {
		return nil, fmt.Errorf("[%s] invalid embeddings JSON response: %w", prov.Name, err)
	}

	var dataItems []model.EmbeddingData
	trimData := bytes.TrimSpace(env.Data)
	if len(trimData) > 0 && trimData[0] == '[' {
		if err := json.Unmarshal(trimData, &dataItems); err != nil {
			return nil, fmt.Errorf("[%s] invalid embeddings data array: %w", prov.Name, err)
		}
	} else if len(trimData) > 0 && trimData[0] == '{' {
		// Volcengine Ark /embeddings/multimodal returns data as a single object {"embedding": [...]}.
		var single model.EmbeddingData
		if err := json.Unmarshal(trimData, &single); err != nil {
			return nil, fmt.Errorf("[%s] invalid embeddings data object: %w", prov.Name, err)
		}
		single.Index = 0
		dataItems = []model.EmbeddingData{single}
	} else if len(env.Result.Data) > 0 {
		dataItems = make([]model.EmbeddingData, 0, len(env.Result.Data))
		for i, vec := range env.Result.Data {
			dataItems = append(dataItems, model.EmbeddingData{
				Object:    "embedding",
				Index:     i,
				Embedding: vec,
			})
		}
	}

	if len(dataItems) == 0 {
		return nil, fmt.Errorf("[%s] upstream returned empty embeddings data", prov.Name)
	}
	for i := range dataItems {
		if dataItems[i].Object == "" {
			dataItems[i].Object = "embedding"
		}
		if err := dataItems[i].ApplyEncodingFormat(req.EncodingFormat); err != nil {
			return nil, err
		}
	}

	reportedModel := strings.TrimSpace(env.Model)
	if reportedModel == "" {
		reportedModel = targetModel
	}
	promptTok := env.Usage.PromptTokens
	totalTok := env.Usage.TotalTokens
	if totalTok == 0 {
		totalTok = promptTok
	}
	return &model.EmbeddingResponse{
		Object: "list",
		Data:   dataItems,
		Model:  reportedModel,
		Usage: model.EmbeddingUsage{
			PromptTokens: promptTok,
			TotalTokens:  totalTok,
		},
		ProviderUsed:  prov.Name,
		ExecutedModel: targetModel,
	}, nil
}

func resolveOpenAIEmbeddingsBaseURL(prov config.ProviderConfig) string {
	base := resolveOpenAIBaseURL(prov)
	if u, err := url.Parse(base); err == nil {
		host := strings.ToLower(u.Hostname())
		// Cohere's OpenAI-compatible embeddings endpoint lives under /compatibility/v1/embeddings:
		// https://docs.cohere.com/docs/compatibility-api
		if (host == "api.cohere.ai" || host == "api.cohere.com") && !strings.Contains(strings.ToLower(u.Path), "/compatibility") {
			u.Path = "/compatibility/v1"
			return strings.TrimRight(u.String(), "/")
		}
	}
	return base
}

func isCohereEmbeddingUpstream(prov config.ProviderConfig, base string) bool {
	if strings.EqualFold(strings.TrimSpace(prov.Type), "cohere") {
		return true
	}
	if u, err := url.Parse(base); err == nil {
		h := strings.ToLower(u.Hostname())
		return h == "api.cohere.ai" || h == "api.cohere.com" || strings.HasSuffix(h, ".cohere.ai") || strings.HasSuffix(h, ".cohere.com")
	}
	return false
}

func isMistralEmbeddingUpstream(prov config.ProviderConfig, base string) bool {
	if strings.EqualFold(strings.TrimSpace(prov.Type), "mistral") {
		return true
	}
	if u, err := url.Parse(base); err == nil && strings.Contains(strings.ToLower(u.Hostname()), "mistral.ai") {
		return true
	}
	return false
}

func isVoyageEmbeddingUpstream(prov config.ProviderConfig, base, targetModel string) bool {
	if strings.EqualFold(strings.TrimSpace(prov.Type), "voyage") {
		return true
	}
	if u, err := url.Parse(base); err == nil && strings.Contains(strings.ToLower(u.Hostname()), "voyageai.com") {
		return true
	}
	lm := strings.ToLower(strings.TrimSpace(targetModel))
	return strings.HasPrefix(lm, "voyage-") || strings.Contains(lm, "/voyage-")
}

func isNvidiaEmbeddingUpstream(prov config.ProviderConfig, base, targetModel string) bool {
	if strings.EqualFold(strings.TrimSpace(prov.Type), "nvidia") {
		return true
	}
	if u, err := url.Parse(base); err == nil && strings.Contains(strings.ToLower(u.Hostname()), "nvidia.com") {
		return true
	}
	return strings.HasPrefix(strings.ToLower(strings.TrimSpace(targetModel)), "nvidia/")
}

func classifyOpenAIDecisionDialect(prov config.ProviderConfig, base, targetModel string) (isKeyedMap bool, useStateField bool, isNvidiaNIM bool) {
	pt := strings.ToLower(strings.TrimSpace(prov.Type))
	lm := strings.ToLower(strings.TrimSpace(targetModel))
	u, _ := url.Parse(base)
	host := ""
	if u != nil {
		host = strings.ToLower(u.Hostname())
	}
	if pt == "openrouter" || strings.Contains(host, "openrouter.ai") || strings.Contains(host, "perplexity.ai") || strings.Contains(lm, "pplx-decider") {
		// OpenRouter Decisions API v1 (POST /api/v1/decisions) uses "state" + keyed "questions" map:
		// https://openrouter.ai/docs/api-reference/decisions
		return true, true, false
	}
	if pt == "nvidia" || strings.Contains(host, "nvidia.com") || (strings.Contains(lm, "nemotron") && strings.Contains(lm, "decision")) {
		// NVIDIA NIM Nemotron Decision (POST /v1/decisions & POST /v1/systemone) uses "state" + keyed "questions" map:
		// https://build.nvidia.com/nvidia/nemotron-3_5-decision-8b
		return true, true, true
	}
	return false, false, false
}

// EvaluateDecisions translates and dispatches calibrated decision requests across:
//   - OpenAI Decisions API (POST /v1/decisions, array questions with predicate/choice/score):
//     https://platform.openai.com/docs/api-reference/decisions
//   - OpenRouter Decisions API (POST /api/v1/decisions, "state" + keyed questions map):
//     https://openrouter.ai/docs/api-reference/decisions
//   - NVIDIA NIM System One / Decisions API (POST /v1/decisions with /v1/systemone fallback, "state" + keyed questions map):
//     https://build.nvidia.com/nvidia/nemotron-3_5-decision-8b
func (a *OpenAIMediaAdapter) EvaluateDecisions(
	ctx context.Context,
	client *http.Client,
	prov config.ProviderConfig,
	targetModel string,
	req model.DecisionRequest,
) (*model.DecisionResponse, error) {
	base := resolveOpenAIBaseURL(prov)
	isKeyedMap, useState, isNvidiaNIM := classifyOpenAIDecisionDialect(prov, base, targetModel)

	payload := map[string]interface{}{
		"model": strings.TrimSpace(targetModel),
	}

	inputVal := buildOpenAIDecisionInputValue(req)
	if useState {
		payload["state"] = inputVal
	} else {
		payload["input"] = inputVal
	}

	if isKeyedMap {
		qMap := make(map[string]interface{}, len(req.Questions))
		for _, q := range req.Questions {
			entry := map[string]interface{}{
				"type":         q.Type, // "noul" | "choice" | "score"
				"instructions": q.Instructions,
			}
			switch q.Type {
			case "choice":
				crit := make(map[string]string, len(q.Choices))
				for _, c := range q.Choices {
					crit[c.Value] = c.Description
				}
				entry["criteria"] = crit
			case "score":
				entry["criteria"] = q.Rubric
			case "noul":
				if q.BinaryTrue != "" || q.BinaryFalse != "" {
					crit := map[string]string{}
					if q.BinaryTrue != "" {
						crit["true"] = q.BinaryTrue
					}
					if q.BinaryFalse != "" {
						crit["false"] = q.BinaryFalse
					}
					entry["criteria"] = crit
				}
			default:
				if len(q.RawCriteria) > 0 {
					entry["criteria"] = json.RawMessage(q.RawCriteria)
				}
			}
			qMap[q.Name] = entry
		}
		payload["questions"] = qMap
	} else {
		qArr := make([]map[string]interface{}, 0, len(req.Questions))
		for _, q := range req.Questions {
			qType := q.Type
			if qType == "noul" {
				qType = "predicate"
			}
			entry := map[string]interface{}{
				"name":         q.Name,
				"type":         qType,
				"instructions": q.Instructions,
			}
			switch q.Type {
			case "choice":
				choices := make([]map[string]interface{}, 0, len(q.Choices))
				for _, c := range q.Choices {
					ch := map[string]interface{}{"value": c.Value}
					if c.Description != "" {
						ch["description"] = c.Description
					}
					choices = append(choices, ch)
				}
				entry["choices"] = choices
			case "score":
				// OpenAI POST /v1/decisions score questions encode scale definitions in "instructions"
				// (no undocumented "rubric" property): https://platform.openai.com/docs/api-reference/decisions
				if len(q.Rubric) > 0 {
					var scaleDesc strings.Builder
					scaleDesc.WriteString(q.Instructions)
					scaleDesc.WriteString(fmt.Sprintf(" (Scale 0 to %d: ", len(q.Rubric)-1))
					for idx, lvl := range q.Rubric {
						if idx > 0 {
							scaleDesc.WriteString("; ")
						}
						scaleDesc.WriteString(fmt.Sprintf("%d = %s", idx, lvl))
					}
					scaleDesc.WriteByte(')')
					entry["instructions"] = scaleDesc.String()
				}
			}
			qArr = append(qArr, entry)
		}
		payload["questions"] = qArr
		if req.PromptCacheKey != "" {
			payload["prompt_cache_key"] = req.PromptCacheKey
		}
	}

	bodyBytes, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	doDecisionPost := func(endpointURL string) (*http.Response, error) {
		hReq, reqErr := http.NewRequestWithContext(ctx, http.MethodPost, endpointURL, bytes.NewReader(bodyBytes))
		if reqErr != nil {
			return nil, reqErr
		}
		hReq.Header.Set("Content-Type", "application/json")
		applyOpenAIAuth(ctx, hReq, prov)
		return NewSafeUpstreamHTTPClient(client, hReq.URL.String()).Do(hReq)
	}

	resp, err := doDecisionPost(base + "/decisions")
	if err != nil {
		return nil, err
	}
	// NVIDIA NIM exposes both /v1/decisions and /v1/systemone depending on container version;
	// fall back to /systemone if /decisions returns HTTP 404.
	if resp.StatusCode == http.StatusNotFound && isNvidiaNIM {
		_ = resp.Body.Close()
		resp, err = doDecisionPost(base + "/systemone")
		if err != nil {
			return nil, err
		}
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, newUpstreamHTTPError(resp, "[%s] decisions returned HTTP %d: %s", prov.Name, resp.StatusCode, readUpstreamErrorBody(resp.Body))
	}
	raw, err := readUpstreamBody(resp.Body, MaxImageResponseBytes)
	if err != nil {
		return nil, fmt.Errorf("[%s] failed to read decisions response: %w", prov.Name, err)
	}

	return parseUnifiedDecisionResponse(prov.Name, targetModel, req.Questions, raw)
}

func buildOpenAIDecisionInputValue(req model.DecisionRequest) interface{} {
	if len(req.InputParts) > 0 {
		blocks := make([]map[string]interface{}, 0, len(req.InputParts))
		for _, p := range req.InputParts {
			if p.Type == "image" {
				u := p.ImageURL
				if u == "" && p.DataB64 != "" {
					m := p.MimeType
					if m == "" {
						m = "image/png"
					}
					u = fmt.Sprintf("data:%s;base64,%s", m, p.DataB64)
				}
				blocks = append(blocks, map[string]interface{}{
					"type":      "image_url",
					"image_url": map[string]interface{}{"url": u},
				})
			} else {
				blocks = append(blocks, map[string]interface{}{
					"type": "text",
					"text": p.Text,
				})
			}
		}
		return blocks
	}
	if req.HasPlainString {
		return req.InputText
	}
	if len(req.RawInput) > 0 {
		return json.RawMessage(req.RawInput)
	}
	return req.InputText
}

func parseUnifiedDecisionResponse(provName, targetModel string, questions []model.DecisionQuestion, raw []byte) (*model.DecisionResponse, error) {
	var env struct {
		Model          string          `json:"model"`
		Answers        json.RawMessage `json:"answers"`
		Decisions      json.RawMessage `json:"decisions"`
		Results        json.RawMessage `json:"results"`
		PromptFeedback interface{}     `json:"prompt_feedback"`
		Usage          struct {
			PromptTokens      int `json:"prompt_tokens"`
			InputTokens       int `json:"input_tokens"`
			TotalInputTokens  int `json:"total_input_tokens"`
			TotalOutputTokens int `json:"total_output_tokens"`
			TotalTokens       int `json:"total_tokens"`
		} `json:"usage"`
	}
	if err := json.Unmarshal(raw, &env); err != nil {
		return nil, fmt.Errorf("[%s] invalid decisions JSON response: %w", provName, err)
	}

	qByName := make(map[string]model.DecisionQuestion, len(questions))
	for _, q := range questions {
		qByName[q.Name] = q
	}

	rawAnswers := bytes.TrimSpace(env.Answers)
	if len(rawAnswers) == 0 || bytes.Equal(rawAnswers, []byte("null")) {
		rawAnswers = bytes.TrimSpace(env.Decisions)
	}
	if len(rawAnswers) == 0 || bytes.Equal(rawAnswers, []byte("null")) {
		rawAnswers = bytes.TrimSpace(env.Results)
	}

	answers := make(map[string]model.DecisionAnswer)
	if len(rawAnswers) > 0 {
		switch rawAnswers[0] {
		case '{':
			var objMap map[string]map[string]interface{}
			if err := json.Unmarshal(rawAnswers, &objMap); err != nil {
				return nil, fmt.Errorf("[%s] invalid decisions answers map: %w", provName, err)
			}
			for k, item := range objMap {
				answers[k] = normalizeSingleDecisionAnswer(item, qByName[k])
			}
		case '[':
			var objArr []map[string]interface{}
			if err := json.Unmarshal(rawAnswers, &objArr); err != nil {
				return nil, fmt.Errorf("[%s] invalid decisions answers array: %w", provName, err)
			}
			for i, item := range objArr {
				name, _ := item["name"].(string)
				if name == "" {
					name, _ = item["id"].(string)
				}
				if name == "" && i < len(questions) {
					name = questions[i].Name
				}
				if name != "" {
					answers[name] = normalizeSingleDecisionAnswer(item, qByName[name])
				}
			}
		}
	}

	inTok := env.Usage.TotalInputTokens
	if inTok == 0 {
		inTok = env.Usage.PromptTokens
	}
	if inTok == 0 {
		inTok = env.Usage.InputTokens
	}
	totTok := env.Usage.TotalTokens
	if totTok == 0 {
		totTok = inTok + env.Usage.TotalOutputTokens
	}
	repModel := strings.TrimSpace(env.Model)
	if repModel == "" {
		repModel = targetModel
	}

	return &model.DecisionResponse{
		Model:          repModel,
		Answers:        answers,
		PromptFeedback: env.PromptFeedback,
		Usage: model.DecisionUsage{
			PromptTokens:      inTok,
			TotalInputTokens:  inTok,
			TotalOutputTokens: env.Usage.TotalOutputTokens,
			TotalTokens:       totTok,
		},
		ProviderUsed:  provName,
		ExecutedModel: targetModel,
	}, nil
}

func normalizeSingleDecisionAnswer(item map[string]interface{}, q model.DecisionQuestion) model.DecisionAnswer {
	tp, _ := item["type"].(string)
	tp = strings.ToLower(strings.TrimSpace(tp))
	if tp == "" {
		tp = q.Type
	}
	if tp == "predicate" || tp == "binary" {
		tp = "noul"
	}

	ans := model.DecisionAnswer{Type: tp}
	if v, ok := asFloat64(item["confidence"]); ok {
		ans.Confidence = v
	}

	if pm, ok := item["probabilities"].(map[string]interface{}); ok && len(pm) > 0 {
		ans.Probabilities = make(map[string]float64, len(pm))
		for k, rawV := range pm {
			if fv, ok := asFloat64(rawV); ok {
				ans.Probabilities[k] = fv
			}
		}
	}
	if lm, ok := item["legend"].(map[string]interface{}); ok && len(lm) > 0 {
		ans.Legend = make(map[string]string, len(lm))
		for k, rawV := range lm {
			if sv, ok := rawV.(string); ok {
				ans.Legend[k] = sv
			}
		}
	}

	switch tp {
	case "noul":
		p, ok := firstFloat64(item, "noul", "probability", "yes_probability", "p", "true_probability")
		if !ok && len(ans.Probabilities) > 0 {
			// NVIDIA NIM /v1/systemone returns {"selected":"false","probabilities":{"true":0.034,"false":0.966}}.
			if pt, hasTrue := ans.Probabilities["true"]; hasTrue {
				p = pt
				ok = true
			} else if pf, hasFalse := ans.Probabilities["false"]; hasFalse {
				p = 1.0 - pf
				ok = true
			}
		}
		if ok {
			pCopy := p
			ans.Noul = &pCopy
			ans.Probability = &pCopy
			if _, hasConf := asFloat64(item["confidence"]); !hasConf {
				ans.Confidence = math.Max(p, 1.0-p)
			}
		}
	case "choice":
		ch, _ := item["choice"].(string)
		if ch == "" {
			ch, _ = item["value"].(string)
		}
		if ch == "" {
			ch, _ = item["selected"].(string)
		}
		ans.Choice = ch
		if _, hasConf := asFloat64(item["confidence"]); !hasConf && len(ans.Probabilities) > 0 {
			if ch != "" {
				if pv, exists := ans.Probabilities[ch]; exists {
					ans.Confidence = pv
				}
			}
			if ans.Confidence == 0 {
				for _, pv := range ans.Probabilities {
					if pv > ans.Confidence {
						ans.Confidence = pv
					}
				}
			}
		}
	case "score":
		if sc, ok := firstFloat64(item, "score", "expected_score", "value"); ok {
			scCopy := sc
			ans.Score = &scCopy
		}
		if len(ans.Legend) == 0 && len(q.Rubric) > 0 {
			ans.Legend = make(map[string]string, len(q.Rubric))
			for idx, desc := range q.Rubric {
				ans.Legend[fmt.Sprintf("%d", idx)] = desc
			}
		}
		if _, hasConf := asFloat64(item["confidence"]); !hasConf && len(ans.Probabilities) > 0 {
			for _, pv := range ans.Probabilities {
				if pv > ans.Confidence {
					ans.Confidence = pv
				}
			}
		}
	}
	return ans
}

func asFloat64(v interface{}) (float64, bool) {
	switch n := v.(type) {
	case float64:
		return n, true
	case float32:
		return float64(n), true
	case int:
		return float64(n), true
	case int64:
		return float64(n), true
	case json.Number:
		f, err := n.Float64()
		return f, err == nil
	default:
		return 0, false
	}
}

func firstFloat64(m map[string]interface{}, keys ...string) (float64, bool) {
	for _, k := range keys {
		if v, ok := m[k]; ok {
			if f, ok := asFloat64(v); ok {
				return f, true
			}
		}
	}
	return 0, false
}
