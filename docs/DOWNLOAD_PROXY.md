# 通过 Clash 下载来源和数据库

Astroxy 默认跟随代理环境变量；Windows 上未设置代理环境变量时，读取当前运行用户的系统代理。Clash 开启“系统代理”后，无需放行 Fake-IP 网段，也无需把来源域名改成 IP 地址。

## 网页设置

在“设置 → 出站访问 → 下载代理”选择：

| 模式 | 行为 |
|---|---|
| 自动 / 系统代理 | 优先使用 HTTP_PROXY、HTTPS_PROXY、ALL_PROXY（兼容小写），再使用 Windows 当前用户的手动系统代理。支持 NO_PROXY 和 Windows 代理排除列表。没有代理时直连 |
| 直连 | 不读取系统代理或环境代理，仍通过本地出站地址校验 |
| 自定义代理 | 使用明确填写的 HTTP、HTTPS、SOCKS5 或 SOCKS5H 地址，例如 `http://127.0.0.1:7890`；由管理员保存 |

此设置覆盖来源抓取、GeoIP 下载及在线查询、IP 质量数据库下载。统一入口、代理节点拨测、多地区探测机和公共订阅合并的出站规则保持独立。

网页修改模式或地址后需重启。自动模式每次请求重新读取系统设置，因此在 Astroxy 启动后再开启或关闭 Clash 系统代理，后续下载也会跟随；已在途的请求按原线路完成。环境变量由启动进程继承，改变外部终端的环境变量后需重新启动 Astroxy。

Linux 和容器默认读取环境变量，不读取桌面系统设置。容器中的 `127.0.0.1` 指向容器自身；连接宿主机代理时应使用容器可达地址。Windows 服务账户的系统代理可能不同于登录桌面的账户，服务部署可以填写自定义地址。PAC 脚本不执行；仅有 PAC 地址时，自动模式会提示填写明确的下载代理地址。

YAML 示例：

```yaml
outbound:
    fetch_proxy: "" # 自动；也可填写 direct 或代理 URL
    proxy_allowed_cidrs: []
    fetch_allowed_cidrs: []
```

自定义地址不保存认证信息。若上游需要认证，可通过启动环境的代理变量提供；避免把含凭据的环境变量写入共享脚本或日志。

## Fake-IP 与出站保护

Clash 的 Fake-IP DNS 可将公网域名映射到 `198.18.*`。旧版抓取客户端始终直连，既不读取 Windows 系统代理，也没有配置 Transport.Proxy，随后将 Fake-IP 作为保留地址拦截。

走代理时，Astroxy 只连接选中的可信代理，将原目标域名交给代理解析。源站 HTTPS 仍校验证书。私网、回环、保留网段的 IP 字面量，以及 localhost、单标签和常见内网名称仍受限制，重定向也经过相同检查。域名最终解析到的地址由可信代理决定，因此代理侧需要管理其可访问的网络。直连路径继续校验并固定实际解析地址。

代理不可连接时直接返回错误，不回退直连；NO_PROXY 或系统排除项则明确选择直连，仍受原地址校验。下载代理不要填写 Astroxy 自己的统一入口，以免形成依赖循环。

代理行为依据：[Go HTTP Transport](https://pkg.go.dev/net/http#Transport)、[Mihomo DNS 配置](https://wiki.metacubex.one/en/config/dns/)、[Windows 系统代理](https://learn.microsoft.com/en-us/windows/win32/winhttp/setting-wininet-proxy-configurations-in-winhttp)。

## 2026-11-23 至 24 日验证记录

同一台机器、同一 GitHub 来源，直连因 `198.18.0.8` 被拒绝；自动读取 Clash 系统代理和明确指定 `http://127.0.0.1:7890` 均下载成功，得到 436 字节、解析 21 条记录。随后在隔离控制台点击来源刷新，实际入库 21 个节点；VPN 数据列表请求也返回 HTTP 200。该结果证明来源抓取恢复，不代表这些代理全部可用。

回归覆盖 HTTP 转发、HTTPS CONNECT 与证书验证、SOCKS5 域名传递、代理切换、NO_PROXY、Windows 协议映射与排除项、无直连回退、私网与元数据地址重定向拦截，以及设置保存、权限和重启提示。记录位于 `artifacts/clash-fetch-2026-11-23/`。


本轮后端 6 个受影响包测试、Go vet、前端 43 项相关测试的有效回归、TypeScript 和 Next 生产构建通过。新增选择器标签缺失曾导致一个权限测试失败，修复后 3 项代理相关回归通过，其余 40 项有效结果沿用。网页验证包含模式切换、地址保存、重启提示和来源刷新。


修复版 `bin/astroxy-clash-fetch.exe`（`0.2.1-dev-clash-fetch`）已在 `http://127.0.0.1:8090/` 启动，沿用原配置和数据，默认自动模式读取正在运行的 Clash。启动后质量数据库 VPN 列表成功载入 11,121 个网段。升级前数据备份和旧程序启动脚本位于 `artifacts/clash-fetch-2026-11-23/deployment/`。


正式实例启动后的指标显示：28 个启用来源中，26 个刷新成功，2 个因上游 HTTP 404 失败（barabama-nodefree、barabama-yudou66）。本轮来源抓取未再出现 Fake-IP 地址拦截；部分数据库请求仍有上游 EOF 或 404，已有本地数据库保留。原始指标为 `deployment/metrics.txt`。隔离测试实例和浏览器已关闭，8090 修复版保持运行。
