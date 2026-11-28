# `cpa-pool` 薄封装与统一资源抽象架构设计（演进设计稿）

> **说明**：本文档记录 `cpa-pool` 重构阶段的设计提案与决策过程，相关设计已全部落地。当前权威文档请参阅 [architecture.md](architecture.md)、[plan-mode.md](plan-mode.md) 与 [deployment.md](deployment.md)。

> **目标**：将项目全面更名为 **`cpa-pool`**，以 **计划模式（Plan Mode）** 为核心，在 CPA Management API 之上构建一层**统一、极薄、按供应商可插拔**的抽象层；同时**完整保留**凭证管理、供应商管理、账号巡检的原有配置能力，剥离与上游厂商强耦合的登录授权、Token 刷新与私有重置逻辑，让整个系统天然支持 CPA 全部凭证与 AI 供应商，并具备极高的可测试性。

---

## 一、定位升级与职责边界

### 1.1 全面更名映射（`cpa-helper-next` → `cpa-pool`）

| 维度 | 旧名称 | 新名称（`cpa-pool`） | 兼容策略 |
|---|---|---|---|
| 项目 / 品牌 / UI 标题 | `CPA-Helper-Next` | `CPA-Pool` | 全面替换 |
| Go Module & 二进制 | `cpa-helper-next/backend`、`cmd/cpa-helper-next` | `cpa-pool/backend`、`cmd/cpa-pool` | 全面替换 |
| CPA 路由插件 | `cpa-plan-router.so` | `cpa-pool-router.so`（管理路由 `/plugins/cpa-pool-router/*`） | 文档与配置同步更新 |
| 环境变量前缀 | `CPA_HELPER_NEXT_*` | `CPA_POOL_*` | 读取时兼容回退 `CPA_HELPER_NEXT_*` |
| SQLite 数据库文件 | `db/cpa_helper.sqlite3` | `db/cpa_pool.sqlite3` | 若 `cpa_pool.sqlite3` 不存在且存在旧库可自动提示或通过配置指定 |
| Docker / CI / 文档 | `cpa-helper-next` | `cpa-pool` | 同步更名 |

### 1.2 薄封装的职责红线（管什么 vs 不管什么）

| 维度 | `cpa-pool` 负责（薄封装 + 核心域） | 交还给 CPA / 厂商自身（**不管**） |
|---|---|---|
| **资源镜像** | 同步 CPA 中的全部凭证与 AI 供应商到本地 `pool_resources`（**1 凭证/供应商 = 1 资源，1:N 窗口**），维护统一身份、状态与路由键 | 不负责 OAuth 登录授权流程与回调换码 |
| **凭证配置（保留）** | 启用/禁用、优先级、备注、基础字段配置、导入/删除、单凭证模型配置、只读窗口观测、CPA 原生 Token 刷新（`/v0/management/auth-files/refresh`）、清除冷却（`/v0/management/reset-quota`），以及可选的 `QuotaResetter` 扩展（Codex 重置券） | 核心域不硬编码任何厂商私有重置协议，由对应 `ProviderAdapter` 通过 `CPAGateway` 隔离实现 |
| **供应商配置（保留）** | 8 类 CPA 供应商配置段（`openai-compatibility`、`*-api-key` 等）的增删改与模型探测 | 不在 `cpa-pool` 中转发 `/v1` 模型请求 |
| **账号巡检（保留并泛化）** | 保留全部巡检配置（开关、全局/单资源阈值、频率、托管所有权、事件历史），升级为面向任意支持窗口观测的资源 | 不在巡检引擎中硬编码 Codex 私有 API 协议 |
| **计划与计费** | 面向统一 `PoolResource` 编排计划、周期、动态/固定预算、用量归因与扣费 | 不再存在用户级固定余额，不再硬编码 `codex_credential` 特例 |
| **路由隔离** | `cpa-pool-router.so` 通用匹配任意凭证与 AI 供应商，按用户全部活跃计划隔离调度 | 无业务状态落盘，纯内存无锁快照 |

---

## 二、总体分层架构

