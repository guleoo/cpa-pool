<script setup lang="ts">
import type { Component, CSSProperties } from 'vue'
import { computed, h, onBeforeUnmount, onMounted, reactive, ref, watch } from 'vue'
import {
  NAlert,
  NButton,
  NDataTable,
  NForm,
  NFormItem,
  NIcon,
  NInput,
  NInputNumber,
  NModal,
  NSelect,
  NSpace,
  NSwitch,
  NTag,
  useDialog,
  useMessage,
  type DataTableColumns,
} from 'naive-ui'
import { Database, Layers3, RefreshCw, Search, Server, Settings2 } from 'lucide-vue-next'

import {
  createModelPrice,
  deleteModelPrice,
  getLiteLLMProxySettings,
  listModelPriceCatalog,
  listModelPrices,
  syncModelPrices,
  updateLiteLLMProxySettings,
  updateModelPrice,
} from '@/features/pricing/api/pricingApi'
import type {
  LiteLLMProxySettingsPayload,
  ModelPrice,
  ModelPriceModes,
  ModelPriceCatalogResponse,
  ModelPricePayload,
  ModelPriceSyncResponse,
  ModelPriceSyncCandidate,
} from '@/shared/types/api'
import { formatDateTime, formatInteger, formatDecimal } from '@/shared/utils/format'
import { useI18n } from '@/shared/i18n'

type PriceTableLayoutProps =
  | { flexHeight: true }
  | { flexHeight: false; maxHeight: string }

type PriceRowStatus = 'missing' | 'synced' | 'manual'
type PriceStatusFilter = 'cpa' | 'missing' | 'synced' | 'manual' | 'library'
type PriceFieldName = keyof Pick<
  ModelPrice,
  | 'input_usd_per_million'
  | 'output_usd_per_million'
  | 'cache_read_usd_per_million'
  | 'cache_creation_usd_per_million'
>

interface PriceDisplayRow {
  key: string
  in_cpa: boolean
  id: string
  name: string
  owner: string | null
  suggested_provider: string
  price: ModelPrice | null
  provider: string
  model: string
  status: PriceRowStatus
}

const PRICE_TABLE_FALLBACK_MAX_HEIGHT = 'max(240px, calc(100dvh - 360px))'
const priceModalStyle: CSSProperties = { width: 'min(640px, calc(100vw - 32px))' }
const proxyModalStyle: CSSProperties = { width: 'min(460px, calc(100vw - 32px))' }
const proxyModalContentStyle: CSSProperties = { padding: '16px 22px 4px' }
const proxyModalFooterStyle: CSSProperties = { padding: '12px 22px 18px' }
const desktopPriceLayoutQuery = window.matchMedia('(min-width: 861px)')
const message = useMessage()
const dialog = useDialog()
const { errorText, serverText, t } = useI18n()
const isLoading = ref(false)
const isCatalogLoading = ref(false)
let refreshGeneration = 0
let disposed = false
const isSyncing = ref(false)
const syncResult = ref<ModelPriceSyncResponse | null>(null)
const syncResultOpen = ref(false)
const modalOpen = ref(false)
const proxyModalOpen = ref(false)
const isProxyLoading = ref(false)
const isProxySaving = ref(false)
const editingId = ref<number | null>(null)
const prices = ref<ModelPrice[]>([])
const catalog = ref<ModelPriceCatalogResponse | null>(null)
const selectedProvider = ref<string | null>(null)
const selectedStatus = ref<PriceStatusFilter | null>(null)
const searchQuery = ref('')
const isDesktopPriceLayout = ref(desktopPriceLayoutQuery.matches)
const pagination = reactive({
  page: 1,
  pageSize: 20,
  onUpdatePage: updatePricePage,
})
const longContextEnabled = ref(false)
const form = reactive<ModelPricePayload & ModelPriceModes>({
  provider: '',
  model: '',
  input_usd_per_million: 0,
  output_usd_per_million: 0,
  cache_read_usd_per_million: 0,
  cache_creation_usd_per_million: 0,
  long_context_threshold_tokens: null,
  long_context_input_usd_per_million: null,
  long_context_output_usd_per_million: null,
  long_context_cache_read_usd_per_million: null,
  long_context_cache_creation_usd_per_million: null,
  fast_enabled: false,
  fast_input_usd_per_million: null,
  fast_output_usd_per_million: null,
  fast_cache_read_usd_per_million: null,
  fast_cache_creation_usd_per_million: null,
  ultrafast_multiplier: null,
})
const proxyForm = reactive<LiteLLMProxySettingsPayload>({
  enabled: false,
  proxy_url: '',
})

const priceRows = computed<PriceDisplayRow[]>(() => {
  const rows: PriceDisplayRow[] = []
  const catalogPriceIds = new Set<number>()
  for (const model of catalog.value?.models ?? []) {
    if (model.price) {
      catalogPriceIds.add(model.price.id)
    }
    const provider = model.price?.provider || model.suggested_provider || model.owner || providerFromModelId(model.id)
    rows.push({
      key: `catalog:${model.id}`,
      in_cpa: true,
      id: model.id,
      name: model.name || model.id,
      owner: model.owner,
      suggested_provider: model.suggested_provider,
      price: model.price,
      provider,
      model: model.price?.model || model.id,
      status: model.price ? priceStatus(model.price) : 'missing',
    })
  }
  for (const price of prices.value) {
    if (catalogPriceIds.has(price.id)) {
      continue
    }
    rows.push({
      key: `price:${price.id}`,
      in_cpa: false,
      id: price.model,
      name: price.model,
      owner: null,
      suggested_provider: '',
      price,
      provider: price.provider,
      model: price.model,
      status: priceStatus(price),
    })
  }
  return rows
})

const providerOptions = computed(() =>
  [...new Set(priceRows.value.map((row) => row.provider).filter(Boolean))]
    .sort((a, b) => a.localeCompare(b))
    .map((provider) => ({ label: provider, value: provider })),
)

const liteLLMProxyHint = computed(() =>
  t(
    '依次从 models.dev、LiteLLM、OpenRouter 同步 CPA 当前可用模型；网络不通时可以启用代理。',
    'Sync currently available CPA models from models.dev, LiteLLM, then OpenRouter. Enable a proxy if needed.',
  ),
)

