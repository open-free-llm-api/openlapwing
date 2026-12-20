package server

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/open-free-llm-api/lapwing/internal/adapter"
	"github.com/open-free-llm-api/lapwing/internal/config"
	"github.com/open-free-llm-api/lapwing/internal/trace"
)

func truncateUpstreamErrBody(b []byte) string {
	const maxPreview = 1024
	s := strings.TrimSpace(string(b))
	if len(s) > maxPreview {
		return s[:maxPreview] + "..."
	}
	return s
}

const (
	defaultFalModelsEndpoint    = "https://api.fal.ai/v1/models"
	defaultKieBaseEndpoint      = "https://api.kie.ai"
	defaultReplicateAPIEndpoint = "https://api.replicate.com/v1"
	defaultSeeAPIEndpoint       = "https://api.seeapi.com/v1"
	mediaFetchTimeout           = 12 * time.Second
)

func resolveFalModelsURL(baseURL string, limit int) string {
	raw := strings.TrimSpace(baseURL)
	target := defaultFalModelsEndpoint
	if raw != "" {
		if u, err := url.Parse(raw); err == nil && u.Hostname() != "" {
			host := strings.ToLower(strings.TrimSuffix(u.Hostname(), "."))
			if host == "queue.fal.run" || host == "fal.run" || strings.HasSuffix(host, ".fal.run") || host == "api.fal.ai" {
				target = defaultFalModelsEndpoint
			} else {
				trimmed := strings.TrimRight(raw, "/")
				lower := strings.ToLower(trimmed)
				switch {
				case strings.HasSuffix(lower, "/models"):
					target = trimmed
				case strings.HasSuffix(lower, "/v1"):
					target = trimmed + "/models"
				default:
					target = trimmed + "/v1/models"
				}
			}
		}
	}
	u, err := url.Parse(target)
	if err != nil {
		return target
	}
	q := u.Query()
	if q.Get("status") == "" {
		q.Set("status", "active")
	}
	if limit > 0 {
		q.Set("limit", strconv.Itoa(limit))
	}
	u.RawQuery = q.Encode()
	return u.String()
}

func resolveKieModelsURL(baseURL string) string {
	raw := strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if raw == "" {
		raw = defaultKieBaseEndpoint
	}
	lower := strings.ToLower(raw)
	switch {
	case strings.HasSuffix(lower, "/models"):
		return raw
	case strings.HasSuffix(lower, "/api/v1") || strings.HasSuffix(lower, "/v1"):
		return raw + "/models"
	default:
		return raw + "/api/v1/models"
	}
}

func resolveReplicateModelsURL(baseURL string) string {
	raw := strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if raw == "" {
		raw = defaultReplicateAPIEndpoint
	}
	lower := strings.ToLower(raw)
	switch {
	case strings.HasSuffix(lower, "/models"):
		return raw
	case strings.HasSuffix(lower, "/v1"):
		return raw + "/models"
	default:
		return raw + "/v1/models"
	}
}

func resolveReplicateAccountURL(baseURL string) string {
	raw := strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if raw == "" {
		raw = defaultReplicateAPIEndpoint
	}
	raw = strings.TrimSuffix(raw, "/models")
	raw = strings.TrimRight(raw, "/")
	if strings.HasSuffix(strings.ToLower(raw), "/v1") {
		return raw + "/account"
	}
	return raw + "/v1/account"
}

func resolveSeeAPIModelsURL(baseURL string) string {
	raw := strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if raw == "" {
		raw = defaultSeeAPIEndpoint
	}
	raw = strings.TrimSuffix(raw, "/chat/completions")
	raw = strings.TrimSuffix(raw, "/responses")
	raw = strings.TrimSuffix(raw, "/generations")
	raw = strings.TrimRight(raw, "/")
	lower := strings.ToLower(raw)
	switch {
	case strings.HasSuffix(lower, "/models"):
		return raw
	case strings.HasSuffix(lower, "/v1"):
		return raw + "/models"
	default:
		return raw + "/v1/models"
	}
}

