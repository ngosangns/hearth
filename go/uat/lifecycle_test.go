//go:build uat

package uat

import (
	"fmt"
	"os"
	"strings"
	"syscall"
	"testing"
	"time"
)

func stack(a, b int) string {
	return fmt.Sprintf(`version: 1
services:
  db:
    group: core
    run: { shell: "echo db-up; exec nc -lk %d" }
    readiness: { kind: tcp }
    ports: [{ port: %d, label: tcp }]
  web:
    group: core
    run: { shell: "echo web-up; exec nc -lk %d" }
    readiness: { kind: tcp }
    ports: [{ port: %d, label: tcp }]
  off:
    disabled: true
    run: { shell: "sleep 60" }
    readiness: { kind: process }
`, a, a, b, b)
}

func TestManagerAndGroupLifecycle(t *testing.T) {
	a, b := freePort(t), freePort(t)
	s := newSandbox(t, stack(a, b))
	if doc := s.json("start core --dry-run --json"); doc["dryRun"] != true {
		t.Fatalf("dry run: %v", doc)
	}
	s.fails(3, "manager status") // the dry run started no daemon

	masked := s.json("manager ensure --json")
	revealed := s.json("manager ensure --json --reveal")
	if masked["token"] == revealed["token"] || len(revealed["token"].(string)) < 16 {
		t.Fatal("token is not masked by default")
	}
	s.ok("manager status --json", `"protocolVersion"`)

	s.ok("start core --wait")
	s.waitState("db", "ready")
	s.waitState("web", "ready")
	db, web := s.pid("db"), s.pid("web")
	if !alive(db) || !alive(web) {
		t.Fatal("not running")
	}
	s.ok("start db --wait")
	if s.pid("db") != db {
		t.Fatal("start of a running service replaced it")
	}
	s.ok("status", "db", "web")
	s.ok("status db", "db")
	s.ok("status core --json", "web")

	s.ok("restart db --wait")
	s.waitState("db", "ready")
	if next := s.pid("db"); next == db || alive(db) || !alive(web) {
		t.Fatalf("restart: db %d -> %d, web alive %v", db, next, alive(web))
	}

	// Restarting the daemon leaves services running and adopts them.
	db = s.pid("db")
	s.ok("manager restart")
	s.waitState("db", "ready")
	if s.pid("db") != db || s.pid("web") != web {
		t.Fatal("daemon restart replaced services")
	}

	s.ok("stop core --wait")
	s.waitState("db", "stopped")
	s.waitState("web", "stopped")
	eventually(t, func() bool { return !listening(a) && !listening(b) }, func() string { return "ports still held" })
	s.ok("stop db") // stopping a stopped service is fine

	s.fails(2, "start off", "disabled")
	s.fails(2, "restart off", "disabled")
	s.ok("status off")
	s.ok("start all --wait")

	s.fails(6, "manager stop", "needs confirmation")
	doc := s.fails(6, "manager stop --json")
	if !strings.Contains(doc.stdout, `"exit":6`) {
		t.Fatalf("needs-confirm JSON: %s", doc.stdout)
	}
	s.ok("manager stop --yes")
	eventually(t, func() bool { return !listening(a) && !listening(b) }, func() string { return "manager stop left services" })
	s.fails(3, "manager status")
}

func TestDaemonCrashThenAdoption(t *testing.T) {
	a, b := freePort(t), freePort(t)
	s := newSandbox(t, stack(a, b))
	s.ok("manager ensure")
	daemon := s.daemonPid()
	s.ok("start core --wait")
	s.waitState("db", "ready")
	db, web := s.pid("db"), s.pid("web")
	syscall.Kill(daemon, syscall.SIGKILL)
	eventually(t, func() bool { return !alive(daemon) }, func() string { return "daemon survived SIGKILL" })
	// one service dies while nobody watches
	syscall.Kill(web, syscall.SIGKILL)
	s.ok("manager ensure")
	s.waitState("db", "ready")
	if s.pid("db") != db {
		t.Fatal("db was not adopted")
	}
	s.waitState("web", "failed", "stopped")
	s.ok("start web --wait")
	s.waitState("web", "ready")
	s.ok("stop db --wait")
	if alive(db) {
		t.Fatal("adopted service survived stop")
	}
}

