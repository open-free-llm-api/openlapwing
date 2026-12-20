package server

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/open-free-llm-api/lapwing/internal/config"
	"github.com/open-free-llm-api/lapwing/internal/media"
	"github.com/open-free-llm-api/lapwing/internal/model"
	"github.com/open-free-llm-api/lapwing/internal/router"
)

func (s *Server) ensureMediaStore() *media.Store {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.mediaStore != nil {
		return s.mediaStore
	}
	baseDir := ""
	if s.metrics != nil && s.metrics.DBPath() != "" {
		dbp := s.metrics.DBPath()
		if dbp == ":memory:" || strings.HasPrefix(dbp, "file::memory:") {
			// Isolated in-memory metrics DB: never fall back to real ~/.lapwing/media.
			return nil
		}
		baseDir = filepath.Dir(dbp)
	} else if s.cfg != nil && s.cfg.DBPath != "" {
		if s.cfg.DBPath == ":memory:" || strings.HasPrefix(s.cfg.DBPath, "file::memory:") {
			return nil
		}
		baseDir = filepath.Dir(s.cfg.DBPath)
	} else {
		baseDir = config.GetDefaultDataDir()
	}
	st, err := media.NewStore(baseDir)
	if err == nil {
		s.mediaStore = st
	}
	return s.mediaStore
}

func (s *Server) MediaStore() *media.Store {
	return s.ensureMediaStore()
}

func (s *Server) attachTaskContentURL(task *model.MediaTask, isPlayground bool) {
	if task == nil {
		return
	}
	task.FillURLAliases()
	if isPlayground {
		task.ContentURL = fmt.Sprintf("/api/playground/tasks/%s/content", task.ID)
	} else {
		task.ContentURL = fmt.Sprintf("/v1/tasks/%s/content", task.ID)
	}
	if task.LocalMediaID != "" && task.OutputURL == "" {
		if isPlayground {
			task.OutputURL = fmt.Sprintf("/api/media/%s", task.LocalMediaID)
		} else {
			task.OutputURL = fmt.Sprintf("/v1/media/%s", task.LocalMediaID)
		}
		task.FillURLAliases()
	}
}

func (s *Server) cacheInlineBytesIfPresent(task *model.MediaTask) {
	if task == nil || len(task.InlineBytes) == 0 {
		return
	}
	store := s.ensureMediaStore()
	if store == nil {
		return
	}
	mt := task.MimeType
	if mt == "" {
		if task.Modality == "music" || task.Modality == "audio_tts" {
			mt = "audio/mpeg"
		} else if task.Modality == "image" {
			mt = "image/png"
		} else {
			mt = "video/mp4"
		}
	}
	if meta, err := store.SaveBytes(task.InlineBytes, mt, ""); err == nil {
		task.LocalMediaID = meta.ID
		task.MimeType = meta.MimeType
		if s.metrics != nil {
			_ = s.metrics.SaveMediaTask(task)
		}
	}
	task.InlineBytes = nil
}

func (s *Server) isMediaAdminAlias(path string) bool {
	return strings.HasPrefix(path, "/api/playground/") || strings.HasPrefix(path, "/api/media")
}

func (s *Server) resolveTargetProviderHeader(r *http.Request) (prov string, noFallback bool) {
	for _, h := range []string{"X-Target-Provider", "X-Provider", "X-Gateway-Provider"} {
		if v := strings.TrimSpace(r.Header.Get(h)); v != "" {
			prov = v
			break
		}
	}
	nf := strings.ToLower(strings.TrimSpace(r.Header.Get("X-No-Fallback")))
	noFallback = nf == "1" || nf == "true" || nf == "yes"
	return prov, noFallback
}

func (s *Server) detectMediaClient(r *http.Request) string {
	if strings.HasPrefix(r.URL.Path, "/api/playground/") {
		return "playground"
	}
	return detectClient(r, false)
}

