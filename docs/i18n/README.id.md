<div align="center">

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="../../assets/brand/logo-dark.png" />
  <source media="(prefers-color-scheme: light)" srcset="../../assets/brand/logo-light.png" />
  <img src="../../assets/brand/logo-light.png" width="440" alt="OpenLapwing — One Gateway. Every Model. Your Keys." />
</picture>

### Gateway AI multiprotokol lokal untuk semua API LLM Anda

**Menyatukan Google Vertex AI, AI Studio, Anthropic, OpenAI, DeepSeek, OpenRouter, dan Ollama lokal;**<br>
menjalankan **Claude Code, Codex, OpenCode, Pi, Antigravity CLI, Hermes Agent, dan OpenClaw** tanpa kehilangan protokol dan dengan failover otomatis `429`.

[![Situs Resmi](https://img.shields.io/badge/site-openlapwing.org%2Fid-0071e3)](https://openlapwing.org/id/)
[![Release](https://img.shields.io/github/v/release/open-free-llm-api/openlapwing?color=165bf8&label=release)](https://github.com/open-free-llm-api/openlapwing/releases)
[![Downloads](https://img.shields.io/github/downloads/open-free-llm-api/openlapwing/total?color=10b981&label=downloads)](https://github.com/open-free-llm-api/openlapwing/releases)
[![License](https://img.shields.io/badge/license-MIT-111111)](../../LICENSE)

[English](../../README.md) · [简体中文](../../README_ZH.md) · [繁體中文](README.zh-TW.md) · [Русский](README.ru.md) · [Français](README.fr.md) · [Português](README.pt.md) · [Español](README.es.md) · [日本語](README.ja.md) · [Türkçe](README.tr.md) · [Deutsch](README.de.md) · [Nederlands](README.nl.md) · **Bahasa Indonesia** · [Suomi](README.fi.md)

</div>

---

## Skenario penggunaan utama

- **Kredit Google GCP dan Vertex AI di Claude Code & Codex** — mendukung API Key, Service Account JSON, `gcloud` ADC, dan Google AI Studio; mempertahankan `thoughtSignature` Gemini pada tool calling multi-turn ([panduan](https://openlapwing.org/guides/claude-code-vertex-ai/)).
- **OpenAI, Gemini, DeepSeek, OpenRouter, dan Ollama di Claude Code** — translasi lokal Anthropic Messages di `127.0.0.1:8399` tanpa merusak hooks maupun konfigurasi MCP ([panduan](https://openlapwing.org/guides/claude-code-deepseek-openrouter/)).
- **Claude Sonnet / Opus dan Gemini di OpenAI Codex CLI** — jembatan dua arah `/v1/responses` dengan patching aman pada `~/.codex/config.toml` beserta backup otomatis ([panduan](https://openlapwing.org/guides/codex-cli-claude-gemini/)).
- **Gabungkan semua API LLM dalam satu pool dengan failover 429** — pool `auto` cerdas, rantai prioritas `P1 → P3`, dan prompt cache yang menempel pada sesi ([panduan](https://openlapwing.org/guides/aggregate-llm-apis-429-failover/)).
- **Hanya API resmi — nol risiko ban** — tanpa pembajakan OAuth langganan konsumen atau polling kesehatan di latar belakang; seluruh kunci disimpan di SQLite lokal (`~/.lapwing/gateway.db`, izin `0600`).
- **Proxy multimodal terpadu (Gambar, Audio, Musik, dan Video)** — satu gateway lokal untuk `/v1/embeddings`, `/v1/decisions` (`/v1beta/decisions`), `/v1/images/generations`, `/v1/audio/speech` (TTS), `/v1/audio/transcriptions` (STT), `/v1/audio/music`, serta tugas video asinkron (`/v1/videos`, `/v1/tasks/{id}`, `/v1/tasks/{id}/content`, cache lokal `~/.lapwing/media/`); dilengkapi pool `auto` dan rute failover yang dipisahkan per modalitas (`Teks / Gambar / Audio / Video`). Mendukung OpenAI, Google AI Studio / Vertex AI (Imagen, Gemini Image/TTS, Lyria 3, Veo), **`SeeAPI`** (chat + multimodal), **`fal.ai`**, **`kie.ai`**, dan **`Replicate`**.
- **Server MCP bawaan & pustaka MCP** — menyediakan tool `list_models`, `generate_image`, `generate_speech`, `transcribe_audio`, `generate_music`, `generate_video`, dan `get_media_task`, `create_embeddings`, `evaluate_decisions` melalui `http://127.0.0.1:8399/mcp` (termasuk jembatan stdio `lapwing mcp`). Di halaman **MCP**, Anda dapat mengaktifkan `lapwing` atau mengelola server sendiri di matriks 7 agen melalui template resmi, pencarian **MCP Registry resmi**, atau menempelkan JSON/TOML/`npx`/`uvx`/`claude mcp add`/`codex mcp add` dengan pratinjau langsung.
- **Manajemen Skills, Skill bawaan `lapwing-multimodal` & instalasi** — halaman **Skills** menyematkan Skill bawaan **`lapwing-multimodal`**, mendeteksi skill yang sudah ada di 7 agen (kompatibel dengan CC Switch), memasang skill baru ke `~/.lapwing/skills/` dari **skills.sh**, **repositori GitHub**, atau **folder lokal / `.zip`** (termasuk pembaruan dan pencopotan dengan backup), lalu mengaktifkannya melalui symlink tanpa duplikasi file di disk.

## Generasi multimodal & MCP: mulai cepat

1. Di bagian **Providers**, tambahkan API key OpenAI, Gemini/Vertex, `SeeAPI`, `fal.ai`, `kie.ai`, atau `Replicate` (dengan pengambilan daftar model resmi dan pintasan preset).
2. Uji langsung di tab **Playground** (`Gambar`, `Audio → TTS/STT/Musik`, `Video`, `MCP`) atau filter berdasarkan modalitas di halaman **Models**, **Routes**, dan **Logs**.
3. Di halaman **MCP** / **Skills**, aktifkan `lapwing` atau `lapwing-multimodal` untuk agen yang Anda gunakan (lalu mulai sesi baru), atau salin konfigurasi berikut:

```json
{ "mcpServers": { "lapwing": { "type": "http", "url": "http://127.0.0.1:8399/mcp" } } }
```

*(Untuk klien stdio lama: `"command": "lapwing", "args": ["mcp", "--url", "http://127.0.0.1:8399/mcp"]`.)*

## Instalasi cepat

```bash
# macOS (memasang OpenLapwing.app dan membersihkan karantina Gatekeeper) / Linux (.deb, .AppImage, atau CLI zero-CGO)
curl -fsSL https://openlapwing.org/install.sh | sh

# Khusus CLI headless (dengan antarmuka Web tersemat di http://127.0.0.1:8399)
curl -fsSL https://openlapwing.org/install.sh | sh -s -- --cli
```

```powershell
# Windows PowerShell (OpenLapwing.exe + pintasan menu Start; untuk CLI gunakan $env:OPENLAPWING_CLI="1")
irm https://openlapwing.org/install.ps1 | iex
```

Unduhan langsung (`.exe`, `.dmg`, `.deb`, `.AppImage`, CLI) tersedia di **[GitHub Releases](https://github.com/open-free-llm-api/openlapwing/releases/latest)** dan situs resmi (**[openlapwing.org/id/](https://openlapwing.org/id/)**). Di distro Linux non-Debian (Fedora, Arch, openSUSE, glibc 2.35+), Anda dapat langsung menjalankan `openlapwing-desktop-linux-x64.AppImage` yang sudah menyertakan GTK 3 dan WebKitGTK 4.1 (cukup berikan `chmod +x` lalu jalankan).

Dokumentasi lengkap: **[English README](../../README.md)** · **[Installation Guide](../install.md)** · **[CLI Guide](../cli-guide.md)** · **[Usage Guide](../usage.md)**
