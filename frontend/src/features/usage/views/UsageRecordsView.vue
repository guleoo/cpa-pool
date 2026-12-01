<script setup lang="ts">
import { computed, h, onBeforeUnmount, onMounted, reactive, ref, watch, type Component } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import {
  ArrowDownToLine, ArrowUpFromLine, Binary, CalendarClock, CalendarDays, CalendarRange,
  Check, Clock3, DatabaseZap, DollarSign, History, Inbox, ListFilter, RefreshCw, X, Expand, Zap,
} from 'lucide-vue-next'
import {
  NButton,
  NDataTable,
  NDatePicker,
  NPagination,
  NSelect,
  NTooltip,
  useMessage,
  type DataTableColumns,
} from 'naive-ui'

import { getUsageOptions, getUsageRecords } from '@/features/usage/api/usageApi'
import type {
  RankingItem,
  UsageFilters,
  UsageOptionsResponse,
  UsageRecordListItem,
  UsageSummary,
} from '@/shared/types/api'
import {
  formatCompact,
  formatInteger,
  formatLocalDateTimeParam,
  formatUsd,
} from '@/shared/utils/format'
import { useI18n } from '@/shared/i18n'
import ProviderIcon from '@/shared/components/ProviderIcon.vue'
import RequestFailurePopover from '@/features/usage/components/RequestFailurePopover.vue'

type FailedFilter = 'all' | 'success' | 'failed'
type QuickRangeKey = 'today' | 'last24h' | 'yesterday' | 'last3d' | 'last7d' | 'all'
type UsageScope = 'admin' | 'account'
type RecordsTableLayoutProps =
  | { flexHeight: true }
  | { flexHeight: false; maxHeight: string }

interface RefreshOptions {
  resetPage?: boolean
  silent?: boolean
}

interface Props {
  scope: UsageScope
}

const AUTO_REFRESH_INTERVAL_MS = 15000
const HOUR_MS = 60 * 60 * 1000
const DAY_MS = 24 * HOUR_MS
const ALL_RECORDS_START_PARAM = '0001-01-01T00:00:00+08:00'
const ALL_RECORDS_END_PARAM = '9999-12-31T23:59:59+08:00'
const RECORDS_TABLE_MIN_ROW_HEIGHT = 96
const ADMIN_RECORDS_TABLE_SCROLL_X = 1280
const ACCOUNT_RECORDS_TABLE_SCROLL_X = 1160
const RECORDS_TABLE_FALLBACK_MAX_HEIGHT = 'max(320px, calc(100dvh - 318px))'
const desktopRecordsLayoutQuery = window.matchMedia('(min-width: 861px)')

const route = useRoute()
const router = useRouter()
const message = useMessage()
const props = defineProps<Props>()
const { currentLanguage, errorText, t } = useI18n()
const isLoading = ref(false)
const isAutoRefreshing = ref(false)
const autoRefreshError = ref<string | null>(null)
const lastRefreshedAt = ref<Date | null>(null)
const records = ref<UsageRecordListItem[]>([])
const total = ref(0)
const summary = ref<UsageSummary | null>(null)
let disposed = false
const page = ref(1)
const pageSize = ref(50)
const isDesktopRecordsLayout = ref(desktopRecordsLayoutQuery.matches)
const options = ref<UsageOptionsResponse>({
  users: [],
  api_key_descriptions: [],
  providers: [],
  models: [],
  sources: [],
  endpoints: [],
})

function initialRange(): [number, number] | null {
  const startQuery = typeof route.query.start === 'string' ? route.query.start : ''
  const endQuery = typeof route.query.end === 'string' ? route.query.end : ''
  if (startQuery && endQuery) {
    return [new Date(startQuery).getTime(), new Date(endQuery).getTime()]
  }
  return null
}

function todayRange(): [number, number] {
  const now = new Date()
  const start = new Date(now.getFullYear(), now.getMonth(), now.getDate())
  const tomorrow = new Date(start)
  tomorrow.setDate(start.getDate() + 1)
  return [start.getTime(), tomorrow.getTime()]
}

function isTodayRange(range: [number, number] | null): boolean {
  if (!range) {
    return false
  }
  const [todayStart, tomorrowStart] = todayRange()
  return range[0] === todayStart && range[1] === tomorrowStart
}

function failedFromQuery(): FailedFilter {
  if (route.query.failed === 'true') {
    return 'failed'
  }
  if (route.query.failed === 'false') {
    return 'success'
  }
  return 'all'
}

function numberFromQuery(value: unknown): number | null {
  if (typeof value !== 'string' || !value) {
    return null
  }
  const parsed = Number(value)
  return Number.isFinite(parsed) ? parsed : null
}

const initialIsAllRange = route.query.range === 'all'
const initialDateRange = initialIsAllRange ? null : initialRange()
const dateRange = ref<[number, number] | null>(initialDateRange)
const activeQuickRange = ref<QuickRangeKey | null>(
  initialIsAllRange
    ? 'all'
    : initialDateRange === null || isTodayRange(initialDateRange)
      ? 'today'
      : initialDateRange[0] === todayRange()[0] - DAY_MS && initialDateRange[1] === todayRange()[0]
        ? 'yesterday'
        : null,
)
const filterForm = reactive({
  user_id: numberFromQuery(route.query.user_id),
  unknown_user: route.query.unknown_user === 'true',
  unknown_key: route.query.unknown_key === 'true',
  api_key_hash: typeof route.query.api_key_hash === 'string' ? route.query.api_key_hash : null,
  api_key_description:
    typeof route.query.api_key_description === 'string' ? route.query.api_key_description : null,
  provider: typeof route.query.provider === 'string' ? route.query.provider : null,
  model: typeof route.query.model === 'string' ? route.query.model : null,
  source_key: typeof route.query.source_key === 'string' ? route.query.source_key : null,
  endpoint: typeof route.query.endpoint === 'string' ? route.query.endpoint : null,
  failed: failedFromQuery(),
})

const quickRangeOptions = computed<Array<{ key: QuickRangeKey; label: string; icon: Component }>>(() => [
  { key: 'today', label: t('今日', 'Today'), icon: CalendarDays },
  { key: 'last24h', label: t('近24小时', 'Last 24 hours'), icon: Clock3 },
  { key: 'yesterday', label: t('昨天', 'Yesterday'), icon: CalendarClock },
  { key: 'last3d', label: t('近3日', 'Last 3 days'), icon: CalendarRange },
  { key: 'last7d', label: t('近7日', 'Last 7 days'), icon: CalendarRange },
  { key: 'all', label: t('全部', 'All'), icon: History },
])

