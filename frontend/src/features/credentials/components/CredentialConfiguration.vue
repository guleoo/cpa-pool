<script setup lang="ts">
import { ref, toRefs } from 'vue'
import {
  NButton,
  NForm,
  NFormItem,
  NInput,
  NInputNumber,
  NSpace,
  NSwitch,
  type InputInst,
} from 'naive-ui'
import type { CredentialConfigurationEditor } from '../model/useCredentialConfiguration'
import { useI18n } from '@/shared/i18n'
const props = defineProps<{ editor: CredentialConfigurationEditor }>()
const { t } = useI18n()
const { form, headers, excluded, loading, loaded, saving, readOnly, dirty } =
  toRefs(props.editor)
const excludedInput = ref<InputInst | null>(null)
function focusExcluded() {
  document
    .getElementById('credential-excluded-models')
    ?.scrollIntoView({ block: 'center' })
  excludedInput.value?.focus()
}
defineExpose({ focusExcluded })
</script>
<template>
  <n-space class="configuration-actions">
    <n-button
      :loading="loading || saving"
      :disabled="saving"
      @click="editor.load"
    >
      {{ t('重新读取', 'Reload') }}
    </n-button>
    <n-button
      type="primary"
      :loading="loading || saving"
      :disabled="!editor.canSave"
      @click="editor.save"
    >
      {{ t('保存配置', 'Save configuration') }}
    </n-button>
  </n-space>
  <p v-if="editor.error" class="configuration-notice" role="status">
    {{ editor.error }}
  </p>
  <p v-if="editor.sharedSourceReadOnly" class="configuration-notice">
    {{
      t(
        '此文件包含多个凭证，无法确认独立配置项；当前仅可查看。',
        'This file contains multiple credentials without an independently identified record; configuration is read-only.',
      )
    }}
  </p>
  <n-space v-if="dirty" class="configuration-actions">
    <span>{{ t('有未保存的修改', 'Unsaved changes') }}</span><n-button
      :disabled="saving"
      @click="editor.reset"
    >
      {{ t('重置草稿', 'Reset draft') }}
    </n-button>
  </n-space>
  <n-form
    label-placement="top"
    :disabled="!loaded || loading || saving || readOnly"
    class="configuration-form"
  >
    <div class="two-columns">
      <n-form-item :label="t('优先级', 'Priority')">
        <n-input-number v-model:value="form.priority" :precision="0" />
      </n-form-item>
      <n-form-item :label="t('权重', 'Weight')">
        <n-input-number v-model:value="form.weight" :min="0" />
      </n-form-item>
    </div>
    <n-form-item :label="t('别名', 'Alias')">
      <n-input
        v-model:value="form.note"
        type="textarea"
        :autosize="{ minRows: 2 }"
      />
    </n-form-item>
    <n-form-item :label="t('模型前缀', 'Model prefix')">
      <n-input v-model:value="form.prefix" />
    </n-form-item>
    <n-form-item :label="t('上游地址', 'Base URL')">
      <n-input v-model:value="form.base_url" />
    </n-form-item>
    <n-form-item :label="t('代理地址', 'Proxy URL')">
      <n-input v-model:value="form.proxy_url" />
    </n-form-item>
    <div class="two-columns">
      <n-form-item label="WebSocket">
        <n-switch v-model:value="form.websockets" />
      </n-form-item>
      <n-form-item :label="t('使用 API', 'Use API')">
        <n-switch v-model:value="form.using_api" />
      </n-form-item>
      <n-form-item :label="t('禁用冷却', 'Disable cooling')">
        <n-switch v-model:value="form.disable_cooling" />
      </n-form-item>
      <n-form-item :label="t('请求重试次数', 'Request retries')">
        <n-input-number
          v-model:value="form.request_retry"
          :min="0"
          :precision="0"
        />
      </n-form-item>
    </div>
    <n-form-item
      id="credential-excluded-models"
      :label="t('排除模型，每行一个', 'Excluded models, one per line')"
    >
      <n-input
        ref="excludedInput"
        v-model:value="excluded"
        type="textarea"
        :autosize="{ minRows: 3 }"
      />
    </n-form-item>
    <n-form-item :label="t('自定义请求头', 'Custom headers')">
      <div class="headers">
        <div v-for="(header, index) in headers" :key="index" class="header-row">
          <n-input v-model:value="header.key" placeholder="Header" />
          <n-input
            v-model:value="header.value"
            type="password"
            show-password-on="click"
            :placeholder="t('值', 'Value')"
          />
          <n-button
            :disabled="readOnly || !loaded || loading || saving"
            @click="headers.splice(index, 1)"
          >
            {{ t('移除', 'Remove') }}
          </n-button>
        </div>
        <n-button
          dashed
          :disabled="readOnly || !loaded || loading || saving"
          @click="headers.push({ key: '', value: '' })"
        >
          {{ t('添加请求头', 'Add header') }}
        </n-button>
      </div>
    </n-form-item>
  </n-form>
</template>
<style scoped>
.configuration-notice {
  color: var(--cpa-text-muted);
  font-size: 12px;
  line-height: 1.6;
}
.configuration-actions {
  margin-bottom: 20px;
}
.configuration-form {
  margin-top: 16px;
}
.two-columns {
  display: grid;
  grid-template-columns: 1fr 1fr;
  gap: 0 16px;
}
.headers {
  width: 100%;
  display: flex;
  flex-direction: column;
  gap: 10px;
}
.header-row {
  display: grid;
  grid-template-columns: 1fr 1fr auto;
  gap: 8px;
}
@media (max-width: 600px) {
  .two-columns {
    grid-template-columns: 1fr;
  }
  .header-row {
    grid-template-columns: 1fr;
  }
}
</style>
