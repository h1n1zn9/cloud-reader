#!/usr/bin/env python3
r"""
CloudReader — 本機 book/ 資料夾自動匯入引擎（TXT -> 帶封面與插圖之繁體 OpenCC EPUB + 直傳 Google Drive）

3 層智慧補圖設計（TXT 解決 99% 純文字，圖片 0 負擔精準對位）：
  1. 官方封面自動補齊：同檔名封面圖 > 輕小說文庫靜態封面圖床 > 線上來源封面。
  2. 本機插圖自動對位：若在 book/<檔名>/ 放入圖片或瀏覽器 Ctrl+S 存下的插圖網頁，自動塞回對應「第X卷 插圖」。
  3. 跨來源「只抓插圖章」自動補圖：每卷只抓 1 個插圖章（幾乎不限流），精準嵌入對應的「第X卷 插圖」章節！
"""

import argparse
import base64
import html
import http.client
import ipaddress
import socket
import json
import mimetypes
import os
import re
import shutil
import subprocess
import sys
import tempfile
import time
import urllib.parse
import urllib.request
import zipfile

_SCRIPTS_DIR = os.path.dirname(os.path.abspath(__file__))
if _SCRIPTS_DIR not in sys.path:
    sys.path.insert(0, _SCRIPTS_DIR)
import cr_common

BASE_DIR = cr_common.BASE_DIR
BOOK_DIR = os.path.join(BASE_DIR, "book")
DONE_DIR = os.path.join(BOOK_DIR, "_done")
DATA_LOCAL_DIR = cr_common.DATA_LOCAL_DIR
OPENCC_BUNDLE = os.path.join(BASE_DIR, "internal", "server", "web", "vendor", "opencc.js")
DEFAULT_UA = cr_common.DEFAULT_UA

load_dotenv = cr_common.load_dotenv
extract_folder_id = cr_common.extract_folder_id
safe_name = cr_common.safe_name
ext_from_mime = cr_common.ext_from_mime
cn_to_int = cr_common.cn_to_int


def decode_text_bytes(raw):
    encodings = ["utf-8", "gb18030", "big5"]
    if raw.startswith((b"\xff\xfe", b"\xfe\xff")):
        encodings.insert(0, "utf-16")
    elif raw.startswith(b"\xef\xbb\xbf"):
        encodings.insert(0, "utf-8-sig")

    # Both legacy codecs accept many of the same byte pairs. Sample prose
    # to distinguish them, keeping GB18030 as the tie breaker.
    common = "的一是在不了有和人這这中大為为上個个我以要他時时來来用們们生到作地於于出就分對对成會会可主發发年動动同工也能下過过子說说國国文中文測試测试繁體体簡简編碼编码輕小說章节章節書书你好世界台灣臺灣漢字內容内容段落第天氣龍門風"
    best = None
    for enc in encodings:
        try:
            decoded = raw.decode(enc)
        except UnicodeDecodeError:
            continue
        if enc.startswith("utf"):
            return decoded, enc
        score = sum(c in common for c in decoded[:4096])
        if best is None or score > best[0]:
            best = score, decoded, enc
    if best:
        return best[1], best[2]
    return raw.decode("utf-8", errors="replace"), "utf-8-fallback"


def opencc_convert_lines(lines):
    """Stream lines as JSON through a single local node + opencc.js process (bounded RAM, no delimiter collisions)."""
    if not lines or not os.path.exists(OPENCC_BUNDLE):
        return lines
    node_bin = shutil.which("node") or os.path.join(BASE_DIR, "bin", "node")
    if not node_bin or not os.path.exists(node_bin):
        return lines
    script = (
        "const rl=require('readline').createInterface({input:process.stdin,crlfDelay:Infinity});"
        "const OpenCC=require(process.argv[1]);"
        "const conv=OpenCC.Converter({from:'cn',to:'twp'});"
        "rl.on('line',(l)=>{try{process.stdout.write(JSON.stringify(conv(JSON.parse(l)))+'\\n');}"
        "catch{process.stdout.write(l+'\\n');}});"
    )
    try:
        payload = "\n".join(json.dumps(s, ensure_ascii=False) for s in lines).encode("utf-8") + b"\n"
        proc = subprocess.run(
            [node_bin, "-e", script, OPENCC_BUNDLE],
            input=payload,
            stdout=subprocess.PIPE,
            stderr=subprocess.PIPE,
            timeout=120,
            check=True,
        )
        out_lines = proc.stdout.decode("utf-8").splitlines()
        if len(out_lines) != len(lines):
            return lines
        return [json.loads(line) for line in out_lines]
    except Exception as e:
        print(f"  [WARN] OpenCC 轉換略過 ({e})，保留原文", flush=True)
        return lines


def opencc_cn_to_twp(text):
    return opencc_convert_lines([text])[0] if text else text


def parse_volume_number(text):
    if not text:
        return 0
    m = re.search(r"第\s*([0-9零一二三四五六七八九十百兩两]+)\s*[卷部冊册]", text)
    if m:
        return cn_to_int(m.group(1))
    m2 = re.search(r"(?:vol\.?|volume)\s*(\d+)", text, re.I)
    if m2:
        return int(m2.group(1))
    return 0


