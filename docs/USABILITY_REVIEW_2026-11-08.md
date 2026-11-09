# 实际使用问题复查与修复

本轮继续检查节点编辑、探测、订阅、配置保存、来源刷新和静态部署。以下结论来自代码、故障回归和隔离实例。修复叠加在上一轮可用性改动上，历史记录见 [AVAILABILITY_FIXES.md](AVAILABILITY_FIXES.md)。

后续的入库、入口与探测队列优化，以及事务、取消和并发关闭修复，见 [性能与运行问题修复](PERFORMANCE_REVIEW_2026-11-08.md)。

前后端契约、任务结果恢复、诊断统计和来源身份迁移的后续修复，见 [前后端功能契约复查](FRONTEND_BACKEND_REVIEW_2026-11-09.md)。

## 已修复的使用问题

| 问题及影响 | 修复后的行为 | 主要回归位置 |
| --- | --- | --- |
| 修改节点地址、协议或凭据后，旧健康状态继续生效 | 连接配置变更清除旧探测、出口评分和退避；保留人工禁用、人工黑名单及来源信息 | `internal/api/usability_review_test.go` |
| 重复新增或编辑到已有身份，覆盖其他节点或来源 | 返回 `409`，保留原记录 | `internal/api/usability_review_test.go`、`internal/store/source_update_test.go` |
| 先截取节点再过滤客户端格式，导致有可用节点却输出空订阅 | 订阅和分发先筛选可导出节点，再排序、限量；流量头只统计实际输出 | `internal/api/usability_review_test.go` |
| HTTP、SOCKS 分享链接破坏 IPv6 或含空格的凭据；节点名与 Clash 组名冲突 | 使用 URL 与端口编码；保留生成组及内置名称 | `internal/sub/standard_uri_test.go`、`internal/clash/name_collision_test.go` |
| 部分保存设置会清空其他字段；旧保存 hook 晚执行可回滚新配置 | 按当前配置合并提交字段；持久化和热应用串行执行 | `internal/api/usability_review_test.go` |
| 点击重新应用或再次保存后，重启提示消失，但监听器未切换 | 与本次进程启动配置比较，跨页面刷新保留提示；健康接口报告实际运行模式 | `internal/api/usability_review_test.go`、设置页状态测试 |
| 后端允许端口 `0`，设置页拒绝保存；合法长周期、超时也被前端范围限制拦截 | `0` 可关闭入口，检查周期与超时接受正整数秒；小数不再截断保存 | 设置页状态测试 |
| 重定向可判为健康；出口变化后沿用旧 IP 评分 | 拒绝非成功响应；出口变化清理旧评分，国家变化同步区域 | `internal/checker/usability_review_test.go` |
| 少量成功探测长时间不回写；关闭 GeoIP 仍进入无用解析 | 每 250 ms 或达到批量大小时回写；禁用 GeoIP 时传空 resolver | `internal/checker/usability_review_test.go` |
| HTTPS 和 SOCKS5 的 TLS 选项只存储，实际拨号不遵循 | HTTPS 使用 SNI、证书校验和 ALPN 配置；SOCKS5 可先建立 TLS | `internal/proxydial/tls_proxy_test.go` |
| 来源“自动识别”实际按普通列表解析，抓到 Clash 或 Base64 却没有节点 | 统一识别 Clash、Base64、GeoNode JSON、分享链接和普通列表；非空无效订阅返回错误 | `internal/source/usability_review_test.go` |
| GeoNode 字符串端口解析失败，`protocols` 被忽略，多个协议丢失 | 接受数字及字符串端口；逐协议保留节点并去重，兼容旧 `type` | `internal/source/usability_review_test.go` |
| 抓取回写覆盖并发禁用或恢复已删除来源；同名来源混算质量 | 存储事务合并运行字段，节点携带 `SourceID`；入库前重读来源状态 | `internal/scheduler/source_update_test.go`、存储原子更新测试 |
| SQLite 并发来源更新出现 `SQLITE_BUSY` | 默认使用立即写事务，避免读快照升级写锁失败；尊重显式事务设置 | `internal/store/source_update_test.go` |
| 自动刷新启动时关闭后无法动态开启；缩短周期仍要等待旧周期结束 | 配置更新唤醒运行循环，立即重建变化的定时器 | `internal/scheduler/live_schedule_test.go` |
| 来源独立刷新周期只用于展示；重复刷新争抢下载资源 | 按各来源到期时间执行；空周期继承全局设置；重叠请求共享同一来源任务，统一限制 6 个来源并发 | `internal/scheduler/live_schedule_test.go` |
| 删除全部来源后，重启从配置重新导入；恢复空备份后也会出现 | 来源初始化状态独立持久化，首次导入原子完成；恢复空列表后仍保持为空 | `internal/store/source_init_test.go`、`cmd/astroxy/main_test.go` |
| 来源禁用状态缺少前端映射，页面崩溃；未评估质量显示为差 | 补齐禁用、未评估状态，禁用刷新操作 | `web/components/sources/source-card.spec.tsx` |
| 空刷新结果缺少 `count` 时被当成开始；同名卡片互相影响；随机百分比误导用户 | 按事件类型结束刷新，按来源 ID 归属；显示实际忙碌状态 | 来源卡片和 WebSocket 测试 |
| 深链接统一回退登录页；Windows 导出的 Next 预取文件请求失败 | 优先服务真实导出页面；兼容 Windows 分段文件路径 | `internal/api/spa_test.go` |
| IP 质量库显式空下载列表被默认源覆盖 | 区分省略与空列表；`[]` 关闭对应下载，保存重载后保留 | `internal/config/migration_defaults_test.go` |

