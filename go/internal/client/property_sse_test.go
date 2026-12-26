package client

import (
	"math/rand"
	"reflect"
	"strings"
	"testing"
)

// parse feeds text to the parser and the frame cap, cut at random places.
func parse(t *testing.T, rng *rand.Rand, text string, limit int) ([]sseEvent, error) {
	t.Helper()
	var events []sseEvent
	parser, cap := &sseParser{}, &sseFrameCap{}
	for text != "" {
		n := min(1+rng.Intn(7), len(text))
		chunk := []byte(text[:n])
		text = text[n:]
		if err := cap.feed(chunk, limit); err != nil {
			return events, err
		}
		if err := parser.feed(chunk, func(ev sseEvent) error { events = append(events, ev); return nil }); err != nil {
			t.Fatal(err)
		}
	}
	return events, nil
}

// TestPropertyEventStreamCutting: frames with any line ending, with comments,
// and cut anywhere by the network, decode to what was sent, and only a frame
// over the limit fails the stream.
func TestPropertyEventStreamCutting(t *testing.T) {
	rng := rand.New(rand.NewSource(1))
	for run := range 4000 {
		var wire strings.Builder
		var want []sseEvent
		eol := func() string { return []string{"\n", "\r\n", "\r"}[rng.Intn(3)] }
		for range 1 + rng.Intn(6) {
			// One ending per frame: "\r" followed by "\n" would read as one.
			end := eol()
			if rng.Intn(4) == 0 {
				wire.WriteString(": keep-alive" + end + end)
			}
			event := sseEvent{Type: []string{"replay", "service.log"}[rng.Intn(2)]}
			wire.WriteString("event: " + event.Type + end)
			var lines []string
			for range 1 + rng.Intn(3) {
				line := []string{"", "{}", `{"a":": b"}`, " led", "Đà Nẵng 🙂"}[rng.Intn(5)]
				lines = append(lines, line)
				wire.WriteString("data: " + line + end)
			}
			event.Data = strings.Join(lines, "\n")
			wire.WriteString(end)
			want = append(want, event)
		}
		// A trailing comment lets a parser holding a final "\r" see what follows.
		wire.WriteString(":\n")
		text := wire.String()
		// No frame here is near 200 bytes, but together they often are.
		got, err := parse(t, rng, text, 200)
		if err != nil {
			t.Fatalf("run %d: %v on %q", run, err, text)
		}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("run %d: %q decoded to %#v, want %#v", run, text, got, want)
		}
		if _, err := parse(t, rng, text+"data: "+strings.Repeat("x", 300), 200); err == nil {
			t.Fatalf("run %d: an oversized frame passed", run)
		}
	}
}
