import importlib.util
import os
import unittest
from unittest.mock import patch

spec = importlib.util.spec_from_file_location(
    "pc_worker", os.path.join(os.path.dirname(__file__), "pc-download-worker.py"))
mod = importlib.util.module_from_spec(spec)
spec.loader.exec_module(mod)


class ReportTest(unittest.TestCase):
    def test_report_includes_claim_token(self):
        with patch.object(mod, "api_json") as post:
            task = {"id": "pc-1", "claimToken": "current"}
            mod.report_progress("https://remote", "s", task, "running", 1, 2, "progress")
            payload = post.call_args.kwargs["payload"]
            self.assertEqual(payload["id"], task["id"])
            self.assertEqual(payload["claimToken"], task["claimToken"])


class SyncPrefsTest(unittest.TestCase):
    def test_all_prefs_pushed_and_bad_ids_skipped(self):
        posts = []
        fetch = lambda: {"prefs": {
            "1827634460": {"_cookie": "cf_clearance=x", "_userAgent": "UA/1",
                           "readingMode": "mobile", "enabled": True, "count": 3},
            "bad": {"_cookie": "nope"},
            "3": {"_userAgent": "UA/2"},
            "4": {"readingMode": "desktop"},
        }}
        n = mod.sync_source_prefs("http://127.0.0.1:1", "https://remote", "s",
                                   fetch=fetch, post=lambda sid, p: posts.append((sid, p)))
        self.assertEqual(n, 3)
        # Plugin prefs ride along with types intact.
        self.assertEqual(posts[0], ("1827634460", {
            "_cookie": "cf_clearance=x", "_userAgent": "UA/1",
            "readingMode": "mobile", "enabled": True, "count": 3}))
        # UA-only source: cookie explicitly cleared, pair stays together.
        self.assertEqual(posts[1], ("3", {"_cookie": "", "_userAgent": "UA/2"}))
        # Pref-only source: cookie/UA cleared, reading mode synced.
        self.assertEqual(posts[2], ("4", {
            "_cookie": "", "_userAgent": "", "readingMode": "desktop"}))

    def test_no_remote_is_noop_and_fetch_failure_tolerated(self):
        self.assertEqual(mod.sync_source_prefs("l", "", "s"), 0)
        def boom():
            raise RuntimeError("down")
        self.assertEqual(mod.sync_source_prefs("l", "r", "s", fetch=boom, post=lambda *a: None), 0)


if __name__ == "__main__":
    unittest.main()
