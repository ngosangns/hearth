package supervisor

import (
	"strings"
	"testing"

	"github.com/ngosangns/hearth/go/internal/catalog"
)

// Stopping a service that never got a process is still refused (there is
// nothing to stop), and the refusal says why. It used to claim the service was
// owned externally.
func TestStopOfAServiceThatNeverStartedSaysWhy(t *testing.T) {
	h := buildHarness(oneServiceCatalog(argvVerified("api", catalog.ReadinessSpec{Kind: "process"})))
	h.process.failSpawn("api", "Service process failed to start: no such file")
	if err := h.supervisor.Start("api", nil); err == nil {
		t.Fatal("start succeeded")
	}
	err := h.supervisor.Stop("api", nil)
	if err == nil {
		t.Fatal("stop reported success with nothing to stop")
	}
	if strings.Contains(err.Error(), "owned externally") || !strings.Contains(err.Error(), "no such file") {
		t.Fatalf("refusal: %v", err)
	}
}
