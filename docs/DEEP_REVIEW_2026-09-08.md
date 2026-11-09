# Astroxy 深度审查报告

本文件保留初次审查的基线问题和复现记录。当前实现与后续修复见 [可用性记录](AVAILABILITY_FIXES.md)、[使用问题复查](USABILITY_REVIEW_2026-11-08.md)、[性能复查](PERFORMANCE_REVIEW_2026-11-08.md) 和 [前后端契约复查](FRONTEND_BACKEND_REVIEW_2026-11-09.md)。下文“未修复”和初次验证结果只描述历史基线。

审查基线：`160175b27702a148a1d4cc132e7f5520e3a53e4f`，`main`，2026-09-06 至 2026-09-08。审查对象为当前工作区代码、README、架构/API/SDK 文档、历史审计记录和构建部署文件。

发现共 38 项：17 项 P1、21 项 P2。P1 表示应优先修复的权限、数据完整性、关键功能或可用性问题；P2 表示功能设计、使用流程、兼容性和工程验证问题。本次没有足够依据判定 P0。测试通过不代表这些集成行为正确。

> **复核记录（2026-09-14）**：本报告 38 项发现已针对基线 `160175b` 独立重新验证 —— **37 项确认，1 项（R36）实质成立但引用有误，0 项被否定**。下方各项的发现内容与结论不变。

## 勘误（引用行号校正，2026-09-14）

以下引用经独立复核后更正。原报告正文中的位置文字**保持原样**以保留审查痕迹，阅读时请以下表为准：

| 编号 | 报告原引用 | 更正后 |
| --- | --- | --- |
| R16 | `sqlstore.go:795` | `sqlstore.go:796`（`SET TRANSACTION ISOLATION LEVEL SERIALIZABLE` 的 `tx.ExecContext` 调用处） |
| R17 | `source.go:71` | `source.go:73`（共享 `http.Client` 字面量 `safeHTTPFetcher`；:71 是注释行） |
| R22 | `service.go:816` | `service.go:823`（`sticky.DecideStickyLease` 调用） |
| R23 | `p2c.go:197` | `p2c.go:200`（`resolveLatency` 内 `lat.Lookup`）；sticky 透传 `sticky_router.go:106` → `sticky_router.go:108`（`wrapP2C`） |
| R31 | `entry_keys.go:102` | `entry_keys.go:103`（密钥写入 `writeFile` 调用） |
| R36 | `settings/page.tsx:243` | :243 实为无关的 `isLoading` 状态。角色 gate 缺失应看 imports 区 `settings/page.tsx:1-57`（未引入 `useAuth`/`isAdmin`）；entry-keys 403 被吞掉见 `settings/page.tsx:329` 的 `.catch()` |
| R37 | `package.json:10`；`next.config.mjs:8` | `package.json:9`（`"lint": "eslint ."`）；`next.config.mjs:9`（`ignoreBuildErrors: true`） |
| R38 | `API_CONTRACT.md:355` 声明空值=公开 | **该引用有误**：`API_CONTRACT.md:355` 实际已正确记录 fail-closed。真正过期的文档是 `docs/SDK.md:110`/`:402` 与 `docs/ARCHITECTURE.md:251`/`:273`（本次已同步修正） |

## 1. 优先处理清单

| 编号 | 级别 | 问题 | 证据 |
| --- | --- | --- | --- |
| R01 | P1 | 已启用 2FA 的管理员仍可通过无用户名登录绕过 2FA | 隔离测试复现 |
| R02 | P1 | viewer 可通过普通配置接口读取入口 API Key | 隔离测试复现 |
| R03 | P1 | 脱敏导出会把内存中的真实 API Key 改成 `<redacted>` | 隔离测试复现 |
| R04 | P1 | 用户降权后，旧会话继续持有原权限 | 隔离测试复现 |
| R05 | P1 | 禁用用户后，旧 2FA challenge 仍可换取新会话 | 隔离测试复现 |
| R06 | P1 | 已吊销会话可被并发读取重新放回缓存 | 确定性时序测试复现 |
| R07 | P1 | 重复创建用户名会覆盖账户，绕过最后管理员保护 | 隔离测试复现 |
| R08 | P1 | 源管理 CRUD 未同步真实抓取管理器 | 真实 Manager 集成测试复现 |
| R09 | P1 | 测活回写覆盖禁用操作，并恢复已删除节点 | 确定性时序测试复现 |
| R10 | P1 | 不同凭据节点通过去重后，仍因主键相同互相覆盖 | 隔离测试复现 |
| R11 | P1 | TCP 前置检查让仅开放 UDP 的 HY2/TUIC 无法测活 | 协议分派测试复现 |
| R12 | P1 | HTTP 407 认证失败也会被标记为健康 | 本机 HTTP 服务复现 |
| R13 | P1 | HTTPS 上游收到明文 CONNECT，没有 TLS 握手 | 本机管道字节测试复现 |
| R14 | P1 | 入站握手无截止时间，取消服务无法解除阻塞 | 本机管道测试复现 |
| R15 | P1 | 普通 JSON 被当作合法备份，恢复时清空数据库 | 临时 SQLite 数据库复现 |
| R16 | P1 | MySQL 建表和事务隔离设置不符合驱动/服务端语义 | 静态确认，未连接 MySQL |
| R17 | P1 | 源超时配置未接入，请求可无限阻塞整轮抓取 | 静态调用链确认 |

