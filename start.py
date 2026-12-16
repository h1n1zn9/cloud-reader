import os
import platform
import stat
import sys

arch = platform.machine().lower()
bin_name = "cloud-reader-linux-arm64" if ("aarch64" in arch or "arm64" in arch) else "cloud-reader-linux-amd64"
bin_path = os.path.join(os.path.dirname(os.path.abspath(__file__)), bin_name)

if not os.path.exists(bin_path):
    print(f"[Start] 找不到執行檔: {bin_path} (arch={arch})", file=sys.stderr)
    sys.exit(1)

try:
    os.chmod(bin_path, os.stat(bin_path).st_mode | stat.S_IXUSR | stat.S_IXGRP | stat.S_IXOTH)
except Exception as e:
    print(f"[Start] chmod 警告: {e}")

# Replace Python process directly with the Go binary (0 MB Python RAM overhead!)
if not os.environ.get("PORT") and os.environ.get("SERVER_PORT"):
    os.environ["PORT"] = os.environ["SERVER_PORT"]
os.execv(bin_path, [bin_path])
