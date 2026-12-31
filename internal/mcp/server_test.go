package mcp

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/open-free-llm-api/lapwing/internal/media"
	"github.com/open-free-llm-api/lapwing/internal/model"
)

type fakeBackend struct {
	store     *media.Store
	imgBytes  []byte
	asyncImg  bool
	asyncMus  bool
	task      *model.MediaTask
	lastAudio []byte
}

func (f *fakeBackend) Version() string                      { return "0.9.9" }
func (f *fakeBackend) PublicBaseURL(_ *http.Request) string { return "http://127.0.0.1:8399" }
func (f *fakeBackend) MediaStore() *media.Store             { return f.store }
func (f *fakeBackend) ListModels(mod string) []ModelInfo {
	return []ModelInfo{{ID: "gpt-image-1", Modality: mod, Providers: []string{"oai"}, Available: true}}
}
func (f *fakeBackend) GenerateImage(_ context.Context, req model.ImageGenRequest) (*model.ImageGenResponse, error) {
	if f.asyncImg {
		return &model.ImageGenResponse{
			ProviderUsed:  "fal",
			ExecutedModel: "fal-ai/flux",
			Task:          &model.MediaTask{ID: "task_img_1", Status: model.MediaTaskStatusQueued, Modality: "image"},
		}, nil
	}
	return &model.ImageGenResponse{
		ProviderUsed:  "oai",
		ExecutedModel: "gpt-image-1",
		Data: []model.ImageGenData{
			{B64JSON: base64.StdEncoding.EncodeToString(f.imgBytes), MimeType: "image/png", RevisedPrompt: req.Prompt},
		},
	}, nil
}
func (f *fakeBackend) GenerateSpeech(_ context.Context, _ model.SpeechRequest) (*model.SpeechResponse, error) {
	return &model.SpeechResponse{AudioBytes: []byte("MP3"), ContentType: "audio/mpeg", ProviderUsed: "oai", ExecutedModel: "tts-1"}, nil
}
func (f *fakeBackend) TranscribeAudio(_ context.Context, req model.AudioTranscribeRequest) (*model.AudioTranscribeResponse, error) {
	f.lastAudio = req.FileData
	return &model.AudioTranscribeResponse{Text: "decoded words", Language: req.Language, ProviderUsed: "oai", ExecutedModel: "whisper-1"}, nil
}
func (f *fakeBackend) GenerateMusic(_ context.Context, _ model.MusicGenRequest) (*model.MusicGenResponse, error) {
	if f.asyncMus {
		return &model.MusicGenResponse{
			ProviderUsed:  "kie",
			ExecutedModel: "suno-v5",
			Task:          &model.MediaTask{ID: "task_mus_1", Status: model.MediaTaskStatusQueued, Modality: "music"},
		}, nil
	}
	return &model.MusicGenResponse{AudioBytes: []byte("WAV"), ContentType: "audio/wav", ProviderUsed: "vertex", ExecutedModel: "lyria-002"}, nil
}
func (f *fakeBackend) CreateMediaTask(_ context.Context, req model.MediaTaskRequest) (*model.MediaTask, error) {
	return &model.MediaTask{ID: "task_vid_1", Modality: req.Modality, Provider: "kie", Model: "kling-v2", Status: model.MediaTaskStatusQueued, CreatedAt: 100}, nil
}
func (f *fakeBackend) GenerateEmbeddings(_ context.Context, req model.EmbeddingRequest) (*model.EmbeddingResponse, error) {
	data := make([]model.EmbeddingData, 0, max(1, len(req.Inputs)))
	for i := range req.Inputs {
		data = append(data, model.EmbeddingData{Object: "embedding", Index: i, Embedding: []float64{0.6, 0.8}})
	}
	return &model.EmbeddingResponse{
		Object:        "list",
		Model:         "gemini-embedding-2",
		ProviderUsed:  "aistudio",
		ExecutedModel: "gemini-embedding-2",
		Data:          data,
		Usage:         model.EmbeddingUsage{PromptTokens: len(req.Inputs) * 4, TotalTokens: len(req.Inputs) * 4},
	}, nil
}
func (f *fakeBackend) EvaluateDecisions(_ context.Context, _ model.DecisionRequest) (*model.DecisionResponse, error) {
	p := 0.92
	return &model.DecisionResponse{
		Model:         "gemini-decision-2",
		ProviderUsed:  "aistudio",
		ExecutedModel: "gemini-decision-2",
		Answers:       map[string]model.DecisionAnswer{"is_safe": {Type: "noul", Noul: &p, Probability: &p, Confidence: 0.92}},
		Usage:         model.DecisionUsage{PromptTokens: 20, TotalInputTokens: 20, TotalTokens: 20},
	}, nil
}
func (f *fakeBackend) GetMediaTask(_ context.Context, id string) (*model.MediaTask, error) {
	if id == "missing" {
		return nil, os.ErrNotExist
	}
	if f.task != nil {
		return f.task, nil
	}
	return nil, errors.New("upstream error")
}
func (f *fakeBackend) FetchRemoteBytes(_ context.Context, _ string, _ int64) ([]byte, string, error) {
	return []byte("REMOTE"), "image/png", nil
}