## 2. P1 详细发现

### R01. 无用户名登录绕过受管账户的 2FA、禁用和口令轮换

位置：[handlers.go](D:/Project/Astroxy/internal/api/handlers.go:155)、[auth.go](D:/Project/Astroxy/internal/auth/auth.go:308)、[main.go](D:/Project/Astroxy/cmd/astroxy/main.go:226)。

启用 admin 的 TOTP 后，带用户名登录返回 challenge；省略 `username`、提交相同 bootstrap 口令却直接返回管理员 token。此分支不查询受管 admin 的禁用状态、2FA 或新密码。用户管理页修改 admin 密码也不会修改 `auth.password`，因而原 bootstrap 口令仍可登录。默认登录页还允许用户名为空。

这是两套管理员认证长期并存的设计缺陷。建议完成首次管理员初始化后关闭 bootstrap 登录，或让无用户名入口解析到同一受管账户；明确提供一次性的初始化/恢复机制。验证：`TestReviewBootstrapBypassesManaged2FA`。

### R02. 普通配置读取绕过 API Key 的权限保护

位置：[config_dto.go](D:/Project/Astroxy/internal/api/config_dto.go:36)、[settings.go](D:/Project/Astroxy/internal/config/settings.go:118)、[api.go](D:/Project/Astroxy/internal/api/api.go:694)。

`GET /api/entry/keys` 对 viewer/operator 返回 403，但 `GET /api/config` 对其开放，`ToSettings` 原样返回 `entryAPIKeys[].key`。测试中 viewer 得到完整测试密钥，可以随后以分发凭据使用它。隐藏前端字段无法解决 API 泄露。

建议普通 Settings DTO 不含密钥明文，由专门的受权端点返回。还需统一密钥写入权限：当前 RBAC 的 mutation 分支把 `/api/entry/keys` 作为 operator 操作，与 README 的 admin-only 描述不一致。验证：`TestReviewConfigReadLeaksKeys`。

### R03. 只读的脱敏导出污染运行配置

位置：[config_dto.go](D:/Project/Astroxy/internal/api/config_dto.go:157)、[config_dto.go](D:/Project/Astroxy/internal/api/config_dto.go:286)。

导出先浅拷贝 `cfg := *s.cfg`，其 `Entry.APIKeys` 与原配置共享切片底层数组。脱敏循环会把运行配置中的真实 key 改成 `<redacted>`。测试在一次 GET 后读到被替换的值；后续保存设置、创建密钥或 reload 会进一步将占位符持久化并加载到入口，导致原客户端认证失效，甚至把公开占位符变成可接受凭据。

建议深拷贝所有将被改写的引用字段，或单独构造导出 DTO，并加入“导出前后配置和有效凭据完全不变”的回归断言。验证：`TestReviewExportMustNotMutateConfig`。

### R04. 降权不会撤销旧会话权限

位置：[users.go](D:/Project/Astroxy/internal/api/users.go:222)、[api.go](D:/Project/Astroxy/internal/api/api.go:643)。

`handleUserUpdate` 仅在 disabled=true 时吊销会话；middleware 始终使用 token 中保存的角色。将 operator 降为 viewer 后，旧 token 仍成功创建节点，返回 201。admin 降权同样保留旧管理权限，直到会话自然到期。

建议权限降低时吊销会话和 challenge，或对每次请求验证账户的权限版本。验证：`TestReviewRoleDemotionRevokesOldAuthority`。

### R05. 禁用用户仍可完成旧 2FA challenge

位置：[handlers.go](D:/Project/Astroxy/internal/api/handlers.go:267)、[handlers.go](D:/Project/Astroxy/internal/api/handlers.go:291)、[handlers.go](D:/Project/Astroxy/internal/api/handlers.go:369)。

第二阶段重新读取 User，却没有检查 `Disabled`、账户版本或密码轮换时间，签发会话时还使用 challenge 中的旧 role。用户先取得 challenge，再被禁用并吊销会话，仍能提交正确 TOTP 得到新的管理员会话。密码轮换、降权也没有撤销此类待完成凭据。

建议账户安全状态变化时撤销 challenge，第二阶段检查当前账户状态并使用当前角色。验证：`TestReviewDisabledUserCannotFinishChallenge`。

### R06. 会话吊销与缓存回填存在竞态

位置：[auth.go](D:/Project/Astroxy/internal/auth/auth.go:495)、[auth.go](D:/Project/Astroxy/internal/auth/auth.go:517)、[auth.go](D:/Project/Astroxy/internal/auth/auth.go:549)。

`SessionFor` 在锁外读持久层，之后直接将结果写回缓存。若持久层读取发生在吊销之前，而缓存写入发生在吊销之后，已删除的 token 会重新进入内存，后续请求无需再查数据库。`InvalidateSession` 持锁删除也不能阻止之前已开始的查询回填；按用户名吊销还有更大的回填窗口。

