package syncx

import (
	"math/rand"
	"sync"
	"testing"
)

// TestModelKeyedLock: under many goroutines, one key has one holder at a time,
// no update is lost, and no entry is left behind. Run with -race.
func TestModelKeyedLock(t *testing.T) {
	lock := NewKeyedLock[int]()
	var counts, held [4]int
	var want [4]int
	var wg sync.WaitGroup
	var mu sync.Mutex
	for worker := range 16 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			rng := rand.New(rand.NewSource(int64(worker)))
			for range 500 {
				key := rng.Intn(len(counts))
				lock.Run(key, func() {
					held[key]++
					if held[key] != 1 {
						t.Errorf("key %d has %d holders", key, held[key])
					}
					counts[key]++
					held[key]--
				})
				mu.Lock()
				want[key]++
				mu.Unlock()
			}
		}()
	}
	wg.Wait()
	if counts != want {
		t.Fatalf("counted %v, ran %v", counts, want)
	}
	if lock.Len() != 0 {
		t.Fatalf("%d entries left", lock.Len())
	}
}