const failedFilterOptions = computed(() => [
  { label: t('全部', 'All'), value: 'all' },
  { label: t('成功', 'Success'), value: 'success' },
  { label: t('失败', 'Failed'), value: 'failed' },
])

function apiKeyFilterLabel(item: UsageOptionsResponse['api_key_descriptions'][number]): string {
  return item.label?.trim() || item.key
}

function emptyRankingItem(
  key: string,
  label: string,
  extra: Partial<Pick<RankingItem, 'api_key_description' | 'user_id'>> = {},
): RankingItem {
  return {
    key,
    label,
    records: 0,
    failed_records: 0,
    total_tokens: 0,
    estimated_cost_usd: 0,
    user_id: null,
    api_key_description: null,
    ...extra,
  }
}

function fallbackOptionsFromRecords(items: UsageRecordListItem[]): UsageOptionsResponse {
  const users = new Map<number, RankingItem>()
  const apiKeyDescriptions = new Map<string, RankingItem>()
  const providers = new Set<string>()
  const models = new Set<string>()
  const endpoints = new Set<string>()

  items.forEach((item) => {
    if (item.user_id !== null && !users.has(item.user_id)) {
      users.set(
        item.user_id,
        emptyRankingItem(String(item.user_id), userLabel(item.user_label), { user_id: item.user_id }),
      )
    }
    const description = item.api_key_description?.trim()
    if (description && !apiKeyDescriptions.has(description)) {
      apiKeyDescriptions.set(
        description,
        emptyRankingItem(description, description, { api_key_description: description }),
      )
    }
    if (item.provider) {
      providers.add(item.provider)
    }
    if (item.model) {
      models.add(item.model)
    }
    if (item.endpoint) {
      endpoints.add(item.endpoint)
    }
  })

  return {
    users: [...users.values()],
    api_key_descriptions: [...apiKeyDescriptions.values()],
    providers: [...providers].sort(),
    models: [...models].sort(),
    sources: [],
    endpoints: [...endpoints].sort(),
  }
}

function normalizeUsageOptions(
  nextOptions: Partial<UsageOptionsResponse> | null | undefined,
  fallbackRecords: UsageRecordListItem[],
): UsageOptionsResponse {
  const fallback = fallbackOptionsFromRecords(fallbackRecords)
  return {
    users: nextOptions?.users?.length ? nextOptions.users : fallback.users,
    api_key_descriptions: nextOptions?.api_key_descriptions?.length
      ? nextOptions.api_key_descriptions
      : fallback.api_key_descriptions,
    providers: nextOptions?.providers?.length ? nextOptions.providers : fallback.providers,
    models: nextOptions?.models?.length ? nextOptions.models : fallback.models,
    sources: nextOptions?.sources ?? fallback.sources,
    endpoints: nextOptions?.endpoints?.length ? nextOptions.endpoints : fallback.endpoints,
  }
}

const selectOptions = computed(() => ({
  users: [
    { label: t('未知用户', 'Unknown user'), value: 'unknown' },
    ...options.value.users
      .filter((item) => item.user_id !== null)
      .map((item) => ({ label: item.label, value: item.user_id as number })),
  ],
  apiKeyDescriptions: [
    { label: t('未知 Key', 'Unknown key'), value: 'unknown' },
    ...options.value.api_key_descriptions
      .filter((item) => item.key.trim() !== '' && item.key.trim() !== '未绑定')
      .map((item) => ({ label: apiKeyFilterLabel(item), value: `description:${item.key}` })),
  ],
  providers: options.value.providers.map((item) => ({ label: item, value: item })),
  models: options.value.models.map((item) => ({ label: item, value: item })),
  sources: options.value.sources.map((item) => ({ label: item.label, value: item.key })),
  endpoints: options.value.endpoints.map((item) => ({ label: item, value: item })),
}))

const isAccountScope = computed(() => props.scope === 'account')
const pageTitle = computed(() =>
  isAccountScope.value ? t('我的明细', 'My records') : t('请求明细', 'Request records'),
)
const pageSubtitle = computed(() =>
  isAccountScope.value
    ? t('仅查询当前登录账号自己的本地用量记录', 'Only local usage records for your account are shown')
    : t(
        '分页查询本地用量记录，单条原始数据已在接口层脱敏',
        'Browse local usage records by page. Raw record data is masked by the API.',
      ),
)
const recordsTableScrollX = computed(() =>
  isAccountScope.value ? ACCOUNT_RECORDS_TABLE_SCROLL_X : ADMIN_RECORDS_TABLE_SCROLL_X,
)
const recordsTableLayoutProps = computed<RecordsTableLayoutProps>(() =>
  isDesktopRecordsLayout.value
    ? { flexHeight: true }
    : { flexHeight: false, maxHeight: RECORDS_TABLE_FALLBACK_MAX_HEIGHT },
)

const refreshStatusText = computed(() => {
  const lastRefreshTime = lastRefreshedAt.value
  if (!lastRefreshTime) {
    return autoRefreshError.value
      ? t('自动刷新异常 · 尚无成功同步', 'Auto refresh error · no successful sync yet')
      : t('每 5 秒自动刷新 · 等待首次同步', 'Auto refresh every 5 seconds · waiting for first sync')
  }
  const lastRefreshText = new Intl.DateTimeFormat(currentLanguage.value === 'zh' ? 'zh-CN' : 'en-US', {
    hour: '2-digit',
    minute: '2-digit',
    second: '2-digit',
  }).format(lastRefreshTime)
  if (autoRefreshError.value) {
    return t(`自动刷新异常 · 最近成功 ${lastRefreshText}`, `Auto refresh error · last success ${lastRefreshText}`)
  }
  return t(`每 5 秒自动刷新 · 最近 ${lastRefreshText}`, `Auto refresh every 5 seconds · latest ${lastRefreshText}`)
})

