<script setup lang="ts">
import { computed } from 'vue'
import { KeyRound } from 'lucide-vue-next'
import { useThemePreference } from '@/shared/composables/useThemePreference'
const props = withDefaults(defineProps<{ provider: string; size?: number }>(), {
  size: 40,
})
const { isDark } = useThemePreference()
const assets = import.meta.glob('../assets/provider-icons/*.svg', {
  eager: true,
  query: '?url',
  import: 'default',
}) as Record<string, string>
const source = computed(() => {
  const raw = props.provider.toLowerCase().replace(/_/g, '-')
  const aliases: Record<string, string> = {
    'gemini-cli': 'gemini',
    aistudio: 'gemini',
    'x-ai': 'grok',
    xai: 'grok',
    muse: 'meta',
    'openai-compatible': 'openai',
  }
  const name = aliases[raw] ?? raw
  const variants: Record<string, string> = {
    openai: isDark.value ? 'openai-dark' : 'openai-light',
    kimi: isDark.value ? 'kimi-dark' : 'kimi-light',
    grok: isDark.value ? 'grok-dark' : 'grok',
    devin: isDark.value ? 'devin-dark' : 'devin',
  }
  return assets[`../assets/provider-icons/${variants[name] ?? name}.svg`]
})
</script>
<template>
  <img
    v-if="source"
    :src="source"
    :alt="provider"
    :width="size"
    :height="size"
    class="provider-icon"
  >
  <KeyRound
    v-else
    :size="size ?? 40"
    class="provider-icon fallback"
    :aria-label="provider"
  />
</template>
<style scoped>
.provider-icon {
  display: block;
  object-fit: contain;
  flex-shrink: 0;
}
.fallback {
  color: var(--cpa-text-muted);
  padding: 0;
  box-sizing: border-box;
  background: var(--cpa-surface-muted);
  border-radius: 10px;
}
</style>