const statusOptions = computed<Array<{ label: string; value: PriceStatusFilter }>>(() => [
  { label: t('CPA 可用模型', 'CPA available models'), value: 'cpa' },
  { label: t('未定价', 'Unpriced'), value: 'missing' },
  { label: t('自动同步', 'Synced'), value: 'synced' },
  { label: t('手动', 'Manual'), value: 'manual' },
  { label: t('仅有价格', 'Prices only'), value: 'library' },
])

const filteredPrices = computed(() => {
  return priceRows.value.filter((row) => {
    if (selectedProvider.value && row.provider !== selectedProvider.value) {
      return false
    }
    if (selectedStatus.value && !rowMatchesStatus(row, selectedStatus.value)) {
      return false
    }
    return priceMatchesSearch(row)
  })
})

watch([selectedProvider, selectedStatus, searchQuery], () => {
  pagination.page = 1
})

function renderSearchIcon() {
  return h(NIcon, { component: Search })
}

function updatePricePage(page: number) {
  pagination.page = page
}

function normalizePriceSearch(value: string) {
  return value.trim().toLowerCase()
}

function providerFromModelId(modelId: string) {
  const separator = modelId.indexOf('/')
  return separator > 0 ? modelId.slice(0, separator) : ''
}

function priceStatus(price: ModelPrice): PriceRowStatus {
  return price.auto_synced ? 'synced' : 'manual'
}

function rowMatchesStatus(row: PriceDisplayRow, status: PriceStatusFilter) {
  switch (status) {
    case 'cpa':
      return row.in_cpa
    case 'library':
      return !row.in_cpa
    default:
      return row.status === status
  }
}

const normalizedSearchQuery = computed(() => normalizePriceSearch(searchQuery.value))

const filteredPriceCount = computed(() => filteredPrices.value.length)

const totalPriceCount = computed(() => priceRows.value.length)
const cpaModelCount = computed(() => catalog.value?.models.length ?? 0)
const unpricedModelCount = computed(
  () => catalog.value?.unpriced_models ?? priceRows.value.filter((row) => row.in_cpa && row.status === 'missing').length,
)
const syncedPriceCount = computed(() => prices.value.filter((price) => price.auto_synced).length)
const manualPriceCount = computed(() => prices.value.filter((price) => !price.auto_synced).length)
const catalogNotice = computed(() => {
  const current = catalog.value
  if (!current) {
    return ''
  }
  if (!current.has_api_keys) {
    return t('还没有本地绑定的 API Key，当前只显示已有价格库条目。', 'No local API keys are bound yet. Only existing price library entries are shown.')
  }
  if (current.queryable_api_key_count === 0) {
    return t(
      '本地 API Key 没有保存明文 Key，暂时无法查询 CPA 当前模型，只显示已有价格库条目。',
      'Local API keys do not store plaintext keys, so CPA models cannot be queried for now. Only existing price library entries are shown.',
    )
  }
  if (current.errors.length > 0) {
    const details = current.errors
      .slice(0, 3)
      .map((item) =>
        t(
          `${item.description}：${serverText(item.message, '查询失败', 'Query failed')}`,
          `${item.description}: ${serverText(item.message, '查询失败', 'Query failed')}`,
        ),
      )
      .join(t('；', '; '))
    return t(`部分 Key 查询 CPA 模型失败：${details}`, `Some keys failed to query CPA models: ${details}`)
  }
  return ''
})
const priceTableLayoutProps = computed<PriceTableLayoutProps>(() =>
  isDesktopPriceLayout.value
    ? { flexHeight: true }
    : { flexHeight: false, maxHeight: PRICE_TABLE_FALLBACK_MAX_HEIGHT },
)
const priceSaveHint = computed(() =>
  t(
    '保存后会作为手动价格，后续价格同步会保留。',
    'Saved values are kept as manual prices and preserved by later price syncs.',
  ),
)

interface PriceMetricCard {
  key: string
  label: string
  value: string
  footnote: string
  tone: 'teal' | 'blue' | 'purple' | 'orange'
  icon: Component
}

const priceMetrics = computed<PriceMetricCard[]>(() => [
  {
    key: 'models',
    label: t('CPA 模型', 'CPA models'),
    value: formatInteger(cpaModelCount.value),
    footnote: catalog.value
      ? t(
          `可查询 Key ${formatInteger(catalog.value.queryable_api_key_count)} / ${formatInteger(catalog.value.api_key_count)}`,
          `Queryable keys ${formatInteger(catalog.value.queryable_api_key_count)} / ${formatInteger(catalog.value.api_key_count)}`,
        )
      : t('等待刷新', 'Waiting for refresh'),
    tone: 'teal',
    icon: Layers3,
  },
  {
    key: 'unpriced',
    label: t('未定价', 'Unpriced'),
    value: formatInteger(unpricedModelCount.value),
    footnote: t(
      `筛选后 ${formatInteger(filteredPriceCount.value)} / ${formatInteger(totalPriceCount.value)}`,
      `Filtered ${formatInteger(filteredPriceCount.value)} / ${formatInteger(totalPriceCount.value)}`,
    ),
    tone: 'blue',
    icon: Server,
  },
  {
    key: 'synced',
    label: t('自动同步', 'Synced'),
    value: formatInteger(syncedPriceCount.value),
    footnote: t('自动维护', 'Auto maintained'),
    tone: 'purple',
    icon: RefreshCw,
  },
  {
    key: 'manual',
    label: t('手动价格', 'Manual prices'),
    value: formatInteger(manualPriceCount.value),
    footnote: t('优先保留', 'Preserved first'),
    tone: 'orange',
    icon: Database,
  },
])

function priceMatchesSearch(row: PriceDisplayRow) {
  if (!normalizedSearchQuery.value) {
    return true
  }
  return (
    row.provider.toLowerCase().includes(normalizedSearchQuery.value) ||
    row.model.toLowerCase().includes(normalizedSearchQuery.value) ||
    row.id.toLowerCase().includes(normalizedSearchQuery.value) ||
    row.name.toLowerCase().includes(normalizedSearchQuery.value) ||
    (row.owner ?? '').toLowerCase().includes(normalizedSearchQuery.value) ||
    row.suggested_provider.toLowerCase().includes(normalizedSearchQuery.value)
  )
}

