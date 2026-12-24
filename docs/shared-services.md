# Shared Services + `smp` — design

A machine-wide service registry of common infrastructure (postgres, redis, mongo, …) installed
on the host into an isolated prefix — no Docker, nothing in `/opt/homebrew` or `/usr/local` — and
run as **singletons per `name@version`**, managed by one global daemon, **`smp`** (service manager
process). Projects declare what they need in `hearth.yaml`; identical registrations across repos
share one instance, different versions run side by side.

## Decisions (locked)

| Topic | Decision |
|---|---|
| Install | Prebuilt tarball + sha256, extracted into `~/.hearth/shared/installs/` |
| Share identity | `name@exact-version` → singleton |
| Ports | Deterministic `hash(name@version)` into `43100–43999`, collision → probe next slot, persisted |
| Topology | One global `smp` daemon; project daemons adopt via `ownership: external` |
| Connection info | Via skill scripts (`shared-list`/`shared-status`/`shared-connection`) or CLI; not auto-injected into app env |
| Lifecycle | On-demand start; never auto-stops; `hearth shared remove` is the only GC |
| Recipe source | The user's `~/.hearth/shared/catalog.json`, seeded once from the binary (no remote fetch) |
| Provisioning | Per-project logical resources (e.g. `db_<hash>` + user) via recipe `provision` commands |
| Yaml schema | Top-level `shared:` map; each entry generates an `external` service |
| Install UX | Blocking attach; progress streams into the project's service log; smp-side `installing` install-state |
| Platform | `darwin-arm64` only |

## Layout — `~/.hearth/shared/`

```
~/.hearth/shared/
├── catalog.json                  # the user's recipe catalog
├── scripts/catalog/              # packaging scripts the starter recipes run
├── registry.json                 # instances: port, dirs, recipe snapshot, attachments, install state
├── downloads/                    # tmp download/extract staging (quarantined on failure)
├── installs/<name>/<version>/    # extracted artifact, immutable once installed
├── instances/<name>@<version>/   # data dir + generated config
└── runtime-v1/                   # manager.lock/, token, state.json, logs — same layout as projects
```

`smp` is the same `hearth` binary: `hearth smp` runs the daemon with root `~/.hearth/shared` and a
**synthesized** catalog (`shared.SynthesizeCatalog`, built from `registry.json`, not a yaml file).
The runtime directory is `runtime-v1` directly under that root, so lock/token/state land in
`~/.hearth/shared/runtime-v1` and the usual `discover`/`ensure` machinery works unchanged against
`root = ~/.hearth/shared`.

Each registry instance becomes one `ServiceDefinition`:
`id = "postgres@16.4"`, `ownership: daemon`, run/stop/readiness rendered from the recipe snapshot
(template vars `{installDir}`, `{dataDir}`, `{port}`). New registrations enter the running daemon
through a catalog reload (`ReloadCatalog`) — the old-catalog-stop rule applies unchanged.

## `catalog.json` (local catalog)

The live catalog is the file `~/.hearth/shared/catalog.json`. `hearth shared list` and `hearth smp`
read that file and do not fetch it. `HEARTH_SHARED_CATALOG`, when set, is a filesystem
path that replaces it for that process. `http://`, `https://`, and `file://` are rejected, and
`~/.hearth/shared/catalog-url` is not read. A missing or invalid file fails with the path to write.
A relative `script` is read next to the catalog file.

### Starter catalog

The binary carries a copy of the repo-root `catalog.json` and `scripts/catalog/`. `hearth smp`,
`shared list`, and `shared catalog validate|get|set|remove` write what is **missing** under
`~/.hearth/shared/`, one file at a time. `catalog path` and `catalog init` write no starter file.

| Machine | What happens |
|---|---|
| New | `catalog.json` and the scripts are written |
| Has a catalog, lacks scripts (upgrade) | only the missing scripts are written |
| Edited a recipe or a script | the file exists, so it is left as it is |
| Removed a recipe, or all of them | the file exists, so nothing returns |
| Damaged catalog | left as it is; reading it fails with its path |
| Partly copied script folder | the missing files are added, the rest are kept |

