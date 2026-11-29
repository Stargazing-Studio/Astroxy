# Astroxy — 前端↔后端 API 契约 (v2)

这是 Next.js 前端(`web/`,Astroxy UI)与 Go 后端之间的绑定契约。后端与前端 agent 都必须严格遵守。JSON 字段名为 camelCase 且必须精确匹配。

Base URL:同源(前端由后端在 `/` 提供)。API 在 `/api` 下。WebSocket 在 `/api/ws`。

认证：`POST /api/auth/login` 建立会话。前端把令牌存入 localStorage 的 `ep_session`。受保护接口接受 `Authorization: Bearer <token>` 或 `session` cookie，WebSocket 还可使用 `?token=`。登录和 2FA 登录、订阅、健康、版本及指标接口使用各自的公开访问规则；`/api/auth/session` 和 `/api/auth/logout` 仍须有效会话。后端每次受保护调用都校验会话和当前账号权限。

**两种登录路径**(详见 §1):
- **RBAC(用户名登录)** — 当 body 带 `username` 时,后端从用户存储解析该账户,校验 bcrypt 口令,拒绝已禁用账户;账户开启 2FA 时返回 `{ requires_2fa: true, challenge_token }`,客户端再 `POST /api/auth/login/2fa` 提交 TOTP/备份码换发正式 session。会话 token 携带 `username` + `role`(`admin`/`operator`/`viewer`),`GET /api/auth/session` 回显两者供前端按角色 gate admin-only 入口。
- **Legacy/bootstrap（仅口令）**：仅在省略 `username` 且不存在已启用的受管管理员时，使用配置中的 bootstrap 口令。明确填写不存在的用户名会返回 `401`。新 bootstrap 会话持久化来源标记；受管账号缺失时不再回退为管理员。

**RBAC 三角色**(详见 §11):`admin`(全权)、`operator`(节点/源/分发/配置读写 + 诊断/抓取/排空,但**不能**管理用户 / 备份恢复 / 配置导入导出)、`viewer`(全只读)。写操作(POST/PUT/DELETE)对 viewer 一律 403;`/api/users*`、`/api/backup`、`/api/restore`、`/api/config/export`、`/api/config/import` 对非 admin 一律 403。

**X-API-Key 范围限制**:分发客户端可用 `X-API-Key` 头(匹配 `entry.api_keys[].key`)替代 session 鉴权,**但仅放行 `/api/distribute*`**;访问任何其它受保护路径一律 403(`API key is restricted to /api/distribute*`),防泄露的分发 key 横向提权到管理面。API-Key 调用者审计 actor 为 `key:<name>`。

登录失败按客户端 IP 锁定:锁定窗口内再尝试直接 `429 Too Many Requests` + `Retry-After: <seconds>` 头,响应体 `{ "error": "..." }`。

所有列表端点在 UI 分页处支持分页:`?page=1&size=25`。分页列表响应:`{ items: [], total: number }`。非分页列表返回裸数组。

---

## 1. 认证
- `POST /api/auth/login`
  - body:`{ username?: string, password: string, remember: boolean }`
  - RBAC 路径(`username` 非空且用户存在):解析账户 → 禁用账户 403 `{ error: "account disabled" }` → bcrypt 校验失败 401 → 2FA 已开则 200 `{ requires_2fa: true, challenge_token: string }`(`challenge_token` 为后端发的单次凭据,绑定 username+role+remember;验证前仅 peek 不消耗,失败可重试);否则 200 `{ token: string, expires_at: string(ISO) }`。
  - 仅在没有已启用的受管管理员时，省略 `username` 可使用 bootstrap 口令。显式提供不存在的用户名返回 `401`；存在受管管理员时，省略用户名也返回 `401`。
  - 401:`{ error: string }`(口令/用户错);403(账户禁用);429:per-IP 登录限流 + `Retry-After: <seconds>` 头 + `{ error: string }`。会话写入失败返回 `503`，不返回令牌、不设置 Cookie。成功同时设 `session` cookie(`HttpOnly`、`SameSite=Strict`、TLS 时带 `Secure`)。
  - 口令格式:`auth.password` 支持明文 **或** bcrypt hash(`$2` 前缀);bcrypt 时走 `bcrypt.CompareHashAndPassword`,否则维持明文常量时间比较。运维可手动把 config.yaml 的 `password` 换成 bcrypt hash(向后兼容,不强制迁移)。
- `POST /api/auth/login/2fa`
  - body:`{ challenge_token: string, code: string }`
  - `code` 为 6 位 TOTP 码 **或** 一次性备份码(校验先 TOTP 后备份码);成功消耗 challenge 并换发正式 session。200 `{ token: string, expires_at: string(ISO) }` + 设 `session` cookie;401(失效 challenge / 用户不存在 / TOTP 与备份码均不符)。备份码命中即吊销(从用户 `BackupCodes` 切片移除并持久化);TOTP 失败不消耗 challenge,可重试。
  - 正式会话写入失败返回 `503`，不设置 Cookie；重新登录后再完成 2FA。已经消费的 challenge 和备份码不会恢复。
- `POST /api/auth/logout` — 受保护;200 `{ ok: true }`(吊销当前 token,清 `session` cookie)
- `GET /api/auth/session` — 受保护；`200 { authenticated: true, expires_at: string(ISO), username: string, role: string }`。返回本次鉴权确认的当前角色和会话期限，前端据此显示权限入口。账号已删除返回 `401`，禁用或角色无效返回 `403`，账号或共享会话存储读取失败返回 `503`。前端收到会话接口的 `401` 或 `403` 时退出；暂时读取失败保留令牌并清空未确认的角色。

会话鉴权、身份查询和订阅令牌读取共用 `resolveSession`。普通受保护请求只解析一次会话，再读取当前账号权限；元信息接口读取失败时仍返回公开统计，但省略订阅令牌。账号恢复可读后，未被撤销的会话可以继续使用。前端在登录、挂载、窗口获得焦点和跨标签页会话变化时读取当前身份；已登录且页面可见时每分钟重查。重叠请求复用，旧会话响应不能覆盖新的登录状态。

持久化会话新增可选 `bootstrap` 标记，不改变数据库表结构或备份版本。既有受管账号的会话继续有效；旧版带 `admin` 身份、但已没有对应账号且没有来源标记的会话需要重新登录，避免与已删除的受管管理员混淆。更早的纯期限记录仍按 legacy 身份兼容，若存在同名 `admin` 账号则应用其当前权限。

会话签发和撤销在单进程内串行。持久化删除失败时，本进程禁止重新加载被撤销的令牌、用户会话或全部旧会话，会话存储恢复写入后，新登录可继续使用。退出及用户撤销失败写入审计日志。单令牌退出、全局 bootstrap 改密和直接撤销仍需成功删除持久化记录；故障消除后应重试，否则残留记录可能在重启后恢复。受管账号改密、停用和关闭 2FA 已持久化新版本，即使旧会话清理失败，后续请求及重启后也拒绝旧版本。SQL 后端每次鉴权读取共享会话记录，成功删除会话后，其他实例的后续请求也返回 `401`，无需等待缓存过期。已经通过鉴权的 HTTP 请求不在这项保证内；WebSocket 的后续事件需再次校验，详见第 6 节。bbolt 保留单进程缓存。

SQL 会话读取故障返回 `503`，客户端保留令牌等待恢复；明确缺失或过期返回 `401`。读取和写入遵守请求取消。账号写入通过 `ChangeUser` 原子更新，受管会话携带账号的 `session_version`。每次鉴权检查版本；改密前已验证的登录或 2FA challenge 即使晚完成，也无法生成可用的旧凭据会话。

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
    "probeSuccessCount": number,
    "probeFailureCount": number,
    "forwardSuccessCount": number,
    "forwardFailureCount": number,
    "byStatus": { "healthy": N, "pending": N, "unavailable": N, "blacklisted": N, "disabled": N },
    "byProtocol": { "HTTP": N, "HTTPS": N, "SOCKS5": N, "SOCKS4": N, "SS": N, "VMess": N, "Trojan": N, "VLESS": N, "TUIC": N, "Hysteria2": N, "AnyTLS": N },
    "byRegion": { "Asia Pacific": N, "Europe": N, "North America": N, "Oceania": N, "Other": N },
    "byCountry": { "US": N, "JP": N, "..." : N },
    "byTier": { "ultrafast": N, "fast": N, "medium": N, "slow": N, "auto": N }
  }
  ```

  探测计数汇总整个存储池；转发计数来自本进程的运行指标。当前速度为最近 5 秒上报字节的平均值，空闲 5 秒后归零。默认转发器在连接期间分批上报字节。

  > `byProtocol` 的 key 是 `protocolLabel(scheme)` 大写化的协议标签(11 种)。未匹配的 scheme 以原始小写串回退。`byTier` 用 `model.SpeedTier(latencyMs)`。

## 3. Nodes(代理节点)

节点包含 `capabilities: { probe: { supported, reason? }, forward: { supported, reason? }, exports: { [format]: { supported, reason? } }, insecureTLS }`。能力来自实际检测、转发及导出器判断，独立于健康状态。原因码为 `unsupported_protocol`、`unsupported_transport`、`unsupported_plugin`、`unsupported_flow`、`probe_only`、`unsupported_export`。`insecureTLS` 表示节点要求跳过证书校验，是否允许由运行时出站策略决定。

列表及 CSV 导出支持 `capability=probe|forward|export:<format>`，按能力筛选后再排序和分页，总数为筛选后的全量计数。CSV 末尾附加 `probe_supported,forward_supported,export_formats`。订阅与分发复用同一导出能力判断；全池健康统计不改为转发数量。能力筛选表示协议兼容性，地址许可、证书策略和实时连接仍须在实际拨号时满足。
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
  "forwardSuccessCount": number, // 上游建连成功尝试(entry listener,内存 metrics overlay)
  "forwardFailureCount": number, // 上游建连失败尝试(entry listener,内存 metrics overlay)
  "source": "string",
  "latestError": "string|null",
  "uploadTotal": number,        // bytes
  "downloadTotal": number,      // bytes
  "lastSuccessAt": "ISO|null",
  "lastFailureAt": "ISO|null",
  "createdAt": "ISO",
  "speedTier": "ultrafast|fast|medium|slow|auto",
  "anonymity": "transparent|anonymous|elite|unknown",
  "ipQualityScore": number,     // 0-100；0 表示尚无可用评分
  "ipQualityType": "residential|datacenter|vpn|tor|proxy|unknown|\"\"",
  "ipQualityStatus": "evaluated|no_exit_ip|database_unavailable|unknown|\"\"",
  "asn": number,                // AS 号,0 = 未知
  "asOrg": "string",            // AS 组织名,"" = 未知
  "raw": "string"               // 订阅类来源的原始 uri/config
}
```

