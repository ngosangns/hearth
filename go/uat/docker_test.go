//go:build uat

package uat

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// fakeDocker stands in for the docker CLI: containers are files, `down` makes
// every call fail the way an unreachable Docker daemon does. The real docker on
// this machine is never run: the daemon finds this one first on PATH, and the
// catalog names it by absolute path.
const fakeDocker = `#!/bin/sh
state="$FAKE_STATE"
echo "$*" >>"$state/calls"
if [ -e "$state/down" ]; then
  echo "Cannot connect to the Docker daemon at unix:///var/run/docker.sock" >&2
  exit 1
fi
lookup() { # name or id -> container file
  for f in "$state/c/"*; do
    [ -e "$f" ] || continue
    read -r id at <"$f"
    if [ "$(basename "$f")" = "$1" ] || [ "$id" = "$1" ]; then echo "$f"; return 0; fi
  done
  return 1
}
case "$1" in
compose)
  case "$2" in
  up)
    [ -e "$state/fail-up" ] && { echo "image not found" >&2; exit 17; }
    n=$(($(cat "$state/n" 2>/dev/null || echo 0) + 1)); echo "$n" >"$state/n"
    [ -e "$state/c/$4" ] || echo "id$n start$n" >"$state/c/$4"
    echo "Container $4 Started" ;;
  stop)
    [ -e "$state/fail-stop" ] && { echo "permission denied" >&2; exit 1; }
    rm -f "$state/c/$3"
    echo "Container $3 Stopped" ;;
  esac ;;
inspect)
  shift
  format=""
  status=0
  while [ $# -gt 0 ]; do
    case "$1" in
    --type) shift 2 ;;
    -f) format="$2"; shift 2 ;;
    *)
      if f=$(lookup "$1"); then
        read -r id at <"$f"
        case "$format" in
        *Id*) printf '%s\ttrue\t%s\n' "$id" "$at" ;;
        *) echo true ;;
        esac
      else
        echo "Error: No such container: $1" >&2
        status=1
      fi
      shift ;;
    esac
  done
  exit $status ;;
logs)
  for name; do :; done
  echo "$name says hello from inside"
  while [ -e "$state/c/$name" ]; do sleep 0.2; done ;;
esac
`

const fakeTailscale = `#!/bin/sh
case "$1 $2" in
"serve status")
  if [ -e "$FAKE_STATE/serving" ]; then echo '{"Web":{"mac.tail1234.ts.net:443":{}}}'; else echo '{}'; fi ;;
"status --json") echo '{"Self":{"DNSName":"mac.tail1234.ts.net."}}' ;;
*) exit 1 ;;
esac
`

// fakeTools puts stand-ins for docker and tailscale first on the sandbox PATH.
func fakeTools(s *sandbox) (state, dir string) {
	s.t.Helper()
	base := filepath.Dir(s.home)
	state, dir = filepath.Join(base, "docker-state"), filepath.Join(base, "fake-bin")
	for _, d := range []string{filepath.Join(state, "c"), dir} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			s.t.Fatal(err)
		}
	}
	for name, script := range map[string]string{"docker": fakeDocker, "tailscale": fakeTailscale} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(script), 0o755); err != nil {
			s.t.Fatal(err)
		}
	}
	for i, kv := range s.env {
		if path, ok := strings.CutPrefix(kv, "PATH="); ok {
			s.env[i] = "PATH=" + dir + string(os.PathListSeparator) + path
		}
	}
	s.env = append(s.env, "FAKE_STATE="+state)
	return state, dir
}

func dockerSandbox(t *testing.T) (*sandbox, string) {
	t.Helper()
	s := newSandbox(t, "")
	state, dir := fakeTools(s)
	docker := filepath.Join(dir, "docker")
	s.write("hearth.yaml", fmt.Sprintf(`version: 1
services:
  cache:
    container: hearth-cache
    run: { argv: [%q, compose, up, -d, hearth-cache] }
    stop: { argv: [%q, compose, stop, hearth-cache] }
    readiness: { kind: container }
`, docker, docker))
	return s, state
}

func touch(t *testing.T, path string) {
	t.Helper()
	if err := os.WriteFile(path, nil, 0o600); err != nil {
		t.Fatal(err)
	}
}

func calls(state, prefix string) int {
	raw, _ := os.ReadFile(filepath.Join(state, "calls"))
	n := 0
	for _, line := range strings.Split(string(raw), "\n") {
		if strings.HasPrefix(line, prefix) {
			n++
		}
	}
	return n
}