func sameURLOrigin(baseRaw, candidateRaw string) bool {
	baseU, err1 := url.Parse(strings.TrimSpace(baseRaw))
	candU, err2 := url.Parse(strings.TrimSpace(candidateRaw))
	if err1 != nil || err2 != nil || baseU.Scheme == "" || baseU.Host == "" {
		return false
	}
	return strings.EqualFold(baseU.Scheme, candU.Scheme) && strings.EqualFold(baseU.Host, candU.Host)
}

func (s *Server) httpClientForFetch() *http.Client {
	if s.client != nil {
		return s.client
	}
	return &http.Client{Timeout: mediaFetchTimeout}
}

func (s *Server) fetchFalUpstreamModels(parentCtx context.Context, baseURL, apiKey string, limit, maxPages int, allowEmpty bool) ([]string, int, string) {
	if apiKey == "" && !config.IsLocalNoAuthEndpoint(baseURL) {
		return nil, http.StatusBadRequest, "API key is required to fetch fal.ai models"
	}
	if limit <= 0 {
		limit = 100
	}
	if maxPages <= 0 {
		maxPages = 2
	}
	firstURL := resolveFalModelsURL(baseURL, limit)
	httpClient := s.httpClientForFetch()
	ctx, cancel := context.WithTimeout(parentCtx, mediaFetchTimeout)
	defer cancel()

	seen := make(map[string]bool)
	var models []string
	cursor := ""

	for page := 0; page < maxPages; page++ {
		pageURL := firstURL
		if cursor != "" {
			if u, err := url.Parse(firstURL); err == nil {
				q := u.Query()
				q.Set("cursor", cursor)
				u.RawQuery = q.Encode()
				pageURL = u.String()
			}
		}
		httpReq, err := http.NewRequestWithContext(ctx, http.MethodGet, pageURL, nil)
		if err != nil {
			return nil, http.StatusInternalServerError, trace.Redact(err, apiKey).Error()
		}
		if apiKey != "" {
			httpReq.Header.Set("Authorization", "Key "+apiKey)
		}
		httpReq.Header.Set("Accept", "application/json")

		resp, err := adapter.NewSafeUpstreamHTTPClient(httpClient, pageURL).Do(httpReq)
		if err != nil {
			return nil, http.StatusBadGateway, "Failed to request fal.ai models: " + trace.Redact(err, apiKey).Error()
		}
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 16<<20))
		_ = resp.Body.Close()

		if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
			msg := trace.Redact(fmt.Errorf("API key authentication failed (HTTP %d): %s", resp.StatusCode, truncateUpstreamErrBody(body)), apiKey).Error()
			return nil, http.StatusBadRequest, msg
		}
		if resp.StatusCode != http.StatusOK {
			msg := trace.Redact(fmt.Errorf("fal.ai returned HTTP %d: %s", resp.StatusCode, truncateUpstreamErrBody(body)), apiKey).Error()
			return nil, http.StatusBadGateway, msg
		}

		var parsed struct {
			Models []struct {
				EndpointID string `json:"endpoint_id"`
				ID         string `json:"id"`
				Name       string `json:"name"`
			} `json:"models"`
			Data []struct {
				EndpointID string `json:"endpoint_id"`
				ID         string `json:"id"`
			} `json:"data"`
			NextCursor string `json:"next_cursor"`
			HasMore    bool   `json:"has_more"`
		}
		if err := json.Unmarshal(body, &parsed); err != nil {
			return nil, http.StatusBadGateway, "Failed to parse fal.ai model list: " + err.Error()
		}
		for _, item := range parsed.Models {
			id := strings.TrimSpace(item.EndpointID)
			if id == "" {
				id = strings.TrimSpace(item.ID)
			}
			if id == "" {
				id = strings.TrimSpace(item.Name)
			}
			if id != "" && !seen[id] {
				seen[id] = true
				models = append(models, id)
			}
		}
		for _, item := range parsed.Data {
			id := strings.TrimSpace(item.EndpointID)
			if id == "" {
				id = strings.TrimSpace(item.ID)
			}
			if id != "" && !seen[id] {
				seen[id] = true
				models = append(models, id)
			}
		}
		if !parsed.HasMore || strings.TrimSpace(parsed.NextCursor) == "" {
			break
		}
		cursor = strings.TrimSpace(parsed.NextCursor)
	}

	if !allowEmpty && len(models) == 0 {
		return nil, http.StatusBadGateway, "fal.ai succeeded but returned no usable model IDs"
	}
	return models, http.StatusOK, ""
}

