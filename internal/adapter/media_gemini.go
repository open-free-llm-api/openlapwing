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
	"time"

	"github.com/open-free-llm-api/lapwing/internal/config"
	"github.com/open-free-llm-api/lapwing/internal/model"
)

type GeminiMediaAdapter struct {
	isVertex bool
}

func validateGeminiModelSegment(cleanModel string) error {
	m := strings.TrimSpace(cleanModel)
	if m == "" || len(m) > 160 || strings.Contains(m, "..") {
		return fmt.Errorf("invalid Gemini model identifier %q", cleanModel)
	}
	for i := 0; i < len(m); i++ {
		c := m[i]
		ok := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '.' || c == '_' || c == '-'
		if !ok {
			return fmt.Errorf("invalid Gemini model identifier %q", cleanModel)
		}
	}
	return nil
}

func validateGeminiOperationPath(opPath string) error {
	p := strings.TrimLeft(strings.TrimSpace(opPath), "/")
	if p == "" || len(p) > 512 || strings.ContainsAny(p, "?#\\ \t\r\n") {
		return fmt.Errorf("invalid Gemini operation path")
	}
	for _, seg := range strings.Split(p, "/") {
		if seg == "" || seg == "." || seg == ".." {
			return fmt.Errorf("invalid Gemini operation path segment")
		}
		for i := 0; i < len(seg); i++ {
			c := seg[i]
			ok := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '.' || c == '_' || c == '-' || c == ':' || c == '@'
			if !ok {
				return fmt.Errorf("invalid Gemini operation path character")
			}
		}
	}
	return nil
}

func (a *GeminiMediaAdapter) prepareAction(ctx context.Context, client *http.Client, prov config.ProviderConfig, cleanModel, action string) (targetURL, bearerToken, userProject string, err error) {
	if err := validateGeminiModelSegment(cleanModel); err != nil {
		return "", "", "", err
	}
	if a.isVertex {
		// Reuse GCP Vertex AI auth & host validation, swapping the trailing :generateContent action.
		baseURL, tok, up, pErr := prepareGCPRequest(ctx, client, prov, cleanModel, false)
		if pErr != nil {
			return "", "", "", pErr
		}
		return replaceModelAction(baseURL, action), tok, up, nil
	}
	base := strings.TrimRight(strings.TrimSpace(prov.BaseURL), "/")
	if base == "" {
		base = "https://generativelanguage.googleapis.com"
	}
	escapedKey := url.QueryEscape(prov.APIKey)
	if strings.Contains(base, "/models") {
		targetURL = fmt.Sprintf("%s/%s:%s?key=%s", base, url.PathEscape(cleanModel), action, escapedKey)
	} else if strings.HasSuffix(base, "/v1beta") || strings.HasSuffix(base, "/v1") {
		targetURL = fmt.Sprintf("%s/models/%s:%s?key=%s", base, url.PathEscape(cleanModel), action, escapedKey)
	} else {
		targetURL = fmt.Sprintf("%s/v1beta/models/%s:%s?key=%s", base, url.PathEscape(cleanModel), action, escapedKey)
	}
	return targetURL, "", "", nil
}

func replaceModelAction(rawURL, newAction string) string {
	idx := strings.Index(rawURL, ":generateContent")
	if idx == -1 {
		return rawURL
	}
	return rawURL[:idx] + ":" + newAction + rawURL[idx+len(":generateContent"):]
}

func redactGeminiSecrets(err error, apiKey, bearerToken string) error {
	if err == nil {
		return nil
	}
	err = redactQueryKeyErr(err, apiKey)
	if bearerToken != "" {
		err = redactQueryKeyErr(err, bearerToken)
	}
	return err
}

func applyGeminiHeaders(ctx context.Context, httpReq *http.Request, bearerToken, userProject string) {
	httpReq.Header.Set("Content-Type", "application/json")
	if bearerToken != "" {
		httpReq.Header.Set("Authorization", "Bearer "+bearerToken)
	}
	if userProject != "" {
		httpReq.Header.Set("x-goog-user-project", userProject)
	}
	applyForwardUserAgent(ctx, httpReq)
}

func sizeToAspectRatio(size string) string {
	s := strings.TrimSpace(size)
	if strings.Contains(s, ":") {
		return s
	}
	switch s {
	case "1792x1024", "1536x1024":
		return "16:9"
	case "1024x1792", "1024x1536":
		return "9:16"
	case "1024x1024", "512x512", "256x256":
		return "1:1"
	}
	return ""
}

