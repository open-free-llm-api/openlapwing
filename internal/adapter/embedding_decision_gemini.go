package adapter

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"

	"github.com/open-free-llm-api/lapwing/internal/config"
	"github.com/open-free-llm-api/lapwing/internal/model"
)

const maxEmbeddedInputImageBytes int64 = 20 << 20 // 20 MiB SSRF-safe remote image cap

func resolveInputImageBase64(ctx context.Context, client *http.Client, imgURL, mimeHint, inlineB64 string) (mimeType, b64Data string, err error) {
	if strings.TrimSpace(inlineB64) != "" {
		mt := strings.TrimSpace(mimeHint)
		if mt == "" {
			mt = "image/png"
		}
		return mt, strings.TrimSpace(inlineB64), nil
	}
	u := strings.TrimSpace(imgURL)
	if strings.HasPrefix(strings.ToLower(u), "data:") {
		comma := strings.IndexByte(u, ',')
		if comma < 0 {
			return "", "", errors.New("malformed data: image URL")
		}
		header := u[len("data:"):comma]
		mt := "image/png"
		if semi := strings.IndexByte(header, ';'); semi >= 0 {
			if strings.TrimSpace(header[:semi]) != "" {
				mt = strings.TrimSpace(header[:semi])
			}
		} else if strings.TrimSpace(header) != "" {
			mt = strings.TrimSpace(header)
		}
		return mt, strings.TrimSpace(u[comma+1:]), nil
	}
	rc, ct, err := OpenSafeMediaStream(ctx, client, u, maxEmbeddedInputImageBytes, nil)
	if err != nil {
		return "", "", err
	}
	defer rc.Close()
	raw, err := io.ReadAll(io.LimitReader(rc, maxEmbeddedInputImageBytes+1))
	if err != nil {
		return "", "", err
	}
	if int64(len(raw)) > maxEmbeddedInputImageBytes {
		return "", "", fmt.Errorf("remote image exceeds %d MiB limit", maxEmbeddedInputImageBytes>>20)
	}
	mt := strings.TrimSpace(strings.Split(ct, ";")[0])
	if mt == "" || mt == "application/octet-stream" {
		mt = strings.TrimSpace(strings.Split(http.DetectContentType(raw), ";")[0])
	}
	if mt == "" {
		mt = "image/png"
	}
	return mt, base64.StdEncoding.EncodeToString(raw), nil
}

