// Model-based test: random sequences of starts, stops, restarts, crashes,
// forks, daemon restarts and adoptions against the real supervisor and a fake
// process table that also holds processes hearth must never touch.
//
//	HEARTH_FORMAL_SEED=7 HEARTH_FORMAL_RUNS=2000 go test -run Model ./internal/supervisor
package supervisor

import (
	"fmt"
	"math/rand/v2"
	"os"
	"strconv"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ngosangns/hearth/go/internal/catalog"
	"github.com/ngosangns/hearth/go/internal/state"
)

func formalEnv(name string, fallback uint64) uint64 {
	if v, err := strconv.ParseUint(os.Getenv(name), 10, 64); err == nil && v > 0 {
		return v
	}
	return fallback
}

// daemonHost is one daemon's view of the shared state; a killed daemon's
// goroutines can no longer write.
type daemonHost struct {
	*fakeHost
	instance string
	dead     atomic.Bool
}

func (h *daemonHost) InstanceID() string { return h.instance }
func (h *daemonHost) SetServiceState(next *state.ServiceLifecycleState) {
	if !h.dead.Load() {
		h.fakeHost.SetServiceState(next)
	}
}

type world struct {
	t          *testing.T
	trace      []string
	host       *fakeHost
	process    *fakeProcAdapter
	probes     *fakeProbeAdapter
	daemon     *daemonHost
	sup        *ProcessSupervisor
	daemons    int
	bystanders []int64
	strangers  int64 // made so far: a pid with the same start time is never used twice
}

var modelServices = []string{"api", "web", "twin1", "twin2", "crashy"}

func modelCatalog() catalog.ServiceCatalog {
	process := catalog.ReadinessSpec{Kind: "process"}
	delay := uint64(1)
	max := uint32(2)
	services := []catalog.ServiceDefinition{
		argvVerified("api", process),
		argvVerified("web", catalog.ReadinessSpec{Kind: "tcp", Port: port(8080)}),
		withArgv(argvVerified("twin1", process), []string{"worker"}),
		withArgv(argvVerified("twin2", process), []string{"worker"}),
		withRestart(argvVerified("crashy", process), "on-failure", &max, &delay),
	}
	return catalog.ServiceCatalog{Services: services, Groups: map[string][]string{}, StartFailurePolicy: catalog.StartFailureStopOnFirstFailureKeepStarted}
}

// idleClock gives the processor back while it "sleeps". With the plain fake
// clock every readiness loop spins, and the runs starve each other.
type idleClock struct{ *fakeClock }

func (c idleClock) Sleep(millis int64) {
	c.fakeClock.Sleep(millis)
	time.Sleep(100 * time.Microsecond)
}

func (w *world) boot() {
	if w.daemon != nil {
		w.daemon.dead.Store(true)
		w.sup.BeginShutdown()
		w.sup.DetachAllOutput()
	}
	w.daemons++
	host := &daemonHost{fakeHost: w.host, instance: fmt.Sprintf("daemon-%d", w.daemons)}
	w.daemon = host
	w.sup = NewProcessSupervisor(host, SupervisorOptions{
		Process: w.process, Probes: w.probes, RunBuild: newFakeRunBuild(), Preparation: noPreparation{},
		Clock: idleClock{newFakeClock()}, ReadinessBackoffMs: 5, TerminationGraceMs: 50,
		IsClosing: func() bool { return host.dead.Load() },
	})
	w.sup.Reconcile()
}

// bystander is a process hearth has no claim on, optionally leading the group
// that a foreign server is in.
func (w *world) bystander() int64 {
	pid := 700_000 + w.strangers*10
	w.strangers++
	w.process.insertAlive(pid, "bystander", "by-"+itoa(pid))
	w.bystanders = append(w.bystanders, pid)
	return pid
}

func (w *world) livePid(id string) (int64, bool) {
	st := w.host.stateOf(id)
	if st == nil || st.Identity == nil || !w.process.isAlive(st.Identity.PidValue()) {
		return 0, false
	}
	return st.Identity.PidValue(), true
}

// stale reports a row that still claims a process that has died. Watchers of
// adopted processes notice on their next sample, up to treeSampleInterval later.
func (w *world) stale() bool {
	for _, id := range modelServices {
		st := w.host.stateOf(id)
		if st != nil && (st.ActualState == state.ActualReady || st.ActualState == state.ActualRunningUnready) &&
			st.Identity != nil && !w.process.isAlive(st.Identity.PidValue()) {
			return true
		}
	}
	return false
}

// settle waits for exit watchers and restart timers to finish writing.
func (w *world) settle() {
	for deadline := time.Now().Add(2 * time.Second); w.stale() && time.Now().Before(deadline); {
		time.Sleep(5 * time.Millisecond)
	}
	quiet, last := 0, w.host.stateWritesCount()
	for deadline := time.Now().Add(2 * time.Second); quiet < 4 && time.Now().Before(deadline); {
		time.Sleep(2 * time.Millisecond)
		// A held queue is an operation in flight, such as an automatic restart that has not
		// written its next state yet.
		if now := w.host.stateWritesCount(); now != last || w.sup.queues.Len() > 0 {
			quiet, last = 0, now
		} else {
			quiet++
		}
	}
}

