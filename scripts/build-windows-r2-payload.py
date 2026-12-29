"""Stage Windows 2.4.0 packaging revision 2 using the validated first-edition payload.
Only three executables' PE metadata and the embedded corresponding-source references change.
No media, user install or profile is used; the baseline is the published Setup by SHA-256.
"""
import argparse, hashlib, io, json, pathlib, struct, zipfile
from pathlib import Path
BASELINE = "861103a6a1d55eb5ccc932b6275b0c0ded18884fa0786d9368e45da6bd3e7e4c"
OLD_SOURCE = "kamiyadown-v2.4.0-corresponding-source.zip"
NEW_SOURCE = "kamiyadown-v2.4.0-windows-r2-corresponding-source.zip"
OLD_SOURCE_SHA = "b32dcd0507819f2cbc824a2503b393e18480817730f6bbf04bf0937772524def"
ROOT = Path(__file__).resolve().parents[1]
def digest(v): return hashlib.sha256(v).hexdigest()
def payload(blob):
    if digest(blob)!=BASELINE: raise ValueError("The original Windows installer SHA256 does not match v2.4.0")
    offset=0; found=[]
    while True:
        e=blob.find(b"PK\x05\x06",offset)
        if e<0: break
        offset=e+4
        if e+22>len(blob): continue
        disk,cdisk,entries,n,size,off,com=struct.unpack_from("<4H2IH",blob,e+4)
        s=e-size-off
        if disk or cdisk or entries!=n or n<3 or s<0 or blob[s:s+4]!=b"PK\x03\x04" or e+22+com>len(blob): continue
        z=zipfile.ZipFile(io.BytesIO(blob[s:e+22+com])); names=[i.filename.replace("\\","/") for i in z.infolist()]
        if "kamiyadown.exe" in names and "kdown.exe" in names:
            if z.testzip() or len(set(names))!=len(names): raise ValueError("Invalid payload")
            found.append(z)
    if len(found)!=1: raise ValueError("Expected a unique trusted Windows payload")
    return found[0]
def main():
    ap=argparse.ArgumentParser(description=__doc__)
    for arg in ["base-setup","backend","cli","source-zip","output"]:ap.add_argument("--"+arg,type=Path,required=True)
    a=ap.parse_args()
    if a.source_zip.name!=NEW_SOURCE: raise ValueError("Use the revision-specific source filename")
    with zipfile.ZipFile(a.source_zip) as z:
        source_manifest=json.loads(z.read("SOURCE-MANIFEST.json"))
        if not source_manifest.get("project_git_tree"):raise ValueError("Source offer lacks Git tree")
    replacements={"kamiyadown.exe":a.backend.read_bytes(),"kdown.exe":a.cli.read_bytes()}
    modified=set();new_hash=digest(a.source_zip.read_bytes())
    with payload(a.base_setup.read_bytes()) as old, zipfile.ZipFile(a.output,"x",compression=zipfile.ZIP_DEFLATED) as out:
        for rec in old.infolist():
            n=rec.filename.replace("\\","/");data=old.read(rec.filename)
            if n in replacements: data=replacements[n]; modified.add(n)
            elif n in {"SOURCE-OFFER.txt","static/SOURCE-OFFER.txt"}:
                if OLD_SOURCE.encode() not in data or OLD_SOURCE_SHA.encode() not in data: raise ValueError("Unexpected old source note")
                data=data.replace(OLD_SOURCE.encode(),NEW_SOURCE.encode()).replace(OLD_SOURCE_SHA.encode(),new_hash.encode()); modified.add(n)
            elif n=="static/source-offer.html":
                # Only the source ZIP's displayed basename changes; the browser UI is unchanged.
                expected=(ROOT/"source/client/public/source-offer.html").read_bytes()
                if data.replace(b"\r\n",b"\n")!=expected.replace(b"\r\n",b"\n") or data.count(OLD_SOURCE.encode())!=3:
                    raise ValueError("Unexpected source-offer page")
                data=data.replace(OLD_SOURCE.encode(),NEW_SOURCE.encode()); modified.add(n)
            zi=zipfile.ZipInfo(n,(1980,1,1,0,0,0));zi.create_system=3
            zi.external_attr=rec.external_attr;zi.compress_type=zipfile.ZIP_STORED if rec.is_dir() else zipfile.ZIP_DEFLATED
            out.writestr(zi,data)
    if modified!={"kamiyadown.exe","kdown.exe","SOURCE-OFFER.txt","static/SOURCE-OFFER.txt","static/source-offer.html"}:
        raise ValueError("Unexpected payload changes")
    print("Verified original installer and preserved all payload contents except: "+", ".join(sorted(modified)))
if __name__=="__main__":main()