// GenerateEmbeddings calls Google Gemini :embedContent / :batchEmbedContents (or GCP Vertex AI :predict
// for text-embedding-* and multimodalembedding* models) per official Google API specifications:
//   - Gemini API Embeddings (:embedContent & :batchEmbedContents): https://ai.google.dev/api/embeddings & https://ai.google.dev/gemini-api/docs/embeddings
//   - Vertex AI Text Embeddings (:predict): https://cloud.google.com/vertex-ai/generative-ai/docs/embeddings/get-text-embeddings
//   - Vertex AI Multimodal Embeddings (:predict): https://cloud.google.com/vertex-ai/generative-ai/docs/embeddings/get-multimodal-embeddings
func (a *GeminiMediaAdapter) GenerateEmbeddings(
	ctx context.Context,
	client *http.Client,
	prov config.ProviderConfig,
	targetModel string,
	req model.EmbeddingRequest,
) (*model.EmbeddingResponse, error) {
	cleanModel := strings.TrimPrefix(NormalizeModel(targetModel), "models/")
	lower := strings.ToLower(cleanModel)

	if a.isVertex && (strings.HasPrefix(lower, "text-embedding") || strings.HasPrefix(lower, "multimodalembedding")) {
		return a.generateVertexPredictEmbeddings(ctx, client, prov, cleanModel, targetModel, req)
	}

	// Multi-string batch on AI Studio uses :batchEmbedContents so each string yields one individual vector
	// (gemini-embedding-2 aggregates multiple parts in a single :embedContent call into one vector).
	if len(req.Inputs) > 1 && len(req.MultimodalParts) == 0 && !a.isVertex {
		targetURL, tok, up, err := a.prepareAction(ctx, client, prov, cleanModel, "batchEmbedContents")
		if err != nil {
			return nil, err
		}
		reqs := make([]map[string]interface{}, 0, len(req.Inputs))
		for _, text := range req.Inputs {
			item := map[string]interface{}{
				"model": "models/" + cleanModel,
				"content": map[string]interface{}{
					"parts": []map[string]interface{}{{"text": text}},
				},
			}
			if req.Dimensions > 0 {
				item["outputDimensionality"] = req.Dimensions
			}
			if req.TaskType != "" {
				item["taskType"] = req.TaskType
			}
			if req.Title != "" {
				item["title"] = req.Title
			}
			reqs = append(reqs, item)
		}
		bodyBytes, err := json.Marshal(map[string]interface{}{"requests": reqs})
		if err != nil {
			return nil, err
		}
		httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, targetURL, bytes.NewReader(bodyBytes))
		if err != nil {
			return nil, redactGeminiSecrets(err, prov.APIKey, tok)
		}
		applyGeminiHeaders(ctx, httpReq, tok, up)

		resp, err := NewSafeUpstreamHTTPClient(client, targetURL).Do(httpReq)
		if err != nil {
			return nil, redactGeminiSecrets(err, prov.APIKey, tok)
		}
		defer resp.Body.Close()
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			return nil, redactGeminiSecrets(
				newUpstreamHTTPError(resp, "[%s] Gemini batchEmbedContents returned HTTP %d: %s", prov.Name, resp.StatusCode, readUpstreamErrorBody(resp.Body)),
				prov.APIKey, tok,
			)
		}
		raw, err := readUpstreamBody(resp.Body, MaxEmbeddingResponseBytes)
		if err != nil {
			return nil, err
		}
		var parsed struct {
			Embeddings []struct {
				Values []float64 `json:"values"`
			} `json:"embeddings"`
		}
		if err := json.Unmarshal(raw, &parsed); err != nil {
			return nil, fmt.Errorf("[%s] invalid Gemini batchEmbedContents JSON: %w", prov.Name, err)
		}
		if len(parsed.Embeddings) == 0 {
			return nil, fmt.Errorf("[%s] Gemini batchEmbedContents returned empty embeddings", prov.Name)
		}
		outData := make([]model.EmbeddingData, 0, len(parsed.Embeddings))
		for i, emb := range parsed.Embeddings {
			d := model.EmbeddingData{Object: "embedding", Index: i, Embedding: emb.Values}
			if err := d.ApplyEncodingFormat(req.EncodingFormat); err != nil {
				return nil, err
			}
			outData = append(outData, d)
		}
		return &model.EmbeddingResponse{
			Object:        "list",
			Data:          outData,
			Model:         cleanModel,
			ProviderUsed:  prov.Name,
			ExecutedModel: targetModel,
		}, nil
	}

	// Single or multimodal :embedContent (or sequential :embedContent on Vertex AI for multi-string batches).
	inputsCount := len(req.Inputs)
	if len(req.MultimodalParts) > 0 {
		inputsCount = 1
	}
	if inputsCount == 0 {
		return nil, errors.New("embedding input is required")
	}

	targetURL, tok, up, err := a.prepareAction(ctx, client, prov, cleanModel, "embedContent")
	if err != nil {
		return nil, err
	}

	outData := make([]model.EmbeddingData, 0, inputsCount)
	totalPromptTokens := 0
	for idx := 0; idx < inputsCount; idx++ {
		var parts []map[string]interface{}
		if len(req.MultimodalParts) > 0 {
			for _, p := range req.MultimodalParts {
				if p.Type == "image" {
					mt, b64, imgErr := resolveInputImageBase64(ctx, client, p.ImageURL, p.MimeType, p.DataB64)
					if imgErr != nil {
						return nil, imgErr
					}
					parts = append(parts, map[string]interface{}{
						"inlineData": map[string]interface{}{
							"mimeType": mt,
							"data":     b64,
						},
					})
				} else {
					parts = append(parts, map[string]interface{}{"text": p.Text})
				}
			}
		} else {
			parts = []map[string]interface{}{{"text": req.Inputs[idx]}}
		}

		payload := map[string]interface{}{
			"content": map[string]interface{}{
				"parts": parts,
			},
		}
		if !a.isVertex {
			payload["model"] = "models/" + cleanModel
		}
		if req.Dimensions > 0 {
			payload["outputDimensionality"] = req.Dimensions
		}
		if req.TaskType != "" {
			payload["taskType"] = req.TaskType
		}
		if req.Title != "" {
			payload["title"] = req.Title
		}

		bodyBytes, err := json.Marshal(payload)
		if err != nil {
			return nil, err
		}
		httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, targetURL, bytes.NewReader(bodyBytes))
		if err != nil {
			return nil, redactGeminiSecrets(err, prov.APIKey, tok)
		}
		applyGeminiHeaders(ctx, httpReq, tok, up)

		resp, err := NewSafeUpstreamHTTPClient(client, targetURL).Do(httpReq)
		if err != nil {
			return nil, redactGeminiSecrets(err, prov.APIKey, tok)
		}
		raw, readErr := func() ([]byte, error) {
			defer resp.Body.Close()
			if resp.StatusCode < 200 || resp.StatusCode >= 300 {
				return nil, redactGeminiSecrets(
					newUpstreamHTTPError(resp, "[%s] Gemini embedContent returned HTTP %d: %s", prov.Name, resp.StatusCode, readUpstreamErrorBody(resp.Body)),
					prov.APIKey, tok,
				)
			}
			return readUpstreamBody(resp.Body, MaxEmbeddingResponseBytes)
		}()
		if readErr != nil {
			return nil, readErr
		}

		var parsed struct {
			Embedding struct {
				Values []float64 `json:"values"`
			} `json:"embedding"`
			Embeddings []struct {
				Values []float64 `json:"values"`
			} `json:"embeddings"`
			UsageMetadata struct {
				PromptTokenCount int `json:"promptTokenCount"`
				TotalTokenCount  int `json:"totalTokenCount"`
			} `json:"usageMetadata"`
		}
		if err := json.Unmarshal(raw, &parsed); err != nil {
			return nil, fmt.Errorf("[%s] invalid Gemini embedContent JSON: %w", prov.Name, err)
		}
		vals := parsed.Embedding.Values
		if len(vals) == 0 && len(parsed.Embeddings) > 0 {
			vals = parsed.Embeddings[0].Values
		}
		if len(vals) == 0 {
			return nil, fmt.Errorf("[%s] Gemini embedContent returned empty vector", prov.Name)
		}
		d := model.EmbeddingData{Object: "embedding", Index: idx, Embedding: vals}
		if err := d.ApplyEncodingFormat(req.EncodingFormat); err != nil {
			return nil, err
		}
		outData = append(outData, d)
		if parsed.UsageMetadata.PromptTokenCount > 0 {
			totalPromptTokens += parsed.UsageMetadata.PromptTokenCount
		} else {
			totalPromptTokens += parsed.UsageMetadata.TotalTokenCount
		}
	}

	return &model.EmbeddingResponse{
		Object: "list",
		Data:   outData,
		Model:  cleanModel,
		Usage: model.EmbeddingUsage{
			PromptTokens: totalPromptTokens,
			TotalTokens:  totalPromptTokens,
		},
		ProviderUsed:  prov.Name,
		ExecutedModel: targetModel,
	}, nil
}

