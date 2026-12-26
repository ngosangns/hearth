# Doctor

`doctor` checks the host tools the daemon expects and validates the catalog in the resolved root. A missing tool fails the command, except `docker` or `tailscale` in a project that mentions neither. The service rows do not change.

## Sub-features

- `doctor-tools` reports `docker`, `tailscale`, `nc`, `ps`, and `sh`.
- `doctor-catalog` fails when the root has no loadable catalog.

## How to get to it (user POV)

- Run `hearth doctor` in a project directory.
- Run `hearth --root <project> doctor`.

## Driving it with hearth

Preconditions:

- The temp root contains a loadable `hearth.yaml`. The exit-job catalog is enough.
- The daemon for that root may be up or down. `doctor` does not require it.

- **Tools.** Run `hearth --root "$ROOT" doctor --json`. Exit code 0 when every check with `required` true is ok. The body has `ok` true and a `checks` array whose names include `platform`, `docker`, `tailscale`, `nc`, `ps`, and `sh`.
- **Missing catalog.** Run `hearth --root "$EMPTY" doctor --json` on an empty directory. Exit code is non-zero. Stdout is an `error` object. No daemon is running afterward for that empty directory.

## Gotchas

- Exit code 5 means a check failed. The JSON body is still the doctor report, not the `{"error":…}` shape used by other commands.
- A red `docker` or `tailscale` check is a host fact. Do not install either tool to make the run green.
- `doctor` does not prove a service is ready. Use `status` for that.
