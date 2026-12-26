package render

import (
	"math/rand"
	"strings"
	"testing"
)

// TestPropertyTemplates builds templates from parts whose rendering is known:
// a defined `{var}` is replaced once, and everything else, `${NAME}` shell
// expansions, unknown vars and stray braces included, stays as written.
func TestPropertyTemplates(t *testing.T) {
	vars := map[string]string{"port": "5432", "dataDir": "/d a/{port}", "empty": ""}
	parts := []struct{ in, out string }{
		{"{port}", "5432"}, {"{dataDir}", "/d a/{port}"}, {"{empty}", ""},
		{"${port}", "${port}"}, {"${HOME:-x}", "${HOME:-x}"}, {"{other}", "{other}"},
		{"{}", "{}"}, {"{ port }", "{ port }"}, {"{1}", "{1}"}, {"a b", "a b"}, {"đ", "đ"}, {":5432}", ":5432}"},
	}
	rng := rand.New(rand.NewSource(1))
	for range 20000 {
		var in, out strings.Builder
		for range rng.Intn(6) {
			part := parts[rng.Intn(len(parts))]
			in.WriteString(part.in)
			out.WriteString(part.out)
		}
		if got := Str(in.String(), vars); got != out.String() {
			t.Fatalf("Str(%q) = %q, want %q", in.String(), got, out.String())
		}
	}
}
