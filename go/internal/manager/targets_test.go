package manager

import (
	"slices"
	"testing"
)

// A bulk operation takes one turn per service. A target named twice, however far
// apart, must not queue behind itself.
func TestTargetsAreUniqueAndSorted(t *testing.T) {
	targets := []string{"web", "api", "web"}
	if got := targetsFor(nil, &targets); !slices.Equal(got, []string{"api", "web"}) {
		t.Fatalf("targets %v", got)
	}
}
