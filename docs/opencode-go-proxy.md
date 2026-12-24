# OpenCode 地区受限模型走代理（`opencode-go-proxy` 插件）

> 2026-12-24 在 CJQ-HOME 验证通过；同日 CJQ-LAPTOP 按此实施，并追加 `beam-contributor`。目标：使用 `opencode-go/muse-ember-1.1` 或 `opencode-go/beam-contributor` 时请求走海外代理，**其它模型一律国内直连**，并且不改动 OpenCode 原生登录态、不用静态 API Key。

## 背景

- Muse Ember 1.1（Meta）和 Beam Contributor 在 OpenCode Go 的模型目录里标了 `limited_regions: true`，中国大陆出口会报 `RegionError: This model is not available in your country`。
- 但 `docs/direct-rules.yaml` 里有 `DOMAIN-SUFFIX,opencode.ai,DIRECT`（省额度、让其它 Go 模型直连），所以 `opencode.ai` 默认直连。
- OpenCode 本身**没有「按模型指定代理」的配置**：`HTTP_PROXY` / `HTTPS_PROXY` / `NO_PROXY` 是进程级、按目标主机生效，而 `opencode-go` 全部模型都打同一个域名 `opencode.ai`。
- 因此用「**本机转发器 + Clash 源端口规则 + OpenCode 插件**」实现按模型分流：`opencode-go-proxy` 插件只把 `opencode.json` 的 `plugins[].options.models` 里配置的模型（如 `opencode-go/muse-ember-1.1`、`opencode-go/beam-contributor`）的请求改写到本机转发器，转发器固定源端口连 Clash，Clash 用 `SRC-PORT` 规则把这些连接强制送到海外代理组 `Proxy`，其余 `opencode.ai` 连接仍然命中 `DOMAIN-SUFFIX,opencode.ai,DIRECT`。**模型名单和转发器地址都在配置里，改配置 + `opencode reload` 即可，不用改插件代码。**

```text
opencode-go/muse-ember-1.1  \
opencode-go/beam-contributor ─(插件改写到 http/ws://127.0.0.1:18082)─> go-proxy.exe
    ─(固定源端口 18083–18098 CONNECT opencode.ai:443)─> Clash mixed 端口
    ─(SRC-PORT,18083..18098,Proxy)─> 海外节点 Proxy ─> opencode.ai

其它所有模型 ─> Clash TUN ─(DOMAIN-SUFFIX,opencode.ai,DIRECT)─> 直连
```

---

## 0. 前置检查（在目标机器上现读，别照抄 B 机路径/端口）

```powershell
# Clash Verge 的 mixed 端口（A/B 机都应是 7897，以实际文件为准）
$cv = Join-Path $env:APPDATA 'io.github.clash-verge-rev.clash-verge-rev'
Select-String -Path "$cv\verge.yaml" -Pattern 'verge_mixed_port'

# 端口 18082（转发器监听）不能被占用
Get-NetTCPConnection -LocalPort 18082 -State Listen -ErrorAction SilentlyContinue

# OpenCode 已登录 Go 且能看到受限模型
opencode models | Select-String 'muse-ember|beam-contributor'
```

- 需要 Go 工具链：A 机在 `%LOCALAPPDATA%\Programs\go\bin`（见根目录 `AGENTS.md`）。
- 转发器零第三方依赖，也可以直接从 B 机拷 `go-proxy.exe`，但建议按下面源码自行编译。
- **插件源码与配置模板已提交到本仓库**：`tools/opencode-go-proxy/plugin/index.js`（通用插件，不含名单/端口）和 `tools/opencode-go-proxy/opencode.json`（含 `plugins[].options` 模板）。B 机同步时直接从仓库复制，不要再手写插件。

---

## 1. 本机转发器 `go-proxy`

**源码随本仓库分发**：`tools/opencode-go-proxy/main.go`，只用 Go 标准库、属于根模块 `github.com/cjq02/clash-proc-monitor`（不需要另建 `go.mod`，`git pull` 即得，改代码也走同一套提交流程）。

