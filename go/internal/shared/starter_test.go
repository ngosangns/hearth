package shared

import (
	"bytes"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func starterNames(t *testing.T) []string {
	t.Helper()
	var names []string
	err := fs.WalkDir(starterFiles, "starter", func(name string, entry fs.DirEntry, err error) error {
		if err == nil && !entry.IsDir() {
			names = append(names, strings.TrimPrefix(name, "starter/"))
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return names
}

func seed(t *testing.T, root string) {
	t.Helper()
	if err := SeedStarterCatalog(root, ""); err != nil {
		t.Fatal(err)
	}
}

func put(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func body(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// assertScripts checks that every shipped script resolves for the installer,
// except those the caller wrote its own version of.
func assertScripts(t *testing.T, root string, edited ...string) {
	t.Helper()
	kept := map[string]bool{}
	for _, name := range edited {
		kept[name] = true
	}
	for _, name := range starterNames(t) {
		if name == CatalogFileName || kept[name] {
			continue
		}
		want, _ := starterFiles.ReadFile("starter/" + name)
		if body(t, filepath.Join(root, name)) != string(want) {
			t.Fatalf("%s differs from the shipped file", name)
		}
	}
}

func TestStarterMatchesRepo(t *testing.T) {
	repo := filepath.Join("..", "..", "..")
	want := map[string]bool{CatalogFileName: true, "scripts/catalog/MANIFEST": true}
	for _, line := range strings.Split(body(t, filepath.Join(repo, "scripts", "catalog", "MANIFEST")), "\n") {
		if line != "" && !strings.HasPrefix(line, "#") {
			want["scripts/catalog/"+line] = true
		}
	}
	names := starterNames(t)
	if len(names) != len(want) {
		t.Fatalf("starter has %d files, repo lists %d; run `task catalog:write`", len(names), len(want))
	}
	for _, name := range names {
		embedded, _ := starterFiles.ReadFile("starter/" + name)
		source, err := os.ReadFile(filepath.Join(repo, name))
		if !want[name] || err != nil || !bytes.Equal(embedded, source) {
			t.Fatalf("starter/%s drifted from the repo; run `task catalog:write` (%v)", name, err)
		}
	}
}

func TestSeedNewMachine(t *testing.T) {
	root := filepath.Join(t.TempDir(), ".hearth", "shared")
	seed(t, root)
	path := filepath.Join(root, CatalogFileName)
	if err := ValidateCatalogFile(path); err != nil {
		t.Fatal(err)
	}
	doc, err := NewLocalCatalog(path).Document()
	if err != nil || len(doc.Services) == 0 {
		t.Fatalf("starter catalog: %v", err)
	}
	assertScripts(t, root)
	for name, family := range doc.Services {
		for version, recipe := range family.Versions {
			script := recipe.Artifacts[SharedArtifactPlatform].Script
			if _, ok := localCatalogScript(CatalogFileURL(path), script); !ok {
				t.Fatalf("%s@%s: %s does not resolve", name, version, script)
			}
		}
	}
	for _, name := range []string{"pack.sh", "package.sh", "payload/redis/hearth-prepare"} {
		info, err := os.Stat(filepath.Join(root, "scripts", "catalog", name))
		if err != nil || info.Mode().Perm()&0o100 == 0 {
			t.Fatalf("%s is not executable: %v", name, err)
		}
	}
	info, err := os.Stat(path)
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("catalog mode: %v", err)
	}
}

// An older hearth left only the catalog it had cached.
func TestSeedUpgradedMachineAddsOnlyScripts(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, CatalogFileName)
	put(t, path, sampleDoc())
	seed(t, root)
	if body(t, path) != sampleDoc() {
		t.Fatal("the cached catalog was rewritten")
	}
	assertScripts(t, root)
}

func TestSeedKeepsEditsAndRemovals(t *testing.T) {
	root := t.TempDir()
	seed(t, root)
	path := filepath.Join(root, CatalogFileName)
	doc, err := NewLocalCatalog(path).Document()
	if err != nil {
		t.Fatal(err)
	}
	var id, version string
	for name, family := range doc.Services {
		for v := range family.Versions {
			id, version = name, v
		}
	}
	if err := RemoveCatalogRecipe(path, id+"@"+version); err != nil {
		t.Fatal(err)
	}
	if _, err := UpsertCatalogRecipe(path, "mine@1", []byte(`{"artifacts":{"darwin-arm64":{"url":"file:///x.tgz","sha256":"a"}},"run":{"argv":["x"]},"readiness":{"kind":"tcp"}}`), false); err != nil {
		t.Fatal(err)
	}
	edited := "scripts/catalog/versions.env"
	put(t, filepath.Join(root, edited), "MINE=1\n")
	before := body(t, path)

	seed(t, root)
	if body(t, path) != before || body(t, filepath.Join(root, edited)) != "MINE=1\n" {
		t.Fatal("a user edit was overwritten")
	}
	doc, err = NewLocalCatalog(path).Document()
	if err != nil || doc.Recipe(id, version) != nil || doc.Recipe("mine", "1") == nil {
		t.Fatalf("removed recipe came back or the added one was lost: %v", err)
	}

	// Removing every recipe leaves a file, so nothing returns either.
	put(t, path, `{"version":1,"services":{}}`)
	seed(t, root)
	if body(t, path) != `{"version":1,"services":{}}` {
		t.Fatal("an emptied catalog was refilled")
	}
}

func TestSeedLeavesDamagedCatalog(t *testing.T) {
	for _, damaged := range []string{"", `{"version":1,"services":{"redis":`} {
		root := t.TempDir()
		path := filepath.Join(root, CatalogFileName)
		put(t, path, damaged)
		seed(t, root)
		if body(t, path) != damaged {
			t.Fatalf("damaged catalog %q was rewritten", damaged)
		}
		assertScripts(t, root)
	}

	root := t.TempDir()
	path := filepath.Join(root, CatalogFileName)
	if err := os.Symlink(filepath.Join(root, "gone.json"), path); err != nil {
		t.Fatal(err)
	}
	seed(t, root)
	if _, err := os.Stat(path); !os.IsNotExist(err) || !isSymlink(path) {
		t.Fatalf("a dangling catalog link was replaced: %v", err)
	}
}

func TestSeedCompletesPartlyCopiedScripts(t *testing.T) {
	root := t.TempDir()
	kept := []string{"scripts/catalog/pack.sh", "scripts/catalog/payload/redis/hearth-ready"}
	for _, name := range kept {
		put(t, filepath.Join(root, name), "#!/bin/bash\n# mine\n")
	}
	seed(t, root)
	for _, name := range kept {
		if body(t, filepath.Join(root, name)) != "#!/bin/bash\n# mine\n" {
			t.Fatalf("%s was overwritten", name)
		}
	}
	assertScripts(t, root, kept...)
	if _, err := NewLocalCatalog(filepath.Join(root, CatalogFileName)).Document(); err != nil {
		t.Fatal(err)
	}
}

func TestSeedStaysOutOfUsersOwnTrees(t *testing.T) {
	root := t.TempDir()
	if err := SeedStarterCatalog(root, "/elsewhere/catalog.json"); err != nil {
		t.Fatal(err)
	}
	if entries, _ := os.ReadDir(root); len(entries) != 0 {
		t.Fatalf("wrote %v with HEARTH_SHARED_CATALOG set", entries)
	}

	checkout := t.TempDir()
	if err := os.Symlink(checkout, filepath.Join(root, "scripts")); err != nil {
		t.Fatal(err)
	}
	seed(t, root)
	if entries, _ := os.ReadDir(checkout); len(entries) != 0 {
		t.Fatalf("wrote %v into a linked script folder", entries)
	}
}
