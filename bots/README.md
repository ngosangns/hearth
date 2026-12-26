# Check bots

In-repo bots that run fixed checks and keep the evidence. They are plain
scripts: no services, no accounts.

```bash
task gate                    # everything
task uat                     # terminal flows only
task bot -- --role window    # any role
task bot -- --role gate --dry-run
task bot -- --report         # table of past runs
```

| Role | Runs | Needs |
|---|---|---|
| `go` | build, vet, gofmt, Go tests | Go, `nc`, `ps` |
| `formal` | `formal/check.sh` | Java 11+ |
| `uat` | `go test -tags uat ./uat` | `nc`, `python3` |
| `window` | window tests and `bots/window-uat.py` | macOS desktop session, Rust |
| `gate` | all of the above | |

Results go to `~/hearth-uat/results/<time>-<role>/` (`UAT_RESULTS_DIR` overrides):
`summary.md`, `summary.json`, `meta.json`, `run.log`, `casts/*.cast` (one
asciinema v2 recording per terminal scenario; `asciinema play file.cast`) and
`window/` (screenshots plus `index.html`).

Isolation: every scenario has its own `HOME`, project folder and binary path, so
no step reads the user's workspaces, daemons or shared services, and cleanup
signals only processes the run started. The `window` role does put a window on
screen for under a minute.

## What the UAT covers

| File | Flows |
|---|---|
| `go/uat/cli_test.go` | help, usage errors and exit codes, `version`, `schema` for every command, config errors, `doctor`, `workspaces`, `skill install/check` and upgrade, `update` refusals, `daemon` and `smp` in the foreground, followers ending with their reader |
| `go/uat/lifecycle_test.go` | `manager ensure/status/restart/stop/reload`, start/stop/restart of services and groups, every readiness kind that needs no Docker or tailnet, restart limits, adoption after a daemon crash, port conflicts and `--kill-unowned` (flag and terminal prompt), logs, URLs, events, operations, legacy and corrupt `state.json`, `cleanup` |
| `go/uat/shared_test.go` | every `shared` subcommand against a local recipe, secret masking, confirmations, two projects sharing one instance |
| `go/uat/docker_test.go` | a Docker service and a tailnet one against stand-in `docker` and `tailscale`: logs, an unreachable Docker, adoption, a removed container, a failing stop or start |
| `go/uat/events_test.go` | `events --follow` across a daemon restart |
| `go/internal/updater/upgrade_test.go` | upgrade, reinstall, no downgrade, every rejected release, concurrent updates |
| `go/uat/journeys_test.go` | Vietnamese folder and service names, two terminals on one service, where `doctor` found each tool |
| `bots/window-uat.py` | logs of a Vietnamese-named service, a keyboard-only start, an unreadable workspace file at startup, workspaces pane, stopped/running/failed rows, logs, groups, shared pane, trust, stopped daemon, layout and dialogs from 640 to 2000 wide, dark and light, clicks, keys and scrolling sent inside the app, quit |

## Not covered

- A real Docker daemon or tailnet (the UAT uses stand-ins), and `doctor` results that depend on them.
- Downloading a real GitHub release, and the real shared-service recipes.
- Window buttons and confirmation dialogs in the running app: the control socket
  cannot click, so only the window's Rust tests (`src/screen_tests.rs`) reach them. Keyboard and pointer input.
