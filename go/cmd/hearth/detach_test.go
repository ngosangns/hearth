//go:build darwin || linux

package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// An agent host (Orca) kills every process tagged with its relay's
// ORCA_PROVIDER_TREE when the agent ends. A daemon started from that agent's
// shell must carry neither the tag nor the caller's session, and neither may
// the services it spawns, or ending the agent takes the project down.
func TestSpawnedDaemonLeavesTheCallersSessionAndAgentTree(t *testing.T) {
	bin := buildHearth(t)
	root := t.TempDir()
	if resolved, err := filepath.EvalSymlinks(root); err == nil {
		root = resolved
	}
	catalog := "version: 1\nruntimeDirectory: .hearth/runtime\nservices:\n  job:\n    run: { shell: \"env > service.env; exec sleep 300\" }\n    readiness: { kind: command, command: { shell: \"true\" } }\n"
	if err := os.WriteFile(filepath.Join(root, "hearth.yaml"), []byte(catalog), 0o644); err != nil {
		t.Fatal(err)
	}
	home := t.TempDir()
	hearth := func(args ...string) string {
		t.Helper()
		cmd := exec.Command(bin, append([]string{"--root", root}, args...)...)
		cmd.Dir = root
		cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + home, "ORCA_PROVIDER_TREE=agent-tree-1", "ORCA_TERMINAL_HANDLE=structworker_1"}
		out, err := cmd.CombinedOutput()
		if err != nil {
			log, _ := os.ReadFile(filepath.Join(root, ".hearth", "runtime", "daemon.log"))
			t.Fatalf("hearth %v: %v\n%s\ndaemon.log:\n%s", args, err, out, log)
		}
		return string(out)
	}
	hearth("manager", "ensure", "--json")
	defer hearth("manager", "stop", "--yes")

	pid := daemonPid(t, bin, root)
	sid, err := syscall.Getsid(pid)
	if err != nil {
		t.Fatal(err)
	}
	if sid != pid {
		t.Fatalf("daemon %d is in session %d; it must lead its own session", pid, sid)
	}
	environ, err := exec.Command("ps", "eww", "-o", "command=", "-p", strconv.Itoa(pid)).Output()
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(environ), "ORCA_") {
		t.Fatalf("daemon inherited the agent's markers: %s", environ)
	}

	hearth("start", "job", "--wait")
	deadline := time.Now().Add(20 * time.Second)
	var dumped []byte
	for time.Now().Before(deadline) {
		if dumped, err = os.ReadFile(filepath.Join(root, "service.env")); err == nil && len(dumped) > 0 {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if len(dumped) == 0 {
		t.Fatal("the job never wrote its environment")
	}
	if strings.Contains(string(dumped), "ORCA_") {
		t.Fatalf("service inherited the agent's markers:\n%s", dumped)
	}
}

func daemonPid(t *testing.T, bin, root string) int {
	t.Helper()
	out, err := exec.Command("ps", "-axww", "-o", "pid=,command=").Output()
	if err != nil {
		t.Fatal(err)
	}
	for _, line := range strings.Split(string(out), "\n") {
		fields := strings.Fields(line)
		if len(fields) < 2 || !strings.Contains(line, bin+" _spawn2 daemon --root "+root) {
			continue
		}
		pid, err := strconv.Atoi(fields[0])
		if err == nil {
			return pid
		}
	}
	t.Fatalf("no daemon for %s in ps", root)
	return 0
}
