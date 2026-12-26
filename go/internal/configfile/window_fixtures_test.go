package configfile

import (
	"encoding/json"
	"fmt"
	"math/rand"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/ngosangns/hearth/go/internal/paths"
)

// The window reads hearth.yaml with a small parser of its own
// (apps/hearth-gpui/src/catalog.rs). These files tie it to this one: each holds
// a config in one of the ways people write them and what the daemon reads from
// it. The Rust tests read the same files. After changing the generator, run
// HEARTH_UPDATE_FIXTURES=1 go test -run WindowFixtures ./internal/configfile
const windowFixtures = "../../../apps/hearth-gpui/testdata/catalogs.json"

type windowFixture struct {
	File             string     `json:"file"`
	Yaml             string     `json:"yaml"`
	Services         []string   `json:"services"`
	Disabled         []string   `json:"disabled"`
	Groups           [][]string `json:"groups"`
	RuntimeDirectory string     `json:"runtimeDirectory"`
}

type yamlWriter struct {
	rng  *rand.Rand
	unit string
	text strings.Builder
}

func (w *yamlWriter) line(depth int, format string, args ...any) {
	if w.rng.Intn(8) == 0 {
		w.text.WriteString([]string{"\n", "# group: nope\n", strings.Repeat(w.unit, depth) + "# disabled: true\n"}[w.rng.Intn(3)])
	}
	w.text.WriteString(strings.Repeat(w.unit, depth) + fmt.Sprintf(format, args...))
	if w.rng.Intn(8) == 0 {
		w.text.WriteString("  # note: {group: nope}")
	}
	w.text.WriteByte('\n')
}

func (w *yamlWriter) pick(of ...string) string { return of[w.rng.Intn(len(of))] }

func (w *yamlWriter) quoted(value string) string { return w.pick(value, `"`+value+`"`, "'"+value+"'") }

func (w *yamlWriter) service(id string) {
	var entry []string
	if w.rng.Intn(3) > 0 {
		entry = append(entry, "group: "+w.quoted(w.pick("infra", "core", "tools")))
	}
	if w.rng.Intn(3) == 0 {
		entry = append(entry, "disabled: "+w.pick("true", "True", "false"))
	}
	w.rng.Shuffle(len(entry), func(i, j int) { entry[i], entry[j] = entry[j], entry[i] })
	name := w.quoted(id)
	if w.rng.Intn(4) == 0 {
		entry = append(entry, `env: {group: "no", disabled: "true", X: "a, group: b}"}`,
			`run: {argv: ["true", "a,b", "}"]}`, "readiness: {kind: process}")
		w.rng.Shuffle(len(entry), func(i, j int) { entry[i], entry[j] = entry[j], entry[i] })
		w.line(1, "%s: {%s}", name, strings.Join(entry, ", "))
		return
	}
	w.line(1, "%s:", name)
	for _, key := range entry {
		w.line(2, "%s", key)
	}
	if w.rng.Intn(2) == 0 {
		w.line(2, "env:")
		w.line(3, `group: "nested"`)
		w.line(3, `disabled: "true"`)
	}
	w.line(2, "run:")
	w.line(3, `argv: ["true"]`)
	w.line(2, "readiness: {kind: process}")
}

func (w *yamlWriter) shared(name string) {
	group := "group: " + w.quoted(w.pick("infra", "core", "data"))
	switch w.rng.Intn(4) {
	case 0:
		w.line(1, "%s: %s", name, w.pick(`"8"`, "'8'"))
	case 1:
		w.line(1, `%s: {version: "8", %s}`, name, group)
	case 2:
		w.line(1, `%s: {%s, version: "8"}`, name, group)
	default:
		w.line(1, "%s:", w.quoted(name))
		w.line(2, `version: "8"`)
		w.line(2, "%s", group)
	}
}

func windowFixtureSet(t *testing.T) []windowFixture {
	var fixtures []windowFixture
	for seed := range 120 {
		rng := rand.New(rand.NewSource(int64(seed)))
		w := &yamlWriter{rng: rng, unit: []string{"  ", "    "}[rng.Intn(2)]}
		runtime := ".hearth/runtime-v1"
		w.line(0, "version: 1")
		if rng.Intn(3) == 0 {
			runtime = w.pick(".rt", "var/run time")
			w.line(0, "runtimeDirectory: %s", w.quoted(runtime))
		}
		services := 1 + rng.Intn(3)
		sections := []func(){
			func() {
				w.line(0, "services:")
				for _, id := range []string{"api", "web.v2", "db_1"}[:services] {
					w.service(id)
				}
			},
		}
		if rng.Intn(2) == 0 {
			sections = append(sections, func() {
				w.line(0, "shared:")
				for _, name := range []string{"redis", "mongodb"}[:1+rng.Intn(2)] {
					w.shared(name)
				}
			})
		}
		rng.Shuffle(len(sections), func(i, j int) { sections[i], sections[j] = sections[j], sections[i] })
		for _, section := range sections {
			section()
		}

		fixture := windowFixture{File: w.pick("hearth.yaml", "hearth.yml"), Yaml: w.text.String(), Disabled: []string{}, Groups: [][]string{}}
		root := t.TempDir()
		if err := os.WriteFile(filepath.Join(root, fixture.File), []byte(fixture.Yaml), 0o600); err != nil {
			t.Fatal(err)
		}
		loaded, err := LoadCatalog(root)
		if err != nil {
			t.Fatalf("seed %d: %v\n%s", seed, err, fixture.Yaml)
		}
		for _, service := range loaded.Catalog.Services {
			fixture.Services = append(fixture.Services, service.ID)
			if service.Disabled {
				fixture.Disabled = append(fixture.Disabled, service.ID)
			}
		}
		slices.Sort(fixture.Services)
		slices.Sort(fixture.Disabled)
		for _, group := range loaded.Catalog.GroupTree {
			fixture.Groups = append(fixture.Groups, append([]string{group.Name}, group.Members...))
		}
		fixture.RuntimeDirectory = runtime
		declared := ""
		if loaded.Catalog.RuntimeDirectory != nil {
			declared = *loaded.Catalog.RuntimeDirectory
		}
		if got := paths.ResolveRuntimeDirectory(root, declared); got != filepath.Join(root, runtime) {
			t.Fatalf("seed %d: runtime directory %s, want %s", seed, got, runtime)
		}
		fixtures = append(fixtures, fixture)
	}
	return fixtures
}

// TestModelWindowFixtures keeps the files in step with what the daemon reads.
func TestModelWindowFixtures(t *testing.T) {
	text, err := json.MarshalIndent(windowFixtureSet(t), "", " ")
	if err != nil {
		t.Fatal(err)
	}
	text = append(text, '\n')
	if os.Getenv("HEARTH_UPDATE_FIXTURES") != "" {
		if err := os.WriteFile(windowFixtures, text, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	saved, err := os.ReadFile(windowFixtures)
	if err != nil || string(saved) != string(text) {
		t.Fatalf("%s is out of date (%v); run this test with HEARTH_UPDATE_FIXTURES=1", windowFixtures, err)
	}
}
