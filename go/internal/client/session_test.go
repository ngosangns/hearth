package client

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/ngosangns/hearth/go/internal/catalog"
	"github.com/ngosangns/hearth/go/internal/fileio"
	"github.com/ngosangns/hearth/go/internal/manager"
	"github.com/ngosangns/hearth/go/internal/paths"
	"github.com/ngosangns/hearth/go/internal/state"
)

func sessionCatalog() catalog.ServiceCatalog {
	command := catalog.ServiceCommand{Command: catalog.CommandSpec{Shell: "exec sleep 30"}, Cwd: "."}
	return catalog.ServiceCatalog{
		Services: []catalog.ServiceDefinition{{ID: "web", URLs: []catalog.ServiceURL{{URL: "http://localhost:1"}},
			Profiles: catalog.ServiceProfiles{Run: catalog.ServiceRunProfile{
				CommandStatus: "verified", Command: &command, Readiness: catalog.ReadinessSpec{Kind: "process"}}}}},
		Groups: map[string][]string{}, StartFailurePolicy: catalog.StartFailureStopOnFirstFailureKeepStarted,
	}
}

func bootSession(t *testing.T, root string, cat catalog.ServiceCatalog) *manager.HearthManager {
	t.Helper()
	m, err := manager.Bootstrap(manager.HearthManagerOptions{Root: &root, Catalog: cat})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { (&manager.StopServicesOnDrop{Manager: m}).Stop(); m.CloseServer() })
	return m
}

// A client that outlives its daemon: the next call finds the new one, with its
// new port and token, without the caller doing anything. The event watch says
// the daemon is gone and then resyncs from a fresh snapshot.
func TestClientSurvivesADaemonRestart(t *testing.T) {
	root, cat := t.TempDir(), sessionCatalog()
	first := bootSession(t, root, cat)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	c := NewManagerClient(root, &cat)

	every := func() error {
		info, err := c.ManagerInfo(ctx)
		if err != nil || info.ProtocolVersion != state.ProtocolVersion {
			return errors.Join(errors.New("info"), err)
		}
		if services, err := c.Services(ctx); err != nil || len(services) != 1 {
			return errors.Join(errors.New("services"), err)
		}
		if urls, err := c.URLs(ctx); err != nil || len(urls.URLs) == 0 {
			return errors.Join(errors.New("urls"), err)
		}
		if got, err := c.Catalog(ctx); err != nil || len(got.Services) != 1 {
			return errors.Join(errors.New("catalog"), err)
		}
		size := uint64(100)
		if _, err := c.DaemonLog(ctx, &size); err != nil {
			return err
		}
		if _, err := c.DaemonPID(ctx); err != nil {
			return err
		}
		if raw, err := c.Request(ctx, "/v1/services", http.MethodGet, nil); err != nil || raw["services"] == nil {
			return errors.Join(errors.New("request"), err)
		}
		return nil
	}
	if err := every(); err != nil {
		t.Fatal(err)
	}
	events := c.Watch(ctx, nil, nil)
	wait := func(kind EventKind) Event {
		t.Helper()
		for event := range events {
			if event.Kind == kind {
				return event
			}
		}
		t.Fatalf("watch ended before event kind %v", kind)
		return Event{}
	}
	epoch := wait(EventKindReplay).Replay.Epoch

	first.Close()
	first.CloseServer()
	wait(EventKindUnavailable)
	if _, err := c.Services(ctx); err == nil || !IsConnectionFailure(err) && !errors.Is(err, &Error{Kind: KindUnavailable}) {
		t.Fatalf("with no daemon: %v", err)
	}

	bootSession(t, root, cat)
	wait(EventKindSnapshot)
	if next := wait(EventKindReplay).Replay.Epoch; next == epoch {
		t.Fatal("the new daemon kept the old epoch")
	}
	if err := every(); err != nil {
		t.Fatalf("after restart: %v", err)
	}
	operation, err := c.BulkStart(ctx, []string{"web"}, false)
	if err != nil {
		t.Fatal(err)
	}
	if done, err := c.Wait(ctx, operation.ID, nil); err != nil || done.Status != state.OpStatusSucceeded {
		t.Fatalf("bulk start: %+v %v", done, err)
	}
	if got, err := c.Operation(ctx, operation.ID); err != nil || got.ID != operation.ID {
		t.Fatalf("operation: %+v %v", got, err)
	}
	if _, err := c.Operation(ctx, "../escape"); err == nil {
		t.Fatal("an id with a path in it was sent")
	}
}

// published writes what a daemon on port would have written, proof included.
func published(t *testing.T, root string, port int, protocol uint32) {
	t.Helper()
	io := fileio.New(true)
	runtimeDirectory := paths.ResolveRuntimeDirectory(root, "")
	metadata := state.ManagerMetadata{Version: 1, ProtocolVersion: protocol, InstanceID: "test",
		Pid: int64(os.Getpid()), StartedAt: "2026-01-01T00:00:00Z"}
	if err := os.MkdirAll(filepath.Dir(runtimeDirectory), 0o700); err != nil {
		t.Fatal(err)
	}
	const token = "0123456789012345678901234567890123456789"
	lock, err := manager.ClaimLock(io, runtimeDirectory, &metadata, token, nil)
	if err != nil {
		t.Fatal(err)
	}
	metadata.Port = uint16(port)
	raw, _ := json.Marshal(metadata)
	if err := io.WriteFile(lock.MetadataPath, string(raw)); err != nil {
		t.Fatal(err)
	}
	proof := manager.CreateLockOwnershipProof(*manager.ReadLockOwnershipKey(io, runtimeDirectory), &metadata, token)
	raw, _ = json.Marshal(proof)
	if err := io.WriteFile(lock.ProofPath, string(raw)); err != nil {
		t.Fatal(err)
	}
}

