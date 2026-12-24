package shared

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

func TestConcurrentSetsKeepEveryRecipe(t *testing.T) {
	path := filepath.Join(t.TempDir(), "catalog.json")
	var wg sync.WaitGroup
	for i := range 20 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			// Each call opens its own lock file descriptor, as two processes would.
			if _, err := UpsertCatalogRecipe(path, fmt.Sprintf("s%d@1", i), []byte(recipeJSON()), false); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	doc, err := NewLocalCatalog(path).Document()
	if err != nil {
		t.Fatal(err)
	}
	if len(doc.Services) != 20 {
		t.Fatalf("%d of 20 recipes survived", len(doc.Services))
	}
}

// A file the ordered parser would only read part of must not be rewritten.
func TestEditRefusesACatalogItCannotReadWhole(t *testing.T) {
	path := filepath.Join(t.TempDir(), "catalog.json")
	for _, content := range []string{
		`{"version":1,"services":{}}` + "\n" + `{"services":{"mine":{}}}`,
		`{"version":1,"services":{}}}`,
		`{"version":1,"services":`,
		`[]`,
		``,
	} {
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
		if _, err := UpsertCatalogRecipe(path, "mm@2", []byte(recipeJSON()), true); err == nil {
			t.Fatalf("set accepted %q", content)
		}
		if err := RemoveCatalogRecipe(path, "mm@2"); err == nil {
			t.Fatalf("remove accepted %q", content)
		}
		if got := string(mustRead(t, path)); got != content {
			t.Fatalf("catalog %q became %q", content, got)
		}
	}
}

func TestFailedWriteKeepsTheCatalog(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root ignores directory permissions")
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "catalog.json")
	if _, err := UpsertCatalogRecipe(path, "mm@1", []byte(recipeJSON()), false); err != nil {
		t.Fatal(err)
	}
	before := string(mustRead(t, path))
	// The lock file exists already, so only the temporary file is refused.
	if err := os.Chmod(dir, 0o500); err != nil {
		t.Fatal(err)
	}
	defer os.Chmod(dir, 0o700)
	if _, err := UpsertCatalogRecipe(path, "mm@2", []byte(recipeJSON()), false); err == nil {
		t.Fatal("set reported success without writing")
	}
	if err := RemoveCatalogRecipe(path, "mm@1"); err == nil {
		t.Fatal("remove reported success without writing")
	}
	if got := string(mustRead(t, path)); got != before {
		t.Fatalf("catalog changed:\n%s", got)
	}
}

func TestEditKeepsModeAndSymlink(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "real", "mine.json")
	link := filepath.Join(dir, "catalog.json")
	if err := InitCatalogFile(target); err != nil {
		t.Fatal(err)
	}
	if info, err := os.Stat(target); err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("new catalog mode: %v %v", info.Mode(), err)
	}
	if err := os.Chmod(target, 0o640); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	if _, err := UpsertCatalogRecipe(link, "mm@1", []byte(recipeJSON()), false); err != nil {
		t.Fatal(err)
	}
	if info, err := os.Lstat(link); err != nil || info.Mode()&os.ModeSymlink == 0 {
		t.Fatal("the symlink was replaced by a file")
	}
	if info, err := os.Stat(target); err != nil || info.Mode().Perm() != 0o640 {
		t.Fatalf("mode: %v %v", info.Mode(), err)
	}
	if !strings.Contains(string(mustRead(t, target)), `"mm"`) {
		t.Fatal("the edit did not reach the target")
	}
	if err := os.Remove(target); err != nil {
		t.Fatal(err)
	}
	if err := InitCatalogFile(link); err == nil {
		t.Fatal("a dangling link was overwritten")
	}
}

func TestSetRejectsRecipesThatCannotWork(t *testing.T) {
	path := filepath.Join(t.TempDir(), "catalog.json")
	good := recipeJSON()
	with := func(old, new string) string {
		out := strings.Replace(good, old, new, 1)
		if out == good {
			t.Fatalf("no %s in the recipe", old)
		}
		return out
	}
	for name, body := range map[string]string{
		"not an object":     `[1]`,
		"trailing text":     good + ` {}`,
		"misspelled field":  with(`"env"`, `"envv"`),
		"other platform":    with(`darwin-arm64`, `linux-x64`),
		"url without hash":  with(`, "sha256": "abc"`, ``),
		"empty program":     with(`["postgres"]`, `[""]`),
		"unknown readiness": with(`"tcp"`, `"tpc"`),
		"log without match": with(`"tcp"`, `"log"`),
		"command without":   with(`"tcp"`, `"command"`),
		"pinned port zero":  with(`"env"`, `"ports": [0], "env"`),
		"too many ports":    with(`"env"`, `"additionalPorts": 9, "env"`),
	} {
		if _, err := UpsertCatalogRecipe(path, "mm@1", []byte(body), false); err == nil {
			t.Errorf("%s was accepted", name)
		}
	}
	for _, id := range []string{"..@1", "mm@..", "a/b@1", "mm@1/2", "mm@ 1"} {
		if _, err := UpsertCatalogRecipe(path, id, []byte(good), false); err == nil {
			t.Errorf("%s was accepted", id)
		}
	}
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("a refused recipe created the catalog")
	}
}

func TestValidateChecksEveryRecipe(t *testing.T) {
	path := filepath.Join(t.TempDir(), "catalog.json")
	body := `{"version":1,"services":{"x":{"versions":{"1":{"artifacts":{"darwin-arm64":{"script":"pack.sh"}},"readiness":{"kind":"tcp"}}}}}}`
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := ValidateCatalogFile(path); err == nil || !strings.Contains(err.Error(), "run command") {
		t.Fatalf("validate: %v", err)
	}
	if err := ValidateCatalogFile(filepath.Join("..", "..", "..", "catalog.json")); err != nil {
		t.Fatalf("shipped catalog: %v", err)
	}
}

func TestMissingRelativeScriptNamesWhereItLooked(t *testing.T) {
	dir := t.TempDir()
	installer := &TarballInstaller{DownloadsDir: dir, CatalogURL: CatalogFileURL(filepath.Join(dir, "catalog.json"))}
	_, err := installer.stageScript("redis", "scripts/catalog/pack.sh")
	if err == nil || !strings.Contains(err.Error(), filepath.Join(dir, "scripts/catalog/pack.sh")) {
		t.Fatalf("missing script: %v", err)
	}
}
