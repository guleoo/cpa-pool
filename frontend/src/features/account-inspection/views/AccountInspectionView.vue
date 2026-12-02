<script setup lang="ts">
import { computed, h, onBeforeUnmount, onMounted, ref } from 'vue'
import {
  NAlert,
  NButton,
  NCard,
  NDataTable,
  NEmpty,
  NIcon,
  NInput,
  NInputNumber,
  NModal,
  NProgress,
  NSelect,
  NSpace,
  NSpin,
  NSwitch,
  NTabPane,
  NTabs,
  NTag,
  NTooltip,
  useMessage,
  type DataTableColumns,
} from 'naive-ui'
import {
  Activity,
  CheckCircle2,
  Clock,
  Info,
  Play,
  RefreshCw,
  Save,
  Search,
  ShieldAlert,
  ShieldCheck,
  SlidersHorizontal,
  Sparkles,
  Zap,
} from 'lucide-vue-next'

import {
  getAccountInspectionState,
  triggerAccountInspectionCheck,
  updateAccountInspectionSettings,
} from '../api/accountInspectionApi'
import ProviderIcon from '@/shared/components/ProviderIcon.vue'
import { useI18n } from '@/shared/i18n'
import type {
  InspectionConfig,
  InspectionEvent,
  InspectionOverride,
  InspectionRow,
  InspectionStateResponse,
} from '@/shared/types/api'

const { t, errorText } = useI18n()
const message = useMessage()

const loading = ref(true)
const saving = ref(false)
const checking = ref(false)
const state = ref<InspectionStateResponse | null>(null)
const draft = ref<InspectionConfig>({
  enabled: false,
  ignore_external_changes: false,
  interval_minutes: 10,
  min_interval_seconds: 30,
  five_hour: 5,
  weekly: 5,
  overrides: {},
})
const dirty = ref(false)
const nowSec = ref(Math.floor(Date.now() / 1000))

const searchQuery = ref('')
const statusFilter = ref('all')
const sortBy = ref('default')
const algoModalOpen = ref(false)

// Per-card override modal state
const overrideModalOpen = ref(false)
const editingRow = ref<InspectionRow | null>(null)
const editingManaged = ref(true)
const editingFiveCustom = ref<number | null>(null)
const editingWeekCustom = ref<number | null>(null)

let pollTimer: number | undefined
let tickTimer: number | undefined

function cloneConfig(cfg: InspectionConfig): InspectionConfig {
  const overrides: Record<string, InspectionOverride> = {}
  for (const [k, v] of Object.entries(cfg.overrides || {})) {
    overrides[k] = {
      identity: { ...v.identity },
      ...(v.managed !== undefined ? { managed: v.managed } : {}),
      ...(v.five_hour !== undefined ? { five_hour: v.five_hour } : {}),
      ...(v.weekly !== undefined ? { weekly: v.weekly } : {}),
    }
  }
  return {
    enabled: Boolean(cfg.enabled),
    ignore_external_changes: Boolean(cfg.ignore_external_changes),
    interval_minutes: Number(cfg.interval_minutes) || 10,
    min_interval_seconds: Number(cfg.min_interval_seconds) || 30,
    five_hour: typeof cfg.five_hour === 'number' ? cfg.five_hour : 5,
    weekly: typeof cfg.weekly === 'number' ? cfg.weekly : 5,
    overrides,
  }
}

async function fetchState(silent = false) {
  if (!silent) {
    loading.value = true
  }
  try {
    const res = await getAccountInspectionState()
    state.value = res
    if (!dirty.value) {
      draft.value = cloneConfig(res.config)
    }
  } catch (err) {
    if (!silent) {
      message.error(errorText(err, '加载巡检状态失败', 'Failed to load inspection state'))
    }
  } finally {
    loading.value = false
    schedulePoll()
  }
}

function schedulePoll() {
  if (pollTimer !== undefined) {
    window.clearTimeout(pollTimer)
    pollTimer = undefined
  }
  if (document.hidden) {
    return
  }
  const delay = state.value?.running ? 3000 : 15000
  pollTimer = window.setTimeout(() => {
    if (!document.hidden) {
      void fetchState(true)
    }
  }, delay)
}

function handleVisibilityChange() {
  if (document.hidden) {
    if (pollTimer !== undefined) {
      window.clearTimeout(pollTimer)
      pollTimer = undefined
    }
    return
  }
  nowSec.value = Math.floor(Date.now() / 1000)
  void fetchState(true)
}

onMounted(() => {
  void fetchState(false)
  document.addEventListener('visibilitychange', handleVisibilityChange)
  tickTimer = window.setInterval(() => {
    if (!document.hidden) {
      nowSec.value = Math.floor(Date.now() / 1000)
    }
  }, 1000)
})

onBeforeUnmount(() => {
  document.removeEventListener('visibilitychange', handleVisibilityChange)
  if (pollTimer !== undefined) {
    window.clearTimeout(pollTimer)
  }
  if (tickTimer !== undefined) {
    window.clearInterval(tickTimer)
  }
})

function markDirty() {
  dirty.value = true
}

async function saveConfig(overrideConfig?: InspectionConfig) {
  const payload = overrideConfig ?? draft.value
  saving.value = true
  try {
    const res = await updateAccountInspectionSettings(payload)
    state.value = res
    if (overrideConfig && dirty.value) {
      draft.value.overrides = cloneConfig(res.config).overrides
    } else {
      draft.value = cloneConfig(res.config)
      dirty.value = false
    }
    message.success(t('巡检配置已保存', 'Inspection settings saved'))
  } catch (err) {
    message.error(errorText(err, '保存巡检配置失败', 'Failed to save inspection settings'))
  } finally {
    saving.value = false
  }
}

