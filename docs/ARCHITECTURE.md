# Astroxy — 架构蓝图

本文描述 Astroxy(`github.com/Stargazing-Studio/Astroxy`,Go 1.26)的包依赖、数据流与核心子系统行为。API 字段契约见 [API_CONTRACT.md](API_CONTRACT.md)。

## 1. 目标

一个 Go 后端的代理池软件:

- **抓取**:定时从公开免费代理源(HTTP/SOCKS 列表、Clash YAML、V2ray base64 订阅)抓取。
- **测活(三阶段)**:TCP 可达性 → 多目标连通性探测(primary + fallbacks)→ 速度测量;probe 与 measure 分离,测速失败不杀节点。
- **出口 IP 定位**:国家从代理**出口 IP**(echo 端点回显)识别,不是节点 host IP;离线 MMDB 联邦(MaxMind + Loyalsoldier + db-ip)。
- **IP 质量检测**:离线评分(ASN MMDB + VPN CIDR + Tor exit + IP2Location PX11 BIN),0–100 分 + 类型,仅对存活节点测活后评分。
- **去重**:按 `host:port` 去重(非 `host:port:scheme`),保留最高优先级 scheme;清理跨协议孤儿。
- **分组**:按国家与速度档位分组。
- **订阅生成**:六格式(Clash YAML / V2ray base64 / Plain share-link / Surge / QuantumultX / Loon),支持 limit/sort/country/tier/group 过滤 + token gate;另有 `/api/sub/merge` 外部订阅合并端点(subconverter 风格)。
- **入口转发**:HTTP CONNECT + SOCKS5 监听,策略选节点,计流量/成败,超阈值自动黑名单;支持 per-client API key 鉴权 + 域名路由规则(proxy/direct/reject)。
- **前端控制台**:Next.js + shadcn/ui,深色/亮色主题,编译进单个 Go 二进制。

## 2. 技术栈

| 层 | 选型 | 理由 |
|---|---|---|
| 后端 | Go 1.26 | |
| HTTP 路由 | `net/http` + `chi` v5 | 轻量、惯用 |
| 存储 | bbolt(默认)/SQLite/MySQL/PostgreSQL | 可切换后端,默认 bbolt 单文件嵌入式,无外部依赖;可选 SQL 后端 |
| 调度 | 内建 `time.Ticker` + 手动触发 | 简单 |
| 配置 | YAML(`gopkg.in/yaml.v3`) | 可读 |
| Clash 输出 | 生成 YAML | 兼容 Clash/Mihomo |
| GeoIP | 内嵌多源 MMDB 联邦(`oschwald/geoip2-golang`) | 离线,无在线 API |
| IP 质量 | 离线 ASN MMDB + VPN CIDR + Tor + IP2 BIN | 无在线查询 |
| QUIC / utls | `quic-go` + `refraction-networking/utls` | hy2/tuic/anytls/vless-reality |
| Shadowsocks | `go-shadowsocks2/core` | AEAD cipher |
| 前端 | Next.js 16 + React 19 + shadcn/ui | 时尚现代 |
| 测试 | Go `testing` + `testify`;前端 Vitest | 标准 |
| 构建/运行 | `build.{ps1,sh}` / `start.{ps1,sh}` | 一键 |

## 3. 包依赖与目录

```
Astroxy/
  cmd/astroxy/main.go          # 入口:装配所有子系统
  internal/
    config/        # 加载/校验配置 + ApplyDefaults
    model/         # Proxy / Transport / NodeStatus / SpeedTier / scheme 常量
    source/        # 抓取源:listparser / v2base64 / clashyaml
    importer/      # 粘贴导入解析
    checker/       # 三阶段测活 + 出口 IP geo + IP 质量评分入口
    proxydial/     # ss/vmess/vless/trojan/socks4/hy2/anytls/tuic 真协议握手
    geo/           # 多源 MMDB 联邦 + region 映射 + MMDBUpdater
    ipquality/     # 离线 IP 质量评分(ASN + VPN + Tor + IP2)
    store/         # 存储层 + Filter(bbolt 默认 + SQLite/MySQL/PostgreSQL SQL 后端)
    scheduler/     # 定时 fetch/check + 去重 + 孤儿清理 + WS 事件
    clash/         # 生成 Clash 订阅 YAML
    sub/           # 生成 V2ray base64 / Plain share-link URI
    entry/         # HTTP CONNECT + SOCKS5 监听 + 转发 + 自动黑名单
    metrics/       # 每节点流量/成败计数 + 速率 EWMA + 时序 ring buffer
    logbuf/        # 日志 ring buffer(/api/logs)
    eventbus/      # pub/sub:check/fetch/log/traffic/node 事件 → WS fanout
    auth/          # 会话 token store
    api/           # REST + WS(chi),DTO 转换,handlers
    web/           # //go:embed all:dist(前端构建产物)
  web/             # 前端工程(Next.js App Router)
  configs/config.yaml
  docs/            # 本文件 + API_CONTRACT.md
  build.{ps1,sh} / start.{ps1,sh} / Makefile
```

