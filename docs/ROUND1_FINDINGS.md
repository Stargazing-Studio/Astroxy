# Round 1 — 代码审计汇总与修复派发计划

**基线：** main `ef9756d`（working tree clean）
**方法论：** 5 维度并行审计 → 8 份报告。维度：耦合 / 风格 / 重复 / 代码质量（3 批：api+cmd、store+config+auth、scheduler+entry+checker、source+proxydial+model 共 4 批）/ 功能 bug。审计 agent 全部用 `general-purpose` 冷启动（无继承上下文），避免嵌套 fork 空输出陷阱。
**交叉印证（关键）：**
- **sqlstore ctx 丢弃** — 风格审计、代码质量审计(store+config+auth)、功能 bug 审计三处独立标记，定 HIGH。修复方案一致：贯穿 ctx。
- **sqlstore.go:616 sweep** — 重复审计标记为疑似 bug，功能审计核实后**降级为非 bug**（SQL `Save` 写 `sql.NullTime{Valid: !p.ExpiresAt.IsZero()}`，零值存 NULL；`WHERE expires_at IS NOT NULL AND expires_at < before` 排除零值 → 与 bbolt/mem `IsStale` 删除同一集合）。仅可选可读性改（内联 `IsStale`），**不强制**。
- **v2uri.go:146 ssURI map 迭代非确定** — 上一会话功能审计（被 kill 前）+ 本轮功能审计确认 Medium。影响 ConfigHash/缓存 key/订阅 diff 稳定性。
- **哨兵前缀化（m3）** — `docs/M3_SENTINEL_AUDIT.md` 已决策放弃（16 个 RISKY 哨兵经 writeError 暴露 = API 契约变更，含 2 处文档化契约）。**本计划不再涉及哨兵前缀化。**

---

## Tier 1 — 正确性 bug（必须修，按文件分组以便并行 cherry-pick）

### F1 `internal/store/sqlstore.go`（HIGH + MED）
- **HIGH — ctx 丢弃：** 所有事务方法用 `s.db.BeginTx(context.Background(), nil)`；所有非事务方法用非 Context 的 `s.db.Exec/Query/QueryRow`；tx 内用 `tx.Exec/Query`（无 Context）。传入的 ctx 永不取消在飞 SQL → 请求级 ctx 失效后 SQL 仍跑到完成，graceful shutdown 阻塞。
  - **修复：** `BeginTx(ctx, nil)`；`ExecContext(ctx, ...)` / `QueryContext(ctx, ...)` / `QueryRowContext(ctx, ...)`；tx 内全部 `tx.*Context(ctx, ...)`。覆盖 sqlStore 与 SQLTokenStore 全部方法。
- **MED — SaveUser username 唯一性竞态（:727）：** scan-then-upsert 在一个 tx 内强制 username 唯一，但 schema 无 DB 级 UNIQUE（为可移植性故意）。并发 tx 下两进程可都扫描无冲突、都 upsert 不同 ID 同 username → 都提交。
  - **修复：** tx 内 `SET TRANSACTION ISOLATION LEVEL SERIALIZABLE`（PostgreSQL/MySQL），或 SQLite 天然 SERIALIZABLE（单写者）；或 `SELECT ... FOR UPDATE`（MySQL/PG）；或接受方言 DDL 加唯一索引。**取最可移植方案：** 在 tx 内先 `SELECT 1 FROM users WHERE ...username matches... FOR UPDATE`（方言：sqlite 无 FOR UPDATE 但单写者足够，mysql/pg 支持）。若方言分支过重，退而用 `SERIALIZABLE` 隔离级（三库均支持语义）。由修复 agent 判断最小侵入方案并保证三库语义等价。
- **LOW — BulkSave 回退（:476）：** `BeginTx` 失败回退逐行 `s.db.Exec`，首行失败返回错误但已应用行留下，无索引报告。文档已承认此降级。**可选**：回退路径也贯穿 ctx + 报告已应用行数。本轮**跳过**（文档已承认，非阻塞）。

