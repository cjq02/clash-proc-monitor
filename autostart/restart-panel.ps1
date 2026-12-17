# Rebuild and restart clash-proc-monitor on 127.0.0.1:18081.
# ASCII only: PowerShell 5.1 reads BOM-less files as ANSI.
#
#   powershell -NoProfile -ExecutionPolicy Bypass -File autostart\restart-panel.ps1
#   ... -NoBuild

param([switch]$NoBuild)

$ErrorActionPreference = 'Stop'
$root = Split-Path -Parent $PSScriptRoot
Set-Location $root
$exe = Join-Path $root 'clash-proc-monitor.exe'
$port = 18081

$taskName = 'clash-proc-monitor'
$task = Get-ScheduledTask -TaskName $taskName -ErrorAction SilentlyContinue
if (-not $task) {
  $taskName = 'ClashProcMonitorAutostart'
  $task = Get-ScheduledTask -TaskName $taskName -ErrorAction SilentlyContinue
}
if (-not $task) { throw 'scheduled task clash-proc-monitor / ClashProcMonitorAutostart not found' }

if ($task.State -eq 'Running') {
  Stop-ScheduledTask -TaskName $taskName -ErrorAction SilentlyContinue
}
Get-Process -Name 'clash-proc-monitor' -ErrorAction SilentlyContinue | ForEach-Object {
  Write-Output ("stopping old monitor pid={0}" -f $_.Id)
  Stop-Process -Id $_.Id -Force -ErrorAction SilentlyContinue
}
$deadline = (Get-Date).AddSeconds(15)
while ((Get-Date) -lt $deadline) {
  if (-not (Get-NetTCPConnection -LocalPort $port -State Listen -ErrorAction SilentlyContinue)) { break }
  Start-Sleep -Milliseconds 500
}

if (-not $NoBuild) {
  $go = $null
  $cmd = Get-Command go.exe -ErrorAction SilentlyContinue
  if ($cmd) { $go = $cmd.Source }
  if (-not $go) {
    $cand = Join-Path $env:LOCALAPPDATA 'Programs\go\bin\go.exe'
    if (Test-Path -LiteralPath $cand) { $go = $cand }
  }
  if (-not $go) { throw 'go.exe not found' }
  $env:Path = (Split-Path -Parent $go) + ';' + $env:Path
  $env:GOPROXY = 'https://goproxy.cn,direct'
  Write-Output 'building: go build -trimpath -ldflags "-H=windowsgui"'
  & $go build -trimpath -ldflags '-H=windowsgui' -o clash-proc-monitor.exe .
  if ($LASTEXITCODE -ne 0) { throw ("go build failed with exit code {0}" -f $LASTEXITCODE) }
}

Start-ScheduledTask -TaskName $taskName
$deadline = (Get-Date).AddSeconds(30)
$up = $false
while ((Get-Date) -lt $deadline) {
  Start-Sleep -Seconds 1
  $up = [bool](Get-NetTCPConnection -LocalPort $port -State Listen -ErrorAction SilentlyContinue)
  if ($up) { break }
}
if (-not $up) { throw ("monitor did not listen on 127.0.0.1:{0} within 30s" -f $port) }

$status = $null
try {
  $r = Invoke-WebRequest -Uri ("http://127.0.0.1:{0}/api/health" -f $port) -UseBasicParsing -TimeoutSec 5
  $status = $r.StatusCode
} catch { }
if ($status) {
  Write-Output ("monitor up on 127.0.0.1:{0} via {1} (HTTP {2})" -f $port, $taskName, $status)
} else {
  Write-Output ("monitor listening on 127.0.0.1:{0} via {1}" -f $port, $taskName)
}
