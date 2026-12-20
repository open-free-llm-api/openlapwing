//go:build !windows

package server

import (
	"os"
	"os/exec"
	"runtime"

	"github.com/open-free-llm-api/lapwing/internal/config"
)

// sanitizedChildEnvForOpenExternal restores the host environment when running
// from a Linux AppImage so xdg-open and the user's browser do not inherit bundled
// Ubuntu 22.04 shared libraries or GTK/GIO/Pixbuf paths.
func sanitizedChildEnvForOpenExternal(env []string, goos string) []string {
	return config.SanitizedHostEnvForOS(env, goos)
}

func defaultOpenExternal(targetURL string) error {
	safeURL, err := validateExternalHTTPURL(targetURL)
	if err != nil {
		return err
	}
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "darwin":
		cmd = exec.Command("open", safeURL)
	default:
		cmd = exec.Command("xdg-open", safeURL)
		if env := sanitizedChildEnvForOpenExternal(os.Environ(), runtime.GOOS); env != nil {
			cmd.Env = env
		}
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	go func() {
		_ = cmd.Wait()
	}()
	return nil
}