async function handleCheckNow() {
  checking.value = true
  try {
    await triggerAccountInspectionCheck()
    message.success(t('已触发立即巡检', 'Immediate inspection triggered'))
    window.setTimeout(() => {
      void fetchState(true)
    }, 600)
  } catch (err) {
    message.error(errorText(err, '触发巡检失败', 'Failed to trigger inspection'))
  } finally {
    checking.value = false
  }
}

function hasCustomOverride(authIndex: string): boolean {
  const ov = draft.value.overrides[authIndex]
  return Boolean(ov && (ov.five_hour !== undefined || ov.weekly !== undefined || ov.managed !== undefined))
}

function isRowManaged(row: InspectionRow): boolean {
  const ov = state.value?.config.overrides?.[row.identity.auth_index]
  if (ov && ov.managed !== undefined) {
    return ov.managed
  }
  return row.managed
}

async function toggleCardManaged(row: InspectionRow, nextManaged: boolean) {
  const base = state.value?.config ? cloneConfig(state.value.config) : cloneConfig(draft.value)
  const key = row.identity.auth_index
  const existing = base.overrides[key] ?? { identity: { ...row.identity } }
  existing.identity = { ...row.identity }
  if (nextManaged) {
    delete existing.managed
  } else {
    existing.managed = false
  }
  if (existing.managed === undefined && existing.five_hour === undefined && existing.weekly === undefined) {
    delete base.overrides[key]
  } else {
    base.overrides[key] = existing
  }
  await saveConfig(base)
}

function openOverrideModal(row: InspectionRow) {
  editingRow.value = row
  const ov = draft.value.overrides[row.identity.auth_index]
  editingManaged.value = ov?.managed ?? true
  editingFiveCustom.value = ov?.five_hour ?? null
  editingWeekCustom.value = ov?.weekly ?? null
  overrideModalOpen.value = true
}

async function applyOverrideModal() {
  if (!editingRow.value) return
  const next = cloneConfig(draft.value)
  const key = editingRow.value.identity.auth_index
  const entry: InspectionOverride = {
    identity: { ...editingRow.value.identity },
  }
  if (!editingManaged.value) {
    entry.managed = false
  }
  if (editingFiveCustom.value !== null && !Number.isNaN(editingFiveCustom.value)) {
    entry.five_hour = editingFiveCustom.value
  }
  if (editingWeekCustom.value !== null && !Number.isNaN(editingWeekCustom.value)) {
    entry.weekly = editingWeekCustom.value
  }
  if (entry.managed === undefined && entry.five_hour === undefined && entry.weekly === undefined) {
    delete next.overrides[key]
  } else {
    next.overrides[key] = entry
  }
  overrideModalOpen.value = false
  await saveConfig(next)
}

async function clearCardOverride() {
  if (!editingRow.value) return
  const next = cloneConfig(draft.value)
  delete next.overrides[editingRow.value.identity.auth_index]
  overrideModalOpen.value = false
  await saveConfig(next)
}

const rows = computed(() => state.value?.rows ?? [])
const events = computed(() => state.value?.events ?? [])
const historyRows = computed(() => state.value?.history ?? [])

const stats = computed(() => {
  const list = rows.value
  const total = list.length
  const managed = list.filter((r) => isRowManaged(r)).length
  const healthy = list.filter((r) => r.status === '可用').length
  const owned = list.filter((r) => r.owned).length
  const lowOrDisabled = list.filter(
    (r) => r.status === '自动禁用' || r.status === '低于阈值' || r.status === '已禁用',
  ).length
  const skipped = list.filter((r) => r.status === '跳过').length
  return { total, managed, healthy, owned, lowOrDisabled, skipped }
})

const statusOptions = computed(() => [
  { label: t('全部状态', 'All statuses'), value: 'all' },
  { label: t('可用', 'Available'), value: '可用' },
  { label: t('自动禁用', 'Auto-disabled'), value: '自动禁用' },
  { label: t('低于阈值', 'Below threshold'), value: '低于阈值' },
  { label: t('已禁用', 'Disabled'), value: '已禁用' },
  { label: t('手动接管', 'Manual Override'), value: '手动接管' },
  { label: t('未确认', 'Unconfirmed'), value: '未确认' },
])

const sortOptions = computed(() => [
  { label: t('默认排序', 'Default'), value: 'default' },
  { label: t('5 小时剩余升序', '5h remaining asc'), value: 'five_asc' },
  { label: t('周剩余升序', 'Weekly remaining asc'), value: 'week_asc' },
  { label: t('下次巡检优先', 'Next check soonest'), value: 'next_asc' },
  { label: t('活动次数降序', 'Most active'), value: 'activity_desc' },
])

const filteredRows = computed(() => {
  const q = searchQuery.value.trim().toLowerCase()
  const list = rows.value.filter((row) => {
    if (statusFilter.value !== 'all' && row.status !== statusFilter.value) {
      return false
    }
    if (!q) return true
    const haystack = [
      row.alias,
      row.identity.name,
      row.account,
      row.identity.email,
      row.identity.auth_index,
      row.plan ?? '',
      row.reason,
    ]
      .join(' ')
      .toLowerCase()
    return haystack.includes(q)
  })
  if (sortBy.value === 'five_asc') {
    return [...list].sort((a, b) => (a.five_hour ?? 999) - (b.five_hour ?? 999))
  }
  if (sortBy.value === 'week_asc') {
    return [...list].sort((a, b) => (a.weekly ?? 999) - (b.weekly ?? 999))
  }
  if (sortBy.value === 'next_asc') {
    return [...list].sort((a, b) => (a.next_check || 9e12) - (b.next_check || 9e12))
  }
  if (sortBy.value === 'activity_desc') {
    return [...list].sort((a, b) => (b.activity_total || 0) - (a.activity_total || 0))
  }
  return list
})

