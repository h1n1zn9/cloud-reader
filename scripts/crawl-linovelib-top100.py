#!/usr/bin/env python3
"""
CloudReader — 嗶哩輕小說最熱門 100 部自動批次歸檔至 Google Drive（支援斷點續傳與限流冷卻）

特色：
  1. 透過本機 CloudReader（自動停用 Tailscale，絕不影響美國伺服器）執行，使用台灣家用 IP 速度更快更穩。
  2. 嚴格依照雲端分類結構上傳：
     - epub        -> 輕小說-EPUB/嗶哩輕小說（繁體）/<書名>.epub (或 _ch1-30.epub)
     - md-single   -> 輕小說-MD/嗶哩輕小說（繁體）/<書名>.md
     - md-chapters -> 輕小說-MD/嗶哩輕小說（繁體）/<書名>/001_章名.md + images/
     - both        -> 同書分別產出 EPUB 與 MD（各放各的資料夾，絕不混放）
  3. 完整斷點續傳（data_local/linovelib_top100_state.json）：隨時 Ctrl+C 或重開機，下次啟動直接從上次斷點繼續。
  4. 遇到 LN-RATE 自動止損打包 + 冷卻倒數（預設 360 秒），解封後自動從下一章續抓。

範例：
  python scripts/crawl-linovelib-top100.py --dry-run
  python scripts/crawl-linovelib-top100.py --format epub --max-books 100 --chapters-per-book 0
  python scripts/crawl-linovelib-top100.py --format both --md-mode md-chapters --max-books 100
"""

import argparse
import os
import signal
import sys
import time
import urllib.parse

_SCRIPTS_DIR = os.path.dirname(os.path.abspath(__file__))
if _SCRIPTS_DIR not in sys.path:
    sys.path.insert(0, _SCRIPTS_DIR)
import cr_common

SOURCE_ID = 1827634460  # 嗶哩輕小說（繁體）
BASE_DIR = cr_common.BASE_DIR
DATA_DIR = cr_common.DATA_LOCAL_DIR
QUEUE_PATH = os.path.join(DATA_DIR, "linovelib_top100_queue.json")
STATE_PATH = os.path.join(DATA_DIR, "linovelib_top100_state.json")

api_json = cr_common.api_json
is_server_alive = cr_common.is_server_alive
seed_local_catalog = cr_common.seed_local_catalog
load_json = cr_common.load_json
save_json_atomic = cr_common.save_json_atomic
parse_partial_last_chapter = cr_common.parse_partial_last_chapter

STOP_REQUESTED = False


def start_local_server(port):
    return cr_common.start_local_server(port, log_name="crawler_server.log", data_dir=DATA_DIR, label="Server")


def _on_sigint(_sig, _frame):
    global STOP_REQUESTED
    STOP_REQUESTED = True
    print("\n[Ctrl+C] 收到中斷訊號，將儲存斷點進度並安全結束...", flush=True)


signal.signal(signal.SIGINT, _on_sigint)


def sleep_countdown(seconds, reason):
    seconds = int(max(0, seconds))
    if seconds <= 0:
        return
    print(f"[冷卻] {reason} — 等待 {seconds} 秒...", flush=True)
    end = time.time() + seconds
    while time.time() < end:
        if STOP_REQUESTED:
            return
        rem = int(end - time.time())
        if rem > 0 and rem % 30 == 0:
            print(f"       ...剩餘 {rem} 秒", flush=True)
        time.sleep(1)


QUEUE_TTL = 7 * 86400


def range_key(fmt, chapters_per_book, target_end):
    return f"{fmt}|ch={chapters_per_book}|end={target_end}"


