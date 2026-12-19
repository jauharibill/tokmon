#!/usr/bin/env python3
"""Build Debian packages for tokmon: python3 scripts/deb.py v0.10.0

Writes dist/tokmon_<version>_<arch>.deb for linux/amd64 and linux/arm64 (or the
architectures after --arches). Only the standard library is used, so this runs
on macOS as well as Linux: the .deb is an ar archive of debian-binary,
control.tar.gz and data.tar.gz.
"""

import argparse
import gzip
import hashlib
import io
import os
import shutil
import subprocess
import sys
import tarfile

ROOT = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))
DIST = os.path.join(ROOT, "dist")
DEB_ARCH = {"amd64": "amd64", "arm64": "arm64", "386": "i386"}
EPOCH = int(os.environ.get("SOURCE_DATE_EPOCH", "0"))

MAINTAINER = "Bill Tanthowi Jauhari <bill@qiscus.co>"
HOMEPAGE = "https://tokmon.bill.web.id"

DESCRIPTION = """\
tokmon is a terminal dashboard for AI token usage, cost per call, charts and
usage limits. It reads the local logs of Claude Code, Codex CLI, opencode, pi,
omp, Copilot CLI, Hermes, Kilo Code, Cline, Qwen Code and DeepSeek Harness,
without an API key and without uploading anything.
.
It also includes an MCP server so agents can ask for usage and charts.
"""


def go_build(version, goos, goarch, out):
    env = dict(os.environ, CGO_ENABLED="0", GOOS=goos, GOARCH=goarch)
    subprocess.run(
        ["go", "build", "-trimpath", "-ldflags",
         "-s -w -X github.com/jauharibill/tokmon/internal/version.Version=v" + version, "-o", out, "./cmd/tokmon"],
        cwd=ROOT, env=env, check=True,
    )


def add_file(tar, name, mode, data):
    info = tarfile.TarInfo(name)
    info.size = len(data)
    info.mode = mode
    info.mtime = EPOCH
    info.uid = info.gid = 0
    info.uname = info.gname = "root"
    tar.addfile(info, io.BytesIO(data))


def tar_gz(files, directories=()):
    """files is [(path, mode, bytes)]; paths get the ./ prefix dpkg expects."""
    raw = io.BytesIO()
    with gzip.GzipFile(fileobj=raw, mode="wb", mtime=EPOCH) as gz:
        with tarfile.open(fileobj=gz, mode="w", format=tarfile.GNU_FORMAT) as tar:
            for path in directories:
                info = tarfile.TarInfo("./" + path)
                info.type = tarfile.DIRTYPE
                info.mode = 0o755
                info.mtime = EPOCH
                info.uid = info.gid = 0
                info.uname = info.gname = "root"
                tar.addfile(info)
            for path, mode, data in files:
                add_file(tar, "./" + path, mode, data)
    return raw.getvalue()


def ar_archive(members):
    """members is [(name, bytes)] in the order dpkg expects."""
    out = io.BytesIO()
    out.write(b"!<arch>\n")
    for name, data in members:
        header = "{:<16}{:<12}{:<6}{:<6}{:<8o}{:<10}".format(
            name, EPOCH, 0, 0, 0o100644, len(data)).encode()
        out.write(header + b"`\n")
        out.write(data)
        if len(data) % 2:
            out.write(b"\n")
    return out.getvalue()


def control_text(version, arch, installed):
    return (
        "Package: tokmon\n"
        f"Version: {version}\n"
        "Section: utils\n"
        "Priority: optional\n"
        f"Architecture: {arch}\n"
        "Depends: ca-certificates\n"
        "Recommends: sqlite3\n"
        f"Installed-Size: {installed}\n"
        f"Maintainer: {MAINTAINER}\n"
        f"Homepage: {HOMEPAGE}\n"
        "Description: terminal dashboard for AI token usage, cost and limits\n"
        + "".join(" " + line + "\n" for line in DESCRIPTION.splitlines())
    )


def build(version, goarch):
    debarch = DEB_ARCH[goarch]
    work = os.path.join(DIST, "deb-" + debarch)
    os.makedirs(work, exist_ok=True)
    binary = os.path.join(work, "tokmon")
    go_build(version, "linux", goarch, binary)

    readme = open(os.path.join(ROOT, "README.md"), "rb").read()
    license_text = open(os.path.join(ROOT, "LICENSE"), "rb").read()
    bin_data = open(binary, "rb").read()

    files = [
        ("usr/bin/tokmon", 0o755, bin_data),
        ("usr/share/doc/tokmon/README.md", 0o644, readme),
        ("usr/share/doc/tokmon/copyright", 0o644, license_text),
    ]
    sums = "".join(
        f"{hashlib.md5(data).hexdigest()}  {path}\n"
        for path, _, data in files if path.startswith("usr/bin/")
    )
    installed = (len(bin_data) + len(readme) + len(license_text) + 1023) // 1024

    control = control_text(version, debarch, installed).encode()
    control_tar = tar_gz([
        ("control", 0o644, control),
        ("md5sums", 0o644, sums.encode()),
    ])
    data_tar = tar_gz(files, directories=["usr", "usr/bin", "usr/share", "usr/share/doc", "usr/share/doc/tokmon"])

    name = f"tokmon_{version}_{debarch}.deb"
    path = os.path.join(DIST, name)
    with open(path, "wb") as f:
        f.write(ar_archive([
            ("debian-binary", b"2.0\n"),
            ("control.tar.gz", control_tar),
            ("data.tar.gz", data_tar),
        ]))
    shutil.rmtree(work, ignore_errors=True)
    return path


def main():
    ap = argparse.ArgumentParser(description=__doc__)
    ap.add_argument("tag", help="release tag, for example v0.11.0")
    ap.add_argument("--arches", default="amd64,arm64",
                    help="go architectures to package (default amd64,arm64)")
    args = ap.parse_args()
    version = args.tag[1:] if args.tag.startswith("v") else args.tag
    os.makedirs(DIST, exist_ok=True)
    for goarch in [a.strip() for a in args.arches.split(",") if a.strip()]:
        if goarch not in DEB_ARCH:
            sys.exit(f"tokmon deb: no Debian architecture for GOARCH {goarch}")
        path = build(version, goarch)
        print(f"{path}  {os.path.getsize(path)} bytes")


if __name__ == "__main__":
    main()
