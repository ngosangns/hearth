# `hearth.yaml`

The project catalog: services, readiness, artifacts and shared services.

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

A task (`tailnet` readiness, or `command` readiness with `ownership: external`) keeps being probed after it is ready, also across a daemon restart. It takes two failures in a row to make it `running-unready`, and one pass to make it `ready` again. A ready `command` task is probed every 10s, since each probe starts a process; while failing it is probed every 1.5s.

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
preparation and build; an `external` or run-less service cannot declare an `artifact:`. The service id and the artifact
`version` are folder names, so neither may be `.`, `..` or contain a path separator.

A `shared:` block registers machine-global singletons (postgres, redis, …) installed on the host
under `~/.hearth/shared` and run by a separate global daemon (`hearth smp`). Every repo that
registers the same `name@version` shares one instance; different versions run side by side.
Shared entries show up as ordinary `infrastructure` services — `start` attaches this project
(first start installs the service), `stop` only detaches (`manager stop` also stops an instance
no other project is attached to). `hearth shared list`, `hearth shared status`, and
`hearth shared connection` mask secrets unless `--reveal`. See [shared-services.md](shared-services.md).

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
