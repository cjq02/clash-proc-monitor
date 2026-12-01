# Undoes install.ps1:
#   - restores the Startup-folder items from the newest backup-* folder
#   - removes the three scheduled tasks
# Needs Administrator (relaunches itself with a UAC prompt).

param([string]$Backup)

$ErrorActionPreference = 'Stop'
$root = $PSScriptRoot
$logPath = Join-Path $root 'uninstall.log'

function Log([string]$msg) {
  $line = '{0} {1}' -f (Get-Date -Format 'yyyy-MM-dd HH:mm:ss'), $msg
  Add-Content -Path $logPath -Value $line -Encoding UTF8
  Write-Host $line
}

$isAdmin = ([Security.Principal.WindowsPrincipal][Security.Principal.WindowsIdentity]::GetCurrent()).IsInRole([Security.Principal.WindowsBuiltInRole]::Administrator)
if (-not $isAdmin) {
  Remove-Item $logPath -ErrorAction SilentlyContinue
  $psArgs = @('-NoProfile', '-ExecutionPolicy', 'Bypass', '-File', ('"{0}"' -f $PSCommandPath))
  if ($Backup) { $psArgs += @('-Backup', ('"{0}"' -f $Backup)) }
  # The Store build of pwsh cannot be elevated ("run as administrator"), so the
  # UAC bootstrap uses the inbox powershell.exe; the tasks it registers point at pwsh.
  Start-Process -FilePath 'powershell.exe' -Verb RunAs -ArgumentList $psArgs
  return
}

Set-Content -Path $logPath -Value ('=== elevated run {0} ===' -f (Get-Date -Format 'yyyy-MM-dd HH:mm:ss')) -Encoding UTF8

$startup = Join-Path $env:APPDATA 'Microsoft\Windows\Start Menu\Programs\Startup'

if (-not $Backup) {
  $Backup = Get-ChildItem $root -Directory -Filter 'backup-*' -ErrorAction SilentlyContinue |
    Sort-Object Name -Descending | Select-Object -First 1 -ExpandProperty FullName
}

if ($Backup -and (Test-Path $Backup)) {
  foreach ($f in Get-ChildItem $Backup -File) {
    Copy-Item $f.FullName -Destination (Join-Path $startup $f.Name) -Force
    Log "restored to Startup: $($f.Name)"
  }
} else {
  Log 'WARN no backup folder found; Startup items not restored'
}

foreach ($n in 'ClashVergeAutostart', 'ClashProcMonitorAutostart') {
  if (Get-ScheduledTask -TaskName $n -ErrorAction SilentlyContinue) {
    Unregister-ScheduledTask -TaskName $n -Confirm:$false
    Log "removed task: $n"
  }
}

Log 'done (running processes were left alone)'
