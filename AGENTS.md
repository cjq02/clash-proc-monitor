# AGENTS.md — clash-proc-monitor

给接手这个仓库的 AI / 人看的上下文。

## 这是什么

一个用 Go 写的单文件工具：轮询 mihomo 的 `/connections`，把每条连接的字节增量归到**发起进程**上，按分钟聚合，带一个内嵌 Web 面板。

做它的原因：现有的 clash 流量面板（如 `zhf883680/clash-traffic-monitor`）没有进程维度，而 mihomo 的 `/connections` 里其实带 `metadata.process`。

## 代码结构（就一个文件）

`main.go`：

| 部分 | 说明 |
|---|---|
| `metadata` / `conn` / `connResp` | mihomo `/connections` 的响应结构（只取用到的字段） |
| `aggregator` | 内存桶：`map[key]*stat`，`key = 分钟+设备+订阅+进程+域名+规则+节点+IP`；`seen` 记录每个连接 id 的上次计数用于算增量；`dirty` 标记待落盘的桶 |
| `jsonlStore` | 本地模式：按天追加 JSONL；读取时按 key 去重（后写覆盖） |
| `mysqlStore` | 云端模式：批量 `INSERT ... ON DUPLICATE KEY UPDATE`，查询用 SQL `GROUP BY` |
| `subResolver` | 读 Clash Verge `profiles.yaml` 的 `current`，映射成订阅名，30 秒缓存 |
| `mihomo` | 极简 HTTP 客户端（Bearer 认证） |
| `envName` / `loadEnvFile` / `applyEnvDefaults` | `.env` / `CPM_*` 配置：flag 没给的参数从环境变量补（见关键实现细节 7） |
| `main` | 参数解析、轮询 goroutine、落盘 goroutine、HTTP 路由 |
| `web/index.html` | 内嵌面板（`//go:embed`） |
| `web/favicon.ico` | 内嵌图标，7 个尺寸（16/24/32/48/64/128/256，PNG 压缩条目），`/favicon.ico` 带 1 天缓存 |

另有一个独立小工具 `tools/opencode-go-proxy/main.go`（同属根模块、零第三方依赖）：给 OpenCode 地区受限模型（`muse-ember-1.1` / `beam-contributor`）走代理的本机转发器，不参与主程序编译；配套 OpenCode 插件 `opencode-go-proxy` 从 `opencode.json` 的 `plugins[].options` 读取模型名单/转发器地址；详见 `docs/opencode-go-proxy.md`。

## 关键实现细节（改之前务必看）

1. **增量计算**：`seen[id]` 存上次的 `upload/download`，本次减去上次；新连接从 0 起算。
1b. **落盘只写 dirty 桶**：`ingest` 标记 `dirty`，`takeDirty()` 取走并清空，避免每轮把全量桶重复写一遍。
1c. **MySQL 用 upsert**：同一个桶多次 flush 会覆盖（`up=VALUES(up)`），所以幂等；JSONL 读取时按 key 去重达到同样效果。
1d. **MySQL 两级汇总视图（2026-12-24 加）**：`traffic_minute` 是分钟源表；`schema-rollup.sql`（由 MySQL 管理员在服务器执行一次）建 `traffic_10m` / `traffic_60m` 和视图 `traffic_all`，三表都只留 `PRIMARY(key_hash)` + `idx_ts`（2026-12-24 裁掉 `idx_ts_device/sub/proc`，库体积 762MB→418MB）。C 端 `mysqlStore.rollupLoop()` 每 2 分钟增量把已关闭的桶卷上去（10m 从 minute 卷、60m 从 10m 卷），幂等；卷完后 `-prune-minute-days`（默认 7，0 关闭）清理更早的分钟行，**前提是所有客户端都已改读 `traffic_all` 视图**（旧版客户端只查 `traffic_minute`，会看不到 7 天前历史）。视图按 `7800`（2h10m）/ `172800`（48h）切三段：近 2h10m 分钟粒度（1h 曲线 step=60s）、2h10m..48h 用 10m 桶（today/24h）、更早用 60m 桶（week/month），全部维度（含 rule/ip/chain）都保留，所以过滤、倍率、关联列、分段曲线口径与分钟表一致；所有读 SQL 走 `FROM traffic_all`，`COUNT(DISTINCT ts)` 改为 `SUM(minutes)`（汇总行的 minutes 是折叠进去的分钟条目数，因此历史「分钟数」列比精确 distinct 分钟偏大，流量/字节数完全精确）。`query()` 用窗口函数 `SUM(SUM(...)) OVER ()` 一条 SQL 同时出分组和全窗口总量，`series()` 用 `tops` CTE 一条 SQL 出 top8 分段，单次刷新少 3 条 SQL。实测本月聚合从 4.8–8.9s 降到 ~1.0s、曲线 ~0.45s、额度 ~0.6s。
2. **负增量归零**：mihomo 计数器可能因为重启归零，`dUp < 0` 时按 0 处理，否则数据会被拉低。
3. **连接消失**：从 `seen` 删除即可，已计的部分不会重复。
4. **`process` 为空**归到 `unknown`，不要报错。
5. **查询 = 内存窗口 + JSONL 历史**：`queryFn` 先按 `agg.cutoff()` 切一刀，早于窗口的部分读 `js.read()` 补，之后的内存桶补剩下的，两边拼起来再聚合；MySQL 模式则整段直接走 SQL。JSONL 路径有 200 万行上限，超了会带 `truncated`。
5b. **`day` / `week` / `month` 是时间桶伪维度**：不参与 `key`，聚合时从 `Minute` 现算（`isBucket()` 判重）。JSONL / 内存走 `labelOf` → `bucketLabel()`（`2006-01-02` / `ISOWeek()` 拼 `2026-W48` / `2006-01`）；MySQL 走 `bucketExpr()`——`ts` 加上**进程时区偏移**再按 86400 折天，天用 `CAST(... AS DATE)`、周用 `DATE_FORMAT(..., '%x-W%v')`（ISO 周，周一起算，和 Go 的 `ISOWeek()` 对齐）、月用 `'%Y-%m'`，故意不依赖 MySQL 会话时区，保证两条路径标签一致。`columnOf` 里没有它们，但 `dimOrDefault`、`parseFilters`（`f_day=` / `f_week=` / `f_month=`）、`mysqlStore.query` 都单独放行。
5c. **过滤是多值的**：`filter{Dim, Vals}`；MySQL 拼 `col IN (?,?)`，JSONL 走 `matchFilters` 逐值比对。同一个 `f_device=` 可以重复出现，别假设只有一个值。
5d. **倍率只在节点名里，且两套数同时返回**：mihomo 不提供倍率字段，只能从 `chain` 字符串里抠「倍率:X」（如 `新加坡-PRO-FW-SG1-流量倍率:1`）。MySQL 用 `multExpr`（`CASE` + `SUBSTRING_INDEX`，认半角/全角冒号，解析失败或 0 都回落到 1），JSONL / 内存用 `multiplierOf`（正则）；**两边规则必须一致**，`main_test.go` 里有对应用例。DIRECT 名字里没有倍率所以永远是 1x。2026-12-24 起面板去掉了 `weighted` 开关：`/api/aggregate`、`/api/series`、`/api/drill` 一次返回两套数——`upload/download/total`、`up/down/proxy_up/proxy_down`、段和柱的 `up/down` 都是**折算后的主口径**（排序、占比、曲线堆叠都按它），`raw_upload/raw_download/raw_total`、`raw_up/raw_down`（段也有）是**未折算的原始流量**；面板统计条/表格每格主值 + 小字原始、曲线悬停也同时显示两套，CSV 导出同时包含两套列。`up * multExpr` 是 DECIMAL，扫回 Go 前要 `CAST(ROUND(...) AS SIGNED)`。
5e. **首轮只登记基线**：`aggregator.primed`，第一次 `ingest` 只写 `seen` 不计数。否则每次重启都会把启动前存活连接的**整段累计值**当成一轮增量，总量会被顶高一大截（实测一次重启能多出几十 MB）。
5f. **采样间隔决定准确度**：`/connections` 只返回**当前存活**的连接，连接在两次轮询之间关掉就永久丢失。实测（限速 40MB 单连接 / 40×1MB 短连接）：3s 只抓到 3~10%，200ms 62%，100ms 88~93%，50ms 99%（代价 2.4% / 4.6% 单核 CPU）。所以默认 `100ms`，别随手调回 3s。长连接两种间隔都准（误差 <1%）。
6. **零外部依赖**：不要轻易引第三方库，单二进制 + 无 CGO 是这个项目的卖点。
7. **配置 = flag + 环境变量**（2026-11-30 加）：`loadEnvFile()` 读 dotenv（`KEY=VALUE`、`#` 注释、可带 `export `、去引号，**不覆盖已存在的环境变量**），`applyEnvDefaults()` 用 `flag.Visit` 找出没在命令行给的参数，再按 `CPM_<FLAG>`（`-mysql-dsn` → `CPM_MYSQL_DSN`；`-secret` 额外认 `MIHOMO_SECRET`）用 `f.Value.Set()` 填。顺序不能反：先 `flag.Parse()` 再读 `.env`（`-env-file` 要能改路径）再补默认值，所以**命令行 > 环境变量 / `.env` > 内置默认值**。`-env-file ""` 禁用。值不做 `%APPDATA%` / `$` 展开。别改成注册参数时用 `os.Getenv` 当默认值——那样 `-env-file` 就失效了（`-secret` 的旧写法是唯一例外）。

