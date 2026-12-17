"""Check exported image sizes and compare every PE icon with its ICO source."""
from pathlib import Path
import ctypes
import hashlib
import json
import os
import struct
import sys
from datetime import datetime, timezone

ROOT = Path(__file__).resolve().parent.parent
release = (ROOT / (sys.argv[1] if len(sys.argv) > 1 else 'kamiyadown')).resolve()
public = ROOT / 'source/client/public'
checks = {}

def digest(data):
    return hashlib.sha256(data).hexdigest()

def png_size(data):
    assert data[:8] == b'\x89PNG\r\n\x1a\n'
    return struct.unpack_from('>II', data, 16)

def ico_frames(data):
    reserved, kind, count = struct.unpack_from('<HHH', data)
    assert reserved == 0 and kind == 1 and count == 9
    frames = []
    for index in range(count):
        w, h, colors, reserved, planes, bits, length, offset = struct.unpack_from('<BBBBHHII', data, 6 + index * 16)
        w, h = w or 256, h or 256
        assert w == h and planes == 1 and bits == 32 and length > 0
        assert offset >= 6 + count * 16 and offset + length <= len(data)
        body = data[offset:offset + length]
        if w == 256:
            assert png_size(body) == (w, h)
        else:
            header, bw, bh, planes, bits = struct.unpack_from('<IiiHH', body)
            assert header == 40 and bw == w and bh == 2 * h and bits == 32
            assert len(body) == 40 + w * h * 4 + ((w + 31) // 32) * 4 * h
        frames.append({'size': w, 'body': body})
    assert [f['size'] for f in frames] == [16, 20, 24, 32, 40, 48, 64, 128, 256]
    return frames

def pe_resources(data):
    pe = struct.unpack_from('<I', data, 60)[0]
    assert data[pe:pe + 4] == b'PE\x00\x00'
    section_count = struct.unpack_from('<H', data, pe + 6)[0]
    optional_size = struct.unpack_from('<H', data, pe + 20)[0]
    optional = pe + 24
    assert struct.unpack_from('<H', data, optional)[0] == 0x20b
    resource_rva = struct.unpack_from('<I', data, optional + 112 + 2 * 8)[0]
    sections = []
    for index in range(section_count):
        offset = optional + optional_size + index * 40
        virtual_size, rva, raw_size, raw_offset = struct.unpack_from('<IIII', data, offset + 8)
        sections.append((rva, max(virtual_size, raw_size), raw_offset))
    def file_offset(rva):
        for start, length, raw in sections:
            if start <= rva < start + length:
                return raw + rva - start
        raise AssertionError('Resource RVA does not belong to a PE section')
    base = file_offset(resource_rva)
    result = {}
    def walk(relative, path=()):
        offset = base + relative
        named, ids = struct.unpack_from('<HH', data, offset + 12)
        for index in range(named + ids):
            name, child = struct.unpack_from('<II', data, offset + 16 + index * 8)
            assert not name & 0x80000000, 'Expected numeric icon resource IDs'
            key = path + (name,)
            if child & 0x80000000:
                walk(child & 0x7fffffff, key)
            else:
                rva, size = struct.unpack_from('<II', data, base + child)
                start = file_offset(rva)
                result[key] = data[start:start + size]
    walk(0)
    return result

icon = (public / 'favicon.ico').read_bytes()
frames = ico_frames(icon)
checks['ico_has_nine_valid_sizes'] = True
checks['svg_matches_master'] = (ROOT / 'source/branding/app-icon.svg').read_bytes() == (public / 'favicon.svg').read_bytes() == (release / 'static/favicon.svg').read_bytes()
checks['deployed_ico_matches_source'] = icon == (release / 'static/favicon.ico').read_bytes()
checks['png_32_correct'] = png_size((public / 'favicon-32x32.png').read_bytes()) == (32, 32) and (public / 'favicon-32x32.png').read_bytes() == (release / 'static/favicon-32x32.png').read_bytes()
checks['png_512_correct'] = png_size((public / 'app-icon-512.png').read_bytes()) == (512, 512) and (public / 'app-icon-512.png').read_bytes() == (release / 'static/app-icon-512.png').read_bytes()
checks['master_png_1024_correct'] = png_size((ROOT / 'source/branding/app-icon.png').read_bytes()) == (1024, 1024)
executable = release / 'kamiyadown.exe'
resources = pe_resources(executable.read_bytes())
groups = [value for key, value in resources.items() if key[0] == 14]
assert len(groups) == 1
group = groups[0]
reserved, kind, count = struct.unpack_from('<HHH', group)
assert reserved == 0 and kind == 1 and count == len(frames)
for index, frame in enumerate(frames):
    width, height, colors, reserved, planes, bits, length, resource_id = struct.unpack_from('<BBBBHHIH', group, 6 + index * 14)
    assert (width or 256) == (height or 256) == frame['size']
    payloads = [value for key, value in resources.items() if key[:2] == (3, resource_id)]
    assert len(payloads) == 1 and payloads[0] == frame['body'] and length == len(frame['body'])
checks['all_embedded_frames_match_ico'] = True
checks['exactly_nine_icon_resources'] = sum(key[0] == 3 for key in resources) == 9
if os.name == 'nt':
    from ctypes import wintypes
    user32 = ctypes.WinDLL('user32', use_last_error=True)
    shell32 = ctypes.WinDLL('shell32', use_last_error=True)
    user32.LoadImageW.argtypes = [wintypes.HINSTANCE, wintypes.LPCWSTR, wintypes.UINT, ctypes.c_int, ctypes.c_int, wintypes.UINT]
    user32.LoadImageW.restype = wintypes.HANDLE
    user32.DestroyIcon.argtypes = [wintypes.HANDLE]
    for frame in frames:
        handle = user32.LoadImageW(None, str(public / 'favicon.ico'), 1, frame['size'], frame['size'], 0x10)
        assert handle, f'Windows could not decode ICO at {frame["size"]}px'
        user32.DestroyIcon(handle)
    checks['windows_decodes_all_nine_sizes'] = True
    shell32.ExtractIconExW.argtypes = [wintypes.LPCWSTR, ctypes.c_int, ctypes.POINTER(wintypes.HANDLE), ctypes.POINTER(wintypes.HANDLE), wintypes.UINT]
    shell32.ExtractIconExW.restype = wintypes.UINT
    large, small = wintypes.HANDLE(), wintypes.HANDLE()
    extracted = shell32.ExtractIconExW(str(executable), 0, ctypes.byref(large), ctypes.byref(small), 1)
    assert extracted >= 1 and large.value and small.value
    user32.DestroyIcon(large)
    user32.DestroyIcon(small)
    checks['windows_extracts_exe_icons'] = True
assert all(checks.values()), checks
result = {'checked_at': datetime.now(timezone.utc).isoformat(), 'release': str(release), 'entry_sha256': digest((release / 'static/index.html').read_bytes()), 'executable_sha256': digest(executable.read_bytes()), 'ico_sha256': digest(icon), 'sizes': [f['size'] for f in frames], 'checks': checks, 'passed': True}
(ROOT / '.validation/icon/assets.json').write_text(json.dumps(result, indent=2), encoding='utf-8')
print(json.dumps(result, indent=2))
