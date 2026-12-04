# CJQ-HOME 要做的事（2026-12-01 → 2026-12-02）

A 机（CJQ-LAPTOP）已经全部完成并上线。下面把 **B 机 CJQ-HOME** 需要做的事整理成一份清单（12-02 追加的在第 7 节）；不照做的话，推上去的新面板和额度功能在 B 机上都看不到。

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
| 12-02 14:09 | `2536d1a`：额度用量跟随设备 / 订阅过滤 | `git pull` + 重编译 + 重启 |
| 12-02 14:14 | `e081e00`：订阅下拉去掉「全部」 | 同上 |
| 12-02 14:19 | `a07a4d1`：订阅下拉列出 profiles.yaml 配置的全部订阅 | 同上；查 `/api/health` 的 `subs` |
| 12-02 17:59 | `23fd4d5`：面板「直连规则」弹窗 + `/api/rules` | **第一次**要重编译；之后改清单只 `git pull`。另修任务动作的真实 pwsh 路径，见第 7 节 |

**不需要做**：MySQL 建表 / 数据迁移（面板和 API 改动没动表结构）、SSH 隧道配置（仍沿用 `ssh-tunnels` 的 3306 / 13306 本地转发）。Clash Verge 分流规则本身没变，但新增了仓库标准清单 `docs/direct-rules.yaml`，见第 7 节。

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

## 5. 已知坑（今天踩过，别重踩）

- 只 `git pull` 不重编 = 页面还是旧的（embed）。
- 控制台版 exe 才会「关掉启动器窗口 = 杀掉服务」（`lastResult=3221225786` / `0xC000013A`）；部署版必须按第 2 节加 `-H=windowsgui`，这是唯一可靠的办法（`-WindowStyle Hidden` 对 Store 版 pwsh 不可靠）。
- GUI 子系统只管 **exe**：exe 不弹窗、关掉启动器窗口也不会杀掉服务；但 B 机任务动作里的 `cmd.exe` 本身是控制台程序，那个 cmd 窗口仍会显示（要连它也藏掉就得改任务动作，但会丢掉 `start-monitor.cmd` 的日志重定向和守卫，自己权衡）。另外 **PowerShell** 调用 GUI exe 默认不等待，A 机 `launch-18081.ps1` 已改用 `Start-Process -Wait`；**cmd 不同**，`cmd /c` 直接跑 exe（不带 `start`）会一直等它退出，所以 B 机脚本里的 `clash-proc-monitor.exe -env-file ...` 不用改，「失败自动重启 3 次」仍然有效。
- `Get-ScheduledTask ... .Actions[0].Argument` 永远是空字符串，真属性是 `.Arguments`（复数），别拿它误判任务参数丢了。
- `quota-row` 自带 `display:flex`，必须配 `.quota-row[hidden] { display:none }`，否则空行占位、曲线卡片上方多 24px 空白。
- 曲线卡片必须 `overflow: visible`，否则 `.card { overflow-x:auto }` 会隐式把 `overflow-y` 也变成 `auto`，悬停提示框一高就冒纵向滚动条。
- 改 `.env` 后要重启任务才生效；B 机 MySQL 一挂 exe 会 exit 1，看 `data\monitor.log` 末尾的 `mysql: invalid connection` 就是隧道没起来（登录触发的 `ssh-tunnels` 任务会自动重试）。

## 6. 执行记录（2026-12-02 00:36，B 机）

全部完成，无遗留项：

- 配置：`D:\me\docs\clash-proc-monitor\clash-monitor.env` → 改名 `.env` 并**搬到仓库根** `D:\Me\Git\clash-proc-monitor\.env`（和 A 机一致，被 `.gitignore` 的 `/.env` 挡住）；`start-monitor.cmd` 的 `ENV_FILE` 同步改成仓库根路径（脚本本身仍在 `D:\me\docs\clash-proc-monitor\`）。`CPM_SUB_FILE` 之前已在文件里（指向 `%APPDATA%\io.github.clash-verge-rev.clash-verge-rev\profiles.yaml`），无需再补。
- 代码：`git pull` 已是 `7e7c300`；`go build -trimpath -ldflags "-H=windowsgui"` 重编译（旧 exe 还是 11-30 的）。
- 首次 `Start-ScheduledTask` 在 00:08 失败（当时 3306 隧道没起，`lastResult=1`），隧道起来后 00:30 重启成功。日志：`env: loaded 9 vars from ...\.env` → `storage: mysql` → `sub quota: refreshed 2/2`。
- 验收：`/api/health` → `device=CJQ-HOME`、`storage=mysql`、`ok=true`；`/api/series` 有 `segs`（24h 窗口最高桶 9 段，首段 `LeagueClientUxRender.exe`）；`/api/quota` → `sub_name=trojanflare`、`sub_total=107577494524`、`sub_used=882614789`、`sub_live=true`；页面三个标记（`chart-legend` / `max-width: 1560px` / `quota-row[hidden]`）均为 True。
- 注意：刚重启时最近 1 小时窗口没流量（深夜 + 首轮只登记基线），`/api/series` 的桶全 0 是正常的，换 24h 窗口即可看到分段。
- 2026-12-02 00:45 追加：**B 机改成和 A 机同一套启动方式，不再有 cmd 窗口**。任务动作从 `cmd /c start-monitor.cmd` 换成
  `pwsh -WindowStyle Hidden -File "...\autostart\launch-18081.ps1" -LogFile "data\monitor.log"`；`start-monitor.cmd` 改名为 `.disabled`。
  顺带把 `launch-18081.ps1` 的隧道端口改成从 `.env` 的 DSN 解析（B=3306 / A=13360），两台机器共用一份脚本。
  日志改为 stderr → `data\monitor.log`（每次启动轮转上一轮到 `monitor.log.1`）、stdout → `monitor.log.out`。
  第 5 节「cmd 窗口仍会显示」那条对 B 机已失效。

## 7. 2026-12-02 追加：额度/订阅改动 + 直连规则弹窗 + 真实 pwsh 路径

A 机已全部上线（`23fd4d5`）。今天这批改动都在 exe 里（页面是 `//go:embed`），B 机**第一次必须重编译**；以后改规则清单只 `git pull` 就行。