func (s *Server) handleImageGenerations(w http.ResponseWriter, r *http.Request) {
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
	var req model.ImageGenRequest
	if err := json.Unmarshal(raw, &req); err != nil {
		writeOpenAIError(w, http.StatusBadRequest, "invalid_request_error", "invalid_json", "Invalid JSON: "+err.Error())
		return
	}
	if strings.TrimSpace(req.Prompt) == "" {
		writeOpenAIError(w, http.StatusBadRequest, "invalid_request_error", "missing_prompt", "prompt is required")
		return
	}
	hdrProv, hdrNoFB := s.resolveTargetProviderHeader(r)
	if req.TargetProvider == "" {
		req.TargetProvider = hdrProv
	}
	if !req.NoFallback {
		req.NoFallback = hdrNoFB
	}
	req.Client = s.detectMediaClient(r)

	resp, err := s.router.ExecuteImageGen(r.Context(), req)
	if err != nil {
		setRetryAfterHeader(w, err)
		writeOpenAIError(w, statusCodeForMediaError(err), "upstream_error", "image_generation_failed", err.Error())
		return
	}
	w.Header().Set("X-Provider", resp.ProviderUsed)
	w.Header().Set("X-Gateway-Upstream", resp.ProviderUsed)
	w.Header().Set("X-Gateway-Model", resp.ExecutedModel)
	w.Header().Set("Content-Type", "application/json")
	if resp.Task != nil {
		s.attachTaskContentURL(resp.Task, isPlayground)
		w.WriteHeader(http.StatusAccepted)
		_ = json.NewEncoder(w).Encode(resp)
		return
	}
	_ = json.NewEncoder(w).Encode(resp)
}

func (s *Server) handleAudioSpeech(w http.ResponseWriter, r *http.Request) {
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
		writeOpenAIError(w, http.StatusBadRequest, "invalid_request_error", "invalid_body", err.Error())
		return
	}
	var req model.SpeechRequest
	if err := json.Unmarshal(raw, &req); err != nil {
		writeOpenAIError(w, http.StatusBadRequest, "invalid_request_error", "invalid_json", "Invalid JSON: "+err.Error())
		return
	}
	if strings.TrimSpace(req.EffectiveText()) == "" {
		writeOpenAIError(w, http.StatusBadRequest, "invalid_request_error", "missing_input", "input is required")
		return
	}
	hdrProv, hdrNoFB := s.resolveTargetProviderHeader(r)
	if req.TargetProvider == "" {
		req.TargetProvider = hdrProv
	}
	if !req.NoFallback {
		req.NoFallback = hdrNoFB
	}
	req.Client = s.detectMediaClient(r)

	resp, err := s.router.ExecuteSpeechGen(r.Context(), req)
	if err != nil {
		setRetryAfterHeader(w, err)
		writeOpenAIError(w, statusCodeForMediaError(err), "upstream_error", "speech_generation_failed", err.Error())
		return
	}
	w.Header().Set("X-Provider", resp.ProviderUsed)
	w.Header().Set("X-Gateway-Upstream", resp.ProviderUsed)
	w.Header().Set("X-Gateway-Model", resp.ExecutedModel)
	if resp.Task != nil {
		s.attachTaskContentURL(resp.Task, isPlayground)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusAccepted)
		_ = json.NewEncoder(w).Encode(resp)
		return
	}
	if len(resp.AudioBytes) > 0 {
		ct := sanitizeServedMediaMIME(resp.ContentType, "audio/mpeg")
		writeMediaSecurityHeaders(w, ct)
		w.Header().Set("Content-Type", ct)
		w.Header().Set("Content-Length", strconv.Itoa(len(resp.AudioBytes)))
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(resp.AudioBytes)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(resp)
}

