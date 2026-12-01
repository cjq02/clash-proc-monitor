@echo off
rem Double-click to undo install.ps1: restore the Startup-folder items and delete the tasks.
rem The elevation host must be inbox powershell.exe.
powershell.exe -NoProfile -ExecutionPolicy Bypass -File "%~dp0uninstall.ps1"
pause
