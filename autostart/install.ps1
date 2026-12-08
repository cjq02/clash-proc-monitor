# Installs logon-triggered scheduled tasks for:
#   1. Clash Verge            (proxy; the old Startup-folder shortcut was slow after boot)
#   2. clash-proc-monitor     (dashboard on 127.0.0.1:18081)
# and removes the matching items from the Startup folder (backed up first).
#
# (The third-party traffic-monitor on 127.0.0.1:18888 was retired on 2026-11-30;
#  its task/exe no longer exist, don't re-add them here.)
#
# Needs Administrator: the script relaunches itself with a UAC prompt.
#   -SwitchNow  : also stop the two monitors and start them through the new tasks,
#                 so the setup is verified immediately instead of after the next reboot.
#
# Re-run any time; it is idempotent. Undo with uninstall.ps1.

param([switch]$SwitchNow)

$ErrorActionPreference = 'Stop'
$root = $PSScriptRoot
$logPath = Join-Path $root 'install.log'

# Prefer the MSI build of PowerShell 7 (C:\Program Files\PowerShell\7\pwsh.exe):
# a normal console app, so -WindowStyle Hidden works and it can run elevated.
# Fall back to the inbox powershell.exe (5.1) when the MSI build is missing.
# NEVER use the Microsoft Store build (the WindowsApps alias): it cannot run
# elevated (ACCESS_DENIED) and its -WindowStyle Hidden is unreliable, which
# leaves an empty console window at logon (2026-12-08 incident).
# The launcher scripts stay ASCII-only and 5.1-compatible either way.
function Resolve-ShellExe {
  $msi = Join-Path $env:ProgramFiles 'PowerShell\7\pwsh.exe'
  if (Test-Path -LiteralPath $msi) { return $msi }
  return (Join-Path $env:SystemRoot 'System32\WindowsPowerShell\v1.0\powershell.exe')
}
$shellExe = Resolve-ShellExe

function Log([string]$msg) {
  $line = '{0} {1}' -f (Get-Date -Format 'yyyy-MM-dd HH:mm:ss'), $msg
  Add-Content -Path $logPath -Value $line -Encoding UTF8
  Write-Host $line
}

function Test-Port([int]$port) {
  try {
    $c = New-Object Net.Sockets.TcpClient
    $c.Connect('127.0.0.1', $port)
    $c.Close()
    return $true
  } catch { return $false }
}

$isAdmin = ([Security.Principal.WindowsPrincipal][Security.Principal.WindowsIdentity]::GetCurrent()).IsInRole([Security.Principal.WindowsBuiltInRole]::Administrator)
if (-not $isAdmin) {
  Remove-Item $logPath -ErrorAction SilentlyContinue
  $psArgs = @('-NoProfile', '-ExecutionPolicy', 'Bypass', '-File', ('"{0}"' -f $PSCommandPath))
  if ($SwitchNow) { $psArgs += '-SwitchNow' }
  # The Store build of pwsh cannot be elevated ("run as administrator"), so the
  # UAC bootstrap uses the inbox powershell.exe; the tasks it registers point at pwsh.
  Start-Process -FilePath 'powershell.exe' -Verb RunAs -ArgumentList $psArgs
  return
}

Set-Content -Path $logPath -Value ('=== elevated run {0} ===' -f (Get-Date -Format 'yyyy-MM-dd HH:mm:ss')) -Encoding UTF8
trap {
  Log ('ERROR: ' + $_.Exception.Message)
  Log ('AT: ' + ($_.ScriptStackTrace -replace "`r?`n", ' | '))
  exit 1
}

$startup = Join-Path $env:APPDATA 'Microsoft\Windows\Start Menu\Programs\Startup'
$user = '{0}\{1}' -f $env:USERDOMAIN, $env:USERNAME
Log "user=$user startup=$startup"

# ---- task plumbing ---------------------------------------------------------

