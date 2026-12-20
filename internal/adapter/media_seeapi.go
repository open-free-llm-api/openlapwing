package adapter

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/open-free-llm-api/lapwing/internal/config"
	"github.com/open-free-llm-api/lapwing/internal/model"
)

const (
	defaultSeeAPIBaseURL = "https://api.seeapi.com/v1"
	seeAPISyncPollWait   = 90 * time.Second
)

type SeeAPIMediaAdapter struct{}

func resolveSeeAPIBaseURL(prov config.ProviderConfig) string {
	u := strings.TrimRight(strings.TrimSpace(prov.BaseURL), "/")
	if u == "" {
		return defaultSeeAPIBaseURL
	}
	for _, suffix := range []string{"/chat/completions", "/responses", "/messages", "/generations", "/models"} {
		if strings.HasSuffix(strings.ToLower(u), suffix) {
			u = strings.TrimRight(u[:len(u)-len(suffix)], "/")
		}
	}
	if !strings.HasSuffix(strings.ToLower(u), "/v1") {
		u += "/v1"
	}
	return u
}

func newSeeAPIIdempotencyKey() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return fmt.Sprintf("lapwing-%d", time.Now().UnixNano())
	}
	return "lapwing-" + hex.EncodeToString(b[:])
}

func applySeeAPIAuth(ctx context.Context, httpReq *http.Request, prov config.ProviderConfig) {
	if key := strings.TrimSpace(prov.APIKey); key != "" {
		httpReq.Header.Set("Authorization", "Bearer "+key)
	}
	applyForwardUserAgent(ctx, httpReq)
}

func normalizeSeeAPIStatus(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "completed", "succeeded", "success":
		return model.MediaTaskStatusCompleted
	case "failed", "error", "canceled", "cancelled":
		return model.MediaTaskStatusFailed
	case "processing", "running", "starting", "in_progress":
		return model.MediaTaskStatusInProgress
	default:
		return model.MediaTaskStatusQueued
	}
}

type seeAPIAsset struct {
	AssetID  string `json:"asset_id"`
	Type     string `json:"type"`
	URL      string `json:"url"`
	MimeType string `json:"mime_type"`
}

type seeAPIGeneration struct {
	ID       string          `json:"id"`
	Model    string          `json:"model"`
	Endpoint string          `json:"endpoint"`
	Status   string          `json:"status"`
	Progress int             `json:"progress"`
	Error    json.RawMessage `json:"error"`
	Result   struct {
		Assets []seeAPIAsset `json:"assets"`
		URL    string        `json:"url"`
	} `json:"result"`
}

func extractSeeAPIError(raw json.RawMessage) string {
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
		Error   string `json:"error"`
	}
	if json.Unmarshal(trimmed, &obj) == nil {
		if obj.Message != "" {
			return obj.Message
		}
		if obj.Error != "" {
			return obj.Error
		}
	}
	return string(trimmed)
}

func parseSeeAPIGeneration(raw []byte) (seeAPIGeneration, error) {
	var env struct {
		Generation *seeAPIGeneration `json:"generation"`
	}
	if err := json.Unmarshal(raw, &env); err == nil && env.Generation != nil && (env.Generation.ID != "" || env.Generation.Status != "") {
		return *env.Generation, nil
	}
	var direct seeAPIGeneration
	if err := json.Unmarshal(raw, &direct); err != nil {
		return seeAPIGeneration{}, err
	}
	return direct, nil
}

func mergeSeeAPIExtra(input map[string]interface{}, extra map[string]interface{}, defaultEndpoint string) string {
	endpoint := defaultEndpoint
	for k, v := range extra {
		if k == "endpoint" {
			if s, ok := v.(string); ok && strings.TrimSpace(s) != "" {
				endpoint = strings.TrimSpace(s)
			}
			continue
		}
		if _, exists := input[k]; !exists {
			input[k] = v
		}
	}
	return endpoint
}

