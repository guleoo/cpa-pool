<script setup lang="ts">
import { computed, h, ref, watch } from 'vue'
import {
  NAlert,
  NButton,
  NDataTable,
  NInputNumber,
  NModal,
  NSelect,
  NSpace,
  NSwitch,
  NTag,
  useMessage,
  type DataTableColumns,
} from 'naive-ui'
import { Play, Save, Sparkles } from 'lucide-vue-next'
import {
  getAutoResetState,
  triggerAutoResetCheck,
  updateAutoResetSettings,
  type AutoResetConfig,
  type AutoResetEvent,
  type AutoResetStateResponse,
  type Credential,
} from '../api/credentialsApi'
import { useI18n } from '@/shared/i18n'

const props = defineProps<{
  show: boolean
  credentials: Credential[]
}>()
const emit = defineEmits<{
  'update:show': [boolean]
  changed: [enabled: boolean]
}>()

const { t, errorText } = useI18n()
const message = useMessage()

const loading = ref(false)
const saving = ref(false)
const checking = ref(false)
const state = ref<AutoResetStateResponse | null>(null)
const draft = ref<AutoResetConfig>({
  enabled: false,
  check_interval_minutes: 10,
  min_value_ratio: 0.5,
  trigger_remaining_percent: 5,
  expiry_boost_hours: 48,
  excluded_auth_indexes: [],
})

const codexOptions = computed(() =>
  props.credentials
    .filter((item) => item.provider === 'codex' && item.auth_index)
    .map((item) => ({
      label: item.note
        ? `${item.note} (${item.account || item.name})`
        : item.account || item.name,
      value: item.auth_index,
    })),
)

function cloneCfg(cfg: AutoResetConfig): AutoResetConfig {
  return {
    enabled: Boolean(cfg.enabled),
    check_interval_minutes: Number(cfg.check_interval_minutes) || 10,
    min_value_ratio: Number(cfg.min_value_ratio) || 0.5,
    trigger_remaining_percent:
      typeof cfg.trigger_remaining_percent === 'number'
        ? cfg.trigger_remaining_percent
        : 5,
    expiry_boost_hours:
      typeof cfg.expiry_boost_hours === 'number' ? cfg.expiry_boost_hours : 48,
    excluded_auth_indexes: [...(cfg.excluded_auth_indexes ?? [])],
  }
}

async function fetchState() {
  loading.value = true
  try {
    const res = await getAutoResetState()
    state.value = res
    draft.value = cloneCfg(res.config)
    emit('changed', res.config.enabled)
  } catch (err) {
    message.error(
      errorText(err, '加载自动重置卡配置失败', 'Failed to load auto-reset settings'),
    )
  } finally {
    loading.value = false
  }
}

async function save() {
  saving.value = true
  try {
    const res = await updateAutoResetSettings(draft.value)
    state.value = res
    draft.value = cloneCfg(res.config)
    emit('changed', res.config.enabled)
    message.success(t('自动重置卡配置已保存', 'Auto-reset settings saved'))
  } catch (err) {
    message.error(
      errorText(err, '保存自动重置卡配置失败', 'Failed to save auto-reset settings'),
    )
  } finally {
    saving.value = false
  }
}

async function checkNow() {
  checking.value = true
  try {
    await triggerAutoResetCheck()
    message.success(t('已触发立即评估', 'Immediate evaluation triggered'))
    window.setTimeout(() => {
      void fetchState()
    }, 800)
  } catch (err) {
    message.error(
      errorText(err, '触发评估失败', 'Failed to trigger evaluation'),
    )
  } finally {
    checking.value = false
  }
}

watch(
  () => props.show,
  (open) => {
    if (open) void fetchState()
  },
)

function formatUnix(sec: number | undefined): string {
  if (!sec || sec <= 0) return '—'
  const d = new Date(sec * 1000)
  return `${d.toLocaleDateString()} ${d.toLocaleTimeString([], { hour: '2-digit', minute: '2-digit', second: '2-digit' })}`
}

const events = computed(() => [...(state.value?.events ?? [])].reverse())

const eventColumns = computed<DataTableColumns<AutoResetEvent>>(() => [
  {
    title: t('时间', 'Time'),
    key: 'time',
    width: 155,
    render: (row) => formatUnix(row.time),
  },
  {
    title: t('凭证', 'Credential'),
    key: 'account',
    ellipsis: { tooltip: true },
    render: (row) => row.account || row.name,
  },
  {
    title: t('性价比系数', 'Value Ratio'),
    key: 'value_ratio',
    width: 105,
    render: (row) => `${row.value_ratio.toFixed(2)} / ${row.threshold.toFixed(2)}`,
  },
  {
    title: t('结果', 'Result'),
    key: 'action',
    width: 95,
    render: (row) =>
      h(
        NTag,
        {
          size: 'small',
          round: true,
          bordered: false,
          type: row.action === 'auto_reset' ? 'success' : 'error',
        },
        {
          default: () =>
            row.action === 'auto_reset'
              ? t('已重置', 'Reset')
              : t('失败', 'Failed'),
        },
      ),
  },
  {
    title: t('说明', 'Reason'),
    key: 'reason',
    ellipsis: { tooltip: true },
  },
])
</script>

