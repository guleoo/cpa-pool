# CPA-Pool 系统架构与薄封装设计

本文档描述 **CPA-Pool** 的整体架构边界、薄封装抽象层（`internal/pool`）、统一 1:N 资源窗口数据模型、多平台账号巡检以及低配性能优化设计。

---

## 1. 架构定位与职责边界

CPA-Pool 是 **CLIProxyAPI (CPA) v8** 的旁路控制面与原生调度插件套件，核心边界严格清晰：

| 职责 | 归属 | 说明 |
| --- | --- | --- |
| `/v1/*` 模型推理流量处理 | **CLIProxyAPI** | 客户端直连 CPA，CPA-Pool 不做 `/v1` 透明代理或转发 |
| OAuth 登录授权、Token 续期、凭证底层持久化 | **CLIProxyAPI** | CPA-Pool 剥离所有 OAuth 流程；Token 刷新直接调用 CPA 原生 `/v0/management/auth-files/refresh` |
| 密钥拦截与计划级上游路由隔离 | **`cpa-pool-router.so`** | CPA 进程内运行，通过无锁内存索引在纳秒级完成放行与候选过滤 |
| 统一资源池镜像、计划配额计算、用量计费、配置管理、巡检 | **`cpa-pool`** | 通过 `CPAGateway` 对接 CPA Management API，通过 RESP `SUBSCRIBE` 接收用量广播 |

---

## 2. 薄封装分层架构（`backend/internal/pool`）

为避免业务层耦合各 AI 供应商的私有 API 细节并实现 100% 离线单测，系统采用 **“薄传输网关 + 策略适配器注册表”** 两层抽象：

```mermaid
flowchart TB
  subgraph App["业务层（backend/internal/app）"]
    Cred["凭证管理\ncredentials.go"]
    Prov["供应商管理\nproviders.go"]
    Insp["账号巡检\naccount_inspection.go"]
    Plan["计划模式 & 计费\nplans.go"]
    RSync["路由快照同步\nrouter_sync.go"]
    Sync["资源池镜像同步\npool_sync.go"]
  end

  subgraph Pool["抽象层（backend/internal/pool）"]
    GW["CPAGateway 接口"]
    Reg["AdapterRegistry\n(ProviderAdapter / WindowObserver / QuotaResetter)"]
  end

  subgraph Impl["实现与测试桩"]
    HTTPGW["cpaHTTPGateway\n(对接 CPA v8 Management API)"]
    FakeGW["FakeCPAGateway\n(纯内存离线测试桩)"]
  end

  Cred & Prov & Insp & Plan & RSync & Sync --> Reg
  Cred & Prov & Insp & Sync --> GW
  GW --> HTTPGW
  GW -.-> FakeGW
```

### 2.1 `CPAGateway` 传输边界

定义在 `backend/internal/pool/gateway.go`，不含任何供应商业务判断，仅封装标准 CPA v8 Management API 调用：

- **资源读取**：`ListAuthFiles`、`GetManagementConfig`
- **凭证配置与 CPA 原生操作**：`ImportAuthFile`、`DownloadAuthFile`、`DeleteAuthFile`、`SetAuthStatus`、`PatchAuthFields`、`RefreshAuthFile`（优先调用 CPA v8 原生 `POST /v0/management/auth-files/refresh`，旧版自动降级）、`ClearRoutingCooldown`（`POST /v0/management/reset-quota`）
- **供应商配置写入**：`PutProviderSection`（覆盖全部 8 类 CPA 配置段）
- **插件额度透传与代理调用**：`FetchPluginQuota`（`/v0/management/quota/fetch`）、`ResetPluginQuota`（`/v0/management/quota/reset`）、`ProxyAPICall`（`/v0/management/api-call`）

### 2.2 `ProviderAdapter` 供应商策略矩阵

所有适配器注册在 `AdapterRegistry`（`backend/internal/pool/adapter.go`）中，对外暴露统一的 `NormalizeCredential`、`NormalizeProvider`、`MatchUsage`、`BuildRouteTarget`，并按需实现可选扩展接口 `WindowObserver` 与 `QuotaResetter`：

| 适配器 | 覆盖平台 | `WindowQuota` | `FollowCycle` | `Inspection` | `ResetCredits` | 说明 |
| --- | --- | :---: | :---: | :---: | :---: | --- |
| `CodexAdapter` | `codex` / `openai` | ✓ (`5h`, `weekly`) | ✓ | ✓ | ✓ | 支持 `wham/usage` 与 `wham/rate-limit-reset-credits` + CPA 冷却清除 |
| `ClaudeAdapter` | `claude` / `anthropic` | ✓ (`5h`, `weekly`) | ✓ | ✓ | — | 支持 Anthropic OAuth usage 窗口观测与巡检 |
| `AntigravityAdapter` | `antigravity` | ✓（多模型桶） | ✓ | — | — | 支持 `retrieveUserQuotaSummary` 1:N 多桶窗口解析 |
| `KimiAdapter` | `kimi` | ✓ (`5h`, `weekly`) | ✓ | ✓ | — | 支持 Kimi coding usages 窗口观测与巡检 |
| `XAIAdapter` | `xai` / `grok` | ✓ | — | — | — | 支持 xAI credits 观测 |
| `DevinAdapter` | `devin` | ✓ (`daily`, `weekly`) | ✓ | — | — | 支持 Devin 席位日/周剩余比例观测 |
| `MetaAdapter` | `meta` | ✓ | — | — | — | 支持 Meta quota 观测 |
| `OpenAICompatAdapter` | `openai-compatibility` | — | — | — | — | 路由键 `openai-compatible-<name>`，固定预算计划 |
| `APIKeyProviderAdapter` | `gemini` / `claude` / `codex` / `xai` / `meta` / `vertex` / `interactions` API Key 段 | — | — | — | — | 支持按 `auth-index` 或 provider 段路由 |
| `GenericAdapter` | 未知/未来新增平台 | — | — | — | — | 零改造自动兜底纳管，可立即绑定固定预算计划 |

