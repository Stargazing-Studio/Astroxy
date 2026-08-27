# Resin 值得 Astroxy 借鉴的设计（实现指引）

> 来源:开源项目 **Resin**（`github.com/Resinat/Resin`，Go 代理池**网关**，MIT，2.2k 星）。
> 目标:把值得借鉴的设计落地到 **Astroxy**（代理池**应用**），重点是**粘性代理**。
> 本文档是并行实现子代理的共享上下文,每条都标注了 Resin 源码定位与 Astroxy 当前代码定位。

---

## 0. 定位前提（决定借鉴哪些）

- **Resin = 网关**:消费已有节点,粘性入口是它的核心卖点（节点是输入）。
- **Astroxy = 池子**:从免费源抓取→测活→评分→分发/转发（节点是输出）。
- **结论**:Astroxy 若主打 `mode: proxy` 转发流量,粘性 + 同 IP 轮换是高价值方向;若纯 `mode: distributor` 只下发节点,粘性意义不大,应优先借鉴节点指纹/去重/增量刷新/出站引擎。
- **本次实现范围**:P0 粘性地基 + P1 粘性内核 + P1 延迟感知,拆成 4 个独立可测的新包/改动并行落地,最后串行集成。

---

## 1. Astroxy 当前代码定位（子代理参考）

| 关注点 | 当前位置 | 现状 | 借鉴缺口 |
|---|---|---|---|
| 节点去重 | `internal/scheduler/scheduler.go:403` `dedupByHostPort` | 按 `host:port` + `schemePriority` 去重 | 同地址不同凭据会被误并 → 需 canonical-hash |
| 节点 ID | `internal/model/model.go:276` `ProxyID` | `sha1(host:port:scheme)` | 不含凭据/transport → **保留不变**(向后兼容),新增 `ConfigHash` 用于去重判定 |
| 出口 IP | `internal/checker/checker.go:61` `Result.EgressIP` / `egress.go` | checker 捕获但**未持久化到 model.Proxy** | `model.Proxy` 无 `EgressIP` 字段 → 需新增(同 IP 轮换的数据基础) |
| 选节点 | `internal/entry/selector.go` `Selector` 接口 | `Select(nodes) (Proxy,bool)` 每次连接独立选,无租约 | 完全无粘性 → 需 sticky router |
| 策略 | `internal/entry/service.go:33` `Strategy*` 常量 | round-robin/random/least-latency/least-connections/weighted | 无 P2C、无 IP 负载、无按目标域名延迟 |
| account 语义 | `internal/entry/service.go:55` `AuthToken` + `:70` `APIKeys[]` | per-client API key 有 `Name` 字段 | **可复用为 sticky account 键**(见 §5) |
| 刷新 | `internal/scheduler/scheduler.go` `saveFetched` | 全量 fetch→check,保留旧 `Alive` 等状态但仍全量重测 | 无增量存活刷新 → 刷新会杀在用节点 |
| 依赖 | `go.mod` | 无 xsync / xxh3 / golang-migrate;有 modernc.org/sqlite | 本次**零新依赖**(用 stdlib 实现),xsync/xxh3 留作后续优化 |
| CGO | `CGO_ENABLED=0` | 纯 Go 构建 | 所有新代码必须纯 Go |

---

## 2. 借鉴清单（按优先级,粘性前置）

### 一、粘性代理（重点 · 适用于 proxy 模式）

#### 1. LeaseTable + IPLoadStats 三件套【最高价值】
- Resin:`LeaseTable` `xsync.Map[string, Lease]`,account → 租约,**值类型** `Lease{NodeHash, EgressIP, CreatedAtNs, ExpiryNs, LastAccessedNs}`(避免指针别名竞争),默认 TTL 24h(`internal/proxy/lease.go`)。`IPLoadStats` `xsync.Map[netip.Addr, *atomic.Int64]` 每出口 IP 活动租约计数,喂给负载评分。`CreateLease/DeleteLease` 在**一次 `xsync.Compute` 闭包内同时**改租约表与 IP 计数,二者绝不分叉。
- Astroxy:**完全无粘性概念**,`entry` 每次按 `strategy` 独立选节点,同一业务身份拿到不同出口 IP。
- **迁移难度:中**(xsync 纯 Go;难点在 account 语义定义——见 §5)。