def fetch_top_books(base_url, target_count, refresh=False):
    cached = []
    if os.path.exists(QUEUE_PATH):
        cached = load_json(QUEUE_PATH, [])
        if not refresh and len(cached) >= target_count and time.time() - os.path.getmtime(QUEUE_PATH) < QUEUE_TTL:
            print(f"[清單] 載入已快取的熱門榜單（共 {len(cached)} 部，取前 {target_count} 部）", flush=True)
            return cached[:target_count]

    print(f"[清單] 正在從嗶哩輕小說熱門排行抓取前 {target_count} 部作品清單...", flush=True)
    books = []
    seen = set()
    page = 1
    while len(books) < target_count and page <= 20 and not STOP_REQUESTED:
        print(f"       讀取熱門榜第 {page} 頁（目前已收集 {len(books)}/{target_count} 部）...", flush=True)
        try:
            res = api_json(base_url, f"/api/sources/{SOURCE_ID}/browse?mode=popular&page={page}", timeout=45)
        except Exception as e:
            if "RATE" in str(e) or "429" in str(e) or "過於頻繁" in str(e):
                sleep_countdown(180, f"讀取熱門榜第 {page} 頁遭遇限流")
                continue
            print(f"[WARN] 第 {page} 頁讀取失敗：{e}", flush=True)
            break

        items = res.get("list") or []
        if not items:
            break
        added = 0
        for it in items:
            link = (it.get("link") or "").strip()
            name = (it.get("name") or "").strip()
            if not link or not name or link in seen:
                continue
            seen.add(link)
            books.append({
                "rank": len(books) + 1,
                "name": name,
                "link": link,
                "imageUrl": it.get("imageUrl") or "",
            })
            added += 1
            if len(books) >= target_count:
                break

        if not res.get("hasNextPage") or added == 0:
            break
        page += 1
        time.sleep(2.5)

    if len(books) < target_count and len(cached) >= len(books):
        return cached[:target_count]
    if len(books) >= max(target_count, len(cached)):
        save_json_atomic(QUEUE_PATH, books)
        print(f"[清單] ✅ 已收集 {len(books)} 部熱門輕小說並儲存至 {QUEUE_PATH}", flush=True)
    return books[:target_count]


def wait_for_job(base_url, job_id, label):
    last_msg = ""
    while not STOP_REQUESTED:
        for _ in range(3):
            if STOP_REQUESTED:
                return {"status": "stopped", "error": "stopped by user"}
            time.sleep(1)
        data = api_json(base_url, "/api/archive/jobs", timeout=20)
        jobs = data.get("jobs") or []
        job = next((j for j in jobs if j.get("id") == job_id), None)
        if not job:
            return {"status": "error", "error": "找不到歸檔任務"}
        msg = f"{job.get('status')} ({job.get('done', 0)}/{job.get('total', 0)}) {job.get('message', '')}"
        if msg != last_msg:
            print(f"       {label} -> {msg}", flush=True)
            last_msg = msg
        if job.get("status") in ("done", "error"):
            return job
    return {"status": "stopped", "error": "stopped by user"}