建议使用 revocation generation/tombstone 校验回填版本，或将验证和失效设计为真正的原子操作。确定性测试控制了读出、吊销、回填的顺序，复现缓存中重新出现 token。验证：`TestReviewRevokedSessionCannotReenterCache`。

另一个独立的注销缺口位于 [handlers.go](D:/Project/Astroxy/internal/api/handlers.go:380)：`handleLogout` 只提取 Bearer，而 middleware 还接受 session Cookie 和 query token。只带 Cookie 调用注销返回 200，但原 token 仍通过 Validate；清除 Cookie 不等于吊销服务端会话。应使用与认证一致的 `tokenFromRequest`。验证：`TestReviewCookieLogoutRevokesToken`。

### R07. 重复创建账户会覆盖旧账户和 2FA

位置：[users.go](D:/Project/Astroxy/internal/api/users.go:155)、[store.go](D:/Project/Astroxy/internal/store/store.go:535)。

创建接口根据 username 生成固定 ID，然后调用允许 upsert 的 `SaveUser`。同名创建不会返回冲突，而会覆盖角色、密码、2FA secret、备份码、创建时间。以唯一 admin 的名字创建 viewer 返回 201，原 admin 被改为 viewer，TOTP 同时消失；此路径没有最后管理员守卫，也没有会话吊销。

建议在存储层提供原子 create-if-absent 语义并返回 409，账户更新继续走独立的受保护接口。验证：`TestReviewDuplicateCreateMustNotReplaceLastAdmin`。

### R08. 源管理与实际抓取配置脱节

位置：[sources.go](D:/Project/Astroxy/internal/api/sources.go:104)、[sources.go](D:/Project/Astroxy/internal/api/sources.go:171)、[source.go](D:/Project/Astroxy/internal/source/source.go:186)、[scheduler.go](D:/Project/Astroxy/internal/scheduler/scheduler.go:1295)。

API 只更新 source store，重建 Manager 却读取未变化的 `cfg.Sources`。新建源不进入定时抓取；手动刷新仍交给 Manager 按 ID 查询，因此也返回 source not found。更新 URL、禁用、删除已有源同样不改变定时抓取集合；重启还会依据 YAML 再次 seed 被删除的配置源。

这使 Sources 页的核心 CRUD 无法兑现。建议统一源配置的唯一事实来源，CRUD、启动恢复、定时抓取和手动刷新全部读取同一集合；同时验证解析格式和源类型的映射。验证：`TestReviewSourceCRUDUpdatesManager` 的 create/disable 分支。

### R09. 长时间测活回写覆盖操作员的新操作

位置：[scheduler.go](D:/Project/Astroxy/internal/scheduler/scheduler.go:1054)、[scheduler.go](D:/Project/Astroxy/internal/scheduler/scheduler.go:1110)、[nodes.go](D:/Project/Astroxy/internal/api/nodes.go:304)。

测活读取完整 Proxy 快照，完成后整条 BulkSave/Save。期间执行禁用、黑名单、改名、修改凭据、刷新 TTL 或删除，旧快照都会覆盖新状态；删除过的 ID 还会被 upsert 恢复。测试分别复现禁用被撤销和删除节点复活。scheduler 的 `saveMu` 仅保护 fetch 之间，不保护测活与 API 的交错写入。

建议仅更新健康检查拥有的字段，并加入版本校验、删除标记或原子 update-if-exists；配置已改变时丢弃旧探测结果。验证：`TestReviewCheckMustNotUndoOperatorChanges`。

### R10. ConfigHash 去重与存储主键不一致

位置：[model.go](D:/Project/Astroxy/internal/model/model.go:311)、[scheduler.go](D:/Project/Astroxy/internal/scheduler/scheduler.go:355)、[scheduler.go](D:/Project/Astroxy/internal/scheduler/scheduler.go:426)。

去重按包含凭据/传输的 ConfigHash 区分节点，但 ProxyID 仍只取 host、port、scheme。同一 SS 地址的两个不同密码经过 dedup 保留两条，入库后却只剩最后一条。单独测试 hash 或 dedup 无法发现存储覆盖。导入和手动创建也使用同一旧主键定义。

建议统一节点身份规则并规划旧 ID 的迁移，连同租约、指标和引用一起处理；回归测试必须覆盖解析到入库全链路。验证：`TestReviewCredentialVariantsSurvivePersistence`。

### R11. QUIC 节点被 TCP 前置检查误杀

位置：[checker.go](D:/Project/Astroxy/internal/checker/checker.go:391)。

所有协议先 `DialContext(..., "tcp", ...)`，失败立即返回。Hysteria2/TUIC 的代理服务可以只监听 UDP，同端口没有 TCP 并不表示不可用。这样的节点永远到不了已有的 QUIC 协议探测。分派测试中 TCP 被拒绝时，两种协议的 Prober 调用次数均为 0。

建议按协议选择可达性预检，QUIC 使用自身握手结果判断存活。该问题的控制流已复现，但未以真实外部 HY2/TUIC 服务做兼容性认证。验证：`TestReviewUDPProtocolsReachProtocolProbe`。

### R12. 代理返回 407 仍判定健康

