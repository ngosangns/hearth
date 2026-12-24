# Shared catalog

`shared list` prints recipes from the local file `~/.hearth/shared/catalog.json`. It does not start smp or fetch, and it does not rewrite an existing file; a missing catalog or packaging script is written from the starter the binary ships. `shared status` reads instances from a running smp and exits 3 when smp is down.

A verification run does not execute either command, and it does not run `hearth shared catalog`. `shared list` reads the user's catalog. `shared catalog init` would create that file. `shared status` talks to the user's smp.

## Sub-features

- `shared-list` prints recipe names from the local catalog file.
- `shared-status` reads instances only when smp is already up, and exits 3 when it is not.

## How to get to it (user POV)

- Run `hearth shared list`.
- Run `hearth shared status`.
- In the window, choose the shared pane. That pane runs the list with `--reveal`. Do not drive it from a verification run. See `features/window.md`.

## Driving it with hearth

Preconditions:

- Do not run these commands to make the map look covered.
- Do not run `hearth shared ensure`.
- Do not pass `--reveal`.

- **List, not run here.** `hearth shared list` reads `~/.hearth/shared/catalog.json` through `LocalCatalog.Document` (`go/internal/shared/remote.go`). It does not fetch, and it writes only missing starter files. Exit code 0 and text stdout are one line per recipe name and its versions. An unreadable or invalid file exits 3 and names the path. Leave this command unrun: it prints the user's catalog.
- **Status, not run here.** `hearth shared status --json` uses the live smp when one is already running. When smp is down the exit code is 3 and the message says smp is not running. The hint says `hearth shared ensure`. Do not follow that hint in a verification run. `shared ensure` starts the user's smp.

## Gotchas

- `shared ensure` starts smp. It is not a read.
- `hearth shared catalog` reads or writes the user's catalog file. Leave `path`, `validate`, `get`, `init`, `set`, and `remove` unrun. `init` creates the file when it is missing.
- `shared attach`, `install`, `start`, `stop`, `detach`, and `remove` change instances other projects may be using. This map does not drive them.
- `shared status` does not fall back to a healthy empty list when smp is down. Exit 3 is the observation.
- `HEARTH_SHARED_CATALOG` is a filesystem path that replaces `~/.hearth/shared/catalog.json` for that process. A URL is rejected. `HEARTH_SHARED_CATALOG_URL` and `catalog-url` are not read.
- Text `shared list` and JSON `shared list` share `Document`. Neither form rewrites an existing catalog file. JSON masks secrets unless `--reveal`.
