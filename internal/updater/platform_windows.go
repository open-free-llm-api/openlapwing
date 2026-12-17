//go:build windows

package updater

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"syscall"
	"time"

	"golang.org/x/sys/windows"
)

// trialRunStagedBinary runs `<staged>.exe --version` with a hidden console before
// touching the running binary, catching Windows Smart App Control or antivirus blocks early.
func trialRunStagedBinary(ctx context.Context, stagedPath string) error {
	runCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(runCtx, stagedPath, "--version")
	cmd.SysProcAttr = &syscall.SysProcAttr{
		HideWindow:    true,
		CreationFlags: windows.CREATE_NO_WINDOW,
	}
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("staged binary failed pre-flight check (possibly blocked by antivirus or Smart App Control): %w (%s)", err, string(out))
	}
	return nil
}

// swapBinary renames the running .exe aside to .old (Windows permits renaming a
// running executable) and atomically moves stagedPath into exePath with write-through.
// On failure, it restores the original executable.
func swapBinary(stagedPath, exePath string) (string, error) {
	removeOldWindowsFiles(exePath)

	oldPath, err := moveRunningExeAside(exePath)
	if err != nil {
		return "", err
	}

	if err := moveFileReplaceWriteThrough(stagedPath, exePath); err != nil {
		// Roll back original executable immediately so the app remains intact.
		_ = moveFileReplaceWriteThrough(oldPath, exePath)
		return "", fmt.Errorf("move updated executable into place: %w", err)
	}
	return oldPath, nil
}

func moveRunningExeAside(exePath string) (string, error) {
	var lastErr error
	deadline := time.Now().Add(3 * time.Second)
	for attempt := 0; ; attempt++ {
		oldPath := nextOldName(exePath)
		lastErr = os.Rename(exePath, oldPath)
		if lastErr == nil {
			return oldPath, nil
		}
		if attempt == 0 {
			_ = os.Chmod(exePath, 0o755)
		}
		if errors.Is(lastErr, fs.ErrNotExist) || time.Now().After(deadline) {
			break
		}
		time.Sleep(150 * time.Millisecond)
	}
	return "", fmt.Errorf("could not rename running executable aside (may be locked by antivirus): %w", lastErr)
}

func nextOldName(exePath string) string {
	candidate := exePath + ".old"
	for n := 2; ; n++ {
		if _, err := os.Lstat(candidate); errors.Is(err, fs.ErrNotExist) {
			return candidate
		}
		candidate = fmt.Sprintf("%s.old-%d", exePath, n)
	}
}

func moveFileReplaceWriteThrough(from, to string) error {
	fPtr, err := windows.UTF16PtrFromString(from)
	if err != nil {
		return err
	}
	tPtr, err := windows.UTF16PtrFromString(to)
	if err != nil {
		return err
	}
	return windows.MoveFileEx(fPtr, tPtr, windows.MOVEFILE_REPLACE_EXISTING|windows.MOVEFILE_WRITE_THROUGH)
}

func removeOldWindowsFiles(exePath string) {
	_ = os.Remove(exePath + ".old")
	if matches, err := filepath.Glob(exePath + ".old-*"); err == nil {
		for _, m := range matches {
			_ = os.Remove(m)
		}
	}
}

// relaunchBinary launches the newly installed Windows executable with LAPWING_WAIT_PID.
// If launching fails (e.g., blocked by security software), it automatically restores oldPath.
func relaunchBinary(exePath, oldPath string, waitPID int, previousVersion string) error {
	cmd := exec.Command(exePath)
	env := append(os.Environ(), fmt.Sprintf("%s=%d", WaitPIDEnvVar, waitPID))
	if previousVersion != "" {
		env = append(env, fmt.Sprintf("%s=%s", UpgradedFromEnvVar, previousVersion))
	}
	cmd.Env = env
	if err := cmd.Start(); err != nil {
		if oldPath != "" {
			_ = moveFileReplaceWriteThrough(oldPath, exePath)
		}
		return fmt.Errorf("launch updated executable (restored previous version): %w", err)
	}
	return nil
}

func waitForPIDExit(pid int, maxWait time.Duration) {
	if pid <= 0 || pid == os.Getpid() {
		return
	}
	h, err := windows.OpenProcess(windows.SYNCHRONIZE, false, uint32(pid))
	if err != nil {
		return
	}
	defer windows.CloseHandle(h)
	ms := uint32(maxWait / time.Millisecond)
	if ms == 0 {
		ms = 1
	}
	_, _ = windows.WaitForSingleObject(h, ms)
}

func syncDir(string) {}

func parseWaitPID(raw string) int {
	n, err := strconv.Atoi(raw)
	if err != nil || n <= 0 {
		return 0
	}
	return n
}
