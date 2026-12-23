# Formal checks

```bash
task formal                 # everything below (Java 11+ and Go)
formal/run-specs.sh         # TLA+ only
HEARTH_FORMAL_SEED=7 HEARTH_FORMAL_RUNS=400 task formal   # wider random run
FUZZTIME=5m task formal     # longer fuzzing
```

The `formal` job in `.github/workflows/ci.yml` runs the same script. A model run costs about
0.4 s, and the default `go test` timeout bounds how many fit in one invocation.

## TLA+ models (`specs/`)

The models are hand-written from the Go code and are not generated from it. Each `*.before-*.cfg`
turns one fix off and TLC must find the counterexample; `*.after.cfg` turns all fixes on and must
hold. A change to the modelled code has to be carried into the model by hand.

| Model | Code | Invariants |
|---|---|---|
| `Operations` | `manager/operations.go` | one operation per `requestId`; operations on a service run in acceptance order |
| `Lifecycle` | `supervisor`, `manager` routes and reload | no row left in flight with nothing running; `stopped` means no process; a removed service leaves no process; an accepted stop completes |
| `LockClaim` | `manager/lock.go` | at most one owner of a runtime directory; a dead claimer never blocks the next one |

## Tests tied to the real code

| Test | What it holds |
|---|---|
| `supervisor/model_test.go` | random start, stop, restart, crash, fork, daemon-restart and adoption sequences against a fake process table: bystanders survive, one service's operation never kills another's process, a successful stop leaves the pid dead, `ready` rows have a live identity, no row stays in flight |
| `supervisor/property_test.go` `TestPropertySignalScope` | random process trees: signalling reaches every tree member, and outside the tree only groups the tree leads |
| `FuzzPsTables` | a tree holds only pids in the table and only from a leader with the recorded start time |
| `FuzzDaemonCommandLine` | only a hearth daemon command line is read as one, and its root comes from that line |
| `FuzzStateFileLoad` | any `state.json` loads without panic; accepted rows round-trip; a rejected file is moved aside, not overwritten |
| `TestRegression*` | one per bug found (`supervisor/regression*_test.go`, `manager/regression_test.go`) |

## Not covered

- Stop does not cancel an artifact install or an in-flight in-process shared attach.
- A descendant that calls `setsid` or changes group after the process snapshot can escape a stop.
- A service whose command a sibling in the same directory also runs no longer reaps stray copies.
- SSE event order under concurrent publish (events only invalidate; `GET /v1/services` is the truth).
- Bulk restart combined with kill-unowned, tailnet task rows after a crash, Docker adapters, and
  the `hearth-gpui` window.