function statusTagType(status: string): 'success' | 'warning' | 'error' | 'info' | 'default' {
  switch (status) {
    case '可用':
      return 'success'
    case '自动禁用':
      return 'warning'
    case '低于阈值':
    case '未确认':
      return 'error'
    case '手动接管':
      return 'info'
    case '已禁用':
    default:
      return 'default'
  }
}

function localizedStatus(status: string): string {
  switch (status) {
    case '可用':
      return t('可用', 'Available')
    case '自动禁用':
      return t('自动禁用', 'Auto-disabled')
    case '低于阈值':
      return t('低于阈值', 'Below threshold')
    case '已禁用':
      return t('已禁用', 'Disabled')
    case '手动接管':
      return t('手动接管', 'Manual Override')
    case '未确认':
      return t('未确认', 'Unconfirmed')
    default:
      return status
  }
}

function cardAccentClass(row: InspectionRow): string {
  if (row.status === '可用') return 'accent-healthy'
  if (row.status === '自动禁用') return 'accent-warning'
  if (row.status === '低于阈值' || row.status === '未确认') return 'accent-danger'
  return 'accent-muted'
}

function meterColor(value: number | null, threshold: number): string {
  if (value === null) return 'var(--cpa-text-muted)'
  if (value <= threshold) return 'var(--cpa-danger)'
  if (value <= Math.max(threshold * 2, 20)) return 'var(--cpa-warning)'
  return 'var(--cpa-success)'
}

function primaryWindowLabel(row: InspectionRow): string {
  switch (row.primary_window) {
    case 'daily':
      return t('日窗口', 'Daily Window')
    case 'monthly':
      return t('月窗口', 'Monthly Window')
    case undefined:
    case '':
    case '5h':
      return t('5 小时窗口', '5h Window')
    default:
      return row.primary_window
  }
}

function quotaWindowCount(row: InspectionRow): number {
  return (row.five_hour != null ? 1 : 0) + (row.weekly != null ? 1 : 0)
}

function formatPercent(v: number | null | undefined): string {
  if (v === null || v === undefined || Number.isNaN(v)) return '--'
  return `${v.toFixed(1)}%`
}

function formatDuration(sec: number): string {
  if (!sec || sec <= 0) return '0s'
  const rounded = Math.round(sec)
  if (rounded < 60) return `${rounded}s`
  const mins = Math.floor(rounded / 60)
  const rem = rounded % 60
  if (mins < 60) return rem > 0 ? `${mins}m ${rem}s` : `${mins}m`
  const hrs = Math.floor(mins / 60)
  const remMins = mins % 60
  return remMins > 0 ? `${hrs}h ${remMins}m` : `${hrs}h`
}

function formatCountdown(unixSec: number | undefined): string {
  if (!unixSec || unixSec <= 0) return t('待定', 'Pending')
  const diff = unixSec - nowSec.value
  if (diff <= 0) return t('即将执行', 'Due now')
  return formatDuration(diff)
}

function formatUnixClock(unixSec: number | undefined): string {
  if (!unixSec || unixSec <= 0) return '--'
  const d = new Date(unixSec * 1000)
  return d.toLocaleTimeString([], { hour: '2-digit', minute: '2-digit', second: '2-digit' })
}

function formatUnixDateTime(unixSec: number | undefined): string {
  if (!unixSec || unixSec <= 0) return '--'
  const d = new Date(unixSec * 1000)
  return `${d.toLocaleDateString()} ${d.toLocaleTimeString([], { hour: '2-digit', minute: '2-digit', second: '2-digit' })}`
}

const eventColumns = computed<DataTableColumns<InspectionEvent>>(() => [
  {
    title: t('时间', 'Time'),
    key: 'time',
    width: 170,
    render: (row) => formatUnixDateTime(row.time),
  },
  {
    title: t('凭证', 'Credential'),
    key: 'name',
    ellipsis: { tooltip: true },
  },
  {
    title: t('动作', 'Action'),
    key: 'action',
    width: 120,
    render: (row) =>
      h(
        NTag,
        {
          size: 'small',
          round: true,
          bordered: false,
          type:
            row.action === '自动启用'
              ? 'success'
              : row.action === '自动禁用'
                ? 'warning'
                : 'default',
        },
        { default: () => row.action },
      ),
  },
  {
    title: t('原因', 'Reason'),
    key: 'reason',
    ellipsis: { tooltip: true },
  },
])

const historyColumns = computed<DataTableColumns<InspectionRow>>(() => [
  {
    title: t('采样时间', 'Sampled At'),
    key: 'checked_at',
    width: 170,
    render: (row) => formatUnixDateTime(row.checked_at),
  },
  {
    title: t('凭证', 'Credential'),
    key: 'name',
    ellipsis: { tooltip: true },
    render: (row) => row.alias || row.identity.name || row.account,
  },
  {
    title: t('5h 剩余', '5h Left'),
    key: 'five_hour',
    width: 96,
    render: (row) => formatPercent(row.five_hour),
  },
  {
    title: t('周剩余', '7d Left'),
    key: 'weekly',
    width: 96,
    render: (row) => formatPercent(row.weekly),
  },
  {
    title: t('状态', 'Status'),
    key: 'status',
    width: 110,
    render: (row) =>
      h(
        NTag,
        { size: 'small', round: true, bordered: false, type: statusTagType(row.status) },
        { default: () => localizedStatus(row.status) },
      ),
  },
  {
    title: t('说明', 'Detail'),
    key: 'reason',
    ellipsis: { tooltip: true },
  },
])
</script>

