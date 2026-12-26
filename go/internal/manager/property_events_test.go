package manager

import "testing"

// TestPropertyReplay tries every ring size, history length and cursor: the
// answer is either every event after the cursor, or `reset`. Never a gap that
// looks complete.
func TestPropertyReplay(t *testing.T) {
	for capacity := 1; capacity <= 5; capacity++ {
		for published := 0; published <= 12; published++ {
			store := NewEventStore(capacity, "epoch")
			for range published {
				store.Publish("x", nil)
			}
			for after := uint64(0); after <= 14; after++ {
				for _, epoch := range []string{"", "epoch", "old"} {
					replay := store.ReplayEvents(&after, epoch)
					held := uint64(min(published, capacity))
					oldest := uint64(published) - held + 1
					wantReset := epoch == "old" || after > uint64(published) || (published > 0 && after+1 < oldest)
					if replay.Reset != wantReset || replay.LatestSequence != uint64(published) {
						t.Fatalf("ring %d, %d events, after %d %q: reset %v latest %d, want %v %d", capacity, published, after, epoch, replay.Reset, replay.LatestSequence, wantReset, published)
					}
					from := after + 1
					if wantReset {
						from = oldest
					}
					want := []uint64{}
					for n := from; n <= uint64(published); n++ {
						want = append(want, n)
					}
					if len(replay.Events) != len(want) {
						t.Fatalf("ring %d, %d events, after %d %q: %d events, want %v", capacity, published, after, epoch, len(replay.Events), want)
					}
					for i, event := range replay.Events {
						if event.Sequence != want[i] {
							t.Fatalf("ring %d, %d events, after %d %q: got %d at %d, want %v", capacity, published, after, epoch, event.Sequence, i, want)
						}
					}
				}
			}
		}
	}
}