## 面板状态（web/index.html）

- 状态都在 URL 里：`picked`（维度 `proc`/`host`/`rule`/`chain`/`ip`/`day`/`week`/`month`）、`selDevice`（设备**单选**，空=全部）、`selSub`（订阅单选，**没有「全部」选项**，总是当前生效订阅）、`trail`（维度内下钻 `[{dim,value}]`）、`r`（时间范围预设，见下）、`excludeDirect`。倍率折算没有开关，恒定生效并同时显示原始流量。
- **设备 / 订阅是过滤器，不是表格层级**：两个下拉，选择后直接作用于所有查询。URL 里设备写单个 `f_device=`（后端仍支持重复的 `f_device` → `filter.Vals` → `col IN (...)`，前端 2026-11-27 改单选后只发一个；老的多选链接只认第一个值）；设备清空时写 `dev=all`，否则刷新又会套上默认值。订阅下拉 2026-12-02 起**去掉「全部订阅」**，但会列出 **profiles.yaml 里配置的全部订阅**：`/api/health` 新增 `subs`（`subResolver.names()`，只给名字、绝不输出带 token 的 URL），前端把它和 `/api/aggregate?dimension=sub` 里有流量的历史名字合并。选中当前没在用的订阅时表格为空、「XX 本月 0 B」，切回当前订阅就有数据（mihomo 一次只跑一个 profile，所以另一个订阅库里本来就没行）。老链接 `sub=all` 当成未指定，仍回落到当前订阅。
- **默认值**：首次访问且 URL 没带 `f_device` / `f_sub` 时，用 `/api/health` 的 `device` / `sub`（本机设备 + 当前订阅）填上；改过选择后以 URL 为准。订阅空值（没配 `-sub-file` 时）显示 `—`，下拉提示「没有订阅数据」。
- **「本机」/「当前」标签**：两个下拉里，`/api/health` 报的 `device` 标「本机」、`sub` 标「当前」。`loadHealth()` 在每次打开下拉时都重新取一次（切订阅后不用刷新页面），`applyDefaults()` 只在启动时拿它填默认值；某个名字在当前时间窗口没流量也会补一行，保证标签总能看见。
- `currentDim()`：顶层返回 `picked`；下钻后时间桶（`day`/`week`/`month`）→ `picked`、`host` → `proc`、其余 → `host`；`canDrill()` 是 `trail.length === 0`（2026-12-03 修）：**只允许下钻一层**，顶层行可点，点进去之后（`进程 → 域名` 或 `域名 → 进程`，含按天/周/月点进去）全是叶子。之前允许三层交叉，但第二层往后只会得到被 trail 过滤锁死的一行（如 `msedge.exe → nbstream.binance.com` 后只剩一行 msedge），再点就是重复过滤、面包屑出现两个相同项。
- **域名 / 进程维度多一列关联项**（2026-12-04 加）：`dim=host` 时「名称」后显示该域名对应的**进程**，`dim=proc` 时显示该进程对应的**域名**；多个用顿号 `、` 连接、按流量降序，过长省略、悬停看全（`msedge.exe` 的域名列表可能上百个，所以必须省略 + `title`，别把整列撑开）。后端 `aggItem.Procs` / `Hosts` 两条路径都填：MySQL 走 `relatedNames()`（`GROUP BY` 主维度列 + 关联列，空值记 `(empty)`），JSONL/内存走 `aggregate()` 的 `related[label][value]`；两边排序口径必须一致（`sortedNames()`）。名称列宽 18%，关联列 30%；其它维度不显示，空数据行的 `colspan` 跟着从 6 变 7。
- **面包屑 = 下钻过滤器**：点某项 `trail.slice(0, i)`（移除该项及之后）。别改成 `slice(0, i + 1)`，那样点最后一项是空操作。
- **时间范围是日历预设，不是滚动小时**（2026-11-30 改；2026-12-18 补 `24h`）：`rangeKey` → `r=1h|24h|today|week|month|lastmonth|30d`，默认 `month`（因为机场订阅每月 1 号重置，看「本月」才有意义）。`range()` 里 `1h` = 过去 60 分钟、`24h` = 过去 24 小时（滚动，`now - 1 天` 到 `now`，和 `1h` / `30d` 同类）、`month` = 本地 1 号 0 点到现在、`lastmonth` = 上个月整月（end 是本月 1 号 -1ms）、`today` = 本地 0 点、`week` = 本周一 0 点（和 ISO 周一致）、`30d` = 过去 30 天。老链接的 `?h=` 仍兼容（1/6→`1h`，24→`24h`，其余→`30d`），`writeState()` 只写 `r`。
- **时间桶不吃时间范围**（2026-11-30 改）：`isBucketView()`（`picked` 或 trail 里有 `day`/`week`/`month`）为真时 `range()` 返回 `{start: 0, end: now}`（全部历史），并且整个「时间范围」控件 `#range-ctl` 直接隐藏，统计条显示「全部历史」。其它维度按上面的 `r` 预设。之前那套「按天时把 hours 换算成整天数 + 置灰 1/6 小时」已经删了——同一个控件两种含义，容易被读成「按天」和「时间范围」两个互相矛盾的区间。
- **额度进度条**：总额度和剩余额度**从订阅链接实时读，不用手配 `-quota`**：`-sub-file` 指向 `profiles.yaml`，`subResolver` 解析每个 remote 项的 `name` / `url` / `extra.upload/download/total/expire`；`pollLoop(-sub-poll，默认 5m，0 关闭)` 直接 GET 订阅链接读 `subscription-userinfo` 响应头（只取头、立刻关 body），放进独立的 `live` map，`info()` 用 `updated` 较新的那个覆盖 YAML 基线——**`refresh()` 重读 YAML 不能把实时值冲掉**。实测 Clash 缓存停在 230MB 时订阅头已经是 771MB，所以别只依赖 profiles.yaml。`/api/quota` 额外返回 `sub_total` / `sub_used` / `sub_name` / `sub_updated` / `sub_expire` / `sub_live`，面板显示「总额度 · 剩余 · 已用 · 额度更新于（实时/Verge）」，本机本月用量另附在后面。**已用和「XX 本月」的数值都用 `<b>` 加粗**（和总额度/剩余一致），到期日用 `fmtTimeY()` 带年份（`YYYY-MM-DD HH:MM`），额度更新时刻仍用 `fmtTime()`（近期时间，只看月日）。`-quota` 只作为没配 `-sub-file` 时的回退；两者都没有时整行 `#s-quota` 隐藏。订阅 URL 带 token，**任何日志和 API 都不能输出它**。「XX 本月」口径是**仅代理流量 + 按倍率折算**（DIRECT 不消耗订阅），**跟随设备 / 订阅下拉过滤**（`/api/quota` 支持 `f_device` / `f_sub`；设备选「全部」时是各设备合计，`start`/`end` 边界不受设备影响）。`.quota-row` 自己写了 `display:flex`，所以必须同时有 `.quota-row[hidden] { display:none }`——否则隐藏的空行仍占一格，还会被 `.stats` 的 `row-gap: 24px` 顶出一条 24px 空白，「流量曲线」卡片看着离上面很远（2026-12-01 踩过）。「本月 / 上月」预设也优先用 `/api/quota` 的 `start` / `prev_start`，保证和额度同一边界；拿不到时回退浏览器本地月界。
- 下拉选项来自 `/api/aggregate?dimension=device|sub`，并且**跳过该维度自己的过滤**（否则选完 A 设备，菜单里就只剩 A）。「设备」下拉还额外跳过订阅过滤：设备是物理机器，不属于某个订阅（2026-11-27 加，`filtersQS` 里 `skip !== 'device'` 那句）。
- **直连规则同步弹窗（2026-12-02 加）**：控件区「直连规则」按钮打开 modal，用来两台机器对照规则。走**仓库文件方案**（不存数据库、不需要设备标识）：标准清单是仓库里的 `docs/direct-rules.yaml`，格式同 Clash Verge 规则扩展（`prepend` 一行一条，行尾 `#` 是面板说明、复制时不带）。`/api/rules` 每次请求都重读该文件（`rulesFilePath()` 默认从 exe 同级的 `docs/` 找，`-rules-file` / `CPM_RULES_FILE` 可改路径），所以清单改完 **git pull 后不用重编译、不用重启**。注意按钮和 `/api/rules` 本身是 embed 的：**B 机第一次要 `git pull` + 重编 exe + 重启任务**才能拿到这个功能，之后改清单只需 pull（见 `docs/CJQ-HOME-todo.md` 第 7 节）。本机已配规则由 `subResolver.localRules()` 扫描 `profiles.yaml` 同目录 `profiles/*.yaml` 的 `prepend` 去重得到。弹窗里 ✓ = 已配、⚠ = 标准里有但本机没配、`＋` = 本机有但标准里没有，另有「复制未配置 / 复制全部」按钮，剪贴板不可用时用 textarea 兜底。加规则的实际操作仍走 `docs/clash-direct-rules.md`（两台各改各的 profile，改完重启 Clash Verge）。
- **柱状图（2026-11-30 加，2026-12-01 改成按维度分段）**：统计条下面一张「流量曲线」，数据来自 `/api/series`（`step` 按预设选：1h=60s、24h=1800s、today=600s、week=3600s、month=14400s，后端还会按最多 1200 根兜底放大）。直接手写 SVG，不引图表库。要点：
  - 每根柱子按**当前维度**（`currentDim()`：顶层是进程，下钻后是域名…）分段堆叠，段高 = 该值在这段时间桶里的流量占比；颜色按全窗口总量排名分配（`CHART_COLORS`，同一进程在各柱子里颜色一致），最多 8 段 + 「其他」。悬停显示各段数值和百分比。
  - 直连/代理**不再分开画**（2026-12-01 按需求去掉）；`仅代理`、倍率、设备/订阅/下钻过滤照旧作用在整根柱子上。`isBucketView()`（按天/周/月）时整张卡片隐藏。
  - 「今天」只画 0:00 → 当前时刻（`chartRange(step)` 把 end 对齐到整桶，后端桶数 = (to-from)/step + 1，最后一根是进行中的桶），不再固定铺满 24 小时——否则一天里大半时间都是空白。其它预设用实际窗口；空桶也画（缺数据就是一段空白，别用直线连起来）。
  - 尖峰比中位数高 8 倍以上时**自动**切换平方根纵轴（`√ 压缩` 按钮点亮、提示里写「纵轴 √ 压缩」），否则线性；用户点一下按钮就转成手动。
  - 分段是后端算的：`/api/series?dim=proc|host|rule|chain|ip`。MySQL 先取窗口内 top 8 的维度值再 `GROUP BY b, l`（其余折成「其他」，否则 IP 维度一次几千个值）；JSONL/内存走 `foldSeries` 的同一套规则（`seriesTopLabels` / `foldSegs`），两边分段之和必须等于 `up+down`。
  - 堆叠要从下往上按 `chartRanked` 的顺序累加、用 `y(cum)` 和 `y(cum+v)` 切段，别用「总量-某段」反推（之前的直连/代理版本就在这里踩过 0 高度）。
  - 曲线卡片必须 `.card.chart-card { overflow: visible; }`：`.card` 的 `overflow-x: auto` 会把 `overflow-y` 也变成 `auto`，悬停提示框一超高卡片就冒出纵向滚动条（2026-12-01 踩过）。提示框最多列 `CHART_TIP_SEGS`（5）段，其余合并成「其余 N 项」，别让它比图还高。
  - 悬停时**提示框放在当前柱子左侧或右侧**（`#chart-tip` 不再 `translate(-50%)`，直接算 `left`），不盖住正在看的柱子；当前柱子加 `.hot` 描边 + 发光，其余 `.bar` 压暗到 `.28`（`#chart.hovering`）。`drawChart()` 开头要 `svg.classList.remove('hovering')`，否则 5 秒自动刷新时旧的 highligh 节点被 innerHTML 换掉后会留下「全暗、无高亮」状态。