<template>
  <div class="page inspection-page">
    <div class="page-header">
      <div>
        <h1 class="page-title">{{ t('账号巡检', 'Account Inspection') }}</h1>
        <p class="page-subtitle">
          {{
            t(
              '动态追踪凭证窗口额度，低额自动停用、重置自动恢复，不覆盖手动禁用',
              'Track window quotas, auto-disable on low balance, and recover on reset safely',
            )
          }}
        </p>
      </div>
      <NSpace align="center" :size="10">
        <NButton secondary @click="algoModalOpen = true">
          <template #icon>
            <NIcon :component="Info" />
          </template>
          {{ t('监控算法说明', 'Algorithm') }}
        </NButton>
        <NButton secondary :loading="loading" @click="fetchState(false)">
          <template #icon>
            <NIcon :component="RefreshCw" />
          </template>
          {{ t('刷新', 'Refresh') }}
        </NButton>
        <NButton
          type="primary"
          :loading="checking || Boolean(state?.running)"
          :disabled="!state?.cpa_configured"
          @click="handleCheckNow"
        >
          <template #icon>
            <NIcon :component="Play" />
          </template>
          {{ state?.running ? t('巡检中...', 'Inspecting...') : t('立即巡检', 'Inspect Now') }}
        </NButton>
      </NSpace>
    </div>

    <NAlert
      v-if="state && !state.cpa_configured"
      type="warning"
      :title="t('尚未配置 CPA 管理连接', 'CPA Management Not Configured')"
    >
      {{
        t(
          '请先在「系统设置」中配置 CLIProxyAPI 地址和管理密钥，账号巡检才能拉取凭证并查询官方窗口额度。',
          'Configure the CLIProxyAPI URL and management key in System Settings first so inspection can query Codex credentials.',
        )
      }}
    </NAlert>

    <NAlert v-if="state?.error" type="error" :title="t('最近一次巡检异常', 'Last Inspection Error')">
      {{ state.error }}
    </NAlert>

    <!-- Summary KPI Strip -->
    <div class="metric-grid inspection-metrics">
      <div class="metric-card" :class="draft.enabled ? 'is-teal' : 'is-warning'">
        <div class="metric-icon">
          <NIcon :size="24" :component="ShieldCheck" />
        </div>
        <span class="metric-label">{{ t('守护状态', 'Guard Status') }}</span>
        <span class="metric-value">
          {{ draft.enabled ? t('已开启', 'Active') : t('已暂停', 'Paused') }}
        </span>
        <span class="metric-footnote">
          {{
            state?.running
              ? t('正在扫描凭证...', 'Scanning now...')
              : state?.next_check
                ? `${t('下次巡检', 'Next')}: ${formatCountdown(state.next_check)}`
                : t('等待触发', 'Idle')
          }}
        </span>
      </div>

      <div class="metric-card is-blue">
        <div class="metric-icon">
          <NIcon :size="24" :component="Activity" />
        </div>
        <span class="metric-label">{{ t('纳入监控凭证', 'Monitored Credentials') }}</span>
        <span class="metric-value">{{ stats.managed }} / {{ stats.total }}</span>
        <span class="metric-footnote">
          {{
            stats.skipped > 0
              ? `${t('安全跳过', 'Skipped')}: ${stats.skipped}`
              : t('单文件独占凭证自动纳入', 'Single-file credentials tracked')
          }}
        </span>
      </div>

      <div class="metric-card is-green">
        <div class="metric-icon">
          <NIcon :size="24" :component="CheckCircle2" />
        </div>
        <span class="metric-label">{{ t('健康可用', 'Healthy') }}</span>
        <span class="metric-value">{{ stats.healthy }}</span>
        <span class="metric-footnote">
          {{
            state?.last_checked
              ? `${t('上次同步', 'Last sync')}: ${formatUnixClock(state.last_checked)}`
              : t('尚未采样', 'No sample yet')
          }}
        </span>
      </div>

      <div class="metric-card" :class="stats.owned > 0 ? 'is-orange' : 'is-purple'">
        <div class="metric-icon">
          <NIcon :size="24" :component="ShieldAlert" />
        </div>
        <span class="metric-label">{{ t('守护接管停用', 'Guard-Owned Disabled') }}</span>
        <span class="metric-value">{{ stats.owned }}</span>
        <span class="metric-footnote">
          {{ `${t('低额或已禁用', 'Low/Disabled')}: ${stats.lowOrDisabled}` }}
        </span>
      </div>
    </div>

    <!-- Global Inspection Policy Card -->
    <div class="panel">
      <div class="panel-inner">
        <div class="policy-header">
          <div class="section-title" style="margin-bottom: 0">
            <NIcon :size="17" :component="SlidersHorizontal" />
            <span>{{ t('巡检策略配置', 'Inspection Policy') }}</span>
            <NTag v-if="dirty" size="small" type="warning" round :bordered="false">
              {{ t('有未保存更改', 'Unsaved changes') }}
            </NTag>
          </div>
          <NButton
            type="primary"
            size="small"
            :loading="saving"
            :disabled="!dirty"
            @click="saveConfig()"
          >
            <template #icon>
              <NIcon :component="Save" />
            </template>
            {{ t('保存配置', 'Save Settings') }}
          </NButton>
        </div>

        <div class="policy-grid">
          <div class="policy-field policy-toggle">
            <div class="policy-toggle-copy">
              <span class="policy-label">{{ t('启用自动守护', 'Enable Auto Guard') }}</span>
              <small>{{ t('低额自动禁用，窗口恢复后自动重新启用', 'Auto-disable on low quota and auto-recover after reset') }}</small>
            </div>
            <NSwitch v-model:value="draft.enabled" @update:value="markDirty" />
          </div>

          <div class="policy-field policy-toggle">
            <div class="policy-toggle-copy">
              <span class="policy-label">{{ t('忽略外部手动修改', 'Ignore External Changes') }}</span>
              <small>{{ t('关闭时，若外部手动启用了已停用凭证，巡检将释放接管', 'When off, external re-enable cancels guard ownership') }}</small>
            </div>
            <NSwitch v-model:value="draft.ignore_external_changes" @update:value="markDirty" />
          </div>

          <div class="policy-field">
            <span class="policy-label">{{ t('5 小时停用阈值 (%)', '5h Disable Threshold (%)') }}</span>
            <NInputNumber
              v-model:value="draft.five_hour"
              :min="0"
              :max="100"
              :step="1"
              :precision="1"
              @update:value="markDirty"
            />
          </div>

          <div class="policy-field">
            <span class="policy-label">{{ t('7 天停用阈值 (%)', '7d Disable Threshold (%)') }}</span>
            <NInputNumber
              v-model:value="draft.weekly"
              :min="0"
              :max="100"
              :step="1"
              :precision="1"
              @update:value="markDirty"
            />
          </div>

          <div class="policy-field">
            <span class="policy-label">{{ t('最大巡检间隔 (分钟)', 'Max Interval (min)') }}</span>
            <NInputNumber
              v-model:value="draft.interval_minutes"
              :min="1"
              :max="1440"
              :precision="0"
              @update:value="markDirty"
            />
          </div>

          <div class="policy-field">
            <span class="policy-label">{{ t('最小巡检间隔 (秒)', 'Min Interval (sec)') }}</span>
            <NInputNumber
              v-model:value="draft.min_interval_seconds"
              :min="1"
              :max="draft.interval_minutes * 60"
              :precision="0"
              @update:value="markDirty"
            />
          </div>
        </div>
      </div>
    </div>

    <!-- Credential Cards Section -->
    <div class="panel">
      <div class="panel-inner">
        <div class="cards-toolbar">
          <div class="section-title" style="margin-bottom: 0">
            <NIcon :size="17" :component="Sparkles" />
            <span>{{ t('凭证巡检卡片', 'Credential Inspection Cards') }}</span>
            <NTag size="small" :bordered="false" round>{{ filteredRows.length }}</NTag>
          </div>
          <div class="cards-filters">
            <NInput
              v-model:value="searchQuery"
              clearable
              size="small"
              class="filter-search"
              :placeholder="t('搜索名称、邮箱或 auth_index', 'Search name, email, or auth_index')"
            >
              <template #prefix>
                <NIcon :component="Search" />
              </template>
            </NInput>
            <NSelect
              v-model:value="statusFilter"
              size="small"
              class="filter-select"
              :options="statusOptions"
            />
            <NSelect
              v-model:value="sortBy"
              size="small"
              class="filter-select"
              :options="sortOptions"
            />
          </div>
        </div>

        <NSpin :show="loading && rows.length === 0">
          <NEmpty
            v-if="!loading && filteredRows.length === 0"
            class="empty-state"
            :description="
              rows.length === 0
                ? t('暂无 Codex 凭证数据，点击「立即巡检」获取最新状态', 'No Codex credentials yet. Click Inspect Now to scan.')
                : t('没有匹配当前筛选条件的凭证', 'No credentials match the current filter')
            "
          />

          <div v-else class="inspection-card-grid">
            <NCard
              v-for="row in filteredRows"
              :key="row.identity.auth_index || row.identity.name"
              class="cred-card"
              :class="cardAccentClass(row)"
              :bordered="true"
              size="small"
            >
              <!-- Card Header -->
              <div class="cred-card-head">
                <div class="cred-card-title-wrap">
                  <ProviderIcon provider="codex" :size="22" />
                  <div class="cred-card-identity">
                    <div class="cred-card-name" :title="row.alias || row.identity.name">
                      {{ row.alias || row.identity.name || row.account }}
                    </div>
                    <div class="cred-card-sub" :title="row.account || row.identity.auth_index">
                      <span>{{ row.account || row.identity.name }}</span>
                      <span v-if="row.plan" class="cred-plan-pill">{{ row.plan }}</span>
                    </div>
                  </div>
                </div>
                <div class="cred-card-badges">
                  <NTag
                    size="small"
                    round
                    :bordered="false"
                    :type="statusTagType(row.status)"
                  >
                    {{ localizedStatus(row.status) }}
                  </NTag>
                  <NTooltip v-if="row.owned" trigger="hover">
                    <template #trigger>
                      <NTag size="small" round :bordered="false" type="info">
                        {{ t('守护接管', 'Owned') }}
                      </NTag>
                    </template>
                    {{ t('由账号巡检自动停用，所有窗口恢复高于阈值后将自动重新启用', 'Disabled by guard; will auto-enable once every window exceeds its threshold') }}
                  </NTooltip>
                </div>
              </div>

              <!-- Quota windows: only those the upstream reports for this credential -->
              <div v-if="quotaWindowCount(row) === 0" class="quota-meters-empty">
                {{ t('尚未获取到额度窗口', 'No quota windows observed yet') }}
              </div>
              <div v-else class="quota-meters" :class="{ 'is-single': quotaWindowCount(row) === 1 }">
                <div v-if="row.five_hour != null" class="quota-meter-box">
                  <div class="meter-row">
                    <span class="meter-label">
                      {{ primaryWindowLabel(row) }}
                      <span class="threshold-chip">≤ {{ row.five_hour_threshold }}%</span>
                    </span>
                    <strong
                      class="meter-value"
                      :style="{ color: meterColor(row.five_hour, row.five_hour_threshold) }"
                    >
                      {{ formatPercent(row.five_hour) }}
                    </strong>
                  </div>
                  <NProgress
                    type="line"
                    :percentage="row.five_hour ?? 0"
                    :show-indicator="false"
                    :height="7"
                    :border-radius="999"
                    :color="meterColor(row.five_hour, row.five_hour_threshold)"
                    rail-color="var(--cpa-surface-muted)"
                  />
                  <div class="meter-foot">
                    <span>
                      {{
                        row.five_reset
                          ? `${t('重置', 'Reset')}: ${formatCountdown(row.five_reset)}`
                          : t('重置未知', 'Reset N/A')
                      }}
                    </span>
                    <span v-if="(row.five_peak_per_minute ?? 0) > 0.005" class="rate-chip">
                      <NIcon :size="11" :component="Zap" />
                      {{ (row.five_peak_per_minute ?? 0).toFixed(2) }}%/m
                    </span>
                  </div>
                </div>

                <div v-if="row.weekly != null" class="quota-meter-box">
                  <div class="meter-row">
                    <span class="meter-label">
                      {{ t('7 天窗口', '7d Window') }}
                      <span class="threshold-chip">≤ {{ row.weekly_threshold }}%</span>
                    </span>
                    <strong
                      class="meter-value"
                      :style="{ color: meterColor(row.weekly, row.weekly_threshold) }"
                    >
                      {{ formatPercent(row.weekly) }}
                    </strong>
                  </div>
                  <NProgress
                    type="line"
                    :percentage="row.weekly ?? 0"
                    :show-indicator="false"
                    :height="7"
                    :border-radius="999"
                    :color="meterColor(row.weekly, row.weekly_threshold)"
                    rail-color="var(--cpa-surface-muted)"
                  />
                  <div class="meter-foot">
                    <span>
                      {{
                        row.weekly_reset
                          ? `${t('重置', 'Reset')}: ${formatCountdown(row.weekly_reset)}`
                          : t('重置未知', 'Reset N/A')
                      }}
                    </span>
                    <span v-if="(row.weekly_peak_per_minute ?? 0) > 0.005" class="rate-chip">
                      <NIcon :size="11" :component="Zap" />
                      {{ (row.weekly_peak_per_minute ?? 0).toFixed(2) }}%/m
                    </span>
                  </div>
                </div>
              </div>

              <!-- Dynamic Scheduler Telemetry -->
              <div class="telemetry-strip">
                <div class="tele-item">
                  <span class="tele-label">{{ t('下次检查', 'Next Check') }}</span>
                  <span class="tele-val">
                    <NIcon :size="12" :component="Clock" />
                    {{ formatCountdown(row.next_check) }}
                  </span>
                </div>
                <div class="tele-item">
                  <span class="tele-label">{{ t('动态间隔', 'Interval') }}</span>
                  <span class="tele-val">
                    {{ row.interval_seconds ? formatDuration(row.interval_seconds) : '--' }}
                  </span>
                </div>
                <div class="tele-item">
                  <span class="tele-label">{{ t('调用活动', 'Activity') }}</span>
                  <span class="tele-val">{{ row.activity_total ?? 0 }}</span>
                </div>
                <div class="tele-item">
                  <span class="tele-label">{{ t('最近采样', 'Sampled') }}</span>
                  <span class="tele-val">{{ formatUnixClock(row.checked_at) }}</span>
                </div>
              </div>

              <!-- Reason / Diagnostic Strip -->
              <div v-if="row.reason" class="cred-reason">
                {{ row.reason }}
              </div>

              <!-- Card Footer Controls -->
              <div class="cred-card-footer">
                <div class="cred-switch-wrap">
                  <NSwitch
                    size="small"
                    :value="isRowManaged(row)"
                    :disabled="saving || row.status === '跳过'"
                    @update:value="(val: boolean) => toggleCardManaged(row, val)"
                  />
                  <span>{{ isRowManaged(row) ? t('参与巡检', 'Monitored') : t('已排除', 'Excluded') }}</span>
                </div>
                <NButton
                  size="tiny"
                  secondary
                  :type="hasCustomOverride(row.identity.auth_index) ? 'primary' : 'default'"
                  :disabled="row.status === '跳过'"
                  @click="openOverrideModal(row)"
                >
                  <template #icon>
                    <NIcon :component="SlidersHorizontal" />
                  </template>
                  {{
                    hasCustomOverride(row.identity.auth_index)
                      ? t('已自定义阈值', 'Custom Thresholds')
                      : t('单凭证阈值', 'Overrides')
                  }}
                </NButton>
              </div>
            </NCard>
          </div>
        </NSpin>
      </div>
    </div>

    <!-- Activity & Sampling History -->
    <div class="panel table-panel">
      <NTabs type="line" animated>
        <NTabPane name="events" :tab="`${t('自动操作记录', 'Guard Actions')} (${events.length})`">
          <NDataTable
            size="small"
            :columns="eventColumns"
            :data="events"
            :bordered="false"
            :pagination="{ pageSize: 10 }"
          />
        </NTabPane>
        <NTabPane name="history" :tab="`${t('最近巡检采样', 'Recent Samples')} (${historyRows.length})`">
          <NDataTable
            size="small"
            :columns="historyColumns"
            :data="historyRows"
            :bordered="false"
            :pagination="{ pageSize: 10 }"
          />
        </NTabPane>
      </NTabs>
    </div>

    <!-- Per-Credential Override Modal -->
    <NModal
      v-model:show="overrideModalOpen"
      preset="card"
      :style="{ width: 'min(520px, calc(100vw - 32px))' }"
      :title="
        editingRow
          ? `${t('单凭证巡检策略', 'Per-Credential Policy')} · ${editingRow.alias || editingRow.identity.name}`
          : t('单凭证巡检策略', 'Per-Credential Policy')
      "
    >
      <NSpace vertical :size="14">
        <div class="override-row">
          <span>{{ t('纳入自动巡检', 'Include in Inspection') }}</span>
          <NSwitch v-model:value="editingManaged" />
        </div>
        <div class="override-field">
          <span class="policy-label">
            {{ t('5 小时停用阈值 (%) — 留空使用全局默认', '5h Threshold (%) — Empty uses global default') }}
            ({{ draft.five_hour }}%)
          </span>
          <NInputNumber
            v-model:value="editingFiveCustom"
            clearable
            :min="0"
            :max="100"
            :step="1"
            :precision="1"
            :placeholder="String(draft.five_hour)"
          />
        </div>
        <div class="override-field">
          <span class="policy-label">
            {{ t('7 天停用阈值 (%) — 留空使用全局默认', '7d Threshold (%) — Empty uses global default') }}
            ({{ draft.weekly }}%)
          </span>
          <NInputNumber
            v-model:value="editingWeekCustom"
            clearable
            :min="0"
            :max="100"
            :step="1"
            :precision="1"
            :placeholder="String(draft.weekly)"
          />
        </div>
        <NSpace justify="space-between">
          <NButton quaternary type="warning" :loading="saving" @click="clearCardOverride">
            {{ t('恢复全局默认', 'Reset to Global') }}
          </NButton>
          <NSpace>
            <NButton @click="overrideModalOpen = false">{{ t('取消', 'Cancel') }}</NButton>
            <NButton type="primary" :loading="saving" @click="applyOverrideModal">
              {{ t('保存', 'Save') }}
            </NButton>
          </NSpace>
        </NSpace>
      </NSpace>
    </NModal>

    <!-- Algorithm Explanation Modal -->
    <NModal
      v-model:show="algoModalOpen"
      preset="card"
      :style="{ width: 'min(620px, calc(100vw - 32px))', maxHeight: '84vh' }"
      :content-style="{ maxHeight: '68vh', overflowY: 'auto' }"
      :title="t('动态监控与所有权保护算法', 'Dynamic Monitoring & Ownership Protection')"
    >
      <div class="algo-content">
        <p>
          <strong>1. {{ t('速率自适应巡检间隔', 'Burn-Rate Adaptive Interval') }}</strong><br>
          {{
            t(
              '每个凭证独立追踪 5h 与 7d 窗口的剩余消耗速率（带 600 秒半衰期的峰值衰减）。距阈值越近、消耗越快，采样间隔自动收敛至最小间隔；空闲或远离阈值时自动回退至最大间隔，极大降低低配机与上游接口负担。',
              'Each credential tracks 5h and 7d depletion rates with a 600s half-life peak decay. Faster burn or smaller margin shrinks the interval down to min_interval; idle credentials back off to max_interval.',
            )
          }}
        </p>
        <p>
          <strong>2. {{ t('调用活动即时唤醒', 'Activity-Driven Wakeup') }}</strong><br>
          {{
            t(
              '当收到属于某凭证的新调用记录时，空闲凭证会立即唤醒并安排快速探测，无需盲目全量高频轮询。',
              'When usage activity arrives for an idle credential, a fast probe is scheduled immediately instead of blind polling.',
            )
          }}
        </p>
        <p>
          <strong>3. {{ t('窗口重置对齐与陈旧重试上限', 'Reset Alignment & Stale Retry Cap') }}</strong><br>
          {{
            t(
              '已停用凭证直接对齐到窗口 reset_at 时间点唤醒恢复；若上游重置时间滞后，最多快速重试 2 次后回退至最大间隔，避免死循环轮询。',
              'Disabled credentials sleep until window reset_at; if upstream reset lags, at most 2 fast retries occur before backing off to max_interval.',
            )
          }}
        </p>
        <p>
          <strong>4. {{ t('所有权账本与安全边界', 'Ownership Ledger & Safety Guards') }}</strong><br>
          {{
            t(
              '停用前写入待确认账本并校验凭证身份与 updated_at：手动禁用的账号永远不会被自动恢复；多凭证共享同一认证文件或仅内存凭证会被自动跳过，防止误操作。',
              'Pending/owned ledger with identity & updated_at checks ensures manually disabled accounts are never auto-enabled, and shared-file or runtime-only entries are safely skipped.',
            )
          }}
        </p>
      </div>
    </NModal>
  </div>