func (s *Server) handleAudioTranscriptions(w http.ResponseWriter, r *http.Request) {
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

	r.Body = http.MaxBytesReader(w, r.Body, 40<<20)
	var req model.AudioTranscribeRequest
	ct := strings.ToLower(r.Header.Get("Content-Type"))
	if strings.HasPrefix(ct, "multipart/form-data") {
		if err := r.ParseMultipartForm(25 << 20); err != nil {
			writeOpenAIError(w, http.StatusBadRequest, "invalid_request_error", "invalid_multipart", err.Error())
			return
		}
		defer func() {
			if r.MultipartForm != nil {
				_ = r.MultipartForm.RemoveAll()
			}
		}()
		req.Model = strings.TrimSpace(r.FormValue("model"))
		req.Language = strings.TrimSpace(r.FormValue("language"))
		req.Prompt = strings.TrimSpace(r.FormValue("prompt"))
		req.ResponseFormat = strings.TrimSpace(r.FormValue("response_format"))
		req.Provider = strings.TrimSpace(r.FormValue("provider"))
		req.TargetProvider = strings.TrimSpace(r.FormValue("target_provider"))
		req.AudioURL = strings.TrimSpace(r.FormValue("audio_url"))
		if nfVal := strings.ToLower(strings.TrimSpace(r.FormValue("no_fallback"))); nfVal == "1" || nfVal == "true" || nfVal == "yes" {
			req.NoFallback = true
		}
		if tStr := strings.TrimSpace(r.FormValue("temperature")); tStr != "" {
			if tv, err := strconv.ParseFloat(tStr, 64); err == nil {
				req.Temperature = &tv
			}
		}
		if f, fh, err := r.FormFile("file"); err == nil {
			defer f.Close()
			const maxAudioBytes = 32 << 20
			data, readErr := io.ReadAll(io.LimitReader(f, maxAudioBytes+1))
			if readErr != nil {
				writeOpenAIError(w, http.StatusBadRequest, "invalid_request_error", "invalid_file", readErr.Error())
				return
			}
			if len(data) > maxAudioBytes {
				writeOpenAIError(w, http.StatusRequestEntityTooLarge, "invalid_request_error", "file_too_large", "Audio file exceeds 32 MiB limit")
				return
			}
			req.FileData = data
			req.FileName = fh.Filename
			req.MimeType = fh.Header.Get("Content-Type")
		}
	} else {
		raw, err := io.ReadAll(r.Body)
		if err != nil {
			writeOpenAIError(w, http.StatusBadRequest, "invalid_request_error", "invalid_body", err.Error())
			return
		}
		var jsonReq struct {
			model.AudioTranscribeRequest
			AudioBase64 string `json:"audio_base64"`
		}
		if err := json.Unmarshal(raw, &jsonReq); err != nil {
			writeOpenAIError(w, http.StatusBadRequest, "invalid_request_error", "invalid_json", err.Error())
			return
		}
		req = jsonReq.AudioTranscribeRequest
		if len(req.FileData) == 0 && jsonReq.AudioBase64 != "" {
			b64 := jsonReq.AudioBase64
			if idx := strings.Index(b64, ","); idx != -1 && strings.HasPrefix(strings.ToLower(b64), "data:") {
				if req.MimeType == "" {
					header := strings.TrimSpace(b64[5:idx])
					if semi := strings.Index(header, ";"); semi != -1 {
						header = strings.TrimSpace(header[:semi])
					}
					if strings.Contains(header, "/") {
						req.MimeType = header
					}
				}
				b64 = b64[idx+1:]
			}
			decoded, decErr := base64.StdEncoding.DecodeString(b64)
			if decErr != nil {
				writeOpenAIError(w, http.StatusBadRequest, "invalid_request_error", "invalid_audio_base64", "Invalid base64 audio payload")
				return
			}
			req.FileData = decoded
		}
	}

	if len(req.FileData) == 0 && strings.TrimSpace(req.AudioURL) == "" {
		writeOpenAIError(w, http.StatusBadRequest, "invalid_request_error", "missing_audio", "file or audio_url is required")
		return
	}
	hdrProv, hdrNoFB := s.resolveTargetProviderHeader(r)
	if req.TargetProvider == "" {
		req.TargetProvider = hdrProv
	}
	if !req.NoFallback {
		req.NoFallback = hdrNoFB
	}
	req.Client = s.detectMediaClient(r)

	resp, err := s.router.ExecuteTranscribe(r.Context(), req)
	if err != nil {
		setRetryAfterHeader(w, err)
		writeOpenAIError(w, statusCodeForMediaError(err), "upstream_error", "transcription_failed", err.Error())
		return
	}
	w.Header().Set("X-Provider", resp.ProviderUsed)
	w.Header().Set("X-Gateway-Upstream", resp.ProviderUsed)
	w.Header().Set("X-Gateway-Model", resp.ExecutedModel)
	rf := strings.ToLower(strings.TrimSpace(req.ResponseFormat))
	if rf == "text" || rf == "srt" || rf == "vtt" {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		_, _ = io.WriteString(w, resp.Text)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	if len(resp.RawJSON) > 0 && !isPlayground {
		_, _ = w.Write(resp.RawJSON)
		return
	}
	_ = json.NewEncoder(w).Encode(resp)
}

func (s *Server) handleAudioMusic(w http.ResponseWriter, r *http.Request) {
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
		writeOpenAIError(w, http.StatusBadRequest, "invalid_request_error", "invalid_body", err.Error())
		return
	}
	var req model.MusicGenRequest
	if err := json.Unmarshal(raw, &req); err != nil {
		writeOpenAIError(w, http.StatusBadRequest, "invalid_request_error", "invalid_json", err.Error())
		return
	}
	if strings.TrimSpace(req.Prompt) == "" {
		writeOpenAIError(w, http.StatusBadRequest, "invalid_request_error", "missing_prompt", "prompt is required")
		return
	}
	if req.Duration <= 0 && req.DurationSeconds > 0 {
		req.Duration = req.DurationSeconds
	}
	hdrProv, hdrNoFB := s.resolveTargetProviderHeader(r)
	if req.TargetProvider == "" {
		req.TargetProvider = hdrProv
	}
	if !req.NoFallback {
		req.NoFallback = hdrNoFB
	}
	req.Client = s.detectMediaClient(r)

	resp, err := s.router.ExecuteMusicGen(r.Context(), req)
	if err != nil {
		setRetryAfterHeader(w, err)
		writeOpenAIError(w, statusCodeForMediaError(err), "upstream_error", "music_generation_failed", err.Error())
		return
	}
	w.Header().Set("X-Provider", resp.ProviderUsed)
	w.Header().Set("X-Gateway-Upstream", resp.ProviderUsed)
	w.Header().Set("X-Gateway-Model", resp.ExecutedModel)
	if resp.Task != nil {
		s.attachTaskContentURL(resp.Task, isPlayground)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusAccepted)
		_ = json.NewEncoder(w).Encode(resp)
		return
	}
	if len(resp.AudioBytes) > 0 && strings.Contains(strings.ToLower(r.Header.Get("Accept")), "audio/") {
		ct := sanitizeServedMediaMIME(resp.ContentType, "audio/wav")
		writeMediaSecurityHeaders(w, ct)
		w.Header().Set("Content-Type", ct)
		w.Header().Set("Content-Length", strconv.Itoa(len(resp.AudioBytes)))
		_, _ = w.Write(resp.AudioBytes)
		return
	}
	if resp.AudioB64 == "" && len(resp.AudioBytes) > 0 {
		resp.AudioB64 = base64.StdEncoding.EncodeToString(resp.AudioBytes)
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(resp)
}