<template>
  <n-modal
    :show="show"
    preset="card"
    :style="{ width: 'min(720px, calc(100vw - 32px))', maxHeight: '88vh' }"
    :content-style="{ maxHeight: '72vh', overflowY: 'auto' }"
    :title="t('自动使用重置卡（性价比策略）', 'Auto-Use Reset Card (Value Ratio)')"
    @update:show="emit('update:show', $event)"
  >
    <n-space vertical :size="14">
      <n-alert type="info" :show-icon="false">
        <div class="formula-box">
          <strong>{{ t('性价比系数公式', 'Value Ratio Formula') }}</strong>
          <p>
            {{
              t(
                '基础性价比 = 周已用比例 × (距周自然重置剩余时间 ÷ 周总时长)。当最早重置卡处于临期加速窗口内时按临期系数加权；若重置卡将在周自然重置前过期，则至少按周已用比例计算，避免重置卡白白作废。',
                'Base ratio = weekly used ratio × (time until weekly reset / weekly window length). Near-expiry cards receive a linear boost; if a card expires before the weekly reset, its value is at least the weekly used ratio.',
              )
            }}
          </p>
        </div>
      </n-alert>

      <n-alert v-if="state?.last_error" type="error" :show-icon="false">
        {{ state.last_error }}
      </n-alert>

      <div class="auto-reset-grid">
        <div class="field-item field-toggle">
          <div>
            <span class="field-label">{{ t('启用自动使用重置卡', 'Enable Auto Reset Card') }}</span>
            <small>
              {{
                t(
                  '仅对有可用重置卡且满足性价比阈值的 Codex 凭证生效',
                  'Applies only to Codex credentials with available reset credits meeting the threshold',
                )
              }}
            </small>
          </div>
          <n-switch v-model:value="draft.enabled" :disabled="loading || saving" />
        </div>

        <div class="field-item">
          <span class="field-label">{{ t('性价比系数阈值 (0.05 – 1.00)', 'Min Value Ratio (0.05 – 1.00)') }}</span>
          <n-input-number
            v-model:value="draft.min_value_ratio"
            :min="0.05"
            :max="1"
            :step="0.05"
            :precision="2"
            :disabled="loading || saving"
          />
        </div>

        <div class="field-item">
          <span class="field-label">{{ t('周剩余额度触发阈值 (%)', 'Weekly Remaining Trigger (%)') }}</span>
          <n-input-number
            v-model:value="draft.trigger_remaining_percent"
            :min="0"
            :max="100"
            :step="1"
            :precision="1"
            :disabled="loading || saving"
          />
        </div>

        <div class="field-item">
          <span class="field-label">{{ t('检查间隔 (分钟)', 'Check Interval (min)') }}</span>
          <n-input-number
            v-model:value="draft.check_interval_minutes"
            :min="1"
            :max="1440"
            :precision="0"
            :disabled="loading || saving"
          />
        </div>

        <div class="field-item">
          <span class="field-label">{{ t('临期加速窗口 (小时)', 'Expiry Boost Window (hours)') }}</span>
          <n-input-number
            v-model:value="draft.expiry_boost_hours"
            :min="0"
            :max="720"
            :precision="0"
            :disabled="loading || saving"
          />
        </div>

        <div class="field-item field-full">
          <span class="field-label">{{ t('排除凭证（不自动消耗重置卡）', 'Excluded Credentials') }}</span>
          <n-select
            v-model:value="draft.excluded_auth_indexes"
            multiple
            clearable
            filterable
            :options="codexOptions"
            :disabled="loading || saving"
            :placeholder="t('选择不参与自动重置的 Codex 凭证', 'Select Codex credentials to exclude')"
          />
        </div>
      </div>

      <div class="actions-bar">
        <span class="meta-text">
          {{
            state?.last_checked
              ? `${t('上次检查', 'Last check')}: ${formatUnix(state.last_checked)}`
              : t('尚未执行检查', 'Not checked yet')
          }}
        </span>
        <n-space>
          <n-button
            secondary
            :loading="checking || Boolean(state?.running)"
            :disabled="!draft.enabled || saving"
            @click="checkNow"
          >
            <Play :size="14" />
            {{ t('立即评估', 'Evaluate Now') }}
          </n-button>
          <n-button type="primary" :loading="saving" @click="save">
            <Save :size="14" />
            {{ t('保存配置', 'Save') }}
          </n-button>
        </n-space>
      </div>

      <div class="events-section">
        <div class="events-title">
          <Sparkles :size="14" />
          <span>{{ t('自动重置记录', 'Auto-Reset History') }} ({{ events.length }})</span>
        </div>
        <n-data-table
          size="small"
          :columns="eventColumns"
          :data="events"
          :bordered="false"
          :pagination="{ pageSize: 6 }"
        />
      </div>
    </n-space>
  </n-modal>
</template>

<style scoped>
.formula-box strong {
  display: block;
  margin-bottom: 4px;
  font-size: 13px;
}
.formula-box p {
  margin: 0;
  font-size: 12px;
  line-height: 1.55;
  color: var(--cpa-text-muted);
}
.auto-reset-grid {
  display: grid;
  grid-template-columns: 1fr 1fr;
  gap: 12px 16px;
}
.field-item {
  display: flex;
  flex-direction: column;
  gap: 6px;
}
.field-toggle {
  grid-column: 1 / -1;
  flex-direction: row;
  align-items: center;
  justify-content: space-between;
  padding: 10px 12px;
  border-radius: 8px;
  background: var(--cpa-surface-muted);
}
.field-toggle small {
  display: block;
  margin-top: 2px;
  font-size: 12px;
  color: var(--cpa-text-muted);
}
.field-full {
  grid-column: 1 / -1;
}
.field-label {
  font-size: 13px;
  font-weight: 500;
}
.actions-bar {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
  flex-wrap: wrap;
}
.meta-text {
  font-size: 12px;
  color: var(--cpa-text-muted);
}
.events-section {
  display: flex;
  flex-direction: column;
  gap: 8px;
}
.events-title {
  display: flex;
  align-items: center;
  gap: 6px;
  font-size: 13px;
  font-weight: 600;
}
@media (max-width: 600px) {
  .auto-reset-grid {
    grid-template-columns: 1fr;
  }
}
</style>
