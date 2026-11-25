<script setup lang="ts">
import { computed, onMounted, reactive, ref } from 'vue'
import {
  NAlert,
  NButton,
  NDescriptions,
  NDescriptionsItem,
  NForm,
  NFormItem,
  NInput,
  NInputNumber,
  NSelect,
  NSpace,
  NTimePicker,
  NSwitch,
  NTag,
  useMessage,
} from 'naive-ui'
import { Activity, Database, Power, RefreshCw, Server } from 'lucide-vue-next'

import {
  getCollectorStatus,
  getSettings,
  refreshUsageSnapshots,
  updateSettings,
} from '@/features/settings/api/settingsApi'
import { setAppUiSettings } from '@/features/settings/state/appUiSettings'
import { useI18n } from '@/shared/i18n'
import type { CollectorStatus, SettingsUpdatePayload } from '@/shared/types/api'
import { formatDateTime, formatInteger } from '@/shared/utils/format'

const message = useMessage()
const { errorText, serverText, t } = useI18n()
const isLoading = ref(false)
const isSaving = ref(false)
const isRefreshingSnapshots = ref(false)
const collectorStatus = ref<CollectorStatus | null>(null)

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

const retentionOptions = computed(() => [7, 14, 30].map((days) => ({
  label: t(`${days} 天`, `${days} days`),
  value: days,
})))

const remoteStatusType = computed(() => {
  if (collectorStatus.value?.remote_enabled === true) {
    return 'success'
  }
  if (collectorStatus.value?.remote_enabled === false) {
    return 'error'
  }
  return 'warning'
})

const remoteStatusText = computed(() => {
  if (collectorStatus.value?.remote_enabled === true) {
    return t('开启', 'On')
  }
  if (collectorStatus.value?.remote_enabled === false) {
    return t('关闭', 'Off')
  }
  return t('未知', 'Unknown')
})

const collectorEnabledText = computed(() => (collectorStatus.value?.enabled ? t('开启', 'On') : t('关闭', 'Off')))
const collectorRunningText = computed(() => (collectorStatus.value?.running ? t('运行中', 'Running') : t('空闲', 'Idle')))

