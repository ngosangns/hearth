#!/bin/bash
# Isolated proof for the exit-job feature. Creates a temp project, starts
# its daemon, runs the job, writes evidence, then stops only that daemon.
set -euo pipefail

script_dir=$(cd "$(dirname "$0")" && pwd)
repo=$(cd "$script_dir/../../../.." && pwd)
run_id=${HEARTH_VERIFY_RUN_ID:-$(date -u +%Y%m%dT%H%M%SZ)-$$}
evidence=${HEARTH_VERIFY_EVIDENCE:-/tmp/hearth-verify-evidence/$run_id}
root=""
pid=""
bin=""
cleaned=0
stopped=0
ensure_raw=""

run_to() {
	local seconds="$1" outfile="$2"
	shift 2
	python3 -c '
import subprocess, sys
seconds = float(sys.argv[1])
out = sys.argv[2]
cmd = sys.argv[3:]
try:
    result = subprocess.run(cmd, timeout=seconds, capture_output=True)
except subprocess.TimeoutExpired as exc:
    open(out, "wb").write(exc.stdout or b"")
    open(out + ".err", "wb").write((exc.stderr or b"") + b"\ntimeout\n")
    sys.exit(124)
open(out, "wb").write(result.stdout)
open(out + ".err", "wb").write(result.stderr)
sys.exit(result.returncode)
' "$seconds" "$outfile" "$@"
}

strip_token() {
	python3 -c '
import json, sys
doc = json.load(open(sys.argv[1]))
doc.pop("token", None)
json.dump(doc, open(sys.argv[2], "w"))
' "$1" "$2"
}

fail() {
	printf 'drive-exit-job: %s\n' "$1" >&2
	exit 1
}

stop_daemon() {
	if [[ "$stopped" -eq 1 || -z "$root" || -z "$bin" ]]; then
		return 0
	fi
	stopped=1
	if [[ ! -s "$evidence/manager-stop.json" ]]; then
		run_to 30 "$evidence/manager-stop.json" "$bin" --root "$root" manager stop --yes --json || true
	fi
	if [[ -n "$pid" ]] && ps -p "$pid" >/dev/null 2>&1; then
		command=$(ps -p "$pid" -o command= || true)
		case "$command" in
		*"$root"*)
			kill -TERM "$pid" 2>/dev/null || true
			sleep 1
			if ps -p "$pid" >/dev/null 2>&1; then
				command=$(ps -p "$pid" -o command= || true)
				case "$command" in
				*"$root"*) kill -KILL "$pid" 2>/dev/null || true ;;
				*) fail "pid $pid changed before SIGKILL" ;;
				esac
			fi
			;;
		*)
			fail "pid $pid is alive and its command does not contain the temp root"
			;;
		esac
	fi
}

cleanup() {
	local status=$?
	if [[ "$cleaned" -eq 0 ]]; then
		cleaned=1
		mkdir -p "$evidence"
		if [[ -n "$ensure_raw" ]]; then
			rm -f "$ensure_raw"
		fi
		stop_daemon || true
		if [[ -n "$root" && -d "$root" ]]; then
			rm -rf "$root"
		fi
	fi
	if [[ "$status" -eq 0 ]]; then
		test -s "$evidence/status.json"
		test ! -d "$root"
	fi
	exit "$status"
}
trap cleanup EXIT

mkdir -p "$evidence"
version_ok() {
	local candidate=$1
	local probe=$evidence/version-probe.json
	[[ -x "$candidate" ]] || return 1
	"$candidate" version --json >"$probe" 2>"$probe.err" || return 1
	python3 -c 'import json,sys; doc=json.load(open(sys.argv[1])); assert doc.get("name")=="hearth"' "$probe"
}

if [[ -n "${HEARTH_BIN:-}" ]]; then
	bin=$HEARTH_BIN
	version_ok "$bin" || fail "HEARTH_BIN does not print a hearth version document"
elif version_ok "$repo/go/hearth"; then
	bin=$repo/go/hearth
else
	(cd "$repo/go" && CGO_ENABLED=0 go build -o hearth ./cmd/hearth)
	bin=$repo/go/hearth
	version_ok "$bin" || fail "built go/hearth does not print a hearth version document"
fi

