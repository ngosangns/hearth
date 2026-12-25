package env

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

// A .env value is what the service gets as its password or URL: a wrong parse
// is a wrong secret.
func TestDotenv(t *testing.T) {
	t.Setenv("HEARTH_TEST_OUTER", "outer")
	got := parseDotenv(`# comment
export A=1
B = two words # trailing comment
C='single $HOME ${A} # kept'
D="line\nnext \"q\" \\ end"
E=${A}-${HEARTH_TEST_OUTER}-${HEARTH_TEST_UNSET}
F="quoted" # comment
G='quoted' # comment
H="${A}${HEARTH_TEST_OUTER}"
I="pa\${A}ss"
J="has # hash" # and a comment
K=a#b
L=
M="unclosed
N="a"b"
`)
	for key, want := range map[string]string{
		"A": "1", "B": "two words", "C": "single $HOME ${A} # kept",
		"D": "line\nnext \"q\" \\ end", "E": "1-outer-",
		"F": "quoted", "G": "quoted", "H": "1outer", "I": "pa${A}ss", "J": "has # hash",
		"K": "a#b", "L": "", "M": `"unclosed`, "N": `a"b`,
	} {
		if got[key] != want {
			t.Errorf("%s = %q, want %q", key, got[key], want)
		}
	}
}

// Layers only add or replace: process, login shell, .env, then explicit values.
// A daemon's services must not inherit the markers of the session that started it.
func TestBaseEnvironmentLayers(t *testing.T) {
	dir := t.TempDir()
	shell := filepath.Join(dir, "shell")
	script := "#!/bin/sh\nHEARTH_T_SHELL=shell HEARTH_T_FILE=shell HEARTH_T_EXTRA=shell ORCA_HEARTH_T=1 exec /bin/sh -c \"$2\"\n"
	if err := os.WriteFile(shell, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, ".env"), []byte("HEARTH_T_FILE=file\nHEARTH_T_EXTRA=file\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HEARTH_T_PROCESS", "process")
	t.Setenv("ORCA_HEARTH_T", "1")
	got := ResolveBaseEnvironment(BaseEnvironmentOptions{Shell: shell, EnvFile: ".env", Root: dir, Extra: map[string]string{"HEARTH_T_EXTRA": "extra"}})
	for key, want := range map[string]string{
		"HEARTH_T_PROCESS": "process", "HEARTH_T_SHELL": "shell", "HEARTH_T_FILE": "file", "HEARTH_T_EXTRA": "extra", "ORCA_HEARTH_T": "",
	} {
		if got[key] != want {
			t.Errorf("%s = %q, want %q", key, got[key], want)
		}
	}
}

// A shell whose rc files hang must not hang the daemon, and the failure is not
// remembered.
func TestLoginShellTimeout(t *testing.T) {
	shell := filepath.Join(t.TempDir(), "slow")
	if err := os.WriteFile(shell, []byte("#!/bin/sh\nsleep 30 & wait\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	started := time.Now()
	if got := ResolveLoginShellEnv(shell, 300*time.Millisecond); len(got) != 0 {
		t.Fatalf("got %v", got)
	}
	if time.Since(started) > 5*time.Second {
		t.Fatalf("took %v", time.Since(started))
	}
	if _, cached := loginShellEnvCache.Load(shell); cached {
		t.Fatal("a failed probe was cached")
	}
}
