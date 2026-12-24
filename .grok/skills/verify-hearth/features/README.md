# Hearth verification map

This directory is the maintained source for verifying the user-facing behavior of Hearth. Read this index, then use the matching feature file as the recipe.

The product a person runs is the `hearth` binary and the `hearth-gpui` window. The binary talks to a per-project daemon over loopback HTTP. The window is a client of that daemon. Shared services use a second daemon, `hearth smp`, rooted at `~/.hearth/shared`.

## Baseline preconditions

- Build or reuse `go/hearth` from this checkout. Set `HEARTH_BIN` when you already have that executable.
- Give every mutating command a temp project from `mktemp -d`. Pass it with `--root`.
- Set `HEARTH_WORKSPACE_FILE` to a path under the evidence directory when you list workspaces.
- Run `.grok/skills/verify-hearth/scripts/doctor.sh` and require `name` `hearth`. After `manager ensure`, run it again with `--root` and require a live pid whose command line contains that root.
- Never drive a daemon this run did not start. Never point `--root` at the user's own project.

## Driving conventions

- Start every recipe from the baseline unless its preconditions say otherwise.
- Treat every command as literal. Keep the flags and the service id unchanged.
- Prefer `hearth --root <temp> … --json`. Read `actualState` from `status --json`.
- Do not pass `--reveal`, `--kill-unowned`, or `--dry-run` during a proof. `--dry-run` does not contact the daemon, so it cannot prove a start.
- Restore nothing in the user's home directory. Delete only the temp root. Leave the evidence directory in place.

## Proof and skip reporting

- Capture the command and the resulting state, not only the exit code.
- CLI proof includes the command, stdout, stderr, and the exit code.
- A job that writes a file is proved by reading that file after the process exits.
- Record the feature id and the entry point with every artifact.
- Report an unreachable path with the command you ran and the unmet precondition.
- Do not report a skipped entry point as verified through a different path.

## Feature entry contract

Each feature file starts with an H1 and one paragraph. It then uses these four H2 sections, in order.

1. `Sub-features` lists short ids.
2. `How to get to it (user POV)` lists every user entry point.
3. `Driving it with hearth` starts with `Preconditions:` and pairs each action with a command and an observable result.
4. `Gotchas` lists traps that waste a run.

## Features

- [Run a one-shot job](./exit-job.md) covers ensure, start, the marker file, logs, and stop of a finished `readiness: exit` service. This is the journey the helper script runs.
- [Project daemon](./manager.md) covers ensure, status, and stop for one temp root.
- [Version and schema](./version.md) covers `version` and `schema` with no project catalog.
- [Doctor](./doctor.md) covers host-tool checks against a temp catalog.
- [Workspace list](./workspaces.md) covers `workspaces list` against `HEARTH_WORKSPACE_FILE`.
- [Window](./window.md) covers the `hearth-gpui` panes when a Dev socket is already up.
- [Shared catalog](./shared-read.md) records `shared list` and `shared status`. A verification run does not execute them, and it does not run `shared catalog`.

## Commands this map does not drive

These commands act on the user's machine or on a daemon this run does not own. A verification run reports them as not driven.

- `hearth update` downloads a release and swaps `~/.local/bin/hearth`.
- `hearth skill install` writes the operations skill under `~/.agents/skills/hearth`.
- `hearth cleanup` deletes runtime state for the resolved root.
- `hearth manager restart` and `hearth manager reload` restart or swap the daemon for that root.
- `hearth shared ensure`, `attach`, `detach`, `install`, `start`, `stop`, and `remove` start or change smp and its instances.
- `hearth shared catalog` reads or writes the user's `~/.hearth/shared/catalog.json`. `init` creates the file when it is missing.
- `hearth start --kill-unowned` signals a process that is not the daemon's child.
- `hearth events --follow` holds a stream open. `status` is the state check. The stream is not the source of the service row.
- `hearth daemon` and `hearth smp` are the foreground processes `ensure` spawns. Drive them through `manager` and `shared` commands.
