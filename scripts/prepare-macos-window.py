from pathlib import Path
import argparse,importlib.util,shutil,plistlib,json,struct
p=argparse.ArgumentParser();p.add_argument('--binaries',type=Path,required=True);p.add_argument('--out',type=Path,required=True);a=p.parse_args()
r=Path(__file__).resolve().parent.parent
if a.out.exists():raise SystemExit('Output must be a new directory')
a.out.mkdir(parents=True)
spec=importlib.util.spec_from_file_location('mac',r/'scripts/build-macos-assets.py');mac=importlib.util.module_from_spec(spec);spec.loader.exec_module(mac)
app=a.out/'KamiyaDown.app.pending';c=app/'Contents';m=c/'MacOS';m.mkdir(parents=True)
for name in ['kamiyadown-service','kdown']:
 for arch,cpu in [('arm64',0x100000c),('amd64',0x1000007)]:
  b=(a.binaries/(name+'-'+arch)).read_bytes();assert struct.unpack_from('<I',b)[0]==0xfeedfacf and struct.unpack_from('<I',b,4)[0]==cpu
 mac.build_universal_macho(a.binaries/(name+'-arm64'),a.binaries/(name+'-amd64'),m/name)
 (m/name).chmod(0o755)
baseline=r/'artifacts/baseline-app/Contents'
for folder in ['Resources','MacOS/static']:
 if (baseline/folder).exists():shutil.copytree(baseline/folder,c/folder,dirs_exist_ok=True)
info=plistlib.loads((baseline/'Info.plist').read_bytes());info.update(CFBundleExecutable='kamiyadown',LSMinimumSystemVersion='13.0',NSAppTransportSecurity={'NSAllowsLocalNetworking':True})
(c/'Info.plist').write_bytes(plistlib.dumps(info))
shutil.copy2(r/'source/desktop-macos/Main.swift',a.out/'Main.swift');shutil.copy2(r/'scripts/finalize-macos-window.sh',a.out/'finalize-macos-window.sh');(a.out/'finalize-macos-window.sh').chmod(0o755)
assert not list(app.rglob('ffmpeg')) and not list(app.rglob('ffprobe'))
(a.out/'STATUS.json').write_text(json.dumps({'version':'2.4.0','baseline':'609d46614de9335e13eb09b520b96bc49160bb45','native_gui':'PENDING_MAC_SWIFTC','architectures':['arm64','x86_64'],'ffmpeg':'external-user-provided','lan':'removed'},indent=2))
print(a.out)
