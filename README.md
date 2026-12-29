<p align="center"><img src="docs/icon.png" alt="Hearth" width="128"></p>

# hearth

Local dev services manager: one long-lived daemon per project folder, a CLI, and bundled **skill
scripts** for coding agents.
Clients talk to the daemon over loopback HTTP+SSE. The daemon owns every managed process; nothing
else starts or stops one directly. **Coding agents** should use `hearth skill install` and those
scripts.

The product is the compiled `hearth` binary (`go/cmd/hearth`). It runs from any directory.

```
 your CLI  ─┐
 window   ─┼──HTTP + SSE (loopback)──►  daemon (hearth)
            ┘                                  │
                                        ProcessSupervisor (spawns/probes/tails)
```

A project supplies a `hearth.yaml` (`.yml` / `.json` also work) naming its services, how to
start them, and how to tell when they are ready. TypeScript catalogs are not accepted.

```yaml
version: 1
services:
  api:
    cwd: apps/api
    run: { argv: [go, run, .] }
    readiness: { kind: tcp, port: 8080 }
shared:
  redis: "8.2.10"
```

Groups, readiness kinds, restart, artifacts and shared services:
[docs/configuration.md](docs/configuration.md).

## Install

Releases carry a darwin-arm64 binary. First install:

```bash
TAG=$(curl -fsSLI -o /dev/null -w '%{url_effective}' https://github.com/ngosangns/hearth/releases/latest | sed 's#.*/##')
mkdir -p ~/.local/share/hearth/bin ~/.local/bin
curl -fsSL -o ~/.local/share/hearth/bin/hearth-${TAG#v} \
  https://github.com/ngosangns/hearth/releases/download/$TAG/hearth-$TAG
chmod 755 ~/.local/share/hearth/bin/hearth-${TAG#v}
ln -sfn ../share/hearth/bin/hearth-${TAG#v} ~/.local/bin/hearth
```

From a checkout, `task install` builds the release binary
into `~/.local/share/hearth/bin/hearth-<version>`, ad-hoc signs that file on macOS, and points
`~/.local/bin/hearth` at it. `hearth update` installs the latest GitHub release into the same
layout. A daemon that is already running keeps its old binary until it is restarted.

```bash
task install          # versioned binary + symlink at ~/.local/bin/hearth
hearth update --check
hearth update
hearth --root /path/to/project status
```

`hearth manager ensure --json` is the connection contract for another client: it ensures a daemon
is running for `--root` and prints `{instanceId, port, token, protocolVersion, runtimeDirectory,
root}`. The bearer `token` is masked unless `--reveal`. A client that needs the token for direct
HTTP+SSE must pass `--reveal`. `--mask` is accepted and changes nothing. `--mask` together with
`--reveal` is a usage error. `hearth shared ensure --json` prints the same document for smp, with
the same masking. `hearth manager restart --json` prints the same payload for a freshly started
daemon, with the same masking, replacing the old one *without* stopping its services — they are
detached, and the new daemon re-adopts them from their persisted identities. `hearth manager stop`
stops the daemon and its services: its own processes, `external` services that declare a `stop:`
command (a docker compose unit), and `shared:` entries, which detach. Off a TTY, `hearth manager stop`
requires `--yes`.

## Window app (macOS, Apple silicon)

One command installs `hearth` and `Hearth.app` into `~/Applications`, without sudo, after checking both against the release's `SHA256SUMS`:

```bash
curl -fsSL https://raw.githubusercontent.com/ngosangns/hearth/main/install.sh | bash
curl -fsSL https://raw.githubusercontent.com/ngosangns/hearth/main/install.sh | bash -s -- --cli-only
```

- **Update:** quit the app, then `hearth update`. It updates the command and, when it is installed, the app.
- **Remove:** end the command with `bash -s -- --uninstall-app` (the app and its window settings) or `bash -s -- --uninstall` (the app and the command). Your hearth data is kept.
- **Not notarised:** the app is ad hoc signed and Apple has not checked it. macOS warns about files marked as downloaded (quarantine), which a browser does and `curl` does not, so the one-line install opens without the warning. A zip downloaded in a browser is blocked until you allow it in System Settings > Privacy & Security.