$principal = New-ScheduledTaskPrincipal -UserId $user -LogonType Interactive -RunLevel Limited
$settings = New-ScheduledTaskSettingsSet -AllowStartIfOnBatteries -DontStopIfGoingOnBatteries `
  -DontStopOnIdleEnd -MultipleInstances IgnoreNew -RestartCount 3 -RestartInterval (New-TimeSpan -Minutes 1)
try { $settings.ExecutionTimeLimit = 'PT0S' } catch { Log "WARN could not clear ExecutionTimeLimit: $($_.Exception.Message)" }

function New-LogonTrigger([int]$delaySec) {
  $t = New-ScheduledTaskTrigger -AtLogOn -User $user
  # Delay must be ISO-8601 ("PT20S"); a TimeSpan object serialises to "00:00:20" and Task Scheduler rejects it.
  $t.Delay = 'PT{0}S' -f $delaySec
  return $t
}

function Install-Task([string]$name, [string]$desc, $action, [int]$delaySec) {
  Log ("registering {0} (delay {1}s) ..." -f $name, $delaySec)
  Register-ScheduledTask -TaskName $name -Description $desc -Trigger (New-LogonTrigger $delaySec) `
    -Action $action -Principal $principal -Settings $settings -Force | Out-Null
  $t = Get-ScheduledTask -TaskName $name
  Log ("task {0}: state={1} delay={2} runAs={3} cmd={4}" -f $t.TaskName, $t.State, $t.Triggers[0].Delay, $t.Principal.UserId, $t.Actions[0].Execute)
}

$psExe = $shellExe
Log "shell=$psExe"
$mon18081 = New-ScheduledTaskAction -Execute $psExe `
  -Argument ('-NoProfile -ExecutionPolicy Bypass -WindowStyle Hidden -File "{0}"' -f (Join-Path $root 'launch-18081.ps1')) -WorkingDirectory $root
$verge = New-ScheduledTaskAction -Execute 'C:\Program Files\Clash Verge\clash-verge.exe' -WorkingDirectory 'C:\Program Files\Clash Verge'

Install-Task 'ClashVergeAutostart'        'Clash Verge at logon (5s delay)'                 $verge    5
Install-Task 'ClashProcMonitorAutostart'  'clash-proc-monitor dashboard 127.0.0.1:18081'    $mon18081 20

# ---- retire the old Startup-folder launchers --------------------------------

$backup = Join-Path $root ('backup-' + (Get-Date -Format 'yyyyMMdd-HHmmss'))
New-Item -ItemType Directory -Path $backup -Force | Out-Null
foreach ($item in @('Clash Verge.lnk', 'ClashProcMonitor.vbs', 'ClashTrafficMonitor.vbs')) {
  $src = Join-Path $startup $item
  if (Test-Path $src) {
    Copy-Item $src -Destination $backup
    Remove-Item $src -Force
    Log "moved out of Startup: $item"
  } else {
    Log "not present in Startup (ok): $item"
  }
}
Log "backup: $backup"

# ---- optional immediate verification ---------------------------------------

if ($SwitchNow) {
  Log '--SwitchNow: restarting the monitor through the new task'
  foreach ($n in 'clash-proc-monitor') {
    Get-Process $n -ErrorAction SilentlyContinue | Stop-Process -Force
  }
  Start-Sleep -Seconds 2
  Start-ScheduledTask -TaskName 'ClashProcMonitorAutostart'
  Start-Sleep -Seconds 15

  $ok18081 = Test-Port 18081
  Log "after task start: 18081=$ok18081"

  if (-not $ok18081) {
    Log 'fallback: starting launch-18081.ps1 directly'
    Start-Process $psExe -ArgumentList @('-NoProfile', '-ExecutionPolicy', 'Bypass', '-WindowStyle', 'Hidden', '-File', (Join-Path $root 'launch-18081.ps1')) -WindowStyle Hidden
    Start-Sleep -Seconds 10
    Log "after fallback: 18081=$(Test-Port 18081)"
  }
  $i = Get-ScheduledTaskInfo -TaskName 'ClashProcMonitorAutostart'
  Log ("ClashProcMonitorAutostart: lastResult={0} lastRun={1}" -f $i.LastTaskResult, $i.LastRunTime)
}

Log 'done'
