# Watchdog for clash-proc-monitor (dashboard on 127.0.0.1:18081).
# Runs every 5 minutes from the "ClashProcMonitorWatchdog" scheduled task.
# Rules:
#   health OK                          -> do nothing (exit 0)
#   tunnel down, loop alive            -> wait for the next run
#   tunnel down, loop missing          -> start mysql-tunnel.ps1 hidden (5.1)
#   tunnel up, monitor down            -> restart it through the autostart task
#                                        (keeps Task Scheduler restart tracking)
# ASCII-only: Windows PowerShell 5.1 reads UTF-8 without BOM as ANSI.
$ErrorActionPreference = 'Continue'

$root    = Split-Path -Parent $PSScriptRoot
$envFile = Join-Path $root '.env'
$log     = Join-Path $PSScriptRoot 'watchdog.log'
$ps51    = Join-Path $env:SystemRoot 'System32\WindowsPowerShell\v1.0\powershell.exe'

function L($m) {
  try {
    if ((Test-Path $log) -and (Get-Item $log).Length -gt 1MB) { Move-Item $log "$log.1" -Force }
    "$(Get-Date -Format 'yyyy-MM-dd HH:mm:ss') $m" | Add-Content -Path $log -Encoding UTF8
  } catch { }
}

function Test-Port([int]$p) {
  try {
    $c = New-Object Net.Sockets.TcpClient
    $c.Connect('127.0.0.1', $p)
    $c.Close()
    return $true
  } catch { return $false }
}

function Test-Health {
  try {
    $r = Invoke-RestMethod 'http://127.0.0.1:18081/api/health' -TimeoutSec 3
    return [bool]$r.ok
  } catch { return $false }
}

# Tunnel local port comes from the DSN in .env (A=13360, B=3306).
$port = 3306
$m = Select-String -LiteralPath $envFile -Pattern '^\s*CPM_MYSQL_DSN\s*=\s*(.+)$' -ErrorAction SilentlyContinue
if ($m -and ($m.Matches[0].Groups[1].Value -match 'tcp\([^()]*:(\d+)\)')) { $port = [int]$Matches[1] }

if (Test-Health) { exit 0 }

# Task name differs per host: CJQ-LAPTOP uses ClashProcMonitorAutostart,
# CJQ-HOME uses clash-proc-monitor. Pick whichever exists.
$taskName = $null
foreach ($candidate in @('ClashProcMonitorAutostart', 'clash-proc-monitor')) {
  if (Get-ScheduledTask -TaskName $candidate -ErrorAction SilentlyContinue) { $taskName = $candidate; break }
}
if (-not $taskName) {
  L 'autostart task not found (ClashProcMonitorAutostart / clash-proc-monitor)'
  exit 0
}
$homeTask = ($taskName -eq 'clash-proc-monitor')

$tunnelUp = Test-Port $port
L "unhealthy: health=false tunnel=$port($tunnelUp)"

if (-not $tunnelUp) {
  if ($homeTask) {
    # CJQ-HOME: port 3306 belongs to opencode-go-analysis ssh-tunnels task,
    # not the laptop's mysql-tunnel.ps1 loop; do not start a duplicate tunnel.
    L 'tunnel loop is managed by ssh-tunnels on this host, retry next run'
    exit 0
  }
  $loops = Get-CimInstance Win32_Process -Filter "Name='powershell.exe'" -ErrorAction SilentlyContinue |
    Where-Object { $_.CommandLine -and $_.CommandLine -match 'mysql-tunnel\.ps1' }
  if (-not $loops) {
    L 'tunnel loop missing, starting mysql-tunnel.ps1 hidden'
    $wscript = Join-Path $env:SystemRoot 'System32\wscript.exe'
    $vbs = Join-Path (Split-Path -Parent $PSScriptRoot) 'scripts\run-hidden.vbs'
    Start-Process -FilePath $wscript -WindowStyle Hidden -ArgumentList @(
      '//B', '//Nologo', $vbs, $ps51,
      '-NoProfile', '-ExecutionPolicy', 'Bypass', '-File',
      (Join-Path (Split-Path -Parent $PSScriptRoot) 'autostart\mysql-tunnel.ps1')
    )
  } else {
    L 'tunnel loop alive but port not listening, retry next run'
  }
  exit 0
}

# Do not fight with a launcher that is still starting the exe.
$task = Get-ScheduledTask -TaskName $taskName -ErrorAction SilentlyContinue
if ($task -and $task.State -eq 'Running') {
  $info = Get-ScheduledTaskInfo -TaskName $taskName -ErrorAction SilentlyContinue
  if ($info -and $info.LastRunTime -and ((Get-Date) - $info.LastRunTime).TotalSeconds -lt 90) {
    L 'autostart task still starting (<90s), retry next run'
    exit 0
  }
}

L ('restarting monitor through ' + $taskName)
Stop-ScheduledTask -TaskName $taskName -ErrorAction SilentlyContinue
Start-Sleep -Seconds 1
Get-Process clash-proc-monitor -ErrorAction SilentlyContinue | Stop-Process -Force
Start-Sleep -Milliseconds 500
Start-ScheduledTask -TaskName $taskName
Start-Sleep -Seconds 8
L ('restart sent, health=' + (Test-Health))
