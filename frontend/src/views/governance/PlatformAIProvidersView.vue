<script setup lang="ts">
import { computed, onMounted, onScopeDispose, ref, shallowRef } from 'vue'
import { ElMessage, ElMessageBox } from 'element-plus'
import LoadingState from '../../components/base/LoadingState.vue'
import PageState from '../../components/base/PageState.vue'
import { aiAdminApi, type AIProviderItem, type AIProviderPayload } from '../../api/aiAdmin'
import AIProviderDrawer from './AIProviderDrawer.vue'

const items = shallowRef<AIProviderItem[]>([])
const loading = ref(true)
const error = ref('')
const busyId = ref('')
const drawerOpen = ref(false)
const editing = shallowRef<AIProviderItem | null>(null)
let read: AbortController | undefined

const enabledCount = computed(() => items.value.filter(item => item.enabled).length)
const defaultProvider = computed(() => items.value.find(item => item.is_default) ?? null)
const routerProvider = computed(() => items.value.find(item => item.is_router) ?? null)
const canCreate = computed(() => items.value.length < 8)

async function load() {
  read?.abort()
  const request = (read = new AbortController())
  loading.value = true
  error.value = ''
  try {
    const data = await aiAdminApi.list(request.signal)
    if (!request.signal.aborted) items.value = data.items ?? []
  } catch (cause) {
    if (!request.signal.aborted) error.value = cause instanceof Error ? cause.message : '读取供应方失败'
  } finally {
    if (!request.signal.aborted) loading.value = false
  }
}

onMounted(() => void load())
onScopeDispose(() => read?.abort())

function openCreate() {
  editing.value = null
  drawerOpen.value = true
}

function openEdit(item: AIProviderItem) {
  editing.value = item
  drawerOpen.value = true
}

function onSaved() {
  void load()
}

function payloadOf(item: AIProviderItem, overrides: Partial<AIProviderPayload> = {}): AIProviderPayload & { version: number } {
  return {
    label: item.label,
    base_url: item.base_url,
    model: item.model,
    timeout_seconds: item.timeout_seconds,
    max_tokens: item.max_tokens,
    supports_json: item.supports_json,
    supports_stream: item.supports_stream,
    supports_tools: item.supports_tools,
    enabled: item.enabled,
    is_default: item.is_default,
    is_router: item.is_router,
    ...overrides,
    version: item.version,
  }
}

async function run(item: AIProviderItem, action: () => Promise<unknown>, success: string) {
  if (busyId.value) return
  busyId.value = item.id
  try {
    await action()
    ElMessage.success(success)
    await load()
  } catch (cause) {
    ElMessage.error(cause instanceof Error ? cause.message : '操作失败')
  } finally {
    busyId.value = ''
  }
}

function testProvider(item: AIProviderItem) {
  void run(item, () => aiAdminApi.test({ id: item.id }), '连通性正常')
}

function setDefault(item: AIProviderItem) {
  void run(item, () => aiAdminApi.update(item.id, payloadOf(item, { is_default: true })), '已设为默认对话模型')
}

function setRouter(item: AIProviderItem) {
  void run(item, () => aiAdminApi.update(item.id, payloadOf(item, { is_router: true })), '已设为意图路由模型')
}

function toggleEnabled(item: AIProviderItem) {
  void run(item, () => aiAdminApi.update(item.id, payloadOf(item, { enabled: !item.enabled, is_default: false, is_router: false })),
    item.enabled ? '已停用' : '已启用')
}

async function remove(item: AIProviderItem) {
  try {
    await ElMessageBox.confirm(`删除供应方「${item.label}」后不可恢复，确定继续？`, '删除供应方', {
      type: 'warning', confirmButtonText: '删除', cancelButtonText: '取消',
    })
  } catch {
    return
  }
  void run(item, () => aiAdminApi.remove(item.id), '已删除')
}

function capability(item: AIProviderItem): string[] {
  const out: string[] = []
  if (item.supports_stream) out.push('流式')
  if (item.supports_json) out.push('JSON')
  if (item.supports_tools) out.push('Tools')
  return out
}

function health(item: AIProviderItem): { label: string; tone: string } {
  if (!item.enabled) return { label: '已停用', tone: 'text-subtle' }
  if (item.last_test_ok === false) return { label: '探测异常', tone: 'text-danger' }
  if (item.last_test_ok === true) return { label: item.last_test_latency_ms ? `正常 · ${item.last_test_latency_ms} ms` : '正常', tone: 'text-success' }
  return { label: '未测试', tone: 'text-muted' }
}

function formatDate(value?: string) {
  return value ? new Date(value).toLocaleString('zh-CN') : '—'
}
</script>

