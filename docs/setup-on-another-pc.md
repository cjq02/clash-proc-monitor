# 在另一台电脑上部署 clash-proc-monitor（写入同一个远程 MySQL）

> 这份文档给**第二台及以后的电脑**用。目标是：本机采集 Clash 流量，写进已有的远程库
> `43.138.230.64/clash_traffic`，面板按「设备」维度汇总所有机器。
>
> **远端数据库不需要改动**：库、表 `traffic_minute`、`clash@'%'` 用户和授权都已在服务器上建好
> （见项目里的 `schema.sql`，只在那台服务器上跑过一次）。

---

## 0. 需要从旧电脑拷过来的东西

| 文件 | 说明 | 是否必须 |
|---|---|---|
| `clash-proc-monitor.exe` | 已编译好的单文件程序（Windows amd64） | 必须（或在目标机器自己 `go build`） |
| `mysql_app_secret.txt` | 格式：`clash` 用户的 MySQL 密码，纯文本一行 | 必须 |
| `mihomo_secret.txt` | mihomo 外部控制器的 secret，纯文本一行 | 必须 |
| `mysql-tunnel.ps1` | SSH 隧道脚本（`autostart\` 目录，ASCII-only，别加中文注释） | 必须 |
| `ClashProcMonitorTunnel.vbs` | Startup 里拉起隧道的启动项 | 必须 |
| `setup-on-another-pc.md` | 本文件 | 可选 |

拷过去放在这两个位置即可（和现役机器保持一致，第 4 步生成 `.env` 时按这两个路径读）：

```
D:\me\docs\clash-proc-monitor\mysql_app_secret.txt
D:\me\docs\clash-proc-monitor\mihomo_secret.txt
```

> 位置不一致也行，改第 4 步里的路径就行。**不要把这两个密码文件提交到 git。**
> 生成出来的 `clash-monitor.env` 同样含明文密码，放在仓库外、别进 git。

---

## 1. 检查前置条件

| 检查项 | 怎么查 | 期望 |
|---|---|---|
| Clash Verge 在跑 | 任务栏有图标，能正常上网 | 是 |
| mihomo 外部控制器 | `curl.exe http://127.0.0.1:9097/version` | 返回 `401`（说明端口通、只是缺 secret）或 JSON |
| 端口 18081 空闲 | `Test-NetConnection 127.0.0.1 -Port 18081` | `TcpTestSucceeded: False` |
| 端口 13360 空闲 | `Test-NetConnection 127.0.0.1 -Port 13360` | `TcpTestSucceeded: False`（被占就改隧道脚本里的 `-Port` 和 DSN） |
| 能 SSH 到服务器 | `ssh -o BatchMode=yes cjq.tencent hostname` | 输出主机名（`~/.ssh/config` 里要有 `cjq.tencent`，密钥免密） |

如果 9097 连不上：Clash Verge → 设置里确认外部控制器已开启；端口不是 9097 的话，启动时加 `-mihomo http://127.0.0.1:<端口>`。

---

## 2. 打开 mihomo 的进程识别（不做的话 proc 全是 unknown）

Clash Verge → 配置 → 全局 Merge（`profiles/Merge.yaml`）里加：

```yaml
find-process-mode: always
enable-external-controller: true
```

改完**必须重启 Clash Verge**，运行时配置是启动时生成的，光改文件不生效。

---

## 3. 取本机 mihomo secret

```powershell
Select-String -Path "$env:APPDATA\io.github.clash-verge-rev.clash-verge-rev\clash-verge.yaml" -Pattern '^secret:'
```

记下这一行的值（`config.yaml` 里也有一份，通常相同）。如果和拷过来的 `mihomo_secret.txt` 不一样，
**以本机的为准**，把 `mihomo_secret.txt` 改成新值。

---

## 4. 先手动跑一次（前台，方便看报错）

先起隧道（另开一个窗口，或者后台跑）：

```powershell
# 127.0.0.1:13360 -> cjq.tencent:3306，断了自动重连
# 默认用 PowerShell 7；只有 5.1 的机器把 pwsh 换成 powershell
pwsh -NoProfile -ExecutionPolicy Bypass -File "D:\me\docs\clash-proc-monitor\autostart\mysql-tunnel.ps1"
```

再写这台的 `.env`（从仓库模板起步，路径和两台现役机器一致：仓库外、同目录、各自的值）：

