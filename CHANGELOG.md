# Changelog

## Unreleased

- **Fixed:** the window's Shared page is titled `Shared`.
- **Added:** the window works on your other machines. Pick one at the top of the sidebar to see services, start, stop and restart them, and read their logs there, through your own SSH setup and the `hearth` installed on it. Nothing is installed, no port is opened, and an unknown host key is refused.

## 0.32.1

- **Changed:** the window no longer repaints the log when a periodic read finds no new bytes, and each frame reuses the cached service counts and section order instead of recounting and copying them. With the log open or many services listed, it does less work per frame and stays lighter on the CPU.

## 0.32.0

- **Changed:** `stop` on a failed service with no process of its own now succeeds: the service is `stopped` and no longer wanted, so nothing restarts it. A program hearth does not own on its port is named and left running.
- **Fixed:** a `tailnet` or external `command` task stayed `ready` after what it checks stopped working. It is now probed for as long as it is up (every 1.5s, a ready `command` task every 10s), and two failures in a row make it `running-unready` until it passes again.
- **Fixed:** a removed Docker container could show as `orphaned`. It is now `stopped` or `failed`.
- **Fixed:** the window stopped when a service printed an escape byte followed by a non-English letter or symbol.
- **Changed:** the window's icons now come from Lucide.
- **Fixed:** the window's log printed the tail of private terminal escape sequences and reset its colours on some colour codes; it now reads terminal escapes correctly.
- **Fixed:** the window showed no or wrong groups, disabled and shared services for a `hearth.yaml` written with other indentation, one-line entries or trailing comments, and read the wrong runtime directory with a trailing comment or a `hearth.yml`.
- **Fixed:** a non-English letter or symbol that a read cut in two could be written to a service log as broken characters.
- **Fixed:** after a failed log rotation, one log generation could name two different files, so a log view could show the wrong lines.
- **Fixed:** a password in a URL was shown in full when it held `@`, `:` and some other characters.
- **Fixed:** a shared-registry change whose write failed stayed in memory, so what the daemon reported no longer matched the file.
- **Fixed:** while `hearth update` replaced a `hearth` that is a plain file, the command was missing for a moment.
- **Fixed:** a very large duration in the catalog wrapped round to a small one; it is now refused.
- **Fixed:** a `hearth.json` with text after its value loaded as if the text were not there; it is now refused.
- **Fixed:** `shared remove` said it had removed a service when a folder could not be deleted. It now names the folder.
- **Fixed:** a shared service whose name differs only in capitals from a registered one shared its folder on a Mac, so removing one deleted the other's data. Such a name is now refused, and `shared remove` keeps a folder another service uses.
- **Fixed:** the hidden folder a killed `hearth update` left in `~/Applications` is removed by a later update, after a day.
- **Fixed:** `workspaces list` showed an empty list when `workspaces.json` links to a disk that is not there. It now says it cannot read it.
- **Changed:** without `--json`, `manager reload` and `operation get|watch` print readable lines; a script that parsed the text form must pass `--json`.
- **Fixed:** a release that failed after `VERSION` was written can be run again with the same version.

## 0.31.0

