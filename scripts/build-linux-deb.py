"""Pure-Python builder & verifier for kamiyadown Linux amd64 Debian (.deb) package.

Produces a standards-compliant ar archive containing:
  - debian-binary (2.0\\n)
  - control.tar.gz (DEBIAN/control with Recommends: ffmpeg, NO bundled FFmpeg)
  - data.tar.gz (/usr/bin/kamiyadown, /usr/bin/kdown, /usr/share/kamiyadown/static,
                 /usr/share/applications/kamiyadown.desktop, icon, docs/notices)

Strictly never bundles FFmpeg and never embeds corresponding-source.zip.
"""
from pathlib import Path
import argparse
import gzip
import io
import os
import re
import tarfile
import time


def make_ar_member(name: str, data: bytes, mtime: int = 0) -> bytes:
    header = f"{name:<16}{mtime:<12}{0:<6}{0:<6}{'100644':<8}{len(data):<10}`\n".encode("ascii")
    if len(header) != 60:
        raise ValueError(f"invalid ar header length for {name}")
    pad = b"\n" if (len(data) % 2 == 1) else b""
    return header + data + pad


def add_bytes(tf: tarfile.TarFile, arcname: str, data: bytes, mode: int, mtime: int = 0) -> None:
    ti = tarfile.TarInfo(name=arcname)
    ti.size = len(data)
    ti.mode = mode
    ti.uid = 0
    ti.gid = 0
    ti.uname = "root"
    ti.gname = "root"
    ti.mtime = mtime
    tf.addfile(ti, io.BytesIO(data))


def add_dir(tf: tarfile.TarFile, arcname: str, mtime: int = 0) -> None:
    ti = tarfile.TarInfo(name=arcname)
    ti.type = tarfile.DIRTYPE
    ti.mode = 0o755
    ti.uid = 0
    ti.gid = 0
    ti.uname = "root"
    ti.gname = "root"
    ti.mtime = mtime
    tf.addfile(ti)


def build_tar_gz(populate) -> bytes:
    raw = io.BytesIO()
    with tarfile.open(fileobj=raw, mode="w", format=tarfile.GNU_FORMAT) as tf:
        populate(tf)
    out = io.BytesIO()
    with gzip.GzipFile(filename="", mode="wb", fileobj=out, mtime=0) as gz:
        gz.write(raw.getvalue())
    return out.getvalue()


def verify_deb(deb_path: Path) -> None:
    data = deb_path.read_bytes()
    if not data.startswith(b"!<arch>\n"):
        raise SystemExit(f"Invalid ar magic in {deb_path}")
    pos = 8
    members = {}
    while pos < len(data):
        hdr = data[pos : pos + 60]
        if len(hdr) < 60 or hdr[58:60] != b"`\n":
            raise SystemExit(f"Corrupt ar header at offset {pos}")
        name = hdr[:16].decode("ascii").strip().rstrip("/")
        size = int(hdr[48:58].decode("ascii").strip())
        body = data[pos + 60 : pos + 60 + size]
        if len(body) != size:
            raise SystemExit(f"Truncated ar member {name}")
        members[name] = body
        pos += 60 + size + (size % 2)
    for req in ("debian-binary", "control.tar.gz", "data.tar.gz"):
        if req not in members:
            raise SystemExit(f"Missing required .deb member: {req}")
    if members["debian-binary"] != b"2.0\n":
        raise SystemExit(f"Unexpected debian-binary: {members['debian-binary']!r}")

    with tarfile.open(fileobj=io.BytesIO(gzip.decompress(members["control.tar.gz"])), mode="r:") as ctf:
        ctrl = ctf.extractfile("./control").read().decode("utf-8")
        if "Package: kamiyadown" not in ctrl or "Architecture: amd64" not in ctrl or "Recommends: ffmpeg" not in ctrl:
            raise SystemExit(f"Invalid DEBIAN/control:\n{ctrl}")

    found_gui = found_cli = found_static = False
    with tarfile.open(fileobj=io.BytesIO(gzip.decompress(members["data.tar.gz"])), mode="r:") as dtf:
        for m in dtf.getmembers():
            n = m.name.lstrip("./")
            if n == "usr/bin/kamiyadown":
                found_gui = True
                if (m.mode & 0o777) != 0o755:
                    raise SystemExit(f"Expected 0755 on usr/bin/kamiyadown, got {oct(m.mode)}")
            if n == "usr/bin/kdown":
                found_cli = True
                if (m.mode & 0o777) != 0o755:
                    raise SystemExit(f"Expected 0755 on usr/bin/kdown, got {oct(m.mode)}")
            if n == "usr/share/kamiyadown/static/index.html":
                found_static = True
            low = n.lower()
            if "corresponding-source.zip" in low:
                raise SystemExit(f"Forbidden embedded corresponding-source.zip found: {n}")
            if low.endswith("/ffmpeg") or low.endswith("/ffmpeg.exe") or low.endswith("/ffprobe"):
                raise SystemExit(f"Forbidden bundled FFmpeg binary found: {n}")
    if not (found_gui and found_cli and found_static):
        raise SystemExit(f"Missing required payload files: gui={found_gui} cli={found_cli} static={found_static}")
    print(f"Verified .deb: {deb_path.name} ({len(data)} bytes)")


