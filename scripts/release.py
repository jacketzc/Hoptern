"""Version policy and checksums for native packages. Run from the repository root."""
import argparse
import hashlib
import os
from pathlib import Path
import re
import shutil
import subprocess


def checksum(path):
    return hashlib.sha256(path.read_bytes()).hexdigest()


def versions(version, tag=None):
    number = r"(0|[1-9][0-9]{0,4})"
    match = re.fullmatch(rf"{number}\.{number}\.{number}(?:-rc\.([1-9][0-9]{{0,4}}))?", version)
    if not match:
        raise SystemExit(f"Expected VERSION X.Y.Z or X.Y.Z-rc.N, got {version!r}")
    if tag is not None and tag not in (version, "v" + version):
        raise SystemExit(f"Tag {tag!r} does not match VERSION {version!r}")
    major, minor, patch, rc = match.groups()
    # Reserve the highest revision for the final build after all RCs.
    if max(map(int, (major, minor, patch))) > 65535 or int(rc or 0) >= 65535:
        raise SystemExit(f"VERSION {version} exceeds Windows version limits")
    base = f"{major}.{minor}.{patch}"
    return version.replace("-", "~"), f"{base}.{rc or 65535}"


def names(version):
    return {
        "linux": (f"hoptern_{version}_amd64.deb", f"hoptern-{version}-linux-amd64.tar.gz"),
        "windows": (f"Hoptern-{version}-x64-Setup.exe", f"Hoptern-{version}-windows-x64.zip"),
    }


def manifest(paths):
    return "".join(f"{checksum(p)}  {p.name}\n" for p in paths).encode("ascii")


def payload(dist, target, platform, kind):
    """Reuse the native bytes, binding each package marker to its own manifest."""
    names = (("hoptern", "libghostty-vt.so") if platform == "linux"
             else ("Hoptern.exe", "ghostty-vt.dll"))
    target.mkdir(parents=True, exist_ok=True)
    paths = [target / name for name in (*names, "LICENSES.txt")]
    if target != dist:
        for path in paths:
            shutil.copyfile(dist / path.name, path)
    marker = target / "hoptern.package"
    marker.write_bytes((kind + "\n").encode("ascii"))
    (target / "SHA256SUMS").write_bytes(manifest([*paths, marker]))


def package(platform, version, dist):
    deb_version, numeric = versions(version)
    out = Path("artifacts", platform).resolve()
    out.mkdir(parents=True, exist_ok=True)
    paths = [out / name for name in names(version)[platform]]
    if platform == "linux":
        import package_linux
        if "~" in deb_version:
            subprocess.run(["dpkg", "--compare-versions", deb_version, "lt",
                            deb_version.split("~")[0]], check=True)
        package_linux.package(dist, out, version, deb_version, *paths)
    else:
        import package_windows
        package_windows.package(dist, out, version, numeric, *paths)
    (out / "SHA256SUMS").write_bytes(manifest(paths))


def combine(version, root):
    # Each platform recorded the bytes before upload. Check the extracted
    # artifacts against those records before creating a four-file set.
    output = root / "release"
    output.mkdir()  # Refuse to mix a previous release with the current run.
    paths = []
    for platform, files in names(version).items():
        folder = root / platform
        if {p.name for p in folder.iterdir()} != {*files, "SHA256SUMS"}:
            raise SystemExit(f"Unexpected or missing {platform} packages for {version}")
        inputs = [folder / name for name in files]
        if manifest(inputs) != (folder / "SHA256SUMS").read_bytes():
            raise SystemExit(f"{platform} package checksum mismatch")
        for source in inputs:
            paths.append(Path(shutil.copyfile(source, output / source.name)))
    (output / "SHA256SUMS").write_bytes(manifest(paths))


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("command", choices=("check", "combine"))
    args = parser.parse_args()
    version = Path("VERSION").read_text(encoding="ascii").strip()
    tag = os.environ["GITHUB_REF_NAME"] if os.getenv("GITHUB_REF_TYPE") == "tag" else None
    deb, windows = versions(version, tag)
    print(f"Hoptern {version} (dpkg {deb}, Windows {windows})")
    if args.command == "combine":
        combine(version, Path("artifacts"))
