<div align="center">

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="../../assets/brand/logo-dark.png" />
  <source media="(prefers-color-scheme: light)" srcset="../../assets/brand/logo-light.png" />
  <img src="../../assets/brand/logo-light.png" width="440" alt="OpenLapwing — One Gateway. Every Model. Your Keys." />
</picture>

### Gateway de IA local multiprotocolo y agregador de todas tus APIs de LLM

**Unifica Google Vertex AI, AI Studio, Anthropic, OpenAI, DeepSeek, OpenRouter y Ollama local**<br>
para ejecutar **Claude Code, Codex, OpenCode, Pi, Antigravity CLI, Hermes Agent y OpenClaw** con traducción sin pérdida y failover automático ante `429`.

[![Sitio](https://img.shields.io/badge/web-openlapwing.org%2Fes-0071e3)](https://openlapwing.org/es/)
[![Release](https://img.shields.io/github/v/release/open-free-llm-api/openlapwing?color=165bf8&label=release)](https://github.com/open-free-llm-api/openlapwing/releases)
[![Descargas](https://img.shields.io/github/downloads/open-free-llm-api/openlapwing/total?color=10b981&label=downloads)](https://github.com/open-free-llm-api/openlapwing/releases)
[![Licencia](https://img.shields.io/badge/license-MIT-111111)](../../LICENSE)

[English](../../README.md) · [简体中文](../../README_ZH.md) · [Русский](README.ru.md) · [Français](README.fr.md) · [Português](README.pt.md) · **Español** · [日本語](README.ja.md) · [Türkçe](README.tr.md)

</div>

---

## Casos de uso principales

- **Créditos de Google GCP y Vertex AI en Claude Code y Codex** — compatible con API Key, Service Account JSON, `gcloud` ADC y Google AI Studio preservando `thoughtSignature` ([guía](https://openlapwing.org/guides/claude-code-vertex-ai/)).
- **OpenAI, Gemini, DeepSeek, OpenRouter y Ollama en Claude Code** — traducción local a Anthropic Messages en `127.0.0.1:8399` manteniendo hooks y MCP intactos ([guía](https://openlapwing.org/guides/claude-code-deepseek-openrouter/)).
- **Claude Sonnet / Opus y Gemini en OpenAI Codex CLI** — puente bidireccional `/v1/responses` y parche seguro en `~/.codex/config.toml` ([guía](https://openlapwing.org/guides/codex-cli-claude-gemini/)).
- **Agrega todas tus APIs de LLM con failover 429** — pool automático inteligente, cadenas `P1 → P3` y caché de prompts fija ([guía](https://openlapwing.org/guides/aggregate-llm-apis-429-failover/)).
- **Solo APIs oficiales — cero riesgo de baneo** — sin proxy de suscripciones, sin polling en segundo plano y secretos aislados en SQLite local (`~/.lapwing/gateway.db`, permisos `0600`).

## Instalación rápida

```powershell
# Windows PowerShell (instala OpenLapwing.exe + acceso directo; $env:OPENLAPWING_CLI="1" para CLI)
irm https://openlapwing.org/install.ps1 | iex
```

```bash
# macOS (instala OpenLapwing.app y limpia Gatekeeper) / Linux (.deb o CLI sin CGO)
curl -fsSL https://openlapwing.org/install.sh | sh

# Solo CLI headless (con interfaz web integrada en http://127.0.0.1:8399)
curl -fsSL https://openlapwing.org/install.sh | sh -s -- --cli
```

Descargas directas (`.exe`, `.dmg`, `.deb`, `.AppImage`, CLI) en **[GitHub Releases](https://github.com/open-free-llm-api/openlapwing/releases/latest)** y sitio oficial **[openlapwing.org/es/](https://openlapwing.org/es/)**. En distribuciones Linux no Debian (Fedora, Arch, openSUSE, glibc 2.35+), usa `openlapwing-desktop-linux-x64.AppImage` (`chmod +x` y ejecutar; incluye GTK 3 y WebKitGTK 4.1).

Documentación completa: **[English README](../../README.md)** · **[Installation Guide](../install.md)** · **[CLI Guide](../cli-guide.md)** · **[Usage Guide](../usage.md)**