def main() -> None:
    ap = argparse.ArgumentParser()
    ap.add_argument("--verify", type=Path, help="Verify an existing .deb package")
    ap.add_argument("--version", default="2.4.0")
    ap.add_argument("--gui-bin", type=Path)
    ap.add_argument("--cli-bin", type=Path)
    ap.add_argument("--static-dir", type=Path)
    ap.add_argument("--notices-dir", type=Path)
    ap.add_argument("--icon", type=Path)
    ap.add_argument("--out", type=Path)
    args = ap.parse_args()

    if args.verify:
        verify_deb(args.verify.resolve())
        return

    for req in ("gui_bin", "cli_bin", "static_dir", "notices_dir", "out"):
        if getattr(args, req) is None:
            ap.error(f"--{req.replace('_', '-')} is required when building")
    if not re.fullmatch(r"[0-9]+\.[0-9]+\.[0-9]+", args.version):
        ap.error("Version must be major.minor.patch")

    gui_bytes = args.gui_bin.read_bytes()
    cli_bytes = args.cli_bin.read_bytes()
    mtime = 0

    installed_bytes = len(gui_bytes) + len(cli_bytes)
    static_files = []
    for p in sorted(args.static_dir.rglob("*")):
        if not p.is_file():
            continue
        rel = p.relative_to(args.static_dir).as_posix()
        if "corresponding-source.zip" in rel.lower():
            continue
        b = p.read_bytes()
        static_files.append((rel, b))
        installed_bytes += len(b)

    notice_files = []
    for p in sorted(args.notices_dir.rglob("*")):
        if not p.is_file():
            continue
        rel = p.relative_to(args.notices_dir).as_posix()
        if "corresponding-source.zip" in rel.lower():
            continue
        b = p.read_bytes()
        notice_files.append((rel, b))
        installed_bytes += len(b)

    desktop = (
        "[Desktop Entry]\n"
        "Name=kamiyadown\n"
        "Comment=Unified Bilibili Downloader (GUI + kdown CLI)\n"
        "Exec=/usr/bin/kamiyadown\n"
        "Icon=kamiyadown\n"
        "Terminal=false\n"
        "Type=Application\n"
        "Categories=AudioVideo;Utility;\n"
    ).encode("utf-8")

    control = (
        f"Package: kamiyadown\n"
        f"Version: {args.version}\n"
        f"Section: video\n"
        f"Priority: optional\n"
        f"Architecture: amd64\n"
        f"Installed-Size: {max(1, installed_bytes // 1024)}\n"
        f"Recommends: ffmpeg\n"
        f"Maintainer: KamiyaShizumi <195270662+KamiyaShizumi@users.noreply.github.com>\n"
        f"Description: Unified kamiyadown desktop workbench and kdown CLI\n"
        f" Local-only loopback Bilibili media downloader with danmaku ASS and MKV multi-track support.\n"
        f" Uses external FFmpeg (not bundled). Corresponding source is published alongside this package.\n"
    ).encode("utf-8")

    control_tgz = build_tar_gz(lambda tf: (
        add_dir(tf, ".", mtime),
        add_bytes(tf, "./control", control, 0o644, mtime),
    ))

    def populate_data(tf: tarfile.TarFile) -> None:
        dirs_seen = set()
        def ensure_dirs(file_path: str) -> None:
            parts = file_path.split("/")[:-1]
            cur = "."
            for part in parts:
                cur = f"{cur}/{part}"
                if cur not in dirs_seen:
                    dirs_seen.add(cur)
                    add_dir(tf, cur, mtime)
        add_dir(tf, ".", mtime)
        ensure_dirs("./usr/bin/kamiyadown")
        add_bytes(tf, "./usr/bin/kamiyadown", gui_bytes, 0o755, mtime)
        add_bytes(tf, "./usr/bin/kdown", cli_bytes, 0o755, mtime)
        ensure_dirs("./usr/share/applications/kamiyadown.desktop")
        add_bytes(tf, "./usr/share/applications/kamiyadown.desktop", desktop, 0o644, mtime)
        if args.icon and args.icon.is_file():
            ensure_dirs("./usr/share/icons/hicolor/512x512/apps/kamiyadown.png")
            add_bytes(tf, "./usr/share/icons/hicolor/512x512/apps/kamiyadown.png", args.icon.read_bytes(), 0o644, mtime)
        for rel, b in static_files:
            dst = f"./usr/share/kamiyadown/static/{rel}"
            ensure_dirs(dst)
            add_bytes(tf, dst, b, 0o644, mtime)
        for rel, b in notice_files:
            dst = f"./usr/share/doc/kamiyadown/{rel}"
            ensure_dirs(dst)
            add_bytes(tf, dst, b, 0o644, mtime)

    data_tgz = build_tar_gz(populate_data)
    deb_bytes = b"!<arch>\n" + make_ar_member("debian-binary", b"2.0\n", mtime) + make_ar_member("control.tar.gz", control_tgz, mtime) + make_ar_member("data.tar.gz", data_tgz, mtime)
    args.out.parent.mkdir(parents=True, exist_ok=True)
    args.out.write_bytes(deb_bytes)
    verify_deb(args.out.resolve())


if __name__ == "__main__":
    main()
