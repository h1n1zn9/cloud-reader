@echo off
chcp 65001 >nul
cd /d "%~dp0"

echo ==================================================
echo  CloudReader Local Archiver Mode (Home IP)
echo  - Tailscale disabled (TS_DISABLE=true)
echo  - Data folder: data_local
echo  - URL: http://127.0.0.1:3045
echo ==================================================
echo.

set TS_DISABLE=true
set TS_FUNNEL=false
set PORT=3045
set BIND_ADDR=127.0.0.1
set DATA_DIR=data_local
set CACHE_DIR=data_local\cache
set AUTO_CHECK_HOURS=0
set AUTO_BACKUP_HOURS=0
set APP_PASSWORD=
set NODE_MAX_OLD_SPACE_MB=256
set ARCHIVER_IMG_CONCURRENCY=4

start "" "http://127.0.0.1:3045"
cloud-reader.exe
pause
