// Regression tests for defects found by the formal checks (formal/README.md).
// Each one fails on the code before its fix.
package manager

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/ngosangns/hearth/go/internal/catalog"
	"github.com/ngosangns/hearth/go/internal/fileio"
	"github.com/ngosangns/hearth/go/internal/paths"
	"github.com/ngosangns/hearth/go/internal/state"
)

func regressionService(id, shell string, kind string) catalog.ServiceDefinition {
	cmd := catalog.ServiceCommand{Command: catalog.CommandSpec{Shell: shell}, Cwd: "."}
	return catalog.ServiceDefinition{ID: id, Profiles: catalog.ServiceProfiles{Run: catalog.ServiceRunProfile{
		CommandStatus: "verified", Command: &cmd, Readiness: catalog.ReadinessSpec{Kind: kind}}}}
}

func regressionBoot(t *testing.T, services ...catalog.ServiceDefinition) *HearthManager {
	root := t.TempDir()
	m, err := Bootstrap(HearthManagerOptions{Root: &root, Catalog: catalog.ServiceCatalog{Services: services, Groups: map[string][]string{}, StartFailurePolicy: catalog.StartFailureStopOnFirstFailureKeepStarted}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { (&StopServicesOnDrop{Manager: m}).Stop(); m.CloseServer() })
	return m
}

func regressionPost(t *testing.T, m *HearthManager, path string, body map[string]any) map[string]any {
	data, _ := json.Marshal(body)
	req, _ := http.NewRequest("POST", m.BaseURL()+path, bytes.NewReader(data))
	req.Header.Set("Authorization", "Bearer "+m.BearerToken())
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("x-hearth-protocol", "3")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	raw, _ := io.ReadAll(res.Body)
	out := map[string]any{}
	_ = json.Unmarshal(raw, &out)
	if res.StatusCode >= 300 {
		t.Fatalf("%s: %d %s", path, res.StatusCode, raw)
	}
	return out
}

func regressionWait(t *testing.T, what string, d time.Duration, ok func() bool) {
	deadline := time.Now().Add(d)
	for !ok() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out: %s", what)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// M: stop must be able to stop a running readiness:exit job.
func TestRegressionStopRunningJob(t *testing.T) {
	m := regressionBoot(t, regressionService("job", "sleep 30", "exit"))
	regressionPost(t, m, "/v1/operations", map[string]any{"requestId": "a", "serviceId": "job", "action": "start"})
	regressionWait(t, "running", 30*time.Second, func() bool { return m.ServiceState("job").ActualState == state.ActualRunning })
	regressionPost(t, m, "/v1/operations", map[string]any{"requestId": "b", "serviceId": "job", "action": "stop"})
	regressionWait(t, "stopped", 8*time.Second, func() bool { return m.ServiceState("job").ActualState == state.ActualStopped })
}

// L: concurrent retries of one requestId run the operation once.
func TestRegressionRequestIDRace(t *testing.T) {
	for round := 0; round < 200; round++ {
		s := NewOperationScheduler(NewEventStore(0, ""))
		var mu sync.Mutex
		runs := 0
		var wg sync.WaitGroup
		id := "svc"
		start := make(chan struct{})
		var ops []*state.Operation
		for i := 0; i < 8; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				<-start
				op, err := s.Schedule(OperationInput{RequestID: "r", Kind: state.OperationKindService, ServiceID: &id}, func(*OperationHandle) *state.OperationError {
					mu.Lock()
					runs++
					mu.Unlock()
					return nil
				}, nil)
				if err == nil {
					mu.Lock()
					ops = append(ops, op)
					mu.Unlock()
				}
			}()
		}
		close(start)
		wg.Wait()
		for _, op := range ops {
			s.Wait(op)
		}
		mu.Lock()
		n := runs
		mu.Unlock()
		if n != 1 {
			t.Fatalf("round %d: one requestId ran %d times", round, n)
		}
	}
}

// Operations on one service run in the order they were accepted.
func TestRegressionOperationOrder(t *testing.T) {
	for round := 0; round < 300; round++ {
		s := NewOperationScheduler(NewEventStore(0, ""))
		id := "svc"
		var mu sync.Mutex
		var order []int
		var last *state.Operation
		for i := 0; i < 6; i++ {
			i := i
			op, _ := s.Schedule(OperationInput{RequestID: string(rune('a' + i)), Kind: state.OperationKindService, ServiceID: &id}, func(*OperationHandle) *state.OperationError {
				mu.Lock()
				order = append(order, i)
				mu.Unlock()
				return nil
			}, nil)
			last = op
		}
		s.Wait(last)
		regressionWait(t, "all", time.Second, func() bool { mu.Lock(); defer mu.Unlock(); return len(order) == 6 })
		for i, v := range order {
			if i != v {
				t.Fatalf("round %d: ran in order %v", round, order)
			}
		}
	}
}

