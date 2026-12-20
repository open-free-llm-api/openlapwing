package server

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/open-free-llm-api/lapwing/internal/trace"
)

// resolveCloudflareWorkersAIModelsURL detects Cloudflare Workers AI base URLs
// (https://api.cloudflare.com/client/v4/accounts/{account_id}/ai[/v1]) and maps
// them to the official Workers AI model search endpoint.
func resolveCloudflareWorkersAIModelsURL(rawBaseURL string) (searchBaseURL string, isCloudflare bool, validationErr string) {
	u, err := url.Parse(strings.TrimSpace(rawBaseURL))
	if err != nil || !strings.EqualFold(strings.TrimSuffix(u.Hostname(), "."), "api.cloudflare.com") {
		return "", false, ""
	}
	trimmedPath := strings.Trim(u.Path, "/")
	parts := strings.Split(trimmedPath, "/")
	// Expected: client/v4/accounts/<account_id>/ai[/v1]
	if len(parts) < 5 || parts[0] != "client" || parts[1] != "v4" || parts[2] != "accounts" || parts[4] != "ai" {
		return "", false, ""
	}
	accountID := strings.TrimSpace(parts[3])
	lowerAcct := strings.ToLower(accountID)
	if accountID == "" || strings.ContainsAny(accountID, "{}<>") || lowerAcct == "account_id" || lowerAcct == "your_account_id" {
		return "", true, "Cloudflare Account ID is required in the API base URL before fetching models"
	}
	for _, r := range accountID {
		if !((r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' || r == '_') {
			return "", true, "Invalid Cloudflare Account ID in API base URL"
		}
	}
	return fmt.Sprintf("https://api.cloudflare.com/client/v4/accounts/%s/ai/models/search", accountID), true, ""
}

func (s *Server) fetchCloudflareWorkersAIModels(ctx context.Context, searchBaseURL, apiKey string) ([]string, int, string) {
	httpClient := s.client
	if httpClient == nil {
		httpClient = &http.Client{Timeout: 12 * time.Second}
	}

	fetchOnce := func(targetURL string) ([]string, int, string, error) {
		reqCtx, cancel := context.WithTimeout(ctx, 12*time.Second)
		defer cancel()
		httpReq, err := http.NewRequestWithContext(reqCtx, http.MethodGet, targetURL, nil)
		if err != nil {
			return nil, 0, "", trace.Redact(err, apiKey)
		}
		httpReq.Header.Set("Authorization", "Bearer "+apiKey)
		resp, err := httpClient.Do(httpReq)
		if err != nil {
			return nil, 0, "", trace.Redact(err, apiKey)
		}
		defer resp.Body.Close()
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 16<<20))
		if resp.StatusCode != http.StatusOK {
			return nil, resp.StatusCode, string(body), nil
		}
		var parsed struct {
			Success bool `json:"success"`
			Result  []struct {
				ID   string `json:"id"`
				Name string `json:"name"`
			} `json:"result"`
		}
		if err := json.Unmarshal(body, &parsed); err != nil {
			return nil, resp.StatusCode, "", fmt.Errorf("failed to parse Cloudflare Workers AI model list: %w", err)
		}
		seen := make(map[string]bool)
		var out []string
		for _, item := range parsed.Result {
			name := strings.TrimSpace(item.Name)
			if name == "" {
				name = strings.TrimSpace(item.ID)
			}
			if name != "" && !seen[name] {
				seen[name] = true
				out = append(out, name)
			}
		}
		return out, resp.StatusCode, "", nil
	}

	models, status, errBody, err := fetchOnce(searchBaseURL + "?task=Text+Generation&per_page=100")
	if err != nil {
		return nil, http.StatusBadGateway, "Failed to request Cloudflare Workers AI: " + err.Error()
	}
	if status == http.StatusUnauthorized || status == http.StatusForbidden {
		return nil, http.StatusBadRequest, fmt.Sprintf("API key authentication failed (HTTP %d): %s", status, errBody)
	}
	if status != http.StatusOK {
		return nil, http.StatusBadGateway, fmt.Sprintf("Cloudflare Workers AI returned HTTP %d: %s", status, errBody)
	}
	if len(models) == 0 {
		fallbackModels, fbStatus, _, fbErr := fetchOnce(searchBaseURL + "?per_page=100")
		if fbErr == nil && fbStatus == http.StatusOK && len(fallbackModels) > 0 {
			models = fallbackModels
		}
	}
	if len(models) == 0 {
		return nil, http.StatusBadGateway, "Upstream succeeded but returned no usable model IDs"
	}
	return sortModelsSmart(models), http.StatusOK, ""
}
