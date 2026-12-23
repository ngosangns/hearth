# Project daemon

Each project root has one daemon. `manager ensure` starts it or returns the one already running. `manager status` reports the pid and port. `manager stop --yes` asks that daemon to shut down with mode `stop-services`, which stops the services the daemon owns, and then waits until the daemon pid is gone.

## Sub-features

- `manager-ensure` starts a daemon for a temp root.
- `manager-status` reads pid, port, and `protocolVersion`.
- `manager-stop` stops that daemon and checks the pid is gone.

## How to get to it (user POV)

- Run `hearth --root <project> manager ensure`.
- Run `hearth --root <project> manager status`.
- Run `hearth --root <project> manager stop --yes`.
- In the window, the daemon control sits on the workspace. Drive it only through `features/window.md` when the Dev socket is already up.

## Driving it with hearth

Preconditions:

- The temp root contains the catalog from `features/exit-job.md`.
- `.grok/skills/verify-hearth/scripts/doctor.sh` has already accepted the binary.

- **Ensure.** Run `hearth --root "$ROOT" manager ensure --json`. Exit code 0. The JSON has `protocolVersion` 3, `root`, `port`, and `runtimeDirectory`. Drop `token` before saving the body.
- **Doctor.** Run `.grok/skills/verify-hearth/scripts/doctor.sh --root "$ROOT"`. The line contains `alive=yes` and the same root.
- **Status.** Run `hearth --root "$ROOT" manager status --json`. `pid` matches the doctor line and `protocolVersion` is 3.
- **Stop.** Run `hearth --root "$ROOT" manager stop --yes --json`. Then `ps -p <pid>` finds no process. A second `manager status --json` exits 3.

The exit-job helper performs ensure and stop around the job. Use this file when the claim under test is the daemon itself.

## Gotchas

- Off a terminal, `manager stop` without `--yes` exits 6 with `needs-confirm`. The helper passes `--yes` because the temp root is the confirmation.
- `manager restart` reaps other daemons for the same root. Do not use it in a verification run.
- Signal only a pid whose command line contains the temp root. A recycled pid fails the run.
- `GET /healthz` on the daemon port is liveness for the daemon. It is not a service readiness probe.
