// Regression tests for defects found by the formal checks (formal/README.md).
// Each one fails on the code before its fix.
package supervisor

import (
	"github.com/ngosangns/hearth/go/internal/catalog"
	"github.com/ngosangns/hearth/go/internal/state"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// G: real processes. A server adopted from someone else's process group must be
// stopped without signalling the rest of that group.
func TestRegressionStopSignalsForeignGroup(t *testing.T) {
	cmd := exec.Command("sh", "-c", "sleep 301 & echo $!; sleep 302 & echo $!; wait")
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	out, _ := cmd.StdoutPipe()
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	waited := make(chan struct{})
	var reading bool
	defer func() {
		_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		if reading {
			<-waited // the reader below owns Wait
		} else {
			_ = cmd.Wait()
		}
	}()
	buf := make([]byte, 64)
	text := ""
	for strings.Count(text, "\n") < 2 {
		n, err := out.Read(buf)
		if err != nil {
			t.Fatal(err)
		}
		text += string(buf[:n])
	}
	pids := strings.Fields(text)
	server, _ := strconv.ParseInt(pids[0], 10, 64)
	bystander, _ := strconv.ParseInt(pids[1], 10, 64)
	time.Sleep(200 * time.Millisecond)
	obs, err := observedSystemProcessWithCommand(server)
	if err != nil || obs == nil {
		t.Fatal("no server", err)
	}
	s := NewProcessSupervisor(newFakeHost(oneServiceCatalog(argvVerified("x", catalog.ReadinessSpec{Kind: "process"}))), DefaultSupervisorOptions(t.TempDir(), t.TempDir(), nil))
	if err := s.terminatePosixTree(server, obs.record.StartIdentity, obs.record.Pgid, nil); err != nil {
		t.Fatal(err)
	}
	time.Sleep(200 * time.Millisecond)
	if o, _ := observedSystemProcessWithCommand(bystander); o == nil {
		t.Errorf("stopping pid %d killed bystander %d in its group", server, bystander)
	}
}

// F: a child forked while the stop is in progress must not survive a "successful" stop.
func TestRegressionLateForkSurvivesStop(t *testing.T) {
	cmd := exec.Command("sh", "-c", `trap 'sleep 303 >/dev/null 2>&1 & echo $!; exit 0' TERM; echo ready; while :; do sleep 0.1; done`)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	out, _ := cmd.StdoutPipe()
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	waited := make(chan struct{})
	var reading bool
	defer func() {
		_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		if reading {
			<-waited // the reader below owns Wait
		} else {
			_ = cmd.Wait()
		}
	}()
	buf := make([]byte, 64)
	_, _ = out.Read(buf)
	leader := int64(cmd.Process.Pid)
	obs, _ := observedSystemProcessWithCommand(leader)
	got := make(chan int64, 1)
	reading = true
	go func() {
		defer close(waited)
		n, _ := out.Read(buf)
		p, _ := strconv.ParseInt(strings.TrimSpace(string(buf[:n])), 10, 64)
		got <- p
		_ = cmd.Wait()
	}()
	s := NewProcessSupervisor(newFakeHost(oneServiceCatalog(argvVerified("x", catalog.ReadinessSpec{Kind: "process"}))), DefaultSupervisorOptions(t.TempDir(), t.TempDir(), nil))
	s.options.TerminationGraceMs = 2000
	s.options.ReadinessBackoffMs = 100
	if err := s.terminatePosixTree(leader, obs.record.StartIdentity, leader, nil); err != nil {
		t.Fatal(err)
	}
	child := <-got
	time.Sleep(200 * time.Millisecond)
	if o, _ := observedSystemProcessWithCommand(child); o != nil && child > 1 {
		t.Errorf("stop reported success but late child %d is alive", child)
	}
}

// A command that ends before its identity settles has exited, not failed to
// spawn: a quick job is succeeded or failed by its status.
func TestRegressionCommandFasterThanIdentitySettle(t *testing.T) {
	adapter := NewDefaultProcessAdapter(t.TempDir(), t.TempDir(), map[string]string{"PATH": "/usr/bin:/bin"})
	for _, c := range []struct {
		command catalog.CommandSpec
		code    int32
	}{
		{catalog.CommandSpec{Shell: "true"}, 0},
		{catalog.CommandSpec{Shell: "exit 3"}, 3},
		{catalog.CommandSpec{Argv: []string{"true"}}, 0},
	} {
		started := time.Now()
		command := catalog.ServiceCommand{Command: c.command}
		managed, err := adapter.Spawn(SpawnInput{Command: command, CommandFingerprint: NormalizeCommandFingerprint(&command), ServiceID: "job"}, func(string) {})
		if err != nil {
			t.Fatalf("%+v: %v", c.command, err)
		}
		select {
		case code := <-managed.Exited:
			if code != c.code {
				t.Fatalf("%+v: exit %d, want %d", c.command, code, c.code)
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("%+v: no exit reported", c.command)
		}
		if time.Since(started) > 5*time.Second {
			t.Fatalf("%+v: took %s", c.command, time.Since(started))
		}
	}
}

// A server that forks and dies at once must not leave the child behind: the
// row turns failed and a later stop reports success, so nothing else would.
func TestRegressionCrashLeavesGroupChild(t *testing.T) {
	dir := t.TempDir()
	pidFile := filepath.Join(dir, "child")
	service := argvVerified("x", catalog.ReadinessSpec{Kind: "process"})
	service.Profiles.Run.Command.Command = catalog.CommandSpec{Argv: []string{"sh", "-c",
		"sleep 1; sleep 304 >/dev/null 2>&1 & echo $! > " + pidFile + "; exit 1"}}
	host := newFakeHost(oneServiceCatalog(service))
	s := NewProcessSupervisor(host, DefaultSupervisorOptions(dir, dir, nil))
	if err := s.Start("x", nil); err != nil {
		t.Fatal(err)
	}
	var child int
	defer func() {
		if child > 1 {
			_ = syscall.Kill(child, syscall.SIGKILL)
		}
	}()
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		if text, err := os.ReadFile(pidFile); err == nil {
			child, _ = strconv.Atoi(strings.TrimSpace(string(text)))
		}
		if st := host.stateOf("x"); child > 1 && st.ActualState == state.ActualFailed && syscall.Kill(child, 0) != nil {
			return
		}
	}
	t.Fatalf("child %d of the crashed service is still running (row %s)", child, host.stateOf("x").ActualState)
}

// Once a group is empty its number can be taken by another program. A process
// with that number and another start time means the group is not ours.
func TestRegressionReusedGroupNumberUntouched(t *testing.T) {
	process := newFakeProcAdapter()
	host := newFakeHost(oneServiceCatalog(argvVerified("x", catalog.ReadinessSpec{Kind: "process"})))
	s := NewProcessSupervisor(host, SupervisorOptions{Process: process, Clock: newFakeClock(), TerminationGraceMs: 20, ReadinessBackoffMs: 5})
	process.insertAlive(4242, "stranger", "started-later")
	child := process.forkInGroup(4242)
	identity := posixIdentity("instance-1", "x", 1, "now", 4242, 4242, "started-first", "x")
	s.reapLeftovers(nil, *identity)
	if !process.isAlive(4242) || !process.isAlive(child) {
		t.Fatal("a group that took over the number was signalled")
	}
}

// shellPipeline runs `server | reader` as an interactive shell does: one group
// led by the server, both started by the shell. It returns the two pids.
func shellPipeline(t *testing.T) (server, reader int64) {
	t.Helper()
	cmd := exec.Command("bash", "-c", "set -m; sleep 311 | sleep 312 & jobs -p; wait")
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 64)
	n, err := out.Read(buf)
	t.Cleanup(func() {
		if server > 1 {
			_ = syscall.Kill(-int(server), syscall.SIGKILL)
		}
		_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		_ = cmd.Wait()
	})
	if err != nil {
		t.Fatal(err)
	}
	server, _ = strconv.ParseInt(strings.TrimSpace(string(buf[:n])), 10, 64)
	if server <= 1 {
		t.Fatalf("no pipeline: %q", buf[:n])
	}
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		_, stdout := captureCommand([]string{"ps", "-Ao", "pid=,ppid=,pgid=,lstart="})
		for _, row := range ParsePsTreeRows(stdout) {
			if row.Pgid == server && row.Pid != server {
				return server, row.Pid
			}
		}
	}
	t.Fatal("the pipeline has no second process")
	return
}

