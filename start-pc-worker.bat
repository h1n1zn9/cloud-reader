@echo off
chcp 65001 >nul
cd /d "%~dp0"
python scripts\pc-download-worker.py
echo.
pause