def is_illus_heading(title):
    t = (title or "").strip()
    return any(k in t for k in ("插圖", "插图", "插畫", "插画", "彩插", "彩頁", "彩页"))


def norm_title(s):
    return re.sub(r"[\s\-_～~・·:：!！?？()（）【】\[\]《》「」<>.,，。、]+", "", (s or "").lower())


BANNER_RE = re.compile(
    r"^\s*(?:[★☆◆◇═─━\-=_]{4,}.*|更多精彩熱門.*|更多精彩热门.*|.*wenku8\.com.*|.*linovelib\.com.*)\s*$",
    re.I,
)
TITLE_WRAP_RE = re.compile(r"^\s*[<《【「]([^<>《》【】「」]{2,60})[>》】」]\s*$")
HEADING_RE = re.compile(
    r"^(?:"
    r"第[0-9零一二三四五六七八九十百千萬兩两]+[卷部冊册篇]\s+.+|"
    r"第[0-9零一二三四五六七八九十百千萬兩两]+[卷部冊册章回話话節节](?:\s*[^\s].*)?|"
    r"(?:序章|楔子|引子|終章|终章|尾聲|尾声|後記|后记|間章|间章|幕間|幕间|番外|特典|插圖|插图|插畫|插画)(?:\s+.*)?|"
    r"(?:Prologue|Epilogue|Interlude|Chapter\s+\d+|Vol\.?\s*\d+).*)$",
    re.I,
)
PROSE_END_CHARS = ("。", "，", "、", "；", "：", "」", "』", "”", '"', "…", "—")


def is_chapter_heading(line, prev_blank):
    if not line:
        return False
    if line.startswith("  ") or line.startswith("\t") or line.startswith("\u3000"):
        return False
    s = line.strip()
    if len(s) < 2 or len(s) > 64:
        return False
    if s.endswith(PROSE_END_CHARS):
        return False
    if not HEADING_RE.match(s):
        return False
    if not prev_blank and not s.startswith("第") and len(s) > 20:
        return False
    return True


def parse_txt_novel(raw_text, fallback_stem):
    lines = raw_text.replace("\r\n", "\n").replace("\r", "\n").split("\n")

    source_name = "本機匯入"
    sample_head_tail = "\n".join(lines[:10] + lines[-10:]).lower()
    if "wenku8" in sample_head_tail or "輕小說文庫" in sample_head_tail or "轻小说文库" in sample_head_tail:
        source_name = "輕小說文庫"
    elif "linovelib" in sample_head_tail or "嗶哩輕小說" in sample_head_tail or "哔哩轻小说" in sample_head_tail:
        source_name = "嗶哩輕小說（繁體）"
    elif "esjzone" in sample_head_tail:
        source_name = "ESJ Zone（日輕）"

    book_title = fallback_stem
    title_line_idx = -1
    for i, ln in enumerate(lines[:12]):
        m = TITLE_WRAP_RE.match(ln)
        if m:
            book_title = m.group(1).strip()
            title_line_idx = i
            break

    cleaned = []
    for i, ln in enumerate(lines):
        if i == title_line_idx:
            continue
        if BANNER_RE.match(ln):
            continue
        cleaned.append(ln)

    chapters = []
    cur_title = ""
    cur_paras = []

    def flush_chapter():
        nonlocal cur_title, cur_paras
        body = [p for p in cur_paras if p.strip()]
        is_ill = is_illus_heading(cur_title)
        if body or is_ill:
            chapters.append({
                "title": cur_title or "正文",
                "paras": body,
                "images": [],  # list of (bytes, mime_type)
                "is_illus": is_ill,
                "vol_num": parse_volume_number(cur_title),
            })
        cur_paras = []

    prev_blank = True
    for ln in cleaned:
        stripped = ln.strip()
        if not stripped:
            prev_blank = True
            continue
        if is_chapter_heading(ln, prev_blank):
            flush_chapter()
            cur_title = stripped
            prev_blank = False
            continue
        cur_paras.append(stripped)
        prev_blank = False
    flush_chapter()

    if len(chapters) <= 1 and chapters and sum(len(p) for p in chapters[0]["paras"]) > 20000:
        all_paras = chapters[0]["paras"]
        chapters = []
        buf = []
        char_cnt = 0
        part = 1
        for p in all_paras:
            buf.append(p)
            char_cnt += len(p)
            if char_cnt >= 12000:
                chapters.append({"title": f"第 {part} 節", "paras": buf, "images": [], "is_illus": False, "vol_num": 1})
                buf = []
                char_cnt = 0
                part += 1
        if buf:
            chapters.append({"title": f"第 {part} 節", "paras": buf, "images": [], "is_illus": False, "vol_num": 1})

    return {
        "title": book_title,
        "source": source_name,
        "chapters": chapters,
    }


MAX_IMAGE_BYTES = 15 * 1024 * 1024