- **Changed:** the window has a new colour palette, built on Radix Colors, in light and dark.
- **Changed:** without `--json`, `manager ensure`, `manager restart` and `shared ensure` print one readable line (with `--reveal`, the token on a second), and `manager stop` says it stopped. Output with `--json` is unchanged; a script that parsed the text form must pass `--json`.
- **Changed:** `doctor` no longer fails when `docker` or `tailscale` is missing and the project mentions neither; it lists the tool as `unused`. Its JSON has a new `required` field per check.
- **Changed:** when no daemon runs, `status` and the other commands that need one say how to start it, and a refused command prints its hint (such as `pass --yes`) in text too.
- **Fixed:** a server you started in a pipeline (`server | reader`) and hearth adopted: when it ended or was stopped, hearth also ended the rest of your pipeline.
- **Fixed:** `shared remove` could delete a folder outside `~/.hearth/shared` when `registry.json` named one or a link in `installs/` or `instances/` led there, and an install could move such a folder aside. Both are refused now, before anything stops.
- **Fixed:** `hearth update` stopped halfway could leave no window app; the old and new app are now exchanged in one step, and a reinstall of the command no longer has such a gap either. `install.sh` stopped with Ctrl-C puts the old app back.
- **Fixed:** on Linux, a new shared service could be given a port that an outgoing connection was using, and then failed to start.
- **Fixed:** two windows changing the folder list at the same moment could lose one change, a list linked to a disk that is not mounted was replaced by a new one, and saving made a private list readable by others.
- **Fixed:** if another window removed the open folder while a question was on screen, the answer applied to the next folder in the list. Now nothing is done.
- **Fixed:** with a `workspaces.json` the window could not read, it started with an empty list and no message, and adding a folder overwrote the file. It now says so and leaves the file alone; a second window no longer overwrites the first one's changes.
- **Fixed:** the window showed no log for a service whose name has non-English letters.
- **Fixed:** the window said `1 instances` and `1 recipes`.
- **Fixed:** `doctor` printed `sh` after every tool (`ok docker sh`); it now prints where the tool is, or `not found on PATH`.
- **Fixed:** `logs` of a service whose name has non-English letters (for example `máy-chủ`) failed with "log follow lost manager connection".
- **Fixed:** a service that crashed right after starting a child process could leave that child running (and holding its port) while `stop` reported success.
- **Fixed:** attaching two different shared services at the same moment could drop and stop one of them, and reading the shared list during an attach could end the shared daemon.
- **Fixed:** a shared-catalog name or version of `..` (or with a slash), or an `artifact.version` like it, was used as a folder name: installing moved the folder above aside, and `shared remove` deleted it. Such names are now refused.
- **Fixed:** `.env` values: a comment after a quoted value left the quotes in the value, `${VAR}` in double quotes did not see earlier lines of the file, and `\$` was still expanded.

## 0.30.1

- **Fixed:** the window app looked for some of its icons in a folder that only exists on the Mac that built it, and carried that Mac's file paths. Its icons are now part of the app and the paths are gone.

## 0.29.0

- **Changed:** the shared-service catalogue is now your own file, `~/.hearth/shared/catalog.json`. Nothing is fetched from GitHub. `HEARTH_SHARED_CATALOG_URL` and `catalog-url` are no longer read; `HEARTH_SHARED_CATALOG` takes a file path. A file the old version cached there is used as it is.
- The binary ships a starter catalogue with its packaging scripts and writes whatever is missing under `~/.hearth/shared/`: both on a new machine, only the scripts on an upgraded one. An existing file is never overwritten or merged into, so recipes added by later releases do not appear in an existing catalogue (`docs/shared-services.md`).
- `hearth shared catalog path|init|validate|get|set|remove` creates and edits that file.
- The window uses stock GPUI Kit components (smallest size 640×480) and has a light appearance. The log follows new lines, keeps its place when older pages load, and has case-insensitive search, selection, copy and ANSI colours. Settings is a page, and a failure stays at the top until you dismiss it.
- The window's Shared pane lists instances and recipes in the sidebar and shows the selected one. Services keep their catalog order instead of being re-sorted by state.
- Fixed: stop could not interrupt a `readiness: exit` job or a preparation command, and a running adopted job blocked reconcile.
- Fixed: a failed stop left the row `stopping`; a stop or restart could signal a sibling service, a disabled service's enabled twin, an unrelated process in a shared process group, or another HOME's `smp`; a child forked during a stop could survive it.
- Fixed: a retried `requestId` could run twice, operations on one service could run out of order, a reload could leave a removed service running, a daemon crash could leave a row in flight or a runtime directory unclaimable, and an unreadable `state.json` could be overwritten.
- Fixed: a command that finished within about a second (a quick `readiness: exit` job) was reported as a failed start, for shell commands after 15 s.
- Fixed: an unknown command without a `hearth.yaml` exits 2, not 1; `events` and `logs --follow` exit when nothing reads their pipe; the `hearth update` note says how to restart `smp`.
- Fixed: the window showed no services for a workspace whose daemon was stopped, and left `hearth events` processes behind when it quit.
- Fixed: `manager ensure` (and `start`) could report that the daemon "exited before it started listening" while it was still publishing its connection.
- `task gate` / `task uat` run in-repo check bots with recorded terminal and window UAT (`bots/README.md`); CI runs the terminal UAT.
- `task formal` runs TLA+ models, model-based, property and regression tests under `-race`, and fuzz targets (`formal/README.md`); CI runs it.
- Releases are built on GitHub-hosted runners, cross-compiled for darwin-arm64; the publish job checks the asset before uploading it.
- `task install` works on Linux: it runs `codesign` only on macOS.
- Diagnostic logging. Global flags `--debug`, `--trace`, `--verbose`, `--log-level <level>`, `--log-file <path>` (anywhere on the command line) and the variables `HEARTH_LOG`, `HEARTH_DEBUG`, `HEARTH_LOG_FILE` write to stderr and an optional rotating file, never stdout, so `--json` output is unchanged; a CLI process stays silent by default. The daemon logs at `info` (or the inherited level) to `daemon.log`, now with service state changes, spawn failures, and background errors. `hearth logs --daemon [--tail N] [--json]` reads that file without a running daemon. Messages mask Authorization values, bearer tokens, URL passwords, and secret-keyed `KEY=value` pairs.

