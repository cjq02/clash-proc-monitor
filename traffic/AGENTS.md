# AGENTS.md — clash-traffic

给在新会话里接手这个目录的 AI / 人看的上下文。

## 这是什么

一套「Clash 订阅流量每日快照」工具。用 PowerShell 读取 Clash Verge 的 `profiles.yaml` 拿到订阅地址，请求订阅 URL 并解析 `subscription-userinfo` 响应头，把 `upload/download/used/total/expire` 追加到 CSV，用于统计每天/每月的流量增量。

建立于 2026-11-24，2026-11-27 迁到本目录。

## 关键路径

| 用途 | 路径 |
|---|---|
| 脚本 | `D:\me\git\clash-proc-monitor\traffic\clash-traffic.ps1` |
| 数据 | `D:\me\git\clash-proc-monitor\traffic\traffic-v3.csv`（当前；`traffic-v2.csv` = v2 归档，`traffic.csv` = v1 归档） |
| 日志 | `D:\me\git\clash-proc-monitor\traffic\traffic.log` |
| 计划任务 | `ClashTrafficSnapshot`（每天 12:00 + 登录触发，允许电池、错过补跑） |
| 开机兜底 | `%APPDATA%\Microsoft\Windows\Start Menu\Programs\Startup\ClashTrafficSnapshot.vbs` |
| Clash 配置源 | `%APPDATA%\io.github.clash-verge-rev.clash-verge-rev\profiles.yaml` |

## 常用命令

```powershell
# 抓一次快照
pwsh -NoProfile -ExecutionPolicy Bypass -File "D:\me\git\clash-proc-monitor\traffic\clash-traffic.ps1"

# 看报表（每个订阅：首末记录、增量、最近 10 条）
pwsh -NoProfile -ExecutionPolicy Bypass -File "D:\me\git\clash-proc-monitor\traffic\clash-traffic.ps1" -Report

# 手动触发计划任务
schtasks /run /tn ClashTrafficSnapshot

# 查看任务上次结果（0 = 成功；2147946720 = 0x800710E0 被条件拒绝）
Get-ScheduledTaskInfo -TaskName ClashTrafficSnapshot
```

## 实现要点（改脚本前先看）

1. **订阅地址来源**：解析 `profiles.yaml`，只取带 `url:` 的 `remote` 条目；`name:` 作为 profile 名（改名会分裂历史）。
2. **取数**：`curl.exe -s -o NUL -D - -A clash-verge/v2.5.10 <url>`，从响应头正则提取 `upload/download/used/total/expire`。
3. **回退**：直连失败会再用 `--proxy http://127.0.0.1:7897` 试一次；仍失败则用 `profiles.yaml` 里的缓存值，并把 `source` 标成 `cached`。
4. **单位**：GiB（除以 1073741824），保留 3 位小数。
5. **本机流量**：先 `Get-NetAdapter | Where HardwareInterface` 取物理网卡名，再只累加这些网卡的 `Get-NetAdapterStatistics`。**不要**对所有网卡求和 —— Mihomo TUN / Hyper-V 会让代理流量被计两次（2026-11-27 已修）。仍是「自开机以来」的计数，不能按自然月切。
6. **代理流量**：`proxy_rx_gb` / `proxy_tx_gb` 取自 Mihomo TUN 网卡（`Name -eq 'Mihomo'` 或 `InterfaceDescription` 含 `Meta Tunnel`/`TUN`）。走代理的流量必经 TUN，所以这组数 ≈ 本机代理用量；TUN 重建会归零。
7. **当前启用订阅**：`active_profile` 来自 `profiles.yaml` 顶部的 `current: <uid>`，再映射到该 uid 的 `name`。`proxy_*` 是所有订阅**合计**的代理流量，必须结合 `active_profile` 才能判断流量归属哪条订阅。
8. **CSV 写入**：文件不存在则 `Export-Csv` 建表头，存在则 `-Append`；编码 UTF8。**加列必须新建文件**（v1 → v2 → v3 就是这么做的），否则 `-Append` 不会改表头，旧行会错位。
9. **脚本必须保持纯 ASCII**：脚本仍可能被 5.1 兜底执行，而 Windows PowerShell 5.1 读取无 BOM 的 UTF-8 会把中文读坏（历史踩过坑）。
10. **默认 PS 7，兼容 5.1**：计划任务和开机自启项都指向 `pwsh.exe`（PowerShell 7）；写法上仍避免只用 PS7 的语法（例如 `|` 开头的续行，那是 PS7 才有的），保证在没有 pwsh 的机器上回退到 5.1 也能跑。

## 已知坑

- 任务被条件拒绝（`0x800710E0`）：检查 `DisallowStartIfOnBatteries`、`StartWhenAvailable`。修改任务需要管理员权限。
- `XSUS` 订阅地址 `xss1.vhnohi.cn` 拉不到，一直是 `cached`，数值停留在 2026-08-19。
- 订阅返回的 `total` 有可能等于 `used`，表示已用满，不代表额度就是这么多。
- `used` 是账号级汇总，无法拆出单机用量；只能用 `local_rx_gb`/`local_tx_gb` 做对照。

## 待办 / 可改进

- [ ] `-Report` 目前只打印，不汇总「本月」增量；可按自然月切片统计。
- [ ] 增加按天去重（同一天多次触发只保留最后一条）或按天聚合输出。
- [ ] XSUS 订阅地址更新后验证 `source=live`。