def image_addresses(url):
    parsed = urllib.parse.urlsplit(url)
    if (parsed.scheme not in ("http", "https") or not parsed.hostname
            or parsed.username is not None or "%" in parsed.netloc or "\\" in parsed.netloc):
        raise ValueError("Invalid image URL")
    port = parsed.port or (443 if parsed.scheme == "https" else 80)
    addresses = []
    for _, _, _, _, sockaddr in socket.getaddrinfo(parsed.hostname, port, type=socket.SOCK_STREAM):
        ip = ipaddress.ip_address(sockaddr[0])
        ip = getattr(ip, "ipv4_mapped", None) or ip
        if (not ip.is_global or ip.is_multicast or ip.is_reserved or ip.is_loopback
                or ip.is_link_local or ip.is_unspecified or ip.is_private or getattr(ip, "is_site_local", False)):
            raise ValueError("Non-public image address")
        addresses.append((str(ip), port))
    if not addresses:
        raise ValueError("No image addresses")
    return addresses


class ImageRedirect(urllib.request.HTTPRedirectHandler):
    max_redirections = 5

    def redirect_request(self, req, fp, code, msg, headers, newurl):
        addresses = image_addresses(newurl)
        redirected = super().redirect_request(req, fp, code, msg, headers, newurl)
        if redirected is not None:
            redirected.image_addresses = addresses
        return redirected


def image_connection(cls, addresses):
    # Pin validated addresses while preserving the original Host and TLS SNI.
    def connect(address, timeout, source_address):
        for endpoint in addresses:
            try:
                return socket.create_connection(endpoint, timeout, source_address)
            except OSError as exc:
                last_error = exc
        raise last_error

    def factory(*args, **kwargs):
        connection = cls(*args, **kwargs)
        connection._create_connection = connect
        return connection

    return factory


class ImageHTTP(urllib.request.HTTPHandler):
    def http_open(self, req):
        return self.do_open(image_connection(http.client.HTTPConnection, req.image_addresses), req)


class ImageHTTPS(urllib.request.HTTPSHandler):
    def https_open(self, req):
        return self.do_open(image_connection(http.client.HTTPSConnection, req.image_addresses), req)


def fetch_url_bytes(url, referer="", timeout=20):
    headers = {"User-Agent": DEFAULT_UA}
    if referer:
        headers["Referer"] = referer
    addresses = image_addresses(url)
    req = urllib.request.Request(url, headers=headers)
    req.image_addresses = addresses
    opener = urllib.request.build_opener(
        urllib.request.ProxyHandler({}), ImageRedirect(), ImageHTTP(), ImageHTTPS())
    return read_image(opener, req, timeout)


class NoImageRedirect(urllib.request.HTTPRedirectHandler):
    def redirect_request(self, req, fp, code, msg, headers, newurl):
        raise ValueError("Local image redirect blocked")


def fetch_local_proxy_image(base_url, path_and_query, timeout=20):
    match = re.fullmatch(r"http://(?:127\.0\.0\.1|localhost):([0-9]{1,5})", base_url)
    if not match or not 1 <= int(match[1]) <= 65535:
        raise ValueError("Invalid local image server")
    if (not path_and_query.startswith("/api/img-proxy?") or
            ".." in urllib.parse.unquote(path_and_query) or
            re.search(r"[\x00-\x20\x7f#\\]", path_and_query)):
        raise ValueError("Invalid local image path")
    # Like _api_local, use the password-free helper, never the remote worker secret.
    url = f"http://127.0.0.1:{match[1]}" + path_and_query
    req = urllib.request.Request(url, headers={"User-Agent": DEFAULT_UA})
    opener = urllib.request.build_opener(urllib.request.ProxyHandler({}), NoImageRedirect())
    return read_image(opener, req, timeout)


def read_image(opener, req, timeout):
    with opener.open(req, timeout=timeout) as resp:
        if resp.status != 200:
            raise RuntimeError(f"HTTP {resp.status}")
        ct = (resp.headers.get("Content-Type") or "").split(";")[0].strip().lower()
        if not ct.startswith("image/") or ct == "image/":
            raise ValueError("Invalid image Content-Type")
        data = resp.read(MAX_IMAGE_BYTES + 1)
        if len(data) > MAX_IMAGE_BYTES:
            raise ValueError("Image too large")
        return data, ct


def find_companion_cover(txt_path):
    stem = os.path.splitext(txt_path)[0]
    for ext in (".jpg", ".jpeg", ".png", ".webp"):
        cand = stem + ext
        if os.path.exists(cand):
            return cand
    sub_dir = stem
    if os.path.isdir(sub_dir):
        for name in ("cover.jpg", "cover.jpeg", "cover.png", "cover.webp"):
            cand = os.path.join(sub_dir, name)
            if os.path.exists(cand):
                return cand
    return None


