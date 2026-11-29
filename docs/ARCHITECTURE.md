# Astroxy — 架构蓝图

本文描述 Astroxy(`github.com/Stargazing-Studio/Astroxy`,Go 1.26)的包依赖、数据流与核心子系统行为。API 字段契约见 [API_CONTRACT.md](API_CONTRACT.md)。

## 1. 目标

一个 Go 后端的代理池软件:

- **抓取**:定时从公开免费代理源(HTTP/SOCKS 列表、Clash YAML、V2ray base64 订阅)抓取。
- **测活(三阶段)**:按协议预检 → 多目标 HTTPS 探测（primary + fallbacks）→ 可选速度测量;probe 与 measure 分离,测速失败不杀节点。
- **出口 IP 定位**:国家从代理**出口 IP**(echo 端点回显)识别,不是节点 host IP;离线 MMDB 联邦(MaxMind + Loyalsoldier + db-ip)。
- **IP 质量检测**:离线评分(ASN MMDB + VPN CIDR + Tor exit + IP2Location PX11 BIN),0–100 分 + 类型,仅对存活节点测活后评分。
- **去重**：按协议、端点、凭据和传输配置去重，保留同端点的不同协议。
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
    scheduler/     # 定时抓取、测活、退避、TTL 清理和 WS 事件
    clash/         # 生成 Clash 订阅 YAML
    sub/           # 生成 V2ray base64 / Plain share-link URI
    entry/         # HTTP CONNECT + SOCKS5 监听 + 转发 + 自动黑名单
    metrics/       # 每节点流量/成败计数 + 最近 5 秒平均速率 + 时序 ring buffer
    logbuf/        # 日志 ring buffer(/api/logs)
    eventbus/      # pub/sub:check/fetch/log/traffic/node 事件 → WS fanout
    auth/          # 会话 token store
    api/           # REST + WS(chi),DTO 转换,handlers
    web/           # //go:embed all:dist(前端构建产物)
  web/             # 前端工程(Next.js App Router)
  internal/config/templates/  # 嵌入二进制的默认配置模板
  configs/config.yaml         # 启动时生成的运行配置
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
    ID          string // 完整连接配置身份；无凭据、无传输节点保留旧 ID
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
    HealthExpiresAt, NextCheckAt time.Time
    AutoBlacklisted bool
    QuarantinedUntil time.Time
    ProbeFailureStreak int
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

派生优先级:`blacklisted` / `disabled` 显式值优先 → 否则 `Enabled=false` → `disabled` → `LastCheck` 零值 → `pending` → `Alive=true` 且健康结果、源 TTL 均未到期 → `healthy`，否则 `unavailable`。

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

- `subscription` — 自动识别 Clash、Base64、GeoNode JSON、分享链接和普通列表；Sources 页的 `auto` 使用此适配器。
- `listparser` — 公开 HTTP/SOCKS4/SOCKS5 列表(proxyscrape、TheSpeedX、monosans、clarketm 等)。
- `v2base64` — V2ray base64 订阅解析(freefq、pawdroid 等),产出 ss/vmess/trojan/vless/hy2/anytls/tuic share-link。
- `clashyaml` — Clash YAML 订阅(anaer-clash、v2rayaggregator、barabama 等),按 proxy `type` 还原。
- `importer` — 粘贴导入(`POST /api/import/parse` 预览,`POST /api/import` 落库为 manual 源)。

来源运行状态通过 `Store.UpdateSource` 在事务中修改，刷新只合并时间、节点数和质量统计。改名或改变来源身份时，同一事务同步节点归属。来源 ID 与显示名称分开传递；节点的 `SourceID` 用于区分同名来源。删除或禁用来源与抓取节点入库共用写锁，旧抓取结果不能重新建立来源。

定时循环为到期来源登记独立任务，共享 6 个抓取名额。同一来源只能有一个任务；慢来源运行期间，其他来源仍按自己的周期调度。失败来源保留独立重试截止时间。任务完成与来源列表读取协调，避免用旧刷新时间重复派发刚完成的任务。退出时等待全部来源任务收尾，包含单来源同步调用。

`Store.InitSources` 在事务内完成首次导入，并独立记录初始化状态。旧数据库已有来源时只接管现有记录，不覆盖配置或运行状态。空列表也是有效状态，备份恢复后仍保持为空。GeoNode JSON 接受数字或字符串端口，按 `protocols` 保留各个协议，并兼容旧 `type` 字段。

## 6. 校验器(`internal/checker`)— 三阶段测活

`(*Checker).checkOne` 五步:

1. TCP 协议先做短超时预检。HY2、TUIC 使用 UDP，直接进入各自的协议探测。
2. 每个目标独立分配探测超时。默认目标为 Cloudflare HTTPS 204，备用目标为 Gstatic HTTPS 204 和百度 HTTPS。禁止自动重定向；非 2xx 响应失败，`generate_204` 仅接受 204。
3. 有响应体的目标可测速。204 跳过下载；测速失败只留下 `SpeedKBps=0`，不改变探测成功结果。
4. 出口 IP 经相同代理拨号路径查询。回显失败时，地理位置可回退到节点 host IP，`EgressIP` 仍为空。
5. 对已捕获的出口 IP 做离线质量评分。

所有协议的 Probe、Measure、Egress 和入口拨号共用 `proxydial`。HTTP 节点也发送 CONNECT，HTTPS 节点先按 SNI、证书校验和 ALPN 配置建立 TLS，再发送 CONNECT。SOCKS5 的 TLS 设置也参与实际拨号。HTTP CONNECT 的预读业务字节保留到隧道中。

`New` 提前拒绝尚未实现的传输：VMess/VLESS/Trojan 的非 TCP 传输、SS 插件和 VLESS flow。`Probeable` 用于自动检查，`Forwardable` 用于入口，`Exportable` 用于外部客户端订阅。它们表示不同能力。

