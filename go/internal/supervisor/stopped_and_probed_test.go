package supervisor

import (
	"strings"
	"testing"
	"time"

	"github.com/ngosangns/hearth/go/internal/catalog"
	"github.com/ngosangns/hearth/go/internal/state"
)

// --- stop on a failed row ---

func failedToSpawn(t *testing.T) *harness {
	t.Helper()
	h := buildHarness(oneServiceCatalog(argvVerified("api", catalog.ReadinessSpec{Kind: "tcp", Port: port(8080)})))
	h.process.failSpawn("api", "no such file")
	if err := h.supervisor.Start("api", nil); err == nil {
		t.Fatal("the spawn must fail")
	}
	return h
}

func assertStopped(t *testing.T, h *harness, id string) *state.ServiceLifecycleState {
	t.Helper()
	st := h.host.stateOf(id)
	if st.ActualState != state.ActualStopped || st.DesiredState != state.DesiredStopped {
		t.Fatalf("actual %s, desired %s", st.ActualState, st.DesiredState)
	}
	return st
}

func TestStopOnAFailedRowWithNoProcessRecordsStopped(t *testing.T) {
	h := failedToSpawn(t)
	if err := h.supervisor.Stop("api", nil); err != nil {
		t.Fatal(err)
	}
	if st := assertStopped(t, h, "api"); st.Error != nil {
		t.Fatalf("error %q", *st.Error)
	}
}

func TestStopOnAFailedRowNamesWhoHoldsThePortAndLeavesIt(t *testing.T) {
	h := failedToSpawn(t)
	h.probes.setPortHolder(8080, 4242, "Other Jan  1 00:00:00 2024", "someone-else")
	if err := h.supervisor.Stop("api", nil); err != nil {
		t.Fatal(err)
	}
	st := assertStopped(t, h, "api")
	if st.Error == nil || !strings.Contains(*st.Error, "Port 8080 is held by") || !strings.Contains(*st.Error, "4242") {
		t.Fatalf("error %v", st.Error)
	}
	if !h.process.isAlive(4242) || len(h.process.signals())+len(h.process.pidSignals()) != 0 {
		t.Fatal("a process hearth does not own was signalled")
	}
}

// A service that ran and exited keeps the identity it had.
func TestStopOnAnExitedServiceNamesWhoHoldsThePort(t *testing.T) {
	h := buildHarness(oneServiceCatalog(argvVerified("api", catalog.ReadinessSpec{Kind: "tcp", Port: port(8080)})))
	h.probes.setTCPReady(8080, true)
	if err := h.supervisor.Start("api", nil); err != nil {
		t.Fatal(err)
	}
	h.process.killExternally(apiPid(t, h), 1)
	waitUntilActual(t, h.host, "api", state.ActualFailed)
	h.probes.setPortHolder(8080, 4242, "Other Jan  1 00:00:00 2024", "someone-else")

	if err := h.supervisor.Stop("api", nil); err != nil {
		t.Fatal(err)
	}
	if st := assertStopped(t, h, "api"); st.Error == nil || !strings.Contains(*st.Error, "4242") {
		t.Fatalf("error %v", st.Error)
	}
	if !h.process.isAlive(4242) {
		t.Fatal("the holder was stopped")
	}
}

// The pid a failed row remembers now belongs to another program.
func TestStopOnAFailedRowWhosePidWasReusedSignalsNothing(t *testing.T) {
	h := buildHarness(oneServiceCatalog(argvVerified("api", catalog.ReadinessSpec{Kind: "tcp", Port: port(8080)})))
	h.probes.setTCPReady(8080, true)
	if err := h.supervisor.Start("api", nil); err != nil {
		t.Fatal(err)
	}
	pid := apiPid(t, h)
	row := *h.host.stateOf("api")
	row.ActualState = state.ActualFailed
	h.host.seed(row)
	h.process.reusePid(pid, "Other Jan  2 00:00:00 2024", "someone-else")

	if err := h.supervisor.Stop("api", nil); err != nil {
		t.Fatal(err)
	}
	if st := assertStopped(t, h, "api"); st.Identity != nil {
		t.Fatalf("identity kept: %+v", st.Identity)
	}
	if !h.process.isAlive(pid) || len(h.process.signals())+len(h.process.pidSignals()) != 0 {
		t.Fatal("a reused pid was signalled")
	}
}

// --- tasks keep being probed ---

// scripted answers each tailnet or command probe with what the test sends, so
// a send returning means the loop has come back for the next one.
type scripted struct {
	*fakeProbeAdapter
	clock *fakeClock
	ask   chan bool
	at    chan int64
}

func (p *scripted) next() bool {
	p.at <- p.clock.NowMillis()
	return <-p.ask
}
func (p *scripted) Tailnet() bool { return p.next() }
func (p *scripted) Command(CommandContext, *catalog.CommandSpec, *string) *bool {
	v := p.next()
	return &v
}

// answer replies to the next probe and returns the clock at which it was made.
func (p *scripted) answer(t *testing.T, ready bool) int64 {
	t.Helper()
	select {
	case at := <-p.at:
		p.ask <- ready
		return at
	case <-time.After(3 * time.Second):
		t.Fatal("nothing probes the task any more")
		return 0
	}
}

func taskHarness(definition catalog.ServiceDefinition) (*harness, *scripted) {
	h := buildHarness(oneServiceCatalog(definition))
	probes := &scripted{fakeProbeAdapter: h.probes, clock: h.clock, ask: make(chan bool), at: make(chan int64)}
	h.supervisor.options.Probes = probes
	return h, probes
}

