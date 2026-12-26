#!/usr/bin/env bash
# Install, or remove, hearth on a Mac with Apple silicon. No sudo.
#
#   curl -fsSL https://raw.githubusercontent.com/ngosangns/hearth/main/install.sh | bash
#   ... | bash -s -- --cli-only        the command without the window app
#   ... | bash -s -- --uninstall-app   remove the window app and its settings
#   ... | bash -s -- --uninstall       remove the app and the command
#
# The command goes to ~/.local/share/hearth/bin with a link in ~/.local/bin, the
# app to ~/Applications/Hearth.app. Every download is checked against the
# release's SHA256SUMS before anything is unpacked or installed.
set -euo pipefail

name=hearth
display=Hearth
bundle_id=ai.hearth.app
# Binaries a release carries besides the command itself.
companions=()

die() { echo "$name install: $*" >&2; exit 1; }

main() {
  local cli_only=0 mode=install
  while [ $# -gt 0 ]; do
    case "$1" in
      --cli-only) cli_only=1 ;;
      --uninstall) mode=uninstall ;;
      --uninstall-app) mode=uninstall-app ;;
      *) die "unknown argument: $1" ;;
    esac
    shift
  done
  [ -n "${HOME:-}" ] || die "HOME is not set"
  app="$HOME/Applications/$display.app"
  bin_dir="$HOME/.local/share/$name/bin"
  link="$HOME/.local/bin/$name"
  case "$mode" in
    install) install "$cli_only" ;;
    uninstall-app) remove_app ;;
    uninstall) uninstall ;;
  esac
}

app_running() { pgrep -f "$(printf '%s' "$app/Contents/MacOS/" | sed 's/[][(){}.*+?^$|\\]/\\&/g')" >/dev/null 2>&1; }

app_id() { /usr/libexec/PlistBuddy -c 'Print :CFBundleIdentifier' "$1/Contents/Info.plist" 2>/dev/null || true; }

# Refuses to replace or delete an app that is running or is not ours.
check_app() {
  [ -e "$app" ] || return 0
  [ "$(app_id "$app")" = "$bundle_id" ] || die "$app is not the $display app of $name; it is left alone"
  ! app_running || die "$display is running; quit it and run this again${1:-}"
}

# fetch <asset>: download into $tmp and compare with SHA256SUMS.
fetch() {
  local want got
  want="$(awk -v f="$1" '$2 == f { print $1 }' "$tmp/SHA256SUMS")"
  [ -n "$want" ] || die "SHA256SUMS has no line for $1"
  curl -fsSL -o "$tmp/$1" "$base/$1" || die "cannot download $1"
  got="$(shasum -a 256 "$tmp/$1" | awk '{ print $1 }')"
  [ "$got" = "$want" ] || die "checksum mismatch for $1; nothing was installed"
}

