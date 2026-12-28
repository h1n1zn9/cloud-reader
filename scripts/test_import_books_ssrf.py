import importlib
import io
import unittest
from unittest.mock import patch
from urllib.request import Request

books = importlib.import_module("import-books")


class ImageSecurity(unittest.TestCase):
    def test_blocked_urls(self):
        for host in ("127.0.0.1", "169.254.169.254", "10.0.0.1", "[::1]",
                     "[::ffff:127.0.0.1]", "100.64.0.1", "224.0.0.1", "0.0.0.0",
                     "user:pass@8.8.8.8"):
            with self.subTest(host=host), self.assertRaises(ValueError):
                books.fetch_url_bytes("http://" + host + "/")
        with self.assertRaises(ValueError):
            books.fetch_url_bytes("file:///tmp/image.jpg")

    def test_mixed_dns(self):
        records = [(2, 1, 6, "", (ip, 80)) for ip in ("8.8.8.8", "127.0.0.1")]
        with patch("socket.getaddrinfo", return_value=records), self.assertRaises(ValueError):
            books.fetch_url_bytes("http://example.org/")

    def test_redirect(self):
        handler = books.ImageRedirect()
        for url in ("http://127.0.0.1/", "file:///tmp/a", "https://user@8.8.8.8/"):
            with self.assertRaises(ValueError):
                handler.redirect_request(Request("https://example.org"), None, 302, "", {}, url)

    def test_content_and_size(self):
        for mime, data in (("text/html", b"abc"), ("", b"a"), ("image/jpeg", b"abcd"),
                           ("image/png; charset=utf-8", b"abc")):
            response = io.BytesIO(data)
            response.status = 200
            response.headers = {"Content-Type": mime}
            with (patch("urllib.request.OpenerDirector.open", return_value=response),
                  patch.object(books, "MAX_IMAGE_BYTES", 3)):
                if mime.startswith("image/png"):
                    self.assertEqual(books.fetch_url_bytes("https://8.8.8.8/a.jpg"), (data, "image/png"))
                else:
                    with self.assertRaises(ValueError):
                        books.fetch_url_bytes("https://8.8.8.8/a.jpg")