// generateVertexPredictEmbeddings invokes GCP Vertex AI's POST .../models/{model}:predict endpoint
// for text-embedding-* and multimodalembedding* models per official Vertex AI schema:
// https://cloud.google.com/vertex-ai/generative-ai/docs/embeddings/get-text-embeddings
// https://cloud.google.com/vertex-ai/generative-ai/docs/embeddings/get-multimodal-embeddings
func (a *GeminiMediaAdapter) generateVertexPredictEmbeddings(
	ctx context.Context,
	client *http.Client,
	prov config.ProviderConfig,
	cleanModel, targetModel string,
	req model.EmbeddingRequest,
) (*model.EmbeddingResponse, error) {
	if len(req.Inputs) == 0 && len(req.MultimodalParts) == 0 {
		return nil, errors.New("embedding input is required")
	}
	targetURL, tok, up, err := a.prepareAction(ctx, client, prov, cleanModel, "predict")
	if err != nil {
		return nil, err
	}
	instances := make([]map[string]interface{}, 0, max(1, len(req.Inputs)))
	if len(req.MultimodalParts) > 0 {
		inst := map[string]interface{}{}
		for _, p := range req.MultimodalParts {
			if p.Type == "image" {
				_, b64, imgErr := resolveInputImageBase64(ctx, client, p.ImageURL, p.MimeType, p.DataB64)
				if imgErr != nil {
					return nil, imgErr
				}
				inst["image"] = map[string]interface{}{"bytesBase64Encoded": b64}
			} else if p.Text != "" {
				inst["text"] = p.Text
			}
		}
		instances = append(instances, inst)
	} else {
		for _, s := range req.Inputs {
			inst := map[string]interface{}{"content": s}
			if req.TaskType != "" {
				inst["task_type"] = req.TaskType
			}
			if req.Title != "" {
				inst["title"] = req.Title
			}
			instances = append(instances, inst)
		}
	}
	payload := map[string]interface{}{"instances": instances}
	if req.Dimensions > 0 {
		payload["parameters"] = map[string]interface{}{"outputDimensionality": req.Dimensions}
	}

	bodyBytes, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, targetURL, bytes.NewReader(bodyBytes))
	if err != nil {
		return nil, redactGeminiSecrets(err, prov.APIKey, tok)
	}
	applyGeminiHeaders(ctx, httpReq, tok, up)

	resp, err := NewSafeUpstreamHTTPClient(client, targetURL).Do(httpReq)
	if err != nil {
		return nil, redactGeminiSecrets(err, prov.APIKey, tok)
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, redactGeminiSecrets(
			newUpstreamHTTPError(resp, "[%s] Vertex predict embeddings returned HTTP %d: %s", prov.Name, resp.StatusCode, readUpstreamErrorBody(resp.Body)),
			prov.APIKey, tok,
		)
	}
	raw, err := readUpstreamBody(resp.Body, MaxEmbeddingResponseBytes)
	if err != nil {
		return nil, err
	}
	var parsed struct {
		Predictions []struct {
			Embeddings struct {
				Values     []float64 `json:"values"`
				Statistics struct {
					TokenCount int `json:"token_count"`
				} `json:"statistics"`
			} `json:"embeddings"`
			TextEmbedding  []float64 `json:"textEmbedding"`
			ImageEmbedding []float64 `json:"imageEmbedding"`
		} `json:"predictions"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return nil, fmt.Errorf("[%s] invalid Vertex embeddings JSON: %w", prov.Name, err)
	}
	outData := make([]model.EmbeddingData, 0, len(parsed.Predictions))
	totalTokens := 0
	for i, p := range parsed.Predictions {
		vals := p.Embeddings.Values
		if len(vals) == 0 {
			vals = p.TextEmbedding
		}
		if len(vals) == 0 {
			vals = p.ImageEmbedding
		}
		if len(vals) == 0 {
			continue
		}
		d := model.EmbeddingData{Object: "embedding", Index: i, Embedding: vals}
		if err := d.ApplyEncodingFormat(req.EncodingFormat); err != nil {
			return nil, err
		}
		outData = append(outData, d)
		totalTokens += p.Embeddings.Statistics.TokenCount
	}
	if len(outData) == 0 {
		return nil, fmt.Errorf("[%s] Vertex predict returned empty embeddings", prov.Name)
	}
	return &model.EmbeddingResponse{
		Object: "list",
		Data:   outData,
		Model:  cleanModel,
		Usage: model.EmbeddingUsage{
			PromptTokens: totalTokens,
			TotalTokens:  totalTokens,
		},
		ProviderUsed:  prov.Name,
		ExecutedModel: targetModel,
	}, nil
}

func (a *GeminiMediaAdapter) prepareDecisionsEndpoint(ctx context.Context, client *http.Client, prov config.ProviderConfig, cleanModel string) (targetURL, bearerToken, userProject string, err error) {
	if err := validateGeminiModelSegment(cleanModel); err != nil {
		return "", "", "", err
	}
	if a.isVertex {
		baseURL, tok, up, pErr := prepareGCPRequest(ctx, client, prov, cleanModel, false)
		if pErr != nil {
			return "", "", "", pErr
		}
		// Swap /publishers/google/models/<model>:generateContent -> /decisions on Vertex AI if supported,
		// or retain :decide fallback.
		if idx := strings.Index(baseURL, "/publishers/google/models/"); idx > 0 {
			qSuffix := ""
			if qIdx := strings.IndexByte(baseURL, '?'); qIdx >= 0 {
				qSuffix = baseURL[qIdx:]
			}
			return baseURL[:idx] + "/decisions" + qSuffix, tok, up, nil
		}
		return replaceModelAction(baseURL, "decide"), tok, up, nil
	}
	base := strings.TrimRight(strings.TrimSpace(prov.BaseURL), "/")
	if base == "" {
		base = "https://generativelanguage.googleapis.com"
	}
	if idx := strings.Index(base, "/models"); idx > 0 {
		base = base[:idx]
	}
	base = strings.TrimSuffix(base, "/v1")
	base = strings.TrimSuffix(base, "/v1beta")
	escapedKey := url.QueryEscape(prov.APIKey)
	return fmt.Sprintf("%s/v1beta/decisions?key=%s", base, escapedKey), "", "", nil
}

// EvaluateDecisions calls Google Gemini Decisions API (POST /v1beta/decisions) per official
// CreateDecisionRequest / CreateDecisionResponse OpenAPI v1beta specification:
// https://ai.google.dev/api/decisions
func (a *GeminiMediaAdapter) EvaluateDecisions(
	ctx context.Context,
	client *http.Client,
	prov config.ProviderConfig,
	targetModel string,
	req model.DecisionRequest,
) (*model.DecisionResponse, error) {
	cleanModel := strings.TrimPrefix(NormalizeModel(targetModel), "models/")
	targetURL, tok, up, err := a.prepareDecisionsEndpoint(ctx, client, prov, cleanModel)
	if err != nil {
		return nil, err
	}

	var inputVal interface{}
	if len(req.InputParts) > 0 {
		blocks := make([]map[string]interface{}, 0, len(req.InputParts))
		for _, p := range req.InputParts {
			if p.Type == "image" {
				mt, b64, imgErr := resolveInputImageBase64(ctx, client, p.ImageURL, p.MimeType, p.DataB64)
				if imgErr != nil {
					return nil, imgErr
				}
				blocks = append(blocks, map[string]interface{}{
					"type":      "image",
					"mime_type": mt,
					"data":      b64,
				})
			} else {
				blocks = append(blocks, map[string]interface{}{
					"type": "text",
					"text": p.Text,
				})
			}
		}
		inputVal = blocks
	} else {
		inputVal = req.InputText
	}

	qMap := make(map[string]interface{}, len(req.Questions))
	for _, q := range req.Questions {
		gType := q.Type
		if gType != "choice" && gType != "score" {
			gType = "noul"
		}
		entry := map[string]interface{}{
			"type":         gType,
			"instructions": q.Instructions,
		}
		switch gType {
		case "choice":
			crit := make(map[string]string, len(q.Choices))
			for _, c := range q.Choices {
				crit[c.Value] = c.Description
			}
			entry["criteria"] = crit
		case "score":
			entry["criteria"] = q.Rubric
		case "noul":
			// Official Gemini v1beta Criteria schema uses true_description / false_description:
			// https://ai.google.dev/api/decisions#Criteria
			if q.BinaryTrue != "" || q.BinaryFalse != "" {
				crit := map[string]string{}
				if q.BinaryTrue != "" {
					crit["true_description"] = q.BinaryTrue
				}
				if q.BinaryFalse != "" {
					crit["false_description"] = q.BinaryFalse
				}
				entry["criteria"] = crit
			}
		}
		qMap[q.Name] = entry
	}

	payload := map[string]interface{}{
		"model":     cleanModel,
		"input":     inputVal,
		"questions": qMap,
	}

	bodyBytes, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, targetURL, bytes.NewReader(bodyBytes))
	if err != nil {
		return nil, redactGeminiSecrets(err, prov.APIKey, tok)
	}
	applyGeminiHeaders(ctx, httpReq, tok, up)

	resp, err := NewSafeUpstreamHTTPClient(client, targetURL).Do(httpReq)
	if err != nil {
		return nil, redactGeminiSecrets(err, prov.APIKey, tok)
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, redactGeminiSecrets(
			newUpstreamHTTPError(resp, "[%s] Gemini decisions returned HTTP %d: %s", prov.Name, resp.StatusCode, readUpstreamErrorBody(resp.Body)),
			prov.APIKey, tok,
		)
	}
	raw, err := readUpstreamBody(resp.Body, MaxImageResponseBytes)
	if err != nil {
		return nil, err
	}
	return parseUnifiedDecisionResponse(prov.Name, targetModel, req.Questions, raw)
}