run_to 20 "$evidence/version.json" "$bin" version --json
python3 -c '
import json, sys
doc = json.load(open(sys.argv[1]))
assert doc["name"] == "hearth", doc
assert "version" in doc and "schemaVersion" in doc
' "$evidence/version.json"

workspace_file=$evidence/missing-workspaces.json
HEARTH_WORKSPACE_FILE=$workspace_file "$bin" workspaces list --json >"$evidence/workspaces.json"
python3 -c '
import json, sys
doc = json.load(open(sys.argv[1]))
assert doc == {"workspaces": []}, doc
' "$evidence/workspaces.json"

root=$(mktemp -d "${TMPDIR:-/tmp}/hearth-verify-root.XXXXXX")
# The daemon's command line carries the resolved path; on macOS TMPDIR is a symlink.
root=$(cd "$root" && pwd -P)
cat >"$root/hearth.yaml" <<'YAML'
version: 1
services:
  job:
    run: { shell: "echo hearth-verify-ok > marker.txt; echo hearth-verify-ok; sleep 2" }
    readiness: { kind: exit }
YAML

ensure_raw=$(mktemp)
if ! run_to 60 "$ensure_raw" "$bin" --root "$root" manager ensure --json; then
	fail "manager ensure failed"
fi
strip_token "$ensure_raw" "$evidence/ensure.json"
rm -f "$ensure_raw"
ensure_raw=""
python3 -c '
import json, sys
doc = json.load(open(sys.argv[1]))
assert "token" not in doc, "token field remained"
assert doc.get("protocolVersion") == 3, doc
assert doc.get("root"), doc
' "$evidence/ensure.json"

doctor_ok=0
for _ in 1 2 3 4 5 6 7 8 9 10; do
	if HEARTH_BIN=$bin "$script_dir/doctor.sh" --root "$root" >"$evidence/doctor.txt"; then
		doctor_ok=1
		break
	fi
	sleep 0.5
done
[[ "$doctor_ok" -eq 1 ]] || fail "doctor did not accept the daemon"
pid=$(sed -n 's/.*pid=\([0-9][0-9]*\).*/\1/p' "$evidence/doctor.txt")
[[ -n "$pid" ]] || fail "doctor did not print a pid"

run_to 30 "$evidence/doctor.json" "$bin" --root "$root" doctor --json || true

if ! run_to 60 "$evidence/start.json" "$bin" --root "$root" start job --wait --json; then
	fail "start failed, see start.json"
fi
run_to 20 "$evidence/status.json" "$bin" --root "$root" status --json
python3 -c '
import json, sys
doc = json.load(open(sys.argv[1]))
job = next(row for row in doc["services"] if row["serviceId"] == "job")
assert job["actualState"] == "succeeded", job
' "$evidence/status.json"

marker=$root/marker.txt
[[ -f "$marker" ]] || fail "marker.txt was not written"
grep -F "hearth-verify-ok" "$marker" >/dev/null || fail "marker.txt has the wrong text"
cp "$marker" "$evidence/marker.txt"

run_to 20 "$evidence/logs.json" "$bin" --root "$root" logs job --json
python3 -c '
import json, sys
doc = json.load(open(sys.argv[1]))
assert "hearth-verify-ok" in doc.get("data", ""), doc
' "$evidence/logs.json"

run_to 30 "$evidence/stop.json" "$bin" --root "$root" stop job --json
run_to 20 "$evidence/status-after-stop.json" "$bin" --root "$root" status --json
python3 -c '
import json, sys
doc = json.load(open(sys.argv[1]))
job = next(row for row in doc["services"] if row["serviceId"] == "job")
assert job["actualState"] == "succeeded", job
' "$evidence/status-after-stop.json"

if ! run_to 30 "$evidence/manager-stop.json" "$bin" --root "$root" manager stop --yes --json; then
	fail "manager stop failed"
fi
if run_to 20 "$evidence/manager-status-after-stop.json" "$bin" --root "$root" manager status --json; then
	fail "manager status succeeded after stop"
fi
python3 -c '
import json, sys
doc = json.load(open(sys.argv[1]))
err = doc.get("error") or {}
assert err.get("exit") == 3, doc
' "$evidence/manager-status-after-stop.json"
if ps -p "$pid" >/dev/null 2>&1; then
	fail "daemon pid $pid still alive after stop"
fi
stopped=1
pid=""

printf 'verified exit-job evidence=%s\n' "$evidence"
