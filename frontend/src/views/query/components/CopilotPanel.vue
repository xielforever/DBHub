<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, onMounted, ref, shallowRef, watch } from 'vue'
import { useRouter } from 'vue-router'
import { Sparkles } from 'lucide-vue-next'
import { ElMessage } from 'element-plus'
import LoadingState from '../../../components/base/LoadingState.vue'
import {
  copilotApi,
  type CopilotFeedbackAction,
  type CopilotIndexSuggestion,
  type CopilotMessage,
  type CopilotObjectRef,
  type CopilotResult,
} from '../../../api/copilot'
import { useUserStore } from '../../../stores/user'
import { useCopilotChat } from '../useCopilotChat'
import CopilotMentionPopover from './CopilotMentionPopover.vue'
import SqlDiffOverlay from './SqlDiffOverlay.vue'

const props = defineProps<{
  connectionId: number
  database: string
  dialect: string
  currentSql: string
  selection: string
  lastError: string
  explainPlan?: string
  readOnly: boolean
  width: number
}>()
const emit = defineEmits<{
  (e: 'close'): void
  (e: 'insert', payload: { sql: string; source: 'full' | 'selection' }): void
  (e: 'open-new-tab', sql: string): void
}>()

const router = useRouter()
const userStore = useUserStore()
const chat = useCopilotChat({
  token: () => userStore.token ?? '',
  workspaceId: () => userStore.workspaceId ?? 0,
})

const input = ref('')
const textareaRef = ref<HTMLTextAreaElement | null>(null)
const mentionRef = ref<InstanceType<typeof CopilotMentionPopover> | null>(null)
const commandHint = ref('')
const pendingExplainPlan = ref('')
const versionPick = ref<Record<string, string>>({})
const listRef = ref<HTMLDivElement | null>(null)
const renamedId = ref('')
const renameValue = ref('')
const menuId = ref('')
const confirmDelete = ref<string>('')
const detailsFor = ref('')
const commandPattern = /^\/(fix|explain|optimize|generate|create)\s+/i

const mentionOpen = ref(false)
const mentionQuery = ref('')
const mentionRange = ref<{ start: number; end: number }>({ start: 0, end: 0 })
const mentionedObjects = shallowRef<CopilotObjectRef[]>([])

const diffTarget = ref<{
  messageId: string
  sql: string
  source: 'full' | 'selection'
} | null>(null)
const feedbackState = ref<Record<string, 'thumbs_up' | 'thumbs_down'>>({})

const activeExplainPlan = computed(() => pendingExplainPlan.value.trim() || props.explainPlan?.trim() || '')

const canSend = computed(() => {
  if (chat.streaming.value || !chat.configured.value) return false
  return Boolean(input.value.trim() || props.currentSql.trim() || props.selection.trim() || activeExplainPlan.value)
})

const intentLabels: Record<string, string> = {
  chat: '通用问答',
  create_sql: '编写 SQL',
  explain_sql: '解释 SQL',
  fix_sql: '纠正错误',
  optimize_sql: '优化查询',
  read_result: '解读结果',
  read_schema: '查看结构',
  clarify: '需要澄清',
}

const receipt = computed(() => {
  if (!chat.resolvedIntent.value && chat.steps.value.length === 0) return ''
  const intent = intentLabels[chat.resolvedIntent.value] ?? chat.resolvedIntent.value
  const sources = chat.contextSources.value.length
    ? chat.contextSources.value.join('、')
    : '未读取上下文'
  return `意图：${intent || '自动'} · 已读取：${sources}`
})

function mentionLabel(ref: CopilotObjectRef): string {
  return ref.schema ? `${ref.schema}.${ref.table}` : ref.table
}

const activeMentionedObjects = computed(() =>
  mentionedObjects.value.filter(item => input.value.includes(`@${mentionLabel(item)}`)),
)

function updateCommand() {
  const match = input.value.match(commandPattern)
  const command = match?.[1]?.toLowerCase() ?? ''
  if (command) {
    commandHint.value = command
    input.value = input.value.replace(commandPattern, '')
  }
}

