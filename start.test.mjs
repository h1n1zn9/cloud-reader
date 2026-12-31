import assert from 'node:assert/strict';
import test from 'node:test';
import vm from 'node:vm';
import { readFileSync } from 'node:fs';
import { createRequire } from 'node:module';
import { EventEmitter } from 'node:events';

const source = readFileSync(new URL('./start.js', import.meta.url), 'utf8');
const require = createRequire(import.meta.url);
function run(arch, code, signal) {
  const child = new EventEmitter();
  let path, status;
  const stop = new Error('exit');
  try {
    vm.runInNewContext(source, {
      __dirname: '.', console: { log() {}, error() {} },
      process: { arch, env: {}, on() {}, exit(n) { status = n; throw stop; } },
      require(id) {
        if (id === 'fs') return { existsSync: () => true, chmodSync() {} };
        if (id === 'child_process') return { spawn(p) { path = p; return child; } };
        return require(id);
      },
    });
    child.emit('exit', code, signal);
  } catch (err) {
    if (err !== stop) throw err;
  }
  return [path, status];
}

test('Linux architecture and child exit status', () => {
  assert.deepEqual(run('ia32'), [undefined, 1]);
  assert.deepEqual(run('x64', 0), ['cloud-reader-linux-amd64', 0]);
  assert.deepEqual(run('arm64', 9), ['cloud-reader-linux-arm64', 9]);
  assert.equal(run('arm64', null, 'SIGTERM')[1], 143);
  assert.equal(run('x64', null, 'UNKNOWN')[1], 1);
});