- **查询加载态与计时**（2026-12-07 加）：用户动作（切维度 / 时间范围 / 设备 / 订阅 / 下钻，统一走 `applyFilters()` → `load(true)`）会立刻把顶栏圆点变成跳动的琥珀色、显示「查询中… 0.4s」实时计时，表格卡片加 `busy` 类压暗旧行并在卡片头转圈；完成后变成「更新于 HH:MM:SS · 耗时 132 ms」。**曲线卡片独立加载**（2026-12-08 补）：`startChartBusy()` / `stopChartBusy()` 自己一套 `chartBusyTick`，卡片头转圈 + 提示条显示「曲线查询中… 0.4s」，旧图压暗；`/api/series` 回来后提示条末尾带「耗时 X」，所以表格先回来时曲线还在转圈，不会出现「表已刷新但图是旧的」的错觉。时间桶视图（`isBucketView()`）不画曲线，`loadSeries` 走隐藏分支时会把曲线 busy 清掉。每 5 秒的后台刷新走 `load(false)`，**两张卡片都不亮加载态**（否则状态灯一直跳），但表格照样写「更新于 / 耗时」、曲线提示照样带耗时。`loadSeq` 递增守卫：连点时旧响应直接丢弃，别让慢请求盖掉新维度；`loadSeries(seq)` 也只认最新一轮。表格耗时从点击算到表格渲染（含 `/api/quota`），曲线耗时用同一个 `t0` 算到 `/api/series` 渲染完成。