function buildFilters(): UsageFilters {
  const failed =
    filterForm.failed === 'all' ? undefined : filterForm.failed === 'failed' ? true : false
  const start =
    activeQuickRange.value === 'all'
      ? ALL_RECORDS_START_PARAM
      : dateRange.value
        ? formatLocalDateTimeParam(dateRange.value[0])
        : undefined
  const end =
    activeQuickRange.value === 'all'
      ? ALL_RECORDS_END_PARAM
      : dateRange.value
        ? formatLocalDateTimeParam(dateRange.value[1])
        : undefined
  return {
    scope: props.scope,
    start,
    end,
    user_id: isAccountScope.value ? undefined : (filterForm.user_id ?? undefined),
    unknown_user: !isAccountScope.value && filterForm.unknown_user ? true : undefined,
    unknown_key: filterForm.unknown_key ? true : undefined,
    api_key_hash: filterForm.api_key_hash ?? undefined,
    api_key_description: filterForm.api_key_description ?? undefined,
    provider: filterForm.provider ?? undefined,
    model: filterForm.model ?? undefined,
    source_key: isAccountScope.value ? undefined : (filterForm.source_key ?? undefined),
    endpoint: filterForm.endpoint ?? undefined,
    failed,
  }
}

function filtersToQuery(
  filters: UsageFilters,
  rangeKey: QuickRangeKey | null = null,
): Record<string, string> {
  const query: Record<string, string> = {}
  Object.entries(filters).forEach(([key, value]) => {
    if (key !== 'scope' && value !== undefined && value !== '') {
      query[key] = String(value)
    }
  })
  if (rangeKey === 'all') {
    delete query.start
    delete query.end
    query.range = 'all'
  }
  return query
}

function buildQuickRange(key: QuickRangeKey): [number, number] | null {
  switch (key) {
    case 'today':
      return todayRange()
    case 'last24h': {
      const end = Date.now()
      return [end - 24 * HOUR_MS, end]
    }
    case 'yesterday': {
      const [todayStart] = todayRange()
      return [todayStart - DAY_MS, todayStart]
    }
    case 'last3d': {
      const end = Date.now()
      return [end - 3 * DAY_MS, end]
    }
    case 'last7d': {
      const end = Date.now()
      return [end - 7 * DAY_MS, end]
    }
    case 'all':
      return null
  }
}

function normalizeRangeValue(value: unknown): [number, number] | null {
  if (
    Array.isArray(value) &&
    value.length === 2 &&
    typeof value[0] === 'number' &&
    typeof value[1] === 'number'
  ) {
    return [value[0], value[1]]
  }
  return null
}

function normalizeSelectValue(value: unknown): string | null {
  if (value === null || value === undefined || value === '') {
    return null
  }
  return String(value)
}

function refreshAfterFilterChange() {
  void refresh({ resetPage: true })
}

function handleCustomRangeChange(value: unknown) {
  dateRange.value = normalizeRangeValue(value)
  activeQuickRange.value = null
  refreshAfterFilterChange()
}

function handleApiKeyChange(value: unknown) {
  filterForm.unknown_key = value === 'unknown'
  filterForm.api_key_description = typeof value === 'string' && value.startsWith('description:')
    ? value.slice('description:'.length)
    : null
  filterForm.api_key_hash = null
  refreshAfterFilterChange()
}

function clearExactKeyFilter() {
  filterForm.api_key_hash = null
  refreshAfterFilterChange()
}

function handleUserChange(value: unknown) {
  filterForm.unknown_user = value === 'unknown'
  filterForm.user_id = typeof value === 'number' ? value : null
  refreshAfterFilterChange()
}

function handleProviderChange(value: unknown) {
  filterForm.provider = normalizeSelectValue(value)
  refreshAfterFilterChange()
}

function handleModelChange(value: unknown) {
  filterForm.model = normalizeSelectValue(value)
  refreshAfterFilterChange()
}

function handleSourceChange(value: unknown) {
  filterForm.source_key = normalizeSelectValue(value)
  refreshAfterFilterChange()
}

function handleEndpointChange(value: unknown) {
  filterForm.endpoint = normalizeSelectValue(value)
  refreshAfterFilterChange()
}

function handleFailedChange(value: unknown) {
  filterForm.failed = value === 'success' || value === 'failed' ? value : 'all'
  refreshAfterFilterChange()
}

async function applyQuickRange(key: QuickRangeKey) {
  activeQuickRange.value = key
  dateRange.value = buildQuickRange(key)
  await refresh({ resetPage: true })
}

let queuedRefresh: RefreshOptions | null = null

function queueRefresh(options: RefreshOptions) {
  if (options.silent) {
    return
  }
  queuedRefresh = {
    resetPage: Boolean(queuedRefresh?.resetPage || options.resetPage),
    silent: false,
  }
}

async function refresh({ resetPage = false, silent = false }: RefreshOptions = {}) {
  if (isLoading.value || isAutoRefreshing.value) {
    queueRefresh({ resetPage, silent })
    return
  }
  if (resetPage) {
    page.value = 1
  }
  if (activeQuickRange.value) {
    dateRange.value = buildQuickRange(activeQuickRange.value)
  }
  if (silent) {
    isAutoRefreshing.value = true
  } else {
    isLoading.value = true
  }
  try {
    const filters = buildFilters()
    const requestIdentity = JSON.stringify([filters, page.value, pageSize.value])
    const usedServerDefaultRange = filters.start === undefined && filters.end === undefined
    const [recordsResult, optionsResult] = await Promise.allSettled([
      getUsageRecords(filters, page.value, pageSize.value),
      silent ? Promise.resolve(null) : getUsageOptions(filters),
    ])
    if (disposed || requestIdentity !== JSON.stringify([buildFilters(), page.value, pageSize.value])) return
    if (recordsResult.status === 'rejected') {
      throw recordsResult.reason
    }
    const nextRecords = recordsResult.value
    const nextOptions = optionsResult.status === 'fulfilled' ? optionsResult.value : null
    records.value = nextRecords.items
    total.value = nextRecords.total
    summary.value = nextRecords.summary
    if (!silent) {
      options.value = normalizeUsageOptions(nextOptions, nextRecords.items)
    }
    if (usedServerDefaultRange) {
      dateRange.value = [new Date(nextRecords.start).getTime(), new Date(nextRecords.end).getTime()]
    }
    void router.replace({
      query: filtersToQuery(
        usedServerDefaultRange
          ? { ...filters, start: nextRecords.start, end: nextRecords.end }
          : filters,
        activeQuickRange.value,
      ),
    })
    autoRefreshError.value = null
    lastRefreshedAt.value = new Date()
  } catch (error) {
    if (disposed || queuedRefresh) return
    const errorMessage = errorText(error, '加载明细失败', 'Failed to load records')
    if (silent) {
      autoRefreshError.value = errorMessage
    } else {
      message.error(errorMessage)
    }
  } finally {
    if (silent) {
      isAutoRefreshing.value = false
    } else {
      isLoading.value = false
    }
    const nextRefresh = queuedRefresh
    queuedRefresh = null
    if (nextRefresh && !disposed) {
      void refresh(nextRefresh)
    }
  }
}

