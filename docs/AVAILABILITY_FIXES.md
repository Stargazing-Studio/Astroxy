# 代理可用性修复记录

后续功能和使用问题的修复见 [2026-11-08 复查记录](USABILITY_REVIEW_2026-11-08.md)，包含来源周期调度、设置状态、格式解析和静态部署问题。下文保留第一轮验证结果。

## 已修复的原因

本次修复覆盖节点入库、测活、调度、入口和分发。节点能建立 TCP 连接、最近一次测活成功、当前可供客户端使用，分别对应不同状态。服务池只接收健康结果未过期且生命周期允许使用的节点。

| 原因 | 修复后的行为 | 主要位置 |
| --- | --- | --- |
| 同端口按协议优先级去重，可能丢掉真正可用的协议 | 协议、端点、凭据和传输共同参与去重；同一配置只保留一条 | `internal/model/model.go`、`internal/scheduler/scheduler.go` |
| 测活和入口采用不同握手方式 | Probe、Measure、Egress、入口共用 `proxydial`；HTTP 使用 CONNECT，HTTPS 上游先校验 TLS | `internal/proxydial/tunnel.go`、`internal/checker/proxydial_doer.go` |
| 备用目标沿用已经耗尽的超时，错误页面也可能判为健康 | 每个目标独立限时，禁止自动重定向；非 2xx 失败，204 端点只接受 204 | `internal/checker/checker.go` |
| 全池扫描阻塞已存活节点的后续检查 | 扫描期间仍按周期复查存活节点，所有检查共用并发上限 | `internal/scheduler/scheduler.go`、`internal/checker/checker.go` |
| 失败节点反复消耗工作线程，旧健康结果长期进入服务池 | 失败检查指数退避，最长 1 小时；健康结果独立到期，过期后退出默认服务池 | `internal/model/model.go`、`internal/api/sub.go`、`internal/api/distribute.go` |
| 自动隔离无法可靠恢复，或成功请求解除人工封禁 | 自动隔离冷却 5 分钟后，必须重新探测成功；人工黑名单由显式启用解除 | `cmd/astroxy/main.go`、`internal/api/nodes.go` |
| 恢复后保留旧失败连击，下一次失败立即再次隔离 | 调度和手动探测恢复时均重置转发连续失败计数 | `internal/scheduler/scheduler.go`、`internal/api/nodes.go` |
| 客户端断开或隧道业务错误造成重试、隔离甚至重放数据 | 只在连接未建立且未传输数据时重试；业务隧道错误直接结束 | `internal/entry/service.go` |
| VLESS 地址排列、类型编号和响应头处理错误 | 使用端口在前的 VLESS 地址格式，正确区分 IPv4、域名和 IPv6，读取并剥离响应头 | `internal/proxydial/vless.go` |
| VMess 分块格式、密钥派生和响应读取时机错误 | 使用普通长度前缀与独立载荷 AEAD，修正 ChaCha20 密钥派生，响应头在首次读取时验证 | `internal/proxydial/vmess.go` |
| 不支持的传输进入本地选择器后才失败 | 自动检查和入口提前检查能力；外部客户端导出使用独立能力判断 | `internal/proxydial/proxydial.go` |
| `refresh_interval_h=0` 被默认值覆盖，实际抓取周期变成 6 小时 | `0` 保留并回退到 `scheduler.fetch_interval_s`；示例配置每 600 秒抓取 | `internal/config/config.go` |
| 测活回写覆盖人工修改、恢复已删除节点 | 共享写锁，重读当前记录，只合并健康字段，丢弃配置变更和过时探测结果 | `internal/scheduler/scheduler.go`、`internal/api/nodes.go` |
| 抓取量被当成源质量；无 checker 的刷新也计数成功 | 源质量按已检查节点的健康比例计算；未检查为 `unknown`，无 checker 时 `refreshed=0` | `internal/scheduler/scheduler.go`、`internal/api/distribute.go` |
| 独立 API 地址把 WebSocket 拼成 `/api/api/ws`，连接失败直接清除会话 | REST 和 WebSocket 共用路径规则；握手失败先通过 REST 验证会话，只有 401 才注销 | `web/lib/api.ts` |

## 默认运行规则

默认使用 Cloudflare HTTPS 204 探测，备用目标为 Gstatic HTTPS 204 和百度 HTTPS。204 没有下载体，跳过测速，速度值为 0。配置的 `checker.timeout_s` 用于派生各阶段预算；多个备用目标各有独立预算，整节点耗时可以超过单个目标预算。

健康结果有效期为 `max(15 分钟, 2 × 检查周期)`。节点源 TTL 控制记录保留时间，重新抓取只续期源 TTL。人工启用会解除黑名单并清除退避；已有健康结果仍需满足有效期要求。

自动检查跳过禁用、人工黑名单、隔离冷却中的节点和不支持的传输。手动全池检查可以跳过普通失败退避，但保留上述限制。显式单节点探测可用于诊断人工封禁节点，成功不会解除人工封禁。

## 验证与使用

回归测试覆盖跨协议保留、备用超时、取消回写、错误状态和门户页、扫描期间复查、共享并发、退避与冷却恢复、健康结果过期、人工状态保留和隧道数据不重放。协议测试覆盖 VLESS 三种地址的实际拨号与响应，以及服务器收到首段业务数据后才回复的 VMess 交互。

复查命令：

```powershell
go test ./...
go build ./...
go vet ./...
cd web
npm run typecheck
npm test
npm run build
```

Windows 本机没有可用的 C 编译器，未运行 `-race`。CI 已配置 auth、checker、scheduler、entry 和 API 的竞态检查。

后端全量测试、构建和 `go vet` 均通过。前端 44 项测试、TypeScript 检查和生产构建通过。Camoufox 已验证独立 API 地址下的登录、仪表盘和设置页，设置未修改时保存按钮禁用。

协议格式参考 [VLESS 编码实现](https://github.com/XTLS/Xray-core/blob/main/proxy/vless/encoding/encoding.go)、[VMess 编码实现](https://github.com/XTLS/Xray-core/blob/main/proxy/vmess/encoding/client.go)和 [ChaCha20 密钥派生实现](https://github.com/v2fly/v2ray-core/blob/master/proxy/vmess/encoding/auth.go)。本地回环测试验证了修复路径；真实外部 SS、VMess、VLESS、Trojan、HY2、AnyTLS 和 TUIC 服务端的互操作仍需部署环境验证。

重新构建并重启实例后，运行一次抓取和全池检查。现有数据库中已因旧去重规则丢失的协议，需要从原始源重新抓取。实际可用率还取决于公开代理源质量，当前没有部署前后的同源实测比例。
