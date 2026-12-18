package hlog

import (
	"bytes"
	"context"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func env(m map[string]string) func(string) string {
	return func(k string) string { return m[k] }
}

func TestResolveLevelPrecedence(t *testing.T) {
	cases := []struct {
		name  string
		argv  []string
		env   map[string]string
		level slog.Level
		rest  string
	}{
		{"default", []string{"status"}, nil, LevelOff, "status"},
		{"debug flag", []string{"--debug", "status"}, nil, LevelDebug, "status"},
		{"flag anywhere", []string{"status", "--json", "--trace"}, nil, LevelTrace, "status --json"},
		{"verbose is info", []string{"--verbose"}, nil, LevelInfo, ""},
		{"log-level value", []string{"--log-level", "warn", "x"}, nil, LevelWarn, "x"},
		{"log-level equals", []string{"--log-level=ERROR"}, nil, LevelError, ""},
		{"HEARTH_LOG", []string{"x"}, map[string]string{"HEARTH_LOG": "info"}, LevelInfo, "x"},
		{"HEARTH_DEBUG", nil, map[string]string{"HEARTH_DEBUG": "1"}, LevelDebug, ""},
		{"HEARTH_DEBUG=0 is off", nil, map[string]string{"HEARTH_DEBUG": "0"}, LevelOff, ""},
		{"HEARTH_LOG beats HEARTH_DEBUG", nil, map[string]string{"HEARTH_LOG": "warn", "HEARTH_DEBUG": "1"}, LevelWarn, ""},
		{"flag beats env", []string{"--log-level", "error"}, map[string]string{"HEARTH_LOG": "trace"}, LevelError, ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			s, rest, err := Resolve(c.argv, env(c.env), LevelOff)
			if err != nil {
				t.Fatal(err)
			}
			if s.Level != c.level {
				t.Fatalf("level = %v, want %v", s.Level, c.level)
			}
			if got := strings.Join(rest, " "); got != c.rest {
				t.Fatalf("rest = %q, want %q", got, c.rest)
			}
		})
	}
}

func TestResolveErrorsAndFile(t *testing.T) {
	for _, argv := range [][]string{{"--log-level"}, {"--log-level", "loud"}, {"--log-file"}} {
		if _, _, err := Resolve(argv, env(nil), LevelOff); err == nil {
			t.Fatalf("%v: want error", argv)
		}
	}
	if _, _, err := Resolve(nil, env(map[string]string{"HEARTH_LOG": "loud"}), LevelOff); err == nil {
		t.Fatal("bad HEARTH_LOG must error")
	}
	s, _, _ := Resolve([]string{"--log-file", "/tmp/x.log"}, env(map[string]string{"HEARTH_LOG_FILE": "/tmp/y.log"}), LevelOff)
	if s.File != "/tmp/x.log" {
		t.Fatalf("file = %q", s.File)
	}
}

func TestLoggerLevelFilteringAndOff(t *testing.T) {
	var buf bytes.Buffer
	l := NewLogger(&buf, LevelInfo)
	l.Debug("hidden")
	l.Info("shown")
	l.Error("boom")
	out := buf.String()
	if strings.Contains(out, "hidden") || !strings.Contains(out, "level=INFO") || !strings.Contains(out, "level=ERROR") {
		t.Fatalf("unexpected output:\n%s", out)
	}
	buf.Reset()
	NewLogger(&buf, LevelOff).Error("nope")
	if buf.Len() != 0 {
		t.Fatalf("off logged: %q", buf.String())
	}
	buf.Reset()
	NewLogger(&buf, LevelTrace).Log(context.Background(), LevelTrace, "t")
	if !strings.Contains(buf.String(), "level=TRACE") {
		t.Fatalf("trace: %q", buf.String())
	}
}

func TestLoggerMasksSecrets(t *testing.T) {
	var buf bytes.Buffer
	l := NewLogger(&buf, LevelDebug)
	l.Debug("calling Authorization: Bearer abc123def456 now",
		"token", "supersecret",
		"Authorization", "Bearer zzz",
		"url", "postgres://u:hunter2@db:5432/x",
		"cmd", "run --api-key=KEY123 DB_PASSWORD=pw1 ok",
		"err", os.ErrPermission,
		"safe", "hello")
	l.Error("failed", "err", errString("dial https://u:pw9@h/ with TOKEN=t0k3n"))
	out := buf.String()
	for _, leak := range []string{"abc123def456", "supersecret", "zzz", "hunter2", "KEY123", "pw1", "pw9", "t0k3n"} {
		if strings.Contains(out, leak) {
			t.Fatalf("leaked %q:\n%s", leak, out)
		}
	}
	for _, keep := range []string{"safe=hello", "u:", "@db:5432", "permission denied"} {
		if !strings.Contains(out, keep) {
			t.Fatalf("lost %q:\n%s", keep, out)
		}
	}
}

type errString string

func (e errString) Error() string { return string(e) }

func TestSetupWritesStderrOnlyAndFile(t *testing.T) {
	old := slog.Default()
	defer slog.SetDefault(old)
	file := filepath.Join(t.TempDir(), "sub", "h.log")
	var stderr bytes.Buffer
	Setup(Settings{Level: LevelDebug, File: file}, &stderr)
	slog.Debug("hello", "k", "v")
	if !strings.Contains(stderr.String(), "hello") {
		t.Fatalf("stderr: %q", stderr.String())
	}
	data, err := os.ReadFile(file)
	if err != nil || !strings.Contains(string(data), "hello") {
		t.Fatalf("file: %q %v", data, err)
	}
	if info, _ := os.Stat(file); info.Mode().Perm() != 0o600 {
		t.Fatalf("mode %v", info.Mode())
	}
	stderr.Reset()
	Setup(Settings{Level: LevelOff}, &stderr)
	slog.Error("silent")
	if stderr.Len() != 0 {
		t.Fatalf("off wrote %q", stderr.String())
	}
}

func TestRotatingFileRotatesOnce(t *testing.T) {
	path := filepath.Join(t.TempDir(), "d.log")
	r := &RotatingFile{Path: path, MaxBytes: 100}
	for i := 0; i < 20; i++ {
		_, _ = r.Write([]byte(strings.Repeat("x", 40) + "\n"))
	}
	if _, err := os.Stat(path + ".1"); err != nil {
		t.Fatalf("no rotated copy: %v", err)
	}
	if _, err := os.Stat(path + ".2"); err == nil {
		t.Fatal("kept more than one rotated copy")
	}
	if info, _ := os.Stat(path); info.Size() > 200 {
		t.Fatalf("file not bounded: %d", info.Size())
	}
}

func TestSetupDaemonDefaultsToInfo(t *testing.T) {
	old := slog.Default()
	defer slog.SetDefault(old)
	path := filepath.Join(t.TempDir(), "daemon.log")
	SetupDaemon(path, env(nil))
	slog.Debug("dbg")
	slog.Info("inf")
	data, _ := os.ReadFile(path)
	if strings.Contains(string(data), "dbg") || !strings.Contains(string(data), "inf") {
		t.Fatalf("got %q", data)
	}
	SetupDaemon(path, env(map[string]string{"HEARTH_LOG": "debug"}))
	slog.Debug("dbg2")
	data, _ = os.ReadFile(path)
	if !strings.Contains(string(data), "dbg2") {
		t.Fatalf("debug not honored: %q", data)
	}
}
