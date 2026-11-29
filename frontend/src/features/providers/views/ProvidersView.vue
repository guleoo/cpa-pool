<script setup lang="ts">
import { computed, onMounted, onUnmounted, ref, watch } from 'vue'
import { NAlert, NButton, NDrawer, NDrawerContent, NSelect, NTag, useDialog, useMessage } from 'naive-ui'
import { useI18n } from '@/shared/i18n'
import { RefreshCw } from 'lucide-vue-next'
import ProviderTable from '../components/ProviderTable.vue'
import ProviderToolbar from '../components/ProviderToolbar.vue'
import ProviderDetail from '../components/ProviderDetail.vue'
import ProviderEditor from '../components/ProviderEditor.vue'
import {
  deleteProvider,
  listProviders,
  probeProvider,
  providerEnablePatch,
  providerLabels,
  providerRecent,
  updateProvider,
  type ProviderConfig,
  type ProviderKind,
  type ProviderRow,
} from '../api/providersApi'

const { t, errorText } = useI18n()
const message = useMessage()
const dialog = useDialog()
const rows = ref<ProviderRow[]>([])
const recent = ref<Record<string, Record<string, unknown>>>({})
const loading = ref(false)
const error = ref('')
const recentError = ref('')
const search = ref('')
const kind = ref<ProviderKind | 'all'>('all')
const selectedModels = ref<string[]>([])
const sort = ref('priority')
const descending = ref(true)
const busy = ref(false)
const editorShow = ref(false)
const editorKind = ref<ProviderKind>('openai')
const editing = ref<ProviderRow | null>(null)
const detailId = ref<string | null>(null)
const detail = computed(
  () => rows.value.find((x) => x.id === detailId.value) ?? null,
)
interface HealthResult {
  row: ProviderRow
  keyIndex: number
  state: 'pending' | 'success' | 'failed'
  models: number
  latency: number
  error: string
}
const healthShow = ref(false)
const healthRunning = ref(false)
const healthResults = ref<HealthResult[]>([])
let timer: ReturnType<typeof setInterval> | undefined
let disposed = false
let loadGeneration = 0
let recentGeneration = 0

function modelNames(row: ProviderRow) {
  return ((row.config.models as { name: string }[]) ?? []).map((m) => m.name)
}
function label(row: ProviderRow) {
  if (row.kind === 'openai') return String(row.config.name ?? '')
  const key = String(row.config['api-key'] ?? '')
  return key
    ? key.length <= 8 ? '••••' : `${key.slice(0, 4)}••••${key.slice(-4)}`
    : String(row.config['auth-index'] ?? '—')
}
function stats(row: ProviderRow) {
  const entries =
    row.kind === 'openai'
      ? ((row.config['api-key-entries'] as ProviderConfig[]) ?? [])
      : [row.config]
  const providerName = row.kind === 'openai' ? String(row.config.name ?? '').trim().toLowerCase() : row.kind
  const provider = recent.value[providerName] ?? {}
  let success = 0
  let failed = 0
  const buckets: { success: number; failed: number; time?: string }[] = []
  const queryable = entries.filter(entry => String(entry['api-key'] ?? '').trim())
  for (const entry of queryable) {
    const key = `${String(row.config['base-url'] ?? '').trim()}|${String(entry['api-key'] ?? '').trim()}`
    const data = provider[key] as
      | { success?: number; failed?: number; recent_requests?: typeof buckets }
      | undefined
    success += Number(data?.success ?? 0)
    failed += Number(data?.failed ?? 0)
    buckets.push(...(data?.recent_requests ?? []))
  }
  const merged = new Map<
    string,
    { success: number; failed: number; time?: string }
  >()
  for (const bucket of buckets) {
    const key = bucket.time ?? ''
    const current = merged.get(key)
    if (current) {
      current.success += bucket.success
      current.failed += bucket.failed
    } else merged.set(key, { ...bucket })
  }
  return {
    success,
    failed,
    coverage: queryable.length === entries.length && entries.length > 0 ? 'full' : queryable.length ? 'partial' : 'unavailable',
    buckets: [...merged.values()].sort((a, b) =>
      String(a.time ?? '').localeCompare(String(b.time ?? '')),
    ),
  }
}
const allModels = computed(() =>
  [...new Set(rows.value.flatMap(modelNames))]
    .sort()
    .map((x) => ({ label: x, value: x })),
)
watch(rows, (configured) => {
  if (kind.value !== 'all' && !configured.some(row => row.kind === kind.value)) kind.value = 'all'
})

