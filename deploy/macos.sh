#!/bin/bash
# Source checkout or release kit. Runs as the current desktop user only.
set -euo pipefail
umask 077
cd "$(dirname "$0")/.."
action="${1:-check}"
start="${2:-}"
case "$action" in check|verify|build|install) ;; *) echo 'Usage: bash deploy/macos.sh check|build|install|verify [--autostart]' >&2; exit 2;; esac
if [[ -n "$start" && "$start" != "--autostart" ]] || [[ $# -gt 2 ]]; then echo 'Unknown option' >&2; exit 2; fi
if [[ "$(uname -s)" != Darwin || "$(id -u)" = 0 ]]; then echo 'Run in your own macOS desktop session, without sudo.' >&2; exit 1; fi
source_build=0
if [[ -f go.mod ]]; then
  source_build=1
  command -v go >/dev/null || { echo 'Install Go 1.27.5+ from https://go.dev/dl/ or use the release kit.' >&2; exit 1; }
  unset GOOS GOARCH
else
  if [[ "$(uname -m)" != arm64 || ! -f dist/OlanviaCore || ! -f dist/OlanviaSetup ]]; then echo 'Extract the full Apple Silicon kit or use the source checkout.' >&2; exit 1; fi
fi
setup(){
  if [[ "$source_build" = 1 ]] && [[ "$1" = check || "$1" = verify ]]; then
    go run -mod=readonly -buildvcs=false ./cmd/olanvia-setup -action "$1"
  else
    ./dist/OlanviaSetup -action "$1"
  fi
}
if [[ "$action" = verify ]]; then setup verify; exit; fi
if ! xcode-select -p >/dev/null 2>&1 || ! xcrun --find swiftc >/dev/null 2>&1; then
  echo 'Install Apple Command Line Tools first (xcode-select --install).' >&2; exit 1
fi
if [[ "$action" != build ]]; then
  setup check
  echo 'macOS prerequisites OK. Check mode does not install or change Tailscale.'
  if [[ "$action" = check ]]; then exit; fi
fi
mkdir -p dist
if [[ "$source_build" = 1 ]]; then
  go build -mod=readonly -trimpath -buildvcs=false -ldflags '-s -w' -o dist/OlanviaSetup ./cmd/olanvia-setup
  go build -mod=readonly -trimpath -buildvcs=false -ldflags '-s -w' -o dist/OlanviaCore .
fi
work="$(mktemp -d "$PWD/dist/build.XXXXXXXX")"
bundle="$work/Olanvia UU.app"
mkdir -p "$bundle/Contents/MacOS" "$bundle/Contents/Resources" "$work/icon.iconset"
xcrun swiftc -swift-version 5 -O mac/Olanvia.swift -o "$bundle/Contents/MacOS/Olanvia"
xcrun clang -O2 -fobjc-arc -framework Foundation -framework CoreGraphics mac/VirtualDisplay.m -o "$bundle/Contents/MacOS/OlanviaDisplay"
install -m 755 dist/OlanviaCore "$bundle/Contents/MacOS/OlanviaCore"
install -m 644 mac/Info.plist "$bundle/Contents/Info.plist"
for size in 16 32 128 256 512; do
  sips -z "$size" "$size" web/icon.png --out "$work/icon.iconset/icon_${size}x${size}.png" >/dev/null
  sips -z "$((size*2))" "$((size*2))" web/icon.png --out "$work/icon.iconset/icon_${size}x${size}@2x.png" >/dev/null
done
iconutil -c icns "$work/icon.iconset" -o "$bundle/Contents/Resources/AppIcon.icns"
# A local ad-hoc signature. No keychain identity, Apple account or notarization.
codesign --force --sign - "$bundle/Contents/MacOS/OlanviaDisplay" 2>/dev/null
codesign --force --sign - "$bundle/Contents/MacOS/OlanviaCore" 2>/dev/null
codesign --force --sign - "$bundle" 2>/dev/null
codesign --verify --strict --deep "$bundle"
echo "Build OK: dist/$(basename "$work")/Olanvia UU.app"
if [[ "$action" = build ]]; then exit; fi
app="$HOME/Applications/Olanvia UU.app"
plist="$HOME/Library/LaunchAgents/com.olanvia.uu.desktop.plist"
if [[ -e "$HOME/Library/LaunchAgents/com.olanvia.remote.plist" ]]; then
  echo 'An older managed deployment is installed. Use its existing updater. Nothing was replaced.' >&2; exit 1
fi
if [[ -L "$app" || -L "$plist" ]]; then echo 'Refusing a linked target.' >&2; exit 1; fi
if [[ -e "$app" ]] && [[ "$(plutil -extract CFBundleIdentifier raw "$app/Contents/Info.plist")" != com.olanvia.uu ]]; then
  echo 'Another app occupies the target. Nothing was replaced.' >&2; exit 1
fi
if lsof -nP -iTCP:9461-9462 -sTCP:LISTEN >/dev/null 2>&1; then
  echo 'Close sessions and quit Olanvia from the menu bar before updating. No process was stopped.' >&2; exit 1
fi
if [[ -e "$plist" ]] && [[ "$(plutil -extract ProgramArguments.0 raw "$plist")" != "$app/Contents/MacOS/Olanvia" ]]; then
  echo 'Another login item occupies the target.' >&2; exit 1
fi
setup init
mkdir -p "$HOME/Applications" "$HOME/Library/Application Support/Olanvia/Backups"
backup="$(mktemp -d "$HOME/Library/Application Support/Olanvia/Backups/update.XXXXXXXX")"
candidate="$(mktemp -d "$HOME/Applications/.olanvia.XXXXXXXX")"
ditto "$bundle" "$candidate/Olanvia UU.app"
codesign --verify --strict --deep "$candidate/Olanvia UU.app"
if [[ -e "$app" ]]; then mv "$app" "$backup/Previous.app"; fi
rollback(){
  trap - ERR
  set +e
  if [[ -e "$app" ]]; then mv "$app" "$backup/Failed.app"; fi
  if [[ -e "$backup/Previous.app" ]]; then mv "$backup/Previous.app" "$app"; fi
  echo 'Install incomplete. Existing application restored where available.' >&2
  exit 1
}
trap rollback ERR
mv "$candidate/Olanvia UU.app" "$app"
rmdir "$candidate"
codesign --verify --strict --deep "$app"
setup serve
trap - ERR
if [[ "$start" = --autostart && ! -e "$plist" ]]; then
  mkdir -p "$HOME/Library/LaunchAgents"
  tmp="$work/desktop.plist"
  plutil -create xml1 "$tmp"
  plutil -insert Label -string com.olanvia.uu.desktop "$tmp"
  plutil -insert ProgramArguments -json '[]' "$tmp"
  plutil -insert ProgramArguments.0 -string "$app/Contents/MacOS/Olanvia" "$tmp"
  plutil -insert ProgramArguments.1 -json '"--background"' "$tmp"
  plutil -insert RunAtLoad -bool true "$tmp"
  plutil -insert LimitLoadToSessionType -string Aqua "$tmp"
  plutil -lint "$tmp" >/dev/null
  install -m 600 "$tmp" "$plist"
fi
open "$app" --args --setup
echo 'Installed. Grant Screen Recording and Accessibility on this Mac, relaunch if requested, then run Verify.'
