# Start the clash-proc-monitor panel (127.0.0.1:18081) through its autostart task.
# Re-enables the autostart/watchdog tasks if stop-panel.ps1 disabled them.
# ASCII only: PowerShell 5.1 reads BOM-less files as ANSI.

$ErrorActionPreference = 'Stop'
$root = Split-Path -Parent $PSScriptRoot
$port = 18081

if (Get-NetTCPConnection -LocalPort $port -State Listen -ErrorAction SilentlyContinue) {
  Write-Output ("monitor already listening on 127.0.0.1:{0}" -f $port)
  exit 0
}

$taskName = $null
foreach ($candidate in @('clash-proc-monitor', 'ClashProcMonitorAutostart')) {
  if (Get-ScheduledTask -TaskName $candidate -ErrorAction SilentlyContinue) { $taskName = $candidate; break }
}
if (-not $taskName) { throw 'monitor autostart task not found' }

foreach ($n in @($taskName, 'ClashProcMonitorWatchdog')) {
  $t = Get-ScheduledTask -TaskName $n -ErrorAction SilentlyContinue
  if ($t -and $t.State -eq 'Disabled') { Enable-ScheduledTask -TaskName $n | Out-Null }
}

Start-ScheduledTask -TaskName $taskName
$deadline = (Get-Date).AddSeconds(45)
$up = $false
while ((Get-Date) -lt $deadline) {
  Start-Sleep -Milliseconds 500
  if (Get-NetTCPConnection -LocalPort $port -State Listen -ErrorAction SilentlyContinue) { $up = $true; break }
}
if (-not $up) { throw ("monitor did not listen on 127.0.0.1:{0} within 45s" -f $port) }
Write-Output ("monitor up on 127.0.0.1:{0} via {1}" -f $port, $taskName)
