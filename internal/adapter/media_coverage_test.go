package adapter

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/open-free-llm-api/lapwing/internal/config"
	"github.com/open-free-llm-api/lapwing/internal/model"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}

func TestMediaRegistryAndHelpers(t *testing.T) {
	reg := NewMediaRegistry()
	for _, k := range []string{"openai_compatible", "openai_chat", "google_ai_studio", "gcp_vertex_ai", "fal", "fal_ai", "kie", "kie_ai", "replicate", "seeapi", "see_api"} {
		if reg[k] == nil {
			t.Fatalf("NewMediaRegistry missing adapter for %q", k)
		}
	}

	mediaOnly := map[string]bool{
		"fal": true, "fal_ai": true, "kie": true, "kie_ai": true,
		"replicate": true, "seeapi": false, "see_api": false,
		"openai_chat": false, "google_ai_studio": false, "gcp_vertex_ai": false, "": false,
	}
	for pt, want := range mediaOnly {
		if got := IsMediaOnlyProviderType(pt); got != want {
			t.Errorf("IsMediaOnlyProviderType(%q) = %v, want %v", pt, got, want)
		}
	}

	chatReg := NewRegistry()
	for _, k := range []string{"seeapi", "see_api"} {
		if chatReg[k] == nil {
			t.Fatalf("NewRegistry missing chat adapter for %q", k)
		}
	}
	if got := resolveChatCompletionsURL(resolveProviderChatBaseURL(config.ProviderConfig{Type: "seeapi"})); got != "https://api.seeapi.com/v1/chat/completions" {
		t.Fatalf("seeapi default chat URL = %q", got)
	}
	if got := resolveChatCompletionsURL(resolveProviderChatBaseURL(config.ProviderConfig{Type: "seeapi", BaseURL: "https://api.seeapi.com"})); got != "https://api.seeapi.com/v1/chat/completions" {
		t.Fatalf("seeapi root chat URL = %q", got)
	}

	ctCases := map[string]string{
		"mp3": "audio/mpeg", "mpeg": "audio/mpeg", "wav": "audio/wav", "wave": "audio/wav",
		"ogg": "audio/ogg", "opus": "audio/ogg", "aac": "audio/aac", "flac": "audio/flac",
		"pcm": "audio/pcm", "unknown": "audio/mpeg",
	}
	for fmtName, want := range ctCases {
		if got := AudioFormatToContentType(fmtName); got != want {
			t.Errorf("AudioFormatToContentType(%q) = %q, want %q", fmtName, got, want)
		}
	}
}

