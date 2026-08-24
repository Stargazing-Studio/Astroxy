# Astroxy — 前端↔后端 API 契约 (v2)

这是 Next.js 前端(`web/`,Astroxy UI)与 Go 后端之间的绑定契约。后端与前端 agent 都必须严格遵守。JSON 字段名为 camelCase 且必须精确匹配。

Base URL:同源(前端由后端在 `/` 提供)。API 在 `/api` 下。WebSocket 在 `/api/ws`。

认证:`POST /api/auth/login` 建立会话。前端把 session token 存在 localStorage(`ep_session`)。受保护的 `/api/*` 端点(除 `/api/auth/*`、`/api/sub*`、`/api/health`、`/api/metrics` 外)需要有效会话 — 接受 `Authorization: Bearer <token>` 头 **或** `session` cookie。浏览器 WebSocket 无法设头,可用 `?token=` 查询参数。缺失/无效 → 401。前端 auth-context 纯客户端会话簿记;后端每次受保护调用都须验证 token。默认密码来自 config(`auth.password`),默认 `admin`。成功返回 `{ token, expires_at }`。登录失败按客户端 IP 锁定:锁定窗口内再尝试直接 `429 Too Many Requests` + `Retry-After: <seconds>` 头,响应体 `{ "error": "..." }`。

所有列表端点在 UI 分页处支持分页:`?page=1&size=25`。分页列表响应:`{ items: [], total: number }`。非分页列表返回裸数组。

---

## 1. 认证
- `POST /api/auth/login`
  - body:`{ password: string, remember: boolean }`
  - 200:`{ token: string, expires_at: string(ISO) }`;401:`{ error: string }`
  - 429:登录限流(per-IP 锁定),`Retry-After: <seconds>` 头 + `{ error: string }`
- `POST /api/auth/logout` — 受保护;200 `{ ok: true }`
- `GET /api/auth/session` — 受保护;200 `{ authenticated: true, expires_at: string }`(用于 rehydrate/校验)

## 2. Dashboard / Stats
- `GET /api/stats` →
  ```json
  {
    "totalNodes": number,
    "healthyNodes": number,
    "pendingNodes": number,
    "unavailableNodes": number,
    "blacklistedNodes": number,
    "disabledNodes": number,
    "currentUploadSpeed": number,   // bytes/sec,0 表示 entry listener 关闭
    "currentDownloadSpeed": number,
    "totalUpload": number,          // 累计 bytes
    "totalDownload": number,
    "byStatus": { "healthy": N, "pending": N, "unavailable": N, "blacklisted": N, "disabled": N },
    "byProtocol": { "HTTP": N, "HTTPS": N, "SOCKS5": N, "SOCKS4": N, "SS": N, "VMess": N, "Trojan": N, "VLESS": N, "TUIC": N, "Hysteria2": N, "AnyTLS": N },
    "byRegion": { "Asia Pacific": N, "Europe": N, "North America": N, "Oceania": N, "Other": N },
    "byCountry": { "US": N, "JP": N, "..." : N },
    "byTier": { "ultrafast": N, "fast": N, "medium": N, "slow": N, "auto": N }
  }
  ```

  > `byProtocol` 的 key 是 `protocolLabel(scheme)` 大写化的协议标签(11 种)。未匹配的 scheme 以原始小写串回退。`byTier` 用 `model.SpeedTier(latencyMs)`。

## 3. Nodes(代理节点)
Node JSON(所有节点响应的单对象 shape):
```json
{
  "id": "string",
  "name": "string",
  "protocol": "HTTP|HTTPS|SOCKS5|SOCKS4|SS|VMess|Trojan|VLESS|TUIC|Hysteria2|AnyTLS",
  "host": "string",
  "port": number,
  "region": "string",
  "country": "string",
  "countryCode": "string",
  "status": "healthy|pending|unavailable|blacklisted|disabled",
  "latency": number,            // ms,0 = 未知
  "activeConnections": number,  // 实时,0 表示 listener 关闭
  "successCount": number,       // probe 存活计数(checker/scheduler 探测路径)
  "failureCount": number,       // probe 失败计数
  "forwardSuccessCount": number, // 真实转发成功(entry listener,内存 metrics overlay)
  "forwardFailureCount": number, // 真实转发失败(entry listener,内存 metrics overlay)
  "source": "string",
  "latestError": "string|null",
  "uploadTotal": number,        // bytes
  "downloadTotal": number,      // bytes
  "lastSuccessAt": "ISO|null",
  "lastFailureAt": "ISO|null",
  "createdAt": "ISO",
  "speedTier": "ultrafast|fast|medium|slow|auto",
  "anonymity": "transparent|anonymous|elite|unknown",
  "ipQualityScore": number,     // 0-100;0 = 未评估(死节点或无 DB)
  "ipQualityType": "residential|datacenter|vpn|tor|proxy|unknown|\"\"",
  "asn": number,                // AS 号,0 = 未知
  "asOrg": "string",            // AS 组织名,"" = 未知
  "raw": "string"               // 订阅类来源的原始 uri/config
}
```

