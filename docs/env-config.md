# 配置迁移到 .env（两台机器）

2026-11-30 起 `clash-proc-monitor` 支持 `.env` / `CPM_*` 环境变量，两台机器的启动脚本统一改成
**只传 `-env-file <绝对路径>`**，不再在脚本里读密码 txt、拼 `-mysql-dsn`（B 机 11-30、A 机 12-01 完成）。

优先级：**命令行参数 > 环境变量 / `.env` > 内置默认值**。变量名 = `CPM_` + 参数名大写、`-` 换成 `_`
（`-mysql-dsn` → `CPM_MYSQL_DSN`）；`-secret` 额外认老名字 `MIHOMO_SECRET`。

## 共用约定

| 项 | 值 |
|---|---|
| 配置文件 | 两台机器都是仓库根 `.env`（A：`D:\me\git\clash-proc-monitor\.env`，B：`D:\Me\Git\clash-proc-monitor\.env`，**已 gitignore**，含明文密码） |
| 模板 | 仓库里的 `.env.example` |
| 备份 | 复制一份 `.env.bak-<日期>` 放同目录；别进 git / 网盘 |
| 路径 | 值按字面量读，**没有 `%APPDATA%` / `$HOME` 展开**，一律写绝对路径 |
| 禁用 | `-env-file ""` |

改了 `.env` 必须重启服务才生效（没有热加载）：A 机重启任务，B 机重启任务（见 AGENTS.md）。

## B 机（CJQ-HOME）— 已完成 2026-12-02（和 A 机同一套启动方式）

- `.env` 在仓库根 `D:\Me\Git\clash-proc-monitor\.env`（2026-12-02 从 `D:\me\docs\clash-proc-monitor\clash-monitor.env` 改名并搬来）：
  `CPM_DEVICE=CJQ-HOME`、`MIHOMO_SECRET=set-your-secret`、`CPM_MYSQL_DSN=...tcp(127.0.0.1:3306)...`、
  `CPM_SUB_FILE=C:\Users\Jacquin\AppData\Roaming\io.github.clash-verge-rev.clash-verge-rev\profiles.yaml`
- 启动：计划任务 `clash-proc-monitor` 直接运行
  `pwsh -NoProfile -ExecutionPolicy Bypass -WindowStyle Hidden -File "...\autostart\launch-18081.ps1" -LogFile "data\monitor.log"`，
  **不再经过 `cmd /c start-monitor.cmd`，没有可见的 cmd 窗口**（`start-monitor.cmd` 已改名为 `.disabled`）。
- `launch-18081.ps1` 的 `CPM_MYSQL_DSN` 守卫替代了原来 cmd 里的 `if not exist`：`.env` 丢了/被截断时
  直接 `throw`，避免程序静默退回 JSONL（面板 `storage: jsonl`、历史数据全不见）。
- 日志：stderr → `data\monitor.log`（Go 的 `log` 全走 stderr），**每次启动把上一轮轮转成 `monitor.log.1`**；
  stdout → `monitor.log.out`。启动器自己不再用 `>>`。

## A 机（CJQ-LAPTOP）— 已完成 2026-12-01（配置已搬进仓库）

2026-12-01 起 `D:\me\docs\clash-proc-monitor` **已删除**，相关文件全部搬进仓库：

| 原来 | 现在 |
|---|---|
| `...\docs\clash-proc-monitor\.env` | `D:\me\git\clash-proc-monitor\.env` |
| `...\mihomo_secret.txt` / `mysql_app_secret.txt` | 仓库根同名文件 |
| `...\autostart\*.ps1` / `*.cmd` | 仓库 `autostart\` |
| Startup 的 `ClashProcMonitorTunnel.vbs` | 内容改指 `D:\me\git\clash-proc-monitor\autostart\mysql-tunnel.ps1` |

`.env`、两个密码 txt、`autostart\backup-*`、`*.log` 都在 `.gitignore` 里，不会被提交。

- `D:\me\git\clash-proc-monitor\.env`（778 B）：
  `CPM_LISTEN=127.0.0.1:18081`、`CPM_MIHOMO=http://127.0.0.1:9097`、`MIHOMO_SECRET=<64 位>`、
  `CPM_DEVICE=CJQ-LAPTOP`、`CPM_SUB_FILE=C:\Users\Lenovo\AppData\Roaming\...\profiles.yaml`、
  `CPM_INTERVAL=100ms`、`CPM_FLUSH=15s`、`CPM_RETAIN=48h`、`CPM_RESET_TZ=local`、
  `CPM_MYSQL_DSN=...tcp(127.0.0.1:13360)...`。`CPM_QUOTA` 留成注释（没配额）。
- 生成命令（重装时照抄；会先把已有的 `.env` 备份成 `.env.bak-<时间>`）：

