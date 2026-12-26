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

func jsonNumber(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}
