package manager

import (
	"errors"
	"fmt"
	"math/rand"
	"os"
	"strconv"
	"strings"
	"testing"

	"github.com/ngosangns/hearth/go/internal/fileio"
)

// faultIO fails or "crashes" at the chosen mutating call of a log store.
type faultIO struct {
	fileio.PlainFileIO
	countdown *int
	crash     bool
}

type crashed struct{}

var errInjected = errors.New("injected write failure")

func (f faultIO) hit() error {
	*f.countdown--
	if *f.countdown != 0 {
		return nil
	}
	if f.crash {
		panic(crashed{})
	}
	return errInjected
}

func (f faultIO) WriteFile(path, content string) error {
	if err := f.hit(); err != nil {
		return err
	}
	// Atomic like PlainFileIO, without the fsync that makes thousands of runs slow.
	if err := os.WriteFile(path+".tmp", []byte(content), 0o600); err != nil {
		return err
	}
	return os.Rename(path+".tmp", path)
}

func (f faultIO) RemoveFile(path string) error {
	if err := f.hit(); err != nil {
		return err
	}
	return f.PlainFileIO.RemoveFile(path)
}

// TestModelLogStore runs random appends, reads and daemon restarts, with a
// write failing or the daemon dying at a random point. A follower keeps a byte
// position and a generation, so the rule is: a generation never goes back, and
// the bytes it names only ever grow. An accepted append is in the current file.
func TestModelLogStore(t *testing.T) {
	const maxBytes = 64
	for run := range formalRuns(600) {
		rng := rand.New(rand.NewSource(int64(run)))
		directory := t.TempDir()
		var countdown int
		var store *CursorLogStore
		var history []string
		open := func(crash bool) {
			store = NewCursorLogStore(faultIO{countdown: &countdown, crash: crash}, directory, 4*maxBytes, maxBytes, 2)
		}
		open(false)

		seen := map[uint64]string{}
		var newest uint64
		check := func() {
			t.Helper()
			zero, limit := uint64(0), uint64(4*maxBytes)
			slice := store.Read("web", &zero, &limit, 0, nil)
			if slice.Generation < newest {
				t.Fatalf("run %d: generation went back from %d to %d\n%s", run, newest, slice.Generation, strings.Join(history, "\n"))
			}
			if before, ok := seen[slice.Generation]; ok && !strings.HasPrefix(slice.Data, before) {
				t.Fatalf("run %d: generation %d held %q and now holds %q\n%s", run, slice.Generation, before, slice.Data, strings.Join(history, "\n"))
			}
			seen[slice.Generation], newest = slice.Data, slice.Generation
		}

		for step := range 40 {
			switch rng.Intn(6) {
			case 0:
				countdown = 0
				open(false)
				history = append(history, "restart")
			case 1:
				countdown = 1 + rng.Intn(6)
				crash := rng.Intn(2) == 0
				store.io = faultIO{countdown: &countdown, crash: crash}
				history = append(history, fmt.Sprintf("arm crash=%v at write %d", crash, countdown))
				continue
			}
			line := fmt.Sprintf("[%d.%d %s]", run, step, strings.Repeat("x", rng.Intn(30)))
			var err error
			died := func() (died bool) {
				defer func() {
					if r := recover(); r != nil {
						if _, ok := r.(crashed); !ok {
							panic(r)
						}
						died = true
					}
				}()
				err = store.Append("web", line)
				return false
			}()
			history = append(history, fmt.Sprintf("append %q err=%v died=%v", line, err, died))
			if died {
				countdown = 0
				open(false)
			}
			check()
			if err == nil && !died {
				raw, readErr := os.ReadFile(store.pathFor("web"))
				if readErr != nil || !strings.HasSuffix(string(raw), line) {
					t.Fatalf("run %d: accepted %q is not at the end of the log (%v)\n%s", run, line, readErr, strings.Join(history, "\n"))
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