func TestReadinessKindsAndFailures(t *testing.T) {
	h := freePort(t)
	s := newSandbox(t, fmt.Sprintf(`version: 1
services:
  web:
    run: { shell: "exec python3 server.py %d" }
    readiness: { kind: http, path: / }
    ports: [{ port: %d, label: tcp }]
  logged:
    run: { shell: "sleep 1; echo server READY now; exec sleep 60" }
    readiness: { kind: log, pattern: "server READY" }
  command:
    run: { shell: "exec sleep 61" }
    readiness: { kind: command, command: { shell: "test -f flag" } }
  job:
    run: { shell: "echo done > marker.txt; sleep 1" }
    readiness: { kind: exit }
  badjob:
    run: { shell: "echo boom; sleep 1; exit 3" }
    readiness: { kind: exit }
  forever:
    run: { shell: "exec sleep 62" }
    readiness: { kind: exit }
  prep:
    run: { shell: "exec sleep 63" }
    preparationCommand: { command: { shell: "exit 7" } }
    readiness: { kind: process }
  crashy:
    run: { shell: "echo crashing; sleep 1; exit 1" }
    readiness: { kind: process }
    restart: { on: on-failure, maxRestarts: 2, delayMs: 200ms }
`, h, h))
	s.write("server.py", server)
	s.ok("start web --wait")
	s.waitState("web", "ready")
	s.ok("start logged --wait")
	s.waitState("logged", "ready")

	s.ok("start command --wait")
	s.waitState("command", "running-unready")
	s.write("flag", "")
	s.waitState("command", "ready")

	s.ok("start job --wait")
	s.waitState("job", "succeeded")
	s.ok("stop job")
	s.waitState("job", "succeeded")
	if r := s.run("start", "badjob", "--wait"); r.code != 0 && r.code != 5 {
		t.Fatalf("badjob: %d", r.code)
	}
	s.waitState("badjob", "failed")

	// stop ends a job that would never finish
	s.ok("start forever")
	s.waitState("forever", "running")
	pid := s.pid("forever")
	s.ok("stop forever --wait")
	s.waitState("forever", "stopped")
	if alive(pid) {
		t.Fatal("exit job survived stop")
	}

	s.fails(5, "start prep --wait", "prep")
	s.waitState("prep", "failed")
	s.fails(5, "start prep --wait --json", `"exit":5`)

	s.run("start", "crashy", "--wait")
	eventually(t, func() bool {
		return strings.Count(s.ok("logs crashy --tail 100").all, "crashing") >= 1 && s.state("crashy") == "failed"
	}, func() string { return "crashy: " + s.state("crashy") })
	time.Sleep(3 * time.Second)
	if st := s.state("crashy"); st != "failed" {
		t.Fatalf("restart limit not honoured: %s", st)
	}
}

func TestLogsURLsEventsAndOperations(t *testing.T) {
	p := freePort(t)
	s := newSandbox(t, fmt.Sprintf(`version: 1
services:
  web:
    run: { shell: "echo line-one; echo token=abc; sleep 1; echo line-two; exec nc -lk %d" }
    readiness: { kind: tcp }
    ports: [{ port: %d, label: tcp }]
    urls:
      - { label: ui, url: "http://127.0.0.1:%d/ui" }
`, p, p, p))
	s.ok("manager ensure")
	s.ok("urls", "/ui", "(not running)")
	events, stopEvents := s.background("events --follow --json")
	eventually(t, func() bool { return strings.Contains(events.String(), `"snapshot"`) }, func() string { return "no snapshot: " + events.String() })
	s.ok("start web --wait")
	eventually(t, func() bool { return strings.Contains(events.String(), "service.lifecycle") }, func() string { return "no lifecycle event: " + events.String() })
	stopEvents()
	for _, line := range strings.Split(strings.TrimSpace(events.String()), "\n") {
		if !strings.HasPrefix(line, "{") {
			t.Fatalf("events line is not JSON: %q", line)
		}
	}

	s.waitState("web", "ready")
	// Ready means the port listens; the output may still be on its way into the log.
	eventually(t, func() bool { return strings.Contains(s.ok("logs web").stdout, "line-two") }, func() string { return "no line-two in logs" })
	s.ok("logs web", "line-one", "line-two")
	if r := s.ok("logs web --tail 1"); strings.Contains(r.stdout, "line-one") {
		t.Fatalf("tail 1: %s", r.stdout)
	}
	s.ok("logs web --json", `"data"`)
	follow, stopFollow := s.background("logs web --follow")
	eventually(t, func() bool { return strings.Contains(follow.String(), "line-two") }, func() string { return "follow: " + follow.String() })
	stopFollow()
	s.ok("logs --daemon --tail 20")
	s.ok("logs --daemon --json")

	r := s.ok("urls", "/ui")
	if strings.Contains(r.stdout, "(not running)") {
		t.Fatalf("urls of a running service: %s", r.stdout)
	}
	s.ok("urls web --json", `"running":true`)

	doc := s.json("restart web --wait --json")
	id := doc["operations"].([]any)[0].(map[string]any)["id"].(string)
	s.ok("operation get "+id, id)
	s.ok("operation watch " + id + " --json")
	if r := s.run("operation", "get", "nope"); r.code == 0 {
		t.Fatal("unknown operation found")
	}
	s.ok("manager stop --yes")
	s.ok("logs --daemon --tail 5") // readable with the daemon stopped
}