func serverPort(t *testing.T, handler http.HandlerFunc) int {
	t.Helper()
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	_, port, _ := net.SplitHostPort(server.Listener.Addr().String())
	n, _ := strconv.Atoi(port)
	return n
}

// What a client is told when the daemon it finds is not one it may use.
func TestDiscoveryRefusals(t *testing.T) {
	cat := sessionCatalog()
	ctx := context.Background()
	calls := 0
	status := func(code int, body string) int {
		return serverPort(t, func(w http.ResponseWriter, _ *http.Request) {
			calls++
			w.WriteHeader(code)
			_, _ = w.Write([]byte(body))
		})
	}
	for name, c := range map[string]struct {
		port     int
		protocol uint32
		kind     ErrorKind
	}{
		"expired token":   {status(401, `{"error":{"code":"unauthorized","message":"x"}}`), state.ProtocolVersion, KindUnauthorized},
		"other protocol":  {status(200, `{}`), state.ProtocolVersion + 1, KindProtocol},
		"nothing answers": {1, state.ProtocolVersion, KindUnavailable},
	} {
		root := t.TempDir()
		published(t, root, c.port, c.protocol)
		if _, err := RequireClientFor(ctx, root, &cat); !errors.Is(err, &Error{Kind: c.kind}) {
			t.Errorf("%s: %v", name, err)
		}
		// The recorded pid is alive, so Ensure must not start a second daemon.
		spawned := false
		_, err := Ensure(ctx, root, &Options{Catalog: &cat, SpawnDaemon: func(string) { spawned = true }})
		if name != "expired token" && (err == nil || spawned) {
			t.Errorf("%s: ensure %v, spawned %v", name, err, spawned)
		}
	}
	if _, err := RequireClientFor(ctx, t.TempDir(), &cat); !errors.Is(err, &Error{Kind: KindUnavailable}) {
		t.Fatalf("no daemon: %v", err)
	}

	// Files that do not prove who wrote them are not trusted: no request, so
	// the token never leaves.
	root := t.TempDir()
	published(t, root, status(200, `{}`), state.ProtocolVersion)
	token := paths.TokenPath(paths.ResolveRuntimeDirectory(root, ""))
	if err := os.WriteFile(token, []byte("someone-elses"), 0o600); err != nil {
		t.Fatal(err)
	}
	calls = 0
	if got := Discover(ctx, root, &cat); got.Kind != DiscoveryMalformed || calls != 0 {
		t.Fatalf("tampered token: discovery %v after %d calls", got.Kind, calls)
	}

	// A daemon that holds the lock and has not opened its port is "starting".
	starting := t.TempDir()
	published(t, starting, 0, state.ProtocolVersion)
	if pid := BootstrappingDaemon(ctx, starting, &cat); pid == nil {
		t.Error("a live daemon without a port is not reported as starting")
	}
	done, cancel := context.WithCancel(ctx)
	cancel()
	if pid := BootstrappingDaemon(done, starting, &cat); pid != nil {
		t.Error("cancelled lookup answered")
	}
}

// Every way a request can fail comes back as an error of the right kind.
func TestRequestFailures(t *testing.T) {
	answer := func(status int, body string) *Client {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(status)
			_, _ = w.Write([]byte(body))
		}))
		t.Cleanup(server.Close)
		_, port, _ := net.SplitHostPort(server.Listener.Addr().String())
		n, _ := strconv.Atoi(port)
		return &Client{Metadata: state.ManagerMetadata{Port: uint16(n)}, Token: "t"}
	}
	ctx := context.Background()
	var e *Error

	_, err := answer(409, `{"error":{"code":"service_disabled","message":"service is disabled"}}`).Services(ctx)
	if !errors.As(err, &e) || e.Code != "service_disabled" || e.Message != "service is disabled" || IsConnectionFailure(err) {
		t.Fatalf("refusal: %v", err)
	}
	_, err = answer(404, `<html>`).Services(ctx)
	if !errors.As(err, &e) || e.Code != "request_failed" || !IsConnectionFailure(err) {
		t.Fatalf("something else on the port: %v", err)
	}
	broken := answer(200, `{"services":`)
	for name, call := range map[string]func() error{
		"services": func() error { _, err := broken.Services(ctx); return err },
		"info":     func() error { _, err := broken.ManagerInfo(ctx); return err },
		"urls":     func() error { _, err := broken.URLs(ctx); return err },
		"catalog":  func() error { _, err := broken.Catalog(ctx); return err },
	} {
		if err := call(); !errors.Is(err, &Error{Kind: KindMalformed}) {
			t.Errorf("%s: a cut answer gave %v", name, err)
		}
	}
	stuck := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) { <-r.Context().Done() }))
	defer stuck.Close()
	_, port, _ := net.SplitHostPort(stuck.Listener.Addr().String())
	n, _ := strconv.Atoi(port)
	slow := &Client{Metadata: state.ManagerMetadata{Port: uint16(n)}, Token: "t"}
	short := 50 * time.Millisecond
	_, err = slow.RequestWithTimeout(ctx, "/v1/services", http.MethodGet, nil, nil, &short)
	if !errors.Is(err, &Error{Kind: KindTimeout}) || !IsConnectionFailure(err) {
		t.Fatalf("timeout: %v", err)
	}
	gone := &Client{Metadata: state.ManagerMetadata{Port: 1}, Token: "t"}
	for event := range gone.Events(ctx, nil, nil) {
		if event.Kind != EventKindUnavailable || !strings.Contains(event.Message, "unavailable") {
			t.Fatalf("%+v", event)
		}
	}
	if _, err := answer(500, "").EventStream(ctx, nil, nil); err == nil {
		t.Fatal("a failed stream opened")
	}
}
