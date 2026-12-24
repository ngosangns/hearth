---
name: verify-hearth
description: >
  Drive an isolated Hearth project and prove CLI behavior. Use for /verify-hearth,
  "verify hearth", "prove a hearth feature", or before claiming a daemon, service,
  workspace list, or hearth-gpui change works. Does not start the user's real
  project daemons or smp.
---

# Verify Hearth

Prove one user-facing path against a project this run created. The feature map in `features/` is the list of paths. Read `features/README.md` before driving.

The binary under test is this checkout. Set `HEARTH_BIN` to an executable, or leave it unset and the helper builds `go/hearth`. Do not call `~/.local/bin/hearth` and do not run `task install`.

## Launch

From the repo root:

```bash
.grok/skills/verify-hearth/scripts/drive-exit-job.sh
```

The script builds `go/hearth` when `HEARTH_BIN` is unset and `go/hearth` is missing or its `version --json` is not a hearth version document. A stale `go/hearth` that still requires a catalog is rebuilt from this checkout. It creates a temp project whose only service is `job`, with `readiness: { kind: exit }`. The shell writes `marker.txt`, prints the same line, and sleeps 2 seconds so the daemon can record the process. It then runs `manager ensure`, `doctor`, `start job --wait`, `logs`, and `stop`. Ready means `status --json` reports `actualState` `succeeded` and `marker.txt` contains `hearth-verify-ok`. A daemon that only answers `manager status` is not ready.

Two runs can proceed at once. Each run uses its own temp root and its own evidence directory. Do not reuse a root from another run.

There is no long-lived server to keep. The script stops the daemon it started before it returns.

## Doctor

Binary only, before any daemon:

```bash
.grok/skills/verify-hearth/scripts/doctor.sh
```

Exit 0 prints one line, `binary`, `version`, and `schemaVersion`. It does not start a daemon and it does not read the user's workspace file.

Instance, after `manager ensure` on a root this run created:

```bash
.grok/skills/verify-hearth/scripts/doctor.sh --root "$ROOT"
```

Exit 0 requires `manager status --json` to show `protocolVersion` 3 and a live pid whose command line contains that root. Any other pid is a failure. Do not continue the drive.

## Drive

Run the helper for the exit-job journey. For any other feature, open its file and run the commands there against a root this run created.

```bash
.grok/skills/verify-hearth/scripts/drive-exit-job.sh
```

The script's stdout is one summary line and the evidence path. The JSON files in that directory are the proof.

Do not pass `--reveal`. Do not pass `--kill-unowned`. Do not point `--root` at a checkout the user develops. Do not run `shared ensure`, `manager restart`, `update`, or `skill install`.

The window is a second surface. When `ns-dev hearth ping --json` already succeeds, the only commands this skill drives are `state` and `shot`. Do not run `pane`, `service`, or `workspace`. Those act on the window the user already has open. Details are in `features/window.md`.

Do not run `shared list`, `shared catalog`, or `shared status` in a verification run. `shared list` reads the user's `~/.hearth/shared/catalog.json`. `shared catalog init` would create that file. `shared status` talks to the user's smp. Details are in `features/shared-read.md`.

## Evidence

The script sets `HEARTH_VERIFY_EVIDENCE` when you pass it. Otherwise it writes `/tmp/hearth-verify-evidence/<run-id>/`.

A passing run leaves these files there:

- `version.json` from `hearth version --json`
- `workspaces.json` from a list against a missing file
- `ensure.json` with the `token` field removed
- `doctor.json`
- `status.json` after start, with `job.actualState` equal to `succeeded`
- `logs.json` whose `data` contains `hearth-verify-ok`
- `marker.txt`, the file the job wrote
- `status-after-stop.json`, still `succeeded`

Capture the command and the resulting state. The marker file is the side effect. `status` after `stop` shows that stopping a finished exit job leaves `succeeded`.

Mocks are not used. The script does not pass `--dry-run`.

## Cleanup

The script always runs cleanup, including after a failed step. Cleanup runs `hearth --root "$ROOT" manager stop --yes` for that root only. If the recorded pid is still alive and its command line contains `$ROOT`, the script sends `SIGTERM` to that pid, then `SIGKILL`. It reads the command line again before `SIGKILL`. A pid whose command line does not contain the root is left alone. It then deletes the temp project. The raw `manager ensure` payload stays in a temp file outside the evidence directory, and cleanup deletes that file even when ensure fails.

Cleanup does not delete the evidence directory. After a passing run the script checks that `status.json` is still there and that the temp root is gone.

If you drove by hand, run the same stop, confirm the pid is gone, delete only that root, and leave the evidence directory.

## Helpers

- `.grok/skills/verify-hearth/scripts/doctor.sh` checks the binary, or a root when you pass `--root`.
- `.grok/skills/verify-hearth/scripts/drive-exit-job.sh` launches, drives the exit job, writes evidence, and cleans up.

Both scripts are executable. Run them from any working directory.

When the map and the app disagree, fix the map or report a product bug. Do not change a journey so a broken run looks green. `/maintain-verification-skill` is the pass that rechecks this map after the product changes.