包依赖(自顶向下):

```mermaid
flowchart TD
  MAIN[cmd/astroxy] --> API[internal/api]
  MAIN --> SCH[internal/scheduler]
  MAIN --> CHK[internal/checker]
  MAIN --> ENT[internal/entry]
  MAIN --> GEO[internal/geo]
  MAIN --> IPQ[internal/ipquality]
  MAIN --> BUS[internal/eventbus]
  MAIN --> MTR[internal/metrics]
  MAIN --> LOG[internal/logbuf]
  MAIN --> AUTH[internal/auth]
  SCH --> SRC[internal/source]
  SCH --> STR[(internal/store<br/>bbolt 或 SQL:SQLite/MySQL/PostgreSQL)]
  SCH --> CHK
  CHK --> STR
  CHK --> GEO
  CHK --> IPQ
  CHK --> PD[internal/proxydial]
  ENT --> PD
  ENT --> STR
  ENT --> MTR
  API --> STR
  API --> SCH
  API --> BUS
  API --> MTR
  API --> LOG
  API --> ENT
  API --> CL[internal/clash]
  API --> SUB[internal/sub]
  API --> WEB[internal/web]
  SCH --> BUS
```

## 4. 数据模型(`internal/model`)

```go
type Proxy struct {
    ID          string // host:port:scheme 稳定哈希
    Host        string
    Port        int
    Scheme      string // http|https|socks5|socks4|ss|vmess|trojan|vless|hysteria2|anytls|tuic
    Username, Password string
    Source      string
    Country     string // ISO-3166 alpha-2
    CountryName string
    Region      string // Asia Pacific / Europe / ...
    Alive       bool
    LatencyMs   int
    SpeedKBps   float64
    Anonymity   string
    LastCheck, LastSeen, CreatedAt time.Time
    Raw         string
    Tags        []string
    Transport   *Transport // vmess/ss/hy2/anytls/vless-reality 传输元数据

    // v2 契约字段
    Name   string
    Status NodeStatus
    Enabled bool
    SuccessCount, FailureCount int    // probe 存活计数(checker/scheduler 探测路径)
    UploadTotal, DownloadTotal uint64
    ActiveConnections int
    LatestError string
    LastSuccessAt, LastFailureAt time.Time

    // IP 质量(测活后离线评分)
    IPQualityScore int    // 0-100;0 表示未评估
    IPQualityType string  // residential|datacenter|vpn|tor|proxy|unknown
    ASN           int    // AS 号(0 = 未知)
    ASOrg         string  // AS 组织名
}
```

**节点状态**(`NodeStatus = string`,`CurrentStatus()` 方法派生):

| 常量 | 值 | 含义 |
|---|---|---|
| `StatusHealthy` | `healthy` | 可达 |
| `StatusPending` | `pending` | 未校验 |
| `StatusUnavailable` | `unavailable` | 校验失败 |
| `StatusBlacklisted` | `blacklisted` | 手动/自动黑名单(显式) |
| `StatusDisabled` | `disabled` | 运维禁用(显式) |

派生优先级:`blacklisted` / `disabled` 显式值优先 → 否则 `Enabled=false` → `disabled` → `LastCheck` 零值 → `pending` → `Alive=true` → `healthy`,否则 `unavailable`。

**速度档位**(`SpeedTier(latencyMs)`):

| 档位 | 阈值 |
|---|---|
| `ultrafast` | < 200 ms |
| `fast` | < 500 ms |
| `medium` | < 1500 ms |
| `slow` | >= 1500 ms |
| `auto` | <= 0(未测量) |

## 5. 抓取源(`internal/source` + `internal/importer`)

可插拔 `Source` 接口。实现:

- `listparser` — 公开 HTTP/SOCKS4/SOCKS5 列表(proxyscrape、TheSpeedX、monosans、clarketm 等)。
- `v2base64` — V2ray base64 订阅解析(freefq、pawdroid 等),产出 ss/vmess/trojan/vless/hy2/anytls/tuic share-link。
- `clashyaml` — Clash YAML 订阅(anaer-clash、v2rayaggregator、barabama 等),按 proxy `type` 还原。
- `importer` — 粘贴导入(`POST /api/import/parse` 预览,`POST /api/import` 落库为 manual 源)。

## 6. 校验器(`internal/checker`)— 三阶段测活

`(*Checker).checkOne` 五步:

