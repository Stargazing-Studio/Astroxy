# Astroxy

一个 Go 代理池系统:支持 **代理模式(proxy)** 与 **分发模式(distributor)** 两种运行模式。代理模式下作为完整正向代理转发所有流量;分发模式下仅下发节点供客户端使用。周期性抓取免费代理,经 **三阶段测活**(按协议预检 → 多目标 HTTPS 连通性探测 → 可选速度测量)、**出口 IP 地理定位** 与 **离线 IP 质量评分** 后入库,按国家/速度档位分组,生成 **八格式订阅**（Clash / Mihomo / sing-box / V2ray / Plain / Surge / QuantumultX / Loon）,支持外部订阅合并,并内置 Next.js + shadcn 管理 UI(编译进单个 Go 二进制)。

- 后端:`github.com/Stargazing-Studio/Astroxy`(Go 1.26,chi v5,bbolt,quic-go,utls)
- 前端:Next.js 16 App Router + React 19 + shadcn/ui(静态导出后由 Go `//go:embed` 嵌入)

[![CI](https://github.com/Stargazing-Studio/Astroxy/actions/workflows/ci.yml/badge.svg)](https://github.com/Stargazing-Studio/Astroxy/actions/workflows/ci.yml)

工作台新增动态组、自由文本导入、客户配额、会话换出口、目标反馈、活跃连接和 CLI，使用方法见 [工作台与客户接入](docs/WORKBENCH_USAGE.md)。

## 协议支持矩阵

下表是默认原生引擎的能力。管理员可在网页配置独立 sing-box 1.14.4 核心，扩展协议及 WS/gRPC/H2 传输的检测与 TCP 转发；实际可用能力在节点详情显示。安装、资源限制和许可证见 [可选出站引擎](docs/OUTBOUND_ENGINE.md)。

| 协议 | 抓取/订阅 | 真协议握手测活 | 入口转发 | 说明 |
|---|:---:|:---:|:---:|---|
| HTTP / HTTPS | ✅ | ✅（共享 CONNECT 拨号） | ✅ CONNECT | HTTPS 上游先校验 TLS |
| SOCKS5 | ✅ | ✅（共享 SOCKS5 握手） | ✅ | |
| SOCKS4 / SOCKS4a | ✅ | ✅(`proxydial`) | ✅ | `net/http` 不支持,内建握手 |
| Shadowsocks (ss) | ✅ | ✅(AEAD:`go-shadowsocks2`) | ✅ | aes-gcm / chacha20-ietf-poly1305 |
| VMess | ✅ | ✅(AEAD:v2fly v5.4.1) | ✅(`proxydial`) | 原生 TCP 走 AEAD 握手并测活;`ws`/`grpc`/`h2`/`http` 传输返回 `ErrUnsupported` 不测活 |
| VLESS | ✅ | ✅(TLS/uTLS 指纹 + reality) | ❌ | 支持 VLESS+reality(X25519+HKDF+AES-GCM 验证);ws/grpc/h2 不测活 |
| Trojan | ✅ | ✅(TLS 1.2+) | ✅(`proxydial`) | |
| Hysteria2 (hy2) | ✅ | ✅(QUIC + TLS 1.3 + salamander obfs) | ❌ | HTTP/3 风格 auth 帧 |
| AnyTLS | ✅ | ✅(TLS 1.3 + sha256(password) + 帧复用) | ❌ | |
| TUIC | ✅ | ✅(TUIC v5 / QUIC) | ❌ | 仅抓取/去重/重发,不做入口转发 |

入口候选由 `proxydial.Forwardable` 判定。HTTP、HTTPS、SOCKS4 和 SOCKS5 可转发；SS、VMess 和 Trojan 还需通过传输能力检查。VMess/Trojan 的 WS、gRPC、H2 等传输，以及 SS 插件、VLESS flow，当前不在本地测活能力内。VLESS、HY2、AnyTLS 和 TUIC 仍可导出给外部客户端。

测活与入口共用 `proxydial.DialContext` / `DialWith`。本地回归测试覆盖握手、超时和数据转发；自实现协议与真实外部服务端的互操作仍需部署环境验证。

## 快速开始 (Windows / PowerShell)

```powershell
.\start.ps1                 # 构建 + 用 configs\config.yaml 运行
```

首次启动默认密码 `admin`(`config.auth.password`)。浏览器打开
`http://127.0.0.1:8090/` 登录。

直接运行下载的二进制也会自动创建缺失的 `configs/config.yaml` 和父目录，路径相对于当前工作目录。`-config` 可指定其他路径；已有配置保持原样，语法错误会报错，不会被默认值覆盖。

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

## CI / 发布

GitHub Actions(`.github/workflows/`):

| Workflow | 触发 | 内容 |
|---|---|---|
| `ci.yml` | push `main` / 所有 PR | 三个并行 job:`go`(`go build ./...` + `go vet ./...` + `go test ./... -count=1`)、`race`(`go test -race` 覆盖 `auth`/`checker`/`scheduler`/`entry`/`api`)、`frontend`(`npx tsc --noEmit` + `npx vitest run`) |
| `release.yml` | tag `v*` / 手动 | 构建前端 → 交叉编译 linux(amd64/arm64)、windows(amd64)、darwin(amd64/arm64),产出 `astroxy_<version>_<goos>_<goarch>[.exe]` + `checksums.txt`,并用 `-ldflags -X main.version=<tag>` 写入版本号;随后创建 GitHub Release |
| `docker.yml` | tag `v*` / push `main` | 构建仓库 `Dockerfile`,推送 `ghcr.io/<owner>/<repo>`(tag 名 + `latest`;main 分支为 `edge`) |

`race` job 是 `-race` 唯一的执行环境:开发机(Windows)没有 C 编译器,
本地 `go test -race` 无法链接,所以它在 CI 中**不允许**被设为 `continue-on-error`。

`next/font/google` 在 **构建期**下载 Inter / JetBrains Mono,因此 CI 的前端构建
需要到 `fonts.googleapis.com` 的网络出口。

## 多机器、多地区拨测

管理页面的“多地区拨测”可以比较同一个代理从国内、海外和不同运营商网络能否使用。添加探测机后下载独立配置，在目标机器运行 `astroxy probe -config probe.yaml`。中心端展示各探测点的可用性、延迟、来源 IP 和检查进度，并可导出某个探测点当前可用的代理。远程结果独立保存，不覆盖中心端本地健康状态。

部署、权限和结果有效期见 [多地区拨测指南](docs/REGIONAL_PROBES.md)。需要在对应网络实际部署探测端，地区标签描述该机器及网络。

## 配置

`configs/config.yaml` 是运行配置，首次启动时自动生成。默认模板在 [internal/config/templates/config.yaml](internal/config/templates/config.yaml)，Docker 模板在同目录的 `config.docker.yaml`。关键段：

| Section | 用途 |
|---|---|
| `sources` | 上游免费代理/订阅源(listparser / v2base64 / clashyaml) |
| `checker` | `concurrency`、`timeout_s`、`speedtest_url` + `speedtest_fallbacks`、`download_bytes`、`egress_echo_urls` |
| `scheduler` | `fetch_interval_s`、`check_interval_s` |
| `store.path` | bbolt 路径(`data/astroxy.db`) |
| `store.backup_dir` | `POST /api/backup` 与 `/api/restore` 的磁盘副本目录(默认 `data/backups`) |
| `api` | `addr`、`cors_origins`(跨域白名单,空则 `*` + 不带 credentials;非空则只回放这些 origin 且 `AllowCredentials: true`) |
| `auth` | `password`(默认 `admin`)、`sub_token`(**必须非空**,否则 `/api/sub`、`/api/sub/merge` 返回 401;设置后请求需 `?token=` 或 `X-Sub-Token`;可在设置页「订阅令牌」处查看/生成,保存后即时生效) |
| `entry` | `http_port` / `socks_port`（0 关闭对应入口）、`bind_address`、`allow_lan`、混合协议端口范围（`enable_multi_port` / `port_range_*`）、`auth_token`(入口 token,与 `api_keys` 同时为空才免认证)、`allow_private_targets`、`api_keys`(per-client API key 数组,见下)、`rules`(域名路由规则数组,见下) |
| `geo` | `mmdb_dir`(`data/geo`)、`mmdb_sources`(MaxMind + Loyalsoldier + db-ip 联邦)、`mmdb_refresh_interval`(24h) |
| `ip_quality` | `dir`、`asn_sources` / `vpn_sources` / `tor_sources` / `ip2proxy_sources`、`refresh_interval`(24h) |
| 顶层标量 | `strategy`、`unhealthy_threshold`、`auto_blacklist`、`refresh_on_startup`、`log_level` 等;`auto_refresh` / `refresh_interval_h` / `enable_geoip` / `enable_metrics` 已接入运行时;`preferred_regions` 热应用于入口选节点；`geoip_database` 在重启后选择 GeoIP 查询来源 |

> `refresh_on_startup: true` 时，启动先复测已有的可检查节点，忽略它们的旧检查期限；随后刷新来源，再检查新增或到期节点。关闭此选项会保留等待定时任务的行为。页面顶部显示完成数、总数、可用数和不可用数；刷新页面或切换页面后仍可查看进度。

IP 质量评分使用实际出口 IP。出口查询的各个备用接口独立计时；质量数据库加载后，会自动补评已存活且启用的节点。节点表会区分“未取得出口 IP”“质量库未就绪”和“数据库未覆盖”。IP2Proxy 来源支持原始 PX BIN 或包含单个 BIN 的 ZIP；普通 IP2Location 地理库不能用于代理质量评分。分类与分数是离线数据库的判断，不是网站风控通过率。

`entry.enable_multi_port: true` 启用额外的端口范围。例如 `port_range_start: 10000`、`port_range_end: 10002` 会建立 3 个入口，每个都支持 HTTP CONNECT 和 SOCKS5。端口范围包含两端，可只开一个端口，且不能包含独立的 HTTP 或 SOCKS5 端口。所有入口共用认证、健康池、地区偏好、路由和账号粘性策略；端口不固定绑定节点。

多端口保存后需重启。设置页显示实际监听范围，`GET /api/health` 的 `listener.mixed_ports` 返回已绑定端口。任一端口绑定失败时，入口服务关闭本次已绑定的全部端口；管理 API 保持可用，可修改配置后重启。分发模式不建立入口。Docker 部署还需发布对应端口，例如 `127.0.0.1:10000-10002:10000-10002`。

升级后，已有的 `enable_multi_port: true` 配置会开始建立监听。需要保持原有单端口行为时，将其设为 `false`；禁用时保留范围值。

> **已接入运行时**：`auto_refresh` 可动态开关；`refresh_interval_h` 是没有独立周期的来源所用的全局默认值，设为 `0` 时使用 `scheduler.fetch_interval_s`。来源可用 `refresh_interval: 1h` 单独指定周期，页面也可选择“跟随全局设置”。关闭自动刷新后，手动刷新和 `refresh_on_startup` 仍可执行。`enable_geoip` 的任一方向切换都需重启；`enable_metrics=false` 时不构造指标收集器，也不注册公开 `/api/metrics`。`health_check_timeout` 保存后即时生效。

`preferred_regions` 默认 `Any`。设置页可选择亚太、欧洲、北美、大洋洲或其他地区，保存后对新代理连接生效。指定地区没有健康候选时回退到其他健康节点；显式指定节点的路由规则优先。订阅和分发仍使用各自的筛选参数。

`geoip_database` 可选 `maxmind`、`ipinfo` 和 `ip2location`，设置页保存后需重启。`maxmind` 保留配置中的多源 MMDB、本地文件和在线备用服务；另两项分别使用 IPinfo 和 IP2Location.io 的免密钥在线查询，不下载 MMDB。在线查询受服务商限额约束，大型代理池建议使用本地数据库。

来源列表仅在首次初始化时从配置导入。之后通过来源页管理；删除全部来源、恢复空列表或重启，都不会重新导入配置种子。IP 质量库的 `asn_sources`、`vpn_sources` 和 `tor_sources` 显式设为 `[]` 时，禁用相应下载；省略字段时使用默认源。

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
  SRC[sources 抓取] --> DEDUP[scheduler.dedupByHostPort<br/>按协议、端点、凭据和传输去重]
  DEDUP --> CHK[checker 三阶段]
  CHK -->|TCP 协议预检| P1{可达?}
  CHK -->|HY2 / TUIC 跳过 TCP| P2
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
  ENTRY -->|失败计数| BL[auto-blacklist<br/>拨号失败超阈值隔离 5 分钟]
```

详细见 [docs/ARCHITECTURE.md](docs/ARCHITECTURE.md)。API 契约见 [docs/API_CONTRACT.md](docs/API_CONTRACT.md)。API 调用指南与模式说明见 [docs/SDK.md](docs/SDK.md)。

## 可用性与节点恢复

节点按完整连接配置去重。同一端口的 HTTP、SOCKS 和不同凭据分别保留，协议优先级不再决定节点去留。

定时检查优先处理已存活节点。全池扫描期间，存活节点仍按检查周期复查；扫描和复查共用 `checker.concurrency` 上限。失败节点指数退避，最长 1 小时后再查。手动检查可跳过退避，但保留禁用、人工黑名单、隔离冷却和协议能力限制。

入口拨号连续失败达到阈值时，节点自动隔离 5 分钟。冷却后探测成功才恢复，并重置连续失败计数。人工黑名单需显式启用。已经建立的隧道发生业务错误时，不重放数据，也不据此隔离节点。

健康结果默认有效 15 分钟；检查周期超过 7.5 分钟时，有效期为检查周期的两倍。到期结果退出入口和默认订阅、分发候选池。源节点 TTL 独立控制记录保留时间，重新抓取不会延长健康结果。默认 HTTPS 204 目标不下载数据，`SpeedKBps=0` 表示未测速。

修复依据与验证范围见 [可用性修复记录](docs/AVAILABILITY_FIXES.md)、[性能复查](docs/PERFORMANCE_REVIEW_2026-11-08.md) 和 [前后端功能契约复查](docs/FRONTEND_BACKEND_REVIEW_2026-11-09.md)。

## 认证与 WebSocket

受保护的 `/api/*` 路由接受三种 token 方式:`Authorization: Bearer`、`session` cookie、`?token=` 查询参数(浏览器 WebSocket 无法设头时用)。登录:`POST /api/auth/login`。登录失败按客户端 IP 锁定(返回 `429` + `Retry-After`),防暴力破解。

`/api/sub`、`/api/sub/meta`、`/api/sub/merge`、`/api/metrics` 是**公开路由**(Clash 客户端与 Prometheus 抓取器无会话)。订阅端点 fail-closed:`auth.sub_token` 必须非空,且 `/api/sub` 与 `/api/sub/merge` 需 `?token=<sub_token>` 或 `X-Sub-Token` 头匹配,否则 401;`sub_token` 未配置时一律 401,须显式设置并把内嵌 token 的订阅 URL 分发给客户端。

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

## 后续演进功能

本批工作包括出站地址保护、响应断言、场景探针、来源贡献统计、Webhook、网页请求调试、PAC、独立监听策略、动态认证路由与建连竞速。完整实施状态和验证边界见 [演进计划](docs/EVOLUTION_PLAN_2026-11-20.md)。

- [中转链](docs/RELAY_CHAINS.md)：网页选择最多两个中转，检测和转发走同一路径，支持 sing-box/Mihomo 输出。
- [探测机授权范围](docs/PROBE_SCOPE.md)：按来源或指定节点下发任务，范围变化取消在途批次。
- [存储查询与部署边界](docs/STORAGE_QUERIES.md)：默认分页和 SQLite 静态筛选索引；部署模型为单中心、多探测机。

## 功能亮点

- **三阶段测活** — TCP 可达性闸门 → 多目标连通性探测(primary + fallbacks,首个成功即活)→ 速度测量(只填 `SpeedKBps`,不杀节点)。
- **双运行模式** — `mode: proxy`(默认)作为完整正向代理,入口监听器转发流量并自动黑名单失败节点;`mode: distributor` 跳过入口监听器,仅通过 `GET /api/distribute`、`POST /api/distribute/refresh`、`GET /api/distribute/stats` 下发节点供客户端使用。分发端点支持 X-API-Key 认证,无需 session 登录。
- **出口 IP 地理定位 + 离线 IP 质量评分** — 国家从代理出口 IP 取,不依赖在线 API;质量分(0-100 + 类型)由 ASN MMDB + VPN CIDR + Tor + IP2 离线评分。
- **VMess AEAD 真测活** — `proxydial/vmess.go` 按 v2fly v5.4.1 实现 AEAD 头(authID 16B + sealed length 18B + connectionNonce 8B + sealed payload)+ AES-128-GCM/ChaCha20-Poly1305/none + chunk-stream body。原生 TCP 的 vmess 节点现在真正测活;`ws`/`grpc`/`h2`/`http` 传输仍返回 `ErrUnsupported` 不误判。
- **八格式订阅** — 新增 sing-box JSON 与 Mihomo YAML，支持受限基础模板、探测点视角与出口 IP 去重，详见 [客户端配置](docs/CLIENT_CONFIGS.md)。兼容  Clash YAML / V2ray base64 / Plain share-link / Surge `/api/sub?format=surge`(astroxy-surge.conf)/ QuantumultX `?format=quantumult`(astroxy-quantumult.conf)/ Loon `?format=loon`(astroxy-loon.conf);`/api/sub/meta` 返回客户端订阅 URL。
- **订阅合并** — `GET /api/sub/merge?url=<外链1>&url=<外链2>&format=clash|v2ray|plain` 拉取外部订阅 + 本地池节点合并后输出。SSRF 过滤拒内网/环回/file://;单源 body 上限 10 MiB;失败 URL 计入 `x-merge-warnings` 响应头。
- **per-client API key** — `entry.api_keys: [{name, key}]` 多客户端各自可吊销;HTTP Basic 的密码与 SOCKS5 密码匹配任一 key(常量时间比较);管理端 `GET/POST/DELETE /api/entry/keys`(admin)热加载,无需重启 listener。
- **域名路由规则** — `entry.rules: [{match, action, target}]`,action=`proxy`(可 pin 到 target 节点)/ `direct`(直连,仍走 SSRF 过滤)/ `reject`(拒绝);支持精确、`*.suffix`(严格子域,不含 apex)、`*`(任一域名)通配;IP 字面量永远不匹配(走默认 proxy);首条匹配胜出。
- **节点名可读性修复(M3)** — v2base64 解析器从 URI `#fragment` 与 vmess JSON 的 `ps` 字段提取节点名,不再把整条 URI 当 name;无 fragment 时回退 `scheme-host:port`。
- **RBAC + 2FA** — 多用户三角色(admin/operator/viewer,严格包含链),TOTP 两步登录(RFC 6238,vendored stdlib 实现零新依赖),8 个一次性备份码;启动自动 seed admin(口令取自 `auth.password`),现有部署零迁移。
- **备份/还原 + 配置导入导出 + CSV 导出** — `POST /api/backup`/`/api/restore`(admin)全库快照/还原(`backup_dir` 磁盘安全副本);`GET /api/config/export[?include_secrets=true]`/`POST /api/config/import`(admin,默认脱敏口令与密钥);`GET /api/nodes/export?format=csv`（带筛选的 UTF-8 BOM CSV）或 `format=plain`（全部存储节点的分享链接，无需订阅令牌）。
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

