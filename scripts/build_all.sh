#!/bin/bash
set -e

DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$DIR"

echo "=========================================="
echo "Building OpenLapwing release artifacts (macOS / Windows / Linux)"
echo "=========================================="

chmod +x scripts/build_app.sh scripts/build_windows.sh scripts/build_linux.sh

echo "[0/4] Building frontend assets..."
cd web && npm run build
cd "$DIR"

echo ""
echo "[1/4] Building macOS application bundle..."
./scripts/build_app.sh --no-frontend

echo ""
echo "[2/4] Building Windows desktop binary..."
./scripts/build_windows.sh --no-frontend

echo ""
echo "[3/4] Building Linux desktop binary..."
./scripts/build_linux.sh --no-frontend

echo ""
echo "[4/4] Packaging release files and checksums..."
mkdir -p dist/release
rm -rf dist/release/*

# macOS: DMG for initial drag-to-Applications install + ditto zip for in-app self-update.
# Only run when Contents/MacOS/OpenLapwing is already assembled on a macOS host; on Linux CI,
# the macOS runner assembles Universal Mach-O via lipo, codesigns, and packages DMG + ZIP.
if [ -f "dist/OpenLapwing.app/Contents/MacOS/OpenLapwing" ]; then
  if command -v hdiutil >/dev/null 2>&1; then
    rm -rf dist/dmg-staging && mkdir -p dist/dmg-staging
    cp -R "dist/OpenLapwing.app" dist/dmg-staging/
    ln -s /Applications dist/dmg-staging/Applications
    hdiutil create -volname "OpenLapwing" -srcfolder dist/dmg-staging -ov -format UDZO "dist/release/openlapwing-desktop-macos.dmg"
    rm -rf dist/dmg-staging
  fi
  if command -v ditto >/dev/null 2>&1; then
    ditto -c -k --sequesterRsrc --keepParent "dist/OpenLapwing.app" "dist/release/openlapwing-desktop-macos.zip"
  fi
fi

# Windows: single-file executable (built-in config defaults; nothing to extract)
if [ -f "dist/windows/OpenLapwing.exe" ]; then
  cp "dist/windows/OpenLapwing.exe" "dist/release/openlapwing-desktop-windows-x64.exe"
fi

# Linux desktop ships as .deb (via nfpm from dist/linux/lapwing, see
# packaging/nfpm.yaml) and as a self-contained .AppImage (built on ubuntu-22.04
# by scripts/build_appimage.sh in .github/workflows/release.yml). The bare
# binary stays in dist/linux/ as the packaging input and is not published.

if compgen -G "dist/release/openlapwing-*" >/dev/null; then
  if command -v shasum >/dev/null 2>&1; then
    (cd dist/release && shasum -a 256 openlapwing-* > checksums.sha256 || true)
  elif command -v sha256sum >/dev/null 2>&1; then
    (cd dist/release && sha256sum openlapwing-* > checksums.sha256 || true)
  fi
fi

echo ""
echo "=========================================="
echo "Release build complete:"
echo "=========================================="
ls -lh dist/release/
