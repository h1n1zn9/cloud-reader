#!/usr/bin/env python3
"""
CloudReader — 家用電腦高速下載 Worker（支援遠端 POST 派單 + 本機 POST 派單）

使用方式：
  1. 在手機打開 CloudReader，點任一本書的「☁️ 爬進雲端 → 🖥️ 派給家裡電腦高速下載」
     或直接送一個 HTTP POST 到：
       POST https://your-cloudreader.ts.net/api/pc-queue/enqueue
       Header: X-Worker-Secret: <獨立設定的 PC_WORKER_SECRET>
       Body:   {"url": "https://tw.linovelib.com/novel/2979.html", "format": "epub"}
  2. 電腦保持執行 start-pc-worker.bat，每 5 秒自動接單、用台灣家用 IP 下載並整理上傳至 Google Drive！
  3. 上傳完成後自動通知美國伺服器重掃書庫，iPhone 立刻能讀。
"""

import argparse
import importlib.util
import os
import platform
import re
import signal
import sys
import threading
import time
import urllib.parse

_SCRIPTS_DIR = os.path.dirname(os.path.abspath(__file__))
if _SCRIPTS_DIR not in sys.path:
    sys.path.insert(0, _SCRIPTS_DIR)
import cr_common

BASE_DIR = cr_common.BASE_DIR
DATA_DIR = cr_common.DATA_LOCAL_DIR
STOP_REQUESTED = False

load_dotenv = cr_common.load_dotenv
is_server_alive = cr_common.is_server_alive
seed_local_catalog = cr_common.seed_local_catalog
parse_partial_last_chapter = cr_common.parse_partial_last_chapter
extract_volume_label = cr_common.extract_volume_label
compute_chapter_volume_labels = cr_common.compute_chapter_volume_labels


def api_json(base_url, path, method="GET", payload=None, secret="", timeout=45):
    return cr_common.api_json(base_url, path, method=method, payload=payload, secret=secret, timeout=timeout, user_agent="CloudReader-PCWorker/2.0")


def trim_server_log(stream):
    return cr_common.trim_server_log(stream, live=True)


def start_local_server(port):
    return cr_common.start_local_server(
        port, log_name="pc_worker_server.log", data_dir=DATA_DIR,
        extra_env={"ARCHIVER_IMG_CONCURRENCY": "4"}, label="Local",
    )


def _on_sigint(_sig, _frame):
    global STOP_REQUESTED
    STOP_REQUESTED = True
    print("\n[Ctrl+C] 正在安全結束電腦下載 Worker...", flush=True)


signal.signal(signal.SIGINT, _on_sigint)


def sync_source_prefs(local_url, remote_url, secret, fetch=None, post=None):
    """Pull all cloud-saved source prefs into the local engine.

    Every pref is pushed as-is (plugin prefs such as reading mode keep
    their original types); syncing only cookie/UA left plugin settings
    stuck at the local engine's old values. Cookie and UA are always
    pushed together (cf_clearance is bound to UA): when the cloud has
    neither, both are explicitly cleared locally. Values are never
    printed.
    """
    if not remote_url:
        return 0
    fetch = fetch or (lambda: api_json(remote_url, "/api/pc-queue/source-prefs", secret=secret, timeout=15))
    post = post or (lambda sid, payload: api_json(local_url, f"/api/sources/{sid}/prefs", method="POST", payload=payload, timeout=15))
    try:
        prefs = (fetch() or {}).get("prefs") or {}
    except Exception as e:
        print(f"[Prefs] 同步雲端來源設定失敗（沿用本機設定）: {e}", flush=True)
        return 0
    synced = 0
    for sid, saved in prefs.items():
        if not str(sid).isdigit() or not isinstance(saved, dict):
            continue
        payload = dict(saved)
        payload["_cookie"] = str(saved.get("_cookie") or "")
        payload["_userAgent"] = str(saved.get("_userAgent") or "")
        try:
            post(sid, payload)
            synced += 1
        except Exception as e:
            print(f"[Prefs] 來源 {sid} 設定同步失敗: {e}", flush=True)
    if synced:
        print(f"[Prefs] 已同步 {synced} 個來源的設定到本機引擎", flush=True)
    return synced


