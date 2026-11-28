<script setup lang="ts">
import { computed, h, onBeforeUnmount, onMounted, ref } from 'vue'
import { useRouter } from 'vue-router'
import {
  NAlert,
  NButton,
  NDataTable,
  NDrawer,
  NDrawerContent,
  NEmpty,
  NProgress,
  NSpace,
  NSpin,
  NTag,
  useMessage,
  type DataTableColumns,
} from 'naive-ui'
import {
  CalendarClock,
  CircleDollarSign,
  History,
  KeyRound,
  Layers3,
  PieChart,
  RefreshCw,
  Wallet,
} from 'lucide-vue-next'

import { getCurrentUserPlans } from '@/features/users/api/usersApi'
import ProviderIcon from '@/shared/components/ProviderIcon.vue'
import { useI18n } from '@/shared/i18n'
import type {
  CurrentUserPlansResponse,
  UserPlanBrief,
  UserPlanLogItem,
} from '@/shared/types/api'
import { formatDateTime, formatInteger, formatUsd } from '@/shared/utils/format'

const router = useRouter()
const message = useMessage()
const { errorText, t } = useI18n()

const loading = ref(false)
const summary = ref<CurrentUserPlansResponse | null>(null)
const logsDrawerVisible = ref(false)

let refreshTimer: ReturnType<typeof setInterval> | null = null

const plans = computed<UserPlanBrief[]>(() => summary.value?.plans ?? [])
const logs = computed<UserPlanLogItem[]>(() => summary.value?.logs ?? [])

const overallConsumedPercent = computed(() => {
  const allocated = summary.value?.total_allocated_usd ?? 0
  const used = summary.value?.total_used_usd ?? 0
  if (allocated <= 0) return 0
  return Math.min(100, Math.round((used / allocated) * 100))
})

const summaryMetrics = computed(() => {
  const s = summary.value
  const totalPlans = plans.value.length
  const activeCount = s?.active_plan_count ?? 0
  const eligibleCount = s?.eligible_plan_count ?? 0
  const totalAllocated = s?.total_allocated_usd ?? 0
  const totalUsed = s?.total_used_usd ?? 0
  const totalRemaining = s?.total_remaining_usd ?? 0

  return [
    {
      key: 'active',
      label: t('当前可用计划', 'Eligible Plans'),
      value: `${formatInteger(eligibleCount)} / ${formatInteger(activeCount)}`,
      footnote: t(`共分配 ${formatInteger(totalPlans)} 个计划`, `${formatInteger(totalPlans)} total assigned`),
      tone: eligibleCount > 0 ? 'teal' : 'orange',
      icon: PieChart,
    },
    {
      key: 'allocated',
      label: t('本周期总额度', 'Cycle Budget'),
      value: formatUsd(totalAllocated),
      footnote: t('生效计划合计分配预算', 'Across active plans'),
      tone: 'blue',
      icon: Layers3,
    },
    {
      key: 'used',
      label: t('本周期已消费', 'Cycle Consumed'),
      value: formatUsd(totalUsed),
      footnote: t(`整体进度 ${overallConsumedPercent.value}%`, `${overallConsumedPercent.value}% of cycle budget`),
      tone: overallConsumedPercent.value >= 90 ? 'orange' : 'purple',
      icon: CircleDollarSign,
    },
    {
      key: 'remaining',
      label: t('当前可用余额', 'Remaining Balance'),
      value: formatUsd(totalRemaining),
      footnote: t('自动应用于你名下全部 API 密钥', 'Shared across all your API keys'),
      tone: totalRemaining > 0 ? 'green' : 'warning',
      icon: Wallet,
    },
  ]
})

function windowLabel(wk: string): string {
  switch (wk) {
    case '5h':
      return t('5小时窗口', '5h Window')
    case 'daily':
      return t('日窗口', 'Daily Window')
    case 'weekly':
      return t('周窗口', 'Weekly Window')
    case 'monthly':
      return t('月窗口', 'Monthly Window')
    case 'none':
    case '':
      return t('固定预算', 'Fixed Budget')
    default:
      return wk
  }
}

