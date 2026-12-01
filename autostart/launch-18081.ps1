# Launcher for clash-proc-monitor (dashboard on 127.0.0.1:18081).
# Runs the exe in the FOREGROUND so Task Scheduler tracks it and can restart it.
# Used by the "ClashProcMonitorAutostart" task (CJQ-LAPTOP) and the
# "clash-proc-monitor" task (CJQ-HOME); both point at this one script.
#
# All settings (listen address, device name, mihomo secret, MySQL DSN, sampling
# intervals) live in .env and are passed with -env-file only.
# The env file is the repo-root .env (gitignored); this script sits in autostart/,
# so the repo root is its parent. See docs/env-config.md in the repo.
#
# -LogFile <path>   capture the monitor's output (relative to the repo root).
#                   Left empty on CJQ-LAPTOP (no log file); CJQ-HOME passes
#                   "data\monitor.log" (stderr, rotated to *.1 per start) with
#                   stdout going to "*.log.out".

param(
  [string]$LogFile = ''
)

$ErrorActionPreference = 'Stop'

$work    = Split-Path -Parent $PSScriptRoot
$envFile = Join-Path $work '.env'
$exe     = Join-Path $work 'clash-proc-monitor.exe'

if (-not (Test-Path -LiteralPath $envFile)) { throw "missing env file: $envFile" }
if (-not (Test-Path -LiteralPath $exe))     { throw "missing exe: $exe" }

# A missing/truncated env file would make the exe fall back to local JSONL
# silently (data split, dashboard shows storage=jsonl). Refuse to start instead.
$dsnMatch = Select-String -LiteralPath $envFile -Pattern '^\s*CPM_MYSQL_DSN\s*=\s*(.+)$'
if (-not $dsnMatch) {
  throw "$envFile has no CPM_MYSQL_DSN, refusing to start with JSONL fallback"
}

# MySQL is reached through the machine's SSH tunnel (CJQ-LAPTOP: 13360,
# CJQ-HOME: 3306 -> both to cjq.tencent:3306), so the server's 3306 need not be
# public. Take the local port straight from the DSN instead of hardcoding it.
$dsn = $dsnMatch.Matches[0].Groups[1].Value.Trim()
if ($dsn -match 'tcp\([^()]*:(\d+)\)') { $tunnelPort = [int]$Matches[1] } else { $tunnelPort = 3306 }

# The monitor task fires shortly after logon, the tunnel may still be connecting.
# Wait up to 2 minutes for the local tunnel port before starting, otherwise the
# exe logs.Fatalf on the initial DB ping and the task restarts it in a loop.
$deadline = (Get-Date).AddSeconds(120)
$ready = $false
while ((Get-Date) -lt $deadline) {
  $c = [System.Net.Sockets.TcpClient]::new()
  try {
    if ($c.ConnectAsync('127.0.0.1', $tunnelPort).Wait(500) -and $c.Connected) { $c.Close(); $ready = $true; break }
  } catch { }
  $c.Dispose()
  Start-Sleep -Seconds 2
}
if (-not $ready) { throw "tunnel 127.0.0.1:$tunnelPort not listening after 120s" }

Set-Location $work
# GUI-subsystem exe: PowerShell does not wait for it when called directly.
# Start-Process -Wait keeps this script (and the scheduled task) alive until
# the monitor exits, so the task's restart-on-failure still works.
# With -LogFile, stderr goes to that file (the Go log package writes there) and
# stdout to "<file>.out"; both are live but truncate per start, so the previous
# run is rotated to "*.1". No cmd.exe is involved: its redirection needs nested
# quoting that Start-Process mangles, and a hidden cmd window is not worth it.
if ($LogFile) {
  $logPath = if ([IO.Path]::IsPathRooted($LogFile)) { $LogFile } else { Join-Path $work $LogFile }
  $outPath = "$logPath.out"
  $logDir = Split-Path -Parent $logPath
  if ($logDir) { New-Item -ItemType Directory -Path $logDir -Force | Out-Null }
  foreach ($f in @($logPath, $outPath)) {
    if (Test-Path -LiteralPath $f) { Move-Item -LiteralPath $f -Destination "$f.1" -Force }
  }
  $p = Start-Process -FilePath $exe -ArgumentList @('-env-file', $envFile) -WorkingDirectory $work -Wait -PassThru `
    -RedirectStandardOutput $outPath -RedirectStandardError $logPath
} else {
  $p = Start-Process -FilePath $exe -ArgumentList @('-env-file', $envFile) -WorkingDirectory $work -Wait -PassThru
}
exit $p.ExitCode