func extractFlexibleModelIDs(raw json.RawMessage) []string {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "null" {
		return nil
	}
	seen := make(map[string]bool)
	var out []string
	add := func(id string) {
		id = strings.TrimSpace(id)
		if id != "" && !seen[id] {
			seen[id] = true
			out = append(out, id)
		}
	}

	var strList []string
	if err := json.Unmarshal(raw, &strList); err == nil && len(strList) > 0 {
		for _, s := range strList {
			add(s)
		}
		return out
	}

	var objList []map[string]interface{}
	if err := json.Unmarshal(raw, &objList); err == nil && len(objList) > 0 {
		for _, item := range objList {
			for _, field := range []string{"id", "model", "model_id", "modelId", "endpoint_id", "slug", "model_name", "modelName", "name"} {
				if v, ok := item[field].(string); ok && strings.TrimSpace(v) != "" {
					add(v)
					break
				}
			}
		}
		return out
	}

	var container map[string]json.RawMessage
	if err := json.Unmarshal(raw, &container); err == nil && len(container) > 0 {
		for _, key := range []string{"models", "data", "list", "items", "records", "results"} {
			if sub, ok := container[key]; ok {
				for _, id := range extractFlexibleModelIDs(sub) {
					add(id)
				}
			}
		}
	}
	return out
}

func (s *Server) fetchKieUpstreamModels(parentCtx context.Context, baseURL, apiKey string, allowEmpty bool) ([]string, int, string) {
	if apiKey == "" && !config.IsLocalNoAuthEndpoint(baseURL) {
		return nil, http.StatusBadRequest, "API key is required to fetch kie.ai models"
	}
	targetURL := resolveKieModelsURL(baseURL)
	httpClient := s.httpClientForFetch()
	ctx, cancel := context.WithTimeout(parentCtx, mediaFetchTimeout)
	defer cancel()

	httpReq, err := http.NewRequestWithContext(ctx, http.MethodGet, targetURL, nil)
	if err != nil {
		return nil, http.StatusInternalServerError, trace.Redact(err, apiKey).Error()
	}
	if apiKey != "" {
		httpReq.Header.Set("Authorization", "Bearer "+apiKey)
	}
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("Accept", "application/json")

	resp, err := adapter.NewSafeUpstreamHTTPClient(httpClient, targetURL).Do(httpReq)
	if err != nil {
		return nil, http.StatusBadGateway, "Failed to request kie.ai models: " + trace.Redact(err, apiKey).Error()
	}
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 16<<20))
	_ = resp.Body.Close()

	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
		msg := trace.Redact(fmt.Errorf("API key authentication failed (HTTP %d): %s", resp.StatusCode, truncateUpstreamErrBody(body)), apiKey).Error()
		return nil, http.StatusBadRequest, msg
	}
	if resp.StatusCode != http.StatusOK {
		msg := trace.Redact(fmt.Errorf("kie.ai returned HTTP %d: %s", resp.StatusCode, truncateUpstreamErrBody(body)), apiKey).Error()
		return nil, http.StatusBadGateway, msg
	}

	var envelope struct {
		Code    int             `json:"code"`
		Msg     string          `json:"msg"`
		Message string          `json:"message"`
		Data    json.RawMessage `json:"data"`
		Models  json.RawMessage `json:"models"`
	}
	if err := json.Unmarshal(body, &envelope); err != nil {
		return nil, http.StatusBadGateway, "Failed to parse kie.ai model list: " + err.Error()
	}
	if envelope.Code != 0 && envelope.Code != 200 {
		errText := strings.TrimSpace(envelope.Msg)
		if errText == "" {
			errText = strings.TrimSpace(envelope.Message)
		}
		if errText == "" {
			errText = fmt.Sprintf("code %d", envelope.Code)
		}
		errText = trace.Redact(fmt.Errorf("%s", errText), apiKey).Error()
		if envelope.Code == http.StatusUnauthorized || envelope.Code == http.StatusForbidden {
			return nil, http.StatusBadRequest, fmt.Sprintf("API key authentication failed (code %d): %s", envelope.Code, errText)
		}
		return nil, http.StatusBadGateway, fmt.Sprintf("kie.ai returned code %d: %s", envelope.Code, errText)
	}

	models := extractFlexibleModelIDs(envelope.Data)
	if len(models) == 0 && len(envelope.Models) > 0 {
		models = extractFlexibleModelIDs(envelope.Models)
	}
	if !allowEmpty && len(models) == 0 {
		return nil, http.StatusBadGateway, "kie.ai succeeded but returned no usable model IDs"
	}
	return models, http.StatusOK, ""
}

