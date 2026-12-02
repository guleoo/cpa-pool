<script setup lang="ts">
import { computed, defineAsyncComponent, nextTick, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { onBeforeRouteLeave } from 'vue-router'
import {
  NButton,
  NCard,
  NCheckbox,
  NDrawer,
  NDrawerContent,
  NEmpty,
  NInput,
  NInputNumber,
  NModal,
  NPagination,
  NSelect,
  NSpace,
  NSpin,
  NTabPane,
  NTabs,
  useDialog,
  useMessage,
} from 'naive-ui'
import {
  actOnCredentials,
  getAutoResetState,
  importCredential,
  listCredentials,
  type Credential,
  type CredentialQuota,
  type CredentialModels,
} from '../api/credentialsApi'
const AccountOverviewTab = defineAsyncComponent(() => import('../components/accountDetail/AccountOverviewTab.vue'))
const AccountQuotaTab = defineAsyncComponent(() => import('../components/accountDetail/AccountQuotaTab.vue'))
const AutoResetModal = defineAsyncComponent(() => import('../components/AutoResetModal.vue'))
import { buildAccountDetailViewModel } from '../model/accountDetailViewModel'
import { credentialHealth } from '../model/credentialHealth'
const AccountModelsTab = defineAsyncComponent(() => import('../components/accountDetail/AccountModelsTab.vue'))
import { useCredentialConfiguration } from '../model/useCredentialConfiguration'
import { supportsCredentialWebsockets } from '../model/configurationDraft'
const CredentialConfiguration = defineAsyncComponent(() => import('../components/CredentialConfiguration.vue'))
import { isCodexCredential } from '../model/accountSubscriptionPresentation'
import { maskQuotaAccountText } from '../model/maskQuotaAccountText'
import CredentialItem from '../components/CredentialItem.vue'
import ProviderIcon from '@/shared/components/ProviderIcon.vue'
import {
  RefreshCw,
  FileJson,
  Upload,
  Table2,
  LayoutGrid,
  Layers,
  Search,
  ListFilter,
  Users,
  CircleCheck,
  ShieldAlert,
  Gauge,
  Ban,
  CircleHelp,
  Sparkles,
} from 'lucide-vue-next'
import { useI18n } from '@/shared/i18n'
import { formatDateTime } from '@/shared/utils/format'
const { t } = useI18n()
const message = useMessage()
const dialog = useDialog()
const loading = ref(false)
const busy = ref(false)
const items = ref<Credential[]>([])
const usageFrom = ref('')
const usageIncomplete = ref(true)
const search = ref('')
const platform = ref('all')
const status = ref<string | null>(null)
const plan = ref<string | null>(null)
const quotaFilter = ref<string | null>(null)
const sort = ref('default')
const page = ref(1)
const pageSize = ref(20)
function readPreference(key: string, fallback: string) {
  try {
    return localStorage.getItem(key) ?? fallback
  } catch {
    return fallback
  }
}
const storedMode = readPreference(
  'cpa-helper-next-credentials-layout',
  window.matchMedia('(max-width:720px)').matches ? 'grid' : 'table',
)
const mode = ref(storedMode === 'grid' ? 'grid' : 'table')
const masked = ref(
  readPreference('cpa-helper-next-credentials-display', 'masked') !== 'full',
)
watch(mode, (value) => {
  try {
    localStorage.setItem('cpa-helper-next-credentials-layout', value)
  } catch {
    /* Private browsing may reject writes. */
  }
})
watch(masked, (value) => {
  try {
    localStorage.setItem(
      'cpa-helper-next-credentials-display',
      value ? 'masked' : 'full',
    )
  } catch {
    /* Private browsing may reject writes. */
  }
})
const selected = ref<string[]>([])
const quota = ref<Record<string, CredentialQuota>>({})
const quotaErrors = ref<Record<string, string>>({})
function readPins(): string[] {
  try {
    const value: unknown = JSON.parse(
      localStorage.getItem('credential-pins') || '[]',
    )
    return Array.isArray(value)
      ? value.filter((id): id is string => typeof id === 'string')
      : []
  } catch {
    return []
  }
}
const pinned = ref<string[]>(readPins())
let listGeneration = 0
let detailGeneration = 0
let quotaGeneration = 0
let disposed = false
const detail = ref<Credential | null>(null)
const detailOpen = ref(false)
const detailTab = ref('overview')
const modelsData = ref<CredentialModels | null>(null)
const modelsError = ref('')
const configurationView = ref<InstanceType<
  typeof CredentialConfiguration
> | null>(null)
const configurationEnabled = computed(
  () => detailOpen.value && ['models', 'config'].includes(detailTab.value),
)
const configurationEditor = useCredentialConfiguration(
  detail,
  configurationEnabled,
  () => {
    void refresh()
    if (detailTab.value === 'models') void loadModels()
  },
)
const modelsLoading = ref(false)
const importOpen = ref(false)
const autoResetOpen = ref(false)
const autoResetEnabled = ref(false)
const importName = ref('')
const importText = ref('')
const fileInput = ref<HTMLInputElement | null>(null)
const editOpen = ref(false)
const editAction = ref('priority')
const editTargets = ref<Credential[]>([])
const priority = ref<number | null>(0)
const note = ref('')
const providers = computed(() => [
  'all',
  ...new Set(items.value.map((item) => item.provider)),
])
const planOptions = computed(() =>
  [...new Set(items.value.map((item) => item.plan).filter(Boolean))].map(
    (value) => ({ value, label: value }),
  ),
)
const chosen = computed(() =>
  items.value.filter((item) => selected.value.includes(item.id)),
)
const statusOptions = computed(() => [
  { label: t('全部状态', 'All statuses'), value: 'all' },
  { label: t('已启用', 'Enabled'), value: 'enabled' },
  { label: t('已禁用', 'Disabled'), value: 'disabled' },
  { label: t('异常', 'Problem'), value: 'problem' },
  { label: t('状态待确认', 'Unconfirmed'), value: 'unknown' },
])
const quotaOptions = computed(() => [
  { label: t('全部额度', 'All quotas'), value: 'all' },
  { label: '≥50%', value: 'high' },
  { label: '20–50%', value: 'medium' },
  { label: '<20%', value: 'low' },
  { label: t('已耗尽', 'Exhausted'), value: 'empty' },
  { label: t('未知', 'Unknown'), value: 'unknown' },
])
const sortOptions = computed(() => [
  { label: t('默认排序', 'Default'), value: 'default' },
  { label: t('凭证名称', 'Name'), value: 'name' },
  { label: t('优先级从高到低', 'Priority descending'), value: 'priority' },
  { label: t('请求数从高到低', 'Requests descending'), value: 'requests' },
  { label: t('剩余额度从低到高', 'Remaining quota ascending'), value: 'quota' },
  { label: t('创建时间从新到旧', 'Newest first'), value: 'created' },
])
function remaining(item: Credential): number | null {
  const windows = quota.value[item.id]?.windows
  return windows?.length
    ? Math.min(...windows.map((w) => w.remaining_percent))
    : null
}
function problem(item: Credential) {
  return ['exception', 'limited'].includes(
    credentialHealth(item, quota.value[item.id]).status,
  )
}
const detailView = computed(() =>
  detail.value
    ? buildAccountDetailViewModel(detail.value, quota.value[detail.value.id], {
        t,
        identity,
        incomplete: usageIncomplete.value,
      })
    : null,
)
const filtered = computed(() =>
  items.value
    .filter((item) => {
      const text = [item.name, item.account, item.provider, item.note]
        .join(' ')
        .toLowerCase()
      if (platform.value !== 'all' && item.provider !== platform.value)
        return false
      if (search.value && !text.includes(search.value.toLowerCase()))
        return false
      if (plan.value && item.plan !== plan.value) return false
      if (status.value === 'enabled' && item.disabled) return false
      if (status.value === 'disabled' && !item.disabled) return false
      if (status.value === 'problem' && !problem(item)) return false
      if (
        status.value === 'unknown' &&
        credentialHealth(item, quota.value[item.id]).status !== 'unknown'
      )
        return false
      const r = remaining(item)
      if (quotaFilter.value === 'unknown' && r !== null) return false
      if (quotaFilter.value === 'high' && (r === null || r < 50)) return false
      if (quotaFilter.value === 'medium' && (r === null || r < 20 || r >= 50))
        return false
      if (quotaFilter.value === 'low' && (r === null || r >= 20)) return false
      if (quotaFilter.value === 'empty' && r !== 0) return false
      return true
    })
    .sort(
      (a, b) =>
        Number(pinned.value.includes(b.id)) -
          Number(pinned.value.includes(a.id)) ||
        (sort.value === 'name'
          ? a.name.localeCompare(b.name)
          : sort.value === 'priority'
            ? b.priority - a.priority
            : sort.value === 'requests'
              ? b.stats.requests - a.stats.requests
              : sort.value === 'quota'
                ? (remaining(a) ?? 101) - (remaining(b) ?? 101)
                : sort.value === 'created'
                  ? b.created.localeCompare(a.created)
                  : 0),
    ),
)
const shown = computed(() =>
  filtered.value.slice(
    (Math.min(
      page.value,
      Math.max(1, Math.ceil(filtered.value.length / pageSize.value)),
    ) -
      1) *
      pageSize.value,
    Math.min(
      page.value,
      Math.max(1, Math.ceil(filtered.value.length / pageSize.value)),
    ) * pageSize.value,
  ),
)
const metrics = computed(() => [
  { label: t('总凭证', 'Credentials'), value: items.value.length },
  {
    label: t('已启用', 'Enabled'),
    value: items.value.filter((i) => !i.disabled).length,
  },
  {
    label: t('需要处理', 'Needs attention'),
    value: items.value.filter(problem).length,
  },
  {
    label: t('额度风险', 'Quota risk'),
    value: items.value.filter(
      (i) => remaining(i) !== null && remaining(i)! < 20,
    ).length,
  },
  {
    label: t('已禁用', 'Disabled'),
    value: items.value.filter((i) => i.disabled).length,
  },
  {
    label: t('状态待确认', 'Unconfirmed'),
    value: items.value.filter(
      (item) =>
        credentialHealth(item, quota.value[item.id]).status === 'unknown',
    ).length,
  },
])
function identity(text: string) {
  return masked.value ? maskQuotaAccountText(text) : text
}

function date(text: string) {
  return text ? formatDateTime(text) : '—'
}
function pin(item: Credential) {
  pinned.value = pinned.value.includes(item.id)
    ? pinned.value.filter((id) => id !== item.id)
    : [...pinned.value, item.id]
  try {
    localStorage.setItem('credential-pins', JSON.stringify(pinned.value))
  } catch {
    /* Storage may be unavailable. */
  }
}
async function refresh() {
  if (disposed) return
  const token = ++listGeneration
  loading.value = true
  try {
    const response = await listCredentials()
    if (disposed || token !== listGeneration) return
    items.value = response.items
    usageFrom.value = response.usage_from
    usageIncomplete.value = response.usage_incomplete === true
    selected.value = selected.value.filter((id) =>
      items.value.some((item) => item.id === id),
    )
    quota.value = Object.fromEntries(
      Object.entries(quota.value).filter(([id]) =>
        items.value.some((item) => item.id === id),
      ),
    )
    if (detail.value) {
      const current = items.value.find((item) => item.id === detail.value?.id)
      if (current) detail.value = current
      else detailOpen.value = false
    }
  } catch (e) {
    if (!disposed && token === listGeneration) message.error(String(e))
  } finally {
    if (!disposed && token === listGeneration) loading.value = false
  }
}
async function perform(
  targets: Credential[],
  action: string,
  fields: Record<string, unknown> = {},
  reload = true,
) {
  if (!targets.length) return
  busy.value = true
  try {
    const response = await actOnCredentials(targets, action, fields)
    if (disposed) return
    const failures = response.items.filter((item) => item.error)
    if (failures.length)
      message.error(
        failures
          .map((item) => `${identity(item.name)}: ${item.error}`)
          .join('\n'),
      )
    else message.success(t('操作成功', 'Operation succeeded'))
    if (reload) await refresh()
    return response.items
  } catch (e) {
    message.error(String(e))
    return undefined
  } finally {
    busy.value = false
  }
}
const quotaLoading = ref<Set<string>>(new Set())
const supportedQuotaProviders = new Set([
  'codex',
  'openai',
  'claude',
  'kimi',
  'xai',
  'grok',
  'antigravity',
  'devin',
  'meta',
])
async function refreshQuota(targets: Credential[]) {
  const token = quotaGeneration
  const eligible = targets.filter(
    (item) =>
      supportedQuotaProviders.has(item.provider) &&
      item.auth_index &&
      !quotaLoading.value.has(item.id),
  )
  let cursor = 0
  async function worker() {
    while (cursor < eligible.length) {
      const item = eligible[cursor++]
      if (!item || disposed || token !== quotaGeneration) return
      quotaLoading.value = new Set([...quotaLoading.value, item.id])
      try {
        const response = await actOnCredentials([item], 'quota')
        if (disposed || token !== quotaGeneration) return
        const result = response.items[0]
        if (result?.error) {
          quotaErrors.value[item.id] = result.error
          delete quota.value[item.id]
        } else if (result) {
          quota.value[item.id] = result.value as CredentialQuota
          delete quotaErrors.value[item.id]
        }
      } catch (error) {
        if (!disposed && token === quotaGeneration)
          quotaErrors.value[item.id] = String(error)
      } finally {
        quotaLoading.value = new Set(
          [...quotaLoading.value].filter((id) => id !== item.id),
        )
      }
    }
  }
  await Promise.all([worker(), worker(), worker()])
}
// Load quota for the visible page on entry and when filters/page change. Avoid
// downloading every credential on a large installation merely to open a page.
watch(
  () => shown.value.map((item) => item.id).join('\0'),
  () => {
    const missing = shown.value.filter(
      (item) => !quota.value[item.id] && !quotaLoading.value.has(item.id),
    )
    if (missing.length) void refreshQuota(missing)
  },
)
async function saveAlias(item: Credential, value: string) {
  const alias = value.trim()
  if (alias === (item.note ?? '').trim()) return
  await perform([item], 'note', { note: alias })
}
function openEdit(action: string, targets: Credential[]) {
  editAction.value = action
  editTargets.value = targets
  priority.value = targets.length === 1 ? targets[0]!.priority : 0
  note.value = targets.length === 1 ? targets[0]!.note : ''
  editOpen.value = true
}
async function saveEdit() {
  const fields =
    editAction.value === 'priority'
      ? { priority: priority.value }
      : { note: note.value }
  const result = await perform(editTargets.value, editAction.value, fields)
  if (result?.every((item) => !item.error)) editOpen.value = false
}
function remove(targets: Credential[]) {
  const files = [...new Set(targets.map((item) => item.name))]
  const all = items.value.filter((item) => files.includes(item.name))
  dialog.warning({
    title: t('删除凭证文件', 'Delete credential files'),
    content: `${t('将删除文件及其全部关联凭证：', 'Delete these files and all credentials derived from them:')} ${files.join(', ')} (${all.length})`,
    positiveText: t('删除', 'Delete'),
    negativeText: t('取消', 'Cancel'),
    onPositiveClick: () => perform(all, 'delete').then(() => undefined),
  })
}
async function confirmDraftDiscard() {
  if (configurationEditor.saving) {
    message.info(
      t('请等待配置保存完成', 'Wait for configuration saving to finish'),
    )
    return false
  }
  if (!configurationEditor.dirty) return true
  return new Promise<boolean>((resolve) => {
    dialog.warning({
      title: t('有未保存的修改', 'Unsaved changes'),
      content: t(
        '离开将放弃当前配置草稿。是否继续？',
        'Leaving discards the current configuration draft. Continue?',
      ),
      positiveText: t('放弃修改', 'Discard changes'),
      negativeText: t('继续编辑', 'Keep editing'),
      onPositiveClick: () => {
        configurationEditor.reset()
        resolve(true)
      },
      onNegativeClick: () => resolve(false),
      onClose: () => resolve(false),
      onMaskClick: () => resolve(false),
    })
  })
}
async function openDetail(item: Credential, tab = 'overview') {
  if (detail.value?.id !== item.id && !(await confirmDraftDiscard())) return
  if (disposed) return
  detailGeneration++
  detail.value = item
  detailTab.value = tab
  detailOpen.value = true
  modelsData.value = null
  modelsError.value = ''
  modelsLoading.value = false
  if (!quota.value[item.id]) void refreshQuota([item])
}
async function requestDetailVisibility(show: boolean) {
  if (show || (await confirmDraftDiscard())) detailOpen.value = show
}
async function requestDetailTab(next: string | number) {
  if (typeof next !== 'string' || next === detailTab.value) return
  const withinConfiguration =
    ['models', 'config'].includes(detailTab.value) &&
    ['models', 'config'].includes(next)
  if (withinConfiguration || (await confirmDraftDiscard()))
    detailTab.value = next
}
async function openAdvancedRules() {
  detailTab.value = 'config'
  await nextTick()
  configurationView.value?.focusExcluded()
}
onBeforeRouteLeave(() => confirmDraftDiscard())
function resetQuota() {
  const target = detail.value
  if (
    !target ||
    !isCodexCredential(target.provider) ||
    busy.value ||
    !quota.value[target.id]?.reset_credits?.can_reset
  )
    return
  dialog.warning({
    title: t('重置额度', 'Reset quota'),
    content: t(
      '这将消耗一次可用重置次数并重置此账号的额度。是否继续？',
      'This consumes an available reset credit and resets the account quota. Continue?',
    ),
    positiveText: t('确认重置', 'Confirm reset'),
    negativeText: t('取消', 'Cancel'),
    onPositiveClick: async () => {
      const results = await perform(
        [target],
        'reset-quota',
        { confirmed: true },
        false,
      )
      if (
        !disposed &&
        results?.length &&
        results.every((result) => !result.error)
      ) {
        await Promise.all([refreshQuota([target]), refresh()])
      }
    },
  })
}
async function refreshDetailHistory() {
  const target = detail.value
  if (target) await Promise.all([refreshQuota([target]), refresh()])
}
async function loadModels() {
  const target = detail.value
  if (!target || disposed) return
  const token = ++detailGeneration
  modelsLoading.value = true
  modelsError.value = ''
  try {
    const response = await actOnCredentials([target], 'models')
    if (
      disposed ||
      token !== detailGeneration ||
      detail.value?.id !== target.id
    )
      return
    const entry = response.items[0]
    if (entry?.error) throw Error(entry.error)
    modelsData.value = entry?.value as CredentialModels
  } catch (error) {
    if (!disposed && token === detailGeneration)
      modelsError.value =
        error instanceof Error
          ? error.message
          : t('模型列表读取失败', 'Failed to load models')
  } finally {
    if (!disposed && token === detailGeneration) modelsLoading.value = false
  }
}
async function refreshModels() {
  await Promise.all([
    loadModels(),
    ...(!configurationEditor.dirty &&
    !configurationEditor.saving &&
    !detail.value?.runtime_only
      ? [configurationEditor.load()]
      : []),
  ])
}
watch([() => detail.value?.id, detailTab, detailOpen], ([id, tab, open]) => {
  if (
    open &&
    id &&
    tab === 'models' &&
    !modelsData.value &&
    !modelsLoading.value
  )
    void loadModels()
})
watch(detailOpen, (show) => {
  if (!show) {
    detailGeneration++
    modelsLoading.value = false
  }
})
onBeforeUnmount(() => {
  disposed = true
  listGeneration++
  detailGeneration++
  quotaGeneration++
})
async function download(targets: Credential[]) {
  const done = new Set<string>()
  for (const item of targets) {
    if (disposed) return
    if (done.has(item.name)) continue
    done.add(item.name)
    const result = await perform([item], 'detail', {}, false)
    if (!result?.[0]?.value) continue
    const url = URL.createObjectURL(
      new Blob([JSON.stringify(result[0].value, null, 2)], {
        type: 'application/json',
      }),
    )
    const link = document.createElement('a')
    link.href = url
    link.download = item.name
    link.click()
    setTimeout(() => URL.revokeObjectURL(url), 1000)
  }
}
async function pasteImport() {
  try {
    busy.value = true
    const content: unknown = JSON.parse(importText.value)
    await importCredential(importName.value, content)
    importOpen.value = false
    importText.value = ''
    message.success(t('导入成功', 'Imported'))
    await refresh()
  } catch (e) {
    message.error(String(e))
  } finally {
    busy.value = false
  }
}
async function upload(event: Event) {
  const input = event.target as HTMLInputElement
  if (!input.files) return
  busy.value = true
  try {
    for (const file of input.files) {
      try {
        const content: unknown = JSON.parse(await file.text())
        await importCredential(file.name, content)
        message.success(`${file.name}: ${t('已导入', 'Imported')}`)
      } catch (e) {
        message.error(`${file.name}: ${String(e)}`)
      }
    }
    await refresh()
  } finally {
    busy.value = false
    input.value = ''
  }
}
function selectCredential(item: Credential, checked: boolean) {
  selected.value = checked
    ? [...new Set([...selected.value, item.id])]
    : selected.value.filter((id) => id !== item.id)
}
const allShownSelected = computed(
  () =>
    shown.value.length > 0 &&
    shown.value.every((item) => selected.value.includes(item.id)),
)
function toggleShownSelection(checked: boolean) {
  for (const item of shown.value) selectCredential(item, checked)
}
onMounted(() => {
  void refresh()
  void getAutoResetState()
    .then((res) => {
      if (!disposed) autoResetEnabled.value = Boolean(res.config?.enabled)
    })
    .catch(() => {})
})
</script>

<template>
  <div class="credentials-page">
    <div class="page-header">
      <div>
        <h1 class="page-title">{{ t('凭证管理', 'Credentials') }}</h1>
        <p class="page-subtitle">
          {{
            t(
              '管理登录凭证、运行状态与剩余额度',
              'Manage login credentials, operational status and remaining quota',
            )
          }}
        </p>
      </div>
      <n-space>
        <n-button
          :type="autoResetEnabled ? 'success' : 'default'"
          :secondary="autoResetEnabled"
          @click="autoResetOpen = true"
        >
          <Sparkles :size="14" />
          {{
            autoResetEnabled
              ? t('自动重置卡 · 已启用', 'Auto Reset · ON')
              : t('自动重置卡', 'Auto Reset')
          }}
        </n-button>
        <n-button :loading="loading" @click="refresh">
          <RefreshCw :size="14" />
          {{ t('刷新', 'Refresh') }}
        </n-button>
        <n-button @click="importOpen = true">
          <FileJson :size="14" />
          {{ t('粘贴 JSON', 'Paste JSON') }}
        </n-button>
        <n-button type="primary" :disabled="busy" @click="fileInput?.click()">
          <Upload :size="14" />
          {{ t('上传凭证', 'Upload') }}
        </n-button>
        <input
          ref="fileInput"
          type="file"
          multiple
          accept=".json,application/json"
          hidden
          @change="upload"
        >
      </n-space>
    </div>
    <n-card size="small">
      <n-tabs v-model:value="platform" type="line" @update:value="page = 1">
        <n-tab-pane
          v-for="provider in providers"
          :key="provider"
          :name="provider"
        >
          <template #tab>
            <span class="provider-tab">
              <Layers v-if="provider === 'all'" :size="16" />
              <ProviderIcon
                v-if="provider !== 'all'"
                :provider="provider"
                :size="18"
              />
              <span>
                {{
                  provider === 'all' ? t('全部平台', 'All platforms') : provider
                }}
              </span>
              <span class="provider-tab-count">
                {{
                  items.filter(
                    (item) => provider === 'all' || item.provider === provider,
                  ).length
                }}
              </span>
            </span>
          </template>
        </n-tab-pane>
      </n-tabs>
      <div class="filter-section-heading">
        <ListFilter :size="13" />
        <span>{{ t('筛选与排序', 'Filters and sorting') }}</span>
      </div>
      <div class="filter-grid">
        <n-input
          v-model:value="search"
          clearable
          :placeholder="
            t(
              '搜索凭证 / 账号 / 邮箱 / 别名',
              'Search credential / account / email / alias',
            )
          "
          @update:value="page = 1"
        >
          <template #prefix><Search :size="15" /></template>
        </n-input>
        <n-select
          v-model:value="status"
          clearable
          :options="statusOptions"
          :placeholder="t('状态筛选', 'Status')"
          @update:value="page = 1"
        />
        <n-select
          v-model:value="plan"
          clearable
          :options="planOptions"
          :placeholder="t('套餐筛选', 'Plan')"
          @update:value="page = 1"
        />
        <n-select
          v-model:value="quotaFilter"
          clearable
          :options="quotaOptions"
          :placeholder="t('额度筛选', 'Quota')"
          @update:value="page = 1"
        />
        <n-select v-model:value="sort" :options="sortOptions" />
      </div>
    </n-card>
    <div class="metrics-grid">
      <n-card
        v-for="(metric, index) in metrics"
        :key="metric.label"
        size="small"
      >
        <span class="summary-label">
          <span class="summary-icon" :class="`summary-tone-${index}`">
            <component
              :is="
                [Users, CircleCheck, ShieldAlert, Gauge, Ban, CircleHelp][index]
              "
              :size="15"
            />
          </span>
          <span class="metric-label">{{ metric.label }}</span>
        </span>
        <strong class="metric-value">{{ metric.value }}</strong>
      </n-card>
    </div>
    <div class="list-toolbar">
      <span>
        {{ t('已选', 'Selected') }} {{ selected.length }} /
        {{ filtered.length }}
      </span>
      <n-space align="center">
        <n-checkbox v-model:checked="masked">
          {{ t('脱敏显示', 'Mask identity') }}
        </n-checkbox>
        <n-button
          size="small"
          :disabled="busy"
          @click="refreshQuota(chosen.length ? chosen : shown)"
        >
          <RefreshCw :size="14" />
          {{ t('刷新额度', 'Refresh quota') }}
        </n-button>
        <n-button
          size="small"
          @click="mode = mode === 'table' ? 'grid' : 'table'"
        >
          <LayoutGrid v-if="mode === 'table'" :size="14" />
          <Table2 v-else :size="14" />
          {{
            mode === 'table' ? t('卡片视图', 'Cards') : t('表格视图', 'Table')
          }}
        </n-button>
      </n-space>
    </div>
    <n-spin :show="loading">
      <div
        v-if="shown.length"
        :class="
          mode === 'table' ? 'credential-table-scroll' : 'credential-card-list'
        "
      >
        <div
          :class="mode === 'table' ? 'credential-row-list' : 'credential-grid'"
        >
          <div v-if="mode === 'table'" class="credential-table-header">
            <span>
              <n-checkbox
                :checked="allShownSelected"
                :indeterminate="
                  shown.some((item) => selected.includes(item.id)) &&
                    !allShownSelected
                "
                :disabled="busy"
                :aria-label="t('选择当前页', 'Select current page')"
                @update:checked="toggleShownSelection"
              />
              {{ t('凭证', 'Credential') }}
            </span>
            <span>{{ t('套餐', 'Plan') }}</span>
            <span>{{ t('可用状态', 'Availability') }}</span>
            <span>{{ t('最近请求', 'Recent requests') }}</span>
            <span>{{ t('历史用量', 'Historical usage') }}</span>
            <span>{{ t('额度', 'Quota') }}</span>
            <span>{{ t('操作', 'Actions') }}</span>
          </div>
          <CredentialItem
            v-for="item in shown"
            :key="item.id"
            :item="item"
            :layout="mode === 'table' ? 'row' : 'card'"
            :masked="masked"
            :selected="selected.includes(item.id)"
            :pinned="pinned.includes(item.id)"
            :busy="busy"
            :quota-loading="quotaLoading.has(item.id)"
            v-bind="{
              ...(quota[item.id] ? { quota: quota[item.id] } : {}),
              ...(quotaErrors[item.id]
                ? { quotaError: quotaErrors[item.id] }
                : {}),
            }"
            @select="selectCredential(item, $event)"
            @pin="pin(item)"
            @toggle="perform([item], 'status', { disabled: !$event })"
            @priority="openEdit('priority', [item])"
            @note="openEdit('note', [item])"
            @alias="saveAlias(item, $event)"
            @remove="remove([item])"
            @download="download([item])"
            @quota="refreshQuota([item])"
            @models="openDetail(item, 'models')"
            @settings="openDetail(item, 'config')"
            @details="openDetail(item, $event)"
          />
        </div>
      </div>
      <n-empty
        v-else
        :description="t('没有匹配的凭证', 'No matching credentials')"
      />
    </n-spin>
    <div class="list-footer">
      <small>
        {{
          t(
            '用量为已归属此凭证的累计用量',
            'Lifetime usage attributed to each credential',
          )
        }}{{ usageFrom ? ` · ${date(usageFrom)}` : '' }}
        <span v-if="usageIncomplete">{{
          t(
            ' · 部分早期快照缺少凭证归属，累计统计可能不完整',
            ' · Some older snapshots lack credential attribution; totals may be incomplete',
          )
        }}</span>
      </small>
      <n-pagination
        v-model:page="page"
        v-model:page-size="pageSize"
        :item-count="filtered.length"
        :page-sizes="[10, 20, 50, 100]"
        show-size-picker
      />
    </div>
    <n-card v-if="chosen.length" class="batch-toolbar" size="small">
      <n-space align="center">
        <strong>{{ t('已选', 'Selected') }} {{ chosen.length }}</strong>
        <n-button
          size="small"
          @click="selected = filtered.map((item) => item.id)"
        >
          {{ t('全选筛选结果', 'Select filtered') }}
        </n-button>
        <n-button size="small" @click="selected = []">
          {{ t('取消选择', 'Clear') }}
        </n-button>
        <n-button
          size="small"
          :disabled="busy"
          @click="perform(chosen, 'status', { disabled: false })"
        >
          {{ t('启用', 'Enable') }}
        </n-button>
        <n-button
          size="small"
          :disabled="busy"
          @click="perform(chosen, 'status', { disabled: true })"
        >
          {{ t('禁用', 'Disable') }}
        </n-button>
        <n-button
          size="small"
          :disabled="busy"
          @click="openEdit('priority', chosen)"
        >
          {{ t('优先级', 'Priority') }}
        </n-button>
        <n-button
          size="small"
          :disabled="busy"
          @click="openEdit('note', chosen)"
        >
          {{ t('别名', 'Alias') }}
        </n-button>
        <n-button
          v-if="chosen.every((item) => supportsCredentialWebsockets(item.provider))"
          size="small"
          :disabled="busy"
          @click="perform(chosen, 'fields', { websockets: true })"
        >
          {{ t('启用 WebSocket', 'Enable WebSocket') }}
        </n-button>
        <n-button
          v-if="chosen.every((item) => supportsCredentialWebsockets(item.provider))"
          size="small"
          :disabled="busy"
          @click="perform(chosen, 'fields', { websockets: false })"
        >
          {{ t('关闭 WebSocket', 'Disable WebSocket') }}
        </n-button>
        <n-button size="small" :disabled="busy" @click="download(chosen)">
          {{ t('下载', 'Download') }}
        </n-button>
        <n-button
          size="small"
          type="error"
          :disabled="busy"
          @click="remove(chosen)"
        >
          {{ t('删除', 'Delete') }}
        </n-button>
      </n-space>
    </n-card>
    <n-drawer
      :show="detailOpen"
      width="min(720px, 100vw)"
      :trap-focus="true"
      @update:show="requestDetailVisibility"
    >
      <n-drawer-content
        :title="detail ? identity(detail.account) : ''"
        closable
      >
        <template v-if="detail">
          <n-tabs
            :value="detailTab"
            type="line"
            @update:value="requestDetailTab"
          >
            <n-tab-pane name="overview" :tab="t('概览', 'Overview')">
              <AccountOverviewTab v-if="detailView" :detail-view="detailView" />
              <n-space class="card-actions">
                <n-button @click="openEdit('priority', [detail])">
                  {{ t('调整优先级', 'Edit priority') }}
                </n-button>
                <n-button @click="download([detail])">
                  {{ t('下载凭证', 'Download credential') }}
                </n-button>
                <n-button
                  :disabled="detail.runtime_only || busy"
                  @click="perform([detail], 'refresh')"
                >
                  {{ t('刷新认证', 'Refresh authentication') }}
                </n-button>
              </n-space>
            </n-tab-pane>
            <n-tab-pane name="quota" :tab="t('额度', 'Quota')">
              <AccountQuotaTab
                v-if="detailView"
                :detail-view="detailView"
                :window-usage-error="quotaErrors[detail.id] ?? ''"
                :history-refreshing="loading || quotaLoading.has(detail.id)"
                :reset-quota-disabled="busy || quotaLoading.has(detail.id)"
                @refresh-history="refreshDetailHistory"
                @reset-quota="resetQuota"
              />
            </n-tab-pane>
            <n-tab-pane name="models" :tab="t('模型', 'Models')">
              <AccountModelsTab
                :credential="detail"
                :data="modelsData"
                :loading="modelsLoading"
                :load-error="modelsError"
                :disable-controls="busy"
                :masked="masked"
                :editor="configurationEditor"
                @refresh="refreshModels"
                @advanced="openAdvancedRules"
              />
            </n-tab-pane>
            <n-tab-pane name="config" :tab="t('配置', 'Configuration')">
              <CredentialConfiguration
                ref="configurationView"
                :editor="configurationEditor"
              />
            </n-tab-pane>
          </n-tabs>
        </template>
      </n-drawer-content>
    </n-drawer>
    <n-modal
      v-model:show="importOpen"
      preset="card"
      :title="t('导入凭证 JSON', 'Import credential JSON')"
      :style="{ width: 'min(560px, calc(100vw - 32px))' }"
    >
      <n-space vertical>
        <n-input
          v-model:value="importName"
          :placeholder="
            t('文件名，例如 account.json', 'File name, e.g. account.json')
          "
        />
        <n-input
          v-model:value="importText"
          type="textarea"
          :autosize="{ minRows: 10, maxRows: 20 }"
          placeholder="{ ... }"
        />
        <n-button type="primary" :loading="busy" @click="pasteImport">
          {{ t('导入', 'Import') }}
        </n-button>
      </n-space>
    </n-modal>
    <n-modal
      v-model:show="editOpen"
      preset="card"
      :title="
        editAction === 'priority'
          ? t('调整优先级', 'Edit priority')
          : t('编辑别名', 'Edit alias')
      "
      :style="{ width: 'min(480px, calc(100vw - 32px))' }"
    >
      <n-space vertical>
        <n-input-number
          v-if="editAction === 'priority'"
          v-model:value="priority"
          :precision="0"
        />
        <n-input v-else v-model:value="note" type="textarea" />
        <n-button type="primary" :loading="busy" @click="saveEdit">
          {{ t('保存', 'Save') }}
        </n-button>
      </n-space>
    </n-modal>
    <AutoResetModal
      v-model:show="autoResetOpen"
      :credentials="items"
      @changed="autoResetEnabled = $event"
    />
  </div>