def collect_local_illustrations(txt_path):
    """Layer 2: Scan book/<stem>/ for locally saved images or Ctrl+S saved web pages."""
    stem_dir = os.path.splitext(txt_path)[0]
    by_vol = {}  # vol_num (0 = default/first) -> list[(bytes, mime)]
    if not os.path.isdir(stem_dir):
        return by_vol

    img_exts = (".jpg", ".jpeg", ".png", ".webp")
    html_files = []
    for root, _dirs, files in os.walk(stem_dir):
        rel = os.path.relpath(root, stem_dir)
        vol_num = parse_volume_number(rel) if rel != "." else 0
        for f in sorted(files):
            low = f.lower()
            full = os.path.join(root, f)
            if low in ("cover.jpg", "cover.jpeg", "cover.png", "cover.webp"):
                continue
            if low.endswith(img_exts):
                # Skip tiny UI icons (< 15 KB) from Ctrl+S *_files/ folders
                if os.path.getsize(full) < 15 * 1024:
                    continue
                mime = mimetypes.guess_type(full)[0] or "image/jpeg"
                with open(full, "rb") as fp:
                    by_vol.setdefault(vol_num, []).append((fp.read(), mime))
            elif low.endswith((".htm", ".html")):
                html_files.append((vol_num, full))

    # If user saved HTML-only (no local images found), extract remote illustration <img src=...>
    if not by_vol and html_files:
        img_re = re.compile(r'<img[^>]+(?:src|data-src)\s*=\s*["\']([^"\']+)["\']', re.I)
        for vol_num, hpath in html_files:
            try:
                with open(hpath, "rb") as fp:
                    raw, _ = decode_text_bytes(fp.read())
                urls = [html.unescape(url) for url in img_re.findall(raw)]
                for u in urls:
                    if not u.startswith(("http://", "https://")):
                        continue
                    if any(skip in u.lower() for skip in ("logo", "avatar", "icon", "banner", "ad.")):
                        continue
                    try:
                        data, ct = fetch_url_bytes(u, referer="https://www.wenku8.net/")
                        if len(data) >= 15 * 1024:
                            by_vol.setdefault(vol_num, []).append((data, ct))
                    except Exception:
                        pass
            except Exception:
                pass
    return by_vol


def _api_local(base_url, path, timeout=30):
    return cr_common.api_json(base_url, path, timeout=timeout)


def _ensure_temp_local_server(port=13055):
    """Reuse running local CloudReader (3045) or spawn a brief isolated local server for Layer 3 illustration lookup."""
    for p in (3045, port):
        if cr_common.is_server_alive(f"http://127.0.0.1:{p}"):
            return f"http://127.0.0.1:{p}", None, None
    try:
        proc, log_f = cr_common.start_local_server(
            port, log_name="importer_helper.log", data_dir=DATA_LOCAL_DIR, retries=25, poll_interval=0.4, label="Helper",
        )
        return f"http://127.0.0.1:{port}", proc, log_f
    except Exception:
        return None, None, None


def fetch_cross_source_illustrations(book_title, wanted_vols):
    """Layer 3: Fetch ONLY illustration chapters (1 request/volume) from ESJ Zone or Linovelib."""
    by_vol = {}
    cover_bytes = None
    cover_ct = None

    base_url, proc, log_f = _ensure_temp_local_server()
    if not base_url:
        return by_vol, cover_bytes, cover_ct

    try:
        target_norm = norm_title(book_title)
        if len(target_norm) < 2:
            return by_vol, cover_bytes, cover_ct

        esj_id = 900000001
        try:
            sources = _api_local(base_url, "/api/sources", timeout=15).get("sources") or []
            for source in sources:
                if "esjzone" in (str(source.get("baseUrl")) + str(source.get("name"))).lower().replace(" ", ""):
                    esj_id = int(source["id"])
                    break
        except Exception as exc:
            print(f"[ESJ] 使用預設來源 ID: {exc}", flush=True)
        for sid, sname in ((1827634460, "嗶哩輕小說"), (esj_id, "ESJ Zone")):
            try:
                q = urllib.parse.urlencode({"mode": "search", "page": "1", "q": book_title})
                res = _api_local(base_url, f"/api/sources/{sid}/browse?{q}", timeout=25)
                items = res.get("list") or []
                match = None
                for it in items:
                    nt = norm_title(it.get("name") or "")
                    if nt and (nt == target_norm or target_norm in nt or nt in target_norm):
                        match = it
                        break
                if not match:
                    continue

                print(f"   🔎 在 {sname} 找到同書《{match['name']}》，只抓取插圖章節...", flush=True)
                dq = urllib.parse.urlencode({"url": match["link"]})
                det = _api_local(base_url, f"/api/sources/{sid}/detail?{dq}", timeout=30)

                if not cover_bytes and (det.get("imageUrl") or match.get("imageUrl")):
                    cov_u = det.get("imageUrl") or match.get("imageUrl")
                    pq = urllib.parse.urlencode({"url": cov_u, "sourceId": str(sid)})
                    try:
                        cover_bytes, cover_ct = fetch_local_proxy_image(base_url, f"/api/img-proxy?{pq}")
                    except Exception as exc:
                        print(f"   ⚠️ {sname} 封面下載失敗：{exc}", flush=True)

                illus_chs = [c for c in reversed(det.get("chapters") or []) if is_illus_heading(c.get("name"))]
                if not illus_chs:
                    continue

                img_src_re = re.compile(r'<img[^>]+src\s*=\s*["\']([^"\']+)["\']', re.I)
                for ch in illus_chs:
                    vnum = parse_volume_number(ch.get("name")) or 1
                    if wanted_vols and vnum not in wanted_vols:
                        continue
                    if vnum in by_vol and by_vol[vnum]:
                        continue
                    cq = urllib.parse.urlencode({"url": ch["url"], "name": ch.get("name") or ""})
                    try:
                        cres = _api_local(base_url, f"/api/sources/{sid}/chapter-html?{cq}", timeout=35)
                    except Exception as e:
                        print(f"   ⚠️ 略過 {sname} 插圖章 ({ch.get('name')}): {e}", flush=True)
                        continue
                    html_str = cres.get("html") or ""
                    img_urls = [html.unescape(url) for url in img_src_re.findall(html_str)]
                    fetched = []
                    for iu in img_urls:
                        path = iu[len(base_url):] if iu.startswith(base_url + "/") else iu
                        try:
                            if path.startswith("/api/img-proxy?"):
                                data, ct = fetch_local_proxy_image(base_url, path)
                            else:
                                data, ct = fetch_url_bytes(iu, timeout=20)
                            if len(data) >= 8 * 1024:
                                fetched.append((data, ct))
                        except Exception as exc:
                            print(f"   ⚠️ {sname} 插圖下載失敗：{exc}", flush=True)
                    if fetched:
                        by_vol[vnum] = fetched
                        print(f"   🖼️ 已補入第 {vnum} 卷插圖（共 {len(fetched)} 張）", flush=True)
                    time.sleep(1.5)

                if by_vol:
                    break
            except Exception as exc:
                print(f"   ⚠️ 補圖失敗：{exc}", flush=True)
                continue
    finally:
        if proc is not None:
            proc.terminate()
            try:
                proc.wait(timeout=4)
            except Exception:
                proc.kill()
        if log_f is not None:
            log_f.close()

    return by_vol, cover_bytes, cover_ct