### 7.1 拉代码 + 重编译 + 重启

```powershell
Stop-ScheduledTask -TaskName 'clash-proc-monitor'
Get-Process clash-proc-monitor -ErrorAction SilentlyContinue | Stop-Process -Force
cd D:\Me\Git\clash-proc-monitor
git pull origin main
$env:Path = "$env:LOCALAPPDATA\Programs\go\bin;$env:Path"
$env:GOPROXY = "https://goproxy.cn,direct"
go build -trimpath -ldflags "-H=windowsgui" -o clash-proc-monitor.exe .
Start-ScheduledTask -TaskName 'clash-proc-monitor'
```

### 7.2 把任务动作换成真实 pwsh（修空白 PowerShell 窗口）

和 A 机同一个问题：B 机任务动作如果是 `C:\Users\...\WindowsApps\pwsh.exe`（Store 别名），`-WindowStyle Hidden` **不生效**，登录/重启任务会弹一个空白 PowerShell 窗口。真实二进制认这个参数。**管理员 PowerShell** 里跑：

```powershell
$name = 'clash-proc-monitor'
$t = Get-ScheduledTask -TaskName $name
"当前动作: $($t.Actions[0].Execute)"

# 先停任务，边跑边 Register-ScheduledTask -Force 可能卡住
Stop-ScheduledTask -TaskName $name
Get-Process clash-proc-monitor -ErrorAction SilentlyContinue | Stop-Process -Force

# 只有 Store 别名才换；MSI 版（Program Files\PowerShell\7\pwsh.exe）本来就认 -WindowStyle Hidden
if ($t.Actions[0].Execute -like '*\WindowsApps\pwsh.exe') {
  $real = Join-Path $env:LOCALAPPDATA 'Microsoft\WindowsApps\Microsoft.PowerShell_8wekyb3d8bbwe\pwsh.exe'
  if (-not (Test-Path -LiteralPath $real)) { throw "找不到真实 pwsh: $real" }
  # 保留原有 Arguments（含 -LogFile "data\monitor.log"）和 WorkingDirectory
  $a = New-ScheduledTaskAction -Execute $real -Argument $t.Actions[0].Arguments -WorkingDirectory $t.Actions[0].WorkingDirectory
  Register-ScheduledTask -TaskName $name -Action $a -Trigger $t.Triggers -Principal $t.Principal -Settings $t.Settings -Description $t.Description -Force
}
(Get-ScheduledTask -TaskName $name).Actions[0].Execute
Start-ScheduledTask -TaskName $name
```

期望 `Execute` 是 `...\Microsoft.PowerShell_8wekyb3d8bbwe\pwsh.exe`。注意 `.Actions[0].Arguments` 才是真属性，`.Argument` 永远是空的（别拿它误判参数丢了）。

### 7.3 验收

```powershell
$h = Invoke-RestMethod 'http://127.0.0.1:18081/api/health'
"device=$($h.device) storage=$($h.storage) sub=$($h.sub) subs=$($h.subs -join ',')"

$r = Invoke-RestMethod 'http://127.0.0.1:18081/api/rules'
"device=$($r.device) standard=$($r.standard.Count) local=$($r.local.Count) missing=$($r.missing.Count) source=$($r.source)"
$r.missing    # 期望 3 条：www.workbuddy.ai / w.hcaptcha.com / 91.189.91.157:123

$q = Invoke-RestMethod 'http://127.0.0.1:18081/api/quota?f_device=CJQ-HOME'
"home_used=$($q.used) device=$($q.device)"
```

