package shared

import (
	"fmt"
	"math/rand"
	"testing"
)

// TestPropertyPortBlocks fills most of the shared range at random: a block is
// contiguous, inside the range, free of taken ports, and the first such block
// at or after the name's own slot.
func TestPropertyPortBlocks(t *testing.T) {
	rng := rand.New(rand.NewSource(1))
	end := SharedPortRangeStart + SharedPortRangeSize
	for run := range 600 {
		id := fmt.Sprintf("svc-%d@%d", run, rng.Intn(9))
		base := DeriveBasePort(id)
		if base < SharedPortRangeStart || base >= end || base != DeriveBasePort(id) {
			t.Fatalf("%s: slot %d", id, base)
		}
		taken := map[uint16]bool{}
		density := rng.Float64()
		for p := SharedPortRangeStart; p < end; p++ {
			if rng.Float64() < density {
				taken[p] = true
			}
		}
		count := uint16(1 + rng.Intn(int(MaxSharedPorts)))
		ports := AllocatePorts(id, count, taken)
		// Ports some other program holds are skipped too, so the answer may be
		// later than the first block free on paper, never earlier.
		fits := func(start uint16) bool {
			for i := range count {
				if start+i >= end || taken[start+i] {
					return false
				}
			}
			return true
		}
		first := uint16(0)
		for offset := range SharedPortRangeSize {
			if start := SharedPortRangeStart + (base-SharedPortRangeStart+offset)%SharedPortRangeSize; fits(start) {
				first = start
				break
			}
		}
		if ports == nil {
			if first != 0 && BindAll([]uint16{first}) && count == 1 {
				t.Fatalf("%s: no block, though %d is free", id, first)
			}
			continue
		}
		if len(ports) != int(count) || !fits(ports[0]) {
			t.Fatalf("%s: block %v (count %d)", id, ports, count)
		}
		for i, p := range ports {
			if p != ports[0]+uint16(i) {
				t.Fatalf("%s: block %v is not contiguous", id, ports)
			}
		}
		distance := func(p uint16) uint16 { return (p - base + SharedPortRangeSize) % SharedPortRangeSize }
		if distance(ports[0]) < distance(first) {
			t.Fatalf("%s: started before its slot", id)
		}
	}
}
