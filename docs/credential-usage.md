# 凭证累计用量、窗口观测与重置机制

本文档说明 **CPA-Pool** 中凭证跨保留期累计用量统计、1:N 官方窗口观测（`pool_resource_windows`）以及 Codex 限流重置券的操作边界。

---

## 1. 跨保留期凭证累计用量

凭证管理页的卡片与详情统一展示 **「已归档凭证累计 + 当前保留期请求明细」**，突破请求明细 7/14/30 天保留期限制：

- **原子归档**：当请求明细过期清理时，`credential_usage_totals` 累计更新、`usage_archive_dedup` 去重标记与过期明细删除在**同一 SQLite 事务**内提交。每日六维快照（`usage_snapshots`）会在明细仍在保留期内提前生成历史统计，但不会提前计入凭证累计，避免重复统计。
- **幂等保障**：服务重启、重复触发归档或重复执行历史回填脚本均不会造成重复累计。
- **归属规则**：优先按 `auth_index` 精确归属；缺少 `auth_index` 时回退至同一 `provider` 下唯一的精确文件名/邮箱（Codex 与 OpenAI 同类归并）。若存在冲突索引或多重候选，绝不猜测归属。请求明细中的凭证别名展示复用同一规则。
- **统计与计费分离**：归档时按当时模型价格固化累计费用，保留期内的明细随当前模型价格动态展示；该统计仅供观测，**不影响计划模式已扣金额（`plan_charges`）或单 Key 固定上限（`api_key_quota_charges`）**。

---

## 2. 1:N 官方窗口观测与预测（`pool_resource_windows`）

- 每个凭证在 `pool_resources` 中对应唯一 1 条资源记录，其上游暴露的所有额度窗口（例如 Codex 的 `5h` + `weekly`，或 Claude / Kimi / Antigravity 的多窗口、多模型桶）均统一落盘至 `pool_resource_windows`（主键 `(resource_key, window_key)`）。
- 凭证详情与计划模式共享同一份窗口观测数据：
  - **主动触发**：在凭证管理点击查询额度，或后台账号巡检完成一次探测时，同步更新 `pool_resource_windows`；
  - **增量维护**：每次实时用量事件落库时，O(1) 增量累加对应活跃窗口的 `current_cost_usd` 并刷新 `forecast_total_usd` 与 `forecast_remaining_usd`；
  - **真实覆盖展示**：缺失周期边界或完整用量证据时如实展示状态，不伪造预测数值。

---

## 3. Codex Credits 余额与重置券（`QuotaResetter`）

- **OAuth 剥离与配置保留**：CPA-Pool 不内置 OAuth 登录授权流程，凭证刷新统一经 `CPAGateway.RefreshAuthFile` 调用 CPA 原生 `POST /v0/management/auth-files/refresh`。
- **Credits 与重置次数独立读取**：Codex 凭证的美元 Credits 余额与 `rate_limit_reset_credits` 重置次数彼此独立，由 `CodexAdapter` 经 CPA `POST /v0/management/api-call` 读取。
- **二次确认与安全冷却清除**：
  - 手动消耗重置券必须在凭证详情页显式确认（`confirmed: true`）；
  - 服务端在消费前会重新实时查询重置次数，绝不凭前端缓存卡片直接扣减；
  - 仅当上游明确返回 `reset` 或 `already_redeemed` 时，才调用 CPA 原生 `POST /v0/management/reset-quota` 清除该 `auth_index` 的本地路由冷却状态。

---

## 4. 历史回填脚本（可选）

若存在历史 `sub2api` 归档 JSONL 需要核验回填至 `credential_usage_totals`，可使用仓库内的离线脚本（默认只读，核验无误后加 `--apply` 落库）：

```bash
python3 scripts/backfill_sub2_credential_usage.py \
  --db data/db/cpa_pool.sqlite3 \
  --source <source.jsonl> \
  --source-account cpa \
  --credential-account <operator-confirmed-email>
```

脚本仅处理带精确 `sub2api:usage:<id>` 归档去重标记且已不在明细表中的记录，不会修改快照表、明细表或计划扣费流水。
