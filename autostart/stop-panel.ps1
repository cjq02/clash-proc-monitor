# Stop the clash-proc-monitor panel (127.0.0.1:18081) and disable its autostart/watchdog tasks
# until start-panel.ps1 enables them again.
# ASCII only: PowerShell 5.1 reads BOM-less files as ANSI.

$ErrorActionPreference = 'Continue'
$port = 18081

foreach ($n in @('clash-proc-monitor', 'ClashProcMonitorAutostart', 'ClashProcMonitorWatchdog')) {
  $t = Get-ScheduledTask -TaskName $n -ErrorAction SilentlyContinue
  if (-not $t) { continue }
  if ($t.State -eq 'Running') { Stop-ScheduledTask -TaskName $n -ErrorAction SilentlyContinue }
  if ($t.State -ne 'Disabled') {
    Disable-ScheduledTask -TaskName $n -ErrorAction SilentlyContinue | Out-Null
    Write-Output ("disabled task {0}" -f $n)
  }
}

Get-Process -Name 'clash-proc-monitor' -ErrorAction SilentlyContinue | ForEach-Object {
  Stop-Process -Id $_.Id -Force -ErrorAction SilentlyContinue
  Write-Output ("stopped clash-proc-monitor pid={0}" -f $_.Id)
}

$deadline = (Get-Date).AddSeconds(10)
while ((Get-Date) -lt $deadline) {
  if (-not (Get-NetTCPConnection -LocalPort $port -State Listen -ErrorAction SilentlyContinue)) {
    Write-Output ("monitor stopped (port {0} closed)" -f $port)
    exit 0
  }
  Start-Sleep -Milliseconds 500
}
throw ("monitor port {0} is still listening after stop" -f $port)
