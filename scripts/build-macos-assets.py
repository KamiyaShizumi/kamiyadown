"""Prepare macOS Universal Mach-O binary, AppIcon.icns, and ASCII-clean kamiyadown Setup staging tree."""
from pathlib import Path
import argparse
import io
import json
import shutil
import struct

try:
    from PIL import Image
except ImportError:
    Image = None


def build_icns(png_path: Path, icns_path: Path) -> None:
    raw_1024 = png_path.read_bytes()
    chunks: list[tuple[bytes, bytes]] = []
    if Image is not None:
        img = Image.open(io.BytesIO(raw_1024)).convert("RGBA")
        for tag, size in [(b"ic07", 128), (b"ic08", 256), (b"ic09", 512)]:
            buf = io.BytesIO()
            img.resize((size, size), Image.Resampling.LANCZOS).save(buf, format="PNG")
            chunks.append((tag, buf.getvalue()))
    chunks.append((b"ic10", raw_1024))

    body = bytearray()
    for tag, data in chunks:
        body += tag
        body += struct.pack(">I", 8 + len(data))
        body += data
    header = b"icns" + struct.pack(">I", 8 + len(body))
    icns_path.write_bytes(bytes(header + body))


def build_universal_macho(arm64_path: Path, amd64_path: Path, out_path: Path) -> None:
    arm64 = arm64_path.read_bytes()
    amd64 = amd64_path.read_bytes()
    align = 4096
    page_shift = 12
    header_size = 8 + 2 * 20
    off_arm64 = ((header_size + align - 1) // align) * align
    off_amd64 = ((off_arm64 + len(arm64) + align - 1) // align) * align

    out = bytearray(off_amd64 + len(amd64))
    struct.pack_into(">II", out, 0, 0xCAFEBABE, 2)
    struct.pack_into(">IIIII", out, 8, 0x0100000C, 0, off_arm64, len(arm64), page_shift)
    struct.pack_into(">IIIII", out, 28, 0x01000007, 3, off_amd64, len(amd64), page_shift)
    out[off_arm64:off_arm64 + len(arm64)] = arm64
    out[off_amd64:off_amd64 + len(amd64)] = amd64
    out_path.write_bytes(bytes(out))


INFO_PLIST_TEMPLATE = """<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
  <key>CFBundleDevelopmentRegion</key>
  <string>en</string>
  <key>CFBundleExecutable</key>
  <string>kamiyadown</string>
  <key>CFBundleIconFile</key>
  <string>AppIcon</string>
  <key>CFBundleIdentifier</key>
  <string>com.kamiyashizumi.kamiyadown</string>
  <key>CFBundleInfoDictionaryVersion</key>
  <string>6.0</string>
  <key>CFBundleName</key>
  <string>kamiyadown</string>
  <key>CFBundleDisplayName</key>
  <string>kamiyadown</string>
  <key>CFBundlePackageType</key>
  <string>APPL</string>
  <key>CFBundleShortVersionString</key>
  <string>{version}</string>
  <key>CFBundleVersion</key>
  <string>{version}</string>
  <key>NSHumanReadableCopyright</key>
  <string>Copyright (c) KamiyaShizumi</string>
  <key>LSMinimumSystemVersion</key>
  <string>11.0</string>
  <key>NSHighResolutionCapable</key>
  <true/>
</dict>
</plist>
"""

INSTALLER_PLIST_TEMPLATE = """<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
  <key>CFBundleDevelopmentRegion</key>
  <string>en</string>
  <key>CFBundleExecutable</key>
  <string>install-kamiyadown</string>
  <key>CFBundleIconFile</key>
  <string>AppIcon</string>
  <key>CFBundleIdentifier</key>
  <string>com.kamiyashizumi.kamiyadown.setup</string>
  <key>CFBundleInfoDictionaryVersion</key>
  <string>6.0</string>
  <key>CFBundleName</key>
  <string>Install kamiyadown</string>
  <key>CFBundlePackageType</key>
  <string>APPL</string>
  <key>CFBundleShortVersionString</key>
  <string>{version}</string>
  <key>NSHumanReadableCopyright</key>
  <string>Copyright (c) KamiyaShizumi</string>
  <key>LSMinimumSystemVersion</key>
  <string>11.0</string>
</dict>
</plist>
"""

INSTALL_SCRIPT = """#!/bin/bash
set -euo pipefail
SELF_DIR="$(cd "$(dirname "$0")/../../.." && pwd)"
SRC_APP="$SELF_DIR/kamiyadown.app"
if [ ! -d "$SRC_APP" ]; then
  osascript -e 'display dialog "kamiyadown.app was not found in this disk image." buttons {"OK"} with icon stop'
  exit 1
fi

TARGET_BASE="/Applications"
if [ ! -w "$TARGET_BASE" ]; then
  TARGET_BASE="$HOME/Applications"
  mkdir -p "$TARGET_BASE"
fi
DEST_APP="$TARGET_BASE/kamiyadown.app"

pkill -f "kamiyadown.app/Contents/MacOS/kamiyadown" >/dev/null 2>&1 || true
rm -rf "$DEST_APP"
ditto "$SRC_APP" "$DEST_APP"
chmod +x "$DEST_APP/Contents/MacOS/kamiyadown"
xattr -dr com.apple.quarantine "$DEST_APP" >/dev/null 2>&1 || true

# 1. Create Desktop shortcut
ln -sfn "$DEST_APP" "$HOME/Desktop/kamiyadown.app"

# 2. Register LaunchAgent for login autostart
AGENT_DIR="$HOME/Library/LaunchAgents"
AGENT_PLIST="$AGENT_DIR/com.kamiyashizumi.kamiyadown.plist"
mkdir -p "$AGENT_DIR"
cat > "$AGENT_PLIST" <<PLIST
<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
  <key>Label</key>
  <string>com.kamiyashizumi.kamiyadown</string>
  <key>ProgramArguments</key>
  <array>
    <string>$DEST_APP/Contents/MacOS/kamiyadown</string>
    <string>--background</string>
  </array>
  <key>RunAtLoad</key>
  <true/>
</dict>
</plist>
PLIST
launchctl unload "$AGENT_PLIST" >/dev/null 2>&1 || true
launchctl load "$AGENT_PLIST" >/dev/null 2>&1 || true

# 3. Launch kamiyadown
open "$DEST_APP"
osascript -e 'display dialog "kamiyadown (KamiyaShizumi) installed successfully.\\n\\nInstalled to Applications, Desktop shortcut created, and launch-at-login enabled." buttons {"OK"} default button "OK"'
"""

UNINSTALL_SCRIPT = """#!/bin/bash
set -euo pipefail
pkill -f "kamiyadown.app/Contents/MacOS/kamiyadown" >/dev/null 2>&1 || true
AGENT_PLIST="$HOME/Library/LaunchAgents/com.kamiyashizumi.kamiyadown.plist"
if [ -f "$AGENT_PLIST" ]; then
  launchctl unload "$AGENT_PLIST" >/dev/null 2>&1 || true
  rm -f "$AGENT_PLIST"
fi
rm -f "$HOME/Desktop/kamiyadown.app"
rm -rf "/Applications/kamiyadown.app" "$HOME/Applications/kamiyadown.app"
echo "kamiyadown uninstalled. Local downloads and database were preserved."
"""

README_TXT_TEMPLATE = """kamiyadown v{version} Setup (macOS Universal) - KamiyaShizumi
===========================================================

1. Double-click "Install kamiyadown.app" to automatically:
   - Install kamiyadown.app into /Applications (or ~/Applications)
   - Create a Desktop shortcut at ~/Desktop/kamiyadown.app
   - Enable launch-at-login via LaunchAgent (com.kamiyashizumi.kamiyadown)
   - Launch kamiyadown (http://127.0.0.1:8098)

2. FFmpeg dependency:
   - If FFmpeg is not installed yet, run: brew install ffmpeg

3. To uninstall, double-click "Uninstall kamiyadown.command".

4. See LICENSE, LICENSE-UPSTREAM, UPSTREAM.md, and THIRD-PARTY-NOTICES.md
   on the disk image or in kamiyadown.app/Contents/Resources.
"""


def copy_distribution_notices(root: Path, *destinations: Path) -> None:
    manifest = json.loads((root / "scripts" / "distribution-notices.json").read_text(encoding="utf-8"))
    for filename, source in manifest["files"].items():
        for destination in destinations:
            shutil.copy2(root / source, destination / filename)


def main() -> None:
    parser = argparse.ArgumentParser()
    parser.add_argument("--arm64", required=True)
    parser.add_argument("--amd64", required=True)
    parser.add_argument("--stage", required=True)
    parser.add_argument("--version", default="2.3.0")
    args = parser.parse_args()

    root = Path(__file__).resolve().parent.parent
    stage = Path(args.stage)
    if stage.exists():
        shutil.rmtree(stage)

    # kamiyadown.app
    app_contents = stage / "kamiyadown.app" / "Contents"
    app_macos = app_contents / "MacOS"
    app_res = app_contents / "Resources"
    app_macos.mkdir(parents=True, exist_ok=True)
    app_res.mkdir(parents=True, exist_ok=True)

    (app_contents / "Info.plist").write_text(INFO_PLIST_TEMPLATE.format(version=args.version), encoding="utf-8")
    icns_path = app_res / "AppIcon.icns"
    build_icns(root / "source" / "branding" / "app-icon.png", icns_path)
    build_universal_macho(Path(args.arm64), Path(args.amd64), app_macos / "kamiyadown")
    shutil.copytree(root / "source" / "server" / "static", app_macos / "static")
    copy_distribution_notices(root, stage, app_res)
    for doc in ["MODIFICATIONS.md", "README.md"]:
        src_doc = root / doc
        if src_doc.exists():
            shutil.copy2(src_doc, app_macos / src_doc.name)

    # Install kamiyadown.app (all ASCII paths)
    inst_contents = stage / "Install kamiyadown.app" / "Contents"
    inst_macos = inst_contents / "MacOS"
    inst_res = inst_contents / "Resources"
    inst_macos.mkdir(parents=True, exist_ok=True)
    inst_res.mkdir(parents=True, exist_ok=True)
    (inst_contents / "Info.plist").write_text(INSTALLER_PLIST_TEMPLATE.format(version=args.version), encoding="utf-8")
    shutil.copy2(icns_path, inst_res / "AppIcon.icns")
    (inst_macos / "install-kamiyadown").write_bytes(INSTALL_SCRIPT.replace("\r\n", "\n").encode("utf-8"))

    (stage / "Uninstall kamiyadown.command").write_bytes(UNINSTALL_SCRIPT.replace("\r\n", "\n").encode("utf-8"))
    (stage / "README-macOS.txt").write_text(README_TXT_TEMPLATE.format(version=args.version), encoding="utf-8")
    print(f"Prepared ASCII-clean macOS staging tree at {stage}")


if __name__ == "__main__":
    main()