def build_epub(epub_path, title, author, chapters, cover_bytes=None, cover_ct="image/jpeg"):
    # Drop empty illustration chapters that still have neither text nor images
    valid_chapters = [ch for ch in chapters if ch.get("paras") or ch.get("images")]

    with zipfile.ZipFile(epub_path, "w", zipfile.ZIP_DEFLATED) as zf:
        mi = zipfile.ZipInfo("mimetype")
        mi.compress_type = zipfile.ZIP_STORED
        zf.writestr(mi, "application/epub+zip")

        zf.writestr("META-INF/container.xml", """<?xml version="1.0" encoding="UTF-8"?>
<container version="1.0" xmlns="urn:oasis:names:tc:opendocument:xmlns:container">
  <rootfiles>
    <rootfile full-path="OEBPS/content.opf" media-type="application/oebps-package+xml"/>
  </rootfiles>
</container>""")

        manifest_items = []
        spine_items = []
        nav_points = []
        uid = f"cr-import-{int(time.time())}"
        img_seq = 0

        if cover_bytes:
            ext = ext_from_mime(cover_ct)
            href = f"Images/cover{ext}"
            ci = zipfile.ZipInfo("OEBPS/" + href)
            ci.compress_type = zipfile.ZIP_STORED
            zf.writestr(ci, cover_bytes)
            manifest_items.append(f'    <item id="cover-img" href="{html.escape(href, quote=True)}" media-type="{html.escape(cover_ct, quote=True)}" properties="cover-image"/>')

        for idx, ch in enumerate(valid_chapters, 1):
            ch_id = f"ch_{idx:04d}"
            ch_href = f"Text/{ch_id}.xhtml"
            ch_title = ch["title"]

            parts = []
            paras = ch.get("paras") or []
            norm_ch_title = re.sub(r"[\s|｜:：\-－—_·•「」『』【】()（）\[\].,，。、!！?？]+", "", ch_title).lower()
            for p_idx, p in enumerate(paras):
                if p_idx == 0 and norm_ch_title:
                    norm_p = re.sub(r"[\s|｜:：\-－—_·•「」『』【】()（）\[\].,，。、!！?？]+", "", p).lower()
                    if norm_p == norm_ch_title:
                        continue
                parts.append(f"<p>{html.escape(p)}</p>")
            for img_data, img_ct in ch.get("images") or []:
                img_seq += 1
                ext = ext_from_mime(img_ct)
                img_href = f"Images/img_{img_seq:03d}{ext}"
                zi = zipfile.ZipInfo("OEBPS/" + img_href)
                zi.compress_type = zipfile.ZIP_STORED
                zf.writestr(zi, img_data)
                manifest_items.append(f'    <item id="img_{img_seq:03d}" href="{html.escape(img_href, quote=True)}" media-type="{html.escape(img_ct, quote=True)}"/>')
                parts.append(f'<div class="illus"><img src="../{img_href}" alt="illustration"/></div>')

            xhtml = f"""<?xml version="1.0" encoding="utf-8"?>
<!DOCTYPE html>
<html xmlns="http://www.w3.org/1999/xhtml" lang="zh-Hant">
<head><meta charset="utf-8"/><title>{html.escape(ch_title)}</title></head>
<body>
<h2>{html.escape(ch_title)}</h2>
{chr(10).join(parts)}
</body>
</html>"""
            zf.writestr("OEBPS/" + ch_href, xhtml)
            manifest_items.append(f'    <item id="{ch_id}" href="{ch_href}" media-type="application/xhtml+xml"/>')
            spine_items.append(f'    <itemref idref="{ch_id}"/>')
            nav_points.append(
                f'    <navPoint id="np-{idx}" playOrder="{idx}"><navLabel><text>{html.escape(ch_title)}</text></navLabel><content src="{ch_href}"/></navPoint>'
            )

        ncx = f"""<?xml version="1.0" encoding="utf-8"?>
<ncx xmlns="http://www.daisy.org/z3986/2005/ncx/" version="2005-1">
  <head><meta name="dtb:uid" content="{uid}"/></head>
  <docTitle><text>{html.escape(title)}</text></docTitle>
  <navMap>
{chr(10).join(nav_points)}
  </navMap>
</ncx>"""
        zf.writestr("OEBPS/toc.ncx", ncx)

        cover_meta = '<meta name="cover" content="cover-img"/>' if cover_bytes else ''
        opf = f"""<?xml version="1.0" encoding="utf-8"?>
<package xmlns="http://www.idpf.org/opf/2007/opf" version="3.0" unique-identifier="uid">
  <metadata xmlns:dc="http://purl.org/dc/elements/1.1/">
    <dc:identifier id="uid">{uid}</dc:identifier>
    <dc:title>{html.escape(title)}</dc:title>
    <dc:creator>{html.escape(author or "")}</dc:creator>
    <dc:language>zh-Hant</dc:language>
    {cover_meta}
  </metadata>
  <manifest>
    <item id="ncx" href="toc.ncx" media-type="application/x-dtbncx+xml"/>
{chr(10).join(manifest_items)}
  </manifest>
  <spine toc="ncx">
{chr(10).join(spine_items)}
  </spine>
</package>"""
        zf.writestr("OEBPS/content.opf", opf)
    return len(valid_chapters), img_seq