```mermaid
flowchart TB
    subgraph UI["前端界面 (Vue 3 + Naive UI)"]
        U1["计划管理 (Plans)"]
        U2["凭证管理 (保留配置)"]
        U3["供应商管理 (保留配置)"]
        U4["账号巡检 (通用窗口巡检)"]
        U5["用户 / 密钥 / 用量 / 价格 / 设置"]
    end

    subgraph Core["cpa-pool 核心域 (internal/pool - 零厂商硬编码)"]
        C1["PoolSyncService\n资源池同步与本地镜像"]
        C2["PlanEngine\n计划/周期/动态&固定预算/扣费"]
        C3["InspectionEngine\n通用窗口阈值巡检"]
        C4["RouterSyncService\n快照缓存/ETag 304/合并推送"]
        C5["ResourceAdminService\n凭证与供应商配置编排"]
    end

    subgraph Port["薄封装抽象层 (Ports & Provider Adapters)"]
        P1["CPAGateway 接口\n薄 HTTP 管理通道"]
        P2["AdapterRegistry\n按供应商派发策略"]
        subgraph Adapters["按供应商独立实现 (internal/pool/adapters/)"]
            A1["codex.go"]
            A2["claude.go"]
            A3["antigravity.go"]
            A4["kimi.go / xai.go / devin.go / meta.go"]
            A5["openai_compat.go"]
            A6["generic.go (兜底实现)"]
        end
        P2 --> Adapters
    end

    subgraph Infra["外部依赖与测试替身"]
        I1["SQLite\npool_resources / pool_resource_windows / plans"]
        I2["真实 CPA v8 Management API\n+ cpa-pool-router.so"]
        I3["测试替身\nFakeCPAGateway + FakeAdapter"]
    end

    UI --> Core
    Core --> P1
    Core --> P2
    Core --> I1
    P1 -.生产实现.-> I2
    P1 -.单元测试.-> I3
    C4 -->|推送/ETag拉取| I2
```

---

## 三、统一数据建模（全新干净初始化 Schema：`cpa_pool.sqlite3`）

> **数据库策略**：采用**全新干净单文件初始化 Schema**（面向 `cpa_pool.sqlite3`），不再保留历史 `cpa_helper` 遗留表（如 `users.quota_*`、`user_quota_charges`、`quota_allocation_*`、`codex_window_forecasts`）。
>
> **核心基数原则（1 资源 : N 窗口）**：
> - **1 个物理凭证（无论拥有 1 种、2 种还是 3 种额度窗口）严格对应 `1` 条 `pool_resources` 记录 + `N` 条 `pool_resource_windows` 子记录**。
> - 同一凭证的多个时间窗口（如 5h + 日 + 周）共享同一路由身份与消耗来源（单次请求会同时扣减各时间窗），不拆分为多资源，从而保证同资源下启用计划占比之和 `<= 100%` 防超卖，且凭证管理、巡检启停与路由目标保持 1:1 直观一致。

### 3.1 `pool_resources`：凭证与 AI 供应商统一镜像表

所有 CPA 凭证和 AI 供应商同步后统一落库到此表，成为 **计划、路由、巡检、展示** 的单一本地事实源（当 CPA 侧删除某资源时标记 `status = 'missing'`，不级联破坏历史计划与账单）：

```sql
CREATE TABLE IF NOT EXISTS pool_resources (
    resource_key          TEXT PRIMARY KEY,          -- 唯一键: 'cred:<provider>:<auth_index>' 或 'provider:<kind>:<identity>'
    kind                  VARCHAR(20) NOT NULL CHECK (kind IN ('credential', 'provider')),
    provider              VARCHAR(64) NOT NULL,      -- 规范化服务商: codex / claude / antigravity / gemini-cli / kimi / xai / openai-compatibility / ...
    display_name          VARCHAR(240) NOT NULL DEFAULT '',
    account               VARCHAR(320) NOT NULL DEFAULT '',
    status                VARCHAR(20) NOT NULL DEFAULT 'active' CHECK (status IN ('active', 'disabled', 'missing')),
    priority              INTEGER NOT NULL DEFAULT 0,
    note                  TEXT NOT NULL DEFAULT '',
    runtime_only          BOOLEAN NOT NULL DEFAULT 0,

    -- 统一路由与用量归因键（直接供给 cpa-pool-router 与 plan_charges）
    route_provider        VARCHAR(160) NOT NULL DEFAULT '', -- 如 'codex', 'claude', 'openai-compatible-deepseek'
    route_auth_index      TEXT NOT NULL DEFAULT '',         -- CPA auth_index
    route_credential_id   TEXT NOT NULL DEFAULT '',         -- CPA runtime_id / file id
    route_credential_name TEXT NOT NULL DEFAULT '',         -- CPA file_name / name
    route_compat_name     VARCHAR(160) NOT NULL DEFAULT '', -- 自定义供应商 name

    -- 能力声明（由对应 ProviderAdapter 计算写入，驱动前端与计划表单联动）
    capabilities_json     TEXT NOT NULL DEFAULT '{}',       -- {"window_quota":true,"follow_cycle":true,"inspection":true,"model_config":true}
    metadata_json         TEXT NOT NULL DEFAULT '{}',       -- 轻量展示元数据（如订阅计划/到期日、base_url、模型数等）

    last_synced_at        DATETIME NOT NULL,
    updated_at            DATETIME NOT NULL
) WITHOUT ROWID;

CREATE INDEX IF NOT EXISTS idx_pool_resources_kind_provider ON pool_resources (kind, provider, status);
CREATE INDEX IF NOT EXISTS idx_pool_resources_route_auth ON pool_resources (route_provider, route_auth_index);
```