def detect_source_for_url(local_url, link):
    low = (link or "").lower()
    if "linovelib.com" in low or re.fullmatch(r"\d+", low.strip()):
        return 1827634460, 2
    try:
        srcs = api_json(local_url, "/api/sources", timeout=15).get("sources") or []
        host = urllib.parse.urlparse(link).hostname or ""
        for s in srcs:
            if "esjzone" in low and "esjzone" in (str(s.get("baseUrl")) + str(s.get("name"))).lower().replace(" ", ""):
                return int(s["id"]), 2
            base_host = urllib.parse.urlparse(s.get("baseUrl") or "").hostname or ""
            if base_host and host and (host == base_host or host.endswith("." + base_host) or base_host.endswith("." + host)):
                return int(s["id"]), int(s.get("itemType", 2))
    except Exception:
        pass
    if "esjzone" in low:
        return 900000001, 2
    return 0, 2


def sleep_interruptible(seconds, label="", tick_cb=None):
    if seconds <= 0:
        return
    if label:
        print(f"       [冷卻] {label}（等待 {int(seconds)} 秒）...", flush=True)
    end = time.time() + seconds
    while time.time() < end and not STOP_REQUESTED:
        rem = int(end - time.time())
        if tick_cb and rem > 0 and rem % 60 == 0:
            try:
                tick_cb(rem)
            except Exception:
                pass
        time.sleep(1)


def is_rate_limit_error(msg):
    s = str(msg or "").upper()
    return (
        "RATE" in s
        or "429" in s
        or "過於頻繁" in s
        or "限流" in s
        or "沒有任何章節成功抓到內容" in s
        or "TIMEOUT" in s
        or "DEADLINE" in s
    )


def report_progress(origin_url, secret, task, status, done, total, message, error="", book_name="", cursor=0, job=None):
    payload_extra = {}
    if job:
        if job.get("imageStats"):
            payload_extra["imageStats"] = job["imageStats"]
        if job.get("chapterStats"):
            payload_extra["chapterStats"] = job["chapterStats"]
    try:
        api_json(origin_url, "/api/pc-queue/report", method="POST", secret=secret, payload={
            "id": task["id"],
            "claimToken": task.get("claimToken", ""),
            "status": status,
            "done": done,
            "total": total,
            "cursor": cursor,
            "message": message,
            "error": error,
            "bookName": book_name,
            **payload_extra,
        }, timeout=15)
    except Exception as e:
        print(f"       [WARN] 回報進度失敗: {e}", flush=True)


def probe_chapter_unblocked(local_url, source_id, item_type, ch_obj):
    """Send ONE single lightweight request after cooldown so we don't trigger 8 retries while still rate-limited."""
    if not ch_obj or not ch_obj.get("url"):
        return True, ""
    try:
        if item_type == 0:
            q = urllib.parse.urlencode({"url": ch_obj["url"]})
            api_json(local_url, f"/api/sources/{source_id}/pages?{q}", timeout=30)
        else:
            q = urllib.parse.urlencode({"url": ch_obj["url"], "name": ch_obj.get("name") or ""})
            api_json(local_url, f"/api/sources/{source_id}/chapter-html?{q}", timeout=30)
        return True, ""
    except Exception as e:
        return False, str(e)


def execute_task(local_url, origin_url, secret, task):
    try:
        _execute_task(local_url, origin_url, secret, task)
    except Exception as exc:
        print(f"[Worker] 任務失敗: {exc}", flush=True)
        report_progress(origin_url, secret, task, "error", task.get("done", 0),
                        task.get("total", 0), "執行任務失敗", str(exc), book_name=task.get("bookName", ""))


