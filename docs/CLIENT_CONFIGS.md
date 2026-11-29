# 原生客户端配置

在订阅或分发页选择 **sing-box JSON** 或 **Mihomo YAML**，下载后由对应客户端运行。默认只在 `127.0.0.1:7890` 开启混合入口，节点由 `ASTROXY` 选择组管理。原有 Clash、分享链接及其他格式继续保留。

原生配置的验证基线为 sing-box **1.14.4**、Mihomo **1.19.34**。项目回归使用官方二进制运行 `sing-box check -c <文件>` 和 `mihomo -t -d <目录> -f <文件>`；这验证配置结构，不代表实际节点可连接。每次导出响应的 `X-Astroxy-Client-Version` 给出基线版本。

两个生成器覆盖 HTTP(S)、SOCKS5、SS、VMess、VLESS、Trojan、Hysteria2、TUIC、AnyTLS；sing-box 另支持 SOCKS4。WS、gRPC、HTTP/H2 和 Reality 按已存参数生成，未配置传输时保持 TCP，不从节点名称猜测。UUID 和必需凭据缺失的节点不进入新格式候选。无法保真转换的字段会使节点不符合该格式能力，例如 sing-box 的 SS 插件、Reality spiderX、AnyTLS client-id，以及两者尚未建模的 XHTTP 参数。节点详情可查看各格式能力。

旧 Clash 输出也修正了未配置 VMess 传输时猜测 WS、名称含 grpc 时猜测 gRPC，以及 VLESS 未配置 TLS 时主动加入 TLS 的行为。需要这些传输的节点应在导入参数中明确指定，节点名称不再改变连接方式。VMess 始终输出必需的 `cipher` 和零值 `alterId`。

探测点视角和出口去重先应用到候选，再按格式能力和数量输出。同一出口的备用入口不从池中删除。新格式为空时提供拒绝流量的默认路径，避免空池配置自动使用直连。

## 在网页设置基础模板

管理员在订阅页的“原生客户端模板”中粘贴文本或载入文件。保存只更新模板段，后续下载立即生效；留空恢复默认。每份上限 128 KiB，拒绝 YAML 别名和过深嵌套。保存失败保留草稿。

sing-box 模板只允许 `log`、`dns`、`inbounds`、`route`；Mihomo 只允许 `rules`、`dns`、端口、绑定地址、局域网开关、运行模式和日志级别。节点、出站和选择组由 Astroxy 生成。规则可引用 `ASTROXY`、`DIRECT`，Mihomo 还可引用 `REJECT`。自定义 DNS 时需保证路由的域名解析器名称存在，默认是 `local`。服务器校验模板边界和基础结构；其他客户端特有参数应在下载后通过对应核心检查。

sing-box 示例：

```json
{
  "route": {
    "rules": [
      { "domain_suffix": ["internal.example"], "action": "route", "outbound": "DIRECT" }
    ]
  }
}
```

Mihomo 示例：

```yaml
rules:
  - DOMAIN-SUFFIX,internal.example,DIRECT
  - MATCH,ASTROXY
```

sing-box 空候选时覆盖路由为拒绝全部；Mihomo 的空选择组只含 `REJECT`，模板中明确直连的规则仍然有效。

配置保存于 `subscription_templates.sing_box` / `subscription_templates.mihomo`，API 为 `subscriptionTemplates: { singBox, mihomo }`。只有管理员可以读写模板内容。

## 维护依据

- [sing-box 1.14.4 源码与文档](https://github.com/SagerNet/sing-box/tree/v1.14.4/docs/configuration)
- [sing-box V2Ray 传输配置](https://sing-box.sagernet.org/configuration/shared/v2ray-transport/)
- [Mihomo 1.19.34 官方发行版](https://github.com/MetaCubeX/mihomo/releases/tag/v1.19.34)

本地集成测试通过 `ASTROXY_SINGBOX_TEST_BINARY`、`ASTROXY_MIHOMO_TEST_BINARY` 指定核心路径。未配置时仅跳过这两项外部核心检查，Go 层参数与模板测试照常执行。核心没有静态链接到 Astroxy，也没有包含在项目发布资产中。
