package model

import "encoding/json"

// ImageGenRequest represents a normalized OpenAI-compatible image generation request.
type ImageGenRequest struct {
	Prompt         string                 `json:"prompt"`
	Model          string                 `json:"model,omitempty"`
	Provider       string                 `json:"provider,omitempty"`
	TargetProvider string                 `json:"target_provider,omitempty"`
	NoFallback     bool                   `json:"no_fallback,omitempty"`
	N              int                    `json:"n,omitempty"`
	Size           string                 `json:"size,omitempty"`
	AspectRatio    string                 `json:"aspect_ratio,omitempty"`
	Quality        string                 `json:"quality,omitempty"`
	Style          string                 `json:"style,omitempty"`
	ResponseFormat string                 `json:"response_format,omitempty"` // "url" | "b64_json"
	Background     string                 `json:"background,omitempty"`
	OutputFormat   string                 `json:"output_format,omitempty"`
	NegativePrompt string                 `json:"negative_prompt,omitempty"`
	ImageURL       string                 `json:"image_url,omitempty"`
	Seed           *int64                 `json:"seed,omitempty"`
	Extra          map[string]interface{} `json:"extra,omitempty"`
	Client         string                 `json:"-"`
}

type ImageGenData struct {
	URL           string `json:"url,omitempty"`
	B64JSON       string `json:"b64_json,omitempty"`
	MimeType      string `json:"mime_type,omitempty"`
	RevisedPrompt string `json:"revised_prompt,omitempty"`
}

type ImageGenResponse struct {
	Created       int64          `json:"created"`
	Data          []ImageGenData `json:"data"`
	Model         string         `json:"model,omitempty"`
	ProviderUsed  string         `json:"provider_used,omitempty"`
	ExecutedModel string         `json:"executed_model,omitempty"`
	FailoverUsed  bool           `json:"failover_used,omitempty"`
	// Task is populated only when an upstream provider returned an asynchronous job.
	Task *MediaTask `json:"task,omitempty"`
}

// SpeechRequest represents a normalized TTS request (/v1/audio/speech).
type SpeechRequest struct {
	Model          string                 `json:"model,omitempty"`
	Input          string                 `json:"input"`
	Text           string                 `json:"text,omitempty"`
	Voice          string                 `json:"voice,omitempty"`
	ResponseFormat string                 `json:"response_format,omitempty"` // mp3 | wav | opus | aac | flac | pcm
	Speed          *float64               `json:"speed,omitempty"`
	Instructions   string                 `json:"instructions,omitempty"`
	Language       string                 `json:"language,omitempty"`
	Provider       string                 `json:"provider,omitempty"`
	TargetProvider string                 `json:"target_provider,omitempty"`
	NoFallback     bool                   `json:"no_fallback,omitempty"`
	Extra          map[string]interface{} `json:"extra,omitempty"`
	Client         string                 `json:"-"`
}

func (r SpeechRequest) EffectiveText() string {
	if r.Input != "" {
		return r.Input
	}
	return r.Text
}

type SpeechResponse struct {
	AudioBytes    []byte     `json:"-"`
	AudioURL      string     `json:"audio_url,omitempty"`
	ContentType   string     `json:"content_type"`
	Format        string     `json:"format"`
	ProviderUsed  string     `json:"provider_used,omitempty"`
	ExecutedModel string     `json:"executed_model,omitempty"`
	FailoverUsed  bool       `json:"failover_used,omitempty"`
	Task          *MediaTask `json:"task,omitempty"`
}

// AudioTranscribeRequest represents a normalized STT request (/v1/audio/transcriptions).
type AudioTranscribeRequest struct {
	Model          string   `json:"model,omitempty"`
	FileData       []byte   `json:"-"`
	FileName       string   `json:"file_name,omitempty"`
	MimeType       string   `json:"mime_type,omitempty"`
	AudioURL       string   `json:"audio_url,omitempty"`
	Language       string   `json:"language,omitempty"`
	Prompt         string   `json:"prompt,omitempty"`
	ResponseFormat string   `json:"response_format,omitempty"` // json | text | verbose_json | srt | vtt
	Temperature    *float64 `json:"temperature,omitempty"`
	Provider       string   `json:"provider,omitempty"`
	TargetProvider string   `json:"target_provider,omitempty"`
	NoFallback     bool     `json:"no_fallback,omitempty"`
	Client         string   `json:"-"`
}

type AudioTranscribeResponse struct {
	Text          string          `json:"text"`
	Language      string          `json:"language,omitempty"`
	Duration      float64         `json:"duration,omitempty"`
	RawJSON       json.RawMessage `json:"-"`
	ProviderUsed  string          `json:"provider_used,omitempty"`
	ExecutedModel string          `json:"executed_model,omitempty"`
	FailoverUsed  bool            `json:"failover_used,omitempty"`
}

