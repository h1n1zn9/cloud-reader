import importlib
import unittest

decode = importlib.import_module("import-books").decode_text_bytes


class EncodingTests(unittest.TestCase):
    def test_encodings(self):
        for text, codec in [("繁體中文測試", "big5"), ("简体中文测试", "gbk"),
                            ("中文", "utf-16"), ("中文", "utf-8-sig")]:
            with self.subTest(codec=codec):
                raw = text.encode(codec)
                if codec in ("big5", "gbk"):
                    self.assertEqual(len(raw) % 2, 0)
                self.assertEqual(decode(raw)[0], text)