#### 2. 单键 CAS 租约决策
- Resin:`decideStickyLease` 把「命中续期 / 过期轮换 / 无则创建」三分支塞进**一次** Compute 闭包,全程无锁 O(1),热路径纯内存(`internal/proxy/router.go:147`)。未加载 → `createOrAbortStickyLease`;已加载且过期 → `tryLeaseSameIPRotation`;已加载有效 → `tryLeaseHit`(仅 touch `LastAccessedNs`)。
- **迁移难度:中**。

#### 3. 同 IP 轮换 tryLeaseSameIPRotation【粘性体验的关键】
- Resin:租约命中但当前节点不可用时,**不直接换任意节点**,而是优先找另一个**出口 IP 相同**的节点续接,保持对外出口 IP 不变(`router.go:278`、`chooseSameIPRotationCandidate`),候选评估带目标域名/权威域名延迟。
- 这是「节点挂了但外部会话不掉」的核心:很多目标站点按 IP 风控,换 IP 触发重登/封号。
- Astroxy:节点失败走 `auto-blacklist` + 下次重选,出口 IP 必变。**但 Astroxy 已有 `egress_echo_urls` 取出口 IP,具备同 IP 轮换的基础数据**——前提是先把 `EgressIP` 持久化到 `model.Proxy`。

#### 4. P2C + 三级延迟评分
- Resin:`randomRoute` Power-of-Two-Choices,随机挑 2 个算分取低分。延迟比较三级回退:① 两节点都有**目标域名**近期延迟 → 比目标域名;② 否则比**权威域名**(gstatic/google/cloudflare/github)平均;③ 否则回退 0。`calculateScore = 延迟分量 + IP 负载分量`,IP 负载来自 `IPLoadStats`。O(1),比全表排序便宜。
- Astroxy:按速度档位分组 + 策略选,无 P2C、无 IP 负载感知、无按目标域名延迟。

#### 5. 每节点每域名延迟表 LatencyTable
- Resin:`NodeEntry.LatencyTable` per-domain TD-EWMA,按 **eTLD+1** 聚合,`weight=exp(-Δt/decayWindow); newEwma=old*weight+latency*(1-weight)`,decayWindow 30s,权威域名常驻 + 常规区 LRU(`internal/node/latency.go:tdEWMAUpdate`)。P2C 评分和同 IP 轮换都依赖它。
- Astroxy:只有全局 `SpeedKBps` 一个速度值,无按域名延迟。已有 `speedtest_url` + fallbacks 可扩展为多域名。

#### 6. LeaseCleaner 抖动扫描
- Resin:`scanloop` 13s+4s jitter 后台扫过期租约,Compute 双检删除。避免定时器风暴与长 TTL 租约泄漏。
- **迁移难度:低**。

#### 7. 64 分片 RoutableView（后续优化,本次不做）
- Resin:64 分片并发集合,O(1) 随机选取/增删/包含,100k 节点不掉性能。
- Astroxy:节点遍历走 bbolt/store。本次先用 `[]model.Proxy` 切片 + 接口抽象,分片集合留作规模瓶颈出现后再引。

#### 8. AccountMatcher 冷热隔离 + V1 身份（后续,本次用现有 APIKey 即可）
- Resin:`atomic.Pointer` 离线构建匹配规则 + 原子 swap,冷热隔离不阻塞转发。V1 身份按第一个 `.` 或 `:` 分割。
- Astroxy:已有 per-client API key + 入口 `auth_token`,可直接复用,无需自建 matcher。

