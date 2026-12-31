package server

import (
	"bytes"
	"encoding/json"
	"net/http"
	"strings"

	"github.com/open-free-llm-api/lapwing/internal/model"
)

// handleEmbeddings serves OpenAI-compatible POST /v1/embeddings, /embeddings, /v1beta/openai/embeddings,
// and /api/playground/embeddings per official API specifications:
//   - OpenAI Embeddings API: https://platform.openai.com/docs/api-reference/embeddings/create
//   - Gemini OpenAI Compatibility (/v1beta/openai/embeddings): https://ai.google.dev/gemini-api/docs/openai
func (s *Server) handleEmbeddings(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeOpenAIError(w, http.StatusMethodNotAllowed, "invalid_request_error", "method_not_allowed", "Method Not Allowed")
		return
	}
	isPlayground := s.isMediaAdminAlias(r.URL.Path)
	if !isPlayground && !s.authenticate(r) {
		s.writeUnauthorized(w)
		return
	}
	if s.isPaused() {
		writeOpenAIError(w, http.StatusServiceUnavailable, "server_error", "gateway_paused", "Gateway is paused")
		return
	}

	raw, err := readBoundedBody(w, r, MaxRequestBodyBytes)
	if err != nil {
		writeOpenAIError(w, http.StatusBadRequest, "invalid_request_error", "invalid_body", "Failed to read request body: "+err.Error())
		return
	}
	req, err := model.ParseEmbeddingRequestJSON(raw)
	if err != nil {
		writeOpenAIError(w, http.StatusBadRequest, "invalid_request_error", "invalid_request", err.Error())
		return
	}
	if hdrProv, hdrNoFB := s.resolveTargetProviderHeader(r); hdrProv != "" || hdrNoFB {
		if req.TargetProvider == "" && req.Provider == "" && hdrProv != "" {
			req.TargetProvider = hdrProv
		}
		if hdrNoFB {
			req.NoFallback = true
		}
	}
	req.Client = s.detectMediaClient(r)

	resp, err := s.router.ExecuteEmbeddings(r.Context(), req)
	if err != nil {
		setRetryAfterHeader(w, err)
		writeOpenAIError(w, statusCodeForMediaError(err), "upstream_error", "embeddings_failed", err.Error())
		return
	}
	if resp.ProviderUsed != "" {
		w.Header().Set("X-Provider", resp.ProviderUsed)
		w.Header().Set("X-Gateway-Upstream", resp.ProviderUsed)
	}
	if resp.ExecutedModel != "" {
		w.Header().Set("X-Gateway-Model", resp.ExecutedModel)
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(resp)
}