## 本地开发

```powershell
# 编译（本机 Go 装在 %LOCALAPPDATA%\Programs\go，已加入用户 PATH；新开终端才生效）
$env:Path = "$env:LOCALAPPDATA\Programs\go\bin;$env:Path"
$env:GOPROXY = "https://goproxy.cn,direct"   # proxy.golang.org 不通时用这个

# 本地调试：控制台版，日志直接打到终端
go build -trimpath -o clash-proc-monitor.exe .

# 部署版：GUI 子系统（-H=windowsgui），exe 不弹控制台，关掉启动器窗口也不会杀掉服务
# 两台机器的计划任务都用这条编译；日志靠启动脚本的 >> 重定向（B 机已有，A 机目前没有）
go build -trimpath -ldflags "-H=windowsgui" -o clash-proc-monitor.exe .

# 运行（secret 从 ownclash 配置里取；也可以 Copy-Item .env.example .env 后直接裸跑）
$env:MIHOMO_SECRET = "<secret>"
.\clash-proc-monitor.exe -listen 127.0.0.1:18081 -interval 2s

# 用 .env 跑（不设 -listen/-device 时全从文件来；命令行给了的仍然优先）
.\clash-proc-monitor.exe -env-file "$env:TEMP\cpm-test.env"

# 冒烟测试
curl.exe "http://127.0.0.1:18081/api/aggregate?start=$([DateTimeOffset]::UtcNow.ToUnixTimeSeconds() - 3600)&end=$([DateTimeOffset]::UtcNow.ToUnixTimeSeconds())&dimension=proc"

# 按天
curl.exe "http://127.0.0.1:18081/api/aggregate?start=$([DateTimeOffset]::UtcNow.ToUnixTimeSeconds() - 604800)&end=$([DateTimeOffset]::UtcNow.ToUnixTimeSeconds())&dimension=day"
```

**改 `web/index.html` 必须重新编译**：页面是 `//go:embed` 进二进制的，不重编 / 不重启就还是旧页面。而正在跑的 exe 在 Windows 上会锁文件，得先 `Stop-Process` 再 `go build`，然后按原参数重启（secret 在 Clash Verge 的 `clash-verge.yaml` 的 `secret:`，或用 `$env:MIHOMO_SECRET`）。

验证前端逻辑可以不用浏览器：把 `<script>` 抽出来，塞进一个 `document`/`location`/`history`/`fetch` 的桩后 `node` 跑，直接断言 `currentDim()` / `canDrill()`。

期望看到形如 `{"label":"msedge.exe", ...}` 的结果；如果全是 `unknown`，说明 mihomo 的 `find-process-mode` 没开。

## 改完代码后的顺序（2026-12-17 定）

**固定顺序：先拉代码 → 再提交代码 → 最后重启服务。不要先重启再提交。**

1. `git pull --ff-only`（先同步远端；被拒/分叉就停下报告，不 merge / rebase / force push）。
2. 验证/构建：`gofmt -l .`、`go vet ./...`；改 `web/index.html` 必须重新编译。
3. `git add` 相关文件 → `git commit` → `git push origin main`。
4. **最后再重启服务**：本机执行
   `powershell -NoProfile -ExecutionPolicy Bypass -File autostart\restart-panel.ps1`
   （会停旧进程、按 `-H=windowsgui` 重编译并通过计划任务 `clash-proc-monitor` / `ClashProcMonitorAutostart` 拉起并等 18081 监听）；只改文档等不影响运行时可跳过。

## 提交约定（2026-11-27）

两台机器共用这个 GitHub 仓库，**按上面顺序先 pull、再直接提交并推送，不用等用户确认**：

1. `git status` 扫一眼，确认没混进 `data/`、`*.log`、`*.exe`、密码 txt（`.gitignore` 已挡，但还是看一眼）
2. `git add` 相关文件 → `git commit` → `git push origin main`
3. commit message 用中文 + 前缀：`feat:` / `fix:` / `docs:` / `chore:`
4. 一次改动一个 commit，文档类（`AGENTS.md` 的部署信息、`docs/`）和代码类分开，方便另一台机器拉下来看清
5. **push 失败就保留本地 commit 并如实报错**（代理 / 网络问题常见），不要 `reset` 掉、不要 force push

## 环境依赖

- **mihomo 外部控制器**：`http://127.0.0.1:9097`，需要 `enable_external_controller: true`
- **进程名**：需要 mihomo 配置里 `find-process-mode: always`

Clash Verge 里的位置：全局 Merge（`profiles/Merge.yaml`）加 `find-process-mode: always`，然后**重启 Clash Verge**。

## 部署：两台机器写同一个 MySQL（2026-11-27）

**共用约定**

