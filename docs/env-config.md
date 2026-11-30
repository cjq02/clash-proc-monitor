# 配置迁移到 .env（两台机器）

2026-11-30 起 `clash-proc-monitor` 支持 `.env` / `CPM_*` 环境变量，两台机器的启动脚本统一改成
**只传 `-env-file <绝对路径>`**，不再在脚本里读密码 txt、拼 `-mysql-dsn`。

优先级：**命令行参数 > 环境变量 / `.env` > 内置默认值**。变量名 = `CPM_` + 参数名大写、`-` 换成 `_`
（`-mysql-dsn` → `CPM_MYSQL_DSN`）；`-secret` 额外认老名字 `MIHOMO_SECRET`。

## 共用约定

| 项 | 值 |
|---|---|
| 配置文件 | `D:\me\docs\clash-proc-monitor\clash-monitor.env`（**仓库外**，含明文密码） |
| 模板 | 仓库里的 `.env.example` |
| 备份 | 复制一份 `clash-monitor.env.bak-<日期>` 放同目录；别进 git / 网盘 |
| 路径 | 值按字面量读，**没有 `%APPDATA%` / `$HOME` 展开**，一律写绝对路径 |
| 禁用 | `-env-file ""` |

改了 `.env` 必须重启服务才生效（没有热加载）：A 机重启任务，B 机重启任务（见 AGENTS.md）。

## B 机（CJQ-HOME）— 已完成 2026-11-30

- `clash-monitor.env`：`CPM_DEVICE=CJQ-HOME`、`MIHOMO_SECRET=set-your-secret`、`CPM_MYSQL_DSN=...tcp(127.0.0.1:3306)...`
- `D:\me\docs\clash-proc-monitor\start-monitor.cmd`：

```bat
@echo off
setlocal
set "ENV_FILE=D:\me\docs\clash-proc-monitor\clash-monitor.env"
cd /d "D:\Me\Git\clash-proc-monitor"
if not exist "%ENV_FILE%" (
  echo [start-monitor] %ENV_FILE% not found, refuse to start with default jsonl storage >> "D:\Me\Git\clash-proc-monitor\data\monitor.log" 2>&1
  exit /b 1
)
"D:\Me\Git\clash-proc-monitor\clash-proc-monitor.exe" -env-file "%ENV_FILE%" ^
  >> "D:\Me\Git\clash-proc-monitor\data\monitor.log" 2>&1
```

> `if not exist` 那句别删：`.env` 丢了的话程序会退回 JSONL 本地模式，**不报错**，面板只会看到
> `storage: jsonl`，历史数据全不见。宁可让任务失败重试。

## A 机（CJQ-LAPTOP）— 待做，在 A 机上执行

前提：A 机已经 `git pull` 到含 `.env` 支持的提交（`feat: 支持 .env / CPM_* 环境变量配置`）。

### 1. 生成 `.env`

```powershell
$docs = 'D:\me\docs\clash-proc-monitor'
$pass = (Get-Content "$docs\mysql_app_secret.txt" -Raw).Trim()
$sec  = (Get-Content "$docs\mihomo_secret.txt" -Raw).Trim()      # 64 位
$sub  = "$env:APPDATA\io.github.clash-verge-rev.clash-verge-rev\profiles.yaml"
if (-not (Test-Path $sub)) { throw "profiles.yaml not found: $sub" }
Copy-Item "$docs\clash-monitor.env" "$docs\clash-monitor.env.bak-$(Get-Date -f yyyyMMdd-HHmmss)" -ErrorAction SilentlyContinue

$lines = @(
  '# clash-proc-monitor 本机配置（A: CJQ-LAPTOP）',
  '# 含明文密码，别提交 / 别外传。优先级：命令行 > 本文件 > 默认值。',
  '',
  'CPM_LISTEN=127.0.0.1:18081',
  'CPM_MIHOMO=http://127.0.0.1:9097',
  "MIHOMO_SECRET=$sec",
  'CPM_DEVICE=CJQ-LAPTOP',
  "CPM_SUB_FILE=$sub",
  '',
  'CPM_INTERVAL=100ms',
  'CPM_FLUSH=15s',
  'CPM_RETAIN=48h',
  '',
  '# A 机的 MySQL 走 Startup 拉起的 SSH 隧道：127.0.0.1:13360 -> cjq.tencent:3306',
  "CPM_MYSQL_DSN=clash:$pass@tcp(127.0.0.1:13360)/clash_traffic?parseTime=true&charset=utf8mb4&timeout=5s"
)
[IO.File]::WriteAllText("$docs\clash-monitor.env", (($lines -join "`n") + "`n"), (New-Object Text.UTF8Encoding($false)))
(Get-Content "$docs\clash-monitor.env" -Raw) -replace 'clash:[^@]+@', 'clash:***@'
```

