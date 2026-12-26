//go:build uat

package uat

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

var commands = []string{"status", "events", "start", "stop", "restart", "logs", "urls", "operation",
	"doctor", "cleanup", "manager", "daemon", "smp", "shared", "update", "skill", "version", "schema", "workspaces"}

func TestHelpAndUsage(t *testing.T) {
	s := newSandbox(t, "")
	for _, line := range []string{"help", "--help", "-h"} {
		s.ok(line, "usage: hearth", "manager ensure", "shared list", "update")
	}
	s.exit(0, nil, "usage: hearth")
	for _, c := range commands {
		s.ok(c+" --help", "hearth")
	}
	s.ok("version", version)
	if doc := s.json("version --json"); doc["version"] != version || doc["name"] != "hearth" {
		t.Fatalf("version: %v", doc)
	}
	s.fails(2, "tui")
	s.fails(2, "frobnicate")
}

func TestSchemaCoversEveryCommand(t *testing.T) {
	s := newSandbox(t, "")
	var doc struct {
		Commands map[string]any `json:"commands"`
	}
	all := s.ok("schema --json").stdout
	if err := json.Unmarshal([]byte(all), &doc); err != nil || len(doc.Commands) == 0 {
		t.Fatalf("schema document: %v\n%s", err, all)
	}
	for path := range doc.Commands {
		s.json("schema --json " + path)
		s.ok("schema " + path)
	}
	for _, c := range commands {
		if c != "daemon" && c != "smp" && !strings.Contains(all, `"`+c) {
			t.Errorf("schema does not list %s", c)
		}
	}
	s.ok("schema")
	s.fails(2, "schema nothing-like-this")
}

func TestConfigErrors(t *testing.T) {
	s := newSandbox(t, "")
	s.fails(1, "status", "no config file found")
	s.write("hearth.config.ts", "export default {}")
	s.fails(1, "status", "no longer accepted")
	for name, c := range map[string]struct{ config, want string }{
		"yaml":      {"services: [", "failed to parse"},
		"removed":   {"version: 1\ngroups: {a: [x]}\nservices: {x: {run: {shell: 'true'}, readiness: {kind: process}}}\n", "group"},
		"readiness": {"version: 1\nservices: {x: {run: {shell: 'true'}}}\n", "readiness"},
		"all":       {"version: 1\nservices: {x: {group: all, run: {shell: 'true'}, readiness: {kind: process}}}\n", "all"},
	} {
		t.Log(name)
		s.write("hearth.yaml", c.config)
		s.fails(1, "status", c.want)
		r := s.fails(1, "status --json")
		var doc struct {
			Error struct {
				Exit    int
				Message string
			}
		}
		if err := json.Unmarshal([]byte(r.stdout), &doc); err != nil || doc.Error.Exit != 1 {
			t.Fatalf("%s: --json error: %q", name, r.stdout)
		}
	}
}

func TestDoctor(t *testing.T) {
	s := newSandbox(t, "version: 1\nservices: {x: {run: {shell: 'true'}, readiness: {kind: exit}}}\n")
	// Neither docker nor tailscale is on this PATH, and the project uses neither.
	for i, kv := range s.env {
		if strings.HasPrefix(kv, "PATH=") {
			s.env[i] = "PATH=" + toolsOnly(t)
		}
	}
	s.ok("doctor", "ok sh ")
	if doc := s.json("doctor --json"); doc["ok"] != true {
		t.Fatalf("doctor --json: %v", doc)
	}
}

