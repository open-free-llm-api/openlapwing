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
	"regexp"
	"strings"
	"time"

	"github.com/open-free-llm-api/lapwing/internal/config"
	"github.com/open-free-llm-api/lapwing/internal/model"
)

const (
	defaultReplicateBaseURL = "https://api.replicate.com/v1"
	replicateURLTTL         = time.Hour
)

var (
	replicateModelRegex   = regexp.MustCompile(`^[a-zA-Z0-9._-]+/[a-zA-Z0-9._-]+$`)
	replicateVersionRegex = regexp.MustCompile(`^[a-zA-Z0-9._-]+$`)
)

type ReplicateMediaAdapter struct{}

func resolveReplicateBaseURL(prov config.ProviderConfig) string {
	u := strings.TrimRight(strings.TrimSpace(prov.BaseURL), "/")
	if u == "" {
		return defaultReplicateBaseURL
	}
	u = strings.TrimSuffix(u, "/predictions")
	u = strings.TrimSuffix(u, "/models")
	u = strings.TrimRight(u, "/")
	if !strings.HasSuffix(u, "/v1") {
		u += "/v1"
	}
	return u
}

func applyReplicateAuth(ctx context.Context, httpReq *http.Request, prov config.ProviderConfig, waitSeconds int) {
	if key := strings.TrimSpace(prov.APIKey); key != "" {
		httpReq.Header.Set("Authorization", "Bearer "+key)
	}
	if waitSeconds > 0 {
		httpReq.Header.Set("Prefer", fmt.Sprintf("wait=%d", waitSeconds))
	}
	applyForwardUserAgent(ctx, httpReq)
}

func parseReplicateTarget(rawModel string) (ownerModel string, version string, err error) {
	m := strings.TrimSpace(rawModel)
	if m == "" || strings.Contains(m, "..") {
		return "", "", fmt.Errorf("invalid replicate model id %q", rawModel)
	}
	if idx := strings.IndexByte(m, ':'); idx >= 0 {
		base := strings.TrimSpace(m[:idx])
		ver := strings.TrimSpace(m[idx+1:])
		if ver == "" || !replicateVersionRegex.MatchString(ver) {
			return "", "", fmt.Errorf("invalid replicate model version in %q", rawModel)
		}
		if base != "" && !replicateModelRegex.MatchString(base) {
			return "", "", fmt.Errorf("invalid replicate model id %q", rawModel)
		}
		return base, ver, nil
	}
	if !replicateModelRegex.MatchString(m) {
		return "", "", fmt.Errorf("invalid replicate model id %q (expected owner/name or owner/name:version)", rawModel)
	}
	return m, "", nil
}

func normalizeReplicateStatus(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "succeeded":
		return model.MediaTaskStatusCompleted
	case "failed", "canceled", "cancelled":
		return model.MediaTaskStatusFailed
	case "processing", "starting":
		return model.MediaTaskStatusInProgress
	default:
		return model.MediaTaskStatusQueued
	}
}

type replicatePrediction struct {
	ID     string          `json:"id"`
	Status string          `json:"status"`
	Output json.RawMessage `json:"output"`
	Error  json.RawMessage `json:"error"`
	Model  string          `json:"model"`
}

func extractReplicateError(raw json.RawMessage) string {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || string(trimmed) == "null" {
		return ""
	}
	var s string
	if json.Unmarshal(trimmed, &s) == nil {
		return s
	}
	var obj struct {
		Message string `json:"message"`
		Detail  string `json:"detail"`
	}
	if json.Unmarshal(trimmed, &obj) == nil {
		if obj.Message != "" {
			return obj.Message
		}
		if obj.Detail != "" {
			return obj.Detail
		}
	}
	return string(trimmed)
}

