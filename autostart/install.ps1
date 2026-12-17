# Installs logon-triggered scheduled tasks for:
#   1. Clash Verge            (proxy; the old Startup-folder shortcut was slow after boot)
#   2. clash-proc-monitor     (dashboard on 127.0.0.1:18081), with an extra
#                             "on workstation unlock" trigger (sleep/resume)
#   3. clash-proc-monitor watchdog: every 5 minutes, if the dashboard is down and
#                             the tunnel is up, restart it through task #2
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

# Scheduled task actions launch through wscript.exe + scripts\run-hidden.vbs so
# Task Scheduler never flashes a console window in the interactive session; the
# wrapped interpreter is always inbox powershell.exe (5.1). Decision 2026-12-08:
#   - the Microsoft Store build of pwsh is an MSIX app: it cannot run elevated
#     (ACCESS_DENIED / 0xC0070005) and its -WindowStyle Hidden is unreliable,
#     which left an empty console window at logon (2026-12-08 incident);
#   - we are not switching to the MSI build either, 5.1 is enough for the
#     launcher (wait for the tunnel, Start-Process the exe, restart loop).
# 5.1 ships with Windows, hides reliably and has no AppX activation dependency.
# The launcher scripts stay ASCII-only and 5.1-compatible.
function Resolve-ShellExe {
  return (Join-Path $env:SystemRoot 'System32\WindowsPowerShell\v1.0\powershell.exe')
}
$shellExe = Resolve-ShellExe
$wscriptExe = Join-Path $env:SystemRoot 'System32\wscript.exe'
$repoRoot = Split-Path -Parent $root
$hiddenVbs = Join-Path $repoRoot 'scripts\run-hidden.vbs'
if (-not (Test-Path -LiteralPath $hiddenVbs)) { throw ("missing hidden launcher: " + $hiddenVbs) }

function New-HiddenAction([string]$psArgs, [string]$workDir) {
  return New-ScheduledTaskAction -Execute $wscriptExe `
    -Argument ('//B //Nologo "{0}" "{1}" {2}' -f $hiddenVbs, $shellExe, $psArgs) -WorkingDirectory $workDir
}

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
  -DontStopOnIdleEnd -StartWhenAvailable -MultipleInstances IgnoreNew -RestartCount 3 -RestartInterval (New-TimeSpan -Minutes 1)
try { $settings.ExecutionTimeLimit = 'PT0S' } catch { Log "WARN could not clear ExecutionTimeLimit: $($_.Exception.Message)" }

function New-LogonTrigger([int]$delaySec) {
  $t = New-ScheduledTaskTrigger -AtLogOn -User $user
  # Delay must be ISO-8601 ("PT20S"); a TimeSpan object serialises to "00:00:20" and Task Scheduler rejects it.
  $t.Delay = 'PT{0}S' -f $delaySec
  return $t
}

# Fires when the session is unlocked (after sleep/resume or Ctrl+Alt+Del).
# Without this, a monitor that died at 12:45 stays dead until the next logon:
# the logon trigger has already fired and the 3x restart-on-failure is long gone
# (2026-12-09 incident: data gap 12:45 -> 16:36).
function New-UnlockTrigger {
  $cls = Get-CimClass -ClassName MSFT_TaskSessionStateChangeTrigger -Namespace Root/Microsoft/Windows/TaskScheduler
  $t = New-CimInstance -CimClass $cls -ClientOnly -Property @{
    Enabled     = $true
    StateChange = 8   # TASK_SESSION_UNLOCK
    UserId      = $user
  }
  return $t
}

function New-WatchdogTrigger {
  # Every 5 minutes starting a minute after registration. StartWhenAvailable
  # makes a slot missed during sleep/shutdown run as soon as possible.
  return New-ScheduledTaskTrigger -Once -At ((Get-Date).AddMinutes(1)) `
    -RepetitionInterval (New-TimeSpan -Minutes 5) `
    -RepetitionDuration (New-TimeSpan -Days 3650)
}

function Install-Task([string]$name, [string]$desc, $action, [int]$delaySec, [object[]]$extraTriggers = @()) {
  Log ("registering {0} (delay {1}s, extraTriggers {2}) ..." -f $name, $delaySec, $extraTriggers.Count)
  $triggers = @(New-LogonTrigger $delaySec) + $extraTriggers
  Register-ScheduledTask -TaskName $name -Description $desc -Trigger $triggers `
    -Action $action -Principal $principal -Settings $settings -Force | Out-Null
  $t = Get-ScheduledTask -TaskName $name
  Log ("task {0}: state={1} triggers={2} runAs={3} cmd={4}" -f $t.TaskName, $t.State, $t.Triggers.Count, $t.Principal.UserId, $t.Actions[0].Execute)
}

$psExe = $shellExe
Log "shell=$psExe"
# -LogFile: A machine had no monitor log, so the 2026-12-09 12:45 exit left no
# trace. Rotated per start into data\monitor.log(.1) + .log.out.
$mon18081 = New-HiddenAction ('-NoProfile -ExecutionPolicy Bypass -File "{0}" -LogFile "data\monitor.log"' -f (Join-Path $root 'launch-18081.ps1')) $root
$verge = New-ScheduledTaskAction -Execute 'C:\Program Files\Clash Verge\clash-verge.exe' -WorkingDirectory 'C:\Program Files\Clash Verge'
$watchdog = New-HiddenAction ('-NoProfile -ExecutionPolicy Bypass -File "{0}"' -f (Join-Path $root 'watchdog-18081.ps1')) $root

Install-Task 'ClashVergeAutostart'        'Clash Verge at logon (5s delay)'                 $verge    5
Install-Task 'ClashProcMonitorAutostart'  'clash-proc-monitor dashboard 127.0.0.1:18081'    $mon18081 20 @(New-UnlockTrigger)
Install-Task 'ClashProcMonitorWatchdog'   'restart the dashboard if it died (5 min)'        $watchdog 60 @(New-WatchdogTrigger)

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

  Log '--SwitchNow: running the watchdog once as a smoke test'
  Start-ScheduledTask -TaskName 'ClashProcMonitorWatchdog'
  Start-Sleep -Seconds 3
  Log ("watchdog state={0}" -f (Get-ScheduledTask -TaskName 'ClashProcMonitorWatchdog').State)
}

Log 'done'