</template>

<style scoped>
.inspection-metrics {
  grid-template-columns: repeat(4, minmax(160px, 1fr));
}

.policy-header {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
  margin-bottom: 14px;
}

.policy-grid {
  display: grid;
  grid-template-columns: repeat(6, minmax(0, 1fr));
  gap: 12px;
  align-items: end;
}

.policy-field {
  display: flex;
  flex-direction: column;
  gap: 6px;
}

.policy-toggle {
  grid-column: span 3;
  flex-direction: row;
  align-items: center;
  justify-content: space-between;
  padding: 10px 12px;
  border: 1px solid var(--cpa-border);
  border-radius: var(--cpa-radius-sm);
  background: var(--cpa-surface-muted);
}

.policy-toggle-copy {
  display: flex;
  flex-direction: column;
  gap: 2px;
}

.policy-toggle-copy small {
  color: var(--cpa-text-muted);
  font-size: 12px;
}

.policy-label {
  color: var(--cpa-text-muted);
  font-size: 12px;
  font-weight: 600;
}

.cards-toolbar {
  display: flex;
  align-items: center;
  justify-content: space-between;
  flex-wrap: wrap;
  gap: 12px;
  margin-bottom: 16px;
}

.cards-filters {
  display: flex;
  flex-wrap: wrap;
  gap: 8px;
  align-items: center;
}

