from pathlib import Path
import tempfile
import unittest
from unittest.mock import patch

import release


class RebuildTests(unittest.TestCase):
    def setUp(self):
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        self.root = Path(tmp.name)
        self.one = self.root / "first"
        self.two = self.root / "second checkout"
        self.targets = ["windows-amd64", "linux-amd64"]
        for out in (self.one, self.two):
            out.mkdir()
            for target in self.targets:
                (out / f"luma-{target}.zip").write_bytes(target.encode())
            self.sign_manifest(out)

    def sign_manifest(self, out):
        files = [out / f"luma-{target}.zip" for target in self.targets]
        (out / "SHA256SUMS").write_bytes("".join(
            f"{release.digest(p)}  {p.name}\n" for p in files).encode())

    def test_changed_zip_with_consistent_manifest(self):
        release.verify_rebuild(self.one, self.two, self.targets)
        (self.two / "luma-windows-amd64.zip").write_bytes(b"different")
        self.sign_manifest(self.two)
        with self.assertRaisesRegex(RuntimeError, "Non-reproducible"):
            release.verify_rebuild(self.one, self.two, self.targets)

    def test_identical_invalid_manifests(self):
        for out in (self.one, self.two):
            (out / "SHA256SUMS").write_bytes(b"invalid\r\n")
        with self.assertRaisesRegex(RuntimeError, "manifest"):
            release.verify_rebuild(self.one, self.two, self.targets)

    def test_unexpected_file(self):
        (self.two / "other.zip").touch()
        with self.assertRaisesRegex(RuntimeError, "Unexpected"):
            release.verify_rebuild(self.one, self.two, self.targets)

    def test_only_tracked_server_inputs(self):
        package = self.root / "cmd" / "luma"
        package.mkdir(parents=True)
        for name in ("main.go", "untracked.go", "local.json", "home.html", "test_test.go"):
            (package / name).touch()
        tracked = b"cmd/luma/main.go\0cmd/luma/local.json\0cmd/luma/home.html\0cmd/luma/test_test.go\0"
        with patch.object(release, "ROOT", self.root.resolve()), patch.object(
                release.subprocess, "check_output", return_value=tracked):
            self.assertEqual(set(release.server_sources()),
                             {Path("cmd/luma/main.go"), Path("cmd/luma/home.html")})


if __name__ == "__main__":
    unittest.main()