### F2 `internal/source/v2uri.go`（MED）
- **MED — ssURI map 迭代非确定（:146）：** `for k, v := range t.PluginOpts`（`map[string]any`）构建 SIP003 插件查询串，map 迭代顺序非确定。其他构造器（trojan/vmess/vless/tuic/hy2/anytls）用 `url.Values{}.Encode()` 排序键。
  - **修复：** 将键收集到切片，`sort.Strings(keys)`，然后按序遍历构建 `;` 分隔的 SIP003 串。**注意：** ssURI 用 `;` 分隔的 SIP003 编码（非 `&`/`=`），故手动排序遍历是正确的，不能用 `url.Values`。

### F3 `cmd/astroxy/main.go`（LOW）
- **LOW — newAuditBuffer 文件句柄泄漏（:858）：** `os.OpenFile(path, O_CREATE|O_WRONLY|O_APPEND, 0o644)` 传给 `logbuf.NewWithPersister` 但从不关闭 `f`。进程生命周期泄漏一个 `*os.File`，Windows 上锁定 audit.log 阻止外部轮换。
  - **修复：** 从 `newAuditBuffer` 返回 `io.Closer`（或 `*os.File`），在 `run` 的关闭序列中（logbuf 排空后）`defer f.Close()`。
  - **注意：** 本 agent **只做此小修复**，不做 W5 拆分（W5 是独立大重构批次，见 Tier 3，基于新 tip 重派）。避免同文件两 agent 冲突。

### F4 `internal/auth/auth.go`（LOW ×3）
- **LOW — InvalidateUserSessions 持锁调 DB（:548）：** 持有 `a.mu` 时调用持久化 `sessions.DeleteSessionsByUsername(username)`（SQL token store 内部 `BeginTx(context.Background())`）。慢/挂 DB 时阻塞所有 auth 操作。
  - **修复：** 在内存删除循环后、持久化删除前释放 `a.mu`（复制所需参数到局部变量，Unlock，再调持久化）。
- **LOW — ConstantTimeCompare 空操作（:686）：** `_ = subtle.ConstantTimeCompare(zero[:], zero[:])` 不依赖任何输入，无效。
  - **修复：** 删除该行（或注释说明意图，但实为无效，直接删）。
- **LOW — isLocked 文档矛盾（:590-593）：** 文档说 "Caller must hold failMu" 但方法自己 `a.failMu.Lock(); defer a.failMu.Unlock()`。
  - **修复：** 改文档为 "acquires failMu internally"（或拆出 `isLockedLocked` 供已持锁调用方使用，按实际调用点判断）。

### F5 `internal/api/api.go`（LOW）
- **LOW — bearerToken 切片长度巧合（:781-790）：** `strings.HasPrefix(strings.ToLower(h), "bearer ")` 但切片 `h[len("Bearer "):]`（用 `"Bearer "` 字面长度 7）。若 header 是 `"BEARER xxx"`，`ToLower` 后 HasPrefix 真，但 `h[len("Bearer "):]` 切的是原 `h`（大小写未改），长度恰巧都是 7 字节所以不出错，但逻辑混淆。
  - **修复：** 统一为 `h[len("Bearer "):]`（因 HasPrefix 已确认前缀，大小写无关且长度固定 7），或先 `ToLower` 再切片。取最清晰写法并加注释。

### F6 `internal/api/users.go`（LOW ×2）
- **LOW — isLastEnabledAdmin 用 context.Background()（:454-469）：** 用 `context.Background()` 调 store，且文档误导（说 "and it is this user" 但实际 `enabledAdmins <= 1` 不验证调用者身份）。
  - **修复：** 用请求级 ctx（若有）；修文档使其与 `enabledAdmins <= 1` 逻辑一致。
