# clash-proc-monitor

按**进程**维度看 Clash / mihomo 的流量消耗。

现有工具（如 [zhf883680/clash-traffic-monitor](https://github.com/zhf883680/clash-traffic-monitor)）大多按域名、IP、节点、规则聚合，恰好缺了「到底是哪个程序在吃流量」。本项目就是补这个缺口：直接读 mihomo 的 `/connections`，把每条连接归到发起它的进程上。

```
进程             上传        下载        合计
opencode.exe    6.89 MB     1.65 MB     8.55 MB
msedge.exe      341.4 KB    406.6 KB    748.0 KB
Telegram.exe    6.3 KB      35.9 KB     42.2 KB
```

## 特性

- **进程维度**：直接显示 `opencode.exe` / `msedge.exe` 这类进程名，而不是一串域名
- **设备 / 订阅 过滤**：设备多选、订阅单选下拉，默认选中本机设备与当前订阅；表格按维度聚合，点行继续下钻，面包屑可回退
- **视图可分享 / 刷新不丢**：当前层、时间范围、维度、是否排除直连都写进地址栏（`?r=month&dim=proc&path=[...]`），刷新或换标签页都保持原样
- **多维度切换**：进程 / 域名 / 规则 / 节点 / IP / 按天 / 按周 / 按月（时间桶维度查全部历史，自动隐藏时间范围）
- **多设备汇总**：每台机器一个 agent，数据写进同一个 MySQL，面板用设备多选 / 订阅单选筛选后汇总看
- **点击下钻**：点某个进程，直接看它访问了哪些域名；点域名又能看是哪些进程在用
- **默认只看订阅流量**：面板默认过滤掉 `DIRECT` 直连（mihomo 每条连接都带出口链），一键可切回「含直连」
- **倍率折算**：识别节点名里的「倍率:X」（如 `新加坡-PRO-FW-SG1-流量倍率:1`），表格卡头一键切换「按倍率折算」，`DIRECT` 始终 1x
- **CSV 导出**：当前视图一键导出（带 BOM，Excel 直接打开）
- **零依赖**：只用 Go 标准库，`go build` 出单个 exe（约 9 MB），不需要 CGO、不需要数据库
- **内嵌 Web UI**：单页，起服务后浏览器直接看
- **增量聚合**：按连接 id 记录上次计数，只累加增量，连接关闭后不会重复计算
- **分钟级落盘**：JSONL 按天存；查询时内存 + 历史文件合并，最多可回溯到磁盘上所有日期

## 前置条件

mihomo 必须能返回进程名，也就是要开启 `find-process-mode`。在 Clash Verge 里编辑**全局扩展配置 / Merge**（`profiles/Merge.yaml`），加一行：

```yaml
find-process-mode: always
```

然后**重启 Clash Verge**（只存文件不重启不生效），并开启外部控制器：

```yaml
# verge.yaml
enable_external_controller: true
```

> 验证：`curl -H "Authorization: Bearer <secret>" http://127.0.0.1:9097/connections`，看 `metadata.process` 是否有值。

## 快速开始

```bash
git clone https://github.com/cjq02/clash-proc-monitor.git
cd clash-proc-monitor
go build -o clash-proc-monitor.exe .
```

运行（PowerShell 7 `pwsh`；只有 5.1 的机器把 `pwsh` 换成 `powershell` 也能跑）：

```powershell
# 方式 1：.env（推荐日常用；变量名是 CPM_ + 参数名大写，模板见 .env.example）
Copy-Item .env.example .env    # 改里面的 MIHOMO_SECRET / CPM_DEVICE 等
.\clash-proc-monitor.exe       # 默认读工作目录的 .env，-env-file 可改路径

# 方式 2：密钥放环境变量
$env:MIHOMO_SECRET = "你的secret"
.\clash-proc-monitor.exe

# 方式 3：全部走参数
.\clash-proc-monitor.exe -mihomo http://127.0.0.1:9097 -secret "你的secret" -listen 127.0.0.1:18081
```

打开 <http://127.0.0.1:18081/>。

## 参数

| 参数 | 默认值 | 说明 |
|---|---|---|
| `-env-file` | `.env` | 启动时读取的 dotenv 文件；传空串 `-env-file ""` 可禁用 |
| `-listen` | `127.0.0.1:18081` | Web 面板监听地址 |
| `-mihomo` | `http://127.0.0.1:9097` | mihomo 外部控制器地址 |
| `-secret` | `$MIHOMO_SECRET` | Bearer Token |
| `-interval` | `100ms` | 轮询间隔。越短越不容易漏掉短连接（实测 3s ≈ 只抓到 3~10%，100ms ≈ 88~93%，50ms ≈ 99%，代价约 2%~5% 单核 CPU） |
| `-flush` | `1m` | 落盘间隔 |
| `-retain` | `48h` | 内存保留时长（JSONL 模式下查询范围上限） |
| `-data` | `data` | JSONL 数据目录（不配 MySQL 时使用） |
| `-device` | 主机名 | 上报的设备名，用于多设备区分 |
| `-sub-file` | 空 | Clash Verge 的 `profiles.yaml` 路径，用来识别当前订阅、读取订阅链接和总额度 |
| `-sub-poll` | `5m` | 直接请求订阅链接读取实时 `subscription-userinfo` 的间隔；`0` 关闭（退回 Clash Verge 更新订阅时写入的值） |
| `-mysql-dsn` | 空 | MySQL DSN，填了就改用 MySQL 存储（见下） |
| `-quota` | 空 | 月度额度（`500GB` / `1.5TB`，二进制单位），仅在没有订阅信息时作为面板额度行的回退 |
| `-reset-tz` | `local` | 额度重置边界的时区：`local` / `UTC` / IANA 名称（如 `Asia/Shanghai`）。机场按 UTC 结算时填 `UTC` |

**配置优先级：命令行参数 > 环境变量 / `.env` > 内置默认值。**每个参数都有同名环境变量，规则是 `CPM_` + 参数名大写、`-` 换成 `_`（`-mysql-dsn` → `CPM_MYSQL_DSN`，`-sub-file` → `CPM_SUB_FILE`）；`-secret` 额外兼容老名字 `MIHOMO_SECRET`。

`.env` 是 dotenv（`KEY=VALUE`，`#` 注释，可带 `export `，值两侧引号会被去掉），只填空位——**已经 export 的变量不会被文件覆盖**，所以 `.env` 适合当默认值、临时测试再用参数盖掉。值按字面量处理，没有 `%APPDATA%` / `$HOME` 展开，路径请写绝对路径。`.env` 已在 `.gitignore` 里，模板是 `.env.example`。

## HTTP API

| 接口 | 说明 |
|---|---|
| `GET /api/health` | 存活检查（含内存窗口起点 `memory_cutoff`、`quota`、`reset_tz`、配置的订阅名列表 `subs`） |
| `GET /api/rules` | 直连规则同步：读仓库里的 `docs/direct-rules.yaml`（`-rules-file` 可改路径），与本机 Clash Verge 的 `prepend` 规则对比，返回 `standard`（含 `note`）、`local`、`missing`（标准里有、本机没配）、`extra`（本机有、标准里没有）；文件每次请求都重读，`git pull` 后无需重编译 |
| `GET /api/quota?f_sub=&f_device=` | 当前计费周期的已用量 `used` 与周期边界（`start`/`end`/`prev_start`）；`used` 只算代理流量、按倍率折算，并跟随 `f_device` / `f_sub` 过滤（都不给时是全部设备合计），`start`/`end` 不受设备影响；`sub_total`/`sub_used`/`sub_updated`/`sub_live` 来自订阅链接的 `subscription-userinfo`（定时直读，失败退回 profiles.yaml），用于显示总额度与剩余 |
| `GET /api/aggregate?start=&end=&dimension=&limit=` | 按维度聚合 |
| `GET /api/series?start=&end=&step=&limit=&dim=` | 时间序列：按 `step` 秒分桶（空桶也返回），给面板柱状图用；每桶带 `up`/`down` 和仅代理的 `proxy_up`/`proxy_down`，`dim=proc|host|rule|chain|ip` 时再带 `segs`（该维度值的分段，最多 8 段 + 「其他」） |
| `GET /api/drill?start=&end=&primary=&value=&secondary=&limit=` | 下钻：先按 primary=value 过滤，再按 secondary 聚合 |
| `GET /api/export?start=&end=&dimension=&primary=&value=` | 导出 CSV |

- `start` / `end`：Unix 时间戳，秒或毫秒都支持（毫秒会自动折算）
- `dimension` / `primary` / `secondary`：`proc` / `host` / `rule` / `chain` / `ip` / `day` / `week` / `month`（后三个是时间桶，按本地日历或 `-reset-tz` 折算）
- `exclude_direct=1`：只统计走代理的流量（排除 `DIRECT`）。**API 默认包含直连，面板默认排除**
- `weighted=1`：按节点名里的「倍率:X」折算上传/下载（CSV 导出同样生效）；取不到倍率按 1x
- 任意过滤：`f_device=`、`f_sub=`、`f_proc=`、`f_host=`、`f_rule=`、`f_chain=`、`f_ip=`、`f_day=`、`f_week=`、`f_month=`，可叠加；`f_device=` 可重复出现表示多选（`col IN (...)`）

```bash
# 某台设备、某条订阅下的进程排行
curl "http://127.0.0.1:18081/api/aggregate?start=...&end=...&dimension=proc&exclude_direct=1&f_device=CJQ-LAPTOP&f_sub=trojanflare"
```
- 返回：`{upload, download, total, truncated, items:[{label, upload, download, total, minutes}]}`

例子：

```bash
# 进程维度，最近 1 小时
curl "http://127.0.0.1:18081/api/aggregate?start=$(( $(date +%s) - 3600 ))&end=$(date +%s)&dimension=proc"

# opencode.exe 访问了哪些域名
curl "http://127.0.0.1:18081/api/drill?start=...&end=...&primary=proc&value=opencode.exe&secondary=host"
```

## 多设备 / 云存储（MySQL）

多台电脑（后续还有手机）要汇总到一处时，用 MySQL 代替本地 JSONL。

**第一步：建库建表**

```bash
mysql -uroot -p < schema.sql
```

`schema.sql` 会创建 `clash_traffic` 库、`clash` 用户和 `traffic_minute` 表（按 `device`、`sub`、`proc` 分维度，主键是这些字段的 SHA1，便于 `ON DUPLICATE KEY UPDATE` 幂等写入）。

**第二步：每台机器用 DSN 启动**

推荐走 SSH 隧道（库的 3306 不用对公网开放）：先在本机 `~/.ssh/config` 里配好服务器的别名（下文用 `cjq.tencent`），然后

```powershell
# 常驻隧道 127.0.0.1:13360 -> cjq.tencent:3306，断线 5 秒重连
# Windows 上用 Startup 里的 ClashProcMonitorTunnel.vbs 拉起（建计划任务要管理员）
wscript "$env:APPDATA\Microsoft\Windows\Start Menu\Programs\Startup\ClashProcMonitorTunnel.vbs"

.\clash-proc-monitor.exe `
  -device CJQ-LAPTOP `
  -sub-file "$env:APPDATA\io.github.clash-verge-rev.clash-verge-rev\profiles.yaml" `
  -mysql-dsn "clash:<password>@tcp(127.0.0.1:13360)/clash_traffic?parseTime=true&charset=utf8mb4&timeout=5s"
```

隧道就是一条 `ssh -N -L 127.0.0.1:13360:127.0.0.1:3306 cjq.tencent`，和 `opencode-go-analysis` 的 systemd 单元等价（`ServerAliveInterval=30` + 退出后 5 秒重连）。本地端口用 13360 而不是 3306，避免本机 Docker / 其它 MySQL 抢端口。

**直连方式**（3306 对公网开放时）也可以，把上文的 `127.0.0.1:13360` 换成 `<host>:3306` 即可；公网暴露记得强密码 + 安全组限源 IP。

配了 DSN 之后：

- 落盘间隔默认从 60s 缩到 **15s**（写库是 upsert，重写不会重复计数）
- 查询**直接走 MySQL**，所以任意设备打开面板看到的都是全量数据
- 面板上的「设备」「订阅」维度就是靠这两列区分的

**字段说明**

| 字段 | 含义 |
|---|---|
| `device` | agent 所在机器（`-device`，默认主机名） |
| `sub` | 抓取时 Clash Verge 正在启用的订阅（`-sub-file` 解析 `current`） |
| `proc` | 发起连接的进程 |
| `chain` | `DIRECT` 或出口节点名 |

> ⚠️ `sub` 是**采集时刻**的标签：如果你在一个分钟桶内切换了订阅，那个桶会按当时的值落库，不会追溯改写。

## 数据文件（本地模式）

```
data/2026-11-27.jsonl
```

每行一个分钟级桶：

```json
{"t":1795767060,"proc":"msedge.exe","host":"api.binance.com","rule":"match","chain":"节点","ip":"1.2.3.4","up":1024,"down":20480}
```

查询时会自动合并两段数据：

- 最近 `-retain`（默认 48 小时）：来自内存
- 更早的部分：按日期读取 `data/*.jsonl`

所以只要文件还在，历史就能查（受 `limit` 保护，超过 200 万行会标记 `truncated`）。

> 注意：内存里的桶每 `-flush` 也会追加进 JSONL，但查询按「内存窗口」切开，不会重复计数。

## 实现要点

1. 每 `-interval` 拉一次 `/connections`，按连接 id 记 `upload/download` 的上次值，只累加增量；启动后的第一轮只登记基线，不把启动前就存在的连接的累计值算进来
2. 负增量（计数器重置）按 0 处理，避免数据被拉低
3. 聚合键：`分钟 + 进程 + 域名 + 规则 + 节点 + IP`
4. 每 `-flush` 把当前所有桶追加写入 `data/YYYY-MM-DD.jsonl`，并清理超过 `-retain` 的桶
5. `process` 为空时归到 `unknown`（常见于内核 UDP、系统服务发起的连接）

## 开机自启（Windows）

`scripts/run-monitor.vbs` 是一个无窗口启动器：读环境变量（没有则弹框输入），然后拉起 exe。

```vbscript
' 需要固定 secret 时，把这一行取消注释并填上
' env("MIHOMO_SECRET") = "your-secret"
```

把这个文件（或副本）放进启动目录：

```
%APPDATA%\Microsoft\Windows\Start Menu\Programs\Startup\
```

## 发布 / CI

- `.github/workflows/ci.yml`：push / PR 时跑 `go vet` + `go build`
- `.github/workflows/release.yml`：打 `v*` 标签时交叉编译 Windows / Linux (amd64, arm64) / macOS (arm64)，自动发布 Release

```bash
git tag v0.1.0 && git push origin v0.1.0
```

## 已知限制

- 进程名依赖 mihomo 的 `find-process-mode`，关闭时全是 `unknown`
- JSONL 模式的早期历史靠文件回读，数据量大时查询会变慢（有 200 万行上限保护）；MySQL 模式没有这个问题
- 引入 MySQL 后不再是「零依赖」，多了一个 `go-sql-driver/mysql`（纯 Go，仍然不需要 CGO）
- MySQL 若监听公网 3306，请务必用强密码 + 云安全组限制来源 IP；条件允许建议走 SSH 隧道或开启 TLS
- 每轮轮询之间的字节会漏计（连接在两次轮询之间关闭时），长连接基本无损耗
- 只统计**走代理**的连接，DIRECT 的流量不在 mihomo 的 `/connections` 里

## traffic/（订阅流量账本，2026-12-16 从 `D:\me\docs` 迁入）

`traffic/` 是同一件事的**历史侧**：每天一条快照记各订阅的累计用量 + 本机物理网卡 / Mihomo TUN 计数器，
`traffic-v3.csv` 就是账本。看「现在用了多少、还剩多少」用上面的 `/api/quota`（实时）；
看「这两天涨了多少、是不是本机吃的」用这里的 CSV（有历史，能算增量）。

```powershell
pwsh -NoProfile -File traffic\clash-traffic.ps1 -Report      # 或双击 traffic\report.cmd
```

由计划任务 `ClashTrafficSnapshot`（每日 12:00 + 登录）+ 启动项 `ClashTrafficSnapshot.vbs` 拉起，
两者都已指向 `traffic\clash-traffic.ps1`（原 `D:\me\docs\clash-traffic` 已于 12-16 删除）。
已知问题见 `traffic/README.md`：**任务没跑 ≠ 任务失败**，账本断档不会体现在 `LastTaskResult` 里。

## License

MIT