func (s *Server) handleVideos(w http.ResponseWriter, r *http.Request) {
	isPlayground := s.isMediaAdminAlias(r.URL.Path)
	if !isPlayground && !s.authenticate(r) {
		s.writeUnauthorized(w)
		return
	}

	// Route /v1/videos/{id} and /v1/videos/{id}/content
	trimmed := r.URL.Path
	for _, pref := range []string{"/api/playground/videos/", "/v1/videos/", "/v1/video/generations/"} {
		if strings.HasPrefix(trimmed, pref) {
			rest := strings.TrimPrefix(trimmed, pref)
			if rest != "" {
				s.handleMediaTaskBySuffix(w, r, rest, isPlayground)
				return
			}
		}
	}

	if r.Method != http.MethodPost {
		writeOpenAIError(w, http.StatusMethodNotAllowed, "invalid_request_error", "method_not_allowed", "Method Not Allowed")
		return
	}
	if s.isPaused() {
		writeOpenAIError(w, http.StatusServiceUnavailable, "server_error", "gateway_paused", "Gateway is paused")
		return
	}
	raw, err := readBoundedBody(w, r, MaxRequestBodyBytes)
	if err != nil {
		writeOpenAIError(w, http.StatusBadRequest, "invalid_request_error", "invalid_body", err.Error())
		return
	}
	var req model.MediaTaskRequest
	if err := json.Unmarshal(raw, &req); err != nil {
		writeOpenAIError(w, http.StatusBadRequest, "invalid_request_error", "invalid_json", err.Error())
		return
	}
	if strings.TrimSpace(req.Prompt) == "" {
		writeOpenAIError(w, http.StatusBadRequest, "invalid_request_error", "missing_prompt", "prompt is required")
		return
	}
	if req.Modality == "" {
		req.Modality = "video"
	}
	switch strings.ToLower(strings.TrimSpace(req.Modality)) {
	case "video", "music", "image", "audio_tts":
		req.Modality = strings.ToLower(strings.TrimSpace(req.Modality))
	default:
		writeOpenAIError(w, http.StatusBadRequest, "invalid_request_error", "invalid_modality", "Unsupported media task modality")
		return
	}
	hdrProv, hdrNoFB := s.resolveTargetProviderHeader(r)
	if req.TargetProvider == "" {
		req.TargetProvider = hdrProv
	}
	if !req.NoFallback {
		req.NoFallback = hdrNoFB
	}
	req.Client = s.detectMediaClient(r)

	task, err := s.router.ExecuteCreateMediaTask(r.Context(), req)
	if err != nil {
		setRetryAfterHeader(w, err)
		writeOpenAIError(w, statusCodeForMediaError(err), "upstream_error", "video_generation_failed", err.Error())
		return
	}
	s.cacheInlineBytesIfPresent(task)
	s.attachTaskContentURL(task, isPlayground)
	w.Header().Set("X-Provider", task.Provider)
	w.Header().Set("X-Gateway-Upstream", task.Provider)
	w.Header().Set("X-Gateway-Model", task.Model)
	w.Header().Set("Content-Type", "application/json")
	if task.IsTerminal() {
		w.WriteHeader(http.StatusOK)
	} else {
		w.WriteHeader(http.StatusAccepted)
	}
	_ = json.NewEncoder(w).Encode(task)
}

