//go:build !windows

package updater

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"syscall"
	"time"
)

func trialRunStagedBinary(ctx context.Context, stagedPath string) error {
	if err := os.Chmod(stagedPath, 0o755); err != nil {
		return fmt.Errorf("chmod staged binary: %w", err)
	}
	runCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(runCtx, stagedPath, "--version")
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("staged binary failed pre-flight verification: %w (%s)", err, string(out))
	}
	return nil
}

func swapBinary(stagedPath, exePath string) (string, error) {
	if err := os.Chmod(stagedPath, 0o755); err != nil {
		return "", fmt.Errorf("chmod staged binary: %w", err)
	}
	if err := os.Rename(stagedPath, exePath); err != nil {
		return "", fmt.Errorf("replace binary: %w", err)
	}
	syncDir(exePath)
	return "", nil
}

func relaunchBinary(exePath, _ string, waitPID int, previousVersion string) error {
	cmd := exec.Command(exePath)
	env := append(os.Environ(), fmt.Sprintf("%s=%d", WaitPIDEnvVar, waitPID))
	if previousVersion != "" {
		env = append(env, fmt.Sprintf("%s=%s", UpgradedFromEnvVar, previousVersion))
	}
	cmd.Env = env
	cmd.Stdin = nil
	cmd.Stdout = nil
	cmd.Stderr = nil
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("launch updated binary: %w", err)
	}
	return nil
}

func waitForPIDExit(pid int, maxWait time.Duration) {
	if pid <= 0 || pid == os.Getpid() {
		return
	}
	deadline := time.Now().Add(maxWait)
	for time.Now().Before(deadline) {
		err := syscall.Kill(pid, 0)
		if err != nil {
			// ESRCH means process has exited; EPERM means different owner.
			if err == syscall.ESRCH || err == syscall.EPERM {
				return
			}
		}
		time.Sleep(100 * time.Millisecond)
	}
}

func syncDir(path string) {
	if d, err := os.Open(filepath.Dir(path)); err == nil {
		_ = d.Sync()
		_ = d.Close()
	}
}

func parseWaitPID(raw string) int {
	n, err := strconv.Atoi(raw)
	if err != nil || n <= 0 {
		return 0
	}
	return n
}
