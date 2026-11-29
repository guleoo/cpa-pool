<script setup lang="ts">
import { computed, ref } from 'vue'
import { NButton, NCheckbox, NDropdown, NPopover } from 'naive-ui'
import { ArrowDownWideNarrow, ArrowUpWideNarrow, Boxes, ChevronDown, Plus, Search, ShieldCheck, X } from 'lucide-vue-next'
import { useI18n } from '@/shared/i18n'
import ProviderIcon from '@/shared/components/ProviderIcon.vue'
import { providerKinds, providerLabels, type ProviderKind, type ProviderRow } from '../api/providersApi'
const props = defineProps<{ rows: ProviderRow[]; kind: ProviderKind | 'all'; search: string; selectedModels: string[]; modelNames: string[]; sort: string; descending: boolean; disabled: boolean; healthDisabled: boolean; healthRunning: boolean }>()
const emit = defineEmits<{ 'update:kind': [ProviderKind | 'all']; 'update:search': [string]; 'update:selectedModels': [string[]]; 'update:sort': [string]; 'update:descending': [boolean]; add: [ProviderKind]; health: [] }>()
const { t } = useI18n()
const modelOpen = ref(false)
const tabs = computed(() => [{ id: 'all' as const, label: t('全部', 'All'), count: props.rows.length }, ...providerKinds.map(id => ({ id, label: providerLabels[id], count: props.rows.filter(row => row.kind === id).length })).filter(tab => tab.count > 0)])
const sortOptions = computed(() => [{ key: 'priority', label: t('优先级', 'Priority') }, { key: 'name', label: t('标识', 'Identity') }, { key: 'recent', label: t('最近请求', 'Recent requests') }])
function toggleModel(name: string) { emit('update:selectedModels', props.selectedModels.includes(name) ? props.selectedModels.filter(x => x !== name) : [...props.selectedModels, name]) }
function tabKey(event: KeyboardEvent, index: number) {
  const keys = ['ArrowRight', 'ArrowDown', 'ArrowLeft', 'ArrowUp', 'Home', 'End']
  if (!keys.includes(event.key)) return
  event.preventDefault()
  const next = event.key === 'Home' ? 0 : event.key === 'End' ? tabs.value.length - 1 : (index + (['ArrowRight', 'ArrowDown'].includes(event.key) ? 1 : -1) + tabs.value.length) % tabs.value.length
  const tab = tabs.value[next]
  if (tab) { emit('update:kind', tab.id); document.getElementById(`provider-kind-filter-${tab.id}`)?.focus() }
}
</script>
<template>
  <div class="toolbar">
    <div class="kindTabs" role="tablist" :aria-label="t('提供商类型', 'Provider type')">
      <button v-for="(tab, index) in tabs" :id="`provider-kind-filter-${tab.id}`" :key="tab.id" type="button" role="tab" :aria-selected="tab.id === kind" :tabindex="tab.id === kind ? 0 : -1" :class="['kindTabButton', { kindTabButtonActive: tab.id === kind }]" :disabled="disabled" :title="tab.label" @click="emit('update:kind', tab.id)" @keydown="event => tabKey(event, index)"><span class="kindTabIcon" aria-hidden="true"><Boxes v-if="tab.id === 'all'" :size="18" /><ProviderIcon v-else :provider="tab.id === 'interactions' ? 'gemini' : tab.id" :size="17" /></span><span class="kindTabLabel">{{ tab.label }}</span><span class="kindTabBadge">{{ tab.count }}</span></button>
    </div>
    <div class="controls">
      <div class="searchBox"><span class="searchIcon" aria-hidden="true"><Search :size="14" /></span><input type="search" class="searchInput" :value="search" :disabled="disabled" :placeholder="t('搜索名称、接口或模型', 'Search identity, endpoint or model')" :aria-label="t('搜索提供商', 'Search providers')" @input="emit('update:search', ($event.target as HTMLInputElement).value)"><button v-if="search" type="button" class="searchClear" :aria-label="t('清除搜索', 'Clear search')" @click="emit('update:search', '')"><X :size="14" /></button></div>
      <div class="filterGroup"><div class="modelMultiSelectWrapper"><NPopover v-model:show="modelOpen" trigger="click" placement="bottom-start" :show-arrow="false" :raw="true" :disabled="disabled"><template #trigger><div :class="['modelFilterControl', { modelFilterControlActive: selectedModels.length }] "><button type="button" class="modelFilterTrigger" :disabled="disabled" :aria-expanded="modelOpen"><span class="modelFilterText">{{ t('模型', 'Models') }}</span><span v-if="selectedModels.length" class="modelFilterCount">{{ selectedModels.length }}</span><span class="modelFilterChevron"><ChevronDown :size="14" /></span></button><button v-if="selectedModels.length" class="modelFilterInlineClear" :aria-label="t('清除模型筛选', 'Clear model filter')" @click.stop="emit('update:selectedModels', [])"><X :size="14" /></button></div></template><div class="provider-model-popup"><div class="modelDropdownHeader"><NButton text size="small" @click="emit('update:selectedModels', modelNames)">{{ t('全选', 'Select all') }}</NButton><NButton v-if="selectedModels.length" text size="small" @click="emit('update:selectedModels', [])">{{ t('清空', 'Clear') }}</NButton></div><div class="modelDropdownItems"><div v-if="!modelNames.length" class="modelDropdownEmpty">{{ t('暂无模型', 'No models') }}</div><NCheckbox v-for="name in modelNames" :key="name" :checked="selectedModels.includes(name)" class="modelDropdownItem" @update:checked="toggleModel(name)"><span :title="name">{{ name }}</span></NCheckbox></div></div></NPopover></div></div>
      <div class="sortControls"><NDropdown trigger="click" :options="sortOptions" :disabled="disabled" @select="value => emit('update:sort', value)"><button type="button" class="sortTrigger" :disabled="disabled"><span class="sortLabel">{{ sortOptions.find(option => option.key === sort)?.label }}</span></button></NDropdown><button type="button" class="sortDirectionButton" :disabled="disabled" :aria-label="t('切换排序方向', 'Reverse sort order')" @click="emit('update:descending', !descending)"><span class="sortDirectionIcon"><component :is="descending ? ArrowDownWideNarrow : ArrowUpWideNarrow" :size="14" /></span></button></div>
      <div class="toolbarActions"><NButton size="small" :disabled="disabled || healthDisabled" :loading="healthRunning" @click="emit('health')"><template #icon><ShieldCheck :size="15" /></template>{{ t('健康检查', 'Health check') }}</NButton><NDropdown trigger="click" :disabled="disabled" :options="providerKinds.map(id => ({ key: id, label: providerLabels[id] }))" @select="value => emit('add', value)"><NButton type="primary" size="small" :disabled="disabled"><template #icon><Plus :size="15" /></template>{{ t('添加提供商', 'Add provider') }}</NButton></NDropdown></div>
    </div>
  </div>
</template>
<style scoped src="./provider-toolbar.css"></style>
<style scoped>
.provider-model-popup{width:300px;max-width:calc(100vw - 32px);border:1px solid var(--cpa-border);border-radius:var(--cpa-radius);background:var(--cpa-surface);box-shadow:var(--cpa-shadow);padding:8px}.modelDropdownItem{display:flex;padding:7px 10px}.toolbarActions{display:flex;gap:8px;margin-left:auto}.searchInput{color:var(--cpa-text);font-family:inherit}.searchInput::-webkit-search-cancel-button{display:none}@media(max-width:600px){.toolbarActions{margin-left:0;width:100%;justify-content:flex-end}}
</style>