多次 Check 共用一个并发信号量。结果每 250 ms 或达到批量阈值时提交，避免少量健康节点被慢节点阻塞。取消的检查不回写健康状态；进度回调失败会取消剩余工作。关闭 GeoIP 时不解析 host；出口变化时清除旧 IP 质量数据，国家更新时同步区域。

Worker 直接领取输入索引，结果通道最多缓冲并发数的 4 倍；无进度回调时直接写入结果切片。回调失败会取消并等待 worker 退出。国家查询和 DNS 回退共用独立超时，失败只保留已有国家信息，不改变已确认的存活状态。同一 IP 的在线查询共用可取消的等待队列，取消等待者不会中断其他查询。

## 7. 真协议握手(`internal/proxydial`)

`internal/api/candidates.go` 为订阅、分发及元数据提供共同的生命周期、探测点视角和导出能力筛选。远端视角只投影当前请求中的健康、延迟与出口；中心入口继续使用本地节点状态。出口选择以标准化 IP 为键，格式过滤先于去重和数量上限，同出口备用节点仍在存储中。

原生导出在 `internal/singbox` 与 `internal/clash/mihomo.go`，通过 `internal/clienttemplate` 限制管理员模板边界；不加载外部核心到中心进程。官方核心仅用于配置集成验证。协议能力、运行时地址许可、健康结果与导出能力分别表达。

生产检查器和入口将 `netguard.Policy` 附加到一次操作的 context，TCP 预检、共享握手及 HY2/TUIC 的 UDP 地址解析都读取同一许可。解析器检查全部返回地址，拒绝含未授权保留地址的结果；TCP 在已验证地址间处理双栈备用，实际拨号使用 IP，TLS 名称仍来自节点配置。低层可注入拨号器的调用契约保留，主程序和探测端构造时必须显式注入策略。

来源与数据库下载使用独立用途的策略和不继承环境代理的 HTTP transport。公开订阅合并始终仅公网。探测端控制连接使用本地明确配置的中心地址，来源 IP 查询另用受限客户端；中心下发的任务不能扩大本机 CIDR 许可。已有入口业务目标过滤继续独立生效，远端代理再次解析业务域名的边界尚不能由第一跳策略消除。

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

启动时由 `buildGeoResolver` 按 `enable_geoip` 和 `geoip_database` 构造解析器。`maxmind` 沿用离线来源、本地文件和配置在线备用服务；`ipinfo` 与 `ip2location` 使用各自的免密钥在线接口，并跳过 MMDB 更新器。开关或来源变更都需重启，设置 API 持续报告待重启状态。退出时先停止更新器，再关闭解析器。

在线解析统一支持 ip-api、IPinfo 和 IP2Location.io 的国家字段；只缓存有效的两位国家代码，单个响应最多读取 1 MiB。网络、限额、格式和空结果错误保留重试机会。

- **出口 IP 捕获**(`internal/checker/egress.go`):经代理 tunnel GET 到 echo 端点(默认 `1.1.1.1/cdn-cgi/trace`、`checkip.amazonaws.com`、`api.ipify.org`),解析 `ip=<addr>` / JSON `{"ip"|"origin"}` / 纯 IP 体三种格式,`net.ParseIP` 校验。这是 GeoIP DB 必须分类的"互联网实际看到的 IP"。
- **多源联邦**(`multiResolver`):按优先级查多个 `Resolver`,首个返回有效 ISO 国家码者胜出。`mmdbResolver.Country` 还会拒绝部分社区 MMDB 存在的 ASN 风格 IsoCode(如 `GOOGLE`),让调用方 fallthrough 到下一个源。
- **默认三源**(`configs/config.yaml`):MaxMind GeoLite2-Country(P3TERX 镜像)+ Loyalsoldier Country(CN 优化)+ db-ip lite。
- **存储与刷新**：MMDB 保存在 `data/geo/`，文件名使用 URL SHA-256 的前 10 个十六进制字符。默认每 24 小时刷新，下载并发执行，加载顺序始终遵循 `mmdb_sources`。失败来源继续读取其最后可用文件；内容相同的数据库只加载一次。
- **目录兼容**：配置来源优先，目录内其他 `.mmdb` 按文件名作为补充，启动和刷新使用同一顺序。手动文件名不受限制。仅移除来源 URL 会停止下载，已有文件仍可能作为补充；完全停用时还需移走对应文件并重启。
- **关闭与替换**：查询持有读锁，替换和关闭等待现有查询完成，再释放旧句柄。取消定时器的同时取消正在进行的下载，重复停止或先停止后启动不会挂住。下载校验用的临时读取器在重命名前关闭。
- **region 映射**(`internal/geo/region.go`):ISO 国家码 → Asia Pacific / Europe / North America / Oceania / Other。

## 9. IP 质量评分(`internal/ipquality`)— 离线

四个离线信号组合(基线 100 = residential,取最严重的最低分):

1. **ASN MMDB**(MaxMind GeoLite2-ASN)— AS 号 + 组织名;组织名命中 `datacenterKeywords`(`hosting`/`datacenter`/`cloud`/`ovh`/`hetzner`/`digitalocean`/`amazon`/`aws`/`google`/`azure`/`vultr`/`linode`...) → `datacenter` 60 分。
2. **VPN CIDR**(X4BNet `lists_vpn`)— IP 在列 → `vpn` 30 分(覆盖 datacenter)。
3. **Tor exit**(check.torproject.org 批量 exit list)— IP 在列 → `tor` 15 分(最严重)。
4. **IP2Proxy BIN（可选）**：用官方 `ip2proxy-go/v4` 读取 PX1～PX12 的 IPv4/IPv6 数据。TOR 为 15 分，VPN 为 30 分，DCH/SES/AIC 为 60 分，其他代理类型（含 RES）为 50 分；更低分的已有信号优先。普通地理库不能提供此分类。

