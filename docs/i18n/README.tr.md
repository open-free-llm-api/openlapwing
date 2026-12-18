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

[English](../../README.md) · [简体中文](../../README_ZH.md) · [Русский](README.ru.md) · [Français](README.fr.md) · [Português](README.pt.md) · [Español](README.es.md) · [日本語](README.ja.md) · **Türkçe**

</div>

---

## Temel kullanım senaryoları

- **Claude Code ve Codex içinde Google GCP kredileri ve Vertex AI** — API Key, Service Account JSON, `gcloud` ADC ve Google AI Studio desteği; çok turlu araç çağrılarında Gemini `thoughtSignature` değerini korur ([rehber](https://openlapwing.org/guides/claude-code-vertex-ai/)).
- **Claude Code içinde OpenAI, Gemini, DeepSeek, OpenRouter ve Ollama** — `127.0.0.1:8399` üzerinde yerel Anthropic Messages çevirisi; hooks ve MCP yapılandırmalarını bozmaz ([rehber](https://openlapwing.org/guides/claude-code-deepseek-openrouter/)).
- **OpenAI Codex CLI içinde Claude Sonnet / Opus ve Gemini** — çift yönlü `/v1/responses` köprüsü ve `~/.codex/config.toml` için otomatik yedeklemeli güvenli yama ([rehber](https://openlapwing.org/guides/codex-cli-claude-gemini/)).
- **Tüm LLM API'lerini 429 failover ile tek havuzda birleştirin** — akıllı `auto` havuzu, `P1 → P3` öncelik zincirleri ve oturuma sabitli prompt önbelleği ([rehber](https://openlapwing.org/guides/aggregate-llm-apis-429-failover/)).
- **Yalnızca resmî API'ler — sıfır ban riski** — tüketici abonelik OAuth yönlendirmesi veya arka planda sağlık yoklaması yapmaz; tüm anahtarlar yerel SQLite (`~/.lapwing/gateway.db`, `0600` izinleri) içinde saklanır.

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
