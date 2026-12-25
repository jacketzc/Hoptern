"""Build a portable amd64 candidate with the root module's terminal plugin."""
import argparse
from contextlib import contextmanager, nullcontext
import hashlib
import json
import os
from pathlib import Path
import shutil
import subprocess
import sys
import urllib.request

# Embedded Python may pin a different checkout in its ._pth file.
sys.path.insert(0, str(Path(__file__).resolve().parent))
import release


def go(*args):
    return subprocess.check_output(["go", *args], text=True, encoding="utf-8").strip()


@contextmanager
def windows_icon():
    compiler = shutil.which("windres") or shutil.which("x86_64-w64-mingw32-windres")
    if not compiler:
        raise SystemExit("Install MinGW-w64 and put windres on PATH to embed the Hoptern icon")
    # The Go linker reads .syso files from the main package. Never overwrite
    # an existing object, or leave a stale one for the next build.
    obj = Path("cmd/hoptern/hoptern_windows_amd64.syso")
    obj.touch(exist_ok=False)
    try:
        subprocess.run([compiler, "-F", "pe-x86-64", "-O", "coff",
                        "-i", "packaging/windows/Hoptern.rc", "-o", obj], check=True)
        yield
    finally:
        obj.unlink(missing_ok=True)


def native(platform, mygo, out):
    plugin = mygo / "plugins/terminal/mygo-plugin.json"
    lib = next(x for x in json.loads(plugin.read_bytes())["libraries"]
               if x["name"] == "libghostty-vt")
    rev = "befcdfd2c3a1cb24d9ec886e93c95b2b5daa7028"
    target = platform + "-amd64"
    entry = lib["files"][target]
    name = "ghostty-vt.dll" if platform == "windows" else "libghostty-vt.so"
    dest = out / name
    url = (f"https://github.com/egoist/mygo/releases/download/libghostty-vt-{rev[:12]}/"
           f"libghostty-vt-{target}{dest.suffix}")
    if (lib["source"] != f"https://github.com/ghostty-org/ghostty/tree/{rev}"
            or entry["name"] != name or entry["url"] != url):
        raise SystemExit("Unexpected terminal library or version")
    if not dest.exists() or release.checksum(dest) != entry["sha256"]:
        with urllib.request.urlopen(url, timeout=60) as stream:
            data = stream.read()
        if hashlib.sha256(data).hexdigest() != entry["sha256"]:
            raise SystemExit("Native plugin checksum mismatch")
        tmp = dest.with_suffix(".part")
        tmp.write_bytes(data)
        tmp.replace(dest)
    return dest


def build(platform, package=False):
    version = Path("VERSION").read_text(encoding="ascii").strip()
    if package:
        release.versions(version)
    os.environ.update(CGO_ENABLED="0", GOWORK="off")
    if platform not in ("linux", "windows") or go("env", "GOOS", "GOARCH").split() != [platform, "amd64"]:
        raise SystemExit("Expected native " + platform + "-amd64 Go toolchain")
    out = Path("dist")
    out.mkdir(exist_ok=True)
    go("mod", "download")
    print(go("mod", "verify"))
    modules = go("list", "-mod=readonly", "-m", "-f", "{{.Path}}\t{{.Dir}}", "all")
    deps = dict(line.split("\t", 1) for line in modules.splitlines()[1:] if "\t" in line)
    library = native(platform, Path(deps["github.com/egoist/mygo"]), out)
    exe = out / ("Hoptern.exe" if platform == "windows" else "hoptern")
    flags = "-s -w" + (" -H=windowsgui" if platform == "windows" else "")
    if package:
        flags += " -X main.releaseBuild=true"
    with windows_icon() if platform == "windows" else nullcontext():
        go("build", "-mod=readonly", "-trimpath", "-tags", "mygo_noinspector",
           "-ldflags=" + flags, "-o", str(exe), "./cmd/hoptern")
    print(go("version", "-m", str(exe)))
    notices = out / "LICENSES.txt"
    licenses = {"Lucide": Path("assets/icons/LICENSE"), "Ghostty": Path("assets/Ghostty-LICENSE"),
                "Go": Path(go("env", "GOROOT")) / "LICENSE"}
    licenses.update({name: Path(root) / "LICENSE" for name, root in deps.items() if root})
    with notices.open("wb") as f:
        f.write(f"Hoptern {version} | Third-party notices\n\n".encode("ascii"))
        for name, path in licenses.items():
            f.write(name.encode() + b"\n\n" + path.read_bytes() + b"\n\n")
    release.payload(out, out, platform, "portable" if package else "development")

    if package:
        release.package(platform, version, out.resolve())


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("platform", choices=("linux", "windows"))
    parser.add_argument("--package", action="store_true", help="also build installers and archives")
    build(**vars(parser.parse_args()))
