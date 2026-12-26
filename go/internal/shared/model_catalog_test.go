package shared

import (
	"errors"
	"math/rand"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/ngosangns/hearth/go/internal/omap"
)

// randomValue is any JSON value a hand-written catalog can hold.
func randomValue(rng *rand.Rand, depth int) any {
	texts := []string{"", "a b", `q"uo\te`, "line\nbreak\ttab", "<&>", "Đà Nẵng 🙂", "\u2028\u2029\x00\x1f", "{port}", "1", "null"}
	switch kind := rng.Intn(8); {
	case kind == 0:
		return nil
	case kind == 1:
		return rng.Intn(2) == 0
	case kind == 2:
		return []int64{0, -1, 8080, 1 << 53, -(1 << 62)}[rng.Intn(5)]
	case kind == 3:
		return []float64{0.5, -2.25, 1e300, 1e-9, 123456.789}[rng.Intn(5)]
	case kind == 4 && depth < 3:
		var list []any
		for range rng.Intn(3) {
			list = append(list, randomValue(rng, depth+1))
		}
		return list
	case kind == 5 && depth < 3:
		object := omap.New()
		for range rng.Intn(4) {
			object.Set(texts[rng.Intn(len(texts))], randomValue(rng, depth+1))
		}
		return object
	default:
		return texts[rng.Intn(len(texts))]
	}
}

// TestPropertyCatalogWriter: whatever the file holds, rewriting it reads back
// as the same values in the same order.
func TestPropertyCatalogWriter(t *testing.T) {
	rng := rand.New(rand.NewSource(1))
	for run := range 5000 {
		value := randomValue(rng, 0)
		text := formatCatalogJSON(value)
		got, err := omap.ParseJSON(text)
		if err != nil {
			t.Fatalf("run %d: wrote invalid JSON %q: %v", run, text, err)
		}
		if !reflect.DeepEqual(got, value) {
			t.Fatalf("run %d: %#v was written as %q and read as %#v", run, value, text, got)
		}
	}
}

// TestModelCatalogEdits adds, replaces and removes recipes at random and
// compares the file with a plain list: the recipes are the accepted ones, and
// what hearth does not edit stays as the user wrote it.
func TestModelCatalogEdits(t *testing.T) {
	ids := []string{"db@1", "db@2", "cache@7.4", "web@1"}
	for run := range 25 {
		rng := rand.New(rand.NewSource(int64(run)))
		path := filepath.Join(t.TempDir(), "catalog.json")
		if err := os.WriteFile(path, []byte(`{"x-note":["keep",1.5,null],"version":1,"services":{}}`), 0o600); err != nil {
			t.Fatal(err)
		}
		want := map[string]bool{}
		for step := range 16 {
			id := ids[rng.Intn(len(ids))]
			var err error
			replace := rng.Intn(3) == 0
			remove := rng.Intn(3) == 0
			if remove {
				err = RemoveCatalogRecipe(path, id)
				if errors.Is(err, ErrRecipeMissing) != !want[id] || (want[id] && err != nil) {
					t.Fatalf("run %d step %d: remove %s: %v", run, step, id, err)
				}
				delete(want, id)
			} else {
				_, err = UpsertCatalogRecipe(path, id, []byte(recipeJSON()), replace)
				if errors.Is(err, ErrRecipePresent) != (want[id] && !replace) || (!errors.Is(err, ErrRecipePresent) && err != nil) {
					t.Fatalf("run %d step %d: set %s: %v", run, step, id, err)
				}
				want[id] = true
			}
			document, err := NewLocalCatalog(path).Document()
			if err != nil {
				t.Fatal(err)
			}
			for _, id := range ids {
				name, version, _ := SplitInstanceID(id)
				if (document.Recipe(name, version) != nil) != want[id] {
					t.Fatalf("run %d step %d: %s present=%v, want %v", run, step, id, !want[id], want[id])
				}
			}
			parsed, err := omap.ParseJSON(string(mustRead(t, path)))
			if err != nil {
				t.Fatal(err)
			}
			object := omap.AsObject(parsed)
			note, _ := object.Get("x-note")
			if object.Keys()[0] != "x-note" || !reflect.DeepEqual(note, []any{"keep", 1.5, nil}) {
				t.Fatalf("run %d step %d: the user's own key moved or changed: %v %#v", run, step, object.Keys(), note)
			}
		}
	}
}