## 0.27.8

- `readinessTimeoutMs` (service-level) and `build.timeoutMs` are gone from `hearth.yaml` and the catalog wire. Readiness has no deadline: a long-lived service is never failed for being unready, a `command` probe is bounded internally at 10s, a one-shot task such as `hearth shared attach` is awaited until it exits, and a build is aborted only by a stop or cancellation. A config that still sets either key now fails the load as an unknown key; remove the line.
- Config groups are declared per service: an optional `group:` field on a `services:` entry (and on a `shared:` entry's object form) replaces the top-level `groups:` block. Group membership keeps document order, nesting is gone, and `all` always means every enabled service without being declared. A `hearth.yaml` that still has `groups:` fails to load and says to move each member's group name into its service.
- The MCP surface is gone. `hearth mcp`, `hearth mcp install`, the `internal/mcpserver` package, and the `mcp`/`mcp install` schema entries are removed. The bundled agent skill (`hearth skill install`) is the only agent surface, and its scripts already covered every MCP tool. A config that registered `hearth --root <project> mcp` must drop that entry and use the skill scripts instead.

## 0.27.7

- `manager ensure` and `shared ensure` spawn the daemon through a short `_spawn1` → `_spawn2` hop so the long-lived process is not in the macOS app coalition. Quitting the Hearth window no longer stops the project daemon or `smp`.

## 0.27.6

- `hearth manager ensure`, `hearth manager restart`, and `hearth shared ensure` mask the daemon bearer `token` unless `--reveal`. `--mask` is accepted and changes nothing. `--mask` together with `--reveal` is a usage error. `--reveal` on `manager status`, `stop`, or `reload` is a usage error. The JSON shape is unchanged (`token` stays a string). `Client.EnsurePayload()` and in-process callers still receive the real token. A client that needs the token for direct HTTP+SSE must pass `--reveal`. `scripts/events.sh` passes `--reveal`.

## 0.27.5

- `hearth shared list` masks recipe secrets unless `--reveal`, including `env` and `connection.env`. `--mask` is accepted and changes nothing. `--mask` with `--reveal` is a usage error. `shared attach` masks the printed connection the same way. `scripts/catalog/smoke.sh` reads non-secret fields and does not pass `--reveal`. MCP `shared_list` always masks. `scripts/shared-list.sh` stays masked and forwards `--reveal` only when the caller passed it.
- `hearth version --json` prints name, version, schemaVersion 1, and commit. `hearth schema [--json]` lists every command with its JSON Schema.
- `hearth skill check` compares the installed skill with the copy in the binary. `hearth skill install` defaults to `~/.agents/skills/hearth`.
- `hearth shared connection` prints this project's connection and masks secrets unless `--reveal`. `shared status` and `shared installed` mask the same way. `--reveal` prints the real values. `--mask` is accepted and changes nothing. `--mask` together with `--reveal` is a usage error. Instances are listed by name, then version. MCP `shared_status` and `shared_connection` always mask.
- With `--json`, a command failure prints `{"error":{code,exit,message,hint?}}` on stdout and exits with that code. Exit 6 is needs-confirm: off a TTY, `start --kill-unowned`, `manager stop`, `shared remove`, and `shared detach --stop-if-unused` require `--yes`. On a TTY, `--kill-unowned` remains the confirmation. A terminal is an ioctl (`TIOCGETA` / `TCGETS`), so `/dev/null` and a GUI launch stay off a TTY. `hearth update --json` keeps its report, `skill check` drift keeps the check document (exit 8), `doctor --json` keeps the report when checks fail (exit 5), and `shared probe` stays silent.
- `start|stop|restart <target> --dry-run` prints the services that command would submit and does not contact the daemon.
- `hearth workspaces list [--json]` reads the Hearth window's workspace file. A missing file is an empty list.
- `manager ensure` is marked mutating in `hearth schema`, matching `shared ensure`. Every `--help` exits 0.

## 0.27.4

- Internal cleanup: shared helpers (context sleep, string deref, JSON array access) are defined once. No behavior change.
- Docs: README and `docs/shared-services.md` refreshed against the current CLI, with screenshots of the Hearth window.

## 0.27.3

- Maintenance release: remove no runtime behavior; companion UI cleanup ships in `ns-gpui`.

## 0.27.2

- Release metadata and updater refresh.

## 0.27.1

- Audited the repo: docs, comments, and strings are English only. No functional change.

## 0.27.0

- The SwiftUI app is gone from this repo. The window is `hearth-gpui` in `ns-gpui`. `task app:build`, `task app:test`, and `task app:install` are removed. `hearth update` is unchanged.

## 0.26.0

- Shared services start again. The Go port joined each command's `cwd` onto the daemon root with `filepath.Join`, which nests an absolute path instead of using it (Rust's `Path::join` replaced it). Every shared instance runs with its absolute data dir as `cwd`, so the child's chdir failed and the start reported `fork/exec <binary>: no such file or directory` for mongodb, redis, kafka, minio and nginx, even though the binary was there. Spawn, docker commands, readiness/`command` probes and builds now keep an absolute `cwd` as is.
- A service marked `disabled: true` is stopped by the daemon, not only refused to clients. The check runs after the daemon is listening, on catalog reload, and every two seconds. It stops the tracked process tree, a port holder that is this service, the same command, the program a `shell` + `exec` replaced into in the directory the shell `cd`s to, and a command line that still contains that service's install directory. One process-table read covers every disabled service. A different program on the port is left alone. `SyncExternalServices` does not adopt a disabled row.
- The daemon publishes its port before that check. Stopping disabled processes during bootstrap used to hold the lock with no port, and a second `hearth manager` start then reported that the manager exited before it started listening.
- The macOS window takes its chrome, tokens, and confirmation from `ns-shell`, the package shared with synca and promptscope. How the window, the kit, and the Go binary sit on each other is `ARCHITECTURE.md`.

