# 配置迁移到 .env（两台机器）

2026-11-30 起 `clash-proc-monitor` 支持 `.env` / `CPM_*` 环境变量，两台机器的启动脚本统一改成
**只传 `-env-file <绝对路径>`**，不再在脚本里读密码 txt、拼 `-mysql-dsn`（B 机 11-30、A 机 12-01 完成）。

优先级：**命令行参数 > 环境变量 / `.env` > 内置默认值**。变量名 = `CPM_` + 参数名大写、`-` 换成 `_`
（`-mysql-dsn` → `CPM_MYSQL_DSN`）；`-secret` 额外认老名字 `MIHOMO_SECRET`。

## 共用约定

| 项 | 值 |
|---|---|
| 配置文件 | `D:\me\docs\clash-proc-monitor\.env`（**仓库外**，含明文密码） |
| 模板 | 仓库里的 `.env.example` |
| 备份 | 复制一份 `.env.bak-<日期>` 放同目录；别进 git / 网盘 |
| 路径 | 值按字面量读，**没有 `%APPDATA%` / `$HOME` 展开**，一律写绝对路径 |
| 禁用 | `-env-file ""` |

改了 `.env` 必须重启服务才生效（没有热加载）：A 机重启任务，B 机重启任务（见 AGENTS.md）。

## B 机（CJQ-HOME）— 已完成 2026-11-30

- `clash-monitor.env`（**文件名待统一成 `.env`**，见本节末）：`CPM_DEVICE=CJQ-HOME`、`MIHOMO_SECRET=set-your-secret`、`CPM_MYSQL_DSN=...tcp(127.0.0.1:3306)...`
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

> **文件名**：2026-12-01 起统一叫 `.env`（A 机已改）。B 机的文件目前还是 `clash-monitor.env`，
> `start-monitor.cmd` 也指向它；下次登录 B 时把文件改名，**同时**改上面那句 `ENV_FILE`，
> 只改一处会启动失败（守卫直接 exit 1）。

## A 机（CJQ-LAPTOP）— 已完成 2026-12-01

- `D:\me\docs\clash-proc-monitor\.env`（仓库外，778 B）：
  `CPM_LISTEN=127.0.0.1:18081`、`CPM_MIHOMO=http://127.0.0.1:9097`、`MIHOMO_SECRET=<64 位>`、
  `CPM_DEVICE=CJQ-LAPTOP`、`CPM_SUB_FILE=C:\Users\Lenovo\AppData\Roaming\...\profiles.yaml`、
  `CPM_INTERVAL=100ms`、`CPM_FLUSH=15s`、`CPM_RETAIN=48h`、`CPM_RESET_TZ=local`、
  `CPM_MYSQL_DSN=...tcp(127.0.0.1:13360)...`。`CPM_QUOTA` 留成注释（没配额）。
- 生成命令（重装时照抄；会先把已有的 `.env` 备份成 `.env.bak-<时间>`）：

```powershell
$docs = 'D:\me\docs\clash-proc-monitor'
$pass = (Get-Content "$docs\mysql_app_secret.txt" -Raw).Trim()
$sec  = (Get-Content "$docs\mihomo_secret.txt" -Raw).Trim()      # 64 位
$sub  = "$env:APPDATA\io.github.clash-verge-rev.clash-verge-rev\profiles.yaml"
if (-not (Test-Path $sub)) { throw "profiles.yaml not found: $sub" }
if (Test-Path "$docs\.env") { Copy-Item "$docs\.env" "$docs\.env.bak-$(Get-Date -f yyyyMMdd-HHmmss)" }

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
  '# 额度进度条（未配置；填了才显示）：CPM_QUOTA=500GB',
  '#CPM_QUOTA=',
  'CPM_RESET_TZ=local',
  '',
  '# A 机的 MySQL 走 Startup 拉起的 SSH 隧道：127.0.0.1:13360 -> cjq.tencent:3306',
  "CPM_MYSQL_DSN=clash:$pass@tcp(127.0.0.1:13360)/clash_traffic?parseTime=true&charset=utf8mb4&timeout=5s"
)
[IO.File]::WriteAllText("$docs\.env", (($lines -join "`n") + "`n"), (New-Object Text.UTF8Encoding($false)))
(Get-Content "$docs\.env" -Raw) -replace 'clash:[^@]+@', 'clash:***@'
```