func TestReload(t *testing.T) {
	a, b := freePort(t), freePort(t)
	s := newSandbox(t, stack(a, b))
	s.ok("manager ensure")
	s.ok("start web --wait")
	s.waitState("web", "ready")
	web := s.pid("web")
	// web is removed, extra is added
	s.write("hearth.yaml", fmt.Sprintf("version: 1\nservices:\n  extra: { run: { shell: 'exec sleep 60' }, readiness: { kind: process } }\n  db: { run: { shell: 'exec nc -lk %d' }, readiness: { kind: tcp }, ports: [{ port: %d, label: tcp }] }\n", a, a))
	s.ok("manager reload")
	eventually(t, func() bool { return !alive(web) }, func() string { return "removed service still running" })
	rows := s.rows()
	if rows["web"] != nil && rows["web"]["actualState"] != "stopped" {
		t.Fatalf("web after reload: %v", rows["web"])
	}
	s.ok("start extra --wait")
}

func TestPortHeldByAnotherProcess(t *testing.T) {
	p := freePort(t)
	s := newSandbox(t, fmt.Sprintf("version: 1\nservices:\n  web: { run: { shell: 'exec nc -lk %d' }, readiness: { kind: tcp }, ports: [{ port: %d, label: tcp }] }\n", p, p))
	hold := func() int {
		// a different program on the port
		s.write("server.py", server)
		cmd := bystander(t, "python3", s.root+"/server.py", fmt.Sprint(p))
		eventually(t, func() bool { return listening(p) }, func() string { return "holder never listened" })
		return cmd.Process.Pid
	}
	holder := hold()
	s.fails(5, "start web --wait", "--kill-unowned")
	s.waitState("web", "externally-owned")
	s.run("stop", "web")
	if !alive(holder) {
		t.Fatal("stop killed a process hearth does not own")
	}
	s.run("restart", "web", "--wait")
	if !alive(holder) {
		t.Fatal("restart killed a process hearth does not own")
	}
	s.fails(6, "start web --kill-unowned --wait", "needs confirmation")
	if r := s.tty("[y/N]", "n", "start web --wait"); !strings.Contains(r.all, "Kill it and start?") || !alive(holder) {
		t.Fatalf("declined prompt: %s", r.all)
	}
	if r := s.tty("[y/N]", "y", "start web --wait"); r.code != 0 {
		t.Fatalf("accepted prompt: %d %s", r.code, r.all)
	}
	s.waitState("web", "ready")
	eventually(t, func() bool { return !alive(holder) || zombie(holder) }, func() string { return "holder still alive" })

	s.ok("stop web --wait")
	holder = hold()
	s.ok("start web --kill-unowned --yes --wait")
	s.waitState("web", "ready")
}

