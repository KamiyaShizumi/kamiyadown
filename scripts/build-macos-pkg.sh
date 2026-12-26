#!/usr/bin/env bash
# Native macOS Apple Silicon (arm64) finalizer for kamiyadown .pkg installer.
# Run this on a real macOS host with pkgbuild / productbuild (and optional Developer ID signing/notarization).
set -euo pipefail

STAGE_DIR="$(cd "$(dirname "$0")" && pwd)"
VERSION="${VERSION:-2.4.0}"
OUT_PKG="${OUT_PKG:-kamiyadown-v${VERSION}-macos-arm64.pkg}"
COMPONENT_PKG="${STAGE_DIR}/kamiyadown-component.pkg"

chmod +x "${STAGE_DIR}/payload/Applications/kamiyadown.app/Contents/MacOS/kamiyadown"
chmod +x "${STAGE_DIR}/payload/Applications/kamiyadown.app/Contents/MacOS/kdown"
chmod +x "${STAGE_DIR}/scripts/postinstall"

pkgbuild \
  --root "${STAGE_DIR}/payload" \
  --scripts "${STAGE_DIR}/scripts" \
  --identifier "io.github.kamiyashizumi.kamiyadown" \
  --version "${VERSION}" \
  --install-location "/" \
  "${COMPONENT_PKG}"

productbuild \
  --distribution "${STAGE_DIR}/Distribution.xml" \
  --package-path "${STAGE_DIR}" \
  "${OUT_PKG}"

echo "Built macOS installer: ${OUT_PKG}"
echo "To sign & notarize on macOS: productsign --sign \"Developer ID Installer: ...\" \"${OUT_PKG}\" \"signed.pkg\" && xcrun notarytool submit \"signed.pkg\" --wait"
