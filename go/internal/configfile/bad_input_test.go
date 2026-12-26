package configfile

import (
	"reflect"
	"strings"
	"testing"

	"github.com/ngosangns/hearth/go/internal/catalog"
)

// Every mistake in a hearth.yaml is refused with a message that names the
// field, so the person can find it. `s:` is the one service; `{}` marks where
// the lines under it go.
func TestEveryBadFieldIsNamed(t *testing.T) {
	const run = "    run: { argv: [sleep, \"1\"] }\n"
	const ready = "    readiness: { kind: process }\n"
	service := func(lines string) string { return "version: 1\nservices:\n  s:\n" + lines }
	field := func(line string) string { return service(run + ready + "    " + line + "\n") }
	command := func(spec string) string { return service("    run: " + spec + "\n" + ready) }
	readiness := func(spec string) string { return service(run + "    readiness: " + spec + "\n") }
	top := func(line string) string { return line + "\n" + service(run+ready) }
	sharedEntry := func(spec string) string { return "version: 1\nshared:\n  redis: " + spec + "\n" }

	for _, c := range []struct{ body, want string }{
		{"- 1\n", "must contain a YAML/JSON object"},
		{"version: 2\nservices:\n  s:\n" + run + ready, "version must be 1"},
		{"services:\n  s:\n" + run + ready, "version must be 1"},
		{"version: 1\n", "services must be a non-empty map"},
		{"version: 1\nservices: []\n", "services must be a map"},
		{"version: 1\nservices:\n  s: 3\n", "services.s must be an object"},
		{top("env: [a]"), "env must be a map"},
		{top("envFile: 3"), "envFile must be a string"},
		{top("runtimeDirectory: [a]"), "runtimeDirectory must be a string"},
		{top("privateFileGuard: 3"), "privateFileGuard must be a boolean"},
		{top("groups: {a: [s]}"), "groups is no longer a top-level key"},
		{top("serivces: {}"), `unknown key "serivces"`},
		{top("shared: [redis]"), "shared must be a map"},
		{"version: 1\nshared:\n  \"-x\": 1\n", "invalid service name"},
		{sharedEntry("3"), "shared.redis must be a version string"},
		{sharedEntry("{}"), "shared.redis.version must be a non-empty string"},
		{sharedEntry(`{version: "1", wat: 1}`), `shared.redis has unknown key "wat"`},
		{sharedEntry(`{version: "1", attachArgs: a}`), "shared.redis.attachArgs must be an array"},
		{sharedEntry(`{version: "1", group: "a b"}`), "shared.redis.group must be a non-empty string"},
		{sharedEntry(`{version: "1", preparationCommand: 1}`), "shared.redis.preparationCommand must be an object"},
		{field("group: \"a b\""), "services.s.group must be a non-empty string"},
		{field("group: all"), "all always means every service"},
		{field("kind: wat"), "services.s.kind must be one of"},
		{field("ownership: mine"), "services.s.ownership must be one of"},
		{field("env: {a: [1]}"), "services.s.env must be a map"},
		{field("container: 3"), "services.s.container must be a string"},
		{field("disabled: maybe"), "services.s.disabled must be a boolean"},
		{field("cwd: /etc"), "services.s.cwd must be a relative path"},
		{field("cwd: a/../../b"), "services.s.cwd escapes the project root"},
		{field("lable: x"), `services.s has unknown key "lable"`},
		{command("sleep"), "services.s.run must be an object"},
		{command("{}"), "exactly one of `argv` or `shell`"},
		{command("{argv: [a], shell: b}"), "exactly one of `argv` or `shell`"},
		{command("{argv: []}"), "services.s.run.argv must be a non-empty array"},
		{command("{argv: [[a]]}"), "services.s.run.argv must be a non-empty array"},
		{command("{argv: a}"), "services.s.run.argv must be a non-empty array"},
		{command(`{shell: "  "}`), "services.s.run.shell must be a non-empty string"},
		{command("{shell: a, exec: 3}"), "services.s.run.exec must be a boolean"},
		{field("stop: 3"), "services.s.stop must be an object"},
		{readiness("{}"), "services.s.readiness.kind is required"},
		{readiness("tcp"), "services.s.readiness.kind is required"},
		{readiness("{kind: ping}"), `got "ping"`},
		{readiness("{kind: tcp}"), "services.s.readiness needs a port"},
		{readiness("{kind: tcp, port: 0}"), "readiness.port must be a positive integer"},
		{readiness("{kind: tcp, port: 70000}"), "readiness.port must be a positive integer"},
		{readiness("{kind: http}"), "services.s.readiness needs a port"},
		{readiness("{kind: http, url: \"\"}"), "readiness.url must be a non-empty string"},
		{readiness("{kind: http, url: \"http://x\", port: 1}"), "must not set url together with path or port"},
		{readiness("{kind: http, port: x}"), "readiness.port must be a positive integer"},
		{readiness("{kind: http, port: 1, path: 3}"), "readiness.path must be a string"},
		{readiness("{kind: http, port: 1, path: health}"), "readiness.path must be an absolute path"},
		{readiness("{kind: http, port: 1, path: \"/a b\"}"), "readiness.path must be an absolute path"},
		{readiness("{kind: http, port: 1, path: \"//e://v\"}"), "readiness.path must be an absolute path"},
		{readiness("{kind: log}"), "readiness.pattern must be a non-empty string"},
		{readiness("{kind: log, pattern: \"(\"}"), "not a valid regex"},
		{readiness("{kind: command}"), "readiness.command must be an object"},
		{readiness("{kind: command, command: {shell: x}, cwd: 3}"), "readiness.cwd must be a string"},
		{field("preparationCommand: x"), "preparationCommand must be an object"},
		{field("preparationCommand: {}"), "preparationCommand.command must be an object"},
		{field("preparationCommand: {command: {shell: x}, cwd: 3}"), "preparationCommand.cwd must be a string"},
		{field("preparationCommand: {command: {shell: x}, serializationKey: 3}"), "preparationCommand.serializationKey must be a string"},
		{field("urls: http://a"), "services.s.urls must be an array"},
		{field("urls: [3]"), "urls[0] must be a URL string"},
		{field("urls: [{label: a}]"), "urls[0] must be a URL string"},
		{field("urls: [{url: a, label: 3}]"), "urls[0].label must be a string"},
		{field("urls: [{url: a, requiresRunning: 3}]"), "urls[0].requiresRunning must be a boolean"},
		{field("urls: [\"http://{nope}\"]"), "unknown placeholder {nope}"},
		{field("urls: [{url: \"http://a\", label: \" \"}]"), "label must be a non-empty string"},
		{field("ports: 80"), "services.s.ports must be an array"},
		{field("ports: [80]"), "ports[0] must be { port: number, label: string }"},
		{field("ports: [{port: 80}]"), "ports[0] must be { port: number, label: string }"},
		{field("ports: [{port: 0, label: a}]"), "ports[0].port must be between 1 and 65535"},
		{field("ports: [{port: 65536, label: a}]"), "ports[0].port must be between 1 and 65535"},
		{field("ports: [{port: 80, label: a, requiresRunning: 3}]"), "ports[0].requiresRunning must be a boolean"},
		{field("restart: always"), "services.s.restart must be an object"},
		{field("restart: {on: sometimes}"), "services.s.restart.on must be one of"},
		{field("restart: {on: always, maxRestarts: -1}"), "restart.maxRestarts must be a non-negative integer"},
		{field("restart: {on: always, delayMs: soon}"), "restart.delayMs must be a positive integer or a duration"},
		{field("restart: {on: always, delayMs: 0}"), "restart.delayMs must be a positive integer"},
		{field("build: x"), "services.s.build must be an object"},
		{field("build: {shell: x, serializationKey: 3}"), "services.s.build.serializationKey must be a string"},
		{field("artifact: x"), "services.s.artifact must be an object"},
		{field("artifact: {script: a}"), "artifact.version must be a non-empty string"},
		{field("artifact: {version: \"1\"}"), "needs exactly one of url or script"},
		{field("artifact: {version: \"1\", script: a, url: b, sha256: c}"), "needs exactly one of url or script"},
		{field("artifact: {version: \"1\", url: b}"), "artifact.sha256 is required"},
		{field("artifact: {version: \"1\", script: a, scriptArgs: x}"), "artifact.scriptArgs must be an array"},
		{field("artifact: {version: \"..\", script: a}"), "may not be '.', '..'"},
		{service(ready + "    artifact: {version: \"1\", script: a}\n"), "artifact needs a run command"},
		{service(run + ready + "    ownership: external\n    artifact: {version: \"1\", script: a}\n"), "needs a daemon-owned service"},
		{service("    run: { shell: \"{port}\" }\n" + ready + "    artifact: {version: \"1\", script: a}\n"), "template var {port} has no value"},
		{service("    run: { shell: \"{port2}\" }\n    readiness: {kind: tcp, port: 80}\n    artifact: {version: \"1\", script: a}\n"), "template var {port2} has no value"},
		{service(run + "    readiness: {kind: exit}\n    ownership: external\n"), "requires a daemon-owned service"},
		{service(run + "    readiness: {kind: exit}\n    container: c\n"), "cannot run a container command"},
		{service(run+"    readiness: {kind: tcp, port: 80}\n") + "  t:\n" + run + "    readiness: {kind: tcp, port: 80}\n", "port 80 is shared by"},
	} {
		if _, err := loadYAML(t, c.body); err == nil {
			t.Errorf("accepted, want %q:\n%s", c.want, c.body)
		} else if !strings.Contains(err.Error(), c.want) {
			t.Errorf("want %q, got %v\n%s", c.want, err, c.body)
		}
	}
}

