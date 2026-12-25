"""Build the current-user Windows installer and portable ZIP from one dist."""
import os
from pathlib import Path
import shutil
import subprocess
import tempfile
from zipfile import ZIP_DEFLATED, ZipFile

import release


def compile_installer(dist: Path, setup: Path, version: str, numeric_version: str):
    compiler = shutil.which("ISCC.exe")
    if not compiler:
        compiler = Path(os.environ["ProgramFiles(x86)"]) / "Inno Setup 6" / "ISCC.exe"
        if not compiler.is_file():
            raise SystemExit("Install Inno Setup 6.3+ and put ISCC.exe on PATH")
    subprocess.run([
        compiler, "/Qp", f"/DPayloadDir={dist}", f"/DAppVersion={version}",
        f"/DNumericVersion={numeric_version}", f"/O{setup.parent}", f"/F{setup.stem}",
        "packaging/windows/Hoptern.iss",
    ], check=True)
    if not setup.is_file():
        raise SystemExit(f"Missing Inno Setup output: {setup}")


def package(dist: Path, out: Path, version: str, numeric_version: str,
            setup: Path, archive: Path):
    out.mkdir(parents=True, exist_ok=True)
    with tempfile.TemporaryDirectory(dir=out) as tmp:
        installed = Path(tmp).resolve()
        release.payload(dist, installed, "windows", "installed")
        compile_installer(installed, setup, version, numeric_version)
    files = ("Hoptern.exe", "ghostty-vt.dll", "LICENSES.txt", "hoptern.package", "SHA256SUMS")
    with ZipFile(archive, "w", ZIP_DEFLATED, compresslevel=9) as bundle:
        for name in files:
            bundle.write(dist / name, name)
    with ZipFile(archive) as bundle:
        if bundle.namelist() != list(files) or any(
                bundle.read(name) != (dist / name).read_bytes() for name in files):
            raise SystemExit(f"Invalid portable ZIP: {archive}")
