package adapter

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/open-free-llm-api/lapwing/internal/config"
	"github.com/open-free-llm-api/lapwing/internal/model"
)

// routedClient sends cdn.example.com to a canned audio response and everything else to the real test server.
func routedClient(base *http.Client, cdnBody string) *http.Client {
	return &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		if r.URL.Host == "cdn.example.com" {
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": []string{"audio/mpeg"}},
				Body:       io.NopCloser(strings.NewReader(cdnBody)),
				Request:    r,
			}, nil
		}
		return base.Transport.RoundTrip(r)
	})}
}

func TestFalAdapterSyncQueueSpeechMusicAndTasks(t *testing.T) {
	ctx := context.Background()
	fal := &FalMediaAdapter{}
	var queueMode bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		path := r.URL.Path
		switch {
		case r.Method == http.MethodGet && strings.HasSuffix(path, "/status"):
			_ = json.NewEncoder(w).Encode(map[string]string{"status": "COMPLETED"})
		case r.Method == http.MethodGet && strings.Contains(path, "/requests/"):
			switch {
			case strings.Contains(path, "tts"):
				_ = json.NewEncoder(w).Encode(map[string]interface{}{"audio": map[string]string{"url": "https://cdn.example.com/s.mp3", "content_type": "audio/mpeg"}})
			case strings.Contains(path, "vid"):
				_ = json.NewEncoder(w).Encode(map[string]interface{}{"video": map[string]string{"url": "https://cdn.example.com/v.mp4", "content_type": "video/mp4"}})
			case strings.Contains(path, "stt"):
				_ = json.NewEncoder(w).Encode(map[string]string{"text": "queued transcript"})
			default:
				_ = json.NewEncoder(w).Encode(map[string]interface{}{"images": []map[string]string{{"url": "https://cdn.example.com/i.png", "content_type": "image/png"}}})
			}
		case r.Method == http.MethodPost:
			if queueMode {
				_ = json.NewEncoder(w).Encode(map[string]string{"request_id": "r1", "status": "IN_QUEUE"})
				return
			}
			switch {
			case strings.Contains(path, "tts"):
				_ = json.NewEncoder(w).Encode(map[string]interface{}{"audio": map[string]string{"url": "https://cdn.example.com/s.mp3"}})
			case strings.Contains(path, "music"):
				_ = json.NewEncoder(w).Encode(map[string]interface{}{"audio_file": map[string]string{"url": "https://cdn.example.com/m.mp3", "content_type": "audio/wav"}})
			case strings.Contains(path, "stt"):
				_ = json.NewEncoder(w).Encode(map[string]string{"text": "sync transcript"})
			case strings.Contains(path, "vid"):
				_ = json.NewEncoder(w).Encode(map[string]interface{}{"video": map[string]string{"url": "https://cdn.example.com/v.mp4"}})
			case strings.Contains(path, "badjson"):
				_, _ = w.Write([]byte("{broken"))
			case strings.Contains(path, "fail"):
				http.Error(w, "nope", http.StatusBadGateway)
			default:
				_ = json.NewEncoder(w).Encode(map[string]interface{}{"image": map[string]string{"url": "https://cdn.example.com/single.webp"}})
			}
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	prov := config.ProviderConfig{Name: "fal", Type: "fal", BaseURL: srv.URL, APIKey: "fk"}
	client := routedClient(srv.Client(), "AUDIOBYTES")
	seed := int64(7)
	speed := 1.1

	// Sync image (single "image" key) with extras and all optional params.
	img, err := fal.GenerateImages(ctx, client, prov, "fal-ai/flux/dev", model.ImageGenRequest{
		Prompt: "cat", N: 2, Size: "1792x1024", NegativePrompt: "blur", ImageURL: "https://cdn.example.com/ref.png", Seed: &seed,
		Extra: map[string]interface{}{"guidance_scale": 3.5, "prompt": "ignored"},
	})
	if err != nil || len(img.Data) != 1 || img.Data[0].URL != "https://cdn.example.com/single.webp" {
		t.Fatalf("sync fal image: %+v %v", img, err)
	}
	if _, err := fal.GenerateImages(ctx, client, prov, "../bad", model.ImageGenRequest{Prompt: "x"}); err == nil {
		t.Fatalf("expected invalid model path rejected")
	}
	if _, err := fal.GenerateImages(ctx, client, prov, "fal-ai/fail", model.ImageGenRequest{Prompt: "x"}); err == nil || !strings.Contains(err.Error(), "502") {
		t.Fatalf("expected upstream 502, got %v", err)
	}
	if _, err := fal.GenerateImages(ctx, client, prov, "fal-ai/badjson", model.ImageGenRequest{Prompt: "x"}); err == nil {
		t.Fatalf("expected invalid JSON error")
	}

	// Sync TTS downloads bytes; sync music returns URL; sync STT; sync video task.
	sp, err := fal.GenerateSpeech(ctx, client, prov, "fal-ai/tts", model.SpeechRequest{Input: "hi", Voice: "v", Speed: &speed, ResponseFormat: "mp3", Extra: map[string]interface{}{"lang": "en"}})
	if err != nil || string(sp.AudioBytes) != "AUDIOBYTES" || sp.AudioURL == "" {
		t.Fatalf("sync fal speech: %+v %v", sp, err)
	}
	mu, err := fal.GenerateMusic(ctx, client, prov, "fal-ai/music", model.MusicGenRequest{Prompt: "calm", NegativePrompt: "x", Duration: 10, Seed: &seed, Extra: map[string]interface{}{"k": 1}})
	if err != nil || mu.AudioURL != "https://cdn.example.com/m.mp3" || mu.ContentType != "audio/wav" {
		t.Fatalf("sync fal music: %+v %v", mu, err)
	}
	st, err := fal.TranscribeAudio(ctx, client, prov, "fal-ai/stt", model.AudioTranscribeRequest{FileData: []byte("raw"), FileName: "a.wav", Language: "en"})
	if err != nil || st.Text != "sync transcript" {
		t.Fatalf("sync fal stt: %+v %v", st, err)
	}
	if _, err := fal.TranscribeAudio(ctx, client, prov, "fal-ai/stt", model.AudioTranscribeRequest{}); err == nil {
		t.Fatalf("expected missing audio input error")
	}
	vt, err := fal.CreateTask(ctx, client, prov, "fal-ai/vid", model.MediaTaskRequest{Prompt: "waves", ImageURL: "https://cdn.example.com/a.png", LastFrameURL: "https://cdn.example.com/b.png", AspectRatio: "16:9", Duration: 5, NegativePrompt: "n", Seed: &seed, Extra: map[string]interface{}{"x": 1}})
	if err != nil || vt.Status != model.MediaTaskStatusCompleted || vt.OutputURL != "https://cdn.example.com/v.mp4" || vt.VideoURL == "" {
		t.Fatalf("sync fal video task: %+v %v", vt, err)
	}

	// Queue mode: image/speech/stt resolve via polling, music/video return tasks.
	queueMode = true
	qi, err := fal.GenerateImages(ctx, client, prov, "fal-ai/flux/dev", model.ImageGenRequest{Prompt: "cat"})
	if err != nil || len(qi.Data) != 1 || qi.Data[0].URL != "https://cdn.example.com/i.png" {
		t.Fatalf("queued fal image: %+v %v", qi, err)
	}
	qs, err := fal.GenerateSpeech(ctx, client, prov, "fal-ai/tts", model.SpeechRequest{Input: "hi"})
	if err != nil || string(qs.AudioBytes) != "AUDIOBYTES" {
		t.Fatalf("queued fal speech: %+v %v", qs, err)
	}
	qt, err := fal.TranscribeAudio(ctx, client, prov, "fal-ai/stt", model.AudioTranscribeRequest{AudioURL: "https://cdn.example.com/in.mp3"})
	if err != nil || qt.Text != "queued transcript" {
		t.Fatalf("queued fal stt: %+v %v", qt, err)
	}
	qm, err := fal.GenerateMusic(ctx, client, prov, "fal-ai/music", model.MusicGenRequest{Prompt: "calm"})
	if err != nil || qm.Task == nil || qm.Task.UpstreamTaskID != "r1" {
		t.Fatalf("queued fal music: %+v %v", qm, err)
	}
	qv, err := fal.CreateTask(ctx, client, prov, "fal-ai/vid", model.MediaTaskRequest{Prompt: "waves", Modality: "video"})
	if err != nil || qv.UpstreamTaskID != "r1" {
		t.Fatalf("queued fal video: %+v %v", qv, err)
	}
	done, err := fal.GetTask(ctx, client, prov, qv)
	if err != nil || done.Status != model.MediaTaskStatusCompleted || done.OutputURL != "https://cdn.example.com/v.mp4" {
		t.Fatalf("GetTask: %+v %v", done, err)
	}
	if _, err := fal.GetTask(ctx, client, prov, &model.MediaTask{}); err == nil {
		t.Fatalf("expected missing request id error")
	}
	rc, ct, err := fal.FetchTaskContent(ctx, client, prov, done)
	if err != nil {
		t.Fatalf("FetchTaskContent: %v", err)
	}
	b, _ := io.ReadAll(rc)
	_ = rc.Close()
	if string(b) != "AUDIOBYTES" || ct != "audio/mpeg" {
		t.Fatalf("FetchTaskContent body=%q ct=%q", b, ct)
	}
}

func TestKieMusicVideoTasksAndFetch(t *testing.T) {
	ctx := context.Background()
	kie := &KieMediaAdapter{}
	var lastPath string
	var lastBody map[string]interface{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		lastPath = r.URL.Path
		lastBody = nil
		_ = json.NewDecoder(r.Body).Decode(&lastBody)
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]interface{}{"code": 200, "data": map[string]string{"taskId": "kt"}})
	}))
	defer srv.Close()
	prov := config.ProviderConfig{Name: "kie", Type: "kie", BaseURL: srv.URL, APIKey: "kk"}
	seed := int64(9)

	for model_, want := range map[string]string{"suno-v5": "V5", "suno-v4_5plus": "V4_5PLUS", "suno-v4_5": "V4_5", "suno-v3_5": "V3_5", "suno": "V4"} {
		mr, err := kie.GenerateMusic(ctx, srv.Client(), prov, model_, model.MusicGenRequest{Prompt: "p", Title: "t", Style: "s", NegativePrompt: "n", Instrumental: true})
		if err != nil || mr.Task == nil || lastPath != "/api/v1/generate" || lastBody["model"] != want {
			t.Fatalf("suno %s: %+v %v path=%s body=%v", model_, mr, err, lastPath, lastBody)
		}
	}
	mr, err := kie.GenerateMusic(ctx, srv.Client(), prov, "other-music", model.MusicGenRequest{Prompt: "p", Title: "t", Style: "s", Lyrics: "l"})
	if err != nil || mr.Task == nil || lastPath != "/api/v1/jobs/createTask" {
		t.Fatalf("generic kie music: %+v %v path=%s", mr, err, lastPath)
	}

	// CreateTask: suno music, veo video, generic video with all options, default modality.
	if tk, err := kie.CreateTask(ctx, srv.Client(), prov, "suno-v4_5", model.MediaTaskRequest{Modality: "music", Prompt: "p"}); err != nil || tk.UpstreamTaskID != "kt" || lastPath != "/api/v1/generate" {
		t.Fatalf("suno CreateTask: %+v %v %s", tk, err, lastPath)
	}
	if tk, err := kie.CreateTask(ctx, srv.Client(), prov, "veo-3-fast", model.MediaTaskRequest{Prompt: "p", AspectRatio: "16:9", ImageURL: "https://cdn.example.com/a.png", Seed: &seed}); err != nil || tk.StatusURL != "/api/v1/veo/record-info" || lastPath != "/api/v1/veo/generate" {
		t.Fatalf("veo CreateTask: %+v %v %s", tk, err, lastPath)
	}
	if tk, err := kie.CreateTask(ctx, srv.Client(), prov, "kling-v2", model.MediaTaskRequest{Prompt: "p", AspectRatio: "9:16", Resolution: "720p", Duration: 5, NegativePrompt: "n", ImageURL: "https://cdn.example.com/a.png", Seed: &seed, Extra: map[string]interface{}{"cfg": 1}}); err != nil || tk.Modality != "video" || lastPath != "/api/v1/jobs/createTask" {
		t.Fatalf("generic CreateTask: %+v %v %s", tk, err, lastPath)
	}
	if _, _, err := kie.FetchTaskContent(ctx, srv.Client(), prov, &model.MediaTask{}); err == nil {
		t.Fatalf("expected empty-URL error")
	}
	rc, ct, err := kie.FetchTaskContent(ctx, routedClient(srv.Client(), "KIEVIDEO"), prov, &model.MediaTask{OutputURL: "https://cdn.example.com/x.mp3"})
	if err != nil {
		t.Fatalf("kie FetchTaskContent: %v", err)
	}
	body, _ := io.ReadAll(rc)
	_ = rc.Close()
	if string(body) != "KIEVIDEO" || ct != "audio/mpeg" {
		t.Fatalf("kie FetchTaskContent body=%q ct=%q", body, ct)
	}
}

