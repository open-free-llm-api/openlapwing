#!/bin/bash
set -e

DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$DIR"

# shellcheck source=scripts/version.sh
source "$DIR/scripts/version.sh"
LDFLAGS="${LAPWING_LDFLAGS}"

if [ "$1" != "--no-frontend" ]; then
  echo "Building frontend assets..."
  cd web && npm run build
  cd "$DIR"
fi

mkdir -p build
HOST_OS="$(go env GOOS)"
HOST_ARCH="$(go env GOARCH)"
APP_DIR="dist/OpenLapwing.app"
rm -rf "$APP_DIR"
mkdir -p "$APP_DIR/Contents/MacOS"
mkdir -p "$APP_DIR/Contents/Resources"

if [ "$HOST_OS" = "darwin" ] && command -v lipo >/dev/null 2>&1; then
  echo "Building macOS Universal desktop binary (arm64 + amd64, v$VERSION)..."
  CGO_ENABLED=0 GOOS=darwin GOARCH=arm64 go build -ldflags="$LDFLAGS" -o "build/OpenLapwing-arm64" ./cmd/desktop
  CGO_ENABLED=0 GOOS=darwin GOARCH=amd64 go build -ldflags="$LDFLAGS" -o "build/OpenLapwing-amd64" ./cmd/desktop
  lipo -create -output "$APP_DIR/Contents/MacOS/OpenLapwing" "build/OpenLapwing-arm64" "build/OpenLapwing-amd64"
  chmod 0755 "$APP_DIR/Contents/MacOS/OpenLapwing"
elif [ "$HOST_OS" = "darwin" ]; then
  echo "Building macOS desktop binary (${HOST_ARCH}, v$VERSION)..."
  CGO_ENABLED=0 GOOS=darwin GOARCH="${HOST_ARCH}" go build -ldflags="$LDFLAGS" -o "$APP_DIR/Contents/MacOS/OpenLapwing" ./cmd/desktop
  chmod 0755 "$APP_DIR/Contents/MacOS/OpenLapwing"
else
  # Cross-compiling on Linux/Windows (e.g. CI ubuntu-latest): build both Darwin Mach-O
  # slices into dist/macos-desktop-universal/ so a macOS packaging job can lipo + codesign
  # them into OpenLapwing.app/Contents/MacOS/OpenLapwing. Never place a non-Darwin ELF/PE
  # or single-arch binary inside OpenLapwing.app.
  echo "Cross-compiling macOS desktop slices on ${HOST_OS} (darwin/arm64 + darwin/amd64, v$VERSION)..."
  rm -rf dist/macos-desktop-universal
  mkdir -p dist/macos-desktop-universal
  CGO_ENABLED=0 GOOS=darwin GOARCH=arm64 go build -ldflags="$LDFLAGS" -o "dist/macos-desktop-universal/OpenLapwing-darwin-arm64" ./cmd/desktop
  CGO_ENABLED=0 GOOS=darwin GOARCH=amd64 go build -ldflags="$LDFLAGS" -o "dist/macos-desktop-universal/OpenLapwing-darwin-amd64" ./cmd/desktop
fi

if [ -f "build/AppIcon.icns" ]; then
  cp "build/AppIcon.icns" "$APP_DIR/Contents/Resources/AppIcon.icns"
fi

cat << EOF > "$APP_DIR/Contents/Info.plist"
<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
    <key>CFBundleExecutable</key>
    <string>OpenLapwing</string>
    <key>CFBundleIconFile</key>
    <string>AppIcon</string>
    <key>CFBundleIdentifier</key>
    <string>net.freellm.lapwing</string>
    <key>CFBundleName</key>
    <string>OpenLapwing</string>
    <key>CFBundleDisplayName</key>
    <string>OpenLapwing</string>
    <key>CFBundlePackageType</key>
    <string>APPL</string>
    <key>CFBundleShortVersionString</key>
    <string>${SHORT_VERSION}</string>
    <key>CFBundleVersion</key>
    <string>${BUNDLE_BUILD}</string>
    <key>LSMinimumSystemVersion</key>
    <string>11.0</string>
    <key>NSHighResolutionCapable</key>
    <true/>
    <key>CFBundleURLTypes</key>
    <array>
        <dict>
            <key>CFBundleURLName</key>
            <string>net.freellm.lapwing</string>
            <key>CFBundleURLSchemes</key>
            <array>
                <string>lapwing</string>
            </array>
        </dict>
    </array>
</dict>
</plist>
EOF

if [ "$HOST_OS" = "darwin" ] && [ -f "$APP_DIR/Contents/MacOS/OpenLapwing" ]; then
  # Ad-hoc sign to bind CFBundleIdentifier and Info.plist so macOS retains permissions
  # and Apple Silicon AMFI permits execution.
  if command -v codesign >/dev/null 2>&1; then
    codesign --force --deep --sign - "$APP_DIR" >/dev/null 2>&1 || true
  fi

  # Remove before copying to allocate a fresh inode and avoid Apple Silicon SIGKILL (137) from cached code signatures.
  # Copy the single-arch host binary so subsequent `go build -o bin/lapwing-desktop` never rejects a universal fat binary.
  mkdir -p bin
  rm -f "bin/lapwing-desktop"
  if [ -f "build/OpenLapwing-${HOST_ARCH}" ]; then
    cp "build/OpenLapwing-${HOST_ARCH}" "bin/lapwing-desktop"
  else
    cp "$APP_DIR/Contents/MacOS/OpenLapwing" "bin/lapwing-desktop"
  fi
  rm -f "build/OpenLapwing-arm64" "build/OpenLapwing-amd64"
  echo "Build complete: dist/OpenLapwing.app"
else
  echo "Cross-build complete: dist/OpenLapwing.app skeleton + dist/macos-desktop-universal/OpenLapwing-darwin-{arm64,amd64}"
fi

