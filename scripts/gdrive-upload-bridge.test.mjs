import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import test from 'node:test';
import vm from 'node:vm';

const source = readFileSync(new URL('./gdrive-upload-bridge.gs', import.meta.url), 'utf8');

function upload(fields = {}, failure = '', secret = 'test') {
  const trashed = [];
  const file = id => ({
    getId: () => id, getName: () => 'book.epub',
    setTrashed: value => { if (value) trashed.push(id); },
  });
  const created = file(failure === 'id' ? '' : 'new');
  const folder = {
    createFile() {
      if (failure === 'create') throw Error('create');
      return created;
    },
    getFilesByName() {
      const files = [file('old'), created];
      return { hasNext: () => files.length > 0, next: () => files.shift() };
    },
  };
  const context = vm.createContext({
    LockService: { getScriptLock: () => ({ tryLock: () => true, hasLock: () => false }) },
    DriveApp: { getFolderById: () => folder },
    Utilities: {
      base64Decode() { if (failure === 'decode') throw Error('decode'); },
      newBlob() {},
    },
    ContentService: {
      MimeType: { JSON: 'json' },
      createTextOutput: text => ({ setMimeType: () => JSON.parse(text) }),
    },
  });
  const code = secret === null ? source : source.replace(/const UPLOAD_SECRET = .*;/,
    'const UPLOAD_SECRET = ' + JSON.stringify(secret) + ';');
  vm.runInContext(code, context);
  const contents = JSON.stringify({
    secret: 'test', folderId: 'abcdefghij', filename: 'book.epub', dataBase64: 'YQ==', ...fields,
  });
  return { result: context.doPost({ postData: { contents } }), trashed };
}

test('bridge rejects unconfigured secrets and unsafe fields', () => {
  for (const secret of [null, '']) {
    assert.equal(upload({}, '', secret).result.error, 'secret not configured');
  }
  for (const fields of [{ secret: 'tesT' }, { folderId: 'short' }, { filename: '../a' },
    { filename: 'a\\b' }, { subPath: 'a/../b' }, { filename: 'a\nb' }]) {
    assert.equal(upload(fields).result.ok, false);
  }
});

test('bridge preserves old files on failure and excludes the new ID from cleanup', () => {
  for (const failure of ['decode', 'create', 'id']) {
    const { result, trashed } = upload({}, failure);
    assert.equal(result.ok, false);
    assert.deepEqual(trashed, []);
  }
  const { result, trashed } = upload();
  assert.equal(result.id, 'new');
  assert.deepEqual(trashed, ['old']);
});