// neverBecomes holds for longer than two polls of the container watcher.
func neverBecomes(s *sandbox, id string, unwanted ...string) {
	s.t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		got := s.state(id)
		for _, state := range unwanted {
			if got == state {
				s.t.Fatalf("%s became %s", id, got)
			}
		}
		time.Sleep(500 * time.Millisecond)
	}
}

func TestDockerServiceLifecycle(t *testing.T) {
	s, state := dockerSandbox(t)
	container := filepath.Join(state, "c", "hearth-cache")

	s.ok("start cache --wait")
	s.waitState("cache", "ready")
	eventually(t, func() bool {
		return strings.Contains(s.run("logs", "cache").all, "says hello from inside")
	}, func() string {
		return "the container's own output never reached the log:\n" + s.run("logs", "cache").all
	})

	// Docker not answering is not the container being gone.
	touch(t, filepath.Join(state, "down"))
	neverBecomes(s, "cache", "stopped", "failed")
	os.Remove(filepath.Join(state, "down"))
	s.waitState("cache", "ready")

	// A new daemon adopts the running container without starting another.
	ups := calls(state, "compose up")
	s.ok("manager restart")
	s.waitState("cache", "ready")
	if got := calls(state, "compose up"); got != ups {
		t.Fatalf("daemon restart ran compose up again (%d -> %d)", ups, got)
	}

	// Someone removes the container: it must not stay ready, and it is gone,
	// not somebody else's.
	os.Remove(container)
	s.waitState("cache", "stopped", "failed")

	s.ok("start cache --wait")
	s.waitState("cache", "ready")
	s.ok("stop cache --wait")
	s.waitState("cache", "stopped")
	if _, err := os.Stat(container); !os.IsNotExist(err) {
		t.Fatalf("stopped, but the container is still there: %v", err)
	}
}

func TestDockerStopThatDoesNotStopIsNotSuccess(t *testing.T) {
	s, state := dockerSandbox(t)
	container := filepath.Join(state, "c", "hearth-cache")
	s.ok("start cache --wait")
	s.waitState("cache", "ready")

	for _, fault := range []string{"fail-stop", "down"} {
		touch(t, filepath.Join(state, fault))
		r := s.run("stop", "cache", "--wait")
		if r.code == 0 {
			t.Fatalf("%s: stop reported success while the container runs:\n%s", fault, r.all)
		}
		os.Remove(filepath.Join(state, fault))
		if _, err := os.Stat(container); err != nil {
			t.Fatalf("%s: container disappeared: %v", fault, err)
		}
		if got := s.state("cache"); got == "stopped" {
			t.Fatalf("%s: recorded stopped while the container runs", fault)
		}
	}
	s.ok("stop cache --wait")
	s.waitState("cache", "stopped")
}

func TestDockerStartFailureIsReported(t *testing.T) {
	s, state := dockerSandbox(t)
	touch(t, filepath.Join(state, "fail-up"))
	r := s.run("start", "cache", "--wait")
	if r.code == 0 {
		t.Fatalf("start reported success:\n%s", r.all)
	}
	s.waitState("cache", "failed", "stopped")
	s.ok("logs cache", "image not found")
}

// A tailnet service is a task that asks tailscale to serve something and
// exits; it is ready while tailscale serves, and stopped by its stop command.
func TestTailnetReadinessAndURLs(t *testing.T) {
	s := newSandbox(t, "")
	state, _ := fakeTools(s)
	serving := filepath.Join(state, "serving")
	s.write("hearth.yaml", fmt.Sprintf(`version: 1
services:
  serve:
    run: { argv: [touch, %q] }
    stop: { argv: [rm, -f, %q] }
    readiness: { kind: tailnet }
    urls:
      - { url: "https://{tailnetHost}/app", label: app }
`, serving, serving))
	s.ok("start serve --wait")
	s.waitState("serve", "ready")
	s.ok("urls", "https://mac.tail1234.ts.net/app")

	// Serving that stops by itself is seen, also by a new daemon, and so is its
	// return.
	s.ok("manager restart")
	os.Remove(serving)
	s.waitState("serve", "running-unready")
	touch(t, serving)
	s.waitState("serve", "ready")
	s.ok("stop serve --wait")
	s.waitState("serve", "stopped")
	if _, err := os.Stat(serving); !os.IsNotExist(err) {
		t.Fatalf("stopped, and tailscale still serves: %v", err)
	}
}
