# Version and schema

`version` and `schema` identify the binary. They do not load a project catalog and they do not start a daemon.

## Sub-features

- `version-json` prints name, version, and schema version.
- `schema-json` prints the command list.

## How to get to it (user POV)

- Run `hearth version`.
- Run `hearth schema`.
- Run `hearth --help`. A bare `hearth` prints the same help page.

## Driving it with hearth

Preconditions:

- `HEARTH_BIN` or `go/hearth` exists.
- The working directory may be anywhere. No `hearth.yaml` is required.

- **Version.** Run `hearth version --json`. Exit code 0. `name` is `hearth`. `version` and `schemaVersion` are present.
- **Schema.** Run `hearth schema --json`. Exit code 0. The body lists commands. It is not an `error` object.
- **Help.** Run `hearth --help`. Exit code 0. Stdout contains `hearth-gpui` and `manager ensure`.

## Gotchas

- `go/hearth` built without `-X main.version` reports `0.0.0-dev`. That is still a valid identity. Compare it with the repo `VERSION` file only when the binary was stamped.
- `hearth tui` is an unknown command and exits 2. Do not treat help text that mentions a TUI as a live surface.
- `schema` describes the CLI contract. Service rows still come from `status`, not from the schema document.