- 订阅下拉应列出 2 个：`trojanflare`（当前）+ `xsus`；没有「全部订阅」。
- 额度行显示 `CJQ-HOME 本月 …`；选「全部设备」时是两台合计。
- 弹窗里 B 机应有 **5 条 ⚠**：3 条 A 机独有的早期零散规则（`www.workbuddy.ai` / `w.hcaptcha.com` / `91.189.91.157:123`）+ 12-02 新增的 `download.codebuddy.ai` / `openai.gallerycdn.vsassets.io`；A 机是 0 条。**别照抄**：按 `docs/clash-direct-rules.md` 第 2 步在 B 机实测直连速度后再决定加不加（JetBrains CDN 在 B 机直连 ~17 MB/s，和 A 机完全不同）。这两个新域名在 A 机 DIRECT 探测是 462ms / 214ms，但 delay 只证明连得上，B 机要自己测速率。

### 7.4 以后改规则清单

只改仓库里的 `docs/direct-rules.yaml` → `git pull` → 打开弹窗即可，**不用重编译、不用重启**（`/api/rules` 每次请求都重读文件）。加规则本身仍按 `docs/clash-direct-rules.md`：两个订阅的规则扩展文件都要加，改完重启 Clash Verge。

### 7.5 执行记录（2026-12-02 23:58，B 机）

第 7 节已全部完成：

- 代码：`git pull` 到 `7e7ad82`；停任务 → 杀进程 → `go build -trimpath -ldflags "-H=windowsgui"` → 重启任务。
- 7.2 **无需改动**：任务动作本来就是 MSI 版真实路径 `C:\Users\Jacquin\AppData\Local\Programs\PowerShell\7\pwsh.exe`（不是 `WindowsApps` 别名），`-WindowStyle Hidden` 正常生效。
- 验收（`/api/health`）：`device=CJQ-HOME`、`storage=mysql`、`ok=true`、`sub=trojanflare`、`subs=trojanflare,xsus`。
- `/api/rules`：`standard=12`、`local=7`、`missing=5`（`download.codebuddy.ai` / `openai.gallerycdn.vsassets.io` / `www.workbuddy.ai` / `w.hcaptcha.com` / `91.189.91.157:123`），`source` 指向仓库内 `docs/direct-rules.yaml`。
- `/api/quota?f_device=CJQ-HOME`：`device=CJQ-HOME`、`sub_name=trojanflare`、`sub_live=true`，额度行跟随设备过滤。
- 页面三个旧标记 +「直连规则」按钮均存在（`chart-legend` / `max-width: 1560px` / `quota-row[hidden]` / `直连规则`）。
- 启动日志：`env: loaded 9 vars from D:\Me\Git\clash-proc-monitor\.env` → `storage: mysql` → `sub quota: refreshed 2/2`。
- 遗留：做验收时 **Clash Verge 主程序没在运行**（只有 `clash-verge-service`），`127.0.0.1:9097` 拒绝连接，日志持续 `poll error`。启动 Clash Verge 后才会继续采流量；这与本次改动无关。
- 5 条缺失规则**没有**直接加：按 7.3 的说明，需先在 B 机实测直连速率再决定。

## 8. 2026-12-03：修重复下钻（`d35f00a`）

A 机已上线。前端 `canDrill()` 加了「当前维度已被 trail 过滤过就不再下钻」的判断：之前「进程 → 域名」后表头切回进程、只剩 `f_proc` 锁死的一行还能点，会塞重复过滤、面包屑出现两个相同进程。

**B 机要做**：`git pull` + **重编译 exe** + 重启任务（和 7.1 一样，`web/index.html` 是 embed 的，只 pull 不重编还是旧行为）。验收：**只允许下钻一层**——点任意进程 → 域名层后域名行不可点；反过来顶层选「域名」→ 点任意域名 → 进程层后进程行也不可点（没有手型 / 没有 `drill-hint`）。按天/周/月点进去之后同样是叶子。另外 `/` 响应带 `Cache-Control: no-store`（`a329614`），重编后刷新不会再拿到旧页面。

## 9. 2026-12-04：域名维度加「进程」列（`6fd976f`）

A 机已上线。`dim=host` 时表格在「名称」后多一列「进程」，多个进程用顿号 `、` 连接、按流量降序，过长省略、悬停看全；其它维度不显示这列。后端 `aggItem.Procs` 两条路径都填（MySQL 额外 `GROUP BY host, proc`，JSONL/内存走 `aggregate()`），**B 机也必须重编译才有这个接口字段**。

**B 机要做**：`git pull` + 重编译 + 重启任务（同 7.1）。验收：顶层选「域名」，每行「名称」右边应有「进程」列，例如 `stream.binance.com → msedge.exe`、`opencode.ai → opencode.exe、server.exe、msedge.exe`；切回「进程」维度时该列换成「域名」列（如 `msedge.exe → stream.binance.com、nbstream.binance.com、…`），名称列比关联列窄。两个维度都只显示一层关联，过长省略、悬停看全。
