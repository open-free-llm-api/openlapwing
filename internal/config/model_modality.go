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
	// video/image synthetic detectors, classifiers, moderation, 3D generators, and dedicated OCR
	// endpoints never leak into ModalityImage, ModalityVideo, or ModalityChat).
	for _, tok := range []string{"embedding", "nv-embed", "nvclip", "-embed", "embed-", "/embed"} {
		if strings.Contains(nl, tok) {
			return ModalityEmbedding
		}
	}
	if strings.Contains(nl, "rerank") {
		return ModalityRerank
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
		"gliner2-pii", "pplx-decider", "-decider", "-decision", "decision-",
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
// multimodal proxy (image, TTS, STT, music, video), as opposed to unsupported non-chat
// models such as embeddings, rerankers, robotics, or computer-use models.
func IsSupportedMultimodal(mod ModelModality) bool {
	switch mod {
	case ModalityImage, ModalityAudioTTS, ModalityAudioSTT, ModalityMusic, ModalityVideo:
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
	case ModalityRerank:
		return false, "rerank", "Reranking model"
	case ModalityOther:
		return false, "other", "Specialized non-chat utility model (OCR/moderation/classifier)"
	default:
		return true, "chat", "General chat/multimodal reasoning model"
	}
}