位置：[checker.go](D:/Project/Astroxy/internal/checker/checker.go:662)、[proxydial_doer.go](D:/Project/Astroxy/internal/checker/proxydial_doer.go:76)。

两个 Probe 路径均不判断 HTTP 响应状态，收到可解析的 HTTP response 就视为连通。测试本机假代理只返回 `407 Proxy Authentication Required`，Checker 仍标记 Alive=true。403/502、拦截页和门户页也可能造成类似误判，污染可用池；测速还会把错误页当下载数据。

建议给探测目标定义明确的成功状态/内容条件，代理认证或网关错误必须失败；区别“代理可连接”和“目标已可达”。验证：`TestReviewAuthenticationFailureMustNotBeHealthy`。

### R13. HTTPS 上游转发缺少 TLS

位置：[protocol.go](D:/Project/Astroxy/internal/entry/protocol.go:424)。

`https` 与 `http` 共用裸 TCP CONNECT 分支，没有先 `tls.Client`/Handshake。字节测试中 HTTPS 节点收到的首字节是 `0x43`（C），而不是 TLS handshake record 的 `0x16`。真正的 TLS 代理无法使用；若节点带用户名密码，Proxy-Authorization 也会以明文发送。Checker 使用 https proxy URL，与入口转发语义不一致。

建议 HTTPS 上游先建立并验证 TLS，再发送 CONNECT，并用本机 TLS proxy 测试完整链路。验证：`TestReviewHTTPSUpstreamBeginsWithTLS`。

### R14. 入站握手阻塞无法被停止操作打断

位置：[service.go](D:/Project/Astroxy/internal/entry/service.go:1065)、[service.go](D:/Project/Astroxy/internal/entry/service.go:1187)、[service.go](D:/Project/Astroxy/internal/entry/service.go:614)。

接入 socket 后直接读取 HTTP/SOCKS 握手，没有 read deadline，也没有在 ctx 取消时关闭 client。客户端只连接而不发送完整握手即可无限占用 handler；Stop 关闭 listener 后等待这些 handler，进程优雅退出也会卡住。测试取消 ctx 后读取仍阻塞，只有关闭客户端 socket 才返回。

建议设置入站握手截止时间和头部大小上限，追踪活动连接，并在取消/排空超时后关闭它们。另需让 pipe 的写操作和 ctx 取消也有退出路径。验证：`TestReviewCancelledEntryHandshakeMustReturn`。

### R15. 无关 JSON 文件可被当作空快照恢复

位置：[sqlstore.go](D:/Project/Astroxy/internal/store/sqlstore.go:1048)。

Restore 只检查 JSON 能否反序列化，没有格式标识、版本或必需字段校验；缺失 maps 自动补为空，再 DELETE 四张表。测试上传 `{"description":"not an Astroxy backup"}` 被接受，既有节点被清空。错误文件上传因此会造成数据丢失，而不是 400。内存后端有同样行为；bbolt 恢复也应验证自身 bucket 结构，而不仅是 bbolt 文件可打开。

建议增加快照 envelope/version、必需集合和主键/记录一致性校验，在进入写事务前拒绝不属于 Astroxy 的文件。验证：`TestReviewRestoreRejectsUnrelatedJSON` 使用临时 SQLite 文件。

### R16. MySQL 后端的基础 SQL 不可用

位置：[sqlstore.go](D:/Project/Astroxy/internal/store/sqlstore.go:330)、[sqlstore.go](D:/Project/Astroxy/internal/store/sqlstore.go:795)。

四表都使用 `id TEXT PRIMARY KEY`。MySQL 不接受没有索引长度的 TEXT 主键，空库初始化会失败。即使手动修复 schema，`SaveUser` 在 BeginTx 后执行 `SET TRANSACTION ISOLATION LEVEL SERIALIZABLE`；MySQL 的该形式作用于下一事务，不能在已经开始的事务中设置，通常返回 1568。

建议 MySQL 使用有界 VARCHAR 主键，并通过 `BeginTx` 的 `TxOptions.Isolation` 设置隔离级别。当前 SQL 测试主要以 SQLite 执行，无法发现这些方言问题。本项为静态 SQL/驱动语义确认，未连接或操作用户的 MySQL 实例。

### R17. 抓取源没有实际生效的超时

位置：[source.go](D:/Project/Astroxy/internal/source/source.go:71)、[source.go](D:/Project/Astroxy/internal/source/source.go:213)、[main.go](D:/Project/Astroxy/cmd/astroxy/main.go:61)。

`SourceConfig.TimeoutS` 被默认填充，但 build source 时未传入；共享 HTTP client 没有 Timeout，源适配器也不创建 deadline。定时抓取使用长生命周期 ctx，而 multiFetcher 顺序访问所有源。某源接受连接后一直不结束响应，就能卡住本轮所有后续源和之后的定时抓取；64 MiB 大小上限不能限制不再发送数据的连接。

建议每源使用独立 timeout context，限定 header/body 时间并给整轮任务设置预算。已沿配置、构造器、适配器、HTTP client 和调度调用链静态确认。

## 3. P2 详细发现

### R18. “重新加载成功”不代表监听器或认证配置已应用

