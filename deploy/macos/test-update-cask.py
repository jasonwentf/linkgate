"""Offline checks for the release-to-tap verifier (no GitHub credentials)."""
import hashlib
import runpy
import tempfile
import unittest
from pathlib import Path

update = runpy.run_path(str(Path(__file__).with_name("update-cask.py")))["update"]


class UpdateTests(unittest.TestCase):
    def setUp(self):
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        self.root = Path(tmp.name)
        self.dmg = self.root / "Linkgate-1.2.3.dmg"
        self.dmg.write_bytes(b"disk image fixture")
        self.sha = hashlib.sha256(self.dmg.read_bytes()).hexdigest()
        self.checksum = self.root / (self.dmg.name + ".sha256")
        self.checksum.write_text(f"{self.sha}  {self.dmg.name}\n")
        self.cask = self.root / "linkgate.rb"
        self.old = '  version "1.2.2"\n  sha256 "' + '0' * 64 + '"\n  app "Linkgate.app"\n'
        self.cask.write_text(self.old)

    def test_two_stanzas_and_idempotent_retry(self):
        self.assertTrue(update("v1.2.3", self.root, self.cask))
        self.assertEqual(self.cask.read_text(), self.old.replace("1.2.2", "1.2.3").replace('0' * 64, self.sha))
        self.assertFalse(update("v1.2.3", self.root, self.cask))

    def test_rejections_leave_source_untouched(self):
        for tag, text in [("v1.2.3-rc1", self.old), ("v01.2.3", self.old),
                          ("v1.2.3", self.old.replace("1.2.2", "1.2.3")),
                          ("v1.2.3", self.old.replace("1.2.2", "1.10.0")),
                          ("v1.2.3", self.old + self.old)]:
            with self.subTest(tag=tag, text=text):
                self.cask.write_text(text)
                with self.assertRaises(ValueError):
                    update(tag, self.root, self.cask)
                self.assertEqual(self.cask.read_text(), text)

    def test_wrong_file_or_digest(self):
        for checksum in [f"{self.sha}  other.dmg\n", "0" * 64 + f"  {self.dmg.name}\n"]:
            self.checksum.write_text(checksum)
            with self.assertRaises(ValueError):
                update("v1.2.3", self.root, self.cask)
            self.assertEqual(self.cask.read_text(), self.old)


if __name__ == "__main__":
    unittest.main()