const filtered = computed(() =>
  rows.value
    .filter(
      (row) =>
        (kind.value === 'all' || row.kind === kind.value) &&
        (!search.value ||
          [
            providerLabels[row.kind],
            label(row),
            row.config['base-url'],
            row.config.prefix,
            ...modelNames(row),
          ]
            .join(' ')
            .toLowerCase()
            .includes(search.value.toLowerCase())) &&
        (!selectedModels.value.length ||
          selectedModels.value.some((m) => modelNames(row).includes(m))),
    )
    .sort((a, b) => {
      let diff = 0
      if (sort.value === 'name') { const name = (row: ProviderRow) => row.kind === 'openai' ? String(row.config.name ?? '') : String(row.config.prefix || row.config['base-url'] || row.config['proxy-url'] || row.config['auth-index'] || ''); diff = name(a).localeCompare(name(b)) }
      else if (sort.value === 'models')
        diff = modelNames(a).length - modelNames(b).length
      else if (sort.value === 'recent')
        diff = stats(a).buckets.reduce((sum,bucket) => sum+bucket.success,0) - stats(b).buckets.reduce((sum,bucket) => sum+bucket.success,0)
      else
        diff = Number(a.config.priority ?? 0) - Number(b.config.priority ?? 0)
      return descending.value ? -diff : diff
    }),
)
function refresh() {
  void load()
  void loadRecent()
}
async function load() {
  const generation = ++loadGeneration
  loading.value = true
  error.value = ''
  try {
    const result = await listProviders()
    if (!disposed && generation === loadGeneration) rows.value = result
  } catch (e) {
    if (!disposed && generation === loadGeneration) {
      error.value = errorText(e)
    }
  } finally {
    if (!disposed && generation === loadGeneration) loading.value = false
  }
}
async function loadRecent() {
  const generation = ++recentGeneration
  try {
    const result = await providerRecent()
    if (!disposed && generation === recentGeneration) {
      recent.value = result
      recentError.value = ''
    }
  } catch (e) {
    if (!disposed && generation === recentGeneration) {
      recentError.value = errorText(e)
    }
  }
}
function edit(row: ProviderRow | null, type?: ProviderKind) {
  if (loading.value || busy.value || error.value) return
  detailId.value = null
  editing.value = row
  editorKind.value = row?.kind ?? type ?? 'openai'
  editorShow.value = true
}
async function mutate(row: ProviderRow, patch: ProviderConfig) {
  if (busy.value || loading.value || error.value) return
  busy.value = true
  try {
    await updateProvider(row, patch)
    await load()
  } catch (e) {
    message.error(errorText(e))
  } finally {
    busy.value = false
  }
}
function remove(row: ProviderRow) {
  if (busy.value || loading.value || error.value) return
  dialog.warning({
    title: t('删除提供商', 'Delete provider'),
    content: t(`确定删除 ${label(row)}？`, `Delete ${label(row)}?`),
    positiveText: t('删除', 'Delete'),
    negativeText: t('取消', 'Cancel'),
    onPositiveClick: async () => {
      busy.value = true
      try {
        await deleteProvider(row)
        await load()
      } catch (e) {
        message.error(errorText(e))
      } finally {
        busy.value = false
      }
    },
  })
}
async function checkHealth() {
  if (healthRunning.value) return
  healthResults.value = filtered.value.flatMap((row) => {
    const keys =
      row.kind === 'openai'
        ? ((row.config['api-key-entries'] as unknown[]) ?? [])
        : []
    return Array.from({ length: Math.max(1, keys.length) }, (_, keyIndex) => ({
      row,
      keyIndex,
      state: 'pending' as const,
      models: 0,
      latency: 0,
      error: '',
    }))
  })
  healthShow.value = true
  healthRunning.value = true
  try {
    for (const result of healthResults.value) {
      if (disposed) break
      try {
        const probe = await probeProvider(
          result.row.kind,
          result.row.config,
          '',
          false,
          result.keyIndex,
        )
        if (disposed) break
        result.state = 'success'
        result.models = probe.models.length
        result.latency = probe.latency_ms
      } catch (e) {
        if (disposed) break
        result.state = 'failed'
        result.error = errorText(e)
      }
    }
  } finally {
    healthRunning.value = false
  }
}
async function applyHealth(enabled: boolean) {
  const seen = new Set<string>()
  for (const result of healthResults.value) {
    if (seen.has(result.row.id)) continue
    const results = healthResults.value.filter(
      (x) => x.row.id === result.row.id,
    )
    const success = results.some((x) => x.state === 'success')
    if (
      enabled ? !success : success || results.some((x) => x.state === 'pending')
    )
      continue
    seen.add(result.row.id)
    await mutate(result.row, providerEnablePatch(result.row, enabled))
  }
}
const page = ref(1)
const pageSize = ref(10)
const totalPages = computed(() => Math.max(1, Math.ceil(filtered.value.length / pageSize.value)))
const currentPage = computed(() => Math.min(page.value, totalPages.value))
const pagedRows = computed(() => filtered.value.slice((currentPage.value - 1) * pageSize.value, currentPage.value * pageSize.value))
const actionsDisabled = computed(() => loading.value || busy.value || !!error.value)
watch([kind, search, selectedModels, sort, descending, pageSize], () => { page.value = 1 })
onMounted(() => {
  void load()
  void loadRecent()
  timer = setInterval(() => {
    void loadRecent()
  }, 240000)
})
onUnmounted(() => {
  disposed = true
  if (timer) clearInterval(timer)
})
</script>