func extractReplicateURLs(raw json.RawMessage) []string {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || string(trimmed) == "null" {
		return nil
	}
	var single string
	if json.Unmarshal(trimmed, &single) == nil && strings.TrimSpace(single) != "" {
		return []string{strings.TrimSpace(single)}
	}
	var arr []string
	if json.Unmarshal(trimmed, &arr) == nil && len(arr) > 0 {
		out := make([]string, 0, len(arr))
		for _, s := range arr {
			if t := strings.TrimSpace(s); t != "" {
				out = append(out, t)
			}
		}
		return out
	}
	var obj map[string]interface{}
	if json.Unmarshal(trimmed, &obj) == nil {
		for _, k := range []string{"url", "audio", "video", "image"} {
			if s, ok := obj[k].(string); ok && strings.TrimSpace(s) != "" {
				return []string{strings.TrimSpace(s)}
			}
		}
	}
	return nil
}

func extractReplicateText(raw json.RawMessage) string {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || string(trimmed) == "null" {
		return ""
	}
	var single string
	if json.Unmarshal(trimmed, &single) == nil {
		return strings.TrimSpace(single)
	}
	var arr []string
	if json.Unmarshal(trimmed, &arr) == nil {
		return strings.TrimSpace(strings.Join(arr, ""))
	}
	var obj struct {
		Text          string `json:"text"`
		Transcription string `json:"transcription"`
	}
	if json.Unmarshal(trimmed, &obj) == nil {
		if obj.Text != "" {
			return strings.TrimSpace(obj.Text)
		}
		if obj.Transcription != "" {
			return strings.TrimSpace(obj.Transcription)
		}
	}
	return ""
}

func (a *ReplicateMediaAdapter) createPrediction(ctx context.Context, client *http.Client, prov config.ProviderConfig, targetModel string, input map[string]interface{}, waitSeconds int) (*replicatePrediction, error) {
	ownerModel, version, err := parseReplicateTarget(targetModel)
	if err != nil {
		return nil, err
	}
	base := resolveReplicateBaseURL(prov)
	var endpoint string
	payload := map[string]interface{}{"input": input}
	if version != "" {
		endpoint = base + "/predictions"
		payload["version"] = version
	} else {
		endpoint = base + "/models/" + ownerModel + "/predictions"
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
	applyReplicateAuth(ctx, httpReq, prov, waitSeconds)

	resp, err := NewSafeUpstreamHTTPClient(client, endpoint).Do(httpReq)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, newUpstreamHTTPError(resp, "[%s] replicate returned HTTP %d: %s", prov.Name, resp.StatusCode, readUpstreamErrorBody(resp.Body))
	}
	raw, err := readUpstreamBody(resp.Body, MaxImageResponseBytes)
	if err != nil {
		return nil, err
	}
	var pred replicatePrediction
	if err := json.Unmarshal(raw, &pred); err != nil {
		return nil, fmt.Errorf("[%s] invalid replicate JSON response: %w", prov.Name, err)
	}
	if strings.TrimSpace(pred.ID) == "" && normalizeReplicateStatus(pred.Status) != model.MediaTaskStatusCompleted {
		return nil, fmt.Errorf("[%s] replicate did not return prediction id", prov.Name)
	}
	return &pred, nil
}

func predictionToMediaTask(provName, targetModel, modality, prompt string, pred *replicatePrediction) *model.MediaTask {
	task := &model.MediaTask{
		Modality:       modality,
		Provider:       provName,
		Model:          targetModel,
		UpstreamTaskID: strings.TrimSpace(pred.ID),
		Status:         normalizeReplicateStatus(pred.Status),
		PromptSummary:  prompt,
		ErrorMsg:       extractReplicateError(pred.Error),
		ExpiresAt:      time.Now().Add(replicateURLTTL).Unix(),
	}
	if task.Status == model.MediaTaskStatusCompleted {
		task.Progress = 100
		urls := extractReplicateURLs(pred.Output)
		if len(urls) > 0 {
			task.OutputURL = urls[0]
			fallback := "video/mp4"
			if modality == "image" {
				fallback = "image/png"
			} else if modality == "music" || modality == "audio_tts" {
				fallback = "audio/mpeg"
			}
			task.MimeType = inferMimeTypeFromURI(task.OutputURL, fallback)
		}
	}
	task.FillURLAliases()
	return task
}

