param([switch]$Report)

$ErrorActionPreference = 'Continue'
$root  = Split-Path -Parent $MyInvocation.MyCommand.Path
$csv   = Join-Path $root 'traffic-v3.csv'
$log   = Join-Path $root 'traffic.log'
$cfg   = Join-Path $env:APPDATA 'io.github.clash-verge-rev.clash-verge-rev\profiles.yaml'
$curl  = "$env:SystemRoot\System32\curl.exe"
$ua    = 'clash-verge/v2.5.10'
$proxy = 'http://127.0.0.1:7897'
$GiB   = 1073741824

function Log($m) {
  $line = "[{0}] {1}" -f (Get-Date -Format 'yyyy-MM-dd HH:mm:ss'), $m
  Add-Content -Path $log -Value $line -Encoding utf8
}

if ($Report) {
  if (-not (Test-Path $csv)) { Write-Output "no data yet: $csv"; return }
  $rows = Import-Csv $csv
  foreach ($g in ($rows | Group-Object profile)) {
    $sorted = $g.Group | Sort-Object timestamp
    $first = $sorted | Select-Object -First 1
    $last  = $sorted | Select-Object -Last 1
    $d = [double]$last.used_gb - [double]$first.used_gb
    $t0 = [datetime]::Parse($first.timestamp); $t1 = [datetime]::Parse($last.timestamp)
    $days = [math]::Round(($t1 - $t0).TotalDays, 2)
    Write-Output ("{0,-14} rows={1,-4} {2} -> {3}  used {4:N2} -> {5:N2} GiB  (delta {6:N2} GiB / {7} d)" -f $g.Name, $g.Count, $first.timestamp, $last.timestamp, [double]$first.used_gb, [double]$last.used_gb, $d, $days)
    $sorted | Select-Object -Last 10 | ForEach-Object {
      $px = if ($_.PSObject.Properties['proxy_rx_gb'] -and $_.proxy_rx_gb) { $_.proxy_rx_gb } else { '-' }
      $pt = if ($_.PSObject.Properties['proxy_tx_gb'] -and $_.proxy_tx_gb) { $_.proxy_tx_gb } else { '-' }
      $act = if ($_.PSObject.Properties['active_profile'] -and $_.active_profile) { $_.active_profile } else { '-' }
      Write-Output ("    {0}  used={1,8} GiB  rem={2,8} GiB  nic={3,6}/{4,6} GB  proxy={5,6}/{6,6} GB  active={7}" -f $_.timestamp, $_.used_gb, $_.remaining_gb, $_.local_rx_gb, $_.local_tx_gb, $px, $pt, $act)
    }
  }
  return
}

# ---------- parse profiles.yaml ----------
$items = @()
$cur = $null
$currentUid = ''
foreach ($line in (Get-Content $cfg -ErrorAction SilentlyContinue)) {
  if ($line -match '^current:\s*(\S+)') { $currentUid = $matches[1]; continue }
  if ($line -match '^- uid:\s*(\S+)') {
    if ($cur) { $items += $cur }
    $cur = [PSCustomObject]@{ uid = $matches[1]; name = ''; url = ''; cacheUpload = 0.0; cacheDownload = 0.0 }
    continue
  }
  if (-not $cur) { continue }
  if ($line -match '^\s{2}name:\s*(.+)$') { $cur.name = $matches[1].Trim() }
  elseif ($line -match '^\s{2}url:\s*(\S+)') { $cur.url = $matches[1].Trim() }
  elseif ($line -match '^\s{4}upload:\s*(\d+)') { $cur.cacheUpload = [double]$matches[1] }
  elseif ($line -match '^\s{4}download:\s*(\d+)') { $cur.cacheDownload = [double]$matches[1] }
}
if ($cur) { $items += $cur }
$remotes = @($items | Where-Object { $_.url })

# which profile is currently active in Clash Verge
$activeName = ''
if ($currentUid) {
  $hit = @($items | Where-Object { $_.uid -eq $currentUid }) | Select-Object -First 1
  if ($hit) { $activeName = if ($hit.name) { $hit.name } else { $hit.uid } } else { $activeName = $currentUid }
}

# ---------- local adapter counters ----------
$localRx = 0.0; $localTx = 0.0
try {
  # physical NICs only: exclude TUN / Hyper-V / VPN virtual adapters to avoid double counting
  $physNames = @(Get-NetAdapter -ErrorAction Stop | Where-Object { $_.HardwareInterface } | ForEach-Object { $_.Name })
  $stats = Get-NetAdapterStatistics -ErrorAction Stop
  if ($physNames.Count -gt 0) {
    foreach ($s in $stats) {
      if ($physNames -contains $s.Name) { $localRx += [double]$s.ReceivedBytes; $localTx += [double]$s.SentBytes }
    }
  } else {
    foreach ($s in $stats) { $localRx += [double]$s.ReceivedBytes; $localTx += [double]$s.SentBytes }
  }
} catch { }