def upload_to_drive(env, file_path, sub_path, filename, mime_type):
    upload_url = env.get("GDRIVE_UPLOAD_URL", "").strip()
    folder_id = extract_folder_id(env.get("GDRIVE_FOLDER_ID", ""))
    secret = env.get("GDRIVE_UPLOAD_SECRET", "").strip()
    if not upload_url or not folder_id:
        raise RuntimeError("尚未在 .env 設定 GDRIVE_UPLOAD_URL 或 GDRIVE_FOLDER_ID")

    size = os.path.getsize(file_path)
    if size > 35 * 1024 * 1024:
        raise RuntimeError(f"檔案過大 ({size / (1024*1024):.1f} MB > 35 MB Apps Script 上限)，請改用 Google Drive 桌面版同步")

    with open(file_path, "rb") as f:
        data_b64 = base64.b64encode(f.read()).decode("ascii")

    payload = json.dumps({
        "secret": secret,
        "folderId": folder_id,
        "subPath": sub_path,
        "filename": filename,
        "mimeType": mime_type,
        "dataBase64": data_b64,
    }).encode("utf-8")

    req = urllib.request.Request(upload_url, data=payload, headers={"Content-Type": "application/json"}, method="POST")
    with urllib.request.urlopen(req, timeout=120) as resp:
        body = resp.read().decode("utf-8", errors="replace")
        res = json.loads(body)
        if not res.get("ok"):
            raise RuntimeError(f"Apps Script 回傳錯誤: {body}")
    return True


def trigger_remote_scan(env):
    remote = (env.get("REMOTE_SERVER_URL") or "").strip().rstrip("/")
    if not remote:
        return
    secret = env.get("PC_WORKER_SECRET", "").strip()
    if not secret:
        print("  [WARN] 未設定 PC_WORKER_SECRET，跳過遠端 /api/scan", flush=True)
        return
    try:
        cr_common.api_json(remote, "/api/scan", method="POST", payload={}, secret=secret, timeout=30)
        print(f"  [Remote] ✅ 已通知 {remote} 立即重掃 Google Drive 書庫！", flush=True)
    except Exception:
        pass


_failures = {}


def move_unique(src, directory):
    os.makedirs(directory, exist_ok=True)
    dest = os.path.join(directory, os.path.basename(src))
    if os.path.lexists(dest):
        stem, ext = os.path.splitext(dest)
        dest = f"{stem}_{time.time_ns()}{ext}"
    shutil.move(src, dest)



