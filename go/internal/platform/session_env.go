package platform

import "strings"

// A detached daemon outlives the terminal or agent session that started it,
// so it must not carry that session's identity. Orca tags every process of an
// agent relay with ORCA_PROVIDER_TREE and, when the relay closes, kills each
// process still carrying it: a daemon that inherited the tag died with the
// agent (SIGTERM, "shutdown: signal") and its services soon after.
var sessionScopedEnvPrefixes = []string{"ORCA_"}

var sessionScopedEnvKeys = map[string]bool{
	"KIRO_SESSION_ID":      true,
	"KIRO_CHAT_LOG_FILE":   true,
	"TERM_SESSION_ID":      true,
	"ITERM_SESSION_ID":     true,
	"TMUX":                 true,
	"TMUX_PANE":            true,
	"__CFBundleIdentifier": true,
}

// IsSessionScopedEnv reports whether key names the session that spawned this
// process rather than the user's environment.
func IsSessionScopedEnv(key string) bool {
	if sessionScopedEnvKeys[key] {
		return true
	}
	for _, prefix := range sessionScopedEnvPrefixes {
		if strings.HasPrefix(key, prefix) {
			return true
		}
	}
	return false
}

// DetachedEnviron is environ (KEY=value entries) without session-scoped keys.
func DetachedEnviron(environ []string) []string {
	out := make([]string, 0, len(environ))
	for _, kv := range environ {
		key, _, _ := strings.Cut(kv, "=")
		if !IsSessionScopedEnv(key) {
			out = append(out, kv)
		}
	}
	return out
}
