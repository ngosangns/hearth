package cli

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/ngosangns/hearth/go/internal/state"
)

func TestWorkspacesLinkToAMissingDiskIsNotAnEmptyList(t *testing.T) {
	dir := t.TempDir()
	link := filepath.Join(dir, "workspaces.json")
	if err := os.Symlink(filepath.Join(dir, "gone", "workspaces.json"), link); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HEARTH_WORKSPACE_FILE", link)
	if rows, err := readWorkspaces(); err == nil {
		t.Fatalf("read %v", rows)
	}
	t.Setenv("HEARTH_WORKSPACE_FILE", filepath.Join(dir, "none.json"))
	if _, err := readWorkspaces(); err != nil {
		t.Fatal(err)
	}
}

func TestOperationAndReloadText(t *testing.T) {
	id := "api"
	got := operationText(&state.Operation{ID: "op1", Kind: "service", ServiceID: &id, Status: "failed",
		Error: &state.OperationError{Code: "x", Message: "port 1 is held"}})
	if want := "op1  service  failed  api\nerror: port 1 is held"; got != want {
		t.Fatalf("%q", got)
	}
	result := jsonValue(map[string]any{"stopped": []string{}, "changed": []string{"api", "web"}})
	if got := reloadText(result); got != "reloaded; changed: api, web" {
		t.Fatalf("%q", got)
	}
}
