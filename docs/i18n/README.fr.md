<div align="center">

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="../../assets/brand/logo-dark.png" />
  <source media="(prefers-color-scheme: light)" srcset="../../assets/brand/logo-light.png" />
  <img src="../../assets/brand/logo-light.png" width="440" alt="OpenLapwing — One Gateway. Every Model. Your Keys." />
</picture>

### Passerelle IA locale multi-protocoles et agrégateur de toutes vos API LLM

**Unifiez Google Vertex AI, AI Studio, Anthropic, OpenAI, DeepSeek, OpenRouter et Ollama local**<br>
pour piloter **Claude Code, Codex, OpenCode, Pi, Antigravity CLI, Hermes Agent et OpenClaw** avec traduction sans perte et bascule automatique sur `429`.

[![Site](https://img.shields.io/badge/site-openlapwing.org%2Ffr-0071e3)](https://openlapwing.org/fr/)
[![Release](https://img.shields.io/github/v/release/open-free-llm-api/openlapwing?color=165bf8&label=release)](https://github.com/open-free-llm-api/openlapwing/releases)
[![Téléchargements](https://img.shields.io/github/downloads/open-free-llm-api/openlapwing/total?color=10b981&label=downloads)](https://github.com/open-free-llm-api/openlapwing/releases)
[![Licence](https://img.shields.io/badge/license-MIT-111111)](../../LICENSE)

[English](../../README.md) · [简体中文](../../README_ZH.md) · [繁體中文](README.zh-TW.md) · [Русский](README.ru.md) · **Français** · [Português](README.pt.md) · [Español](README.es.md) · [日本語](README.ja.md) · [Türkçe](README.tr.md) · [Deutsch](README.de.md) · [Nederlands](README.nl.md) · [Bahasa Indonesia](README.id.md) · [Suomi](README.fi.md)

</div>

---

## Cas d'usage clés

- **Crédits Google GCP & Vertex AI dans Claude Code et Codex** — authentification par clé API, Service Account JSON, `gcloud` ADC ou Google AI Studio avec préservation de `thoughtSignature` ([guide](https://openlapwing.org/guides/claude-code-vertex-ai/)).
- **OpenAI, Gemini, DeepSeek, OpenRouter et Ollama dans Claude Code** — traduction locale vers Anthropic Messages sur `127.0.0.1:8399` tout en préservant hooks et serveurs MCP ([guide](https://openlapwing.org/guides/claude-code-deepseek-openrouter/)).
- **Claude Sonnet / Opus et Gemini dans OpenAI Codex CLI** — pont bidirectionnel `/v1/responses` et patch non destructif de `~/.codex/config.toml` ([guide](https://openlapwing.org/guides/codex-cli-claude-gemini/)).
- **Agrégation de toutes vos API LLM avec failover 429** — pool auto intelligent, chaînes `P1 → P3` et cache de prompts persistant ([guide](https://openlapwing.org/guides/aggregate-llm-apis-429-failover/)).
- **API officielles uniquement — zéro risque de ban** — aucun détournement d'abonnement OAuth, zéro polling en arrière-plan, secrets stockés uniquement dans SQLite local (`~/.lapwing/gateway.db`, permissions `0600`).
- **Génération multimodale unifiée (Image, Audio, Musique & Vidéo)** — proxy local pour `/v1/embeddings`, `/v1/decisions` (`/v1beta/decisions`), `/v1/images/generations`, `/v1/audio/speech` (TTS), `/v1/audio/transcriptions` (STT), `/v1/audio/music` et les tâches vidéo asynchrones (`/v1/videos`, `/v1/tasks/{id}`, `/v1/tasks/{id}/content` avec cache local dans `~/.lapwing/media/`), avec pools `auto` et routes de failover isolées par modalité (`Texte / Image / Audio / Vidéo`). Compatible avec OpenAI, Google AI Studio / Vertex AI (Imagen, Gemini Image/TTS, Lyria 3, Veo), **`SeeAPI`** (chat + multimodal), **`fal.ai`**, **`kie.ai`** et **`Replicate`**.
- **Serveur MCP intégré et bibliothèque MCP** — expose `list_models`, `generate_image`, `generate_speech`, `transcribe_audio`, `generate_music`, `generate_video` et `get_media_task`, `create_embeddings`, `evaluate_decisions` sur `http://127.0.0.1:8399/mcp` (et `lapwing mcp` en stdio). Sur la page **MCP**, activez `lapwing` ou ajoutez vos serveurs via des modèles officiels, le **Registry MCP officiel** ou en collant JSON/TOML/`npx`/`uvx`/`claude mcp add`/`codex mcp add` (avec aperçu instantané) dans une matrice serveur × agent pour 7 agents.
- **Gestion, Skill intégré `lapwing-multimodal` et installation des Skills** — la page **Skills** épingle le Skill intégré **`lapwing-multimodal`**, détecte les skills existants dans 7 agents (en coexistant avec CC Switch), permet d'en installer depuis **skills.sh**, **GitHub** ou un **dossier local / `.zip`** dans `~/.lapwing/skills/` (avec mise à jour et désinstallation sauvegardée) et les active par lien symbolique sans duplication.

## Multimodal & MCP : démarrage rapide

1. Ajoutez une clé dans **Providers** (OpenAI, Gemini/Vertex, `SeeAPI`, `fal.ai`, `kie.ai` ou `Replicate`, avec récupération officielle des modèles et préréglages).
2. Testez dans **Playground** (`Image`, `Audio → TTS/STT/Music`, `Video`, `MCP`) ou filtrez par modalité dans **Models**, **Routes** et **Logs**.
3. Sur **MCP** / **Skills**, cochez `lapwing` ou `lapwing-multimodal` pour votre agent (ouvrez ensuite une nouvelle session), ou copiez ce snippet :

```json
{ "mcpServers": { "lapwing": { "type": "http", "url": "http://127.0.0.1:8399/mcp" } } }
```

*(Clients stdio hérités : `"command": "lapwing", "args": ["mcp", "--url", "http://127.0.0.1:8399/mcp"]`.)*

## Installation rapide

```bash
# macOS (installe OpenLapwing.app et lève Gatekeeper) / Linux (.deb ou CLI sans CGO)
curl -fsSL https://openlapwing.org/install.sh | sh

# CLI seule (serveurs Linux / SSH, interface web incluse sur http://127.0.0.1:8399)
curl -fsSL https://openlapwing.org/install.sh | sh -s -- --cli
```

```powershell
# Windows PowerShell (installe OpenLapwing.exe + raccourci Démarrer ; $env:OPENLAPWING_CLI="1" pour la CLI)
irm https://openlapwing.org/install.ps1 | iex
```

Téléchargements directs (`.exe`, `.dmg`, `.deb`, `.AppImage`, CLI) sur **[GitHub Releases](https://github.com/open-free-llm-api/openlapwing/releases/latest)** et site officiel **[openlapwing.org/fr/](https://openlapwing.org/fr/)**. Sur les distributions Linux non Debian (Fedora, Arch, openSUSE, glibc 2.35+), utilisez `openlapwing-desktop-linux-x64.AppImage` (`chmod +x` puis exécution ; GTK 3 et WebKitGTK 4.1 intégrés).

Documentation complète : **[English README](../../README.md)** · **[Installation Guide](../install.md)** · **[CLI Guide](../cli-guide.md)** · **[Usage Guide](../usage.md)**