# ---------- proxy (TUN) adapter counters ----------
# traffic that goes through Clash/mihomo passes the TUN adapter, so its counters approximate
# how much this machine actually sent through the proxy.
$proxyRx = ''; $proxyTx = ''
try {
  $tun = @(Get-NetAdapter -ErrorAction Stop | Where-Object { $_.Name -eq 'Mihomo' -or ($_.InterfaceDescription -match 'Meta Tunnel|TUN') } | Select-Object -ExpandProperty Name)
  if ($tun.Count -gt 0) {
    $rx = [double]0; $tx = [double]0
    foreach ($n in $tun) {
      $st = Get-NetAdapterStatistics -Name $n -ErrorAction SilentlyContinue
      if ($st) { $rx += [double]$st.ReceivedBytes; $tx += [double]$st.SentBytes }
    }
    $proxyRx = [math]::Round($rx / $GiB, 3)
    $proxyTx = [math]::Round($tx / $GiB, 3)
  }
} catch { }

$boot = (Get-CimInstance Win32_OperatingSystem -ErrorAction SilentlyContinue).LastBootUpTime
$since = if ($boot) { ([datetime]$boot).ToString('yyyy-MM-dd HH:mm') } else { '' }

# ---------- fetch each subscription ----------
$out = @()
foreach ($p in $remotes) {
  $name = if ($p.name) { $p.name } else { $p.uid }
  $hdr = & $curl -s -o NUL -D - --max-time 30 -A $ua $p.url 2>$null
  $src = 'live'
  if (-not ($hdr -match 'subscription-userinfo')) {
    $hdr = & $curl -s -o NUL -D - --max-time 30 -A $ua --proxy $proxy $p.url 2>$null
  }
  if (-not ($hdr -match 'subscription-userinfo')) {
    $src = 'cached'
    $up = $p.cacheUpload; $down = $p.cacheDownload; $used = $up + $down; $total = 0.0; $expire = 0.0
    Log "fetch failed for '$name', using cached values"
  } else {
    $line = ($hdr | Where-Object { $_ -match 'subscription-userinfo' } | Select-Object -First 1)
    $up = 0.0; $down = 0.0; $used = 0.0; $total = 0.0; $expire = 0.0
    if ($line -match 'upload=(\d+)')   { $up = [double]$matches[1] }
    if ($line -match 'download=(\d+)') { $down = [double]$matches[1] }
    if ($line -match 'used=(\d+)')     { $used = [double]$matches[1] }
    if ($line -match 'total=(\d+)')    { $total = [double]$matches[1] }
    if ($line -match 'expire=(\d+)')   { $expire = [double]$matches[1] }
    if ($used -eq 0) { $used = $up + $down }
  }
  $expDate = ''
  if ($expire -gt 0) { $expDate = ([datetimeoffset]::FromUnixTimeSeconds([int64]$expire)).ToLocalTime().ToString('yyyy-MM-dd') }

  $out += [PSCustomObject]@{
    timestamp   = (Get-Date -Format 'yyyy-MM-dd HH:mm:ss')
    profile     = $name
    used_gb     = [math]::Round($used / $GiB, 3)
    upload_gb   = [math]::Round($up / $GiB, 3)
    download_gb = [math]::Round($down / $GiB, 3)
    total_gb    = [math]::Round($total / $GiB, 3)
    remaining_gb = if ($total -gt 0) { [math]::Round(($total - $used) / $GiB, 3) } else { '' }
    expire      = $expDate
    source      = $src
    local_rx_gb = [math]::Round($localRx / $GiB, 3)
    local_tx_gb = [math]::Round($localTx / $GiB, 3)
    local_since = $since
    proxy_rx_gb = $proxyRx
    proxy_tx_gb = $proxyTx
    active_profile = $activeName
  }
}

if ($out.Count -gt 0) {
  $new = -not (Test-Path $csv)
  if ($new) {
    $out | Export-Csv -Path $csv -NoTypeInformation -Encoding UTF8
  } else {
    $out | Export-Csv -Path $csv -NoTypeInformation -Encoding UTF8 -Append
  }
  Log ("snapshot ok: " + ($out | ForEach-Object { "$($_.profile)=$($_.used_gb)GiB/$($_.source)" }) -join ', ')
  $out | ForEach-Object { Write-Output ("{0}: used {1} GiB, remaining {2} GiB ({3})" -f $_.profile, $_.used_gb, $_.remaining_gb, $_.source) }
} else {
  Log 'no remote profiles found'
  Write-Output 'no remote profiles found'
}

