<script setup lang="ts">
import { computed, h, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { useRouter } from 'vue-router'
import {
  NCheckbox,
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
  NRadioButton,
  NRadioGroup,
  NSelect,
  NSpace,
  NSwitch,
  NTabPane,
  NTabs,
  NTag,
  NTooltip,
  useDialog,
  type SelectOption,
  useMessage,
  type DataTableColumns,
} from 'naive-ui'
import {
  CalendarRange,
  Check,
  Cpu,
  ListOrdered,
  CircleDollarSign,
  Clock,
  FileText,
  Hash,
  History,
  Layers3,
  Percent,
  PieChart,
  Plus,
  RefreshCw,
  Repeat,
  Router,
  Scale,
  Tag,
  Timer,
  TrendingUp,
  Users,
  Wallet,
  X,
} from 'lucide-vue-next'

import {
  createPlan,
  deletePlan,
  getPlanResources,
  getPlansState,
  getResourceModels,
  recalculateAllPlans,
  recalculatePlan,
  resetPlan,
  setPlanEnabled,
  syncPoolResources,
  updatePlan,
  type PlanAllocationMode,
  type PlanBudgetMode,
  type PlanCycleMode,
  type PlanLogItem,
  type PlanMemberRow,
  type PlanMemberInput,
  type PlanResourcesResponse,
  type PlanRow,
  type PlanSavePayload,
  type PlansStateResponse,
  type PoolResourceKind,
  type PoolResourceView,
  type ResourceModelsResponse,
} from '../api/plansApi'
import ProviderIcon from '@/shared/components/ProviderIcon.vue'
import { planCycleLabel } from '../model/planCycleLabel'
import { useI18n } from '@/shared/i18n'
import { formatDateTime, formatInteger, formatUsd } from '@/shared/utils/format'

const router = useRouter()
const message = useMessage()
const dialog = useDialog()
const memberTooltipTrigger = window.matchMedia('(hover: hover)').matches ? 'hover' : 'click'
const { errorText, t } = useI18n()

const loading = ref(false)
const syncingPool = ref(false)
const recalculating = ref(false)
const savingPlan = ref(false)
const state = ref<PlansStateResponse | null>(null)
const resources = ref<PlanResourcesResponse | null>(null)

const editorVisible = ref(false)
const previewPlanId = ref<number | null>(null)
const resetVisible = ref(false)
const planAction = ref<'recalculate' | 'reset' | 'delete' | null>(null)
const togglingPlanIds = ref(new Set<number>())
const memberPickerVisible = ref(false)
const memberSearch = ref('')
const memberPickerIds = ref<number[]>([])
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
const cycleUnits = { days: 86400, hours: 3600, minutes: 60, seconds: 1 } as const
const formCycleDuration = ref<number | null>(7)
const formCycleUnit = ref<keyof typeof cycleUnits>('days')
const formUsesCalendarMonth = ref(false)
const formFixedStartsAt = ref<number | null>(null)
const formFixedEndsAt = ref<number | null>(null)
const formRangeTs = ref<[number, number] | null>(null)
const formAllocationMode = ref<PlanAllocationMode>('percent')
const formRecalcIntervalMinutes = ref<number>(5)
const formToleranceUsd = ref<number>(1)
const formSelectedUserIds = ref<number[]>([])
const formMemberShares = ref<Record<number, number>>({})
const formMemberFixed = ref<Record<number, number>>({})
type EditorTab = 'basic' | 'resource' | 'members' | 'models'
const editorTab = ref<EditorTab>('basic')
const formPriority = ref<number>(0)
const formModelScope = ref<'all' | 'limited'>('all')
const formAllowedModels = ref<string[]>([])
const resourceModelIds = ref<string[]>([])
const resourceModelsLoading = ref(false)
const resourceModelsSource = ref<ResourceModelsResponse['source']>('')
let resourceModelsToken = 0

let refreshTimer: ReturnType<typeof setInterval> | null = null

const plans = computed(() => state.value?.plans ?? [])
const previewPlan = computed(() => plans.value.find(plan => plan.id === previewPlanId.value) ?? null)
const previewMemberSearch = ref('')
watch(previewPlanId, () => { previewMemberSearch.value = '' })
const previewMembers = computed(() => {
  const members = previewPlan.value?.members ?? []
  const q = previewMemberSearch.value.trim().toLowerCase()
  if (!q) return members
  return members.filter(m => m.username.toLowerCase().includes(q) || (m.nickname ?? '').toLowerCase().includes(q))
})
const canRestartCycle = computed(() => {
  const mode = previewPlan.value?.cycle_mode
  return mode === 'fixed_cycle' || mode === 'one_time'
})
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
  { label: t('余额重置', 'Balance reset'), value: 'plan_reset' },
  { label: t('重新建立周期', 'Cycle restarted'), value: 'plan_cycle_restarted' },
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

// Models the bound resource can serve, listed in the model picker.
async function loadResourceModels(res: PoolResourceView | null) {
  const token = ++resourceModelsToken
  resourceModelIds.value = []
  resourceModelsSource.value = ''
  if (!res) return
  resourceModelsLoading.value = true
  try {
    const response = await getResourceModels(res.resource_key)
    if (token !== resourceModelsToken) return
    resourceModelIds.value = response.models
    resourceModelsSource.value = response.source
  } catch {
    // The picker still accepts typed model names.
  } finally {
    if (token === resourceModelsToken) resourceModelsLoading.value = false
  }
}

watch(
  () => [editorVisible.value, selectedResource.value?.resource_key] as const,
  ([visible]) => {
    if (visible) void loadResourceModels(selectedResource.value)
  },
)

const modelPickerVisible = ref(false)
const modelPickerIds = ref<string[]>([])
const modelSearch = ref('')

// Resource models plus anything already chosen (custom names and wildcards).
const modelChoices = computed(() => {
  const all = [...new Set([...resourceModelIds.value, ...modelPickerIds.value])]
  const query = modelSearch.value.trim().toLowerCase()
  return query ? all.filter(id => id.toLowerCase().includes(query)) : all
})

const modelSourceText = computed(() => {
  switch (resourceModelsSource.value) {
    case 'config': return t('来自供应商配置的模型', 'Models configured on the provider')
    case 'credential': return t('来自 CPA 中该凭证已注册的模型', 'Models CPA registered for this credential')
    case 'definitions': return t('来自 CPA 对该类型内置的模型', "CPA's built-in models for this provider type")
    default: return ''
  }
})

const canAddCustomModel = computed(() => {
  const name = modelSearch.value.trim().toLowerCase()
  return name !== '' && ![...modelPickerIds.value, ...resourceModelIds.value].some(id => id.toLowerCase() === name)
})

function openModelPicker() {
  modelSearch.value = ''
  modelPickerIds.value = [...formAllowedModels.value]
  modelPickerVisible.value = true
}

function toggleModelChoice(id: string, checked: boolean) {
  modelPickerIds.value = checked
    ? [...modelPickerIds.value, id]
    : modelPickerIds.value.filter(m => m !== id)
}

function addCustomModel() {
  const name = modelSearch.value.trim()
  if (!name) return
  if (!modelPickerIds.value.includes(name)) modelPickerIds.value = [...modelPickerIds.value, name]
  modelSearch.value = ''
}

function selectAllVisibleModels(checked: boolean) {
  const visible = new Set(modelChoices.value)
  modelPickerIds.value = checked
    ? [...new Set([...modelPickerIds.value, ...visible])]
    : modelPickerIds.value.filter(id => !visible.has(id))
}

function applyModelPicker() {
  formAllowedModels.value = [...modelPickerIds.value]
  modelPickerVisible.value = false
}

function removeAllowedModel(id: string) {
  formAllowedModels.value = formAllowedModels.value.filter(m => m !== id)
}

function planModelsText(plan: PlanRow): string {
  const models = plan.allowed_models ?? []
  if (!models.length) return t('全部模型', 'All models')
  return models.length <= 2 ? models.join(', ') : t(`${models.slice(0, 2).join(', ')} 等 ${models.length} 个`, `${models.slice(0, 2).join(', ')} +${models.length - 2}`)
}

const cycleUnitOptions = computed(() => [
  { value: 'days', label: t('天', 'Days') },
  { value: 'hours', label: t('小时', 'Hours') },
  { value: 'minutes', label: t('分钟', 'Minutes') },
  { value: 'seconds', label: t('秒', 'Seconds') },
])

function setCycleDuration(amount: number | null, unit: keyof typeof cycleUnits) {
  formCycleDuration.value = amount
  formCycleUnit.value = unit
}

const resourceKinds = computed(() => [
  { value: 'all', label: t('全部资源', 'All resources') },
  { value: 'credential', label: t('凭证', 'Credentials') },
  { value: 'provider', label: t('AI 供应商', 'AI providers') },
])

const resourceSelectOptions = computed(() =>
  allPoolResources.value
    .filter(resource => formResourceKindFilter.value === 'all' || resource.kind === formResourceKindFilter.value)
    .map(resource => ({
      value: resource.resource_key,
      label: resource.display_name || resource.resource_key,
      provider: resource.provider,
      forecast: resource.window_budget_usd?.[formWindowKey.value],
      hasQuota: resource.capabilities.window_quota,
      status: resource.status,
    })),
)

function renderResourceLabel(option: SelectOption) {
  const status = option.status === 'missing' ? t('已移除', 'Missing')
    : option.status === 'disabled' ? t('已禁用', 'Disabled') : ''
  return h('span', { class: 'resource-option' }, [
    h(ProviderIcon, { provider: String(option.provider), size: 16 }),
    h('span', { class: 'resource-option-name', title: String(option.label) }, String(option.label)),
    option.hasQuota
      ? h('small', { title: windowLabel(formWindowKey.value) }, typeof option.forecast === 'number' ? formatUsd(option.forecast) : '—')
      : null,
    status ? h('small', status) : null,
  ])
}

function selectResourceKind(kind: 'all' | PoolResourceKind) {
  formResourceKindFilter.value = kind
  if (kind !== 'all' && selectedResource.value?.kind !== kind) formResourceKey.value = null
}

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

const memberChoices = computed(() => {
  const query = memberSearch.value.trim().toLowerCase()
  return (resources.value?.users ?? []).filter(user =>
    [user.nickname, user.username, String(user.user_id)].some(value => value.toLowerCase().includes(query)),
  )
})

function openMemberPicker() {
  memberSearch.value = ''
  memberPickerIds.value = [...formSelectedUserIds.value]
  memberPickerVisible.value = true
}

function toggleMemberChoice(userId: number, checked: boolean) {
  memberPickerIds.value = checked
    ? [...memberPickerIds.value, userId]
    : memberPickerIds.value.filter(id => id !== userId)
}

function applyMemberPicker() {
  handleSelectedUsersChange(memberPickerIds.value)
  memberPickerVisible.value = false
}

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

const previewPoolUsd = computed(() => {
  const baseline = Math.max(0, Number(formBaselineUsd.value ?? 0))
  const forecast = selectedResource.value && formBudgetMode.value === 'window_forecast'
    ? selectedResource.value.window_budget_usd?.[formWindowKey.value]
    : null
  const share = Math.min(100, Math.max(0, Number(formResourceSharePercent.value ?? 100)))
  return Number((((forecast ?? baseline) * share) / 100).toFixed(2))
})

// Share of a credential held by enabled plans other than excludeId. Plans may
// hold more than 100% in total; the editor only warns about it.
function credentialShareOfOthers(resourceKey: string, excludeId: number | null): number {
  return plans.value
    .filter((p) => p.enabled && p.resource_kind === 'credential' && p.resource_key === resourceKey && p.id !== excludeId)
    .reduce((sum, p) => sum + (p.resource_share_percent || 0), 0)
}

const draftCredentialShare = computed(() => {
  const res = selectedResource.value
  if (!res || res.kind !== 'credential' || !formEnabled.value) return null
  const others = credentialShareOfOthers(res.resource_key, editingPlanId.value)
  return {
    others: Number(others.toFixed(2)),
    total: Number((others + Number(formResourceSharePercent.value ?? 0)).toFixed(2)),
  }
})

const credentialOverAllocated = computed(() => (draftCredentialShare.value?.total ?? 0) > 100.0001)

const resourceShareFeedback = computed(() => {
  const share = draftCredentialShare.value
  if (!share || !credentialOverAllocated.value) return {}
  return {
    validationStatus: 'warning' as const,
    feedback: t(
      `已启用计划合计占用该凭证 ${share.total}%（其他计划 ${share.others}%），超过 100%`,
      `Enabled plans hold ${share.total}% of this credential (others ${share.others}%), over 100%`,
    ),
  }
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

function planUsagePercent(plan: PlanRow) {
  return plan.total_allocated_usd > 0 ? Math.min(100, plan.total_used_usd / plan.total_allocated_usd * 100) : 0
}

function percentText(percent: number): string {
  if (percent > 0 && percent < 1) return '<1%'
  return `${percent.toFixed(0)}%`
}

type Health = 'ok' | 'warn' | 'danger' | 'muted'

function usageHealth(percent: number): Health {
  if (percent >= 90) return 'danger'
  if (percent >= 70) return 'warn'
  return 'ok'
}

function planHealth(plan: PlanRow): Health {
  if (!plan.enabled || !plan.active_now) return 'muted'
  return usageHealth(planUsagePercent(plan))
}

function memberHealth(member: PlanMemberRow): Health {
  return member.exhausted ? 'danger' : usageHealth(member.consumed_percent)
}

function planStatus(plan: PlanRow): { label: string; tone: 'success' | 'warning' | 'muted' } {
  if (!plan.enabled) return { label: t('已停用', 'Disabled'), tone: 'muted' }
  if (!plan.active_now) return { label: t('非周期内', 'Outside cycle'), tone: 'warning' }
  return { label: t('生效中', 'Active'), tone: 'success' }
}

function memberInitial(member: PlanMemberRow): string {
  const name = (member.nickname || member.username || '?').trim()
  return Array.from(name)[0]?.toUpperCase() ?? '?'
}

const nowTs = ref(Date.now())

function cycleRemainingText(plan: PlanRow): string {
  if (!plan.current_cycle_end_at) return ''
  const ms = Date.parse(plan.current_cycle_end_at) - nowTs.value
  if (!Number.isFinite(ms) || ms <= 0) return ''
  const minutes = Math.floor(ms / 60_000)
  const days = Math.floor(minutes / 1440)
  const hours = Math.floor((minutes % 1440) / 60)
  if (days > 0) return t(`${days} 天 ${hours} 小时`, `${days}d ${hours}h`)
  if (hours > 0) return t(`${hours} 小时 ${minutes % 60} 分`, `${hours}h ${minutes % 60}m`)
  return t(`${Math.max(1, minutes)} 分钟`, `${Math.max(1, minutes)}m`)
}

function cycleElapsedPercent(plan: PlanRow): number {
  if (!plan.current_cycle_start_at || !plan.current_cycle_end_at) return 0
  const start = Date.parse(plan.current_cycle_start_at)
  const end = Date.parse(plan.current_cycle_end_at)
  if (!(end > start)) return 0
  return Math.min(100, Math.max(0, (nowTs.value - start) / (end - start) * 100))
}

function openEditFromPreview(plan: PlanRow) {
  previewPlanId.value = null
  void openEditModal(plan)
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
    case 'warmup':
      return t('窗口推算预热中', 'Forecast warming up')
    default:
      if (basis.startsWith('capped:')) {
        const by = windowLabel(basis.slice('capped:'.length))
        return t(`受${by}剩余额度限制`, `Capped by ${by} remaining`)
      }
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
  setCycleDuration(7, 'days')
  formUsesCalendarMonth.value = false
  formFixedStartsAt.value = null
  formFixedEndsAt.value = null
  const now = Date.now()
  formRangeTs.value = [now, now + 7 * 24 * 3600 * 1000]
  formAllocationMode.value = 'percent'
  formRecalcIntervalMinutes.value = 5
  formToleranceUsd.value = 1
  formSelectedUserIds.value = []
  formMemberShares.value = {}
  formMemberFixed.value = {}
  formPriority.value = 0
  formModelScope.value = 'all'
  formAllowedModels.value = []
  editorTab.value = 'basic'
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
  const seconds = plan.cycle_duration_seconds
  const unit = (Object.keys(cycleUnits) as Array<keyof typeof cycleUnits>).find(key => seconds % cycleUnits[key] === 0) ?? 'seconds'
  setCycleDuration(seconds ? seconds / cycleUnits[unit] : null, unit)
  formUsesCalendarMonth.value = plan.cycle_mode === 'fixed_cycle' && plan.window_key === 'monthly' && seconds === 0
  formFixedStartsAt.value = plan.starts_at ? Date.parse(plan.starts_at) : null
  formFixedEndsAt.value = plan.ends_at ? Date.parse(plan.ends_at) : null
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
  formPriority.value = plan.priority ?? 0
  formAllowedModels.value = [...(plan.allowed_models ?? [])]
  formModelScope.value = formAllowedModels.value.length ? 'limited' : 'all'
  editorTab.value = 'basic'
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

async function handleSavePlan(confirmedOversubscription = false) {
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
    editorTab.value = 'basic'
    message.error(t('请输入计划名称', 'Plan name is required'))
    return
  }
  if (!formResourceKey.value) {
    editorTab.value = 'resource'
    message.error(t('请选择要绑定的资源', 'Please select a pool resource'))
    return
  }
  const allowedModels = formModelScope.value === 'limited' ? formAllowedModels.value.map(m => m.trim()).filter(Boolean) : []
  if (formModelScope.value === 'limited' && allowedModels.length === 0) {
    editorTab.value = 'models'
    message.error(t('请至少选择一个可用模型，或改为允许全部模型', 'Select at least one model, or allow all models'))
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

  let cycleDurationSeconds = 0
  if (formCycleMode.value === 'fixed_cycle') {
    const amount = formCycleDuration.value
    const keepsCalendarMonth = amount === null && formUsesCalendarMonth.value &&
      formBudgetMode.value === 'window_forecast' && formWindowKey.value === 'monthly'
    cycleDurationSeconds = (amount ?? 0) * cycleUnits[formCycleUnit.value]
    if (!keepsCalendarMonth && cycleDurationSeconds < 300) {
      message.error(t('固定周期不能短于 5 分钟', 'The fixed cycle must be at least 5 minutes'))
      return
    }
    startsAt = formFixedStartsAt.value === null ? null : new Date(formFixedStartsAt.value).toISOString()
    endsAt = formFixedEndsAt.value === null ? null : new Date(formFixedEndsAt.value).toISOString()
    if (startsAt && endsAt && endsAt <= startsAt) {
      message.error(t('结束时间必须晚于开始时间', 'End time must follow the start time'))
      return
    }
  }
  if (formAllocationMode.value === 'percent' && totalDraftSharePercent.value > 100) {
    editorTab.value = 'members'
    message.error(t('成员占比合计不能超过 100%', 'Combined member shares cannot exceed 100%'))
    return
  }
  if (!confirmedOversubscription) {
    const warnings: { title: string; text: string }[] = []
    const credentialShare = draftCredentialShare.value
    if (credentialShare && credentialOverAllocated.value) {
      warnings.push({
        title: t('凭证资源占比超过 100%', 'Credential share exceeds 100%'),
        text: t(
          `其他已启用计划已占用该凭证 ${credentialShare.others}%，加上本计划共 ${credentialShare.total}%。各计划的预算合计会超过凭证实际额度，凭证额度可能先于计划余额耗尽。`,
          `Other enabled plans already hold ${credentialShare.others}% of this credential, ${credentialShare.total}% with this plan. The plans' combined budget exceeds the credential's real quota, so the credential may run out before the plans do.`,
        ),
      })
    }
    if (formAllocationMode.value === 'fixed' && totalDraftFixedUsd.value > previewPoolUsd.value) {
      warnings.push({
        title: t('成员余额超过计划预算', 'Member balances exceed the plan budget'),
        text: t(
          `成员固定余额合计 ${formatUsd(totalDraftFixedUsd.value)}，计划预算为 ${formatUsd(previewPoolUsd.value)}。`,
          `Member balances total ${formatUsd(totalDraftFixedUsd.value)}. The plan budget is ${formatUsd(previewPoolUsd.value)}.`,
        ),
      })
    }
    if (warnings.length > 0) {
      dialog.warning({
        title: warnings.length === 1 ? warnings[0]!.title : t('超额分配', 'Over-allocation'),
        content: () =>
          h('div', [
            ...warnings.map((w) =>
              h('p', { style: 'margin: 0 0 8px' }, warnings.length === 1 ? w.text : `${w.title}：${w.text}`),
            ),
            h('p', { style: 'margin: 0' }, t('确定继续？', 'Continue?')),
          ]),
        negativeText: t('返回修改', 'Back to editing'),
        positiveText: editingPlanId.value === null ? t('创建计划', 'Create plan') : t('保存计划', 'Save plan'),
        onPositiveClick: () => handleSavePlan(true),
      })
      return
    }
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
    cycle_duration_seconds: cycleDurationSeconds,
    starts_at: startsAt,
    ends_at: endsAt,
    allocation_mode: formAllocationMode.value,
    recalc_interval_minutes: Number(formRecalcIntervalMinutes.value || 5),
    tolerance_usd: Number(formToleranceUsd.value ?? 1),
    priority: Math.round(Number(formPriority.value ?? 0)),
    allowed_models: allowedModels,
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
  planAction.value = 'delete'
  try {
    await deletePlan(plan.id)
    previewPlanId.value = null
    message.success(t('计划已删除', 'Plan deleted'))
    await loadState()
  } catch (err) {
    message.error(errorText(err, '删除计划失败', 'Failed to delete plan'))
  } finally {
    planAction.value = null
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
  planAction.value = 'recalculate'
  try {
    await recalculatePlan(plan.id)
    message.success(t(`计划「${plan.name}」已重算`, `Plan "${plan.name}" recalculated`))
    await loadState(true)
  } catch (err) {
    message.error(errorText(err, '重算计划失败', 'Failed to recalculate plan'))
  } finally {
    planAction.value = null
  }
}

async function handleResetPlan(restartCycle: boolean) {
  const plan = previewPlan.value
  if (!plan || planAction.value) return
  planAction.value = 'reset'
  try {
    await resetPlan(plan.id, restartCycle)
    resetVisible.value = false
    message.success(restartCycle ? t('余额已恢复，周期已重新建立', 'Balances restored and cycle restarted') : t('余额已恢复', 'Balances restored'))
    await loadState(true)
  } catch (err) {
    message.error(errorText(err, '重置计划失败', 'Failed to reset plan'))
  } finally {
    planAction.value = null
  }
}

async function togglePlan(plan: PlanRow, enabled: boolean) {
  togglingPlanIds.value.add(plan.id)
  try {
    const shareAfter = plan.resource_kind === 'credential'
      ? credentialShareOfOthers(plan.resource_key, plan.id) + (plan.resource_share_percent || 0)
      : 0
    await setPlanEnabled(plan.id, enabled)
    if (enabled && shareAfter > 100.0001) {
      message.warning(
        t(
          `已启用。该凭证被已启用计划合计占用 ${Number(shareAfter.toFixed(2))}%，超过 100%`,
          `Enabled. Enabled plans now hold ${Number(shareAfter.toFixed(2))}% of this credential, over 100%`,
        ),
        { duration: 6000 },
      )
    }
    await loadState(true)
  } catch (err) {
    message.error(errorText(err, '更改计划状态失败', 'Failed to change plan status'))
  } finally {
    togglingPlanIds.value.delete(plan.id)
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
    case 'plan_reset':
      return t('余额重置', 'Balance reset')
    case 'plan_cycle_restarted':
      return t('重新建立周期', 'Cycle restarted')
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
    nowTs.value = Date.now()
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
      <article
        v-for="plan in plans"
        :key="plan.id"
        class="panel plan-card"
        :class="[`tone-${planHealth(plan)}`, { 'is-disabled': !plan.enabled }]"
        @click="previewPlanId = plan.id"
      >
        <header class="plan-card-header">
          <span class="plan-card-avatar" aria-hidden="true">
            <ProviderIcon :provider="plan.resource_provider" :size="20" />
          </span>
          <div class="plan-card-title-group">
            <h2 class="plan-card-title">
              <button type="button" class="plan-preview-trigger" :title="plan.name" @click.stop="previewPlanId = plan.id">{{ plan.name }}</button>
            </h2>
            <div class="plan-card-meta">
              <span class="single-line" :title="plan.resource_label">{{ plan.resource_label }}</span>
              <span class="meta-dot" aria-hidden="true" />
              <span class="plan-card-cycle single-line" :title="planCycleLabel(plan, t)">{{ planCycleLabel(plan, t) }}</span>
            </div>
          </div>
          <div class="plan-card-controls" @click.stop>
            <span v-if="plan.resource_status === 'missing'" class="status-pill is-danger">{{ t('资源已移除', 'Resource missing') }}</span>
            <span v-else class="status-pill" :class="`is-${planStatus(plan).tone}`">{{ planStatus(plan).label }}</span>
            <NSwitch
              size="small"
              :value="plan.enabled"
              :loading="togglingPlanIds.has(plan.id)"
              :aria-label="t(`启用 ${plan.name}`, `Enable ${plan.name}`)"
              @update:value="enabled => togglePlan(plan, enabled)"
            />
          </div>
        </header>

        <section class="plan-card-hero">
          <div class="hero-figure">
            <span class="hero-label">{{ t('成员剩余额度', 'Member balance') }}</span>
            <div class="hero-value">
              <strong>{{ formatUsd(plan.total_remaining_usd) }}</strong>
              <span>/ {{ formatUsd(plan.total_allocated_usd) }}</span>
            </div>
          </div>
          <div class="hero-percent" :title="t('已消费占比', 'Consumed')">
            <strong>{{ percentText(planUsagePercent(plan)) }}</strong>
            <span>{{ t('已消费', 'used') }}</span>
          </div>
          <div class="usage-track" role="progressbar" :aria-valuenow="Math.round(planUsagePercent(plan))" aria-valuemin="0" aria-valuemax="100">
            <span :style="{ width: `${planUsagePercent(plan)}%` }" />
          </div>
        </section>

        <dl class="plan-card-stats">
          <div>
            <dt>{{ t('预算池', 'Budget') }}</dt>
            <dd :title="poolBasisLabel(plan.pool_basis)">{{ formatUsd(plan.effective_pool_usd) }}</dd>
          </div>
          <div>
            <dt>{{ t('已消费', 'Consumed') }}</dt>
            <dd>{{ formatUsd(plan.total_used_usd) }}</dd>
          </div>
          <div>
            <dt>{{ cycleRemainingText(plan) ? t('周期剩余', 'Cycle left') : t('成员', 'Members') }}</dt>
            <dd>{{ cycleRemainingText(plan) || formatInteger(plan.members.length) }}</dd>
          </div>
        </dl>

        <div class="plan-members-box" :aria-label="t('参与用户', 'Plan members')">
          <div class="plan-members-head">
            <span><Users :size="13" />{{ t(`成员 ${plan.members.length}`, `${plan.members.length} members`) }}</span>
            <span>{{ t('剩余 / 分配', 'Left / Allocated') }}</span>
          </div>
          <div v-if="!plan.members.length" class="plan-members-empty">{{ t('暂未分配成员', 'No members assigned') }}</div>
          <div class="plan-members-scroll">
            <div v-for="member in plan.members" :key="member.id" class="plan-member-row" :class="{ 'is-exhausted': member.exhausted }">
              <span class="member-avatar" aria-hidden="true">{{ memberInitial(member) }}</span>
              <NTooltip :trigger="memberTooltipTrigger">
                <template #trigger>
                  <button type="button" class="member-name single-line" :aria-label="`${member.nickname || member.username} · ${t('用户 ID', 'User ID')} ${member.user_id}`" @click.stop>{{ member.nickname || member.username }}</button>
                </template>
                @{{ member.username }} · {{ t(`用户 ID ${member.user_id}`, `User ID ${member.user_id}`) }}
              </NTooltip>
              <div class="usage-track is-thin" :class="`is-${memberHealth(member)}`">
                <span :style="{ width: `${Math.min(100, member.consumed_percent)}%` }" />
              </div>
              <span class="member-amounts" :title="t('剩余 / 已分配', 'Remaining / Allocated')">
                <strong>{{ formatUsd(member.remaining_usd) }}</strong> / {{ formatUsd(member.allocated_usd) }}
              </span>
            </div>
          </div>
        </div>
      </article>
    </div>

    <NModal
      :show="previewPlan !== null"
      :mask-closable="!planAction"
      :close-on-esc="!planAction"
      @update:show="show => { if (!show) previewPlanId = null }"
    >
      <div v-if="previewPlan" class="plan-preview" :class="`tone-${planHealth(previewPlan)}`" role="dialog" :aria-label="previewPlan.name">
        <header class="plan-preview-header">
          <span class="plan-card-avatar is-large" aria-hidden="true">
            <ProviderIcon :provider="previewPlan.resource_provider" :size="24" />
          </span>
          <div class="plan-preview-heading">
            <div class="plan-preview-title-row">
              <h2>{{ previewPlan.name }}</h2>
              <span class="status-pill" :class="`is-${planStatus(previewPlan).tone}`">{{ planStatus(previewPlan).label }}</span>
              <span v-if="previewPlan.resource_status === 'missing'" class="status-pill is-danger">{{ t('资源已移除', 'Resource missing') }}</span>
            </div>
            <div class="plan-card-meta">
              <code>{{ previewPlan.plan_id }}</code>
              <span class="meta-dot" aria-hidden="true" />
              <span class="single-line">{{ previewPlan.resource_label }}</span>
            </div>
          </div>
          <NButton quaternary circle size="small" :disabled="Boolean(planAction)" :aria-label="t('关闭', 'Close')" @click="previewPlanId = null">
            <template #icon><X :size="16" /></template>
          </NButton>
        </header>

        <p v-if="previewPlan.description" class="plan-preview-desc">{{ previewPlan.description }}</p>

        <div class="plan-preview-body">
          <div class="plan-preview-main">
            <section class="plan-preview-hero">
              <div class="hero-figure">
                <span class="hero-label">{{ t('成员剩余额度', 'Member balance') }}</span>
                <div class="hero-value is-large">
                  <strong>{{ formatUsd(previewPlan.total_remaining_usd) }}</strong>
                  <span>/ {{ formatUsd(previewPlan.total_allocated_usd) }}</span>
                </div>
              </div>
              <div class="hero-percent">
                <strong>{{ percentText(planUsagePercent(previewPlan)) }}</strong>
                <span>{{ t('已消费', 'used') }}</span>
              </div>
              <div class="usage-track">
                <span :style="{ width: `${planUsagePercent(previewPlan)}%` }" />
              </div>
              <dl class="plan-card-stats is-inset">
                <div>
                  <dt>{{ t('预算池', 'Budget') }}</dt>
                  <dd>{{ formatUsd(previewPlan.effective_pool_usd) }}</dd>
                </div>
                <div>
                  <dt>{{ t('已分配', 'Allocated') }}</dt>
                  <dd>{{ formatUsd(previewPlan.total_allocated_usd) }}</dd>
                </div>
                <div>
                  <dt>{{ t('已消费', 'Consumed') }}</dt>
                  <dd>{{ formatUsd(previewPlan.total_used_usd) }}</dd>
                </div>
              </dl>
            </section>

            <section v-if="previewPlan.current_cycle_start_at && previewPlan.current_cycle_end_at" class="plan-preview-cycle">
              <div class="cycle-row">
                <span><CalendarRange :size="14" />{{ planCycleLabel(previewPlan, t) }}</span>
                <strong v-if="cycleRemainingText(previewPlan)">{{ t(`剩余 ${cycleRemainingText(previewPlan)}`, `${cycleRemainingText(previewPlan)} left`) }}</strong>
              </div>
              <div class="usage-track is-thin is-neutral">
                <span :style="{ width: `${cycleElapsedPercent(previewPlan)}%` }" />
              </div>
              <div class="cycle-row is-muted">
                <span>{{ formatDateTime(previewPlan.current_cycle_start_at) }}</span>
                <span>{{ formatDateTime(previewPlan.current_cycle_end_at) }}</span>
              </div>
            </section>

            <dl class="plan-preview-info">
              <div v-if="!(previewPlan.current_cycle_start_at && previewPlan.current_cycle_end_at)">
                <dt><CalendarRange :size="13" />{{ t('计划周期', 'Cycle') }}</dt>
                <dd>{{ planCycleLabel(previewPlan, t) }}</dd>
              </div>
              <div>
                <dt><Layers3 :size="13" />{{ t('预算来源', 'Budget basis') }}</dt>
                <dd>{{ poolBasisLabel(previewPlan.pool_basis) }}</dd>
              </div>
              <div v-if="previewPlan.budget_mode === 'window_forecast'">
                <dt><TrendingUp :size="13" />{{ t('额度窗口', 'Quota window') }}</dt>
                <dd>{{ windowLabel(previewPlan.window_key) }}<template v-if="previewPlan.window_remaining_percent !== null"> · {{ t(`剩余 ${previewPlan.window_remaining_percent.toFixed(0)}%`, `${previewPlan.window_remaining_percent.toFixed(0)}% left`) }}</template></dd>
              </div>
              <div>
                <dt><PieChart :size="13" />{{ t('资源占比', 'Resource share') }}</dt>
                <dd>{{ previewPlan.resource_share_percent }}%</dd>
              </div>
              <div>
                <dt><Users :size="13" />{{ t('成员分配', 'Allocation') }}</dt>
                <dd>{{ previewPlan.allocation_mode === 'percent' ? t(`占比 · 已分 ${previewPlan.total_assigned_percent}%`, `Percent · ${previewPlan.total_assigned_percent}% assigned`) : t('固定余额', 'Fixed balances') }}</dd>
              </div>
              <div>
                <dt><Cpu :size="13" />{{ t('可用模型', 'Models') }}</dt>
                <dd :title="(previewPlan.allowed_models ?? []).join('\n')">{{ planModelsText(previewPlan) }}</dd>
              </div>
              <div>
                <dt><ListOrdered :size="13" />{{ t('扣费优先级', 'Billing priority') }}</dt>
                <dd>{{ previewPlan.priority ?? 0 }}</dd>
              </div>
              <div>
                <dt><Timer :size="13" />{{ t('上次重算', 'Last recalculated') }}</dt>
                <dd>{{ previewPlan.last_recalc_at ? formatDateTime(previewPlan.last_recalc_at) : '—' }}</dd>
              </div>
            </dl>
          </div>

          <section class="plan-preview-members">
            <div class="plan-members-head">
              <span class="plan-members-title"><Users :size="14" />{{ t('成员', 'Members') }}<span class="count-pill">{{ previewPlan.members.length }}</span></span>
              <NInput
                v-if="previewPlan.members.length > 5"
                v-model:value="previewMemberSearch"
                size="small"
                clearable
                class="plan-members-search"
                :placeholder="t('搜索成员', 'Search members')"
              />
            </div>
            <div class="plan-members-columns" aria-hidden="true">
              <span>{{ t('用户', 'User') }}</span>
              <span>{{ t('剩余 / 分配', 'Left / Allocated') }}</span>
            </div>
            <div v-if="!previewPlan.members.length" class="plan-members-empty">{{ t('暂未分配成员', 'No members assigned') }}</div>
            <div v-else-if="!previewMembers.length" class="plan-members-empty">{{ t('没有匹配的成员', 'No matching members') }}</div>
            <div class="plan-members-scroll is-panel">
              <div v-for="member in previewMembers" :key="member.id" class="plan-member-row is-detailed" :class="{ 'has-share': previewPlan.allocation_mode === 'percent', 'is-exhausted': member.exhausted }">
                <span class="member-avatar" aria-hidden="true">{{ memberInitial(member) }}</span>
                <div class="member-identity">
                  <span class="single-line">{{ member.nickname || member.username }}</span>
                  <small class="single-line">@{{ member.username }}</small>
                </div>
                <span v-if="previewPlan.allocation_mode === 'percent'" class="member-share">{{ member.share_percent }}%</span>
                <div class="usage-track is-thin" :class="`is-${memberHealth(member)}`">
                  <span :style="{ width: `${Math.min(100, member.consumed_percent)}%` }" />
                </div>
                <span class="member-amounts">
                  <strong>{{ formatUsd(member.remaining_usd) }}</strong> / {{ formatUsd(member.allocated_usd) }}
                </span>
              </div>
            </div>
          </section>
        </div>

        <footer class="plan-preview-footer">
          <NPopconfirm @positive-click="handleDeletePlan(previewPlan)">
            <template #trigger><NButton type="error" quaternary :disabled="Boolean(planAction)">{{ t('删除', 'Delete') }}</NButton></template>
            {{ t(`确认删除计划「${previewPlan.name}」？`, `Delete plan "${previewPlan.name}"?`) }}
          </NPopconfirm>
          <div class="footer-spacer" />
          <NButton secondary :disabled="Boolean(planAction)" :loading="planAction === 'recalculate'" @click="handleRecalculateSingle(previewPlan)">{{ t('重算', 'Recalculate') }}</NButton>
          <NButton secondary :disabled="Boolean(planAction)" @click="resetVisible = true">{{ t('重置', 'Reset') }}</NButton>
          <NButton type="primary" :disabled="Boolean(planAction)" @click="openEditFromPreview(previewPlan)">{{ t('编辑', 'Edit') }}</NButton>
        </footer>
      </div>
    </NModal>

    <NModal
      v-model:show="resetVisible"
      preset="card"
      :title="t('重置计划', 'Reset plan')"
      :style="{ width: 'min(550px, calc(100vw - 32px))' }"
      :mask-closable="!planAction"
      :close-on-esc="!planAction"
      :closable="!planAction"
    >
      {{ canRestartCycle
        ? t('恢复成员余额时，是否从现在重新建立周期？', 'Restore member balances and start a new cycle from now?')
        : t('确认恢复此计划的所有成员余额？', 'Restore all member balances for this plan?') }}
      <template #footer>
        <div class="modal-footer-actions">
          <NButton secondary :disabled="Boolean(planAction)" @click="resetVisible = false">{{ t('取消', 'Cancel') }}</NButton>
          <NButton type="primary" :disabled="Boolean(planAction)" @click="handleResetPlan(false)">{{ canRestartCycle ? t('仅恢复余额', 'Restore balances only') : t('恢复余额', 'Restore balances') }}</NButton>
          <NButton v-if="canRestartCycle" secondary :disabled="Boolean(planAction)" @click="handleResetPlan(true)">{{ t('恢复余额并重新建立周期', 'Restore and restart cycle') }}</NButton>
        </div>
      </template>
    </NModal>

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
        <NTabs v-model:value="editorTab" type="line" animated class="editor-tabs">
          <NTabPane name="basic">
            <template #tab><span class="tab-label"><Tag :size="13" />{{ t('基本信息', 'Basics') }}</span></template>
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
              <NFormItem :label="t('启用状态', 'Enabled')">
                <NSwitch v-model:value="formEnabled" />
              </NFormItem>
            </div>

            <div class="editor-grid-2">
              <NFormItem :label="t('计划名称', 'Plan Name')" required>
                <NInput v-model:value="formName" :placeholder="t('例如：Codex 主力周计划 / Claude Pro 池', 'e.g. Codex Weekly / Claude Pro Pool')">
                  <template #prefix>
                    <Tag :size="14" class="field-icon" />
                  </template>
                </NInput>
              </NFormItem>
              <NFormItem :label="t('备注说明', 'Description')">
                <NInput v-model:value="formDescription" :placeholder="t('可选说明', 'Optional notes')">
                  <template #prefix>
                    <FileText :size="14" class="field-icon" />
                  </template>
                </NInput>
              </NFormItem>
            </div>

            <NFormItem :label="t('扣费优先级', 'Billing priority')">
              <div class="field-stack">
                <NInputNumber v-model:value="formPriority" :min="0" :max="100" :precision="0" style="width: 160px">
                  <template #prefix>
                    <ListOrdered :size="14" class="field-icon" />
                  </template>
                </NInputNumber>
                <span class="field-hint">
                  {{ t('成员同时加入多个计划时，数值越大越先扣费；相同时限定模型的计划优先，再按周期结束时间。', 'When a member is in several plans, higher numbers are charged first. Ties go to model-limited plans, then to the cycle that ends first.') }}
                </span>
              </div>
            </NFormItem>
          </NTabPane>
          <NTabPane name="resource">
            <template #tab><span class="tab-label"><Layers3 :size="13" />{{ t('资源与周期', 'Resource & cycle') }}</span></template>
            <NFormItem :label="t('绑定资源池对象', 'Bind pool resource')" required>
              <div class="resource-select-row">
                <NSelect
                  :value="formResourceKindFilter"
                  :options="resourceKinds"
                  :aria-label="t('资源类型', 'Resource type')"
                  @update:value="selectResourceKind"
                />
                <NSelect
                  v-model:value="formResourceKey"
                  filterable
                  :options="resourceSelectOptions"
                  :render-label="renderResourceLabel"
                  :placeholder="t('选择资源', 'Select a resource')"
                  :aria-label="t('选择资源', 'Select a resource')"
                />
                <NButton size="small" secondary :loading="syncingPool" :title="t('从 CPA 同步', 'Sync from CPA')" :aria-label="t('从 CPA 同步', 'Sync from CPA')" @click="handleSyncPool">
                  <template #icon><RefreshCw :size="14" /></template>
                </NButton>
              </div>
            </NFormItem>

            <div class="editor-grid-2">
              <NFormItem :label="t('预算计算模式', 'Budget Mode')" required>
                <NRadioGroup v-model:value="formBudgetMode">
                  <NRadioButton value="window_forecast" :disabled="!canUseWindowForecast">
                    <span class="radio-opt"><TrendingUp :size="13" />{{ t('动态窗口计算', 'Window forecast') }}</span>
                  </NRadioButton>
                  <NRadioButton value="fixed">
                    <span class="radio-opt"><Wallet :size="13" />{{ t('固定总额', 'Fixed Budget') }}</span>
                  </NRadioButton>
                </NRadioGroup>
              </NFormItem>
              <NFormItem
                :label="t('计划持有资源占比 (%)', 'Resource Share (%)')"
                required
                v-bind="resourceShareFeedback"
              >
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
                  <span class="radio-opt"><RefreshCw :size="13" />{{ t('跟随官方周期', 'Follow official cycle') }}</span>
                </NRadioButton>
                <NRadioButton value="fixed_cycle">
                  <span class="radio-opt"><Repeat :size="13" />{{ t('固定周期', 'Fixed cycle') }}</span>
                </NRadioButton>
                <NRadioButton value="one_time">
                  <span class="radio-opt"><CalendarRange :size="13" />{{ t('单次时段', 'One-time') }}</span>
                </NRadioButton>
                <NRadioButton value="never_expires">
                  <span class="radio-opt">{{ t('永不过期', 'Never expires') }}</span>
                </NRadioButton>
              </NRadioGroup>
            </NFormItem>

            <NFormItem
              v-if="formCycleMode === 'fixed_cycle'"
              :label="t('固定循环时长', 'Fixed cycle duration')"
            >
              <NSpace align="center">
                <NInputNumber
                  v-model:value="formCycleDuration"
                  :min="1"
                  :precision="0"
                  :placeholder="formUsesCalendarMonth && formWindowKey === 'monthly' ? t('按自然月', 'Calendar month') : t('输入时长', 'Enter duration')"
                  style="width: 128px"
                >
                  <template #prefix><Clock :size="14" class="field-icon" /></template>
                </NInputNumber>
                <NSelect v-model:value="formCycleUnit" :options="cycleUnitOptions" :aria-label="t('时长单位', 'Duration unit')" style="width: 94px" />
                <NButton size="tiny" secondary @click="setCycleDuration(5, 'minutes')">{{ t('5 分钟', '5 min') }}</NButton>
                <NButton size="tiny" secondary @click="setCycleDuration(5, 'hours')">5h</NButton>
                <NButton size="tiny" secondary @click="setCycleDuration(1, 'days')">24h</NButton>
                <NButton size="tiny" secondary @click="setCycleDuration(7, 'days')">{{ t('7 天', '7 days') }}</NButton>
                <NButton size="tiny" secondary @click="setCycleDuration(30, 'days')">{{ t('30 天', '30 days') }}</NButton>
              </NSpace>
            </NFormItem>

            <div v-if="formCycleMode === 'fixed_cycle'" class="editor-grid-2">
              <NFormItem :label="t('开始时间（可选）', 'Start time (optional)')">
                <NDatePicker v-model:value="formFixedStartsAt" type="datetime" clearable style="width: 100%" />
              </NFormItem>
              <NFormItem :label="t('总截止时间（可选）', 'Plan deadline (optional)')">
                <NDatePicker v-model:value="formFixedEndsAt" type="datetime" clearable style="width: 100%" />
              </NFormItem>
            </div>

            <NFormItem v-if="formCycleMode === 'one_time'" :label="t('生效起止时间', 'Active Time Range')" required>
              <NDatePicker v-model:value="formRangeTs" type="datetimerange" style="width: 100%" />
            </NFormItem>
          </NTabPane>
          <NTabPane name="members">
            <template #tab>
              <span class="tab-label"><Users :size="13" />{{ t('成员', 'Members') }}<span v-if="formSelectedUserIds.length" class="count-pill">{{ formSelectedUserIds.length }}</span></span>
            </template>
            <div class="editor-grid-3">
              <NFormItem :label="t('成员分配模式', 'Member Allocation Mode')" required>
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

            <NFormItem>
              <template #label>
                <span class="form-label-icon"><Users :size="14" />{{ t('选择参与用户', 'Plan Members') }}</span>
              </template>
              <div style="width: 100%">
                <NSpace style="margin-bottom: 8px" justify="space-between" align="center">
                  <NButton secondary size="small" @click="openMemberPicker">
                    {{ formSelectedUserIds.length ? t(`修改已选的 ${formSelectedUserIds.length} 位用户`, `Edit ${formSelectedUserIds.length} selected users`) : t('选择用户', 'Select users') }}
                  </NButton>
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
          </NTabPane>
          <NTabPane name="models">
            <template #tab>
              <span class="tab-label"><Cpu :size="13" />{{ t('模型', 'Models') }}<span v-if="formModelScope === 'limited' && formAllowedModels.length" class="count-pill">{{ formAllowedModels.length }}</span></span>
            </template>
            <NFormItem :label="t('可用模型', 'Available models')">
              <div class="field-stack">
                <NRadioGroup v-model:value="formModelScope">
                  <NRadioButton value="all">{{ t('全部模型', 'All models') }}</NRadioButton>
                  <NRadioButton value="limited">{{ t('仅限指定模型', 'Only selected models') }}</NRadioButton>
                </NRadioGroup>
                <div v-if="formModelScope === 'limited'" class="model-pick">
                  <NSpace align="center" :size="8">
                    <NButton secondary size="small" @click="openModelPicker">
                      {{ formAllowedModels.length ? t(`修改已选的 ${formAllowedModels.length} 个模型`, `Edit ${formAllowedModels.length} selected models`) : t('选择模型', 'Select models') }}
                    </NButton>
                    <NButton v-if="formAllowedModels.length" quaternary size="small" @click="formAllowedModels = []">
                      {{ t('清空', 'Clear') }}
                    </NButton>
                  </NSpace>
                  <div v-if="formAllowedModels.length" class="model-chip-list">
                    <NTag v-for="id in formAllowedModels" :key="id" size="small" round closable @close="removeAllowedModel(id)">
                      {{ id }}
                    </NTag>
                  </div>
                </div>
                <span class="field-hint">
                  {{ formModelScope === 'limited'
                    ? t('不在列表中的模型会被路由插件直接拒绝。末尾的 * 按前缀匹配；推理强度后缀如 (high) 会被忽略。', 'Models outside the list are rejected by the router. A trailing * matches by prefix; reasoning suffixes such as (high) are ignored.')
                    : t('成员可以通过此计划使用该资源的所有模型。', 'Members can use every model of this resource through the plan.') }}
                </span>
              </div>
            </NFormItem>
          </NTabPane>
        </NTabs>

        <div class="modal-footer-actions">
          <NButton secondary @click="editorVisible = false">{{ t('取消', 'Cancel') }}</NButton>
          <NButton type="primary" :loading="savingPlan" @click="handleSavePlan()">
            <template #icon><Check :size="14" /></template>
            {{ editingPlanId ? t('保存计划', 'Save Plan') : t('创建计划', 'Create Plan') }}
          </NButton>
        </div>
      </NForm>
    </NModal>
    <NModal
      v-model:show="memberPickerVisible"
      preset="card"
      :title="t('选择参与用户', 'Select plan members')"
      :style="{ width: 'min(460px, calc(100vw - 32px))' }"
    >
      <NInput v-model:value="memberSearch" clearable :placeholder="t('搜索用户名称或 ID', 'Search name or ID')" />
      <div class="member-picker-list">
        <NEmpty v-if="!memberChoices.length" :description="t('没有匹配的用户', 'No matching users')" />
        <NCheckbox
          v-for="user in memberChoices"
          :key="user.user_id"
          :checked="memberPickerIds.includes(user.user_id)"
          @update:checked="checked => toggleMemberChoice(user.user_id, checked)"
        >
          {{ user.nickname || user.username }}
          <span class="member-picker-user">@{{ user.username }}</span>
          <span v-if="user.disabled" class="member-picker-user">{{ t('已禁用', 'Disabled') }}</span>
        </NCheckbox>
      </div>
      <template #footer>
        <div class="modal-footer-actions">
          <NButton secondary @click="memberPickerVisible = false">{{ t('取消', 'Cancel') }}</NButton>
          <NButton type="primary" @click="applyMemberPicker">{{ t(`确定（${memberPickerIds.length}）`, `Apply (${memberPickerIds.length})`) }}</NButton>
        </div>
      </template>
    </NModal>
    <NModal
      v-model:show="modelPickerVisible"
      preset="card"
      :title="t('选择可用模型', 'Select available models')"
      :style="{ width: 'min(480px, calc(100vw - 32px))' }"
    >
      <NInput
        v-model:value="modelSearch"
        clearable
        :placeholder="t('搜索模型，或输入名称后添加（支持末尾 *）', 'Search, or type a name to add (trailing * allowed)')"
        @keyup.enter="canAddCustomModel && addCustomModel()"
      />
      <div class="model-picker-meta">
        <span>{{ resourceModelsLoading ? t('正在读取模型…', 'Loading models…') : modelSourceText || t('未读取到该资源的模型，可手动输入添加', 'No models found for this resource; type a name to add it') }}</span>
        <span v-if="modelChoices.length" class="model-picker-bulk">
          <NButton text size="tiny" @click="selectAllVisibleModels(true)">{{ t('全选', 'Select all') }}</NButton>
          <NButton text size="tiny" @click="selectAllVisibleModels(false)">{{ t('取消全选', 'Clear') }}</NButton>
        </span>
      </div>
      <NButton v-if="canAddCustomModel" dashed block size="small" class="model-picker-add" @click="addCustomModel">
        <template #icon><Plus :size="13" /></template>
        {{ t(`添加「${modelSearch.trim()}」`, `Add "${modelSearch.trim()}"`) }}
      </NButton>
      <div class="member-picker-list">
        <NEmpty v-if="!modelChoices.length && !resourceModelsLoading" :description="t('没有匹配的模型', 'No matching models')" />
        <NCheckbox
          v-for="id in modelChoices"
          :key="id"
          :checked="modelPickerIds.includes(id)"
          @update:checked="checked => toggleModelChoice(id, checked)"
        >
          <span class="model-picker-id">{{ id }}</span>
          <span v-if="!resourceModelIds.includes(id)" class="member-picker-user">{{ id.endsWith('*') ? t('通配', 'Wildcard') : t('自定义', 'Custom') }}</span>
        </NCheckbox>
      </div>
      <template #footer>
        <div class="modal-footer-actions">
          <NButton secondary @click="modelPickerVisible = false">{{ t('取消', 'Cancel') }}</NButton>
          <NButton type="primary" @click="applyModelPicker">{{ t(`确定（${modelPickerIds.length}）`, `Apply (${modelPickerIds.length})`) }}</NButton>
        </div>
      </template>
    </NModal>
  </section>
</template>

<style scoped>
.editor-tabs :deep(.n-tab-pane) {
  padding-top: 14px;
  min-height: 360px;
}

.tab-label {
  display: inline-flex;
  align-items: center;
  gap: 6px;
}

.field-stack {
  display: flex;
  flex-direction: column;
  gap: 8px;
  width: 100%;
}

.field-hint {
  color: var(--cpa-text-muted);
  font-size: 12px;
  line-height: 1.5;
}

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
  grid-template-columns: repeat(auto-fill, minmax(min(400px, 100%), 1fr));
  gap: 16px;
}

/* Tone drives the accent color of a card or preview and its progress bars. */
.plan-card,
.plan-preview {
  --tone: var(--cpa-primary);
  --tone-weak: var(--cpa-primary-weak);
}

.tone-warn {
  --tone: var(--cpa-warning);
  --tone-weak: var(--cpa-warning-weak);
}

.tone-danger {
  --tone: var(--cpa-danger);
  --tone-weak: var(--cpa-danger-weak);
}

.tone-muted {
  --tone: var(--cpa-text-muted);
  --tone-weak: var(--cpa-surface-muted);
}

.plan-card {
  position: relative;
  min-width: 0;
  padding: 16px 18px 14px;
  display: flex;
  flex-direction: column;
  gap: 14px;
  cursor: pointer;
  transition: border-color 160ms ease, box-shadow 160ms ease, transform 160ms ease;
}

.plan-card::before {
  content: '';
  position: absolute;
  inset: 0 0 auto;
  height: 3px;
  background: var(--tone);
  opacity: 0.85;
}

.plan-card:hover,
.plan-card:focus-within {
  border-color: color-mix(in srgb, var(--tone) 45%, var(--cpa-border));
  box-shadow: var(--cpa-shadow-soft);
  transform: translateY(-1px);
}

.plan-card.is-disabled {
  opacity: 0.7;
}

.plan-card-header,
.plan-preview-header {
  display: flex;
  align-items: center;
  gap: 12px;
  min-width: 0;
}

.plan-card-avatar {
  display: grid;
  place-items: center;
  flex-shrink: 0;
  width: 38px;
  height: 38px;
  border-radius: 10px;
  background: var(--tone-weak);
  box-shadow: inset 0 0 0 1px color-mix(in srgb, var(--tone) 22%, transparent);
}

.plan-card-avatar.is-large {
  width: 46px;
  height: 46px;
  border-radius: 12px;
}

.plan-card-title-group,
.plan-preview-heading {
  flex: 1;
  min-width: 0;
}

.plan-card-title {
  margin: 0;
  font-size: 16px;
  font-weight: 650;
  line-height: 1.3;
  color: var(--cpa-text-strong);
}

.plan-card-meta {
  display: flex;
  align-items: center;
  gap: 6px;
  min-width: 0;
  margin-top: 3px;
  color: var(--cpa-text-muted);
  font-size: 12px;
}

.plan-card-meta code {
  flex-shrink: 0;
  padding: 1px 6px;
  border-radius: 4px;
  background: var(--cpa-surface-muted);
  font-size: 11.5px;
}

.plan-card-cycle {
  flex-shrink: 0;
}

.meta-dot {
  flex-shrink: 0;
  width: 3px;
  height: 3px;
  border-radius: 50%;
  background: currentColor;
  opacity: 0.6;
}

.plan-card-controls {
  display: flex;
  align-items: center;
  gap: 10px;
  flex-shrink: 0;
}

.status-pill {
  display: inline-flex;
  align-items: center;
  gap: 5px;
  flex-shrink: 0;
  height: 22px;
  padding: 0 9px;
  border-radius: 999px;
  font-size: 11.5px;
  font-weight: 600;
  white-space: nowrap;
}

.status-pill::before {
  content: '';
  width: 6px;
  height: 6px;
  border-radius: 50%;
  background: currentColor;
}

.status-pill.is-success {
  background: var(--cpa-success-weak);
  color: var(--cpa-success);
}

.status-pill.is-warning {
  background: var(--cpa-warning-weak);
  color: var(--cpa-warning);
}

.status-pill.is-danger {
  background: var(--cpa-danger-weak);
  color: var(--cpa-danger);
}

.status-pill.is-muted {
  background: var(--cpa-surface-muted);
  color: var(--cpa-text-muted);
}

.plan-card-hero,
.plan-preview-hero {
  display: grid;
  grid-template-columns: minmax(0, 1fr) auto;
  align-items: end;
  gap: 8px 12px;
}

.plan-preview-hero {
  padding: 16px;
  border-radius: 10px;
  background: color-mix(in srgb, var(--tone-weak) 55%, var(--cpa-surface));
  border: 1px solid color-mix(in srgb, var(--tone) 16%, var(--cpa-border));
}

.hero-label {
  display: block;
  margin-bottom: 2px;
  color: var(--cpa-text-muted);
  font-size: 12px;
}

.hero-value {
  display: flex;
  align-items: baseline;
  gap: 6px;
  min-width: 0;
  font-variant-numeric: tabular-nums;
}

.hero-value strong {
  font-size: 24px;
  font-weight: 700;
  letter-spacing: -0.01em;
  color: var(--cpa-text-strong);
}

.hero-value.is-large strong {
  font-size: 30px;
}

.hero-value span {
  color: var(--cpa-text-muted);
  font-size: 13px;
  white-space: nowrap;
}

.hero-percent {
  text-align: right;
  font-variant-numeric: tabular-nums;
}

.hero-percent strong {
  display: block;
  font-size: 16px;
  color: var(--tone);
}

.hero-percent span {
  color: var(--cpa-text-muted);
  font-size: 11.5px;
}

.plan-card-hero > .usage-track,
.plan-preview-hero > .usage-track {
  grid-column: 1 / -1;
}

.usage-track {
  position: relative;
  height: 8px;
  overflow: hidden;
  border-radius: 999px;
  background: color-mix(in srgb, var(--cpa-text-muted) 14%, transparent);
}

.usage-track > span {
  display: block;
  height: 100%;
  border-radius: inherit;
  background: var(--tone);
  transition: width 300ms ease;
}

.usage-track.is-thin {
  height: 5px;
}

.usage-track.is-ok > span {
  background: var(--cpa-success);
}

.usage-track.is-warn > span {
  background: var(--cpa-warning);
}

.usage-track.is-danger > span {
  background: var(--cpa-danger);
}

.usage-track.is-neutral > span {
  background: var(--cpa-accent-blue);
}

.plan-card-stats {
  display: grid;
  grid-template-columns: repeat(3, minmax(0, 1fr));
  margin: 0;
  border: 1px solid var(--cpa-border);
  border-radius: 8px;
  background: var(--cpa-surface-muted);
}

.plan-card-stats.is-inset {
  grid-column: 1 / -1;
  margin-top: 6px;
  background: var(--cpa-surface);
}

.plan-card-stats > div {
  min-width: 0;
  padding: 8px 12px;
}

.plan-card-stats > div + div {
  border-left: 1px solid var(--cpa-border);
}

.plan-card-stats dt {
  color: var(--cpa-text-muted);
  font-size: 11.5px;
}

.plan-card-stats dd {
  margin: 2px 0 0;
  overflow: hidden;
  font-size: 14px;
  font-weight: 600;
  font-variant-numeric: tabular-nums;
  white-space: nowrap;
  text-overflow: ellipsis;
}

.plan-preview-trigger,
.member-name {
  max-width: 100%;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  padding: 0;
  border: 0;
  background: transparent;
  color: inherit;
  font: inherit;
  text-align: left;
  cursor: pointer;
}

.single-line {
  overflow: hidden;
  white-space: nowrap;
  text-overflow: ellipsis;
}

.plan-members-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  padding-bottom: 6px;
  color: var(--cpa-text-muted);
  font-size: 11.5px;
}

.plan-members-head > span:first-child {
  display: inline-flex;
  align-items: center;
  gap: 5px;
  font-weight: 600;
}

.plan-members-scroll {
  max-height: 132px;
  overflow-y: auto;
  overscroll-behavior: contain;
  scrollbar-gutter: stable;
  margin-right: -6px;
  padding-right: 2px;
}

.plan-members-empty {
  padding: 10px 0;
  color: var(--cpa-text-muted);
  font-size: 12px;
}

.plan-member-row {
  display: grid;
  grid-template-columns: 24px minmax(0, 1fr) minmax(40px, 0.8fr) max-content;
  align-items: center;
  gap: 10px;
  min-height: 34px;
  border-top: 1px dashed var(--cpa-border);
}

.plan-member-row.is-detailed {
  grid-template-columns: 28px minmax(0, 1.2fr) minmax(40px, 0.8fr) max-content;
  min-height: 44px;
}

.plan-member-row.is-detailed.has-share {
  grid-template-columns: 28px minmax(0, 1.2fr) 52px minmax(40px, 0.8fr) max-content;
}

.plan-member-row.is-exhausted .member-amounts strong {
  color: var(--cpa-danger);
}

.member-avatar {
  display: grid;
  place-items: center;
  width: 24px;
  height: 24px;
  border-radius: 50%;
  background: var(--cpa-primary-weak);
  color: var(--cpa-primary);
  font-size: 11px;
  font-weight: 700;
}

.is-detailed .member-avatar {
  width: 28px;
  height: 28px;
  font-size: 12px;
}

.member-name {
  justify-self: start;
  font-size: 13px;
}

.member-identity {
  display: grid;
  min-width: 0;
  font-size: 13px;
  line-height: 1.25;
}

.member-identity small {
  color: var(--cpa-text-muted);
  font-size: 11px;
}

.member-share {
  color: var(--cpa-text-muted);
  font-size: 12px;
  font-variant-numeric: tabular-nums;
  text-align: right;
}

.member-amounts {
  font-size: 11.5px;
  font-variant-numeric: tabular-nums;
  color: var(--cpa-text-muted);
  white-space: nowrap;
}

.member-amounts strong {
  color: var(--cpa-text);
  font-weight: 600;
}

/* Preview dialog: fixed header and footer, overview on the left, members on the right */
.plan-preview {
  width: min(920px, calc(100vw - 32px));
  max-height: calc(100vh - 48px);
  overflow: hidden;
  display: flex;
  flex-direction: column;
  gap: 14px;
  padding: 20px 22px 18px;
  border: 1px solid var(--cpa-border);
  border-radius: 14px;
  background: var(--cpa-surface-solid);
  box-shadow: var(--cpa-shadow);
}

.plan-preview-title-row {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 8px;
}

.plan-preview-title-row h2 {
  margin: 0;
  font-size: 19px;
  font-weight: 650;
  color: var(--cpa-text-strong);
  overflow-wrap: anywhere;
}

.plan-preview-body {
  flex: 1;
  min-height: 0;
  display: grid;
  grid-template-columns: minmax(0, 1fr) minmax(0, 1.15fr);
  gap: 18px;
}

.plan-preview-main {
  min-height: 0;
  overflow-y: auto;
  overscroll-behavior: contain;
  display: flex;
  flex-direction: column;
  gap: 14px;
  padding-right: 4px;
  scrollbar-gutter: stable;
}

.plan-preview-members {
  /* Size containment keeps a long member list from growing the dialog: the
     panel takes the overview column's height and scrolls inside. */
  contain: size;
  min-height: 280px;
  display: flex;
  flex-direction: column;
  border: 1px solid var(--cpa-border);
  border-radius: 10px;
  background: var(--cpa-surface);
  overflow: hidden;
}

.plan-preview-members .plan-members-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 10px;
  padding: 10px 12px;
  border-bottom: 1px solid var(--cpa-border);
}

.plan-members-title {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  font-size: 13px;
  font-weight: 600;
  color: var(--cpa-text-strong);
}

.plan-members-search {
  max-width: 180px;
}

.plan-members-columns {
  display: flex;
  justify-content: space-between;
  padding: 6px 12px;
  color: var(--cpa-text-muted);
  font-size: 11.5px;
  background: var(--cpa-surface-muted);
}

.plan-preview-members .plan-members-empty {
  padding: 16px 12px;
}

.plan-members-scroll.is-panel {
  flex: 1;
  min-height: 0;
  max-height: none;
  margin: 0;
  padding: 0 12px;
  overflow-y: auto;
}

.plan-members-scroll.is-panel .plan-member-row:first-child {
  border-top: 0;
}

.plan-preview-desc {
  margin: -6px 0 0;
  color: var(--cpa-text-muted);
  font-size: 13px;
  line-height: 1.5;
}

.plan-preview-cycle {
  display: grid;
  gap: 6px;
}

.cycle-row {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
  font-size: 13px;
}

.cycle-row > span {
  display: inline-flex;
  align-items: center;
  gap: 6px;
}

.cycle-row strong {
  font-size: 12.5px;
  font-weight: 600;
  color: var(--cpa-accent-blue);
}

.cycle-row.is-muted {
  color: var(--cpa-text-muted);
  font-size: 11.5px;
  font-variant-numeric: tabular-nums;
}

.plan-preview-info {
  display: grid;
  margin: 0;
}

.plan-preview-info > div {
  display: flex;
  align-items: baseline;
  justify-content: space-between;
  gap: 16px;
  min-width: 0;
  padding: 8px 0;
  border-bottom: 1px dashed var(--cpa-border);
}

.plan-preview-info > div:last-child {
  border-bottom: 0;
}

.plan-preview-info dt {
  display: inline-flex;
  align-items: center;
  flex-shrink: 0;
  gap: 5px;
  color: var(--cpa-text-muted);
  font-size: 12px;
}

.plan-preview-info dd {
  margin: 0;
  min-width: 0;
  font-size: 13px;
  text-align: right;
  overflow-wrap: anywhere;
}

.plan-preview-footer {
  display: flex;
  align-items: center;
  gap: 8px;
  padding-top: 14px;
  border-top: 1px solid var(--cpa-border);
}

.footer-spacer {
  flex: 1;
}

/* Narrow screens: stack the columns; the body scrolls and the member list keeps its own scroll. */
@media (max-width: 760px) {
  .plan-preview {
    max-height: calc(100vh - 32px);
  }

  .plan-preview-body {
    display: flex;
    flex-direction: column;
    overflow-y: auto;
    overscroll-behavior: contain;
  }

  .plan-preview-main {
    flex-shrink: 0;
    overflow: visible;
    padding-right: 0;
  }

  .plan-preview-members {
    flex-shrink: 0;
    contain: none;
    min-height: 0;
  }

  .plan-members-scroll.is-panel {
    flex: none;
    max-height: 320px;
  }
}

@media (max-width: 560px) {
  .plan-card-controls .status-pill {
    display: none;
  }

  .plan-preview {
    padding: 16px;
  }

  .plan-member-row.is-detailed,
  .plan-member-row.is-detailed.has-share {
    grid-template-columns: 28px minmax(0, 1fr) minmax(40px, 0.6fr) max-content;
  }

  .member-share {
    display: none;
  }

  .plan-preview-footer {
    flex-wrap: wrap;
  }
}

.resource-select-row {
  display: grid;
  width: 100%;
  grid-template-columns: minmax(80px, 0.3fr) minmax(0, 1fr) auto;
  gap: 8px;
}

:global(.resource-option) {
  display: inline-flex;
  align-items: center;
  gap: 8px;
  max-width: 100%;
  white-space: nowrap;
}

:global(.resource-option-name) {
  overflow: hidden;
  text-overflow: ellipsis;
}

:global(.resource-option small) {
  color: var(--cpa-text-muted);
}

.model-pick {
  display: grid;
  gap: 8px;
}

.model-chip-list {
  display: flex;
  flex-wrap: wrap;
  gap: 6px;
  max-height: 140px;
  overflow-y: auto;
}

.model-picker-meta {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  margin: 10px 0 8px;
  color: var(--cpa-text-muted);
  font-size: 12px;
}

.model-picker-bulk {
  display: inline-flex;
  flex-shrink: 0;
  gap: 10px;
}

.model-picker-add {
  margin-bottom: 8px;
}

.model-picker-id {
  font-family: ui-monospace, SFMono-Regular, Menlo, monospace;
  font-size: 12.5px;
}

.member-picker-list {
  display: grid;
  gap: 10px;
  max-height: 50vh;
  overflow-y: auto;
  padding: 12px 2px;
}

.member-picker-user {
  color: var(--cpa-text-muted);
  font-size: 12px;
  margin-left: 4px;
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
  flex-wrap: wrap;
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
  .editor-grid-2,
  .editor-grid-3 {
    grid-template-columns: 1fr;
  }
}
</style>