func (w *world) fail(format string, args ...any) {
	w.t.Helper()
	w.t.Fatalf("%s\ntrace: %v", fmt.Sprintf(format, args...), w.trace)
}

func (w *world) check() {
	w.t.Helper()
	for _, pid := range w.bystanders {
		if !w.process.isAlive(pid) {
			w.fail("bystander %d was killed", pid)
		}
	}
	owners := map[int64]string{}
	for _, id := range modelServices {
		st := w.host.stateOf(id)
		if st == nil {
			continue
		}
		switch st.ActualState {
		case state.ActualQueuedStart, state.ActualPreparing, state.ActualStarting, state.ActualStopping:
			w.fail("%s left %s with nothing in flight", id, st.ActualState)
		case state.ActualReady, state.ActualRunningUnready:
			if st.Identity == nil {
				w.fail("%s is %s without an identity", id, st.ActualState)
			}
			if !w.process.isAlive(st.Identity.PidValue()) {
				w.fail("%s is %s but pid %d is dead", id, st.ActualState, st.Identity.PidValue())
			}
		}
		if pid, ok := w.livePid(id); ok {
			if other, taken := owners[pid]; taken {
				w.fail("pid %d owned by both %s and %s", pid, other, id)
			}
			owners[pid] = id
		}
	}
}

func (w *world) step(rng *rand.Rand) {
	id := modelServices[rng.IntN(len(modelServices))]
	before, wasLive := w.livePid(id)
	others := map[string]int64{}
	for _, other := range modelServices {
		if pid, ok := w.livePid(other); ok && other != id {
			others[other] = pid
		}
	}
	op := []string{"start", "stop", "restart", "crash", "fork", "daemon-restart", "foreign-server", "status"}[rng.IntN(8)]
	w.trace = append(w.trace, op+":"+id)
	var err error
	switch op {
	case "start":
		err = w.sup.Start(id, nil)
	case "stop":
		err = w.sup.Stop(id, nil)
	case "restart":
		err = w.sup.Restart(id, nil)
	case "status":
		err = w.sup.Status(id)
	case "crash":
		if wasLive {
			// Sometimes the server forks and dies before any tree sample.
			var child int64
			if record := w.process.recordOf(before); record.Pgid == before && rng.IntN(2) == 0 {
				child = w.process.forkInGroup(before)
				w.trace = append(w.trace, "fork-then-crash")
			}
			w.process.killExternally(before, int32(rng.IntN(2)))
			for deadline := time.Now().Add(2 * time.Second); child != 0 && w.process.isAlive(child) && time.Now().Before(deadline); {
				time.Sleep(5 * time.Millisecond)
			}
			if child != 0 && w.process.isAlive(child) {
				w.fail("%s crashed and left pid %d of its group running", id, child)
			}
		}
	case "fork":
		if wasLive {
			if rng.IntN(2) == 0 {
				w.process.forkInGroup(before)
			} else {
				w.process.forkIntoOwnGroup(before)
			}
		}
	case "daemon-restart":
		w.boot()
	case "foreign-server":
		// "web" started by hand from a shell job that holds other processes.
		if _, up := w.livePid("web"); up {
			return
		}
		leader := w.bystander()
		pid := w.bystander()
		w.bystanders = w.bystanders[:len(w.bystanders)-1]
		w.process.mu.Lock()
		record := w.process.state.alive[pid]
		record.Pgid = leader
		record.CommandLine = "web"
		record.CommandFingerprint = NormalizeObservedCommandFingerprint("web")
		w.process.state.alive[pid] = record
		w.process.mu.Unlock()
		w.probes.setPortHolder(8080, pid, record.StartIdentity, "web")
		seedExternallyOwned(w.host, "web", state.DesiredRunning, "held")
		w.sup.Reconcile()
	}
	w.settle()
	if op == "stop" && err == nil && wasLive && w.process.isAlive(before) {
		w.fail("stop of %s succeeded but pid %d is alive", id, before)
	}
	if op == "stop" || op == "restart" || op == "start" {
		for other, pid := range others {
			if !w.process.isAlive(pid) {
				w.fail("%s of %s killed %s (pid %d)", op, id, other, pid)
			}
		}
	}
	w.check()
}

func TestModelRandomLifecycles(t *testing.T) {
	seed, runs := formalEnv("HEARTH_FORMAL_SEED", 1), formalEnv("HEARTH_FORMAL_RUNS", 200)
	for run := uint64(0); run < runs; run++ {
		t.Run(fmt.Sprintf("seed=%d", seed+run), func(t *testing.T) {
			// Each run has its own world. They mostly wait, so they wait together.
			t.Parallel()
			rng := rand.New(rand.NewPCG(seed+run, 0))
			w := &world{t: t, host: newFakeHost(modelCatalog()), process: newFakeProcAdapter()}
			w.probes = newFakeProbeAdapterWithProcess(w.process)
			w.probes.setTCPReady(8080, true)
			w.boot()
			defer func() { w.daemon.dead.Store(true); w.sup.BeginShutdown() }()
			for i := 0; i < 30; i++ {
				w.step(rng)
			}
		})
	}
}

func (f *fakeProcAdapter) recordOf(pid int64) PosixProcessRecord {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.state.alive[pid]
}
