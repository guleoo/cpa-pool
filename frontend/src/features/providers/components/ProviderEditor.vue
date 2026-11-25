<script setup lang="ts">
import { computed, onUnmounted, ref, watch } from 'vue'
import {
  NButton,
  NDrawer,
  NDrawerContent,
  NForm,
  NFormItem,
  NInput,
  NInputNumber,
  NSelect,
  NSwitch,
  NTag,
  NCollapse,
  NCollapseItem,
  NCheckbox,
  useMessage,
} from 'naive-ui'
import {
  createProvider,
  updateProvider,
  probeProvider,
  providerLabels,
  type ProviderConfig,
  type ProviderKind,
  type ProviderRow,
} from '../api/providersApi'
import { useI18n } from '@/shared/i18n'
const props = defineProps<{
  show: boolean
  kind: ProviderKind
  row: ProviderRow | null
  disabled?: boolean
}>()
const emit = defineEmits<{ 'update:show': [boolean]; saved: [] }>()
const { t, errorText } = useI18n()
const message = useMessage()
const form = ref<ProviderConfig>({})
const original = ref<ProviderConfig>({})
const saving = ref(false)
const probing = ref(false)
const modelsFound = ref<string[]>([])
const chosenModels = ref<string[]>([])
const testModel = ref('')
const keyIndex = ref(0)
const keyStatuses = ref<string[]>([])
interface ModelEntry extends ProviderConfig {
  name: string
  alias?: string
  priority?: number | null
  'test-model'?: string
  thinking?: Record<string, unknown>
}
interface KeyEntry extends ProviderConfig {
  'api-key'?: string
  'auth-index'?: string
  'proxy-url'?: string
  weight?: number | null
  headers?: Record<string, string>
}
const models = computed(() => (form.value.models as ModelEntry[]) ?? [])
const keys = computed(() => (form.value['api-key-entries'] as KeyEntry[]) ?? [])
const headers = ref<{ name: string; value: string }[]>([])
const keyHeaders = ref<{ name: string; value: string }[][]>([])
let generation = 0
let disposed = false
onUnmounted(() => {
  disposed = true
  generation++
})
const excluded = ref('')
const sensitiveWords = ref('')
const cooling = computed({
  get: () =>
    form.value['disable-cooling'] === undefined
      ? null
      : form.value['disable-cooling']
        ? 1
        : 0,
  set: (v: number | null) => {
    if (v === null) delete form.value['disable-cooling']
    else form.value['disable-cooling'] = v === 1
  },
})
const cloak = computed(
  () => form.value.cloak as Record<string, unknown> | undefined,
)
watch(
  () => props.show,
  (show) => {
    generation++
    probing.value = false
    if (!show) return
    form.value = JSON.parse(
      JSON.stringify(
        props.row?.config ??
          (props.kind === 'openai'
            ? { name: '', 'base-url': '', 'api-key-entries': [], models: [] }
            : { 'api-key': '', models: [] }),
      ),
    )
    original.value = JSON.parse(JSON.stringify(form.value))
    keyHeaders.value = keys.value.map((entry) =>
      Object.entries(entry.headers ?? {}).map(([name, value]) => ({
        name,
        value,
      })),
    )
    headers.value = Object.entries(
      (form.value.headers as Record<string, string>) ?? {},
    ).map(([name, value]) => ({ name, value }))
    excluded.value = ((form.value['excluded-models'] as string[]) ?? []).join(
      '\n',
    )
    sensitiveWords.value = (
      ((form.value.cloak as Record<string, unknown>)?.[
        'sensitive-words'
      ] as string[]) ?? []
    ).join('\n')
    modelsFound.value = []
    chosenModels.value = []
    testModel.value = String(form.value['test-model'] ?? '')
    keyIndex.value = 0
    keyStatuses.value = keys.value.map(() => 'idle')
  },
)
function lines(text: string) {
  return text
    .split(/[\n,]/)
    .map((x) => x.trim())
    .filter(Boolean)
}
function config() {
  const result = JSON.parse(JSON.stringify(form.value)) as ProviderConfig
  result.headers = Object.fromEntries(
    headers.value
      .filter((x) => x.name.trim())
      .map((x) => [x.name.trim(), x.value]),
  )
  if (props.kind !== 'openai') result['excluded-models'] = lines(excluded.value)
  if (result.cloak)
    (result.cloak as Record<string, unknown>)['sensitive-words'] = lines(
      sensitiveWords.value,
    )
  if (testModel.value) result['test-model'] = testModel.value
  else delete result['test-model']
  for (const field of ['priority', 'weight'])
    if (result[field] === null) delete result[field]
  if (result['fingerprint-profile'] === '') {
    delete result['fingerprint-profile']
    delete result['experimental-cch-signing']
  }
  if (props.kind === 'openai') {
    ;(result['api-key-entries'] as KeyEntry[]).forEach((entry, i) => {
      entry.headers = Object.fromEntries(
        (keyHeaders.value[i] ?? [])
          .filter((x) => x.name.trim())
          .map((x) => [x.name.trim(), x.value]),
      )
      if (entry.weight === null) delete entry.weight
    })
  }
  return result
}
async function save() {
  if (props.disabled || saving.value || probing.value) return
  const current = generation
  saving.value = true
  try {
    const next = config()
    if (props.row) {
      const patch: ProviderConfig = {}
      for (const key of new Set([
        ...Object.keys(original.value),
        ...Object.keys(next),
      ]))
        if (JSON.stringify(original.value[key]) !== JSON.stringify(next[key]))
          patch[key] = next[key] ?? null
      await updateProvider(props.row, patch)
    } else await createProvider(props.kind, next)
    if (disposed || current !== generation) return
    message.success(t('已保存', 'Saved'))
    emit('saved')
    emit('update:show', false)
  } catch (e) {
    if (!disposed && current === generation) message.error(errorText(e))
  } finally {
    saving.value = false
  }
}
async function probe(test: boolean) {
  const current = generation
  probing.value = true
  if (test) keyStatuses.value[keyIndex.value] = 'pending'
  try {
    const result = await probeProvider(
      props.kind,
      config(),
      testModel.value,
      test && props.kind !== 'meta',
      keyIndex.value,
    )
    if (disposed || current !== generation) return
    if (test) keyStatuses.value[keyIndex.value] = 'success'
    if (test)
      message.success(
        t(
          `请求成功，${result.latency_ms} ms`,
          `Request succeeded, ${result.latency_ms} ms`,
        ),
      )
    else {
      modelsFound.value = result.models
      chosenModels.value = result.models.filter(
        (x) => !models.value.some((m) => m.name === x),
      )
    }
  } catch (e) {
    if (test && current === generation) keyStatuses.value[keyIndex.value] = 'failed'
    if (!disposed && current === generation) message.error(errorText(e))
  } finally {
    if (!disposed && current === generation) probing.value = false
  }
}
async function testAllKeys() {
  if (probing.value) return
  const current = generation
  probing.value = true
  try {
    for (let index = 0; index < keys.value.length; index++) {
      try {
        keyStatuses.value[index] = 'pending'
        const result = await probeProvider(
          props.kind,
          config(),
          testModel.value,
          true,
          index,
        )
        if (disposed || current !== generation) return
        keyStatuses.value[index] = 'success'
        message.success(
          t(
            `密钥 #${index + 1} 请求成功，${result.latency_ms} ms`,
            `Key #${index + 1} succeeded, ${result.latency_ms} ms`,
          ),
        )
      } catch (e) {
        if (disposed || current !== generation) return
        keyStatuses.value[index] = 'failed'
        message.error(`#${index + 1}: ${errorText(e)}`)
      }
    }
  } finally {
    if (!disposed && current === generation) probing.value = false
  }
}
function testKey(index: number) { keyIndex.value = index; void probe(true) }
function addModels() {
  if (!form.value.models) form.value.models = []
  for (const name of chosenModels.value)
    if (!models.value.some((x) => x.name === name))
      models.value.push({ name, alias: '' })
  modelsFound.value = []
}
function addModel() {
  if (!form.value.models) form.value.models = []
  models.value.push({ name: '', alias: '' })
}
function removeKey(index: number) {
  keys.value.splice(index, 1)
  keyHeaders.value.splice(index, 1); keyStatuses.value.splice(index, 1)
}
function addKey() {
  if (!form.value['api-key-entries']) form.value['api-key-entries'] = []
  keys.value.push({ 'api-key': '', 'proxy-url': '' })
  keyHeaders.value.push([])
  keyStatuses.value.push('idle')
}
function setCloak(value: boolean) {
  if (value)
    form.value.cloak = {
      mode: 'auto',
      'strict-mode': false,
      'sensitive-words': [],
    }
  else delete form.value.cloak
}
function setThinking(model: ModelEntry, value: string) {
  const thinking = { ...model.thinking, levels: lines(value) } as Record<string, unknown>
  for (const field of ['zero_allowed', 'zero-allowed', 'zeroAllowed', 'dynamic_allowed', 'dynamic-allowed', 'dynamicAllowed']) delete thinking[field]
  model.thinking = thinking
}
</script>
<template>
  <NDrawer
    :show="show"
    width="min(820px, 100vw)"
    placement="right"
    :on-update:show="
      (value) => {
        if (!saving) emit('update:show', value)
      }
    "
    :trap-focus="!modelsFound.length"
  >
    <NDrawerContent
      :title="`${row ? t('编辑', 'Edit') : t('新增', 'Add')} ${providerLabels[kind]}`"
      closable
    >
      <NForm label-placement="top" class="openaiEditForm" :disabled="disabled || saving || probing">
        <div class="basicFields">
          <NFormItem v-if="kind === 'openai'" :label="t('名称', 'Name')">
            <NInput v-model:value="form.name as string" />
          </NFormItem>
          <NFormItem :label="t('接口地址', 'Base URL')">
            <NInput
              v-model:value="form['base-url'] as string"
              :placeholder="
                ['gemini', 'interactions', 'claude'].includes(kind)
                  ? t('留空使用官方地址', 'Leave blank for default endpoint')
                  : 'https://…'
              "
            />
          </NFormItem>
          <NFormItem
            v-if="kind !== 'openai'"
            :label="t('API 密钥', 'API key')"
          >
            <NInput
              v-model:value="form['api-key'] as string"
              type="password"
              show-password-on="click"
            />
          </NFormItem>
          <NFormItem :label="t('凭证索引', 'Auth index')">
            <NInput v-model:value="form['auth-index'] as string" />
          </NFormItem>
          <NFormItem :label="t('优先级', 'Priority')">
            <NInputNumber
              v-model:value="form.priority as number"
              :precision="0"
            />
          </NFormItem>
          <NFormItem v-if="kind !== 'openai'" :label="t('权重', 'Weight')">
            <NInputNumber
              v-model:value="form.weight as number"
              :min="0"
              :precision="0"
            />
          </NFormItem>
          <NFormItem :label="t('模型前缀', 'Model prefix')">
            <NInput v-model:value="form.prefix as string" />
          </NFormItem>
          <NFormItem
            v-if="kind !== 'openai'"
            :label="t('代理地址', 'Proxy URL')"
          >
            <NInput v-model:value="form['proxy-url'] as string" />
          </NFormItem>
          <NFormItem :label="t('冷却策略', 'Cooling policy')">
            <NSelect
              v-model:value="cooling"
              clearable
              :placeholder="t('继承全局配置', 'Inherit global setting')"
              :options="[
                { label: t('启用冷却', 'Enable cooling'), value: 0 },
                { label: t('禁用冷却', 'Disable cooling'), value: 1 },
              ]"
            />
          </NFormItem>
          <NFormItem v-if="['codex', 'xai'].includes(kind)" label="WebSocket">
            <NSwitch v-model:value="form.websockets as boolean" />
          </NFormItem>
        </div>
        <section class="formSection">
          <div class="section-heading">
            <h3>{{ t('自定义请求头', 'Custom headers') }}</h3>
            <NButton
              size="small"
              @click="headers.push({ name: '', value: '' })"
            >
              {{ t('添加', 'Add') }}
            </NButton>
          </div>
          <div v-for="(entry, i) in headers" :key="i" class="header-row">
            <NInput
              v-model:value="entry.name"
              :placeholder="t('名称', 'Name')"
            />
            <NInput
              v-model:value="entry.value"
              :placeholder="t('值', 'Value')"
            />
            <NButton quaternary type="error" @click="headers.splice(i, 1)">
              {{
                t('移除', 'Remove')
              }}
            </NButton>
          </div>
        </section>
        <section v-if="kind === 'openai'" class="keyEntriesSection">
          <div class="keyEntriesHeader"><h3 class="keyEntriesTitle">{{ t('API 密钥列表','API keys') }}</h3><span class="keyEntriesHint">{{ t('为此提供商配置多个密钥，支持独立权重、代理及请求头','Configure multiple keys with independent weights, proxies and headers') }}</span></div>
          <div class="keyEntriesToolbar"><span class="keyEntriesCount">{{ keys.length }} {{ t('把密钥','keys') }}</span><NButton size="small" @click="addKey">{{ t('添加密钥','Add key') }}</NButton></div>
          <div class="keyTableShell"><div class="keyTableHeader"><span>#</span><span>{{ t('状态','Status') }}</span><span>API Key</span><span>{{ t('权重','Weight') }}</span><span>{{ t('代理地址','Proxy URL') }}</span><span>{{ t('操作','Actions') }}</span></div><div v-for="(entry,i) in keys" :key="i" class="keyTableRow"><span class="keyTableColIndex">{{ i+1 }}</span><span class="keyTableColStatus"><NTag size="small" :bordered="false" :type="keyStatuses[i] === 'success' ? 'success' : keyStatuses[i] === 'failed' ? 'error' : 'default'">{{ keyStatuses[i] === 'success' ? '✓' : keyStatuses[i] === 'failed' ? '×' : keyStatuses[i] === 'pending' ? '…' : '—' }}</NTag></span><div class="keyTableColKey"><NInput v-model:value="entry['api-key'] as string" type="password" show-password-on="click" /></div><div class="keyTableColWeight"><NInputNumber v-model:value="entry.weight as number | null" :min="0" :precision="0" /></div><div class="keyTableColProxy"><NInput v-model:value="entry['proxy-url'] as string" /></div><div class="keyTableColAction"><NButton size="tiny" :loading="probing" :disabled="!testModel || saving" @click="testKey(i)">{{ t('测试','Test') }}</NButton><NButton size="tiny" quaternary type="error" @click="removeKey(i)">{{ t('移除','Remove') }}</NButton></div></div></div>
          <NCollapse><NCollapseItem :title="t('密钥高级配置','Advanced key configuration')" name="keys"><div v-for="(entry,i) in keys" :key="i" class="keyAdvanced"><NFormItem :label="`#${i+1} ${t('凭证索引','Auth index')}`"><NInput v-model:value="entry['auth-index'] as string" /></NFormItem><div class="section-heading"><span>{{ t('密钥请求头','Key headers') }}</span><NButton size="tiny" @click="keyHeaders[i]?.push({name:'',value:''})">{{ t('添加','Add') }}</NButton></div><div v-for="(header,index) in keyHeaders[i]" :key="index" class="header-row"><NInput v-model:value="header.name" :placeholder="t('名称','Name')" /><NInput v-model:value="header.value" :placeholder="t('值','Value')" /><NButton size="tiny" quaternary type="error" @click="keyHeaders[i]?.splice(index,1)">{{ t('移除','Remove') }}</NButton></div></div></NCollapseItem></NCollapse>
        </section>
        <section class="modelConfigSection">
          <div class="modelConfigHeader">
            <h3 class="modelConfigTitle">{{ t('模型配置', 'Models') }}</h3>
            <div class="actions">
              <NButton size="small" @click="addModel">
                {{
                  t('添加模型', 'Add model')
                }}
              </NButton>
              <NButton size="small" :loading="probing" @click="probe(false)">
                {{
                  t('获取模型', 'Discover models')
                }}
              </NButton>
            </div>
          </div>
          <div v-if="modelsFound.length" class="openaiModelsContent"><div class="modelDiscoveryToolbar"><div class="modelDiscoveryToolbarActions"><NButton size="small" @click="chosenModels = modelsFound.filter(name => !models.some(model => model.name === name))">{{ t('全选','Select all') }}</NButton><NButton size="small" @click="chosenModels = []">{{ t('清空','Clear') }}</NButton></div><span class="modelDiscoverySelectionSummary">{{ chosenModels.length }} {{ t('个已选择','selected') }}</span></div><div class="modelDiscoveryList"><label v-for="name in modelsFound" :key="name" :class="['modelDiscoveryRow',{ modelDiscoveryRowSelected: chosenModels.includes(name) }]"><NCheckbox :checked="chosenModels.includes(name)" :disabled="models.some(model => model.name === name)" @update:checked="checked => chosenModels = checked ? [...chosenModels,name] : chosenModels.filter(item => item !== name)" /><span class="modelDiscoveryNameText">{{ name }}</span><span v-if="models.some(model => model.name === name)" class="modelDiscoveryAddedBadge">{{ t('已添加','Already added') }}</span></label></div><NButton type="primary" size="small" :disabled="!chosenModels.length" @click="addModels">{{ t('添加所选模型','Add selected models') }}</NButton></div>
          <div v-for="(model, i) in models" :key="i" class="modelInputItem">
            <div class="modelInputRow">
              <NInput
                v-model:value="model.name"
                :placeholder="t('模型名称', 'Model name')"
              />
              <NInput
                v-model:value="model.alias as string"
                :placeholder="t('别名', 'Alias')"
              />
              <NButton
                size="small"
                quaternary
                type="error"
                @click="models.splice(i, 1)"
              >
                {{ t('移除', 'Remove') }}
              </NButton>
            </div>
            <details>
              <summary>
                {{ t('模型高级设置', 'Advanced model settings') }}
              </summary>
              <div class="advancedFields">
                <NFormItem :label="t('优先级', 'Priority')">
                  <NInputNumber
                    v-model:value="model.priority as number | null"
                    :precision="0"
                  />
                </NFormItem>
                <NFormItem :label="t('测试模型', 'Test model')">
                  <NInput v-model:value="model['test-model'] as string" />
                </NFormItem>
                <NFormItem :label="t('支持图片', 'Image support')">
                  <NSwitch v-model:value="model.image as boolean" />
                </NFormItem>
                <NFormItem :label="t('强制映射', 'Force mapping')">
                  <NSwitch v-model:value="model['force-mapping'] as boolean" />
                </NFormItem>
                <NFormItem :label="t('输入模态', 'Input modalities')">
                  <NSelect
                    v-model:value="model['input-modalities'] as string[]"
                    multiple
                    tag
                    filterable
                    :options="
                      ['text', 'image', 'audio', 'video', 'pdf'].map((x) => ({
                        label: x,
                        value: x,
                      }))
                    "
                  />
                </NFormItem>
                <NFormItem :label="t('输出模态', 'Output modalities')">
                  <NSelect
                    v-model:value="model['output-modalities'] as string[]"
                    multiple
                    tag
                    filterable
                    :options="
                      ['text', 'image', 'audio'].map((x) => ({
                        label: x,
                        value: x,
                      }))
                    "
                  />
                </NFormItem>
                <NFormItem
                  :label="
                    t(
                      '思考等级（逗号分隔）',
                      'Thinking levels (comma separated)',
                    )
                  "
                >
                  <NInput
                    :value="
                      ((model.thinking?.levels as string[]) ?? []).join(', ')
                    "
                    @update:value="(value) => setThinking(model, value)"
                  />
                </NFormItem>
              </div>
            </details>
          </div>
          <NFormItem
            v-if="kind !== 'openai'"
            :label="
              t(
                '排除模型（每行一个，支持通配符）',
                'Excluded models (one per line, wildcards supported)',
              )
            "
          >
            <NInput
              v-model:value="excluded"
              type="textarea"
              :autosize="{ minRows: 2, maxRows: 5 }"
            />
          </NFormItem>
        </section>
        <section v-if="kind === 'claude'" class="formSection">
          <h3>{{ t('Claude 高级设置', 'Claude advanced settings') }}</h3>
          <div class="advancedFields">
            <NFormItem
              :label="t('重建中间系统消息', 'Rebuild mid-system message')"
            >
              <NSwitch
                v-model:value="form['rebuild-mid-system-message'] as boolean"
              />
            </NFormItem>
            <NFormItem :label="t('指纹配置', 'Fingerprint profile')">
              <NSelect
                v-model:value="form['fingerprint-profile'] as string"
                clearable
                :options="
                  ['', 'claude-code-cli'].map((x) => ({ label: x, value: x }))
                "
              />
            </NFormItem>
            <NFormItem :label="t('请求伪装', 'Request cloaking')">
              <NSwitch :value="!!cloak" @update:value="setCloak" />
            </NFormItem>
          </div>
          <div v-if="cloak" class="advancedFields">
            <NFormItem :label="t('伪装模式', 'Cloak mode')">
              <NSelect
                v-model:value="cloak.mode as string"
                :options="
                  ['auto', 'always', 'never'].map((x) => ({
                    label: x,
                    value: x,
                  }))
                "
              />
            </NFormItem>
            <NFormItem :label="t('严格模式', 'Strict mode')">
              <NSwitch v-model:value="cloak['strict-mode'] as boolean" />
            </NFormItem>
            <NFormItem :label="t('缓存用户 ID', 'Cache user ID')">
              <NSwitch v-model:value="cloak['cache-user-id'] as boolean" />
            </NFormItem>
            <NFormItem
              :label="t('敏感词（每行一个）', 'Sensitive words (one per line)')"
            >
              <NInput v-model:value="sensitiveWords" type="textarea" />
            </NFormItem>
          </div>
        </section>
        <section
          v-if="['openai', 'codex', 'xai', 'meta', 'claude'].includes(kind)"
          class="modelTestPanel"
        >
          <h3 class="modelTestLabel">{{ t('连通测试', 'Connection test') }}</h3>
          <div class="modelTestControls">
            <NSelect
              v-if="kind === 'openai' && keys.length"
              v-model:value="keyIndex"
              :options="
                keys.map((_, i) => ({ label: `Key #${i + 1}`, value: i }))
              "
            />
            <NSelect
              v-if="kind !== 'meta'"
              v-model:value="testModel"
              filterable
              tag
              :placeholder="
                t('选择或输入测试模型', 'Select or enter test model')
              "
              :options="
                models
                  .filter((x) => x.name)
                  .map((x) => ({ label: x.name, value: x.name }))
              "
            />
            <NButton
              :loading="probing"
              :disabled="kind !== 'meta' && !testModel"
              @click="probe(true)"
            >
              {{ t('测试请求', 'Test request') }}
            </NButton>
          </div>
          <NButton
            v-if="kind === 'openai' && keys.length > 1"
            :loading="probing"
            :disabled="!testModel"
            @click="testAllKeys"
          >
            {{ t('测试全部密钥', 'Test all keys') }}
          </NButton>
          <NTag v-if="models.length" size="small" :bordered="false">
            {{ models.length }} {{ t('个模型', 'models') }}
          </NTag>
        </section>
      </NForm>
      <template #footer>
        <div class="actions">
          <NButton @click="emit('update:show', false)">
            {{
              t('取消', 'Cancel')
            }}
          </NButton>
          <NButton type="primary" :loading="saving" :disabled="disabled || probing" @click="save">
            {{
              t('保存', 'Save')
            }}
          </NButton>
        </div>
      </template>
    </NDrawerContent>
  </NDrawer>