func (s *Server) handleMediaTasks(w http.ResponseWriter, r *http.Request) {
	isPlayground := s.isMediaAdminAlias(r.URL.Path)
	if !isPlayground && !s.authenticate(r) {
		s.writeUnauthorized(w)
		return
	}
	rest := r.URL.Path
	for _, pref := range []string{"/api/playground/tasks/", "/v1/tasks/"} {
		if strings.HasPrefix(rest, pref) {
			rest = strings.TrimPrefix(rest, pref)
			s.handleMediaTaskBySuffix(w, r, rest, isPlayground)
			return
		}
	}
	writeOpenAIError(w, http.StatusNotFound, "invalid_request_error", "not_found", "Task endpoint not found")
}

func (s *Server) handleMediaTaskBySuffix(w http.ResponseWriter, r *http.Request, rest string, isPlayground bool) {
	parts := strings.Split(strings.Trim(rest, "/"), "/")
	if len(parts) == 0 || parts[0] == "" {
		writeOpenAIError(w, http.StatusBadRequest, "invalid_request_error", "missing_task_id", "task id is required")
		return
	}
	taskID := parts[0]
	isContent := len(parts) >= 2 && parts[1] == "content"
	if r.Method != http.MethodGet && !(isContent && r.Method == http.MethodHead) {
		writeOpenAIError(w, http.StatusMethodNotAllowed, "invalid_request_error", "method_not_allowed", "Method Not Allowed")
		return
	}

	task, err := s.GetOrRefreshMediaTask(r.Context(), taskID)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) || strings.Contains(strings.ToLower(err.Error()), "no rows") {
			writeOpenAIError(w, http.StatusNotFound, "invalid_request_error", "task_not_found", "Media task not found")
			return
		}
		setRetryAfterHeader(w, err)
		writeOpenAIError(w, statusCodeForMediaError(err), "upstream_error", "task_query_failed", err.Error())
		return
	}

	if isContent {
		s.streamTaskContent(w, r, task)
		return
	}
	s.attachTaskContentURL(task, isPlayground)
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(task)
}

func (s *Server) GetOrRefreshMediaTask(ctx context.Context, taskID string) (*model.MediaTask, error) {
	if s.metrics == nil {
		return nil, os.ErrNotExist
	}
	task, err := s.metrics.GetMediaTask(taskID)
	if err != nil {
		return nil, err
	}
	if !task.IsTerminal() {
		updated, rErr := s.router.RefreshMediaTask(ctx, task)
		if rErr != nil {
			return nil, rErr
		}
		if updated != nil {
			task = updated
			s.cacheInlineBytesIfPresent(task)
		}
	}
	return task, nil
}

