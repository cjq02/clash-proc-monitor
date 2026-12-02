# Clash Verge 直连规则：给 agent 的操作手册

给「另一台机器」（默认是 **CJQ-HOME**）加/改直连规则时照这个做。
只改 Clash Verge 的**规则扩展 YAML**，不碰订阅本身。**改完必须重启 Clash Verge**。

前置：Clash Verge Rev 已安装并在跑、mihomo 外部控制器可用（`enable_external_controller: true`）。

---

## 0. 这台机器要不要做

```powershell
$cv = Join-Path $env:APPDATA 'io.github.clash-verge-rev.clash-verge-rev'
Test-Path $cv                      # True 才继续
Get-ChildItem "$cv\profiles" -Filter '*.yaml' | Select-Object Name,LastWriteTime
```

如果 `profiles.yaml` 里已有目标域名（见第 3 步的 `-match` 判断），说明做过，跳过编辑、只做第 4、5 步验证。

---

## 1. 先读这台的 uid（**别照抄别的机器**）

订阅 uid、规则扩展文件名每台机器都不一样，必须现读：

```powershell
$cv = Join-Path $env:APPDATA 'io.github.clash-verge-rev.clash-verge-rev'
Select-String -Path "$cv\profiles.yaml" -Pattern '^current:'

# 打印「订阅名 → 它用的规则扩展文件」
$cur = $null; $type = $null; $name = $null
foreach ($l in Get-Content "$cv\profiles.yaml") {
  if     ($l -match '^- uid:\s*(\S+)')      { $cur = $Matches[1]; $type = $null; $name = $null }
  elseif ($l -match '^\s+type:\s*(\S+)')    { $type = $Matches[1] }
  elseif ($l -match '^\s+name:\s*(.+)$')    { $name = $Matches[1].Trim() }
  elseif ($l -match '^\s+rules:\s*(\S+)' -and $type -eq 'remote') {
    "{0,-14} uid={1,-14} rules={2}.yaml" -f $name, $cur, $Matches[1]
  }
}
```

期望输出（A 机示例，B 机的 uid 一定不同）：

```
trojanflare    uid=R4YVSd88lG4g    rules=r8NQiTBofWqV.yaml
xsus           uid=Rgkrxen3wgsv    rules=rl8bGW8gdCgl.yaml
```

B 机（CJQ-HOME）2026-11-30 现读，供对照：

```
trojanflare    uid=R5wbtyYIREJG    rules=rlZcXK2ZXef7.yaml
xsus（当前）    uid=RcEHIoZKZnJJ    rules=rNSv2XkE5S4q.yaml
```

要点：

- `current:` 是**现在生效**的订阅 uid；
- 每个 `type: remote` 条目都有一个 `option.rules`，那才是规则扩展文件 `profiles\<rules>.yaml`；
- 两个订阅都要加，否则切订阅后规则失效。

---

## 2. 确认域名直连可达（不可达就别加）

```powershell
$cv     = Join-Path $env:APPDATA 'io.github.clash-verge-rev.clash-verge-rev'
$secret = ((Select-String -Path "$cv\clash-verge.yaml" -Pattern '^secret:\s*(.+)$').Matches[0].Groups[1].Value).Trim()
$h      = @{ Authorization = "Bearer $secret" }
foreach ($u in @('https://downloads.marketplace.jetbrains.com/','https://plugins.jetbrains.com/')) {
  try { $r = Invoke-RestMethod "http://127.0.0.1:9097/proxies/DIRECT/delay?timeout=5000&url=$([uri]::EscapeDataString($u))" -Headers $h -TimeoutSec 10
        "DIRECT $u -> $($r.delay) ms" }
  catch { "DIRECT $u -> FAIL（不要加它）" }
}
```

A 机 2026-11-30 实测：`downloads.marketplace.jetbrains.com` 320 ms（可达，但只有 0.2–0.6 MB/s）；`download.jetbrains.com` 504（**别加**）。
B 机同日实测：`downloads.marketplace.jetbrains.com` 337 ms，直连实测 **~17 MB/s**（318MB 十几秒）—— 同一域名两台机器速度差 30 倍，**必须在目标机器上测**。

> `delay` 报 503 **不等于不可达**。B 机上 `saasexch.co` / `vscode-cdn.net` 的裸域没有 A 记录（通配子域正常，`test.vscode-cdn.net` 404）；`saasexch.com` 裸域证书是 `CN=*.saasexch.com`、不匹配裸域，`curl` 报 `SEC_E_WRONG_PRINCIPAL`，加 `-k` 就正常返回 404。要拿实际在用的子域（`www.` / `api.`）测，或直接 `curl -k -x http://127.0.0.1:<mixed> https://<域名>/` 看 `http_code`。

`delay` 只证明「连得上」，不保证快。**大文件域名加完要按第 5 步的实测速率决定要不要留。**

---

## 3. 加规则（幂等，两份文件都加）