function cycleModeLabel(plan: UserPlanBrief): string {
  if (plan.cycle_mode === 'one_time') return t('单次时间段', 'One-time')
  if (plan.cycle_mode === 'follow_resource') return t('跟随资源周期', 'Follow Resource')
  if (plan.budget_mode === 'window_forecast') {
    if (plan.window_key === '5h') return t('固定 5h 循环', 'Fixed 5h')
    if (plan.window_key === 'daily') return t('固定 24h 循环', 'Fixed 24h')
    if (plan.window_key === 'weekly') return t('固定 7天 循环', 'Fixed 7d')
    if (plan.window_key === 'monthly') return t('固定月循环', 'Fixed Monthly')
  }
  const dur = plan.cycle_duration_seconds ?? 0
  if (dur > 0) {
    const hrs = Math.round(dur / 3600)
    if (hrs % 24 === 0 && hrs >= 24) {
      return t(`每 ${hrs / 24} 天循环`, `Every ${hrs / 24}d`)
    }
    return t(`每 ${hrs} 小时循环`, `Every ${hrs}h`)
  }
  return t('固定循环', 'Fixed Cycle')
}

function poolBasisLabel(basis: string): string {
  switch (basis) {
    case 'quota':
      return t('实时窗口推算', 'Live Forecast')
    case 'previous':
      return t('上周期窗口推算', 'Prev Cycle Forecast')
    case 'weekly_extrapolated':
      return t('周推算月折算', 'Weekly Extrapolated')
    case 'daily_extrapolated':
      return t('日推算月折算', 'Daily Extrapolated')
    case 'baseline':
      return t('额度基线兜底', 'Baseline Fallback')
    case 'fixed_budget':
      return t('固定总预算', 'Fixed Budget')
    default:
      return basis || '-'
  }
}

function statusBadge(plan: UserPlanBrief): {
  type: 'success' | 'warning' | 'error' | 'default'
  label: string
} {
  if (!plan.enabled) {
    return { type: 'default', label: t('已停用', 'Disabled') }
  }
  if (!plan.active_now) {
    return { type: 'warning', label: t('非周期内', 'Outside Cycle') }
  }
  if (plan.exhausted || plan.remaining_usd <= 0) {
    return { type: 'error', label: t('本周期已用尽', 'Exhausted') }
  }
  return { type: 'success', label: t('生效可用', 'Active') }
}

function planAccentClass(plan: UserPlanBrief): string {
  if (!plan.enabled || !plan.active_now) return 'is-muted'
  if (plan.exhausted || plan.remaining_usd <= 0) return 'is-danger'
  if (plan.consumed_percent >= 80) return 'is-warning'
  return 'is-healthy'
}

function logActionLabel(action: string): string {
  switch (action) {
    case 'cycle_rollover':
      return t('周期切换', 'Cycle Rollover')
    case 'cycle_reset':
      return t('周期重置', 'Cycle Reset')
    case 'recalc':
      return t('余额重算', 'Recalculated')
    case 'exhausted':
      return t('额度耗尽', 'Exhausted')
    default:
      return action
  }
}

const logColumns = computed<DataTableColumns<UserPlanLogItem>>(() => [
  {
    title: t('时间', 'Time'),
    key: 'created_at',
    width: 162,
    render: (r) => formatDateTime(r.created_at),
  },
  {
    title: t('计划', 'Plan'),
    key: 'plan_name',
    width: 150,
    ellipsis: { tooltip: true },
    render: (r) => r.plan_name || `#${r.plan_id}`,
  },
  {
    title: t('动作', 'Action'),
    key: 'action',
    width: 105,
    render: (r) => {
      const typeMap: Record<string, 'success' | 'warning' | 'error' | 'info' | 'default'> = {
        cycle_rollover: 'info',
        cycle_reset: 'success',
        recalc: 'default',
        exhausted: 'warning',
      }
      return h(
        NTag,
        { size: 'small', bordered: false, type: typeMap[r.action] ?? 'default' },
        { default: () => logActionLabel(r.action) },
      )
    },
  },
  {
    title: t('额度变化', 'Balance Delta'),
    key: 'delta',
    width: 165,
    render: (r) =>
      r.new_balance_usd !== null
        ? `${formatUsd(r.previous_balance_usd ?? 0)} → ${formatUsd(r.new_balance_usd)}`
        : '-',
  },
  {
    title: t('说明', 'Reason'),
    key: 'reason',
    ellipsis: { tooltip: true },
  },
])

