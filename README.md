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
env: { NODE_ENV: development }
services:
  redis:
    group: backend
    kind: infrastructure
    ownership: external
    container: myapp-redis
    run: { argv: [docker, compose, up, -d, redis] }
    readiness: { kind: container }
  api:
    group: backend
    cwd: apps/api
    build: { argv: [go, build, ./...], serializationKey: go }
    run: { shell: "air -c .air.toml", exec: true }
    readiness: { kind: tcp, port: 8080 }
    ports: [{ port: 6060, label: pprof }]
    urls:
      - http://127.0.0.1:8080
      - { url: "https://{tailnetHost}:8443", label: admin, requiresRunning: false }
```

Other top-level keys: `envFile` (a dotenv file, relative to the project root; `env:` wins on
conflict), `runtimeDirectory` (default `.hearth/runtime-v1` under the root), and
`privateFileGuard` (boolean, default on). Unknown keys fail the load, except keys that start
with `x-`. A service takes `label`, `group`, `kind` (`application` | `infrastructure`),
`ownership` (`daemon` | `external`), `disabled`, `env`, `container`, `cwd` (relative, must stay
inside the root), `run`, `stop`, `build`, `readiness`, `preparationCommand`,
`ports`, `urls`, `artifact`, and `restart`. A command is `{ argv: [...] }` or
`{ shell: "...", exec?: bool }`. A URL may contain `{tailnetHost}`, which resolves from
`$HEARTH_TAILNET_HOST` or `tailscale status --json`.

A service may name one optional `group`. Groups are built from those fields in document order —
there is no separate `groups:` block, and a group cannot contain another group. Clients group the
service list by membership and offer per-group start and stop. `all` is always every enabled
service, so `hearth start all` needs no declaration and a service cannot join it. A `shared:`
entry's object form takes `group` too. A service id wins over a group of the same name when a
target is resolved.

`disabled: true` on a service keeps it in the catalog but out of every client lifecycle action:
direct start/stop/restart is rejected (`service_disabled`) and group targets expand past it. The
daemon's own lifecycle check stops that service's processes: the tracked tree, a port holder that
is this service, and any other host process of that service. That includes the same command, the
program a `shell` + `exec` replaced into (matched in the directory the shell `cd`s to), and a
command line that still contains that service's install directory. The check runs after the
daemon is listening, on catalog reload, and on the two-second tick. A different program on the
port is not signalled.

A command that runs and then exits — a one-shot build, not a server — uses
`readiness: { kind: exit }`. The row stays `running` until the process exits. It does not
become `ready`. Exit 0 becomes `succeeded` and is not run again until you start it; any other
exit is `failed`. There is no deadline: the command is never failed for still running.

```yaml
services:
  fe:
    cwd: frontend
    run: { argv: [task, fe] }
    readiness: { kind: exit }
```

Readiness is a probe, not a deadline. After the process is up, hearth probes every 1.5s until the service is stopped or restarted, the process exits, or the daemon shuts down. A passing probe is `ready`. A failing probe is `running-unready` and leaves the process running. `hearth start --wait` returns once the process is up, whether or not the probe has passed yet. No readiness deadline fails a long-lived service. A single `command` probe is bounded at 10s internally.

| Kind | Ready when | Write it |
|---|---|---|
| `http` | `GET` returns 2xx | `{ kind: http }` is `http://127.0.0.1:<port>/health`. Set `path` for any other path (`/metrics`, `/minio/health/live`). Set `url` when the host or port is not that default. `url` cannot be combined with `path` or `port`. Probed every 1.5s |
| `tcp` | the port accepts a connection | `{ kind: tcp, port: 4222 }`, or `{ kind: tcp }` when `ports:` already names the port. Probed every 1.5s |
| `command` | the command exits 0 | a real protocol check (`redis-cli ping`, `pg_isready`). Probed every 1.5s. One probe is bounded at 10s |
| `exit` | the run command itself exits | one-shot builds. The row is `running` until exit. Exit 0 is `succeeded`. No readiness probe and no deadline. The wait polls every 1.5s |
| `container` | the named container is running | docker compose services. Probed every 1.5s |
| `process` | the process is alive | no port and no HTTP. No probe after start |
| `tailnet` | Tailscale serve is up | tailnet tasks. Probed every 1.5s |
| `log` | the run command's output matches a regex | `{ kind: log, pattern: "listening on" }`. Latches on the first match in the service log; a restart clears it |

`http` and `tcp` with no port use the first `ports:` entry. Omitting both is a load error (`needs a port`). Do not point `http` at `/health` unless that process serves the path.