func (a *ReplicateMediaAdapter) GenerateImages(ctx context.Context, client *http.Client, prov config.ProviderConfig, targetModel string, req model.ImageGenRequest) (*model.ImageGenResponse, error) {
	input := map[string]interface{}{"prompt": req.Prompt}
	if req.N > 0 {
		input["num_outputs"] = req.N
	}
	if req.AspectRatio != "" {
		input["aspect_ratio"] = req.AspectRatio
	} else if ar := sizeToAspectRatio(req.Size); ar != "" {
		input["aspect_ratio"] = ar
	}
	if req.NegativePrompt != "" {
		input["negative_prompt"] = req.NegativePrompt
	}
	if req.ImageURL != "" {
		input["image"] = req.ImageURL
	}
	if req.OutputFormat != "" {
		input["output_format"] = req.OutputFormat
	}
	if req.Seed != nil {
		input["seed"] = *req.Seed
	}
	for k, v := range req.Extra {
		if _, exists := input[k]; !exists {
			input[k] = v
		}
	}

	pred, err := a.createPrediction(ctx, client, prov, targetModel, input, 60)
	if err != nil {
		return nil, err
	}
	status := normalizeReplicateStatus(pred.Status)
	if status == model.MediaTaskStatusFailed {
		return nil, fmt.Errorf("[%s] replicate image failed: %s", prov.Name, extractReplicateError(pred.Error))
	}
	if status != model.MediaTaskStatusCompleted {
		return &model.ImageGenResponse{
			Created:       time.Now().Unix(),
			Model:         targetModel,
			ProviderUsed:  prov.Name,
			ExecutedModel: targetModel,
			Task:          predictionToMediaTask(prov.Name, targetModel, "image", req.Prompt, pred),
		}, nil
	}
	urls := extractReplicateURLs(pred.Output)
	data := make([]model.ImageGenData, 0, len(urls))
	for _, u := range urls {
		data = append(data, model.ImageGenData{
			URL:      u,
			MimeType: inferMimeTypeFromURI(u, "image/png"),
		})
	}
	if len(data) == 0 {
		return nil, fmt.Errorf("[%s] replicate returned no image URLs", prov.Name)
	}
	return &model.ImageGenResponse{
		Created:       time.Now().Unix(),
		Data:          data,
		Model:         targetModel,
		ProviderUsed:  prov.Name,
		ExecutedModel: targetModel,
	}, nil
}

func (a *ReplicateMediaAdapter) GenerateSpeech(ctx context.Context, client *http.Client, prov config.ProviderConfig, targetModel string, req model.SpeechRequest) (*model.SpeechResponse, error) {
	text := req.EffectiveText()
	input := map[string]interface{}{"text": text}
	if req.Voice != "" {
		input["voice"] = req.Voice
	}
	if req.Speed != nil && *req.Speed > 0 {
		input["speed"] = *req.Speed
	}
	if req.Language != "" {
		input["language"] = req.Language
	}
	for k, v := range req.Extra {
		if _, exists := input[k]; !exists {
			input[k] = v
		}
	}

	pred, err := a.createPrediction(ctx, client, prov, targetModel, input, 60)
	if err != nil {
		return nil, err
	}
	status := normalizeReplicateStatus(pred.Status)
	if status == model.MediaTaskStatusFailed {
		return nil, fmt.Errorf("[%s] replicate TTS failed: %s", prov.Name, extractReplicateError(pred.Error))
	}
	if status != model.MediaTaskStatusCompleted {
		return &model.SpeechResponse{
			ProviderUsed:  prov.Name,
			ExecutedModel: targetModel,
			Task:          predictionToMediaTask(prov.Name, targetModel, "audio_tts", text, pred),
		}, nil
	}
	urls := extractReplicateURLs(pred.Output)
	if len(urls) == 0 {
		return nil, fmt.Errorf("[%s] replicate TTS returned no audio URL", prov.Name)
	}
	audioURL := urls[0]
	audioBytes, ct, dlErr := FetchSafeMediaBytes(ctx, client, audioURL, MaxAudioBytes, nil)
	if dlErr != nil {
		return &model.SpeechResponse{
			AudioURL:      audioURL,
			ContentType:   inferMimeTypeFromURI(audioURL, AudioFormatToContentType(req.ResponseFormat)),
			Format:        req.ResponseFormat,
			ProviderUsed:  prov.Name,
			ExecutedModel: targetModel,
		}, nil
	}
	return &model.SpeechResponse{
		AudioBytes:    audioBytes,
		AudioURL:      audioURL,
		ContentType:   ct,
		Format:        req.ResponseFormat,
		ProviderUsed:  prov.Name,
		ExecutedModel: targetModel,
	}, nil
}

