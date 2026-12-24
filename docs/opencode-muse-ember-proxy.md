# OpenCode 只给 Muse Ember 1.1 走代理（B 机已实施，A 机照此操作）

> 2026-12-24 在 CJQ-HOME 验证通过。目标：使用 `opencode-go/muse-ember-1.1` 时请求走海外代理，**其它模型一律国内直连**，并且不改动 OpenCode 原生登录态、不用静态 API Key。

## 背景

- Muse Ember 1.1（Meta）在 OpenCode Go 的模型目录里标了 `limited_regions: true`，中国大陆出口会报 `RegionError: This model is not available in your country`。
- 但 `docs/direct-rules.yaml` 里有 `DOMAIN-SUFFIX,opencode.ai,DIRECT`（省额度、让其它 Go 模型直连），所以 `opencode.ai` 默认直连。
- OpenCode 本身**没有「按模型指定代理」的配置**：`HTTP_PROXY` / `HTTPS_PROXY` / `NO_PROXY` 是进程级、按目标主机生效，而 `opencode-go` 全部模型都打同一个域名 `opencode.ai`。
- 因此用「**本机转发器 + Clash 源端口规则 + OpenCode 插件**」实现按模型分流：插件只把 `muse-ember-1.1` 的请求改写到本机转发器，转发器固定源端口连 Clash，Clash 用 `SRC-PORT` 规则把这些连接强制送到海外代理组 `Proxy`，其余 `opencode.ai` 连接仍然命中 `DOMAIN-SUFFIX,opencode.ai,DIRECT`。

```text
opencode-go/muse-ember-1.1 ─(插件改写到 ws/http://127.0.0.1:18082)─> go-proxy.exe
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

# OpenCode 已登录 Go 且能看到 muse-ember-1.1
opencode auth list
opencode models | Select-String 'muse-ember'
```

- 需要 Go 工具链：A 机在 `%LOCALAPPDATA%\Programs\go\bin`（见根目录 `AGENTS.md`）。
- 转发器零第三方依赖，也可以直接从 B 机拷 `go-proxy.exe`，但建议按下面源码自行编译。

---

## 1. 本机转发器 `go-proxy`

目录：`%USERPROFILE%\.config\opencode\go-proxy\`

**`go.mod`**
```go
module go-proxy

go 1.22
```

**`main.go`**
```go
// opencode-go-proxy: local HTTP reverse proxy that sends requests to
// https://opencode.ai through Clash's mixed port from a dedicated source-port
// range, so a Clash "SRC-PORT" rule can force those requests onto an overseas
// proxy node without affecting any other opencode.ai traffic.
//
// Zero third-party dependencies. Streams SSE + WebSocket upgrade responses.
package main

import (
	"bufio"
	"context"
	"flag"
	"fmt"
	"log"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"time"
)

type bufferedConn struct {
	net.Conn
	r *bufio.Reader
}

func (c *bufferedConn) Read(p []byte) (int, error) { return c.r.Read(p) }

func main() {
	listen := flag.String("listen", "127.0.0.1:18082", "local HTTP listen address")
	clash := flag.String("clash", "127.0.0.1:7897", "Clash mixed-port address")
	portStart := flag.Int("port-start", 18083, "first TCP source port for Clash connections")
	portCount := flag.Int("port-count", 16, "number of consecutive source ports")
	flag.Parse()

	target, _ := url.Parse("https://opencode.ai")

	dialClash := func(ctx context.Context) (net.Conn, error) {
		var lastErr error
		for i := 0; i < *portCount; i++ {
			d := net.Dialer{
				Timeout:   5 * time.Second,
				LocalAddr: &net.TCPAddr{IP: net.ParseIP("127.0.0.1"), Port: *portStart + i},
			}
			c, err := d.DialContext(ctx, "tcp", *clash)
			if err == nil {
				return c, nil
			}
			lastErr = err
		}
		return nil, fmt.Errorf("dial clash %s from ports %d-%d: %w", *clash, *portStart, *portStart+*portCount-1, lastErr)
	}

	transport := &http.Transport{
		Proxy:                 nil, // dial Clash directly, never consult env proxies
		MaxIdleConns:          16,
		IdleConnTimeout:       60 * time.Second,
		ResponseHeaderTimeout: 5 * time.Minute,
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			var lastErr error
			for attempt := 0; attempt < 3; attempt++ {
				c, err := dialClash(ctx)
				if err != nil {
					lastErr = err
					continue
				}
				req := fmt.Sprintf("CONNECT %s HTTP/1.1\r\nHost: %s\r\n\r\n", addr, addr)
				if _, err := c.Write([]byte(req)); err != nil {
					c.Close()
					lastErr = err
					continue
				}
				br := bufio.NewReader(c)
				resp, err := http.ReadResponse(br, &http.Request{Method: "CONNECT"})
				if err != nil {
					c.Close()
					lastErr = fmt.Errorf("clash CONNECT %s: %w", addr, err)
					continue
				}
				resp.Body.Close()
				if resp.StatusCode != http.StatusOK {
					c.Close()
					lastErr = fmt.Errorf("clash CONNECT %s: %s", addr, resp.Status)
					continue
				}
				return &bufferedConn{Conn: c, r: br}, nil
			}
			return nil, lastErr
		},
	}

	rp := &httputil.ReverseProxy{
		Transport: transport,
		Rewrite: func(pr *httputil.ProxyRequest) {
			pr.SetURL(target)
			pr.Out.Host = target.Host
			auth := pr.Out.Header.Get("Authorization")
			if len(auth) > 16 {
				auth = auth[:16] + "...(len=" + fmt.Sprint(len(auth)) + ")"
			}
			log.Printf("%s %s auth=%q session=%v", pr.Out.Method, pr.Out.URL.Path,
				auth, pr.Out.Header.Get("x-opencode-session") != "")
		},
		ErrorHandler: func(w http.ResponseWriter, r *http.Request, err error) {
			log.Printf("proxy error: %s %s -> %v", r.Method, r.URL.Path, err)
			w.Header().Set("Content-Type", "text/plain; charset=utf-8")
			w.WriteHeader(http.StatusBadGateway)
			fmt.Fprintf(w, "go-proxy error: %v\n", err)
		},
	}

	log.Printf("go-proxy listening on %s -> %s via Clash %s (src-ports=%d-%d)",
		*listen, target.Host, *clash, *portStart, *portStart+*portCount-1)
	srv := &http.Server{
		Addr:              *listen,
		Handler:           rp,
		ReadHeaderTimeout: 30 * time.Second,
	}
	log.Fatal(srv.ListenAndServe())
}
```

**编译并启动**
```powershell
$env:Path = "$env:LOCALAPPDATA\Programs\go\bin;$env:Path"
$dir = Join-Path $env:USERPROFILE '.config\opencode\go-proxy'
Set-Location $dir
go build -trimpath -o go-proxy.exe .
Start-Process -FilePath "$dir\go-proxy.exe" -WorkingDirectory $dir -WindowStyle Hidden `
  -RedirectStandardOutput "$dir\out.log" -RedirectStandardError "$dir\err.log"
Start-Sleep -Seconds 1
Get-Content "$dir\err.log" -Tail 3
```

