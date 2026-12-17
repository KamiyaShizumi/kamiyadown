"""Verify the compiled Windows release using an isolated database and port."""
from pathlib import Path
import argparse
import json
import shutil
import sqlite3
import subprocess
import time
import urllib.error
import urllib.request


def main():
    parser = argparse.ArgumentParser()
    parser.add_argument('--port', type=int, default=18099)
    options = parser.parse_args()
    project = Path(__file__).resolve().parent.parent
    release = project / 'kamiyadown'
    runtime = project / '.validation' / 'smoke-runtime'
    runtime.mkdir(parents=True, exist_ok=True)
    shutil.copy2(release / 'kamiyadown.exe', runtime / 'kamiyadown.exe')
    shutil.copytree(release / 'static', runtime / 'static', dirs_exist_ok=True)
    (runtime / 'bin').mkdir(exist_ok=True)
    shutil.copy2(release / 'bin' / 'ffmpeg.exe', runtime / 'bin' / 'ffmpeg.exe')
    command = [str(runtime / 'kamiyadown.exe'), '--headless', '--background', '--port', str(options.port)]
    base = f'http://127.0.0.1:{options.port}'
    checks = {}
    process = subprocess.Popen(command, cwd=project, creationflags=subprocess.CREATE_NO_WINDOW,
                               stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
    try:
        def get(path):
            with urllib.request.urlopen(base + path, timeout=5) as response:
                return response.read(), response.status
        for _ in range(50):
            if process.poll() is not None:
                raise RuntimeError('Validation server exited before it became ready')
            try:
                html, status = get('/')
                break
            except urllib.error.URLError:
                time.sleep(0.1)
        else:
            raise RuntimeError('Validation server did not become ready')
        checks['production_ui_served'] = status == 200 and b'lang="zh-CN"' in html
        fields = json.loads(get('/api/getFields')[0])
        checks['working_directory_resolved'] = Path(fields['data']['download_folder']).is_relative_to(runtime)
        startup = json.loads(get('/api/getStartup')[0])
        checks['windows_startup_status_read'] = startup['success'] and startup['data']['supported']
        requests = [
            ('startup_get_cannot_write', urllib.request.Request(base + '/api/setStartup'), 405),
            ('startup_foreign_origin_blocked', urllib.request.Request(base + '/api/setStartup', data=b'{"enabled":true}',
                headers={'Content-Type': 'application/json', 'Origin': 'https://untrusted.example'}), 403),
            ('startup_rebound_host_blocked', urllib.request.Request(base + '/api/setStartup', data=b'{"enabled":true}',
                headers={'Content-Type': 'application/json', 'Host': f'attacker.invalid:{options.port}',
                         'Origin': f'http://attacker.invalid:{options.port}'}), 403),
        ]
        for name, request, expected in requests:
            try:
                urllib.request.urlopen(request, timeout=5).close()
                checks[name] = False
            except urllib.error.HTTPError as error:
                checks[name] = error.code == expected
        with sqlite3.connect(runtime / 'data.db') as db:
            db.execute('INSERT INTO task(bvid,cid,format,title,owner,cover,status,folder,duration,download_type) VALUES(?,?,?,?,?,?,?,?,?,?)',
                       ('BV1KX4y1V7sA', 123, 80, 'validation-sentinel', 'fixture', '', 'waiting', str(runtime / 'download'), 1, 'merge'))
            task_id = db.execute('SELECT last_insert_rowid()').fetchone()[0]
        subprocess.run(command, cwd=project, creationflags=subprocess.CREATE_NO_WINDOW, timeout=10, capture_output=True)
        with sqlite3.connect(runtime / 'data.db') as db:
            checks['second_launch_preserves_active_tasks'] = db.execute('SELECT status FROM task WHERE id=?', (task_id,)).fetchone()[0] == 'waiting'
            db.execute('DELETE FROM task WHERE id=?', (task_id,))
        (project / '.validation' / 'runtime-smoke.json').write_text(json.dumps(checks, indent=2) + '\n', encoding='utf-8')
        print(json.dumps(checks, indent=2))
        if not all(checks.values()):
            raise SystemExit(1)
    finally:
        if process.poll() is None:
            process.terminate()
            process.wait(timeout=5)


if __name__ == '__main__':
    main()
