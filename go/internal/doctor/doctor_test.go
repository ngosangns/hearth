package doctor

import (
	"testing"

	"github.com/ngosangns/hearth/go/internal/catalog"
)

type fakeAdapter struct {
	commandOK bool
	pathOK    bool
	portOK    bool
}

func (f fakeAdapter) Command(command string, args []string) CommandResult {
	return CommandResult{OK: f.commandOK, Output: "output"}
}

func (f fakeAdapter) Path(path string) bool { return f.pathOK }
func (f fakeAdapter) Port(port uint16) bool { return f.portOK }
func (f fakeAdapter) Platform() string      { return "darwin" }

func emptyCatalog() *catalog.ServiceCatalog {
	return &catalog.ServiceCatalog{
		Groups:             map[string][]string{},
		StartFailurePolicy: catalog.StartFailureStopOnFirstFailureKeepStarted,
	}
}

func TestOKReportWhenEveryCheckPasses(t *testing.T) {
	adapter := fakeAdapter{commandOK: true, pathOK: true, portOK: true}
	checks := &DoctorChecks{
		Commands: []DoctorCommandCheck{{Name: "docker", Command: "docker"}},
		Paths:    []DoctorPathCheck{{Name: "bin", Path: "/usr/bin"}},
		Ports:    []DoctorPortCheck{{Name: "db", Port: 5432}},
	}
	report := RunDoctor(emptyCatalog(), checks, adapter)
	if !report.OK {
		t.Fatal("expected an ok report")
	}
	if len(report.Checks) != 4 { // platform + 3
		t.Fatalf("expected 4 checks, got %d", len(report.Checks))
	}
}

func TestNotOKWhenACheckFails(t *testing.T) {
	adapter := fakeAdapter{commandOK: false, pathOK: true, portOK: true}
	checks := &DoctorChecks{
		Commands: []DoctorCommandCheck{{Name: "docker", Command: "docker"}},
	}
	report := RunDoctor(emptyCatalog(), checks, adapter)
	if report.OK {
		t.Fatal("expected a failing report")
	}
}

func TestReportsUnresolvedProfiles(t *testing.T) {
	adapter := fakeAdapter{commandOK: true, pathOK: true, portOK: true}
	cat := &catalog.ServiceCatalog{
		Services: []catalog.ServiceDefinition{{
			ID: "wip",
			Profiles: catalog.ServiceProfiles{
				Run: catalog.ServiceRunProfile{CommandStatus: "unresolved"},
			},
		}},
		Groups:             map[string][]string{},
		StartFailurePolicy: catalog.StartFailureStopOnFirstFailureKeepStarted,
	}
	report := RunDoctor(cat, &DoctorChecks{}, adapter)
	if len(report.UnresolvedProfiles) != 1 || report.UnresolvedProfiles[0] != "wip:run command is unresolved" {
		t.Fatalf("unexpected unresolved profiles: %v", report.UnresolvedProfiles)
	}
}

func TestDefaultDoctorChecksCoverTheHostTools(t *testing.T) {
	checks := DefaultDoctorChecks(emptyCatalog())
	want := []string{"docker", "tailscale", "nc", "ps", "sh"}
	if len(checks.Commands) != len(want) {
		t.Fatalf("expected %d checks, got %d", len(want), len(checks.Commands))
	}
	for i, name := range want {
		check := checks.Commands[i]
		if check.Name != name || check.Command != "sh" {
			t.Fatalf("check %d: got %+v", i, check)
		}
		if len(check.Args) != 2 || check.Args[0] != "-c" || check.Args[1] != "command -v "+name {
			t.Fatalf("check %d args: %v", i, check.Args)
		}
	}
}

// A missing docker or tailscale fails only the project that uses it.
func TestToolsTheProjectDoesNotUseDoNotFail(t *testing.T) {
	service := func(run catalog.ServiceCommand, readiness string) *catalog.ServiceCatalog {
		cat := emptyCatalog()
		cat.Services = []catalog.ServiceDefinition{{ID: "x", Profiles: catalog.ServiceProfiles{
			Run: catalog.ServiceRunProfile{CommandStatus: "verified", Command: &run, Readiness: catalog.ReadinessSpec{Kind: readiness}}}}}
		return cat
	}
	argv := func(words ...string) catalog.ServiceCommand {
		return catalog.ServiceCommand{Command: catalog.CommandSpec{Argv: words}}
	}
	for _, c := range []struct {
		name              string
		cat               *catalog.ServiceCatalog
		docker, tailscale bool // required
	}{
		{"neither", service(argv("node", "server.js"), "process"), false, false},
		{"docker in a command", service(argv("sh", "-c", "docker run x"), "process"), true, false},
		{"container readiness", service(argv("./up.sh"), "container"), true, false},
		{"tailnet readiness", service(argv("./up.sh"), "tailnet"), false, true},
	} {
		checks := DefaultDoctorChecks(c.cat)
		missing := map[string]bool{"docker": true, "tailscale": true}
		var kept []DoctorCommandCheck
		for _, check := range checks.Commands {
			if missing[check.Name] {
				kept = append(kept, check)
			}
		}
		report := RunDoctor(c.cat, &DoctorChecks{Commands: kept}, fakeAdapter{})
		for _, check := range report.Checks {
			want, known := map[string]bool{"docker": c.docker, "tailscale": c.tailscale}[check.Name]
			if known && (check.OK || check.Required != want) {
				t.Errorf("%s: %+v, want required=%v", c.name, check, want)
			}
		}
		if want := !c.docker && !c.tailscale; report.OK != want {
			t.Errorf("%s: ok=%v, want %v", c.name, report.OK, want)
		}
	}
}