</template>
<style scoped src="./provider-editor.css"></style>
<style scoped>
/* Source drawer form structure; Naive UI supplies Helper field/control styling. */
.basicFields { display:flex; flex-direction:column; gap:0; }
.formSection { display:flex; flex-direction:column; gap:10px; }
.formSection h3 { margin:0; font-size:14px; font-weight:600; }
.section-heading,.actions { display:flex; align-items:center; justify-content:space-between; gap:8px; }
.actions { justify-content:flex-end; }
.header-row { display:grid; grid-template-columns:1fr 1fr auto; gap:8px; margin:8px 0; }
.modelInputItem { padding:12px; border:1px solid var(--cpa-border); border-radius:var(--cpa-radius-sm); background:var(--cpa-surface-muted); margin-top:8px; }
.modelInputRow { display:grid; grid-template-columns:minmax(0,1fr) minmax(0,1fr) auto; gap:8px; }
.advancedFields { display:grid; grid-template-columns:repeat(2,minmax(0,1fr)); gap:0 16px; }
.keyAdvanced { padding:12px 0; border-top:1px solid var(--cpa-border); }
summary { color:var(--cpa-text-muted); cursor:pointer; margin:10px 0; }
.n-input-number { width:100%; }
@media(max-width:600px) { .advancedFields,.header-row { grid-template-columns:1fr; } .modelInputRow { grid-template-columns:1fr; } }
</style>