async function loadPlans(silent = false) {
  if (!silent) loading.value = true
  try {
    summary.value = await getCurrentUserPlans()
  } catch (err) {
    if (!silent) {
      message.error(errorText(err, '加载我的计划失败', 'Failed to load your plans'))
    }
  } finally {
    if (!silent) loading.value = false
  }
}

onMounted(async () => {
  await loadPlans()
  refreshTimer = setInterval(() => {
    if (!document.hidden) {
      void loadPlans(true)
    }
  }, 20_000)
})

onBeforeUnmount(() => {
  if (refreshTimer) {
    clearInterval(refreshTimer)
    refreshTimer = null
  }
})
</script>

<template>
  <section class="page my-plans-page">
    <div class="page-header">
      <div>
        <h1 class="page-title">{{ t('我的计划', 'My Plans') }}</h1>
        <p class="page-subtitle">
          {{ t('查看你所属的生效计划、周期预算进度与当前可用余额', 'View your assigned plans, cycle progress, and remaining balances') }}
        </p>
      </div>
      <NSpace>
        <NButton secondary @click="logsDrawerVisible = true">
          <template #icon><History :size="15" /></template>
          {{ t('变更记录', 'Activity') }}
          <span v-if="logs.length > 0" class="count-pill">{{ logs.length }}</span>
        </NButton>
        <NButton secondary @click="router.push('/account/keys')">
          <template #icon><KeyRound :size="15" /></template>
          {{ t('管理密钥', 'API Keys') }}
        </NButton>
        <NButton secondary :loading="loading" @click="loadPlans()">
          <template #icon><RefreshCw :size="15" /></template>
          {{ t('刷新', 'Refresh') }}
        </NButton>
      </NSpace>
    </div>

    <div class="metric-grid my-plan-metrics">
      <div
        v-for="metric in summaryMetrics"
        :key="metric.key"
        class="metric-card"
        :class="`is-${metric.tone}`"
      >
        <div class="metric-icon" aria-hidden="true">
          <component :is="metric.icon" :size="20" :stroke-width="2.2" />
        </div>
        <div class="metric-label">{{ metric.label }}</div>
        <div class="metric-value">{{ metric.value }}</div>
        <div class="metric-footnote">{{ metric.footnote }}</div>
      </div>
    </div>

    <NAlert
      v-if="!loading && plans.length > 0 && (summary?.eligible_plan_count ?? 0) === 0"
      type="warning"
      :bordered="false"
    >
      {{
        t(
          '你当前暂无可用余额的生效计划，新发起的模型请求会被路由插件拦截，待周期重置或管理员调整后自动恢复。',
          'You currently have no active plan with remaining balance. New requests will be blocked until cycle reset or quota update.',
        )
      }}
    </NAlert>

    <NSpin :show="loading && plans.length === 0">
      <div v-if="!loading && plans.length === 0" class="panel empty-panel">
        <NEmpty
          :description="
            t(
              '你尚未被分配到任何计划，请联系管理员为你加入计划后即可使用名下 API 密钥调用模型。',
              'No plans have been assigned to your account yet. Contact an administrator to join a plan.',
            )
          "
        >
          <template #extra>
            <NButton secondary @click="router.push('/account/keys')">
              {{ t('查看我的 API 密钥', 'View My API Keys') }}
            </NButton>
          </template>
        </NEmpty>
      </div>

      <div v-else class="my-plans-grid">
        <article
          v-for="plan in plans"
          :key="plan.plan_id"
          class="panel my-plan-card"
          :class="planAccentClass(plan)"
        >
          <div class="card-head">
            <div class="card-title-row">
              <ProviderIcon :provider="plan.resource_provider || 'openai'" :size="22" />
              <div class="card-title-copy">
                <h2 class="card-title">{{ plan.plan_name }}</h2>
                <div class="card-resource-line">
                  <span>{{ plan.resource_kind === 'credential' ? t('凭证', 'Credential') : t('AI 供应商', 'AI Provider') }}</span>
                  <span class="dot-sep">·</span>
                  <span>{{ plan.resource_label || plan.resource_provider }}</span>
                </div>
              </div>
            </div>
            <NSpace :size="6" class="card-badges">
              <NTag size="small" :bordered="false" :type="statusBadge(plan).type">
                {{ statusBadge(plan).label }}
              </NTag>
              <NTag v-if="plan.resource_status === 'missing'" size="small" :bordered="false" type="error">
                {{ t('资源离线', 'Offline') }}
              </NTag>
              <NTag size="small" :bordered="false" type="info">
                {{
                  plan.allocation_mode === 'percent'
                    ? t(`占比 ${plan.share_percent}%`, `Share ${plan.share_percent}%`)
                    : t('固定余额', 'Fixed')
                }}
              </NTag>
            </NSpace>
          </div>

          <p v-if="plan.description" class="card-desc">{{ plan.description }}</p>

          <div class="quota-progress-block">
            <div class="quota-progress-head">
              <span class="quota-remaining-label">
                {{ t('剩余可用', 'Remaining') }}
                <strong class="quota-remaining-val">{{ formatUsd(plan.remaining_usd) }}</strong>
              </span>
              <span class="quota-ratio-text">
                {{ formatUsd(plan.used_usd) }} / {{ formatUsd(plan.allocated_usd) }}
                ({{ Math.min(100, Math.round(plan.consumed_percent)) }}%)
              </span>
            </div>
            <NProgress
              type="line"
              :percentage="Math.min(100, Math.round(plan.consumed_percent))"
              :status="plan.exhausted || plan.remaining_usd <= 0 ? 'error' : plan.consumed_percent >= 80 ? 'warning' : 'success'"
              :show-indicator="false"
              :height="8"
              :border-radius="999"
            />
          </div>

          <div class="card-meta-grid">
            <div class="meta-cell">
              <span class="meta-label">
                <CalendarClock :size="13" />
                {{ t('窗口与周期', 'Window & Cycle') }}
              </span>
              <strong class="meta-value">{{ windowLabel(plan.window_key) }} · {{ cycleModeLabel(plan) }}</strong>
              <small v-if="plan.current_cycle_start_at && plan.current_cycle_end_at" class="meta-sub">
                {{ formatDateTime(plan.current_cycle_start_at) }} ~ {{ formatDateTime(plan.current_cycle_end_at) }}
              </small>
            </div>
            <div class="meta-cell">
              <span class="meta-label">{{ t('预算来源', 'Budget Basis') }}</span>
              <strong class="meta-value">{{ poolBasisLabel(plan.pool_basis) }}</strong>
              <small class="meta-sub">
                <template v-if="plan.allocation_mode === 'percent'">
                  {{ t(`计划总池 ${formatUsd(plan.effective_pool_usd)} · 占比 ${plan.share_percent}%`, `Pool ${formatUsd(plan.effective_pool_usd)} · ${plan.share_percent}% share`) }}
                </template>
                <template v-else>
                  {{ t(`每周期固定配额 ${formatUsd(plan.allocated_usd)}`, `Fixed ${formatUsd(plan.allocated_usd)} per cycle`) }}
                </template>
              </small>
            </div>
          </div>
        </article>
      </div>
    </NSpin>

    <!-- User Plan Activity Drawer (bounded width) -->
    <NDrawer
      v-model:show="logsDrawerVisible"
      placement="right"
      width="min(780px, calc(100vw - 24px))"
    >
      <NDrawerContent :title="t('我的计划变更记录', 'My Plan Activity Logs')" closable>
        <NEmpty
          v-if="logs.length === 0"
          class="drawer-empty"
          :description="t('暂无周期重置或额度变动记录', 'No cycle reset or balance change records yet')"
        />
        <NDataTable
          v-else
          size="small"
          :columns="logColumns"
          :data="logs"
          :bordered="false"
          :pagination="{ pageSize: 12 }"
          :scroll-x="680"
        />
      </NDrawerContent>
    </NDrawer>
  </section>
