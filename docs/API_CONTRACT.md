# Astroxy — 前端↔后端 API 契约 (v2)

这是 Next.js 前端(`web/`,Astroxy UI)与 Go 后端之间的绑定契约。后端与前端 agent 都必须严格遵守。JSON 字段名为 camelCase 且必须精确匹配。

Base URL:同源(前端由后端在 `/` 提供)。API 在 `/api` 下。WebSocket 在 `/api/ws`。

认证:`POST /api/auth/login` 建立会话。前端把 session token 存在 localStorage(`ep_session`)。受保护的 `/api/*` 端点(除 `/api/auth/*`、`/api/sub*`、`/api/health`、`/api/metrics` 外)需要有效会话 — 接受 `Authorization: Bearer <token>` 头 **或** `session` cookie。浏览器 WebSocket 无法设头,可用 `?token=` 查询参数。缺失/无效 → 401。前端 auth-context 纯客户端会话簿记;后端每次受保护调用都须验证 token。

**两种登录路径**(详见 §1):
- **RBAC(用户名登录)** — 当 body 带 `username` 时,后端从用户存储解析该账户,校验 bcrypt 口令,拒绝已禁用账户;账户开启 2FA 时返回 `{ requires_2fa: true, challenge_token }`,客户端再 `POST /api/auth/login/2fa` 提交 TOTP/备份码换发正式 session。会话 token 携带 `username` + `role`(`admin`/`operator`/`viewer`),`GET /api/auth/session` 回显两者供前端按角色 gate admin-only 入口。
- **Legacy/bootstrap(仅口令,无 username)** — 当 `username` 缺省或对应用户不存在时,回退到 config 的 bootstrap 口令(`auth.password`,默认 `admin`,支持 bcrypt hash,见 §1),以单 admin 身份发 session,兼容历史部署与无 RBAC 用户的环境。空角色与 dev 模式(无 authenticator)等同 admin。

**RBAC 三角色**(详见 §11):`admin`(全权)、`operator`(节点/源/分发/配置读写 + 诊断/抓取/排空,但**不能**管理用户 / 备份恢复 / 配置导入导出)、`viewer`(全只读)。写操作(POST/PUT/DELETE)对 viewer 一律 403;`/api/users*`、`/api/backup`、`/api/restore`、`/api/config/export`、`/api/config/import` 对非 admin 一律 403。

**X-API-Key 范围限制**:分发客户端可用 `X-API-Key` 头(匹配 `entry.api_keys[].key`)替代 session 鉴权,**但仅放行 `/api/distribute*`**;访问任何其它受保护路径一律 403(`API key is restricted to /api/distribute*`),防泄露的分发 key 横向提权到管理面。API-Key 调用者审计 actor 为 `key:<name>`。

登录失败按客户端 IP 锁定:锁定窗口内再尝试直接 `429 Too Many Requests` + `Retry-After: <seconds>` 头,响应体 `{ "error": "..." }`。

所有列表端点在 UI 分页处支持分页:`?page=1&size=25`。分页列表响应:`{ items: [], total: number }`。非分页列表返回裸数组。

---

## 1. 认证
- `POST /api/auth/login`
  - body:`{ username?: string, password: string, remember: boolean }`
  - RBAC 路径(`username` 非空且用户存在):解析账户 → 禁用账户 403 `{ error: "account disabled" }` → bcrypt 校验失败 401 → 2FA 已开则 200 `{ requires_2fa: true, challenge_token: string }`(`challenge_token` 为后端发的单次凭据,绑定 username+role+remember;验证前仅 peek 不消耗,失败可重试);否则 200 `{ token: string, expires_at: string(ISO) }`。
  - Legacy 路径(`username` 缺省或用户不存在):回退到 `auth.password` bootstrap 口令,200 `{ token, expires_at }`,actor 为 `admin`。
  - 401:`{ error: string }`(口令/用户错);403(账户禁用);429:per-IP 登录限流 + `Retry-After: <seconds>` 头 + `{ error: string }`。成功同时设 `session` cookie(`HttpOnly`、`SameSite=Strict`、TLS 时带 `Secure`)。
  - 口令格式:`auth.password` 支持明文 **或** bcrypt hash(`$2` 前缀);bcrypt 时走 `bcrypt.CompareHashAndPassword`,否则维持明文常量时间比较。运维可手动把 config.yaml 的 `password` 换成 bcrypt hash(向后兼容,不强制迁移)。
