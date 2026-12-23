package shared

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/ngosangns/hearth/go/internal/omap"
)

// ErrCatalogExists is returned when init is asked to write a file that is
// already there. The file is left unchanged.
var ErrCatalogExists = errors.New("catalog already exists")

// ErrRecipePresent is returned when set would replace a recipe and the caller
// did not confirm. The file is left unchanged.
var ErrRecipePresent = errors.New("recipe already exists")

// ErrRecipeMissing is returned when the named recipe is not in the catalog.
var ErrRecipeMissing = errors.New("recipe is not in the catalog")

// InitCatalogFile writes an empty version-1 catalog when path is missing.
func InitCatalogFile(path string) error {
	if _, err := os.Stat(path); err == nil {
		return fmt.Errorf("%w at %s", ErrCatalogExists, path)
	} else if !os.IsNotExist(err) {
		return Errorf("could not read shared catalog %s: %v", path, err)
	}
	doc := omap.New()
	doc.Set("version", int64(1))
	doc.Set("services", omap.New())
	return writeCatalogDocument(path, doc)
}

// ValidateCatalogFile parses path with the same rules smp uses.
func ValidateCatalogFile(path string) error {
	_, err := NewLocalCatalog(path).Document()
	return err
}

// CatalogHasRecipe reports whether name@version is in a readable catalog.
// A missing file is has=false and a nil error.
func CatalogHasRecipe(path, id string) (bool, error) {
	name, version, err := SplitInstanceID(id)
	if err != nil {
		return false, err
	}
	doc, err := NewLocalCatalog(path).Document()
	if err != nil {
		if os.IsNotExist(statErr(path)) {
			return false, nil
		}
		return false, err
	}
	return doc.Recipe(name, version) != nil, nil
}

// GetCatalogRecipe returns one recipe. A missing file or recipe is an error.
func GetCatalogRecipe(path, id string) (*SharedRecipe, error) {
	name, version, err := SplitInstanceID(id)
	if err != nil {
		return nil, err
	}
	doc, err := NewLocalCatalog(path).Document()
	if err != nil {
		return nil, err
	}
	recipe := doc.Recipe(name, version)
	if recipe == nil {
		return nil, fmt.Errorf("%w: %s", ErrRecipeMissing, id)
	}
	return recipe, nil
}

// UpsertCatalogRecipe inserts or replaces name@version. recipeJSON is one
// recipe object. replace must be true when that version is already present.
// The file is rewritten only after the whole catalog still parses. Key order
// of existing services is kept. A missing file is created.
func UpsertCatalogRecipe(path, id string, recipeJSON []byte, replace bool) (replaced bool, err error) {
	name, version, err := SplitInstanceID(id)
	if err != nil {
		return false, err
	}
	recipe, err := parseRecipeJSON(name, version, recipeJSON)
	if err != nil {
		return false, err
	}
	doc, err := loadCatalogObject(path, true)
	if err != nil {
		return false, err
	}
	services, err := objectChild(doc, "services")
	if err != nil {
		return false, err
	}
	family, err := objectChild(services, name)
	if err != nil {
		return false, err
	}
	versions, err := objectChild(family, "versions")
	if err != nil {
		return false, err
	}
	if versions.Contains(version) && !replace {
		return false, fmt.Errorf("%w: %s", ErrRecipePresent, id)
	}
	replaced = versions.Contains(version)
	encoded, err := json.Marshal(recipe)
	if err != nil {
		return false, Errorf("%s: %v", id, err)
	}
	parsed, err := omap.ParseJSON(string(encoded))
	if err != nil {
		return false, Errorf("%s: %v", id, err)
	}
	versions.Set(version, parsed)
	if err := writeCatalogDocument(path, doc); err != nil {
		return false, err
	}
	return replaced, nil
}

// RemoveCatalogRecipe deletes name@version. An empty service family is
// removed. The rest of the file stays, in its previous key order.
func RemoveCatalogRecipe(path, id string) error {
	name, version, err := SplitInstanceID(id)
	if err != nil {
		return err
	}
	doc, err := loadCatalogObject(path, false)
	if err != nil {
		return err
	}
	services, err := objectChild(doc, "services")
	if err != nil {
		return err
	}
	familyRaw, ok := services.Get(name)
	if !ok {
		return fmt.Errorf("%w: %s", ErrRecipeMissing, id)
	}
	family := omap.AsObject(familyRaw)
	if family == nil {
		return Errorf("%s: %s must be an object", path, name)
	}
	versionsRaw, ok := family.Get("versions")
	versions := omap.AsObject(versionsRaw)
	if !ok || versions == nil || !versions.Delete(version) {
		return fmt.Errorf("%w: %s", ErrRecipeMissing, id)
	}
	if versions.Len() == 0 {
		services.Delete(name)
	}
	return writeCatalogDocument(path, doc)
}

// SplitInstanceID splits `name@version`. A version may contain `.`; neither
// side may be empty or contain another `@`.
func SplitInstanceID(id string) (string, string, error) {
	index := strings.Index(id, "@")
	if index < 0 {
		return "", "", Errorf("expected <name>@<version>, got %s", id)
	}
	name := id[:index]
	version := id[index+1:]
	if name == "" || version == "" || strings.Contains(version, "@") {
		return "", "", Errorf("expected <name>@<version>, got %s", id)
	}
	return name, version, nil
}

func statErr(path string) error {
	_, err := os.Stat(path)
	return err
}

