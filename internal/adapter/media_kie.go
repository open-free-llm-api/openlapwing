package adapter

import (
	"bytes"
	"context"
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
	defaultKieBaseURL = "https://api.kie.ai"
	kieRetentionDays  = 14
)

type KieMediaAdapter struct{}

func resolveKieBaseURL(prov config.ProviderConfig) string {
	u := strings.TrimRight(strings.TrimSpace(prov.BaseURL), "/")
	if u == "" {
		return defaultKieBaseURL
	}
	for _, suf := range []string{"/models", "/api/v1", "/v1"} {
		u = strings.TrimSuffix(u, suf)
	}
	return strings.TrimRight(u, "/")
}

func applyKieAuth(ctx context.Context, httpReq *http.Request, prov config.ProviderConfig) {
	if key := strings.TrimSpace(prov.APIKey); key != "" {
		httpReq.Header.Set("Authorization", "Bearer "+key)
	}
	applyForwardUserAgent(ctx, httpReq)
}

func isKieSunoModel(modelName string) bool {
	nl := strings.ToLower(strings.TrimSpace(modelName))
	return strings.Contains(nl, "suno") || nl == "v3_5" || nl == "v4" || nl == "v4_5" || nl == "v4_5plus" || nl == "v5"
}

func isKieVeoModel(modelName string) bool {
	nl := strings.ToLower(strings.TrimSpace(modelName))
	return strings.HasPrefix(nl, "veo")
}

func normalizeKieState(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "success", "first_success", "completed":
		return model.MediaTaskStatusCompleted
	case "fail", "failed", "create_task_failed", "generate_audio_failed", "callback_exception", "sensitive_word_error":
		return model.MediaTaskStatusFailed
	case "generating", "processing", "running", "text_success":
		return model.MediaTaskStatusInProgress
	default:
		return model.MediaTaskStatusQueued
	}
}

func (a *KieMediaAdapter) submitJob(ctx context.Context, client *http.Client, prov config.ProviderConfig, endpoint string, payload map[string]interface{}, targetModel, modality, prompt string) (*model.MediaTask, error) {
	base := resolveKieBaseURL(prov)
	bodyBytes, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, base+endpoint, bytes.NewReader(bodyBytes))
	if err != nil {
		return nil, err
	}
	httpReq.Header.Set("Content-Type", "application/json")
	applyKieAuth(ctx, httpReq, prov)

	resp, err := NewSafeUpstreamHTTPClient(client, httpReq.URL.String()).Do(httpReq)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, newUpstreamHTTPError(resp, "[%s] kie.ai returned HTTP %d: %s", prov.Name, resp.StatusCode, readUpstreamErrorBody(resp.Body))
	}
	raw, err := readUpstreamBody(resp.Body, maxUpstreamResponseBytes)
	if err != nil {
		return nil, err
	}
	var env struct {
		Code int    `json:"code"`
		Msg  string `json:"msg"`
		Data struct {
			TaskID string `json:"taskId"`
		} `json:"data"`
	}
	if err := json.Unmarshal(raw, &env); err != nil {
		return nil, fmt.Errorf("[%s] invalid kie.ai JSON response: %w", prov.Name, err)
	}
	if env.Code != 0 && env.Code != 200 {
		return nil, fmt.Errorf("[%s] kie.ai error (%d): %s", prov.Name, env.Code, env.Msg)
	}
	if strings.TrimSpace(env.Data.TaskID) == "" {
		return nil, fmt.Errorf("[%s] kie.ai did not return taskId", prov.Name)
	}

	statusPath := "/api/v1/jobs/recordInfo"
	if endpoint == "/api/v1/generate" {
		statusPath = "/api/v1/generate/record-info"
	} else if endpoint == "/api/v1/veo/generate" {
		statusPath = "/api/v1/veo/record-info"
	}

	return &model.MediaTask{
		Modality:       modality,
		Provider:       prov.Name,
		Model:          targetModel,
		UpstreamTaskID: strings.TrimSpace(env.Data.TaskID),
		StatusURL:      statusPath,
		Status:         model.MediaTaskStatusQueued,
		PromptSummary:  prompt,
		ExpiresAt:      time.Now().Add(kieRetentionDays * 24 * time.Hour).Unix(),
	}, nil
}

