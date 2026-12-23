package supervisor

import (
	"os"
	"sync"
	"testing"
)

// Every background sampler shares one `ps` table read per sampleTableMaxAge.
func TestTreeSamplersShareOneProcessTableRead(t *testing.T) {
	processTableSample.mu.Lock()
	processTableSample.at = processTableSample.at.AddDate(-1, 0, 0)
	processTableSample.mu.Unlock()

	self, ok := liveStartIdentityOf(int64(os.Getpid()))
	if !ok {
		t.Skip("ps unavailable")
	}
	var wg sync.WaitGroup
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if snap := sampledProcessTree(int64(os.Getpid()), self); snap.Kind != SnapshotPresent {
				t.Errorf("snapshot %v", snap.Kind)
			}
		}()
	}
	wg.Wait()
	processTableSample.mu.Lock()
	first := processTableSample.at
	processTableSample.mu.Unlock()
	sampledProcessTree(int64(os.Getpid()), self)
	processTableSample.mu.Lock()
	second := processTableSample.at
	processTableSample.mu.Unlock()
	if !first.Equal(second) {
		t.Fatal("a sample inside sampleTableMaxAge read the table again")
	}
}

func liveStartIdentityOf(pid int64) (string, bool) {
	ids := systemLiveStartIdentities()
	id, ok := ids[pid]
	return id, ok
}