1. **TCP 可达性** — `DialContext("tcp", host:port)` 短超时;失败即 `Alive=false` 返回。
2. **连通性探测(Probe)** — 循环 `probeTargets()`(primary + 4 个 fallback:gstatic/cloudflare/baidu/1.1.1.1 trace/detectportal),首个成功者记 `Alive=true`。**这是 Alive 的唯一闸门**。
3. **速度测量(Measure)** — 仅对已确认存活的节点、对刚成功的目标测 `downloadBytes` 下载;失败只留 `SpeedKBps=0`,**不杀节点**。
4. **国家归因** — 捕获代理**出口 IP**(tunnel GET 到 echo 端点),用 MMDB 联邦查询;仅当无出口 IP 时回退节点 host IP。
5. **IP 质量评分** — 离线,仅对存活节点 + 出口 IP 评分。

接口分离:`Dialer` / `Prober` / `Measurer` 三者解耦,保证"慢或截断的下载永远不会把可达节点翻成死"。

### 协议握手路由

- `http` / `https` / `socks5` — `checker.realDoer`,用标准 `http.Transport`(`net/http` 原生支持 http/https/socks5h 代理 URL)。
- 其余 — `checker.proxyDialDoer`,经 `proxydial.New(p).Dial(...)` 做真协议握手后再 tunnel HTTP GET。覆盖:`ss`、`vless`、`trojan`、`socks4`、`hysteria2`、`anytls`、`tuic`。
- **vmess 特例** — `proxyDialDoer` 路由到它;`(*vmessDialer).Dial` 对原生 TCP(`netw=="tcp"`/`""`)实现完整 AEAD 握手(v2fly v5.4.1),现在真正测活;`ws`/`grpc`/`h2`/`http` 传输返回 `ErrUnsupported`(不误判健康,节点仍可抓取/订阅往返)。

## 7. 真协议握手(`internal/proxydial`)

| Dialer | 文件 | 真握手? | 备注 |
|---|---|:---:|---|
| `ssDialer` | `ss.go` | ✅ | AEAD cipher(`go-shadowsocks2/core`) |
| `vmessDialer` | `vmess.go` | ✅ | **AEAD 完整**(v2fly v5.4.1:authID 16B + sealed length 18B + connectionNonce 8B + sealed payload;nested HMAC-SHA256 KDF;AES-128-GCM/ChaCha20-Poly1305/none security;chunk-stream body cipher)。仅原生 TCP(`netw=="tcp"`/`""`);`ws`/`grpc`/`h2`/`http` 传输返回 `ErrUnsupported` 不测活 |
| `vlessDialer` | `vless.go` | ✅ | utls 浏览器指纹;支持 plain TLS 与 **reality**(X25519 ECDH + HKDF-SHA256 + AES-256-GCM + HMAC-SHA512 验证);ws/grpc/h2 返回 `ErrUnsupported` |
| `trojanDialer` | `trojan.go` | ✅ | TLS 1.2+ + `hex(SHA224(pass))` |
| `socks4Dialer` | `socks4.go` | ✅ | SOCKS4/SOCKS4a CONNECT |
| `hysteria2Dialer` | `hysteria2.go` | ✅ | QUIC + TLS 1.3(ALPN `hysteria`)+ HTTP/3 auth 帧 + salamander obfs |
| `anyTLSDialer` | `anytls.go` | ✅ | TLS 1.3(ALPN `anytls`)+ sha256(pass) + 帧复用 |
| `tuicDialer` | `tuic.go` | ✅ | TUIC v5 / QUIC(ALPN `tuic`)+ Authenticate + Connect 帧 |

## 8. 地理定位(`internal/geo`)— 出口 IP + 多源 MMDB 联邦

- **出口 IP 捕获**(`internal/checker/egress.go`):经代理 tunnel GET 到 echo 端点(默认 `1.1.1.1/cdn-cgi/trace`、`checkip.amazonaws.com`、`api.ipify.org`),解析 `ip=<addr>` / JSON `{"ip"|"origin"}` / 纯 IP 体三种格式,`net.ParseIP` 校验。这是 GeoIP DB 必须分类的"互联网实际看到的 IP"。
- **多源联邦**(`multiResolver`):按优先级查多个 `Resolver`,首个返回有效 ISO 国家码者胜出。`mmdbResolver.Country` 还会拒绝部分社区 MMDB 存在的 ASN 风格 IsoCode(如 `GOOGLE`),让调用方 fallthrough 到下一个源。
- **默认三源**(`configs/config.yaml`):MaxMind GeoLite2-Country(P3TERX 镜像)+ Loyalsoldier Country(CN 优化)+ db-ip lite。
- **存储与刷新**:MMDB 落 `data/geo/`,文件名取 URL sha256 前 10 hex + `.mmdb`;`MMDBUpdater` 24h 刷新,`Replace` 原子换 resolver 列表并关旧句柄。
- **region 映射**(`internal/geo/region.go`):ISO 国家码 → Asia Pacific / Europe / North America / Oceania / Other。

## 9. IP 质量评分(`internal/ipquality`)— 离线

