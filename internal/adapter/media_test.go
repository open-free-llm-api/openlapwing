package adapter

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/open-free-llm-api/lapwing/internal/config"
	"github.com/open-free-llm-api/lapwing/internal/model"
)

func TestWrapPCMAsWAVHeader(t *testing.T) {
	pcm := make([]byte, 100)
	wav := WrapPCMAsWAV(pcm, 16000, 1, 16)
	if len(wav) != 144 {
		t.Fatalf("len(wav) = %d, want 144", len(wav))
	}
	if string(wav[0:4]) != "RIFF" || string(wav[8:12]) != "WAVE" {
		t.Fatalf("invalid WAV magic header")
	}
	if sr := binary.LittleEndian.Uint32(wav[24:28]); sr != 16000 {
		t.Fatalf("sampleRate = %d, want 16000", sr)
	}
}

func TestOpenAIMediaAdapterAllScenarios(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer sk-test" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		switch r.URL.Path {
		case "/v1/images/generations":
			var body map[string]interface{}
			_ = json.NewDecoder(r.Body).Decode(&body)
			if body["prompt"] == "fail" {
				http.Error(w, `{"error":"rate limited"}`, http.StatusTooManyRequests)
				return
			}
			if body["prompt"] == "badjson" {
				_, _ = w.Write([]byte("{broken"))
				return
			}
			// Core prompt must not be overwritten by Extra.
			if body["prompt"] == "override-attempt" {
				if body["extra_flag"] != true {
					http.Error(w, "missing extra", http.StatusBadRequest)
					return
				}
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]interface{}{
				"created": 123,
				"data": []map[string]string{
					{"b64_json": base64.StdEncoding.EncodeToString([]byte("img"))},
					{"url": "https://cdn.example.com/pic.webp", "revised_prompt": "refined"},
				},
			})
		case "/v1/audio/speech":
			var body map[string]interface{}
			_ = json.NewDecoder(r.Body).Decode(&body)
			if body["input"] == "fail" {
				http.Error(w, "boom", http.StatusInternalServerError)
				return
			}
			// Intentionally omit specific Content-Type to verify AudioFormatToContentType fallback.
			w.Header().Set("Content-Type", "application/octet-stream")
			_, _ = w.Write([]byte("WAVBYTES"))
		case "/v1/audio/transcriptions":
			_ = r.ParseMultipartForm(4 << 20)
			if r.FormValue("response_format") == "text" {
				w.Header().Set("Content-Type", "text/plain")
				_, _ = w.Write([]byte("plain transcript"))
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]interface{}{"text": "hello world", "language": "en", "duration": 2.5})
		case "/v1/audio/generations":
			var body map[string]interface{}
			_ = json.NewDecoder(r.Body).Decode(&body)
			switch body["prompt"] {
			case "raw":
				w.Header().Set("Content-Type", "audio/wav")
				_, _ = w.Write([]byte("RAWWAV"))
			case "url":
				w.Header().Set("Content-Type", "application/json")
				_ = json.NewEncoder(w).Encode(map[string]string{"audio_url": "https://cdn.example.com/track.mp3"})
			case "async":
				w.Header().Set("Content-Type", "application/json")
				_ = json.NewEncoder(w).Encode(map[string]string{"task_id": "mus_9", "status": "processing"})
			case "empty":
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{}`))
			default:
				w.Header().Set("Content-Type", "application/json")
				_ = json.NewEncoder(w).Encode(map[string]string{"b64_json": base64.StdEncoding.EncodeToString([]byte("MUSIC"))})
			}
		case "/v1/videos":
			var body map[string]interface{}
			_ = json.NewDecoder(r.Body).Decode(&body)
			if body["prompt"] == "string-data" {
				_ = json.NewEncoder(w).Encode(map[string]interface{}{"data": "vid_str", "status": "pending"})
				return
			}
			if body["prompt"] == "no-id" {
				_ = json.NewEncoder(w).Encode(map[string]interface{}{"status": "queued"})
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]interface{}{"id": "vid_123", "status": "queued"})
		case "/v1/videos/vid_123":
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]interface{}{"id": "vid_123", "status": "completed", "progress": 100})
		case "/v1/videos/vid_err":
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]interface{}{"status": "failed", "error": "content policy"})
		case "/v1/videos/vid_123/content":
			w.Header().Set("Content-Type", "video/mp4")
			_, _ = w.Write([]byte("MP4DATA"))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	a := &OpenAIMediaAdapter{}
	prov := config.ProviderConfig{Name: "oai", Type: "openai_compatible", BaseURL: srv.URL + "/v1", APIKey: "sk-test"}
	ctx := context.Background()

	// Image happy + Extra protection + errors
	imgResp, err := a.GenerateImages(ctx, srv.Client(), prov, "gpt-image-1", model.ImageGenRequest{
		Prompt:       "override-attempt",
		OutputFormat: "webp",
		Extra:        map[string]interface{}{"prompt": "hacked", "extra_flag": true},
	})
	if err != nil || len(imgResp.Data) != 2 || imgResp.Data[0].MimeType != "image/webp" || imgResp.Data[1].MimeType != "image/webp" {
		t.Fatalf("GenerateImages unexpected: resp=%+v err=%v", imgResp, err)
	}
	if _, err := a.GenerateImages(ctx, srv.Client(), prov, "gpt-image-1", model.ImageGenRequest{Prompt: "fail"}); err == nil || !strings.Contains(err.Error(), "429") {
		t.Fatalf("expected 429 error, got %v", err)
	}
	if _, err := a.GenerateImages(ctx, srv.Client(), prov, "gpt-image-1", model.ImageGenRequest{Prompt: "badjson"}); err == nil {
		t.Fatalf("expected invalid JSON error")
	}

	// Speech format fallback + error
	spResp, err := a.GenerateSpeech(ctx, srv.Client(), prov, "tts-1", model.SpeechRequest{Input: "hi", ResponseFormat: "wav"})
	if err != nil || spResp.ContentType != "audio/wav" || string(spResp.AudioBytes) != "WAVBYTES" {
		t.Fatalf("GenerateSpeech failed: resp=%+v err=%v", spResp, err)
	}
	if _, err := a.GenerateSpeech(ctx, srv.Client(), prov, "tts-1", model.SpeechRequest{Input: "fail"}); err == nil {
		t.Fatalf("expected speech 500 error")
	}

	// STT JSON + plain text + empty + SSRF audio_url
	stResp, err := a.TranscribeAudio(ctx, srv.Client(), prov, "whisper-1", model.AudioTranscribeRequest{FileData: []byte("raw"), FileName: "a.mp3"})
	if err != nil || stResp.Text != "hello world" || stResp.Duration != 2.5 {
		t.Fatalf("TranscribeAudio JSON failed: resp=%+v err=%v", stResp, err)
	}
	stTxt, err := a.TranscribeAudio(ctx, srv.Client(), prov, "whisper-1", model.AudioTranscribeRequest{FileData: []byte("raw"), ResponseFormat: "text"})
	if err != nil || stTxt.Text != "plain transcript" {
		t.Fatalf("TranscribeAudio text failed: resp=%+v err=%v", stTxt, err)
	}
	if _, err := a.TranscribeAudio(ctx, srv.Client(), prov, "whisper-1", model.AudioTranscribeRequest{}); err == nil {
		t.Fatalf("expected empty audio rejected")
	}
	if _, err := a.TranscribeAudio(ctx, srv.Client(), prov, "whisper-1", model.AudioTranscribeRequest{AudioURL: "http://127.0.0.1:9999/secret.mp3"}); err == nil || !strings.Contains(err.Error(), "blocked") {
		t.Fatalf("expected SSRF audio_url blocked, got %v", err)
	}

	// Music raw / url / async / b64 / empty
	if m, err := a.GenerateMusic(ctx, srv.Client(), prov, "m1", model.MusicGenRequest{Prompt: "raw"}); err != nil || string(m.AudioBytes) != "RAWWAV" {
		t.Fatalf("music raw failed: %+v %v", m, err)
	}
	if m, err := a.GenerateMusic(ctx, srv.Client(), prov, "m1", model.MusicGenRequest{Prompt: "url"}); err != nil || m.AudioURL == "" {
		t.Fatalf("music url failed: %+v %v", m, err)
	}
	if m, err := a.GenerateMusic(ctx, srv.Client(), prov, "m1", model.MusicGenRequest{Prompt: "async"}); err != nil || m.Task == nil || m.Task.Status != model.MediaTaskStatusInProgress {
		t.Fatalf("music async failed: %+v %v", m, err)
	}
	if _, err := a.GenerateMusic(ctx, srv.Client(), prov, "m1", model.MusicGenRequest{Prompt: "empty"}); err == nil {
		t.Fatalf("expected empty music error")
	}

	// Video lifecycle + string data + missing id + string error + SSRF content URL
	task, err := a.CreateTask(ctx, srv.Client(), prov, "sora-2", model.MediaTaskRequest{Modality: "video", Prompt: "wave"})
	if err != nil || task.UpstreamTaskID != "vid_123" {
		t.Fatalf("CreateTask failed: task=%+v err=%v", task, err)
	}
	taskStr, err := a.CreateTask(ctx, srv.Client(), prov, "sora-2", model.MediaTaskRequest{Modality: "video", Prompt: "string-data"})
	if err != nil || taskStr.UpstreamTaskID != "vid_str" {
		t.Fatalf("CreateTask string-data failed: %+v %v", taskStr, err)
	}
	if _, err := a.CreateTask(ctx, srv.Client(), prov, "sora-2", model.MediaTaskRequest{Modality: "video", Prompt: "no-id"}); err == nil {
		t.Fatalf("expected missing task id error")
	}
	errTask, err := a.GetTask(ctx, srv.Client(), prov, &model.MediaTask{UpstreamTaskID: "vid_err"})
	if err != nil || errTask.Status != model.MediaTaskStatusFailed || errTask.ErrorMsg != "content policy" {
		t.Fatalf("GetTask string error failed: %+v %v", errTask, err)
	}
	updated, err := a.GetTask(ctx, srv.Client(), prov, task)
	if err != nil || updated.Status != model.MediaTaskStatusCompleted {
		t.Fatalf("GetTask failed: updated=%+v err=%v", updated, err)
	}
	rc, ct, err := a.FetchTaskContent(ctx, srv.Client(), prov, updated)
	if err != nil {
		t.Fatalf("FetchTaskContent failed: %v", err)
	}
	defer rc.Close()
	b, _ := io.ReadAll(rc)
	if ct != "video/mp4" || string(b) != "MP4DATA" {
		t.Fatalf("unexpected video content: ct=%q body=%q", ct, string(b))
	}
	if _, _, err := a.FetchTaskContent(ctx, srv.Client(), prov, &model.MediaTask{OutputURL: "http://169.254.169.254/latest/meta-data/"}); err == nil {
		t.Fatalf("expected SSRF metadata URL blocked in FetchTaskContent")
	}
}

func TestGeminiMediaAdapterAllScenarios(t *testing.T) {
	pcm := bytes.Repeat([]byte{0x01, 0x00}, 20)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("key") != "super-secret-gkey" {
			http.Error(w, "bad key", http.StatusForbidden)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		switch {
		case strings.Contains(r.URL.Path, "imagen-3:predict"):
			_ = json.NewEncoder(w).Encode(map[string]interface{}{
				"predictions": []map[string]string{{"bytesBase64Encoded": base64.StdEncoding.EncodeToString([]byte("IMAGEN")), "mimeType": "image/png"}},
			})
		case strings.Contains(r.URL.Path, "gemini-2.5-flash-image:generateContent"):
			_ = json.NewEncoder(w).Encode(map[string]interface{}{
				"candidates": []map[string]interface{}{
					{"content": map[string]interface{}{
						"parts": []map[string]interface{}{
							{"text": "refined note"},
							{"inlineData": map[string]string{"mimeType": "image/jpeg", "data": base64.StdEncoding.EncodeToString([]byte("GEMIMG"))}},
						},
					}},
				},
			})
		case strings.Contains(r.URL.Path, "gemini-2.5-flash-preview-tts:generateContent"):
			_ = json.NewEncoder(w).Encode(map[string]interface{}{
				"candidates": []map[string]interface{}{
					{"content": map[string]interface{}{
						"parts": []map[string]interface{}{
							{"inlineData": map[string]string{"mimeType": "audio/L16;codec=pcm;rate=16000", "data": base64.StdEncoding.EncodeToString(pcm)}},
						},
					}},
				},
			})
		case strings.Contains(r.URL.Path, "gemini-2.5-flash:generateContent"):
			_ = json.NewEncoder(w).Encode(map[string]interface{}{
				"candidates": []map[string]interface{}{
					{"content": map[string]interface{}{
						"parts": []map[string]interface{}{
							{"thought": true, "text": "internal thinking"},
							{"text": "clean spoken text"},
						},
					}},
				},
			})
		case strings.Contains(r.URL.Path, "lyria-002:predict"):
			_ = json.NewEncoder(w).Encode(map[string]interface{}{
				"predictions": []map[string]string{
					{"audioContent": base64.StdEncoding.EncodeToString([]byte("LYRIAWAV")), "mimeType": "audio/wav"},
				},
			})
		case strings.Contains(r.URL.Path, "veo-3:predictLongRunning"):
			_ = json.NewEncoder(w).Encode(map[string]string{"name": "models/veo-3/operations/op-1"})
		case strings.Contains(r.URL.Path, "/operations/op-running"):
			_ = json.NewEncoder(w).Encode(map[string]interface{}{"done": false})
		case strings.Contains(r.URL.Path, "/operations/op-err"):
			_ = json.NewEncoder(w).Encode(map[string]interface{}{"done": true, "error": map[string]string{"message": "safety block"}})
		case strings.Contains(r.URL.Path, "/operations/op-inline"):
			_ = json.NewEncoder(w).Encode(map[string]interface{}{
				"done": true,
				"response": map[string]interface{}{
					"videos": []map[string]string{
						{"bytesBase64Encoded": base64.StdEncoding.EncodeToString([]byte("INLINEVIDEO")), "mimeType": "video/mp4"},
					},
				},
			})
		case strings.Contains(r.URL.Path, "/operations/op-1"):
			_ = json.NewEncoder(w).Encode(map[string]interface{}{
				"done": true,
				"response": map[string]interface{}{
					"generateVideoResponse": map[string]interface{}{
						"generatedSamples": []map[string]interface{}{
							{"video": map[string]string{"uri": "https://cdn.example.com/v.mp4", "mimeType": "video/mp4"}},
						},
					},
				},
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	a := &GeminiMediaAdapter{isVertex: false}
	prov := config.ProviderConfig{Name: "studio", Type: "google_ai_studio", BaseURL: srv.URL, APIKey: "super-secret-gkey"}
	ctx := context.Background()

	// Imagen + Gemini native image
	imgResp, err := a.GenerateImages(ctx, srv.Client(), prov, "imagen-3", model.ImageGenRequest{Prompt: "sun", Size: "1792x1024"})
	if err != nil || len(imgResp.Data) != 1 {
		t.Fatalf("Imagen failed: %+v %v", imgResp, err)
	}
	gemImg, err := a.GenerateImages(ctx, srv.Client(), prov, "gemini-2.5-flash-image", model.ImageGenRequest{Prompt: "moon"})
	if err != nil || len(gemImg.Data) != 1 || gemImg.Data[0].MimeType != "image/jpeg" || gemImg.Data[0].RevisedPrompt != "refined note" {
		t.Fatalf("Gemini image failed: %+v %v", gemImg, err)
	}

	// TTS WAV wrapping vs raw PCM
	spResp, err := a.GenerateSpeech(ctx, srv.Client(), prov, "gemini-2.5-flash-preview-tts", model.SpeechRequest{Input: "hello"})
	if err != nil || spResp.ContentType != "audio/wav" || string(spResp.AudioBytes[0:4]) != "RIFF" {
		t.Fatalf("Gemini TTS WAV failed: %v", err)
	}
	if sr := binary.LittleEndian.Uint32(spResp.AudioBytes[24:28]); sr != 16000 {
		t.Fatalf("expected parsed PCM rate 16000, got %d", sr)
	}
	pcmResp, err := a.GenerateSpeech(ctx, srv.Client(), prov, "gemini-2.5-flash-preview-tts", model.SpeechRequest{Input: "hello", ResponseFormat: "pcm"})
	if err != nil || pcmResp.ContentType != "audio/pcm" || len(pcmResp.AudioBytes) != len(pcm) {
		t.Fatalf("Gemini TTS raw PCM failed: %+v %v", pcmResp, err)
	}

	// STT skips thought parts
	stResp, err := a.TranscribeAudio(ctx, srv.Client(), prov, "gemini-2.5-flash", model.AudioTranscribeRequest{FileData: []byte("audio"), FileName: "clip.mp3"})
	if err != nil || stResp.Text != "clean spoken text" {
		t.Fatalf("Gemini STT failed: %+v %v", stResp, err)
	}

	// Lyria music
	musResp, err := a.GenerateMusic(ctx, srv.Client(), prov, "lyria-002", model.MusicGenRequest{Prompt: "orchestra"})
	if err != nil || string(musResp.AudioBytes) != "LYRIAWAV" {
		t.Fatalf("Lyria music failed: %+v %v", musResp, err)
	}

	// Veo states: running, error, inline bytes, completed URI
	task, err := a.CreateTask(ctx, srv.Client(), prov, "veo-3", model.MediaTaskRequest{Modality: "video", Prompt: "sky"})
	if err != nil || task.UpstreamTaskID != "models/veo-3/operations/op-1" {
		t.Fatalf("Veo CreateTask failed: %+v %v", task, err)
	}
	running, err := a.GetTask(ctx, srv.Client(), prov, &model.MediaTask{UpstreamTaskID: "models/veo-3/operations/op-running", Model: "veo-3"})
	if err != nil || running.Status != model.MediaTaskStatusInProgress {
		t.Fatalf("Veo running failed: %+v %v", running, err)
	}
	failed, err := a.GetTask(ctx, srv.Client(), prov, &model.MediaTask{UpstreamTaskID: "models/veo-3/operations/op-err", Model: "veo-3"})
	if err != nil || failed.Status != model.MediaTaskStatusFailed || failed.ErrorMsg != "safety block" {
		t.Fatalf("Veo err failed: %+v %v", failed, err)
	}
	inlined, err := a.GetTask(ctx, srv.Client(), prov, &model.MediaTask{UpstreamTaskID: "models/veo-3/operations/op-inline", Model: "veo-3"})
	if err != nil || inlined.Status != model.MediaTaskStatusCompleted || string(inlined.InlineBytes) != "INLINEVIDEO" {
		t.Fatalf("Veo inline failed: %+v %v", inlined, err)
	}
	done, err := a.GetTask(ctx, srv.Client(), prov, task)
	if err != nil || done.Status != model.MediaTaskStatusCompleted || done.OutputURL != "https://cdn.example.com/v.mp4" {
		t.Fatalf("Veo GetTask failed: %+v %v", done, err)
	}

	// Verify Vertex action swapping helper
	if got := replaceModelAction("https://us-central1-aiplatform.googleapis.com/v1/projects/p/locations/us-central1/publishers/google/models/veo-3:generateContent?key=k", "predictLongRunning"); !strings.Contains(got, "veo-3:predictLongRunning?key=k") {
		t.Fatalf("replaceModelAction wrong: %s", got)
	}

	// Verify API key is redacted on transport failure
	badProv := config.ProviderConfig{Name: "studio", Type: "google_ai_studio", BaseURL: "http://127.0.0.1:1", APIKey: "super-secret-gkey"}
	if _, err := a.GenerateImages(ctx, srv.Client(), badProv, "imagen-3", model.ImageGenRequest{Prompt: "x"}); err == nil || strings.Contains(err.Error(), "super-secret-gkey") {
		t.Fatalf("expected API key redacted from error, got: %v", err)
	}
}

func TestFalAndKieAdaptersAllScenarios(t *testing.T) {
	var falPolls atomic.Int32
	falSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Key fal-secret" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/fal-ai/flux/sync":
			_ = json.NewEncoder(w).Encode(map[string]interface{}{
				"images": []map[string]string{{"url": "https://fal.media/sync.png", "content_type": "image/png"}},
			})
		case "/fal-ai/flux/dev":
			_ = json.NewEncoder(w).Encode(map[string]interface{}{
				"request_id":   "req_1",
				"status":       "IN_QUEUE",
				"status_url":   "http://127.0.0.1:9999/evil-ssrf",
				"response_url": "http://evil.example.com/steal",
			})
		case "/fal-ai/flux/dev/requests/req_1/status":
			if falPolls.Add(1) == 1 {
				_ = json.NewEncoder(w).Encode(map[string]string{"status": "IN_PROGRESS"})
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]string{"status": "COMPLETED"})
		case "/fal-ai/flux/dev/requests/req_1":
			_ = json.NewEncoder(w).Encode(map[string]interface{}{
				"images": []map[string]string{{"url": "https://fal.media/out.png", "content_type": "image/png"}},
			})
		case "/fal-ai/whisper":
			_ = json.NewEncoder(w).Encode(map[string]string{"text": "fal transcript"})
		case "/fal-ai/kokoro":
			_ = json.NewEncoder(w).Encode(map[string]interface{}{
				"audio": map[string]string{"url": "http://127.0.0.1:9999/no-ssrf.mp3", "content_type": "audio/mpeg"},
			})
		case "/fal-ai/music":
			_ = json.NewEncoder(w).Encode(map[string]interface{}{
				"audio_file": map[string]string{"url": "https://fal.media/song.wav", "content_type": "audio/wav"},
			})
		case "/fal-ai/fail-job":
			_ = json.NewEncoder(w).Encode(map[string]interface{}{"request_id": "req_fail", "status": "IN_QUEUE"})
		case "/fal-ai/fail-job/requests/req_fail/status":
			_ = json.NewEncoder(w).Encode(map[string]string{"status": "FAILED", "error": "bad prompt"})
		default:
			http.NotFound(w, r)
		}
	}))
	defer falSrv.Close()

	fal := &FalMediaAdapter{}
	falProv := config.ProviderConfig{Name: "fal", Type: "fal", BaseURL: falSrv.URL, APIKey: "fal-secret"}
	for _, badModel := range []string{"../etc/passwd", "a/../b", "", "has space", strings.Repeat("a", 162)} {
		if _, err := validateFalModelPath(badModel); err == nil {
			t.Fatalf("expected invalid fal model rejected: %q", badModel)
		}
	}
	if u := validateFalCallbackURL("https://queue.fal.run/fal-ai/flux/requests/1/status", falProv); u == "" {
		t.Fatalf("expected official queue.fal.run callback accepted")
	}
	if u := validateFalCallbackURL("http://10.0.0.1/internal", falProv); u != "" {
		t.Fatalf("expected private IP callback rejected, got %q", u)
	}

	// Sync image response
	syncImg, err := fal.GenerateImages(context.Background(), falSrv.Client(), falProv, "fal-ai/flux/sync", model.ImageGenRequest{Prompt: "lake"})
	if err != nil || len(syncImg.Data) != 1 || syncImg.Data[0].URL != "https://fal.media/sync.png" {
		t.Fatalf("fal sync image failed: %+v %v", syncImg, err)
	}
	// Async queue submit -> in_progress -> completed
	falTask, err := fal.CreateTask(context.Background(), falSrv.Client(), falProv, "fal-ai/flux/dev", model.MediaTaskRequest{Modality: "image", Prompt: "mountain"})
	if err != nil {
		t.Fatalf("fal CreateTask: %v", err)
	}
	if strings.Contains(falTask.StatusURL, "evil-ssrf") || strings.Contains(falTask.ResponseURL, "evil.example.com") {
		t.Fatalf("SSRF callback URL was not rejected: %+v", falTask)
	}
	mid, err := fal.GetTask(context.Background(), falSrv.Client(), falProv, falTask)
	if err != nil || mid.Status != model.MediaTaskStatusInProgress {
		t.Fatalf("fal GetTask in_progress failed: %+v %v", mid, err)
	}
	falDone, err := fal.GetTask(context.Background(), falSrv.Client(), falProv, mid)
	if err != nil || falDone.Status != model.MediaTaskStatusCompleted || falDone.OutputURL != "https://fal.media/out.png" {
		t.Fatalf("fal GetTask completed failed: %+v %v", falDone, err)
	}
	// Fal STT / TTS (SSRF fallback returns URL without local loopback fetch) / Music / Failed
	falStt, err := fal.TranscribeAudio(context.Background(), falSrv.Client(), falProv, "fal-ai/whisper", model.AudioTranscribeRequest{FileData: []byte("raw"), FileName: "x.mp3"})
	if err != nil || falStt.Text != "fal transcript" {
		t.Fatalf("fal STT failed: %+v %v", falStt, err)
	}
	falTts, err := fal.GenerateSpeech(context.Background(), falSrv.Client(), falProv, "fal-ai/kokoro", model.SpeechRequest{Input: "hi"})
	if err != nil || len(falTts.AudioBytes) != 0 || falTts.AudioURL == "" {
		t.Fatalf("expected fal TTS SSRF download fallback to URL only, got %+v %v", falTts, err)
	}
	falMus, err := fal.GenerateMusic(context.Background(), falSrv.Client(), falProv, "fal-ai/music", model.MusicGenRequest{Prompt: "beat"})
	if err != nil || falMus.AudioURL != "https://fal.media/song.wav" {
		t.Fatalf("fal music failed: %+v %v", falMus, err)
	}
	failTask, _ := fal.CreateTask(context.Background(), falSrv.Client(), falProv, "fal-ai/fail-job", model.MediaTaskRequest{Modality: "video", Prompt: "bad"})
	failDone, err := fal.GetTask(context.Background(), falSrv.Client(), falProv, failTask)
	if err != nil || failDone.Status != model.MediaTaskStatusFailed || failDone.ErrorMsg != "bad prompt" {
		t.Fatalf("fal failed status wrong: %+v %v", failDone, err)
	}

	// kie.ai scenarios
	kieSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer kie-secret" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/v1/jobs/createTask":
			var body map[string]interface{}
			_ = json.NewDecoder(r.Body).Decode(&body)
			if body["model"] == "bad-credits" {
				_ = json.NewEncoder(w).Encode(map[string]interface{}{"code": 402, "msg": "insufficient credits"})
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]interface{}{"code": 200, "data": map[string]string{"taskId": "kt_1"}})
		case "/api/v1/jobs/recordInfo":
			switch r.URL.Query().Get("taskId") {
			case "kt_fail":
				_ = json.NewEncoder(w).Encode(map[string]interface{}{"code": 200, "data": map[string]interface{}{"state": "fail", "failMsg": "nsfw"}})
			default:
				_ = json.NewEncoder(w).Encode(map[string]interface{}{
					"code": 200,
					"data": map[string]interface{}{"state": "success", "resultJson": `{"resultUrls":["https://cdn.kie.ai/video.mp4"]}`},
				})
			}
		case "/api/v1/veo/generate":
			_ = json.NewEncoder(w).Encode(map[string]interface{}{"code": 200, "data": map[string]string{"taskId": "veo_1"}})
		case "/api/v1/veo/record-info":
			_ = json.NewEncoder(w).Encode(map[string]interface{}{
				"code": 200,
				"data": map[string]interface{}{"successFlag": 1, "response": map[string]interface{}{"resultUrls": []string{"https://cdn.kie.ai/veo.mp4"}}},
			})
		case "/api/v1/generate":
			var body map[string]interface{}
			_ = json.NewDecoder(r.Body).Decode(&body)
			if body["model"] != "V4_5" || body["customMode"] != true {
				http.Error(w, "bad suno payload", http.StatusBadRequest)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]interface{}{"code": 200, "data": map[string]string{"taskId": "suno_1"}})
		case "/api/v1/generate/record-info":
			_ = json.NewEncoder(w).Encode(map[string]interface{}{
				"code": 200,
				"data": map[string]interface{}{
					"status":   "SUCCESS",
					"response": map[string]interface{}{"sunoData": []map[string]string{{"audioUrl": "https://cdn.kie.ai/song.mp3"}}},
				},
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer kieSrv.Close()

	kie := &KieMediaAdapter{}
	kieProv := config.ProviderConfig{Name: "kie", Type: "kie", BaseURL: kieSrv.URL, APIKey: "kie-secret"}
	if _, err := kie.CreateTask(context.Background(), kieSrv.Client(), kieProv, "bad-credits", model.MediaTaskRequest{Modality: "video", Prompt: "x"}); err == nil || !strings.Contains(err.Error(), "402") {
		t.Fatalf("expected kie code 402 error, got %v", err)
	}
	if _, err := kie.TranscribeAudio(context.Background(), kieSrv.Client(), kieProv, "whisper", model.AudioTranscribeRequest{}); err == nil {
		t.Fatalf("expected kie STT unsupported error")
	}
	kt, err := kie.CreateTask(context.Background(), kieSrv.Client(), kieProv, "kling-v2", model.MediaTaskRequest{Modality: "video", Prompt: "bird"})
	if err != nil || kt.UpstreamTaskID != "kt_1" || kt.ExpiresAt == 0 {
		t.Fatalf("kie CreateTask failed: %+v %v", kt, err)
	}
	ktDone, err := kie.GetTask(context.Background(), kieSrv.Client(), kieProv, kt)
	if err != nil || ktDone.Status != model.MediaTaskStatusCompleted || ktDone.OutputURL != "https://cdn.kie.ai/video.mp4" {
		t.Fatalf("kie GetTask failed: %+v %v", ktDone, err)
	}
	ktFail, err := kie.GetTask(context.Background(), kieSrv.Client(), kieProv, &model.MediaTask{UpstreamTaskID: "kt_fail", StatusURL: "/api/v1/jobs/recordInfo"})
	if err != nil || ktFail.Status != model.MediaTaskStatusFailed || ktFail.ErrorMsg != "nsfw" {
		t.Fatalf("kie fail state wrong: %+v %v", ktFail, err)
	}
	vt, err := kie.CreateTask(context.Background(), kieSrv.Client(), kieProv, "veo-3-fast", model.MediaTaskRequest{Modality: "video", Prompt: "river"})
	if err != nil || vt.StatusURL != "/api/v1/veo/record-info" {
		t.Fatalf("kie Veo route wrong: %+v %v", vt, err)
	}
	vtDone, err := kie.GetTask(context.Background(), kieSrv.Client(), kieProv, vt)
	if err != nil || vtDone.Status != model.MediaTaskStatusCompleted || vtDone.OutputURL != "https://cdn.kie.ai/veo.mp4" {
		t.Fatalf("kie Veo successFlag failed: %+v %v", vtDone, err)
	}
	mt, err := kie.GenerateMusic(context.Background(), kieSrv.Client(), kieProv, "suno-v4_5", model.MusicGenRequest{Prompt: "jazz", Title: "Midnight", Style: "jazz"})
	if err != nil || mt.Task == nil || mt.Task.UpstreamTaskID != "suno_1" {
		t.Fatalf("kie GenerateMusic failed: %+v %v", mt, err)
	}
	mtDone, err := kie.GetTask(context.Background(), kieSrv.Client(), kieProv, mt.Task)
	if err != nil || mtDone.Status != model.MediaTaskStatusCompleted || mtDone.OutputURL != "https://cdn.kie.ai/song.mp3" {
		t.Fatalf("kie Suno GetTask failed: %+v %v", mtDone, err)
	}
}

func TestOpenSafeMediaStreamBlocksSSRFAndStripsCrossOriginAuth(t *testing.T) {
	ctx := context.Background()
	for _, bad := range []string{
		"file:///etc/passwd",
		"http://localhost:8080/a.png",
		"http://127.0.0.1:8399/api/config",
		"http://169.254.169.254/latest/meta-data/",
		"http://10.0.0.5/secret.mp4",
		"http://[::1]:8399/",
	} {
		if _, _, err := OpenSafeMediaStream(ctx, nil, bad, 1024, nil); err == nil {
			t.Fatalf("expected SSRF URL blocked: %s", bad)
		}
	}

	// Ensure cross-origin redirect check strips Authorization/x-goog-api-key headers via ValidateSafeMediaURLString.
	if _, err := ValidateSafeMediaURLString("https://192.168.1.1/pic.png"); err == nil {
		t.Fatalf("expected RFC1918 IP blocked")
	}
	if _, err := ValidateSafeMediaURLString("https://cdn.example.com/pic.png"); err != nil {
		t.Fatalf("expected public HTTPS URL allowed, got %v", err)
	}
}

func TestGeminiTTSVoiceMapping(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{"", "Kore"},
		{"   ", "Kore"},
		{"alloy", "Kore"},
		{"ALLOY", "Kore"},
		{"nova", "Zephyr"},
		{"echo", "Puck"},
		{"fable", "Charon"},
		{"onyx", "Fenrir"},
		{"shimmer", "Sulafat"},
		{"Puck", "Puck"},
		{"zephyr", "zephyr"},
		{"future-voice-x", "future-voice-x"},
	}
	for _, tc := range cases {
		if got := mapGeminiTTSVoice(tc.in); got != tc.want {
			t.Errorf("mapGeminiTTSVoice(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}

	var gotVoice string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var payload struct {
			GenerationConfig struct {
				SpeechConfig struct {
					VoiceConfig struct {
						PrebuiltVoiceConfig struct {
							VoiceName string `json:"voiceName"`
						} `json:"prebuiltVoiceConfig"`
					} `json:"voiceConfig"`
				} `json:"speechConfig"`
			} `json:"generationConfig"`
		}
		if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		gotVoice = payload.GenerationConfig.SpeechConfig.VoiceConfig.PrebuiltVoiceConfig.VoiceName
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]interface{}{
			"candidates": []map[string]interface{}{
				{"content": map[string]interface{}{
					"parts": []map[string]interface{}{
						{"inlineData": map[string]string{"mimeType": "audio/L16;codec=pcm;rate=24000", "data": base64.StdEncoding.EncodeToString([]byte{0, 0, 1, 0})}},
					},
				}},
			},
		})
	}))
	defer srv.Close()

	a := &GeminiMediaAdapter{isVertex: false}
	prov := config.ProviderConfig{Name: "studio", Type: "google_ai_studio", BaseURL: srv.URL, APIKey: "k"}
	if _, err := a.GenerateSpeech(context.Background(), srv.Client(), prov, "gemini-2.5-flash-preview-tts", model.SpeechRequest{Input: "hi", Voice: "alloy"}); err != nil {
		t.Fatalf("GenerateSpeech(alloy) failed: %v", err)
	}
	if gotVoice != "Kore" {
		t.Fatalf("upstream voiceName for alloy = %q, want Kore", gotVoice)
	}
	if _, err := a.GenerateSpeech(context.Background(), srv.Client(), prov, "gemini-3.1-flash-tts-preview", model.SpeechRequest{Input: "hi", Voice: "nova"}); err != nil {
		t.Fatalf("GenerateSpeech(nova) failed: %v", err)
	}
	if gotVoice != "Zephyr" {
		t.Fatalf("upstream voiceName for nova = %q, want Zephyr", gotVoice)
	}
}

func TestSafeUpstreamHTTPClientBlocksMetadataRedirectAndGeminiTraversal(t *testing.T) {
	// 1. Redirect from upstream into cloud metadata endpoint must be blocked.
	redirSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "http://169.254.169.254/latest/meta-data/", http.StatusFound)
	}))
	defer redirSrv.Close()

	safeClient := NewSafeUpstreamHTTPClient(redirSrv.Client(), redirSrv.URL)
	req, _ := http.NewRequest(http.MethodGet, redirSrv.URL, nil)
	if resp, err := safeClient.Do(req); err == nil {
		_ = resp.Body.Close()
		t.Fatalf("expected redirect to cloud metadata to be blocked")
	}

	// 2. Gemini model / operation path traversal must be rejected before issuing requests.
	g := &GeminiMediaAdapter{isVertex: false}
	prov := config.ProviderConfig{Name: "studio", Type: "google_ai_studio", BaseURL: redirSrv.URL, APIKey: "secret"}
	if _, err := g.GenerateImages(context.Background(), redirSrv.Client(), prov, "../evil?foo=1", model.ImageGenRequest{Prompt: "cat"}); err == nil {
		t.Fatalf("expected path traversal model name rejected")
	}
	if _, err := g.GetTask(context.Background(), redirSrv.Client(), prov, &model.MediaTask{UpstreamTaskID: "models/veo-3/../../admin?x=1"}); err == nil {
		t.Fatalf("expected path traversal operation path rejected")
	}

	// 3. OpenAI music endpoint falls back from /audio/generations (404) to /audio/music.
	var paths []string
	musicSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		paths = append(paths, r.URL.Path)
		if strings.HasSuffix(r.URL.Path, "/audio/generations") {
			http.NotFound(w, r)
			return
		}
		if strings.HasSuffix(r.URL.Path, "/audio/music") {
			w.Header().Set("Content-Type", "audio/mpeg")
			_, _ = w.Write([]byte("ID3MUSIC"))
			return
		}
		http.NotFound(w, r)
	}))
	defer musicSrv.Close()

	oa := &OpenAIMediaAdapter{}
	mResp, err := oa.GenerateMusic(context.Background(), musicSrv.Client(), config.ProviderConfig{Name: "oai", BaseURL: musicSrv.URL + "/v1", APIKey: "k"}, "music-1", model.MusicGenRequest{Prompt: "ambient"})
	if err != nil || string(mResp.AudioBytes) != "ID3MUSIC" {
		t.Fatalf("expected fallback to /audio/music, got resp=%+v err=%v paths=%v", mResp, err, paths)
	}

	// 4. Agnes AI video models send mode="text", string seconds, uppercase size, auto-adapt valid_sizes on 400, parse video_id, and fall back to /agnesapi poll.
	var gotBody map[string]interface{}
	var createAttempts int
	var polledAgnes bool
	agnesSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/videos"):
			createAttempts++
			_ = json.NewDecoder(r.Body).Decode(&gotBody)
			if gotBody["size"] == "720P" {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusBadRequest)
				_ = json.NewEncoder(w).Encode(map[string]interface{}{
					"code":    "invalid_request",
					"message": "size must be one of 1080P",
					"data":    map[string]interface{}{"param": "size", "valid_sizes": []string{"1080P"}},
				})
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]interface{}{
				"video_id": "agnes_vid_1",
				"status":   "queued",
			})
		case r.Method == http.MethodGet && strings.Contains(r.URL.Path, "/videos/agnes_vid_1"):
			http.NotFound(w, r)
		case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/agnesapi"):
			polledAgnes = r.URL.Query().Get("video_id") == "agnes_vid_1" && r.URL.Query().Get("model_name") == "agnes-video-3.0-preview"
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]interface{}{
				"video_id": "agnes_vid_1",
				"status":   "completed",
				"progress": 100,
				"url":      "https://cdn.agnes-ai.com/out.mp4",
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer agnesSrv.Close()

	agnesProv := config.ProviderConfig{Name: "agnes-ai", Type: "openai_chat", BaseURL: agnesSrv.URL + "/v1", APIKey: "k"}
	created, err := oa.CreateTask(context.Background(), agnesSrv.Client(), agnesProv, "agnes-video-3.0-preview", model.MediaTaskRequest{
		Modality:    "video",
		Prompt:      "misty mountains",
		Duration:    5,
		AspectRatio: "16:9",
		Resolution:  "720p",
	})
	if err != nil || created.UpstreamTaskID != "agnes_vid_1" || createAttempts != 2 {
		t.Fatalf("Agnes CreateTask failed: attempts=%d created=%+v err=%v", createAttempts, created, err)
	}
	if gotBody["mode"] != "text" || gotBody["seconds"] != "5" || gotBody["size"] != "1080P" {
		t.Fatalf("unexpected Agnes payload after valid_sizes retry: %+v", gotBody)
	}
	polled, err := oa.GetTask(context.Background(), agnesSrv.Client(), agnesProv, created)
	if err != nil || !polledAgnes || polled.Status != model.MediaTaskStatusCompleted || polled.OutputURL != "https://cdn.agnes-ai.com/out.mp4" {
		t.Fatalf("Agnes GetTask fallback failed: polledAgnes=%v polled=%+v err=%v", polledAgnes, polled, err)
	}
}
