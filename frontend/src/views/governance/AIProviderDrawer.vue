<script setup lang="ts">
import { computed, reactive, ref, watch } from 'vue'
import { ElMessage } from 'element-plus'
import { aiAdminApi, type AIProviderItem, type AIProviderPayload } from '../../api/aiAdmin'

const props = defineProps<{
  modelValue: boolean
  item?: AIProviderItem | null
}>()
const emit = defineEmits<{
  (e: 'update:modelValue', value: boolean): void
  (e: 'saved', provider: AIProviderItem): void
}>()

const form = reactive({
  id: '',
  label: '',
  base_url: '',
  model: '',
  api_key: '',
  timeout_seconds: 60,
  max_tokens: 2000,
  supports_json: true,
  supports_stream: true,
  supports_tools: false,
  enabled: true,
  is_default: false,
  is_router: false,
})
const saving = ref(false)
const testing = ref(false)
const testResult = ref('')
const testOK = ref<boolean | null>(null)
const error = ref('')
const editing = computed(() => Boolean(props.item?.id))
const title = computed(() => (editing.value ? '编辑模型供应方' : '新增模型供应方'))

watch(
  () => [props.modelValue, props.item] as const,
  ([open, item]) => {
    if (!open) return
    form.id = item?.id ?? ''
    form.label = item?.label ?? ''
    form.base_url = item?.base_url ?? ''
    form.model = item?.model ?? ''
    form.api_key = ''
    form.timeout_seconds = item?.timeout_seconds ?? 60
    form.max_tokens = item?.max_tokens ?? 2000
    form.supports_json = item?.supports_json ?? true
    form.supports_stream = item?.supports_stream ?? true
    form.supports_tools = item?.supports_tools ?? false
    form.enabled = item?.enabled ?? true
    form.is_default = item?.is_default ?? false
    form.is_router = item?.is_router ?? false
    error.value = ''
    testResult.value = ''
    testOK.value = null
  },
  { immediate: true },
)

function close() {
  if (!saving.value) emit('update:modelValue', false)
}

function payload(): AIProviderPayload {
  return {
    label: form.label.trim(),
    base_url: form.base_url.trim(),
    model: form.model.trim(),
    api_key: form.api_key.trim() || undefined,
    timeout_seconds: Number(form.timeout_seconds) || 60,
    max_tokens: Number(form.max_tokens) || 2000,
    supports_json: form.supports_json,
    supports_stream: form.supports_stream,
    supports_tools: form.supports_tools,
    enabled: form.enabled,
    is_default: form.is_default,
    is_router: form.is_router,
  }
}

async function save() {
  error.value = ''
  if (!form.label.trim() || !form.base_url.trim() || !form.model.trim()) {
    error.value = '请填写显示名称、Base URL 与模型名称'
    return
  }
  if (!editing.value && !form.id.trim()) {
    error.value = '请填写供应方编号'
    return
  }
  if (!editing.value && !form.api_key.trim()) {
    error.value = '新建供应方必须填写 API Key'
    return
  }
  saving.value = true
  try {
    const saved = editing.value && props.item
      ? await aiAdminApi.update(props.item.id, { ...payload(), version: props.item.version })
      : await aiAdminApi.create({ ...payload(), id: form.id.trim() })
    ElMessage.success(editing.value ? '已保存' : '已新增供应方')
    emit('saved', saved)
    emit('update:modelValue', false)
  } catch (cause) {
    error.value = cause instanceof Error ? cause.message : '保存失败'
  } finally {
    saving.value = false
  }
}

async function test() {
  error.value = ''
  testResult.value = ''
  testOK.value = null
  if (!form.base_url.trim() || !form.model.trim()) {
    error.value = '连通性测试需要 Base URL 与模型名称'
    return
  }
  testing.value = true
  try {
    const result = await aiAdminApi.test({
      id: editing.value ? props.item?.id : undefined,
      base_url: form.base_url.trim(),
      model: form.model.trim(),
      api_key: form.api_key.trim() || undefined,
    })
    testOK.value = result.ok
    testResult.value = `${result.message} · ${result.latency_ms} ms`
  } catch (cause) {
    testOK.value = false
    testResult.value = cause instanceof Error ? cause.message : '测试失败'
  } finally {
    testing.value = false
  }
}
</script>

