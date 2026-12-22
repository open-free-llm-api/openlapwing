#!/usr/bin/env bash
set -euo pipefail

# Build a self-contained (bundled GTK 3 + WebKitGTK 4.1) x86_64 AppImage for
# OpenLapwing on Linux (recommended build host: Ubuntu 22.04 for glibc 2.35+).
#
# Because OpenLapwing desktop uses github.com/egoist/mygo (CGO_ENABLED=0),
# shared libraries are opened at runtime via purego/dlopen rather than ELF
# DT_NEEDED entries. This script explicitly seeds those libraries plus
# WebKitGTK 4.1 helper processes, GDK-Pixbuf loaders, GIO TLS/proxy modules,
# and compiled GSettings schemas, then computes the recursive ldd closure
# while excluding host core/display/GPU libraries (glibc, libstdc++, Wayland,
# EGL/GL/DRM/Vulkan, Xcursor, xkbcommon, fontconfig/freetype) so the AppImage
# runs cleanly across Ubuntu, Debian, Fedora, Arch, Manjaro, and openSUSE.
#
# Usage:
#   scripts/build_appimage.sh [input-binary] [output-appimage]

DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$DIR"

# shellcheck source=scripts/version.sh
source "$DIR/scripts/version.sh"

INPUT_BIN="${1:-dist/linux/lapwing}"
OUTPUT_APPIMAGE="${2:-dist/release/openlapwing-desktop-linux-x64.AppImage}"
WORK_DIR="${APPIMAGE_WORK_DIR:-${DIR}/dist/appimage-build}"
case "$WORK_DIR" in
  /*) ;;
  *) WORK_DIR="${DIR}/${WORK_DIR}" ;;
esac
APPDIR="${WORK_DIR}/OpenLapwing.AppDir"
MULTIARCH="${APPIMAGE_MULTIARCH:-x86_64-linux-gnu}"
LIB_SEARCH_DIRS=(
  "/lib/${MULTIARCH}"
  "/usr/lib/${MULTIARCH}"
  "/lib64"
  "/usr/lib64"
  "/usr/lib"
)

if [ "$(uname -s)" != "Linux" ]; then
  echo "Error: build_appimage.sh must run on Linux (got $(uname -s))." >&2
  exit 1
fi

if [ "$(uname -m)" != "x86_64" ]; then
  echo "Error: build_appimage.sh currently targets x86_64 Linux (got $(uname -m))." >&2
  exit 1
fi

if [ ! -f "$INPUT_BIN" ]; then
  echo "Error: input binary not found: $INPUT_BIN" >&2
  exit 1
fi

# Libraries that must ALWAYS be loaded from the host OS:
# - glibc / core C & C++ runtimes (ABI/versioned, must match host Mesa/DRI)
# - GPU / EGL / GL / DRM / Vulkan / Wayland / X11 display stack (bundling
#   older Ubuntu 22.04 versions causes EGL crashes and cursor stack overflows
#   on newer distros such as Fedora/Arch/Ubuntu 24.04+)
# - fontconfig / freetype (read host font configuration)
# - systemd / udev / dbus core IPC
is_excluded_lib() {
  local base="$1"
  case "$base" in
    ld-linux*.so*|\
    libc.so.*|\
    libm.so.*|\
    libdl.so.*|\
    libpthread.so.*|\
    librt.so.*|\
    libresolv.so.*|\
    libutil.so.*|\
    libanl.so.*|\
    libmvec.so.*|\
    libBrokenLocale.so.*|\
    libnss_*.so*|\
    libgcc_s.so.*|\
    libstdc++.so.*|\
    libEGL*.so*|\
    libGL.so.*|\
    libGLX*.so*|\
    libGLES*.so*|\
    libGLdispatch*.so*|\
    libOpenGL*.so*|\
    libgbm*.so*|\
    libdrm*.so*|\
    libvulkan*.so*|\
    libwayland-*.so*|\
    libXcursor.so.*|\
    libxkbcommon*.so*|\
    libX11*.so*|\
    libxcb*.so*|\
    libXext.so.*|\
    libXfixes.so.*|\
    libXi.so.*|\
    libXrandr.so.*|\
    libXrender.so.*|\
    libXinerama.so.*|\
    libXdamage.so.*|\
    libXcomposite.so.*|\
    libXau.so.*|\
    libXdmcp.so.*|\
    libSM.so.*|\
    libICE.so.*|\
    libfontconfig.so.*|\
    libfreetype.so.*|\
    libexpat.so.*|\
    libz.so.*|\
    libuuid.so.*|\
    libasound.so.*|\
    libdbus-1.so.*|\
    libsystemd.so.*|\
    libudev.so.*)
      return 0
      ;;
  esac
  return 1
}

find_lib() {
  local soname="$1"
  local d candidate
  for d in "${LIB_SEARCH_DIRS[@]}"; do
    candidate="${d}/${soname}"
    if [ -e "$candidate" ]; then
      readlink -f "$candidate"
      return 0
    fi
  done
  return 1
}

copy_lib_and_deps() {
  local seed="$1"
  local real_path base dest dep_line dep_path dep_name dep_base dep_dest
  local queue=("$seed")
  local head=0

  while [ "$head" -lt "${#queue[@]}" ]; do
    local current="${queue[$head]}"
    head=$((head + 1))

    if [ ! -e "$current" ]; then
      continue
    fi
    real_path="$(readlink -f "$current")"
    base="$(basename "$current")"

    # Record canonical filenames from seed or ldd resolution
    if [ -n "${SEEN_PATHS[$real_path]:-}" ]; then
      continue
    fi
    SEEN_PATHS["$real_path"]=1

    # Skip host-provided libraries when not explicitly forced by path inside AppDir
    if [[ "$current" != "${APPDIR}"/* ]] && is_excluded_lib "$base"; then
      continue
    fi

    if [[ "$current" != "${APPDIR}"/* ]]; then
      dest="${APPDIR}/usr/lib/${base}"
      if [ ! -e "$dest" ]; then
        cp -L "$real_path" "$dest"
        chmod 0755 "$dest" 2>/dev/null || true
      fi
    fi

    while IFS= read -r dep_line; do
      dep_path="$(echo "$dep_line" | awk '/=> \// { print $3 }')"
      [ -z "$dep_path" ] && continue
      [ -e "$dep_path" ] || continue
      dep_name="$(echo "$dep_line" | awk '{ print $1 }')"
      dep_base="$(basename "$dep_name")"
      if is_excluded_lib "$dep_base"; then
        continue
      fi
      dep_dest="${APPDIR}/usr/lib/${dep_base}"
      if [ ! -e "$dep_dest" ]; then
        cp -L "$dep_path" "$dep_dest"
        chmod 0755 "$dep_dest" 2>/dev/null || true
        queue+=("$dep_dest")
      fi
      # Track real target so we don't re-scan identical files
      SEEN_PATHS["$(readlink -f "$dep_path")"]=1
    done < <(ldd "$current" 2>/dev/null || true)
  done
}

echo "Preparing AppDir at ${APPDIR} (v${VERSION})..."
rm -rf "$WORK_DIR"
mkdir -p \
  "${APPDIR}/usr/bin" \
  "${APPDIR}/usr/lib" \
  "${APPDIR}/usr/lib/${MULTIARCH}/webkit2gtk-4.1/injected-bundle" \
  "${APPDIR}/usr/lib/gdk-pixbuf-2.0/loaders" \
  "${APPDIR}/usr/lib/gio/modules" \
  "${APPDIR}/usr/share/glib-2.0/schemas" \
  "${APPDIR}/usr/share/icons/hicolor/512x512/apps" \
  "${APPDIR}/usr/share/applications"

# Main executable
cp "$INPUT_BIN" "${APPDIR}/usr/bin/lapwing-desktop"
chmod 0755 "${APPDIR}/usr/bin/lapwing-desktop"

# Icon
ICON_SRC=""
if [ -f "build/app_icon_linux_512.png" ]; then
  ICON_SRC="build/app_icon_linux_512.png"
elif [ -f "build/app_icon_512.png" ]; then
  ICON_SRC="build/app_icon_512.png"
fi
if [ -z "$ICON_SRC" ]; then
  echo "Error: Linux app icon not found under build/." >&2
  exit 1
fi
cp "$ICON_SRC" "${APPDIR}/lapwing.png"
cp "$ICON_SRC" "${APPDIR}/usr/share/icons/hicolor/512x512/apps/lapwing.png"
ln -sf lapwing.png "${APPDIR}/.DirIcon"

# Desktop entry (AppImage requires bare Exec name, not /usr/bin/...)
cat <<EOF > "${APPDIR}/lapwing.desktop"
[Desktop Entry]
Type=Application
Name=OpenLapwing
Comment=Local Multi-Protocol AI Gateway for Coding Agents
Exec=lapwing-desktop %u
Icon=lapwing
Terminal=false
Categories=Development;Utility;
MimeType=x-scheme-handler/lapwing;
StartupNotify=true
StartupWMClass=Lapwing
X-AppImage-Version=${VERSION}
EOF
cp "${APPDIR}/lapwing.desktop" "${APPDIR}/usr/share/applications/lapwing.desktop"

if command -v desktop-file-validate >/dev/null 2>&1; then
  desktop-file-validate "${APPDIR}/lapwing.desktop"
fi

# Required runtime libraries dynamically dlopened by mygo (purego)
REQUIRED_SONAMES=(
  "libglib-2.0.so.0"
  "libgobject-2.0.so.0"
  "libgio-2.0.so.0"
  "libgmodule-2.0.so.0"
  "libgthread-2.0.so.0"
  "libgdk-3.so.0"
  "libgtk-3.so.0"
  "libcairo.so.2"
  "libcairo-gobject.so.2"
  "libgdk_pixbuf-2.0.so.0"
  "libwebkit2gtk-4.1.so.0"
  "libjavascriptcoregtk-4.1.so.0"
  "libsoup-3.0.so.0"
  "libpango-1.0.so.0"
  "libpangocairo-1.0.so.0"
  "libpangoft2-1.0.so.0"
  "libatk-1.0.so.0"
  "libatk-bridge-2.0.so.0"
)

# Optional libraries dlopened by mygo for tray icons, dbusmenu, secrets, GL
OPTIONAL_SONAMES=(
  "libayatana-appindicator3.so.1"
  "libdbusmenu-gtk3.so.4"
  "libdbusmenu-glib.so.4"
  "libsecret-1.so.0"
  "libepoxy.so.0"
  "libnotify.so.4"
)

declare -A SEEN_PATHS=()

echo "Bundling required GTK 3 & WebKitGTK 4.1 libraries..."
for soname in "${REQUIRED_SONAMES[@]}"; do
  lib_path="$(find_lib "$soname" || true)"
  if [ -z "$lib_path" ]; then
    echo "Error: required library not found: ${soname}" >&2
    exit 1
  fi
  cp -L "$lib_path" "${APPDIR}/usr/lib/${soname}"
  chmod 0755 "${APPDIR}/usr/lib/${soname}" 2>/dev/null || true
  copy_lib_and_deps "${APPDIR}/usr/lib/${soname}"
done

for soname in "${OPTIONAL_SONAMES[@]}"; do
  lib_path="$(find_lib "$soname" || true)"
  if [ -n "$lib_path" ]; then
    cp -L "$lib_path" "${APPDIR}/usr/lib/${soname}"
    chmod 0755 "${APPDIR}/usr/lib/${soname}" 2>/dev/null || true
    copy_lib_and_deps "${APPDIR}/usr/lib/${soname}"
  else
    echo "Warning: optional library not found, skipping: ${soname}" >&2
  fi
done

# WebKitGTK 4.1 subprocess helpers and injected bundle
WEBKIT_SRC=""
for candidate in \
  "/usr/lib/${MULTIARCH}/webkit2gtk-4.1" \
  "/usr/libexec/webkit2gtk-4.1" \
  "/usr/lib64/webkit2gtk-4.1"; do
  if [ -d "$candidate" ]; then
    WEBKIT_SRC="$candidate"
    break
  fi
done
if [ -z "$WEBKIT_SRC" ]; then
  echo "Error: webkit2gtk-4.1 helper directory not found." >&2
  exit 1
fi

echo "Bundling WebKitGTK 4.1 helpers from ${WEBKIT_SRC}..."
WEBKIT_DST="${APPDIR}/usr/lib/${MULTIARCH}/webkit2gtk-4.1"
for helper in WebKitWebProcess WebKitNetworkProcess WebKitGPUProcess; do
  if [ -f "${WEBKIT_SRC}/${helper}" ]; then
    cp -L "${WEBKIT_SRC}/${helper}" "${WEBKIT_DST}/${helper}"
    chmod 0755 "${WEBKIT_DST}/${helper}"
    copy_lib_and_deps "${WEBKIT_DST}/${helper}"
  fi
done
if [ ! -f "${WEBKIT_DST}/WebKitWebProcess" ]; then
  echo "Error: WebKitWebProcess not found in ${WEBKIT_SRC}." >&2
  exit 1
fi
if [ -f "${WEBKIT_SRC}/injected-bundle/libwebkit2gtkinjectedbundle.so" ]; then
  cp -L "${WEBKIT_SRC}/injected-bundle/libwebkit2gtkinjectedbundle.so" \
    "${WEBKIT_DST}/injected-bundle/libwebkit2gtkinjectedbundle.so"
  chmod 0755 "${WEBKIT_DST}/injected-bundle/libwebkit2gtkinjectedbundle.so"
  copy_lib_and_deps "${WEBKIT_DST}/injected-bundle/libwebkit2gtkinjectedbundle.so"
fi

# Patch hardcoded WebKitGTK helper/bundle directory inside bundled binaries.
# Release builds of WebKitGTK (ENABLE_DEVELOPER_MODE=OFF, as shipped by Ubuntu 22.04)
# ignore WEBKIT_EXEC_PATH and WEBKIT_INJECTED_BUNDLE_PATH completely, so without
# rewriting PKGLIBEXECDIR/PKGLIBDIR the AppImage crashes with SIGTRAP on distros
# that lack /usr/lib/<multiarch>/webkit2gtk-4.1 (e.g. Arch/CachyOS, Fedora, openSUSE).
# Replacing "/usr/lib/" (9 bytes) with "././/lib/" (9 bytes) preserves every ELF
# offset; AppRun switches cwd to "${HERE}/usr" right before exec.
WEBKIT_PATCH_OLD="/usr/lib/${MULTIARCH}/webkit2gtk-4.1"
WEBKIT_PATCH_NEW="././/lib/${MULTIARCH}/webkit2gtk-4.1"
if [ "$WEBKIT_SRC" != "$WEBKIT_PATCH_OLD" ]; then
  echo "Error: unsupported WebKitGTK helper layout '${WEBKIT_SRC}' (expected '${WEBKIT_PATCH_OLD}' for exact-length relocation)." >&2
  exit 1
fi
if ! command -v python3 >/dev/null 2>&1; then
  echo "Error: python3 is required to relocate WebKitGTK helper paths." >&2
  exit 1
fi
echo "Relocating WebKitGTK paths: ${WEBKIT_PATCH_OLD} -> ${WEBKIT_PATCH_NEW}..."
python3 - "$WEBKIT_PATCH_OLD" "$WEBKIT_PATCH_NEW" \
  "${APPDIR}/usr/lib/libwebkit2gtk-4.1.so.0" \
  "${WEBKIT_DST}/WebKitWebProcess" \
  "${WEBKIT_DST}/WebKitNetworkProcess" \
  "${WEBKIT_DST}/WebKitGPUProcess" \
  "${WEBKIT_DST}/injected-bundle/libwebkit2gtkinjectedbundle.so" <<'PY'
import os
import re
import sys

old = sys.argv[1].encode("ascii")
new = sys.argv[2].encode("ascii")
targets = sys.argv[3:]
libwebkit = targets[0]

if len(old) != len(new):
    raise SystemExit(f"Error: replacement length mismatch ({len(old)} != {len(new)})")

total_replacements = 0
libwebkit_replacements = 0
for path in targets:
    if not os.path.isfile(path):
        continue
    with open(path, "rb") as f:
        data = f.read()
    count = data.count(old)
    if count > 0:
        patched = data.replace(old, new)
        with open(path, "wb") as f:
            f.write(patched)
        data = patched
        total_replacements += count
        if path == libwebkit:
            libwebkit_replacements = count
        print(f"  patched {count} occurrence(s) in {os.path.basename(path)}")
    if old in data:
        raise SystemExit(f"Error: unpatched path still present in {path}")

if libwebkit_replacements == 0:
    raise SystemExit(f"Error: expected at least 1 occurrence of {old.decode()} in {libwebkit}")

with open(libwebkit, "rb") as f:
    lib_data = f.read()
if new not in lib_data:
    raise SystemExit(f"Error: relocated path {new.decode()} missing from {libwebkit}")

# Surface any other /usr/...webkit2gtk-4.1... strings in build logs for visibility.
leftover = sorted(set(re.findall(rb"/usr/[^\x00\"'\s]*webkit2gtk-4\.1[^\x00\"'\s]*", lib_data)))
if leftover:
    print("Warning: remaining /usr/*webkit2gtk-4.1* strings in libwebkit2gtk-4.1.so.0:", file=sys.stderr)
    for item in leftover:
        print(f"  {item.decode('utf-8', errors='replace')}", file=sys.stderr)

print(f"  total relocated occurrences: {total_replacements}")
PY

# GDK-Pixbuf loaders (PNG/SVG/JPEG/etc.) + portable cache template
PIXBUF_LOADERS_SRC="$(find "/usr/lib/${MULTIARCH}/gdk-pixbuf-2.0" -type d -name loaders 2>/dev/null | head -n 1 || true)"
if [ -n "$PIXBUF_LOADERS_SRC" ]; then
  echo "Bundling GDK-Pixbuf loaders from ${PIXBUF_LOADERS_SRC}..."
  for loader in "${PIXBUF_LOADERS_SRC}"/*.so; do
    [ -f "$loader" ] || continue
    cp -L "$loader" "${APPDIR}/usr/lib/gdk-pixbuf-2.0/loaders/"
    chmod 0755 "${APPDIR}/usr/lib/gdk-pixbuf-2.0/loaders/$(basename "$loader")"
    copy_lib_and_deps "${APPDIR}/usr/lib/gdk-pixbuf-2.0/loaders/$(basename "$loader")"
  done
  QUERY_LOADERS="$(find "/usr/lib/${MULTIARCH}/gdk-pixbuf-2.0" \( -type f -o -type l \) -name gdk-pixbuf-query-loaders 2>/dev/null | head -n 1 || true)"
  if [ -n "$QUERY_LOADERS" ]; then
    "$QUERY_LOADERS" "${APPDIR}/usr/lib/gdk-pixbuf-2.0/loaders"/*.so \
      | sed "s|${APPDIR}|@APPDIR@|g" \
      > "${APPDIR}/usr/lib/gdk-pixbuf-2.0/loaders.cache.in"
  fi
fi

# GIO modules (TLS/HTTPS & proxy support)
GIO_MODULES_SRC="/usr/lib/${MULTIARCH}/gio/modules"
if [ -d "$GIO_MODULES_SRC" ]; then
  echo "Bundling GIO modules from ${GIO_MODULES_SRC}..."
  for mod in libgiognutls.so libgiolibproxy.so libgioenvironmentproxy.so libgiognomeproxy.so; do
    if [ -f "${GIO_MODULES_SRC}/${mod}" ]; then
      cp -L "${GIO_MODULES_SRC}/${mod}" "${APPDIR}/usr/lib/gio/modules/${mod}"
      chmod 0755 "${APPDIR}/usr/lib/gio/modules/${mod}"
      copy_lib_and_deps "${APPDIR}/usr/lib/gio/modules/${mod}"
    fi
  done
fi

# Compiled GSettings schemas (prevents GLib abort when host schemas differ)
if [ -d "/usr/share/glib-2.0/schemas" ] && command -v glib-compile-schemas >/dev/null 2>&1; then
  echo "Compiling bundled GSettings schemas..."
  cp -a /usr/share/glib-2.0/schemas/*.xml "${APPDIR}/usr/share/glib-2.0/schemas/" 2>/dev/null || true
  cp -a /usr/share/glib-2.0/schemas/*.override "${APPDIR}/usr/share/glib-2.0/schemas/" 2>/dev/null || true
  glib-compile-schemas "${APPDIR}/usr/share/glib-2.0/schemas"
fi

# Ensure bundled libraries resolve sibling libs via $ORIGIN when patchelf is present
if command -v patchelf >/dev/null 2>&1; then
  echo "Setting RPATH on bundled libraries and WebKitGTK helpers..."
  for so in "${APPDIR}/usr/lib"/*.so*; do
    [ -f "$so" ] && [ ! -L "$so" ] || continue
    patchelf --set-rpath '$ORIGIN' "$so" 2>/dev/null || true
  done
  for helper in "${WEBKIT_DST}"/WebKit*; do
    [ -f "$helper" ] || continue
    patchelf --set-rpath '$ORIGIN/../..' "$helper" 2>/dev/null || true
  done
  if [ -f "${WEBKIT_DST}/injected-bundle/libwebkit2gtkinjectedbundle.so" ]; then
    patchelf --set-rpath '$ORIGIN/../../..' "${WEBKIT_DST}/injected-bundle/libwebkit2gtkinjectedbundle.so" 2>/dev/null || true
  fi
  for mod in "${APPDIR}/usr/lib/gio/modules"/*.so; do
    [ -f "$mod" ] || continue
    patchelf --set-rpath '$ORIGIN/../..' "$mod" 2>/dev/null || true
  done
  for loader in "${APPDIR}/usr/lib/gdk-pixbuf-2.0/loaders"/*.so; do
    [ -f "$loader" ] || continue
    patchelf --set-rpath '$ORIGIN/../..' "$loader" 2>/dev/null || true
  done
fi

# Verify no excluded host display/runtime libs accidentally slipped into usr/lib
echo "Verifying host-library exclusions..."
for f in "${APPDIR}/usr/lib"/*; do
  [ -f "$f" ] || continue
  base="$(basename "$f")"
  if is_excluded_lib "$base"; then
    echo "Error: excluded host library found in AppDir: ${base}" >&2
    exit 1
  fi
done

# Verify WebKitGTK/GTK dynamic closure has no missing libraries
echo "Verifying shared library closure..."
CHECK_TARGETS=(
  "${APPDIR}/usr/lib/libwebkit2gtk-4.1.so.0"
  "${APPDIR}/usr/lib/libgtk-3.so.0"
  "${WEBKIT_DST}/WebKitWebProcess"
  "${WEBKIT_DST}/WebKitNetworkProcess"
  "${WEBKIT_DST}/WebKitGPUProcess"
  "${WEBKIT_DST}/injected-bundle/libwebkit2gtkinjectedbundle.so"
)
for extra_so in "${APPDIR}/usr/lib/gio/modules"/*.so "${APPDIR}/usr/lib/gdk-pixbuf-2.0/loaders"/*.so; do
  [ -f "$extra_so" ] && CHECK_TARGETS+=("$extra_so")
done
MISSING_COUNT=0
for check_target in "${CHECK_TARGETS[@]}"; do
  [ -f "$check_target" ] || continue
  MISSING_LINES="$(LD_LIBRARY_PATH="${APPDIR}/usr/lib" ldd "$check_target" 2>/dev/null | grep 'not found' || true)"
  if [ -n "$MISSING_LINES" ]; then
    echo "Error: unresolved shared libraries for $(basename "$check_target"):" >&2
    echo "$MISSING_LINES" >&2
    MISSING_COUNT=$((MISSING_COUNT + 1))
  fi
done
if [ "$MISSING_COUNT" -gt 0 ]; then
  exit 1
fi

# Write AppRun launcher
cat <<EOF > "${APPDIR}/AppRun"
#!/usr/bin/env bash
set -euo pipefail

HERE="\$(dirname "\$(readlink -f "\$0")")"

# Save original host env vars modified by AppRun so child tools (e.g. xdg-open,
# browser, terminal emulators, coding agents, and system utilities) do not
# inherit bundled Ubuntu 22.04 libraries or GTK/GIO/Pixbuf module paths.
export LAPWING_ORIG_LD_LIBRARY_PATH="\${LD_LIBRARY_PATH:-}"
export LAPWING_ORIG_LD_LIBRARY_PATH_SET="\${LD_LIBRARY_PATH+1}"
export LAPWING_ORIG_XDG_DATA_DIRS="\${XDG_DATA_DIRS:-}"
export LAPWING_ORIG_XDG_DATA_DIRS_SET="\${XDG_DATA_DIRS+1}"
export LAPWING_ORIG_GSETTINGS_SCHEMA_DIR="\${GSETTINGS_SCHEMA_DIR:-}"
export LAPWING_ORIG_GSETTINGS_SCHEMA_DIR_SET="\${GSETTINGS_SCHEMA_DIR+1}"
export LAPWING_ORIG_GIO_MODULE_DIR="\${GIO_MODULE_DIR:-}"
export LAPWING_ORIG_GIO_MODULE_DIR_SET="\${GIO_MODULE_DIR+1}"
export LAPWING_ORIG_GDK_PIXBUF_MODULEDIR="\${GDK_PIXBUF_MODULEDIR:-}"
export LAPWING_ORIG_GDK_PIXBUF_MODULEDIR_SET="\${GDK_PIXBUF_MODULEDIR+1}"
export LAPWING_ORIG_GDK_PIXBUF_MODULE_FILE="\${GDK_PIXBUF_MODULE_FILE:-}"
export LAPWING_ORIG_GDK_PIXBUF_MODULE_FILE_SET="\${GDK_PIXBUF_MODULE_FILE+1}"

export LD_LIBRARY_PATH="\${HERE}/usr/lib\${LD_LIBRARY_PATH:+:\${LD_LIBRARY_PATH}}"
export WEBKIT_EXEC_PATH="\${HERE}/usr/lib/${MULTIARCH}/webkit2gtk-4.1"
export WEBKIT_INJECTED_BUNDLE_PATH="\${HERE}/usr/lib/${MULTIARCH}/webkit2gtk-4.1/injected-bundle"
export GSETTINGS_SCHEMA_DIR="\${HERE}/usr/share/glib-2.0/schemas"
export GIO_MODULE_DIR="\${HERE}/usr/lib/gio/modules"
export XDG_DATA_DIRS="\${XDG_DATA_DIRS:-/usr/local/share:/usr/share}:\${HERE}/usr/share"

if [ -d "\${HERE}/usr/lib/gdk-pixbuf-2.0/loaders" ]; then
  export GDK_PIXBUF_MODULEDIR="\${HERE}/usr/lib/gdk-pixbuf-2.0/loaders"
fi
if [ -f "\${HERE}/usr/lib/gdk-pixbuf-2.0/loaders.cache.in" ]; then
  CACHE_DIR="\${XDG_CACHE_HOME:-\${HOME:-/tmp}/.cache}/openlapwing"
  mkdir -p "\${CACHE_DIR}" 2>/dev/null || true
  if [ -d "\${CACHE_DIR}" ] && [ -w "\${CACHE_DIR}" ]; then
    TMP_CACHE="\${CACHE_DIR}/gdk-pixbuf-loaders.cache.\$\$"
    if APPDIR_VALUE="\${HERE}" awk 'BEGIN { tok="@APPDIR@"; val=ENVIRON["APPDIR_VALUE"]; n=length(tok) } { out=""; s=\$0; while ((i=index(s,tok))>0) { out=out substr(s,1,i-1) val; s=substr(s,i+n) } print out s }' \
      "\${HERE}/usr/lib/gdk-pixbuf-2.0/loaders.cache.in" > "\${TMP_CACHE}" \
      && mv -f "\${TMP_CACHE}" "\${CACHE_DIR}/gdk-pixbuf-loaders.cache"; then
      export GDK_PIXBUF_MODULE_FILE="\${CACHE_DIR}/gdk-pixbuf-loaders.cache"
    else
      rm -f "\${TMP_CACHE}" 2>/dev/null || true
    fi
  fi
fi

# Preserve WebKitGTK sandboxing when host bwrap works with this AppImage mount;
# fall back cleanly when bwrap/xdg-dbus-proxy is missing or blocked (e.g.,
# Ubuntu 24.04 AppArmor unprivileged userns restrictions or FUSE bind mounts).
if [ -z "\${WEBKIT_DISABLE_SANDBOX_THIS_IS_DANGEROUS+x}" ]; then
  if ! command -v bwrap >/dev/null 2>&1 || ! command -v xdg-dbus-proxy >/dev/null 2>&1; then
    export WEBKIT_DISABLE_SANDBOX_THIS_IS_DANGEROUS=1
  elif [ -n "\${LAPWING_ORIG_LD_LIBRARY_PATH_SET}" ]; then
    if ! env LD_LIBRARY_PATH="\${LAPWING_ORIG_LD_LIBRARY_PATH}" bwrap --unshare-user --ro-bind / / --ro-bind "\${HERE}" "\${HERE}" -- "\$(command -v true || echo /bin/true)" >/dev/null 2>&1; then
      export WEBKIT_DISABLE_SANDBOX_THIS_IS_DANGEROUS=1
    fi
  elif ! env -u LD_LIBRARY_PATH bwrap --unshare-user --ro-bind / / --ro-bind "\${HERE}" "\${HERE}" -- "\$(command -v true || echo /bin/true)" >/dev/null 2>&1; then
    export WEBKIT_DISABLE_SANDBOX_THIS_IS_DANGEROUS=1
  fi
fi

# WebKitGTK release builds ignore WEBKIT_EXEC_PATH / WEBKIT_INJECTED_BUNDLE_PATH
# and spawn helpers from the patched relative path ././/lib/${MULTIARCH}/webkit2gtk-4.1.
# Run with cwd=\${HERE}/usr so those relative paths resolve inside the AppImage.
cd "\${HERE}/usr"
exec "\${HERE}/usr/bin/lapwing-desktop" "\$@"
EOF
chmod 0755 "${APPDIR}/AppRun"

# Resolve or download appimagetool
APPIMAGETOOL="${APPIMAGETOOL:-}"
if [ -z "$APPIMAGETOOL" ]; then
  if command -v appimagetool >/dev/null 2>&1; then
    APPIMAGETOOL="$(command -v appimagetool)"
  else
    APPIMAGETOOL="${WORK_DIR}/appimagetool-x86_64.AppImage"
    echo "Downloading appimagetool..."
    curl -fSL --retry 3 --retry-delay 2 -o "$APPIMAGETOOL" \
      "https://github.com/AppImage/appimagetool/releases/download/continuous/appimagetool-x86_64.AppImage"
    chmod 0755 "$APPIMAGETOOL"
  fi
fi

mkdir -p "$(dirname "$OUTPUT_APPIMAGE")"
rm -f "$OUTPUT_APPIMAGE"

echo "Packing AppImage -> ${OUTPUT_APPIMAGE}..."
ARCH=x86_64 APPIMAGE_EXTRACT_AND_RUN=1 "$APPIMAGETOOL" --no-appstream "$APPDIR" "$OUTPUT_APPIMAGE"
chmod 0755 "$OUTPUT_APPIMAGE"

ls -lh "$OUTPUT_APPIMAGE"
echo "AppImage build complete: ${OUTPUT_APPIMAGE}"
