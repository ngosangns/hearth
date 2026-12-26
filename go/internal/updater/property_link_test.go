package updater

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
)

// TestPropertyTheCommandIsNeverMissing: whatever is at the link, a plain file
// from an old install or a symlink, publishing the new version keeps something
// runnable there at every moment, so an update killed at any point leaves a
// command. Undoing puts the old one back.
func TestPropertyTheCommandIsNeverMissing(t *testing.T) {
	for _, plainFile := range []bool{true, false} {
		var missing, rounds atomic.Int64
		for range 300 {
			home := t.TempDir()
			l := layoutFromHome(home)
			old := l.versioned("1.0.0")
			for _, dir := range []string{l.dir, filepath.Dir(l.link)} {
				if err := os.MkdirAll(dir, 0o755); err != nil {
					t.Fatal(err)
				}
			}
			for _, file := range []string{old, l.versioned("1.1.0")} {
				if err := os.WriteFile(file, []byte(filepath.Base(file)), 0o755); err != nil {
					t.Fatal(err)
				}
			}
			var err error
			if plainFile {
				err = os.WriteFile(l.link, []byte("installed by hand"), 0o755)
			} else {
				err = os.Symlink(old, l.link)
			}
			if err != nil {
				t.Fatal(err)
			}
			before, _ := os.ReadFile(l.link)

			stop, done := make(chan struct{}), make(chan struct{})
			started := make(chan struct{})
			go func() {
				defer close(done)
				close(started)
				for {
					// Only "no such file" counts: while a symlink is renamed over another,
					// macOS can answer a lookup with "invalid argument" for an instant.
					if _, err := os.Stat(l.link); errors.Is(err, fs.ErrNotExist) {
						missing.Add(1)
					}
					rounds.Add(1)
					select {
					case <-stop:
						return
					default:
					}
				}
			}()
			<-started
			backup, err := publishLink(l, l.versioned("1.1.0"))
			if err != nil {
				t.Fatal(err)
			}
			if got, _ := os.ReadFile(l.link); string(got) != "hearth-1.1.0" {
				t.Fatalf("link reads %q after publishing", got)
			}
			if err := restoreLink(l.link, backup); err != nil {
				t.Fatal(err)
			}
			close(stop)
			<-done
			if got, _ := os.ReadFile(l.link); string(got) != string(before) {
				t.Fatalf("undo left %q, want %q", got, before)
			}
		}
		if n := missing.Load(); n > 0 {
			t.Errorf("plain file %v: the command was missing %d of %d times", plainFile, n, rounds.Load())
		}
	}
}