func (a *SeeAPIMediaAdapter) submitGeneration(ctx context.Context, client *http.Client, prov config.ProviderConfig, targetModel, endpoint string, input map[string]interface{}, modality, prompt string) (*model.MediaTask, []seeAPIAsset, error) {
	base := resolveSeeAPIBaseURL(prov)
	payload := map[string]interface{}{
		"model":    strings.TrimSpace(targetModel),
		"endpoint": endpoint,
		"input":    input,
	}
	bodyBytes, err := json.Marshal(payload)
	if err != nil {
		return nil, nil, err
	}
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, base+"/generations", bytes.NewReader(bodyBytes))
	if err != nil {
		return nil, nil, redactQueryKeyErr(err, prov.APIKey)
	}
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("Idempotency-Key", newSeeAPIIdempotencyKey())
	applySeeAPIAuth(ctx, httpReq, prov)

	resp, err := NewSafeUpstreamHTTPClient(client, httpReq.URL.String()).Do(httpReq)
	if err != nil {
		return nil, nil, redactQueryKeyErr(err, prov.APIKey)
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, nil, newUpstreamHTTPError(resp, "[%s] SeeAPI returned HTTP %d: %s", prov.Name, resp.StatusCode, readUpstreamErrorBody(resp.Body))
	}
	raw, err := readUpstreamBody(resp.Body, maxUpstreamResponseBytes)
	if err != nil {
		return nil, nil, err
	}
	gen, err := parseSeeAPIGeneration(raw)
	if err != nil {
		return nil, nil, fmt.Errorf("[%s] invalid SeeAPI JSON response: %w", prov.Name, err)
	}
	if strings.TrimSpace(gen.ID) == "" {
		return nil, nil, fmt.Errorf("[%s] SeeAPI did not return generation.id", prov.Name)
	}
	status := normalizeSeeAPIStatus(gen.Status)
	task := &model.MediaTask{
		Modality:       modality,
		Provider:       prov.Name,
		Model:          targetModel,
		UpstreamTaskID: strings.TrimSpace(gen.ID),
		Status:         status,
		Progress:       gen.Progress,
		PromptSummary:  prompt,
		ErrorMsg:       extractSeeAPIError(gen.Error),
	}
	assets := gen.Result.Assets
	if len(assets) == 0 && strings.TrimSpace(gen.Result.URL) != "" {
		assets = []seeAPIAsset{{URL: strings.TrimSpace(gen.Result.URL)}}
	}
	if status == model.MediaTaskStatusCompleted && len(assets) > 0 {
		task.OutputURL = strings.TrimSpace(assets[0].URL)
		task.MimeType = strings.TrimSpace(assets[0].MimeType)
		task.FillURLAliases()
	}
	return task, assets, nil
}

func (a *SeeAPIMediaAdapter) pollGeneration(ctx context.Context, client *http.Client, prov config.ProviderConfig, task *model.MediaTask) (*model.MediaTask, []seeAPIAsset, error) {
	if task == nil || strings.TrimSpace(task.UpstreamTaskID) == "" {
		return nil, nil, errors.New("missing SeeAPI task id")
	}
	base := resolveSeeAPIBaseURL(prov)
	targetURL := fmt.Sprintf("%s/generations/%s", base, url.PathEscape(strings.TrimSpace(task.UpstreamTaskID)))
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodGet, targetURL, nil)
	if err != nil {
		return nil, nil, redactQueryKeyErr(err, prov.APIKey)
	}
	applySeeAPIAuth(ctx, httpReq, prov)

	resp, err := NewSafeUpstreamHTTPClient(client, targetURL).Do(httpReq)
	if err != nil {
		return nil, nil, redactQueryKeyErr(err, prov.APIKey)
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, nil, newUpstreamHTTPError(resp, "[%s] SeeAPI task status returned HTTP %d: %s", prov.Name, resp.StatusCode, readUpstreamErrorBody(resp.Body))
	}
	raw, err := readUpstreamBody(resp.Body, maxUpstreamResponseBytes)
	if err != nil {
		return nil, nil, err
	}
	gen, err := parseSeeAPIGeneration(raw)
	if err != nil {
		return nil, nil, fmt.Errorf("[%s] invalid SeeAPI task status JSON: %w", prov.Name, err)
	}
	out := *task
	out.Status = normalizeSeeAPIStatus(gen.Status)
	if gen.Progress > 0 {
		out.Progress = gen.Progress
	} else if out.Status == model.MediaTaskStatusCompleted {
		out.Progress = 100
	}
	if errMsg := extractSeeAPIError(gen.Error); errMsg != "" {
		out.ErrorMsg = errMsg
	}
	assets := gen.Result.Assets
	if len(assets) == 0 && strings.TrimSpace(gen.Result.URL) != "" {
		assets = []seeAPIAsset{{URL: strings.TrimSpace(gen.Result.URL)}}
	}
	if out.Status == model.MediaTaskStatusCompleted && len(assets) > 0 {
		out.OutputURL = strings.TrimSpace(assets[0].URL)
		out.MimeType = strings.TrimSpace(assets[0].MimeType)
		out.FillURLAliases()
	}
	return &out, assets, nil
}

