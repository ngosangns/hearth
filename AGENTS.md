# Project agent memory

Project-intrinsic knowledge that should travel with the code: orientation, build/test/release,
architecture, and sharp edges. Add durable notes here as real work discovers them.

## Orientation

The product is the compiled `hearth` binary — `go/cmd/hearth` in module
`github.com/ngosangns/hearth/go`, packages under `go/internal/`. The Rust workspace (`rust/`) is
gone and the TUI was not ported: `hearth tui` is unknown and a bare `hearth` prints help. The
workspace window is `hearth-gpui` in `apps/hearth-gpui` (own Cargo workspace, shared chrome from `ns-gpui`'s `ns-ui`). 0.18.0 renamed
the command from `hearthd`; never install or publish `hearthd`. A project authors `hearth.yaml`
(`.yml` / `.json`); TypeScript catalogs are not accepted. Consumers (`infra`, `viclass`) spawn
`~/.local/bin/hearth` after `task install`.

`hearth manager ensure --json` prints the connection (`token`, `port`, `runtimeDirectory`, …) an
HTTP+SSE client needs; the bearer `token` is masked unless `--reveal`. `internal/env` resolves the
daemon's base environment (login shell + `.env`), since a launchd-started process gets a bare `PATH`.

Manager HTTP lives in `go/internal/manager/` (`manager.go` bootstrap/shutdown, `routes.go` +
`http.go` the mux, `shared_http.go` the smp-only `/v1/shared/*`). `OperationScheduler`
(`internal/manager/operations.go`) serializes per service id; a bulk start locks every id in
`targetServiceIDs` (sorted, to avoid deadlock) — disjoint bulks run in parallel, overlapping ones
wait only on shared services; `__manager__` is reserved for manager-wide work (shutdown).
`ShutdownMode` (`LeaveServices` | `StopServices`, `internal/manager/protocol.go`) replaced
`stop_services: bool`. `ProcessSupervisor` lives in `internal/supervisor/engine*.go` (tests
`engine_tests_*_test.go`), adapters in `adapters.go`.

## Build, test, release

Window development builds: `task dev:build|dev:run|dev:test` (`scripts/dev-cargo.sh`: Forge into `target-forge/` when installed, else Cargo). Releases, CI, bots and installed apps are Cargo/LLVM only; never copy a Forge-built binary over an installed app.

From `go/`: `go test ./...`, `go vet ./...`, `gofmt -l .` (empty); `task test` / `task clippy` /
`task ci` from the root, `task formal` for the
models, race-detector properties and fuzzing, `task uat` / `task gate` for the recorded UAT bots
(`bots/README.md`). A new command or window flow gets a UAT scenario. `task coverage` fails below
`go/coverage-floor` (CI runs it). Window screens are tested in `apps/hearth-gpui/src/screen_tests.rs`
against a fake `hearth`; a background loop there must wait on the GPUI timer, never `thread::sleep`
(the test scheduler never settles). The suite needs `nc`, `ps`, `lsof`, `sh`; not Docker or Tailscale.

A test that boots a `HearthManager` in-process must hold
`defer (&manager.StopServicesOnDrop{Manager: m}).Stop()` for its whole body: `m.Close()` is a
leave-services shutdown and a panic skips explicit shutdown, so its real services
(`exec nc -lk {port}`) outlive the test binary under launchd (~6 per run). A clean run leaves no
`nc -lk`; check `ps -axo ppid,command | grep 'nc -lk'`.

**Install/refresh `hearth`** — `task install` builds into `~/.local/share/hearth/bin/hearth-<version>`
(`CGO_ENABLED=0 go build -trimpath -ldflags "-s -w -X main.version=$(cat VERSION)"`), ad-hoc signs
that file on macOS only (never the live path; Linux has no `codesign`), and symlinks `~/.local/bin/hearth` to it; `task go:build` leaves a
plain `go/hearth` (used by `scripts/catalog/smoke.sh`). `hearth update` downloads the GitHub asset
`hearth-<tag>` into the same layout after verifying tag, asset name, `github.com` URL, size,
`sha256`, executable bit, and a staged `--version` smoke test; it sends a bearer token only to
`https://github.com` and `https://api.github.com`. It does not re-sign — `codesign --force` on a
mapped ad-hoc binary, or writing over its inode, SIGKILLs it; the symlink inode is re-checked just
before the swap, previous file kept one generation. A running daemon keeps its old inode until
`hearth --root <project> manager restart` (services stay up); restart smp separately. It refuses a
current executable that is not that symlink's regular file or one already in the versioned dir,
anything but darwin-arm64, an equal version unless `--force`; never downgrades.

**Release.** `task release -- X.Y.Z` does all of it (`scripts/release.sh`: Publish workflow, then ns-gpui's
`release-app.sh` adds the window to the draft and publishes). CI (`.github/workflows/ci.yml`), `workflow_call`-able with an optional `ref`, runs Go
build + test + vet + gofmt, formal and UAT on `ubuntu-latest`, and Go tests + UAT once more on
`macos-15-intel` (the one macOS job, which also builds and checks the release asset without
publishing it; keep code and tests portable to linux). A `v*.*.*` tag runs CI; a
successful tag run triggers `.github/workflows/release.yml` (`workflow_run`, so a red tag never
publishes; tag/sha from `github.event.workflow_run`) on `macos-15-intel` (`timeout-minutes:
60`; the hosted arm64 label often went unacquired), which cross-compiles darwin-arm64, ad-hoc
`codesign`s, checks, and `gh release create` (notes: the version's `CHANGELOG.md` section, then `--generate-notes`) via
`.github/actions/release-asset` (idempotent, `--clobber`, Go `1.27.x` pinned there). The action is
read from the tagged commit, so the workflows also set `GOOS`/`GOARCH` on the job — keep that
while pre-hosted tags can be republished. CI leaves the release a draft; `../ns-gpui/scripts/release-app.sh hearth vX.Y.Z --publish`, run on an
Apple silicon Mac, adds `Hearth.app` and publishes it. `install.sh` and `hearth update`
(`internal/updater/window.go`) read that zip and `SHA256SUMS`. The version lives only in the repo-root
`VERSION`, stamped with `-X main.version=`. Hands-off publishing is `.github/workflows/publish.yml`
(`workflow_dispatch`): bumps `VERSION`, pushes a `release v*` commit to main, calls `ci.yml` on that
sha, then pushes the `v` tag — self-contained because a `GITHUB_TOKEN` push fires no push events. An
existing tag is republished only while its release is a draft; equal/lower versions are refused. The bump uses the
built-in `GITHUB_TOKEN`.

`ProtocolVersion` (`go/internal/state/state.go`) is the protocol-compatibility signal; a bump is
breaking for every client. It is **3** since `readiness: { kind: log }` and per-service `restart:` landed.

## Sharp edges

Read the matching section of [docs/sharp-edges.md](docs/sharp-edges.md) before changing:
process supervision (stop, restart, kill-unowned, adoption), logging, daemon and state files,
the catalog (readiness, artifacts, groups, `restart:`), shared services and `smp`, how consumers
find the binary, the window's UI contract, or process tests.

Two that apply to every task: a stop must never report success without stopping something, and
`killUnowned` is the only path that may signal a process Hearth does not own, after an explicit
confirmation.

## Notes on the Go port

- **No `Custom` readiness variant** (a closure can't cross YAML/JSON); SSE backpressure is
  frame-count only (64 frames), hand-rolled in `internal/client/events.go`.
- `hearth daemon`/`smp` are intercepted in `cmd/hearth/main.go` (they run a manager in the
  foreground); `shared`/`update`/`version`/`schema`/`skill`/`workspaces` dispatch before catalog
  load.
- With `--json`, a failure prints `{"error":{code,exit,message,hint?}}` (exit 6 = needs-confirm).
  Stdin is a terminal only when ioctl succeeds (`ModeCharDevice` is true for `/dev/null`), wiring
  `Io.Confirm` and the `--yes` gates — a GUI or `</dev/null` must leave Confirm nil.

## Maintaining this file

Keep this file for the knowledge useful to almost every future agent session; do not repeat what
the codebase shows — point to the authoritative file or command. Prefer rewriting or pruning
entries over appending, and record the *rule* a bug taught, not the story of finding it.