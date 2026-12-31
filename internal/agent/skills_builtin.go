package agent

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// BuiltinMultimodalSkillName is the canonical name of OpenLapwing's built-in
// multimodal agent skill. It is pinned at the top of the Skills matrix (similar
// to the built-in "lapwing" MCP entry) and materialized into ~/.lapwing/skills/
// on demand when enabled for any coding agent.
const BuiltinMultimodalSkillName = "lapwing-multimodal"

const builtinMultimodalSkillDescription = "Generate images, TTS speech, audio transcriptions (STT), music, videos, vector embeddings, and calibrated decisions via the local OpenLapwing gateway (prefers lapwing MCP tools, with curl HTTP fallback)."

// RenderBuiltinMultimodalSkillMD generates the SKILL.md content for the built-in
// multimodal skill pointing at baseURL (e.g. http://127.0.0.1:8399).
// It never embeds plaintext gateway API keys; when hasAPIKey is true, examples
// reference the $LAPWING_API_KEY environment variable placeholder.
func RenderBuiltinMultimodalSkillMD(baseURL string, hasAPIKey bool) string {
	base := strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if base == "" {
		base = "http://127.0.0.1:8399"
	}
	authLine := ""
	authNote := "No gateway API key is currently required on localhost."
	if hasAPIKey {
		authLine = " \\\n  -H \"Authorization: Bearer $LAPWING_API_KEY\""
		authNote = "Gateway API key auth is enabled — export `LAPWING_API_KEY` in your shell before running curl commands (never hardcode secrets in project files)."
	}

	var b strings.Builder
	b.WriteString("---\n")
	b.WriteString("name: " + BuiltinMultimodalSkillName + "\n")
	b.WriteString("description: " + builtinMultimodalSkillDescription + "\n")
	b.WriteString("---\n\n")
	b.WriteString("# OpenLapwing Multimodal, Embeddings & Decisions Skill\n\n")
	b.WriteString("Use this skill whenever the user asks to generate images, icons, illustrations, speech/voiceovers (TTS), transcribe audio files (STT), compose music, generate videos, compute vector embeddings (semantic search, RAG indexing, cosine similarity), or evaluate calibrated decisions (yes/no probability, multi-choice routing, rubric scoring) using the local OpenLapwing gateway (`" + base + "`).\n\n")
	b.WriteString("## Golden Rules\n\n")
	b.WriteString("1. **Discover real models first**: Never guess vendor model IDs. Start with `model: \"auto\"` or query `list_models` / `GET " + base + "/v1/models` to see ready models and custom multimodal routes (such as `image-fast`).\n")
	b.WriteString("2. **Prefer the `lapwing` MCP server when available**: If the `lapwing` MCP tools are exposed in this session, call them directly instead of shelling out to `curl`.\n")
	b.WriteString("3. **Save outputs into the workspace**: Download returned `/v1/media/{id}` or `/v1/tasks/{id}/content` files into a clear path inside the user's workspace and report the exact file path.\n")
	b.WriteString("4. **Poll async tasks cleanly**: Video (and some music) jobs return `status: \"queued\"` or `\"in_progress\"` with a `task_id`. Poll every 3–5 seconds until `completed` or `failed`.\n\n")

	b.WriteString("## Option 1: Using Built-in `lapwing` MCP Tools (Recommended)\n\n")
	b.WriteString("MCP endpoint: `" + base + "/mcp` (enable the built-in `lapwing` row in OpenLapwing → MCP Server).\n\n")
	b.WriteString("- `list_models` — Pass `{}` or `{\"modality\":\"image\"|\"audio_tts\"|\"audio_stt\"|\"music\"|\"video\"|\"embedding\"|\"decision\"}` to list ready models and custom routes.\n")
	b.WriteString("- `generate_image` — Args: `{\"prompt\":\"...\",\"model\":\"auto\",\"size\":\"1024x1024\"}` (optional: `aspect_ratio`, `quality`, `negative_prompt`, `n`, `provider`).\n")
	b.WriteString("- `generate_speech` — Args: `{\"text\":\"...\",\"model\":\"auto\",\"voice\":\"alloy\",\"format\":\"mp3\",\"speed\":1.0}`.\n")
	b.WriteString("- `transcribe_audio` — Args: `{\"file_path\":\"/abs/path/to/audio.wav\",\"model\":\"auto\",\"language\":\"en\"}` (or pass public `audio_url`).\n")
	b.WriteString("- `generate_music` — Args: `{\"prompt\":\"...\",\"model\":\"auto\",\"duration\":30,\"instrumental\":false}` (optional: `title`, `style`, `lyrics`, `negative_prompt`).\n")
	b.WriteString("- `generate_video` — Args: `{\"prompt\":\"...\",\"model\":\"auto\",\"duration\":5,\"aspect_ratio\":\"16:9\"}` → returns `task_id`.\n")
	b.WriteString("- `get_media_task` — Args: `{\"task_id\":\"...\"}` → poll until `status == \"completed\"`, then download the returned `resource_url` (`/v1/media/...`) or `content_url` (`/v1/tasks/{id}/content`) asset.\n")
	b.WriteString("- `create_embeddings` — Args: `{\"input\":\"...\",\"model\":\"auto\",\"dimensions\":1536}` (or `{\"inputs\":[\"text A\",\"text B\"],\"return_vectors\":true}` for batch embedding and automatic `cosine_similarity`).\n")
	b.WriteString("- `evaluate_decisions` — Args: `{\"input\":\"...\",\"model\":\"auto\",\"questions\":{\"is_safe\":{\"type\":\"noul\",\"instructions\":\"...\"}}}` → evaluates calibrated binary (`noul`), `choice`, and `score` decisions.\n\n")

	b.WriteString("## Option 2: Direct Local HTTP API (`curl` Fallback)\n\n")
	b.WriteString(authNote + "\n\n")

	b.WriteString("### 1. List available models & routes\n```bash\n")
	b.WriteString("curl -s " + base + "/v1/models" + authLine + "\n```\n\n")

	b.WriteString("### 2. Generate an image\n```bash\n")
	b.WriteString("curl -s " + base + "/v1/images/generations \\\n  -H \"Content-Type: application/json\"" + authLine + " \\\n  -d '{\"model\":\"auto\",\"prompt\":\"A minimalist purple lapwing icon on white background\",\"size\":\"1024x1024\"}'\n```\n\n")

	b.WriteString("### 3. Text-to-Speech (TTS)\n```bash\n")
	b.WriteString("curl -s " + base + "/v1/audio/speech \\\n  -H \"Content-Type: application/json\"" + authLine + " \\\n  -d '{\"model\":\"auto\",\"input\":\"Hello from OpenLapwing\",\"voice\":\"alloy\",\"response_format\":\"mp3\"}' \\\n  --output speech.mp3\n```\n\n")

	b.WriteString("### 4. Audio Transcription (STT)\n```bash\n")
	b.WriteString("curl -s " + base + "/v1/audio/transcriptions" + authLine + " \\\n  -F \"model=auto\" \\\n  -F \"file=@sample.wav\"\n```\n\n")

	b.WriteString("### 5. Music Generation\n```bash\n")
	b.WriteString("curl -s " + base + "/v1/audio/music \\\n  -H \"Content-Type: application/json\"" + authLine + " \\\n  -d '{\"model\":\"auto\",\"prompt\":\"Warm lo-fi synth coding track\",\"duration\":30}'\n```\n\n")

	b.WriteString("### 6. Video Generation (Async)\n```bash\n")
	b.WriteString("# Step A: submit job and capture id\n")
	b.WriteString("curl -s " + base + "/v1/videos \\\n  -H \"Content-Type: application/json\"" + authLine + " \\\n  -d '{\"model\":\"auto\",\"prompt\":\"A sleek purple bird gliding above misty peaks\",\"duration\":5,\"aspect_ratio\":\"16:9\"}'\n\n")
	b.WriteString("# Step B: poll status until completed\n")
	b.WriteString("curl -s " + base + "/v1/tasks/<TASK_ID>" + authLine + "\n\n")
	b.WriteString("# Step C: download finished video\n")
	b.WriteString("curl -sL " + base + "/v1/tasks/<TASK_ID>/content" + authLine + " --output video.mp4\n```\n\n")

	b.WriteString("### 7. Vector Embeddings\n```bash\n")
	b.WriteString("curl -s " + base + "/v1/embeddings \\\n  -H \"Content-Type: application/json\"" + authLine + " \\\n  -d '{\"model\":\"auto\",\"input\":\"OpenLapwing unifies local coding agent gateways.\"}'\n```\n\n")

	b.WriteString("### 8. Calibrated Decisions (Yes/No, Choice, Score)\n```bash\n")
	b.WriteString("curl -s " + base + "/v1/decisions \\\n  -H \"Content-Type: application/json\"" + authLine + " \\\n  -d '{\"model\":\"auto\",\"input\":\"Customer package arrived with a cracked screen.\",\"questions\":{\"is_damaged\":{\"type\":\"noul\",\"instructions\":\"Did the item arrive physically damaged?\"}}}'\n```\n")

	return b.String()
}

