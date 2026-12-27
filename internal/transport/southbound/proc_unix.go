//go:build !windows

package southbound

import (
	"errors"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"syscall"
)

// prepareProcess puts the child in its own process group so stopping it can
// kill the entire subprocess tree (including spawned browsers or helper windows).
func prepareProcess(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
}

// snapshotProcessTree captures all descendant PIDs of cmd while cmd is still
// alive, so children that put themselves in a separate process group (and get
// reparented when cmd exits) can still be terminated reliably.
func snapshotProcessTree(cmd *exec.Cmd) []int {
	if cmd == nil || cmd.Process == nil || cmd.Process.Pid <= 0 {
		return nil
	}
	return collectDescendants(cmd.Process.Pid)
}

func collectDescendants(rootPID int) []int {
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return nil
	}
	children := make(map[int][]int)
	for _, ent := range entries {
		name := ent.Name()
		pid, err := strconv.Atoi(name)
		if err != nil || pid <= 0 {
			continue
		}
		ppid, ok := readPPID("/proc/" + name + "/stat")
		if !ok || ppid <= 0 {
			continue
		}
		children[ppid] = append(children[ppid], pid)
	}

	var (
		out     []int
		visited = map[int]bool{rootPID: true}
		queue   = []int{rootPID}
	)
	for len(queue) > 0 {
		cur := queue[0]
		queue = queue[1:]
		for _, child := range children[cur] {
			if visited[child] {
				continue
			}
			visited[child] = true
			out = append(out, child)
			queue = append(queue, child)
		}
	}
	return out
}

func readPPID(statPath string) (int, bool) {
	data, err := os.ReadFile(statPath)
	if err != nil {
		return 0, false
	}
	// Format: pid (comm) state ppid ...
	// comm may contain spaces or parentheses, so split at the last ')'.
	idx := strings.LastIndexByte(string(data), ')')
	if idx < 0 || idx+2 >= len(data) {
		return 0, false
	}
	fields := strings.Fields(string(data[idx+2:]))
	if len(fields) < 2 {
		return 0, false
	}
	ppid, err := strconv.Atoi(fields[1])
	if err != nil {
		return 0, false
	}
	return ppid, true
}

func signalProcessTree(cmd *exec.Cmd, sig syscall.Signal, extraPIDs []int, rescan bool) error {
	if cmd == nil || cmd.Process == nil {
		return nil
	}
	pid := cmd.Process.Pid
	if pid <= 0 {
		return nil
	}

	selfPID := os.Getpid()
	selfPGID := syscall.Getpgrp()

	// Collect any newly spawned descendants alongside the pre-shutdown snapshot.
	seen := make(map[int]bool, len(extraPIDs))
	targets := make([]int, 0, len(extraPIDs))
	add := func(p int) {
		if p <= 1 || p == pid || p == selfPID || seen[p] {
			return
		}
		seen[p] = true
		targets = append(targets, p)
	}
	for _, p := range extraPIDs {
		add(p)
	}
	if rescan {
		for _, p := range collectDescendants(pid) {
			add(p)
		}
	}

	// Signal descendants first (before the parent dies and reparents them).
	for _, dpid := range targets {
		if pgid, err := syscall.Getpgid(dpid); err == nil && pgid == dpid && pgid != selfPGID && pgid > 1 {
			_ = syscall.Kill(-dpid, sig)
		} else {
			_ = syscall.Kill(dpid, sig)
		}
	}

	err := syscall.Kill(-pid, sig)
	if err == nil {
		return nil
	}
	if errors.Is(err, syscall.ESRCH) {
		return os.ErrProcessDone
	}
	if sigErr := cmd.Process.Signal(sig); sigErr != nil && !errors.Is(sigErr, os.ErrProcessDone) {
		return sigErr
	}
	return nil
}

// terminateProcessTree sends SIGTERM to the child's process group and any
// tracked descendants (including those in separate process groups) so servers
// can gracefully close spawned windows or helper processes before SIGKILL.
func terminateProcessTree(cmd *exec.Cmd, extraPIDs ...int) error {
	return signalProcessTree(cmd, syscall.SIGTERM, extraPIDs, false)
}

// killProcessTree terminates the child's process group and any tracked
// descendants with SIGKILL.
func killProcessTree(cmd *exec.Cmd, extraPIDs ...int) error {
	return signalProcessTree(cmd, syscall.SIGKILL, extraPIDs, true)
}