### 3.2 `pool_resource_windows`：统一标准化窗口预测表（替代 `codex_window_forecasts`）

```sql
CREATE TABLE IF NOT EXISTS pool_resource_windows (
    resource_key          TEXT NOT NULL,
    window_key            VARCHAR(40) NOT NULL,      -- 标准窗口: '5h' | 'daily' | 'weekly' | 或厂商子窗口 key
    window_label          VARCHAR(120) NOT NULL DEFAULT '',
    remaining_percent     REAL NOT NULL DEFAULT 0,
    used_percent          REAL NOT NULL DEFAULT 0,
    period_seconds        INTEGER NOT NULL DEFAULT 0,
    cycle_start_ms        INTEGER NOT NULL DEFAULT 0,
    cycle_end_ms          INTEGER NOT NULL DEFAULT 0,
    reset_at_ms           INTEGER NOT NULL DEFAULT 0,
    current_cost_usd      REAL NOT NULL DEFAULT 0,
    previous_cost_usd     REAL NOT NULL DEFAULT 0,
    forecast_total_usd    REAL NOT NULL DEFAULT 0,
    forecast_remaining_usd REAL NOT NULL DEFAULT 0,
    forecast_basis        TEXT NOT NULL DEFAULT '',  -- 'quota' | 'previous' | ''
    observed_at           DATETIME NOT NULL,
    updated_at            DATETIME NOT NULL,
    PRIMARY KEY (resource_key, window_key),
    FOREIGN KEY (resource_key) REFERENCES pool_resources(resource_key) ON DELETE CASCADE
) WITHOUT ROWID;
```

### 3.3 `plans`：面向 `PoolResource` 的统一计划表

彻底消除 `codex_*` 与 `custom_provider` 的两套割裂字段，统一以 `resource_key` 引用 `pool_resources`：

```sql
CREATE TABLE IF NOT EXISTS plans (
    id                      INTEGER PRIMARY KEY AUTOINCREMENT,
    name                    VARCHAR(160) NOT NULL,
    description             TEXT NOT NULL DEFAULT '',
    enabled                 BOOLEAN NOT NULL DEFAULT 1,

    -- 统一资源绑定（1 个计划严格绑定 1 个 PoolResource）
    resource_key            TEXT NOT NULL,
    resource_share_percent  REAL NOT NULL DEFAULT 100 CHECK (resource_share_percent > 0 AND resource_share_percent <= 100),

    -- 预算与窗口模型（统一语义）
    budget_mode             VARCHAR(20) NOT NULL DEFAULT 'fixed' CHECK (budget_mode IN ('window_forecast', 'fixed')),
    window_key              VARCHAR(40) NOT NULL DEFAULT 'none', -- 'none' | '5h' | 'daily' | 'weekly' | 'monthly' | 自定义窗口
    baseline_usd            REAL NOT NULL DEFAULT 0 CHECK (baseline_usd >= 0), -- window_forecast 时的回退基线 / fixed 时的固定总预算

    -- 周期模型（与 window_key 及资源能力联动）
    cycle_mode              VARCHAR(30) NOT NULL DEFAULT 'fixed_cycle' CHECK (cycle_mode IN ('one_time', 'fixed_cycle', 'follow_resource')),
    cycle_duration_seconds  INTEGER NOT NULL DEFAULT 0 CHECK (cycle_duration_seconds >= 0),
    starts_at               DATETIME,
    ends_at                 DATETIME,
    current_cycle_key       TEXT NOT NULL DEFAULT '',
    current_cycle_start_at  DATETIME,
    current_cycle_end_at    DATETIME,

    -- 计划内成员分配模式（严格二选一）
    allocation_mode         VARCHAR(20) NOT NULL DEFAULT 'percent' CHECK (allocation_mode IN ('percent', 'fixed')),
    recalc_interval_minutes INTEGER NOT NULL DEFAULT 5 CHECK (recalc_interval_minutes >= 1),
    tolerance_usd           REAL NOT NULL DEFAULT 1.0 CHECK (tolerance_usd >= 0),
    last_recalc_at          DATETIME,
    created_at              DATETIME NOT NULL,
    updated_at              DATETIME NOT NULL
);

CREATE INDEX IF NOT EXISTS idx_plans_enabled_resource_key ON plans (enabled, resource_key);
```

