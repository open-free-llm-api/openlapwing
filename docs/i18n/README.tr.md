<div align="center">

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="../../assets/brand/logo-dark.png" />
  <source media="(prefers-color-scheme: light)" srcset="../../assets/brand/logo-light.png" />
  <img src="../../assets/brand/logo-light.png" width="440" alt="OpenLapwing — One Gateway. Every Model. Your Keys." />
</picture>

### Tüm LLM API'leriniz için yerel çoklu protokol AI ağ geçidi

**Google Vertex AI, AI Studio, Anthropic, OpenAI, DeepSeek, OpenRouter ve yerel Ollama'yı birleştirir;**<br>
**Claude Code, Codex, OpenCode, Pi, Antigravity CLI, Hermes Agent ve OpenClaw** araçlarını protokol kaybı olmadan ve `429` otomatik geçişiyle (failover) çalıştırır.

[![Resmî Site](https://img.shields.io/badge/site-openlapwing.org%2Ftr-0071e3)](https://openlapwing.org/tr/)
[![Release](https://img.shields.io/github/v/release/open-free-llm-api/openlapwing?color=165bf8&label=release)](https://github.com/open-free-llm-api/openlapwing/releases)
[![Downloads](https://img.shields.io/github/downloads/open-free-llm-api/openlapwing/total?color=10b981&label=downloads)](https://github.com/open-free-llm-api/openlapwing/releases)
[![License](https://img.shields.io/badge/license-MIT-111111)](../../LICENSE)

[English](../../README.md) · [简体中文](../../README_ZH.md) · [繁體中文](README.zh-TW.md) · [Русский](README.ru.md) · [Français](README.fr.md) · [Português](README.pt.md) · [Español](README.es.md) · [日本語](README.ja.md) · **Türkçe** · [Deutsch](README.de.md) · [Nederlands](README.nl.md) · [Bahasa Indonesia](README.id.md) · [Suomi](README.fi.md)

</div>

---

## Temel kullanım senaryoları

- **Claude Code ve Codex içinde Google GCP kredileri ve Vertex AI** — API Key, Service Account JSON, `gcloud` ADC ve Google AI Studio desteği; çok turlu araç çağrılarında Gemini `thoughtSignature` değerini korur ([rehber](https://openlapwing.org/guides/claude-code-vertex-ai/)).
- **Claude Code içinde OpenAI, Gemini, DeepSeek, OpenRouter ve Ollama** — `127.0.0.1:8399` üzerinde yerel Anthropic Messages çevirisi; hooks ve MCP yapılandırmalarını bozmaz ([rehber](https://openlapwing.org/guides/claude-code-deepseek-openrouter/)).
- **OpenAI Codex CLI içinde Claude Sonnet / Opus ve Gemini** — çift yönlü `/v1/responses` köprüsü ve `~/.codex/config.toml` için otomatik yedeklemeli güvenli yama ([rehber](https://openlapwing.org/guides/codex-cli-claude-gemini/)).
- **Tüm LLM API'lerini 429 failover ile tek havuzda birleştirin** — akıllı `auto` havuzu, `P1 → P3` öncelik zincirleri ve oturuma sabitli prompt önbelleği ([rehber](https://openlapwing.org/guides/aggregate-llm-apis-429-failover/)).
- **Yalnızca resmî API'ler — sıfır ban riski** — tüketici abonelik OAuth yönlendirmesi veya arka planda sağlık yoklaması yapmaz; tüm anahtarlar yerel SQLite (`~/.lapwing/gateway.db`, `0600` izinleri) içinde saklanır.
- **Birleşik çok modlu proxy (Görsel, Ses, Müzik ve Video)** — `/v1/embeddings`, `/v1/decisions` (`/v1beta/decisions`), `/v1/images/generations`, `/v1/audio/speech` (TTS), `/v1/audio/transcriptions` (STT), `/v1/audio/music` ve asenkron video görevleri (`/v1/videos`, `/v1/tasks/{id}`, `/v1/tasks/{id}/content`, `~/.lapwing/media/` yerel önbelleği) için tek yerel ağ geçidi; modaliteye göre ayrılmış `auto` havuzları ve failover rotaları (`Metin / Görsel / Ses / Video`). OpenAI, Google AI Studio / Vertex AI (Imagen, Gemini Image/TTS, Lyria 3, Veo), **`SeeAPI`** (sohbet + çok modlu), **`fal.ai`**, **`kie.ai`** ve **`Replicate`** desteklenir.
- **Yerleşik MCP sunucusu ve MCP kitaplığı** — `http://127.0.0.1:8399/mcp` üzerinden `list_models`, `generate_image`, `generate_speech`, `transcribe_audio`, `generate_music`, `generate_video` ve `get_media_task`, `create_embeddings`, `evaluate_decisions` araçlarını sunar (`lapwing mcp` stdio köprüsü dahil). **MCP** sayfasında `lapwing`'i açabilir veya resmi şablonlardan, **resmi MCP Registry** aramasından ya da canlı önizlemeli JSON/TOML/`npx`/`uvx`/`claude mcp add`/`codex mcp add` yapıştırarak kendi sunucularınızı 7 ajanlık matriste yönetebilirsiniz.
- **Skills yönetimi, yerleşik `lapwing-multimodal` Skill ve kurulum** — **Skills** sayfası yerleşik **`lapwing-multimodal`** Skill'ini sabitler, 7 ajandaki mevcut skill'leri algılar (CC Switch ile uyumlu), **skills.sh**, **GitHub depoları** veya **yerel klasör / `.zip`** üzerinden `~/.lapwing/skills/` içine yeni skill kurar (güncelleme ve yedekli kaldırma dahil) ve sembolik bağlantılarla disk kopyası olmadan etkinleştirir.

## Çok modlu üretim ve MCP: hızlı başlangıç

1. **Providers** bölümünden OpenAI, Gemini/Vertex, `SeeAPI`, `fal.ai`, `kie.ai` veya `Replicate` anahtarı ekleyin (resmi model listesi çekme ve hazır kısayollarla).
2. **Playground** (`Görsel`, `Ses → TTS/STT/Müzik`, `Video`, `MCP`) sekmesinde test edin veya **Models**, **Routes** ve **Logs** ekranlarında modaliteye göre filtreleyin.
3. **MCP** / **Skills** sayfasında kullandığınız ajan için `lapwing` veya `lapwing-multimodal` kutusunu işaretleyin (ardından yeni bir oturum başlatın) ya da aşağıdaki yapılandırmayı kopyalayın:

```json
{ "mcpServers": { "lapwing": { "type": "http", "url": "http://127.0.0.1:8399/mcp" } } }
```

*(Eski stdio istemcileri için: `"command": "lapwing", "args": ["mcp", "--url", "http://127.0.0.1:8399/mcp"]`.)*

## Hızlı kurulum

```bash
# macOS (OpenLapwing.app kurulumu ve Gatekeeper karantina temizliği) / Linux (.deb, .AppImage veya zero-CGO CLI)
curl -fsSL https://openlapwing.org/install.sh | sh

# Yalnızca başlıksız CLI (http://127.0.0.1:8399 üzerinde gömülü Web arayüzüyle)
curl -fsSL https://openlapwing.org/install.sh | sh -s -- --cli
```

```powershell
# Windows PowerShell (OpenLapwing.exe + Başlat menüsü kısayolu; CLI için $env:OPENLAPWING_CLI="1")
irm https://openlapwing.org/install.ps1 | iex
```

Doğrudan indirmeler (`.exe`, `.dmg`, `.deb`, `.AppImage`, CLI) **[GitHub Releases](https://github.com/open-free-llm-api/openlapwing/releases/latest)** sayfasında ve resmî sitede (**[openlapwing.org/tr/](https://openlapwing.org/tr/)**) mevcuttur. Debian dışı Linux dağıtımlarında (Fedora, Arch, openSUSE, glibc 2.35+) GTK 3 ve WebKitGTK 4.1 içeren `openlapwing-desktop-linux-x64.AppImage` dosyasını (`chmod +x` verip çalıştırarak) doğrudan kullanabilirsiniz.

Ayrıntılı belgeler: **[English README](../../README.md)** · **[Installation Guide](../install.md)** · **[CLI Guide](../cli-guide.md)** · **[Usage Guide](../usage.md)**