func (s *Server) fetchReplicateUpstreamModels(parentCtx context.Context, baseURL, apiKey string, maxPages int, allowEmpty bool) ([]string, int, string) {
	if apiKey == "" && !config.IsLocalNoAuthEndpoint(baseURL) {
		return nil, http.StatusBadRequest, "API key is required to fetch Replicate models"
	}
	if maxPages <= 0 {
		maxPages = 3
	}
	firstURL := resolveReplicateModelsURL(baseURL)
	httpClient := s.httpClientForFetch()
	ctx, cancel := context.WithTimeout(parentCtx, mediaFetchTimeout)
	defer cancel()

	seen := make(map[string]bool)
	var models []string
	nextURL := firstURL

	for page := 0; page < maxPages && nextURL != ""; page++ {
		if page > 0 && !sameURLOrigin(firstURL, nextURL) {
			break
		}
		httpReq, err := http.NewRequestWithContext(ctx, http.MethodGet, nextURL, nil)
		if err != nil {
			return nil, http.StatusInternalServerError, trace.Redact(err, apiKey).Error()
		}
		if apiKey != "" {
			httpReq.Header.Set("Authorization", "Bearer "+apiKey)
		}
		httpReq.Header.Set("Accept", "application/json")

		resp, err := adapter.NewSafeUpstreamHTTPClient(httpClient, nextURL).Do(httpReq)
		if err != nil {
			return nil, http.StatusBadGateway, "Failed to request Replicate models: " + trace.Redact(err, apiKey).Error()
		}
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 16<<20))
		_ = resp.Body.Close()

		if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
			msg := trace.Redact(fmt.Errorf("API key authentication failed (HTTP %d): %s", resp.StatusCode, truncateUpstreamErrBody(body)), apiKey).Error()
			return nil, http.StatusBadRequest, msg
		}
		if resp.StatusCode != http.StatusOK {
			msg := trace.Redact(fmt.Errorf("Replicate returned HTTP %d: %s", resp.StatusCode, truncateUpstreamErrBody(body)), apiKey).Error()
			return nil, http.StatusBadGateway, msg
		}

		var parsed struct {
			Results []struct {
				Owner string `json:"owner"`
				Name  string `json:"name"`
				ID    string `json:"id"`
			} `json:"results"`
			Data []struct {
				ID string `json:"id"`
			} `json:"data"`
			Models []struct {
				ID   string `json:"id"`
				Name string `json:"name"`
			} `json:"models"`
			Next string `json:"next"`
		}
		if err := json.Unmarshal(body, &parsed); err != nil {
			return nil, http.StatusBadGateway, "Failed to parse Replicate model list: " + err.Error()
		}

		add := func(id string) {
			id = strings.TrimSpace(id)
			if id != "" && !seen[id] {
				seen[id] = true
				models = append(models, id)
			}
		}
		for _, item := range parsed.Results {
			owner := strings.TrimSpace(item.Owner)
			name := strings.TrimSpace(item.Name)
			switch {
			case owner != "" && name != "":
				add(owner + "/" + name)
			case strings.TrimSpace(item.ID) != "":
				add(item.ID)
			case name != "":
				add(name)
			}
		}
		for _, item := range parsed.Data {
			add(item.ID)
		}
		for _, item := range parsed.Models {
			if strings.TrimSpace(item.ID) != "" {
				add(item.ID)
			} else {
				add(item.Name)
			}
		}
		nextURL = strings.TrimSpace(parsed.Next)
	}

	if !allowEmpty && len(models) == 0 {
		return nil, http.StatusBadGateway, "Replicate succeeded but returned no usable model IDs"
	}
	return models, http.StatusOK, ""
}

