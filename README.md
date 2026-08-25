# Astroxy

一个 Go 代理池系统:支持 **代理模式(proxy)** 与 **分发模式(distributor)** 两种运行模式。代理模式下作为完整正向代理转发所有流量;分发模式下仅下发节点供客户端使用。周期性抓取免费代理,经 **三阶段测活**(TCP 可达性 → 多目标连通性探测 → 速度测量)、**出口 IP 地理定位** 与 **离线 IP 质量评分** 后入库,按国家/速度档位分组,生成 **六格式订阅**(Clash / V2ray / Plain / Surge / QuantumultX / Loon),支持外部订阅合并,并内置 Next.js + shadcn 管理 UI(编译进单个 Go 二进制)。

- 后端:`github.com/Stargazing-Studio/Astroxy`(Go 1.26,chi v5,bbolt,quic-go,utls)
- 前端:Next.js 16 App Router + React 19 + shadcn/ui(静态导出后由 Go `//go:embed` 嵌入)

## 协议支持矩阵

| 协议 | 抓取/订阅 | 真协议握手测活 | 入口转发 | 说明 |
|---|:---:|:---:|:---:|---|
| HTTP / HTTPS | ✅ | ✅(`net/http`) | ✅ CONNECT | |
| SOCKS5 | ✅ | ✅(`net/http`) | ✅ | |
| SOCKS4 / SOCKS4a | ✅ | ✅(`proxydial`) | ✅ | `net/http` 不支持,内建握手 |
| Shadowsocks (ss) | ✅ | ✅(AEAD:`go-shadowsocks2`) | ✅ | aes-gcm / chacha20-ietf-poly1305 |
| VMess | ✅ | ✅(AEAD:v2fly v5.4.1) | ❌ | 原生 TCP 走 AEAD 握手并测活;`ws`/`grpc`/`h2`/`http` 传输返回 `ErrUnsupported` 不测活 |
| VLESS | ✅ | ✅(TLS/uTLS 指纹 + reality) | ❌ | 支持 VLESS+reality(X25519+HKDF+AES-GCM 验证);ws/grpc/h2 不测活 |
| Trojan | ✅ | ✅(TLS 1.2+) | ❌ | |
| Hysteria2 (hy2) | ✅ | ✅(QUIC + TLS 1.3 + salamander obfs) | ❌ | HTTP/3 风格 auth 帧 |
| AnyTLS | ✅ | ✅(TLS 1.3 + sha256(password) + 帧复用) | ❌ | |
| TUIC | ✅ | ✅(TUIC v5 / QUIC) | ❌ | 仅抓取/去重/重发,不做入口转发 |

> 入口转发(forward)目前对 HTTP/HTTPS/SOCKS4/SOCKS5/ss 等经 `proxydial` 的协议开放;vmess/vless/trojan/anytls/hy2/tuic 不参与入口流量分发。

## 快速开始 (Windows / PowerShell)

```powershell
.\start.ps1                 # 构建 + 用 configs\config.yaml 运行
```

首次启动默认密码 `admin`(`config.auth.password`)。浏览器打开
`http://127.0.0.1:8090/` 登录。

> ⚠️ **默认口令警告**:`admin` 仅用于首次开箱即用。生产部署**必须**在 `configs/config.yaml` 把 `auth.password` 改成强口令(或换成 bcrypt 哈希,见下),并通过管理 UI 创建 admin 用户、启用 2FA。启动时若检测到仍在用默认口令,日志会打印 `using default password — change it immediately` 警告。

### 运行模式切换

`configs/config.yaml` 顶层 `mode` 字段控制运行模式:

```yaml
mode: proxy        # 代理模式(默认):启动入口监听器,转发所有流量
mode: distributor  # 分发模式:不启动入口监听器,API 下发节点供客户端使用
```