位置：[config_dto.go](D:/Project/Astroxy/internal/api/config_dto.go:110)、[main.go](D:/Project/Astroxy/cmd/astroxy/main.go:408)、[settings/page.tsx](D:/Project/Astroxy/web/app/(protected)/settings/page.tsx:663)。

reload 只再次执行 onSave；hook 不 Stop/Start listener、不切换运行模式、不更新 Authenticator/subToken。UI 却清除 requiresReload 并提示成功。导入新 sub_token 后，旧 token 仍被接受、新 token 被拒绝；完整进程重启才应用，这是 import 响应本来就声明的限制。缺陷是 reload API/UI 承诺了它没有执行的应用动作。

建议区分“热应用”和“必须重启进程”，保留 pending-restart 状态；若保留重载按钮，就真正执行受控重启并报告失败。测试 `TestReviewSubTokenImportRevokesOldToken` 用于证明持久配置和运行认证快照分离，不能单凭 import 的 reloadRequired=true 把它描述为未声明的热更新承诺。

### R19. 多个设置项只有存储字段，没有运行实现

位置：[settings.go](D:/Project/Astroxy/internal/config/settings.go:136)、[config.go](D:/Project/Astroxy/internal/config/config.go:810)、[main.go](D:/Project/Astroxy/cmd/astroxy/main.go:238)、[service.go](D:/Project/Astroxy/internal/entry/service.go:543)。

| 设置 | 实际行为 |
| --- | --- |
| autoRefresh / refreshInterval | 定时抓取始终启动，间隔读取 scheduler.fetch_interval_s；refresh_interval_h 不参与调度 |
| EnableGeoIP / GeoIPDatabase / PreferredRegions | 没有接入 resolver 构造和候选选择，开关/数据库选项/偏好改变不影响运行 |
| EnableMetrics | metrics 和公开 metrics endpoint 始终构造/注册 |
| HealthCheckTimeout | 修改后只更新 cfg，已创建 Checker 的 timeout 不变，响应却可能 requiresReload=false |
| EnableMultiPort / PortRange | Start 仅建立 HTTPPort/SOCKSPort 两个 listener，没有遍历端口范围 |

建议逐项接入实际消费者并验证效果，未支持的项在 UI 中标为不可用。静态全引用搜索确认；不能用 Settings 往返测试代替生效测试。

### R20. refresh_on_startup=false 仍立即抓取和测活

位置：[scheduler.go](D:/Project/Astroxy/internal/scheduler/scheduler.go:788)。

false 分支启动两个 goroutine，立即 runFetch/runCheck；true 分支则顺序执行。该布尔实际上只改变并发顺序，无法关闭启动刷新。测试关闭该选项且把 ticker 设为一小时，启动后仍各执行一次。建议 false 分支只启动定时循环，修改现有依赖立即执行的测试。验证：`TestReviewRefreshOnStartupFalseDoesNotFetch`。

### R21. 每次重新抓取都会丢失已测得的 EgressIP

位置：[scheduler.go](D:/Project/Astroxy/internal/scheduler/scheduler.go:582)、[importer.go](D:/Project/Astroxy/internal/importer/importer.go:175)。

状态保留块复制了国家、评分、流量等字段，却遗漏 EgressIP。测试重新抓取同一节点后出口 IP 从已知值变为空。租约同 IP 轮换、IP 负载均衡和带租约的 TTL 保留都依赖它；手动重新导入的复制块也遗漏。建议明确各模块字段所有权，保留匹配配置的出口身份；真实配置改变时有意识地失效相关数据。验证：`TestReviewFetchPreservesEgressIP`。

### R22. 连接重试绕过 sticky 的同 IP 轮换

位置：[service.go](D:/Project/Astroxy/internal/entry/service.go:816)、[service.go](D:/Project/Astroxy/internal/entry/service.go:919)。

初选使用 DecideStickyLease，失败后的重试直接用普通 Selector 从全池挑选，既不优先同 EgressIP，也不更新账户 lease。连接可能从 IP A 切到 B，而租约仍指向 A；下一连接再次访问失败节点。建议将失败反馈、同 IP 轮换和 lease 更新接入实际 Forward 重试。现有 sticky_e2e 测试直接调用租约表，未覆盖这条 Service 链路；本项为静态设计确认。

### R23. 延迟感知路由没有节点维度，采样还是连接总时长

位置：[p2c.go](D:/Project/Astroxy/internal/routing/p2c.go:197)、[sticky_router.go](D:/Project/Astroxy/internal/entry/sticky_router.go:106)、[service.go](D:/Project/Astroxy/internal/entry/service.go:983)。

所有节点共享同一 domain→latency 表，Lookup 不带 nodeID。某域名一旦有记录，两个候选读到完全相同的延迟，prefer-low-latency 退化为随机；balanced 只剩 IP load 的区分。采样时点在 Forward 返回后，测到的是整个隧道生存时间，长连接不能代表握手/首字节延迟。

建议按 nodeID/domain 或 egressIP/domain 存样本，明确定义握手或 TTFB 指标，并测不同节点访问同域名时的选择结果。静态公式与调用链确认。

