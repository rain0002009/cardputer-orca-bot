#!/usr/bin/env python3
"""
Build an APPLaunch-compatible ARM64 .deb package for CardputerZero.

- Follows CardputerZero AppBuilder /usr/share/APPLaunch layout.
- Does NOT install any root systemd service (interactive foreground app).
- Uses `dpkg-deb` when available on Linux/WSL/CI, or falls back to a pure-Python
  Debian ar + tar.gz packager so packaging also works directly on Windows/macOS.
"""

import argparse
import io
import json
import os
import shutil
import subprocess
import tarfile
import tempfile
import time
from datetime import datetime, timezone
from pathlib import Path

INSTALL_PREFIX = "usr/share/APPLaunch"


def load_manifest(repo_root: Path) -> dict:
    return json.loads((repo_root / "app-builder.json").read_text(encoding="utf-8"))


def render_control(pkg: str, version: str, revision: str, desc: str, maintainer: str, homepage: str) -> bytes:
    packaged_date = datetime.now(timezone.utc).strftime("%Y-%m-%d %H:%M:%S")
    lines = [
        f"Package: {pkg}",
        f"Version: {version}-{revision}",
        "Architecture: arm64",
        f"Maintainer: {maintainer}",
        "Section: APPLaunch",
        "Priority: optional",
        f"Homepage: {homepage}",
        f"Packaged-Date: {packaged_date}",
        f"Description: {desc}",
    ]
    return ("\n".join(lines) + "\n").encode("utf-8")


def render_desktop(app_name: str, bin_name: str, pkg_name: str) -> bytes:
    lines = [
        "[Desktop Entry]",
        f"Name={app_name}",
        f"Exec=/{INSTALL_PREFIX}/bin/{bin_name}",
        "Terminal=false",
        "Sysplause=true",
        f"Icon=share/images/{pkg_name}.png",
        "Type=Application",
    ]
    return ("\n".join(lines) + "\n").encode("utf-8")


def write_ar_member(out: io.BytesIO, name: str, data: bytes, mtime: int):
    header = (
        f"{name:<16}"
        f"{mtime:<12}"
        f"{0:<6}"
        f"{0:<6}"
        f"{'100644':<8}"
        f"{len(data):<10}"
        "`\n"
    ).encode("ascii")
    assert len(header) == 60
    out.write(header)
    out.write(data)
    if len(data) % 2 == 1:
        out.write(b"\n")


def make_tar_gz(entries: list[tuple[str, bytes, int]], mtime: int) -> bytes:
    buf = io.BytesIO()
    with tarfile.open(fileobj=buf, mode="w:gz", format=tarfile.GNU_FORMAT) as tf:
        seen_dirs = set()
        for rel_path, content, mode in entries:
            parts = rel_path.strip("/").split("/")
            for i in range(1, len(parts)):
                d = "./" + "/".join(parts[:i])
                if d not in seen_dirs:
                    seen_dirs.add(d)
                    di = tarfile.TarInfo(d)
                    di.type = tarfile.DIRTYPE
                    di.mode = 0o755
                    di.uid = 0
                    di.gid = 0
                    di.uname = "root"
                    di.gname = "root"
                    di.mtime = mtime
                    tf.addfile(di)
            ti = tarfile.TarInfo("./" + rel_path.lstrip("/"))
            ti.size = len(content)
            ti.mode = mode
            ti.uid = 0
            ti.gid = 0
            ti.uname = "root"
            ti.gname = "root"
            ti.mtime = mtime
            tf.addfile(ti, io.BytesIO(content))
    return buf.getvalue()