- **LOW — handleDisable2FA 审计字符串与路由不符（:424）：** 审计字符串 `/api/users/{id}/2fa/disable` 与实际路由 `/disable-2fa` 不符。
  - **修复：** 改审计字符串匹配实际路由。

---

## Tier 2 — 代码质量（低风险高收益：死代码 / 重复实现 / 误导文档 / 魔数）

按文件分组，每组一个 agent，可与 Tier 1 不同文件者并行。

### Q1 `itoa` 家族去重（跨多文件，**合并为一个 agent 串行改**，因涉及同一模式但不同文件——可并行于 Tier 1）
手写 `itoa` 重复实现 `strconv.Itoa`，分布：
- `internal/model/model.go:310` `itoa`
- `internal/clash/clash.go:599` `itoa`
- `internal/importer/importer.go:508` `itoaI`
- `internal/source/helpers.go:41` `jsonInt`（重实现 `strconv.Itoa`）+ `:36` `strconvFormatInt`（无意义间接，仅调 `jsonInt`）
- `internal/entry/service.go:1284` `itoaE`
- `internal/checker/helpers.go:31` `itoaP`
- `internal/checker/checker_test.go:486` `itoaT`
  - **修复：** 全部替换为 `strconv.Itoa`，删除手写 helper，删除 `strconvFormatInt` 间接层（inline `jsonInt` 到调用点后删 `jsonInt`）。**注意：** `helpers.go` 的 `jsonInt` 若有语义差异（如处理 nil/错误）需保留语义，agent 先读实现再判断。

### Q2 死代码删除（跨文件，可合并或按文件并行）
- `internal/metrics/prometheus.go:65` `type statsMu struct{ sync.Mutex }` 声明未用 → 删
- `internal/geo/region.go:56` `init()` 体内 `_ = countryRegion` "Reserved for future" → 删 init
- `internal/entry/rules.go:58` `ruleEngine.Update` 死代码（`Service.UpdateRules` 替换整个 engine）→ 删（确认 `rules_test.go:132` 调用点改为测试 `UpdateRules` 或删测试）
- `internal/entry/sticky_router.go:74` `proxyToRoutingNode` 未用（仅 `stickyNodeToRouting` 在用）→ 删
- `internal/entry/service.go:1459` `nowE` 声称 "tests can override" 但无引用 → 删
- `internal/checker/proxydial_doer.go:199` `unsupported(err)` 未用 → 删
- `internal/routing/p2c.go:245` `compareLatencies` 内 `ab = aa; _ = ab` 死赋值 → 删
- `internal/ipquality/ipquality.go:205` `q.ASN = 0` 紧接 `q.ASN = safeAtoi(...)` 后冗余 → 删内层重赋值
- `internal/model/model.go:385` `ConfigHashOf` "never hit in practice" fallback → 改返回 error 或保留并加注释（agent 判断）
- `internal/sticky/lease.go:628` `DecideStickyLease` 是 `decideStickyLease` 的导出包装 → inline 或删未导出版本

### Q3 误导文档修正（跨文件，低风险）
- `internal/source/subscription.go:155` 注释说 "Fall back to the content-type signal" 但函数只返回 false → 删注释或实现 content-type 检查
- `internal/metrics/metrics.go:57` 注释说 "per-minute buckets" 但 `seriesBucket = time.Hour` → 改 "per-hour buckets"
- `internal/entry/selector.go:90` `leastConnectionsSelector` 文档说 "prefers lowest FailureCount" 但代码比较 `ActiveConnections` → 改文档描述 ActiveConnections

