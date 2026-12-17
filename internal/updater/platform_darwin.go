//go:build darwin

package updater

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

func isReadOnlyVolume(path string) bool {
	var st unix.Statfs_t
	if err := unix.Statfs(path, &st); err != nil {
		return false
	}
	return st.Flags&unix.MNT_RDONLY != 0
}

// extractMacAppZip unpacks a ditto-created OpenLapwing.app zip into stageDir and
// immediately strips the .app extension from the staged directory name so
// LaunchServices / Spotlight never indexes a duplicate bundle.
func extractMacAppZip(ctx context.Context, zipPath, stageDir string) (string, error) {
	unpackDir := filepath.Join(stageDir, "unpack")
	_ = os.RemoveAll(unpackDir)
	if err := os.MkdirAll(unpackDir, 0o755); err != nil {
		return "", fmt.Errorf("create unpack dir: %w", err)
	}

	cmd := exec.CommandContext(ctx, "ditto", "-x", "-k", zipPath, unpackDir)
	if out, err := cmd.CombinedOutput(); err != nil {
		_ = os.RemoveAll(unpackDir)
		return "", fmt.Errorf("extract macOS bundle via ditto: %w (%s)", err, strings.TrimSpace(string(out)))
	}

	appPath, err := findExtractedAppBundle(unpackDir)
	if err != nil {
		_ = os.RemoveAll(unpackDir)
		return "", err
	}

	// Verify Info.plist and the executable inside Contents/MacOS/.
	if _, err := os.Stat(filepath.Join(appPath, "Contents", "Info.plist")); err != nil {
		_ = os.RemoveAll(unpackDir)
		return "", errors.New("extracted macOS bundle is missing Contents/Info.plist")
	}
	exePath, err := findMacBundleExecutable(appPath)
	if err != nil {
		_ = os.RemoveAll(unpackDir)
		return "", err
	}

	stagedBundle := filepath.Join(stageDir, "staged-bundle")
	_ = os.RemoveAll(stagedBundle)
	if err := os.Rename(appPath, stagedBundle); err != nil {
		_ = os.RemoveAll(unpackDir)
		return "", fmt.Errorf("stage extracted bundle: %w", err)
	}
	_ = os.RemoveAll(unpackDir)
	_ = os.Remove(zipPath)

	// Pre-flight check: execute `--version` on the staged bundle BEFORE touching
	// the installed app, catching wrong architecture, corrupt Mach-O, or code
	// signature SIGKILL (137) while the original app is still 100% untouched.
	stagedExe := filepath.Join(stagedBundle, "Contents", "MacOS", filepath.Base(exePath))
	if err := preflightMacExecutable(ctx, stagedExe); err != nil {
		_ = os.RemoveAll(stagedBundle)
		return "", err
	}
	return stagedBundle, nil
}

func findMacBundleExecutable(bundlePath string) (string, error) {
	macOSDir := filepath.Join(bundlePath, "Contents", "MacOS")
	preferred := filepath.Join(macOSDir, "OpenLapwing")
	if info, err := os.Stat(preferred); err == nil && !info.IsDir() {
		return preferred, nil
	}
	entries, err := os.ReadDir(macOSDir)
	if err != nil || len(entries) == 0 {
		return "", errors.New("extracted macOS bundle is missing Contents/MacOS executable")
	}
	for _, e := range entries {
		if !e.IsDir() {
			return filepath.Join(macOSDir, e.Name()), nil
		}
	}
	return "", errors.New("extracted macOS bundle has no executable file in Contents/MacOS")
}

func preflightMacExecutable(ctx context.Context, exePath string) error {
	if err := os.Chmod(exePath, 0o755); err != nil {
		return fmt.Errorf("chmod staged macOS executable: %w", err)
	}
	runCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(runCtx, exePath, "--version")
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("staged macOS app failed pre-flight verification: %w (%s)", err, strings.TrimSpace(string(out)))
	}
	return nil
}

func findExtractedAppBundle(unpackDir string) (string, error) {
	preferred := filepath.Join(unpackDir, "OpenLapwing.app")
	if info, err := os.Stat(preferred); err == nil && info.IsDir() {
		return preferred, nil
	}
	entries, err := os.ReadDir(unpackDir)
	if err != nil {
		return "", err
	}
	for _, e := range entries {
		if e.IsDir() && strings.HasSuffix(strings.ToLower(e.Name()), ".app") {
			return filepath.Join(unpackDir, e.Name()), nil
		}
	}
	return "", errors.New("no .app bundle found inside macOS update archive")
}

