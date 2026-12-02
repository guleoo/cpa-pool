# 计划模式（Plan Mode）与路由隔离指南

计划模式是 **CPA-Pool** 的核心资源分配机制。它替代了传统粗粒度的“用户总余额”模型，直接以 **单个上游凭证或 AI 供应商** 为中心构建预算池，并通过 CPA 原生插件 `cpa-pool-router` 实现密钥级隔离路由。

---

## 1. 核心规则总览

| 维度 | 规则说明 |
| --- | --- |
| **资源绑定** | 每个计划严格绑定资源池中的 **1 个凭证** 或 **1 个 AI 供应商**（支持全平台，不限于 Codex） |
| **凭证占比切分** | 同一凭证下所有启用计划的 `resource_share_percent` 之和建议 **`<= 100%`**；超过时计划编辑器警告并需确认，启用计划时提示，服务端不拦截（各计划预算合计会超过凭证实际额度）。无额外保护阈值，如需留 2% 缓冲直接分配 `98%` 即可 |
| **计划级预算模式** | 二选一：`window_forecast`（基于官方窗口额度百分比反推总额，无观测时按 `baseline_usd` 兜底）或 `fixed`（固定总额） |
| **计划级成员分配** | 严格二选一：**占比模式（`percent`）**（成员占比之和 `<= 100%`）或 **固定余额模式（`fixed`）**（允许超售提示） |
| **可用模型** | 计划可限定可用模型（`allowed_models`，空表示全部模型）；末尾 `*` 按前缀匹配，忽略 `(high)` 等推理强度后缀 |
| **扣费优先级** | 计划可设置 `priority`（0–100，默认 0），成员同时加入多个计划时数值越大越先扣费 |
| **用户 API Key** | 用户创建的每把 API Key **不单独绑定计划**，自动享有该用户所属的**全部有效计划** |
| **未绑定密钥策略** | 默认**拦截不放行**（`default_allow_unbound = false`），可在路由插件弹窗中按需调整 |
| **请求转发边界** | 不做 `/v1` 透明代理，客户端直连 CPA，路由插件在 CPA 内部执行隔离选号 |

---

## 2. 预算模式与动态推算规则

### 2.1 动态窗口推算（`window_forecast`）

适用于具备 `Capabilities.WindowQuota = true` 的凭证资源（Codex、Claude、Antigravity、Kimi、xAI、Devin、Meta 等）。窗口预测总额 `T` **只在凭证侧由后端状态机算一次**（`pool.ObserveWindowForecast`），写入 `pool_resource_windows` 后统一同步给凭证卡片与所有绑定该凭证的计划，不再另行派生第二套估算，也**不扣除额外安全缓冲系数**：

1. 当 CPA-Pool 通过凭证额度查询、账号巡检或后台刷新观测到某窗口的 `used_percent`（记为 `p`，上报步长 `step`，整数百分比时为 `1`）与当前周期累计费用 `current_cost_usd`（记为 `C`）时，由状态机推算斜率 `K`（每 100% 配额对应的美元）并输出本周期本地成本总额 `T`（已花 + 预计剩余）：
   - **原点模式（`OriginOK = true` 且 `p >= 3%`、`C > 0`）**：
     ```text
     K = 100 × C / (p + step / 2)
     T = K
     forecast_remaining_usd = max(0, T - C)
     ```
     记为 `basis = "quota"`。
   - **分段模式（`OriginOK = false` 且当前分段跨度 `Δp >= 5%`、`ΔC > 0`）**：存在池外用量、价格/模型比例变化或中途重置导致原点区间矛盾时，用最近分段的增量斜率 `K_seg = 100 × ΔC / Δp` 估算剩余，并以「已花 + 预计剩余」作为本周期总额：
     ```text
     T = C + K_seg × (1 - (p + step / 2) / 100)
     forecast_remaining_usd = max(0, T - C)
     ```
     保证 `T >= C`，记为 `basis = "quota"`。
   - **预热冻结（`warmup`）**：新分段跨度尚未达到 `5%` 时，沿用上次保存的斜率 `K` 计算 `T = C + K × (1 - (p + step / 2) / 100)`，记为 `basis = "warmup"`。
   - **已耗尽（`p >= 100`）**：冻结上次算出的 `T`（避免耗尽后使用额外 Credits 把额度预估继续撑大），`forecast_remaining_usd = 0`；若本周期从未算出过 `T` 则返回无预测。
   - **上游进入新周期**：清空状态机与 `T`，不复用上一周期的容量。
