package manager

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/ngosangns/hearth/go/internal/fileio"
	"github.com/ngosangns/hearth/go/internal/paths"
)

// Whatever is on disk, Load neither panics nor loses it: the result can be
// saved again, loading that gives the same rows, and a file that was not
// accepted is moved aside rather than overwritten.
func FuzzStateFileLoad(f *testing.F) {
	row := `{"serviceId":"api","desiredState":"running","actualState":"ready","readiness":"ready","generation":1,"createdAt":"t","updatedAt":"t"`
	f.Add([]byte(`{"version":1,"services":{}}`))
	f.Add([]byte(`{"version":1,"services":{"api":` + row + `}}}`))
	f.Add([]byte(`{"version":1,"services":{"api":` + row + `,"identity":{"managerInstanceId":"m","serviceId":"api","startedAt":"t","commandFingerprint":"f","generation":1,"pid":10,"pgid":10,"startIdentity":"s"}}}}`))
	f.Add([]byte(`{"version":1,"units":{"api":{"unitId":"api"}}}`))
	f.Add([]byte(`{`))
	f.Fuzz(func(t *testing.T, data []byte) {
		dir := t.TempDir()
		if err := os.Chmod(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(paths.StatePath(dir), data, 0o600); err != nil {
			t.Fatal(err)
		}
		store := NewAtomicStateStore(fileio.New(true), dir)
		loaded := store.Load()
		if loaded == nil || loaded.Services == nil {
			t.Fatalf("no state for %q", data)
		}
		if len(loaded.Services) == 0 {
			if _, err := os.Stat(paths.StatePath(dir)); err != nil {
				aside, _ := filepath.Glob(paths.StatePath(dir) + "*")
				if len(aside) == 0 {
					t.Fatalf("state file vanished for %q", data)
				}
			}
			return
		}
		if err := store.Save(loaded); err != nil {
			t.Fatalf("loaded state cannot be saved: %v for %q", err, data)
		}
		want, _ := json.Marshal(loaded)
		got, _ := json.Marshal(store.Load())
		if string(want) != string(got) {
			t.Fatalf("round trip changed rows:\n%s\n%s", want, got)
		}
	})
}
