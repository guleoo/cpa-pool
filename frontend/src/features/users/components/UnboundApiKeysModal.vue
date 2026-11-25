<script setup lang="ts">
import { computed, h, onBeforeUnmount, ref, watch } from 'vue'
import { useRouter } from 'vue-router'
import {
  NButton,
  NDataTable,
  NInput,
  NForm,
  NFormItem,
  NSelect,
  NModal,
  NSpace,
  useMessage,
  useDialog,
  type DataTableColumns,
} from 'naive-ui'
import { ExternalLink, RefreshCw, Search, Trash2, UserRoundPlus } from 'lucide-vue-next'
import { bindUnboundApiKey, deleteUnboundApiKey, listUnboundApiKeys, type UnboundApiKeySummary } from '../api/usersApi'
import { useI18n } from '@/shared/i18n'
import { formatDateTime, formatInteger } from '@/shared/utils/format'
import type { UserSummary } from '@/shared/types/api'

const props = defineProps<{ show: boolean; users: UserSummary[] }>()
const emit = defineEmits<{ 'update:show': [boolean]; bound: [] }>()
const { t, errorText } = useI18n()
const router = useRouter()
const message = useMessage()
const dialog = useDialog()

const loading = ref(false)
const items = ref<UnboundApiKeySummary[]>([])
const keyword = ref('')
const deletingHash = ref<string | null>(null)
const bindVisible = ref(false)
const bindTarget = ref<UnboundApiKeySummary | null>(null)
const bindUserId = ref<number | null>(null)
const bindDescription = ref('')
const isBinding = ref(false)
const busy = computed(() => deletingHash.value !== null || isBinding.value)
const userOptions = computed(() => props.users.map((user) => ({
  value: user.id,
  label: user.nickname.trim() && user.nickname !== user.username
    ? `${user.nickname} (${user.username})`
    : user.username,
  disabled: user.disabled_at !== null || !user.quota.can_create_keys,
})))
let generation = 0

const filtered = computed(() =>
  items.value.filter((item) =>
    `${item.api_key_hash} ${item.api_key_preview}`
      .toLowerCase()
      .includes(keyword.value.trim().toLowerCase()),
  ),
)

async function load() {
  const token = ++generation
  loading.value = true
  try {
    const response = await listUnboundApiKeys()
    if (token === generation) items.value = response.items
  } catch (error) {
    if (token === generation)
      message.error(
        errorText(
          error,
          '加载未绑定密钥失败',
          'Failed to load unbound API keys',
        ),
      )
  } finally {
    if (token === generation) loading.value = false
  }
}

async function viewCalls(item: UnboundApiKeySummary) {
  try {
    await router.push({
      path: '/admin/records',
      query: { api_key_hash: item.api_key_hash, range: 'all' },
    })
    emit('update:show', false)
  } catch (error) {
    message.error(
      errorText(error, '打开调用记录失败', 'Failed to open request records'),
    )
  }
}

function openBind(item: UnboundApiKeySummary) {
  if (busy.value) return
  bindTarget.value = item
  bindUserId.value = null
  bindDescription.value = ''
  bindVisible.value = true
}

async function bindKey() {
  const target = bindTarget.value
  const userId = bindUserId.value
  const description = bindDescription.value.trim()
  if (!target || busy.value) return
  if (userId === null || !description) {
    message.warning(t('请选择用户并填写密钥描述', 'Select a user and enter a key description'))
    return
  }
  isBinding.value = true
  try {
    await bindUnboundApiKey(target.api_key_hash, { user_id: userId, description })
    items.value = items.value.filter((item) => item.api_key_hash !== target.api_key_hash)
    bindVisible.value = false
    emit('bound')
    message.success(t('密钥已绑定', 'API key bound'))
    if (props.show) await load()
  } catch (error) {
    message.error(errorText(error, '绑定密钥失败', 'Failed to bind API key'))
  } finally {
    isBinding.value = false
  }
}