// EnsureBuiltinMultimodalSkill writes (or refreshes) ~/.lapwing/skills/lapwing-multimodal/SKILL.md
// atomically so agents can symlink to it.
func EnsureBuiltinMultimodalSkill(baseURL string, hasAPIKey bool) (string, error) {
	lwDir := LapwingSkillsDir()
	if lwDir == "" {
		return "", fmt.Errorf("cannot resolve OpenLapwing skills directory")
	}
	dir := filepath.Join(lwDir, BuiltinMultimodalSkillName)
	content := []byte(RenderBuiltinMultimodalSkillMD(baseURL, hasAPIKey))

	agentMu.Lock()
	defer agentMu.Unlock()

	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	mdPath := filepath.Join(dir, "SKILL.md")
	existing, err := os.ReadFile(mdPath)
	if err != nil || !bytes.Equal(existing, content) {
		tmp := mdPath + ".tmp"
		if err := os.WriteFile(tmp, content, 0o644); err != nil {
			return "", err
		}
		if err := os.Rename(tmp, mdPath); err != nil {
			_ = os.Remove(tmp)
			return "", err
		}
		now := time.Now().Unix()
		origin := SkillOrigin{
			Type:        "builtin",
			InstalledAt: now,
			UpdatedAt:   now,
		}
		if prev := readSkillOrigin(dir); prev != nil && prev.InstalledAt > 0 {
			origin.InstalledAt = prev.InstalledAt
		}
		_ = writeSkillOrigin(dir, origin)
	}
	return dir, nil
}