def build_deb_pure_python(deb_path: Path, control_bytes: bytes, data_entries: list[tuple[str, bytes, int]]):
    mtime = int(time.time())
    control_tar = make_tar_gz([("control", control_bytes, 0o644)], mtime)
    data_tar = make_tar_gz(data_entries, mtime)

    out = io.BytesIO()
    out.write(b"!<arch>\n")
    write_ar_member(out, "debian-binary", b"2.0\n", mtime)
    write_ar_member(out, "control.tar.gz", control_tar, mtime)
    write_ar_member(out, "data.tar.gz", data_tar, mtime)
    deb_path.parent.mkdir(parents=True, exist_ok=True)
    deb_path.write_bytes(out.getvalue())


def build_deb_dpkg(deb_path: Path, control_bytes: bytes, data_entries: list[tuple[str, bytes, int]]):
    with tempfile.TemporaryDirectory(prefix="deb-stage-") as tmp:
        stage = Path(tmp)
        os.chmod(stage, 0o755)
        debian_dir = stage / "DEBIAN"
        debian_dir.mkdir(parents=True, exist_ok=True)
        os.chmod(debian_dir, 0o755)
        (debian_dir / "control").write_bytes(control_bytes)
        for rel_path, content, mode in data_entries:
            dst = stage / rel_path
            dst.parent.mkdir(parents=True, exist_ok=True)
            for parent in dst.parents:
                if parent == stage:
                    break
                os.chmod(parent, 0o755)
            dst.write_bytes(content)
            os.chmod(dst, mode)
        deb_path.parent.mkdir(parents=True, exist_ok=True)
        cmd = ["dpkg-deb", "--root-owner-group", "-b", str(stage), str(deb_path)]
        subprocess.run(cmd, check=True)


def main():
    parser = argparse.ArgumentParser(description="Package cardputer-orca-bot arm64 .deb")
    parser.add_argument("--binary", default="dist/cardputer-orca-bot", help="Path to arm64 Linux binary")
    parser.add_argument("--output-dir", default="dist", help="Directory for output .deb")
    parser.add_argument("--revision", default="1", help="Debian package revision")
    parser.add_argument("--maintainer", default="wuji <wuji@users.noreply.github.com>", help="Debian Maintainer")
    args = parser.parse_args()

    repo_root = Path(__file__).resolve().parent.parent
    manifest = load_manifest(repo_root)
    pkg = manifest["package_name"]
    version = manifest["version"]
    app_name = manifest.get("app_name", pkg)
    bin_name = manifest.get("bin_name", pkg)
    desc = manifest.get("description") or manifest.get("store", {}).get("summary", app_name)
    homepage = manifest.get("store", {}).get("source_repo", "https://github.com/wuji/cardputer-orca-bot")

    bin_path = (repo_root / args.binary).resolve() if not Path(args.binary).is_absolute() else Path(args.binary)
    if not bin_path.is_file():
        raise FileNotFoundError(f"ARM64 binary not found: {bin_path}")

    icon_rel = manifest.get("store", {}).get("icon", "assets/icon.png")
    icon_path = (repo_root / icon_rel).resolve()
    if not icon_path.is_file():
        raise FileNotFoundError(f"Icon not found: {icon_path}")

    control_bytes = render_control(pkg, version, args.revision, desc, args.maintainer, homepage)
    desktop_bytes = render_desktop(app_name, bin_name, pkg)

    data_entries = [
        (f"{INSTALL_PREFIX}/bin/{bin_name}", bin_path.read_bytes(), 0o755),
        (f"{INSTALL_PREFIX}/share/images/{pkg}.png", icon_path.read_bytes(), 0o644),
        (f"{INSTALL_PREFIX}/applications/{pkg}.desktop", desktop_bytes, 0o644),
    ]

    deb_name = f"{pkg}_{version}-{args.revision}_arm64.deb"
    deb_path = (repo_root / args.output_dir / deb_name).resolve()

    if shutil.which("dpkg-deb"):
        build_deb_dpkg(deb_path, control_bytes, data_entries)
    else:
        build_deb_pure_python(deb_path, control_bytes, data_entries)

    print(f"Created {deb_path} ({deb_path.stat().st_size} bytes)")


if __name__ == "__main__":
    main()
