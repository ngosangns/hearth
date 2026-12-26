//go:build uat

package uat

import (
	"encoding/json"
	"strings"
	"testing"
)

// `events --follow` keeps telling the truth across a daemon restart: it says
// the daemon went away, then starts over from a fresh snapshot.
func TestEventsFollowSurvivesADaemonRestart(t *testing.T) {
	s := newSandbox(t, `version: 1
services:
  web:
    run: { shell: "exec sleep 600" }
    readiness: { kind: process }
`)
	s.fails(2, "events", "usage: hearth events --follow --json")
	s.fails(2, "events --follow", "usage: hearth events --follow --json")
	s.ok("manager ensure")
	out, stop := s.background("events --follow --json")
	kinds := func() (all []string) {
		for _, line := range strings.Split(out.String(), "\n") {
			var frame struct {
				Kind, Type string
			}
			if json.Unmarshal([]byte(line), &frame) == nil {
				all = append(all, frame.Kind+frame.Type)
			}
		}
		return all
	}
	count := func(want string) (n int) {
		for _, k := range kinds() {
			if k == want {
				n++
			}
		}
		return n
	}
	wait := func(want string, atLeast int) {
		t.Helper()
		eventually(t, func() bool { return count(want) >= atLeast },
			func() string { return "no " + want + " frame:\n" + out.String() })
	}
	wait("snapshot", 1)
	s.ok("start web --wait")
	wait("service.lifecycle", 1)
	s.ok("manager restart")
	wait("unavailable", 1)
	wait("snapshot", 2)
	s.ok("stop web --wait")
	eventually(t, func() bool { return strings.Contains(out.String(), `"stopped"`) },
		func() string { return out.String() })
	stop()
}
