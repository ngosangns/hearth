package shared

import (
	"errors"
	"math/rand"
	"os"
	"reflect"
	"strconv"
	"testing"

	"github.com/ngosangns/hearth/go/internal/fileio"
)

type failingWrites struct {
	fileio.PlainFileIO
	fail *bool
}

func (f failingWrites) WriteFile(path, content string) error {
	if *f.fail {
		return errors.New("disk full")
	}
	return f.PlainFileIO.WriteFile(path, content)
}

// TestModelRegistry runs random registrations, attachments, detachments and
// removals with some writes failing. Whatever a change answered, the running
// daemon and a restarted one must agree on the table, and only changes that
// were accepted are in it.
func TestModelRegistry(t *testing.T) {
	ids := []string{"db@1", "db@2", "cache@1"}
	projects := []string{"p1", "p2", "p3"}
	for run := range formalRuns(60) {
		rng := rand.New(rand.NewSource(int64(run)))
		root := t.TempDir()
		fail := false
		io := failingWrites{fail: &fail}
		registry, err := LoadRegistry(io, root)
		if err != nil {
			t.Fatal(err)
		}
		// id -> attached projects
		want := map[string]map[string]bool{}
		for step := range 30 {
			id, project := ids[rng.Intn(len(ids))], projects[rng.Intn(len(projects))]
			fail = rng.Intn(4) == 0
			op := rng.Intn(4)
			switch op {
			case 0:
				err = registry.Update(func(d *SharedRegistryData) error {
					if _, ok := d.Instances[id]; !ok {
						d.Instances[id] = SharedInstance{Name: id[:len(id)-2], Version: id[len(id)-1:]}
					}
					return nil
				})
				if err == nil && want[id] == nil {
					want[id] = map[string]bool{}
				}
			case 1, 2:
				// Changes the row's map in place, as attach and detach do.
				err = registry.Update(func(d *SharedRegistryData) error {
					instance, ok := d.Instances[id]
					if !ok {
						return nil
					}
					if op == 1 {
						if instance.Attachments == nil {
							instance.Attachments = map[string]SharedAttachment{}
						}
						instance.Attachments[project] = SharedAttachment{ProjectRoot: project, Provisioned: true}
					} else {
						delete(instance.Attachments, project)
					}
					d.Instances[id] = instance
					return nil
				})
				if err == nil && want[id] != nil {
					if op == 1 {
						want[id][project] = true
					} else {
						delete(want[id], project)
					}
				}
			case 3:
				_, err = registry.Remove(id)
				if err == nil {
					delete(want, id)
				}
			}
			restarted, err := LoadRegistry(io, root)
			if err != nil {
				t.Fatal(err)
			}
			for label, table := range map[string]*SharedRegistry{"running": registry, "restarted": restarted} {
				got := map[string]map[string]bool{}
				for _, instance := range table.List() {
					attached := map[string]bool{}
					for p := range instance.Attachments {
						attached[p] = true
					}
					got[instance.ID()] = attached
				}
				if !reflect.DeepEqual(got, want) {
					t.Fatalf("run %d step %d op %d %s %s (failed=%v): the %s daemon holds %v, want %v", run, step, op, id, project, fail, label, got, want)
				}
			}
		}
	}
}

// formalRuns is HEARTH_FORMAL_RUNS, for a longer search than the default.
func formalRuns(runs int) int {
	if n, err := strconv.Atoi(os.Getenv("HEARTH_FORMAL_RUNS")); err == nil && n > 0 {
		return n
	}
	return runs
}
