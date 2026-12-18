# OpenLapwing 安装指南

本指南说明 OpenLapwing 在 macOS、Windows、Linux 上的下载、安装与首次运行权限。安装完成后的日常使用见[使用指南](usage.zh.md)；无头/服务器场景的深入配置见 [CLI 配置指南](cli-guide.zh.md)。

**English**: [Installation Guide](install.md)

## 1. 按你的系统只选一个文件

每个版本都会发布各平台的桌面端与无头 CLI 文件，文件名全小写，格式统一为 `openlapwing-<desktop|cli>-<系统>`。

| 你的系统 | 桌面版（窗口 + 系统托盘） | 无头 CLI（终端 / 服务器） |
|---|---|---|
| macOS | `openlapwing-desktop-macos.dmg` | `openlapwing-cli-macos` |
| Windows（x86_64） | `openlapwing-desktop-windows-x64.exe` | `openlapwing-cli-windows-x64.exe` |
| Linux（x86_64） | `openlapwing-desktop-linux-x64.deb`（Ubuntu/Debian/Mint）/ `openlapwing-desktop-linux-x64.AppImage`（其它发行版） | `openlapwing-cli-linux-x64` |

- **大多数用户下桌面版。** CLI 是无头服务端，不弹出窗口，靠终端和 Web 仪表盘操作。
- **macOS 的文件是通用版（Universal）**——同一个文件在 Apple Silicon（M1–M4）和 Intel Mac 上都是原生运行，不用选芯片。
- **Windows 和 Linux 只提供 x86_64 版。** Windows ARM 电脑可通过系统自带模拟运行 x64 版；Linux 暂无 ARM 版。
- 发布页上的 `checksums.sha256` 只是校验文件（见 §5）；页面底部的 "Source code" 是源代码，不是软件，别下错。

