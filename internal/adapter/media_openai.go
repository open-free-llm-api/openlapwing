package adapter

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/textproto"
	"net/url"
	"path"
	"strconv"
	"strings"
	"time"

	"github.com/open-free-llm-api/lapwing/internal/config"
	"github.com/open-free-llm-api/lapwing/internal/model"
)

type OpenAIMediaAdapter struct{}

func resolveOpenAIBaseURL(prov config.ProviderConfig) string {
	u := strings.TrimSpace(prov.BaseURL)
	if u == "" {
		switch strings.ToLower(strings.TrimSpace(prov.Type)) {
		case "openrouter":
			u = "https://openrouter.ai/api/v1"
		case "nvidia":
			u = "https://integrate.api.nvidia.com/v1"
		default:
			u = "https://api.openai.com/v1"
		}
	}
	u = strings.TrimRight(u, "/")
	for _, suf := range []string{"/chat/completions", "/responses", "/images/generations", "/audio/speech", "/audio/transcriptions", "/videos", "/embeddings/multimodal", "/embeddings", "/decisions"} {
		u = strings.TrimSuffix(u, suf)
	}
	return strings.TrimRight(u, "/")
}

func applyOpenAIAuth(ctx context.Context, httpReq *http.Request, prov config.ProviderConfig) {
	if key := strings.TrimSpace(prov.APIKey); key != "" {
		httpReq.Header.Set("Authorization", "Bearer "+key)
	}
	applyForwardUserAgent(ctx, httpReq)
}

