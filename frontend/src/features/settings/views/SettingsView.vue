<script setup lang="ts">
import { computed, onMounted, reactive, ref, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import {
  NAlert,
  NButton,
  NForm,
  NFormItem,
  NInput,
  NInputNumber,
  NPopconfirm,
  NSelect,
  NSpace,
  NSwitch,
  NTabPane,
  NTabs,
  NTag,
  NTimePicker,
  useMessage,
} from 'naive-ui'
import {
  Activity,
  CheckCircle2,
  Copy,
  Database,
  HardDrive,
  Link2,
  Power,
  RefreshCw,
  RotateCcw,
  Router,
  Save,
  Send,
  Server,
  ShieldCheck,
} from 'lucide-vue-next'

import {
  getRouterSyncStatus,
  pushRouterSyncNow,
  updateRouterSync,
  type RouterSyncStatusView,
} from '@/features/plans/api/plansApi'
import {
  getCollectorStatus,
  getSettings,
  refreshUsageSnapshots,
  updateSettings,
} from '@/features/settings/api/settingsApi'
import { setAppUiSettings } from '@/features/settings/state/appUiSettings'
import { useI18n } from '@/shared/i18n'
import type { CollectorStatus, SettingsUpdatePayload } from '@/shared/types/api'
import { copyToClipboard } from '@/shared/utils/clipboard'
import { formatDateTime, formatInteger } from '@/shared/utils/format'

type SettingsTab = 'connection' | 'router' | 'retention'

const route = useRoute()
const router = useRouter()
const message = useMessage()
const { copiedText, errorText, serverText, t } = useI18n()

function resolveTab(raw: unknown): SettingsTab {
  if (raw === 'router' || raw === 'retention' || raw === 'connection') {
    return raw
  }
  return 'connection'
}

const activeTab = ref<SettingsTab>(resolveTab(route.query.tab))
const isLoading = ref(false)
const isSaving = ref(false)
const isRefreshingSnapshots = ref(false)
const isSavingRouter = ref(false)
const isPushingRouter = ref(false)

const collectorStatus = ref<CollectorStatus | null>(null)
const routerSync = ref<RouterSyncStatusView | null>(null)

const settingsForm = reactive({
  usage_retention_days: 7,
  usage_snapshot_time: '02:00',
  cliaproxy_url: 'http://127.0.0.1:8317',
  model_request_url: 'http://127.0.0.1:8317',
  management_key: '',
  collector_enabled: false,
  batch_size: 100,
  poll_interval_seconds: 2,
  retry_interval_seconds: 10,
  cpa_entry_url: '',
})

const routerForm = reactive({
  plugin_push_url: '',
  default_allow_unbound: false,
})

watch(
  () => route.query.tab,
  (tab) => {
    const resolved = resolveTab(tab)
    if (resolved !== activeTab.value) {
      activeTab.value = resolved
    }
  },
)

function handleTabChange(nextTab: string) {
  const resolved = resolveTab(nextTab)
  activeTab.value = resolved
  if (route.query.tab !== resolved) {
    void router.replace({ query: { ...route.query, tab: resolved } })
  }
}

const retentionOptions = computed(() =>
  [7, 14, 30].map((days) => ({
    label: t(`${days} 天`, `${days} days`),
    value: days,
  })),
)

const remoteStatusType = computed<'success' | 'error' | 'warning'>(() => {
  if (collectorStatus.value?.remote_enabled === true) return 'success'
  if (collectorStatus.value?.remote_enabled === false) return 'error'
  return 'warning'
})

const remoteStatusText = computed(() => {
  if (collectorStatus.value?.remote_enabled === true) return t('在线开启', 'Online')
  if (collectorStatus.value?.remote_enabled === false) return t('已关闭', 'Off')
  return t('未知', 'Unknown')
})

const collectorEnabledText = computed(() =>
  collectorStatus.value?.enabled ? t('已开启', 'Enabled') : t('已关闭', 'Disabled'),
)

const collectorRunningText = computed(() =>
  collectorStatus.value?.running ? t('运行中', 'Running') : t('空闲', 'Idle'),
)

function formatCpaVersion(raw: string | undefined): string {
  const version = raw?.trim()
  if (!version) return ''
  if (version === 'dev' || version === 'latest') return version
  return version.startsWith('v') ? version : `v${version}`
}

const cpaVersionText = computed(() => formatCpaVersion(collectorStatus.value?.cpa_version))

function applyRouterSync(view: RouterSyncStatusView) {
  routerSync.value = view
  routerForm.plugin_push_url = view.plugin_push_url ?? ''
  routerForm.default_allow_unbound = Boolean(view.default_allow_unbound)
}

async function refresh() {
  isLoading.value = true
  try {
    const [settings, status, syncView] = await Promise.all([
      getSettings(),
      getCollectorStatus(),
      getRouterSyncStatus(),
    ])
    settingsForm.usage_retention_days = settings.usage_retention_days
    settingsForm.usage_snapshot_time = settings.usage_snapshot_time
    settingsForm.cliaproxy_url = settings.cliaproxy_url
    settingsForm.model_request_url = settings.model_request_url
    settingsForm.management_key = settings.management_key
    settingsForm.collector_enabled = settings.collector_enabled
    settingsForm.batch_size = settings.batch_size
    settingsForm.poll_interval_seconds = settings.poll_interval_seconds
    settingsForm.retry_interval_seconds = settings.retry_interval_seconds
    settingsForm.cpa_entry_url = settings.cpa_entry_url
    collectorStatus.value = status
    setAppUiSettings({
      cpa_entry_url: settings.cpa_entry_url,
      cpa_version: status.cpa_version ?? '',
    })
    applyRouterSync(syncView)
  } catch (error) {
    message.error(errorText(error, '加载系统设置失败', 'Failed to load settings'))
  } finally {
    isLoading.value = false
  }
}

async function saveSettings() {
  isSaving.value = true
  try {
    const payload: SettingsUpdatePayload = {
      usage_retention_days: settingsForm.usage_retention_days,
      usage_snapshot_time: settingsForm.usage_snapshot_time,
      cliaproxy_url: settingsForm.cliaproxy_url,
      model_request_url: settingsForm.model_request_url,
      management_key: settingsForm.management_key,
      collector_enabled: settingsForm.collector_enabled,
      batch_size: settingsForm.batch_size,
      poll_interval_seconds: settingsForm.poll_interval_seconds,
      retry_interval_seconds: settingsForm.retry_interval_seconds,
      cpa_entry_url: settingsForm.cpa_entry_url,
    }
    const saved = await updateSettings(payload)
    settingsForm.management_key = saved.management_key
    settingsForm.cpa_entry_url = saved.cpa_entry_url
    setAppUiSettings(saved)
    message.success(t('系统设置已保存', 'Settings saved'))
    await refresh()
  } catch (error) {
    message.error(errorText(error, '保存系统设置失败', 'Failed to save settings'))
  } finally {
    isSaving.value = false
  }
}

async function saveRouterConfig(rotateToken = false) {
  isSavingRouter.value = true
  try {
    const updated = await updateRouterSync({
      plugin_push_url: routerForm.plugin_push_url.trim(),
      default_allow_unbound: routerForm.default_allow_unbound,
      rotate_token: rotateToken,
    })
    applyRouterSync(updated)
    message.success(
      rotateToken
        ? t('同步令牌已重置，请同步更新 CPA config.yaml', 'Sync token rotated; update CPA config.yaml')
        : t('路由插件配置已保存', 'Router plugin settings saved'),
    )
  } catch (error) {
    message.error(errorText(error, '保存路由插件配置失败', 'Failed to save router settings'))
  } finally {
    isSavingRouter.value = false
  }
}

async function handlePushRouterNow() {
  isPushingRouter.value = true
  try {
    const updated = await pushRouterSyncNow()
    applyRouterSync(updated)
    if (updated.last_push_error) {
      message.warning(
        t(`推送返回异常：${updated.last_push_error}`, `Push warning: ${updated.last_push_error}`),
      )
    } else {
      message.success(t('路由规则已推送至 CPA 插件', 'Routing rules pushed to CPA plugin'))
    }
  } catch (error) {
    message.error(errorText(error, '推送路由规则失败', 'Failed to push routing rules'))
  } finally {
    isPushingRouter.value = false
  }
}

async function rebuildSnapshots() {
  if (isRefreshingSnapshots.value) return
  isRefreshingSnapshots.value = true
  try {
    await refreshUsageSnapshots()
    message.success(t('历史快照已刷新', 'Snapshots refreshed'))
  } catch (error) {
    message.error(errorText(error, '刷新快照失败', 'Failed to refresh snapshots'))
  } finally {
    isRefreshingSnapshots.value = false
  }
}

async function copyText(text: string, labelZh: string, labelEn: string) {
  if (!text) return
  await copyToClipboard(text)
  message.success(copiedText(t(labelZh, labelEn)))
}

function handlePrimarySave() {
  if (activeTab.value === 'router') {
    void saveRouterConfig(false)
    return
  }
  void saveSettings()
}

onMounted(refresh)
</script>

<template>
  <section class="page settings-page">
    <div class="page-header">
      <div>
        <h1 class="page-title">{{ t('系统设置', 'System Settings') }}</h1>
        <p class="page-subtitle">
          {{ t('统一管理 CPA 连接、实时采集、明细归档与路由插件', 'Manage CPA connection, realtime collector, retention, and router plugin') }}
        </p>
      </div>
      <NSpace>
        <NButton secondary :loading="isLoading" @click="refresh">
          <template #icon><RefreshCw :size="15" /></template>
          {{ t('刷新', 'Refresh') }}
        </NButton>
        <NButton
          v-if="activeTab === 'router'"
          secondary
          :loading="isPushingRouter"
          @click="handlePushRouterNow"
        >
          <template #icon><Send :size="15" /></template>
          {{ t('立即推送规则', 'Push Rules') }}
        </NButton>
        <NButton
          type="primary"
          :loading="activeTab === 'router' ? isSavingRouter : isSaving"
          @click="handlePrimarySave"
        >
          <template #icon><Save :size="15" /></template>
          {{
            activeTab === 'router'
              ? t('保存插件配置', 'Save Router Config')
              : t('保存系统设置', 'Save Settings')
          }}
        </NButton>
      </NSpace>
    </div>

    <!-- System Health KPI Strip -->
    <div class="metric-grid settings-metrics">
      <div class="metric-card" :class="collectorStatus?.enabled ? 'is-green' : 'is-orange'">
        <div class="metric-icon" aria-hidden="true">
          <Power :size="20" :stroke-width="2.2" />
        </div>
        <div class="metric-label">{{ t('实时采集', 'Realtime Collector') }}</div>
        <div class="metric-value">{{ collectorEnabledText }}</div>
        <div class="metric-footnote">{{ collectorRunningText }}</div>
      </div>

      <div class="metric-card" :class="remoteStatusType === 'success' ? 'is-teal' : 'is-warning'">
        <div class="metric-icon" aria-hidden="true">
          <Server :size="20" :stroke-width="2.2" />
        </div>
        <div class="metric-label">{{ t('远端 CPA 状态', 'Remote CPA') }}</div>
        <div class="metric-value">{{ remoteStatusText }}</div>
        <div class="metric-footnote">
          {{ cpaVersionText ? `CLIProxyAPI · ${cpaVersionText}` : 'CLIProxyAPI' }}
        </div>
      </div>

      <div class="metric-card is-blue">
        <div class="metric-icon" aria-hidden="true">
          <Database :size="20" :stroke-width="2.2" />
        </div>
        <div class="metric-label">{{ t('累计写入记录', 'Records Written') }}</div>
        <div class="metric-value">{{ formatInteger(collectorStatus?.records_collected ?? 0) }}</div>
        <div class="metric-footnote">{{ t(`保留 ${settingsForm.usage_retention_days} 天明细`, `${settingsForm.usage_retention_days}d detail retention`) }}</div>
      </div>

      <div
        class="metric-card is-purple metric-card-interactive"
        role="button"
        tabindex="0"
        @click="handleTabChange('router')"
        @keyup.enter="handleTabChange('router')"
      >
        <div class="metric-icon" aria-hidden="true">
          <Router :size="20" :stroke-width="2.2" />
        </div>
        <div class="metric-label">{{ t('路由插件密钥', 'Router Plugin Keys') }}</div>
        <div class="metric-value">
          {{
            routerSync
              ? `${formatInteger(routerSync.eligible_key_count)} / ${formatInteger(routerSync.active_key_count)}`
              : '-'
          }}
        </div>
        <div class="metric-footnote">
          {{
            routerSync
              ? t(
                `规则 v${routerSync.rules_version} · ${routerSync.default_allow_unbound ? '未绑定放行' : '未绑定拦截'}`,
                `Rules v${routerSync.rules_version} · ${routerSync.default_allow_unbound ? 'unbound allowed' : 'unbound blocked'}`,
              )
              : t('加载中', 'Loading')
          }}
        </div>
      </div>
    </div>

    <!-- Unified Settings Workspace -->
    <section class="panel settings-workspace">
      <NTabs
        :value="activeTab"
        type="line"
        size="large"
        class="settings-tabs"
        @update:value="handleTabChange"
      >
        <!-- Tab 1: Connection & Collector -->
        <NTabPane name="connection">
          <template #tab>
            <span class="tab-label">
              <Link2 :size="15" />
              {{ t('连接与采集', 'Connection & Collector') }}
            </span>
          </template>

          <div class="tab-split-layout">
            <div class="settings-main-col">
              <div class="sub-card">
                <div class="sub-card-head">
                  <div>
                    <h2 class="sub-card-title">{{ t('CPA 连接与入口', 'CPA Connection & Entry') }}</h2>
                    <p class="sub-card-desc">
                      {{ t('配置与 CLIProxyAPI 通信的管理端点及浏览器访问入口。', 'Configure CLIProxyAPI management endpoints and browser entry URLs.') }}
                    </p>
                  </div>
                </div>

                <NForm :model="settingsForm" label-placement="top" size="medium">
                  <div class="form-grid-2">
                    <NFormItem :label="t('CLIProxyAPI 管理地址', 'CLIProxyAPI Management URL')">
                      <div class="field-with-hint">
                        <NInput
                          v-model:value="settingsForm.cliaproxy_url"
                          placeholder="http://127.0.0.1:8317"
                        />
                        <span class="field-hint">
                          {{ t('用于实时用量订阅、密钥同步及凭证/供应商管理接口。', 'Used for usage streams, key sync, and management APIs.') }}
                        </span>
                      </div>
                    </NFormItem>

                    <NFormItem :label="t('管理密钥', 'Management Key')">
                      <div class="field-with-hint">
                        <NInput
                          v-model:value="settingsForm.management_key"
                          type="password"
                          show-password-on="mousedown"
                          :placeholder="t('请输入 CLIProxyAPI 管理密钥', 'Enter CLIProxyAPI management key')"
                        />
                        <span class="field-hint">
                          {{ t('与 CPA config.yaml 中的 secret-key 保持一致。', 'Must match secret-key in CPA config.yaml.') }}
                        </span>
                      </div>
                    </NFormItem>

                    <NFormItem :label="t('模型请求地址', 'Model Request URL')">
                      <div class="field-with-hint">
                        <NInput
                          v-model:value="settingsForm.model_request_url"
                          :placeholder="t('例如：http://192.168.26.50:8317', 'e.g. http://192.168.26.50:8317')"
                        />
                        <span class="field-hint">
                          {{ t('仅用于 API 密钥页「请求测试」生成外网示例地址。', 'Used to generate request examples on the API Keys page.') }}
                        </span>
                      </div>
                    </NFormItem>

                    <NFormItem :label="t('CPA 控制台入口地址', 'CPA Admin Entry URL')">
                      <div class="field-with-hint">
                        <NInput
                          v-model:value="settingsForm.cpa_entry_url"
                          :placeholder="t('例如：http://192.168.26.50:8317/management.html', 'e.g. http://192.168.26.50:8317/management.html')"
                        />
                        <span class="field-hint">
                          {{ t('左侧菜单「CPA 管理」点击后在新标签页打开此地址。', 'Opened in a new tab from the sidebar CPA Admin link.') }}
                        </span>
                      </div>
                    </NFormItem>
                  </div>
                </NForm>
              </div>

              <div class="sub-card">
                <div class="sub-card-head">
                  <div>
                    <h2 class="sub-card-title">{{ t('实时用量采集', 'Realtime Usage Collector') }}</h2>
                    <p class="sub-card-desc">
                      {{ t('控制本地用量事件流订阅开关与异常重连节奏。', 'Control local usage stream ingestion and reconnect interval.') }}
                    </p>
                  </div>
                </div>

                <div class="collector-controls-grid">
                  <div class="policy-switch-card">
                    <div class="policy-switch-copy">
                      <strong>{{ t('开启实时采集', 'Enable Realtime Collection') }}</strong>
                      <span>{{ t('持续同步 CPA 请求记录并驱动计划余额扣减与统计。', 'Stream CPA usage records into local ledger and plan balances.') }}</span>
                    </div>
                    <NSwitch v-model:value="settingsForm.collector_enabled" />
                  </div>

                  <div class="compact-input-card">
                    <label class="compact-label">{{ t('断线重试间隔（秒）', 'Retry Interval (sec)') }}</label>
                    <NInputNumber
                      v-model:value="settingsForm.retry_interval_seconds"
                      :min="1"
                      :max="300"
                      style="width: 100%"
                    />
                  </div>
                </div>
              </div>
            </div>

            <!-- Right Telemetry Column -->
            <aside class="settings-side-col">
              <div class="sub-card telemetry-card">
                <div class="sub-card-head">
                  <div class="telemetry-title-row">
                    <Activity :size="16" />
                    <h2 class="sub-card-title">{{ t('采集运行状态', 'Collector Telemetry') }}</h2>
                  </div>
                  <NTag :type="collectorStatus?.running ? 'success' : 'default'" size="small" :bordered="false" round>
                    {{ collectorRunningText }}
                  </NTag>
                </div>

                <div class="kv-list">
                  <div class="kv-row">
                    <span class="kv-label">{{ t('CPA 版本', 'CPA version') }}</span>
                    <NTag
                      v-if="cpaVersionText"
                      type="info"
                      size="small"
                      :bordered="false"
                    >
                      {{ cpaVersionText }}
                    </NTag>
                    <span v-else class="kv-val kv-muted">{{ t('未采集', 'Unavailable') }}</span>
                  </div>
                  <div class="kv-row">
                    <span class="kv-label">{{ t('本地采集开关', 'Local switch') }}</span>
                    <NTag :type="collectorStatus?.enabled ? 'success' : 'default'" size="small" :bordered="false">
                      {{ collectorEnabledText }}
                    </NTag>
                  </div>
                  <div class="kv-row">
                    <span class="kv-label">{{ t('远端 CPA 开关', 'Remote switch') }}</span>
                    <NTag :type="remoteStatusType" size="small" :bordered="false">
                      {{ remoteStatusText }}
                    </NTag>
                  </div>
                  <div class="kv-row">
                    <span class="kv-label">{{ t('累计写入记录', 'Records written') }}</span>
                    <strong class="kv-val">{{ formatInteger(collectorStatus?.records_collected ?? 0) }}</strong>
                  </div>
                  <div class="kv-row">
                    <span class="kv-label">{{ t('订阅连接时间', 'Subscribed at') }}</span>
                    <span class="kv-val">{{ formatDateTime(collectorStatus?.last_poll_at ?? null) }}</span>
                  </div>
                  <div class="kv-row">
                    <span class="kv-label">{{ t('最后成功写入', 'Last success') }}</span>
                    <span class="kv-val">{{ formatDateTime(collectorStatus?.last_success_at ?? null) }}</span>
                  </div>
                </div>

                <NAlert
                  v-if="collectorStatus?.last_error"
                  type="warning"
                  :bordered="false"
                  class="telemetry-alert"
                >
                  {{ serverText(collectorStatus.last_error, '采集异常', 'Collector error') }}
                </NAlert>
              </div>
            </aside>
          </div>
        </NTabPane>

        <!-- Tab 2: Router Plugin -->
        <NTabPane name="router">
          <template #tab>
            <span class="tab-label">
              <Router :size="15" />
              {{ t('路由插件', 'Router Plugin') }}
              <NTag v-if="routerSync" size="tiny" :bordered="false" round type="info">
                v{{ routerSync.rules_version }}
              </NTag>
            </span>
          </template>

          <div class="tab-split-layout router-layout">
            <div class="settings-main-col">
              <div class="sub-card">
                <div class="sub-card-head">
                  <div>
                    <h2 class="sub-card-title">{{ t('cpa-pool-router 插件集成', 'cpa-pool-router Integration') }}</h2>
                    <p class="sub-card-desc">
                      {{
                        t(
                          '用户创建的每把 API 密钥自动享受其所属全部计划；插件通过内存快照实现纳秒级选号与隔离。',
                          'Each user API key automatically accesses all assigned plans via in-memory routing snapshots.',
                        )
                      }}
                    </p>
                  </div>
                </div>

                <NForm label-placement="top" size="medium">
                  <NFormItem :label="t('同步令牌 (X-Router-Token)', 'Sync Token (X-Router-Token)')">
                    <div class="token-row">
                      <NInput
                        :value="routerSync?.sync_token ?? ''"
                        readonly
                        class="mono-input"
                      />
                      <NButton
                        secondary
                        @click="copyText(routerSync?.sync_token ?? '', '同步令牌', 'Sync token')"
                      >
                        <template #icon><Copy :size="14" /></template>
                        {{ t('复制', 'Copy') }}
                      </NButton>
                      <NPopconfirm @positive-click="saveRouterConfig(true)">
                        <template #trigger>
                          <NButton secondary type="warning" :loading="isSavingRouter">
                            <template #icon><RotateCcw :size="14" /></template>
                            {{ t('重置', 'Rotate') }}
                          </NButton>
                        </template>
                        {{ t('重置后需同步更新 CPA config.yaml 中的 sync_token，确认？', 'You must update sync_token in CPA config.yaml after rotation. Continue?') }}
                      </NPopconfirm>
                    </div>
                  </NFormItem>

                  <NFormItem :label="t('插件主动推送地址', 'Plugin Push URL')">
                    <div class="field-with-hint">
                      <NInput
                        v-model:value="routerForm.plugin_push_url"
                        placeholder="http://127.0.0.1:8317/v0/management/plugins/cpa-pool-router/sync"
                      />
                      <span class="field-hint">
                        {{ t('留空则自动基于 CLIProxyAPI 管理地址推导插件同步端点。', 'Leave blank to auto-derive from the CLIProxyAPI management URL.') }}
                      </span>
                    </div>
                  </NFormItem>

                  <div class="policy-switch-card router-policy-card">
                    <div class="policy-switch-copy">
                      <strong class="policy-title-with-icon">
                        <ShieldCheck :size="15" />
                        {{ t('允许未绑定密钥放行', 'Allow Unbound Keys') }}
                      </strong>
                      <span>
                        {{
                          t(
                            '默认关闭：未绑定至任何计划用户的 API 密钥将被路由插件直接拦截，防止额度绕过。',
                            'Off by default: API keys not bound to any plan user are rejected by the router plugin.',
                          )
                        }}
                      </span>
                    </div>
                    <NSwitch v-model:value="routerForm.default_allow_unbound" />
                  </div>
                </NForm>

                <div class="router-sync-footer">
                  <div class="push-meta">
                    <span class="push-meta-item">
                      <CheckCircle2 v-if="routerSync?.last_push_at && !routerSync?.last_push_error" :size="14" class="icon-ok" />
                      {{ t('最近推送：', 'Last push: ') }}
                      <strong>{{ formatDateTime(routerSync?.last_push_at ?? null) }}</strong>
                    </span>
                    <span class="push-meta-item">
                      {{ t('生效密钥：', 'Eligible keys: ') }}
                      <strong>
                        {{
                          routerSync
                            ? `${formatInteger(routerSync.eligible_key_count)} / ${formatInteger(routerSync.active_key_count)}`
                            : '-'
                        }}
                      </strong>
                    </span>
                  </div>
                </div>

                <NAlert
                  v-if="routerSync?.last_push_error"
                  type="error"
                  :bordered="false"
                  class="telemetry-alert"
                >
                  {{ routerSync.last_push_error }}
                </NAlert>
              </div>
            </div>

            <!-- Right YAML Snippet Column -->
            <aside class="settings-side-col">
              <div class="code-card">
                <div class="code-card-head">
                  <div class="code-card-title">
                    <span>config.yaml</span>
                    <NTag size="tiny" :bordered="false" type="success">
                      cpa-pool-router
                    </NTag>
                  </div>
                  <NButton
                    size="tiny"
                    secondary
                    @click="copyText(routerSync?.config_yaml_snippet ?? '', 'YAML 配置片段', 'YAML snippet')"
                  >
                    <template #icon><Copy :size="13" /></template>
                    {{ t('复制配置', 'Copy YAML') }}
                  </NButton>
                </div>
                <pre class="code-card-body">{{ routerSync?.config_yaml_snippet || '# Loading...' }}</pre>
              </div>

              <div class="sub-card compact-guide-card">
                <h3 class="guide-title">{{ t('接入要点', 'Setup Notes') }}</h3>
                <ul class="guide-list">
                  <li>{{ t('将编译好的 cpa-pool-router.so 放入 CPA 的 plugins 目录。', 'Place compiled cpa-pool-router.so into CPA plugins directory.') }}</li>
                  <li>{{ t('将上方 YAML 片段合入 CPA config.yaml 并重启 CPA。', 'Merge the YAML snippet into CPA config.yaml and restart CPA.') }}</li>
                  <li>{{ t('计划成员或余额变更时会自动推送，也可点击右上角「立即推送规则」。', 'Changes push automatically; click Push Rules anytime to force sync.') }}</li>
                </ul>
              </div>
            </aside>
          </div>
        </NTabPane>

        <!-- Tab 3: Retention & Snapshots -->
        <NTabPane name="retention">
          <template #tab>
            <span class="tab-label">
              <HardDrive :size="15" />
              {{ t('明细与快照', 'Retention & Snapshots') }}
            </span>
          </template>

          <div class="tab-split-layout">
            <div class="settings-main-col">
              <div class="sub-card">
                <div class="sub-card-head">
                  <div>
                    <h2 class="sub-card-title">{{ t('请求明细保留与每日快照', 'Detail Retention & Daily Snapshots') }}</h2>
                    <p class="sub-card-desc">
                      {{ t('平衡本地数据库体积与历史计费准确性。', 'Balance local SQLite footprint with accurate historical billing.') }}
                    </p>
                  </div>
                </div>

                <NForm :model="settingsForm" label-placement="top" size="medium">
                  <div class="form-grid-2">
                    <NFormItem :label="t('明细保留天数', 'Detail Retention Period')">
                      <div class="field-with-hint">
                        <NSelect
                          v-model:value="settingsForm.usage_retention_days"
                          :options="retentionOptions"
                        />
                        <span class="field-hint">
                          {{ t('超过所选天数的单条明细将自动清理，历史汇总快照不受影响。', 'Raw records older than this window are pruned; daily snapshots remain intact.') }}
                        </span>
                      </div>
                    </NFormItem>

                    <NFormItem :label="t('每日快照合并时间（北京时间）', 'Daily Snapshot Time (CST)')">
                      <div class="field-with-hint">
                        <NTimePicker
                          v-model:formatted-value="settingsForm.usage_snapshot_time"
                          format="HH:mm"
                          value-format="HH:mm"
                          :clearable="false"
                          style="width: 100%"
                        />
                        <span class="field-hint">
                          {{ t('按日期、用户、密钥、供应商、模型与端点汇总昨日及更早调用。', 'Summarizes prior days by date, user, key, provider, model, and endpoint.') }}
                        </span>
                      </div>
                    </NFormItem>
                  </div>
                </NForm>

                <div class="info-note-box">
                  <ul class="guide-list">
                    <li>{{ t('今日用量始终基于实时明细统计，昨日及更早日期自动使用快照加速查询。', 'Today stays live from raw details; prior dates query fast daily snapshots.') }}</li>
                    <li>{{ t('延迟到达的历史请求会自动补入对应日期快照，不会遗漏统计。', 'Late-arriving historical usage automatically merges into its day snapshot.') }}</li>
                  </ul>
                </div>
              </div>
            </div>

            <aside class="settings-side-col">
              <div class="sub-card maintenance-card">
                <div class="sub-card-head">
                  <div>
                    <h2 class="sub-card-title">{{ t('重建历史快照', 'Rebuild Snapshots') }}</h2>
                    <p class="sub-card-desc">
                      {{ t('修改模型单价后，可按当前价格重新计算保留期内的历史快照。', 'Recalculate retained-detail snapshots after updating model prices.') }}
                    </p>
                  </div>
                </div>
                <p class="maintenance-note">
                  {{
                    t(
                      '更早且原始明细已清理的快照将保持原值不变；重建过程仅重算统计视图，不会重复扣减用户计划余额或密钥限额。',
                      'Older snapshots whose raw details were pruned remain untouched; rebuilding never double-charges balances or key limits.',
                    )
                  }}
                </p>
                <NButton
                  secondary
                  block
                  :loading="isRefreshingSnapshots"
                  :disabled="isLoading || isSaving"
                  @click="rebuildSnapshots"
                >
                  <template #icon><RefreshCw :size="15" /></template>
                  {{ t('立即刷新快照', 'Refresh Snapshots Now') }}
                </NButton>
              </div>
            </aside>
          </div>
        </NTabPane>
      </NTabs>
    </section>
  </section>
</template>

<style scoped>
.settings-metrics {
  grid-template-columns: repeat(4, minmax(150px, 1fr));
}

.metric-card-interactive {
  cursor: pointer;
  transition: border-color 160ms ease, transform 160ms ease, box-shadow 160ms ease;
}

.metric-card-interactive:hover {
  border-color: color-mix(in srgb, var(--cpa-accent-purple) 45%, var(--cpa-border));
  box-shadow: var(--cpa-shadow-soft);
  transform: translateY(-1px);
}

.settings-workspace {
  padding: 6px 20px 22px;
}

.settings-tabs :deep(.n-tabs-nav) {
  margin-bottom: 18px;
}

.tab-label {
  display: inline-flex;
  align-items: center;
  gap: 7px;
  font-weight: 650;
}

.tab-split-layout {
  display: grid;
  grid-template-columns: minmax(0, 1.55fr) minmax(300px, 0.95fr);
  gap: 18px;
  align-items: start;
}

.router-layout {
  grid-template-columns: minmax(0, 1.15fr) minmax(320px, 1fr);
}

.settings-main-col,
.settings-side-col {
  display: flex;
  flex-direction: column;
  gap: 16px;
  min-width: 0;
}

.sub-card {
  padding: 18px 20px;
  border: 1px solid var(--cpa-border);
  border-radius: var(--cpa-radius);
  background: var(--cpa-surface-raised);
}

.sub-card-head {
  display: flex;
  align-items: flex-start;
  justify-content: space-between;
  gap: 12px;
  margin-bottom: 16px;
}

.sub-card-title {
  margin: 0;
  color: var(--cpa-text-strong);
  font-size: 15px;
  font-weight: 720;
  line-height: 1.3;
}

.sub-card-desc {
  margin: 4px 0 0;
  color: var(--cpa-text-muted);
  font-size: 12.5px;
  line-height: 1.45;
}

.form-grid-2 {
  display: grid;
  grid-template-columns: repeat(2, minmax(0, 1fr));
  gap: 6px 16px;
}

.field-with-hint {
  display: flex;
  flex-direction: column;
  gap: 5px;
  width: 100%;
  min-width: 0;
}

.field-hint {
  color: var(--cpa-text-muted);
  font-size: 12px;
  line-height: 1.4;
}

.collector-controls-grid {
  display: grid;
  grid-template-columns: minmax(0, 1.5fr) minmax(170px, 0.7fr);
  gap: 14px;
  align-items: stretch;
}

.policy-switch-card {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 14px;
  padding: 13px 15px;
  border: 1px solid var(--cpa-border);
  border-radius: var(--cpa-radius-sm);
  background: var(--cpa-surface-muted);
}

.policy-switch-copy {
  display: flex;
  flex-direction: column;
  gap: 3px;
  min-width: 0;
}

.policy-switch-copy strong {
  color: var(--cpa-text-strong);
  font-size: 13.5px;
  font-weight: 680;
}

.policy-switch-copy span {
  color: var(--cpa-text-muted);
  font-size: 12px;
  line-height: 1.4;
}

.policy-title-with-icon {
  display: inline-flex;
  align-items: center;
  gap: 6px;
}

.compact-input-card {
  display: flex;
  flex-direction: column;
  justify-content: center;
  gap: 6px;
  padding: 11px 14px;
  border: 1px solid var(--cpa-border);
  border-radius: var(--cpa-radius-sm);
  background: var(--cpa-surface-muted);
}

.compact-label {
  color: var(--cpa-text-muted);
  font-size: 12px;
  font-weight: 600;
}

.telemetry-title-row {
  display: inline-flex;
  align-items: center;
  gap: 8px;
  color: var(--cpa-text-strong);
}

.kv-list {
  display: flex;
  flex-direction: column;
}

.kv-row {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
  padding: 10px 0;
  border-top: 1px solid var(--cpa-border);
  font-size: 13px;
}

.kv-row:first-child {
  border-top: none;
  padding-top: 2px;
}

.kv-row:last-child {
  padding-bottom: 2px;
}

.kv-label {
  color: var(--cpa-text-muted);
}

.kv-val {
  color: var(--cpa-text-strong);
  font-variant-numeric: tabular-nums;
  text-align: right;
}

.kv-muted {
  color: var(--cpa-text-muted);
}

.telemetry-alert {
  margin-top: 14px;
}

.token-row {
  display: flex;
  align-items: center;
  gap: 8px;
  width: 100%;
}

.mono-input {
  flex: 1;
  min-width: 0;
  font-family: "Cascadia Mono", "SFMono-Regular", Consolas, monospace;
}

.router-policy-card {
  margin-top: 4px;
}

.router-sync-footer {
  margin-top: 16px;
  padding-top: 14px;
  border-top: 1px solid var(--cpa-border);
}

.push-meta {
  display: flex;
  flex-wrap: wrap;
  gap: 10px 20px;
  font-size: 12.5px;
  color: var(--cpa-text-muted);
}

.push-meta-item {
  display: inline-flex;
  align-items: center;
  gap: 5px;
}

.push-meta-item strong {
  color: var(--cpa-text-strong);
  font-variant-numeric: tabular-nums;
}

.icon-ok {
  color: var(--cpa-success);
}

.code-card {
  overflow: hidden;
  border: 1px solid rgba(148, 163, 184, 0.24);
  border-radius: var(--cpa-radius);
  background: #0f172a;
  color: #e2e8f0;
}

.code-card-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 10px;
  padding: 10px 14px;
  border-bottom: 1px solid rgba(148, 163, 184, 0.16);
  background: rgba(15, 23, 42, 0.9);
}

