<div align="center">

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="../../assets/brand/logo-dark.png" />
  <source media="(prefers-color-scheme: light)" srcset="../../assets/brand/logo-light.png" />
  <img src="../../assets/brand/logo-light.png" width="440" alt="OpenLapwing — One Gateway. Every Model. Your Keys." />
</picture>

### すべての LLM API をローカル集約するマルチプロトコル AI ゲートウェイ

**Google Vertex AI・AI Studio・Anthropic・OpenAI・DeepSeek・OpenRouter・ローカル Ollama を統合し**<br>
**Claude Code・Codex・OpenCode・Pi・Antigravity CLI・Hermes Agent・OpenClaw** をプロトコル劣化ゼロ＆`429` 自動フェイルオーバーで動かします。

[![公式サイト](https://img.shields.io/badge/公式サイト-openlapwing.org%2Fja-0071e3)](https://openlapwing.org/ja/)
[![Release](https://img.shields.io/github/v/release/open-free-llm-api/openlapwing?color=165bf8&label=release)](https://github.com/open-free-llm-api/openlapwing/releases)
[![Downloads](https://img.shields.io/github/downloads/open-free-llm-api/openlapwing/total?color=10b981&label=downloads)](https://github.com/open-free-llm-api/openlapwing/releases)
[![License](https://img.shields.io/badge/license-MIT-111111)](../../LICENSE)

[English](../../README.md) · [简体中文](../../README_ZH.md) · [Русский](README.ru.md) · [Français](README.fr.md) · [Português](README.pt.md) · [Español](README.es.md) · **日本語** · [Türkçe](README.tr.md)

</div>

---

## 主な活用シーン

- **Google GCP クレジット＆Vertex AI を Claude Code / Codex で利用** — API Key・Service Account JSON・`gcloud` ADC・Google AI Studio に対応し、マルチターンの `thoughtSignature` を保持します（[ガイド](https://openlapwing.org/guides/claude-code-vertex-ai/)）。
- **Claude Code から OpenAI・Gemini・DeepSeek・OpenRouter・Ollama を使う** — `127.0.0.1:8399` 上で Anthropic Messages へリアルタイム変換し、Hooks や MCP 設定を保護します（[ガイド](https://openlapwing.org/guides/claude-code-deepseek-openrouter/)）。
- **OpenAI Codex CLI の中で Claude / Gemini を動かす** — `/v1/responses` 双方向変換と `~/.codex/config.toml` の安全な自動バックアップ付きパッチ（[ガイド](https://openlapwing.org/guides/codex-cli-claude-gemini/)）。
- **全 LLM API を 1 プールに集約＆429 自動回避** — スマート `auto` プール、`P1 → P3` 優先チェーン、セッション固定プロンプトキャッシュ（[ガイド](https://openlapwing.org/guides/aggregate-llm-apis-429-failover/)）。
- **公式 API 専用で BAN リスクゼロ** — 個人サブスク OAuth 転用やバックグラウンド監視を行わず、API キーはローカル SQLite（`~/.lapwing/gateway.db`・権限 `0600`）に隔離保管。

## クイックインストール

```bash
# macOS（OpenLapwing.app 配置＆Gatekeeper 解除）/ Linux（.deb または zero-CGO CLI）
curl -fsSL https://openlapwing.org/install.sh | sh

# ヘッドレス CLI 単体（Web UI http://127.0.0.1:8399 内蔵）
curl -fsSL https://openlapwing.org/install.sh | sh -s -- --cli
```

```powershell
# Windows PowerShell（OpenLapwing.exe 導入＆スタートメニュー登録；$env:OPENLAPWING_CLI="1" で CLI）
irm https://openlapwing.org/install.ps1 | iex
```

バイナリ直接ダウンロード（`.exe` / `.dmg` / `.deb` / `.AppImage` / CLI）は **[GitHub Releases](https://github.com/open-free-llm-api/openlapwing/releases/latest)**、公式サイトは **[openlapwing.org/ja/](https://openlapwing.org/ja/)** をご覧ください。Debian 系以外の Linux（Fedora / Arch / openSUSE、glibc 2.35+）では GTK 3 と WebKitGTK 4.1 を内蔵した `openlapwing-desktop-linux-x64.AppImage`（`chmod +x` してそのまま実行可能）をご利用ください。

詳細ドキュメント：**[English README](../../README.md)** · **[Installation Guide](../install.md)** · **[CLI Guide](../cli-guide.md)** · **[Usage Guide](../usage.md)**
