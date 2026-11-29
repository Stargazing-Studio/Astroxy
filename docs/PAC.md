# 浏览器 PAC 配置

在订阅页展开“浏览器 PAC 配置”，填写客户端能访问的入口主机名或 IP，选择实际运行的 HTTP/混合监听器，然后复制地址或下载文件。默认入口没有 HTTP 能力时，选择一个已启动的命名策略。

PAC 使用现有订阅令牌下载，返回文件不包含此令牌或代理密钥。浏览器仍需支持并完成入口认证；无法认证的客户端不能靠 PAC 接入受保护入口。不要在主机名中填写 URL、端口或用户名。监听器端口来自实际运行状态，保存后待重启的端口不会提前出现在输出中。

域名规则按入口顺序匹配：精确域名、`*.` 子域、`*`。IP 目标沿用入口行为，走代理。direct 返回 DIRECT；proxy、reject 和默认结果都指向所选入口，由入口完成节点选择、认证和拒绝。没有隐式 DIRECT 备用路径。

PAC 只负责选择客户端连接方式，节点订阅中的探测点、场景、出口去重和数量条件不作用于它。命名策略使用已启动的规则；默认入口域名规则的热更新在客户端重新获取 PAC 后生效。

接口为 `GET /api/sub/pac?token=<订阅令牌>&host=<客户端可达地址>&profile=<可选策略名>`。响应类型 `application/x-ns-proxy-autoconfig`，私有缓存最长 60 秒。客户端可能有自己的刷新周期，需要按其设置重新加载。标准返回格式参考 [MDN PAC 文档](https://developer.mozilla.org/en-US/docs/Web/HTTP/Guides/Proxy_servers_and_tunneling/Proxy_Auto-Configuration_PAC_file)。