- **代理模式**(`proxy`,默认):入口监听器(HTTP CONNECT + SOCKS5)活跃,客户端流量经策略选节点转发,自动黑名单失败节点。API 可管理代理池、触发检查、刷新源。
- **分发模式**(`distributor`):无入口监听器,实例仅作为节点分发服务。客户端通过 `GET /api/distribute` 获取节点自行使用,`POST /api/distribute/refresh` 刷新指定节点,`GET /api/distribute/stats` 查看分发统计。分发端点支持 X-API-Key 认证(见 `entry.api_keys` 配置)。

> 切换模式需修改 `mode` 字段并重启实例,运行中无法热切换。`GET /api/health` 与 `GET /api/stats` 响应中的 `mode` 字段标识当前模式。详见 [docs/SDK.md](docs/SDK.md)。

```powershell
.\start.ps1 -BuildOnly              # 仅构建,不运行
.\start.ps1 -NoBuild                 # 跑已有的 bin\astroxy.exe
.\start.ps1 -Config my.local.yaml    # 指定其它配置
```

## 快速开始 (macOS / Linux / Git Bash)

```bash
./start.sh                 # 构建 + 用 configs/config.yaml 运行
./start.sh --build-only    # 仅构建
./start.sh --no-build      # 跑已有的 bin/astroxy
```

## 快速开始 (Docker)

多阶段 `Dockerfile` 自带前端构建 + Go 编译 + 精简 Alpine 运行时,二进制用
`//go:embed` 内嵌 SPA,运行镜像无需额外静态资源。

```bash
docker compose up -d --build      # 构建并后台启动
docker compose logs -f astroxy    # 查看日志
docker compose down              # 停止
```

默认暴露端口(见 `docker-compose.yml`,可按需删除不用的映射):

| 端口 | 用途 |
|---|---|
| `8090` | API + 内嵌 SPA(默认密码 `admin`) |
| `8081` | 入口监听 HTTP CONNECT(在 config 中开启) |
| `1080` | 入口监听 SOCKS5(在 config 中开启) |

容器内默认绑定 `0.0.0.0` 以便端口映射可达;`data/` 与 `configs/config.yaml`
通过卷挂载持久化/可编辑,无需重建镜像。健康检查走公开的
`GET /api/health`(30s 一次)。

> 生产部署强烈建议修改 `configs/config.yaml` 中的 `auth.password`,并在
> `docker-compose.yml` 中只发布实际需要的端口。

## 构建流程

`build.ps1` / `build.sh` 三步:

1. **前端** — `cd web && npm ci && npm run build`(Next.js 静态导出到 `web/out/`)。
2. **嵌入** — 把 `web/out/` 镜像到 `internal/web/dist/`,由带 `dist` build tag 的
   `//go:embed all:dist` 编译进二进制。
3. **二进制** — `go build -tags dist -o bin/astroxy ./cmd/astroxy`。

`-SkipWeb` / `--skip-web` 复用已有 `web/out`,仅重跑 Go 构建(后端快速迭代)。

> `go build ./...`(不带 `-tags dist`)仍可编译 — 使用占位 handler —
> 但嵌入 SPA 必须带 `dist` tag 且 `internal/web/dist/` 已填充。

## 配置

`configs/config.yaml` 是默认配置。关键段:

| Section | 用途 |
|---|---|
| `sources` | 上游免费代理/订阅源(listparser / v2base64 / clashyaml) |
| `checker` | `concurrency`、`timeout_s`、`speedtest_url` + `speedtest_fallbacks`、`download_bytes`、`egress_echo_urls` |
| `scheduler` | `fetch_interval_s`、`check_interval_s` |
| `store.path` | bbolt 路径(`data/astroxy.db`) |
| `store.backup_dir` | `POST /api/backup` 与 `/api/restore` 的磁盘副本目录(默认 `data/backups`) |
| `api` | `addr`、`cors_origins`(跨域白名单,空则 `*` + 不带 credentials;非空则只回放这些 origin 且 `AllowCredentials: true`) |
| `auth` | `password`(默认 `admin`)、`sub_token`(非空则 `/api/sub` 需 `?token=` 或 `X-Sub-Token`) |
| `entry` | `http_port` / `socks_port`(均为 0 = 关闭)、`bind_address`、`allow_lan`、多端口范围、`auth_token`(入口 token,空则放行无限制)、`allow_private_targets`、`api_keys`(per-client API key 数组,见下)、`rules`(域名路由规则数组,见下) |
| `geo` | `mmdb_dir`(`data/geo`)、`mmdb_sources`(MaxMind + Loyalsoldier + db-ip 联邦)、`mmdb_refresh_interval`(24h) |
| `ip_quality` | `dir`、`asn_sources` / `vpn_sources` / `tor_sources` / `ip2proxy_sources`、`refresh_interval`(24h) |
| 顶层标量 | `strategy`、`unhealthy_threshold`、`auto_blacklist`、`refresh_on_startup`、`enable_geoip`、`enable_metrics`、`log_level` 等 |

> 顶层 `refresh_on_startup: true` 时,启动先 `fetch` 再 `check`(顺序执行),避免校验仍在拉取中的旧节点。

### 选择存储后端 / Choosing a storage backend

Astroxy 的存储层支持 4 种后端,由 `config.yaml` 的 `store.driver` 选择。默认 `bbolt` 单文件嵌入式,零外部依赖、零迁移;需要更高并发或多实例共享时可选 SQL 后端(SQLite / MySQL / PostgreSQL)。过滤语义在所有后端上一致(`List` 走 `SELECT data → unmarshal → Go 端 matches()`,无 SQL filter pushdown)。

**bbolt(默认)**:

```yaml
store:
  driver: ""        # 或 "bbolt";留空即默认
  path: data/astroxy.db
  backup_dir: data/backups
```

**SQLite(纯 Go,无 CGO)** 示例:

```yaml
store:
  driver: sqlite
  dsn: file:data/astroxy-sqlite.db?_pragma=journal_mode(WAL)
  backup_dir: data/backups
```

其它后端:`store.driver: mysql`(DSN 如 `astroxy:pass@tcp(127.0.0.1:3306)/astroxy?parseTime=true&loc=Local`),`store.driver: postgres`(DSN 如 `postgres://astroxy:pass@127.0.0.1:5432/astroxy?sslmode=disable`),均用 `store.dsn` 给连接串而非 `store.path`。未识别的 `driver` 启动时被拒绝。SQL 后端的备份产出 JSON 快照 `{proxies, sources, users, sessions}`,bbolt 产出原始 bbolt 文件镜像;跨后端还原限制见 [docs/API_CONTRACT.md · §8c](docs/API_CONTRACT.md)。

> 离线 IP 质量数据库(MMDB/asn/vpn/tor/ip2proxy)与存储后端无关,始终为文件形式,切换后端不影响它们。这些文件仍从 `internal/ipquality/`、`internal/geo/`(`mmdb_dir`)等原路径加载——原来是什么文件就什么文件。

## 架构概览

Astroxy 支持两种运行模式(由 `config.mode` 决定):**代理模式**(完整正向代理,入口监听器活跃,转发流量)与**分发模式**(仅节点分发,无入口监听器,客户端通过 `GET /api/distribute` 等端点获取节点)。两种模式共享节点抓取、测活、订阅等核心能力;分发模式跳过入口监听器启动,暴露分发专用 API。

数据流:`source → checker(三阶段测活 + 出口 IP geo + IP 质量评分) → store(bbolt) → api(REST + WS) → sub(六格式订阅 + 订阅合并) / entry(转发 + per-client key + 域名路由)`。分发模式下 `entry` 不启动。