function textOrDash(value: string | null | undefined): string {
  const normalized = value?.trim()
  return normalized || '-'
}

function userLabel(value: string | null | undefined): string {
  const normalized = value?.trim()
  if (!normalized || normalized === '未绑定') {
    return t('未知', 'Unknown')
  }
  return normalized
}

function apiKeyDescriptionLabel(value: string | null | undefined): string {
  const normalized = value?.trim()
  return !normalized || normalized === '未绑定' ? t('未知', 'Unknown') : normalized
}

function formatOutputTps(row: Pick<UsageRecordListItem, 'latency_ms' | 'output_tokens'>): string {
  if (row.output_tokens <= 0 || row.latency_ms === null || row.latency_ms <= 0) {
    return '-'
  }
  const tokensPerSecond = (row.output_tokens / row.latency_ms) * 1000
  return new Intl.NumberFormat(currentLanguage.value === 'zh' ? 'zh-CN' : 'en-US', {
    maximumFractionDigits: tokensPerSecond < 1 ? 2 : tokensPerSecond < 10 ? 1 : 0,
  }).format(tokensPerSecond)
}

function isClaudeProvider(provider: string | null | undefined): boolean {
  const normalized = provider?.trim().toLowerCase()
  return normalized === 'claude' || normalized === 'anthropic'
}

function formatCacheTokens(row: UsageRecordListItem): string {
  if (isClaudeProvider(row.provider)) {
    return t(
      `(读 ${formatInteger(row.cache_read_tokens)} / 写 ${formatInteger(row.cache_creation_tokens)})`,
      `(read ${formatInteger(row.cache_read_tokens)} / write ${formatInteger(row.cache_creation_tokens)})`,
    )
  }
  return formatInteger(row.cached_tokens)
}

function recordRowKey(row: UsageRecordListItem): number {
  return row.id
}

function handleRecordsLayoutChange(event: MediaQueryListEvent) {
  isDesktopRecordsLayout.value = event.matches
}

function pricingModeLabel(mode: UsageRecordListItem['pricing_mode']): string {
  if (mode === 'long_context') return t('长上下文', 'Long context')
  if (mode === 'fast') return 'Fast'
  if (mode === 'ultrafast') return 'Ultra Fast'
  return t('标准', 'Standard')
}

function tooltip(content: string, trigger: ReturnType<typeof h>) {
  return h(NTooltip, { trigger: 'hover' }, { trigger: () => trigger, default: () => h('div', { class: 'record-tooltip' }, content) })
}

function renderSource(row: UsageRecordListItem) {
  const key = apiKeyDescriptionLabel(row.api_key_description)
  const source = isAccountScope.value ? key : textOrDash(row.source_alias || row.source)
  return h('div', { class: 'record-source record-stack' }, [
    h('div', { class: 'record-identity', title: !isAccountScope.value && row.source_alias ? [source, row.source].filter(Boolean).join(' · ') : source }, source),
    !isAccountScope.value ? h('div', { class: 'record-key', title: key }, `API Key: ${key}`) : null,
  ])
}

function renderModel(row: UsageRecordListItem) {
  const requested = row.requested_model || row.model || '-'
  const resolved = row.resolved_model
  const response = row.response_model
  return h('div', {
    class: 'record-stack record-model',
    title: [requested, resolved, response, row.endpoint, row.request_id].filter(Boolean).join(' · '),
  }, [
    h('span', { class: 'record-model-name' }, requested),
    h('span', { class: 'record-secondary record-provider' }, [
      h(ProviderIcon, { provider: row.provider || '', size: 12, 'aria-hidden': true }),
      textOrDash(row.provider),
    ]),
    resolved && resolved !== requested ? h('span', { class: 'record-secondary' }, `→ ${resolved}`) : null,
    response && response !== (resolved || requested) ? h('span', { class: 'record-secondary' }, `↳ ${response}`) : null,
  ])
}

function renderSettings(row: UsageRecordListItem) {
  return h('div', { class: 'record-settings' }, [
    h('span', { class: 'record-field-label' }, t('思考', 'Reasoning')),
    h('span', { class: 'record-reasoning' }, textOrDash(row.reasoning_effort)),
    h('span', { class: 'record-field-label' }, t('服务', 'Tier')),
    h('span', { class: 'record-tier' }, textOrDash(row.service_tier)),
  ])
}

function renderStatus(row: UsageRecordListItem) {
  const status = h('span', { class: ['record-status', row.failed ? 'is-failed' : 'is-success'] }, [
    h('i', { class: 'record-status-dot', 'aria-hidden': 'true' }),
    `${row.failed ? t('失败', 'Failed') : t('成功', 'Success')}${row.fail_status_code ? ` ${row.fail_status_code}` : ''}`,
  ])
  return row.failed ? h(RequestFailurePopover, { key: row.id, statusCode: row.fail_status_code, summary: row.fail_summary }, { default: () => status }) : status
}

function durationText(value: number | null, firstToken = false): string {
  if (value === null || !Number.isFinite(value) || value < 0 || (firstToken && value === 0)) return '—'
  const seconds = value / 1000
  return value < 1000 ? `${Math.round(value)} ms` : `${new Intl.NumberFormat(
    currentLanguage.value === 'zh' ? 'zh-CN' : 'en-US',
    { maximumFractionDigits: seconds < 10 ? 2 : 1 },
  ).format(seconds)} s`
}

function durationTone(value: number | null, firstToken = false): string {
  if (value === null || !Number.isFinite(value) || value < 0 || (firstToken && value === 0)) return ''
  return value >= 30000 ? 'is-slow' : value >= 15000 ? 'is-moderate' : 'is-fast'
}

function renderDuration(row: UsageRecordListItem) {
  return h('div', { class: 'record-duration' }, [
    h('span', { class: 'record-field-label' }, t('首字', 'TTFT')),
    h('span', { class: ['record-duration-value', durationTone(row.ttft_ms, true)] }, durationText(row.ttft_ms, true)),
    h('span', { class: 'record-field-label' }, t('耗时', 'Total')),
    h('span', { class: ['record-duration-value', durationTone(row.latency_ms)] }, durationText(row.latency_ms)),
  ])
}