def process_one_file(file_path, env, opencc_enabled=True, fetch_images=True, dry_run=False, move_to_done=True):
    fname = os.path.basename(file_path)
    ext = os.path.splitext(fname)[1].lower()
    stem = os.path.splitext(fname)[0]

    if ext == ".txt":
        with open(file_path, "rb") as f:
            raw = f.read()
        text, enc = decode_text_bytes(raw)
        parsed = parse_txt_novel(text, stem)
        title = parsed["title"]
        source = parsed["source"]
        chapters = parsed["chapters"]

        if opencc_enabled:
            flat_parts = [title]
            for ch in chapters:
                flat_parts.append(ch["title"])
                flat_parts.append("\n".join(ch["paras"]))
            converted = opencc_convert_lines(flat_parts)
            if len(converted) == len(flat_parts):
                title = converted[0].strip() or title
                pos = 1
                for ch in chapters:
                    ch["title"] = converted[pos].strip() or ch["title"]
                    ch["paras"] = [p for p in converted[pos + 1].split("\n") if p.strip()]
                    pos += 2

        # --- Layer 1: Cover Image ---
        cover_bytes, cover_ct, cover_label = None, "image/jpeg", "無"
        cover_path = find_companion_cover(file_path)
        if cover_path:
            with open(cover_path, "rb") as fp:
                cover_bytes = fp.read()
            cover_ct = mimetypes.guess_type(cover_path)[0] or "image/jpeg"
            cover_label = f"本機 ({os.path.basename(cover_path)})"
        elif fetch_images and source == "輕小說文庫" and stem.isdigit():
            bid = int(stem)
            cov_url = f"https://img.wenku8.com/image/{bid // 1000}/{bid}/{bid}s.jpg"
            try:
                data, ct = fetch_url_bytes(cov_url, timeout=15)
                if len(data) > 2000:
                    cover_bytes, cover_ct, cover_label = data, ct, f"官方封面 ({len(data)//1024} KB)"
            except Exception:
                pass

        # --- Layer 2: Local Saved Illustrations (book/<stem>/) ---
        local_illus = collect_local_illustrations(file_path)
        illus_chapters = [ch for ch in chapters if ch.get("is_illus")]
        for ch in illus_chapters:
            v = ch.get("vol_num") or 1
            if v in local_illus:
                ch["images"].extend(local_illus.pop(v))
            elif 0 in local_illus:
                ch["images"].extend(local_illus.pop(0))
        # If local images existed but TXT had no '插圖' heading, append a dedicated chapter
        for v, imgs in sorted(local_illus.items()):
            if imgs:
                lbl = f"第 {v} 卷 插圖" if v > 0 else "插圖"
                chapters.append({"title": lbl, "paras": [], "images": imgs, "is_illus": True, "vol_num": v or 1})

        # --- Layer 3: Cross-Source Illustration-Only Auto-Fetch (if any illus chapter still empty) ---
        if fetch_images:
            missing_vols = {ch.get("vol_num") or 1 for ch in chapters if ch.get("is_illus") and not ch.get("images")}
            if not any(ch.get("images") for ch in chapters) and not missing_vols:
                missing_vols = {1}
            if missing_vols:
                remote_illus, rem_cov, rem_cov_ct = fetch_cross_source_illustrations(title, missing_vols)
                if not cover_bytes and rem_cov:
                    cover_bytes, cover_ct, cover_label = rem_cov, rem_cov_ct, f"線上來源封面 ({len(rem_cov)//1024} KB)"
                for ch in chapters:
                    if ch.get("is_illus") and not ch.get("images"):
                        v = ch.get("vol_num") or 1
                        if v in remote_illus:
                            ch["images"].extend(remote_illus.pop(v))
                for v, imgs in sorted(remote_illus.items()):
                    if imgs:
                        chapters.append({"title": f"第 {v} 卷 插圖", "paras": [], "images": imgs, "is_illus": True, "vol_num": v})

        safe_book = safe_name(title)
        safe_src = safe_name(source)
        sub_path = f"輕小說-EPUB/{safe_src}/{safe_book}"
        total_illus_imgs = sum(len(ch.get("images") or []) for ch in chapters)

        # Group chapters into per-volume EPUBs when TXT contains >= 2 distinct volumes!
        visible_chs = [ch for ch in chapters if ch.get("paras") or ch.get("images")]
        distinct_vols = sorted({ch.get("vol_num") or 0 for ch in visible_chs if (ch.get("vol_num") or 0) > 0})
        vol_batches = []
        if len(distinct_vols) >= 2:
            cur_vol = distinct_vols[0]
            vol_map = {}
            vol_order = []
            for ch in visible_chs:
                v = ch.get("vol_num") or 0
                if v > 0:
                    cur_vol = v
                if cur_vol not in vol_map:
                    vol_map[cur_vol] = []
                    vol_order.append(cur_vol)
                vol_map[cur_vol].append(ch)
            for v in vol_order:
                lbl = f"第{v:02d}卷"
                vol_batches.append((lbl, f"{safe_book}_{lbl}.epub", f"{title} {lbl}", vol_map[v]))
        else:
            vol_batches.append(("", f"{safe_book}.epub", title, visible_chs))

        print(f"📖 解析 TXT：{fname} ({enc})", flush=True)
        print(f"   書名：{title}（共 {len(vol_batches)} 份分卷）" if len(vol_batches) > 1 else f"   書名：{title}", flush=True)
        print(f"   來源：{source} ｜ 封面：{cover_label} ｜ 內嵌插圖：{total_illus_imgs} 張", flush=True)
        for i, ch in enumerate(visible_chs[:15], 1):
            extra = f" + {len(ch['images'])} 張插圖" if ch.get("images") else ""
            print(f"     {i:02d}. {ch['title']} ({len(ch['paras'])} 段{extra})", flush=True)
        if len(visible_chs) > 15:
            print(f"     ...（其餘 {len(visible_chs) - 15} 章）", flush=True)
        if len(vol_batches) > 1:
            print(f"   雲端路徑：{sub_path}/{vol_batches[0][1]} ... 共 {len(vol_batches)} 卷", flush=True)
        else:
            print(f"   雲端路徑：{sub_path}/{vol_batches[0][1]}", flush=True)

        if dry_run:
            return True

        for b_idx, (vol_lbl, out_name, epub_title, batch_chs) in enumerate(vol_batches, 1):
            tmp_epub = os.path.join(tempfile.gettempdir(), f"cr_imp_{int(time.time())}_{b_idx}.epub")
            try:
                ch_cnt, img_cnt = build_epub(tmp_epub, epub_title, source, batch_chs, cover_bytes=cover_bytes, cover_ct=cover_ct)
                size_kb = os.path.getsize(tmp_epub) / 1024
                tag = f" [{vol_lbl}]" if vol_lbl else ""
                print(f"   ⚙️ 已打包 EPUB{tag} ({size_kb:.1f} KB, {ch_cnt} 章, {img_cnt} 張插圖)，上傳至 Google Drive...", flush=True)
                upload_to_drive(env, tmp_epub, sub_path, out_name, "application/epub+zip")
                print(f"   ✅ 上傳完成：{sub_path}/{out_name}", flush=True)
            finally:
                if os.path.exists(tmp_epub):
                    os.remove(tmp_epub)

        if move_to_done:
            move_unique(file_path, DONE_DIR)
            if cover_path and os.path.exists(cover_path):
                move_unique(cover_path, DONE_DIR)
            stem_dir = os.path.splitext(file_path)[0]
            if os.path.isdir(stem_dir):
                move_unique(stem_dir, DONE_DIR)
        return True

    if ext in (".epub", ".cbz", ".zip", ".md"):
        safe_book = safe_name(stem)
        if ext == ".epub":
            sub_path, mime = f"輕小說-EPUB/本機匯入/{safe_book}", "application/epub+zip"
        elif ext == ".md":
            sub_path, mime = f"輕小說-MD/本機匯入/{safe_book}", "text/markdown"
        else:
            sub_path, mime = f"漫畫/本機匯入/{safe_book}", "application/vnd.comicbook+zip"

        print(f"📦 直接匯入：{fname} -> {sub_path}/{fname}", flush=True)
        if dry_run:
            return True
        upload_to_drive(env, file_path, sub_path, fname, mime)
        print("   ✅ 上傳完成！", flush=True)
        if move_to_done:
            os.makedirs(DONE_DIR, exist_ok=True)
            move_unique(file_path, DONE_DIR)
        return True

    return False


