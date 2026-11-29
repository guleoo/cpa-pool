<script setup lang="ts">
import { computed, h, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { useRouter } from 'vue-router'
import {
  NAlert,
  NButton,
  NDataTable,
  NDatePicker,
  NDrawer,
  NDrawerContent,
  NEmpty,
  NForm,
  NFormItem,
  NInput,
  NInputNumber,
  NModal,
  NPopconfirm,
  NProgress,
  NRadioButton,
  NRadioGroup,
  NSelect,
  NSpace,
  NSwitch,
  NTag,
  useMessage,
  type DataTableColumns,
} from 'naive-ui'
import {
  CalendarRange,
  Check,
  CircleDollarSign,
  Clock,
  FileText,
  Hash,
  History,
  KeyRound,
  Layers3,
  Percent,
  PieChart,
  Plus,
  RefreshCw,
  Repeat,
  Router,
  Scale,
  Server,
  Tag,
  Timer,
  Trash2,
  TrendingUp,
  Users,
  Wallet,
} from 'lucide-vue-next'

import {
  createPlan,
  deletePlan,
  getPlanResources,
  getPlansState,
  recalculateAllPlans,
  recalculatePlan,
  syncPoolResources,
  updatePlan,
  type PlanAllocationMode,
  type PlanBudgetMode,
  type PlanCycleMode,
  type PlanLogItem,
  type PlanMemberInput,
  type PlanResourcesResponse,
  type PlanRow,
  type PlanSavePayload,
  type PlansStateResponse,
  type PoolResourceKind,
  type PoolResourceView,
} from '../api/plansApi'
import { useI18n } from '@/shared/i18n'
import { formatDateTime, formatInteger, formatUsd } from '@/shared/utils/format'

const router = useRouter()
const message = useMessage()
const { errorText, t } = useI18n()

const loading = ref(false)
const syncingPool = ref(false)
const recalculating = ref(false)
const savingPlan = ref(false)
const state = ref<PlansStateResponse | null>(null)
const resources = ref<PlanResourcesResponse | null>(null)

const editorVisible = ref(false)
const editingPlanId = ref<number | null>(null)
const logsDrawerVisible = ref(false)
const logActionFilter = ref<string>('all')

// Plan editor reactive form state (unified PoolResource)
const formPlanId = ref('')
const formName = ref('')
const formDescription = ref('')
const formEnabled = ref(true)
const formResourceKindFilter = ref<'all' | PoolResourceKind>('all')
const formResourceKey = ref<string | null>(null)
const formResourceSharePercent = ref<number>(98)
const formBudgetMode = ref<PlanBudgetMode>('window_forecast')
const formWindowKey = ref<string>('weekly')
const formBaselineUsd = ref<number>(100)
const formCycleMode = ref<PlanCycleMode>('follow_resource')
const formCycleDurationHours = ref<number>(168)
const formRangeTs = ref<[number, number] | null>(null)
const formAllocationMode = ref<PlanAllocationMode>('percent')
const formRecalcIntervalMinutes = ref<number>(5)
const formToleranceUsd = ref<number>(1)
const formSelectedUserIds = ref<number[]>([])
const formMemberShares = ref<Record<number, number>>({})
const formMemberFixed = ref<Record<number, number>>({})

let refreshTimer: ReturnType<typeof setInterval> | null = null

const plans = computed(() => state.value?.plans ?? [])
const logs = computed(() => state.value?.logs ?? [])
const routerSync = computed(() => state.value?.router_sync ?? null)
const allPoolResources = computed<PoolResourceView[]>(
  () => resources.value?.resources ?? state.value?.resources ?? [],
)

const logActionOptions = computed(() => [
  { label: t('全部动作', 'All actions'), value: 'all' },
  { label: t('创建计划', 'Plan Created'), value: 'plan_created' },
  { label: t('更新计划', 'Plan Updated'), value: 'plan_updated' },
  { label: t('删除计划', 'Plan Deleted'), value: 'plan_deleted' },
  { label: t('周期切换', 'Cycle Rollover'), value: 'cycle_rollover' },
  { label: t('周期重置', 'Cycle Reset'), value: 'cycle_reset' },
  { label: t('余额重算', 'Recalculated'), value: 'recalc' },
  { label: t('额度耗尽', 'Exhausted'), value: 'exhausted' },
])

const filteredLogs = computed(() => {
  if (logActionFilter.value === 'all') return logs.value
  return logs.value.filter((item) => item.action === logActionFilter.value)
})

function openRouterSettings() {
  void router.push({ path: '/admin/settings', query: { tab: 'router' } })
}

const summaryMetrics = computed(() => {
  const list = plans.value
  const activeCount = list.filter((p) => p.active_now).length
  const totalPool = list.filter((p) => p.enabled).reduce((s, p) => s + p.effective_pool_usd, 0)
  const totalUsed = list.filter((p) => p.enabled).reduce((s, p) => s + p.total_used_usd, 0)
  const sync = routerSync.value
  const resCount = allPoolResources.value.filter((r) => r.status !== 'missing').length
  return [
    {
      key: 'plans',
      label: t('生效计划', 'Active Plans'),
      value: `${formatInteger(activeCount)} / ${formatInteger(list.length)}`,
      footnote: t(`资源池已纳管 ${formatInteger(resCount)} 个凭证/供应商`, `${formatInteger(resCount)} credentials & providers in pool`),
      tone: 'teal',
      icon: PieChart,
      clickable: false,
    },
    {
      key: 'pool',
      label: t('当前周期总预算池', 'Active Cycle Pool'),
      value: formatUsd(totalPool),
      footnote: t('含多平台动态窗口推算与基线回退', 'Dynamic window forecast + fixed baseline'),
      tone: 'blue',
      icon: Layers3,
      clickable: false,
    },
    {
      key: 'used',
      label: t('当前周期已消费', 'Cycle Consumed'),
      value: formatUsd(totalUsed),
      footnote: t('按各计划当前周期实时累计', 'Tracked per plan cycle'),
      tone: 'green',
      icon: CircleDollarSign,
      clickable: false,
    },
    {
      key: 'router',
      label: t('路由插件密钥', 'Router Plugin Keys'),
      value: sync ? `${formatInteger(sync.eligible_key_count)} / ${formatInteger(sync.active_key_count)}` : '-',
      footnote: sync
        ? t(`规则 v${sync.rules_version} · 点击前往系统设置`, `Rules v${sync.rules_version} · Open in Settings`)
        : t('加载中', 'Loading'),
      tone: 'purple',
      icon: Router,
      clickable: true,
    },
  ]
})

const selectedResource = computed<PoolResourceView | null>(
  () => allPoolResources.value.find((r) => r.resource_key === formResourceKey.value) ?? null,
)

const resourceSelectOptions = computed(() =>
  allPoolResources.value
    .filter((r) => formResourceKindFilter.value === 'all' || r.kind === formResourceKindFilter.value)
    .map((r) => {
      const kindBadge = r.kind === 'credential' ? t('凭证', 'Cred') : t('供应商', 'Provider')
      const winSummary =
        r.windows.length > 0
          ? r.windows.map((w) => `${w.window_key}:${Math.round(w.remaining_percent)}%`).join(' / ')
          : r.capabilities.window_quota
            ? t('待同步窗口', 'No window obs')
            : t('固定预算', 'Fixed')
      const shareHint =
        r.kind === 'credential'
          ? t(`可用占比 ${r.available_share_percent}%`, `Avail ${r.available_share_percent}%`)
          : t('AI 供应商', 'Provider')
      const statusSuffix = r.status === 'missing' ? ` [${t('已移除', 'Missing')}]` : r.status === 'disabled' ? ` [${t('已禁用', 'Disabled')}]` : ''
      return {
        label: `[${kindBadge} · ${r.provider}] ${r.display_name || r.resource_key} (${winSummary} · ${shareHint})${statusSuffix}`,
        value: r.resource_key,
      }
    }),
)

const availableWindowOptions = computed(() => {
  const res = selectedResource.value
  const keys = new Set<string>()
  if (res) {
    for (const w of res.capabilities.supported_windows ?? []) {
      keys.add(w)
    }
    for (const w of res.windows ?? []) {
      keys.add(w.window_key)
    }
    if (res.capabilities.window_quota) {
      keys.add('monthly')
    }
  }
  if (keys.size === 0) {
    keys.add('5h')
    keys.add('weekly')
    keys.add('monthly')
  }
  const order = ['5h', 'daily', 'weekly', 'monthly']
  return Array.from(keys)
    .sort((a, b) => {
      const ia = order.indexOf(a)
      const ib = order.indexOf(b)
      return (ia === -1 ? 99 : ia) - (ib === -1 ? 99 : ib)
    })
    .map((k) => ({
      value: k,
      label: windowLabel(k),
    }))
})

const canUseWindowForecast = computed(() => Boolean(selectedResource.value?.capabilities.window_quota))
const canUseFollowResource = computed(
  () =>
    Boolean(selectedResource.value?.capabilities.follow_cycle) &&
    formBudgetMode.value === 'window_forecast' &&
    formWindowKey.value !== 'none' &&
    formWindowKey.value !== 'monthly',
)

const userSelectOptions = computed(() =>
  (resources.value?.users ?? []).map((u) => ({
    label: `${u.nickname || u.username} (@${u.username})${u.disabled ? ' [已禁用]' : ''}`,
    value: u.user_id,
  })),
)

const userOptionMap = computed(() => {
  const m = new Map<number, { username: string; nickname: string }>()
  for (const u of resources.value?.users ?? []) {
    m.set(u.user_id, { username: u.username, nickname: u.nickname })
  }
  return m
})

const baselineLabel = computed(() => {
  if (formBudgetMode.value === 'fixed') {
    return t('固定总预算 (USD)', 'Fixed Total Budget (USD)')
  }
  if (formWindowKey.value === '5h') return t('5小时额度基线 ($ / 5h)', '5-Hour Baseline ($ / 5h)')
  if (formWindowKey.value === 'daily') return t('日额度基线 ($ / 日)', 'Daily Baseline ($ / day)')
  if (formWindowKey.value === 'weekly') return t('周额度基线 ($ / 周)', 'Weekly Baseline ($ / week)')
  if (formWindowKey.value === 'monthly') return t('月额度基线 ($ / 月)', 'Monthly Baseline ($ / month)')
  return t(`窗口「${formWindowKey.value}」基线 (USD)`, `Window "${formWindowKey.value}" Baseline (USD)`)
})

const fixedCycleLabel = computed(() => {
  if (formBudgetMode.value === 'window_forecast') {
    if (formWindowKey.value === '5h') return t('固定循环周期（每 5 小时）', 'Fixed Cycle (5h)')
    if (formWindowKey.value === 'daily') return t('固定循环周期（每 24 小时）', 'Fixed Cycle (24h)')
    if (formWindowKey.value === 'weekly') return t('固定循环周期（每 7 天）', 'Fixed Cycle (7d)')
    if (formWindowKey.value === 'monthly') return t('固定循环周期（每月）', 'Fixed Cycle (Monthly)')
  }
  return t('固定循环周期', 'Fixed Cycle')
})

const previewPoolUsd = computed(() => {
  const share = Math.min(100, Math.max(0, Number(formResourceSharePercent.value || 100)))
  if (formBudgetMode.value === 'fixed') {
    const base = Math.max(0, Number(formBaselineUsd.value || 0))
    return Number((base * (share / 100)).toFixed(2))
  }
  const res = selectedResource.value
  let winTotal = 0
  if (res) {
    const byKey = new Map(res.windows.map((w) => [w.window_key, w]))
    if (formWindowKey.value === 'monthly') {
      const m = byKey.get('monthly')
      const w = byKey.get('weekly')
      const d = byKey.get('daily')
      if (m && m.forecast_total_usd > 0) winTotal = m.forecast_total_usd
      else if (w && w.forecast_total_usd > 0) winTotal = Number(((w.forecast_total_usd * 30) / 7).toFixed(2))
      else if (d && d.forecast_total_usd > 0) winTotal = Number((d.forecast_total_usd * 30).toFixed(2))
    } else {
      const w = byKey.get(formWindowKey.value)
      if (w && w.forecast_total_usd > 0) winTotal = w.forecast_total_usd
    }
  }
  if (winTotal <= 0) {
    winTotal = Math.max(0, Number(formBaselineUsd.value || 0))
  }
  return Number((winTotal * (share / 100)).toFixed(2))
})

const totalDraftSharePercent = computed(() =>
  Number(
    formSelectedUserIds.value
      .reduce((sum, uid) => sum + Number(formMemberShares.value[uid] ?? 0), 0)
      .toFixed(2),
  ),
)

const totalDraftFixedUsd = computed(() =>
  Number(
    formSelectedUserIds.value
      .reduce((sum, uid) => sum + Number(formMemberFixed.value[uid] ?? 0), 0)
      .toFixed(2),
  ),
)

watch(selectedResource, (res) => {
  if (!res) return
  if (!res.capabilities.window_quota) {
    formBudgetMode.value = 'fixed'
    formWindowKey.value = 'none'
    if (formCycleMode.value === 'follow_resource') {
      formCycleMode.value = 'fixed_cycle'
    }
    if (res.kind === 'provider') {
      formResourceSharePercent.value = 100
    }
  } else {
    const opts = availableWindowOptions.value.map((o) => o.value)
    if (!opts.includes(formWindowKey.value) && opts.length > 0) {
      formWindowKey.value = opts.includes('weekly') ? 'weekly' : (opts[0] ?? 'weekly')
    }
  }
})

watch([formBudgetMode, formWindowKey], ([mode, wk]) => {
  if (mode === 'fixed') {
    if (formCycleMode.value === 'follow_resource') {
      formCycleMode.value = 'fixed_cycle'
    }
    return
  }
  if (wk === 'monthly' && formCycleMode.value === 'follow_resource') {
    formCycleMode.value = 'fixed_cycle'
  }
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

function cycleModeLabel(plan: PlanRow): string {
  if (plan.cycle_mode === 'one_time') return t('单次时间段', 'One-time')
  if (plan.cycle_mode === 'follow_resource') return t('跟随资源周期', 'Follow Resource')
  if (plan.budget_mode === 'window_forecast') {
    if (plan.window_key === '5h') return t('固定 5h 循环', 'Fixed 5h')
    if (plan.window_key === 'daily') return t('固定 24h 循环', 'Fixed 24h')
    if (plan.window_key === 'weekly') return t('固定 7天 循环', 'Fixed 7d')
    if (plan.window_key === 'monthly') return t('固定月循环', 'Fixed Monthly')
  }
  const hrs = Math.round(plan.cycle_duration_seconds / 3600)
  if (hrs % 24 === 0 && hrs >= 24) {
    return t(`每 ${hrs / 24} 天循环`, `Every ${hrs / 24}d`)
  }
  return t(`每 ${hrs} 小时循环`, `Every ${hrs}h`)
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

async function loadState(silent = false) {
  if (!silent) loading.value = true
  try {
    state.value = await getPlansState()
  } catch (err) {
    if (!silent) message.error(errorText(err, '加载计划状态失败', 'Failed to load plans'))
  } finally {
    if (!silent) loading.value = false
  }
}

async function handleSyncPool() {
  syncingPool.value = true
  try {
    const res = await syncPoolResources()
    if (state.value) state.value.resources = res.resources
    if (resources.value) resources.value.resources = res.resources
    message.success(
      t(
        `资源池已同步：${res.credential_count} 个凭证，${res.provider_count} 个供应商`,
        `Pool synced: ${res.credential_count} credentials, ${res.provider_count} providers`,
      ),
    )
  } catch (err) {
    message.error(errorText(err, '同步资源池失败', 'Failed to sync pool resources'))
  } finally {
    syncingPool.value = false
  }
}

async function ensureResourcesLoaded() {
  try {
    resources.value = await getPlanResources()
  } catch (err) {
    message.error(errorText(err, '加载资源列表失败', 'Failed to load plan resources'))
  }
}

async function openCreateModal() {
  editingPlanId.value = null
  await ensureResourcesLoaded()
  formPlanId.value = ''
  formName.value = ''
  formDescription.value = ''
  formEnabled.value = true
  formResourceKindFilter.value = 'all'
  const firstRes = resources.value?.resources[0] ?? null
  formResourceKey.value = firstRes?.resource_key ?? null
  formResourceSharePercent.value = firstRes?.kind === 'provider' ? 100 : 98
  formBudgetMode.value = firstRes?.capabilities.window_quota ? 'window_forecast' : 'fixed'
  formWindowKey.value = firstRes?.capabilities.window_quota
    ? (firstRes.capabilities.supported_windows?.includes('weekly')
        ? 'weekly'
        : firstRes.capabilities.supported_windows?.[0] ?? 'weekly')
    : 'none'
  formBaselineUsd.value = firstRes?.capabilities.window_quota ? 100 : 50
  formCycleMode.value = firstRes?.capabilities.follow_cycle ? 'follow_resource' : 'fixed_cycle'
  formCycleDurationHours.value = 168
  const now = Date.now()
  formRangeTs.value = [now, now + 7 * 24 * 3600 * 1000]
  formAllocationMode.value = 'percent'
  formRecalcIntervalMinutes.value = 5
  formToleranceUsd.value = 1
  formSelectedUserIds.value = []
  formMemberShares.value = {}
  formMemberFixed.value = {}
  editorVisible.value = true
}

async function openEditModal(plan: PlanRow) {
  editingPlanId.value = plan.id
  await ensureResourcesLoaded()
  formPlanId.value = plan.plan_id
  formName.value = plan.name
  formDescription.value = plan.description
  formEnabled.value = plan.enabled
  formResourceKindFilter.value = 'all'
  formResourceKey.value = plan.resource_key || null
  formResourceSharePercent.value = plan.resource_share_percent || 100
  formBudgetMode.value = plan.budget_mode
  formWindowKey.value = plan.window_key || 'none'
  formBaselineUsd.value = plan.baseline_usd ?? 0
  formCycleMode.value = plan.cycle_mode
  formCycleDurationHours.value = Math.max(1, Math.round((plan.cycle_duration_seconds || 604800) / 3600))
  if (plan.starts_at && plan.ends_at) {
    formRangeTs.value = [Date.parse(plan.starts_at), Date.parse(plan.ends_at)]
  } else {
    const now = Date.now()
    formRangeTs.value = [now, now + 7 * 24 * 3600 * 1000]
  }
  formAllocationMode.value = plan.allocation_mode
  formRecalcIntervalMinutes.value = plan.recalc_interval_minutes || 5
  formToleranceUsd.value = plan.tolerance_usd ?? 1
  formSelectedUserIds.value = plan.members.map((m) => m.user_id)
  const shares: Record<number, number> = {}
  const fixed: Record<number, number> = {}
  for (const m of plan.members) {
    shares[m.user_id] = m.share_percent
    fixed[m.user_id] = m.fixed_balance_usd
  }
  formMemberShares.value = shares
  formMemberFixed.value = fixed
  editorVisible.value = true
}

function splitMembersEqually() {
  const ids = formSelectedUserIds.value
  if (ids.length === 0) return
  const each = Math.floor(10000 / ids.length) / 100
  const next: Record<number, number> = { ...formMemberShares.value }
  let remainder = Number((100 - each * ids.length).toFixed(2))
  ids.forEach((uid, idx) => {
    next[uid] = idx === 0 ? Number((each + remainder).toFixed(2)) : each
    remainder = 0
  })
  formMemberShares.value = next
}

function handleSelectedUsersChange(ids: number[]) {
  formSelectedUserIds.value = ids
  for (const uid of ids) {
    if (formMemberShares.value[uid] === undefined) {
      formMemberShares.value[uid] = 0
    }
    if (formMemberFixed.value[uid] === undefined) {
      formMemberFixed.value[uid] = 10
    }
  }
}

const PLAN_ID_PATTERN = /^[A-Za-z0-9][A-Za-z0-9_-]*$/

async function handleSavePlan() {
  const planId = formPlanId.value.trim()
  if (!editingPlanId.value) {
    if (!planId || planId.length > 80 || !PLAN_ID_PATTERN.test(planId)) {
      message.error(
        t(
          '计划 ID 不能为空，只能包含数字、字母、下划线和短横线，且必须以数字或字母开头（最多 80 位）',
          'Plan ID is required, must start with a letter or digit, and use only letters, digits, underscores, or hyphens (max 80 chars)',
        ),
      )
      return
    }
  }
  const name = formName.value.trim()
  if (!name) {
    message.error(t('请输入计划名称', 'Plan name is required'))
    return
  }
  if (!formResourceKey.value) {
    message.error(t('请选择要绑定的资源', 'Please select a pool resource'))
    return
  }
  let startsAt: string | null = null
  let endsAt: string | null = null
  if (formCycleMode.value === 'one_time') {
    if (!formRangeTs.value || formRangeTs.value[1] <= formRangeTs.value[0]) {
      message.error(t('请选择有效的起止时间', 'Please select a valid start and end time'))
      return
    }
    startsAt = new Date(formRangeTs.value[0]).toISOString()
    endsAt = new Date(formRangeTs.value[1]).toISOString()
  }

  const members: PlanMemberInput[] = formSelectedUserIds.value.map((uid) => ({
    user_id: uid,
    share_percent: formAllocationMode.value === 'percent' ? Number(formMemberShares.value[uid] ?? 0) : 0,
    fixed_balance_usd: formAllocationMode.value === 'fixed' ? Number(formMemberFixed.value[uid] ?? 0) : 0,
  }))

  const payload: PlanSavePayload = {
    plan_id: planId,
    name,
    description: formDescription.value.trim(),
    enabled: formEnabled.value,
    resource_key: formResourceKey.value,
    resource_share_percent: Number(formResourceSharePercent.value ?? 100),
    budget_mode: formBudgetMode.value,
    window_key: formBudgetMode.value === 'window_forecast' ? formWindowKey.value : 'none',
    baseline_usd: Number(formBaselineUsd.value ?? 0),
    cycle_mode: formCycleMode.value,
    cycle_duration_seconds:
      formBudgetMode.value === 'fixed' && formCycleMode.value === 'fixed_cycle'
        ? Math.round(Number(formCycleDurationHours.value || 168) * 3600)
        : 0,
    starts_at: startsAt,
    ends_at: endsAt,
    allocation_mode: formAllocationMode.value,
    recalc_interval_minutes: Number(formRecalcIntervalMinutes.value || 5),
    tolerance_usd: Number(formToleranceUsd.value ?? 1),
    members,
  }

  savingPlan.value = true
  try {
    if (editingPlanId.value !== null) {
      await updatePlan(editingPlanId.value, payload)
      message.success(t('计划已更新', 'Plan updated'))
    } else {
      await createPlan(payload)
      message.success(t('计划已创建', 'Plan created'))
    }
    editorVisible.value = false
    await loadState()
  } catch (err) {
    message.error(errorText(err, '保存计划失败', 'Failed to save plan'))
  } finally {
    savingPlan.value = false
  }
}

async function handleDeletePlan(plan: PlanRow) {
  try {
    await deletePlan(plan.id)
    message.success(t('计划已删除', 'Plan deleted'))
    await loadState()
  } catch (err) {
    message.error(errorText(err, '删除计划失败', 'Failed to delete plan'))
  }
}

async function handleRecalculateAll() {
  recalculating.value = true
  try {
    state.value = await recalculateAllPlans()
    message.success(t('已完成所有计划重算', 'All plans recalculated'))
  } catch (err) {
    message.error(errorText(err, '重算计划失败', 'Failed to recalculate plans'))
  } finally {
    recalculating.value = false
  }
}

async function handleRecalculateSingle(plan: PlanRow) {
  try {
    await recalculatePlan(plan.id)
    message.success(t(`计划「${plan.name}」已重算`, `Plan "${plan.name}" recalculated`))
    await loadState(true)
  } catch (err) {
    message.error(errorText(err, '重算计划失败', 'Failed to recalculate plan'))
  }
}

function planLogActionLabel(action: string): string {
  switch (action) {
    case 'plan_created':
      return t('创建计划', 'Plan Created')
    case 'plan_updated':
      return t('更新计划', 'Plan Updated')
    case 'plan_deleted':
      return t('删除计划', 'Plan Deleted')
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

const logColumns = computed<DataTableColumns<PlanLogItem>>(() => [
  {
    title: t('时间', 'Time'),
    key: 'created_at',
    width: 165,
    render: (r) => formatDateTime(r.created_at),
  },
  {
    title: t('计划', 'Plan'),
    key: 'plan_name',
    width: 150,
    render: (r) => r.plan_name || `#${r.plan_id}`,
  },
  {
    title: t('用户', 'User'),
    key: 'username',
    width: 110,
    render: (r) => r.username || '-',
  },
  {
    title: t('动作', 'Action'),
    key: 'action',
    width: 110,
    render: (r) => {
      const typeMap: Record<string, 'success' | 'warning' | 'error' | 'info' | 'default'> = {
        plan_created: 'success',
        plan_updated: 'info',
        plan_deleted: 'error',
        cycle_rollover: 'info',
        cycle_reset: 'success',
        recalc: 'default',
        exhausted: 'warning',
      }
      return h(NTag, { size: 'small', bordered: false, type: typeMap[r.action] ?? 'default' }, { default: () => planLogActionLabel(r.action) })
    },
  },
  {
    title: t('余额变化', 'Balance Delta'),
    key: 'delta',
    width: 170,
    render: (r) =>
      r.new_balance_usd !== null
        ? `${formatUsd(r.previous_balance_usd ?? 0)} → ${formatUsd(r.new_balance_usd)}`
        : '-',
  },
  {
    title: t('计划预算池', 'Plan Pool'),
    key: 'plan_pool_usd',
    width: 105,
    render: (r) => (r.plan_pool_usd > 0 ? formatUsd(r.plan_pool_usd) : '-'),
  },
  {
    title: t('说明', 'Reason'),
    key: 'reason',
    ellipsis: { tooltip: true },
  },
])

onMounted(async () => {
  await loadState()
  refreshTimer = setInterval(() => {
    if (!document.hidden) {
      void loadState(true)
    }
  }, 15_000)
})

onBeforeUnmount(() => {
  if (refreshTimer) {
    clearInterval(refreshTimer)
    refreshTimer = null
  }
})
</script>

<template>
  <section class="page plans-page">
    <div class="page-header">
      <div>
        <h1 class="page-title">{{ t('计划管理', 'Plan Management') }}</h1>
        <p class="page-subtitle">
          {{ t('按凭证或 AI 供应商编排周期计划，用户密钥自动聚合所属计划额度', 'Bind pool resources to cycle plans; user keys automatically inherit assigned plans') }}
        </p>
      </div>
      <NSpace>
        <NButton secondary :loading="syncingPool" @click="handleSyncPool">
          {{ t('同步资源池', 'Sync Pool') }}
        </NButton>
        <NButton secondary @click="logsDrawerVisible = true">
          <template #icon><History :size="15" /></template>
          {{ t('变更日志', 'Activity Logs') }}
          <span v-if="logs.length > 0" class="count-pill">{{ logs.length }}</span>
        </NButton>
        <NButton secondary :loading="recalculating" @click="handleRecalculateAll">
          {{ t('重算全部', 'Recalculate All') }}
        </NButton>
        <NButton secondary :loading="loading" @click="loadState()">
          <template #icon><RefreshCw :size="15" /></template>
          {{ t('刷新', 'Refresh') }}
        </NButton>
        <NButton type="primary" @click="openCreateModal">
          <template #icon><Plus :size="15" /></template>
          {{ t('新建计划', 'New Plan') }}
        </NButton>
      </NSpace>
    </div>

    <div class="metric-grid plan-metrics">
      <div
        v-for="metric in summaryMetrics"
        :key="metric.key"
        class="metric-card"
        :class="[`is-${metric.tone}`, { 'metric-card-link': metric.clickable }]"
        :role="metric.clickable ? 'button' : undefined"
        :tabindex="metric.clickable ? 0 : undefined"
        @click="metric.clickable ? openRouterSettings() : undefined"
        @keyup.enter="metric.clickable ? openRouterSettings() : undefined"
      >
        <div class="metric-icon" aria-hidden="true">
          <component :is="metric.icon" :size="20" :stroke-width="2.2" />
        </div>
        <div class="metric-label">{{ metric.label }}</div>
        <div class="metric-value">{{ metric.value }}</div>
        <div class="metric-footnote">{{ metric.footnote }}</div>
      </div>
    </div>

    <NEmpty v-if="!loading && plans.length === 0" class="plans-empty" :description="t('暂无计划，点击右上角「新建计划」开始配置', 'No plans yet. Click New Plan to create one.')">
      <template #extra>
        <NButton type="primary" @click="openCreateModal">{{ t('新建计划', 'New Plan') }}</NButton>
      </template>
    </NEmpty>

    <div v-else class="plan-cards-grid">
      <article v-for="plan in plans" :key="plan.id" class="panel plan-card" :class="{ 'is-disabled': !plan.enabled }">
        <div class="plan-card-header">
          <div class="plan-card-title-group">
            <h2 class="plan-card-title">{{ plan.name }}</h2>
            <NSpace :size="6" class="plan-tags">
              <NTag v-if="plan.plan_id" size="small" :bordered="false" style="font-family: var(--font-mono, monospace)">
                {{ plan.plan_id }}
              </NTag>
              <NTag size="small" :bordered="false" :type="plan.active_now ? 'success' : plan.enabled ? 'warning' : 'default'">
                {{ plan.active_now ? t('生效中', 'Active') : plan.enabled ? t('非周期内', 'Outside Cycle') : t('已停用', 'Disabled') }}
              </NTag>
              <NTag size="small" :bordered="false" :type="plan.resource_kind === 'credential' ? 'info' : 'primary'">
                {{
                  plan.resource_kind === 'credential'
                    ? `${plan.resource_provider} · ${plan.resource_label} (${plan.resource_share_percent}%)`
                    : `${t('供应商', 'Provider')} · ${plan.resource_label}`
                }}
              </NTag>
              <NTag v-if="plan.resource_status === 'missing'" size="small" :bordered="false" type="error">
                {{ t('资源已离线', 'Resource Missing') }}
              </NTag>
              <NTag size="small" :bordered="false">
                {{ plan.allocation_mode === 'percent' ? t('占比模式', 'Percent Mode') : t('固定余额模式', 'Fixed Mode') }}
              </NTag>
            </NSpace>
          </div>
          <NSpace :size="6">
            <NButton size="small" secondary @click="handleRecalculateSingle(plan)">{{ t('重算', 'Recalc') }}</NButton>
            <NButton size="small" secondary @click="openEditModal(plan)">{{ t('编辑', 'Edit') }}</NButton>
            <NPopconfirm @positive-click="handleDeletePlan(plan)">
              <template #trigger>
                <NButton size="small" quaternary type="error">
                  <template #icon><Trash2 :size="14" /></template>
                </NButton>
              </template>
              {{ t(`确认删除计划「${plan.name}」？`, `Delete plan "${plan.name}"?`) }}
            </NPopconfirm>
          </NSpace>
        </div>

        <p v-if="plan.description" class="plan-card-desc">{{ plan.description }}</p>

        <div class="plan-meta-strip">
          <div class="plan-meta-item">
            <span class="meta-k">{{ t('窗口与周期', 'Window & Cycle') }}</span>
            <strong>{{ windowLabel(plan.window_key) }} · {{ cycleModeLabel(plan) }}</strong>
            <small v-if="plan.current_cycle_start_at && plan.current_cycle_end_at">
              {{ formatDateTime(plan.current_cycle_start_at) }} ~ {{ formatDateTime(plan.current_cycle_end_at) }}
            </small>
          </div>
          <div class="plan-meta-item">
            <span class="meta-k">{{ t('计划当前周期预算池', 'Cycle Pool') }}</span>
            <strong>{{ formatUsd(plan.effective_pool_usd) }}</strong>
            <small>
              {{ poolBasisLabel(plan.pool_basis) }}
              <template v-if="plan.budget_mode === 'window_forecast'">
                · {{ t(`基线 ${formatUsd(plan.baseline_usd)}`, `Baseline ${formatUsd(plan.baseline_usd)}`) }}
              </template>
            </small>
          </div>
          <div class="plan-meta-item">
            <span class="meta-k">{{ t('成员已用 / 已分配', 'Used / Allocated') }}</span>
            <strong>{{ formatUsd(plan.total_used_usd) }} / {{ formatUsd(plan.total_allocated_usd) }}</strong>
            <small>
              {{ t(`剩余 ${formatUsd(plan.total_remaining_usd)}`, `Remaining ${formatUsd(plan.total_remaining_usd)}`) }}
              <template v-if="plan.allocation_mode === 'percent'">
                · {{ t(`已分占比 ${plan.total_assigned_percent}%`, `Assigned ${plan.total_assigned_percent}%`) }}
              </template>
            </small>
          </div>
        </div>

        <div class="plan-members-box">
          <div v-if="plan.members.length === 0" class="plan-members-empty">
            {{ t('暂未分配成员', 'No members assigned') }}
          </div>
          <div v-for="m in plan.members" :key="m.id" class="plan-member-row">
            <div class="member-ident">
              <strong>{{ m.nickname || m.username }}</strong>
              <span class="member-sub">@{{ m.username }}</span>
              <NTag v-if="plan.allocation_mode === 'percent'" size="tiny" :bordered="false" type="info">{{ m.share_percent }}%</NTag>
              <NTag size="tiny" :bordered="false" :type="m.exhausted ? 'error' : 'success'">
                {{ m.exhausted ? t('已耗尽', 'Exhausted') : t('可用', 'Active') }}
              </NTag>
            </div>
            <div class="member-progress">
              <NProgress
                type="line"
                :percentage="Math.min(100, Math.round(m.consumed_percent))"
                :status="m.exhausted ? 'error' : m.consumed_percent >= 80 ? 'warning' : 'success'"
                :show-indicator="false"
                :height="6"
              />
            </div>
            <div class="member-amounts">
              <span>{{ t('余', 'Rem') }} <strong>{{ formatUsd(m.remaining_usd) }}</strong></span>
              <span class="member-sub">{{ formatUsd(m.used_usd) }} / {{ formatUsd(m.allocated_usd) }}</span>
            </div>
          </div>
        </div>
      </article>
    </div>

    <!-- Plan Activity & Cycle Logs Drawer (bounded width) -->
    <NDrawer
      v-model:show="logsDrawerVisible"
      placement="right"
      width="min(920px, calc(100vw - 24px))"
    >
      <NDrawerContent :title="t('计划变更与周期日志', 'Plan Activity & Cycle Logs')" closable>
        <div class="logs-drawer-toolbar">
          <NSelect
            v-model:value="logActionFilter"
            size="small"
            :options="logActionOptions"
            style="width: 170px"
          />
          <NSpace align="center" :size="10">
            <span class="logs-count-note">
              {{ t(`共 ${formatInteger(filteredLogs.length)} 条记录`, `${formatInteger(filteredLogs.length)} records`) }}
            </span>
            <NButton size="small" secondary :loading="loading" @click="loadState()">
              <template #icon><RefreshCw :size="14" /></template>
              {{ t('刷新', 'Refresh') }}
            </NButton>
          </NSpace>
        </div>
        <NDataTable
          size="small"
          :columns="logColumns"
          :data="filteredLogs"
          :bordered="false"
          :pagination="{ pageSize: 15 }"
          :scroll-x="820"
        />
      </NDrawerContent>
    </NDrawer>

    <!-- Create / Edit Plan Modal -->
    <NModal
      v-model:show="editorVisible"
      preset="card"
      :mask-closable="false"
      :title="editingPlanId ? t('编辑计划', 'Edit Plan') : t('新建计划', 'New Plan')"
      :style="{ width: 'min(780px, calc(100vw - 32px))' }"
    >
      <NForm label-placement="top" size="small">
        <div class="editor-grid-2">
          <NFormItem
            :label="t('计划 ID', 'Plan ID')"
            :required="!editingPlanId"
          >
            <NInput
              v-model:value="formPlanId"
              :disabled="Boolean(editingPlanId)"
              :maxlength="80"
              :placeholder="t('如 codex_weekly-1（数字/字母开头，仅含数字字母_-）', 'e.g. codex_weekly-1 (starts with letter/digit, only A-Z a-z 0-9 _ -)')"
            >
              <template #prefix>
                <Hash :size="14" class="field-icon" />
              </template>
            </NInput>
          </NFormItem>
          <NFormItem :label="t('计划名称', 'Plan Name')" required>
            <NInput v-model:value="formName" :placeholder="t('例如：Codex 主力周计划 / Claude Pro 池', 'e.g. Codex Weekly / Claude Pro Pool')">
              <template #prefix>
                <Tag :size="14" class="field-icon" />
              </template>
            </NInput>
          </NFormItem>
        </div>

        <div class="editor-grid-2">
          <NFormItem :label="t('备注说明', 'Description')">
            <NInput v-model:value="formDescription" :placeholder="t('可选说明', 'Optional notes')">
              <template #prefix>
                <FileText :size="14" class="field-icon" />
              </template>
            </NInput>
          </NFormItem>
          <NFormItem :label="t('启用状态', 'Enabled')">
            <NSwitch v-model:value="formEnabled" />
          </NFormItem>
        </div>

        <NFormItem :label="t('绑定资源池对象（凭证或 AI 供应商）', 'Bind Pool Resource (Credential or Provider)')" required>
          <div style="width: 100%; display: flex; flex-direction: column; gap: 8px">
            <NSpace justify="space-between" align="center">
              <NRadioGroup v-model:value="formResourceKindFilter" size="small">
                <NRadioButton value="all">
                  <span class="radio-opt"><Layers3 :size="13" />{{ t('全部资源', 'All') }}</span>
                </NRadioButton>
                <NRadioButton value="credential">
                  <span class="radio-opt"><KeyRound :size="13" />{{ t('凭证', 'Credentials') }}</span>
                </NRadioButton>
                <NRadioButton value="provider">
                  <span class="radio-opt"><Server :size="13" />{{ t('AI 供应商', 'Providers') }}</span>
                </NRadioButton>
              </NRadioGroup>
              <NButton size="tiny" secondary :loading="syncingPool" @click="handleSyncPool">
                <template #icon><RefreshCw :size="13" /></template>
                {{ t('从 CPA 同步', 'Sync from CPA') }}
              </NButton>
            </NSpace>
            <NSelect
              v-model:value="formResourceKey"
              filterable
              :options="resourceSelectOptions"
              :placeholder="t('选择资源池中的单个凭证或 AI 供应商', 'Select one credential or AI provider')"
            />
          </div>
        </NFormItem>

        <div class="editor-grid-2">
          <NFormItem :label="t('预算计算模式', 'Budget Mode')" required>
            <NRadioGroup v-model:value="formBudgetMode">
              <NRadioButton value="window_forecast" :disabled="!canUseWindowForecast">
                <span class="radio-opt"><TrendingUp :size="13" />{{ t('动态窗口推算', 'Window Forecast') }}</span>
              </NRadioButton>
              <NRadioButton value="fixed">
                <span class="radio-opt"><Wallet :size="13" />{{ t('固定总额', 'Fixed Budget') }}</span>
              </NRadioButton>
            </NRadioGroup>
          </NFormItem>
          <NFormItem :label="t('计划持有资源占比 (%)', 'Resource Share (%)')" required>
            <NInputNumber
              v-model:value="formResourceSharePercent"
              :min="1"
              :max="100"
              :precision="2"
              :disabled="selectedResource?.kind === 'provider'"
              style="width: 100%"
            >
              <template #prefix>
                <PieChart :size="14" class="field-icon" />
              </template>
              <template #suffix>%</template>
            </NInputNumber>
          </NFormItem>
        </div>

        <div class="editor-grid-2">
          <NFormItem v-if="formBudgetMode === 'window_forecast'" :label="t('绑定窗口（1 凭证可挂多窗口）', 'Bound Window')" required>
            <NSelect
              v-model:value="formWindowKey"
              :options="availableWindowOptions"
              :placeholder="t('选择额度窗口', 'Select quota window')"
            />
          </NFormItem>
          <NFormItem :label="baselineLabel" required>
            <NInputNumber
              v-model:value="formBaselineUsd"
              :min="formBudgetMode === 'window_forecast' ? 0.01 : 0"
              :precision="2"
              style="width: 100%"
            >
              <template #prefix>
                <CircleDollarSign :size="14" class="field-icon" />
              </template>
            </NInputNumber>
          </NFormItem>
        </div>

        <NFormItem :label="t('计划周期模式', 'Cycle Mode')" required>
          <NRadioGroup v-model:value="formCycleMode">
            <NRadioButton value="follow_resource" :disabled="!canUseFollowResource">
              <span class="radio-opt"><RefreshCw :size="13" />{{ t('跟随资源官方周期', 'Follow Resource Window') }}</span>
            </NRadioButton>
            <NRadioButton value="fixed_cycle">
              <span class="radio-opt"><Repeat :size="13" />{{ fixedCycleLabel }}</span>
            </NRadioButton>
            <NRadioButton value="one_time">
              <span class="radio-opt"><CalendarRange :size="13" />{{ t('单次时间段', 'One-time Range') }}</span>
            </NRadioButton>
          </NRadioGroup>
        </NFormItem>

        <NFormItem
          v-if="formBudgetMode === 'fixed' && formCycleMode === 'fixed_cycle'"
          :label="t('固定循环时长（小时）', 'Fixed Cycle Duration (Hours)')"
        >
          <NSpace align="center">
            <NInputNumber v-model:value="formCycleDurationHours" :min="1" :max="8760" style="width: 150px">
              <template #prefix>
                <Clock :size="14" class="field-icon" />
              </template>
            </NInputNumber>
            <NButton size="tiny" secondary @click="formCycleDurationHours = 5">5h</NButton>
            <NButton size="tiny" secondary @click="formCycleDurationHours = 24">24h</NButton>
            <NButton size="tiny" secondary @click="formCycleDurationHours = 168">7天</NButton>
            <NButton size="tiny" secondary @click="formCycleDurationHours = 720">30天</NButton>
          </NSpace>
        </NFormItem>

        <NFormItem v-if="formCycleMode === 'one_time'" :label="t('生效起止时间', 'Active Time Range')" required>
          <NDatePicker v-model:value="formRangeTs" type="datetimerange" style="width: 100%" />
        </NFormItem>

        <div class="editor-grid-3">
          <NFormItem :label="t('成员分配模式（二选一）', 'Member Allocation Mode')" required>
            <NRadioGroup v-model:value="formAllocationMode">
              <NRadioButton value="percent">
                <span class="radio-opt"><Percent :size="13" />{{ t('占比模式', 'Percent') }}</span>
              </NRadioButton>
              <NRadioButton value="fixed">
                <span class="radio-opt"><CircleDollarSign :size="13" />{{ t('固定余额', 'Fixed') }}</span>
              </NRadioButton>
            </NRadioGroup>
          </NFormItem>
          <NFormItem :label="t('重算周期 (分钟)', 'Recalc Interval (min)')">
            <NInputNumber v-model:value="formRecalcIntervalMinutes" :min="1" :max="1440" style="width: 100%">
              <template #prefix>
                <Timer :size="14" class="field-icon" />
              </template>
            </NInputNumber>
          </NFormItem>
          <NFormItem :label="t('动态余额容差 (USD)', 'Tolerance (USD)')">
            <NInputNumber v-model:value="formToleranceUsd" :min="0" :precision="2" :disabled="formAllocationMode !== 'percent'" style="width: 100%">
              <template #prefix>
                <Scale :size="14" class="field-icon" />
              </template>
            </NInputNumber>
          </NFormItem>
        </div>

        <NAlert type="info" :bordered="false" class="pool-preview-alert">
          {{
            t(
              `当前预览计划预算池：${formatUsd(previewPoolUsd)} · ${
                formAllocationMode === 'percent'
                  ? `已分配占比 ${totalDraftSharePercent}%`
                  : `成员固定余额合计 ${formatUsd(totalDraftFixedUsd)}`
              }`,
              `Preview Plan Pool: ${formatUsd(previewPoolUsd)} · ${
                formAllocationMode === 'percent'
                  ? `Assigned Share ${totalDraftSharePercent}%`
                  : `Sum of Fixed Member Balances ${formatUsd(totalDraftFixedUsd)}`
              }`,
            )
          }}
        </NAlert>

        <NFormItem>
          <template #label>
            <span class="form-label-icon"><Users :size="14" />{{ t('选择参与用户', 'Plan Members') }}</span>
          </template>
          <div style="width: 100%">
            <NSpace style="margin-bottom: 8px" justify="space-between" align="center">
              <NSelect
                :value="formSelectedUserIds"
                multiple
                filterable
                :options="userSelectOptions"
                :placeholder="t('选择一个或多个用户加入本计划', 'Select users for this plan')"
                style="min-width: 420px; flex: 1"
                @update:value="handleSelectedUsersChange"
              />
              <NButton v-if="formAllocationMode === 'percent' && formSelectedUserIds.length > 0" size="small" secondary @click="splitMembersEqually">
                <template #icon><Scale :size="13" /></template>
                {{ t('一键等分', 'Split Equally') }}
              </NButton>
            </NSpace>

            <div v-if="formSelectedUserIds.length > 0" class="member-draft-list">
              <div v-for="uid in formSelectedUserIds" :key="uid" class="member-draft-row">
                <div class="member-draft-name">
                  <strong>{{ userOptionMap.get(uid)?.nickname || userOptionMap.get(uid)?.username || `#${uid}` }}</strong>
                  <span>@{{ userOptionMap.get(uid)?.username }}</span>
                </div>
                <template v-if="formAllocationMode === 'percent'">
                  <NInputNumber
                    :value="formMemberShares[uid] ?? 0"
                    size="small"
                    :min="0"
                    :max="100"
                    :precision="2"
                    style="width: 130px"
                    @update:value="(val) => { formMemberShares[uid] = val ?? 0 }"
                  >
                    <template #suffix>%</template>
                  </NInputNumber>
                  <span class="member-draft-preview">
                    ≈ {{ formatUsd(previewPoolUsd * ((formMemberShares[uid] ?? 0) / 100)) }}
                  </span>
                </template>
                <template v-else>
                  <NInputNumber
                    :value="formMemberFixed[uid] ?? 0"
                    size="small"
                    :min="0"
                    :precision="2"
                    style="width: 150px"
                    @update:value="(val) => { formMemberFixed[uid] = val ?? 0 }"
                  >
                    <template #prefix>$</template>
                  </NInputNumber>
                </template>
              </div>
            </div>
          </div>
        </NFormItem>

        <NAlert
          v-if="formAllocationMode === 'fixed' && previewPoolUsd > 0 && totalDraftFixedUsd > previewPoolUsd"
          type="warning"
          :bordered="false"
          style="margin-bottom: 12px"
        >
          {{
            t(
              `提示：成员固定余额合计 (${formatUsd(totalDraftFixedUsd)}) 已超过当前计划预算池 (${formatUsd(previewPoolUsd)})，仍可保存（超售模式），请确认是否符合预期。`,
              `Notice: Sum of fixed member balances (${formatUsd(totalDraftFixedUsd)}) exceeds the plan pool (${formatUsd(previewPoolUsd)}). Saving is still allowed for oversubscription.`,
            )
          }}
        </NAlert>

        <div class="modal-footer-actions">
          <NButton secondary @click="editorVisible = false">{{ t('取消', 'Cancel') }}</NButton>
          <NButton type="primary" :loading="savingPlan" @click="handleSavePlan">
            <template #icon><Check :size="14" /></template>
            {{ editingPlanId ? t('保存计划', 'Save Plan') : t('创建计划', 'Create Plan') }}
          </NButton>
        </div>
      </NForm>
    </NModal>
  </section>
</template>

<style scoped>
.plan-metrics {
  grid-template-columns: repeat(4, minmax(0, 1fr));
}

.metric-card-link {
  cursor: pointer;
  transition: border-color 160ms ease, transform 160ms ease, box-shadow 160ms ease;
}

.metric-card-link:hover {
  border-color: color-mix(in srgb, var(--cpa-accent-purple) 45%, var(--cpa-border));
  box-shadow: var(--cpa-shadow-soft);
  transform: translateY(-1px);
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

.logs-drawer-toolbar {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
  margin-bottom: 14px;
  flex-wrap: wrap;
}

.logs-count-note {
  color: var(--cpa-text-muted);
  font-size: 12.5px;
}

.plans-empty {
  padding: 56px 16px;
}

.plan-cards-grid {
  display: grid;
  grid-template-columns: repeat(auto-fill, minmax(460px, 1fr));
  gap: 16px;
}

.plan-card {
  padding: 16px 18px;
  display: flex;
  flex-direction: column;
  gap: 12px;
}

.plan-card.is-disabled {
  opacity: 0.72;
}

.plan-card-header {
  display: flex;
  justify-content: space-between;
  align-items: flex-start;
  gap: 12px;
}

.plan-card-title {
  margin: 0 0 6px;
  font-size: 16px;
  font-weight: 600;
}

.plan-card-desc {
  margin: 0;
  font-size: 12.5px;
  color: var(--text-muted);
}

.plan-meta-strip {
  display: grid;
  grid-template-columns: repeat(3, minmax(0, 1fr));
  gap: 10px;
  padding: 10px 12px;
  border-radius: 10px;
  background: var(--surface-subtle, rgba(148, 163, 184, 0.08));
}

.plan-meta-item {
  display: flex;
  flex-direction: column;
  gap: 2px;
  min-width: 0;
}

.plan-meta-item .meta-k {
  font-size: 11.5px;
  color: var(--text-muted);
}

.plan-meta-item strong {
  font-size: 13.5px;
}

.plan-meta-item small {
  font-size: 11px;
  color: var(--text-muted);
}

.plan-members-box {
  display: flex;
  flex-direction: column;
  gap: 8px;
}

.plan-members-empty {
  font-size: 12.5px;
  color: var(--text-muted);
  padding: 8px 0;
}

.plan-member-row {
  display: grid;
  grid-template-columns: minmax(140px, 1.3fr) minmax(80px, 1fr) minmax(130px, 1fr);
  align-items: center;
  gap: 10px;
  padding: 6px 10px;
  border-radius: 8px;
  border: 1px solid var(--border-subtle, rgba(148, 163, 184, 0.16));
}

.member-ident {
  display: flex;
  align-items: center;
  gap: 6px;
  flex-wrap: wrap;
  font-size: 13px;
}

.member-sub {
  font-size: 11.5px;
  color: var(--text-muted);
}

.member-amounts {
  display: flex;
  flex-direction: column;
  align-items: flex-end;
  font-size: 12.5px;
}

.editor-grid-2 {
  display: grid;
  grid-template-columns: repeat(2, minmax(0, 1fr));
  gap: 12px;
}

.editor-grid-3 {
  display: grid;
  grid-template-columns: 1.4fr 1fr 1fr;
  gap: 12px;
}

.field-icon {
  color: var(--cpa-text-muted, var(--text-muted));
  opacity: 0.85;
  flex-shrink: 0;
}

.radio-opt,
.form-label-icon {
  display: inline-flex;
  align-items: center;
  gap: 5px;
}

.pool-preview-alert {
  margin-bottom: 12px;
}

.member-draft-list {
  display: flex;
  flex-direction: column;
  gap: 8px;
  max-height: 240px;
  overflow-y: auto;
  padding: 8px;
  border-radius: 8px;
  border: 1px solid var(--border-subtle, rgba(148, 163, 184, 0.2));
}

.member-draft-row {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
}

.member-draft-name {
  display: flex;
  align-items: baseline;
  gap: 6px;
  flex: 1;
}

.member-draft-name span {
  font-size: 12px;
  color: var(--text-muted);
}

.member-draft-preview {
  min-width: 90px;
  text-align: right;
  font-size: 12.5px;
  color: var(--text-muted);
}

.modal-footer-actions {
  display: flex;
  justify-content: flex-end;
  gap: 8px;
  margin-top: 8px;
}

@media (max-width: 960px) {
  .plan-metrics {
    grid-template-columns: repeat(2, minmax(0, 1fr));
  }
  .plan-cards-grid {
    grid-template-columns: 1fr;
  }
  .plan-meta-strip,
  .editor-grid-2,
  .editor-grid-3 {
    grid-template-columns: 1fr;
  }
}
</style>