- 存储：**远程 MySQL** `43.138.230.64:3306/clash_traffic`，表 `traffic_minute`（`schema.sql` 只在服务器上跑过一次，客户端不用建表）
- 连库走 **SSH 隧道**（2026-11-30 起，两台都走）：DSN 一律写 `tcp(127.0.0.1:<本地端口>)`，不再连公网 3306
  - A 机：`127.0.0.1:13360` → `cjq.tencent:3306`，隧道脚本 `D:\me\git\clash-proc-monitor\autostart\mysql-tunnel.ps1`（ASCII-only，别写中文注释：Windows PowerShell 5.1 按 ANSI 读无 BOM 的 UTF-8，会报「字符串缺少终止符」），由 Startup 的 `ClashProcMonitorTunnel.vbs` 拉起（2026-12-08 起固定用 inbox `powershell.exe` 5.1，不用 Store pwsh），断线 5 秒重连。建计划任务需要管理员，所以走 Startup
  - B 机：复用 `opencode-go-analysis` 那套**隧道管理器**（计划任务 `ssh-tunnels` 登录触发，脚本 `D:\Me\Git\opencode-go-analysis\deploy\ssh-tunnels.ps1`，配置 `%LOCALAPPDATA%\ssh-tunnels\tunnels.json`）。一个 `ssh -N` 进程带所有 `-L`：`127.0.0.1:3306:127.0.0.1:3306` 和 `127.0.0.1:13306:127.0.0.1:3306`（同一个 `cjq.tencent`）。日志 `%LOCALAPPDATA%\ssh-tunnels\tunnel.log`，单主机 stderr 在 `err\`；改 `tunnels.json` 会自动重启该主机并接管同别名的残留 ssh
  - 2026-11-30 实测 B 机直连公网 `43.138.230.64:3306` 握手直接 EOF（`packets.go:58 unexpected EOF` → `mysql: invalid connection`，进程 exit 1，监控从 11-28 起就停了），切到隧道后恢复。**两台都在隧道上，公网 3306 可以关了**
- **每台机器一个 `-device`，必须唯一**，面板靠它分设备。改系统主机名**不会**自动改 `-device`——它写死在启动脚本里
- 密码文件（明文，别进 git / 网盘）：MySQL 密码 `D:\me\git\clash-proc-monitor\mysql_app_secret.txt`，mihomo secret `D:\me\git\clash-proc-monitor\mihomo_secret.txt`（2026-12-01 从 `D:\me\docs\clash-proc-monitor` 搬进仓库根，两份都在 `.gitignore` 里）
- `/api/health` 的 `storage` 必须是 `mysql`；是 `jsonl` 说明 `-mysql-dsn` 没传进去
- `data\*.jsonl` 是切 MySQL 之前的本地数据，两种模式互不迁移
- 加第三台机器的完整步骤见 `docs/setup-on-another-pc.md`

### 本机 A：CJQ-LAPTOP（Windows 用户 Lenovo）

- 仓库 / 二进制：`D:\me\git\clash-proc-monitor\clash-proc-monitor.exe`
- 设备名 `CJQ-LAPTOP`：机器原名 `LAPTOP-CJQ`，2026-11-27 改名。`-device` 不在 exe 里，在仓库根 `.env` 的 `CPM_DEVICE`，改名后必须手动同步并重启任务
- 自启：计划任务 `ClashProcMonitorAutostart`（用户 `Lenovo`，登录后延迟 20s），动作走 `wscript.exe //B //Nologo scripts\run-hidden.vbs powershell.exe -NoProfile -ExecutionPolicy Bypass -File "...\autostart\launch-18081.ps1" -LogFile "data\monitor.log"`（**不要直接 Execute `powershell.exe`**：`-WindowStyle Hidden` 在 Task Scheduler 交互会话里仍会闪 PowerShell 窗）
  - **2026-12-08 决定：自启固定用 inbox `powershell.exe` 5.1**（`autostart\install.ps1` 的 `Resolve-ShellExe` 直接返回 5.1，隧道 VBS 同）。原因：Store 版 pwsh 是 MSIX 应用，**不能提权**（`ACCESS_DENIED` / `failed to spawn ... pwsh.EXE: OS Error -1073283067` = `0xC0070005`），而且它的 `-WindowStyle Hidden` 不可靠，登录后会留一个**空的 pwsh 窗口**，用户关掉它监控就没起来（2026-12-08 事故）。也**不切 MSI 版**：启动器只需要「等隧道 + `Start-Process` + 重连」，5.1 足够；脚本保持 ASCII-only、只用 5.1 支持的语法。以后要换 MSI 再改这里并重跑 `install.cmd`
  - **2026-12-09 加两层兜底**：`ClashProcMonitorAutostart` 除登录触发外再加「**工作站解锁时**」触发器（`MSFT_TaskSessionStateChangeTrigger`，`StateChange=8`）；另有 **`ClashProcMonitorWatchdog`** 任务每 5 分钟跑 `autostart\watchdog-18081.ps1`——健康检查失败且隧道在听时通过 `Stop/Start-ScheduledTask` 重启监控（不直接拉 exe，保留任务的重启跟踪），隧道 loop 不在时顺手拉起。两个任务都 `MultipleInstances=IgnoreNew` 且开了 `StartWhenAvailable`（睡醒/开机后补跑）。看门狗日志 `autostart\watchdog.log`（>1MB 轮转）
  - 监控输出从 2026-12-09 起也写 `data\monitor.log`（stderr，每次启动轮转到 `.log.1`，stdout 在 `.log.out`）——A 机之前没有日志，2026-12-09 12:45 那次退出查不到原因
  - **已有任务不会自己变**：pull 之后要重新跑一次 `autostart\install.cmd`（会弹 UAC），`-SwitchNow` 会顺手把旧 exe 停掉、用新动作拉起
  - **设备名 / 端口 / DSN 都在仓库根 `.env` 里**（`launch-18081.ps1` 只传 `-env-file`），改完要重启任务才生效
  - 2026-11-27 21:20 由 `autostart\install.ps1` / `install.cmd` 安装，同时把 Startup 里的 `ClashProcMonitor.vbs`、`ClashTrafficMonitor.vbs`、`Clash Verge.lnk` 移到了 `autostart\backup-20261127-212013\`——**Startup 里只留隧道用的 `ClashProcMonitorTunnel.vbs`，别再放监控的 vbs，会和任务抢 18081**
  - 同一套还有 `ClashVergeAutostart`；旧版 18888 的 `ClashTrafficMonitorAutostart` 和它的项目目录 `D:\me\docs\traffic-monitor` 已于 2026-11-30 删除（别再找它）
  - 任务的 principal 是 `CJQ-LAPTOP\Lenovo`（XML 里存 SID）：2026-12-01 用提权的 `Register-ScheduledTask -Force` 把动作改到仓库路径；用 `Set-ScheduledTask` / COM 改动作仍会报「账户名与安全标识间无任何映射」，别走那条路
- 日志：2026-12-09 起任务给 `launch-18081.ps1` 传了 `-LogFile "data\monitor.log"`，exe 的 stderr 进 `data\monitor.log`（每次启动轮转到 `monitor.log.1`），stdout 在 `monitor.log.out`（`run.out.log` / `run.err.log` 是 2026-11-27 手动前台跑留下的旧文件）
  - 看状态：`curl 127.0.0.1:18081/api/health`；看任务：`Get-ScheduledTaskInfo ClashProcMonitorAutostart`；看门狗：`Get-Content autostart\watchdog.log -Tail 20`
- 重启：`Stop-ScheduledTask ClashProcMonitorAutostart` → 按 18081 找 PID `Stop-Process` → `Start-ScheduledTask ClashProcMonitorAutostart`
  - `launch-18081.ps1` 启动前会从 `.env` 的 `CPM_MYSQL_DSN` 解析隧道端口（A=13360、B=3306）再等最多 120s（隧道是 Startup 拉起的，任务只延迟 20s，不等就会 Ping 失败直接退出）
  - 本机 3306 和 13306 都被别的进程占着，所以隧道端口用 **13360**
  - 隧道状态：`Get-NetTCPConnection -LocalPort 13360 -State Listen`；日志 `autostart\mysql-tunnel.log`
- mihomo secret 用 `D:\me\git\clash-proc-monitor\mihomo_secret.txt` 里的 64 位值（不是 B 机的 `set-your-secret`）
- 配置：2026-12-01 起 `D:\me\docs\clash-proc-monitor` 已删除，配置/密码/启动脚本全部搬进仓库：`.env`、`mihomo_secret.txt`、`mysql_app_secret.txt` 在仓库根（**都在 `.gitignore`**），脚本在 `autostart\`。启动脚本只传 `-env-file "<仓库根>\.env"`，`launch-18081.ps1` 自己用 `$PSScriptRoot` 推出仓库根，只负责等 13360 隧道 + 检查 `CPM_MYSQL_DSN` 存在，然后把 exe 前台拉起。**改了 `.env` 要重启任务才生效**；`.env` 丢了脚本会直接 `throw`（否则程序静默退回 JSONL）。生成命令和脚本全文见 `docs/env-config.md`
- **2026-12-24 OpenCode 地区受限模型走代理完成（`muse-ember-1.1` + `beam-contributor`，插件已配置化并改名 `opencode-go-proxy`）**：按 `docs/opencode-go-proxy.md` 实施，但 A 机 `18082` 已被 SSH 隧道占用，故转发器监听 **`127.0.0.1:18099`**（源端口池仍 18083–18098）；插件通用代码在 `C:\Users\Lenovo\.config\opencode\plugins\opencode-go-proxy\index.js`（`id: "opencode-go-proxy"`，钩 `http.request` 与 `experimental.ws.handshake`，从 `ctx.options` 读 `upstream` / `forwarder` / `models`）；`opencode.json` 的 `plugins` 用对象形式配置 `{ "package": "./plugins/opencode-go-proxy", "options": { "upstream": "opencode.ai", "forwarder": "127.0.0.1:18099", "models": ["opencode-go/muse-ember-1.1", "opencode-go/beam-contributor"] } }`；新增受限模型只改 `options.models` 后 `opencode reload`；两份 Clash 规则扩展 `r8NQiTBofWqV.yaml` / `rl8bGW8gdCgl.yaml` prepend 最前面加 16 条 `SRC-PORT,18083..18098,Proxy`，重启 Clash Verge 生效。Startup `OpenCodeGoProxy.vbs` 隐藏拉起并写 `err.log`，无可见控制台。验收：`muse-ember-1.1` 回答 OK 且转发器日志出现 `POST /zen/go/v1/responses auth=... session=true`；`beam-contributor` 回答 OK 且日志出现 `POST /zen/go/v1/chat/completions auth=... session=true`；Clash 连接中 `127.0.0.1:1808x -> 新加坡-PRO-SG1-流量倍率:1 > Proxy`（`rule=SrcPort`）与 `198.18.x.x -> DIRECT` 并存；`hy4-flash` 直连且转发器日志行数不变

### 本机 B：CJQ-HOME（Windows 用户 Jacquin）

- **2026-12-01 全天改动在本机要做的全部事项（改名 / 补 `CPM_SUB_FILE` / 重编译 / 验收）见 `docs/CJQ-HOME-todo.md`；2026-12-02 00:36 已全部完成（配置改名并搬到仓库根、重编译、重启任务、四项验收通过）。**
- **2026-12-24 直连规则同步完成**：两份规则扩展 `rlZcXK2ZXef7.yaml`（trojanflare）和 `rNSv2XkE5S4q.yaml`（xsus）都补齐了 `docs/direct-rules.yaml` 的剩余 5 条（`download.codebuddy.ai`、`openai.gallerycdn.vsassets.io`、`www.workbuddy.ai`、`w.hcaptcha.com`、`91.189.91.157:123`），`/api/rules` 的 `missing` 已空；重启 Clash Verge 后 5 条均进内核且在 `MATCH` 之前（#17–#21，MATCH #674）。注意本机 `DIRECT` 探测当时只有 `www.workbuddy.ai` 通（85ms），`download.codebuddy.ai` / `openai.gallerycdn.vsassets.io` 报 504、`w.hcaptcha.com` 报 503，且系统 DNS 被 mihomo fake-ip（`198.18.x.x`）接管，若后续发现 WorkBuddy / VS Code 更新变慢或失败，先按手册第 6 节回滚这几条
- **2026-12-24 OpenCode `muse-ember-1.1` 单独走代理完成；`beam-contributor` 与配置化待同步**：转发器源码在仓库 `tools/opencode-go-proxy/main.go`，编译到 `%USERPROFILE%\.config\opencode\go-proxy\go-proxy.exe`（监听 18082，Startup `OpenCodeGoProxy.vbs`）+ 两份 Clash 规则扩展最前面 16 条 `SRC-PORT,18083..18098,Proxy` + 插件 `%USERPROFILE%\.config\opencode\plugins\opencode-go-proxy\index.js`（钩 `http.request` 与 `experimental.ws.handshake`）；B 机把插件升级为通用代码，并在 `opencode.json` 用 `plugins` 对象配置 `package: "./plugins/opencode-go-proxy"`、`options.forwarder: "127.0.0.1:18082"`、`options.models` 含两个模型后 `opencode reload` 即可，源端口/转发器/Clash 规则无需改动；A 机搭建步骤见 `docs/opencode-go-proxy.md`
- 仓库 / 二进制：`D:\Me\Git\clash-proc-monitor\clash-proc-monitor.exe`（`go build` 产物，已 gitignore）
- 启动日志：`data\monitor.log`（启动器把 exe 的 **stderr** 重定向进去，Go 的 `log` 全走 stderr；**每次启动轮转**，上一轮在 `monitor.log.1`；stdout 另有 `monitor.log.out`）
- 自启：计划任务 `clash-proc-monitor`，**登录时**触发，动作走 `wscript.exe //B //Nologo "D:\Me\Git\clash-proc-monitor\scripts\run-hidden.vbs" "C:\Windows\System32\WindowsPowerShell\v1.0\powershell.exe" -NoProfile -ExecutionPolicy Bypass -File "D:\Me\Git\clash-proc-monitor\autostart\launch-18081.ps1" -LogFile "data\monitor.log"`（**任务动作不要直接 Execute `powershell.exe`**，Task Scheduler 交互会话会闪窗），失败自动重启 3 次
  - 2026-12-02 起和 A 机共用 `autostart\launch-18081.ps1`，**不再用 `cmd /c start-monitor.cmd`，任务不再有可见的 cmd 窗口**（GUI 子系统 exe + `-WindowStyle Hidden` 的 powershell.exe，进程树是 powershell → exe，没有 cmd）。2026-12-08 起解释器固定 inbox 5.1，和 A 机一致；B 机同样要重跑一次 `autostart\install.cmd` 才能改过来
  - 查状态：`Get-ScheduledTask clash-proc-monitor | Select State`；手动跑：`Start-ScheduledTask clash-proc-monitor`
  - 重注册前先 `Stop-ScheduledTask` + `Get-Process clash-proc-monitor | Stop-Process`（端口 18081 会冲突）
  - 任务 principal 必须写当前机器名 `CJQ-HOME\Jacquin`：机器改过名（`DESKTOP-970C7FI`），旧 SID 会让 `Set-ScheduledTask` 报「账户名与安全标识间无任何映射」