func (a *ReplicateMediaAdapter) TranscribeAudio(ctx context.Context, client *http.Client, prov config.ProviderConfig, targetModel string, req model.AudioTranscribeRequest) (*model.AudioTranscribeResponse, error) {
	audioInput := strings.TrimSpace(req.AudioURL)
	if audioInput == "" && len(req.FileData) > 0 {
		mt := req.MimeType
		if mt == "" {
			mt = inferMimeTypeFromURI(req.FileName, "audio/mpeg")
		}
		audioInput = fmt.Sprintf("data:%s;base64,%s", mt, base64.StdEncoding.EncodeToString(req.FileData))
	}
	if audioInput == "" {
		return nil, fmt.Errorf("[%s] HTTP 400: audio input is required", prov.Name)
	}
	input := map[string]interface{}{"audio": audioInput}
	if req.Language != "" {
		input["language"] = req.Language
	}
	if req.Prompt != "" {
		input["initial_prompt"] = req.Prompt
	}

	pred, err := a.createPrediction(ctx, client, prov, targetModel, input, 60)
	if err != nil {
		return nil, err
	}
	status := normalizeReplicateStatus(pred.Status)
	if status == model.MediaTaskStatusFailed {
		return nil, fmt.Errorf("[%s] replicate transcription failed: %s", prov.Name, extractReplicateError(pred.Error))
	}
	if status != model.MediaTaskStatusCompleted {
		return nil, fmt.Errorf("[%s] replicate transcription timed out while %s (prediction %s)", prov.Name, pred.Status, pred.ID)
	}
	return &model.AudioTranscribeResponse{
		Text:          extractReplicateText(pred.Output),
		Language:      req.Language,
		ProviderUsed:  prov.Name,
		ExecutedModel: targetModel,
	}, nil
}

func (a *ReplicateMediaAdapter) GenerateMusic(ctx context.Context, client *http.Client, prov config.ProviderConfig, targetModel string, req model.MusicGenRequest) (*model.MusicGenResponse, error) {
	input := map[string]interface{}{"prompt": req.Prompt}
	if req.Duration > 0 {
		input["duration"] = req.Duration
	}
	if req.Seed != nil {
		input["seed"] = *req.Seed
	}
	if req.Lyrics != "" {
		input["lyrics"] = req.Lyrics
	}
	for k, v := range req.Extra {
		if _, exists := input[k]; !exists {
			input[k] = v
		}
	}

	pred, err := a.createPrediction(ctx, client, prov, targetModel, input, 60)
	if err != nil {
		return nil, err
	}
	status := normalizeReplicateStatus(pred.Status)
	if status == model.MediaTaskStatusFailed {
		return nil, fmt.Errorf("[%s] replicate music failed: %s", prov.Name, extractReplicateError(pred.Error))
	}
	if status != model.MediaTaskStatusCompleted {
		return &model.MusicGenResponse{
			ProviderUsed:  prov.Name,
			ExecutedModel: targetModel,
			Task:          predictionToMediaTask(prov.Name, targetModel, "music", req.Prompt, pred),
		}, nil
	}
	urls := extractReplicateURLs(pred.Output)
	if len(urls) == 0 {
		return nil, fmt.Errorf("[%s] replicate music returned no audio URL", prov.Name)
	}
	return &model.MusicGenResponse{
		AudioURL:      urls[0],
		ContentType:   inferMimeTypeFromURI(urls[0], "audio/mpeg"),
		ProviderUsed:  prov.Name,
		ExecutedModel: targetModel,
	}, nil
}