function loadModeForm(price: Partial<ModelPriceModes>) {
  longContextEnabled.value = price.long_context_threshold_tokens != null
  form.long_context_threshold_tokens = price.long_context_threshold_tokens ?? null
  form.long_context_input_usd_per_million = price.long_context_input_usd_per_million ?? null
  form.long_context_output_usd_per_million = price.long_context_output_usd_per_million ?? null
  form.long_context_cache_read_usd_per_million = price.long_context_cache_read_usd_per_million ?? null
  form.long_context_cache_creation_usd_per_million = price.long_context_cache_creation_usd_per_million ?? null
  form.fast_enabled = price.fast_enabled ?? false
  form.fast_input_usd_per_million = price.fast_input_usd_per_million ?? null
  form.fast_output_usd_per_million = price.fast_output_usd_per_million ?? null
  form.fast_cache_read_usd_per_million = price.fast_cache_read_usd_per_million ?? null
  form.fast_cache_creation_usd_per_million = price.fast_cache_creation_usd_per_million ?? null
  form.ultrafast_multiplier = price.ultrafast_multiplier ?? null
}

function setLongContextEnabled(enabled: boolean) {
  longContextEnabled.value = enabled
}

function resetForm() {
  editingId.value = null
  form.provider = ''
  form.model = ''
  form.input_usd_per_million = 0
  form.output_usd_per_million = 0
  form.cache_read_usd_per_million = 0
  form.cache_creation_usd_per_million = 0
  loadModeForm({})
}

async function refresh() {
  const generation = ++refreshGeneration
  const active = () => !disposed && generation === refreshGeneration
  isLoading.value = true
  isCatalogLoading.value = true
  await Promise.all([
    listModelPrices().then((nextPrices) => {
      if (active()) prices.value = nextPrices
    }).catch((error: unknown) => {
      if (active()) message.error(errorText(error, '加载模型价格失败', 'Failed to load model prices'))
    }).finally(() => {
      if (active()) isLoading.value = false
    }),
    listModelPriceCatalog().then((nextCatalog) => {
      if (active()) catalog.value = nextCatalog
    }).catch((error: unknown) => {
      if (active()) message.error(errorText(error, '加载模型目录失败', 'Failed to load model catalog'))
    }).finally(() => {
      if (active()) isCatalogLoading.value = false
    }),
  ])
}

function openCreate(prefill: Partial<ModelPricePayload> = {}) {
  resetForm()
  form.provider = prefill.provider ?? ''
  form.model = prefill.model ?? ''
  form.input_usd_per_million = prefill.input_usd_per_million ?? 0
  form.output_usd_per_million = prefill.output_usd_per_million ?? 0
  form.cache_read_usd_per_million = prefill.cache_read_usd_per_million ?? 0
  form.cache_creation_usd_per_million = prefill.cache_creation_usd_per_million ?? 0
  loadModeForm(prefill)
  modalOpen.value = true
}

function reviewCandidate(candidate: ModelPriceSyncCandidate) {
  const exists = prices.value.some(price => price.provider.toLowerCase() === candidate.price.provider.toLowerCase() && price.model.toLowerCase() === candidate.price.model.toLowerCase())
  if (exists) {
    message.warning(t('该模型已有价格，请刷新后在价格列表中编辑。', 'This model already has a price. Refresh and edit it in the list.'))
    return
  }
  syncResultOpen.value = false
  openCreate(candidate.price)
}

function openCreateForRow(row: PriceDisplayRow) {
  openCreate({
    provider: row.provider || row.suggested_provider || row.owner || '',
    model: row.id,
  })
}

function openEdit(row: ModelPrice) {
  editingId.value = row.id
  form.provider = row.provider
  form.model = row.model
  form.input_usd_per_million = row.input_usd_per_million
  form.output_usd_per_million = row.output_usd_per_million
  form.cache_read_usd_per_million = row.cache_read_usd_per_million
  form.cache_creation_usd_per_million = row.cache_creation_usd_per_million
  loadModeForm(row)
  modalOpen.value = true
}

async function savePrice() {
  if (longContextEnabled.value && (form.long_context_threshold_tokens === null || !Number.isInteger(form.long_context_threshold_tokens) || form.long_context_threshold_tokens < 1)) {
    message.error(t('长上下文阈值必须为正整数', 'The long-context threshold must be a positive integer'))
    return
  }
  if (form.ultrafast_multiplier !== null && (!Number.isFinite(form.ultrafast_multiplier) || form.ultrafast_multiplier <= 0)) {
    message.error(t('Ultra Fast 倍率必须为大于 0 的数字', 'Ultra Fast multiplier must be a positive number'))
    return
  }
  const payload: ModelPricePayload = {
    provider: form.provider.trim(),
    model: form.model.trim(),
    input_usd_per_million: form.input_usd_per_million,
    output_usd_per_million: form.output_usd_per_million,
    cache_read_usd_per_million: form.cache_read_usd_per_million,
    cache_creation_usd_per_million: form.cache_creation_usd_per_million,
    long_context_threshold_tokens: longContextEnabled.value ? form.long_context_threshold_tokens : null,
    long_context_input_usd_per_million: longContextEnabled.value ? form.long_context_input_usd_per_million : null,
    long_context_output_usd_per_million: longContextEnabled.value ? form.long_context_output_usd_per_million : null,
    long_context_cache_read_usd_per_million: longContextEnabled.value ? form.long_context_cache_read_usd_per_million : null,
    long_context_cache_creation_usd_per_million: longContextEnabled.value ? form.long_context_cache_creation_usd_per_million : null,
    fast_enabled: form.fast_enabled,
    fast_input_usd_per_million: form.fast_enabled ? form.fast_input_usd_per_million : null,
    fast_output_usd_per_million: form.fast_enabled ? form.fast_output_usd_per_million : null,
    fast_cache_read_usd_per_million: form.fast_enabled ? form.fast_cache_read_usd_per_million : null,
    fast_cache_creation_usd_per_million: form.fast_enabled ? form.fast_cache_creation_usd_per_million : null,
    ultrafast_multiplier: form.ultrafast_multiplier,
  }
  if (!payload.provider || !payload.model) {
    message.error(t('服务商和模型不能为空', 'Provider and model are required'))
    return
  }
  try {
    if (editingId.value === null) {
      await createModelPrice(payload)
      message.success(t('模型价格已创建', 'Model price created'))
    } else {
      await updateModelPrice(editingId.value, payload)
      message.success(t('模型价格已更新', 'Model price updated'))
    }
    modalOpen.value = false
    await refresh()
  } catch (error) {
    message.error(errorText(error, '保存模型价格失败', 'Failed to save model price'))
  }
}

