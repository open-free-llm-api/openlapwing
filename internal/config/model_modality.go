package config

import "strings"

// ModelModality identifies the primary task modality of a model ID.
type ModelModality string

const (
	ModalityChat        ModelModality = "chat"
	ModalityImage       ModelModality = "image"
	ModalityAudioTTS    ModelModality = "audio_tts"
	ModalityAudioSTT    ModelModality = "audio_stt"
	ModalityMusic       ModelModality = "music"
	ModalityVideo       ModelModality = "video"
	ModalityEmbedding   ModelModality = "embedding"
	ModalityDecision    ModelModality = "decision"
	ModalityRerank      ModelModality = "rerank"
	ModalityRobotics    ModelModality = "robotics"
	ModalityComputerUse ModelModality = "computer_use"
	ModalityOther       ModelModality = "other"
)

// containsBoundaryToken reports whether tok appears in nl not immediately preceded by an ASCII letter.
// This prevents short brand tokens such as "kling" from matching inside "inkling" or "udio" inside "audio",
// while still matching "fal-ai/kling-video", "kling-v3", "klingv3", "kling2.1", and standalone "kling".
func containsBoundaryToken(nl, tok string) bool {
	start := 0
	for {
		idx := strings.Index(nl[start:], tok)
		if idx == -1 {
			return false
		}
		pos := start + idx
		if pos == 0 {
			return true
		}
		prev := nl[pos-1]
		if prev < 'a' || prev > 'z' {
			return true
		}
		start = pos + 1
	}
}

// isChatVisionOCRModel identifies multimodal chat/VLM models whose name includes "ocr"
// (such as deepseek-ai/DeepSeek-OCR) that are invoked via standard /v1/chat/completions
// rather than a proprietary non-chat /v1/ocr endpoint (like mistral-ocr-latest).
func isChatVisionOCRModel(nl string) bool {
	return strings.Contains(nl, "deepseek-ocr") ||
		strings.HasSuffix(nl, "/deepseek-ocr") ||
		strings.Contains(nl, "got-ocr-chat") ||
		strings.Contains(nl, "olmocr") ||
		strings.Contains(nl, "dots.ocr")
}