// handleGeminiEmbedAction serves Google Gemini native POST /v1beta/models/{model}:embedContent
// and POST /v1beta/models/{model}:batchEmbedContents (plus /v1/models/... equivalents)
// per Google Gemini Embeddings Discovery specification:
// https://ai.google.dev/api/embeddings
func (s *Server) handleGeminiEmbedAction(w http.ResponseWriter, r *http.Request, urlModel, action string, bodyBytes []byte) {
	targetProv := resolveTargetProvider(r, "", "")
	noFallback := strings.EqualFold(r.Header.Get("X-No-Fallback"), "true") || strings.EqualFold(r.Header.Get("X-Test"), "true")
	clientName := detectGeminiClient(r)

	if action == "batchEmbedContents" {
		var batchIn struct {
			Requests []struct {
				Model                string `json:"model"`
				OutputDimensionality int    `json:"outputDimensionality"`
				TaskType             string `json:"taskType"`
				Title                string `json:"title"`
				EmbedContentConfig   struct {
					OutputDimensionality int    `json:"outputDimensionality"`
					OutputDimSnake       int    `json:"output_dimensionality"`
					TaskType             string `json:"taskType"`
					TaskTypeSnake        string `json:"task_type"`
					Title                string `json:"title"`
				} `json:"embedContentConfig"`
				Content geminiInboundContent `json:"content"`
			} `json:"requests"`
		}
		if err := json.Unmarshal(bodyBytes, &batchIn); err != nil || len(batchIn.Requests) == 0 {
			writeGeminiError(w, http.StatusBadRequest, "INVALID_ARGUMENT", "Invalid batchEmbedContents requests payload")
			return
		}
		embReq := model.EmbeddingRequest{
			Model:          urlModel,
			Inputs:         make([]string, 0, len(batchIn.Requests)),
			TargetProvider: targetProv,
			NoFallback:     noFallback,
			Client:         clientName,
		}
		for _, item := range batchIn.Requests {
			if embReq.Dimensions == 0 {
				switch {
				case item.EmbedContentConfig.OutputDimensionality > 0:
					embReq.Dimensions = item.EmbedContentConfig.OutputDimensionality
				case item.EmbedContentConfig.OutputDimSnake > 0:
					embReq.Dimensions = item.EmbedContentConfig.OutputDimSnake
				case item.OutputDimensionality > 0:
					embReq.Dimensions = item.OutputDimensionality
				}
			}
			if embReq.TaskType == "" {
				if item.EmbedContentConfig.TaskType != "" {
					embReq.TaskType = item.EmbedContentConfig.TaskType
				} else if item.EmbedContentConfig.TaskTypeSnake != "" {
					embReq.TaskType = item.EmbedContentConfig.TaskTypeSnake
				} else if item.TaskType != "" {
					embReq.TaskType = item.TaskType
				}
			}
			if embReq.Title == "" {
				if item.EmbedContentConfig.Title != "" {
					embReq.Title = item.EmbedContentConfig.Title
				} else if item.Title != "" {
					embReq.Title = item.Title
				}
			}
			if len(item.Content.Parts) == 0 {
				writeGeminiError(w, http.StatusBadRequest, "INVALID_ARGUMENT", "each batchEmbedContents request item requires content.parts")
				return
			}
			var sb strings.Builder
			for _, p := range item.Content.Parts {
				if p.Text != "" {
					sb.WriteString(p.Text)
				}
			}
			embReq.Inputs = append(embReq.Inputs, sb.String())
		}

		resp, err := s.router.ExecuteEmbeddings(r.Context(), embReq)
		if err != nil {
			s.prepareFrozenErrorResponse(w, r, err)
			statusCode, _, _ := classifyUpstreamError(err)
			writeGeminiError(w, statusCode, grpcStatusForHTTP(statusCode), err.Error())
			return
		}
		if resp.ProviderUsed != "" {
			w.Header().Set("X-Provider", resp.ProviderUsed)
			w.Header().Set("X-Gateway-Upstream", resp.ProviderUsed)
		}
		if resp.ExecutedModel != "" {
			w.Header().Set("X-Gateway-Model", resp.ExecutedModel)
		}
		embs := make([]map[string]interface{}, 0, len(resp.Data))
		for _, d := range resp.Data {
			vals, _ := d.FloatValues()
			if vals == nil {
				vals = []float64{}
			}
			embs = append(embs, map[string]interface{}{"values": vals})
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]interface{}{"embeddings": embs})
		return
	}

	// Single :embedContent request
	var singleIn struct {
		OutputDimensionality int                  `json:"outputDimensionality"`
		TaskType             string               `json:"taskType"`
		Title                string               `json:"title"`
		Content              geminiInboundContent `json:"content"`
		EmbedContentConfig   struct {
			OutputDimensionality int    `json:"outputDimensionality"`
			OutputDimSnake       int    `json:"output_dimensionality"`
			TaskType             string `json:"taskType"`
			TaskTypeSnake        string `json:"task_type"`
			Title                string `json:"title"`
		} `json:"embedContentConfig"`
	}
	if err := json.Unmarshal(bodyBytes, &singleIn); err != nil {
		writeGeminiError(w, http.StatusBadRequest, "INVALID_ARGUMENT", "Invalid embedContent JSON: "+err.Error())
		return
	}
	if len(singleIn.Content.Parts) == 0 {
		writeGeminiError(w, http.StatusBadRequest, "INVALID_ARGUMENT", "content.parts is required for embedContent")
		return
	}

	dim := singleIn.OutputDimensionality
	if singleIn.EmbedContentConfig.OutputDimensionality > 0 {
		dim = singleIn.EmbedContentConfig.OutputDimensionality
	} else if singleIn.EmbedContentConfig.OutputDimSnake > 0 {
		dim = singleIn.EmbedContentConfig.OutputDimSnake
	}
	taskType := singleIn.TaskType
	if singleIn.EmbedContentConfig.TaskType != "" {
		taskType = singleIn.EmbedContentConfig.TaskType
	} else if singleIn.EmbedContentConfig.TaskTypeSnake != "" {
		taskType = singleIn.EmbedContentConfig.TaskTypeSnake
	}
	title := singleIn.Title
	if singleIn.EmbedContentConfig.Title != "" {
		title = singleIn.EmbedContentConfig.Title
	}

	var mmParts []model.EmbeddingInputPart
	hasNonText := false
	var textBuilder strings.Builder
	for _, p := range singleIn.Content.Parts {
		inl := p.InlineData
		if inl == nil {
			inl = p.InlineDataSnk
		}
		fd := p.FileData
		if fd == nil {
			fd = p.FileDataSnk
		}
		if inl != nil && inl.Data != "" {
			hasNonText = true
			mmParts = append(mmParts, model.EmbeddingInputPart{
				Type:     "image",
				MimeType: inl.effectiveMimeType(),
				DataB64:  inl.Data,
			})
		} else if fd != nil && fd.effectiveFileURI() != "" {
			hasNonText = true
			mmParts = append(mmParts, model.EmbeddingInputPart{
				Type:     "image",
				MimeType: fd.effectiveMimeType(),
				ImageURL: fd.effectiveFileURI(),
			})
		} else if p.Text != "" {
			textBuilder.WriteString(p.Text)
			mmParts = append(mmParts, model.EmbeddingInputPart{
				Type: "text",
				Text: p.Text,
			})
		}
	}

	embReq := model.EmbeddingRequest{
		Model:          urlModel,
		Dimensions:     dim,
		TaskType:       taskType,
		Title:          title,
		TargetProvider: targetProv,
		NoFallback:     noFallback,
		Client:         clientName,
	}
	if hasNonText {
		embReq.MultimodalParts = mmParts
	} else {
		embReq.Inputs = []string{textBuilder.String()}
	}

	resp, err := s.router.ExecuteEmbeddings(r.Context(), embReq)
	if err != nil {
		s.prepareFrozenErrorResponse(w, r, err)
		statusCode, _, _ := classifyUpstreamError(err)
		writeGeminiError(w, statusCode, grpcStatusForHTTP(statusCode), err.Error())
		return
	}
	if resp.ProviderUsed != "" {
		w.Header().Set("X-Provider", resp.ProviderUsed)
		w.Header().Set("X-Gateway-Upstream", resp.ProviderUsed)
	}
	if resp.ExecutedModel != "" {
		w.Header().Set("X-Gateway-Model", resp.ExecutedModel)
	}
	var vals []float64
	if len(resp.Data) > 0 {
		vals, _ = resp.Data[0].FloatValues()
	}
	if vals == nil {
		vals = []float64{}
	}
	out := map[string]interface{}{
		"embedding": map[string]interface{}{
			"values": vals,
		},
	}
	if resp.Usage.TotalTokens > 0 {
		out["usageMetadata"] = map[string]interface{}{
			"promptTokenCount": resp.Usage.PromptTokens,
			"totalTokenCount":  resp.Usage.TotalTokens,
		}
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(out)
}