## Commands

`hearth [--root <path>] <command>`; `--root` defaults to the current directory and must come first.
Commands that need a catalog read `hearth.yaml` / `.yml` / `.json` from the root. `--help`,
`--version`, `version`, `schema`, `skill`, `shared`, `workspaces`, and `update` work without one. A bare `hearth` prints help. Every command's `--help` exits 0.

| Command | What it does |
|---|---|
| `status [target] [--json]` | state of one service, a group, or all |
| `start\|stop\|restart <target> [--wait] [--json] [--dry-run] [--yes]` | lifecycle for a service or group (a group start is one bulk operation; stop and restart go member by member). `--dry-run` prints the resolved service ids and does not contact the daemon. `start --kill-unowned` asks `[y/N]` on a TTY when a port is held; off a TTY the flag requires `--yes` (exit 6) |
| `logs <service> [--tail N] [--follow] [--json]` | read a service's log (default tail 200) |
| `logs --daemon [--tail N] [--json]` | the daemon's own `daemon.log` (default tail 200), read from the file so it works when the daemon is stopped or crashed |
| `urls [target] [--json]` | live URLs |
| `events --follow --json` | stream daemon changes as newline-delimited JSON |
| `operation get\|watch <id> [--json]` | inspect one operation |
| `doctor [--json]` | checks the platform (macOS or Linux) and that `nc`, `ps`, `sh` resolve, and `docker` and `tailscale` when the project mentions them (otherwise a missing one is listed as `unused`), then validates the catalog |
| `cleanup` | remove a stale lock no live daemon owns |
| `manager ensure\|restart [--json] [--mask] [--reveal]` | find or start the daemon and print its connection. The bearer token is masked unless `--reveal`. A client that needs the token for direct HTTP+SSE must pass `--reveal`. `--mask` is accepted and changes nothing. Together with `--reveal` it is a usage error. `restart` leaves services running |
| `manager status\|stop\|reload [--json] [--yes]` | daemon lifecycle. `reload` re-reads the catalog. `stop` needs `--yes` off a TTY. `--reveal` and `--mask` are usage errors |
| `daemon --root <path>` / `smp` | run the project daemon / the machine-global shared-services daemon in the foreground (clients spawn them) |
| `shared ensure [--json] [--mask] [--reveal]` | find or start smp and print its connection. The bearer token is masked unless `--reveal`. A client that needs the token for direct HTTP+SSE must pass `--reveal`. `--mask` is accepted and changes nothing. Together with `--reveal` it is a usage error |
| `shared list [--json] [--mask] [--reveal]` | recipes from the local catalog `~/.hearth/shared/catalog.json` (missing starter files are written first). Secrets are masked unless `--reveal`. `--mask` is accepted and changes nothing. Together with `--reveal` it is a usage error |
| `shared catalog path\|init\|validate\|get\|set\|remove` | create and edit that catalog file. `get` masks secrets unless `--reveal`. Replacing a recipe, and `remove`, need `--yes` off a TTY. `init` does not overwrite an existing file (exit 8) |
| `shared installed\|status [--json] [--mask] [--reveal]` | installed instances and live smp status, sorted by name then version. Secrets are masked unless `--reveal`. `--mask` is accepted and changes nothing. Together with `--reveal` it is a usage error |
| `shared connection <service\|name@version> [--json] [--reveal]` | this project's connection. Secrets are masked unless `--reveal` |
| `shared install\|start\|stop <name@ver>` | manage a shared instance |
| `shared attach <name@ver> [--json] [--reveal]`, `shared probe <name@ver>`, `shared detach <name@ver> [--stop-if-unused] [--yes]` | what generated `shared:` services run. `attach` masks connection secrets unless `--reveal`. `detach --stop-if-unused` needs `--yes` off a TTY |
| `shared remove <name@ver> [--force] [--yes]` | delete an instance; `--force` is required while projects are attached. `--yes` is required off a TTY |
| `update [--check] [--json] [--force]` | install the latest GitHub release |
| `skill install [--dest DIR]` | write `SKILL.md` and `scripts/*.sh` (default `~/.agents/skills/hearth`) |
| `skill check [--dest DIR] [--json]` | compare that directory with the copy embedded in this binary |
| `version [--json]` | name, version, schemaVersion, commit |
| `schema [--json] [<command>]` | command list and JSON Schemas. `mutates` marks a command that can change a process or a file. `manager ensure` and `shared ensure` are mutating |
| `workspaces list [--json]` | workspace folders the Hearth window knows (`~/Library/Application Support/HearthApp/workspaces.json`, or `HEARTH_WORKSPACE_FILE`). Read-only. A missing file is an empty list |

