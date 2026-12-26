"""Finalize a reviewed kamiyadown macOS stage on a POSIX host."""
from pathlib import Path
import argparse
import hashlib
import json
import os
import subprocess
import zipfile

def main():
    parser = argparse.ArgumentParser()
    parser.add_argument("--stage", type=Path, required=True)
    parser.add_argument("--out", type=Path, required=True)
    parser.add_argument("--go", default="go")
    parser.add_argument("--volume", default="kamiyadown Setup")
    args = parser.parse_args()
    if os.name != "posix":
        parser.error("Use a macOS/Linux host to preserve real POSIX executable permissions.")
    root = Path(__file__).resolve().parent.parent
    stage, out = args.stage.resolve(), args.out.resolve()
    if not stage.is_dir() or out.exists() or not out.parent.is_dir() or stage in out.parents:
        parser.error("Use an existing isolated stage and a new output outside that stage.")
    for rel in (
        "kamiyadown.app/Contents/MacOS/kamiyadown",
        "Install kamiyadown.app/Contents/MacOS/install-kamiyadown",
        "Uninstall kamiyadown.command",
    ):
        f = stage / rel
        if not f.is_file() or f.is_symlink() or stage not in f.resolve().parents:
            parser.error(f"Missing or unsafe stage entry: {rel}")
        f.chmod(0o755)
        if f.stat().st_mode & 0o777 != 0o755:
            parser.error(f"Executable permissions could not be set: {rel}")
    offer = stage / "kamiyadown.app/Contents/MacOS/static/corresponding-source.zip"
    if not offer.is_file() or offer.is_symlink():
        parser.error("Public DMG requires its corresponding-source archive.")
    with zipfile.ZipFile(offer) as z:
        source_manifest = json.loads(z.read("SOURCE-MANIFEST.json"))
        if not source_manifest.get("project_git_tree") or z.testzip() is not None:
            parser.error("Invalid corresponding-source archive.")
    expected_source = stage / "SOURCE-OFFER.txt"
    static_source = stage / "kamiyadown.app/Contents/MacOS/static/SOURCE-OFFER.txt"
    if not expected_source.is_file() or not static_source.is_file() or expected_source.read_bytes()!=static_source.read_bytes():
        parser.error("Missing/mismatched source offer checksum.")
    source_hash=hashlib.sha256()
    with offer.open("rb") as stream:
        for chunk in iter(lambda: stream.read(1024*1024),b""):
            source_hash.update(chunk)
    if ("SHA256: "+source_hash.hexdigest()) not in expected_source.read_text(encoding="utf8"):
        parser.error("Corresponding source archive checksum mismatch.")
    notices = json.loads((root / "scripts/distribution-notices.json").read_text(encoding="utf8"))["files"]
    for name, src in notices.items():
        expected = (root / src).read_bytes()
        for f in (stage / name, stage / "kamiyadown.app/Contents/Resources" / name):
            if not f.is_file() or f.is_symlink() or f.read_bytes() != expected:
                parser.error(f"Missing or mismatched distribution notice: {name}")
    # Recheck every included third-party notice from the exact manifest.
    third = root / "third_party"
    for target in (stage / "third_party", stage / "kamiyadown.app/Contents/Resources/third_party"):
        for source in third.rglob("*"):
            if source.is_file():
                installed = target / source.relative_to(third)
                if not installed.is_file() or installed.is_symlink() or installed.read_bytes() != source.read_bytes():
                    parser.error("Missing or mismatched third-party notice: " + str(source.relative_to(third)))
    subprocess.run([args.go, "run", "-mod=readonly", ".", "-src", str(stage),
                    "-out", str(out), "-vol", args.volume], cwd=root / "source/installer/dmgbuild", check=True)
    with out.open("rb") as f:
        f.seek(-512, os.SEEK_END)
        if f.read(4) != b"koly":
            raise RuntimeError("DMG UDIF footer missing")
    digest = hashlib.sha256()
    with out.open("rb") as f:
        for chunk in iter(lambda: f.read(1024 * 1024), b""):
            digest.update(chunk)
    print(f"{digest.hexdigest()}  {out.name}")
    print("Review signing/notarization and update release manifest only after real-device acceptance.")

if __name__ == "__main__":
    main()
