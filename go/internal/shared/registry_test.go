package shared

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/ngosangns/hearth/go/internal/fileio"
)

// The registry records which projects hold data in which instance. A file that
// cannot be understood is kept aside, never written over.
func TestCorruptRegistryIsKeptAside(t *testing.T) {
	for name, content := range map[string]string{"truncated": `{"version":1,"instances":{`, "newer": `{"version":2,"instances":{}}`} {
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			path := filepath.Join(root, registryFileName)
			if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
				t.Fatal(err)
			}
			registry, err := LoadRegistry(fileio.New(true), root)
			if err != nil || len(registry.List()) != 0 {
				t.Fatalf("%v %v", registry.List(), err)
			}
			if err := registry.Update(func(*SharedRegistryData) error { return nil }); err != nil {
				t.Fatal(err)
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