func tailnetTask() catalog.ServiceDefinition {
	return argvVerified("serve", catalog.ReadinessSpec{Kind: "tailnet"})
}

func commandTask() catalog.ServiceDefinition {
	definition := argvVerified("attach", catalog.ReadinessSpec{Kind: "command", Command: &catalog.CommandSpec{Argv: []string{"probe"}}})
	external := catalog.OwnershipExternal
	definition.Ownership = &external
	return definition
}

func startTask(t *testing.T, h *harness, p *scripted, id string) {
	t.Helper()
	done := make(chan error, 1)
	go func() { done <- h.supervisor.Start(id, nil) }()
	p.answer(t, true)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

func wantState(t *testing.T, h *harness, id string, want state.ActualServiceState) {
	t.Helper()
	if got := h.host.stateOf(id).ActualState; got != want {
		t.Fatalf("%s is %s, want %s", id, got, want)
	}
}

// twoFailuresThenRecovery expects the task to be ready, and leaves it ready.
func twoFailuresThenRecovery(t *testing.T, h *harness, p *scripted, id string) {
	t.Helper()
	p.answer(t, false)
	p.answer(t, true) // one failure changes nothing
	wantState(t, h, id, state.ActualReady)
	p.answer(t, false)
	p.answer(t, false)
	p.answer(t, false)
	wantState(t, h, id, state.ActualRunningUnready)
	p.answer(t, true)
	p.answer(t, true)
	wantState(t, h, id, state.ActualReady)
}

func TestAReadyTailnetTaskKeepsBeingProbed(t *testing.T) {
	h, p := taskHarness(tailnetTask())
	startTask(t, h, p, "serve")
	wantState(t, h, "serve", state.ActualReady)
	twoFailuresThenRecovery(t, h, p, "serve")

	// A stop that is refused does not end the probing.
	done := make(chan error, 1)
	go func() { done <- h.supervisor.Stop("serve", nil) }()
	var err error
	for waiting := true; waiting; {
		select {
		case err = <-done:
			waiting = false
		case <-p.at: // the old loop's probe, in flight
			p.ask <- true
		}
	}
	if err == nil {
		t.Fatal("a tailnet task with no stop command cannot be stopped")
	}
	p.answer(t, false)
	p.answer(t, false)
	p.answer(t, false)
	wantState(t, h, "serve", state.ActualRunningUnready)
}

func TestAReadyCommandTaskIsProbedEveryTenSecondsAndSoonerWhenFailing(t *testing.T) {
	h, p := taskHarness(commandTask())
	startTask(t, h, p, "attach")
	first := p.answer(t, true)
	second := p.answer(t, false)
	third := p.answer(t, true)
	if second-first < 10_000 {
		t.Fatalf("a ready task was probed again after %dms", second-first)
	}
	if third-second >= 10_000 {
		t.Fatalf("after a failure it waited %dms", third-second)
	}
	twoFailuresThenRecovery(t, h, p, "attach")
}

// A daemon that restarts takes up the probing of the tasks it finds ready.
func TestReconcileResumesProbingAReadyTask(t *testing.T) {
	h, p := taskHarness(commandTask())
	h.host.seed(state.ServiceLifecycleState{ServiceID: "attach", Generation: 1, ActualState: state.ActualReady, DesiredState: state.DesiredRunning})
	h.supervisor.Reconcile()
	p.answer(t, false)
	p.answer(t, false)
	p.answer(t, false)
	wantState(t, h, "attach", state.ActualRunningUnready)
}

// --- a removed container ---

// goneContainer is a started container that has since been removed, in a
// supervisor that has no watcher on it yet, as after a daemon restart.
func goneContainer(t *testing.T) *harness {
	t.Helper()
	h := buildHarness(oneServiceCatalog(containerService("db", "proj-db", "run db")))
	if err := h.supervisor.Start("db", nil); err != nil {
		t.Fatal(err)
	}
	h.supervisor.active.Lock()
	delete(h.supervisor.actives, "db")
	h.supervisor.active.Unlock()
	h.process.mu.Lock()
	delete(h.process.state.containerRecords, "proj-db")
	h.process.mu.Unlock()
	return h
}

// status sees it before any watcher.
func TestARemovedContainerSeenByStatusIsFailedNotOrphaned(t *testing.T) {
	h := goneContainer(t)
	if err := h.supervisor.Status("db"); err != nil {
		t.Fatal(err)
	}
	wantState(t, h, "db", state.ActualFailed)
}

// With a watcher running, status leaves the row for it to record, so that
// `restart:` still applies.
func TestARemovedContainerWithAWatcherIsLeftToIt(t *testing.T) {
	h := goneContainer(t)
	row := h.host.stateOf("db")
	profile, err := profileFor(h.host.Catalog(), "db")
	if err != nil {
		t.Fatal(err)
	}
	h.supervisor.armAdoptedWatch("db", *row.Identity, profile.Command, row.Generation, h.supervisor.currentToken("db"))
	if err := h.supervisor.Status("db"); err != nil {
		t.Fatal(err)
	}
	if got := h.host.stateOf("db").ActualState; got == state.ActualOrphaned {
		t.Fatal("status orphaned a removed container")
	}
	waitUntilActual(t, h.host, "db", state.ActualFailed)
}