func TestOpenSafeMediaStreamAndFetchBytes(t *testing.T) {
	ctx := context.Background()

	// 1. Normal stream + Content-Type fallback from URI when server sends octet-stream.
	okClient := &http.Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": []string{"application/octet-stream"}},
				Body:       io.NopCloser(strings.NewReader("PNGDATA")),
				Request:    r,
			}, nil
		}),
	}
	data, ct, err := FetchSafeMediaBytes(ctx, okClient, "https://cdn.example.com/out.png", 64, map[string]string{"Authorization": "Bearer secret"})
	if err != nil {
		t.Fatalf("FetchSafeMediaBytes ok failed: %v", err)
	}
	if string(data) != "PNGDATA" || ct != "image/png" {
		t.Fatalf("unexpected result: ct=%q data=%q", ct, string(data))
	}

	// 2. Cross-origin redirect must strip Authorization and x-goog-api-key.
	var secondAuth, secondGoogKey string
	crossClient := &http.Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			if r.URL.Host == "cdn.example.com" {
				return &http.Response{
					StatusCode: http.StatusFound,
					Header:     http.Header{"Location": []string{"https://storage.other.example/file.mp4"}},
					Body:       io.NopCloser(strings.NewReader("")),
					Request:    r,
				}, nil
			}
			secondAuth = r.Header.Get("Authorization")
			secondGoogKey = r.Header.Get("x-goog-api-key")
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": []string{"video/mp4"}},
				Body:       io.NopCloser(strings.NewReader("VID")),
				Request:    r,
			}, nil
		}),
	}
	if _, _, err := FetchSafeMediaBytes(ctx, crossClient, "https://cdn.example.com/start.mp4", 64, map[string]string{
		"Authorization":  "Bearer top-secret",
		"x-goog-api-key": "g-secret",
	}); err != nil {
		t.Fatalf("cross-origin redirect failed: %v", err)
	}
	if secondAuth != "" || secondGoogKey != "" {
		t.Fatalf("cross-origin redirect leaked secrets: auth=%q goog=%q", secondAuth, secondGoogKey)
	}

	// 3. Same-origin redirect keeps Authorization.
	var sameOriginAuth string
	sameClient := &http.Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			if r.URL.Path == "/step1" {
				return &http.Response{
					StatusCode: http.StatusFound,
					Header:     http.Header{"Location": []string{"https://cdn.example.com/step2"}},
					Body:       io.NopCloser(strings.NewReader("")),
					Request:    r,
				}, nil
			}
			sameOriginAuth = r.Header.Get("Authorization")
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": []string{"audio/mpeg"}},
				Body:       io.NopCloser(strings.NewReader("MP3")),
				Request:    r,
			}, nil
		}),
	}
	if _, _, err := FetchSafeMediaBytes(ctx, sameClient, "https://cdn.example.com/step1", 64, map[string]string{"Authorization": "Bearer keep"}); err != nil {
		t.Fatalf("same-origin redirect failed: %v", err)
	}
	if sameOriginAuth != "Bearer keep" {
		t.Fatalf("same-origin redirect should preserve Authorization, got %q", sameOriginAuth)
	}

	// 4. Redirect to internal host must be blocked.
	ssrfRedirClient := &http.Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			return &http.Response{
				StatusCode: http.StatusFound,
				Header:     http.Header{"Location": []string{"http://127.0.0.1:8399/api/config"}},
				Body:       io.NopCloser(strings.NewReader("")),
				Request:    r,
			}, nil
		}),
	}
	if _, _, err := OpenSafeMediaStream(ctx, ssrfRedirClient, "https://cdn.example.com/redir", 64, nil); err == nil {
		t.Fatalf("expected SSRF redirect blocked")
	}

	// 5. Too many redirects rejected.
	loopClient := &http.Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			return &http.Response{
				StatusCode: http.StatusFound,
				Header:     http.Header{"Location": []string{"https://cdn.example.com/loop"}},
				Body:       io.NopCloser(strings.NewReader("")),
				Request:    r,
			}, nil
		}),
	}
	if _, _, err := OpenSafeMediaStream(ctx, loopClient, "https://cdn.example.com/loop", 64, nil); err == nil || !strings.Contains(err.Error(), "too many redirects") {
		t.Fatalf("expected too many redirects error, got %v", err)
	}

	// 6. Non-2xx returns upstream error.
	errClient := &http.Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			return &http.Response{
				StatusCode: http.StatusNotFound,
				Header:     http.Header{"Content-Type": []string{"text/plain"}},
				Body:       io.NopCloser(strings.NewReader("missing")),
				Request:    r,
			}, nil
		}),
	}
	if _, _, err := OpenSafeMediaStream(ctx, errClient, "https://cdn.example.com/missing.png", 64, nil); err == nil || !strings.Contains(err.Error(), "404") {
		t.Fatalf("expected HTTP 404 error, got %v", err)
	}

	// 7. Bounded reader rejects streams exceeding maxBytes.
	bigClient := &http.Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": []string{"image/png"}},
				Body:       io.NopCloser(bytes.NewReader(bytes.Repeat([]byte("A"), 200))),
				Request:    r,
			}, nil
		}),
	}
	if _, _, err := FetchSafeMediaBytes(ctx, bigClient, "https://cdn.example.com/big.png", 100, nil); err == nil || !strings.Contains(err.Error(), "exceeds max size") {
		t.Fatalf("expected max size error, got %v", err)
	}
}

