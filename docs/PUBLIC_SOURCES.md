# 添加公开代理来源

在“来源”页展开“添加公开来源”，勾选需要的列表并添加。来源保存后，在下方卡片点击刷新，再运行代理检测。只有检测成功且结果有效的节点才会进入可用订阅。

目录按 URL 标记已添加项，停用来源也不会重复添加。一次选择多个来源时，成功项保留，失败项显示原因并可重试。来源刷新失败保留旧节点，卡片中的“最近一次成功刷新”与当前失败状态分开展示。

## 内置目录

目录包含下列三个项目的 8 个列表，均设为每小时刷新，抓取超时为 30 秒。新安装的配置模板启用前 5 个，Proxifly 的 3 个大型聚合列表默认停用；网页明确选中并添加的来源会启用。全局自动刷新关闭时，需要手动刷新。

| 来源 | 协议 | 原始列表 | 新安装默认启用 |
|---|---|---|---|
| vakhov-http | HTTP | [列表](https://vakhov.github.io/fresh-proxy-list/http.txt) | 是 |
| vakhov-socks4 | SOCKS4 | [列表](https://vakhov.github.io/fresh-proxy-list/socks4.txt) | 是 |
| vakhov-socks5 | SOCKS5 | [列表](https://raw.githubusercontent.com/vakhov/fresh-proxy-list/master/socks5.txt) | 是 |
| hideip-http | HTTP | [列表](https://raw.githubusercontent.com/zloi-user/hideip.me/main/http.txt) | 是 |
| hideip-socks5 | SOCKS5 | [列表](https://raw.githubusercontent.com/zloi-user/hideip.me/main/socks5.txt) | 是 |
| proxifly-http | HTTP | [列表](https://raw.githubusercontent.com/proxifly/free-proxy-list/main/proxies/protocols/http/data.txt) | 否 |
| proxifly-socks4 | SOCKS4 | [列表](https://raw.githubusercontent.com/proxifly/free-proxy-list/main/proxies/protocols/socks4/data.txt) | 否 |
| proxifly-socks5 | SOCKS5 | [列表](https://raw.githubusercontent.com/proxifly/free-proxy-list/main/proxies/protocols/socks5/data.txt) | 否 |

项目主页：[fresh-proxy-list](https://github.com/vakhov/fresh-proxy-list)、[hideip.me](https://github.com/zloi-user/hideip.me)、[free-proxy-list](https://github.com/proxifly/free-proxy-list)。公开列表的维护情况和内容会变化。

hideip.me 的记录附带国家字段，目录预设提取表达式 `(?m)^([0-9.]+:[0-9]+):`，只提取地址和端口。裸地址使用所选来源协议；记录本身带协议时保留原协议。

## 已有安装如何更新

配置文件中的来源仅用于首次初始化。升级程序不会把新目录强行写入现有数据库，也不会复活已删除来源。已有安装通过网页添加即可；只替换配置模板不会自动导入这些来源。

“关联节点数”是各来源关联数之和。不同来源可以共享同一个节点，不能把这个数字当作池内唯一节点数；池内数量以“节点”页为准。

## 抓取失败时看哪一项

- HTTP 403、429 或 5xx：查看来源卡片的错误及项目主页，稍后重试或停用该来源。
- `outbound address is not permitted`：检查域名实际解析地址。内网或保留地址默认被拒绝。
- 若公网域名解析为 `198.18.*` 等 Fake-IP 地址：开启 Clash 系统代理，并在“设置 → 出站访问 → 下载代理”使用自动模式；也可填写明确的代理地址。不要为公开来源放行全部私网或保留网段。详见 [下载代理](DOWNLOAD_PROXY.md)。
- 只有明确需要访问可信内网来源时，才在“设置 → 出站安全”配置最小范围的抓取 CIDR 白名单。来源抓取与代理连接白名单独立，不应混用。

本次抓取与检测数据见 [用户操作验收](USER_ACCEPTANCE_2026-11-23.md)。应结合自己的探测地区、实际可用率和检测成本选择来源，不以列表长度判断质量。
