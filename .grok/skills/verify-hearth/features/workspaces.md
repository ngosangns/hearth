# Workspace list

The window remembers project folders in a JSON file. The CLI reads that file and does not create it. A missing file is an empty list.

## Sub-features

- `workspaces-empty` lists a path that does not exist.
- `workspaces-row` lists one row from a file this run wrote.

## How to get to it (user POV)

- Run `hearth workspaces list`.
- In the window, open the workspaces pane. Drive that pane only when `features/window.md` says the Dev socket is already up.

## Driving it with hearth

Preconditions:

- `HEARTH_WORKSPACE_FILE` points at a path under `/tmp` or the evidence directory.
- The command is not pointed at `~/Library/Application Support/HearthApp/workspaces.json`.

- **Missing file.** Set `HEARTH_WORKSPACE_FILE` to a path that does not exist. Run `hearth workspaces list --json`. Exit code 0. Stdout is `{"workspaces":[]}`.
- **One row.** Write a one-element JSON array to that path, with `id`, `path`, `trusted`, and `addedAt`. Run `hearth workspaces list --json` again. The array has that `id` and the same `path`. The file is unchanged.

## Gotchas

- Unset `HEARTH_WORKSPACE_FILE` reads the real HearthApp file. Do not do that in a verification run.
- `workspaces list` does not start a daemon and does not trust a folder. Trust is a window action with a confirmation.
- A file that is not a JSON array makes the command exit 4. That is a bad file, not an empty list.