字段说明:

- **`successCount` / `failureCount`** — probe 存活计数,由 checker/scheduler 探测路径递增,持久化在 model 上。
- **`forwardSuccessCount` / `forwardFailureCount`** — 真实转发成败,entry listener 写入 `metrics` store(内存,非持久化),由 `nodeDTOWithMetrics(p, m)` overlay 到 DTO;`m` 为 nil 时(如测试)保持 0。entry listener 从不触碰 `model.SuccessCount`。
- **`ipQualityScore` / `ipQualityType` / `asn` / `asOrg`** — 离线评分(`internal/ipquality`),仅在节点测活确认存活后、对出口 IP 评估。0 + 空 type 表示未评估。ASN/ASOrg 来自 MaxMind GeoLite2-ASN。
- **`status`** — 由 `Proxy.CurrentStatus()` 派生:`blacklisted`/`disabled` 显式优先 → `Enabled=false` → `disabled` → `LastCheck` 零值 → `pending` → `Alive=true` → `healthy`,否则 `unavailable`。
- **`speedTier`** — `model.SpeedTier(latencyMs)`:`<200`=ultrafast、`<500`=fast、`<1500`=medium、`>=1500`=slow、`<=0`=auto。

端点:

- `GET /api/nodes?search=&protocol=&region=&country=&status=&tier=&sort=&dir=&page=&size=` → `{ items: Node[], total }`
  - `protocol` 过滤值(大小写不敏感):`http`/`https`/`socks5`/`socks4`/`ss`/`vmess`/`trojan`/`vless`/`tuic`/`hysteria2`(别名 `hy2`)/`anytls`;空串 = 不过滤。
  - `status` 值:`healthy|pending|unavailable|blacklisted|disabled`(或省略取全部)
  - `sort`:`name|status|latency|successRate|country`;`dir`:`asc|desc`
- `GET /api/nodes/:id` → Node | 404
- `POST /api/nodes` — 添加手动节点。body:`{ name, protocol, host, port, ...optional }` → Node (201)
- `PUT /api/nodes/:id` — 更新节点(手动节点)。body:partial Node → Node
- `DELETE /api/nodes/:id` → 204
- `POST /api/nodes/:id/probe` → `{ latency, healthy, error }`(单节点健康探测,走 checker)
- `POST /api/nodes/:id/blacklist` → Node(status=blacklisted)
- `POST /api/nodes/:id/enable` → Node(启用,从 disabled 转 healthy)
- `POST /api/nodes/:id/disable` → Node(status=disabled)
- Bulk:`POST /api/nodes/bulk` body:`{ ids: string[], action: "probe"|"blacklist"|"enable"|"disable"|"remove" }` → `{ affected: number }`
- `GET /api/nodes/regions` → `["Asia Pacific","Europe","North America","Oceania","Other"]`

## 4. Sources
Source JSON:
```json
{
  "id": "string",
  "name": "string",
  "url": "string",
  "type": "subscription|manual|list|geonode|clash|base64",
  "format": "auto|base64|clash|json|raw|csv",
  "status": "active|error|refreshing",
  "enabled": boolean,
  "refreshInterval": "string (e.g. 6h)",
  "lastRefresh": "ISO|null",
  "nextRefresh": "ISO|null",
  "nodeCount": number,
  "quality": "excellent|good|fair|poor",
  "lastError": "string|null"
}
```
- `GET /api/sources` → Source[]
- `POST /api/sources` body:`{ name, url, format, refreshInterval, enabled }` → Source (201)
- `PUT /api/sources/:id` → Source
- `DELETE /api/sources/:id` → 204
- `POST /api/sources/:id/refresh` → `{ job_id }`(异步刷新)
- `POST /api/sources/refresh-all` → `{ job_id }`

## 5. Import(粘贴内容)
- `POST /api/import/parse` body:`{ content: string, format?: "auto"|"raw"|"base64"|"clash"|"json"|"csv" }` →
  `{ detectedFormat, valid, invalid, duplicate, errors: [{line, content, reason}] }`(预览,不落库)
- `POST /api/import` body:`{ content, format? }` → `{ imported, valid, invalid, duplicate }`(解析后作为 manual source 落库)

