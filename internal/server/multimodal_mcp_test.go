package server

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/open-free-llm-api/lapwing/internal/adapter"
	"github.com/open-free-llm-api/lapwing/internal/config"
	"github.com/open-free-llm-api/lapwing/internal/metrics"
	"github.com/open-free-llm-api/lapwing/internal/model"
	"github.com/open-free-llm-api/lapwing/internal/router"
)

func TestMultimodalEndpointsAndMCPFlow(t *testing.T) {
	home := t.TempDir()
	dataDir := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("GATEWAY_DATA_DIR", dataDir)
	t.Setenv("CODEX_HOME", filepath.Join(home, ".codex"))
	t.Setenv("CLAUDE_CONFIG_DIR", filepath.Join(home, ".claude"))
	t.Setenv("OPENCODE_CONFIG_DIR", filepath.Join(home, ".config", "opencode"))

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/images/generations":
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]interface{}{
				"created": 1000,
				"data":    []map[string]string{{"b64_json": base64.StdEncoding.EncodeToString([]byte("PNG_BYTES"))}},
			})
		case "/v1/audio/speech":
			w.Header().Set("Content-Type", "audio/mpeg")
			_, _ = w.Write([]byte("SPEECH_MP3"))
		case "/v1/audio/transcriptions":
			_ = r.ParseMultipartForm(4 << 20)
			if r.FormValue("response_format") == "text" {
				w.Header().Set("Content-Type", "text/plain")
				_, _ = w.Write([]byte("plain text stt"))
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]string{"text": "transcribed text", "language": "en"})
		case "/v1/audio/generations":
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]interface{}{
				"b64_json":  base64.StdEncoding.EncodeToString([]byte("MUSIC_WAV")),
				"mime_type": "audio/wav",
			})
		case "/v1/videos":
			var body map[string]interface{}
			_ = json.NewDecoder(r.Body).Decode(&body)
			if body["prompt"] == "slow" {
				w.Header().Set("Content-Type", "application/json")
				_ = json.NewEncoder(w).Encode(map[string]interface{}{"id": "up_vid_slow", "status": "in_progress"})
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]interface{}{"id": "up_vid_1", "status": "queued"})
		case "/v1/videos/up_vid_slow":
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]interface{}{"id": "up_vid_slow", "status": "in_progress"})
		case "/v1/videos/up_vid_1":
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]interface{}{"id": "up_vid_1", "status": "completed", "progress": 100})
		case "/v1/videos/up_vid_1/content":
			w.Header().Set("Content-Type", "video/mp4")
			_, _ = w.Write([]byte("VIDEO_MP4"))
		default:
			http.NotFound(w, r)
		}
	}))
	defer upstream.Close()

	dbPath := filepath.Join(dataDir, "gateway.db")
	mm, err := metrics.InitMetrics(dbPath)
	if err != nil {
		t.Fatalf("InitMetrics: %v", err)
	}
	defer mm.Close()

	cfg := &config.Config{
		Host:            "127.0.0.1",
		Port:            "8399",
		DBPath:          dbPath,
		ActiveProviders: []string{"mock-oai"},
		Providers: []config.ProviderConfig{
			{
				Name:    "mock-oai",
				Type:    "openai_compatible",
				BaseURL: upstream.URL + "/v1",
				APIKey:  "sk-mock",
				Models:  []string{"gpt-image-1", "tts-1", "whisper-1", "musicgen-large", "sora-2"},
			},
		},
	}
	rt := router.NewRouter(cfg, upstream.Client(), mm, adapter.NewRegistry())
	srv := NewServer(cfg, rt, mm, upstream.Client(), adapter.NewRegistry(), filepath.Join(dataDir, "config.toml"))
	handler := srv.Routes()

	doLocal := func(method, target string, body io.Reader, headers map[string]string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, target, body)
		req.RemoteAddr = "127.0.0.1:54321"
		req.Host = "127.0.0.1:8399"
		for k, v := range headers {
			req.Header.Set(k, v)
		}
		rr := httptest.NewRecorder()
		handler.ServeHTTP(rr, req)
		return rr
	}
	jsonHdr := map[string]string{"Content-Type": "application/json"}

	// 0. Path normalization & /v1/models modality field
	modelsRR := doLocal(http.MethodGet, "/api/models?all=true", nil, nil)
	if modelsRR.Code != http.StatusOK || !strings.Contains(modelsRR.Body.String(), `"modality":"video"`) || !strings.Contains(modelsRR.Body.String(), `"modality":"image"`) {
		t.Fatalf("/api/models missing modality metadata: %d %s", modelsRR.Code, modelsRR.Body.String())
	}

	// 0b. Validation, wrong method, paused gateway (503)
	if rr := doLocal(http.MethodGet, "/v1/images/generations", nil, nil); rr.Code != http.StatusMethodNotAllowed {
		t.Fatalf("expected 405, got %d", rr.Code)
	}
	if rr := doLocal(http.MethodPost, "/v1/images/generations", strings.NewReader(`{}`), jsonHdr); rr.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 missing prompt, got %d", rr.Code)
	}
	srv.paused = true
	if rr := doLocal(http.MethodPost, "/v1/images/generations", strings.NewReader(`{"prompt":"x"}`), jsonHdr); rr.Code != http.StatusServiceUnavailable {
		t.Fatalf("expected 503 when paused, got %d", rr.Code)
	}
	srv.paused = false

	// 0c. CORS preflight allows Mcp-Session-Id & MCP-Protocol-Version; rejects untrusted Origin
	optRR := doLocal(http.MethodOptions, "/mcp", nil, map[string]string{"Origin": "http://127.0.0.1:8399"})
	if optRR.Code != http.StatusOK || !strings.Contains(optRR.Header().Get("Access-Control-Allow-Headers"), "Mcp-Session-Id") {
		t.Fatalf("CORS preflight failed: %d %v", optRR.Code, optRR.Header())
	}
	evilRR := doLocal(http.MethodPost, "/mcp", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"ping"}`), map[string]string{"Origin": "https://evil.example", "Content-Type": "application/json"})
	if evilRR.Code != http.StatusForbidden {
		t.Fatalf("expected untrusted cross-origin MCP blocked with 403, got %d", evilRR.Code)
	}

	// 1. Image generation (with trailing slash normalization)
	imgRR := doLocal(http.MethodPost, "/v1/images/generations/", strings.NewReader(`{"prompt":"sunset"}`), jsonHdr)
	if imgRR.Code != http.StatusOK || !strings.Contains(imgRR.Body.String(), base64.StdEncoding.EncodeToString([]byte("PNG_BYTES"))) {
		t.Fatalf("images failed: code=%d body=%s", imgRR.Code, imgRR.Body.String())
	}

	// 2. TTS (with duplicated /v1/v1 prefix normalization)
	ttsRR := doLocal(http.MethodPost, "/v1/v1/audio/speech", strings.NewReader(`{"input":"hello"}`), jsonHdr)
	if ttsRR.Code != http.StatusOK || ttsRR.Body.String() != "SPEECH_MP3" {
		t.Fatalf("tts failed: code=%d body=%s", ttsRR.Code, ttsRR.Body.String())
	}

	// 3. STT multipart + JSON base64 + text format
	var mp bytes.Buffer
	mw := multipart.NewWriter(&mp)
	fw, _ := mw.CreateFormFile("file", "clip.mp3")
	_, _ = fw.Write([]byte("fake-audio"))
	_ = mw.Close()
	sttRR := doLocal(http.MethodPost, "/v1/audio/transcriptions", &mp, map[string]string{"Content-Type": mw.FormDataContentType()})
	if sttRR.Code != http.StatusOK || !strings.Contains(sttRR.Body.String(), "transcribed text") {
		t.Fatalf("stt failed: code=%d body=%s", sttRR.Code, sttRR.Body.String())
	}
	b64Payload := `{"audio_base64":"data:audio/mp3;base64,` + base64.StdEncoding.EncodeToString([]byte("raw")) + `","response_format":"text"}`
	sttTxtRR := doLocal(http.MethodPost, "/v1/audio/transcriptions", strings.NewReader(b64Payload), jsonHdr)
	if sttTxtRR.Code != http.StatusOK || sttTxtRR.Body.String() != "plain text stt" {
		t.Fatalf("stt base64/text failed: code=%d body=%s", sttTxtRR.Code, sttTxtRR.Body.String())
	}

	// 4. Music (JSON and raw audio Accept header)
	musRR := doLocal(http.MethodPost, "/v1/audio/music", strings.NewReader(`{"prompt":"piano"}`), jsonHdr)
	if musRR.Code != http.StatusOK || !strings.Contains(musRR.Body.String(), base64.StdEncoding.EncodeToString([]byte("MUSIC_WAV"))) {
		t.Fatalf("music failed: code=%d body=%s", musRR.Code, musRR.Body.String())
	}
	musRawRR := doLocal(http.MethodPost, "/v1/audio/music", strings.NewReader(`{"prompt":"piano"}`), map[string]string{"Content-Type": "application/json", "Accept": "audio/wav"})
	if musRawRR.Code != http.StatusOK || musRawRR.Body.String() != "MUSIC_WAV" {
		t.Fatalf("music raw accept failed: code=%d body=%s", musRawRR.Code, musRawRR.Body.String())
	}

	// 5. Video async lifecycle + unfinished 409 + unknown 404 + local cache + Range 206 + /v1/media/{id}
	slowRR := doLocal(http.MethodPost, "/v1/videos", strings.NewReader(`{"prompt":"slow"}`), jsonHdr)
	var slowCreated struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal(slowRR.Body.Bytes(), &slowCreated)
	if rr := doLocal(http.MethodGet, "/v1/videos/"+slowCreated.ID+"/content", nil, nil); rr.Code != http.StatusConflict {
		t.Fatalf("expected 409 for incomplete task content, got %d %s", rr.Code, rr.Body.String())
	}
	if rr := doLocal(http.MethodGet, "/v1/tasks/nonexistent", nil, nil); rr.Code != http.StatusNotFound {
		t.Fatalf("expected 404 for unknown task, got %d", rr.Code)
	}

	vidRR := doLocal(http.MethodPost, "/v1/videos", strings.NewReader(`{"prompt":"ocean"}`), jsonHdr)
	if vidRR.Code != http.StatusAccepted {
		t.Fatalf("video create failed: code=%d body=%s", vidRR.Code, vidRR.Body.String())
	}
	var created struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal(vidRR.Body.Bytes(), &created)
	pollRR := doLocal(http.MethodGet, "/v1/videos/"+created.ID, nil, nil)
	if pollRR.Code != http.StatusOK || !strings.Contains(pollRR.Body.String(), `"completed"`) {
		t.Fatalf("video poll failed: code=%d body=%s", pollRR.Code, pollRR.Body.String())
	}
	contentRR := doLocal(http.MethodGet, "/v1/videos/"+created.ID+"/content", nil, nil)
	if contentRR.Code != http.StatusOK || contentRR.Body.String() != "VIDEO_MP4" {
		t.Fatalf("video content failed: code=%d body=%s", contentRR.Code, contentRR.Body.String())
	}
	// Second read hits local cached media store and supports HTTP Range requests.
	rangeRR := doLocal(http.MethodGet, "/v1/videos/"+created.ID+"/content", nil, map[string]string{"Range": "bytes=0-4"})
	if rangeRR.Code != http.StatusPartialContent || rangeRR.Body.String() != "VIDEO" {
		t.Fatalf("expected 206 Range bytes=0-4 'VIDEO', got code=%d body=%q", rangeRR.Code, rangeRR.Body.String())
	}
	tasksRR := doLocal(http.MethodGet, "/api/media-tasks?modality=video", nil, nil)
	if tasksRR.Code != http.StatusOK || !strings.Contains(tasksRR.Body.String(), created.ID) {
		t.Fatalf("media-tasks list failed: code=%d body=%s", tasksRR.Code, tasksRR.Body.String())
	}

	// 6. MCP Streamable HTTP + nosniff on /v1/media/{id}
	initRR := doLocal(http.MethodPost, "/mcp/", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18"}}`), jsonHdr)
	if initRR.Code != http.StatusOK || !strings.Contains(initRR.Body.String(), "openlapwing") {
		t.Fatalf("MCP init failed: code=%d body=%s", initRR.Code, initRR.Body.String())
	}
	imgMCP := doLocal(http.MethodPost, "/mcp", strings.NewReader(`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"generate_image","arguments":{"prompt":"coffee"}}}`), jsonHdr)
	if imgMCP.Code != http.StatusOK || !strings.Contains(imgMCP.Body.String(), "resource_link") || !strings.Contains(imgMCP.Body.String(), "local_path") {
		t.Fatalf("MCP generate_image failed: code=%d body=%s", imgMCP.Code, imgMCP.Body.String())
	}
	if strings.Contains(imgMCP.Body.String(), `"type":"image"`) {
		t.Fatalf("MCP generate_image must not inline base64 image block by default: %s", imgMCP.Body.String())
	}
	var mcpResp struct {
		Result struct {
			Structured struct {
				Images []struct {
					MediaID string `json:"media_id"`
				} `json:"images"`
			} `json:"structuredContent"`
		} `json:"result"`
	}
	_ = json.Unmarshal(imgMCP.Body.Bytes(), &mcpResp)
	if len(mcpResp.Result.Structured.Images) == 1 && mcpResp.Result.Structured.Images[0].MediaID != "" {
		mRR := doLocal(http.MethodGet, "/v1/media/"+mcpResp.Result.Structured.Images[0].MediaID, nil, nil)
		if mRR.Code != http.StatusOK || mRR.Header().Get("X-Content-Type-Options") != "nosniff" {
			t.Fatalf("/v1/media failed: %d %v", mRR.Code, mRR.Header())
		}
	}

	// 7. Auth & LAN boundary enforcement
	cfg.AllowLAN = true
	srv.listenAllowLAN = true
	cfg.APIKey = "lan-secret"
	srv.mu.Lock()
	srv.cfg = cfg.Clone()
	srv.mu.Unlock()

	for _, adminPath := range []string{"/api/playground/images", "/api/media-tasks", "/api/mcp/rpc", "/api/agents/mcp/status"} {
		lanReq := httptest.NewRequest(http.MethodGet, adminPath, nil)
		lanReq.RemoteAddr = "192.168.1.50:12345"
		lanReq.Host = "192.168.1.10:8399"
		lanRR := httptest.NewRecorder()
		handler.ServeHTTP(lanRR, lanReq)
		if lanRR.Code != http.StatusForbidden {
			t.Fatalf("expected admin path %s forbidden from LAN, got %d", adminPath, lanRR.Code)
		}
	}

	remoteUnauthReq := httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader(`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"transcribe_audio","arguments":{"file_path":"/etc/passwd"}}}`))
	remoteUnauthReq.RemoteAddr = "192.168.1.50:12345"
	remoteUnauthReq.Host = "192.168.1.10:8399"
	remoteUnauthReq.Header.Set("Content-Type", "application/json")
	remoteUnauthRR := httptest.NewRecorder()
	handler.ServeHTTP(remoteUnauthRR, remoteUnauthReq)
	if remoteUnauthRR.Code != http.StatusUnauthorized {
		t.Fatalf("expected unauthenticated remote MCP rejected with 401, got code=%d body=%s", remoteUnauthRR.Code, remoteUnauthRR.Body.String())
	}

	remoteReq := httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader(`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"transcribe_audio","arguments":{"file_path":"/etc/passwd"}}}`))
	remoteReq.RemoteAddr = "192.168.1.50:12345"
	remoteReq.Host = "192.168.1.10:8399"
	remoteReq.Header.Set("Content-Type", "application/json")
	remoteReq.Header.Set("Authorization", "Bearer lan-secret")
	remoteRR := httptest.NewRecorder()
	handler.ServeHTTP(remoteRR, remoteReq)
	if !strings.Contains(remoteRR.Body.String(), "only permitted for localhost") {
		t.Fatalf("expected remote file_path blocked, got: %s", remoteRR.Body.String())
	}

	// API key check via x-api-key header on /v1/images/generations
	authImgRR := doLocal(http.MethodPost, "/v1/images/generations", strings.NewReader(`{"prompt":"sunset"}`), map[string]string{"Content-Type": "application/json", "x-api-key": "lan-secret"})
	if authImgRR.Code != http.StatusOK {
		t.Fatalf("expected x-api-key auth accepted, got %d %s", authImgRR.Code, authImgRR.Body.String())
	}
	unauthImgRR := doLocal(http.MethodPost, "/v1/images/generations", strings.NewReader(`{"prompt":"sunset"}`), jsonHdr)
	if unauthImgRR.Code != http.StatusUnauthorized {
		t.Fatalf("expected missing api key rejected with 401, got %d", unauthImgRR.Code)
	}

	// 8. MCP Client detection
	cReq := httptest.NewRequest(http.MethodPost, "/mcp", nil)
	cReq.Header.Set("X-Lapwing-Client", "mcp")
	if got := detectClient(cReq, false); got != "MCP Client" {
		t.Fatalf("detectClient X-Lapwing-Client = %q", got)
	}
	cReq2 := httptest.NewRequest(http.MethodPost, "/mcp", nil)
	cReq2.Header.Set("User-Agent", "lapwing-mcp-bridge/1.0")
	if got := detectClient(cReq2, false); got != "MCP Client" {
		t.Fatalf("detectClient UA = %q", got)
	}

	// 9. MCP Agent config endpoints
	codexPath := filepath.Join(home, ".codex", "config.toml")
	_ = os.MkdirAll(filepath.Dir(codexPath), 0700)
	_ = os.WriteFile(codexPath, []byte("model = \"o3\"\n"), 0600)
	if badRR := doLocal(http.MethodPost, "/api/agents/mcp/apply", strings.NewReader(`{"agent_id":"cursor"}`), jsonHdr); badRR.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for unsupported MCP agent, got %d", badRR.Code)
	}
	applyRR := doLocal(http.MethodPost, "/api/agents/mcp/apply", strings.NewReader(`{"agent_id":"codex"}`), jsonHdr)
	if applyRR.Code != http.StatusOK || !strings.Contains(applyRR.Body.String(), `"configured":true`) {
		t.Fatalf("mcp apply failed: code=%d body=%s", applyRR.Code, applyRR.Body.String())
	}
	remRR := doLocal(http.MethodPost, "/api/agents/mcp/remove", strings.NewReader(`{"agent_id":"codex"}`), jsonHdr)
	if remRR.Code != http.StatusOK || strings.Contains(remRR.Body.String(), `"configured":true`) {
		t.Fatalf("mcp remove failed: code=%d body=%s", remRR.Code, remRR.Body.String())
	}
}

