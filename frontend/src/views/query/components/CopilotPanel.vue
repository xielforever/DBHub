<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, onMounted, ref, shallowRef, watch } from 'vue'
import { Sparkles } from 'lucide-vue-next'
import { ElMessage } from 'element-plus'
import LoadingState from '../../../components/base/LoadingState.vue'
import type { CopilotMessage, CopilotObjectRef, CopilotResult } from '../../../api/copilot'
import { catalogApi, type CatalogObject } from '../../../api/catalog'
import { useUserStore } from '../../../stores/user'
import { useCopilotChat } from '../useCopilotChat'
import CopilotObjectPicker from './CopilotObjectPicker.vue'

const props = defineProps<{
  connectionId: number
  database: string
  dialect: string
  targetLabel: string
  currentSql: string
  selection: string
  lastError: string
  readOnly: boolean
  width: number
}>()
const emit = defineEmits<{
  (e: 'close'): void
  (e: 'insert', payload: { sql: string; source: 'full' | 'selection' }): void
}>()

const userStore = useUserStore()
const chat = useCopilotChat({
  token: () => userStore.token ?? '',
  workspaceId: () => userStore.workspaceId ?? 0,
})

const mode = ref<'auto' | 'generate' | 'explain' | 'fix'>('auto')
const input = ref('')
const attachments = ref<{ sql: string; source: 'full' | 'selection' }>({ sql: '', source: 'full' })
const errorText = ref('')
const objects = shallowRef<CopilotObjectRef[]>([])
const showContext = ref(false)
const versionPick = ref<Record<string, string>>({})
const listRef = ref<HTMLDivElement | null>(null)
const renamedId = ref('')
const renameValue = ref('')
const menuId = ref('')
const confirmDelete = ref<string>('')
const pickerOpen = ref(false)
const candidates = shallowRef<CatalogObject[]>([])
const candidatesLoading = ref(false)
const candidatesError = ref('')
let candidateRequest: AbortController | undefined

const effectiveMode = computed(() => {
  if (mode.value !== 'auto') return mode.value
  if (errorText.value.trim()) return 'fix'
  if (attachments.value.sql.trim()) return 'explain'
  return 'generate'
})
const canSend = computed(() => {
  if (chat.streaming.value) return false
  if (!chat.configured.value) return false
  if (effectiveMode.value === 'generate') return !!input.value.trim() && objects.value.length > 0
  return !!attachments.value.sql.trim()
})
function statusLabel(status: string): string {
  const labels: Record<string, string> = {
    streaming: '正在生成',
    complete: '已完成',
    failed: '失败',
    cancelled: '已停止',
    rejected: '未通过',
  }
  return labels[status] ?? status
}

const contextJson = computed(() => ({
  mode: effectiveMode.value,
  dialect: props.dialect,
  database: props.database,
  prompt: input.value.trim() || undefined,
  sql: effectiveMode.value === 'generate' ? undefined : attachments.value.sql,
  sql_source: effectiveMode.value === 'generate' ? undefined : attachments.value.source,
  error_message: effectiveMode.value === 'fix' ? errorText.value : undefined,
  objects: objects.value,
}))

// 版本分组键：助手消息挂在本轮用户消息下；没有父消息的旧数据各自独立成组，
// 避免把所有无父消息折叠成同一轮的多个版本。
function groupKey(message: CopilotMessage): string {
  return message.parent_message_id || message.id
}

