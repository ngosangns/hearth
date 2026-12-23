package main

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

var builtBinary string

func buildHearth(t *testing.T) string {
	t.Helper()
	if builtBinary != "" {
		return builtBinary
	}
	dir, err := os.MkdirTemp("", "hearth-bin")
	if err != nil {
		t.Fatal(err)
	}
	bin := filepath.Join(dir, "hearth")
	if out, err := exec.Command("go", "build", "-o", bin, ".").CombinedOutput(); err != nil {
		t.Fatalf("build: %v\n%s", err, out)
	}
	builtBinary = bin
	return bin
}

func runHearth(t *testing.T, env []string, args ...string) (stdout, stderr string, code int) {
	t.Helper()
	cmd := exec.Command(buildHearth(t), args...)
	cmd.Dir = t.TempDir()
	cmd.Env = append([]string{"PATH=" + os.Getenv("PATH"), "HOME=" + t.TempDir()}, env...)
	var o, e bytes.Buffer
	cmd.Stdout, cmd.Stderr = &o, &e
	err := cmd.Run()
	if ee, ok := err.(*exec.ExitError); ok {
		code = ee.ExitCode()
	} else if err != nil {
		t.Fatal(err)
	}
	return o.String(), e.String(), code
}

func TestDefaultIsSilent(t *testing.T) {
	_, stderr, code := runHearth(t, nil, "version", "--json")
	if code != 0 || stderr != "" {
		t.Fatalf("code=%d stderr=%q", code, stderr)
	}
}

func TestDebugGoesToStderrAndStdoutJSONStaysClean(t *testing.T) {
	for _, tc := range []struct {
		name string
		env  []string
		args []string
	}{
		{"flag", nil, []string{"--debug", "version", "--json"}},
		{"flag after command", nil, []string{"version", "--json", "--debug"}},
		{"HEARTH_LOG", []string{"HEARTH_LOG=debug"}, []string{"version", "--json"}},
		{"HEARTH_DEBUG", []string{"HEARTH_DEBUG=1"}, []string{"version", "--json"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			stdout, stderr, code := runHearth(t, tc.env, tc.args...)
			if code != 0 {
				t.Fatalf("code %d: %s", code, stderr)
			}
			var v map[string]any
			if err := json.Unmarshal([]byte(stdout), &v); err != nil {
				t.Fatalf("stdout is not clean JSON: %v\n%q", err, stdout)
			}
			if !strings.Contains(stderr, "level=DEBUG") || !strings.Contains(stderr, "hearth exit") {
				t.Fatalf("no debug on stderr: %q", stderr)
			}
			if strings.Contains(stdout, "level=") {
				t.Fatalf("log leaked into stdout: %q", stdout)
			}
		})
	}
}

func TestLogFileAndBadLevel(t *testing.T) {
	file := filepath.Join(t.TempDir(), "h.log")
	_, stderr, code := runHearth(t, nil, "--log-level", "debug", "--log-file", file, "version")
	if code != 0 {
		t.Fatalf("code %d %s", code, stderr)
	}
	data, err := os.ReadFile(file)
	if err != nil || !strings.Contains(string(data), "hearth start") {
		t.Fatalf("log file not written: %q %v", data, err)
	}
	_, stderr, code = runHearth(t, nil, "--log-level", "loud", "version")
	if code != 2 || !strings.Contains(stderr, "unknown level") {
		t.Fatalf("code=%d stderr=%q", code, stderr)
	}
}
