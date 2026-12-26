"""Verify original license bytes and exact pinned dependencies of distribution artifacts."""
from pathlib import Path
import argparse
import hashlib
import json
import subprocess

def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("--go", default="go")
    ap.add_argument("--binary", action="append", default=[], type=Path)
    args = ap.parse_args()
    root = Path(__file__).resolve().parent.parent
    data = json.loads((root / "third_party/manifest.json").read_text(encoding="utf8"))
    comp = data["components"]
    go = {(x["name"], x["version"]): x for x in comp if x["kind"] == "go"}
    npm = {(x["name"], x["version"]): x for x in comp if x["kind"] == "npm"}
    toolchain = {x["version"] for x in comp if x["kind"] == "go-toolchain"}
    for x in comp:
        for a in x["notices"]:
            f = root / a["path"]
            if not f.is_file() or hashlib.sha256(f.read_bytes()).hexdigest() != a["sha256"]:
                raise SystemExit(f"Missing or changed original notice: {a['path']}")
    lock = json.loads((root / "source/client/package-lock.json").read_text(encoding="utf8"))["packages"]
    for key, info in lock.items():
        if not key or info.get("dev") or info.get("devOptional"):
            continue
        n = key.split("node_modules/")[-1]
        x = npm.get((n, info["version"]))
        if x is None or x["integrity"] != info.get("integrity"):
            raise SystemExit(f"Dependency notice coverage is stale: {n}")
    for f in args.binary:
        info = subprocess.check_output([args.go, "version", "-m", str(f)], text=True)
        first = info.splitlines()[0].split(": ", 1)[-1].strip()
        if first not in toolchain:
            raise SystemExit(f"Unreviewed Go runtime/compiler version: {first} ({f.name})")
        for line in info.splitlines():
            a = line.strip().split()
            if len(a) >= 4 and a[0] == "dep":
                x = go.get((a[1], a[2]))
                if x is None or x["module_sum"] != a[3]:
                    raise SystemExit(f"Missing or changed binary dependency {a[1]}@{a[2]} ({f.name})")
            if a and a[0] == "=>":
                raise SystemExit(f"Unreviewed module replacement in {f.name}; update notices and sources.")
        print(f"Verified binary dependency notices: {f.name}")
    print(f"Original notices and runtime npm lock verified; {len(comp)} audited component records.")

if __name__ == "__main__":
    main()