在 [最新版本](https://github.com/open-free-llm-api/openlapwing/releases/latest) 页面下载。

## 2. macOS

### 桌面版

1. 下载 `openlapwing-desktop-macos.dmg` 并打开。
2. 把 **OpenLapwing.app** 拖入 **「应用程序」（Applications）**。
3. **仅首次运行——解除 Gatekeeper 隔离属性。** OpenLapwing 是开源软件、采用 ad-hoc 签名（暂未购买 Apple 公证），首次打开会被系统拦截，提示「OpenLapwing 已损坏」或「无法验证」。文件本身没有损坏。在终端执行一次：

```bash
xattr -dr com.apple.quarantine /Applications/OpenLapwing.app
```

4. 从「应用程序」或启动台打开 OpenLapwing。仪表盘会在应用窗口中打开，OpenLapwing 同时常驻菜单栏托盘。

如果还没移入「应用程序」就先运行，请把命令中的路径换成实际位置（如 `~/Downloads/OpenLapwing.app`）。

### 无头 CLI

```bash
curl -fSL -o openlapwing-cli-macos https://github.com/open-free-llm-api/openlapwing/releases/latest/download/openlapwing-cli-macos
chmod +x ./openlapwing-cli-macos
xattr -d com.apple.quarantine ./openlapwing-cli-macos
./openlapwing-cli-macos
```

然后在浏览器打开仪表盘：`http://127.0.0.1:8399`。

## 3. Windows

### 桌面版

1. 下载 `openlapwing-desktop-windows-x64.exe`。
2. 双击即可运行——无需安装、无需解压，也不需要管理员权限。
3. **仅首次运行——SmartScreen 提示。** 开源版暂未购买商业代码签名证书，Windows 可能弹出「Windows 已保护你的电脑」。点击 **「更多信息」→「仍要运行」** 即可。

### 无头 CLI

下载 `openlapwing-cli-windows-x64.exe`，在 PowerShell 或终端中运行：

```powershell
.\openlapwing-cli-windows-x64.exe
```

然后在浏览器打开仪表盘：`http://127.0.0.1:8399`。

## 4. Linux

### 桌面版

桌面版是 `.deb` 安装包，适用于 Ubuntu、Debian、Linux Mint。用包管理器安装，WebKitGTK 运行库依赖会自动解决：

```bash
curl -fSL -O https://github.com/open-free-llm-api/openlapwing/releases/latest/download/openlapwing-desktop-linux-x64.deb
sudo apt install ./openlapwing-desktop-linux-x64.deb
```

也可以在文件管理器里双击 `.deb` 安装。装好后从应用菜单启动 **OpenLapwing**。不要只用 `dpkg -i` 安装——它不会自动下载缺失的依赖。

#### 其它发行版 — 通用 AppImage（开箱即用）

Fedora、Arch、Manjaro、openSUSE 等 **glibc 2.35+** 发行版可直接下载内置 GTK 3 与 WebKitGTK 4.1 的 AppImage：

```bash
curl -fSL -O https://github.com/open-free-llm-api/openlapwing/releases/latest/download/openlapwing-desktop-linux-x64.AppImage
chmod +x ./openlapwing-desktop-linux-x64.AppImage
./openlapwing-desktop-linux-x64.AppImage
```

若在 NVIDIA/Wayland 环境下出现闪烁或白屏，可尝试 `WEBKIT_DISABLE_DMABUF_RENDERER=1 ./openlapwing-desktop-linux-x64.AppImage`；若系统缺少 FUSE，可附加 `--appimage-extract-and-run` 运行。无桌面环境的服务器请用下面的无头 CLI。

### 无头 CLI

```bash
curl -fSL -o lapwing https://github.com/open-free-llm-api/openlapwing/releases/latest/download/openlapwing-cli-linux-x64
chmod +x ./lapwing
./lapwing
```

然后在浏览器打开仪表盘：`http://127.0.0.1:8399`。把 CLI 跑成后台服务（systemd）、SSH 隧道访问仪表盘、用 API 配置等，见 [CLI 配置指南](cli-guide.zh.md)。

## 5. 校验下载文件（可选）

```bash
curl -fSL -o checksums.sha256 https://github.com/open-free-llm-api/openlapwing/releases/latest/download/checksums.sha256
# macOS
shasum -a 256 -c checksums.sha256 --ignore-missing
# Linux
sha256sum -c checksums.sha256 --ignore-missing
```

## 6. 更新

在 [最新版本](https://github.com/open-free-llm-api/openlapwing/releases/latest) 页面下载对应系统的新文件，替换旧的应用/二进制即可。设置、服务商和密钥独立存储（见使用指南「你的数据」），更新不会丢失。桌面版和仪表盘也会在有新版本时给出应用内更新提示。

## 7. 卸载

- **桌面版**：退出 OpenLapwing 后删除应用本体（macOS：从「应用程序」删除 `OpenLapwing.app`；Windows/Linux：删除可执行文件）。
- **CLI**：停掉进程并删除二进制文件。
- **连数据一起删**：再删除 `~/.lapwing/` 目录（数据库、配置、日志与备份）。Windows 上是 `%USERPROFILE%\.lapwing\`。

## 8. 常见问题

- **macOS 提示「已损坏」或「无法验证」**——Gatekeeper 隔离所致，按 §2 执行 `xattr` 命令。这是 ad-hoc 签名开源应用的正常现象，不代表文件损坏（有疑虑可按 §5 校验）。
- **Windows SmartScreen 警告**——点「更多信息」→「仍要运行」（§3）。
- **Linux/macOS 的 CLI 提示 "Permission denied"**——CLI 文件缺执行权限：`chmod +x <文件>`（§2/§4）。
- **8399 端口被占用**——已有另一个 OpenLapwing 实例（或其他程序）在用该端口；先退出它，或给 CLI 设置 `PORT` 环境变量换端口。

## 9. 从源码构建

见 [README](../README_ZH.md) 的「从源码构建」一节——需要 Go（版本与 `go.mod` 一致）和 Node.js 20+。