<template>
  <el-dialog :model-value="props.modelValue" :title="title" append-to-body align-center width="min(520px, calc(100vw - 24px))"
    destroy-on-close :close-on-click-modal="false" @close="close">
    <form class="space-y-3" @submit.prevent="save">
      <div v-if="!editing" class="space-y-1">
        <label class="text-xs text-muted" for="ai-provider-id">供应方编号</label>
        <input id="ai-provider-id" v-model="form.id" class="glass-input w-full text-sm" placeholder="如 deepseek"
          pattern="[a-z0-9][a-z0-9-]{0,31}" />
      </div>
      <div class="grid grid-cols-2 gap-3">
        <div class="space-y-1">
          <label class="text-xs text-muted" for="ai-provider-label">显示名称</label>
          <input id="ai-provider-label" v-model="form.label" class="glass-input w-full text-sm" placeholder="DeepSeek" />
        </div>
        <div class="space-y-1">
          <label class="text-xs text-muted" for="ai-provider-model">模型名称</label>
          <input id="ai-provider-model" v-model="form.model" class="glass-input w-full text-sm" placeholder="deepseek-flash" />
        </div>
      </div>
      <div class="space-y-1">
        <label class="text-xs text-muted" for="ai-provider-base">Base URL</label>
        <input id="ai-provider-base" v-model="form.base_url" class="glass-input w-full text-sm" placeholder="https://api.deepseek.com/v1" />
      </div>
      <div class="space-y-1">
        <label class="text-xs text-muted" for="ai-provider-key">API Key</label>
        <input id="ai-provider-key" v-model="form.api_key" type="password" class="glass-input w-full text-sm"
          :placeholder="editing ? `留空保持原密钥 ${props.item?.api_key_mask ?? ''}` : 'sk-…'" autocomplete="new-password" />
        <p class="text-xs text-subtle">密钥仅加密存储，保存后不回显明文。</p>
      </div>
      <div class="grid grid-cols-2 gap-3">
        <div class="space-y-1">
          <label class="text-xs text-muted" for="ai-provider-timeout">超时（秒）</label>
          <input id="ai-provider-timeout" v-model.number="form.timeout_seconds" type="number" min="10" max="120"
            class="glass-input w-full text-sm" />
        </div>
        <div class="space-y-1">
          <label class="text-xs text-muted" for="ai-provider-tokens">最大输出 Token</label>
          <input id="ai-provider-tokens" v-model.number="form.max_tokens" type="number" min="256" max="8192"
            class="glass-input w-full text-sm" />
        </div>
      </div>
      <fieldset class="flex flex-wrap gap-4 text-xs">
        <legend class="sr-only">能力</legend>
        <label class="flex items-center gap-1"><input v-model="form.supports_json" type="checkbox" />JSON 输出</label>
        <label class="flex items-center gap-1"><input v-model="form.supports_stream" type="checkbox" />流式</label>
        <label class="flex items-center gap-1"><input v-model="form.supports_tools" type="checkbox" />Tool Calling</label>
      </fieldset>
      <fieldset class="flex flex-wrap gap-4 text-xs">
        <legend class="sr-only">角色</legend>
        <label class="flex items-center gap-1"><input v-model="form.enabled" type="checkbox" />启用</label>
        <label class="flex items-center gap-1"><input v-model="form.is_default" type="checkbox" />设为默认对话模型</label>
        <label class="flex items-center gap-1"><input v-model="form.is_router" type="checkbox" />设为意图路由模型</label>
      </fieldset>
      <p v-if="error" class="text-xs text-danger" role="alert">{{ error }}</p>
      <p v-if="testResult" class="text-xs" :class="testOK ? 'text-success' : 'text-danger'" role="status">{{ testResult }}</p>
    </form>
    <template #footer>
      <div class="flex items-center gap-2">
        <button type="button" class="ghost-button ui-control-target text-xs" :disabled="testing || saving" @click="test">
          {{ testing ? '测试中…' : '测试连通性' }}
        </button>
        <span class="flex-1" />
        <button type="button" class="ghost-button ui-control-target text-xs" :disabled="saving" @click="close">取消</button>
        <button type="button" class="liquid-button ui-control-target text-xs" :disabled="saving" @click="save">
          {{ saving ? '保存中…' : '保存' }}
        </button>
      </div>
    </template>
  </el-dialog>
</template>
