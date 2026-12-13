#!/usr/bin/env bash
set -euo pipefail

TAG="${1:?usage: generate_release_notes.sh <tag> [output-file]}"
OUT="${2:-dist/release/release-notes.md}"
REPO="${RELEASE_REPO:-open-free-llm-api/openlapwing}"

PREV_TAG="$(git describe --tags --abbrev=0 "${TAG}^" 2>/dev/null || true)"
SECTION="$(awk -v tag="## [${TAG}]" '
  index($0, tag) == 1 { capture=1; next }
  capture && /^## \[/ { exit }
  capture { print }
' CHANGELOG.md 2>/dev/null | sed -e '1{/^[[:space:]]*$/d;}')"

mkdir -p "$(dirname "${OUT}")"

{
  echo "## What's New in ${TAG}"
  echo ""
  if [ -n "${SECTION}" ]; then
    printf '%s\n' "${SECTION}"
  elif [ -n "${PREV_TAG}" ]; then
    git log --no-merges --pretty=format:'- %s (`%h`)' "${PREV_TAG}..${TAG}"
    echo ""
  else
    git log --no-merges -n 20 --pretty=format:'- %s (`%h`)' "${TAG}"
    echo ""
  fi

  cat <<EOF

## Quick Install (Recommended)

- **macOS / Linux**:
  \`\`\`bash
  curl -fsSL https://openlapwing.org/install.sh | sh
  \`\`\`
- **Windows (PowerShell)**:
  \`\`\`powershell
  irm https://openlapwing.org/install.ps1 | iex
  \`\`\`

## Download — pick ONE file for your system

| Your system | Download this file | How to run it |
|---|---|---|
| Windows | [openlapwing-desktop-windows-x64.exe](https://github.com/${REPO}/releases/download/${TAG}/openlapwing-desktop-windows-x64.exe) | Double-click — no install, no extraction |
| macOS | [openlapwing-desktop-macos.dmg](https://github.com/${REPO}/releases/download/${TAG}/openlapwing-desktop-macos.dmg) | Open it, drag OpenLapwing into Applications |
| Linux (Ubuntu / Debian / Mint) | [openlapwing-desktop-linux-x64.deb](https://github.com/${REPO}/releases/download/${TAG}/openlapwing-desktop-linux-x64.deb) | Double-click to install, or \`sudo apt install ./openlapwing-desktop-linux-x64.deb\` — then launch OpenLapwing from your app menu |

**Most users only need the desktop app above.** The \`openlapwing-cli-*\` files are the headless server for terminals and servers — no window opens if you run those. [checksums.sha256](https://github.com/${REPO}/releases/download/${TAG}/checksums.sha256) only verifies downloads, and the "Source code" archives at the bottom are the raw source code, not the app.

## First run — one permission step (required)

- **macOS desktop**: OpenLapwing is open-source and not Apple-notarized yet, so macOS blocks the first launch ("damaged" / "cannot be verified"). After dragging OpenLapwing into Applications, run this once in Terminal, then open the app normally:
  \`xattr -dr com.apple.quarantine /Applications/OpenLapwing.app\`
- **macOS CLI**: \`chmod +x ./openlapwing-cli-macos && xattr -d com.apple.quarantine ./openlapwing-cli-macos\`
- **Windows**: if SmartScreen says "Windows protected your PC", click **More info** → **Run anyway**. No administrator rights are needed.
- **Linux**: install the \`.deb\` with your package manager (double-click, or \`sudo apt install ./…\`) so the WebKitGTK dependency is resolved automatically — do not use \`dpkg -i\` alone, it cannot fetch dependencies. The CLI file still needs \`chmod +x\` once before running.

Official website: https://openlapwing.org · Full installation guide: [docs/install.md](https://github.com/${REPO}/blob/main/docs/install.md) · 中文说明见 [README_ZH.md](https://github.com/${REPO}/blob/main/README_ZH.md)。
EOF

  if [ -n "${PREV_TAG}" ]; then
    echo ""
    echo "**Full Changelog**: https://github.com/${REPO}/compare/${PREV_TAG}...${TAG}"
  fi
} > "${OUT}"
