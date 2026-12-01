# CJQ-HOME 今天要做的事（2026-12-01 09:42 → 16:33）

A 机（CJQ-LAPTOP）今天已经全部完成并上线。下面把 **B 机 CJQ-HOME** 需要做的事整理成一份清单；不照做的话，今天推上去的新面板和额度功能在 B 机上都看不到。

## 总览

| 时间（A 机提交） | 改动 | CJQ-HOME 要做 |
|---|---|---|
| 09:42 / 09:58 / 10:13 | `9870da3` / `75121e2` / `390714e`：`.env` 配置迁移、配置文件统一改名、部署脚本搬进仓库 | `clash-monitor.env` → `.env`，同步 `start-monitor.cmd` 的 `ENV_FILE` |
| 11:47 | `27c1a1a` / `02c2c2f`：流量曲线按维度分段、今天只画到当前时刻 | `git pull` + **重编译 exe** + 重启任务 |
| 12:54 | `b9cd397` / `0e0059c`：页面加宽 1560px、悬停不再出纵向滚动条 | 同上（前端改动必须重编译） |
| 12:57 | `2fd8ece` / `88347c9`：隐藏的额度行不再占位 | 同上 |
| 14:06 | `6ac8a74` / `bc6f8b3`：悬停提示框挪到柱子旁边 + 高亮当前柱 | 同上 |
| 16:21 | `5b753c3` / `5654fe1`：从 Clash Verge 读总额度与剩余 | 环境文件加 `CPM_SUB_FILE` + 重编译重启 |
| 16:31 | `84a6a15` / `f3c8ec9`：定时直读订阅链接，额度不再等 Clash 更新 | 同上；确认 `sub_live` |
| 16:33 | `f8e8fcf` / `b44bee0`：额度提醒与本机待办清单 | 阅读本文即可 |

**不需要做**：MySQL 建表 / 数据迁移（今天只改面板和 API，表结构没动）、Clash Verge 分流规则（今天没变）、SSH 隧道配置（仍沿用 `ssh-tunnels` 的 3306 / 13306 本地转发）。

## 1. 配置文件改名 + 补 `CPM_SUB_FILE`（16:21 新增）

B 机当前环境文件仍是 `D:\me\docs\clash-proc-monitor\clash-monitor.env`，启动脚本 `start-monitor.cmd` 里 `ENV_FILE` 指向它。今天约定统一叫 `.env`，**文件名和脚本里的 `ENV_FILE` 必须同时改**，否则脚本的 `if not exist` 守卫会让任务失败重试。

```powershell
# 1) 改名（先停任务）
Stop-ScheduledTask -TaskName clash-proc-monitor
Get-Process clash-proc-monitor -ErrorAction SilentlyContinue | Stop-Process -Force
Rename-Item "D:\me\docs\clash-proc-monitor\clash-monitor.env" ".env"
# 2) 同步修改 start-monitor.cmd 里的 ENV_FILE 为 .env 的完整路径
# 3) 追加订阅配置（见下）后重启任务
Start-ScheduledTask -TaskName clash-proc-monitor
```

环境文件里**必须新增**（没有它面板的额度行不会出现）：

```dotenv
CPM_SUB_FILE=<B 机 Clash Verge 的 profiles.yaml 绝对路径>
```

定位路径：

```powershell
Get-ChildItem "$env:APPDATA" -Directory -Force |
  Where-Object { $_.Name -match 'clash-verge' } |
  ForEach-Object { Join-Path $_.FullName 'profiles.yaml' } |
  Where-Object { Test-Path $_ }
```

可选（默认就是 `5m`，不用填）：

```dotenv
CPM_SUB_POLL=5m   # 设 0 则关闭直读，退回 Clash 缓存值
```

> A 机今天把配置/密码/启动脚本都搬进了仓库根（`D:\me\git\clash-proc-monitor\`），B 机如果也照做，记得同步改 `start-monitor.cmd` 的 `ENV_FILE`，并且别把 `.env` / `*_secret.txt` 提交进 git（`.gitignore` 已挡）。**别把 A 机的 `.env` 整份拷过来**：`CPM_DEVICE` / secret / DSN 端口 / `CPM_SUB_FILE` 四项都不同。

## 2. 拉代码并重编译（必须，前端是 `//go:embed`）

