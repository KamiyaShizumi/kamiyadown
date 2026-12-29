#!/bin/bash
set -euo pipefail
cd "$(dirname "$0")"
xcode-select -p >/dev/null 2>&1 || { echo 'Existing Apple CLT required; nothing will be installed.' >&2; exit 1; }
work="$(mktemp -d ./policy-build.XXXXXX)"
awk '/BEGIN DESKTOP POLICY/{inside=1;next}/END DESKTOP POLICY/{inside=0}inside' ../Main.swift > "$work/Policy.body"
printf 'import Foundation\n' > "$work/Policy.swift"
cat "$work/Policy.body" >> "$work/Policy.swift"
xcrun swiftc -swift-version 5 -parse-as-library "$work/Policy.swift" PolicyTests.swift -o "$work/policy-tests"
KAMIYADOWN_POLICY_WORKDIR="$work" "$work/policy-tests"
