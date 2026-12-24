package shared

import (
	"embed"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// starterFiles is a copy of the repo-root catalog.json and the scripts its
// recipes run. `task catalog:write` writes it; starter_test.go fails on drift.
//
//go:embed starter
var starterFiles embed.FS

// SeedStarterCatalog writes the starter files that are missing under root: each
// script on its own, then catalog.json. A file that exists is never rewritten or
// merged into, so edits and removed recipes stay. override is
// HEARTH_SHARED_CATALOG; when set, the user's catalog is elsewhere and nothing
// is written.
func SeedStarterCatalog(root, override string) error {
	if strings.TrimSpace(override) != "" {
		return nil
	}
	catalogPath := filepath.Join(root, CatalogFileName)
	unlock, err := lockCatalog(catalogPath)
	if err != nil {
		return err
	}
	defer unlock()

	// A linked script folder is the user's own tree (a checkout, say).
	if !isSymlink(filepath.Join(root, "scripts")) && !isSymlink(filepath.Join(root, "scripts", "catalog")) {
		err := fs.WalkDir(starterFiles, "starter/scripts", func(name string, entry fs.DirEntry, err error) error {
			if err != nil || entry.IsDir() {
				return err
			}
			return seedFile(filepath.Join(root, strings.TrimPrefix(name, "starter/")), name)
		})
		if err != nil {
			return err
		}
	}
	return seedFile(catalogPath, "starter/"+CatalogFileName)
}

func isSymlink(path string) bool {
	info, err := os.Lstat(path)
	return err == nil && info.Mode()&os.ModeSymlink != 0
}

// seedFile writes one embedded file at path unless something, even a dangling
// link, is already there. The write is a rename, so an interrupted seed leaves
// no half file behind.
func seedFile(path, name string) error {
	if _, err := os.Lstat(path); err == nil {
		return nil
	} else if !os.IsNotExist(err) {
		return Errorf("could not read %s: %v", path, err)
	}
	content, err := starterFiles.ReadFile(name)
	if err != nil {
		return Errorf("could not read embedded %s: %v", name, err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return Errorf("could not create %s: %v", filepath.Dir(path), err)
	}
	// embed drops the executable bit, and pack.sh runs package.sh directly.
	mode := os.FileMode(0o644)
	switch {
	case name == "starter/"+CatalogFileName:
		mode = 0o600 // a recipe may carry passwords
	case strings.HasPrefix(string(content), "#!"):
		mode = 0o755
	}
	if err := replaceFile(path, content, mode); err != nil {
		return Errorf("could not write %s: %v", path, err)
	}
	return nil
}
