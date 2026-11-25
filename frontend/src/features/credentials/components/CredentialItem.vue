<script setup lang="ts">
import { computed, nextTick, ref } from 'vue'
import { NCheckbox, NSwitch, NTooltip } from 'naive-ui'
import {
  ArrowDownToLine,
  Binary,
  Check,
  DollarSign,
  Coins,
  FileText,
  ChartNoAxesCombined,
  TrendingUp,
  Pin,
  RefreshCw,
  Send,
  Settings2,
  Trash2,
  Boxes,
} from 'lucide-vue-next'
import SubscriptionBadge from './SubscriptionBadge.vue'
import {
  codexCreditsBalance,
  codexResetCount,
} from '../model/accountSubscriptionPresentation'
import ProviderIcon from '@/shared/components/ProviderIcon.vue'
import { useI18n } from '@/shared/i18n'
import {
  formatCompact,
  formatDateTime,
  formatUsd,
  formatDecimal,
} from '@/shared/utils/format'
import { maskQuotaAccountText } from '../model/maskQuotaAccountText'
import {
  credentialHealth,
  credentialHealthLabel,
} from '../model/credentialHealth'
import { windowUsagePresentation } from '../model/windowUsageAdapter'
import type { Credential, CredentialQuota } from '../api/credentialsApi'
const props = withDefaults(
  defineProps<{
    item: Credential
    layout: 'card' | 'row'
    masked: boolean
    selected: boolean
    pinned: boolean
    busy: boolean
    quota?: CredentialQuota | null
    quotaError?: string
    quotaLoading?: boolean
  }>(),
  { quota: null, quotaError: '', quotaLoading: false },
)
const emit = defineEmits<{
  select: [boolean]
  pin: []
  toggle: [boolean]
  priority: []
  note: []
  alias: [string]
  remove: []
  download: []
  quota: []
  models: []
  settings: []
  details: [tab?: string]
}>()
const { t } = useI18n()
const positiveCredits = computed(() =>
  codexCreditsBalance(props.item.provider, props.quota),
)
const health = computed(() => credentialHealth(props.item, props.quota))
const bad = computed(() =>
  ['exception', 'limited'].includes(health.value.status),
)
const available = computed(() => health.value.status === 'available')
const state = computed(() => credentialHealthLabel(health.value.status, t))
const resetCount = computed(() =>
  codexResetCount(props.item.provider, props.quota),
)
function openCard(event: MouseEvent | KeyboardEvent) {
  if (props.layout !== 'card') return
  if (event instanceof KeyboardEvent) {
    if (
      event.target !== event.currentTarget ||
      !['Enter', ' '].includes(event.key)
    )
      return
    event.preventDefault()
  } else if (
    (event.target as HTMLElement).closest(
      'button,input,a,[role="switch"],[role="checkbox"]',
    )
  )
    return
  emit('details')
}
const success = computed(() =>
  props.item.stats.requests
    ? ((1 - props.item.stats.failed / props.item.stats.requests) * 100).toFixed(
        1,
      ) + '%'
    : '—',
)
const recentSuccess = computed(
  () => props.item.stats.recent.filter(Boolean).length,
)
const recentFailed = computed(
  () => props.item.stats.recent.length - recentSuccess.value,
)
const windowPresentations = computed(
  () =>
    new Map(
      (props.quota?.windows ?? []).map((window) => [
        window,
        windowUsagePresentation(props.item, window),
      ]),
    ),
)
function windowUsage(window: NonNullable<CredentialQuota['windows']>[number]) {
  return windowPresentations.value.get(window)!
}
const recentPercent = computed(() =>
  props.item.stats.recent.length
    ? ((recentSuccess.value / props.item.stats.recent.length) * 100).toFixed(
        1,
      ) + '%'
    : '—',
)
const metrics = computed(() => [
  {
    label: t('请求', 'Requests'),
    value: formatCompact(props.item.stats.requests),
    icon: Send,
    tone: 'blue',
  },
  {
    label: 'Token',
    value: formatCompact(props.item.stats.tokens),
    icon: Binary,
    tone: 'purple',
  },
  {
    label: t('费用', 'Cost'),
    value: formatUsd(props.item.stats.cost),
    icon: DollarSign,
    tone: 'orange',
  },
  {
    label: t('成功率', 'Success'),
    value: success.value,
    icon: Check,
    tone: 'green',
  },
])
function identity(value: string) {
  return props.masked ? maskQuotaAccountText(value) : value
}
// Direct Vue translation of AccountsPage startInlineNoteEdit / handleInlineNoteBlur.
const aliasEditing = ref(false)
const aliasText = ref('')
const aliasInput = ref<HTMLInputElement | null>(null)
let aliasCancelled = false
function editAlias() {
  if (props.item.runtime_only || props.busy) return
  aliasCancelled = false
  aliasText.value = props.item.note?.trim() ?? ''
  aliasEditing.value = true
  void nextTick(() => aliasInput.value?.focus())
}
function saveAlias() {
  if (aliasCancelled) {
    aliasCancelled = false
    return
  }
  if (!aliasEditing.value) return
  aliasEditing.value = false
  const value = aliasText.value.trim()
  if (value !== (props.item.note?.trim() ?? '')) emit('alias', value)
}
function cancelAlias() {
  aliasCancelled = true
  aliasEditing.value = false
}