watch(input, updateCommand)

function syncMentionTrigger() {
  const el = textareaRef.value
  if (!el) {
    mentionOpen.value = false
    return
  }
  const cursor = el.selectionStart ?? input.value.length
  const prefix = input.value.slice(0, cursor)
  const match = prefix.match(/(?:^|\s)@([^\s@]*)$/)
  if (!match) {
    mentionOpen.value = false
    return
  }
  const token = match[1] ?? ''
  const start = cursor - token.length - 1
  mentionQuery.value = token
  mentionRange.value = { start, end: cursor }
  mentionOpen.value = true
}

function insertMention(ref: CopilotObjectRef) {
  const label = mentionLabel(ref)
  const { start, end } = mentionRange.value
  const before = input.value.slice(0, start)
  const after = input.value.slice(end)
  const insertion = `@${label} `
  input.value = `${before}${insertion}${after}`
  mentionOpen.value = false

  const key = `${ref.database}|${ref.schema}|${ref.table}`
  const exists = mentionedObjects.value.some(item => `${item.database}|${item.schema}|${item.table}` === key)
  if (!exists) {
    mentionedObjects.value = [...activeMentionedObjects.value, ref].slice(0, 8)
  }

  void nextTick(() => {
    const el = textareaRef.value
    if (!el) return
    const nextPos = before.length + insertion.length
    el.focus()
    el.setSelectionRange(nextPos, nextPos)
  })
}

function onComposerKeydown(event: KeyboardEvent) {
  if (mentionOpen.value) {
    if (event.key === 'ArrowDown') {
      event.preventDefault()
      mentionRef.value?.move(1)
      return
    }
    if (event.key === 'ArrowUp') {
      event.preventDefault()
      mentionRef.value?.move(-1)
      return
    }
    if (event.key === 'Escape') {
      event.preventDefault()
      mentionOpen.value = false
      return
    }
    if (event.key === 'Enter' && !event.shiftKey) {
      if (mentionRef.value?.confirmActive()) {
        event.preventDefault()
        return
      }
    }
  }
  if (event.key === 'Enter' && !event.shiftKey && !event.ctrlKey && !event.metaKey && !event.altKey) {
    event.preventDefault()
    void send()
  }
}