// An artifact's placeholders are filled wherever the service may use them.
func TestArtifactPlaceholdersAreFilledEverywhere(t *testing.T) {
	cat, err := loadYAML(t, `version: 1
services:
  db:
    ports: [{port: 4000, label: a}, {port: 4001, label: b}]
    artifact: {version: "1.2", script: pack.sh, scriptArgs: [x]}
    run: { argv: ["{installDir}/bin/db", "-p", "{port}", "-q", "{port2}"] }
    stop: { shell: "{installDir}/bin/stop {dataDir}" }
    env: { DATA: "{dataDir}", ID: "{serviceId}" }
    readiness: { kind: command, command: { argv: ["{installDir}/bin/ping", "{port}"] }, cwd: "{dataDir}" }
    preparationCommand: { command: { shell: "mkdir -p {dataDir}" }, cwd: "{projectRoot}" }
    build: { shell: "echo {installDir}" }
    urls: ["http://127.0.0.1:{port}"]
  api:
    ports: [{port: 4002, label: a}]
    artifact: {version: "1", script: pack.sh}
    run: { shell: "serve" }
    readiness: { kind: http, url: "http://127.0.0.1:{port}/ok" }
  w:
    artifact: {version: "1", script: pack.sh}
    run: { shell: "serve" }
    readiness: { kind: log, pattern: "listening {serviceId}" }
`)
	if err != nil {
		t.Fatal(err)
	}
	services := map[string]catalog.ServiceDefinition{}
	for _, s := range cat.Services {
		services[s.ID] = s
	}
	db := services["db"]
	install, data := *db.Artifact.InstallDir, *db.Artifact.DataDir
	run := db.Profiles.Run
	if want := []string{install + "/bin/db", "-p", "4000", "-q", "4001"}; !reflect.DeepEqual(run.Command.Command.Argv, want) {
		t.Errorf("run: %v", run.Command.Command.Argv)
	}
	for name, got := range map[string]string{
		"stop":      run.Command.DockerStopCommand.Shell,
		"env":       run.Command.Environment["DATA"],
		"ping":      run.Readiness.Command.Argv[0],
		"readycwd":  *run.Readiness.Cwd,
		"prepare":   run.PreparationCommand.Command.Shell,
		"build":     db.Profiles.Build.Command.Command.Shell,
		"url":       db.URLs[0].URL,
		"api ready": services["api"].Profiles.Run.Readiness.URL,
		"log ready": services["w"].Profiles.Run.Readiness.Pattern,
	} {
		if strings.Contains(got, "{") {
			t.Errorf("%s still holds a placeholder: %s", name, got)
		}
	}
	if run.Command.Environment["ID"] != "db" || run.Command.Environment["DATA"] != data {
		t.Errorf("env: %v", run.Command.Environment)
	}
}
