<script setup lang="ts">
import { computed, onBeforeUnmount, ref } from 'vue'
import { NButton } from 'naive-ui'
import {
  Binary,
  ChartNoAxesCombined,
  Check,
  DollarSign,
  RefreshCw,
} from 'lucide-vue-next'
import type { AccountDetailViewModel } from '../../model/accountDetailViewModel'
import { isCodexCredential } from '../../model/accountSubscriptionPresentation'
import { getQuotaResetRemainingDuration } from '../../model/quotaResetPresentation'
import { useDetailI18n } from '../../model/detailI18n'
import { formatCompact, formatDateTime, formatUsd } from '@/shared/utils/format'
import QuotaWindowCard from '../QuotaWindowCard.vue'
const props = defineProps<{
  detailView: AccountDetailViewModel
  windowUsageError: string
  historyRefreshing: boolean
  resetQuotaDisabled: boolean
}>()
const emit = defineEmits<{ refreshHistory: []; resetQuota: [] }>()
const { d, t } = useDetailI18n()
const history = computed(() => props.detailView.history)
const groups = computed(() =>
  [
    {
      key: 'standard',
      title: d('accounts.detail_quota_standard_title'),
      description: d('accounts.detail_quota_standard_desc'),
    },
    {
      key: 'model',
      title: d('accounts.detail_quota_model_title'),
      description: d('accounts.detail_quota_model_desc'),
    },
    {
      key: 'other',
      title: d('accounts.detail_quota_other_items'),
      description: d('accounts.detail_quota_other_items_desc'),
    },
  ]
    .map((group) => ({
      ...group,
      windows: props.detailView.quota.windows.filter(
        (window) => window.group === group.key,
      ),
    }))
    .filter(
      (group) =>
        group.windows.length ||
        (group.key === 'standard' && !props.detailView.quota.windows.length),
    ),
)
const metrics = computed(() => [
  {
    key: 'requests',
    icon: ChartNoAxesCombined,
    tone: 'Blue',
    label: d('accounts.detail_total_requests'),
    value: formatCompact(history.value.totalRequests),
    title: String(history.value.totalRequests),
  },
  {
    key: 'tokens',
    icon: Binary,
    tone: 'Teal',
    label: d('accounts.detail_total_tokens'),
    value: formatCompact(history.value.totalTokens),
    title: String(history.value.totalTokens),
  },
  {
    key: 'cost',
    icon: DollarSign,
    tone: 'Amber',
    label: d('accounts.detail_total_cost'),
    value: formatUsd(history.value.totalCost),
  },
  {
    key: 'success',
    icon: Check,
    tone: 'Green',
    label: d('accounts.detail_success_rate'),
    value:
      history.value.successRate === null
        ? '—'
        : `${history.value.successRate.toFixed(2)}%`,
  },
])
const now = ref(Date.now())
const timer = setInterval(() => {
  now.value = Date.now()
}, 60_000)
onBeforeUnmount(() => clearInterval(timer))
const expiries = computed(() =>
  props.detailView.quota.resetCreditExpiries.filter(
    (expiry) => expiry.expiresAtMs > now.value,
  ),
)
const hasResetRecords = computed(
  () =>
    isCodexCredential(props.detailView.identity.provider) &&
    (props.detailView.quota.resetCreditsAvailableCount !== null ||
      props.detailView.quota.resetCreditExpiries.length > 0),
)
function remaining(expires: number) {
  const duration = getQuotaResetRemainingDuration(expires, now.value)
  if (!duration) return ''
  if (duration.unit === 'subminute')
    return d('codex_quota.reset_credit_expiry_remaining_less_than_minute')
  const params = {
    count: duration.value,
    days: duration.value,
    hours: duration.value,
    minutes: duration.value,
  }
  return d(
    `codex_quota.reset_credit_expiry_remaining_${duration.unit}s`,
    params,
  )
}

const time = (value: number | null) =>
  value ? formatDateTime(new Date(value).toISOString()) : '—'
