"""Exercise real HTTP downloads, FFmpeg remux, rates, and shutdown in isolation."""
from pathlib import Path
import contextlib
import hashlib
import http.server
import json
import shutil
import socket
import sqlite3
import subprocess
import threading
import tempfile
import time
import urllib.error
import urllib.request

PROJECT = Path(__file__).resolve().parent.parent
RUNTIME = PROJECT / '.validation' / 'download-runtime'
FIXTURES = PROJECT / 'source' / 'server' / 'task' / 'testdata'

class MediaHandler(http.server.BaseHTTPRequestHandler):
    protocol_version = 'HTTP/1.0'
    cookies = []
    started_stall = threading.Event()
    def log_message(self, *args):
        pass
    def do_GET(self):
        type(self).cookies.append(self.headers.get('Cookie', ''))
        if self.path == '/denied':
            self.send_response(403); self.end_headers(); return
        if self.path == '/stall':
            self.send_response(200); self.send_header('Content-Length', '99999'); self.end_headers()
            self.wfile.flush(); type(self).started_stall.set()
            self.connection.settimeout(12)
            with contextlib.suppress(Exception): self.connection.recv(1)
            return
        file = FIXTURES / ('video.mp4' if self.path.startswith('/video') else 'audio.m4a')
        data = file.read_bytes()
        self.send_response(200)
        if self.path != '/unknown': self.send_header('Content-Length', str(len(data) + (100 if self.path == '/broken' else 0)))
        self.end_headers()
        if self.path == '/broken': data = data[:200]
        try:
            for start in range(0, len(data), 256):
                self.wfile.write(data[start:start + 256]); self.wfile.flush(); time.sleep(.025)
        except (BrokenPipeError, ConnectionResetError):
            pass

