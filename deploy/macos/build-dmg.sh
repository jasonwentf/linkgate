#!/bin/bash
# Usage: build-dmg.sh [version [app-path [output-dir]]]
# A no-argument invocation packages dist/macos/Linkgate.app; VERSION/APP_PATH/OUTPUT_DIR override it.
set -euo pipefail

ROOT="$(cd "$(dirname "$0")/../.." && pwd)"
OUTPUT_DIR="${3:-${OUTPUT_DIR:-$ROOT/dist/macos}}"
APP_PATH="${2:-${APP_PATH:-$OUTPUT_DIR/Linkgate.app}}"
VERSION="${1:-${VERSION:-}}"
if [ ! -d "$APP_PATH/Contents/MacOS" ]; then
  printf 'Missing app bundle: %s\n' "$APP_PATH" >&2
  exit 1
fi
if [ -z "$VERSION" ]; then
  VERSION="$(/usr/libexec/PlistBuddy -c 'Print :LinkgateReleaseVersion' "$APP_PATH/Contents/Info.plist" 2>/dev/null || /usr/libexec/PlistBuddy -c 'Print :CFBundleShortVersionString' "$APP_PATH/Contents/Info.plist")"
fi
source "$ROOT/deploy/macos/version.sh"
linkgate_macos_version "$VERSION"
codesign --verify --deep --strict "$APP_PATH"
mkdir -p "$OUTPUT_DIR"
OUTPUT_DIR="$(cd "$OUTPUT_DIR" && pwd)"
DMG="$OUTPUT_DIR/Linkgate-$VERSION.dmg"
if [ -e "$DMG" ] || [ -L "$DMG" ]; then
  printf 'Refusing to overwrite %s; use a new OUTPUT_DIR.\n' "$DMG" >&2
  exit 1
fi
WORK="$(mktemp -d "$OUTPUT_DIR/.linkgate-dmg.XXXXXX")"
chmod 700 "$WORK"
printf 'Build staging (retained): %s\n' "$WORK"
mkdir -m 755 "$WORK/payload"
ditto "$APP_PATH" "$WORK/payload/Linkgate.app"
codesign --verify --deep --strict "$WORK/payload/Linkgate.app"
ln -s /Applications "$WORK/payload/Applications"
LAYOUT="$ROOT/deploy/macos/dmg/layout.json"
LAYOUT_TOOL="$ROOT/deploy/macos/dmg-layout.py"
python3 -I "$LAYOUT_TOOL" prepare "$LAYOUT" "$WORK"
# Build offline using DiscRecording; unlike create -srcfolder + attach,
# makehybrid with a directory source never mounts an image or talks to Finder.
RAW="$WORK/Linkgate-hfs.dmg"
TZ=UTC hdiutil makehybrid -hfs -hfs-volume-name Linkgate -hfs-openfolder "$WORK/payload" \
  -o "$RAW" "$WORK/payload"
python3 -I "$LAYOUT_TOOL" finalize "$LAYOUT" "$WORK" "$RAW"
hdiutil convert "$RAW" -format UDZO -imagekey zlib-level=9 -o "$WORK/Linkgate.dmg"
hdiutil verify "$WORK/Linkgate.dmg"
# Check that the final UDZO preserves every byte of the inspected HFS+ partition.
hdiutil convert "$WORK/Linkgate.dmg" -format UDTO -o "$WORK/verify.cdr"
python3 -I "$LAYOUT_TOOL" verify "$LAYOUT" "$WORK" "$RAW" --roundtrip "$WORK/verify.cdr"
# Link the verified bytes into place without replacing an existing output.
python3 -I -c 'import os, sys; os.link(sys.argv[1], sys.argv[2])' "$WORK/Linkgate.dmg" "$DMG"
printf 'DMG: %s\n' "$DMG"