> **约束一致性**：
> - 同一 `resource_key`（当 `kind='credential'` 时）下所有 `enabled=1` 计划的 `resource_share_percent` 之和 `<= 100%`（无需保护阈值，可直接分配如 `98%`）。
> - `budget_mode='window_forecast'` 仅允许绑定声明了 `SupportsWindowQuota=true` 的资源，且要求 `baseline_usd > 0`；无窗口资源（如自定义供应商或普通 API Key 凭证）固定使用 `budget_mode='fixed'`。
> - `cycle_mode='follow_resource'` 仅允许在资源具备对应原生窗口时启用（如 Codex/Claude 的 `5h`、`weekly`，Kimi/xAI 的 `daily` 等；`monthly` 或无窗口资源禁止选择 `follow_resource`）。

---

## 四、薄封装边界接口与按供应商可插拔实现

### 4.1 薄网关接口：`CPAGateway`（`internal/pool/gateway.go`）

`CPAGateway` **只做 CPA Management API 的协议封装，不包含任何厂商业务判断或状态机**，确保 100% 可替换为内存 `FakeCPAGateway`：

```go
type CPAGateway interface {
    // --- 资源只读同步 ---
    ListAuthFiles(ctx context.Context) ([]RawAuthFile, error)
    GetManagementConfig(ctx context.Context) (map[string]any, error)

    // --- 凭证配置与 CPA 原生运维（保留原有凭证管理配置能力） ---
    ImportAuthFile(ctx context.Context, name string, content []byte) error
    DownloadAuthFile(ctx context.Context, name string) ([]byte, error)
    DeleteAuthFile(ctx context.Context, name string) error
    SetAuthStatus(ctx context.Context, req AuthStatusUpdate) error
    PatchAuthFields(ctx context.Context, req AuthFieldsPatch) error
    RefreshAuthFile(ctx context.Context, name, authIndex string) error // POST /v0/management/auth-files/refresh
    ClearRoutingCooldown(ctx context.Context, authIndex string) error  // POST /v0/management/reset-quota

    // --- 供应商配置（保留原有供应商管理配置能力） ---
    PutProviderSection(ctx context.Context, section string, items []map[string]any) error
    ProbeProviderModels(ctx context.Context, req ProviderProbeRequest) (ProviderProbeResult, error)

    // --- CPA Quota 插件透传 & 通用上游代理（供 ProviderAdapter 按需使用） ---
    FetchPluginQuota(ctx context.Context, authIndex, provider string) ([]byte, bool, error) // POST /v0/management/quota/fetch
    ResetPluginQuota(ctx context.Context, authIndex, provider string) ([]byte, bool, error) // POST /v0/management/quota/reset
    ProxyAPICall(ctx context.Context, req ProxyAPICallRequest) (ProxyAPICallResponse, error) // POST /v0/management/api-call
}
```

> 注意：**剥离 OAuth 登录授权流程**（登录与回调由 CPA 自身管理）；原生 Token 刷新与冷却清除直调 CPA v8 原生管理接口，Codex 重置券通过可选扩展接口 `QuotaResetter` + `ProxyAPICall` 隔离实现。

### 4.2 按供应商独立实现的策略接口：`ProviderAdapter`（`internal/pool/adapter.go`）

每个供应商在 `internal/pool/adapters/` 下拥有独立、短小、无副作用的实现文件，通过 `AdapterRegistry` 按规范化后的 `provider` 名称派发，未知供应商自动回落到 `GenericAdapter`：