- 启动参数：**exe 实际只有 `-env-file "D:\Me\Git\clash-proc-monitor\.env"`**（由 `launch-18081.ps1` 传，配置全在环境文件，见 `docs/env-config.md`）
  - 2026-12-02：文件名统一成 `.env`（两台机器一致），别再找 `clash-monitor.env`；`start-monitor.cmd` 已退役（改名为 `.disabled`）
  - **`.env` 在仓库根**（`D:\Me\Git\clash-proc-monitor\.env`，被 `.gitignore` 的 `/.env` 挡住）；`CPM_SUB_FILE` 指向 `%APPDATA%\io.github.clash-verge-rev.clash-verge-rev\profiles.yaml`
  - 原写法是在 cmd 里读 `mysql_app_secret.txt` / `traffic-monitor\secret.txt` 再拼 `-listen`/`-device`/`-mysql-dsn`；现在这些值在 `.env`：`CPM_DEVICE=CJQ-HOME`、`MIHOMO_SECRET=set-your-secret`、`CPM_MYSQL_DSN=...tcp(127.0.0.1:3306)...`（**3306 是 ssh-tunnels 的本地转发端口**，不是公网）
  - `.env` 丢了的话程序会**静默退回 JSONL**（`storage: jsonl`），所以 `launch-18081.ps1` 里保留了 `CPM_MYSQL_DSN` 守卫，宁可让任务失败重试
  - `launch-18081.ps1` 从 DSN 里解析隧道端口再等 120s（B=3306、A=13360），不用为两台机器各写一份
  - MySQL 一挂 exe 会直接 exit 1，看 `data\monitor.log` 末尾的 `mysql: invalid connection` 就是隧道没起来
  - 依赖顺序：`ssh-tunnels` 和 `clash-proc-monitor` 都在登录时触发、没延迟，监控可能比隧道先起来；`launch-18081.ps1` 会连续确认隧道端口并快速重试（120s 内最多 3 次），不依赖任务的重启；另有 `ClashProcMonitorWatchdog` 每 5 分钟兜底（B 机只检查 `ssh-tunnels` 维护的 3306 隧道，不拉 `mysql-tunnel.ps1`，重启走 `clash-proc-monitor` 任务）。连续几天不对就查 `%LOCALAPPDATA%\ssh-tunnels\tunnel.log` 和 `autostart\watchdog.log`
