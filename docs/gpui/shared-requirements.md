# Hearth shared services: requirements

The Shared pane of `hearth-gpui` was specified and built on 2026-10-22; the full requirements and the
audit behind them are in this file's git history. How the pane must behave now is in
[sharp-edges.md](../sharp-edges.md) (workspace UI contract); the hearth side is
[shared-services.md](../shared-services.md).

## Purpose

Many workspaces need the same infrastructure: MongoDB, Redis, MinIO, Kafka, nginx. Without shared
services, each workspace runs its own copy. That costs memory and ports, and each copy needs its own
install.

Hearth solves this with one machine-wide pool:

- A workspace declares what it needs in `hearth.yaml` under `shared:` (for example `redis: "8.2.10"`).
- Hearth installs that exact `name@version` once into `~/.hearth/shared/` (no Docker, no Homebrew).
- One global daemon, `smp` (`hearth smp`), runs one instance per `name@version`.
- When a workspace starts its shared entry, Hearth *attaches* the workspace to the instance. Attach
  provisions a private resource for that workspace (database `h_<projectId>`, bucket
  `h-<projectId>`, topic, or nginx conf) and records the connection URL and env values.
- Stopping the workspace entry *detaches* it. The instance keeps running for other workspaces.
  `hearth manager stop` stops the instance when no workspace is attached any more.
  `remove` is the only delete.

Vocabulary used in the UI (one meaning each):

| Term | Meaning |
|---|---|
| Shared service | The feature as a whole. |
| Instance | One installed `name@version` in `~/.hearth/shared`, run by `smp`. |
| Recipe | A `name@version` the catalog can install. Not installed yet, or already installed. |
| Shared daemon | `smp`, the one process that runs all instances. |
| Attached workspace | A workspace that uses an instance, with its own database/bucket/topic. |
| Connection | The URL and env values a workspace uses to reach its part of the instance. |

## Left out on purpose

- Detaching one workspace from the pane (the workspace's own stop does it).
- Editing `hearth.yaml` from the pane.
- Cleaning up per-project resources inside an instance after a project moves or is renamed.
- Upgrading an instance in place: versions run side by side by design.

## Open questions

1. Should the window allow "Remove" on an instance in use at all (it passes `--force` after listing
   the workspaces), or only after those workspaces stop?
2. Should "Stop" on an instance in use stop it (it runs `hearth shared stop`), or detach first?
3. Should the Workspaces board link each `shared:` entry to its instance in the Shared pane?
4. Should opening the Shared pane start the shared daemon? (It does not.)
5. Is a "not in use for N days" hint useful?