类型常量：`residential`、`datacenter`、`vpn`、`tor`、`proxy`、`unknown`。住宅分类仍是基于 ASN 组织名的启发式判断。只有风险名单且未命中时，不推断为住宅 IP。

**评分时机**：节点测活成功后，对实际出口 IP 评分；出口查询的各个备用接口有独立超时。数据库未就绪、出口 IP 缺失和数据未覆盖通过 `ipQualityStatus` 分别呈现。质量库每次刷新后，按 128 条一批补评存活且启用的节点。回填持共享节点写锁并重读当前记录，避免覆盖人工修改或复活已删除节点；在途探测回写时也使用最新数据库评分。

质量库下载先验证临时文件，成功后才替换磁盘副本。ASN 库检查数据库类型，并用内存读取避免 Windows 文件映射阻止替换。IP2Proxy 支持原始 BIN 和包含单个 BIN 的 ZIP。SDK 打开数据库时会写全局常量，因此打开操作与所有查表操作通过读写锁隔离；不同查表仍可并行。

## 10. 调度器(`internal/scheduler`)

- 启动刷新开启时，先强制复测已有的可检查节点，再抓取来源并检查新增或到期节点；关闭时等待定时器。人工禁用和黑名单仍受保护。
- `refresh_interval_h > 0` 使用小时配置；`0` 使用 `scheduler.fetch_interval_s`，默认 600 秒。默认检查周期为 300 秒。
- 各来源的 `refreshInterval` 优先于全局默认周期；空值继承全局设置。配置种子的 YAML 字段为 `refresh_interval`。定时任务只抓取到期来源，手动任务强制刷新全部或指定来源。
- 自动刷新可动态开关。配置变更唤醒调度器并重建发生变化的定时器；不用等待旧周期。关闭启动刷新时，首轮周期从进程启动时刻计算，后续从上次刷新完成时刻计算。来源列表使用同一规则显示下次刷新时间。
- 各类刷新共用 6 个来源抓取名额，同一来源的重叠请求共享任务和结果。手动导入来源不参与周期抓取。退出时取消排队任务，不把取消写成来源失败。
- `model.Deduplicate` 按完整配置去重。抓取只刷新源材料和节点 TTL，保留健康、隔离和人工状态。旧身份仅在配置一致时迁移。
- 全池扫描期间，每个检查周期复查已存活且到期的节点。全部检查共用 Checker 并发上限，健康回写按探测时间保留更新的结果。
- 失败检查指数退避，最长 1 小时。人工禁用、人工黑名单、未结束的自动隔离和不支持的传输跳过自动检查。
- 健康结果有效期为 `max(15 分钟, 2 × 检查周期)`。入口、默认订阅和分发都拒绝过期健康结果。源节点 TTL 独立控制删除时间。
- 调度器、API 和入口隔离操作共享 `nodelock.Guard`。回写重读当前记录，只合并健康字段；删除或配置变更后的旧探测结果丢弃。

每轮本地检查结束及清理周期都会检查连续失败节点。达到失败次数及观察时长后，仍需排除人工节点、活跃连接、租约及多地区保护。`RetireNodes` 在同一事务核对快照、删除并保存配置冷却记录；人工接管和隔离状态变化会使旧快照失效。远程结果保护与 SQL 删除不是同一跨实例事务。

手动导入返回精确节点 ID 及有界的进程内批次引用。列表和导出按批次使用 `GetMany`；`TriggerCheckNodes` 共用调度器进度、回写及清理逻辑，只接受指定节点。相同范围共享任务，不同范围冲突返回 409。

抓取入库只读取本批节点及可能存在的旧身份。同一批次每个来源只查询一次；来源检查和节点合并仍处于共享写锁内。探测回写也按 ID 批量读取，避免逐节点建立读事务。
- 自动隔离冷却 5 分钟后，必须由新探测恢复。恢复同时清除转发连续失败计数；人工黑名单只有显式启用才解除。
- 源质量按已检查节点的存活比例计算。未检查的源为 `unknown`，抓取数量不代表健康数量。
- 手动批量任务使用应用根 context，进度经事件总线上报。服务退出会等待任务结束。
- 来源事件携带 `sourceId`。前端按 ID 区分同名来源，按事件类型判断完成；节点数为零时也能结束刷新状态。

入口 HTTP CONNECT 和 SOCKS5 等待上游建立再回复成功；失败不重放已建立隧道。默认 forwarder 的全部拨号与重试等待共享 `HandshakeTimeout` 预算，成功后的传输继续使用独立空闲超时。上游建立即时记录成功；近期尝试计数使用 15 个分钟桶，详情携带实际窗口和样本数。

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
| `limit` | int | — | 先筛选当前格式可导出的节点，再排序取前 N |
| `sort` | `latency` / `quality` / `country` | `latency` | limit 前排序 |
| `token` | string | — | **必需**:`auth.sub_token` 必须非空且匹配(否则 401);也可用 `X-Sub-Token` 头 |

响应:

- `clash` — `text/yaml`,`attachment; filename="astroxy.yaml"`,body = `clash.Generate`;带 `subscription-userinfo: upload=..; download=..; total=..; expire=0`、`profile-update-interval: 1`、`profile-title: base64("Astroxy")` 头。
- `v2ray` — `text/plain`,`astroxy.txt`,body = `sub.V2Base64`(share-link 逐行 join 后整体 base64)。
- `plain` — `text/plain`,`astroxy-plain.txt`,body = `sub.Plain`(share-link 逐行,不 base64)。
- `surge` — `text/plain`,`astroxy-surge.conf`,body = `sub.Surge`(ss/vmess/trojan/http/https/socks5;基础节,不含 `[General]`/`[Policy]`)。
- `quantumult` — `text/plain`,`astroxy-quantumult.conf`,body = `sub.Quantumult`(ss/vmess/trojan/http/https/socks5/anytls;基础节)。
- `loon` — `text/plain`,`astroxy-loon.conf`,body = `sub.Loon`(ss/vmess/trojan/http/https/socks5/hysteria2/anytls;基础节)。