## 刷新和配置的当前含义

`auto_refresh=false` 暂停周期抓取。手动刷新及独立的启动刷新策略仍有效。每个来源可指定 `refreshInterval`；空值继承 `refresh_interval_h`，后者为 `0` 时继承 `scheduler.fetch_interval_s`。来源页新增时默认选择“跟随全局设置”。API 创建时省略该字段仍保留历史的 `6h` 默认值。

关闭启动刷新时，首轮周期从进程启动时刻计算；随后从刷新完成时刻计算。调度器和来源列表使用相同规则计算 `nextRefresh`。停用自动刷新或来源时，来源列表不再显示一个仍在倒数的刷新时间。

单来源刷新及 `/api/fetch` 等待本轮完成，失败返回错误；成功来源的结果仍保留。`/api/sources/refresh-all` 立即返回任务 ID，逐源完成经事件上报。同一来源的并发请求等待同一任务并返回相同任务 ID。

端口、绑定地址、模式、GeoIP 和指标开关仍需重启进程。重新应用配置只处理可动态更新的字段。自动刷新、检查周期和探测超时可动态更新。

## 验证证据

- 后端全量 `go test ./... -count=1` 通过，包含 23 个有测试的包；`go build ./...`、`go vet ./...` 和嵌入前端的构建通过。
- 前端 58 项测试、TypeScript 检查和 Next.js 生产构建通过。来源卡片测试覆盖禁用状态、同名归属、空结果完成和错误恢复；设置页覆盖零端口、长周期、长超时和小数拒绝。
- 内存、bbolt 和 SQLite 验证来源原子更新、身份冲突、删除、初始化及备份恢复。bbolt 和 SQLite 还实际关闭并重开数据库，验证删除后的空列表。
- Camoufox 在隔离数据库中验证登录、设置深链接、零端口保存、待重启提示持续性、禁用来源创建和全局周期保存。一天检查周期下保存成功，自动刷新开关可即时保存且无需重启。删除全部来源后，保留配置种子再重启，来源列表仍为空。Windows 实际导出文件的 Next 预取请求返回 `200`。
- Windows 本机缺少 C 编译器，未执行 `-race`；CI 配置已扩展至来源、存储和主程序。MySQL、PostgreSQL 的实库集成测试需连接相应数据库，当前未执行。

Go 测试事件保存在本地 `artifacts/usability-final-results-2026-11-08.jsonl`。隔离实例与数据库位于 `artifacts/usability-final-preview-2026-11-08/`，均为忽略的测试产物。

## 部署和剩余边界

重新构建并重启服务后，运行一次来源刷新和节点检查。旧去重逻辑已丢失的节点需要重新抓取。新增的来源初始化标记会接管已有非空来源列表；旧版本已删空且没有初始化标记的数据库，首次升级仍无法区分新库与人工清空，可将配置种子也设为空。

`preferred_regions`、`geoip_database` 和多端口范围仍只有存储行为。2026-11-09 的后续修复已将来源改名和 URL 变更的节点归属迁移纳入同一事务，见 [前后端契约复查](FRONTEND_BACKEND_REVIEW_2026-11-09.md)。旧节点缺少来源 ID 且来源同名时，质量统计保持未知。

已有来源的独立周期保留原值，包括旧版本配置种子留下的 `6h`。需要使用全局周期时，在来源页选择“跟随全局设置”。

真实外部代理的协议互操作及部署前后的同源可用率尚未实测。浏览器截图仅得到工具侧文件路径，未完成像素检查；移动视口工具返回成功后，实际窗口尺寸未改变，因此没有宣称完成移动端视觉验收。