.filter-search {
  width: 240px;
}

.filter-select {
  width: 150px;
}

.empty-state {
  padding: 40px 0;
}

.inspection-card-grid {
  display: grid;
  grid-template-columns: repeat(auto-fill, minmax(348px, 1fr));
  gap: 14px;
}

.cred-card {
  position: relative;
  overflow: hidden;
  border-radius: var(--cpa-radius);
  background: var(--cpa-surface-raised);
  border-color: var(--cpa-border);
  transition: border-color 160ms ease, box-shadow 160ms ease;
}

.cred-card:hover {
  border-color: var(--cpa-border-strong);
  box-shadow: var(--cpa-shadow-soft);
}

.cred-card::before {
  content: '';
  position: absolute;
  inset: 0 0 auto 0;
  height: 3px;
  background: var(--cpa-border-strong);
}

.cred-card.accent-healthy::before {
  background: var(--cpa-success);
}

.cred-card.accent-warning::before {
  background: var(--cpa-accent-orange);
}

.cred-card.accent-danger::before {
  background: var(--cpa-danger);
}

.cred-card-head {
  display: flex;
  align-items: flex-start;
  justify-content: space-between;
  gap: 10px;
  margin-bottom: 12px;
}

.cred-card-title-wrap {
  display: flex;
  align-items: center;
  gap: 10px;
  min-width: 0;
}

