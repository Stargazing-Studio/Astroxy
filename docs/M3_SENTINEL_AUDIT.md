# m3 — 哨兵错误字符串包前缀 blast-radius 审计

**状态：审计完成 · 决策：放弃全量前缀化**（见末尾「决策与依据」）

**范围：** 枚举全代码库所有 `errors.New(...)` 哨兵，对其中**不带包前缀**的 23 个逐一追查 blast radius —— 是否经 `writeError`（api.go:816-817，即 `{"error": err.Error()}`）暴露给 HTTP 客户端、是否被 `docs/API_CONTRACT.md` 文档化、是否被测试做精确文本断言。

**关键事实（已验证）：**
- `writeError` 定义：`writeJSON(w, status, map[string]string{"error": err.Error()})` —— 哨兵文本经此原样写入 HTTP 响应体，**前缀化 = API 契约变更**。
- `statusFor*` 映射器（`statusForErr`/`statusForUserErr`/`statusForSourceErr`）用 `errors.Is` 判定状态码（前缀无关），但随后把原 `err` 传给 `writeError`，故哨兵文本仍暴露。
- **无任何测试**对这 23 个哨兵做 `err.Error() == "..."` 或 `strings.Contains(err.Error(), "<哨兵文本>")` 精确文本断言；全用 `errors.Is`/`assert.ErrorIs`（前缀无关）。→ 前缀化**不破测试**，但仍破 API 契约。

---

## 审计表

判定取值：
- **RISKY** —— 经 `writeError` 暴露给 HTTP 客户端；前缀化是 API 契约变更。
- **RISKY-DOC** —— 经 `writeError` 暴露 **且** 文档化于 `API_CONTRACT.md`；前缀化是契约变更 + 文档漂移，双重风险。
- **INTERNAL-EXPORTED** —— 导出但不经 `writeError`（被 `errors.Is` 吞掉 / 仅用于内部回退 / 异步路径）；前缀化安全但收益低。
- **UNEXPORTED-LOW-VALUE** —— 未导出、纯内部短路哨兵；前缀化是纯装饰性 churn。

| # | 哨兵 | 文本 | 包 / 导出 | 暴露路径 | 判定 |
|---|------|------|-----------|----------|------|
| 1 | `errInvalid2FACode` | `invalid 2FA code` | api / 未导出 | handlers.go:323,342 → writeError 401；**API_CONTRACT.md:570 文档化** | **RISKY-DOC** |
| 2 | `errInvalidRole` | `invalid role (admin\|operator\|viewer)` | api / 未导出 | users.go:147,195 → writeError 400；**API_CONTRACT.md:564 文档化** | **RISKY-DOC** |
| 3 | `errSourceURLNotAbsolute` | `source URL must be an absolute http(s) URL` | api / 未导出 | sources.go:85,152 → writeError 400 | RISKY |
| 4 | `errEntryKeysNotConfigured` | `entry key manager not configured` | api / 未导出 | entry_keys.go:56,137 → writeError 503 | RISKY |
| 5 | `errEntryKeyNameRequired` | `name is required` | api / 未导出 | entry_keys.go:66,142 → writeError 400 | RISKY |
| 6 | `ErrInvalidPassword` | `invalid password` | auth / 导出 | handlers.go:100,150 → writeError 401 | RISKY |
| 7 | `ErrLoginLocked` | `too many failed login attempts, try again later` | auth / 导出 | handlers.go:81,262 → writeError 429 | RISKY |
| 8 | `ErrChallengeInvalid` | `invalid or expired 2FA challenge` | auth / 导出 | auth.go:417,424 LookupChallenge 返回 → handlers.go:272 writeError 401 | RISKY |
| 9 | `ErrUserNotFound` | `user not found` | store / 导出 | handlers.go:296 writeError 401 直传；users.go statusForUserErr→writeError 404 | RISKY |
| 10 | `ErrUsernameTaken` | `username already taken` | store / 导出 | users.go statusForUserErr→writeError 409 | RISKY |
| 11 | `ErrNotFound` | `proxy not found` | store / 导出 | nodes.go:201 statusForErr→writeError 404 | RISKY |
| 12 | `ErrSourceNotFound` | `source not found` | store / 导出 | sources.go:184,133 statusForSourceErr→writeError 404 | RISKY |
| 13 | `ErrEmptyProxyID` | `proxy has empty ID` | store / 导出 | nodes.go:246 等.Save→writeError 500（状态码非映射，但 err 原样写入 500 body） | RISKY |
| 14 | `ErrEmptySourceID` | `source has empty ID` | store / 导出 | sources.go:100 SaveSource→writeError 500 | RISKY |
| 15 | `ErrEmptyUserID` | `user has empty ID` | store / 导出 | users.go:163 SaveUser→statusForUserErr（未映射→500）→writeError 500 | RISKY |
| 16 | `ErrEmptyUsername` | `user has empty username` | store / 导出 | users.go SaveUser→500→writeError | RISKY |
| 17 | `ErrTokenStoreUnsupported` | `token store: underlying database unavailable` | store / 导出 | token store 方法返回，auth 层包装；**已有前缀 `token store:`** | （已合规，参照样例） |
| 18 | `ErrNoHealthy` | `no healthy node available` | entry / 导出 | main.go:636,639 NodeByID 返回用于**内部回退**（entry 层据此 fallback 到默认选择器）；不经 writeError | INTERNAL-EXPORTED |
| 19 | `ErrAlreadyRunning` | `check already running` | scheduler / 导出 | diagnostics.go:19 `errors.Is` 吞掉（不达 writeError）；scheduler_test.go:214 `assert.ErrorIs` | INTERNAL-EXPORTED |
| 20 | `ErrNoFetcher` | `no fetcher configured` | source / 导出 | adapter.Fetch 返回，经 scheduler 异步 RefreshSource 任务路径；jobID 立即返回，fetch 错误不直接达 writeError | INTERNAL-EXPORTED |
| 21 | `errTooManyRedirects` | `stopped after 10 redirects` | source / 未导出 | source.go:79 CheckRedirect 内部短路；经 `fmt.Errorf("...: %w")` 包装后可能进日志，但不达 writeError | UNEXPORTED-LOW-VALUE |
| 22 | `errStop` | `stop` | store / 未导出 | store.go:622 ForEach 短路；**从不逃逸**（findUserByUsername 内部） | UNEXPORTED-LOW-VALUE |
| 23 | `errTokenMissing` | `token not found` | store / 未导出 | bolt_tokenstore.go:100,189 Lookup 短路；**从不逃逸** | UNEXPORTED-LOW-VALUE |