<template>
  <section class="ui-page-stack">
    <div class="flex flex-wrap items-center gap-3">
      <div class="text-sm">
        <span class="text-muted">已启用</span>
        <strong class="ml-1">{{ enabledCount }}</strong>
        <span class="text-subtle">/ {{ items.length }}（上限 8）</span>
      </div>
      <div class="text-sm">
        <span class="text-muted">默认对话</span>
        <strong class="ml-1">{{ defaultProvider?.label ?? '未设置' }}</strong>
        <span v-if="defaultProvider" class="text-subtle"> · {{ defaultProvider.model }}</span>
      </div>
      <div class="text-sm">
        <span class="text-muted">意图路由</span>
        <strong class="ml-1">{{ routerProvider?.label ?? '复用默认' }}</strong>
        <span v-if="routerProvider" class="text-subtle"> · {{ routerProvider.model }}</span>
      </div>
      <span class="flex-1" />
      <button type="button" class="liquid-button ui-control-target text-xs" :disabled="!canCreate" @click="openCreate">
        新增模型供应方
      </button>
    </div>
    <p v-if="!canCreate" class="text-xs text-warning">供应方已达 8 个上限，请先删除不再使用的项。</p>

    <LoadingState v-if="loading" variant="detail" label="正在读取模型供应方…" />
    <PageState v-else-if="error" title="无法读取模型供应方" :description="error" tone="danger">
      <template #actions><button class="ghost-button ui-control-target" @click="load">重试</button></template>
    </PageState>
    <PageState v-else-if="!items.length" title="尚未配置模型供应方" description="新增一个 OpenAI 兼容供应方后，工作台即可使用 SQL 助手。">
      <template #actions><button class="liquid-button ui-control-target" @click="openCreate">新增模型供应方</button></template>
    </PageState>
    <div v-else class="overflow-x-auto">
      <table class="w-full text-sm">
        <thead>
          <tr class="border-b text-left text-xs text-muted">
            <th class="py-2 pr-3">供应方</th>
            <th class="py-2 pr-3">模型</th>
            <th class="py-2 pr-3">接口地址</th>
            <th class="py-2 pr-3">能力</th>
            <th class="py-2 pr-3">状态</th>
            <th class="py-2 pr-3">最近测试</th>
            <th class="py-2 text-right">操作</th>
          </tr>
        </thead>
        <tbody>
          <tr v-for="item in items" :key="item.id" class="border-b border-[var(--db-border)]">
            <td class="py-2 pr-3">
              <div class="flex flex-wrap items-center gap-1">
                <strong>{{ item.label }}</strong>
                <code class="text-xs text-subtle">{{ item.id }}</code>
                <span v-if="item.is_default" class="status-badge">默认</span>
                <span v-if="item.is_router" class="status-badge">路由</span>
                <span v-if="item.env_managed" class="status-badge">环境变量托管</span>
              </div>
            </td>
            <td class="py-2 pr-3">{{ item.model }}</td>
            <td class="py-2 pr-3 text-xs text-muted break-all">{{ item.base_url }}</td>
            <td class="py-2 pr-3">
              <div class="flex flex-wrap gap-1">
                <span v-for="cap in capability(item)" :key="cap" class="status-badge">{{ cap }}</span>
                <span v-if="!capability(item).length" class="text-xs text-subtle">—</span>
              </div>
            </td>
            <td class="py-2 pr-3 text-xs" :class="health(item).tone">{{ health(item).label }}</td>
            <td class="py-2 pr-3 text-xs text-muted">{{ formatDate(item.last_tested_at) }}</td>
            <td class="py-2 text-right">
              <div class="flex flex-wrap justify-end gap-1">
                <button type="button" class="ghost-button ui-control-target text-xs" :disabled="busyId === item.id"
                  @click="testProvider(item)">测试</button>
                <template v-if="!item.env_managed">
                  <button type="button" class="ghost-button ui-control-target text-xs" :disabled="busyId === item.id || item.is_default"
                    @click="setDefault(item)">设为默认</button>
                  <button type="button" class="ghost-button ui-control-target text-xs" :disabled="busyId === item.id || item.is_router"
                    @click="setRouter(item)">设为路由</button>
                  <button type="button" class="ghost-button ui-control-target text-xs" :disabled="busyId === item.id"
                    @click="toggleEnabled(item)">{{ item.enabled ? '停用' : '启用' }}</button>
                  <button type="button" class="ghost-button ui-control-target text-xs" :disabled="busyId === item.id"
                    @click="openEdit(item)">编辑</button>
                  <button type="button" class="ghost-button ui-control-target text-xs text-danger" :disabled="busyId === item.id"
                    @click="remove(item)">删除</button>
                </template>
                <span v-else class="text-xs text-subtle">只读，仅可测试</span>
              </div>
            </td>
          </tr>
        </tbody>
      </table>
    </div>

    <AIProviderDrawer v-model="drawerOpen" :item="editing" @saved="onSaved" />
  </section>
</template>
