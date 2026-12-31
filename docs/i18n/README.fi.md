<div align="center">

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="../../assets/brand/logo-dark.png" />
  <source media="(prefers-color-scheme: light)" srcset="../../assets/brand/logo-light.png" />
  <img src="../../assets/brand/logo-light.png" width="440" alt="OpenLapwing — One Gateway. Every Model. Your Keys." />
</picture>

### Paikallinen moniprotokollainen tekoäly-yhdyskäytävä kaikille LLM-rajapinnoillesi

**Yhdistää Google Vertex AI:n, AI Studion, Anthropicin, OpenAI:n, DeepSeekin, OpenRouterin ja paikallisen Ollaman;**<br>
**ajaa Claude Code-, Codex-, OpenCode-, Pi-, Antigravity CLI-, Hermes Agent- ja OpenClaw**-työkaluja ilman protokollahävikkiä ja automaattisella `429`-vaihdolla (failover).

[![Virallinen sivusto](https://img.shields.io/badge/site-openlapwing.org%2Ffi-0071e3)](https://openlapwing.org/fi/)
[![Release](https://img.shields.io/github/v/release/open-free-llm-api/openlapwing?color=165bf8&label=release)](https://github.com/open-free-llm-api/openlapwing/releases)
[![Downloads](https://img.shields.io/github/downloads/open-free-llm-api/openlapwing/total?color=10b981&label=downloads)](https://github.com/open-free-llm-api/openlapwing/releases)
[![License](https://img.shields.io/badge/license-MIT-111111)](../../LICENSE)

[English](../../README.md) · [简体中文](../../README_ZH.md) · [繁體中文](README.zh-TW.md) · [Русский](README.ru.md) · [Français](README.fr.md) · [Português](README.pt.md) · [Español](README.es.md) · [日本語](README.ja.md) · [Türkçe](README.tr.md) · [Deutsch](README.de.md) · [Nederlands](README.nl.md) · [Bahasa Indonesia](README.id.md) · **Suomi**

</div>

---

## Keskeiset käyttöskenaariot

- **Googlen GCP-krediitit ja Vertex AI Claude Codessa ja Codexissa** — tukee API-avainta, Service Account JSON -tiedostoa, `gcloud` ADC:tä ja Google AI Studiota; säilyttää Gemini-mallien `thoughtSignature`-arvon monivaiheisissa työkalukutsuissa ([opas](https://openlapwing.org/guides/claude-code-vertex-ai/)).
- **OpenAI, Gemini, DeepSeek, OpenRouter ja Ollama Claude Codessa** — paikallinen Anthropic Messages -muunnos osoitteessa `127.0.0.1:8399` ilman että hooks- tai MCP-määritykset rikkoutuvat ([opas](https://openlapwing.org/guides/claude-code-deepseek-openrouter/)).
- **Claude Sonnet / Opus ja Gemini OpenAI Codex CLI:ssä** — kaksisuuntainen `/v1/responses`-silta sekä turvallinen `~/.codex/config.toml`-tiedoston päivitys automaattisella varmuuskopioinnilla ([opas](https://openlapwing.org/guides/codex-cli-claude-gemini/)).
- **Yhdistä kaikki LLM-rajapinnat yhteen pooliin 429-failoverilla** — älykäs `auto`-pooli, `P1 → P3` -prioriteettiketjut ja istuntoon kiinnitetty kehotevälimuisti ([opas](https://openlapwing.org/guides/aggregate-llm-apis-429-failover/)).
- **Vain viralliset rajapinnat — ei tilin sulkemisriskiä** — ei kuluttajatilausten OAuth-kierrätystä eikä taustalla tehtäviä tilatarkistuksia; kaikki avaimet tallennetaan paikalliseen SQLite-tietokantaan (`~/.lapwing/gateway.db`, `0600`-oikeudet).
- **Yhtenäinen multimodaalinen välityspalvelin (kuva, ääni, musiikki ja video)** — yksi paikallinen yhdyskäytävä päätepisteille `/v1/embeddings`, `/v1/decisions` (`/v1beta/decisions`), `/v1/images/generations`, `/v1/audio/speech` (TTS), `/v1/audio/transcriptions` (STT), `/v1/audio/music` ja asynkronisille videotehtäville (`/v1/videos`, `/v1/tasks/{id}`, `/v1/tasks/{id}/content`, paikallinen välimuisti `~/.lapwing/media/`); modaliteettikohtaiset `auto`-poolit ja failover-reitit (`Teksti / Kuva / Ääni / Video`). Tuettuina OpenAI, Google AI Studio / Vertex AI (Imagen, Gemini Image/TTS, Lyria 3, Veo), **`SeeAPI`** (keskustelu + multimodaalinen), **`fal.ai`**, **`kie.ai`** ja **`Replicate`**.
- **Sisäänrakennettu MCP-palvelin ja MCP-kirjasto** — tarjoaa työkalut `list_models`, `generate_image`, `generate_speech`, `transcribe_audio`, `generate_music`, `generate_video` ja `get_media_task`, `create_embeddings`, `evaluate_decisions` osoitteessa `http://127.0.0.1:8399/mcp` (mukana `lapwing mcp` stdio-silta). **MCP**-sivulla voit ottaa `lapwing`:n käyttöön tai hallita omia palvelimiasi 7 agentin matriisissa virallisten mallipohjien, **virallisen MCP Registry** -haun tai reaaliaikaisesti esikatseltavan JSON/TOML/`npx`/`uvx`/`claude mcp add`/`codex mcp add` -liittämisen avulla.
- **Skills-hallinta, sisäänrakennettu `lapwing-multimodal`-taito ja asennus** — **Skills**-sivu kiinnittää sisäänrakennetun **`lapwing-multimodal`**-taidon, tunnistaa olemassa olevat taidot 7 agentista (yhteensopiva CC Switchin kanssa), asentaa uusia taitoja hakemistoon `~/.lapwing/skills/` **skills.sh**-palvelusta, **GitHub-tietovarastoista** tai **paikallisesta kansiosta / `.zip`-tiedostosta** (mukana päivitykset ja varmuuskopioiva poisto) ja aktivoi ne symbolisilla linkeillä ilman levykopioita.

## Multimodaalinen tuotanto ja MCP: pika-aloitus

1. Lisää **Providers**-osiossa OpenAI-, Gemini/Vertex-, `SeeAPI`-, `fal.ai`-, `kie.ai`- tai `Replicate`-avain (mukana virallisen mallilistan haku ja valmiit pikakuvakkeet).
2. Testaa **Playground**-välilehdellä (`Kuva`, `Ääni → TTS/STT/Musiikki`, `Video`, `MCP`) tai suodata modaliteetin mukaan sivuilla **Models**, **Routes** ja **Logs**.
3. Valitse **MCP**- tai **Skills**-sivulla haluamallesi agentille `lapwing` tai `lapwing-multimodal` (ja aloita sitten uusi istunto) tai kopioi alla oleva määritys:

```json
{ "mcpServers": { "lapwing": { "type": "http", "url": "http://127.0.0.1:8399/mcp" } } }
```

*(Vanhemmille stdio-asiakkaille: `"command": "lapwing", "args": ["mcp", "--url", "http://127.0.0.1:8399/mcp"]`.)*

## Pika-asennus

```bash
# macOS (asentaa OpenLapwing.app-sovelluksen ja poistaa Gatekeeper-karanteenin) / Linux (.deb, .AppImage tai zero-CGO CLI)
curl -fsSL https://openlapwing.org/install.sh | sh

# Vain ilman käyttöliittymää toimiva CLI (sisäänrakennettu verkkokonsoli osoitteessa http://127.0.0.1:8399)
curl -fsSL https://openlapwing.org/install.sh | sh -s -- --cli
```

```powershell
# Windows PowerShell (OpenLapwing.exe + Käynnistä-valikon pikakuvake; CLI:lle $env:OPENLAPWING_CLI="1")
irm https://openlapwing.org/install.ps1 | iex
```

Suorat lataukset (`.exe`, `.dmg`, `.deb`, `.AppImage`, CLI) ovat saatavilla **[GitHub Releases](https://github.com/open-free-llm-api/openlapwing/releases/latest)** -sivulla ja virallisella sivustolla (**[openlapwing.org/fi/](https://openlapwing.org/fi/)**). Muissa kuin Debian-pohjaisissa Linux-jakeluissa (Fedora, Arch, openSUSE, glibc 2.35+) voit ajaa suoraan GTK 3:n ja WebKitGTK 4.1:n sisältävän `openlapwing-desktop-linux-x64.AppImage`-tiedoston (`chmod +x` ja käynnistys).

Tarkemmat ohjeet: **[English README](../../README.md)** · **[Installation Guide](../install.md)** · **[CLI Guide](../cli-guide.md)** · **[Usage Guide](../usage.md)**
