package manager_test

import (
	"context"
	"testing"
	"time"

	"github.com/ngosangns/hearth/go/internal/catalog"
	"github.com/ngosangns/hearth/go/internal/client"
	"github.com/ngosangns/hearth/go/internal/manager"
	"github.com/ngosangns/hearth/go/internal/state"
)

func streamBoot(t *testing.T) *manager.HearthManager {
	t.Helper()
	root := t.TempDir()
	m, err := manager.Bootstrap(manager.HearthManagerOptions{Root: &root, Catalog: catalog.ServiceCatalog{}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { m.Close(); m.CloseServer() })
	return m
}

// TestModelEventStream follows a real daemon while it publishes faster than
// the stream's queue holds. A follower that keeps a cursor, as the client's
// Watch does, sees each event in turn or is told to read the state again;
// it never skips one unannounced, and it ends at the last.
func TestModelEventStream(t *testing.T) {
	m := streamBoot(t)
	info := m.Info()
	metadata := state.ManagerMetadata{Port: info.Port}
	c := &client.Client{Metadata: metadata, Token: m.BearerToken()}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	last := m.Events().Publish("test.first", nil).Sequence
	// Bursts below, at and above the queue of 64 frames. The target is known
	// before they start, so a follower that has caught up does not wait for more.
	sizes := []int{1, 5, 63, 64, 65, 300}
	const bursts = 40
	target := last
	for burst := range bursts {
		target += uint64(sizes[burst%len(sizes)])
	}
	go func() {
		for burst := range bursts {
			for range sizes[burst%len(sizes)] {
				m.Events().Publish("test.event", nil)
			}
			time.Sleep(5 * time.Millisecond)
		}
	}()

	cursor, resets := last, 0
	expectSnapshot := false
	for event := range c.Watch(ctx, &cursor, nil) {
		switch event.Kind {
		case client.EventKindSnapshot:
			expectSnapshot = false
		case client.EventKindReplay:
			if expectSnapshot {
				t.Fatal("a reset was followed by no snapshot")
			}
			if event.Replay.Reset {
				resets++
				cursor = event.Replay.LatestSequence
				expectSnapshot = true
			}
		case client.EventKindManagerEvent:
			if event.Manager.Sequence != cursor+1 {
				t.Fatalf("event %d follows %d with no reset (%d resets so far)", event.Manager.Sequence, cursor, resets)
			}
			cursor = event.Manager.Sequence
		}
		if cursor >= target {
			return
		}
	}
	t.Fatalf("stopped at %d of %d after %d resets", cursor, target, resets)
}
