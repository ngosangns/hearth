//go:build uat

package uat

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

// A project whose folder and service names are Vietnamese behaves like any other.
func TestVietnameseProjectAndServiceNames(t *testing.T) {
	s := newSandbox(t, "")
	s.root = filepath.Join(s.root, "Dự án học tiếng Việt")
	if err := os.MkdirAll(s.root, 0o755); err != nil {
		t.Fatal(err)
	}
	s.write("hearth.yaml", `version: 1
services:
  máy-chủ:
    group: "Đồng-bộ"
    run: { shell: "echo đã khởi động máy chủ; exec sleep 600" }
    readiness: { kind: process }
  "thông báo":
    run: { shell: "echo gửi thông báo; exec sleep 600" }
    readiness: { kind: process }
`)
	s.ok("start máy-chủ --wait", "succeeded")
	s.exit(0, []string{"start", "thông báo", "--wait"}, "succeeded")
	s.ok("status", "máy-chủ", "thông báo")
	s.ok("status Đồng-bộ", "máy-chủ")
	eventually(t, func() bool { return strings.Contains(s.run("logs", "máy-chủ").stdout, "đã khởi động") },
		func() string { return "no log for máy-chủ:\n" + s.run("logs", "máy-chủ").all })
	s.exit(0, []string{"logs", "thông báo"}, "gửi thông báo")
	s.ok("logs máy-chủ --json", `"serviceId":"máy-chủ"`)
	follow, stop := s.background("logs máy-chủ --follow")
	eventually(t, func() bool { return strings.Contains(follow.String(), "đã khởi động") },
		func() string { return "follow: " + follow.String() })
	stop()
	s.ok("stop Đồng-bộ --wait", "succeeded")
	s.waitState("máy-chủ", "stopped")
	s.ok("manager stop --yes", "stopped the hearth manager")
}

// Two terminals driving one project at once never run a service twice and
// leave nothing behind.
func TestTwoTerminalsOneService(t *testing.T) {
	mark := fmt.Sprintf("uat-two-terminals-%d", os.Getpid())
	s := newSandbox(t, fmt.Sprintf(`version: 1
services:
  web:
    run: { shell: "exec sh -c 'while :; do sleep 1; done' %s" }
    readiness: { kind: process }
`, mark))
	together := func(lines ...string) []result {
		results := make([]result, len(lines))
		var wg sync.WaitGroup
		for i, line := range lines {
			wg.Add(1)
			go func() {
				defer wg.Done()
				results[i] = s.run(strings.Fields(line)...)
			}()
		}
		wg.Wait()
		return results
	}
	for _, r := range together("start web --wait", "start web --wait", "start web --wait", "start web --wait") {
		if r.code != 0 {
			t.Fatalf("concurrent start: exit %d\n%s", r.code, r.all)
		}
	}
	if n := marked(mark); n != 1 {
		t.Fatalf("after four starts %d processes run, want 1", n)
	}
	together("restart web --wait", "stop web --wait", "restart web --wait")
	want := 0
	if s.state("web") != "stopped" {
		want = 1
	}
	if n := marked(mark); n != want {
		t.Fatalf("status says %s but %d processes run", s.state("web"), n)
	}
	s.ok("manager stop --yes")
	eventually(t, func() bool { return marked(mark) == 0 }, func() string { return "a service outlived manager stop" })
}

// marked counts processes whose last argument is mark.
func marked(mark string) int {
	out, _ := exec.Command("ps", "-axo", "command=").Output()
	n := 0
	for _, line := range strings.Split(string(out), "\n") {
		if strings.HasSuffix(line, " "+mark) && !strings.Contains(line, "sh -lc") {
			n++
		}
	}
	return n
}

func decode(t *testing.T, text string) map[string]any {
	t.Helper()
	var doc map[string]any
	if err := json.Unmarshal([]byte(text), &doc); err != nil {
		t.Fatalf("not one JSON object: %v\n%s", err, text)
	}
	return doc
}

// doctor says where each tool is, not which shell looked for it.
func TestDoctorSaysWhereToolsAre(t *testing.T) {
	s := newSandbox(t, "version: 1\nservices:\n  web:\n    run: { shell: \"sleep 60\" }\n    readiness: { kind: process }\n")
	checks, _ := decode(t, s.run("doctor", "--json").stdout)["checks"].([]any)
	for _, item := range checks {
		check := item.(map[string]any)
		name, detail := check["name"].(string), check["detail"].(string)
		if name == "platform" {
			continue
		}
		if check["ok"] == true && !strings.HasSuffix(detail, "/"+name) || check["ok"] == false && detail != "not found on PATH" {
			t.Fatalf("doctor %s ok=%v detail=%q", name, check["ok"], detail)
		}
	}
	if r := s.run("doctor"); !strings.Contains(r.all, "sh /") {
		t.Fatalf("doctor: %s", r.all)
	}
}