## 6. Health Check / Diagnostics jobs
- `POST /api/check` → `{ job_id }`(已在跑则返回同一 id)
- `GET /api/check/active` → `{ job_id, done, total, healthy, unhealthy }` | `{}` 无任务
- WebSocket `/api/ws` 流式 JSON 事件(生产代码实际发布):

  ```json
  { "type": "check.progress", "done": N, "total": N, "healthy": N, "unhealthy": N, "job_id": "string" }
  { "type": "check.done", "done": N, "total": N, "healthy": N, "unhealthy": N, "job_id": "string", "duration_ms": N }
  { "type": "fetch.start", "source": "string?", "job_id": "string?", "total": N }
  { "type": "fetch.done", "source": "string", "count": N, "job_id": "string", "err": "string?" }
  { "type": "fetch.error", "source": "string", "job_id": "string", "err": "string" }
  ```

  > 事件类型在 `internal/eventbus` 共定义 8 个,但 `log` / `traffic` / `node.event` 三类目前**无生产者发布**(仅有构造器与消费者脚手架)。WS Origin 校验由 `OriginPatterns` 从 `cfg.API.CORSOrigins` 派生(同源/缺失 Origin 放行);已移除 `InsecureSkipVerify: true`。有 bus 时 `streamBus` 发原始 `eventbus.Event`(`omitempty`);无 bus 时回退 `streamScheduler` 发更扁的 `{type,done,total,healthy,unhealthy,[job_id],[err]}`。

## 7. Diagnostics / Events / Logs
- `GET /api/events?limit=50` → HealthEvent[]
  ```json
  { "id":"string","nodeId":"string","nodeName":"string","type":"healthy|unhealthy|recovered|blacklisted","timestamp":"ISO","message":"string" }
  ```
- `GET /api/logs?limit=100&level=&search=` → `{ items: [{id, time, level, message, actor?, ip?}], total }`(事件日志;level 过滤 all/audit/info/warn/error)。后端维护 ring buffer(如最近 1000 条)。新增 `audit` 级别专记变更操作(POST/PUT/DELETE)的 actor + 客户端 IP;`/api/logs?level=audit` 即审计视图。`actor` 为 `"admin"`(会话/Bearer)或 `"key:<name>"`(X-API-Key)或系统日志时为空。
- `GET /api/traffic?hours=24` → `[{ timestamp, upload, download }]`(按小时桶;listener 关闭时为 0,后端合成 0 让图表能渲染)
- `GET /api/diagnostics/problematic?limit=5` → Node[](按失败率排序)
- `GET /api/diagnostics/top-traffic?limit=5` → Node[](按 downloadTotal 排序)
- `GET /api/diagnostics/error-distribution` → `[{ type, count }]`(聚合 latestError 分类:"Connection Timeout"、"Connection Refused"、"SSL Error"、"DNS Resolution"、"Other")
- `GET /api/diagnostics/latency-distribution` → `[{ range, count }]`(带:0-50、50-100、100-150、150-200、200+)
- `POST /api/diagnostics/reconnect` → `{ ok: true }`(no-op 标记;UI 用)

## 8. Config / Settings
Settings JSON(设置页整体保存该对象):
```json
{
  "systemName": "string",
  "logLevel": "debug|info|warn|error",
  "enableMetrics": boolean,
  "httpPort": number,
  "socksPort": number,
  "bindAddress": "string",
  "allowLan": boolean,
  "enableMultiPort": boolean,
  "portRangeStart": number,
  "portRangeEnd": number,
  "strategy": "round-robin|random|least-latency|least-connections|weighted",
  "maxRetries": number,
  "retryDelay": number,          // ms
  "healthCheckInterval": number, // seconds
  "healthCheckTimeout": number,  // seconds
  "unhealthyThreshold": number,
  "autoBlacklist": boolean,
  "autoRefresh": boolean,
  "refreshInterval": number,     // hours
  "refreshOnStartup": boolean,
  "enableGeoIP": boolean,
  "geoIPDatabase": "maxmind|ipinfo|ip2location",
  "preferredRegions": "string"
}
```
- `GET /api/config` → Settings(从不返回 `auth.password`;用 `hasPassword: true` 标记)
- `PUT /api/config` body:Settings → `{ ok: true, requiresReload: boolean }`(持久化到 config 文件;能热改的当场应用,listener/端口变更标记 needsReload)。`requiresReload` 仅在 **mode 切换(proxy↔distributor)** 或 **listener 端口变更(httpPort/socksPort)** 时为 `true` —— 这两类必须重启 listener 才能生效;其余字段(strategy、healthCheckInterval、healthCheckTimeout、maxRetries、retryDelay、unhealthyThreshold、autoBlacklist、nodeTTL、reaperInterval、refreshInterval 等)经 `entry.UpdateConfig` / `scheduler.UpdateConfig` / `source.Manager.Rebuild` 热加载,无需重启。
- `POST /api/config/reload` → `{ ok: true }`(用新配置重启 listener/scheduler)
- `logLevel` 现已生效:启动时由 `internal/logx` 解析为 debug/info/warn/error 分级 logger,作用于 main、scheduler、entry 的运行时日志(过滤 debug/info/warn/error);`PUT /api/config` 改 `logLevel` 持久化成功,但**当前需重启进程**才能让新级别作用于 logger(列为本轮已知限制,P2 计划接 onSave 热更新)。

