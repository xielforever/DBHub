<script setup lang="ts">
import { computed, ref } from 'vue'
import { Sparkles } from 'lucide-vue-next'
import LoadingState from '../../../components/base/LoadingState.vue'
import type {
  CopilotMode, CopilotObjectRef, CopilotPreview, CopilotProvider, CopilotResult,
} from '../../../api/copilot'
import type { CopilotPhase } from '../useSqlCopilot'

const props = defineProps<{
  phase: CopilotPhase
  mode: CopilotMode
  prompt: string
  objects: CopilotObjectRef[]
  providers: CopilotProvider[]
  provider: string
  configured: boolean
  statusLoading: boolean
  preview: CopilotPreview | null
  result: CopilotResult | null
  error: string
  blockedReason: string
  readOnly: boolean
  selecting: boolean
  targetLabel: string
  sqlSource: 'full' | 'selection'
}>()
const emit = defineEmits<{
  (e: 'update:mode', value: CopilotMode): void
  (e: 'update:prompt', value: string): void
  (e: 'update:provider', value: string): void
  (e: 'pick-objects'): void
  (e: 'request-preview'): void
  (e: 'confirm'): void
  (e: 'check'): void
  (e: 'insert'): void
  (e: 'copy'): void
  (e: 'close'): void
  (e: 'reset'): void
  (e: 'retry-preview'): void
}>()

const copied = ref(false)
const modes: { id: CopilotMode; label: string }[] = [
  { id: 'generate', label: '生成 SQL' },
  { id: 'explain', label: '解释 SQL' },
  { id: 'fix', label: '纠正错误' },
]
const ready = computed(() => props.result?.status === 'ready' && !!props.result?.sql)
const checks = computed(() => props.result?.validation?.checks ?? [])
const canInsert = computed(() => ready.value && !props.readOnly && !!props.result?.sql)
const providerLabel = computed(() => props.providers.find(item => item.id === props.provider)?.label ?? '未选择模型')
const previewObjects = computed(() => props.preview?.model_input.objects ?? [])

async function copyResult() {
  emit('copy')
  copied.value = true
  window.setTimeout(() => { copied.value = false }, 1500)
}
function objectLabel(item: CopilotObjectRef) {
  return item.schema ? `${item.schema}.${item.table}` : item.table
}
</script>

