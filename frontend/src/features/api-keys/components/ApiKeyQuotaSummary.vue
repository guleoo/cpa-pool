<script setup lang="ts">
import { NTag } from 'naive-ui'
import type { ApiKeyQuota } from '@/shared/types/api'
import { useI18n } from '@/shared/i18n'
import { formatDateTime, formatInteger, formatUsd } from '@/shared/utils/format'

defineProps<{ quota: ApiKeyQuota }>()
const { t } = useI18n()
</script>

<template>
  <div class="key-quota-summary">
    <span>{{ t('限额：', 'Limit: ') }}{{ quota.limit_usd === null ? t('不限', 'Unlimited') : formatUsd(quota.limit_usd) }}</span>
    <span>{{ t('已用：', 'Used: ') }}{{ formatUsd(quota.used_usd) }}</span>
    <span>{{ t('剩余：', 'Remaining: ') }}{{ quota.remaining_usd === null ? t('不限', 'Unlimited') : formatUsd(quota.remaining_usd) }}</span>
    <NTag v-if="quota.exhausted" type="error" size="small">{{ t('限额已用尽', 'Limit exhausted') }}</NTag>
    <span v-if="quota.sync_error" class="quota-error" :title="quota.sync_error">{{ t('同步失败', 'Sync failed') }}</span>
    <span v-if="quota.unpriced_records" class="quota-unpriced">{{ t(`未定价 ${formatInteger(quota.unpriced_records)} 条`, `${formatInteger(quota.unpriced_records)} unpriced records`) }}</span>
    <span v-if="quota.started_at" class="quota-start">{{ t('起算：', 'Tracking since: ') }}{{ formatDateTime(quota.started_at) }}</span>
  </div>
</template>

<style scoped>
.key-quota-summary {
  display: flex;
  flex-direction: column;
  align-items: flex-start;
  gap: 3px;
  font-size: 12px;
}
.quota-error { color: var(--cpa-error, #d03050); }
.quota-unpriced, .quota-start { color: var(--cpa-text-muted); }
</style>
