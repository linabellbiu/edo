<script setup lang="ts">
import { computed, nextTick, onActivated, onBeforeUnmount, onDeactivated, onMounted, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { RefreshCw } from 'lucide-vue-next'
import client from '@/api/client'
import { vCopyFullText } from '@/directives/copyFullText'
import { apiErrorMessage } from '@/api/resources'
import { useAuthStore } from '@/stores/auth'
import { subscribeDeliveryEvents } from '@/utils/deliveryEvents'
import { formatGitReference } from '@/utils/gitReference'
import { formatDateTime } from '@/utils/time'
import type { ApplicationWorkflowRunRecord as Run, PipelineRunGraphNode } from '@/types/pipeline'
import ApplicationWorkflowRunRow from './ApplicationWorkflowRunRow.vue'
import PipelineTaskHistory from './PipelineTaskHistory.vue'

const props = defineProps<{ applicationId: string; workflowId: string; scopeKey: string; workflowName?: string; initialHistory?: boolean; pauseEvents?: boolean; eventInterval?: number | null }>()
const emit = defineEmits<{ logs: [run: Run]; 'task-logs': [run: Run, node: Pick<PipelineRunGraphNode, 'id' | 'name'>] }>()
const auth = useAuthStore()
const { t } = useI18n()
const allowed = computed(() => !!props.applicationId && !!props.workflowId && auth.authorizationState === 'ready' && auth.canAny(['pipeline_run.read']))
const historyExpanded = ref(false)
const selectedRun = ref<Run>()
const detailHeading = ref<HTMLElement>()
let historyTrigger: HTMLElement | undefined, detailTrigger: HTMLElement | undefined
let historyOpenedScope = ''
const identity = () => JSON.stringify([props.applicationId, props.workflowId, props.scopeKey])

function toggleHistory(event: MouseEvent) {
  if (!allowed.value) return
  if (historyExpanded.value) {
    historyExpanded.value = false
    return
  }
  historyTrigger = event.currentTarget as HTMLElement
  historyOpenedScope = identity()
  historyExpanded.value = true
}
defineExpose({ toggleHistory, historyExpanded, refresh })

async function collapseHistory() {
  const trigger = historyTrigger, scope = historyOpenedScope
  historyExpanded.value = false
  await nextTick()
  if (!disposed && !historyExpanded.value && allowed.value && scope === identity() && trigger?.isConnected) {
    trigger.focus({ preventScroll: true })
  }
}

async function openDetails(run: Run, event: MouseEvent) {
  if (!allowed.value || !historyExpanded.value) return
  const record = history.value.find(record => record.id === run.id)
  if (!record) return
  detailTrigger = event.currentTarget as HTMLElement
  selectedRun.value = record
  await nextTick()
  detailHeading.value?.focus()
}

async function backToHistory() {
  const trigger = detailTrigger
  selectedRun.value = undefined
  detailTrigger = undefined
  await nextTick()
  if (allowed.value && historyExpanded.value && !selectedRun.value && trigger?.isConnected) {
    trigger.focus({ preventScroll: true })
  }
}

type RunGroup = 'active' | 'finished'
const active = ref<Run[]>([]), history = ref<Run[]>([])
const activeExpanded = ref(false)
const inlineLimit = 2
const visibleRuns = computed(() => activeExpanded.value ? active.value : active.value.slice(0, inlineLimit))
const loading = ref(false), historyLoading = ref(false), historyLoaded = ref(false)
const error = ref(''), historyError = ref('')
const finished = new Set(['succeeded', 'failed', 'canceled', 'skipped'])
const historyPageSize = 10
const historyPage = ref(0), historyTotal = ref(0)
const hasMore = computed(() => history.value.length < historyTotal.value && historyPage.value * historyPageSize < historyTotal.value)
let failedPage = 0, loadingPage = 0, refreshAfterPage = false, moreAfterRefresh = false
const pending = new Map<RunGroup, AbortController>()
let completedIDs = new Set<string>()
let disposed = false, mounted = false, suspended = false
let refreshTimer: ReturnType<typeof setTimeout> | undefined
let refreshActiveAfterRead = false, refreshOnVisible = false
let unsubscribe: (() => void) | undefined

function cancel(group: RunGroup) {
  pending.get(group)?.abort()
  pending.delete(group)
  if (group === 'active') {
    loading.value = false
    refreshActiveAfterRead = false
  }
  else {
    historyLoading.value = false
    loadingPage = 0
    refreshAfterPage = moreAfterRefresh = false
  }
}

function applyHistory(records: Run[], page: number, total: number) {
  if (page === 1) {
    // 实时刷新只更新首页。新记录会把原来的分页边界向后推，保留重叠处以后的已读记录。
    const lastID = records.at(-1)?.id
    const overlap = historyPage.value > 1 && lastID ? history.value.findIndex(run => run.id === lastID) : -1
    if (overlap >= 0 && total >= historyTotal.value) {
      history.value = [...records, ...history.value.slice(overlap + 1)]
    } else {
      history.value = records
      historyPage.value = 1
    }
  } else {
    const seen = new Set(history.value.map(run => run.id))
    history.value.push(...records.filter(run => !seen.has(run.id)))
    historyPage.value = page
  }
  historyTotal.value = total
  historyLoaded.value = true
  completedIDs = new Set(history.value.map(run => run.id))
  active.value = active.value.filter(run => !completedIDs.has(run.id))
}

function loadMore() {
  if (historyError.value || !hasMore.value) return
  if (loadingPage === 1) moreAfterRefresh = true
  else if (!historyLoading.value) void load('finished', historyPage.value + 1)
}
function onHistoryScroll(event: Event) {
  const list = event.currentTarget as HTMLElement
  if (list.scrollTop > 0 && list.scrollHeight - list.scrollTop - list.clientHeight <= 40) loadMore()
}

async function load(group: RunGroup, page = 1) {
  if (!allowed.value || disposed || suspended || document.hidden || (group === 'finished' && !historyExpanded.value)) return
  if (group === 'finished' && loadingPage > 1) {
    // 翻页期间合并运行事件，避免刷新反复中断同一页。
    if (page === 1) refreshAfterPage = true
    return
  }
  cancel(group)
  const scope = identity()
  const controller = new AbortController()
  const requestLoading = group === 'active' ? loading : historyLoading
  const requestError = group === 'active' ? error : historyError
  pending.set(group, controller)
  if (group === 'finished') loadingPage = page
  requestLoading.value = true
  const current = () => !disposed && pending.get(group) === controller && scope === identity() &&
    allowed.value && (group === 'active' || historyExpanded.value)
  try {
    const params = { application_id: props.applicationId, workflow_id: props.workflowId, order: 'desc', status_group: group,
      ...(group === 'active' ? { limit: 200 } : { page, page_size: historyPageSize }) }
    const { data } = await client.get<{ pipeline_runs: Run[]; total: number }>('/pipeline-runs', { params, signal: controller.signal })
    if (!current()) return
    const seen = new Set<string>()
    const records = (data.pipeline_runs || []).filter(run => {
      if (run.application_id !== props.applicationId || run.workflow_id !== props.workflowId ||
        finished.has(run.status) !== (group === 'finished') || seen.has(run.id)) return false
      seen.add(run.id)
      return true
    })
    if (group === 'active') active.value = records.filter(run => !completedIDs.has(run.id))
    else {
      applyHistory(records.slice(0, historyPageSize), page, data.total)
      failedPage = 0
    }
    requestError.value = ''
  } catch (cause) {
    if (current()) {
      if (group === 'finished') failedPage = page
      requestError.value = apiErrorMessage(cause)
    }
  } finally {
    if (pending.get(group) === controller) {
      pending.delete(group)
      requestLoading.value = false
      if (group === 'active' && refreshActiveAfterRead) void load('active')
      if (group === 'finished') {
        loadingPage = 0
        const refresh = refreshAfterPage, more = moreAfterRefresh
        refreshAfterPage = moreAfterRefresh = false
        if (refresh && !failedPage) void load('finished')
        if (more) loadMore()
      }
    }
  }
}

function refresh() {
  clearTimeout(refreshTimer)
  refreshTimer = undefined
  refreshOnVisible = document.hidden
  void load('active')
  void load('finished')
}
function schedule(resync = false) {
  if (disposed || suspended || !allowed.value || props.pauseEvents) return
  if (document.hidden) { refreshOnVisible = true; return }
  if (refreshTimer && !resync) return
  clearTimeout(refreshTimer)
  refreshTimer = setTimeout(() => {
    refreshTimer = undefined
    if (document.hidden) { refreshOnVisible = true; return }
    if (pending.has('active')) refreshActiveAfterRead = true
    else void load('active')
    if (historyExpanded.value) {
      if (loadingPage === 1) refreshAfterPage = true
      else void load('finished')
    }
  }, resync ? 300 : props.eventInterval ?? 300)
}
function cancelReads() {
  cancel('active')
  cancel('finished')
  clearTimeout(refreshTimer)
  refreshTimer = undefined
}
function visibility() {
  if (document.hidden) {
    refreshOnVisible ||= !!refreshTimer || pending.size > 0
    cancelReads()
  } else if (refreshOnVisible) refresh()
}
function connect(first = false) {
  if (!mounted || suspended) return
  unsubscribe?.()
  unsubscribe = undefined
  if (!allowed.value) return
  const initial = () => {
    refresh()
    if (first && props.initialHistory) historyExpanded.value = true
  }
  if (props.pauseEvents) { initial(); return }
  unsubscribe = subscribeDeliveryEvents({
    scope: () => ({ pipeline_runs: ['workflow:' + props.workflowId] }),
    initial,
    event: event => {
      if (event.type === 'resync') return schedule(true)
      if (!event.resources?.includes('pipeline_runs')) return
      const changes = event.changes?.filter(change => change.resource === 'pipeline_runs')
      if (!changes?.length || changes.some(change =>
        (!change.application_id || change.application_id === props.applicationId) &&
        (!change.workflow_id || change.workflow_id === props.workflowId))) schedule()
    },
    state() {},
  })
}

watch([identity, allowed], () => {
  cancelReads()
  refreshOnVisible = false
  historyExpanded.value = false
  completedIDs.clear()
  active.value = []
  activeExpanded.value = false
  error.value = ''
  connect()
})
watch(() => props.eventInterval, () => {
  if (!refreshTimer) return
  clearTimeout(refreshTimer)
  refreshTimer = undefined
  schedule()
})
watch(() => props.pauseEvents, paused => {
  if (paused) {
    unsubscribe?.()
    unsubscribe = undefined
    clearTimeout(refreshTimer)
    refreshTimer = undefined
    refreshActiveAfterRead = false
    refreshAfterPage = false
  } else connect()
})
watch(historyExpanded, open => {
  if (open) void load('finished')
  else {
    cancel('finished')
    historyTrigger = undefined
    historyPage.value = 0
    historyTotal.value = 0
    failedPage = 0
    history.value = []
    historyLoaded.value = false
    historyError.value = ''
    selectedRun.value = undefined
    detailTrigger = undefined
  }
})
onMounted(() => {
  mounted = true
  document.addEventListener('visibilitychange', visibility)
  connect(true)
})
onDeactivated(() => { suspended = true; cancelReads(); unsubscribe?.(); unsubscribe = undefined })
onActivated(() => { if (suspended) { suspended = false; connect() } })
onBeforeUnmount(() => {
  disposed = true
  cancelReads()
  unsubscribe?.()
  document.removeEventListener('visibilitychange', visibility)
})
</script>

<template>
  <section v-if="allowed && (active.length || error)" class="workflow-runs" aria-label="当前流水线执行">
    <a-alert v-if="error" type="error" show-icon :message="error">
      <template #action><a-button size="small" :loading="loading" @click="load('active')">重试</a-button></template>
    </a-alert>
    <div v-if="active.length" class="workflow-current-runs" role="region" aria-label="正在执行的流水线" tabindex="0">
      <ApplicationWorkflowRunRow v-for="run in visibleRuns" :key="run.id" :run="run" compact @logs="emit('logs', $event)"/>
    </div>
    <button v-if="active.length > inlineLimit" type="button" class="workflow-run-toggle" :aria-expanded="activeExpanded" @click="activeExpanded=!activeExpanded">{{ activeExpanded ? '收起' : `还有 ${active.length-inlineLimit} 次执行` }}</button>
  </section>

  <section v-if="allowed && historyExpanded" :id="`workflow-history-${workflowId}`" class="workflow-runs workflow-history"
    :aria-label="t('applicationCard.historyFor', { name: workflowName })" @keydown.esc.stop.prevent="collapseHistory">
    <header class="workflow-history-header">
      <strong>{{ t('applicationCard.history') }}</strong>
      <span v-if="historyTotal" aria-live="polite">{{ history.length }} / {{ historyTotal }}</span>
      <a-button type="text" size="small" :title="t('common.refresh')" :aria-label="t('common.refresh')" :disabled="historyLoading" @click="load('finished')">
        <RefreshCw :size="14" aria-hidden="true"/>
      </a-button>
    </header>
    <div class="workflow-history-list" :aria-busy="historyLoading" tabindex="0" @scroll.passive="onHistoryScroll">
      <ApplicationWorkflowRunRow v-for="run in history" :key="run.id" :run="run" compact show-details
        @logs="emit('logs', $event)" @details="openDetails"/>
      <a-alert v-if="historyError" type="error" show-icon :message="historyError">
        <template #action><a-button size="small" :loading="historyLoading" @click="load('finished', failedPage)">{{ t('applicationCard.historyRetry') }}</a-button></template>
      </a-alert>
      <p v-else-if="historyLoading && !historyLoaded" class="workflow-history-empty" role="status">{{ t('applicationCard.historyLoading') }}</p>
      <p v-else-if="historyLoaded && !history.length" class="workflow-history-empty">{{ t('applicationCard.historyEmpty') }}</p>
      <button v-else-if="hasMore" class="workflow-run-toggle workflow-history-more" type="button" :disabled="historyLoading" @click="loadMore">
        {{ historyLoading ? t('applicationCard.historyLoading') : t('applicationCard.historyMore') }}
      </button>
    </div>
  </section>

  <a-drawer :open="!!selectedRun" width="min(960px, 94vw)" class="workflow-history-drawer" :body-style="{ padding: 0 }"
    destroy-on-close @close="backToHistory">
    <template #title><span class="edo-meta">{{ t('applicationCard.runDetails') }}<span class="edo-tag" :title="workflowName"><span v-copy-full-text tabindex="0">{{ workflowName || '流水线' }}</span></span></span></template>
    <template #extra>
      <a-button size="small" @click="backToHistory">{{ t('applicationCard.historyBack') }}</a-button>
    </template>
    <template v-if="allowed && historyExpanded">
      <section v-if="selectedRun" :key="selectedRun.id" class="workflow-run-detail" aria-label="执行详情">
        <header class="workflow-run-detail-heading">
          <h3 ref="detailHeading" tabindex="-1"><span v-if="selectedRun.row_id">#{{ selectedRun.row_id }}</span>{{ selectedRun.commit_message || '未记录提交说明' }}</h3>
          <div class="workflow-run-detail-meta">
            <time :datetime="selectedRun.created_at">{{ formatDateTime(selectedRun.created_at) }}</time>
            <span>{{ formatGitReference({ ref: selectedRun.ref, sha: selectedRun.commit_sha, trigger: selectedRun.trigger }) }}</span>
          </div>
        </header>
        <p v-if="selectedRun.message" class="workflow-run-detail-message">{{ selectedRun.message }}</p>
        <PipelineTaskHistory
          :run-id="selectedRun.id" :updated-at="selectedRun.updated_at" :graph="selectedRun.execution_graph"
          :current-node-id="selectedRun.current_node_id" :status="selectedRun.status" :stage="selectedRun.stage" :trigger-run="selectedRun"
          @task-logs="node => selectedRun && emit('task-logs', selectedRun, node)"/>
      </section>
    </template>
  </a-drawer>
</template>

<style scoped>
.workflow-runs { min-width: 0; white-space: normal; background: var(--edo-surface); }
.workflow-current-runs { max-height: min(52vh, 420px); overflow: auto; }
.workflow-run-toggle { display:block; width:100%; padding:6px 14px; border:0; border-top:1px solid var(--edo-border); background:var(--edo-surface-soft); color:var(--edo-primary); font:inherit; text-align:start; cursor:pointer; }
.workflow-run-toggle:focus-visible { outline:2px solid var(--edo-primary); outline-offset:-2px; }
.workflow-history { margin: 0 12px 10px; border-radius: 6px; background: var(--edo-surface-soft); }
.workflow-history-header { display: flex; align-items: center; gap: 8px; padding: 4px 12px; color: var(--edo-muted); font-size: 12px; font-variant-numeric: tabular-nums; }
.workflow-history-header strong { color: var(--edo-text); font-weight: 500; }
.workflow-history-header .ant-btn { margin-inline-start: auto; display: inline-flex; align-items: center; }
.workflow-history-list { max-height: min(44vh, 360px); overflow-y: auto; }
.workflow-history-more { text-align: center; }
@media (max-width: 760px) {
  .workflow-history { margin-inline: 0; }
  .workflow-history-list :deep(.workflow-run.is-compact) { grid-template-columns: auto minmax(0, 1fr) auto; padding-inline: 8px; gap: 6px; }
  .workflow-history-list :deep(.workflow-run-copy), .workflow-history-list :deep(.workflow-run-title) { display: contents; }
  .workflow-history-list :deep(.workflow-run-number) { overflow-wrap: anywhere; }
  .workflow-history-list :deep(.workflow-run-actions) { grid-column: 3; }
  .workflow-history-list :deep(.workflow-run-title strong) { grid-column: 1 / -1; grid-row: 2; }
  .workflow-history-list :deep(.workflow-run-meta) { grid-column: 1 / -1; grid-row: 3; margin-top: 0; }
  .workflow-history-list :deep(.pipeline-run-stages), .workflow-history-list :deep(.pipeline-stages-empty) { grid-row: 4; }
}
.workflow-history-empty { margin: 0; padding: 20px 14px; color: var(--edo-muted); font-size: 13px; }
.workflow-run-detail { padding: 16px; }
.workflow-run-detail-heading { padding-bottom: 12px; margin-bottom: 12px; border-bottom: 1px solid var(--edo-border); }
.workflow-run-detail-heading h3 { margin: 0 0 4px; font-size: 15px; font-weight: 600; overflow-wrap: anywhere; }
.workflow-run-detail-heading h3 > span { margin-inline-end: 6px; color: var(--edo-muted); font-weight: 500; }
.workflow-run-detail-meta { display: flex; flex-wrap: wrap; gap: 4px 12px; color: var(--edo-muted); font-size: 12px; overflow-wrap: anywhere; }
.workflow-run-detail-message { margin: 0 0 12px; white-space: pre-wrap; overflow-wrap: anywhere; }
.workflow-current-runs:focus-visible, .workflow-history-list:focus-visible, .workflow-run-detail-heading h3:focus-visible { outline: 2px solid var(--edo-primary); outline-offset: -2px; }
</style>
