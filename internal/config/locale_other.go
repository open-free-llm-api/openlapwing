//go:build !windows

package config

func detectWindowsUILanguages() []string {
	return nil
}