func TestStopOnAFailedService(t *testing.T) {
	p := freePort(t)
	s := newSandbox(t, fmt.Sprintf("version: 1\nservices:\n  web: { run: { shell: 'exit 3' }, readiness: { kind: tcp }, ports: [{ port: %d, label: tcp }], restart: { on: on-failure, delayMs: 1500 } }\n", p))
	s.run("start", "web", "--wait")
	s.waitState("web", "failed")

	// Stopping it takes back the wish to run it: the pending restart and a new
	// daemon both leave it stopped.
	s.ok("stop web --wait")
	s.waitState("web", "stopped")
	s.ok("manager restart")
	time.Sleep(2500 * time.Millisecond)
	if row := s.rows()["web"]; row["actualState"] != "stopped" {
		t.Fatalf("it came back: %v", row)
	}

	// Another program on the port is named and left alone.
	s.run("start", "web", "--wait")
	s.waitState("web", "failed")
	s.write("server.py", server)
	holder := bystander(t, "python3", s.root+"/server.py", fmt.Sprint(p)).Process.Pid
	eventually(t, func() bool { return listening(p) }, func() string { return "holder never listened" })
	s.ok("stop web --wait", fmt.Sprintf("web: Port %d is held by", p), "did not stop")
	s.waitState("web", "stopped")
	if !alive(holder) {
		t.Fatal("stop killed a process hearth does not own")
	}
}

func zombie(pid int) bool {
	out, _ := output("ps", "-o", "stat=", "-p", fmt.Sprint(pid))
	return strings.HasPrefix(strings.TrimSpace(out), "Z")
}

func TestStopLeavesOtherProjectsAndBystanders(t *testing.T) {
	config := "version: 1\nservices:\n  w: { run: { shell: 'sleep 300 & exec sleep 301' }, readiness: { kind: process } }\n"
	one, two := newSandbox(t, config), newSandbox(t, config)
	other := bystander(t, "sleep", "301")
	one.ok("start w --wait")
	two.ok("start w --wait")
	one.waitState("w", "running-unready")
	two.waitState("w", "running-unready")
	kept := two.pid("w")
	one.ok("restart w --wait")
	one.ok("manager restart")
	one.ok("stop w --wait")
	one.ok("manager stop --yes")
	if !alive(other.Process.Pid) || !alive(kept) {
		t.Fatalf("bystander %v, other project %v", alive(other.Process.Pid), alive(kept))
	}
}

func TestStateFileUpgradeAndCorruption(t *testing.T) {
	s := newSandbox(t, "version: 1\nservices:\n  w: { run: { shell: 'exec sleep 64' }, readiness: { kind: process } }\n")
	runtime := s.json("manager ensure --json")["runtimeDirectory"].(string)
	s.ok("start w --wait")
	s.waitState("w", "running-unready")
	pid := s.pid("w")
	s.ok("manager restart")
	stateFile := runtime + "/state.json"
	raw, err := os.ReadFile(stateFile)
	if err != nil {
		t.Fatal(err)
	}
	// a file written by the predecessor tool keys rows under units/unitId
	legacy := strings.ReplaceAll(strings.Replace(string(raw), `"services"`, `"units"`, 1), `"serviceId"`, `"unitId"`)
	s.ok("manager ensure")
	daemon := s.daemonPid()
	syscall.Kill(daemon, syscall.SIGKILL)
	eventually(t, func() bool { return !alive(daemon) }, func() string { return "daemon alive" })
	os.WriteFile(stateFile, []byte(legacy), 0o600)
	s.ok("manager ensure")
	s.waitState("w", "running-unready")
	if s.pid("w") != pid {
		t.Fatal("legacy state lost the running process")
	}
	s.ok("stop w --wait")

	daemon = s.daemonPid()
	syscall.Kill(daemon, syscall.SIGKILL)
	eventually(t, func() bool { return !alive(daemon) }, func() string { return "daemon alive" })
	os.WriteFile(stateFile, []byte("{not json"), 0o600)
	s.ok("manager ensure")
	s.ok("status")
	aside, _ := os.ReadDir(runtime)
	found := false
	for _, e := range aside {
		found = found || strings.HasPrefix(e.Name(), "state.json.")
	}
	if !found {
		t.Fatal("corrupt state file was not kept")
	}
	s.ok("manager stop --yes")
	s.ok("cleanup")
	s.fails(3, "manager status")
}