**汇总：**
- RISKY / RISKY-DOC：16 个（其中 2 个 RISKY-DOC：errInvalid2FACode、errInvalidRole）
- INTERNAL-EXPORTED：3 个（ErrNoHealthy、ErrAlreadyRunning、ErrNoFetcher）
- UNEXPORTED-LOW-VALUE：3 个（errTooManyRedirects、errStop、errTokenMissing）
- 已合规参照：1 个（ErrTokenStoreUnsupported，已有 `token store:` 前缀）

---

## 决策与依据

**放弃 m3 全量前缀化；不派发任何修复子 agent。**

**理由：**

1. **16 个 RISKY 哨兵前缀化 = API 契约变更。** 这些哨兵经 `writeError` 把 `err.Error()` 原样写入 `{"error": "..."}` HTTP 响应体。任何匹配错误文本的客户端（前端、SDK、监控告警）会在前缀化后破坏。其中 `errInvalid2FACode`、`errInvalidRole` 两处更被 `docs/API_CONTRACT.md:564,570` 明文文档化为契约文本 —— 前缀化将同时导致文档漂移与契约破坏，是双重风险。

2. **测试不破 ≠ 契约不破。** 审计确认无测试对这 23 个哨兵做精确文本断言（全用 `errors.Is`，前缀无关），故 `go test` 仍绿。但「测试绿」只覆盖了代码内部消费者，不覆盖外部 HTTP 客户端 —— 而这些哨兵的暴露面恰恰是 HTTP 响应体。测试绿不能作为前缀化的安全保证。

3. **3 个 INTERNAL-EXPORTED 前缀化安全但收益极低。** `ErrNoHealthy`/`ErrAlreadyRunning`/`ErrNoFetcher` 不达 `writeError`，前缀化不破契约。但它们：(a) 已被 `errors.Is` 消费，调用方不看文本；(b) 在调用点上下文已明确包归属。给 3 个导出哨兵加前缀，既不能与 16 个 RISKY 哨兵保持一致（那些不能改），也只换来 3 处装饰性文本变化 —— 净收益为负（churn > 一致性增益）。

4. **3 个 UNEXPORTED-LOW-VALUE 前缀化是纯 churn。** `errStop`/`errTokenMissing` 从不逃逸包边界，`errTooManyRedirects` 仅可能进日志。未导出哨兵加包前缀没有任何消费者能感知。

5. **真正的重复哨兵问题已由 B6–B11 dedup 批次解决。** m3 的原始动机之一（多处内联 `errors.New("identical text")`）已通过合并为包级哨兵消除（见 `ba29af6`…`adce07c`）。剩余的「前缀不一致」是风格偏好，非正确性问题，且修复代价是契约破坏。

**结论：** m3 的审计本身即是成果 —— 它确认了前缀化会破坏 16 处 API 契约（含 2 处文档化契约），从而阻止了一次引入契约回归的「风格统一」。dedup 批次（B6–B11）已落地真正的收益；前缀化部分到此为止，不再派发。

---

## 附：已落地的 dedup 批次（m3 相关，本审计前置）

| commit | 批次 | 内容 |
|--------|------|------|
| `ba29af6` | B6 | dedup 3 处内联 errors.New 到现有 auth/store 哨兵 |
| `fb5da8a` | B7 | deadcode: 删除未用 `ErrInvalidToken` 哨兵 |
| `d173583` | B8 | dedup 3 处 `invalid 2FA code` → `errInvalid2FACode` 哨兵 |
| `5b21cfe` | B9 | dedup entry_keys.go + sources.go 3 对内联 error 到包哨兵 |
| `fb7a4e9` | B10 | dedup 2 处 `stopped after 10 redirects` → `errTooManyRedirects` 哨兵 |
| `adce07c` | B11 | dedup 2 处 `invalid role (admin|operator|viewer)` → `errInvalidRole` 哨兵 |