function confirmDelete(item: UnboundApiKeySummary) {
  if (busy.value) return
  const confirmation = dialog.warning({
    title: t('删除 CPA 密钥', 'Delete CPA API key'),
    content: t(
      `从 CPA 删除密钥 ${item.api_key_preview}？该密钥将无法继续发起请求，历史调用记录保留。`,
      `Delete ${item.api_key_preview} from CPA? This key will stop accepting requests. Historical request records will be retained.`,
    ),
    positiveText: t('确认删除', 'Delete key'),
    negativeText: t('取消', 'Cancel'),
    onPositiveClick: async () => {
      if (busy.value) return false
      deletingHash.value = item.api_key_hash
      confirmation.loading = true
      try {
        await deleteUnboundApiKey(item.api_key_hash)
        // Remove only after the server has verified the current CPA list.
        items.value = items.value.filter((key) => key.api_key_hash !== item.api_key_hash)
        message.success(t('CPA 密钥已删除', 'CPA API key deleted'))
        if (props.show) await load()
        return true
      } catch (error) {
        message.error(errorText(error, '删除 CPA 密钥失败', 'Failed to delete CPA API key'))
        return false
      } finally {
        deletingHash.value = null
        confirmation.loading = false
      }
    },
  })
}

const columns = computed<DataTableColumns<UnboundApiKeySummary>>(() => [
  {
    title: t('密钥（已掩码）', 'API key (masked)'),
    key: 'api_key_preview',
    minWidth: 230,
    render: (item) =>
      h('div', { class: 'unbound-key-identity' }, [
        h('strong', item.api_key_preview),
        h('code', { title: item.api_key_hash }, item.api_key_hash),
      ]),
  },
  {
    title: t('调用次数', 'Requests'),
    key: 'request_count',
    width: 115,
    sorter: (a, b) => a.request_count - b.request_count,
    render: (item) => formatInteger(item.request_count),
  },
  {
    title: t('首次出现', 'First seen'),
    key: 'first_seen_at',
    minWidth: 150,
    render: (item) => formatDateTime(item.first_seen_at),
  },
  {
    title: t('最后出现', 'Last seen'),
    key: 'last_seen_at',
    minWidth: 150,
    render: (item) => formatDateTime(item.last_seen_at),
  },
  {
    title: t('操作', 'Actions'),
    key: 'actions',
    width: 300,
    fixed: 'right',
    render: (item) => h(NSpace, { size: 6, wrap: false }, { default: () => [
      h(NButton, {
        size: 'small', secondary: true, type: 'primary', onClick: () => viewCalls(item),
      }, { icon: () => h(ExternalLink, { size: 13 }), default: () => t('查看调用', 'View calls') }),
      h(NButton, {
        size: 'small', secondary: true, type: 'primary',
        disabled: loading.value || busy.value, onClick: () => openBind(item),
      }, { icon: () => h(UserRoundPlus, { size: 13 }), default: () => t('绑定', 'Bind') }),
      h(NButton, {
        size: 'small', secondary: true, type: 'error',
        loading: deletingHash.value === item.api_key_hash,
        disabled: loading.value || busy.value,
        onClick: () => confirmDelete(item),
      }, { icon: () => h(Trash2, { size: 13 }), default: () => t('删除', 'Delete') }),
    ] }),
  },
])

watch(
  () => props.show,
  (value) => {
    generation++
    if (!value && !isBinding.value) bindVisible.value = false
    if (value) {
      keyword.value = ''
      items.value = []
      void load()
    }
  },
  { immediate: true },
)