function quotaName(value: string) {
  const map: Record<string, string> = {
    five_hour: '5h',
    seven_day: t('周限额', 'Weekly'),
    weekly: t('周限额', 'Weekly'),
    daily: t('日限额', 'Daily'),
    primary_window: t('主窗口', 'Primary'),
    secondary_window: t('次窗口', 'Secondary'),
  }
  const keys = value.split(' / ')
  return map[keys[keys.length - 1] ?? ''] ?? value.replace('rate_limit / ', '')
}
function resetDate(value: string) {
  if (!value) return null
  const n = Number(value)
  const date = new Date(
    Number.isFinite(n) && n > 0 ? (n < 1e12 ? n * 1000 : n) : value,
  )
  return Number.isNaN(date.getTime()) ? null : date
}
function resetLabel(value: string) {
  const date = resetDate(value)
  if (!date) return ''
  const hours = Math.ceil((date.getTime() - Date.now()) / 3600000)
  if (hours <= 0) return t('待刷新', 'Refresh due')
  if (hours < 24) return t(`${hours} 小时后`, `in ${hours}h`)
  return t(`${Math.ceil(hours / 24)} 天后`, `in ${Math.ceil(hours / 24)}d`)
}
function resetTitle(value: string) {
  const date = resetDate(value)
  return date ? formatDateTime(date.toISOString()) : ''
}
const actions = computed(
  () =>
    [
      {
        key: 'quota',
        label: t('刷新额度', 'Refresh quota'),
        icon: RefreshCw,
        disabled: props.busy,
        tone: 'primary',
      },
      {
        key: 'models',
        label: t('可用模型', 'Models'),
        icon: Boxes,
        disabled: props.busy,
        tone: 'primary',
      },
      {
        key: 'settings',
        label: t('配置', 'Configuration'),
        icon: Settings2,
        disabled: props.busy || props.item.runtime_only,
        tone: 'primary',
      },
    ] as const,
)
function action(key: 'quota' | 'models' | 'settings') {
  if (key === 'quota') emit('quota')
  else if (key === 'models') emit('models')
  else emit('settings')
}
</script>
<template>
  <article
    class="credential-item"
    :class="[layout, { selected, disabled: item.disabled }]"
    :tabindex="layout === 'card' ? 0 : undefined"
    :role="layout === 'card' ? 'button' : undefined"
    :aria-label="
      layout === 'card'
        ? t('查看凭证详情', 'Open credential details')
        : undefined
    "
    @click="openCard"
    @keydown="openCard"
  >
    <div class="accountGridCardHeader">
      <div class="credential-identity accountGridCardIdentity">
        <n-checkbox
          class="credential-checkbox"
          :checked="selected"
          :disabled="busy"
          :aria-label="t('选择凭证', 'Select credential')"
          @click.stop
          @keydown.stop
          @update:checked="emit('select', $event)"
        />
        <ProviderIcon :provider="item.provider" :size="40" />
        <div class="identity-copy">
          <div class="identity-main">
            <strong :title="identity(item.account)">
              {{ identity(item.account) }}
            </strong>
            <button
              class="pin-button"
              :class="{ pinned }"
              :aria-label="pinned ? t('取消置顶', 'Unpin') : t('置顶', 'Pin')"
              @click.stop="emit('pin')"
            >
              <Pin :size="12" :fill="pinned ? 'currentColor' : 'none'" />
            </button>
          </div>
          <span class="filename" :title="identity(item.name)">
            {{ identity(item.name) }}
          </span>
        </div>
      </div>
      <div class="credential-status">
        <span
          class="status-tag"
          :class="{ healthy: available, problem: bad, muted: item.disabled }"
          :title="item.status_message"
        >
          {{ state }}
        </span>
        <n-switch
          v-if="layout === 'card'"
          size="small"
          :value="!item.disabled"
          :disabled="busy || item.runtime_only"
          :aria-label="t('启用凭证', 'Enable credential')"
          @click.stop
          @keydown.stop
          @update:value="emit('toggle', $event)"
        />
        <button
          v-else
          class="row-priority"
          :disabled="busy || item.runtime_only"
          @click.stop="emit('priority')"
        >
          {{ t('优先级', 'Priority') }} {{ item.priority }}
        </button>
      </div>
    </div>
    <div class="credential-meta accountGridCardMetaSection">
      <div class="accountGridCardMetaRow">
        <div class="accountGridCardMetaBadges">
          <SubscriptionBadge :item="item" :quota="quota" :layout="layout" />
          <button
            v-if="layout === 'card' && resetCount !== null"
            class="priority-tag"
            :title="
              t('额度重置次数，点击查看', 'Quota reset credits; click to view')
            "
            @click.stop="emit('details', 'quota')"
          >
            <RefreshCw :size="12" /> {{ resetCount }}
            {{ t('次重置', 'resets') }}
          </button>
          <button
            v-if="layout === 'card'"
            class="priority-tag"
            :disabled="busy || item.runtime_only"
            @click.stop="emit('priority')"
          >
            {{ t('优先级', 'Priority') }} {{ item.priority }}
          </button>
          <span
            v-if="layout === 'card' && positiveCredits !== null"
            class="credits-tag"
            :title="t('剩余 Credits', 'Remaining credits')"
          >
            <Coins :size="13" />
            <span>{{ formatDecimal(positiveCredits) }} Credits</span>
          </span>
        </div>
      </div>
      <input
        v-if="aliasEditing"
        ref="aliasInput"
        v-model="aliasText"
        class="alias-input accountGridCardNoteInput"
        :aria-label="t('编辑别名', 'Edit alias')"
        :disabled="busy"
        @click.stop
        @keydown.stop
        @blur="saveAlias"
        @keydown.enter.prevent="aliasInput?.blur()"
        @keydown.esc.prevent="cancelAlias"
      >
      <button
        v-else
        class="note-button accountGridCardNoteRow"
        :class="{ empty: !item.note }"
        :disabled="busy || item.runtime_only"
        :title="item.note || t('编辑别名', 'Edit alias')"
        @click.stop="editAlias"
      >
        <FileText :size="14" />
        <span>{{ item.note || t('别名', 'Alias') }}</span>
      </button>
    </div>
    <section
      class="credential-history"
      :class="{ accountGridCardHistory: layout === 'card' }"
    >
      <h3 v-if="layout === 'card'" class="accountGridCardHistoryTitle">
        {{ t('累计用量', 'Lifetime usage') }}
      </h3>
      <div class="history-metrics accountHistoryGrid">
        <div
          v-for="metric in metrics"
          :key="metric.label"
          class="history-metric accountHistoryMetric"
        >
          <span class="metric-icon accountHistoryIcon" :class="metric.tone">
            <component :is="metric.icon" :size="13" />
          </span>
          <span
            v-if="layout === 'card'"
            class="metric-label accountHistoryMetricLabel"
          >
            {{ metric.label }}
          </span>
          <strong>{{ metric.value }}</strong>
        </div>
      </div>
      <span
        v-if="item.stats.unpriced"
        class="history-caption accountHistoryFootnote"
      >
        {{ t('含未计价请求', 'Contains unpriced requests') }}
      </span>
    </section>
    <section
      class="credential-recent"
      :class="{ accountGridCardRecentStatus: layout === 'card' }"
    >
      <div class="recent-heading">
        <h3 v-if="layout === 'card'">{{ t('最近状态', 'Recent status') }}</h3>
        <span v-else class="latest-time">
          {{
            item.stats.latest
              ? formatDateTime(item.stats.latest)
              : t('暂无请求', 'No requests')
          }}
        </span>
        <span
          v-if="layout === 'card' && item.stats.recent.length"
          class="recent-counts"
        >
          <span class="ok">● {{ recentSuccess }}</span>
          <span class="failed">● {{ recentFailed }}</span>
        </span>
      </div>
      <div class="recent-trend">
        <div class="status-bars" :class="{ empty: !item.stats.recent.length }">
          <i
            v-for="(ok, index) in item.stats.recent.slice().reverse()"
            :key="index"
            :class="ok ? 'ok' : 'failed'"
            :title="ok ? t('成功', 'Success') : t('失败', 'Failed')"
          />
          <span v-if="!item.stats.recent.length">
            {{ t('暂无近期请求', 'No recent requests') }}
          </span>
        </div>
        <span
          v-if="layout === 'card' && item.stats.recent.length"
          class="recent-ratio"
        >
          {{ recentPercent }}
        </span>
      </div>
    </section>
    <section
      class="credential-quota"
      :class="{ accountGridCardQuota: layout === 'card' }"
    >
      <template v-if="quota?.windows.length">
        <div
          v-for="window in quota.windows"
          :key="window.provider_window_id ?? window.name"
          class="quota-window"
        >
          <div class="quota-heading">
            <span class="window-badge">{{
              window.model_scope?.kind === 'codex_spark'
                ? 'Spark '
                : window.model_scope?.kind === 'family'
                  ? `${window.model_scope.key ?? ''} `
                  : ''
            }}{{ quotaName(window.name) }}</span>
            <span class="quota-remaining">
              {{ t('剩余', 'Remaining') }}
              <strong>
                {{ Number(window.remaining_percent.toFixed(1)) }}%
              </strong>
            </span>
          </div>
          <div class="quota-track">
            <span
              :style="{ width: `${window.remaining_percent}%` }"
              :class="{
                warning: window.remaining_percent <= 20,
                danger: window.remaining_percent <= 5,
              }"
            />
          </div>
          <div class="quotaWindowUsageLine">
            <span
              v-if="windowUsage(window).hasTrustedCurrentActual"
              class="quotaUsageGroup"
              :title="
                t('本周期已用费用 / Token', 'Current-cycle cost / tokens')
              "
            >
              <span class="quotaUsageIcon">
                <ChartNoAxesCombined :size="12" />
              </span>
              <strong>
                {{ formatUsd(windowUsage(window).currentCost ?? 0) }}
              </strong>
              <span class="quotaWindowSlash">/</span>
              <span>
                {{ formatCompact(windowUsage(window).currentTokens ?? 0) }}
              </span>
            </span>
            <span v-else class="quotaSlotEmpty" />
            <span
              v-if="windowUsage(window).forecast !== null"
              class="quotaForecastGroup"
              :title="
                windowUsage(window).forecast?.basis === 'quota'
                  ? t(
                    '按额度进度预测周期总用量',
                    'Cycle total forecast from quota progress',
                  )
                  : t('参考上一周期用量', 'Previous-cycle reference')
              "
            >
              <span class="quotaForecastIcon"><TrendingUp :size="12" /></span>
              <strong>
                {{ formatUsd(windowUsage(window).forecast?.cost ?? 0) }}
              </strong>
              <span class="quotaWindowSlash">/</span>
              <span>
                {{ formatCompact(windowUsage(window).forecast?.tokens ?? 0) }}
              </span>
            </span>
            <span v-else class="quotaSlotEmpty" />
            <span
              v-if="window.reset_at"
              class="quotaWindowResetTime"
              :title="resetTitle(window.reset_at)"
            >
              {{ resetLabel(window.reset_at) }}
            </span>
          </div>
        </div>
      </template>
      <div v-else class="quota-empty" :class="{ error: quotaError }">
        <span>
          {{
            quotaLoading
              ? t('正在加载额度', 'Loading quota')
              : quotaError || t('尚未查询额度', 'Quota not queried')
          }}
        </span>
        <button :disabled="busy" @click.stop="emit('quota')">
          {{ t('刷新额度', 'Refresh quota') }}
        </button>
      </div>
    </section>
    <footer
      class="credential-actions"
      :class="{ accountGridCardFooter: layout === 'card' }"
    >
      <div class="secondary-actions accountGridCardSecondaryActions">
        <n-tooltip>
          <template #trigger>
            <button
              class="icon-button danger"
              :disabled="busy || item.runtime_only"
              :aria-label="t('删除凭证', 'Delete credential')"
              @click.stop="emit('remove')"
            >
              <Trash2 :size="17" />
            </button>
          </template>
          {{ t('删除凭证', 'Delete credential') }}
        </n-tooltip>
        <n-tooltip>
          <template #trigger>
            <button
              class="icon-button neutral"
              :disabled="busy || item.runtime_only"
              :aria-label="t('下载凭证', 'Download credential')"
              @click.stop="emit('download')"
            >
              <ArrowDownToLine :size="17" />
            </button>
          </template>
          {{ t('下载凭证', 'Download credential') }}
        </n-tooltip>
      </div>
      <div class="primary-actions accountGridCardPrimaryActions">
        <n-tooltip v-for="control in actions" :key="control.key">
          <template #trigger>
            <button
              class="icon-button"
              :class="[
                control.tone,
                { spinning: control.key === 'quota' && quotaLoading },
              ]"
              :disabled="control.disabled"
              :aria-label="control.label"
              @click.stop="action(control.key)"
            >
              <component :is="control.icon" :size="17" />
            </button>
          </template>
          {{ control.label }}
        </n-tooltip>
      </div>
      <div class="side-actions">
        <n-switch
          v-if="layout === 'row'"
          size="small"
          :value="!item.disabled"
          :disabled="busy || item.runtime_only"
          :aria-label="t('启用凭证', 'Enable credential')"
          @click.stop
          @keydown.stop
          @update:value="emit('toggle', $event)"
        />
        <button class="details-button" @click.stop="emit('details')">
          {{ t('详情', 'Details') }}
        </button>
      </div>
    </footer>
  </article>