func TestGeminiPrepareActionAndFetchContent(t *testing.T) {
	ctx := context.Background()
	g := &GeminiMediaAdapter{}
	cases := map[string]string{
		"https://generativelanguage.googleapis.com":        "/v1beta/models/m:act",
		"https://generativelanguage.googleapis.com/v1beta": "/v1beta/models/m:act",
		"https://generativelanguage.googleapis.com/v1":     "/v1/models/m:act",
		"https://proxy.example.com/v1beta/models":          "/v1beta/models/m:act",
	}
	for base, wantSuffix := range cases {
		u, tok, up, err := g.prepareAction(ctx, nil, config.ProviderConfig{BaseURL: base, APIKey: "a b"}, "m", "act")
		if err != nil || tok != "" || up != "" || !strings.Contains(u, wantSuffix) || !strings.HasSuffix(u, "?key=a+b") {
			t.Fatalf("prepareAction(%s) = %q %q %q %v", base, u, tok, up, err)
		}
	}
	if u, _, _, err := g.prepareAction(ctx, nil, config.ProviderConfig{APIKey: "k"}, "m", "act"); err != nil || !strings.HasPrefix(u, "https://generativelanguage.googleapis.com/v1beta/models/m:act") {
		t.Fatalf("default base: %q %v", u, err)
	}
	if got := replaceModelAction("https://h/m:generateContent?x=1", "predict"); got != "https://h/m:predict?x=1" {
		t.Fatalf("replaceModelAction = %q", got)
	}
	if got := replaceModelAction("https://h/m:other", "predict"); got != "https://h/m:other" {
		t.Fatalf("replaceModelAction passthrough = %q", got)
	}
	if _, _, err := g.FetchTaskContent(ctx, nil, config.ProviderConfig{}, &model.MediaTask{}); err == nil {
		t.Fatalf("expected empty URL error")
	}
	rc, _, err := g.FetchTaskContent(ctx, routedClient(http.DefaultClient, "VEOBYTES"), config.ProviderConfig{Name: "g", APIKey: "gk"}, &model.MediaTask{OutputURL: "https://cdn.example.com/video.mp4"})
	if err != nil {
		t.Fatalf("gemini FetchTaskContent: %v", err)
	}
	body, _ := io.ReadAll(rc)
	_ = rc.Close()
	if string(body) != "VEOBYTES" {
		t.Fatalf("gemini fetch body = %q", body)
	}
}

