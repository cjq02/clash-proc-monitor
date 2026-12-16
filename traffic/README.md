# Clash 订阅流量每日快照

记录 Clash Verge 各订阅的累计流量，用来看「每天/每月涨了多少」，并对比本机网卡累计流量，判断流量到底是被本机还是别的设备消耗的。

搭建时间：2026-11-24（OpenCode 会话中完成），2026-11-27 迁到 `D:\me\docs\clash-traffic`，
**2026-12-16 迁进本仓 `clash-proc-monitor\traffic\`**（它不是文档，是每天跑的任务 + 账本，不该待在 docs；
旧的 `D:\me\docs\clash-traffic` 已删除，任务和启动项都已改指向这里）。

> 和主仓 `/api/quota` 的关系：配额（used/total/remaining/live、按设备拆）那边已经能查，是**实时值**；
> 这里独有的是**历史序列**（每天一行，能算增量）和本机物理网卡 / Mihomo TUN 计数器。
> 看「现在还剩多少」用 `/api/quota`，看「这几天涨了多少、是不是本机吃的」看这里。

## 目录内容

| 文件 | 说明 |
|---|---|
| `clash-traffic.ps1` | 主脚本。默认模式 = 抓一次快照追加到 CSV；`-Report` = 输出报表 |
| `traffic-v3.csv` | **当前账本**，每次快照每个订阅一行（含代理流量列 + 当前启用订阅） |
| `traffic-v2.csv` | v2 归档（含代理流量列，无 `active_profile`） |
| `traffic.csv` | v1 归档（2026-11-27 之前，无代理流量列），只读保留 |
| `traffic.log` | 运行日志（抓取失败、回退缓存等都会记） |
| `report.cmd` | 双击即可看报表（内部调用 `-Report`） |
| `README.md` | 本文件，给人看 |
| `AGENTS.md` | 给 AI/新会话看的上手说明 |

## CSV 字段

| 字段 | 含义 |
|---|---|
| `timestamp` | 快照时间（本地时间） |
| `profile` | Clash Verge 里的订阅名（注意：改名会断成两条历史） |
| `used_gb` | 该订阅已用总量（GiB） |
| `upload_gb` / `download_gb` | 上传 / 下载（GiB） |
| `total_gb` | 服务端返回的配额；机场常把它设成和 used 相同表示「已满」 |
| `remaining_gb` | 剩余 = total - used；total 为 0 时留空 |
| `expire` | 套餐到期日 |
| `source` | `live` = 实时拉到；`cached` = 拉取失败，用 Clash Verge 缓存值 |
| `local_rx_gb` / `local_tx_gb` | 本机**物理网卡**（WLAN / 以太网）累计收发（自 `local_since` 起的开机时间）；已排除 Mihomo TUN、Hyper-V、VPN 等虚拟网卡，避免代理流量重复计数 |
| `local_since` | 本机网卡计数的起点（上次开机时间） |
| `proxy_rx_gb` / `proxy_tx_gb` | **Mihomo TUN 网卡**的累计收发（v2 新增）。走代理的流量必定经过 TUN，所以这组数 ≈ 本机走代理的流量；TUN 适配器重建会归零 |
| `active_profile` | **快照时 Clash Verge 正在启用的订阅名**（v3 新增，读 `profiles.yaml` 的 `current`）。用来区分这段 `proxy_*` 流量跑在哪条订阅上 |

> `local_*` 是「自开机以来」，不是「自 1 号以来」——Windows 网卡计数器只在开机/驱动重载时归零，没有按月清零机制。
>
> ⚠️ 口径变更：**2026-11-27 14:27 之前**的行是「所有网卡求和」（包含 Mihomo TUN / Hyper-V，代理流量被算两次，数值偏大）；**之后**的行是「仅物理网卡」。跨这个时间点做增减对比时，请从 14:27 之后的那行起算。
>
> `proxy_*` 列从 **2026-11-27 14:36** 起才有数据（v2 账本），之前的行是空值。若某天 `proxy_*` 突然变小，通常是 Clash 重启导致 TUN 适配器重建、计数器归零，不是流量为负。
>
> `active_profile` 从 **2026-11-27 15:15** 起才有数据（v3 账本）。注意 `proxy_*` 是**所有订阅合计**的代理流量，要判断「这段流量是哪条订阅吃的」，必须结合 `active_profile` 一起看。

## 怎么用

看报表：

```powershell
pwsh -NoProfile -ExecutionPolicy Bypass -File "D:\me\git\clash-proc-monitor\traffic\clash-traffic.ps1" -Report
```

或直接双击 `report.cmd`。

手动抓一次：

```powershell
pwsh -NoProfile -ExecutionPolicy Bypass -File "D:\me\git\clash-proc-monitor\traffic\clash-traffic.ps1"
```

## 自动运行

计划任务名：**`ClashTrafficSnapshot`**

- 触发：每天 **12:00**（午休时间，电脑通常开着）+ **登录时**各一次
- 设置：允许电池运行、错过时间后尽快补跑（`StartWhenAvailable`）
- 动作：`pwsh.exe -NoProfile -ExecutionPolicy Bypass -WindowStyle Hidden -File "D:\me\git\clash-proc-monitor\traffic\clash-traffic.ps1"`

运行环境：任务和自启项都指向 **PowerShell 7**（`pwsh.exe`）；只有当系统里找不到 pwsh 时才回退到 `powershell.exe`（5.1）。2026-11-30 从 5.1 迁到 7。

> 提权相关的小坑：Microsoft Store 版 pwsh 不能被「以管理员身份运行」。所以改任务用的 `schtasks` / `Register-ScheduledTask` 那一步，引导进程仍要用系统自带的 `powershell.exe`，但它只负责提权，实际执行脚本的是 pwsh。

另有开机自启项（兜底）：

```
%APPDATA%\Microsoft\Windows\Start Menu\Programs\Startup\ClashTrafficSnapshot.vbs
```

修改任务需要管理员权限（普通权限注册/修改会返回 `E_ACCESSDENIED`）。

查看任务状态：

```powershell
Get-ScheduledTaskInfo -TaskName ClashTrafficSnapshot
```

## 已知问题

### 1. 任务结果是 `2147946720`（0x800710E0「请求被拒绝」）

用 `schtasks` 创建的任务默认有两个坑：

- `DisallowStartIfOnBatteries = True` → 电池供电时拒绝执行
- `StartWhenAvailable = False` → 23:50 电脑在睡眠，这次就永久错过

2026-11-27 已用管理员权限修正为「允许电池 + 错过后补跑 + 登录触发」。若以后再出现，按上面两项检查。

### 2. `XSUS` 订阅一直是 `cached`

`https://xss1.vhnohi.cn/...` 这条订阅地址当前拉不到（直连 TLS 握手失败，走 7897 代理也被中断），`profiles.yaml` 里它的配置最后更新于 2026-08-19。所以脚本只能用 Clash Verge 缓存值，`source` 会标 `cached`，数值可能是旧的。

