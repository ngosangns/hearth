# Formal checks

```bash
task formal                 # everything below (Java 11+ and Go)
formal/run-specs.sh         # TLA+ only
HEARTH_FORMAL_SEED=7 HEARTH_FORMAL_RUNS=400 task formal   # wider random run
FUZZTIME=5m task formal     # longer fuzzing
```

The `formal` job in `.github/workflows/ci.yml` runs the same script. `HEARTH_FORMAL_RUNS` sets the number of random runs of the process, log store and
registry models. A process model run costs about 0.4 s, and the default `go test` timeout bounds how
many fit in one invocation.

The window's Rust property tests are ordinary tests in `apps/hearth-gpui` (`task dev:test`), run by
the Rust check of every pull request.

## Coverage map

Every state machine, ordering rule, conservation rule, permission rule and calculation, and what
holds it. "Model" is a TLA+ model in `specs/`; a test name is a Go or Rust test on the real code.
"Example tests" are ordinary unit tests: they show cases and search nothing.

### Order of events

| Rule | Code (`go/internal/`) | Checked by |
|---|---|---|
| Operations on a service run in acceptance order; one per `requestId`; bulk starts cannot deadlock | `manager/operations.go` | `Operations`; `TestRegressionOperationOrder`, `TestRegressionRequestIDRace` |
| Start, stop, restart, reload and daemon death never leave a row in flight or a process nothing can stop | `supervisor`, `manager/routes.go`, `manager/manager.go` | `Lifecycle`; `TestModelRandomLifecycles`, `TestRegression*` |
| `restart:` respawns: policy, budget, and a stop or start cancels the timer | `supervisor/engine_flow.go` `onExit` | `AutoRestart`; `TestModelRestartPolicy` (every policy, budget and exit sequence up to 3) |
| Leftovers of a crashed leader are stopped, a reused group number is not | `supervisor/engine_flow.go` | `Leftovers`; regression tests |
| One daemon per runtime directory; a dead claimer blocks nobody | `manager/lock.go` | `LockClaim`; `TestRegressionConcurrentClaimOfAStaleLock`, `TestRegressionClaimCrashWindow` |
| smp's catalog equals the registry under concurrent attach and remove | `manager/shared_http.go` | `SharedCatalog`; `regression_shared_test.go` |
| Event replay is complete or says `reset` | `manager/event_store.go` | `TestPropertyReplay` (all ring sizes, histories and cursors to the bounds in the test) |
| A live event stream never skips unannounced, also when a burst overflows it | `manager/routes.go`, `manager/http.go`, `client/events.go` | `TestModelEventStream` |
| A stream decodes the same however the network cuts it; only an oversized frame fails | `client/events.go` | `TestPropertyEventStreamCutting` |
| Per-key locking: one holder, no entry left | `syncx/keyedlock.go` | `TestModelKeyedLock` under `-race` |
| Lost lock ownership stops the daemon | `daemon/daemon.go` | example tests only (`daemon_test.go`): one comparison on a timer |

### Data kept (conservation)

| Rule | Code | Checked by |
|---|---|---|
| Every byte a service prints reaches its log | `supervisor/adapters.go` | `TestPropertyPipeOutputKeepsEveryByte`, `TestPropertyCaptureFileKeepsEveryByte` (every cut in two and three) |
| Under burst, log chunks may be dropped and the log says so | `supervisor/engine_flow.go` `appendOutput` | nothing: deliberate, one counter |
| A log generation never names two files; an accepted append is in the log, with any write failing or the daemon dying | `manager/log_store.go` | `TestModelLogStore` |
| Paging a log gives it back whole, in whole characters | `manager/log_store.go` | `TestPropertyLogPaging` |
| A shared registry change is in memory and on disk, or in neither | `shared/registry.go` | `TestModelRegistry` |
| Editing the shared catalog keeps other recipes and the user's own keys | `shared/catalog_edit.go` | `TestModelCatalogEdits`, `TestPropertyCatalogWriter` |
| `state.json`: any content loads or is moved aside, never overwritten | `manager/state_store.go` | `FuzzStateFileLoad`, `state_store_test.go` |
| Writes are atomic (temp file, fsync, rename) | `fileio/fileio.go` | example tests only; power loss is not simulated |
| Shared remove deletes only the instance's own folders, and not attached data without `force` | `manager/shared_http.go`, `shared/registry.go` | `TestPropertyContains`, `TestPropertyFolderName`, `shared_delete_test.go`, `links_test.go` |
| An artifact install is verified, then renamed into place | `shared/install.go` | example tests (`install_test.go`, `download_failure_test.go`) |
| An update keeps a runnable command and window app at every moment | `updater/layout.go`, `updater/window.go` | `TestPropertyTheCommandIsNeverMissing`, `TestWindowIsNeverMissingDuringAnUpdate` |
| An update never downgrades, and keeps the old install on any failure | `updater/updater.go`, `updater/release.go` | `upgrade_test.go` (each failing step) |
| The window's folder list keeps every window's changes | `apps/hearth-gpui/src/store.rs` | `two_windows_against_a_plain_list`, `windows_changing_the_list_together_lose_nothing` |

### Permission

| Rule | Code | Checked by |
|---|---|---|
| Every `/v1` route needs the token and the protocol number | `manager/http.go` | `auth_test.go` (walks the route table) |
| Only an untampered, signed lock is treated as hearth's | `manager/lock.go` | `TestPropertyLockProof` |
| Signalling reaches the service's tree and nothing else | `supervisor/process_tree.go` | `TestPropertySignalScope`, `FuzzPsTables`, the lifecycle model |
| A restart signals only another daemon of this project | `supervisor/duplicates.go` | `TestPropertyDaemonSelection`, `FuzzDaemonCommandLine` |
| An unowned process is signalled only after confirmation | `supervisor`, `cli` | example tests (`engine_tests_b_test.go`, `cli`) |
| Secrets are masked in output and logs | `redact`, `hlog`, `cli/contract.go` | `TestPropertyURLPasswordNeverShows`, `TestPropertyURLWithoutPasswordIsUnchanged`; key names by example |

