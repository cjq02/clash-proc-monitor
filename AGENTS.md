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
| `main` | 参数解析、轮询 goroutine、落盘 goroutine、HTTP 路由 |
| `web/index.html` | 内嵌面板（`//go:embed`） |

## 关键实现细节（改之前务必看）

1. **增量计算**：`seen[id]` 存上次的 `upload/download`，本次减去上次；新连接从 0 起算。
1b. **落盘只写 dirty 桶**：`ingest` 标记 `dirty`，`takeDirty()` 取走并清空，避免每轮把全量桶重复写一遍。
1c. **MySQL 用 upsert**：同一个桶多次 flush 会覆盖（`up=VALUES(up)`），所以幂等；JSONL 读取时按 key 去重达到同样效果。
2. **负增量归零**：mihomo 计数器可能因为重启归零，`dUp < 0` 时按 0 处理，否则数据会被拉低。
3. **连接消失**：从 `seen` 删除即可，已计的部分不会重复。
4. **`process` 为空**归到 `unknown`，不要报错。
5. **查询只读内存**，不读 JSONL。要支持长历史需要加回填逻辑（目前故意不做，保持简单）。
6. **零外部依赖**：不要轻易引第三方库，单二进制 + 无 CGO 是这个项目的卖点。

## 本地开发

```powershell
# 编译
go build -o clash-proc-monitor.exe .

# 运行（secret 从 ownclash 配置里取）
$env:MIHOMO_SECRET = "<secret>"
.\clash-proc-monitor.exe -listen 127.0.0.1:18081 -interval 2s

# 冒烟测试
curl.exe "http://127.0.0.1:18081/api/aggregate?start=$([DateTimeOffset]::UtcNow.ToUnixTimeSeconds() - 3600)&end=$([DateTimeOffset]::UtcNow.ToUnixTimeSeconds())&dimension=proc"
```

期望看到形如 `{"label":"msedge.exe", ...}` 的结果；如果全是 `unknown`，说明 mihomo 的 `find-process-mode` 没开。

## 环境依赖

- **mihomo 外部控制器**：`http://127.0.0.1:9097`，需要 `enable_external_controller: true`
- **进程名**：需要 mihomo 配置里 `find-process-mode: always`

Clash Verge 里的位置：全局 Merge（`profiles/Merge.yaml`）加 `find-process-mode: always`，然后**重启 Clash Verge**。

## 坑

- 端口 8080 / 18080 / 18888 在本机已被占用，测试用 **18081**
- 改 Merge 后不重启 Clash Verge 不生效（运行时配置是启动时生成的）
- Windows 上 mihomo 以服务身份运行，进程名能读到；如果改成用户态运行，某些系统进程可能读不到，会落到 `unknown`