### R24. 默认订阅仍下发已禁用或已拉黑节点

位置：[sub.go](D:/Project/Astroxy/internal/api/sub.go:128)、[clash.go](D:/Project/Astroxy/internal/clash/clash.go:158)。

默认仅按 Alive 过滤；禁用/拉黑不会清除 Alive。因此两种状态仍进入 plain 等订阅，Clash 生成器也只检查 Alive。测试中两个被停用节点都被导出。分发端点却明确排除它们。

这是已复现的行为和需要统一的产品语义：建议默认所有出口均排除禁用/黑名单；若确实只禁止入口转发，UI 必须明确标注作用范围，另设显式 include-inactive 导出。验证：`TestReviewSubscriptionExcludesDisabledAndBlacklisted`。

### R25. 分发请求的 count 和 round-robin 语义不成立

位置：[distribute.go](D:/Project/Astroxy/internal/api/distribute.go:159)。

重复对未移除的 candidates 调用单节点选择器，再去重。least-latency/least-connections 每次选择同一节点，所以 count=2、total=2 仍只返回 1 个；random/weighted 也可能不足额。每请求重建 round-robin 游标则令默认 count=1 长期只取排序后的首节点。

建议无放回选择直到满足数量，定义并实现跨请求游标或改名为确定性前 N。验证：`TestReviewDistributeCountMustSelectDistinctNodes`；游标重置为静态确认。

### R26. 分发模式错误地复用入口转发能力过滤

位置：[distribute.go](D:/Project/Astroxy/internal/api/distribute.go:141)、[proxydial.go](D:/Project/Astroxy/internal/proxydial/proxydial.go:124)。

外部客户端自行使用节点，却因 Astroxy 入口不转发某协议而排除所有 VLESS/HY2/AnyTLS/TUIC。即使测试中 VLESS 已 Alive/Enabled，distributor 的 plain 输出仍为空。文档目前也写了此过滤，但它与“客户端消费节点”的产品定位冲突，属于设计问题。

建议拆分“可测活”“本机可转发”“目标客户端/格式可导出”能力，分发按目标格式过滤。验证：`TestReviewDistributeMustIncludeClientSupportedVLESS`。

### R27. 重试换节点后 active counter 失衡

位置：[service.go](D:/Project/Astroxy/internal/entry/service.go:869)、[service.go](D:/Project/Astroxy/internal/entry/service.go:930)。

defer 参数在注册时捕获初始 node.ID；从 A 切换 B 时立即减 A 加 B，返回时仍减 A。测试 A=-1、B=1。least-connections 使用该计数，会持续偏向错误节点并高估重试目标负载。

建议用闭包读取最终活动节点，或为每次 attempt 独立配对 Inc/Dec；失败、取消、成功路径都要配平。验证：`TestReviewRetryBalancesActiveCounters`。

### R28. 上游 CONNECT 响应缓冲区吞掉首段业务数据

位置：[protocol.go](D:/Project/Astroxy/internal/entry/protocol.go:471)。

readHTTPConnectReply 创建 bufio.Reader，读完响应头后直接丢弃。若 200 响应头和服务端先发数据同包到达，后者已被预读但永远不传给 pipe。测试尾随 payload 完全消失；SSH/SMTP 等服务端先发协议可能挂起。建议返回共享 reader/包装后的 conn，像入站 drainConn 一样保留预读数据。验证：`TestReviewHTTPConnectPreservesEarlyServerPayload`。

### R29. 快速改变筛选条件时不会发新请求

位置：[use-fetch.ts](D:/Project/Astroxy/web/hooks/use-fetch.ts:58)、[use-fetch.ts](D:/Project/Astroxy/web/hooks/use-fetch.ts:132)。

deps 改变使 effect 清理旧请求，但 inFlightRef 未清空；新 run 看到旧 promise 就返回。旧响应因 aborted 被丢弃，新查询没有发出，且 cleanup 会清掉 polling，而其依赖未变时不会重启。测试从 old 切到 new 后 fetcher 只有一次调用。

建议按查询 key 管理请求、使用 generation 判断过时响应；新条件必须发新请求，polling 生命周期不能被另一个 effect 无条件清理。验证：前端 review 筛选测试。

### R30. 前端错误地把 session 校验当公开请求

位置：[api.ts](D:/Project/Astroxy/web/lib/api.ts:54)、[auth-context.tsx](D:/Project/Astroxy/web/lib/auth-context.tsx:115)。

`auth/session` 被 isPublic 判定，不带 localStorage Bearer，收到 401 也不 clearSession。auth-context catch 又以本地 token 未过期为依据显示已登录。只靠 Bearer 的分离部署不能正确恢复身份，吊销后的 session 也会暂时显示为有效。同源 cookie 往往掩盖缺陷。

建议 session 始终带凭据，401 明确退出，仅网络不可达可进入显式离线状态。验证：前端 session 头部和 session 401 两项测试。

### R31. Docker 默认只读配置使管理操作失败

位置：[docker-compose.yml](D:/Project/Astroxy/docker-compose.yml:39)、[config_dto.go](D:/Project/Astroxy/internal/api/config_dto.go:79)、[entry_keys.go](D:/Project/Astroxy/internal/api/entry_keys.go:102)。