```mermaid
flowchart LR
  SRC[sources 抓取] --> DEDUP[scheduler.dedupByHostPort<br/>按 host:port 去重,保留高优先级 scheme]
  DEDUP --> CHK[checker 三阶段]
  CHK -->|TCP 可达性| P1{可达?}
  P1 -->|否| DEAD[Alive=false]
  P1 -->|是| P2[连通性探测<br/>primary + fallbacks]
  P2 -->|全部失败| DEAD
  P2 -->|首个成功| P3[速度测量<br/>只填 SpeedKBps,不杀节点]
  P3 --> GEO[出口 IP geo<br/>echo 端点 → MMDB 联邦]
  GEO --> Q[IP 质量评分<br/>ASN+VPN+Tor+IP2 离线]
  Q --> STORE[(store bbolt)]
  STORE --> API[api REST + WS]
  STORE --> SUB[/api/sub<br/>clash/v2ray/plain/surge/quantumult/loon<br/>+/api/sub/merge 外部订阅合并]
  STORE --> ENTRY[entry 转发<br/>HTTP CONNECT + SOCKS5<br/>per-client API key + 域名路由]
  ENTRY -->|失败计数| BL[auto-blacklist<br/>超阈值置 blacklisted]
```

详细见 [docs/ARCHITECTURE.md](docs/ARCHITECTURE.md)。API 契约见 [docs/API_CONTRACT.md](docs/API_CONTRACT.md)。API 调用指南与模式说明见 [docs/SDK.md](docs/SDK.md)。

## 认证与 WebSocket

受保护的 `/api/*` 路由接受三种 token 方式:`Authorization: Bearer`、`session` cookie、`?token=` 查询参数(浏览器 WebSocket 无法设头时用)。登录:`POST /api/auth/login`。登录失败按客户端 IP 锁定(返回 `429` + `Retry-After`),防暴力破解。

`/api/sub`、`/api/sub/meta`、`/api/sub/merge`、`/api/metrics` 是**公开路由**(Clash 客户端与 Prometheus 抓取器无会话);当 `auth.sub_token` 非空时,`/api/sub` 与 `/api/sub/merge` 需 `?token=<sub_token>` 或 `X-Sub-Token` 头匹配。

CORS 由 `api.cors_origins` 控制:非空白名单(默认 `127.0.0.1:8090` / `localhost:8090`)只回放这些 origin 并 `AllowCredentials: true`;空则退化为 `*` + `AllowCredentials: false`(可跨源但不带 cookie,杜绝 `*` + credentials 的 CSRF 风险)。WS Origin 检查与 CORS 同源(空表降级时跳过 Origin 校验)。

### 口令哈希(bcrypt)

`auth.password` 支持 bcrypt 哈希:若值以 `$2` 开头(`$2a$` / `$2b$` / `$2y$` 等 bcrypt 前缀),后端用 `bcrypt.CompareHashAndPassword` 校验;否则维持原有明文常量时间比较(向后兼容,不破坏现有部署)。运维可把 `config.yaml` 的 `password` 手动替换为 bcrypt 哈希避免明文落盘——settings 页不会回写哈希,保持现有流程不变。RBAC 用户的口令一律 bcrypt 存储(见下)。

### RBAC 用户与角色

除 legacy bootstrap 口令外,Astroxy 支持 RBAC 多用户(`/api/users`,仅 admin)。三角色严格包含链 **admin ⊇ operator ⊇ viewer**:

- **admin** — 全权,含用户管理、备份/还原、配置导入/导出。
- **operator** — 节点/源/分发/配置读写 + 诊断/抓取/排空,但**不能**管理用户、备份/还原、配置导入/导出。
- **viewer** — 全只读;所有 POST/PUT/DELETE 一律 403。

启动时若 `users` bucket 为空且 `auth.password` 非空,自动 seed 一个 `admin` 用户(口令取自 `auth.password`,明文转 bcrypt),保证现有部署零迁移。登录带 `username` 走 RBAC 路径(账户级 bcrypt 校验、禁用账户拒绝、2FA),不带 `username` 回退到 legacy bootstrap 口令路径。

### 2FA / TOTP

任意用户(含 admin 自己)可在用户管理页启用两步验证:

