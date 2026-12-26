package updater

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// The publish workflow's version step, run against a local repository: a run
// that failed after writing VERSION can be started again with the same version.
func TestPublishCanBeRunAgain(t *testing.T) {
	workflow, err := os.ReadFile("../../../.github/workflows/publish.yml")
	if err != nil {
		t.Fatal(err)
	}
	_, rest, ok := strings.Cut(string(workflow), "        run: |\n")
	if !ok {
		t.Fatal("no run step")
	}
	var script []string
	for _, line := range strings.Split(rest, "\n") {
		if line != "" && !strings.HasPrefix(line, "          ") {
			break
		}
		script = append(script, strings.TrimPrefix(line, "          "))
	}
	body := strings.ReplaceAll(strings.Join(script, "\n"), "${{ github.ref_name }}", "main")

	dir := t.TempDir()
	work := filepath.Join(dir, "work")
	run := func(wd string, env []string, name string, args ...string) (string, error) {
		cmd := exec.Command(name, args...)
		cmd.Dir = wd
		cmd.Env = append(os.Environ(), append([]string{"GIT_CONFIG_GLOBAL=/dev/null",
			"GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@example.com",
			"GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@example.com"}, env...)...)
		out, err := cmd.CombinedOutput()
		return string(out), err
	}
	git := func(wd string, args ...string) {
		if out, err := run(wd, nil, "git", args...); err != nil {
			t.Fatalf("git %v: %s", args, out)
		}
	}
	git(dir, "init", "-q", "--bare", "-b", "main", "origin.git")
	git(dir, "clone", "-q", "origin.git", "work")
	if err := os.WriteFile(filepath.Join(work, "VERSION"), []byte("1.0.0\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	git(work, "add", "VERSION")
	git(work, "commit", "-qm", "start")
	git(work, "push", "-q", "origin", "HEAD:main")
	publish := func(version string) (string, error) {
		return run(work, []string{"VERSION=" + version, "GITHUB_OUTPUT=" + filepath.Join(dir, "out")}, "bash", "-c", body)
	}
	for _, again := range []string{"first run", "second run"} {
		if out, err := publish("1.1.0"); err != nil {
			t.Fatalf("%s: %s", again, out)
		}
	}
	if out, err := publish("1.0.9"); err == nil {
		t.Fatalf("an older version was accepted: %s", out)
	}
}