const displayThread = computed(() => {
  const groups = new Map<string, CopilotMessage[]>()
  for (const message of chat.messages.value) {
    if (message.role !== 'assistant') continue
    const key = groupKey(message)
    const list = groups.get(key) ?? []
    list.push(message)
    groups.set(key, list)
  }
  const chosen = new Map<string, string>()
  for (const [key, list] of groups) {
    const picked = versionPick.value[key]
    chosen.set(key, picked && list.some(item => item.id === picked) ? picked : list[list.length - 1]?.id ?? '')
  }
  return chat.messages.value.filter(message => {
    if (message.role === 'user') return true
    return chosen.get(groupKey(message)) === message.id
  })
})
function siblingsOf(message: CopilotMessage) {
  const key = groupKey(message)
  return chat.messages.value.filter(item => item.role === 'assistant' && groupKey(item) === key)
}
function versionLabel(message: CopilotMessage) {
  const siblings = siblingsOf(message)
  const index = siblings.findIndex(item => item.id === message.id)
  return { index: index + 1, total: siblings.length, key: groupKey(message) }
}
function switchVersion(message: CopilotMessage, step: number) {
  const siblings = siblingsOf(message)
  const { index, key } = versionLabel(message)
  const next = siblings[(index - 1 + step + siblings.length) % siblings.length]
  if (!next) return
  versionPick.value = { ...versionPick.value, [key]: next.id }
}

function refreshAttachments() {
  const selected = props.selection.trim()
  attachments.value = selected
    ? { sql: selected, source: 'selection' }
    : { sql: props.currentSql, source: 'full' }
  errorText.value = props.lastError.trim()
}
watch(() => [props.selection, props.currentSql, props.lastError], refreshAttachments)

function useFullSql() {
  attachments.value = { sql: props.currentSql, source: 'full' }
}
function removeError() {
  errorText.value = ''
}

async function loadCandidates() {
  candidateRequest?.abort()
  const request = candidateRequest = new AbortController()
  candidatesLoading.value = true
  candidatesError.value = ''
  try {
    const data = await catalogApi.objects(props.connectionId, props.database, request.signal)
    if (request.signal.aborted) return
    candidates.value = data.items ?? []
  } catch (cause) {
    if (request.signal.aborted) return
    candidatesError.value = cause instanceof Error ? cause.message : '对象读取失败'
  } finally {
    if (!request.signal.aborted) candidatesLoading.value = false
  }
}
function toggleObject(ref: CopilotObjectRef) {
  const key = `${ref.database}|${ref.schema}|${ref.table}`
  const exists = objects.value.some(item => `${item.database}|${item.schema}|${item.table}` === key)
  objects.value = exists
    ? objects.value.filter(item => `${item.database}|${item.schema}|${item.table}` !== key)
    : [...objects.value, ref].slice(0, 8)
}
function openPicker() {
  pickerOpen.value = true
  void loadCandidates()
}
function objectLabel(ref: CopilotObjectRef) {
  return ref.schema ? `${ref.schema}.${ref.table}` : ref.table
}

function payloadBase() {
  return {
    connection_id: props.connectionId,
    database: props.database,
    mode: effectiveMode.value as 'generate' | 'explain' | 'fix',
    provider: chat.provider.value || undefined,
    prompt: input.value.trim() || undefined,
    sql: effectiveMode.value === 'generate' ? undefined : attachments.value.sql,
    sql_source: effectiveMode.value === 'generate' ? undefined : attachments.value.source,
    error_message: effectiveMode.value === 'fix' ? errorText.value : undefined,
    objects: objects.value,
  }
}

async function send() {
  if (!canSend.value) return
  const payload = payloadBase()
  input.value = ''
  await chat.send(payload)
  scrollBottom()
}
async function regenerate(message: CopilotMessage) {
  await chat.regenerate(message, payloadBase())
  scrollBottom()
}
function stop() {
  chat.stop()
}
function insertResult(result: CopilotResult) {
  if (!result.sql || props.readOnly) return
  emit('insert', { sql: result.sql, source: attachments.value.source })
}
async function copyResult(result: CopilotResult) {
  if (!result.sql) return
  try {
    await navigator.clipboard.writeText(result.sql)
    ElMessage.success('已复制')
  } catch {
    ElMessage.error('复制失败')
  }
}
function scrollBottom() {
  void nextTick(() => {
    if (listRef.value) listRef.value.scrollTop = listRef.value.scrollHeight
  })
}