Consequences:

- Nothing is merged. Recipes a later release adds do not appear in an existing catalog. To take the
  whole starter again, move `catalog.json` and `scripts/` away and run `hearth shared list`.
- A script is kept even when it is stale or was cut short. Delete it to get the shipped one back.
- A deleted `catalog.json` or script is written again. To keep an empty catalog, keep the file
  (`{"version": 1, "services": {}}`).
- With `HEARTH_SHARED_CATALOG` set, nothing is written. A `scripts/` or `scripts/catalog/` that is a
  symlink is not written into.

`hearth shared catalog set` and `remove` lock `catalog.json.lock`, write a temporary file and
rename it over the catalog, so a failed edit leaves the old file and two edits do not lose one.
An editor saving the file by hand does not take that lock. `set` rejects unknown recipe fields.

A relative `script` artifact is a path next to that catalog file. The installer is given
`file://` plus the absolute catalog path, so `HEARTH_CATALOG_ORIGIN` is that file's directory.

```json
{
  "version": 1,
  "services": {
    "postgres": {
      "versions": {
        "16.4": {
          "artifacts": {
            "darwin-arm64": {
              "url": "https://example.com/postgres-16.4-darwin-arm64.tar.gz",
              "sha256": "…"
            }
          },
          "run":       { "argv": ["{installDir}/bin/postgres", "-D", "{dataDir}", "-p", "{port}"] },
          "stop":      { "argv": ["{installDir}/bin/pg_ctl", "-D", "{dataDir}", "stop", "-m", "fast"] },
          "readiness": { "kind": "command", "command": { "argv": ["{installDir}/bin/pg_isready", "-h", "127.0.0.1", "-p", "{port}"] } },
          "provision": [
            { "argv": ["{installDir}/bin/psql", "-h", "127.0.0.1", "-p", "{port}", "-c", "CREATE DATABASE {projectDb}"] }
          ],
          "connection": { "url": "postgres://{projectUser}@127.0.0.1:{port}/{projectDb}", "env": { "DATABASE_URL": "{url}" } }
        }
      }
    }
  }
}
```

A recipe may use `readiness: { kind: exit }` when the command is a job that runs and stops
rather than a server. While it runs the state is `running`, not `ready`. Exit 0 settles
`succeeded`. A command is never failed for still running, so a long job is not killed.
A port is still allocated; a command that does not listen can ignore `{port}`.

Recipe readiness uses the same shorthand as `hearth.yaml`, resolved when the instance port is
known:

- `{ "kind": "http" }` probes `GET http://127.0.0.1:{port}/health` (2xx). `"path"` replaces
  `/health` — MinIO stays `/minio/health/live` because that is the path MinIO serves. The shared
  nginx serves `/health` (and `/healthz`, the same body).
- `{ "kind": "tcp" }` with no `port` connects to the allocated primary port. MongoDB is this:
  replica-set init runs in `provision`, after the port accepts a connection.
- `{ "kind": "command" }` is for a protocol check a bare connect cannot express. Redis and Kafka
  run `{installDir}/bin/hearth-ready {port}` (`PING`, broker ApiVersions). `pg_isready` above is
  the same kind.

A recipe snapshot already stored in `registry.json` is not rewritten when `catalog.json` changes.
The shorthand applies to instances registered after the binary that understands it.

An artifact sets **one** of:

