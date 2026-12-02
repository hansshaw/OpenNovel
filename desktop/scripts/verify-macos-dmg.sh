#!/usr/bin/env bash
set -euo pipefail

fail() { echo "$*" >&2; exit 1; }
[[ "$(uname -s)" == Darwin ]] || fail "DMG acceptance requires macOS"
case "${1:-}" in
  x64) arch=x64; machine=x86_64 ;;
  arm64) arch=arm64; machine=arm64 ;;
  *) fail "Usage: bash desktop/scripts/verify-macos-dmg.sh {x64|arm64}" ;;
esac
[[ "$(uname -m)" == "$machine" && "$(node -p 'process.arch')" == "$arch" ]] ||
  fail "Run $arch acceptance with a matching macOS host and Node runtime"

desktop_dir="$(cd "$(dirname "$0")/.." && pwd -P)"
cd "$desktop_dir"
version="$(node -p 'require("./package.json").version')"
package_name="$(node -p 'require("./package.json").name')"
product="$(node -p 'require("./package.json").build.productName')"
bundle_id="$(node -p 'require("./package.json").build.appId')"
filename="$package_name-$version-mac-$arch.dmg"
dmg="$desktop_dir/dist/$filename"
reports="$desktop_dir/dist/reports"
mkdir -p "$reports"
# A failed rerun must not leave successful reports from a previous attempt.
rm -f "$reports/macos-dmg.json" "$reports/smoke-packaged.json"
[[ -f "$dmg" && ! -L "$dmg" ]] || fail "Missing DMG: $dmg"

work="$(mktemp -d "${TMPDIR:-/tmp}/opennovel-dmg.XXXXXXXX")"
mount="$work/mounted"
installed="$work/Applications/$product.app"
mounted=false
cleanup() {
  if [[ "$mounted" == true ]]; then
    hdiutil detach "$mount" || hdiutil detach -force "$mount" || return 1
  fi
  rm -rf "$work"
}
trap cleanup EXIT
trap 'exit 130' INT
trap 'exit 143' TERM
mkdir -p "$mount" "$work/Applications"
hdiutil verify "$dmg"
hdiutil attach -readonly -nobrowse -mountpoint "$mount" "$dmg"
mounted=true
[[ -d "$mount/$product.app" && ! -L "$mount/$product.app" ]] || fail "Missing application bundle in $filename"
ditto "$mount/$product.app" "$installed"
hdiutil detach "$mount"
mounted=false

plist="$installed/Contents/Info.plist"
plist_value() { /usr/libexec/PlistBuddy -c "Print :$1" "$plist"; }
[[ "$(plist_value CFBundleIdentifier)" == "$bundle_id" ]] || fail "Unexpected bundle identifier"
[[ "$(plist_value CFBundleShortVersionString)" == "$version" ]] || fail "Unexpected bundle version"
[[ "$(plist_value CFBundleExecutable)" == "$product" ]] || fail "Unexpected executable name"
minimum="$(plist_value LSMinimumSystemVersion)"
[[ "$minimum" =~ ^[0-9]+(\.[0-9]+){0,2}$ ]] || fail "Invalid minimum macOS version: $minimum"
executable="$installed/Contents/MacOS/$product"
resources="$installed/Contents/Resources"
sidecar="$resources/bin/ainovel-sidecar"
for item in app.asar licenses/LICENSE licenses/NOTICE; do
  [[ -s "$resources/$item" ]] || fail "Missing application resource: $item"
done
for binary in "$executable" "$sidecar"; do
  [[ -x "$binary" ]] || fail "Missing executable: $binary"
  [[ "$(lipo -archs "$binary")" == "$machine" ]] || fail "Expected $machine executable: $binary"
done
codesign --verify --strict --verbose=2 "$sidecar"
codesign --verify --deep --strict --verbose=2 "$installed"
signature_details="$(codesign --display --verbose=4 "$installed" 2>&1)"
case "$signature_details" in
  *Signature=adhoc*) signature="ad-hoc" ;;
  *"Authority=Developer ID Application:"*) signature="Developer ID Application" ;;
  *) fail "Unrecognized application code signature" ;;
esac

node scripts/test-desktop.js --packaged --app-bundle "$installed" --report "$reports/smoke-packaged.json"
checksum="$(shasum -a 256 "$dmg")"
bytes="$(stat -f '%z' "$dmg")"
node - "$reports/macos-dmg.json" "$version" "$arch" "$filename" "$bytes" "${checksum%% *}" "$minimum" "$bundle_id" "$machine" "$signature" <<'NODE'
const fs = require("node:fs");
const [output, version, arch, filename, bytes, sha256, minimumSystemVersion, bundleIdentifier, machine, signature] = process.argv.slice(2);
const report = {
  schemaVersion: 1, suite: "macos-dmg", ok: true, version, arch, filename, bytes: Number(bytes), sha256,
  minimumSystemVersion, bundleIdentifier, executableArchitecture: machine, sidecarArchitecture: machine,
  signature, smokeSource: "app-copied-from-dmg",
};
fs.writeFileSync(output, JSON.stringify(report, null, 2) + "\n");
NODE
