# CloudReader

CloudReader 可同時掃描本地書庫和 Google Drive，共用一個網頁閱讀介面。支援 EPUB、TXT、Markdown（MD）、多章節 Markdown 資料夾（md-folder）、CBZ、圖片資料夾和有聲書。每本有聲書請放在獨立子目錄，支援 MP3、M4A、M4B、AAC、WAV、FLAC、OGG、Opus，實際播放能力依瀏覽器而定。

閱讀 Drive 上的 EPUB 和 CBZ 時，伺服器用 HTTP Range 按需讀取，不需先下載整本書。封面與中繼資料會快取到磁碟，受 `MAX_CACHE_MB` 控制，預設 512 MB。書庫索引、使用者資料、歸檔成品及處理中的暫存檔另計。

## 從原始碼啟動

需要 Go 1.27.4+。線上 JS 來源需要 Node.js 22+ 和 npm。使用 Python 啟動器或 PC 工具時需 Python 3。從專案根目錄執行，讓程式能找到 .env 與 plugin-runner。

```sh
go mod download
npm ci --prefix plugin-runner
go build -o cloud-reader .
go run .
```

只使用本地或 Drive 書庫時可以略過 npm。建置後也可直接執行 `./cloud-reader`，Windows 可用 `go build -o cloud-reader.exe .` 和 `.\cloud-reader.exe`。首次啟動前建立書庫資料夾，將下列內容存為根目錄的 `.env`。

```dotenv
BIND_ADDR=127.0.0.1
PORT=3042
LOCAL_LIBRARY_DIR=./book
DATA_DIR=./data
CACHE_DIR=./data/cache
MAX_CACHE_MB=512
MEM_LIMIT_MB=160
APP_TITLE=CloudReader
TS_DISABLE=true
```

啟動後開啟 [本機閱讀器](http://127.0.0.1:3042/)，執行掃描。環境變數優先於 .env。未設定 BIND_ADDR 時預設監聽所有介面，PORT 可由 SERVER_PORT 提供。開放遠端連線前請設定強密碼 `APP_PASSWORD` 並使用 HTTPS。

## 書庫、同步與備份

- **Google Drive** — 啟用 Drive API，將書庫資料夾分享給服務帳戶，設定 `GDRIVE_FOLDER_ID`（可貼資料夾網址）。用 `SERVICE_ACCOUNT_FILE` 指定金鑰檔，預設為 service-account.json，也可設定 `SERVICE_ACCOUNT_JSON`。需要雲端歸檔或備份時，請依 `scripts/gdrive-upload-bridge.gs` 部署上傳橋接，設定 `GDRIVE_UPLOAD_URL` 與 `GDRIVE_UPLOAD_SECRET`。
- **多使用者** — 各使用者的閱讀進度、收藏與分類分開保存。在另一裝置輸入相同同步碼即可接續閱讀。同步碼請妥善保管。自訂書籍說明由書庫共用，存於 DATA_DIR 下的 descriptions.json，不會改寫原書。
- **備份與還原** — 可下載 JSON 快照，或設定雲端備份。還原會覆寫快照內對應資料，建議先匯出目前狀態。快照包含進度、收藏、分類、說明、來源清單設定與歸檔紀錄，原書、金鑰、來源 Cookie 和 .env 請另行保管。`AUTO_CHECK_HOURS` 和 `AUTO_BACKUP_HOURS` 預設分別為 6 和 24 小時。
- **遠端存取** — 使用內建 Tailscale 時將 `TS_DISABLE` 設為 false，設定 `TS_AUTHKEY` 和 `TS_HOSTNAME`，在 tailnet 啟用 MagicDNS 和 HTTPS 憑證。預設僅供 tailnet 使用，`TS_FUNNEL=true` 會公開服務。使用反向代理可設定 `PUBLIC_URL`。iPhone 可下載 .mobileconfig 安裝全螢幕 Web Clip。

## 部署與維護工具

- Linux 容器可用 `build-linux.ps1` 建置，將符合架構的 `cloud-reader-linux-amd64` 或 `cloud-reader-linux-arm64` 與啟動器放在同一目錄。依面板選用 `node start.js` 或 `python bot.py`。Python 啟動器可在需要時下載並驗證可攜式 Node 22，再用 Go 程式取代自身。線上來源另需部署 plugin-runner 與依賴。
- PC 下載器可透過 `PC_WORKER_SECRET` 連接伺服器工作佇列。用 `python scripts/pc-download-worker.py --help` 查看設定。`scripts/import-books.py` 用於匯入書籍，`scripts/crawl-linovelib-top100.py` 用於批次抓取。僅操作已取得授權的內容。
- `go run ./cmd/organize-drive` 預覽 Drive 檔案整理，`go run ./cmd/resplit-drive` 預覽按卷重分 EPUB。兩者加上 `-apply` 才會寫入 Drive。建議先確認預覽並備份。

## 後端 API

手動送出 `POST /api/scan?async=1` 時記下回傳的 scanSeq。若已有掃描，後續請求會共用一輪排隊重掃。輪詢 `GET /api/stats`，當 completedScanSeq 大於或等於該序號時檢查 lastError 欄位。scanPending 表示仍有重掃等待執行。序號只在本次伺服器執行期間有效。

小說 meta 和 open 的 description 為原書說明，其他文字格式回傳空字串。bootstrap 的 descriptions 與 `GET /api/descriptions` 提供自訂說明對照表。以 JSON 送出 `PUT /api/descriptions`，例如 `{"key":"book-id","description":"我的筆記"}`。用空字串或 `DELETE /api/descriptions?key=book-id` 移除。寫入需通過登入與 CSRF 檢查。

## 授權

本儲存庫未附專案授權檔。重新散布或另作利用前，請向權利人確認授權範圍。第三方相依套件、外掛與書籍依各自授權條款使用。
