# Window

`hearth-gpui` is the workspace window. A Dev build exposes a control socket. `ns-dev hearth` can read state and take an offscreen screenshot. Release builds have no socket.

Switching panes and selecting a service act on the window the user already has open. A verification run does not do that.

## Sub-features

- `window-ping` checks the socket.
- `window-state` reads the current screen without changing it.
- `window-shot` writes a PNG of the current view.

## How to get to it (user POV)

- Open the Hearth window and choose a workspace in the sidebar.
- Choose the shared pane in the sidebar.
- Choose a service row to open its log.

## Driving it with hearth

Preconditions:

- `ns-dev hearth ping --json` already exits 0.
- Do not run `task dev:install:hearth` and do not launch the app when the ping fails. Record the ping's exit code and stop this feature.

- **Ping.** Run `ns-dev hearth ping --json`. A current Dev build reports protocol 1.
- **State.** Run `ns-dev hearth state --json`. The body has `screen`, `selection`, and `busy`. `screen` is `workspaces` or `shared`. `selection` is the workspace index and path, or null. `services` is a count, not the service list.
- **Shot.** Run `ns-dev hearth shot /tmp/hearth-verify-evidence/<run-id>/window.png`. The file is a PNG. Leave it in the evidence directory.
- **Do not switch panes.** `ns-dev hearth pane name=shared` calls `set_pane`, which runs `hearth shared list --json --reveal`, `shared installed --json --reveal`, and `shared status --json --reveal`. That reads the user's catalog with `--reveal` and talks to the user's smp. `pane name=workspaces` can call `hearth --root <open workspace> manager reload` when the catalog file changed.
- **Do not select a service.** `ns-dev hearth service id=<id>` opens the log of a service in the workspace already on screen. It does not target the temp root from the exit-job journey.

## Gotchas

- `ns-dev` does not raise the window or move the pointer. A shot can succeed while the window is covered.
- The socket is absent on a release build. Exit 3 from `ns-dev` means this feature is unreachable until a Dev build is already running.
- Service rows on screen come from `GET /v1/services`. The dev-channel `services` field is only a count.
- `mock` paints one row in memory and runs no CLI command. Do not use it as proof of a service state.