要恢复：去机场面板确认新地址，在 Clash Verge 里更新订阅 URL。

### 3. 订阅改名导致历史断裂

脚本用 Clash Verge 里的 profile 名字做区分。曾用名 `shadowsocks`，2026-11-27 改成了 `trojanflare`。历史记录已在 2026-11-27 统一为 `trojanflare`，报表已连续。

若以后再改名，记得同步改 CSV 的 `profile` 列，否则历史会断成两条。

### 4. 单机用量无法从订阅侧拆出来

订阅返回的 `used` 是**账号下所有设备**的汇总。想知道本机占多少，看 `local_rx_gb` / `local_tx_gb` 与其他设备对比，或者去机场面板看设备/IP 明细。

## 背景结论（2026-11-27）

- trojanflare 订阅已用 **111.78 GiB**，`total` 与 `used` 相同 = 已跑满，且仍在增长（超额继续计数）
- 套餐到期 2027-03-03
- 本机物理网卡（自 2026-11-13 开机）：**RX 13.71 GB / TX 14.42 GB**
- ⚠️ 2026-11-27 之前 `local_*` 是「所有网卡求和」，含 Mihomo TUN / Hyper-V 的重复计数，**不能用来做增量对比**。
- 正确的增量对比从 **2026-11-27 14:27 之后**的行开始起算，建议攒 3–5 天再判断「订阅的日增量」是否与本机日流量匹配。

