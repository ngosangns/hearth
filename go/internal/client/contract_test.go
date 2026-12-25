package client

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/ngosangns/hearth/go/internal/catalog"
	"github.com/ngosangns/hearth/go/internal/manager"
	"github.com/ngosangns/hearth/go/internal/state"
)

// The client and a real daemon agree: submit, wait, logs, and the event stream
// that `hearth events --follow` and other front ends live on.
func TestClientAgainstARealManager(t *testing.T) {
	root := t.TempDir()
	command := catalog.ServiceCommand{Command: catalog.CommandSpec{Shell: "echo hello-from-web; exec sleep 30"}, Cwd: "."}
	cat := catalog.ServiceCatalog{
		Services: []catalog.ServiceDefinition{{ID: "web", Profiles: catalog.ServiceProfiles{Run: catalog.ServiceRunProfile{
			CommandStatus: "verified", Command: &command, Readiness: catalog.ReadinessSpec{Kind: "process"}}}}},
		Groups: map[string][]string{}, StartFailurePolicy: catalog.StartFailureStopOnFirstFailureKeepStarted,
	}
	m, err := manager.Bootstrap(manager.HearthManagerOptions{Root: &root, Catalog: cat})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { (&manager.StopServicesOnDrop{Manager: m}).Stop(); m.CloseServer() })

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	c := NewManagerClient(root, &cat)

	events := c.Watch(ctx, nil, nil)
	next := func(what string, match func(Event) bool) Event {
		t.Helper()
		for event := range events {
			if event.Kind == EventKindUnavailable {
				t.Fatalf("waiting for %s: %s", what, event.Message)
			}
			if match(event) {
				return event
			}
		}
		t.Fatalf("stream ended waiting for %s", what)
		return Event{}
	}
	snapshot := next("snapshot", func(e Event) bool { return e.Kind == EventKindSnapshot })
	if len(snapshot.Snapshot) != 1 || snapshot.Snapshot[0].ActualState != state.ActualStopped {
		t.Fatalf("snapshot %+v", snapshot.Snapshot)
	}
	replay := next("replay", func(e Event) bool { return e.Kind == EventKindReplay })

	operation, err := c.Submit(ctx, state.OpStart, "web", false)
	if err != nil {
		t.Fatal(err)
	}
	done, err := c.Wait(ctx, operation.ID, nil)
	if err != nil || done.Status != state.OpStatusSucceeded {
		t.Fatalf("start: %+v %v", done, err)
	}
	last := uint64(0)
	next("the service's events", func(e Event) bool {
		if e.Kind != EventKindManagerEvent {
			return false
		}
		if e.Manager.Sequence <= last {
			t.Fatalf("event %d after %d", e.Manager.Sequence, last)
		}
		last = e.Manager.Sequence
		data, _ := e.Manager.Data["serviceId"].(string)
		return data == "web" && e.Manager.Type == "operation.updated" && last > replay.Replay.LatestSequence+2
	})

	deadline := time.Now().Add(10 * time.Second)
	for {
		slice, err := c.Log(ctx, "web", nil, nil, nil)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(slice.Data, "hello-from-web") {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("log: %q", slice.Data)
		}
		time.Sleep(20 * time.Millisecond)
	}

	// A cursor from another daemon run, or from the future, asks for a resync.
	stale, future := "not-this-epoch", uint64(1<<40)
	for name, cursor := range map[string]struct {
		after *uint64
		epoch *string
	}{"epoch": {&last, &stale}, "future": {&future, &replay.Replay.Epoch}} {
		streamContext, stop := context.WithCancel(ctx)
		first := <-c.Events(streamContext, cursor.after, cursor.epoch)
		stop()
		if first.Kind != EventKindReplay || !first.Replay.Reset {
			t.Fatalf("%s: %+v %+v", name, first, first.Replay)
		}
	}
}
