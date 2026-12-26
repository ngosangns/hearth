package supervisor

import (
	"fmt"
	"testing"
	"time"

	"github.com/ngosangns/hearth/go/internal/catalog"
	"github.com/ngosangns/hearth/go/internal/state"
)

// TestModelRestartPolicy tries every `restart:` policy and budget against every
// run of up to three crashes, and a stop during the delay after the last one.
// The rule: respawn when the policy covers the exit code and no more than
// maxRestarts crashes in a row never reached ready; a stop ends it.
func TestModelRestartPolicy(t *testing.T) {
	budgets := []*uint32{nil, new(uint32(0)), new(uint32(1)), new(uint32(2))}
	for _, on := range []string{"", "on-failure", "always"} {
		for _, budget := range budgets {
			for _, ready := range []bool{true, false} {
				for codes := range 8 {
					name := fmt.Sprintf("on=%q max=%s ready=%v codes=%03b", on, budgetName(budget), ready, codes)
					t.Run(name, func(t *testing.T) {
						t.Parallel()
						restartRun(t, on, budget, ready, codes)
					})
				}
			}
		}
	}
}

func budgetName(budget *uint32) string {
	if budget == nil {
		return "none"
	}
	return fmt.Sprint(*budget)
}

func restartRun(t *testing.T, on string, budget *uint32, ready bool, codes int) {
	service := argvVerified("api", catalog.ReadinessSpec{Kind: "tcp", Port: port(8080)})
	if on != "" {
		service = withRestart(service, on, budget, new(uint64(1)))
	}
	h := buildHarness(oneServiceCatalog(service))
	h.probes.setTCPReady(8080, ready)
	up := state.ActualRunningUnready
	if ready {
		up = state.ActualReady
	}
	if err := h.supervisor.Start("api", nil); err != nil {
		t.Fatal(err)
	}
	waitUntilActual(t, h.host, "api", up)
	spawns, inARow := 1, 0
	for i := range 3 {
		// The budget is reset just after the row says ready.
		time.Sleep(5 * time.Millisecond)
		code := int32(codes>>i) & 1
		if ready {
			inARow = 0
		}
		inARow++
		covered := on == "always" || (on == "on-failure" && code != 0)
		respawn := covered && (budget == nil || inARow <= int(*budget))
		h.process.killExternally(posixPid(t, h, "api"), code)
		if !respawn {
			waitUntilActual(t, h.host, "api", state.ActualFailed)
			time.Sleep(30 * time.Millisecond)
			if got := h.process.spawnCount("api"); got != spawns {
				t.Fatalf("crash %d (exit %d): %d spawns, want %d", i+1, code, got, spawns)
			}
			return
		}
		spawns++
		deadline := time.Now().Add(2 * time.Second)
		for h.process.spawnCount("api") != spawns {
			if time.Now().After(deadline) {
				t.Fatalf("crash %d (exit %d): not respawned", i+1, code)
			}
			time.Sleep(time.Millisecond)
		}
		waitUntilActual(t, h.host, "api", up)
	}
	if err := h.supervisor.Stop("api", nil); err != nil {
		t.Fatal(err)
	}
	time.Sleep(30 * time.Millisecond)
	if got := h.process.spawnCount("api"); got != spawns {
		t.Fatalf("a stopped service was spawned again: %d, want %d", got, spawns)
	}
}