</template>

<style scoped>
.credentials-page {
  display: flex;
  flex-direction: column;
  gap: 18px;
  padding-bottom: 90px;
}
.credentials-page :deep(.n-card) {
  background: var(--cpa-surface);
  border-color: var(--cpa-border);
}
.card-recent {
  display: grid;
  gap: 6px;
  color: var(--cpa-text-muted);
}
.metrics-grid {
  display: grid;
  grid-template-columns: repeat(6, minmax(0, 1fr));
  gap: 14px;
}
.metric-label {
  display: block;
  color: var(--cpa-text-muted);
  font-size: 13px;
}
.metric-value {
  display: block;
  font-size: 26px;
  margin-top: 8px;
}
.filter-grid {
  display: grid;
  grid-template-columns: 2fr repeat(4, minmax(130px, 1fr));
  gap: 12px;
}
.list-toolbar,
.list-footer,
.card-title {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
}
.list-footer {
  flex-wrap: wrap;
}
.list-footer small {
  color: var(--cpa-text-muted);
}
:deep(.identity-cell) {
  display: flex;
  flex-direction: column;
  align-items: flex-start;
  gap: 5px;
  overflow-wrap: anywhere;
}
:deep(.identity-cell small) {
  color: var(--cpa-text-muted);
}
:deep(.request-dots) {
  display: flex;
  gap: 3px;
  flex-wrap: wrap;
}
:deep(.request-dots i) {
  height: 12px;
  width: 5px;
  border-radius: 3px;
}
:deep(.success-dot) {
  background: var(--cpa-success);
}
:deep(.failure-dot) {
  background: var(--cpa-danger);
}
.credential-grid {
  display: grid;
  grid-template-columns: repeat(auto-fill, minmax(400px, 1fr));
  gap: 16px;
}
.credential-grid h3 {
  margin: 14px 0 4px;
  overflow-wrap: anywhere;
}
.credential-grid p {
  color: var(--cpa-text-muted);
  overflow-wrap: anywhere;
}
.card-meta {
  display: flex;
  gap: 12px;
  flex-wrap: wrap;
  margin: 14px 0;
}
.card-actions {
  margin-top: 18px;
}
.quota-window {
  margin: 16px 0;
}
.quota-window small {
  color: var(--cpa-text-muted);
}
.batch-toolbar {
  position: sticky;
  bottom: 12px;
  z-index: 5;
  box-shadow: 0 6px 24px #0002;
}
.credential-modal {
  width: min(640px, calc(100vw - 32px));
}
pre {
  white-space: pre-wrap;
  overflow-wrap: anywhere;
}
@media (max-width: 1000px) {
  .filter-grid {
    grid-template-columns: repeat(2, minmax(0, 1fr));
  }
  .metrics-grid {
    grid-template-columns: repeat(3, minmax(0, 1fr));
  }
}
@media (max-width: 600px) {
  .metrics-grid {
    grid-template-columns: repeat(2, minmax(0, 1fr));
  }
  .filter-grid {
    grid-template-columns: 1fr;
  }
  .list-toolbar {
    align-items: flex-start;
    flex-direction: column;
  }
  .credential-grid {
    grid-template-columns: 1fr;
  }
}
</style>

