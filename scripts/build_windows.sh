#!/bin/bash
set -e

DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$DIR"

# shellcheck source=scripts/version.sh
source "$DIR/scripts/version.sh"
LDFLAGS="-H windowsgui ${LAPWING_LDFLAGS}"

if [ "$1" != "--no-frontend" ]; then
  echo "Building frontend assets..."
  cd web && npm run build
  cd "$DIR"
fi

echo "Building Windows desktop binary (x86_64, v$VERSION)..."
rm -rf dist/windows
mkdir -p dist/windows

# Refresh Windows PE resource (.syso: embedded app icon, DPI manifest, version info) when go-winres is available.
if [ -f "packaging/winres/winres.json" ]; then
  WINRES_VER="$(echo "$VERSION" | sed -E 's/^v//; s/-.*$//')"
  if command -v go-winres >/dev/null 2>&1; then
    go-winres make --in packaging/winres/winres.json --out cmd/desktop/rsrc --arch amd64 --product-version "$WINRES_VER" --file-version "$WINRES_VER"
  elif [ ! -f "cmd/desktop/rsrc_windows_amd64.syso" ]; then
    go run github.com/tc-hib/go-winres@v0.3.3 make --in packaging/winres/winres.json --out cmd/desktop/rsrc --arch amd64 --product-version "$WINRES_VER" --file-version "$WINRES_VER"
  fi
fi

CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go build -ldflags="$LDFLAGS" -o "dist/windows/OpenLapwing.exe" ./cmd/desktop

if [ -f "build/test.ico" ]; then
  cp "build/test.ico" "dist/windows/openlapwing.ico"
elif [ -f "build/icons/icon.ico" ]; then
  cp "build/icons/icon.ico" "dist/windows/openlapwing.ico"
fi

# Strip local machine fields from bundled config template.
grep -Ev '^[[:space:]]*project_id[[:space:]]*=' config.toml > "dist/windows/config.toml"

echo "Windows build complete: dist/windows/OpenLapwing.exe"

