"""Build and reopen both Linux packages from the verified native build."""
import filecmp
from pathlib import Path
import shutil
import stat
import subprocess
import tempfile

import release


def stage(root, files):
    for relative, (source, mode) in files.items():
        target = root / relative
        target.parent.mkdir(parents=True, exist_ok=True)
        shutil.copyfile(source, target)
        target.chmod(mode)
    # A private build umask must not prevent other users from launching the DEB.
    for directory in [root, *root.rglob("*")]:
        if directory.is_dir():
            directory.chmod(0o755)


def verify(root, files):
    for relative, (source, mode) in files.items():
        path = root / relative
        if (path.is_symlink() or stat.S_IMODE(path.stat().st_mode) != mode
                or not filecmp.cmp(source, path, shallow=False)):
            raise SystemExit(f"Packaged file or permissions differ: {path}")


def package(dist: Path, out: Path, version: str, deb_version: str,
            deb: Path, archive: Path):
    out.mkdir(parents=True, exist_ok=True)
    payload = {
        "hoptern": (dist / "hoptern", 0o755),
        "libghostty-vt.so": (dist / "libghostty-vt.so", 0o644),
        "LICENSES.txt": (dist / "LICENSES.txt", 0o644),
        "hoptern.package": (dist / "hoptern.package", 0o644),
        "SHA256SUMS": (dist / "SHA256SUMS", 0o644),
    }
    icon = (Path("assets/brand/hoptern.svg"), 0o644)
    portable = {**payload, "hoptern.svg": icon}
    installed = {}
    installed["usr/share/icons/hicolor/scalable/apps/hoptern.svg"] = icon
    installed["usr/share/applications/hoptern.desktop"] = (Path("packaging/linux/hoptern.desktop"), 0o644)

    with tempfile.TemporaryDirectory(dir=out) as tmp:
        work = Path(tmp)
        release.payload(dist, work / "installed", "linux", "installed")
        for name, (_, mode) in payload.items():
            installed[f"usr/lib/hoptern/{name}"] = (work / "installed" / name, mode)
        folder = f"hoptern-{version}-linux-amd64"
        stage(work / folder, portable)
        subprocess.run(["tar", "--owner=0", "--group=0", "-czf", archive, "-C", work, folder], check=True)
        extracted = work / "extracted"
        extracted.mkdir()
        subprocess.run(["tar", "-xzpf", archive, "-C", extracted], check=True)
        verify(extracted / folder, portable)

        root = work / "deb"
        (root / "usr/bin").mkdir(parents=True)
        (root / "DEBIAN").mkdir()
        stage(root, installed)
        (root / "usr/bin/hoptern").symlink_to("../lib/hoptern/hoptern")
        size = sum((source.stat().st_size + 1023) // 1024 for source, _ in installed.values())
        control = root / "DEBIAN/control"
        control.write_text(f"""Package: hoptern
Version: {deb_version}
Architecture: amd64
Section: net
Priority: optional
Maintainer: Hoptern contributors <jacketzc@users.noreply.github.com>
Homepage: https://github.com/jacketzc/Hoptern
Installed-Size: {size}
Depends: libc6, libgtk-4-1 (>= 4.14)
Description: SSH workspace with terminal tabs and SFTP transfers
 Hoptern manages SSH connections, local terminals, file transfers
 and TCP port forwarding on a GTK desktop.
""", encoding="utf-8")
        control.chmod(0o644)
        subprocess.run(["dpkg-deb", "--root-owner-group", "--build", root, deb], check=True)
        actual = subprocess.check_output(["dpkg-deb", "--field", deb, "Version"], text=True).strip()
        if actual != deb_version:
            raise SystemExit(f"Expected DEB version {deb_version}, found {actual}")
        unpacked = work / "unpacked"
        subprocess.run(["dpkg-deb", "--extract", deb, unpacked], check=True)
        verify(unpacked, installed)
        if (unpacked / "usr/bin/hoptern").resolve() != unpacked.resolve() / "usr/lib/hoptern/hoptern":
            raise SystemExit("Incorrect packaged hoptern command")