```powershell
$docs = 'D:\me\docs\clash-proc-monitor'
Copy-Item '<项目目录>\.env.example' "$docs\clash-monitor.env"
notepad "$docs\clash-monitor.env"
```

至少填这四项（其余保持默认即可）：

| key | 这台的取值 |
|---|---|
| `MIHOMO_SECRET` | 本机 mihomo 的 secret（第 3 步查到的；**别抄别的机器**） |
| `CPM_DEVICE` | `hostname` 的输出，**不能和 `CJQ-LAPTOP` / `CJQ-HOME` 重名** |
| `CPM_SUB_FILE` | `C:\Users\<用户>\AppData\Roaming\io.github.clash-verge-rev.clash-verge-rev\profiles.yaml`（绝对路径，程序不做 `%APPDATA%` 展开） |
| `CPM_MYSQL_DSN` | `clash:<密码>@tcp(127.0.0.1:13360)/clash_traffic?parseTime=true&charset=utf8mb4&timeout=5s`（13360 是隧道本地端口） |

再启动：

```powershell
cd <项目目录>
.\clash-proc-monitor.exe -env-file D:\me\docs\clash-proc-monitor\clash-monitor.env
```

启动日志里应该看到：

```
env: loaded N vars from D:\me\docs\clash-proc-monitor\clash-monitor.env
storage: mysql
clash-proc-monitor listening on http://127.0.0.1:18081/ (...) poll=100ms, flush=15s
```

- `env: loaded ...` 的 N > 0 → `.env` 真读到了（没有这行 = 路径写错 / 文件不存在）
- `storage: mysql` → `CPM_MYSQL_DSN` 生效了
- `flush=15s` → 配了 DSN 后落盘间隔自动从 60s 缩到 15s（upsert 幂等，重写不会重复计数）
- 如果 `mysql: ...` 直接退出 → 密码错 / 隧道没通 / 用户无权限，按报错处理

> **`.env` 丢了不会报错**：程序会静默退回本地 JSONL（`storage: jsonl`），面板看不到历史。
> 所以自启脚本里要检查文件存在（见 6b / `docs/env-config.md`）。

---

## 5. 验证

```powershell
# 1) 自己这台的存储模式
curl.exe http://127.0.0.1:18081/api/health
# 期望 "storage":"mysql"，"device" 是新机器名

# 2) 库里能不能同时看到两台机器
$now = [DateTimeOffset]::UtcNow.ToUnixTimeSeconds()
curl.exe "http://127.0.0.1:18081/api/aggregate?start=$($now-3600)&end=$now&dimension=device"
# 期望 items 里同时有 CJQ-LAPTOP 和新机器名
```

浏览器打开 `http://127.0.0.1:18081/`，「设备」下拉里应该能看到两台机器，选「全部」就是合计。

---

## 6. 配开机自启

