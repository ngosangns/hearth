#!/bin/sh
# Go coverage of the package tests plus the UAT binary, per package.
# Statement and block percentages (Go measures no branches; blocks are nearest).
# Fails when the total is below the floor in go/coverage-floor.
#   scripts/coverage.sh [output-dir]
set -eu
root="$(cd "$(dirname "$0")/.." && pwd)"
out="${1:-$(mktemp -d "${TMPDIR:-/tmp}/hearth-cover.XXXXXX")}"
mkdir -p "$out"
out="$(cd "$out" && pwd)"
rm -rf "$out/unit" "$out/uat" "$out/casts"
mkdir -p "$out/unit" "$out/uat" "$out/casts"
cd "$root/go"
go test -count=1 -cover -coverpkg=./... ./... -args -test.gocoverdir="$out/unit" >"$out/unit.log" 2>&1 || { tail -50 "$out/unit.log"; exit 1; }
HEARTH_UAT_COVERDIR="$out/uat" HEARTH_UAT_OUT="$out/casts" go test -tags uat -count=1 ./uat >"$out/uat.log" 2>&1 || { tail -50 "$out/uat.log"; exit 1; }
go tool covdata textfmt -i="$out/unit,$out/uat" -o "$out/profile.txt"
go tool covdata textfmt -i="$out/unit" -o "$out/unit.txt"
report() {
  # profile lines: file:range statements count. The same block can repeat.
  awk 'NR > 1 { n[$1] = $2; if ($3 > 0) hit[$1] = 1 }
    END {
      for (k in n) {
        f = k; sub(/:[^:]*$/, "", f); sub(/^github.com\/ngosangns\/hearth\/go\//, "", f); sub(/\/[^\/]*$/, "", f)
        s[f] += n[k]; b[f] += 1; S += n[k]; B += 1
        if (k in hit) { sh[f] += n[k]; bh[f] += 1; SH += n[k]; BH += 1 }
      }
      for (f in s) printf "%-28s %5.1f %5.1f\n", f, 100 * sh[f] / s[f], 100 * bh[f] / b[f]
      printf "~total %5.1f %5.1f\n", 100 * SH / S, 100 * BH / B
    }' "$1" | sort | sed 's/^~total/total                       /'
}
echo "package tests only            stmt block"
report "$out/unit.txt"
echo
echo "package tests + UAT binary    stmt block"
report "$out/profile.txt" | tee "$out/report.txt"
floor="$(cat coverage-floor)"
total="$(awk '$1 == "total" { print $2 }' "$out/report.txt")"
echo
echo "total statements $total, floor $floor; profile: $out/profile.txt"
awk -v t="$total" -v f="$floor" 'BEGIN { exit !(t + 0 >= f + 0) }' || { echo "coverage fell below the floor"; exit 1; }