```powershell
$cv  = Join-Path $env:APPDATA 'io.github.clash-verge-rev.clash-verge-rev'
$dom = 'downloads.marketplace.jetbrains.com'   # 要加的域名
$add = "  - 'DOMAIN-SUFFIX,$dom,DIRECT'"

foreach ($f in 'r8NQiTBofWqV.yaml','rl8bGW8gdCgl.yaml') {   # ← 换成第 1 步查到的文件名
  $p = Join-Path "$cv\profiles" $f
  $t = Get-Content $p -Raw
  if ($t -match [regex]::Escape("DOMAIN-SUFFIX,$dom,")) { "skip  $f（已存在）"; continue }
  $nl  = if ($t.Contains("`r`n")) { "`r`n" } else { "`n" }   # 跟随文件原有换行，别混用
  $pos = $t.LastIndexOf("${nl}append:")
  if ($pos -lt 0) { "WARN  $f 找不到 append: 段，手动加"; continue }
  $pos = ($t.Substring(0, $pos) -replace "[\r\n]+$", '').Length   # 贴到 prepend 最后一项后面，不留空行
  Set-Content $p $t.Insert($pos, "$nl$add") -NoNewline -Encoding utf8
  "added $f"
}
```

插完用 `Get-Content <文件> -Raw` 看一眼：新行应该是 `prepend` 列表的**最后一项**，文件其余部分不动。重复执行会打印 `skip`（幂等）。

规则扩展文件的形状（`append` / `delete` 留空，只往 `prepend` 里塞）：

```yaml
prepend:
  - 'DOMAIN-SUFFIX,opencode.ai,DIRECT'
  - 'DOMAIN-SUFFIX,downloads.marketplace.jetbrains.com,DIRECT'
append: []
delete: []
```

A 机现有内容（**参考，不要整段照抄到 B 机**）：

| 域名 | 为什么直连 |
|---|---|
| `opencode.ai` | 占大头流量，省额度 |
| `registry.npmjs.org`、`vscode-cdn.net` | 开发依赖下载 |
| `saasexch.com`、`saasexch.co` | 业务站点 |
| `speed.cloudflare.com` | 测速校准，不想算进额度 |
| `www.workbuddy.ai`、`w.hcaptcha.com`、`91.189.91.157:123` | 早期零散规则 |
| `downloads.marketplace.jetbrains.com` | JetBrains 插件整包（Qoder 一次 318 MB） |
| `download.codebuddy.ai` | WorkBuddyAI 更新包，2026-12-02 一天 514 MB；Tencent COS，DIRECT 探测 462 ms |
| `openai.gallerycdn.vsassets.io` | VS Code 扩展市场 CDN，2026-12-02 为 367 MB；DIRECT 探测 214 ms。注意和 `vscode-cdn.net` 不是一家，现有规则盖不住 |

---

## 4. 让配置生效：重启 Clash Verge

运行时配置是 Clash Verge **启动时**生成的，改文件不会自动重载；也不要直接改 runtime（`C:\ProgramData\clash-verge-service\...\runtime` 受 SAFE_PATHS 限制，且下次启动会被覆盖）。

```powershell
$exe = (Get-Process clash-verge -ErrorAction Stop).Path   # 别猜安装路径，直接问进程
Get-Process clash-verge | Stop-Process -Force
Start-Sleep -Seconds 3
Start-Process $exe
Start-Sleep -Seconds 12
Get-Process clash-verge,verge-mihomo | Select-Object Id,ProcessName,StartTime
```

> 12 秒只是下限：2026-12-02 实测 mihomo 花了约 **2 分钟**才真正就绪（进程 PID 都换了），期间 9097 能 TCP 连上但 HTTP 不回、7897 代理也超时。**必须轮询到 `/version` 有响应再往下走**，别看到进程在就以为好了。

会断流几秒（代理连接重连），属正常。**重启后先确认 mihomo 活着再往下走**：

```powershell
(Invoke-RestMethod 'http://127.0.0.1:9097/version' -Headers $h).version
```

---

## 5. 验证（三层都过才算成功）

**a) 规则进了内核，且在 `MATCH` 之前**

```powershell
$rules = (Invoke-RestMethod 'http://127.0.0.1:9097/rules' -Headers $h).rules
$i = 0; $matchAt = 0; $hitAt = 0
foreach ($r in $rules) {
  $i++
  if ($r.type -eq 'Match' -and -not $matchAt) { $matchAt = $i }
  if ($r.payload -like '*jetbrains*') { $hitAt = $i; "#$i $($r.type) $($r.payload) -> $($r.proxy)" }
}
"MATCH at #$matchAt, 目标规则 at #$hitAt, ok=$($hitAt -gt 0 -and $hitAt -lt $matchAt)"
```

期望：`#9 DomainSuffix downloads.marketplace.jetbrains.com -> DIRECT`、`MATCH at #663`、`ok=True`（行数随订阅不同，只要目标规则位次小于 MATCH 即可）。

**b) 实测链路（关键：跳转后的 CDN 域名才算数）**