function renderTime(row: UsageRecordListItem) {
  const value = new Date(row.timestamp)
  if (!Number.isFinite(value.getTime())) return '—'
  const date = new Intl.DateTimeFormat('en-CA', {
    timeZone: 'Asia/Shanghai', year: 'numeric', month: '2-digit', day: '2-digit',
  }).format(value).split('-').join('/')
  const time = new Intl.DateTimeFormat('en-GB', {
    timeZone: 'Asia/Shanghai', hour: '2-digit', minute: '2-digit', second: '2-digit', hour12: false,
  }).format(value)
  return h('div', { class: 'record-time' }, [h('span', date), h('span', time)])
}

function renderTokenUsage(row: UsageRecordListItem) {
  const details = [
    `${t('总量', 'Total')}: ${formatInteger(row.total_tokens)}`,
    `${t('输入', 'Input')}: ${formatInteger(row.input_tokens)}`,
    `${t('输出', 'Output')}: ${formatInteger(row.output_tokens)}`,
    `${t('思考', 'Reasoning')}: ${formatInteger(row.reasoning_tokens)}`,
    `${t('缓存', 'Cache')}: ${formatCacheTokens(row)}`,
    `${t('缓存读', 'Cache read')}: ${formatInteger(row.cache_read_tokens)}`,
    `${t('缓存写', 'Cache write')}: ${formatInteger(row.cache_creation_tokens)}`,
  ].join('\n')
  return tooltip(details, h('div', { class: 'record-token-usage record-stack', tabindex: 0, title: details }, [
    h('span', { class: 'record-token-total' }, [
      formatCompact(row.total_tokens),
      row.pricing_mode !== 'standard' ? tooltip(pricingModeLabel(row.pricing_mode), h('span', {
        class: ['record-pricing-icon', `is-${row.pricing_mode}`],
        role: 'img',
        'aria-label': pricingModeLabel(row.pricing_mode),
        tabindex: 0,
      }, [h(row.pricing_mode === 'fast' || row.pricing_mode === 'ultrafast' ? Zap : Expand, { size: 13, strokeWidth: 1.9, 'aria-hidden': 'true' })])) : null,
    ]),
    h('span', { class: 'record-token-flow' }, [
      h('span', `↑ ${formatCompact(row.input_tokens)}`),
      h('span', `↓ ${formatCompact(row.output_tokens)}`),
    ]),
  ]))
}

const summaryCards = computed(() => {
  const value = summary.value
  const count = (field: 'total_records' | 'success_records' | 'failed_records' | 'total_tokens' | 'input_tokens' | 'output_tokens' | 'cached_tokens' | 'reasoning_tokens') => value ? formatCompact(value[field]) : '—'
  const percent = (numerator: number | undefined, denominator: number | undefined) =>
    numerator !== undefined && denominator && denominator > 0
      ? `${new Intl.NumberFormat(currentLanguage.value === 'zh' ? 'zh-CN' : 'en-US', { maximumFractionDigits: 1 }).format(numerator / denominator * 100)}%`
      : '—'
  return [
    { label: t('调用', 'Calls'), icon: Inbox, accent: 'var(--cpa-accent-blue)', value: count('total_records'), detail: t('当前筛选明细', 'Filtered requests') },
    { label: t('成功', 'Success'), icon: Check, accent: 'var(--cpa-success)', value: percent(value?.success_records, value?.total_records), detail: value ? t(`${formatCompact(value.success_records)} 次成功`, `${formatCompact(value.success_records)} successful`) : '—', tone: 'success' },
    { label: t('失败', 'Failed'), icon: X, accent: 'var(--cpa-danger)', value: count('failed_records'), detail: t(`失败率 ${percent(value?.failed_records, value?.total_records)}`, `Failure rate ${percent(value?.failed_records, value?.total_records)}`), tone: 'error' },
    { label: t('花费', 'Cost'), icon: DollarSign, accent: 'var(--cpa-accent-orange)', value: value ? formatUsd(value.estimated_cost_usd) : '—', detail: value?.unpriced_records ? t(`${formatCompact(value.unpriced_records)} 条未计价`, `${formatCompact(value.unpriced_records)} unpriced`) : t('已配置单价模型', 'Configured model prices') },
    { label: 'Token', icon: Binary, accent: 'var(--cpa-accent-purple)', value: count('total_tokens'), detail: t(`推理 Tokens ${count('reasoning_tokens')}`, `Reasoning tokens ${count('reasoning_tokens')}`) },
    { label: t('输入', 'Input'), icon: ArrowDownToLine, accent: 'var(--cpa-primary)', value: count('input_tokens'), detail: t(`占比 ${percent(value?.input_tokens, value?.total_tokens)}`, `Share ${percent(value?.input_tokens, value?.total_tokens)}`) },
    { label: t('输出', 'Output'), icon: ArrowUpFromLine, accent: 'var(--cpa-accent-purple)', value: count('output_tokens'), detail: t(`占比 ${percent(value?.output_tokens, value?.total_tokens)}`, `Share ${percent(value?.output_tokens, value?.total_tokens)}`) },
    { label: t('缓存', 'Cache'), icon: DatabaseZap, accent: 'var(--cpa-primary)', value: count('cached_tokens'), detail: t(`命中率 ${percent(value?.cached_tokens, value?.input_tokens)}`, `Cache hit ${percent(value?.cached_tokens, value?.input_tokens)}`) },
  ]
})

