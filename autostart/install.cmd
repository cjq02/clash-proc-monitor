@echo off
rem Double-click to (re)install the logon scheduled tasks. Will ask for Administrator.
rem The elevation host and the registered task action both use inbox powershell.exe
rem (5.1) on purpose: the Store pwsh cannot run elevated and its -WindowStyle Hidden
rem is unreliable (empty window at logon). See install.ps1.
powershell.exe -NoProfile -ExecutionPolicy Bypass -File "%~dp0install.ps1" -SwitchNow
pause