## 8a. Entry 配置(独立段,持久化在同一 YAML)

`entry` 段与 `api/config` 的 Settings 对象分开管理,经 `/api/entry/keys` 端点热改(`api_keys` / `rules`);`auth_token` / `allow_private_targets` 等字段经 `PUT /api/config` 写入后热加载:

```yaml
entry:
  http_port: 0
  socks_port: 0
  bind_address: "0.0.0.0"
  allow_lan: true
  auth_token: ""                   # 全局入口 token(空则放行无限制)
  allow_private_targets: false     # false 时直连/转发拒私网目标(SSRF 过滤)
  api_keys:                       # per-client API key(可多客户端,各自可吊销)
    - name: "client-a"
      key: "<long-random-key>"
    - name: "client-b"
      key: "<another-long-random-key>"
  rules:                          # 域名路由规则(首条匹配胜出)
    - match: "*.cn"
      action: direct              # proxy | direct | reject
      target: ""                  # proxy 时可 pin 节点名;direct/reject 留空
    - match: "example.com"
      action: proxy
      target: "node-name-here"
    - match: "ads-tracker.com"
      action: reject
      target: ""
```

字段语义:

- `auth_token` — 全局入口 token;HTTP `Proxy-Authorization` 或 SOCKS5 用户名/密码匹配 `auth_token` 或任一 `api_keys[].key`(常量时间比较)。
- `allow_private_targets` — `false`(默认)时,直连分支与转发目标二次过 `IsBlockedURL` SSRF 过滤(loopback/RFC1918/CGNAT/cloud-metadata 等均拒)。
- `api_keys` — per-client,`name` 唯一(去空白),`key` 非空;短 key(<12)启动时告警。
- `rules` — 域名级;`*.suffix` 匹配严格子域(不含 apex),`*` 匹配任一域名,IP 字面量永不匹配(走默认 proxy)。

## 8b. Entry API Keys(per-client 管理)

受 admin session 保护。当后端未注入 `KeyManager`(entry 服务未启动)时返回 `503`。

- `GET /api/entry/keys` → `{ keys: [{ name: string, key: string }] }`(含 key 明文,admin only)
- `POST /api/entry/keys` body:`{ name: string, key: string }` → 201 `{ name, key }`(upsert,同名替换);校验失败 400
- `DELETE /api/entry/keys/:name` → 200 `{ ok: true, deleted: "<name>" }` 或 404

持久化 YAML 后经 `KeyManager.UpdateAPIKeys` + `UpdateRules` 热加载,无需重启 listener。

## 9. Subscriptions / Clash

后端生成六格式订阅(Clash YAML / V2ray base64 / Plain share-link / Surge / QuantumultX / Loon),支持过滤 + token gate;另有 `/api/sub/merge` 外部订阅合并端点。Clash 分组按 country 与 tier 两维(非矩阵)+ 复合组。

### `GET /api/sub` — 订阅输出

**公开路由**(Clash 客户端无会话)。当 `auth.sub_token` 非空时,需 `?token=<sub_token>` 查询参数 **或** `X-Sub-Token` 请求头匹配,否则 401。`sub_token` 为空(默认)时完全公开。

查询参数:

| 参数 | 取值 | 默认 | 作用 |
|---|---|---|---|
| `format` | `clash` / `v2ray` / `plain` / `surge` / `quantumult` / `loon` | `clash` | 输出格式 |
| `alive` | `true` / `false` | `true` | `false` 含死节点(清 store `Alive` 过滤) |
| `country` | ISO 码(如 `US`) | — | `store.Filter.Country` |
| `tier` | `ultrafast`/`fast`/`medium`/`slow`/`auto` | — | 后过滤(匹配 `model.SpeedTier`) |
| `group` | `country-US` / `tier-fast` | — | 后过滤(去前缀,匹配 country 或 tier) |
| `limit` | int | — | sort 后取最低延迟前 N |
| `sort` | `latency` / `quality` / `country` | `latency` | limit 前排序 |
| `token` | string | — | `auth.sub_token` 非空时必需(也可用 `X-Sub-Token` 头) |