install() {
  local cli_only="$1" tag version file
  [ "$(uname -s)-$(uname -m)" = Darwin-arm64 ] ||
    die "releases are built for macOS on Apple silicon only; on this machine build from source (see the README)"
  [ "$cli_only" = 1 ] || check_app ", or add --cli-only to install just the command"

  tag="${NS_INSTALL_TAG:-}"
  if [ -z "$tag" ]; then
    tag="$(curl -fsSLI -o /dev/null -w '%{url_effective}' "https://github.com/ngosangns/$name/releases/latest" | sed 's#.*/##')"
  fi
  [[ "$tag" =~ ^v[0-9]+\.[0-9]+\.[0-9]+$ ]] || die "cannot find the latest release"
  version="${tag#v}"
  # NS_INSTALL_BASE_URL reads the files from somewhere else, for testing.
  base="${NS_INSTALL_BASE_URL:-https://github.com/ngosangns/$name/releases/download/$tag}"

  tmp="$(mktemp -d "${TMPDIR:-/tmp}/$name-install.XXXXXX")"
  stage=""
  trap cleanup EXIT
  curl -fsSL -o "$tmp/SHA256SUMS" "$base/SHA256SUMS" || die "cannot download SHA256SUMS of $tag"

  # Download and check everything before installing anything.
  local cli="$name-$tag-darwin-arm64" zip="$name-app-$tag-darwin-arm64.zip"
  # hearth names its command asset without the platform.
  grep -q "  $cli\$" "$tmp/SHA256SUMS" || cli="$name-$tag"
  fetch "$cli"
  for file in ${companions[@]+"${companions[@]}"}; do fetch "$file-$tag-darwin-arm64"; done
  [ "$cli_only" = 1 ] || fetch "$zip"

  if [ "$cli_only" = 0 ]; then
    mkdir -p "$HOME/Applications"
    stage="$(mktemp -d "$HOME/Applications/.$name-install.XXXXXX")"
    ditto -x -k "$tmp/$zip" "$stage"
    [ "$(app_id "$stage/$display.app")" = "$bundle_id" ] || die "$zip does not hold $display.app"
    codesign --verify --strict "$stage/$display.app" || die "the app's signature does not verify"
  fi

  # A new file is renamed into place: writing over a running binary kills it.
  mkdir -p "$bin_dir" "$HOME/.local/bin"
  place "$tmp/$cli" "$bin_dir/$name-$version"
  for file in ${companions[@]+"${companions[@]}"}; do
    place "$tmp/$file-$tag-darwin-arm64" "$bin_dir/$file-$version"
  done
  ln -sfn "../share/$name/bin/$name-$version" "$link"
  echo "installed $name $version at $link"

  if [ "$cli_only" = 0 ]; then
    check_app
    if [ -e "$app" ]; then mv "$app" "$stage/old.app"; fi
    if ! mv "$stage/$display.app" "$app"; then
      [ ! -e "$stage/old.app" ] || mv "$stage/old.app" "$app"
      die "cannot install $app"
    fi
    echo "installed $display $version at $app"
  fi
  case ":$PATH:" in
    *":$HOME/.local/bin:"*) ;;
    *) echo "add ~/.local/bin to your PATH to run $name" ;;
  esac
}

# Stopped between moving the old app aside and moving the new one in: put the
# old one back before its folder goes.
cleanup() {
  if [ -n "$stage" ] && [ -e "$stage/old.app" ] && [ ! -e "$app" ]; then
    mv "$stage/old.app" "$app" || { echo "the old app is in $stage" >&2; stage=""; }
  fi
  rm -rf "$tmp" ${stage:+"$stage"}
}

place() {
  cp "$1" "$2.new"
  chmod 755 "$2.new"
  mv -f "$2.new" "$2"
}

# Preference domains live with cfprefsd, which ignores $HOME. Only ask it when
# $HOME is the account's own; always remove the files under $HOME.
forget() {
  local domain
  for domain in "$@"; do
    if [ "$HOME" = "$(dscl . -read "/Users/$(id -un)" NFSHomeDirectory 2>/dev/null | awk '{ print $2 }')" ]; then
      defaults delete "$domain" >/dev/null 2>&1 || true
    fi
    rm -rf "$HOME/Library/Preferences/$domain.plist" "$HOME/Library/Caches/$domain" \
      "$HOME/Library/Saved Application State/$domain.savedState" "$HOME/Library/HTTPStorages/$domain"
  done
}

remove_app() {
  check_app
  rm -rf "$app"
  forget ai.hearth.app ns.hearth
  :
  echo "removed the $display app"
}

uninstall() {
  remove_app
  if [ -L "$link" ]; then
    case "$(readlink "$link")" in
      *"share/$name/bin/"*) rm -f "$link" ;;
      *) echo "left $link: it does not point at this install" ;;
    esac
  fi
  rm -rf "$bin_dir" "$HOME/.local/share/$name/window-notice"
  rmdir "$HOME/.local/share/$name" 2>/dev/null || true
  rm -rf "$HOME/Library/Application Support/HearthApp"
  echo "removed $name. Your projects and Hearth data in ~/.hearth are kept."
}

# Everything runs from main, so a download cut short runs nothing.
main "$@"