// handleDecisions serves calibrated decisions across:
//   - OpenAI & OpenRouter compatible POST /v1/decisions (and /api/playground/decisions)
//   - Google Gemini native POST /v1beta/decisions (https://ai.google.dev/api/decisions)
func (s *Server) handleDecisions(w http.ResponseWriter, r *http.Request) {
	isGeminiNative := strings.HasPrefix(r.URL.Path, "/v1beta/")
	if r.Method != http.MethodPost {
		if isGeminiNative {
			writeGeminiError(w, http.StatusMethodNotAllowed, "INVALID_ARGUMENT", "Method not allowed")
		} else {
			writeOpenAIError(w, http.StatusMethodNotAllowed, "invalid_request_error", "method_not_allowed", "Method Not Allowed")
		}
		return
	}
	isPlayground := s.isMediaAdminAlias(r.URL.Path)
	if !isPlayground && !s.authenticate(r) {
		if isGeminiNative {
			writeGeminiError(w, http.StatusUnauthorized, "UNAUTHENTICATED", "Invalid API key")
		} else {
			s.writeUnauthorized(w)
		}
		return
	}
	if s.isPaused() {
		if isGeminiNative {
			writeGeminiError(w, http.StatusServiceUnavailable, "UNAVAILABLE", "Gateway is currently paused. Resume service from dashboard.")
		} else {
			writeOpenAIError(w, http.StatusServiceUnavailable, "server_error", "gateway_paused", "Gateway is paused")
		}
		return
	}

	raw, err := readBoundedBody(w, r, MaxRequestBodyBytes)
	if err != nil {
		if isGeminiNative {
			writeGeminiError(w, http.StatusBadRequest, "INVALID_ARGUMENT", "Failed to read request body: "+err.Error())
		} else {
			writeOpenAIError(w, http.StatusBadRequest, "invalid_request_error", "invalid_body", "Failed to read request body: "+err.Error())
		}
		return
	}
	req, err := model.ParseDecisionRequestJSON(raw)
	if err != nil {
		if isGeminiNative {
			writeGeminiError(w, http.StatusBadRequest, "INVALID_ARGUMENT", err.Error())
		} else {
			writeOpenAIError(w, http.StatusBadRequest, "invalid_request_error", "invalid_request", err.Error())
		}
		return
	}
	if hdrProv, hdrNoFB := s.resolveTargetProviderHeader(r); hdrProv != "" || hdrNoFB {
		if req.TargetProvider == "" && req.Provider == "" && hdrProv != "" {
			req.TargetProvider = hdrProv
		}
		if hdrNoFB {
			req.NoFallback = true
		}
	}
	if isGeminiNative {
		req.Client = detectGeminiClient(r)
	} else {
		req.Client = s.detectMediaClient(r)
	}

	resp, err := s.router.ExecuteDecisions(r.Context(), req)
	if err != nil {
		if isGeminiNative {
			s.prepareFrozenErrorResponse(w, r, err)
			statusCode, _, _ := classifyUpstreamError(err)
			writeGeminiError(w, statusCode, grpcStatusForHTTP(statusCode), err.Error())
		} else {
			setRetryAfterHeader(w, err)
			writeOpenAIError(w, statusCodeForMediaError(err), "upstream_error", "decisions_failed", err.Error())
		}
		return
	}

	if resp.ProviderUsed != "" {
		w.Header().Set("X-Provider", resp.ProviderUsed)
		w.Header().Set("X-Gateway-Upstream", resp.ProviderUsed)
	}
	if resp.ExecutedModel != "" {
		w.Header().Set("X-Gateway-Model", resp.ExecutedModel)
	}
	w.Header().Set("Content-Type", "application/json")

	if isGeminiNative {
		// Format strict Google Gemini CreateDecisionResponse (https://ai.google.dev/api/decisions#CreateDecisionResponse).
		gemAnswers := make(map[string]interface{}, len(resp.Answers))
		for k, a := range resp.Answers {
			item := map[string]interface{}{
				"type":       a.Type,
				"confidence": a.Confidence,
			}
			switch a.Type {
			case "noul":
				val := 0.0
				if a.Noul != nil {
					val = *a.Noul
				} else if a.Probability != nil {
					val = *a.Probability
				}
				item["noul"] = val
			case "choice":
				item["choice"] = a.Choice
				if a.Probabilities != nil {
					item["probabilities"] = a.Probabilities
				} else {
					item["probabilities"] = map[string]float64{}
				}
			case "score":
				sc := 0.0
				if a.Score != nil {
					sc = *a.Score
				}
				item["score"] = sc
				if a.Probabilities != nil {
					item["probabilities"] = a.Probabilities
				} else {
					item["probabilities"] = map[string]float64{}
				}
				if a.Legend != nil {
					item["legend"] = a.Legend
				} else {
					item["legend"] = map[string]string{}
				}
			}
			gemAnswers[k] = item
		}
		out := map[string]interface{}{
			"answers": gemAnswers,
			"usage": map[string]interface{}{
				"total_input_tokens":  resp.Usage.TotalInputTokens,
				"total_output_tokens": resp.Usage.TotalOutputTokens,
				"total_tokens":        resp.Usage.TotalTokens,
			},
		}
		if resp.PromptFeedback != nil {
			out["prompt_feedback"] = resp.PromptFeedback
		}
		_ = json.NewEncoder(w).Encode(out)
		return
	}

	// For /v1/decisions & /api/playground/decisions, echo caller's requested "predicate" type
	// when they sent OpenAI-style predicate questions while keeping both "probability" and "noul"
	// populated so OpenAI, OpenRouter, and Playground clients all read answers seamlessly.
	rawTypes := make(map[string]string, len(req.Questions))
	for _, q := range req.Questions {
		rawTypes[q.Name] = q.RawType
	}
	answersOut := make(map[string]model.DecisionAnswer, len(resp.Answers))
	for k, a := range resp.Answers {
		if a.Type == "noul" && rawTypes[k] == "predicate" {
			a.Type = "predicate"
		}
		answersOut[k] = a
	}

	// Preserve deterministic question order when serializing answers JSON.
	var ansBuf bytes.Buffer
	ansBuf.WriteByte('{')
	written := make(map[string]bool, len(answersOut))
	first := true
	writeEntry := func(k string, a model.DecisionAnswer) {
		kb, _ := json.Marshal(k)
		vb, _ := json.Marshal(a)
		if !first {
			ansBuf.WriteByte(',')
		}
		first = false
		ansBuf.Write(kb)
		ansBuf.WriteByte(':')
		ansBuf.Write(vb)
		written[k] = true
	}
	for _, q := range req.Questions {
		if a, ok := answersOut[q.Name]; ok && !written[q.Name] {
			writeEntry(q.Name, a)
		}
	}
	for k, a := range answersOut {
		if !written[k] {
			writeEntry(k, a)
		}
	}
	ansBuf.WriteByte('}')

	out := map[string]interface{}{
		"model":          resp.Model,
		"answers":        json.RawMessage(ansBuf.Bytes()),
		"provider_used":  resp.ProviderUsed,
		"executed_model": resp.ExecutedModel,
		"failover_used":  resp.FailoverUsed,
		"usage": map[string]interface{}{
			"input_tokens":        resp.Usage.TotalInputTokens,
			"prompt_tokens":       resp.Usage.PromptTokens,
			"output_tokens":       resp.Usage.TotalOutputTokens,
			"total_input_tokens":  resp.Usage.TotalInputTokens,
			"total_output_tokens": resp.Usage.TotalOutputTokens,
			"total_tokens":        resp.Usage.TotalTokens,
		},
	}
	if resp.PromptFeedback != nil {
		out["prompt_feedback"] = resp.PromptFeedback
	}
	_ = json.NewEncoder(w).Encode(out)
}
