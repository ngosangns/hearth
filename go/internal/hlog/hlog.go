// Package hlog is hearth's diagnostic log: a thin layer over log/slog.
//
// Diagnostics never touch stdout, which carries command output and --json.
// A CLI process writes them to stderr (and optionally a file) and is silent
// unless a level is asked for; a daemon writes them to its rotating
// daemon.log. Every message and attribute passes through redact first.
//
// The level comes from, in order of precedence: --log-level / --debug /
// --verbose, HEARTH_LOG, HEARTH_DEBUG. The file comes from --log-file or
// HEARTH_LOG_FILE.
package hlog

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/ngosangns/hearth/go/internal/redact"
)

const (
	LevelTrace slog.Level = -8
	LevelDebug            = slog.LevelDebug
	LevelInfo             = slog.LevelInfo
	LevelWarn             = slog.LevelWarn
	LevelError            = slog.LevelError
	// LevelOff silences everything.
	LevelOff slog.Level = 12
)

// Trace logs at LevelTrace on the default logger.
func Trace(msg string, args ...any) {
	slog.Default().Log(context.Background(), LevelTrace, msg, args...)
}

// ParseLevel accepts error, warn, info, debug, trace, off (any case).
func ParseLevel(s string) (slog.Level, bool) {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "error":
		return LevelError, true
	case "warn", "warning":
		return LevelWarn, true
	case "info":
		return LevelInfo, true
	case "debug":
		return LevelDebug, true
	case "trace":
		return LevelTrace, true
	case "off", "none":
		return LevelOff, true
	}
	return 0, false
}

// Settings is the resolved logging configuration.
type Settings struct {
	Level slog.Level
	// Explicit is true when a flag or variable chose the level.
	Explicit bool
	File     string
}

// Resolve strips the global logging flags (--debug, --verbose, --trace,
// --log-level X, --log-file X, and their =value forms) from argv and combines
// them with the environment. It returns the remaining arguments.
func Resolve(argv []string, getenv func(string) string, defaultLevel slog.Level) (Settings, []string, error) {
	s := Settings{Level: defaultLevel}
	if v := strings.TrimSpace(getenv("HEARTH_DEBUG")); v != "" && truthy(v) {
		s.Level, s.Explicit = LevelDebug, true
	}
	if v := strings.TrimSpace(getenv("HEARTH_LOG")); v != "" {
		level, ok := ParseLevel(v)
		if !ok {
			return s, argv, fmt.Errorf("HEARTH_LOG: unknown level %q (error, warn, info, debug, trace, off)", v)
		}
		s.Level, s.Explicit = level, true
	}
	s.File = getenv("HEARTH_LOG_FILE")

	rest := make([]string, 0, len(argv))
	for i := 0; i < len(argv); i++ {
		arg := argv[i]
		value := func(name string) (string, error) {
			if v, ok := strings.CutPrefix(arg, name+"="); ok {
				return v, nil
			}
			if i+1 >= len(argv) {
				return "", fmt.Errorf("%s requires a value", name)
			}
			i++
			return argv[i], nil
		}
		switch {
		case arg == "--debug":
			s.Level, s.Explicit = LevelDebug, true
		case arg == "--trace":
			s.Level, s.Explicit = LevelTrace, true
		case arg == "--verbose":
			s.Level, s.Explicit = LevelInfo, true
		case arg == "--log-level" || strings.HasPrefix(arg, "--log-level="):
			v, err := value("--log-level")
			if err != nil {
				return s, argv, err
			}
			level, ok := ParseLevel(v)
			if !ok {
				return s, argv, fmt.Errorf("--log-level: unknown level %q (error, warn, info, debug, trace, off)", v)
			}
			s.Level, s.Explicit = level, true
		case arg == "--log-file" || strings.HasPrefix(arg, "--log-file="):
			v, err := value("--log-file")
			if err != nil {
				return s, argv, err
			}
			s.File = v
		default:
			rest = append(rest, arg)
		}
	}
	return s, rest, nil
}

func truthy(v string) bool {
	switch strings.ToLower(v) {
	case "0", "false", "no", "off":
		return false
	}
	return true
}

