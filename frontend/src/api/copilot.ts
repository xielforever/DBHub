import request from '../utils/request'

export type CopilotMode = 'generate' | 'explain' | 'fix'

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

export interface CopilotColumn {
  name: string
  type: string
  nullable: boolean
}

export interface CopilotObjectSchema extends CopilotObjectRef {
  columns: CopilotColumn[]
}

export interface CopilotModelInput {
  mode: CopilotMode
  dialect: string
  database: string
  prompt?: string
  sql?: string
  sql_source?: string
  error_message?: string
  objects: CopilotObjectSchema[]
}

export interface CopilotPreview {
  context_id: string
  context_hash: string
  expires_at: string
  mode: CopilotMode
  dialect: string
  provider: string
  target: { connection_id: number; database: string }
  model_input: CopilotModelInput
  warnings: string[]
}

export interface CopilotCheck {
  code: string
  status: 'passed' | 'failed' | 'not_applicable'
  detail?: string
}

export interface CopilotResult {
  request_id: string
  request_status: 'running' | 'succeeded' | 'failed' | 'unknown'
  status?: 'ready' | 'rejected'
  mode?: CopilotMode
  summary?: string
  sql?: string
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

export interface CopilotPreviewPayload {
  mode: CopilotMode
  provider: string
  connection_id: number
  database: string
  objects: CopilotObjectRef[]
  prompt?: string
  sql?: string
  sql_source?: 'selection' | 'full'
  error_message?: string
}

export const copilotApi = {
  status: (signal?: AbortSignal) =>
    request.get<unknown, { configured: boolean; providers: CopilotProvider[] }>('/ai/status', {
      signal,
      silentError: true,
    }),
  preview: (payload: CopilotPreviewPayload, signal: AbortSignal) =>
    request.post<unknown, CopilotPreview>('/ai/sql/previews', payload, { signal, timeout: 30000 }),
  complete: (payload: { request_id: string; context_id: string; context_hash: string }, signal: AbortSignal) =>
    request.post<unknown, CopilotResult>('/ai/sql/completions', payload, { signal, timeout: 70000 }),
  result: (requestId: string, signal: AbortSignal) =>
    request.get<unknown, CopilotResult>(`/ai/sql/completions/${requestId}`, { signal, timeout: 20000 }),
}

/** 生成稳定的请求编号；浏览器不支持 randomUUID 时用 getRandomValues 兜底。 */
export function newRequestId(): string {
  const cryptoApi = globalThis.crypto
  if (cryptoApi?.randomUUID) return cryptoApi.randomUUID()
  const bytes = new Uint8Array(16)
  cryptoApi.getRandomValues(bytes)
  // 严格索引检查下 TypedArray 元素可能是 undefined，显式取值后再写回。
  bytes[6] = ((bytes[6] ?? 0) & 0x0f) | 0x40
  bytes[8] = ((bytes[8] ?? 0) & 0x3f) | 0x80
  const hex = Array.from(bytes, b => b.toString(16).padStart(2, '0')).join('')
  return `${hex.slice(0, 8)}-${hex.slice(8, 12)}-${hex.slice(12, 16)}-${hex.slice(16, 20)}-${hex.slice(20)}`
}
