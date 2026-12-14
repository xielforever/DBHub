import request from '../utils/request'

export type CopilotMode = 'generate' | 'explain' | 'fix' | 'optimize' | 'chat'
export type CopilotFeedbackAction = 'applied_diff' | 'copied' | 'thumbs_up' | 'thumbs_down'

export interface CopilotProvider {
  id: string
  label: string
  model: string
}

export interface CopilotObjectRef {
  database: string
  schema: string
  table: string
}

export interface CopilotSuggestionsResponse {
  tables: CopilotObjectRef[]
  metrics: unknown[]
  reports: unknown[]
}

export interface CopilotColumn {
  name: string
  type: string
  nullable: boolean
}

export interface CopilotIndexSchema {
  name: string
  columns: string[]
  unique?: boolean
  primary?: boolean
}

export interface CopilotObjectSchema extends CopilotObjectRef {
  columns: CopilotColumn[]
  indexes?: CopilotIndexSchema[]
}

export interface CopilotModelInput {
  mode: CopilotMode
  dialect: string
  database: string
  prompt?: string
  sql?: string
  sql_source?: string
  error_message?: string
  explain_plan?: string
  objects: CopilotObjectSchema[]
}

export interface CopilotCheck {
  code: string
  status: 'passed' | 'failed' | 'not_applicable'
  detail?: string
}

export interface CopilotFinding {
  severity: 'high' | 'medium' | 'low' | string
  title: string
  detail: string
  location?: string
}

export interface CopilotIndexSuggestion {
  table: string
  columns: string[]
  ddl: string
  reason: string
  impact?: string
}

export interface CopilotResult {
  request_id: string
  request_status: 'running' | 'succeeded' | 'failed' | 'unknown'
  status?: 'ready' | 'rejected'
  mode?: CopilotMode
  summary?: string
  sql?: string
  findings?: CopilotFinding[]
  index_suggestions?: CopilotIndexSuggestion[]
  assumptions?: string[]
  uncertainties?: string[]
  references?: CopilotObjectRef[]
  warnings?: string[]
  validation?: { dialect: string; checks: CopilotCheck[] }
  context_hash?: string
  model?: string
  usage?: { prompt_tokens: number; completion_tokens: number }
  error?: string
}

export interface CopilotConversation {
  id: string
  title: string
  archived: boolean
  last_message_at: string
  version: number
  created_at: string
  updated_at: string
  message_count: number
}

export interface CopilotMessage {
  id: string
  conversation_id: string
  seq: number
  role: 'user' | 'assistant'
  content: Record<string, unknown>
  status: 'streaming' | 'complete' | 'failed' | 'cancelled' | 'rejected'
  parent_message_id?: string
  model?: string
  prompt_tokens?: number
  completion_tokens?: number
  created_at: string
}

export interface CopilotChatPayload {
  request_id: string
  conversation_id?: string
  connection_id: number
  database: string
  /** 显式意图（来自 /fix 等指令）；留空时由服务端自动路由。 */
  mode?: CopilotMode
  explicit_intent?: 'generate' | 'explain' | 'fix' | 'optimize' | 'create' | ''
  provider?: string
  prompt?: string
  sql?: string
  sql_source?: 'selection' | 'full'
  selection?: string
  error_message?: string
  result_summary?: string
  explain_plan?: string
  objects?: CopilotObjectRef[]
  regenerate_message_id?: string
}

export interface CopilotStreamStep {
  stage: string
  label: string
}

export interface CopilotStreamMeta {
  conversation_id: string
  message_id: string
  user_message_id: string
  model: string
  history_truncated: boolean
  request_id: string
  system_prompt: string
  prompt_version: string
  history_turns: number
  context_bytes: number
  dialect: string
  database: string
  resolved_intent?: string
  context_sources?: string[]
  context_sources_bytes?: number
  reattached_reasons?: string[]
}

export interface CopilotStreamDone {
  message_id: string
  conversation_id: string
  duration_ms?: number
  history_truncated?: boolean
}

export interface CopilotStreamHandlers {
  onMeta?: (meta: CopilotStreamMeta) => void
  onStep?: (step: CopilotStreamStep) => void
  onDelta?: (text: string) => void
  onResult?: (result: CopilotResult) => void
  onError?: (message: string) => void
  onDone?: (done: CopilotStreamDone) => void
}