Exit codes: 2 usage, 3 unavailable, 4 protocol mismatch, 5 operation failed, 6 needs confirmation (`--yes`), 7 unauthorized, 8 drift or conflict. With `--json`, a failure prints `{"error":{code,exit,message,hint?}}` on stdout. `hearth update --json` keeps its report, `skill check` drift keeps the check document, `doctor --json` keeps the report when checks fail, and `shared probe` stays silent.

## Logging and debugging

`hearth` writes diagnostics to **stderr** (and optionally a file), never to stdout, so command output
and `--json` stay clean. A CLI process is silent by default.

| Setting | Effect |
|---|---|
| `--debug`, `--trace`, `--verbose` | level `debug`, `trace`, `info` |
| `--log-level <error\|warn\|info\|debug\|trace\|off>` | explicit level |
| `--log-file <path>` | also append to a file (rotates to `<path>.1` at 512 KiB, mode 0600) |
| `HEARTH_LOG=<level>`, `HEARTH_DEBUG=1`, `HEARTH_LOG_FILE=<path>` | same, from the environment |

Precedence: flags, then `HEARTH_LOG`, then `HEARTH_DEBUG`. The flags are accepted anywhere on the
command line and are exported to the daemon the command spawns, so `hearth --debug manager ensure`
also starts a daemon that logs at `debug`.

The daemon always logs, at `info` unless told otherwise, to `<runtimeDirectory>/daemon.log` (512 KiB, one
rotated copy `daemon.log.1`). Read it with `hearth logs --daemon [--tail N]`. At `info` it records service state
changes (`service state service=api from=starting to=ready`) and background errors; `debug` adds spawns, manager
HTTP requests (method, path, status, elapsed), catalog loads and detached spawns.

Messages and attributes are masked before they are written: `Authorization` values, bearer tokens,
URL passwords, and the value of any `KEY=value` or `"key": "value"` whose key contains `SECRET`, `PASSWORD`,
`TOKEN`, `API_KEY`, `ACCESS_KEY` or `PRIVATE_KEY`. Service output (`hearth logs <service>`) is the
service's own and is not rewritten.

```
$ hearth --debug status api
time=… level=DEBUG msg="hearth start" version=0.27.8 args="status api"
time=… level=DEBUG msg="catalog loaded" root=/work/app services=4 elapsed=2.1ms
time=… level=DEBUG msg="manager request" method=GET path=/v1/services status=200 bytes=1893 elapsed=3.4ms
time=… level=DEBUG msg="hearth exit" code=0 elapsed=9.8ms
```

## Window

The workspace window is `hearth-gpui` in `apps/hearth-gpui`. It has its own Cargo workspace and
links the shared chrome crate `ns-ui` from the `ns-gpui` repo. That repository is private, so building
the window needs access to it. Releases carry it as a zip (see "Window app").
It is an HTTP+SSE client of the same daemon: a folder list (Workspaces), the shared-services view
(Shared), services grouped by `group:`, per-service and per-group start, stop and restart, and a
log pane with a pinned `daemon log` row. Stop, restart, forget, and kill-and-start ask for
confirmation. `task dev:install` builds the Dev app from `apps/hearth-gpui` into
`~/Applications/Hearth Dev.app`; `task dev:install:all` installs the CLI first.

### Development builds with Forge

