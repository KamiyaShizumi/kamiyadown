#!/bin/bash
set -euo pipefail
cd "$(dirname "$0")"
[ "$(uname -s)" = Darwin ] || { echo 'Requires macOS and existing Apple compiler tools; no installation attempted.' >&2; exit 1; }
command -v xcrun >/dev/null || exit 1
xcode-select -p >/dev/null 2>&1 || { echo "Existing Apple command line tools required; none will be installed." >&2; exit 1; }
[ ! -e KamiyaDown.app ] || { echo 'Use a fresh candidate directory.' >&2; exit 1; }
build="$(mktemp -d ./native-build.XXXXXX)"
for arch in arm64 x86_64; do
 xcrun --sdk macosx swiftc -swift-version 5 -parse-as-library -target "$arch-apple-macos13.0" -framework Cocoa -framework WebKit Main.swift -o "$build/$arch"
done
xcrun lipo -create "$build/arm64" "$build/x86_64" -output "$build/kamiyadown"
cp "$build/kamiyadown" KamiyaDown.app.pending/Contents/MacOS/kamiyadown
chmod +x KamiyaDown.app.pending/Contents/MacOS/{kamiyadown,kamiyadown-service,kdown}
codesign --force --sign - KamiyaDown.app.pending/Contents/MacOS/kamiyadown-service
codesign --force --sign - KamiyaDown.app.pending/Contents/MacOS/kdown
codesign --force --deep --sign - KamiyaDown.app.pending
codesign --verify --deep --strict KamiyaDown.app.pending
mv KamiyaDown.app.pending KamiyaDown.app
xcrun lipo -info KamiyaDown.app/Contents/MacOS/kamiyadown
echo 'Candidate ready: double-click KamiyaDown.app. FFmpeg remains user-provided.'
