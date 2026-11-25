<script setup lang="ts">
import { NButton, NEmpty, NSkeleton, NSwitch } from 'naive-ui'
import { Check, ChevronRight, Pencil, Trash2, X } from 'lucide-vue-next'
import { useI18n } from '@/shared/i18n'
import ProviderIcon from '@/shared/components/ProviderIcon.vue'
import ProviderPriority from './ProviderPriority.vue'
import { providerEnabled, providerLabels, type ProviderRow } from '../api/providersApi'
export interface ProviderStats { success: number; failed: number; coverage: string; buckets: { success: number; failed: number; time?: string }[] }
const props = defineProps<{ rows: ProviderRow[]; loading: boolean; disabled: boolean; label: (row: ProviderRow) => string; stats: (row: ProviderRow) => ProviderStats }>()
const emit = defineEmits<{ detail: [ProviderRow]; edit: [ProviderRow]; delete: [ProviderRow]; toggle: [ProviderRow, boolean]; priority: [ProviderRow, number] }>()
const { t } = useI18n()
function models(row: ProviderRow) { return (row.config.models as unknown[] ?? []).length }
function statusData(row: ProviderRow) { const buckets = props.stats(row).buckets.slice(-20); return [...Array.from({ length: 20 - buckets.length }, () => ({ success: 0, failed: 0 })), ...buckets] }
</script>
<template>
  <div v-if="loading && !rows.length" class="loadingRows"><NSkeleton v-for="n in 4" :key="n" height="58px" /></div>
  <NEmpty v-else-if="!rows.length" :description="t('暂无提供商配置', 'No matching provider configurations')" class="emptyState" />
  <div v-else class="table" role="table" :aria-label="t('AI 提供商', 'AI providers')">
    <div class="headerRow" role="row">
      <span role="columnheader">{{ t('类型', 'Type') }}</span><span role="columnheader">{{ t('标识', 'Identity') }}</span><span role="columnheader">{{ t('接口地址', 'Base URL') }}</span>
      <span role="columnheader" class="cellModelsHeader">{{ t('模型', 'Models') }}</span><span role="columnheader" class="cellPriorityHeader">{{ t('优先级', 'Priority') }}</span><span role="columnheader" class="cellRecentHeader">{{ t('最近请求', 'Recent requests') }}</span><span role="columnheader">{{ t('启用', 'Enabled') }}</span><span role="columnheader" class="cellActionsHeader">{{ t('操作', 'Actions') }}</span>
    </div>
    <div v-for="row in rows" :key="row.id" role="row" tabindex="0" :class="['row', { rowDisabled: !providerEnabled(row) }]" :aria-label="`${providerLabels[row.kind]} ${label(row)}`" @click="emit('detail', row)" @keydown.enter.self="emit('detail', row)" @keydown.space.prevent.self="emit('detail', row)">
      <div class="cellType" role="cell"><span class="kindIconFrame"><ProviderIcon :provider="row.kind === 'interactions' ? 'gemini' : row.kind" :size="18" /></span><span class="kindLabel">{{ providerLabels[row.kind] }}</span></div>
      <div class="cellIdentity" role="cell"><div class="identityMain"><span class="identityLabel" :title="label(row)">{{ label(row) }}</span><span v-if="row.kind === 'openai'" class="identityMeta">{{ t('密钥', 'Keys') }}: {{ (row.config['api-key-entries'] as unknown[] ?? []).length }}</span></div></div>
      <div class="cellUrl" role="cell" :title="String(row.config['base-url'] ?? '')">{{ row.config['base-url'] || '—' }}</div>
      <div class="cellModels cellNumeric" role="cell"><span class="cellCaption">{{ t('模型', 'Models') }}</span>{{ models(row) }}</div>
      <div class="cellPriority cellNumeric" role="cell"><span class="cellCaption">{{ t('优先级', 'Priority') }}</span><ProviderPriority :row="row" :disabled="disabled" :label="t('编辑优先级', 'Edit priority')" @change="value => emit('priority', row, value)" /></div>
      <div class="cellRecent" role="cell">
        <span v-if="stats(row).coverage === 'unavailable'" class="noRecent">{{ t('统计不可用', 'Statistics unavailable') }}</span>
        <template v-else-if="stats(row).success + stats(row).failed > 0"><span class="statSuccess"><Check :size="12" />{{ stats(row).success }}</span><span class="statFailure"><X :size="12" />{{ stats(row).failed }}</span><div class="recentBarWrap"><div class="statusBlocks"><span v-for="(bucket, index) in statusData(row)" :key="index" :class="bucket.failed ? bucket.success ? 'mixed' : 'failed' : bucket.success ? 'passed' : 'idle'" :title="`${t('成功', 'Success')}: ${bucket.success} / ${t('失败', 'Failure')}: ${bucket.failed}`" /></div></div><span v-if="stats(row).coverage === 'partial'" class="noRecent">{{ t('部分统计', 'Partial') }}</span></template>
        <span v-else class="noRecent">{{ t('暂无请求', 'No requests') }}</span>
      </div>
      <div class="cellToggle" role="cell" @click.stop><NSwitch :value="providerEnabled(row)" :disabled="disabled" :aria-label="t('启用提供商', 'Enable provider')" @update:value="value => emit('toggle', row, value)" /></div>
      <div class="cellActions" role="cell" @click.stop><NButton size="tiny" quaternary :disabled="disabled" :aria-label="t('编辑', 'Edit')" @click="emit('edit', row)"><template #icon><Pencil :size="14" /></template></NButton><NButton size="tiny" quaternary type="error" :disabled="disabled" :aria-label="t('删除', 'Delete')" @click="emit('delete', row)"><template #icon><Trash2 :size="14" /></template></NButton><NButton size="tiny" quaternary :aria-label="t('详情', 'Details')" @click="emit('detail', row)"><template #icon><ChevronRight :size="14" /></template></NButton></div>
    </div>
  </div>
</template>
<style scoped src="./provider-table.css"></style>
<style scoped>
.loadingRows{display:grid;gap:1px}.emptyState{padding:56px 16px}.statusBlocks{display:flex;gap:2px;width:100%;min-width:0;height:16px}.statusBlocks span{flex:1;min-width:1px;border-radius:2px;background:var(--cpa-border)}.statusBlocks .passed{background:var(--cpa-success)}.statusBlocks .failed{background:var(--cpa-danger)}.statusBlocks .mixed{background:var(--cpa-warning)}
</style>