`sub.URI(p)` 按 scheme 还原:`http/https/socks5/socks4` → `scheme://[user[:pass]@]host:port#name`;`ss` → SIP003 `ss://base64(cipher:pass)@host:port?plugin=..#name`;`vmess` → `vmess://base64(json)`;`trojan/vless/tuic/hysteria2/anytls` → 各自 builder 重发完整 transport 元数据(ws/grpc/tls/sni/alpn/reality/obfs)。

### `/api/sub/merge` — 外部订阅合并(fail-closed,需 sub token)

subconverter 风格:拉取一个或多个外部订阅 + 本地池节点,合并后按指定格式输出。

- 查询:`url`(可重复,每个都是外部订阅 URL)+ `format`(`clash`/`v2ray`/`plain`,默认 `clash`);其余过滤参数同 `/api/sub`。
- 抓取器:`source.SubscriptionFetcher{UserAgent, Timeout: 30s}`,单源 body 上限 10 MiB(`io.LimitReader`),60s 整体超时。
- **SSRF 防护**:每个 `url` 先过 `entry.IsBlockedURL` — 只允许 http/https scheme,解析主机 IP,拒绝 loopback/RFC1918/CGNAT/link-local/cloud-metadata(169.254.169.254)/ULA/multicast/reserved;非 http(s)(如 `file://`)直接拒。`WithSSRFCheck` option 仅供测试注入宽松 guard。
- 合并:外部节点 `Alive=true`/`Enabled=true`/`Name=Raw`,与本地池节点合并;按完整连接配置去重，保留不同协议和凭据。外部订阅仅解析、导出，不代表已完成本地测活。
- 失败 URL 不致命:抓取失败的源计入 `x-merge-warnings: <count>` 响应头,其余成功源仍照常合并输出。
- 同 `/api/sub` 的 fail-closed sub_token gate:`auth.sub_token` 必须非空且请求需 `?token=` 或 `X-Sub-Token` 匹配,否则 401(未配置时端点一律 401)。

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

命名监听器复用 `entry.Service` 的握手、转发和指标路径，通过 `profileSource` 同时限制列表与按 ID 查询，覆盖初选、固定规则、粘性和失败重试。默认 Service 管理子监听器的绑定与停止，先完成全部 socket 绑定再 accept；每个策略独立选择器和租约表。租约存储使用独立 bbolt bucket，全量保存不会覆盖其他入口。清理接口汇总所有入口活跃连接与租约；策略密钥不参与默认入口 `ValidateAPIKey`。配置与运维契约见 [独立监听器策略](LISTENER_PROFILES.md)。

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

SQL 后端使用 JSON 文档列，包含 4 张业务表和 1 张初始化状态表：

| 表 | 主键 | data 列 | 其他列 |
|---|---|---|---|
| `proxies` | `id TEXT` | `data JSON`(MySQL/SQLite)/ `JSONB`(PostgreSQL)NOT NULL | `expires_at TIMESTAMPTZ`(镜像 `Proxy.ExpiresAt`,零值时 NULL)+ 索引 `idx_proxies_expires` |
| `sources` | `id TEXT` | `data JSON/JSONB NOT NULL` | — |
| `users` | `id TEXT` | `data JSON/JSONB NOT NULL` | — |
| `sessions` | `id TEXT` | `data JSON/JSONB NOT NULL` | — |
| `metadata` | `id TEXT` | `data JSON/JSONB NOT NULL` | 来源初始化标记 |

整个 `model.Proxy`(含 `Transport` 元数据)被 JSON 序列化进 `data`;`expires_at` 仅镜像 `Proxy.ExpiresAt` 用于过期下推。

### 查询语义(Go 端 matches(),无 SQL 过滤下推)

`List` 执行 `SELECT data → unmarshal → 复用 Go 端 store.matches()` 过滤,**不做 SQL filter pushdown**。这样 bbolt / 内存 / SQL 三类后端的过滤语义完全一致——过滤逻辑只有一份实现,不会因方言差异而漂移。`BulkSave` 是方言特定的 upsert(ON CONFLICT / INSERT ... ON DUPLICATE KEY / INSERT ... ON CONFLICT)。`DeleteStale` 下推 `WHERE expires_at IS NOT NULL AND expires_at < $1` 做粗筛,再在 Go 侧排除 `Source=="manual"`(手动节点不过期)。

`store.GetMany` 省略不存在的 ID，其他读取错误直接返回。bbolt 使用一个读事务；SQL 每 100 个 ID 执行一次参数化查询；自定义 Store 保留逐节点读取兼容。SQL `BulkSave` 每个事务复用一条预处理 upsert，任意失败回滚整批，事务启动失败不退回逐行写入。内存后端在写入前校验整批 ID。

### 备份快照格式

- **SQL 与内存后端** 产出带 `format: "astroxy"`、`version: 1` 的 JSON 快照，各集合为 `map[id]→record`；恢复兼容无版本标记的旧快照。
- **bbolt 后端** 产出原始 bbolt 文件镜像(`Tx.WriteTo`)。

