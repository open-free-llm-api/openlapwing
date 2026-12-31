<div align="center">

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="../../assets/brand/logo-dark.png" />
  <source media="(prefers-color-scheme: light)" srcset="../../assets/brand/logo-light.png" />
  <img src="../../assets/brand/logo-light.png" width="440" alt="OpenLapwing — One Gateway. Every Model. Your Keys." />
</picture>

### Lokale multiprotocol AI-gateway voor al je LLM API's

**Bundelt Google Vertex AI, AI Studio, Anthropic, OpenAI, DeepSeek, OpenRouter en lokale Ollama;**<br>
**draait Claude Code, Codex, OpenCode, Pi, Antigravity CLI, Hermes Agent en OpenClaw** zonder protocolverlies en met automatische `429`-failover.

[![Officiële website](https://img.shields.io/badge/site-openlapwing.org%2Fnl-0071e3)](https://openlapwing.org/nl/)
[![Release](https://img.shields.io/github/v/release/open-free-llm-api/openlapwing?color=165bf8&label=release)](https://github.com/open-free-llm-api/openlapwing/releases)
[![Downloads](https://img.shields.io/github/downloads/open-free-llm-api/openlapwing/total?color=10b981&label=downloads)](https://github.com/open-free-llm-api/openlapwing/releases)
[![License](https://img.shields.io/badge/license-MIT-111111)](../../LICENSE)

[English](../../README.md) · [简体中文](../../README_ZH.md) · [繁體中文](README.zh-TW.md) · [Русский](README.ru.md) · [Français](README.fr.md) · [Português](README.pt.md) · [Español](README.es.md) · [日本語](README.ja.md) · [Türkçe](README.tr.md) · [Deutsch](README.de.md) · **Nederlands** · [Bahasa Indonesia](README.id.md) · [Suomi](README.fi.md)

</div>

---

## Belangrijkste gebruiksscenario's

- **Google GCP-tegoeden en Vertex AI in Claude Code en Codex** — ondersteuning voor API Key, Service Account JSON, `gcloud` ADC en Google AI Studio; behoudt Gemini `thoughtSignature` bij tool-calls over meerdere beurten ([handleiding](https://openlapwing.org/guides/claude-code-vertex-ai/)).
- **OpenAI, Gemini, DeepSeek, OpenRouter en Ollama in Claude Code** — lokale Anthropic Messages-vertaling op `127.0.0.1:8399`; laat hooks en MCP-configuraties intact ([handleiding](https://openlapwing.org/guides/claude-code-deepseek-openrouter/)).
- **Claude Sonnet / Opus en Gemini in OpenAI Codex CLI** — bidirectionele `/v1/responses`-bridge en veilige patch van `~/.codex/config.toml` met automatische back-up ([handleiding](https://openlapwing.org/guides/codex-cli-claude-gemini/)).
- **Bundel alle LLM API's in één pool met 429-failover** — slimme `auto`-pool, `P1 → P3`-prioriteitsketens en sessiegebonden promptcache ([handleiding](https://openlapwing.org/guides/aggregate-llm-apis-429-failover/)).
- **Alleen officiële API's — geen banrisico** — geen OAuth-omleiding van consumentenabonnementen en geen achtergrond-healthchecks; alle sleutels blijven opgeslagen in lokale SQLite (`~/.lapwing/gateway.db`, permissies `0600`).
- **Gecombineerde multimodale proxy (Afbeelding, Audio, Muziek en Video)** — één lokale gateway voor `/v1/embeddings`, `/v1/decisions` (`/v1beta/decisions`), `/v1/images/generations`, `/v1/audio/speech` (TTS), `/v1/audio/transcriptions` (STT), `/v1/audio/music` en asynchrone videotaken (`/v1/videos`, `/v1/tasks/{id}`, `/v1/tasks/{id}/content`, lokale cache in `~/.lapwing/media/`), met `auto`-pools en failover-routes per modaliteit (`Tekst / Afbeelding / Audio / Video`). Ondersteunt OpenAI, Google AI Studio / Vertex AI (Imagen, Gemini Image/TTS, Lyria 3, Veo), **`SeeAPI`** (chat + multimodaal), **`fal.ai`**, **`kie.ai`** en **`Replicate`**.
- **Ingebouwde MCP-server en MCP-bibliotheek** — biedt `list_models`, `generate_image`, `generate_speech`, `transcribe_audio`, `generate_music`, `generate_video` en `get_media_task`, `create_embeddings`, `evaluate_decisions` via `http://127.0.0.1:8399/mcp` (inclusief `lapwing mcp` stdio-bridge). Schakel `lapwing` in op de pagina **MCP** of beheer je eigen servers in de 7-agentmatrix via officiële sjablonen, de **officiële MCP Registry**-zoekfunctie of door JSON/TOML/`npx`/`uvx`/`claude mcp add`/`codex mcp add` te plakken met live voorbeeld.
- **Skills-beheer, ingebouwde `lapwing-multimodal`-skill en installatie** — de pagina **Skills** zet de ingebouwde **`lapwing-multimodal`**-skill vast, detecteert bestaande skills in alle 7 agents (compatibel met CC Switch), installeert nieuwe skills in `~/.lapwing/skills/` vanaf **skills.sh**, **GitHub-repositories** of een **lokale map / `.zip`** (inclusief bijwerken en verwijderen met back-up) en activeert ze via symlinks zonder dubbele kopieën op schijf.

## Multimodale generatie en MCP: snelstart

1. Voeg bij **Providers** een OpenAI-, Gemini/Vertex-, `SeeAPI`-, `fal.ai`-, `kie.ai`- of `Replicate`-sleutel toe (met automatisch ophalen van officiële modellijsten en voorinstellingen).
2. Test in **Playground** (`Afbeelding`, `Audio → TTS/STT/Muziek`, `Video`, `MCP`) of filter op modaliteit in **Models**, **Routes** en **Logs**.
3. Zet op de pagina **MCP** / **Skills** `lapwing` of `lapwing-multimodal` aan voor je agent (en start daarna een nieuwe sessie), of kopieer de onderstaande configuratie:

```json
{ "mcpServers": { "lapwing": { "type": "http", "url": "http://127.0.0.1:8399/mcp" } } }
```

*(Voor oudere stdio-clients: `"command": "lapwing", "args": ["mcp", "--url", "http://127.0.0.1:8399/mcp"]`.)*

## Snelle installatie

```bash
# macOS (installeert OpenLapwing.app en verwijdert Gatekeeper-quarantaine) / Linux (.deb, .AppImage of zero-CGO CLI)
curl -fsSL https://openlapwing.org/install.sh | sh

# Alleen headless CLI (met ingebouwde webinterface op http://127.0.0.1:8399)
curl -fsSL https://openlapwing.org/install.sh | sh -s -- --cli
```

```powershell
# Windows PowerShell (OpenLapwing.exe + snelkoppeling in Startmenu; zet $env:OPENLAPWING_CLI="1" voor CLI)
irm https://openlapwing.org/install.ps1 | iex
```

Directe downloads (`.exe`, `.dmg`, `.deb`, `.AppImage`, CLI) zijn beschikbaar op **[GitHub Releases](https://github.com/open-free-llm-api/openlapwing/releases/latest)** en op de officiële website (**[openlapwing.org/nl/](https://openlapwing.org/nl/)**). Op niet-Debian Linux-distributies (Fedora, Arch, openSUSE, glibc 2.35+) kun je `openlapwing-desktop-linux-x64.AppImage` (met GTK 3 en WebKitGTK 4.1) direct uitvoeren na `chmod +x`.

Uitgebreide documentatie: **[English README](../../README.md)** · **[Installation Guide](../install.md)** · **[CLI Guide](../cli-guide.md)** · **[Usage Guide](../usage.md)**