- `url` — a tarball that already exists (`https://…` or `file://` in tests). The daemon downloads it.
- `script` — a path relative to this catalog file (`scripts/catalog/pack.sh`) plus optional
  `scriptArgs`. The daemon runs `bash <script> <scriptArgs...> <out.tar.gz>`. The script does the
  packaging; the daemon does not invent an archive layout of its own. A relative script is a file
  next to `catalog.json`. A script that is itself an `http(s)` or `file` URL is downloaded. The
  script is given `HEARTH_CATALOG_ORIGIN` (the catalog file's directory) so it can pull sibling
  files from the same place.

`sha256` is the digest of the tarball either source produced — but it is **enforced only for `url`
artifacts**. A `script` artifact's output is never byte-reproducible (tar mtimes, compile variance),
so no committed hash could ever match a consumer's rebuild; the field records the producer's hash
for reference only — the script itself is the trust boundary. `file://` artifact URLs are accepted
for tests.

Template vars: `{installDir}`, `{dataDir}`, `{port}`, `{port2}`…, `{projectId}`, `{projectDb}`,
`{projectUser}`, `{projectBucket}`, `{projectRoot}` (in `provision`/`deprovision`/`connection`).
`{port2}` exists only when the recipe reserves a second port (`additionalPorts` or `ports`).
`{projectBucket}` is `h-<projectId>` — the S3-safe form of `{projectDb}`.

Optional recipe fields beyond the example above:

- `prepare` — one command, run before every start (supervisor `preparation_command`). Idempotent.
  First-boot work (write a config, `kafka-storage format`) goes here. `run` stays the real server
  binary, because that is the command line `ps` must keep showing.
- `additionalPorts` — extra listeners reserved as one contiguous block after `{port}`. MinIO uses
  one for the console (`{port2}`); Kafka uses one for the KRaft controller.
- `ports` — explicitly pinned ports (`ports[0]` is `{port}`, the rest `{port2}`…). Skips hash
  allocation entirely; registration only checks the set is bindable. For recipes whose port IS
  the feature — the shared nginx pins `[18080, 18443]`. Mutually exclusive with `additionalPorts`.
  macOS keeps ports below 1024 privileged for everyone, so the shared nginx's public :80/:443
  come from a pf rdr anchor onto those loopback pins (see the README).
- `extraPortLabels` — display labels for those ports, in order.

`deprovision` runs best-effort on detach — nginx uses it to remove the project's published confs.
The database recipes leave it empty: detach drops the attachment and leaves the database, bucket,
or topic in place.

## Shipped recipes

All shipped artifacts are `script` entries: `scripts/catalog/pack.sh` builds the tarball on demand,
because the publishers either do not ship a darwin-arm64 archive in the layout the recipe runs or
(MongoDB) the recipe needs payload files repacked alongside it. Nothing is published as a release
asset. When `pack.sh` itself was fetched from a URL, it downloads the rest of `scripts/catalog` from
`$HEARTH_CATALOG_ORIGIN` using the file list in `scripts/catalog/MANIFEST`. A catalog file on disk
runs the script beside that file, and `pack.sh` builds in place.

Versions and sha256 live in `catalog.json`. The daemon does not verify sha256 for `script`
artifacts (a rebuild is not byte-reproducible); the recorded hash is what the smoke test checks.
The pipeline, from the repo root:

- `task catalog:package` (`scripts/catalog/package.sh [service]`) — build the tarballs and their
  `.sha256` files into `dist/catalog/`.
- `task catalog:write` (`scripts/catalog/write-catalog.py`) — regenerate `catalog.json`,
  `scripts/catalog/MANIFEST`, and the embedded copy in `go/internal/shared/starter/` from those
  `.sha256` files. Re-run it after changing any script or payload file; a test fails on drift.
- `task catalog:smoke` (`scripts/catalog/smoke.sh`) — attach every shipped service against the
  local tarballs under a throwaway `HOME`, and fail if `MANIFEST` is stale.

Every listener is `127.0.0.1`. There is no per-project auth; MinIO's root credentials are the fixed
dev pair `hearth` / `hearth-local-dev`.

| Service | What `start` provisions | Connection |
|---|---|---|
| redis | nothing — every project shares DB 0 | `redis://127.0.0.1:{port}/0` |
| mongodb | database name `h_<projectId>`; single-node replica set `rs0` initiated idempotently on first attach so transactions work; `--wiredTigerCacheSizeGB 0.25` | `mongodb://127.0.0.1:{port}/{projectDb}?replicaSet=rs0&directConnection=true` |
| minio | bucket `h-<projectId>` (hyphen: S3 names reject `_`); API on `{port}`, console on `{port2}` | `http://127.0.0.1:{port}` plus `S3_*` / `AWS_*` env |
| nginx | a `location /<projectId>/` + `www/<projectId>/` drop-in — or, when the project attaches with a conf arg, the project's rendered conf tree under `conf.d/servers/<projectId>/` (whole server blocks; see project-side `attachArgs` below) | `http://127.0.0.1:{port}/{projectId}/` |
| kafka | topic `h_<projectId>` on a single KRaft broker; controller on `{port2}` | `127.0.0.1:{port}` plus `KAFKA_BROKERS` / `KAFKA_TOPIC` |

Kafka's tarball bundles a Temurin 21 JRE, so the broker does not need `java` on `PATH`. Nginx is
built from the stable source with vendored PCRE2 and zlib. Redis is built from the upstream tag.
MongoDB's tarball repacks the official darwin-arm64 `mongod` plus `mongosh` (needed by the
replica-set `provision` hook). MinIO and `mc` are built from
their pinned release tags (`CGO_ENABLED=0`), not downloaded from `dl.min.io`.