func (a *ReplicateMediaAdapter) CreateTask(ctx context.Context, client *http.Client, prov config.ProviderConfig, targetModel string, req model.MediaTaskRequest) (*model.MediaTask, error) {
	modality := req.Modality
	if modality == "" {
		modality = "video"
	}
	input := map[string]interface{}{"prompt": req.Prompt}
	if req.AspectRatio != "" {
		input["aspect_ratio"] = req.AspectRatio
	}
	if req.Duration > 0 {
		input["duration"] = req.Duration
	}
	if req.Resolution != "" {
		input["resolution"] = req.Resolution
	}
	if req.NegativePrompt != "" {
		input["negative_prompt"] = req.NegativePrompt
	}
	if req.ImageURL != "" {
		input["image"] = req.ImageURL
	}
	if req.LastFrameURL != "" {
		input["last_frame_image"] = req.LastFrameURL
	}
	if req.Seed != nil {
		input["seed"] = *req.Seed
	}
	for k, v := range req.Extra {
		if _, exists := input[k]; !exists {
			input[k] = v
		}
	}

	pred, err := a.createPrediction(ctx, client, prov, targetModel, input, 0)
	if err != nil {
		return nil, err
	}
	return predictionToMediaTask(prov.Name, targetModel, modality, req.Prompt, pred), nil
}

func (a *ReplicateMediaAdapter) GetTask(ctx context.Context, client *http.Client, prov config.ProviderConfig, task *model.MediaTask) (*model.MediaTask, error) {
	if task == nil || strings.TrimSpace(task.UpstreamTaskID) == "" {
		return nil, errors.New("missing replicate prediction id")
	}
	base := resolveReplicateBaseURL(prov)
	endpoint := fmt.Sprintf("%s/predictions/%s", base, url.PathEscape(task.UpstreamTaskID))
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, err
	}
	applyReplicateAuth(ctx, httpReq, prov, 0)

	resp, err := NewSafeUpstreamHTTPClient(client, endpoint).Do(httpReq)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, newUpstreamHTTPError(resp, "[%s] replicate status returned HTTP %d: %s", prov.Name, resp.StatusCode, readUpstreamErrorBody(resp.Body))
	}
	raw, err := readUpstreamBody(resp.Body, MaxImageResponseBytes)
	if err != nil {
		return nil, err
	}
	var pred replicatePrediction
	if err := json.Unmarshal(raw, &pred); err != nil {
		return nil, err
	}

	updated := *task
	updated.Status = normalizeReplicateStatus(pred.Status)
	if msg := extractReplicateError(pred.Error); msg != "" {
		updated.ErrorMsg = msg
	}
	if updated.Status == model.MediaTaskStatusCompleted {
		updated.Progress = 100
		if urls := extractReplicateURLs(pred.Output); len(urls) > 0 {
			updated.OutputURL = urls[0]
			if updated.MimeType == "" {
				fallback := "video/mp4"
				if updated.Modality == "image" {
					fallback = "image/png"
				} else if updated.Modality == "music" || updated.Modality == "audio_tts" {
					fallback = "audio/mpeg"
				}
				updated.MimeType = inferMimeTypeFromURI(updated.OutputURL, fallback)
			}
		}
	}
	updated.FillURLAliases()
	return &updated, nil
}

func (a *ReplicateMediaAdapter) FetchTaskContent(ctx context.Context, client *http.Client, prov config.ProviderConfig, task *model.MediaTask) (io.ReadCloser, string, error) {
	if task == nil || strings.TrimSpace(task.OutputURL) == "" {
		return nil, "", errors.New("no media output URL available")
	}
	return OpenSafeMediaStream(ctx, client, task.OutputURL, MaxMediaDownloadBytes, nil)
}
