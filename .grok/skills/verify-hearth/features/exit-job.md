# Run a one-shot job

A one-shot job runs its command and then stops. Exit 0 leaves the row `succeeded`. The row stays `succeeded` after a later stop. The proof is the file the command wrote, plus the log line and the status row.

## Sub-features

- `exit-start` starts `job` and waits until it settles.
- `exit-marker` reads `marker.txt` from the project root.
- `exit-log` reads the service log.
- `exit-stop` stops the finished row and reads status again.

## How to get to it (user POV)

- Run `hearth --root <project> start job --wait`.
- Run `hearth --root <project> logs job`.
- Run `hearth --root <project> stop job`.
- In the window, choose the service row and use Start, then the log pane. A verification run does not drive that path. `features/window.md` says why.

## Driving it with hearth

Preconditions:

- `HEARTH_BIN` is unset, or it points at a `hearth` built from this checkout.
- No daemon for the temp root is running yet.
- `.grok/skills/verify-hearth/scripts/doctor.sh` prints `schemaVersion` and does not start a daemon.

- **Run the journey.** Execute the helper. Run `.grok/skills/verify-hearth/scripts/drive-exit-job.sh`. The last stdout line is `verified exit-job evidence=<dir>`.
- **Catalog.** The helper writes this file at the temp root.

```yaml
version: 1
services:
  job:
    run: { shell: "echo hearth-verify-ok > marker.txt; echo hearth-verify-ok; sleep 2" }
    readiness: { kind: exit }
```

- **Ensure.** The helper runs `hearth --root "$ROOT" manager ensure --json`. `ensure.json` in the evidence directory has `protocolVersion` 3 and no `token` field.
- **Start.** The helper runs `hearth --root "$ROOT" start job --wait --json`. Exit code 0.
- **Status.** The helper runs `hearth --root "$ROOT" status --json`. The `job` row has `actualState` `succeeded`.
- **Marker.** `marker.txt` in the temp root contains `hearth-verify-ok`. The evidence copy is `marker.txt`.
- **Log.** The helper runs `hearth --root "$ROOT" logs job --json`. The `data` string contains `hearth-verify-ok`.
- **Stop.** The helper runs `hearth --root "$ROOT" stop job --json`, then status again. `actualState` is still `succeeded`.
- **Daemon stop.** The helper then runs `hearth --root "$ROOT" manager stop --yes --json`. A following `manager status --json` exits 3. `ps` no longer shows the recorded pid.

## Gotchas

- `readiness: { kind: exit }` stays `running` until the process exits. It does not become `ready`. Assert `succeeded`, not `ready`.
- A shell that exits in a few milliseconds fails with `Unable to establish stable POSIX shell process identity`. The supervisor waits until the same `ps` row is still there after its 1 second settle. `sleep 2` keeps the process alive through that window. Do not drop the sleep to make the job look faster.
- Stopping a finished exit row succeeds and leaves `succeeded`. A stop that flips the row to `stopped` failed this journey.
- `manager ensure` masks the bearer token unless `--reveal`. Do not pass `--reveal`, and do not copy a raw ensure payload into the evidence directory.
- The helper deletes the temp root. Read `marker.txt` from the evidence directory after the script returns.
