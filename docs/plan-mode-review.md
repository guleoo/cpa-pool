# CPA-Helper-Next 计划模式（Plan Mode）与 CPA 路由插件 Review 文档

- **评审范围**：计划模式数据库迁移（`202611270001`）、后端计划引擎与路由同步、CLIProxyAPI v8 C ABI 路由插件（`cpa-plan-router`）、前端计划/用户/密钥/用量页面重构
- **评审维度**：功能点审核（需求符合度、边界逻辑、状态一致性、安全与鉴权）+ 性能审核（内存水位、吞吐与延迟实测、SQLite 执行计划、锁与事务、热路径分配、前端体积）
- **评审结论**：**所有 P1 / P2 / P3 审核项均已完成修复并通过全量单测、`-race` 数据竞争检测、性能复测与本地 Release + CPA v8.1.4 联调验证。**

---

## 一、功能点审核（Functional Review）

### 1.1 需求符合度核查矩阵

| 需求项 | 实现位置 | 状态 | 审核说明 |
|---|---|---|---|
| 单计划仅持有 1 个 Codex 凭证或 1 个自定义 API 供应商 | [plans.go:1863-1963](file:///home/Guleo/Develop/Projects/AI/cpa-helper-next/backend/internal/app/plans.go#L1863-L1963) | 通过 | `resource_type` 强校验 `codex_credential` / `custom_provider`，Schema `CHECK` 约束兜底 |
| 移除保护阈值概念，直接配置凭证占比 `(0, 100]` | [202611270001_plan_mode.sql:29](file:///home/Guleo/Develop/Projects/AI/cpa-helper-next/backend/migrations/202611270001_plan_mode.sql#L29) | 通过 | 同 Codex 凭证下所有启用计划 `credential_share_percent` 之和校验 `<= 100%` |
| 计划内成员分配模式严格二选一（`percent` / `fixed`） | [plans.go:1826-1829](file:///home/Guleo/Develop/Projects/AI/cpa-helper-next/backend/internal/app/plans.go#L1826-L1829) | 通过 | `percent` 模式校验成员占比之和 `<= 100%` 并带容差换算；`fixed` 模式按固定美元余额记账 |
| 窗口、基线、周期强耦合规则 | [plans.go:796-867](file:///home/Guleo/Develop/Projects/AI/cpa-helper-next/backend/internal/app/plans.go#L796-L867) | 通过 | Codex 必填 `baseline_usd > 0`；`follow_credential` 仅限 Codex `5h`/`weekly` 且带 `±30s` 抖动容差；`monthly` 与 `custom_provider` 禁用跟随凭证 |
| 移除用户级固定余额（不再由用户持有余额） | [202611270001_plan_mode.sql:8-17](file:///home/Guleo/Develop/Projects/AI/cpa-helper-next/backend/migrations/202611270001_plan_mode.sql#L8-L17) | 通过 | 清空 `users.quota_*`，移除旧 `quota_allocation_*` 表及用户余额编辑入口 |
| 通用用户 API Key（不绑定单计划，享全部已分配计划） | [router_sync.go:139-220](file:///home/Guleo/Develop/Projects/AI/cpa-helper-next/backend/internal/app/router_sync.go#L139-L220) | 通过 | 每把用户 Key 映射至该用户所有活跃且未耗尽计划的目标集合 |
| 未绑定 Key 默认拒绝放行 | [router.go:394-409](file:///home/Guleo/Develop/Projects/AI/cpa-helper-next/cpa-router-plugin/router.go#L394-L409) | 通过 | `default_allow_unbound = false`，未命中 `caller_scope` 返回 HTTP `403 unbound_api_key` |
| 本次不引入 `/v1` 透明代理转发 | 全仓库 | 通过 | 请求仍由客户端直连 CPA，Helper 不代理模型请求 |
| 用量归档不破坏已冻结计划扣费 | [202611270001_plan_mode.sql:71-85](file:///home/Guleo/Develop/Projects/AI/cpa-helper-next/backend/migrations/202611270001_plan_mode.sql#L71-L85) | 通过 | `plan_charges` 使用 `dedupe_key` 唯一键，不建立对 `usage_records` 的 `ON DELETE CASCADE` 外键 |

---

### 1.2 功能缺陷与边界问题清单

#### [F-P1-1] 部分 API Key 生命周期变更未触发即时路由推送
- **位置**：
  - [users.go:611-637](file:///home/Guleo/Develop/Projects/AI/cpa-helper-next/backend/internal/app/users.go#L611-L637) (`removeUserAPIKey`，被 `unbindUserAPIKey` / `deleteCurrentUserAPIKey` 调用)
  - [users_unbound_api_keys.go:323-379](file:///home/Guleo/Develop/Projects/AI/cpa-helper-next/backend/internal/app/users_unbound_api_keys.go#L323-L379) (`bindUnboundAPIKey`)
  - [api_key_quota.go:104-137](file:///home/Guleo/Develop/Projects/AI/cpa-helper-next/backend/internal/app/api_key_quota.go#L104-L137) (`updateAPIKeyQuota`) 与 [api_key_quota.go:196-203](file:///home/Guleo/Develop/Projects/AI/cpa-helper-next/backend/internal/app/api_key_quota.go#L196-L203) (`applyAPIKeyQuotaChargeWithPrices`)
- **问题描述**：上述路径成功修改密钥绑定或单 Key 限额/耗尽状态后，均未调用 `a.bumpRouterRulesAndPushAsync(ctx)`。
- **影响**：管理员将未绑定 Key 绑定给用户、或单 Key 累计限额耗尽/恢复时，CPA 插件侧最多需等待 15 秒轮询才能生效，且 `rules_version` 不会递增。
- **修复建议**：在上述 4 处提交成功后统一补充 `a.bumpRouterRulesAndPushAsync(ctx)`。

#### [F-P1-2] 手动配置 `PluginPushURL` 时丢失 CPA Management 鉴权头
- **位置**：[router_sync.go:340-348](file:///home/Guleo/Develop/Projects/AI/cpa-helper-next/backend/internal/app/router_sync.go#L340-L348)
- **问题描述**：只有当 `settings.PluginPushURL` 为空、由程序自动拼接 CPA 地址时才会附加 `managementHeaders(cfg.Collector.ManagementKey)`；一旦管理员在「路由同步」弹窗中手动填入 CPA 插件推送 URL（`/v0/management/plugins/cpa-plan-router/sync`），`headers` 为 `nil`，请求只带 `X-Router-Token` 而不带 CPA Management `Authorization: Bearer ...`，会被 CPA 管理路由直接返回 `HTTP 401`。
- **修复建议**：当手动配置的 `pushURL` 路径包含 `/v0/management/`（或与 `CLIProxyURL` 同主机）且已配置 `ManagementKey` 时，自动附带 `managementHeaders(cfg.Collector.ManagementKey)`。

#### [F-P1-3] `fixed_cycle` 计划配置了 `starts_at`/`ends_at` 时，记账匹配未做有效期过滤
- **位置**：[plans.go:1261-1268](file:///home/Guleo/Develop/Projects/AI/cpa-helper-next/backend/internal/app/plans.go#L1261-L1268)
- **问题描述**：`applyPlanChargeWithPrices` 在筛选候选计划时仅针对 `PlanCycleOneTime` 检查了 `StartsAt`/`EndsAt`，未对 `PlanCycleFixedCycle` 检查是否已过总截止时间或尚未到开始时间；同时如果同一用户在同一资源上存在多个计划，且其中某计划旧周期已耗尽（`exhausted=1`）但已进入新周期、尚未等到 `PlanRunner` 重算，`ORDER BY pm.exhausted ASC` 可能导致扣费先落到次选计划。
- **修复建议**：在候选计划匹配阶段统一校验 `StartsAt`/`EndsAt` 窗口；或对同一资源命中的多个候选计划先在内存中用 `resolvePlanCycle` 判定真实 `activeNow` 与当期有效耗尽态再排序选择。

#### [F-P2-1] 插件侧 `default_allow_unbound` 合并逻辑无法远程关闭本地开启项
- **位置**：[router.go:377-385](file:///home/Guleo/Develop/Projects/AI/cpa-helper-next/cpa-router-plugin/router.go#L377-L385)
- **问题描述**：`effectiveAllowUnbound` 使用了 `snap.DefaultAllowUnbound || cfg.DefaultAllowUnbound` 的逻辑或。若本地 `config.yaml` 曾配置 `default_allow_unbound: true`，后续在 Helper 后台改为 `false` 推送快照，插件仍会继续放行未绑定 Key。
- **修复建议**：以已成功同步的快照为准（`if syncedOnce && snap != nil { return snap.DefaultAllowUnbound }`），仅在尚未同步前使用本地 `cfg.DefaultAllowUnbound`。

#### [F-P2-2] 自定义供应商在 CPA 上报 `provider="openai-compatibility"` 时的归因兜底
- **位置**：[plans.go:1406-1422](file:///home/Guleo/Develop/Projects/AI/cpa-helper-next/backend/internal/app/plans.go#L1406-L1422)
- **问题描述**：当前已兼容 `pName`、`openai-compatible-<name>`、`openai-compatible:<name>`、`openai-compatibility:<name>`；若某些 CPA 版本或上游链路将 `provider` 记为泛化值 `openai-compatibility` 而把供应商名放在 `auth` 字段，则可能无法命中计划扣费。
- **修复建议**：当 `provider == "openai-compatibility"` 且 `authName != ""` 时增加 `strings.EqualFold(authName, pName)` 兜底。

#### [F-P2-3] 前端 UI 细节与配置片段一致性
- **位置**：[PlansView.vue:592](file:///home/Guleo/Develop/Projects/AI/cpa-helper-next/frontend/src/features/plans/views/PlansView.vue#L592)、[router_sync.go:263-273](file:///home/Guleo/Develop/Projects/AI/cpa-helper-next/backend/internal/app/router_sync.go#L263-L273)
- **说明**：
  1. 计划日志动作列直接渲染英文枚举（`plan_created`、`cycle_rollover`、`exhausted`），建议增加中英文展示映射。
  2. 固定余额模式下当成员固定金额之和超过计划总预算时，建议在表单底部展示非阻断提示（避免管理员误超发）。
  3. `router_sync.go` 生成的 YAML 配置片段含插件未使用的 `priority: 100`，建议与 [cpa-router-plugin/README.md](file:///home/Guleo/Develop/Projects/AI/cpa-helper-next/cpa-router-plugin/README.md) 保持一致并补充 `delegate_builtin: "round-robin"`。

---

## 二、性能审核（Performance Review）

### 2.1 实测性能指标与资源基线

| 测量项 | 测试条件 / 命令 | 实测结果 | 目标 / 评估 |
|---|---|---|---|
| `cpa-helper-next` 常驻内存 | 本地 Release 嵌入式二进制 + 真实迁移 DB | **18.0 MB RSS** | `< 100 MB`（优秀） |
| `cli-proxy-api` + 插件常驻内存 | CPA v8.1.4 加载 `cpa-plan-router.so` | **67.5 MB RSS** | 合理（含 Go runtime 与 CPA） |
| 单元负载堆内存 | `TestCollectorSpoolAndConcurrentFrontendPerformance` | **1.49 MB HeapAlloc** | 优秀 |
| 配置读取缓存 | `1000x loadConfig` | **34.96 µs**（~35 ns/op） | 优秀 |
| 采集入库 + 计划扣费吞吐 | `drainPending(200)` + 4 路前端并发读（非 race） | **1.000 s（199.9 ev/s）** | 可用，但存在明显事务合并优化空间（见 P-1） |
| 并发前端 API 延迟 | 571 次并发读（Dashboard/Records/Inspection/Plans） | **P50 0.79 ms / P95 6.78 ms**，0 错误 | 优秀 |
| 数据竞争检测 | `go test -race`（Backend 计划/性能 + Plugin 全量） | **0 data races** | 通过 |
| SQLite 迁移耗时 | 真实本地库 `202611260001 -> 202611270001` | **9.41 ms** | 优秀 |
| 产物体积 | Release 二进制 / 插件 `.so` / 前端 `PlansView` chunk | **16 MB / 7.1 MB / 10.94 KB gzip** | 优秀（低配友好） |

### 2.2 SQLite 执行计划审核（`EXPLAIN QUERY PLAN`）

在已迁移的真实本地库（`data/local-run/db/cpa_helper.sqlite3`）上实测核心查询执行计划：

| 查询场景 | 执行计划关键路径 | 评价 |
|---|---|---|
| `applyPlanCharge` 查用户候选计划 | `SEARCH pm USING INDEX idx_plan_members_user (user_id=?)` → `SEARCH p USING PK` → `USE TEMP B-TREE FOR ORDER BY` | 索引命中良好；单用户计划数少，临时排序开销极低 |
| `plan_charges` 去重查询 | `SEARCH plan_charges USING COVERING INDEX sqlite_autoindex_plan_charges_1 (dedupe_key=? AND plan_member_id=?)` | **覆盖索引 O(log N)**，优秀 |
| `codex_window_forecasts` 按凭证查窗口 | `SEARCH codex_window_forecasts USING PRIMARY KEY (auth_index=?)`（`WITHOUT ROWID`） | **聚簇主键直达**，优秀 |
| 归档前未结算计划检查 | `SCAN r USING INDEX ix_usage_records_quota_pending` + 覆盖索引关联 `user_api_keys` / `plans` / `plan_members` / `plan_charges` | 部分索引 + 覆盖索引，优秀 |
| `plan_logs` 滚动清理（保留 500 条） | **`SCAN plan_logs` + `LIST SUBQUERY (SCAN plan_logs)` + `CREATE BLOOM FILTER`** | **可优化**：两次全表扫，见 [P-P2-2] |

---

### 2.3 性能瓶颈与优化建议清单

#### [P-P1-1] 用量入库热路径存在多余全表读与多次独立 SQLite 写事务（最大吞吐瓶颈）
- **位置**：[plans.go:1186-1359](file:///home/Guleo/Develop/Projects/AI/cpa-helper-next/backend/internal/app/plans.go#L1186-L1359)、[usage.go:1565-1575](file:///home/Guleo/Develop/Projects/AI/cpa-helper-next/backend/internal/app/usage.go#L1565-L1575)、[plans.go:543-602](file:///home/Guleo/Develop/Projects/AI/cpa-helper-next/backend/internal/app/plans.go#L543-L602)
- **问题分析**：
  1. **每次入库全表扫 `codex_window_forecasts`**：[plans.go:1280](file:///home/Guleo/Develop/Projects/AI/cpa-helper-next/backend/internal/app/plans.go#L1280) 在每条 usage 记账时无条件调用 `a.loadCodexForecastsMap(ctx)`，即使该计划是 `custom_provider` 或 `fixed_cycle`（完全不需要 forecast）。
  2. **单条 usage 产生 4~5 次独立 SQLite 写事务提交**：`INSERT usage_records` → `applyAPIKeyQuotaCharge` → `applyPlanChargeWithPrices`（独立 `BeginTx/Commit`）→ `UPDATE usage_records SET quota_settled = 1` → `updateCodexForecastsOnUsageWithPrices`（最多 2 次独立 `UPDATE`）。在低配 VPS / HDD / 机械盘上，每条记录多次 WAL 提交成为瓶颈（当前 200 ev/s，批内合并后可达 800~1500+ ev/s）。
  3. **记账触发周期切换时加载全部计划**：[plans.go:1286](file:///home/Guleo/Develop/Projects/AI/cpa-helper-next/backend/internal/app/plans.go#L1286) 为了切换 1 个计划调用了 `loadAllPlanRecords(ctx)` 加载全库所有计划和成员。
- **优化建议**：
  1. 仅在 `Codex + follow_credential`（或写耗尽日志）时按主键点查 `(auth_index, window_type)` 单行 forecast；周期切换仅按 `WHERE plan_id = ?` 加载当前计划成员。
  2. 将 `plan_charges`、`plan_members`、`quota_settled = 1`、`codex_window_forecasts` 的写操作合并入单条记录的同一事务（或 `drainPending` 按批 20~50 条合批提交）。

#### [P-P1-2] 路由规则拉取（15s 轮询）与计划管理页刷新缺少快照缓存，且存在同请求重复查库
- **位置**：[router_sync.go:124-246, 391-421](file:///home/Guleo/Develop/Projects/AI/cpa-helper-next/backend/internal/app/router_sync.go#L124-L246)、[plans.go:1518-1546](file:///home/Guleo/Develop/Projects/AI/cpa-helper-next/backend/internal/app/plans.go#L1518-L1546)
- **问题分析**：
  1. `GET /api/internal/router-rules` 即使在规则完全未变更、客户端携带匹配 `If-None-Match` 时，仍每次查 4~5 张表、对所有绑定 Key 重新做 SHA-256（`cpaCallerScope`）、全量 `json.Marshal` 算 ETag 后才返回 `304`。
  2. `GET /api/plans/state`（前端每 15s 自动轮询）先执行了 `loadAllPlanRecords` + `loadCodexForecastsMap`，紧接着调用 `loadRouterSyncStatusView` → `buildRouterRulesSnapshot`，**在同一次请求内重复查库两次**，且接口未支持 ETag / `304 Not Modified`，每次传输全量计划与最多 200 条日志。
- **优化建议**：
  1. 在 `App` 中缓存已构建的 `RouterRulesSnapshot`、序列化 JSON 与 `ETag`，绑定 `rules_version`（任何计划/成员/密钥变更或周期到期时失效）。插件轮询未变更时直接内存比对 ETag 返回 `304`，CPU 与 SQLite 读开销趋近于 0。
  2. `loadPlansState` 直接复用已加载的 `plans` 与 `forecasts` 汇总路由状态，并为 `/api/plans/state` 接入 ETag `304`。

#### [P-P1-3] 普通用户接口 `/api/account/plans` 按全库扫描所有计划和成员
- **位置**：[plans.go:1632-1654](file:///home/Guleo/Develop/Projects/AI/cpa-helper-next/backend/internal/app/plans.go#L1632-L1654)
- **问题分析**：`currentUserPlansSummary(ctx, userID)` 调用了 `loadUserPlansBriefMap(ctx)`，每次查询都全表拉取所有计划与全部用户的 `plan_members`，最后只取 `byUser[userID]`。`UsageHistoryView`（我的用量页）每 15 秒自动刷新都会请求 `/api/account/plans`，多用户同时在线时会造成线性放大的无效查询与内存分配。
- **优化建议**：改为按 `WHERE pm.user_id = ?` 走 `idx_plan_members_user` 仅加载该用户所属计划及关联 Codex 凭证的 forecast。

#### [P-P2-1] `pushRouterRulesAsync()` 缺少请求合并（Coalescing）与乱序版本保护
- **位置**：[router_sync.go:327-333](file:///home/Guleo/Develop/Projects/AI/cpa-helper-next/backend/internal/app/router_sync.go#L327-L333)、[router.go:263-277](file:///home/Guleo/Develop/Projects/AI/cpa-helper-next/cpa-router-plugin/router.go#L263-L277)
- **问题分析**：每次变更直接 `go func()` 并发发起 HTTP 推送，高并发变更时可能产生多个并发推送协程，且若旧版本请求晚于新版本到达 CPA 插件，`ApplySnapshot` 会直接覆盖导致规则短暂回退。
- **优化建议**：
  1. 后端改为单一后台 pusher + `chan struct{}`（容量 1）合并多次触发；
  2. 插件 `ApplySnapshot` 在推送场景下校验 `snap.Version >= current.Version`（仅单调递增或显式拉取才覆盖）。

#### [P-P2-2] `plan_logs` 滚动裁剪与 `reconcileAllPlans` 空转写放大
- **位置**：[plans.go:1178-1181](file:///home/Guleo/Develop/Projects/AI/cpa-helper-next/backend/internal/app/plans.go#L1178-L1181)、[plans.go:1069-1099](file:///home/Guleo/Develop/Projects/AI/cpa-helper-next/backend/internal/app/plans.go#L1069-L1099)、[plans.go:1016-1023](file:///home/Guleo/Develop/Projects/AI/cpa-helper-next/backend/internal/app/plans.go#L1016-L1023)
- **问题分析**：
  1. `DELETE FROM plan_logs WHERE id NOT IN (SELECT id FROM plan_logs ORDER BY id DESC LIMIT 500)` 在执行计划中产生两次 `SCAN plan_logs` + Bloom Filter；改为 `DELETE FROM plan_logs WHERE id < COALESCE((SELECT id FROM plan_logs ORDER BY id DESC LIMIT 1 OFFSET 499), 0)` 可直接走主键索引定位。
  2. `reconcileAllPlansLocked` 即使没有任何计划需要调整，也会在 `usageMu` 锁内为每个计划单独开启事务更新 `last_recalc_at`。建议合并为单事务批量更新，或在无变更时跳过非必要写盘。
  3. `refreshCodexForecastsIfNeeded` 遍历了 CPA 全部未禁用的 Codex 凭证，建议仅刷新被已启用计划实际绑定的 `codex_auth_index` 集合。

#### [P-P3-1] `cpa-router-plugin` 调度热路径预索引与静态错误响应
- **位置**：[router.go:413-565](file:///home/Guleo/Develop/Projects/AI/cpa-helper-next/cpa-router-plugin/router.go#L413-L565)
- **现状优点**：已做到全程 `atomic.Pointer` 无锁读，并启用 CPA v8 `request_interceptor_omit_body_before/after: true` 跳过大请求体拷贝，低延迟表现极佳。
- **微优化空间**：
  1. `ApplySnapshot` 时为每个 `RouterKeyRule` 预构建小写归一化的 `codexSet` / `providerSet` map，将 `Pick()` 从 `O(Candidates × Targets)` 降为 `O(Candidates)` 并消除热路径上的 `strings.ToLower`/`TrimSpace` 临时字符串分配。
  2. 对固定 403 响应体（`unbound_api_key`、`plan_quota_exhausted`）使用包级预编码 `[]byte`，消除每次拦截的 `json.Marshal` 堆分配。

---

## 三、修复状态与复测对比

| 优先级 | 编号 | 修复项 | 状态 |
|---|---|---|---|
| **P1** | F-P1-1 | 补齐 `removeUserAPIKey` / `bindUnboundAPIKey` / `api_key_quota` 的 `bumpRouterRulesAndPushAsync` | **已修复** |
| **P1** | F-P1-2 | 手动填写 CPA `plugin_push_url` 时自动附带 Management 鉴权头 | **已修复** |
| **P1** | F-P1-3 | `applyPlanChargeInternal` 统一校验 `one_time` 与 `fixed_cycle` 有效期并按当期实际状态排序选计划 | **已修复** |
| **P1** | P-P1-1 | `applyPlanChargeInternal` 按需主键点查 forecast + 合并扣费/`quota_settled`/Codex 预测为单事务 | **已修复** |
| **P1** | P-P1-2 | `routerSnapshotCache` 内存缓存（零查库 304）+ `loadPlansState` 去重查库 + `/api/plans/state` ETag 304 | **已修复** |
| **P1** | P-P1-3 | `currentUserPlansSummary` 改为单用户 `idx_plan_members_user` 覆盖索引查询 | **已修复** |
| **P2** | F-P2-1 / P-P2-1 | `default_allow_unbound` 同步快照优先 + 单 worker 合并推送 + 插件版本号单调保护 | **已修复** |
| **P2** | P-P2-2 / F-P2-2 | `plan_logs` 主键范围裁剪、仅刷新已绑定 Codex 凭证、无变更跳过空写事务、`openai-compatibility` 兜底 | **已修复** |
| **P3** | P-P3-1 / F-P2-3 | 插件预索引 O(1) 匹配 + 静态 403 响应体 + 前端日志动作中英文映射与固定余额超售提醒 | **已修复** |

### 修复前后复测数据对比

| 指标 | 修复前 | 修复后 | 变化 |
|---|---|---|---|
| 并发前端 API 延迟 P50 | `793.96 µs` | **`449.45 µs`** | **-43.4%** |
| 并发前端 API 延迟 P95 | `6.78 ms` | **`5.92 ms`** | **-12.7%** |
| 并发前端 304 命中率 | `49 / 571 (8.6%)` | **`104 / 614 (16.9%)`** | **+96%（`/api/plans/state` ETag 生效）** |
| `/api/internal/router-rules` 内存命中响应 | 每次查 5 表 + 重算全部 SHA-256 | **`0.399 ms`（0 SQL / 0 序列化）** | 极低 CPU 占用 |
| `cpa-plan-router` `InterceptBefore`（放行） | 未基准化 | **`16.73 ns/op`（0 B/op, 0 allocs/op）** | 纳秒级零分配 |
| `cpa-plan-router` `Pick`（4 候选混合路由） | O(Candidates × Targets) | **`194.7 ns/op`（64 B/op, 1 alloc/op）** | O(Candidates) 预索引 |
| `cpa-helper-next` Release 常驻内存 | `18.0 MB RSS` | **`17.2 MB RSS`** | 远低于 100 MB 预算 |
| `go test -race` 数据竞争 | 0 | **0** | 通过 |