func (a *SeeAPIMediaAdapter) GenerateImages(ctx context.Context, client *http.Client, prov config.ProviderConfig, targetModel string, req model.ImageGenRequest) (*model.ImageGenResponse, error) {
	input := map[string]interface{}{
		"prompt": req.Prompt,
	}
	if req.AspectRatio != "" {
		input["aspect_ratio"] = req.AspectRatio
	} else if ar := sizeToAspectRatio(req.Size); ar != "" {
		input["aspect_ratio"] = ar
	}
	if req.Size != "" {
		input["resolution"] = req.Size
	}
	if req.NegativePrompt != "" {
		input["negative_prompt"] = req.NegativePrompt
	}
	if req.ImageURL != "" {
		input["image_url"] = req.ImageURL
	}
	if req.Seed != nil {
		input["seed"] = *req.Seed
	}
	defaultEp := "text-to-image"
	if strings.TrimSpace(req.ImageURL) != "" {
		defaultEp = "image-to-image"
	}
	endpoint := mergeSeeAPIExtra(input, req.Extra, defaultEp)

	task, assets, err := a.submitGeneration(ctx, client, prov, targetModel, endpoint, input, "image", req.Prompt)
	if err != nil {
		return nil, err
	}
	if task.Status == model.MediaTaskStatusCompleted {
		if len(assets) == 0 {
			return nil, fmt.Errorf("[%s] SeeAPI image task completed with no assets", prov.Name)
		}
		return buildSeeAPIImageResponse(targetModel, prov.Name, assets), nil
	}
	if task.Status == model.MediaTaskStatusFailed {
		return nil, fmt.Errorf("[%s] SeeAPI image task failed: %s", prov.Name, task.ErrorMsg)
	}

	pollCtx, cancel := context.WithTimeout(ctx, seeAPISyncPollWait)
	defer cancel()
	ticker := time.NewTicker(1500 * time.Millisecond)
	defer ticker.Stop()

	cur := task
	consecutiveErrors := 0
	for {
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-pollCtx.Done():
			return &model.ImageGenResponse{
				Created:       time.Now().Unix(),
				Model:         targetModel,
				ProviderUsed:  prov.Name,
				ExecutedModel: targetModel,
				Task:          cur,
			}, nil
		case <-ticker.C:
			updated, polledAssets, qErr := a.pollGeneration(pollCtx, client, prov, cur)
			if qErr != nil {
				if ctx.Err() != nil {
					return nil, ctx.Err()
				}
				consecutiveErrors++
				if consecutiveErrors <= 2 {
					continue
				}
				if cur != nil && strings.TrimSpace(cur.UpstreamTaskID) != "" {
					return &model.ImageGenResponse{
						Created:       time.Now().Unix(),
						Model:         targetModel,
						ProviderUsed:  prov.Name,
						ExecutedModel: targetModel,
						Task:          cur,
					}, nil
				}
				return nil, qErr
			}
			consecutiveErrors = 0
			cur = updated
			if cur.Status == model.MediaTaskStatusCompleted {
				if len(polledAssets) == 0 {
					return nil, fmt.Errorf("[%s] SeeAPI image task completed with no assets", prov.Name)
				}
				return buildSeeAPIImageResponse(targetModel, prov.Name, polledAssets), nil
			}
			if cur.Status == model.MediaTaskStatusFailed {
				return nil, fmt.Errorf("[%s] SeeAPI image task failed: %s", prov.Name, cur.ErrorMsg)
			}
		}
	}
}

