' Launcher for clash-proc-monitor (no console window).
' Copy this file next to the built exe and put a shortcut in the Startup folder.
' MIHOMO_SECRET can come from the environment or be set explicitly below.

Set sh = CreateObject("WScript.Shell")
Set env = sh.Environment("PROCESS")

' env("MIHOMO_SECRET") = "your-secret-here"   ' uncomment and fill if not in the environment
If env("MIHOMO_SECRET") = "" Then
  env("MIHOMO_SECRET") = InputBox("mihomo secret:", "clash-proc-monitor")
End If

sh.CurrentDirectory = CreateObject("Scripting.FileSystemObject").GetParentFolderName(WScript.ScriptFullName)
sh.Run "clash-proc-monitor.exe -listen 127.0.0.1:18081", 0, False