func (a *GeminiMediaAdapter) GenerateImages(ctx context.Context, client *http.Client, prov config.ProviderConfig, targetModel string, req model.ImageGenRequest) (*model.ImageGenResponse, error) {
	cleanModel := NormalizeModel(targetModel)
	lower := strings.ToLower(cleanModel)

	if strings.Contains(lower, "imagen") {
		targetURL, tok, up, err := a.prepareAction(ctx, client, prov, cleanModel, "predict")
		if err != nil {
			return nil, err
		}
		params := map[string]interface{}{}
		if req.N > 0 {
			params["sampleCount"] = req.N
		} else {
			params["sampleCount"] = 1
		}
		ar := req.AspectRatio
		if ar == "" {
			ar = sizeToAspectRatio(req.Size)
		}
		if ar != "" {
			params["aspectRatio"] = ar
		}
		if req.NegativePrompt != "" {
			params["negativePrompt"] = req.NegativePrompt
		}
		if req.Seed != nil {
			params["seed"] = *req.Seed
		}
		payload := map[string]interface{}{
			"instances":  []map[string]interface{}{{"prompt": req.Prompt}},
			"parameters": params,
		}
		bodyBytes, _ := json.Marshal(payload)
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
			return nil, redactGeminiUpstreamErr(resp, prov, tok, "[%s] Imagen returned HTTP %d: %s", prov.Name, resp.StatusCode, readUpstreamErrorBody(resp.Body))
		}
		raw, err := readUpstreamBody(resp.Body, MaxImageResponseBytes)
		if err != nil {
			return nil, err
		}
		var parsed struct {
			Predictions []struct {
				BytesBase64Encoded string `json:"bytesBase64Encoded"`
				MimeType           string `json:"mimeType"`
				Prompt             string `json:"prompt"`
			} `json:"predictions"`
		}
		if err := json.Unmarshal(raw, &parsed); err != nil {
			return nil, fmt.Errorf("[%s] invalid Imagen response: %w", prov.Name, err)
		}
		out := &model.ImageGenResponse{
			Created:       time.Now().Unix(),
			Data:          make([]model.ImageGenData, 0, len(parsed.Predictions)),
			Model:         cleanModel,
			ProviderUsed:  prov.Name,
			ExecutedModel: cleanModel,
		}
		for _, p := range parsed.Predictions {
			if p.BytesBase64Encoded == "" {
				continue
			}
			mt := p.MimeType
			if mt == "" {
				mt = "image/png"
			}
			out.Data = append(out.Data, model.ImageGenData{
				B64JSON:       p.BytesBase64Encoded,
				MimeType:      mt,
				RevisedPrompt: p.Prompt,
			})
		}
		if len(out.Data) == 0 {
			return nil, fmt.Errorf("[%s] Imagen returned no images", prov.Name)
		}
		return out, nil
	}

	// Gemini native image generation (e.g. gemini-2.5-flash-image, gemini-2.0-flash-exp-image-generation).
	targetURL, tok, up, err := a.prepareAction(ctx, client, prov, cleanModel, "generateContent")
	if err != nil {
		return nil, err
	}
	genCfg := map[string]interface{}{
		"responseModalities": []string{"IMAGE", "TEXT"},
	}
	ar := req.AspectRatio
	if ar == "" {
		ar = sizeToAspectRatio(req.Size)
	}
	if ar != "" {
		genCfg["imageConfig"] = map[string]interface{}{"aspectRatio": ar}
	}
	payload := map[string]interface{}{
		"contents": []map[string]interface{}{
			{"role": "user", "parts": []map[string]interface{}{{"text": req.Prompt}}},
		},
		"generationConfig": genCfg,
	}
	bodyBytes, _ := json.Marshal(payload)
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
		return nil, redactGeminiUpstreamErr(resp, prov, tok, "[%s] Gemini image returned HTTP %d: %s", prov.Name, resp.StatusCode, readUpstreamErrorBody(resp.Body))
	}
	raw, err := readUpstreamBody(resp.Body, MaxImageResponseBytes)
	if err != nil {
		return nil, err
	}
	var gResp model.GeminiResponse
	if err := json.Unmarshal(raw, &gResp); err != nil {
		return nil, err
	}
	out := &model.ImageGenResponse{
		Created:       time.Now().Unix(),
		Data:          make([]model.ImageGenData, 0),
		Model:         cleanModel,
		ProviderUsed:  prov.Name,
		ExecutedModel: cleanModel,
	}
	var noteText strings.Builder
	for _, cand := range gResp.Candidates {
		for _, part := range cand.Content.Parts {
			if part.Text != "" && !part.Thought {
				noteText.WriteString(part.Text)
			}
			if part.InlineData != nil && part.InlineData["data"] != "" {
				mt := part.InlineData["mimeType"]
				if mt == "" {
					mt = "image/png"
				}
				out.Data = append(out.Data, model.ImageGenData{
					B64JSON:  part.InlineData["data"],
					MimeType: mt,
				})
			}
		}
	}
	if noteText.Len() > 0 && len(out.Data) > 0 {
		out.Data[0].RevisedPrompt = strings.TrimSpace(noteText.String())
	}
	if len(out.Data) == 0 {
		return nil, fmt.Errorf("[%s] Gemini returned no image data", prov.Name)
	}
	return out, nil
}

