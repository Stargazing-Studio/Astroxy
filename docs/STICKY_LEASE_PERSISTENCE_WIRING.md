# §9 租约持久化接入 main.go — 串行集成方案

> 承接 §9 原语（`857b597`：`LeaseStore` 接口 + `bboltLeaseStore` + `NewLeaseTableWithStore` / `Persist` / `Restore`）。
> 本文档定义把原语接入 `cmd/astroxy/main.go` 启动/关闭流程的接线点与改动清单。

## 0. 现状（已落地，未接入）

- `internal/sticky/lease.go`
  - `:205` `NewLeaseTableWithStore(ls LeaseStore) *LeaseTable`（`ls==nil` → 纯内存，Persist/Restore no-op）
  - `:314` `Persist(ctx)`：`store==nil` → no-op；否则 `allLeasesWithAccounts()` 快照 + `SaveLeases`（锁外写盘，不阻塞决策）
  - `:340` `Restore(ctx)`：`store==nil` → no-op；否则 `LoadLeases` → 锁内清 sync.Map + 重建 `IPLoadStats`，丢弃 `ExpiryNs <= now` 过期 lease。**不依赖 NodeView**，可在节点视图就绪前调用
- `internal/sticky/bolt_leasestore.go`：`OpenBoltLeaseStore(path)`（开库建桶、自动 mkdir 父目录）、`Close`、`SaveLeases`/`LoadLeases`
- `internal/sticky/lease_store.go`：`LeaseStore` 接口

## 1. 核心障碍

`internal/entry/service.go:464` 在 `New(...)` 内部**硬编码** `sticky.NewLeaseTable()`：
- `LeaseTable` 不暴露给 `main.go`
- 无注入点（无 `WithLeaseStore` Option）
- 无暴露方法供 main 调 `Persist`/`Restore`

## 2. 接线点（文件:行号）

### 构造链
- `cmd/astroxy/main.go:297-324` `entry.New(entry.Config{...Sticky: entry.StickyConfig{...}...}, storeNodeSource{...}, entry.With...)`
- `internal/entry/service.go:455` `func New(cfg Config, source NodeSource, opts ...Option) *Service`
- `internal/entry/service.go:464` `sticky: sticky.NewLeaseTable()` ← 替换点
- `internal/entry/service.go:468-470` `for _, o := range opts { o(s) }` ← Option 应用点（此时 `s.sticky` 已是默认表，尚未对外暴露，可安全替换）
- `internal/entry/service.go:273-307` 现有 Option 模式：`WithForwarder`/`WithRecorder`/`WithBlacklister`/`WithDialer`/`WithDirectDialer`/`WithEventBus`/`WithLogger`

### 配置
- `internal/config/config.go:142-146` `StickyConfig`（`Enabled`/`TTLSeconds`/`LoadBalanceStrategy`，无 lease path）
- `internal/config/config.go:129` `EntryConfig.Sticky StickyConfig`
- `internal/entry/service.go:116-120` `entry.StickyConfig` 镜像（3 字段）
- `cmd/astroxy/main.go:314-318` main 字段拷贝 `entry.StickyConfig{...}`

### 启动/关闭
- `main.go:133` `st, err := store.Open(cfg.Store)`
- `main.go:138` `defer st.Close()` ← leaseStore.Close 参照位置（或就近）
- `main.go:442` `defer stop()`
- `main.go:452` `startTrafficPublisher(ctx, bus, mtr, ...)` ← 周期 ticker 参照模式
- `main.go:480` `sched.Start(ctx)` goroutine
- `main.go:489-499` `entrySvc.Start(ctx)` goroutine
- `main.go:501` `<-ctx.Done()`
- `main.go:507` `srv.SetDraining(true)`
- `main.go:514` `entrySvc.Stop()` ← Persist 在此**之后**调用
- `main.go:517` `httpServer.Shutdown(shutCtx)`
- `main.go:519` `wg.Wait(); return 0`

### 数据目录参照
- `main.go:784-806` `newAuditBuffer(storePath, driver, dsn)`：bbolt 下 `dir = filepath.Dir(storePath)`；SQL 下从 DSN 推断。lease store 文件宜放同一数据目录。

## 3. 改动清单

### (A) `internal/config/config.go` — StickyConfig 加字段
`StickyConfig`（:142-146）加：
```go
LeaseStorePath string `yaml:"lease_store_path" json:"lease_store_path"`
```
- 空 = 禁用持久化（纯内存，`NewLeaseTable`，Persist/Restore no-op）—— 保持当前默认行为
- 非空 = bbolt 文件路径（相对路径相对于 CWD；建议放数据目录，如 `<datadir>/leases.db`）