> 四项**必须和 B 机不同**：`CPM_DEVICE`、`MIHOMO_SECRET`、`CPM_MYSQL_DSN` 的端口（A 是 `13360`）、
> `CPM_SUB_FILE` 的用户目录（A 是 `Lenovo`）。

### 2. 改 `launch-18081.ps1`

先备份原脚本，再整体替换成（ASCII-only 注释，PS 5.1 / 7 都能读）：

```powershell
# clash-proc-monitor autostart (A: CJQ-LAPTOP).
# All settings live in D:\me\docs\clash-proc-monitor\clash-monitor.env and are
# passed with -env-file. This script only waits for the MySQL tunnel and starts
# the exe, because the task fires 20s after logon and the tunnel is started by
# Startup (ClashProcMonitorTunnel.vbs).

$ErrorActionPreference = 'Stop'
$envFile = 'D:\me\docs\clash-proc-monitor\clash-monitor.env'
$exe     = 'D:\Me\Git\clash-proc-monitor\clash-proc-monitor.exe'
$port    = 13360            # local end of the MySQL SSH tunnel
$deadline = (Get-Date).AddSeconds(120)

if (-not (Test-Path -LiteralPath $envFile)) { throw "missing $envFile" }
if (-not (Test-Path -LiteralPath $exe))     { throw "missing $exe" }

$ready = $false
while ((Get-Date) -lt $deadline) {
    $client = New-Object System.Net.Sockets.TcpClient
    try { $client.Connect('127.0.0.1', $port); $ready = $true }
    catch { Start-Sleep -Seconds 2 }
    finally { $client.Dispose() }
    if ($ready) { break }
}
if (-not $ready) { throw "tunnel 127.0.0.1:$port not listening after 120s" }

$p = Start-Process -FilePath $exe -ArgumentList @('-env-file', $envFile) -WindowStyle Hidden -PassThru
Start-Sleep -Seconds 5
if ($p.HasExited) { throw "clash-proc-monitor exited immediately (code $($p.ExitCode)); check $envFile" }
```

### 3. 重启并验证

```powershell
Stop-ScheduledTask ClashProcMonitorAutostart
Get-Process clash-proc-monitor -ErrorAction SilentlyContinue | Stop-Process -Force
Start-ScheduledTask ClashProcMonitorAutostart
Start-Sleep -Seconds 15
curl.exe 127.0.0.1:18081/api/health
```

期望：`"device":"CJQ-LAPTOP"`、`"storage":"mysql"`、`"sub":"trojanflare"`（订阅名以当下 `current` 为准）。
三个值都对得上，才说明 `.env` 真的被读到了（A 机没有日志文件，health 是唯一入口）。

任务没起来 / health 不通时，手动跑一遍看异常（脚本的 `throw` 在隐藏窗口里看不到）：

```powershell
pwsh -NoProfile -ExecutionPolicy Bypass -File "D:\me\docs\clash-proc-monitor\autostart\launch-18081.ps1"
curl.exe 127.0.0.1:18081/api/health
```

### 4. 回滚

```powershell
Copy-Item 'D:\me\docs\clash-proc-monitor\autostart\launch-18081.ps1.bak-<时间>' `
          'D:\me\docs\clash-proc-monitor\autostart\launch-18081.ps1' -Force
Stop-ScheduledTask ClashProcMonitorAutostart; Start-ScheduledTask ClashProcMonitorAutostart
```

`clash-monitor.env` 留着不影响旧脚本（旧脚本显式传参，flag 优先），确认稳定后再删。

## 不推荐的做法

- **别把一台的 `.env` 直接拷到另一台**：`device` / `secret` / DSN 端口 / `sub-file` 路径四项一定不同，
  设备名重了面板会把两台合成一台，事后要 `UPDATE traffic_minute SET device=...` 回填。
- 别把 `.env` 放进仓库提交（B 机模板在 `.gitignore`；A 机的文件本来就在仓库外）。
- 别用 `%APPDATA%` 写路径，程序不做展开。