```go
type ProviderCapabilities struct {
    WindowQuota      bool     `json:"window_quota"`      // 是否支持标准额度窗口观测
    SupportedWindows []string `json:"supported_windows"` // 如 ["5h", "weekly"] 或 ["daily"]
    FollowCycle      bool     `json:"follow_cycle"`      // 是否支持计划跟随上游重置周期
    Inspection       bool     `json:"inspection"`        // 是否参与账号巡检
    ModelConfig      bool     `json:"model_config"`      // 是否支持单凭证模型配置（保留原能力）
    Subscription     bool     `json:"subscription"`      // 是否支持订阅/到期信息解析
    ResetCredits     bool     `json:"reset_credits"`     // 是否支持额度重置券（仅 CodexAdapter 等实现）
}

// ProviderAdapter 是每个供应商的最小契约（必须实现，纯逻辑、无 IO）
type ProviderAdapter interface {
    Provider() string
    Aliases() []string
    Capabilities() ProviderCapabilities

    // 将 CPA 原始条目映射为统一的 PoolResource
    NormalizeCredential(raw RawAuthFile) PoolResource
    NormalizeProvider(section string, raw map[string]any) PoolResource

    // 统一用量归因：判断一条 usage_record 是否归属于该资源
    MatchUsage(res PoolResource, usage UsageIdentity) bool

    // 统一路由目标构建：生成喂给 cpa-pool-router.so 的规则目标
    BuildRouteTarget(res PoolResource, plan PlanBrief, remainingUSD float64) RouterRuleTarget
}

// 可选扩展接口 1：标准窗口只读观测（仅需要动态额度/巡检的供应商实现）
type WindowObserver interface {
    ObserveWindows(ctx context.Context, gw CPAGateway, res PoolResource) ([]ObservedWindow, error)
}

// 可选扩展接口 2：单凭证模型配置（仅支持模型配置的凭证供应商实现，保留原配置功能）
type ModelConfigAdapter interface {
    BuildModelConfig(ctx context.Context, gw CPAGateway, res PoolResource) (CredentialModelsView, error)
}

// 可选扩展接口 3：订阅元数据提取（如 Codex/Claude 的 plan 与到期时间展示）
type SubscriptionParser interface {
    ParseSubscription(raw RawAuthFile) *SubscriptionInfo
}

// 可选扩展接口 4：额度重置券（如 CodexAdapter 通过 CPA api-call 消耗重置券，完成后清冷却并刷新窗口）
type QuotaResetter interface {
    ResetQuota(ctx context.Context, gw CPAGateway, res PoolResource, opts map[string]any) (QuotaResetResult, error)
}
```

### 4.3 各供应商 Adapter 实现矩阵

| Adapter 文件 | 覆盖 Provider / 别名 | `WindowObserver` | `Inspection` | `FollowCycle` | `ModelConfig` | 说明 |
|---|---|---|---|---|---|---|
| `adapters/codex.go` | `codex`, `openai` | 实现（`5h`, `weekly`） | 是 | 是 | 是 | 解析 `wham/usage` 标准 5h/周窗口 + 订阅信息；**剥离**重置券写操作 |
| `adapters/claude.go` | `claude`, `anthropic` | 实现（`5h`, `weekly`） | 是 | 是 | 是 | 解析 Anthropic OAuth usage 标准 5h/周窗口 |
| `adapters/antigravity.go` | `antigravity` | 实现（模型分桶窗口） | 可选 | 仅指定单窗口 | 是 | 规范化模型桶窗口，默认支持固定预算/基线 + 固定周期 |
| `adapters/kimi.go` | `kimi` | 实现（`daily` / 周期窗） | 是 | 是 | 否 | 映射 Kimi 标准余量窗口 |
| `adapters/xai.go` | `xai`, `grok` | 实现（credits 窗口） | 否 | 否 | 否 | 映射余量百分比与基线回退 |
| `adapters/devin.go` / `meta.go` | `devin`, `meta` | 实现（只读余量） | 否 | 否 | 否 | 独立小文件，隔离在 adapter 内不影响核心域 |
| `adapters/openai_compat.go` | `openai-compatibility` | 不实现（固定预算） | 否 | 否 | 否 | 统一路由键 `openai-compatible-<lower(name)>` + 兼容 `auth` 归因 |
| `adapters/api_key_provider.go` | `gemini-api-key`, `claude-api-key`, `codex-api-key`, `vertex-api-key` 等 | 不实现（固定预算） | 否 | 否 | 否 | 让 CPA 配置里的静态 API Key 供应商也可直接编入计划 |
| `adapters/generic.go` | 任意新增/未知凭证与供应商 | 不实现（固定预算） | 否 | 否 | 否 | **零改动自动兜底**：CPA 未来新增任意渠道，立即可进资源池和计划 |