`restart:` respawns a service that exits unexpectedly: `restart: { on: on-failure, maxRestarts: 5, delayMs: 2s }`.
`on` is `never`, `on-failure` (the default when `restart:` is present), or `always`. `maxRestarts`
counts consecutive unexpected exits; the count resets once the service is `ready` and on any manual
start or restart. A `stop` during the delay wins. `restart.delayMs` takes milliseconds or a
humantime string (`"30s"`, `"2m"`).

A service may declare a versioned tarball to install before its first start — same download/script
→ sha256 → extract → marker machinery the shared-services catalog uses, scoped to the project's
runtime directory instead of `~/.hearth/shared`:

```yaml
services:
  postgres:
    artifact:
      version: "16.4"
      url: "https://example.com/postgres-16.4-darwin-arm64.tar.gz"  # or script: packaging/pg-pack.sh
      sha256: "…"                                                  # required for url artifacts
    run: { argv: ["{installDir}/bin/postgres", "-D", "{dataDir}", "-p", "{port}"] }
    readiness: { kind: tcp, port: 5432 }
```

`{installDir}` (`<runtimeDir>/installs/<service>/<version>`), `{dataDir}`
(`<runtimeDir>/data/<service>`), `{port}`/`{port2}…` (declared `ports:`, else the tcp readiness
port for `{port}`), `{serviceId}` and `{projectRoot}` render into run/stop/build/preparation
commands, env values, readiness and urls at load time. The install runs once per version, before
preparation and build; an `external` or run-less service cannot declare an `artifact:`.

A `shared:` block registers machine-global singletons (postgres, redis, …) installed on the host
under `~/.hearth/shared` and run by a separate global daemon (`hearth smp`). Every repo that
registers the same `name@version` shares one instance; different versions run side by side.
Shared entries show up as ordinary `infrastructure` services — `start` attaches this project
(first start installs the service), `stop` only detaches (`manager stop` also stops an instance
no other project is attached to). `hearth shared list`, `hearth shared status`, and
`hearth shared connection` mask secrets unless `--reveal`. See `docs/shared-services.md`.

```yaml
shared:
  redis: "8.2.10"
  mongodb: "8.0.32"
  minio: "RELEASE.2025-10-15T17-29-55Z"
  kafka: "4.3.1"
  # object form: project hooks before attach + args forwarded to recipe provision + urls
  nginx:
    version: "1.30.5"
    preparationCommand: { command: { argv: ["{projectRoot}/scripts/prepare-edge.sh", "{dataDir}", "{projectRoot}"] } }
    attachArgs: ["{dataDir}/conf"]   # e.g. the shared nginx publishes this conf tree
    urls: [{ url: "https://dev.local/", label: dev }]
```

The shared `nginx` pins `127.0.0.1:18080` + `:18443`; a pf rdr anchor exposes them publicly as
`:80`/`:443` (macOS keeps <1024 privileged for everyone — the redirect is the way around it):

```bash
printf '%s\n' \
  'rdr pass on lo0 inet proto tcp from any to 127.0.0.1 port 80  -> 127.0.0.1 port 18080' \
  'rdr pass on lo0 inet proto tcp from any to 127.0.0.1 port 443 -> 127.0.0.1 port 18443' \
  | sudo pfctl -a com.apple/hearth -f - && sudo pfctl -e
```

A plain attach gets a
`/<projectId>/` location + `www/` docroot; an attach with a conf source (dir →
`conf.d/servers/<projectId>/`, file → `conf.d/servers/<projectId>.conf`) mounts whole server
blocks into the shared instance — `nginx -t` validates before reload, so a bad drop fails the
attach instead of wedging the singleton. Detach removes the project's confs via `deprovision`.

Install `hearth` onto `PATH`, then drive a project. `task install` builds the release binary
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
| `doctor [--json]` | checks the platform (macOS or Linux) and that `docker`, `tailscale`, `nc`, `ps`, `sh` resolve, then validates the catalog |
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
links the shared chrome crate `ns-ui` from the `ns-gpui` repo.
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

The suite needs a running `docker` daemon, `tailscale`, plus `nc`, `ps`, and `sh`.

See [ARCHITECTURE.md](ARCHITECTURE.md) for how the daemon, the CLI, and the window sit on each other, and [AGENTS.md](AGENTS.md) for sharp edges and how `task install` refreshes the binary.
Shared services are specified in [docs/shared-services.md](docs/shared-services.md).

## Release

The version string is the repo-root `VERSION` file (stamped into the binary with
`-ldflags "-X main.version=..."`). Pushing a `v*.*.*` tag runs CI
(`.github/workflows/ci.yml`). A successful tag run starts `.github/workflows/release.yml`, which
runs `go build ./cmd/hearth`, ad-hoc signs the binary, and uploads `hearth-<tag>` to the
GitHub Release. A red CI run does not publish. `hearth update` installs that asset.