字段说明:

- **`successCount` / `failureCount`** — probe 存活计数,由 checker/scheduler 探测路径递增,持久化在 model 上。
- **`forwardSuccessCount` / `forwardFailureCount`**：入口上游建连尝试的成败次数，成功建立时立即计入；重试另计一次。它们不代表隧道内业务请求成功率。计数保存在本进程内存，重启清零；entry 不修改 `model.SuccessCount`。
- **`lastCheck` / `healthExpiresAt` / `egressIP` / `statusReason`**：本地检测时间、有效截止时间、实际出口和状态原因。缺失时间返回 `null`。
- **单节点详情扩展**：`GET /api/nodes/:id` 返回 `observation` 和 `recentForward`，列表不携带这两项。`observation={checkedAt,durationMs,steps:[{stage,target?,state,durationMs,timeoutMs?,error?}]}` 记录 TCP、目标、速度、出口和定位阶段；备用目标成功后其余目标保持 `not_tested`。`recentForward={since,until,success,failure}` 覆盖当前分钟及之前 14 个分钟桶，窗口和样本均为本进程数据；`since` 不早于该节点实际开始采集的时间。
- **`activeConnections` / `uploadTotal` / `downloadTotal`**：连接数来自实时指标，流量为存储值加本进程记录的字节数。
- **`sourceId`**：持久化来源身份，供同名来源区分和筛选。
- **`ipQualityScore` / `ipQualityType` / `asn` / `asOrg`**：对已确认存活节点的出口 IP 离线评分。质量库刷新后自动补评，无需重新测活；评分回填不修改探测时间、计数和健康状态。ASN/ASOrg 来自 ASN MMDB 或 IP2Proxy。未命中风险名单且没有归属信息时保持未知。
- **`ipQualityStatus`**：`evaluated` 已评分，`no_exit_ip` 未取得出口 IP，`database_unavailable` 质量库未就绪，`unknown` 数据库未覆盖；空字符串用于未检查节点或旧记录。
- **`status`** — 由 `Proxy.CurrentStatus()` 派生:`blacklisted`/`disabled` 显式优先 → `Enabled=false` → `disabled` → `LastCheck` 零值或最近一次检测受阻 → `pending` → `Alive=true` 且健康结果与源 TTL 均未到期 → `healthy`，否则 `unavailable`。
- **`observation.skipped`** — 最近一次尝试被跳过的原因：`policy_blocked`、`dns_unavailable`、`engine_unavailable` 或 `unsupported_*`。`dns_unavailable` 表示配置的代理 DNS 服务暂不可用；旧版 `tls_policy_blocked` 表示曾因跳过证书参数被拒绝，重新检测会按强制校验实际尝试。跳过只记录尝试详情，不改 `LastCheck`、历史成功失败计数及连续失败次数；该状态不进入当前健康池，也不作为自动清理依据。后续有效检测解除受阻状态。
- **`latestError`** — 来源刷新保留失败摘要。旧版本丢失摘要时，只从与 `LastCheck` 同时的失败端口连接或目标请求恢复；测速、出口查询失败不用于推断节点失效。
- **`speedTier`** — `model.SpeedTier(latencyMs)`:`<200`=ultrafast、`<500`=fast、`<1500`=medium、`>=1500`=slow、`<=0`=auto。

端点:

- `GET /api/nodes?search=&protocol=&region=&country=&status=&tier=&sort=&dir=&page=&size=` → `{ items: Node[], total }`
  - `sourceId` 精确限定来源；`batch` 限定导入 API 返回的批次。筛选先于分页，导出沿用同一范围。批次过期、被淘汰或服务重启后返回 `410`，不会自动扩大到全池。
  - `protocol` 过滤值(大小写不敏感):`http`/`https`/`socks5`/`socks4`/`ss`/`vmess`/`trojan`/`vless`/`tuic`/`hysteria2`(别名 `hy2`)/`anytls`;空串 = 不过滤。
  - `status` 值:`healthy|pending|unavailable|blacklisted|disabled`(或省略取全部)
  - `sort`:`name|status|latency|successRate|country`;`dir`:`asc|desc`
- `GET /api/nodes/:id` → Node | 404
- `POST /api/nodes` — 添加手动节点。body:`{ name, protocol, host, port, ...optional }` → Node (201)
- `PUT /api/nodes/:id` — 更新节点(手动节点)。body:partial Node → Node
- 重复创建同一连接配置、或编辑后的配置与另一节点重复时返回 `409`，保留原记录。修改协议、地址或凭据后清除旧健康结果、出口评分和退避状态，等待重新探测；改名保留健康结果。
- `DELETE /api/nodes/:id` → 204
- `POST /api/nodes/:id/probe` → `{ latency, healthy, error }`(单节点健康探测,走 checker)
  - 策略阻断或协议能力不支持返回 `409`；外部核心暂不可用返回 `503`。读取节点详情可查看已保存的尝试原因。已删除、配置已变或有更新观测时不写入旧结果。
- `POST /api/nodes/:id/blacklist` → Node(status=blacklisted)
- `POST /api/nodes/:id/enable` → Node（启用，状态由现有健康结果及有效期决定）
- `POST /api/nodes/:id/disable` → Node(status=disabled)
- Bulk:`POST /api/nodes/bulk` body:`{ ids: string[], action: "probe"|"blacklist"|"enable"|"disable"|"remove" }` → `{ affected: number, errors?: [{ id, error }] }`
  - 重复 ID 只处理一次，`errors` 按请求中的首次出现顺序返回。`probe` 使用检查器的共享并发名额，完成一个节点即回写，整批结束后同步返回。`affected` 是成功处理并回写的节点数，包含已确认不可用的节点，不等于健康节点数。
  - 取消未完成探测时，保留此前成功回写；未完成节点不会增加探测失败计数。读写失败、节点已删除或配置已改变均计入逐节点错误。