def scan_and_import_book_dir(env=None, opencc_enabled=True, fetch_images=True, dry_run=False):
    if env is None:
        env = load_dotenv()
    if not os.path.isdir(BOOK_DIR):
        return 0
    processed = 0
    for entry in sorted(os.listdir(BOOK_DIR)):
        if entry.startswith(".") or entry == "_done":
            continue
        full = os.path.join(BOOK_DIR, entry)
        if not os.path.isfile(full):
            continue
        ext = os.path.splitext(entry)[1].lower()
        if ext not in (".txt", ".epub", ".cbz", ".zip", ".md"):
            continue
        try:
            before = os.stat(full)
            time.sleep(1)
            after = os.stat(full)
        except OSError:
            continue
        signature = (after.st_size, after.st_mtime_ns)
        if (before.st_size, before.st_mtime_ns) != signature:
            _failures.pop(full, None)
            continue
        try:
            if process_one_file(full, env, opencc_enabled=opencc_enabled, fetch_images=fetch_images, dry_run=dry_run):
                processed += 1
                if not dry_run:
                    _failures.pop(full, None)
            else:
                raise RuntimeError("未完成匯入")
        except Exception as e:
            print(f"❌ 匯入 {entry} 失敗：{e}", flush=True)
            if not dry_run and os.path.isfile(full):
                previous, count = _failures.get(full, (None, 0))
                count = count + 1 if previous == signature else 1
                _failures[full] = (signature, count)
                if count >= 3:
                    move_unique(full, os.path.join(BOOK_DIR, "_failed"))
                    _failures.pop(full, None)
    if processed > 0 and not dry_run:
        trigger_remote_scan(env)
    return processed


def main():
    if hasattr(sys.stdout, "reconfigure"):
        try:
            sys.stdout.reconfigure(encoding="utf-8")
        except Exception:
            pass

    parser = argparse.ArgumentParser(description="掃描 book/ 資料夾並自動轉繁體插圖 EPUB 上傳 Google Drive")
    parser.add_argument("--file", default="", help="指定單一檔案重新匯入（例如 book/_done/4157.txt）")
    parser.add_argument("--no-opencc", action="store_true", help="停用 OpenCC 台灣繁體化")
    parser.add_argument("--no-images", action="store_true", help="停用自動補封面與跨來源補插圖")
    parser.add_argument("--dry-run", action="store_true", help="只預覽解析結果，不實際上傳或搬移檔案")
    args = parser.parse_args()

    env = load_dotenv()
    if args.file:
        ok = process_one_file(
            os.path.abspath(args.file),
            env,
            opencc_enabled=not args.no_opencc,
            fetch_images=not args.no_images,
            dry_run=args.dry_run,
            move_to_done=False,
        )
        if ok and not args.dry_run:
            trigger_remote_scan(env)
        return

    n = scan_and_import_book_dir(env=env, opencc_enabled=not args.no_opencc, fetch_images=not args.no_images, dry_run=args.dry_run)
    if n == 0:
        print("book/ 資料夾目前沒有待匯入的新書（支援 .txt / .epub / .cbz / .zip / .md）。", flush=True)
    else:
        print(f"\n🎉 完成處理 {n} 本書！原檔已移至 book/_done/（dry-run 除外）。", flush=True)


if __name__ == "__main__":
    main()