const columns = computed<DataTableColumns<UsageRecordListItem>>(() => [
  ...(!isAccountScope.value ? [{
    title: t('用户', 'User'), key: 'user', width: 120,
    render: (row: UsageRecordListItem) => h('span', { class: 'record-user', title: userLabel(row.user_label) }, userLabel(row.user_label)),
  }] : []),
  { title: t('来源 / 密钥', 'Source / Key'), key: 'source', width: 160, render: renderSource },
  { title: t('计划来源', 'Plan'), key: 'plan_id', width: 140, ellipsis: { tooltip: true }, render: row => textOrDash(row.plan_name || row.plan_id) },
  { title: t('模型', 'Model'), key: 'model', width: 180, render: renderModel },
  { title: t('推理 / 服务', 'Reasoning / Service'), key: 'settings', width: 100, render: renderSettings },
  { title: t('状态', 'Status'), key: 'failed', width: 78, align: 'center', render: renderStatus },
  { title: 'TPS', key: 'tps', width: 70, align: 'center', render: row => h('span', { class: 'record-tps' }, formatOutputTps(row)) },
  { title: t('耗时', 'Duration'), key: 'duration', width: 110, align: 'center', render: renderDuration },
  { title: t('时间', 'Time'), key: 'timestamp', width: 120, align: 'center', render: renderTime },
  { title: t('本次用量', 'Token usage'), key: 'tokens', width: 120, render: renderTokenUsage },
  { title: t('费用', 'Cost'), key: 'estimated_cost_usd', width: 80, align: 'right', render: row => h('span', {
    class: ['record-cost', { 'is-unpriced': row.unpriced }],
  }, row.unpriced ? t('未计价', 'Unpriced') : formatUsd(row.estimated_cost_usd)) },
])

let autoRefreshTimer: number | undefined

function isViewingClosedHistoricalRange(): boolean {
  if (activeQuickRange.value === 'yesterday') {
    return true
  }
  if (activeQuickRange.value !== null) {
    return false
  }
  if (!dateRange.value) {
    return false
  }
  const now = new Date()
  const todayStartMs = new Date(now.getFullYear(), now.getMonth(), now.getDate()).getTime()
  return dateRange.value[1] <= todayStartMs
}

function handleVisibilityChange() {
  if (!document.hidden && !isViewingClosedHistoricalRange()) {
    void refresh({ silent: true })
  }
}

onMounted(() => {
  desktopRecordsLayoutQuery.addEventListener('change', handleRecordsLayoutChange)
  document.addEventListener('visibilitychange', handleVisibilityChange)
  void refresh()
  autoRefreshTimer = window.setInterval(() => {
    if (!document.hidden && !isViewingClosedHistoricalRange()) {
      void refresh({ silent: true })
    }
  }, AUTO_REFRESH_INTERVAL_MS)
})

watch(() => props.scope, () => {
  records.value = []
  summary.value = null
  total.value = 0
  lastRefreshedAt.value = null
  autoRefreshError.value = null
  options.value = normalizeUsageOptions(null, [])
  void refresh({ resetPage: true })
})

onBeforeUnmount(() => {
  disposed = true
  desktopRecordsLayoutQuery.removeEventListener('change', handleRecordsLayoutChange)
  document.removeEventListener('visibilitychange', handleVisibilityChange)
  if (autoRefreshTimer !== undefined) {
    window.clearInterval(autoRefreshTimer)
  }
})
</script>

<template>
  <section class="page records-page">
    <div class="page-header">
      <div>
        <h1 class="page-title"><ListFilter :size="24" :stroke-width="1.8" aria-hidden="true" />{{ pageTitle }}</h1>
        <p class="page-subtitle">{{ pageSubtitle }}</p>
      </div>
      <div class="header-actions">
        <span class="refresh-status" :class="{ 'is-error': autoRefreshError }">
          <RefreshCw :size="12" :class="{ spinning: isAutoRefreshing }" aria-hidden="true" />
          {{ refreshStatusText }}
        </span>
      </div>
    </div>

    <section class="panel records-filter-panel">
      <div class="panel-inner filter-toolbar">
        <div class="time-row">
          <div class="quick-ranges" role="group" :aria-label="t('快捷时间范围', 'Quick time ranges')">
            <NButton
              v-for="option in quickRangeOptions"
              :key="option.key"
              class="quick-range-button"
              size="small"
              secondary
              :type="activeQuickRange === option.key ? 'primary' : 'default'"
              @click="applyQuickRange(option.key)"
            >
              <template #icon><component :is="option.icon" :size="14" :stroke-width="1.7" /></template>
              {{ option.label }}
            </NButton>
          </div>
          <NDatePicker
            :value="dateRange"
            class="range-picker"
            type="datetimerange"
            clearable
            @update:value="handleCustomRangeChange"
          />
        </div>
        <div v-if="filterForm.api_key_hash" class="exact-key-filter">
          <NButton size="small" secondary @click="clearExactKeyFilter">
            <template #icon><X :size="14" /></template>
            {{ t('指定密钥', 'Selected key') }} · {{ filterForm.api_key_hash.slice(0, 12) }}
          </NButton>
        </div>
        <div class="field-row" :class="{ 'is-account-scope': isAccountScope }">
          <NSelect
            v-if="!isAccountScope"
            :value="filterForm.unknown_user ? 'unknown' : filterForm.user_id"
            :options="selectOptions.users"
            clearable
            filterable
            :placeholder="t('用户昵称', 'User nickname')"
            @update:value="handleUserChange"
          />
          <NSelect
            :value="filterForm.unknown_key ? 'unknown' : filterForm.api_key_description === null ? null : `description:${filterForm.api_key_description}`"
            :options="selectOptions.apiKeyDescriptions"
            clearable
            filterable
            :placeholder="t('KEY 描述', 'Key description')"
            @update:value="handleApiKeyChange"
          />
          <NSelect
            :value="filterForm.provider"
            :options="selectOptions.providers"
            clearable
            filterable
            :placeholder="t('服务商', 'Provider')"
            @update:value="handleProviderChange"
          />
          <NSelect
            :value="filterForm.model"
            :options="selectOptions.models"
            clearable
            filterable
            :placeholder="t('模型', 'Model')"
            @update:value="handleModelChange"
          />
          <NSelect
            v-if="!isAccountScope"
            :value="filterForm.source_key"
            :options="selectOptions.sources"
            clearable
            filterable
            :placeholder="t('来源', 'Source')"
            @update:value="handleSourceChange"
          />
          <NSelect
            :value="filterForm.endpoint"
            :options="selectOptions.endpoints"
            clearable
            filterable
            :placeholder="t('接口', 'Endpoint')"
            @update:value="handleEndpointChange"
          />
          <div class="status-actions">
            <NSelect
              :value="filterForm.failed"
              class="status-select"
              :options="failedFilterOptions"
              @update:value="handleFailedChange"
            />
            <NButton secondary :loading="isLoading" @click="refresh({ resetPage: true })">
              <template #icon><ListFilter :size="15" :stroke-width="1.8" /></template>
              {{ t('筛选', 'Filter') }}
            </NButton>
          </div>
        </div>
      </div>
    </section>

    <section class="records-summary" :aria-label="t('筛选明细汇总', 'Filtered request summary')">
      <article
        v-for="card in summaryCards"
        :key="card.label"
        class="records-summary-card"
        :class="card.tone"
        :style="{ '--summary-accent': card.accent }"
      >
        <div class="summary-heading">
          <span class="summary-icon" aria-hidden="true"><component :is="card.icon" :size="18" :stroke-width="1.8" /></span>
          <span class="summary-label">{{ card.label }}</span>
        </div>
        <strong class="summary-value" :title="card.value">{{ card.value }}</strong>
        <span class="summary-detail" :title="card.detail">{{ card.detail }}</span>
        <svg class="summary-wave" viewBox="0 0 100 30" preserveAspectRatio="none" aria-hidden="true">
          <path d="M0,25 Q15,5 30,20 T60,10 T100,25" />
        </svg>
      </article>
    </section>

    <section class="panel table-panel records-table-panel">
      <NDataTable
        class="records-table"
        v-bind="recordsTableLayoutProps"
        remote
        virtual-scroll
        size="small"
        table-layout="fixed"
        :loading="isLoading"
        :columns="columns"
        :data="records"
        :min-row-height="RECORDS_TABLE_MIN_ROW_HEIGHT"
        :pagination="false"
        :row-key="recordRowKey"
        :scroll-x="recordsTableScrollX"
      />
      <div class="pagination-row">
        <NPagination
          v-model:page="page"
          v-model:page-size="pageSize"
          show-size-picker
          :page-sizes="[20, 50, 100, 200]"
          :item-count="total"
          @update:page="refresh()"
          @update:page-size="refresh({ resetPage: true })"
        />
      </div>
    </section>
  </section>
