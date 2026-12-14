@echo off
chcp 65001 >nul
cd /d "%~dp0"
python scripts\crawl-linovelib-top100.py --interactive --max-books 100
echo.
pause