<template>
  <div class="providers-page">
    <header class="page-heading">
      <div>
        <h1 class="page-title"><Boxes :size="24" :stroke-width="1.8" aria-hidden="true" />{{ t('AI 提供商', 'AI providers') }}</h1>
        <p class="page-subtitle">
          {{
            t(
              '管理上游接口、模型和访问凭证',
              'Manage upstream endpoints, models and credentials',
            )
          }}
        </p>
      </div>
      <NButton :loading="loading" @click="refresh">
        <template #icon><RefreshCw :size="15" /></template>
        {{
          t('刷新', 'Refresh')
        }}
      </NButton>
    </header>
    <NAlert v-if="error" type="error" :bordered="false">{{ error }}</NAlert>
    <NAlert v-if="recentError" type="warning" :bordered="false">
      {{
        t('最近请求统计获取失败：', 'Recent request statistics unavailable: ')
      }}{{ recentError }}
    </NAlert>
    <div class="providerContent">
      <ProviderToolbar v-model:kind="kind" v-model:search="search" v-model:selected-models="selectedModels" v-model:sort="sort" v-model:descending="descending" :rows="rows" :model-names="allModels.map(model => model.value)" :disabled="actionsDisabled" :health-disabled="!filtered.length" :health-running="healthRunning" @add="type => edit(null, type)" @health="checkHealth" />
      <section class="providerTableCard">
        <ProviderTable :rows="pagedRows" :loading="loading" :disabled="actionsDisabled" :label="label" :stats="stats" @detail="row => detailId = row.id" @edit="edit" @delete="remove" @toggle="(row, enabled) => mutate(row, providerEnablePatch(row, enabled))" @priority="(row, priority) => mutate(row, { priority })" />
        <div v-if="filtered.length > 10 || pageSize !== 10" class="paginationBar"><span class="paginationInfo">{{ t(`第 ${(currentPage - 1) * pageSize + 1}–${Math.min(currentPage * pageSize, filtered.length)} 项，共 ${filtered.length} 项`, `${(currentPage - 1) * pageSize + 1}–${Math.min(currentPage * pageSize, filtered.length)} of ${filtered.length}`) }}</span><div class="paginationControls"><span class="pageSizeField">{{ t('每页','Page size') }}<NSelect v-model:value="pageSize" size="small" class="pageSizeSelect" :options="[10,20,50].map(value => ({label:String(value),value}))" /></span><NButton size="small" :disabled="currentPage <= 1" @click="page = currentPage - 1">{{ t('上一页','Previous') }}</NButton><span class="paginationInfo">{{ currentPage }} / {{ totalPages }}</span><NButton size="small" :disabled="currentPage >= totalPages" @click="page = currentPage + 1">{{ t('下一页','Next') }}</NButton></div></div>
      </section>
    </div>
    <ProviderEditor
      v-model:show="editorShow"
      :kind="editorKind"
      :row="editing"
      :disabled="loading || busy || !!error"
      @saved="load"
    />
    <ProviderDetail :row="detail" :disabled="actionsDisabled" :label="label" :stats="stats" @close="detailId = null" @edit="edit" @delete="remove" @toggle="(row, enabled) => mutate(row, providerEnablePatch(row, enabled))" @patch="mutate" />
    <NDrawer v-model:show="healthShow" width="min(740px, 100vw)">
      <NDrawerContent
        :title="t('提供商健康检查', 'Provider health check')"
        closable
      >
        <div class="health-actions">
          <NButton :loading="healthRunning" @click="checkHealth">
            {{
              t('重新检查', 'Check again')
            }}
          </NButton>
          <NButton
            :disabled="healthRunning || busy"
            @click="applyHealth(true)"
          >
            {{
              t('启用检查通过的提供商', 'Enable healthy providers')
            }}
          </NButton>
          <NButton
            :disabled="healthRunning || busy"
            @click="applyHealth(false)"
          >
            {{
              t('禁用检查失败的提供商', 'Disable failed providers')
            }}
          </NButton>
        </div>
        <div
          v-for="(result, index) in healthResults"
          :key="index"
          class="health-result"
        >
          <div>
            <strong>{{ providerLabels[result.row.kind] }} ·
              {{ label(result.row) }}</strong><small>Key #{{ result.keyIndex + 1 }}</small>
          </div>
          <NTag
            :type="
              result.state === 'success'
                ? 'success'
                : result.state === 'failed'
                  ? 'error'
                  : 'default'
            "
          >
            {{
              result.state === 'success'
                ? t('通过', 'Passed')
                : result.state === 'failed'
                  ? t('失败', 'Failed')
                  : t('等待中', 'Pending')
            }}
          </NTag>
          <span v-if="result.state === 'success'">{{ result.models }} {{ t('模型', 'models') }} ·
            {{ result.latency }} ms</span>
          <small v-if="result.error" class="failure">{{ result.error }}</small>
        </div>
      </NDrawerContent>
    </NDrawer>
  </div>
