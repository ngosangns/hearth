package manager

import (
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/ngosangns/hearth/go/internal/fileio"
)

// TestPropertyLogPaging reads one log with every page size: following the
// cursor gives back the whole log, each page whole characters; and every
// starting cursor is either honoured or answered with `reset`.
func TestPropertyLogPaging(t *testing.T) {
	const text = "a\né đ Hà ₫ 🙂🙂\nz"
	store := NewCursorLogStore(fileio.PlainFileIO{}, t.TempDir(), 1024, 1024, 2)
	if err := store.Append("web", text); err != nil {
		t.Fatal(err)
	}
	size := uint64(len(text))
	for limit := uint64(1); limit <= size+2; limit++ {
		var got strings.Builder
		cursor := uint64(0)
		for cursor < size {
			page := store.Read("web", &cursor, &limit, 0, nil)
			if page.Reset || page.Cursor != cursor || page.NextCursor <= cursor || !utf8.ValidString(page.Data) ||
				strings.ContainsRune(page.Data, utf8.RuneError) || page.NextCursor-page.Cursor != uint64(len(page.Data)) {
				t.Fatalf("limit %d at %d: %+v", limit, cursor, page)
			}
			got.WriteString(page.Data)
			cursor = page.NextCursor
		}
		if got.String() != text {
			t.Fatalf("limit %d: pages spell %q", limit, got.String())
		}
		tail := store.Read("web", nil, &limit, 0, nil)
		if !strings.HasSuffix(text, tail.Data) || tail.NextCursor != size || !utf8.ValidString(tail.Data) || uint64(len(tail.Data)) > limit {
			t.Fatalf("limit %d: tail %+v", limit, tail)
		}
		for start := uint64(0); start <= size+3; start++ {
			page := store.Read("web", &start, &limit, 0, nil)
			valid := start == size || (start < size && utf8.RuneStart(text[start]))
			if page.Reset == valid {
				t.Fatalf("limit %d cursor %d: reset %v", limit, start, page.Reset)
			}
		}
	}
}
