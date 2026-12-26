// Package doctor ports rust/crates/hearth-core/src/doctor.rs: a thin generic
// engine (tcp probe / command-exec probe / path-exists probe) driving a
// caller-supplied check list. Nothing project-specific belongs here.
package doctor

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/ngosangns/hearth/go/internal/catalog"
	"github.com/ngosangns/hearth/go/internal/env"
	"github.com/ngosangns/hearth/go/internal/platform"
)

type DoctorCheckResult struct {
	Name string `json:"name"`
	OK   bool   `json:"ok"`
	// Required is false for a tool this project does not use: it is reported
	// and does not fail the run.
	Required bool   `json:"required"`
	Detail   string `json:"detail"`
}

type DoctorReport struct {
	OK                 bool                `json:"ok"`
	Checks             []DoctorCheckResult `json:"checks"`
	UnresolvedProfiles []string            `json:"unresolvedProfiles"`
}

type CommandResult struct {
	OK     bool   `json:"ok"`
	Output string `json:"output"`
}

// DoctorAdapter is the seam every doctor probe goes through.
type DoctorAdapter interface {
	Command(command string, args []string) CommandResult
	Path(path string) bool
	Port(port uint16) bool
}

// PlatformAdapter is the optional platform override. An adapter that does not
// implement it reports the current platform — the Rust trait's provided
// `platform()` method.
type PlatformAdapter interface {
	Platform() string
}

type DefaultDoctorAdapter struct{}

func (DefaultDoctorAdapter) Command(command string, args []string) CommandResult {
	// `command -v`-style checks must see the daemon's own PATH — the caller's
	// bare launchd PATH lacks the tool dirs env.WithKnownToolDirectories
	// appends. Rust searches the *child's* PATH for the program too, so resolve
	// against the augmented PATH rather than the parent's.
	path := env.WithKnownToolDirectories(os.Getenv("PATH"), os.Getenv("HOME"))
	resolved, err := lookPathIn(command, path)
	if err != nil {
		return CommandResult{OK: false, Output: ""}
	}
	cmd := exec.Command(resolved, args...)
	cmd.Env = envWithPath(path)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	runErr := cmd.Run()
	output := strings.TrimSpace(
		strings.ToValidUTF8(stdout.String(), "\uFFFD") + "\n" +
			strings.ToValidUTF8(stderr.String(), "\uFFFD"))
	return CommandResult{OK: runErr == nil, Output: output}
}

