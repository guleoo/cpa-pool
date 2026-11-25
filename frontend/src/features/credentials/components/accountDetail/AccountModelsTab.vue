<script setup lang="ts">
import { computed, ref } from 'vue'
import { NButton, NButtonGroup, NEmpty, NInput, useMessage } from 'naive-ui'
import { Copy, RefreshCw, Search } from 'lucide-vue-next'
import type { Credential, CredentialModels } from '../../api/credentialsApi'
import type { CredentialConfigurationEditor } from '../../model/useCredentialConfiguration'
import {
  buildAccountModelRuleDiff,
  buildAccountModelRuleProjection,
  getAccountModelExclusionPriority,
  setEffectiveAccountModelExactRule,
  type AccountModelRuleRow,
  type AccountModelRuleScope,
} from '../../model/accountModelRules'
import {
  getProviderRecordValues,
  normalizeProviderKey,
  parseExcludedModelsText,
} from '../../model/modelRulesConstants'
import { useDetailI18n } from '../../model/detailI18n'
import { copyToClipboard } from '@/shared/utils/clipboard'
import { maskQuotaAccountText } from '../../model/maskQuotaAccountText'
const props = defineProps<{
  credential: Credential
  data: CredentialModels | null
  loading: boolean
  loadError: string
  disableControls: boolean
  masked: boolean
  editor: CredentialConfigurationEditor
}>()
const emit = defineEmits<{ refresh: []; advanced: [] }>()
const { d, t } = useDetailI18n()
const message = useMessage()
const query = ref(''),
  filter = ref<'all' | 'available' | 'disabled'>('all')
const providerKey = computed(() =>
  normalizeProviderKey(props.credential.provider),
)
const globalRulesKnown = computed(
  () => props.data?.global_rules_state === 'ready',
)
const exclusionPriority = computed(() =>
  getAccountModelExclusionPriority(props.data?.server_version),
)
const credentialRules = computed(() =>
  parseExcludedModelsText(props.editor.excluded),
)
const aliasEntries = computed(() => {
  const seen = new Set<string>()
  return getProviderRecordValues(props.data?.aliases ?? {}, providerKey.value)
    .flat()
    .filter((entry) => {
      const key = `${entry.name.trim().toLowerCase()}\0${entry.alias.trim().toLowerCase()}`
      if (seen.has(key)) return false
      seen.add(key)
      return true
    })
})
const aliasesByModelId = computed(() => {
  const result = new Map<string, string[]>()
  aliasEntries.value.forEach((entry) => {
    const id = entry.name.trim().toLowerCase(),
      alias = entry.alias.trim()
    if (id && alias) result.set(id, [...(result.get(id) ?? []), alias])
  })
  return result
})
function modelAliases(model: AccountModelRuleRow) {
  const key =
    model.ruleModelIdResolved && model.ruleModelId
      ? model.ruleModelId.trim().toLowerCase()
      : model.id.trim().toLowerCase()
  return (
    aliasesByModelId.value.get(key) ??
    aliasesByModelId.value.get(model.id.trim().toLowerCase()) ??
    []
  )
}
const projection = computed(() =>
  buildAccountModelRuleProjection({
    provider: providerKey.value,
    runtimeModels: props.data?.models ?? [],
    modelDefinitions: props.data?.model_definitions ?? [],
    credentialRules: credentialRules.value,
    globalRules: globalRulesKnown.value
      ? (props.data?.global_excluded ?? {})
      : {},
    globalRulesKnown: globalRulesKnown.value,
    credentialRulesShared: props.editor.sharedSourceReadOnly,
    credentialPrefix: props.editor.originalPrefix,
    exclusionPriority: exclusionPriority.value,
  }),
)
const diff = computed(() =>
  buildAccountModelRuleDiff(
    props.editor.originalExcluded,
    props.editor.excluded,
  ),
)
const modelRulesDirty = computed(
  () => diff.value.added.length > 0 || diff.value.removed.length > 0,
)
const globalInheritanceChange = computed(() => {
  if (
    exclusionPriority.value !== 'override' ||
    !projection.value.globalRules.length
  )
    return null
  const originalCount = diff.value.removed.length + diff.value.unchanged.length
  return originalCount === 0 && credentialRules.value.length > 0
    ? 'stops'
    : originalCount > 0 && credentialRules.value.length === 0
      ? 'resumes'
      : null
})
const precedenceUnknown = computed(
  () =>
    globalRulesKnown.value &&
    exclusionPriority.value === 'unknown' &&
    projection.value.globalRules.length > 0,
)
const hasUnresolvedRows = computed(() =>
  projection.value.rows.some((row) => !row.ruleModelIdResolved),
)
const editingDisabled = computed(
  () =>
    props.disableControls ||
    props.editor.readOnly ||
    !globalRulesKnown.value ||
    precedenceUnknown.value ||
    props.editor.saving ||
    props.editor.loading ||
    !props.editor.loaded,
)
const isKnownDisabledScope = (scope: AccountModelRuleScope) =>
  scope !== 'available' && scope !== 'unknown'
