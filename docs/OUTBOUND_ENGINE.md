# 配置外部协议核心

在中心主机安装 sing-box 1.14.4 和 Xray 26.11.9。打开设置页的“外部协议核心”，启用后填写可执行文件绝对路径，保存并重启。可只配置其中一种；两者同时配置时，优先使用能完整表达节点参数的 sing-box，Xray 承接 XHTTP 等配置。启动时校验版本，路径或版本不符会明确报错。

```yaml
engine:
  enabled: true
  path: D:/Project/Astroxy/bin/cores/sing-box-1.14.4/sing-box.exe
  xray_path: D:/Project/Astroxy/bin/cores/xray-26.11.9/xray.exe
  max_processes: 4
  batch_size: 64
```

## 检测与转发使用同一套核心

原生可转发协议保持原路径。其他节点由外部核心完成连接，供检测、统一入口和请求调试共用；网页能力判断按实际安装的核心计算。订阅导出仍受客户端格式限制。

| 节点参数 | 处理方式 |
|---|---|
| VLESS、VMess、Trojan 的 WS、gRPC、HTTP/H2 | sing-box；保留路径、Host、服务名和 TLS 参数 |
| VLESS Vision、REALITY | sing-box；REALITY 未指定指纹时使用核心默认 uTLS |
| VLESS Vision UDP443 | Xray；现有统一入口仍仅提供 TCP 隧道 |
| XHTTP、HTTPUpgrade、Xray 专用指纹 | Xray；保留 XHTTP path、host、mode 和已支持的 extra 字段 |
| VLESS 自定义短 ID | 按 Xray 的 UUIDv5 规则兼容，不要求来源必须写成 UUID |

`raw`、`none` 和 `websocket` 传输名称会映射为对应核心名称。格式错误的传输参数保留错误状态，不猜测原作者意图。XHTTP 的独立 `downloadSettings` 尚未接入；该配置需要单独校验下载端点，当前会明确拒绝。

## 批次与资源限制

两种核心合计最多 1～4 个进程，每批配置 1～128 个节点。每个进程只监听回环地址，使用随机内部凭据；用户名固定映射到一个节点。配置通过标准输入传递，不写临时凭据文件。

检查器先在目标请求超时之外准备核心，只检测实际装入的子批次。检查完成后释放批次引用，再准备剩余节点。配置错误导致整批启动失败时，逐步缩小批次，避免错误配置阻止其他节点。批次最长复用 5 分钟，空闲批次可以回收；正在转发的隧道不会为检测腾出额度而被中断。

所有额度都被活跃隧道占用时，新批次返回容量错误。核心准备超时、启动失败或进程退出按 `engine_unavailable` 跳过，不增加节点失败计数。详情保留跳过原因；手动单节点检测返回 503。历史成功记录保留原有效期，不因跳过而延长。

## 证书与地址许可

主程序先解析代理地址、检查出站许可，再固定核心使用的 IP，并保留原 SNI。启用核心不会放开私网或 Fake-IP 地址段。

当前设置要求证书校验时，连接副本会强制开启校验，再实际连接；节点声明 `SkipCert` 不再导致整条跳过。原始节点与连接身份保持不变，包含中转链。证书错误按实际握手失败记录，旧版 `tls_policy_blocked` 记录可通过重新检测更新。Xray 26.11.9 本身已移除 `allowInsecure`，也拒绝公网明文 VLESS；这些配置需要来源提供有效 TLS 或加密参数。

Clash Fake-IP 环境可在设置页填写“代理服务器 DNS（DoH）”，对应 `outbound.proxy_dns`。使用可从本机访问、证书有效且主机为 IP 的 HTTPS DNS 地址，例如 `https://223.5.5.5/dns-query`，保存后重启。留空继续使用系统 DNS。该设置仅影响代理服务器地址解析，覆盖检测、入口、请求调试和外部核心，不改变来源下载代理与目标站路由。探测机使用本地 `probe.yaml` 顶层 `proxy_dns`。

独立 DNS 的结果仍经过原有地址许可检查，不自动放行 Fake-IP 或私网。查询不继承环境 HTTP 代理，拒绝跳转并验证 HTTPS 证书；成功结果按 DNS TTL 缓存，最长 60 秒、最多 1024 个域名。解析服务不可达、报文异常或服务端错误按 `dns_unavailable` 跳过，不增加节点失败次数；明确域名不存在仍属于节点解析失败。详见 [证书与 DNS 修订](TLS_DNS_REVIEW_2026-11-29.md)。

探测机可在本地 `probe.yaml` 添加同样的 `engine` 段。路径由该机器的所有者配置，中心端不远程指定可执行程序。没有安装相应核心的探测机仍会报告不支持，不能把该结果当作代理网络失败。

## 验证与许可证

本地真实核心隧道覆盖 WS+TLS、gRPC、H2+TLS、Vision+TLS、REALITY、Vision UDP443 的 TCP 流量、Xray 专用指纹和 XHTTP 自定义 ID。另有进程上限为 1 的部分批次回归，以及 XHTTP 分享链接导入导出回归。公网复测记录见 [协议支持验收](PROTOCOL_SUPPORT_2026-11-28.md)。

Astroxy 的常规发布不自动捆绑或下载核心。再分发时，应分别遵守 [sing-box 的许可证](https://github.com/SagerNet/sing-box/blob/v1.14.4/LICENSE)和 [Xray 的许可证](https://github.com/XTLS/Xray-core/blob/v26.11.9/LICENSE)。独立进程本身不构成许可证免责结论。

配置依据：[sing-box V2Ray 传输](https://sing-box.sagernet.org/configuration/shared/v2ray-transport/)、[sing-box TLS](https://sing-box.sagernet.org/configuration/shared/tls/)、[Xray VLESS](https://xtls.github.io/config/outbounds/vless.html)和 [Xray 传输配置](https://xtls.github.io/config/transport.html)。