---

## 五、三大现有模块如何基于薄封装保留原有配置功能

### 5.1 凭证管理（保留全部配置能力，剥离重度厂商私有写操作）
- **保留的配置能力**：
  - 凭证列表 + 历史累计用量统计 + 状态/优先级/备注/分组筛选；
  - 单选/批量修改 **启用/禁用**（`status`）、**优先级**（`priority`）、**备注**（`note`）、**自定义配置字段**（`fields`）；
  - **导入认证文件**（`import`）、**下载查看详情**（`detail`）、**删除认证文件**（`delete`）；
  - **Token 刷新**（改走 CPA 原生 `POST /v0/management/auth-files/refresh`）与 **清除路由冷却**（走 CPA 原生 `POST /v0/management/reset-quota`）；
  - **单凭证模型配置**（通过 `ModelConfigAdapter`）；
  - **只读额度窗口查看**（通过 `WindowObserver`，并同步刷新 `pool_resource_windows`）；
  - **额度重置券**（通过可选 `QuotaResetter`，由 `CodexAdapter` 经 `CPAGateway.ProxyAPICall` 实现，重置后自动清冷却并刷新窗口，前端按 `Capabilities.ResetCredits` 动态展示）。
- **剥离的紧耦合功能**：
  - 移除 OAuth 登录授权引导/回调与改写 `expired` 字段的旧刷 Token hack。
- **联动收益**：每次在凭证管理页修改启用/禁用、优先级、备注、导入/删除后，立即触发 `PoolSyncService.SyncNow()` 更新本地 `pool_resources` 与 `cpa-pool-router` 规则快照。

### 5.2 供应商管理（保留全部 8 类供应商配置与模型探测）
- **保留的配置能力**：
  - 完整保留 8 类 CPA 供应商段（`gemini`、`interactions`、`codex`、`xai`、`meta`、`claude`、`vertex`、`openai-compatibility`）的列表展示、新增、编辑、删除、并发乐观校验与模型探测（`providers_probe`）。
- **薄封装改造**：
  - 将原本直连 HTTP 的逻辑收敛到 `CPAGateway.GetManagementConfig` / `PutProviderSection` / `ProbeProviderModels`；
  - 写操作成功后自动触发 `PoolSyncService.SyncNow()`，新添加或修改的供应商**立即可在计划管理中被选中并下发到路由插件**。

### 5.3 账号巡检（保留全部配置项，从 Codex 专属升级为多供应商通用巡检）
- **保留的配置能力**：
  - 完整保留原有巡检配置面板与策略：总开关、忽略外部修改、基础巡检间隔、最小间隔、5h/周阈值、单凭证个性化覆盖（`overrides`：托管开关 + 自定义阈值）、托管所有权（`pending`/`owned`）、自适应活跃度调度、巡检事件流与历史记录。
- **薄封装泛化**：
  - 原 `account_inspection.go` 里写死的 `provider == "codex"` 和直接调 `wham/usage` 全部删除；
  - 巡检器改为从 `pool_resources` 读取所有 `Capabilities().Inspection == true` 的凭证（Codex、Claude、Kimi 等自动纳管），通过 `AdapterRegistry.ObserveWindows` 获取标准窗口余量，再通过 `CPAGateway.SetAuthStatus` 执行启用/禁用；
  - 每次巡检拉回的新窗口观测值同时写入 `pool_resource_windows`，直接驱动计划模式动态额度与周期翻篇（**一份观测、巡检与计划共享，零重复请求上游**）。

---

## 六、计划引擎与 `cpa-pool-router` 路由插件泛化

