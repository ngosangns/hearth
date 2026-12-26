package manager

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ngosangns/hearth/go/internal/fileio"
	"github.com/ngosangns/hearth/go/internal/paths"
	"github.com/ngosangns/hearth/go/internal/state"
)

const stamp = `"createdAt":"2026-01-01T00:00:00Z","updatedAt":"2026-01-01T00:00:00Z"`

func legacyUnit(id, identity string) string {
	return `"` + id + `":{"unitId":"` + id + `","desiredState":"running","actualState":"ready","readiness":"ready","generation":4,` + identity + stamp + `}`
}

func loadState(t *testing.T, content string) (*state.PersistedManagerState, string, []string) {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "run")
	io := fileio.New(true)
	if err := io.WriteFile(paths.StatePath(dir), content); err != nil {
		t.Fatal(err)
	}
	store := NewAtomicStateStore(io, dir)
	var reports []string
	store.ReportError = func(message string) { reports = append(reports, message) }
	return store.Load(), store.Path, reports
}

// A state file from the predecessor tool keeps the identity of every running
// process; losing it would leave those processes running and unowned.
func TestLegacyStateKeepsProcessIdentities(t *testing.T) {
	identity := `"identity":{"unitId":"api","managerInstanceId":"m","startedAt":"s","commandFingerprint":"f","generation":4,"pid":41,"pgid":41,"startIdentity":"boot"},`
	broken := `"identity":{"unitId":"db","pid":7},`
	loaded, path, _ := loadState(t, `{"version":1,"units":{`+legacyUnit("api", identity)+`,`+legacyUnit("db", broken)+`}}`)
	api := loaded.Services["api"]
	if api == nil || api.Identity == nil || api.Identity.ServiceID != "api" || api.Identity.PidValue() != 41 || api.Generation != 4 {
		t.Fatalf("api = %+v", api)
	}
	// One unusable identity costs only that identity.
	if db := loaded.Services["db"]; db == nil || db.Identity != nil {
		t.Fatalf("db = %+v", db)
	}
	rewritten, err := os.ReadFile(path)
	if err != nil || strings.Contains(string(rewritten), "unit") {
		t.Fatalf("not rewritten: %s %v", rewritten, err)
	}
}

// Content that cannot be trusted is kept aside, never overwritten.
func TestUnreadableStateIsKeptAside(t *testing.T) {
	for name, content := range map[string]string{
		"truncated":       `{"version":1,"services":{"api":`,
		"empty":           ``,
		"newer version":   `{"version":99,"services":{}}`,
		"wrong key":       `{"version":1,"services":{"api":{"serviceId":"other","desiredState":"running","actualState":"ready","readiness":"ready","generation":1,` + stamp + `}}}`,
		"unknown field":   `{"version":1,"services":{},"extra":true}`,
		"half a unit map": `{"version":1,"units":{"api":{}}}`,
	} {
		t.Run(name, func(t *testing.T) {
			loaded, path, _ := loadState(t, content)
			if len(loaded.Services) != 0 {
				t.Fatalf("trusted %+v", loaded.Services)
			}
			kept, _ := filepath.Glob(path + ".corrupt-*")
			if len(kept) != 1 {
				t.Fatalf("kept %v", kept)
			}
			if data, _ := os.ReadFile(kept[0]); string(data) != content {
				t.Fatalf("aside holds %q", data)
			}
		})
	}
}

// A file that exists but cannot be read safely is moved aside and reported, so
// the next save does not replace it unseen.
func TestUnsafeStateIsMovedAsideAndReported(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "run")
	io := fileio.New(true)
	path := paths.StatePath(dir)
	if err := io.WriteFile(path, `{"version":1,"services":{}}`); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, 0o644); err != nil {
		t.Fatal(err)
	}
	store := NewAtomicStateStore(io, dir)
	var reports []string
	store.ReportError = func(message string) { reports = append(reports, message) }
	store.Load()
	if kept, _ := filepath.Glob(path + ".unreadable-*"); len(kept) != 1 || len(reports) != 1 {
		t.Fatalf("kept %v, reports %v", kept, reports)
	}
}
