' Hidden launcher for clash-proc-monitor on CJQ-HOME (Windows user Jacquin).
' Registered as the action of scheduled task "clash-proc-monitor" via
'   wscript.exe //B //Nologo <this-file>
' WindowStyle 0 hides the cmd console; bWaitOnReturn=True keeps wscript alive
' until start-monitor.cmd exits, so the task's "restart on failure (3x)" works.
' Keep this file ASCII-only: Windows script hosts may misread UTF-8 without BOM.
Set sh = CreateObject("WScript.Shell")
cmd = "cmd /c ""D:\me\docs\clash-proc-monitor\start-monitor.cmd"""
code = sh.Run(cmd, 0, True)
WScript.Quit code