func TestMCPProtocolAndToolScenarios(t *testing.T) {
	store, err := media.NewStore(t.TempDir())
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	fb := &fakeBackend{store: store, imgBytes: []byte("TINYPNG")}
	srv := NewServer(fb)

	call := func(method, body string, local bool) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, "/mcp", strings.NewReader(body))
		req = req.WithContext(WithLocalCaller(req.Context(), local))
		rr := httptest.NewRecorder()
		srv.ServeHTTP(rr, req)
		return rr
	}

	// HTTP methods & metadata (Accept: text/event-stream must return 405 per Streamable HTTP spec)
	if rr := call(http.MethodGet, "", true); rr.Code != http.StatusOK || !strings.Contains(rr.Body.String(), "streamable-http") {
		t.Fatalf("GET /mcp failed: %d %s", rr.Code, rr.Body.String())
	}
	sseReq := httptest.NewRequest(http.MethodGet, "/mcp", nil)
	sseReq.Header.Set("Accept", "text/event-stream")
	sseRR := httptest.NewRecorder()
	srv.ServeHTTP(sseRR, sseReq)
	if sseRR.Code != http.StatusMethodNotAllowed {
		t.Fatalf("GET /mcp with Accept: text/event-stream expected 405, got %d", sseRR.Code)
	}
	if rr := call(http.MethodDelete, "", true); rr.Code != http.StatusOK {
		t.Fatalf("DELETE /mcp failed: %d", rr.Code)
	}
	if rr := call(http.MethodPut, "", true); rr.Code != http.StatusMethodNotAllowed {
		t.Fatalf("PUT /mcp expected 405, got %d", rr.Code)
	}

	// Invalid JSON / wrong jsonrpc / notification / ping / unknown method
	if rr := call(http.MethodPost, "{bad", true); !strings.Contains(rr.Body.String(), "-32700") {
		t.Fatalf("expected parse error -32700, got %s", rr.Body.String())
	}
	if rr := call(http.MethodPost, `{"jsonrpc":"1.0","id":1,"method":"ping"}`, true); !strings.Contains(rr.Body.String(), "-32600") {
		t.Fatalf("expected invalid request -32600, got %s", rr.Body.String())
	}
	if rr := call(http.MethodPost, `{"jsonrpc":"2.0","method":"notifications/initialized"}`, true); rr.Code != http.StatusAccepted {
		t.Fatalf("expected 202 for notification, got %d", rr.Code)
	}
	if rr := call(http.MethodPost, `{"jsonrpc":"2.0","id":2,"method":"ping"}`, true); rr.Code != http.StatusOK || !strings.Contains(rr.Body.String(), `"result":{}`) {
		t.Fatalf("ping failed: %s", rr.Body.String())
	}
	if rr := call(http.MethodPost, `{"jsonrpc":"2.0","id":3,"method":"does/not/exist"}`, true); !strings.Contains(rr.Body.String(), "-32601") {
		t.Fatalf("expected -32601, got %s", rr.Body.String())
	}

	// Protocol version negotiation
	for _, tc := range []struct{ reqVer, want string }{
		{"2024-11-05", "2024-11-05"},
		{"2025-03-26", "2025-03-26"},
		{"2099-01-01", DefaultProtocolVersion},
	} {
		rr := call(http.MethodPost, `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"`+tc.reqVer+`"}}`, true)
		if !strings.Contains(rr.Body.String(), tc.want) {
			t.Fatalf("initialize(%s) expected %s, got %s", tc.reqVer, tc.want, rr.Body.String())
		}
	}

	// generate_image: default omits base64; return_base64=true includes small image; >2MiB omits image block
	defImg := call(http.MethodPost, `{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"generate_image","arguments":{"prompt":"tree"}}}`, true)
	if !strings.Contains(defImg.Body.String(), "resource_link") || strings.Contains(defImg.Body.String(), `"type":"image"`) {
		t.Fatalf("default generate_image wrong: %s", defImg.Body.String())
	}
	b64Img := call(http.MethodPost, `{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"generate_image","arguments":{"prompt":"tree","return_base64":true}}}`, true)
	if !strings.Contains(b64Img.Body.String(), `"type":"image"`) {
		t.Fatalf("expected inline image block when return_base64=true: %s", b64Img.Body.String())
	}
	fb.imgBytes = bytes.Repeat([]byte("X"), maxInlineBase64Bytes+10)
	bigImg := call(http.MethodPost, `{"jsonrpc":"2.0","id":6,"method":"tools/call","params":{"name":"generate_image","arguments":{"prompt":"tree","return_base64":true}}}`, true)
	if strings.Contains(bigImg.Body.String(), `"type":"image"`) || !strings.Contains(bigImg.Body.String(), "resource_link") {
		t.Fatalf("oversized image must omit inline base64 block: %s", bigImg.Body.String())
	}

	// Async image & async music
	fb.asyncImg = true
	aImg := call(http.MethodPost, `{"jsonrpc":"2.0","id":7,"method":"tools/call","params":{"name":"generate_image","arguments":{"prompt":"async"}}}`, true)
	if !strings.Contains(aImg.Body.String(), "task_img_1") {
		t.Fatalf("async image failed: %s", aImg.Body.String())
	}
	fb.asyncImg = false
	fb.asyncMus = true
	aMus := call(http.MethodPost, `{"jsonrpc":"2.0","id":8,"method":"tools/call","params":{"name":"generate_music","arguments":{"prompt":"rock"}}}`, true)
	if !strings.Contains(aMus.Body.String(), "task_mus_1") {
		t.Fatalf("async music failed: %s", aMus.Body.String())
	}
	fb.asyncMus = false
	sMus := call(http.MethodPost, `{"jsonrpc":"2.0","id":9,"method":"tools/call","params":{"name":"generate_music","arguments":{"prompt":"piano"}}}`, true)
	if !strings.Contains(sMus.Body.String(), "resource_link") {
		t.Fatalf("sync music failed: %s", sMus.Body.String())
	}

	// generate_speech + generate_video
	sp := call(http.MethodPost, `{"jsonrpc":"2.0","id":10,"method":"tools/call","params":{"name":"generate_speech","arguments":{"text":"hello"}}}`, true)
	if !strings.Contains(sp.Body.String(), "resource_link") {
		t.Fatalf("generate_speech failed: %s", sp.Body.String())
	}
	vid := call(http.MethodPost, `{"jsonrpc":"2.0","id":11,"method":"tools/call","params":{"name":"generate_video","arguments":{"prompt":"waves"}}}`, true)
	if !strings.Contains(vid.Body.String(), "task_vid_1") {
		t.Fatalf("generate_video failed: %s", vid.Body.String())
	}

	// transcribe_audio local file vs dir vs non-local caller vs fake audio content
	audioFile := filepath.Join(t.TempDir(), "sample.wav")
	wavHeader := []byte("RIFF\x24\x00\x00\x00WAVEfmt ")
	_ = os.WriteFile(audioFile, wavHeader, 0600)
	argsBytes, _ := json.Marshal(map[string]interface{}{"file_path": audioFile, "language": "en"})
	trLocal := call(http.MethodPost, `{"jsonrpc":"2.0","id":12,"method":"tools/call","params":{"name":"transcribe_audio","arguments":`+string(argsBytes)+`}}`, true)
	if !strings.Contains(trLocal.Body.String(), "decoded words") || string(fb.lastAudio) != string(wavHeader) {
		t.Fatalf("local transcribe failed: %s", trLocal.Body.String())
	}
	fakeAudio := filepath.Join(t.TempDir(), "stolen.mp3")
	_ = os.WriteFile(fakeAudio, []byte("-----BEGIN PRIVATE KEY-----\nabc\n"), 0600)
	fakeArgs, _ := json.Marshal(map[string]interface{}{"file_path": fakeAudio})
	trFake := call(http.MethodPost, `{"jsonrpc":"2.0","id":121,"method":"tools/call","params":{"name":"transcribe_audio","arguments":`+string(fakeArgs)+`}}`, true)
	if !strings.Contains(trFake.Body.String(), "valid audio or media file") {
		t.Fatalf("disguised PEM file must be rejected: %s", trFake.Body.String())
	}
	trRemote := call(http.MethodPost, `{"jsonrpc":"2.0","id":13,"method":"tools/call","params":{"name":"transcribe_audio","arguments":`+string(argsBytes)+`}}`, false)
	if !strings.Contains(trRemote.Body.String(), `"isError":true`) {
		t.Fatalf("non-local file_path must fail: %s", trRemote.Body.String())
	}
	dirArgs, _ := json.Marshal(map[string]interface{}{"file_path": filepath.Dir(audioFile)})
	trDir := call(http.MethodPost, `{"jsonrpc":"2.0","id":14,"method":"tools/call","params":{"name":"transcribe_audio","arguments":`+string(dirArgs)+`}}`, true)
	if !strings.Contains(trDir.Body.String(), "regular file") {
		t.Fatalf("directory file_path must fail: %s", trDir.Body.String())
	}
	secretFile := filepath.Join(t.TempDir(), "id_rsa")
	_ = os.WriteFile(secretFile, []byte("PRIVATE KEY"), 0600)
	secArgs, _ := json.Marshal(map[string]interface{}{"file_path": secretFile})
	trSec := call(http.MethodPost, `{"jsonrpc":"2.0","id":140,"method":"tools/call","params":{"name":"transcribe_audio","arguments":`+string(secArgs)+`}}`, true)
	if !strings.Contains(trSec.Body.String(), "audio/media extension") {
		t.Fatalf("non-audio file_path must be rejected: %s", trSec.Body.String())
	}

	// get_media_task missing vs completed with local cache & expires_at
	tMiss := call(http.MethodPost, `{"jsonrpc":"2.0","id":15,"method":"tools/call","params":{"name":"get_media_task","arguments":{"task_id":"missing"}}}`, true)
	if !strings.Contains(tMiss.Body.String(), "media task not found") {
		t.Fatalf("missing task wrong: %s", tMiss.Body.String())
	}
	meta, _ := store.SaveBytes([]byte("MP4"), "video/mp4", "")
	fb.task = &model.MediaTask{
		ID:           "task_done",
		Modality:     "video",
		Status:       model.MediaTaskStatusCompleted,
		Progress:     100,
		LocalMediaID: meta.ID,
		MimeType:     "video/mp4",
		ExpiresAt:    time.Now().Add(24 * time.Hour).Unix(),
	}
	tDone := call(http.MethodPost, `{"jsonrpc":"2.0","id":16,"method":"tools/call","params":{"name":"get_media_task","arguments":{"task_id":"task_done"}}}`, true)
	if !strings.Contains(tDone.Body.String(), "local_path") || !strings.Contains(tDone.Body.String(), "expires_at") || !strings.Contains(tDone.Body.String(), "resource_link") {
		t.Fatalf("completed task wrong: %s", tDone.Body.String())
	}

	// create_embeddings & evaluate_decisions success
	embOK := call(http.MethodPost, `{"jsonrpc":"2.0","id":161,"method":"tools/call","params":{"name":"create_embeddings","arguments":{"input":"hello","dimensions":768}}}`, true)
	if !strings.Contains(embOK.Body.String(), `"gemini-embedding-2"`) || strings.Contains(embOK.Body.String(), `"isError":true`) {
		t.Fatalf("create_embeddings failed: %s", embOK.Body.String())
	}
	embBatchOK := call(http.MethodPost, `{"jsonrpc":"2.0","id":1612,"method":"tools/call","params":{"name":"create_embeddings","arguments":{"inputs":["doc a","doc b"],"return_vectors":true}}}`, true)
	if !strings.Contains(embBatchOK.Body.String(), `"cosine_similarity":1`) || !strings.Contains(embBatchOK.Body.String(), `"embeddings"`) || strings.Contains(embBatchOK.Body.String(), `"isError":true`) {
		t.Fatalf("batch create_embeddings failed: %s", embBatchOK.Body.String())
	}
	embArrInputOK := call(http.MethodPost, `{"jsonrpc":"2.0","id":1613,"method":"tools/call","params":{"name":"create_embeddings","arguments":{"input":["arr a","arr b"]}}}`, true)
	if !strings.Contains(embArrInputOK.Body.String(), `"count":2`) || strings.Contains(embArrInputOK.Body.String(), `"isError":true`) {
		t.Fatalf("array input create_embeddings failed: %s", embArrInputOK.Body.String())
	}
	decOK := call(http.MethodPost, `{"jsonrpc":"2.0","id":162,"method":"tools/call","params":{"name":"evaluate_decisions","arguments":{"input":"refund please","questions":{"is_safe":{"type":"noul","instructions":"Safe?"}}}}}`, true)
	if !strings.Contains(decOK.Body.String(), `"gemini-decision-2"`) || strings.Contains(decOK.Body.String(), `"isError":true`) {
		t.Fatalf("evaluate_decisions failed: %s", decOK.Body.String())
	}

	// Missing required arguments & unknown tool
	for _, body := range []string{
		`{"jsonrpc":"2.0","id":17,"method":"tools/call","params":{"name":"generate_image","arguments":{}}}`,
		`{"jsonrpc":"2.0","id":18,"method":"tools/call","params":{"name":"generate_speech","arguments":{}}}`,
		`{"jsonrpc":"2.0","id":19,"method":"tools/call","params":{"name":"generate_video","arguments":{}}}`,
		`{"jsonrpc":"2.0","id":20,"method":"tools/call","params":{"name":"get_media_task","arguments":{}}}`,
		`{"jsonrpc":"2.0","id":21,"method":"tools/call","params":{"name":"transcribe_audio","arguments":{}}}`,
		`{"jsonrpc":"2.0","id":211,"method":"tools/call","params":{"name":"create_embeddings","arguments":{}}}`,
		`{"jsonrpc":"2.0","id":212,"method":"tools/call","params":{"name":"evaluate_decisions","arguments":{}}}`,
		`{"jsonrpc":"2.0","id":22,"method":"tools/call","params":{"name":"nope","arguments":{}}}`,
	} {
		rr := call(http.MethodPost, body, true)
		if !strings.Contains(rr.Body.String(), `"isError":true`) {
			t.Fatalf("expected isError:true for %s, got %s", body, rr.Body.String())
		}
	}
}