// openAIToGeminiTTSVoice maps standard OpenAI /v1/audio/speech voice names to
// Gemini prebuilt voices so SDKs that default to "alloy" work out of the box.
var openAIToGeminiTTSVoice = map[string]string{
	"alloy":   "Kore",
	"ash":     "Orus",
	"ballad":  "Aoede",
	"coral":   "Leda",
	"echo":    "Puck",
	"fable":   "Charon",
	"nova":    "Zephyr",
	"onyx":    "Fenrir",
	"sage":    "Despina",
	"shimmer": "Sulafat",
	"verse":   "Enceladus",
	"marin":   "Callirrhoe",
	"cedar":   "Alnilam",
}

func mapGeminiTTSVoice(raw string) string {
	voice := strings.TrimSpace(raw)
	if voice == "" {
		return "Kore"
	}
	if mapped, ok := openAIToGeminiTTSVoice[strings.ToLower(voice)]; ok {
		return mapped
	}
	return voice
}

func (a *GeminiMediaAdapter) GenerateSpeech(ctx context.Context, client *http.Client, prov config.ProviderConfig, targetModel string, req model.SpeechRequest) (*model.SpeechResponse, error) {
	cleanModel := NormalizeModel(targetModel)
	targetURL, tok, up, err := a.prepareAction(ctx, client, prov, cleanModel, "generateContent")
	if err != nil {
		return nil, err
	}
	voice := mapGeminiTTSVoice(req.Voice)
	text := req.EffectiveText()
	if req.Instructions != "" {
		text = req.Instructions + "\n\n" + text
	}
	payload := map[string]interface{}{
		"contents": []map[string]interface{}{
			{"role": "user", "parts": []map[string]interface{}{{"text": text}}},
		},
		"generationConfig": map[string]interface{}{
			"responseModalities": []string{"AUDIO"},
			"speechConfig": map[string]interface{}{
				"voiceConfig": map[string]interface{}{
					"prebuiltVoiceConfig": map[string]interface{}{
						"voiceName": voice,
					},
				},
			},
		},
	}
	bodyBytes, _ := json.Marshal(payload)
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
		return nil, redactGeminiUpstreamErr(resp, prov, tok, "[%s] Gemini TTS returned HTTP %d: %s", prov.Name, resp.StatusCode, readUpstreamErrorBody(resp.Body))
	}
	raw, err := readUpstreamBody(resp.Body, MaxAudioBytes)
	if err != nil {
		return nil, err
	}
	var gResp model.GeminiResponse
	if err := json.Unmarshal(raw, &gResp); err != nil {
		return nil, err
	}
	for _, cand := range gResp.Candidates {
		for _, part := range cand.Content.Parts {
			if part.InlineData != nil && part.InlineData["data"] != "" {
				audioBytes, decErr := base64.StdEncoding.DecodeString(part.InlineData["data"])
				if decErr != nil {
					return nil, decErr
				}
				mt := part.InlineData["mimeType"]
				lowerMT := strings.ToLower(mt)
				format := "wav"
				outCT := "audio/wav"
				if strings.Contains(lowerMT, "l16") || strings.Contains(lowerMT, "pcm") {
					if strings.EqualFold(req.ResponseFormat, "pcm") {
						format = "pcm"
						outCT = "audio/pcm"
					} else {
						audioBytes = WrapPCMAsWAV(audioBytes, parsePCMRate(mt), 1, 16)
					}
				} else if mt != "" {
					outCT = strings.TrimSpace(strings.Split(mt, ";")[0])
					if strings.Contains(lowerMT, "mp3") || strings.Contains(lowerMT, "mpeg") {
						format = "mp3"
					} else if strings.Contains(lowerMT, "ogg") {
						format = "ogg"
					}
				}
				return &model.SpeechResponse{
					AudioBytes:    audioBytes,
					ContentType:   outCT,
					Format:        format,
					ProviderUsed:  prov.Name,
					ExecutedModel: cleanModel,
				}, nil
			}
		}
	}
	return nil, fmt.Errorf("[%s] Gemini TTS returned no audio data", prov.Name)
}