.cred-card-identity {
  min-width: 0;
}

.cred-card-name {
  color: var(--cpa-text-strong);
  font-size: 14px;
  font-weight: 700;
  white-space: nowrap;
  overflow: hidden;
  text-overflow: ellipsis;
}

.cred-card-sub {
  display: flex;
  align-items: center;
  gap: 6px;
  color: var(--cpa-text-muted);
  font-size: 12px;
  white-space: nowrap;
  overflow: hidden;
  text-overflow: ellipsis;
}

.cred-plan-pill {
  flex: 0 0 auto;
  padding: 0 6px;
  border-radius: 999px;
  background: var(--cpa-primary-weak);
  color: var(--cpa-primary);
  font-size: 11px;
  font-weight: 650;
}

.cred-card-badges {
  display: flex;
  flex-wrap: wrap;
  justify-content: flex-end;
  gap: 6px;
  flex-shrink: 0;
}

.quota-meters {
  display: grid;
  grid-template-columns: repeat(2, minmax(0, 1fr));
  gap: 10px;
  margin-bottom: 12px;
}

.quota-meters.is-single {
  grid-template-columns: minmax(0, 1fr);
}

.quota-meters-empty {
  margin-bottom: 12px;
  padding: 14px 10px;
  border: 1px dashed var(--cpa-border);
  border-radius: var(--cpa-radius-sm);
  color: var(--cpa-text-muted);
  font-size: 12px;
  text-align: center;
}

