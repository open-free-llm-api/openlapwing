package mcp

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/open-free-llm-api/lapwing/internal/media"
	"github.com/open-free-llm-api/lapwing/internal/model"
)

const (
	ServerName              = "openlapwing"
	DefaultProtocolVersion  = "2025-06-18"
	maxInlineBase64Bytes    = 2 << 20 // Only inline base64 previews up to 2 MiB when caller explicitly requests return_base64=true.
	maxLocalTranscribeBytes = 32 << 20
	maxRPCRequestBytes      = 8 << 20
)

type localCallerCtxKey struct{}

// WithLocalCaller records whether the MCP request originated from localhost (gates local file reads in transcribe_audio).
func WithLocalCaller(ctx context.Context, isLocal bool) context.Context {
	return context.WithValue(ctx, localCallerCtxKey{}, isLocal)
}

func isLocalCaller(ctx context.Context) bool {
	v, _ := ctx.Value(localCallerCtxKey{}).(bool)
	return v
}

// ModelInfo describes a model returned by the list_models MCP tool.
type ModelInfo struct {
	ID        string   `json:"id"`
	Modality  string   `json:"modality"`
	Providers []string `json:"providers"`
	Available bool     `json:"available"`
	IsRoute   bool     `json:"is_route,omitempty"`
}

// Backend abstracts gateway operations exposed through MCP tools (avoids import cycles).
type Backend interface {
	Version() string
	PublicBaseURL(r *http.Request) string
	MediaStore() *media.Store
	ListModels(modality string) []ModelInfo
	GenerateImage(ctx context.Context, req model.ImageGenRequest) (*model.ImageGenResponse, error)
	GenerateSpeech(ctx context.Context, req model.SpeechRequest) (*model.SpeechResponse, error)
	TranscribeAudio(ctx context.Context, req model.AudioTranscribeRequest) (*model.AudioTranscribeResponse, error)
	GenerateMusic(ctx context.Context, req model.MusicGenRequest) (*model.MusicGenResponse, error)
	GenerateEmbeddings(ctx context.Context, req model.EmbeddingRequest) (*model.EmbeddingResponse, error)
	EvaluateDecisions(ctx context.Context, req model.DecisionRequest) (*model.DecisionResponse, error)
	CreateMediaTask(ctx context.Context, req model.MediaTaskRequest) (*model.MediaTask, error)
	GetMediaTask(ctx context.Context, taskID string) (*model.MediaTask, error)
	FetchRemoteBytes(ctx context.Context, rawURL string, maxBytes int64) ([]byte, string, error)
}

type Server struct {
	backend Backend
}

func NewServer(backend Backend) *Server {
	return &Server{backend: backend}
}

type rpcRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

type rpcResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  interface{}     `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

type rpcError struct {
	Code    int         `json:"code"`
	Message string      `json:"message"`
	Data    interface{} `json:"data,omitempty"`
}

type ToolDefinition struct {
	Name        string                 `json:"name"`
	Description string                 `json:"description"`
	InputSchema map[string]interface{} `json:"inputSchema"`
}

// ServeHTTP handles Streamable HTTP MCP requests (POST JSON-RPC 2.0, DELETE session no-op, GET 405/SSE info).
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodDelete:
		w.WriteHeader(http.StatusOK)
		return
	case http.MethodGet:
		if strings.Contains(strings.ToLower(r.Header.Get("Accept")), "text/event-stream") {
			// Per MCP Streamable HTTP spec, servers without server-initiated SSE streams MUST return 405.
			w.Header().Set("Allow", "POST, DELETE, OPTIONS")
			http.Error(w, "Method Not Allowed", http.StatusMethodNotAllowed)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]interface{}{
			"name":        ServerName,
			"version":     s.backend.Version(),
			"transport":   "streamable-http",
			"protocol":    DefaultProtocolVersion,
			"tools_count": len(s.ToolDefinitions()),
		})
		return
	case http.MethodPost:
	default:
		w.Header().Set("Allow", "GET, POST, DELETE, OPTIONS")
		http.Error(w, "Method Not Allowed", http.StatusMethodNotAllowed)
		return
	}

	r.Body = http.MaxBytesReader(w, r.Body, maxRPCRequestBytes)
	body, err := io.ReadAll(r.Body)
	if err != nil {
		writeRPCError(w, http.StatusBadRequest, nil, -32700, "Failed to read JSON-RPC body: "+err.Error())
		return
	}

	var req rpcRequest
	if err := json.Unmarshal(body, &req); err != nil {
		writeRPCError(w, http.StatusBadRequest, nil, -32700, "Invalid JSON-RPC payload: "+err.Error())
		return
	}
	if req.JSONRPC != "" && req.JSONRPC != "2.0" {
		writeRPCError(w, http.StatusBadRequest, req.ID, -32600, "Unsupported jsonrpc version")
		return
	}

	// JSON-RPC notifications have no id; acknowledge with 202 Accepted.
	if len(req.ID) == 0 || string(req.ID) == "null" {
		w.WriteHeader(http.StatusAccepted)
		return
	}

	baseURL := s.backend.PublicBaseURL(r)
	result, rpcErr := s.dispatch(r.Context(), req.Method, req.Params, baseURL)
	if rpcErr != nil {
		writeRPCError(w, http.StatusOK, req.ID, rpcErr.Code, rpcErr.Message)
		return
	}

	protoVer := DefaultProtocolVersion
	if resMap, ok := result.(map[string]interface{}); ok {
		if v, ok := resMap["protocolVersion"].(string); ok && v != "" {
			protoVer = v
		} else {
			switch strings.TrimSpace(r.Header.Get("MCP-Protocol-Version")) {
			case "2024-11-05", "2025-03-26", "2025-06-18":
				protoVer = strings.TrimSpace(r.Header.Get("MCP-Protocol-Version"))
			}
		}
	} else {
		switch strings.TrimSpace(r.Header.Get("MCP-Protocol-Version")) {
		case "2024-11-05", "2025-03-26", "2025-06-18":
			protoVer = strings.TrimSpace(r.Header.Get("MCP-Protocol-Version"))
		}
	}

	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("MCP-Protocol-Version", protoVer)
	_ = json.NewEncoder(w).Encode(rpcResponse{
		JSONRPC: "2.0",
		ID:      req.ID,
		Result:  result,
	})
}

func writeRPCError(w http.ResponseWriter, status int, id json.RawMessage, code int, msg string) {
	if len(id) == 0 {
		id = json.RawMessage("null")
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(rpcResponse{
		JSONRPC: "2.0",
		ID:      id,
		Error:   &rpcError{Code: code, Message: msg},
	})
}

func (s *Server) dispatch(ctx context.Context, method string, params json.RawMessage, baseURL string) (interface{}, *rpcError) {
	switch method {
	case "initialize":
		ver := DefaultProtocolVersion
		var p struct {
			ProtocolVersion string `json:"protocolVersion"`
		}
		if len(params) > 0 && json.Unmarshal(params, &p) == nil {
			switch p.ProtocolVersion {
			case "2024-11-05", "2025-03-26", "2025-06-18":
				ver = p.ProtocolVersion
			}
		}
		return map[string]interface{}{
			"protocolVersion": ver,
			"capabilities": map[string]interface{}{
				"tools": map[string]interface{}{"listChanged": false},
			},
			"serverInfo": map[string]interface{}{
				"name":    ServerName,
				"version": s.backend.Version(),
			},
		}, nil

	case "ping":
		return map[string]interface{}{}, nil

	case "tools/list":
		return map[string]interface{}{
			"tools": s.ToolDefinitions(),
		}, nil

	case "tools/call":
		var call struct {
			Name      string                 `json:"name"`
			Arguments map[string]interface{} `json:"arguments"`
		}
		if err := json.Unmarshal(params, &call); err != nil {
			return nil, &rpcError{Code: -32602, Message: "Invalid tools/call params: " + err.Error()}
		}
		return s.callTool(ctx, strings.TrimSpace(call.Name), call.Arguments, baseURL), nil

	default:
		return nil, &rpcError{Code: -32601, Message: fmt.Sprintf("Method not found: %s", method)}
	}
}

func (s *Server) ToolDefinitions() []ToolDefinition {
	return []ToolDefinition{
		{
			Name:        "list_models",
			Description: "List models and virtual routes configured in the local OpenLapwing gateway, optionally filtered by modality (chat, image, audio_tts, audio_stt, music, video, embedding, decision).",
			InputSchema: map[string]interface{}{
				"type": "object",
				"properties": map[string]interface{}{
					"modality": map[string]interface{}{
						"type":        "string",
						"enum":        []string{"chat", "image", "audio_tts", "audio_stt", "music", "video", "embedding", "decision"},
						"description": "Optional modality filter.",
					},
				},
			},
		},
		{
			Name:        "generate_image",
			Description: "Generate one or more images via the local OpenLapwing gateway. By default saves outputs to ~/.lapwing/media/ and returns local file paths plus resource links to avoid bloating context with base64.",
			InputSchema: map[string]interface{}{
				"type":     "object",
				"required": []string{"prompt"},
				"properties": map[string]interface{}{
					"prompt":          map[string]interface{}{"type": "string", "description": "Text prompt describing the image to generate."},
					"model":           map[string]interface{}{"type": "string", "description": "Optional image model ID or route (defaults to auto)."},
					"provider":        map[string]interface{}{"type": "string", "description": "Optional explicit provider name."},
					"size":            map[string]interface{}{"type": "string", "description": "Image size such as 1024x1024, 1536x1024, or 1024x1536."},
					"aspect_ratio":    map[string]interface{}{"type": "string", "description": "Aspect ratio such as 1:1, 16:9, or 9:16."},
					"n":               map[string]interface{}{"type": "integer", "description": "Number of images to generate."},
					"quality":         map[string]interface{}{"type": "string", "description": "Optional quality hint (e.g. standard, hd, high)."},
					"negative_prompt": map[string]interface{}{"type": "string", "description": "Optional negative prompt."},
					"image_url":       map[string]interface{}{"type": "string", "description": "Optional reference image URL."},
					"return_base64":   map[string]interface{}{"type": "boolean", "description": "If true, also inline a base64 image content block when size <= 2 MiB."},
				},
			},
		},
		{
			Name:        "generate_speech",
			Description: "Synthesize speech (TTS) audio via the local OpenLapwing gateway. Saves the audio file to ~/.lapwing/media/ and returns its path and resource link.",
			InputSchema: map[string]interface{}{
				"type":     "object",
				"required": []string{"text"},
				"properties": map[string]interface{}{
					"text":         map[string]interface{}{"type": "string", "description": "Text to synthesize into speech."},
					"model":        map[string]interface{}{"type": "string", "description": "Optional TTS model ID (defaults to auto)."},
					"provider":     map[string]interface{}{"type": "string", "description": "Optional explicit provider name."},
					"voice":        map[string]interface{}{"type": "string", "description": "Voice name (e.g. alloy, Kore)."},
					"format":       map[string]interface{}{"type": "string", "description": "Audio format (mp3, wav, opus, aac, flac, pcm)."},
					"speed":        map[string]interface{}{"type": "number", "description": "Playback speed multiplier."},
					"instructions": map[string]interface{}{"type": "string", "description": "Optional tone/style instructions."},
				},
			},
		},
		{
			Name:        "transcribe_audio",
			Description: "Transcribe spoken audio (STT) into text via the local OpenLapwing gateway using an HTTP(S) audio_url or (on localhost) a local file_path.",
			InputSchema: map[string]interface{}{
				"type": "object",
				"properties": map[string]interface{}{
					"audio_url": map[string]interface{}{"type": "string", "description": "Public HTTP(S) URL to an audio file."},
					"file_path": map[string]interface{}{"type": "string", "description": "Local audio file path (permitted on localhost MCP connections only)."},
					"model":     map[string]interface{}{"type": "string", "description": "Optional STT model ID (defaults to auto)."},
					"provider":  map[string]interface{}{"type": "string", "description": "Optional explicit provider name."},
					"language":  map[string]interface{}{"type": "string", "description": "Optional ISO language hint (e.g. en, zh)."},
					"prompt":    map[string]interface{}{"type": "string", "description": "Optional transcription context prompt."},
				},
			},
		},
		{
			Name:        "generate_music",
			Description: "Generate music via the local OpenLapwing gateway (supports synchronous models like Lyria and asynchronous models like Suno/fal).",
			InputSchema: map[string]interface{}{
				"type":     "object",
				"required": []string{"prompt"},
				"properties": map[string]interface{}{
					"prompt":          map[string]interface{}{"type": "string", "description": "Description of the music to generate."},
					"model":           map[string]interface{}{"type": "string", "description": "Optional music model ID (defaults to auto)."},
					"provider":        map[string]interface{}{"type": "string", "description": "Optional explicit provider name."},
					"title":           map[string]interface{}{"type": "string", "description": "Optional track title."},
					"style":           map[string]interface{}{"type": "string", "description": "Optional genre/style tags."},
					"lyrics":          map[string]interface{}{"type": "string", "description": "Optional lyrics."},
					"instrumental":    map[string]interface{}{"type": "boolean", "description": "Generate instrumental only."},
					"negative_prompt": map[string]interface{}{"type": "string", "description": "Elements to avoid."},
					"duration":        map[string]interface{}{"type": "integer", "description": "Optional duration in seconds."},
				},
			},
		},
		{
			Name:        "generate_video",
			Description: "Submit an asynchronous video generation job via the local OpenLapwing gateway. Returns a task_id that can be polled with get_media_task.",
			InputSchema: map[string]interface{}{
				"type":     "object",
				"required": []string{"prompt"},
				"properties": map[string]interface{}{
					"prompt":          map[string]interface{}{"type": "string", "description": "Video prompt."},
					"model":           map[string]interface{}{"type": "string", "description": "Optional video model ID (defaults to auto)."},
					"provider":        map[string]interface{}{"type": "string", "description": "Optional explicit provider name."},
					"duration":        map[string]interface{}{"type": "integer", "description": "Duration in seconds."},
					"aspect_ratio":    map[string]interface{}{"type": "string", "description": "Aspect ratio such as 16:9 or 9:16."},
					"size":            map[string]interface{}{"type": "string", "description": "Optional video resolution size."},
					"resolution":      map[string]interface{}{"type": "string", "description": "Optional resolution preset (e.g. 720p, 1080p)."},
					"image_url":       map[string]interface{}{"type": "string", "description": "Optional first-frame reference image URL."},
					"negative_prompt": map[string]interface{}{"type": "string", "description": "Optional negative prompt."},
				},
			},
		},
		{
			Name:        "get_media_task",
			Description: "Query (and refresh on demand) an asynchronous media generation task by task_id.",
			InputSchema: map[string]interface{}{
				"type":     "object",
				"required": []string{"task_id"},
				"properties": map[string]interface{}{
					"task_id": map[string]interface{}{"type": "string", "description": "Task ID returned by generate_video, generate_music, or async generate_image."},
				},
			},
		},
		// Flat JSON Schema properties (avoiding top-level anyOf/type-tuples) for universal compatibility
		// across MCP 2025-06-18 clients (Claude Code, Codex strict schema, Antigravity CLI, OpenCode, Pi, OpenClaw, Hermes):
		// https://modelcontextprotocol.io/specification/2025-06-18/server/tools
		{
			Name:        "create_embeddings",
			Description: "Generate vector embeddings (and automatic cosine similarity when comparing 2 texts) via the local OpenLapwing gateway across configured embedding providers (OpenAI, Gemini Embedding 2, NVIDIA NIM, Volcengine Ark, Mistral, Voyage AI, Cohere, Cloudflare, OpenRouter).",
			InputSchema: map[string]interface{}{
				"type": "object",
				"properties": map[string]interface{}{
					"input":          map[string]interface{}{"type": "string", "description": "Single text string to embed (provide either input or inputs)."},
					"inputs":         map[string]interface{}{"type": "array", "items": map[string]interface{}{"type": "string"}, "description": "Optional batch of text strings to embed (passing 2 texts automatically computes cosine_similarity)."},
					"model":          map[string]interface{}{"type": "string", "description": "Optional embedding model ID or custom route (defaults to auto)."},
					"provider":       map[string]interface{}{"type": "string", "description": "Optional explicit provider name."},
					"dimensions":     map[string]interface{}{"type": "integer", "description": "Optional target output vector dimensionality (e.g. 768, 1024, 1536, 3072)."},
					"return_vectors": map[string]interface{}{"type": "boolean", "description": "Set true to include full float64 embedding vectors in the response (omitted by default to keep agent context compact)."},
				},
			},
		},
		{
			Name:        "evaluate_decisions",
			Description: "Evaluate calibrated binary (yes/no noul), categorical (choice), or rubric (score) decision questions over shared input text via the local OpenLapwing gateway (Gemini Decision, OpenRouter pplx-decider, NVIDIA Nemotron Decision, OpenAI Decisions).",
			InputSchema: map[string]interface{}{
				"type":     "object",
				"required": []string{"input", "questions"},
				"properties": map[string]interface{}{
					"input":     map[string]interface{}{"type": "string", "description": "Shared input text or JSON context to evaluate."},
					"questions": map[string]interface{}{"type": "object", "description": "Keyed map of decision questions (each with type: noul|choice|score, instructions, and optional criteria)."},
					"model":     map[string]interface{}{"type": "string", "description": "Optional decision model ID (defaults to auto)."},
					"provider":  map[string]interface{}{"type": "string", "description": "Optional explicit provider name."},
				},
			},
		},
	}
}

func toolErrorResult(msg string) map[string]interface{} {
	return map[string]interface{}{
		"isError": true,
		"content": []map[string]interface{}{
			{"type": "text", "text": msg},
		},
	}
}

func toolJSONResult(summary interface{}, extraContent ...map[string]interface{}) map[string]interface{} {
	b, _ := json.MarshalIndent(summary, "", "  ")
	content := make([]map[string]interface{}, 0, 1+len(extraContent))
	content = append(content, map[string]interface{}{
		"type": "text",
		"text": string(b),
	})
	content = append(content, extraContent...)
	return map[string]interface{}{
		"content":           content,
		"structuredContent": summary,
	}
}

func isAllowedLocalAudioExt(ext string) bool {
	switch strings.ToLower(strings.TrimSpace(ext)) {
	case ".mp3", ".wav", ".m4a", ".mp4", ".ogg", ".opus", ".flac", ".aac", ".webm", ".mpeg", ".mpga", ".oga", ".amr", ".wma", ".aiff", ".aif":
		return true
	default:
		return false
	}
}

func isForbiddenLocalTranscribePath(realPath string) bool {
	slashed := strings.ToLower(filepath.ToSlash(filepath.Clean(realPath)))
	for _, sysPref := range []string{"/etc/", "/private/etc/", "/proc/", "/sys/", "/dev/", "/var/run/", "/private/var/run/"} {
		if strings.HasPrefix(slashed, sysPref) {
			return true
		}
	}
	for _, seg := range strings.Split(slashed, "/") {
		switch seg {
		case ".ssh", ".aws", ".gnupg", ".lapwing", ".kube", ".docker", ".npmrc", ".netrc", ".env":
			return true
		}
	}
	if strings.Contains(slashed, "/.config/gcloud/") || strings.Contains(slashed, "/.config/gh/") {
		return true
	}
	return false
}

// looksLikeAudioOrMediaBytes rejects obvious plaintext/code/JSON/PEM files renamed with an audio extension.
func looksLikeAudioOrMediaBytes(b []byte) bool {
	if len(b) < 4 {
		return false
	}
	// Check AMR magic before rejecting "#!" shell shebangs.
	if (len(b) >= 6 && string(b[:6]) == "#!AMR\n") || (len(b) >= 9 && string(b[:9]) == "#!AMR-WB\n") {
		return true
	}
	// Reject obvious PEM/JSON/XML/HTML/shebang plaintext secrets disguised as audio.
	trimmed := strings.TrimSpace(string(b[:minInt(len(b), 64)]))
	for _, badPref := range []string{"-----BEGIN ", "{", "[", "<!DOCTYPE", "<html", "<?xml", "#!"} {
		if strings.HasPrefix(trimmed, badPref) {
			return false
		}
	}
	// Known audio/media magic headers: RIFF/WAVE, ID3, MP3 frame sync, OggS, fLaC, MP4/M4A ftyp, WebM/EBML, FORM/AIFF, ASF/WMA.
	if len(b) >= 4 {
		h4 := string(b[:4])
		if h4 == "RIFF" || h4 == "OggS" || h4 == "fLaC" || h4 == "FORM" || strings.HasPrefix(h4, "ID3") {
			return true
		}
		if b[0] == 0x1A && b[1] == 0x45 && b[2] == 0xDF && b[3] == 0xA3 {
			return true // WebM / Matroska
		}
		if b[0] == 0x30 && b[1] == 0x26 && b[2] == 0xB2 && b[3] == 0x75 {
			return true // ASF / WMA
		}
		if b[0] == 0xFF && (b[1]&0xE0) == 0xE0 {
			return true // MP3 / ADTS AAC frame sync
		}
		if len(b) >= 8 && string(b[4:8]) == "ftyp" {
			return true // MP4 / M4A
		}
	}
	detected := strings.ToLower(http.DetectContentType(b))
	return strings.HasPrefix(detected, "audio/") || strings.HasPrefix(detected, "video/")
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}

func strArg(args map[string]interface{}, key string) string {
	if args == nil {
		return ""
	}
	s, _ := args[key].(string)
	return strings.TrimSpace(s)
}

func boolArg(args map[string]interface{}, key string) bool {
	if args == nil {
		return false
	}
	b, _ := args[key].(bool)
	return b
}

func intArg(args map[string]interface{}, key string) int {
	if args == nil {
		return 0
	}
	switch v := args[key].(type) {
	case float64:
		return int(v)
	case int:
		return v
	default:
		return 0
	}
}

func floatArgPtr(args map[string]interface{}, key string) *float64 {
	if args == nil {
		return nil
	}
	if v, ok := args[key].(float64); ok {
		return &v
	}
	return nil
}

func (s *Server) callTool(ctx context.Context, name string, args map[string]interface{}, baseURL string) map[string]interface{} {
	switch name {
	case "list_models":
		mod := strArg(args, "modality")
		items := s.backend.ListModels(mod)
		return toolJSONResult(map[string]interface{}{
			"modality": mod,
			"count":    len(items),
			"models":   items,
		})

	case "generate_image":
		prompt := strArg(args, "prompt")
		if prompt == "" {
			return toolErrorResult("prompt is required")
		}
		resp, err := s.backend.GenerateImage(ctx, model.ImageGenRequest{
			Prompt:         prompt,
			Model:          strArg(args, "model"),
			TargetProvider: strArg(args, "provider"),
			Size:           strArg(args, "size"),
			AspectRatio:    strArg(args, "aspect_ratio"),
			N:              intArg(args, "n"),
			Quality:        strArg(args, "quality"),
			NegativePrompt: strArg(args, "negative_prompt"),
			ImageURL:       strArg(args, "image_url"),
			Client:         "MCP Client",
		})
		if err != nil {
			return toolErrorResult(err.Error())
		}
		if resp.Task != nil {
			resp.Task.ContentURL = fmt.Sprintf("%s/v1/tasks/%s/content", baseURL, resp.Task.ID)
			return toolJSONResult(map[string]interface{}{
				"status":      resp.Task.Status,
				"modality":    "image",
				"task_id":     resp.Task.ID,
				"provider":    resp.ProviderUsed,
				"model":       resp.ExecutedModel,
				"content_url": resp.Task.ContentURL,
				"note":        "Image task is running asynchronously. Poll with get_media_task.",
			})
		}

		store := s.backend.MediaStore()
		wantB64 := boolArg(args, "return_base64")
		outputs := make([]map[string]interface{}, 0, len(resp.Data))
		extraBlocks := make([]map[string]interface{}, 0)

		for _, img := range resp.Data {
			var rawBytes []byte
			mime := img.MimeType
			if mime == "" {
				mime = "image/png"
			}
			if img.B64JSON != "" {
				rawBytes, _ = base64.StdEncoding.DecodeString(img.B64JSON)
			} else if img.URL != "" {
				if dl, ct, dlErr := s.backend.FetchRemoteBytes(ctx, img.URL, media.MaxStoredMediaBytes); dlErr == nil {
					rawBytes = dl
					if ct != "" {
						mime = ct
					}
				}
			}
			item := map[string]interface{}{
				"mime_type": mime,
			}
			if img.RevisedPrompt != "" {
				item["revised_prompt"] = img.RevisedPrompt
			}
			saved := false
			if len(rawBytes) > 0 && store != nil {
				if meta, sErr := store.SaveBytes(rawBytes, mime, ".png"); sErr == nil {
					saved = true
					resURL := fmt.Sprintf("%s/v1/media/%s", baseURL, meta.ID)
					item["media_id"] = meta.ID
					item["local_path"] = meta.Path
					item["resource_url"] = resURL
					item["bytes"] = meta.Size
					extraBlocks = append(extraBlocks, map[string]interface{}{
						"type":     "resource_link",
						"uri":      resURL,
						"name":     meta.Filename,
						"mimeType": meta.MimeType,
					})
				}
			}
			if !saved && img.URL != "" {
				item["url"] = img.URL
				extraBlocks = append(extraBlocks, map[string]interface{}{
					"type":     "resource_link",
					"uri":      img.URL,
					"name":     "generated-image",
					"mimeType": mime,
				})
			} else if !saved && len(rawBytes) > 0 && !wantB64 {
				return toolErrorResult("failed to save generated image to local media cache")
			}
			if wantB64 && len(rawBytes) > 0 && len(rawBytes) <= maxInlineBase64Bytes {
				extraBlocks = append(extraBlocks, map[string]interface{}{
					"type":     "image",
					"data":     base64.StdEncoding.EncodeToString(rawBytes),
					"mimeType": mime,
				})
			}
			outputs = append(outputs, item)
		}
		return toolJSONResult(map[string]interface{}{
			"provider": resp.ProviderUsed,
			"model":    resp.ExecutedModel,
			"images":   outputs,
		}, extraBlocks...)

	case "generate_speech":
		text := strArg(args, "text")
		if text == "" {
			text = strArg(args, "input")
		}
		if text == "" {
			return toolErrorResult("text is required")
		}
		format := strArg(args, "format")
		if format == "" {
			format = strArg(args, "response_format")
		}
		resp, err := s.backend.GenerateSpeech(ctx, model.SpeechRequest{
			Input:          text,
			Model:          strArg(args, "model"),
			TargetProvider: strArg(args, "provider"),
			Voice:          strArg(args, "voice"),
			ResponseFormat: format,
			Speed:          floatArgPtr(args, "speed"),
			Instructions:   strArg(args, "instructions"),
			Client:         "MCP Client",
		})
		if err != nil {
			return toolErrorResult(err.Error())
		}
		if resp.Task != nil {
			resp.Task.ContentURL = fmt.Sprintf("%s/v1/tasks/%s/content", baseURL, resp.Task.ID)
			return toolJSONResult(map[string]interface{}{
				"status":      resp.Task.Status,
				"modality":    "audio_tts",
				"task_id":     resp.Task.ID,
				"provider":    resp.ProviderUsed,
				"model":       resp.ExecutedModel,
				"content_url": resp.Task.ContentURL,
			})
		}
		store := s.backend.MediaStore()
		out := map[string]interface{}{
			"provider":  resp.ProviderUsed,
			"model":     resp.ExecutedModel,
			"mime_type": resp.ContentType,
		}
		var extra []map[string]interface{}
		saved := false
		if len(resp.AudioBytes) > 0 && store != nil {
			if meta, sErr := store.SaveBytes(resp.AudioBytes, resp.ContentType, ".mp3"); sErr == nil {
				saved = true
				resURL := fmt.Sprintf("%s/v1/media/%s", baseURL, meta.ID)
				out["media_id"] = meta.ID
				out["local_path"] = meta.Path
				out["resource_url"] = resURL
				out["bytes"] = meta.Size
				extra = append(extra, map[string]interface{}{
					"type":     "resource_link",
					"uri":      resURL,
					"name":     meta.Filename,
					"mimeType": meta.MimeType,
				})
			}
		}
		if !saved && resp.AudioURL != "" {
			out["audio_url"] = resp.AudioURL
		} else if !saved && len(resp.AudioBytes) > 0 {
			return toolErrorResult("failed to save generated speech to local media cache")
		}
		return toolJSONResult(out, extra...)

	case "transcribe_audio":
		audioURL := strArg(args, "audio_url")
		filePath := strArg(args, "file_path")
		req := model.AudioTranscribeRequest{
			AudioURL:       audioURL,
			Model:          strArg(args, "model"),
			TargetProvider: strArg(args, "provider"),
			Language:       strArg(args, "language"),
			Prompt:         strArg(args, "prompt"),
			Client:         "MCP Client",
		}
		if filePath != "" {
			if !isLocalCaller(ctx) {
				return toolErrorResult("file_path is only permitted for localhost MCP callers; pass audio_url instead")
			}
			clean := filepath.Clean(filePath)
			realPath, symErr := filepath.EvalSymlinks(clean)
			if symErr != nil {
				return toolErrorResult("file_path must refer to a readable regular file")
			}
			if isForbiddenLocalTranscribePath(realPath) {
				return toolErrorResult("file_path points to a restricted system or credential directory")
			}
			f, openErr := os.Open(realPath)
			if openErr != nil {
				return toolErrorResult("file_path must refer to a readable regular file")
			}
			info, statErr := f.Stat()
			if statErr != nil || !info.Mode().IsRegular() {
				_ = f.Close()
				return toolErrorResult("file_path must refer to a readable regular file")
			}
			if !isAllowedLocalAudioExt(filepath.Ext(realPath)) {
				_ = f.Close()
				return toolErrorResult("file_path must resolve to an audio/media extension (e.g. .mp3, .wav, .m4a, .ogg, .flac, .webm)")
			}
			if info.Size() > maxLocalTranscribeBytes {
				_ = f.Close()
				return toolErrorResult(fmt.Sprintf("audio file exceeds %d byte limit", maxLocalTranscribeBytes))
			}
			b, err := io.ReadAll(io.LimitReader(f, maxLocalTranscribeBytes+1))
			_ = f.Close()
			if err != nil {
				return toolErrorResult("failed to read file_path: " + err.Error())
			}
			if int64(len(b)) > maxLocalTranscribeBytes {
				return toolErrorResult(fmt.Sprintf("audio file exceeds %d byte limit", maxLocalTranscribeBytes))
			}
			if !looksLikeAudioOrMediaBytes(b) {
				return toolErrorResult("file_path content does not appear to be a valid audio or media file")
			}
			req.FileData = b
			req.FileName = filepath.Base(realPath)
			req.MimeType = media.MimeTypeForExt(filepath.Ext(realPath))
		}
		if len(req.FileData) == 0 && audioURL == "" {
			return toolErrorResult("either audio_url or file_path is required")
		}
		resp, err := s.backend.TranscribeAudio(ctx, req)
		if err != nil {
			return toolErrorResult(err.Error())
		}
		return toolJSONResult(map[string]interface{}{
			"provider": resp.ProviderUsed,
			"model":    resp.ExecutedModel,
			"language": resp.Language,
			"text":     resp.Text,
		})

	case "generate_music":
		prompt := strArg(args, "prompt")
		if prompt == "" {
			return toolErrorResult("prompt is required")
		}
		resp, err := s.backend.GenerateMusic(ctx, model.MusicGenRequest{
			Prompt:         prompt,
			Model:          strArg(args, "model"),
			TargetProvider: strArg(args, "provider"),
			Title:          strArg(args, "title"),
			Style:          strArg(args, "style"),
			Lyrics:         strArg(args, "lyrics"),
			Instrumental:   boolArg(args, "instrumental"),
			NegativePrompt: strArg(args, "negative_prompt"),
			Duration:       intArg(args, "duration"),
			Client:         "MCP Client",
		})
		if err != nil {
			return toolErrorResult(err.Error())
		}
		if resp.Task != nil {
			resp.Task.ContentURL = fmt.Sprintf("%s/v1/tasks/%s/content", baseURL, resp.Task.ID)
			return toolJSONResult(map[string]interface{}{
				"status":      resp.Task.Status,
				"modality":    "music",
				"task_id":     resp.Task.ID,
				"provider":    resp.ProviderUsed,
				"model":       resp.ExecutedModel,
				"content_url": resp.Task.ContentURL,
				"note":        "Music generation task submitted. Poll with get_media_task.",
			})
		}
		store := s.backend.MediaStore()
		out := map[string]interface{}{
			"provider":  resp.ProviderUsed,
			"model":     resp.ExecutedModel,
			"mime_type": resp.ContentType,
		}
		var extra []map[string]interface{}
		rawAudio := resp.AudioBytes
		if len(rawAudio) == 0 && resp.AudioB64 != "" {
			rawAudio, _ = base64.StdEncoding.DecodeString(resp.AudioB64)
		}
		saved := false
		if len(rawAudio) > 0 && store != nil {
			if meta, sErr := store.SaveBytes(rawAudio, resp.ContentType, ".wav"); sErr == nil {
				saved = true
				resURL := fmt.Sprintf("%s/v1/media/%s", baseURL, meta.ID)
				out["media_id"] = meta.ID
				out["local_path"] = meta.Path
				out["resource_url"] = resURL
				out["bytes"] = meta.Size
				extra = append(extra, map[string]interface{}{
					"type":     "resource_link",
					"uri":      resURL,
					"name":     meta.Filename,
					"mimeType": meta.MimeType,
				})
			}
		}
		if !saved && resp.AudioURL != "" {
			out["audio_url"] = resp.AudioURL
		} else if !saved && len(rawAudio) > 0 {
			return toolErrorResult("failed to save generated music to local media cache")
		}
		return toolJSONResult(out, extra...)

	case "generate_video":
		prompt := strArg(args, "prompt")
		if prompt == "" {
			return toolErrorResult("prompt is required")
		}
		task, err := s.backend.CreateMediaTask(ctx, model.MediaTaskRequest{
			Modality:       "video",
			Prompt:         prompt,
			Model:          strArg(args, "model"),
			TargetProvider: strArg(args, "provider"),
			Duration:       intArg(args, "duration"),
			AspectRatio:    strArg(args, "aspect_ratio"),
			Size:           strArg(args, "size"),
			Resolution:     strArg(args, "resolution"),
			ImageURL:       strArg(args, "image_url"),
			NegativePrompt: strArg(args, "negative_prompt"),
			Client:         "MCP Client",
		})
		if err != nil {
			return toolErrorResult(err.Error())
		}
		contentURL := fmt.Sprintf("%s/v1/tasks/%s/content", baseURL, task.ID)
		return toolJSONResult(map[string]interface{}{
			"task_id":     task.ID,
			"modality":    "video",
			"status":      task.Status,
			"progress":    task.Progress,
			"provider":    task.Provider,
			"model":       task.Model,
			"content_url": contentURL,
			"output_url":  task.OutputURL,
			"created_at":  task.CreatedAt,
			"note":        "Poll with get_media_task until status is completed or failed.",
		})

	case "get_media_task":
		taskID := strArg(args, "task_id")
		if taskID == "" {
			return toolErrorResult("task_id is required")
		}
		task, err := s.backend.GetMediaTask(ctx, taskID)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) || strings.Contains(strings.ToLower(err.Error()), "no rows") {
				return toolErrorResult("media task not found: " + taskID)
			}
			return toolErrorResult(err.Error())
		}
		out := map[string]interface{}{
			"task_id":     task.ID,
			"modality":    task.Modality,
			"status":      task.Status,
			"progress":    task.Progress,
			"provider":    task.Provider,
			"model":       task.Model,
			"output_url":  task.OutputURL,
			"content_url": fmt.Sprintf("%s/v1/tasks/%s/content", baseURL, task.ID),
			"mime_type":   task.MimeType,
			"error":       task.ErrorMsg,
			"updated_at":  task.UpdatedAt,
		}
		var extra []map[string]interface{}
		if task.LocalMediaID != "" {
			if store := s.backend.MediaStore(); store != nil {
				if meta, mErr := store.Resolve(task.LocalMediaID); mErr == nil {
					resURL := fmt.Sprintf("%s/v1/media/%s", baseURL, meta.ID)
					out["local_path"] = meta.Path
					out["resource_url"] = resURL
					extra = append(extra, map[string]interface{}{
						"type":     "resource_link",
						"uri":      resURL,
						"name":     meta.Filename,
						"mimeType": meta.MimeType,
					})
				}
			}
		} else if task.Status == model.MediaTaskStatusCompleted && task.OutputURL != "" {
			extra = append(extra, map[string]interface{}{
				"type":     "resource_link",
				"uri":      out["content_url"],
				"name":     task.ID,
				"mimeType": task.MimeType,
			})
		}
		if task.ExpiresAt > 0 {
			out["expires_at"] = time.Unix(task.ExpiresAt, 0).UTC().Format(time.RFC3339)
		}
		return toolJSONResult(out, extra...)

	case "create_embeddings":
		var inputs []string
		if arr, ok := args["inputs"].([]interface{}); ok {
			for _, item := range arr {
				if s, ok := item.(string); ok && strings.TrimSpace(s) != "" {
					inputs = append(inputs, s)
				}
			}
		}
		if len(inputs) == 0 {
			if arr, ok := args["input"].([]interface{}); ok {
				for _, item := range arr {
					if s, ok := item.(string); ok && strings.TrimSpace(s) != "" {
						inputs = append(inputs, s)
					}
				}
			} else if single := strArg(args, "input"); single != "" {
				inputs = []string{single}
			}
		}
		if len(inputs) == 0 {
			return toolErrorResult("input (or inputs array) is required")
		}
		resp, err := s.backend.GenerateEmbeddings(ctx, model.EmbeddingRequest{
			Model:          strArg(args, "model"),
			TargetProvider: strArg(args, "provider"),
			Inputs:         inputs,
			Dimensions:     intArg(args, "dimensions"),
			Client:         "MCP Client",
		})
		if err != nil {
			return toolErrorResult(err.Error())
		}
		returnVectors := boolArg(args, "return_vectors")
		decoded := make([][]float64, 0, len(resp.Data))
		for _, d := range resp.Data {
			vals, _ := d.FloatValues()
			decoded = append(decoded, vals)
		}
		var firstVals []float64
		if len(decoded) > 0 {
			firstVals = decoded[0]
		}
		preview := firstVals
		if len(preview) > 16 {
			preview = preview[:16]
		}
		out := map[string]interface{}{
			"provider":       resp.ProviderUsed,
			"model":          resp.ExecutedModel,
			"count":          len(decoded),
			"dimensions":     len(firstVals),
			"preview_values": preview,
			"prompt_tokens":  resp.Usage.PromptTokens,
		}
		if len(decoded) >= 2 && len(decoded[0]) > 0 && len(decoded[0]) == len(decoded[1]) {
			var dot, nA, nB float64
			for i := range decoded[0] {
				dot += decoded[0][i] * decoded[1][i]
				nA += decoded[0][i] * decoded[0][i]
				nB += decoded[1][i] * decoded[1][i]
			}
			if nA > 0 && nB > 0 {
				out["cosine_similarity"] = dot / (math.Sqrt(nA) * math.Sqrt(nB))
			}
		}
		if returnVectors {
			out["embeddings"] = decoded
		}
		return toolJSONResult(out)

	case "evaluate_decisions":
		rawPayload, err := json.Marshal(args)
		if err != nil {
			return toolErrorResult("invalid arguments: " + err.Error())
		}
		decReq, err := model.ParseDecisionRequestJSON(rawPayload)
		if err != nil {
			return toolErrorResult(err.Error())
		}
		decReq.Client = "MCP Client"
		resp, err := s.backend.EvaluateDecisions(ctx, decReq)
		if err != nil {
			return toolErrorResult(err.Error())
		}
		return toolJSONResult(map[string]interface{}{
			"provider":     resp.ProviderUsed,
			"model":        resp.ExecutedModel,
			"answers":      resp.Answers,
			"input_tokens": resp.Usage.TotalInputTokens,
		})

	default:
		return toolErrorResult(fmt.Sprintf("Unknown MCP tool: %s", name))
	}
}
