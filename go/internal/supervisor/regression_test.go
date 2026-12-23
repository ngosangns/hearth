// Regression tests for defects found by the formal checks (formal/README.md).
// Each one fails on the code before its fix.
package supervisor

import (
	"context"
	"testing"
	"time"

	"github.com/ngosangns/hearth/go/internal/catalog"
	"github.com/ngosangns/hearth/go/internal/state"
)

func seedRunning(h *harness, id string, pid int64, actual state.ActualServiceState, kind state.ReadinessKind) {
	h.process.insertAlive(pid, "", "start-"+itoa(pid))
	h.host.seed(state.ServiceLifecycleState{
		ServiceID: id, DesiredState: state.DesiredRunning, ActualState: actual, Readiness: state.ReadinessReady,
		Generation: 1, ReadinessKind: &kind, CreatedAt: "x", UpdatedAt: "x",
		Identity: posixIdentity("old-instance", id, 1, "x", pid, pid, "start-"+itoa(pid), ""),
	})
}

// A: an adopted never-ending job must not block reconcile of later services.
func TestRegressionReconcileBlockedByAdoptedJob(t *testing.T) {
	cat := oneServiceCatalog(argvVerified("job", catalog.ReadinessSpec{Kind: "exit"}))
	cat.Services = append(cat.Services, argvVerified("api", catalog.ReadinessSpec{Kind: "process"}))
	h := buildHarness(cat)
	seedRunning(h, "job", 500, state.ActualRunning, state.ReadinessKindExit)
	seedRunning(h, "api", 501, state.ActualReady, state.ReadinessKindProcess)
	done := make(chan struct{})
	go func() { h.supervisor.Reconcile(); close(done) }()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Error("Reconcile blocked behind a running job")
	}
}

// E: a failed container stop must not leave the row "stopping".
func TestRegressionFailedStopLeavesStopping(t *testing.T) {
	h := buildHarness(oneServiceCatalog(argvVerified("api", catalog.ReadinessSpec{Kind: "process"})))
	if err := h.supervisor.Start("api", nil); err != nil {
		t.Fatal(err)
	}
	h.process.setTreeUnknown()
	if err := h.supervisor.Stop("api", nil); err == nil {
		t.Fatal("stop should fail")
	}
	if st := h.host.stateOf("api"); st.ActualState == state.ActualStopping {
		t.Errorf("row left %s after a failed stop", st.ActualState)
	}
}

// H: restart of one service must not kill a sibling with the same command.
func TestRegressionRestartKillsSibling(t *testing.T) {
	cat := oneServiceCatalog(withArgv(argvVerified("w1", catalog.ReadinessSpec{Kind: "process"}), []string{"worker"}))
	cat.Services = append(cat.Services, withArgv(argvVerified("w2", catalog.ReadinessSpec{Kind: "process"}), []string{"worker"}))
	h := buildHarness(cat)
	for _, id := range []string{"w1", "w2"} {
		if err := h.supervisor.Start(id, nil); err != nil {
			t.Fatal(err)
		}
	}
	other := posixPid(t, h, "w2")
	if err := h.supervisor.Restart("w1", nil); err != nil {
		t.Fatal(err)
	}
	if !h.process.isAlive(other) {
		t.Errorf("restart of w1 killed w2 (pid %d)", other)
	}
}

// H2: a disabled twin must not kill the enabled service.
func TestRegressionDisabledTwinKillsEnabled(t *testing.T) {
	cat := oneServiceCatalog(withArgv(argvVerified("on", catalog.ReadinessSpec{Kind: "process"}), []string{"worker"}))
	off := withArgv(argvVerified("off", catalog.ReadinessSpec{Kind: "process"}), []string{"worker"})
	off.Disabled = true
	cat.Services = append(cat.Services, off)
	h := buildHarness(cat)
	if err := h.supervisor.Start("on", nil); err != nil {
		t.Fatal(err)
	}
	pid := posixPid(t, h, "on")
	h.supervisor.StopDisabledServices()
	if !h.process.isAlive(pid) {
		t.Errorf("disabled twin killed the enabled service")
	}
}

