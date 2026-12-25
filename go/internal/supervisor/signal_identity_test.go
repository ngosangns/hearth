package supervisor

import (
	"os/exec"
	"reflect"
	"strconv"
	"syscall"
	"testing"
	"time"
)

type signalRecorder struct {
	ProcessAdapter
	alive map[int64]string
	sent  []string
}

func (r *signalRecorder) LiveStartIdentities() map[int64]string { return r.alive }
func (r *signalRecorder) SignalGroup(pgid int64, _ ProcessSignal) {
	r.sent = append(r.sent, "group "+strconv.FormatInt(pgid, 10))
}
func (r *signalRecorder) SignalPID(pid int64, _ string, _ ProcessSignal) {
	r.sent = append(r.sent, "pid "+strconv.FormatInt(pid, 10))
}

// A pid in an old tree may belong to someone else by the time it is signalled:
// neither it nor its group may be touched.
func TestTreeSignalSkipsReusedPids(t *testing.T) {
	r := &signalRecorder{alive: map[int64]string{10: "other", 11: "born-11", 20: "other"}}
	s := &ProcessSupervisor{}
	s.options.Process = r
	s.signalVerifiedMembers([]ProcessTreeEntry{
		{Pid: 10, Pgid: 10, StartIdentity: "born-10"},
		{Pid: 11, Pgid: 10, StartIdentity: "born-11"},
		{Pid: 20, Pgid: 20, StartIdentity: "born-20"},
	}, 10, SignalKill, true)
	// The group led by this tree still has our 11 in it; 20 is a stranger now.
	if want := []string{"group 10"}; !reflect.DeepEqual(r.sent, want) {
		t.Fatalf("signalled %v, want %v", r.sent, want)
	}
}

// The real adapter compares the start time again at the moment of the signal.
func TestSignalPIDRefusesAnotherIncarnation(t *testing.T) {
	cmd := exec.Command("sleep", "30")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	exited := make(chan struct{})
	go func() { _ = cmd.Wait(); close(exited) }()
	t.Cleanup(func() { _ = cmd.Process.Kill(); <-exited })
	pid := int64(cmd.Process.Pid)
	observed, err := observedSystemProcess(pid)
	if err != nil || observed == nil || observed.Record.Posix == nil {
		t.Fatalf("cannot observe the child: %v", err)
	}
	adapter := &DefaultProcessAdapter{}
	adapter.SignalPID(pid, "Mon Jan  1 00:00:00 2001", SignalKill)
	select {
	case <-exited:
		t.Fatal("killed a process with another start time")
	case <-time.After(300 * time.Millisecond):
	}
	adapter.SignalPID(pid, observed.Record.Posix.StartIdentity, SignalKill)
	select {
	case <-exited:
	case <-time.After(5 * time.Second):
		t.Fatal("did not kill its own process")
	}
	if syscall.Kill(int(pid), 0) == nil {
		t.Fatal("still alive")
	}
}
