"""Compile an isolated host with already installed, hash-locked SDK files. No launch."""
from pathlib import Path
import argparse, hashlib, json, shutil, subprocess, sys

root = Path(__file__).resolve().parent
assert Path.cwd().resolve() == root, 'Run from the extracted increment directory'
parser = argparse.ArgumentParser()
parser.add_argument('--compiler', required=True, type=Path)
parser.add_argument('--core', required=True, type=Path)
parser.add_argument('--loader', required=True, type=Path)
args = parser.parse_args()
assert sys.platform == 'win32', 'Windows build only'
assert shutil.disk_usage(root).free >= 16 * 1024**3, '16 GiB disk stop'
pins = json.loads((root / 'WINDOWS-SDK.json').read_text(encoding='utf-8'))
for path in [args.core, args.loader]:
    assert path.name in pins and hashlib.sha256(path.read_bytes()).hexdigest() == pins[path.name]
assert args.compiler.is_file()
out = root / 'windows-rebuild'
assert not out.exists(), 'Preserve previous outputs; extract to a new directory'
out.mkdir()
for path in [args.core, args.loader]:
    shutil.copy2(path, out / path.name)
command = [str(args.compiler.resolve()), '/nologo', '/target:winexe', '/platform:x64',
           '/optimize+', '/langversion:latest',
           '/win32icon:' + str(root / 'source/client/public/favicon.ico'),
           '/out:' + str(out / 'KamiyaDown.exe')]
command += ['/reference:' + name for name in ['System.dll', 'System.Core.dll',
            'System.Drawing.dll', 'System.Windows.Forms.dll', 'System.Web.Extensions.dll']]
command += ['/reference:' + str(out / args.core.name),
            '/resource:' + str(root / 'source/desktop-windows/Bootstrap.js') + ',KamiyaDown.Bootstrap',
            '/resource:' + str(root / 'windows/route-cases.json') + ',KamiyaDown.RouteCases']
command += [str(path) for path in sorted((root / 'source/desktop-windows').glob('*.cs'))]
result = subprocess.run(command, cwd=root, capture_output=True)
(out / 'build.log').write_bytes(result.stdout + result.stderr)
print('Compiler exit:', result.returncode, 'Output:', out)
raise SystemExit(result.returncode)