- 手动和后台探测交错时，已接受结果的最近成功、失败和在线时间不会因旧快照回退。连续失败次数在当前记录上累计，后台回写后重新计算退避；比已存储 `LastCheck` 更早的结果不覆盖当前记录。
- `GET /api/nodes/regions` → `["Asia Pacific","Europe","North America","Oceania","Other"]`
- `GET /api/nodes/export?format=csv&<同 list 的 filter/sort 参数>` → CSV 下载(admin/operator/viewer 均可,只读导出)
  - `format=csv`（默认）输出 CSV；`format=plain` 输出逐行分享链接。其他格式返回 `400`。两种格式均按会话鉴权，无需订阅令牌，默认包含所有已存储节点。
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
  "format": "auto|base64|clash|json|raw",
  "scheme": "string",
  "timeout_s": number,
  "status": "active|disabled|error|refreshing",
  "enabled": boolean,
  "refreshInterval": "string (e.g. 6h; empty inherits global interval)",
  "lastRefresh": "ISO|null",
  "nextRefresh": "ISO|null",
  "nodeCount": number,
  "quality": "unknown|excellent|good|fair|poor",
  "lastError": "string|null"
}
```
- `GET /api/sources` → Source[]
- `GET /api/sources/catalog` → `{ name, url, homepage, scheme, extractRegex?, large }[]`。需要登录，提供内置公开来源目录，不抓取或写入来源。管理员和操作员通过原有 `POST /api/sources` 按需添加，查看者不能写入；`large` 提示大型聚合源的检测开销。
- `POST /api/sources` body:`{ name, url, format, scheme?, timeout_s?, refreshInterval, enabled }` → Source (201)
- `PUT /api/sources/:id` → Source
- 来源身份迁移与运行状态更新在存储事务中完成；刷新完成不会覆盖并发禁用、恢复已删除来源。重复创建或迁移到已存在的身份返回 `409`。来源名称、URL 和刷新间隔需通过校验。
- `scheme` 用于没有显式协议的地址；`timeout_s` 为非负整数秒，`0` 使用默认 30 秒，超出 Go duration 范围时拒绝。更新字段类型错误返回 `400`。
- 来源改名或更换 URL 时，在同一事务内同步已有节点的 `SourceID` 和来源名称，保留健康、人工状态和节点名称；无来源 ID 的旧节点不按名称猜测归属。
- `format=auto` 自动识别 Clash YAML、Base64、GeoNode JSON、分享链接和 `host:port`；显式格式优先于原适配器类型。
- 定时刷新按各来源的独立周期执行；空 `refreshInterval` 跟随全局周期。创建时省略该字段仍默认 `6h`，显式传 `""` 可跟随全局设置。手动刷新跳过周期限制，同一来源的并发请求共享一个抓取任务；全部来源共用 6 个抓取名额。
- 到期来源独立启动，慢来源不会阻塞其他来源的下一轮调度。来源失败至少间隔 1 秒再自动尝试，正常周期仍从上次完成时间计算；手动重试跳过该退避。自动调度发布逐源事件，手动全量刷新另有批次开始和结束事件。
- `nextRefresh` 使用运行中调度器的实际截止时间。关闭自动刷新、禁用来源或手动导入来源时为 `null`。初始化状态单独持久化，删除全部来源或恢复空来源列表后，重启不会重新导入配置种子。
- `DELETE /api/sources/:id` → 204
- `POST /api/sources/:id/refresh` → `{ job_id }`，等待该来源完成；失败返回错误。来源不存在为 `404`，来源已禁用为 `409`。
- `POST /api/sources/refresh-all` → `{ job_id }`，异步执行，逐源结果经事件总线上报。

订阅元信息统一应用于 `/api/sub`、`/api/sub/merge` 与非 JSON 分发的八种输出格式。`Profile-Title` 使用 `base64:` 加 UTF-8 Base64；`Content-Disposition` 为中文提供 `filename*` 和 ASCII 文件名回退。`Profile-Update-Interval` 单位为小时，默认 1；带凭据的订阅设置 `Cache-Control: private, no-store`。

`GET/PUT /api/config` 支持 `subscription: {title, updateIntervalHours}`，对应 YAML `subscription.title/update_interval_hours`。管理员可修改；空名称使用原格式默认名称，名称至多 120 字且不能含控制字符，周期为 1–168 小时（旧配置省略或 0 使用默认 1）。部分更新保留未提交字段，保存立即生效。当前直接上游订阅不输出 `Subscription-Userinfo`：节点流量合计不能表示客户用量或额度。

## 5. Import(粘贴内容)
- `POST /api/import/parse` body:`{ content: string, format?: "auto"|"raw"|"base64"|"clash"|"json"|"csv"|"free-text", bareScheme?: "http"|"socks5" }` →
  `{ detectedFormat, valid, invalid, duplicate, errors: [{line, content, reason}] }`(预览,不落库)
- `POST /api/import` body:`{ content, format? }` → `{ imported, valid, invalid, duplicate, nodeIDs: string[], batchID: string }`。`imported` 是保存或更新的唯一节点数，包含池内已存在的节点；`duplicate` 统计输入内重复。`nodeIDs` 是本次保存后的完整身份 ID；不同协议、凭据及传输配置分开。
- `batchID` 可用于列表、导出和检测，仅在当前中心进程保留 24 小时，最多保留最近 32 批；不存储原始凭据内容。没有有效节点时返回空 `nodeIDs` 和空 `batchID`。批次失效不会删除已导入节点；多中心部署需将这些请求路由至处理导入的实例。
- 重复导入保留健康、启停和人工名称；导入前读取旧状态失败时停止写入。人工导入与连接配置编辑标记为用户管理，自动失败清理和来源 TTL 清理均保留。

自由文本模式 `free-text` 从正文、Markdown 和代码块提取代理链接与裸 IP:端口；普通 HTTP(S) 页面链接（无显式端口或带路径/查询）被忽略，不抓取外链。裸地址默认 HTTP，可用 `bareScheme` 批量改为 SOCKS5。内容上限 2 MiB（超限 413），最多 10,000 个候选；超过候选数时整批解析失败，不部分写入。

预览额外返回 `existing`（已在库的有效节点数）与 `preview`（前 100 个有效节点的 id/host/port/scheme/name/existing）；不回传认证字段。`duplicate` 仍只计输入内重复。自由文本确认会在写锁内再次查库，跳过已有节点，`imported` 和 `nodeIDs` 只计新入库节点；其它格式保留原更新语义。修改文本、格式或裸地址协议后需重新预览。

## 6. Health Check / Diagnostics jobs

`GET/PUT /api/config` 支持 `checkTargets: [{url,status,bodyContains}]`，对应 YAML `checker.targets: [{url,status,body_contains}]`。最多 6 个目标，有配置时替代旧 `speedtest_url` 与备用列表；空数组恢复旧目标。状态码为 0（任意 2xx）或 200–299；文本匹配区分大小写，文本不超过 4096 字节，响应读取上限为 64 KiB。204 和 `/generate_204` 不允许正文断言。保存后下一轮生效，执行中的任务固定使用启动时快照。已有本地健康记录保留原观测，复测后替换。

探测机的 `check_targets` 使用同样对象，优先于该机器的旧 `targets`。未配置独立条件时，旧 `targets` 非空继续覆盖全局；否则继承全局。结果的 `parameters.check_targets` 保存实际断言，修改条件会取消旧轮次并使旧结果失效。任一目标通过仍判本轮可用，失败详情记录具体目标，不将单个目标返回的 403 或限流当作全局拉黑证据。

匿名度不能由普通响应头确定。当前检查器返回 `unknown`；旧库中没有请求回显证据的标签也按未知呈现和筛选，原始字段保留供兼容读取。真实匿名度检测需受控请求回显；TLS 与响应断言通过也不证明节点不会记录流量。

- `POST /api/check` → `{ job_id }`。可带 `?batch=<batchID>` 只检测本次导入；任务独立于 HTTP 请求继续执行。相同范围正在运行时返回已有 ID，不同范围正在运行时返回 `409`，请求不会悄悄改变范围。省略 `batch` 保持全池检查入口。
- `GET /api/check/active` → `{ job_id, done, total, healthy, unhealthy }` | `{}` 无任务
- `GET /api/check/active?job_id=<id>` → `{ job_id, done, total, healthy, unhealthy, persisted, skipped, running, err? }`。支持当前任务和最近一次结束结果；重启或结果已被新任务替换时返回 `404`。不带参数的旧接口保持原行为。
- `GET /api/check/active?latest=true`：返回当前任务或最近一次结束结果，字段同指定 `job_id` 的接口；没有任务记录时返回 `{}`。页面用此接口发现启动、定时或其他页面触发的任务，并在重连后恢复显示。
- 事件和状态均含 `skipped` 与 `persisted`，满足 `done=persisted+skipped`、`persisted=healthy+unhealthy`。删除、配置变化或已有更新结果时跳过回写；指定批次中不符合检测条件的节点也计入跳过。待检查节点不计入不可用。`healthy` 是本轮实际写入成功结果数，不是实时健康池大小。任务失败时携带 `err`；客户端按任务 ID 恢复进度。
- WebSocket `/api/ws` 流式 JSON 事件(生产代码实际发布):

  ```json
  { "type": "check.progress", "done": N, "total": N, "healthy": N, "unhealthy": N, "persisted": N, "skipped": N, "job_id": "string" }
  { "type": "check.done", "done": N, "total": N, "healthy": N, "unhealthy": N, "persisted": N, "skipped": N, "job_id": "string", "err": "string?" }
  { "type": "fetch.start", "source": "string?", "sourceId": "string?", "job_id": "string?", "total": N }
  { "type": "fetch.done", "source": "string", "sourceId": "string?", "count": N, "job_id": "string", "err": "string?" }
  { "type": "fetch.error", "source": "string", "sourceId": "string?", "job_id": "string", "err": "string" }
  ```

  事件总线还发布 `log`、`traffic` 和 `node.event`。日志来自调度器及入口；流量来自主程序定时采样；节点事件来自状态变更。事件总线消息的零值字段可能省略，客户端应按 `0` 处理。`duration_ms` 为可选扩展字段，当前调度器未提供。WS Origin 校验使用 CORS 白名单，同时允许同源和缺失 Origin 的请求。

  `traffic.upload` 和 `traffic.download` 为本进程累计字节；`currentUploadSpeed` 和 `currentDownloadSpeed` 为最近 5 秒平均速率，单位 B/s。主程序发送速率零值，确保空闲后清零。旧生产者未提供速率时，界面回退到 `/stats`，不把累计量作为速度。

  WebSocket 每次推送前重新校验会话和当前账号，空闲时每 15 秒复核一次，到期时单独关闭。会话失效用 `4001`，角色变化用 `4003`，存储暂时不可用用 `1013`。前端收到这些关闭码后重新校验身份；临时故障保留令牌，恢复连接后再次确认权限。每次校验和写入各有 5 秒超时。已通过校验、正在写入的事件无法追回。

  `/api/ws` 的认证顺序为 Bearer、显式 `?token=`、session cookie；显式无效令牌不会回退到 cookie。其他接口的原顺序不变。自动重连耗尽后显示提示，可手动重连并刷新数据；成功连接后移除提示。WS 中断后流量速率回退到 `/stats`，收到新样本后恢复实时显示。

## 7. Diagnostics / Events / Logs
- `GET /api/events?limit=50` → HealthEvent[]
  ```json
  { "id":"string","nodeId":"string","nodeName":"string","type":"healthy|unhealthy|recovered|blacklisted","timestamp":"ISO","message":"string" }
  ```
- `GET /api/logs?limit=100&level=&search=` → `{ items: [{id, time, level, message, actor?, ip?}], total }`(事件日志;level 过滤 all/audit/info/warn/error)。后端维护 ring buffer(如最近 1000 条)。新增 `audit` 级别专记变更操作(POST/PUT/DELETE)的 actor + 客户端 IP;`/api/logs?level=audit` 即审计视图。`actor` 为 `"admin"`(会话/Bearer)或 `"key:<name>"`(X-API-Key)或系统日志时为空。
- `GET /api/traffic?hours=24`（最多 168 小时） → `[{ timestamp, upload, download }]`(按小时桶;listener 关闭时为 0,后端合成 0 让图表能渲染)
- `GET /api/diagnostics/problematic?limit=5` → Node[]（只包含有探测失败记录的节点，按失败率排序）
- `GET /api/diagnostics/top-traffic?limit=5` → Node[](按 downloadTotal 排序)
- `GET /api/diagnostics/error-distribution` → `[{ type, count }]`(聚合 latestError 分类:"Connection Timeout"、"Connection Refused"、"SSL Error"、"DNS Resolution"、"Other")
- `GET /api/diagnostics/check-coverage` → `{ total, healthy, failed, pending, expired, unsupported, blocked, disabled, blacklisted }`。需登录；分类互斥，后八项之和等于 `total`。顺序为停用、黑名单、本机不支持、受阻、未测、当前健康、成功过期、最近失败。`unsupported` 结合本机原生能力和已配置外部核心；`blocked` 包含最近跳过及旧记录中的地址策略阻断。它描述当前全池，不能替代某次批次的成功率。
  - 错误分布排除受阻和当前不支持的节点；`context deadline exceeded` 与 `timed out` 归为连接超时。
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
  "preferredRegions": "Any|Asia Pacific|Europe|North America|Oceania|Other",
  "subToken": "string",           // 仅 admin 可读写；显式空串关闭订阅
  "nodeTTL": number               // 秒；0 不再给抓取节点设置过期时间
}
```
- `GET /api/config` → Settings（附 `requiresReload`；从不返回 `auth.password`，用 `hasPassword: true` 标记）。`subToken` 是公开订阅源的共享凭据，仅 admin 可读写；viewer/operator 的响应省略该值，保存时忽略他们提交的令牌字段。
- `PUT /api/config` body:Settings → `{ ok: true, requiresReload: boolean }`。支持部分字段更新；未提交的字段保留当前值。保存与热应用串行执行，避免旧请求晚完成时回滚新配置。
- 管理员显式提交 `subToken: ""` 会清空令牌并关闭公开订阅，旧令牌立即失效；省略该字段保留原值。显式 `nodeTTL: 0` 关闭后续抓取的过期时间设置；已存储节点要等重新抓取后才更新，不批量改写现有期限。
- 秒、毫秒和小时配置必须能转换为 Go duration，超界请求返回 `400`，不会写入配置或热应用。请求体读取中断也返回 `400`，不会导入已经收到的部分 YAML。
- `requiresReload` 表示已保存配置与本次进程启动配置之间仍存在待重启差异，包括 `mode`、`httpPort`、`socksPort`、`enableMultiPort`、启用时的端口范围、`bindAddress`、`allowLan`、`enableMetrics`、`enableGeoIP` 和 `geoIPDatabase`。后续保存无关字段或重复应用配置不会清除该状态；恢复为启动配置后才消除差异。导入配置或恢复数据库后保持重启提示。
- `autoRefresh` 可在运行中开关；缩短刷新、检查或清理周期会立即重建对应定时器，无需等旧周期结束。
- `healthCheckTimeout` 经 `Checker.SetTimeoutS` 即时生效，无需重启。策略、重试、阈值、检查周期、抓取周期等通过保存 hook 更新；订阅令牌通过 `Server.SetSubToken` 热更新。
- 入口端口允许 `0`，表示关闭对应监听；两个端口均为 `0` 也是有效配置。
- `preferredRegions` 默认 `Any`，空值也归一为 `Any`；地区名忽略大小写和首尾空格，非法值返回 `400`。代理入口优先选择该地区的健康节点，没有匹配候选时回退到其他健康节点。五种策略、粘性会话和失败重试共用此规则；显式指定节点的路由优先。保存后作用于新连接，不中断已有隧道，不改变订阅或分发筛选。国家信息缺失时归入 `Other`；关闭 GeoIP 后仍可使用节点已有的国家信息。
- `geoIPDatabase` 选择 GeoIP 查询来源，保存后需重启。`maxmind` 使用 `geo.mmdb_sources`，未配置来源时使用 `geo.mmdb_path`，无本地文件或文件打开失败时使用 `geo.online_url`。`ipinfo` 使用 `https://ipinfo.io/<IP>/json`；`ip2location` 使用 `https://api.ip2location.io/?ip=<IP>`，均为免密钥在线查询。选中在线服务时不加载或下载 MMDB。`enableGeoIP: false` 优先关闭全部 GeoIP 查询。
- 在线服务失败或返回无效国家代码时不缓存结果，也不把节点改为不可用；下一次探测可重新查询。已有国家信息按检查器规则保留。
- `enableMultiPort: true` 时，`portRangeStart` 和 `portRangeEnd` 必须满足 `1 <= start <= end <= 65535`，且不得覆盖已启用的 `httpPort` / `socksPort`。每个范围端口都支持 HTTP CONNECT 和 SOCKS5，共用健康池和现有认证、路由策略，不固定绑定节点。开启、关闭或更改已启用范围均需重启；禁用时修改范围不产生待重启差异。分发模式不建立入口。
- `POST /api/config/reload` → `{ ok: true, requiresReload: boolean }`。重新应用可动态更新的配置；待重启项仍返回 `requiresReload: true`。端口和运行模式在进程重启后生效，`GET /api/health`、`GET /api/stats` 的 `mode` 报告当前实际运行模式。
- `GET /api/config/export[?include_secrets=true]` → YAML 下载(admin only,审计为敏感 GET)
  - 默认脱敏:导出的 YAML 把 `auth.password`、`auth.sub_token`、`entry.auth_token`、`entry.api_keys[].key` 替换为 `"<redacted>"`(字符串占位,不泄露真实凭据)。
  - `?include_secrets=true` 仅 admin,返回含真实凭据的完整 YAML。
  - 响应:`Content-Type: text/yaml`、`Content-Disposition: attachment; filename="config.yaml"`,body = `yaml.Marshal(cfg)`(即 `config.Persist` 的内存版)。