今天所有面板改动都在 `web/index.html` 里，**只 `git pull` 不重编就还是旧页面**。Windows 上正在跑的 exe 会锁文件，要先停进程：

```powershell
cd D:\Me\Git\clash-proc-monitor
git pull origin main
$env:Path = "$env:LOCALAPPDATA\Programs\go\bin;$env:Path"
$env:GOPROXY = "https://goproxy.cn,direct"

Stop-ScheduledTask -TaskName clash-proc-monitor
Get-Process clash-proc-monitor -ErrorAction SilentlyContinue | Stop-Process -Force
go build -trimpath -ldflags "-H=windowsgui" -o clash-proc-monitor.exe .
Start-ScheduledTask -TaskName clash-proc-monitor
```

> B 机的计划任务叫 `clash-proc-monitor`（不是 A 机的 `ClashProcMonitorAutostart`）。启动日志仍在 `data\monitor.log`（脚本 `>>` 重定向，无轮转）。

## 3. 验收（B 机上执行）

```powershell
# 启动日志首行应显示新 env 文件路径：env: loaded N vars from D:\...\.env
Get-Content "D:\me\docs\clash-proc-monitor\data\monitor.log" -Tail 20

# 存活 / 设备 / 存储
curl.exe "http://127.0.0.1:18081/api/health"
# 期望 device=CJQ-HOME、storage=mysql、ok=true

# 新曲线接口（分段）
$now = [DateTimeOffset]::UtcNow.ToUnixTimeSeconds()
curl.exe "http://127.0.0.1:18081/api/series?start=$($now-3600)&end=$now&step=60&dim=proc"
# 期望返回 dim=proc，桶里有 segs:[{label,up,down}]

# 额度（总额度 / 剩余）
curl.exe "http://127.0.0.1:18081/api/quota"
# 期望 sub_total > 0、sub_name 为实际订阅名；sub_live=true 表示实时头读取成功

# 页面是不是新版（HTML 已嵌进 exe）
$page = (Invoke-WebRequest 'http://127.0.0.1:18081/' -UseBasicParsing).Content
$page.Contains('chart-legend'); $page.Contains('max-width: 1560px'); $page.Contains('quota-row[hidden]')
# 三个都应为 True
```

面板上应该看到：

- 页面宽度到 1560px；「流量曲线」卡片上方只剩 14px 正常间距；
- 「今天」只画到当前时刻（右半边不再空着）；
- 柱子按当前维度（进程 / 域名 / 规则 / 节点 / IP）分色堆叠，悬停时提示框在柱子侧面、当前柱子高亮其余压暗；
- 统计条那行显示订阅的**总额度 / 剩余 / 已用 / 额度更新于（实时）**，后面附本机本月用量。

## 4. 额度为什么要直读订阅链接（背景）

- Clash Verge 的 `profiles.yaml` 里 `items[].extra` 带 `upload` / `download` / `total` / `expire`，但它只在 **Verge 更新订阅时**写入，数据会过期。
- 2026-12-01 实测：同一时刻 Clash 缓存的 trojanflare 已用量是 `241547792`（≈230 MB），直接请求订阅链接读到的 `subscription-userinfo` 是 `771427445`（≈736 MB），差 500 多 MB。
- 现在由监控程序每 5 分钟直接 GET 订阅链接读响应头（只取头、立刻关 body），不再依赖 Verge 是否更新过订阅；实时值放独立的 `live` map，30 秒重读 YAML 也不会把它冲掉。
- 失败时退回 Clash 缓存，面板标签变成「（Verge）」，不算故障。
- 订阅 URL 里带 token：**不许把它或底层 HTTP 错误写进日志，也不放进任何 API 返回**；请求是**直连**发出的（和 Verge 的 `with_proxy: false` 一致），不走 Clash 代理。B 机若直连订阅域名不通，就会看到「（Verge）」标签。

## 5. 可选：连启动器窗口也不想看到

第 2 节的部署版 exe 用 `-H=windowsgui` 编译，**exe 本身不弹控制台，关掉启动器窗口也不会杀掉服务**。所以本节只是「连 cmd 启动器闪一下都不想看到」时才做。

