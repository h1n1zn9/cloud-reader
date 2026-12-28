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

// 建議填入唯一允許的目標資料夾 ID；留空則允許指定合法的 Drive ID。
const ALLOWED_FOLDER_ID = '';

function safeEqual(a, b) {
  if (typeof b !== 'string') return false;
  let diff = a.length ^ b.length;
  for (let i = 0; i < a.length; i++) {
    diff |= a.charCodeAt(i) ^ b.charCodeAt(i);
  }
  return diff === 0;
}

function doPost(e) {
  if (!UPLOAD_SECRET.trim() || UPLOAD_SECRET === '請改成你的自訂秘密字串') {
    return jsonOut({ ok: false, error: 'secret not configured' });
  }
  const lock = LockService.getScriptLock();
  try {
    const req = JSON.parse(e.postData.contents);
    if (!safeEqual(UPLOAD_SECRET, req.secret)) {
      return jsonOut({ ok: false, error: 'invalid secret' });
    }
    const { folderId, filename, subPath = '', dataBase64 } = req;
    const unsafe = /[\/\\\x00-\x1f\x7f-\x9f]/;
    if (typeof folderId !== 'string' || !/^[A-Za-z0-9_-]{10,128}$/.test(folderId) ||
        (ALLOWED_FOLDER_ID && folderId !== ALLOWED_FOLDER_ID) ||
        typeof filename !== 'string' || !filename || filename.length > 255 ||
        filename === '.' || filename.includes('..') || unsafe.test(filename) ||
        typeof subPath !== 'string' || typeof dataBase64 !== 'string' ||
        !dataBase64 || dataBase64.length > 60000000) {
      return jsonOut({ ok: false, error: 'invalid upload' });
    }
    const parts = subPath ? subPath.split('/') : [];
    if (parts.some(p => !p || p === '.' || p === '..' || unsafe.test(p))) {
      return jsonOut({ ok: false, error: 'invalid path' });
    }
    const bytes = Utilities.base64Decode(dataBase64);
    const blob = Utilities.newBlob(bytes, req.mimeType || 'application/octet-stream', filename);
    if (!lock.tryLock(30000)) return jsonOut({ ok: false, error: 'upload busy' });

    let folder = DriveApp.getFolderById(folderId);
    for (const name of parts) {
      const it = folder.getFoldersByName(name);
      folder = it.hasNext() ? it.next() : folder.createFolder(name);
    }

    // 新檔建立成功並取得 ID 後，才將同名舊檔移至垃圾桶。
    const created = folder.createFile(blob);
    const id = created.getId();
    if (!id) throw new Error('missing file ID');
    const existing = folder.getFilesByName(filename);
    while (existing.hasNext()) {
      const file = existing.next();
      if (file.getId() !== id) file.setTrashed(true);
    }
    return jsonOut({ ok: true, id, name: created.getName() });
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