function startRename(conversationId: string, title: string) {
  menuId.value = ''
  renamedId.value = conversationId
  renameValue.value = title
}
async function commitRename() {
  if (!renamedId.value) return
  const title = renameValue.value.trim()
  const id = renamedId.value
  renamedId.value = ''
  if (title) await chat.renameConversation(id, title)
}

async function toggleArchive(conversationId: string) {
  menuId.value = ''
  await chat.setArchived(conversationId, !chat.archivedOnly.value)
}
async function removeConversation() {
  if (!confirmDelete.value) return
  const id = confirmDelete.value
  confirmDelete.value = ''
  await chat.deleteConversation(id)
}
async function switchArchivedFilter(value: boolean) {
  chat.archivedOnly.value = value
  await chat.loadConversations()
}

onMounted(async () => {
  refreshAttachments()
  await chat.loadStatus()
  await chat.loadConversations()
  scrollBottom()
})
onBeforeUnmount(() => {
  candidateRequest?.abort()
  chat.dispose()
})
</script>

<template>
  <aside class="copilot-panel" :style="{ width: `${props.width}px` }" aria-label="SQL 助手">
    <header class="copilot-panel__head">
      <h2 class="flex items-center gap-2 text-sm font-medium"><Sparkles :size="15" class="text-accent" aria-hidden="true" /> SQL 助手</h2>
      <span class="copilot-chip">{{ props.targetLabel || '未选择目标' }}</span>
      <span style="flex: 1" />
      <button type="button" class="ghost-button ui-control-target text-xs" @click="chat.newConversation()">＋ 新对话</button>
      <button type="button" class="ghost-button ui-icon-button" aria-label="收起 SQL 助手" @click="emit('close')">✕</button>
    </header>

    <div class="copilot-panel__body">
      <nav class="copilot-convs" aria-label="会话列表">
        <div class="copilot-convs__top">
          <input v-model="chat.keyword.value" class="glass-input !py-1 text-xs" placeholder="搜索会话" @keyup.enter="chat.loadConversations()" />
          <div class="flex gap-1 text-xs">
            <button type="button" class="ghost-button ui-control-target !px-2 !py-0.5" :aria-pressed="!chat.archivedOnly.value"
              @click="switchArchivedFilter(false)">全部</button>
            <button type="button" class="ghost-button ui-control-target !px-2 !py-0.5" :aria-pressed="chat.archivedOnly.value"
              @click="switchArchivedFilter(true)">归档</button>
          </div>
        </div>
        <LoadingState v-if="chat.listLoading.value" variant="inline" label="加载会话…" />
        <p v-else-if="chat.listError.value" class="p-2 text-xs text-danger">{{ chat.listError.value }}</p>
        <p v-else-if="!chat.conversations.value.length" class="p-2 text-xs text-muted">暂无会话</p>
        <ul v-else class="copilot-convs__list">
          <li v-for="conversation in chat.conversations.value" :key="conversation.id" class="copilot-conv"
            :class="{ 'copilot-conv--active': conversation.id === chat.currentId.value }">
            <input v-if="renamedId === conversation.id" v-model="renameValue" class="glass-input !py-0.5 text-xs"
              @keyup.enter="commitRename" @keyup.esc="renamedId = ''" @blur="commitRename" />
            <template v-else>
              <button type="button" class="copilot-conv__main" @click="chat.openConversation(conversation.id)">
                <span class="truncate">{{ conversation.title }}</span>
                <small>{{ conversation.message_count }} 条</small>
              </button>
              <button type="button" class="copilot-conv__more ui-control-target" aria-label="会话操作"
                @click.stop="menuId = menuId === conversation.id ? '' : conversation.id">⋯</button>
              <div v-if="menuId === conversation.id" class="copilot-menu" role="menu">
                <button type="button" role="menuitem" @click="startRename(conversation.id, conversation.title)">重命名</button>
                <button type="button" role="menuitem" @click="toggleArchive(conversation.id)">{{ chat.archivedOnly.value ? '取消归档' : '归档' }}</button>
                <button type="button" role="menuitem" class="text-danger" @click="menuId = ''; confirmDelete = conversation.id">删除</button>
              </div>
            </template>
          </li>
        </ul>
      </nav>

      <section class="copilot-thread-wrap">
        <div ref="listRef" class="copilot-thread">
          <LoadingState v-if="chat.messagesLoading.value" variant="detail" label="加载消息…" />
          <p v-if="chat.error.value" class="text-xs text-danger" role="alert">{{ chat.error.value }}</p>
          <div v-for="message in displayThread" :key="message.id" class="copilot-msg" :class="`copilot-msg--${message.role}`">
            <template v-if="message.role === 'user'">
              <div class="copilot-bubble">
                <div class="flex flex-wrap gap-1 mb-1">
                  <span v-if="(message.content as any).mode !== 'generate'" class="copilot-chip">
                    SQL · {{ (message.content as any).source === 'selection' ? '选中内容' : '全文' }}
                  </span>
                  <span v-if="(message.content as any).error" class="copilot-chip">最近错误</span>
                  <span v-for="ref in objects" :key="`${ref.schema}.${ref.table}`" class="copilot-chip">{{ objectLabel(ref) }}</span>
                </div>
                {{ (message.content as any).text }}
              </div>
            </template>
            <template v-else>
              <div class="copilot-bubble copilot-bubble--assistant">
                <div class="text-xs text-muted mb-1">
                  {{ message.model || '模型' }} · {{ statusLabel(message.status) }}
                </div>
                <template v-if="message.id === chat.activeAssistantId.value && chat.streaming.value">
                  <p class="text-xs text-muted">{{ chat.streamingText.value.slice(-400) || '等待首个分块…' }}</p>
                  <button type="button" class="ghost-button ui-control-target text-xs" @click="stop">停止生成</button>
                </template>
                <template v-else>
                  <template v-for="result in [chat.applyResult(message)]" :key="`r-${message.id}`">
                    <template v-if="result">
                      <p class="text-xs">{{ result.summary }}</p>
                      <pre v-if="result.sql" class="copilot-code">{{ result.sql }}</pre>
                      <div class="flex flex-wrap gap-1 mt-1">
                        <button v-if="result.status === 'ready' && result.sql && !props.readOnly" type="button"
                          class="liquid-button !py-1 !px-2 text-xs ui-control-target" @click="insertResult(result)">替换编辑器</button>
                        <button v-if="result.sql" type="button" class="ghost-button !py-1 !px-2 text-xs ui-control-target"
                          @click="copyResult(result)">复制</button>
                        <button type="button" class="ghost-button !py-1 !px-2 text-xs ui-control-target" @click="regenerate(message)">重新生成</button>
                        <span v-if="versionLabel(message).total > 1" class="text-xs text-subtle">
                          <button type="button" class="ghost-button !px-1 ui-control-target" @click="switchVersion(message, -1)">‹</button>
                          {{ versionLabel(message).index }} / {{ versionLabel(message).total }}
                          <button type="button" class="ghost-button !px-1 ui-control-target" @click="switchVersion(message, 1)">›</button>
                        </span>
                      </div>
                      <div v-if="result.validation?.checks?.length" class="flex flex-wrap gap-1 mt-1">
                        <span v-for="check in result.validation.checks" :key="check.code" class="copilot-chip"
                          :class="{ 'text-success': check.status === 'passed', 'text-danger': check.status === 'failed' }">
                          {{ check.status === 'passed' ? '✓' : check.status === 'failed' ? '✗' : '－' }} {{ check.code }}
                        </span>
                      </div>
                      <p v-for="note in result.uncertainties ?? []" :key="`u-${note}`" class="text-xs text-muted">不确定：{{ note }}</p>
                      <p v-for="note in result.warnings ?? []" :key="`w-${note}`" class="text-xs text-warning">提醒：{{ note }}</p>
                    </template>
                    <p v-else class="text-xs text-muted">{{ message.status === 'cancelled' ? '已停止生成' : '生成未完成' }}</p>
                  </template>
                </template>
              </div>
            </template>
          </div>
          <p v-if="!chat.messages.value.length && !chat.messagesLoading.value" class="text-xs text-muted p-2">
            发送一条消息开始对话。上下文会自动附上当前编辑器内容。
          </p>
        </div>

        <div class="copilot-composer">
          <div class="flex flex-wrap gap-1 mb-1">
            <span class="copilot-chip">SQL · {{ attachments.source === 'selection' ? '选中内容' : '全文' }} <button type="button" class="text-subtle" aria-label="切换为全文" @click="useFullSql">全文</button></span>
            <span class="copilot-chip">{{ props.targetLabel }}</span>
            <span v-if="errorText" class="copilot-chip">最近错误 <button type="button" class="text-subtle" aria-label="移除错误" @click="removeError">✕</button></span>
            <span v-for="ref in objects" :key="`${ref.schema}.${ref.table}`" class="copilot-chip">{{ objectLabel(ref) }}
              <button type="button" class="text-subtle" aria-label="移除对象" @click="toggleObject(ref)">✕</button></span>
            <button type="button" class="ghost-button !py-0.5 !px-2 text-xs ui-control-target" @click="openPicker">＋ 上下文</button>
            <button type="button" class="ghost-button !py-0.5 !px-2 text-xs ui-control-target" @click="showContext = !showContext">查看本次上下文</button>
          </div>
          <div v-if="showContext" class="copilot-context">
            <p class="text-xs text-muted">
              模型：{{ chat.provider.value || '默认' }} ｜ 提示词版本：{{ chat.promptVersion.value || '-' }}
              ｜ 历史：{{ chat.lastMeta.value?.history_turns ?? 0 }} 轮{{ chat.lastMeta.value?.history_truncated ? '（已裁剪）' : '' }}
              ｜ 上下文：{{ chat.lastMeta.value?.context_bytes ?? 0 }} 字节
            </p>
            <details open>
              <summary class="text-xs cursor-pointer">系统提示词</summary>
              <pre class="copilot-code">{{ chat.systemPrompt.value || '（未加载）' }}</pre>
            </details>
            <details>
              <summary class="text-xs cursor-pointer">本轮上下文</summary>
              <pre class="copilot-code">{{ JSON.stringify(contextJson, null, 2) }}</pre>
            </details>
          </div>
          <textarea v-model="input" class="glass-input !py-2 text-xs" rows="2" placeholder="描述你要的查询，或继续追问…"
            @keydown.enter.exact.prevent="send" />
          <div class="flex items-center gap-1 mt-1">
            <select v-model="mode" class="glass-input !py-0.5 text-xs" aria-label="任务类型">
              <option value="auto">自动</option><option value="generate">生成</option><option value="explain">解释</option><option value="fix">纠错</option>
            </select>
            <span class="text-xs text-subtle">当前：{{ effectiveMode }}</span>
            <span style="flex: 1" />
            <button v-if="chat.streaming.value" type="button" class="ghost-button ui-control-target text-xs" @click="stop">停止</button>
            <button type="button" class="liquid-button ui-control-target text-xs" :disabled="!canSend" @click="send">发送</button>
          </div>
        </div>
      </section>
    </div>

    <CopilotObjectPicker :open="pickerOpen" :candidates="candidates" :selected="objects" :database="props.database"
      :loading="candidatesLoading" :error="candidatesError" :limit="8" @toggle="toggleObject" @retry="loadCandidates"
      @confirm="pickerOpen = false" @close="pickerOpen = false" />

    <div v-if="confirmDelete" class="copilot-dialog" role="dialog" aria-modal="true" aria-label="删除会话确认">
      <div class="copilot-dialog__panel">
        <h3 class="text-sm font-medium">删除该会话？</h3>
        <p class="text-xs text-muted">会话与消息将从列表移除，界面不可恢复。</p>
        <div class="flex justify-end gap-2 mt-2">
          <button type="button" class="ghost-button ui-control-target text-xs" @click="confirmDelete = ''">取消</button>
          <button type="button" class="liquid-button ui-control-target text-xs" @click="removeConversation">删除</button>
        </div>
      </div>
    </div>
  </aside>
