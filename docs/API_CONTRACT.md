# Astroxy — 前端↔后端 API 契约 (v2)

这是 Next.js 前端(`web/`,Astroxy UI)与 Go 后端之间的绑定契约。后端与前端 agent 都必须严格遵守。JSON 字段名为 camelCase 且必须精确匹配。

Base URL:同源(前端由后端在 `/` 提供)。API 在 `/api` 下。WebSocket 在 `/api/ws`。

认证:`POST /api/auth/login` 建立会话。前端把 session token 存在 localStorage(`ep_session`)。受保护的 `/api/*` 端点(除 `/api/auth/*`、`/api/sub*`、`/api/health` 外)需要有效会话 — 接受 `Authorization: Bearer <token>` 头 **或** `session` cookie。浏览器 WebSocket 无法设头,可用 `?token=` 查询参数。缺失/无效 → 401。前端 auth-context 纯客户端会话簿记;后端每次受保护调用都须验证 token。默认密码来自 config(`auth.password`),默认 `admin`。成功返回 `{ token, expires_at }`。

所有列表端点在 UI 分页处支持分页:`?page=1&size=25`。分页列表响应:`{ items: [], total: number }`。非分页列表返回裸数组。

---

## 1. 认证
- `POST /api/auth/login`
  - body:`{ password: string, remember: boolean }`
  - 200:`{ token: string, expires_at: string(ISO) }`;401:`{ error: string }`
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

  > 事件类型在 `internal/eventbus` 共定义 8 个,但 `log` / `traffic` / `node.event` 三类目前**无生产者发布**(仅有构造器与消费者脚手架)。WS 升级用 `InsecureSkipVerify: true`(允许跨源)。有 bus 时 `streamBus` 发原始 `eventbus.Event`(`omitempty`);无 bus 时回退 `streamScheduler` 发更扁的 `{type,done,total,healthy,unhealthy,[job_id],[err]}`。

## 7. Diagnostics / Events / Logs
- `GET /api/events?limit=50` → HealthEvent[]
  ```json
  { "id":"string","nodeId":"string","nodeName":"string","type":"healthy|unhealthy|recovered|blacklisted","timestamp":"ISO","message":"string" }
  ```
- `GET /api/logs?limit=100&level=&search=` → `{ items: [{id, time, level, message}], total }`(事件日志;level 过滤 all/info/warn/error)。后端维护 ring buffer(如最近 1000 条)。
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
- `PUT /api/config` body:Settings → `{ ok: true, requiresReload: boolean }`(持久化到 config 文件;能热改的当场应用,listener/端口变更标记 needsReload)
- `POST /api/config/reload` → `{ ok: true }`(用新配置重启 listener/scheduler)

## 9. Subscriptions / Clash

后端生成三格式订阅(Clash YAML / V2ray base64 / Plain share-link),支持过滤 + token gate。Clash 分组按 country 与 tier 两维(非矩阵)+ 复合组。

### `GET /api/sub` — 订阅输出

**公开路由**(Clash 客户端无会话)。当 `auth.sub_token` 非空时,需 `?token=<sub_token>` 查询参数 **或** `X-Sub-Token` 请求头匹配,否则 401。`sub_token` 为空(默认)时完全公开。

查询参数:

| 参数 | 取值 | 默认 | 作用 |
|---|---|---|---|
| `format` | `clash` / `v2ray` / `plain` | `clash` | 输出格式 |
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
- 未知 format → 400 `unknown format %q`。

Share-link 还原(`sub.URI(p)` 按 scheme):`http/https/socks5/socks4` → `scheme://[user[:pass]@]host:port#name`;`ss` → SIP003 `ss://base64(cipher:pass)@host:port?plugin=..#name`;`vmess` → `vmess://base64(json)`;`trojan/vless/tuic/hysteria2/anytls` → 各自 builder 重发完整 transport 元数据(ws/grpc/tls/sni/alpn/reality/obfs),保证往返保真。

### `GET /api/sub/meta` — 订阅元数据(公开)

```json
{
  "clashUrl": "<base>/api/sub?format=clash",
  "v2rayUrl": "<base>/api/sub?format=v2ray",
  "plainUrl": "<base>/api/sub?format=plain",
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

## 10. System
- `GET /api/health` → `{ ok: true, version, uptime_s, listener: { http: bool, socks: bool } }`(免认证)
- `GET /api/version` → `{ version, build, goVersion }`(免认证)

---

## 后端实现指引
- 复用既有包:model、config、source、importer、geo、ipquality、store、checker、proxydial、clash、sub、scheduler、entry、metrics、logbuf、eventbus、auth、api、web。EXTEND,不要重写(除非确有必要)。
- `internal/auth/` — session token store,compare config 密码,发不透明 token + 过期。内存 + 可选持久化。
- `internal/eventbus/` — pub/sub(log/traffic/node.event/check.progress/check.done/fetch.start/fetch.done/fetch.error → WS fanout)。scheduler/checker 发布;api WS 订阅。注意:`log`/`traffic`/`node.event` 目前定义但无生产者。
- `internal/entry/` — HTTP CONNECT + SOCKS5 listener:监听 httpPort/socksPort,策略选节点,转发,计流量 + 成败,超阈值自动黑名单。端口均 0 时"关闭"。接口化便于测试桩。
- `internal/metrics/` — 内存计数(每节点 upload/download/success/failure,当前速率 EWMA,traffic 时序 ring buffer)。
- `internal/logbuf/` — 近期日志 ring buffer(/api/logs)。
- `internal/geo/` — 多源 MMDB 联邦(出口 IP 查询)+ region 映射 + MMDBUpdater。
- `internal/ipquality/` — 离线评分(ASN MMDB + VPN CIDR + Tor + IP2 BIN),仅测活后对出口 IP 评分。
- `internal/proxydial/` — ss/vless/trojan/socks4/hy2/anytls/tuic 真协议握手(vmess 返回 ErrUnsupported)。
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
