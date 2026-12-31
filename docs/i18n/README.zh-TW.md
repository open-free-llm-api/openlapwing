<div align="center">

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="../../assets/brand/logo-dark.png" />
  <source media="(prefers-color-scheme: light)" srcset="../../assets/brand/logo-light.png" />
  <img src="../../assets/brand/logo-light.png" width="440" alt="OpenLapwing — One Gateway. Every Model. Your Keys." />
</picture>

### 為所有 LLM API 打造的本機多協定 AI 閘道

**整合 Google Vertex AI、AI Studio、Anthropic、OpenAI、DeepSeek、OpenRouter 與本機 Ollama，**<br>
無損跨協定轉換並支援 `429` 自動容錯轉移（failover），統一驅動 **Claude Code、Codex、OpenCode、Pi、Antigravity CLI、Hermes Agent 與 OpenClaw**。

[![官方網站](https://img.shields.io/badge/site-openlapwing.org%2Fzh--tw-0071e3)](https://openlapwing.org/zh-tw/)
[![Release](https://img.shields.io/github/v/release/open-free-llm-api/openlapwing?color=165bf8&label=release)](https://github.com/open-free-llm-api/openlapwing/releases)
[![Downloads](https://img.shields.io/github/downloads/open-free-llm-api/openlapwing/total?color=10b981&label=downloads)](https://github.com/open-free-llm-api/openlapwing/releases)
[![License](https://img.shields.io/badge/license-MIT-111111)](../../LICENSE)

[English](../../README.md) · [简体中文](../../README_ZH.md) · **繁體中文** · [Русский](README.ru.md) · [Français](README.fr.md) · [Português](README.pt.md) · [Español](README.es.md) · [日本語](README.ja.md) · [Türkçe](README.tr.md) · [Deutsch](README.de.md) · [Nederlands](README.nl.md) · [Bahasa Indonesia](README.id.md) · [Suomi](README.fi.md)

</div>

---

## 核心使用情境

- **在 Claude Code 與 Codex 中使用 Google GCP 抵免額與 Vertex AI** — 支援 API Key、Service Account JSON、`gcloud` ADC 與 Google AI Studio；多輪工具呼叫完整保留 Gemini `thoughtSignature`（[指南](https://openlapwing.org/guides/claude-code-vertex-ai/)）。
- **在 Claude Code 中使用 OpenAI、Gemini、DeepSeek、OpenRouter 與 Ollama** — 於 `127.0.0.1:8399` 本機即時轉譯為 Anthropic Messages，完整保留 hooks 與 MCP 設定（[指南](https://openlapwing.org/guides/claude-code-deepseek-openrouter/)）。
- **在 OpenAI Codex CLI 中使用 Claude Sonnet / Opus 與 Gemini** — 提供雙向 `/v1/responses` 橋接，並以自動備份方式安全修補 `~/.codex/config.toml`（[指南](https://openlapwing.org/guides/codex-cli-claude-gemini/)）。
- **整合所有 LLM API 並支援 429 容錯轉移（failover）** — 內建智慧 `auto` 池、`P1 → P3` 優先權路由鏈與工作階段黏性 Prompt 快取（[指南](https://openlapwing.org/guides/aggregate-llm-apis-429-failover/)）。
- **僅限官方 API — 零停權風險** — 絕不反向代理個人消費訂閱 OAuth，也不在背景定時輪詢健康檢查；所有金鑰皆存放於本機 SQLite（`~/.lapwing/gateway.db`，權限 `0600`）。
- **統一多模態代理（圖片、音訊、音樂與影片）** — 單一本機閘道涵蓋 `/v1/embeddings`, `/v1/decisions` (`/v1beta/decisions`), `/v1/images/generations`、`/v1/audio/speech`（TTS）、`/v1/audio/transcriptions`（STT）、`/v1/audio/music` 與非同步影片任務（`/v1/videos`、`/v1/tasks/{id}`、`/v1/tasks/{id}/content` 與 `~/.lapwing/media/` 本機快取），並依模態區分獨立的 `auto` 池與容錯轉移路由（`文字 / 圖片 / 音訊 / 影片`）。支援 OpenAI、Google AI Studio / Vertex AI（Imagen、Gemini Image/TTS、Lyria 3、Veo）、**`SeeAPI`**（對話 + 多模態）、**`fal.ai`**、**`kie.ai`** 與 **`Replicate`**。
- **內建 MCP 伺服器與 MCP 工具庫** — 透過 `http://127.0.0.1:8399/mcp` 提供 `list_models`、`generate_image`、`generate_speech`、`transcribe_audio`、`generate_music`、`generate_video` 與 `get_media_task`, `create_embeddings`, `evaluate_decisions` 工具（含 `lapwing mcp` stdio 橋接）。你可在 **MCP** 頁面開啟 `lapwing`，或透過官方範本、**官方 MCP Registry** 搜尋，以及貼上 JSON / TOML / `npx` / `uvx` / `claude mcp add` / `codex mcp add`（附即時預覽），在 7 個 Agent 的矩陣中統一管理。
- **Skills 管理、內建 `lapwing-multimodal` Skill 與安裝** — **Skills** 頁面置頂內建 **`lapwing-multimodal`** Skill、自動偵測 7 個 Agent 現有的 skills（與 CC Switch 相容），並支援從 **skills.sh**、**GitHub 儲存庫** 或 **本機資料夾 / `.zip`** 安裝至 `~/.lapwing/skills/`（含更新與備份後移除），再以符號連結啟用而不重複佔用磁碟空間。

## 多模態生成與 MCP：快速上手

1. 在 **供應商（Providers）** 新增 OpenAI、Gemini/Vertex、`SeeAPI`、`fal.ai`、`kie.ai` 或 `Replicate` 金鑰（支援取得官方模型清單與常用預設範本）。
2. 在 **測試台（Playground）**（`圖片`、`音訊 → TTS/STT/音樂`、`影片`、`MCP`）進行測試，或在 **模型清單**、**路由管理** 與 **用量統計** 中依模態篩選。
3. 在 **MCP 伺服器** / **Skills** 頁面為你使用的 Agent 勾選 `lapwing` 或 `lapwing-multimodal`（接著開啟新工作階段），或直接複製以下設定：

```json
{ "mcpServers": { "lapwing": { "type": "http", "url": "http://127.0.0.1:8399/mcp" } } }
```

*(舊版 stdio 用戶端可使用：`"command": "lapwing", "args": ["mcp", "--url", "http://127.0.0.1:8399/mcp"]`。)*

## 快速安裝

```bash
# macOS（安裝 OpenLapwing.app 並移除 Gatekeeper 隔離屬性）/ Linux（.deb、.AppImage 或零 CGO CLI）
curl -fsSL https://openlapwing.org/install.sh | sh

# 僅安裝無頭 CLI（內建 http://127.0.0.1:8399 Web 介面）
curl -fsSL https://openlapwing.org/install.sh | sh -s -- --cli
```

```powershell
# Windows PowerShell（OpenLapwing.exe + 開始功能表捷徑；安裝 CLI 請設定 $env:OPENLAPWING_CLI="1"）
irm https://openlapwing.org/install.ps1 | iex
```

直接下載（`.exe`、`.dmg`、`.deb`、`.AppImage`、CLI）請前往 **[GitHub Releases](https://github.com/open-free-llm-api/openlapwing/releases/latest)** 與官方網站（**[openlapwing.org/zh-tw/](https://openlapwing.org/zh-tw/)**）。非 Debian 系 Linux 發行版（Fedora、Arch、openSUSE，glibc 2.35+）可直接賦予執行權限（`chmod +x`）並執行內含 GTK 3 與 WebKitGTK 4.1 的 `openlapwing-desktop-linux-x64.AppImage`。

詳細文件：**[English README](../../README.md)** · **[Installation Guide](../install.md)** · **[CLI Guide](../cli-guide.md)** · **[Usage Guide](../usage.md)**