.quota-meter-box {
  padding: 10px;
  border: 1px solid var(--cpa-border);
  border-radius: var(--cpa-radius-sm);
  background: var(--cpa-surface-muted);
  display: flex;
  flex-direction: column;
  gap: 6px;
}

.meter-row {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 6px;
}

.meter-label {
  display: inline-flex;
  align-items: center;
  gap: 5px;
  color: var(--cpa-text-muted);
  font-size: 12px;
  font-weight: 600;
}

.threshold-chip {
  padding: 0 5px;
  border-radius: 4px;
  background: var(--cpa-surface);
  border: 1px solid var(--cpa-border);
  color: var(--cpa-text-muted);
  font-size: 10px;
}

.meter-value {
  font-size: 15px;
  font-weight: 760;
  font-variant-numeric: tabular-nums;
}

.meter-foot {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 6px;
  color: var(--cpa-text-muted);
  font-size: 11px;
}

.rate-chip {
  display: inline-flex;
  align-items: center;
  gap: 2px;
  color: var(--cpa-accent-orange);
  font-weight: 650;
}

.telemetry-strip {
  display: grid;
  grid-template-columns: repeat(4, minmax(0, 1fr));
  gap: 8px;
  padding: 8px 10px;
  border-radius: var(--cpa-radius-sm);
  background: var(--cpa-surface-muted);
  margin-bottom: 10px;
}

.tele-item {
  display: flex;
  flex-direction: column;
  gap: 2px;
  min-width: 0;
}

.tele-label {
  color: var(--cpa-text-muted);
  font-size: 11px;
}

.tele-val {
  display: inline-flex;
  align-items: center;
  gap: 3px;
  color: var(--cpa-text-strong);
  font-size: 12px;
  font-weight: 650;
  font-variant-numeric: tabular-nums;
  white-space: nowrap;
  overflow: hidden;
  text-overflow: ellipsis;
}

.cred-reason {
  padding: 6px 10px;
  border-radius: var(--cpa-radius-sm);
  background: var(--cpa-primary-wash);
  color: var(--cpa-text-muted);
  font-size: 12px;
  margin-bottom: 10px;
  word-break: break-word;
}

.cred-card-footer {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  padding-top: 8px;
  border-top: 1px solid var(--cpa-border);
}

.cred-switch-wrap {
  display: inline-flex;
  align-items: center;
  gap: 8px;
  color: var(--cpa-text-muted);
  font-size: 12px;
}

.override-row {
  display: flex;
  align-items: center;
  justify-content: space-between;
  padding: 10px 12px;
  border: 1px solid var(--cpa-border);
  border-radius: var(--cpa-radius-sm);
  background: var(--cpa-surface-muted);
}

.override-field {
  display: flex;
  flex-direction: column;
  gap: 6px;
}

.algo-content {
  display: grid;
  gap: 10px;
  color: var(--cpa-text);
  line-height: 1.6;
}

.algo-content p {
  margin: 0;
}

@media (max-width: 1180px) {
  .inspection-metrics {
    grid-template-columns: repeat(2, minmax(0, 1fr));
  }

  .policy-grid {
    grid-template-columns: repeat(2, minmax(0, 1fr));
  }

  .policy-toggle {
    grid-column: span 2;
  }
}

@media (max-width: 640px) {
  .inspection-card-grid,
  .quota-meters {
    grid-template-columns: 1fr;
  }

  .telemetry-strip {
    grid-template-columns: repeat(2, minmax(0, 1fr));
  }

  .filter-search,
  .filter-select {
    width: 100%;
  }
}
</style>
