<div align="center">

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="../../assets/brand/logo-dark.png" />
  <source media="(prefers-color-scheme: light)" srcset="../../assets/brand/logo-light.png" />
  <img src="../../assets/brand/logo-light.png" width="440" alt="OpenLapwing — One Gateway. Every Model. Your Keys." />
</picture>

### Lokales Multi-Protokoll-KI-Gateway für alle deine LLM-APIs

**Bündelt Google Vertex AI, AI Studio, Anthropic, OpenAI, DeepSeek, OpenRouter und lokales Ollama;**<br>
betreibt **Claude Code, Codex, OpenCode, Pi, Antigravity CLI, Hermes Agent und OpenClaw** ohne Protokollverlust und mit automatischem `429`-Failover.

[![Offizielle Website](https://img.shields.io/badge/site-openlapwing.org%2Fde-0071e3)](https://openlapwing.org/de/)
[![Release](https://img.shields.io/github/v/release/open-free-llm-api/openlapwing?color=165bf8&label=release)](https://github.com/open-free-llm-api/openlapwing/releases)
[![Downloads](https://img.shields.io/github/downloads/open-free-llm-api/openlapwing/total?color=10b981&label=downloads)](https://github.com/open-free-llm-api/openlapwing/releases)
[![License](https://img.shields.io/badge/license-MIT-111111)](../../LICENSE)

[English](../../README.md) · [简体中文](../../README_ZH.md) · [繁體中文](README.zh-TW.md) · [Русский](README.ru.md) · [Français](README.fr.md) · [Português](README.pt.md) · [Español](README.es.md) · [日本語](README.ja.md) · [Türkçe](README.tr.md) · **Deutsch** · [Nederlands](README.nl.md) · [Bahasa Indonesia](README.id.md) · [Suomi](README.fi.md)

</div>

---

## Zentrale Anwendungsfälle

- **Google-GCP-Guthaben und Vertex AI in Claude Code & Codex** — unterstützt API-Schlüssel, Service Account JSON, `gcloud` ADC und Google AI Studio; bewahrt Gemini `thoughtSignature` bei mehrstufigen Tool-Aufrufen ([Anleitung](https://openlapwing.org/guides/claude-code-vertex-ai/)).
- **OpenAI, Gemini, DeepSeek, OpenRouter und Ollama in Claude Code** — lokale Übersetzung zu Anthropic Messages unter `127.0.0.1:8399`, ohne Hooks oder MCP-Konfigurationen zu verändern ([Anleitung](https://openlapwing.org/guides/claude-code-deepseek-openrouter/)).
- **Claude Sonnet / Opus und Gemini in OpenAI Codex CLI** — bidirektionale `/v1/responses`-Brücke und sicheres Patching von `~/.codex/config.toml` inklusive automatischem Backup ([Anleitung](https://openlapwing.org/guides/codex-cli-claude-gemini/)).
- **Alle LLM-APIs mit `429`-Failover bündeln** — intelligenter `auto`-Pool, `P1 → P3`-Prioritätsketten und sitzungsgebundenes Prompt-Caching ([Anleitung](https://openlapwing.org/guides/aggregate-llm-apis-429-failover/)).
- **Nur offizielle APIs — null Sperrrisiko** — kein OAuth-Proxy für Endkunden-Abos und keine Hintergrund-Healthchecks; alle Schlüssel bleiben lokal in SQLite (`~/.lapwing/gateway.db`, `0600`-Berechtigungen).
- **Einheitlicher Multimodal-Proxy (Bild, Audio, Musik & Video)** — ein lokales Gateway für `/v1/embeddings`, `/v1/decisions` (`/v1beta/decisions`), `/v1/images/generations`, `/v1/audio/speech` (TTS), `/v1/audio/transcriptions` (STT), `/v1/audio/music` und asynchrone Video-Aufgaben (`/v1/videos`, `/v1/tasks/{id}`, `/v1/tasks/{id}/content`, lokaler Cache in `~/.lapwing/media/`), mit nach Modalität getrennten `auto`-Pools und Failover-Routen (`Text / Bild / Audio / Video`). Unterstützt OpenAI, Google AI Studio / Vertex AI (Imagen, Gemini Image/TTS, Lyria 3, Veo), **`SeeAPI`** (Chat + Multimodal), **`fal.ai`**, **`kie.ai`** und **`Replicate`**.
- **Integrierter MCP-Server & MCP-Bibliothek** — stellt `list_models`, `generate_image`, `generate_speech`, `transcribe_audio`, `generate_music`, `generate_video` und `get_media_task`, `create_embeddings`, `evaluate_decisions` unter `http://127.0.0.1:8399/mcp` bereit (inkl. `lapwing mcp` stdio-Brücke). Auf der **MCP**-Seite kannst du `lapwing` aktivieren oder eigene Server aus offiziellen Vorlagen, der **offiziellen MCP Registry**-Suche oder per Einfügen von JSON/TOML/`npx`/`uvx`/`claude mcp add`/`codex mcp add` mit Live-Vorschau übersichtlich in einer 7-Agenten-Matrix verwalten.
- **Skills-Verwaltung, integrierter Skill `lapwing-multimodal` & Installation** — die **Skills**-Seite pinnt den integrierten Skill **`lapwing-multimodal`**, erkennt vorhandene Skills in allen 7 Agenten (kompatibel mit CC Switch), installiert neue Skills über **skills.sh**, **GitHub-Repositories** oder **lokalen Ordner / `.zip`** in `~/.lapwing/skills/` (inkl. Aktualisierung und Deinstallation mit Backup) und aktiviert sie per Symlink ohne doppelte Dateien auf der Festplatte.

## Multimodale Generierung & MCP: Schnellstart

1. Füge unter **Providers** einen Schlüssel für OpenAI, Gemini/Vertex, `SeeAPI`, `fal.ai`, `kie.ai` oder `Replicate` hinzu (mit offiziellem Modellabruf und Vorlagen).
2. Teste direkt im **Playground** (`Bild`, `Audio → TTS/STT/Musik`, `Video`, `MCP`) oder filtere in **Models**, **Routes** und **Logs** nach Modalität.
3. Aktiviere auf der **MCP**- bzw. **Skills**-Seite den Schalter für `lapwing` oder `lapwing-multimodal` bei deinem Agenten (und starte danach eine neue Sitzung) oder kopiere die folgende Konfiguration:

```json
{ "mcpServers": { "lapwing": { "type": "http", "url": "http://127.0.0.1:8399/mcp" } } }
```

*(Für ältere stdio-Clients: `"command": "lapwing", "args": ["mcp", "--url", "http://127.0.0.1:8399/mcp"]`.)*

## Schnellinstallation

```bash
# macOS (installiert OpenLapwing.app und entfernt Gatekeeper-Quarantäne) / Linux (.deb, .AppImage oder Zero-CGO-CLI)
curl -fsSL https://openlapwing.org/install.sh | sh

# Nur Headless-CLI (mit eingebetteter Web-Oberfläche unter http://127.0.0.1:8399)
curl -fsSL https://openlapwing.org/install.sh | sh -s -- --cli
```

```powershell
# Windows PowerShell (OpenLapwing.exe + Startmenü-Verknüpfung; für CLI: $env:OPENLAPWING_CLI="1")
irm https://openlapwing.org/install.ps1 | iex
```

Direkte Downloads (`.exe`, `.dmg`, `.deb`, `.AppImage`, CLI) findest du unter **[GitHub Releases](https://github.com/open-free-llm-api/openlapwing/releases/latest)** und auf der offiziellen Website (**[openlapwing.org/de/](https://openlapwing.org/de/)**). Auf nicht-Debian-basierten Linux-Distributionen (Fedora, Arch, openSUSE, glibc 2.35+) kannst du `openlapwing-desktop-linux-x64.AppImage` inklusive GTK 3 und WebKitGTK 4.1 direkt ausführen (mit `chmod +x`).

Weiterführende Dokumentation: **[English README](../../README.md)** · **[Installation Guide](../install.md)** · **[CLI Guide](../cli-guide.md)** · **[Usage Guide](../usage.md)**