- `POST /api/auth/login/2fa`
  - body:`{ challenge_token: string, code: string }`
  - `code` 为 6 位 TOTP 码 **或** 一次性备份码(校验先 TOTP 后备份码);成功消耗 challenge 并换发正式 session。200 `{ token: string, expires_at: string(ISO) }` + 设 `session` cookie;401(失效 challenge / 用户不存在 / TOTP 与备份码均不符)。备份码命中即吊销(从用户 `BackupCodes` 切片移除并持久化);TOTP 失败不消耗 challenge,可重试。
- `POST /api/auth/logout` — 受保护;200 `{ ok: true }`(吊销当前 token,清 `session` cookie)
- `GET /api/auth/session` — 受保护;200 `{ authenticated: true, expires_at: string(ISO), username?: string, role?: string }`。`username`/`role` 仅在 RBAC 路径发(供前端按角色 gate admin-only 入口);legacy in-memory 路径回退到 `expires_at: "2099-01-01T00:00:00Z"` 不带身份。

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
- `GET /api/nodes/export?format=csv&<同 list 的 filter/sort 参数>` → CSV 下载(admin/operator/viewer 均可,只读导出)
  - `format` 仅 `csv`(省略亦同),其它值 → 400 `unsupported export format %q (only csv)`。
  - 复用 `GET /api/nodes` 的全部 query(`search`/`protocol`/`region`/`country`/`status`/`tier`/`source`/`anonymity`/`alive`/`enabled`/`sort`/`dir`),同口径过滤 + 排序。
  - 响应:`Content-Type: text/csv; charset=utf-8`、`Content-Disposition: attachment; filename="astroxy-nodes.csv"`,首写 UTF-8 BOM(`EF BB BF`,供 Excel 正确识别编码)。
  - 表头 19 列:`id,name,host,port,protocol,country,country_code,region,tier,status,enabled,anonymity,latency_ms,source,success_count,failure_count,forward_success,forward_failure,latest_error`。`protocol` 为 `protocolLabel(scheme)` 大写标签;`tier` 为 `model.SpeedTier(latencyMs)`;`status` 为 `CurrentStatus()`;`forward_success`/`forward_failure` 来自 metrics overlay(同 §3 DTO)。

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
- `GET /api/config/export[?include_secrets=true]` → YAML 下载(admin only,审计为敏感 GET)
  - 默认脱敏:导出的 YAML 把 `auth.password`、`auth.sub_token`、`entry.auth_token`、`entry.api_keys[].key` 替换为 `"<redacted>"`(字符串占位,不泄露真实凭据)。
  - `?include_secrets=true` 仅 admin,返回含真实凭据的完整 YAML。
  - 响应:`Content-Type: text/yaml`、`Content-Disposition: attachment; filename="config.yaml"`,body = `yaml.Marshal(cfg)`(即 `config.Persist` 的内存版)。
- `POST /api/config/import` body:`<config.yaml 文本>` → `{ ok: true, reloadRequired: true }`(admin only)
  - `yaml.Unmarshal` → `config.ApplyDefaults` 补缺 → `config.Validate` → 持久化(`config.Persist`)→ 触发 onSave 热加载 hook(scheduler/entry/mgr/logx)。
  - **始终**返回 `reloadRequired: true`(导入重写整个运行时配置,稳妥起见提示重启)。
  - 危险操作:导入前前端应 confirm;审计记 `POST /api/config/import`。