func TestFalKieGeminiFetchAndPollBranches(t *testing.T) {
	ctx := context.Background()

	// Empty output URL + SSRF checks for Fal, Kie, Gemini FetchTaskContent.
	fal := &FalMediaAdapter{}
	kie := &KieMediaAdapter{}
	gem := &GeminiMediaAdapter{}
	for name, fn := range map[string]func(*model.MediaTask) (io.ReadCloser, string, error){
		"fal": func(tk *model.MediaTask) (io.ReadCloser, string, error) {
			return fal.FetchTaskContent(ctx, nil, config.ProviderConfig{}, tk)
		},
		"kie": func(tk *model.MediaTask) (io.ReadCloser, string, error) {
			return kie.FetchTaskContent(ctx, nil, config.ProviderConfig{}, tk)
		},
		"gemini": func(tk *model.MediaTask) (io.ReadCloser, string, error) {
			return gem.FetchTaskContent(ctx, nil, config.ProviderConfig{}, tk)
		},
	} {
		if _, _, err := fn(&model.MediaTask{}); err == nil {
			t.Errorf("%s FetchTaskContent empty URL should fail", name)
		}
		if _, _, err := fn(&model.MediaTask{OutputURL: "http://127.0.0.1:9999/x.mp4"}); err == nil {
			t.Errorf("%s FetchTaskContent SSRF URL should fail", name)
		}
	}

	// Fal pollSync: completes, fails, and times out cleanly.
	var falState atomic.Int32
	falSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if strings.HasSuffix(r.URL.Path, "/status") {
			switch falState.Load() {
			case 0:
				_ = json.NewEncoder(w).Encode(map[string]string{"status": "COMPLETED"})
			case 1:
				_ = json.NewEncoder(w).Encode(map[string]string{"status": "FAILED", "error": "bad prompt"})
			default:
				_ = json.NewEncoder(w).Encode(map[string]string{"status": "IN_PROGRESS"})
			}
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]interface{}{
			"images": []map[string]string{{"url": "https://cdn.example.com/fal.png", "content_type": "image/png"}},
		})
	}))
	defer falSrv.Close()
	falProv := config.ProviderConfig{Name: "fal", Type: "fal", BaseURL: falSrv.URL, APIKey: "fk"}
	task := &model.MediaTask{Model: "fal-ai/flux/dev", UpstreamTaskID: "req_1", StatusURL: falSrv.URL + "/status", ResponseURL: falSrv.URL + "/resp"}
	if raw, done, err := fal.pollSync(ctx, falSrv.Client(), falProv, task, 2*time.Second); err != nil || done.Status != model.MediaTaskStatusCompleted || len(raw) == 0 {
		t.Fatalf("fal pollSync complete failed: done=%+v err=%v", done, err)
	}
	falState.Store(1)
	if _, _, err := fal.pollSync(ctx, falSrv.Client(), falProv, task, 2*time.Second); err == nil || !strings.Contains(err.Error(), "bad prompt") {
		t.Fatalf("fal pollSync fail branch unexpected: %v", err)
	}
	falState.Store(2)
	if _, pending, err := fal.pollSync(ctx, falSrv.Client(), falProv, task, 50*time.Millisecond); err != nil || pending.Status != model.MediaTaskStatusInProgress {
		t.Fatalf("fal pollSync timeout should return in-flight task, got %+v %v", pending, err)
	}

	// extractFalOutputIntoTask for image, video, audio shapes.
	tkImg := &model.MediaTask{Modality: "image"}
	extractFalOutputIntoTask([]byte(`{"images":[{"url":"https://cdn.example.com/i.png","content_type":"image/png"}]}`), tkImg)
	if tkImg.OutputURL != "https://cdn.example.com/i.png" {
		t.Fatalf("extractFalOutputIntoTask image failed: %+v", tkImg)
	}
	tkVid := &model.MediaTask{Modality: "video"}
	extractFalOutputIntoTask([]byte(`{"video":{"url":"https://cdn.example.com/v.mp4","content_type":"video/mp4"}}`), tkVid)
	if tkVid.OutputURL != "https://cdn.example.com/v.mp4" {
		t.Fatalf("extractFalOutputIntoTask video failed: %+v", tkVid)
	}
	tkAud := &model.MediaTask{Modality: "music"}
	extractFalOutputIntoTask([]byte(`{"audio":{"url":"https://cdn.example.com/a.mp3","content_type":"audio/mpeg"}}`), tkAud)
	if tkAud.OutputURL != "https://cdn.example.com/a.mp3" {
		t.Fatalf("extractFalOutputIntoTask audio failed: %+v", tkAud)
	}

	// Kie GenerateImages + GenerateSpeech.
	var kieMode atomic.Int32
	kieSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/api/v1/jobs/createTask" {
			if kieMode.Load() == 2 {
				http.Error(w, "bad request", http.StatusBadRequest)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]interface{}{"code": 200, "data": map[string]string{"taskId": "kt_1"}})
			return
		}
		if r.URL.Path == "/api/v1/jobs/recordInfo" {
			if kieMode.Load() == 1 {
				_ = json.NewEncoder(w).Encode(map[string]interface{}{"code": 200, "data": map[string]string{"state": "fail", "failMsg": "nsfw"}})
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]interface{}{
				"code": 200,
				"data": map[string]string{"state": "success", "resultJson": `{"resultUrls":["https://cdn.example.com/kie.png"]}`},
			})
			return
		}
		http.NotFound(w, r)
	}))
	defer kieSrv.Close()
	kieProv := config.ProviderConfig{Name: "kie", Type: "kie", BaseURL: kieSrv.URL, APIKey: "kk"}
	imgResp, err := kie.GenerateImages(ctx, kieSrv.Client(), kieProv, "nano-banana", model.ImageGenRequest{Prompt: "cat", Size: "1024x1024", NegativePrompt: "blur", ImageURL: "https://cdn.example.com/ref.png"})
	if err != nil || len(imgResp.Data) != 1 || imgResp.Data[0].URL != "https://cdn.example.com/kie.png" {
		t.Fatalf("kie GenerateImages failed: resp=%+v err=%v", imgResp, err)
	}
	kieMode.Store(1)
	if _, err := kie.GenerateImages(ctx, kieSrv.Client(), kieProv, "nano-banana", model.ImageGenRequest{Prompt: "cat"}); err == nil || !strings.Contains(err.Error(), "nsfw") {
		t.Fatalf("expected kie image fail error, got %v", err)
	}
	kieMode.Store(0)
	spResp, err := kie.GenerateSpeech(ctx, kieSrv.Client(), kieProv, "kie-tts", model.SpeechRequest{Input: "hello", Voice: "v1", Language: "en"})
	if err != nil || spResp.Task == nil || spResp.Task.UpstreamTaskID != "kt_1" {
		t.Fatalf("kie GenerateSpeech failed: resp=%+v err=%v", spResp, err)
	}
	kieMode.Store(2)
	if _, err := kie.GenerateSpeech(ctx, kieSrv.Client(), kieProv, "kie-tts", model.SpeechRequest{Input: "hello"}); err == nil {
		t.Fatalf("expected kie GenerateSpeech HTTP error")
	}

	// Replicate error & prediction helpers.
	if s := extractReplicateError([]byte(`null`)); s != "" {
		t.Fatalf("expected empty for null, got %q", s)
	}
	if s := extractReplicateError([]byte(`"boom"`)); s != "boom" {
		t.Fatalf("expected string error, got %q", s)
	}
	if s := extractReplicateError([]byte(`{"detail":"rate limited"}`)); s != "rate limited" {
		t.Fatalf("expected detail error, got %q", s)
	}
	if s := extractReplicateError([]byte(`{"message":"bad"}`)); s != "bad" {
		t.Fatalf("expected message error, got %q", s)
	}
	if s := extractReplicateError([]byte(`123`)); s != "123" {
		t.Fatalf("expected fallback raw error, got %q", s)
	}
	tkRep := predictionToMediaTask("rep", "m", "video", "p", &replicatePrediction{
		ID: "pred_1", Status: "succeeded", Output: json.RawMessage(`["https://cdn.example.com/r.mp4"]`),
	})
	if tkRep.Status != model.MediaTaskStatusCompleted || tkRep.VideoURL != "https://cdn.example.com/r.mp4" {
		t.Fatalf("predictionToMediaTask unexpected: %+v", tkRep)
	}
	// Ensure unused errors import isn't flagged.
	_ = errors.New
}
