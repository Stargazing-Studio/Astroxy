# ProxyPool — 代理池系统蓝图

## 1. 目标
一个 Go 后端的代理池软件，具备：
- **抓取**：定时从网络免费代理源（公开 HTTP/SOCKS 列表页、订阅链接、Telegram 频道等）抓取代理。
- **校验**：对代理做连通性 + 速度 + 匿名度 + 国家/地区 测试。
- **分组**：按 **国家** 和 **速度档位** 分组。
- **生成 Clash 订阅**：按分组生成 Clash YAML 订阅文件（含 selector group）。
- **前端控制台**：美观时尚的 Web UI（Vue3 + Vite + 现代组件库，深色/亮色主题）。
- **测试**：极其详细，每个功能点均有测试覆盖。

## 2. 技术栈
| 层 | 选型 | 理由 |
|---|---|---|
| 后端 | Go 1.26 | 当前已装 |
| HTTP 路由 | `net/http` + `chi` (v5) | 轻量、惯用 |
| 存储 | BoltDB (bbolt) + 可选 SQLite | 单文件嵌入式，无外部依赖 |
| 调度 | 内建 ticker + `time.Ticker` | 简单 |
| 配置 | YAML (gopkg.in/yaml.v3) | 可读 |
| Clash 输出 | 生成 YAML | 兼容 Clash/Mihomo |
| GeoIP | 内嵌 `oschenaus/maxmind`? → 用免费 IP API 或内嵌 GeoLite2 mmdb（离线）。先用在线 ip-api.com 作为后备 + 内嵌 mmdb。 | 国家识别 |
| 前端 | Vue 3 + Vite + TypeScript + UnoCSS/Tailwind + Naive UI | 时尚现代 |
| 测试 | Go `testing` + `net/http/httptest` + `testify`；前端 Vitest | 标准 |
| 构建/运行 | Makefile / `go run` | 一键 |

## 3. 顶层目录
```
ProxyPool/
  cmd/proxypool/main.go          # 入口
  internal/
    config/        # 加载/校验配置
    model/         # Proxy, Group, Health 等结构
    source/        # 抓取源：free-list, subscribe, telegram, raw-clash
    checker/       # 校验：连通/速度/匿名/国家
    geo/           # GeoIP 查询（mmdb + 在线后备）
    store/         # bbolt 存储层 + 查询
    scheduler/     # 定时抓取/校验
    clash/         # 生成 Clash 订阅 YAML
    api/           # REST API（chi）
    web/           # 嵌入前端构建产物（embed.FS）
  web/             # 前端工程（Vue3 + Vite）
  configs/config.yaml
  scripts/
  Makefile
  docs/ARCHITECTURE.md (本文件)
  .gitignore
```

## 4. 数据模型
```go
type Proxy struct {
    ID          string    // host:port:scheme hash
    Host        string
    Port        int
    Scheme      string    // http | https | socks5 | socks4 | ss | vmess ...
    Username    string    // 可选
    Password    string    // 可选
    Source      string    // 来源名
    Country     string    // ISO 国家码
    CountryName string
    Alive       bool
    LatencyMs   int       // 测速往返
    SpeedKBps   float64   // 下载速度
    Anonymity   string    // transparent|anonymous|elite
    LastCheck   time.Time
    LastSeen    time.Time
    CreatedAt   time.Time
    Raw         string    // 原始串（订阅类）
    Tags        []string
}
```
速度档位：`ultrafast(<500ms/快速度)`, `fast`, `medium`, `slow`, `auto(fallback)`。

## 5. 抓取源设计（可插拔 `Source` 接口）
```go
type Source interface {
    Name() string
    Fetch(ctx) ([]RawProxy, error)
}
```
实现：
- `freeproxylist.com`, `geonode`, `proxyscrape`, `the-speed-x`, `clarketm` 等公开列表。
- 通用订阅解析器：消费 Clash YAML / V2Ray base64 订阅 / SS/Socks 列表。
- Telegram 频道源（抓消息里 base64/Clash 订阅链接）。
- 文件源（本地）。

## 6. 校验器
- 并发 worker pool（可配并发数与超时）
- 对每个代理：TCP 探活 → HTTP/SOCKS 握手 → 经代理请求测速 URL（下载 N MB）→ 记延迟/速度
- 匿名度：经代理访问返回头识别 `X-Forwarded-For`/`Via`
- 国家：优先 GeoIP mmdb 离线，缺则在线 ip-api.com

## 7. Clash 订阅生成
- 按 (Country, SpeedTier) 两层分组生成 `proxy-groups`（`select` + `url-test`）
- 输出 YAML，路由 `/api/sub?group=...&format=clash`
- 支持 `selector` 选择国家组、速度组

## 8. API
```
GET  /api/proxies            # 列表/过滤/分页
GET  /api/proxies/:id
POST /api/check              # 手动触发校验
GET  /api/groups
GET  /api/sub                # Clash 订阅
GET  /api/stats              # 统计
GET  /api/config             # 当前配置
PUT  /api/config
WS   /api/ws                 # 实时进度
```

## 9. 前端
- Dashboard：总代理数/存活率/国家分布图/速度分布
- 代理列表：表格 + 筛选 + 一键校验
- 分组视图：国家×速度矩阵
- 订阅管理：复制订阅链接、下载 Clash
- 设置：抓取源开关、定时配置
- 主题切换、响应式

## 10. 测试要求
- 后端：每个包单测；集成测（httptest 启动 API、内存 store）；源解析测（用样例 fixture）；Clash 生成测（golden file）；校验测（本地 httptest 上游 + 代理桩）。
- 前端：Vitest 组件测 + 关键工具函数测。
- 覆盖率目标：后端 ≥ 80%。

## 11. Git 管理
- main 分支保护，特性分支 `feat/*`，bugfix `fix/*`
- Conventional Commits
- 每个 agent 产出后提交
