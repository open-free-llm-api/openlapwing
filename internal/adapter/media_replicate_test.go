package adapter

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/open-free-llm-api/lapwing/internal/config"
	"github.com/open-free-llm-api/lapwing/internal/model"
)

func TestReplicateMediaAdapterAllScenarios(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer r8-secret" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/v1/models/black-forest-labs/flux-schnell/predictions":
			if r.Header.Get("Prefer") != "wait=60" {
				http.Error(w, "missing Prefer: wait=60", http.StatusBadRequest)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]interface{}{
				"id":     "pred_img_sync",
				"status": "succeeded",
				"output": []string{"https://replicate.delivery/img1.webp", "https://replicate.delivery/img2.webp"},
			})
		case r.Method == http.MethodPost && r.URL.Path == "/v1/predictions":
			var body map[string]interface{}
			_ = json.NewDecoder(r.Body).Decode(&body)
			if body["version"] != "ver123" {
				http.Error(w, "bad version", http.StatusBadRequest)
				return
			}
			w.WriteHeader(http.StatusAccepted)
			_ = json.NewEncoder(w).Encode(map[string]interface{}{
				"id":     "pred_img_async",
				"status": "starting",
			})
		case r.Method == http.MethodPost && r.URL.Path == "/v1/models/kokoro/tts/predictions":
			_ = json.NewEncoder(w).Encode(map[string]interface{}{
				"id":     "pred_tts",
				"status": "succeeded",
				"output": "http://127.0.0.1:9999/no-ssrf.wav",
			})
		case r.Method == http.MethodPost && r.URL.Path == "/v1/models/openai/whisper/predictions":
			_ = json.NewEncoder(w).Encode(map[string]interface{}{
				"id":     "pred_stt",
				"status": "succeeded",
				"output": map[string]string{"transcription": "replicate hello"},
			})
		case r.Method == http.MethodPost && r.URL.Path == "/v1/models/meta/musicgen/predictions":
			_ = json.NewEncoder(w).Encode(map[string]interface{}{
				"id":     "pred_mus",
				"status": "succeeded",
				"output": "https://replicate.delivery/track.mp3",
			})
		case r.Method == http.MethodPost && r.URL.Path == "/v1/models/kwaivgi/kling-v2/predictions":
			if r.Header.Get("Prefer") != "" {
				http.Error(w, "async video must not block with Prefer header", http.StatusBadRequest)
				return
			}
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(map[string]interface{}{
				"id":     "pred_vid",
				"status": "starting",
			})
		case r.Method == http.MethodGet && r.URL.Path == "/v1/predictions/pred_vid":
			_ = json.NewEncoder(w).Encode(map[string]interface{}{
				"id":     "pred_vid",
				"status": "succeeded",
				"output": "https://replicate.delivery/video.mp4",
			})
		case r.Method == http.MethodGet && r.URL.Path == "/v1/predictions/pred_cancel":
			_ = json.NewEncoder(w).Encode(map[string]interface{}{
				"id":     "pred_cancel",
				"status": "canceled",
				"error":  "user canceled",
			})
		case r.Method == http.MethodPost && r.URL.Path == "/v1/models/err/model/predictions":
			http.Error(w, `{"detail":"invalid input"}`, http.StatusUnprocessableEntity)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	a := &ReplicateMediaAdapter{}
	prov := config.ProviderConfig{Name: "replicate", Type: "replicate", BaseURL: srv.URL + "/v1", APIKey: "r8-secret"}
	ctx := context.Background()

	// Validation: invalid model paths & versions rejected
	for _, bad := range []string{"", "no-slash", "../evil/model", "a/b/c", "owner/name:", "owner/name:../x"} {
		if _, _, err := parseReplicateTarget(bad); err == nil {
			t.Fatalf("expected invalid replicate model rejected: %q", bad)
		}
	}

	// Sync official model image generation (Prefer: wait=60)
	imgSync, err := a.GenerateImages(ctx, srv.Client(), prov, "black-forest-labs/flux-schnell", model.ImageGenRequest{Prompt: "forest", N: 2, Size: "1792x1024"})
	if err != nil || len(imgSync.Data) != 2 || imgSync.Data[0].MimeType != "image/webp" {
		t.Fatalf("replicate sync image failed: %+v %v", imgSync, err)
	}

	// Versioned model returning async 202 starting -> MediaTask
	imgAsync, err := a.GenerateImages(ctx, srv.Client(), prov, "owner/model:ver123", model.ImageGenRequest{Prompt: "slow"})
	if err != nil || imgAsync.Task == nil || imgAsync.Task.UpstreamTaskID != "pred_img_async" || imgAsync.Task.Status != model.MediaTaskStatusInProgress {
		t.Fatalf("replicate versioned async image failed: %+v %v", imgAsync, err)
	}

	// TTS SSRF download fallback returns URL without hitting loopback
	sp, err := a.GenerateSpeech(ctx, srv.Client(), prov, "kokoro/tts", model.SpeechRequest{Input: "hi"})
	if err != nil || len(sp.AudioBytes) != 0 || sp.AudioURL == "" {
		t.Fatalf("replicate TTS failed: %+v %v", sp, err)
	}

	// STT object output.transcription
	stt, err := a.TranscribeAudio(ctx, srv.Client(), prov, "openai/whisper", model.AudioTranscribeRequest{FileData: []byte("raw"), FileName: "a.mp3"})
	if err != nil || stt.Text != "replicate hello" {
		t.Fatalf("replicate STT failed: %+v %v", stt, err)
	}

	// Music sync URL
	mus, err := a.GenerateMusic(ctx, srv.Client(), prov, "meta/musicgen", model.MusicGenRequest{Prompt: "ambient"})
	if err != nil || mus.AudioURL != "https://replicate.delivery/track.mp3" {
		t.Fatalf("replicate music failed: %+v %v", mus, err)
	}

	// Async video create -> get completed (+ 1h ExpiresAt) + canceled
	vid, err := a.CreateTask(ctx, srv.Client(), prov, "kwaivgi/kling-v2", model.MediaTaskRequest{Modality: "video", Prompt: "wave"})
	if err != nil || vid.UpstreamTaskID != "pred_vid" || vid.ExpiresAt == 0 {
		t.Fatalf("replicate video create failed: %+v %v", vid, err)
	}
	vidDone, err := a.GetTask(ctx, srv.Client(), prov, vid)
	if err != nil || vidDone.Status != model.MediaTaskStatusCompleted || vidDone.OutputURL != "https://replicate.delivery/video.mp4" {
		t.Fatalf("replicate video get failed: %+v %v", vidDone, err)
	}
	vidCancel, err := a.GetTask(ctx, srv.Client(), prov, &model.MediaTask{UpstreamTaskID: "pred_cancel"})
	if err != nil || vidCancel.Status != model.MediaTaskStatusFailed || vidCancel.ErrorMsg != "user canceled" {
		t.Fatalf("replicate canceled state failed: %+v %v", vidCancel, err)
	}

	// HTTP 422 error propagation & SSRF check on FetchTaskContent
	if _, err := a.CreateTask(ctx, srv.Client(), prov, "err/model", model.MediaTaskRequest{Prompt: "bad"}); err == nil || !strings.Contains(err.Error(), "422") {
		t.Fatalf("expected 422 error, got %v", err)
	}
	if _, _, err := a.FetchTaskContent(ctx, srv.Client(), prov, &model.MediaTask{OutputURL: "http://127.0.0.1:8080/evil.mp4"}); err == nil {
		t.Fatalf("expected SSRF blocked in replicate FetchTaskContent")
	}
}