async function refresh() {
  isLoading.value = true
  try {
    const [settings, status] = await Promise.all([
      getSettings(),
      getCollectorStatus(),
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
    setAppUiSettings(settings)
    collectorStatus.value = status
  } catch (error) {
    message.error(errorText(error, '加载设置失败', 'Failed to load settings'))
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
    message.success(t('设置已保存', 'Settings saved'))
    await refresh()
  } catch (error) {
    message.error(errorText(error, '保存设置失败', 'Failed to save settings'))
  } finally {
    isSaving.value = false
  }
}

async function rebuildSnapshots() {
 if (isRefreshingSnapshots.value) return
 isRefreshingSnapshots.value = true
 try {
  await refreshUsageSnapshots()
  message.success(t('快照已刷新', 'Snapshots refreshed'))
 } catch (error) {
  message.error(errorText(error, '刷新快照失败', 'Failed to refresh snapshots'))
 } finally {
  isRefreshingSnapshots.value = false
 }
}

onMounted(refresh)
</script>

<template>
  <section class="page">
    <div class="page-header">
      <div>
        <h1 class="page-title">{{ t('系统设置', 'System Settings') }}</h1>
        <p class="page-subtitle">{{ t('管理采集与请求明细保存设置', 'Manage collection and request retention settings') }}</p>
      </div>
      <NSpace>
        <NButton secondary :loading="isLoading" @click="refresh">{{ t('刷新', 'Refresh') }}</NButton>
        <NButton type="primary" :loading="isSaving" @click="saveSettings">{{ t('保存设置', 'Save settings') }}</NButton>
      </NSpace>
    </div>

    <div class="metric-grid settings-metrics">
      <div class="metric-card" :class="collectorStatus?.enabled ? 'is-green' : 'is-orange'">
        <div class="metric-icon" aria-hidden="true">
          <Power :size="20" :stroke-width="2.2" />
        </div>
        <div class="metric-label">{{ t('本地采集', 'Local collection') }}</div>
        <div class="metric-value">{{ collectorEnabledText }}</div>
        <div class="metric-footnote">{{ t('系统开关', 'System switch') }}</div>
      </div>
      <div class="metric-card" :class="collectorStatus?.running ? 'is-teal' : 'is-blue'">
        <div class="metric-icon" aria-hidden="true">
          <Activity :size="20" :stroke-width="2.2" />
        </div>
        <div class="metric-label">{{ t('运行状态', 'Run status') }}</div>
        <div class="metric-value">{{ collectorRunningText }}</div>
        <div class="metric-footnote">{{ t('采集进程', 'Collector process') }}</div>
      </div>
      <div class="metric-card" :class="remoteStatusType === 'success' ? 'is-green' : 'is-purple'">
        <div class="metric-icon" aria-hidden="true">
          <Server :size="20" :stroke-width="2.2" />
        </div>
        <div class="metric-label">{{ t('远端开关', 'Remote switch') }}</div>
        <div class="metric-value">{{ remoteStatusText }}</div>
        <div class="metric-footnote">CLIProxyAPI</div>
      </div>
      <div class="metric-card is-blue">
        <div class="metric-icon" aria-hidden="true">
          <Database :size="20" :stroke-width="2.2" />
        </div>
        <div class="metric-label">{{ t('累计写入', 'Records written') }}</div>
        <div class="metric-value">{{ formatInteger(collectorStatus?.records_collected ?? 0) }}</div>
        <div class="metric-footnote">{{ t('本地记录', 'Local records') }}</div>
      </div>
    </div>

    <section class="panel">
      <div class="panel-inner">
        <div class="snapshot-heading">
          <h2 class="section-title">{{ t('请求明细', 'Request details') }}</h2>
          <NButton secondary :loading="isRefreshingSnapshots" :disabled="isLoading || isSaving" @click="rebuildSnapshots">
            <template #icon><RefreshCw :size="16" /></template>
            {{ t('刷新快照', 'Refresh snapshots') }}
          </NButton>
        </div>
        <NForm :model="settingsForm" label-placement="top">
          <div class="form-grid">
            <NFormItem :label="t('保存时间', 'Retention period')">
              <NSelect v-model:value="settingsForm.usage_retention_days" :options="retentionOptions" />
            </NFormItem>
            <NFormItem :label="t('快照合并时间', 'Daily snapshot time')">
              <NTimePicker v-model:formatted-value="settingsForm.usage_snapshot_time" format="HH:mm" value-format="HH:mm" :clearable="false" />
            </NFormItem>
          </div>
        </NForm>
        <p class="form-help">{{ t('每天按北京时间执行，将当天 00:00 之前的调用按日期、用户、密钥、供应商、模型、端点汇总为快照。历史统计使用快照，今天仍实时统计，晚到的历史调用自动补入快照。', 'Runs daily in Beijing time and snapshots calls before today’s midnight by date, user, key, provider, model and endpoint. Historical statistics use snapshots; today remains live, and late historical calls update existing snapshots.') }}</p>
        <p class="form-help">{{ t('明细独立保留所选天数，超期删除。刷新快照按当前价格重建明细仍完整的历史日期，更早且明细已删除的快照保持不变；刷新不会再次扣减余额或密钥额度。', 'Details are retained independently for the selected number of days, then deleted. Refresh rebuilds historical days with complete details using current prices and preserves older snapshots whose details have been deleted. It never charges balances or key limits again.') }}</p>
      </div>
    </section>

    <section class="panel">
      <div class="panel-inner">
        <h2 class="section-title">{{ t('导航与入口', 'Navigation and entries') }}</h2>
        <NForm :model="settingsForm" label-placement="top">
          <div class="form-grid">
            <div class="field-stack">
              <div class="field-label">{{ t('CPA 入口地址', 'CPA entry URL') }}</div>
              <NInput
                v-model:value="settingsForm.cpa_entry_url"
                type="text"
                :placeholder="t('例如：http://192.168.26.50:8317/management.html', 'Example: http://192.168.26.50:8317/management.html')"
              />
              <div class="form-help">{{ t('管理中心「CPA 管理」按钮会跳转到该地址，请填写浏览器可直接打开的 CPA 管理页面地址。', 'The “CPA Admin” button in Admin Center opens this address. Use a CPA management page your browser can open directly.') }}</div>
            </div>
          </div>
        </NForm>
      </div>
    </section>

    <div class="grid-two">
      <section class="panel">
        <div class="panel-inner">
          <h2 class="section-title">{{ t('采集配置', 'Collection Settings') }}</h2>
          <NForm :model="settingsForm" label-placement="top">
            <div class="form-grid">
              <div class="field-stack">
                <div class="field-label">{{ t('CLIProxyAPI 地址', 'CLIProxyAPI URL') }}</div>
                <NInput v-model:value="settingsForm.cliaproxy_url" />
                <div class="form-help">{{ t('用于实时用量订阅、API Key 同步和管理接口。', 'Used for realtime usage subscriptions, API key sync, and management APIs.') }}</div>
              </div>
              <div class="field-stack">
                <div class="field-label">{{ t('模型请求地址（例如：填写CPA外网地址）', 'Model request URL (for example, CPA public URL)') }}</div>
                <NInput
                  v-model:value="settingsForm.model_request_url"
                  :placeholder="t('例如：http://192.168.26.50:8317', 'Example: http://192.168.26.50:8317')"
                />
                <div class="form-help">{{ t('仅用于 API 密钥页「请求测试」生成 URL 和示例。', 'Only used to generate URLs and examples for request tests on the API keys page.') }}</div>
              </div>
              <NFormItem :label="t('管理密钥', 'Management key')">
                <NInput
                  v-model:value="settingsForm.management_key"
                  type="password"
                  show-password-on="mousedown"
                  :placeholder="t('请输入 CLIProxyAPI 管理密钥', 'Enter the CLIProxyAPI management key')"
                />
              </NFormItem>
              <NFormItem :label="t('开启实时采集', 'Enable realtime collection')">
                <NSwitch v-model:value="settingsForm.collector_enabled" />
              </NFormItem>
              <NFormItem :label="t('重试间隔（秒）', 'Retry interval (seconds)')">
                <NInputNumber v-model:value="settingsForm.retry_interval_seconds" :min="1" />
              </NFormItem>
            </div>
          </NForm>
        </div>
      </section>

      <section class="panel">
        <div class="panel-inner">
          <h2 class="section-title">{{ t('采集状态', 'Collection Status') }}</h2>
          <NDescriptions label-placement="left" :column="1" size="small" bordered>
            <NDescriptionsItem :label="t('本地采集', 'Local collection')">
              <NTag :type="collectorStatus?.enabled ? 'success' : 'default'" size="small">
                {{ collectorStatus?.enabled ? t('开启', 'On') : t('关闭', 'Off') }}
              </NTag>
            </NDescriptionsItem>
            <NDescriptionsItem :label="t('运行状态', 'Run status')">
              <NTag :type="collectorStatus?.running ? 'success' : 'default'" size="small">
                {{ collectorStatus?.running ? t('运行中', 'Running') : t('空闲', 'Idle') }}
              </NTag>
            </NDescriptionsItem>
            <NDescriptionsItem :label="t('远端开关', 'Remote switch')">
              <NTag :type="remoteStatusType" size="small">
                {{ remoteStatusText }}
              </NTag>
            </NDescriptionsItem>
            <NDescriptionsItem :label="t('累计写入', 'Records written')">
              {{ formatInteger(collectorStatus?.records_collected ?? 0) }}
            </NDescriptionsItem>
            <NDescriptionsItem :label="t('订阅连接时间', 'Subscribed at')">
              {{ formatDateTime(collectorStatus?.last_poll_at ?? null) }}
            </NDescriptionsItem>
            <NDescriptionsItem :label="t('最后成功', 'Last success')">
              {{ formatDateTime(collectorStatus?.last_success_at ?? null) }}
            </NDescriptionsItem>
          </NDescriptions>
          <NAlert
            v-if="collectorStatus?.last_error"
            type="warning"
            :bordered="false"
            class="status-alert"
          >
            {{ serverText(collectorStatus.last_error, '采集异常', 'Collector error') }}
          </NAlert>
        </div>
      </section>
    </div>
  </section>
</template>

<style scoped>
.section-title {
  margin: 0 0 12px;
}

.settings-metrics {
  grid-template-columns: repeat(4, minmax(150px, 1fr));
}

.form-grid {
  display: grid;
  grid-template-columns: repeat(2, minmax(0, 1fr));
  gap: 18px 12px;
}

.field-stack {
  display: grid;
  gap: 6px;
  width: 100%;
  min-width: 0;
  align-content: start;
}

.snapshot-heading {
 display: flex;
 align-items: center;
 justify-content: space-between;
 gap: 12px;
 margin-bottom: 16px;
}

.snapshot-heading .section-title { margin-bottom: 0; }

.field-label {
  color: var(--cpa-text);
  font-size: 14px;
  line-height: 1.35;
}

.form-help {
  margin: 0;
  padding-left: 8px;
  border-left: 2px solid color-mix(in srgb, var(--cpa-primary) 42%, transparent);
  color: var(--cpa-text);
  font-size: 13px;
  font-weight: 600;
  line-height: 1.45;
}

.status-alert {
  margin-top: 10px;
}

@media (max-width: 900px) {
  .settings-metrics {
    grid-template-columns: repeat(2, minmax(0, 1fr));
  }

  .form-grid {
    grid-template-columns: 1fr;
  }
}

@media (max-width: 560px) {
  .settings-metrics {
    grid-template-columns: repeat(2, minmax(0, 1fr));
  }
}
</style>