<style scoped>
.model-chips {
  display: flex;
  flex-wrap: wrap;
  gap: 8px;
  margin-top: 20px;
}
</style>

<style scoped>
.credential-table-scroll {
  overflow-x: auto;
  scrollbar-width: thin;
  padding: 0 0 8px;
}
.credential-row-list {
  min-width: 1360px;
  display: grid;
  gap: 9px;
}
.credential-table-header {
  display: grid;
  grid-template-columns:
    minmax(205px, 1.2fr) 70px 93px 124px 155px minmax(300px, 2fr)
    160px;
  gap: 12px;
  padding: 3px 15px 5px;
  font-size: 11px;
  font-weight: 650;
  color: var(--cpa-text-muted);
  align-items: center;
}
.credential-table-header > span {
  display: flex;
  align-items: center;
  gap: 10px;
}
.credential-table-header > span:nth-child(3),
.credential-table-header > span:last-child {
  justify-content: center;
}
.credential-card-list {
  padding: 2px;
}
.credential-grid {
  gap: 16px;
}
.provider-tab {
  display: inline-flex;
  align-items: center;
  gap: 7px;
  font-size: 12px;
}
.provider-tab-count {
  font-size: 10px;
  line-height: 18px;
  min-width: 20px;
  padding: 0 4px;
  text-align: center;
  background: var(--cpa-surface-muted);
  border-radius: 5px;
  color: var(--cpa-text-muted);
}
@media (max-width: 600px) {
  .credential-grid {
    grid-template-columns: 1fr;
  }
}
</style>

