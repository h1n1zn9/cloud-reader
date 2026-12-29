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

    def test_local_proxy(self):
        path = "/api/img-proxy?url=https%3A%2F%2Fexample.org%2Fa.jpg"
        base = "http://127.0.0.1:3042"
        with patch("urllib.request.OpenerDirector.open") as request:
            for invalid in ("/api/auth/login", "/../secret", "/api/img-proxy?url=%2e%2e/secret"):
                with self.assertRaises(ValueError):
                    books.fetch_local_proxy_image(base, invalid)
            for host in ("http://example.org:80", base + "@example.org", base + "/..", "http://localhost:0"):
                with self.assertRaises(ValueError):
                    books.fetch_local_proxy_image(host, path)
            request.assert_not_called()
            response = io.BytesIO(b"image")
            response.status = 200
            response.headers = {"Content-Type": "image/png"}
            request.return_value = response
            self.assertEqual(books.fetch_local_proxy_image(base, path), (b"image", "image/png"))
            self.assertEqual(request.call_args.args[0].full_url, base + path)
        with self.assertRaises(ValueError):
            books.NoImageRedirect().redirect_request(Request(base + path), None, 302, "", {}, "https://example.org")

    def test_layer_three_routes_cover_and_illustrations(self):
        local = "http://127.0.0.1:3042"
        path = "/api/img-proxy?url=https%3A%2F%2Fexample.org%2Fi&sourceId=2&referer=book"
        external = "https://example.org/page.jpg"
        replies = [{}, {"list": [{"name": "book", "link": "link"}]},
                   {"imageUrl": external, "chapters": [{"name": "插圖", "url": "ch"}]},
                   {"html": f'<img src="{path.replace("&", "&amp;")}"><img src="{external}">'}]
        image = (b"x" * 8192, "image/png")
        with (patch.object(books, "_ensure_temp_local_server", return_value=(local, None, None)),
              patch.object(books, "_api_local", side_effect=replies), patch.object(books.time, "sleep"),
              patch.object(books, "fetch_local_proxy_image", return_value=image) as proxy,
              patch.object(books, "fetch_url_bytes", return_value=image) as remote):
            volumes, cover, mime = books.fetch_cross_source_illustrations("book", None)
            self.assertEqual((cover, mime), image)
            self.assertEqual(volumes[1], [image, image])
            self.assertEqual(proxy.call_count, 2)
            proxy.assert_called_with(local, path)
            remote.assert_called_once_with(external, timeout=20)