func TestGeminiMediaAdapterLyria3GenerateContent(t *testing.T) {
	var hitPath string
	var gotBody map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hitPath = r.URL.Path
		_ = json.NewDecoder(r.Body).Decode(&gotBody)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
			"candidates": [{
				"content": {
					"parts": [
						{"text": "Song structure: calm acoustic guitar"},
						{"inlineData": {"mimeType": "audio/mpeg", "data": "` + base64.StdEncoding.EncodeToString([]byte("ID3LYRIA3MP3")) + `"}}
					]
				}
			}]
		}`))
	}))
	defer srv.Close()

	g := &GeminiMediaAdapter{}
	prov := config.ProviderConfig{Name: "aistudio", Type: "google_ai_studio", BaseURL: srv.URL, APIKey: "gk"}
	res, err := g.GenerateMusic(context.Background(), srv.Client(), prov, "lyria-3-clip-preview", model.MusicGenRequest{
		Prompt:       "Calm acoustic guitar loop",
		Instrumental: true,
	})
	if err != nil {
		t.Fatalf("Lyria 3 GenerateMusic: %v", err)
	}
	if !strings.HasSuffix(hitPath, "/models/lyria-3-clip-preview:generateContent") {
		t.Fatalf("expected :generateContent path for Lyria 3, got %q", hitPath)
	}
	if res.Format != "mp3" || res.ContentType != "audio/mpeg" || string(res.AudioBytes) != "ID3LYRIA3MP3" {
		t.Fatalf("unexpected Lyria 3 response: format=%q ct=%q bytes=%q", res.Format, res.ContentType, string(res.AudioBytes))
	}
}