func (DefaultDoctorAdapter) Path(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

func (DefaultDoctorAdapter) Port(port uint16) bool { return platform.TCPPortOpen(port) }

// lookPathIn resolves name against path, mirroring exec.LookPath but using the
// child's PATH (Rust searches the child's environment for the program). A name
// containing a path separator is used as-is.
func lookPathIn(name, path string) (string, error) {
	if strings.ContainsRune(name, filepath.Separator) {
		return name, nil
	}
	for _, dir := range filepath.SplitList(path) {
		if dir == "" {
			dir = "."
		}
		candidate := filepath.Join(dir, name)
		info, err := os.Stat(candidate)
		if err != nil || info.IsDir() {
			continue
		}
		if info.Mode()&0o111 != 0 {
			return candidate, nil
		}
	}
	return "", exec.ErrNotFound
}

// envWithPath returns the current environment with PATH replaced by path —
// Rust's `Command::env("PATH", path)` inherits the parent env and overrides
// just PATH.
func envWithPath(path string) []string {
	environ := os.Environ()
	out := make([]string, 0, len(environ)+1)
	for _, kv := range environ {
		if strings.HasPrefix(kv, "PATH=") {
			continue
		}
		out = append(out, kv)
	}
	return append(out, "PATH="+path)
}

// DoctorCheckPredicate overrides a command check's pass/fail. `Send + Sync` in
// Rust so the whole check list can cross an Arc<dyn ... + Send + Sync>
// boundary; a plain Go func value is already safe to share.
type DoctorCheckPredicate func(result CommandResult) bool

// DoctorCheckDetailFormatter overrides a command check's detail text.
type DoctorCheckDetailFormatter func(result CommandResult) string

type DoctorCommandCheck struct {
	Name    string
	Command string
	Args    []string
	// Optional marks a tool the project does not use.
	Optional bool
	OK       DoctorCheckPredicate
	Detail   DoctorCheckDetailFormatter
}

type DoctorPathCheck struct {
	Name string
	Path string
}

type DoctorPortCheck struct {
	Name string
	Port uint16
}

type DoctorChecks struct {
	Commands []DoctorCommandCheck
	Paths    []DoctorPathCheck
	Ports    []DoctorPortCheck
}

// DefaultDoctorChecks is the host-tool check list the CLI runs: the tools the
// daemon and the test suite shell out to (AGENTS.md "Build, test, release").
// Ported from hearth-cli's `default_doctor_checks`.
//
// docker and tailscale are only required when the catalog mentions them. The
// whole catalog is searched, commands included, so a doubtful case is required.
func DefaultDoctorChecks(cat *catalog.ServiceCatalog) DoctorChecks {
	text, err := json.Marshal(cat)
	uses := func(words *regexp.Regexp) bool { return err != nil || words.Match(text) }
	onPath := func(name string) DoctorCommandCheck {
		return DoctorCommandCheck{
			Name:    name,
			Command: "sh",
			Args:    []string{"-c", "command -v " + name},
			Detail: func(result CommandResult) string {
				if !result.OK {
					return "not found on PATH"
				}
				return result.Output
			},
		}
	}
	checks := DoctorChecks{}
	for _, name := range []string{"docker", "tailscale", "nc", "ps", "sh"} {
		check := onPath(name)
		switch name {
		case "docker":
			check.Optional = !uses(dockerWords)
		case "tailscale":
			check.Optional = !uses(tailscaleWords)
		}
		checks.Commands = append(checks.Commands, check)
	}
	return checks
}

var (
	dockerWords    = regexp.MustCompile(`(?i)docker|compose|container`)
	tailscaleWords = regexp.MustCompile(`(?i)tailscale|tailnet`)
)

func RunDoctor(cat *catalog.ServiceCatalog, checks *DoctorChecks, adapter DoctorAdapter) DoctorReport {
	platformName := platform.CurrentPlatform()
	if pa, ok := adapter.(PlatformAdapter); ok {
		platformName = pa.Platform()
	}
	platformOK := platform.IsSupportedHearthPlatform(platformName)
	platformDetail := platformName
	if !platformOK {
		platformDetail = platform.UnsupportedPlatformMessage(platformName)
	}
	results := []DoctorCheckResult{{Name: "platform", OK: platformOK, Required: true, Detail: platformDetail}}

	for _, check := range checks.Commands {
		result := adapter.Command(check.Command, check.Args)
		ok := result.OK
		if check.OK != nil {
			ok = check.OK(result)
		}
		detail := check.Command
		if check.Detail != nil {
			detail = check.Detail(result)
		}
		results = append(results, DoctorCheckResult{Name: check.Name, OK: ok, Required: !check.Optional, Detail: detail})
	}
	for _, check := range checks.Paths {
		results = append(results, DoctorCheckResult{
			Name: check.Name,
			OK:   adapter.Path(check.Path), Required: true,
			Detail: check.Path,
		})
	}
	for _, check := range checks.Ports {
		results = append(results, DoctorCheckResult{
			Name: check.Name,
			OK:   adapter.Port(check.Port), Required: true,
			Detail: fmt.Sprintf("127.0.0.1:%d", check.Port),
		})
	}

	validation := catalog.ValidateCatalog(cat)
	var unresolvedProfiles []string
	for _, warning := range validation.Warnings {
		if strings.Contains(warning, "command is unresolved") {
			unresolvedProfiles = append(unresolvedProfiles, warning)
		}
	}

	ok := len(validation.Errors) == 0
	for _, result := range results {
		if !result.OK && result.Required {
			ok = false
			break
		}
	}
	return DoctorReport{OK: ok, Checks: results, UnresolvedProfiles: unresolvedProfiles}
}
