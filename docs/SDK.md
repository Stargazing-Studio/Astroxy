# Astroxy SDK 与 API 调用指南

本文档面向通过 HTTP API 集成 Astroxy 的开发者,覆盖认证、两种运行模式(proxy / distributor)的 API 使用、订阅输出、WebSocket 事件流,以及多语言示例。

Base URL 同源,API 挂载在 `/api` 下,WebSocket 在 `/api/ws`。示例中 `http://127.0.0.1:8090` 为默认 API 地址(见 `config.api.addr`)。

---

## 目录

1. [运行模式](#1-运行模式)
2. [认证](#2-认证)
3. [代理模式 API(proxy mode)](#3-代理模式-apiproxy-mode)
4. [分发模式 API(distributor mode)](#4-分发模式-apidistributor-mode)
5. [订阅 API](#5-订阅-api)
6. [WebSocket 事件流](#6-websocket-事件流)
7. [多语言示例](#7-多语言示例)
8. [错误处理](#8-错误处理)
9. [速率限制](#9-速率限制)

---

## 1. 运行模式

Astroxy 有两种运行模式,通过配置文件顶层 `mode` 字段切换:

| 模式 | `mode` 值 | 入口监听器 | API 能力 |
|---|---|:---:|---|
| **代理模式** | `proxy`(默认) | 启动 | 管理代理池、触发检查、刷新源、转发流量 |
| **分发模式** | `distributor` | 不启动 | 获取节点、刷新节点、获取分发统计 |

```yaml
# configs/config.yaml
mode: proxy       # 或 distributor
```

代理模式下,Astroxy 作为完整的正向代理运行:入口监听器(HTTP CONNECT + SOCKS5)接收客户端流量,经策略选择健康节点转发,自动黑名单失败超阈值的节点。API 主要用于管理代理池。

分发模式下,Astroxy 不启动入口监听器,仅作为节点分发服务:客户端通过 API 获取可用节点列表自行使用。API 提供 `GET /api/distribute` 获取节点、`POST /api/distribute/refresh` 刷新指定节点、`GET /api/distribute/stats` 查看分发统计。

两种模式共享节点抓取(scheduler)、测活(checker)、订阅(sub)等核心能力。`GET /api/health` 与 `GET /api/stats` 响应中均包含 `mode` 字段标识当前模式。

> 切换模式需修改配置文件并重启实例。运行中无法热切换模式。

---

## 2. 认证

会话登录、2FA 登录、订阅、健康和版本接口可公开访问。`/api/auth/session`、`/api/auth/logout` 及管理接口需要认证。Astroxy 支持三种认证方式:

### 2.1 Session Token(会话令牌)

通过 `POST /api/auth/login` 登录获取,适合管理 UI 与有状态的客户端:

```bash
# 登录获取 token
curl -X POST http://127.0.0.1:8090/api/auth/login \
  -H "Content-Type: application/json" \
  -d '{"username":"admin","password":"admin","remember":false}'

# 响应:{"token":"<session-token>","expires_at":"2026-08-16T12:00:00Z"}
```

获取 token 后,通过以下任一方式传递:

- **Authorization 头**(推荐):`Authorization: Bearer <token>`
- **Session Cookie**:`Cookie: session=<token>`
- **查询参数**(WebSocket 场景):`?token=<token>`

```bash
# 用 session token 访问受保护端点
curl http://127.0.0.1:8090/api/nodes \
  -H "Authorization: Bearer <session-token>"
```

### 2.2 X-API-Key(分发客户端密钥)

适合分发模式下的无状态客户端。在 `config.entry.api_keys` 中配置 per-client 密钥后,客户端通过 `X-API-Key` 头认证:

```yaml
# configs/config.yaml
entry:
  api_keys:
    - name: "client-a"
      key: "long-random-key-string"
    - name: "client-b"
      key: "another-long-random-key"
```

```bash
curl http://127.0.0.1:8090/api/distribute?count=5 \
  -H "X-API-Key: long-random-key-string"
```

X-API-Key 在认证中间件中最先检查:当 `KeyManager` 已注入且 header 匹配任一配置的 per-client 密钥时,请求直接通过,无需 session token。这使得分发客户端无需登录即可访问 `GET /api/distribute`、`POST /api/distribute/refresh`、`GET /api/distribute/stats` 等端点。密钥比较使用常量时间比较,防止时序攻击。

### 2.3 Sub Token(订阅令牌)

仅用于订阅端点(`/api/sub`、`/api/sub/merge`)。订阅端点为 **fail-closed**:`config.auth.sub_token` 必须非空,否则端点直接返回 `401`,不会公开分发节点池。配置后订阅请求需携带匹配的 sub token:

```bash
# 查询参数方式
curl "http://127.0.0.1:8090/api/sub?format=clash&token=<sub_token>"

# 请求头方式
curl http://127.0.0.1:8090/api/sub?format=clash \
  -H "X-Sub-Token: <sub_token>"
```

`sub_token` 未配置(默认空)时,订阅端点一律返回 `401 subscription token not configured` —— 必须显式设置 `config.auth.sub_token`,并把内嵌 `?token=<sub_token>` 的订阅 URL 分发给客户端,Clash 等无会话客户端才能拉取。

### 2.4 认证方式选择

| 场景 | 推荐方式 |
|---|---|
| 管理 UI、运维脚本 | Session Token(Bearer header) |
| 分发模式客户端、自动化拉取 | X-API-Key |
| Clash / V2ray 客户端订阅拉取 | Sub Token(必须显式配置,否则 401) |
| 浏览器 WebSocket | Session Token via `?token=` 查询参数 |

---

## 3. 代理模式 API(proxy mode)

代理模式下,API 用于管理代理池、触发测活、刷新源、查看统计与诊断。以下端点均需 session token 认证。

### 3.1 节点管理

```bash
# 获取节点列表(分页 + 过滤)
curl "http://127.0.0.1:8090/api/nodes?page=1&size=25&protocol=ss&status=healthy&sort=latency&dir=asc" \
  -H "Authorization: Bearer <token>"

# 响应:{"items":[{...Node...}],"total":120}

# 获取单个节点
curl http://127.0.0.1:8090/api/nodes/<node-id> \
  -H "Authorization: Bearer <token>"

# 添加手动节点
curl -X POST http://127.0.0.1:8090/api/nodes \
  -H "Authorization: Bearer <token>" \
  -H "Content-Type: application/json" \
  -d '{"name":"my-node","protocol":"ss","host":"1.2.3.4","port":8388}'

# 更新节点
curl -X PUT http://127.0.0.1:8090/api/nodes/<node-id> \
  -H "Authorization: Bearer <token>" \
  -H "Content-Type: application/json" \
  -d '{"name":"renamed"}'

# 删除节点
curl -X DELETE http://127.0.0.1:8090/api/nodes/<node-id> \
  -H "Authorization: Bearer <token>"

# 单节点探测
curl -X POST http://127.0.0.1:8090/api/nodes/<node-id>/probe \
  -H "Authorization: Bearer <token>"
# 响应:{"latency":120,"healthy":true,"error":""}

# 黑名单 / 启用 / 禁用
curl -X POST http://127.0.0.1:8090/api/nodes/<node-id>/blacklist -H "Authorization: Bearer <token>"
curl -X POST http://127.0.0.1:8090/api/nodes/<node-id>/enable -H "Authorization: Bearer <token>"
curl -X POST http://127.0.0.1:8090/api/nodes/<node-id>/disable -H "Authorization: Bearer <token>"

# 批量操作
curl -X POST http://127.0.0.1:8090/api/nodes/bulk \
  -H "Authorization: Bearer <token>" \
  -H "Content-Type: application/json" \
  -d '{"ids":["id1","id2","id3"],"action":"probe"}'
# 响应:{"affected":3}
```

节点列表查询参数:

| 参数 | 说明 |
|---|---|
| `search` | 名称模糊搜索 |
| `protocol` | `http`/`https`/`socks5`/`socks4`/`ss`/`vmess`/`trojan`/`vless`/`tuic`/`hysteria2`(`hy2`)/`anytls` |
| `region` | 区域 |
| `country` | ISO 国家码(如 `US`) |
| `status` | `healthy`/`pending`/`unavailable`/`blacklisted`/`disabled` |
| `tier` | `ultrafast`/`fast`/`medium`/`slow`/`auto` |
| `sort` | `name`/`status`/`latency`/`successRate`/`country` |
| `dir` | `asc`/`desc` |
| `page` / `size` | 分页 |

按会话导出全部分享链接可用 `GET /api/nodes/export?format=plain`；导出 CSV 使用 `format=csv`。两者复用列表筛选参数，均无需订阅令牌。

### 3.2 触发检查

```bash
# 触发全量测活(已在跑则返回同一 job_id)
curl -X POST http://127.0.0.1:8090/api/check \
  -H "Authorization: Bearer <token>"
# 响应:{"job_id":"abc123"}

# 查询检查进度
curl http://127.0.0.1:8090/api/check/active \
  -H "Authorization: Bearer <token>"
# 响应:{"job_id":"abc123","done":50,"total":120,"healthy":40,"unhealthy":10}

# 按任务 ID 查询；任务结束后仍可读取最近一次结果
curl "http://127.0.0.1:8090/api/check/active?job_id=abc123" \
  -H "Authorization: Bearer <token>"
# 响应额外包含 running:false 和可选 err
```

查询任务时使用启动返回的 `job_id`。`unhealthy = done - healthy`，尚未检查的节点不计入不可用。WebSocket 丢失结束事件时可轮询指定任务。服务重启或结果被下一次已完成任务替换后返回 `404`。

### 3.3 源管理

定时刷新优先使用来源自己的 `refreshInterval`；传空字符串可跟随全局周期。单来源刷新等待完成后响应，`refresh-all` 立即返回任务 ID。同一来源的重叠刷新共享任务。来源已禁用时，先启用再刷新。创建和编辑可指定 `scheme` 及 `timeout_s`；`0` 秒使用默认 30 秒。改名和更换 URL 会在事务中迁移已有节点归属。

```bash
# 刷新所有源
curl -X POST http://127.0.0.1:8090/api/sources/refresh-all \
  -H "Authorization: Bearer <token>"
# 响应:{"job_id":"def456"}

# 刷新单个源
curl -X POST http://127.0.0.1:8090/api/sources/<source-id>/refresh \
  -H "Authorization: Bearer <token>"
# 响应:{"job_id":"ghi789"}

# 列出所有源
curl http://127.0.0.1:8090/api/sources \
  -H "Authorization: Bearer <token>"

# 添加源
curl -X POST http://127.0.0.1:8090/api/sources \
  -H "Authorization: Bearer <token>" \
  -H "Content-Type: application/json" \
  -d '{"name":"my-source","url":"https://example.com/sub","format":"auto","refreshInterval":"6h","enabled":true,"scheme":"socks5","timeout_s":30}'
```

### 3.4 统计与诊断

```bash
# 仪表盘统计
curl http://127.0.0.1:8090/api/stats \
  -H "Authorization: Bearer <token>"

# 诊断：有探测失败记录的节点，按失败率排序
curl "http://127.0.0.1:8090/api/diagnostics/problematic?limit=5" \
  -H "Authorization: Bearer <token>"

# 诊断:流量 Top 节点
curl "http://127.0.0.1:8090/api/diagnostics/top-traffic?limit=5" \
  -H "Authorization: Bearer <token>"

# 错误分布
curl http://127.0.0.1:8090/api/diagnostics/error-distribution \
  -H "Authorization: Bearer <token>"

# 延迟分布
curl http://127.0.0.1:8090/api/diagnostics/latency-distribution \
  -H "Authorization: Bearer <token>"

# 流量时序(按小时桶)
curl "http://127.0.0.1:8090/api/traffic?hours=24" \
  -H "Authorization: Bearer <token>"

# 事件日志
curl "http://127.0.0.1:8090/api/events?limit=50" \
  -H "Authorization: Bearer <token>"

# 系统日志
curl "http://127.0.0.1:8090/api/logs?limit=100&level=warn&search=" \
  -H "Authorization: Bearer <token>"
```

### 3.5 配置与入口密钥

```bash
# 读取配置
curl http://127.0.0.1:8090/api/config \
  -H "Authorization: Bearer <token>"

# 更新配置(保存并热应用可热改字段;listener/端口/运行模式变更需重启进程;sub_token 经保存 hook 热应用)
curl -X PUT http://127.0.0.1:8090/api/config \
  -H "Authorization: Bearer <token>" \
  -H "Content-Type: application/json" \
  -d '{"strategy":"round-robin","autoBlacklist":true}'

# 重新应用动态配置；不重启监听器或切换运行模式
curl -X POST http://127.0.0.1:8090/api/config/reload \
  -H "Authorization: Bearer <token>"

# 入口 per-client 密钥管理(admin)
curl http://127.0.0.1:8090/api/entry/keys \
  -H "Authorization: Bearer <token>"

curl -X POST http://127.0.0.1:8090/api/entry/keys \
  -H "Authorization: Bearer <token>" \
  -H "Content-Type: application/json" \
  -d '{"name":"client-c","key":"new-long-random-key","replace":false}'

curl -X DELETE http://127.0.0.1:8090/api/entry/keys/client-c \
  -H "Authorization: Bearer <token>"
```

新增时传 `replace: false`，同名会返回 `409`。确认轮换后传 `replace: true`；省略此字段仍按原有规则替换同名密钥。删除带斜杠的名称时，编码为单个路径段，例如 `branch/laptop` 使用 `/api/entry/keys/branch%2Flaptop`。密钥变更对后续握手生效，已有隧道继续使用。


> `GET /api/config`、`PUT /api/config` 和 `POST /api/config/reload` 的 `requiresReload` 表示仍有配置需要重启进程。保存端口、绑定地址、运行模式、指标或 GeoIP 开关后，该状态会跨后续保存和页面刷新保留；重新应用配置不会假报监听已切换。`autoRefresh`、检查周期、`healthCheckTimeout` 和 `auth.sub_token` 保存后动态生效。多端口范围支持 HTTP CONNECT 和 SOCKS5，启用或更改已启用的范围后需重启。`GET /api/health` 的 `listener.mixed_ports` 返回实际绑定端口；保存成功不表示已经切换监听。

更新时省略字段会保留原值。管理员提交 `{"subToken":""}` 会关闭公开订阅并使旧令牌立即失效；操作员不能修改该字段。`{"nodeTTL":0}` 关闭后续抓取的过期时间设置，已有期限在重新抓取前保留。超出运行时范围的周期或超时会返回 `400`。

---

## 4. 分发模式 API(distributor mode)

分发模式下,Astroxy 不启动入口监听器,客户端通过 API 获取节点自行使用。以下分发端点需 session token 或 X-API-Key 认证。

### 4.1 获取节点

```
GET /api/distribute?count=N&strategy=round-robin&country=US&tier=fast&format=json
```

查询参数:

| 参数 | 取值 | 默认 | 作用 |
|---|---|---|---|
| `count` | int(1–500) | `1` | 返回节点数量;超过候选池大小则去重后返回全部可用节点 |
| `strategy` | `round-robin`/`random`/`least-latency`/`least-connections`/`weighted` | `round-robin` | 节点选择策略 |
| `country` | ISO 码(如 `US`) | — | 过滤国家 |
| `tier` | `ultrafast`/`fast`/`medium`/`slow`/`auto` | — | 过滤速度档位 |
| `format` | `json`/`clash`/`v2ray`/`plain` | `json` | 输出格式 |

可选节点必须启用，健康结果和源 TTL 均未到期。`proxydial.Exportable` 判断外部客户端的默认格式支持；HTTP、HTTPS、SOCKS5、SS、VMess、VLESS、Trojan、Hysteria2、AnyTLS 和 TUIC 可导出，SOCKS4 不在默认 Clash 格式的支持集合内。入口转发另用 `Forwardable` 判断。选择不放回，`count` 不因重复选择而缩水。

`format=json` 返回 `{"nodes":[Node…],"total":N}` —— `nodes` 是选中节点数组(单对象 shape 同 `GET /api/nodes`),`total` 是过滤后候选池的大小(可能大于 `nodes` 数量,因为 `count` 限制了返回条数)。其他 format 与 `/api/sub` 行为一致(见[订阅 API](#5-订阅-api)),只包含选中节点。

```bash
# 用 X-API-Key 获取 5 个美国 fast 档节点(JSON)
curl "http://127.0.0.1:8090/api/distribute?count=5&country=US&tier=fast&format=json" \
  -H "X-API-Key: <api-key>"

# 用 session token 获取 10 个节点(Clash 格式)
curl "http://127.0.0.1:8090/api/distribute?count=10&format=clash" \
  -H "Authorization: Bearer <token>"

# 响应(json):
# {
#   "nodes": [
#     {"id":"1.1.1.1:8080:http","name":"US-HTTP-1","protocol":"HTTP","host":"1.1.1.1","port":8080,"countryCode":"US","status":"healthy","latency":100,"speedTier":"ultrafast",...},
#     ...
#   ],
#   "total": 4
# }
```

### 4.2 刷新节点

```
POST /api/distribute/refresh
body: {"ids": ["id1", "id2"]}
```

触发指定节点的重新测活,返回刷新后的节点状态。响应与 `GET /api/distribute?format=json` 同构:`nodes` 为刷新后节点数组(每项同 nodeDTO shape),`refreshed` 为实际重新探测并持久化的节点数。`ids` 上限 500。未找到的 ID 静默跳过（不计入 `refreshed`）。其他读取或回写错误返回可选 `errors: [{id, error}]`，调用方应保留失败条目并提示重试。重复 ID 只处理一次。未接入 checker 的开发实例仅返回旧状态，`refreshed=0`。

```bash
curl -X POST http://127.0.0.1:8090/api/distribute/refresh \
  -H "X-API-Key: <api-key>" \
  -H "Content-Type: application/json" \
  -d '{"ids":["node-id-1","node-id-2"]}'

# 响应:
# {
#   "nodes": [
#     {"id":"node-id-1","name":"...","protocol":"HTTP","host":"...","port":8080,"status":"healthy","latency":120,...},
#     {"id":"node-id-2",...}
#   ],
#   "refreshed": 2
# }
```

> 注意:刷新只针对已存在的节点重跑探测,不应用作"批量获取节点"的替代 —— `GET /api/distribute` 才是选择器入口。

### 4.3 分发统计

```
GET /api/distribute/stats
```

返回当前候选池(可导出性过滤后的健康+启用节点)的聚合统计:总数、按国家/档位/协议分布。`totalAvailable` 与 `GET /api/distribute` 响应的 `total` 同源(都基于 `proxydial.Exportable`),可直接用作"可分发节点规模"的依据。

```bash
curl http://127.0.0.1:8090/api/distribute/stats \
  -H "X-API-Key: <api-key>"

# 响应:
# {
#   "totalAvailable": 4,
#   "byCountry": {"US": 2, "JP": 1, "DE": 1},
#   "byTier": {"ultrafast": 2, "fast": 1, "slow": 1},
#   "byProtocol": {"HTTP": 1, "SOCKS5": 1, "HTTPS": 1, "SS": 1}
# }
```

`byProtocol` 的键为 `protocolLabel` 大写形式:`HTTP`/`HTTPS`/`SOCKS5`/`SOCKS4`/`SS`/`VMess`/`VLESS`/`Trojan`/`Hysteria2`/`AnyTLS`/`TUIC`(与 `GET /api/nodes`、`GET /api/distribute` 的 `protocol` 字段一致;可导出协议全部计入,无表示的未知 scheme 不计)。`byTier` 键为 `ultrafast`/`fast`/`medium`/`slow`/`auto`。国家码缺失的节点归入 `"unknown"`。

### 4.4 通用端点(两种模式均可用)

分发模式下,以下通用端点同样可用(需认证):

- `GET /api/nodes` — 节点列表(分页 + 过滤)
- `POST /api/check` — 触发测活
- `POST /api/sources/refresh-all` — 刷新所有源
- `GET /api/sub` — 订阅输出(需有效 sub token,详见[订阅 API](#5-订阅-api))
- `GET /api/stats` — 统计(含 `mode` 字段)
- `GET /api/health` — 健康检查(含 `mode` 字段)

---

## 5. 订阅 API

订阅端点为 **fail-closed**:Clash 等客户端虽无会话,但必须有有效 sub token —— `config.auth.sub_token` 必须非空且请求需 `?token=` 或 `X-Sub-Token` 头匹配,否则返回 401;`sub_token` 未配置(空)时端点一律 401。

### 5.1 六格式订阅输出

```
GET /api/sub?format=<format>&alive=true&country=US&tier=fast&limit=50&sort=latency
```

| `format` 值 | Content-Type | 文件名 | 说明 |
|---|---|---|---|
| `clash`(默认) | `text/yaml; charset=utf-8` | `astroxy.yaml` | Clash YAML,含 country/tier 分组 |
| `v2ray` | `text/plain; charset=utf-8` | `astroxy.txt` | V2ray base64(逐行 share-link 编码) |
| `plain` | `text/plain; charset=utf-8` | `astroxy-plain.txt` | 逐行 share-link(不 base64) |
| `surge` | `text/plain; charset=utf-8` | `astroxy-surge.conf` | Surge 节配置 |
| `quantumult` | `text/plain; charset=utf-8` | `astroxy-quantumult.conf` | QuantumultX 节配置 |
| `loon` | `text/plain; charset=utf-8` | `astroxy-loon.conf` | Loon 节配置 |

```bash
# Clash 订阅(默认格式)
curl "http://127.0.0.1:8090/api/sub?format=clash&token=<sub_token>"

# V2ray 订阅,只要美国的 fast 节点,取前 20
curl "http://127.0.0.1:8090/api/sub?format=v2ray&country=US&tier=fast&limit=20&sort=latency&token=<sub_token>"

# Plain share-link
curl "http://127.0.0.1:8090/api/sub?format=plain&token=<sub_token>"
```

响应头包含 `subscription-userinfo: upload=N; download=N; total=N; expire=0`(聚合每节点流量)、`profile-update-interval: 1`、`profile-title: base64("Astroxy")`。

### 5.2 订阅元数据

```
GET /api/sub/meta
```

返回六格式订阅 URL、Clash 分组和 country/tier/scheme 统计。管理员可携带会话 Bearer 令牌获取 `subToken`；匿名、操作员和查看者均不回显共享令牌。

```bash
curl http://127.0.0.1:8090/api/sub/meta
```

### 5.3 外部订阅合并

```
GET /api/sub/merge?url=<外链1>&url=<外链2>&format=clash
```

subconverter 风格:拉取外部订阅 + 本地池节点合并后输出。支持 `clash`/`v2ray`/`plain` 三种输出格式。每个 URL 经 SSRF 过滤(拒内网/环回/file:// 等),单源 body 上限 10 MiB,失败 URL 计入 `x-merge-warnings` 响应头但不影响其余源。

```bash
curl "http://127.0.0.1:8090/api/sub/merge?url=https://sub1.example.com/clash&url=https://sub2.example.com/base64&format=clash&token=<sub_token>"
```

---

## 6. WebSocket 事件流

```
WS /api/ws?token=<session-token>
```

WebSocket 端点需认证(浏览器无法设自定义头,用 `?token=` 查询参数)。Origin 校验与 CORS 同源:已配置 CORS 白名单时只回放白名单 origin,空白名单时仍只允许同源与无 Origin 请求。

连接建立后,Astroxy 推送 JSON 格式的事件:

```json
{ "type": "check.progress", "done": 50, "total": 120, "healthy": 40, "unhealthy": 10, "job_id": "abc123" }
{ "type": "check.done", "done": 120, "total": 120, "healthy": 80, "unhealthy": 40, "job_id": "abc123" }
{ "type": "fetch.start", "source": "proxyscrape-http", "job_id": "def456", "total": 3 }
{ "type": "fetch.done", "source": "proxyscrape-http", "count": 150, "job_id": "def456" }
{ "type": "fetch.error", "source": "proxyscrape-http", "job_id": "def456", "err": "context deadline exceeded" }
```

事件类型:

| `type` | 字段 | 说明 |
|---|---|---|
| `check.progress` | done, total, healthy, unhealthy, job_id | 测活进度(实时) |
| `check.done` | done, total, healthy, unhealthy, job_id, err? | 测活结束；err 非空表示失败 |
| `fetch.start` | source, job_id, total | 源抓取开始 |
| `fetch.done` | source, count, job_id, err? | 源抓取完成 |
| `fetch.error` | source, job_id, err | 源抓取失败 |

`log`、`traffic` 和 `node.event` 均有运行时生产者。调度器和入口发布日志与节点事件，主程序定时发布流量。`duration_ms` 为可选扩展字段，当前调度器未提供。

`traffic` 事件的 `upload`、`download` 是累计字节。速度使用 `currentUploadSpeed`、`currentDownloadSpeed`，单位 B/s，口径为最近 5 秒平均值；空闲后显式发送 `0`。

当 eventbus 未配置时,WS 回退到 scheduler 的 legacy channel,推送更扁的 `{type, done, total, healthy, unhealthy, [job_id], [err]}` 结构。

---

## 7. 多语言示例

以下示例使用尚未启用 2FA 的受管账户登录并调用 API；已启用 2FA 时先完成挑战。替换 `BASE_URL`、`PASSWORD`、`API_KEY` 为你的实际值。

### 7.1 curl

```bash
BASE_URL="http://127.0.0.1:8090"
PASSWORD="admin"

# 登录获取 token
TOKEN=$(curl -s -X POST "$BASE_URL/api/auth/login" \
  -H "Content-Type: application/json" \
  -d "{\"username\":\"admin\",\"password\":\"$PASSWORD\",\"remember\":false}" \
  | grep -o '"token":"[^"]*"' | cut -d'"' -f4)

# 用 token 获取节点列表
curl -s "$BASE_URL/api/nodes?page=1&size=10&status=healthy" \
  -H "Authorization: Bearer $TOKEN"

# 用 X-API-Key 获取分发节点
curl -s "$BASE_URL/api/distribute?count=5&format=json" \
  -H "X-API-Key: $API_KEY"
```

### 7.2 Python(requests)

```python
import requests

BASE_URL = "http://127.0.0.1:8090"
PASSWORD = "admin"
API_KEY = "your-api-key"

# --- Session Token 方式 ---
session = requests.Session()

# 登录
resp = session.post(f"{BASE_URL}/api/auth/login", json={"username": "admin", "password": PASSWORD, "remember": True})
token = resp.json()["token"]

# 用 session token 拉取节点
headers = {"Authorization": f"Bearer {token}"}
nodes = session.get(f"{BASE_URL}/api/nodes", params={"status": "healthy", "size": 25}, headers=headers)
print(f"Healthy nodes: {nodes.json()['total']}")

# 触发检查
job = session.post(f"{BASE_URL}/api/check", headers=headers).json()
print(f"Check job: {job['job_id']}")

# --- X-API-Key 方式(分发模式) ---
api_headers = {"X-API-Key": API_KEY}

# 获取 5 个节点。format=json 返回 {"nodes":[...],"total":N}
distributed = requests.get(
    f"{BASE_URL}/api/distribute",
    params={"count": 5, "strategy": "round-robin", "format": "json"},
    headers=api_headers,
)
data = distributed.json()
for node in data["nodes"]:
    print(f"  {node['name']} ({node['protocol']}) {node['host']}:{node['port']}")
print(f"Total available: {data['total']}")

# 刷新指定节点。响应 {"nodes":[...],"refreshed":N}
refresh = requests.post(
    f"{BASE_URL}/api/distribute/refresh",
    json={"ids": ["node-id-1", "node-id-2"]},
    headers=api_headers,
)
print(f"Refreshed: {refresh.json()['refreshed']}")

# 分发统计。响应 {"totalAvailable":N,"byCountry":{...},"byTier":{...},"byProtocol":{...}}
stats = requests.get(f"{BASE_URL}/api/distribute/stats", headers=api_headers)
print(f"Distributed total available: {stats.json().get('totalAvailable', 0)}")
```

### 7.3 Go(net/http)

```go
package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
)

func main() {
	baseURL := "http://127.0.0.1:8090"
	password := "admin"
	apiKey := "your-api-key"

	// 登录获取 session token
	loginBody, _ := json.Marshal(map[string]any{"username": "admin", "password": password, "remember": false})
	resp, err := http.Post(baseURL+"/api/auth/login", "application/json", bytes.NewReader(loginBody))
	if err != nil {
		panic(err)
	}
	defer resp.Body.Close()
	var loginResp struct {
		Token string `json:"token"`
	}
	json.NewDecoder(resp.Body).Decode(&loginResp)
	token := loginResp.Token

	// 用 token 获取节点列表
	req, _ := http.NewRequest("GET", baseURL+"/api/nodes?status=healthy&size=10", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		panic(err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	fmt.Printf("Nodes: %s\n", body)

	// 用 X-API-Key 获取分发节点
	params := url.Values{}
	params.Set("count", "5")
	params.Set("strategy", "round-robin")
	params.Set("format", "json")
	req, _ = http.NewRequest("GET", baseURL+"/api/distribute?"+params.Encode(), nil)
	req.Header.Set("X-API-Key", apiKey)
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		panic(err)
	}
	defer resp.Body.Close()
	body, _ = io.ReadAll(resp.Body)
	fmt.Printf("Distributed: %s\n", body)

	// 刷新节点
	refreshBody, _ := json.Marshal(map[string]any{"ids": []string{"node-id-1"}})
	req, _ = http.NewRequest("POST", baseURL+"/api/distribute/refresh", bytes.NewReader(refreshBody))
	req.Header.Set("X-API-Key", apiKey)
	req.Header.Set("Content-Type", "application/json")
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		panic(err)
	}
	defer resp.Body.Close()
	body, _ = io.ReadAll(resp.Body)
	fmt.Printf("Refresh result: %s\n", body)
}
```

### 7.4 JavaScript(fetch)

```javascript
const BASE_URL = "http://127.0.0.1:8090";
const PASSWORD = "admin";
const API_KEY = "your-api-key";

// --- Session Token 方式 ---
const loginResp = await fetch(`${BASE_URL}/api/auth/login`, {
  method: "POST",
  headers: { "Content-Type": "application/json" },
  body: JSON.stringify({ username: "admin", password: PASSWORD, remember: true }),
});
const { token } = await loginResp.json();

// 用 token 获取节点列表
const nodesResp = await fetch(
  `${BASE_URL}/api/nodes?status=healthy&size=10`,
  { headers: { Authorization: `Bearer ${token}` } }
);
const nodes = await nodesResp.json();
console.log(`Healthy nodes: ${nodes.total}`);

// 触发检查
const checkResp = await fetch(`${BASE_URL}/api/check`, {
  method: "POST",
  headers: { Authorization: `Bearer ${token}` },
});
const check = await checkResp.json();
console.log(`Check job: ${check.job_id}`);

// --- X-API-Key 方式(分发模式) ---
const distResp = await fetch(
  `${BASE_URL}/api/distribute?count=5&strategy=round-robin&format=json`,
  { headers: { "X-API-Key": API_KEY } }
);
const distributed = await distResp.json(); // { nodes: [...], total: N }
distributed.nodes.forEach((node) => {
  console.log(`  ${node.name} (${node.protocol}) ${node.host}:${node.port}`);
});
console.log(`Total available: ${distributed.total}`);

// 刷新节点
const refreshResp = await fetch(`${BASE_URL}/api/distribute/refresh`, {
  method: "POST",
  headers: {
    "X-API-Key": API_KEY,
    "Content-Type": "application/json",
  },
  body: JSON.stringify({ ids: ["node-id-1", "node-id-2"] }),
});
const refresh = await refreshResp.json(); // { nodes: [...], refreshed: N }
console.log(`Refreshed: ${refresh.refreshed}`);

// 分发统计
const statsResp = await fetch(`${BASE_URL}/api/distribute/stats`, {
  headers: { "X-API-Key": API_KEY },
});
const stats = await statsResp.json(); // { totalAvailable, byCountry, byTier, byProtocol }
console.log(`Distributed total available: ${stats.totalAvailable}`);

// --- WebSocket 事件流 ---
const ws = new WebSocket(`${BASE_URL}/api/ws?token=${token}`);
ws.onmessage = (event) => {
  const ev = JSON.parse(event.data);
  if (ev.type === "check.progress") {
    console.log(`Check: ${ev.done}/${ev.total} (healthy: ${ev.healthy})`);
  } else if (ev.type === "check.done") {
    if (ev.err) console.error(`Check failed: ${ev.err}`);
    else console.log(`Check done: ${ev.healthy}/${ev.total}`);
  }
};
ws.onopen = () => console.log("WS connected");
ws.onerror = (err) => console.error("WS error:", err);
```

---

## 8. 错误处理

所有 API 错误响应使用标准 HTTP 状态码 + JSON body:

| 状态码 | 含义 | 说明 |
|---|---|---|
| `400` | Bad Request | 参数错误,如未知 `format`、无效 JSON body |
| `401` | Unauthorized | 缺失或无效的 session token / X-API-Key / sub token |
| `403` | Forbidden | 权限不足(如非 admin 访问 `/api/entry/keys`) |
| `404` | Not Found | 资源不存在(如节点 ID 未找到) |
| `429` | Too Many Requests | 登录限流(返回 `Retry-After` 头) |
| `500` | Internal Server Error | 服务端错误 |
| `503` | Service Unavailable | 依赖未就绪（如写入入口密钥时未注入密钥管理器） |

错误响应 body 格式:

```json
{ "error": "unauthorized" }
```

客户端处理建议:

```python
resp = requests.get(f"{BASE_URL}/api/nodes", headers=headers)
if resp.status_code == 401:
    # token 过期,重新登录
    token = relogin()
    headers = {"Authorization": f"Bearer {token}"}
    resp = requests.get(f"{BASE_URL}/api/nodes", headers=headers)
elif resp.status_code == 429:
    retry_after = int(resp.headers.get("Retry-After", "60"))
    time.sleep(retry_after)
elif resp.status_code >= 400:
    raise Exception(f"API error {resp.status_code}: {resp.json().get('error')}")
```

---

## 9. 速率限制

### 登录限流

`POST /api/auth/login` 按客户端 IP 限流:连续失败后进入锁定窗口,窗口内再尝试直接返回 `429 Too Many Requests` + `Retry-After: <seconds>` 头,防暴力破解。客户端应尊重 `Retry-After` 头,不要在锁定窗口内重试。

### API 限流

`/api/distribute` 系列端点建议客户端控制请求频率,避免短时间内大量并发拉取对节点池造成压力。推荐:

- 获取节点:每分钟不超过 10 次
- 刷新节点:每分钟不超过 5 次
- 分发统计:每分钟不超过 30 次

### 订阅拉取

`/api/sub` 与 `/api/sub/merge` 涉及外部订阅抓取(merge),整体超时 60 秒、单源 body 上限 10 MiB。客户端应设置合理的超时(建议 30-60 秒)并处理 `x-merge-warnings` 响应头。

---

> API 契约的完整定义见 [API_CONTRACT.md](./API_CONTRACT.md)。架构与数据流见 [ARCHITECTURE.md](./ARCHITECTURE.md)。
