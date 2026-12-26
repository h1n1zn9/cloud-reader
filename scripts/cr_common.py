"""Shared helpers for CloudReader local Python scripts."""

import json
import os
import re
import shutil
import subprocess
import time
import urllib.error
import urllib.request

BASE_DIR = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))
DATA_LOCAL_DIR = os.path.join(BASE_DIR, "data_local")
DEFAULT_UA = (
    "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 "
    "(KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36"
)


def load_dotenv():
    env = {}
    p = os.path.join(BASE_DIR, ".env")
    if not os.path.exists(p):
        return env
    try:
        with open(p, "r", encoding="utf-8") as f:
            for line in f:
                s = line.strip()
                if not s or s.startswith("#") or "=" not in s:
                    continue
                k, v = s.split("=", 1)
                env[k.strip()] = v.strip().strip('"').strip("'")
    except OSError:
        pass
    return env


def extract_folder_id(raw):
    raw = (raw or "").strip()
    if "/folders/" in raw:
        rest = raw.split("/folders/", 1)[1]
        for sep in ("?", "/", "#"):
            if sep in rest:
                rest = rest.split(sep, 1)[0]
        return rest.strip()
    return raw


def safe_name(s, max_len=70):
    s = re.sub(r'[<>:"/\\|?*\x00-\x1f]+', "_", (s or "").strip()).strip(". ")
    return (s or "book")[:max_len]


def ext_from_mime(ct):
    ct = (ct or "").lower()
    if "png" in ct:
        return ".png"
    if "webp" in ct:
        return ".webp"
    if "gif" in ct:
        return ".gif"
    return ".jpg"


def api_json(base_url, path, method="GET", payload=None, secret="", timeout=45, user_agent=""):
    url = base_url.rstrip("/") + path
    headers = {"Accept": "application/json"}
    if user_agent:
        headers["User-Agent"] = user_agent
    if secret:
        headers["X-Worker-Secret"] = secret
    data = None
    if payload is not None:
        data = json.dumps(payload, ensure_ascii=False).encode("utf-8")
        headers["Content-Type"] = "application/json"
    elif method in ("POST", "PUT", "PATCH"):
        headers["X-Requested-With"] = "CloudReader-CLI"
    req = urllib.request.Request(url, data=data, headers=headers, method=method)
    try:
        with urllib.request.urlopen(req, timeout=timeout) as resp:
            return json.loads(resp.read().decode("utf-8"))
    except urllib.error.HTTPError as e:
        raw = e.read().decode("utf-8", errors="replace")
        try:
            msg = json.loads(raw).get("error", raw)
        except Exception:
            msg = raw
        raise RuntimeError(f"HTTP {e.code}: {msg}") from None


def is_server_alive(base_url):
    try:
        api_json(base_url, "/api/stats", timeout=3)
        return True
    except Exception:
        return False


def seed_local_catalog(data_dir=DATA_LOCAL_DIR):
    os.makedirs(data_dir, exist_ok=True)
    src_data = os.path.join(BASE_DIR, "data")
    for fname in ("sources_catalog.json", "sources_repos.json"):
        src = os.path.join(src_data, fname)
        dst = os.path.join(data_dir, fname)
        if os.path.exists(src) and not os.path.exists(dst):
            shutil.copy2(src, dst)
    src_plugins = os.path.join(src_data, "plugins")
    dst_plugins = os.path.join(data_dir, "plugins")
    if os.path.isdir(src_plugins) and not os.path.exists(dst_plugins):
        shutil.copytree(src_plugins, dst_plugins)


def trim_server_log(stream, max_bytes=5 * 1024 * 1024, live=False):
    """Safely trim oversized server logs without creating sparse NUL holes on Windows."""
    try:
        if os.fstat(stream.fileno()).st_size < max_bytes:
            return False
        if live and os.name == "nt":
            # On Windows, truncating an append handle inherited by a live child causes NUL gaps.
            return True
        stream.flush()
        stream.seek(0)
        stream.truncate(0)
        return True
    except OSError:
        return False


