import importlib
import os
import tempfile
import unittest
from unittest.mock import patch

crawl = importlib.import_module("crawl-linovelib-top100")


class CrawlTests(unittest.TestCase):
    def test_range(self):
        key = crawl.range_key
        self.assertEqual(len({key("epub", 0, 10), key("epub", 10, 10), key("epub", 0, 11)}), 3)

    def test_stale_queue_survives_failure(self):
        with tempfile.TemporaryDirectory() as d, patch.object(crawl, "QUEUE_PATH", os.path.join(d, "q")), \
                patch.object(crawl, "api_json", side_effect=ValueError("offline")) as api:
            old = [{"rank": 1}, {"rank": 2}]
            crawl.save_json_atomic(crawl.QUEUE_PATH, old)
            self.assertEqual(crawl.fetch_top_books("", 2), old)
            api.assert_not_called()
            os.utime(crawl.QUEUE_PATH, (1000000000, 1000000000))
            self.assertEqual(crawl.fetch_top_books("", 2), old)
            api.assert_called_once()
            self.assertEqual(crawl.load_json(crawl.QUEUE_PATH, []), old)
