<div align="center">

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="assets/brand/logo-dark.png" />
  <source media="(prefers-color-scheme: light)" srcset="assets/brand/logo-light.png" />
  <img src="assets/brand/logo-light.png" width="460" alt="OpenLapwing — One Gateway. Every Model. Your Keys." />
</picture>

### 为 Coding Agent 打造的本地多协议 AI 网关与统一控制台

**在一个地方统一驱动 Claude Code、Codex、OpenCode、Pi、Antigravity CLI、Hermes Agent 与 OpenClaw**<br>
支持无损跨协议转换、自定义路由链、Prompt 缓存亲缘路由、配额耗尽自动容灾，以及一键接管与安全还原配置。

[![Website](https://img.shields.io/badge/官网-openlapwing.org-0071e3)](https://openlapwing.org/zh/)
[![Release](https://img.shields.io/github/v/release/open-free-llm-api/openlapwing?color=165bf8&label=release)](https://github.com/open-free-llm-api/openlapwing/releases)
[![Downloads](https://img.shields.io/github/downloads/open-free-llm-api/openlapwing/total?color=10b981&label=downloads)](https://github.com/open-free-llm-api/openlapwing/releases)
[![Platform](https://img.shields.io/badge/platform-macOS%20%7C%20Windows%20%7C%20Linux-111111)](https://github.com/open-free-llm-api/openlapwing/releases)
[![Go](https://img.shields.io/badge/Go-1.27+-00ADD8?logo=go&logoColor=white)](go.mod)
[![React](https://img.shields.io/badge/React%2019-TypeScript-61DAFB?logo=react&logoColor=black)](web/package.json)
[![License](https://img.shields.io/badge/license-MIT-111111)](LICENSE)

[English](README.md) · **简体中文** · [繁體中文](docs/i18n/README.zh-TW.md) · [Русский](docs/i18n/README.ru.md) · [Français](docs/i18n/README.fr.md) · [Português](docs/i18n/README.pt.md) · [Español](docs/i18n/README.es.md) · [日本語](docs/i18n/README.ja.md) · [Türkçe](docs/i18n/README.tr.md) · [Deutsch](docs/i18n/README.de.md) · [Nederlands](docs/i18n/README.nl.md) · [Bahasa Indonesia](docs/i18n/README.id.md) · [Suomi](docs/i18n/README.fi.md)

**[官方网站](https://openlapwing.org/zh/) · [为什么选择 OpenLapwing](#为什么选择-openlapwing) · [界面预览](#界面预览) · [支持上游](#支持的上游渠道) · [下载与安装](#下载与安装) · [同类对比](#与同类项目的区别) · [常见问题](#常见问题)**

</div>

---

## 为什么选择 OpenLapwing？

主流 Coding Agent 各自使用不同的配置格式（JSON、JSONC、TOML、YAML）与接口协议（OpenAI Chat、OpenAI Responses、Anthropic Messages、Gemini Native）。想要在 Claude Code 里用 Gemini / DeepSeek、在多个免费与付费上游间自动切换，或者遇到 `429` 限流时无感容灾，往往不得不反复手改配置文件。

**OpenLapwing** 在本机提供一个轻量、单文件的统一 AI 网关（`127.0.0.1:8399`）与原生桌面控制台：

- **一套工具，统管 7 大 Coding Agent** — 统一接入 **Claude Code、Codex、OpenCode、Pi、Antigravity CLI (`agy`)、Hermes Agent 与 OpenClaw**。非破坏性字段级修改，保留原有插件、Hooks、MCP 与注释，首次修改前自动归档原件，退出网关自动安全还原。
- **网关跨协议路由 & 协议直连自由切换** — 跨协议模型（如在 Claude Code 中使用 Gemini / DeepSeek，在 Codex 中使用 Claude）走本地网关无损转换；当上游与 Agent 协议原生一致时，也可一键切换 **直连模式（Direct Mode）** 零中转直连。
- **无损 4 协议全互通** — 完整打通 OpenAI Chat、OpenAI Responses、Anthropic Messages 与 Gemini Native，精准保留多轮工具调用、Gemini `thoughtSignature` 跨轮签名缓存、思考链（Reasoning）流与复杂 JSON Schema。
- **自定义路由链 & 智能自动池** — 创建 `coding-primary`、`fast-free` 等虚拟路由 ID，支持多上游有序故障转移（Priority Failover）或轮询均衡（Round Robin），并直接暴露到 `/v1/models` 供任意 IDE 与 CLI 选择。
- **Prompt 缓存亲缘路由 & 自动容灾** — 基于系统提示词与首条用户消息指纹维持会话粘性（`sticky`），避免轮询击穿上游缓存；遇到 `429` 或上游异常自动平滑切流。
- **原生桌面端 + 官方无头 CLI 双形态** — 纯 Go 零 CGO 单文件，内嵌 React 控制台；既提供 macOS / Windows / Linux 原生桌面窗口与系统托盘（`lapwing-desktop`），也官方自带无头 CLI 服务端（`lapwing`），适配 Linux 服务器、SSH 与容器环境。
- **纯正规 API 调用，远离订阅反代封号风险** — 只通过官方公开 API 接口调用你自己的正规 / 免费层 API Key（及官方 GCP ADC / Service Account），**绝不逆向或反代 Claude / ChatGPT / Copilot 等个人消费订阅账号**；全部请求由本机直连上游（无共享中转 IP 池），且**不做后台定时探活轮询**，从架构上规避 ToS 违规与风控封号风险。
- **本地优先、密钥物理隔离** — API Key 仅存储在本机 SQLite（`~/.lapwing/gateway.db`，`config.toml` 不含明文密钥），支持密码加密备份与跨机迁移（`.lapwing-backup`，PBKDF2-SHA256 + AES-256-GCM）。

---

## 界面预览

<table>
<tr>
<td align="center" width="50%">
  <img src="assets/screenshots/overview-zh.png" alt="OpenLapwing 总览仪表盘：核心指标卡片、24 小时流量趋势、已连接 Agents 与活跃上游" width="440"><br>
  <strong>总览仪表盘</strong> — 实时流量、缓存命中率与已连接 Agents
</td>
<td align="center" width="50%">
  <img src="assets/screenshots/routes-zh.png" alt="OpenLapwing 路由管理：内置智能自动池与自定义多目标优先级回退路由链" width="440"><br>
  <strong>路由管理</strong> — 智能自动池与自定义优先级容灾链
</td>
</tr>
<tr>
<td align="center" width="50%">
  <img src="assets/screenshots/agents-zh.png" alt="OpenLapwing Agents 集成：7 大 Coding Agent 一键接管、直连模式与安全还原" width="440"><br>
  <strong>Agents 集成</strong> — 一键接管、协议直连与安全还原
</td>
<td align="center" width="50%">
  <img src="assets/screenshots/usage-zh.png" alt="OpenLapwing 用量统计：按小时 Token 消耗曲线、首字延迟 TTFT、生成速度与请求日志" width="440"><br>
  <strong>用量统计</strong> — Token 趋势、首字延迟、速度与请求明细
</td>
</tr>
</table>

---

## 支持接入的 Agent

| Agent | 原生协议 | 一键接管与安全还原 | 协议一致直连 | 本地会话日志同步 |
| :--- | :--- | :---: | :---: | :---: |
| **Claude Code** | Anthropic Messages (`/v1/messages`) | 支持 | 支持 | 支持 |
| **Codex** | OpenAI Responses (`/v1/responses`) | 支持 | 支持 | 支持 |
| **OpenCode** | OpenAI Compatible (`/v1/chat/completions`) | 支持 | 支持 | 支持 |
| **Pi** | OpenAI / Responses / Anthropic | 支持 | 支持 | 支持 |
| **Antigravity CLI (`agy`)** | Gemini / Vertex AI (`/v1beta/models`) | 官方 OAuth / Key 配置 | 支持 | 支持 |
| **Hermes Agent** | OpenAI / Anthropic | 支持 | 支持 | — |
| **OpenClaw** | OpenAI / Anthropic | 支持 | 支持 | — |

---

## 支持的上游渠道

OpenLapwing 内置 9 类上游适配器，可将官方按量付费 API、免费额度池、本机本地模型与多模态生成平台统一汇聚到同一网关中调度：

| 适配器类型 | 认证方式 | 典型上游与生态示例 |
| :--- | :--- | :--- |
| **Google Cloud Vertex AI** (`gcp_vertex_ai`) | API Key · Service Account JSON · 本机 `gcloud` ADC | Gemini、`gemini-embedding-2`、`gemini-decision-2`、Imagen、Veo、Lyria（支持 GCP 赠金与企业配额） |
| **Google AI Studio** (`google_ai_studio`) | API Key | Gemini、`gemini-embedding-2`、`gemini-decision-2`、Imagen、Gemini TTS、Lyria、Veo（免费层 & Google AI Pro / Ultra 每月官方 API 赠金） |
| **Anthropic Messages** (`anthropic_messages`) | API Key | Anthropic 官方及任意兼容 Anthropic 协议的上游 |
| **OpenAI Responses** (`openai_responses`) | API Key | OpenAI 官方及兼容 `/v1/responses` 的上游 |
| **OpenAI Compatible** (`openai_compatible`) | API Key · 无认证（本地模型） | OpenRouter、DeepSeek、火山方舟（Volcengine Ark）、NVIDIA NIM、Cloudflare AI、Groq、Cerebras、Mistral、Together、SiliconFlow、Ollama、LM Studio 及兼容 `/v1/embeddings`、`/v1/decisions`、`/v1/images`、`/v1/audio`、`/v1/videos` 的服务 |
| **SeeAPI** (`seeapi`) | API Key（`Bearer`） | 全模态聚合：标准 OpenAI 对话 + 生图/视频/音频生成（`nano-banana-3`、`seedance-2.5`、`happywan`） |
| **fal.ai** (`fal`) | API Key（`Authorization: Key`） | 队列与同步多模态模型（`fal-ai/flux/*`、Kling、Kokoro TTS、Whisper、音乐生成） |
| **kie.ai** (`kie`) | API Key（`Bearer`） | 统一任务 API（`kling-v2`、`nano-banana`）、Veo（`/api/v1/veo/generate`）、Suno（`/api/v1/generate`） |
| **Replicate** (`replicate`) | API Key（`Bearer`） | Predictions API（`owner/name` 与 `owner/name:version`：Flux、Kling、Whisper、MusicGen、Kokoro） |

> [!TIP]
> **Google AI Pro / Ultra 会员福利：领取 Google Cloud 与 Google AI Studio 两类官方赠金（零封号风险）**
>
> 个人版 [Google AI Pro / Google AI Ultra](https://one.google.com/about/google-ai-plans/) 会员每月可领取官方开发者赠金（参考额度：AI Pro **\$10/月**、AI Ultra 5x **\$40/月**、AI Ultra 20x **\$100/月**，单笔通常有效 12 个月，具体地区资格与规则以官方最新页面为准），并可分别对应接入 OpenLapwing 的**两个官方渠道**：
>
> 1. **Google Cloud 赠金 → 接入 OpenLapwing 的 `Google Vertex AI`（`gcp_vertex_ai`）**
>    - **每月会员赠金**：用开通了 AI Pro / Ultra 的同一个个人 `@gmail.com` 账号登录 [Google Developer Program 我的权益页](https://developers.google.com/program/my-benefits)，领取每月 Google Cloud 赠金并绑定到你的 Cloud Billing 结算账号（建议开启后续月份自动应用）。
>    - **新用户额外福利**：首次开通 [Google Cloud 免费试用](https://cloud.google.com/free) 还可额外获赠 **\$300**（90 天有效），同样可直接用于 Vertex AI。
>    - **接入 OpenLapwing**：前往 [Google Cloud Vertex AI 控制台](https://console.cloud.google.com/vertex-ai)，在 OpenLapwing 的 **渠道（Providers）** 中添加 **`Google Vertex AI`**（支持 API Key、Service Account JSON 或本机 `gcloud` ADC）。
>
> 2. **Google AI Studio 赠金 → 接入 OpenLapwing 的 `Google AI Studio`（`google_ai_studio`）**
>    - **在 AI Studio 内领取**：用同一账号登录 [Google AI Studio](https://aistudio.google.com/)，在左侧菜单或 **Billing（账单）** 中点击 **"Claim free API credits"**（领取免费 API 赠金），按引导绑定 Cloud Billing 即可抵扣每月 Gemini API 额度（详见 [Gemini API 计费官方文档](https://ai.google.dev/gemini-api/docs/billing)；首次开通预付账单通常需最低 \$5 预存以启用付费通道，调用时优先抵扣赠金）。此外 AI Studio 本身也提供免绑卡的免费层额度。
>    - **接入 OpenLapwing**：前往 [Google AI Studio API Keys](https://aistudio.google.com/apikey) 创建密钥，填入 OpenLapwing 的 **`Google AI Studio`** 渠道，即可在 **Claude Code、Codex、OpenCode、Pi** 等任意 Agent 中安全用满两类官方赠金。

---

## 下载与安装

### 一行命令安装（推荐）

脚本直接从 GitHub Releases 下载并严格校验官方 `checksums.sha256`：

```bash
# macOS（自动安装 OpenLapwing.app 并清除未签名隔离属性）/ Linux（自动装 .deb、.AppImage 或 CLI）
curl -fsSL https://openlapwing.org/install.sh | sh

# 仅安装无头 CLI（适合 Linux 服务器 / SSH，启动自带 http://127.0.0.1:8399 Web 控制台）
curl -fsSL https://openlapwing.org/install.sh | sh -s -- --cli
```

```powershell
# Windows PowerShell（自动下载校验并创建开始菜单快捷方式；设置 $env:OPENLAPWING_CLI="1" 装无头 CLI）
irm https://openlapwing.org/install.ps1 | iex
```

场景配置教程（**[openlapwing.org/zh/](https://openlapwing.org/zh/)**）：
[GCP / Vertex AI 接入 Claude Code](https://openlapwing.org/guides/claude-code-vertex-ai/) · [Claude Code 接入 DeepSeek / OpenRouter / Ollama](https://openlapwing.org/guides/claude-code-deepseek-openrouter/) · [Codex CLI 使用 Claude / Gemini](https://openlapwing.org/guides/codex-cli-claude-gemini/) · [本地聚合所有 LLM API 与 429 容灾](https://openlapwing.org/guides/aggregate-llm-apis-429-failover/)

### 下载预编译安装包

各平台桌面端安装包与无头 CLI 二进制文件均自动发布在 **[GitHub Releases](https://github.com/open-free-llm-api/openlapwing/releases/latest)**（同时附带 [`checksums.sha256`](https://github.com/open-free-llm-api/openlapwing/releases/latest/download/checksums.sha256) 校验文件）：

完整指南：**[安装指南](docs/install.zh.md)** · **[使用指南](docs/usage.zh.md)**

| 平台 | 桌面端应用（窗口 + 系统托盘） | 无头 CLI 服务端 |
| :--- | :--- | :--- |
| **macOS**（Apple Silicon & Intel 通用） | [`openlapwing-desktop-macos.dmg`](https://github.com/open-free-llm-api/openlapwing/releases/latest/download/openlapwing-desktop-macos.dmg) | [`openlapwing-cli-macos`](https://github.com/open-free-llm-api/openlapwing/releases/latest/download/openlapwing-cli-macos)（通用版） |
| **Windows**（`x86_64`） | [`openlapwing-desktop-windows-x64.exe`](https://github.com/open-free-llm-api/openlapwing/releases/latest/download/openlapwing-desktop-windows-x64.exe) | [`openlapwing-cli-windows-x64.exe`](https://github.com/open-free-llm-api/openlapwing/releases/latest/download/openlapwing-cli-windows-x64.exe) |
| **Linux**（`x86_64`） | [`openlapwing-desktop-linux-x64.deb`](https://github.com/open-free-llm-api/openlapwing/releases/latest/download/openlapwing-desktop-linux-x64.deb) / [`openlapwing-desktop-linux-x64.AppImage`](https://github.com/open-free-llm-api/openlapwing/releases/latest/download/openlapwing-desktop-linux-x64.AppImage) | [`openlapwing-cli-linux-x64`](https://github.com/open-free-llm-api/openlapwing/releases/latest/download/openlapwing-cli-linux-x64) |

#### macOS 安装指南

1. 下载 [`openlapwing-desktop-macos.dmg`](https://github.com/open-free-llm-api/openlapwing/releases/latest/download/openlapwing-desktop-macos.dmg)（Universal 通用包，同时原生支持 Apple Silicon 与 Intel Mac）。
2. 打开 DMG，将 `OpenLapwing.app` 拖入 `/Applications`（应用程序）目录。
3. **首次运行前解除 macOS Gatekeeper 隔离属性**（开源版暂未购买 Apple 商业公证，直接双击会被系统拦截）：

```bash
xattr -dr com.apple.quarantine /Applications/OpenLapwing.app
```

> **macOS 无头 CLI 安装与赋权**：
> ```bash
> # 通用二进制，Apple Silicon 与 Intel Mac 同一个文件
> curl -fSL -o lapwing https://github.com/open-free-llm-api/openlapwing/releases/latest/download/openlapwing-cli-macos
> chmod +x lapwing
> xattr -d com.apple.quarantine ./lapwing 2>/dev/null || true
> ./lapwing
> ```

#### Windows 安装指南

1. 下载 [`openlapwing-desktop-windows-x64.exe`](https://github.com/open-free-llm-api/openlapwing/releases/latest/download/openlapwing-desktop-windows-x64.exe)。
2. 双击下载好的文件即可运行，无需安装、无需解压。
3. 如弹出 Windows SmartScreen 拦截提示（「Windows 已保护你的电脑」），点击 **「更多信息」→「仍要运行」** 即可。

> **Windows 无头 CLI**：下载 [`openlapwing-cli-windows-x64.exe`](https://github.com/open-free-llm-api/openlapwing/releases/latest/download/openlapwing-cli-windows-x64.exe)，在 PowerShell 或终端中运行 `.\openlapwing-cli-windows-x64.exe`。

#### Linux 安装指南

**桌面端**（`.deb` 安装包，适用于 Ubuntu / Debian / Mint——WebKitGTK 依赖由包管理器自动装好）：

```bash
curl -fSL -O https://github.com/open-free-llm-api/openlapwing/releases/latest/download/openlapwing-desktop-linux-x64.deb
sudo apt install ./openlapwing-desktop-linux-x64.deb
```

也可以在文件管理器里双击 `.deb` 安装。装好后从应用菜单启动 **OpenLapwing**。

**桌面端 — 通用 AppImage**（适用于 Fedora、Arch、Manjaro、openSUSE 等其它 glibc 2.35+ 发行版，内置 GTK 3 与 WebKitGTK 4.1，开箱即用）：

```bash
curl -fSL -O https://github.com/open-free-llm-api/openlapwing/releases/latest/download/openlapwing-desktop-linux-x64.AppImage
chmod +x ./openlapwing-desktop-linux-x64.AppImage
./openlapwing-desktop-linux-x64.AppImage
```

**无头 CLI**（适合服务器、SSH 与容器环境）：

```bash
curl -fSL -o lapwing https://github.com/open-free-llm-api/openlapwing/releases/latest/download/openlapwing-cli-linux-x64
chmod +x lapwing
./lapwing
```

SSH 隧道访问控制台、`curl`/HTTP API 配置、加密备份迁移与 `systemd` 后台服务配置详见 **[无头 CLI 配置指南](docs/cli-guide.zh.md)**。

<details>
<summary><strong>校验下载文件完整性（SHA256，可选）</strong></summary>

```bash
curl -fSL -o checksums.sha256 https://github.com/open-free-llm-api/openlapwing/releases/latest/download/checksums.sha256
# macOS
shasum -a 256 -c checksums.sha256 --ignore-missing
# Linux
sha256sum -c checksums.sha256 --ignore-missing
```

</details>

### 从源码构建

**环境要求**：[Go](go.mod)（`1.27+`，以 `go.mod` 为准）与 [Node.js](https://nodejs.org/)（`20+`）。

```bash
# 1. 克隆仓库并安装前端依赖
git clone https://github.com/open-free-llm-api/openlapwing.git
cd openlapwing
cd web && npm ci && cd ..

# 2. 桌面端（构建前端并编译原生桌面应用 -> bin/lapwing-desktop）
make desktop
make run-desktop

# 3. 无头 CLI 服务端（构建前端并输出单文件 -> bin/lapwing）
make build
make run

# 4. 开发模式（Vite 热更新 :5173 代理至 :8399）与测试
make dev
go test -race ./internal/...
```

---

## 核心功能

### 多协议网关与上游适配器
- **4 大对话入站协议**：OpenAI Chat Completions、OpenAI Responses、Anthropic Messages（含 `count_tokens`）、Google Gemini Native（`generateContent` 与 `streamGenerateContent`）。
- **多模态、向量嵌入与校准决策统一代理**：支持 **向量嵌入 Embeddings**（`/v1/embeddings` 与 Gemini `:embedContent` / `:batchEmbedContents`，覆盖 `gemini-embedding-2`、OpenAI、NVIDIA NIM、Cloudflare AI、Mistral、OpenRouter、火山方舟）、**校准决策 Decisions**（`/v1/decisions` 与 `/v1beta/decisions`，跨 Google `gemini-decision-2`、OpenAI `gpt-6-luna`、OpenRouter `pplx-decider`、NVIDIA NIM Nemotron Decision 自动互转二元概率 `noul`/`predicate`、单选分类 `choice` 与量表打分 `score`）、**图片生成**（`/v1/images/generations`）、**语音合成 TTS**（`/v1/audio/speech`）、**语音转写 STT**（`/v1/audio/transcriptions`）、**音乐生成**（`/v1/audio/music`）与 **视频/异步任务**（`/v1/videos`、`/v1/tasks/{id}`、`/v1/tasks/{id}/content`）。
- **9 类上游适配器**：`openai_compatible`、`openai_responses`、`anthropic_messages`、`google_ai_studio`、`gcp_vertex_ai`（支持 API Key、Service Account JSON JWT 及本机 `gcloud` ADC）、全模态 **`seeapi`**，以及多模态专用渠道 **`fal`**、**`kie`**、**`replicate`**（全部支持官方模型列表拉取与 0 扣费真鉴权测连）。
- **无损协议细节**：完整处理多轮 Tool Calls、思考链输出、Prompt 缓存统计、Gemini `thoughtSignature` 持久化桥接、SSE 思考期心跳保活、SSRF 安全媒体下载与本地产物缓存（`~/.lapwing/media/`）。

### 内置 MCP 服务（Streamable HTTP + stdio 桥接）
- **零新增依赖的本地 MCP Hub**：通过 Streamable HTTP（`http://127.0.0.1:8399/mcp`）直接暴露 `list_models`、`generate_image`、`generate_speech`、`transcribe_audio`、`generate_music`、`generate_video`、`get_media_task`、`create_embeddings`、`evaluate_decisions` 工具，让任意 Coding Agent 在对话里直接生图、配音、转写、作曲、生视频、算向量与做校准决策。
- **省上下文的产物返回机制**：生成结果默认落盘 `~/.lapwing/media/` 并返回本地路径 + `resource_link` HTTP 链接，避免大图 base64 撑爆 Agent 上下文（仅在显式传 `return_base64: true` 且 ≤2 MiB 时内联图片）。
- **一键非破坏性接入**：在 **MCP 服务** 页勾选置顶的内置 `lapwing` 行，即可为 **Codex、Claude Code、OpenCode、Antigravity CLI、Pi、OpenClaw、Hermes** 7 个 Agent 接入；勾选只是把条目写进该 Agent 自己的配置文件（不复制、不安装任何文件），取消勾选即删除，保留原有其他 MCP 服务、插件、Hooks 与注释，并在首次写入前备份原文件，同时提供 `lapwing mcp` stdio 桥接子命令兼容老客户端。
- **一份库管理与安装所有 MCP**：支持从已安装 Agent 导入、12 个常用官方模板一键填表、在线搜索 **MCP 官方 Registry**（`registry.modelcontextprotocol.io`），或直接粘贴 JSON / TOML / `npx` / `uvx` / `claude mcp add` / `codex mcp add` 命令（自动检测本机运行环境），再按「服务器 × Agent」矩阵逐个开关。若 Agent 里已有同名但内容不同的条目，绝不会静默覆盖，可对比脱敏差异并自由选择保留哪一边；密钥仅存于本机数据库。
- **Skills 管理、内置 `lapwing-multimodal` Skill 与安装器**：**Skills** 页置顶内置 **`lapwing-multimodal`** Skill（教 Coding Agent 调用本机多模态接口与 MCP 工具），自动识别 7 个 Agent 各自目录里已有的 skill（与 CC Switch 完美共存），支持直接从 **skills.sh 搜索**、**GitHub 仓库** 或 **本地文件夹 / `.zip` 压缩包** 安装一份到 `~/.lapwing/skills/`（支持一键从 GitHub 更新与备份后卸载），并按需通过软链接开关到其它 Agent（零重复占盘，不支持软链接的系统退回复制并标注「副本」）。

### 路由链、会话粘性与自动容灾
- **多模态分池路由与虚拟 ID（文本 / 图片 / 音频 / 视频 / 向量 / 决策）**：按模态提供各自独立的内置 `auto` 自动池，同时支持自由编排如 `coding-primary`、`fast-free`、`image-fast`、`video-pro`、`embed-free`、`decide-fast` 等跨渠道容灾链条（`priority` 优先级回退 / `round_robin` 轮询均衡），非对话路由自动与 Coding Agent 对话模型目录隔离并支持一键复制各模态 cURL。
- **内置 `auto` 智能自动池**：结合会话亲缘、配额余量、实时延迟与冷却状态自动择优。
- **显式钉选（`provider/model`）**：支持直接指定如 `gcp/gemini-2.5-pro` 或 `deepseek/deepseek-reasoner`。
- **缓存友好型亲缘路由**：同一会话优先复用同一上游以最大化 Prompt 缓存命中率，仅在限流或异常时无缝切往备选上游。

### Agent 无损接管、直连与安全还原
- **外科手术式补丁**：只修改连接所需的关键字段（Endpoint、Key、Model），保留用户原有的插件、Hooks、注释与自定义项。
- **首次写入自动归档**：首次改动任意 Agent 配置前自动归档原始文件，支持随时一键还原，网关退出时自动清理接管状态。
- **运行中会话感知**：自动探测正在运行的 CLI 进程，需要重启生效时给出明确提示。

### 用量统计与可观测性
- **本地多维监控大盘**：精确统计请求数、新增输入/输出 Token、缓存命中 Token 与命中率、首字延迟（TTFT）、生成速度（tok/s）与成功率，支持按 Agent / 渠道 / 模型下钻筛选。
- **本地 CLI 会话日志同步**：以只读方式同步受支持 CLI 的本地会话日志，即使在直连模式下也能在面板中统一查看用量。
- **内置测试台与连通性探测**：可直接在界面内调试 Chat / Responses 接口与批量探测模型延迟与可用性。

### 安全隔离、加密备份与扩展集成
- **双层本地存储架构**：非敏感设备配置位于 `config.toml`，所有上游 API Key 与网关密钥隔离存储在 `~/.lapwing/gateway.db`（纯 Go SQLite，WAL 模式，`0600` 权限）。
- **加密备份导出与导入**：支持将全部配置与密钥打包为带密码加密的 `.lapwing-backup` 文件（PBKDF2-SHA256 + AES-256-GCM），导入前可预览变更。
- **Deep Link 一键导入（`lapwing://v1/import`）**：支持任意网站唤起本机确认弹窗一键导入渠道；界面不回传明文 Key、不继承旧密钥，导入结果完全归属本地离线管理。
- **可选 FreeLLM 云端账号集成**：OpenLapwing 默认 100% 离线运行、无需登录任何账号。如有需要，可在侧边栏左下角按需登录 FreeLLM 预览导入个人 Vault 密钥或领取公开目录快照；自动同步默认关闭，退出登录不会删除本地渠道。

<details>
<summary><strong>Deep Link 协议参数说明（第三方站点接入）</strong></summary>

通过 `lapwing://v1/import` 传入经 `URLSearchParams` 编码的查询参数：`name`、`provider_type`（默认 `openai_chat`）、`base_url`（合法 HTTP(S) 地址，不可包含用户名密码、查询参数或片段）、逗号分隔的 `models` 及可选 `api_key`（也接受 `apiKey`）。含密钥的链接仅应在用户主动点击导入时即时生成，切勿公开、记录日志或统计追踪（URL 编码并非加密）。

</details>

---

## 多模态生成与 MCP 使用指南

### 典型使用场景
- **让 Coding Agent 直接生成配图与 UI 素材**：通过 MCP 或开启内置 `lapwing-multimodal` Skill 接入 Claude Code / Codex / OpenCode / Cursor 后，直接在对话中让 Agent 调你的 OpenAI、Gemini Imagen、`SeeAPI`、`fal.ai`、`kie.ai` 或 `Replicate` 渠道生成图标、封面与插图，并直接拿到本地路径引用到项目里。
- **语音播报、录音转写与配乐**：用一个统一本地网关完成文字转语音（`/v1/audio/speech`）、音视频转文字（`/v1/audio/transcriptions`）及背景音乐生成（Google AI Studio Lyria 3、Vertex `lyria-002`、`kie.ai` Suno、`Replicate` MusicGen）。
- **异步视频生成与防过期缓存**：通过 `/v1/videos`（或 MCP `generate_video`）提交 Veo / Sora / Kling 等异步任务，按需经 `/v1/tasks/{id}` 查询状态；首次拉取 `/v1/tasks/{id}/content` 时自动缓存到 `~/.lapwing/media/`（支持 HTTP `Range` 拖动播放），防止上游临时 URL 过期失效。
- **代码库语义检索（RAG）与快速校准决策**：将本地代码索引或记忆检索指向 `/v1/embeddings`（或 Gemini `:embedContent`），自动在 AI Studio `gemini-embedding-2`、NVIDIA NIM、Cloudflare AI、Mistral、OpenAI、火山方舟间路由与容灾；通过 `/v1/decisions` 或 `/v1beta/decisions`（及 MCP `create_embeddings` / `evaluate_decisions`）以 0 输出 Token 完成高速二元概率、单选分类与量表打分。
- **可视化调试与排障**：在 **Playground** 顶部切换 `Chat`（内置 `Chat / Responses` 协议切换）/ `生图` / `音频`（TTS、STT、音乐）/ `视频` / `向量`（支持双文本余弦相似度对比）/ `决策` / `MCP` 直接实测；在 **Models** 按模态筛选一键跳到对应测试页；在 **Logs** 按模态筛选排查历史调用。

### 3 步快速上手
1. **添加渠道**：在 **Providers** 添加 OpenAI 兼容 / Google AI Studio / Vertex AI 渠道，或直接选择 **`SeeAPI`** / **`fal.ai`** / **`kie.ai`** / **`Replicate`**（支持直接拉取官方模型列表或一键填入常用预设）。
2. **在测试台验证**：打开 **Playground** 切换到 `生图`、`音频` 或 `视频` 页签试跑一次，确认模型可用。
3. **接入 Agent 的 MCP 或 Skill**：打开 **MCP 服务** / **Skills** 页，为你用的 Agent 勾选内置 `lapwing` MCP 或 `lapwing-multimodal` Skill（勾选后新开会话生效），或直接复制下方配置给 Cursor / Claude Desktop 等客户端。

### 各客户端 MCP 接入配置

默认 Streamable HTTP 地址：`http://127.0.0.1:8399/mcp` *（如已设置网关 API Key，请加上请求头 `Authorization: Bearer <YOUR_LAPWING_API_KEY>`）*

- **Claude Code**（`~/.claude.json`）：
  ```json
  { "mcpServers": { "lapwing": { "type": "http", "url": "http://127.0.0.1:8399/mcp" } } }
  ```
- **Codex**（`~/.codex/config.toml`）：
  ```toml
  [mcp_servers.lapwing]
  url = "http://127.0.0.1:8399/mcp"
  ```
- **OpenCode**（`~/.config/opencode/opencode.json`）：
  ```json
  { "mcp": { "lapwing": { "type": "remote", "url": "http://127.0.0.1:8399/mcp", "enabled": true } } }
  ```
- **Cursor**（`.cursor/mcp.json`）：
  ```json
  { "mcpServers": { "lapwing": { "url": "http://127.0.0.1:8399/mcp" } } }
  ```
- **老版本 stdio 客户端**（`lapwing mcp` 会将 stdin/stdout JSON-RPC 转发至本机 HTTP `/mcp`）：
  ```json
  { "mcpServers": { "lapwing": { "command": "lapwing", "args": ["mcp", "--url", "http://127.0.0.1:8399/mcp"] } } }
  ```

---

## API 端点

默认本机监听地址：`http://127.0.0.1:8399`

| 端点 | 协议 | 说明 |
| :--- | :--- | :--- |
| `POST /v1/chat/completions` | OpenAI Chat | 支持流式与非流式对话 |
| `POST /v1/responses` | OpenAI Responses | 支持流式与非流式 Responses API |
| `POST /v1/messages` | Anthropic Messages | 支持 Messages API 与 `POST /v1/messages/count_tokens` |
| `POST /v1beta/models/{model}:generateContent` | Gemini Native | 支持普通与 `:streamGenerateContent?alt=sse` |
| `GET /v1/models` | OpenAI Models | 聚合所有已启用模型（含 `modality` 字段）与自定义路由 ID |
| `POST /v1/embeddings` | OpenAI Embeddings | 文本与多模态向量嵌入（支持 `float` / `base64`、`dimensions`） |
| `POST /v1beta/models/{model}:embedContent` | Gemini Embeddings | Gemini 原生 `:embedContent` 与 `:batchEmbedContents`（同兼容 `/v1/models/...`） |
| `POST /v1/decisions` | Decisions API | 统一校准决策（支持 OpenAI、Gemini、OpenRouter、NVIDIA NIM 的 `predicate`/`noul`、`choice`、`score` 互转） |
| `POST /v1beta/decisions` | Gemini Decisions | Google Gemini 原生 `v1beta` Decisions API（`client.decisions.create`） |
| `POST /v1/images/generations` | OpenAI Images | 统一生图（OpenAI、Imagen、Gemini Image、`fal`、`kie`、`Replicate`） |
| `POST /v1/audio/speech` | OpenAI Audio (TTS) | 语音合成（直接返回音频流或异步任务） |
| `POST /v1/audio/transcriptions` | OpenAI Audio (STT) | 语音转文字（支持 `multipart/form-data` 或 JSON `audio_base64`） |
| `POST /v1/audio/music` | Music Gen | 音乐生成（同步 Lyria WAV 或异步 Suno / `fal` / `Replicate`） |
| `POST /v1/videos` | Async Video | 创建视频异步任务（别名：`POST /v1/video/generations`） |
| `GET /v1/tasks/{id}` | Async Tasks | 按需查询与刷新异步任务状态（别名：`GET /v1/videos/{id}`） |
| `GET /v1/tasks/{id}/content` | Media Stream | SSRF 安全代理流式拉取，首次自动缓存本地并支持 HTTP `Range` |
| `GET /v1/media/{id}` | Local Media | 读取 `~/.lapwing/media/` 中受控托管的产物文件 |
| `POST /mcp` | MCP (Streamable HTTP) | 内置多模态与模型查询 MCP 服务（别名：`/mcp/lapwing`） |

---

## 与同类项目的区别

OpenLapwing 与 [CC Switch](https://github.com/farion1231/cc-switch)、[Magpie](https://github.com/yetone/magpie) 同处 Coding Agent 本地工具生态，但三者的核心侧重点明显不同。OpenLapwing 并非试图取代它们，而是面向更轻量、专注 API 路由层的垂直选择：

| 项目 | 核心定位 | 更适合你的场景 |
| :--- | :--- | :--- |
| **[CC Switch](https://github.com/farion1231/cc-switch)** | All-in-One Agent 配置管家 | 需要一站式管理 12+ 款工具的 **MCP 服务器、Skills、Prompts、会话阅读器与订阅余额查询**。 |
| **[Magpie](https://github.com/yetone/magpie)** | 多订阅账号池 + 隐私脱敏网关 | 购买了多个付费订阅（**ChatGPT Pro、Claude Max、Copilot、Coding Plan**）希望跨工具混用，或强需求内置 **Prompt 本地敏感信息脱敏（Privacy Masking）**。 |
| **[OpenLapwing](https://github.com/open-free-llm-api/openlapwing)** | 轻量纯 Go 多协议与多模态 API 网关 | 坚持走 **正规 API Key 与免费额度池**；想要一个 **纯 Go 零 CGO 单文件**、同时搞定 4 大对话协议无损转换、**图片/音频/音乐/视频统一代理**（OpenAI、Gemini/Vertex、`SeeAPI`、`fal.ai`、`kie.ai`、`Replicate`）、**内置 MCP 多模态工具服务与内置 Skill**、**Prompt 缓存粘性** 与 **四模态容灾路由链**，并原生自带 **桌面端 + 无头 CLI** 的极简网关。 |

---

## 常见问题

<details>
<summary><strong>macOS 打开提示「“OpenLapwing”已损坏，无法打开」或「无法验证开发者」怎么办？</strong></summary>

这是 macOS Gatekeeper 对未购买 Apple 付费商业公证的开源应用触发的默认拦截提示，**并非文件损坏**。

将 `OpenLapwing.app` 拖入「应用程序」目录后，在终端执行以下命令清除隔离标记即可正常打开：

```bash
xattr -dr com.apple.quarantine /Applications/OpenLapwing.app
```

如果还在下载目录尚未移动，可执行 `xattr -dr com.apple.quarantine ~/Downloads/OpenLapwing.app`。使用无头 CLI 版本时执行：

```bash
chmod +x ./openlapwing-cli-macos
xattr -d com.apple.quarantine ./openlapwing-cli-macos
```

如需进一步核验安全，可对照 [Releases](https://github.com/open-free-llm-api/openlapwing/releases/latest) 中的 `checksums.sha256` 校验文件哈希，或直接通过 `make desktop` 从源码本机构建。

</details>

<details>
<summary><strong>Windows 弹出 SmartScreen 警告，或 Linux 提示无执行权限怎么办？</strong></summary>

- **Windows**：由于开源版本暂未购买商业 EV 代码签名证书，首次运行可能触发 Microsoft Defender SmartScreen 提示，点击 **「更多信息」→「仍要运行」** 即可（也可先核对 `checksums.sha256`）。
- **Linux**：CLI 版二进制和 `.AppImage` 都需要先赋予可执行权限才能运行（`chmod +x ./openlapwing-desktop-linux-x64.AppImage` 或 `chmod +x ./openlapwing-cli-linux-x64`）。Ubuntu/Debian/Mint 用户用 `sudo apt install ./openlapwing-desktop-linux-x64.deb` 安装，依赖会自动解决。

</details>

<details>
<summary><strong>使用 OpenLapwing 会导致账号被封吗？</strong></summary>

OpenLapwing 在设计上专门避开了最容易触发上游封号的两大雷区：

1. **绝不反代个人消费订阅账号**：仅使用你自己的正规 API Key（或官方 GCP ADC / Service Account）调用厂商公开的标准 API 接口，**不提取、不共享、不反代** Claude Pro/Max、ChatGPT Plus/Pro、GitHub Copilot 等个人订阅会话 Token，避免触碰厂商 ToS 封号红线。
2. **本机直连 + 零后台定时探活**：所有推理请求 100% 从你的本机网络直接发往上游官方接口（不经过多人共用的中转 IP 池），且采用被动健康度监测，**没有任何后台定时轮询探活请求**（仅在你手动点击「测试」时发起单次验证），不会消耗额度或被风控误判为恶意 Bot。

只要遵守各模型厂商的常规 API 使用条款，通过 OpenLapwing 调用与你直接请求官方 API 一样安全。

</details>

<details>
<summary><strong>接管 Agent 后会覆盖我原有的插件、Hooks、MCP 或注释吗？</strong></summary>

不会。OpenLapwing 采用非破坏性字段级修改，仅更新接入网关所需的连接字段（地址、密钥、模型），保留文件内其他所有配置与注释。首次修改任何 Agent 配置文件前都会自动保存原始归档，随时可一键还原；退出网关时也会自动恢复原配置。

</details>

<details>
<summary><strong>可以在 Claude Code 里用 Gemini / DeepSeek，或在 Codex 里用 Claude 吗？</strong></summary>

可以。保持 Agent 处于 **本地网关模式**（指向 `http://127.0.0.1:8399`），选择对应模型或路由链（例如 `coding-primary`、`gcp/gemini-2.5-pro`），OpenLapwing 会自动在 Anthropic Messages、OpenAI Responses、OpenAI Chat 与 Gemini Native 之间完成无损转换，完整保留多轮工具调用与思考链签名。

</details>

<details>
<summary><strong>「本地网关模式」和「协议直连模式」应该怎么选？</strong></summary>

- **本地网关模式**：适合跨协议调用模型、使用自定义容灾路由链（`coding-primary`）、开启 `429` 自动切换、保护 Prompt 缓存粘性以及查看实时请求日志。
- **协议一致直连模式**：当上游服务本身原生支持该 Agent 协议，且你希望 CLI 零中转直接连接上游时，可一键切换为直连模式。

</details>

<details>
<summary><strong>我的 API Key 和统计数据存在哪里？会上传到云端吗？</strong></summary>

默认 100% 存储在你的本机 `~/.lapwing/` 目录（或由 `GATEWAY_DATA_DIR` 指定的目录）：
- `gateway.db`（SQLite）：渠道密钥、路由配置与请求统计指标
- `config.toml`：设备级非敏感参数（端口、亲缘策略、日志保留天数等）
- `backups/`：Agent 原始配置归档与数据库备份快照

所有推理请求均由你本机直接发往你配置的上游服务商。FreeLLM 云端账号完全可选，不登录即可完整使用全部本地功能。可选的匿名用量遥测（绝不采集提示词、API 密钥或 Base URL）可在 **设置 → 匿名遥测** 中一键关闭，也可通过 `DO_NOT_TRACK=1` / `LAPWING_TELEMETRY=0` 环境变量禁用。

</details>

<details>
<summary><strong>多上游容灾会不会把我的 Prompt 缓存打穿？</strong></summary>

OpenLapwing 默认启用 **会话粘性（`affinity_policy = "sticky"`）**，会根据系统提示词和会话首条上下文将连续对话锚定在同一上游，确保高缓存命中率；只有当前上游返回 `429` 限流或异常时，才会平滑切换到备选渠道。

</details>

<details>
<summary><strong>支持在没有桌面环境的 Linux 服务器或 SSH 下运行吗？</strong></summary>

支持。除原生桌面客户端（`lapwing-desktop`）外，OpenLapwing 官方原生提供三端单文件无头 CLI 服务端（`lapwing`），内嵌完整的 Web 控制台与全部网关功能，开箱即用于服务器、SSH 与容器环境；完整配置与部署说明请参见 [无头 CLI 配置指南](docs/cli-guide.zh.md)。

</details>

---

## 技术栈

| 层级 | 技术选型 |
| :--- | :--- |
| **核心网关与 CLI** | Go 1.27+（`net/http`、零 CGO 单文件二进制、`embed.FS`） |
| **原生桌面与托盘** | [`mygo`](https://github.com/egoist/mygo)（系统原生 WebView + 托盘，无 Electron 内存开销） |
| **存储与指标统计** | 纯 Go SQLite（[`modernc.org/sqlite`](https://pkg.go.dev/modernc.org/sqlite)，WAL 模式）· TOML |
| **内嵌 Web 控制台** | React 19 · TypeScript · Tailwind CSS 4 · Vite 8 · i18next |
| **加密备份** | PBKDF2-SHA256 + AES-256-GCM（`.lapwing-backup`） |

---

## 参与贡献

欢迎提交 Issue、建议和 Pull Request！开发环境配置与提交流程请见 [CONTRIBUTING.md](CONTRIBUTING.md)，AI 编程助手协作规范请见 [AGENTS.md](AGENTS.md)（或 [CLAUDE.md](CLAUDE.md)），安全漏洞请按 [SECURITY.md](SECURITY.md) 私密上报。

---

## Star History

<a href="https://www.star-history.com/#open-free-llm-api/openlapwing&Date">
 <picture>
   <source media="(prefers-color-scheme: dark)" srcset="https://api.star-history.com/svg?repos=open-free-llm-api/openlapwing&type=Date&theme=dark" />
   <source media="(prefers-color-scheme: light)" srcset="https://api.star-history.com/svg?repos=open-free-llm-api/openlapwing&type=Date" />
   <img alt="Star History Chart" src="https://api.star-history.com/svg?repos=open-free-llm-api/openlapwing&type=Date" />
 </picture>
</a>

---

## 开源协议

[MIT](LICENSE)
