<script setup lang="ts">
import { computed, defineAsyncComponent, nextTick, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { Box, ChevronRight, FileCode2, Network, RefreshCw, Server, Trash2 } from 'lucide-vue-next'
import { message } from 'ant-design-vue'
import client from '@/api/client'
import { KubeResourceChanged, kubeErrorMessage, kubeSnapshotPending, kubeTypes, readKubeSnapshotMeta, resourceURL, type KubeObject, type KubeSnapshotMeta, type KubeType } from '@/api/kubernetes'
import { resourceStatus, type KubeReference } from '@/utils/kubernetesPresentation'
import { podContainerChoices } from '@/utils/kubernetesWorkspace'
import { initialWorkloadRevisionUID, podExplorerEvents, revisionOwnedPods, selectedWorkloadPod, selectedWorkloadRevision, sortWorkloadRevisions, type WorkloadContainerTarget, type WorkloadExplorerSelection, type WorkloadRevision } from '@/utils/kubernetesWorkloadExplorer'
import { formatDateTime, formatRelativeTime } from '@/utils/time'
import KubeWorkloadEvents from './KubeWorkloadEvents.vue'

const KubeWorkloadPodRuntime = defineAsyncComponent(() => import('./KubeWorkloadPodRuntime.vue'))
const props = defineProps<{
  cluster: string
  object: KubeObject
  type: KubeType
  pods: KubeObject[]
  podsLoading: boolean
  podsError: string
  podsPartial: boolean
  events: KubeObject[]
  eventsError: boolean
  autoRefresh: boolean
  refreshToken: number
  can: (permission: string) => boolean
  canFollow: (reference: KubeReference) => boolean
  disabled?: boolean
  visible?: boolean
  scopeKey?: string
  selection?: WorkloadExplorerSelection
}>()
const emit = defineEmits<{
  follow: [reference: KubeReference]
  logs: [pod: KubeObject, container: string]
  terminal: [pod: KubeObject, container: string]
  files: [pod: KubeObject, container: string]
  podYaml: [pod: KubeObject]
  revisionYaml: [object: KubeObject]
  podRemove: [pod: KubeObject]
  deleteRevisionPods: [item: WorkloadRevision, pods: KubeObject[]]
  retryPods: []
  selection: [snapshot: WorkloadExplorerSelection]
}>()
const { t } = useI18n()
const deployment = computed(() => props.object.kind === 'Deployment')
const directPod = computed(() => props.object.kind === 'Pod')
const readable = computed(() => props.can('kubernetes.workload.read'))
const namespace = computed(() => String(props.object.metadata?.namespace ?? ''))
const podController = computed(() => directPod.value && readable.value
  ? props.object.metadata?.ownerReferences?.find((owner: KubeObject) => owner.controller === true && owner.kind && owner.name)
  : undefined)
const podControllerLink = computed<KubeReference | undefined>(() => {
  const owner = podController.value
  if (!owner?.uid) return
  const type = kubeTypes.find(type => type.kind === owner.kind && type.apiVersion === owner.apiVersion)
  if (!type) return
  const reference = { resource: type.resource, name: owner.name, uid: owner.uid, namespace: type.namespaced ? namespace.value : undefined }
  if (props.canFollow(reference)) return reference
})
const revisions = ref<WorkloadRevision[]>([]), historyLoading = ref(false), historyError = ref(''), historyState = ref('')
const historySnapshot = ref<KubeSnapshotMeta>({})
const revisionUID = ref(''), podUID = ref(''), containerName = ref(''), podTab = ref('summary')
const revisionEvents = ref<KubeObject[]>([]), revisionEventsLoading = ref(false), revisionEventsError = ref('')
const revisionManifestLoading = ref(false)
const root = ref<HTMLElement>()
let restoreRevision = false, restorePod = false
let revisionChosen = false, podChosen = false, disposed = false, revision = 0
let request: AbortController | undefined, timer: ReturnType<typeof setInterval> | undefined
let eventRequest: AbortController | undefined
let manifestRequest: AbortController | undefined
const context = computed(() => JSON.stringify([props.scopeKey, props.cluster, props.type.resource, namespace.value, props.object.metadata?.uid]))
const selectedRevision = computed(() => selectedWorkloadRevision(revisions.value, revisionUID.value))
const visiblePods = computed(() => {
  if (!readable.value) return []
  if (directPod.value) return props.object.metadata?.uid ? [props.object] : []
  if (deployment.value) return selectedRevision.value ? revisionOwnedPods(props.pods, selectedRevision.value.uid, namespace.value) : []
  return props.pods.filter(pod => pod.kind === 'Pod' && pod.metadata?.uid && pod.metadata.namespace === namespace.value)
})
const selectedPod = computed(() => selectedWorkloadPod(visiblePods.value, podUID.value, namespace.value))
const podMissing = computed(() => podChosen && Boolean(podUID.value) && !selectedPod.value)
const choices = computed(() => selectedPod.value ? podContainerChoices(selectedPod.value) : [])
const selectedContainer = computed(() => choices.value.find(container => container.name === containerName.value))
const actionDisabled = computed(() => Boolean(props.disabled) || props.podsLoading || Boolean(props.podsError) || deployment.value && Boolean(historyError.value) || !readable.value || !selectedPod.value || !selectedContainer.value)
const podActionsDisabled = computed(() => props.disabled || props.podsLoading || Boolean(props.podsError) || Boolean(historyError.value) || !readable.value)
const mayDeleteRevisionPods = computed(() => !podActionsDisabled.value && !props.podsPartial && !historyLoading.value && !historySnapshot.value.stale && historyState.value === 'ok'
  && selectedRevision.value && visiblePods.value.length > 0 && visiblePods.value.every(pod => !pod.metadata.deletionTimestamp))

function count(value: unknown) { return typeof value === 'number' && Number.isFinite(value) && value >= 0 ? String(value) : '—' }
function imageSummary(item: WorkloadRevision) {
  const images = item.images ?? []
  if (!images.length) return ''
  const first = images[0]!.split('/').pop() || images[0]!
  return images.length > 1 ? `${first} +${images.length - 1}` : first
}
function revisionTone(item: WorkloadRevision) {
  const desired = Number(item.desired ?? 0), ready = Number(item.ready ?? 0)
  if (desired <= 0) return 'idle'
  if (ready >= desired) return 'ready'
  return ready > 0 ? 'partial' : 'down'
}
function replicaWidth(item: WorkloadRevision) {
  const desired = Number(item.desired ?? 0), ready = Number(item.ready ?? 0)
  if (desired <= 0) return '0%'
  return `${Math.max(0, Math.min(100, Math.round(ready / desired * 100)))}%`
}
function podRestartTotal(pod: KubeObject) {
  const statuses = [pod.status?.containerStatuses, pod.status?.initContainerStatuses, pod.status?.ephemeralContainerStatuses].flatMap(list => Array.isArray(list) ? list : [])
  return statuses.reduce((sum: number, item: KubeObject) => sum + (typeof item.restartCount === 'number' && item.restartCount > 0 ? item.restartCount : 0), 0)
}
const scaledDownRevision = computed(() => Boolean(selectedRevision.value) && visiblePods.value.length === 0 && Number(selectedRevision.value?.desired ?? 0) <= 0)
function revealInColumn(column: HTMLElement, item: HTMLElement) {
  const bounds = column.getBoundingClientRect(), target = item.getBoundingClientRect()
  const top = bounds.top + (column.querySelector('header')?.getBoundingClientRect().height ?? 0) + 6
  if (target.top < top) column.scrollTop += target.top - top
  else if (target.bottom > bounds.bottom - 6) column.scrollTop += target.bottom - bounds.bottom + 6
}
async function restoreVisibleSelection() {
  const identity = context.value
  await nextTick()
  if (disposed || identity !== context.value || props.disabled || props.visible === false || !readable.value || !root.value || root.value.clientHeight === 0) return
  for (const [pending, selector] of [[restoreRevision, '.revision-column'], [restorePod, '.pod-column']] as const) {
    if (!pending) continue
    const column = root.value.querySelector<HTMLElement>(selector), selected = column?.querySelector<HTMLElement>('button.selected')
    if (!column || !selected) continue
    revealInColumn(column, selected)
    if (selector === '.revision-column') restoreRevision = false
    else restorePod = false
  }
}
function revealFocused(event: FocusEvent) {
  const target = event.target as HTMLElement | null, column = target?.closest<HTMLElement>('.explorer-column')
  if (column && target) revealInColumn(column, target)
}
function podState(pod: KubeObject) { return resourceStatus(pod, t) }
function choosePod(pod: KubeObject) {
  if (props.disabled || !readable.value || !selectedWorkloadPod(visiblePods.value, pod.metadata?.uid, namespace.value)) return
  if (podUID.value === pod.metadata.uid) return
  restorePod = false
  podUID.value = pod.metadata.uid; podChosen = true; containerName.value = ''; podTab.value = 'summary'
}
function chooseRevision(item: WorkloadRevision) {
  if (props.disabled || !revisions.value.some(revision => revision.uid === item.uid)) return
  if (revisionUID.value === item.uid) return
  restoreRevision = false; restorePod = false
  revisionUID.value = item.uid; revisionChosen = true
  podUID.value = ''; podChosen = false; containerName.value = ''; podTab.value = 'summary'
}
function chooseContainer(name: string) {
  if (!props.disabled && readable.value && choices.value.some(container => container.name === name)) containerName.value = name
}
function openNamedContainer(name: string, terminal = false) {
  chooseContainer(name)
  if (containerName.value === name) openContainer(terminal)
}
function matchesContainerTarget(target: WorkloadContainerTarget) {
  return target.cluster === props.cluster && target.namespace === namespace.value && target.podUID === selectedPod.value?.metadata.uid
}
function chooseRuntimeContainer(target: WorkloadContainerTarget) {
  if (matchesContainerTarget(target)) chooseContainer(target.container)
}
function openRuntimeContainer(target: WorkloadContainerTarget, terminal = false) {
  if (matchesContainerTarget(target)) openNamedContainer(target.container, terminal)
}
function openRuntimeFiles(target: WorkloadContainerTarget) {
  const pod = selectedPod.value
  if (pod && matchesContainerTarget(target) && !actionDisabled.value && !pod.metadata.deletionTimestamp
    && props.can('terminal.file.read') && props.can('kubernetes.workload.execute')
    && choices.value.some(choice => choice.name === target.container && choice.running)) emit('files', pod, target.container)
}
function usePodAction(action: 'yaml' | 'remove', pod: KubeObject) {
  if (directPod.value || podActionsDisabled.value || pod.metadata.uid !== selectedPod.value?.metadata.uid) return
  if (action === 'yaml') emit('podYaml', pod)
  else if (props.can('kubernetes.workload.delete') && !pod.metadata.deletionTimestamp) emit('podRemove', pod)
}
function requestDeleteRevisionPods() {
  if (mayDeleteRevisionPods.value && props.can('kubernetes.workload.delete') && selectedRevision.value) {
    emit('deleteRevisionPods', selectedRevision.value, visiblePods.value)
  }
}
async function openRevisionYaml(item: WorkloadRevision) {
  if (props.disabled || !readable.value || revisionManifestLoading.value || item.uid !== revisionUID.value) return
  const controller = new AbortController(), key = context.value
  const current = () => !disposed && !controller.signal.aborted && context.value === key &&
    revisionUID.value === item.uid && readable.value && props.visible !== false
  manifestRequest = controller
  revisionManifestLoading.value = true
  try {
    const { data } = await client.get<{ object: KubeObject }>(
      `${resourceURL(props.cluster, props.type, props.object.metadata.name)}/revisions/${encodeURIComponent(item.name)}`,
      { params: { namespace: namespace.value, uid: props.object.metadata.uid, revision_uid: item.uid }, signal: controller.signal },
    )
    if (!current()) return
    if (data.object?.metadata?.uid !== item.uid || data.object.metadata.name !== item.name) throw new KubeResourceChanged(t('k8s.resourceChanged'))
    emit('revisionYaml', data.object)
  } catch (error) {
    if (current()) message.error(kubeErrorMessage(error))
  } finally {
    if (manifestRequest === controller) { revisionManifestLoading.value = false; manifestRequest = undefined }
  }
}
function followRuntimeReference(reference: KubeReference, target: WorkloadContainerTarget) {
  if (matchesContainerTarget(target) && !props.disabled && readable.value && props.canFollow(reference)) emit('follow', reference)
}
function openContainer(terminal = false) {
  // 每次点击重新取当前 UID 与容器状态，失效选择不会自动切到另一个 Pod。
  const pod = selectedWorkloadPod(visiblePods.value, podUID.value, namespace.value)
  const container = pod ? podContainerChoices(pod).find(choice => choice.name === containerName.value) : undefined
  if (actionDisabled.value || !pod || !container || terminal && (!props.can('terminal.open') || !container.running || pod.metadata?.deletionTimestamp)) return
  if (terminal) emit('terminal', pod, container.name)
  else emit('logs', pod, container.name)
}
async function loadHistory() {
  if (!deployment.value || !props.cluster || !props.object.metadata?.uid || !readable.value) return
  request?.abort(); const controller = new AbortController(), current = ++revision, key = context.value
  request = controller; historyLoading.value = true
  try {
    const { data, headers } = await client.get(`${resourceURL(props.cluster, props.type, props.object.metadata.name)}/diagnostics`, { params: { namespace: namespace.value, uid: props.object.metadata.uid }, signal: controller.signal })
    if (disposed || current !== revision || key !== context.value || controller.signal.aborted || !readable.value) return
    if (data.uid !== props.object.metadata.uid) throw new Error('工作负载已发生变化，请重新打开详情')
    revisions.value = sortWorkloadRevisions((Array.isArray(data.revisions) ? data.revisions : []).filter((item: WorkloadRevision) => typeof item.uid === 'string' && item.uid))
    historySnapshot.value = readKubeSnapshotMeta(headers, data.state)
    historyError.value = ''; historyState.value = String(data.state ?? '')
    if (!revisionChosen) { revisionUID.value = initialWorkloadRevisionUID(revisions.value); revisionChosen = Boolean(revisionUID.value) }
  } catch (error) {
    if (!disposed && current === revision && key === context.value && !controller.signal.aborted) {
      if (kubeSnapshotPending(error)) {
        historyError.value = ''
        if (historySnapshot.value.collectedAt || revisions.value.length) historySnapshot.value = { ...historySnapshot.value, stale: true }
        else historyState.value = 'pending'
      } else historyError.value = kubeErrorMessage(error)
    }
  } finally { if (!disposed && current === revision) historyLoading.value = false }
}
async function loadRevisionEvents() {
  const item = selectedRevision.value
  if (!deployment.value || !item || !props.cluster || !readable.value) return
  eventRequest?.abort()
  const controller = new AbortController(), key = context.value
  const current = () => !disposed && !controller.signal.aborted && key === context.value && revisionUID.value === item.uid && readable.value
  eventRequest = controller
  revisionEventsLoading.value = true
  try {
    const { data } = await client.get(`${resourceURL(props.cluster, props.type, props.object.metadata.name)}/events`, {
      params: { namespace: namespace.value, uid: props.object.metadata.uid, replica_set: item.name, replica_set_uid: item.uid },
      signal: controller.signal,
    })
    if (current()) {
      revisionEvents.value = podExplorerEvents(Array.isArray(data.items) ? data.items : [], item.uid)
      revisionEventsError.value = ''
    }
  } catch (error) {
    if (current()) revisionEventsError.value = kubeErrorMessage(error)
  } finally {
    if (eventRequest === controller) { revisionEventsLoading.value = false; eventRequest = undefined }
  }
}
watch(context, () => {
  revision++; request?.abort(); historyLoading.value = false; historyError.value = ''; historyState.value = ''; historySnapshot.value = {}; revisions.value = []
  const saved = props.selection
  revisionUID.value = saved?.revisionUID ?? ''; podUID.value = saved?.podUID ?? ''; containerName.value = saved?.containerName ?? ''; podTab.value = saved?.podTab === 'diagnostics' ? 'diagnostics' : 'summary'
  revisionChosen = Boolean(revisionUID.value); podChosen = Boolean(podUID.value)
  restoreRevision = revisionChosen; restorePod = podChosen
  void loadHistory()
}, { immediate: true })
watch([revisionUID, podUID, containerName, podTab], () => emit('selection', {
  revisionUID: revisionUID.value, podUID: podUID.value, containerName: containerName.value, podTab: podTab.value,
}))
watch(() => props.selection?.containerName, name => {
  if (directPod.value && name && choices.value.some(container => container.name === name)) containerName.value = name
})
watch([visiblePods, () => props.disabled, () => props.podsLoading], ([pods]) => {
  if (!podChosen && !props.disabled && !props.podsLoading && pods.length) choosePod(pods[0]!)
}, { immediate: true })
watch(choices, containers => {
  if (!containerName.value && containers.length) containerName.value = containers.find(container => container.kind === 'app')?.name ?? containers[0]!.name
}, { immediate: true })
watch([revisionUID, podUID, historyLoading, () => props.podsLoading, readable, () => props.disabled, () => props.visible], () => { void restoreVisibleSelection() }, { flush: 'post' })
watch([context, () => selectedRevision.value?.uid, readable], () => {
  manifestRequest?.abort(); manifestRequest = undefined; revisionManifestLoading.value = false
  eventRequest?.abort(); revisionEvents.value = []; revisionEventsError.value = ''; revisionEventsLoading.value = false
  void loadRevisionEvents()
})
watch(() => props.refreshToken, () => { if (deployment.value) { void loadHistory(); void loadRevisionEvents() } })
watch(readable, value => {
  if (value) { if (deployment.value) void loadHistory() }
  else { revision++; request?.abort(); historyLoading.value = false; historyError.value = ''; historyState.value = ''; historySnapshot.value = {}; revisions.value = []; revisionUID.value = ''; podUID.value = ''; containerName.value = ''; revisionChosen = false; podChosen = false }
})
function syncVisible() {
  if (document.hidden || !props.autoRefresh || props.disabled || !deployment.value) return
  if (!historyLoading.value) void loadHistory()
  if (!revisionEventsLoading.value) void loadRevisionEvents()
}
onMounted(() => { void restoreVisibleSelection(); timer = setInterval(syncVisible, 30_000); document.addEventListener('visibilitychange', syncVisible) })
onBeforeUnmount(() => { disposed = true; revision++; request?.abort(); eventRequest?.abort(); manifestRequest?.abort(); if (timer) clearInterval(timer); document.removeEventListener('visibilitychange', syncVisible) })
</script>

<template>
  <section ref="root" class="workload-explorer" :class="{ 'has-context-column': deployment || directPod }" aria-label="工作负载运行状态" @focusin="revealFocused">
    <aside v-if="deployment" class="explorer-column revision-column" tabindex="0" aria-label="历史版本">
      <header><h4>历史版本</h4><span class="history-limit" title="最大历史版本数">保留上限 {{ object.spec?.revisionHistoryLimit ?? '—' }}</span><span class="column-header-action"><a-button size="small" type="text" :disabled="disabled || !readable" :aria-busy="historyLoading" :class="{ 'is-busy': historyLoading }" aria-label="刷新历史版本" @click="loadHistory"><RefreshCw :size="13" /></a-button></span></header>
      <a-alert v-if="historyError" class="column-alert" type="error" show-icon :message="historyError"><template #action><a-button size="small" :disabled="disabled" @click="loadHistory">重试</a-button></template></a-alert>
      <a-alert v-else-if="historyState==='partial' || historyState==='pods_unavailable'" class="column-alert" type="warning" show-icon :message="historyState==='partial'?'历史版本数据尚未完整加载':'暂时无法读取历史版本关联的 Pod，请核对关联 Pod 列表'" />
      <p v-if="historySnapshot.stale" class="column-note" role="status"><span class="edo-meta">{{ t('k8s.snapshotStale') }}<time v-if="historySnapshot.collectedAt" class="edo-tag" :datetime="historySnapshot.collectedAt">{{ formatDateTime(historySnapshot.collectedAt) }}</time></span></p>
      <a-spin :spinning="historyLoading && historyState!=='pending'">
        <div v-if="revisions.length" class="revision-list" role="list" aria-label="ReplicaSet 历史版本">
          <div v-for="item in revisions" :key="item.uid" class="revision-entry" role="listitem" :class="{ selected: item.uid === revisionUID, current: item.current }">
            <span class="revision-created" :title="formatDateTime(item.created)">{{ formatRelativeTime(item.created) }}</span>
            <a-tooltip :trigger="['hover','focus','click']">
              <template v-if="item.images?.length" #title>
                <div class="revision-image-tooltip"><strong>{{ t('k8s.image') }}</strong><code v-for="image in item.images" :key="image">{{ image }}</code></div>
              </template>
            <button class="revision-item" :class="{ selected: item.uid === revisionUID }" :disabled="disabled" :aria-pressed="item.uid === revisionUID" :title="(item.images ?? []).join('\n')" @click="chooseRevision(item)">
              <span class="revision-heading"><strong>{{ item.name }}</strong><span>#{{ item.revision ?? '—' }}</span><span v-if="item.current" class="revision-current">当前</span></span>
              <span v-if="imageSummary(item)" class="revision-images" :title="(item.images ?? []).join('\n')"><Box :size="12" aria-hidden="true" /><span>{{ imageSummary(item) }}</span></span>
              <span class="replica-counts"><span>期望<b>{{ count(item.desired) }}</b></span><span>当前<b>{{ count(item.replicas) }}</b></span><span>就绪<b>{{ count(item.ready) }}</b></span></span>
              <span class="replica-meter" :class="`tone-${revisionTone(item)}`" role="img" :aria-label="`就绪 ${count(item.ready)} / 期望 ${count(item.desired)}`"><i :style="{ width: replicaWidth(item) }" /></span>
            </button>
            </a-tooltip>
            <div v-if="item.uid===revisionUID" class="revision-actions">
              <a-button size="small" type="text" :loading="revisionManifestLoading" :disabled="disabled || !readable" @click="openRevisionYaml(item)"><FileCode2 :size="14" aria-hidden="true" />YAML</a-button>
              <a-button v-if="can('kubernetes.workload.delete')" class="revision-pods-delete" type="text" size="small" danger :disabled="!mayDeleteRevisionPods"
                :aria-label="t('k8s.workloadDeleteReplicaPods')" @click="requestDeleteRevisionPods"><Trash2 :size="13" aria-hidden="true" /><span>{{ t('k8s.workloadDeleteReplicaPods') }}</span></a-button>
            </div>
            <KubeWorkloadEvents v-if="item.uid===revisionUID" class="revision-events" :title="t('k8s.workloadReplicaSetEvents')" :events="revisionEvents" :error="Boolean(revisionEventsError)" :error-text="revisionEventsError" :loading="revisionEventsLoading" compact>
              <template v-if="revisionEventsError" #actions><a-button size="small" type="text" :disabled="disabled||revisionEventsLoading" @click="loadRevisionEvents">重试</a-button></template>
            </KubeWorkloadEvents>
          </div>
        </div>
        <a-empty v-else-if="(!historyLoading || historyState==='pending') && !historyError" :description="!readable ? '没有查看工作负载的权限' : historyState==='pending' ? t('k8s.snapshotPending') : historyState==='partial' || historyState==='pods_unavailable' ? '历史数据尚未完整获取' : '暂无历史版本'" :image-style="{ height: '40px' }" />
      </a-spin>
      <p v-if="revisionChosen && revisionUID && !selectedRevision && historyState!=='pending'" class="column-note" role="status">所选历史版本已不存在，请重新选择。</p>
    </aside>
    <aside v-else-if="directPod" class="explorer-column revision-column" tabindex="0" :aria-label="t('k8s.podController')">
      <header><h4>{{ t('k8s.podController') }}</h4></header>
      <div v-if="podController" class="pod-controller">
        <span>{{ podController.kind }}</span>
        <button v-if="podControllerLink" type="button" :disabled="disabled" @click="emit('follow', podControllerLink)">{{ podController.name }}</button>
        <strong v-else>{{ podController.name }}</strong>
      </div>
      <p v-else class="column-note">{{ t(readable ? 'k8s.podWithoutController' : 'k8s.noPermission') }}</p>
    </aside>

    <section class="explorer-column pod-column" tabindex="0" aria-label="对应容器组">
      <header><h4>对应容器组 <span class="heading-count">{{ podsError||podsLoading||historyState==='pending'?'—':`${visiblePods.length}${podsPartial?'+':''}` }}</span></h4><span v-if="!directPod" class="column-header-action"><a-button size="small" type="text" :disabled="disabled || !readable" :aria-busy="podsLoading" :class="{ 'is-busy': podsLoading }" aria-label="刷新关联 Pod" @click="emit('retryPods')"><RefreshCw :size="13" /></a-button></span></header>
      <div v-if="selectedRevision" class="revision-pod-context">
        <p class="selected-revision">副本集 <strong :title="selectedRevision.name">{{ selectedRevision.name }}</strong></p>
      </div>
      <a-alert v-if="podsError" class="column-alert" type="error" show-icon :message="podsError"><template #action><a-button size="small" :disabled="disabled" @click="emit('retryPods')">重试</a-button></template></a-alert>
      <a-alert v-else-if="podsPartial" class="column-alert" type="warning" show-icon message="关联 Pod 尚未完整加载" />
      <a-spin :spinning="podsLoading">
        <div v-if="visiblePods.length" class="pod-list" role="list" aria-label="关联 Pod">
          <div v-for="pod in visiblePods" :key="pod.metadata.uid" role="listitem"><button class="pod-item" :class="{ selected: pod.metadata.uid === podUID }" :disabled="disabled || !readable" :aria-pressed="pod.metadata.uid === podUID" @click="choosePod(pod)">
            <span class="pod-heading"><Box :size="14" /><strong :title="pod.metadata.name">{{ pod.metadata.name }}</strong><span v-if="podRestartTotal(pod)" class="pod-restarts" :title="`容器累计重启 ${podRestartTotal(pod)} 次（含所有容器）`">重启 {{ podRestartTotal(pod) }}</span><a-tag :color="podState(pod).tone">{{ podState(pod).text }}</a-tag><ChevronRight :size="12" /></span>
            <span class="pod-placement"><span title="Pod IP"><Network :size="12" aria-hidden="true" /><code>{{ pod.status?.podIP || '—' }}</code></span><span :title="pod.spec?.nodeName"><Server :size="12" aria-hidden="true" /><span>{{ pod.spec?.nodeName || '未调度' }}</span></span><time class="pod-created" :title="formatDateTime(pod.metadata.creationTimestamp)">{{ formatRelativeTime(pod.metadata.creationTimestamp) }}</time></span>
            <span v-if="podState(pod).reason" class="pod-reason">{{ podState(pod).reason }}</span>
          </button></div>
        </div>
        <div v-else-if="!podsLoading && !podsError && scaledDownRevision" class="pod-empty-note" role="status">该版本已缩容到 0，没有运行中的容器组。</div>
        <a-empty v-else-if="!podsLoading && !podsError" :description="historyState==='pending' ? t('k8s.snapshotPending') : deployment && !selectedRevision ? '请选择历史版本' : '暂无关联 Pod'" :image-style="{ height: '40px' }" />
      </a-spin>
    </section>

    <section class="explorer-column pod-detail-column" tabindex="0" aria-label="所选 Pod 事件与运行状态">
      <a-alert v-if="podMissing" class="column-alert" type="warning" show-icon message="所选 Pod 已删除或不在当前副本组中，请重新选择 Pod。" />
      <KubeWorkloadPodRuntime v-if="selectedPod && readable"
        :key="`${cluster}/${selectedPod.metadata.uid}`" :cluster="cluster" :pod="selectedPod" :container="containerName"
        :auto-refresh="autoRefresh" :refresh-token="refreshToken" :can="can" :can-follow="canFollow" :disabled="podActionsDisabled"
        :pod-actions="!directPod" :hide-events="directPod"
        @container="chooseRuntimeContainer" @logs="target=>openRuntimeContainer(target)" @terminal="target=>openRuntimeContainer(target,true)"
        @files="openRuntimeFiles" @yaml="pod=>usePodAction('yaml',pod)" @remove="pod=>usePodAction('remove',pod)" @follow="followRuntimeReference" @pod-changed="emit('retryPods')" />
      <a-empty v-else-if="!podMissing" :description="readable ? '选择 Pod 查看运行状态' : '没有查看工作负载的权限'" :image-style="{ height: '40px' }" />
    </section>
  </section>
</template>

<style scoped>
.workload-explorer {
  display: grid;
  grid-template-columns: minmax(230px, 1fr) minmax(0, 2fr);
  gap: 16px;
  height: clamp(540px, calc(100dvh - 320px), 900px);
  padding: 12px;
  overflow: hidden;
  border: 0;
  border-radius: 12px;
  background: var(--workload-column);
  color: var(--workload-text);
}
.workload-explorer.has-context-column { grid-template-columns: minmax(190px, .9fr) minmax(210px, .9fr) minmax(0, 2.2fr); }
.explorer-column { min-width: 0; min-height: 0; overflow-y: auto; overscroll-behavior: contain; scrollbar-gutter: stable; scroll-padding-top: 48px; background: var(--workload-column); }
.explorer-column>header { display: flex; position: sticky; top: 0; z-index: 1; box-sizing: border-box; align-items: center; justify-content: space-between; gap: 6px; min-height: 36px; padding: 5px 10px; border-bottom: 1px solid var(--workload-border); border-radius: 7px 7px 0 0; background: var(--workload-heading); color: var(--workload-title); }
.explorer-column h4 { margin: 0; font-size: 14px; font-weight: 650; line-height: 22px; }
.pod-controller { display: grid; justify-items: start; gap: 4px; margin: 8px; padding: 10px 12px; border-radius: 8px; background: var(--workload-idle); overflow-wrap: anywhere; }
.pod-controller > span { color: var(--workload-muted); font-size: 12px; }
.pod-controller > :is(button, strong) { max-width: 100%; font-size: 13px; font-weight: 600; text-align: start; }
.pod-controller > button { min-height: 24px; padding: 0; border: 0; background: transparent; color: var(--workload-link); cursor: pointer; }
.pod-controller > button:hover:not(:disabled) { text-decoration: underline; }
.revision-events { margin-top: 6px; }
.revision-actions { display: flex; align-items: center; flex-wrap: wrap; gap: 4px; margin: 4px 0; padding: 0; }
.revision-actions :deep(.ant-btn:not(.ant-btn-dangerous)) { color: var(--workload-link); background: var(--workload-idle); }
.revision-actions :deep(.ant-btn-dangerous:not(:disabled)) { color: var(--workload-error-text); background: var(--workload-error-bg); }
.revision-actions .ant-btn { display: inline-flex; align-items: center; gap: 4px; max-width: 100%; height: auto; min-height: 26px; white-space: normal; }
.revision-image-tooltip { display: grid; gap: 4px; overflow-wrap: anywhere; }
.heading-count { margin-left: 4px; color: var(--workload-muted); font-size: 12px; font-weight: 500; font-variant-numeric: tabular-nums; }
.history-limit { margin-left: auto; padding: 1px 4px; color: var(--workload-muted); font-size: 12px; line-height: 18px; white-space: nowrap; }
.column-header-action { display: flex; flex: 0 0 auto; align-self: stretch; align-items: center; justify-content: center; min-height: 24px; }
.explorer-column>header :deep(.ant-btn) { display: inline-flex; flex: 0 0 auto; align-items: center; align-self: center; justify-content: center; column-gap: 0; width: 24px; height: 24px; margin: 0; padding: 0; border: 0; border-radius: 6px; background: transparent; box-shadow: none; color: var(--workload-muted); line-height: 1; overflow: hidden; }
.explorer-column>header :deep(.ant-btn:not(:disabled):hover) { color: var(--workload-link); background: transparent; }
.revision-list { position: relative; padding: 8px 8px 12px 22px; }
.revision-list::before { position: absolute; top: 23px; bottom: 30px; left: 9px; width: 1px; background: var(--workload-border); content: ''; }
.revision-entry { position: relative; margin: 0 0 12px; }
.revision-entry::before { position: absolute; top: 9px; left: -16px; width: 7px; height: 7px; border: 1px solid var(--workload-column); border-radius: 50%; background: var(--workload-muted); content: ''; }
.revision-entry.selected::before { background: var(--workload-link); outline: 3px solid var(--workload-revision-selected); }
.revision-created { display: block; padding: 3px 0 6px; color: var(--workload-muted); font-size: 12px; line-height: 18px; }
.revision-item,.pod-item { position: relative; display: flex; flex-direction: column; gap: 5px; width: 100%; min-width: 0; padding: 9px 10px; border: 0; border-radius: 8px; background: var(--workload-idle); color: var(--workload-text); font: inherit; text-align: left; cursor: pointer; }
.revision-item.selected { background: var(--workload-revision-selected); color: var(--workload-on-selected); }
.pod-item.selected { background: var(--workload-pod-selected); color: var(--workload-on-selected); }
.revision-item.selected::after { position: absolute; top: 50%; right: -6px; width: 0; height: 0; border-top: 6px solid transparent; border-bottom: 6px solid transparent; border-left: 6px solid var(--workload-revision-selected); transform: translateY(-50%); content: ''; }
.revision-item.selected .revision-heading strong,.pod-item.selected .pod-heading strong { color: var(--workload-on-selected); }
.revision-item:hover:not(.selected):not(:disabled),.pod-item:hover:not(.selected):not(:disabled) { background: var(--workload-hover); color: var(--workload-text); }
button:focus-visible { outline: 2px solid var(--workload-focus); outline-offset: 2px; }
button:disabled { opacity: .6; cursor: not-allowed; }
.revision-heading,.pod-heading { display: flex; align-items: center; gap: 6px; min-width: 0; line-height: 20px; }
.revision-heading strong,.pod-heading strong { flex: 1; min-width: 0; color: var(--workload-title); font-size: 13px; font-weight: 600; white-space: normal; overflow-wrap: anywhere; font-family: var(--edo-font-mono, ui-monospace, monospace); }
.revision-heading>span { flex: none; color: var(--workload-muted); font-size: 12px; font-variant-numeric: tabular-nums; }
.replica-counts { display: grid; grid-template-columns: repeat(3,minmax(0,1fr)); gap: 8px; color: var(--workload-muted); font-size: 12px; line-height: 20px; }
.replica-counts>span { display: flex; flex-wrap: wrap; align-items: baseline; gap: 0 5px; min-width: 0; white-space: nowrap; }
.replica-counts b { color: var(--workload-text); font-size: 12px; font-weight: 600; font-variant-numeric: tabular-nums; }
.replica-meter { display: block; height: 4px; overflow: hidden; border-radius: 2px; background: var(--workload-border); }
.replica-meter>i { display: block; height: 100%; border-radius: 2px; background: var(--workload-ready-text); transition: width 160ms ease; }
.replica-meter.tone-partial>i { background: var(--workload-warning-text); }
.replica-meter.tone-down>i { background: var(--workload-error-text); }
.replica-meter.tone-idle { background: color-mix(in srgb, var(--workload-border) 55%, transparent); }
.replica-meter.tone-idle>i { display: none; }
.revision-item.selected .replica-meter { background: color-mix(in srgb, var(--workload-on-selected) 14%, transparent); }
.revision-images { display: flex; align-items: center; gap: 5px; min-width: 0; color: var(--workload-muted); font-size: 12px; line-height: 18px; }
.revision-images>span { min-width: 0; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.revision-images>svg { flex: none; }
.revision-item.selected .revision-images,.revision-item.selected .revision-images>svg { color: var(--workload-on-selected); }
.pod-restarts { flex: none; padding: 0 5px; border-radius: 6px; background: var(--workload-warning-bg); color: var(--workload-warning-text); font-size: 12px; line-height: 18px; }
.pod-empty-note { margin: 10px; padding: 10px; border-radius: 8px; background: var(--workload-column); color: var(--workload-muted); font-size: 12px; line-height: 1.6; }
.revision-heading .revision-current { padding: 0 5px; border-radius: 6px; background: var(--workload-column); color: var(--workload-link); font-size: 12px; line-height: 18px; }
.selected-revision { margin: 0; padding: 8px 10px; color: var(--workload-muted); font-size: 12px; line-height: 18px; overflow-wrap: anywhere; }
.selected-revision>strong { color: var(--workload-link); font-weight: 500; }
.pod-list { display: grid; gap: 8px; padding: 6px 6px 12px; }
.pod-heading { flex-wrap: wrap; }
.pod-heading strong { flex-basis: 108px; }
.pod-heading>svg { flex: none; color: var(--workload-muted); }
.pod-heading :deep(.ant-tag) { margin: 0; padding: 0 5px; font-size: 12px; line-height: 18px; }
.pod-placement { display: flex; align-items: center; flex-wrap: wrap; gap: 4px 12px; min-width: 0; color: var(--workload-muted); font-size: 12px; line-height: 18px; }
.pod-placement>span { display: inline-flex; align-items: center; gap: 4px; min-width: 0; }
.pod-placement svg { flex: none; color: var(--workload-muted); }
.pod-placement code { color: var(--workload-text); font: inherit; font-variant-numeric: tabular-nums; }
.pod-placement>span>span { max-width: 100%; overflow-wrap: anywhere; }
.pod-created { margin-left: auto; color: var(--workload-muted); font-size: 12px; white-space: nowrap; }
.pod-reason { color: var(--workload-muted); font-size: 12px; overflow-wrap: anywhere; }
.revision-item.selected .revision-heading>span:not(.revision-current),.revision-item.selected .replica-counts,.revision-item.selected .replica-counts b,.pod-item.selected .pod-heading>svg,.pod-item.selected .pod-placement,.pod-item.selected .pod-placement svg,.pod-item.selected .pod-placement code,.pod-item.selected .pod-created,.pod-item.selected .pod-reason { color: var(--workload-on-selected); }
.pod-column { background: var(--workload-stripe); border-radius: 8px; }
.pod-detail-column { padding-right: 2px; background: var(--workload-column); }
.column-alert { margin: 8px; }
.column-note { padding: 0 9px; color: var(--workload-muted); font-size: 12px; line-height: 1.6; }
.workload-explorer :deep(.ant-empty) { margin: 24px 9px; }
.pod-detail-column :deep(.diagnostics) { padding: 0; border: 0; background: transparent; }
.pod-detail-column :deep(.diagnostic-charts) { gap: 8px; margin: 0 0 10px; }
.pod-detail-column :deep(.diagnostic-charts article) { padding: 8px; border-radius: 8px; }
.pod-detail-column :deep(.diagnostic-charts h4) { font-size: 12px; }
@media(max-width:1100px) {
  .workload-explorer.has-context-column { grid-template-columns: 1fr 1fr; height: auto; }
  .has-context-column .revision-column,.has-context-column .pod-column { max-height: 320px; }
  .has-context-column .pod-detail-column { grid-column: 1/-1; max-height: none; overflow: visible; }
  .pod-detail-column { scrollbar-gutter: auto; }
}
@media(prefers-reduced-motion:reduce) { .replica-meter>i { transition: none; } }
@media(max-width:680px) {
  .workload-explorer,.workload-explorer.has-context-column { grid-template-columns: minmax(0,1fr); height: auto; padding: 8px; gap: 12px; }
  .explorer-column,.has-context-column .revision-column,.has-context-column .pod-column { max-height: none; overflow: visible; }
  .pod-column,.pod-detail-column { padding-top: 0; padding-left: 0; }
  .pod-detail-column { grid-column: auto; max-height: none; overflow: visible; }
  .explorer-column h4 { flex: 1; white-space: nowrap; }
  .history-limit { display: none; }
  .revision-pod-context { display: flex; align-items: center; justify-content: space-between; }
  .selected-revision { margin: 0; padding: 4px 6px; }
  .revision-list { padding: 3px 6px 8px 14px; }
  .revision-list::before { left: 6px; }
  .revision-entry::before { left: -11px; }
  .revision-item,.pod-item { gap: 4px; padding: 6px; }
  .revision-heading,.pod-heading { flex-wrap: wrap; column-gap: 4px; }
  .revision-heading strong,.pod-heading strong { flex-basis: 100%; }
  .pod-heading>svg { display: none; }
  .replica-counts,.replica-counts>span { gap: 3px; }
}
</style>