async function syncPrices() {
  isSyncing.value = true
  try {
    const result = await syncModelPrices()
    syncResult.value = result
    syncResultOpen.value = result.candidates.length > 0 || result.unmatched.length > 0 || result.unsupported.length > 0 || result.source_results.some(source => source.error)
    message.success(
      t(
        `同步完成：CPA 可用模型 ${result.available_models} 个，新增/更新 ${result.imported} 条，手动价格保留 ${result.skipped_manual} 个`,
        `Sync complete: ${result.available_models} CPA models, ${result.imported} prices imported, ${result.skipped_manual} manual prices preserved`,
      ),
    )
    await refresh()
  } catch (error) {
    const detail = errorText(error, '同步模型价格失败', 'Failed to sync model prices')
    message.error(t(`${detail}。${liteLLMProxyHint.value}`, `${detail}. ${liteLLMProxyHint.value}`))
  } finally {
    isSyncing.value = false
  }
}

async function openProxySettings() {
  proxyModalOpen.value = true
  isProxyLoading.value = true
  try {
    const settings = await getLiteLLMProxySettings()
    proxyForm.enabled = settings.enabled
    proxyForm.proxy_url = settings.proxy_url
  } catch (error) {
    message.error(errorText(error, '加载代理配置失败', 'Failed to load proxy settings'))
  } finally {
    isProxyLoading.value = false
  }
}

async function saveProxySettings() {
  const payload: LiteLLMProxySettingsPayload = {
    enabled: proxyForm.enabled,
    proxy_url: proxyForm.proxy_url.trim(),
  }
  if (payload.enabled && !payload.proxy_url) {
    message.error(t('启用代理时必须填写代理地址', 'Proxy URL is required when proxy is enabled'))
    return
  }
  isProxySaving.value = true
  try {
    const saved = await updateLiteLLMProxySettings(payload)
    proxyForm.enabled = saved.enabled
    proxyForm.proxy_url = saved.proxy_url
    proxyModalOpen.value = false
    message.success(t('代理配置已保存', 'Proxy settings saved'))
  } catch (error) {
    message.error(errorText(error, '保存代理配置失败', 'Failed to save proxy settings'))
  } finally {
    isProxySaving.value = false
  }
}

function confirmDelete(row: ModelPrice) {
  dialog.warning({
    title: t('删除价格', 'Delete price'),
    content: `${row.provider} / ${row.model}`,
    positiveText: t('删除', 'Delete'),
    negativeText: t('取消', 'Cancel'),
    onPositiveClick: async () => {
      await deleteModelPrice(row.id)
      message.success(t('模型价格已删除', 'Model price deleted'))
      await refresh()
    },
  })
}

function handleDesktopPriceLayoutChange(event: MediaQueryListEvent) {
  isDesktopPriceLayout.value = event.matches
}

function rowKey(row: PriceDisplayRow) {
  return row.key
}

function formatPriceValue(value: number | null | undefined) {
  return typeof value === 'number' ? formatDecimal(value) : '-'
}

function renderBillingUnitCell() {
  return h(
    'span',
    {
      style: {
        display: 'inline-flex',
        alignItems: 'center',
        minHeight: '22px',
        padding: '2px 8px',
        borderRadius: '6px',
        background: 'rgba(124, 58, 237, 0.12)',
        color: '#6d28d9',
        fontSize: '12px',
        fontWeight: '600',
        lineHeight: '1.2',
      },
    },
    t('按 Token', 'Per token'),
  )
}

function renderTokenPriceValue(row: PriceDisplayRow, field: PriceFieldName) {
  return formatPriceValue(row.price?.[field])
}

function renderModePrices(row: PriceDisplayRow) {
  const price = row.price
  if (!price) return '-'
  const badges = []
  const addBadge = (mode: 'long_context' | 'fast', label: string) => {
    const input = price[`${mode}_input_usd_per_million`] ?? price.input_usd_per_million
    const output = price[`${mode}_output_usd_per_million`] ?? price.output_usd_per_million
    const read = price[`${mode}_cache_read_usd_per_million`] ?? price.cache_read_usd_per_million
    const write = price[`${mode}_cache_creation_usd_per_million`] ?? price.cache_creation_usd_per_million
    const title = t(`输入 / 输出 / 缓存读 / 缓存写 ($/MTok)：${formatDecimal(input)} / ${formatDecimal(output)} / ${formatDecimal(read)} / ${formatDecimal(write)}`, `Input / output / cache read / cache write ($/MTok): ${formatDecimal(input)} / ${formatDecimal(output)} / ${formatDecimal(read)} / ${formatDecimal(write)}`)
    return h('span', { class: 'mode-price-badge', title }, [h('strong', label), h('small', `${formatDecimal(input)} / ${formatDecimal(output)}`)])
  }
  if (price.long_context_threshold_tokens !== null) badges.push(addBadge('long_context', `>${formatInteger(price.long_context_threshold_tokens)}`))
  if (price.fast_enabled) badges.push(addBadge('fast', 'Fast / priority'))
  if (price.ultrafast_multiplier != null && price.ultrafast_multiplier > 0) {
    const mult = price.ultrafast_multiplier
    const input = price.input_usd_per_million * mult
    const output = price.output_usd_per_million * mult
    const read = price.cache_read_usd_per_million * mult
    const write = price.cache_creation_usd_per_million * mult
    const title = t(
      `Ultra Fast (${mult}×) 输入 / 输出 / 缓存读 / 缓存写 ($/MTok)：${formatDecimal(input)} / ${formatDecimal(output)} / ${formatDecimal(read)} / ${formatDecimal(write)}`,
      `Ultra Fast (${mult}×) Input / output / cache read / cache write ($/MTok): ${formatDecimal(input)} / ${formatDecimal(output)} / ${formatDecimal(read)} / ${formatDecimal(write)}`,
    )
    badges.push(h('span', { class: 'mode-price-badge', title }, [h('strong', `Ultra Fast ${mult}×`), h('small', `${formatDecimal(input)} / ${formatDecimal(output)}`)]))
  }
  return badges.length ? h('div', { class: 'mode-price-list' }, badges) : '-'
}

