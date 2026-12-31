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

[English](../../README.md) · [简体中文](../../README_ZH.md) · [繁體中文](README.zh-TW.md) · [Русский](README.ru.md) · [Français](README.fr.md) · [Português](README.pt.md) · [Español](README.es.md) · **日本語** · [Türkçe](README.tr.md) · [Deutsch](README.de.md) · [Nederlands](README.nl.md) · [Bahasa Indonesia](README.id.md) · [Suomi](README.fi.md)

</div>

---

## 主な活用シーン

- **Google GCP クレジット＆Vertex AI を Claude Code / Codex で利用** — API Key・Service Account JSON・`gcloud` ADC・Google AI Studio に対応し、マルチターンの `thoughtSignature` を保持します（[ガイド](https://openlapwing.org/guides/claude-code-vertex-ai/)）。
- **Claude Code から OpenAI・Gemini・DeepSeek・OpenRouter・Ollama を使う** — `127.0.0.1:8399` 上で Anthropic Messages へリアルタイム変換し、Hooks や MCP 設定を保護します（[ガイド](https://openlapwing.org/guides/claude-code-deepseek-openrouter/)）。
- **OpenAI Codex CLI の中で Claude / Gemini を動かす** — `/v1/responses` 双方向変換と `~/.codex/config.toml` の安全な自動バックアップ付きパッチ（[ガイド](https://openlapwing.org/guides/codex-cli-claude-gemini/)）。
- **全 LLM API を 1 プールに集約＆429 自動回避** — スマート `auto` プール、`P1 → P3` 優先チェーン、セッション固定プロンプトキャッシュ（[ガイド](https://openlapwing.org/guides/aggregate-llm-apis-429-failover/)）。
- **公式 API 専用で BAN リスクゼロ** — 個人サブスク OAuth 転用やバックグラウンド監視を行わず、API キーはローカル SQLite（`~/.lapwing/gateway.db`・権限 `0600`）に隔離保管。
- **マルチモーダル生成の統合プロキシ（画像・音声・音楽・動画）** — `/v1/embeddings`, `/v1/decisions` (`/v1beta/decisions`), `/v1/images/generations`・`/v1/audio/speech`（TTS）・`/v1/audio/transcriptions`（STT）・`/v1/audio/music`・非同期動画タスク（`/v1/videos` / `/v1/tasks/{id}` / `/v1/tasks/{id}/content`、`~/.lapwing/media/` へ自動キャッシュ）を単一ゲートウェイで中継し、モダリティ別の `auto` プールとフェイルオーバールート（テキスト・画像・音声・動画）を分離管理。OpenAI・Google AI Studio / Vertex AI（Imagen / Gemini Image & TTS / Lyria 3 / Veo）に加え、**`SeeAPI`**（チャット＋マルチモーダル）・**`fal.ai`**・**`kie.ai`**・**`Replicate`** に対応。
- **内蔵 MCP サーバー & MCP ライブラリ** — `http://127.0.0.1:8399/mcp` で `list_models` / `generate_image` / `generate_speech` / `transcribe_audio` / `generate_music` / `generate_video` / `get_media_task`, `create_embeddings`, `evaluate_decisions` を公開（`lapwing mcp` stdio 同梱）。**MCP** ページでは公式テンプレート、**公式 MCP Registry 検索**、またはライブプレビュー付きの JSON / TOML / `npx` / `uvx` / `claude mcp add` / `codex mcp add` 貼り付けで登録し、7 Agent のマトリクスで切り替えられます。
- **Skills 管理・内蔵 `lapwing-multimodal` Skill & インストーラー** — **Skills** ページに内蔵 **`lapwing-multimodal`** Skill を固定表示し、7 Agent の既存 skills（CC Switch とも共存）を自動検出。**skills.sh 検索**・**GitHub リポジトリ**・**ローカルフォルダ / `.zip`** から `~/.lapwing/skills/` へ 1 部インストール（更新・バックアップ付きアンインストール対応）、シンボリックリンクで省容量に有効化できます。

## マルチモーダル & MCP クイックスタート

1. **Providers** で OpenAI / Gemini / Vertex / `SeeAPI` / `fal.ai` / `kie.ai` / `Replicate` のキーを追加します（公式モデル一覧取得・人気モデル一括入力付き）。
2. **Playground**（`画像` / `音声 → TTS・STT・音楽` / `動画` / `MCP`）で動作確認、**Models**・**Routes**・**Logs** でもモダリティ別に管理可能です。
3. **MCP** / **Skills** ページで使う Agent の `lapwing` または `lapwing-multimodal` にチェックするか（その後、新しいセッションを開始）、以下の設定をコピーします：

```json
{ "mcpServers": { "lapwing": { "type": "http", "url": "http://127.0.0.1:8399/mcp" } } }
```

*（旧 stdio クライアント向け：`"command": "lapwing", "args": ["mcp", "--url", "http://127.0.0.1:8399/mcp"]`）*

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
