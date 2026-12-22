"""Check package policy and the boundary between native jobs and aggregation."""
from pathlib import Path
import tempfile
import unittest

import release


class ReleaseTest(unittest.TestCase):
    def test_versions(self):
        rc = "0.1.0-rc.1"
        for tag in (None, rc, "v" + rc):
            self.assertEqual(release.versions(rc, tag), ("0.1.0~rc.1", "0.1.0.1"))
        self.assertEqual(release.versions("0.1.0"), ("0.1.0", "0.1.0.65535"))
        for bad in ("0.1.0-dev", "01.0.0", "0.1.0-rc.0", "0.1.0-rc.65535", "65536.0.0"):
            with self.assertRaises(SystemExit):
                release.versions(bad)
        with self.assertRaisesRegex(SystemExit, "does not match VERSION"):
            release.versions(rc, "v0.1.0")

    def test_assembly(self):
        version = "1.2.3-rc.4"
        for case in ("ok", "modified", "missing", "extra"):
            with self.subTest(case=case), tempfile.TemporaryDirectory() as tmp:
                root = Path(tmp)
                expected = []
                for platform, names in release.names(version).items():
                    folder = root / platform
                    folder.mkdir()
                    paths = [folder / name for name in names]
                    for path in paths:
                        path.write_bytes(path.name.encode())
                    (folder / "SHA256SUMS").write_bytes(release.manifest(paths))
                    expected.extend(paths)
                if case == "modified":
                    expected[2].write_bytes(b"changed")
                elif case == "missing":
                    expected[0].unlink()
                elif case == "extra":
                    (root / "linux" / "outer.zip").touch()
                if case != "ok":
                    with self.assertRaises(SystemExit):
                        release.combine(version, root)
                    self.assertFalse((root / "release" / "SHA256SUMS").exists())
                    continue
                release.combine(version, root)
                out = root / "release"
                self.assertEqual(len(list(out.iterdir())), 5)
                self.assertEqual((out / "SHA256SUMS").read_bytes(), release.manifest(expected))
