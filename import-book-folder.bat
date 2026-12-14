@echo off
chcp 65001 >nul
cd /d "%~dp0"
python scripts\import-books.py
echo.
pause