2. **展示与兜底**：
   - 凭证卡片直接展示后端同步过来的 `T`（并将请求数/Token 按 `T / C` 同比例缩放；无 `T` 时回退显示上一周期实际用量）。
   - 计划侧在无有效 `T` 时，回退使用管理员配置的 **额度基线 `baseline_usd`**（`basis = "baseline"`）。
3. 当计划绑定 `monthly` 窗口且上游原生仅有周/日窗口时：
   - 优先按周窗口推算值 `T × (30 / 7)` 外推（`basis = "weekly_extrapolated"`）；
   - 其次按日窗口推算值 `T × 30` 外推（`basis = "daily_extrapolated"`）；
   - 否则回退 `baseline_usd`。
4. **跨窗口限额**：上游同时执行同一资源的所有窗口，因此绑定窗口 W 的预算还会受其他窗口约束。对每个满足以下条件的窗口 K：
   - K 覆盖 W 的模型范围（K 适用于全部模型，或与 W 的模型范围相同）；
   - K 不早于 W 重置（K 的剩余额度在 W 本周期内不会被补充）；
   - K 有同步过来的推算剩余额度 `forecast_remaining_usd`，或已用尽（`remaining_percent = 0`，此时剩余视为 0）。

   计划窗口预算取：
   ```text
   effective_window_usd = min(effective_window_usd, W.current_cost_usd + K.forecast_remaining_usd)
   ```
   即「W 中已花费 + K 还允许的额度」。生效时 `basis = "capped:<K 的窗口键>"`。例如绑定 5 小时窗口、但周额度只剩少量时，计划预算会被压到周剩余额度。固定余额分配的成员额度不受影响，只影响占比分配与超额提示。
5. 计划最终可用预算池（无任何额外缓冲系数，如占 `98%` 即 `T × 98%`，另一计划占 `96%` 即 `T × 96%`）：
   ```text
   effective_pool_usd = effective_window_usd × (resource_share_percent / 100)
   ```

### 2.2 固定总额（`fixed`）

适用于所有 AI 供应商（如 OpenAI-Compatible、API-Key 供应商）或希望采用固定额度的任意凭证：
- `effective_pool_usd = baseline_usd × (resource_share_percent / 100)`（供应商资源占比固定为 `100%`）。

---

## 3. 周期模式（`cycle_mode`）

| 模式 | 适用范围 | 行为说明 |
| --- | --- | --- |
| `follow_resource` | 支持 `FollowCycle` 且绑定具体官方窗口（如 `5h`、`daily`、`weekly`，不含 `monthly`）的凭证 | 自动对齐上游官方窗口重置时间 `reset_at_ms`；内置 **±30 秒抖动容忍**，防止上游时间戳微跳导致误清零；真正跨窗口后自动将成员 `used_usd` 归零并恢复路由权限 |
| `fixed_cycle` | 所有资源 | 按自定义时长循环（窗口预算和固定预算均至少 300 秒），可选设置整体生效起止时间 `starts_at` / `ends_at` |
| `one_time` | 所有资源 | 在指定的 `[starts_at, ends_at)` 单次时间段内生效，过期后自动停止路由与扣费 |
| `never_expires` | 所有资源 | 启用后持续生效，成员余额可手动恢复 |

