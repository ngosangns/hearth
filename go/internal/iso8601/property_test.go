package iso8601

import (
	"testing"
	"time"
)

// TestPropertyEveryDay checks both directions against the standard library for
// every day of years 1 to 9999, at midnight, the last millisecond and one time
// in between.
func TestPropertyEveryDay(t *testing.T) {
	const layout = "2006-01-02T15:04:05.000Z"
	first := time.Date(1, 1, 1, 0, 0, 0, 0, time.UTC).UnixMilli()
	last := time.Date(9999, 12, 31, 0, 0, 0, 0, time.UTC).UnixMilli()
	for day := first; day <= last; day += 86_400_000 {
		for _, millis := range []int64{day, day + 45_296_789, day + 86_399_999} {
			want := time.UnixMilli(millis).UTC().Format(layout)
			if got := FormatMillis(millis); got != want {
				t.Fatalf("FormatMillis(%d) = %s, want %s", millis, got, want)
			}
			if back, ok := ParseMillis(want); !ok || back != millis {
				t.Fatalf("ParseMillis(%s) = %d, %v, want %d", want, back, ok, millis)
			}
		}
	}
}