</script>
<template>
  <div class="quotaTab" data-account-quota-tab="true">
    <div class="quotaTabHeader">
      <div class="quotaPageHeading">
        <h2 class="quotaPageTitle">{{ d('accounts.detail_tab_quota') }}</h2>
        <p>{{ d('accounts.detail_quota_window_usage_desc') }}</p>
      </div>
      <div class="quotaTabActions">
        <n-button
          size="small"
          :loading="historyRefreshing"
          @click="emit('refreshHistory')"
        >
          <template #icon><RefreshCw :size="15" /></template>{{ d('accounts.refresh_history') }}
        </n-button>
      </div>
    </div>
    <section class="quotaSummaryPanel" data-account-quota-usage-summary="true">
      <div class="quotaSummaryHeading">
        <h3>{{ d('accounts.detail_total_usage') }}</h3>
        <div class="quotaSummaryMeta">
          <span>{{ d('accounts.detail_usage_time_range') }}</span><strong>{{
            `${time(history.firstSeenMs)} — ${time(history.lastSeenMs)}`
          }}</strong>
        </div>
      </div>
      <div class="quotaSummaryMetrics" data-account-quota-metrics="true">
        <div
          v-for="metric in metrics"
          :key="metric.key"
          class="quotaSummaryMetric"
          :class="`quotaSummaryMetric${metric.tone}`"
        >
          <div class="quotaSummaryMetricHeader">
            <span class="metricIcon" :class="`metricIcon${metric.tone}`"><component :is="metric.icon" :size="20" /></span><span class="quotaSummaryMetricLabel">{{ metric.label }}</span>
          </div>
          <span class="quotaSummaryValueWrap"><strong class="quotaSummaryValue" :title="metric.title">{{
            metric.value
          }}</strong></span>
        </div>
      </div>
      <p v-if="history.incomplete" class="coverageNote">
        {{
          t(
            '部分早期快照缺少凭证归属信息，未计入此凭证；累计统计可能不完整。',
            'Some older snapshots lack credential attribution and are excluded; lifetime totals may be incomplete.',
          )
        }}
      </p>
    </section>
    <p v-if="windowUsageError" class="coverageNote" role="status">
      {{ windowUsageError }}
    </p>
    <section
      v-for="group in groups"
      :key="group.key"
      class="quotaSection"
      :data-quota-window-group="group.key"
    >
      <div class="quotaSectionHeading">
        <h3>{{ group.title }}</h3>
        <span>{{ group.description }}</span>
      </div>
      <div v-if="group.windows.length" class="quotaCardList">
        <QuotaWindowCard
          v-for="window in group.windows"
          :key="window.key"
          :window="window"
        />
      </div>
      <p v-else class="quotaEmpty">
        {{ d('accounts.detail_no_quota_windows') }}
      </p>
    </section>
    <section
      v-if="hasResetRecords"
      id="quota-reset-records"
      class="quotaSection"
      data-account-quota-reset-records="true"
    >
      <div class="quotaResetCard">
        <div class="quotaResetHeader">
          <div class="quotaResetHeaderMain">
            <span class="quotaPanelIcon quotaResetIcon"><RefreshCw :size="16" /></span>
            <div class="quotaResetTitle">
              <h3>{{ d('accounts.detail_quota_reset_records') }}</h3>
              <span>{{ d('codex_quota.reset_credits_card_subtitle') }}</span>
            </div>
          </div>
          <div class="quotaResetHeaderActions">
            <div
              v-if="detailView.quota.resetCreditsAvailableCount !== null"
              class="quotaResetCount"
            >
              <span>{{
                d('codex_quota.reset_credits_available_label')
              }}</span><strong>{{
                detailView.quota.resetCreditsAvailableCount
              }}</strong><span class="quotaResetCountUnit">{{
                d('codex_quota.reset_credits_unit')
              }}</span>
            </div>
            <n-button
              size="small"
              :disabled="resetQuotaDisabled || !detailView.quota.canReset"
              @click="emit('resetQuota')"
            >
              <template #icon><RefreshCw :size="14" /></template>{{ d('codex_quota.reset_action_button') }}
            </n-button>
          </div>
        </div>
        <div
          v-if="detailView.quota.resetCreditsAvailableCount === 0"
          class="quotaResetAvailabilityNote"
        >
          {{ d('codex_quota.reset_credits_unavailable_label') }}
        </div>
        <p v-if="detailView.quota.resetError" class="coverageNote">
          {{ detailView.quota.resetError }}
        </p>
        <div
          v-if="detailView.quota.resetValueEvaluation?.eligible"
          class="quotaResetValueBox"
        >
          <div class="quotaResetValueHeader">
            <span>{{ t('重置卡性价比系数', 'Reset card value ratio') }}</span>
            <strong
              class="quotaResetValueScore"
              :class="{
                'is-recommended':
                  detailView.quota.resetValueEvaluation.should_reset,
              }"
            >
              {{ detailView.quota.resetValueEvaluation.value_ratio.toFixed(2) }}
              <small>
                /
                {{
                  t(
                    `阈值 ${detailView.quota.resetValueEvaluation.threshold.toFixed(2)}`,
                    `min ${detailView.quota.resetValueEvaluation.threshold.toFixed(2)}`,
                  )
                }}
              </small>
            </strong>
          </div>
          <div class="quotaResetValueMeta">
            <span>
              {{
                t(
                  `周已用 ${detailView.quota.resetValueEvaluation.weekly_used_percent.toFixed(1)}%`,
                  `Weekly used ${detailView.quota.resetValueEvaluation.weekly_used_percent.toFixed(1)}%`,
                )
              }}
            </span>
            <span>
              {{
                t(
                  `剩余周期 ${(detailView.quota.resetValueEvaluation.time_saved_ratio * 100).toFixed(0)}%`,
                  `Cycle left ${(detailView.quota.resetValueEvaluation.time_saved_ratio * 100).toFixed(0)}%`,
                )
              }}
            </span>
            <span v-if="detailView.quota.resetValueEvaluation.expiry_boost > 1.001">
              {{
                detailView.quota.resetValueEvaluation.expires_before_reset
                  ? t('卡先于重置过期', 'Expires before reset')
                  : t(
                    `临期加成 ${detailView.quota.resetValueEvaluation.expiry_boost.toFixed(2)}×`,
                    `Expiry boost ${detailView.quota.resetValueEvaluation.expiry_boost.toFixed(2)}×`,
                  )
              }}
            </span>
          </div>
          <p class="quotaResetValueReason">
            {{ detailView.quota.resetValueEvaluation.reason }}
          </p>
        </div>
        <div v-if="expiries.length" class="quotaResetExpirySection">
          <span class="quotaResetExpiryLabel">{{
            d('codex_quota.reset_credits_expected_expiry_label')
          }}</span>
          <div class="quotaResetExpiryList">
            <div
              v-for="(expiry, index) in expiries"
              :key="expiry.id"
              class="quotaResetExpiryItem"
            >
              <span>{{
                d('codex_quota.reset_credit_expiry_item', { index: index + 1 })
              }}</span><strong :data-quota-reset-credit-expiry="expiry.id">{{ remaining(expiry.expiresAtMs) }} ·
                {{ time(expiry.expiresAtMs) }}</strong>
            </div>
          </div>
        </div>
      </div>
    </section>
  </div>
</template>
<style scoped src="../plus-detail-layout.css"></style>