func (a *OpenAIMediaAdapter) GenerateImages(ctx context.Context, client *http.Client, prov config.ProviderConfig, targetModel string, req model.ImageGenRequest) (*model.ImageGenResponse, error) {
	base := resolveOpenAIBaseURL(prov)
	payload := map[string]interface{}{
		"model":  strings.TrimSpace(targetModel),
		"prompt": req.Prompt,
	}
	if req.N > 0 {
		payload["n"] = req.N
	}
	if req.Size != "" {
		payload["size"] = req.Size
	}
	if req.Quality != "" {
		payload["quality"] = req.Quality
	}
	if req.Style != "" {
		payload["style"] = req.Style
	}
	if req.ResponseFormat != "" {
		payload["response_format"] = req.ResponseFormat
	}
	if req.Background != "" {
		payload["background"] = req.Background
	}
	if req.OutputFormat != "" {
		payload["output_format"] = req.OutputFormat
	}
	for k, v := range req.Extra {
		if _, exists := payload[k]; !exists {
			payload[k] = v
		}
	}

	bodyBytes, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, base+"/images/generations", bytes.NewReader(bodyBytes))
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
		return nil, newUpstreamHTTPError(resp, "[%s] image generation returned HTTP %d: %s", prov.Name, resp.StatusCode, readUpstreamErrorBody(resp.Body))
	}
	raw, err := readUpstreamBody(resp.Body, MaxImageResponseBytes)
	if err != nil {
		return nil, fmt.Errorf("[%s] failed to read image response: %w", prov.Name, err)
	}

	var parsed struct {
		Created int64 `json:"created"`
		Data    []struct {
			URL           string `json:"url"`
			B64JSON       string `json:"b64_json"`
			RevisedPrompt string `json:"revised_prompt"`
		} `json:"data"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return nil, fmt.Errorf("[%s] invalid image JSON response: %w", prov.Name, err)
	}

	out := &model.ImageGenResponse{
		Created:       parsed.Created,
		Data:          make([]model.ImageGenData, 0, len(parsed.Data)),
		Model:         targetModel,
		ProviderUsed:  prov.Name,
		ExecutedModel: targetModel,
	}
	if out.Created == 0 {
		out.Created = time.Now().Unix()
	}
	for _, item := range parsed.Data {
		mime := ""
		if item.B64JSON != "" {
			mime = "image/png"
			if strings.EqualFold(req.OutputFormat, "jpeg") || strings.EqualFold(req.OutputFormat, "jpg") {
				mime = "image/jpeg"
			} else if strings.EqualFold(req.OutputFormat, "webp") {
				mime = "image/webp"
			}
		} else if item.URL != "" {
			mime = inferMimeTypeFromURI(item.URL, "image/png")
		}
		out.Data = append(out.Data, model.ImageGenData{
			URL:           item.URL,
			B64JSON:       item.B64JSON,
			MimeType:      mime,
			RevisedPrompt: item.RevisedPrompt,
		})
	}
	return out, nil
}

func (a *OpenAIMediaAdapter) GenerateSpeech(ctx context.Context, client *http.Client, prov config.ProviderConfig, targetModel string, req model.SpeechRequest) (*model.SpeechResponse, error) {
	base := resolveOpenAIBaseURL(prov)
	voice := strings.TrimSpace(req.Voice)
	if voice == "" {
		voice = "alloy"
	}
	format := strings.ToLower(strings.TrimSpace(req.ResponseFormat))
	if format == "" {
		format = "mp3"
	}
	payload := map[string]interface{}{
		"model":           strings.TrimSpace(targetModel),
		"input":           req.EffectiveText(),
		"voice":           voice,
		"response_format": format,
	}
	if req.Speed != nil && *req.Speed > 0 {
		payload["speed"] = *req.Speed
	}
	if req.Instructions != "" {
		payload["instructions"] = req.Instructions
	}
	for k, v := range req.Extra {
		if _, exists := payload[k]; !exists {
			payload[k] = v
		}
	}

	bodyBytes, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, base+"/audio/speech", bytes.NewReader(bodyBytes))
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
		return nil, newUpstreamHTTPError(resp, "[%s] speech synthesis returned HTTP %d: %s", prov.Name, resp.StatusCode, readUpstreamErrorBody(resp.Body))
	}
	audioBytes, err := readUpstreamBody(resp.Body, MaxAudioBytes)
	if err != nil {
		return nil, fmt.Errorf("[%s] failed to read speech audio: %w", prov.Name, err)
	}
	ct := strings.TrimSpace(strings.Split(resp.Header.Get("Content-Type"), ";")[0])
	if ct == "" || strings.EqualFold(ct, "application/octet-stream") {
		ct = AudioFormatToContentType(format)
	}
	return &model.SpeechResponse{
		AudioBytes:    audioBytes,
		ContentType:   ct,
		Format:        format,
		ProviderUsed:  prov.Name,
		ExecutedModel: targetModel,
	}, nil
}

func (a *OpenAIMediaAdapter) TranscribeAudio(ctx context.Context, client *http.Client, prov config.ProviderConfig, targetModel string, req model.AudioTranscribeRequest) (*model.AudioTranscribeResponse, error) {
	fileData := req.FileData
	mimeType := req.MimeType
	if len(fileData) == 0 && strings.TrimSpace(req.AudioURL) != "" {
		b, ct, err := FetchSafeMediaBytes(ctx, client, req.AudioURL, MaxAudioBytes, nil)
		if err != nil {
			return nil, fmt.Errorf("[%s] failed to fetch audio_url: %w", prov.Name, err)
		}
		fileData = b
		if mimeType == "" {
			mimeType = ct
		}
	}
	if len(fileData) == 0 {
		return nil, fmt.Errorf("[%s] HTTP 400: audio file is empty", prov.Name)
	}

	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	_ = mw.WriteField("model", strings.TrimSpace(targetModel))
	if req.Language != "" {
		_ = mw.WriteField("language", req.Language)
	}
	if req.Prompt != "" {
		_ = mw.WriteField("prompt", req.Prompt)
	}
	if req.ResponseFormat != "" {
		_ = mw.WriteField("response_format", req.ResponseFormat)
	}
	if req.Temperature != nil {
		_ = mw.WriteField("temperature", fmt.Sprintf("%g", *req.Temperature))
	}

	filename := sanitizeMIMEHeaderValue(strings.TrimSpace(req.FileName))
	if filename == "" && strings.TrimSpace(req.AudioURL) != "" {
		if u, uErr := url.Parse(strings.TrimSpace(req.AudioURL)); uErr == nil {
			baseName := sanitizeMIMEHeaderValue(path.Base(u.Path))
			if baseName != "" && baseName != "." && baseName != "/" && strings.Contains(baseName, ".") {
				filename = baseName
			}
		}
	}
	if filename == "" {
		filename = "audio" + openAIAudioExtFromMIME(mimeType)
	}
	partHdr := make(textproto.MIMEHeader)
	partHdr.Set("Content-Disposition", fmt.Sprintf(`form-data; name="file"; filename=%q`, strings.ReplaceAll(filename, `"`, "_")))
	cleanMime := sanitizeMIMEHeaderValue(mimeType)
	if cleanMime != "" {
		partHdr.Set("Content-Type", cleanMime)
	} else {
		partHdr.Set("Content-Type", inferMimeTypeFromURI(filename, "audio/mpeg"))
	}
	fw, err := mw.CreatePart(partHdr)
	if err != nil {
		return nil, err
	}
	if _, err := fw.Write(fileData); err != nil {
		return nil, err
	}
	if err := mw.Close(); err != nil {
		return nil, err
	}

	base := resolveOpenAIBaseURL(prov)
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, base+"/audio/transcriptions", &buf)
	if err != nil {
		return nil, err
	}
	httpReq.Header.Set("Content-Type", mw.FormDataContentType())
	applyOpenAIAuth(ctx, httpReq, prov)

	resp, err := NewSafeUpstreamHTTPClient(client, httpReq.URL.String()).Do(httpReq)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, newUpstreamHTTPError(resp, "[%s] audio transcription returned HTTP %d: %s", prov.Name, resp.StatusCode, readUpstreamErrorBody(resp.Body))
	}
	raw, err := readUpstreamBody(resp.Body, maxUpstreamResponseBytes)
	if err != nil {
		return nil, fmt.Errorf("[%s] failed to read transcription response: %w", prov.Name, err)
	}

	rf := strings.ToLower(strings.TrimSpace(req.ResponseFormat))
	if rf == "text" || rf == "srt" || rf == "vtt" {
		return &model.AudioTranscribeResponse{
			Text:          string(raw),
			ProviderUsed:  prov.Name,
			ExecutedModel: targetModel,
		}, nil
	}

	var parsed struct {
		Text     string  `json:"text"`
		Language string  `json:"language"`
		Duration float64 `json:"duration"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return &model.AudioTranscribeResponse{
			Text:          strings.TrimSpace(string(raw)),
			ProviderUsed:  prov.Name,
			ExecutedModel: targetModel,
		}, nil
	}
	return &model.AudioTranscribeResponse{
		Text:          parsed.Text,
		Language:      parsed.Language,
		Duration:      parsed.Duration,
		RawJSON:       raw,
		ProviderUsed:  prov.Name,
		ExecutedModel: targetModel,
	}, nil
}

func (a *OpenAIMediaAdapter) GenerateMusic(ctx context.Context, client *http.Client, prov config.ProviderConfig, targetModel string, req model.MusicGenRequest) (*model.MusicGenResponse, error) {
	base := resolveOpenAIBaseURL(prov)
	payload := map[string]interface{}{
		"model":  strings.TrimSpace(targetModel),
		"prompt": req.Prompt,
	}
	if req.NegativePrompt != "" {
		payload["negative_prompt"] = req.NegativePrompt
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
	if req.Instrumental {
		payload["instrumental"] = true
	}
	if req.Duration > 0 {
		payload["duration"] = req.Duration
	}
	for k, v := range req.Extra {
		if _, exists := payload[k]; !exists {
			payload[k] = v
		}
	}

	bodyBytes, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	musicEndpointPath := "/audio/generations"
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, base+musicEndpointPath, bytes.NewReader(bodyBytes))
	if err != nil {
		return nil, err
	}
	httpReq.Header.Set("Content-Type", "application/json")
	applyOpenAIAuth(ctx, httpReq, prov)

	resp, err := NewSafeUpstreamHTTPClient(client, httpReq.URL.String()).Do(httpReq)
	if err != nil {
		return nil, err
	}
	// Some OpenAI-style gateways expose /v1/audio/music rather than /v1/audio/generations.
	if resp.StatusCode == http.StatusNotFound || resp.StatusCode == http.StatusMethodNotAllowed {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
		_ = resp.Body.Close()
		musicEndpointPath = "/audio/music"
		fallbackReq, fErr := http.NewRequestWithContext(ctx, http.MethodPost, base+musicEndpointPath, bytes.NewReader(bodyBytes))
		if fErr != nil {
			return nil, fErr
		}
		fallbackReq.Header.Set("Content-Type", "application/json")
		applyOpenAIAuth(ctx, fallbackReq, prov)
		resp, err = NewSafeUpstreamHTTPClient(client, fallbackReq.URL.String()).Do(fallbackReq)
		if err != nil {
			return nil, err
		}
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, newUpstreamHTTPError(resp, "[%s] music generation returned HTTP %d: %s", prov.Name, resp.StatusCode, readUpstreamErrorBody(resp.Body))
	}
	ct := strings.ToLower(strings.TrimSpace(strings.Split(resp.Header.Get("Content-Type"), ";")[0]))
	raw, err := readUpstreamBody(resp.Body, MaxAudioBytes)
	if err != nil {
		return nil, err
	}
	if strings.HasPrefix(ct, "audio/") {
		return &model.MusicGenResponse{
			AudioBytes:    raw,
			ContentType:   ct,
			ProviderUsed:  prov.Name,
			ExecutedModel: targetModel,
		}, nil
	}

	var parsed struct {
		ID       string `json:"id"`
		TaskID   string `json:"task_id"`
		Status   string `json:"status"`
		AudioURL string `json:"audio_url"`
		B64JSON  string `json:"b64_json"`
		MimeType string `json:"mime_type"`
		Data     []struct {
			URL     string `json:"url"`
			B64JSON string `json:"b64_json"`
		} `json:"data"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return nil, fmt.Errorf("[%s] invalid music response: %w", prov.Name, err)
	}
	if parsed.B64JSON != "" || (len(parsed.Data) > 0 && parsed.Data[0].B64JSON != "") {
		b64 := parsed.B64JSON
		if b64 == "" {
			b64 = parsed.Data[0].B64JSON
		}
		decoded, decErr := base64.StdEncoding.DecodeString(b64)
		if decErr != nil {
			return nil, fmt.Errorf("[%s] invalid base64 music audio: %w", prov.Name, decErr)
		}
		mime := parsed.MimeType
		if mime == "" {
			mime = "audio/wav"
		}
		return &model.MusicGenResponse{
			AudioBytes:    decoded,
			AudioB64:      b64,
			ContentType:   mime,
			ProviderUsed:  prov.Name,
			ExecutedModel: targetModel,
		}, nil
	}
	if parsed.AudioURL != "" || (len(parsed.Data) > 0 && parsed.Data[0].URL != "") {
		u := parsed.AudioURL
		if u == "" {
			u = parsed.Data[0].URL
		}
		return &model.MusicGenResponse{
			AudioURL:      u,
			ContentType:   inferMimeTypeFromURI(u, "audio/mpeg"),
			ProviderUsed:  prov.Name,
			ExecutedModel: targetModel,
		}, nil
	}
	upID := parsed.TaskID
	if upID == "" {
		upID = parsed.ID
	}
	if upID != "" {
		return &model.MusicGenResponse{
			ProviderUsed:  prov.Name,
			ExecutedModel: targetModel,
			Task: &model.MediaTask{
				Modality:       "music",
				Provider:       prov.Name,
				Model:          targetModel,
				UpstreamTaskID: upID,
				StatusURL:      musicEndpointPath,
				Status:         normalizeGenericTaskStatus(parsed.Status),
				PromptSummary:  req.Prompt,
			},
		}, nil
	}
	return nil, fmt.Errorf("[%s] upstream returned empty music result", prov.Name)
}