- mihomo secret 就是字面量 `set-your-secret`（A 机那 64 位 secret 在本机是 401），写在环境文件 `.env` 的 `MIHOMO_SECRET`
- 改了 `.env` 要重启任务才生效；确认生效看日志首行 `env: loaded N vars from ...`
- Clash Verge 侧改动：`verge.yaml` 的 `enable_external_controller: true`、`profiles/Merge.yaml` 加 `find-process-mode: always`；两者的 `.bak_autostart_setup` 备份留在原目录

## 分流规则（大流量走直连）

规则放在 Clash Verge 的「规则」扩展里，**每个订阅 profile 各一份**。换机器 / 换订阅都要单独配，
**完整操作手册（给 agent 的逐步命令 + 验证 + 回滚 + 踩坑）：`docs/clash-direct-rules.md`**。
两机共用的**标准清单**在 `docs/direct-rules.yaml`；面板「直连规则」弹窗会拿它和本机实际配置做 diff（见上面面板状态一节），加规则时以清单为准、再按手册在目标机器上验证直连可达性。

**例外：OpenCode 的地区受限模型（`muse-ember-1.1`、`beam-contributor`）必须走海外代理**（直连报 `RegionError`），其余模型仍直连 `opencode.ai`；名单配置在全局 `opencode.json` 的 `plugins` 对象里（`package: "./plugins/opencode-go-proxy"` 的 `options.models`，格式 `providerID/modelID`），转发器地址也在 `options.forwarder`，新增受限模型只需改 `options.models` 并 `opencode reload`，不用改插件代码、转发器和 Clash 规则。两台机器都用「`tools/opencode-go-proxy` 本机转发器 + Clash `SRC-PORT` 规则 + `opencode-go-proxy` 插件」实现（A 机 2026-12-24 已配置化并支持两个模型，B 机同步插件与 options 即可）；步骤/验收/回滚见 `docs/opencode-go-proxy.md`；Clash 规则与 OpenCode 配置是**机器本地配置**，不写进 `docs/direct-rules.yaml` 标准清单，否则另一台机器也会被强制代理。

A 机（CJQ-LAPTOP）当前对应关系：

| 订阅 | 文件 |
|---|---|
| trojanflare（当前） | `profiles/r8NQiTBofWqV.yaml` |
| xsus | `profiles/rl8bGW8gdCgl.yaml` |

B 机（CJQ-HOME）当前对应关系（2026-11-30 现读，**和 A 机完全不同**）：

| 订阅 | uid | 文件 |
|---|---|---|
| trojanflare | `R5wbtyYIREJG` | `profiles/rlZcXK2ZXef7.yaml` |
| xsus（当前） | `RcEHIoZKZnJJ` | `profiles/rNSv2XkE5S4q.yaml` |

`prepend` 里现有：`opencode.ai` / `registry.npmjs.org` / `saasexch.com` / `saasexch.co` / `vscode-cdn.net` / `speed.cloudflare.com` / `www.workbuddy.ai` / `w.hcaptcha.com` / `91.189.91.157:123` / `downloads.marketplace.jetbrains.com`（2026-11-30 加，Qoder 插件整包更新一次 318MB）/ `download.codebuddy.ai` / `openai.gallerycdn.vsassets.io`（2026-12-02 加，当日各 514MB / 367MB 原始流量，DIRECT 探测 462ms / 214ms）。**以文件为准，别照抄这份列表到别的机器。**

