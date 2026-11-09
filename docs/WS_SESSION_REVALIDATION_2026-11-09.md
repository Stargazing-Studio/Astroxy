# WebSocket 会话与前后端一致性

## 已修复

- 连接只在升级时鉴权，账号撤销后仍持续收取数据。现在推送前复核，空闲每 15 秒复核，到期单独关闭。
- 角色变化后 UI 权限未同步。关闭码触发 AuthProvider 刷新，临时故障保留令牌，恢复连接后重新确认权限。
- 旧 socket 的迟到回调干扰新连接。按对象与 token 校验，跨标签页切换和退出时关闭旧连接。
- 自动重连耗尽后静默停止。顶部提供持久提示和手动重连，操作同时刷新 REST 数据，连接恢复后移除提示。恢复时单独校验身份，覆盖自动和手动重连。
- 断线后流量卡片保留旧速率。连接暂停时清空 WS 速率，恢复 `/stats` 回退，收到新样本后再显示实时速率。
- 事件总线关闭后仍接受订阅，接收方无法结束。关闭后的订阅立即返回已关闭通道，不占用订阅记录。
- 旧 cookie 覆盖 WS 显式 token。仅 `/api/ws` 调整优先级，显式无效令牌不回退。
- 旧调度通道把未检查节点计入不可用。统一为 `unhealthy = max(0, done - healthy)`。
- 旧调度通道遗漏来源名称、ID 和抓取数量。补齐 `source`、`sourceId` 和 `fetch.done.count`，包括零节点结果。

## 校验成本

`go test ./internal/api -run '^$' -bench BenchmarkWebSocketSessionValidation -benchmem -count=3`，Windows amd64，Xeon Gold 6148，本地合成账号与会话：

| 存储 | 耗时范围 | 分配 |
|---|---:|---:|
| 内存 | 5.8–6.6 µs/op | 688 B，7 次 |
| SQLite | 0.33–0.36 ms/op | 4.4 KiB，84–85 次 |

每条消息、每条连接均会产生校验成本。这里测量的是新增校验开销，不是吞吐提升；远程数据库需要部署负载验证。原始数据见 `artifacts/ws-session-benchmark-2026-11-09.txt`。

## 验证

真实 TCP WebSocket 回归覆盖事件总线、旧调度通道、过期、空闲撤销、共享 SQLite 跨实例撤销、停用、改密、删除、角色变化、存储故障和 query/cookie 冲突。前端覆盖旧回调、账号切换、401/403 退出、503 保留、恢复权限及重连耗尽后的操作。

全量 Go 检查通过 23 个有测试的包（`artifacts/ws-full-final-2026-11-09.jsonl`）。随后事件总线关闭和旧调度字段修复再次运行 API、eventbus 全包（`artifacts/ws-final-contract-tests-2026-11-09.jsonl`）。前端全量 161 项通过（`artifacts/ws-complete-frontend-2026-11-09.json`）；设置页在默认 5 秒限时下曾超时，本次命令使用 `--testTimeout=20000`，未修改断言。TypeScript、Next 生产构建、Go vet 与 dist 构建通过，最终产物为 `bin/astroxy.exe`。

Camoufox 真实页面验证登录、跨标签页身份替换、operator 降为 viewer 后探测按钮禁用，以及账号停用后清除令牌并进入会话过期页。独立浏览器 WS 收到权限变化关闭码 `4003`。顶部提示通过注入断线通知验证文本、元素边界和重连操作；重连耗尽由单元测试模拟。截图仅保存在工具端，未完成像素检查。

首次测试配置把 SQLite `dsn` 留空，导致新测试数据库落到默认 `data/astroxy.db`。已确认文件创建于本次验证、仅含测试管理员且无节点和来源；主文件及 WAL/SHM 已完整归档至 `artifacts/ws-preview-2026-11-09/initial-default-db/`，未删除。后续验证显式指定隔离 DSN，工作目录也限定在测试目录；服务与浏览器已关闭。

本地未运行 race；真实 MySQL/PostgreSQL 和公网代理互操作仍需对应环境验收。两步登录 challenge 与限流仍为进程内状态，多实例部署仍需粘性路由。
