package supervisor

import (
	"testing"

	"github.com/ngosangns/hearth/go/internal/catalog"
	"github.com/ngosangns/hearth/go/internal/state"
)

// A service that moved into a process group of its own after it was started is
// still the same process (same pid, same start time). Stop must end it where it
// is now, and must not say "stopped" when it could not.
func movedService(t *testing.T) (*harness, int64) {
	t.Helper()
	h := buildHarness(oneServiceCatalog(argvVerified("api", catalog.ReadinessSpec{Kind: "process"})))
	if err := h.supervisor.Start("api", nil); err != nil {
		t.Fatal(err)
	}
	waitUntilActual(t, h.host, "api", state.ActualRunningUnready)
	pid := posixPid(t, h, "api")
	h.process.mu.Lock()
	record := h.process.state.alive[pid]
	record.Pgid = pid + 1000
	h.process.state.alive[pid] = record
	h.process.mu.Unlock()
	return h, pid
}

func TestStopEndsAServiceThatMovedToAnotherGroup(t *testing.T) {
	h, pid := movedService(t)
	if err := h.supervisor.Stop("api", nil); err != nil {
		t.Fatal(err)
	}
	if h.process.isAlive(pid) {
		t.Fatalf("stopped, but pid %d is alive; signals: %v", pid, h.process.signals())
	}
	if got := h.host.stateOf("api"); got.ActualState != state.ActualStopped {
		t.Fatalf("state: %s", got.ActualState)
	}
	for _, sig := range h.process.signals() {
		if sig.pid == pid {
			t.Fatalf("signalled the group it left: %v", h.process.signals())
		}
	}
}

func TestStopOfAMovedServiceIsRefusedWhenItCannotBeDone(t *testing.T) {
	for name, fault := range map[string]func(*harness, int64){
		"process tree unreadable": func(h *harness, _ int64) { h.process.setTreeUnknown() },
		"survives SIGKILL":        func(h *harness, pid int64) { h.process.markTermImmune(pid); h.process.markUnkillable(pid) },
	} {
		t.Run(name, func(t *testing.T) {
			h, pid := movedService(t)
			fault(h, pid)
			err := h.supervisor.Stop("api", nil)
			if err == nil {
				t.Fatalf("stop reported success; alive=%v signals=%v", h.process.isAlive(pid), h.process.signals())
			}
			if !h.process.isAlive(pid) {
				t.Fatal("test fault did not keep it alive")
			}
			if got := h.host.stateOf("api"); got.ActualState == state.ActualStopped {
				t.Fatal("recorded stopped while it runs")
			}
		})
	}
}
