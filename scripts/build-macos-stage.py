"""Build & verify a POSIX-permission-preserving macOS arm64 .pkg stage (.tar.gz).

On Windows hosts, native pkgbuild/productbuild/codesign/notarytool are unavailable.
This script packages the exact ready-to-finalize stage archive with explicit POSIX
0755/0644 permissions (no bundled FFmpeg, no embedded corresponding-source.zip).
Final .pkg assembly, signing, notarization, and native runtime verification are
PENDING_NATIVE_MACOS.
"""
from pathlib import Path
import argparse
import gzip
import io
import re
import tarfile


def add_bytes(tf: tarfile.TarFile, arcname: str, data: bytes, mode: int) -> None:
    ti = tarfile.TarInfo(name=arcname)
    ti.size = len(data)
    ti.mode = mode
    ti.uid = 0
    ti.gid = 0
    ti.uname = "root"
    ti.gname = "wheel"
    ti.mtime = 0
    tf.addfile(ti, io.BytesIO(data))


def add_dir(tf: tarfile.TarFile, arcname: str) -> None:
    ti = tarfile.TarInfo(name=arcname)
    ti.type = tarfile.DIRTYPE
    ti.mode = 0o755
    ti.uid = 0
    ti.gid = 0
    ti.uname = "root"
    ti.gname = "wheel"
    ti.mtime = 0
    tf.addfile(ti)


def verify_stage(stage_tgz: Path) -> None:
    found = {"gui": False, "cli": False, "plist": False, "postinstall": False, "dist": False, "script": False}
    with tarfile.open(fileobj=gzip.GzipFile(fileobj=io.BytesIO(stage_tgz.read_bytes()), mode="rb"), mode="r:") as tf:
        for m in tf.getmembers():
            n = m.name.lstrip("./")
            low = n.lower()
            if "corresponding-source.zip" in low:
                raise SystemExit(f"Forbidden embedded corresponding-source.zip: {n}")
            if low.endswith("/ffmpeg") or low.endswith("/ffprobe"):
                raise SystemExit(f"Forbidden bundled FFmpeg: {n}")
            if n == "payload/Applications/kamiyadown.app/Contents/MacOS/kamiyadown":
                found["gui"] = True
                if (m.mode & 0o777) != 0o755:
                    raise SystemExit(f"Expected 0755 on GUI binary, got {oct(m.mode)}")
            elif n == "payload/Applications/kamiyadown.app/Contents/MacOS/kdown":
                found["cli"] = True
                if (m.mode & 0o777) != 0o755:
                    raise SystemExit(f"Expected 0755 on CLI binary, got {oct(m.mode)}")
            elif n == "payload/Applications/kamiyadown.app/Contents/Info.plist":
                found["plist"] = True
            elif n == "scripts/postinstall":
                found["postinstall"] = True
                if (m.mode & 0o777) != 0o755:
                    raise SystemExit(f"Expected 0755 on postinstall, got {oct(m.mode)}")
                extracted = tf.extractfile(m)
                body = extracted.read() if extracted else b""
                if b"\r\n" in body:
                    raise SystemExit("postinstall must use LF-only line endings")
                text = body.decode("utf-8")
                if "ln -sf" in text:
                    raise SystemExit("postinstall must not use destructive 'ln -sf'")
                for req_tok in ('TARGET_VOL="${3:-/}"', "readlink", 'ln -s "${EXPECTED_TARGET}" "${LINK_PATH}"'):
                    if req_tok not in text:
                        raise SystemExit(f"postinstall missing required safety logic: {req_tok}")
                for forbidden in (".zshrc", ".bash_profile", ".profile", "/etc/paths"):
                    if forbidden in text:
                        raise SystemExit(f"postinstall must not modify shell rc/paths file: {forbidden}")
            elif n == "Distribution.xml":
                found["dist"] = True
            elif n == "build-macos-pkg.sh":
                found["script"] = True
                if (m.mode & 0o777) != 0o755:
                    raise SystemExit(f"Expected 0755 on build-macos-pkg.sh, got {oct(m.mode)}")
    if not all(found.values()):
        raise SystemExit(f"Incomplete macOS stage archive: {found}")
    print(f"Verified macOS arm64 .pkg stage: {stage_tgz.name} ({stage_tgz.stat().st_size} bytes)")


