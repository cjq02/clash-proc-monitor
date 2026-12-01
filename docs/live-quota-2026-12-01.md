# 订阅额度实时读取：部署提醒（2026-12-01）

记录 2026-12-01 做「总额度 / 剩余额度」时留下的运维提醒，给另一台机器接手时照着做。

> 2026-12-01 全天另一台机器（CJQ-HOME）需要做的完整清单见 `docs/b-machine-todo-2026-12-01.md`，本文只讲额度这一块。

## 背景

- Clash Verge 的 `profiles.yaml` 里 `items[].extra` 带 `upload` / `download` / `total` / `expire`，但它只在 **Verge 更新订阅时**写入，数据会过期。
- 2026-12-01 实测：同一时刻 Clash 缓存的 trojanflare 已用量是 `241547792`（≈230 MB），直接请求订阅链接读到的 `subscription-userinfo` 是 `771427445`（≈736 MB），差 500 多 MB。
- 因此现在由监控程序每 5 分钟直接 GET 订阅链接读响应头（`subscription-userinfo`），不再依赖 Verge 是否更新过订阅。
- 面板额度行显示「总额度 · 剩余 · 已用 · 额度更新于（实时/Verge）」。若实时读取失败会退回 Clash 缓存，标签变成「（Verge）」。

## 提醒 1：B 机（CJQ-HOME）必须配 `CPM_SUB_FILE`

A 机（CJQ-LAPTOP）的仓库根 `.env` 里已经有：

```dotenv
CPM_SUB_FILE=C:\Users\Lenovo\AppData\Roaming\io.github.clash-verge-rev.clash-verge-rev\profiles.yaml
```

**B 机的环境文件目前没有这一项**，所以 B 机的面板不会显示额度行。要在 B 机自己那份环境文件（当前仍叫 `D:\me\docs\clash-proc-monitor\clash-monitor.env`，待统一为 `.env`）里加：

```dotenv
CPM_SUB_FILE=<B 机 Clash Verge 的 profiles.yaml 绝对路径>
```

定位方式（在 B 机上跑）：

```powershell
Get-ChildItem "$env:APPDATA" -Directory -Force |
  Where-Object { $_.Name -match 'clash-verge' } |
  ForEach-Object { Join-Path $_.FullName 'profiles.yaml' } |
  Where-Object { Test-Path $_ }
```

改完必须**重启计划任务 `clash-proc-monitor`** 才生效；验证：

```powershell
curl.exe "http://127.0.0.1:18081/api/quota"
```

返回里应有 `sub_total > 0`、`sub_name` 为实际订阅名；`sub_live: true` 表示实时头读取成功。
注意：别把 A 机的 `.env` 整份拷到 B 机——`device` / `secret` / DSN 端口 / `sub-file` 路径四项都不同。

## 提醒 2：实时读取会对订阅站发请求

- 参数 `-sub-poll` / 环境变量 `CPM_SUB_POLL`，默认 `5m`（每个订阅每 5 分钟一次 GET，只取响应头、立刻关 body）；设 `0` 关闭并退回 Clash 缓存。
- 如果订阅站限频或不想产生这些请求，把 `CPM_SUB_POLL=0` 写进各自环境文件并重启任务。
- 请求是**直连**发出的（和 Verge 的 `with_proxy: false` 一致），不走 Clash 代理。某些网络下订阅域名直连不通会失败，此时面板仍显示缓存值，标签是「（Verge）」，不算故障。
- 订阅 URL 里带 token：**不许把它或底层 HTTP 错误写进日志，也不放进任何 API 返回**。

## 提醒 3：改动 `web/index.html` 要重编译

页面是 `//go:embed` 进二进制的。改了前端不重编 / 不重启就还是旧页面，而且 Windows 上正在运行的 exe 会锁文件：

```powershell
Stop-ScheduledTask -TaskName ClashProcMonitorAutostart
Get-Process clash-proc-monitor -ErrorAction SilentlyContinue | Stop-Process -Force
go build -trimpath -o clash-proc-monitor.exe .
Start-ScheduledTask -TaskName ClashProcMonitorAutostart
```

B 机对应的是计划任务 `clash-proc-monitor`，不是 `ClashProcMonitorAutostart`。

## 相关提交（2026-12-01）

- `5654fe1` docs: 说明额度来源与 /api/quota 新增字段
- `84a6a15` feat: 定时直读订阅链接的 subscription-userinfo，额度不再等 Clash 更新
- `f3c8ec9` docs: 说明 -sub-poll 与实时额度来源