// B: rows a dead daemon left in flight must not stay in flight.
func TestRegressionTransientRowAfterCrash(t *testing.T) {
	root := t.TempDir()
	rt := paths.ResolveRuntimeDirectory(root, "")
	store := NewAtomicStateStore(fileio.New(true), rt)
	st := &state.PersistedManagerState{Services: map[string]*state.ServiceLifecycleState{"api": {
		ServiceID: "api", DesiredState: state.DesiredRunning, ActualState: state.ActualPreparing,
		Readiness: state.ReadinessUnknown, Generation: 1, CreatedAt: "x", UpdatedAt: "x"}}}
	if err := store.Save(st); err != nil {
		t.Fatal(err)
	}
	m, err := Bootstrap(HearthManagerOptions{Root: &root, Catalog: catalog.ServiceCatalog{Services: []catalog.ServiceDefinition{regressionService("api", "sleep 30", "process")}, Groups: map[string][]string{}, StartFailurePolicy: catalog.StartFailureStopOnFirstFailureKeepStarted}})
	if err != nil {
		t.Fatal(err)
	}
	defer m.CloseServer()
	defer m.Close()
	time.Sleep(500 * time.Millisecond)
	if got := m.ServiceState("api").ActualState; got == state.ActualPreparing {
		t.Errorf("row still %s with nothing driving it", got)
	}
}

// Reload: a start accepted while a reload is stopping removed services must not
// leave a process behind for a service the new catalog no longer has.
func TestRegressionReloadVersusStart(t *testing.T) {
	m := regressionBoot(t, regressionService("new", "exec sleep 30", "process"), regressionService("stubborn", "trap '' TERM; while :; do sleep 0.2; done", "process"))
	regressionPost(t, m, "/v1/operations", map[string]any{"requestId": "a", "serviceId": "stubborn", "action": "start"})
	regressionWait(t, "up", 30*time.Second, func() bool { return m.ServiceState("stubborn").ActualState == state.ActualRunningUnready })
	done := make(chan struct{})
	go func() {
		defer close(done)
		if _, err := m.ReloadCatalog(catalog.ServiceCatalog{Groups: map[string][]string{}, Services: []catalog.ServiceDefinition{regressionService("other", "true", "process")}, StartFailurePolicy: catalog.StartFailureStopOnFirstFailureKeepStarted}); err != nil {
			t.Error(err)
		}
	}()
	time.Sleep(time.Second)
	regressionPost(t, m, "/v1/operations", map[string]any{"requestId": "b", "serviceId": "new", "action": "start"})
	<-done
	time.Sleep(3 * time.Second)
	m.stateMu.Lock()
	row := m.state.Services["new"]
	m.stateMu.Unlock()
	if row != nil && row.ActualState != state.ActualStopped {
		t.Errorf("removed service left %s (identity %v)", row.ActualState, row.Identity != nil)
		if row.Identity != nil {
			_ = syscall.Kill(-int(row.Identity.PgidValue()), syscall.SIGKILL)
		}
	}
}

// R: a daemon killed while claiming the lock must not brick the project.
func TestRegressionClaimCrashWindow(t *testing.T) {
	for _, files := range []string{"metadata-only", "proof-before-port"} {
		rt := t.TempDir() + "/rt"
		io := fileio.New(true)
		md := state.ManagerMetadata{Version: 1, ProtocolVersion: 3, InstanceID: "dead", Pid: 999999, Port: 0, StartedAt: "2020-01-01T00:00:00.000Z"}
		if files == "proof-before-port" {
			if _, err := ClaimLock(io, rt, &md, "tok", NewHTTPHealthcheck(&http.Client{})); err != nil {
				t.Fatal(err)
			}
			md.Port = 1
			data, _ := json.Marshal(&md)
			if err := io.WriteFile(paths.MetadataPath(rt), string(data)); err != nil {
				t.Fatal(err)
			}
		} else {
			data, _ := json.Marshal(&md)
			if err := io.EnsureDirectory(rt); err != nil {
				t.Fatal(err)
			}
			if _, err := io.CreateExclusive(paths.MetadataPath(rt), string(data)); err != nil {
				t.Fatal(err)
			}
		}
		old := time.Now().Add(-time.Minute)
		_ = os.Chtimes(paths.LockDir(rt), old, old)
		next := md
		next.InstanceID, next.Pid, next.Port = "new", int64(os.Getpid()), 0
		if _, err := ClaimLock(io, rt, &next, "tok2", NewHTTPHealthcheck(&http.Client{})); err != nil {
			t.Errorf("%s: %v", files, err)
		}
	}
}

