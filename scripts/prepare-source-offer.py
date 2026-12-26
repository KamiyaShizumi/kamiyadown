"""Create a corresponding-source release asset from an exact clean Git tree.

Only tracked source files, checksum-verified Go module ZIPs, and pinned npm
distribution/source packages are included. No Git metadata, account data,
runtime databases, private build caches, or locally installed FFmpeg.
"""
from pathlib import Path, PurePosixPath
import argparse
import base64
import hashlib
import io
import json
import re
import subprocess
import zipfile

def sha256(f):
    h = hashlib.sha256()
    with f.open("rb") as stream:
        for chunk in iter(lambda: stream.read(1024 * 1024), b""):
            h.update(chunk)
    return h.hexdigest()

def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("--tree", default="HEAD", help="reviewed Git commit/tree (default: clean HEAD)")
    ap.add_argument("--go-cache", required=True, type=Path)
    ap.add_argument("--npm-cache", required=True, type=Path)
    ap.add_argument("--out", required=True, type=Path)
    args = ap.parse_args()
    root = Path(__file__).resolve().parent.parent
    out = args.out.resolve()
    if out.exists() or not out.parent.is_dir():
        ap.error("Source asset output must be a new file in an existing directory.")
    safe_dir = f"safe.directory={root.as_posix()}"
    def git(*args):
        return subprocess.check_output(["git", "-c", safe_dir, "-C", str(root), *args])
    if not re.fullmatch(r"HEAD|[0-9a-fA-F]{40}",args.tree):
        ap.error("Use HEAD or an exact, approved 40-digit commit/tree SHA.")
    tree = git("rev-parse", args.tree + "^{tree}").decode().strip()
    subprocess.run(["git","-c",safe_dir,"-C",str(root),"diff","--quiet",tree,"--"],check=True)
    if git("ls-files","--others","--exclude-standard").strip():
        ap.error("Untracked source files present; review/commit before preparing release source.")
    dep = json.loads((root / "third_party/manifest.json").read_text(encoding="utf8"))
    sources = []
    for m in dep["components"]:
        name, ver = m["name"], m["version"]
        if m["kind"] == "go":
            d = args.go_cache / "cache/download" / name / "@v"
            f = d / (ver + ".zip")
            zh = d / (ver + ".ziphash")
            if not f.is_file() or sha256(f) != m["source_sha256"] or not zh.is_file() or zh.read_text().strip() != m["module_sum"]:
                ap.error(f"Source package missing/mismatched: Go {name}@{ver}")
            sources.append((f, f"dependencies/go/{name}/@v/{ver}.zip"))
            for ext in (".mod", ".info"):
                q = d / (ver+ext)
                if q.is_file():
                    sources.append((q, f"dependencies/go/{name}/@v/{ver}{ext}"))
        elif m["kind"] == "npm":
            scheme, encoded = m["integrity"].split("-", 1)
            if scheme not in ("sha512","sha256"):
                ap.error(f"Unsupported npm integrity scheme {scheme}")
            val = base64.b64decode(encoded, validate=True)
            hexsum = val.hex()
            f = args.npm_cache / "_cacache/content-v2" / scheme / hexsum[:2] / hexsum[2:4] / hexsum[4:]
            if not f.is_file() or hashlib.new(scheme, f.read_bytes()).digest() != val:
                ap.error(f"Source package missing/mismatched: npm {name}@{ver}")
            sources.append((f, f"dependencies/npm/{name}@{ver}.tgz"))
    # Archive only repository-tracked source from the reviewed tree; license/notice
    # files and scripts form part of the corresponding source.
    bad = re.compile(r"(?:^|/)(?:\.git|\.env(?:\..*)?|\.tools|\.build|\.validation|node_modules|data\.db|releases)(?:/|$)|\.(?:db|sqlite|pem|p12|pfx|key|har|exe|dmg)$", re.I)
    members = []
    for row in git("ls-tree", "-rz", tree).split(b"\0"):
        if not row:
            continue
        head, rawname = row.split(b"\t", 1)
        mode, kind, oid = head.decode("ascii").split()
        name = rawname.decode("utf8")
        q = PurePosixPath(name)
        if kind != "blob" or mode not in ("100644","100755") or q.is_absolute() or ".." in q.parts or bad.search(name):
            ap.error("Unsafe tracked source filename/mode; review the clean tree before distribution.")
        members.append((mode, oid, name))
    # cat-file returns original blob bytes (unlike Windows' archive EOL conversion).
    proc = subprocess.Popen(["git","-C",str(root),"cat-file","--batch"],stdin=subprocess.PIPE,stdout=subprocess.PIPE)
    try:
        with zipfile.ZipFile(out, "x", compression=zipfile.ZIP_DEFLATED, allowZip64=True) as target:
            for mode, oid, name in members:
                proc.stdin.write((oid+"\n").encode("ascii")); proc.stdin.flush()
                h, t, size = proc.stdout.readline().decode("ascii").split()
                if h!=oid or t!="blob":
                    raise RuntimeError("Git object identity mismatch")
                data=proc.stdout.read(int(size)); proc.stdout.read(1)
                if hashlib.sha1(("blob "+str(len(data))+"\0").encode()+data).hexdigest()!=oid:
                    raise RuntimeError("Git object integrity mismatch")
                zi=zipfile.ZipInfo("project/"+name);zi.create_system=3;zi.external_attr=int(mode,8)<<16
                zi.compress_type=zipfile.ZIP_DEFLATED;target.writestr(zi,data)
            for f,name in sources:
                target.write(f,name,compress_type=zipfile.ZIP_STORED)
            target.writestr("SOURCE-MANIFEST.json",json.dumps({"project_git_tree":tree,"tracked_files":len(members),"source_archives":len(sources),"third_party_manifest":"project/third_party/manifest.json"},indent=2)+"\n")
            target.writestr("START-HERE.txt", "kamiyadown corresponding-source companion\n"
                "The project/ tree is the reviewed source, with build scripts and lockfiles.\n"
                "dependencies/ includes byte-verified Go module source ZIPs and exact npm packages used in this release.\n"
                "See project/third_party/manifest.json for upstream Git commits, version links, and original license texts.\n"
                "See project/README.md and docs/RELEASE.md for build instructions. "
                "Use the pinned general-purpose toolchains and public registry sources described there; "
                "the npm packages can be added to a local npm cache and Go modules to a file GOPROXY.\n"
                "Source archive does not contain runtime media, local credentials, or private Git history.\n")
    finally:
        proc.stdin.close();proc.wait()
    file_count=len(members)
    print(f"{sha256(out)}  {out.name}; git tree {tree}; tracked {file_count}; dependency objects {len(sources)}")

if __name__ == "__main__":
    main()