func (a *KieMediaAdapter) GenerateImages(ctx context.Context, client *http.Client, prov config.ProviderConfig, targetModel string, req model.ImageGenRequest) (*model.ImageGenResponse, error) {
	input := map[string]interface{}{
		"prompt": req.Prompt,
	}
	if req.AspectRatio != "" {
		input["aspect_ratio"] = req.AspectRatio
	} else if req.Size != "" {
		if ar := sizeToAspectRatio(req.Size); ar != "" {
			input["aspect_ratio"] = ar
		}
	}
	if req.NegativePrompt != "" {
		input["negative_prompt"] = req.NegativePrompt
	}
	if req.ImageURL != "" {
		input["image_urls"] = []string{req.ImageURL}
	}
	for k, v := range req.Extra {
		if _, exists := input[k]; !exists {
			input[k] = v
		}
	}
	payload := map[string]interface{}{
		"model": strings.TrimSpace(targetModel),
		"input": input,
	}
	task, err := a.submitJob(ctx, client, prov, "/api/v1/jobs/createTask", payload, targetModel, "image", req.Prompt)
	if err != nil {
		return nil, err
	}

	// Poll briefly so standard synchronous /v1/images/generations callers get URLs right away when fast.
	pollCtx, cancel := context.WithTimeout(ctx, 90*time.Second)
	defer cancel()
	ticker := time.NewTicker(1500 * time.Millisecond)
	defer ticker.Stop()

	cur := task
	consecutiveErrors := 0
	for {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		updated, qErr := a.GetTask(pollCtx, client, prov, cur)
		if qErr != nil {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			consecutiveErrors++
			if consecutiveErrors <= 2 {
				select {
				case <-ctx.Done():
					return nil, ctx.Err()
				case <-pollCtx.Done():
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
				case <-ticker.C:
					continue
				}
			}
			// Task was already created & billed on kie.ai: hand back the in-flight task so
			// the router does not fail over to another provider and double-bill.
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
			return &model.ImageGenResponse{
				Created: time.Now().Unix(),
				Data: []model.ImageGenData{
					{
						URL:      cur.OutputURL,
						MimeType: cur.MimeType,
					},
				},
				Model:         targetModel,
				ProviderUsed:  prov.Name,
				ExecutedModel: targetModel,
			}, nil
		}
		if cur.Status == model.MediaTaskStatusFailed {
			return nil, fmt.Errorf("[%s] kie.ai image task failed: %s", prov.Name, cur.ErrorMsg)
		}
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
		}
	}
}

func (a *KieMediaAdapter) GenerateSpeech(ctx context.Context, client *http.Client, prov config.ProviderConfig, targetModel string, req model.SpeechRequest) (*model.SpeechResponse, error) {
	input := map[string]interface{}{
		"text":   req.EffectiveText(),
		"prompt": req.EffectiveText(),
	}
	if req.Voice != "" {
		input["voice"] = req.Voice
	}
	if req.Language != "" {
		input["language"] = req.Language
	}
	payload := map[string]interface{}{
		"model": strings.TrimSpace(targetModel),
		"input": input,
	}
	task, err := a.submitJob(ctx, client, prov, "/api/v1/jobs/createTask", payload, targetModel, "audio_tts", req.EffectiveText())
	if err != nil {
		return nil, err
	}
	return &model.SpeechResponse{
		ProviderUsed:  prov.Name,
		ExecutedModel: targetModel,
		Task:          task,
	}, nil
}

func (a *KieMediaAdapter) TranscribeAudio(_ context.Context, _ *http.Client, prov config.ProviderConfig, _ string, _ model.AudioTranscribeRequest) (*model.AudioTranscribeResponse, error) {
	return nil, fmt.Errorf("[%s] HTTP 400: kie.ai does not support synchronous audio transcription", prov.Name)
}