> `AdapterRegistry.ObserveWindows` 与 `ResetQuota` 优先探测 CPA v8 原生 QuotaProvider 插件端点（返回 `404`/`501` 时无缝降级至本地适配器实现），自动兼容 CPA 生态未来的额度插件。

---

## 3. 统一资源池数据模型（1:N 资源-窗口）

CPA-Pool 采用全新干净的单基线 Schema（`backend/migrations/202611280001_initial_schema.sql`，版本 `202611280001`），核心实体关系如下：

```mermaid
erDiagram
  pool_resources ||--o{ pool_resource_windows : "1:N 观测窗口"
  pool_resources ||--o{ plans : "1:N 被计划切分"
  plans ||--o{ plan_members : "1:N 成员配额"
  users ||--o{ plan_members : "1:N 参与多计划"
  users ||--o{ user_api_keys : "1:N 全局通用密钥"
  plan_members ||--o{ plan_charges : "1:N 幂等扣费流水"
```

### 为什么是 `1 PoolResource : N pool_resource_windows`？
- **物理资源唯一性**：无论一个凭证背后有 1 种、2 种（如 Codex `5h` + `weekly`）还是 3 种以上窗口（如 `5h` + `daily` + `weekly` 或 Antigravity 多模型桶），它在 `pool_resources` 中**永远只对应 1 条资源记录**（`resource_key` 形如 `cred:<provider>:<auth_index>` 或 `provider:<route_provider>`）。
- **多窗口独立观测与单一预测源**：该凭证的所有窗口以复合主键 `(resource_key, window_key)` 存储在 `pool_resource_windows` 中，互不覆盖。窗口周期总额 `T` 只在凭证侧由后端状态机（`pool.ObserveWindowForecast`，原点/分段/预热、`T = 已花 + 预计剩余`、耗尽冻结、新周期清空）计算一次，凭证卡片直接展示 `T`，各计划直接按 `T × 占比`（无额外安全缓冲系数）计算预算池。
- **计划绑定粒度**：一个 `plan` 通过 `resource_key` 绑定 1 个资源，并可指定绑定其中的某个 `window_key`（如 `5h`、`daily`、`weekly`、`monthly` 或自定义桶名）。同一凭证可被多个启用计划切分（例如计划 A 占 `98%` 得 `T × 98%`，计划 B 占 `96%` 得 `T × 96%`）；合计超过 `100%` 时界面警告但允许保存。

### 凭证/供应商配置的权威源
- CPA 仍是认证文件与供应商配置的**唯一权威存储源（Source of Truth）**。
- `cpa-pool` 的 `pool_resources` 表仅保存面向计划与路由的标准化镜像（状态、路由键、能力声明、备注/优先级元数据），在用户于凭证管理/供应商管理页面发起变更或点击「同步资源池」（`POST /api/pool/sync`）时即时刷新；当 CPA 中某个资源被删除时，本地镜像标记为 `status = 'missing'` 而不会破坏历史计划与审计日志。

---

## 4. 关键数据流与性能设计

### 4.1 单事务记账与增量窗口更新
每当 `Collector` 从 CPA RESP `SUBSCRIBE` 接收并落盘 Spool 一条用量事件时，`settleUsageAfterInsertWithPrices` 在**单次 SQLite 写事务**内完成：
1. 幂等写入 `plan_charges`（`UNIQUE(dedupe_key, plan_member_id)`）；
2. 扣减匹配到的最优活跃计划成员 `plan_members.used_usd` 并更新 `exhausted`；
3. 标记 `usage_records.quota_settled = 1`；
4. O(1) 增量累加 `pool_resource_windows.current_cost_usd` 并扣减 `forecast_remaining_usd`（窗口预测总额 `T` 保持不变，直到下一次上游窗口观测）；
5. 若本次扣费导致某成员首次耗尽，异步合并触发 `cpa-pool-router` 规则推送。

### 4.2 低配宿主机资源控制（实测 RSS ≈ 20 MB）
- **SQLite 调优**：读写分离连接池（写 1 连接、读 2 连接）、WAL 模式、`cache_size=-4000`（~4MB/连接）、`mmap_size=0`（避免大虚拟内存映射膨胀），高频聚合/去重/镜像表统一启用 `WITHOUT ROWID`。
- **HTTP 零浪费**：`/api/internal/router-rules`、`/api/plans/state`、`/api/usage/dashboard`、`/api/usage/records` 均支持强内容 `ETag / 304 Not Modified` 与内存快照缓存；前端静态资源支持预压缩与不可变缓存头。
- **内存硬保护**：`cmd/cpa-pool` 默认设置 `GOMEMLIMIT = 72 MiB` 软上限（可通过环境变量覆盖），单工作协程合并路由器推送，杜绝高并发下 goroutine 堆积。
- **日志定长裁剪**：`plan_logs` 通过主键范围 `DELETE WHERE id < ...` 滚动保留最新 500 条，无全表扫描。
