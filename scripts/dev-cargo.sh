#!/bin/sh
# Development builds: Forge (https://github.com/0xtlt/forge) when it is
# installed, plain Cargo otherwise. Releases, CI and installs keep using Cargo.
#
#   scripts/dev-cargo.sh build|run|test|check [cargo args]
#
# Forge gets its own target folder, target-forge/, because mixing the two tools
# in one folder rebuilds shared crates. HEARTH_NO_FORGE=1 forces Cargo.
set -eu

# Other tools are also called `forge`; --forge-version is this one's.
if [ -z "${HEARTH_NO_FORGE:-}" ] && forge --forge-version >/dev/null 2>&1; then
  CARGO_TARGET_DIR=target-forge exec forge "$@"
fi
exec cargo "$@"
