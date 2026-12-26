package supervisor

import (
	"testing"

	"github.com/ngosangns/hearth/go/internal/catalog"
	"github.com/ngosangns/hearth/go/internal/state"
)

// A row another daemon wrote names a process this one does not own, however
// well pid, group and start time match: status orphans it and stop signals nothing.
func TestAProcessRecordedByAnotherDaemonIsNotOwned(t *testing.T) {
	h := buildHarness(oneServiceCatalog(argvVerified("api", catalog.ReadinessSpec{Kind: "tcp", Port: port(8080)})))
	h.probes.setTCPReady(8080, true)
	if err := h.supervisor.Start("api", nil); err != nil {
		t.Fatal(err)
	}
	row := *h.host.stateOf("api")
	identity := *row.Identity
	identity.ManagerInstanceID = "another-daemon"
	row.Identity = &identity
	h.host.seed(row)

	if err := h.supervisor.Status("api"); err != nil {
		t.Fatal(err)
	}
	if got := h.host.stateOf("api").ActualState; got != state.ActualOrphaned {
		t.Fatalf("state %s", got)
	}
}

// A container removed and created again under the same name is a different
// container.
func TestAReplacedContainerIsNotOwned(t *testing.T) {
	h := buildHarness(oneServiceCatalog(containerService("db", "proj-db", "run db")))
	if err := h.supervisor.Start("db", nil); err != nil {
		t.Fatal(err)
	}
	identity := h.host.stateOf("db").Identity
	if identity == nil || identity.ContainerID == nil {
		t.Fatalf("no container identity: %+v", h.host.stateOf("db"))
	}
	h.process.registerContainer("proj-db", DockerContainerRecord{
		ContainerName:      "proj-db",
		ContainerID:        "someone-elses",
		ContainerStartedAt: *identity.ContainerStartedAt,
		CommandFingerprint: identity.CommandFingerprint,
	})

	if err := h.supervisor.Status("db"); err != nil {
		t.Fatal(err)
	}
	if got := h.host.stateOf("db").ActualState; got != state.ActualOrphaned {
		t.Fatalf("state %s", got)
	}
}