const disabledCount = computed(
  () =>
    projection.value.rows.filter((model) => isKnownDisabledScope(model.scope))
      .length,
)
const filterItems = computed(() => [
  { id: 'all' as const, label: d('accounts.model_filter_all') },
  { id: 'available' as const, label: d('accounts.model_filter_available') },
  {
    id: 'disabled' as const,
    label: d('accounts.model_filter_disabled', { count: disabledCount.value }),
  },
])
const filteredRows = computed(() => {
  const normalized = query.value.trim().toLowerCase()
  return projection.value.rows.filter((model) => {
    if (filter.value === 'available' && model.scope !== 'available')
      return false
    if (filter.value === 'disabled' && !isKnownDisabledScope(model.scope))
      return false
    return (
      !normalized ||
      [model.id, model.display_name, model.type, ...modelAliases(model)]
        .filter(Boolean)
        .some((value) => String(value).toLowerCase().includes(normalized))
    )
  })
})
function scopeKey(scope: AccountModelRuleScope) {
  return (
    {
      unknown: 'unknown',
      credential: 'credential',
      shared: 'shared',
      global: 'global',
      both: 'both',
      'shared-global': 'shared_global',
      available: 'available',
    } as const
  )[scope]
}
function scopeClass(scope: AccountModelRuleScope) {
  return scope === 'unknown'
    ? 'accountModelScopeUnknown'
    : ['credential', 'shared'].includes(scope)
      ? 'accountModelScopeCredential'
      : scope === 'global'
        ? 'accountModelScopeGlobal'
        : ['both', 'shared-global'].includes(scope)
          ? 'accountModelScopeBoth'
          : 'accountModelScopeAvailable'
}
function exactRule(model: AccountModelRuleRow, excluded: boolean) {
  if (editingDisabled.value || !model.ruleModelIdResolved) return
  const next = setEffectiveAccountModelExactRule({
    credentialRules: credentialRules.value,
    globalRules: projection.value.globalRules,
    exclusionPriority: exclusionPriority.value,
    modelId: model.ruleModelId,
    excluded,
    equivalentExactModelIds: model.equivalentRuntimeModelIds,
  })
  if (next !== null) props.editor.setExcluded(next.join('\n'))
}
function restoreBlocked(model: AccountModelRuleRow) {
  return (
    setEffectiveAccountModelExactRule({
      credentialRules: credentialRules.value,
      globalRules: projection.value.globalRules,
      exclusionPriority: exclusionPriority.value,
      modelId: model.ruleModelId,
      excluded: false,
      equivalentExactModelIds: model.equivalentRuntimeModelIds,
    }) === null
  )
}
function remainsExcluded(model: AccountModelRuleRow) {
  return (
    model.hasCredentialWildcardRule ||
    (exclusionPriority.value !== 'override' &&
      model.globalPatterns.length > 0) ||
    !globalRulesKnown.value
  )
}
async function copy(value: string) {
  try {
    await copyToClipboard(value)
    message.success(t('已复制', 'Copied'))
  } catch {
    message.error(
      t('复制失败，请手动复制', 'Copy failed; copy the text manually'),
    )
  }
}
const unsupported = computed(
  () =>
    props.data?.runtime_state === 'unsupported' &&
    !projection.value.rows.length,
)
const failed = computed(
  () => Boolean(props.loadError) || props.data?.runtime_state === 'error',
)
const empty = computed(
  () =>
    !props.loading &&
    !unsupported.value &&
    !failed.value &&
    !projection.value.rows.length &&
    !projection.value.advancedCredentialRules.length &&
    !projection.value.advancedGlobalRules.length,
)
const displayFile = computed(() =>
  props.masked
    ? maskQuotaAccountText(props.credential.name)
    : props.credential.name,
)
</script>
<template>
  <div
    class="accountModelsStack"
    role="region"
    :aria-label="d('accounts.detail_tab_models')"
    :aria-busy="loading"
  >
    <div class="accountModelsHeader">
      <div class="accountModelsSummary">
        <strong>{{
          d('accounts.detail_models_summary', {
            count: projection.rows.length,
            file: displayFile,
          })
        }}</strong>
      </div>
      <div class="headerActions">
        <n-button size="small" :loading="loading" @click="emit('refresh')">
          <template #icon><RefreshCw :size="14" /></template>{{ d('common.refresh') }}
        </n-button>
      </div>
    </div>
    <div
      v-if="credential.runtime_only"
      class="configurationReadOnlyNotice"
      role="note"
    >
      {{ d('accounts.config_runtime_only_desc') }}
    </div>
    <div
      v-else-if="editor.sharedSourceReadOnly"
      class="configurationReadOnlyNotice"
      role="note"
    >
      {{
        d('accounts.config_shared_source_read_only', {
          count: credential.file_count,
        })
      }}
    </div>
    <div
      v-else-if="credential.disabled"
      class="configurationReadOnlyNotice"
      role="note"
    >
      {{ d('accounts.config_disabled_read_only') }}
    </div>
    <div
      v-else-if="editor.loading"
      class="accountModelsInlineStatus"
      role="status"
    >
      {{ d('accounts.config_loading') }}
    </div>
    <div v-else-if="editor.error" class="accountModelsWarning" role="status">
      <span>{{ d('accounts.model_config_unavailable') }} {{ editor.error }}</span><n-button size="tiny" @click="editor.load">
        {{ d('common.retry') }}
      </n-button>
    </div>
    <div
      v-if="data && data.global_rules_state !== 'ready'"
      class="accountModelsWarning"
      role="note"
    >
      {{ d('accounts.model_global_rules_unavailable') }}
    </div>
    <div
      v-if="data?.definitions_state === 'error'"
      class="accountModelsWarning"
      role="note"
    >
      {{ d('accounts.model_definitions_partial') }}
    </div>
    <div
      v-if="data?.aliases_state === 'error'"
      class="accountModelsWarning"
      role="note"
    >
      {{
        t(
          '模型别名暂时无法读取；列表保留实际模型 ID。',
          'Model aliases could not be loaded; actual model IDs are retained.',
        )
      }}
    </div>
    <div
      v-if="data?.runtime_state === 'unsupported' && projection.rows.length"
      class="accountModelsWarning"
      role="note"
    >
      {{ d('accounts.model_runtime_list_unsupported') }}
    </div>
    <div
      v-if="hasUnresolvedRows && !loading"
      class="accountModelsWarning"
      role="note"
    >
      {{ d('accounts.model_rule_mapping_unavailable') }}
    </div>
    <div v-if="precedenceUnknown" class="accountModelsWarning" role="note">
      {{
        d('accounts.model_precedence_unknown', {
          count: projection.globalRules.length,
        })
      }}
    </div>
    <div
      v-if="globalInheritanceChange && !editor.sharedSourceReadOnly"
      class="accountModelsWarning"
      role="note"
    >
      {{
        d(
          globalInheritanceChange === 'stops'
            ? 'accounts.model_change_stops_inheriting_global'
            : 'accounts.model_change_resumes_inheriting_global',
          { count: projection.globalRules.length },
        )
      }}
    </div>
    <div v-if="failed" class="accountModelsWarning" role="status">
      <span>{{ loadError || d('accounts.model_load_failed') }}</span><n-button
        size="tiny"
        @click="emit('refresh')"
      >
        {{ d('common.retry') }}
      </n-button>
    </div>
    <div
      v-if="editor.loaded && !editor.sharedSourceReadOnly"
      class="configurationToolbar"
    >
      <div class="accountModelsChangeSummary" aria-live="polite">
        <template v-if="editor.dirty">
          <span class="configurationDirtyBadge">{{
            d('accounts.config_unsaved')
          }}</span><span>{{
            modelRulesDirty
              ? d('accounts.model_change_summary', {
                added: diff.added.length,
                removed: diff.removed.length,
                unchanged: diff.unchanged.length,
              })
              : d('accounts.model_other_config_changes')
          }}</span>
        </template><span v-else>{{ d('accounts.model_changes_empty') }}</span>
      </div>
      <div class="configurationToolbarActions">
        <n-button
          size="small"
          :disabled="!editor.dirty || editor.saving"
          @click="editor.reset"
        >
          {{ d('common.reset') }}
        </n-button><n-button
          size="small"
          type="primary"
          :loading="editor.saving"
          :disabled="!editor.canSave || disableControls || credential.disabled"
          @click="editor.save"
        >
          {{ d('common.save') }}
        </n-button>
      </div>
    </div>
    <div class="accountModelsControls">
      <n-input
        v-model:value="query"
        :placeholder="d('accounts.model_search_placeholder')"
        :aria-label="d('accounts.model_search_label')"
      >
        <template #prefix><Search :size="14" /></template>
      </n-input><n-button-group
        class="model-filter-buttons"
        :aria-label="d('accounts.model_filter_label')"
      >
        <n-button
          v-for="item in filterItems"
          :key="item.id"
          :type="filter === item.id ? 'primary' : 'default'"
          :aria-pressed="filter === item.id"
          @click="filter = item.id"
        >
          {{ item.label }}
        </n-button>
      </n-button-group>
    </div>
    <div
      v-if="
        projection.advancedCredentialRules.length ||
          projection.advancedGlobalRules.length
      "
      class="accountModelsRuleStrip"
    >
      <button
        v-for="rule in projection.advancedCredentialRules"
        :key="`credential:${rule}`"
        type="button"
        class="accountModelsRuleChip accountModelsRuleChipCredential"
        :title="d('accounts.model_edit_advanced_rules')"
        @click="emit('advanced')"
      >
        {{ rule }}
      </button><span
        v-for="rule in projection.advancedGlobalRules"
        :key="`global:${rule}`"
        class="accountModelsRuleChip accountModelsRuleChipGlobal global-rule-readonly"
        :title="
          t('全局规则，仅显示来源', 'Global rule, displayed as source only')
        "
      >{{ rule }}</span>
    </div>
    <div v-if="loading && !projection.rows.length" class="configurationLoading">
      {{ d('auth_files.models_loading') }}
    </div>
    <n-empty
      v-else-if="unsupported"
      :description="d('auth_files.models_unsupported')"
    >
      <template #extra>
        <small>{{ d('auth_files.models_unsupported_desc') }}</small>
      </template>
    </n-empty>
    <n-empty v-else-if="empty" :description="d('auth_files.models_empty')" />
    <n-empty
      v-else-if="!filteredRows.length && !failed"
      :description="d('accounts.model_filter_empty')"
    />
    <div v-else class="accountModelsList">
      <article
        v-for="model in filteredRows"
        :key="model.id"
        class="accountModelRow"
        :class="{ accountModelRowExcluded: isKnownDisabledScope(model.scope) }"
        :data-model-scope="model.scope"
      >
        <div class="accountModelMain">
          <div class="accountModelIdentity">
            <button
              type="button"
              class="accountModelIdButton"
              :title="d('common.copy')"
              :aria-label="`${d('common.copy')} ${model.id}`"
              @click="copy(model.id)"
            >
              <span>{{ model.id }}</span><Copy :size="13" />
            </button><span
              class="accountModelScopeBadge"
              :class="scopeClass(model.scope)"
            >{{ d(`accounts.model_scope_${scopeKey(model.scope)}`) }}</span>
          </div>
          <span
            v-if="model.display_name && model.display_name !== model.id"
            class="accountModelDisplayName"
          >{{ model.display_name }}</span>
          <div class="accountModelMeta">
            <span v-if="model.type">{{ model.type }}</span><span
              v-if="model.owned_by"
            >{{ model.owned_by }}</span><span v-if="modelAliases(model).length">→ {{ modelAliases(model).join(', ') }}</span><span
              v-if="model.credentialPatterns.length"
              :title="model.credentialPatterns.join(', ')"
            >{{
              d(
                editor.sharedSourceReadOnly
                  ? 'accounts.model_rule_count_shared'
                  : 'accounts.model_rule_count_credential',
                { count: model.credentialPatterns.length },
              )
            }}</span><span
              v-if="model.globalPatterns.length"
              :title="model.globalPatterns.join(', ')"
            >{{
              d('accounts.model_rule_count_global', {
                count: model.globalPatterns.length,
              })
            }}</span>
          </div>
        </div>
        <div class="accountModelActions">
          <span
            v-if="editor.sharedSourceReadOnly"
            class="accountModelScopeBadge accountModelScopeUnknown"
          >{{
            t('共享配置只读', 'Shared source is read-only')
          }}</span><template v-else-if="model.hasCredentialExactRule">
            <span
              v-if="restoreBlocked(model)"
              class="accountModelScopeBadge accountModelScopeGlobal"
              :title="
                t(
                  '清空凭证排除项后仍会继承全局排除规则。',
                  'An empty credential list would inherit the global exclusion again.',
                )
              "
            >{{
              t('受全局规则限制', 'Limited by global rules')
            }}</span><n-button
              v-else
              size="tiny"
              :disabled="editingDisabled || !model.ruleModelIdResolved"
              :title="
                remainsExcluded(model)
                  ? d('accounts.model_remove_exact_rule_hint')
                  : d('accounts.model_restore_for_credential')
              "
              @click="exactRule(model, false)"
            >
              {{
                remainsExcluded(model)
                  ? d('accounts.model_remove_exact_rule')
                  : d('accounts.model_restore_for_credential')
              }}
            </n-button>
          </template><n-button
            v-else-if="model.hasCredentialWildcardRule"
            size="tiny"
            :disabled="editingDisabled"
            @click="emit('advanced')"
          >
            {{ d('accounts.model_edit_advanced_rules') }}
          </n-button><span
            v-else-if="model.globalPatterns.length"
            class="accountModelScopeBadge accountModelScopeGlobal"
            :title="
              t(
                '全局排除规则，只读展示。',
                'Global exclusion, displayed read-only.',
              )
            "
          >{{ t('全局排除', 'Global exclusion') }}</span><n-button
            v-else
            size="tiny"
            :disabled="editingDisabled || !model.ruleModelIdResolved"
            :title="
              !model.ruleModelIdResolved
                ? d('accounts.model_rule_mapping_unavailable')
                : undefined
            "
            @click="exactRule(model, true)"
          >
            {{ d('accounts.model_disable_for_credential') }}
          </n-button>
        </div>
      </article>
    </div>
  </div>
</template>
<style scoped src="../plus-models-tab.css"></style>
<style scoped>
.model-filter-buttons {
  display: flex;
}
.model-filter-buttons :deep(.n-button) {
  flex: 1;
}
.global-rule-readonly {
  cursor: default;
}
</style>
