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
| `secret.txt` | mihomo 外部控制器的 secret，纯文本一行 | 必须 |
| `setup-on-another-pc.md` | 本文件 | 可选 |

拷过去放在这两个位置即可（和旧机器保持一致，启动脚本里就是按这两个路径读的）：

```
D:\me\docs\clash-proc-monitor\mysql_app_secret.txt
D:\me\docs\traffic-monitor\secret.txt
```

> 位置不一致也行，改启动脚本里对应的路径就行。**不要把这两个密码文件提交到 git。**

---

## 1. 检查前置条件

| 检查项 | 怎么查 | 期望 |
|---|---|---|
| Clash Verge 在跑 | 任务栏有图标，能正常上网 | 是 |
| mihomo 外部控制器 | `curl.exe http://127.0.0.1:9097/version` | 返回 `401`（说明端口通、只是缺 secret）或 JSON |
| 端口 18081 空闲 | `Test-NetConnection 127.0.0.1 -Port 18081` | `TcpTestSucceeded: False` |
| 能连远端 MySQL | `Test-NetConnection 43.138.230.64 -Port 3306` | `TcpTestSucceeded: True` |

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

记下这一行的值（`config.yaml` 里也有一份，通常相同）。如果和拷过来的 `secret.txt` 不一样，
**以本机的为准**，把 `secret.txt` 改成新值。

---

## 4. 先手动跑一次（前台，方便看报错）

```powershell
cd <项目目录>

$env:MIHOMO_SECRET = (Get-Content D:\me\docs\traffic-monitor\secret.txt -Raw).Trim()
$pass = (Get-Content D:\me\docs\clash-proc-monitor\mysql_app_secret.txt -Raw).Trim()

.\clash-proc-monitor.exe `
  -listen 127.0.0.1:18081 `
  -device <新机器名> `
  -sub-file "$env:APPDATA\io.github.clash-verge-rev.clash-verge-rev\profiles.yaml" `
  -mysql-dsn "clash:$pass@tcp(43.138.230.64:3306)/clash_traffic?parseTime=true&charset=utf8mb4&timeout=5s"
```

启动日志里应该看到：

```
storage: mysql
clash-proc-monitor listening on http://127.0.0.1:18081/ (...) poll=100ms, flush=15s
```

- `storage: mysql` → DSN 生效了
- `flush=15s` → 配了 DSN 后落盘间隔自动从 60s 缩到 15s（upsert 幂等，重写不会重复计数）
- 如果 `mysql: ...` 直接退出 → 密码错 / 网络不通 / 用户无权限，按报错处理

> `<新机器名>` 用 `hostname` 的输出即可。**不要和已有机器重名**（现有设备是 `CJQ-LAPTOP`、`CJQ-HOME`），
> 同名会把两台机器的数据混成一个设备，面板里分不开。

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

新建 `%APPDATA%\Microsoft\Windows\Start Menu\Programs\Startup\ClashProcMonitor.vbs`
（路径可用 `shell:startup` 打开），内容如下，把 `<...>` 换成实际值：

```vb
Set fso = CreateObject("Scripting.FileSystemObject")
Set sh  = CreateObject("WScript.Shell")

exe  = "<项目目录>\clash-proc-monitor.exe"
prof = sh.ExpandEnvironmentStrings("%APPDATA%") & "\io.github.clash-verge-rev.clash-verge-rev\profiles.yaml"

secret    = Trim(fso.OpenTextFile("D:\me\docs\traffic-monitor\secret.txt", 1).ReadAll)
mysqlPass = Trim(fso.OpenTextFile("D:\me\docs\clash-proc-monitor\mysql_app_secret.txt", 1).ReadAll)

Set env = sh.Environment("PROCESS")
env("MIHOMO_SECRET") = secret

sh.CurrentDirectory = "<项目目录>"
sh.Run """" & exe & """" & _
       " -listen 127.0.0.1:18081" & _
       " -device <新机器名>" & _
       " -sub-file """ & prof & """" & _
       " -mysql-dsn clash:" & mysqlPass & "@tcp(43.138.230.64:3306)/clash_traffic?parseTime=true&charset=utf8mb4&timeout=5s", 0, False
```

双击这个 vbs 应该静默启动（无窗口）。重启电脑后 `curl http://127.0.0.1:18081/api/health` 仍然有响应就说明自启成功。

---

## 7. 参数速查

| 参数 | 本机取值 | 说明 |
|---|---|---|
| `-listen` | `127.0.0.1:18081` | 面板地址；8080/18080/18888 在本机被别的程序占过 |
| `-mihomo` | `http://127.0.0.1:9097` | external controller 地址 |
| `-secret` | 或环境变量 `MIHOMO_SECRET` | 环境变量优先，脚本里用环境变量 |
| `-interval` | 默认 `100ms` | **不要调大**：短连接在两次轮询之间断掉就永久丢失，3s 只能抓到 3%~10% |
| `-flush` | DSN 模式下自动 `15s` | 落盘间隔 |
| `-device` | 本机主机名 | 面板的「设备」维度，**必须唯一** |
| `-sub-file` | `%APPDATA%\...\profiles.yaml` | 解析当前启用的订阅名，填到 `sub` 列 |
| `-mysql-dsn` | 见上面命令 | 为空则退回本地 JSONL（`data\YYYY-MM-DD.jsonl`） |

---

## 8. 常见问题

| 现象 | 原因 / 处理 |
|---|---|
| 面板里 `proc` 全是 `unknown` | mihomo 没开 `find-process-mode: always`，或改完没重启 Clash Verge |
| 启动就退出，日志 `mysql: ...` | 密码文件里有换行/空格没 trim；或出站到 3306 被防火墙/代理拦了 |
| `storage: jsonl` | `-mysql-dsn` 没传进去（vbs 里引号拼错、密码为空） |
| 面板能开但没数据 | `/api/health` 看 `sub` 是否为空；再看 mihomo 的 `/connections` 是否真在跑流量 |
| 两台机器在面板里合成一个 | 两台用了同一个 `-device`，改掉其中一台后重启 |
| 改了 `web/index.html` 没变化 | 页面是 `//go:embed` 进 exe 的，必须重新 `go build` 并重启；Windows 上 exe 被占用会编译失败，先 `Stop-Process -Name clash-proc-monitor` |
| 18081 打不开 | 进程没起来；或面板只监听 `127.0.0.1`，不能从局域网别的机器访问（设计如此，没有鉴权） |

---

## 9. 安全提醒

- `mysql_app_secret.txt` / `secret.txt` 都是**明文密码**，放在本机任意可读位置，别放网盘、别提交 git（`.gitignore` 已忽略 `data/`、`*.log`，但没忽略 docs 下的这两个文件，注意别放进仓库目录）
- 远端 MySQL 的 3306 是公网可达的，账号是 `clash@'%'`；有条件的话在云安全组限制来源 IP，或走 SSH 隧道
- 面板无鉴权，只监听 `127.0.0.1`；确需远程查看时再考虑 `-listen 0.0.0.0:18081` + 防火墙/内网访问控制