</template>

<style scoped>
.copilot-panel { position: absolute; top: 0; right: 0; bottom: 0; z-index: 25; display: flex; flex-direction: column; background: var(--db-surface-solid); border-left: 1px solid var(--db-border); box-shadow: -8px 0 24px rgb(35 36 34 / 10%); }
.copilot-panel__head { display: flex; align-items: center; gap: 6px; padding: 8px 12px; border-bottom: 1px solid var(--db-border); }
.copilot-panel__body { flex: 1; min-height: 0; display: flex; }
.copilot-convs { width: 200px; border-right: 1px solid var(--db-border); display: flex; flex-direction: column; min-height: 0; }
.copilot-convs__top { padding: 6px; display: flex; flex-direction: column; gap: 4px; border-bottom: 1px solid var(--db-border); }
.copilot-convs__list { flex: 1; overflow: auto; list-style: none; margin: 0; padding: 0; }
.copilot-conv { position: relative; display: flex; align-items: center; border-bottom: 1px solid var(--db-border); }
.copilot-conv--active { background: var(--db-selected); }
.copilot-conv__main { flex: 1; min-width: 0; text-align: left; padding: 6px 8px; background: transparent; border: 0; color: var(--db-text-primary); font-size: 12px; display: flex; flex-direction: column; gap: 2px; }
.copilot-conv__main small { color: var(--db-text-tertiary); font-size: 10px; }
.copilot-conv__more { padding: 0 6px; color: var(--db-text-tertiary); }
.copilot-menu { position: absolute; right: 6px; top: 26px; z-index: 5; background: var(--db-surface-overlay); border: 1px solid var(--db-border); border-radius: 3px; box-shadow: 0 8px 24px rgb(35 36 34 / 12%); display: flex; flex-direction: column; min-width: 96px; }
.copilot-menu button { text-align: left; padding: 6px 10px; font-size: 12px; background: transparent; border: 0; color: var(--db-text-secondary); }
.copilot-thread-wrap { flex: 1; min-width: 0; display: flex; flex-direction: column; }
.copilot-thread { flex: 1; overflow: auto; padding: 12px; display: flex; flex-direction: column; gap: 10px; }
.copilot-msg { display: flex; }
.copilot-msg--user { justify-content: flex-end; }
.copilot-bubble { max-width: 92%; border: 1px solid var(--db-border); border-radius: 6px; padding: 8px 10px; background: var(--db-surface-overlay); font-size: 12px; line-height: 1.6; }
.copilot-msg--user .copilot-bubble { background: var(--db-selected); border-color: transparent; }
.copilot-code { margin: 6px 0; padding: 8px; border: 1px solid var(--db-border); border-radius: 3px; background: var(--db-surface-inset); font-family: Consolas, monospace; font-size: 11px; white-space: pre-wrap; word-break: break-word; max-height: 220px; overflow: auto; }
.copilot-chip { border: 1px solid var(--db-border); border-radius: 3px; padding: 1px 6px; font-size: 11px; color: var(--db-text-secondary); }
.copilot-composer { border-top: 1px solid var(--db-border); padding: 8px 10px; }
.copilot-dialog { position: fixed; inset: 0; z-index: 60; background: rgb(35 36 34 / 28%); display: grid; place-items: center; }
.copilot-dialog__panel { width: min(320px, 92vw); padding: 14px; border-radius: 6px; background: var(--db-surface-overlay); border: 1px solid var(--db-border); box-shadow: 0 8px 24px rgb(35 36 34 / 16%); display: flex; flex-direction: column; gap: 8px; }
@media (max-width: 1023px) {
  .copilot-panel { position: fixed; top: 0; left: 0; right: 0; bottom: 0; width: auto !important; }
  .copilot-convs { width: 148px; }
}
</style>
