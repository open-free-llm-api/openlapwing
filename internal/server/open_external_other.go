//go:build !windows

package server

import (
	"os"
	"os/exec"
	"runtime"
	"strings"
)

// sanitizedChildEnvForOpenExternal restores the host LD_LIBRARY_PATH when running
// from a Linux AppImage so xdg-open and the user's browser do not inherit bundled
// Ubuntu 22.04 shared libraries.
func sanitizedChildEnvForOpenExternal(env []string, goos string) []string {
	if goos != "linux" {
		return nil
	}
	var isAppImage bool
	var origSet bool
	var origLD string
	for _, entry := range env {
		switch {
		case strings.HasPrefix(entry, "APPIMAGE="):
			if strings.TrimSpace(strings.TrimPrefix(entry, "APPIMAGE=")) != "" {
				isAppImage = true
			}
		case strings.HasPrefix(entry, "LAPWING_ORIG_LD_LIBRARY_PATH_SET="):
			origSet = strings.TrimPrefix(entry, "LAPWING_ORIG_LD_LIBRARY_PATH_SET=") != ""
		case strings.HasPrefix(entry, "LAPWING_ORIG_LD_LIBRARY_PATH="):
			origLD = strings.TrimPrefix(entry, "LAPWING_ORIG_LD_LIBRARY_PATH=")
		}
	}
	if !isAppImage {
		return nil
	}
	out := make([]string, 0, len(env))
	for _, entry := range env {
		if strings.HasPrefix(entry, "LD_LIBRARY_PATH=") ||
			strings.HasPrefix(entry, "LAPWING_ORIG_LD_LIBRARY_PATH=") ||
			strings.HasPrefix(entry, "LAPWING_ORIG_LD_LIBRARY_PATH_SET=") {
			continue
		}
		out = append(out, entry)
	}
	if origSet && origLD != "" {
		out = append(out, "LD_LIBRARY_PATH="+origLD)
	}
	return out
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