// DetectModelModality classifies a model ID into its primary modality.
// Precedence matches legacy classifyModel so e.g. image-to-video resolves to video.
func DetectModelModality(name string) ModelModality {
	nl := strings.ToLower(strings.TrimSpace(name))
	if nl == "" {
		return ModalityChat
	}

	// Text-to-speech / voice synthesis (TTS) — checked before STT so models like "voxtral-mini-tts-*"
	// classify as TTS rather than matching the "voxtral" STT family token.
	// Includes Volcengine Ark Doubao-Seed-Audio dubbing/synthesis models.
	for _, tok := range []string{
		"-tts", "tts-preview", "tts-1", "text-to-speech",
		"kokoro", "chatterbox", "f5-tts", "dia-tts", "playai-tts",
		"doubao-seed-audio", "seed-audio",
	} {
		if strings.Contains(nl, tok) {
			return ModalityAudioTTS
		}
	}
	if strings.HasPrefix(nl, "tts/") || strings.HasPrefix(nl, "tts-") || strings.HasSuffix(nl, "/tts") || nl == "tts" {
		return ModalityAudioTTS
	}

	// Audio transcription (STT)
	for _, tok := range []string{"transcribe", "whisper", "voxtral", "speech-to-text", "parakeet-", "-asr-", "/asr"} {
		if strings.Contains(nl, tok) {
			return ModalityAudioSTT
		}
	}
	if strings.HasSuffix(nl, "-asr") {
		return ModalityAudioSTT
	}

	// Music generation
	for _, tok := range []string{"diffrhythm", "stable-audio", "yue-", "/music", "-music", "music-"} {
		if strings.Contains(nl, tok) {
			return ModalityMusic
		}
	}
	for _, tok := range []string{"lyria", "suno", "udio", "musicgen"} {
		if containsBoundaryToken(nl, tok) {
			return ModalityMusic
		}
	}

	// Robotics / computer-use
	if strings.Contains(nl, "robotics") {
		return ModalityRobotics
	}
	if strings.Contains(nl, "computer-use") {
		return ModalityComputerUse
	}

	// Non-chat utility & 3D generation models (checked BEFORE video/image so image embeddings,
	// calibrated decision models, video/image synthetic detectors, classifiers, moderation, 3D
	// generators, and dedicated OCR endpoints never leak into ModalityImage, ModalityVideo, or ModalityChat).
	if strings.Contains(nl, "rerank") {
		return ModalityRerank
	}
	// Vector embedding models across official vendor catalogs:
	//   - OpenAI (text-embedding-3-*): https://platform.openai.com/docs/api-reference/embeddings/create
	//   - Google Gemini (gemini-embedding-2, gemini-embedding-001): https://ai.google.dev/gemini-api/docs/embeddings
	//   - GCP Vertex AI (text-embedding-*, multimodalembedding*): https://cloud.google.com/vertex-ai/generative-ai/docs/embeddings/get-text-embeddings
	//   - Volcengine Ark (doubao-embedding-*, doubao-embedding-vision-*): https://www.volcengine.com/docs/82379/1302003
	//   - Mistral AI (mistral-embed, codestral-embed): https://docs.mistral.ai/capabilities/embeddings/
	//   - Voyage AI (voyage-4*, voyage-3*, voyage-code-*, voyage-multimodal-*): https://docs.voyageai.com/reference/embeddings-api
	//   - Cohere (embed-v*): https://docs.cohere.com/docs/compatibility-api
	//   - NVIDIA NIM (nv-embed*, nvclip): https://docs.api.nvidia.com/nim/reference/nvidia-nv-embedqa-e5-v5-infer
	//   - Cloudflare Workers AI (@cf/baai/bge-*): https://developers.cloudflare.com/workers-ai/configuration/open-ai-compatibility/
	for _, tok := range []string{"embedding", "nv-embed", "nvclip", "-embed", "embed-", "/embed", "bge-", "/bge", "voyage-", "/voyage-"} {
		if strings.Contains(nl, tok) {
			return ModalityEmbedding
		}
	}
	// Dedicated calibrated decision models (note: OpenAI's bare "gpt-6-luna" is a general chat model
	// that also serves POST /v1/decisions dual-mode, so it intentionally remains ModalityChat while
	// dedicated decision model IDs such as "openai/gpt-6-luna-decisions" classify as ModalityDecision):
	//   - Google Gemini (gemini-decision-2, gemini-decision-1): https://ai.google.dev/api/decisions
	//   - OpenAI Decisions API: https://platform.openai.com/docs/api-reference/decisions
	//   - OpenRouter / Perplexity (perplexity/pplx-decider-*, openai/gpt-6-luna-decisions): https://openrouter.ai/docs/api-reference/decisions
	//   - NVIDIA NIM (nvidia/nemotron-3.5-decision-8b): https://build.nvidia.com/nvidia/nemotron-3_5-decision-8b
	for _, tok := range []string{"pplx-decider", "gemini-decision", "-decider", "-decision", "decision-", "/decision"} {
		if strings.Contains(nl, tok) {
			return ModalityDecision
		}
	}
	if containsBoundaryToken(nl, "seed3d") || strings.Contains(nl, "3d-generation") || strings.Contains(nl, "-3d-gen") {
		return ModalityOther
	}
	if !isChatVisionOCRModel(nl) {
		for _, tok := range []string{"-ocr", "ocr-", "/ocr"} {
			if strings.Contains(nl, tok) {
				return ModalityOther
			}
		}
	}
	for _, tok := range []string{
		"moderation", "detector", "classifier",
		"prompt-guard", "llama-guard", "nemoguard", "safety-guard", "content-safety", "shieldgemma",
		"-guard-", "/guard-",
		"gliner2-pii",
	} {
		if strings.Contains(nl, tok) {
			return ModalityOther
		}
	}
	if strings.HasSuffix(nl, "-guard") || strings.HasSuffix(nl, "/guard") {
		return ModalityOther
	}
	// Real-time WebSocket / WebRTC streaming models (Gemini Live / Genie world models) do not support generateContent.
	if strings.HasSuffix(nl, "-live") || strings.Contains(nl, "-live-") || strings.HasPrefix(nl, "gemini-live") || containsBoundaryToken(nl, "genie-") || nl == "genie-4" {
		return ModalityOther
	}

	// Video generation (checked before image so "image-to-video" classifies as video).
	for _, tok := range []string{"-video", "video-", "/video", "/veo", "/sora", "ltx-video", "hunyuan-video", "gemini-omni"} {
		if strings.Contains(nl, tok) {
			return ModalityVideo
		}
	}
	for _, tok := range []string{
		"veo-", "veo3", "veo2",
		"sora-",
		"kling", "hailuo", "seedance", "cogvideo", "runway", "vidu",
		"wan2", "wan-", "wan/", "happywan", "mochi-", "pika-",
	} {
		if containsBoundaryToken(nl, tok) {
			return ModalityVideo
		}
	}
	if nl == "sora" || nl == "veo" || nl == "veo-2" || nl == "veo-3" {
		return ModalityVideo
	}

	// Image generation
	for _, tok := range []string{"image", "banana", "imagen", "dall-e", "stable-diffusion", "gpt-image", "aura-flow", "z-image"} {
		if strings.Contains(nl, tok) {
			return ModalityImage
		}
	}
	for _, tok := range []string{
		"dalle", "flux", "sdxl", "sd3",
		"ideogram", "recraft", "hidream", "seedream",
		"midjourney", "kontext",
	} {
		if containsBoundaryToken(nl, tok) {
			return ModalityImage
		}
	}

	return ModalityChat
}