func alivePID(pid int64) bool {
	o, err := observedSystemProcessWithCommand(pid)
	return err == nil && o != nil && !strings.Contains(o.commandLine, "<defunct>") && !strings.HasPrefix(o.commandLine, "(")
}

// A server the user started in a shell pipeline leads the pipeline's group. The
// other half of the pipeline is the user's: neither the end of an adopted
// server nor a stop of it may signal that.
func TestRegressionPipelineNeighbourUntouched(t *testing.T) {
	for _, how := range []string{"exit", "stop"} {
		t.Run(how, func(t *testing.T) {
			server, reader := shellPipeline(t)
			observed, err := observedSystemProcess(server)
			if err != nil || observed == nil || observed.Record.Posix == nil {
				t.Fatal("no server", err)
			}
			record := observed.Record.Posix
			host := newFakeHost(oneServiceCatalog(argvVerified("x", catalog.ReadinessSpec{Kind: "process"})))
			options := DefaultSupervisorOptions(t.TempDir(), t.TempDir(), nil)
			options.TerminationGraceMs = 500
			s := NewProcessSupervisor(host, options)
			identity := posixIdentity(host.InstanceID(), "x", 1, "now", record.Pid, record.Pgid, record.StartIdentity, record.CommandFingerprint)
			if how == "exit" {
				s.armAdoptedWatch("x", *identity, catalog.ServiceCommand{}, 1, s.currentToken("x"))
				time.Sleep(2 * treeSampleInterval)
				_ = syscall.Kill(int(server), syscall.SIGKILL)
				time.Sleep(time.Second)
			} else if err := s.terminatePosixTree(record.Pid, record.StartIdentity, record.Pgid, nil); err != nil {
				t.Fatal(err)
			}
			if alivePID(server) {
				t.Error("the server is still running")
			}
			if !alivePID(reader) {
				t.Errorf("%s of the server also ended pid %d, which is not the service's", how, reader)
			}
		})
	}
}
