"""Focused installer checks. Never run Setup or touch the installed application."""
import ctypes
import os
from pathlib import Path
import shutil
import sys
import tempfile
import unittest

from package_windows import compile_installer


SCRIPT = Path(__file__).resolve().parents[1] / "packaging/windows/Hoptern.iss"
IMAGES = ("Hoptern.exe", "ghostty-vt.dll")


class InstallerTest(unittest.TestCase):
    def test_preflight_policy(self):
        source = SCRIPT.read_text(encoding="utf-8-sig")
        for directive in ("AppId=jacketzc.Hoptern", "PrivilegesRequired=lowest",
                          "CloseApplications=no", "RestartApplications=no"):
            self.assertIn(directive, source.splitlines())
        for forbidden in ("restartreplace", "RmShutdown", "RmRestart", "TerminateProcess"):
            self.assertNotIn(forbidden.lower(), source.lower())
        self.assertIn("GetUserDefaultUILanguage", source)
        self.assertIn("请关闭正在运行的 Hoptern", source)
        self.assertIn("Please close Hoptern before installing", source)
        loop = source.split("function TargetsReady", 1)[1].split("function PrepareToInstall", 1)[0]
        for name in IMAGES:
            self.assertLess(loop.index("repeat"), loop.index(f"CheckTarget('{name}')"))
            self.assertLess(loop.index(f"CheckTarget('{name}')"), loop.index("WizardSilent"))
            self.assertIn(f'GetSHA256OfFile(PayloadDir + "\\{name}")', source)
        self.assertLess(loop.index("WizardSilent"), loop.index("MsgBox("))
        self.assertIn("MB_RETRYCANCEL", loop)
        self.assertIn("IDRETRY", loop)
        self.assertIn("function GetCustomSetupExitCode", source)

    @unittest.skipUnless(sys.platform == "win32", "requires Windows image sections")
    def test_mapped_target_and_retry(self):
        # Exercise CheckTarget's exact OPEN_EXISTING probe against an image with
        # no application window, process name, or explicit open file handle.
        self.assertIn("OpenTarget(Path, $40000000, 0, 0, 3, 0, 0)", SCRIPT.read_text("utf-8-sig"))
        kernel = ctypes.WinDLL("kernel32", use_last_error=True)
        kernel.CreateFileW.restype = kernel.LoadLibraryExW.restype = ctypes.c_void_p
        kernel.CloseHandle.argtypes = kernel.FreeLibrary.argtypes = [ctypes.c_void_p]

        def probe(path):
            handle = kernel.CreateFileW(str(path), 0x40000000, 0, None, 3, 0, None)
            if handle == ctypes.c_void_p(-1).value:
                return ctypes.get_last_error()
            self.assertTrue(kernel.CloseHandle(handle))
            return 0

        with tempfile.TemporaryDirectory() as tmp:
            other = Path(tmp, "portable")
            other.mkdir()
            for name in IMAGES:
                with self.subTest(name=name):
                    target = Path(tmp, name)
                    self.assertEqual(probe(target), 2)
                    self.assertFalse(target.exists())
                    shutil.copyfile(sys.executable, target)
                    shutil.copyfile(target, other / name)
                    # DONT_RESOLVE_DLL_REFERENCES maps the image without running it.
                    image = kernel.LoadLibraryExW(str(target), None, 1)
                    if not image:
                        raise ctypes.WinError(ctypes.get_last_error())
                    try:
                        self.assertEqual(probe(target), 32)
                        self.assertEqual(probe(other / name), 0)
                        self.assertEqual(probe(target), 32)
                    finally:
                        self.assertTrue(kernel.FreeLibrary(image))
                    self.assertEqual(probe(target), 0)
                    self.assertEqual(target.read_bytes(), Path(sys.executable).read_bytes())

    @unittest.skipUnless(shutil.which("ISCC.exe") or
                         (Path(os.getenv("ProgramFiles(x86)", "")) / "Inno Setup 6/ISCC.exe").is_file(),
                         "requires Inno Setup")
    def test_compile_synthetic_payload(self):
        with tempfile.TemporaryDirectory() as tmp:
            dist = Path(tmp, "synthetic payload")
            dist.mkdir()
            for name in (*IMAGES, "LICENSES.txt", "SHA256SUMS"):
                (dist / name).write_bytes(name.encode("ascii"))
            compile_installer(dist, Path(tmp, "fixture.exe"), "0.0.0-smoke", "0.0.0.0")
