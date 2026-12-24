package shared

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"

	"github.com/ngosangns/hearth/go/internal/catalog"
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

// editCatalog runs edit while holding an exclusive lock next to the catalog, so
// two edits cannot both read the old file and lose one of the changes. A catalog
// that is a symlink is edited at its target, and the link stays.
func editCatalog(path string, edit func(path string) error) error {
	if target, err := filepath.EvalSymlinks(path); err == nil {
		path = target
	} else if !os.IsNotExist(err) {
		return Errorf("could not read shared catalog %s: %v", path, err)
	} else if info, err := os.Lstat(path); err == nil && info.Mode()&os.ModeSymlink != 0 {
		return Errorf("shared catalog %s is a symlink to a missing file", path)
	}
	unlock, err := lockCatalog(path)
	if err != nil {
		return err
	}
	defer unlock()
	return edit(path)
}

// lockCatalog takes the exclusive lock next to the catalog at path, creating its
// directory when needed.
func lockCatalog(path string) (func(), error) {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, Errorf("could not create %s: %v", dir, err)
	}
	lock, err := os.OpenFile(path+".lock", os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, Errorf("could not lock shared catalog %s: %v", path, err)
	}
	for {
		err = syscall.Flock(int(lock.Fd()), syscall.LOCK_EX)
		if err != syscall.EINTR {
			break
		}
	}
	if err != nil {
		lock.Close()
		return nil, Errorf("could not lock shared catalog %s: %v", path, err)
	}
	return func() { lock.Close() }, nil // closing releases the lock
}

// InitCatalogFile writes an empty version-1 catalog when path is missing.
func InitCatalogFile(path string) error {
	return editCatalog(path, func(path string) error {
		if _, err := os.Stat(path); err == nil {
			return fmt.Errorf("%w at %s", ErrCatalogExists, path)
		} else if !os.IsNotExist(err) {
			return Errorf("could not read shared catalog %s: %v", path, err)
		}
		doc := omap.New()
		doc.Set("version", int64(1))
		doc.Set("services", omap.New())
		return writeCatalogDocument(path, doc)
	})
}

