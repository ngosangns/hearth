package paths

import (
	"math/rand"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestPropertyFolderName: a name that passes is exactly one folder below its
// parent, for every name of up to four of the characters that matter.
func TestPropertyFolderName(t *testing.T) {
	alphabet := []string{"a", ".", "/", "\\", "\x00", " ", "é"}
	names := []string{""}
	for range 4 {
		for _, name := range names {
			for _, c := range alphabet {
				names = append(names, name+c)
			}
		}
	}
	for _, name := range names {
		if !IsFolderName(name) {
			continue
		}
		joined := filepath.Join("/root/dir", name)
		if filepath.Dir(joined) != "/root/dir" || filepath.Base(joined) != name {
			t.Fatalf("%q passed and names %s", name, joined)
		}
	}
}

// TestPropertyContains builds random trees with links that point inside, out
// and nowhere. Whatever Contains allows is really under the root once the
// links above it are followed.
func TestPropertyContains(t *testing.T) {
	rng := rand.New(rand.NewSource(1))
	steps := []string{"a", "b", "in", "out", "gone", "..", "."}
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	root, outside := filepath.Join(base, "root"), filepath.Join(base, "outside")
	for _, dir := range []string{root + "/a/b", outside + "/a/b"} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	for link, target := range map[string]string{
		root + "/in": root + "/a", root + "/out": outside, root + "/gone": base + "/nowhere",
		root + "/a/out": outside, root + "/a/b/in": root,
	} {
		if err := os.Symlink(target, link); err != nil {
			t.Fatal(err)
		}
	}
	allowed, refused := 0, 0
	for range 20000 {
		var parts []string
		for range 1 + rng.Intn(4) {
			parts = append(parts, steps[rng.Intn(len(steps))])
		}
		path := root + "/" + strings.Join(parts, "/")
		if !Contains(root, path) {
			refused++
			continue
		}
		allowed++
		// The nearest existing parent, with links followed, is under the root.
		parent := filepath.Dir(filepath.Clean(path))
		for {
			real, err := filepath.EvalSymlinks(parent)
			if err == nil {
				if real != root && !strings.HasPrefix(real, root+"/") {
					t.Fatalf("%s was allowed; its parent is %s", path, real)
				}
				break
			}
			parent = filepath.Dir(parent)
		}
		if filepath.Clean(path) == root {
			t.Fatalf("the root itself was allowed: %s", path)
		}
	}
	if allowed < 1000 || refused < 1000 {
		t.Fatalf("%d allowed, %d refused: the trees do not exercise both", allowed, refused)
	}
}