## 0.25.0

- **The backend is now Go.** `rust/` is gone; the product is the Go binary at `go/cmd/hearth` (module `github.com/ngosangns/hearth/go`). The daemon, supervisor, manager HTTP+SSE surface, shared-services (`smp`) manager, CLI, MCP server, and self-updater are all ported to `go/internal/*`. `task test` / `task clippy` / `task install` and CI now run Go (`go test ./...`, `go vet ./...`, `gofmt`). The version string moved from `rust/bin/hearth/Cargo.toml` to the repo-root `VERSION` file, stamped with `-ldflags "-X main.version=..."`.
- **The TUI is removed.** `hearth-tui` was not ported: there is no `hearth tui` command, and a bare `hearth` always prints help. The SwiftUI macOS app is the workspace UI.
- New SwiftUI macOS app in `apps/macos-swiftui`, laid out like synca's: a unit-tested `HearthKit` and a three-column window (workspaces, services grouped by `groupTree`, log). Trust, daemon stop/restart, forget, group and shared stop/restart that affect other workspaces, shared remove, and port reclaim ask through a confirmation dialog. `task app:build` bundles it with the installed `hearth`; `task app:test` runs its tests. `task app:install` quits a running copy and rsyncs the bundle into `/Applications`.
- Removed the NativePHP app (`apps/macos`) and its DMG workflow.

## 0.22.0

