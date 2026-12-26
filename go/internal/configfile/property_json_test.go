package configfile

import (
	"os"
	"path/filepath"
	"testing"
)

// TestPropertyJSONCatalogIsReadWhole: a hearth.json is one JSON value. Text
// after it, such as services behind a stray brace, is an error and not dropped.
func TestPropertyJSONCatalogIsReadWhole(t *testing.T) {
	const good = `{"version": 1, "services": {"web": {"run": {"argv": ["true"]}, "readiness": {"kind": "process"}}}}`
	root := t.TempDir()
	path := filepath.Join(root, "hearth.json")
	load := func(text string) error {
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		_, err := LoadCatalogFromFile(path, root)
		return err
	}
	if err := load(good + "\n  "); err != nil {
		t.Fatal(err)
	}
	for _, tail := range []string{"}", ",", ` "services": {}}`, good, "x"} {
		if load(good+tail) == nil {
			t.Errorf("accepted with %q after the value", tail)
		}
	}
	for cut := range len(good) {
		if load(good[:cut]) == nil {
			t.Errorf("accepted cut at %d", cut)
		}
	}
}
