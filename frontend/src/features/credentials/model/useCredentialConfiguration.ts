import { computed, onScopeDispose, reactive, ref, watch, type Ref } from 'vue'
import { useMessage } from 'naive-ui'
import { useI18n } from '@/shared/i18n'
import { actOnCredentials, type Credential } from '../api/credentialsApi'
import {
  configurationChanges,
  configurationFieldAliases,
  selectConfigurationRecord,
  supportsCredentialUsingApi,
  supportsCredentialWebsockets,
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
  const supportsWebsockets = computed(() =>
    supportsCredentialWebsockets(credential.value?.provider),
  )
  const supportsUsingApi = computed(() =>
    supportsCredentialUsingApi(credential.value?.provider),
  )
  const form = ref({
    priority: 0,
    note: '',
    prefix: '',
    proxy_url: '',
    websockets: false,
    using_api: false,
    weight: null as number | null,
    disable_cooling: false,
    request_retry: null as number | null,
  })
  const headers = ref<{ key: string; value: string }[]>([]),
    excluded = ref('')
  const baseline = ref<Record<string, unknown>>({})
  let generation = 0,
    disposed = false
  function normalizedFields(data: Record<string, unknown>) {
    return {
      priority: Number(data.priority ?? 0),
      note: String(data.note ?? '').trim(),
      prefix: String(data.prefix ?? '').trim(),
      proxy_url: String(data.proxy_url ?? '').trim(),
      websockets: data.websockets === true,
      using_api: data.using_api === true,
      weight: typeof data.weight === 'number' ? data.weight : null,
      disable_cooling: data.disable_cooling === true,
      request_retry:
        typeof data.request_retry === 'number' ? data.request_retry : null,
      headers: Object.fromEntries(
        Object.entries((data.headers ?? {}) as Record<string, string>)
          .map(([key, value]): [string, string] => [
            key.trim(),
            String(value).trim(),
          ])
          .filter(([key, value]) => key && value)
          .sort(([a], [b]) => a.localeCompare(b)),
      ),
      excluded_models: Array.isArray(data.excluded_models)
        ? parseExcludedModelsText(data.excluded_models.join('\n'))
        : [],
    }
  }
  function filterProviderFields(fields: Record<string, unknown>): Record<string, unknown> {
    const out = { ...fields }
    if (!supportsWebsockets.value) delete out.websockets
    if (!supportsUsingApi.value) delete out.using_api
    return out
  }
  function editableFields(): Record<string, unknown> {
    return filterProviderFields(
      normalizedFields({
        ...form.value,
        headers: Object.fromEntries(
          headers.value.map(({ key, value }) => [key, value]),
        ),
        excluded_models: parseExcludedModelsText(excluded.value),
      }),
    )
  }
  const dirty = computed(
    () =>
      loaded.value &&
      Object.keys(configurationChanges(editableFields(), baseline.value))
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
    Array.isArray(baseline.value['excluded_models'])
      ? (baseline.value['excluded_models'] as string[]).join('\n')
      : '',
  )
  const originalPrefix = computed(() => String(baseline.value.prefix ?? ''))
  function hydrate(data: Record<string, unknown>) {
    const {
      headers: savedHeaders,
      excluded_models: rules,
      ...savedForm
    } = normalizedFields(data)
    form.value = savedForm
    headers.value = Object.entries(savedHeaders).map(([key, value]) => ({
      key,
      value,
    }))
    excluded.value = rules.join('\n')
  }
  function configurationData(
    response: Awaited<ReturnType<typeof actOnCredentials>>,
    target: Credential,
  ) {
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
    for (const [key, aliases] of Object.entries(configurationFieldAliases))
      for (const alias of aliases)
        if (
          data[key] === undefined &&
          Object.prototype.hasOwnProperty.call(source, alias)
        )
          data[key] = source[alias]
    return { data, sharedReadOnly: selection.sharedReadOnly }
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
      const { data, sharedReadOnly } = configurationData(response, target)
      sharedSourceReadOnly.value = sharedReadOnly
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
      const desired = editableFields()
      const changed = configurationChanges(desired, baseline.value)
      const response = await actOnCredentials([target], 'fields', changed)
      if (disposed || token !== generation) return
      if (response.items.length !== 1)
        throw Error(t('保存结果缺失', 'Missing save result'))
      const failed = response.items.find((item) => item.error)
      if (failed) throw Error(failed.error)
      const readback = await actOnCredentials([target], 'detail')
      if (disposed || token !== generation) return
      const { data, sharedReadOnly } = configurationData(readback, target)
      const actual = filterProviderFields(normalizedFields(data))
      const mismatches = Object.keys(changed).filter(
        (key) => JSON.stringify(actual[key]) !== JSON.stringify(desired[key]),
      )
      if (mismatches.length)
        throw Error(
          t('以下配置未保存：', 'Configuration not saved: ') +
            mismatches.join(', '),
        )
      hydrate(actual)
      baseline.value = actual
      sharedSourceReadOnly.value = sharedReadOnly
      message.success(t('配置已保存', 'Configuration saved'))
      onSaved()
    } catch (cause) {
      if (!disposed && token === generation) {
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
    supportsWebsockets,
    supportsUsingApi,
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