- Stopping a service also kills a child that a double fork reparented to launchd while it stayed in the service's process group (`(cmd &)`), including one that ignores SIGTERM. It used to survive: the stop saw the leader die, treated the tree as gone, and never sent SIGKILL.
- Stopping a service also kills a descendant that moved into its own session and was then orphaned (`setsid` plus a fork), as long as the 200 ms tree sampler saw it while it was still a child. A descendant that escapes before the first sample (about one second after spawn, while the identity settles) is still not tracked.
- A service whose main process exits no longer leaves its children running. `sleep 1000 & exit 1` used to record `failed` while `sleep` ran on with nothing tracking it. Children are now sent SIGTERM, then SIGKILL after the grace period, like children in their own process group already were.
- A readiness probe, `preparationCommand`, `stop:` command, compose command, or build that leaves a background child holding its output (`cmd &` without a redirect) has that child killed one second after the command exits. A `command` probe used to leave one such child behind every 1.5 s, and a preparation step that did this hung the start forever. A child that redirects its output (`cmd >/dev/null 2>&1 &`) is left alone. Shared-service pack scripts, extracts, and recipe commands follow the same rule, and their timeout now kills the leftover child instead of only the reaped leader.
- `hearth manager restart`, SIGTERM, and Ctrl+C still leave services running, but no longer leave the daemon's `docker logs --follow` followers behind. Each one used to be reparented to launchd and run until its container wrote again or stopped, one more per restart. The next daemon attaches its own.
- `hearth stop`, restart, and a `stop-services` shutdown now stop an `orphaned` service whose process still has the recorded pid and start time. A shell that runs setup and then `exec`s into its server (`sh -c 'setup; exec server'`) is marked `orphaned` once its command line changes, and used to fail with "no longer owned by this manager" and keep running. It now gets the same SIGTERM, then SIGKILL, to its whole process tree as an owned service. A pid whose start time differs (reused by another program) is still refused, and is not signalled.
- A daemon that exits (any shutdown) now kills a readiness probe or preparation command that is still running. It used to be left running under launchd. A daemon killed with SIGKILL still cannot clean up its in-flight probe.
- `hearth manager restart` and `manager ensure` no longer report "hearth manager is unavailable" while the new daemon is still starting. A daemon holds the lock with no port while it loads state and re-adopts services, which took about 7 s with 25 services, and `ensure` gave up after a fixed 5 s. It now waits for that daemon as long as its pid is alive (up to 120 s), does not spawn a second one meanwhile, and fails at once with "exited before it started listening" if it dies.
- A `hearth daemon` (or `hearth smp`) that loses the lock to a daemon already serving the same root now exits with status 3 and prints which pid and port hold it. It used to exit 0, which read as a successful start.
- `hearth status` prints the daemon's real state (`preparing`, `starting`, `running-unready`) instead of folding them into `running`. `status --json` keeps `state` as before and adds `actualState` with the real state.
- `hearth status` no longer prints a pid for a stopped, queued, preparing, failed, finished, or externally-owned row. That pid was the last recorded process, which was gone or could belong to something else.
- `hearth logs <name>` with a name that is not a service prints `unknown service: <name>` (exit 2) instead of the usage line.
- A start that fails because another process holds the service's port now says so: `hearth start` prints `<service>: Port N is held by pid P (command)` and a `--kill-unowned` hint instead of only "service operation failed". Other failed operations print their own error too. A service with a build, `preparation`, or `preparationCommand` checks the port before that step, so a held port fails in seconds instead of after the build.
- `hearth manager stop` (and the MCP `stop_daemon` tool) now also stops the project's `ownership: external` services that are up and declare a `stop:` command, such as a docker compose unit, and detaches the project from its `shared:` services. A shared instance is stopped too when no other project is still attached to it; one another project uses keeps running. `manager restart` and SIGTERM still leave every service running. `hearth shared detach <id> --stop-if-unused` and the `stopIfUnused` field on `POST /v1/shared/detach` are the new way to ask for this; a `manager stop` against an older smp falls back to a plain detach.

## 0.21.0