def _execute_task(local_url, origin_url, secret, task):
    task_id = task["id"]
    link = (task.get("bookLink") or "").strip()
    book_name = (task.get("bookName") or link).strip()
    source_id = int(task.get("sourceId") or 0)
    item_type = int(task.get("itemType", 2))
    fmt = (task.get("format") or ("cbz" if item_type == 0 else "epub")).strip()
    chapters = task.get("chapters") or []
    author = task.get("author") or ""
    cover_url = task.get("coverUrl") or ""

    print(f"\n[接單] 任務 {task_id} | {book_name} ({fmt})", flush=True)
    sync_source_prefs(local_url, origin_url if origin_url != local_url else "", secret)

    # Auto-detect source & fetch detail if caller sent a minimal URL-only POST!
    if source_id == 0:
        source_id, detected_type = detect_source_for_url(local_url, link)
        if fmt != "cbz":
            item_type = detected_type
        if source_id == 0:
            msg = f"無法從網址自動辨識來源：{link}"
            print(f"       ❌ {msg}", flush=True)
            report_progress(origin_url, secret, task, "error", 0, 0, "來源辨識失敗", msg)
            return

    if re.fullmatch(r"\d+", link) and source_id == 1827634460:
        link = f"https://tw.linovelib.com/novel/{link}.html"

    if not chapters:
        report_progress(origin_url, secret, task, "running", 0, 0, "電腦正在讀取作品目錄...")
        det = None
        last_err = ""
        for det_try in range(6):
            if STOP_REQUESTED:
                report_progress(origin_url, secret, task, "error", 0, 0, "電腦 Worker 已手動中斷",
                                "stopped by user", book_name=book_name, cursor=task.get("cursor") or task.get("startFrom") or 1)
                return
            try:
                q = urllib.parse.urlencode({"url": link})
                det = api_json(local_url, f"/api/sources/{source_id}/detail?{q}", timeout=45)
                break
            except Exception as e:
                last_err = str(e)
                if is_rate_limit_error(last_err) and det_try < 5:
                    wait_sec = 300 + det_try * 120
                    msg = f"讀取目錄遇限流，冷卻 {wait_sec // 60} 分鐘後自動重試 ({det_try + 1}/5)..."
                    print(f"       ⚠️ {msg}", flush=True)
                    report_progress(origin_url, secret, task, "running", 0, 0, msg, book_name=book_name)
                    sleep_interruptible(wait_sec, msg)
                    continue
                break
        if not det:
            msg = f"讀取目錄失敗: {last_err}"
            print(f"       ❌ {msg}", flush=True)
            report_progress(origin_url, secret, task, "error", 0, 0, "讀取目錄失敗", msg)
            return
        raw_chs = list(reversed(det.get("chapters") or []))
        if not raw_chs:
            report_progress(origin_url, secret, task, "error", 0, 0, "找不到章節目錄", "目錄為空")
            return
        book_name = det.get("name") or book_name
        author = det.get("author") or author
        cover_url = det.get("imageUrl") or cover_url
        chapters = [{"index": i + 1, "name": c.get("name") or f"第{i+1}章", "url": c.get("url") or ""} for i, c in enumerate(raw_chs)]

    total_chs = len(chapters)
    start_from = max(1, int(task.get("startFrom") or 1))
    end_at = int(task.get("endAt") or 0)
    if end_at <= 0 or end_at > total_chs:
        end_at = total_chs
    if int(task.get("limit") or 0) > 0:
        end_at = min(end_at, start_from + int(task["limit"]) - 1)

    target_count = end_at - start_from + 1
    if target_count <= 0:
        report_progress(origin_url, secret, task, "error", 0, 0, "章節範圍無效",
                        f"起始章 {start_from} 超過終點 {end_at}", book_name=book_name, cursor=start_from)
        return
    default_batch_size = 15 if item_type == 0 else 30
    vol_labels, has_volumes = ([""] * total_chs, False)
    if item_type != 0 and fmt != "md-chapters":
        vol_labels, has_volumes = compute_chapter_volume_labels(chapters)
    saved_cursor = int(task.get("cursor") or 0)
    cursor = max(start_from, saved_cursor) if saved_cursor > start_from and saved_cursor <= end_at else start_from
    completed = max(0, cursor - start_from)
    hard_retries = 0
    rate_retries = 0
    need_probe = False
    rate_cooldowns = [300, 480, 600, 720, 900, 900, 900, 900, 900, 900]  # covers >120 min IP cooldown!

    resume_note = f"（自第 {cursor} 章續傳）" if cursor > start_from else ""
    vol_note = "（依分卷一集一集打包）" if has_volumes else ""
    report_progress(origin_url, secret, task, "running", completed, target_count, f"準備抓取第 {start_from}~{end_at} 章{vol_note}{resume_note}", book_name=book_name, cursor=cursor)

    while cursor <= end_at and not STOP_REQUESTED:
        if need_probe and cursor - 1 < len(chapters):
            print(f"       🔎 單次輕量探針測試第 {cursor} 章是否已解除限流...", flush=True)
            ok_probe, probe_err = probe_chapter_unblocked(local_url, source_id, item_type, chapters[cursor - 1])
            if not ok_probe and is_rate_limit_error(probe_err):
                rate_retries += 1
                max_rate = len(rate_cooldowns)
                if rate_retries > max_rate:
                    report_progress(origin_url, secret, task, "error", completed, target_count, "站方長時間限流，請稍後重派或切換網路 IP", probe_err, book_name=book_name, cursor=cursor)
                    return
                wait_sec = rate_cooldowns[rate_retries - 1]
                mins = wait_sec // 60
                print(f"       ⏳ 探針回報仍在冷卻中，直接續等 {mins} 分鐘（不浪費重試請求）...", flush=True)
                report_progress(origin_url, secret, task, "running", completed, target_count, f"站方 IP 仍在冷卻，{mins} 分鐘後再次輕量探測 ({rate_retries}/{max_rate})...", book_name=book_name, cursor=cursor)
                sleep_interruptible(wait_sec, f"探針冷卻 {mins} 分鐘", tick_cb=lambda rem, r=rate_retries, m=max_rate: report_progress(origin_url, secret, task, "running", completed, target_count, f"站方 IP 冷卻中：剩餘約 {max(1, rem // 60)} 分鐘後探測 ({r}/{m})...", book_name=book_name, cursor=cursor))
                continue
            print("       ✅ 探針通過！恢復高速下載...", flush=True)
            need_probe = False

        cur_vol_label = ""
        if has_volumes and cursor - 1 < len(vol_labels):
            cur_vol_label = vol_labels[cursor - 1]
            # Find the end of this contiguous volume (cap at 60 ch/batch for giant web arcs)
            vol_end = cursor
            while vol_end < end_at and vol_labels[vol_end] == cur_vol_label and (vol_end - cursor + 1) < 60:
                vol_end += 1
            batch_end = vol_end
            batch_limit = max(1, batch_end - cursor + 1)
            # If this volume had to be split across >60 ch sub-batches, append part range to avoid overwriting
            full_vol_start = cursor - 1
            while full_vol_start > 0 and vol_labels[full_vol_start - 1] == cur_vol_label:
                full_vol_start -= 1
            full_vol_end = batch_end
            while full_vol_end < len(vol_labels) and vol_labels[full_vol_end] == cur_vol_label:
                full_vol_end += 1
            if (full_vol_end - full_vol_start) > 60 or cursor > full_vol_start + 1 or batch_end < full_vol_end:
                # Partial volume (either >60 ch arc or mid-volume resume/custom range)
                if cursor > full_vol_start + 1 or batch_end < full_vol_end:
                    cur_vol_label = f"{cur_vol_label}_ch{cursor:03d}-{batch_end:03d}"
            batch_desc = f"分卷 {cur_vol_label} (ch {cursor}~{batch_end})"
        else:
            batch_end = min(end_at, cursor + default_batch_size - 1)
            batch_limit = default_batch_size
            batch_desc = f"批次 ch {cursor}~{batch_end}"

        print(f"       ▶ 抓取{batch_desc} / {end_at} ({fmt})...", flush=True)
        try:
            payload = {
                "sourceId": source_id,
                "itemType": item_type,
                "format": fmt,
                "bookName": book_name,
                "bookLink": link,
                "coverUrl": cover_url,
                "author": author,
                "chapters": chapters,
                "startFrom": cursor,
                "endAt": batch_end,
                "limit": batch_limit,
                "incrementalOnly": bool(task.get("incrementalOnly", False)),
            }
            if cur_vol_label:
                payload["volumeLabel"] = cur_vol_label
            res = api_json(local_url, "/api/archive/start", method="POST", payload=payload, timeout=30)
        except Exception as e:
            report_progress(origin_url, secret, task, "error", completed, target_count, "啟動下載失敗", str(e), book_name=book_name)
            return

        job_id = res["job"]["id"]
        last_line = ""
        failures = 0
        while not STOP_REQUESTED:
            time.sleep(3)
            try:
                jobs = api_json(local_url, "/api/archive/jobs", timeout=20).get("jobs") or []
                job = next((j for j in jobs if j.get("id") == job_id), None)
                if not job:
                    raise RuntimeError("本機任務不存在")
                failures = 0
            except Exception as exc:
                failures += 1
                if failures > 5:
                    report_progress(origin_url, secret, task, "error", completed, target_count,
                                    "本機任務輪詢失敗", str(exc), book_name=book_name)
                    return
                print(f"[Local] 輪詢重試 {failures}/5: {exc}", flush=True)
                continue
            cur_done = min(target_count, completed + int(job.get("done") or 0))
            msg = f"{batch_desc}：{job.get('message') or job.get('status')}"
            if msg != last_line:
                print(f"       [{cur_done}/{target_count}] {msg}", flush=True)
                report_progress(origin_url, secret, task, "running", cur_done, target_count, msg, book_name=book_name, job=job)
                last_line = msg
            if job.get("status") in ("done", "error"):
                break

        if STOP_REQUESTED:
            report_progress(origin_url, secret, task, "error", completed, target_count, "電腦 Worker 已手動中斷", "stopped by user", book_name=book_name, cursor=cursor)
            return

        if job and job.get("status") == "done":
            if job.get("destination") != "gdrive":
                report_progress(origin_url, secret, task, "error", completed, target_count,
                                "Google Drive 上傳未確認", "destination != gdrive", book_name=book_name, cursor=cursor)
                return
            partial_note = job.get("partialNote") or ""
            if partial_note:
                last_ok = parse_partial_last_chapter(partial_note)
                if last_ok and last_ok >= cursor:
                    completed += (last_ok - cursor + 1)
                    cursor = last_ok + 1
                else:
                    step = max(1, int(job.get("done") or 0))
                    completed += step
                    cursor += step
                hard_retries = 0
                rate_retries = 0
                need_probe = True
                wait_sec = 420
                report_progress(origin_url, secret, task, "running", completed, target_count, f"遇限流止損，已傳至第 {cursor-1} 章，冷卻 {wait_sec // 60} 分鐘後自動續抓...", book_name=book_name, cursor=cursor)
                sleep_interruptible(
                    wait_sec,
                    f"站方限流自動冷卻 {wait_sec // 60} 分鐘",
                    tick_cb=lambda rem: report_progress(origin_url, secret, task, "running", completed, target_count, f"站方 IP 冷卻倒數：剩餘約 {max(1, rem // 60)} 分鐘後從第 {cursor} 章續抓...", book_name=book_name, cursor=cursor),
                )
                continue

            completed += (batch_end - cursor + 1)
            cursor = batch_end + 1
            hard_retries = 0
            rate_retries = 0
            need_probe = False
            if cursor <= end_at:
                report_progress(origin_url, secret, task, "running", completed, target_count, f"已完成至第 {cursor-1} 章，短暫暫停後繼續下一批...", book_name=book_name, cursor=cursor)
                sleep_interruptible(15, "批次間禮貌間隔")
        else:
            err_msg = (job.get("error") or job.get("message")) if job else "unknown error"
            if is_rate_limit_error(err_msg):
                rate_retries += 1
                need_probe = True
                max_rate = len(rate_cooldowns)
                print(f"       ⚠️ 遇站方 IP 限流 ({rate_retries}/{max_rate}): {err_msg}", flush=True)
                if rate_retries > max_rate:
                    report_progress(origin_url, secret, task, "error", completed, target_count, "站方長時間限流，請稍後重派或切換網路 IP", err_msg, book_name=book_name, cursor=cursor)
                    return
                wait_sec = rate_cooldowns[rate_retries - 1]
                mins = wait_sec // 60
                report_progress(origin_url, secret, task, "running", completed, target_count, f"站方 IP 冷卻中，{mins} 分鐘後單次探測 ({rate_retries}/{max_rate})...", book_name=book_name, cursor=cursor)
                sleep_interruptible(
                    wait_sec,
                    f"站方 IP 冷卻 {mins} 分鐘 ({rate_retries}/{max_rate})",
                    tick_cb=lambda rem, r=rate_retries, m=max_rate: report_progress(origin_url, secret, task, "running", completed, target_count, f"站方 IP 冷卻中：剩餘約 {max(1, rem // 60)} 分鐘後探測 ({r}/{m})...", book_name=book_name, cursor=cursor),
                )
            else:
                hard_retries += 1
                print(f"       ⚠️ 批次失敗 ({hard_retries}/3): {err_msg}", flush=True)
                if hard_retries >= 3:
                    report_progress(origin_url, secret, task, "error", completed, target_count, "下載失敗", err_msg, book_name=book_name, job=job)
                    return
                report_progress(origin_url, secret, task, "running", completed, target_count, f"遇錯誤暫停 5 分鐘後重試 ({hard_retries}/3)...", book_name=book_name)
                sleep_interruptible(300, "錯誤冷卻 5 分鐘")

    if STOP_REQUESTED or cursor <= end_at:
        reason = "電腦 Worker 已手動中斷" if STOP_REQUESTED else "下載未完成"
        report_progress(origin_url, secret, task, "error", completed, target_count, reason, reason,
                        book_name=book_name, cursor=cursor)
        return
    print(f"       ✅ 任務完成！《{book_name}》已整理上傳至 Google Drive！", flush=True)
    report_progress(origin_url, secret, task, "done", target_count, target_count, f"✅ 已整理上傳至 Google Drive（共 {target_count} 章）！", book_name=book_name, cursor=cursor)


