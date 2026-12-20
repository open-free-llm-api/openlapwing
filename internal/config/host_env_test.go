package config

import (
	"strings"
	"testing"
)

func TestSanitizedHostEnvForOS(t *testing.T) {
	// Non-Linux always returns nil.
	if got := SanitizedHostEnvForOS([]string{"APPIMAGE=/tmp/app.AppImage", "LD_LIBRARY_PATH=/tmp/mount/usr/lib"}, "darwin"); got != nil {
		t.Fatalf("expected nil on darwin, got %v", got)
	}
	// Non-AppImage Linux returns nil.
	if got := SanitizedHostEnvForOS([]string{"PATH=/usr/bin", "LD_LIBRARY_PATH=/opt/lib"}, "linux"); got != nil {
		t.Fatalf("expected nil when APPIMAGE is unset, got %v", got)
	}

	// AppImage with originally unset host vars strips all AppRun-injected env vars.
	envUnset := []string{
		"PATH=/usr/bin",
		"APPIMAGE=/home/user/OpenLapwing.AppImage",
		"LD_LIBRARY_PATH=/tmp/.mount_abc/usr/lib",
		"WEBKIT_EXEC_PATH=/tmp/.mount_abc/usr/lib/x86_64-linux-gnu/webkit2gtk-4.1",
		"WEBKIT_INJECTED_BUNDLE_PATH=/tmp/.mount_abc/usr/lib/x86_64-linux-gnu/webkit2gtk-4.1/injected-bundle",
		"GSETTINGS_SCHEMA_DIR=/tmp/.mount_abc/usr/share/glib-2.0/schemas",
		"GIO_MODULE_DIR=/tmp/.mount_abc/usr/lib/gio/modules",
		"GDK_PIXBUF_MODULEDIR=/tmp/.mount_abc/usr/lib/gdk-pixbuf-2.0/loaders",
		"GDK_PIXBUF_MODULE_FILE=/home/user/.cache/openlapwing/gdk-pixbuf-loaders.cache",
		"XDG_DATA_DIRS=/usr/share:/tmp/.mount_abc/usr/share",
		"LAPWING_ORIG_LD_LIBRARY_PATH=",
		"LAPWING_ORIG_LD_LIBRARY_PATH_SET=",
		"LAPWING_ORIG_XDG_DATA_DIRS=",
		"LAPWING_ORIG_XDG_DATA_DIRS_SET=",
	}
	gotUnset := SanitizedHostEnvForOS(envUnset, "linux")
	if gotUnset == nil {
		t.Fatal("expected sanitized env slice for Linux AppImage")
	}
	for _, entry := range gotUnset {
		for _, forbidden := range []string{
			"LD_LIBRARY_PATH=",
			"WEBKIT_EXEC_PATH=",
			"WEBKIT_INJECTED_BUNDLE_PATH=",
			"GSETTINGS_SCHEMA_DIR=",
			"GIO_MODULE_DIR=",
			"GDK_PIXBUF_MODULEDIR=",
			"GDK_PIXBUF_MODULE_FILE=",
			"XDG_DATA_DIRS=",
			"LAPWING_ORIG_",
		} {
			if strings.HasPrefix(entry, forbidden) {
				t.Fatalf("unexpected AppImage env var leaked: %q", entry)
			}
		}
	}

	// AppImage with originally set host vars restores them accurately.
	envRestored := []string{
		"PATH=/usr/bin",
		"APPIMAGE=/home/user/OpenLapwing.AppImage",
		"LD_LIBRARY_PATH=/tmp/.mount_abc/usr/lib:/opt/host/lib",
		"XDG_DATA_DIRS=/var/lib/flatpak/exports/share:/usr/share:/tmp/.mount_abc/usr/share",
		"GIO_MODULE_DIR=/tmp/.mount_abc/usr/lib/gio/modules",
		"LAPWING_ORIG_LD_LIBRARY_PATH=/opt/host/lib",
		"LAPWING_ORIG_LD_LIBRARY_PATH_SET=1",
		"LAPWING_ORIG_XDG_DATA_DIRS=/var/lib/flatpak/exports/share:/usr/share",
		"LAPWING_ORIG_XDG_DATA_DIRS_SET=1",
		"LAPWING_ORIG_GIO_MODULE_DIR=/custom/gio",
		"LAPWING_ORIG_GIO_MODULE_DIR_SET=1",
	}
	gotRestored := SanitizedHostEnvForOS(envRestored, "linux")
	gotMap := make(map[string]string, len(gotRestored))
	for _, entry := range gotRestored {
		k, v, _ := strings.Cut(entry, "=")
		gotMap[k] = v
	}
	if gotMap["LD_LIBRARY_PATH"] != "/opt/host/lib" {
		t.Fatalf("LD_LIBRARY_PATH = %q, want /opt/host/lib", gotMap["LD_LIBRARY_PATH"])
	}
	if gotMap["XDG_DATA_DIRS"] != "/var/lib/flatpak/exports/share:/usr/share" {
		t.Fatalf("XDG_DATA_DIRS = %q, want restored host value", gotMap["XDG_DATA_DIRS"])
	}
	if gotMap["GIO_MODULE_DIR"] != "/custom/gio" {
		t.Fatalf("GIO_MODULE_DIR = %q, want /custom/gio", gotMap["GIO_MODULE_DIR"])
	}
	if _, ok := gotMap["LAPWING_ORIG_LD_LIBRARY_PATH"]; ok {
		t.Fatal("helper var LAPWING_ORIG_LD_LIBRARY_PATH should be stripped")
	}
}

func TestResolveLaunchAtLoginExecutableAppImage(t *testing.T) {
	mountBin := "/tmp/.mount_OpenLaXYZ/usr/bin/lapwing-desktop"
	appImagePath := "/home/user/Applications/openlapwing-desktop-linux-x64.AppImage"

	if got := resolveLaunchAtLoginExecutable(mountBin, "linux", appImagePath); got != appImagePath {
		t.Fatalf("linux AppImage autostart exe = %q, want %q", got, appImagePath)
	}
	if got := resolveLaunchAtLoginExecutable("/usr/bin/lapwing-desktop", "linux", ""); got != "/usr/bin/lapwing-desktop" {
		t.Fatalf("linux .deb autostart exe = %q, want /usr/bin/lapwing-desktop", got)
	}
	if got := resolveLaunchAtLoginExecutable(mountBin, "linux", "relative/path.AppImage"); got != mountBin {
		t.Fatalf("relative APPIMAGE should fall back to exe, got %q", got)
	}
	if got := resolveLaunchAtLoginExecutable("/Applications/OpenLapwing.app/Contents/MacOS/OpenLapwing", "darwin", appImagePath); got != "/Applications/OpenLapwing.app/Contents/MacOS/OpenLapwing" {
		t.Fatalf("darwin should ignore APPIMAGE, got %q", got)
	}
}
