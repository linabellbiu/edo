<script setup lang="ts">
import { vCopyFullText } from '@/directives/copyFullText'
import ResourceCreateButton from '@/components/ResourceCreateButton.vue'
import type { CreatedResource } from '@/types/resourceCreation'
import { ownsProjectApplication } from '@/utils/applicationProject'
import { computed, onActivated, onBeforeUnmount, onDeactivated, onMounted, ref, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { message, Modal } from 'ant-design-vue'
import { Copy, GitBranch, Link2, RefreshCw, Search } from 'lucide-vue-next'
import client from '@/api/client'
import { apiErrorMessage } from '@/api/resources'
import PageToolbar from '@/components/PageToolbar.vue'
import ResourceDetailDrawer from '@/components/ResourceDetailDrawer.vue'
import ResourceRowActions from '@/components/ResourceRowActions.vue'
import { useResourceList } from '@/utils/resourceList'
import EdoPagination from '@/components/EdoPagination.vue'
import { idBatches, pageRows } from '@/utils/pagination'
import { useI18n } from 'vue-i18n'
import DeliveryDefaultsDrawer from '@/components/DeliveryDefaultsDrawer.vue'
import { oneDeliveryTask } from '@/api/delivery'
import WorkflowPresetModal from '@/components/WorkflowPresetModal.vue'
import { useAuthStore } from '@/stores/auth'
import { subscribeDeliveryEvents, type DeliveryScope } from '@/utils/deliveryEvents'
import type { WorkflowCatalogEntry } from '@/types/pipeline'
import { pipelineTaskCount } from '@/utils/pipelineRunProgress'

type Application = { id: string; name: string; project_id: string; owner_project_id?: string; is_shared?: boolean }
type LatestCommit = { row_id: number; project_id: string; application_id: string; workflow_id: string; commit_message?: string }
type Row = WorkflowCatalogEntry & { resource_id: string; workflowIDs: string[]; applications: Map<string, string>; aliases: string[]; latest?: LatestCommit }
const latestCommits = ref(new Map<string, LatestCommit>())
const commitError = ref('')
const { t } = useI18n(),
  route = useRoute(),
  router = useRouter(),
  auth = useAuthStore()
const entries = ref<WorkflowCatalogEntry[]>([]),
  search = ref('')
const loading = ref(false),
  error = ref(''),
  busyID = ref(''),
  presetOpen = ref(false)
const defaultsOpen = ref(false),
  defaultWorkflowID = ref('')
const selectedProject = ref(readProject())
let revision = 0,
  disposed = false,
  mounted = false
let controller: AbortController | undefined,
  mutation: AbortController | undefined
let confirmation: ReturnType<typeof Modal.confirm> | undefined
let unsubscribe: (() => void) | undefined,
  refreshTimer: ReturnType<typeof setTimeout> | undefined
let suspended = false, catalogDirty = false, commitsDirty = false, commitsLoading = false
function readProject() {
  return typeof localStorage === 'undefined'
    ? ''
    : localStorage.getItem('edo.project') || ''
}
function identity() {
  return JSON.stringify([
    auth.user?.id,
    auth.user?.department_id,
    auth.user?.project_id,
    auth.user?.is_superuser,
    auth.authorizationReady,
    [...(auth.user?.permissions || [])].sort(),
    readProject(),
  ])
}
const canRead = computed(
  () =>
    !disposed &&
    !!selectedProject.value &&
    selectedProject.value === auth.user?.project_id &&
    auth.authorizationReady !== false &&
    auth.canAny(['workflow.read']),
)
function allowed(code: string) {
  return (
    canRead.value &&
    readProject() === auth.user?.project_id &&
    auth.canAny([code])
  )
}
const canCreate = computed(() => allowed('workflow.create')),
  canUpdate = computed(() => allowed('workflow.update')),
  canDelete = computed(() => allowed('workflow.delete')),
  canExecute = computed(() => allowed('workflow.execute'))
const canDefaults = computed(
  () => canRead.value && auth.canAny(['deployment_plan.read']),
)
const templates = computed(() =>
  entries.value.filter((item) => item.kind === 'template'),
)
const rows = computed<Row[]>(() => {
  // 先按可见定义建索引，关联只认同项目 ID。缺少定义时仍保留可访问的应用记录。
  const definitions = new Map(templates.value.map(item => [item.id, item]))
  const grouped = new Map<string, Row>()
  for (const item of entries.value) {
    const linked = item.workflow_template_id && definitions.get(item.workflow_template_id)
    const definition = linked && linked.project_id === item.project_id ? linked : item
    const key = `${definition.kind}:${definition.id}`
    let row = grouped.get(key)
    if (!row) {
      row = { ...definition, resource_id: definition.id, id: key, workflowIDs: [], applications: new Map(), aliases: [] }
      grouped.set(key, row)
    }
    if (item.kind === 'application' && item.application_id) {
      row.workflowIDs.push(item.id)
      row.applications.set(item.application_id, item.application_name || '应用不可用')
      if (item.name !== row.name) row.aliases.push(item.name)
      const run = latestCommits.value.get(`${item.application_id}:${item.id}`)
      if (run && (!row.latest || run.row_id > row.latest.row_id)) row.latest = run
    }
  }
  return [...grouped.values()]
})
const filteredRows = computed(() => {
  const value = search.value.trim().toLowerCase()
  return rows.value.filter(item =>
    !value || [item.name, item.description, ...item.aliases, ...item.applications.values()]
      .some(field => field?.toLowerCase().includes(value)),
  )
})
const {
  detailOpen,
  selected,
  pagination,
  openDetails: revealDetails,
  changePage,
} = useResourceList(() => filteredRows.value, undefined, 'pipeline-plans')
const pagedRows = computed(() => pageRows(filteredRows.value, pagination.value))
const columns = [
  { title: '流水线', key: 'name', width: 280 },
  { title: '关联应用', key: 'application', width: 295 },
  { title: '状态', key: 'status', width: 90 },
  { title: '流程规模', key: 'scale', width: 150 },
  { title: '更新时间', key: 'updated_at', width: 180 },
  { title: '操作', key: 'actions', fixed: 'right' as const, width: 260 },
]
const narrowScreen = typeof window === 'undefined' ? undefined : window.matchMedia?.('(max-width: 680px)')
const compact = ref(!!narrowScreen?.matches)
const applicationLimit = computed(() => compact.value ? 2 : 4)
function visibleApplications(applications: Row['applications']) {
  const limit = applicationLimit.value
  const names = [...applications]
  const query = search.value.trim().toLowerCase()
  if (!query || names.length <= limit) return names.slice(0, limit)
  // 搜索时优先展示命中的应用，保留详情和编辑使用的完整关联顺序。
  const matches: typeof names = []
  const others: typeof names = []
  for (const entry of names) {
    if (entry[1].toLowerCase().includes(query)) matches.push(entry)
    else others.push(entry)
  }
  return [...matches, ...others].slice(0, limit)
}
function updateLayout() {
  compact.value = !!narrowScreen?.matches
}
const tableColumns = computed(() => compact.value
  ? [{ title: '流水线', key: 'name' }, { title: '操作', key: 'actions', width: 138 }]
  : columns)
const linking = ref<Row>()
const linkChoices = ref<Application[]>([])
const linkTargets = ref<string[]>([])
const linkLoading = ref(false)
const linkError = ref('')
let linkRequest: AbortController | undefined
function canLink(row: Row) {
  return allowed('workflow.create') && allowed('application.read') &&
    (row.kind === 'template' || (!row.workflow_template_id && allowed('workflow.update')))
}
function linkBlock(row: Row) {
  if (!row.is_active) return '请先启用流水线'
  if (row.stages.some(stage => stage.tasks.some(task => task.type === 'register_domain')))
    return '包含域名注册任务，无法直接关联其他应用'
  return ''
}
function cancelLink() {
  linkRequest?.abort()
  linking.value = undefined
  linkTargets.value = []
  linkChoices.value = []
  linkLoading.value = false
  linkError.value = ''
}
async function openLink(row: Row) {
  const value = currentRow(row)
  if (!value || busyID.value || !canLink(value) || linkBlock(value)) return
  cancelLink()
  linking.value = value
  linkLoading.value = true
  const context = identity()
  linkRequest = new AbortController()
  const { signal } = linkRequest
  try {
    const { data } = await client.get<{ applications: Application[] }>('/applications', options(context, signal))
    if (!current(context) || signal.aborted) return
    linkChoices.value = (data.applications || []).filter(app =>
      ownsProjectApplication(app, value.project_id) && !value.applications.has(app.id),
    )
  } catch (cause) {
    if (!signal.aborted && current(context)) linkError.value = apiErrorMessage(cause)
  } finally {
    if (!signal.aborted && current(context)) linkLoading.value = false
  }
}
function applicationCreated(item: CreatedResource) {
  const row = linking.value && currentRow(linking.value)
  if (!row || !canLink(row) || linkBlock(row) || !ownsProjectApplication(item, row.project_id) || row.applications.has(item.id)) return
  linkChoices.value = [item, ...linkChoices.value.filter(app => app.id !== item.id)]
  linkTargets.value = [...new Set([...linkTargets.value, item.id])]
}
async function associate() {
  if (!linking.value || busyID.value || linkLoading.value || !linkTargets.value.length || linkTargets.value.length > 100) return
  const row = currentRow(linking.value)
  const ids = [...new Set(linkTargets.value)]
  if (!row || !canLink(row) || linkBlock(row) || ids.some(id => row.applications.has(id) || !linkChoices.value.some(app => app.id === id))) {
    linkError.value = '流水线或关联应用已变化，请重新选择'
    return
  }
  const context = identity()
  mutation?.abort()
  mutation = new AbortController()
  const { signal } = mutation
  busyID.value = row.id
  try {
    await client.post(`/workflows/${encodeURIComponent(row.resource_id)}/applications`, {
      revision: row.revision,
      source_application_id: row.application_id,
      application_ids: ids,
    }, options(context, signal))
    if (!current(context) || signal.aborted) return
    cancelLink()
    message.success(`已关联 ${ids.length} 个应用`)
    await refresh()
  } catch (cause) {
    if (!signal.aborted && current(context)) linkError.value = apiErrorMessage(cause)
  } finally {
    if (current(context)) busyID.value = ''
  }
}
function current(context: string) {
  return (
    canRead.value &&
    identity() === context &&
    readProject() === selectedProject.value
  )
}
function options(context: string, signal: AbortSignal) {
  if (!current(context)) throw new Error('项目范围已变化')
  return { signal, headers: { 'X-EDO-Project-ID': selectedProject.value } }
}
function currentRow(row: Row) {
  return rows.value.find(
    (item) => item.id === row.id && item.revision === row.revision,
  )
}
function path(row: Row) {
  return row.kind === 'template'
    ? `/workflow-templates/${encodeURIComponent(row.resource_id)}`
    : `/applications/${encodeURIComponent(row.application_id || '')}/workflows/${encodeURIComponent(row.resource_id)}`
}
function editorLocation(row: Row) {
  return {
    path: '/pipeline-plans/editor',
    query:
      row.kind === 'template'
        ? { template: row.resource_id }
        : { application: row.application_id, workflow: row.resource_id },
  }
}
function edit(row: Row) {
  const value = currentRow(row)
  if (value && allowed('workflow.update'))
    void router.push(editorLocation(value))
}
function openDetails(row: Row) {
  const value = currentRow(row)
  if (value && allowed('workflow.read')) revealDetails(value)
}
function formatTime(value: string) {
  return value
    ? new Date(value).toLocaleString('zh-CN', { hour12: false })
    : '—'
}
function copyName(name: string) {
  const now = new Date()
  return `${name} 副本 ${now.toLocaleString('zh-CN', { hour12: false })}`
}
function clear() {
  cancelLink()
  entries.value = []
  latestCommits.value.clear()
  commitError.value = ''
  detailOpen.value = false
  presetOpen.value = false
  defaultsOpen.value = false
  defaultWorkflowID.value = ''
  confirmation?.destroy()
  confirmation = undefined
}
async function refreshCommits(context: string, request: number, signal: AbortSignal) {
  if (!allowed('pipeline_run.read')) return
  const visible = catalogScope().workflows ?? []
  if (!visible.length) {
    latestCommits.value.clear()
    commitError.value = ''
    return
  }
  const active = () => !signal.aborted && request === revision && current(context) && allowed('pipeline_run.read')
  commitsLoading = true
  try {
    const index = new Map<string, LatestCommit>()
    for (const ids of idBatches(visible)) {
      const { data } = await client.get<{ pipeline_runs: LatestCommit[] }>('/pipeline-runs/latest-by-workflow', {
        ...options(context, signal), params: { view: 'commits', ids: ids.join(',') },
      })
      if (!active() || document.hidden || commitsDirty || catalogDirty) return
      for (const run of data.pipeline_runs || []) {
        if (run.project_id === selectedProject.value && ids.includes(run.workflow_id))
          index.set(`${run.application_id}:${run.workflow_id}`, run)
      }
    }
    latestCommits.value = index
    commitError.value = ''
  } catch (cause) {
    if (!active()) return
    latestCommits.value.clear()
    commitError.value = apiErrorMessage(cause)
  } finally {
    if (request === revision) {
      commitsLoading = false
      flushRefresh()
    }
  }
}
async function refresh() {
  if (suspended || !canRead.value || readProject() !== selectedProject.value) return
  cancelRefresh()
  const context = identity(),
    request = ++revision
  controller?.abort()
  controller = new AbortController()
  const signal = controller.signal
  commitsLoading = false
  loading.value = true
  error.value = ''
  try {
    const { data } = await client.get<{ workflows: WorkflowCatalogEntry[] }>(
      '/workflows',
      options(context, signal),
    )
    if (!signal.aborted && request === revision && current(context)) {
      entries.value = (data.workflows || []).filter(item => item.project_id === selectedProject.value)
      commitsDirty = true
    }
  } catch (cause) {
    if (!signal.aborted && request === revision && current(context)) {
      clear()
      error.value = apiErrorMessage(cause)
    }
  } finally {
    if (request === revision && current(context)) {
      loading.value = false
      flushRefresh()
    }
  }
}
function openDefaults(id = '') {
  if (!canDefaults.value || !allowed('workflow.read')) return
  if (id) {
    const template = templates.value.find((item) => item.id === id)
    if (
      !template?.is_active ||
      !oneDeliveryTask(template) ||
      !allowed('workflow.update') ||
      !auth.canAny(['deployment_plan.update'])
    )
      return
  }
  defaultWorkflowID.value = id
  defaultsOpen.value = true
}
async function setActive(row: Row, active: boolean) {
  const item = currentRow(row)
  if (!item || busyID.value || !allowed('workflow.update')) return
  if (item.kind === 'application' && item.workflow_template_id) return
  const context = identity()
  mutation?.abort()
  mutation = new AbortController()
  const signal = mutation.signal
  busyID.value = item.id
  try {
    await client.put(
      path(item),
      {
        name: item.name,
        ...(item.kind === 'template' ? { description: item.description } : {}),
        revision: item.revision,
        activate: active,
        schema_version: 1,
        source: item.source,
        stages: item.stages,
      },
      options(context, signal),
    )
    if (!signal.aborted && current(context)) {
      message.success(active ? '流水线已启用' : '流水线已停用')
      await refresh()
    }
  } catch (cause) {
    if (!signal.aborted && current(context))
      message.error(apiErrorMessage(cause))
  } finally {
    if (current(context)) busyID.value = ''
  }
}
async function duplicate(row: Row) {
  const item = currentRow(row)
  if (
    !item ||
    item.kind !== 'template' ||
    busyID.value ||
    !allowed('workflow.create')
  )
    return
  const context = identity()
  mutation?.abort()
  mutation = new AbortController()
  const signal = mutation.signal
  busyID.value = item.id
  try {
    const { data } = await client.post<{ workflow_template: { id: string } }>(
      '/workflow-templates',
      {
        name: copyName(item.name),
        description: item.description,
        revision: 0,
        activate: false,
        schema_version: 1,
        source: item.source,
        stages: item.stages,
      },
      options(context, signal),
    )
    if (!signal.aborted && current(context)) {
      message.success('已复制为新的草稿')
      await router.push({
        path: '/pipeline-plans/editor',
        query: { template: data.workflow_template.id },
      })
    }
  } catch (cause) {
    if (!signal.aborted && current(context))
      message.error(apiErrorMessage(cause))
  } finally {
    if (current(context)) busyID.value = ''
  }
}
function remove(row: Row) {
  const item = currentRow(row)
  if (!item || busyID.value || !allowed('workflow.delete')) return
  if (item.kind === 'template' && item.application_count > 0) {
    message.error('请先在应用中解除这条流水线的关联')
    return
  }
  const context = identity()
  let pending = false
  confirmation = Modal.confirm({
    title: `删除“${item.name}”？`,
    content: item.kind === 'application'
      ? '删除后无法恢复，该流水线注册的域名和网关路由将释放。历史运行记录保留。'
      : '删除后无法恢复，历史运行记录仍保留。',
    okText: '删除',
    okType: 'danger',
    cancelText: '取消',
    async onOk() {
      if (
        pending ||
        !current(context) ||
        !allowed('workflow.delete') ||
        !currentRow(item)
      )
        return
      pending = true
      mutation?.abort()
      mutation = new AbortController()
      const signal = mutation.signal
      busyID.value = item.id
      try {
        await client.delete(path(item), options(context, signal))
        if (!signal.aborted && current(context)) {
          message.success('流水线已删除')
          await refresh()
        }
      } catch (cause) {
        if (!signal.aborted && current(context)) {
          message.error(apiErrorMessage(cause))
          throw cause
        }
      } finally {
        if (current(context)) busyID.value = ''
        pending = false
      }
    },
  })
}
function cancelRefresh() {
  clearTimeout(refreshTimer)
  refreshTimer = undefined
  catalogDirty = commitsDirty = false
}
function flushRefresh() {
  if (refreshTimer || !canRead.value || suspended || document.hidden) return
  if (catalogDirty) {
    if (!loading.value) void refresh()
  } else if (commitsDirty && !loading.value && !commitsLoading && controller) {
    commitsDirty = false
    void refreshCommits(identity(), revision, controller.signal)
  }
}
function scheduleRefresh(catalog: boolean) {
  if (!canRead.value || suspended) return
  if (catalog) catalogDirty = true
  else commitsDirty = true
  if (!document.hidden && !refreshTimer) refreshTimer = setTimeout(() => {
    refreshTimer = undefined
    flushRefresh()
  }, 200)
}
function visibility() {
  if (!document.hidden) flushRefresh()
}
function catalogScope(): DeliveryScope {
  if (!canRead.value || suspended) return {}
  // 一行模板可能汇总多条应用流水线。运行事件使用关联记录的 ID，不使用表格行键。
  const visible = new Set(pagedRows.value)
  if (detailOpen.value && selected.value) visible.add(selected.value)
  const items = [...visible]
  const workflows = [...new Set(items.flatMap(row => row.workflowIDs))]
  const scope: DeliveryScope = {
    workflows,
    workflow_templates: items.filter(row => row.kind === 'template').map(row => row.resource_id),
  }
  if (allowed('application.read')) scope.applications = [...new Set(items.flatMap(row => [...row.applications.keys()]))]
  if (allowed('pipeline_run.read') && workflows.length) scope.pipeline_runs = workflows.map(id => 'workflow:' + id)
  return scope
}
function connect() {
  unsubscribe?.()
  unsubscribe = undefined
  if (!mounted || !canRead.value || suspended) return
  unsubscribe = subscribeDeliveryEvents({
    scope: catalogScope,
    initial: () => { if (document.hidden) catalogDirty = true; else void refresh() },
    event: (event) => {
      if (event.type === 'resync' || event.resources?.some(resource =>
        ['applications', 'workflows', 'workflow_templates'].includes(resource))) scheduleRefresh(true)
      else if (event.resources?.includes('pipeline_runs') && allowed('pipeline_run.read')) scheduleRefresh(false)
    },
    state() {},
  })
}
function reset() {
  revision++
  controller?.abort()
  mutation?.abort()
  cancelRefresh()
  commitsLoading = false
  clear()
  loading.value = false
  busyID.value = ''
  error.value = ''
  search.value = ''
  selectedProject.value = readProject()
  connect()
}
function projectChanged(event: Event) {
  if (
    event.type === 'storage' &&
    (event as StorageEvent).key !== null &&
    (event as StorageEvent).key !== 'edo.project'
  )
    return
  reset()
}
watch(identity, reset, { flush: 'sync' })
watch(search, () => changePage({ current: 1 }))
watch([search, pagination], () => {
  if (unsubscribe && entries.value.length) scheduleRefresh(false)
})
onMounted(async () => {
  mounted = true
  narrowScreen?.addEventListener('change', updateLayout)
  window.addEventListener('storage', projectChanged)
  window.addEventListener('edo:projects-changed', projectChanged)
  document.addEventListener('visibilitychange', visibility)
  if (route.query.application || route.query.template) {
    await router.replace({ path: '/pipeline-plans/editor', query: route.query })
    return
  }
  connect()
  if (route.query.create === '1' && canCreate.value) {
    presetOpen.value = true
    await router.replace({ path: '/pipeline-plans' })
  }
})
onDeactivated(() => {
  suspended = true
  cancelRefresh()
  unsubscribe?.()
  unsubscribe = undefined
  controller?.abort()
})
onActivated(() => { if (suspended) { suspended = false; connect() } })
onBeforeUnmount(() => {
  disposed = true
  narrowScreen?.removeEventListener('change', updateLayout)
  revision++
  controller?.abort()
  mutation?.abort()
  cancelRefresh()
  unsubscribe?.()
  clear()
  window.removeEventListener('storage', projectChanged)
  window.removeEventListener('edo:projects-changed', projectChanged)
  document.removeEventListener('visibilitychange', visibility)
})
async function openCreatedTemplate(
  result: import('@/types/pipeline').WorkflowTemplateResponse,
) {
  if (allowed('workflow.create'))
    await router.push({
      path: '/pipeline-plans/editor',
      query: { template: result.workflow_template.id },
    })
}
</script>

<template>
  <section class="pipeline-plan-page">


    <a-alert
      v-if="!canRead"
      type="warning"
      show-icon
      message="请先选择有流水线查看权限的项目。"
    />
    <a-alert v-if="error" type="error" show-icon :message="error" />
    <div v-if="canRead" class="vben-card pipeline-plan-card">
      <PageToolbar>
        <template #filters>
          <a-input v-model:value="search" allow-clear aria-label="搜索流水线或应用"
            class="pipeline-search" placeholder="流水线名称、说明或应用">
            <template #prefix><Search :size="15" /></template>
          </a-input>
        </template>
        <span v-if="commitError" role="status" :title="commitError">提交说明读取失败</span>
        <a-button :loading="loading" :disabled="!canRead" @click="refresh"><RefreshCw :size="15" />刷新</a-button>
        <a-button v-if="canDefaults" @click="openDefaults()">{{ t('delivery.defaults') }}</a-button>
        <a-button data-kit-id="pipeline-create" v-if="canCreate" type="primary" @click="presetOpen = true">新建流水线</a-button>
      </PageToolbar>
      <a-table
        :columns="tableColumns"
        :data-source="pagedRows"
        :loading="loading"
        :pagination="false"
        class="resource-list-table"
        table-layout="fixed"
        :scroll="{ x: compact ? '100%' : 1255 }"
        row-key="id"
      >
        <template #bodyCell="{ column, record }">
          <template v-if="column.key === 'name' || column.key === 'application'">
            <div v-if="column.key === 'name'" class="plan-name-cell">
              <span v-if="!compact" class="plan-icon"><GitBranch :size="17" /></span>
              <div>
                <button class="resource-name" :title="record.name" @click="openDetails(record)">{{ record.name }}</button>
                <small v-if="compact">{{ record.is_active ? '已启用' : '草稿' }}</small>
                <small v-if="record.latest?.commit_message">
                  <span v-if="record.applications.size > 1" class="edo-tag">{{ record.applications.get(record.latest.application_id) }}</span>
                  <span v-copy-full-text :title="record.latest.commit_message">{{ record.latest.commit_message }}</span>
                </small>
                <small v-else-if="!compact && record.description">{{ record.description }}</small>
              </div>
            </div>
            <template v-if="compact || column.key === 'application'">
              <button v-if="record.applications.size" type="button" class="pipeline-apps"
                :title="[...record.applications.values()].join('、')" @click="openDetails(record)">
                <span class="edo-meta">
                  <span v-for="[id, name] in visibleApplications(record.applications)" :key="id" class="edo-tag" :title="name">
                    <span>{{ name }}</span>
                  </span>
                </span>
                <span v-if="record.applications.size > applicationLimit" class="edo-tag" data-tone="info"
                  :aria-label="`另有 ${record.applications.size - applicationLimit} 个应用，查看全部关联应用`"
                >+{{ record.applications.size - applicationLimit }}</span>
              </button>
              <span v-else class="pipeline-unlinked">未关联</span>
            </template>
          </template>
          <template v-else-if="column.key === 'status'">
            <a-tag :color="record.is_active ? 'success' : 'default'">{{
              record.is_active ? '已启用' : '草稿'
            }}</a-tag>
          </template>
          <template v-else-if="column.key === 'scale'"
            >阶段：{{ record.stages.length }}；任务：{{ pipelineTaskCount(record) }}</template
          >
          <template v-else-if="column.key === 'updated_at'">{{
            formatTime(record.updated_at)
          }}</template>
          <template v-else-if="column.key === 'actions'">
            <ResourceRowActions
              :more="
                compact ||
                canUpdate ||
                canDelete ||
                (canCreate && record.kind === 'template')
              "
              :loading="busyID === record.id"
            >
              <a-button v-if="!compact" size="small" @click="openDetails(record)">{{
                t('resourceList.details')
              }}</a-button>
              <a-button v-if="!compact && canUpdate" size="small" @click="edit(record)">{{
                t('planList.edit')
              }}</a-button>
              <a-tooltip v-if="canLink(record)" :title="linkBlock(record)">
                <a-button size="small" :disabled="!!linkBlock(record) || !!busyID" @click="openLink(record)">关联应用</a-button>
              </a-tooltip>
              <template #more>
                <a-menu-item v-if="compact" @click="openDetails(record)">{{ t('resourceList.details') }}</a-menu-item>
                <a-menu-item v-if="compact && canUpdate" @click="edit(record)">{{ t('planList.edit') }}</a-menu-item>
                <a-menu-item
                  v-if="
                    record.kind === 'template' &&
                    canDefaults &&
                    canUpdate &&
                    auth.canAny(['deployment_plan.update']) &&
                    record.is_active
                  "
                  :disabled="!oneDeliveryTask(record)"
                  :title="
                    !oneDeliveryTask(record)
                      ? t('delivery.workflowRequirement')
                      : undefined
                  "
                  @click="openDefaults(record.resource_id)"
                  >{{ t('delivery.setDefault') }}</a-menu-item
                >
                <a-menu-item
                  v-if="canCreate && record.kind === 'template'"
                  @click="duplicate(record)"
                  ><Copy :size="14" />复制</a-menu-item
                >
                <a-menu-item
                  v-if="
                    canUpdate &&
                    (record.kind === 'template' || !record.workflow_template_id)
                  "
                  @click="setActive(record, !record.is_active)"
                  >{{
                    record.is_active
                      ? t('planList.disable')
                      : t('planList.enable')
                  }}</a-menu-item
                >
                <a-menu-divider v-if="canDelete" />
                <a-menu-item v-if="canDelete" danger @click="remove(record)">{{
                  t('planList.remove')
                }}</a-menu-item>
              </template>
            </ResourceRowActions>
          </template>
        </template>
        <template #emptyText>
          <a-empty
            :description="
              search ? '没有匹配的流水线' : '还没有流水线'
            "
          >
            <a-button v-if="canCreate" type="primary" @click="presetOpen = true"
              >创建第一条流水线</a-button
            >
          </a-empty>
        </template>
      </a-table>
      <EdoPagination :current="pagination.current" :page-size="pagination.pageSize" :total="filteredRows.length"
        @change="(current, pageSize) => changePage({ current, pageSize })" />
    </div>
    <a-modal :open="!!linking" :width="480" :confirm-loading="!!busyID"
      :closable="!busyID" :mask-closable="!busyID" :keyboard="!busyID"
      :cancel-button-props="{ disabled: !!busyID }"
      :ok-button-props="{ disabled: linkLoading || !linkTargets.length || linkTargets.length > 100 }"
      ok-text="确认关联" cancel-text="取消" @cancel="cancelLink" @ok="associate">
      <template #title>
        <span class="edo-meta">关联应用<span class="edo-tag"><Link2 :size="14" />{{ linking?.name }}</span></span>
      </template>
      <div class="edo-resource-picker">
      <a-select v-model:value="linkTargets" mode="multiple" option-filter-prop="label"
        aria-label="选择应用" placeholder="选择应用" :loading="linkLoading" :disabled="!!busyID || linkLoading"
        :options="linkChoices.map(app => ({ value: app.id, label: app.name }))"
        :not-found-content="linkLoading ? '加载中' : '暂无匹配的应用'" style="width:100%" />
      <ResourceCreateButton resource="applications" :disabled="!linking||!canLink(linking)||!!busyID" :busy="linkLoading||linkTargets.length>=100" :context="linking?.id" @created="applicationCreated"/>
      </div>
      <p v-if="linkError || linkTargets.length > 100" role="alert" class="pipeline-link-error">
        {{ linkTargets.length > 100 ? '每次最多关联 100 个应用' : linkError }}
      </p>
      <p v-else-if="!linkLoading && !linkChoices.length" class="pipeline-unlinked">暂无可关联的应用</p>
    </a-modal>
    <ResourceDetailDrawer v-model:open="detailOpen" :title="selected?.name">
      <template #actions
        ><a-tag
          v-if="selected"
          :color="selected.is_active ? 'success' : 'default'"
          >{{ selected.is_active ? t('planList.enabled') : '草稿' }}</a-tag
        ><a-button
          v-if="selected && canUpdate"
          size="small"
          @click="edit(selected)"
          >{{ t('planList.edit') }}</a-button
        ></template
      >
      <section v-if="selected" class="resource-detail-section">
        <h4>{{ t('resourceList.basic') }}</h4>
        <dl class="resource-facts">
          <div>
            <dt>{{ t('resourceList.name') }}</dt>
            <dd>{{ selected.name }}</dd>
          </div>
          <div>
            <dt>阶段 / 任务</dt>
            <dd>
              {{ selected.stages.length }} / {{ pipelineTaskCount(selected) }}
            </dd>
          </div>
          <div class="resource-facts-wide">
            <dt>关联应用（{{ selected.applications.size }}）</dt>
            <dd v-if="selected.applications.size" class="edo-meta">
              <span v-for="[id, name] in selected.applications" :key="id" class="edo-tag">{{ name }}</span>
            </dd>
            <dd v-else>未关联</dd>
          </div>
          <div>
            <dt>{{ t('resourceList.updated') }}</dt>
            <dd>{{ formatTime(selected.updated_at) }}</dd>
          </div>
          <div class="resource-facts-wide">
            <dt>{{ t('resourceList.description') }}</dt>
            <dd>{{ selected.description || '—' }}</dd>
          </div>
        </dl>
      </section>
      <section v-if="selected" class="resource-detail-section">
        <h4>执行顺序</h4>
        <div class="pipeline-detail-stage">
          <strong>{{ t('pipelineRunGraph.trigger') }}</strong
          ><span>{{ selected.source.name || '应用入口' }}</span>
        </div>
        <div
          v-for="(stage, index) in selected.stages"
          :key="stage.id"
          class="pipeline-detail-stage"
        >
          <strong>{{ index + 1 }}. {{ stage.name }}</strong>
          <div class="resource-inline-tags">
            <a-tag v-for="task in stage.tasks" :key="task.id">{{
              task.name
            }}</a-tag>
          </div>
        </div>
      </section>
    </ResourceDetailDrawer>
    <WorkflowPresetModal
      v-model:open="presetOpen"
      :can-create="canCreate"
      :can-execute="canExecute"
      @created="openCreatedTemplate"
    />
    <DeliveryDefaultsDrawer
      v-model:open="defaultsOpen"
      :workflow-id="defaultWorkflowID"
    />
  </section>
</template>

<style scoped>
.pipeline-search {
  width: min(100%, 340px);
}
.pipeline-apps {
  display: inline-flex;
  align-items: center;
  max-width: 100%;
  gap: 6px;
  padding: 0;
  border: none;
  background: transparent;
  cursor: pointer;
}
.pipeline-apps > .edo-tag {
  flex: none;
}
.pipeline-apps .edo-meta:has(> :nth-child(3)) > .edo-tag {
  max-width: calc((100% - var(--edo-tabs-item-gap, 6px)) / 2);
}
.pipeline-apps:is(:hover, :focus-visible) .edo-meta .edo-tag {
  color: var(--edo-primary);
  background: var(--edo-primary-soft);
}
.plan-name-cell + .pipeline-apps {
  margin-top: 4px;
}
.pipeline-unlinked {
  color: var(--edo-muted);
}
.pipeline-link-error {
  color: var(--edo-danger);
}
.pipeline-plan-card {
  overflow: hidden;
}
.pipeline-plan-card :deep(.ant-table-wrapper),
.pipeline-plan-card :deep(.ant-table) {
  border-radius: inherit;
}
.plan-name-cell {
  display: flex;
  min-width: 240px;
  align-items: center;
  gap: 11px;
}
.plan-name-cell > div {
  min-width: 0;
}
.plan-name-cell .resource-name,
.plan-name-cell small:not(.edo-meta) {
  display: block;
  max-width: 100%;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.plan-name-cell small {
  margin-top: 2px;
  color: var(--edo-muted);
  font-size: 12px;
}
.plan-icon {
  display: grid;
  width: 34px;
  height: 34px;
  flex: 0 0 34px;
  place-items: center;
  border-radius: 8px;
  color: var(--edo-primary);
  background: var(--edo-primary-soft);
}
:deep(.ant-btn svg),
:deep(.ant-menu-item svg) {
  margin-right: 5px;
  vertical-align: -2px;
}
.pipeline-detail-stage {
  display: grid;
  grid-template-columns: 180px minmax(0, 1fr);
  gap: 16px;
  align-items: center;
  min-height: 52px;
  padding: 10px 0;
  border-bottom: 1px solid var(--edo-border);
  font-size: 13px;
}
.plan-icon {
  width: 26px;
  height: 26px;
  flex-basis: 26px;
  border-radius: 5px;
}
.plan-name-cell {
  min-width: 0;
}
</style>
