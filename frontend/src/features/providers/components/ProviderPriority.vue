<script setup lang="ts">
import { nextTick, ref } from 'vue'
import type { ProviderRow } from '../api/providersApi'
const props = defineProps<{ row: ProviderRow; disabled: boolean; label: string }>()
const emit = defineEmits<{ change: [number] }>()
const editing = ref(false)
const draft = ref<string | number>('')
const input = ref<HTMLInputElement | null>(null)
let skipBlur = false
function current() { return typeof props.row.config.priority === 'number' ? String(Math.trunc(props.row.config.priority)) : '' }
async function start() { if (props.disabled) return; skipBlur = false; draft.value = current(); editing.value = true; await nextTick(); input.value?.focus(); input.value?.select() }
function commit() {
  if (skipBlur) { skipBlur = false; return }
  const value = String(draft.value).trim()
  const parsed = Number(value)
  editing.value = false
  if (!value || !Number.isFinite(parsed)) return
  const priority = Math.trunc(parsed)
  if (priority !== Number(props.row.config.priority ?? 0) || props.row.config.priority === undefined) emit('change', priority)
}
function enter(event: KeyboardEvent) { event.preventDefault(); commit(); skipBlur = true; input.value?.blur() }
function escape(event: KeyboardEvent) { event.preventDefault(); skipBlur = true; editing.value = false; input.value?.blur() }
</script>
<template>
  <div class="priorityControl" @click.stop>
    <input v-if="editing" ref="input" v-model="draft" class="priorityInput" type="number" step="1" inputmode="numeric" placeholder="—" :disabled="disabled" :aria-label="label" :title="label" @blur="commit" @keydown.enter="enter" @keydown.esc="escape">
    <button v-else type="button" class="priorityValueButton" :disabled="disabled" :aria-label="label" :title="label" @click="start">{{ current() || '—' }}</button>
  </div>
</template>
<style scoped src="./provider-table.css"></style>