**开机自启**：在 `%APPDATA%\Microsoft\Windows\Start Menu\Programs\Startup\OpenCodeGoProxy.vbs` 放（ASCII-only）：
```vbs
' Start opencode-go-proxy hidden at logon (routes only Muse Ember 1.1 via Clash proxy)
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

## 3. OpenCode 插件（按模型改写到转发器）

目录：`%USERPROFILE%\.config\opencode\plugins\muse-proxy\index.js`（如已有目录直接放进去）：

```js
// Route only opencode-go/muse-ember-1.1 requests through the local go-proxy
// forwarder (127.0.0.1:18082 -> Clash src-ports 18083-18098 -> overseas proxy
// node). All other models keep their normal direct connection.
//
// The native opencode-go provider is untouched, so OpenCode manages the Go
// session token and x-opencode-session header automatically.
export default {
  id: "muse-proxy",
  setup(ctx) {
    ctx.session.hook("http.request", (event) => {
      const model = event.model;
      const req = event.request;
      if (!model || model.providerID !== "opencode-go" || model.id !== "muse-ember-1.1") return;
      if (!req.url.startsWith("https://opencode.ai/")) return;
      const target = "http://127.0.0.1:18082" + req.url.slice("https://opencode.ai".length);
      const headers = new Headers(req.headers);
      const init = { method: req.method, headers };
      if (req.method !== "GET" && req.method !== "HEAD") init.body = req.body;
      event.request = new Request(target, init);
    });
    // Muse Ember 1.1 默认走 OpenAI Responses 的 WebSocket 通道
    ctx.session.hook("experimental.ws.handshake", (event) => {
      const model = event.model;
      if (!model || model.providerID !== "opencode-go" || model.id !== "muse-ember-1.1") return;
      if (!event.url.startsWith("wss://opencode.ai/")) return;
      event.url = "ws://127.0.0.1:18082" + event.url.slice("wss://opencode.ai".length);
    });
  },
};
```

在全局 `C:\Users\<用户>\.config\opencode\opencode.json` 里加（保留原有内容，只是追加数组项）：

```jsonc
"plugins": ["./plugins/muse-proxy"]
```

配置保存即热加载；必要时 `opencode service restart`。**不要**另外新建 provider 或复制 API Key——原生 `opencode-go` 会话 token 由 OpenCode 自己签发和刷新（形如 `Bearer st_...`，存于 SQLite 之外、会轮换，静态复制很快过期）。

---

## 4. 验收（四层都过才算成功）

```powershell
# a) Muse Ember 能正常回答（直连时会报 RegionError）
opencode run --model opencode-go/muse-ember-1.1 "Reply with OK"

# b) 转发器日志出现请求且带 auth/session
$dir = Join-Path $env:USERPROFILE '.config\opencode\go-proxy'
Get-Content "$dir\err.log" -Tail 5
# 期望：GET /inference/go/openai/v1/responses auth="Bearer st_...(len=46)" session=true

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
| `RegionError: This model is not available in your country` | 插件没生效或 WebSocket 分支没改写：确认 `plugins` 已含 `./plugins/muse-proxy`、`ws.handshake` 判断的是 `wss://`（不是 `https://`）、转发器日志有 `GET /inference/go/openai/v1/responses` |
| `502 go-proxy error: EOF` / `ECONNRESET` | Clash Verge 刚重启 mixed 端口未就绪，或海外节点抖动；等 mixed 端口返回 200 再试，转发器已内置 3 次重试 |
| 转发器报 `Only one usage of each socket address` | 源端口池耗尽（>16 并发）或 18083–18098 被别的程序占用；调大 `-port-count` 并同步增加 Clash `SRC-PORT` 行 |
| 订阅更新后规则失效 | Clash Verge 规则扩展文件被重置，重新执行第 2 步插入 16 条 `SRC-PORT` |
| `OpenCode Go requires an API key` | 说明另建了自定义 provider 且没填凭据；本方案不需要自定义 provider，删掉它、用原生 `opencode-go` |

**回滚**：删掉 `opencode.json` 里的 `"./plugins/muse-proxy"`；停掉并删除 `go-proxy.exe` 与 `Startup\OpenCodeGoProxy.vbs`；从两份 Clash 规则扩展里删掉 16 行 `SRC-PORT,1808x,Proxy` 后重启 Clash Verge。