1. **阶段 1** — `POST /api/users/{id}/enable-2fa`(body 无 `code`)→ 返回 `{ secret, otpauth_uri }`。前端渲染二维码(`otpauth://totp/Astroxy:<username>?secret=...&issuer=Astroxy`)导入验证器(Apple/Google Authenticator 等)。此时 2FA **尚未**启用,登录仍不要求验证码。
2. **阶段 2** — 再次 `POST /api/users/{id}/enable-2fa` body `{ code: "123456" }`,后端用已存 secret 校验 6 位 TOTP → 成功即置 `totpEnabled=true` 并铸造 **8 个一次性备份码**(明文仅此一次返回,`bcrypt` 哈希存储),响应 `{ ok: true, backup_codes: [...] }`。**务必当场保存备份码**——之后无法再读。

启用后,登录两步走:`POST /api/auth/login` 返回 `{ requires_2fa: true, challenge_token }` → 客户端 `POST /api/auth/login/2fa { challenge_token, code }`,`code` 接受当前 TOTP **或**任一未消费备份码(备份码匹配即消费、不可重用)。失锁验证器时 admin 可 `POST /api/users/{id}/disable-2fa` 清空后重新 enrollment。

### 备份与还原

- `POST /api/backup`(admin)流式下载全库快照 `astroxy-<ts>.db`,同时 tee 一份到 `store.backup_dir`(默认 `data/backups`,best-effort)。
- `POST /api/restore`(admin)上传快照还原全库;上传上限 256 MiB,还原前自动写一份 `pre-restore-<ts>.db` 安全副本到 `backup_dir`。**还原始终需重启**——store 已重建,但 scheduler/entry 等内存态需重启才观察到还原后数据,UI 会提示 `reloadRequired`。

## 功能亮点

- **三阶段测活** — TCP 可达性闸门 → 多目标连通性探测(primary + fallbacks,首个成功即活)→ 速度测量(只填 `SpeedKBps`,不杀节点)。
- **双运行模式** — `mode: proxy`(默认)作为完整正向代理,入口监听器转发流量并自动黑名单失败节点;`mode: distributor` 跳过入口监听器,仅通过 `GET /api/distribute`、`POST /api/distribute/refresh`、`GET /api/distribute/stats` 下发节点供客户端使用。分发端点支持 X-API-Key 认证,无需 session 登录。
- **出口 IP 地理定位 + 离线 IP 质量评分** — 国家从代理出口 IP 取,不依赖在线 API;质量分(0-100 + 类型)由 ASN MMDB + VPN CIDR + Tor + IP2 离线评分。
- **VMess AEAD 真测活** — `proxydial/vmess.go` 按 v2fly v5.4.1 实现 AEAD 头(authID 16B + sealed length 18B + connectionNonce 8B + sealed payload)+ AES-128-GCM/ChaCha20-Poly1305/none + chunk-stream body。原生 TCP 的 vmess 节点现在真正测活;`ws`/`grpc`/`h2`/`http` 传输仍返回 `ErrUnsupported` 不误判。
- **六格式订阅** — Clash YAML / V2ray base64 / Plain share-link / Surge `/api/sub?format=surge`(astroxy-surge.conf)/ QuantumultX `?format=quantumult`(astroxy-quantumult.conf)/ Loon `?format=loon`(astroxy-loon.conf);`/api/sub/meta` 返回全部六个 URL。
- **订阅合并** — `GET /api/sub/merge?url=<外链1>&url=<外链2>&format=clash|v2ray|plain` 拉取外部订阅 + 本地池节点合并后输出。SSRF 过滤拒内网/环回/file://;单源 body 上限 10 MiB;失败 URL 计入 `x-merge-warnings` 响应头。
- **per-client API key** — `entry.api_keys: [{name, key}]` 多客户端各自可吊销;HTTP `Proxy-Authorization` 与 SOCKS5 用户名/密码匹配任一 key(常量时间比较);管理端 `GET/POST/DELETE /api/entry/keys`(admin)热加载,无需重启 listener。
- **域名路由规则** — `entry.rules: [{match, action, target}]`,action=`proxy`(可 pin 到 target 节点)/ `direct`(直连,仍走 SSRF 过滤)/ `reject`(拒绝);支持精确、`*.suffix`(严格子域,不含 apex)、`*`(任一域名)通配;IP 字面量永远不匹配(走默认 proxy);首条匹配胜出。
- **节点名可读性修复(M3)** — v2base64 解析器从 URI `#fragment` 与 vmess JSON 的 `ps` 字段提取节点名,不再把整条 URI 当 name;无 fragment 时回退 `scheme-host:port`。
- **RBAC + 2FA** — 多用户三角色(admin/operator/viewer,严格包含链),TOTP 两步登录(RFC 6238,vendored stdlib 实现零新依赖),8 个一次性备份码;启动自动 seed admin(口令取自 `auth.password`),现有部署零迁移。
- **备份/还原 + 配置导入导出 + CSV 导出** — `POST /api/backup`/`/api/restore`(admin)全库快照/还原(`backup_dir` 磁盘安全副本);`GET /api/config/export[?include_secrets=true]`/`POST /api/config/import`(admin,默认脱敏口令与密钥);`GET /api/nodes/export?format=csv`(带筛选的 UTF-8 BOM CSV 导出)。
- **安全加固** — 默认密码警告 + 短密码/短 key 警告、登录限流(429 + Retry-After)、CORS 白名单、WS Origin 校验、入口 SSRF 过滤(`entry.IsBlockedURL` 拒 loopback/RFC1918/CGNAT/link-local/cloud-metadata/ULA/multicast/reserved 与非 http(s) scheme)、入口 `auth_token`、API-Key 仅 `/api/distribute*` 范围限制(防分发 key 横向提权)。
- **Docker + Prometheus** — 多阶段 Dockerfile 自带前端构建 + Go 编译 + 精简 Alpine 运行时,`docker compose up -d --build` 即用;`GET /api/metrics`(公开)输出 Prometheus 0.0.4 text exposition(节点/流量/转发/源/耗时指标族)。