可执行文件与日志放在 `%USERPROFILE%\.config\opencode\go-proxy\`（**不进仓库**，避免 `.exe` 被误提交或.exe 被占用导致主程序重编失败）。

**编译并启动**（在仓库根目录执行）：
```powershell
$env:Path = "$env:LOCALAPPDATA\Programs\go\bin;$env:Path"
$dir = Join-Path $env:USERPROFILE '.config\opencode\go-proxy'
New-Item -ItemType Directory -Force $dir | Out-Null
go build -trimpath -o "$dir\go-proxy.exe" ./tools/opencode-go-proxy
Start-Process -FilePath "$dir\go-proxy.exe" -WorkingDirectory $dir -WindowStyle Hidden `
  -RedirectStandardOutput "$dir\out.log" -RedirectStandardError "$dir\err.log"
Start-Sleep -Seconds 1
Get-Content "$dir\err.log" -Tail 3
```

参数默认值：`-listen 127.0.0.1:18082`、`-clash 127.0.0.1:7897`、`-port-start 18083`、`-port-count 16`；若本机 mixed 端口不是 7897，启动时加 `-clash 127.0.0.1:<端口>` 并同步改 Startup VBS。

**A 机（CJQ-LAPTOP）2026-12-24 实测端口冲突**：`127.0.0.1:18082` 已被一条 SSH 隧道占用（`-L 127.0.0.1:18082:127.0.0.1:18080 cjq.tencent`），所以 A 机转发器监听改用 **`127.0.0.1:18099`**（Clash 源端口池仍是 18083–18098），第 3 步 `opencode.json` 的 `options.forwarder` 填 `127.0.0.1:18099`；B 机维持默认的 `127.0.0.1:18082`。A 机 Startup `OpenCodeGoProxy.vbs` 用 `WScript.Shell.Run(..., 0, False)` 隐藏启动并追加日志到 `%USERPROFILE%\.config\opencode\go-proxy\err.log`，不弹控制台窗口。

**开机自启**：在 `%APPDATA%\Microsoft\Windows\Start Menu\Programs\Startup\OpenCodeGoProxy.vbs` 放（ASCII-only）：
```vbs
' Start opencode-go-proxy hidden at logon (routes region-restricted Go models via Clash proxy)
Set sh = CreateObject("WScript.Shell")
dir = sh.ExpandEnvironmentStrings("%USERPROFILE%") & "\.config\opencode\go-proxy"
sh.CurrentDirectory = dir
sh.Run """" & dir & "\go-proxy.exe""", 0, False
```
> 不要把它混进 `autostart\` 的 clash-proc-monitor 计划任务链路，两者互不依赖。

---

## 2. Clash 源端口规则（只在目标机器本机，不进标准清单）

A 机（CJQ-LAPTOP）两份规则扩展文件是 `profiles\r8NQiTBofWqV.yaml`（trojanflare，当前）和 `profiles\rl8bGW8gdCgl.yaml`（xsus）；**B 机**是 `rlZcXK2ZXef7.yaml` / `rNSv2XkE5S4q.yaml`。先按 `docs/clash-direct-rules.md` 第 1 步现读 `profiles.yaml` 的 `option.rules` 确认。

在**两份**文件的 `prepend:` 下**最前面**（必须排在 `DOMAIN-SUFFIX,opencode.ai,DIRECT` 之前）插入 16 行：

```yaml
  - 'SRC-PORT,18083,Proxy'
  - 'SRC-PORT,18084,Proxy'
  ...
  - 'SRC-PORT,18098,Proxy'
