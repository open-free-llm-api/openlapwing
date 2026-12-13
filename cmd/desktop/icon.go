package main

import (
	_ "embed"
	"runtime"
)

//go:embed assets/app_icon_512.png
var embeddedAppIconMac512 []byte

//go:embed assets/app_icon_windows_512.png
var embeddedAppIconWindows512 []byte

//go:embed assets/app_icon_linux_512.png
var embeddedAppIconLinux512 []byte

//go:embed assets/tray_icon_32.png
var embeddedTrayIconMac32 []byte

//go:embed assets/tray_icon_color_64.png
var embeddedTrayIconColor64 []byte

// generateAppIcon512 returns the platform-appropriate 512x512 PNG application icon.
func generateAppIcon512() []byte {
	switch runtime.GOOS {
	case "windows":
		return embeddedAppIconWindows512
	case "linux":
		return embeddedAppIconLinux512
	default:
		return embeddedAppIconMac512
	}
}

// generateTrayIcon returns the platform-appropriate tray icon PNG:
// monochrome template on macOS (for automatic light/dark menu bar inversion),
// and a high-contrast colored icon on Windows/Linux (clear on dark and light taskbars).
func generateTrayIcon() []byte {
	if runtime.GOOS == "darwin" {
		return embeddedTrayIconMac32
	}
	return embeddedTrayIconColor64
}
