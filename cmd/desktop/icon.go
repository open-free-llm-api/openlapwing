package main

import _ "embed"

//go:embed assets/app_icon_512.png
var embeddedAppIcon512 []byte

//go:embed assets/tray_icon_32.png
var embeddedTrayIcon32 []byte

// generateAppIcon512 returns the embedded 512x512 PNG application icon.
func generateAppIcon512() []byte {
	return embeddedAppIcon512
}

// generateTrayIcon returns the embedded 32x32 PNG monochrome template tray icon.
func generateTrayIcon() []byte {
	return embeddedTrayIcon32
}