四个离线信号组合(基线 100 = residential,取最严重的最低分):

1. **ASN MMDB**(MaxMind GeoLite2-ASN)— AS 号 + 组织名;组织名命中 `datacenterKeywords`(`hosting`/`datacenter`/`cloud`/`ovh`/`hetzner`/`digitalocean`/`amazon`/`aws`/`google`/`azure`/`vultr`/`linode`...) → `datacenter` 60 分。
2. **VPN CIDR**(X4BNet `lists_vpn`)— IP 在列 → `vpn` 30 分(覆盖 datacenter)。
3. **Tor exit**(check.torproject.org 批量 exit list)— IP 在列 → `tor` 15 分(最严重)。
4. **IP2Location/IP2Proxy BIN(PX11 LITE,可选)** — `is_proxy` + `proxy_type`:Tor=15、proxy/SOCKS/HTTPS=50、hosting=60;`proxy_type` 字符串 `VPN`→30、`TOR`→15。用条件地板(`if q.Score > X`)只降不升。

类型常量:`residential` / `datacenter` / `vpn` / `tor` / `proxy` / `unknown`。

**评分时机**:`checkOne` Step 5,仅当 `c.quality != nil && egressIP != ""` 且节点已确认存活;死节点提前返回不会到这一步。无 DB 加载时返回 `{Score:0, Type:"unknown"}`,UI 显示"未评估"。`internal/ipquality/updater.go` 24h 刷新,下载经 sha256 跳过 + 预校验(BIN 用 `Open(tmp)` 验证后才 rename),坏下载永不替换工作 DB。

## 10. 调度器(`internal/scheduler`)

- **RefreshOnStartup**(`Config.RefreshOnStartup`,顶层标量):启动时先 `runFetch` 再 `runCheck`(顺序,非并发),避免校验仍在拉取中的旧节点。关闭时两者并发。
- **定时**:`fetch_interval_s`(默认 600)/ `check_interval_s`(默认 300)。
- **去重 `dedupByHostPort`**:按 `host:port` 折叠(非 `host:port:scheme`),保留最高 `schemePriority`:加密/转发协议(ss/trojan/vmess/hy2/anytls/vless/tuic)=4 > socks5=3 > socks4=2 > https=1 > http/unknown=0。同 scheme 同 host:port 时第一条胜。
- **孤儿清理 `saveFetched`**:`saveMu` 串行化;fresh 批与 store 现有记录按 host:port 交叉比对,fresh 被更高优先级 stored 兄弟压制则 drop(低优 fetch 永不驱逐高优已知节点),stored 被 fresh 超越则删除孤儿。删除失败非致命(下轮再清)。
- **WS 事件**:每源 `fetch.start`(聚合 + per-source)、`fetch.done`(per-source + 聚合)、`fetch.error`(per-source + bulk)。批量 `runFetch` 也发 `fetch.done`/`fetch.error`。经 `publish` 翻译为 `eventbus.*` 类型 fanout。
- **手动触发用 app 根 ctx**(非请求 ctx),避免请求结束后批跑半截 0 节点存活;批跑用 `checker.Progress` 流式上报进度。

## 11. 订阅生成(`internal/clash` + `internal/sub` + `internal/api/sub.go`)

### `/api/sub` — 六格式 + 过滤 + token gate

查询参数:

| 参数 | 取值 | 默认 | 作用 |
|---|---|---|---|
| `format` | `clash` / `v2ray` / `plain` / `surge` / `quantumult` / `loon` | `clash` | 输出格式 |
| `alive` | `true` / `false` | `true` | `false` 含死节点(清 store `Alive` 过滤) |
| `country` | ISO 码 | — | `store.Filter.Country` |
| `tier` | `ultrafast`/`fast`/`medium`/`slow`/`auto` | — | 后过滤(匹配 `SpeedTier`) |
| `group` | `country-US` / `tier-fast` | — | 后过滤(去前缀,匹配 country 或 tier) |
| `limit` | int | — | sort 后取最低延迟前 N |
| `sort` | `latency` / `quality` / `country` | `latency` | limit 前排序 |
| `token` | string | — | `auth.sub_token` 非空时必需;也可用 `X-Sub-Token` 头 |

响应:

- `clash` — `text/yaml`,`attachment; filename="astroxy.yaml"`,body = `clash.Generate`;带 `subscription-userinfo: upload=..; download=..; total=..; expire=0`、`profile-update-interval: 1`、`profile-title: base64("Astroxy")` 头。
- `v2ray` — `text/plain`,`astroxy.txt`,body = `sub.V2Base64`(share-link 逐行 join 后整体 base64)。
- `plain` — `text/plain`,`astroxy-plain.txt`,body = `sub.Plain`(share-link 逐行,不 base64)。
- `surge` — `text/plain`,`astroxy-surge.conf`,body = `sub.Surge`(ss/vmess/trojan/http/https/socks5;基础节,不含 `[General]`/`[Policy]`)。
- `quantumult` — `text/plain`,`astroxy-quantumult.conf`,body = `sub.Quantumult`(ss/vmess/trojan/http/https/socks5/anytls;基础节)。
- `loon` — `text/plain`,`astroxy-loon.conf`,body = `sub.Loon`(ss/vmess/trojan/http/https/socks5/hysteria2/anytls;基础节)。

