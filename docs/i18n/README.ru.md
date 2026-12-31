<div align="center">

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="../../assets/brand/logo-dark.png" />
  <source media="(prefers-color-scheme: light)" srcset="../../assets/brand/logo-light.png" />
  <img src="../../assets/brand/logo-light.png" width="440" alt="OpenLapwing — One Gateway. Every Model. Your Keys." />
</picture>

### Локальный мультипротокольный AI-шлюз и агрегатор всех LLM API для кодинг-агентов

**Агрегируйте Google Vertex AI, AI Studio, Anthropic, OpenAI, DeepSeek, OpenRouter и локальный Ollama**<br>
и запускайте **Claude Code, Codex, OpenCode, Pi, Antigravity CLI, Hermes Agent и OpenClaw** с переводом протоколов без потерь и автопереключением при `429`.

[![Сайт](https://img.shields.io/badge/сайт-openlapwing.org%2Fru-0071e3)](https://openlapwing.org/ru/)
[![Релиз](https://img.shields.io/github/v/release/open-free-llm-api/openlapwing?color=165bf8&label=release)](https://github.com/open-free-llm-api/openlapwing/releases)
[![Скачивания](https://img.shields.io/github/downloads/open-free-llm-api/openlapwing/total?color=10b981&label=downloads)](https://github.com/open-free-llm-api/openlapwing/releases)
[![Лицензия](https://img.shields.io/badge/license-MIT-111111)](../../LICENSE)

[English](../../README.md) · [简体中文](../../README_ZH.md) · [繁體中文](README.zh-TW.md) · **Русский** · [Français](README.fr.md) · [Português](README.pt.md) · [Español](README.es.md) · [日本語](README.ja.md) · [Türkçe](README.tr.md) · [Deutsch](README.de.md) · [Nederlands](README.nl.md) · [Bahasa Indonesia](README.id.md) · [Suomi](README.fi.md)

</div>

---

## Основные сценарии использования

- **Кредиты Google GCP и Vertex AI в Claude Code и Codex** — поддержка API Key, Service Account JSON, `gcloud` ADC и Google AI Studio с сохранением Gemini `thoughtSignature` в многошаговых вызовах инструментов ([инструкция](https://openlapwing.org/guides/claude-code-vertex-ai/)).
- **OpenAI, Gemini, DeepSeek, OpenRouter и Ollama внутри Claude Code** — локальный перевод OpenAI Chat / Responses и Gemini Native в Anthropic Messages на `127.0.0.1:8399` без повреждения хуков и MCP ([инструкция](https://openlapwing.org/guides/claude-code-deepseek-openrouter/)).
- **Claude Sonnet / Opus и Gemini внутри OpenAI Codex CLI** — двусторонний мост `/v1/responses` и аккуратный патч `~/.codex/config.toml` с автоматическим бэкапом ([инструкция](https://openlapwing.org/guides/codex-cli-claude-gemini/)).
- **Агрегатор всех LLM API с failover при 429** — умный `auto`-пул, цепочки приоритета `P1 → P3` и закреплённый кэш промптов ([инструкция](https://openlapwing.org/guides/aggregate-llm-apis-429-failover/)).
- **Только официальные API — ноль риска бана** — OpenLapwing никогда не перехватывает потребительские OAuth-подписки и не запускает фоновый опрос провайдеров. Все ключи изолированы в локальном SQLite (`~/.lapwing/gateway.db`, права `0600`).
- **Мультимодальный прокси (изображения, аудио, музыка и видео)** — единые локальные эндпоинты `/v1/embeddings`, `/v1/decisions` (`/v1beta/decisions`), `/v1/images/generations`, `/v1/audio/speech` (TTS), `/v1/audio/transcriptions` (STT), `/v1/audio/music` и асинхронные видео-задачи (`/v1/videos`, `/v1/tasks/{id}`, `/v1/tasks/{id}/content` с локальным кэшем в `~/.lapwing/media/`), с отдельными `auto`-пулами и маршрутами failover по модальностям (`Текст / Фото / Аудио / Видео`). Поддерживаются OpenAI, Google AI Studio / Vertex AI (Imagen, Gemini Image/TTS, Lyria 3, Veo), **`SeeAPI`** (чат + мультимодальность), **`fal.ai`**, **`kie.ai`** и **`Replicate`**.
- **Встроенный MCP-сервер и библиотека MCP** — публикует `list_models`, `generate_image`, `generate_speech`, `transcribe_audio`, `generate_music`, `generate_video` и `get_media_task`, `create_embeddings`, `evaluate_decisions` на `http://127.0.0.1:8399/mcp` (плюс `lapwing mcp` для stdio). На странице **MCP** включайте `lapwing` или добавляйте серверы из официальных шаблонов, **официального MCP Registry** либо вставкой JSON/TOML/`npx`/`uvx`/`claude mcp add`/`codex mcp add` (с живым предпросмотром) в матрице для 7 агентов.
- **Управление, встроенный Skill `lapwing-multimodal` и установка Skills** — страница **Skills** закрепляет встроенный Skill **`lapwing-multimodal`**, находит существующие skills у 7 агентов (совместимо с CC Switch), устанавливает новые с **skills.sh**, из **GitHub** или **локальной папки / `.zip`** в `~/.lapwing/skills/` (с обновлением и удалением с бэкапом) и подключает через симлинки без дублирования на диске.

## Мультимодальность и MCP: быстрый старт

1. Добавьте ключ в **Providers** (OpenAI, Gemini/Vertex, `SeeAPI`, `fal.ai`, `kie.ai` или `Replicate` — с официальной загрузкой списка моделей и пресетами).
2. Проверьте работу в **Playground** (`Фото`, `Аудио → TTS/STT/Музыка`, `Видео`, `MCP`) или фильтруйте по модальности в **Models**, **Routes** и **Logs**.
3. На страницах **MCP** / **Skills** отметьте `lapwing` или `lapwing-multimodal` для своего агента (затем откройте новую сессию) либо скопируйте конфиг:

```json
{ "mcpServers": { "lapwing": { "type": "http", "url": "http://127.0.0.1:8399/mcp" } } }
```

*(Для устаревших stdio-клиентов: `"command": "lapwing", "args": ["mcp", "--url", "http://127.0.0.1:8399/mcp"]`.)*

## Быстрая установка

```powershell
# Windows PowerShell (настольное приложение + ярлык «Пуск»; $env:OPENLAPWING_CLI="1" для CLI)
irm https://openlapwing.org/install.ps1 | iex
```

```bash
# macOS (установка OpenLapwing.app и снятие карантина Gatekeeper) / Linux (.deb или zero-CGO CLI)
curl -fsSL https://openlapwing.org/install.sh | sh

# Только консольный сервер CLI (со встроенным Web UI http://127.0.0.1:8399)
curl -fsSL https://openlapwing.org/install.sh | sh -s -- --cli
```

Готовые сборки (`.exe`, `.dmg`, `.deb`, `.AppImage`, CLI) доступны на **[GitHub Releases](https://github.com/open-free-llm-api/openlapwing/releases/latest)** и на официальном сайте **[openlapwing.org/ru/](https://openlapwing.org/ru/)**. Для дистрибутивов Linux не на базе Debian (Fedora, Arch, openSUSE, glibc 2.35+) используйте `openlapwing-desktop-linux-x64.AppImage` (`chmod +x` и запуск; GTK 3 и WebKitGTK 4.1 встроены).

## Поддерживаемые агенты (7) и провайдеры (8)

- **Агенты**: Claude Code, Codex, OpenCode, Pi, Antigravity CLI (`agy`), Hermes Agent, OpenClaw.
- **Провайдеры**: Google Cloud Vertex AI, Google AI Studio, Anthropic Messages, OpenAI Responses (`/v1/responses`), OpenAI Compatible (OpenRouter, DeepSeek, NVIDIA NIM, Groq, Ollama, LM Studio), **fal.ai**, **kie.ai**, **Replicate**.

Полная документация: **[English README](../../README.md)** · **[Installation Guide](../install.md)** · **[CLI Guide](../cli-guide.md)** · **[Usage Guide](../usage.md)**