func buildSeeAPIImageResponse(targetModel, provName string, assets []seeAPIAsset) *model.ImageGenResponse {
	data := make([]model.ImageGenData, 0, len(assets))
	for _, ast := range assets {
		if strings.TrimSpace(ast.URL) == "" {
			continue
		}
		mt := strings.TrimSpace(ast.MimeType)
		if mt == "" {
			mt = "image/png"
		}
		data = append(data, model.ImageGenData{
			URL:      strings.TrimSpace(ast.URL),
			MimeType: mt,
		})
	}
	return &model.ImageGenResponse{
		Created:       time.Now().Unix(),
		Data:          data,
		Model:         targetModel,
		ProviderUsed:  provName,
		ExecutedModel: targetModel,
	}
}

func (a *SeeAPIMediaAdapter) GenerateSpeech(ctx context.Context, client *http.Client, prov config.ProviderConfig, targetModel string, req model.SpeechRequest) (*model.SpeechResponse, error) {
	input := map[string]interface{}{
		"text": req.EffectiveText(),
	}
	if req.Voice != "" {
		input["voice"] = req.Voice
	}
	if req.Speed != nil && *req.Speed > 0 {
		input["speed"] = *req.Speed
	}
	if req.Language != "" {
		input["language"] = req.Language
	}
	if req.Instructions != "" {
		input["instructions"] = req.Instructions
	}
	if req.ResponseFormat != "" {
		input["format"] = req.ResponseFormat
	}
	endpoint := mergeSeeAPIExtra(input, req.Extra, "text-to-speech")
	task, _, err := a.submitGeneration(ctx, client, prov, targetModel, endpoint, input, "audio_tts", req.EffectiveText())
	if err != nil {
		return nil, err
	}
	if task.Status == model.MediaTaskStatusFailed {
		return nil, fmt.Errorf("[%s] SeeAPI speech task failed: %s", prov.Name, task.ErrorMsg)
	}
	if task.Status == model.MediaTaskStatusCompleted && task.OutputURL != "" {
		ct := AudioFormatToContentType(req.ResponseFormat)
		if task.MimeType != "" {
			ct = task.MimeType
		}
		if audioBytes, dlCT, dlErr := FetchSafeMediaBytes(ctx, client, task.OutputURL, MaxAudioBytes, nil); dlErr == nil && len(audioBytes) > 0 {
			if dlCT != "" && !strings.EqualFold(dlCT, "application/octet-stream") {
				ct = dlCT
			}
			return &model.SpeechResponse{
				AudioBytes:    audioBytes,
				AudioURL:      task.OutputURL,
				ContentType:   ct,
				Format:        req.ResponseFormat,
				ProviderUsed:  prov.Name,
				ExecutedModel: targetModel,
			}, nil
		}
		return &model.SpeechResponse{
			AudioURL:      task.OutputURL,
			ContentType:   ct,
			Format:        req.ResponseFormat,
			ProviderUsed:  prov.Name,
			ExecutedModel: targetModel,
		}, nil
	}
	return &model.SpeechResponse{
		ContentType:   AudioFormatToContentType(req.ResponseFormat),
		Format:        req.ResponseFormat,
		ProviderUsed:  prov.Name,
		ExecutedModel: targetModel,
		Task:          task,
	}, nil
}

func (a *SeeAPIMediaAdapter) TranscribeAudio(_ context.Context, _ *http.Client, _ config.ProviderConfig, _ string, _ model.AudioTranscribeRequest) (*model.AudioTranscribeResponse, error) {
	return nil, errors.New("HTTP 400: SeeAPI adapter does not currently support direct audio transcription")
}