func (a *GeminiMediaAdapter) TranscribeAudio(ctx context.Context, client *http.Client, prov config.ProviderConfig, targetModel string, req model.AudioTranscribeRequest) (*model.AudioTranscribeResponse, error) {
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
	if mimeType == "" {
		mimeType = inferMimeTypeFromURI(req.FileName, "audio/mp3")
	}

	prompt := "Transcribe this audio accurately. Output only the spoken transcript."
	if req.Language != "" {
		prompt = fmt.Sprintf("Transcribe this audio accurately in language %s. Output only the spoken transcript.", req.Language)
	}
	if req.Prompt != "" {
		prompt = req.Prompt + "\n\n" + prompt
	}

	cleanModel := NormalizeModel(targetModel)
	targetURL, tok, up, err := a.prepareAction(ctx, client, prov, cleanModel, "generateContent")
	if err != nil {
		return nil, err
	}
	payload := map[string]interface{}{
		"contents": []map[string]interface{}{
			{
				"role": "user",
				"parts": []map[string]interface{}{
					{"text": prompt},
					{"inlineData": map[string]string{
						"mimeType": mimeType,
						"data":     base64.StdEncoding.EncodeToString(fileData),
					}},
				},
			},
		},
	}
	bodyBytes, _ := json.Marshal(payload)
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
		return nil, redactGeminiUpstreamErr(resp, prov, tok, "[%s] Gemini transcribe returned HTTP %d: %s", prov.Name, resp.StatusCode, readUpstreamErrorBody(resp.Body))
	}
	raw, err := readUpstreamBody(resp.Body, maxUpstreamResponseBytes)
	if err != nil {
		return nil, err
	}
	var gResp model.GeminiResponse
	if err := json.Unmarshal(raw, &gResp); err != nil {
		return nil, err
	}
	var text strings.Builder
	for _, cand := range gResp.Candidates {
		for _, part := range cand.Content.Parts {
			if part.Text != "" && !part.Thought {
				text.WriteString(part.Text)
			}
		}
	}
	return &model.AudioTranscribeResponse{
		Text:          strings.TrimSpace(text.String()),
		Language:      req.Language,
		ProviderUsed:  prov.Name,
		ExecutedModel: cleanModel,
	}, nil
}

func usesGeminiGenerateContentForMusic(cleanModel string) bool {
	nl := strings.ToLower(strings.TrimSpace(cleanModel))
	return strings.Contains(nl, "lyria-3") || strings.Contains(nl, "gemini")
}