响应格式:

- `clash` — `Content-Type: text/yaml; charset=utf-8`,`Content-Disposition: attachment; filename="astroxy.yaml"`,body = Clash YAML(`clash.Generate`)。响应头含 `subscription-userinfo: upload=N; download=N; total=N; expire=0`(聚合每节点 `UploadTotal`/`DownloadTotal`)、`profile-update-interval: 1`、`profile-title: base64("Astroxy")`。
- `v2ray` — `Content-Type: text/plain; charset=utf-8`,`attachment; filename="astroxy.txt"`,body = base64(逐行 join 的 share-link)。同上 `subscription-userinfo` 头。
- `plain` — `Content-Type: text/plain; charset=utf-8`,`attachment; filename="astroxy-plain.txt"`,body = 逐行 share-link(不 base64)。
- `surge` — `Content-Type: text/plain; charset=utf-8`,`attachment; filename="astroxy-surge.conf"`,body = Surge 节配置(`sub.Surge`,支持 ss/vmess/trojan/http/https/socks5;基础节,不含 `[General]`/`[Policy]`)。
- `quantumult` — `Content-Type: text/plain; charset=utf-8`,`attachment; filename="astroxy-quantumult.conf"`,body = QuantumultX 节配置(`sub.Quantumult`,支持 ss/vmess/trojan/http/https/socks5/anytls)。
- `loon` — `Content-Type: text/plain; charset=utf-8`,`attachment; filename="astroxy-loon.conf"`,body = Loon 节配置(`sub.Loon`,支持 ss/vmess/trojan/http/https/socks5/hysteria2/anytls)。
- 未知 format → 400 `unknown format %q`。

> **iOS 传输保真**:`surge` / `quantumult` / `loon` 渲染器(`internal/sub/proprietary.go`)按各客户端语法补齐传输字段,但受格式语法限制存在以下已知差异:
> - **ALPN**:Surge(`tls-alpn=`)与 Loon(`alpn=`)在 vmess/trojan 的 TLS 分支补齐;QuantumultX 的 `server_local` 语法无 ALPN 字段,故 QuanX 丢弃 ALPN(格式限制,无法表达)。
> - **gRPC**:Surge(`grpc=true`+`grpc-service-name=`)与 Loon(`transport=grpc`+`grpc-service-name=`)在 vmess/trojan 分支补齐;QuantumultX 无 gRPC 传输语法,gRPC 节回退为该协议的基础行(格式限制)。
> - **socks5 over TLS**:仅 Loon 支持(`over-tls` 跟随 `t.TLS`、`tls-name=t.SNI`);Surge 与 QuantumultX 的 socks5 无 over-TLS 语法,故保持裸 socks5(格式限制)。

Share-link 还原(`sub.URI(p)` 按 scheme):`http/https/socks5/socks4` → `scheme://[user[:pass]@]host:port#name`;`ss` → SIP003 `ss://base64(cipher:pass)@host:port?plugin=..#name`;`vmess` → `vmess://base64(json)`;`trojan/vless/tuic/hysteria2/anytls` → 各自 builder 重发完整 transport 元数据(ws/grpc/tls/sni/alpn/reality/obfs),保证往返保真。

### `GET /api/sub/merge` — 外部订阅合并(公开)

subconverter 风格:拉取外部订阅 URL + 本地池节点,合并后输出。

**公开路由**;`auth.sub_token` 非空时同样需 `?token=` 或 `X-Sub-Token`。

查询参数:

| 参数 | 取值 | 默认 | 作用 |
|---|---|---|---|
| `url` | string(可重复) | — | 外部订阅 URL(每个都过 SSRF 过滤) |
| `format` | `clash` / `v2ray` / `plain` / `surge` / `quantumult` / `loon` | `clash` | 合并后输出格式 |
| 其余 `alive`/`country`/`tier`/`group`/`limit`/`sort` | 同 `/api/sub` | — | 同 `/api/sub` |

行为:

- 抓取器 `source.SubscriptionFetcher{UserAgent, Timeout: 30s}`,单源 body 上限 10 MiB,整体超时 60s。
- **SSRF 防御**:每个 `url` 先过 `entry.IsBlockedURL` — http/https only,拒 loopback/RFC1918/CGNAT/link-local/cloud-metadata/ULA/multicast/reserved 与非 http(s) scheme(如 `file://`)。
- 合并:外部节点解析为 `model.Proxy`(`Alive=true`/`Enabled=true`/`Name=Raw`)+ 本地池节点,按 `host:port` 去重(保留高优先级 scheme,与 scheduler 同表)。
- 失败 URL 不致命:抓取失败的源计入 `x-merge-warnings: <count>` 响应头,其余成功源仍合并输出。
- 响应格式与 `/api/sub` 相同(filename/clash-yaml/base64/plain 等);未知 format → 400。

