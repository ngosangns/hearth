//go:build !windows

package platform

import (
	"os"
	"os/exec"
	"syscall"
)

// SpawnDetached starts exe with argv in a process that outlives the caller.
// A short-lived intermediate (_spawn1 in cmd/hearth) sits between this process
// and the long-lived target so a GUI-spawned hearth is not torn down when the
// app quits (macOS process coalitions). Each hop starts a new session (no
// controlling terminal, not a member of the caller's session) and drops the
// caller's session-scoped environment (DetachedEnviron), so nothing that cleans
// up the caller's session or agent tree reaches the daemon.
func SpawnDetached(exe string, argv []string, cwd string) error {
	command := exec.Command(exe, argv...)
	command.Stdin = nil
	command.Stdout = nil
	command.Stderr = nil
	if cwd != "" {
		command.Dir = cwd
	}
	command.Env = DetachedEnviron(os.Environ())
	command.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := command.Start(); err != nil {
		return err
	}
	go func() { _ = command.Wait() }()
	return nil
}

// Executable returns the hearth binary path for re-invocation.
func Executable() string {
	exe, err := os.Executable()
	if err != nil {
		return "hearth"
	}
	return exe
}
