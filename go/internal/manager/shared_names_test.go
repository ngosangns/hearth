package manager

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/ngosangns/hearth/go/internal/catalog"
	"github.com/ngosangns/hearth/go/internal/shared"
	"github.com/ngosangns/hearth/go/internal/state"
)

// A shared service's name and version are folder names under smp's root. A
// hand-written catalog entry named ".." must be refused: installing it moved the
// folder above the root aside, and removing it deleted that folder.
func TestSharedNamesCannotLeaveTheRoot(t *testing.T) {
	outer := filepath.Join(t.TempDir(), "outer")
	root := filepath.Join(outer, "smp")
	payload := filepath.Join(t.TempDir(), "payload")
	if err := os.MkdirAll(payload, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(payload, "bin"), []byte("x"), 0o755); err != nil {
		t.Fatal(err)
	}
	archive := filepath.Join(t.TempDir(), "a.tar.gz")
	if out, err := exec.Command("tar", "-czf", archive, "-C", payload, ".").CombinedOutput(); err != nil {
		t.Fatalf("tar: %v %s", err, out)
	}
	raw, err := os.ReadFile(archive)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(raw)

	ctx, err := shared.NewContext(root, nil)
	if err != nil {
		t.Fatal(err)
	}
	recipe := map[string]any{
		"artifacts": map[string]any{shared.SharedArtifactPlatform: map[string]any{"url": "file://" + archive, "sha256": hex.EncodeToString(sum[:])}},
		"run":       map[string]any{"argv": []string{"sleep", "30"}},
		"readiness": map[string]any{"kind": "process"},
	}
	document, _ := json.Marshal(map[string]any{"version": 1, "services": map[string]any{
		"..":      map[string]any{"versions": map[string]any{"..": recipe}},
		"a/../..": map[string]any{"versions": map[string]any{"1": recipe}},
	}})
	if err := os.WriteFile(filepath.Join(root, shared.CatalogFileName), document, 0o600); err != nil {
		t.Fatal(err)
	}
	m, err := Bootstrap(HearthManagerOptions{Root: &root, Shared: ctx, Catalog: catalog.ServiceCatalog{
		Groups: map[string][]string{}, StartFailurePolicy: catalog.StartFailureStopOnFirstFailureKeepStarted}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { (&StopServicesOnDrop{Manager: m}).Stop(); m.CloseServer() })
	keep := filepath.Join(outer, "keep.txt")
	if err := os.WriteFile(keep, []byte("mine"), 0o600); err != nil {
		t.Fatal(err)
	}

	for _, service := range []string{"..@..", "a/../..@1"} {
		for _, path := range []string{"/v1/shared/install", "/v1/shared/attach", "/v1/shared/remove"} {
			body, _ := json.Marshal(map[string]any{"service": service})
			req, _ := http.NewRequest("POST", m.BaseURL()+path, bytes.NewReader(body))
			req.Header.Set("Authorization", "Bearer "+m.BearerToken())
			req.Header.Set("x-hearth-protocol", jsonNumber(state.ProtocolVersion))
			res, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			answer, _ := io.ReadAll(res.Body)
			res.Body.Close()
			if res.StatusCode != http.StatusBadRequest {
				t.Errorf("%s %s: %d %s, want 400", path, service, res.StatusCode, answer)
			}
			if _, err := os.Stat(keep); err != nil {
				t.Fatalf("%s %s: a file outside smp's root is gone: %v", path, service, err)
			}
		}
	}
}

// The folders `shared remove` deletes come from the saved registry and may be
// reached through a link. Neither may lead out of smp's root.
func TestSharedRemoveStaysInsideTheRoot(t *testing.T) {
	outer := t.TempDir()
	root := filepath.Join(outer, "smp")
	ctx, err := shared.NewContext(root, nil)
	if err != nil {
		t.Fatal(err)
	}
	projects := filepath.Join(outer, "projects")
	kept := map[string]string{ // service asked for -> a file it must not take away
		"bad@1":    filepath.Join(outer, "mine", "keep.txt"),
		"linked@1": filepath.Join(projects, "1", "keep.txt"),
	}
	for _, file := range kept {
		if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, []byte("mine"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.MkdirAll(filepath.Join(root, "installs"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(projects, filepath.Join(root, "installs", "linked")); err != nil {
		t.Fatal(err)
	}
	row := func(name, version string) shared.SharedInstance {
		recipe := shared.SharedRecipe{Run: catalog.CommandSpec{Argv: []string{"sleep", "30"}}}
		if err := json.Unmarshal([]byte(`{"kind":"process"}`), &recipe.Readiness); err != nil {
			t.Fatal(err)
		}
		return shared.SharedInstance{Name: name, Version: version, Port: 43101, Recipe: recipe}
	}
	if err := ctx.Registry.Update(func(d *shared.SharedRegistryData) error {
		d.Instances["bad@1"] = row("..", "../mine")
		d.Instances["linked@1"] = row("linked", "1")
		d.Instances["fine@1"] = row("fine", "1")
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	fine := filepath.Join(root, "installs", "fine", "1")
	if err := os.MkdirAll(fine, 0o755); err != nil {
		t.Fatal(err)
	}
	m, err := Bootstrap(HearthManagerOptions{Root: &root, Shared: ctx, Catalog: catalog.ServiceCatalog{
		Groups: map[string][]string{}, StartFailurePolicy: catalog.StartFailureStopOnFirstFailureKeepStarted}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { (&StopServicesOnDrop{Manager: m}).Stop(); m.CloseServer() })
	remove := func(service string) (int, string) {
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
	for service, file := range kept {
		if code, answer := remove(service); code != http.StatusConflict {
			t.Errorf("remove %s: %d %s, want 409", service, code, answer)
		}
		if _, err := os.Stat(file); err != nil {
			t.Errorf("remove %s took away a folder outside smp's root: %v", service, err)
		}
		if ctx.Registry.Get(service) == nil {
			t.Errorf("remove %s was refused but the row is gone", service)
		}
	}
	if code, answer := remove("fine@1"); code != http.StatusOK {
		t.Fatalf("remove fine@1: %d %s", code, answer)
	}
	if _, err := os.Stat(fine); !os.IsNotExist(err) {
		t.Fatalf("remove fine@1 left its folder: %v", err)
	}
}

func jsonNumber(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}
