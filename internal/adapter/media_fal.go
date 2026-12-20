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
	defaultFalQueueBase = "https://queue.fal.run"
)

var falModelIDRegex = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._/-]{0,160}$`)

type FalMediaAdapter struct{}

func resolveFalBaseURL(prov config.ProviderConfig) string {
	u := strings.TrimRight(strings.TrimSpace(prov.BaseURL), "/")
	if u == "" {
		return defaultFalQueueBase
	}
	return u
}

func validateFalModelPath(modelID string) (string, error) {
	m := strings.Trim(strings.TrimSpace(modelID), "/")
	if m == "" || strings.Contains(m, "..") || !falModelIDRegex.MatchString(m) {
		return "", fmt.Errorf("invalid fal model id %q", modelID)
	}
	return m, nil
}

func applyFalAuth(ctx context.Context, httpReq *http.Request, prov config.ProviderConfig) {
	if key := strings.TrimSpace(prov.APIKey); key != "" {
		httpReq.Header.Set("Authorization", "Key "+key)
	}
	applyForwardUserAgent(ctx, httpReq)
}

func validateFalCallbackURL(rawURL string, prov config.ProviderConfig) string {
	s := strings.TrimSpace(rawURL)
	if s == "" {
		return ""
	}
	u, err := ValidateSafeMediaURLString(s)
	if err != nil {
		return ""
	}
	baseURL := resolveFalBaseURL(prov)
	baseIsHTTP := false
	if bu, bErr := url.Parse(baseURL); bErr == nil {
		baseIsHTTP = strings.EqualFold(bu.Scheme, "http")
		if strings.EqualFold(u.Host, bu.Host) && (strings.EqualFold(u.Scheme, "https") || baseIsHTTP) {
			return u.String()
		}
	}
	host := strings.ToLower(u.Hostname())
	if strings.EqualFold(u.Scheme, "https") && (host == "queue.fal.run" || host == "fal.run" || strings.HasSuffix(host, ".fal.run")) {
		return u.String()
	}
	return ""
}

func normalizeFalStatus(raw string) string {
	switch strings.ToUpper(strings.TrimSpace(raw)) {
	case "COMPLETED":
		return model.MediaTaskStatusCompleted
	case "IN_PROGRESS":
		return model.MediaTaskStatusInProgress
	case "FAILED", "ERROR", "CANCELLED":
		return model.MediaTaskStatusFailed
	default:
		return model.MediaTaskStatusQueued
	}
}

func (a *FalMediaAdapter) submit(ctx context.Context, client *http.Client, prov config.ProviderConfig, targetModel string, payload map[string]interface{}, modality, prompt string) (task *model.MediaTask, syncBody []byte, err error) {
	cleanModel, err := validateFalModelPath(targetModel)
	if err != nil {
		return nil, nil, err
	}
	base := resolveFalBaseURL(prov)
	bodyBytes, err := json.Marshal(payload)
	if err != nil {
		return nil, nil, err
	}
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, base+"/"+cleanModel, bytes.NewReader(bodyBytes))
	if err != nil {
		return nil, nil, err
	}
	httpReq.Header.Set("Content-Type", "application/json")
	applyFalAuth(ctx, httpReq, prov)

	resp, err := NewSafeUpstreamHTTPClient(client, httpReq.URL.String()).Do(httpReq)
	if err != nil {
		return nil, nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, nil, newUpstreamHTTPError(resp, "[%s] fal.ai returned HTTP %d: %s", prov.Name, resp.StatusCode, readUpstreamErrorBody(resp.Body))
	}
	raw, err := readUpstreamBody(resp.Body, MaxImageResponseBytes)
	if err != nil {
		return nil, nil, err
	}

	var queueResp struct {
		RequestID   string `json:"request_id"`
		Status      string `json:"status"`
		StatusURL   string `json:"status_url"`
		ResponseURL string `json:"response_url"`
	}
	if json.Unmarshal(raw, &queueResp) == nil && strings.TrimSpace(queueResp.RequestID) != "" {
		statusURL := validateFalCallbackURL(queueResp.StatusURL, prov)
		if statusURL == "" {
			statusURL = fmt.Sprintf("%s/%s/requests/%s/status", base, cleanModel, url.PathEscape(queueResp.RequestID))
		}
		responseURL := validateFalCallbackURL(queueResp.ResponseURL, prov)
		if responseURL == "" {
			responseURL = fmt.Sprintf("%s/%s/requests/%s", base, cleanModel, url.PathEscape(queueResp.RequestID))
		}
		return &model.MediaTask{
			Modality:       modality,
			Provider:       prov.Name,
			Model:          cleanModel,
			UpstreamTaskID: strings.TrimSpace(queueResp.RequestID),
			StatusURL:      statusURL,
			ResponseURL:    responseURL,
			Status:         normalizeFalStatus(queueResp.Status),
			PromptSummary:  prompt,
		}, nil, nil
	}
	return nil, raw, nil
}

func (a *FalMediaAdapter) pollSync(ctx context.Context, client *http.Client, prov config.ProviderConfig, task *model.MediaTask, maxWait time.Duration) (rawResult []byte, finalTask *model.MediaTask, err error) {
	pollCtx, cancel := context.WithTimeout(ctx, maxWait)
	defer cancel()
	ticker := time.NewTicker(1200 * time.Millisecond)
	defer ticker.Stop()

	cur := task
	consecutiveErrors := 0
	for {
		if ctx.Err() != nil {
			return nil, cur, ctx.Err()
		}
		updated, raw, qErr := a.queryStatusAndMaybeResult(pollCtx, client, prov, cur)
		if qErr != nil {
			if ctx.Err() != nil {
				return nil, cur, ctx.Err()
			}
			consecutiveErrors++
			if consecutiveErrors <= 2 {
				select {
				case <-ctx.Done():
					return nil, cur, ctx.Err()
				case <-pollCtx.Done():
					if cur != nil && strings.TrimSpace(cur.UpstreamTaskID) != "" {
						return nil, cur, nil
					}
					return nil, cur, qErr
				case <-ticker.C:
					continue
				}
			}
			// Task is already submitted & billed upstream: return the in-flight task rather than
			// returning an error that would cause the router to fail over and double-bill.
			if cur != nil && strings.TrimSpace(cur.UpstreamTaskID) != "" {
				return nil, cur, nil
			}
			return nil, cur, qErr
		}
		consecutiveErrors = 0
		cur = updated
		if cur.Status == model.MediaTaskStatusCompleted {
			return raw, cur, nil
		}
		if cur.Status == model.MediaTaskStatusFailed {
			return nil, cur, fmt.Errorf("[%s] fal.ai task failed: %s", prov.Name, cur.ErrorMsg)
		}
		select {
		case <-ctx.Done():
			return nil, cur, ctx.Err()
		case <-pollCtx.Done():
			// Local sync wait budget elapsed: hand back the in-flight task rather than failing hard.
			return nil, cur, nil
		case <-ticker.C:
		}
	}
}

func (a *FalMediaAdapter) queryStatusAndMaybeResult(ctx context.Context, client *http.Client, prov config.ProviderConfig, task *model.MediaTask) (*model.MediaTask, []byte, error) {
	if task == nil || strings.TrimSpace(task.UpstreamTaskID) == "" {
		return nil, nil, errors.New("missing fal request_id")
	}
	base := resolveFalBaseURL(prov)
	statusURL := validateFalCallbackURL(task.StatusURL, prov)
	if statusURL == "" {
		cleanModel, err := validateFalModelPath(task.Model)
		if err != nil {
			return nil, nil, err
		}
		statusURL = fmt.Sprintf("%s/%s/requests/%s/status", base, cleanModel, url.PathEscape(task.UpstreamTaskID))
	}
	responseURL := validateFalCallbackURL(task.ResponseURL, prov)
	if responseURL == "" {
		cleanModel, err := validateFalModelPath(task.Model)
		if err != nil {
			return nil, nil, err
		}
		responseURL = fmt.Sprintf("%s/%s/requests/%s", base, cleanModel, url.PathEscape(task.UpstreamTaskID))
	}

	httpReq, err := http.NewRequestWithContext(ctx, http.MethodGet, statusURL, nil)
	if err != nil {
		return nil, nil, err
	}
	applyFalAuth(ctx, httpReq, prov)
	resp, err := NewSafeUpstreamHTTPClient(client, statusURL).Do(httpReq)
	if err != nil {
		return nil, nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, nil, newUpstreamHTTPError(resp, "[%s] fal.ai status returned HTTP %d: %s", prov.Name, resp.StatusCode, readUpstreamErrorBody(resp.Body))
	}
	stRaw, err := readUpstreamBody(resp.Body, maxUpstreamResponseBytes)
	if err != nil {
		return nil, nil, err
	}
	var st struct {
		Status string `json:"status"`
		Error  string `json:"error"`
	}
	if err := json.Unmarshal(stRaw, &st); err != nil {
		return nil, nil, err
	}

	updated := *task
	updated.Status = normalizeFalStatus(st.Status)
	if st.Error != "" {
		updated.ErrorMsg = st.Error
	}
	if updated.Status != model.MediaTaskStatusCompleted {
		return &updated, nil, nil
	}

	resReq, err := http.NewRequestWithContext(ctx, http.MethodGet, responseURL, nil)
	if err != nil {
		return nil, nil, err
	}
	applyFalAuth(ctx, resReq, prov)
	resResp, err := NewSafeUpstreamHTTPClient(client, responseURL).Do(resReq)
	if err != nil {
		return nil, nil, err
	}
	defer resResp.Body.Close()
	if resResp.StatusCode < 200 || resResp.StatusCode >= 300 {
		return nil, nil, newUpstreamHTTPError(resResp, "[%s] fal.ai result returned HTTP %d: %s", prov.Name, resResp.StatusCode, readUpstreamErrorBody(resResp.Body))
	}
	resRaw, err := readUpstreamBody(resResp.Body, MaxImageResponseBytes)
	if err != nil {
		return nil, nil, err
	}
	updated.Progress = 100
	extractFalOutputIntoTask(resRaw, &updated)
	updated.FillURLAliases()
	return &updated, resRaw, nil
}

func extractFalOutputIntoTask(raw []byte, task *model.MediaTask) {
	if task == nil || len(raw) == 0 {
		return
	}
	var parsed struct {
		Video *struct {
			URL         string `json:"url"`
			ContentType string `json:"content_type"`
		} `json:"video"`
		Audio *struct {
			URL         string `json:"url"`
			ContentType string `json:"content_type"`
		} `json:"audio"`
		AudioFile *struct {
			URL         string `json:"url"`
			ContentType string `json:"content_type"`
		} `json:"audio_file"`
		AudioURL string `json:"audio_url"`
		Images   []struct {
			URL         string `json:"url"`
			ContentType string `json:"content_type"`
		} `json:"images"`
		Image *struct {
			URL         string `json:"url"`
			ContentType string `json:"content_type"`
		} `json:"image"`
	}
	if json.Unmarshal(raw, &parsed) != nil {
		return
	}
	switch task.Modality {
	case "video":
		if parsed.Video != nil && parsed.Video.URL != "" {
			task.OutputURL = parsed.Video.URL
			task.MimeType = parsed.Video.ContentType
		}
	case "music", "audio_tts":
		if parsed.Audio != nil && parsed.Audio.URL != "" {
			task.OutputURL = parsed.Audio.URL
			task.MimeType = parsed.Audio.ContentType
		} else if parsed.AudioFile != nil && parsed.AudioFile.URL != "" {
			task.OutputURL = parsed.AudioFile.URL
			task.MimeType = parsed.AudioFile.ContentType
		} else if strings.TrimSpace(parsed.AudioURL) != "" {
			task.OutputURL = strings.TrimSpace(parsed.AudioURL)
		}
	case "image":
		if len(parsed.Images) > 0 && parsed.Images[0].URL != "" {
			task.OutputURL = parsed.Images[0].URL
			task.MimeType = parsed.Images[0].ContentType
		} else if parsed.Image != nil && parsed.Image.URL != "" {
			task.OutputURL = parsed.Image.URL
			task.MimeType = parsed.Image.ContentType
		}
	default:
		if parsed.Video != nil && parsed.Video.URL != "" {
			task.OutputURL = parsed.Video.URL
			task.MimeType = parsed.Video.ContentType
		} else if parsed.Audio != nil && parsed.Audio.URL != "" {
			task.OutputURL = parsed.Audio.URL
			task.MimeType = parsed.Audio.ContentType
		} else if len(parsed.Images) > 0 && parsed.Images[0].URL != "" {
			task.OutputURL = parsed.Images[0].URL
			task.MimeType = parsed.Images[0].ContentType
		}
	}
	if task.MimeType == "" && task.OutputURL != "" {
		task.MimeType = inferMimeTypeFromURI(task.OutputURL, "application/octet-stream")
	}
}

func (a *FalMediaAdapter) GenerateImages(ctx context.Context, client *http.Client, prov config.ProviderConfig, targetModel string, req model.ImageGenRequest) (*model.ImageGenResponse, error) {
	payload := map[string]interface{}{
		"prompt": req.Prompt,
	}
	if req.N > 0 {
		payload["num_images"] = req.N
	}
	if req.AspectRatio != "" {
		payload["aspect_ratio"] = req.AspectRatio
	} else if req.Size != "" {
		sz := strings.TrimSpace(req.Size)
		var w, h int
		if n, sErr := fmt.Sscanf(strings.ToLower(sz), "%dx%d", &w, &h); sErr == nil && n == 2 && w > 0 && h > 0 {
			payload["image_size"] = map[string]int{"width": w, "height": h}
			if ar := sizeToAspectRatio(sz); ar != "" {
				payload["aspect_ratio"] = ar
			}
		} else {
			payload["image_size"] = sz
		}
	}
	if req.NegativePrompt != "" {
		payload["negative_prompt"] = req.NegativePrompt
	}
	if req.ImageURL != "" {
		payload["image_url"] = req.ImageURL
	}
	if req.Seed != nil {
		payload["seed"] = *req.Seed
	}
	for k, v := range req.Extra {
		if _, exists := payload[k]; !exists {
			payload[k] = v
		}
	}

	task, raw, err := a.submit(ctx, client, prov, targetModel, payload, "image", req.Prompt)
	if err != nil {
		return nil, err
	}
	if task != nil {
		resRaw, finalTask, pErr := a.pollSync(ctx, client, prov, task, 90*time.Second)
		if pErr != nil {
			return nil, pErr
		}
		if len(resRaw) == 0 {
			return &model.ImageGenResponse{
				Created:       time.Now().Unix(),
				Model:         targetModel,
				ProviderUsed:  prov.Name,
				ExecutedModel: targetModel,
				Task:          finalTask,
			}, nil
		}
		raw = resRaw
	}

	var parsed struct {
		Images []struct {
			URL         string `json:"url"`
			ContentType string `json:"content_type"`
		} `json:"images"`
		Image *struct {
			URL         string `json:"url"`
			ContentType string `json:"content_type"`
		} `json:"image"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return nil, fmt.Errorf("[%s] invalid fal image response: %w", prov.Name, err)
	}
	out := &model.ImageGenResponse{
		Created:       time.Now().Unix(),
		Data:          make([]model.ImageGenData, 0, len(parsed.Images)+1),
		Model:         targetModel,
		ProviderUsed:  prov.Name,
		ExecutedModel: targetModel,
	}
	for _, img := range parsed.Images {
		if img.URL != "" {
			mt := img.ContentType
			if mt == "" {
				mt = inferMimeTypeFromURI(img.URL, "image/png")
			}
			out.Data = append(out.Data, model.ImageGenData{URL: img.URL, MimeType: mt})
		}
	}
	if len(out.Data) == 0 && parsed.Image != nil && parsed.Image.URL != "" {
		mt := parsed.Image.ContentType
		if mt == "" {
			mt = inferMimeTypeFromURI(parsed.Image.URL, "image/png")
		}
		out.Data = append(out.Data, model.ImageGenData{URL: parsed.Image.URL, MimeType: mt})
	}
	return out, nil
}