// swapMacAppBundle atomically swaps stagedBundle into bundlePath using APFS/HFS+
// RENAME_SWAP when available, falling back cleanly to two renames with rollback.
func swapMacAppBundle(stagedBundle, bundlePath string) (string, error) {
	parentDir := filepath.Dir(bundlePath)
	retiredDir := filepath.Join(parentDir, retiredDirName)
	_ = os.RemoveAll(retiredDir)
	if err := os.MkdirAll(retiredDir, 0o755); err != nil {
		return "", fmt.Errorf("prepare retired directory: %w", err)
	}
	retiredPath := filepath.Join(retiredDir, fmt.Sprintf("old-%d", time.Now().UnixNano()))

	err := unix.RenamexNp(stagedBundle, bundlePath, unix.RENAME_SWAP)
	if err == nil {
		// Old running bundle is now at stagedBundle; park it inside retiredDir until next launch.
		if mvErr := os.Rename(stagedBundle, retiredPath); mvErr != nil {
			// Swap already succeeded; leave old bundle in place for next boot cleanup.
			retiredPath = stagedBundle
		} else {
			_ = os.RemoveAll(filepath.Dir(stagedBundle))
		}
		syncDir(bundlePath)
		return retiredPath, nil
	}

	if !errors.Is(err, unix.ENOTSUP) && !errors.Is(err, unix.EINVAL) && !errors.Is(err, unix.ENOSYS) {
		_ = os.Remove(retiredDir)
		return "", fmt.Errorf("atomic swap macOS bundle: %w", err)
	}

	// Fallback for filesystems without RENAME_SWAP (e.g., network/FAT volumes).
	if err := os.Rename(bundlePath, retiredPath); err != nil {
		_ = os.Remove(retiredDir)
		return "", fmt.Errorf("move current macOS bundle aside: %w", err)
	}
	if err := os.Rename(stagedBundle, bundlePath); err != nil {
		// Roll back original bundle immediately.
		_ = os.Rename(retiredPath, bundlePath)
		_ = os.Remove(retiredDir)
		return "", fmt.Errorf("move updated macOS bundle into place: %w", err)
	}
	_ = os.RemoveAll(filepath.Dir(stagedBundle))
	syncDir(bundlePath)
	return retiredPath, nil
}

// rollbackMacAppBundle atomically restores retiredPath back to bundlePath if
// relaunching the newly swapped bundle fails, leaving the previous working version intact.
func rollbackMacAppBundle(retiredPath, bundlePath string) error {
	if strings.TrimSpace(retiredPath) == "" || strings.TrimSpace(bundlePath) == "" {
		return errors.New("missing rollback paths")
	}
	err := unix.RenamexNp(retiredPath, bundlePath, unix.RENAME_SWAP)
	if err == nil {
		_ = os.RemoveAll(retiredPath)
		syncDir(bundlePath)
		return nil
	}
	if !errors.Is(err, unix.ENOTSUP) && !errors.Is(err, unix.EINVAL) && !errors.Is(err, unix.ENOSYS) {
		return fmt.Errorf("rollback swap macOS bundle: %w", err)
	}
	failedPath := bundlePath + ".failed"
	_ = os.RemoveAll(failedPath)
	if err := os.Rename(bundlePath, failedPath); err != nil {
		return fmt.Errorf("rollback move failed bundle aside: %w", err)
	}
	if err := os.Rename(retiredPath, bundlePath); err != nil {
		_ = os.Rename(failedPath, bundlePath)
		return fmt.Errorf("rollback restore previous bundle: %w", err)
	}
	_ = os.RemoveAll(failedPath)
	syncDir(bundlePath)
	return nil
}

// relaunchMacApp starts a detached shell helper that waits for waitPID to exit,
// then reopens bundlePath via `open -n` (retrying briefly for LaunchServices),
// falling back to executing Contents/MacOS/<exe> directly if open fails (e.g., locked screen).
func relaunchMacApp(bundlePath string, waitPID int, previousVersion string) error {
	exePath := filepath.Join(bundlePath, "Contents", "MacOS", "OpenLapwing")
	if _, err := os.Stat(exePath); err != nil {
		// Fall back to first executable inside Contents/MacOS.
		if entries, rErr := os.ReadDir(filepath.Join(bundlePath, "Contents", "MacOS")); rErr == nil && len(entries) > 0 {
			exePath = filepath.Join(bundlePath, "Contents", "MacOS", entries[0].Name())
		}
	}

	script := buildMacRelaunchScript(bundlePath, exePath, waitPID, previousVersion)
	cmd := exec.Command("/bin/sh", "-c", script)
	cmd.Stdin = nil
	cmd.Stdout = nil
	cmd.Stderr = nil
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("start macOS relaunch helper: %w", err)
	}
	return nil
}

func buildMacRelaunchScript(bundlePath, exePath string, waitPID int, previousVersion string) string {
	qb := shellQuote(bundlePath)
	qe := shellQuote(exePath)
	var b strings.Builder
	if prev := strings.TrimSpace(previousVersion); prev != "" {
		b.WriteString("export " + UpgradedFromEnvVar + "=" + shellQuote(prev) + "; ")
	}
	if waitPID > 0 {
		b.WriteString("pid=" + strconv.Itoa(waitPID) + "; ")
		b.WriteString("i=0; while kill -0 \"$pid\" 2>/dev/null && [ $i -lt 50 ]; do sleep 0.2; i=$((i+1)); done; ")
	}
	// Retry `open -n` briefly because LaunchServices can return -600 right after exit.
	b.WriteString("for w in 0.5 1 2 2; do open -n " + qb + " >/dev/null 2>&1 && exit 0; sleep $w; done; ")
	b.WriteString("[ -x " + qe + " ] && exec " + qe + " </dev/null >/dev/null 2>&1")
	return b.String()
}

func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}