> 四项**必须和 B 机不同**：`CPM_DEVICE`、`MIHOMO_SECRET`、`CPM_MYSQL_DSN` 的端口（A 是 `13360`）、
> `CPM_SUB_FILE` 的用户目录（A 是 `Lenovo`）。

### 启动脚本 `launch-18081.ps1`（当前实际内容）

和最初方案有两处不同，都是故意的：

1. **继续前台 `& $exe`**，没用文档初版的 `Start-Process`：A 机任务带「失败重启 3 次」，只有前台跑
   Task Scheduler 才认为任务在运行、退出码才来自 exe；detach 后任务显示 Ready，exe 挂了没人管。
2. **加了 `CPM_MYSQL_DSN` 守卫**：`.env` 丢了/被截断时程序会静默退回 JSONL（不报错，`storage: jsonl`，
   历史数据全看不见）。脚本先检查文件里有没有这一行，没有就直接 `throw`。

```powershell
# Launcher for clash-proc-monitor (dashboard on 127.0.0.1:18081).
# Runs the exe in the FOREGROUND so Task Scheduler tracks it and can restart it.
# Used by the "ClashProcMonitorAutostart" scheduled task.
#
# All settings (listen address, device name, mihomo secret, MySQL DSN, sampling
# intervals) live in .env and are passed with -env-file only.
# The env file is outside the repo: D:\me\docs\clash-proc-monitor\.env
# See docs/env-config.md in the repo.

$ErrorActionPreference = 'Stop'

$envFile = 'D:\me\docs\clash-proc-monitor\.env'
$exe     = 'D:\me\git\clash-proc-monitor\clash-proc-monitor.exe'
$work    = 'D:\me\git\clash-proc-monitor'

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
& $exe -env-file $envFile
exit $LASTEXITCODE
```

### 重启并验证

```powershell
Stop-ScheduledTask ClashProcMonitorAutostart
Get-Process clash-proc-monitor -ErrorAction SilentlyContinue | Stop-Process -Force
Start-ScheduledTask ClashProcMonitorAutostart
Start-Sleep -Seconds 15
curl.exe 127.0.0.1:18081/api/health
```

期望：`"device":"CJQ-LAPTOP"`、`"storage":"mysql"`、`"sub":"xsus"`（订阅名以当下 `current` 为准）。
三个值都对得上，才说明 `.env` 真的被读到了（A 机没有日志文件，health 是唯一入口）。

2026-12-01 09:38 的实测记录：

| 检查 | 结果 |
|---|---|
| 进程命令行 | `"clash-proc-monitor.exe" -env-file D:\me\docs\clash-proc-monitor\.env`（没有别的参数） |
| `/api/health` | `device=CJQ-LAPTOP`、`storage=mysql`、`sub=xsus`、`ok=true` |
| 最近 3 分钟 | 13.1 MB（1.3 MB 上传 + 11.8 MB 下载），说明 secret / DSN 都生效 |
| 守卫 | 临时把 `.env` 改名再跑脚本，报 `missing env file:` 并退出（不会退回 JSONL） |

任务没起来 / health 不通时，手动跑一遍看异常（脚本的 `throw` 在隐藏窗口里看不到）：

```powershell
pwsh -NoProfile -ExecutionPolicy Bypass -File "D:\me\docs\clash-proc-monitor\autostart\launch-18081.ps1"
curl.exe 127.0.0.1:18081/api/health
```

### 回滚

```powershell
Copy-Item 'D:\me\docs\clash-proc-monitor\autostart\launch-18081.ps1.bak-<时间>' `
          'D:\me\docs\clash-proc-monitor\autostart\launch-18081.ps1' -Force
Stop-ScheduledTask ClashProcMonitorAutostart; Start-ScheduledTask ClashProcMonitorAutostart
```

旧脚本显式传 `-listen/-device/-sub-file/-mysql-dsn`，flag 优先，`.env` 留着也不影响它。
真正回滚前先确认旧的 64 位 secret 还在：`D:\me\docs\clash-proc-monitor\mihomo_secret.txt`（没删）。

## 不推荐的做法

- **别把一台的 `.env` 直接拷到另一台**：`device` / `secret` / DSN 端口 / `sub-file` 路径四项一定不同，
  设备名重了面板会把两台合成一台，事后要 `UPDATE traffic_minute SET device=...` 回填。
- 别把 `.env` 放进仓库提交（B 机模板在 `.gitignore`；A 机的文件本来就在仓库外）。
- 别用 `%APPDATA%` 写路径，程序不做展开。