func TestMCPBackendAllToolsAndMediaErrors(t *testing.T) {
	home := t.TempDir()
	dataDir := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("GATEWAY_DATA_DIR", dataDir)
	t.Setenv("CODEX_HOME", filepath.Join(home, ".codex"))
	t.Setenv("CLAUDE_CONFIG_DIR", filepath.Join(home, ".claude"))
	t.Setenv("OPENCODE_CONFIG_DIR", filepath.Join(home, ".config", "opencode"))

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/audio/speech":
			w.Header().Set("Content-Type", "audio/mpeg")
			_, _ = w.Write([]byte("MP3BYTES"))
		case "/v1/audio/transcriptions":
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]string{"text": "hello mcp", "language": "en"})
		case "/v1/audio/generations":
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]string{"b64_json": base64.StdEncoding.EncodeToString([]byte("MUSIC")), "mime_type": "audio/wav"})
		case "/v1/videos":
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]interface{}{"id": "vid_mcp_1", "status": "queued"})
		case "/v1/videos/vid_mcp_1":
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]interface{}{"id": "vid_mcp_1", "status": "completed", "progress": 100})
		default:
			http.Error(w, "upstream err", http.StatusTooManyRequests)
		}
	}))
	defer upstream.Close()

	dbPath := filepath.Join(dataDir, "gateway.db")
	mm, err := metrics.InitMetrics(dbPath)
	if err != nil {
		t.Fatalf("InitMetrics: %v", err)
	}
	defer mm.Close()

	cfg := &config.Config{
		Host:            "127.0.0.1",
		Port:            "8399",
		DBPath:          dbPath,
		ActiveProviders: []string{"mock-oai", "dup-oai"},
		Providers: []config.ProviderConfig{
			{
				Name:    "mock-oai",
				Type:    "openai_compatible",
				BaseURL: upstream.URL + "/v1",
				APIKey:  "sk-mock",
				Models:  []string{"gpt-4o-mini", "gpt-image-1", "tts-1", "whisper-1", "musicgen-large", "sora-2", "disabled-img"},
				ModelStatus: map[string]config.ModelHealth{
					"gpt-4o-mini":  {Available: true},
					"disabled-img": {Available: false, Disabled: true},
				},
			},
			{
				Name:    "dup-oai",
				Type:    "openai_compatible",
				BaseURL: upstream.URL + "/v1",
				APIKey:  "sk-dup",
				Models:  []string{"gpt-image-1"},
			},
		},
	}
	rt := router.NewRouter(cfg, upstream.Client(), mm, adapter.NewRegistry())
	srv := NewServer(cfg, rt, mm, upstream.Client(), adapter.NewRegistry(), filepath.Join(dataDir, "config.toml"))
	handler := srv.Routes()

	// 1. statusCodeForMediaError covers all buckets.
	for _, tc := range []struct {
		err  error
		want int
	}{
		{nil, http.StatusOK},
		{os.ErrInvalid, http.StatusBadRequest},
		{errStr("no active provider"), http.StatusBadRequest},
		{errStr("HTTP 401 unauthorized"), http.StatusUnauthorized},
		{errStr("HTTP 403 forbidden"), http.StatusForbidden},
		{errStr("HTTP 404 not found"), http.StatusNotFound},
		{errStr("HTTP 429 rate limit"), http.StatusTooManyRequests},
		{errStr("boom"), http.StatusBadGateway},
	} {
		if got := statusCodeForMediaError(tc.err); got != tc.want {
			t.Errorf("statusCodeForMediaError(%v) = %d, want %d", tc.err, got, tc.want)
		}
	}

	// 2. MediaStore accessor & cacheInlineBytesIfPresent persist inline bytes.
	if srv.MediaStore() == nil {
		t.Fatalf("expected non-nil MediaStore()")
	}
	b := serverMCPBackend{s: srv}
	modelsAll := b.ListModels("all")
	if len(modelsAll) < 5 {
		t.Fatalf("expected >=5 models from ListModels, got %d", len(modelsAll))
	}
	imgs := b.ListModels("image")
	if len(imgs) != 1 || len(imgs[0].Providers) != 2 {
		t.Fatalf("expected deduplicated gpt-image-1 with 2 providers, got %+v", imgs)
	}
	if _, err := b.GenerateSpeech(t.Context(), model.SpeechRequest{Input: "hello"}); err != nil {
		t.Fatalf("backend GenerateSpeech failed: %v", err)
	}
	if _, err := b.TranscribeAudio(t.Context(), model.AudioTranscribeRequest{FileData: []byte("audio"), FileName: "a.mp3"}); err != nil {
		t.Fatalf("backend TranscribeAudio failed: %v", err)
	}
	if _, err := b.GenerateMusic(t.Context(), model.MusicGenRequest{Prompt: "calm"}); err != nil {
		t.Fatalf("backend GenerateMusic failed: %v", err)
	}
	created, err := b.CreateMediaTask(t.Context(), model.MediaTaskRequest{Modality: "video", Prompt: "waves"})
	if err != nil || created.ID == "" {
		t.Fatalf("backend CreateMediaTask failed: %+v %v", created, err)
	}
	created.InlineBytes = []byte("INLINE_VIDEO")
	srv.cacheInlineBytesIfPresent(created)
	if created.LocalMediaID == "" {
		t.Fatalf("expected cacheInlineBytesIfPresent to populate LocalMediaID")
	}
	if _, err := b.GetMediaTask(t.Context(), created.ID); err != nil {
		t.Fatalf("backend GetMediaTask failed: %v", err)
	}
	if _, _, err := b.FetchRemoteBytes(t.Context(), "http://127.0.0.1:8399/secret", 1024); err == nil {
		t.Fatalf("expected SSRF blocked in backend FetchRemoteBytes")
	}

	// 3. MCP agent status & method/JSON error checks.
	req := httptest.NewRequest(http.MethodGet, "/api/agents/mcp/status", nil)
	req.RemoteAddr = "127.0.0.1:54321"
	rr := httptest.NewRecorder()
	handler.ServeHTTP(rr, req)
	if rr.Code != http.StatusOK || !strings.Contains(rr.Body.String(), `"tools"`) {
		t.Fatalf("GET /api/agents/mcp/status failed: %d %s", rr.Code, rr.Body.String())
	}
	for _, tc := range []struct {
		method string
		path   string
		body   string
		want   int
	}{
		{http.MethodPost, "/api/agents/mcp/status", `{}`, http.StatusMethodNotAllowed},
		{http.MethodGet, "/api/agents/mcp/apply", ``, http.StatusMethodNotAllowed},
		{http.MethodPost, "/api/agents/mcp/apply", `{broken`, http.StatusBadRequest},
		{http.MethodGet, "/api/agents/mcp/remove", ``, http.StatusMethodNotAllowed},
		{http.MethodPost, "/api/agents/mcp/remove", `{broken`, http.StatusBadRequest},
	} {
		r2 := httptest.NewRequest(tc.method, tc.path, strings.NewReader(tc.body))
		r2.RemoteAddr = "127.0.0.1:54321"
		w2 := httptest.NewRecorder()
		handler.ServeHTTP(w2, r2)
		if w2.Code != tc.want {
			t.Errorf("%s %s = %d, want %d", tc.method, tc.path, w2.Code, tc.want)
		}
	}
}

type errStr string

func (e errStr) Error() string { return string(e) }
