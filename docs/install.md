# OpenLapwing Installation Guide

This guide covers downloading, installing, and first-launch permissions for OpenLapwing on macOS, Windows, and Linux. For day-to-day use after installation, see the [Usage Guide](usage.md). For headless/server configuration in depth, see the [Headless CLI Configuration Guide](cli-guide.md).

**简体中文**: [安装指南（中文）](install.zh.md)

## 1. Pick ONE file for your system

Every release ships desktop apps and headless CLIs per system. All names are lowercase and follow the pattern `openlapwing-<desktop|cli>-<system>`.

| Your system | Desktop app (window + tray) | Headless CLI (terminal / server) |
|---|---|---|
| macOS | `openlapwing-desktop-macos.dmg` | `openlapwing-cli-macos` |
| Windows (x86_64) | `openlapwing-desktop-windows-x64.exe` | `openlapwing-cli-windows-x64.exe` |
| Linux (x86_64) | `openlapwing-desktop-linux-x64.deb` (Ubuntu/Debian/Mint) / `openlapwing-desktop-linux-x64.AppImage` (other distros) | `openlapwing-cli-linux-x64` |

- **Most users want the desktop app.** The CLI is a headless server: it opens no window and is driven from the terminal and the web dashboard.
- **macOS files are Universal** — one file runs natively on both Apple Silicon (M1–M4) and Intel Macs. There is nothing to choose.
- **Windows and Linux ship x86_64 builds.** Windows on ARM runs the x64 build through the built-in emulation. There is no Linux ARM build.
- `checksums.sha256` on the release page is only for verifying downloads (see §5). The "Source code" archives at the bottom of the release page are the raw source code, not the app.

Download from the [latest release](https://github.com/open-free-llm-api/openlapwing/releases/latest).

## 2. macOS

### Desktop app

1. Download `openlapwing-desktop-macos.dmg` and open it.
2. Drag **OpenLapwing.app** into **Applications**.
3. **First launch only — remove the Gatekeeper quarantine flag.** OpenLapwing is open-source and ad-hoc signed (not yet Apple-notarized), so macOS blocks the first launch with "OpenLapwing is damaged and can't be opened" or "cannot be verified". The file is not damaged. Run this once in Terminal:

```bash
xattr -dr com.apple.quarantine /Applications/OpenLapwing.app
```

4. Launch OpenLapwing from Applications or Launchpad. The dashboard opens in the app window, and OpenLapwing stays available from the menu-bar tray.

If you run it before moving it to Applications, adjust the path (e.g. `~/Downloads/OpenLapwing.app`).

### Headless CLI

```bash
curl -fSL -o openlapwing-cli-macos https://github.com/open-free-llm-api/openlapwing/releases/latest/download/openlapwing-cli-macos
chmod +x ./openlapwing-cli-macos
xattr -d com.apple.quarantine ./openlapwing-cli-macos
./openlapwing-cli-macos
```

Then open the dashboard at `http://127.0.0.1:8399`.

## 3. Windows

### Desktop app

1. Download `openlapwing-desktop-windows-x64.exe`.
2. Double-click it — there is nothing to install or extract, and no administrator rights are needed.
3. **First launch only — SmartScreen.** Because the open-source build has no commercial code-signing certificate yet, Windows may show "Windows protected your PC". Click **More info** → **Run anyway**.

### Headless CLI

Download `openlapwing-cli-windows-x64.exe` and run it from PowerShell or Terminal:

```powershell
.\openlapwing-cli-windows-x64.exe
```

Then open the dashboard at `http://127.0.0.1:8399`.

## 4. Linux

### Desktop app

The desktop app ships as a `.deb` package for Ubuntu, Debian, and Linux Mint. Install it through the package manager so the WebKitGTK runtime dependency is resolved automatically:

```bash
curl -fSL -O https://github.com/open-free-llm-api/openlapwing/releases/latest/download/openlapwing-desktop-linux-x64.deb
sudo apt install ./openlapwing-desktop-linux-x64.deb
```

You can also double-click the `.deb` in your file manager. Afterwards, launch **OpenLapwing** from your application menu. Do not install with `dpkg -i` alone — it cannot download missing dependencies.

#### Other distributions — AppImage (out of the box)

On Fedora, Arch, Manjaro, openSUSE, and other distributions with **glibc 2.35+**, use the self-contained AppImage (bundles GTK 3 and WebKitGTK 4.1):

```bash
curl -fSL -O https://github.com/open-free-llm-api/openlapwing/releases/latest/download/openlapwing-desktop-linux-x64.AppImage
chmod +x ./openlapwing-desktop-linux-x64.AppImage
./openlapwing-desktop-linux-x64.AppImage
```

If you see flickering or a blank window under NVIDIA/Wayland, try `WEBKIT_DISABLE_DMABUF_RENDERER=1 ./openlapwing-desktop-linux-x64.AppImage`. On minimal systems without FUSE, run with `--appimage-extract-and-run`. For servers without a desktop environment, use the headless CLI below.

### Headless CLI

```bash
curl -fSL -o lapwing https://github.com/open-free-llm-api/openlapwing/releases/latest/download/openlapwing-cli-linux-x64
chmod +x ./lapwing
./lapwing
```

Then open the dashboard at `http://127.0.0.1:8399`. For running the CLI as a background service (systemd), SSH dashboard tunneling, and API-based configuration, see the [Headless CLI Configuration Guide](cli-guide.md).

## 5. Verify your download (optional)

```bash
curl -fSL -o checksums.sha256 https://github.com/open-free-llm-api/openlapwing/releases/latest/download/checksums.sha256
# macOS
shasum -a 256 -c checksums.sha256 --ignore-missing
# Linux
sha256sum -c checksums.sha256 --ignore-missing
```

## 6. Updating

Download the newest file for your system from the [latest release](https://github.com/open-free-llm-api/openlapwing/releases/latest) and replace the old app/binary. Your settings, providers, and keys are stored separately (see the Usage Guide, "Your data") and survive updates. The desktop app and dashboard also surface in-app update notices when a newer release is available.

## 7. Uninstalling

- **Desktop**: quit OpenLapwing and delete the app (macOS: remove `OpenLapwing.app` from Applications; Windows/Linux: delete the executable).
- **CLI**: stop the process and delete the binary.
- **All data**: also delete the `~/.lapwing/` directory (database, config, logs, and backups). On Windows this is `%USERPROFILE%\.lapwing\`.

## 8. Troubleshooting

- **macOS says "damaged" or "cannot be verified"** — Gatekeeper quarantine; run the `xattr` command in §2. This is expected for ad-hoc signed open-source builds and does not mean the download is corrupt (verify with §5 if in doubt).
- **Windows SmartScreen warning** — click **More info** → **Run anyway** (§3).
- **Linux/macOS CLI says "Permission denied"** — the CLI file needs execute permission: `chmod +x <file>` (§2/§4).
- **Port 8399 already in use** — another OpenLapwing instance (or another app) is holding the port; quit it first, or set the `PORT` environment variable for the CLI.

## 9. Build from source

See "Build from Source" in the [README](../README.md#build-from-source) — prerequisites are Go (matching `go.mod`) and Node.js 20+.
