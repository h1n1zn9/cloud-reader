# CloudReader — 極致輕量 Google Drive ＋ 線上來源雲端閱讀器（內建 Tailscale 穿透）

專為低配無外網 Port 容器（256 MB RAM / 5 GB 硬碟，如 Pterodactyl）與 iPhone `.mobileconfig` 全螢幕 Web Clip 設計。

## 核心特色
- **內建 Tailscale (`tsnet`) 穿透**：免 root、免 `/dev/net/tun`、免開 Port、免買網域，填入 `TS_AUTHKEY` 即可拿到免費固定 HTTPS 網址（支援私有 Tailnet 或 `TS_FUNNEL=true` 公開免 VPN 連線）。
- **Google Drive ZIP Range 零下載串流**：直接透過 Google Drive API v3 `Range` 讀取 `.cbz` / `.epub` 切片，整本 500 MB 漫畫佔用硬碟 0 MB。
- **相容 `Mangayomi-Plugins` 線上 JS 來源**：按需啟動輕量 Node 執行器，閒置 90 秒自動休眠歸零記憶體。
- **iPhone 原生級閱讀體驗**：一鍵產出 `.mobileconfig`（自動帶入穿透網址）、漫畫長條/右翻/3 頁預載、輕小說直排/橫排/4 主題/插圖放大。

## 啟用 Tailscale 內建穿透（本機 & Pterodactyl 皆適用）
1. 打開 [Tailscale Admin → Settings → Keys](https://login.tailscale.com/admin/settings/keys) → 點 **Generate auth key**（建議勾選 **Reusable**，複製 `tskey-auth-...`）。
2. 若要拿到免費 **HTTPS** 憑證：到 **DNS** 頁面開啟 **MagicDNS** 與 **HTTPS Certificates**。
3. 打開 `.env` 填入：
   ```env
   TS_AUTHKEY=tskey-auth-你的金鑰
   TS_HOSTNAME=cloudreader
   TS_FUNNEL=false
   ```
   * `TS_FUNNEL=false`（預設，最安全）：iPhone 開 Tailscale 即可用 `https://cloudreader.<你的tailnet>.ts.net` 連線。
   * `TS_FUNNEL=true`（iPhone 免開 VPN 直接連）：**務必同時設定 `APP_PASSWORD`**，並在 Tailscale Admin 開啟 Funnel。
4. 啟動後點網頁右上角 **📲**，會自動填入你的穿透網址，一鍵下載安裝 `.mobileconfig`！

## 部署到 Pterodactyl 容器（NT$19 256 MB 以上）
1. 在本機執行 `.\build-linux.ps1`（產出 `dist/cloud-reader-linux-amd64`）。
2. 上傳以下檔案到容器根目錄：
   - `dist/cloud-reader-linux-amd64`（若面板是 Node.js 啟動，一併上傳 `start.js` 並把啟動檔設為 `start.js`）
   - `.env`（填入 `TS_AUTHKEY`、`APP_PASSWORD`、選填 `GDRIVE_FOLDER_ID`）
   - `service-account.json`（若使用 Google Drive）
   - `plugin-runner/`（若使用線上 JS 來源；在容器或本機已 `npm install` 好）
3. 啟動容器，從 Console 看到 `✅ Tailscale ... 穿透已就緒: https://...` 即可用 iPhone 連線！
