import { computed, ref, shallowRef } from 'vue'
import {
  copilotApi,
  newRequestId,
  streamCopilotChat,
  type CopilotChatPayload,
  type CopilotConversation,
  type CopilotMessage,
  type CopilotStreamMeta,
  type CopilotStreamStep,
  type CopilotProvider,
  type CopilotResult,
} from '../../api/copilot'

export interface CopilotSessionDeps {
  token: () => string
  workspaceId: () => number
}

/**
 * 会话式 Copilot 状态：会话列表、当前会话消息、流式生成与停止。
 * 消息持久化在服务端；这里只维护界面状态与请求生命周期。
 */
export function useCopilotChat(deps: CopilotSessionDeps) {
  const conversations = shallowRef<CopilotConversation[]>([])
  const archivedOnly = ref(false)
  const keyword = ref('')
  const listLoading = ref(false)
  const listError = ref('')

  const currentId = ref('')
  const messages = shallowRef<CopilotMessage[]>([])
  const messagesLoading = ref(false)

  const providers = shallowRef<CopilotProvider[]>([])
  const provider = ref('')
  const configured = ref(false)
  const statusLoading = ref(true)

  const streaming = ref(false)
  const streamingText = ref('')
  const activeAssistantId = ref('')
  const error = ref('')
  const lastRequestId = ref('')
  const systemPrompt = ref('')
  const promptVersion = ref('')
  const lastMeta = ref<CopilotStreamMeta | null>(null)
  const steps = shallowRef<CopilotStreamStep[]>([])
  const resolvedIntent = ref('')
  const contextSources = shallowRef<string[]>([])
  const contextSourcesBytes = ref(0)
  const reattachedReasons = shallowRef<string[]>([])
  const lastModel = ref('')
  let controller: AbortController | null = null

  const current = computed(() => conversations.value.find(item => item.id === currentId.value) ?? null)

  async function loadStatus() {
    statusLoading.value = true
    try {
      const data = await copilotApi.status()
      configured.value = data.configured
      providers.value = data.providers ?? []
      systemPrompt.value = data.system_prompt ?? ''
      promptVersion.value = data.prompt_version ?? ''
      if (!provider.value || !providers.value.some(item => item.id === provider.value)) {
        provider.value = providers.value[0]?.id ?? ''
      }
    } catch {
      configured.value = false
      providers.value = []
    } finally {
      statusLoading.value = false
    }
  }

  async function loadConversations() {
    listLoading.value = true
    listError.value = ''
    try {
      const data = await copilotApi.conversations({
        archived: archivedOnly.value ? true : undefined,
        q: keyword.value.trim() || undefined,
        page_size: 50,
      })
      conversations.value = data.items ?? []
      if (!currentId.value && conversations.value.length) {
        await openConversation(conversations.value[0]?.id ?? '')
      }
    } catch (cause) {
      listError.value = cause instanceof Error ? cause.message : '会话加载失败'
    } finally {
      listLoading.value = false
    }
  }

  async function loadMessages(id: string) {
    messagesLoading.value = true
    error.value = ''
    try {
      const data = await copilotApi.messages(id, { limit: 100 })
      messages.value = data.items ?? []
    } catch (cause) {
      error.value = cause instanceof Error ? cause.message : '消息加载失败'
    } finally {
      messagesLoading.value = false
    }
  }

  async function openConversation(id: string) {
    if (streaming.value) stop()
    currentId.value = id
    messagesLoading.value = true
    error.value = ''
    try {
      const data = await copilotApi.messages(id, { limit: 100 })
      messages.value = data.items ?? []
    } catch (cause) {
      error.value = cause instanceof Error ? cause.message : '消息加载失败'
      messages.value = []
    } finally {
      messagesLoading.value = false
    }
  }

  async function newConversation() {
    if (streaming.value) stop()
    try {
      const conversation = await copilotApi.createConversation('')
      conversations.value = [conversation, ...conversations.value]
      currentId.value = conversation.id
      messages.value = []
      error.value = ''
    } catch (cause) {
      error.value = cause instanceof Error ? cause.message : '新建会话失败'
    }
  }

  async function renameConversation(id: string, title: string) {
    const target = conversations.value.find(item => item.id === id)
    if (!target) return
    try {
      const updated = await copilotApi.updateConversation(id, { version: target.version, title })
      conversations.value = conversations.value.map(item => (item.id === id ? updated : item))
    } catch (cause) {
      error.value = cause instanceof Error ? cause.message : '重命名失败'
      await loadConversations()
    }
  }

  async function setArchived(id: string, archived: boolean) {
    const target = conversations.value.find(item => item.id === id)
    if (!target) return
    try {
      await copilotApi.updateConversation(id, { version: target.version, archived })
      conversations.value = conversations.value.filter(item => item.id !== id)
      if (currentId.value === id) {
        currentId.value = ''
        messages.value = []
      }
    } catch (cause) {
      error.value = cause instanceof Error ? cause.message : '归档失败'
    }
  }

  async function deleteConversation(id: string) {
    try {
      await copilotApi.deleteConversation(id)
      conversations.value = conversations.value.filter(item => item.id !== id)
      if (currentId.value === id) {
        currentId.value = ''
        messages.value = []
      }
    } catch (cause) {
      error.value = cause instanceof Error ? cause.message : '删除失败'
    }
  }

  function appendLocalMessage(message: CopilotMessage) {
    messages.value = [...messages.value, message]
  }

  function patchLocalMessage(id: string, patch: Partial<CopilotMessage>) {
    messages.value = messages.value.map(item => (item.id === id ? { ...item, ...patch } : item))
  }

  async function send(payload: Omit<CopilotChatPayload, 'request_id' | 'conversation_id'>) {
    if (streaming.value) return
    error.value = ''
    streamingText.value = ''
    steps.value = []
    resolvedIntent.value = ''
    contextSources.value = []
    contextSourcesBytes.value = 0
    reattachedReasons.value = []
    lastModel.value = ''
    const requestId = newRequestId()
    lastRequestId.value = requestId
    controller = new AbortController()
    streaming.value = true
    const userText = (payload.prompt ?? '').trim() || payload.sql || ''
    appendLocalMessage({
      id: `local-user-${requestId}`,
      conversation_id: currentId.value,
      seq: Number.MAX_SAFE_INTEGER - 1,
      role: 'user',
      content: { text: userText, mode: payload.mode },
      status: 'complete',
      created_at: new Date().toISOString(),
    })
    let assistantLocalId = `local-assistant-${requestId}`
    appendLocalMessage({
      id: assistantLocalId,
      conversation_id: currentId.value,
      seq: Number.MAX_SAFE_INTEGER,
      role: 'assistant',
      content: {},
      status: 'streaming',
      created_at: new Date().toISOString(),
    })
    try {
      await streamCopilotChat(
        {
          ...payload,
          request_id: requestId,
          conversation_id: currentId.value || undefined,
        },
        {
          token: deps.token(),
          workspaceId: deps.workspaceId(),
          signal: controller.signal,
          handlers: {
            onMeta: meta => {
              lastMeta.value = meta
              resolvedIntent.value = meta.resolved_intent ?? ''
              contextSources.value = meta.context_sources ?? []
              contextSourcesBytes.value = meta.context_sources_bytes ?? 0
              reattachedReasons.value = meta.reattached_reasons ?? []
              lastModel.value = meta.model ?? ''
              currentId.value = meta.conversation_id
              patchLocalMessage(assistantLocalId, { id: meta.message_id, conversation_id: meta.conversation_id })
              assistantLocalId = meta.message_id
              activeAssistantId.value = meta.message_id
              conversations.value = [
                {
                  id: meta.conversation_id,
                  title: '新对话',
                  archived: false,
                  last_message_at: new Date().toISOString(),
                  version: 1,
                  created_at: new Date().toISOString(),
                  updated_at: new Date().toISOString(),
                  message_count: 2,
                },
                ...conversations.value.filter(item => item.id !== meta.conversation_id),
              ]
            },
            onStep: step => {
              steps.value = [...steps.value, step]
            },
            onDelta: text => {
              streamingText.value += text
            },
            onResult: result => {
              if (assistantLocalId) {
                patchLocalMessage(assistantLocalId, {
                  status: result.status === 'rejected' ? 'rejected' : 'complete',
                  content: result as unknown as Record<string, unknown>,
                })
              }
            },
            onError: message => {
              error.value = message
              if (assistantLocalId) patchLocalMessage(assistantLocalId, { status: 'failed' })
            },
            onDone: done => {
              if (assistantLocalId) {
                patchLocalMessage(assistantLocalId, { id: done.message_id, conversation_id: done.conversation_id })
              }
              void loadConversations()
              void loadMessages(done.conversation_id || currentId.value)
            },
          },
        },
      )
    } catch (cause) {
      if ((cause as Error).name !== 'AbortError') {
        error.value = cause instanceof Error ? cause.message : '生成失败'
      }
    } finally {
      streaming.value = false
      activeAssistantId.value = ''
      controller = null
    }
  }

  async function regenerate(message: CopilotMessage, payload: Omit<CopilotChatPayload, 'request_id' | 'conversation_id'>) {
    await send({ ...payload, regenerate_message_id: message.id })
  }

  function stop() {
    controller?.abort()
    controller = null
    streaming.value = false
    if (activeAssistantId.value) {
      void copilotApi.stop(activeAssistantId.value).catch(() => {})
    }
  }

  function applyResult(message: CopilotMessage): CopilotResult | null {
    const content = message.content as unknown as CopilotResult
    if (!content || typeof content !== 'object') return null
    return content
  }

  function dispose() {
    controller?.abort()
    controller = null
  }

  return {
    conversations, archivedOnly, keyword, listLoading, listError,
    currentId, current, messages, messagesLoading,
    providers, provider, configured, statusLoading,
    streaming, streamingText, activeAssistantId, error, lastRequestId,
    systemPrompt, promptVersion, lastMeta,
    steps, resolvedIntent, contextSources, contextSourcesBytes, reattachedReasons, lastModel,
    loadStatus, loadConversations, openConversation, newConversation,
    renameConversation, setArchived, deleteConversation, send, regenerate, stop,
    applyResult, dispose,
  }
}