```

用 PowerShell 幂等插入（把文件名换成现读到的两份）：

```powershell
$cv  = Join-Path $env:APPDATA 'io.github.clash-verge-rev.clash-verge-rev'
$add = (18083..18098 | ForEach-Object { "  - 'SRC-PORT,$_,Proxy'" }) -join "`r`n"
foreach ($f in 'r8NQiTBofWqV.yaml','rl8bGW8gdCgl.yaml') {
  $p = Join-Path "$cv\profiles" $f
  $t = Get-Content $p -Raw -Encoding UTF8
  if ($t -match "SRC-PORT,18083,Proxy") { "skip $f"; continue }
  $nl = if ($t.Contains("`r`n")) { "`r`n" } else { "`n" }
  $ins = ($add -replace "`r`n", $nl) + $nl
  $t = $t.Replace("prepend:$nl", "prepend:$nl$ins")
  Set-Content $p $t -NoNewline -Encoding utf8
  "added $f"
}
```

> 别写 `SRC-PORT,18083/28,Proxy`：实测 CIDR 写法只命中 18083 一个端口，其余并发连接仍会直连。16 条显式规则最稳。

**重启 Clash Verge 生效**（按 `docs/clash-direct-rules.md` 第 4 步：停 `clash-verge` → 启动 → 轮询 `/version` 且确认 mixed 端口 `7897` 能连通，刚启动时可能有几秒 502/EOF）：

```powershell
$exe = (Get-Process clash-verge -ErrorAction Stop).Path
Get-Process clash-verge | Stop-Process -Force
Start-Sleep -Seconds 3
Start-Process $exe
# 等 mixed 端口真正可用（curl 返回 200 再继续）
for ($i=1; $i -le 30; $i++) {
  Start-Sleep -Seconds 2
  $code = curl.exe -sS -m 5 -x http://127.0.0.1:7897 -o NUL -w '%{http_code}' https://opencode.ai/inference/go/v1/models 2>$null
  if ($code -eq '200') { "mixed port ready after $($i*2)s"; break }
}
```

---

## 3. OpenCode 插件 `opencode-go-proxy`（按配置名单改写到转发器）

插件源码以仓库里的 `tools/opencode-go-proxy/plugin/index.js` 为准（通用代码，不含模型名单/端口；复制到 `%USERPROFILE%\.config\opencode\plugins\opencode-go-proxy\index.js`）：

```js
// Route configured opencode.ai models through the local go-proxy forwarder.
// Options come from opencode.json -> plugins[].options:
//   upstream:  "opencode.ai"
//   forwarder: "127.0.0.1:18082"  (A 机填 "127.0.0.1:18099")
//   models:    ["opencode-go/muse-ember-1.1", "opencode-go/beam-contributor"]
// Other models keep their normal direct connection. Native opencode-go auth
// stays untouched.
export default {
  id: "opencode-go-proxy",
  setup(ctx) {
    const options = ctx.options ?? {};
    const upstream = String(options.upstream ?? "opencode.ai").replace(/^https?:\/\//, "").replace(/\/+$/, "");
    const forwarder = String(options.forwarder ?? "127.0.0.1:18082").replace(/^https?:\/\//, "").replace(/\/+$/, "");
    const models = new Set(Array.isArray(options.models) ? options.models : []);
    const shouldProxy = (model) => !!model && models.has(`${model.providerID}/${model.id}`);

    ctx.session.hook("http.request", (event) => {
      const req = event.request;
      if (!shouldProxy(event.model)) return;
      if (!req.url.startsWith(`https://${upstream}/`)) return;
      const target = `http://${forwarder}` + req.url.slice(`https://${upstream}`.length);
      const headers = new Headers(req.headers);
      const init = { method: req.method, headers };
      if (req.method !== "GET" && req.method !== "HEAD") init.body = req.body;
      event.request = new Request(target, init);
    });
    // These models may use the OpenAI Responses WebSocket channel by default.
    ctx.session.hook("experimental.ws.handshake", (event) => {
      if (!shouldProxy(event.model)) return;
      if (!event.url.startsWith(`wss://${upstream}/`)) return;
      event.url = `ws://${forwarder}` + event.url.slice(`wss://${upstream}`.length);
    });
  },
};
```

配置以仓库里的 `tools/opencode-go-proxy/opencode.json` 为模板（把它的 `plugins` 数组合并进全局 `opencode.json`；A 机把 `forwarder` 改成 `127.0.0.1:18099`）：

```jsonc
"plugins": [
  {
    "package": "./plugins/opencode-go-proxy",
    "options": {
      "upstream": "opencode.ai",
      "forwarder": "127.0.0.1:18082",   // A 机填 127.0.0.1:18099
      "models": [
        "opencode-go/muse-ember-1.1",
        "opencode-go/beam-contributor"
      ]
    }
  }
]
```

改完运行 `opencode reload`（必要时 `opencode service restart`）。以后新增地区受限模型只改 `options.models`（格式 `providerID/modelID`），不用动插件代码、转发器或 Clash 规则；若转发器改了监听端口，也只改 `options.forwarder`。**不要**另外新建 provider 或复制 API Key——原生 `opencode-go` 会话 token 由 OpenCode 自己签发和刷新（形如 `Bearer st_...`，存于 SQLite 之外、会轮换，静态复制很快过期）。

---

## 4. 验收（四层都过才算成功）

```powershell
# a) 两个受限模型都能正常回答（直连时会报 RegionError）
opencode run --model opencode-go/muse-ember-1.1 "Reply with OK"
opencode run --model opencode-go/beam-contributor "Reply with OK"

# b) 转发器日志出现请求且带 auth/session
$dir = Join-Path $env:USERPROFILE '.config\opencode\go-proxy'
Get-Content "$dir\err.log" -Tail 5
# 期望：muse 出现 GET/POST /zen/go/v1/responses auth="Bearer ..." session=true；
#       beam 出现 POST /zen/go/v1/chat/completions auth="Bearer ..." session=true

# c) Clash 里该连接源端口是 18083–18098，链是海外节点（而不是 DIRECT）
$cv = Join-Path $env:APPDATA 'io.github.clash-verge-rev.clash-verge-rev'
$secret = ((Select-String -Path "$cv\clash-verge.yaml" -Pattern '^secret:\s*(.+)$').Matches[0].Groups[1].Value).Trim()
$cs = (Invoke-RestMethod 'http://127.0.0.1:9097/connections' -Headers @{ Authorization = "Bearer $secret" }).connections
$cs | Where-Object { $_.metadata.host -eq 'opencode.ai' } |
  ForEach-Object { "$($_.metadata.sourceIP):$($_.metadata.sourcePort) -> $($_.chains -join ' > ')" }
# 期望同时看到 127.0.0.1:1808x -> <海外节点> > Proxy，以及 198.18.x.x -> DIRECT

# d) 其它模型仍直连（转发器日志行数不变）
$before = (Get-Content "$dir\err.log").Count
opencode run --model opencode-go/hy4-flash "Reply with OK"
"forwarder lines: $before -> $((Get-Content "$dir\err.log").Count)"   # 应相等
```

---

## 5. 排障与回滚

| 症状 | 原因 / 处理 |
|---|---|
| `RegionError: This model is not available in your country` | 插件没生效、模型没写进 `plugins[].options.models`（须为 `providerID/modelID`），或 WebSocket 分支没改写：确认 `plugins` 对象里的 `package` 是 `./plugins/opencode-go-proxy`、`opencode reload` 已执行、`ws.handshake` 判断的是 `wss://`（不是 `https://`）、转发器日志有对应请求路径（如 `/zen/go/v1/responses` 或 `/zen/go/v1/chat/completions`） |
| `502 go-proxy error: EOF` / `ECONNRESET` | Clash Verge 刚重启 mixed 端口未就绪，或海外节点抖动；等 mixed 端口返回 200 再试，转发器已内置 3 次重试 |
| 转发器报 `Only one usage of each socket address` | 源端口池耗尽（>16 并发）或 18083–18098 被别的程序占用；调大 `-port-count` 并同步增加 Clash `SRC-PORT` 行 |
| 订阅更新后规则失效 | Clash Verge 规则扩展文件被重置，重新执行第 2 步插入 16 条 `SRC-PORT` |
| `OpenCode Go requires an API key` | 说明另建了自定义 provider 且没填凭据；本方案不需要自定义 provider，删掉它、用原生 `opencode-go` |

**回滚**：删掉 `opencode.json` 里 `package` 为 `./plugins/opencode-go-proxy` 的插件项并 `opencode reload`；停掉并删除 `go-proxy.exe` 与 `Startup\OpenCodeGoProxy.vbs`；从两份 Clash 规则扩展里删掉 16 行 `SRC-PORT,1808x,Proxy` 后重启 Clash Verge。
