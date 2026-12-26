package fileio

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func unsafe(err error) bool {
	var u *UnsafeError
	return errors.As(err, &u)
}

// The token and state files are read and written through the guarded strategy.
// A link or a file other users can read must be refused, and whatever it points
// at must not be touched.
func TestGuardedRefusesFilesSomeoneElseCouldControl(t *testing.T) {
	io := GuardedFileIO{}
	for name, plant := range map[string]func(path, victim string) error{
		"symlink":     func(path, victim string) error { return os.Symlink(victim, path) },
		"hard link":   func(path, victim string) error { return os.Link(victim, path) },
		"group-read":  func(path, _ string) error { return writeMode(path, 0o640) },
		"world-write": func(path, _ string) error { return writeMode(path, 0o602) },
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			victim, path := filepath.Join(dir, "victim"), filepath.Join(dir, "token")
			if err := writeMode(victim, 0o600); err != nil {
				t.Fatal(err)
			}
			if err := plant(path, victim); err != nil {
				t.Fatal(err)
			}
			if _, err := io.ReadFile(path); !unsafe(err) {
				t.Errorf("read: %v", err)
			}
			if err := io.RemoveFile(path); !unsafe(err) {
				t.Errorf("remove: %v", err)
			}
			if err := io.Quarantine(path, "corrupt"); !unsafe(err) {
				t.Errorf("quarantine: %v", err)
			}
			if created, err := io.CreateExclusive(path, "new"); created || err != nil {
				t.Errorf("create over it: %v %v", created, err)
			}
			if data, err := os.ReadFile(victim); err != nil || string(data) != "old" {
				t.Errorf("victim is %q, %v", data, err)
			}
			if _, err := os.Lstat(path); err != nil {
				t.Errorf("the planted entry is gone: %v", err)
			}
		})
	}
}

func writeMode(path string, mode os.FileMode) error {
	if err := os.WriteFile(path, []byte("old"), mode); err != nil {
		return err
	}
	return os.Chmod(path, mode) // past the umask
}

func TestWritesAreWholeAndPrivate(t *testing.T) {
	for _, guarded := range []bool{true, false} {
		io := New(guarded)
		dir := filepath.Join(t.TempDir(), "run")
		path := filepath.Join(dir, "state.json")
		if got, err := io.ReadFile(path); got != nil || err != nil {
			t.Fatalf("missing file: %v %v", got, err)
		}
		for _, content := range []string{"a long first version", "v2"} {
			if err := io.WriteFile(path, content); err != nil {
				t.Fatal(err)
			}
			if got, err := io.ReadFile(path); err != nil || *got != content {
				t.Fatalf("guarded=%v: %v %v", guarded, got, err)
			}
		}
		for p, want := range map[string]os.FileMode{dir: 0o700, path: 0o600} {
			info, err := os.Stat(p)
			if err != nil || info.Mode().Perm() != want {
				t.Fatalf("guarded=%v: %s is %v %v", guarded, p, info.Mode(), err)
			}
		}
		// A failed replace leaves the old content and no temporary file.
		target := filepath.Join(dir, "blocked")
		if err := os.MkdirAll(filepath.Join(target, "child"), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := io.WriteFile(target, "x"); err == nil {
			t.Fatal("wrote over a directory")
		}
		entries, err := os.ReadDir(dir)
		if err != nil || len(entries) != 2 {
			t.Fatalf("guarded=%v: left behind %v %v", guarded, entries, err)
		}
		if created, err := io.CreateExclusive(path, "other"); created || err != nil {
			t.Fatalf("guarded=%v: replaced an existing file: %v %v", guarded, created, err)
		}
		if err := io.Quarantine(path, "corrupt"); err != nil {
			t.Fatal(err)
		}
		if kept, _ := filepath.Glob(path + ".corrupt-*"); len(kept) != 1 {
			t.Fatalf("guarded=%v: quarantine kept %v", guarded, kept)
		}
	}
}
