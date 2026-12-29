"""Generate/verify x64 Windows PE version resources from the single runtime version."""
from __future__ import annotations
import argparse, hashlib, json, os, re, subprocess, tempfile
from pathlib import Path
ROOT = Path(__file__).resolve().parents[1]
ICON = ROOT / "source/client/public/favicon.ico"
MANIFEST = ROOT / "source/branding/windows-resource.json"
# (Go package directory, PE OriginalFilename, PE FileDescription)
TARGETS = [
    ("source/server", "kamiyadown.exe", "KamiyaDown"),
    ("source/server/cmd/kdown", "kdown.exe", "KamiyaDown command-line client"),
    ("source/installer/windows", "kamiyadown-setup.exe", "KamiyaDown Setup"),
]
def sha(p): return hashlib.sha256(p.read_bytes()).hexdigest()
def app_version():
    text=(ROOT / "source/server/common/version.go").read_text("utf-8")
    num=re.search(r'(?m)^\s*Version\s*=\s*"(\d+\.\d+\.\d+)"',text)
    tag=re.search(r'(?m)^\s*VersionTag\s*=\s*"v(\d+\.\d+\.\d+)"',text)
    if not num or not tag or num[1]!=tag[1] or any(int(v)>65535 for v in num[1].split(".")):
        raise SystemExit("Invalid or inconsistent runtime version/tag")
    return num[1]
def rc(folder, filename,desc,version):
    icon=os.path.relpath(ICON, ROOT/folder).replace("\\","/")
    return (f'''1 ICON "{icon}"

1 VERSIONINFO
FILEVERSION {version.replace(".",",")},0
PRODUCTVERSION {version.replace(".",",")},0
FILEOS 0x40004
FILETYPE 0x1
BEGIN
  BLOCK "StringFileInfo"
  BEGIN
    BLOCK "040904B0"
    BEGIN
      VALUE "CompanyName", "KamiyaShizumi"
      VALUE "FileDescription", "{desc}"
      VALUE "FileVersion", "{version}"
      VALUE "InternalName", "{Path(filename).stem}"
      VALUE "LegalCopyright", "Copyright (c) KamiyaShizumi"
      VALUE "OriginalFilename", "{filename}"
      VALUE "ProductName", "kamiyadown"
      VALUE "ProductVersion", "{version}"
    END
  END
  BLOCK "VarFileInfo"
  BEGIN
    VALUE "Translation", 0x0409, 1200
  END
END
''').encode("ascii")
def run():
    ap=argparse.ArgumentParser(description=__doc__);ap.add_argument("--regenerate",metavar="WINDRES",help="explicitly recompile three architecture-specific resource objects")
    args=ap.parse_args();version=app_version(); expected={"architecture":"windows/amd64","version":version,"icon_sha256":sha(ICON),"targets":{}}
    for folder,name,desc in TARGETS:
        directory=ROOT/folder; src=directory/"app_windows.rc"; obj=directory/"app_windows_amd64.syso"
        wanted=rc(folder,name,desc,version)
        if args.regenerate:
            src.write_bytes(wanted)
            with tempfile.TemporaryDirectory() as tmp:
                # llvm-windres writes a real COFF timestamp; type-stable objects allow reproducible builds.
                output=Path(tmp)/"resource.obj"
                subprocess.run([args.regenerate,"--target=pe-x86-64","--input="+src.name,
                    "--output="+str(output),"--output-format=coff"],cwd=directory,check=True)
                data=bytearray(output.read_bytes())
                if data[:2]!=b"\x64\x86": raise ValueError("Expected x86-64 COFF")
                data[4:8]=bytes(4)
                obj.write_bytes(data)
        if not src.is_file() or src.read_bytes().replace(b"\r\n",b"\n")!=wanted or not obj.is_file():
            raise SystemExit("Stale Windows resource: "+folder+"; regenerate from runtime version")
        data=obj.read_bytes()
        if data[:2]!=b"\x64\x86" or name.encode("utf-16-le") not in data or version.encode("utf-16-le") not in data:
            raise SystemExit("Unexpected version or identity in the compiled object: "+folder)
        expected["targets"][folder]={"file":name,"rc_lf_sha256":hashlib.sha256(wanted).hexdigest(),"object_sha256":sha(obj)}
    if args.regenerate:
        MANIFEST.write_bytes((json.dumps(expected,indent=2)+"\n").encode("utf-8"))
    if json.loads(MANIFEST.read_text("utf-8-sig"))!=expected: raise SystemExit("Windows resource manifest mismatch")
    print("Windows PE source and objects: 3/3 match "+version)
if __name__=="__main__": run()
