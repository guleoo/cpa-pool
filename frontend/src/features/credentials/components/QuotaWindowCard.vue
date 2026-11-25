<script setup lang="ts">
import { computed } from 'vue'
import { NProgress } from 'naive-ui'
import {
  Binary,
  Boxes,
  Calendar,
  ChartNoAxesCombined,
  Check,
  CircleHelp,
  Clock,
  DatabaseZap,
  DollarSign,
  Shield,
  ShieldCheck,
  Timer,
  TrendingUp,
} from 'lucide-vue-next'
import { formatCompact, formatDateTime, formatUsd } from '@/shared/utils/format'
import type { AccountDetailQuotaWindow } from '../model/accountDetailViewModel'
import type { AccountDetailWindowUsageSummary } from '../model/accountQuotaWindowUsagePresentation'
import { useDetailI18n } from '../model/detailI18n'
const props = defineProps<{ window: AccountDetailQuotaWindow }>()
const { d, t, isEnglish } = useDetailI18n()
const q = computed(() => props.window)
const icon = computed(() =>
  q.value.group === 'model'
    ? Boxes
    : ({
        five_hour: Timer,
        daily: Clock,
        weekly: Calendar,
        monthly: Calendar,
        billing: Calendar,
        payg: DollarSign,
        product: Boxes,
        summary: DatabaseZap,
      }[q.value.kind] ?? CircleHelp),
)
const percent = (value: number | null) =>
  value === null || !Number.isFinite(value) ? '—' : `${value.toFixed(0)}%`