// A failed stop must leave the process watched: its later exit is still seen.
func TestRegressionFailedStopStillWatchesTheProcess(t *testing.T) {
	h := buildHarness(oneServiceCatalog(argvVerified("api", catalog.ReadinessSpec{Kind: "process"})))
	if err := h.supervisor.Start("api", nil); err != nil {
		t.Fatal(err)
	}
	pid := posixPid(t, h, "api")
	h.process.setTreeUnknown()
	if err := h.supervisor.Stop("api", nil); err == nil {
		t.Fatal("stop should fail")
	}
	h.process.killExternally(pid, 1)
	waitUntilActual(t, h.host, "api", state.ActualFailed)
}

// A restart timer armed by a crash must not fire into a later run.
func TestRegressionStaleRestartTimer(t *testing.T) {
	delay := uint64(150)
	h := buildHarness(oneServiceCatalog(withRestart(
		argvVerified("api", catalog.ReadinessSpec{Kind: "process"}), "on-failure", nil, &delay)))
	if err := h.supervisor.Start("api", nil); err != nil {
		t.Fatal(err)
	}
	h.process.killExternally(posixPid(t, h, "api"), 1)
	waitUntilActual(t, h.host, "api", state.ActualFailed)
	// The user takes over: stop, start, and the new run crashes with no policy
	// time left to elapse before the old timer fires.
	if err := h.supervisor.Stop("api", nil); err != nil {
		t.Fatal(err)
	}
	if err := h.supervisor.Start("api", nil); err != nil {
		t.Fatal(err)
	}
	time.Sleep(100 * time.Millisecond)
	h.process.killExternally(posixPid(t, h, "api"), 1)
	waitUntilActual(t, h.host, "api", state.ActualFailed)
	time.Sleep(90 * time.Millisecond) // past the first timer, before the second
	if got := h.process.spawnCount("api"); got != 2 {
		t.Errorf("spawned %d times before the second delay elapsed", got)
	}
}

// The install-directory marker is relative: another checkout of the same
// project holding the port is not this service.
func TestRegressionMarkerHolderFromAnotherCheckout(t *testing.T) {
	h := buildHarness(oneServiceCatalog(shellService("app", ".", "cd svc && exec build/install/app/bin/app", 8080)))
	h.process.insertAlive(700, "other", "start-700")
	h.process.setCwd(700, "/somewhere/else/svc")
	profile, err := profileFor(h.host.Catalog(), "app")
	if err != nil {
		t.Fatal(err)
	}
	holder := PortHolder{Pid: 700, Pgid: 700, StartIdentity: "start-700", Command: "java -cp /somewhere/else/svc/build/install/app/lib/x.jar Main"}
	if h.supervisor.holderIsService(&holder, &profile) {
		t.Error("a process of another checkout was taken for this service")
	}
}

// A project daemon wraps the process adapter; the wrapper must keep matching
// disabled services by install directory.
func TestRegressionWrappedAdapterKeepsBatchMatcher(t *testing.T) {
	options := WithSharedInProcess(DefaultSupervisorOptions(t.TempDir(), t.TempDir(), nil), noShared{})
	if _, ok := options.Process.(batchMatcher); !ok {
		t.Fatalf("%T lost the batch matcher", options.Process)
	}
}

type noShared struct{}

func (noShared) RunAttach(context.Context, string, []string, func(string)) (int, error) {
	return 0, nil
}
func (noShared) RunDetach(context.Context, string, bool, bool) (int, error) { return 0, nil }
func (noShared) ProbeReady(context.Context, string) bool                    { return false }

// `hearth smp` of another HOME serves another shared root.
func TestRegressionSmpOfAnotherHome(t *testing.T) {
	saved := livePidHome
	defer func() { livePidHome = saved }()
	role := DaemonRole{Shared: true, Root: "/home/me/.hearth/shared"}
	smp := LiveProcess{Pid: 4242, Command: "/bin/hearth smp"}
	livePidHome = func(int64) (string, bool) { return "/tmp/isolated", true }
	if isDuplicateDaemon(smp, role) {
		t.Error("an smp of another HOME would be signalled")
	}
	livePidHome = func(int64) (string, bool) { return "/home/me", true }
	if !isDuplicateDaemon(smp, role) {
		t.Error("our own smp is not recognised")
	}
}
