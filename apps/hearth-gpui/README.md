# hearth-gpui

Hearth uses the saved workspace file (`HEARTH_WORKSPACE_FILE` overrides the path). Its sidebar has two tabs, Workspaces and Shared. On Shared, the sidebar lists installed instances and catalog recipes, and the center shows the one you select. It can add, trust, forget, and refresh a folder, and it reads `status`, `urls`, `logs`, `manager status`, and `shared list` / `shared installed`. Start, stop, restart, group actions, reclaim, and daemon or shared lifecycle commands go to the hearth CLI, after a confirmation where the action is destructive. Refresh never runs `manager ensure`.

The window links the shared chrome crate `ns-ui` from the `ns-gpui` repo and calls the installed `hearth` CLI. Build and install the Dev app with `task dev:install` at the repository root; run it from cargo with `cargo run --release` in this directory. Dev control (`ns-dev hearth …`) is described in `ns-gpui/docs/dev-channel.md`.

![Hearth: Workspaces sidebar, demo workspace services and the log pane](../../docs/screenshots/hearth-gpui.png)

Hearth: the left sidebar switches between Workspaces and Shared. The Daemon row starts with a status tag (Running, Stopped, or Working while a command runs); hovering it shows the state and the daemon note. Services are grouped by each service's `group:` field with per-group and per-service actions. The selected service's log is on the right from 1100 wide; in a narrower window it replaces the list until Back. Settings (updates, hide disabled, light appearance) is a page, and ⌘K opens the command palette. More in the [hearth README](https://github.com/ngosangns/hearth#readme).
