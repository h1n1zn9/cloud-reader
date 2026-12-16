import os
import platform
import shutil
import stat
import sys
import tarfile
import urllib.request

BASE_DIR = os.path.dirname(os.path.abspath(__file__))
BIN_DIR = os.path.join(BASE_DIR, "bin")

arch_raw = platform.machine().lower()
is_arm64 = "aarch64" in arch_raw or "arm64" in arch_raw
go_bin_name = "cloud-reader-linux-arm64" if is_arm64 else "cloud-reader-linux-amd64"
go_bin_path = os.path.join(BASE_DIR, go_bin_name)

# Ensure ./bin is on PATH so CloudReader can find portable node
os.environ["PATH"] = BIN_DIR + os.pathsep + os.environ.get("PATH", "")
if not os.environ.get("PORT") and os.environ.get("SERVER_PORT"):
    os.environ["PORT"] = os.environ["SERVER_PORT"]


def ensure_portable_node():
    """If container is Python-only (no system node), fetch ONLY bin/node once for online JS plugins."""
    runner_file = os.path.join(BASE_DIR, "plugin-runner", "runner.mjs")
    if not os.path.exists(runner_file):
        return
    if shutil.which("node"):
        return

    os.makedirs(BIN_DIR, exist_ok=True)
    node_dst = os.path.join(BIN_DIR, "node")
    if os.path.exists(node_dst):
        return

    node_arch = "arm64" if is_arm64 else "x64"
    url = f"https://nodejs.org/dist/v22.14.0/node-v22.14.0-linux-{node_arch}.tar.gz"
    tmp_tgz = os.path.join(BIN_DIR, "node.tar.gz")
    tmp_node = node_dst + ".tmp"
    print(f"[Boot] 偵測到純 Python 容器，初次自動下載輕量版 Node ({node_arch}) 供線上來源使用...", flush=True)
    try:
        with urllib.request.urlopen(url, timeout=60) as response, open(tmp_tgz, "wb") as out:
            shutil.copyfileobj(response, out, length=256 * 1024)
        # Stream-extract ONLY bin/node (gzip uses <2MB RAM)
        with tarfile.open(tmp_tgz, "r:gz") as tf:
            for member in tf:
                if member.name.endswith("/bin/node") and member.isfile():
                    src = tf.extractfile(member)
                    if src is not None:
                        with src, open(tmp_node, "wb") as out:
                            shutil.copyfileobj(src, out, length=256 * 1024)
                        os.chmod(tmp_node, 0o755)
                        os.replace(tmp_node, node_dst)
                    break
        if os.path.exists(node_dst):
            print("[Boot] ✅ 獨立版 Node 已就緒 (./bin/node)", flush=True)
        else:
            print("[Boot] ⚠️ 未找到 bin/node，線上來源將暫停，Google Drive 仍正常運作", flush=True)
    except Exception as e:
        print(f"[Boot] ⚠️ 自動下載 Node 失敗 ({e})，Google Drive 書庫仍可正常運作", flush=True)
    finally:
        try:
            os.remove(tmp_node)
        except FileNotFoundError:
            pass
        if os.path.exists(tmp_tgz):
            try:
                os.remove(tmp_tgz)
            except OSError:
                pass


def main():
    if not os.path.exists(go_bin_path):
        print(f"[Boot] ❌ 找不到執行檔: {go_bin_path} (arch={arch_raw})", file=sys.stderr, flush=True)
        sys.exit(1)

    os.chmod(go_bin_path, os.stat(go_bin_path).st_mode | stat.S_IXUSR | stat.S_IXGRP | stat.S_IXOTH)
    ensure_portable_node()

    print(f"[Boot] 啟動 {go_bin_name} (arch={arch_raw}, PORT={os.environ.get('PORT', '3042')})...", flush=True)
    # Replace Python process completely with Go binary -> 0 MB Python RAM overhead!
    os.execv(go_bin_path, [go_bin_path])


if __name__ == "__main__":
    main()
