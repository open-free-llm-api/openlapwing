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

[English](../../README.md) · [简体中文](../../README_ZH.md) · [Русский](README.ru.md) · **Français** · [Português](README.pt.md) · [Español](README.es.md) · [日本語](README.ja.md) · [Türkçe](README.tr.md)

</div>

---

## Cas d'usage clés

- **Crédits Google GCP & Vertex AI dans Claude Code et Codex** — authentification par clé API, Service Account JSON, `gcloud` ADC ou Google AI Studio avec préservation de `thoughtSignature` ([guide](https://openlapwing.org/guides/claude-code-vertex-ai/)).
- **OpenAI, Gemini, DeepSeek, OpenRouter et Ollama dans Claude Code** — traduction locale vers Anthropic Messages sur `127.0.0.1:8399` tout en préservant hooks et serveurs MCP ([guide](https://openlapwing.org/guides/claude-code-deepseek-openrouter/)).
- **Claude Sonnet / Opus et Gemini dans OpenAI Codex CLI** — pont bidirectionnel `/v1/responses` et patch non destructif de `~/.codex/config.toml` ([guide](https://openlapwing.org/guides/codex-cli-claude-gemini/)).
- **Agrégation de toutes vos API LLM avec failover 429** — pool auto intelligent, chaînes `P1 → P3` et cache de prompts persistant ([guide](https://openlapwing.org/guides/aggregate-llm-apis-429-failover/)).
- **API officielles uniquement — zéro risque de ban** — aucun détournement d'abonnement OAuth, zéro polling en arrière-plan, secrets stockés uniquement dans SQLite local (`~/.lapwing/gateway.db`, permissions `0600`).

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