### Q4 重复实现消除
- `internal/ipquality/ip2location.go:504` `compareBytes` 重实现 `bytes.Compare` → 替换为 `bytes.Compare`
- `internal/proxydial/addr.go:48` `splitHostPort` 是 `net.SplitHostPort` 的平凡包装 → inline 或删
- `internal/metrics/prometheus.go:402` `labelSignature` 是 `renderLabels` 的平凡包装 → inline
- `internal/ipquality/ip2location.go:235` `bsearchIPv4Index` / `bsearchIPv6Index` 近重复 → 合并为参数化二分
- `internal/ipquality/updater.go:360` `download` / `downloadIP2` 近重复 → 合并为参数化 helper
- `internal/sticky/bolt_leasestore.go:112` `SaveLeases`/`SaveDirtyLeases` 共享 marshal+put 循环 → 提 `putLeaseLocked`
- `internal/proxydial/anytls.go:287` `Read` 重复 `writeFrame` 的帧解复用逻辑 → 合并为共享帧读写器

### Q5 魔数命名（跨文件，低风险，可合并一个大 agent 或按目录并行）
代表性项（完整列表见各审计报告）：
- `internal/scheduler/scheduler.go`: batchSize=50(:1095)、6h 默认重复(:1394,1400)、concurrency=6(:1370)、quality 阈值 100/30/5(:1407)、subscribe buffer 16(:662)、"_aggregate"(:971)、"manual"(:577,623)
- `internal/entry/service.go`: 13s/4s(:607)、HTTP 响应字面量(:756 等)、"127.0.0.1"/"0.0.0.0"(:1276)、"__astroxy_auth_required__" 哨兵(:1265)→改 bool/struct 字段
- `internal/entry/protocol.go:123`: SOCKS5 字节常量 0x05/0x00/0x01/0x02/0x04/0x07/0x08/0xFF → 命名常量
- `internal/checker/checker.go`: concurrency=10(:213)、batch=50(:280)、3/5 与 2/5 超时分割(:234)、0.001/1024.0(:434)
- `internal/checker/egress.go`: 4096(:76,134)、"ip="/"ip"/"origin"(:156)
- `internal/proxydial/anytls.go`: 15s/50ms(:217)、10s(:183)
- `internal/proxydial/socks4.go:78`: 30s fallback
- `internal/proxydial/vless.go:385`: `x25519ScalarSize=32` 提到包级
- `internal/clash/clash.go:125`: generate_204 URL + 300 间隔
- `internal/importer/importer.go:419`: max=120
- `internal/ipquality/`: 64*1024/1024*1024(prefixset:30)、90s(updater:73)、minHeader=33(ip2location:146)、deferredCloseDelay=30s(ipquality:90, geo:333)
- `internal/geo/mmdb_updater.go:299`: 5 字节后缀
- `internal/sticky/cleaner.go:33`: 13s/4s
- `internal/logbuf/logbuf.go:95`: 1024 persistQueue
- `internal/metrics/metrics.go:282`: hours=24

---

## Tier 3 — God 函数拆分（大重构，回归风险高，单独批次，基于 Tier 1/2 落地后的新 tip）

**策略：** Tier 1/2 cherry-pick 到 main 后，重新验证 tip，再派 Tier 3。每个 god 函数一个 agent，worktree 隔离，独立 cherry-pick。拆分必须保持行为等价 + 现有测试全绿。

