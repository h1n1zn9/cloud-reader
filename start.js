// Pterodactyl 通用 Node.js 啟動器（自動賦予執行權限、偵測架構、優雅關閉）
const { spawn } = require('child_process');
const path = require('path');
const fs = require('fs');

const binName = process.arch === 'arm64' ? 'cloud-reader-linux-arm64' : 'cloud-reader-linux-amd64';
const binPath = path.join(__dirname, binName);

if (!fs.existsSync(binPath)) {
  console.error(`[Start] 找不到執行檔: ${binPath}`);
  console.error(`[Start] 偵測到容器架構為: ${process.arch}`);
  process.exit(1);
}

try {
  fs.chmodSync(binPath, 0o755);
} catch (err) {
  console.warn('[Start] chmod 警告:', err.message);
}

const env = { ...process.env };
if (!env.PORT && env.SERVER_PORT) {
  env.PORT = env.SERVER_PORT;
}

console.log(`[Start] 啟動 ${binName} (arch=${process.arch}, PORT=${env.PORT || '3042'})...`);
const child = spawn(binPath, [], { stdio: 'inherit', env });
child.on('error', (err) => {
  console.error('[Start] 啟動失敗', err.message);
  process.exitCode = 1;
});

child.on('exit', (code, signal) => {
  console.log(`[Start] CloudReader 已結束 (code=${code}, signal=${signal})`);
  process.exit(code ?? 0);
});

const forward = (sig) => {
  if (child && !child.killed) child.kill(sig);
};
process.on('SIGTERM', () => forward('SIGTERM'));
process.on('SIGINT', () => forward('SIGINT'));