func sanitizeServedMediaMIME(raw, fallback string) string {
	ext := media.ExtForMimeType(raw, "")
	if ext != "" && ext != ".bin" {
		return media.MimeTypeForExt(ext)
	}
	if fallback != "" {
		if fbExt := media.ExtForMimeType(fallback, ""); fbExt != "" && fbExt != ".bin" {
			return media.MimeTypeForExt(fbExt)
		}
	}
	return "application/octet-stream"
}

func writeMediaSecurityHeaders(w http.ResponseWriter, contentType string) {
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Security-Policy", "sandbox")
	if contentType == "application/octet-stream" {
		w.Header().Set("Content-Disposition", "attachment")
	}
}

func (s *Server) streamTaskContent(w http.ResponseWriter, r *http.Request, task *model.MediaTask) {
	store := s.ensureMediaStore()
	if store != nil && task.LocalMediaID != "" {
		if f, meta, err := store.Open(task.LocalMediaID); err == nil {
			defer f.Close()
			safeCT := sanitizeServedMediaMIME(meta.MimeType, "")
			writeMediaSecurityHeaders(w, safeCT)
			w.Header().Set("Content-Type", safeCT)
			w.Header().Set("Content-Length", strconv.FormatInt(meta.Size, 10))
			w.Header().Set("Accept-Ranges", "bytes")
			http.ServeContent(w, r, meta.Filename, time.Unix(meta.CreatedAt, 0), f)
			return
		}
	}

	if task.Status != model.MediaTaskStatusCompleted {
		writeOpenAIError(w, http.StatusConflict, "invalid_request_error", "task_not_ready", "Media task has not completed yet")
		return
	}
	rc, ct, err := s.router.OpenMediaTaskContent(r.Context(), task)
	if err != nil {
		setRetryAfterHeader(w, err)
		writeOpenAIError(w, statusCodeForMediaError(err), "upstream_error", "media_fetch_failed", err.Error())
		return
	}
	defer rc.Close()

	// Cache locally into ~/.lapwing/media/ so expiring URLs (e.g. kie.ai 14d) remain playable in Playground.
	if store != nil {
		saveCT := ct
		if (saveCT == "" || strings.EqualFold(saveCT, "application/octet-stream")) && task.MimeType != "" {
			saveCT = task.MimeType
		}
		meta, saveErr := store.SaveReader(rc, saveCT, "")
		if saveErr != nil {
			writeOpenAIError(w, statusCodeForMediaError(saveErr), "upstream_error", "media_cache_failed", saveErr.Error())
			return
		}
		task.LocalMediaID = meta.ID
		if meta.MimeType != "" && !strings.EqualFold(meta.MimeType, "application/octet-stream") {
			task.MimeType = meta.MimeType
		}
		if s.metrics != nil {
			_ = s.metrics.SaveMediaTask(task)
		}
		if f, _, openErr := store.Open(meta.ID); openErr == nil {
			defer f.Close()
			safeCT := sanitizeServedMediaMIME(meta.MimeType, "")
			writeMediaSecurityHeaders(w, safeCT)
			w.Header().Set("Content-Type", safeCT)
			w.Header().Set("Content-Length", strconv.FormatInt(meta.Size, 10))
			http.ServeContent(w, r, meta.Filename, time.Unix(meta.CreatedAt, 0), f)
			return
		}
		writeOpenAIError(w, http.StatusInternalServerError, "server_error", "media_open_failed", "failed to open cached media")
		return
	}

	if ct == "" || strings.EqualFold(ct, "application/octet-stream") {
		if task.MimeType != "" {
			ct = task.MimeType
		}
	}
	safeCT := sanitizeServedMediaMIME(ct, "")
	writeMediaSecurityHeaders(w, safeCT)
	w.Header().Set("Content-Type", safeCT)
	if r.Method == http.MethodHead {
		w.WriteHeader(http.StatusOK)
		return
	}
	_, _ = io.Copy(w, rc)
}

