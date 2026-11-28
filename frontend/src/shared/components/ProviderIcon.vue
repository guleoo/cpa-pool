<script setup lang="ts">
import { computed, ref, watchEffect } from 'vue'
import { KeyRound } from 'lucide-vue-next'
import { useThemePreference } from '@/shared/composables/useThemePreference'

const props = withDefaults(defineProps<{ provider: string; size?: number }>(), {
  size: 40,
})
const { isDark } = useThemePreference()

const loaders = import.meta.glob('../assets/provider-icons/*.svg', {
  query: '?url',
  import: 'default',
}) as Record<string, () => Promise<string>>

const resolvedCache = new Map<string, string>()
const source = ref<string | undefined>(undefined)

const assetKey = computed(() => {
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
  return `../assets/provider-icons/${variants[name] ?? name}.svg`
})

watchEffect(() => {
  const key = assetKey.value
  if (resolvedCache.has(key)) {
    source.value = resolvedCache.get(key)
    return
  }
  const loader = loaders[key]
  if (!loader) {
    source.value = undefined
    return
  }
  let cancelled = false
  void loader().then((url) => {
    resolvedCache.set(key, url)
    if (!cancelled && assetKey.value === key) {
      source.value = url
    }
  })
  return () => {
    cancelled = true
  }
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
  border-radius: 8px;
}
</style>
