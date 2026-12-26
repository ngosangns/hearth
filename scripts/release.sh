#!/usr/bin/env bash
# Release hearth: the command and the window app, in one go.
#
#   usage: scripts/release.sh X.Y.Z      (or: task release -- X.Y.Z)
#
# 1. The Publish workflow bumps VERSION, runs the whole CI, tags, and makes a
#    draft release with the command and this version's CHANGELOG.md section.
# 2. ns-gpui's scripts/release-app.sh builds the window here, adds it to the
#    draft and publishes the release.
# Stopped or failed halfway: run it again with the same version. A tag that
# exists is not made twice, and a published release is never changed.
#
# Needs a Mac with Apple silicon, gh signed in, and ns-gpui beside this checkout
# (NS_GPUI points somewhere else).
set -euo pipefail

die() { echo "release: $*" >&2; exit 1; }

version="${1:-}"
[[ "$version" =~ ^[0-9]+\.[0-9]+\.[0-9]+$ ]] || die "usage: scripts/release.sh X.Y.Z"
[ "$(uname -s)-$(uname -m)" = Darwin-arm64 ] || die "the window app is built on a Mac with Apple silicon"
root="$(cd "$(dirname "$0")/.." && pwd)"
app_script="${NS_GPUI:-$root/../ns-gpui}/scripts/release-app.sh"
[ -x "$app_script" ] || die "$app_script is missing; set NS_GPUI to the ns-gpui checkout"
slug=ngosangns/hearth
tag="v$version"

gh api "repos/$slug/contents/CHANGELOG.md" -H "Accept: application/vnd.github.raw" |
  awk -v v="## $version" '$0 == v { found = 1 } END { exit !found }' ||
  die "CHANGELOG.md on main has no '## $version' section"

draft() { gh release view "$tag" -R "$slug" --json isDraft --jq .isDraft 2>/dev/null || true; }
case "$(draft)" in
  false) die "$tag is already published" ;;
  true) echo "==> the draft of $tag is there already" ;;
  *)
    last() { gh run list -R "$slug" --workflow publish.yml -L 1 --json databaseId --jq '.[0].databaseId // 0'; }
    before="$(last)"
    gh workflow run publish.yml -R "$slug" --ref main -f "version=$version"
    run="$before"
    for _ in $(seq 30); do
      run="$(last)"
      [ "$run" = "$before" ] || break
      sleep 2
    done
    [ "$run" != "$before" ] || die "the Publish run did not appear; look at https://github.com/$slug/actions"
    echo "==> https://github.com/$slug/actions/runs/$run"
    gh run watch "$run" -R "$slug" --exit-status --interval 20 >/dev/null || die "Publish run $run failed; nothing was published"
    ;;
esac

NS_APP_REPO="$root" "$app_script" hearth "$tag" --publish
