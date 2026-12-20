//go:build windows

package config

import "golang.org/x/sys/windows"

// detectWindowsUILanguages returns the user's preferred Windows UI language tags
// (BCP-47 format such as "zh-TW", "de-DE", "en-US") in priority order.
func detectWindowsUILanguages() []string {
	langs, err := windows.GetUserPreferredUILanguages(windows.MUI_LANGUAGE_NAME)
	if err != nil {
		return nil
	}
	return langs
}