// MusicGenRequest represents a normalized music generation request (/v1/audio/music).
type MusicGenRequest struct {
	Prompt          string                 `json:"prompt"`
	NegativePrompt  string                 `json:"negative_prompt,omitempty"`
	Model           string                 `json:"model,omitempty"`
	Title           string                 `json:"title,omitempty"`
	Style           string                 `json:"style,omitempty"`
	Lyrics          string                 `json:"lyrics,omitempty"`
	Instrumental    bool                   `json:"instrumental,omitempty"`
	Duration        int                    `json:"duration,omitempty"`
	DurationSeconds int                    `json:"duration_seconds,omitempty"`
	SampleCount     int                    `json:"sample_count,omitempty"`
	Seed            *int64                 `json:"seed,omitempty"`
	Provider        string                 `json:"provider,omitempty"`
	TargetProvider  string                 `json:"target_provider,omitempty"`
	NoFallback      bool                   `json:"no_fallback,omitempty"`
	Extra           map[string]interface{} `json:"extra,omitempty"`
	Client          string                 `json:"-"`
}

type MusicGenResponse struct {
	AudioBytes    []byte     `json:"-"`
	AudioB64      string     `json:"b64_json,omitempty"`
	AudioURL      string     `json:"audio_url,omitempty"`
	ContentType   string     `json:"content_type,omitempty"`
	Format        string     `json:"format,omitempty"`
	ProviderUsed  string     `json:"provider_used,omitempty"`
	ExecutedModel string     `json:"executed_model,omitempty"`
	FailoverUsed  bool       `json:"failover_used,omitempty"`
	Task          *MediaTask `json:"task,omitempty"`
}

// MediaTaskRequest represents an asynchronous media job request (video, async music, async image).
type MediaTaskRequest struct {
	Modality       string                 `json:"modality,omitempty"` // video | music | image | audio_tts
	Model          string                 `json:"model,omitempty"`
	Prompt         string                 `json:"prompt"`
	NegativePrompt string                 `json:"negative_prompt,omitempty"`
	ImageURL       string                 `json:"image_url,omitempty"`
	LastFrameURL   string                 `json:"last_frame_url,omitempty"`
	AspectRatio    string                 `json:"aspect_ratio,omitempty"`
	Size           string                 `json:"size,omitempty"`
	Resolution     string                 `json:"resolution,omitempty"`
	Duration       int                    `json:"duration,omitempty"`
	Style          string                 `json:"style,omitempty"`
	Title          string                 `json:"title,omitempty"`
	Lyrics         string                 `json:"lyrics,omitempty"`
	Instrumental   bool                   `json:"instrumental,omitempty"`
	Voice          string                 `json:"voice,omitempty"`
	ResponseFormat string                 `json:"response_format,omitempty"`
	Seed           *int64                 `json:"seed,omitempty"`
	Provider       string                 `json:"provider,omitempty"`
	TargetProvider string                 `json:"target_provider,omitempty"`
	NoFallback     bool                   `json:"no_fallback,omitempty"`
	Extra          map[string]interface{} `json:"extra,omitempty"`
	Client         string                 `json:"-"`
}

const (
	MediaTaskStatusQueued     = "queued"
	MediaTaskStatusInProgress = "in_progress"
	MediaTaskStatusCompleted  = "completed"
	MediaTaskStatusFailed     = "failed"
)

// MediaTask is the unified persisted representation of an asynchronous generation job.
type MediaTask struct {
	ID             string `json:"id"`
	Object         string `json:"object"`
	Modality       string `json:"modality"`
	Provider       string `json:"provider"`
	Model          string `json:"model"`
	UpstreamTaskID string `json:"upstream_task_id,omitempty"`
	StatusURL      string `json:"-"`
	ResponseURL    string `json:"-"`
	Status         string `json:"status"` // queued | in_progress | completed | failed
	Progress       int    `json:"progress"`
	PromptSummary  string `json:"prompt_summary,omitempty"`
	OutputURL      string `json:"output_url,omitempty"`
	VideoURL       string `json:"video_url,omitempty"`
	AudioURL       string `json:"audio_url,omitempty"`
	ImageURL       string `json:"image_url,omitempty"`
	ContentURL     string `json:"content_url,omitempty"`
	LocalMediaID   string `json:"local_media_id,omitempty"`
	MimeType       string `json:"mime_type,omitempty"`
	ErrorMsg       string `json:"error,omitempty"`
	Client         string `json:"client,omitempty"`
	CreatedAt      int64  `json:"created_at"`
	UpdatedAt      int64  `json:"updated_at"`
	CompletedAt    int64  `json:"completed_at,omitempty"`
	ExpiresAt      int64  `json:"expires_at,omitempty"`
	// InlineBytes holds transient bytes returned by an upstream query (e.g. Vertex Veo inline video) so the server can cache them locally without storing blobs in SQLite.
	InlineBytes []byte `json:"-"`
}

func (t *MediaTask) IsTerminal() bool {
	return t != nil && (t.Status == MediaTaskStatusCompleted || t.Status == MediaTaskStatusFailed)
}

func (t *MediaTask) FillURLAliases() {
	if t == nil {
		return
	}
	if t.Object == "" {
		switch t.Modality {
		case "video":
			t.Object = "video.task"
		case "music":
			t.Object = "music.task"
		case "image":
			t.Object = "image.task"
		default:
			t.Object = "media.task"
		}
	}
	if t.OutputURL != "" {
		switch t.Modality {
		case "video":
			if t.VideoURL == "" {
				t.VideoURL = t.OutputURL
			}
		case "music", "audio_tts":
			if t.AudioURL == "" {
				t.AudioURL = t.OutputURL
			}
		case "image":
			if t.ImageURL == "" {
				t.ImageURL = t.OutputURL
			}
		}
	}
}
