"""Focused installer checks. Never run Setup or touch the installed application."""
import ctypes
import os
from pathlib import Path
import shutil
import struct
import subprocess
import sys
import tempfile
import unittest

from package_windows import compile_installer


SCRIPT = Path(__file__).resolve().parents[1] / "packaging/windows/Hoptern.iss"
IMAGES = ("Hoptern.exe", "ghostty-vt.dll")


def compile_failure_fixture(dist, output, version, numeric):
    """Build a disposable variant for lock, publication and rollback failures."""
    source = SCRIPT.read_text("utf-8-sig")

    def inject(marker, code, *, after=False):
        nonlocal source
        if source.count(marker) != 1:
            raise ValueError(f"Installer fixture needs a unique insertion point: {marker}")
        source = source.replace(marker, marker + "\n" + code if after else code + "\n" + marker)

    # Keep fault switches entirely out of the shipping installer.
    inject("  Blocked, CreatedDir: Boolean;", "  TestLock: THandle;")
    inject("      Blocked := not TargetsReady;", """
      if ExpandConstant('{param:Fault|}') = 'exe' then
        TestLock := OpenTarget(AppImage.Path, $80000000, 1, 0, 3, 0, 0);
      if ExpandConstant('{param:Fault|}') = 'dll' then
        TestLock := OpenTarget(LibraryImage.Path, $80000000, 1, 0, 3, 0, 0);
""")
    # Occupy the actual DLL name after its backup, and leave it unlocked.
    inject("procedure PublishImage(var Image: TImageFile);", """
procedure OccupyDll;
var
  Stream: THandleStream;
  Marker: AnsiString;
begin
  TestLock := OpenTarget(LibraryImage.Path, $40000000, 0, 0, 1, 0, 0);
  if TestLock = THandle(-1) then RaiseException('Cannot create smoke competitor');
  Stream := THandleStream.Create(TestLock);
  try
    Marker := 'smoke competitor';
    Stream.WriteBuffer(Marker, Length(Marker));
  finally
    Stream.Free;
    ReleaseHandle(TestLock, False);
  end;
end;
""")
    inject("  if not RenameLocked(Image.Staged, Image.Path)", """
  if (Image.Name = 'ghostty-vt.dll') and (ExpandConstant('{param:Fault|}') = 'collision') then
    OccupyDll;
""")
    # [Dirs] runs after ssInstall. A regular file cannot contain a directory.
    inject("[Files]", r"""
[Dirs]
Name: "{tmp}\Hoptern.exe\impossible"; Check: FailAfterPublish
""")
    inject("procedure DeinitializeSetup;", """
function FailAfterPublish: Boolean;
begin
  Result := ExpandConstant('{param:Fault|}') = 'after';
end;
""")
    inject("procedure DeinitializeSetup;\nbegin", """
  ReleaseHandle(TestLock, False);
  if AppImage.Saved and LibraryImage.Saved then Log('smoke rollback after publication');
""", after=True)
    fixture = output.with_suffix(".iss")
    icon = SCRIPT.parents[2] / "assets/brand/hoptern.ico"
    fixture.write_text(source.replace(r"..\..\assets\brand\hoptern.ico", str(icon)), "utf-8-sig")
    compiler = shutil.which("ISCC.exe") or Path(os.environ["ProgramFiles(x86)"]) / "Inno Setup 6/ISCC.exe"
    subprocess.run([compiler, "/Q", f"/DPayloadDir={dist}", f"/DAppVersion={version}",
                    f"/DNumericVersion={numeric}", f"/O{output.parent}", f"/F{output.stem}",
                    fixture], check=True)