### `GET /api/sub/meta` — 订阅元数据(公开)

```json
{
  "clashUrl": "<base>/api/sub?format=clash",
  "v2rayUrl": "<base>/api/sub?format=v2ray",
  "plainUrl": "<base>/api/sub?format=plain",
  "surgeUrl": "<base>/api/sub?format=surge",
  "quantumultUrl": "<base>/api/sub?format=quantumult",
  "loonUrl": "<base>/api/sub?format=loon",
  "groups": [
    { "name": "ALL", "type": "select", "count": N },
    { "name": "by-country", "type": "select", "count": N },
    { "name": "by-tier", "type": "url-test", "count": N },
    { "name": "country-US", "type": "select", "count": N },
    { "name": "tier-fast", "type": "url-test", "count": N }
  ],
  "stats": {
    "total": N,
    "byCountry": { "US": N, "JP": N },
    "byTier": { "ultrafast": N, "fast": N, "medium": N, "slow": N, "auto": N },
    "byScheme": { "ss": N, "vmess": N }
  }
}
```

- `groups`:`ALL` + `by-country`/`by-tier` 复合 + 每 country `country-<CC>`(`select`,按 count desc 后 name 排序)+ 每 tier `tier-<tier>`(`url-test`,固定序 `[ultrafast,fast,medium,slow,auto]`,仅出现过的 tier)。仅统计 alive 节点。
- `stats.byScheme` 的 key 是 `model.Proxy.Scheme` 原始小写串(非大写标签)。

### Clash 分组构造

`clash.buildGroups`(非 country×tier 矩阵,两维独立 + 复合):

1. `ALL` — `select`,含所有节点名。
2. 每 country `select` 组(`country-<CC>`,空 country → `unknown`),按字母序,只含该 country 节点。
3. 每 tier `url-test` 组(`tier-<tier>`,固定序 `[ultrafast,fast,medium,slow,auto]`)。每组填**全量节点**(非过滤子集),靠 Clash 运行时 url-test 选最快;空 tier 跳过。`url-test` 的 `URL`(默认 `http://www.gstatic.com/generate_204`)与 `Interval`(默认 300)来自 `clash.Options`。
4. `by-country` / `by-tier` — `select` 复合,proxies 是上面组名列表(仅当有对应组时发)。

### `GET /api/groups` — 受保护

`[{ country, countryCode, tier, count }]`(country×tier 矩阵)+ `[{ region, count, healthy }]`(区域)。用 `?by=country|tier|region` 切换。

## 9a. Distribute(分发)

distributor 模式的核心出口,proxy 模式下同样可用(让运维经 API 把选中节点交给客户端)。`/api/distribute` 与 `/api/distribute/stats` 受保护,`authMiddleware` 接受 `Authorization: Bearer`、`session` cookie、`?token=` **以及** `X-API-Key`(per-client entry key,供分发客户端免会话鉴权)。两个读面 `/distribute` + `/distribute/stats` 是被高频轮询的抓取面,故套 per-IP token-bucket 限流;`/distribute/refresh` 是运维操作,不受限流。

### `GET /api/distribute` — 选中节点并按格式输出

查询参数:

| 参数 | 取值 | 默认 | 作用 |
|---|---|---|---|
| `count` | int(1–500) | `1` | 选取节点数;`>500` 自动截到 500,`<=0`/非数字 → 400 |
| `strategy` | `round-robin` / `random` / `least-latency` / `least-connections` / `weighted` | `round-robin` | 节点选择策略 |
| `format` | `json` / `clash` / `v2ray` / `plain` / `surge` / `quantumult` / `loon` | `json` | 输出格式;未知 → 400 |
| `country` | ISO 码(如 `US`) | — | `store.Filter.Country` |
| `tier` | `ultrafast`/`fast`/`medium`/`slow`/`auto` | — | 后过滤(匹配 `model.SpeedTier(p.LatencyMs)`) |
| `anonymity` | `transparent`/`anonymous`/`elite`/`unknown` | — | `store.Filter.Anonymity` |
| `source` | string | — | `store.Filter.Source`(按源名) |
| `group` | `country-US` / `tier-fast` / `protocol-vmess` | — | 候选集生成后再按生成组标签过滤(与 `/api/sub` 同标签空间) |