// InferModelSupportsVision reports whether a chat model accepts image/vision inputs.
// Explicitly excludes known text-only models (including deepseek-v4-pro, deepseek-chat,
// deepseek-reasoner, deepseek-r1, deepseek-v2/v3 non-VL, o1-mini/o3-mini, gpt-3.5, etc.)
// while allowing vision-capable models (such as deepseek-flash, deepseek-v4-1-flash,
// deepseek-vl*, deepseek-ocr, gpt-4o/4.1/5/6, claude-3+, gemini-*, doubao-seed-*, qwen*-vl*).
func InferModelSupportsVision(modelID string) bool {
	lower := strings.ToLower(strings.TrimSpace(modelID))
	if lower == "" || lower == "auto" {
		return true
	}
	if DetectModelModality(lower) != ModalityChat {
		return false
	}
	// Explicit vision markers override family exclusions (e.g. deepseek-vl2, qwen2.5-vl).
	for _, vTok := range []string{"vision", "-vl", "vl-", "/vl", "deepseek-flash", "deepseek-ocr", "pixtral", "qvq"} {
		if strings.Contains(lower, vTok) {
			return true
		}
	}
	nonVisionMarkers := []string{
		"deepseek-chat", "deepseek-reasoner", "deepseek-r1", "deepseek-v2", "deepseek-v3",
		"deepseek-coder", "deepseek-v4-pro",
		"gpt-3.5", "o1-mini", "o1-preview", "o3-mini", "codex-mini", "gpt-oss",
		"qwq", "qwen2.5-coder", "qwen3-coder", "codestral", "starcoder", "yi-coder",
		"llama-3.1-", "llama-3.3-",
		"text-embedding", "embedding", "embed-", "rerank", "tts-", "whisper",
		"moderation", "dall-e", "imagen",
	}
	for _, marker := range nonVisionMarkers {
		if strings.Contains(lower, marker) {
			return false
		}
	}
	return true
}

// IsSupportedMultimodal reports whether a modality is actively served by OpenLapwing's
// multimodal/specialized proxy (image, TTS, STT, music, video, embedding, decision),
// as opposed to unsupported non-chat models such as rerankers, moderation guards, robotics,
// or computer-use models.
func IsSupportedMultimodal(mod ModelModality) bool {
	switch mod {
	case ModalityImage, ModalityAudioTTS, ModalityAudioSTT, ModalityMusic, ModalityVideo, ModalityEmbedding, ModalityDecision:
		return true
	default:
		return false
	}
}

// IsSupportedMultimodalModelName reports whether a model ID belongs to a supported
// multimodal generation/transcription category.
func IsSupportedMultimodalModelName(name string) bool {
	return IsSupportedMultimodal(DetectModelModality(name))
}

// ModalityMatches reports whether a model ID serves the requested modality.
// Gemini general chat models can also transcribe audio via generateContent,
// so gemini-* chat models are accepted as fallback for audio_stt requests
// only when the caller explicitly asks for STT fallback matching.
func ModalityMatches(modelName string, want ModelModality) bool {
	if want == "" {
		return true
	}
	return DetectModelModality(modelName) == want
}

// ModelCategoryInfo returns the legacy classifyModel tuple derived from DetectModelModality.
func ModelCategoryInfo(name string) (isChat bool, category string, note string) {
	switch DetectModelModality(name) {
	case ModalityAudioSTT:
		return false, "audio_transcribe", "Audio transcription model (requires audio input)"
	case ModalityAudioTTS:
		return false, "tts", "Text-to-speech model (outputs audio)"
	case ModalityMusic:
		return false, "music", "Audio/music generation model"
	case ModalityRobotics:
		return false, "robotics", "Robotics action control model"
	case ModalityComputerUse:
		return false, "computer_use", "Computer-use control model"
	case ModalityVideo:
		return false, "video_gen", "Video generation model"
	case ModalityImage:
		return false, "image_gen", "Image generation model"
	case ModalityEmbedding:
		return false, "embedding", "Embedding/vision-encoder model"
	case ModalityDecision:
		return false, "decision", "Calibrated decision evaluation model"
	case ModalityRerank:
		return false, "rerank", "Reranking model"
	case ModalityOther:
		return false, "other", "Specialized non-chat utility model (OCR/moderation/classifier)"
	default:
		return true, "chat", "General chat/multimodal reasoning model"
	}
}