.code-card-title {
  display: inline-flex;
  align-items: center;
  gap: 8px;
  font-family: "Cascadia Mono", "SFMono-Regular", Consolas, monospace;
  font-size: 12.5px;
  font-weight: 650;
  color: #cbd5e1;
}

.code-card-body {
  margin: 0;
  padding: 14px 16px;
  overflow-x: auto;
  font-size: 12px;
  line-height: 1.6;
  color: #e2e8f0;
}

.compact-guide-card {
  padding: 15px 18px;
}

.guide-title {
  margin: 0 0 8px;
  color: var(--cpa-text-strong);
  font-size: 13.5px;
  font-weight: 700;
}

.guide-list {
  margin: 0;
  padding-left: 18px;
  display: flex;
  flex-direction: column;
  gap: 6px;
  color: var(--cpa-text-muted);
  font-size: 12.5px;
  line-height: 1.5;
}

.info-note-box {
  margin-top: 8px;
  padding: 12px 14px;
  border: 1px solid var(--cpa-border);
  border-radius: var(--cpa-radius-sm);
  background: var(--cpa-surface-muted);
}

.maintenance-note {
  margin: 0 0 16px;
  color: var(--cpa-text-muted);
  font-size: 12.5px;
  line-height: 1.55;
}

@media (max-width: 1080px) {
  .tab-split-layout,
  .router-layout {
    grid-template-columns: 1fr;
  }
}

@media (max-width: 900px) {
  .settings-metrics {
    grid-template-columns: repeat(2, minmax(0, 1fr));
  }

  .form-grid-2,
  .collector-controls-grid {
    grid-template-columns: 1fr;
  }

  .settings-workspace {
    padding: 6px 14px 16px;
  }

  .token-row {
    flex-wrap: wrap;
  }
}
</style>