配置以 `:ro` 挂载，设置保存、配置导入、API Key 创建/删除都必须写该文件。按默认 Compose 部署后这些按钮会返回 500。建议选择可写的运行配置卷，或提供可写覆盖层；若产品选择只读配置模式，前端应显示只读并隐藏保存。静态部署确认，未运行 Docker。

### R32. Docker 映射入口端口，但容器内部只监听 loopback

位置：[configs/config.yaml](D:/Project/Astroxy/configs/config.yaml:326)、[service.go](D:/Project/Astroxy/internal/entry/service.go:1272)、[docker-compose.yml](D:/Project/Astroxy/docker-compose.yml:32)。

默认 allow_lan=false 强制服务绑定容器内部 127.0.0.1。Docker 的发布端口流量送到容器网络接口，不会送到容器 loopback，因而宿主机访问发布的 8081/1080 也不能使用代理。外部发布为宿主机 127.0.0.1 与容器内绑定是两件事。

建议容器专用配置内部 bind=0.0.0.0、allow_lan=true，同时保持宿主机 loopback 发布及入口鉴权。静态网络配置确认。

### R33. 设置加载失败后仍显示可编辑默认值

位置：[settings/page.tsx](D:/Project/Astroxy/web/app/(protected)/settings/page.tsx:149)、[settings/page.tsx](D:/Project/Astroxy/web/app/(protected)/settings/page.tsx:295)。

初始表单填入本地默认配置；GET 失败只发 toast，finally 结束 loading，页面继续呈现这些默认值。用户以为读到真实设置，修改一个字段后全量 PUT，可覆盖实际端口、策略和调度。浏览器在无后端的本机页面上也显示了这套默认表单。

建议首次加载失败展示阻断错误和重试，成功取得 baseline 前禁用编辑/保存。已有数据情况下可标记陈旧数据而不是伪装为最新配置。

### R34. 在线状态是固定文案，与真实健康无关

位置：[app-sidebar.tsx](D:/Project/Astroxy/web/components/app-sidebar.tsx:99)、[page.tsx](D:/Project/Astroxy/web/app/page.tsx:413)。

侧栏固定显示 System Online，登录页固定显示 Backend connected，均不依赖健康请求。浏览器仅启动 Next、无 Go API 时仍显示在线，且顶部另有断连状态，造成互相矛盾的诊断。建议统一健康状态来源，区分连接中、可用、不可达和排空。

### R35. 设置控件缺乏可访问的字段名称

位置：[settings/page.tsx](D:/Project/Astroxy/web/app/(protected)/settings/page.tsx:122)、[settings/page.tsx](D:/Project/Astroxy/web/app/(protected)/settings/page.tsx:916)。

SettingRow 的 label 不含 htmlFor，子 Input/Switch/SelectTrigger 没有对应 id、aria-label 或 aria-labelledby。实际 DOM 中 21 个可见主设置输入/选择/开关没有 label 关联，部分选择框仅有当前值可读，无法说明字段用途。影响屏幕阅读器和语音操作，涉及 WCAG 1.3.1、3.3.2、4.1.2。

建议为每个字段建立稳定 id 和 label/description/error 关联，补充键盘及可访问名称检查。此项有 DOM 与代码证据；没有据此声称所有视口或全部 WCAG 项均已审计。

### R36. 设置页未按角色限制操作，错误被表现成空状态

位置：[settings/page.tsx](D:/Project/Astroxy/web/app/(protected)/settings/page.tsx:243)、[settings/page.tsx](D:/Project/Astroxy/web/app/(protected)/settings/page.tsx:320)。

设置页未使用 useAuth/isAdmin 来限制备份、导入、导出和密钥管理；API Key GET 的 403 被吞掉，显示“没有配置密钥”。只读用户还能编辑并尝试保存，最终才被 API 拒绝。后台 RBAC 不应移除，但前端应区分无权限、未配置、加载失败，按角色隐藏或禁用操作。

本项为使用流程问题，不等于这些被后端拒绝的按钮能越权。浏览器无身份情况下同样显示了启用的 Export with secrets/Backup 控件，代码确认页面没有角色 gate。

### R37. 前端构建检查未形成有效质量门禁

位置：[next.config.mjs](D:/Project/Astroxy/web/next.config.mjs:8)、[package.json](D:/Project/Astroxy/web/package.json:10)、[diagnostics/page.tsx](D:/Project/Astroxy/web/app/(protected)/diagnostics/page.tsx:163)、[page.tsx](D:/Project/Astroxy/web/app/page.tsx:103)。

独立 tsc 检查失败：诊断页 Promise.allSettled 映射丢失元组类型带来 5 处错误，登录结果联合类型没有正确收窄带来 2 处错误。Next 的 ignoreBuildErrors=true 将这些问题隐藏。`npm run lint` 调用未安装的 eslint，直接失败；原有 Vitest 只有 16 项，未覆盖页面/Hook 集成。

另外，本环境生产 build 因 Google Fonts 请求失败而中断，是外部构建依赖限制，不能冒充应用代码编译错误。建议启用独立 typecheck/lint CI、恢复有效 ESLint 配置，并使字体构建不依赖实时外网下载。