func openAIAudioExtFromMIME(mimeType string) string {
	mt := strings.ToLower(strings.TrimSpace(strings.Split(mimeType, ";")[0]))
	switch mt {
	case "audio/wav", "audio/x-wav", "audio/wave":
		return ".wav"
	case "audio/ogg", "audio/opus":
		return ".ogg"
	case "audio/flac":
		return ".flac"
	case "audio/webm":
		return ".webm"
	case "audio/mp4", "audio/x-m4a", "audio/m4a":
		return ".m4a"
	case "audio/aac":
		return ".aac"
	default:
		return ".mp3"
	}
}

func sanitizeMIMEHeaderValue(s string) string {
	s = strings.ReplaceAll(s, "\r", "")
	s = strings.ReplaceAll(s, "\n", "")
	return strings.TrimSpace(s)
}

func normalizeGenericTaskStatus(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "succeeded", "completed", "complete", "done", "success", "first_success":
		return model.MediaTaskStatusCompleted
	case "failed", "fail", "error", "cancelled", "canceled":
		return model.MediaTaskStatusFailed
	case "in_progress", "running", "processing", "generating", "started":
		return model.MediaTaskStatusInProgress
	default:
		return model.MediaTaskStatusQueued
	}
}

func isAgnesVideoTarget(prov config.ProviderConfig, targetModel string) bool {
	if strings.Contains(strings.ToLower(strings.TrimSpace(prov.BaseURL)), "agnes-ai.com") {
		return true
	}
	return strings.HasPrefix(strings.ToLower(strings.TrimSpace(targetModel)), "agnes-video")
}