- `POST /api/config/import` body:`<config.yaml 文本>` → `{ ok: true, reloadRequired: true }`(admin only)
  - `yaml.Unmarshal` → `config.ApplyDefaults` 补缺 → `config.Validate` → 持久化(`config.Persist`)→ 触发 onSave 热加载 hook(scheduler/entry/mgr/logx)。
  - **始终**返回 `reloadRequired: true`(导入重写整个运行时配置,稳妥起见提示重启)。
  - 危险操作:导入前前端应 confirm;审计记 `POST /api/config/import`。
- `logLevel` 现已生效:启动时由 `internal/logx` 解析为 debug/info/warn/error 分级 logger,作用于 main、scheduler、entry 的运行时日志;`PUT /api/config` 改 `logLevel` 后经 save hook 调 `appLog.SetLevel` **热生效,无需重启**(P2 已接 onSave 热更新)。

`GET /api/config` 的 `requiresReload` 为只读状态。设置页刷新后仍显示待重启提示；不会把重新应用 hook 当作监听器已重启。设置页的“撤销修改”恢复最近读取或保存的值，不发送写请求。

### 出站地址许可

`outbound.allowInsecureProxyTLS` 默认 false，拒绝上游节点中的 `skip-cert-verify` 设置。管理员可显式允许，保存后重启；目标 HTTPS 的证书校验始终启用。探测机在本地文件设置 `allow_insecure_proxy_tls`，中心下发任务不改变该许可。

`GET/PUT /api/config` 增加 `outbound: { proxyAllowedCIDRs, fetchAllowedCIDRs }`。两个字段均为 CIDR 字符串数组，默认空数组，只允许公网地址。管理员可变更许可；操作员可原样提交已有值，但改变许可返回 403。省略对象或对象中的字段保留原值，空数组清除对应许可，`null` 对象返回 400。每项最多 64 个 CIDR，非法格式返回 400，不持久化任何改动。保存后需重启，`requiresReload` 与启动配置比较。

`proxyAllowedCIDRs` 允许中心端的检查器和入口连接相应内网代理服务器；`fetchAllowedCIDRs` 允许来源、地理查询及质量数据库下载访问相应网段。公开订阅合并保持仅公网，不使用这两项内网许可。拨测、转发及直连下载使用已验证 IP，TLS 仍保留原始服务器名称；来源与数据库下载的代理行为见下节。重定向每次连接继续受限。客户端业务目标仍由入口自己的目标策略控制，不能用代理服务器许可扩大业务目标权限。

远程探测机在本地 `probe.yaml` 设置 `proxy_allowed_cidrs` 和 `fetch_allowed_cidrs`。中心端运行设置不提供这些字段，不能通过更换来源查询地址扩大探测机内网访问范围。控制器地址由探测机本地配置明确指定，独立于任务和来源查询策略。


### 下载代理配置

`outbound.fetchProxy` 对应 YAML `outbound.fetch_proxy`：空值或 `auto` 使用环境变量及 Windows 手动系统代理，`direct` 强制直连，HTTP/HTTPS/SOCKS5/SOCKS5H URL 使用固定代理。仅管理员可修改；部分更新保留未提交值。变更后 `requiresReload=true`，直到重启使用已保存配置。

代理 URL 不接受认证信息、路径或查询参数；错误不会回显地址中的凭据。需要认证时由启动环境提供。该设置用于来源、GeoIP 和 IP 质量数据下载，不改变入口及拨测线路。代理模式的域名解析和最终网络访问交给可信代理；直连保留实际 IP 校验。使用说明见 [下载代理](DOWNLOAD_PROXY.md)。


### 自动清理策略与执行结果

`GET/PUT /api/config` 增加 `cleanup: { enabled, failures, afterSeconds, cooldownSeconds, offlineGraceSeconds }`。默认启用，分别为连续失败 3 次、失败观察 1800 秒、来源重入冷却 86400 秒。失败次数范围为 2～100；两个时间范围为 60～2592000 秒。`offlineGraceSeconds` 默认 0（严格保护），显式设置 3600～2592000 秒允许长期离线探测点退出保护。策略保存后热生效，省略字段保留原值，显式 `enabled: false` 停用失败节点清理；节点 TTL 清理仍独立执行。

每轮本地检测结束及 reaper 周期执行。只删除持续探测失败的自动来源节点；失败观察时间按首个连续失败至最近一次失败计算。一次成功即重置观察窗口。手动管理、人工停用、人工拉黑、活跃连接与租约、不支持的协议会保留。默认情况下，任何启用探测点缺少当前有效的失败结论时，也保留节点。开启离线宽限后，从最近心跳与最近启用时间的较晚者计算；到期只解除该探测点对未知、过期等结果的保护，仍有效的健康结果继续保护节点，不改写任何检测状态。探测点恢复心跳立即重新参与保护。旧记录缺少上述时间时继续保护，收到心跳或重新启用后开始计时。

`GET /api/nodes/cleanup-status` 返回 `{ lastRun, removed, protected, error? }`，表示当前进程最近一次清理。尚未执行时 `lastRun` 为零时间；重启后该摘要重置。详细清理结果也进入日志。冷却记录持久化并纳入备份；重启不会清除冷却。人工导入可重新添加节点。

## 8a. Entry 配置(独立段,持久化在同一 YAML)

`entry` 与 `/api/config` 的 Settings 对象分开管理。`/api/entry/keys` 只修改 `api_keys`。`auth_token`、`allow_private_targets` 和 `rules` 通过完整配置导入热应用，或修改 YAML 后重启；Settings 局部更新不暴露这些字段。