function renderModelCell(row: PriceDisplayRow) {
  return h('div', { class: 'model-cell' }, [
    h('div', { class: 'model-title-row' }, [
      h('span', { class: 'model-name' }, row.id),
      row.in_cpa
        ? h(
            NTag,
            {
              class: 'model-availability-tag',
              size: 'small',
              type: 'success',
              bordered: false,
              style: { marginLeft: '16px' },
            },
            { default: () => t('CPA 可用模型', 'CPA available model') },
          )
        : null,
    ]),
    row.name && row.name !== row.id ? h('div', { class: 'model-sub' }, row.name) : null,
  ])
}

function renderProviderCell(row: PriceDisplayRow) {
  return h('div', { class: 'provider-cell' }, [
    h('div', { class: 'provider-main' }, row.provider || '-'),
    row.owner && row.owner !== row.provider
      ? h('div', { class: 'model-sub' }, t('所有者', 'Owner') + `: ${row.owner}`)
      : null,
  ])
}

function renderStatusCell(row: PriceDisplayRow) {
  const label = row.status === 'missing' ? t('未定价', 'Unpriced') : row.status === 'synced' ? (row.price?.source || t('自动同步', 'Synced')) : t('手动', 'Manual')
  const type = row.status === 'missing' ? 'warning' : row.status === 'synced' ? 'info' : 'default'
  return h(
    NTag,
    { size: 'small', type, bordered: false },
    { default: () => label },
  )
}

const columns = computed<DataTableColumns<PriceDisplayRow>>(() => [
  {
    title: t('模型', 'Model'),
    key: 'id',
    width: 380,
    ellipsis: { tooltip: true },
    render: renderModelCell,
  },
  {
    title: t('服务商', 'Provider'),
    key: 'provider',
    width: 160,
    ellipsis: { tooltip: true },
    render: renderProviderCell,
  },
  {
    title: t('定价', 'Pricing'),
    key: 'status',
    width: 96,
    render: renderStatusCell,
  },
  {
    title: t('计费方式', 'Billing'),
    key: 'billing_unit',
    width: 100,
    render: renderBillingUnitCell,
  },
  {
    title: t('输入 ($/MTok)', 'Input ($/MTok)'),
    key: 'input_usd_per_million',
    width: 125,
    render: (row) => renderTokenPriceValue(row, 'input_usd_per_million'),
  },
  {
    title: t('输出 ($/MTok)', 'Output ($/MTok)'),
    key: 'output_usd_per_million',
    width: 125,
    render: (row) => renderTokenPriceValue(row, 'output_usd_per_million'),
  },
  {
    title: t('缓存读 ($/MTok)', 'Cache read ($/MTok)'),
    key: 'cache_read_usd_per_million',
    width: 125,
    render: (row) => renderTokenPriceValue(row, 'cache_read_usd_per_million'),
  },
  {
    title: t('缓存写 ($/MTok)', 'Cache write ($/MTok)'),
    key: 'cache_creation_usd_per_million',
    width: 125,
    render: (row) => renderTokenPriceValue(row, 'cache_creation_usd_per_million'),
  },
  {
    title: t('模式价格', 'Mode prices'),
    key: 'mode_prices',
    width: 170,
    render: renderModePrices,
  },
  {
    title: t('更新', 'Updated'),
    key: 'updated_at',
    width: 140,
    render: (row) => (row.price ? formatDateTime(row.price.updated_at) : '-'),
  },
  {
    title: '',
    key: 'actions',
    width: 132,
    fixed: 'right',
    render: (row) =>
      h(
        NSpace,
        { size: 4 },
        {
          default: () => [
            row.price
              ? h(
                  NButton,
                  { size: 'small', quaternary: true, onClick: () => openEdit(row.price as ModelPrice) },
                  { default: () => t('改价', 'Edit') },
                )
              : h(
                  NButton,
                  { size: 'small', type: 'primary', secondary: true, onClick: () => openCreateForRow(row) },
                  { default: () => t('设价', 'Set price') },
                ),
            row.price
              ? h(
                  NButton,
                  { size: 'small', quaternary: true, type: 'error', onClick: () => confirmDelete(row.price as ModelPrice) },
                  { default: () => t('删除', 'Delete') },
                )
              : null,
          ],
        },
      ),
  },
])

onMounted(() => {
  desktopPriceLayoutQuery.addEventListener('change', handleDesktopPriceLayoutChange)
  void refresh()
})

onBeforeUnmount(() => {
  disposed = true
  desktopPriceLayoutQuery.removeEventListener('change', handleDesktopPriceLayoutChange)
})
</script>