func (a *SeeAPIMediaAdapter) GenerateMusic(ctx context.Context, client *http.Client, prov config.ProviderConfig, targetModel string, req model.MusicGenRequest) (*model.MusicGenResponse, error) {
	input := map[string]interface{}{
		"prompt": req.Prompt,
	}
	if req.NegativePrompt != "" {
		input["negative_prompt"] = req.NegativePrompt
	}
	if req.Title != "" {
		input["title"] = req.Title
	}
	if req.Style != "" {
		input["style"] = req.Style
	}
	if req.Lyrics != "" {
		input["lyrics"] = req.Lyrics
	}
	if req.Instrumental {
		input["instrumental"] = true
	}
	if req.Duration > 0 {
		input["duration_seconds"] = req.Duration
	}
	if req.Seed != nil {
		input["seed"] = *req.Seed
	}
	endpoint := mergeSeeAPIExtra(input, req.Extra, "text-to-music")
	task, _, err := a.submitGeneration(ctx, client, prov, targetModel, endpoint, input, "music", req.Prompt)
	if err != nil {
		return nil, err
	}
	if task.Status == model.MediaTaskStatusFailed {
		return nil, fmt.Errorf("[%s] SeeAPI music task failed: %s", prov.Name, task.ErrorMsg)
	}
	if task.Status == model.MediaTaskStatusCompleted && task.OutputURL != "" {
		return &model.MusicGenResponse{
			AudioURL:      task.OutputURL,
			ContentType:   task.MimeType,
			ProviderUsed:  prov.Name,
			ExecutedModel: targetModel,
		}, nil
	}
	return &model.MusicGenResponse{
		AudioURL:      task.OutputURL,
		ContentType:   task.MimeType,
		ProviderUsed:  prov.Name,
		ExecutedModel: targetModel,
		Task:          task,
	}, nil
}

func (a *SeeAPIMediaAdapter) CreateTask(ctx context.Context, client *http.Client, prov config.ProviderConfig, targetModel string, req model.MediaTaskRequest) (*model.MediaTask, error) {
	modality := strings.ToLower(strings.TrimSpace(req.Modality))
	if modality == "" {
		modality = "video"
	}
	input := map[string]interface{}{
		"prompt": req.Prompt,
	}
	if req.AspectRatio != "" {
		input["aspect_ratio"] = req.AspectRatio
	}
	if req.Resolution != "" {
		input["resolution"] = req.Resolution
	}
	if req.Duration > 0 {
		input["duration_seconds"] = req.Duration
	}
	if req.NegativePrompt != "" {
		input["negative_prompt"] = req.NegativePrompt
	}
	if req.ImageURL != "" {
		input["first_frame_image"] = req.ImageURL
	}
	if req.LastFrameURL != "" {
		input["last_frame_image"] = req.LastFrameURL
	}
	if req.Seed != nil {
		input["seed"] = *req.Seed
	}
	defaultEp := "text-to-video"
	if modality == "image" {
		if strings.TrimSpace(req.ImageURL) != "" {
			defaultEp = "image-to-image"
		} else {
			defaultEp = "text-to-image"
		}
	} else if modality == "audio_tts" {
		defaultEp = "text-to-speech"
	} else if modality == "music" {
		defaultEp = "text-to-music"
	} else if strings.TrimSpace(req.ImageURL) != "" {
		defaultEp = "image-to-video"
	}
	endpoint := mergeSeeAPIExtra(input, req.Extra, defaultEp)
	task, _, err := a.submitGeneration(ctx, client, prov, targetModel, endpoint, input, modality, req.Prompt)
	return task, err
}

func (a *SeeAPIMediaAdapter) GetTask(ctx context.Context, client *http.Client, prov config.ProviderConfig, task *model.MediaTask) (*model.MediaTask, error) {
	updated, _, err := a.pollGeneration(ctx, client, prov, task)
	return updated, err
}

func (a *SeeAPIMediaAdapter) FetchTaskContent(ctx context.Context, client *http.Client, _ config.ProviderConfig, task *model.MediaTask) (io.ReadCloser, string, error) {
	if task == nil || strings.TrimSpace(task.OutputURL) == "" {
		return nil, "", errors.New("task has no downloadable output URL")
	}
	return OpenSafeMediaStream(ctx, client, task.OutputURL, MaxMediaDownloadBytes, nil)
}
