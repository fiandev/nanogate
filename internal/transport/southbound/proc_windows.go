//go:build windows

package southbound

import (
	"errors"
	"os"
	"os/exec"
	"strconv"
)

// prepareProcess is a no-op on Windows; tree termination uses taskkill /T /F.
func prepareProcess(_ *exec.Cmd) {}

// snapshotProcessTree is unused on Windows because taskkill /T walks the tree.
func snapshotProcessTree(_ *exec.Cmd) []int { return nil }

// terminateProcessTree requests graceful termination of the child process tree on Windows.
func terminateProcessTree(cmd *exec.Cmd, _ ...int) error {
	if cmd == nil || cmd.Process == nil {
		return nil
	}
	pid := cmd.Process.Pid
	if pid <= 0 {
		return nil
	}
	if err := exec.Command("taskkill", "/T", "/PID", strconv.Itoa(pid)).Run(); err == nil {
		return nil
	}
	return nil
}

// killProcessTree terminates the child process and all of its descendants on Windows.
func killProcessTree(cmd *exec.Cmd, _ ...int) error {
	if cmd == nil || cmd.Process == nil {
		return nil
	}
	pid := cmd.Process.Pid
	if pid <= 0 {
		return nil
	}
	// taskkill /T kills the entire process tree (e.g. npx -> node -> GUI window).
	if err := exec.Command("taskkill", "/T", "/F", "/PID", strconv.Itoa(pid)).Run(); err == nil {
		return nil
	}
	if err := cmd.Process.Kill(); err != nil && !errors.Is(err, os.ErrProcessDone) {
		return err
	}
	return nil
}