### R38. 默认订阅不可用，README 和配置注释却声明公开可用

位置：[configs/config.yaml](D:/Project/Astroxy/configs/config.yaml:319)、[sub.go](D:/Project/Astroxy/internal/api/sub.go:120)、[API_CONTRACT.md](D:/Project/Astroxy/docs/API_CONTRACT.md:355)。

默认 sub_token 为空，代码 fail-closed 返回 401；README 和配置注释仍称空值代表公开订阅，订阅页还会构造无 token 的下载链接。新用户照快速开始部署后无法正常订阅。Settings DTO 也没有直接配置 sub_token 的字段。

建议保留 fail-closed，但在初始化流程生成/设置 token，未配置时显示明确状态；同步 README、SDK、配置注释与 API 契约。历史审计文档包含已经修复或已过期的定位，应标明基线和完成状态，避免当作现状使用。

## 4. 验证记录与限制

| 检查 | 结果 |
| --- | --- |
| 原有 `go test ./...` | 全部通过 |
| `go vet ./...` | 通过 |
| 原有 `npm test` | 2 个文件、16 项测试通过 |
| 独立 TypeScript 检查 | 7 处错误，见 R37 |
| `npm run lint` | eslint 命令不存在 |
| `npm run build` | Google Fonts 的 JetBrains Mono 下载失败，未完成生产构建 |
| `go test -race ...` | 环境 CGO 未启用，未执行；未声称通过竞态检测 |
| 临时审查用例 | 24 个 Go 测试函数和 3 个前端测试，各自至少一个预期断言失败，验证上述具体行为 |
| 浏览器 | 只通过 jshook MCP 调用 Camoufox，访问本机隔离 Next 页面 |
| 数据范围 | 内存 store、临时 SQLite、net.Pipe、本机 httptest；未修改真实业务数据库或运行配置 |

浏览器的 init script 与 viewport 设置虽然返回成功，但实际未应用；模拟数据没有成功注入，页面处于无 Go 后端的状态。最终只采用实际观察到的错误状态、静态默认表单、固定在线提示和 DOM label 证据。实际窗口宽度仍为 1616，因此移动端布局不作结论。页面截图是开发态，不能替代成功生产构建后的 UI 验证。

没有连接真实 MySQL/PostgreSQL，没有运行 Docker，没有用真实外部 VMess/VLESS/Reality/HY2/TUIC 服务验证完整互操作。相关协议手写实现仍需独立标准服务端和互操作测试；现有 loopback/self-test 不能证明与外部实现兼容。DNS 重绑定、并发多实例会话失效、备份一致性与备份上传边界仍值得后续专门验证，本报告未将未复现的推测计入 38 项。

临时审查测试已从正常源码目录移除，副本以 `.txt` 扩展名归档在 [repro](D:/Project/Astroxy/artifacts/review-2026-09-07/repro)，不会被正常 `go test ./...` 或 Vitest 搜索到。归档保留原目录结构和测试名称；需要重跑时，在隔离 checkout 中去掉 `.txt` 放回对应路径，Go 运行 `go test ./internal/api ./internal/auth ./internal/checker ./internal/entry ./internal/scheduler ./internal/store -run '^TestReview' -count=1 -v`，前端运行对应 `zz_review_20260907.spec.ts`。这些测试表达预期正确行为，在本基线下故意失败，不应直接作为已通过测试提交。

## 5. 设计与测试改进顺序

1. 收敛认证：统一 bootstrap/RBAC 身份，补齐 key 读取边界、账户变更失效、challenge 失效和缓存回填原子性。
2. 稳定数据所有权：统一 node identity，源 CRUD 使用同一来源，探测只更新自身字段，防止删除复活和凭据覆盖。
3. 修正探测与转发：协议对应的可达性检查、HTTP 成功语义、HTTPS TLS、握手取消及缓冲区保留。
4. 完成设置生效链路：区分已保存/已热应用/待进程重启，让 UI、健康接口与监听器状态一致。
5. 将已复现用例改成正式回归测试，覆盖 Router 到真实 Manager/Store 的集成；增加 MySQL/PostgreSQL/Docker 与独立协议端点测试。
6. 前端先修复 useFetch、认证重建、错误状态和角色控制，再完善可访问名称与移动端验证。可用 `/impeccable harden`、`/impeccable audit` 辅助，最后才做 `/impeccable polish`。

从代码看，现有工程已有可用基础：依赖注入较完整，bbolt/SQLite 基础测试能运行，配置持久化失败多数会显式返回错误，入口目标过滤、密码哈希和 2FA 两阶段流程均已建立。主要缺口在模块衔接、并发更新和运行配置一致性，而不是缺少更多抽象。

前端技术审查暂定：可访问性 1/4、性能/请求状态管理 2/4、主题代码一致性 3/4、实现完整性 1/4；响应式未评分。由于移动端和生产构建未完成，不给出误导性的总分或完整 WCAG 通过结论。

本次仅新增报告和本地审查证据，没有修复生产代码、提交 commit、推送代码或更改实际部署。