### 5. 任务没跑 ≠ 任务失败（账本会静默断档）

`traffic-v3.csv` 缺 **12-06、12-12、12-13、12-14、12-15**：`LastTaskResult` 一直是 `0`、
`NumberOfMissedRuns` 是 `0`、状态照样 `Ready` —— 因为「当天没跑」根本不会体现在任务结果里，
脚本也只在真跑的时候写日志。发现断档只能靠看 CSV 的日期分布：

```powershell
Import-Csv D:\me\git\clash-proc-monitor\traffic\traffic-v3.csv |
  Group-Object { $_.timestamp.Substring(0,10) } |
  ForEach-Object { '{0}  {1} 条' -f $_.Name, $_.Count }
```

要真正报警，得在脚本里加「距上一行超过 36 小时 → 非 0 退出」，这样任务的 `LastTaskResult` 才会难看。

### 6. 两条触发器会同时跑，CSV 没有锁（2026-12-16 实测）

任务和启动项**都在登录时**触发，脚本又没有互斥，所以两路会并发写同一个 CSV。
12-16 19:02 手动验证时撞上了：两路各写一对行，时间戳在文件里是**交错**的

```
19:02:56 trojanflare / 19:02:58 xsus
19:02:45 trojanflare /                    ; 第二路开始得早，第二行却晚 30 秒
19:03:15 xsus
```

后果是「同一天两行几乎重复」和**行序不是时间序**——`-Report` 内部会 `Sort-Object timestamp`，
所以报表不受影响；按行顺序读 CSV 的脚本会看到回退。

哪天要治：登录那条留着（`ClashTrafficSnapshot.vbs`），把任务的**登录触发器去掉**只留每日 12:00，
或者在脚本开头加一个 `New-Item` 独占锁（同一份 CSV 只能一个进程写）。**现在不改**，先记着。

## 旧路径已清空（2026-12-16）

迁移当天先留过一个转发脚本，因为计划任务指着旧路径而普通用户改不动它。
12-16 19:02 已提权改完并删除旧目录，两处触发器现在都直接指向本目录：

| 触发器 | 现指向 |
|---|---|
| 计划任务 `ClashTrafficSnapshot`（每日 12:00 + 登录） | `-File "D:\me\git\clash-proc-monitor\traffic\clash-traffic.ps1"` |
| 启动项 `ClashTrafficSnapshot.vbs` | 同上 |

`D:\me\docs\clash-traffic` 已删除，**不要**再把脚本放回 `docs`。

验证（两条路都实测过，各写一对行）：

```powershell
Start-ScheduledTask -TaskName ClashTrafficSnapshot      # LastTaskResult 应为 0
(Import-Csv .\traffic-v3.csv).Count                      # 应 +2
```

`Set-ScheduledTask` 用的就是这条（需要**管理员**，普通用户会被拒绝）：

```powershell
$a = New-ScheduledTaskAction -Execute "$env:LOCALAPPDATA\Microsoft\WindowsApps\pwsh.exe" `
  -Argument '-NoProfile -ExecutionPolicy Bypass -WindowStyle Hidden -File "D:\me\git\clash-proc-monitor\traffic\clash-traffic.ps1"'
Set-ScheduledTask -TaskName ClashTrafficSnapshot -Action $a
```