// Export puts the settings in the environment so a spawned daemon, which
// inherits it, logs at the same level.
func (s Settings) Export() {
	if s.Explicit {
		_ = os.Setenv("HEARTH_LOG", levelName(s.Level))
	}
	if s.File != "" {
		_ = os.Setenv("HEARTH_LOG_FILE", s.File)
	}
}

func levelName(l slog.Level) string {
	switch {
	case l <= LevelTrace:
		return "trace"
	case l <= LevelDebug:
		return "debug"
	case l <= LevelInfo:
		return "info"
	case l <= LevelWarn:
		return "warn"
	case l <= LevelError:
		return "error"
	}
	return "off"
}

// NewLogger builds a redacting logger. At LevelOff it discards everything.
func NewLogger(w io.Writer, level slog.Level) *slog.Logger {
	if level >= LevelOff {
		return slog.New(slog.NewTextHandler(io.Discard, &slog.HandlerOptions{Level: LevelOff}))
	}
	return slog.New(slog.NewTextHandler(w, &slog.HandlerOptions{
		Level:       level,
		ReplaceAttr: replaceAttr,
	}))
}

func replaceAttr(_ []string, a slog.Attr) slog.Attr {
	if a.Key == slog.LevelKey {
		if l, ok := a.Value.Any().(slog.Level); ok {
			a.Value = slog.StringValue(strings.ToUpper(levelName(l)))
		}
		return a
	}
	if a.Key == slog.TimeKey {
		return a
	}
	if a.Key != slog.MessageKey && redact.IsSecretKey(a.Key) || strings.EqualFold(a.Key, "authorization") {
		a.Value = slog.StringValue(redact.Mask)
		return a
	}
	switch a.Value.Kind() {
	case slog.KindString:
		a.Value = slog.StringValue(redact.Text(a.Value.String()))
	case slog.KindAny:
		if err, ok := a.Value.Any().(error); ok {
			a.Value = slog.StringValue(redact.Text(err.Error()))
		} else if s, ok := a.Value.Any().(fmt.Stringer); ok {
			a.Value = slog.StringValue(redact.Text(s.String()))
		}
	}
	return a
}

// Setup installs the process logger. Diagnostics go to stderr (only when a
// level is set) and to settings.File when given.
func Setup(s Settings, stderr io.Writer) *slog.Logger {
	var w io.Writer = stderr
	if s.File != "" {
		w = io.MultiWriter(stderr, &RotatingFile{Path: s.File})
	}
	logger := NewLogger(w, s.Level)
	slog.SetDefault(logger)
	return logger
}

// SetupDaemon installs the daemon logger on the rotating file at path. The
// level defaults to info; HEARTH_LOG / HEARTH_DEBUG (inherited from the
// spawner) override it.
func SetupDaemon(path string, getenv func(string) string) *slog.Logger {
	s, _, _ := Resolve(nil, getenv, LevelInfo)
	logger := NewLogger(&RotatingFile{Path: path}, s.Level)
	slog.SetDefault(logger)
	return logger
}

// DefaultMaxBytes is the size at which a RotatingFile moves to Path+".1".
const DefaultMaxBytes = 512 * 1024

// RotatingFile appends to Path, keeping one rotated copy at Path+".1". The
// file is mode 0600. Failures are dropped: logging must never break the
// command.
type RotatingFile struct {
	Path     string
	MaxBytes int64
	mu       sync.Mutex
}

func (r *RotatingFile) Write(p []byte) (int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	max := r.MaxBytes
	if max <= 0 {
		max = DefaultMaxBytes
	}
	if err := os.MkdirAll(filepath.Dir(r.Path), 0o755); err != nil {
		return len(p), nil
	}
	if info, err := os.Stat(r.Path); err == nil && info.Size() > max {
		_ = os.Remove(r.Path + ".1")
		if err := os.Rename(r.Path, r.Path+".1"); err != nil {
			return len(p), nil
		}
	}
	f, err := os.OpenFile(r.Path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return len(p), nil
	}
	defer f.Close()
	_ = f.Chmod(0o600)
	_, _ = f.Write(p)
	return len(p), nil
}
