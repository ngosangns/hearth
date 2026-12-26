package env

import (
	"math/rand"
	"strings"
	"testing"
)

// TestPropertyDotenvQuoting: any value written in quotes, with a comment or
// not, is read back as itself, and the lines around it too.
func TestPropertyDotenvQuoting(t *testing.T) {
	alphabet := []string{"a", " ", "#", " #", "'", `"`, `\`, "$", "{", "}", "${X}", "=", "\n", "\t", "é", "export "}
	double := strings.NewReplacer(`\`, `\\`, `"`, `\"`, `$`, `\$`, "\n", `\n`, "\t", `\t`)
	rng := rand.New(rand.NewSource(1))
	for range 100000 {
		var b strings.Builder
		for range rng.Intn(8) {
			b.WriteString(alphabet[rng.Intn(len(alphabet))])
		}
		value := b.String()
		comment := []string{"", "  # note", ` # "q" 'q'`}[rng.Intn(3)]
		lines := []string{"X=before", `K="` + double.Replace(value) + `"` + comment}
		// Single quotes are literal; they cannot hold a quote or a new line.
		if !strings.ContainsAny(value, "'\n") {
			lines = append(lines, "S='"+value+"'"+comment)
		}
		lines = append(lines, "AFTER=${X}")
		got := parseDotenv(strings.Join(lines, []string{"\n", "\r\n"}[rng.Intn(2)]))
		if got["K"] != value || got["AFTER"] != "before" {
			t.Fatalf("%q read as %q (after %q)", lines[1], got["K"], got["AFTER"])
		}
		if single, ok := got["S"]; ok && single != value {
			t.Fatalf("%q read as %q", lines[2], single)
		}
	}
}
