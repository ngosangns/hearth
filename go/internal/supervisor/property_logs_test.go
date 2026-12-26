package supervisor

import (
	"io"
	"math/rand"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

// One to four bytes per character, so a cut can land inside any of them.
const logSample = "a\né đ Hà Nội ₫ 🙂\nz"

// chunks is a pipe that delivers its data cut at the given sizes.
type chunks struct{ parts []string }

func (c *chunks) Read(p []byte) (int, error) {
	if len(c.parts) == 0 {
		return 0, io.EOF
	}
	n := copy(p, c.parts[0])
	if c.parts[0] = c.parts[0][n:]; c.parts[0] == "" {
		c.parts = c.parts[1:]
	}
	return n, nil
}

// cuts yields every way to cut text in two or three, then random cuttings.
func cuts(text string) [][]string {
	var out [][]string
	for i := 1; i < len(text); i++ {
		out = append(out, []string{text[:i], text[i:]})
		for j := i + 1; j < len(text); j++ {
			out = append(out, []string{text[:i], text[i:j], text[j:]})
		}
	}
	rng := rand.New(rand.NewSource(1))
	for range 200 {
		var parts []string
		for rest := text; rest != ""; {
			n := min(1+rng.Intn(5), len(rest))
			parts = append(parts, rest[:n])
			rest = rest[n:]
		}
		out = append(out, parts)
	}
	return out
}

// TestPropertyPipeOutputKeepsEveryByte: however a pipe cuts a service's output,
// what reaches the log is what was written.
func TestPropertyPipeOutputKeepsEveryByte(t *testing.T) {
	for _, parts := range cuts(logSample) {
		var got strings.Builder
		forwardStream(&chunks{parts: append([]string{}, parts...)}, func(s string) { got.WriteString(s) })
		if got.String() != logSample {
			t.Fatalf("cut %q: log holds %q, want %q", parts, got.String(), logSample)
		}
	}
}

// TestPropertyCaptureFileKeepsEveryByte: the same for a raw capture file that
// is polled while the service is still writing it.
func TestPropertyCaptureFileKeepsEveryByte(t *testing.T) {
	path := filepath.Join(t.TempDir(), "svc.raw.log")
	for _, parts := range cuts(logSample) {
		if err := os.WriteFile(path, nil, 0o600); err != nil {
			t.Fatal(err)
		}
		var got strings.Builder
		var offset atomic.Uint64
		var written string
		for _, part := range parts {
			written += part
			if err := os.WriteFile(path, []byte(written), 0o600); err != nil {
				t.Fatal(err)
			}
			drainRawLogOnce(path, &offset, func(s string) { got.WriteString(s) })
		}
		if got.String() != logSample {
			t.Fatalf("cut %q: log holds %q, want %q", parts, got.String(), logSample)
		}
	}
}