const displayThread = computed(() => {
  const groupKey = (message: CopilotMessage) => message.parent_message_id || message.id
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
  const key = message.parent_message_id || message.id
  return chat.messages.value.filter(item => item.role === 'assistant' && (item.parent_message_id || item.id) === key)
}

function versionLabel(message: CopilotMessage) {
  const siblings = siblingsOf(message)
  return {
    index: siblings.findIndex(item => item.id === message.id) + 1,
    total: siblings.length,
    key: message.parent_message_id || message.id,
  }
}

function switchVersion(message: CopilotMessage, step: number) {
  const siblings = siblingsOf(message)
  const { index, key } = versionLabel(message)
  const next = siblings[(index - 1 + step + siblings.length) % siblings.length]
  if (!next) return
  versionPick.value = { ...versionPick.value, [key]: next.id }
}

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

function findingSeverityLabel(severity: string): string {
  const labels: Record<string, string> = {
    high: '高',
    medium: '中',
    low: '低',
  }
  return labels[severity.toLowerCase()] ?? (severity || '中')
}

function findingSeverityClass(severity: string): string {
  const level = severity.toLowerCase()
  if (level === 'high') return 'copilot-finding--high'
  if (level === 'low') return 'copilot-finding--low'
  return 'copilot-finding--medium'
}

function payloadBase() {
  const command = commandHint.value
  const text = input.value.trim()
  const objects = activeMentionedObjects.value
  return {
    connection_id: props.connectionId,
    database: props.database,
    provider: chat.provider.value || undefined,
    prompt: text || undefined,
    sql: props.currentSql || undefined,
    sql_source: props.selection.trim() ? ('selection' as const) : ('full' as const),
    selection: props.selection.trim() || undefined,
    error_message: props.lastError.trim() || undefined,
    explain_plan: activeExplainPlan.value || undefined,
    explicit_intent: command as '' | 'generate' | 'explain' | 'fix' | 'optimize' | 'create',
    objects: objects.length ? objects : undefined,
  }
}

async function send() {
  if (!canSend.value) return
  const payload = payloadBase()
  input.value = ''
  commandHint.value = ''
  pendingExplainPlan.value = ''
  mentionOpen.value = false
  mentionedObjects.value = []
  await chat.send(payload)
  scrollBottom()
}

/**
 * 供 EXPLAIN 执行计划视图一键发起性能诊断（optimize 模式）。
 * 仅触发诊断与建议输出，绝不在工作台自动执行任何 DDL。
 */
async function startOptimize(planText?: string) {
  if (chat.streaming.value || !chat.configured.value) return
  const plan = (planText ?? props.explainPlan ?? '').trim()
  pendingExplainPlan.value = plan
  commandHint.value = 'optimize'
  if (!input.value.trim()) {
    input.value = '请诊断当前 SQL 与执行计划的性能瓶颈，并给出查询改写或索引建议'
  }
  await send()
}

async function regenerate(message: CopilotMessage) {
  await chat.regenerate(message, payloadBase())
  scrollBottom()
}

function stop() {
  chat.stop()
}

function openDiff(message: CopilotMessage, result: CopilotResult) {
  if (!result.sql) return
  diffTarget.value = {
    messageId: message.id,
    sql: result.sql,
    source: props.selection.trim() ? 'selection' : 'full',
  }
}

async function recordFeedback(messageId: string, action: CopilotFeedbackAction, silent = true) {
  if (!messageId || messageId.startsWith('local-')) return
  try {
    await copilotApi.feedback(messageId, { action })
    if (action === 'thumbs_up' || action === 'thumbs_down') {
      feedbackState.value = { ...feedbackState.value, [messageId]: action }
      if (!silent) ElMessage.success('已记录反馈')
    }
  } catch {
    if (!silent) ElMessage.error('反馈提交失败')
  }
}

function applyDiffTarget() {
  const target = diffTarget.value
  if (!target || props.readOnly) return
  emit('insert', { sql: target.sql, source: target.source })
  void recordFeedback(target.messageId, 'applied_diff', true)
  diffTarget.value = null
}

function openDiffInNewTab(sql: string) {
  emit('open-new-tab', sql)
  diffTarget.value = null
}

async function copyResult(message: CopilotMessage, result: CopilotResult) {
  if (!result.sql) return
  try {
    await navigator.clipboard.writeText(result.sql)
    ElMessage.success('已复制')
    void recordFeedback(message.id, 'copied', true)
  } catch {
    ElMessage.error('复制失败')
  }
}

async function copyIndexDdl(suggestion: CopilotIndexSuggestion) {
  if (!suggestion.ddl) return
  try {
    await navigator.clipboard.writeText(suggestion.ddl)
    ElMessage.success('已复制 DDL')
  } catch {
    ElMessage.error('复制失败')
  }
}

/**
 * 索引 DDL 严禁在查询工作台直接执行；点击后携带上下文参数跳转变更工单页。
 */
function createIndexTicket(suggestion: CopilotIndexSuggestion) {
  const table = suggestion.table.trim()
  const cols = (suggestion.columns ?? []).filter(Boolean).join(', ')
  const title = table
    ? `为 ${table}${cols ? ` (${cols})` : ''} 新增索引`
    : 'AI 执行计划诊断索引变更'
  const query: Record<string, string> = {
    table,
    db: props.database,
    database: props.database,
    title,
    sql: suggestion.ddl,
    type: 'index',
    risk: 'low',
    reason: suggestion.reason,
  }
  if (props.connectionId) {
    query.connection_id = String(props.connectionId)
  }
  void router.push({ path: '/tickets', query })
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
  await chat.loadStatus()
  await chat.loadConversations()
  scrollBottom()
})
onBeforeUnmount(() => chat.dispose())

