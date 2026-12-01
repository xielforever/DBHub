import request from '../utils/request'

/** 平台级模型供应方（仅平台管理员可见）。 */
export interface AIProviderItem {
  id: string
  label: string
  base_url: string
  model: string
  api_key_mask: string
  has_api_key: boolean
  enabled: boolean
  is_default: boolean
  is_router: boolean
  timeout_seconds: number
  max_tokens: number
  supports_json: boolean
  supports_stream: boolean
  supports_tools: boolean
  last_tested_at?: string
  last_test_ok?: boolean
  last_test_latency_ms?: number
  version: number
  env_managed: boolean
  source: 'environment' | 'database' | string
}

export interface AIProviderPayload {
  label: string
  base_url: string
  model: string
  api_key?: string
  timeout_seconds: number
  max_tokens: number
  supports_json: boolean
  supports_stream: boolean
  supports_tools: boolean
  enabled?: boolean
  is_default?: boolean
  is_router?: boolean
}

export interface AIProviderTestResult {
  ok: boolean
  latency_ms: number
  message: string
}

export const aiAdminApi = {
  list: (signal?: AbortSignal) =>
    request.get<unknown, { items: AIProviderItem[] }>('/platform/ai/providers', { signal, silentError: true }),

  create: (payload: AIProviderPayload & { id: string }) =>
    request.post<unknown, AIProviderItem>('/platform/ai/providers', payload),

  update: (id: string, payload: AIProviderPayload & { version: number }) =>
    request.patch<unknown, AIProviderItem>(`/platform/ai/providers/${encodeURIComponent(id)}`, payload),

  remove: (id: string) =>
    request.delete<unknown, { deleted: boolean }>(`/platform/ai/providers/${encodeURIComponent(id)}`),

  test: (payload: { id?: string; base_url?: string; model?: string; api_key?: string }) =>
    request.post<unknown, AIProviderTestResult>('/platform/ai/providers/test', payload),
}
