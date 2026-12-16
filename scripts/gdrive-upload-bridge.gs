/**
 * CloudReader → Google Drive 永久免過期上傳橋接腳本（Google Apps Script）
 *
 * 為什麼用 Apps Script？
 *   - 個人 Google 帳號的 OAuth 測試權杖每 7 天會過期；
 *   - 服務帳戶（Service Account）本身沒有個人雲端硬碟寫入配額；
 *   - Apps Script 以你的個人 Google 帳號執行，直接使用你的 15GB/2TB 配額且「永久不過期」！
 *
 * 部署只要 60 秒：
 *   1. 開啟 https://script.google.com → 點「新專案」
 *   2. 把下面整段貼進去，把 UPLOAD_SECRET 改成你自訂的一串密碼
 *   3. 右上角「部署 → 新增部署作業」→ 類型選「網頁應用程式」
 *      - 執行身分：我
 *      - 誰可以存取：所有人（實際由程式內的 UPLOAD_SECRET 驗證保護）
 *   4. 授權完成後複製「網頁應用程式網址 (https://script.google.com/macros/s/.../exec)」
 *   5. 填入 CloudReader 的 .env：
 *        GDRIVE_UPLOAD_URL=剛複製的網址
 *        GDRIVE_UPLOAD_SECRET=你自訂的密碼
 */

const UPLOAD_SECRET = '請改成你的自訂秘密字串';

function doPost(e) {
  const lock = LockService.getScriptLock();
  try {
    const req = JSON.parse(e.postData.contents);
    if (!UPLOAD_SECRET || req.secret !== UPLOAD_SECRET) {
      return jsonOut({ ok: false, error: 'invalid secret' });
    }
    if (!req.folderId || !req.filename || !req.dataBase64) {
      return jsonOut({ ok: false, error: 'missing fields' });
    }
    if (!lock.tryLock(30000)) return jsonOut({ ok: false, error: 'upload busy' });

    let folder = DriveApp.getFolderById(req.folderId);
    if (req.subPath) {
      const parts = String(req.subPath).split('/').filter(Boolean);
      for (const name of parts) {
        const it = folder.getFoldersByName(name);
        folder = it.hasNext() ? it.next() : folder.createFolder(name);
      }
    }

    // Overwrite existing file with same name to keep library clean
    const existing = folder.getFilesByName(req.filename);
    while (existing.hasNext()) {
      existing.next().setTrashed(true);
    }

    const bytes = Utilities.base64Decode(req.dataBase64);
    const blob = Utilities.newBlob(bytes, req.mimeType || 'application/octet-stream', req.filename);
    const created = folder.createFile(blob);

    return jsonOut({ ok: true, id: created.getId(), name: created.getName() });
  } catch (err) {
    return jsonOut({ ok: false, error: String(err) });
  } finally {
    if (lock.hasLock()) lock.releaseLock();
  }
}

function jsonOut(obj) {
  return ContentService
    .createTextOutput(JSON.stringify(obj))
    .setMimeType(ContentService.MimeType.JSON);
}