// RefreshBuiltinMultimodalSkillIfPresent refreshes ~/.lapwing/skills/lapwing-multimodal/SKILL.md
// only when the built-in skill directory is already materialized on disk (e.g. enabled for at least
// one coding agent), never creating files prematurely during clean boots or isolated tests.
func RefreshBuiltinMultimodalSkillIfPresent(baseURL string, hasAPIKey bool) {
	if lwDir := LapwingSkillsDir(); lwDir != "" {
		mdPath := filepath.Join(lwDir, BuiltinMultimodalSkillName, "SKILL.md")
		if _, err := os.Stat(mdPath); err == nil {
			_, _ = EnsureBuiltinMultimodalSkill(baseURL, hasAPIKey)
		}
	}
}

// ScanSkillsWithBuiltin scans all discovered skills and guarantees the built-in
// lapwing-multimodal skill is pinned first without mutating disk when not yet enabled.
func ScanSkillsWithBuiltin(baseURL string, hasAPIKey bool) ([]SkillAgent, []SkillInfo) {
	// If the built-in skill is already materialized on disk, keep its base URL / auth
	// guidance in sync automatically when port or auth settings change.
	RefreshBuiltinMultimodalSkillIfPresent(baseURL, hasAPIKey)

	agents, skills := ScanSkills()
	idx := -1
	for i := range skills {
		if skills[i].Name == BuiltinMultimodalSkillName {
			idx = i
			break
		}
	}

	var builtin SkillInfo
	if idx >= 0 {
		builtin = skills[idx]
		builtin.Builtin = true
		if builtin.ManagedBy == "" {
			builtin.ManagedBy = "lapwing"
		}
		if builtin.Description == "" {
			builtin.Description = builtinMultimodalSkillDescription
		}
		skills = append(skills[:idx], skills[idx+1:]...)
	} else {
		cells := make(map[string]SkillCell, len(agents))
		for _, a := range agents {
			cells[a.ID] = SkillCell{}
		}
		source := ""
		if lwDir := LapwingSkillsDir(); lwDir != "" {
			source = filepath.Join(lwDir, BuiltinMultimodalSkillName)
		}
		builtin = SkillInfo{
			Name:        BuiltinMultimodalSkillName,
			Description: builtinMultimodalSkillDescription,
			Source:      source,
			ManagedBy:   "lapwing",
			Builtin:     true,
			Origin:      &SkillOrigin{Type: "builtin"},
			Cells:       cells,
		}
	}

	out := make([]SkillInfo, 0, len(skills)+1)
	out = append(out, builtin)
	out = append(out, skills...)
	return agents, out
}
