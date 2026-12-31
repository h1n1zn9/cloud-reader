import os
from pathlib import Path
import runpy
import unittest
from unittest.mock import patch


class LauncherTest(unittest.TestCase):
    def test_arch(self):
        for arch in ("x86_64", "amd64", "aarch64", "arm64", "armv7", "amd64x"):
            with self.subTest(arch=arch), patch.dict(os.environ), patch("platform.machine", return_value=arch):
                script = str(Path(__file__).resolve().parents[1] / "bot.py")
                if arch in ("armv7", "amd64x"):
                    with self.assertRaises(SystemExit) as exit_info:
                        runpy.run_path(script)
                    self.assertEqual(exit_info.exception.code, 1)
                    continue
                cfg = runpy.run_path(script)
                cpu = "amd64" if arch in ("x86_64", "amd64") else "arm64"
                self.assertEqual(cfg["go_bin_name"], "cloud-reader-linux-" + cpu)
                # execv replaces the launcher, preserving the real child's signal status.
                with patch("os.path.exists", return_value=True), patch("os.stat"), patch("os.chmod"), patch("os.execv") as execute:
                    cfg["main"].__globals__["ensure_portable_node"] = lambda: None
                    cfg["main"]()
                    execute.assert_called_once_with(cfg["go_bin_path"], [cfg["go_bin_path"]])

    def test_signal_exit(self):
        # Represent a shell's exit status for SIGTERM at the exec boundary.
        script = str(Path(__file__).resolve().parents[1] / "bot.py")
        with patch.dict(os.environ), patch("platform.machine", return_value="amd64"):
            cfg = runpy.run_path(script)
            cfg["main"].__globals__["ensure_portable_node"] = lambda: None
            with patch("os.path.exists", return_value=True), patch("os.stat"), patch("os.chmod"), patch("os.execv", side_effect=SystemExit(143)):
                with self.assertRaises(SystemExit) as result:
                    cfg["main"]()
                self.assertEqual(result.exception.code, 143)