<template>
  <section class="page price-page">
    <div class="page-header">
      <div>
        <h1 class="page-title">{{ t('模型价格', 'Model prices') }}</h1>
        <p class="page-subtitle">
          {{ t('价格单位为 USD / 百万 Token', 'Prices are in USD per million tokens.') }}
        </p>
      </div>
      <NSpace>
        <NButton secondary :loading="isSyncing" @click="syncPrices">
          <template #icon>
            <NIcon :component="RefreshCw" />
          </template>
          {{ t('同步价格', 'Sync prices') }}
        </NButton>
        <NButton v-if="syncResult" secondary @click="syncResultOpen = true">{{ t('同步结果', 'Sync results') }}</NButton>
        <NButton secondary :disabled="isSyncing" @click="openProxySettings">
          <template #icon>
            <NIcon :component="Settings2" />
          </template>
          {{ t('代理配置', 'Proxy settings') }}
        </NButton>
        <NButton type="primary" @click="() => openCreate()">{{ t('新增价格', 'Add price') }}</NButton>
      </NSpace>
    </div>

    <div class="metric-grid price-metrics">
      <div v-for="metric in priceMetrics" :key="metric.key" class="metric-card" :class="`is-${metric.tone}`">
        <div class="metric-icon" aria-hidden="true">
          <component :is="metric.icon" :size="20" :stroke-width="2.2" />
        </div>
        <div class="metric-label">{{ metric.label }}</div>
        <div class="metric-value">{{ metric.value }}</div>
        <div class="metric-footnote">{{ metric.footnote }}</div>
      </div>
    </div>

    <section class="panel table-panel price-table-panel" :aria-busy="isLoading || isCatalogLoading">
      <div class="price-table-top">
        <NAlert v-if="catalogNotice" class="price-alert" type="warning" :show-icon="false">
          {{ catalogNotice }}
        </NAlert>
        <div class="table-toolbar">
          <NSpace class="price-toolbar-layout" justify="space-between" align="center">
            <NSpace class="price-filters" align="center" :size="8">
              <span class="filter-label">{{ t('服务商', 'Provider') }}</span>
              <NSelect
                v-model:value="selectedProvider"
                class="provider-filter"
                :options="providerOptions"
                clearable
                filterable
                :placeholder="t('全部服务商', 'All providers')"
              />
              <NSelect
                v-model:value="selectedStatus"
                class="status-filter"
                :options="statusOptions"
                clearable
                :placeholder="t('全部状态', 'All statuses')"
              />
              <NInput
                v-model:value="searchQuery"
                class="price-search"
                clearable
                :placeholder="t('搜索模型或服务商', 'Search models or providers')"
                :render-prefix="renderSearchIcon"
              />
            </NSpace>
            <span class="result-count">
              {{ t(`共 ${filteredPriceCount} / ${totalPriceCount} 条`, `${filteredPriceCount} / ${totalPriceCount} items`) }}
            </span>
          </NSpace>
        </div>
      </div>
      <NDataTable
        class="price-table"
        v-bind="priceTableLayoutProps"
        size="small"
        :loading="isLoading"
        :columns="columns"
        :data="filteredPrices"
        :pagination="pagination"
        :row-key="rowKey"
        :scroll-x="1680"
      />
    </section>

    <NModal
      v-model:show="modalOpen"
      preset="card"
      :title="editingId === null ? t('新增价格', 'Add price') : t('编辑价格', 'Edit price')"
      :style="priceModalStyle"
      class="price-modal"
    >
      <NForm :model="form" label-placement="top">
        <div class="form-grid">
          <NFormItem :label="t('服务商', 'Provider')">
            <NInput v-model:value="form.provider" />
          </NFormItem>
          <NFormItem :label="t('模型', 'Model')">
            <NInput v-model:value="form.model" />
          </NFormItem>
        </div>
        <section class="mode-editor-section">
          <h3>{{ t('基础价格 ($/MTok)', 'Base prices ($/MTok)') }}</h3>
          <div class="form-grid">
            <NFormItem :label="t('输入价格 ($/MTok)', 'Input price ($/MTok)')">
              <NInputNumber v-model:value="form.input_usd_per_million" :min="0" />
            </NFormItem>
            <NFormItem :label="t('输出价格 ($/MTok)', 'Output price ($/MTok)')">
              <NInputNumber v-model:value="form.output_usd_per_million" :min="0" />
            </NFormItem>
            <NFormItem :label="t('缓存读价格 ($/MTok)', 'Cache read price ($/MTok)')">
              <NInputNumber v-model:value="form.cache_read_usd_per_million" :min="0" />
            </NFormItem>
            <NFormItem :label="t('缓存写价格 ($/MTok)', 'Cache write price ($/MTok)')">
              <NInputNumber v-model:value="form.cache_creation_usd_per_million" :min="0" />
            </NFormItem>
          </div>
        </section>
        <section class="mode-editor-section">
          <div class="mode-editor-heading">
            <h3>{{ t('长上下文', 'Long context') }}</h3>
            <NSwitch :value="longContextEnabled" @update:value="setLongContextEnabled" />
          </div>
          <p class="mode-editor-help">{{ t('输入 Token 严格超过阈值时，整次请求使用本组价格；优先于 Fast，不叠加。', 'When input tokens strictly exceed the threshold, this group prices the whole request. It takes precedence over Fast and does not stack.') }}</p>
          <div v-if="longContextEnabled" class="form-grid">
            <NFormItem :label="t('输入 Token 阈值', 'Input token threshold')">
              <NInputNumber v-model:value="form.long_context_threshold_tokens" :min="1" :precision="0" />
            </NFormItem>
            <NFormItem :label="t('输入 ($/MTok)', 'Input ($/MTok)')">
              <NInputNumber v-model:value="form.long_context_input_usd_per_million" :min="0" :placeholder="t('继承基础价格', 'Inherit base price')" clearable />
            </NFormItem>
            <NFormItem :label="t('输出 ($/MTok)', 'Output ($/MTok)')">
              <NInputNumber v-model:value="form.long_context_output_usd_per_million" :min="0" :placeholder="t('继承基础价格', 'Inherit base price')" clearable />
            </NFormItem>
            <NFormItem :label="t('缓存读 ($/MTok)', 'Cache read ($/MTok)')">
              <NInputNumber v-model:value="form.long_context_cache_read_usd_per_million" :min="0" :placeholder="t('继承基础价格', 'Inherit base price')" clearable />
            </NFormItem>
            <NFormItem :label="t('缓存写 ($/MTok)', 'Cache write ($/MTok)')">
              <NInputNumber v-model:value="form.long_context_cache_creation_usd_per_million" :min="0" :placeholder="t('继承基础价格', 'Inherit base price')" clearable />
            </NFormItem>
          </div>
          <p class="mode-editor-help">{{ t('留空继承基础价格；0 表示免费。', 'Leave blank to inherit the base price; zero means free.') }}</p>
        </section>
        <section class="mode-editor-section">
          <div class="mode-editor-heading">
            <h3>{{ t('Fast 模式', 'Fast mode') }}</h3>
            <NSwitch v-model:value="form.fast_enabled" />
          </div>
          <p class="mode-editor-help">{{ t('匹配 service_tier 为 fast 或 priority 的请求。', 'Matches requests with service_tier fast or priority.') }}</p>
          <div v-if="form.fast_enabled" class="form-grid">
            <NFormItem :label="t('输入 ($/MTok)', 'Input ($/MTok)')">
              <NInputNumber v-model:value="form.fast_input_usd_per_million" :min="0" :placeholder="t('继承基础价格', 'Inherit base price')" clearable />
            </NFormItem>
            <NFormItem :label="t('输出 ($/MTok)', 'Output ($/MTok)')">
              <NInputNumber v-model:value="form.fast_output_usd_per_million" :min="0" :placeholder="t('继承基础价格', 'Inherit base price')" clearable />
            </NFormItem>
            <NFormItem :label="t('缓存读 ($/MTok)', 'Cache read ($/MTok)')">
              <NInputNumber v-model:value="form.fast_cache_read_usd_per_million" :min="0" :placeholder="t('继承基础价格', 'Inherit base price')" clearable />
            </NFormItem>
            <NFormItem :label="t('缓存写 ($/MTok)', 'Cache write ($/MTok)')">
              <NInputNumber v-model:value="form.fast_cache_creation_usd_per_million" :min="0" :placeholder="t('继承基础价格', 'Inherit base price')" clearable />
            </NFormItem>
          </div>
          <p class="mode-editor-help">{{ t('留空继承基础价格；0 表示免费。', 'Leave blank to inherit the base price; zero means free.') }}</p>
        </section>
        <section class="mode-editor-section">
          <div class="mode-editor-heading">
            <h3>{{ t('Ultra Fast 倍率', 'Ultra Fast multiplier') }}</h3>
          </div>
          <p class="mode-editor-help">
            {{
              t(
                '匹配 service_tier 为 ultrafast 的请求。留空时沿用模型内置倍率：GPT-6.2 Sol / Astra 在太平洋时间 2027 年 3 月 1 日前为 3×、之后为 6×，GPT-6 Astra 与 GPT-6.1 Sol 为 6×，其余为 2×。填写后固定按该倍率计费，不受 Fast 价格影响。',
                'Matches requests with service_tier ultrafast. Leave blank to use the built-in model multiplier: 3× before Mar 1, 2027 00:00 PT and 6× after for GPT-6.2 Sol/Astra, 6× for GPT-6 Astra and GPT-6.1 Sol, and 2× otherwise. When set, overrides the built-in schedule independently of Fast.',
              )
            }}
          </p>
          <div class="form-grid">
            <NFormItem :label="t('Ultra Fast 倍率', 'Ultra Fast multiplier')">
              <NInputNumber
                v-model:value="form.ultrafast_multiplier"
                :min="0.000001"
                :step="0.5"
                :placeholder="t('模型默认', 'Model default')"
                clearable
              />
            </NFormItem>
          </div>
        </section>
      </NForm>
      <p class="price-save-hint">{{ priceSaveHint }}</p>
      <template #footer>
        <NSpace justify="end">
          <NButton @click="modalOpen = false">{{ t('取消', 'Cancel') }}</NButton>
          <NButton type="primary" @click="savePrice">{{ t('保存', 'Save') }}</NButton>
        </NSpace>
      </template>
    </NModal>

    <NModal v-model:show="syncResultOpen" preset="card" :title="t('价格同步结果', 'Price sync results')" style="width: min(920px, calc(100vw - 32px)); max-height: 88vh" :content-style="{ maxHeight: '72vh', overflowY: 'auto' }">
      <div v-if="syncResult" class="sync-results">
        <div class="sync-overview">
          <NTag :bordered="false">{{ t('CPA 可用', 'CPA available') }} {{ syncResult.available_models }}</NTag>
          <NTag type="success" :bordered="false">{{ t('新增/更新', 'Imported') }} {{ syncResult.imported }}</NTag>
          <NTag :bordered="false">{{ t('保留手动', 'Manual preserved') }} {{ syncResult.skipped_manual }}</NTag>
        </div>
        <div v-for="source in syncResult.source_results" :key="source.source" class="sync-source">
          <NTag :type="source.error ? 'warning' : 'success'" size="small">{{ source.source }}</NTag>
          <span>{{ source.error || t(`已读取 ${source.models} 个模型`, `${source.models} models loaded`) }}</span>
        </div>
        <section v-for="group in syncResult.candidates" :key="group.model" class="sync-candidate-group">
          <h3>{{ group.model }} <NTag size="small" type="warning">{{ t('待确认', 'Needs confirmation') }}</NTag></h3>
          <div v-for="candidate in group.candidates" :key="candidate.source + candidate.source_model" class="sync-candidate">
            <div class="sync-candidate-head"><strong>{{ candidate.source_model }}</strong><NTag size="small">{{ candidate.source }}</NTag></div>
            <div class="sync-candidate-rates">
              <span>{{ t('输入', 'Input') }} ${{ formatPriceValue(candidate.price.input_usd_per_million) }}</span>
              <span>{{ t('输出', 'Output') }} ${{ formatPriceValue(candidate.price.output_usd_per_million) }}</span>
              <span>{{ t('缓存读', 'Cache read') }} ${{ formatPriceValue(candidate.price.cache_read_usd_per_million) }}</span>
              <span>{{ t('缓存写', 'Cache write') }} ${{ formatPriceValue(candidate.price.cache_creation_usd_per_million) }}</span>
            </div>
            <div class="sync-candidate-foot"><span>{{ candidate.reason }} · {{ Math.round(candidate.score * 100) }}%</span><NButton size="small" secondary @click="reviewCandidate(candidate)">{{ t('使用并检查价格', 'Review this price') }}</NButton></div>
          </div>
        </section>
        <div v-if="syncResult.unmatched.length" class="sync-message"><strong>{{ t('未匹配', 'Unmatched') }}</strong><span>{{ syncResult.unmatched.join('、') }}</span></div>
        <div v-for="item in syncResult.unsupported" :key="item.model" class="sync-message"><strong>{{ item.model }}</strong><span>{{ item.reason }}</span></div>
      </div>
    </NModal>

    <NModal
      v-model:show="proxyModalOpen"
      preset="card"
      :title="t('价格同步代理配置', 'Price sync proxy settings')"
      :style="proxyModalStyle"
      :content-style="proxyModalContentStyle"
      :footer-style="proxyModalFooterStyle"
      class="proxy-modal"
    >
      <NForm :model="proxyForm" label-placement="top">
        <div class="proxy-form">
          <p class="proxy-hint">{{ liteLLMProxyHint }}</p>
          <div class="proxy-switch-row">
            <span class="proxy-switch-label">{{ t('使用代理', 'Use proxy') }}</span>
            <NSwitch
              v-model:value="proxyForm.enabled"
              :disabled="isProxyLoading || isProxySaving"
              :aria-label="t('使用代理', 'Use proxy')"
            />
          </div>
          <NFormItem :label="t('代理地址', 'Proxy URL')">
            <NInput
              v-model:value="proxyForm.proxy_url"
              :disabled="!proxyForm.enabled || isProxyLoading || isProxySaving"
              :placeholder="t('http://127.0.0.1:7890 或 socks5://127.0.0.1:1080', 'http://127.0.0.1:7890 or socks5://127.0.0.1:1080')"
            />
          </NFormItem>
        </div>
      </NForm>
      <template #footer>
        <NSpace justify="end">
          <NButton :disabled="isProxySaving" @click="proxyModalOpen = false">{{ t('取消', 'Cancel') }}</NButton>
          <NButton type="primary" :loading="isProxySaving" @click="saveProxySettings">{{ t('保存', 'Save') }}</NButton>
        </NSpace>
      </template>
    </NModal>
  </section>
