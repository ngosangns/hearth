package redact

import (
	"math/rand"
	"net/url"
	"strings"
	"testing"
)

func pick(rng *rand.Rand, alphabet []string, min, max int) string {
	var b strings.Builder
	for range min + rng.Intn(max-min+1) {
		b.WriteString(alphabet[rng.Intn(len(alphabet))])
	}
	return b.String()
}

// TestPropertyURLPasswordNeverShows builds connection URLs from parts, with the
// punctuation people put in passwords, and checks that neither a masked value
// nor a masked log line holds any part of the password, and that nothing else
// changes. Go's own parser is the judge of where the password ends.
func TestPropertyURLPasswordNeverShows(t *testing.T) {
	// SECRET is in every password, so a leaked piece of one is recognisable.
	punctuation := []string{"@", "!", "$", "&", "'", "(", ")", "*", "+", ",", ";", "=", ".", "-", "_", "~", ":", "%40", "%2F", "Q7", "z"}
	rng := rand.New(rand.NewSource(1))
	for range 20000 {
		password := pick(rng, punctuation, 0, 4) + "Qs" + pick(rng, punctuation, 0, 4) + "Qs"
		user := pick(rng, []string{"app", "u", "-", "."}, 0, 2)
		host := []string{"127.0.0.1:5432", "db", "[::1]:80"}[rng.Intn(3)]
		tail := []string{"", "/db", "/db?mail=a@b.c", "/@vite/client"}[rng.Intn(4)]
		raw := "postgres://" + user + ":" + password + "@" + host + tail
		if _, err := url.Parse(raw); err != nil {
			continue
		}
		want := "postgres://" + user + ":" + Mask + "@" + host + tail
		if got := MaskURL(raw); got != want {
			t.Fatalf("MaskURL(%q) = %q, want %q", raw, got, want)
		}
		if line := Text("dial " + raw + " failed"); strings.Contains(line, "Qs") {
			t.Fatalf("Text left part of the password of %q: %q", raw, line)
		}
	}
}

// TestPropertyURLWithoutPasswordIsUnchanged: an "@" or ":" later in a URL does
// not make its port a password.
func TestPropertyURLWithoutPasswordIsUnchanged(t *testing.T) {
	for _, user := range []string{"", "app@"} {
		for _, host := range []string{"localhost", "localhost:3000", "[::1]", "[::1]:80", "db.internal:5432"} {
			for _, tail := range []string{"", "/", "/@vite/client", "/a:b@c", "?to=a@b.c", "#x:y@z", "/users/:id@2x.png"} {
				raw := "http://" + user + host + tail
				if got := MaskURL(raw); got != raw {
					t.Errorf("MaskURL(%q) = %q", raw, got)
				}
			}
		}
	}
}