// toolsOnly is a PATH folder with what hearth needs. A machine with docker in a
// folder hearth always adds still finds it there.
func toolsOnly(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	for _, name := range []string{"sh", "ps", "nc", "lsof", "env"} {
		path, err := exec.LookPath(name)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(path, filepath.Join(dir, name)); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func TestCommandUsageErrors(t *testing.T) {
	s := newSandbox(t, "version: 1\nservices: {x: {run: {shell: 'sleep 30'}, readiness: {kind: process}}}\n")
	for _, line := range []string{
		"start", "stop", "restart", "start a b", "stop x --kill-unowned", "status a b", "logs", "events",
		"events --follow", "operation", "operation get", "operation frob 1", "manager", "manager frob",
		"manager ensure --mask --reveal", "manager status --reveal", "manager status --yes",
		"cleanup extra", "urls a b", "status --bogus", "skill", "skill frob",
	} {
		s.fails(2, line)
	}
	for _, line := range []string{"start nope", "status nope", "logs nope", "stop nope"} {
		if r := s.run(strings.Fields(line)...); r.code == 0 {
			t.Errorf("%s succeeded", line)
		}
	}
	s.fails(3, "manager status")
	s.fails(3, "status", "hint:", "hearth start")
}

func TestWorkspacesList(t *testing.T) {
	s := newSandbox(t, "")
	file := filepath.Join(s.home, "workspaces.json")
	s.env = append(s.env, "HEARTH_WORKSPACE_FILE="+file)
	s.ok("workspaces list --json", `"workspaces"`)
	if _, err := os.Stat(file); err == nil {
		t.Fatal("listing created the file")
	}
	os.WriteFile(file, []byte(`[{"id":"1","path":"/tmp/demo","trusted":true,"addedAt":"2026-01-01T00:00:00Z"}]`), 0o600)
	s.run("workspaces", "list")
	s.run("workspaces", "list", "--json")
	s.fails(2, "workspaces")
}

func TestSkillInstallAndUpgrade(t *testing.T) {
	s := newSandbox(t, "")
	dest := filepath.Join(s.home, ".agents", "skills", "hearth")
	if r := s.run("skill", "check"); r.code == 0 {
		t.Fatal("check passed with nothing installed")
	}
	s.ok("skill install", "installed hearth skill")
	s.ok("skill check")
	// an older copy is reported and replaced
	os.WriteFile(filepath.Join(dest, "SKILL.md"), []byte("old"), 0o644)
	if r := s.run("skill", "check", "--json"); r.code == 0 {
		t.Fatal("check passed with a stale SKILL.md")
	}
	s.ok("skill install --dest " + filepath.Join(dest, "SKILL.md"))
	s.ok("skill check")
	info, err := os.Stat(filepath.Join(dest, "scripts", "status.sh"))
	if err != nil || info.Mode()&0o111 == 0 {
		t.Fatal("scripts are not executable")
	}
}

func TestUpdateRefusals(t *testing.T) {
	s := newSandbox(t, "")
	s.fails(2, "update --bogus")
	// This binary is not the ~/.local/bin/hearth symlink, so nothing is replaced.
	before, _ := os.Stat(bin)
	if r := s.run("update", "--check"); strings.Contains(r.all, "installed") {
		t.Fatalf("check installed something: %s", r.all)
	}
	after, _ := os.Stat(bin)
	if !after.ModTime().Equal(before.ModTime()) {
		t.Fatal("binary changed")
	}
}

func TestForegroundDaemons(t *testing.T) {
	s := newSandbox(t, "version: 1\nservices:\n  w: { run: { shell: 'exec sleep 65' }, readiness: { kind: process } }\n")
	first, stop := s.background("daemon --root " + s.root)
	eventually(t, func() bool { return s.run("manager", "status").code == 0 }, func() string { return "daemon: " + first.String() })
	s.fails(3, "daemon --root "+s.root, "already running")
	s.ok("start w --wait")
	pid := s.pid("w")
	stop() // SIGINT leaves services running
	s.fails(3, "manager status")
	if !alive(pid) {
		t.Fatal("interrupting the daemon stopped its service")
	}
	if out := s.ok("manager ensure", "is running at http://127.0.0.1:").all; strings.Contains(out, "{") || strings.Contains(out, "token") {
		t.Fatalf("manager ensure: %s", out)
	}
	s.waitState("w", "running-unready")
	if s.pid("w") != pid {
		t.Fatal("not adopted")
	}

	smp, stopSMP := s.background("smp")
	eventually(t, func() bool { return s.run("shared", "status").code == 0 }, func() string { return "smp: " + smp.String() })
	s.fails(3, "smp", "already running")
	stopSMP()
	s.fails(2, "smp extra")
}

// A follower whose reader went away ends, even if it never has anything to say.
func TestFollowersEndWhenNobodyReads(t *testing.T) {
	s := newSandbox(t, "version: 1\nservices:\n  w: { run: { shell: 'echo hi; exec sleep 66' }, readiness: { kind: process } }\n")
	s.ok("start w --wait")
	for _, line := range []string{"events --follow --json", "logs w --follow"} {
		read, write, err := os.Pipe()
		if err != nil {
			t.Fatal(err)
		}
		cmd := s.command(strings.Fields(line)...)
		cmd.Stdout = write
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		write.Close()
		read.Read(make([]byte, 16))
		s.record("$ hearth " + line + " | head -c 16\n")
		read.Close()
		done := make(chan struct{})
		go func() { cmd.Wait(); close(done) }()
		select {
		case <-done:
		case <-time.After(15 * time.Second):
			cmd.Process.Kill()
			t.Fatalf("%s outlived its reader", line)
		}
	}
}
