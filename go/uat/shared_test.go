//go:build uat

package uat

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ngosangns/hearth/go/internal/shared"
)

const recipe = `{"version":1,"services":{"echo":{"versions":{"1.0.0":{
  "artifacts":{"%[1]s":{"script":"pack.sh","scriptArgs":["echo"],"sha256":"%[2]s"}},
  "run":{"shell":"exec nc -lk {port}","exec":true},
  "readiness":{"kind":"tcp"},
  "provision":[{"argv":["/bin/sh","-c","echo \"$@\" >> \"$0\"","{dataDir}/provisioned","{projectDb}"]}],
  "connection":{"url":"echo://127.0.0.1:{port}/{projectDb}","env":{"ECHO_URL":"{url}","ECHO_PASSWORD":"s3cret-value"}}
}}}}}`

const packScript = `set -e
dest="${@: -1}"
work="$(mktemp -d)"
mkdir "$work/bin"
echo ok > "$work/bin/marker"
tar -czf "$dest" -C "$work" .
rm -rf "$work"
`

// sharedSandbox points smp at a local one-recipe catalog.
func sharedSandbox(t *testing.T, config string) *sandbox {
	s := newSandbox(t, config)
	dir := filepath.Join(s.home, "catalog")
	os.MkdirAll(dir, 0o755)
	os.WriteFile(filepath.Join(dir, "catalog.json"), []byte(fmt.Sprintf(recipe, shared.SharedArtifactPlatform, strings.Repeat("0", 64))), 0o644)
	os.WriteFile(filepath.Join(dir, "pack.sh"), []byte(packScript), 0o755)
	s.env = append(s.env, "HEARTH_SHARED_CATALOG="+filepath.Join(dir, "catalog.json"))
	return s
}

// A machine with no catalog gets the shipped one; what the user removes stays
// removed.
func TestSharedStarterCatalog(t *testing.T) {
	s := newSandbox(t, "")
	s.ok("shared list", "redis", "nginx")
	s.ok("shared catalog validate")
	script := filepath.Join(s.home, ".hearth", "shared", "scripts", "catalog", "pack.sh")
	if _, err := os.Stat(script); err != nil {
		t.Fatal(err)
	}
	os.Remove(script)
	s.ok("shared catalog remove redis@8.2.10 --yes")
	if out := s.ok("shared list", "nginx").all; strings.Contains(out, "redis") {
		t.Fatalf("removed recipe came back: %s", out)
	}
	if _, err := os.Stat(script); err != nil {
		t.Fatalf("missing script was not restored: %v", err)
	}
}

func TestSharedCommands(t *testing.T) {
	s := sharedSandbox(t, "")
	s.ok("shared --help")
	s.ok("shared list", "echo", "1.0.0")
	s.ok("shared list --json", "echo")
	s.ok("shared installed")
	s.fails(3, "shared stop echo@1.0.0")
	s.ok("shared detach echo@1.0.0") // nothing to detach from
	s.fails(1, "shared probe echo@1.0.0")
	for _, line := range []string{"shared", "shared frob", "shared attach", "shared attach echo", "shared connection", "shared install"} {
		s.fails(2, line)
	}

	masked := s.json("shared ensure --json")
	if masked["token"] == s.json("shared ensure --json --reveal")["token"] {
		t.Fatal("smp token not masked")
	}
	s.ok("shared install echo@1.0.0", "installed echo@1.0.0")
	s.ok("shared installed", "echo@1.0.0", "0 project(s)")
	s.fails(5, "shared install nope@1.0.0", "nope")

	r := s.ok("shared attach echo@1.0.0", "echo://127.0.0.1:")
	if strings.Contains(r.all, "s3cret-value") {
		t.Fatal("attach printed a secret")
	}
	// provisioning runs once per attachment; detaching lets new args reach it
	s.ok("shared detach echo@1.0.0")
	s.ok("shared attach echo@1.0.0 --conf-dir /tmp/x")
	s.ok("shared probe echo@1.0.0")
	s.ok("shared status", "echo@1.0.0", "ready")
	for _, line := range []string{"shared status --json", "shared installed --json", "shared connection echo@1.0.0 --json"} {
		if out := s.ok(line).all; strings.Contains(out, "s3cret-value") {
			t.Fatalf("%s leaked a secret", line)
		}
	}
	s.ok("shared connection echo@1.0.0 --json --reveal", "s3cret-value")
	var markers []string
	filepath.WalkDir(filepath.Join(s.home, ".hearth", "shared"), func(path string, d fs.DirEntry, err error) error {
		if err == nil && d.Name() == "provisioned" {
			markers = append(markers, path)
		}
		return nil
	})
	if len(markers) != 1 {
		t.Fatalf("provision markers: %v", markers)
	}
	if raw, _ := os.ReadFile(markers[0]); !strings.Contains(string(raw), "--conf-dir /tmp/x") {
		t.Fatalf("attach args did not reach provision: %s", raw)
	}

	s.fails(6, "shared remove echo@1.0.0", "needs confirmation")
	s.fails(6, "shared detach echo@1.0.0 --stop-if-unused", "needs confirmation")
	s.fails(5, "shared remove echo@1.0.0 --yes", "force")
	s.ok("shared stop echo@1.0.0")
	s.fails(1, "shared probe echo@1.0.0")
	s.ok("shared start echo@1.0.0")
	s.ok("shared probe echo@1.0.0")
	s.ok("shared detach echo@1.0.0 --stop-if-unused --yes", "stopped it")
	s.ok("shared remove echo@1.0.0 --yes", "removed")
	if out := s.ok("shared installed").all; strings.Contains(out, "echo@1.0.0") {
		t.Fatal("removed instance still listed")
	}
}

func TestSharedServiceInProjects(t *testing.T) {
	const config = "version: 1\nshared:\n  echo: \"1.0.0\"\n"
	s := sharedSandbox(t, config)
	other := filepath.Join(filepath.Dir(s.root), "other")
	os.MkdirAll(other, 0o755)
	os.WriteFile(filepath.Join(other, "hearth.yaml"), []byte(config), 0o644)

	s.ok("start echo --wait")
	s.waitState("echo", "ready")
	s.exit(0, []string{"--root", other, "start", "echo", "--wait"})
	s.ok("shared installed", "2 project(s)")
	s.ok("manager restart")
	s.waitState("echo", "ready")
	s.ok("stop echo --wait")
	s.ok("shared installed", "1 project(s)")
	s.ok("shared status", "ready") // the other project still uses it
	s.ok("start echo --wait")
	s.ok("manager stop --yes")
	s.ok("shared status", "ready")
	s.exit(0, []string{"--root", other, "manager", "stop", "--yes"})
	eventually(t, func() bool { return !strings.Contains(s.ok("shared status").all, "ready") },
		func() string { return "instance still up after every project stopped" })
}
