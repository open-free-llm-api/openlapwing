package adapter

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/open-free-llm-api/lapwing/internal/config"
	"github.com/open-free-llm-api/lapwing/internal/model"
)

func TestSeeAPIMediaAdapterLifecycle(t *testing.T) {
	var polls int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer see-secret" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/v1/generations":
			if r.Header.Get("Idempotency-Key") == "" {
				http.Error(w, "missing idempotency key", http.StatusBadRequest)
				return
			}
			var body struct {
				Model    string                 `json:"model"`
				Endpoint string                 `json:"endpoint"`
				Input    map[string]interface{} `json:"input"`
			}
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			if body.Endpoint == "text-to-image" && body.Input["prompt"] == "hacked" {
				http.Error(w, "core prompt overwritten by extra", http.StatusBadRequest)
				return
			}
			if body.Endpoint == "text-to-image" {
				if _, leaked := body.Input["endpoint"]; leaked {
					http.Error(w, "endpoint leaked into input", http.StatusBadRequest)
					return
				}
				w.WriteHeader(http.StatusAccepted)
				_ = json.NewEncoder(w).Encode(map[string]interface{}{
					"generation": map[string]interface{}{
						"id":       "task_img_1",
						"model":    body.Model,
						"endpoint": body.Endpoint,
						"status":   "processing",
					},
				})
				return
			}
			if body.Endpoint == "image-to-video" {
				if body.Input["first_frame_image"] != "https://cdn.example.com/start.png" {
					http.Error(w, "missing first_frame_image", http.StatusBadRequest)
					return
				}
				w.WriteHeader(http.StatusAccepted)
				_ = json.NewEncoder(w).Encode(map[string]interface{}{
					"generation": map[string]interface{}{
						"id":       "task_vid_1",
						"model":    body.Model,
						"endpoint": body.Endpoint,
						"status":   "queued",
					},
				})
				return
			}
			if body.Endpoint == "custom-ep" {
				w.WriteHeader(http.StatusAccepted)
				_ = json.NewEncoder(w).Encode(map[string]interface{}{
					"generation": map[string]interface{}{
						"id":     "task_custom",
						"status": "completed",
						"result": map[string]interface{}{
							"assets": []map[string]string{
								{"url": "https://cdn.example.com/out.png", "mime_type": "image/png"},
							},
						},
					},
				})
				return
			}
			http.Error(w, "unexpected endpoint: "+body.Endpoint, http.StatusBadRequest)

		case r.Method == http.MethodGet && r.URL.Path == "/v1/generations/task_img_1":
			atomic.AddInt32(&polls, 1)
			_ = json.NewEncoder(w).Encode(map[string]interface{}{
				"generation": map[string]interface{}{
					"id":     "task_img_1",
					"status": "completed",
					"result": map[string]interface{}{
						"assets": []map[string]string{
							{"url": "https://cdn.example.com/img.png", "mime_type": "image/png"},
						},
					},
				},
			})

		case r.Method == http.MethodGet && r.URL.Path == "/v1/generations/task_vid_1":
			_ = json.NewEncoder(w).Encode(map[string]interface{}{
				"generation": map[string]interface{}{
					"id":     "task_vid_1",
					"status": "completed",
					"result": map[string]interface{}{
						"assets": []map[string]string{
							{"url": "https://cdn.example.com/video.mp4", "mime_type": "video/mp4"},
						},
					},
				},
			})

		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	a := &SeeAPIMediaAdapter{}
	prov := config.ProviderConfig{Name: "seeapi", Type: "seeapi", BaseURL: srv.URL, APIKey: "see-secret"}
	ctx := context.Background()

	// Image async submit -> short poll completes with URL, Extra cannot overwrite core prompt
	imgResp, err := a.GenerateImages(ctx, srv.Client(), prov, "nano-banana-3", model.ImageGenRequest{
		Prompt: "sunset city",
		Extra:  map[string]interface{}{"prompt": "hacked"},
	})
	if err != nil || len(imgResp.Data) != 1 || imgResp.Data[0].URL != "https://cdn.example.com/img.png" {
		t.Fatalf("GenerateImages failed: resp=%+v err=%v", imgResp, err)
	}
	if atomic.LoadInt32(&polls) == 0 {
		t.Fatalf("expected GenerateImages to poll task status")
	}

	// Extra endpoint override works without leaking "endpoint" into input
	customResp, err := a.GenerateImages(ctx, srv.Client(), prov, "nano-banana-3", model.ImageGenRequest{
		Prompt: "custom",
		Extra:  map[string]interface{}{"endpoint": "custom-ep"},
	})
	if err != nil || len(customResp.Data) != 1 || customResp.Data[0].URL != "https://cdn.example.com/out.png" {
		t.Fatalf("GenerateImages custom endpoint failed: resp=%+v err=%v", customResp, err)
	}

	// Video image-to-video create & poll
	task, err := a.CreateTask(ctx, srv.Client(), prov, "happywan", model.MediaTaskRequest{
		Modality: "video",
		Prompt:   "waves",
		ImageURL: "https://cdn.example.com/start.png",
		Duration: 5,
	})
	if err != nil || task.UpstreamTaskID != "task_vid_1" {
		t.Fatalf("CreateTask failed: task=%+v err=%v", task, err)
	}
	done, err := a.GetTask(ctx, srv.Client(), prov, task)
	if err != nil || done.Status != model.MediaTaskStatusCompleted || done.VideoURL != "https://cdn.example.com/video.mp4" {
		t.Fatalf("GetTask failed: done=%+v err=%v", done, err)
	}

	// STT returns explicit unsupported message
	if _, err := a.TranscribeAudio(ctx, srv.Client(), prov, "whisper", model.AudioTranscribeRequest{}); err == nil || !strings.Contains(err.Error(), "SeeAPI") {
		t.Fatalf("expected explicit unsupported error for STT, got %v", err)
	}

	// SSRF guard on FetchTaskContent
	if _, _, err := a.FetchTaskContent(ctx, srv.Client(), prov, &model.MediaTask{OutputURL: "http://127.0.0.1:8080/internal.mp4"}); err == nil {
		t.Fatalf("expected SSRF URL blocked in FetchTaskContent")
	}
}

