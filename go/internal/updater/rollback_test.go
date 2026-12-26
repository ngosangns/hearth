package updater

import (
	"os"
	"path/filepath"
	"testing"
)

// The new binary is downloaded and checked, then the command link cannot be
// replaced: the install is put back as it was, including the bytes of a binary
// that was being reinstalled in place.
func TestUpgradeThatCannotReplaceTheLinkPutsEverythingBack(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root ignores folder permissions")
	}
	for name, c := range map[string]struct {
		latest string
		args   []string
	}{
		"newer version":    {"1.1.0", nil},
		"forced reinstall": {"1.0.0", []string{"--force"}},
	} {
		t.Run(name, func(t *testing.T) {
			i := installed(t, "1.0.0")
			linkDir := filepath.Dir(i.link)
			t.Cleanup(func() { _ = os.Chmod(linkDir, 0o755) })
			r := release(c.latest)
			r.during = func() {
				if err := os.Chmod(linkDir, 0o500); err != nil {
					t.Fatal(err)
				}
			}
			code, out := i.update("1.0.0", r, c.args...)
			if code != 1 {
				t.Fatal(code, out)
			}
			if i.target() != "hearth-1.0.0" || i.files() != "hearth-1.0.0" {
				t.Fatal("install changed:", i.target(), i.files())
			}
			if raw, _ := os.ReadFile(i.link); string(raw) != "old 1.0.0" {
				t.Fatalf("the installed binary is now %q", raw)
			}
		})
	}
}
