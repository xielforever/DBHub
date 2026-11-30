import { computed, ref, shallowRef } from 'vue'
import {
  copilotApi,
  newRequestId,
  type CopilotMode,
  type CopilotObjectRef,
  type CopilotPreview,
  type CopilotProvider,
  type CopilotResult,
} from '../../api/copilot'

export type CopilotPhase = 'idle' | 'previewing' | 'confirming' | 'loading' | 'result' | 'failed'

export interface CopilotTarget {
  connectionId: number
  database: string
}

/**
 * 单标签页的 Copilot 状态机。它只管理一次任务的外发预览与结果，不缓存跨标签
 * 内容，也不发起 SQL 执行。任何输入或目标变化都会作废既有预览与结果。
 */
export function useSqlCopilot(deps: {
  target: () => CopilotTarget | null
  dialect: () => string
  sql: () => string
  selection: () => string
  lastError: () => string
  onInsert: (sql: string, source: 'full' | 'selection') => boolean
}) {
  const phase = ref<CopilotPhase>('idle')
  const mode = ref<CopilotMode>('generate')
  const prompt = ref('')
  const objects = shallowRef<CopilotObjectRef[]>([])
  const providers = shallowRef<CopilotProvider[]>([])
  const provider = ref('')
  const configured = ref(false)
  const statusLoading = ref(true)
  const preview = shallowRef<CopilotPreview | null>(null)
  const result = shallowRef<CopilotResult | null>(null)
  const error = ref('')
  const requestId = ref('')
  const sqlSource = ref<'full' | 'selection'>('full')

  let controller: AbortController | null = null
  let generation = 0

  const target = computed(() => deps.target())
  const dialectSupported = computed(() => {
    const value = deps.dialect()
    return value === 'mysql' || value === 'postgres'
  })
  const selecting = computed(() => phase.value === 'previewing' || phase.value === 'loading')
  const activeProvider = computed(() => providers.value.find(item => item.id === provider.value) ?? null)
  const blockedReason = computed(() => {
    if (!configured.value) return '模型服务尚未配置'
    if (!target.value) return '请先选择查询目标'
    if (!dialectSupported.value) return 'AI 辅助一期仅支持 MySQL 与 PostgreSQL'
    if (!activeProvider.value) return '请选择模型'
    if (mode.value === 'generate' && !prompt.value.trim()) return '请输入希望查询的内容'
    if (mode.value === 'generate' && objects.value.length === 0) return '请选择上下文对象'
    if (mode.value !== 'generate' && !deps.sql().trim()) return '请先在编辑器中选择或输入 SQL'
    if (mode.value === 'fix' && !deps.selection() && !deps.sql().trim()) return '纠错需要 SQL 与错误摘要'
    if (phase.value === 'confirming') return '请核对并确认外发内容'
    if (phase.value === 'loading') return '正在生成，请稍候'
    return ''
  })

  async function loadStatus() {
    statusLoading.value = true
    try {
      const data = await copilotApi.status()
      configured.value = data.configured
      providers.value = data.providers ?? []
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

  function abort() {
    generation++
    controller?.abort()
    controller = null
  }

  function resetResult() {
    abort()
    preview.value = null
    result.value = null
    error.value = ''
    requestId.value = ''
    if (phase.value !== 'idle') phase.value = 'idle'
  }

  /** 输入、选择或目标变化时调用：作废预览与结果，避免旧上下文被继续使用。 */
  function invalidate() {
    if (phase.value === 'loading') return
    resetResult()
  }

  function setMode(next: CopilotMode) {
    if (mode.value === next) return
    mode.value = next
    resetResult()
  }

  function setPrompt(value: string) {
    prompt.value = value
    invalidate()
  }

  function setObjects(next: CopilotObjectRef[]) {
    objects.value = next.slice(0, 8)
    invalidate()
  }

  function setProvider(next: string) {
    if (provider.value === next) return
    provider.value = next
    resetResult()
  }

  function describeSource(): 'full' | 'selection' {
    return mode.value !== 'generate' && deps.selection().trim() ? 'selection' : 'full'
  }

  async function requestPreview() {
    if (blockedReason.value) return
    const currentTarget = target.value
    if (!currentTarget || !activeProvider.value) return
    abort()
    const run = ++generation
    controller = new AbortController()
    phase.value = 'previewing'
    error.value = ''
    try {
      const source = describeSource()
      sqlSource.value = source
      const data = await copilotApi.preview({
        mode: mode.value,
        provider: provider.value,
        connection_id: currentTarget.connectionId,
        database: currentTarget.database,
        objects: objects.value,
        prompt: mode.value === 'generate' ? prompt.value.trim() : undefined,
        sql: mode.value === 'generate' ? undefined : deps.sql(),
        sql_source: mode.value === 'generate' ? undefined : source,
        error_message: mode.value === 'fix' ? deps.lastError() : undefined,
      }, controller.signal)
      if (run !== generation) return
      preview.value = data
      phase.value = 'confirming'
    } catch (cause) {
      if (run !== generation) return
      phase.value = 'failed'
      error.value = cause instanceof Error ? cause.message : '外发预览失败'
    } finally {
      controller = null
    }
  }

  async function confirm() {
    const current = preview.value
    if (!current) return
    abort()
    const run = ++generation
    controller = new AbortController()
    requestId.value = newRequestId()
    phase.value = 'loading'
    error.value = ''
    try {
      const data = await copilotApi.complete({
        request_id: requestId.value,
        context_id: current.context_id,
        context_hash: current.context_hash,
      }, controller.signal)
      if (run !== generation) return
      applyResult(data)
    } catch (cause) {
      if (run !== generation) return
      phase.value = 'failed'
      error.value = cause instanceof Error ? cause.message : '生成失败'
    } finally {
      controller = null
    }
  }

  function applyResult(data: CopilotResult) {
    result.value = data
    if (data.request_status === 'succeeded') {
      phase.value = 'result'
      if (data.status === 'rejected') {
        error.value = '模型建议未通过安全或对象校验，未提供可插入的 SQL'
      }
    } else {
      phase.value = 'failed'
      error.value = data.error || (data.request_status === 'unknown'
        ? '生成结果未知，请核实后重试'
        : '生成未完成')
    }
  }

  /** 结果未知时按原编号核实，不自动重发。 */
  async function checkExisting() {
    if (!requestId.value) return
    abort()
    const run = ++generation
    controller = new AbortController()
    try {
      const data = await copilotApi.result(requestId.value, controller.signal)
      if (run !== generation) return
      applyResult(data)
    } catch (cause) {
      if (run !== generation) return
      error.value = cause instanceof Error ? cause.message : '核实失败'
    } finally {
      controller = null
    }
  }

  function insert() {
    const data = result.value
    if (!data?.sql || data.status !== 'ready') return false
    return deps.onInsert(data.sql, sqlSource.value)
  }

  async function copy(): Promise<boolean> {
    const data = result.value
    if (!data?.sql) return false
    try {
      await navigator.clipboard.writeText(data.sql)
      return true
    } catch {
      return false
    }
  }

  function dispose() {
    abort()
    preview.value = null
    result.value = null
  }

  return {
    phase, mode, prompt, objects, providers, provider, configured, statusLoading,
    preview, result, error, requestId, sqlSource, target, dialectSupported, selecting,
    activeProvider, blockedReason,
    loadStatus, resetResult, invalidate, setMode, setPrompt, setObjects, setProvider,
    requestPreview, confirm, checkExisting, insert, copy, dispose,
  }
}