候选集构造:`store.Filter{Alive:true, Enabled:true}` 经 store 过滤后,候选循环再剪除 `!Enabled` / `Status == blacklisted|disabled` / `!proxydial.Forwardable(p)`(vless/hy2/anytls/tuic 等无法被标准客户端转发的协议)以及 tier 不匹配的节点 —— 保证每个分发的节点都能被标准 v2ray/clash 客户端直接消费。`totalAvailable` 为候选集大小(选完去重前的池规模)。选择器按请求新建(round-robin 状态是 per-call 的),选完按 `ID` 去重(避免小池上 round-robin 重复返回同一节点)。

响应格式:

- `format=json` → `application/json`:
  ```json
  { "nodes": Node[], "total": number }
  ```
  `nodes` 为选中并去重后的节点列表(`nodeDTO` shape 同 §3 Node),`total` 为候选集大小(`totalAvailable`,非选中数)。
- `format=clash|v2ray|plain|surge|quantumult|loon` → 同 `/api/sub` 的订阅输出(content-disposition 附件,文件名 `astroxy-distributed.<ext>`,带 `subscription-userinfo` / `profile-title` 头),body 仅含选中节点子集(非全池)。各格式语法与限制同 §9(含 iOS 传输保真说明)。

**限流**:`/api/distribute` 与 `/api/distribute/stats` 共用一个 per-IP token-bucket,由 `api.distribute_rate`(默认 5 req/s)与 `api.distribute_burst`(默认 10)构造。`distribute_rate <= 0` 关闭限流;`ApplyDefaults` 将 0 视为「未设置」并补 5.0,故显式关闭需写负值或调整 UI。

### `POST /api/distribute/refresh` — 重测选中节点

运维操作,不受限流。body:

```json
{ "ids": ["node-id1", "node-id2"] }
```

- `ids` 为空 → 400 `ids is required`;`len(ids) > 500` → 400 `too many ids (max 500)`。
- 逐个 `store.Get` 取节点,not-found 静默跳过;全部 not-found 时返回 `{ "nodes": [], "refreshed": 0 }`。
- 当 `checker` 已接线时,对取到的节点经 `checker.Check` 重新探测;无 checker(测试/开发)时回传最后已知状态。
- 探测后更新 `LastCheck` / `Status`(由 `deriveProbeStatus` 派生)、`LastSuccessAt|LastFailureAt`、`SuccessCount|FailureCount`,并 `store.Save` 持久化。
- 200 响应:
  ```json
  { "nodes": Node[], "refreshed": number }
  ```
  `nodes` 为重测并持久化后的节点列表,`refreshed` 为成功持久化的计数。

### `GET /api/distribute/stats` — 可用池统计

查询参数:无(统计全可用池)。候选过滤与 `/api/distribute` 一致:`store.Filter{Alive:true}` 后循环剪除 `!Enabled` / `Status == blacklisted|disabled` / `!proxydial.Forwardable`,故 `totalAvailable` 与 `/api/distribute` 的 `total` 对齐 —— 二者口径一致,stats 的计数即分发可选池的真实规模。

200 响应:

```json
{
  "totalAvailable": number,
  "byCountry": { "US": N, "unknown": N },
  "byTier": { "ultrafast": N, "fast": N, "medium": N, "slow": N, "auto": N },
  "byProtocol": { "HTTP": N, "SOCKS5": N, "VMess": N, "Trojan": N }
}
```

- `byCountry` 的 key 是 `p.Country`,空值归为 `"unknown"`。
- `byTier` 的 key 由 `model.SpeedTier(p.LatencyMs)` 派生(同 §2 `byTier`)。
- `byProtocol` 的 key 是 `protocolLabel(scheme)` 大写化标签(同 §2 `byProtocol`);Forwardable 过滤后仅含可转发协议。
- 本轮 stats **不加 source/group 维度**(保持统计轻量),后续可扩展。

