#!/usr/bin/env bash
# Create and edit the local shared catalog. No project hearth.yaml is required,
# and this does not start smp.
# get masks secrets unless --reveal. Replacing a recipe, and remove, need --yes.
# Never pass --reveal unless the user asked for the value.
set -euo pipefail

if [[ $# -eq 0 ]]; then
  echo "usage: catalog.sh path|init|validate|get|set|remove ..." >&2
  exit 2
fi

HEARTH_BIN="${HEARTH_BIN:-$HOME/.local/bin/hearth}"
if [[ ! -x "$HEARTH_BIN" ]]; then
  echo "hearth skill: binary not found or not executable: $HEARTH_BIN (set HEARTH_BIN)" >&2
  exit 127
fi

exec "$HEARTH_BIN" shared catalog "$@"