</template>

<style scoped>
.my-plan-metrics {
  grid-template-columns: repeat(4, minmax(150px, 1fr));
}

.count-pill {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  min-width: 18px;
  height: 18px;
  margin-left: 6px;
  padding: 0 5px;
  border-radius: 999px;
  background: var(--cpa-primary-weak);
  color: var(--cpa-primary);
  font-size: 11px;
  font-weight: 700;
}

.empty-panel {
  padding: 56px 20px;
}

.my-plans-grid {
  display: grid;
  grid-template-columns: repeat(auto-fill, minmax(420px, 1fr));
  gap: 16px;
}

.my-plan-card {
  position: relative;
  display: flex;
  flex-direction: column;
  gap: 14px;
  padding: 18px 20px;
}

.my-plan-card::before {
  content: '';
  position: absolute;
  inset: 0 0 auto 0;
  height: 3px;
  background: var(--cpa-border-strong);
}

.my-plan-card.is-healthy::before {
  background: var(--cpa-success);
}

.my-plan-card.is-warning::before {
  background: var(--cpa-accent-orange);
}

.my-plan-card.is-danger::before {
  background: var(--cpa-danger);
}

.my-plan-card.is-muted {
  opacity: 0.76;
}

.card-head {
  display: flex;
  align-items: flex-start;
  justify-content: space-between;
  gap: 12px;
}

