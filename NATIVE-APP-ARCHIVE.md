# Native-window prototype (archived; not a release)
These five snapshots record the discontinued native-host experiment for KamiyaDown 2.4.0, independently from the released browser UI and command line. The native UI was not accepted. Do not merge this branch into the browser release or install the abandoned app as an update.

- R1: Swift/AppKit/WebKit local window. R2: native directory selection. R3: native navigation. R4: link drag-and-drop. R5: Windows WebView2 host, theme persistence, shortcuts and a shared frontend.
- This branch preserves the complete product-source baseline, the successive source changes, and synthetic fixtures. The R5 reference files were compared byte-for-byte (except Git's text line-ending normalization). Original locally built installers, cached toolchains, private paths and runtime data are not published. Old increment-only validation references in the historical notes are not hosted binaries.
- For the regular 2.4.0 installers, use the tagged release and its corresponding source instead. No Chromium, Edge, WebView2, Apple SDK, or FFmpeg binaries are supplied by this branch.

## Check/rebuild in an isolated checkout

- Browser layer: use the locked dependencies and build script in source/client/package.json. The project must serve the resulting dist tree as static assets (including assets/index*).
- Frontend native-bridge tests: run node --test tests/*.test.mjs on a Node release supporting node:module stripTypeScriptTypes with transform mode.
- macOS host: run bash source/desktop-macos/tests/test-policy.sh with Apple command-line tools. Build Main.swift with xcrun swiftc -swift-version 5 -parse-as-library -framework Cocoa -framework WebKit; select the target architecture explicitly. The app layout expects the native executable as kamiyadown, a matching kamiyadown-service backend, the released kdown CLI and shared browser resources. scripts/prepare-macos-window.py and scripts/finalize-macos-window.sh preserve the original staging layout; provide local inputs rather than using an installed app as a build directory.
- Windows host: run python rebuild-windows-host.py --compiler <csc.exe> --core <Microsoft.Web.WebView2.Core.dll> --loader <WebView2Loader.dll> from the checkout. Use an independently provided, matching Microsoft SDK (pins: WINDOWS-SDK.json). The Go backend builds under source/server with -buildvcs=false and its normal module lock; the C# host, backend and built static assets belong together.
- Read the R5 notes under archive/native-app-r5/original-notes/ as historical observations, not guarantees or completed parity with the accepted web release. Always use synthetic profiles for recovery tests.