func (a *FalMediaAdapter) GenerateSpeech(ctx context.Context, client *http.Client, prov config.ProviderConfig, targetModel string, req model.SpeechRequest) (*model.SpeechResponse, error) {
	payload := map[string]interface{}{
		"prompt": req.EffectiveText(),
		"text":   req.EffectiveText(),
	}
	if req.Voice != "" {
		payload["voice"] = req.Voice
	}
	if req.Speed != nil && *req.Speed > 0 {
		payload["speed"] = *req.Speed
	}
	for k, v := range req.Extra {
		if _, exists := payload[k]; !exists {
			payload[k] = v
		}
	}
	task, raw, err := a.submit(ctx, client, prov, targetModel, payload, "audio_tts", req.EffectiveText())
	if err != nil {
		return nil, err
	}
	if task != nil {
		resRaw, finalTask, pErr := a.pollSync(ctx, client, prov, task, 90*time.Second)
		if pErr != nil {
			return nil, pErr
		}
		if len(resRaw) == 0 {
			return &model.SpeechResponse{
				ProviderUsed:  prov.Name,
				ExecutedModel: targetModel,
				Task:          finalTask,
			}, nil
		}
		raw = resRaw
	}
	var parsed struct {
		Audio *struct {
			URL         string `json:"url"`
			ContentType string `json:"content_type"`
		} `json:"audio"`
		AudioFile *struct {
			URL         string `json:"url"`
			ContentType string `json:"content_type"`
		} `json:"audio_file"`
		AudioURL string `json:"audio_url"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return nil, err
	}
	u := parsed.AudioURL
	ct := "audio/mpeg"
	if parsed.Audio != nil && parsed.Audio.URL != "" {
		u = parsed.Audio.URL
		if parsed.Audio.ContentType != "" {
			ct = parsed.Audio.ContentType
		}
	} else if parsed.AudioFile != nil && parsed.AudioFile.URL != "" {
		u = parsed.AudioFile.URL
		if parsed.AudioFile.ContentType != "" {
			ct = parsed.AudioFile.ContentType
		}
	}
	if u == "" {
		return nil, fmt.Errorf("[%s] fal.ai returned no audio URL", prov.Name)
	}
	audioBytes, dlCT, err := FetchSafeMediaBytes(ctx, client, u, MaxAudioBytes, nil)
	if err != nil {
		return &model.SpeechResponse{
			AudioURL:      u,
			ContentType:   ct,
			Format:        "mp3",
			ProviderUsed:  prov.Name,
			ExecutedModel: targetModel,
		}, nil
	}
	if dlCT != "" {
		ct = dlCT
	}
	return &model.SpeechResponse{
		AudioBytes:    audioBytes,
		AudioURL:      u,
		ContentType:   ct,
		Format:        strings.TrimPrefix(strings.ToLower(req.ResponseFormat), "."),
		ProviderUsed:  prov.Name,
		ExecutedModel: targetModel,
	}, nil
}

func (a *FalMediaAdapter) TranscribeAudio(ctx context.Context, client *http.Client, prov config.ProviderConfig, targetModel string, req model.AudioTranscribeRequest) (*model.AudioTranscribeResponse, error) {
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
	payload := map[string]interface{}{
		"audio_url": audioInput,
	}
	if req.Language != "" {
		payload["language"] = req.Language
	}
	task, raw, err := a.submit(ctx, client, prov, targetModel, payload, "audio_stt", "")
	if err != nil {
		return nil, err
	}
	if task != nil {
		resRaw, _, pErr := a.pollSync(ctx, client, prov, task, 90*time.Second)
		if pErr != nil {
			return nil, pErr
		}
		if len(resRaw) == 0 {
			return nil, fmt.Errorf("[%s] fal.ai transcription timed out waiting for result", prov.Name)
		}
		raw = resRaw
	}
	var parsed struct {
		Text string `json:"text"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return nil, fmt.Errorf("[%s] invalid fal transcription response: %w", prov.Name, err)
	}
	return &model.AudioTranscribeResponse{
		Text:          parsed.Text,
		Language:      req.Language,
		ProviderUsed:  prov.Name,
		ExecutedModel: targetModel,
	}, nil
}

