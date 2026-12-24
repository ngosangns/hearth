#!/bin/bash
# Read-only check. With no --root, print the binary identity.
# With --root, require a live daemon for that project whose command line
# contains the root. Never starts a daemon and never prints a token.
set -euo pipefail

ROOT=""
while [[ $# -gt 0 ]]; do
	case "$1" in
	--root)
		ROOT="${2:-}"
		shift 2
		;;
	*)
		printf 'usage: doctor.sh [--root PATH]\n' >&2
		exit 2
		;;
	esac
done

script_dir=$(cd "$(dirname "$0")" && pwd)
repo=$(cd "$script_dir/../../../.." && pwd)

if [[ -n "${HEARTH_BIN:-}" ]]; then
	bin=$HEARTH_BIN
elif [[ -x "$repo/go/hearth" ]]; then
	bin=$repo/go/hearth
else
	printf 'doctor: no binary. Set HEARTH_BIN or build go/hearth.\n' >&2
	exit 1
fi

version_json=$("$bin" version --json)
parsed=$(printf '%s' "$version_json" | python3 -c '
import json, sys
doc = json.load(sys.stdin)
if doc.get("name") != "hearth":
    sys.exit("version name is not hearth")
print("%s %s" % (doc["version"], doc["schemaVersion"]))
')
version=${parsed%% *}
schema=${parsed#* }
printf 'binary=%s version=%s schemaVersion=%s\n' "$bin" "$version" "$schema"

if [[ -z "$ROOT" ]]; then
	exit 0
fi

status_json=$("$bin" --root "$ROOT" manager status --json)
pid=$(printf '%s' "$status_json" | python3 -c '
import json, sys
doc = json.load(sys.stdin)
if doc.get("protocolVersion") != 3:
    sys.exit("protocolVersion is not 3")
pid = doc.get("pid")
if not isinstance(pid, int) or pid <= 1:
    sys.exit("pid is missing")
print(pid)
')

if ! ps -p "$pid" >/dev/null 2>&1; then
	printf 'doctor: pid %s is not alive\n' "$pid" >&2
	exit 1
fi
command=$(ps -p "$pid" -o command=)
case "$command" in
*"$ROOT"*) ;;
*)
	printf 'doctor: pid %s command does not contain the root\n' "$pid" >&2
	exit 1
	;;
esac
printf 'root=%s pid=%s alive=yes\n' "$ROOT" "$pid"