B 机 `prepend`（2026-11-30 从 A 同步了前 7 条，两份规则文件里一模一样）：`opencode.ai` / `registry.npmjs.org` / `saasexch.com` / `saasexch.co` / `vscode-cdn.net` / `speed.cloudflare.com` / `downloads.marketplace.jetbrains.com`。实测 B 机 JetBrains CDN 直连 **~17 MB/s**（318MB 十几秒），和 A 机 0.2~0.6 MB/s 完全不是一个网络，**别把 A 的「直连很慢」结论套到 B**。

- **怎么挑域名**：先用 mihomo 的 `/proxies/DIRECT/delay?url=https://<域名>/` 探直连可达性。实测 `binance.com`、`google.com`、`chatgpt.com`、`telegram`、`download.jetbrains.com` 直连不通，加进去只会更慢
- **直连的代价**：A 机直连 CF 下载 ~1.7 MB/s、上传 ~3.1 MB/s，走新加坡节点是 ~10 MB/s / ~7.2 MB/s。JetBrains 市场 CDN 直连只有 0.2~0.6 MB/s（318MB 约 9 分钟，走代理约 30 秒）。省额度但慢 2~6 倍，`opencode.ai`（占 80% 流量）是拿速度换额度
- **怎么生效**：mihomo 以服务运行，运行时配置是 Clash Verge **启动时**生成的。改完 YAML 不会自动重载；`PUT /configs` 的 `path` 受 SAFE_PATHS 限制（只放行 `C:\ProgramData\clash-verge-service\users\<hash>\runtime`），塞整份 `payload` 热加载会重置分组选择。**正确做法：改文件 → 重启 `clash-verge.exe`**（断流几秒），详见手册第 4 步
- **B 机 `delay` 探活会骗人**（2026-11-30 踩过）：`saasexch.co` / `vscode-cdn.net` 的裸域根本没有 A 记录，`/proxies/DIRECT/delay` 报 503，但通配子域（如 `test.vscode-cdn.net`）正常返回 404；`saasexch.com` 裸域证书是 `CN=*.saasexch.com`，**不匹配裸域**，`curl` 报 `SEC_E_WRONG_PRINCIPAL`，`-k` 跳过校验就是 404（CloudFront 的 `X-Cache: Error from cloudfront`）——这是站点自己的证书/解析问题，和直连规则无关，别据此删规则。真正要测的是实际在用的子域（`www.` / `api.`）

## 坑

- **Windows 部署一律用 `-H=windowsgui` 编译**（2026-12-01）：控制台版 exe 会附加到启动器（powershell / cmd）的控制台，关掉那个窗口就等于杀掉服务（`lastResult=3221225786` / `0xC000013A`）。GUI 子系统的 exe 不创建也不附加控制台，关启动器窗口不影响服务。`-WindowStyle Hidden` 对 Store 版 `WindowsApps\pwsh.exe` 不可靠（2026-12-08 登录后留了个空 pwsh 窗口，用户关掉后监控没起来）；2026-12-08 起自启链路**固定用 inbox `powershell.exe` 5.1**，Store 版和 MSI 版都不用。本地调试仍用普通 `go build` 看日志
- 端口 8080 / 18080 在 A 机被别的进程占着；**18888 空着但别用**（那是旧版第三方面板的端口，2026-11-30 已下线，测试统一用 **18081**）
- **改 `-device` 不会迁移历史**：库里旧行仍挂在旧名字下，面板会多出一台设备，需要 `UPDATE traffic_minute SET device=<新名> WHERE device=<旧名>` 回填；要避免主键冲突就先确认新名字下没有行
- **改名后下拉里仍出现旧设备名**（2026-11-30 踩过）：一是仓库根 `.env` 的 `CPM_DEVICE` 没改（改完还要重启任务），二是库里残留旧名字的行。两者都要处理，处理完 `SELECT DISTINCT device` 应该只剩真实设备
- **监控进程白天自己退出后不会自动回来**（2026-12-09 踩过）：`clash-proc-monitor` 大约 12:45 退出（当时隧道一直在听，没有睡眠/重启事件；A 机当时**没有日志**，原因查不到），而任务只有登录触发、`RestartCount=3` 在启动阶段就用完了，于是一直空到 16:36 手动 `Start-ScheduledTask`。现在靠「工作站解锁时」触发器 + 每 5 分钟的 `ClashProcMonitorWatchdog` 兜底；再遇到类似情况先看 `data\monitor.log` 和 `autostart\watchdog.log`。
- **隧道不要重复拉起**（2026-12-01 踩过）：Startup 的 `ClashProcMonitorTunnel.vbs` / 手动测试多起一次，会留下多个 `ssh -L 13360`，Windows 允许两个 socket 绑同一端口，流量随机落到其中一个。`Get-NetTCPConnection -LocalPort 13360 -State Listen` 应该只有 **1 个** OwningProcess；多了就先杀所有 `mysql-tunnel.ps1` 的 powershell 循环，再杀残留 ssh，最后只从一个 vbs 拉起。
- **Store 版 pwsh 起不来时**（2026-12-08）：报错形如 `failed to spawn C:\Program Files\WindowsApps\Microsoft.PowerShell_7.7.0.0_x64__8wekyb3d8bbwe\pwsh.EXE: OS Error -1073283067`（`0xC0070005` = ACCESS_DENIED），常见于 Store 在后台更新/修复包的时候。表现为：用 pwsh 的任务和工具全部启动失败，但 inbox `powershell.exe` 正常。自启链路已经不用 pwsh，诊断时直接用 `C:\Windows\System32\WindowsPowerShell\v1.0\powershell.exe`；别用 `Get-Command pwsh` 的结果去判断「有没有 PowerShell」。
- **重注册计划任务前先停任务**：任务在跑时提权 `Register-ScheduledTask -Force` 可能一直卡住（`install.ps1 -SwitchNow` 踩过，日志停在注册前一行）。先 `Stop-ScheduledTask` + 杀 `clash-proc-monitor`，再注册；卡住的提权 `powershell.exe` 要手动结束
- **设备下拉不再受订阅过滤影响**（2026-11-27 修）：搜索设备列表时 `filtersQS('device')` 不带 `f_sub`，所以两台机器的 Clash Verge profile 名不同也不会互相隐藏。注意**表格本身**仍按当前选中的订阅过滤，想看某台机器在别的订阅下的流量还是要「订阅 → 全部」
- 改 Merge 后不重启 Clash Verge 不生效（运行时配置是启动时生成的）
- Windows 上 mihomo 以服务身份运行，进程名能读到；如果改成用户态运行，某些系统进程可能读不到，会落到 `unknown`
