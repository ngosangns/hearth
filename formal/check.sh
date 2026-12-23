#!/usr/bin/env bash
# All formal checks: TLA+ models, then the model-based, property and regression
# tests under the race detector, then each fuzz target for FUZZTIME (default 20s).
# HEARTH_FORMAL_SEED / HEARTH_FORMAL_RUNS widen the random exploration.
set -euo pipefail
root="$(cd "$(dirname "$0")/.." && pwd)"

"$root/formal/run-specs.sh"
cd "$root/go"
go test -race -count=1 -run 'Model|Property|Regression' ./internal/...
for target in \
  FuzzPsTables:./internal/supervisor \
  FuzzDaemonCommandLine:./internal/supervisor \
  FuzzStateFileLoad:./internal/manager; do
  go test -count=1 -run '^$' -fuzz "^${target%%:*}\$" -fuzztime "${FUZZTIME:-20s}" "${target#*:}"
done