func (s *Server) handleServeLocalMedia(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		writeOpenAIError(w, http.StatusMethodNotAllowed, "invalid_request_error", "method_not_allowed", "Method Not Allowed")
		return
	}
	isAdminAlias := s.isMediaAdminAlias(r.URL.Path)
	if !isAdminAlias && !s.authenticate(r) {
		s.writeUnauthorized(w)
		return
	}
	mediaID := r.URL.Path
	for _, pref := range []string{"/api/media/", "/v1/media/"} {
		mediaID = strings.TrimPrefix(mediaID, pref)
	}
	store := s.ensureMediaStore()
	if store == nil {
		writeOpenAIError(w, http.StatusNotFound, "invalid_request_error", "not_found", "Media store unavailable")
		return
	}
	f, meta, err := store.Open(mediaID)
	if err != nil {
		writeOpenAIError(w, http.StatusNotFound, "invalid_request_error", "not_found", "Media file not found")
		return
	}
	defer f.Close()
	safeCT := sanitizeServedMediaMIME(meta.MimeType, "")
	writeMediaSecurityHeaders(w, safeCT)
	w.Header().Set("Content-Type", safeCT)
	http.ServeContent(w, r, meta.Filename, time.Unix(meta.CreatedAt, 0), f)
}

func (s *Server) handleAPIMediaTasksList(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeJSONError(w, http.StatusMethodNotAllowed, "Method Not Allowed")
		return
	}
	modality := r.URL.Query().Get("modality")
	limit := 30
	if lStr := r.URL.Query().Get("limit"); lStr != "" {
		if n, err := strconv.Atoi(lStr); err == nil && n > 0 && n <= 100 {
			limit = n
		}
	}
	tasks := []model.MediaTask{}
	if s.metrics != nil {
		if list, err := s.metrics.ListMediaTasks(modality, limit); err == nil {
			tasks = list
		}
	}
	for i := range tasks {
		s.attachTaskContentURL(&tasks[i], true)
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]interface{}{
		"items": tasks,
		"total": len(tasks),
	})
}

func statusCodeForMediaError(err error) int {
	if err == nil {
		return http.StatusOK
	}
	var frozenErr *router.RateLimitFrozenError
	if errors.As(err, &frozenErr) {
		return http.StatusTooManyRequests
	}
	var statusCarrier interface{ HTTPStatusCode() int }
	if errors.As(err, &statusCarrier) {
		code := statusCarrier.HTTPStatusCode()
		switch {
		case code == http.StatusBadRequest ||
			code == http.StatusUnauthorized ||
			code == http.StatusPaymentRequired ||
			code == http.StatusForbidden ||
			code == http.StatusNotFound ||
			code == http.StatusRequestTimeout ||
			code == http.StatusRequestEntityTooLarge ||
			code == http.StatusUnprocessableEntity ||
			code == http.StatusTooManyRequests:
			return code
		case code == http.StatusServiceUnavailable:
			return http.StatusServiceUnavailable
		case code == http.StatusGatewayTimeout:
			return http.StatusGatewayTimeout
		case code >= 500:
			return http.StatusBadGateway
		}
	}
	msg := strings.ToLower(err.Error())
	// Match explicit upstream HTTP status codes before generic substring heuristics
	// so upstream 401/402/403/404/413/422/429 messages mentioning "invalid" keep their true status.
	switch {
	case strings.Contains(msg, "http 401"):
		return http.StatusUnauthorized
	case strings.Contains(msg, "http 402"):
		return http.StatusPaymentRequired
	case strings.Contains(msg, "http 403"):
		return http.StatusForbidden
	case strings.Contains(msg, "http 404"):
		return http.StatusNotFound
	case strings.Contains(msg, "http 413"):
		return http.StatusRequestEntityTooLarge
	case strings.Contains(msg, "http 422"):
		return http.StatusUnprocessableEntity
	case strings.Contains(msg, "http 429"):
		return http.StatusTooManyRequests
	case strings.Contains(msg, "http 5"):
		return http.StatusBadGateway
	case strings.Contains(msg, "invalid ") && (strings.Contains(msg, "response") || strings.Contains(msg, "json")):
		return http.StatusBadGateway
	case strings.Contains(msg, "http 400"), strings.Contains(msg, "missing "), strings.Contains(msg, "invalid "), strings.Contains(msg, "no active provider"):
		return http.StatusBadRequest
	default:
		return http.StatusBadGateway
	}
}