class InstallerTest(unittest.TestCase):
    def test_launch_on_finish(self):
        source = SCRIPT.read_text(encoding="utf-8-sig")
        run = source.split("[Run]", 1)[1].split("[Code]", 1)[0].strip()
        self.assertIn(r'Filename: "{app}\Hoptern.exe"', run)
        self.assertIn('WorkingDir: "{app}"', run)
        self.assertIn('Description: "{code:LaunchDescription}"', run)
        self.assertCountEqual(run.split("Flags:", 1)[1].split(), ["postinstall", "nowait", "skipifsilent"])
        self.assertIn("Localized('Launch Hoptern', '启动 Hoptern')", source)

    def test_preflight_policy(self):
        source = SCRIPT.read_text(encoding="utf-8-sig")
        for directive in ("AppId=jacketzc.Hoptern", "PrivilegesRequired=lowest",
                          "CloseApplications=no", "RestartApplications=no", "SetupLogging=yes"):
            self.assertIn(directive, source.splitlines())
        for forbidden in ("restartreplace", "RmShutdown", "RmRestart", "TerminateProcess"):
            self.assertNotIn(forbidden.lower(), source.lower())
        self.assertIn("GetUserDefaultUILanguage", source)
        self.assertIn("请关闭正在运行的 Hoptern", source)
        self.assertIn("Please close Hoptern before installing", source)
        loop = source.split("function TargetsReady", 1)[1].split("function PrepareToInstall", 1)[0]
        for target in ("AppImage", "LibraryImage"):
            self.assertLess(loop.index("repeat"), loop.index(f"LockTarget({target})"))
            self.assertLess(loop.index(f"ReleaseHandle({target}.Original"), loop.index("WizardSilent"))
        self.assertLess(loop.index("WizardSilent"), loop.index("MsgBox("))
        self.assertIn("MB_RETRYCANCEL", loop)
        self.assertIn("IDRETRY", loop)
        self.assertNotIn("{#GetSHA256OfFile", source)
        self.assertNotIn("GetSHA256OfStream", source)
        self.assertNotIn("WizardForm.Close", source)
        self.assertNotIn("GetCustomSetupExitCode", source)
        self.assertNotIn("param:Fault", source)
        self.assertNotIn("smoke competitor", source)
        self.assertIn('Type: dirifempty; Name: "{app}"; Check: CreatedAppDir', source.splitlines())
        self.assertIn("CreatedDir := CreateDir(AppDir)", source)
        self.assertIn("Hoptern recovery file exists: ", source)
        self.assertLess(source.index("if FileExists(Path + '.hoptern-rollback')"),
                        source.index("Handle := OpenTarget(Path,"))
        self.assertIn("Log('Hoptern recovery required: ' + Recovery)", source)
        self.assertIn("if not WizardSilent then MsgBox(Recovery", source)
        for name in IMAGES:
            self.assertIn(f'Source: "{{#PayloadDir}}\\{name}"; Flags: dontcopy', source)
            self.assertIn(f'Type: files; Name: "{{app}}\\{name}"', source)
        step = source.split("procedure CurStepChanged", 1)[1]
        order = ["ssInstall", "TargetsReady", "StageImage(AppImage)", "StageImage(LibraryImage)",
                 "PublishImage(AppImage)", "PublishImage(LibraryImage)", "except",
                 "FinishImages(False)", "if Blocked then Abort", "ssPostInstall", "FinishImages(True)"]
        offset = 0
        for marker in order:
            offset = step.index(marker, offset) + len(marker)

    @unittest.skipUnless(sys.platform == "win32", "requires Windows image sections")
    def test_mapped_target_and_retry(self):
        # Exercise LockTarget's exact OPEN_EXISTING probe against an image with
        # no application window, process name, or explicit open file handle.
        self.assertIn("OpenTarget(Path, $40010000, 0, 0, 3, $00200000, 0)", SCRIPT.read_text("utf-8-sig"))
        kernel = ctypes.WinDLL("kernel32", use_last_error=True)
        kernel.CreateFileW.restype = kernel.LoadLibraryExW.restype = ctypes.c_void_p
        kernel.CloseHandle.argtypes = kernel.FreeLibrary.argtypes = [ctypes.c_void_p]

        def probe(path):
            handle = kernel.CreateFileW(str(path), 0x40010000, 0, None, 3, 0x00200000, None)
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

    @unittest.skipUnless(sys.platform == "win32", "requires Windows handle renames")
    def test_rollback_after_both_publications(self):
        self.exercise_rollback(collision=False)

    @unittest.skipUnless(sys.platform == "win32", "requires Windows handle renames")
    def test_competing_dll_recovery(self):
        self.exercise_rollback(collision=True)

    def exercise_rollback(self, collision):
        # Exercise the Windows primitives independently of the Inno event hooks.
        kernel = ctypes.WinDLL("kernel32", use_last_error=True)
        kernel.CreateFileW.restype = ctypes.c_void_p
        handles = []

        def lock(path):
            handle = kernel.CreateFileW(str(path), 0x40010000, 0, None, 3, 0x00200000, None)
            if handle == ctypes.c_void_p(-1).value:
                raise ctypes.WinError(ctypes.get_last_error())
            handles.append(ctypes.c_void_p(handle))
            return handles[-1]

        def rename(handle, path):
            name = str(path).encode("utf-16le")
            # Match the host Python's native pointer width.
            info = struct.pack("@IPI", 0, 0, len(name)) + name + b"\0\0"
            return kernel.SetFileInformationByHandle(handle, 3, info, len(info))

        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp, "安装 测试")
            root.mkdir()
            targets = [root / name for name in IMAGES]
            stages = [root / (name + ".new") for name in IMAGES]
            backups = [root / (name + ".hoptern-rollback") for name in IMAGES]
            for path in targets + stages:
                path.write_bytes(path.name.encode())
            original_ids = [path.stat().st_ino for path in targets]
            try:
                originals = list(map(lock, targets))
                staged = list(map(lock, stages))
                for i, path in enumerate(targets):
                    with self.assertRaises(OSError) as error:
                        lock(path)
                    self.assertEqual(error.exception.winerror, 32)
                    self.assertTrue(rename(originals[i], backups[i]))
                    if collision and i == 1:
                        with path.open("xb") as competitor:
                            competitor.write(b"smoke competitor")
                        competitor_id = path.stat().st_ino
                    self.assertEqual(bool(rename(staged[i], path)), not (collision and i == 1))
                for i in (1, 0):
                    self.assertTrue(kernel.SetFileInformationByHandle(staged[i], 4, b"\1", 1))
                    self.assertTrue(kernel.CloseHandle(handles.pop()))
                    self.assertEqual(bool(rename(originals[i], targets[i])), not (collision and i == 1))
            finally:
                for handle in handles:
                    kernel.CloseHandle(handle)
            if collision:
                self.assertEqual(targets[1].stat().st_ino, competitor_id)
                self.assertEqual(targets[1].read_bytes(), b"smoke competitor")
                self.assertEqual(backups[1].stat().st_ino, original_ids[1])
                # Follow the recovery instructions without replacing either file.
                targets[1].rename(Path(tmp, "competitor"))
                backups[1].rename(targets[1])
            self.assertCountEqual(root.iterdir(), targets)
            self.assertEqual([path.stat().st_ino for path in targets], original_ids)
            for target in targets:
                self.assertEqual(target.read_bytes(), target.name.encode())

    @unittest.skipUnless(shutil.which("ISCC.exe") or
                         (Path(os.getenv("ProgramFiles(x86)", "")) / "Inno Setup 6/ISCC.exe").is_file(),
                         "requires Inno Setup")
    def test_compile_synthetic_payload(self):
        with tempfile.TemporaryDirectory() as tmp:
            dist = Path(tmp, "synthetic payload")
            dist.mkdir()
            for name in (*IMAGES, "LICENSES.txt", "hoptern.package", "SHA256SUMS"):
                (dist / name).write_bytes(name.encode("ascii"))
            compile_installer(dist, Path(tmp, "fixture.exe"), "0.0.0-smoke", "0.0.0.0")
            compile_failure_fixture(dist, Path(tmp, "faults.exe"), "0.0.1", "0.0.1.65535")
