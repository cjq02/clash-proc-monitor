@echo off
chcp 65001 >nul
setlocal
where pwsh.exe >nul 2>nul && (set "PS=pwsh.exe") || (set "PS=powershell.exe")
"%PS%" -NoProfile -ExecutionPolicy Bypass -File "D:\me\git\clash-proc-monitor\traffic\clash-traffic.ps1" -Report
echo.
pause