// probeReadOnlyProviderAuth verifies API credentials for dedicated media providers
// (and multimodal-only SeeAPI configurations) via zero-cost read-only endpoints.
func (s *Server) probeReadOnlyProviderAuth(parentCtx context.Context, prov config.ProviderConfig) (int64, string) {
	provType := strings.ToLower(strings.TrimSpace(prov.Type))
	apiKey := strings.TrimSpace(prov.APIKey)
	start := time.Now()

	switch provType {
	case "fal", "fal_ai":
		_, _, errMsg := s.fetchFalUpstreamModels(parentCtx, prov.BaseURL, apiKey, 1, 1, true)
		return time.Since(start).Milliseconds(), errMsg

	case "kie", "kie_ai":
		_, _, errMsg := s.fetchKieUpstreamModels(parentCtx, prov.BaseURL, apiKey, true)
		return time.Since(start).Milliseconds(), errMsg

	case "replicate":
		accountURL := resolveReplicateAccountURL(prov.BaseURL)
		ctx, cancel := context.WithTimeout(parentCtx, mediaFetchTimeout)
		defer cancel()
		httpReq, err := http.NewRequestWithContext(ctx, http.MethodGet, accountURL, nil)
		if err != nil {
			return time.Since(start).Milliseconds(), trace.Redact(err, apiKey).Error()
		}
		if apiKey != "" {
			httpReq.Header.Set("Authorization", "Bearer "+apiKey)
		}
		httpReq.Header.Set("Accept", "application/json")
		resp, err := adapter.NewSafeUpstreamHTTPClient(s.httpClientForFetch(), accountURL).Do(httpReq)
		if err != nil {
			return time.Since(start).Milliseconds(), "Failed to connect to Replicate: " + trace.Redact(err, apiKey).Error()
		}
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
		_ = resp.Body.Close()
		switch {
		case resp.StatusCode == http.StatusOK:
			return time.Since(start).Milliseconds(), ""
		case resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden:
			return time.Since(start).Milliseconds(), trace.Redact(fmt.Errorf("API key authentication failed (HTTP %d): %s", resp.StatusCode, truncateUpstreamErrBody(body)), apiKey).Error()
		case resp.StatusCode == http.StatusNotFound:
			// Custom proxies may expose /v1/models without /v1/account.
			_, _, errMsg := s.fetchReplicateUpstreamModels(parentCtx, prov.BaseURL, apiKey, 1, true)
			return time.Since(start).Milliseconds(), errMsg
		default:
			return time.Since(start).Milliseconds(), trace.Redact(fmt.Errorf("Replicate returned HTTP %d: %s", resp.StatusCode, truncateUpstreamErrBody(body)), apiKey).Error()
		}

	case "seeapi", "see_api":
		targetURL := resolveSeeAPIModelsURL(prov.BaseURL)
		ctx, cancel := context.WithTimeout(parentCtx, mediaFetchTimeout)
		defer cancel()
		httpReq, err := http.NewRequestWithContext(ctx, http.MethodGet, targetURL, nil)
		if err != nil {
			return time.Since(start).Milliseconds(), trace.Redact(err, apiKey).Error()
		}
		if apiKey != "" {
			httpReq.Header.Set("Authorization", "Bearer "+apiKey)
		}
		httpReq.Header.Set("Accept", "application/json")
		resp, err := adapter.NewSafeUpstreamHTTPClient(s.httpClientForFetch(), targetURL).Do(httpReq)
		if err != nil {
			return time.Since(start).Milliseconds(), "Failed to connect to SeeAPI: " + trace.Redact(err, apiKey).Error()
		}
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
		_ = resp.Body.Close()
		switch {
		case resp.StatusCode == http.StatusOK:
			return time.Since(start).Milliseconds(), ""
		case resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden:
			return time.Since(start).Milliseconds(), trace.Redact(fmt.Errorf("API key authentication failed (HTTP %d): %s", resp.StatusCode, truncateUpstreamErrBody(body)), apiKey).Error()
		default:
			return time.Since(start).Milliseconds(), trace.Redact(fmt.Errorf("SeeAPI returned HTTP %d: %s", resp.StatusCode, truncateUpstreamErrBody(body)), apiKey).Error()
		}

	case "gcp_vertex_ai", "vertex_ai", "gcp":
		ctx, cancel := context.WithTimeout(parentCtx, mediaFetchTimeout)
		defer cancel()
		if err := adapter.ProbeVertexAuthReadOnly(ctx, s.httpClientForFetch(), prov); err != nil {
			return time.Since(start).Milliseconds(), trace.Redact(err, apiKey).Error()
		}
		return time.Since(start).Milliseconds(), ""

	case "google_ai_studio", "ai_studio":
		base := strings.TrimRight(strings.TrimSpace(prov.BaseURL), "/")
		if base == "" {
			base = "https://generativelanguage.googleapis.com"
		}
		targetURL := base + "/v1beta/models?key=" + url.QueryEscape(apiKey)
		if strings.Contains(base, "/models") {
			sep := "?"
			if strings.Contains(base, "?") {
				sep = "&"
			}
			targetURL = base + sep + "key=" + url.QueryEscape(apiKey)
		} else if strings.HasSuffix(base, "/v1beta") || strings.HasSuffix(base, "/v1") {
			targetURL = base + "/models?key=" + url.QueryEscape(apiKey)
		}
		ctx, cancel := context.WithTimeout(parentCtx, mediaFetchTimeout)
		defer cancel()
		httpReq, err := http.NewRequestWithContext(ctx, http.MethodGet, targetURL, nil)
		if err != nil {
			return time.Since(start).Milliseconds(), trace.Redact(err, apiKey).Error()
		}
		resp, err := adapter.NewSafeUpstreamHTTPClient(s.httpClientForFetch(), targetURL).Do(httpReq)
		if err != nil {
			return time.Since(start).Milliseconds(), "Failed to connect to Google AI Studio: " + trace.Redact(err, apiKey).Error()
		}
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 256<<10))
		_ = resp.Body.Close()
		if resp.StatusCode == http.StatusOK {
			return time.Since(start).Milliseconds(), ""
		}
		return time.Since(start).Milliseconds(), trace.Redact(fmt.Errorf("Google AI Studio returned HTTP %d: %s", resp.StatusCode, truncateUpstreamErrBody(body)), apiKey).Error()

	default:
		// Real read-only auth check against OpenAI-compatible GET /models (never false-positive healthy).
		base := strings.TrimRight(strings.TrimSpace(prov.BaseURL), "/")
		if base == "" {
			switch strings.ToLower(strings.TrimSpace(prov.Type)) {
			case "openrouter":
				base = "https://openrouter.ai/api/v1"
			case "nvidia":
				base = "https://integrate.api.nvidia.com/v1"
			case "openai_chat", "openai_compatible", "openai_responses":
				base = "https://api.openai.com/v1"
			}
		}
		if base == "" {
			return time.Since(start).Milliseconds(), "Provider base URL is not configured for read-only verification"
		}
		for _, suffix := range []string{"/chat/completions", "/responses", "/messages", "/images/generations", "/audio/speech", "/audio/transcriptions", "/videos", "/models"} {
			if strings.HasSuffix(strings.ToLower(base), suffix) {
				base = strings.TrimRight(base[:len(base)-len(suffix)], "/")
			}
		}
		targetURL := base + "/models"
		ctx, cancel := context.WithTimeout(parentCtx, mediaFetchTimeout)
		defer cancel()
		httpReq, err := http.NewRequestWithContext(ctx, http.MethodGet, targetURL, nil)
		if err != nil {
			return time.Since(start).Milliseconds(), trace.Redact(err, apiKey).Error()
		}
		if apiKey != "" {
			httpReq.Header.Set("Authorization", "Bearer "+apiKey)
		}
		httpReq.Header.Set("Accept", "application/json")
		resp, err := adapter.NewSafeUpstreamHTTPClient(s.httpClientForFetch(), targetURL).Do(httpReq)
		if err != nil {
			return time.Since(start).Milliseconds(), "Failed to connect to provider: " + trace.Redact(err, apiKey).Error()
		}
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 256<<10))
		_ = resp.Body.Close()
		if resp.StatusCode >= 200 && resp.StatusCode < 300 {
			return time.Since(start).Milliseconds(), ""
		}
		return time.Since(start).Milliseconds(), trace.Redact(fmt.Errorf("Provider returned HTTP %d: %s", resp.StatusCode, truncateUpstreamErrBody(body)), apiKey).Error()
	}
}