// ValidateCatalogFile parses path as smp does, then checks that every recipe
// has what an install and a start need.
func ValidateCatalogFile(path string) error {
	doc, err := NewLocalCatalog(path).Document()
	if err != nil {
		return err
	}
	for name, family := range doc.Services {
		for version, recipe := range family.Versions {
			if err := validateRecipe(name, version, &recipe); err != nil {
				return Errorf("%s: %v", path, err)
			}
		}
	}
	return nil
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
	err = editCatalog(path, func(path string) error {
		doc, err := loadCatalogObject(path, true)
		if err != nil {
			return err
		}
		services, err := objectChild(doc, "services")
		if err != nil {
			return err
		}
		family, err := objectChild(services, name)
		if err != nil {
			return err
		}
		versions, err := objectChild(family, "versions")
		if err != nil {
			return err
		}
		replaced = versions.Contains(version)
		if replaced && !replace {
			return fmt.Errorf("%w: %s", ErrRecipePresent, id)
		}
		versions.Set(version, recipe)
		return writeCatalogDocument(path, doc)
	})
	if err != nil {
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
	return editCatalog(path, func(path string) error {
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
	})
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

// catalogSegment is a service name or version. Both become directory names under
// installs/, so no separators and no "." or "..".
var catalogSegment = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._+-]*$`)

// parseRecipeJSON checks one recipe the user handed to `set` and returns it in
// its own key order, as it will be stored.
func parseRecipeJSON(name, version string, recipeJSON []byte) (*omap.OMap, error) {
	id := name + "@" + version
	if !catalogSegment.MatchString(name) || !catalogSegment.MatchString(version) {
		return nil, Errorf("%s: name and version may use letters, digits, '.', '_', '+', '-' and must start with a letter or digit", id)
	}
	// A misspelled field would otherwise be stored and silently ignored.
	var recipe SharedRecipe
	strict := json.NewDecoder(bytes.NewReader(recipeJSON))
	strict.DisallowUnknownFields()
	if err := strict.Decode(&recipe); err != nil {
		return nil, Errorf("%s: recipe is not valid: %v", id, err)
	}
	if !json.Valid(recipeJSON) {
		return nil, Errorf("%s: recipe is not valid JSON: text follows the recipe object", id)
	}
	if err := validateRecipe(name, version, &recipe); err != nil {
		return nil, err
	}
	parsed, err := omap.ParseJSON(string(recipeJSON))
	if err != nil {
		return nil, Errorf("%s: %v", id, err)
	}
	object := omap.AsObject(parsed)
	if object == nil {
		return nil, Errorf("%s: recipe must be a JSON object", id)
	}
	return object, nil
}

func validateRecipe(name, version string, recipe *SharedRecipe) error {
	id := name + "@" + version
	artifact, ok := recipe.Artifacts[SharedArtifactPlatform]
	if !ok {
		return Errorf("%s: recipe needs an artifact for %s", id, SharedArtifactPlatform)
	}
	if err := artifact.Validate(id); err != nil {
		return err
	}
	if artifact.URL != "" && artifact.Sha256 == "" {
		return Errorf("%s: a url artifact needs a sha256", id)
	}
	if !runnable(&recipe.Run) {
		return Errorf("%s: recipe needs a run command", id)
	}
	for _, port := range recipe.Ports {
		if port == 0 {
			return Errorf("%s: port 0 cannot be pinned", id)
		}
	}
	if recipe.AdditionalPorts >= MaxSharedPorts {
		return Errorf("%s: additionalPorts is at most %d", id, MaxSharedPorts-1)
	}
	if recipe.Readiness.PrimaryTcp {
		return nil
	}
	spec := recipe.Readiness.Spec
	switch spec.Kind {
	case "tcp", "process":
	case "http":
		if spec.URL == "" {
			return Errorf("%s: http readiness needs a url or a path", id)
		}
	case "command":
		if !runnable(spec.Command) {
			return Errorf("%s: command readiness needs a command", id)
		}
	case "log":
		if _, err := regexp.Compile(spec.Pattern); err != nil || spec.Pattern == "" {
			return Errorf("%s: log readiness needs a valid pattern", id)
		}
	case "":
		return Errorf("%s: recipe needs readiness", id)
	default:
		return Errorf("%s: readiness kind %q is not one of tcp, http, command, log, process", id, spec.Kind)
	}
	return nil
}

func runnable(command *catalog.CommandSpec) bool {
	return command != nil && (command.IsShell() || (len(command.Argv) > 0 && command.Argv[0] != ""))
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
	// The ordered parser reads one value and stops; rewriting a file with more
	// after it would drop that text.
	if !json.Valid(data) {
		return nil, Errorf("%s: shared catalog is not valid JSON; left unchanged", path)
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
	if err := replaceFile(path, []byte(text), 0o600); err != nil {
		return Errorf("could not write shared catalog %s: %v", path, err)
	}
	return nil
}

// replaceFile swaps in new content with a rename, after it is on disk. Any
// failure leaves the old file. The old file's mode is kept; a new file gets
// mode (0600 for a catalog, since a recipe may carry passwords).
func replaceFile(path string, content []byte, mode os.FileMode) error {
	if info, err := os.Stat(path); err == nil {
		mode = info.Mode().Perm()
	}
	file, err := os.CreateTemp(filepath.Dir(path), ".catalog-*.tmp")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	defer file.Close()
	if _, err := file.Write(content); err != nil {
		return err
	}
	if err := file.Chmod(mode); err != nil {
		return err
	}
	if err := file.Sync(); err != nil {
		return err
	}
	if err := file.Close(); err != nil {
		return err
	}
	return os.Rename(file.Name(), path)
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
