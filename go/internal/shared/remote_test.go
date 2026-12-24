// The local catalog is the file the user wrote. These tests cover that read,
// a missing or invalid file, and the repo-root example's template vars.
package shared

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode"

	"github.com/ngosangns/hearth/go/internal/catalog"
)

func sampleDoc() string {
	return `{
  "version": 1,
  "services": {
    "postgres": { "versions": { "16.4": {
      "artifacts": { "darwin-arm64": { "url": "http://example.invalid/p.tgz", "sha256": "abc" } },
      "run": { "argv": ["postgres"] },
      "readiness": { "kind": "tcp" }
    } } }
  }
}`
}

func TestReadsLocalCatalogUnchanged(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, CatalogFileName)
	if err := os.WriteFile(path, []byte(sampleDoc()), 0o644); err != nil {
		t.Fatal(err)
	}
	doc, err := NewLocalCatalog(path).Document()
	if err != nil {
		t.Fatal(err)
	}
	recipe := doc.Recipe("postgres", "16.4")
	if recipe == nil || recipe.Artifacts["darwin-arm64"].Sha256 != "abc" {
		t.Fatal("local recipe was not returned")
	}
	if _, ok := doc.Services["redis"]; ok {
		t.Fatal("local catalog gained a recipe it does not define")
	}
	after, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(after) != sampleDoc() {
		t.Fatal("reading the catalog rewrote it")
	}
}

func TestMissingCatalogNamesThePath(t *testing.T) {
	path := filepath.Join(t.TempDir(), CatalogFileName)
	_, err := NewLocalCatalog(path).Document()
	if err == nil || !strings.Contains(err.Error(), path) {
		t.Fatalf("missing catalog: %v", err)
	}
}

func TestInvalidCatalogErrors(t *testing.T) {
	path := filepath.Join(t.TempDir(), CatalogFileName)
	if err := os.WriteFile(path, []byte("{"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, err := NewLocalCatalog(path).Document()
	if err == nil || !strings.Contains(err.Error(), "not valid JSON") || !strings.Contains(err.Error(), path) {
		t.Fatalf("invalid catalog: %v", err)
	}
}

func TestResolveCatalogPathRejectsURL(t *testing.T) {
	dir := t.TempDir()
	for _, override := range []string{
		"https://example.invalid/catalog.json",
		"http://127.0.0.1:1/catalog.json",
		"file:///tmp/catalog.json",
	} {
		if _, err := ResolveCatalogPath(dir, override); err == nil || !strings.Contains(err.Error(), "filesystem path") {
			t.Fatalf("accepted %s: %v", override, err)
		}
	}
	got, err := ResolveCatalogPath(dir, "")
	if err != nil {
		t.Fatal(err)
	}
	want, err := filepath.Abs(filepath.Join(dir, CatalogFileName))
	if err != nil {
		t.Fatal(err)
	}
	if got != want {
		t.Fatalf("default path %s, want %s", got, want)
	}
	// A catalog-url file is not a source. The catalog is the json file.
	if err := os.WriteFile(filepath.Join(dir, "catalog-url"), []byte("https://example.invalid/catalog.json\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	ctx, err := NewContext(dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	if ctx.Catalog.Path() != want || ctx.CatalogURL != "file://"+want {
		t.Fatalf("context path %s url %s", ctx.Catalog.Path(), ctx.CatalogURL)
	}
	other := filepath.Join(dir, "mine.json")
	ctx, err = NewContext(dir, &other)
	if err != nil {
		t.Fatal(err)
	}
	if ctx.Catalog.Path() != other {
		t.Fatalf("override path %s", ctx.Catalog.Path())
	}
	bad := "file:///tmp/catalog.json"
	if _, err := NewContext(dir, &bad); err == nil {
		t.Fatal("NewContext accepted a catalog URL")
	}
}

func walkStrings(value any, path string, out *[]struct{ Path, Text string }) {
	switch v := value.(type) {
	case string:
		*out = append(*out, struct{ Path, Text string }{path, v})
	case []any:
		for i, item := range v {
			walkStrings(item, path+"["+string(rune('0'+i))+"]", out)
		}
	case map[string]any:
		for key, item := range v {
			walkStrings(item, path+"."+key, out)
		}
	}
}

func isExtraPort(name string) bool {
	if !strings.HasPrefix(name, "port") || len(name) <= 4 {
		return false
	}
	for _, c := range name[4:] {
		if !unicode.IsDigit(c) {
			return false
		}
	}
	return true
}

// The repo-root catalog.json is the example a user can copy. It must only
// reference template vars the daemon renders.
func TestShippedCatalogTemplatesOnlyUseKnownVars(t *testing.T) {
	path := filepath.Join("..", "..", "..", "catalog.json")
	text, err := os.ReadFile(path)
	if err != nil {
		t.Skipf("repo-root catalog.json not readable: %v", err)
	}
	doc, err := parseDocument(string(text))
	if err != nil {
		t.Fatalf("catalog.json parses: %v", err)
	}
	for _, name := range []string{"redis", "mongodb", "minio", "nginx", "kafka"} {
		if _, ok := doc.Services[name]; !ok {
			t.Fatalf("%s missing", name)
		}
	}
	var value map[string]any
	if err := json.Unmarshal(text, &value); err != nil {
		t.Fatal(err)
	}
	var stringsList []struct{ Path, Text string }
	walkStrings(value["services"], "services", &stringsList)
	instance := map[string]bool{
		"installDir": true, "dataDir": true, "port": true,
		"name": true, "version": true, "instanceId": true,
	}
	project := map[string]bool{
		"projectId": true, "projectDb": true, "projectUser": true,
		"projectBucket": true, "projectRoot": true,
	}
	for _, s := range stringsList {
		inAttachment := strings.Contains(s.Path, ".provision") ||
			strings.Contains(s.Path, ".deprovision") ||
			strings.Contains(s.Path, ".connection")
		for _, name := range catalog.TemplateVars(s.Text) {
			known := instance[name] ||
				isExtraPort(name) ||
				(inAttachment && project[name]) ||
				(strings.Contains(s.Path, ".connection") && name == "url")
			if !known {
				t.Fatalf("%s uses unknown template {%s}", s.Path, name)
			}
		}
	}
	for service, family := range doc.Services {
		for version, recipe := range family.Versions {
			blob, _ := json.Marshal(recipe)
			usesPort2 := false
			for _, name := range catalog.TemplateVars(string(blob)) {
				if name == "port2" {
					usesPort2 = true
				}
			}
			if usesPort2 && recipe.ExtraPortCount() < 1 {
				t.Fatalf("%s@%s uses {port2} without a second port (ports/additionalPorts)", service, version)
			}
			if recipe.AdditionalPorts > 0 && len(recipe.Ports) > 0 {
				t.Fatalf("%s@%s declares both ports and additionalPorts", service, version)
			}
			sha := recipe.Artifacts["darwin-arm64"].Sha256
			if len(sha) != 64 {
				t.Fatalf("%s@%s sha256", service, version)
			}
			for _, c := range sha {
				if !unicode.Is(unicode.Hex_Digit, c) || unicode.IsUpper(c) {
					t.Fatalf("%s@%s sha256", service, version)
				}
			}
		}
	}
	for _, recipe := range doc.Services["minio"].Versions {
		if recipe.AdditionalPorts != 1 {
			t.Fatal("minio recipe must have additionalPorts == 1")
		}
	}
	for _, recipe := range doc.Services["kafka"].Versions {
		if recipe.AdditionalPorts != 1 {
			t.Fatal("kafka recipe must have additionalPorts == 1")
		}
	}
}