function range(from: number | null | undefined, to: number | null | undefined) {
  if (!from || !to || from >= to) return '—'
  const formatter = new Intl.DateTimeFormat(
    isEnglish.value ? 'en-US' : 'zh-CN',
    { month: '2-digit', day: '2-digit', hour: '2-digit', minute: '2-digit' },
  )
  return `${formatter.format(from)} — ${formatter.format(to)}`
}
const currentRange = computed(() =>
  range(
    q.value.cycleStartMs ?? q.value.currentUsage?.fromMs,
    q.value.cycleEndMs ?? q.value.currentUsage?.toMs,
  ),
)
const previousRange = computed(() =>
  range(q.value.previousUsage?.fromMs, q.value.previousUsage?.toMs),
)
const knownBoundary = computed(() =>
  ['fixed', 'calendar', 'rolling'].includes(q.value.windowMode),
)
const modelHasUsableUsage = computed(
  () =>
    q.value.modelScope?.complete !== false &&
    Boolean(
      q.value.currentUsage?.matched ||
      q.value.previousUsage?.matched ||
      q.value.forecast,
    ),
)
const warning = computed(() => {
  if (q.value.modelScope?.complete === false)
    return d('accounts.detail_scope_unknown')
  if (!knownBoundary.value)
    return d('accounts.detail_window_boundary_incomplete')
  if (
    [q.value.currentUsage, q.value.previousUsage].some(
      (usage) => usage && usage.scopeMatchStatus !== 'complete',
    )
  )
    return d('accounts.detail_scope_incomplete')
  if (q.value.stale) return d('accounts.detail_quota_snapshot_stale')
  if (q.value.group === 'model' && !modelHasUsableUsage.value)
    return d('accounts.detail_model_window_usage_unavailable')
  return ''
})
const columns = computed(() => [
  {
    key: 'previous',
    title:
      q.value.previousPeriod === 'previous_equal_range'
        ? d('accounts.detail_previous_equal_range')
        : d('accounts.detail_previous_usage'),
    subtitle: previousRange.value,
    usage: q.value.previousUsage,
  },
  {
    key: 'current',
    title: d('accounts.detail_current_used'),
    subtitle: currentRange.value,
    usage: q.value.currentUsage,
  },
])
function usageMetrics(usage: AccountDetailWindowUsageSummary) {
  return [
    {
      key: 'requests',
      label: d('accounts.detail_total_requests'),
      value: formatCompact(usage.totalRequests),
      icon: ChartNoAxesCombined,
      tone: 'Blue',
    },
    {
      key: 'tokens',
      label: d('accounts.detail_total_tokens'),
      value: formatCompact(usage.totalTokens),
      icon: Binary,
      tone: 'Teal',
    },
    {
      key: 'cost',
      label: d('accounts.detail_total_cost'),
      value: Number.isFinite(usage.totalCost)
        ? formatUsd(usage.totalCost)
        : '—',
      icon: DollarSign,
      tone: 'Amber',
    },
    {
      key: 'success',
      label: d('accounts.detail_success_rate'),
      value:
        usage.successRate === null ? '—' : `${usage.successRate.toFixed(1)}%`,
      icon: Check,
      tone: 'Green',
    },
  ]
}
const forecastMetrics = computed(() =>
  q.value.forecast
    ? [
        {
          key: 'requests',
          label: d('accounts.detail_forecast_requests'),
          value: formatCompact(q.value.forecast.requests),
          icon: ChartNoAxesCombined,
          tone: 'Blue',
        },
        {
          key: 'tokens',
          label: d('accounts.detail_forecast_tokens'),
          value: formatCompact(q.value.forecast.tokens),
          icon: Binary,
          tone: 'Teal',
        },
        {
          key: 'cost',
          label: d('accounts.detail_forecast_cost'),
          value: formatUsd(q.value.forecast.cost),
          icon: DollarSign,
          tone: 'Amber',
        },
      ]
    : [],
)
const forecastSubtitle = computed(() =>
  q.value.forecast?.basis === 'previous'
    ? t(
        '以上一窗口实际用量为依据',
        'Based on actual usage in the previous window',
      )
    : t(
        '按当前用量与额度进度估算',
        'Estimated from current usage and quota progress',
      ),
)
</script>
<template>
  <div
    class="card"
    :class="`${q.group}Card`"
    :data-quota-card-mode="q.group"
    :data-quota-window-mode="q.windowMode"
  >
    <div class="header">
      <div class="headerMain">
        <span
          class="windowIcon"
          :data-quota-window-icon="q.group === 'model' ? 'model' : q.kind"
        ><component :is="icon" :size="18" /></span>
        <div class="headerLabel">
          <div class="titleRow">
            <strong class="titleLabel" :title="q.label">{{
              q.label
            }}</strong><span
              v-if="q.resetAtMs"
              class="resetBadge"
              :title="formatDateTime(new Date(q.resetAtMs).toISOString())"
            >{{
              d('accounts.detail_quota_reset_at', {
                time: formatDateTime(new Date(q.resetAtMs).toISOString()),
              })
            }}</span>
          </div>
          <span v-if="q.description" class="subtitle" :title="q.description">{{
            q.description
          }}</span>
          <span v-else-if="q.windowMode === 'rolling'" class="subtitle">{{
            currentRange
          }}</span>
        </div>
      </div>
      <div class="headerAside">
        <div class="remaining">
          <span>{{
            d('accounts.detail_quota_remaining_label')
          }}</span><strong>{{ percent(q.remainingPercent) }}</strong>
        </div>
      </div>
    </div>
    <div class="bar">
      <n-progress
        type="line"
        :percentage="Math.min(100, Math.max(0, q.remainingPercent ?? 0))"
        :show-indicator="false"
        :height="6"
        :color="
          q.remainingPercent !== null && q.remainingPercent >= 70
            ? 'var(--cpa-success)'
            : q.remainingPercent !== null && q.remainingPercent >= 30
              ? 'var(--cpa-accent-orange)'
              : 'var(--cpa-danger)'
        "
      />
    </div>
    <p v-if="warning" class="modelEmptyUsage" data-quota-window-warning="true">
      {{ warning }}
    </p>
    <div
      v-if="
        q.group !== 'other' &&
          knownBoundary &&
          (q.group !== 'model' || modelHasUsableUsage)
      "
      class="compareColumns"
      :data-quota-standard-comparison="q.group === 'standard'"
      :data-quota-model-comparison="q.group === 'model'"
    >
      <div
        v-for="column in columns"
        :key="column.key"
        class="compareColumn"
        :data-quota-usage-period="column.key"
      >
        <div class="compareColumnTitle">
          <DatabaseZap :size="14" />{{ column.title }}
        </div>
        <div class="compareColumnSubtitle" :title="column.subtitle">
          {{ column.subtitle }}
        </div>
        <div v-if="column.usage?.matched" class="compareList">
          <div
            v-for="metric in usageMetrics(column.usage)"
            :key="metric.key"
            class="compareItem"
          >
            <span class="rowIcon" :class="`rowIcon${metric.tone}`"><component :is="metric.icon" :size="13" /></span><span class="metricLabel">{{ metric.label }}</span><strong class="metricValue">{{ metric.value }}</strong>
          </div>
        </div>
        <div v-else class="emptyState">
          {{
            column.usage?.syncStatus === 'empty'
              ? d('accounts.detail_model_window_empty_usage')
              : d('accounts.detail_window_stats_empty')
          }}
        </div>
      </div>
      <div
        class="compareColumn compareColumnPrediction"
        data-quota-usage-period="forecast"
      >
        <div class="compareColumnTitle">
          <TrendingUp :size="14" />{{ d('accounts.detail_current_forecast') }}
        </div>
        <div
          class="compareColumnSubtitle"
          :title="q.forecast ? forecastSubtitle : undefined"
        >
          {{ q.forecast ? forecastSubtitle : '—' }}
        </div>
        <div v-if="q.forecast" class="compareList">
          <div
            v-for="metric in forecastMetrics"
            :key="metric.key"
            class="compareItem"
          >
            <span class="rowIcon" :class="`rowIcon${metric.tone}`"><component :is="metric.icon" :size="13" /></span><span class="metricLabel">{{ metric.label }}</span><strong class="metricValue">{{ metric.value }}</strong>
          </div>
        </div>
        <div v-else class="emptyState">
          {{
            t(
              '缺少可靠的窗口用量或额度进度，暂不预测。',
              'No reliable window usage or quota progress is available for a forecast.',
            )
          }}
        </div>
        <div v-if="q.forecast" class="forecastNotice">
          {{ d('accounts.detail_forecast_success_rate_unavailable') }}
        </div>
      </div>
    </div>
    <div v-if="q.group === 'other'" class="meta">
      <span>{{ d('accounts.detail_used') }}: {{ percent(q.usedPercent) }}</span>
    </div>
    <div class="sourceMeta">
      <div class="sourceMetaMain">
        <span class="sourceMetaItem"><DatabaseZap :size="14" />{{
          t('CPA 实时查询', 'CPA live query')
        }}</span><span class="sourceMetaItem"><Clock :size="13" />{{
          q.observedAtMs
            ? formatDateTime(new Date(q.observedAtMs).toISOString())
            : '—'
        }}</span><span class="sourceMetaSyncLabel">{{
          d('accounts.detail_quota_latest_observation_time')
        }}</span><span class="sourceMetaItem"><component
          :is="
            ['exact', 'derived'].includes(q.boundaryAccuracy)
              ? ShieldCheck
              : Shield
          "
          :size="13"
        />{{ d(`accounts.quota_boundary_${q.boundaryAccuracy}`) }}</span>
      </div>
    </div>
  </div>
</template>
<style scoped src="./plus-detail-window.css"></style>