</template>

<style scoped>
.providers-page { display:grid; gap:18px; min-width:0; }
.page-heading { display:flex; align-items:center; justify-content:space-between; }
.page-title { margin:0; font-size:28px; }
.page-subtitle { margin:5px 0 0; color:var(--cpa-text-muted); }
.providerContent { display:flex; flex-direction:column; gap:16px; min-width:0; padding-bottom:16px; }
.providerTableCard { min-width:0; border:1px solid var(--cpa-border); border-radius:var(--cpa-radius); background:var(--cpa-surface); box-shadow:var(--cpa-shadow-card); }
.paginationBar { display:flex; align-items:center; justify-content:space-between; gap:16px; padding:16px; border-top:1px solid var(--cpa-border); }
.paginationInfo { font-size:12px; color:var(--cpa-text-muted); }
.paginationControls { display:flex; align-items:center; justify-content:flex-end; gap:8px; flex-wrap:wrap; }
.pageSizeField { display:inline-flex; align-items:center; gap:4px; font-size:12px; color:var(--cpa-text-muted); }
.pageSizeSelect { width:88px; }
.health-actions { display:flex; align-items:center; gap:10px; margin-bottom:20px; flex-wrap:wrap; }
.health-result { padding:14px 0; border-bottom:1px solid var(--cpa-border); display:flex; align-items:center; gap:14px; flex-wrap:wrap; }
.health-result > div { flex:1; }
.health-result small { display:block; color:var(--cpa-text-muted); margin-top:4px; }
.failure { color:var(--cpa-danger); }
@media(max-width:1440px) { .providerTableCard { border:0; background:transparent; box-shadow:none; } .paginationBar { border-top:0; padding:8px 0; } }
@media(max-width:768px) { .paginationBar { align-items:stretch; flex-direction:column; } .paginationControls { justify-content:space-between; } }
</style>