func TestSeeAPISpeechMusicAndErrorHelpers(t *testing.T) {
	if got := resolveSeeAPIBaseURL(config.ProviderConfig{}); got != "https://api.seeapi.com/v1" {
		t.Fatalf("default base URL = %q", got)
	}
	if got := resolveSeeAPIBaseURL(config.ProviderConfig{BaseURL: "https://api.seeapi.com/v1/generations"}); got != "https://api.seeapi.com/v1" {
		t.Fatalf("trimmed base URL = %q", got)
	}
	if got := resolveSeeAPIBaseURL(config.ProviderConfig{BaseURL: "https://proxy.example.com"}); got != "https://proxy.example.com/v1" {
		t.Fatalf("appended /v1 base URL = %q", got)
	}

	if got := extractSeeAPIError([]byte(`null`)); got != "" {
		t.Fatalf("null error = %q", got)
	}
	if got := extractSeeAPIError([]byte(`"plain err"`)); got != "plain err" {
		t.Fatalf("string error = %q", got)
	}
	if got := extractSeeAPIError([]byte(`{"message":"bad input"}`)); got != "bad input" {
		t.Fatalf("message error = %q", got)
	}
	if got := extractSeeAPIError([]byte(`{"error":"quota exceeded"}`)); got != "quota exceeded" {
		t.Fatalf("error field = %q", got)
	}
	if got := extractSeeAPIError([]byte(`42`)); got != "42" {
		t.Fatalf("raw error = %q", got)
	}

	for raw, want := range map[string]string{
		"completed": model.MediaTaskStatusCompleted, "succeeded": model.MediaTaskStatusCompleted, "success": model.MediaTaskStatusCompleted,
		"failed": model.MediaTaskStatusFailed, "error": model.MediaTaskStatusFailed, "canceled": model.MediaTaskStatusFailed,
		"processing": model.MediaTaskStatusInProgress, "running": model.MediaTaskStatusInProgress, "starting": model.MediaTaskStatusInProgress,
		"queued": model.MediaTaskStatusQueued, "": model.MediaTaskStatusQueued,
	} {
		if got := normalizeSeeAPIStatus(raw); got != want {
			t.Errorf("normalizeSeeAPIStatus(%q) = %q, want %q", raw, got, want)
		}
	}

	// Flat JSON (no generation wrapper) + invalid JSON
	flat, err := parseSeeAPIGeneration([]byte(`{"id":"g1","status":"completed","result":{"url":"https://cdn.example.com/a.mp3"}}`))
	if err != nil || flat.ID != "g1" || flat.Result.URL == "" {
		t.Fatalf("flat parseSeeAPIGeneration failed: %+v %v", flat, err)
	}
	if _, err := parseSeeAPIGeneration([]byte(`{broken`)); err == nil {
		t.Fatalf("expected invalid JSON error")
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		var body struct {
			Endpoint string `json:"endpoint"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		switch body.Endpoint {
		case "text-to-speech":
			w.WriteHeader(http.StatusOK)
			_ = json.NewEncoder(w).Encode(map[string]interface{}{
				"generation": map[string]interface{}{
					"id": "tts_done", "status": "completed",
					"result": map[string]interface{}{"assets": []map[string]string{{"url": "https://cdn.example.com/s.mp3", "mime_type": "audio/mpeg"}}},
				},
			})
		case "tts-async":
			w.WriteHeader(http.StatusAccepted)
			_ = json.NewEncoder(w).Encode(map[string]interface{}{
				"generation": map[string]interface{}{"id": "tts_async", "status": "queued"},
			})
		case "text-to-music":
			w.WriteHeader(http.StatusAccepted)
			_ = json.NewEncoder(w).Encode(map[string]interface{}{
				"generation": map[string]interface{}{"id": "mus_1", "status": "processing"},
			})
		case "no-id":
			_ = json.NewEncoder(w).Encode(map[string]interface{}{"generation": map[string]interface{}{"status": "queued"}})
		default:
			http.Error(w, "upstream failure", http.StatusTooManyRequests)
		}
	}))
	defer srv.Close()

	a := &SeeAPIMediaAdapter{}
	prov := config.ProviderConfig{Name: "seeapi", Type: "seeapi", BaseURL: srv.URL, APIKey: "sk"}
	ctx := context.Background()
	spd := 1.2
	spDone, err := a.GenerateSpeech(ctx, srv.Client(), prov, "tts-m", model.SpeechRequest{Input: "hi", Voice: "v", Speed: &spd, Language: "en", Instructions: "warm", ResponseFormat: "mp3"})
	if err != nil || spDone.AudioURL != "https://cdn.example.com/s.mp3" {
		t.Fatalf("GenerateSpeech done failed: %+v %v", spDone, err)
	}
	spAsync, err := a.GenerateSpeech(ctx, srv.Client(), prov, "tts-m", model.SpeechRequest{Input: "hi", Extra: map[string]interface{}{"endpoint": "tts-async"}})
	if err != nil || spAsync.Task == nil || spAsync.Task.UpstreamTaskID != "tts_async" {
		t.Fatalf("GenerateSpeech async failed: %+v %v", spAsync, err)
	}
	seed := int64(42)
	musResp, err := a.GenerateMusic(ctx, srv.Client(), prov, "mus-m", model.MusicGenRequest{Prompt: "lo-fi", NegativePrompt: "drums", Title: "Night", Style: "chill", Lyrics: "la", Instrumental: true, Duration: 30, Seed: &seed})
	if err != nil || musResp.Task == nil || musResp.Task.UpstreamTaskID != "mus_1" {
		t.Fatalf("GenerateMusic failed: %+v %v", musResp, err)
	}
	if _, err := a.GenerateMusic(ctx, srv.Client(), prov, "mus-m", model.MusicGenRequest{Prompt: "x", Extra: map[string]interface{}{"endpoint": "no-id"}}); err == nil {
		t.Fatalf("expected missing generation.id error")
	}
	if _, err := a.GenerateMusic(ctx, srv.Client(), prov, "mus-m", model.MusicGenRequest{Prompt: "x", Extra: map[string]interface{}{"endpoint": "boom"}}); err == nil || !strings.Contains(err.Error(), "429") {
		t.Fatalf("expected 429 error, got %v", err)
	}
}
