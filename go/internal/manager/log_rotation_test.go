package manager

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ngosangns/hearth/go/internal/fileio"
)

// Logs stay bounded on disk, the newest lines stay readable, and a follower
// whose file was rotated away is told to start over.
func TestLogRotation(t *testing.T) {
	directory := filepath.Join(t.TempDir(), "logs")
	open := func() *CursorLogStore { return NewCursorLogStore(fileio.New(true), directory, 1024, 100, 2) }
	store := open()
	if err := store.Append("web", "line-00\n"); err != nil {
		t.Fatal(err)
	}
	before := store.Read("web", nil, nil, 1, nil)
	// Past generation 9, where sorting names as text would delete the newest.
	for i := 1; i <= 200; i++ {
		if err := store.Append("web", fmt.Sprintf("line-%02d\n", i)); err != nil {
			t.Fatal(err)
		}
	}
	rotated, _ := filepath.Glob(filepath.Join(directory, "web.log.*"))
	if len(rotated) != 2 {
		t.Fatalf("kept %v", rotated)
	}
	total := 0
	for _, path := range append(rotated, filepath.Join(directory, "web.log")) {
		info, err := os.Stat(path)
		if err != nil || info.Size() > 100 {
			t.Fatalf("%s: %v %v", path, info.Size(), err)
		}
		data, _ := os.ReadFile(path)
		total += len(data)
		if path != filepath.Join(directory, "web.log") && !strings.Contains(string(data), "line-1") {
			t.Fatalf("an old generation survived instead of a new one: %s %q", path, data)
		}
	}
	after := store.Read("web", &before.NextCursor, nil, 1, &before.Generation)
	if !after.Reset || after.Generation == before.Generation || !strings.HasSuffix(after.Data, "line-200\n") {
		t.Fatalf("after rotation: %+v", after)
	}
	// A restarted daemon keeps counting, so an old cursor is still refused.
	if reopened := open().Read("web", nil, nil, 1, nil); reopened.Generation != after.Generation {
		t.Fatalf("generation %d after reopen, was %d", reopened.Generation, after.Generation)
	}
	if err := store.Append("web", strings.Repeat("x", 101)); err == nil {
		t.Fatal("accepted a chunk larger than a whole file")
	}
}
