"""Create unsigned Qalum Desktop packages from single-file publish outputs.

Desktop is a plugin: a package holds Desktop only, never the qalum CLI and never an
installer. The release attaches them next to the CLI (.github/workflows/release.yml), and the qalum
installer (scripts/qalum-installer.ps1|sh) downloads them. Named like the release's
other assets, by the release platform (windows|linux|darwin)-(x64|arm64), not the .NET RID:

  win-*    qalum-desktop-<version>-windows-<arch>.zip     qalum-desktop.exe
  linux-*  qalum-desktop-<version>-linux-<arch>.tar.gz    qalum-desktop
  osx-*    qalum-desktop-<version>-darwin-<arch>.tar.gz   Qalum Desktop.app (Contents/MacOS/qalum-desktop,
                                                              Contents/Info.plist)

each with one top folder of the archive's name. The executable is the CLI plugin qalum-desktop
(V7): the installer puts it in <CLI install directory>/cli-plugins, where `qalum desktop` finds it.
They go to desktop/artifacts/packages with a
SHA256SUMS of the archives, or with --output to that directory and no SHA256SUMS (the release
writes one SHA256SUMS for all its files). No external services, native compiler or target OS
are required; executable bits are set explicitly in the tarballs even when packaging on Windows.
"""
from __future__ import annotations

import argparse
import hashlib
import re
import tarfile
import tempfile
import zipfile
from pathlib import Path

RIDS = ("win-x64", "win-arm64", "linux-x64", "linux-arm64", "osx-x64", "osx-arm64")
ROOT = Path(__file__).resolve().parents[1]
REPO = ROOT.parent
APP_BUNDLE = "Qalum Desktop.app"
EXECUTABLE = "qalum-desktop"
# The .NET RID's operating system as the release names it (ci/build-binaries.sh).
RELEASE_OS = {"win": "windows", "linux": "linux", "osx": "darwin"}


def release_platform(rid: str) -> str:
    system, arch = rid.split("-", 1)
    return f"{RELEASE_OS[system]}-{arch}"


def source_version() -> str:
    text = (REPO / "internal" / "cli" / "commands" / "root.go").read_text(encoding="utf-8")
    match = re.search(r'^var version = "v([^"]+)"$', text, re.MULTILINE)
    if not match:
        raise SystemExit("Cannot find the version in internal/cli/commands/root.go")
    return match.group(1)


def single_file(rid: str) -> Path:
    """The published executable; anything else beside it (bar symbols) means the publish was not single-file."""
    source = ROOT / "artifacts" / "publish" / rid
    executable = source / (EXECUTABLE + (".exe" if rid.startswith("win-") else ""))
    if not executable.is_file():
        raise SystemExit(f"Missing {executable}; publish this RID first")
    extra = sorted(p.name for p in source.iterdir() if p != executable and p.suffix != ".pdb")
    if extra:
        raise SystemExit(f"{source} is not a single-file publish; unexpected: {', '.join(extra)}")
    return executable


def info_plist(version: str) -> str:
    short = version.split("-")[0]
    return (
        '<?xml version="1.0" encoding="UTF-8"?>\n'
        '<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">\n'
        '<plist version="1.0"><dict>\n'
        '<key>CFBundleIdentifier</key><string>net.qalum.desktop</string>\n'
        '<key>CFBundleName</key><string>Qalum Desktop</string>\n'
        '<key>CFBundleDisplayName</key><string>Qalum Desktop</string>\n'
        f'<key>CFBundleExecutable</key><string>{EXECUTABLE}</string>\n'
        '<key>CFBundlePackageType</key><string>APPL</string>\n'
        f'<key>CFBundleShortVersionString</key><string>{short}</string>\n'
        f'<key>CFBundleVersion</key><string>{short}</string>\n'
        '<key>NSHighResolutionCapable</key><true/>\n'
        '<key>LSMinimumSystemVersion</key><string>12.0</string>\n'
        '</dict></plist>\n')


def write_archive(staging: Path, archive: Path) -> None:
    """Zip for Windows, tar.gz elsewhere; the top folder is staging's name."""
    if archive.name.endswith(".zip"):
        with zipfile.ZipFile(archive, "w", zipfile.ZIP_DEFLATED) as output:
            for path in sorted(staging.rglob("*")):
                if path.is_file():
                    output.write(path, path.relative_to(staging.parent).as_posix())
        return

    def permissions(info: tarfile.TarInfo) -> tarfile.TarInfo:
        info.uid = info.gid = 0
        info.uname = info.gname = ""
        executable = Path(info.name).name == EXECUTABLE or info.name.endswith(".sh")
        info.mode = 0o755 if info.isdir() or executable else 0o644
        return info

    with tarfile.open(archive, "w:gz") as output:
        output.add(staging, arcname=staging.name, filter=permissions)


def package(rid: str, version: str, destination: Path) -> Path:
    executable = single_file(rid)
    destination.mkdir(parents=True, exist_ok=True)
    staging_parent = ROOT / "artifacts" / ".staging"
    staging_parent.mkdir(parents=True, exist_ok=True)
    # A new empty staging folder keeps stale files out of an archive.
    with tempfile.TemporaryDirectory(prefix="qalum-desktop-", dir=staging_parent) as temporary:
        staging = Path(temporary) / f"qalum-desktop-{version}-{release_platform(rid)}"
        if rid.startswith("osx-"):
            contents = staging / APP_BUNDLE / "Contents"
            (contents / "MacOS").mkdir(parents=True)
            (contents / "MacOS" / EXECUTABLE).write_bytes(executable.read_bytes())
            (contents / "Info.plist").write_text(info_plist(version), encoding="utf-8", newline="\n")
        else:
            staging.mkdir()
            (staging / executable.name).write_bytes(executable.read_bytes())
        archive = destination / (staging.name + (".zip" if rid.startswith("win-") else ".tar.gz"))
        write_archive(staging, archive)
    return archive


def main() -> None:
    parser = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    parser.add_argument("--version")
    parser.add_argument("--runtime", nargs="+", choices=RIDS, default=RIDS)
    parser.add_argument("--output", type=Path,
                        help="write the archives here and no SHA256SUMS (the caller checksums them)")
    args = parser.parse_args()
    version = args.version or source_version()
    if not re.fullmatch(r"\d+\.\d+\.\d+(?:-[0-9A-Za-z.-]+)?", version):
        parser.error(f"Invalid version: {version}")
    destination = args.output or ROOT / "artifacts" / "packages"
    for rid in args.runtime:
        archive = package(rid, version, destination)
        print(f"{archive} ({archive.stat().st_size:,} bytes)")
    if args.output:
        return
    archives = sorted(p for p in destination.iterdir()
                      if p.name.startswith(f"qalum-desktop-{version}-") and p.name.endswith((".zip", ".tar.gz")))
    (destination / "SHA256SUMS").write_text(
        "".join(f"{hashlib.sha256(p.read_bytes()).hexdigest()}  {p.name}\n" for p in archives),
        encoding="utf-8", newline="\n")


if __name__ == "__main__":
    main()