`sub.URI(p)` 按 scheme 还原:`http/https/socks5/socks4` → `scheme://[user[:pass]@]host:port#name`;`ss` → SIP003 `ss://base64(cipher:pass)@host:port?plugin=..#name`;`vmess` → `vmess://base64(json)`;`trojan/vless/tuic/hysteria2/anytls` → 各自 builder 重发完整 transport 元数据(ws/grpc/tls/sni/alpn/reality/obfs)。

### `/api/sub/merge` — 外部订阅合并(公开)

subconverter 风格:拉取一个或多个外部订阅 + 本地池节点,合并后按指定格式输出。

- 查询:`url`(可重复,每个都是外部订阅 URL)+ `format`(`clash`/`v2ray`/`plain`,默认 `clash`);其余过滤参数同 `/api/sub`。
- 抓取器:`source.SubscriptionFetcher{UserAgent, Timeout: 30s}`,单源 body 上限 10 MiB(`io.LimitReader`),60s 整体超时。
- **SSRF 防护**:每个 `url` 先过 `entry.IsBlockedURL` — 只允许 http/https scheme,解析主机 IP,拒绝 loopback/RFC1918/CGNAT/link-local/cloud-metadata(169.254.169.254)/ULA/multicast/reserved;非 http(s)(如 `file://`)直接拒。`WithSSRFCheck` option 仅供测试注入宽松 guard。
- 合并:外部节点 `Alive=true`/`Enabled=true`/`Name=Raw`,与本地池节点合并;按 `host:port` 去重(保留高优先级 scheme,优先级表与 `scheduler.schemePriority` 一致)。
- 失败 URL 不致命:抓取失败的源计入 `x-merge-warnings: <count>` 响应头,其余成功源仍照常合并输出。
- 同 `/api/sub` 的 `sub_token` gate(非空时需 `?token=` 或 `X-Sub-Token`)。

### `/api/sub/meta` — 订阅元数据

```json
{
  "clashUrl": ".../api/sub?format=clash",
  "v2rayUrl": ".../api/sub?format=v2ray",
  "plainUrl": ".../api/sub?format=plain",
  "surgeUrl": ".../api/sub?format=surge",
  "quantumultUrl": ".../api/sub?format=quantumult",
  "loonUrl": ".../api/sub?format=loon",
  "groups": [{"name":"ALL","type":"select","count":N}, {"name":"by-country","type":"select","count":N}, {"name":"by-tier","type":"url-test","count":N}, {"name":"country-<CC>","type":"select","count":N}, {"name":"tier-<tier>","type":"url-test","count":N}],
  "stats": {"total": N, "byCountry": {...}, "byTier": {...}, "byScheme": {...}}
}
```

### Clash 分组构造(`clash.buildGroups`)

非 country×tier 矩阵,而是两个独立维度 + 复合:

1. `ALL` — `select`,含所有节点名。
2. 每 country `select` 组(`country-<CC>`,空 country → `unknown`),按字母序,只含该 country 节点。
3. 每 tier `url-test` 组(`tier-<tier>`,固定序 `[ultrafast,fast,medium,slow,auto]`)。**注意**:每组填**全量节点**(非过滤子集),靠 Clash 运行时 url-test 选最快;空 tier 跳过。
4. `by-country` / `by-tier` — `select` 复合,proxies 是上面组名列表(仅当有对应组时发)。

`url-test` 的 `URL`(默认 `http://www.gstatic.com/generate_204`)与 `Interval`(默认 300)来自 `clash.Options`。

## 存储后端 (Storage Backends)

Astroxy 的存储层支持 4 种后端,通过 `config.yaml` 的 `store.driver` 字段选择:

| `store.driver` | 后端 | 依赖 | 说明 |
|---|---|---|---|
| `""` 或 `bbolt`(默认) | bbolt | `go.etcd.io/bbolt` | 单个嵌入式文件 `store.path`(`data/astroxy.db`),无外部依赖,零迁移,向后兼容 |
| `sqlite` | SQLite | `modernc.org/sqlite`(纯 Go,无 CGO) | DSN 为文件路径或 `file:...` URI,例如 `file:data/astroxy-sqlite.db?_pragma=journal_mode(WAL)` |
| `mysql` | MySQL | `github.com/go-sql-driver/mysql` | DSN 例如 `astroxy:pass@tcp(127.0.0.1:3306)/astroxy?parseTime=true&loc=Local` |
| `postgres` | PostgreSQL | `github.com/jackc/pgx/v5/stdlib`(驱动名 `pgx`) | DSN 例如 `postgres://astroxy:pass@127.0.0.1:5432/astroxy?sslmode=disable` |

