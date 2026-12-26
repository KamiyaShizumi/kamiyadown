#!/usr/bin/env python3
"""Cross-platform regression test for macOS .pkg scripts/postinstall symlink safety & $3 target volume.

Builds a synthetic stage archive via build-macos-stage.py, verifies --verify, extracts
scripts/postinstall from the archive, and exercises 7 isolated scenarios with POSIX sh.
"""
from pathlib import Path
import gzip
import io
import os
import shutil
import subprocess
import sys
import tarfile
import tempfile

EXPECTED_TARGET = "/Applications/kamiyadown.app/Contents/MacOS/kdown"


def find_posix_sh() -> str:
    if os.name == "nt":
        for p in (r"C:\Program Files\Git\usr\bin\sh.exe", r"C:\Program Files\Git\bin\sh.exe"):
            if Path(p).is_file():
                return p
    found = shutil.which("sh")
    if not found:
        raise SystemExit("POSIX sh not found")
    return found


def to_sh_path(path: Path) -> str:
    s = path.resolve().as_posix()
    if os.name == "nt" and len(s) >= 2 and s[1] == ":":
        return f"/{s[0].lower()}{s[2:]}"
    return s


def build_and_extract_postinstall(repo_root: Path, work: Path) -> Path:
    synth = work / "synth"
    (synth / "static").mkdir(parents=True)
    (synth / "notices").mkdir(parents=True)
    gui = synth / "kamiyadown"
    cli = synth / "kdown"
    gui.write_bytes(b"synth-gui")
    cli.write_bytes(b"synth-cli")
    (synth / "static" / "index.html").write_text("<html>ok</html>", encoding="utf-8")
    (synth / "notices" / "NOTICE").write_text("ok", encoding="utf-8")
    stage = work / "stage.tar.gz"
    builder = repo_root / "scripts" / "build-macos-stage.py"
    finalizer = repo_root / "scripts" / "build-macos-pkg.sh"

    subprocess.run(
        [
            sys.executable, str(builder),
            "--version", "2.4.0",
            "--gui-bin", str(gui),
            "--cli-bin", str(cli),
            "--static-dir", str(synth / "static"),
            "--notices-dir", str(synth / "notices"),
            "--finalizer-script", str(finalizer),
            "--out", str(stage),
        ],
        check=True,
    )
    subprocess.run([sys.executable, str(builder), "--verify", str(stage)], check=True)

    extracted = work / "postinstall"
    with tarfile.open(fileobj=gzip.GzipFile(fileobj=io.BytesIO(stage.read_bytes()), mode="rb"), mode="r:") as tf:
        m = next(x for x in tf.getmembers() if x.name.lstrip("./") == "scripts/postinstall")
        extracted.write_bytes(tf.extractfile(m).read())
    os.chmod(extracted, 0o755)
    return extracted


def run_sh(sh_exe: str, env: dict, script: str) -> subprocess.CompletedProcess:
    return subprocess.run([sh_exe, "-c", script], env=env, text=True, capture_output=True, check=False)


