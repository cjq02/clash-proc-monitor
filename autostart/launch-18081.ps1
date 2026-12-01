# Launcher for clash-proc-monitor (dashboard on 127.0.0.1:18081).
# Runs the exe in the FOREGROUND so Task Scheduler tracks it and can restart it.
# Used by the "ClashProcMonitorAutostart" scheduled task.
#
# All settings (listen address, device name, mihomo secret, MySQL DSN, sampling
# intervals) live in .env and are passed with -env-file only.
# The env file is the repo-root .env (gitignored); this script sits in autostart/,
# so the repo root is its parent. See docs/env-config.md in the repo.

$ErrorActionPreference = 'Stop'

$work    = Split-Path -Parent $PSScriptRoot
$envFile = Join-Path $work '.env'
$exe     = Join-Path $work 'clash-proc-monitor.exe'

# MySQL is reached through the SSH tunnel started by ClashProcMonitorTunnel.vbs
# (127.0.0.1:13360 -> cjq.tencent:3306), so the server's 3306 need not be public.
$tunnelPort = 13360

if (-not (Test-Path -LiteralPath $envFile)) { throw "missing env file: $envFile" }
if (-not (Test-Path -LiteralPath $exe))     { throw "missing exe: $exe" }

# A missing/truncated env file would make the exe fall back to local JSONL
# silently (data split, dashboard shows storage=jsonl). Refuse to start instead.
if (-not (Select-String -LiteralPath $envFile -Pattern '^\s*CPM_MYSQL_DSN\s*=\s*\S' -Quiet)) {
  throw "$envFile has no CPM_MYSQL_DSN, refusing to start with JSONL fallback"
}

# The monitor task fires ~20s after logon, the tunnel may still be connecting.
# Wait up to 2 minutes for 127.0.0.1:13360 before starting, otherwise the exe
# logs.Fatalf on the initial DB ping and the task restarts it in a loop.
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
$p = Start-Process -FilePath $exe -ArgumentList @('-env-file', $envFile) -WorkingDirectory $work -Wait -PassThru
exit $p.ExitCode