## Port allocation

`base = 43100 + sha256(name@version)[..8] mod 900`. At instance registration, if `base` is taken by
another registry entry or a live listener, probe `base+1…` (wrapping inside the range); the winner
is persisted in `registry.json`. A recipe with `additionalPorts: N` takes a contiguous block of
`1+N` ports that does not wrap off the end of the range; every port in the block counts as taken.
Deterministic-first keeps the common case stateless.

A recipe with `ports: […]` skips all of that — the declared ports are registered verbatim after a
bind check. The shared nginx pins `[18080, 18443]`. macOS keeps ports below 1024 privileged for
every user, so a pf rdr anchor maps public `:80`/`:443` onto those loopback pins.

## smp context (`internal/shared`)

`shared.NewContext` opens `~/.hearth/shared`: registry, local catalog, per-instance locks,
and port-allocation serialization. The smp daemon passes that context into `HearthManagerOptions.Shared`;
orchestration stays in `internal/manager` (`shared_http.go`).

Project daemons (no `Shared` context) wrap the supervisor with `supervisor.WithSharedInProcess` and
`client.InProcessRunner`: generated `shared:` services call smp over HTTP instead of re-execing
`hearth shared attach|detach|probe` on every start and readiness tick.

## Project side

```yaml
version: 1
shared:
  postgres: "16.4"        # exact version; must exist in catalog.json at attach time
  nginx:                  # the object form adds per-project hooks:
    version: "1.30.5"
    # project-side, run before every attach — e.g. render the conf tree the recipe publishes
    preparationCommand: { command: { argv: ["{projectRoot}/scripts/prepare-edge.sh", "{dataDir}", "{projectRoot}"] } }
    # appended to the attach argv → forwarded onto the recipe's provision commands
    attachArgs: ["{dataDir}/conf"]
    urls: [{ url: "https://dev.local/", label: dev }]
services: { … }
```