func (a *GeminiMediaAdapter) generateMusicViaGenerateContent(ctx context.Context, client *http.Client, prov config.ProviderConfig, cleanModel string, req model.MusicGenRequest) (*model.MusicGenResponse, error) {
	targetURL, tok, up, err := a.prepareAction(ctx, client, prov, cleanModel, "generateContent")
	if err != nil {
		return nil, err
	}
	var promptParts []string
	if p := strings.TrimSpace(req.Prompt); p != "" {
		promptParts = append(promptParts, p)
	}
	if req.Style != "" {
		promptParts = append(promptParts, "Style: "+strings.TrimSpace(req.Style))
	}
	if req.Instrumental {
		promptParts = append(promptParts, "Instrumental only, no vocals.")
	} else if req.Lyrics != "" {
		promptParts = append(promptParts, "Lyrics:\n"+strings.TrimSpace(req.Lyrics))
	}
	if req.NegativePrompt != "" {
		promptParts = append(promptParts, "Avoid: "+strings.TrimSpace(req.NegativePrompt))
	}
	promptText := strings.Join(promptParts, "\n")
	if promptText == "" {
		return nil, fmt.Errorf("[%s] HTTP 400: music prompt is empty", prov.Name)
	}

	payload := map[string]interface{}{
		"contents": []map[string]interface{}{
			{"role": "user", "parts": []map[string]interface{}{{"text": promptText}}},
		},
		"generationConfig": map[string]interface{}{
			"responseModalities": []string{"AUDIO", "TEXT"},
		},
	}
	bodyBytes, _ := json.Marshal(payload)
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
		return nil, redactGeminiUpstreamErr(resp, prov, tok, "[%s] Lyria music returned HTTP %d: %s", prov.Name, resp.StatusCode, readUpstreamErrorBody(resp.Body))
	}
	raw, err := readUpstreamBody(resp.Body, MaxAudioBytes)
	if err != nil {
		return nil, err
	}
	var gResp model.GeminiResponse
	if err := json.Unmarshal(raw, &gResp); err != nil {
		return nil, fmt.Errorf("[%s] invalid Lyria generateContent response: %w", prov.Name, err)
	}
	for _, cand := range gResp.Candidates {
		for _, part := range cand.Content.Parts {
			if part.InlineData == nil || part.InlineData["data"] == "" {
				continue
			}
			audioBytes, decErr := base64.StdEncoding.DecodeString(part.InlineData["data"])
			if decErr != nil {
				return nil, decErr
			}
			mt := strings.TrimSpace(strings.Split(part.InlineData["mimeType"], ";")[0])
			lowerMT := strings.ToLower(part.InlineData["mimeType"])
			format := "mp3"
			outCT := "audio/mpeg"
			if strings.Contains(lowerMT, "l16") || strings.Contains(lowerMT, "pcm") {
				audioBytes = WrapPCMAsWAV(audioBytes, parsePCMRate(part.InlineData["mimeType"]), 1, 16)
				format = "wav"
				outCT = "audio/wav"
			} else if strings.Contains(lowerMT, "wav") {
				format = "wav"
				outCT = "audio/wav"
			} else if strings.Contains(lowerMT, "ogg") {
				format = "ogg"
				outCT = "audio/ogg"
			} else if strings.Contains(lowerMT, "mp3") || strings.Contains(lowerMT, "mpeg") {
				format = "mp3"
				outCT = "audio/mpeg"
			} else if mt != "" {
				outCT = mt
			}
			return &model.MusicGenResponse{
				AudioBytes:    audioBytes,
				AudioB64:      base64.StdEncoding.EncodeToString(audioBytes),
				ContentType:   outCT,
				Format:        format,
				ProviderUsed:  prov.Name,
				ExecutedModel: cleanModel,
			}, nil
		}
	}
	return nil, fmt.Errorf("[%s] Lyria returned no audio data", prov.Name)
}