def main():
    if hasattr(sys.stdout, "reconfigure"):
        try:
            sys.stdout.reconfigure(encoding="utf-8")
        except Exception:
            pass

    dotenv = load_dotenv()
    default_remote = os.environ.get("REMOTE_SERVER_URL") or dotenv.get("REMOTE_SERVER_URL") or ""
    default_secret = (
        os.environ.get("PC_WORKER_SECRET")
        or dotenv.get("PC_WORKER_SECRET")
        or ""
    )

    parser = argparse.ArgumentParser(description="CloudReader 家用電腦遠端 POST 下載接單 Worker")
    parser.add_argument("--remote", default=default_remote, help="雲端主伺服器網址（預設讀 .env 的 REMOTE_SERVER_URL）")
    parser.add_argument("--secret", default=default_secret, help="請獨立設定 PC_WORKER_SECRET（預設讀取環境變數或 .env）")
    parser.add_argument("--port", type=int, default=3045, help="本機下載引擎 Port（預設 3045）")
    parser.add_argument("--poll", type=int, default=5, help="輪詢派單間隔秒數（預設 5 秒）")
    parser.add_argument("--name", default=platform.node() or "HomePC", help="顯示於手機上的電腦名稱")
    args = parser.parse_args()

    local_url = f"http://127.0.0.1:{args.port}"
    server_proc = None
    server_log = None
    shutdown = threading.Event()
    if not is_server_alive(local_url):
        server_proc, server_log = start_local_server(args.port)

    try:
        # Ensure local catalog is synced
        srcs = api_json(local_url, "/api/sources", timeout=20).get("sources") or []
        if len(srcs) <= 1:
            api_json(local_url, "/api/sources/refresh", method="POST", payload={}, timeout=60)

        sync_source_prefs(local_url, args.remote, args.secret)
        stats = api_json(local_url, "/api/stats", timeout=10)
        print("============================================================", flush=True)
        print(f" 🖥️  CloudReader 家用電腦下載 Worker 已就緒 ({args.name})", flush=True)
        print(f" 遠端派單佇列：{args.remote + '/api/pc-queue/enqueue' if args.remote else '（未設 REMOTE_SERVER_URL，僅監聽本機佇列與 book/ 目錄）'}", flush=True)
        print(f" 本機派單佇列：{local_url}/api/pc-queue/enqueue", flush=True)
        print(f" 自動丟檔目錄：{os.path.join(BASE_DIR, 'book')}（放入 .txt/.epub/.cbz 即自動轉檔直傳）", flush=True)
        print(f" Google Drive：{'✅ Apps Script 直傳就緒' if stats.get('driveUploadReady') else '⚠️ 尚未設 GDRIVE_UPLOAD_URL'}", flush=True)
        print(" 等待接單中（每 5 秒檢查一次，按 Ctrl+C 結束）...", flush=True)
        print("============================================================", flush=True)

        # Load book/ auto-importer module dynamically
        importer_mod = None
        imp_path = os.path.join(BASE_DIR, "scripts", "import-books.py")
        if os.path.exists(imp_path):
            try:
                spec = importlib.util.spec_from_file_location("cr_import_books", imp_path)
                importer_mod = importlib.util.module_from_spec(spec)
                spec.loader.exec_module(importer_mod)
            except Exception as e:
                print(f"[WARN] 載入 book/ 匯入器失敗: {e}", flush=True)

        def import_loop():
            while not STOP_REQUESTED and not shutdown.is_set():
                try:
                    importer_mod.scan_and_import_book_dir(env=dotenv, opencc_enabled=True, dry_run=False)
                except Exception as e:
                    print(f"[BookImport] 掃描錯誤: {e}", flush=True)
                shutdown.wait(max(1, args.poll))

        if importer_mod is not None:
            threading.Thread(target=import_loop, daemon=True, name="book-import").start()

        remote_warned = False
        while not STOP_REQUESTED:
            if server_proc is not None and server_proc.poll() is not None:
                server_log.close()
                try:
                    server_proc, server_log = start_local_server(args.port)
                except Exception as e:
                    print(f"[Local] 重啟失敗: {e}", flush=True)
                    sleep_interruptible(5)
                    continue
            if server_log:
                trim_server_log(server_log)

            # 1. Check remote Pterodactyl queue first
            if args.remote:
                try:
                    res = api_json(args.remote, "/api/pc-queue/claim", method="POST", secret=args.secret, payload={"workerName": args.name}, timeout=12)
                    if remote_warned:
                        print(f"[Remote] ✅ 已重新連線 {args.remote}", flush=True)
                        remote_warned = False
                    if res.get("task"):
                        execute_task(local_url, args.remote, args.secret, res["task"])
                        continue
                except Exception as e:
                    if not remote_warned:
                        print(f"[Remote] ⚠️ 暫時無法連線遠端佇列 ({e})，將持續重試...", flush=True)
                        remote_warned = True

            # 2. Also check local PC queue (so direct local POST to 127.0.0.1:3045 works too!)
            try:
                res_loc = api_json(local_url, "/api/pc-queue/claim", method="POST", secret=args.secret, payload={"workerName": args.name}, timeout=5)
                if res_loc.get("task"):
                    execute_task(local_url, local_url, args.secret, res_loc["task"])
                    continue
            except Exception:
                pass

            sleep_interruptible(args.poll)
    finally:
        shutdown.set()
        if server_proc is not None:
            print("[Local] 關閉本機下載引擎...", flush=True)
            server_proc.terminate()
            try:
                server_proc.wait(timeout=5)
            except Exception:
                server_proc.kill()
        if server_log is not None:
            server_log.close()


if __name__ == "__main__":
    main()