</template>

<style scoped>
.sync-results { display: grid; gap: 16px; }
.sync-overview, .sync-candidate-head { display: flex; align-items: center; flex-wrap: wrap; gap: 8px; }
.sync-source { display: flex; align-items: flex-start; gap: 10px; color: var(--cpa-text-muted); font-size: 13px; }
.sync-candidate-group h3 { display: flex; align-items: center; gap: 8px; margin: 0 0 10px; font-size: 14px; }
.sync-candidate { display: grid; gap: 12px; padding: 14px; margin-top: 8px; border: 1px solid var(--cpa-border); border-radius: 12px; }
.sync-candidate-head strong { overflow-wrap: anywhere; }
.sync-candidate-rates { display: grid; grid-template-columns: repeat(2,minmax(0,1fr)); gap: 8px; font-size: 13px; }
.sync-candidate-foot { display: flex; align-items: center; justify-content: space-between; gap: 8px; font-size: 12px; color: var(--cpa-text-muted); }
.sync-message { display: grid; gap: 6px; font-size: 13px; overflow-wrap: anywhere; }

.mode-editor-section { margin-top: 16px; padding-top: 12px; border-top: 1px solid var(--cpa-border); }
.mode-editor-section h3 { margin: 0 0 10px; font-size: 14px; }
.mode-editor-heading { display: flex; align-items: center; justify-content: space-between; }
.mode-editor-help { margin: 0 0 10px; color: var(--cpa-text-muted); font-size: 12px; }
:global(.mode-price-list) { display: flex; flex-wrap: wrap; gap: 4px; }
:global(.mode-price-badge) { display: inline-flex; flex-direction: column; padding: 3px 7px; border-radius: 5px; background: var(--cpa-surface-muted); font-size: 11px; }