#### 9. 租约持久化（后续优化）
- Resin:`leases` 表 `(platform_id, account, node_hash, egress_ip, expiry_ns, last_accessed_ns)`,`RestoreLeases` 跨重启恢复(弱持久 cache.db)。
- 本次:租约纯内存,重启即丢(可接受——租约是运行时态,重建即重新选节点)。

### 二、节点身份与刷新（粘性地基 · 两种模式都适用）

#### 10. 节点指纹 = canonical JSON hash【高价值】
- Resin:`node.HashFromRawOptions`:解析 JSON → 删 `tag` 字段 → 重新 marshal(Go `encoding/json` 默认对 map key 全层级排序 → 确定性)→ `xxh3.Hash128`。
- **协议 + 全参数级去重**:同 host:port 但密码/加密不同 → 不同节点;同配置不同显示名 → 同一节点。
- Astroxy:`dedupByHostPort` 按 host:port 去重,会把「同地址不同凭据」误并、丢掉有效节点。**这是去重口径太粗的硬伤**。
- **本次实现**:用 `crypto/sha256`(已有依赖)+ canonical JSON 替代 xxh3(零新依赖);`ProxyID` 保留不变(向后兼容现有 store 数据),新增 `ConfigHash string` 字段用于去重判定。

#### 11. 增量存活刷新 IncrementalAliveNodes【高价值 · 后续阶段】
- Resin:`UpdateModeIncrementalAlive` 保留旧的非驱逐活节点 + 合并新内容,不杀正在用的节点。驱逐态继承 + `attemptSeq`/`configVersion` 守护防在途旧请求回滚。
- Astroxy:全量 fetch→check,刷新期间旧节点被全量重测,正在转发的节点可能被中途淘汰。
- **本次不做**:涉及 scheduler 核心循环重构,风险大;留作粘性内核验证后的下一阶段。本次只做去重口径修正(§10)。

### 三、延迟感知与运行时被动健康（proxy 模式 · 本次部分）

#### 12. 运行时被动健康（后续集成阶段接线）
- Resin:`entry` 转发回调 `RecordResult` 写入 LatencyTable,转发即测活,不依赖定时 check。
- Astroxy:只有定时 check,转发失败只走 auto-blacklist,无运行时延迟反馈。
- **本次**:LatencyTable 包先落地(§5),集成阶段把 `entry` 转发结果回写 LatencyTable。

#### 13. 熔断即用即清（后续）
- Resin:失败计数达阈值→开;任一成功即清;新节点默认开路需探测证明。
- Astroxy:有 `unhealthy_threshold` 但无「新节点默认熔断」。本次不做。

### 四、出站引擎 / 协议覆盖（后续大阶段 · 本次不做）
- Resin:sing-box 统一出站引擎,新增协议零代码。Astroxy 手写 per-protocol proxydial,vmess/vless/trojan/hy2/tuic/anytls 只能测活不能入口转发。改动最大,单独评估,不在本次。

### 五、状态持久化与热更新（后续 · 本次不做）
- Resin:强弱分层 DirtySet 批刷盘 + 双库 + golang-migrate + RuntimeConfig 热更新。Astroxy 的 SQL 后端可参考,但本次聚焦粘性,不动存储层。

---

## 3. 落地实施方案（4 个并行 worktree + 1 个串行集成）

**零新依赖原则**:4 个 worktree 全部用 stdlib 实现,不动 `go.mod`(避免并行合并冲突)。xsync/xxh3/golang-migrate 留作后续优化阶段统一引入替换。