def start_local_server(
    port,
    log_name="local_server.log",
    data_dir=DATA_LOCAL_DIR,
    extra_env=None,
    retries=30,
    poll_interval=0.5,
    label="Local",
):
    exe = os.path.join(BASE_DIR, "cloud-reader.exe" if os.name == "nt" else "cloud-reader-linux-amd64")
    if not os.path.exists(exe):
        raise RuntimeError(f"找不到主程式 {exe}")
    seed_local_catalog(data_dir)
    env = os.environ.copy()
    env.update({
        "TS_DISABLE": "true",
        "TS_FUNNEL": "false",
        "PORT": str(port),
        "BIND_ADDR": "127.0.0.1",
        "DATA_DIR": data_dir,
        "CACHE_DIR": os.path.join(data_dir, "cache"),
        "AUTO_CHECK_HOURS": "0",
        "AUTO_BACKUP_HOURS": "0",
        "APP_PASSWORD": "",
        "NODE_MAX_OLD_SPACE_MB": "256",
    })
    if extra_env:
        env.update(extra_env)

    log_path = os.path.join(data_dir, log_name)
    log_f = open(log_path, "ab")
    trim_server_log(log_f, live=False)
    print(f"[{label}] 啟動本機 CloudReader (127.0.0.1:{port}, TS_DISABLE=true)...", flush=True)
    proc = subprocess.Popen([exe], cwd=BASE_DIR, env=env, stdout=log_f, stderr=subprocess.STDOUT)
    base_url = f"http://127.0.0.1:{port}"
    for _ in range(retries):
        if proc.poll() is not None:
            log_f.close()
            raise RuntimeError(f"本機引擎啟動失敗，請查看 {log_path}")
        if is_server_alive(base_url):
            print(f"[{label}] ✅ 本機引擎已就緒 ({base_url})", flush=True)
            return proc, log_f
        time.sleep(poll_interval)
    proc.terminate()
    log_f.close()
    raise RuntimeError("本機引擎啟動逾時")


def load_json(path, default):
    if not os.path.exists(path):
        return default
    try:
        with open(path, "r", encoding="utf-8") as f:
            return json.load(f)
    except Exception:
        return default


def save_json_atomic(path, data):
    os.makedirs(os.path.dirname(path), exist_ok=True)
    tmp = path + ".tmp"
    with open(tmp, "w", encoding="utf-8") as f:
        json.dump(data, f, ensure_ascii=False, indent=2)
    os.replace(tmp, path)


def parse_partial_last_chapter(partial_note):
    if not partial_note:
        return None
    m = re.search(r"第\s*(\d+)\s*~\s*(\d+)\s*章", partial_note)
    return int(m.group(2)) if m else None


_CH_NUM_PREFIX_RE = re.compile(r"^\s*\d+\s*[|｜]\s*")
_VOL_NUMBERED_RE = re.compile(
    r"^第\s*([0-9０-９零〇一二三四五六七八九十百兩两]+(?:\.[0-9０-９]+)?)\s*([卷巻冊册集部])"
    r"([-－]?(?:上|中|下|前篇|後篇|后篇|完|after|before|extra|ex|sp|番外|外傳|外传))?"
    r"(?:\s|$|[：:·\-—_【（(\[])",
    re.I,
)
_VOL_PREFIX_RE = re.compile(
    r"^(?:卷|巻)\s*([0-9０-９零〇一二三四五六七八九十百兩两]+(?:\.[0-9０-９]+)?)\s*(上|中|下)?(?:\s|$|[：:·\-—_【（(\[])"
)
_VOL_ENGLISH_RE = re.compile(
    r"^(?:vol\.?|volume)\s*([0-9０-９]+(?:\.[0-9０-９]+)?)\s*(上|中|下|after|before|extra|ex|sp)?(?:\s|$|[：:·\-—_【（(\[])",
    re.I,
)
_VOL_DECIMAL_RE = re.compile(r"^([0-9０-９]{1,2}\.[0-9０-９]+)\s+\S+")
_VOL_EP_RE = re.compile(r"^(Ep|Alter)\.?\s*([0-9０-９]+(?:\.[0-9０-９]+)?)(?:\s|$)", re.I)
_VOL_PRESTORY_RE = re.compile(r"^(前日[譚谭])(?:[^\n]*?(〈[上中下]〉|（[上中下]）|\([上中下]\)))?\s+\S+")
_VOL_SHORTSEQ_RE = re.compile(r"^(?:(?:DB|BD)特典\s+\S+\s+)?(結|新)\s*([0-9０-９]+)\s+\S+")
_VOL_NAMED_RE = re.compile(
    r"^(SSS短篇集|SS短篇集|短篇集[0-9０-９零一二三四五六七八九十]*|生賀短篇|外[傳传][0-9０-９零一二三四五六七八九十]*|"
    r"番外篇?[0-9０-９零一二三四五六七八九十]*|Web番外(?:\s+\S+)?|Special\s+book|"
    r"特典集?[0-9０-９零一二三四五六七八九十]*|單行本|单行本|Web版|文[庫库]版|書[籍书]版)\s+\S+",
    re.I,
)

