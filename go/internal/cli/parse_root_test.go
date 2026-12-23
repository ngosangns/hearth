package cli

import (
	"os"
	"path/filepath"
	"testing"
)

func TestParseRootMakesARelativeRootAbsolute(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	want, _ := os.Getwd()
	root, rest, err := ParseRoot([]string{"--root", ".", "status"})
	if err != nil {
		t.Fatal(err)
	}
	if root != want || !filepath.IsAbs(root) || len(rest) != 1 || rest[0] != "status" {
		t.Fatalf("root %q rest %v, want %q", root, rest, want)
	}
}
