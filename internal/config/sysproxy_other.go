//go:build !darwin && !windows

package config

import (
	"context"
	"os"
	"os/exec"
	"time"
)

func fetchOSSystemProxy() systemProxyConfig {
	home, _ := os.UserHomeDir()
	return resolveLinuxDesktopProxy(
		os.Getenv("XDG_CURRENT_DESKTOP"),
		os.Getenv("XDG_CONFIG_HOME"),
		home,
		func() (string, error) {
			bin, err := exec.LookPath("gsettings")
			if err != nil {
				return "", err
			}
			ctx, cancel := context.WithTimeout(context.Background(), 400*time.Millisecond)
			defer cancel()
			out, err := exec.CommandContext(ctx, bin, "list-recursively", "org.gnome.system.proxy").Output()
			return string(out), err
		},
	)
}
