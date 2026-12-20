package config

import (
	"os"
	"runtime"
	"strings"
)

// SanitizedHostEnvForOS restores host environment variables modified by the Linux
// AppImage AppRun wrapper so child tools (browsers, terminals, coding agents,
// and system utilities) do not inherit bundled Ubuntu 22.04 shared libraries or
// GTK/GIO/Pixbuf module paths. Returns nil when no sanitization is needed.
func SanitizedHostEnvForOS(env []string, goos string) []string {
	if goos != "linux" {
		return nil
	}
	var isAppImage bool
	origSet := make(map[string]bool)
	origVal := make(map[string]string)

	for _, entry := range env {
		k, v, ok := strings.Cut(entry, "=")
		if !ok {
			continue
		}
		switch {
		case k == "APPIMAGE":
			if strings.TrimSpace(v) != "" {
				isAppImage = true
			}
		case strings.HasPrefix(k, "LAPWING_ORIG_") && strings.HasSuffix(k, "_SET"):
			target := strings.TrimSuffix(strings.TrimPrefix(k, "LAPWING_ORIG_"), "_SET")
			if target != "" {
				origSet[target] = v != ""
			}
		case strings.HasPrefix(k, "LAPWING_ORIG_"):
			target := strings.TrimPrefix(k, "LAPWING_ORIG_")
			if target != "" {
				origVal[target] = v
			}
		}
	}
	if !isAppImage {
		return nil
	}

	appImageInjected := map[string]bool{
		"LD_LIBRARY_PATH":             true,
		"WEBKIT_EXEC_PATH":            true,
		"WEBKIT_INJECTED_BUNDLE_PATH": true,
		"GSETTINGS_SCHEMA_DIR":        true,
		"GIO_MODULE_DIR":              true,
		"GDK_PIXBUF_MODULEDIR":        true,
		"GDK_PIXBUF_MODULE_FILE":      true,
		"XDG_DATA_DIRS":               true,
	}

	out := make([]string, 0, len(env))
	for _, entry := range env {
		k, _, ok := strings.Cut(entry, "=")
		if !ok {
			out = append(out, entry)
			continue
		}
		if appImageInjected[k] || strings.HasPrefix(k, "LAPWING_ORIG_") {
			continue
		}
		out = append(out, entry)
	}

	restoreOrder := []string{
		"LD_LIBRARY_PATH",
		"XDG_DATA_DIRS",
		"GSETTINGS_SCHEMA_DIR",
		"GIO_MODULE_DIR",
		"GDK_PIXBUF_MODULEDIR",
		"GDK_PIXBUF_MODULE_FILE",
	}
	for _, k := range restoreOrder {
		if origSet[k] && origVal[k] != "" {
			out = append(out, k+"="+origVal[k])
		}
	}
	return out
}

// HostCommandEnv returns a sanitized copy of os.Environ() when running inside a
// Linux AppImage, or nil otherwise (so exec.Cmd inherits the current environment).
func HostCommandEnv() []string {
	return SanitizedHostEnvForOS(os.Environ(), runtime.GOOS)
}