func (a *OpenAIMediaAdapter) CreateTask(ctx context.Context, client *http.Client, prov config.ProviderConfig, targetModel string, req model.MediaTaskRequest) (*model.MediaTask, error) {
	base := resolveOpenAIBaseURL(prov)
	endpoint := "/videos"
	if req.Modality == "music" {
		endpoint = "/audio/generations"
	}
	cleanModel := strings.TrimSpace(targetModel)
	isAgnesVideo := endpoint == "/videos" && isAgnesVideoTarget(prov, cleanModel)
	payload := map[string]interface{}{
		"model":  cleanModel,
		"prompt": req.Prompt,
	}
	if isAgnesVideo {
		if req.ImageURL != "" || req.LastFrameURL != "" {
			payload["mode"] = "keyframe"
			if req.ImageURL != "" {
				payload["first_frame"] = req.ImageURL
			}
			if req.LastFrameURL != "" {
				payload["last_frame"] = req.LastFrameURL
			}
		} else {
			payload["mode"] = "text"
			if req.AspectRatio != "" {
				payload["aspect_ratio"] = req.AspectRatio
			} else {
				payload["aspect_ratio"] = "16:9"
			}
		}
		if req.Size != "" {
			payload["size"] = req.Size
		} else if req.Resolution != "" {
			payload["size"] = strings.ToUpper(strings.TrimSpace(req.Resolution))
		}
		if req.Duration > 0 {
			payload["seconds"] = strconv.Itoa(req.Duration)
		}
		if req.NegativePrompt != "" {
			payload["negative_prompt"] = req.NegativePrompt
		}
		for k, v := range req.Extra {
			payload[k] = v
		}
	} else if req.Modality == "music" {
		if req.Duration > 0 {
			payload["duration"] = req.Duration
		}
		if req.NegativePrompt != "" {
			payload["negative_prompt"] = req.NegativePrompt
		}
		for k, v := range req.Extra {
			if _, exists := payload[k]; !exists {
				payload[k] = v
			}
		}
	} else {
		if req.Size != "" {
			payload["size"] = req.Size
		}
		if req.AspectRatio != "" {
			payload["aspect_ratio"] = req.AspectRatio
		}
		if req.Duration > 0 {
			payload["seconds"] = req.Duration
		}
		if req.ImageURL != "" {
			payload["input_reference"] = req.ImageURL
		}
		if req.NegativePrompt != "" {
			payload["negative_prompt"] = req.NegativePrompt
		}
		for k, v := range req.Extra {
			if _, exists := payload[k]; !exists {
				payload[k] = v
			}
		}
	}

	bodyBytes, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	doCreateAt := func(ep string, b []byte) (*http.Response, error) {
		httpReq, reqErr := http.NewRequestWithContext(ctx, http.MethodPost, base+ep, bytes.NewReader(b))
		if reqErr != nil {
			return nil, reqErr
		}
		httpReq.Header.Set("Content-Type", "application/json")
		applyOpenAIAuth(ctx, httpReq, prov)
		return NewSafeUpstreamHTTPClient(client, httpReq.URL.String()).Do(httpReq)
	}

	resp, err := doCreateAt(endpoint, bodyBytes)
	if err != nil {
		return nil, err
	}
	if (resp.StatusCode == http.StatusNotFound || resp.StatusCode == http.StatusMethodNotAllowed) && req.Modality == "music" && endpoint == "/audio/generations" {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
		_ = resp.Body.Close()
		endpoint = "/audio/music"
		resp, err = doCreateAt(endpoint, bodyBytes)
		if err != nil {
			return nil, err
		}
	}
	if resp.StatusCode == http.StatusBadRequest && isAgnesVideo {
		errBody := readUpstreamErrorBody(resp.Body)
		_ = resp.Body.Close()
		// Agnes models enforce per-model resolution tiers (e.g. 2.5-flash=720P, 3.0-preview=1080P)
		// and return the exact allowed values in data.valid_sizes on zero-cost 400 validation errors.
		var valErr struct {
			Data struct {
				Param      string   `json:"param"`
				ValidSizes []string `json:"valid_sizes"`
			} `json:"data"`
		}
		if json.Unmarshal([]byte(errBody), &valErr) == nil &&
			strings.EqualFold(valErr.Data.Param, "size") &&
			len(valErr.Data.ValidSizes) > 0 &&
			strings.TrimSpace(valErr.Data.ValidSizes[0]) != "" {
			if _, hasExtraSize := req.Extra["size"]; !hasExtraSize {
				payload["size"] = strings.TrimSpace(valErr.Data.ValidSizes[0])
				if retryBytes, mErr := json.Marshal(payload); mErr == nil {
					resp, err = doCreateAt(endpoint, retryBytes)
					if err != nil {
						return nil, err
					}
					goto handleCreateResp
				}
			}
		}
		return nil, newUpstreamHTTPError(resp, "[%s] task creation returned HTTP %d: %s", prov.Name, resp.StatusCode, errBody)
	}

handleCreateResp:
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, newUpstreamHTTPError(resp, "[%s] task creation returned HTTP %d: %s", prov.Name, resp.StatusCode, readUpstreamErrorBody(resp.Body))
	}
	raw, err := readUpstreamBody(resp.Body, maxUpstreamResponseBytes)
	if err != nil {
		return nil, err
	}
	var parsed struct {
		ID       string      `json:"id"`
		TaskID   string      `json:"task_id"`
		VideoID  string      `json:"video_id"`
		Status   string      `json:"status"`
		Progress int         `json:"progress"`
		Data     interface{} `json:"data"`
		VideoURL string      `json:"video_url"`
		URL      string      `json:"url"`
		Metadata *struct {
			URL string `json:"url"`
		} `json:"metadata"`
		Error json.RawMessage `json:"error"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return nil, fmt.Errorf("[%s] invalid task JSON: %w", prov.Name, err)
	}
	upID := parsed.ID
	if upID == "" {
		upID = parsed.TaskID
	}
	if upID == "" {
		upID = parsed.VideoID
	}
	outURL := parsed.VideoURL
	if outURL == "" {
		outURL = parsed.URL
	}
	if outURL == "" && parsed.Metadata != nil {
		outURL = parsed.Metadata.URL
	}
	rawStatus := parsed.Status
	progress := parsed.Progress
	if parsed.Data != nil {
		switch d := parsed.Data.(type) {
		case string:
			if upID == "" {
				upID = strings.TrimSpace(d)
			}
		case map[string]interface{}:
			if upID == "" {
				for _, k := range []string{"id", "task_id", "video_id"} {
					if s, ok := d[k].(string); ok && strings.TrimSpace(s) != "" {
						upID = strings.TrimSpace(s)
						break
					}
				}
			}
			if rawStatus == "" {
				if s, ok := d["status"].(string); ok {
					rawStatus = strings.TrimSpace(s)
				}
			}
			if progress == 0 {
				if f, ok := d["progress"].(float64); ok && f > 0 {
					progress = int(f)
				}
			}
			if outURL == "" {
				for _, k := range []string{"video_url", "url"} {
					if s, ok := d[k].(string); ok && strings.TrimSpace(s) != "" {
						outURL = strings.TrimSpace(s)
						break
					}
				}
			}
		}
	}
	if upID == "" {
		return nil, fmt.Errorf("[%s] upstream did not return a task id", prov.Name)
	}
	errMsg := ""
	if len(parsed.Error) > 0 && string(bytes.TrimSpace(parsed.Error)) != "null" {
		var errObj struct {
			Message string `json:"message"`
		}
		if json.Unmarshal(parsed.Error, &errObj) == nil && errObj.Message != "" {
			errMsg = errObj.Message
		} else {
			var errStr string
			if json.Unmarshal(parsed.Error, &errStr) == nil {
				errMsg = errStr
			}
		}
	}
	modality := req.Modality
	if modality == "" {
		modality = "video"
	}
	defaultMime := "video/mp4"
	if modality == "music" {
		defaultMime = "audio/mpeg"
	}
	statusPath := ""
	if modality == "music" {
		statusPath = endpoint
	}
	return &model.MediaTask{
		Modality:       modality,
		Provider:       prov.Name,
		Model:          targetModel,
		UpstreamTaskID: upID,
		StatusURL:      statusPath,
		Status:         normalizeGenericTaskStatus(rawStatus),
		Progress:       progress,
		PromptSummary:  req.Prompt,
		OutputURL:      outURL,
		MimeType:       inferMimeTypeFromURI(outURL, defaultMime),
		ErrorMsg:       errMsg,
	}, nil
}

func openAIMediaTaskPath(task *model.MediaTask) (string, string) {
	if task != nil && strings.EqualFold(strings.TrimSpace(task.Modality), "music") {
		if sp := strings.TrimSpace(task.StatusURL); sp == "/audio/music" || sp == "/audio/generations" {
			return sp, "audio/mpeg"
		}
		return "/audio/generations", "audio/mpeg"
	}
	return "/videos", "video/mp4"
}

func (a *OpenAIMediaAdapter) GetTask(ctx context.Context, client *http.Client, prov config.ProviderConfig, task *model.MediaTask) (*model.MediaTask, error) {
	if task == nil || strings.TrimSpace(task.UpstreamTaskID) == "" {
		return nil, errors.New("missing upstream task id")
	}
	base := resolveOpenAIBaseURL(prov)
	taskPath, defaultMime := openAIMediaTaskPath(task)
	endpoint := fmt.Sprintf("%s%s/%s", base, taskPath, url.PathEscape(task.UpstreamTaskID))
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, err
	}
	applyOpenAIAuth(ctx, httpReq, prov)

	resp, err := NewSafeUpstreamHTTPClient(client, endpoint).Do(httpReq)
	if err != nil {
		return nil, err
	}
	// Fallback between /audio/generations and /audio/music when polling async OpenAI-style music tasks.
	if (resp.StatusCode == http.StatusNotFound || resp.StatusCode == http.StatusMethodNotAllowed) && strings.EqualFold(strings.TrimSpace(task.Modality), "music") {
		altPath := "/audio/music"
		if taskPath == "/audio/music" {
			altPath = "/audio/generations"
		}
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
		_ = resp.Body.Close()
		altEndpoint := fmt.Sprintf("%s%s/%s", base, altPath, url.PathEscape(task.UpstreamTaskID))
		altReq, aErr := http.NewRequestWithContext(ctx, http.MethodGet, altEndpoint, nil)
		if aErr != nil {
			return nil, aErr
		}
		applyOpenAIAuth(ctx, altReq, prov)
		resp, err = NewSafeUpstreamHTTPClient(client, altEndpoint).Do(altReq)
		if err != nil {
			return nil, err
		}
	}
	// Agnes AI polls via GET /agnesapi?video_id=...&model_name=... if /videos/{id} is not exposed.
	if (resp.StatusCode == http.StatusNotFound || resp.StatusCode == http.StatusMethodNotAllowed) && taskPath == "/videos" && isAgnesVideoTarget(prov, task.Model) {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
		_ = resp.Body.Close()
		q := url.Values{}
		q.Set("video_id", task.UpstreamTaskID)
		if strings.TrimSpace(task.Model) != "" {
			q.Set("model_name", strings.TrimSpace(task.Model))
		}
		agnesEndpoint := fmt.Sprintf("%s/agnesapi?%s", base, q.Encode())
		agnesReq, aErr := http.NewRequestWithContext(ctx, http.MethodGet, agnesEndpoint, nil)
		if aErr != nil {
			return nil, aErr
		}
		applyOpenAIAuth(ctx, agnesReq, prov)
		resp, err = NewSafeUpstreamHTTPClient(client, agnesEndpoint).Do(agnesReq)
		if err != nil {
			return nil, err
		}
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, newUpstreamHTTPError(resp, "[%s] task query returned HTTP %d: %s", prov.Name, resp.StatusCode, readUpstreamErrorBody(resp.Body))
	}
	raw, err := readUpstreamBody(resp.Body, maxUpstreamResponseBytes)
	if err != nil {
		return nil, err
	}
	var parsed struct {
		Status   string          `json:"status"`
		Progress int             `json:"progress"`
		VideoURL string          `json:"video_url"`
		URL      string          `json:"url"`
		Error    json.RawMessage `json:"error"`
		Output   *struct {
			URL string `json:"url"`
		} `json:"output"`
		Metadata *struct {
			URL string `json:"url"`
		} `json:"metadata"`
		Data *struct {
			Status   string `json:"status"`
			Progress int    `json:"progress"`
			VideoURL string `json:"video_url"`
			URL      string `json:"url"`
		} `json:"data"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return nil, err
	}

	updated := *task
	rawStatus := parsed.Status
	if rawStatus == "" && parsed.Data != nil {
		rawStatus = parsed.Data.Status
	}
	updated.Status = normalizeGenericTaskStatus(rawStatus)
	prog := parsed.Progress
	if prog == 0 && parsed.Data != nil {
		prog = parsed.Data.Progress
	}
	if prog > 0 {
		updated.Progress = prog
	} else if updated.Status == model.MediaTaskStatusCompleted {
		updated.Progress = 100
	}
	outURL := parsed.VideoURL
	if outURL == "" {
		outURL = parsed.URL
	}
	if outURL == "" && parsed.Output != nil {
		outURL = parsed.Output.URL
	}
	if outURL == "" && parsed.Metadata != nil {
		outURL = parsed.Metadata.URL
	}
	if outURL == "" && parsed.Data != nil {
		if parsed.Data.VideoURL != "" {
			outURL = parsed.Data.VideoURL
		} else if parsed.Data.URL != "" {
			outURL = parsed.Data.URL
		}
	}
	if outURL != "" {
		updated.OutputURL = outURL
		if updated.MimeType == "" {
			updated.MimeType = inferMimeTypeFromURI(outURL, defaultMime)
		}
	}
	if len(parsed.Error) > 0 && string(bytes.TrimSpace(parsed.Error)) != "null" {
		var errObj struct {
			Message string `json:"message"`
		}
		if json.Unmarshal(parsed.Error, &errObj) == nil && errObj.Message != "" {
			updated.ErrorMsg = errObj.Message
		} else {
			var errStr string
			if json.Unmarshal(parsed.Error, &errStr) == nil {
				updated.ErrorMsg = errStr
			}
		}
	}
	updated.FillURLAliases()
	return &updated, nil
}

