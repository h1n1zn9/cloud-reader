import hashlib
import hmac
from pathlib import Path
import re
import tempfile
import os
import platform
import shutil
import subprocess
import stat
import sys
import tarfile
import urllib.request

BASE_DIR = os.path.dirname(os.path.abspath(__file__))
BIN_DIR = os.path.join(BASE_DIR, "bin")

arch_raw = platform.machine().lower()
is_arm64 = arch_raw in ("aarch64", "arm64")
if not is_arm64 and arch_raw not in ("amd64", "x86_64"):
    print(f"[Boot] 不支援的架構 {arch_raw}", file=sys.stderr)
    sys.exit(1)
go_bin_name = "cloud-reader-linux-arm64" if is_arm64 else "cloud-reader-linux-amd64"
go_bin_path = os.path.join(BASE_DIR, go_bin_name)

# Ensure ./bin is on PATH so CloudReader can find portable node
os.environ["PATH"] = BIN_DIR + os.pathsep + os.environ.get("PATH", "")
if not os.environ.get("PORT") and os.environ.get("SERVER_PORT"):
    os.environ["PORT"] = os.environ["SERVER_PORT"]


MAX_NODE_ARCHIVE_BYTES = 100 * 1024 * 1024
MAX_SHASUM_BYTES = 256 * 1024


def parse_shasum(text, filename):
    for line in text.splitlines():
        fields = line.split(maxsplit=1)
        if len(fields) == 2 and fields[1] == filename and re.fullmatch(r"[a-fA-F0-9]{64}", fields[0]):
            return fields[0].lower()
    raise ValueError("Missing or invalid SHA-256 for " + filename)


def download_and_verify(url, destination, expected, max_bytes=MAX_NODE_ARCHIVE_BYTES):
    digest = hashlib.sha256()
    size = 0
    with tempfile.TemporaryDirectory(dir=Path(destination).parent) as staging:
        partial = Path(staging) / "archive"
        with urllib.request.urlopen(url, timeout=60) as response, partial.open("wb") as out:
            while chunk := response.read(256 * 1024):
                size += len(chunk)
                if size > max_bytes:
                    raise ValueError("Node archive too large")
                digest.update(chunk)
                out.write(chunk)
        if not hmac.compare_digest(digest.hexdigest(), expected):
            raise ValueError("Node SHA-256 mismatch")
        os.replace(partial, destination)


def read_manifest(version):
    with urllib.request.urlopen(f"https://nodejs.org/dist/{version}/SHASUMS256.txt", timeout=20) as response:
        data = response.read(MAX_SHASUM_BYTES + 1)
    if len(data) > MAX_SHASUM_BYTES:
        raise ValueError("Node checksum list too large")
    return data.decode("ascii")


def latest_node22():
    manifest = read_manifest("latest-v22.x")
    versions = re.findall(r"^[a-fA-F0-9]{64} +node-(v22\.[0-9]+\.[0-9]+)-linux-x64\.tar\.gz$", manifest, re.M)
    if len(versions) != 1:
        raise ValueError("Invalid Node 22 manifest")
    return versions[0]


def version_key(version):
    if not re.fullmatch(r"v[0-9]+\.[0-9]+\.[0-9]+", version):
        raise ValueError("Invalid NODE_VERSION")
    return tuple(map(int, version[1:].split(".")))


def ensure_portable_node():
    if not (Path(BASE_DIR) / "plugin-runner" / "runner.mjs").exists():
        return
    directory = Path(BIN_DIR)
    node = directory / "node"
    marker = directory / "node.version"
    # PATH already includes BIN_DIR, so check managed installations first.
    if not node.exists() and shutil.which("node"):
        return
    try:
        version = os.environ.get("NODE_VERSION") or latest_node22()
        target = version_key(version)
        if node.is_file():
            try:
                current = marker.read_text(encoding="ascii").strip() if marker.is_file() else subprocess.check_output(
                    [str(node), "--version"], timeout=5, text=True).strip()
                if version_key(current) >= target:
                    return
            except (ValueError, OSError, subprocess.SubprocessError):
                current = "未知"
            print(f"[Boot] ⚠️ Node {current} 版本過舊或無法確認，嘗試更新至 {version}", flush=True)
        directory.mkdir(exist_ok=True)
        arch = "arm64" if is_arm64 else "x64"
        root = f"node-{version}-linux-{arch}"
        filename = root + ".tar.gz"
        base = f"https://nodejs.org/dist/{version}/"
        expected = parse_shasum(read_manifest(version), filename)
        with tempfile.TemporaryDirectory(dir=directory) as staging:
            archive = Path(staging) / filename
            binary = Path(staging) / "node"
            stamp = Path(staging) / "node.version"
            download_and_verify(base + filename, archive, expected)
            with tarfile.open(archive, "r:gz") as tf:
                member = tf.getmember(root + "/bin/node")
                if not member.isfile() or not 0 < member.size <= 256 * 1024 * 1024:
                    raise ValueError("Invalid Node executable")
                with tf.extractfile(member) as src, binary.open("wb") as out:
                    shutil.copyfileobj(src, out, length=256 * 1024)
            binary.chmod(0o755)
            stamp.write_bytes(version.encode())
            os.replace(binary, node)
            os.replace(stamp, marker)
        print(f"[Boot] Node {version} 已就緒", flush=True)
    except Exception as e:
        print(f"[Boot] ⚠️ Node 更新檢查或下載失敗 ({e})，{'保留既有 Node' if node.is_file() else '未安裝 Node'}", flush=True)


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