```powershell
$root = 'D:\me\git\clash-proc-monitor'
$pass = (Get-Content "$root\mysql_app_secret.txt" -Raw).Trim()
$sec  = (Get-Content "$root\mihomo_secret.txt" -Raw).Trim()      # 64 位
$sub  = "$env:APPDATA\io.github.clash-verge-rev.clash-verge-rev\profiles.yaml"
if (-not (Test-Path $sub)) { throw "profiles.yaml not found: $sub" }
if (Test-Path "$root\.env") { Copy-Item "$root\.env" "$root\.env.bak-$(Get-Date -f yyyyMMdd-HHmmss)" }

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
[IO.File]::WriteAllText("$root\.env", (($lines -join "`n") + "`n"), (New-Object Text.UTF8Encoding($false)))
(Get-Content "$root\.env" -Raw) -replace 'clash:[^@]+@', 'clash:***@'
```

> 四项**必须和 B 机不同**：`CPM_DEVICE`、`MIHOMO_SECRET`、`CPM_MYSQL_DSN` 的端口（A 是 `13360`）、
> `CPM_SUB_FILE` 的用户目录（A 是 `Lenovo`）。

### 启动脚本 `autostart\launch-18081.ps1`

全文以仓库里的文件为准（这里不复制，避免漂移）。要点：

- 用 `$work = Split-Path -Parent $PSScriptRoot` 推出仓库根，`$envFile = Join-Path $work '.env'`，
  `$exe = Join-Path $work 'clash-proc-monitor.exe'` —— **换盘 / 换目录不用改脚本**。
- **`Start-Process -Wait` 前台等 exe 退出**（GUI 子系统 exe 用 `& $exe` 调用时 PowerShell 不等待）：
  A 机任务带「失败重启 3 次」，只有脚本一直活着 Task Scheduler 才认为任务在运行、退出码才来自 exe。
- **`CPM_MYSQL_DSN` 守卫**：`.env` 丢了/被截断时程序会静默退回 JSONL（不报错，`storage: jsonl`，
  历史数据全看不见）。脚本先检查文件里有没有这一行，没有就直接 `throw`。
- 启动前从 `CPM_MYSQL_DSN` 的 `tcp(host:port)` 里解析隧道端口（A=13360、B=3306），等 `127.0.0.1:<port>`
  最多 120s，等不到就 `throw`（任务会按 3×1 分钟重试）。
- 可选 `-LogFile <相对仓库根或绝对路径>`：把 stderr 重定向到该文件、stdout 到 `<file>.out`，
  每次启动把上一轮轮转成 `*.1`。A 机不传（没有日志文件），B 机传 `data\monitor.log`。

### 重启并验证

```powershell
Stop-ScheduledTask ClashProcMonitorAutostart
Get-Process clash-proc-monitor -ErrorAction SilentlyContinue | Stop-Process -Force
Start-ScheduledTask ClashProcMonitorAutostart
Start-Sleep -Seconds 15
curl.exe 127.0.0.1:18081/api/health
```

期望：`"device":"CJQ-LAPTOP"`、`"storage":"mysql"`、`"sub":"trojanflare"`（订阅名以当下 `current` 为准）。
三个值都对得上，才说明 `.env` 真的被读到了（A 机没有日志文件，health 是唯一入口）。

2026-12-01 10:09 搬家后的实测记录：

| 检查 | 结果 |
|---|---|
| 进程命令行 | `"clash-proc-monitor.exe" -env-file D:\me\git\clash-proc-monitor\.env`（没有别的参数） |
| `/api/health` | `device=CJQ-LAPTOP`、`storage=mysql`、`sub=trojanflare`、`ok=true` |
| 最近 2 分钟 | 5.6 MB（0.9 MB 上传 + 4.7 MB 下载），secret / DSN 都生效 |
| 任务 | `Register-ScheduledTask -Force`（提权）后动作指向 `D:\me\git\clash-proc-monitor\autostart\launch-18081.ps1`，`LastTaskResult=267009`（运行中） |
| 隧道 | `13360` 只有 1 个 listener；日志 `autostart\mysql-tunnel.log` |

任务没起来 / health 不通时，手动跑一遍看异常（脚本的 `throw` 在隐藏窗口里看不到）：

```powershell
pwsh -NoProfile -ExecutionPolicy Bypass -File "D:\me\git\clash-proc-monitor\autostart\launch-18081.ps1"
curl.exe 127.0.0.1:18081/api/health
```

### 回滚

脚本已进 git，直接回退文件再重启任务：

```powershell
git -C D:\me\git\clash-proc-monitor checkout -- autostart/launch-18081.ps1
Stop-ScheduledTask ClashProcMonitorAutostart; Start-ScheduledTask ClashProcMonitorAutostart
```

`.env` 的备份在仓库根（`.env.bak-<时间>`，已 gitignore），要回滚配置就把它覆盖回 `.env` 再重启。
两个密码 txt 也还在仓库根，重新生成 `.env` 的脚本随时可用。

## 不推荐的做法

- **别把一台的 `.env` 直接拷到另一台**：`device` / `secret` / DSN 端口 / `sub-file` 路径四项一定不同，
  设备名重了面板会把两台合成一台，事后要 `UPDATE traffic_minute SET device=...` 回填。
- 别把 `.env` / `*_secret.txt` 提交进 git：A 机的都在仓库根，靠 `.gitignore` 挡；新增同类文件记得同步 ignore。
- 别用 `%APPDATA%` 写路径，程序不做展开。