## 10. System
- `GET /api/health` → `{ ok: true, ready: bool, draining: bool, mode, version, uptime_s, listener: { http: bool, socks: bool } }`(免认证)。`ready` 在优雅关闭排空阶段为 false,供外部 LB 在进程停止前摘除流量;`draining` 显式镜像该标志;`mode` 为 `proxy` / `distributor`。
- `GET /api/version` → `{ version, build, goVersion }`(免认证)
- `GET /api/metrics` → Prometheus 0.0.4 text exposition(免认证,供 Prometheus 抓取器无 session 拉取)。指标族:`astroxy_up` / `astroxy_nodes_total{status}` / `astroxy_nodes_alive` / `astroxy_traffic_bytes_total{direction}` / `astroxy_check_duration_seconds` / `astroxy_check_alive_ratio` / `astroxy_fetch_duration_seconds{source}` / `astroxy_forward_requests_total{outcome}` / `astroxy_active_connections` / `astroxy_sources_total{status}`
- `POST /api/fetch` → `{ ok: true }`(受保护)。立即触发一次跨所有启用源的聚合 fetch(同 fetchLoop 的按计划路径);fetch 本身异步完成,逐源结果经 `/api/events`(`fetch.start`/`fetch.done`/`fetch.error`)回传。无 scheduler 时返回 503;TriggerFetch 失败返回 500。逐源细粒度刷新用 `/api/sources/{id}/refresh` 或 `/api/sources/refresh-all`。
- `POST /api/drain` body `{ drain: bool }` → `{ ok: true, draining: bool }`(受保护)。切换排空标志:`drain:true` 后 `/api/health.ready` 立即变 false,供 LB 摘流;`drain:false` 恢复 ready。main 在收到关闭信号后自动置 `drain:true` 再停 entry listener。非 JSON body 返回 400。

---

## 后端实现指引
- 复用既有包:model、config、source、importer、geo、ipquality、store、checker、proxydial、clash、sub、scheduler、entry、metrics、logbuf、eventbus、auth、api、web。EXTEND,不要重写(除非确有必要)。
- `internal/auth/` — session token store,compare config 密码,发不透明 token + 过期。内存 + 可选持久化。
- `internal/eventbus/` — pub/sub(log/traffic/node.event/check.progress/check.done/fetch.start/fetch.done/fetch.error → WS fanout)。scheduler/checker 发布;api WS 订阅。注意:`log`/`traffic`/`node.event` 目前定义但无生产者。
- `internal/entry/` — HTTP CONNECT + SOCKS5 listener:监听 httpPort/socksPort,策略选节点,转发,计流量 + 成败,超阈值自动黑名单。端口均 0 时"关闭"。支持 per-client API key(`api_keys`)、域名路由规则(`rules`:proxy/direct/reject)、入口 SSRF 过滤(`IsBlockedURL` 拒私网/loopback/cloud-metadata/非 http(s))、全局 `auth_token`。接口化便于测试桩;`KeyManager` 接口供 `/api/entry/keys` 热加载。
- `internal/metrics/` — 内存计数(每节点 upload/download/success/failure,当前速率 EWMA,traffic 时序 ring buffer)。
- `internal/logbuf/` — 近期日志 ring buffer(/api/logs)。
- `internal/geo/` — 多源 MMDB 联邦(出口 IP 查询)+ region 映射 + MMDBUpdater。
- `internal/ipquality/` — 离线评分(ASN MMDB + VPN CIDR + Tor + IP2 BIN),仅测活后对出口 IP 评分。
- `internal/proxydial/` — ss/vless/trojan/socks4/hy2/anytls/tuic 真协议握手;vmess 实现完整 AEAD(v2fly v5.4.1,原生 TCP 测活,ws/grpc/h2/http 返回 `ErrUnsupported`)。
- 源持久化:store 源配置 + 运行态(lastRefresh、nodeCount、quality、lastError)到 bbolt 或 json sidecar,CRUD 跨重启。
- 状态映射:`model.Proxy.Alive` + checks → healthy/pending/unavailable/blacklisted/disabled。`Status` 字段存显式 blacklist/disabled。

## 前端实现指引
- 创建 `lib/api.ts`,为上述每个端点做类型化 fetch wrapper,复用 `fetch` + bearer token(localStorage `ep_session.token`)。401 → 跳 `/session-expired`。
- 用真实 API 调用 + loading 态替换所有 `mock-data`/`setTimeout`。mock-data 仅保留类型定义(移到 `lib/types.ts`)。
- 页面在 `web/app/`(Next.js App Router,无 `web/src/`):`/dashboard`、`/nodes`、`/sources`、`/subscriptions`、`/groups`、`/settings`、`/diagnostics`。shadcn 视觉语言(rounded-2xl 卡、状态色)。在 app-sidebar 加导航项。
- `next.config.mjs` 设 `output: 'export'` + `images.unoptimized: true`,产出可被 Go embed 的静态 SPA。确保 client-only auth 在静态导出下工作(无 SSR)。按需处理 basePath。
- 保留 next-themes 深色/亮色、globals.css token、所有动画。

## 测试
- 后端:为新包扩展测试(auth、eventbus、entry stub、metrics、logbuf、region map、status 派生、import parser、sources CRUD、ipquality 评分、proxydial 握手、sub URI 还原)。httptest + mem store 集成测。新代码覆盖率 ≥80%。
- 前端:Vitest(devDep)测 `lib/api.ts`(mock fetch)与关键 helper。`npm run build`(静态导出)必须通过。