`preparationCommand`/`attachArgs`/`urls` render `{dataDir}` (the project service's data dir),
`{serviceId}`, and `{projectRoot}` like an `artifact:` service — `{port}` is not substituted
here: the instance's ports live in the smp registry, not in this file. For the shared nginx the
ports are pinned anyway, so project confs can hardcode 80/443.

`internal/configfile` generates, per entry, a normal `ServiceDefinition` (id = the map key):

- `kind: infrastructure`, `ownership: external`, `label: "postgres@16.4 (shared)"`
- `run`: `argv [hearth, "shared", "attach", "postgres@16.4"]` — a **one-shot task**: ensure smp,
  install, start, attach, provision, print conninfo to stdout (→ `hearth logs postgres`).
  `hearth` resolves to the daemon's own `os.Executable()` — never PATH.
- `readiness`: `{ kind: command, command: { argv: [hearth, "shared", "probe", "postgres@16.4"] } }` —
  exit 0 iff the instance is ready **and this project is attached** (projectId = sha256 of the
  canonical project root, derived from the probe's cwd). This makes detach→release work through
  plain `syncExternalServices`.
- `stop`: `argv [hearth, "shared", "detach", "postgres@16.4"]` — releases the attachment; the
  instance keeps running. `hearth manager stop` (a `stop-services` shutdown) runs it with
  `--stop-if-unused --yes` appended, so smp also stops the instance once no project is attached
  to it. The spawned detach is not a TTY, and that flag pair requires `--yes`.
  `hearth stop`, `manager restart`, and SIGTERM never stop the instance.
- Awaiting the task: no readiness deadline. The attach task is awaited until it exits (a script
  artifact pack can take ~45 min); a non-zero exit fails the row at once, and a zero exit gets a
  short settle window of `hearth shared probe` polls.
- Joins group `all`, which always contains every enabled service. The object form also takes
  `group:` to join a named group. A `shared` key colliding with a `services` id is a validation
  error via the existing duplicate-service check.

Engine rule: `isExternalTask` extends to `ownership: external` + `command` readiness — the run
command is a trigger, not the process. Daemon-owned `command`-readiness services are unchanged.

## `smp` HTTP surface (additive to the project daemon's routes)

Mounted only when the manager has a `SharedContext` (i.e. `hearth smp`). Every route needs the
bearer token. `GET /healthz` and the other project routes are unchanged.

- `GET  /v1/shared` — instances, ports, install state, attachments (with rendered `connection`)
- `GET  /v1/shared/probe?service=<name@ver>&projectRoot=<path>` — `{ ready, service, projectId }`;
  the lightweight readiness check project daemons poll (instance `ready` **and** this project's
  attachment provisioned). Prefer this over listing every instance on each probe tick.
- `GET  /v1/shared/catalog` — the user-authored local catalog
- `POST /v1/shared/attach` `{service, projectRoot?, args?}` — resolve recipe → register →
  install (state `installing` in `registry.json`) → ensure in catalog (catalog reload) →
  `supervisor.start` → wait ready → provision → return rendered `connection`. Serialized per
  instance, idempotent per `(service, projectId)`.
- `POST /v1/shared/detach` `{service, projectRoot, stopIfUnused?}` — drop attachment (+
  `deprovision` if the recipe declares it); instance keeps running. With `stopIfUnused: true` the
  instance is stopped when no attachment is left (checked under the instance lock, so a
  concurrent attach for another project is never cut off). The reply carries `stopped`.
- `POST /v1/shared/install` `{service}` — install without attaching (pre-warm).
- `POST /v1/shared/remove` `{service, force?}` — stop, remove dirs and registry entry (manual GC).
  Answers 409 `shared_service_attached` while projects are attached, unless `force: true`.

`attach`/`probe`/`detach` on the CLI derive `projectRoot` from `--root` or cwd — no project
catalog needed. Arguments after the instance id of `attach` are forwarded verbatim to the
recipe's `provision` argv.

## CLI — `hearth shared …` (no project catalog required)

- `ensure [--json] [--mask] [--reveal]` — the `manager ensure --json` contract for smp: starts it
  if needed and prints the connection for `~/.hearth/shared`. The bearer `token` is masked unless
  `--reveal`. A client that needs the token for direct HTTP+SSE must pass `--reveal`. `--mask` is
  accepted and changes nothing. `--mask` together with `--reveal` is a usage error (exit 2).
- `list [--json] [--mask] [--reveal]` — the local catalog (no daemon needed; writes missing
  starter files first). Secrets in the
  recipe document (`env`, `connection.env`, `KEY=value` argv, URL userinfo passwords) are masked
  unless `--reveal`. The Hearth window passes `--reveal` (`load_shared_board`). `--mask` is accepted
  and changes nothing. `--mask` together with `--reveal` is a usage error (exit 2). Text output is
  the service name and versions.
- `catalog path|init|validate|get <name>@<version>|set <name>@<version> <recipe.json>|remove <name>@<version>` —
  create and edit that file. `init` writes `{ "version": 1, "services": {} }` only when the file is
  missing (exit 8 if it exists). `get` prints one recipe, masked unless `--reveal`. `set` reads `-`
  from stdin; replacing an existing version needs `--yes` off a TTY (exit 6). `remove` always needs
  `--yes` off a TTY, and a missing recipe fails. An instance already in `registry.json` keeps the
  recipe it was registered with.
- `installed [--json] [--mask] [--reveal]` — installed instances. `status [--json] [--mask] [--reveal]` —
  instances, ports, install state, attachments. Both lists are sorted by name, then version. Values
  are masked unless `--reveal` (the Hearth window passes `--reveal` when a Copy button needs the
  real string). `--mask` is accepted and changes nothing; the same redact rules still cover
  `recipe.env`, connection blocks, provision args, `KEY=value` argv, and URL userinfo passwords.
  `--mask` together with `--reveal` is a usage error (exit 2).
- `connection <service|name@version> [--json] [--reveal]` — this project's provisioned connection.
  Secrets are masked unless `--reveal`. Exit 3 when smp is down, or this project is not attached.
- `install <name@ver>` — install without attaching. `start|stop <name@ver>` — drive the instance.
- `attach <name@ver> [--json] [--reveal]` — what the generated `shared:` service runs. The printed
  connection is masked unless `--reveal`. `probe <name@ver>` exits 0 iff the instance is ready and
  this project is attached. `scripts/catalog/smoke.sh` reads `port`, `url`, `S3_BUCKET`, and
  `KAFKA_TOPIC` from `attach --json` and does not pass `--reveal`.
- `detach <name@ver> [--stop-if-unused] [--yes]` — `--stop-if-unused` also stops the instance when this
  was its last attachment. Off a TTY that flag requires `--yes` (exit 6).
- `remove <name@ver> [--force] [--yes]` — delete the instance and its data. Without `--force` it refuses
  an instance that still has attachments. Off a TTY, `--yes` is required (exit 6).

## Skill

Coding agents use the skill scripts (`hearth skill install` writes `SKILL.md` and
`scripts/shared-list.sh`, `shared-status.sh`, `shared-connection.sh`, `catalog.sh`) or the CLI.
`catalog.sh` calls `hearth shared catalog` and does not need a project `hearth.yaml`. The scripts mask
secret-shaped strings, including `recipe.env` and `connection.env`; `shared-list.sh` and
`shared-status.sh` stay masked and forward `--reveal` only when the caller passed it.
Flow: read `shared:` in `hearth.yaml` → attach happens on `start` → read connection info for the service.

## Edge cases

- Version removed from the local `catalog.json`: installed instances keep working — the recipe is
  snapshotted into `registry.json` at registration. The catalog file only governs *new* installs.
- sha256 mismatch / corrupt tarball → quarantine the staging dir, `install` state `failed`, error
  in `daemon.log`. Extract to `downloads/` then atomic rename into `installs/`.
- `registry.json` corrupt → same quarantine discipline as `state.json`.
- Project moved/renamed → new `projectId` → old logical resource orphaned inside the shared
  instance; `shared remove` or manual cleanup.
- smp dies → project service loses probe → released to `stopped`; restart via next `start`.
- Fire-and-forget work in smp routes through `RecordBackgroundError`.

## Non-goals (v1)

- No env injection into project services; no auto-GC; no `darwin-x86_64`; no per-registration
  config overrides beyond what the recipe templates; the local `catalog.json` is trusted as the
  user's own file.
  An instance is stopped without `remove` only by `hearth shared stop`, or by
  `--stop-if-unused` (which `hearth manager stop` passes) when the last project detaches.
