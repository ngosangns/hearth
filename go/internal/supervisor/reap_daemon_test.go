package supervisor

import (
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

// The test binary, copied to a file named `hearth` and started as
// `hearth daemon --root X`, stands in for a second daemon: it only sleeps.
func init() {
	mode := os.Getenv("HEARTH_TEST_STAND_IN")
	if mode == "" {
		return
	}
	if mode == "deaf" {
		signal.Ignore(syscall.SIGTERM)
	}
	if ready := os.Getenv("HEARTH_TEST_STAND_IN_READY"); ready != "" {
		_ = os.WriteFile(ready, nil, 0o600)
	}
	time.Sleep(2 * time.Minute)
	os.Exit(0)
}

type standIn struct {
	pid    int
	exited chan struct{}
}

func (s standIn) gone(within time.Duration) bool {
	select {
	case <-s.exited:
		return true
	case <-time.After(within):
		return false
	}
}

func startStandIn(t *testing.T, mode string, args ...string) standIn {
	t.Helper()
	self, err := os.ReadFile(os.Args[0])
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	exe := filepath.Join(dir, "hearth")
	if err := os.WriteFile(exe, self, 0o755); err != nil {
		t.Fatal(err)
	}
	ready := filepath.Join(dir, "ready")
	cmd := exec.Command(exe, args...)
	cmd.Env = append(os.Environ(), "HEARTH_TEST_STAND_IN="+mode, "HEARTH_TEST_STAND_IN_READY="+ready)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	s := standIn{pid: cmd.Process.Pid, exited: make(chan struct{})}
	go func() { _ = cmd.Wait(); close(s.exited) }()
	t.Cleanup(func() { _ = cmd.Process.Kill(); <-s.exited })
	for deadline := time.Now().Add(30 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		if _, err := os.Stat(ready); err == nil {
			return s
		}
		if time.Now().After(deadline) {
			t.Fatal("stand-in never started")
		}
	}
}

// A restart stops the other daemon of this project, and nothing else: not the
// next project's daemon, not another hearth command, not `smp`.
func TestReapStopsOnlyThisProjectsOtherDaemon(t *testing.T) {
	root, other := t.TempDir(), t.TempDir()
	mine := startStandIn(t, "on", "daemon", "--root", root)
	theirs := startStandIn(t, "on", "daemon", "--root", other)
	follower := startStandIn(t, "on", "--root", root, "logs", "web", "--follow")
	smp := startStandIn(t, "on", "smp")
	if err := ReapDuplicateDaemons(root); err != nil {
		t.Fatal(err)
	}
	if !mine.gone(5 * time.Second) {
		t.Fatal("this project's duplicate daemon is still running")
	}
	for name, s := range map[string]standIn{"other project": theirs, "follower": follower, "smp": smp} {
		if s.gone(200 * time.Millisecond) {
			t.Errorf("%s was stopped", name)
		}
	}
	if err := ReapDuplicateDaemons(t.TempDir()); err != nil {
		t.Fatalf("nothing to reap: %v", err)
	}
}

func TestReapKillsADaemonThatIgnoresTerm(t *testing.T) {
	if testing.Short() {
		t.Skip("waits out the 5 s grace")
	}
	root := t.TempDir()
	deaf := startStandIn(t, "deaf", "daemon", "--root", root)
	began := time.Now()
	if err := ReapDuplicateDaemons(root); err != nil {
		t.Fatal(err)
	}
	if !deaf.gone(5 * time.Second) {
		t.Fatal("still running")
	}
	if waited := time.Since(began); waited < termGrace {
		t.Fatalf("killed after %v, before its %v grace", waited, termGrace)
	}
}

// The table was read a moment ago; a pid that now names another incarnation
// takes no signal.
func TestReapLeavesAReusedPidAlone(t *testing.T) {
	root := t.TempDir()
	bystander := startStandIn(t, "on", "daemon", "--root", root)
	stale := []LiveProcess{{Pid: int64(bystander.pid), StartIdentity: "Mon Jan  1 00:00:00 2001", Command: "hearth daemon --root " + root}}
	if err := reapChecked(DaemonRole{Root: root}, stale); err != nil {
		t.Fatal(err)
	}
	if bystander.gone(500 * time.Millisecond) {
		t.Fatal("signalled a process that only shares the pid")
	}
}

// Without `ps` there is no telling what runs: the restart must fail instead of
// starting a second copy.
func TestReapFailsWhenProcessesCannotBeListed(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	if err := ReapDuplicateDaemons(t.TempDir()); err == nil {
		t.Fatal("no error")
	}
	if _, err := PIDIsLive(int64(os.Getpid())); err == nil {
		t.Fatal("PIDIsLive answered without ps")
	}
	if got := MatchingServiceProcesses(t.TempDir(), []string{"x"}, nil, "."); got != nil {
		t.Fatalf("matching: %v", got)
	}
}