CN_DIGITS = {"零": 0, "〇": 0, "一": 1, "二": 2, "兩": 2, "两": 2, "三": 3, "四": 4, "五": 5, "六": 6, "七": 7, "八": 8, "九": 9}
CN_UNITS = {"十": 10, "百": 100, "千": 1000}


def _to_halfwidth_digits(s):
    return "".join(chr(ord("0") + ord(c) - ord("０")) if "０" <= c <= "９" else c for c in s)


def parse_cn_or_arabic_num(raw):
    s = _to_halfwidth_digits(raw or "").strip()
    if not s:
        return None, ""
    if "." in s:
        a, b = s.split(".", 1)
        n, _ = parse_cn_or_arabic_num(a)
        if n is None:
            return None, ""
        return n, ("." + b.strip()) if b.strip() else ""
    if s.isdigit():
        return int(s), ""
    total, cur, seen = 0, 0, False
    for ch in s:
        if ch in CN_DIGITS:
            cur = CN_DIGITS[ch]
            seen = True
        elif ch in CN_UNITS:
            seen = True
            total += (cur or 1) * CN_UNITS[ch]
            cur = 0
        else:
            return None, ""
    return (total + cur, "") if seen else (None, "")


def cn_to_int(s):
    n, _ = parse_cn_or_arabic_num(s)
    return n or 0


def _format_zero_padded_vol(num, frac, unit, sub):
    unit = {"巻": "卷", "册": "冊", "": "卷"}.get(unit, unit)
    sub = (sub or "").strip().replace("－", "-").replace(" ", "").replace("后篇", "後篇").replace("外传", "外傳")
    if sub:
        low = sub.lower()
        if any(low.startswith(p) for p in ("after", "before", "extra")) or low in ("ex", "sp"):
            sub = "-" + low
        elif any(low.startswith(p) for p in ("-after", "-before", "-extra")) or low in ("-ex", "-sp"):
            sub = low
    return f"第{num:02d}{frac}{unit}{sub}"


def extract_volume_label(ch_name):
    s = _CH_NUM_PREFIX_RE.sub("", (ch_name or "").strip()).strip()
    if not s:
        return ""
    for pat, fn in (
        (_VOL_NUMBERED_RE, lambda m: (m.group(1), m.group(2), m.group(3) or "")),
        (_VOL_PREFIX_RE, lambda m: (m.group(1), "卷", m.group(2) or "")),
        (_VOL_ENGLISH_RE, lambda m: (m.group(1), "卷", m.group(2) or "")),
    ):
        m = pat.match(s)
        if m:
            raw_num, unit, sub = fn(m)
            num, frac = parse_cn_or_arabic_num(raw_num)
            if num is not None:
                return _format_zero_padded_vol(num, frac, unit, sub)
    m = _VOL_DECIMAL_RE.match(s)
    if m:
        num, frac = parse_cn_or_arabic_num(m.group(1))
        if num is not None and frac:
            return _format_zero_padded_vol(num, frac, "卷", "")
    m = _VOL_EP_RE.match(s)
    if m:
        num, frac = parse_cn_or_arabic_num(m.group(2))
        if num is not None:
            return f"{'Alter.' if m.group(1).lower() == 'alter' else 'Ep.'}{num:02d}{frac}"
    m = _VOL_PRESTORY_RE.match(s)
    if m:
        return "前日譚" + (m.group(2) or "").strip()
    m = _VOL_SHORTSEQ_RE.match(s)
    if m:
        num, _ = parse_cn_or_arabic_num(m.group(2))
        if num is not None:
            return f"{m.group(1)}{num:02d}"
    m = _VOL_NAMED_RE.match(s)
    if m:
        lbl = m.group(1).strip().replace("外传", "外傳").replace("文库版", "文庫版").replace("书籍版", "書籍版").replace("单行本", "單行本")
        low = lbl.lower()
        if low == "web版":
            return "Web版"
        if low.startswith("special"):
            return "Special book"
        if low.startswith("web番外"):
            return ("Web番外" + lbl[5:]).replace(" ", "_")
        return lbl
    return ""


def compute_chapter_volume_labels(chapters):
    raw = [extract_volume_label(c.get("name") or "") for c in chapters]
    if not any(raw):
        return [""] * len(chapters), False
    cur = next(lbl for lbl in raw if lbl)
    out = []
    for lbl in raw:
        if lbl:
            cur = lbl
        out.append(cur)
    return out, True