// J: an unreadable state.json must be preserved and reported, not overwritten.
func TestRegressionUnsafeStateFile(t *testing.T) {
	rt := t.TempDir() + "/rt"
	store := NewAtomicStateStore(fileio.New(true), rt)
	var reports []string
	store.ReportError = func(m string) { reports = append(reports, m) }
	if err := os.MkdirAll(rt, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(store.Path, []byte(`{"version":1,"services":{}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	store.Load()
	entries, _ := os.ReadDir(rt)
	if len(reports) == 0 && len(entries) == 1 && entries[0].Name() == "state.json" {
		t.Errorf("unsafe state.json ignored silently and left to be overwritten")
	}
}

// Many claimers against one stale lock: at most one may end up owning it.
func TestRegressionConcurrentClaimOfAStaleLock(t *testing.T) {
	for round := 0; round < 15; round++ {
		rt := t.TempDir() + "/rt"
		io := fileio.New(true)
		dead := state.ManagerMetadata{Version: 1, ProtocolVersion: 3, InstanceID: "dead", Pid: 999999, Port: 1, StartedAt: "2020-01-01T00:00:00.000Z"}
		if _, err := ClaimLock(io, rt, &dead, "tok", NewHTTPHealthcheck(&http.Client{})); err != nil {
			t.Fatal(err)
		}
		var claims sync.WaitGroup
		wins := make(chan struct{}, 6)
		for i := 0; i < 6; i++ {
			claims.Add(1)
			// Port 0 and a live pid: the losers wait until the directory is replaced below.
			next := state.ManagerMetadata{Version: 1, ProtocolVersion: 3, InstanceID: uuid.NewString(), Pid: int64(os.Getpid()), Port: 0, StartedAt: now()}
			dir := rt
			go func() {
				defer claims.Done()
				if _, err := ClaimLock(io, dir, &next, "tok-"+next.InstanceID, NewHTTPHealthcheck(&http.Client{})); err == nil {
					wins <- struct{}{}
				}
			}()
		}
		// The winner takes as long as the machine needs; a second one would follow close behind.
		n := 0
		select {
		case <-wins:
			n = 1
		case <-time.After(30 * time.Second):
		}
		for settled := time.After(500 * time.Millisecond); n > 0; {
			select {
			case <-wins:
				n++
				continue
			case <-settled:
			}
			break
		}
		// Release the waiters: a lock directory they refuse ends their loop.
		// A waiter can recreate the directory between the two calls, so retry, and
		// let every claimer return before TempDir cleanup runs.
		regressionWait(t, "runtime directory replaced", 10*time.Second, func() bool {
			_ = os.RemoveAll(rt)
			return os.WriteFile(rt, nil, 0o600) == nil
		})
		claims.Wait()
		if n != 1 {
			t.Fatalf("round %d: %d claimers own the lock", round, n)
		}
	}
}

// A stop for one service of a bulk start interrupts it and runs without waiting
// for the rest of the bulk.
func TestRegressionStopDuringBulkStart(t *testing.T) {
	m := regressionBoot(t, regressionService("job", "exec sleep 30", "exit"), regressionService("other", "exec sleep 30", "exit"))
	regressionPost(t, m, "/v1/operations/bulk-start", map[string]any{"requestId": "a", "targets": []string{"job", "other"}})
	regressionWait(t, "both running", 30*time.Second, func() bool {
		return m.ServiceState("job").ActualState == state.ActualRunning && m.ServiceState("other").ActualState == state.ActualRunning
	})
	regressionPost(t, m, "/v1/operations", map[string]any{"requestId": "b", "serviceId": "job", "action": "stop"})
	regressionWait(t, "job stopped", 10*time.Second, func() bool { return m.ServiceState("job").ActualState == state.ActualStopped })
	if got := m.ServiceState("other").ActualState; got != state.ActualRunning {
		t.Errorf("other is %s", got)
	}
}

// A stop must also end a start that is still in its preparation command.
func TestRegressionStopDuringPreparation(t *testing.T) {
	cwd := "."
	svc := regressionService("api", "exec sleep 30", "process")
	svc.Profiles.Run.PreparationCommand = &catalog.PreparationCommand{Command: catalog.CommandSpec{Shell: "sleep 30"}, Cwd: &cwd}
	m := regressionBoot(t, svc)
	regressionPost(t, m, "/v1/operations", map[string]any{"requestId": "a", "serviceId": "api", "action": "start"})
	regressionWait(t, "preparing", 10*time.Second, func() bool { return m.ServiceState("api").ActualState == state.ActualPreparing })
	regressionPost(t, m, "/v1/operations", map[string]any{"requestId": "b", "serviceId": "api", "action": "stop"})
	regressionWait(t, "stopped", 8*time.Second, func() bool { return m.ServiceState("api").ActualState == state.ActualStopped })
}