<template>
  <section class="copilot-panel" aria-labelledby="copilot-title">
    <header class="copilot-panel__header">
      <h2 id="copilot-title" class="flex items-center gap-2 text-sm font-medium">
        <Sparkles class="h-4 w-4 text-accent" aria-hidden="true" /> AI 辅助
      </h2>
      <button type="button" class="ghost-button ui-control-target text-xs" @click="emit('close')">收起</button>
    </header>

    <div class="copilot-panel__body">
      <p v-if="statusLoading" class="text-xs text-muted" role="status">正在确认模型服务…</p>
      <p v-else-if="!configured" class="text-xs text-muted" role="status">
        模型服务尚未配置。当前无法使用 AI 辅助，普通 SQL 工作台不受影响。
      </p>

      <div v-else class="copilot-panel__form">
        <div class="copilot-panel__modes" role="group" aria-label="选择任务">
          <button v-for="item in modes" :key="item.id" type="button" class="ghost-button ui-control-target text-xs"
            :aria-pressed="mode === item.id" @click="emit('update:mode', item.id)">{{ item.label }}</button>
        </div>

        <p class="text-xs text-muted" role="status">
          目标：{{ targetLabel || '未选择' }} · 模型：{{ providerLabel }}
        </p>
        <label v-if="providers.length > 1" class="text-xs text-muted" for="copilot-provider">模型供应方</label>
        <select v-if="providers.length > 1" id="copilot-provider" class="glass-input !py-1 text-xs"
          :value="provider" @change="emit('update:provider', ($event.target as HTMLSelectElement).value)">
          <option v-for="item in providers" :key="item.id" :value="item.id">{{ item.label }} · {{ item.model }}</option>
        </select>

        <template v-if="mode === 'generate'">
          <label class="text-xs text-muted" for="copilot-prompt">希望查询什么</label>
          <textarea id="copilot-prompt" class="glass-input !py-2 text-xs" rows="3" :value="prompt"
            placeholder="例如：按客户汇总最近 7 天订单金额，降序排列"
            @input="emit('update:prompt', ($event.target as HTMLTextAreaElement).value)" />
          <div class="copilot-panel__objects">
            <button type="button" class="ghost-button ui-control-target text-xs" :disabled="selecting"
              @click="emit('pick-objects')">
              选择上下文对象（{{ objects.length }} / 8）
            </button>
            <p v-if="!objects.length" class="text-xs text-muted">至少选择一个表或视图。</p>
            <div v-else class="flex flex-wrap gap-1">
              <span v-for="item in objects" :key="`${item.schema}.${item.table}`" class="copilot-tag">{{ objectLabel(item) }}</span>
            </div>
          </div>
        </template>
        <p v-else class="text-xs text-muted">
          将使用编辑器中的{{ sqlSource === 'selection' ? '选中内容' : '全部 SQL' }}；
          {{ mode === 'fix' ? '并附上本次执行的错误摘要。' : '不读取执行计划。' }}
        </p>

        <p v-if="blockedReason" class="text-xs text-muted" role="status">{{ blockedReason }}</p>
        <div class="copilot-panel__actions">
          <button type="button" class="liquid-button ui-control-target text-xs"
            :disabled="!!blockedReason || phase === 'previewing' || phase === 'loading'"
            @click="emit('request-preview')">
            {{ phase === 'previewing' ? '正在整理外发内容…' : '检查外发内容' }}
          </button>
          <button v-if="phase !== 'idle'" type="button" class="ghost-button ui-control-target text-xs"
            @click="emit('reset')">重新开始</button>
        </div>
      </div>

      <LoadingState v-if="phase === 'loading'" variant="detail" label="正在生成 SQL…" />

      <div v-if="preview && phase === 'confirming'" class="copilot-preview">
        <h3 class="text-xs font-medium">确认外发内容</h3>
        <p class="text-xs text-muted">
          发送给 {{ providerLabel }}；有效期至 {{ new Date(preview.expires_at).toLocaleTimeString() }}；
          方言 {{ preview.dialect }}。
        </p>
        <pre class="copilot-code">{{ JSON.stringify(preview.model_input, null, 2) }}</pre>
        <p v-for="warning in preview.warnings" :key="warning" class="text-xs text-warning" role="status">提醒：{{ warning }}</p>
        <div class="copilot-panel__actions">
          <button type="button" class="ghost-button ui-control-target text-xs" @click="emit('retry-preview')">返回修改</button>
          <button type="button" class="liquid-button ui-control-target text-xs" @click="emit('confirm')">确认并生成</button>
        </div>
      </div>

      <p v-if="error" class="text-xs text-danger" role="alert">{{ error }}</p>
      <button v-if="phase === 'failed'" type="button" class="ghost-button ui-control-target text-xs"
        @click="emit('check')">核实生成结果</button>

      <div v-if="result && result.request_status === 'succeeded'" class="copilot-result">
        <h3 class="text-xs font-medium">结果（{{ result.status === 'ready' ? '已通过校验' : '未通过校验' }}）</h3>
        <p class="text-xs">{{ result.summary }}</p>
        <pre v-if="ready" class="copilot-code">{{ result.sql }}</pre>
        <ul v-if="checks.length" class="copilot-checks">
          <li v-for="check in checks" :key="check.code" :class="`copilot-check--${check.status}`">
            {{ check.code }}：{{ check.status === 'passed' ? '通过' : check.status === 'failed' ? '未通过' : '不适用' }}
            <span v-if="check.detail" class="text-muted">（{{ check.detail }}）</span>
          </li>
        </ul>
        <p v-for="note in result.assumptions ?? []" :key="`a-${note}`" class="text-xs text-muted">假设：{{ note }}</p>
        <p v-for="note in result.uncertainties ?? []" :key="`u-${note}`" class="text-xs text-muted">不确定：{{ note }}</p>
        <p v-for="note in result.warnings ?? []" :key="`w-${note}`" class="text-xs text-warning">提醒：{{ note }}</p>
        <p v-if="result.references?.length" class="text-xs text-muted">
          引用对象：{{ result.references.map(objectLabel).join('、') }}
        </p>
        <div v-if="ready" class="copilot-panel__actions">
          <button v-if="canInsert" type="button" class="liquid-button ui-control-target text-xs" @click="emit('insert')">
            替换为建议 SQL（{{ previewObjects.length ? '已校验' : '未校验对象' }}）
          </button>
          <button type="button" class="ghost-button ui-control-target text-xs" @click="copyResult">
            {{ copied ? '已复制' : '复制' }}
          </button>
        </div>
        <p v-if="readOnly" class="text-xs text-muted">当前脚本为只读分享，只能复制不能替换。</p>
      </div>
    </div>
  </section>
</template>

<style scoped>
.copilot-panel {
  display: flex;
  flex-direction: column;
  height: 100%;
  min-height: 0;
  border-left: 1px solid var(--db-border);
  background: var(--db-surface-solid);
}
.copilot-panel__header {
  display: flex;
  align-items: center;
  justify-content: space-between;
  padding: 8px 12px;
  border-bottom: 1px solid var(--db-border);
}
.copilot-panel__body {
  display: flex;
  flex: 1;
  flex-direction: column;
  gap: 8px;
  min-height: 0;
  overflow: auto;
  padding: 12px;
  font-size: 12px;
}
.copilot-panel__form,
.copilot-preview,
.copilot-result,
.copilot-panel__objects {
  display: flex;
  flex-direction: column;
  gap: 6px;
}
.copilot-panel__modes,
.copilot-panel__actions {
  display: flex;
  flex-wrap: wrap;
  gap: 6px;
}
.copilot-panel__modes button[aria-pressed='true'] {
  border-color: var(--db-accent);
  color: var(--db-accent);
}
.copilot-tag {
  padding: 2px 6px;
  border: 1px solid var(--db-border);
  border-radius: 3px;
  font-size: 11px;
}
.copilot-code {
  max-height: 220px;
  overflow: auto;
  margin: 0;
  padding: 8px;
  border: 1px solid var(--db-border);
  border-radius: 3px;
  background: var(--db-surface-inset);
  font-family: Consolas, SFMono-Regular, monospace;
  font-size: 12px;
  white-space: pre-wrap;
  word-break: break-word;
}
.copilot-checks {
  display: flex;
  flex-direction: column;
  gap: 2px;
  list-style: none;
  padding: 0;
}
.copilot-check--failed { color: var(--db-danger); }
.copilot-check--passed { color: var(--db-text-secondary); }
.copilot-check--not_applicable { color: var(--db-text-tertiary); }
@media (max-width: 1023px) {
  .copilot-panel { border-left: 0; width: 100%; }
}
</style>
