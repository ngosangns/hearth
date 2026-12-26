package configfile

import (
	"fmt"
	"math"
	"math/big"
	"math/rand"
	"strings"
	"testing"
)

// TestPropertyDurations: a duration such as "1m 30s" is its exact sum in
// milliseconds, or it is refused. A number too large to hold is never
// quietly read as something else.
func TestPropertyDurations(t *testing.T) {
	units := []struct {
		name  string
		nanos int64
	}{{"ns", 1}, {"us", 1e3}, {"µs", 1e3}, {"ms", 1e6}, {"s", 1e9}, {"m", 6e10}, {"h", 36e11}, {"d", 864e11}}
	numbers := []string{"0", "1", "7", "90", "3600000", "213503", "213504", "18446744073709", "18446744073710",
		"18446744073709551615", "18446744073709551616", "99999999999999999999999"}
	rng := rand.New(rand.NewSource(1))
	for range 20000 {
		var text strings.Builder
		sum := new(big.Int)
		for i := range 1 + rng.Intn(3) {
			number := numbers[rng.Intn(len(numbers))]
			unit := units[rng.Intn(len(units))]
			if i > 0 && rng.Intn(2) == 0 {
				text.WriteByte(' ')
			}
			text.WriteString(number + unit.name)
			n, _ := new(big.Int).SetString(number, 10)
			sum.Add(sum, n.Mul(n, big.NewInt(unit.nanos)))
		}
		got, ok := parseHumantime(text.String())
		fits := sum.IsUint64() && sum.Uint64() <= math.MaxUint64
		millis := fmt.Sprint(new(big.Int).Quo(sum, big.NewInt(1e6)))
		switch {
		case ok && fmt.Sprint(got) != millis:
			t.Fatalf("%q = %d ms, want %s", text.String(), got, millis)
		case !ok && fits:
			t.Fatalf("%q was refused", text.String())
		}
	}
	for _, bad := range []string{"", "s", "1", "1x", "-1s", "1.5s", " 1s", "1 s"} {
		if got, ok := parseHumantime(bad); ok {
			t.Errorf("%q = %d ms, want it refused", bad, got)
		}
	}
}