- `logLevel` 现已生效:启动时由 `internal/logx` 解析为 debug/info/warn/error 分级 logger,作用于 main、scheduler、entry 的运行时日志;`PUT /api/config` 改 `logLevel` 后经 save hook 调 `appLog.SetLevel` **热生效,无需重启**(P2 已接 onSave 热更新)。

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

## 8c. 存储后端 (Storage Backends)

Astroxy 的存储层支持 4 种后端,通过 `config.yaml` 的 `store.driver` 字段选择。此节为运维配置契约;运行时查询语义见 [ARCHITECTURE.md · 存储后端](ARCHITECTURE.md#存储后端-storage-backends)。

### `store.driver` 枚举

| `store.driver` | 后端 | Go 驱动 | `store.path` / `store.dsn` 要求 |
|---|---|---|---|
| `""`(空) 或 `bbolt`(默认) | bbolt 嵌入式文件 | `go.etcd.io/bbolt` | 需要 `store.path`(默认 `data/astroxy.db`) |
| `sqlite` | SQLite | `modernc.org/sqlite`(纯 Go,无 CGO) | 需要 `store.dsn`;`dsn` 为空时回退到 `data/astroxy.db` |
| `mysql` | MySQL | `github.com/go-sql-driver/mysql` | 需要 `store.dsn` |
| `postgres` | PostgreSQL | `github.com/jackc/pgx/v5/stdlib`(驱动名 `pgx`) | 需要 `store.dsn` |

- `store.path` 是 bbolt 专用(单文件路径);`store.dsn` 是 SQL 后端专用(数据库连接串)。两者互不通用。
- 未识别的 `store.driver` 值在启动时被 `config.Validate()` 拒绝。
- 空或 `bbolt` driver 要求 `store.path` 非空;`sqlite`/`mysql`/`postgres` 要求 `store.dsn` 非空(`sqlite` 例外:空时回退默认路径)。

### DSN 示例

```yaml
# bbolt(默认)
store:
  driver: ""        # 或 "bbolt"
  path: data/astroxy.db

# sqlite(纯 Go,无 CGO)
store:
  driver: sqlite
  dsn: file:data/astroxy-sqlite.db?_pragma=journal_mode(WAL)
  # 或简单的文件路径:dsn: data/astroxy-sqlite.db

# mysql
store:
  driver: mysql
  dsn: astroxy:pass@tcp(127.0.0.1:3306)/astroxy?parseTime=true&loc=Local

# postgres
store:
  driver: postgres
  dsn: postgres://astroxy:pass@127.0.0.1:5432/astroxy?sslmode=disable
```

### Schema 概要(JSON 文档列)

SQL 后端用 4 张表,每张表把整条聚合对象 JSON 序列化进 `data` 列(MySQL/SQLite 用 `JSON`,PostgreSQL 用 `JSONB`):

| 表 | 主键 | 其他 |
|---|---|---|
| `proxies(id TEXT PK, data JSON/JSONB NOT NULL, expires_at TIMESTAMPTZ)` | `id` | `expires_at` 镜像 `Proxy.ExpiresAt`(零值 NULL)+ 索引 `idx_proxies_expires` |
| `sources(id TEXT PK, data JSON/JSONB NOT NULL)` | `id` | — |
| `users(id TEXT PK, data JSON/JSONB NOT NULL)` | `id` | — |
| `sessions(id TEXT PK, data JSON/JSONB NOT NULL)` | `id` | — |

`List` 走 `SELECT data → unmarshal → Go 端 matches()` 过滤,**无 SQL filter pushdown**,故过滤语义跨 bbolt/mem/SQL 一致。`BulkSave` 是方言特定的 upsert;`DeleteStale` 下推 `WHERE expires_at IS NOT NULL AND expires_at < $1` 后在 Go 侧排除 `Source=="manual"`。

### 备份快照 JSON 形状

`POST /api/backup`(admin,见 §12)在 SQL 与内存后端下产出 JSON 快照:

```json
{
  "proxies":  { "<id>": { /* Proxy 记录 */ }, ... },
  "sources":  { "<id>": { /* Source 记录 */ }, ... },
  "users":    { "<id>": { /* User 记录 */ },  ... },
  "sessions": { "<id>": { /* Session 记录 */ }, ... }
}
```

每个字段是 `map[id]→record`。bbolt 后端则产出原始 bbolt 文件镜像(`Tx.WriteTo`)。

**跨后端还原**:JSON 快照(SQL/mem)可被 SQL 或 mem 后端还原;bbolt 的原始文件镜像**仅**可被 bbolt 还原(既有限制)。`sessions` 字段在 memStore 还原时被忽略。详见 §12。

### 离线 IP 质量数据库与后端无关

**重要**:离线 IP 质量数据库(MMDB / `asn.mmdb` / `vpn.txt` / `tor.txt` / ip2proxy BIN)与存储后端**完全无关**,始终为文件形式。选择 `sqlite`/`mysql`/`postgres` **不会**移动这些文件或改变它们的行为——它们仍从 `internal/ipquality/`、`internal/geo/`(`mmdb_dir`)等原路径加载。存储后端只决定 proxies/sources/users/sessions 落在哪里。

## 9. Subscriptions / Clash

后端生成六格式订阅(Clash YAML / V2ray base64 / Plain share-link / Surge / QuantumultX / Loon),支持过滤 + token gate;另有 `/api/sub/merge` 外部订阅合并端点。Clash 分组按 country 与 tier 两维(非矩阵)+ 复合组。

### `GET /api/sub` — 订阅输出

**Fail-closed 路由**(Clash 客户端无会话,但需有效 sub_token)。`auth.sub_token` 必须非空,且请求须带匹配的 `?token=<sub_token>` 查询参数 **或** `X-Sub-Token` 请求头,否则 401。`sub_token` 缺省或为空时一律返回 401(fail-closed,不再公开)——运维须显式配置 sub_token 并经订阅 URL 内嵌 `?token=` 分发给客户端。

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
| `token` | string | — | 必需(`auth.sub_token` 必须非空,否则端点 401;也可用 `X-Sub-Token` 头) |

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

### `GET /api/sub/merge` — 外部订阅合并(fail-closed)

subconverter 风格:拉取外部订阅 URL + 本地池节点,合并后输出。

**Fail-closed 路由**;`auth.sub_token` 必须非空,且需匹配的 `?token=` 或 `X-Sub-Token`,否则 401(与 `/api/sub` 同门,`sub_token` 缺省或为空时一律 401)。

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

distributor 模式的核心出口,proxy 模式下同样可用(让运维经 API 把选中节点交给客户端)。`/api/distribute` 与 `/api/distribute/stats` 受保护,`authMiddleware` 接受 `Authorization: Bearer`、`session` cookie、`?token=` **以及** `X-API-Key`(per-client entry key,供分发客户端免会话鉴权)。`/distribute` + `/distribute/stats` 两个读面是被高频轮询的抓取面,`/distribute/refresh` 是运维操作但会触发全量源重抓、开销高,故三者均套同一 per-IP token-bucket 限流;`/distribute/refresh` 同样受限,调用方可能收到 429 + `Retry-After`。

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

**限流**:`/api/distribute`、`/api/distribute/stats`、`/api/distribute/refresh` 共用一个 per-IP token-bucket,由 `api.distribute_rate`(默认 5 req/s)与 `api.distribute_burst`(默认 10)构造。`distribute_rate <= 0` 关闭限流;`ApplyDefaults` 将 0 视为「未设置」并补 5.0,故显式关闭需写负值或调整 UI。

### `POST /api/distribute/refresh` — 重测选中节点

运维操作,受与其它 distribute 端点相同的按 IP 限流(超限返回 429 + `Retry-After`)。body:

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
- `GET /api/health` → `{ ok: true, ready: bool, draining: bool, mode, version, uptime_s, listener: { http: bool, socks: bool } }`(免认证)。`ready` 在优雅关闭排空阶段为 false,供外部 LB 在进程停止前摘除流量;`draining` 显式镜像该标志;`mode` 为 `proxy` / `distributor`。**排空期返回 HTTP 503**(body 仍为 `ok:true, ready:false, draining:true`,供人工读 JSON 诊断;只有状态码翻为 503),故 Docker healthcheck(`wget --spider /api/health`)与外部 LB 探针在排空期见非 2xx 即判失败并停止发流量;非排空期维持 200。
- `GET /api/version` → `{ version, build, goVersion }`(免认证)
- `GET /api/metrics` → Prometheus 0.0.4 text exposition(免认证,供 Prometheus 抓取器无 session 拉取)。指标族:`astroxy_up` / `astroxy_nodes_total{status}` / `astroxy_nodes_alive` / `astroxy_traffic_bytes_total{direction}` / `astroxy_check_duration_seconds` / `astroxy_check_alive_ratio` / `astroxy_fetch_duration_seconds{source}` / `astroxy_forward_requests_total{outcome}` / `astroxy_active_connections` / `astroxy_sources_total{status}`
- `POST /api/fetch` → `{ ok: true }`(受保护)。立即触发一次跨所有启用源的聚合 fetch(同 fetchLoop 的按计划路径);fetch 本身异步完成,逐源结果经 `/api/events`(`fetch.start`/`fetch.done`/`fetch.error`)回传。无 scheduler 时返回 503;TriggerFetch 失败返回 500。逐源细粒度刷新用 `/api/sources/{id}/refresh` 或 `/api/sources/refresh-all`。
- `POST /api/drain` body `{ drain: bool }` → `{ ok: true, draining: bool }`(受保护)。切换排空标志:`drain:true` 后 `/api/health.ready` 立即变 false,供 LB 摘流;`drain:false` 恢复 ready。main 在收到关闭信号后自动置 `drain:true` 再停 entry listener。非 JSON body 返回 400。

---

## 11. Users(用户与权限 / RBAC)

本节 `/api/users*` 全部**仅 admin** 可访问(operator/viewer 一律 403,API-Key 调用者也因仅 `/api/distribute*` 范围限制而 403)。自保护(不能删自己、不能降级/禁用最后一个 admin)是数据完整性约束,在 handler 层而非中间件层强制。

### 角色矩阵(admin ⊇ operator ⊇ viewer)

| 能力 | admin | operator | viewer |
|---|---|---|---|
| 读通用受保护 GET(nodes/sources/stats/groups/sub/diagnostics/health/version/metrics,以及脱敏的 `GET /api/config`) | ✓ | ✓ | ✓ |
| 写 nodes / sources / import / check / fetch / drain / distribute / diagnostics / `PUT /api/config` | ✓ | ✓ | ✗(403) |
| `GET /api/users*`(枚举用户名/角色) | ✓ | ✗(403) | ✗(403) |
| `/api/users*` CRUD / 改密 / 2FA 管理 | ✓ | ✗(403) | ✗(403) |
| `/api/backup` / `/api/restore`(全库快照/还原) | ✓ | ✗(403) | ✗(403) |
| `/api/config/export` / `/api/config/import` | ✓ | ✗(403) | ✗(403) |
| `GET /api/entry/keys`(列出 per-client key 明文) | ✓ | ✗(403) | ✗(403) |
| `POST /api/entry/keys` / `DELETE /api/entry/keys/:name`(per-client key 写) | ✓ | ✓ | ✗(403) |

`GET /api/config/export`(含或不含 `?include_secrets=true`)**仅 admin**:`rbacAllowed` GET 分支将 `GET /api/config/export` 整体归为 admin-only,默认导出为脱敏占位,但仍是整份运行时配置快照(端口/绑定/源 URL/路由规则);`?include_secrets=true` 返回明文密钥,在 handler 层(`roleFromContext != admin` → 403)再校验一次作为 defense-in-depth。`GET /api/config`(脱敏 Settings,仅 `hasPassword` 布尔)对 operator/viewer 可读。`GET /api/entry/keys` 返回 key 明文,**仅 admin**(见 §8b);但 `POST/DELETE /api/entry/keys` 是 operator 可写的运维操作(同 nodes CRUD 归属)。

空角色与 dev 模式(无 authenticator)等同 admin,保证 legacy/bootstrap 路径与无 RBAC 用户环境不被锁死。API-Key 调用者**不**进入 RBAC(在 `authMiddleware` 即被限定到 `/api/distribute*`)。

### 用户对象 `userDTO`

```json
{ "id": "admin", "username": "admin", "role": "admin",
  "totpEnabled": false, "disabled": false, "createdAt": "2026-08-24T00:00:00Z" }
```

`userDTO` **刻意省略** `passwordHash` / `totpSecret` / `backupCodes`——这些密钥永不在 API 上回读。`totpEnabled` 仅用于 UI 提示 2FA 是否已开;TOTP 密钥仅在启用时返回一次(见 enable-2fa)。

### 端点

- `GET /api/users` → `{ items: userDTO[], total: number }`(admin)。`total === items.length`(非分页,用户数通常很少)。
- `GET /api/users/{id}` → `userDTO`(200);用户不存在 404。
- `POST /api/users` body `{ username: string, password: string, role: "admin"|"operator"|"viewer", disabled?: boolean }` → 201 `userDTO`。校验:`username` 必填(空白→400 `username required`)、`password` 必填(空白→400 `password required`)、`role` 必须是三合法值之一(否则 400 `invalid role (admin|operator|viewer)`)。`password` 经 `bcrypt` 哈希存储,明文从不持久化。`id` 由 username 派生(`store.UserID`),故同名重建是幂等的;若同名已被另一账户占用 → 409 `username taken`。
- `PUT /api/users/{id}` body `{ role?: string, disabled?: boolean }`(部分更新,省略字段保持原值) → 200 `userDTO`。**username 不可变**(id 由 username 派生,重命名会改 id 并孤立记录;��改名需删后重建)。**最后 admin 守卫**:把当前最后一个已启用 admin 降级为非 admin → 409 `cannot demote the last admin`;禁用最后一个已启用 admin → 409 `cannot disable the last admin`。store 失败按 §statusForUserErr 映射。
- `DELETE /api/users/{id}` → 204(无 body)。**自保护**:删除自己(`caller != "" && u.Username == caller`)→ 409 `cannot delete your own account`;删除最后一个已启用 admin → 409 `cannot delete the last admin`。用户不存在 404。
- `POST /api/users/{id}/change-password` body `{ new_password: string }` → 200 `{ ok: true }`。新口令 `bcrypt` 哈希存储;`new_password` 空白 → 400。**注意:此操作不失效该用户现有会话**(auth store 按 token 索引会话而非按用户,无用户→tokens 反查索引;轮换 bootstrap-admin 口令走 `SetPassword` 才会 drop 所有会话)。
- `POST /api/users/{id}/enable-2fa` —— **两阶段单端点**:
  - 阶段 1(body 无 `code` 或为空):生成新 TOTP secret,存为 `totpSecret`(`totpEnabled` 仍为 false,故此时登录**不**要求验证码——provisional secret 不阻断登录),返回 200 `{ secret: string(base32), otpauth_uri: string }`。`otpauth_uri` 的 label 为 `Astroxy:<username>`、issuer 为 `Astroxy`,供前端渲染二维码导入验证器。
  - 阶段 2(body 带 `code`):用已存的 provisional secret 校验 6 位 TOTP。成功 → 置 `totpEnabled=true`、铸造 **8 个一次性备份码**(`bcrypt` 哈希存储,明文仅此一次返回),返回 200 `{ ok: true, backup_codes: string[] }`。失败 → 401 `invalid 2FA code`(challenge 保持 provisional,可换码重试)。
  - 已启用 2FA → 409 `2FA already enabled; disable it first`(拒绝重发 secret 以免静默失效用户现有验证器条目)。带 `code` 但无 provisional secret(从未走阶段 1)→ 400 `no provisional 2FA secret; call enable-2fa without a code first`。
- `POST /api/users/{id}/disable-2fa` → 200 `{ ok: true }`。清空 `totpSecret` / `totpEnabled` / `backupCodes`。用于用户丢失验证器、admin 重新 enrollment,或不再需要 2FA。

### 备份码格式

8 个一次性码,每码由 5 个随机字节渲染为 10 位 hex、中间加连字符:`xxxxx-xxxxx`。`bcrypt` 哈希存储(`store.HashBackupCode`),明文**仅在启用成功响应里返回一次**,之后无法再读——运维必须当场保存。登录时(§1 login/2fa)可作为 TOTP 的后备凭据,匹配即消费(revoke)且不可重用。

---

## 12. Backup / Restore(全库快照与还原)

全库快照/还原为 admin-only(`rbacAllowed` 对 `/api/backup`、`/api/restore` 仅放行 admin),且 `/api/backup` 因属敏感读被 `auditMiddleware` 审计(`/api/restore` 是 mutation,本就审计)。

- `POST /api/backup` → 200,流式下载完整、自包含的数据库快照文件 `astroxy-<ts>.db`(`ts` 为 `YYYYMMDD-HHMMSS`)。`Content-Type: application/octet-stream`,`Content-Disposition: attachment; filename="astroxy-<ts>.db"`。底层 `Store.Backup`(bbolt 即 `Tx.WriteTo`)产出有效 bbolt 文件镜像,可后续经 `/api/restore` 还原,或离线用 bbolt 工具检视。**同一份流同时 tee 到配置的 `store.backup_dir`**(若已配置),这样运维下载后即便丢失文件也有一份磁盘安全副本;磁盘写入**best-effort**,失败只记 warn 日志、绝不阻断下载流(已写入的 HTTP 响应无法再切回 JSON 错误,故流式失败时记 error 并中止,客户端会看到截断的下载)。
- `POST /api/restore` body:上传的快照文件(`application/octet-stream` 或裸字节流)。流程:① **还原前安全副本**——先把当前在线库快照写一份 `pre-restore-<ts>.db` 到 `backup_dir`(best-effort,失败只 warn 不阻断);② `io.LimitReader(body, backupBodyLimit+1)` 读取上传内容,`backupBodyLimit = 256 MiB`(防无界上传耗尽内存/磁盘;bbolt 代理池库通常几十 MB,256 MiB 刻意宽松,且 `store.Restore` 走临时文件而非全量驻 RAM);③ `Store.Restore` 就地重建在线库(**不** close/reopen 共享 `*bbolt.DB` 句柄,故 API server、token store、audit buffer 对还原后数据继续工作)。成功 → 200 `{ ok: true, reloadRequired: true, restoredAt: string(RFC3339 UTC) }`;坏镜像/超限 → 400 `restore failed: <err>`。还原后审计 `audit POST /api/restore -> store rebuilt from uploaded snapshot`。
- **始终 reloadRequired**:store 层已重建,但 store 之外的长期内存态(scheduler 已 fetch 的节点集、entry listener 的 key 集、各缓存)**不**被 store 级还原失效,故运维应重启以确使所有子系统观察到还原后数据——UI 会明确提示需重启。
- 配置:`store.backup_dir`(yaml `backup_dir`),默认 `data/backups`(`ApplyDefaults` 填充)。空值允许——此时跳过磁盘副本,仅做 HTTP 下载/还原前安全副本则需运维自行管理落盘。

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
