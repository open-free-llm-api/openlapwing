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

[English](../../README.md) · [简体中文](../../README_ZH.md) · [繁體中文](README.zh-TW.md) · [Русский](README.ru.md) · [Français](README.fr.md) · **Português** · [Español](README.es.md) · [日本語](README.ja.md) · [Türkçe](README.tr.md) · [Deutsch](README.de.md) · [Nederlands](README.nl.md) · [Bahasa Indonesia](README.id.md) · [Suomi](README.fi.md)

</div>

---

## Principais casos de uso

- **Créditos do Google GCP e Vertex AI no Claude Code e Codex** — suporte a API Key, Service Account JSON, `gcloud` ADC e Google AI Studio preservando `thoughtSignature` ([guia](https://openlapwing.org/guides/claude-code-vertex-ai/)).
- **OpenAI, Gemini, DeepSeek, OpenRouter e Ollama no Claude Code** — tradução local para Anthropic Messages em `127.0.0.1:8399` sem quebrar hooks nem MCPs ([guia](https://openlapwing.org/guides/claude-code-deepseek-openrouter/)).
- **Claude Sonnet / Opus e Gemini dentro do OpenAI Codex CLI** — ponte bidirecional `/v1/responses` e patch seguro em `~/.codex/config.toml` ([guia](https://openlapwing.org/guides/codex-cli-claude-gemini/)).
- **Agregue todas as suas APIs de LLM com failover 429** — pool automático inteligente, cadeias `P1 → P3` e cache de prompts fixo ([guia](https://openlapwing.org/guides/aggregate-llm-apis-429-failover/)).
- **Apenas APIs oficiais — zero risco de banimento** — sem proxy de assinaturas de consumidor, sem polling em segundo plano e chaves isoladas no SQLite local (`~/.lapwing/gateway.db`, permissão `0600`).
- **Geração multimodal unificada (Imagem, Áudio, Música e Vídeo)** — proxy local para `/v1/embeddings`, `/v1/decisions` (`/v1beta/decisions`), `/v1/images/generations`, `/v1/audio/speech` (TTS), `/v1/audio/transcriptions` (STT), `/v1/audio/music` e tarefas assíncronas de vídeo (`/v1/videos`, `/v1/tasks/{id}`, `/v1/tasks/{id}/content` com cache local em `~/.lapwing/media/`), com pools `auto` e rotas de failover isoladas por modalidade (`Texto / Imagem / Áudio / Vídeo`). Suporta OpenAI, Google AI Studio / Vertex AI (Imagen, Gemini Image/TTS, Lyria 3, Veo), **`SeeAPI`** (chat + multimodal), **`fal.ai`**, **`kie.ai`** e **`Replicate`**.
- **Servidor MCP integrado e biblioteca MCP** — expõe `list_models`, `generate_image`, `generate_speech`, `transcribe_audio`, `generate_music`, `generate_video` e `get_media_task`, `create_embeddings`, `evaluate_decisions` em `http://127.0.0.1:8399/mcp` (e `lapwing mcp` via stdio). Na página **MCP**, ative `lapwing` ou adicione servidores por modelos oficiais, **MCP Registry oficial** ou colando JSON/TOML/`npx`/`uvx`/`claude mcp add`/`codex mcp add` (com pré-visualização ao vivo) numa matriz servidor × agente para 7 agentes.
- **Gerenciamento, Skill integrado `lapwing-multimodal` e instalação de Skills** — a página **Skills** fixa o Skill integrado **`lapwing-multimodal`**, detecta skills em 7 agentes (convivendo com o CC Switch), instala novos via **skills.sh**, **GitHub** ou **pasta local / `.zip`** em `~/.lapwing/skills/` (com atualização e desinstalação com backup) e ativa via links simbólicos sem duplicar espaço.

## Multimodal e MCP: início rápido

1. Adicione uma chave em **Providers** (OpenAI, Gemini/Vertex, `SeeAPI`, `fal.ai`, `kie.ai` ou `Replicate`, com busca oficial de modelos e atalhos).
2. Teste no **Playground** (`Image`, `Audio → TTS/STT/Music`, `Video`, `MCP`) ou filtre por modalidade em **Models**, **Routes** e **Logs**.
3. Em **MCP** / **Skills**, marque `lapwing` ou `lapwing-multimodal` para o seu agente (depois abra uma nova sessão) ou copie a configuração abaixo:

```json
{ "mcpServers": { "lapwing": { "type": "http", "url": "http://127.0.0.1:8399/mcp" } } }
```

*(Clientes stdio legados: `"command": "lapwing", "args": ["mcp", "--url", "http://127.0.0.1:8399/mcp"]`.)*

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
