<div align="center">

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="assets/brand/logo-dark.png" />
  <source media="(prefers-color-scheme: light)" srcset="assets/brand/logo-light.png" />
  <img src="assets/brand/logo-light.png" width="460" alt="OpenLapwing — One Gateway. Every Model. Your Keys." />
</picture>

### The Local Multi-Protocol AI Gateway & Unified Manager for Coding Agents

**Run Claude Code, Codex, OpenCode, Pi, Antigravity CLI, Hermes Agent, and OpenClaw on any model**<br>
with lossless cross-protocol translation, custom routing chains, prompt-cache sticky affinity, automatic failover, and one-click takeover & safe restore.

[![Website](https://img.shields.io/badge/website-openlapwing.org-0071e3)](https://openlapwing.org)
[![Release](https://img.shields.io/github/v/release/open-free-llm-api/openlapwing?color=165bf8&label=release)](https://github.com/open-free-llm-api/openlapwing/releases)
[![Downloads](https://img.shields.io/github/downloads/open-free-llm-api/openlapwing/total?color=10b981&label=downloads)](https://github.com/open-free-llm-api/openlapwing/releases)
[![Platform](https://img.shields.io/badge/platform-macOS%20%7C%20Windows%20%7C%20Linux-111111)](https://github.com/open-free-llm-api/openlapwing/releases)
[![Go](https://img.shields.io/badge/Go-1.27+-00ADD8?logo=go&logoColor=white)](go.mod)
[![React](https://img.shields.io/badge/React%2019-TypeScript-61DAFB?logo=react&logoColor=black)](web/package.json)
[![License](https://img.shields.io/badge/license-MIT-111111)](LICENSE)

**English** · [简体中文](README_ZH.md) · [繁體中文](docs/i18n/README.zh-TW.md) · [Русский](docs/i18n/README.ru.md) · [Français](docs/i18n/README.fr.md) · [Português](docs/i18n/README.pt.md) · [Español](docs/i18n/README.es.md) · [日本語](docs/i18n/README.ja.md) · [Türkçe](docs/i18n/README.tr.md) · [Deutsch](docs/i18n/README.de.md) · [Nederlands](docs/i18n/README.nl.md) · [Bahasa Indonesia](docs/i18n/README.id.md) · [Suomi](docs/i18n/README.fi.md)

**[Website](https://openlapwing.org) · [Why OpenLapwing?](#why-openlapwing) · [Screenshots](#screenshots) · [Providers](#supported-providers) · [Download](#download--installation) · [Compare](#how-openlapwing-compares) · [FAQ](#faq)**

</div>

---

## Why OpenLapwing?

Every coding agent stores its models, API keys, and base URLs in its own format (JSON, JSONC, TOML, YAML) and speaks its own wire protocol (OpenAI Chat, OpenAI Responses, Anthropic Messages, or Gemini Native). Switching providers, using Gemini or DeepSeek inside Claude Code, or recovering from `429` rate limits usually means hand-editing config files across every CLI.

**OpenLapwing** puts a lightweight, single-binary local AI proxy (`127.0.0.1:8399`), bring-your-own-key (BYOK) multi-provider LLM router, and native Go desktop dashboard between your coding agents and your model providers—a zero-CGO LiteLLM alternative that works as a local Claude Code proxy, Codex proxy, OpenCode proxy, and OpenAI proxy:

- **One App, Seven Coding Agents** — Manage **Claude Code, Codex, OpenCode, Pi, Antigravity CLI (`agy`), Hermes Agent, and OpenClaw** from one place. Non-destructive patching preserves your plugins, hooks, MCP servers, and comments, archives originals before the first write, and restores cleanly on exit.
- **Gateway Routing or Direct Mode — Your Choice** — Route cross-protocol models (e.g., Gemini or DeepSeek in Claude Code, Claude in Codex) through the local gateway, or switch to **Protocol-Matched Direct Mode** to bypass the proxy whenever an upstream natively speaks the agent's protocol.
- **Lossless Cross-Protocol Translation** — Bidirectional translation across OpenAI Chat, OpenAI Responses, Anthropic Messages, and Gemini Native—preserving multi-turn tool calls, Gemini `thoughtSignature` caches, reasoning/thinking streams, and JSON schemas.
- **Custom Routing Chains & Smart Auto Pool** — Use it as a local model router and API router: define virtual model IDs (like `coding-primary` or `fast-free`) for model routing across paid and free-tier models with ordered priority failover or round-robin balancing. Enabled routes appear directly in `/v1/models` so any IDE or CLI can select them.
- **Prompt-Cache Sticky Affinity & Smart LLM Fallback** — Fingerprints sessions (system prompt + first user message) to keep prompt caches warm on the same upstream, and triggers automatic LLM fallback on `429` or upstream errors.
- **Native Desktop + Official Headless CLI** — Pure-Go, zero-CGO single binary with an embedded React dashboard. Ships both a native desktop window + system tray (`lapwing-desktop`) and an official headless CLI server (`lapwing`) for Linux servers, SSH, and containers.
- **Official APIs Only — No Subscription-Proxying Ban Risk** — OpenLapwing strictly uses your own official/third-party API keys (and official GCP ADC / Service Account auth) over documented API endpoints. It **never** hijacks or reverse-proxies consumer subscriptions (Claude Pro/Max, ChatGPT Plus/Pro, Copilot), routes all traffic directly from your own machine with no shared-IP relay, and runs **zero background health polling** that could trigger vendor anti-bot bans.
- **Local-First Security & Privacy** — All API keys live strictly in your local SQLite database (`~/.lapwing/gateway.db`, zero plaintext secrets in `config.toml`), with password-encrypted `.lapwing-backup` exports (PBKDF2-SHA256 + AES-256-GCM).

---

## Screenshots

<table>
<tr>
<td align="center" width="50%">
  <img src="assets/screenshots/overview-en.png" alt="OpenLapwing Overview Dashboard: KPI cards, 24h traffic trend, connected agents, and active upstreams" width="440"><br>
  <strong>Overview Dashboard</strong> — Traffic, Cache Hit Rate &amp; Connected Agents
</td>
<td align="center" width="50%">
  <img src="assets/screenshots/routes-en.png" alt="OpenLapwing Routing Chains: smart auto pool and custom priority failover chains" width="440"><br>
  <strong>Routing Chains</strong> — Smart Auto Pool &amp; Priority Failover
</td>
</tr>
<tr>
<td align="center" width="50%">
  <img src="assets/screenshots/agents-en.png" alt="OpenLapwing Agent Integrations: one-click takeover, direct mode, and safe restore for 7 coding agents" width="440"><br>
  <strong>Agent Integrations</strong> — One-Click Takeover &amp; Direct Mode
</td>
<td align="center" width="50%">
  <img src="assets/screenshots/usage-en.png" alt="OpenLapwing Usage Analytics: hourly token consumption, TTFT, throughput speed, and request logs" width="440"><br>
  <strong>Usage Analytics</strong> — Token Trends, TTFT, Speed &amp; Request Logs
</td>
</tr>
</table>

---

## Supported Agents

| Agent | Native Protocol | Config Takeover & Restore | Protocol-Matched Direct | Local Session Sync |
| :--- | :--- | :---: | :---: | :---: |
| **Claude Code** | Anthropic Messages (`/v1/messages`) | Yes | Yes | Yes |
| **Codex** | OpenAI Responses (`/v1/responses`) | Yes | Yes | Yes |
| **OpenCode** | OpenAI Compatible (`/v1/chat/completions`) | Yes | Yes | Yes |
| **Pi** | OpenAI / Responses / Anthropic | Yes | Yes | Yes |
| **Antigravity CLI (`agy`)** | Gemini / Vertex AI (`/v1beta/models`) | Official OAuth / Key Config | Yes | Yes |
| **Hermes Agent** | OpenAI / Anthropic | Yes | Yes | — |
| **OpenClaw** | OpenAI / Anthropic | Yes | Yes | — |

---

## Supported Providers

OpenLapwing supports 9 upstream adapter types, letting you combine official pay-as-you-go APIs, free-tier pools, local models, and multimodal generation platforms in one gateway:

| Adapter Type | Auth Methods | Supported Services & Examples |
| :--- | :--- | :--- |
| **Google Cloud Vertex AI** (`gcp_vertex_ai`) | API Key · Service Account JSON · Local `gcloud` ADC | Gemini, `gemini-embedding-2`, `gemini-decision-2`, Imagen, Veo, Lyria (works with GCP credits & enterprise quotas) |
| **Google AI Studio** (`google_ai_studio`) | API Key | Gemini, `gemini-embedding-2`, `gemini-decision-2`, Imagen, Gemini TTS, Lyria, Veo (free tier & Google AI Pro / Ultra monthly API credits) |
| **Anthropic Messages** (`anthropic_messages`) | API Key | Anthropic API & any Anthropic-compatible endpoint |
| **OpenAI Responses** (`openai_responses`) | API Key | OpenAI API & `/v1/responses`-compatible endpoints |
| **OpenAI Compatible** (`openai_compatible`) | API Key · None (local) | OpenRouter, DeepSeek, Volcengine Ark, NVIDIA NIM, Cloudflare AI, Groq, Cerebras, Mistral, Together, SiliconFlow, Ollama, LM Studio, plus `/v1/embeddings`, `/v1/decisions`, `/v1/images`, `/v1/audio`, `/v1/videos` |
| **SeeAPI** (`seeapi`) | API Key (`Bearer`) | Full-modality gateway: OpenAI-compatible Chat Completions plus Image, Video & Audio generations (`nano-banana-3`, `seedance-2.5`, `happywan`) |
| **fal.ai** (`fal`) | API Key (`Authorization: Key`) | Queue & sync media models (`fal-ai/flux/*`, Kling, Kokoro TTS, Whisper, music) |
| **kie.ai** (`kie`) | API Key (`Bearer`) | Unified Jobs API (`kling-v2`, `nano-banana`), Veo (`/api/v1/veo/generate`), Suno (`/api/v1/generate`) |
| **Replicate** (`replicate`) | API Key (`Bearer`) | Predictions API (`owner/name` & `owner/name:version`: Flux, Kling, Whisper, MusicGen, Kokoro) |

> [!TIP]
> **Google AI Pro & Ultra Subscribers: Claim Official Credits for Both Google Cloud & Google AI Studio (Zero Ban Risk)**
>
> Personal subscribers on [Google AI Pro / Google AI Ultra](https://one.google.com/about/google-ai-plans/) unlock recurring monthly developer credits (**\$10/mo** on AI Pro, **\$40/mo** on AI Ultra 5x, **\$100/mo** on AI Ultra 20x; monthly grants typically remain valid for 12 months—check official pages for current regional terms). You can claim and use them across **two separate channels** in OpenLapwing:
>
> 1. **Google Cloud Credits → OpenLapwing `Google Vertex AI` (`gcp_vertex_ai`)**
>    - **Monthly subscriber credits**: Sign in to [Google Developer Program — My Benefits](https://developers.google.com/program/my-benefits) with the same `@gmail.com` account holding your AI Pro / Ultra plan, claim your monthly Google Cloud credits, and link them to your Cloud Billing account (enable auto-apply for future months).
>    - **New-account bonus**: First-time GCP users can also claim the [Google Cloud Free Trial](https://cloud.google.com/free) (\$300 credit for 90 days) for Vertex AI.
>    - **Connect in OpenLapwing**: Open the [Google Cloud Vertex AI Console](https://console.cloud.google.com/vertex-ai), then add a **`Google Vertex AI`** provider in OpenLapwing using an API Key, Service Account JSON, or local `gcloud` ADC.
>
> 2. **Google AI Studio Credits → OpenLapwing `Google AI Studio` (`google_ai_studio`)**
>    - **Claim in AI Studio**: Sign in to [Google AI Studio](https://aistudio.google.com/) with your subscription account, open **Billing** (or click **"Claim free API credits"** in the sidebar) to connect your Cloud Billing account and apply your monthly Gemini API credits (see the [Gemini API Billing Guide](https://ai.google.dev/gemini-api/docs/billing); activating prepaid billing typically requires a minimum \$5 deposit, and usage draws from credits first). AI Studio also offers a free tier with no card required.
>    - **Connect in OpenLapwing**: Create an API key on [Google AI Studio API Keys](https://aistudio.google.com/apikey) and add a **`Google AI Studio`** provider in OpenLapwing—then use both official credit pools safely across **Claude Code, Codex, OpenCode, and Pi**.

---

## Download & Installation

### One-Line Installers (Recommended)

Every script downloads directly from GitHub Releases and verifies official `checksums.sha256`:

```bash
# macOS (installs OpenLapwing.app to /Applications & clears Gatekeeper) / Linux (auto .deb, .AppImage, or CLI)
curl -fsSL https://openlapwing.org/install.sh | sh

# Headless CLI only (macOS / Linux servers, includes embedded Web UI at http://127.0.0.1:8399)
curl -fsSL https://openlapwing.org/install.sh | sh -s -- --cli
```

```powershell
# Windows PowerShell (installs OpenLapwing.exe + Start Menu shortcut; set $env:OPENLAPWING_CLI="1" for CLI)
irm https://openlapwing.org/install.ps1 | iex
```

Scenario setup guides on **[openlapwing.org](https://openlapwing.org)**:
[Vertex AI & GCP Credits in Claude Code](https://openlapwing.org/guides/claude-code-vertex-ai/) · [DeepSeek / OpenRouter / Ollama in Claude Code](https://openlapwing.org/guides/claude-code-deepseek-openrouter/) · [Claude & Gemini in Codex CLI](https://openlapwing.org/guides/codex-cli-claude-gemini/) · [Aggregate All LLM APIs & 429 Failover](https://openlapwing.org/guides/aggregate-llm-apis-429-failover/)

### Prebuilt Releases

All prebuilt desktop packages and headless CLI binaries are published automatically on **[GitHub Releases](https://github.com/open-free-llm-api/openlapwing/releases/latest)** (including [`checksums.sha256`](https://github.com/open-free-llm-api/openlapwing/releases/latest/download/checksums.sha256)).

Full guides: **[Installation Guide](docs/install.md)** · **[Usage Guide](docs/usage.md)**

| Platform | Desktop App (Window + System Tray) | Headless CLI Server |
| :--- | :--- | :--- |
| **macOS** (Apple Silicon & Intel Universal) | [`openlapwing-desktop-macos.dmg`](https://github.com/open-free-llm-api/openlapwing/releases/latest/download/openlapwing-desktop-macos.dmg) | [`openlapwing-cli-macos`](https://github.com/open-free-llm-api/openlapwing/releases/latest/download/openlapwing-cli-macos) (Universal) |
| **Windows** (`x86_64`) | [`openlapwing-desktop-windows-x64.exe`](https://github.com/open-free-llm-api/openlapwing/releases/latest/download/openlapwing-desktop-windows-x64.exe) | [`openlapwing-cli-windows-x64.exe`](https://github.com/open-free-llm-api/openlapwing/releases/latest/download/openlapwing-cli-windows-x64.exe) |
| **Linux** (`x86_64`) | [`openlapwing-desktop-linux-x64.deb`](https://github.com/open-free-llm-api/openlapwing/releases/latest/download/openlapwing-desktop-linux-x64.deb) / [`openlapwing-desktop-linux-x64.AppImage`](https://github.com/open-free-llm-api/openlapwing/releases/latest/download/openlapwing-desktop-linux-x64.AppImage) | [`openlapwing-cli-linux-x64`](https://github.com/open-free-llm-api/openlapwing/releases/latest/download/openlapwing-cli-linux-x64) |

#### macOS

1. Download [`openlapwing-desktop-macos.dmg`](https://github.com/open-free-llm-api/openlapwing/releases/latest/download/openlapwing-desktop-macos.dmg) (Universal binary supporting both Apple Silicon and Intel Macs).
2. Open the DMG and drag `OpenLapwing.app` into `/Applications`.
3. **Remove the macOS Gatekeeper quarantine flag before first launch** (required because open-source builds are ad-hoc signed and not yet Apple-notarized):

```bash
xattr -dr com.apple.quarantine /Applications/OpenLapwing.app
```

> **Headless CLI on macOS**:
> ```bash
> # Universal binary — one file for both Apple Silicon and Intel Macs
> curl -fSL -o lapwing https://github.com/open-free-llm-api/openlapwing/releases/latest/download/openlapwing-cli-macos
> chmod +x lapwing
> xattr -d com.apple.quarantine ./lapwing 2>/dev/null || true
> ./lapwing
> ```

#### Windows

1. Download [`openlapwing-desktop-windows-x64.exe`](https://github.com/open-free-llm-api/openlapwing/releases/latest/download/openlapwing-desktop-windows-x64.exe).
2. Double-click the downloaded file to run it — no installation or extraction needed.
3. If Windows SmartScreen warns about an unrecognized app, click **More info** → **Run anyway**.

> **Headless CLI on Windows**: Download [`openlapwing-cli-windows-x64.exe`](https://github.com/open-free-llm-api/openlapwing/releases/latest/download/openlapwing-cli-windows-x64.exe) and run `.\openlapwing-cli-windows-x64.exe` in PowerShell or Terminal.

#### Linux

**Desktop App** (`.deb` package for Ubuntu / Debian / Mint — the package manager installs the WebKitGTK dependency automatically):

```bash
curl -fSL -O https://github.com/open-free-llm-api/openlapwing/releases/latest/download/openlapwing-desktop-linux-x64.deb
sudo apt install ./openlapwing-desktop-linux-x64.deb
```

Or double-click the `.deb` in your file manager. Then launch **OpenLapwing** from your application menu.

**Desktop App — Universal AppImage** (Fedora, Arch, Manjaro, openSUSE, and other distros with glibc 2.35+ — bundles GTK 3 & WebKitGTK 4.1 for out-of-the-box launch):

```bash
curl -fSL -O https://github.com/open-free-llm-api/openlapwing/releases/latest/download/openlapwing-desktop-linux-x64.AppImage
chmod +x ./openlapwing-desktop-linux-x64.AppImage
./openlapwing-desktop-linux-x64.AppImage
```

**Headless CLI** (for servers, SSH, or containers):

```bash
curl -fSL -o lapwing https://github.com/open-free-llm-api/openlapwing/releases/latest/download/openlapwing-cli-linux-x64
chmod +x lapwing
./lapwing
```

See the **[Headless CLI Configuration Guide](docs/cli-guide.md)** for SSH dashboard tunneling, `curl`/HTTP API setup, encrypted backup migration, and `systemd` service units.

<details>
<summary><strong>Verify Download Integrity (SHA256, Optional)</strong></summary>

```bash
curl -fSL -o checksums.sha256 https://github.com/open-free-llm-api/openlapwing/releases/latest/download/checksums.sha256
# macOS
shasum -a 256 -c checksums.sha256 --ignore-missing
# Linux
sha256sum -c checksums.sha256 --ignore-missing
```

</details>

### Build from Source

**Prerequisites**: [Go](go.mod) (`1.27+`, matching `go.mod`) and [Node.js](https://nodejs.org/) (`20+`).

```bash
# 1. Clone and install frontend dependencies
git clone https://github.com/open-free-llm-api/openlapwing.git
cd openlapwing
cd web && npm ci && cd ..

# 2. Desktop App (builds frontend + native desktop binary -> bin/lapwing-desktop)
make desktop
make run-desktop

# 3. Headless CLI Server (builds frontend + CLI binary -> bin/lapwing)
make build
make run

# 4. Dev Mode (Vite HMR on :5173 proxied to :8399) & Tests
make dev
go test -race ./internal/...
```

---

## Features

### Multi-Protocol Gateway & Upstream Adapters
- **4 Inbound Chat Protocols**: OpenAI Chat Completions, OpenAI Responses, Anthropic Messages (including `count_tokens`), and Google Gemini Native (`generateContent` & `streamGenerateContent`).
- **Multimodal, Embeddings & Calibrated Decisions Relay**: Unified local proxy for **Vector Embeddings** (`/v1/embeddings` and Gemini `:embedContent` / `:batchEmbedContents` across `gemini-embedding-2`, OpenAI, NVIDIA NIM, Cloudflare AI, Mistral, OpenRouter, and Volcengine Ark), **Calibrated Decisions** (`/v1/decisions` and `/v1beta/decisions` cross-translating binary `noul`/`predicate`, `choice`, and `score` questions across Google `gemini-decision-2`, OpenAI `gpt-6-luna`, OpenRouter `pplx-decider`, and NVIDIA NIM Nemotron Decision), **Image Generation** (`/v1/images/generations`), **Text-to-Speech** (`/v1/audio/speech`), **Speech-to-Text** (`/v1/audio/transcriptions`), **Music Generation** (`/v1/audio/music`), and **Async Video / Task Jobs** (`/v1/videos`, `/v1/tasks/{id}`, `/v1/tasks/{id}/content`).
- **9 Upstream Adapter Types**: `openai_compatible`, `openai_responses`, `anthropic_messages`, `google_ai_studio`, `gcp_vertex_ai` (supporting API Keys, Service Account JSON JWT, and local `gcloud` ADC), **`seeapi`** (full-modality chat + media), plus **`fal`**, **`kie`**, and **`replicate`** for dedicated multimodal media generation (all with real official model-catalog discovery and zero-cost credential checks).
- **Zero-Loss Edge Handling**: Preserves tool calls, reasoning streams, prompt caching metadata, and Gemini `thoughtSignature` across multi-turn agent loops, plus SSE keep-alive heartbeats, SSRF-safe media fetching, and local media caching (`~/.lapwing/media/`).

### Built-in MCP Server (Streamable HTTP + stdio Bridge)
- **Zero-Dependency Local MCP Hub**: Exposes `list_models`, `generate_image`, `generate_speech`, `transcribe_audio`, `generate_music`, `generate_video`, `get_media_task`, `create_embeddings`, and `evaluate_decisions` over Streamable HTTP (`http://127.0.0.1:8399/mcp`) so any coding agent can generate media, compute embeddings, and evaluate calibrated decisions directly inside a chat session.
- **Token-Efficient Media Returns**: Generated artifacts are saved under `~/.lapwing/media/` and returned as local file paths plus `resource_link` HTTP URLs (no huge inline base64 blobs bloating agent context unless explicitly requested).
- **One-Click Agent Integration**: On the **MCP** page, tick the built-in `lapwing` row for any of 7 agents (Codex, Claude Code, OpenCode, Antigravity CLI, Pi, OpenClaw, Hermes). Ticking only writes the entry into that agent's own config file (no files are copied or installed); unticking removes it. Existing MCP servers, plugins, hooks, and comments are untouched, and the original file is backed up first. Includes a lightweight `lapwing mcp` stdio bridge for legacy clients.
- **One library for all your MCP servers**: Add or import MCP servers from installed agents, 12 curated official templates, live search on the official MCP Registry (`registry.modelcontextprotocol.io`), or pasted JSON/TOML/`npx`/`uvx`/`claude mcp add`/`codex mcp add` commands — with local runtime checks (`npx`/`uvx`/`docker`) and per-agent toggles in a server × agent matrix. Entries that differ from what an agent already has are never overwritten silently — you inspect a masked diff and choose which side wins. Secrets stay in the local database only.
- **Skills management, built-in `lapwing-multimodal` Skill & installer**: The **Skills** page pins OpenLapwing's built-in **`lapwing-multimodal`** Skill (teaching coding agents how to call local image/audio/music/video endpoints & MCP tools), auto-detects existing skills across 7 agents (Codex, Claude Code, OpenCode, Antigravity CLI, Pi, OpenClaw, Hermes — coexisting cleanly with CC Switch), lets you install new skills directly from **skills.sh**, **GitHub repositories**, or **local folders / `.zip` archives** into `~/.lapwing/skills/` with one-click GitHub updates and backup-safe uninstall, and enables them per agent via symlinks (falling back to a copy marked "not synced" where symlinks are unavailable).

### Routing Chains, Sticky Affinity & Failover
- **Modality-Isolated Routes & Virtual IDs (`Text / Image / Audio / Video / Embedding / Decisions`)**: Dedicated per-modality `auto` pools plus reusable chains (e.g., `coding-primary`, `fast-free`, `image-fast`, `video-pro`, `embed-free`, `decide-fast`) with `priority` failover or `round_robin` balancing across any combination of chat or multimodal providers and models (keeping non-chat routes isolated from coding-agent chat catalogs, with one-click cURL snippets for every modality).
- **Smart `auto` Pool**: Dynamically scores active upstreams by session affinity, quota headroom, latency, and cooldown state.
- **Explicit Pinning (`provider/model`)**: Target any upstream directly with syntax like `gcp/gemini-2.5-pro` or `deepseek/deepseek-reasoner`.
- **Cache-Friendly Sticky Routing**: Keeps multi-turn conversations anchored to the same upstream to protect prompt-cache hit rates, failing over automatically on `429` or upstream errors.

### Agent Takeover, Direct Mode & Safe Restore
- **Surgical Config Patching**: Updates only connection fields (endpoint, key, model) while keeping existing plugins, hooks, comments, and unrelated settings intact.
- **First-Write Safety Archive**: Automatically snapshots each agent's untouched original config before the first modification, with one-click restore and clean restore on shutdown.
- **Running Session Awareness**: Detects active CLI sessions and reminds you when an agent needs a restart to pick up config changes.

### Observability & Usage Analytics
- **Unified Local Metrics**: Tracks requests, input/output tokens, cached tokens & cache hit rate, TTFT, generation speed (tok/s), and success rate per agent, provider, and model.
- **Local Session Log Sync**: Reads local session logs from supported CLIs in read-only mode so your dashboard reflects full usage even when agents run in Direct Mode.
- **Built-in Playground & Probe**: Test chat/responses endpoints, inspect streaming output, and verify provider model health without leaving the app.

### Security, Encrypted Backups & Integrations
- **Two-Tier Local Storage**: Non-sensitive device preferences stay in `config.toml`; provider credentials and gateway keys are isolated in `~/.lapwing/gateway.db` (pure-Go SQLite, WAL mode, `0600` permissions).
- **Encrypted Backup & Restore**: Export and migrate your full setup as a password-protected `.lapwing-backup` archive (PBKDF2-SHA256 + AES-256-GCM) with pre-import preview.
- **Deep Link Import (`lapwing://v1/import`)**: Any website can trigger a local-confirmation one-click provider import into OpenLapwing, creating a locally managed offline provider without echoing or inheriting existing keys.
- **Optional FreeLLM Account Sync**: OpenLapwing runs 100% offline with zero account required. Optionally, sign in from the bottom-left sidebar to import selected keys from your FreeLLM Vault or claim a provider directory snapshot; auto-sync is off by default and signing out never removes local providers.

<details>
<summary><strong>Deep Link Parameter Spec (for site integrators)</strong></summary>

Open `lapwing://v1/import` with `URLSearchParams`-encoded query parameters: `name`, `provider_type` (default `openai_chat`), `base_url` (valid HTTP(S) URL without embedded credentials, query string, or fragment), comma-separated `models`, and optional `api_key` (`apiKey`). Links carrying an `api_key` are sensitive—generate them only on explicit user action and never publish, log, or track them (URL encoding is not encryption).

</details>

---

## Multimodal Generation & MCP Guide

### Typical Use Cases
- **Generate UI assets & mockups from coding agents**: Connect Claude Code / Codex / OpenCode / Cursor via MCP (or enable the built-in `lapwing-multimodal` Skill) and ask your agent to generate icons, hero banners, or placeholder illustrations with your OpenAI, Gemini Imagen, `SeeAPI`, `fal.ai`, `kie.ai`, or `Replicate` keys.
- **Voice narration, transcription & soundtracks**: Convert scripts to speech (`/v1/audio/speech`), transcribe recordings (`/v1/audio/transcriptions`), or generate background music (Google AI Studio Lyria 3, Vertex `lyria-002`, `kie.ai` Suno, `Replicate` MusicGen) from one local endpoint.
- **Async video generation with local playback & caching**: Submit Veo, Sora, Kling, or other video jobs via `/v1/videos` (or MCP `generate_video`), poll status on demand via `/v1/tasks/{id}`, and stream/cache expiring upstream outputs locally via `/v1/tasks/{id}/content`.
- **Codebase semantic indexing (RAG) & calibrated decisions**: Point local RAG / codebase-indexing tools at `/v1/embeddings` (or Gemini `:embedContent`) with automatic failover across free-tier `gemini-embedding-2`, NVIDIA NIM, Cloudflare AI, Mistral, and OpenAI, and evaluate fast zero-output-token Yes/No, Choice, and Rubric decisions via `/v1/decisions` or `/v1beta/decisions` (or MCP `create_embeddings` / `evaluate_decisions`).
- **Interactive debugging**: Test every modality in **Playground** (`Chat` with `Chat / Responses` switcher, `Image`, `Audio` → `TTS / STT / Music`, `Video`, `Embedding` with cosine similarity, `Decisions`, `MCP`) and filter historical requests by modality in **Logs**.

### 3-Step Quick Start
1. **Add a media-capable provider** in **Providers** (existing OpenAI-compatible / Google AI Studio / Vertex AI keys, or add `SeeAPI`, `fal.ai`, `kie.ai`, or `Replicate` using live model fetch or one-click presets).
2. **Verify in Playground** using the **Image**, **Audio**, or **Video** tab — or filter by modality in **Models** and click **Play** to jump directly to the matching tab.
3. **Connect your agent via MCP or Skill** on the **MCP** / **Skills** pages: tick built-in `lapwing` MCP or `lapwing-multimodal` Skill for the agent you use (start a new session afterwards), or copy a config snippet below.

### Connect Any MCP Client

Default Streamable HTTP endpoint: `http://127.0.0.1:8399/mcp` *(if you set a Gateway API Key, pass `Authorization: Bearer <YOUR_LAPWING_API_KEY>`)*

- **Claude Code** (`~/.claude.json`):
  ```json
  { "mcpServers": { "lapwing": { "type": "http", "url": "http://127.0.0.1:8399/mcp" } } }
  ```
- **Codex** (`~/.codex/config.toml`):
  ```toml
  [mcp_servers.lapwing]
  url = "http://127.0.0.1:8399/mcp"
  ```
- **OpenCode** (`~/.config/opencode/opencode.json`):
  ```json
  { "mcp": { "lapwing": { "type": "remote", "url": "http://127.0.0.1:8399/mcp", "enabled": true } } }
  ```
- **Cursor** (`.cursor/mcp.json`):
  ```json
  { "mcpServers": { "lapwing": { "url": "http://127.0.0.1:8399/mcp" } } }
  ```
- **Legacy stdio clients** (`lapwing mcp` forwards stdio JSON-RPC to the running HTTP `/mcp` endpoint):
  ```json
  { "mcpServers": { "lapwing": { "command": "lapwing", "args": ["mcp", "--url", "http://127.0.0.1:8399/mcp"] } } }
  ```

---

## API Endpoints

Default local listen address: `http://127.0.0.1:8399`

| Endpoint | Protocol | Description |
| :--- | :--- | :--- |
| `POST /v1/chat/completions` | OpenAI Chat | Streaming & non-streaming chat completions |
| `POST /v1/responses` | OpenAI Responses | Streaming & non-streaming Responses API |
| `POST /v1/messages` | Anthropic Messages | Messages API (`POST /v1/messages/count_tokens` supported) |
| `POST /v1beta/models/{model}:generateContent` | Gemini Native | Standard & `:streamGenerateContent?alt=sse` |
| `GET /v1/models` | OpenAI Models | Aggregated active models (with `modality`) & virtual routes |
| `POST /v1/embeddings` | OpenAI Embeddings | Text & multimodal vector embeddings (`float` / `base64`, `dimensions`) |
| `POST /v1beta/models/{model}:embedContent` | Gemini Embeddings | Gemini native `:embedContent` & `:batchEmbedContents` (also on `/v1/models/...`) |
| `POST /v1/decisions` | Decisions API | Unified calibrated `predicate`/`noul`, `choice` & `score` decisions (OpenAI, Gemini, OpenRouter, NVIDIA NIM) |
| `POST /v1beta/decisions` | Gemini Decisions | Google Gemini native `v1beta` Decisions API (`client.decisions.create`) |
| `POST /v1/images/generations` | OpenAI Images | Image generation (OpenAI, Imagen, Gemini Image, `fal`, `kie`, `Replicate`) |
| `POST /v1/audio/speech` | OpenAI Audio (TTS) | Text-to-speech synthesis (audio stream or async task) |
| `POST /v1/audio/transcriptions` | OpenAI Audio (STT) | Speech-to-text (`multipart/form-data` or JSON `audio_base64`) |
| `POST /v1/audio/music` | Music Gen | Music generation (sync Lyria WAV or async Suno / `fal` / `Replicate`) |
| `POST /v1/videos` | Async Video | Submit video job (alias: `POST /v1/video/generations`) |
| `GET /v1/tasks/{id}` | Async Tasks | On-demand task status & result refresh (alias: `GET /v1/videos/{id}`) |
| `GET /v1/tasks/{id}/content` | Media Stream | SSRF-safe proxy stream with local caching & HTTP `Range` support |
| `GET /v1/media/{id}` | Local Media | Serve managed artifacts saved in `~/.lapwing/media/` |
| `POST /mcp` | MCP (Streamable HTTP) | Built-in MCP server exposing multimodal & model tools (alias: `/mcp/lapwing`) |

---

## How OpenLapwing Compares

OpenLapwing shares the same coding-agent ecosystem as [CC Switch](https://github.com/farion1231/cc-switch) and [Magpie](https://github.com/yetone/magpie), but each tool optimizes for a different workflow. Rather than trying to replace all of them, OpenLapwing focuses on being a minimal, rock-solid local API gateway:

| Project | Primary Focus | Best Choice If You Want… |
| :--- | :--- | :--- |
| **[CC Switch](https://github.com/farion1231/cc-switch)** | All-in-one Agent config & ecosystem manager | Centralized management for **MCP servers, Skills, Prompts, session reading view, and subscription balance tracking** across 12+ tools. |
| **[Magpie](https://github.com/yetone/magpie)** | Multi-subscription account pool & privacy gateway | Pooling multiple paid subscriptions (**ChatGPT Pro, Claude Max, Copilot, Coding Plans**) across agents, plus built-in **local prompt secret masking**. |
| **[OpenLapwing](https://github.com/open-free-llm-api/openlapwing)** | Lightweight pure-Go multi-protocol & multimodal API gateway | A fast, single-binary (**zero-CGO**) gateway built strictly for **official & free-tier API keys**—focusing on lossless 4-protocol chat translation (including Gemini `thoughtSignature`), unified **image / audio / music / video generation relay** (OpenAI, Gemini/Vertex, `SeeAPI`, `fal.ai`, `kie.ai`, `Replicate`), a **built-in MCP server & multimodal Skill**, **prompt-cache sticky affinity**, custom **failover routing chains**, and a **native desktop app + official headless CLI**. |

---

## FAQ

<details>
<summary><strong>macOS says "OpenLapwing is damaged and can't be opened" or "cannot be verified" — how do I fix it?</strong></summary>

This is macOS Gatekeeper blocking apps downloaded from the internet that are ad-hoc signed without a paid Apple Developer notarization certificate—the file is **not** damaged.

After moving `OpenLapwing.app` to `/Applications`, clear the quarantine attribute in Terminal:

```bash
xattr -dr com.apple.quarantine /Applications/OpenLapwing.app
```

If you haven't moved it out of Downloads yet, run `xattr -dr com.apple.quarantine ~/Downloads/OpenLapwing.app` instead. For the headless CLI binary, run:

```bash
chmod +x ./openlapwing-cli-macos
xattr -d com.apple.quarantine ./openlapwing-cli-macos
```

You can always verify the downloaded file against `checksums.sha256` on the [Releases](https://github.com/open-free-llm-api/openlapwing/releases/latest) page or build directly from source with `make desktop`.

</details>

<details>
<summary><strong>Windows shows a SmartScreen warning, or Linux says "Permission denied"</strong></summary>

- **Windows**: Because the open-source executable does not carry a commercial EV code-signing certificate yet, Microsoft Defender SmartScreen may show a warning on first run. Click **More info** → **Run anyway**, or verify the binary hash against `checksums.sha256`.
- **Linux**: The CLI binary and `.AppImage` need execute permission before running (`chmod +x ./openlapwing-desktop-linux-x64.AppImage` or `chmod +x ./openlapwing-cli-linux-x64`). On Ubuntu/Debian/Mint, install the `.deb` with `sudo apt install ./openlapwing-desktop-linux-x64.deb` so its dependencies resolve automatically.

</details>

<details>
<summary><strong>Will using OpenLapwing get my account banned?</strong></summary>

OpenLapwing is designed from day one to avoid the two most common causes of vendor bans:

1. **No consumer-subscription reverse proxying**: OpenLapwing only calls documented, official API endpoints using your own API keys (or official GCP ADC / Service Account credentials). It does **not** extract, share, or reverse-proxy consumer subscription tokens (such as Claude Pro/Max, ChatGPT Plus/Pro, or GitHub Copilot) outside their official clients.
2. **Direct from your machine & no background polling**: Every request goes directly from your own local IP to the upstream API (never through a shared relay IP pool), and OpenLapwing uses passive health tracking with **zero background probing timers**—it only probes a model when you explicitly click Test.

As long as you follow each upstream provider's standard API terms of service, OpenLapwing adds no extra ban risk compared to calling the provider's API directly.

</details>

<details>
<summary><strong>Will taking over an agent overwrite my plugins, hooks, MCP servers, or comments?</strong></summary>

No. OpenLapwing performs non-destructive, field-level patching and only updates the connection fields needed for routing (endpoint, API key, and model). Before modifying any agent config file for the first time, OpenLapwing archives a pristine copy locally so you can restore your original setup cleanly at any time—and quitting the gateway restores taken-over configs automatically.

</details>

<details>
<summary><strong>Can I use Gemini, DeepSeek, or OpenRouter models inside Claude Code or Codex?</strong></summary>

Yes. Keep the agent in **Gateway Mode** (pointing to `http://127.0.0.1:8399`), select any model or custom routing chain (such as `coding-primary` or `gcp/gemini-2.5-pro`), and OpenLapwing automatically translates between Anthropic Messages, OpenAI Responses, OpenAI Chat, and Gemini Native—including multi-turn tool calls and reasoning/thought signatures.

</details>

<details>
<summary><strong>When should I use Direct Mode vs. Local Gateway Mode?</strong></summary>

- **Local Gateway Mode**: Best when you want cross-protocol models, custom failover chains (`coding-primary`), automatic `429` fallback, prompt-cache sticky affinity, or real-time request logs.
- **Protocol-Matched Direct Mode**: Best when your chosen upstream already natively speaks the agent's protocol and you want the CLI to talk directly to the upstream with zero local proxy hop.

</details>

<details>
<summary><strong>Where are my API keys and usage data stored? Is anything sent to the cloud?</strong></summary>

By default, everything stays 100% on your machine under `~/.lapwing/` (or the directory set by `GATEWAY_DATA_DIR`):
- `gateway.db` (SQLite): provider credentials, routing metadata, and local request metrics
- `config.toml`: non-sensitive device settings (port, affinity policy, retention days)
- `backups/`: automatic original config archives and DB snapshots

Inference requests always go directly from your machine to your configured upstream providers. Cloud sign-in (FreeLLM) is completely optional and never required. Optional anonymous usage telemetry (never prompts, API keys, or Base URLs) can be disabled in **Settings → Anonymous Telemetry** or via `DO_NOT_TRACK=1` / `LAPWING_TELEMETRY=0`.

</details>

<details>
<summary><strong>Does switching providers or failover break prompt caching?</strong></summary>

OpenLapwing defaults to **Sticky Affinity** (`affinity_policy = "sticky"`), which hashes your session fingerprint (system prompt + initial context) to keep consecutive turns pinned to the same upstream provider. It only switches upstreams if the pinned provider hits a `429` rate limit or fails, maximizing cache hit rates while still protecting reliability.

</details>

<details>
<summary><strong>Can I run OpenLapwing on a headless Linux server or over SSH?</strong></summary>

Yes. Alongside the native desktop app (`lapwing-desktop`), OpenLapwing ships an official single-binary headless CLI server (`lapwing`) for macOS, Linux, and Windows. It embeds the exact same web dashboard, API gateway, and agent tooling without requiring a desktop GUI—see the [Headless CLI Configuration Guide](docs/cli-guide.md) for setup details.

</details>

---

## Tech Stack

| Layer | Technology |
| :--- | :--- |
| **Gateway & CLI** | Go 1.27+ (`net/http`, zero-CGO single binary, `embed.FS`) |
| **Native Desktop & Tray** | [`mygo`](https://github.com/egoist/mygo) (native OS WebView + system tray, no Electron) |
| **Storage & Metrics** | Pure-Go SQLite ([`modernc.org/sqlite`](https://pkg.go.dev/modernc.org/sqlite), WAL mode) · TOML |
| **Web Dashboard** | React 19 · TypeScript · Tailwind CSS 4 · Vite 8 · i18next |
| **Backup Security** | PBKDF2-SHA256 + AES-256-GCM (`.lapwing-backup`) |

---

## Contributing

Issues, bug reports, and pull requests are welcome! See [CONTRIBUTING.md](CONTRIBUTING.md) for development setup and PR guidelines, [AGENTS.md](AGENTS.md) (or [CLAUDE.md](CLAUDE.md)) for AI coding-agent conventions, and [SECURITY.md](SECURITY.md) to report security vulnerabilities privately.

---

## Star History

<a href="https://www.star-history.com/#open-free-llm-api/openlapwing&Date">
 <picture>
   <source media="(prefers-color-scheme: dark)" srcset="https://api.star-history.com/svg?repos=open-free-llm-api/openlapwing&type=Date&theme=dark" />
   <source media="(prefers-color-scheme: light)" srcset="https://api.star-history.com/svg?repos=open-free-llm-api/openlapwing&type=Date" />
   <img alt="Star History Chart" src="https://api.star-history.com/svg?repos=open-free-llm-api/openlapwing&type=Date" />
 </picture>
</a>

---

## License

[MIT](LICENSE)
