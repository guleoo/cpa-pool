<script setup lang="ts">
import type { AccountDetailField } from '../../model/accountDetailViewModel'
import {
  formatCompact,
  formatDateTime,
  formatUsd,
  formatDecimal,
} from '@/shared/utils/format'
defineProps<{ fields: AccountDetailField[] }>()
function value(field: AccountDetailField) {
  if (field.value === null || field.value === '') return '—'
  if (typeof field.value !== 'number') return field.value
  switch (field.valueKind) {
    case 'decimal':
      return formatDecimal(field.value)
    case 'money':
      return formatUsd(field.value)
    case 'number':
      return formatCompact(field.value)
    case 'timestamp':
      return formatDateTime(new Date(field.value).toISOString())
    case 'percent':
      return `${field.value.toFixed(1)}%`
    default:
      return String(field.value)
  }
}
</script>
<template>
  <dl v-if="fields.length" class="overviewFieldGrid">
    <div v-for="field in fields" :key="field.key">
      <dt>{{ field.label }}</dt>
      <dd :title="field.value === null ? undefined : String(field.value)">
        {{ value(field) }}
      </dd>
    </div>
  </dl>
</template>
<style scoped src="../plus-detail-layout.css"></style>
