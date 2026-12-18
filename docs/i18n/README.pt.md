<div align="center">

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="../../assets/brand/logo-dark.png" />
  <source media="(prefers-color-scheme: light)" srcset="../../assets/brand/logo-light.png" />
  <img src="../../assets/brand/logo-light.png" width="440" alt="OpenLapwing — One Gateway. Every Model. Your Keys." />
</picture>

### Gateway de IA local multiprotocolo e agregador de todas as suas APIs de LLM

**Unifique Google Vertex AI, AI Studio, Anthropic, OpenAI, DeepSeek, OpenRouter e Ollama local**<br>
para usar **Claude Code, Codex, OpenCode, Pi, Antigravity CLI, Hermes Agent e OpenClaw** com tradução sem perda e failover automático em `429`.

[![Site](https://img.shields.io/badge/site-openlapwing.org%2Fpt-0071e3)](https://openlapwing.org/pt/)
[![Release](https://img.shields.io/github/v/release/open-free-llm-api/openlapwing?color=165bf8&label=release)](https://github.com/open-free-llm-api/openlapwing/releases)
[![Downloads](https://img.shields.io/github/downloads/open-free-llm-api/openlapwing/total?color=10b981&label=downloads)](https://github.com/open-free-llm-api/openlapwing/releases)
[![Licença](https://img.shields.io/badge/license-MIT-111111)](../../LICENSE)

[English](../../README.md) · [简体中文](../../README_ZH.md) · [Русский](README.ru.md) · [Français](README.fr.md) · **Português** · [Español](README.es.md) · [日本語](README.ja.md) · [Türkçe](README.tr.md)

</div>

---

## Principais casos de uso

- **Créditos do Google GCP e Vertex AI no Claude Code e Codex** — suporte a API Key, Service Account JSON, `gcloud` ADC e Google AI Studio preservando `thoughtSignature` ([guia](https://openlapwing.org/guides/claude-code-vertex-ai/)).
- **OpenAI, Gemini, DeepSeek, OpenRouter e Ollama no Claude Code** — tradução local para Anthropic Messages em `127.0.0.1:8399` sem quebrar hooks nem MCPs ([guia](https://openlapwing.org/guides/claude-code-deepseek-openrouter/)).
- **Claude Sonnet / Opus e Gemini dentro do OpenAI Codex CLI** — ponte bidirecional `/v1/responses` e patch seguro em `~/.codex/config.toml` ([guia](https://openlapwing.org/guides/codex-cli-claude-gemini/)).
- **Agregue todas as suas APIs de LLM com failover 429** — pool automático inteligente, cadeias `P1 → P3` e cache de prompts fixo ([guia](https://openlapwing.org/guides/aggregate-llm-apis-429-failover/)).
- **Apenas APIs oficiais — zero risco de banimento** — sem proxy de assinaturas de consumidor, sem polling em segundo plano e chaves isoladas no SQLite local (`~/.lapwing/gateway.db`, permissão `0600`).

## Instalação rápida

```powershell
# Windows PowerShell (instala OpenLapwing.exe + atalho no Menu Iniciar; $env:OPENLAPWING_CLI="1" para CLI)
irm https://openlapwing.org/install.ps1 | iex
```

```bash
# macOS (instala OpenLapwing.app e remove quarentena do Gatekeeper) / Linux (.deb ou CLI sem CGO)
curl -fsSL https://openlapwing.org/install.sh | sh

# Apenas CLI headless (com interface web embutida em http://127.0.0.1:8399)
curl -fsSL https://openlapwing.org/install.sh | sh -s -- --cli
```

Instaladores diretos (`.exe`, `.dmg`, `.deb`, `.AppImage`, CLI) no **[GitHub Releases](https://github.com/open-free-llm-api/openlapwing/releases/latest)** e site oficial **[openlapwing.org/pt/](https://openlapwing.org/pt/)**. Em distribuições Linux não Debian (Fedora, Arch, openSUSE, glibc 2.35+), use `openlapwing-desktop-linux-x64.AppImage` (`chmod +x` e execute; inclui GTK 3 e WebKitGTK 4.1).

Documentação completa: **[English README](../../README.md)** · **[Installation Guide](../install.md)** · **[CLI Guide](../cli-guide.md)** · **[Usage Guide](../usage.md)**
