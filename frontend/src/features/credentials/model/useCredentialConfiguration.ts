import { computed, onScopeDispose, reactive, ref, watch, type Ref } from 'vue'
import { useMessage } from 'naive-ui'
import { useI18n } from '@/shared/i18n'
import { actOnCredentials, type Credential } from '../api/credentialsApi'
import {
  configurationChanges,
  configurationFieldAliases,
  selectConfigurationRecord,
} from './configurationDraft'
import { parseExcludedModelsText } from './modelRulesConstants'
export function useCredentialConfiguration(
  credential: Ref<Credential | null>,
  enabled: Ref<boolean>,
  onSaved: () => void,
) {
  const { t, errorText } = useI18n()
  const message = useMessage()
  const loading = ref(false),
    loaded = ref(false),
    saving = ref(false),
    error = ref(''),
    sharedSourceReadOnly = ref(false)
  const form = ref({
    priority: 0,
    note: '',
    prefix: '',
    base_url: '',
    proxy_url: '',
    websockets: false,
    using_api: false,
    weight: null as number | null,
    disable_cooling: false,
    request_retry: null as number | null,
  })
  const headers = ref<{ key: string; value: string }[]>([]),
    excluded = ref('')
  const baseline = ref<Record<string, unknown>>({}),
    sourceAliases = ref<string[]>([])
  let generation = 0,
    disposed = false
  function editableFields(): Record<string, unknown> {
    return {
      ...form.value,
      headers: Object.fromEntries(
        headers.value
          .filter((header) => header.key.trim())
          .map((header) => [header.key.trim(), header.value]),
      ),
      'excluded-models': parseExcludedModelsText(excluded.value),
    }
  }
  const dirty = computed(
    () =>
      loaded.value &&
      Object.keys(configurationChanges(editableFields(), baseline.value, []))
        .length > 0,
  )
  const readOnly = computed(
    () =>
      !credential.value ||
      credential.value.runtime_only ||
      credential.value.disabled ||
      sharedSourceReadOnly.value,
  )
  const canSave = computed(
    () =>
      loaded.value &&
      dirty.value &&
      !loading.value &&
      !saving.value &&
      !readOnly.value,
  )
  const originalExcluded = computed(() =>
    Array.isArray(baseline.value['excluded-models'])
      ? (baseline.value['excluded-models'] as string[]).join('\n')
      : '',
  )
  const originalPrefix = computed(() => String(baseline.value.prefix ?? ''))
  function hydrate(data: Record<string, unknown>) {
    for (const key of ['note', 'prefix', 'base_url', 'proxy_url'] as const)
      form.value[key] = String(data[key] ?? '')
    form.value.priority = Number(
      data.priority ?? credential.value?.priority ?? 0,
    )
    form.value.weight = typeof data.weight === 'number' ? data.weight : null
    form.value.request_retry =
      typeof data.request_retry === 'number' ? data.request_retry : null
    for (const key of ['websockets', 'using_api', 'disable_cooling'] as const)
      form.value[key] = data[key] === true
    headers.value =
      data.headers && typeof data.headers === 'object'
        ? Object.entries(data.headers).map(([key, value]) => ({
            key,
            value: String(value),
          }))
        : []
    const rules = data['excluded-models']
    excluded.value = Array.isArray(rules) ? rules.join('\n') : ''
  }
  async function load() {
    const target = credential.value
    if (!target || disposed) return
    const token = ++generation
    loaded.value = false
    loading.value = true
    error.value = ''
    sharedSourceReadOnly.value = false
    try {
      const response = await actOnCredentials([target], 'detail')
      if (disposed || token !== generation) return
      const item = response.items[0]
      if (item?.error) throw Error(item.error)
      const selection = selectConfigurationRecord(item?.value, target)
      if (!selection)
        throw Error(
          t(
            '无法唯一匹配凭证配置',
            'Cannot uniquely match credential configuration',
          ),
        )
      const source = selection.record,
        data = { ...source }
      sharedSourceReadOnly.value = selection.sharedReadOnly
      sourceAliases.value = []
      for (const [key, aliases] of Object.entries(configurationFieldAliases))
        for (const alias of aliases)
          if (Object.prototype.hasOwnProperty.call(source, alias)) {
            sourceAliases.value.push(alias)
            if (data[key] === undefined) data[key] = source[alias]
          }
      hydrate(data)
      baseline.value = JSON.parse(JSON.stringify(editableFields())) as Record<
        string,
        unknown
      >
      loaded.value = true
    } catch (cause) {
      if (!disposed && token === generation) {
        loaded.value = false
        error.value = errorText(cause)
      }
    } finally {
      if (!disposed && token === generation) loading.value = false
    }
  }
  function setExcluded(value: string) {
    if (loaded.value && !readOnly.value && !saving.value) excluded.value = value
  }
  function reset() {
    if (!loaded.value || saving.value) return
    hydrate(baseline.value)
  }
  async function save() {
    if (!canSave.value) return
    const target = credential.value
    if (!target) return
    const token = generation
    saving.value = true
    error.value = ''
    try {
      const changed = configurationChanges(
        editableFields(),
        baseline.value,
        sourceAliases.value,
      )
      const response = await actOnCredentials([target], 'fields', changed)
      if (disposed || token !== generation) return
      const failed = response.items.find((item) => item.error)
      if (failed) throw Error(failed.error)
      loaded.value = false
      message.success(t('配置已保存', 'Configuration saved'))
      onSaved()
      await load()
    } catch (cause) {
      if (!disposed && token === generation) {
        loaded.value = false
        error.value = errorText(cause)
      }
    } finally {
      if (!disposed && credential.value?.id === target.id) saving.value = false
    }
  }
  watch(
    () => credential.value?.id,
    () => {
      generation++
      loaded.value = false
      saving.value = false
      error.value = ''
      baseline.value = {}
      if (credential.value && enabled.value) void load()
    },
  )
  watch(enabled, (on) => {
    if (on && credential.value && !loaded.value && !loading.value) void load()
  })
  onScopeDispose(() => {
    disposed = true
    generation++
  })
  return reactive({
    form,
    headers,
    excluded,
    loading,
    loaded,
    saving,
    error,
    sharedSourceReadOnly,
    readOnly,
    canSave,
    dirty,
    originalExcluded,
    originalPrefix,
    load,
    save,
    reset,
    setExcluded,
  })
}
export type CredentialConfigurationEditor = ReturnType<
  typeof useCredentialConfiguration
>