- `cmd/astroxy/main.go:102` `run()` ~465 行 → slim main.go / app.go / adapters.go / seed.go / runtime.go；run() 拆为 phase 函数（**W5，已规划**）
- `internal/config/config.go:418-651` `ApplyDefaults` ~230 行 / `:655-798` `Validate` ~145 行 → 拆为 per-section defaulters/validators + 命名常量
- `internal/scheduler/scheduler.go:472` `saveFetched` ~185 行 → 提 `dedupIdx`/`preserveFields`/`computeSkipSet`/`supersedeFilter`/`deleteOrphans`
- `internal/scheduler/scheduler.go:1044` `runCheckWithJob` ~127 行 → 拆 `runCheckStreaming`/`runCheckBatch`/`recordCheckResult`
- `internal/entry/service.go:781` `handleConnection` ~213 行 → 提 `selectNode`/`handleSticky`/`recordOutcome`/`autoRecover`
- `internal/entry/protocol.go:499` `socks5ClientHandshake` ~110 行 / `:116` `socks5HandshakeWithAuth` ~97 行 → 拆 `socks5Greeting`/`socks5Auth`/`socks5Request`/`socks5DrainBind`，共享 helper
- `internal/checker/checker.go:359` `checkOne` ~118 行 → 提 `dialReachability`/`probeConnectivity`/`measureSpeed`/`attributeEgress`/`scoreQuality`
- `internal/proxydial/hysteria2.go:88` `Dial` ~145 行 → 拆 `dialQUIC`+`dialTLS` + cleanup helper
- `internal/proxydial/tuic.go:57` `Dial` ~130 行 → 共享 teardown helper
- `internal/proxydial/vless.go:265` `dialReality` ~100 行 → 拆 ECDH+HKDF+session-id blob+connect
- `internal/proxydial/vmess.go:1` `sealVMessAEADHeader` 忽略 `aes.NewGCM` 错误（`_ =`）→ 处理错误（HIGH 代码质量 + 正确性）
- `internal/source/v2base64.go:509` `parseVmess` ~65 行 → per-field parsing helper
- `internal/ipquality/ipquality.go:158` `Evaluate` ~90 行 → 拆 `evaluateASN`/`evaluateVPN`/`evaluateTor`/`evaluateIP2`
- `internal/clash/clash.go:123` `Generate` ~78 行 → `buildProxies`+`sortAndGroup`+`marshal`
- `internal/importer/importer.go:107` `Import` ~58 行 → `importParse`+`importPersist`
- `internal/geo/mmdb_updater.go:234` `download` ~60 行 → `fetch`+`verify`+`rename`
- `internal/ipquality/ip2location.go:418` `readRowCols` 13-case switch → table-driven
- `internal/sub/proprietary.go:358` `loonNode` ~140 行 / `:68` `surgeNode` / `:227` `quanxNode` → per-scheme helper
- `internal/routing/p2c.go:97` `P2C` ~60 行 draw+score 重复 → 提 `drawTwo`
- `internal/geo/geo.go:148` `ipUnlock` 复杂 TryLock+delete → 提文档化 helper

---

## 派发计划

**批次 1（Tier 1 正确性 bug，6 agent 并行，文件不重叠）：**
- A1 `internal/store/sqlstore.go`（ctx + SaveUser race）
- A2 `internal/source/v2uri.go`（map 排序）
- A3 `cmd/astroxy/main.go`（仅 newAuditBuffer 句柄泄漏，**不**做 W5）
- A4 `internal/auth/auth.go`（持锁 DB + ConstantTimeCompare + isLocked 文档）
- A5 `internal/api/api.go`（bearerToken 切片）
- A6 `internal/api/users.go`（isLastEnabledAdmin ctx + 审计字符串）

**批次 2（Tier 2 低风险质量，文件不重叠者并行，重叠者串行/合并）：**
- B1 itoa 家族（跨文件，单 agent 串行）
- B2 死代码（跨文件，单 agent；与 B1/B3 文件不重叠者可并行）
- B3 误导文档（跨文件）
- B4 重复实现消除（按文件：ip2location、proxydial/addr、metrics/prometheus、ipquality/updater、sticky/bolt_leasestore、proxydial/anytls）
- B5 魔数命名（按目录并行：scheduler、entry、checker、proxydial、ipquality、geo、clash、importer、metrics、logbuf、model）

**批次 3（Tier 3 god 拆分，基于新 tip，每函数一 agent）：**
见上 Tier 3 列表，批次 1/2 落地后重派。

**所有 agent：** `general-purpose` 冷启动；worktree 隔离；启动首步验证 `git rev-parse HEAD == ef9756d`（批次 2/3 用当时新 tip），不符则 abort；commit 带 `git -c user.name="XingLingQAQ" -c user.email="zyc19880217@icloud.com"`；改完跑 `go build ./... && go vet ./... && go test <相关包>` 确保绿；返回 commit hash + 改动摘要。