defineExpose({ startOptimize })
</script>

<template>
  <aside class="copilot-panel" :style="{ width: `${props.width}px` }" aria-label="SQL 助手">
    <header class="copilot-panel__head">
      <h2 class="flex items-center gap-2 text-sm font-medium"><Sparkles :size="15" class="text-accent" aria-hidden="true" /> SQL 助手</h2>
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
              <div class="copilot-bubble">{{ (message.content as any).text }}</div>
            </template>
            <template v-else>
              <div class="copilot-bubble copilot-bubble--assistant">
                <div v-if="message.id === chat.activeAssistantId.value || message.id === chat.lastMeta.value?.message_id" class="copilot-receipt">
                  <details>
                    <summary>{{ receipt || '正在识别意图…' }}</summary>
                    <p class="text-xs text-muted mt-1">模型：{{ message.model || chat.lastModel.value || '默认' }} ｜ 提示词版本：{{ chat.promptVersion.value || '-' }}</p>
                    <ul v-if="chat.steps.value.length" class="text-xs text-muted mt-1">
                      <li v-for="(step, index) in chat.steps.value" :key="`${step.stage}-${index}`">{{ step.stage }}：{{ step.label }}</li>
                    </ul>
                  </details>
                </div>
                <div class="flex items-center gap-2 text-xs text-muted mb-1">
                  <span class="spark">✦</span>
                  <span>{{ message.model || (message.id === chat.activeAssistantId.value ? chat.lastModel.value : '') || '模型' }} · {{ statusLabel(message.status) }}</span>
                </div>
                <template v-if="message.id === chat.activeAssistantId.value && chat.streaming.value">
                  <p class="text-xs text-muted">{{ chat.streamingText.value.slice(-400) || '等待首个分块…' }}</p>
                  <button type="button" class="ghost-button ui-control-target text-xs" @click="stop">停止生成</button>
                </template>
                <template v-else>
                  <template v-for="result in [chat.applyResult(message)]" :key="`r-${message.id}`">
                    <template v-if="result">
                      <p class="text-xs">{{ result.summary }}</p>

                      <div v-if="result.findings?.length" class="copilot-findings" aria-label="性能瓶颈诊断">
                        <p class="copilot-section-title">性能瓶颈诊断（{{ result.findings.length }}）</p>
                        <article
                          v-for="(finding, idx) in result.findings"
                          :key="`f-${idx}-${finding.title}`"
                          class="copilot-finding"
                          :class="findingSeverityClass(finding.severity)"
                        >
                          <div class="copilot-finding__head">
                            <span class="copilot-finding__badge">{{ findingSeverityLabel(finding.severity) }}</span>
                            <strong class="text-xs">{{ finding.title }}</strong>
                            <span v-if="finding.location" class="copilot-chip font-mono">{{ finding.location }}</span>
                          </div>
                          <p class="text-xs text-muted">{{ finding.detail }}</p>
                        </article>
                      </div>

                      <pre v-if="result.sql" class="copilot-code">{{ result.sql }}</pre>

                      <div v-if="result.index_suggestions?.length" class="copilot-indexes" aria-label="索引建议">
                        <p class="copilot-section-title">索引建议（需走变更工单，工作台不直接执行 DDL）</p>
                        <article
                          v-for="(suggestion, idx) in result.index_suggestions"
                          :key="`idx-${idx}-${suggestion.table}`"
                          class="copilot-index-card"
                        >
                          <div class="copilot-index-card__head">
                            <span class="copilot-chip font-mono">{{ suggestion.table }}</span>
                            <span v-if="suggestion.columns?.length" class="copilot-chip font-mono">
                              列：{{ suggestion.columns.join(', ') }}
                            </span>
                          </div>
                          <p class="text-xs">{{ suggestion.reason }}</p>
                          <p v-if="suggestion.impact" class="text-xs text-muted">影响说明：{{ suggestion.impact }}</p>
                          <pre class="copilot-code">{{ suggestion.ddl }}</pre>
                          <div class="flex flex-wrap items-center gap-1">
                            <button
                              type="button"
                              class="ghost-button !py-1 !px-2 text-xs ui-control-target"
                              @click="copyIndexDdl(suggestion)"
                            >
                              复制 DDL
                            </button>
                            <button
                              type="button"
                              class="liquid-button !py-1 !px-2 text-xs ui-control-target"
                              @click="createIndexTicket(suggestion)"
                            >
                              提交变更工单
                            </button>
                          </div>
                        </article>
                      </div>

                      <div class="flex flex-wrap items-center gap-1 mt-1">
                        <button v-if="result.status === 'ready' && result.sql" type="button"
                          class="liquid-button !py-1 !px-2 text-xs ui-control-target" @click="openDiff(message, result)">对比并应用</button>
                        <button v-if="result.sql" type="button" class="ghost-button !py-1 !px-2 text-xs ui-control-target"
                          @click="copyResult(message, result)">复制</button>
                        <button type="button" class="ghost-button !py-1 !px-2 text-xs ui-control-target" @click="regenerate(message)">重新生成</button>
                        <button type="button" class="ghost-button !py-1 !px-1.5 text-xs ui-control-target"
                          aria-label="有帮助" :aria-pressed="feedbackState[message.id] === 'thumbs_up'"
                          @click="recordFeedback(message.id, 'thumbs_up', false)">👍</button>
                        <button type="button" class="ghost-button !py-1 !px-1.5 text-xs ui-control-target"
                          aria-label="需改进" :aria-pressed="feedbackState[message.id] === 'thumbs_down'"
                          @click="recordFeedback(message.id, 'thumbs_down', false)">👎</button>
                        <span v-if="versionLabel(message).total > 1" class="text-xs text-subtle">
                          <button type="button" class="ghost-button !px-1 ui-control-target" @click="switchVersion(message, -1)">‹</button>
                          {{ versionLabel(message).index }} / {{ versionLabel(message).total }}
                          <button type="button" class="ghost-button !px-1 ui-control-target" @click="switchVersion(message, 1)">›</button>
                        </span>
                        <span style="flex: 1" />
                        <button type="button" class="ghost-button !px-1 text-xs ui-control-target"
                          :aria-expanded="detailsFor === message.id" @click="detailsFor = detailsFor === message.id ? '' : message.id">读取详情</button>
                      </div>
                      <div v-if="detailsFor === message.id" class="copilot-context">
                        <pre class="copilot-code">{{ JSON.stringify({
                          intent: chat.resolvedIntent.value,
                          sources: chat.contextSources.value,
                          bytes: chat.contextSourcesBytes.value,
                          reasons: chat.reattachedReasons.value,
                          prompt_version: chat.promptVersion.value,
                          system_prompt: chat.systemPrompt.value,
                        }, null, 2) }}</pre>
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
            直接提问，输入 @ 可快速引用数据表。助手会根据你的意图自行读取编辑器、执行计划或结果。
          </p>
        </div>

        <div class="copilot-composer">
          <CopilotMentionPopover
            ref="mentionRef"
            :open="mentionOpen"
            :connection-id="props.connectionId"
            :database="props.database"
            :query="mentionQuery"
            :selected-count="activeMentionedObjects.length"
            :limit="8"
            @select="insertMention"
            @close="mentionOpen = false"
          />
          <textarea
            ref="textareaRef"
            v-model="input"
            class="glass-input !py-2 text-xs"
            rows="2"
            placeholder="直接提问，输入 @ 引用表，或 /fix /explain /optimize 切换指令…"
            @input="syncMentionTrigger"
            @click="syncMentionTrigger"
            @keyup="syncMentionTrigger"
            @keydown="onComposerKeydown"
          />
          <div class="flex items-center gap-2 mt-1">
            <select v-model="chat.provider.value" class="glass-input !py-0.5 text-xs" aria-label="模型供应方">
              <option v-for="item in chat.providers.value" :key="item.id" :value="item.id">{{ item.label }} · {{ item.model }}</option>
            </select>
            <span v-if="commandHint" class="copilot-chip">
              /{{ commandHint }}
              <button type="button" class="text-subtle" aria-label="清除指令" @click="commandHint = ''">✕</button>
            </span>
            <span style="flex: 1" />
            <button v-if="chat.streaming.value" type="button" class="ghost-button ui-control-target text-xs" @click="stop">停止</button>
            <button v-else type="button" class="liquid-button ui-control-target text-xs" :disabled="!canSend" @click="send">发送</button>
          </div>
        </div>
      </section>
    </div>

    <SqlDiffOverlay
      :open="!!diffTarget"
      :original="diffTarget?.source === 'selection' ? props.selection : props.currentSql"
      :modified="diffTarget?.sql ?? ''"
      :source="diffTarget?.source ?? 'full'"
      :read-only="props.readOnly"
      :dialect="props.dialect"
      @apply="applyDiffTarget"
      @open-new-tab="openDiffInNewTab"
      @close="diffTarget = null"
    />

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
.copilot-panel { display: flex; flex-direction: column; min-width: 0; height: 100%; background: var(--db-surface-solid); border-left: 1px solid var(--db-border); }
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
.copilot-receipt { border-bottom: 1px dashed var(--db-border); padding-bottom: 4px; margin-bottom: 6px; font-size: 11px; color: var(--db-text-tertiary); }
.copilot-receipt summary { cursor: pointer; }
.copilot-code { margin: 6px 0; padding: 8px; border: 1px solid var(--db-border); border-radius: 3px; background: var(--db-surface-inset); font-family: Consolas, monospace; font-size: 11px; white-space: pre-wrap; word-break: break-word; max-height: 220px; overflow: auto; }
.copilot-chip { border: 1px solid var(--db-border); border-radius: 3px; padding: 1px 6px; font-size: 11px; color: var(--db-text-secondary); }
.copilot-section-title { margin: 8px 0 4px; font-size: 11px; font-weight: 600; color: var(--db-text-secondary); }
.copilot-findings, .copilot-indexes { display: flex; flex-direction: column; gap: 6px; margin-top: 6px; }
.copilot-finding, .copilot-index-card { border: 1px solid var(--db-border); border-radius: 4px; padding: 6px 8px; background: var(--db-surface-inset); display: flex; flex-direction: column; gap: 4px; }
.copilot-finding--high { border-left: 3px solid var(--db-danger); }
.copilot-finding--medium { border-left: 3px solid var(--db-warning, #d97706); }
.copilot-finding--low { border-left: 3px solid var(--db-accent); }
.copilot-finding__head, .copilot-index-card__head { display: flex; flex-wrap: wrap; align-items: center; gap: 6px; }
.copilot-finding__badge { border-radius: 3px; padding: 0 5px; font-size: 10px; font-weight: 600; background: var(--db-surface-overlay); border: 1px solid var(--db-border); }
.copilot-finding--high .copilot-finding__badge { color: var(--db-danger); border-color: var(--db-danger); }
.copilot-composer { position: relative; border-top: 1px solid var(--db-border); padding: 8px 10px; }
.copilot-context { margin-top: 6px; }
.copilot-dialog { position: fixed; inset: 0; z-index: 60; background: rgb(35 36 34 / 28%); display: grid; place-items: center; }
.copilot-dialog__panel { width: min(320px, 92vw); padding: 14px; border-radius: 6px; background: var(--db-surface-overlay); border: 1px solid var(--db-border); box-shadow: 0 8px 24px rgb(35 36 34 / 16%); display: flex; flex-direction: column; gap: 8px; }
@media (max-width: 1023px) {
  .copilot-panel { position: fixed; inset: 0; z-index: 40; width: auto !important; border-left: 0; }
  .copilot-convs { width: 148px; }
}
</style>