<style scoped>
.filter-section-heading {
  display: flex;
  align-items: center;
  gap: 6px;
  font-size: 11px;
  font-weight: 650;
  color: var(--cpa-text-muted);
  margin: 4px 0 10px;
}
.page-header :deep(.n-button__content),
.list-toolbar :deep(.n-button__content) {
  gap: 6px;
}
.summary-label {
  display: flex;
  align-items: center;
  gap: 8px;
}
.summary-icon {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: 27px;
  height: 27px;
  border-radius: 8px;
  background: var(--cpa-accent-blue-weak);
  color: var(--cpa-accent-blue);
}
.summary-tone-1 {
  background: var(--cpa-success-weak);
  color: var(--cpa-success);
}
.summary-tone-2 {
  background: var(--cpa-danger-weak);
  color: var(--cpa-danger);
}
.summary-tone-3 {
  background: var(--cpa-accent-orange-weak);
  color: var(--cpa-accent-orange);
}
.summary-tone-4,
.summary-tone-5 {
  background: var(--cpa-surface-muted);
  color: var(--cpa-text-muted);
}
.metrics-grid :deep(.n-card__content) {
  padding: 14px 16px;
}
.metric-value {
  margin-top: 10px;
  padding-left: 35px;
  font-size: 25px;
  line-height: 30px;
}
</style>