### Worktree 1:`internal/sticky/`（粘性租约内核）
**新建包,零外部依赖,纯新文件,与其它 worktree 零冲突。**
- `Lease` 值类型:`{NodeID, EgressIP, CreatedAtNs, ExpiryNs, LastAccessedNs}`,按 account 键控。
- `LeaseTable`:`sync.Map` + `sync.Mutex` CAS 闭包(替代 xsync.Compute)实现 `CreateLease/DeleteLease/TouchLease/GetLease`。租约与 IP 计数在**同一锁内**更新,绝不分叉。
- `IPLoadStats`:`map[string]*int64` + `sync.Mutex`,`Inc/Dec/Get`。
- `decideStickyLease(plat, account, targetDomain, nowNs)` 三分支:`tryLeaseHit`(续期)/`tryLeaseSameIPRotation`(同 EgressIP 换节点)/`createLease`(P2C 选)。
- `LeaseCleaner`:`scanloop` 风格后台扫(用 `time.Ticker` + jitter),Compute 双检删除。
- 本地接口(供路由和池注入,编译期解耦):
  - `type NodeView interface { LiveNodes() []Node; NodeByID(id string) (Node, bool) }`
  - `type LoadStats interface { Count(egressIP string) int64 }`
  - `type Node struct { ID, EgressIP string; LatencyMs int }`
- 单测:三分支决策、同 IP 轮换、cleaner 过期回收、IP 计数一致性。

### Worktree 2:`internal/latency/`（每域名延迟表）
**新建包,纯 stdlib,纯新文件,零冲突。**
- `Table` per-domain TD-EWMA,按 **eTLD+1** 聚合,`weight=exp(-Δt/decayWindow); newEwma=old*weight+latency*(1-weight)`,decayWindow 30s。
- 权威域名(gstatic/google/cloudflare/github)常驻 + 常规区 LRU(上限如 256)。
- `Lookup(domain) (latencyMs int, ok bool)`、`Record(domain string, latencyMs int)`、`AverageAuthority() int`、`AverageComparableAuthorities(a, b string) int`。
- 单测:TD-EWMA 衰减、LRU 驱逐、权威域常驻、eTLD+1 聚合。

### Worktree 3:`internal/routing/`（P2C 评分）
**新建包,纯 stdlib,纯新文件,零冲突。**依赖 latency/sticky 的**本地接口**(鸭子,不 import 它们):
- `type LatencyLookup interface { Lookup(domain string) (int, bool); AverageAuthority() int }`
- `type LoadStats interface { Count(egressIP string) int64 }`
- `P2C(nodes []Node, targetDomain string, lat LatencyLookup, load LoadStats) (Node, bool)`:随机挑 2,`calculateScore` 取低分。
- `calculateScore`:延迟分量(三级回退:目标域名 → 权威域名平均 → 0)+ IP 负载分量(`load.Count(egressIP)`)。
- `compareLatencies(a, b, domain, lat) int`:三级比较。
- 单测:P2C 选取、三级回退、评分排序、空集/单节点边界。

### Worktree 4:`model` + `scheduler` + `checker`（节点身份 + EgressIP 持久化）
**改现有文件,与 WT1/2/3 零交集。**
- `internal/model/model.go`:
  - `Proxy` 新增 `EgressIP string`（出口 IP,checker 捕获后持久化,同 IP 轮换数据基础)。JSON 向后兼容(零值 omit)。
  - `Proxy` 新增 `ConfigHash string`（canonical 配置哈希,用于去重)。JSON 向后兼容。
  - 新增 `func ConfigHashOf(p Proxy) string`:`crypto/sha256`(已有依赖) + canonical JSON(删 `Name`/`Raw`/`Tags` 等显示字段,保留 `Host/Port/Scheme/Username/Password/Transport`,Go json 对 map key 排序 → 确定性)。**`ProxyID` 函数保留不变**(向后兼容现有 store)。
- `internal/checker/checker.go`:`attributeCountry` 附近把已捕获的 `egressIP` 写入 `p.EgressIP`(当前只用于 geo,未存)。checker_test 补断言。
- `internal/scheduler/scheduler.go`:`dedupByHostPort` 改为按 `ConfigHash` 去重(替代 `host:port`),保留 `schemePriority` 语义作为同 hash 内的 tie-break;`saveFetched` 的跨源去重也用 `ConfigHash`。scheduler_test 补断言:同 host:port 不同密码 → 两个节点都保留。
- 单测:`ConfigHashOf` 确定性 + 显示字段不参与 + 同配置不同名同 hash;dedup 同地址不同凭据不误并。