func (a *OpenAIMediaAdapter) FetchTaskContent(ctx context.Context, client *http.Client, prov config.ProviderConfig, task *model.MediaTask) (io.ReadCloser, string, error) {
	if task == nil {
		return nil, "", errors.New("nil task")
	}
	if strings.TrimSpace(task.OutputURL) != "" {
		return OpenSafeMediaStream(ctx, client, task.OutputURL, MaxMediaDownloadBytes, nil)
	}
	base := resolveOpenAIBaseURL(prov)
	taskPath, defaultMime := openAIMediaTaskPath(task)
	endpoint := fmt.Sprintf("%s%s/%s/content", base, taskPath, url.PathEscape(task.UpstreamTaskID))
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, "", err
	}
	applyOpenAIAuth(ctx, httpReq, prov)
	resp, err := NewSafeUpstreamHTTPClient(client, endpoint).Do(httpReq)
	if err != nil {
		return nil, "", err
	}
	if (resp.StatusCode == http.StatusNotFound || resp.StatusCode == http.StatusMethodNotAllowed) && strings.EqualFold(strings.TrimSpace(task.Modality), "music") {
		altPath := "/audio/music"
		if taskPath == "/audio/music" {
			altPath = "/audio/generations"
		}
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
		_ = resp.Body.Close()
		altEndpoint := fmt.Sprintf("%s%s/%s/content", base, altPath, url.PathEscape(task.UpstreamTaskID))
		altReq, aErr := http.NewRequestWithContext(ctx, http.MethodGet, altEndpoint, nil)
		if aErr != nil {
			return nil, "", aErr
		}
		applyOpenAIAuth(ctx, altReq, prov)
		resp, err = NewSafeUpstreamHTTPClient(client, altEndpoint).Do(altReq)
		if err != nil {
			return nil, "", err
		}
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		body := readUpstreamErrorBody(resp.Body)
		_ = resp.Body.Close()
		return nil, "", newUpstreamHTTPError(resp, "[%s] media content returned HTTP %d: %s", prov.Name, resp.StatusCode, body)
	}
	ct := strings.TrimSpace(strings.Split(resp.Header.Get("Content-Type"), ";")[0])
	if ct == "" {
		ct = defaultMime
	}
	return &boundedReadCloser{rc: resp.Body, limit: MaxMediaDownloadBytes}, ct, nil
}
