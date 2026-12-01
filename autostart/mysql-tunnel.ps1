# MySQL SSH tunnel for clash-proc-monitor.
#
# Mirrors opencode-go-analysis/deploy/ocg-mysql-tunnel.service:
#   ssh -N ... -L 127.0.0.1:<port>:127.0.0.1:3306 <alias>
# ssh exits -> wait 5s -> reconnect. Started at logon by ClashProcMonitorTunnel.vbs
# in the Startup folder (task registration needs admin).
#
# Local port 13360: 3306 and 13306 are already taken on this machine.
# Keep this file ASCII-only: Windows PowerShell 5.1 misreads UTF-8 without BOM.
# Now launched with PowerShell 7 when available (see ClashProcMonitorTunnel.vbs).
param(
  [string]$Alias = 'cjq.tencent',
  [int]$Port = 13360,
  [string]$Remote = '127.0.0.1:3306'
)

$ErrorActionPreference = 'Continue'

$log = Join-Path $PSScriptRoot 'mysql-tunnel.log'
$ssh = Join-Path $env:WINDIR 'System32\OpenSSH\ssh.exe'
if (-not (Test-Path $ssh)) { $ssh = 'ssh.exe' }

function Log($msg) {
  try { "$(Get-Date -Format 'yyyy-MM-dd HH:mm:ss') $msg" | Add-Content -Path $log -Encoding UTF8 } catch { }
}

$sshArgs = @(
  '-N',
  '-o', 'BatchMode=yes',
  '-o', 'ExitOnForwardFailure=yes',
  '-o', 'ServerAliveInterval=30',
  '-o', 'ServerAliveCountMax=3',
  '-o', 'TCPKeepAlive=yes',
  '-o', 'ConnectTimeout=10',
  '-L', "127.0.0.1:$Port`:$Remote",
  $Alias
)

Log "tunnel starting: 127.0.0.1:$Port -> $Alias $Remote"
while ($true) {
  $start = Get-Date
  & $ssh @sshArgs 2>&1 | ForEach-Object { Log "ssh: $_" }
  $code = $LASTEXITCODE
  $up = [math]::Round(((Get-Date) - $start).TotalSeconds)
  Log "ssh exited (code=$code, up ${up}s), retrying in 5s"
  Start-Sleep -Seconds 5
}