def main():
    parser = argparse.ArgumentParser(description="批次抓取嗶哩輕小說最熱門 100 部並上傳至 Google Drive")
    parser.add_argument("--url", default="http://127.0.0.1:3045", help="本機 CloudReader 網址（預設 http://127.0.0.1:3045）")
    parser.add_argument("--port", type=int, default=3045, help="自動啟動本機伺服器時的 Port（預設 3045）")
    parser.add_argument("--format", choices=["epub", "md-single", "md-chapters", "both"], default="epub",
                        help="輸出格式：epub / md-single / md-chapters / both（EPUB 與 MD 分開雙存）")
    parser.add_argument("--md-mode", choices=["md-single", "md-chapters"], default="md-chapters",
                        help="當 --format both 時，MD 要存成 md-single 還是 md-chapters（預設 md-chapters）")
    parser.add_argument("--max-books", type=int, default=100, help="要抓取的熱門書本數量（預設 100）")
    parser.add_argument("--start-rank", type=int, default=1, help="從熱門榜第幾名開始（預設 1）")
    parser.add_argument("--chapters-per-book", type=int, default=0,
                        help="每本書最多抓幾章（0 = 整本全抓，預設 0；想先抓前 30 章可設 30）")
    parser.add_argument("--batch-size", type=int, default=30,
                        help="每批次上傳幾章（預設 30，避免單檔過大與降低限流風險）")
    parser.add_argument("--between-batches", type=int, default=25, help="每批次之間禮貌暫停秒數（預設 25 秒）")
    parser.add_argument("--between-books", type=int, default=15, help="每本書之間暫停秒數（預設 15 秒）")
    parser.add_argument("--cooldown-on-rate", type=int, default=360, help="遇站方限流後自動冷卻秒數（預設 360 秒 = 6 分鐘）")
    parser.add_argument("--refresh-list", action="store_true", help="重新抓取熱門 100 榜單（忽略本機快取）")
    parser.add_argument("--dry-run", action="store_true", help="只抓出熱門 100 書單並列印，不實際下載章節")
    parser.add_argument("--interactive", action="store_true", help="啟動中文互動式選單")
    args = parser.parse_args()

    if hasattr(sys.stdout, "reconfigure"):
        try:
            sys.stdout.reconfigure(encoding="utf-8")
        except Exception:
            pass

    if args.interactive:
        print("============================================================", flush=True)
        print("  嗶哩輕小說最熱門 100 部 — 自動批次歸檔至 Google Drive", flush=True)
        print("  (本機家用 IP 執行，已停用 Tailscale 絕不影響美國伺服器)", flush=True)
        print("  (支援 Ctrl+C 隨時中斷、下次重開自動從斷點接續！)", flush=True)
        print("============================================================\n", flush=True)
        print("請選擇要上傳的雲端格式（EPUB 與 MD 自動分開資料夾存放）：", flush=True)
        print("  [1] EPUB 單檔（含插圖）     -> 輕小說-EPUB/嗶哩輕小說（繁體）/", flush=True)
        print("  [2] Markdown 單檔           -> 輕小說-MD/嗶哩輕小說（繁體）/", flush=True)
        print("  [3] Markdown 分章＋插圖夾   -> 輕小說-MD/嗶哩輕小說（繁體）/書名/", flush=True)
        print("  [4] EPUB ＋ MD 分章 雙格式分開存（最完整）", flush=True)
        print("  [5] 只先列出熱門前 100 部書單（測試不下載）\n", flush=True)
        choice = input("請輸入數字 (1-5，預設 1): ").strip() or "1"
        if choice == "2":
            args.format = "md-single"
        elif choice == "3":
            args.format = "md-chapters"
        elif choice == "4":
            args.format = "both"
        elif choice == "5":
            args.dry_run = True
        else:
            args.format = "epub"

        if not args.dry_run:
            print("\n每本書最多抓幾章？（輸入 0 = 整本全抓；想先快速鋪量可輸入 30）", flush=True)
            ch_in = input("每書章節上限 (預設 0 = 整本全抓): ").strip()
            if ch_in.isdigit():
                args.chapters_per_book = int(ch_in)
            print("", flush=True)

    formats = ["epub", args.md_mode] if args.format == "both" else [args.format]
    base_url = args.url.rstrip("/")

    server_proc = None
    server_log = None
    if not is_server_alive(base_url):
        server_proc, server_log = start_local_server(args.port)
        base_url = f"http://127.0.0.1:{args.port}"

    try:
        # Ensure catalog contains Linovelib source
        srcs = api_json(base_url, "/api/sources", timeout=20).get("sources") or []
        if not any(s.get("id") == SOURCE_ID for s in srcs):
            print("[Sources] 同步 Mangayomi-Plugins 來源清單中...", flush=True)
            api_json(base_url, "/api/sources/refresh", method="POST", payload={}, timeout=60)

        stats = api_json(base_url, "/api/stats", timeout=10)
        upload_ready = bool(stats.get("driveUploadReady"))
        print("============================================================", flush=True)
        print(f" 目標來源：嗶哩輕小說（繁體）熱門前 {args.max_books} 部", flush=True)
        print(f" 歸檔格式：{', '.join(formats)}（EPUB 與 MD 自動分開資料夾）", flush=True)
        print(f" 每書上限：{'整本全抓' if args.chapters_per_book == 0 else f'前 {args.chapters_per_book} 章'}（每批 {args.batch_size} 章）", flush=True)
        print(f" 雲端上傳：{'✅ Google Drive Apps Script 橋接已就緒' if upload_ready else '⚠️ 尚未設定 GDRIVE_UPLOAD_URL，將暫存於 data_local/archived/'}", flush=True)
        print("============================================================", flush=True)

        books = fetch_top_books(base_url, args.max_books, refresh=args.refresh_list)
        if not books:
            print("❌ 無法取得熱門榜單，請稍後再試。", flush=True)
            return

        if args.dry_run:
            print(f"\n=== 嗶哩輕小說最熱門前 {len(books)} 部（Dry Run） ===", flush=True)
            for b in books:
                print(f"  #{b['rank']:03d}  {b['name']}  ({b['link']})")
            return

        state = load_json(STATE_PATH, {"books": {}})
        book_states = state.setdefault("books", {})

        active_ranges = []
        for b in books:
            if STOP_REQUESTED:
                break
            rank = b["rank"]
            if rank < args.start_rank:
                continue
            link = b["link"]
            name = b["name"]
            bs = book_states.setdefault(link, {"rank": rank, "name": name, "formats": {}})

            if any(fmt in bs["formats"] for fmt in formats):
                print(f"[提示] {name} 有舊版無範圍紀錄，將重新確認抓取範圍", flush=True)

            print(f"\n[#{rank:03d}/{len(books)}] 📖 開始處理：{name}", flush=True)

            # Fetch detail + full chapter list (with rate-limit retry)
            detail = None
            for attempt in range(3):
                if STOP_REQUESTED:
                    break
                try:
                    q = urllib.parse.urlencode({"url": link})
                    detail = api_json(base_url, f"/api/sources/{SOURCE_ID}/detail?{q}", timeout=45)
                    break
                except Exception as e:
                    if "RATE" in str(e) or "429" in str(e) or "過於頻繁" in str(e):
                        sleep_countdown(args.cooldown_on_rate, f"讀取《{name}》目錄遭限流")
                    else:
                        print(f"       ⚠️ 讀取目錄失敗 ({attempt+1}/3)：{e}", flush=True)
                        time.sleep(5)

            if STOP_REQUESTED:
                break
            if not detail or not detail.get("chapters"):
                print(f"       ❌ 略過《{name}》：無法取得章節目錄", flush=True)
                bs["lastError"] = "failed to fetch detail"
                save_json_atomic(STATE_PATH, state)
                continue

            # Reverse chapters so index 1 = first chapter (matching Web UI behavior)
            raw_chs = list(reversed(detail.get("chapters") or []))
            total_chs = len(raw_chs)
            target_end = total_chs if args.chapters_per_book <= 0 else min(total_chs, args.chapters_per_book)
            author = detail.get("author") or ""
            cover_url = detail.get("imageUrl") or b.get("imageUrl") or ""
            book_title = detail.get("name") or name
            bs["name"] = book_title
            bs["totalChapters"] = total_chs
            print(f"       共 {total_chs} 章（本次目標第 1 ~ {target_end} 章）", flush=True)

            ordered_payload = [{"index": i + 1, "name": c.get("name") or f"第{i+1}章", "url": c.get("url") or ""} for i, c in enumerate(raw_chs)]

            keys = [range_key(fmt, args.chapters_per_book, target_end) for fmt in formats]
            active_ranges.append((bs["formats"], keys))
            for fmt, key in zip(formats, keys):
                if STOP_REQUESTED:
                    break
                fs = bs["formats"].setdefault(key, {"cursor": 1, "done": False})
                if fs.get("done"):
                    print(f"       [{fmt}] ✅ 已完成，跳過", flush=True)
                    continue

                cursor = max(1, int(fs.get("cursor", 1)))
                rate_retries = 0

                while cursor <= target_end and not STOP_REQUESTED:
                    end_at = min(target_end, cursor + args.batch_size - 1)
                    label = f"[#{rank:03d} {fmt} ch {cursor}-{end_at}/{target_end}]"
                    print(f"       ▶ 啟動批次 {label}...", flush=True)

                    try:
                        res = api_json(base_url, "/api/archive/start", method="POST", payload={
                            "sourceId": SOURCE_ID,
                            "itemType": 2,
                            "format": fmt,
                            "bookName": book_title,
                            "bookLink": link,
                            "coverUrl": cover_url,
                            "author": author,
                            "chapters": ordered_payload,
                            "startFrom": cursor,
                            "endAt": end_at,
                            "limit": args.batch_size,
                            "incrementalOnly": False,
                        }, timeout=30)
                    except Exception as e:
                        print(f"       ❌ 建立歸檔任務失敗：{e}", flush=True)
                        break

                    job_id = res["job"]["id"]
                    job = wait_for_job(base_url, job_id, label)
                    if job.get("status") == "stopped":
                        save_json_atomic(STATE_PATH, state)
                        break

                    if job.get("status") == "done":
                        partial_note = job.get("partialNote") or ""
                        if partial_note:
                            # Circuit breaker saved chapters up to B! Advance cursor to B+1 and cool down cleanly!
                            last_ok = parse_partial_last_chapter(partial_note)
                            if last_ok and last_ok >= cursor:
                                cursor = last_ok + 1
                            else:
                                cursor += max(1, int(job.get("done") or 0))
                            fs["cursor"] = cursor
                            fs["updatedAt"] = time.strftime("%Y-%m-%dT%H:%M:%SZ", time.gmtime())
                            save_json_atomic(STATE_PATH, state)
                            rate_retries = 0
                            sleep_countdown(args.cooldown_on_rate, f"{label} 觸發限流止損，已安全上傳前段，冷卻後從第 {cursor} 章續抓")
                            continue

                        # Clean full batch completion!
                        cursor = end_at + 1
                        fs["cursor"] = cursor
                        fs["updatedAt"] = time.strftime("%Y-%m-%dT%H:%M:%SZ", time.gmtime())
                        if cursor > target_end:
                            fs["done"] = True
                            print(f"       ✅ 《{book_title}》({fmt}) 全數完成上傳！", flush=True)
                        save_json_atomic(STATE_PATH, state)
                        rate_retries = 0

                        if cursor <= target_end and not STOP_REQUESTED:
                            sleep_countdown(args.between_batches, "批次間禮貌暫停防限流")
                    else:
                        err_msg = job.get("error") or job.get("message") or "unknown error"
                        rate_retries += 1
                        print(f"       ⚠️ 批次失敗 ({rate_retries}/3)：{err_msg}", flush=True)
                        if rate_retries >= 3:
                            fs["lastError"] = err_msg
                            save_json_atomic(STATE_PATH, state)
                            print(f"       ⏭️ 連續失敗 3 次，先記下斷點並跳至下一本", flush=True)
                            break
                        sleep_countdown(args.cooldown_on_rate, "遇限流或錯誤，冷卻後重試本批次")

            if not STOP_REQUESTED:
                sleep_countdown(args.between_books, "書本間禮貌間隔")

        done_cnt = sum(all(records.get(k, {}).get("done") for k in keys) for records, keys in active_ranges)
        print(f"\n============================================================", flush=True)
        print(f" 執行結束！已完成 {done_cnt} / {len(books)} 部（斷點已存於 {STATE_PATH}）", flush=True)
        print(f" 下次重新執行將自動從上次斷點無縫接續！", flush=True)
        print(f"============================================================", flush=True)
    finally:
        if server_proc is not None:
            print("[Server] 正在關閉背景本機 CloudReader...", flush=True)
            server_proc.terminate()
            try:
                server_proc.wait(timeout=5)
            except Exception:
                server_proc.kill()
        if server_log is not None:
            server_log.close()


if __name__ == "__main__":
    main()
