package config

import "testing"

func TestDetectModelModality(t *testing.T) {
	cases := []struct {
		model string
		want  ModelModality
	}{
		{"", ModalityChat},
		{"   ", ModalityChat},
		{"gpt-4o-mini", ModalityChat},
		{"claude-3-7-sonnet", ModalityChat},
		{"gemini-2.5-pro", ModalityChat},
		{"google/gemini-2.5-flash", ModalityChat},
		{"gpt-image-2", ModalityImage},
		{"GPT-IMAGE-1", ModalityImage},
		{"dall-e-3", ModalityImage},
		{"dalle-mini", ModalityImage},
		{"fal-ai/flux/dev", ModalityImage},
		{"fal-ai/flux-kontext-pro", ModalityImage},
		{"imagen-3.0-generate-002", ModalityImage},
		{"models/imagen-4.0-fast-generate-001", ModalityImage},
		{"gemini-2.5-flash-image-preview", ModalityImage},
		{"seedream-3.0", ModalityImage},
		{"ideogram-v3", ModalityImage},
		{"recraft-v3", ModalityImage},
		{"hidream-i1-full", ModalityImage},
		{"sdxl-turbo", ModalityImage},
		{"stable-diffusion-3.5", ModalityImage},
		{"z-image-turbo", ModalityImage},
		{"tts-1-hd", ModalityAudioTTS},
		{"tts-1", ModalityAudioTTS},
		{"gpt-4o-mini-tts", ModalityAudioTTS},
		{"gemini-2.5-flash-preview-tts", ModalityAudioTTS},
		{"fal-ai/kokoro/american-english", ModalityAudioTTS},
		{"tts/kokoro", ModalityAudioTTS},
		{"chatterbox-tts", ModalityAudioTTS},
		{"playai-tts", ModalityAudioTTS},
		{"voxtral-mini-tts-2603", ModalityAudioTTS},
		{"voxtral-mini-tts-latest", ModalityAudioTTS},
		{"whisper-large-v3-turbo", ModalityAudioSTT},
		{"gpt-4o-transcribe", ModalityAudioSTT},
		{"Voxtral-Mini-3B-2507", ModalityAudioSTT},
		{"mistral-embed", ModalityEmbedding},
		{"mistral-ocr-latest", ModalityOther},
		{"mistral-moderation-2603", ModalityOther},
		{"nvidia/ai-synthetic-image-detector", ModalityOther},
		{"nvidia/ai-synthetic-video-detector", ModalityOther},
		{"lyria-002", ModalityMusic},
		{"suno-v4_5", ModalityMusic},
		{"suno-v5", ModalityMusic},
		{"musicgen-large", ModalityMusic},
		{"stable-audio-open", ModalityMusic},
		{"fal-ai/music-gen", ModalityMusic},
		{"veo-3.0-generate-preview", ModalityVideo},
		{"veo3", ModalityVideo},
		{"veo", ModalityVideo},
		{"sora", ModalityVideo},
		{"sora-2", ModalityVideo},
		{"kling-v3-standard-image-to-video", ModalityVideo},
		{"minimax-h3-max-image-to-video", ModalityVideo},
		{"seedance-1-pro", ModalityVideo},
		{"wan2.1-i2v", ModalityVideo},
		{"ltx-video", ModalityVideo},
		{"hunyuan-video", ModalityVideo},
		{"runway-gen4", ModalityVideo},
		{"vidu-q1", ModalityVideo},
		{"hailuo-02", ModalityVideo},
		{"agnes-video-2.5-flash", ModalityVideo},
		{"nvidia/nvclip", ModalityEmbedding},
		{"text-embedding-3-large", ModalityEmbedding},
		{"gemini-embedding-2", ModalityEmbedding},
		{"codestral-embed", ModalityEmbedding},
		{"embed-v4.0", ModalityEmbedding},
		{"@cf/baai/bge-m3", ModalityEmbedding},
		{"BAAI/bge-large-en-v1.5", ModalityEmbedding},
		{"voyage-4-large", ModalityEmbedding},
		{"voyage-code-3", ModalityEmbedding},
		{"voyageai/voyage-multimodal-3", ModalityEmbedding},
		{"voyage-rerank-2", ModalityRerank},
		{"gpt-6-luna", ModalityChat},
		{"openai/gpt-6-luna-decisions", ModalityDecision},
		{"gemini-decision-2", ModalityDecision},
		{"nvidia/llama-3.2-nv-rerankqa-1b-v2", ModalityRerank},
		{"gemini-robotics-er-1.5", ModalityRobotics},
		{"computer-use-preview", ModalityComputerUse},
		// Regression guards against short-token substring false positives
		{"thinkingmachines/inkling-2-small", ModalityChat},
		{"thinkingmachines/inkling-2-small:free", ModalityChat},
		{"thinkingmachines/inkling-small", ModalityChat},
		{"gpt-4o-audio-preview", ModalityChat},
		{"individual-assistant", ModalityChat},
		{"influx-chat", ModalityChat},
		{"fal-ai/kling-video/v2/master", ModalityVideo},
		{"org:udio-v1.5", ModalityMusic},
		{"org/wan/2.1", ModalityVideo},
	}
	for _, tc := range cases {
		got := DetectModelModality(tc.model)
		if got != tc.want {
			t.Errorf("DetectModelModality(%q) = %q, want %q", tc.model, got, tc.want)
		}
		if !ModalityMatches(tc.model, tc.want) {
			t.Errorf("ModalityMatches(%q, %q) = false, want true", tc.model, tc.want)
		}
		if !ModalityMatches(tc.model, "") {
			t.Errorf("ModalityMatches(%q, \"\") = false, want true", tc.model)
		}
		wantChat := tc.want == ModalityChat
		isChat, cat, note := ModelCategoryInfo(tc.model)
		if isChat != wantChat || cat == "" || note == "" {
			t.Errorf("ModelCategoryInfo(%q) = (%v, %q, %q), want isChat=%v", tc.model, isChat, cat, note, wantChat)
		}
		if gotChat := IsChatCapableModelName(tc.model); gotChat != wantChat && tc.model != "" && tc.model != "   " {
			t.Errorf("IsChatCapableModelName(%q) = %v, want %v", tc.model, gotChat, wantChat)
		}
	}
	if IsChatCapableModelName("") || IsChatCapableModelName("   ") {
		t.Fatalf("empty/whitespace model name must not be chat-capable")
	}

	// Post-3.8 Google Live / Genie / Omni models vs general chat models (Helium, Gemini 4).
	post38 := []struct {
		model string
		want  ModelModality
	}{
		{"gemini-helium", ModalityChat},
		{"gemini-4-hydrogen", ModalityChat},
		{"gemini-4-neon", ModalityChat},
		{"gemini-4-carbon", ModalityChat},
		{"gemini-4-live", ModalityOther},
		{"gemini-4-live-translate", ModalityOther},
		{"gemini-live-1", ModalityOther},
		{"gemini-live-duplex-1", ModalityOther},
		{"gemini-3.8-live", ModalityOther},
		{"genie-4", ModalityOther},
		{"gemini-omni-1.2-flash", ModalityVideo},
		{"gemini-transcribe-live-1", ModalityAudioSTT},
		{"meta-llama/llama-prompt-guard-2-86m", ModalityOther},
		{"meta-llama/llama-prompt-guard-2-22m", ModalityOther},
		{"nvidia/nemotron-3.5-decision-8b", ModalityDecision},
		{"perplexity-ai/pplx-decider-v1.3", ModalityDecision},
		{"perplexity/pplx-decider-flash-v1.3", ModalityDecision},
		{"fastino/gliner2-pii", ModalityOther},
		{"gemini-decision-1", ModalityDecision},
		{"gemini-decision-2", ModalityDecision},
		{"openai/gpt-6-luna-decisions", ModalityDecision},
		{"gpt-6-luna", ModalityChat},
		{"@cf/meta/llama-guard-3-8b", ModalityOther},
		{"nvidia/llama-3.1-nemoguard-8b-topic-control", ModalityOther},
		{"nvidia/llama-3.1-nemotron-safety-guard-8b-v3", ModalityOther},
		{"nvidia/nemotron-3.5-content-safety", ModalityOther},
		{"google/shieldgemma-9b", ModalityOther},
	}
	for _, tc := range post38 {
		if got := DetectModelModality(tc.model); got != tc.want {
			t.Fatalf("DetectModelModality(%q) = %q, want %q", tc.model, got, tc.want)
		}
	}

	// Direct package coverage for IsSupportedMultimodal, IsSupportedMultimodalModelName, and InferModelSupportsVision.
	supported := []string{
		"gpt-image-1", "tts-1", "whisper-large-v3-turbo", "lyria-4",
		"gemini-omni-1.2-flash", "gemini-embedding-2", "gemini-decision-2",
		"perplexity/pplx-decider-v1.3", "@cf/baai/bge-m3",
	}
	for _, m := range supported {
		if !IsSupportedMultimodalModelName(m) {
			t.Fatalf("expected IsSupportedMultimodalModelName(%q) == true", m)
		}
		if InferModelSupportsVision(m) {
			t.Fatalf("expected non-chat multimodal model %q to return false for InferModelSupportsVision", m)
		}
	}
	unsupported := []string{"gpt-6-luna", "nvidia/llama-3.2-nv-rerankqa-1b-v2", "gemini-robotics-er-1.5", "computer-use-preview", "fastino/gliner2-pii"}
	for _, m := range unsupported {
		if IsSupportedMultimodalModelName(m) {
			t.Fatalf("expected IsSupportedMultimodalModelName(%q) == false", m)
		}
	}
	if !InferModelSupportsVision("gpt-6-luna") || !InferModelSupportsVision("auto") || InferModelSupportsVision("deepseek-chat") {
		t.Fatal("unexpected InferModelSupportsVision result for chat models")
	}
}