.price-modal {
  width: min(640px, calc(100vw - 24px));
}

.proxy-modal {
  width: min(520px, calc(100vw - 24px));
}

.form-grid {
  display: grid;
  grid-template-columns: repeat(2, minmax(0, 1fr));
  gap: 8px 12px;
}

.proxy-form {
  display: grid;
  gap: 14px;
}

.proxy-hint {
  margin: 0;
  padding: 10px 12px;
  border: 1px solid rgba(8, 145, 178, 0.22);
  border-radius: var(--cpa-radius);
  background: rgba(8, 145, 178, 0.08);
  color: var(--cpa-text-muted);
  font-size: 13px;
  line-height: 1.55;
}

.proxy-switch-row {
  display: flex;
  align-items: center;
  justify-content: space-between;
  min-height: 34px;
  padding: 8px 10px;
  border: 1px solid var(--cpa-border);
  border-radius: var(--cpa-radius);
  background: var(--cpa-surface-raised);
}

.proxy-switch-label {
  color: var(--cpa-text);
  font-size: 14px;
  font-weight: 600;
}

.proxy-form :deep(.n-form-item) {
  margin-bottom: 0;
}

.price-metrics {
  grid-template-columns: repeat(4, minmax(150px, 1fr));
}

.price-alert {
  border-radius: var(--cpa-radius);
}

.price-table-panel,
.price-table {
  min-width: 0;
  min-height: 0;
}

.price-table-panel {
  overflow: hidden;
}

.price-table-top {
  display: grid;
  gap: 8px;
}

.table-toolbar {
  padding: 14px 16px;
  border: 1px solid var(--cpa-border);
  border-bottom: 0;
  border-radius: var(--cpa-radius) var(--cpa-radius) 0 0;
  background: var(--cpa-surface-raised);
  box-shadow: var(--cpa-shadow-hairline);
}

.price-toolbar-layout {
  width: 100%;
  min-width: 0;
}

.price-table :deep(.n-data-table-wrapper) {
  border-radius: 0 0 var(--cpa-radius) var(--cpa-radius);
}

.filter-label,
.result-count {
  color: var(--cpa-text-muted);
  font-size: 13px;
  white-space: nowrap;
}

.provider-filter {
  width: 220px;
}

.status-filter {
  width: 150px;
}

.price-filters {
  min-width: 0;
  max-width: 100%;
}

.price-search {
  width: 280px;
}

.model-cell,
.provider-cell {
  min-width: 0;
}

.model-title-row {
  display: flex;
  align-items: center;
  gap: 0;
  min-width: 0;
}

.model-availability-tag {
  flex: 0 0 auto;
  margin-left: 2px;
}

.model-name,
.provider-main {
  min-width: 0;
  overflow: hidden;
  color: var(--cpa-text);
  font-weight: 600;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.model-sub {
  margin-top: 2px;
  overflow: hidden;
  color: var(--cpa-text-muted);
  font-size: 12px;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.price-save-hint {
  margin: 4px 0 0;
  color: var(--cpa-text-muted);
  font-size: 13px;
}

@media (min-width: 861px) {
  .price-page {
    grid-template-rows: auto auto minmax(0, 1fr);
    height: calc(100dvh - 60px);
    min-height: 0;
    overflow: hidden;
  }

  .price-table-panel {
    display: grid;
    grid-template-rows: auto minmax(0, 1fr);
    min-height: 0;
  }

  .price-table {
    height: 100%;
    min-height: 0;
  }

  .price-table :deep(.n-data-table-wrapper),
  .price-table :deep(.n-data-table-base-table),
  .price-table :deep(.n-data-table-base-table-body) {
    min-height: 0;
  }
}

@media (max-width: 980px) {
  .table-toolbar {
    padding: 12px;
  }

  .provider-filter {
    width: min(200px, calc(100vw - 32px));
  }

  .status-filter {
    width: min(160px, calc(100vw - 32px));
  }

  .price-search {
    width: min(240px, calc(100vw - 32px));
  }
}

@media (max-width: 620px) {
  .price-metrics {
    grid-template-columns: repeat(2, minmax(0, 1fr));
  }

  .form-grid {
    grid-template-columns: 1fr;
  }

  .price-toolbar-layout {
    display: grid !important;
    gap: 8px !important;
  }

  .price-filters {
    display: grid !important;
    grid-template-columns: repeat(2, minmax(0, 1fr));
    gap: 8px !important;
    width: 100%;
  }

  .filter-label {
    display: none;
  }

  .provider-filter,
  .status-filter,
  .price-search {
    width: 100%;
  }

  .result-count {
    justify-self: start;
  }
}
</style>