1. **计划引擎（`internal/pool/plans.go`）**：
   - 创建/编辑计划时，从本地 `pool_resources`（可按 `kind` / `provider` 筛选）任选 1 个资源；
   - 前端表单根据该资源的 `capabilities_json` 动态渲染：
     - `window_quota=true`：显示「动态窗口推算」与「固定预算」切换，列出该资源 `supported_windows` + `monthly`，必填 `baseline_usd`；
     - `window_quota=false`：自动锁定「固定预算」，禁用「跟随资源周期」。
   - 用量入库记账时，通过 `AdapterRegistry.For(res.Provider).MatchUsage(res, usage)` 统一归因，不再写任何 `if provider == "codex"` 分支。
2. **CPA 路由插件（`cpa-pool-router.so`）**：
   - 将当前热路径里的 `codexIDs` 特判泛化为通用 `credsByProvider map[string]credMatcher` + `providersSet map[string]struct{}`；
   - 保持 `atomic.Pointer` 无锁读、`O(Candidates)` 匹配、静态 403 响应体、`~17 ns` 放行 / `~200 ns` 混合选号性能，支持**用户单把 Key 同时横跨 Codex + Claude + Antigravity + 任意自定义供应商**的严格隔离与混合路由。

---

## 七、可测试性设计（Testing by Design）

通过 `CPAGateway` + `AdapterRegistry` 两层薄边界，测试分层彻底解耦：

| 测试层级 | 注入替身 | 覆盖内容 | 速度 / 依赖 |
|---|---|---|---|
| **Adapter 单元测试** | 纯 Go 构造的 `RawAuthFile` / 模拟 JSON 响应 | 每个供应商 adapter 独立测试窗口解析、别名归因、路由目标生成 | `< 5 ms`，零 DB、零网络 |
| **Pool 核心域测试** | `FakeCPAGateway`（内存 CRUD）+ `FakeWindowAdapter` | 资源同步（新增/禁用/缺失）、全凭证+供应商计划、双模式分配、周期翻篇、单事务扣费、通用巡检自动禁用/恢复、路由快照缓存与合并推送 | `< 50 ms`，内存/临时 SQLite，零 CPA |
| **凭证/供应商配置测试** | `FakeCPAGateway` | 凭证改字段/状态/导入/删除与供应商 8 段增删改后，`pool_resources` 与 `router_rules` 一致性 | `< 50 ms`，零 CPA |
| **路由插件测试 & 基准** | 内存 `RouterEngine` | 多厂商混合候选集隔离、未绑定 Key 拦截、乱序版本保护、热路径纳秒级 Benchmark | `< 10 ms`，零 CGO 宿主依赖 |
| **本地真实 CPA 联调** | 真实 `CLIProxyAPI v8.1.4` + `cpa-pool-router.so` | 仅在发布前执行一次端到端冒烟验证 | 秒级 |

---

## 八、分阶段落地计划

1. **阶段 1：薄封装接口与统一资源模型（`internal/pool`）**
   - 建立 `CPAGateway` 接口及 CPA HTTP 实现、`AdapterRegistry` 与各供应商 adapter（`codex`、`claude`、`antigravity`、`kimi`、`xai`、`devin`、`meta`、`openai_compat`、`api_key_provider`、`generic`）；
   - 新增 SQLite 迁移/干净 Schema（`pool_resources`、`pool_resource_windows`、泛化 `plans`）与 `PoolSyncService`。
2. **阶段 2：改造三大配置模块 + 计划引擎 + 路由插件**
   - 将凭证管理、供应商管理、账号巡检迁移到 `CPAGateway` + `AdapterRegistry`（完整保留配置功能，剥离重置券与强刷 Token）；
   - 将计划引擎切换为面向 `PoolResource`，将路由插件泛化为全凭证/全供应商并更名为 `cpa-pool-router`。
3. **阶段 3：全面更名为 `cpa-pool` + 前端适配**
   - Go module、`cmd/cpa-pool`、环境变量 `CPA_POOL_*`、DB `cpa_pool.sqlite3`、Docker/CI、文档与前端品牌全面更名；
   - 前端 `PlansView` 升级为全资源选择器（按 `capabilities` 动态表单），凭证/供应商/巡检页对接新薄封装接口。
4. **阶段 4：全量测试与发布验证**
   - 补齐 `FakeCPAGateway` 全链路单测与各 Adapter 单测；
   - 跑通后端全量测试 + `-race` + 低配性能压测、插件 Benchmark、前端 lint/build/smoke tests，以及本地 Release + CPA v8.1.4 实测。