- Bulk, group, and multi-service `start` no longer serialize on a shared `__manager__` lock. Each operation locks only the services it touches (acquired in sorted order), so disjoint starts run in parallel and overlapping ones wait only on the shared services. `queued-start` still appears when a service is waiting on its own lock. Manager shutdown still uses `__manager__`.
- Scrolling the service list, the log, and the mouse wheel in `hearth tui` no longer waits on a log or snapshot request. Those fetches run in the background, at most one of each at a time, and a selected log refetches at most ten times a second. The screen redraws immediately after a key or the wheel, and at most once per frame otherwise.
- Readiness probes run every 1.5s for as long as the process is up, including after `ready`. A failing probe becomes `running-unready` and does not kill or fail the service. The probe stops when the service is stopped or restarted, the process exits, or the daemon shuts down. `readiness: process` still has no probe. `readiness: exit` still waits for the process to exit, polling at the same interval.
- `hearth start --wait`, a bulk start, and MCP `manage` settle when the process is up (`ready` or `running-unready`), not when the probe first passes. `readinessTimeoutMs` is still accepted and still bounds a single command probe and a one-shot shared attach. It no longer fails a long-lived service.
- A `readiness: exit` service that finished (`succeeded`) shows its URLs in `hearth tui`, including ones that default to `requiresRunning: true`. `hearth urls` no longer marks them `(not running)`; its `--json` `running` field stays `false`.

## 0.20.0

- Restarting a service or a group no longer stops at "cannot be stopped" when the row has no process and no `stop` command. The service is started. A listener that is the service itself is replaced first. Another program on the port is left alone. `hearth stop <group>` and `hearth restart <group>` run without `--wait`. In `hearth tui`, a group stop or restart waits for every member and the notice names a failure instead of only showing the verb.
- Daemon startup re-checks a service stuck on `external` / "Port N is held". A free port no longer keeps that error: desired running becomes failed ("Managed process is no longer alive") and is not started. A holder that is the service itself (the exec program in that directory, or the install directory in a Java command line) is adopted. Another program on the port is left alone.
- Restarting a shared service no longer stays `running-unready` after `hearth shared attach` has exited. A non-zero exit fails immediately, and exit 0 is probed for at most five seconds. A process that rewrites its title but keeps the same absolute executable (Redis) stays owned, and a start adopts it instead of spawning a second copy that fails with `bind: Address already in use`. `hearth` and shared interpreters are not matched this way.
- `hearth manager restart` kills every other hearth daemon for that same project (and every other `hearth smp` when restarting the shared daemon) before starting a new one. Services stay up. A service restart kills other host processes running that same command from the service's directory, including a child that moved into its own process group.
- Restarting the daemon from `hearth tui` no longer stays on "restarting daemon…" after the old daemon has exited. The exited daemon was a zombie of the TUI, and `kill(pid, 0)` still reported it alive for the whole stop timeout.

## 0.18.3

- In `hearth tui`, the word `shared` on a project shared service is blue. The state word keeps its own colour.
- Stop, restart, or remove of a shared instance, and stop or restart of a project `shared:` service, asks for a second press when another workspace is attached and names those workspaces. Stopping or restarting the instance takes it down for every attachment. Stopping or restarting it from a project only detaches that workspace. If the attachment list cannot be read, the second press is an explicit override.

## 0.18.2

- A one-time command (`readiness: { kind: exit }`) stays `running` until the process exits. It does not become `ready`, and `readinessTimeoutMs` does not stop it. Exit 0 is still `succeeded`.
- The TUI no longer shows "Manager restarted; state resynchronized." after a manager restart.

## 0.18.1

- In `hearth tui`, drag a painted service URL to copy it while mouse reporting is on. A click or a drag shorter than two columns copies the whole address; a longer drag copies that span. `m` still releases the mouse for a native selection.
- A bare `hearth` on a terminal opens the TUI. Piped input or output still prints help.

## 0.18.0

The CLI command is `hearth`. It was `hearthd` through 0.17.0.

- Install path: `~/.local/bin/hearth` → `~/.local/share/hearth/bin/hearth-<version>`.
- `hearth update` downloads the GitHub asset `hearth-vX.Y.Z`.
- `hearthd update` from 0.17.0 cannot install this release. That client looks for an asset named `hearthd-vX.Y.Z` and a version line starting with `hearthd `. Install 0.18.0 with `task install`.
- `task install` and a successful `hearth update` remove a leftover `~/.local/bin/hearthd` symlink. They leave the old versioned file in place, so a daemon still mapped to it keeps running until restart.