onBeforeUnmount(() => {
  generation++
})
</script>
<template>
  <n-modal
    :show="show"
    :mask-closable="!busy"
    :closable="!busy"
    :close-on-esc="!busy"
    preset="card"
    :title="t('未绑定的密钥', 'Unbound API keys')"
    style="width: min(1000px, calc(100vw - 32px))"
    @update:show="emit('update:show', $event)"
  >
    <p class="unbound-description">
      {{
        t(
          'CPA 当前可用且未绑定用户的密钥，调用统计包含历史明细和已归档用量。',
          'Current CPA API keys that are unbound to users. Request counts include retained details and archived usage.',
        )
      }}
    </p>
    <div class="unbound-toolbar">
      <n-input
        v-model:value="keyword"
        clearable
        :placeholder="t('搜索密钥掩码或 Hash', 'Search masked key or hash')"
      >
        <template #prefix><Search :size="14" /></template>
      </n-input>
      <n-space align="center">
        <span class="unbound-count">
          {{ formatInteger(filtered.length) }} {{ t('把密钥', 'keys') }}
        </span>
        <n-button secondary :loading="loading" :disabled="busy" @click="load">
          <template #icon><RefreshCw :size="14" /></template>
          {{ t('刷新', 'Refresh') }}
        </n-button>
      </n-space>
    </div>
    <n-data-table
      :columns="columns"
      :data="filtered"
      :loading="loading"
      :row-key="(item: UnboundApiKeySummary) => item.api_key_hash"
      :bordered="false"
      :scroll-x="980"
      :pagination="{
        defaultPageSize: 10,
        showSizePicker: true,
        pageSizes: [10, 20, 50],
      }"
    />
  </n-modal>
  <n-modal
    v-model:show="bindVisible"
    preset="card"
    :title="t('绑定密钥', 'Bind API key')"
    :mask-closable="!isBinding"
    :closable="!isBinding"
    :close-on-esc="!isBinding"
    style="width: min(480px, calc(100vw - 32px))"
  >
    <p class="unbound-description">
      {{ t('仅之后的新调用归属所选用户；历史调用保持原归属，不补扣余额或密钥额度。', 'Only subsequent new requests belong to the selected user. Historical ownership, balances and key usage remain unchanged.') }}
    </p>
    <n-form label-placement="top" @submit.prevent="bindKey">
      <n-form-item :label="t('密钥', 'API key')">
        <code>{{ bindTarget?.api_key_preview }}</code>
      </n-form-item>
      <n-form-item :label="t('用户', 'User')" required>
        <n-select
          v-model:value="bindUserId"
          :options="userOptions"
          :disabled="isBinding"
          filterable
          :placeholder="t('选择用户', 'Select a user')"
        />
      </n-form-item>
      <n-form-item :label="t('密钥描述', 'Key description')" required>
        <n-input
          v-model:value="bindDescription"
          :disabled="isBinding"
          :placeholder="t('例如：工作调用', 'Example: Work requests')"
          @keyup.enter="bindKey"
        />
      </n-form-item>
    </n-form>
    <template #footer>
      <n-space justify="end">
        <n-button :disabled="isBinding" @click="bindVisible = false">
          {{ t('取消', 'Cancel') }}
        </n-button>
        <n-button type="primary" :loading="isBinding" :disabled="bindUserId === null || !bindDescription.trim()" @click="bindKey">
          {{ t('确认绑定', 'Bind key') }}
        </n-button>
      </n-space>
    </template>
  </n-modal>
</template>
<style scoped>
.unbound-description {
  margin: 0 0 16px;
  color: var(--cpa-text-muted);
  font-size: 12px;
}
.unbound-toolbar {
  display: flex;
  justify-content: space-between;
  gap: 12px;
  margin-bottom: 16px;
}
.unbound-toolbar > .n-input {
  max-width: 420px;
}
.unbound-count {
  white-space: nowrap;
  font-size: 12px;
  color: var(--cpa-text-muted);
}
:deep(.unbound-key-identity) {
  display: flex;
  flex-direction: column;
  gap: 5px;
}
:deep(.unbound-key-identity strong) {
  font-family: var(--cpa-font-mono, monospace);
  font-size: 12px;
}
:deep(.unbound-key-identity code) {
  font-size: 10px;
  color: var(--cpa-text-muted);
  overflow-wrap: anywhere;
}
:deep(.n-button__content) {
  gap: 6px;
}
@media (max-width: 600px) {
  .unbound-toolbar {
    flex-direction: column;
  }
  .unbound-toolbar > .n-input {
    max-width: none;
  }
}
</style>