管理员可在计划预览中重置成员余额。固定周期和单次时段也可从重置时刻重新建立周期。固定周期保留计划总截止时间，单次时段沿用原时长。

---

## 4. 成员分配模式与防抖重算

在创建或编辑计划时，必须选择一种成员分配模式：

- **占比模式（`percent`）**：
  - 每位成员配置 `share_percent`（全部成员之和 `<= 100%`）。
  - 成员目标余额 = `effective_pool_usd × (share_percent / 100)`。
  - 后台 `PlanRunner` 按 `recalc_interval_minutes` 定时重算；当 `|目标余额 - 当前分配余额| < tolerance_usd` 时保持原值不动，避免余额数字频繁微小跳动。管理员点击「重算」时强制忽略容差立即生效。
- **固定余额模式（`fixed`）**：
  - 每位成员配置确定的 `fixed_balance_usd`，不受上游动态窗口推算波动影响。
  - 若成员固定余额总和超过 `effective_pool_usd`，界面给出超售提醒，仍允许保存（适配团队超售场景）。

---

## 5. 多计划共存时的路由与扣费优先级

假设用户 Alice 同时加入了两个计划：
- 计划 A：绑定 `cred:codex:idx-a`（剩余 `$10`）
- 计划 B：绑定 `provider:openai-compatible-openrouter`（剩余 `$8`）

1. **路由阶段（`cpa-pool-router`）**：
   - Alice 的任意一把 API Key 都会下发 `[计划 A 目标, 计划 B 目标]`。
   - 当 Alice 请求 Codex 模型时，插件仅放行 `codex-a`，绝不选到同集群中的 `codex-b`；
   - 当 Alice 请求 OpenRouter 模型时，插件仅放行 `openai-compatible-openrouter`；
   - 若计划限定了可用模型，该计划的目标只服务这些模型；Alice 的所有计划都不允许的模型会在请求入口直接返回 403 `model_not_allowed`；
   - 若某模型同时被两者支持，插件排除所有未授权候选，并委托 CPA 内置 `round-robin` / `fill-first` 在两者间调度。
2. **计费归属阶段（`cpa-pool`）**：
   - 收到 CPA 用量事件后，按对应资源的 `ProviderAdapter.MatchUsage` 精确匹配实际命中的凭证或供应商；
   - 只在允许该请求模型的计划中选择；若同一用户叠加了多个符合条件的有效计划，按以下顺序选择**一个**计划扣费（不会重复扣费）：
     1. 未耗尽的计划优先；
     2. 扣费优先级 `priority` 高的优先；
     3. 限定了可用模型的计划优先于允许全部模型的计划（专用计划先用于其模型）；
     4. 当前周期结束时间早的优先（永不过期的计划最后）；
     5. 创建较早的计划优先。
   - 单次请求成本超过所选计划剩余额度时，全部成本仍记到该计划，计划会略微超出预算；
   - 当某计划余额归零时，该成员 `exhausted = true`，系统立即异步推送最新规则到 `cpa-pool-router`，摘除该计划目标（Alice 其余仍有余额的计划不受影响）。

---

## 6. 推荐配置流程

1. 进入 **系统设置**，填写 CPA 管理地址与 Management Key，启用用量订阅采集。
2. 进入 **计划管理**，点击右上角 **同步资源池**（`POST /api/pool/sync`），将 CPA 中全部凭证与供应商同步进 `pool_resources`。
3. 点击 **新建计划**：筛选并选择一个资源 → 选择预算/窗口/周期/分配模式 → 添加成员并保存。
4. 点击 **路由插件**，复制 `config.yaml` 片段到 CPA 配置并重启/加载 `cpa-pool-router.so`，点击 **立即推送规则** 验证插件状态显示 `synced_once: true`。
5. 为普通用户创建账号后，用户在 **API 密钥** 页创建的任意密钥即可立即按计划隔离使用。