### 配置键与校验

- `store.path` — bbolt 专用,单文件路径(默认 `data/astroxy.db`)。`driver` 为空/`bbolt` 时必填。
- `store.dsn` — SQL 后端专用,数据库连接串。`driver` 为 `sqlite`/`mysql`/`postgres` 时必填;`sqlite` 在 `dsn` 为空时回退到 `data/astroxy.db`。
- 未识别的 `driver` 在启动时被拒绝。

### Schema(JSON 文档列)

SQL 后端用"JSON 文档列"模型——每个聚合对象整条 `JSON` marshal 进 `data` 列,不拆字段,跨方言一致。4 张表:

| 表 | 主键 | data 列 | 其他列 |
|---|---|---|---|
| `proxies` | `id TEXT` | `data JSON`(MySQL/SQLite)/ `JSONB`(PostgreSQL)NOT NULL | `expires_at TIMESTAMPTZ`(镜像 `Proxy.ExpiresAt`,零值时 NULL)+ 索引 `idx_proxies_expires` |
| `sources` | `id TEXT` | `data JSON/JSONB NOT NULL` | — |
| `users` | `id TEXT` | `data JSON/JSONB NOT NULL` | — |
| `sessions` | `id TEXT` | `data JSON/JSONB NOT NULL` | — |

整个 `model.Proxy`(含 `Transport` 元数据)被 JSON 序列化进 `data`;`expires_at` 仅镜像 `Proxy.ExpiresAt` 用于过期下推。

### 查询语义(Go 端 matches(),无 SQL 过滤下推)

`List` 执行 `SELECT data → unmarshal → 复用 Go 端 store.matches()` 过滤,**不做 SQL filter pushdown**。这样 bbolt / 内存 / SQL 三类后端的过滤语义完全一致——过滤逻辑只有一份实现,不会因方言差异而漂移。`BulkSave` 是方言特定的 upsert(ON CONFLICT / INSERT ... ON DUPLICATE KEY / INSERT ... ON CONFLICT)。`DeleteStale` 下推 `WHERE expires_at IS NOT NULL AND expires_at < $1` 做粗筛,再在 Go 侧排除 `Source=="manual"`(手动节点不过期)。

### 备份快照格式

- **SQL 与内存后端** 产出 JSON 快照 `{proxies, sources, users, sessions}`,每个是 `map[id]→record`。
- **bbolt 后端** 产出原始 bbolt 文件镜像(`Tx.WriteTo`)。

**跨后端还原注意**:JSON 快照(SQL/mem)可被 SQL 或 mem 后端还原;bbolt 的原始文件镜像**仅**可被 bbolt 还原(这是既有限制)。`sessions` 字段在 memStore 还原时被忽略。

### 离线 IP 质量数据库与后端无关(重要)

**离线 IP 质量数据库与存储后端完全无关,始终为文件形式**——`internal/ipquality/`、`internal/geo/`(MMDB 联邦,`mmdb_dir`)、`asn.mmdb`、`vpn.txt`、`tor.txt`、ip2proxy BIN 这些文件**原来是什么文件就什么文件**,选择 `sqlite`/`mysql`/`postgres` 不会移动它们或改变它们的行为。存储后端只决定代理池元数据(proxies/sources/users/sessions)落在哪里,IP 质量 / GeoIP 数据库始终从各自的文件路径加载。

## 12. 入口转发(`internal/entry`)

HTTP CONNECT + SOCKS5 监听(`entry.http_port` / `entry.socks_port`,均为 0 = 服务"关闭":`Start` 空操作,`Disabled()` 返回 true,可在无监听器下跑纯池管理/测试)。

- **选节点**(`Selector`):`round-robin`(默认)/ `random` / `least-latency` / `least-connections` / `weighted`(反延迟权重 `1000/LatencyMs`)。仅从 healthy + enabled + 可转发节点选。
- **转发**(`tcpForwarder.dialNode`):HTTP/HTTPS 节点走 `CONNECT` 过节点;SOCKS5 走客户端侧 SOCKS5 握手;ss/vmess(不支持)/trojan/socks4/hy2/anytls 走 `proxydial.New(node).Dial(...)`。
- **计数**(`Recorder`,`internal/metrics` 实现):`RecordTraffic` / `RecordSuccess` / `RecordFailure`(返回新失败连击)/ `ResetFailStreak` / `IncActive` / `DecActive`。`pipe()` 用 `io.Copy` + `atomic.AddUint64` 双向桥接,返回 `(up=客户端入, down=客户端出, err)`。
- **自动黑名单**:`AutoBlacklist && UnhealthyThreshold>0 && streak>=阈值` → `Blacklister.Blacklist(nodeID, err)`(main.go 的 `storeBlacklister` 置 `Status=StatusBlacklisted` 持久化)。
- **入口 listener 从不触碰 `model.SuccessCount`**:真实转发成败只进 `metrics` store,经 `nodeDTOWithMetrics` overlay 到 DTO 的 `forwardSuccessCount`/`forwardFailureCount`;`model.SuccessCount`/`FailureCount` 仅由 checker/scheduler 探测路径递增(probe 存活)。

