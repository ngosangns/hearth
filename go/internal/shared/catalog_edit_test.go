package shared

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func recipeJSON() string {
	return `{
	  "artifacts": {"darwin-arm64": {"url": "file:///tmp/p.tgz", "sha256": "abc"}},
	  "run": {"argv": ["postgres"]},
	  "readiness": {"kind": "tcp"},
	  "env": {"MINIO_ROOT_PASSWORD": "fake-root-pass-123"}
	}`
}

func TestCatalogInitSetRemoveKeepsServiceOrder(t *testing.T) {
	path := filepath.Join(t.TempDir(), "nested", "catalog.json")
	if err := InitCatalogFile(path); err != nil {
		t.Fatal(err)
	}
	if err := InitCatalogFile(path); !errors.Is(err, ErrCatalogExists) {
		t.Fatalf("second init: %v", err)
	}
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := InitCatalogFile(path); err == nil || string(mustRead(t, path)) != string(before) {
		t.Fatal("init rewrote an existing catalog")
	}
	seed := `{
  "version": 1,
  "services": {
    "zebra": {"versions": {"1": {"artifacts": {"darwin-arm64": {"url": "file:///tmp/z.tgz", "sha256": "abc"}}, "run": {"argv": ["z"]}, "readiness": {"kind": "tcp"}}}},
    "alpha": {"versions": {"1": {"artifacts": {"darwin-arm64": {"url": "file:///tmp/a.tgz", "sha256": "abc"}}, "run": {"argv": ["a"]}, "readiness": {"kind": "tcp"}}}}
  }
}
`
	if err := os.WriteFile(path, []byte(seed), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := UpsertCatalogRecipe(path, "mm@2", []byte(recipeJSON()), false); err != nil {
		t.Fatal(err)
	}
	text := string(mustRead(t, path))
	zebra := strings.Index(text, `"zebra"`)
	alpha := strings.Index(text, `"alpha"`)
	mm := strings.Index(text, `"mm"`)
	if zebra < 0 || alpha < zebra || mm < alpha {
		t.Fatalf("service order was not kept:\n%s", text)
	}
	doc, err := NewLocalCatalog(path).Document()
	if err != nil {
		t.Fatal(err)
	}
	if doc.Recipe("mm", "2") == nil || doc.Recipe("mm", "2").Env["MINIO_ROOT_PASSWORD"] != "fake-root-pass-123" {
		t.Fatal("set recipe was not stored")
	}
	if _, err := UpsertCatalogRecipe(path, "mm@2", []byte(recipeJSON()), false); !errors.Is(err, ErrRecipePresent) {
		t.Fatalf("replace: %v", err)
	}
	if string(mustRead(t, path)) != text {
		t.Fatal("refused replace rewrote the catalog")
	}
	bad := `{"artifacts":{"darwin-arm64":{"url":"file:///tmp/p.tgz","script":"pack.sh"}},"run":{"argv":["postgres"]},"readiness":{"kind":"tcp"}}`
	if _, err := UpsertCatalogRecipe(path, "mm@3", []byte(bad), false); err == nil {
		t.Fatal("invalid artifact was accepted")
	}
	if string(mustRead(t, path)) != text {
		t.Fatal("invalid recipe rewrote the catalog")
	}
	if err := RemoveCatalogRecipe(path, "zebra@1"); err != nil {
		t.Fatal(err)
	}
	text = string(mustRead(t, path))
	if strings.Contains(text, `"zebra"`) || strings.Index(text, `"alpha"`) > strings.Index(text, `"mm"`) {
		t.Fatalf("remove did not keep the remaining order:\n%s", text)
	}
	if err := ValidateCatalogFile(path); err != nil {
		t.Fatal(err)
	}
}

func TestCatalogRemoveMissingFileNamesThePath(t *testing.T) {
	path := filepath.Join(t.TempDir(), "catalog.json")
	err := RemoveCatalogRecipe(path, "postgres@16.4")
	if err == nil || !strings.Contains(err.Error(), path) {
		t.Fatalf("missing catalog: %v", err)
	}
	if _, statErr := os.Stat(path); !os.IsNotExist(statErr) {
		t.Fatal("remove created a catalog file")
	}
}

func mustRead(t *testing.T, path string) []byte {
	t.Helper()
	body, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return body
}