隧道和程序各一个启动项，都放 `%APPDATA%\Microsoft\Windows\Start Menu\Programs\Startup\`
（路径可用 `shell:startup` 打开）。

**6a. 隧道**：`ClashProcMonitorTunnel.vbs`（优先 PowerShell 7，没有就回退 5.1）

```vb
Set sh  = CreateObject("WScript.Shell")
Set fso = CreateObject("Scripting.FileSystemObject")
ps = sh.ExpandEnvironmentStrings("%LOCALAPPDATA%\Microsoft\WindowsApps\pwsh.exe")
If Not fso.FileExists(ps) Then ps = "powershell.exe"
cmd = """" & ps & """ -NoProfile -ExecutionPolicy Bypass -WindowStyle Hidden -File ""D:\me\docs\clash-proc-monitor\autostart\mysql-tunnel.ps1"""
sh.Run cmd, 0, False
```

**6b. 采集程序**：`ClashProcMonitor.vbs`，把 `<项目目录>` 换成实际值

```vb
Set sh = CreateObject("WScript.Shell")
sh.CurrentDirectory = "<项目目录>"
sh.Run """<项目目录>\clash-proc-monitor.exe"" -env-file ""D:\me\docs\clash-proc-monitor\clash-monitor.env""", 0, False
```

> 这个最简版**不检查 `.env`**：文件丢了程序会静默退回 JSONL。要更稳就照 `docs/env-config.md`
> 里 A 机的 `launch-18081.ps1`：先判断文件存在、再检查 `CPM_MYSQL_DSN` 那行、等 120s 隧道，
> 最后前台 `& $exe -env-file ...`（配计划任务时用这种，失败能被任务的重启策略兜住）。

> 两个启动项会同时拉起，隧道一般先就绪；如果程序先跑起来而 `13360` 还没通，exe 会 Ping 失败退出。
> 用计划任务那套的话，启动脚本里要像 A 机的 `launch-18081.ps1` 一样先等端口（最多 120s）。

双击这两个 vbs 应该都静默启动（无窗口）。重启后 `curl http://127.0.0.1:18081/api/health` 有响应、
`Test-NetConnection 127.0.0.1 -Port 13360` 为 True，就说明自启成功。

---

## 7. 参数速查

下面这些值现在都写在 `clash-monitor.env` 里（变量名 = `CPM_` + 参数名大写、`-` → `_`），
启动脚本只传 `-env-file`。临时调试时命令行参数仍然优先。

| 参数 | `.env` 变量 | 本机取值 | 说明 |
|---|---|---|---|
| `-env-file` | — | `D:\me\docs\clash-proc-monitor\clash-monitor.env` | 唯一要传的命令行参数；`-env-file ""` 禁用 |
| `-listen` | `CPM_LISTEN` | `127.0.0.1:18081` | 面板地址；8080/18080 在本机被别的程序占过（18888 是已下线的旧面板，别用） |
| `-mihomo` | `CPM_MIHOMO` | `http://127.0.0.1:9097` | external controller 地址 |
| `-secret` | `MIHOMO_SECRET`（兼容老名字） | 本机 secret | 写在 `.env` 里 |
| `-interval` | `CPM_INTERVAL` | 默认 `100ms` | **不要调大**：短连接在两次轮询之间断掉就永久丢失，3s 只能抓到 3%~10% |
| `-flush` | `CPM_FLUSH` | DSN 模式下自动 `15s` | 落盘间隔 |
| `-device` | `CPM_DEVICE` | 本机主机名 | 面板的「设备」维度，**必须唯一** |
| `-sub-file` | `CPM_SUB_FILE` | `C:\Users\<用户>\AppData\Roaming\...\profiles.yaml` | 解析当前启用的订阅名，填到 `sub` 列；写绝对路径 |
| `-mysql-dsn` | `CPM_MYSQL_DSN` | `127.0.0.1:13360`（隧道） | 为空则退回本地 JSONL（`data\YYYY-MM-DD.jsonl`） |

---

## 8. 常见问题

| 现象 | 原因 / 处理 |
|---|---|
| 面板里 `proc` 全是 `unknown` | mihomo 没开 `find-process-mode: always`，或改完没重启 Clash Verge |
| 启动就退出，日志 `mysql: ...` | 密码文件里有换行/空格没 trim；或**隧道没起来**（先 `Test-NetConnection 127.0.0.1 -Port 13360`，看 `autostart\mysql-tunnel.log`）；或账号无权限 |
| `storage: jsonl` | `.env` 没被读到：`-env-file` 路径写错、文件不存在、或里面没有 `CPM_MYSQL_DSN`（程序不会报错，直接退回本地模式） |
| 面板能开但没数据 | `/api/health` 看 `sub` 是否为空；再看 mihomo 的 `/connections` 是否真在跑流量 |
| 两台机器在面板里合成一个 | 两台用了同一个 `-device`，改掉其中一台后重启 |
| 改了 `web/index.html` 没变化 | 页面是 `//go:embed` 进 exe 的，必须重新 `go build` 并重启；Windows 上 exe 被占用会编译失败，先 `Stop-Process -Name clash-proc-monitor` |
| 18081 打不开 | 进程没起来；或面板只监听 `127.0.0.1`，不能从局域网别的机器访问（设计如此，没有鉴权） |

> 还有一件事不在这份文档里：**Clash Verge 的直连规则**（省额度用，比如 JetBrains 插件市场、`opencode.ai`）。
> 每台机器、每个订阅都要单独配，步骤见 `docs/clash-direct-rules.md`。

---

## 9. 安全提醒

- `mysql_app_secret.txt` / `mihomo_secret.txt` 都是**明文密码**，放在本机任意可读位置，别放网盘、别提交 git（`.gitignore` 已忽略 `data/`、`*.log`，但没忽略 docs 下的这两个文件，注意别放进仓库目录）
- 远端 MySQL 的 3306 是公网可达的，账号是 `clash@'%'`；有条件的话在云安全组限制来源 IP，或走 SSH 隧道
- 面板无鉴权，只监听 `127.0.0.1`；确需远程查看时再考虑 `-listen 0.0.0.0:18081` + 防火墙/内网访问控制
