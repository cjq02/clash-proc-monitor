@echo off
rem Double-click to (re)install the logon scheduled tasks. Will ask for Administrator.
rem The elevation host must be inbox powershell.exe; the tasks it registers point at pwsh.
powershell.exe -NoProfile -ExecutionPolicy Bypass -File "%~dp0install.ps1" -SwitchNow
pause
