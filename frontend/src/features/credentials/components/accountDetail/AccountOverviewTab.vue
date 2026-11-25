<script setup lang="ts">
import { computed } from 'vue'
import {
  Binary,
  ChartNoAxesCombined,
  Check,
  DatabaseZap,
  DollarSign,
  KeyRound,
  Shield,
  X,
  ArrowDownToLine,
  ArrowUpFromLine,
  Layers,
} from 'lucide-vue-next'
import { formatCompact, formatDateTime, formatUsd } from '@/shared/utils/format'
import type {
  AccountDetailField,
  AccountDetailViewModel,
} from '../../model/accountDetailViewModel'
import { useDetailI18n } from '../../model/detailI18n'
import DetailFieldGrid from './DetailFieldGrid.vue'
const props = defineProps<{ detailView: AccountDetailViewModel }>()
const { d, t } = useDetailI18n()
const overview = computed(() => props.detailView.overview)
const recent = computed(() => overview.value.recentStatus.recentRequests)
const successCount = computed(() => recent.value.filter(Boolean).length)
const presentations: Record<string, { icon: typeof Binary; tone: string }> = {
  requests: { icon: ChartNoAxesCombined, tone: 'Blue' },
  successRate: { icon: Check, tone: 'Green' },
  failureCalls: { icon: X, tone: 'Red' },
  cost: { icon: DollarSign, tone: 'Amber' },
  tokens: { icon: Binary, tone: 'Teal' },
  inputTokens: { icon: ArrowDownToLine, tone: 'Teal' },
  outputTokens: { icon: ArrowUpFromLine, tone: 'Blue' },
  cachedTokens: { icon: Layers, tone: 'Teal' },
}
function formatMetric(metric: AccountDetailField) {
  if (metric.value === null || metric.value === '') return '—'
  if (typeof metric.value !== 'number') return metric.value
  if (metric.valueKind === 'money') return formatUsd(metric.value)
  if (metric.valueKind === 'percent') return `${metric.value.toFixed(1)}%`
  if (metric.valueKind === 'timestamp')
    return formatDateTime(new Date(metric.value).toISOString())
  return formatCompact(metric.value)
}
</script>
<template>
  <div class="overviewStack">
    <section
      class="overviewDecisionCard"
      data-overview-section="decision"
      :data-overview-health="overview.decision.status"
    >
      <div class="overviewCardHeader">
        <div class="overviewSectionHeading">
          <span class="overviewSectionIcon"><Shield :size="19" /></span>
          <h3>{{ d('accounts.detail_overview_decision_title') }}</h3>
        </div>
        <span class="detailHealthBadge" :class="overview.decision.status">{{
          overview.decision.label
        }}</span>
      </div>
      <p class="overviewDecisionReason">{{ overview.decision.reason }}</p>
      <div class="overviewEvidenceRow">
        <div>
          <span>{{ d('accounts.detail_overview_decision_basis') }}</span><strong>{{ overview.decision.basisLabel }}</strong>
        </div>
        <div>
          <span>{{ d('accounts.detail_overview_recent_observation') }}</span><strong>{{
            overview.decision.observedAtMs
              ? formatDateTime(
                new Date(overview.decision.observedAtMs).toISOString(),
              )
              : d('accounts.detail_overview_observation_missing')
          }}</strong>
        </div>
      </div>
    </section>
    <section
      class="overviewRecentStatusCard"
      data-overview-section="recent-status"
      :data-overview-recent-status-empty="!recent.length"
    >
      <div class="overviewCardHeader">
        <div class="overviewSectionHeading">
          <span class="overviewSectionIcon"><ChartNoAxesCombined :size="18" /></span>
          <h3>{{ d('accounts.detail_overview_recent_status_title') }}</h3>
        </div>
        <span class="overviewScopePill">{{
          t('最近 20 次已保留调用', 'Last 20 retained calls')
        }}</span>
      </div>
      <div class="overviewRecentStatusLayout">
        <div class="overviewRecentStatusStats">
          <div
            class="overviewRecentStatusMetric overviewRecentStatusMetricSuccess"
          >
            <span>{{
              d('accounts.detail_overview_recent_status_success')
            }}</span><strong>{{ successCount }}</strong>
          </div>
          <div
            class="overviewRecentStatusMetric overviewRecentStatusMetricFailure"
          >
            <span>{{
              d('accounts.detail_overview_recent_status_failure')
            }}</span><strong>{{ recent.length - successCount }}</strong>
          </div>
        </div>
        <div
          class="overviewRecentStatusTimeline"
          data-overview-recent-status-bar="true"
        >
          <div class="overviewRecentStatusTimelineHeader">
            <span>{{
              d('accounts.detail_overview_recent_status_timeline')
            }}</span><span>{{
              t('每段代表一次请求', 'Each segment represents one request')
            }}</span>
          </div>
          <div class="overviewStatusBars">
            <i
              v-for="(ok, index) in recent.slice().reverse()"
              :key="index"
              :class="{ failed: !ok }"
              :title="ok ? t('成功', 'Success') : t('失败', 'Failed')"
            />
          </div>
        </div>
      </div>
      <div v-if="!recent.length" class="overviewEmptyState">
        {{ d('accounts.detail_overview_recent_status_empty') }}
      </div>
      <div
        v-if="overview.recentStatus.statusMessage"
        class="overviewRecentStatusMessage"
      >
        <span>{{ d('accounts.detail_overview_recent_status_message') }}</span>
        <p>{{ overview.recentStatus.statusMessage }}</p>
      </div>
    </section>
    <div class="overviewCardGrid">
      <section class="overviewCard" data-overview-section="capacity">
        <div class="overviewCardHeader">
          <div class="overviewSectionHeading">
            <span class="overviewSectionIcon"><DatabaseZap :size="18" /></span>
            <h3>{{ d('accounts.detail_overview_capacity_title') }}</h3>
          </div>
        </div>
        <div class="overviewPrimaryRow">
          <strong class="overviewPrimaryValue">{{
            overview.capacity.remainingPercent === null
              ? d('accounts.detail_overview_capacity_missing')
              : `${overview.capacity.remainingPercent.toFixed(0)}%`
          }}</strong><span class="overviewStatusPill">{{
            overview.capacity.statusLabel
          }}</span>
        </div>
        <p class="overviewCardDescription">
          {{ overview.capacity.description }}
        </p>
        <DetailFieldGrid :fields="overview.capacity.fields" />
      </section>
      <section class="overviewCard" data-overview-section="credential">
        <div class="overviewCardHeader">
          <div class="overviewSectionHeading">
            <span class="overviewSectionIcon"><KeyRound :size="18" /></span>
            <h3>{{ d('accounts.detail_overview_credential_title') }}</h3>
          </div>
        </div>
        <div class="overviewCredentialState">
          <strong>{{ overview.credential.statusLabel }}</strong><span>{{ overview.credential.sourceLabel }}</span>
        </div>
        <DetailFieldGrid :fields="overview.credential.fields" />
      </section>
    </div>
    <section
      class="overviewActivityCard"
      data-overview-section="activity"
      data-overview-activity-scope="lifetime"
    >
      <div class="overviewCardHeader">
        <div class="overviewSectionHeading">
          <span class="overviewSectionIcon"><ChartNoAxesCombined :size="18" /></span>
          <h3>{{ d('accounts.detail_overview_activity_title') }}</h3>
        </div>
        <span class="overviewScopePill">{{
          t('累计用量', 'Lifetime usage')
        }}</span>
      </div>
      <div v-if="overview.activity.hasActivity" class="overviewActivityMetrics">
        <div
          v-for="metric in overview.activity.metrics"
          :key="metric.key"
          class="overviewActivityMetric"
          :data-overview-metric-key="metric.key"
        >
          <div class="overviewActivityMetricHeader">
            <span
              class="metricIcon"
              :class="`metricIcon${presentations[metric.key]?.tone}`"
            ><component
              :is="presentations[metric.key]?.icon ?? Binary"
              :size="16"
            /></span><span>{{ metric.label }}</span>
          </div>
          <strong
            :title="metric.value === null ? undefined : String(metric.value)"
          >{{ formatMetric(metric) }}</strong>
          <small>{{
            t('已归属此凭证的调用', 'Calls attributed to this credential')
          }}</small>
        </div>
      </div>
      <div v-else class="overviewEmptyState">
        {{
          t('尚无此凭证的用量记录', 'No usage attributed to this credential')
        }}
      </div>
      <p v-if="overview.activity.incomplete" class="coverageNote">
        {{
          t(
            '部分早期快照缺少凭证归属信息，未计入此凭证；累计统计可能不完整。',
            'Some older snapshots lack credential attribution and are excluded; lifetime totals may be incomplete.',
          )
        }}
      </p>
      <p v-if="overview.activity.unpriced" class="coverageNote">
        {{
          t(
            '包含未计价请求，费用仅统计已计价部分。',
            'Contains unpriced requests; cost includes priced calls only.',
          )
        }}
      </p>
    </section>
    <section
      v-if="overview.attention"
      class="overviewAttentionCard"
      data-overview-section="attention"
    >
      <span class="overviewAttentionIcon"><Shield :size="19" /></span>
      <div class="overviewAttentionBody">
        <h3 class="overviewAttentionHeading">
          {{ t('建议检查', 'Suggested action') }}
        </h3>
        <p>{{ overview.attention.reason }}</p>
      </div>
    </section>
  </div>
</template>
<style scoped src="../plus-detail-layout.css"></style>