### Calculations and parsers

| Rule | Code | Checked by |
|---|---|---|
| A `hearth.json` is read whole or refused | `configfile/config_file.go` | `TestPropertyJSONCatalogIsReadWhole` |
| Durations are exact or refused | `configfile/config_file.go` | `TestPropertyDurations` |
| The other config fields | `configfile`, `catalog` | example tests only (`config_file_test.go`): each field has its own rule |
| The window reads groups, disabled and shared services and the runtime directory as the daemon does | `apps/hearth-gpui/src/catalog.rs`, `logbuf.rs` | `TestModelWindowFixtures` and `reads_what_the_daemon_reads` over `testdata/catalogs.json` |
| `{var}` templates | `render`, `catalog` | `TestPropertyTemplates` |
| `.env` quoting | `env/dotenv.go` | `TestPropertyDotenvQuoting`, `env_test.go` |
| Login shell environment, tailnet host, service URLs | `env/env.go`, `manager/service_urls.go`, `catalog` | example tests |
| Timestamps, both directions | `iso8601`, `store.rs` `format_unix` | `TestPropertyEveryDay` (years 1 to 9999), `every_day_is_written_as_its_date` |
| Shared port blocks: contiguous, free, inside the range | `shared/ports.go` | `TestPropertyPortBlocks` |
| Log pane: any output decodes without stopping the window; paging matches the file | `apps/hearth-gpui/src/logbuf.rs` | `any_output_decodes_into_whole_characters`, `paging_up_and_following_show_the_file_as_it_is` |
| Log pane: warning and error colouring | `levels.rs` | `any_lines_are_coloured_without_cutting_a_character`; which words count, by example |
| Command fingerprints (re-adoption) | `supervisor/fingerprint.go` | example tests and the adoption tests |
| CLI arguments, exit codes, JSON shapes | `cli`, `schema` | `contract_test.go`, `validate_test.go` (output against schema) |
| `doctor`, daemon log, starter catalog | `doctor`, `hlog`, `shared/starter.go` | example tests |

### Outside Go and the window

| Rule | Code | Checked by |
|---|---|---|
| Release steps: publish, release, install | `scripts/release.sh`, `.github/workflows/`, `install.sh` | nothing automatic: they need GitHub releases and a signed build |
| Shared recipe scripts | `scripts/catalog/` | `task catalog:smoke` by hand: downloads real services |
| Window screens and dialogs | `apps/hearth-gpui/src/main.rs`, `views.rs` | its own unit tests and the window bot (`bots/README.md`); not modelled |

## TLA+ models (`specs/`)


The models are hand-written from the Go code and are not generated from it. Each `*.before-*.cfg`
turns one fix off and TLC must find the counterexample; `*.after.cfg` turns all fixes on and must
hold. A change to the modelled code has to be carried into the model by hand.

| Model | Code | Invariants |
|---|---|---|
| `Operations` | `manager/operations.go` | one operation per `requestId`; operations on a service run in acceptance order |
| `Lifecycle` | `supervisor`, `manager` routes and reload | no row left in flight with nothing running; `stopped` means no process; a removed service leaves no process; an accepted stop completes |
| `LockClaim` | `manager/lock.go` | at most one owner of a runtime directory; a dead claimer never blocks the next one |
| `Leftovers` | `supervisor/engine_flow.go` `reapLeftovers` | a leader that exits leaves no child in its group; a group that reused the number is not signalled |
| `SharedCatalog` | `manager/shared_http.go` `syncCatalog` | smp's catalog ends equal to the registry; a catalog swap never stops a registered instance |
| `AutoRestart` | `supervisor/engine_flow.go` `onExit` | one process; a stopped service stays stopped; no respawn from an older run; the budget holds |

## What this does not prove

The models and tests search bounded spaces: the constants in each `.cfg`, and the sizes and seeds
written in each test. Nothing here is a proof about the Go or Rust code. The fake process table
stands in for the kernel in the lifecycle and restart tests. Log store failures are injected at
`FileIO` calls only, not at the rename or the append itself, and a lost write after power failure is
not modelled.

Known limits of the behaviour:

- Stop does not cancel an artifact install or an in-flight in-process shared attach.
- Children of a leader that exited while no daemon was watching stay running: after that long the
  group number may belong to someone else, so nothing is signalled and `stop` records `stopped`.
- A `readiness: exit` command and an `external` trigger keep what they leave in their group.
- A child forked by a TERM handler while an exited leader's leftovers are reaped is not re-scanned.
- The `Leftovers` model keeps a reused number's new leader alive. One that also exits at once,
  within the sampling instant, would not be recognised.
- A descendant that calls `setsid` or changes group after the process snapshot can escape a stop.
- A service whose command a sibling in the same directory also runs no longer reaps stray copies.
- SSE event order under concurrent publish (events only invalidate; `GET /v1/services` is the truth).
- A respawn pending when the daemon stops is lost: the row stays `failed`.
- The restart budget is refilled by reaching ready, not by a manual start.
- A duplicate key in `hearth.yaml` is not an error: the last one wins.
- Two shared recipes that pin the same port can both be registered.
- The window's log pane opens a line longer than one page in its middle.
- A `hearth.json` project shows no groups in the window, which reads only YAML.
- Bulk restart combined with kill-unowned, tailnet task rows after a crash, Docker adapters, and
  the `hearth-gpui` window.