.card-title-row {
  display: flex;
  align-items: center;
  gap: 10px;
  min-width: 0;
}

.card-title-copy {
  min-width: 0;
}

.card-title {
  margin: 0;
  color: var(--cpa-text-strong);
  font-size: 16px;
  font-weight: 700;
  line-height: 1.25;
}

.card-resource-line {
  display: flex;
  align-items: center;
  gap: 5px;
  margin-top: 3px;
  color: var(--cpa-text-muted);
  font-size: 12px;
}

.dot-sep {
  opacity: 0.6;
}

.card-badges {
  flex-shrink: 0;
}

.card-desc {
  margin: 0;
  color: var(--cpa-text-muted);
  font-size: 13px;
  line-height: 1.45;
}

.quota-progress-block {
  display: flex;
  flex-direction: column;
  gap: 8px;
  padding: 12px 14px;
  border: 1px solid var(--cpa-border);
  border-radius: var(--cpa-radius-sm);
  background: var(--cpa-surface-muted);
}

.quota-progress-head {
  display: flex;
  align-items: baseline;
  justify-content: space-between;
  gap: 10px;
  flex-wrap: wrap;
}

.quota-remaining-label {
  display: inline-flex;
  align-items: baseline;
  gap: 6px;
  color: var(--cpa-text-muted);
  font-size: 12.5px;
}

.quota-remaining-val {
  color: var(--cpa-text-strong);
  font-size: 18px;
  font-weight: 760;
  font-variant-numeric: tabular-nums;
}

.quota-ratio-text {
  color: var(--cpa-text-muted);
  font-size: 12.5px;
  font-variant-numeric: tabular-nums;
}

.card-meta-grid {
  display: grid;
  grid-template-columns: repeat(2, minmax(0, 1fr));
  gap: 12px;
  padding-top: 4px;
}

.meta-cell {
  display: flex;
  flex-direction: column;
  gap: 3px;
  min-width: 0;
}

.meta-label {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  color: var(--cpa-text-muted);
  font-size: 12px;
}

.meta-value {
  color: var(--cpa-text-strong);
  font-size: 13px;
  font-weight: 650;
}

.meta-sub {
  color: var(--cpa-text-muted);
  font-size: 11.5px;
  line-height: 1.35;
}

.drawer-empty {
  padding: 48px 16px;
}

@media (max-width: 960px) {
  .my-plan-metrics {
    grid-template-columns: repeat(2, minmax(0, 1fr));
  }

  .my-plans-grid {
    grid-template-columns: 1fr;
  }

  .card-meta-grid {
    grid-template-columns: 1fr;
  }
}
</style>