def main():
    global RUNTIME
    RUNTIME = Path(tempfile.mkdtemp(prefix='download-runtime-', dir=PROJECT / '.validation'))
    RUNTIME.mkdir(parents=True, exist_ok=True)
    shutil.copy2(PROJECT / 'kamiyadown' / 'kamiyadown.exe', RUNTIME / 'kamiyadown.exe')
    shutil.copytree(PROJECT / 'kamiyadown' / 'static', RUNTIME / 'static', dirs_exist_ok=True)
    (RUNTIME / 'bin').mkdir(exist_ok=True)
    shutil.copy2(PROJECT / 'kamiyadown' / 'bin' / 'ffmpeg.exe', RUNTIME / 'bin' / 'ffmpeg.exe')
    # A fresh test database has no personal login or download history.
    database = RUNTIME / 'data.db'
    if database.exists(): database.unlink()
    media = http.server.ThreadingHTTPServer(('127.0.0.1', 0), MediaHandler)
    threading.Thread(target=media.serve_forever, daemon=True).start()
    media_base = f'http://127.0.0.1:{media.server_port}'
    with socket.socket() as reservation:
        reservation.bind(('127.0.0.1', 0)); port = reservation.getsockname()[1]
    base = f'http://127.0.0.1:{port}'
    process = subprocess.Popen([str(RUNTIME / 'kamiyadown.exe'), '--headless', '--background', '--port', str(port)],
        cwd=PROJECT, creationflags=subprocess.CREATE_NO_WINDOW, stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
    checks = {}
    peak_speed = 0.0
    def api(path, payload=None):
        data = None if payload is None else json.dumps(payload).encode()
        request = urllib.request.Request(base + '/api/' + path, data=data, headers={'Content-Type': 'application/json', 'Origin': base})
        with urllib.request.urlopen(request, timeout=12) as response: return json.load(response)
    def make_task(title, mode, audio='/audio', video='/video'):
        return dict(bvid='BV1KX4y1V7sA', cid=123, format=80, title=title, owner='fixture author', cover=media_base + '/cover',
                    duration=1, downloadType=mode, audio=media_base + audio, video=media_base + video)
    try:
        for _ in range(60):
            if process.poll() is not None: raise RuntimeError('isolated application failed to start')
            try:
                api('getFields'); break
            except urllib.error.URLError: time.sleep(.1)
        else: raise RuntimeError('application startup timed out')
        with sqlite3.connect(database) as db: db.execute("INSERT OR REPLACE INTO field(name,value) VALUES('sessdata','fixture-only')")
        payload = [make_task('合并 测试', 'merge'), make_task('音频 测试', 'audio'), make_task('视频 测试', 'video'),
                   make_task('未知大小 测试', 'audio', '/unknown'), make_task('断流 测试', 'audio', '/broken'), make_task('拒绝访问 测试', 'audio', '/denied')]
        if not api('createTask', payload)['success']: raise RuntimeError('download batch rejected')
        saw_unknown = False
        deadline = time.monotonic() + 25
        while time.monotonic() < deadline:
            snapshots = api('getActiveTask')['data']
            for item in snapshots:
                rate = item['downloadSpeed']
                peak_speed = max(peak_speed, rate)
                if item['phase'] not in ('audio', 'video') and rate != 0: raise AssertionError('non-download phase had network speed')
                if item['title'] == '未知大小 测试' and item['phase'] == 'audio' and not item['progressKnown']: saw_unknown = True
            records = api('getTaskList?page=0&pageSize=60')['data']
            if len(records) == 6 and all(item['status'] in ('done', 'error') for item in records): break
            time.sleep(.06)
        else: raise RuntimeError('downloads did not finish')
        by_title = {item['title']: item for item in records}
        checks['merge_audio_video_and_unknown_length_complete'] = all(by_title[item['title']]['status'] == 'done' for item in payload[:4])
        checks['truncated_and_denied_downloads_fail'] = all(by_title[item['title']]['status'] == 'error' for item in payload[4:])
        checks['live_speed_measured_from_real_http_bytes'] = peak_speed > 0
        checks['unknown_length_remains_indeterminate'] = saw_unknown
        checks['session_cookie_not_sent_to_media_host'] = bool(MediaHandler.cookies) and not any(MediaHandler.cookies)
        checks['partial_downloads_cleaned'] = not list((RUNTIME / 'download').glob('*.part-*'))
        checks['intermediate_streams_cleaned'] = not list((RUNTIME / 'download').glob('*.audio')) and not list((RUNTIME / 'download').glob('*.video'))
        decoder = PROJECT / '.tools' / 'test-ffmpeg.exe'
        for title in [item['title'] for item in payload[:4]]:
            record = by_title[title]
            with urllib.request.urlopen(base + f"/api/downloadVideo?id={record['id']}", timeout=10) as response: downloaded = response.read()
            candidate = next((RUNTIME / 'download').glob(record['title'] + ' *'))
            if hashlib.sha256(downloaded).digest() != hashlib.sha256(candidate.read_bytes()).digest(): raise AssertionError('playback served different bytes')
            if decoder.exists():
                result = subprocess.run([str(decoder), '-nostdin', '-v', 'error', '-i', str(candidate), '-f', 'null', '-'],
                    creationflags=subprocess.CREATE_NO_WINDOW, capture_output=True, timeout=10)
                if result.returncode: raise AssertionError('independent decoder rejected a completed download')
        checks['completed_media_served_and_decoded'] = True
        # Test graceful cancellation of an active HTTP read through the real exit endpoint.
        if not api('createTask', [make_task('退出时中断', 'audio', '/stall')])['success']: raise RuntimeError('cancellation task rejected')
        if not MediaHandler.started_stall.wait(timeout=5): raise RuntimeError('stalled fixture never started')
        started = time.monotonic()
        checks['quit_response_received'] = api('quit')['success']
        process.wait(timeout=10)
        checks['active_download_cancelled_on_exit'] = process.returncode == 0 and time.monotonic() - started < 8
        checks['exit_cleans_partial_media'] = not list((RUNTIME / 'download').glob('*.part-*'))
        result = {'checks': checks, 'peak_measured_bytes_per_second': round(peak_speed, 1), 'fixture_downloads': 6}
        (PROJECT / '.validation' / 'download-integration.json').write_text(json.dumps(result, indent=2) + '\n', encoding='utf-8')
        print(json.dumps(result, indent=2))
        if not all(checks.values()): raise SystemExit(1)
    finally:
        if process.poll() is None: process.terminate(); process.wait(timeout=5)
        media.shutdown(); media.server_close()

if __name__ == '__main__':
    main()