SQL 备份显式请求 `REPEATABLE READ`，在一个快照中读取各集合，关闭事务后再编码输出；损坏记录直接报错。PostgreSQL 的默认 `READ COMMITTED` 每条语句可看到不同快照，不能仅凭“使用了事务”保证全库备份一致。参见 [PostgreSQL 事务隔离文档](https://www.postgresql.org/docs/current/transaction-iso.html)。

HTTP 备份先生成临时文件，再开始下载，隔离存储失败和慢客户端。恢复完整接收并限制上传大小，再持有账号管理锁和共享节点写入锁。配置了备份目录时，安全副本必须写入并同步成功，否则停止恢复。

bbolt 恢复先在独立读事务中校验所有记录，再用单个活跃数据库写事务替换桶。复制期间保持快照读事务打开，直接复用其值，省去全库字节副本。按键序批量写入时使用 90% 页填充率，后续普通事务仍使用默认值。成功后清空会话缓存和登录挑战，前端重新查询当前身份并保留重启提示。文件格式、状态码和临时空间要求见 [API 契约](API_CONTRACT.md#12-backup--restore全库快照与还原)。

**跨后端还原注意**:JSON 快照(SQL/mem)可被 SQL 或 mem 后端还原;bbolt 的原始文件镜像**仅**可被 bbolt 还原(这是既有限制)。`sessions` 字段在 memStore 还原时被忽略。

### 离线 IP 质量数据库与后端无关(重要)

**离线 IP 质量数据库与存储后端完全无关,始终为文件形式**——`internal/ipquality/`、`internal/geo/`(MMDB 联邦,`mmdb_dir`)、`asn.mmdb`、`vpn.txt`、`tor.txt`、ip2proxy BIN 这些文件**原来是什么文件就什么文件**,选择 `sqlite`/`mysql`/`postgres` 不会移动它们或改变它们的行为。存储后端只决定代理池元数据(proxies/sources/users/sessions)落在哪里,IP 质量 / GeoIP 数据库始终从各自的文件路径加载。

## 12. 入口转发(`internal/entry`)

入口提供独立的 HTTP CONNECT、SOCKS5 端口和额外的混合协议范围。范围内各端口共享现有健康池及策略，按连接选择节点，不建立固定的端口与节点映射。两个独立端口均为 `0` 且多端口未启用时，`Start` 为空操作，`Disabled()` 返回 true。

`internal/entry/listeners.go` 统一管理监听生命周期。`Start` 先绑定全部端口，成功后才启动接收；失败时关闭已绑定端口。混合端口按首字节区分 SOCKS5 与 HTTP，并保留缓冲数据。握手等待有超时，context 取消关闭监听和已接收连接；`Stop` 等待任务退出，允许随后重新启动。启动、停止串行，监听状态只反映已绑定套接字。

- **选节点**(`Selector`):`round-robin`(默认)/ `random` / `least-latency` / `least-connections` / `weighted`(反延迟权重 `1000/LatencyMs`)。仅从 healthy + enabled + 可转发节点选。
- `preferred_regions` 在健康池内先筛选首选地区；没有匹配时保留完整健康池。地区筛选先于粘性租约和普通选择器，失败重试先排除已失败节点，再使用相同偏好。显式指定节点的规则优先。启动和配置保存 hook 共用 `entryRuntimeConfig`，偏好变更对新连接即时生效。
- HTTP 和 SOCKS5 在回复成功前只选择一次节点；指定节点失效时回退到健康池。只有最少连接策略逐节点读取实时连接数。
- 目标 DNS 校验使用独立的 `HandshakeTimeout` 上限，空地址结果也视为解析失败；代理转发的重试仍共用原有建连预算。HTTP 解析失败返回 502，超时返回 504；SOCKS5 返回 0x04。私网及混合公私网结果仍返回 403 / 0x02。解析失败发生在选点前，不计为代理失败。
- 主程序的 bbolt 候选快照按数据库已提交事务版本失效，删除、禁用、隔离和备份恢复均会使后续查询重建快照。每次查询仍检查健康期限与节点 TTL，返回的切片和嵌套配置归调用方所有。SQL 后端继续实时读取，兼容其他实例写入。
- 转发调用 `proxydial.DialWith`，与测活共享握手路径。入口只选 `Forwardable` 为真的节点。
- 每次拨号失败记录一次失败，可在未建立连接、未传输数据时重试。已经建立的隧道出错直接结束，避免重放业务请求。
- 默认转发器在隧道期间按方向合并字节，每 250 ms 最多上报一次，结束时提交余量。已实时上报的隧道不再累计终止总量；自定义 Forwarder 仍按返回总量计数。速度采用最近 5 秒平均值，空闲后归零。
- `pipeContext` 双向转发，任一方向的数据活动刷新两端读取的空闲期限；写阻塞仍有独立期限。干净 EOF 传递 `CloseWrite`，保留反向传输。入口和应答包装层向底层传递半关闭。读写错误、空闲到期或 context 取消关闭两端，释放另一个阻塞方向；已建立连接不重试、不触发自动隔离。
- 连续拨号失败达到 `UnhealthyThreshold` 时，`storeBlacklister` 保存自动隔离标记及 5 分钟冷却时间。
- **入口 listener 从不触碰 `model.SuccessCount`**:上游建连尝试成败只进 `metrics` store,经 `nodeDTOWithMetrics` overlay 到 DTO 的 `forwardSuccessCount`/`forwardFailureCount`;`model.SuccessCount`/`FailureCount` 仅由 checker/scheduler 探测路径递增(probe 存活)。

### 客户端密钥（`internal/entry/service.go`、`internal/api/entry_keys.go`）

`entry.api_keys` 为命名密钥集合，名称去除首尾空白后必须唯一，密钥非空。HTTP Basic 的密码部分和 SOCKS5 密码可匹配全局入口口令或任一客户端密钥；HTTP 仍接受原有的原始密钥头。SOCKS5 握手只读取协议所需字节，保留紧随请求发送的隧道数据。比较使用 `constTimeEq`，返回密钥名称供连接身份归属使用。两类凭据同时为空时入口允许免认证连接；分发 API 的 `X-API-Key` 只接受客户端密钥。

`cfgMu` 保护入口配置及凭据，取消单独的密钥副本。完整热更新通过 `UpdateConfig` 同时替换全局口令和密钥；单独修改密钥仍使用 `UpdateAPIKeys`。HTTP 和 SOCKS5 在握手开始鉴权时取得快照，认证方式选择和密钥比较共用该快照。

管理接口仅管理员可用，先写 YAML，再更新运行凭据。创建可用 `replace: false` 拒绝同名覆盖，省略时保留已有 upsert 契约；删除名称按路由编码状态解码一次。`KeyManager` 未注入时写操作返回 `503`，读取仍可查看已保存配置。设置页的 `EntryKeysPanel` 独立管理读取、确认和写入状态，失去权限时卸载，配置导入后重新挂载读取。

### 域名路由规则(`internal/entry/rules.go`)

- 配置:`entry.rules: [{match, action, target}]`。action 取值:
  - `proxy`(默认)— 经池转发;`target` 非空时 pin 到指定节点名(命中失败按池重选)。
  - `direct` — 本地直连；target 仍过 `checkTarget` 二次校验和解析超时限制。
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
- **入口 SSRF 过滤**(`internal/entry/targetfilter.go`)：HTTP CONNECT 与 SOCKS5 通过 `checkTarget` 校验目标，再匹配路由；direct 分支二次校验。解析结果包含私网、保留地址或无法解析时拒绝转发。`IsBlockedURL` 为订阅合并的 URL 校验入口，另限制 http/https；`IsPrivateIP` 导出供其他路径复用。
- **登录限流**(`internal/auth/auth.go` + `internal/api/handlers.go`):`CheckLoginLocked(clientIP)` per-IP 锁定,预检失败直接返回 `429` + `Retry-After`;`auth.Login` 返回 `ErrLoginLocked` 时同样 `429` + `Retry-After`。Cookie `SameSite=Strict; HttpOnly; Secure(若 TLS)`。
- **默认密码警告**(`config.warnInsecureDefaults`):密码为默认 `admin`、短密码(<4)、短 key(<12)启动时告警。

## 13. API 与 WebSocket(`internal/api`)

chi v5 路由,全部经 `RequestID` / `RealIP` / `requestLogger` / `Recoverer` / CORS 中间件。

- **公开路由**:`POST /api/auth/login`、`GET /api/health`、`GET /api/version`、`GET /api/metrics`、`GET /api/sub`、`GET /api/sub/meta`、`GET /api/sub/merge`。
- **受保护路由**(经 `authMiddleware`):`/api/auth/logout`、`/api/auth/session`、`/api/stats`、`/api/nodes*`、`/api/sources*`、`/api/import*`、`/api/check*`、`/api/events`、`/api/logs`、`/api/traffic`、`/api/diagnostics/*`、`/api/config*`、`/api/groups`、`GET/POST/DELETE /api/entry/keys*`、`GET /api/ws`。

`authMiddleware` 三种 token 来源：`Authorization: Bearer <tok>`、`session` cookie、`?token=` 查询参数。默认按该顺序解析；`/api/ws` 的显式查询令牌优先于 cookie，避免旧 cookie 覆盖当前登录身份。

`internal/api/session.go` 统一解析当前会话与账号权限，供鉴权中间件和公开订阅元信息共用。中间件把已确认的身份传给 `/auth/session`，避免重复读取时的过期、撤销竞争；账号读取失败返回 `503`，不使用旧角色放行。bootstrap 来源标记随会话写入 bbolt 或 SQL 的 JSON 记录。详细升级兼容及持久化撤销失败边界见 [API 契约](API_CONTRACT.md#1-认证)。前端 AuthProvider 共用同一身份校验流程，处理焦点、每分钟校验和跨标签页会话变化；请求按令牌与会话代次去重，晚到响应不得恢复旧身份。

SQLTokenStore 实现 `auth.SharedSessionStore`，每次鉴权按令牌主键读取完整记录，内存命中也需重新确认。`SessionForContext` 区分会话缺失与数据库不可用，`CreateSession` 和 `LoginContext` 在写入成功后才保存本地身份并返回令牌。兼容入口 `SessionFor` 保留布尔结果，`IssueSession` 在写入失败时返回空令牌。bbolt 继续使用单进程缓存和原有持久化接口。SQL 单用户撤销在事务启动失败时返回错误，不再降级为部分删除。

`Store.ChangeUser` 将账号读取、唯一性检查、最后管理员保护与写入放进同一事务。SQL 使用 SERIALIZABLE；序列化冲突、死锁或锁等待返回可重试的账号冲突。原有 `SaveUser` / `DeleteUser` 继续作为底层存储接口，保留其 upsert / 删除契约；管理 API 使用受保护的新入口。内存后端复制备份码切片，避免未提交或调用方修改泄漏进存储。

账号安全变更生成随机 `session_version`，正式会话和登录 challenge 绑定该版本。会话鉴权比较当前账号版本；签发后再次检查账号，拒绝跨实例改密期间晚到的旧请求。备份码消费在事务中确认已验证的哈希仍存在，再移除；清理按旧版本删除会话，保留新凭据建立的连接身份。bbolt 与 SQL 均持久化版本。

### WS 事件流(`internal/eventbus`)

8 类事件均有生产者。调度事件由 scheduler 翻译；入口发布日志和节点事件，主程序定时发布流量：

| 事件类型 | 发布? | Payload | 来源 |
|---|:---:|---|---|
| `check.progress` | ✅ | `{done,total,healthy,unhealthy,persisted,skipped,job_id}` | scheduler `runCheckWithJob` |
| `check.done` | ✅ | `{done,total,healthy,unhealthy,persisted,skipped,job_id,err?}` | scheduler check 终止 |
| `fetch.start` | ✅ | `{source?,count?,job_id?,total}` | scheduler `runRefreshAll`(聚合 + per-source) |
| `fetch.done` | ✅ | `{source,count,job_id,err?}` | scheduler per-source + 聚合 + bulk |
| `fetch.error` | ✅ | `{source,job_id,err}` | scheduler per-source + bulk 失败 |
| `log` | ✅ | `{level,message,timestamp}` | scheduler、entry；主程序转入日志缓冲区 |
| `traffic` | ✅ | `{upload,download,ts,currentUploadSpeed,currentDownloadSpeed}` | 累计字节与最近 5 秒平均速率分别发送；两处页面共用 `useTrafficSpeed` |
| `node.event` | ✅ | `{nodeId,nodeName,status,message,timestamp}` | scheduler 状态变更、entry 隔离 |

`handleWS` 统一处理事件总线和旧调度通道。前者发送原始 `eventbus.Event`，后者发送 `{type,done,total,healthy,unhealthy,persisted,skipped,[job_id],[err]}`，其中 `unhealthy = max(0, done - healthy - skipped)`。旧通道额外保留来源 `source`、`sourceId` 与完成数量 `count`。每次推送前和空闲每 15 秒复核会话，到期单独关闭；校验与写入各限 5 秒。关闭码 `4001` 表示会话失效，`4003` 表示权限变化，`1013` 表示存储暂时不可用。AuthProvider 接管 WS 身份刷新，复用现有请求去重与过时响应保护。客户端用 socket 对象和 token 区分旧回调，账号切换会重建连接；自动重连耗尽后提供手动重试。WS Origin 校验保持 CORS 白名单、同源及缺失 Origin 规则。

## 14. 前端(`web/`,Next.js App Router)

无 `web/src/`,页面直接在 `web/app/`:`dashboard` / `nodes` / `sources` / `subscriptions` / `groups` / `settings` / `diagnostics` / `unauthorized` / `session-expired`。根 `web/app/layout.tsx` 使用 Inter + JetBrains Mono 字体、ThemeProvider、AuthProvider、I18nProvider 和全站 Sonner 提示组件。

前端交互与数据契约：

- **节点 IP 质量列** — `web/components/quality-badge.tsx`(`QualityBadge`,带点 + 类型标签 + 可选分数;未评估显示 `—`),在 `nodes-table.tsx` 节点表使用。
- **订阅页** — `web/app/subscriptions/page.tsx`:Clash/V2ray/Plain/Surge/Quantumult/Loon 六格式 + URL 构造器(country/tier/limit/sort/token)+ 订阅概览(总数/by-protocol/Top-5 国家/by-tier)+ 生成分组预览(读 `/api/sub/meta`)。
- **来源刷新**：卡片按 `sourceId` 归属事件；旧事件缺少 ID 时才使用名称。单来源请求等待结束，全部刷新异步启动。
- **页面状态**：`useFetch` 记录最后成功更新时间，刷新失败保留同一查询的旧数据；全局刷新等待真实请求结果。隐藏标签页暂停轮询，重新可见时刷新；因连续失败暂停的资源仍需显式重试。首页未知值不显示为 0。节点列表把筛选、排序和分页同步到 URL。
- **代理交付**：分发页区分按条件重新选取与使用当前勾选快照；后者直接消费后端生成的完整分享链接，复测失败项不再进入健康链接。分发读取与下载在离页时取消，迟到下载不生成文件。订阅和勾选链接复制失败时选择原文并提供手动复制提示。
- **设置草稿**：`NavigationGuard` 统一保护站内链接、程序导航、已标记的浏览器历史及离站操作；草稿只保留在内存。尚未标记的外部历史条目不保证拦截。
- **检查进度**：`useCheckJob` 先订阅事件，再启动任务；按任务 ID 过滤事件，串行轮询该任务的状态以恢复丢失的结束事件。后端保留最近一次结束结果。
- **权限**：查看者的变更操作禁用；管理员和操作员可执行运行操作，配置导入导出、用户和入口密钥管理保留管理员限制。
- **设置能力**：地区偏好热应用于代理入口，GeoIP 查询来源在重启后生效；多端口范围在重启后建立混合协议监听，设置页区分保存值和实际运行端口。
- **诊断**：全局成功率读全池汇总，问题节点与流量排行分别查询；连接数和流量读运行指标，未探测节点不进入延迟分布。

## 多地区拨测

`internal/probe` 实现中心协调和主动拉取的探测端。`astroxy probe -config probe.yaml` 在加载主程序配置、存储和入口之前进入独立探测模式。中心管理 API 复用会话权限；探测端 API 使用独立凭据，只能访问自己的工作。

`Store.ProbeTransaction` 在 bbolt 写事务、内存写锁或 SQL SERIALIZABLE 事务内更新 `probe_data`。SQL 写事务先取得共享元数据锁，避免两个中心实例同时分配同一任务。记录键为 `agent/<id>`、`run/<id>`、`task/<id>/<序号>` 和 `result/<探测机 id>/<代理 id>`；备份恢复包含这些记录。

Worker 有待处理批次时连续领取，只有空闲或失败时退避。矩阵支持服务端双点差异筛选及同条件比较，分页与导出共用谓词；单节点详情按精确 ID 读取。分阶段观测随远程上报保存，失效原因由当前配置与时间派生。

任务创建在拨测事务中读取历史观测摘要，优先未测和条件变化的节点，再按最旧观测排序。排序只解码身份、条件和时间，跳过体积较大的阶段详情。取消再启动会优先尚未覆盖的节点，避免反复检测固定前缀。资格判断和结果时效统一使用服务时钟。

排序和结果查询通过 `store.WalkProbes` 逐条消费记录。内置存储直接遍历，不先复制全量原始 JSON；只读内存事务使用读锁。回调只能在调用期间读取借用的字节，不能修改记录或操作事务。不支持遍历的旧 `ProbeTx` 仍可通过原有 `List` 契约工作。

每个探测机同时运行一轮。任务固定代理配置摘要、目标、出口查询、基础超时和并发；每批节点数不超过并发数。工作批次租约至少 3 分钟，随检测预算增长并预留 1 分钟，超时后重新领取。上报验证凭据、租约、来源 IP、节点集合和配置摘要；重复确认不重复计数。节点或检测条件改变后，旧结果不作为可用结果展示。结果存在独立集合，远程探测不会改变中心端本地健康状态和入口调度。

租约保存中心分配时间，结果有效期从该时间计算，防止慢上报延长观测寿命；旧在途租约缺少该字段时回退到接收时间。上报读取和 JSON 校验在节点写锁之外完成，单体上限 8 MiB；只有实际合并结果时取得写锁。

单点和矩阵共用结果状态派生，按当前节点池补齐未测项。API 在筛选后、分页前统计各状态覆盖量；本轮完成数与当前有效结果数分别展示。吞吐和预计耗时从本轮进度派生，不写入数据库，也不改变结果有效期。

页面 `/probes` 可配置每台探测机的部署地址、地区、来源 IP 查询接口和检测参数，创建或重置凭据后下载部署文件。Worker 每批前读取 settings；停用时继续轮询设置，重新启用后恢复。页面每 5 秒刷新探测机状态；有在线且启用的探测机运行时每 5 秒刷新结果，其他时间每 30 秒刷新。隐藏页暂停轮询，恢复可见或手动刷新时立即读取。使用和部署边界见 [多地区拨测指南](REGIONAL_PROBES.md)。

结果列表请求摘要，点击详情后按探测机和节点精确读取完整观测。关闭或切换详情会取消旧请求，失败提供重试。轮询间隔变化只调整定时器，不清空已有数据或取消在途读取。JSON 导出和原接口默认仍包含完整详情。

拨测表单接入共享未保存保护，一次性凭据在关闭前确认。筛选支持输入法组合输入，探测机删除后清除失效选项，页码按已完成的当前查询回收。侧边栏按总览、代理与拨测、获取与分发、运行管理分组，路由与角色权限沿用原有规则。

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


## 外部核心与受限拨测

`proxydial.OutboundEngine` 为检测、入口与请求调试共用。原生可转发协议保持原路径，其余由 sing-box 1.14.4 或 Xray 26.11.9 批次承载。两种核心合计最多四个进程；每批一个回环认证入口，用户名固定映射节点，配置走标准输入。检测按实际装入的子批次执行并释放引用，避免提前占满进程额度；已有转发隧道保留。链节点由 sing-box 承载，保存最多两个中转的连接快照；每跳地址解析和许可检查由主程序控制。参数范围和验证证据见 [外部核心](OUTBOUND_ENGINE.md)。

探测任务保存 scope 快照，领取时再次检查当前授权与节点连接身份；授权变更取消批次，范围外结果不再用于订阅和清理保护。中心 API 使用共享节点写锁串行化范围修改、任务领取与节点变更。支持单中心、多探测机；共享 SQL 不赋予其他内存状态多中心协调语义。

节点列表通过 `store.QueryNodes` 使用主键分页，SQLite 对国家/协议建立 JSON 表达式索引；动态健康与场景过滤保留既有计算。四后端公共 Store 和备份格式保持兼容，详见 [存储查询](STORAGE_QUERIES.md)。


## 工作台、客户与运行时控制

SelectionSpec 共用条件语义；保存视图、业务组、订阅授权和用量账本沿用 ProbeStore 的事务记录，存入 `workbench/` 命名空间。组修订与探测结果变化使候选缓存失效；审计/用量写入不失效候选缓存。备份继续包含这些记录。

客户 ID 独立于名字和凭据。新客户凭据随机生成并只保存散列；旧明文配置保留兼容路径，显式轮换迁移。旧名称租约在恢复和更新客户配置时迁移到稳定 ID。监听器使用持久 ID 隔离租约，旧名称空间按下文迁移。端口、名称和路由修改需要重启；专用客户接口可热更新密钥与策略。

入口在认证后预留逻辑连接配额，实际拨号前预留目标网段槽位。networkConn 关闭时释放槽位并转发 CloseWrite；竞速失败方取消后释放。pipeContext 在写出前申请额度和共享带宽许可，成功写入后记录实际字节，正常结束结算剩余预留。限制变更、停用、到期和账期结束关闭相应连接，关闭不罚上游健康。

连接登记和回执均有实例作用域；反馈按客户、监听器、精确目标隔离。换出口使用租约 ID、generation、幂等键进行原子比较更新。主租约保留，局部反馈临时覆盖跟随 TTL 和 generation 失效。并发和带宽不具备跨中心集群语义；当前产品仍为单中心、多探测机。

外部接入与接口说明见 [工作台使用](WORKBENCH_USAGE.md) 和 [API 契约](API_CONTRACT.md)。


命名监听器使用持久 ID 隔离租约；升级时仅在新 ID 空间不存在时复制旧名称空间，避免空空间被历史租约重新填充。旧内部调用未提供 ID 时仍按名称隔离。客户管理按监听器 ID/名称定位，复用默认入口的策略及账本。额度预留为有限配额 64 KiB、不限配额 4 MiB；双向在途预留的保守上界分别为每隧道 128 KiB 和 8 MiB。