### 集成（串行 · 4 个 worktree 合并后单独做）
- `internal/entry/service.go` 接入 sticky router:`Select` 前先查 `LeaseTable`,命中且节点仍活→复用;不命中→P2C 选+建租约;节点挂→同 IP 轮换。
- `internal/config/config.go` 加 sticky 配置:`entry.sticky.{enabled, ttl, load_balance_strategy}`。
- `entry` 转发结果回写 `latency.Table`(被动健康)。
- 端到端测试:同 account 多次请求出口 IP 稳定;节点失败同 IP 轮换;TTL 过期重选。
- 本阶段可能引 xsync/xxh3 替换 stdlib 实现(可选优化)。

---

## 4. account 语义建议

Resin 的 account 来自 HTTP/SOCKS5 认证用户名或反向代理 header。Astroxy 落地粘性时,account 语义有两个候选:

1. **复用 `entry.APIKeys[].Name`**（推荐）:per-client API key 的 `Name` 字段天然是「业务身份」,HTTP `Proxy-Authorization` 与 SOCKS5 用户名/密码已匹配 key——零改动即可作为 account 键。
2. **`AuthToken` 单租户**:若只有一个 `AuthToken` 无 APIKeys,account = `AuthToken` 固定值(单租约,所有客户端共享一个出口 IP——粗粒度)。
3. **无认证退化为按客户端 IP**:若 `AuthToken` 为空(放行无限制),可按客户端 IP 维持租约(粗粒度粘性),或强制要求开启认证才启用粘性。

**集成阶段优先方案 1**,因为它已是 Astroxy 现有的「可吊销业务身份」,与 Resin 的 account 语义最对齐。

---

## 5. 优先级矩阵

| 阶段 | 借鉴项 | worktree | 适用模式 | 依赖 |
|---|---|---|---|---|
| **P0 地基** | 10 ConfigHash 去重 + EgressIP 持久化 | WT4 | 两种模式 | 无 |
| **P1 粘性内核** | 1 LeaseTable+IPLoadStats + 2 CAS 决策 + 3 同 IP 轮换 + 6 Cleaner | WT1 | proxy 模式 | WT4 的 EgressIP |
| **P1 延迟感知** | 5 每域名延迟表 + 4 P2C 评分 | WT2 + WT3 | proxy 模式 | 无(接口解耦) |
| **集成** | 接入 entry + config + 被动健康 | 串行 | proxy 模式 | WT1+2+3+4 合并 |
| **后续** | 11 增量刷新 + 7 分片视图 + 13 熔断 + 14 sing-box + 18 DirtySet | — | — | — |

---

## 6. 风险与取舍

- **零新依赖**:本次用 stdlib 替代 xsync/xxh3。`sync.Map`+`sync.Mutex` 的 CAS 闭包比 `xsync.Compute` 稍逊(锁粒度略粗),但语义等价、零依赖、可并行落地;后续优化阶段统一引 xsync 替换。
- **`ProxyID` 不变**:改 `ProxyID` 会让现有 bbolt/SQL store 的旧节点 ID 失联,破坏向后兼容。本次**只新增 `ConfigHash` 字段用于去重**,`ProxyID` 继续作存储主键。
- **租约不持久化**:重启即丢租约(重建即重选节点)。可接受——粘性是运行时态,重启后重新建租约对外表现为「换了一次 IP」,与 Resin 的持久化租约相比是已知降级,后续阶段补。
- **增量刷新不在本次**:`scheduler` 全量循环重构风险大,留作粘性内核验证后单独阶段。
- **定位警告**:WT1/2/3 是为 proxy 模式服务;若 Astroxy 定位纯 distributor,粘性无意义,只需 WT4(去重+EgressIP)有价值。