### per-client API key(`internal/entry/service.go` + `internal/api/entry_keys.go`)

- 配置:`entry.api_keys: [{name, key}]` — 多客户端,各自独立可吊销。
- 鉴权:HTTP `Proxy-Authorization: Bearer <key>`(或 basic)与 SOCKS5 用户名/密码均匹配 `auth_token`(全局 token)或任一 `api_keys[].key`,常量时间比较(`crypto/subtle`),返回匹配名(`"token"` / key.Name / `"anon"`)用于日志。`HasAuth()` 任一非空即视为开启鉴权。
- 管理:`GET /api/entry/keys`(列出含 key 明文)、`POST /api/entry/keys`(upsert,同名替换 → 201)、`DELETE /api/entry/keys/{name}`(200 或 404);均受 admin session 保护,持久化 YAML,经 `KeyManager.UpdateAPIKeys` + `UpdateRules` 热加载,无需重启 listener。keyManager 未注入时返回 503。
- 校验:`config.Validate()` 要求 key name 唯一(去空白)、key 非空;`warnInsecureDefaults()` 对短 key(<12 字符)告警。

### 域名路由规则(`internal/entry/rules.go`)

- 配置:`entry.rules: [{match, action, target}]`。action 取值:
  - `proxy`(默认)— 经池转发;`target` 非空时 pin 到指定节点名(命中失败按池重选)。
  - `direct` — 本地直连;target 仍过 `IsBlockedURL` SSRF 过滤二次防御。
  - `reject` — 直接拒绝(HTTP 403 / SOCKS5 0x02)。
- 匹配语义(`matchDomain`,大小写不敏感):
  - 精确:`google.com` 只匹配 `google.com`。
  - `*.suffix`:`*.google.com` 匹配 `www.google.com` 与 `a.b.google.com` 等严格子域,**不含** apex `google.com`。
  - `*`:匹配任一域名。
  - **IP 字面量永不匹配**(规则是域名级,不是解析后 IP);IP target 走默认 proxy。
- 首条匹配胜出;无匹配走默认 proxy。`ruleEngine` 在 Service mutex 下原子 swap,运行中连接不受影响。

### 安全加固(commit eaec9d4)

- **CORS 白名单**(`api.cors_origins`):非空(默认 `127.0.0.1:8090` / `localhost:8090`)→ 只回放这些 origin + `AllowCredentials: true`(cookie 可携带,安全的有限集合形式);空 → `*` + `AllowCredentials: false`(可跨源但不带 cookie,杜绝 `*` + credentials 的 CSRF 组合)。
- **WS Origin 校验**:`handleWS` 用 `OriginPatterns` 从 `cfg.API.CORSOrigins` 派生,同源 Origin 与缺失 Origin 放行;**已移除** `InsecureSkipVerify: true`。
- **入口 SSRF 过滤**(`internal/entry/targetfilter.go`):`IsBlockedURL` 只允许 http/https,解析主机 IP 后拒绝所有私有段(loopback/RFC1918/CGNAT 100.64/10/link-local 169.254/16/cloud-metadata/ULA fc00::/7/multicast ff00::/8/reserved 224/4 240/4 等);`IsPrivateIP` 导出供其他路径复用。HTTP CONNECT 与 SOCKS5 均先过此过滤再走路由解析,direct 分支二次过滤。
- **登录限流**(`internal/auth/auth.go` + `internal/api/handlers.go`):`CheckLoginLocked(clientIP)` per-IP 锁定,预检失败直接返回 `429` + `Retry-After`;`auth.Login` 返回 `ErrLoginLocked` 时同样 `429` + `Retry-After`。Cookie `SameSite=Strict; HttpOnly; Secure(若 TLS)`。
- **默认密码警告**(`config.warnInsecureDefaults`):密码为默认 `admin`、短密码(<4)、短 key(<12)启动时告警。

## 13. API 与 WebSocket(`internal/api`)

chi v5 路由,全部经 `RequestID` / `RealIP` / `requestLogger` / `Recoverer` / CORS 中间件。