def main() -> None:
    repo_root = Path(__file__).resolve().parent.parent
    sh_exe = find_posix_sh()
    env = os.environ.copy()
    if os.name == "nt":
        env["MSYS"] = "winsymlinks:sys"
        sh_bin = str(Path(sh_exe).parent)
        env["PATH"] = sh_bin + os.pathsep + env.get("PATH", "")

    with tempfile.TemporaryDirectory(prefix="kamiyadown-mac-postinstall-") as td:
        work = Path(td)
        fake_home = work / "home"
        fake_home.mkdir()
        env["HOME"] = to_sh_path(fake_home)
        postinstall = build_and_extract_postinstall(repo_root, work)
        pi_sh = to_sh_path(postinstall)

        def check_case(name: str, setup_cmd: str, root_arg_suffix: str, assert_cmd: str, expect_warn: bool) -> Path:
            root = work / name
            root.mkdir(parents=True)
            r_sh = to_sh_path(root)
            if setup_cmd:
                res = run_sh(sh_exe, env, f'ROOT="{r_sh}"\n{setup_cmd}')
                if res.returncode != 0:
                    raise AssertionError(f"{name} setup failed: {res.stderr}")
            res = run_sh(sh_exe, env, f'"{pi_sh}" "" "" "{r_sh}{root_arg_suffix}"')
            if res.returncode != 0:
                raise AssertionError(f"{name} postinstall exited {res.returncode}: stderr={res.stderr}")
            has_warn = "kamiyadown warning:" in res.stderr
            if expect_warn and not has_warn:
                raise AssertionError(f"{name} expected warning on stderr, got: {res.stderr!r}")
            if expect_warn and EXPECTED_TARGET not in res.stderr:
                raise AssertionError(f"{name} warning missing direct path {EXPECTED_TARGET}: {res.stderr!r}")
            if not expect_warn and has_warn:
                raise AssertionError(f"{name} unexpected warning: {res.stderr!r}")
            ares = run_sh(sh_exe, env, f'ROOT="{r_sh}"\n{assert_cmd}')
            if ares.returncode != 0:
                raise AssertionError(f"{name} assertion failed: stdout={ares.stdout!r} stderr={ares.stderr!r}")
            print(f"PASS {name}")
            return root

        # 1. Fresh install creates symlink pointing to EXPECTED_TARGET
        check_case(
            "fresh",
            "",
            "",
            f'[ -L "$ROOT/usr/local/bin/kdown" ] && [ "$(readlink "$ROOT/usr/local/bin/kdown")" = "{EXPECTED_TARGET}" ]',
            expect_warn=False,
        )

        # 2. Upgrade/re-run with owned symlink is idempotent and silent
        check_case(
            "upgrade_idempotent",
            f'mkdir -p "$ROOT/usr/local/bin" && ln -s "{EXPECTED_TARGET}" "$ROOT/usr/local/bin/kdown"',
            "",
            f'[ -L "$ROOT/usr/local/bin/kdown" ] && [ "$(readlink "$ROOT/usr/local/bin/kdown")" = "{EXPECTED_TARGET}" ]',
            expect_warn=False,
        )

        # 3. Existing regular file sentinel preserved untouched
        reg_root = check_case(
            "collision_regular_file",
            'mkdir -p "$ROOT/usr/local/bin" && printf "third-party-sentinel" > "$ROOT/usr/local/bin/kdown"',
            "",
            '[ ! -L "$ROOT/usr/local/bin/kdown" ] && [ -f "$ROOT/usr/local/bin/kdown" ] && [ "$(cat "$ROOT/usr/local/bin/kdown")" = "third-party-sentinel" ]',
            expect_warn=True,
        )
        assert (reg_root / "usr" / "local" / "bin" / "kdown").read_bytes() == b"third-party-sentinel"

        # 4. Existing directory and inner sentinel preserved untouched
        dir_root = check_case(
            "collision_directory",
            'mkdir -p "$ROOT/usr/local/bin/kdown" && printf "dir-sentinel" > "$ROOT/usr/local/bin/kdown/keep"',
            "",
            '[ -d "$ROOT/usr/local/bin/kdown" ] && [ ! -L "$ROOT/usr/local/bin/kdown" ] && [ "$(cat "$ROOT/usr/local/bin/kdown/keep")" = "dir-sentinel" ]',
            expect_warn=True,
        )
        assert (dir_root / "usr" / "local" / "bin" / "kdown" / "keep").read_bytes() == b"dir-sentinel"

        # 5. Third-party live symlink preserved untouched
        check_case(
            "collision_third_party_symlink",
            'mkdir -p "$ROOT/usr/local/bin" && mkdir -p "$ROOT/opt/thirdparty" && printf "tp" > "$ROOT/opt/thirdparty/kdown" && ln -s "$ROOT/opt/thirdparty/kdown" "$ROOT/usr/local/bin/kdown"',
            "",
            '[ -L "$ROOT/usr/local/bin/kdown" ] && [ "$(readlink "$ROOT/usr/local/bin/kdown")" = "$ROOT/opt/thirdparty/kdown" ]',
            expect_warn=True,
        )

        # 6. Dangling third-party symlink preserved untouched (NOT replaced!)
        check_case(
            "collision_dangling_symlink",
            'mkdir -p "$ROOT/usr/local/bin" && ln -s "/nonexistent/thirdparty/kdown" "$ROOT/usr/local/bin/kdown"',
            "",
            '[ -L "$ROOT/usr/local/bin/kdown" ] && [ "$(readlink "$ROOT/usr/local/bin/kdown")" = "/nonexistent/thirdparty/kdown" ]',
            expect_warn=True,
        )

        # 7. Alternate root with trailing slashes creates expected link cleanly & zero shell rc files touched
        check_case(
            "alternate_root_trailing_slashes",
            "",
            "///",
            f'[ -L "$ROOT/usr/local/bin/kdown" ] && [ "$(readlink "$ROOT/usr/local/bin/kdown")" = "{EXPECTED_TARGET}" ]',
            expect_warn=False,
        )
        if list(fake_home.iterdir()):
            raise AssertionError(f"postinstall modified fake HOME: {list(fake_home.iterdir())}")

    print("ALL 7 MACOS POSTINSTALL SIMULATIONS PASSED")


if __name__ == "__main__":
    main()
