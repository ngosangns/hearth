package manager

import (
	"testing"
	"time"

	"github.com/ngosangns/hearth/go/internal/catalog"
	"github.com/ngosangns/hearth/go/internal/shared"
)

func sharedBoot(t *testing.T) (*HearthManager, *shared.Context) {
	t.Helper()
	root := t.TempDir()
	ctx, err := shared.NewContext(root, nil)
	if err != nil {
		t.Fatal(err)
	}
	m, err := Bootstrap(HearthManagerOptions{Root: &root, Shared: ctx, Catalog: catalog.ServiceCatalog{
		Groups: map[string][]string{}, StartFailurePolicy: catalog.StartFailureStopOnFirstFailureKeepStarted}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { (&StopServicesOnDrop{Manager: m}).Stop(); m.CloseServer() })
	return m, ctx
}

func testRecipe() shared.SharedRecipe {
	return shared.SharedRecipe{Run: catalog.CommandSpec{Argv: []string{"sleep", "30"}}, Readiness: shared.RecipeReadiness{Spec: catalog.ReadinessSpec{Kind: "process"}}}
}

// Two projects attaching different shared services at once: each registers and
// rebuilds smp's catalog. A rebuild that waited for the reload lock must not
// swap in the registry as it was before the other instance was registered (a
// dropped instance is stopped).
func TestRegressionLaterRegistrationSurvivesRebuild(t *testing.T) {
	m, ctx := sharedBoot(t)
	register := func(name string) {
		if herr := registerInstance(ctx, shared.InstanceID(name, "1"), name, "1", testRecipe()); herr != nil {
			t.Fatal(herr)
		}
	}
	register("first")
	m.catalogReloadSerial.Lock()
	done := make(chan error, 1)
	go func() { done <- m.syncCatalog(ctx) }()
	time.Sleep(100 * time.Millisecond) // let it reach the lock
	register("second")
	m.catalogReloadSerial.Unlock()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	known := map[string]bool{}
	for _, s := range m.Catalog().Services {
		known[s.ID] = true
	}
	if !known["first@1"] || !known["second@1"] {
		t.Fatalf("catalog is missing a registered instance: %v", known)
	}
}

// The registry hands out snapshots: reading one while an attach writes must not
// share a map (Go ends the process on a concurrent map read and write).
func TestRegressionRegistrySnapshotsAreCopies(t *testing.T) {
	_, ctx := sharedBoot(t)
	if herr := registerInstance(ctx, "db@1", "db", "1", testRecipe()); herr != nil {
		t.Fatal(herr)
	}
	attach := func(project string) {
		if err := ctx.Registry.Update(func(d *shared.SharedRegistryData) error {
			instance := d.Instances["db@1"]
			if instance.Attachments == nil {
				instance.Attachments = map[string]shared.SharedAttachment{}
			}
			instance.Attachments[project] = shared.SharedAttachment{Provisioned: true}
			d.Instances["db@1"] = instance
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	}
	attach("first")
	got, listed := ctx.Registry.Get("db@1"), ctx.Registry.List()[0]
	attach("second")
	if len(got.Attachments) != 1 || len(listed.Attachments) != 1 {
		t.Fatalf("a snapshot changed under its reader: get=%d list=%d", len(got.Attachments), len(listed.Attachments))
	}
}