[Forge](https://github.com/0xtlt/forge) wraps Cargo with its own debug code generator and a build cache shared between projects. It is optional and only used for window development: releases, CI, the bots and `task dev:install` keep using Cargo with LLVM.

```bash
task dev:build     # debug build of the window
task dev:run       # run the window from source
task dev:test      # window tests
task dev:clean     # delete the target-forge folder
```

`scripts/dev-cargo.sh` runs `forge` when it is installed and `cargo` otherwise.

- Setup: install a Forge release into `~/.forge` with `forge` on `PATH`, and the rustup toolchain it was built for (v0.2.3: `rustup toolchain install 1.100.1`). `forge doctor` checks both.
- Forge builds go to `target-forge/`, Cargo builds to `target/`. Do not point both at one folder, and delete the one you are not using to save disk.
- The cache is in `~/.forge/store`. Limit it with `forge store config set --max-size 6G`; clean it with `forge store gc`.
- Back to Cargo: `HEARTH_NO_FORGE=1`, or plain `cargo`. `forge build --llvm` keeps the cache but compiles with LLVM.
- Remove Forge: `rm -rf ~/.forge ~/.local/bin/forge`.
- Do not copy a Forge-built binary over an installed app or CLI.

### Other machines

The picker at the top of the sidebar says which machine the window works on. It always starts on This Mac. **Add Machine…** takes an SSH alias or `user@host` and offers the aliases of `~/.ssh/config`.

- It runs `/usr/bin/ssh` with your own config, keys, agent and known hosts. `ssh <machine>` must already work in Terminal without a password prompt, and its host key must be known: an unknown or changed key is refused, never accepted for you.
- `hearth` 0.32.0 or newer must be installed there. A missing or older one is refused with a message; nothing is installed or copied.
- There is no server, no open port and no stored password. The list of names is `~/Library/Application Support/ns-apps/machines.json`, shared by Hearth, Synca, Promptscope and GN Drive.
- What works there: services with their state, start, stop and restart, logs, shared services, doctor, and adding a folder by its path. Every stop and restart asks first and names the machine.
- What stays here: opening Finder or an editor. A service's URL is copied instead of opened, because it points at that machine. Shared-service secrets stay masked.

## Screenshots

![Service list and log pane for a demo project](docs/screenshots/hearth-1440.png)

The window at 1440x900 with a throwaway demo project as its only workspace: the sidebar's Workspaces tab (Shared is the other tab), the Daemon row with its status tag (hover it for the state and daemon note), services grouped by `group:`, and a long log open.

![Log view at 640 px wide](docs/screenshots/hearth-640-log.png)

The same project at 640×480, the smallest size: the log takes the list's place until Back.

## Build and test

```bash
cd go
go test ./...
go vet ./...
gofmt -l .    # must print nothing
```

`task test`, `task clippy` (vet + gofmt), and `task ci` do the same from the repo root.
`task go:build` leaves a plain `go/hearth`. Shared-service tarballs: `task catalog:package`,
`task catalog:write`, `task catalog:smoke`.

The suite needs `nc`, `ps`, `lsof` and `sh`. Docker and Tailscale are not needed: CI runs without
Tailscale, and its macOS job without Docker.

See [ARCHITECTURE.md](ARCHITECTURE.md) for how the daemon, the CLI, and the window sit on each other, [AGENTS.md](AGENTS.md) for how `task install` refreshes the binary, and [docs/sharp-edges.md](docs/sharp-edges.md) for sharp edges.
Shared services are specified in [docs/shared-services.md](docs/shared-services.md).

## Release

`task release -- X.Y.Z`, once `CHANGELOG.md` on `main` has a `## X.Y.Z` section. It runs the Publish
workflow (`VERSION`, CI, tag, draft release), then builds the window app here and publishes both.

The version string is the repo-root `VERSION` file (stamped into the binary with
`-ldflags "-X main.version=..."`). Pushing a `v*.*.*` tag runs CI
(`.github/workflows/ci.yml`). A successful tag run starts `.github/workflows/release.yml`, which
runs `go build ./cmd/hearth`, ad-hoc signs the binary, and uploads `hearth-<tag>` to the
GitHub Release. A red CI run does not publish. `hearth update` installs that asset.