### (B) `internal/entry/service.go` — 注入点 + 暴露方法
1. `entry.StickyConfig`（:116-120）加 `LeaseStorePath string`（main 字段拷贝用）
2. 新增 Option：
   ```go
   func WithLeaseStore(ls sticky.LeaseStore) Option {
       return func(s *Service) {
           if ls == nil { return }
           s.sticky = sticky.NewLeaseTableWithStore(ls)
       }
   }
   ```
   `New` 的 opts 循环（:468-470）在 `s.sticky` 赋值（:464）之后执行，此时表尚未对外暴露（`New` 未返回），替换 `s.sticky` 安全。
3. 暴露方法：
   ```go
   func (s *Service) RestoreLeases(ctx context.Context) error { return s.sticky.Restore(ctx) }
   func (s *Service) PersistLeases(ctx context.Context) error { return s.sticky.Persist(ctx) }
   ```
   （`store==nil` 时自动 no-op，main 无需判空）

### (C) `cmd/astroxy/main.go` — 接线
1. 在 `entry.New`（:297）**之前**：若 `cfg.Entry.Sticky.LeaseStorePath != ""`，开 `leaseStore, err := sticky.OpenBoltLeaseStore(path)`，`defer leaseStore.Close()`，错误则 `return 1`。
2. `entry.New` 的 opts 尾部追加 `entry.WithLeaseStore(leaseStore)`（`leaseStore` 为 nil 时 Option 内 no-op，安全）。
3. `entry.New` **之后、`entrySvc.Start`（:496）之前**：`if err := entrySvc.RestoreLeases(ctx); err != nil { appLog.Errorf("restore leases: %v", err) }`（失败不致命，降级为空表继续启动）。
4. 优雅退出 `entrySvc.Stop()`（:514）**之后**：
   ```go
   if err := entrySvc.PersistLeases(context.Background()); err != nil {
       appLog.Errorf("persist leases: %v", err)
   }
   ```
   用 `context.Background()`（`ctx` 已 Done）；Persist 错误只记日志（weak cache，可接受）。
5. （可选）周期性 Persist ticker，参照 `startTrafficPublisher`（:452）：在 entry 启动 goroutine 内起 ticker，`select { case <-ctx.Done(): return; case <-t.C: entrySvc.PersistLeases(ctx) }`。间隔可配（新增 `LeasePersistIntervalS`，默认 60s，`<=0` 禁用）。**此为增强项，不阻塞核心接入；可留到下一轮。**

### (D) `configs/config.yaml` — 文档化字段
sticky 块（:362-365）加注释：
```yaml
    sticky:
        enabled: false
        ttl_seconds: 300
        load_balance_strategy: balanced
        # lease_store_path: ""   # bbolt 文件路径；空=纯内存（默认）。重启后租约丢失。
                                   # 设置后启动时 Restore 恢复未过期租约，关闭时 Persist 全量快照。
```

### (E) 测试
- `internal/entry/service_test.go`：`WithLeaseStore` 注入 fake store（可用内存版 `LeaseStore` 实现，或直接 `OpenBoltLeaseStore(t.TempDir()+"/leases.db")`），断言 `RestoreLeases`/`PersistLeases` 透传、`store==nil` no-op。
- `cmd/astroxy/main.go`（若已有 main 测试）：接线点 smoke；否则依赖 entry 层测试 + 手动验证。

## 4. 风险点

| 风险 | 缓解 |
|---|---|
| Restore 必须在 Start 前 | Restore 锁内清表重建，与决策路径竞争；串行调用（Start 前）规避 |
| Persist 退出时漏 in-flight lease | weak cache 语义，可接受；可选周期 ticker 降低丢失窗口 |
| 配置 path 默认空=禁用 | 保持当前默认（纯内存），零行为变更，opt-in |
| leaseStore 与 entry.New 生命周期 | leaseStore 在 entry.New 前开、defer Close 在 main 退出时执行，覆盖 entry 整个生命周期 |
| distributor 模式 | entry listener 不启动，但 Restore/Persist 仍可调用（no-op 当表空）；或参照 :492 跳过。建议 distributor 模式下也允许 Restore（无副作用），但 Persist 仅在 entry 实际服务过后才有意义——可在 :514 Stop 后无条件调（空表 Persist 写空快照，无害） |

## 5. 提交

```
feat(entry): wire lease persistence into startup/shutdown (§9 integration)
```

- StickyConfig 加 `LeaseStorePath`；entry 加 `WithLeaseStore` + `RestoreLeases`/`PersistLeases`；main.go 接线 Restore（Start 前）/ Persist（Stop 后）+ leaseStore.Close defer；config.yaml 文档化。
