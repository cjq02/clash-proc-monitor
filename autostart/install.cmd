@echo off
rem Double-click to (re)install the logon scheduled tasks. Will ask for Administrator.
rem The elevation host is inbox powershell.exe; install.ps1 then points the task at
rem the MSI build of PowerShell 7 when present (C:\Program Files\PowerShell\7),
rem otherwise inbox 5.1. The Microsoft Store pwsh is never used (see install.ps1).
powershell.exe -NoProfile -ExecutionPolicy Bypass -File "%~dp0install.ps1" -SwitchNow
pause