export const copilotApi = {
  status: (signal?: AbortSignal) =>
    request.get<unknown, { configured: boolean; providers: CopilotProvider[]; system_prompt: string; prompt_version: string }>('/ai/status', {
      signal,
      silentError: true,
    }),

  conversations: (params: { archived?: boolean; q?: string; page?: number; page_size?: number }, signal?: AbortSignal) =>
    request.get<unknown, { items: CopilotConversation[]; total: number; page: number; page_size: number }>(
      '/ai/conversations',
      { params, signal, silentError: true },
    ),
  createConversation: (title = '') => request.post<unknown, CopilotConversation>('/ai/conversations', { title }),
  updateConversation: (id: string, payload: { version: number; title?: string; archived?: boolean }) =>
    request.patch<unknown, CopilotConversation>(`/ai/conversations/${id}`, payload),
  deleteConversation: (id: string) => request.delete(`/ai/conversations/${id}`),
  messages: (id: string, params: { before_seq?: number; limit?: number } = {}, signal?: AbortSignal) =>
    request.get<unknown, { items: CopilotMessage[] }>(`/ai/conversations/${id}/messages`, {
      params,
      signal,
      silentError: true,
    }),
  stop: (messageId: string) => request.post<unknown, { stopped: boolean }>(`/ai/chat/${messageId}/stop`, {}),
  suggestions: (
    params: { connection_id: number; database: string; q?: string; limit?: number },
    signal?: AbortSignal,
  ) =>
    request.get<unknown, CopilotSuggestionsResponse>('/ai/context/suggestions', {
      params,
      signal,
      silentError: true,
    }),
  feedback: (messageId: string, payload: { action: CopilotFeedbackAction; reason?: string }) =>
    request.post<unknown, { recorded: boolean }>(`/ai/messages/${messageId}/feedback`, payload, {
      silentError: true,
    }),
}

/**
 * 以 fetch 读取 SSE 流式对话。request 封装基于 axios，无法增量读取，
 * 因此这里单独构造请求，鉴权与工作空间头由调用方传入。
 */
export async function streamCopilotChat(
  payload: CopilotChatPayload,
  options: { token: string; workspaceId: number; signal: AbortSignal; handlers: CopilotStreamHandlers },
): Promise<void> {
  const response = await fetch('/api/v1/ai/chat/stream', {
    method: 'POST',
    headers: {
      'Content-Type': 'application/json',
      Accept: 'text/event-stream',
      Authorization: `Bearer ${options.token}`,
      'X-Access-Token': options.token,
      'X-Workspace-ID': String(options.workspaceId),
    },
    body: JSON.stringify(payload),
    signal: options.signal,
  })
  if (!response.ok || !response.body) {
    let message = '模型请求失败'
    try {
      const body = await response.json()
      message = body?.message || message
    } catch {
      /* 非 JSON 响应保持默认文案 */
    }
    throw new Error(message)
  }
  const reader = response.body.getReader()
  const decoder = new TextDecoder()
  let buffer = ''
  const dispatch = (block: string) => {
    let event = 'message'
    const dataLines: string[] = []
    for (const line of block.split('\n')) {
      if (line.startsWith('event:')) event = line.slice(6).trim()
      else if (line.startsWith('data:')) dataLines.push(line.slice(5).trim())
    }
    if (!dataLines.length) return
    let data: unknown
    try {
      data = JSON.parse(dataLines.join('\n'))
    } catch {
      return
    }
    switch (event) {
      case 'meta':
        options.handlers.onMeta?.(data as CopilotStreamMeta)
        break
      case 'step':
        options.handlers.onStep?.(data as CopilotStreamStep)
        break
      case 'delta':
        options.handlers.onDelta?.((data as { text: string }).text || '')
        break
      case 'result':
        options.handlers.onResult?.(data as CopilotResult)
        break
      case 'error':
        options.handlers.onError?.((data as { message?: string }).message || '生成失败')
        break
      case 'done':
        options.handlers.onDone?.(data as CopilotStreamDone)
        break
    }
  }
  for (;;) {
    const { value, done } = await reader.read()
    if (done) break
    buffer += decoder.decode(value, { stream: true })
    let index = buffer.indexOf('\n\n')
    while (index >= 0) {
      dispatch(buffer.slice(0, index))
      buffer = buffer.slice(index + 2)
      index = buffer.indexOf('\n\n')
    }
  }
  if (buffer.trim()) dispatch(buffer)
}

/** 生成稳定的请求编号；浏览器不支持 randomUUID 时用 getRandomValues 兜底。 */
export function newRequestId(): string {
  const cryptoApi = globalThis.crypto
  if (cryptoApi?.randomUUID) return cryptoApi.randomUUID()
  const bytes = new Uint8Array(16)
  cryptoApi.getRandomValues(bytes)
  bytes[6] = ((bytes[6] ?? 0) & 0x0f) | 0x40
  bytes[8] = ((bytes[8] ?? 0) & 0x3f) | 0x80
  const hex = Array.from(bytes, b => b.toString(16).padStart(2, '0')).join('')
  return `${hex.slice(0, 8)}-${hex.slice(8, 12)}-${hex.slice(12, 16)}-${hex.slice(16, 20)}-${hex.slice(20)}`
}