func parseRecipeJSON(name, version string, recipeJSON []byte) (*SharedRecipe, error) {
	var recipe SharedRecipe
	if err := json.Unmarshal(recipeJSON, &recipe); err != nil {
		return nil, Errorf("%s@%s: recipe is not valid JSON: %v", name, version, err)
	}
	if len(recipe.Artifacts) == 0 {
		return nil, Errorf("%s@%s: recipe needs an artifact", name, version)
	}
	if (!recipe.Run.IsArgv() && !recipe.Run.IsShell()) || (recipe.Run.IsArgv() && len(recipe.Run.Argv) == 0) {
		return nil, Errorf("%s@%s: recipe needs a run command", name, version)
	}
	if !recipe.Readiness.PrimaryTcp && recipe.Readiness.Spec.Kind == "" {
		return nil, Errorf("%s@%s: recipe needs readiness", name, version)
	}
	// parseDocument checks artifact exclusivity and the port rules.
	probe := SharedCatalogDocument{
		Version: 1,
		Services: map[string]SharedServiceFamily{
			name: {Versions: map[string]SharedRecipe{version: recipe}},
		},
	}
	blob, err := json.Marshal(probe)
	if err != nil {
		return nil, Errorf("%s@%s: %v", name, version, err)
	}
	if _, err := parseDocument(string(blob)); err != nil {
		return nil, Errorf("%s@%s: %v", name, version, err)
	}
	return &recipe, nil
}

func loadCatalogObject(path string, create bool) (*omap.OMap, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) && create {
			doc := omap.New()
			doc.Set("version", int64(1))
			doc.Set("services", omap.New())
			return doc, nil
		}
		if os.IsNotExist(err) {
			return nil, Errorf("no shared catalog at %s; write catalog.json there", path)
		}
		return nil, Errorf("could not read shared catalog %s: %v", path, err)
	}
	parsed, err := omap.ParseJSON(string(data))
	if err != nil {
		return nil, Errorf("%s: shared catalog is not valid JSON: %v", path, err)
	}
	doc := omap.AsObject(parsed)
	if doc == nil {
		return nil, Errorf("%s: shared catalog must be a JSON object", path)
	}
	if _, ok := doc.Get("version"); !ok {
		doc.Set("version", int64(1))
	}
	return doc, nil
}

func objectChild(parent *omap.OMap, key string) (*omap.OMap, error) {
	raw, ok := parent.Get(key)
	if !ok || raw == nil {
		child := omap.New()
		parent.Set(key, child)
		return child, nil
	}
	child := omap.AsObject(raw)
	if child == nil {
		return nil, Errorf("shared catalog field %s must be an object", key)
	}
	return child, nil
}

func writeCatalogDocument(path string, doc *omap.OMap) error {
	text := formatCatalogJSON(doc)
	if _, err := parseDocument(text); err != nil {
		return Errorf("%s: %v", path, err)
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return Errorf("could not create %s: %v", dir, err)
	}
	file, err := os.CreateTemp(dir, ".catalog-*.tmp")
	if err != nil {
		return Errorf("could not write shared catalog %s: %v", path, err)
	}
	tmp := file.Name()
	defer os.Remove(tmp)
	if _, err := file.WriteString(text); err != nil {
		file.Close()
		return Errorf("could not write shared catalog %s: %v", path, err)
	}
	if err := file.Close(); err != nil {
		return Errorf("could not write shared catalog %s: %v", path, err)
	}
	if err := os.Chmod(tmp, 0o644); err != nil {
		return Errorf("could not write shared catalog %s: %v", path, err)
	}
	if err := os.Rename(tmp, path); err != nil {
		return Errorf("could not write shared catalog %s: %v", path, err)
	}
	return nil
}

func formatCatalogJSON(v any) string {
	var b strings.Builder
	writeCatalogValue(&b, v, 0)
	b.WriteByte('\n')
	return b.String()
}

func writeCatalogValue(b *strings.Builder, v any, indent int) {
	switch t := v.(type) {
	case *omap.OMap:
		if t.Len() == 0 {
			b.WriteString("{}")
			return
		}
		b.WriteString("{\n")
		keys := t.Keys()
		for i, key := range keys {
			b.WriteString(strings.Repeat(" ", indent+2))
			b.WriteString(catalogString(key))
			b.WriteString(": ")
			value, _ := t.Get(key)
			writeCatalogValue(b, value, indent+2)
			if i < len(keys)-1 {
				b.WriteByte(',')
			}
			b.WriteByte('\n')
		}
		b.WriteString(strings.Repeat(" ", indent))
		b.WriteByte('}')
	case []any:
		if len(t) == 0 {
			b.WriteString("[]")
			return
		}
		b.WriteString("[\n")
		for i, item := range t {
			b.WriteString(strings.Repeat(" ", indent+2))
			writeCatalogValue(b, item, indent+2)
			if i < len(t)-1 {
				b.WriteByte(',')
			}
			b.WriteByte('\n')
		}
		b.WriteString(strings.Repeat(" ", indent))
		b.WriteByte(']')
	default:
		b.WriteString(catalogScalar(v))
	}
}

func catalogScalar(v any) string {
	switch t := v.(type) {
	case nil:
		return "null"
	case string:
		return catalogString(t)
	case bool:
		if t {
			return "true"
		}
		return "false"
	case int64:
		return fmt.Sprintf("%d", t)
	case float64:
		return fmt.Sprintf("%g", t)
	default:
		encoded, err := json.Marshal(t)
		if err != nil {
			return "null"
		}
		return string(encoded)
	}
}

func catalogString(s string) string {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(s); err != nil {
		return `""`
	}
	return strings.TrimSuffix(buf.String(), "\n")
}
