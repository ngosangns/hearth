package manager

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ngosangns/hearth/go/internal/catalog"
	"github.com/ngosangns/hearth/go/internal/shared"
	"github.com/ngosangns/hearth/go/internal/state"
)

func forceRemove(t *testing.T, m *HearthManager, service string) (int, string) {
	t.Helper()
	body, _ := json.Marshal(map[string]any{"service": service, "force": true})
	req, _ := http.NewRequest("POST", m.BaseURL()+"/v1/shared/remove", bytes.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+m.BearerToken())
	req.Header.Set("x-hearth-protocol", jsonNumber(state.ProtocolVersion))
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	answer, _ := io.ReadAll(res.Body)
	return res.StatusCode, string(answer)
}

func sleeper() shared.SharedRecipe {
	return shared.SharedRecipe{Run: catalog.CommandSpec{Argv: []string{"sleep", "30"}},
		Readiness: shared.RecipeReadiness{Spec: catalog.ReadinessSpec{Kind: "process"}}}
}

func TestSharedRemoveReportsWhatItCouldNotDelete(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("root deletes from a read-only folder")
	}
	m, ctx := authSharedBoot(t)
	if herr := registerInstance(ctx, "db@1", "db", "1", sleeper()); herr != nil {
		t.Fatal(herr)
	}
	instance := ctx.Registry.Get("db@1")
	locked := filepath.Join(instance.DataDir(ctx.Root), "locked")
	if err := os.MkdirAll(locked, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(locked, "rows"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(locked, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(locked, 0o700) })
	code, answer := forceRemove(t, m, "db@1")
	if code == 200 || !strings.Contains(answer, instance.DataDir(ctx.Root)) {
		t.Fatalf("a failed deletion answered %d %s", code, answer)
	}
}

func TestSharedNamesDifferingInCapitals(t *testing.T) {
	m, ctx := authSharedBoot(t)
	if herr := registerInstance(ctx, "db@1", "db", "1", sleeper()); herr != nil {
		t.Fatal(herr)
	}
	if herr := registerInstance(ctx, "DB@1", "DB", "1", sleeper()); herr == nil {
		t.Fatal("DB@1 was registered beside db@1")
	}
	// Both rows, as an older version saved them.
	if err := ctx.Registry.Update(func(d *shared.SharedRegistryData) error {
		twin := d.Instances["db@1"]
		twin.Name, twin.Port = "DB", twin.Port+1
		d.Instances["DB@1"] = twin
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	rows := filepath.Join(ctx.Registry.Get("db@1").DataDir(ctx.Root), "rows")
	if err := os.MkdirAll(rows, 0o700); err != nil {
		t.Fatal(err)
	}
	if code, answer := forceRemove(t, m, "DB@1"); code != 200 {
		t.Fatalf("%d %s", code, answer)
	}
	if _, err := os.Stat(rows); err != nil {
		t.Fatal("removing DB@1 deleted the data of db@1")
	}
}
