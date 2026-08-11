# Astroxy

一个 Go 代理池系统:周期性抓取免费代理,经 **三阶段测活**(TCP 可达性 → 多目标连通性探测 → 速度测量)、**出口 IP 地理定位** 与 **离线 IP 质量评分** 后入库,按国家/速度档位分组,生成 Clash / V2ray / Plain 三格式订阅,并内置 Next.js + shadcn 管理 UI(编译进单个 Go 二进制)。

- 后端:`github.com/Stargazing-Studio/Astroxy`(Go 1.26,chi v5,bbolt,quic-go,utls)
- 前端:Next.js 16 App Router + React 19 + shadcn/ui(静态导出后由 Go `//go:embed` 嵌入)

## 协议支持矩阵

| 协议 | 抓取/订阅 | 真协议握手测活 | 入口转发 | 说明 |
|---|:---:|:---:|:---:|---|
| HTTP / HTTPS | ✅ | ✅(`net/http`) | ✅ CONNECT | |
| SOCKS5 | ✅ | ✅(`net/http`) | ✅ | |
| SOCKS4 / SOCKS4a | ✅ | ✅(`proxydial`) | ✅ | `net/http` 不支持,内建握手 |
| Shadowsocks (ss) | ✅ | ✅(AEAD:`go-shadowsocks2`) | ✅ | aes-gcm / chacha20-ietf-poly1305 |
| VMess | ✅ | ❌(返回 `ErrUnsupported`) | ❌ | 旧 AES-128-CFB 不可靠,仅抓取/订阅往返,不做测活 |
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
`http://127.0.0.1:8080/` 登录。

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
| `api.addr` | HTTP 监听(`127.0.0.1:8080`) |
| `auth` | `password`(默认 `admin`)、`sub_token`(非空则 `/api/sub` 需 `?token=` 或 `X-Sub-Token`) |
| `entry` | `http_port` / `socks_port`(均为 0 = 关闭)、`bind_address`、`allow_lan`、多端口范围 |
| `geo` | `mmdb_dir`(`data/geo`)、`mmdb_sources`(MaxMind + Loyalsoldier + db-ip 联邦)、`mmdb_refresh_interval`(24h) |
| `ip_quality` | `dir`、`asn_sources` / `vpn_sources` / `tor_sources` / `ip2proxy_sources`、`refresh_interval`(24h) |
| 顶层标量 | `strategy`、`unhealthy_threshold`、`auto_blacklist`、`refresh_on_startup`、`enable_geoip`、`enable_metrics`、`log_level` 等 |

> 顶层 `refresh_on_startup: true` 时,启动先 `fetch` 再 `check`(顺序执行),避免校验仍在拉取中的旧节点。

## 架构概览

数据流:`source → checker(三阶段测活 + 出口 IP geo + IP 质量评分) → store(bbolt) → api(REST + WS) → sub(三格式订阅) / entry(转发)`。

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
  STORE --> SUB[/api/sub<br/>clash/v2ray/plain]
  STORE --> ENTRY[entry 转发<br/>HTTP CONNECT + SOCKS5]
  ENTRY -->|失败计数| BL[auto-blacklist<br/>超阈值置 blacklisted]
```

详细见 [docs/ARCHITECTURE.md](docs/ARCHITECTURE.md)。API 契约见 [docs/API_CONTRACT.md](docs/API_CONTRACT.md)。

## 认证与 WebSocket

受保护的 `/api/*` 路由接受三种 token 方式:`Authorization: Bearer`、`session` cookie、`?token=` 查询参数(浏览器 WebSocket 无法设头时用)。登录:`POST /api/auth/login`。

`/api/sub` 与 `/api/sub/meta` 是**公开路由**(Clash 客户端无会话);当 `auth.sub_token` 非空时,`/api/sub` 需 `?token=<sub_token>` 或 `X-Sub-Token` 头匹配。

## 测试

```powershell
go test ./...            # 后端
cd web; npx vitest run   # 前端
cd web; npm run build    # 静态导出必须通过
```

有 `make` 的环境亦可用 `make test` / `make web` / `make run`。