def main() -> None:
    ap = argparse.ArgumentParser()
    ap.add_argument("--verify", type=Path)
    ap.add_argument("--version", default="2.4.0")
    ap.add_argument("--gui-bin", type=Path)
    ap.add_argument("--cli-bin", type=Path)
    ap.add_argument("--static-dir", type=Path)
    ap.add_argument("--notices-dir", type=Path)
    ap.add_argument("--finalizer-script", type=Path)
    ap.add_argument("--out", type=Path)
    args = ap.parse_args()

    if args.verify:
        verify_stage(args.verify.resolve())
        return
    for req in ("gui_bin", "cli_bin", "static_dir", "notices_dir", "finalizer_script", "out"):
        if getattr(args, req) is None:
            ap.error(f"--{req.replace('_', '-')} is required")
    if not re.fullmatch(r"[0-9]+\.[0-9]+\.[0-9]+", args.version):
        ap.error("Version must be major.minor.patch")

    info_plist = f"""<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
    <key>CFBundleName</key><string>kamiyadown</string>
    <key>CFBundleDisplayName</key><string>kamiyadown</string>
    <key>CFBundleIdentifier</key><string>io.github.kamiyashizumi.kamiyadown</string>
    <key>CFBundleVersion</key><string>{args.version}</string>
    <key>CFBundleShortVersionString</key><string>{args.version}</string>
    <key>CFBundleExecutable</key><string>kamiyadown</string>
    <key>CFBundlePackageType</key><string>APPL</string>
    <key>LSMinimumSystemVersion</key><string>13.0</string>
    <key>NSHighResolutionCapable</key><true/>
</dict>
</plist>
""".encode("utf-8")

    postinstall = """#!/bin/sh
set -eu

TARGET_VOL="${3:-/}"
ROOT_PREFIX="${TARGET_VOL}"
while [ "${ROOT_PREFIX}" != "/" ] && [ "${ROOT_PREFIX%/}" != "${ROOT_PREFIX}" ]; do
    ROOT_PREFIX="${ROOT_PREFIX%/}"
done
if [ "${ROOT_PREFIX}" = "/" ]; then
    ROOT_PREFIX=""
fi

EXPECTED_TARGET="/Applications/kamiyadown.app/Contents/MacOS/kdown"
BIN_DIR="${ROOT_PREFIX}/usr/local/bin"
LINK_PATH="${BIN_DIR}/kdown"

if [ -L "${BIN_DIR}" ] || [ -e "${BIN_DIR}" ]; then
    if [ ! -d "${BIN_DIR}" ]; then
        echo "kamiyadown warning: ${BIN_DIR} exists and is not a directory; skipping kdown link. Run directly via: ${EXPECTED_TARGET}" >&2
        exit 0
    fi
else
    mkdir -p "${BIN_DIR}"
fi

if [ -L "${LINK_PATH}" ]; then
    EXISTING_TARGET="$(readlink "${LINK_PATH}" 2>/dev/null || true)"
    if [ "${EXISTING_TARGET}" = "${EXPECTED_TARGET}" ]; then
        exit 0
    fi
    echo "kamiyadown warning: preserving existing symlink ${LINK_PATH} -> ${EXISTING_TARGET}. Run directly via: ${EXPECTED_TARGET}" >&2
    exit 0
fi

if [ -e "${LINK_PATH}" ]; then
    echo "kamiyadown warning: preserving existing non-symlink ${LINK_PATH} (not managed by kamiyadown). Run directly via: ${EXPECTED_TARGET}" >&2
    exit 0
fi

if ! ln -s "${EXPECTED_TARGET}" "${LINK_PATH}"; then
    echo "kamiyadown warning: could not create ${LINK_PATH}; existing entry preserved. Run directly via: ${EXPECTED_TARGET}" >&2
    exit 0
fi
exit 0
""".encode("utf-8")

    dist_xml = f"""<?xml version="1.0" encoding="utf-8"?>
<installer-gui-script minSpecVersion="2">
    <title>kamiyadown {args.version}</title>
    <options customize="never" require-scripts="false" hostArchitectures="arm64"/>
    <choices-outline>
        <line choice="default"><line choice="io.github.kamiyashizumi.kamiyadown"/></line>
    </choices-outline>
    <choice id="default"/>
    <choice id="io.github.kamiyashizumi.kamiyadown" visible="false">
        <pkg-ref id="io.github.kamiyashizumi.kamiyadown"/>
    </choice>
    <pkg-ref id="io.github.kamiyashizumi.kamiyadown" version="{args.version}" onConclusion="none">kamiyadown-component.pkg</pkg-ref>
</installer-gui-script>
""".encode("utf-8")

    raw = io.BytesIO()
    dirs_seen = set()
    with tarfile.open(fileobj=raw, mode="w", format=tarfile.GNU_FORMAT) as tf:
        def ensure_dirs(file_path: str) -> None:
            parts = file_path.split("/")[:-1]
            cur = "."
            for part in parts:
                cur = f"{cur}/{part}"
                if cur not in dirs_seen:
                    dirs_seen.add(cur)
                    add_dir(tf, cur)
        add_dir(tf, ".")
        base = "./payload/Applications/kamiyadown.app/Contents"
        ensure_dirs(f"{base}/Info.plist")
        add_bytes(tf, f"{base}/Info.plist", info_plist, 0o644)
        ensure_dirs(f"{base}/MacOS/kamiyadown")
        add_bytes(tf, f"{base}/MacOS/kamiyadown", args.gui_bin.read_bytes(), 0o755)
        add_bytes(tf, f"{base}/MacOS/kdown", args.cli_bin.read_bytes(), 0o755)
        for p in sorted(args.static_dir.rglob("*")):
            if not p.is_file():
                continue
            rel = p.relative_to(args.static_dir).as_posix()
            if "corresponding-source.zip" in rel.lower():
                continue
            dst = f"{base}/Resources/static/{rel}"
            ensure_dirs(dst)
            add_bytes(tf, dst, p.read_bytes(), 0o644)
        for p in sorted(args.notices_dir.rglob("*")):
            if not p.is_file():
                continue
            rel = p.relative_to(args.notices_dir).as_posix()
            if "corresponding-source.zip" in rel.lower():
                continue
            dst = f"{base}/Resources/licenses/{rel}"
            ensure_dirs(dst)
            add_bytes(tf, dst, p.read_bytes(), 0o644)
        ensure_dirs("./scripts/postinstall")
        add_bytes(tf, "./scripts/postinstall", postinstall, 0o755)
        add_bytes(tf, "./Distribution.xml", dist_xml, 0o644)
        add_bytes(tf, "./build-macos-pkg.sh", args.finalizer_script.read_bytes().replace(b"\r\n", b"\n"), 0o755)

    args.out.parent.mkdir(parents=True, exist_ok=True)
    with gzip.GzipFile(filename="", mode="wb", fileobj=args.out.open("wb"), mtime=0) as gz:
        gz.write(raw.getvalue())
    verify_stage(args.out.resolve())


if __name__ == "__main__":
    main()