</template>

<style scoped>
.page-title {
  display: flex;
  align-items: center;
  gap: 10px;
}
.page-title > svg { color: var(--cpa-primary); }
.refresh-status > svg { flex-shrink: 0; }
.spinning { animation: refresh-spin 1.2s linear infinite; }
@keyframes refresh-spin { to { transform: rotate(360deg); } }
@media (prefers-reduced-motion: reduce) { .spinning { animation: none; } }

.records-summary {
  display: grid;
  grid-template-columns: repeat(8, minmax(0, 1fr));
  gap: 12px;
}
.records-summary-card {
  position: relative;
  display: flex;
  flex-direction: column;
  align-items: flex-start;
  min-width: 0;
  overflow: hidden;
  padding: 16px;
  border: 1px solid var(--cpa-border);
  border-radius: 12px;
  background: var(--cpa-surface);
}
.summary-heading {
  display: flex;
  align-items: center;
  gap: 8px;
  min-width: 0;
  margin-bottom: 12px;
}
.summary-icon {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  flex-shrink: 0;
  width: 32px;
  height: 32px;
  border-radius: 10px;
  color: var(--summary-accent);
  background: color-mix(in srgb, var(--summary-accent) 12%, transparent);
}
.summary-label {
  color: var(--cpa-text-muted);
  font-size: 12px;
  font-weight: 600;
  white-space: nowrap;
}
.summary-value {
  position: relative;
  z-index: 1;
  max-width: 100%;
  overflow: hidden;
  color: var(--cpa-text);
  font-size: clamp(21px, 1.7vw, 30px);
  font-weight: 700;
  line-height: 1.15;
  letter-spacing: -0.6px;
  font-variant-numeric: tabular-nums;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.records-summary-card.success .summary-value { color: var(--cpa-success); }
.records-summary-card.error .summary-value { color: var(--cpa-danger); }
.summary-detail {
  position: relative;
  z-index: 1;
  max-width: 100%;
  margin-top: 9px;
  overflow: hidden;
  color: var(--cpa-text-muted);
  font-size: 11px;
  font-weight: 500;
  line-height: 1.4;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.summary-wave {
  position: absolute;
  right: 8px;
  bottom: 10px;
  width: 45%;
  height: 28px;
  color: var(--summary-accent);
  opacity: 0.12;
  pointer-events: none;
}
.summary-wave path {
  fill: none;
  stroke: currentColor;
  stroke-width: 2;
  vector-effect: non-scaling-stroke;
}
.records-table-panel {
  padding: 0;
}
.records-table :deep(.n-data-table-td) {
  padding: 16px 10px;
  vertical-align: middle;
  color: var(--cpa-text);
  font-variant-numeric: tabular-nums;
}
.records-table :deep(.n-data-table-th) {
  padding: 12px 10px;
  color: var(--cpa-text-muted);
  font-size: 11px;
  font-weight: 600;
}
.records-table :deep(.record-stack) {
  display: flex;
  flex-direction: column;
  min-width: 0;
  line-height: 1.4;
}
.records-table :deep(.record-user),
.records-table :deep(.record-identity),
.records-table :deep(.record-model-name),
.records-table :deep(.record-secondary),
.records-table :deep(.record-key) {
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.records-table :deep(.record-user) {
  display: block;
  font-size: 14px;
  font-weight: 500;
}
.records-table :deep(.record-identity) {
  color: var(--cpa-text);
  font-size: 16px;
  font-weight: 500;
  letter-spacing: -0.2px;
}
.records-table :deep(.record-secondary),
.records-table :deep(.record-key) {
  color: var(--cpa-text-muted);
  font-size: 11px;
}
.records-table :deep(.record-provider) {
  display: inline-flex;
  align-items: center;
  gap: 4px;
}
.records-table :deep(.record-key) {
  font-weight: 600;
}
.records-table :deep(.record-model-name) {
  color: var(--cpa-text);
  font-family: "Cascadia Mono", "SFMono-Regular", Consolas, monospace;
  font-size: 15px;
  font-weight: 500;
  letter-spacing: -0.35px;
}
.records-table :deep(.record-token-total) {
  display: inline-flex;
  align-items: center;
  gap: 4px;
}
.records-table :deep(.record-pricing-icon) {
  display: inline-flex;
  align-items: center;
  flex-shrink: 0;
  color: var(--cpa-accent-purple);
}
.records-table :deep(.record-pricing-icon.is-fast) {
  color: var(--cpa-accent-orange);
}
.records-table :deep(.record-pricing-icon.is-ultrafast) {
  color: var(--cpa-danger);
}
.records-table :deep(.record-settings),
.records-table :deep(.record-duration) {
  display: inline-grid;
  grid-template-columns: max-content max-content;
  gap: 3px 4px;
  font-size: 12px;
  line-height: 1.3;
  white-space: nowrap;
  text-align: left;
}
.records-table :deep(.record-settings > span),
.records-table :deep(.record-duration > span) {
  font-size: 12px;
}
.records-table :deep(.record-field-label),
.records-table :deep(.record-tier) {
  color: var(--cpa-text-muted);
  font-weight: 400;
}
.records-table :deep(.record-reasoning) {
  color: var(--cpa-accent-blue);
}
.records-table :deep(.record-status) {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  font-size: 12px;
  font-weight: 600;
  white-space: nowrap;
}
.records-table :deep(.record-status-dot) {
  width: 6px;
  height: 6px;
  border-radius: 50%;
  background: currentColor;
}
.records-table :deep(.record-status.is-success),
.records-table :deep(.record-duration-value.is-fast) {
  color: var(--cpa-success);
}
.records-table :deep(.record-status.is-failed),
.records-table :deep(.record-duration-value.is-slow) {
  color: var(--cpa-danger);
}
.records-table :deep(.record-duration-value.is-moderate) {
  color: var(--cpa-accent-orange);
}
.records-table :deep(.record-duration-value) {
  font-weight: 600;
}
.records-table :deep(.record-tps) {
  white-space: nowrap;
  font-size: 16px;
  font-weight: 700;
}
.records-table :deep(.record-time) {
  display: inline-grid;
  gap: 4px;
  font-size: 12px;
  font-weight: 600;
  line-height: 1.3;
}
.records-table :deep(.record-token-total),
.records-table :deep(.record-cost) {
  font-size: 16px;
  font-weight: 400;
  white-space: nowrap;
}
.records-table :deep(.record-token-flow) {
  display: inline-flex;
  gap: 8px;
  color: var(--cpa-text-muted);
  font-size: 11px;
  line-height: 1.3;
  white-space: nowrap;
}
.records-table :deep(.record-cost.is-unpriced) {
  color: var(--cpa-text-muted);
  font-size: 12px;
}
:global(.record-tooltip) {
  max-width: min(420px, 85vw);
  white-space: pre-wrap;
  overflow-wrap: anywhere;
}
@media (max-width: 1250px) { .records-summary { grid-template-columns: repeat(4, minmax(0, 1fr)); } }
@media (max-width: 600px) { .records-summary { grid-template-columns: repeat(2, minmax(0, 1fr)); } }

.records-table-panel,
.records-table {
  min-width: 0;
}

.status-select {
  min-width: 96px;
}

.filter-toolbar {
  display: grid;
  gap: 12px;
  padding-block: 14px;
}

.time-row {
  display: grid;
  grid-template-columns: auto minmax(280px, 460px);
  gap: 12px;
  align-items: center;
  min-width: 0;
}

.field-row {
  display: grid;
  grid-template-columns: repeat(6, minmax(120px, 1fr)) auto;
  gap: 10px;
  align-items: end;
  min-width: 0;
}

.field-row.is-account-scope {
  grid-template-columns: repeat(4, minmax(120px, 1fr)) auto;
}

.range-picker {
  min-width: 0;
}

.quick-ranges {
  display: flex;
  flex-wrap: wrap;
  gap: 8px;
  min-width: 0;
}

.quick-range-button {
  flex: 0 0 auto;
  min-width: 64px;
  border-radius: 999px;
  font-weight: 750;
}

.status-actions {
  display: flex;
  gap: 8px;
  min-width: 0;
}

.status-actions :deep(.n-button) {
  min-width: 82px;
}

.pagination-row {
  display: flex;
  justify-content: flex-end;
  padding: 12px 16px;
  border: 1px solid var(--cpa-border);
  border-top: 0;
  border-radius: 0 0 var(--cpa-radius) var(--cpa-radius);
  background: var(--cpa-surface-raised);
  box-shadow: var(--cpa-shadow-hairline);
}

.header-actions {
  display: flex;
  align-items: center;
  justify-content: flex-end;
  gap: 12px;
}

.refresh-status {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  color: var(--cpa-text-muted);
  font-size: 12px;
  white-space: nowrap;
}

.refresh-status.is-error {
  color: var(--cpa-danger);
}

.records-table :deep(.v-vl),
.records-table :deep(.n-scrollbar-container) {
  overscroll-behavior: contain;
  scrollbar-gutter: stable;
}

.records-table :deep(.n-data-table-wrapper) {
  border-radius: var(--cpa-radius) var(--cpa-radius) 0 0;
}

@media (min-width: 861px) {
  .records-page {
    grid-template-areas: "header" "filters" "summary" "table";
    grid-template-rows: auto auto auto minmax(0, 1fr);
    height: calc(100dvh - 60px);
    min-height: 0;
    overflow: hidden;
  }

  .records-page > .page-header {
    grid-area: header;
  }

  .records-filter-panel {
    grid-area: filters;
  }

  .records-summary {
    grid-area: summary;
  }

  .records-table-panel {
    grid-area: table;
    display: grid;
    grid-template-rows: minmax(0, 1fr) auto;
    min-height: 0;
  }

  .records-table {
    height: 100%;
    min-height: 0;
  }

  .records-table :deep(.n-data-table-wrapper),
  .records-table :deep(.n-data-table-base-table),
  .records-table :deep(.n-data-table-base-table-body) {
    min-height: 0;
  }
}

@media (max-width: 1180px) {
  .field-row,
  .field-row.is-account-scope {
    grid-template-columns: repeat(3, minmax(0, 1fr));
  }
}

@media (max-width: 720px) {
  .field-row,
  .field-row.is-account-scope {
    grid-template-columns: repeat(2, minmax(0, 1fr));
  }

  .filter-toolbar {
    gap: 8px;
    padding-block: 10px;
  }

  .time-row {
    grid-template-columns: 1fr;
    align-items: stretch;
    gap: 8px;
  }

  .field-row,
  .field-row.is-account-scope {
    gap: 8px;
  }

  .status-actions {
    display: grid;
    grid-column: 1 / -1;
    grid-template-columns: minmax(0, 1fr) auto;
    align-items: stretch;
  }

  .status-actions :deep(.n-select) {
    min-width: 0;
  }

  .pagination-row {
    justify-content: flex-start;
    overflow-x: auto;
  }

  .header-actions {
    width: 100%;
    align-items: flex-start;
    justify-content: space-between;
  }

  .refresh-status {
    white-space: normal;
  }

}
</style>