</template>
<style scoped>
.credential-item.card {
  cursor: pointer;
}
.credential-item.card:focus-visible {
  outline: 2px solid var(--cpa-primary);
  outline-offset: 3px;
}

.credential-item {
  box-sizing: border-box;
  min-width: 0;
  border: 1px solid var(--cpa-border);
  background: var(--cpa-surface);
  color: var(--cpa-text);
  transition:
    border-color 0.15s,
    box-shadow 0.15s;
}
.credential-item:hover {
  border-color: color-mix(in srgb, var(--cpa-primary) 35%, var(--cpa-border));
}
.credential-item.selected {
  border-color: var(--cpa-primary);
  box-shadow: 0 0 0 1px var(--cpa-primary);
}
.credential-item.disabled {
  opacity: 0.76;
}
.card {
  display: grid;
  grid-template-columns: minmax(0, 1fr) auto;
  gap: 16px 12px;
  padding: 20px;
  border-radius: 14px;
  box-shadow: var(--cpa-shadow-card);
}
.credential-identity {
  display: flex;
  align-items: center;
  gap: 12px;
  min-width: 0;
  position: relative;
}
.credential-checkbox {
  flex-shrink: 0;
}
.identity-copy {
  display: flex;
  flex-direction: column;
  gap: 5px;
  min-width: 0;
}
.identity-main {
  display: flex;
  align-items: center;
  gap: 5px;
  min-width: 0;
}
.identity-main strong {
  font-size: 15px;
  font-weight: 750;
  letter-spacing: -0.15px;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  color: var(--cpa-text-strong);
}
.filename {
  font-size: 12px;
  color: var(--cpa-text-muted);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.pin-button {
  border: 0;
  padding: 3px;
  background: transparent;
  color: var(--cpa-text-muted);
  opacity: 0;
  cursor: pointer;
  flex-shrink: 0;
}
.credential-item:hover .pin-button,
.pin-button:focus-visible,
.pin-button.pinned {
  opacity: 1;
}
.pin-button.pinned {
  color: var(--cpa-primary);
}
.credential-status {
  display: flex;
  align-items: center;
  justify-content: flex-end;
  gap: 10px;
}
.status-tag {
  font-size: 11px;
  line-height: 23px;
  padding: 0 8px;
  white-space: nowrap;
  color: var(--cpa-text-muted);
  background: var(--cpa-surface-muted);
  font-weight: 700;
  border-radius: 7px;
}
.status-tag.healthy {
  color: var(--cpa-success);
  background: var(--cpa-success-weak);
}
.status-tag.problem {
  color: var(--cpa-danger);
  background: var(--cpa-danger-weak);
}
.status-tag.muted {
  color: var(--cpa-text-muted);
  background: var(--cpa-surface-muted);
}
.credential-meta {
  grid-column: 1/-1;
  display: flex;
  gap: 8px;
  flex-wrap: wrap;
  align-items: center;
}
.plan-tag,
.priority-tag {
  padding: 3px 10px;
  font-size: 12px;
  border: 1px solid var(--cpa-border);
  border-radius: 6px;
  line-height: 20px;
  font-weight: 650;
  white-space: nowrap;
}
.plan-tag {
  color: var(--cpa-accent-blue);
  background: var(--cpa-accent-blue-weak);
  border-color: color-mix(
    in srgb,
    var(--cpa-accent-blue) 20%,
    var(--cpa-border)
  );
}
.priority-tag {
  background: var(--cpa-surface);
  color: var(--cpa-text-muted);
  cursor: pointer;
}
.note-button {
  display: flex;
  align-items: center;
  gap: 6px;
  border: 0;
  background: transparent;
  padding: 3px 0;
  min-width: 0;
  width: 100%;
  color: var(--cpa-text-muted);
  font-size: 12px;
  text-align: left;
  cursor: pointer;
  margin-top: 2px;
}
.note-button span {
  overflow: hidden;
  white-space: nowrap;
  text-overflow: ellipsis;
}
.note-button.empty {
  opacity: 0.62;
}
.credential-history,
.credential-recent,
.credential-quota {
  grid-column: 1/-1;
  min-width: 0;
}
.credential-history,
.credential-recent {
  border-top: 1px solid var(--cpa-border);
  padding-top: 14px;
}
h3 {
  font-size: 12px;
  font-weight: 700;
  line-height: 18px;
  margin: 0 0 8px;
  color: var(--cpa-text-muted);
}
.history-metrics {
  display: grid;
  grid-template-columns: repeat(4, minmax(0, 1fr));
  gap: 7px;
}
.history-metric {
  border: 1px solid var(--cpa-border);
  border-radius: 8px;
  padding: 8px;
  display: flex;
  flex-direction: column;
  gap: 3px;
  min-width: 0;
}
.metric-top {
  display: flex;
  align-items: center;
  gap: 5px;
}
.metric-label {
  font-size: 11px;
  color: var(--cpa-text-muted);
  white-space: nowrap;
}
.metric-icon {
  width: 21px;
  height: 21px;
  display: inline-flex;
  align-items: center;
  justify-content: center;
  border-radius: 6px;
  flex-shrink: 0;
}
.blue {
  background: var(--cpa-accent-blue-weak);
  color: var(--cpa-accent-blue);
}
.purple {
  background: var(--cpa-accent-purple-weak);
  color: var(--cpa-accent-purple);
}
.orange {
  background: var(--cpa-accent-orange-weak);
  color: var(--cpa-accent-orange);
}
.green {
  background: var(--cpa-success-weak);
  color: var(--cpa-success);
}
.history-metric strong {
  font-size: 14px;
  line-height: 20px;
  font-weight: 750;
  white-space: nowrap;
  letter-spacing: -0.2px;
}
.history-caption {
  display: block;
  font-size: 10px;
  color: var(--cpa-text-muted);
  margin-top: 5px;
}
.recent-heading {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  margin-bottom: 8px;
}
.recent-heading h3 {
  margin: 0;
  color: var(--cpa-text-strong);
}
.recent-counts {
  display: flex;
  gap: 9px;
  font-size: 11px;
  font-weight: 700;
}
.ok {
  color: var(--cpa-success);
}
.failed {
  color: var(--cpa-danger);
}
.recent-trend {
  display: flex;
  align-items: center;
  gap: 10px;
  min-height: 20px;
}
.status-bars {
  display: flex;
  gap: 3px;
  flex: 1;
  min-width: 0;
}
.status-bars i {
  display: block;
  height: 7px;
  min-width: 3px;
  flex: 1;
  border-radius: 4px;
  background: var(--cpa-success);
}
.status-bars i.failed {
  background: var(--cpa-danger);
}
.status-bars.empty {
  font-size: 11px;
  color: var(--cpa-text-muted);
}
.recent-ratio {
  font-size: 12px;
  font-weight: 750;
  color: var(--cpa-success);
  padding: 3px 8px;
  border-radius: 14px;
  background: var(--cpa-success-weak);
}
.credential-quota {
  border-top: 1px solid var(--cpa-border);
  padding-top: 12px;
  display: flex;
  flex-direction: column;
  gap: 12px;
}
.quota-window {
  min-width: 0;
  flex: 1;
}
.quota-window + .quota-window {
  border-top: 1px dashed var(--cpa-border);
  padding-top: 12px;
}
.quota-heading {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  margin-bottom: 9px;
}
.window-badge {
  font-size: 10px;
  font-weight: 700;
  background: var(--cpa-bg-soft);
  color: var(--cpa-text-muted);
  border: 1px solid var(--cpa-border);
  border-radius: 5px;
  padding: 1px 7px;
  white-space: nowrap;
  max-width: 60%;
  overflow: hidden;
  text-overflow: ellipsis;
}
.quota-remaining {
  font-size: 10px;
  color: var(--cpa-text-muted);
  white-space: nowrap;
}
.quota-remaining strong {
  color: var(--cpa-text-strong);
  font-size: 12px;
  font-weight: 750;
}
.quota-track {
  height: 9px;
  background: var(--cpa-surface-muted);
  border-radius: 9px;
  overflow: hidden;
}
.quota-track > span {
  display: block;
  background: var(--cpa-success);
  height: 100%;
  border-radius: inherit;
}
.quota-track > span.warning {
  background: var(--cpa-warning);
}
.quota-track > span.danger {
  background: var(--cpa-danger);
}
.quota-footer {
  display: flex;
  justify-content: flex-end;
  margin-top: 6px;
  font-size: 11px;
  font-weight: 600;
  color: var(--cpa-text-muted);
}
.quota-empty {
  display: flex;
  justify-content: space-between;
  align-items: center;
  gap: 10px;
  min-height: 40px;
  font-size: 12px;
  color: var(--cpa-text-muted);
}
.quota-empty span {
  display: -webkit-box;
  -webkit-line-clamp: 2;
  -webkit-box-orient: vertical;
  overflow: hidden;
}
.quota-empty.error {
  color: var(--cpa-danger);
}
.quota-empty button {
  border: 0;
  background: transparent;
  color: var(--cpa-primary);
  white-space: nowrap;
  cursor: pointer;
  font-size: 11px;
}
.credential-actions {
  grid-column: 1/-1;
  border-top: 1px solid var(--cpa-border);
  padding-top: 12px;
  display: flex;
  align-items: center;
  gap: 8px;
  margin-top: auto;
}
.secondary-actions,
.primary-actions,
.side-actions {
  display: flex;
  align-items: center;
  gap: 6px;
}
.primary-actions {
  margin-left: auto;
}
.icon-button,
.details-button {
  border: 0;
  display: inline-flex;
  align-items: center;
  justify-content: center;
  cursor: pointer;
  border-radius: 8px;
  height: 32px;
  min-width: 32px;
  padding: 0 8px;
  transition: filter 0.15s;
  background: var(--cpa-primary-wash);
  color: var(--cpa-primary);
}
.icon-button:hover,
.details-button:hover {
  filter: brightness(0.95);
}
.icon-button.danger {
  color: var(--cpa-danger);
  background: var(--cpa-danger-weak);
}
.icon-button.neutral {
  color: var(--cpa-text-muted);
  background: var(--cpa-surface-muted);
}
.details-button {
  font-weight: 650;
  font-size: 12px;
  padding: 0 13px;
}
.credential-item button:disabled {
  cursor: not-allowed;
  opacity: 0.45;
}
.row {
  display: grid;
  grid-template-columns:
    minmax(205px, 1.2fr) 70px 93px 124px 155px minmax(300px, 2fr)
    160px;
  column-gap: 12px;
  min-height: 100px;
  align-items: center;
  padding: 13px 15px;
  border-radius: 9px;
}
.row .credential-identity {
  grid-column: 1;
  grid-row: 1;
  gap: 9px;
}
.row .identity-main strong {
  font-size: 12px;
}
.row .filename {
  font-size: 10px;
}
.row .credential-checkbox {
  position: absolute;
  left: -8px;
  top: -8px;
  opacity: 0;
}
.row:hover .credential-checkbox,
.row.selected .credential-checkbox,
.row .credential-checkbox:focus-within {
  opacity: 1;
}
.row .credential-status {
  grid-column: 3;
  grid-row: 1;
  flex-direction: column;
  justify-content: center;
  gap: 5px;
}
.row-priority {
  border: 0;
  background: transparent;
  color: var(--cpa-text-muted);
  font-size: 10px;
  font-weight: 650;
  cursor: pointer;
}
.row .credential-meta {
  grid-column: 2;
  grid-row: 1;
  display: flex;
  flex-direction: column;
  gap: 2px;
  align-items: flex-start;
}
.row .plan-tag {
  font-size: 11px;
  font-weight: 700;
  border: 0;
  background: transparent;
  color: var(--cpa-text-strong);
  padding: 0;
}
.row .note-button {
  font-size: 10px;
  max-width: 74px;
}
.row .credential-history {
  grid-column: 5;
  grid-row: 1;
  border: 0;
  padding: 0;
}
.row .history-metrics {
  grid-template-columns: 1fr 1fr;
  gap: 6px 9px;
}
.row .history-metric {
  flex-direction: row;
  align-items: center;
  gap: 5px;
  padding: 0;
  border: 0;
  border-radius: 0;
}
.row .metric-icon {
  width: 17px;
  height: 17px;
  border-radius: 4px;
}
.row .metric-icon svg {
  width: 12px;
  height: 12px;
}
.row .history-metric strong {
  font-size: 11px;
  line-height: 18px;
}
.row .credential-recent {
  grid-column: 4;
  grid-row: 1;
  border: 0;
  padding: 0;
}
.latest-time {
  font-size: 10px;
  white-space: nowrap;
  font-weight: 600;
  color: var(--cpa-text-muted);
}
.row .status-bars {
  gap: 3px;
}
.row .status-bars i {
  height: 17px;
  max-width: 6px;
  border-radius: 3px;
}
.row .credential-quota {
  grid-column: 6;
  grid-row: 1;
  flex-direction: row;
  gap: 13px;
  border: 0;
  padding: 0;
}
.row .quota-window + .quota-window {
  border: 0;
  padding: 0;
}
.row .quota-heading {
  gap: 5px;
  margin-bottom: 7px;
}
.row .quota-track {
  height: 7px;
}
.row .quota-footer {
  font-size: 10px;
  margin-top: 6px;
}
.row .quota-remaining {
  font-size: 9px;
}
.row .quota-remaining strong {
  font-size: 11px;
}
.row .window-badge {
  font-size: 9px;
  padding: 0 5px;
}
.row .credential-actions {
  grid-column: 7;
  grid-row: 1;
  display: grid;
  grid-template-columns: 96px 1fr;
  grid-template-rows: auto auto;
  gap: 6px;
  border: 0;
  padding: 0;
  margin: 0;
  align-self: center;
}
.row .primary-actions {
  grid-column: 1;
  grid-row: 1;
  margin: 0;
  gap: 4px;
}
.row .secondary-actions {
  grid-column: 1;
  grid-row: 2;
  gap: 4px;
}
.row .side-actions {
  grid-column: 2;
  grid-row: 1/3;
  align-self: stretch;
  flex-direction: column;
  justify-content: space-between;
  border-left: 1px solid var(--cpa-border);
  padding-left: 8px;
  gap: 7px;
}
.row .icon-button {
  width: 28px;
  min-width: 28px;
  height: 28px;
  padding: 0;
  border-radius: 7px;
}
.row .icon-button svg {
  width: 14px;
  height: 14px;
}
.row .details-button {
  height: 27px;
  padding: 0 10px;
  font-size: 10px;
}
.card .credential-quota {
  min-height: 65px;
}
.card .credential-identity {
  gap: 10px;
}
.card .credential-checkbox {
  position: absolute;
  left: -9px;
  top: -9px;
  opacity: 0;
}
.card:hover .credential-checkbox,
.card.selected .credential-checkbox,
.card .credential-checkbox:focus-within {
  opacity: 1;
}
@media (max-width: 480px) {
  .card {
    padding: 15px;
    gap: 14px 9px;
  }
  .card .credential-identity :deep(.provider-icon) {
    width: 33px;
    height: 33px;
  }
  .identity-main strong {
    font-size: 13px;
  }
  .card .credential-status {
    gap: 6px;
  }
  .status-tag {
    font-size: 10px;
    padding: 0 6px;
  }
  .history-metric {
    padding: 6px;
  }
  .history-metric strong {
    font-size: 12px;
  }
  .metric-label {
    font-size: 10px;
  }
  .metric-icon {
    width: 18px;
    height: 18px;
  }
  .icon-button {
    min-width: 29px;
    width: 29px;
    height: 29px;
  }
  .details-button {
    padding: 0 9px;
    font-size: 11px;
  }
  .primary-actions,
  .secondary-actions {
    gap: 4px;
  }
}
</style>

<style scoped>
/* Ported from AccountsPage.module.scss quota window / note layout, using Helper tokens. */
.alias-input {
  box-sizing: border-box;
  border: 1px solid var(--cpa-primary);
  outline: none;
  border-radius: 5px;
  background: var(--cpa-surface);
  color: var(--cpa-text);
  padding: 3px 6px;
  font: inherit;
  font-size: 12px;
  width: 100%;
  min-width: 0;
}
.quotaWindowUsageLine {
  display: flex;
  align-items: center;
  gap: 8px;
  margin-top: 7px;
  min-height: 17px;
  font-size: 10px;
  color: var(--cpa-text-muted);
}
.quotaUsageGroup,
.quotaForecastGroup {
  display: inline-flex;
  align-items: center;
  gap: 3px;
  min-width: 0;
  white-space: nowrap;
}
.quotaUsageGroup strong,
.quotaForecastGroup strong {
  font-size: 11px;
  color: var(--cpa-text-strong);
  font-weight: 700;
}
.quotaForecastGroup strong {
  color: var(--cpa-text-muted);
}
.quotaUsageIcon,
.quotaForecastIcon {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: 17px;
  height: 17px;
  border-radius: 4px;
  background: var(--cpa-accent-blue-weak);
  color: var(--cpa-accent-blue);
}
.quotaForecastIcon {
  background: var(--cpa-accent-purple-weak);
  color: var(--cpa-accent-purple);
}
.quotaWindowSlash {
  color: var(--cpa-text-muted);
  opacity: 0.6;
}
.quotaWindowResetTime {
  margin-left: auto;
  font-weight: 600;
  font-size: 10px;
  white-space: nowrap;
}
.quotaSlotEmpty {
  min-width: 0;
}
.row .quotaWindowUsageLine {
  gap: 5px;
  font-size: 9px;
  flex-wrap: wrap;
}
.row .quotaUsageGroup strong,
.row .quotaForecastGroup strong {
  font-size: 10px;
}
.row .quotaWindowResetTime {
  font-size: 9px;
}
.row .alias-input {
  font-size: 10px;
}
.spinning svg {
  animation: credential-spin 1s linear infinite;
}
@keyframes credential-spin {
  to {
    transform: rotate(360deg);
  }
}
</style>

<style scoped src="./plus-quota-window.css"></style>
<style scoped src="./plus-accounts-layout.css"></style>

<style scoped>
.credits-tag {
  display: inline-flex;
  align-items: center;
  gap: 5px;
  padding: 3px 9px;
  line-height: 20px;
  font-size: 12px;
  font-weight: 650;
  font-variant-numeric: tabular-nums;
  border: 1px solid
    color-mix(in srgb, var(--cpa-primary) 20%, var(--cpa-border));
  border-radius: 6px;
  color: var(--cpa-primary);
  background: var(--cpa-primary-wash);
  white-space: nowrap;
}
</style>
