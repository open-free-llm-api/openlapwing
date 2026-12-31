package router

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/open-free-llm-api/lapwing/internal/adapter"
	"github.com/open-free-llm-api/lapwing/internal/config"
	"github.com/open-free-llm-api/lapwing/internal/model"
)

type mockRT func(*http.Request) (*http.Response, error)

func (f mockRT) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}

func TestAutoPoolVisionCapabilityAndStickyAffinityBreak(t *testing.T) {
	if config.InferModelSupportsVision("deepseek-v4-pro") {
		t.Fatalf("deepseek-v4-pro is text-only per DeepSeek Vision Guide and must return false")
	}
	if !config.InferModelSupportsVision("deepseek-flash") || !config.InferModelSupportsVision("deepseek-v4-1-flash-260115") || !config.InferModelSupportsVision("deepseek-ocr") {
		t.Fatalf("expected deepseek-flash, deepseek-v4-1-flash, and deepseek-ocr to support vision")
	}
	if config.DetectModelModality("doubao-seed-audio-2602") != config.ModalityAudioTTS {
		t.Fatalf("expected doubao-seed-audio classified as audio_tts")
	}
	if config.DetectModelModality("doubao-seed3d-1-0-250928") != config.ModalityOther {
		t.Fatalf("expected doubao-seed3d classified as other (excluded from chat)")
	}
	if !config.IsChatCapableModelName("deepseek-ocr") {
		t.Fatalf("expected deepseek-ocr VLM to remain chat-capable")
	}

	cfg := &config.Config{
		DefaultModel:    "deepseek-v4-pro",
		AffinityPolicy:  "sticky",
		ActiveProviders: []string{"ds-pro", "ds-flash"},
		Providers: []config.ProviderConfig{
			{
				Name:    "ds-pro",
				Type:    "openai_compatible",
				BaseURL: "https://api.deepseek.com",
				APIKey:  "sk-ds-1",
				Models:  []string{"deepseek-v4-pro"},
				ModelStatus: map[string]config.ModelHealth{
					"deepseek-v4-pro": {Available: true, LatencyMs: 120},
				},
			},
			{
				Name:    "ds-flash",
				Type:    "openai_compatible",
				BaseURL: "https://api.deepseek.com",
				APIKey:  "sk-ds-2",
				Models:  []string{"deepseek-flash"},
				ModelStatus: map[string]config.ModelHealth{
					"deepseek-flash": {Available: true, LatencyMs: 200},
				},
			},
		},
	}

	client := &http.Client{Transport: mockRT(func(r *http.Request) (*http.Response, error) {
		resp := `{"choices":[{"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}],"usage":{"prompt_tokens":5,"completion_tokens":2}}`
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(resp)), Header: make(http.Header)}, nil
	})}

	rt := NewRouter(cfg, client, nil, adapter.NewRegistry())

	// Turn 1 (pure text, SessionID="sess-vision-1"): prefers DefaultModel deepseek-v4-pro and records sticky affinity.
	res1, err := rt.ExecuteWithRouting(context.Background(), "auto", model.CodexRequest{
		Model:     "auto",
		Client:    "Claude Code",
		SessionID: "sess-vision-1",
		Messages:  []model.ChatMessage{{Role: "user", Content: "Write a hello world function"}},
	})
	if err != nil {
		t.Fatalf("turn 1 failed: %v", err)
	}
	if res1.ExecutedModel != "deepseek-v4-pro" {
		t.Fatalf("turn 1 expected text-only default deepseek-v4-pro, got %s", res1.ExecutedModel)
	}

	// Turn 2 (same SessionID="sess-vision-1", now includes an image):
	// sticky affinity to text-only deepseek-v4-pro must break and route to vision-capable deepseek-flash.
	res2, err := rt.ExecuteWithRouting(context.Background(), "auto", model.CodexRequest{
		Model:     "auto",
		Client:    "Claude Code",
		SessionID: "sess-vision-1",
		Messages: []model.ChatMessage{
			{Role: "user", Content: "Write a hello world function"},
			{Role: "assistant", Content: "ok"},
			{
				Role:    "user",
				Content: "Look at this UI screenshot",
				Parts: []map[string]interface{}{
					{"type": "text", "text": "Look at this UI screenshot"},
					{"type": "image_url", "image_url": map[string]interface{}{"url": "data:image/png;base64,iVBORw0KGgo="}},
				},
			},
		},
	})
	if err != nil {
		t.Fatalf("turn 2 vision request failed: %v", err)
	}
	if res2.ExecutedModel != "deepseek-flash" || res2.ProviderUsed != "ds-flash" {
		t.Fatalf("turn 2 with image must break text-only sticky affinity and select deepseek-flash, got provider=%s model=%s", res2.ProviderUsed, res2.ExecutedModel)
	}
}