func (a *GeminiMediaAdapter) GenerateMusic(ctx context.Context, client *http.Client, prov config.ProviderConfig, targetModel string, req model.MusicGenRequest) (*model.MusicGenResponse, error) {
	cleanModel := NormalizeModel(targetModel)
	if usesGeminiGenerateContentForMusic(cleanModel) {
		return a.generateMusicViaGenerateContent(ctx, client, prov, cleanModel, req)
	}
	targetURL, tok, up, err := a.prepareAction(ctx, client, prov, cleanModel, "predict")
	if err != nil {
		return nil, err
	}
	inst := map[string]interface{}{"prompt": req.Prompt}
	if req.NegativePrompt != "" {
		inst["negative_prompt"] = req.NegativePrompt
	}
	if req.Seed != nil {
		inst["seed"] = *req.Seed
	}
	sampleCount := req.SampleCount
	if sampleCount <= 0 {
		sampleCount = 1
	}
	payload := map[string]interface{}{
		"instances":  []map[string]interface{}{inst},
		"parameters": map[string]interface{}{"sample_count": sampleCount},
	}
	bodyBytes, _ := json.Marshal(payload)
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
		return nil, redactGeminiUpstreamErr(resp, prov, tok, "[%s] Lyria music returned HTTP %d: %s", prov.Name, resp.StatusCode, readUpstreamErrorBody(resp.Body))
	}
	raw, err := readUpstreamBody(resp.Body, MaxAudioBytes)
	if err != nil {
		return nil, err
	}
	var parsed struct {
		Predictions []struct {
			AudioContent       string `json:"audioContent"`
			BytesBase64Encoded string `json:"bytesBase64Encoded"`
			MimeType           string `json:"mimeType"`
		} `json:"predictions"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return nil, fmt.Errorf("[%s] invalid Lyria response: %w", prov.Name, err)
	}
	if len(parsed.Predictions) == 0 {
		return nil, fmt.Errorf("[%s] Lyria returned no audio predictions", prov.Name)
	}
	p := parsed.Predictions[0]
	b64 := p.AudioContent
	if b64 == "" {
		b64 = p.BytesBase64Encoded
	}
	if b64 == "" {
		return nil, fmt.Errorf("[%s] Lyria returned empty audio content", prov.Name)
	}
	decoded, err := base64.StdEncoding.DecodeString(b64)
	if err != nil {
		return nil, err
	}
	mt := p.MimeType
	if mt == "" {
		mt = "audio/wav"
	}
	return &model.MusicGenResponse{
		AudioBytes:    decoded,
		AudioB64:      b64,
		ContentType:   mt,
		Format:        "wav",
		ProviderUsed:  prov.Name,
		ExecutedModel: cleanModel,
	}, nil
}

func (a *GeminiMediaAdapter) CreateTask(ctx context.Context, client *http.Client, prov config.ProviderConfig, targetModel string, req model.MediaTaskRequest) (*model.MediaTask, error) {
	cleanModel := NormalizeModel(targetModel)
	targetURL, tok, up, err := a.prepareAction(ctx, client, prov, cleanModel, "predictLongRunning")
	if err != nil {
		return nil, err
	}
	inst := map[string]interface{}{"prompt": req.Prompt}
	if req.ImageURL != "" {
		data, ct, dlErr := FetchSafeMediaBytes(ctx, client, req.ImageURL, 15<<20, nil)
		if dlErr != nil {
			return nil, fmt.Errorf("[%s] failed to fetch reference image_url: %w", prov.Name, dlErr)
		}
		inst["image"] = map[string]string{
			"bytesBase64Encoded": base64.StdEncoding.EncodeToString(data),
			"mimeType":           ct,
		}
	}
	params := map[string]interface{}{}
	if req.AspectRatio != "" {
		params["aspectRatio"] = req.AspectRatio
	}
	if req.Duration > 0 {
		params["durationSeconds"] = req.Duration
	}
	if req.NegativePrompt != "" {
		params["negativePrompt"] = req.NegativePrompt
	}
	if req.Resolution != "" {
		params["resolution"] = req.Resolution
	}
	if req.Seed != nil {
		params["seed"] = *req.Seed
	}
	payload := map[string]interface{}{
		"instances": []map[string]interface{}{inst},
	}
	if len(params) > 0 {
		payload["parameters"] = params
	}
	bodyBytes, _ := json.Marshal(payload)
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
		return nil, redactGeminiUpstreamErr(resp, prov, tok, "[%s] Veo task creation returned HTTP %d: %s", prov.Name, resp.StatusCode, readUpstreamErrorBody(resp.Body))
	}
	raw, err := readUpstreamBody(resp.Body, maxUpstreamResponseBytes)
	if err != nil {
		return nil, err
	}
	var op struct {
		Name string `json:"name"`
	}
	if err := json.Unmarshal(raw, &op); err != nil || strings.TrimSpace(op.Name) == "" {
		return nil, fmt.Errorf("[%s] Veo did not return operation name", prov.Name)
	}
	modality := req.Modality
	if modality == "" {
		modality = "video"
	}
	return &model.MediaTask{
		Modality:       modality,
		Provider:       prov.Name,
		Model:          cleanModel,
		UpstreamTaskID: strings.TrimSpace(op.Name),
		Status:         model.MediaTaskStatusQueued,
		PromptSummary:  req.Prompt,
		MimeType:       "video/mp4",
	}, nil
}

func (a *GeminiMediaAdapter) GetTask(ctx context.Context, client *http.Client, prov config.ProviderConfig, task *model.MediaTask) (*model.MediaTask, error) {
	if task == nil || strings.TrimSpace(task.UpstreamTaskID) == "" {
		return nil, errors.New("missing Veo operation name")
	}
	var httpReq *http.Request
	var tok string
	if a.isVertex {
		var targetURL, up string
		var err error
		targetURL, tok, up, err = a.prepareAction(ctx, client, prov, NormalizeModel(task.Model), "fetchPredictOperation")
		if err != nil {
			return nil, err
		}
		payload, _ := json.Marshal(map[string]string{"operationName": task.UpstreamTaskID})
		httpReq, err = http.NewRequestWithContext(ctx, http.MethodPost, targetURL, bytes.NewReader(payload))
		if err != nil {
			return nil, redactGeminiSecrets(err, prov.APIKey, tok)
		}
		applyGeminiHeaders(ctx, httpReq, tok, up)
	} else {
		base := strings.TrimRight(strings.TrimSpace(prov.BaseURL), "/")
		if base == "" {
			base = "https://generativelanguage.googleapis.com"
		}
		opPath := strings.TrimLeft(task.UpstreamTaskID, "/")
		if err := validateGeminiOperationPath(opPath); err != nil {
			return nil, err
		}
		prefix := base
		if !strings.HasSuffix(base, "/v1beta") && !strings.HasSuffix(base, "/v1") && !strings.Contains(base, "/models") {
			prefix = base + "/v1beta"
		} else if idx := strings.Index(base, "/models"); idx > 0 {
			prefix = strings.TrimRight(base[:idx], "/")
		}
		targetURL := fmt.Sprintf("%s/%s?key=%s", prefix, opPath, url.QueryEscape(prov.APIKey))
		var err error
		httpReq, err = http.NewRequestWithContext(ctx, http.MethodGet, targetURL, nil)
		if err != nil {
			return nil, redactQueryKeyErr(err, prov.APIKey)
		}
		applyGeminiHeaders(ctx, httpReq, "", "")
	}

	resp, err := NewSafeUpstreamHTTPClient(client, httpReq.URL.String()).Do(httpReq)
	if err != nil {
		return nil, redactGeminiSecrets(err, prov.APIKey, tok)
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, redactGeminiUpstreamErr(resp, prov, tok, "[%s] Veo operation query returned HTTP %d: %s", prov.Name, resp.StatusCode, readUpstreamErrorBody(resp.Body))
	}
	const maxVeoPollJSONBytes int64 = 48 << 20
	raw, err := readUpstreamBody(resp.Body, maxVeoPollJSONBytes)
	if err != nil {
		return nil, err
	}

	var op struct {
		Done  bool `json:"done"`
		Error *struct {
			Message string `json:"message"`
		} `json:"error"`
		Response *struct {
			GenerateVideoResponse *struct {
				GeneratedSamples []struct {
					Video struct {
						URI                string `json:"uri"`
						BytesBase64Encoded string `json:"bytesBase64Encoded"`
						MimeType           string `json:"mimeType"`
					} `json:"video"`
				} `json:"generatedSamples"`
				RAIMediaFilteredCount   int      `json:"raiMediaFilteredCount"`
				RAIMediaFilteredReasons []string `json:"raiMediaFilteredReasons"`
			} `json:"generateVideoResponse"`
			RAIMediaFilteredCount   int      `json:"raiMediaFilteredCount"`
			RAIMediaFilteredReasons []string `json:"raiMediaFilteredReasons"`
			Videos                  []struct {
				URI                string `json:"uri"`
				GCSURI             string `json:"gcsUri"`
				BytesBase64Encoded string `json:"bytesBase64Encoded"`
				MimeType           string `json:"mimeType"`
			} `json:"videos"`
		} `json:"response"`
	}
	if err := json.Unmarshal(raw, &op); err != nil {
		return nil, err
	}
	raw = nil // Release raw JSON buffer promptly before base64 decoding.

	updated := *task
	if !op.Done {
		updated.Status = model.MediaTaskStatusInProgress
		return &updated, nil
	}
	if op.Error != nil {
		updated.Status = model.MediaTaskStatusFailed
		updated.ErrorMsg = op.Error.Message
		return &updated, nil
	}

	var decodeErr error
	var filteredReasons []string
	var filteredCount int
	if op.Response != nil {
		filteredCount = op.Response.RAIMediaFilteredCount
		filteredReasons = append(filteredReasons, op.Response.RAIMediaFilteredReasons...)
		if gvr := op.Response.GenerateVideoResponse; gvr != nil {
			if gvr.RAIMediaFilteredCount > filteredCount {
				filteredCount = gvr.RAIMediaFilteredCount
			}
			filteredReasons = append(filteredReasons, gvr.RAIMediaFilteredReasons...)
			if len(gvr.GeneratedSamples) > 0 {
				v := gvr.GeneratedSamples[0].Video
				if v.URI != "" {
					updated.OutputURL = v.URI
				}
				if v.MimeType != "" {
					updated.MimeType = v.MimeType
				}
				if v.BytesBase64Encoded != "" {
					if b, decErr := base64.StdEncoding.DecodeString(v.BytesBase64Encoded); decErr == nil {
						updated.InlineBytes = b
					} else {
						decodeErr = decErr
					}
				}
			}
		} else if len(op.Response.Videos) > 0 {
			v := op.Response.Videos[0]
			if v.URI != "" {
				updated.OutputURL = v.URI
			} else if v.GCSURI != "" {
				updated.OutputURL = v.GCSURI
			}
			if v.MimeType != "" {
				updated.MimeType = v.MimeType
			}
			if v.BytesBase64Encoded != "" {
				if b, decErr := base64.StdEncoding.DecodeString(v.BytesBase64Encoded); decErr == nil {
					updated.InlineBytes = b
				} else {
					decodeErr = decErr
				}
			}
		}
	}
	if decodeErr != nil {
		updated.Status = model.MediaTaskStatusFailed
		updated.ErrorMsg = fmt.Sprintf("failed to decode inline video payload: %v", decodeErr)
		updated.FillURLAliases()
		return &updated, nil
	}
	if strings.TrimSpace(updated.OutputURL) == "" && len(updated.InlineBytes) == 0 {
		updated.Status = model.MediaTaskStatusFailed
		if len(filteredReasons) > 0 {
			updated.ErrorMsg = "video filtered by safety policy: " + strings.Join(filteredReasons, "; ")
		} else if filteredCount > 0 {
			updated.ErrorMsg = fmt.Sprintf("video filtered by safety policy (%d filtered)", filteredCount)
		} else {
			updated.ErrorMsg = "upstream completed without returning video output"
		}
		updated.FillURLAliases()
		return &updated, nil
	}
	updated.Status = model.MediaTaskStatusCompleted
	updated.Progress = 100
	updated.FillURLAliases()
	return &updated, nil
}

func redactGeminiUpstreamErr(resp *http.Response, prov config.ProviderConfig, tok, format string, args ...interface{}) error {
	err := newUpstreamHTTPError(resp, format, args...)
	if prov.APIKey != "" {
		err = redactQueryKeyErr(err, prov.APIKey)
	}
	if tok != "" {
		err = redactQueryKeyErr(err, tok)
	}
	return err
}

func gcsURIToDownloadURL(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if !strings.HasPrefix(strings.ToLower(trimmed), "gs://") {
		return trimmed
	}
	rest := trimmed[len("gs://"):]
	slash := strings.IndexByte(rest, '/')
	if slash <= 0 || slash >= len(rest)-1 {
		return trimmed
	}
	bucket := rest[:slash]
	obj := rest[slash+1:]
	return fmt.Sprintf("https://storage.googleapis.com/storage/v1/b/%s/o/%s?alt=media", url.PathEscape(bucket), url.PathEscape(obj))
}

func isTrustedGoogleAPIHost(host string, configuredBaseURL string) bool {
	h := strings.TrimRight(strings.ToLower(strings.TrimSpace(host)), ".")
	if h == "googleapis.com" || strings.HasSuffix(h, ".googleapis.com") {
		return true
	}
	if configuredBaseURL != "" {
		if _, vErr := validateOfficialVertexBaseURL(configuredBaseURL); vErr == nil {
			if cu, err := url.Parse(configuredBaseURL); err == nil && cu.Hostname() != "" && strings.EqualFold(strings.TrimRight(cu.Hostname(), "."), h) {
				return true
			}
		}
	}
	return false
}

func (a *GeminiMediaAdapter) FetchTaskContent(ctx context.Context, client *http.Client, prov config.ProviderConfig, task *model.MediaTask) (io.ReadCloser, string, error) {
	if task == nil || strings.TrimSpace(task.OutputURL) == "" {
		return nil, "", errors.New("no video output URL available")
	}
	headers := map[string]string{}
	dlURL := gcsURIToDownloadURL(task.OutputURL)
	parsedDL, parseErr := url.Parse(dlURL)
	var tok string
	if parseErr == nil && strings.EqualFold(parsedDL.Scheme, "https") {
		dlHost := parsedDL.Hostname()
		if a.isVertex {
			if prov.EffectiveAuthType() == "credentials_json" && isTrustedGoogleAPIHost(dlHost, prov.BaseURL) {
				creds, err := parseAndValidateGCPCredentials(prov.Name, prov.CredentialsJSON)
				if err != nil {
					return nil, "", err
				}
				tok, err = globalGCPTokenCache.getToken(ctx, client, prov.CredentialsJSON, creds)
				if err != nil {
					return nil, "", err
				}
				headers["Authorization"] = "Bearer " + tok
			} else if prov.EffectiveAuthType() == "api_key" && prov.APIKey != "" && isTrustedGoogleAPIHost(dlHost, prov.BaseURL) {
				headers["x-goog-api-key"] = prov.APIKey
			}
		} else if strings.EqualFold(dlHost, "generativelanguage.googleapis.com") && prov.APIKey != "" {
			headers["x-goog-api-key"] = prov.APIKey
		}
	}
	rc, ct, err := OpenSafeMediaStream(ctx, client, dlURL, MaxMediaDownloadBytes, headers)
	if err != nil {
		err = redactQueryKeyErr(err, prov.APIKey)
		if tok != "" {
			err = redactQueryKeyErr(err, tok)
		}
		return nil, "", err
	}
	return rc, ct, nil
}
