# 代理连接与客户端交付回归

## 真实 TCP 测试找到三类使用故障

新增测试先在原实现上失败，记录为 `artifacts/stream-lifecycle-before-2026-11-17.jsonl`。修复后相同场景通过：

| 场景 | 原行为 | 当前行为 |
|---|---|---|
| 上游发送结束标志后，客户端等待 EOF 再回传确认 | 入口包装层没有 `CloseWrite`，客户端等到超时 | HTTP、SOCKS5 的代理和直连路径均传递半关闭，反向确认继续到达上游 |
| 一个方向写失败，另一个方向没有发送数据 | 失败方向退出，另一个方向继续占用到空闲超时 | 记录第一个错误并关闭两端，释放阻塞读取 |
| 长时间单向下载，随后客户端发送数据 | 上传方向因没有读取到数据而超时，后续上传丢失 | 任一方向有数据均刷新读取空闲期限，上传仍可用 |

干净 EOF 只关闭对应写半边，错误、空闲到期和取消才关闭两端。写阻塞仍受写入期限限制。已有隧道不重放业务数据，也不会因为传输结束触发节点自动隔离。

旧空闲测试使用自制 `io.Pipe` 包装器，错误地假定 `net.Pipe` 不支持期限，并且内部读取 goroutine 无法可靠释放。替换为标准 `net.Pipe`，验证真实期限与停止行为，删除该测试专用包装器。

## 把已选代理交给客户端

分发页新增“使用勾选代理”。用户勾选表格行后，可预览、复制和下载这些代理的原始分享链接。链接直接来自后端 `uri`，保留协议、凭据和传输配置，不会再请求随机选取一批。

界面分列健康链接、非健康节点和无分享链接节点数量。复测期间固定勾选范围并禁用链接操作；复测后的失败节点从健康链接中排除。获取新一批节点后清空旧选择。“下载匹配节点”仍按条件重新选取，界面解释两种操作的区别。

勾选链接使用当前表格快照，并不宣称复制时重新验证。结果较旧时可先复测。分享链接可能包含凭据，页面只在用户展开时显示，不写入浏览器持久存储。

订阅和勾选链接的剪贴板请求失败时，选择对应原文并提示手动复制。订阅条件改变后清除旧链接的复制状态。离开分发页面时取消读取和下载，迟到响应不会再触发文件下载；已经提交的复测继续运行，页面不会误报为已取消。

## 同类项目参考

- [sing-box URLTest](https://sing-box.sagernet.org/configuration/outbound/urltest)将切换出站时是否中断已有连接作为独立设置。本轮据此优先验证已有连接连续性，保留 Astroxy 的“建立后不重试”契约。
- [Zashboard](https://github.com/Zephyruso/zashboard)提供连接信息复制和节点快捷测速。本轮采用就地使用选中代理、复测后直接更新的操作方式；保留可见按钮和键盘操作，不只依赖右键。
- [ProxyMesh 控制台指南](https://docs.proxymesh.com/article/90-dashboard-tour-how-to)将代理地址、可用状态和配置入口放在使用流程中。本轮明确展示当前选中链接与重新分配的区别，减少拿到另一批代理的意外。
- [Mihomo URL-test](https://wiki.metacubex.one/en/config/proxy-groups/url-test)使用切换容差控制选点变化。当前没有足够对照证据支持修改 Astroxy 的默认选点策略，因此保留原策略。

## 验证范围

全量 Go 的 24 个有测试包通过，1743 条测试通过事件（含子测试），无失败。4 项环境跳过分别为官方 IP2Proxy 样本、MySQL、PostgreSQL 和 TUIC UDP 关闭检查。前端单次完整运行 217 项全部通过，使用 2 个 worker、15 秒单测试超时，未削弱断言。TypeScript、受影响 Go 包 vet、Next.js 和嵌入二进制构建通过。

新增回归覆盖半关闭四种入口组合、错误释放、单向活动、勾选范围、非健康及缺失链接排除、分享链接完整内容、复制失败手动恢复、离页下载取消，以及复测后结果更新。记录：

- `artifacts/stream-lifecycle-after-2026-11-17.jsonl`
- `artifacts/proxy-use-all-tests-2026-11-17.jsonl`
- `artifacts/proxy-use-all-web-tests-2026-11-17.json`

Windows 本地未运行 race；CI 包含入口与并发相关包。以上结果来自可控本地测试，不代表公网代理成功率提升。

## 11 月 19 日：目标解析故障与页面反馈

新增回归先复现 9 个失败场景：解析错误被当成权限拒绝、空地址结果继续转发，以及 HTTP、SOCKS5、直连校验没有解析期限。修复后 HTTP 解析失败和空结果返回 502，超时返回 504；SOCKS5 返回 0x04。私网和混合公私网解析仍返回 403 / 0x02，且不会拨号或累计代理失败。SOCKS5 码含义依据 [RFC 1928 第 6 节](https://www.rfc-editor.org/rfc/rfc1928.txt)。

每次目标校验使用配置的 `HandshakeTimeout` 限制解析等待；代理建立阶段仍使用原有的独立重试总预算。此修复没有改变本地 DNS 校验策略，本地无法解析但远端可解析的域名仍需后续受控解析方案。

浏览器 实际操作确认：勾选后生成精确的 fixture URI，没有额外分配请求；拒绝剪贴板后，文本获得焦点并全选；下载按钮生成的 Blob 与当前链接一致。停止本地测试代理并复测，节点变为不可用，分享文本清空，复制与下载禁用。记录为 `artifacts/regional-preview-2026-11-17/use-browser-evidence.json`；下载内容通过浏览器内 Blob 读取验证，未读取浏览器下载目录。

验收同时发现并修复两个反馈问题：表格摘要误把原候选数称为可用数，复制失败提示在链接改变后仍然显示。摘要改为显示、健康、勾选三项；复测完成提示独立报告已测和健康数。复制反馈绑定请求时的文本，迟到的成功或失败不影响另一组链接。

最终产物经 `build.ps1 -SkipWeb` 同步静态资源并重新嵌入后，再次通过 浏览器 验收：同一行由 `1 shown · 1 healthy · 1 checked` 变为 `1 shown · 0 healthy · 1 checked`，旧手动复制提示消失，空链接操作禁用。记录为 `artifacts/regional-preview-2026-11-17/use-browser-final-2026-11-19.json`。已取得并检查 1696×969 桌面视口的整页截图，分享文本、摘要及操作按钮无重叠或截断：`artifacts/screenshots/distribute-verified-2026-11-19.jpg`。视口切换工具未能操作当前 浏览器 会话，移动端视觉验收仍待完成。

对应记录：

- `artifacts/target-resolution-before-2026-11-19.jsonl` 与 `target-resolution-after-2026-11-19.jsonl`：相同 DNS 场景修复前后对照，修复后 13 个子场景通过。
- `artifacts/target-resolution-package-tests-2026-11-19.jsonl`：entry、proxydial、api 三包通过，705 条测试通过事件，1 项 TUIC 环境跳过。
- `artifacts/distribute-state-before-2026-11-19.json` 与 `distribute-state-after-2026-11-19.json`：3 项界面回归先失败；修复后分发和订阅 24 项通过。

TypeScript、相关 Go vet、Next.js 生产构建和嵌入构建通过，`bin/astroxy.exe` 已包含修复。此前 24 包及 217 项前端全量记录仍保留；本次只重跑受影响范围。