- **公开路由**:`POST /api/auth/login`、`GET /api/health`、`GET /api/version`、`GET /api/metrics`、`GET /api/sub`、`GET /api/sub/meta`、`GET /api/sub/merge`。
- **受保护路由**(经 `authMiddleware`):`/api/auth/logout`、`/api/auth/session`、`/api/stats`、`/api/nodes*`、`/api/sources*`、`/api/import*`、`/api/check*`、`/api/events`、`/api/logs`、`/api/traffic`、`/api/diagnostics/*`、`/api/config*`、`/api/groups`、`GET/POST/DELETE /api/entry/keys*`、`GET /api/ws`。

`authMiddleware` 三种 token 来源(按序):`Authorization: Bearer <tok>`、`session` cookie、`?token=` 查询参数(浏览器 WebSocket 用)。

### WS 事件流(`internal/eventbus`)

8 个事件类型已定义,但**生产代码只发布 5 个**(均由 scheduler 的 `publish` 翻译并 fanout):

| 事件类型 | 发布? | Payload | 来源 |
|---|:---:|---|---|
| `check.progress` | ✅ | `{done,total,healthy,unhealthy,job_id}` | scheduler `runCheckWithJob` |
| `check.done` | ✅ | `{done,total,healthy,unhealthy,job_id,duration_ms}` | scheduler check 终止 |
| `fetch.start` | ✅ | `{source?,count?,job_id?,total}` | scheduler `runRefreshAll`(聚合 + per-source) |
| `fetch.done` | ✅ | `{source,count,job_id,err?}` | scheduler per-source + 聚合 + bulk |
| `fetch.error` | ✅ | `{source,job_id,err}` | scheduler per-source + bulk 失败 |
| `log` | ❌ 无生产者 | `{level,message,timestamp}` | 仅有构造器,`bridgeLogs` 消费但无人发 |
| `traffic` | ❌ 无生产者 | `{upload,download,ts}` | 仅有构造器,测试用 |
| `node.event` | ❌ 无生产者 | `{nodeId,nodeName,status,message,timestamp}` | 仅有构造器,`translateEvent` 消费但无人发 |

`streamBus`(有 bus 时)直接 `json.Marshal(ev)` 发原始 `eventbus.Event`(`omitempty`);无 bus 时回退 `streamScheduler` 发更扁的 `{type,done,total,healthy,unhealthy,[job_id],[err]}`。WS Origin 校验由 `OriginPatterns` 从 `cfg.API.CORSOrigins` 派生(同源/缺失 Origin 放行);已移除 `InsecureSkipVerify: true`。

## 14. 前端(`web/`,Next.js App Router)

无 `web/src/`,页面直接在 `web/app/`:`dashboard` / `nodes` / `sources` / `subscriptions` / `groups` / `settings` / `diagnostics` / `unauthorized` / `session-expired`。根 `web/app/layout.tsx` 用 Inter + JetBrains Mono 字体、ThemeProvider、AuthProvider、I18nProvider。

近期新增 UI:

- **节点 IP 质量列** — `web/components/quality-badge.tsx`(`QualityBadge`,带点 + 类型标签 + 可选分数;未评估显示 `—`),在 `nodes-table.tsx` 节点表使用。
- **订阅页** — `web/app/subscriptions/page.tsx`:Clash/V2ray/Plain 三卡 + URL 构造器(country/tier/limit/sort/token)+ 订阅概览(总数/by-protocol/Top-5 国家/by-tier)+ 生成分组预览(读 `/api/sub/meta`)。
- **source-card 全部刷新进度** — `web/components/sources/source-card.tsx`:`refreshProgress` 驱动 `<Progress>`;手动刷新 handler 客户端动画进度;WS 订阅 `onFetch` 事件,按 `e.source === source.name` 镜像 per-source 刷新态。

## 15. 构建与嵌入

- 前端 `npm run build` → `web/out/`(Next.js 静态导出)。
- `build.{ps1,sh}` 把 `web/out/` 镜像到 `internal/web/dist/`。
- `internal/web/web_dist.go`(build tag `//go:build dist`)`//go:embed all:dist`;`web_nodist.go`(`!dist`)回退到占位 "Frontend not built" HTML。
- `go build -tags dist -o bin/astroxy ./cmd/astroxy`。
- 入口 `cmd/astroxy/main.go` 用 options 装配:`WithAuth` / `WithSubToken` / `WithEventBus` / `WithLogBuffer` / `WithMetrics` / `WithEntry` / `WithChecker` / `WithClashOptions`;router `chi.NewRouter().Mount("/", srv.APIRouter())` + `mountSPA(router, web.FS())`。

## 16. 测试

- 后端:每包单测;集成测(httptest + mem store);源解析测(fixture);Clash 生成测;校验测(本地 httptest 上游 + 代理桩);proxydial 各协议握手测。
- 前端:Vitest 组件 + `lib/api.ts` 测;`npm run build` 静态导出必须通过。
- 覆盖率目标:后端 ≥ 80%。
