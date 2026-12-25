package manager

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"github.com/ngosangns/hearth/go/internal/catalog"
	"github.com/ngosangns/hearth/go/internal/shared"
	"github.com/ngosangns/hearth/go/internal/state"
)

// One project has one daemon: a second one would supervise the same services.
func TestSecondManagerCannotTakeALiveLock(t *testing.T) {
	first := regressionBoot(t)
	root := filepath.Dir(filepath.Dir(first.RuntimeDirectory()))
	second, err := Bootstrap(HearthManagerOptions{Root: &root, Catalog: catalog.ServiceCatalog{Groups: map[string][]string{}, StartFailurePolicy: catalog.StartFailureStopOnFirstFailureKeepStarted}})
	if err == nil {
		(&StopServicesOnDrop{Manager: second}).Stop()
		second.CloseServer()
		t.Fatal("a second manager started")
	}
	var boot *BootstrapError
	if !errors.As(err, &boot) || boot.ClaimLock == nil || !boot.ClaimLock.AlreadyRunning || boot.ClaimLock.Port != first.Info().Port {
		t.Fatalf("err = %v", err)
	}
}

// Removing a shared instance deletes every attached project's data.
func TestSharedRemoveKeepsAttachedData(t *testing.T) {
	m, ctx := authSharedBoot(t)
	if herr := registerInstance(ctx, "db@1", "db", "1", shared.SharedRecipe{Run: catalog.CommandSpec{Argv: []string{"sleep", "30"}}, Readiness: shared.RecipeReadiness{Spec: catalog.ReadinessSpec{Kind: "process"}}}); herr != nil {
		t.Fatal(herr)
	}
	if err := ctx.Registry.Update(func(d *shared.SharedRegistryData) error {
		instance := d.Instances["db@1"]
		instance.Attachments = map[string]shared.SharedAttachment{"p": {ProjectRoot: "/some/project"}}
		d.Instances["db@1"] = instance
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	instance := ctx.Registry.Get("db@1")
	data := filepath.Join(instance.DataDir(ctx.Root), "rows")
	if err := os.MkdirAll(data, 0o700); err != nil {
		t.Fatal(err)
	}
	remove := func(body map[string]any) int {
		raw, _ := json.Marshal(body)
		req, _ := http.NewRequest("POST", m.BaseURL()+"/v1/shared/remove", bytes.NewReader(raw))
		req.Header.Set("Authorization", "Bearer "+m.BearerToken())
		req.Header.Set("x-hearth-protocol", jsonNumber(state.ProtocolVersion))
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		return res.StatusCode
	}
	for body, want := range map[*map[string]any]int{
		{"service": "db@1"}:                  409,
		{"service": "db@1", "force": false}:  409,
		{"service": "db@1", "force": "true"}: 400,
		{"service": "db@1", "froce": true}:   400,
	} {
		if status := remove(*body); status != want {
			t.Errorf("%v: %d, want %d", *body, status, want)
		}
		if _, err := os.Stat(data); err != nil {
			t.Fatalf("%v deleted the data: %v", *body, err)
		}
	}
	if status := remove(map[string]any{"service": "db@1", "force": true}); status != 200 {
		t.Fatalf("forced remove: %d", status)
	}
	if _, err := os.Stat(data); !os.IsNotExist(err) || ctx.Registry.Get("db@1") != nil {
		t.Fatalf("not removed: %v", err)
	}
}

func authSharedBoot(t *testing.T) (*HearthManager, *shared.Context) {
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