```yaml
entry:
  http_port: 0
  socks_port: 0
  bind_address: "0.0.0.0"
  allow_lan: true
  auth_token: ""                   # 全局入口 token；与 api_keys 同时为空才免认证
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

- `auth_token` 为全局入口密钥。HTTP 使用 `Proxy-Authorization: Basic <base64(username:token)>`，密码部分和 SOCKS5 密码均可匹配 `auth_token` 或任一 `api_keys[].key`。用户名不参与密钥匹配；账号归属使用匹配的密钥名称。原有直接传密钥的 HTTP 头仍兼容。
- `allow_private_targets` — `false`(默认)时,直连分支与转发目标二次过 `IsBlockedURL` SSRF 过滤(loopback/RFC1918/CGNAT/cloud-metadata 等均拒)。
- `api_keys` — per-client,`name` 唯一(去空白),`key` 非空;短 key(<12)启动时告警。
- `rules` — 域名级;`*.suffix` 匹配严格子域(不含 apex),`*` 匹配任一域名,IP 字面量永不匹配(走默认 proxy)。

## 8b. Entry API Keys(per-client 管理)

这些接口仅管理员可用。读接口返回已保存的密钥；写接口需要 `KeyManager`，未注入时返回 `503`。主程序在分发模式下也会创建密钥管理器，无需开启代理监听器。

- `GET /api/entry/keys` → `{ keys: [{ name: string, key: string }] }`，包含完整密钥。
- `POST /api/entry/keys` body：`{ name: string, key: string, replace?: boolean }` → `201 { name, key }`。名称去除首尾空白，名称与密钥必填。`replace: false` 只新增，同名返回 `409`；`true` 或省略保持原有同名替换行为。校验失败返回 `400`。
- `DELETE /api/entry/keys/:name` → `200 { ok: true, deleted: string }` 或 `404`。客户端须对名称编码一个 URL 路径段，服务端按路由实际使用的路径解码一次；斜杠和字面百分号均可往返。

先持久化 YAML，再热更新入口密钥。写入失败不会改变内存配置和正在使用的凭据。配置整体热更新时，全局口令与客户端密钥在同一配置锁内替换；HTTP 和 SOCKS5 的一次握手使用同一凭据快照，已开始的握手与已建立的隧道不强制断开。

设置页新增密钥发送 `replace: false`。同名替换先显示确认，成功后清空输入并重新隐藏密钥；删除失败保留确认框。导入配置后重新读取密钥，角色失去管理员权限时卸载密钥面板。删除最后一个密钥且没有全局入口口令，会恢复原有的免认证代理模式，删除确认会说明此行为。分发接口仍要求会话或有效的 `X-API-Key`。

## 8c. 存储后端 (Storage Backends)

命名入口使用管理员字段 `listenerProfiles`，配置、权限、端口限制、筛选和重启契约见 [独立监听器策略](LISTENER_PROFILES.md)。它与旧客户端密钥 API 分别管理；策略密钥不会自动授权分发。`GET /api/health.listener.profiles` 显示实际绑定的策略端口。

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

SQL 后端使用 4 张业务表和 1 张来源初始化状态表，记录以 JSON 存储在 `data` 列(MySQL/SQLite 用 `JSON`,PostgreSQL 用 `JSONB`):

| 表 | 主键 | 其他 |
|---|---|---|
| `proxies(id TEXT PK, data JSON/JSONB NOT NULL, expires_at TIMESTAMPTZ)` | `id` | `expires_at` 镜像 `Proxy.ExpiresAt`(零值 NULL)+ 索引 `idx_proxies_expires` |
| `sources(id TEXT PK, data JSON/JSONB NOT NULL)` | `id` | — |
| `users(id TEXT PK, data JSON/JSONB NOT NULL)` | `id` | — |
| `sessions(id TEXT PK, data JSON/JSONB NOT NULL)` | `id` | — |
| `metadata(id TEXT PK, data JSON/JSONB NOT NULL)` | `id` | 来源初始化状态 |

`List` 走 `SELECT data → unmarshal → Go 端 matches()` 过滤,**无 SQL filter pushdown**,故过滤语义跨 bbolt/mem/SQL 一致。`BulkSave` 是方言特定的 upsert;`DeleteStale` 下推 `WHERE expires_at IS NOT NULL AND expires_at < $1` 后在 Go 侧排除 `Source=="manual"`。

### 备份快照 JSON 形状

`POST /api/backup`(admin,见 §12)在 SQL 与内存后端下产出 JSON 快照:

```json
{
  "format": "astroxy",
  "version": 1,
  "proxies":  { "<id>": { /* Proxy 记录 */ }, ... },
  "sources":  { "<id>": { /* Source 记录 */ }, ... },
  "users":    { "<id>": { /* User 记录 */ },  ... },
  "sessions": { "<id>": { /* Session 记录 */ }, ... }
}
```

各集合是 `map[id]→record`。恢复继续接受没有 `format` 和 `version` 的旧快照，但必须包含完整集合，记录 ID 必须匹配键。SQL 备份遇到损坏记录会报错；不会静默遗漏节点、来源或用户。bbolt 后端产出原始 bbolt 文件镜像（`Tx.WriteTo`）。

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

控制台下载使用订阅令牌请求文件，成功后才保存。订阅返回 `401` 时显示下载错误，不清除管理会话。链接生成器和下载使用相同的筛选值；数量须为正整数，留空表示不限制。管理员从元信息获得订阅令牌，其他角色可填写管理员提供的令牌。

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
- 合并:外部节点解析为 `model.Proxy`(`Alive=true`/`Enabled=true`/`Name=Raw`)+ 本地池节点,按协议、端点、凭据和传输配置去重。外部节点仅解析导出，未经过本地测活。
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

订阅、合并订阅与分发新增 `format=sing-box|mihomo`，分别输出原生 JSON/YAML；对应版本、参数范围和模板约束见 [原生客户端配置](CLIENT_CONFIGS.md)。`GET/PUT /api/config` 的管理员字段 `subscriptionTemplates: { singBox, mihomo }` 持久化并热生效，非管理员不返回内容且修改返回 403。新格式的候选计数使用对应原生生成器校验；无效凭据或未支持的参数不占用输出数量。

distributor 模式的核心出口，proxy 模式下同样可用。`/api/distribute` 与 `/api/distribute/stats` 受保护，鉴权接受会话和客户端 `X-API-Key`。`/distribute/refresh` 仅重测请求中的节点，不重新抓取来源。三个端点共享按 IP 的令牌桶限流，超限返回 429 和 `Retry-After`。

### `GET /api/distribute` — 选中节点并按格式输出

查询参数:

| 参数 | 取值 | 默认 | 作用 |
|---|---|---|---|
| `count` | int(1–500) | `1` | 选取节点数;`>500` 自动截到 500,`<=0`/非数字 → 400 |
| `strategy` | `round-robin` / `random` / `least-latency` / `least-connections` / `weighted` | `round-robin` | 节点选择策略 |
| `format` | `json` / `clash` / `v2ray` / `plain` / `surge` / `quantumult` / `loon` | `json` | 输出格式;未知 → 400 |
| `country` | ISO 码(如 `US`) | — | `store.Filter.Country` |
| `tier` | `ultrafast`/`fast`/`medium`/`slow`/`auto` | — | 后过滤(匹配 `model.SpeedTier(p.LatencyMs)`) |
| `anonymity` | `transparent`/`anonymous`/`elite`/`unknown` | — | `unknown` 包含未设置匿名度的记录，与节点 DTO 一致 |
| `source` | string | — | `store.Filter.Source`(按源名) |
| `probe_view` | `local` 或探测点 ID | `local` | 按该地点的有效健康结果、延迟和出口选择；不回退到其他地点 |
| `unique_exit_ip` | boolean | `false` | 按已知出口去重后选择；不删除池内节点 |
| `unknown_exit_ip` | `exclude` / `include` | `exclude` | 仅与出口去重同时使用，未知出口不计为独立 IP |
| `group` | `country-US` / `tier-fast` / `protocol-vmess` | — | 候选集生成后再按生成组标签过滤(与 `/api/sub` 同标签空间) |

候选节点必须启用、所选视角健康结果未过期、源 TTL 未到期，且不在人工禁用或黑名单状态。具体格式使用对应生成器的能力过滤，JSON 使用默认 Clash 能力；SOCKS4 因而不能进入 JSON/Clash，但可使用其支持的 plain 格式。入口转发另用 `Forwardable` 判定。远端可用允许本地自动隔离的节点通过外部客户端使用，不影响本机转发。

`probe_view`、`unique_exit_ip`、`unknown_exit_ip` 同时适用于 `/api/sub`、`/api/sub/meta`、`/api/distribute`、`/api/distribute/stats`。不存在的探测点返回 404，停用探测点返回 400，无有效结果返回空集合。远端视角不能与 `alive=false` 或包含停用节点组合。地区、条件、来源 IP 或节点配置变化导致结果失效时，不回退到本地。出口不同则清空本地出口的国家和质量数据；匿名度视角也保持未知。分发对象和响应附带 `healthView`，健康、延迟、出口来自该视角，累计检测和转发计数仍为本地历史。

顺序为生命周期/所选视角、筛选、格式能力、排序及出口去重、数量上限。IP 以解析后的标准形式比较，IPv4 映射 IPv6 视为同一出口。保留排序最优的同出口候选，默认按最低延迟；未知出口默认排除，显式包含时各自保留但不算已知独立 IP。分发 JSON 新增 `returned`、`uniqueExitIPs`、`unknownExitIPs`；`total` 是应用出口策略后的候选数量。订阅和分发下载响应提供 `X-Astroxy-Candidate-Count`、`X-Astroxy-Node-Count`、`X-Astroxy-Unique-Exit-IPs`、`X-Astroxy-Unknown-Exit-IPs`，远端订阅另提供 `X-Astroxy-Probe-View`。

选择时从候选集移除已选节点，`count` 不会因重复选择而缩水。`total` 为候选总数，`nodes` 为本次选择结果。`round-robin` / `top-n` 按本次候选顺序取前 N 个，不保存跨请求游标；需要每次变化时使用 `random` 或 `weighted`。

控制台将分发的 `round-robin` 显示为“按存储顺序”。“下载匹配节点”会按当前条件重新选择节点，随机或加权策略可能与上次表格结果不同。“使用勾选代理”从当前表格快照的 `uri` 生成分享链接，可复制或下载，不重新选取；仅包含当前显示为健康且有链接的勾选节点，并列出排除数量。该操作不刷新健康状态，旧结果可先执行复测。复测期间固定勾选范围，结束后移除已删除节点，保留操作失败条目供重试。

表格摘要分别显示当前行数、健康数和勾选数，不把首次请求的 `total` 当成复测后的可用数。复测完成提示分别报告已测和健康数。复制反馈关联当次链接内容，选择或结果变化后不显示旧反馈。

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
  `nodes` 为重测并持久化后的节点列表，`refreshed` 为成功回写的节点数。重复 ID 只检查一次，缺失节点省略。其他读取或回写错误通过可选 `errors: [{id, error}]` 返回；界面保留失败节点并展示错误。无 checker 时只返回旧状态，`refreshed=0`。

### `GET /api/distribute/stats` — 可用池统计

查询参数:无(统计全可用池)。候选过滤与 `/api/distribute` 一致:`store.Filter{Alive:true}` 后循环剪除 `!Enabled` / `Status == blacklisted|disabled` / `!proxydial.Exportable`,故 `totalAvailable` 与 `/api/distribute` 的 `total` 对齐 —— 二者口径一致,stats 的计数即分发可选池的真实规模(含 vless/hy2/anytls/tuic 等客户端可直连、但进程内入口无法转发的协议)。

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
- `byProtocol` 的 key 是 `protocolLabel(scheme)` 大写化标签(同 §2 `byProtocol`);Exportable 过滤后含全部可导出协议(HTTP/HTTPS/SOCKS4/SOCKS5/SS/VMess/VLESS/Trojan/Hysteria2/AnyTLS/TUIC),无分享链接/Clash 表示的未知 scheme 不出现。
- 本轮 stats **不加 source/group 维度**(保持统计轻量),后续可扩展。

## 10. System
- `GET /api/health` → `{ ok: true, ready: bool, draining: bool, mode, version, uptime_s, listener: { http: bool, socks: bool, mixed_ports: number[] } }`(免认证)。`ready` 在优雅关闭排空阶段为 false,供外部 LB 在进程停止前摘除流量;`draining` 显式镜像该标志;`mode` 为 `proxy` / `distributor`。**排空期返回 HTTP 503**(body 仍为 `ok:true, ready:false, draining:true`,供人工读 JSON 诊断;只有状态码翻为 503),故 Docker healthcheck(`wget --spider /api/health`)与外部 LB 探针在排空期见非 2xx 即判失败并停止发流量;非排空期维持 200。

`listener.http` / `listener.socks` 包含混合端口提供的协议能力；`mixed_ports` 只返回正在监听的范围端口。保存待重启配置不会改变该列表，启动失败、分发模式或停止后为 `[]`。

- `GET /api/version` → `{ version, build, goVersion }`(免认证)
- `GET /api/metrics` → Prometheus 0.0.4 text exposition(免认证,供 Prometheus 抓取器无 session 拉取)。指标族:`astroxy_up` / `astroxy_nodes_total{status}` / `astroxy_nodes_alive` / `astroxy_traffic_bytes_total{direction}` / `astroxy_check_duration_seconds` / `astroxy_check_alive_ratio` / `astroxy_fetch_duration_seconds{source}` / `astroxy_forward_requests_total{outcome}` / `astroxy_active_connections` / `astroxy_sources_total{status}`
- `POST /api/fetch` → `{ ok: true }`（受保护），立即刷新所有启用的可抓取来源，并等待本轮完成。逐源结果经 `/api/events`（`fetch.start`、`fetch.done` 和 `fetch.error`）回传。无调度器时返回 `503`，抓取失败返回 `500`，成功来源的结果仍保留。需要立即返回任务 ID 时，使用 `/api/sources/refresh-all`。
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
| `POST /api/entry/keys` / `DELETE /api/entry/keys/:name`（写入客户端密钥） | ✓ | ✗（403） | ✗（403） |

`GET /api/config/export`(含或不含 `?include_secrets=true`)**仅 admin**:`rbacAllowed` GET 分支将 `GET /api/config/export` 整体归为 admin-only,默认导出为脱敏占位,但仍是整份运行时配置快照(端口/绑定/源 URL/路由规则);`?include_secrets=true` 返回明文密钥,在 handler 层(`roleFromContext != admin` → 403)再校验一次作为 defense-in-depth。`GET /api/config`(脱敏 Settings,仅 `hasPassword` 布尔)对 operator/viewer 可读。`GET /api/entry/keys` 返回 key 明文,**仅 admin**(见 §8b);`POST/DELETE /api/entry/keys` 同样仅管理员可用。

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
- `POST /api/users` body `{ username: string, password: string, role: "admin"|"operator"|"viewer", disabled?: boolean }` → 201 `userDTO`。校验:`username` 必填(空白→400 `username required`)、`password` 必填(空白→400 `password required`)、`role` 必须是三合法值之一(否则 400 `invalid role (admin|operator|viewer)`)。`password` 经 `bcrypt` 哈希存储,明文从不持久化。`id` 由 username 派生(`store.UserID`),重复创建同名账号（包括并发请求）返回 `409 username already taken`，不会覆盖已有账号。
- `PUT /api/users/{id}` body `{ role?: string, disabled?: boolean }`(部分更新,省略字段保持原值) → 200 `userDTO`。**username 不可变**(id 由 username 派生,重命名会改 id 并孤立记录;改名需删除后重建)。**最后 admin 守卫**:把当前最后一个已启用 admin 降级为非 admin → 409 `cannot demote the last admin`;禁用最后一个已启用 admin → 409 `cannot disable the last admin`。store 失败按 §statusForUserErr 映射。
- `DELETE /api/users/{id}` → 204(无 body)。**自保护**:删除自己(`caller != "" && u.Username == caller`)→ 409 `cannot delete your own account`;删除最后一个已启用 admin → 409 `cannot delete the last admin`。用户不存在 404。
- `POST /api/users/{id}/change-password` body `{ new_password: string }` → 200 `{ ok: true }`。新口令 `bcrypt` 哈希存储;`new_password` 空白 → 400。修改口令后吊销该用户已有会话。
- `POST /api/users/{id}/enable-2fa` —— **两阶段单端点**:
  - 阶段 1(body 无 `code` 或为空):生成新 TOTP secret,存为 `totpSecret`(`totpEnabled` 仍为 false,故此时登录**不**要求验证码——provisional secret 不阻断登录),返回 200 `{ secret: string(base32), otpauth_uri: string }`。`otpauth_uri` 的 label 为 `Astroxy:<username>`、issuer 为 `Astroxy`,供前端渲染二维码导入验证器。
  - 阶段 2(body 带 `code`):用已存的 provisional secret 校验 6 位 TOTP。成功 → 置 `totpEnabled=true`、铸造 **8 个一次性备份码**(`bcrypt` 哈希存储,明文仅此一次返回),返回 200 `{ ok: true, backup_codes: string[] }`。验证码错误返回 `400 invalid 2FA code`，保留登记密钥和管理员会话，可换码重试。身份失效仍由鉴权层返回 `401`。
  - 阶段 1 允许无请求体；非法 JSON 或错误字段类型返回 `400`，不修改登记密钥。
  - 已启用 2FA → 409 `2FA already enabled; disable it first`(拒绝重发 secret 以免静默失效用户现有验证器条目)。带 `code` 但无 provisional secret(从未走阶段 1)→ 400 `no provisional 2FA secret; call enable-2fa without a code first`。
- `POST /api/users/{id}/disable-2fa` → 200 `{ ok: true }`。清空 `totpSecret` / `totpEnabled` / `backupCodes`。用于用户丢失验证器、admin 重新 enrollment,或不再需要 2FA。

账号创建、部分更新、删除和备份码消费使用 `Store.ChangeUser`。内存与 bbolt 在写锁或事务内执行；SQL 在 SERIALIZABLE 事务内读取最新账号、检查最后管理员和用户名冲突，再提交。SQL 的并发提交冲突返回 `409 account changed; reload and try again`，调用方重新读取后重试。口令和备份码的 bcrypt 运算在事务外完成，事务内核对版本或已验证的哈希。

创建账号、修改口令、停用账号或关闭 2FA 会生成新的随机会话版本。删除后同名重建也使用新版本。单独更改角色、重新启用账号、登记或开启 2FA 不替换既有会话版本，管理员可继续查看并保存备份码；新登录仍按当前 2FA 状态校验。清理只删除旧版本会话，改密后新登录不会被晚到的清理误删。

版本字段只存于账号与会话 JSON 中，不出现在用户 DTO，无需新增表或升级备份格式。旧账号与旧会话均缺少版本时继续兼容，首次安全变更后旧会话失效。已鉴权的请求和长连接保持原有生命周期；2FA challenge 和登录限流仍在各进程内，部署多个实例时两步登录需要会话粘性。

前端仅在管理员身份确认后挂载用户管理页和请求列表。列表读取失败显示错误及重试；登记初始化失败可重试，未取得密钥时无法确认。修改自己的密码、禁用自己的 2FA，或主动降低自己的权限后，页面清理当前会话并返回登录页。

### 备份码格式

8 个一次性码,每码由 5 个随机字节渲染为 10 位 hex、中间加连字符:`xxxxx-xxxxx`。`bcrypt` 哈希存储(`store.HashBackupCode`),明文**仅在启用成功响应里返回一次**,之后无法再读——运维必须当场保存。登录时(§1 login/2fa)可作为 TOTP 的后备凭据,匹配即消费(revoke)且不可重用。

---

## 12. Backup / Restore(全库快照与还原)

全库快照/还原为 admin-only(`rbacAllowed` 对 `/api/backup`、`/api/restore` 仅放行 admin),且 `/api/backup` 因属敏感读被 `auditMiddleware` 审计(`/api/restore` 是 mutation,本就审计)。

快照包含 `probe_data` 拨测记录：探测机身份与凭据摘要、最新任务、任务租约和各探测机的最近代理结果。旧快照没有此集合时，恢复后拨测集合为空，后来注册的凭据失效。

- `POST /api/backup` → `200`，下载完整快照 `astroxy-<ts>.db`，`ts` 为 `YYYYMMDD-HHMMSS`。响应使用 `application/octet-stream`、附件文件名、准确的 `Content-Length` 和 `Cache-Control: no-store`。服务端先在临时文件中完成快照；生成失败返回 JSON `500`，前端显示具体原因。下载期间不再占用备份读取事务。需要可写的系统临时目录及约一份快照大小的可用空间。
- 配置 `store.backup_dir` 时，完整快照另存为 `astroxy-<ts>-<随机后缀>.db`。副本写入失败记录警告，删除失败副本，继续提供已生成的下载。同一秒的多次操作保留独立文件。
- `POST /api/restore` 接受原始快照字节，上传上限为 **256 MiB**。完整接收上传后，使用共享节点写入锁串行执行还原前备份和存储替换，防止早先读取的节点在恢复后写回。上传阶段不占用节点写入锁。上传超限返回 `413`；读取中断、非法镜像、JSON 尾随非空白数据或第二个文档返回 `400`，保留现有数据。
- 配置备份目录时，还原前必须保存 `pre-restore-<ts>-<随机后缀>.db` 并完成文件同步。失败返回 `500`，保留当前数据库，删除不完整副本并记录原因。修复目录或磁盘问题后可重试。恢复保持共享存储句柄可用。成功返回 `200 { ok: true, reloadRequired: true, restoredAt: string(RFC3339 UTC) }`，并记录审计事件。恢复上传先落临时文件；bbolt 解析还会产生一份临时镜像，临时磁盘空间须容纳这些文件。
- **始终 reloadRequired**：bbolt 入口候选快照会随还原事务失效；运行任务和其他缓存仍需重启同步。入口密钥属于 YAML 配置，不随数据库快照替换。UI 保留重启提示，并立即重新查询当前会话；若快照没有该会话，则需要使用恢复后的账号重新登录。
- bbolt 恢复检查所需桶、JSON 字段类型、记录 ID 与存储键是否一致，并拒绝嵌套桶；全部通过后才开始替换。复制直接使用独立快照读事务中的值，保持活跃数据库句柄。内存与 bbolt 恢复收到取消时返回错误；事务内取消回滚替换。
- 恢复成功后清空内存会话缓存及尚未完成的 2FA 挑战，持久化会话按快照重新验证。设置页提前拒绝超限文件，恢复和配置导入执行中不关闭确认框；失败后保留文件和重试入口。
- 配置:`store.backup_dir`(yaml `backup_dir`),默认 `data/backups`(`ApplyDefaults` 填充)。空值允许——此时跳过磁盘副本,仅做 HTTP 下载/还原前安全副本则需运维自行管理落盘。

---

## 后端实现指引
- 复用既有包:model、config、source、importer、geo、ipquality、store、checker、proxydial、clash、sub、scheduler、entry、metrics、logbuf、eventbus、auth、api、web。EXTEND,不要重写(除非确有必要)。
- `internal/auth/` — session token store,compare config 密码,发不透明 token + 过期。内存 + 可选持久化。
- `internal/eventbus/` — pub/sub(log/traffic/node.event/check.progress/check.done/fetch.start/fetch.done/fetch.error → WS fanout)。scheduler/checker 发布;api WS 订阅。`log`、`traffic` 和 `node.event` 均有运行时生产者。
- `internal/entry/` — HTTP CONNECT + SOCKS5 listener：监听独立端口及混合协议范围，按策略选节点、转发、计流量和成败，超阈值自动隔离。独立端口均为 0 且未启用范围时关闭。支持客户端密钥 `api_keys`、域名规则 `rules`、全局 `auth_token`。`checkTarget` 拒绝私网、保留地址和无法解析的目标；入口预检解析失败返回 HTTP 502，超时 504，SOCKS5 0x04；私网及拒绝规则返回 403 / 0x02。目标校验受独立 `HandshakeTimeout` 限制，失败不累计为代理失败。`KeyManager` 供 `/api/entry/keys` 热加载。
- `internal/metrics/` — 内存计数(每节点 upload/download/success/failure,最近 5 秒平均速率,traffic 时序 ring buffer)。
- `internal/logbuf/` — 近期日志 ring buffer(/api/logs)。
- `internal/geo/` — 多源 MMDB 联邦(出口 IP 查询)+ region 映射 + MMDBUpdater。
- `internal/ipquality/` — 离线评分(ASN MMDB + VPN CIDR + Tor + IP2 BIN),仅测活后对出口 IP 评分。
- `internal/proxydial/` — ss/vless/trojan/socks4/hy2/anytls/tuic 真协议握手;vmess 实现完整 AEAD(v2fly v5.4.1,原生 TCP 测活,ws/grpc/h2/http 返回 `ErrUnsupported`)。
- 来源配置与运行状态（lastRefresh、nodeCount、quality、lastError）使用同一个 Store；bbolt 和 SQL 跨重启保留，内存后端仅用于当前进程。
- 状态映射:`model.Proxy.Alive` + checks → healthy/pending/unavailable/blacklisted/disabled。`Status` 字段存显式 blacklist/disabled。

## 前端实现指引
- `web/lib/api.ts` 提供类型化请求，复用 `fetch` 和 Bearer 会话；会话失效后进入 `/session-expired`。数据类型集中在 `web/lib/types.ts`。
- 页面使用真实 API 和独立的加载、失败及空数据状态。`useCheckJob` 按任务 ID 管理探测事件和串行轮询；`useFetch` 取消过期请求。
- 页面位于 `web/app/`：`/dashboard`、`/nodes`、`/sources`、`/subscriptions`、`/groups`、`/settings`、`/diagnostics` 和 `/users`。导航与操作权限按会话角色显示。
- `next.config.mjs` 设 `output: 'export'` + `images.unoptimized: true`,产出可被 Go embed 的静态 SPA。确保 client-only auth 在静态导出下工作(无 SSR)。按需处理 basePath。
- 保留 next-themes 深色/亮色、globals.css token、所有动画。

## 多地区拨测 API

管理路径使用既有会话鉴权。所有角色可读；admin 可管理探测机与凭据，admin/operator 可启动及取消任务。

| 方法与路径 | 输入与结果 |
|---|---|
| `GET /api/probes` | 探测机数组，含地区、来源 IP、连接对端、心跳时间、在线状态和最新任务统计；不含凭据摘要 |
| `POST /api/probes` | 探测机设置 → `201 {agent, token, config}`；config 可直接保存为 `probe.yaml`，token 只返回一次 |
| `PUT /api/probes/{id}` | 完整可编辑设置（见下文）→ `204` |
| `DELETE /api/probes/{id}` | 删除探测机及其任务、结果，撤销凭据 → `204` |
| `POST /api/probes/{id}/token` | 撤销旧凭据并取消本轮任务 → `{token, config}`；包含已保存的部署地址和来源 IP 查询接口 |
| `POST /api/probes/{id}/check` | `{node_ids?: string[]}` → `202` 任务；省略或空数组检查全部符合条件的节点；已运行返回 `409` |
| `POST /api/probes/{id}/cancel` | 取消本轮，保留已完成结果 → `204` |
| `GET /api/probes/{id}/results` | 支持 `state`、`source_ip`、`search`、`node_id`、`summary`、`page`、`size`；返回 `{items,total,coverage}` |
| `GET /api/probes/{id}/results?format=plain` | 下载此探测机有效可用节点的分享链接，可按 `source_ip` 限定；不应用页面分页 |
| `GET /api/probes/{id}/results?format=json` | 下载筛选后的完整结果，不分页 |
| `GET /api/probes/matrix` | 支持 `search`、`node_id`、`agent_a/state_a/source_ip_a`、B 组同名参数、`comparable`、`page`、`size`，返回 `{agents,items,total,coverage}`；每行以 agent ID 为键给出独立结果 |

矩阵先筛选全量结果再分页。`comparable=true` 要求 A/B 的有效检测参数一致；未测和失效不会冒充当前不可用。`format=json` 导出全部匹配结果；`format=plain&export_agent=<id>` 只导出所选探测点有效可用且符合全部筛选条件的节点，不受分页限制。单点结果的 plain 导出同样遵循搜索和状态筛选。

`coverage` 统计应用全部筛选后的完整范围，与当前页长无关。单点返回 `{total,healthy,unavailable,pending,stale,skipped}`；矩阵返回以探测机 ID 为键的同结构对象。`total` 等于五种状态之和，当前有效结果数为 `healthy + unavailable`。单点结果同时包含已有观测和当前符合检测条件的未测节点，新导入节点无需等待下一轮即可显示为 `pending`；已删除节点不返回。

`node_id` 精确查询单个代理在各点的结果，读取指定节点及每个探测点的结果键，不扫描全池。节点详情中的停用节点仍可查看历史结果，并标为失效。结果增加 `observation` 和 `stale_reason`，后者取 `agent_disabled/node_disabled/node_changed/source_changed/parameters_changed/expired`；前端分别解释检测位置、阶段和失效原因。

矩阵与单点结果可传 `summary=true`，仅省略阶段详情 `observation`，身份、状态、检测参数、全量筛选和覆盖统计保持一致。默认仍返回完整观测；`format=json` 导出始终保留详情。单点 `node_id` 查询只读取指定节点及该探测机的结果键；节点已删除返回空列表，尚未检测且符合条件时返回 `pending`。

任务状态为 `running`、`complete`、`cancelled`。`total/done/healthy/unhealthy/skipped` 均是本轮计数，已跳过与不可用分开。探测机状态为 `online/offline/disabled`；45 秒无心跳视为离线。

探测点附带 `enabled_since`、`cleanup_protection` 和可选 `cleanup_grace_until`。保护原因包括 `strict`、`online`、`disabled`、`grace`、`grace_expired`、`awaiting_heartbeat`。这些字段由中心计算，客户端不能指定计时起点；与心跳状态及每个结果有效期独立。

每轮优先检查未测或配置、来源 IP、检测参数已变化的节点，其余按中心记录的 `checked_at` 从旧到新排序；同时间按节点 ID 排序。`GET /api/probes` 的 `run.pace` 为派生可选字段，含 `processed_per_second`、`estimated_total_s`、`remaining_s`、`freshness_window_s` 和 `coverage_limited`。至少运行 5 秒且 `done > 0` 才提供；速率包含跳过项。运行中离线或停用、已取消任务不提供估计，完成任务使用固定结束时间。预计总耗时超过有效窗口时 `coverage_limited=true`，结果有效期不因此延长。

可编辑设置为 `name`、`region`、`expected_ip`、`interval_s`、`enabled`、`controller`、`source_ip_urls`、`targets`、`echo_urls`、`timeout_s` 和 `concurrency`。创建时始终启用。`controller` 用于生成部署配置，远程地址必须使用 HTTPS；回环地址允许 HTTP。旧 API 调用可省略，但部署前必须填写。三组 URL 各最多 6 个，必须是无用户名、密码及 fragment 的 HTTP(S) 地址。`targets` 空数组或 null 表示继承中心端；`echo_urls` null 表示继承、空数组表示关闭。`source_ip_urls` null 保留探测端文件值，空数组恢复默认服务。`timeout_s` 为 0（默认 5 秒）或 1～30 秒；`concurrency` 为 0（默认 8）或 1～8。检测目标、出口查询或超时改变时取消当前任务，旧结果失效；并发改变在下一轮应用。

结果字段包含 `node_id`、`config_hash`、`agent_id`、`run_id`、`source_ip`、`egress_ip`、`alive`、`latency_ms`、`error`、`skipped`、`checked_at`、`expires_at` 和 `state`。`state` 为 `healthy/unavailable/pending/skipped/stale`，使用时以派生的 state 为准；`alive` 是原始观测值。任务开始时固定检测目标，目标改变会使此前结果失效。

`checked_at` 使用中心分配本批租约的时间，`expires_at` 为该时间加 `max(15 分钟, 2 × 自动间隔)`。升级前已分配且没有租约开始时间的批次，回退到中心接收报告时间。`observation.checkedAt` 是探测端诊断时间，不参与有效期计算。

Worker 路径仅使用该探测机的 `Authorization: Bearer <token>`，管理会话不能代替：

- `POST /api/probe-worker/{id}/settings` → `{enabled, source_ip_urls}`。停用时仍可读取，Worker 等待重新启用；凭据失效返回 `401`。每批工作前调用，来源查询地址无需重启生效。
- `POST /api/probe-worker/{id}/heartbeat`，输入 `{source_ip}` → `204`。来源 IP 不符合绑定返回 `409`，停用返回 `403`，凭据失效返回 `401`。
- `POST /api/probe-worker/{id}/claim` → `{run_id,lease_id,source_ip,work,parameters}`，parameters 包含 `targets`、`echo_urls`、`timeout_s` 和 `concurrency`。没有任务时 `work` 为空；节点配置只发给持有效凭据的已分配探测机。停用时 claim/report 同样返回 `403`。
- `POST /api/probe-worker/{id}/report`，输入 `{run_id,lease_id,source_ip,results}` → `204`。请求体最多 8 MiB，超限返回 `413`；只接受一个 JSON 值，拼接报告返回 `400`。每批、阶段数量和字段长度另行校验。必须提交本批全部节点且无重复，身份和配置摘要必须匹配；旧租约、恰好到达租约截止时间、取消任务及来源改变拒收。重复确认已提交批次不会重复计数。

远程结果独立存储，不覆盖本地健康状态；备份恢复包含探测状态。部署与结果边界见 [多地区拨测指南](REGIONAL_PROBES.md)。

## 测试
- 后端:为新包扩展测试(auth、eventbus、entry stub、metrics、logbuf、region map、status 派生、import parser、sources CRUD、ipquality 评分、proxydial 握手、sub URI 还原)。httptest + mem store 集成测。新代码覆盖率 ≥80%。
- 前端:Vitest(devDep)测 `lib/api.ts`(mock fetch)与关键 helper。`npm run build`(静态导出)必须通过。


## 节点近期稳定性

节点 DTO 的 `stability` 为 `{samples,successes,transitions,since,until}`。最多 32 次、24 小时内的本地检测；无样本时计数为 0、时间为 null。`transitions` 统计相邻样本的成功/失败切换，不是持续在线率或流量请求成功率。远端订阅视角不返回本地样本作为远端证据。节点详情显示实际覆盖时间。

入口的加权与新粘性选点结合主动样本成功比例和近期被动建连 EWMA，至少 4 个样本才降权。被动数据沿用内存计数器生命周期，重启后重新积累，15 分钟无数据回到未知；主动历史持久化，24 小时外不参与评分。未知样本不伪造为失败。目标连接拒绝不增加全局建连失败计数，目标站业务 HTTP 403 也不等于代理 TCP 故障。


### 场景检测与筛选

中心设置新增 `scenarios`；探测点同名字段 `null` 继承、`[]` 关闭。节点及地区结果返回带模板、状态与有效期的 `scenarios`。订阅、分发新增 `scenario=<名称>`，仅选有效成功结果；metadata 的 `scenarios` 为当前视角配置的名称列表。完整字段、结果解释、资源预算见 [场景检测](SCENARIO_CHECKS.md)。


### 来源贡献

来源读写新增 `extractRegex`；列表返回 `lastYield`、`associatedCount`、`scoredCount`、`highQualityCount`、`consecutiveErrors`、`qualityUpdatedAt`。节点返回 `discoveries`，`sourceId` 筛选全部发现关系。旧 `source` 筛选语义保持。字段计数与提取限制见 [来源贡献](SOURCE_CONTRIBUTION.md)。


### 告警、请求调试与 PAC

- `alerts` 设置和 `GET /api/alerts` 仅管理员可用，接收地址在配置导出中脱敏。投递语义见 [Webhook 告警](WEBHOOK_ALERTS.md)。
- `POST /api/nodes/{id}/request` 支持受限 GET/HEAD 调试，沿用操作员权限，详见 [请求调试](REQUEST_DEBUGGER.md)。
- `GET /api/sub/pac` 使用订阅令牌和实际监听器生成 PAC，详见 [PAC 配置](PAC.md)。


### 外部核心、中转链与探测权限

- 管理员 `engine` 设置包含 `enabled`、`path`（sing-box）、`xrayPath`（Xray）、`maxProcesses`、`batchSize`，保存后重启生效。启用时至少提供一个核心的绝对路径；两种核心共用进程上限。YAML 字段对应 `path`、`xray_path`、`max_processes` 和 `batch_size`。非管理员不可修改或读取核心路径。能力 DTO 按实际运行引擎计算，见 [外部核心](OUTBOUND_ENGINE.md)。
- 节点更新 `relayIds` 设置按顺序排列的中转快照；身份改变后使用响应中的新 `id`，见 [中转链](RELAY_CHAINS.md)。
- 探测点 `scope` 指定全部、来源或节点集合；省略更新保留，空指定集合拒绝全池回退，见 [授权范围](PROBE_SCOPE.md)。
- 节点列表的 API 参数和排序语义保持；可索引分页及后端支持范围见 [存储查询](STORAGE_QUERIES.md)。

## 工作台节点整理与资产

- 节点 DTO/PUT 增加 `pinned`、`retained`（布尔）和 `asset`。`sort=pinned` 让已置顶节点优先，组内按 ID 排序；只影响网页列表，不改变健康或转发权重。批量操作增加 `pin/unpin/retain/unretain`。
- 保留节点继续检测，但免于失败清理及来源 TTL 清理。人工 DELETE 返回 409，批量删除逐项报错，需先解除保留。重新抓取、重新导入、连接参数编辑及备份恢复保留这些字段。
- 节点和来源的 `asset` 使用 `{vendor,costMinor,currency,billingCycle,expiresAt,notes}`。`costMinor` 为非负整数最小货币单位（上限 9e12），有费用必须指定三字母大写币种；周期为 `once/monthly/yearly` 或空，时间为 RFC3339。省略 asset 保留，提交对象整体替换，null 清空。来源费用不摊算或复制到节点。
- `GET /api/assets/due` 返回 `{items:[{kind,id,name,asset}],total}`，包含已经到期及 30 天内到期的节点/来源，按期限排序，最多返回 100 条。需要管理会话；合同到期不自动改健康、删除或停用。
- `/api/sub`、`/api/sub/merge`、`/api/distribute`、`/api/nodes/export` 支持 `name_template`，占位符为 `{{flag}} {{cc}} {{ip_type}} {{latency}} {{seq}} {{name}}`。模板最多 240 字，未知占位符 400；输出清理控制字符/配置分隔符，重复名称追加序号。模板只应用本次输出，不改存储身份或连接配置；空模板保留原行为。网页订阅与分发页面可填写。


## 工作台与客户访问增量

使用流程、配额语义和 CLI 见 [工作台指南](WORKBENCH_USAGE.md)。

| 接口 | 权限与结果 |
|---|---|
| GET/POST `/api/entry/clients` | 管理员列举/创建客户；新密钥一次性返回，持久记录仅含哈希 |
| PUT `/api/entry/clients/{id}` | 管理员按稳定 ID 改名和 policy；限制变化关闭活动隧道 |
| POST `/api/entry/clients/{id}/rotate-key` | 轮换密钥，客户 ID 和用量保持 |
| GET `/api/entry/clients/{id}/usage` | 已确认 upload/download、reserved、quota、账期 |
| GET `/api/entry-sub?entry=...&format=...&key=...` | 客户 Key 鉴权，只输出统一入口配置及该客户用量；不使用独立下载授权 |
| GET `/api/client/receipts` | 本客户最近 100 个回执；有效期 10 分钟 |
| POST `/api/feedback` | receipt、nodeId、target、cooldownSeconds；归属不符 403、限频/容量 429 |
| GET `/api/sessions` | 本客户租约的 ID、generation、出口、到期及路由条件 |
| POST `/api/sessions/{id}/rotate` | generation + idempotencyKey；无不同已知出口或旧版本 409 |
| GET/DELETE `/api/connections[/{id}]` | 读取活动连接或取消指定 ID；查看者隐去客户身份和来源 |
| POST `/api/connections/close` | 按固定 ids 关闭，最多 500 项，幂等 |
| POST `/api/route/dry-run` | target/profile/clientId/username，只读评估运行规则 |

反馈/会话支持 `X-API-Key` 和 `profile`；管理会话额外提供 clientId。分发的 `target` 启用目标冷却筛选并返回 receipts。`protocol` 接受逗号分隔协议，`qualityType` 限制质量类型，`client=env` 仅返回可由环境变量代理使用的简单节点。

客户 policy 字段：disabled、expiresAt、operations、selection、groupId、blockedDomains、maxConnections、maxNetworkConnections、quotaBytes、periodStart、periodDays、bytesPerSecond。operations 缺省为兼容权限，空列表为全部拒绝。quotaBytes 缺省不限、0 禁流量；并发与速率 0 表示不限。非管理员不能修改节点 allowedClientIds。


工作台客户接口 `GET/POST /api/entry/clients`、`PUT /api/entry/clients/{id}`、`POST /api/entry/clients/{id}/rotate-key` 和 `GET /api/entry/clients/{id}/usage` 接受可选 `profile` 查询参数（监听器 ID 或名称）。省略时使用默认入口；客户 ID 不能跨监听器操作。`/api/entry-sub` 同样支持 `profile`，输出相应客户用量。业务及分发 API 的 `profile` 用于选择同一运行监听器。

`listenerProfiles[].id` 是持久身份。网页修改监听器时回传该字段，改名不改变客户 ID 和租约命名空间；旧配置自动建立兼容身份。专用客户 API 热更新密钥/策略，监听端口与路由仍需重启。监听器通用表单保留已托管的哈希凭据，停用、改名和轮换使用客户接口。

### 代理服务器 DNS

管理员可通过 `outbound.proxyDNS` 保存独立 DoH 地址，对应 YAML `outbound.proxy_dns`。留空使用系统 DNS；非空必须是 IP 主机的 HTTPS URL，不能带凭据、查询参数或片段，端点也须符合代理地址许可。保存后 `requiresReload=true`，部分更新保留已有字段；非管理员修改返回 403。此设置用于检测、入口与请求调试的代理地址解析，不改变来源下载线路。探测端在本地 `probe.yaml` 配置顶层 `proxy_dns`。