```powershell
$mixed = (Select-String -Path "$cv\verge.yaml" -Pattern '^verge_mixed_port:\s*(\d+)').Matches[0].Groups[1].Value
$url = 'https://plugins.jetbrains.com/pluginManager?os=Windows%2011.0&build=IU-261.23567.138&id=com.alibabacloud.intellij.cosy'
$job = Start-Job { param($u,$p) curl.exe -sS -x "http://127.0.0.1:$p" -L --max-time 8 --limit-rate 150k -o NUL $u } -ArgumentList $url,$mixed
for ($i=0; $i -lt 25; $i++) {
  Start-Sleep -Milliseconds 300
  (Invoke-RestMethod 'http://127.0.0.1:9097/connections' -Headers $h).connections |
    Where-Object { $_.metadata.host -like '*jetbrains*' } |
    ForEach-Object { "{0} -> {1}" -f $_.metadata.host, ($_.chains -join ' > ') }
}
Remove-Job $job -Force
```

期望（A 机实测，重复行去重后）：

```
plugins.jetbrains.com -> 新加坡-PRO-FW-SG1-流量倍率:1 > Proxy   ← 301/302 跳转，几 KB，留着走代理
downloads.marketplace.jetbrains.com -> DIRECT                   ← 真正的 318 MB 包
```

> curl 报 `(28) Operation timed out`、`-w` 打出 `000` 都是正常的 —— `--limit-rate` + 8 秒没下完，目的只是让连接活久一点好抓 `/connections`。

顺带能量出直连速率：`--limit-rate 0` 跑 15 秒，`-w '%{speed_download}'`，低于 ~1 MB/s 就要权衡（A 机 0.2–0.6 MB/s，318 MB 约 9 分钟；走新加坡约 30 秒）。

**c) 面板里记到 `DIRECT` 名下（不占订阅额度）** — 这台机器装了 clash-proc-monitor 才有，没有就跳过

```powershell
$now = [DateTimeOffset]::Now
curl.exe "http://127.0.0.1:18081/api/drill?start=$($now.AddMinutes(-5).ToUnixTimeSeconds())&end=$($now.ToUnixTimeSeconds())&primary=proc&value=curl.exe&secondary=chain&sub=all"
```

期望 `items` 里有 `{"label":"DIRECT", ...}` 且字节数对得上。等 15 秒再查（落盘间隔）。

---

## 6. 回滚

删掉那一行（`- 'DOMAIN-SUFFIX,<域名>,DIRECT'`），然后重跑第 4 步。

---

## 7. 坑

- **每台机器 uid 不同**，`r8NQiTBofWqV.yaml` 只是 A 机 trojanflare 的文件名，B 机一定不一样。
- **只改当前 profile 不够**：切订阅就失效，所有 `type: remote` 的 `option.rules` 都要加。
- **别用 `PUT /configs` 热加载**：runtime 路径受 SAFE_PATHS 限制，塞整份 `payload` 会重置分组选择；重启 Clash Verge 才是官方路径。
- **`DOMAIN-SUFFIX` 匹配不了裸 IP**，也不匹配「跳转前的域名」。JetBrains 的下载是 `plugins.jetbrains.com` 302 到 `downloads.marketplace.jetbrains.com`，要加的是后者。
- **同一家的域名别一锅端**：`download.jetbrains.com` 直连 504，加了只会变慢。
- **直连是拿速度换额度**，不是越快越好；加完一定按 5b 实测速率。
- 规则是 `prepend`，会插在订阅规则最前面，影响面最大——只加确认过的域名。
- 改完 YAML 用 UTF-8（PS 7 的 `Set-Content -Encoding utf8` 就行）；老 PowerShell 5.1 会写 BOM，Clash Verge 能读但没必要。

---

## 8. 怎么找下一个该直连的域名

在装 clash-proc-monitor 的机器上，先看谁在吃额度，再按域名下钻：

```powershell
$now = [DateTimeOffset]::Now
$t0  = [DateTimeOffset]::new($now.Year,$now.Month,$now.Day,0,0,0,$now.Offset).ToUnixTimeSeconds()
$e   = $now.ToUnixTimeSeconds()
# 1) 今天谁耗额度最多（仅代理）
curl.exe "http://127.0.0.1:18081/api/aggregate?start=$t0&end=$e&dimension=proc&exclude_direct=1&sub=all&limit=15"
# 2) 某个进程打到哪些域名
curl.exe "http://127.0.0.1:18081/api/drill?start=$t0&end=$e&primary=proc&value=idea64.exe&secondary=host&exclude_direct=1&sub=all"
```

确认「大、可直连、不常变」再按第 2–5 步加。例：2026-11-30 就是这么发现 IDEA 里 Qoder 插件一次更新吃了 309 MB。

---

## 9. 验收清单

- [ ] 第 1 步拿到的**每个** `rules=*.yaml` 里都有目标域名
- [ ] Clash Verge 重启过，`/version` 有响应
- [ ] `/rules` 里规则在 `MATCH` 之前，目标是 `DIRECT`
- [ ] `/connections` 实测：目标 CDN 域名 `-> DIRECT`
- [ ] 面板近 5 分钟该流量记在 `DIRECT` 下
- [ ] 在 AGENTS.md「本机 X」段落记一句改了什么、什么时候改的
