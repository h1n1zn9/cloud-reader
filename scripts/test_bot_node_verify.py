import hashlib
import io
import os
from pathlib import Path
import tarfile
import tempfile
import unittest
from unittest.mock import patch

with patch.dict(os.environ):
    import bot


class NodeVerification(unittest.TestCase):
    def setUp(self):
        tmp = tempfile.TemporaryDirectory(dir=bot.BASE_DIR)
        self.addCleanup(tmp.cleanup)
        self.directory = Path(tmp.name)
        self.archive = self.directory / "archive"
        self.digest = hashlib.sha256(b"abc").hexdigest()

    def test_manifest(self):
        text = self.digest + "  node.tar.gz"
        self.assertEqual(bot.parse_shasum(text, "node.tar.gz"), self.digest)
        for invalid in (text + ".sig", "bad  node.tar.gz"):
            with self.assertRaises(ValueError):
                bot.parse_shasum(invalid, "node.tar.gz")

    def test_download(self):
        with patch("urllib.request.urlopen", return_value=io.BytesIO(b"abc")):
            bot.download_and_verify("url", self.archive, self.digest, 3)
        self.assertEqual(self.archive.read_bytes(), b"abc")

    def test_rejected_downloads_leave_no_files(self):
        for digest, limit in (("0" * 64, 3), (self.digest, 2)):
            with patch("urllib.request.urlopen", return_value=io.BytesIO(b"abc")):
                with self.assertRaises(ValueError):
                    bot.download_and_verify("url", self.archive, digest, limit)
            self.assertEqual(list(self.directory.iterdir()), [])

    def test_upgrade_then_skip_matching_version(self):
        root = "node-v22.15.0-linux-x64"
        buf = io.BytesIO()
        with tarfile.open(fileobj=buf, mode="w:gz") as archive:
            member = tarfile.TarInfo(root + "/bin/node")
            member.size = 3
            archive.addfile(member, io.BytesIO(b"new"))
        manifest = hashlib.sha256(buf.getvalue()).hexdigest() + "  " + root + ".tar.gz"
        node = self.directory / "node"
        marker = self.directory / "node.version"
        node.write_bytes(b"old")
        marker.write_bytes(b"v22.14.0")
        with (patch.object(bot, "BIN_DIR", str(self.directory)), patch.object(bot, "is_arm64", False),
              patch.dict(os.environ, NODE_VERSION="v22.15.0"),
              patch("urllib.request.urlopen", side_effect=[
                  io.BytesIO(b""), io.BytesIO(manifest.encode()), io.BytesIO(buf.getvalue())
              ]) as request):
            bot.ensure_portable_node()
            self.assertEqual(node.read_bytes(), b"old")
            self.assertEqual(marker.read_bytes(), b"v22.14.0")
            bot.ensure_portable_node()
            bot.ensure_portable_node()
            self.assertEqual(request.call_count, 3)
            self.assertEqual(node.read_bytes(), b"new")
            self.assertEqual(marker.read_bytes(), b"v22.15.0")

    def test_latest_without_marker_and_failed_updates(self):
        node = self.directory / "node"
        node.write_bytes(b"old")
        filename = "node-v22.20.0-linux-x64.tar.gz"
        manifest = (self.digest + "  " + filename).encode()
        for download in (OSError("offline"), io.BytesIO(b"bad"), io.BytesIO(b"abc")):
            with (patch.object(bot, "BIN_DIR", self.directory), patch.object(bot, "is_arm64", False),
                  patch.dict(os.environ, NODE_VERSION=""),
                  patch("subprocess.check_output", return_value="v22.9.0") as probe,
                  patch("urllib.request.urlopen", side_effect=[
                      io.BytesIO(manifest), io.BytesIO(manifest), download]) as request,
                  patch("builtins.print") as log):
                bot.ensure_portable_node()
                probe.assert_called_once()
                self.assertEqual(request.call_count, 3)
                self.assertIn("過舊", str(log.call_args_list))
                self.assertIn("保留", str(log.call_args))
                self.assertEqual(node.read_bytes(), b"old")
                self.assertFalse((self.directory / "node.version").exists())

    def test_offline_or_oversize_latest(self):
        node = self.directory / "node"
        node.write_bytes(b"old")
        for response in (OSError("offline"), io.BytesIO(b"x" * (bot.MAX_SHASUM_BYTES + 1))):
            with (patch.object(bot, "BIN_DIR", self.directory), patch.dict(os.environ, NODE_VERSION=""),
                  patch("urllib.request.urlopen", side_effect=[response]), patch("builtins.print") as log):
                bot.ensure_portable_node()
                self.assertIn("保留", str(log.call_args))
                self.assertEqual(node.read_bytes(), b"old")