背景：A 机 2026-12-01 踩过坑——控制台版 exe 附加在启动器（pwsh / cmd）的控制台上，关掉那个窗口就收到 Ctrl+C 退出，`/api/health` 不通，任务 `lastResult=3221225786`（`0xC000013A` STATUS_CONTROL_C_EXIT）。`-WindowStyle Hidden` 对 Store 版 `WindowsApps\pwsh.exe` 不可靠，别照搬。GUI 子系统已从根上解决，VBS 只是把启动器窗口也藏掉。

1. 仓库 `autostart\start-monitor-hidden.vbs`（已提交，`git pull` 后就有）：

   ```vbs
   Set sh = CreateObject("WScript.Shell")
   cmd = "cmd /c ""D:\me\docs\clash-proc-monitor\start-monitor.cmd"""
   code = sh.Run(cmd, 0, True)
   WScript.Quit code
   ```

   `bWaitOnReturn=True` 很关键：wscript 会一直等到监控退出，任务的「失败自动重启 3 次」才有效；写成 `False` 任务会立刻结束，重启机制失效。

2. 改任务动作（B 机管理员 PowerShell；`Register-ScheduledTask -Force` 需要提权）：

   ```powershell
   $name = 'clash-proc-monitor'
   $t = Get-ScheduledTask -TaskName $name
   $a = New-ScheduledTaskAction -Execute "$env:WINDIR\System32\wscript.exe" `
     -Argument '//B //Nologo "D:\Me\Git\clash-proc-monitor\autostart\start-monitor-hidden.vbs"'
   Register-ScheduledTask -TaskName $name -Action $a -Trigger $t.Triggers -Principal $t.Principal -Settings $t.Settings -Description $t.Description -Force
   Stop-ScheduledTask -TaskName $name
   Get-Process clash-proc-monitor -ErrorAction SilentlyContinue | Stop-Process -Force
   Start-ScheduledTask -TaskName $name
   ```

   查参数用 `.Actions[0].Arguments`（复数），`.Argument` 永远是空字符串，别用它判断有没有改成功。

3. 验证：重启任务后桌面不应再出现 cmd 窗口；`curl.exe http://127.0.0.1:18081/api/health` 正常；任务管理器里应看到 `wscript.exe` + `clash-proc-monitor.exe`，不再有可见的 `cmd.exe` 控制台。`data\monitor.log` 照常写（`>>` 在 `start-monitor.cmd` 里，不受影响）。

## 6. 已知坑（今天踩过，别重踩）

- 只 `git pull` 不重编 = 页面还是旧的（embed）。
- 控制台版 exe 才会「关掉启动器窗口 = 杀掉服务」（`lastResult=3221225786` / `0xC000013A`）；部署版必须按第 2 节加 `-H=windowsgui`。VBS 包装只藏启动器窗口，救不了控制台版 exe。
- GUI 子系统的 exe 从 cmd / PowerShell 启动时**不会被等待**，任务会立刻变 `Ready`，「失败自动重启 3 次」就失效了。A 机 `launch-18081.ps1` 已改用 `Start-Process -Wait`；B 机的 `start-monitor.cmd` 若直接跑 `clash-proc-monitor.exe -env-file ...`，要在前面加 `start /wait "" ` 才能保持任务存活。
- `Get-ScheduledTask ... .Actions[0].Argument` 永远是空字符串，真属性是 `.Arguments`（复数），别拿它误判任务参数丢了。
- `quota-row` 自带 `display:flex`，必须配 `.quota-row[hidden] { display:none }`，否则空行占位、曲线卡片上方多 24px 空白。
- 曲线卡片必须 `overflow: visible`，否则 `.card { overflow-x:auto }` 会隐式把 `overflow-y` 也变成 `auto`，悬停提示框一高就冒纵向滚动条。
- 改 `.env` 后要重启任务才生效；B 机 MySQL 一挂 exe 会 exit 1，看 `data\monitor.log` 末尾的 `mysql: invalid connection` 就是隧道没起来（登录触发的 `ssh-tunnels` 任务会自动重试）。