func (a *KieMediaAdapter) GenerateMusic(ctx context.Context, client *http.Client, prov config.ProviderConfig, targetModel string, req model.MusicGenRequest) (*model.MusicGenResponse, error) {
	if isKieSunoModel(targetModel) {
		sunoVer := "V4"
		nl := strings.ToLower(targetModel)
		switch {
		case strings.Contains(nl, "v5"):
			sunoVer = "V5"
		case strings.Contains(nl, "v4_5plus"):
			sunoVer = "V4_5PLUS"
		case strings.Contains(nl, "v4_5"):
			sunoVer = "V4_5"
		case strings.Contains(nl, "v3_5"):
			sunoVer = "V3_5"
		}
		promptVal := req.Prompt
		if !req.Instrumental && strings.TrimSpace(req.Lyrics) != "" {
			promptVal = req.Lyrics
		}
		payload := map[string]interface{}{
			"prompt":       promptVal,
			"customMode":   req.Title != "" || req.Style != "" || req.Lyrics != "",
			"instrumental": req.Instrumental,
			"model":        sunoVer,
		}
		if req.Title != "" {
			payload["title"] = req.Title
		}
		if req.Style != "" {
			payload["style"] = req.Style
		}
		if req.Lyrics != "" {
			payload["lyrics"] = req.Lyrics
		}
		if req.NegativePrompt != "" {
			payload["negativeTags"] = req.NegativePrompt
		}
		task, err := a.submitJob(ctx, client, prov, "/api/v1/generate", payload, targetModel, "music", req.Prompt)
		if err != nil {
			return nil, err
		}
		return &model.MusicGenResponse{
			ProviderUsed:  prov.Name,
			ExecutedModel: targetModel,
			Task:          task,
		}, nil
	}

	input := map[string]interface{}{
		"prompt":       req.Prompt,
		"instrumental": req.Instrumental,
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
	payload := map[string]interface{}{
		"model": strings.TrimSpace(targetModel),
		"input": input,
	}
	task, err := a.submitJob(ctx, client, prov, "/api/v1/jobs/createTask", payload, targetModel, "music", req.Prompt)
	if err != nil {
		return nil, err
	}
	return &model.MusicGenResponse{
		ProviderUsed:  prov.Name,
		ExecutedModel: targetModel,
		Task:          task,
	}, nil
}

func (a *KieMediaAdapter) CreateTask(ctx context.Context, client *http.Client, prov config.ProviderConfig, targetModel string, req model.MediaTaskRequest) (*model.MediaTask, error) {
	modality := req.Modality
	if modality == "" {
		modality = "video"
	}
	if modality == "music" && isKieSunoModel(targetModel) {
		mResp, err := a.GenerateMusic(ctx, client, prov, targetModel, model.MusicGenRequest{
			Prompt:         req.Prompt,
			NegativePrompt: req.NegativePrompt,
			Title:          req.Title,
			Style:          req.Style,
			Lyrics:         req.Lyrics,
			Instrumental:   req.Instrumental,
		})
		if err != nil {
			return nil, err
		}
		return mResp.Task, nil
	}
	if modality == "video" && isKieVeoModel(targetModel) {
		payload := map[string]interface{}{
			"prompt": req.Prompt,
			"model":  strings.TrimSpace(targetModel),
		}
		if req.AspectRatio != "" {
			payload["aspectRatio"] = req.AspectRatio
		}
		if req.ImageURL != "" {
			payload["imageUrls"] = []string{req.ImageURL}
		}
		if req.Seed != nil {
			payload["seeds"] = *req.Seed
		}
		return a.submitJob(ctx, client, prov, "/api/v1/veo/generate", payload, targetModel, modality, req.Prompt)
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
		input["duration"] = req.Duration
	}
	if req.NegativePrompt != "" {
		input["negative_prompt"] = req.NegativePrompt
	}
	if req.ImageURL != "" {
		input["image_urls"] = []string{req.ImageURL}
	}
	for k, v := range req.Extra {
		if _, exists := input[k]; !exists {
			input[k] = v
		}
	}
	payload := map[string]interface{}{
		"model": strings.TrimSpace(targetModel),
		"input": input,
	}
	return a.submitJob(ctx, client, prov, "/api/v1/jobs/createTask", payload, targetModel, modality, req.Prompt)
}

func (a *KieMediaAdapter) GetTask(ctx context.Context, client *http.Client, prov config.ProviderConfig, task *model.MediaTask) (*model.MediaTask, error) {
	if task == nil || strings.TrimSpace(task.UpstreamTaskID) == "" {
		return nil, errors.New("missing kie.ai taskId")
	}
	base := resolveKieBaseURL(prov)
	statusPath := strings.TrimSpace(task.StatusURL)
	if !strings.HasPrefix(statusPath, "/api/v1/") {
		if task.Modality == "music" && isKieSunoModel(task.Model) {
			statusPath = "/api/v1/generate/record-info"
		} else if task.Modality == "video" && isKieVeoModel(task.Model) {
			statusPath = "/api/v1/veo/record-info"
		} else {
			statusPath = "/api/v1/jobs/recordInfo"
		}
	}
	endpoint := fmt.Sprintf("%s%s?taskId=%s", base, statusPath, url.QueryEscape(task.UpstreamTaskID))
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, err
	}
	applyKieAuth(ctx, httpReq, prov)

	resp, err := NewSafeUpstreamHTTPClient(client, endpoint).Do(httpReq)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, newUpstreamHTTPError(resp, "[%s] kie.ai recordInfo returned HTTP %d: %s", prov.Name, resp.StatusCode, readUpstreamErrorBody(resp.Body))
	}
	raw, err := readUpstreamBody(resp.Body, maxUpstreamResponseBytes)
	if err != nil {
		return nil, err
	}

	var env struct {
		Code int    `json:"code"`
		Msg  string `json:"msg"`
		Data struct {
			State       string `json:"state"`
			Status      string `json:"status"`
			SuccessFlag *int   `json:"successFlag"`
			FailMsg     string `json:"failMsg"`
			ErrorMsg    string `json:"errorMessage"`
			ResultJSON  string `json:"resultJson"`
			Response    *struct {
				ResultURLs []string `json:"resultUrls"`
				SunoData   []struct {
					AudioURL string `json:"audioUrl"`
				} `json:"sunoData"`
			} `json:"response"`
		} `json:"data"`
	}
	if err := json.Unmarshal(raw, &env); err != nil {
		return nil, err
	}
	if env.Code != 0 && env.Code != 200 {
		return nil, fmt.Errorf("[%s] kie.ai recordInfo error (%d): %s", prov.Name, env.Code, env.Msg)
	}
	updated := *task
	state := env.Data.State
	if state == "" {
		state = env.Data.Status
	}
	if state != "" {
		updated.Status = normalizeKieState(state)
	} else if env.Data.SuccessFlag != nil {
		switch *env.Data.SuccessFlag {
		case 1:
			updated.Status = model.MediaTaskStatusCompleted
		case 2, 3:
			updated.Status = model.MediaTaskStatusFailed
		default:
			updated.Status = model.MediaTaskStatusInProgress
		}
	}
	if updated.Status == model.MediaTaskStatusFailed {
		if env.Data.FailMsg != "" {
			updated.ErrorMsg = env.Data.FailMsg
		} else if env.Data.ErrorMsg != "" {
			updated.ErrorMsg = env.Data.ErrorMsg
		}
	}
	if updated.Status == model.MediaTaskStatusCompleted {
		updated.Progress = 100
		if env.Data.ResultJSON != "" {
			var rj struct {
				ResultURLs []string `json:"resultUrls"`
				ResultURL  string   `json:"resultUrl"`
			}
			if json.Unmarshal([]byte(env.Data.ResultJSON), &rj) == nil {
				if len(rj.ResultURLs) > 0 {
					updated.OutputURL = rj.ResultURLs[0]
				} else if rj.ResultURL != "" {
					updated.OutputURL = rj.ResultURL
				}
			}
		}
		if updated.OutputURL == "" && env.Data.Response != nil {
			if len(env.Data.Response.ResultURLs) > 0 {
				updated.OutputURL = env.Data.Response.ResultURLs[0]
			} else if len(env.Data.Response.SunoData) > 0 && env.Data.Response.SunoData[0].AudioURL != "" {
				updated.OutputURL = env.Data.Response.SunoData[0].AudioURL
			}
		}
		if updated.OutputURL != "" && updated.MimeType == "" {
			fallback := "video/mp4"
			if updated.Modality == "image" {
				fallback = "image/png"
			} else if updated.Modality == "music" || updated.Modality == "audio_tts" {
				fallback = "audio/mpeg"
			}
			updated.MimeType = inferMimeTypeFromURI(updated.OutputURL, fallback)
		}
	}
	updated.FillURLAliases()
	return &updated, nil
}

func (a *KieMediaAdapter) FetchTaskContent(ctx context.Context, client *http.Client, prov config.ProviderConfig, task *model.MediaTask) (io.ReadCloser, string, error) {
	if task == nil || strings.TrimSpace(task.OutputURL) == "" {
		return nil, "", errors.New("no media output URL available")
	}
	return OpenSafeMediaStream(ctx, client, task.OutputURL, MaxMediaDownloadBytes, nil)
}