## 测试

```powershell
go test ./...            # 后端
cd web; npx vitest run   # 前端
cd web; npm run build    # 静态导出必须通过
```

有 `make` 的环境亦可用 `make test` / `make web` / `make run`。

## Prometheus 指标

`GET /api/metrics` 是**公开路由**(无 auth,等价于 `/api/health`),输出
Prometheus 0.0.4 text exposition,无需引入任何第三方 client 库(纯 stdlib
手写)。指标族:

| 指标 | 类型 | 说明 |
|---|---|---|
| `astroxy_up` | gauge | 进程存活(1=运行中) |
| `astroxy_nodes_total` | gauge | 按状态标签(healthy/unavailable/blacklisted/disabled/pending)的节点数 |
| `astroxy_nodes_alive` | gauge | 健康(存活)节点数 |
| `astroxy_traffic_bytes_total` | counter | 累计代理流量字节,按 direction(upload/download)标签 |
| `astroxy_check_duration_seconds` | gauge | 最近一次 check 运行的耗时(秒) |
| `astroxy_check_alive_ratio` | gauge | 最近一次 check 的存活比率(0..1) |
| `astroxy_fetch_duration_seconds` | gauge | 按 source 标签的最近抓取耗时(秒) |
| `astroxy_forward_requests_total` | counter | 转发请求计数,按 outcome(success/failure)标签 |
| `astroxy_active_connections` | gauge | 当前入口活动连接数 |
| `astroxy_sources_total` | gauge | 按状态(enabled/disabled/ok/error)的源数 |

`scheduler` 在每次 check/fetch 完成后写入耗时与存活比率;`entry` 的转发结果
通过 `metrics` 的 `Record*` 方法汇聚。抓取示例:

```bash
curl http://127.0.0.1:8090/api/metrics
```