func (a *FalMediaAdapter) GenerateMusic(ctx context.Context, client *http.Client, prov config.ProviderConfig, targetModel string, req model.MusicGenRequest) (*model.MusicGenResponse, error) {
	payload := map[string]interface{}{
		"prompt": req.Prompt,
	}
	if req.NegativePrompt != "" {
		payload["negative_prompt"] = req.NegativePrompt
	}
	if req.Duration > 0 {
		payload["duration"] = req.Duration
	}
	if req.Seed != nil {
		payload["seed"] = *req.Seed
	}
	for k, v := range req.Extra {
		if _, exists := payload[k]; !exists {
			payload[k] = v
		}
	}
	task, raw, err := a.submit(ctx, client, prov, targetModel, payload, "music", req.Prompt)
	if err != nil {
		return nil, err
	}
	if task != nil {
		return &model.MusicGenResponse{
			ProviderUsed:  prov.Name,
			ExecutedModel: targetModel,
			Task:          task,
		}, nil
	}
	var parsed struct {
		Audio *struct {
			URL         string `json:"url"`
			ContentType string `json:"content_type"`
		} `json:"audio"`
		AudioFile *struct {
			URL         string `json:"url"`
			ContentType string `json:"content_type"`
		} `json:"audio_file"`
		AudioURL string `json:"audio_url"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return nil, err
	}
	u := ""
	ct := "audio/mpeg"
	if parsed.Audio != nil && parsed.Audio.URL != "" {
		u = parsed.Audio.URL
		if parsed.Audio.ContentType != "" {
			ct = parsed.Audio.ContentType
		}
	} else if parsed.AudioFile != nil && parsed.AudioFile.URL != "" {
		u = parsed.AudioFile.URL
		if parsed.AudioFile.ContentType != "" {
			ct = parsed.AudioFile.ContentType
		}
	}
	return &model.MusicGenResponse{
		AudioURL:      u,
		ContentType:   ct,
		ProviderUsed:  prov.Name,
		ExecutedModel: targetModel,
	}, nil
}

func (a *FalMediaAdapter) CreateTask(ctx context.Context, client *http.Client, prov config.ProviderConfig, targetModel string, req model.MediaTaskRequest) (*model.MediaTask, error) {
	payload := map[string]interface{}{
		"prompt": req.Prompt,
	}
	if req.ImageURL != "" {
		payload["image_url"] = req.ImageURL
	}
	if req.LastFrameURL != "" {
		payload["tail_image_url"] = req.LastFrameURL
	}
	if req.AspectRatio != "" {
		payload["aspect_ratio"] = req.AspectRatio
	}
	if req.Duration > 0 {
		payload["duration"] = req.Duration
	}
	if req.NegativePrompt != "" {
		payload["negative_prompt"] = req.NegativePrompt
	}
	if req.Seed != nil {
		payload["seed"] = *req.Seed
	}
	for k, v := range req.Extra {
		if _, exists := payload[k]; !exists {
			payload[k] = v
		}
	}
	modality := req.Modality
	if modality == "" {
		modality = "video"
	}
	task, raw, err := a.submit(ctx, client, prov, targetModel, payload, modality, req.Prompt)
	if err != nil {
		return nil, err
	}
	if task != nil {
		return task, nil
	}
	syncTask := &model.MediaTask{
		Modality:      modality,
		Provider:      prov.Name,
		Model:         targetModel,
		Status:        model.MediaTaskStatusCompleted,
		Progress:      100,
		PromptSummary: req.Prompt,
	}
	extractFalOutputIntoTask(raw, syncTask)
	syncTask.FillURLAliases()
	return syncTask, nil
}

func (a *FalMediaAdapter) GetTask(ctx context.Context, client *http.Client, prov config.ProviderConfig, task *model.MediaTask) (*model.MediaTask, error) {
	updated, _, err := a.queryStatusAndMaybeResult(ctx, client, prov, task)
	return updated, err
}

func (a *FalMediaAdapter) FetchTaskContent(ctx context.Context, client *http.Client, prov config.ProviderConfig, task *model.MediaTask) (io.ReadCloser, string, error) {
	if task == nil || strings.TrimSpace(task.OutputURL) == "" {
		return nil, "", errors.New("no media output URL available")
	}
	return OpenSafeMediaStream(ctx, client, task.OutputURL, MaxMediaDownloadBytes, nil)
}
