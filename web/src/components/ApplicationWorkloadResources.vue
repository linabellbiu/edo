<script setup lang="ts">
import { computed, defineAsyncComponent, onBeforeUnmount, ref, shallowRef } from 'vue'
import { onBeforeRouteLeave, onBeforeRouteUpdate } from 'vue-router'
import { useI18n } from 'vue-i18n'
import { message } from 'ant-design-vue'
import { Boxes, RefreshCw } from 'lucide-vue-next'
import { kubeErrorMessage, kubeSnapshotPending, type KubeObject } from '@/api/kubernetes'
import {
  applicationPodLogPath, deploymentType, readApplicationPods, readApplicationWorkload, workloadIdentity,
  type ApplicationPod, type ApplicationWorkload,
} from '@/utils/applicationWorkload'
import { useKubeResourceEvents } from '@/composables/useKubeResourceEvents'
import SessionAction from './SessionAction.vue'
import ContainerLogDrawer from './ContainerLogDrawer.vue'

const KubeResourceEditor = defineAsyncComponent(() => import('./KubeResourceEditor.vue'))
const props = defineProps<{
  record: ApplicationWorkload
  project: string
  clusterName?: string
  writable: boolean
  disabled: boolean
}>()
const emit = defineEmits<{ saved: [] }>()
const { t } = useI18n()
const editor = ref<{ confirmLeave: () => Promise<boolean> }>()
const detail = shallowRef<Awaited<ReturnType<typeof readApplicationWorkload>>>()
const pods = shallowRef<Awaited<ReturnType<typeof readApplicationPods>>>()
const loading = ref(false), loadingPods = ref(false), podError = ref('')
const stream = ref({open: false, path:'', title:''})
const pendingWrite = shallowRef<KubeObject>()
const waitingPods = ref(false)
let dirty = false, timer: ReturnType<typeof setTimeout> | undefined
let request: AbortController | undefined, podsRequest: AbortController | undefined
const stale = computed(() => detail.value?.stale || pods.value?.stale)
const writable = computed(() => props.writable && !!detail.value && !pendingWrite.value && !detail.value.stale && !props.disabled)
const status: Record<string,string> = {Running:'state_running', Succeeded:'state_completed', Pending:'state_pending', Failed:'state_failed'}
const errorText = (err: unknown) => kubeSnapshotPending(err) ? t('k8s.snapshotPending') : kubeErrorMessage(err)

// 仅保留本次写回的版本和容器资源。后台快照追上之前，用回执只读展示，不缓存完整工作负载配置。
function saved(updated?: KubeObject) {
  const metadata = updated?.metadata
  const container = updated?.spec?.template?.spec?.containers?.find((item: KubeObject) => item.name === props.record.container_name)
  if (metadata?.uid === props.record.kubernetes_uid && metadata?.name === props.record.workload_name &&
      metadata.namespace === props.record.namespace && metadata.resourceVersion && container) {
    const {name, namespace, uid, generation, resourceVersion} = metadata
    pendingWrite.value = {kind:deploymentType.kind, metadata:{name, namespace, uid, generation, resourceVersion},
      spec:{template:{spec:{containers:[{name:container.name, resources:container.resources}]}}}}
    waitingPods.value = true
  }
  emit('saved')
}

// 只在写回后等待快照追上时订阅。合并部署及副本切换事件，在途读取结束后补读一次。
const waiting = () => !!detail.value && (!!pendingWrite.value || waitingPods.value)
function flush() {
  if (!dirty || !waiting() || loading.value || loadingPods.value || timer !== undefined || document.hidden) return
  timer = setTimeout(() => {
    timer = undefined
    if (waiting() && !document.hidden && !loading.value && !loadingPods.value) refresh()
  }, 180)
}
useKubeResourceEvents({
  scope: () => waiting() ? JSON.stringify([props.project, workloadIdentity(props.record)]) : '',
  cluster: () => props.record.runtime_id,
  namespaces: () => [props.record.namespace],
  project: () => props.project,
  view: 'related',
  resources: () => ({
    deployments: [`${props.record.namespace}/${props.record.workload_name}`],
    ...(waitingPods.value ? { pods: (pods.value?.items ?? []).map(pod => `${props.record.namespace}/${pod.name}`), replicasets: [] } : {}),
  }),
  matches: event => {
    if (!('resource' in event) || !event.resource) return true
    if ('namespace' in event && event.namespace !== props.record.namespace) return false
    if (event.resource === 'deployments') return !('name' in event) || event.name === props.record.workload_name
    return waitingPods.value && (event.resource === 'replicasets' || event.resource === 'pods')
  },
  refresh: () => { dirty = true; flush() },
})
function refresh() {
  dirty = false
  clearTimeout(timer)
  timer = undefined
  if (pendingWrite.value) void loadWorkload()
  else void loadPods()
}

function close() {
  dirty = false
  clearTimeout(timer)
  timer = undefined
  request?.abort()
  podsRequest?.abort()
  detail.value = pods.value = undefined
  loading.value = loadingPods.value = stream.value.open = false
  podError.value = ''
}
async function leave() {
  if (editor.value && !await editor.value.confirmLeave()) return false
  close()
}
onBeforeRouteLeave(leave)
onBeforeRouteUpdate(leave)
onBeforeUnmount(close)

async function open() {
  if (loading.value || detail.value || props.disabled) return
  if (!workloadIdentity(props.record) || !props.project) { message.warning(t('k8s.appPodUnavailable')); return }
  if (!pendingWrite.value && !waitingPods.value) void loadPods()
  await loadWorkload()
}

async function loadWorkload() {
  request?.abort()
  const controller = new AbortController()
  request = controller
  loading.value = true
  try {
    const result = await readApplicationWorkload(props.record, controller.signal, t('k8s.resourceChanged'))
    if (controller.signal.aborted) return
    const saved = pendingWrite.value, current = result.object.metadata
    // resourceVersion 只做相等比较。控制器更新状态也会更换版本，配置进度按 generation 核对。
    if (saved && (result.stale || (current.resourceVersion !== saved.metadata.resourceVersion &&
        !(Number.isSafeInteger(current.generation) && current.generation >= saved.metadata.generation)))) {
      detail.value = {object:saved}
      return
    }
    pendingWrite.value = undefined
    detail.value = result
    if (waitingPods.value) void loadPods()
  } catch (err) {
    if (controller.signal.aborted) return
    if (pendingWrite.value && kubeSnapshotPending(err)) {
      detail.value = {object:pendingWrite.value}
    } else { close(); message.warning(errorText(err)) }
  } finally {
    if (request === controller) { loading.value = false; flush() }
  }
}

async function loadPods() {
  podsRequest?.abort()
  const controller = new AbortController()
  podsRequest = controller
  loadingPods.value = true
  podError.value = ''
  try {
    const result = await readApplicationPods(props.record, controller.signal, t('k8s.resourceChanged'))
    if (controller.signal.aborted) return
    pods.value = result
    if (waitingPods.value) {
      waitingPods.value = !result.items.some(item => item.current) && detail.value?.object.spec?.replicas !== 0
    }
    if (result.state === 'pods_unavailable') podError.value = t('k8s.unavailable')
    else if (result.state === 'partial') podError.value = t('k8s.relatedPartial')
    else if (result.state === 'pending') podError.value = t('k8s.snapshotPending')
  } catch (err) {
    if (!controller.signal.aborted) {
      podError.value = errorText(err)
    }
  } finally {
    if (podsRequest === controller) { loadingPods.value = false; flush() }
  }
}

function logPath(pod: ApplicationPod) {
  return stale.value || podError.value || loadingPods.value
    ? '' : applicationPodLogPath(props.record, pod, props.project)
}
function logs(pod: ApplicationPod) {
  if (!pods.value?.items.includes(pod)) return
  const path = logPath(pod)
  if (path) stream.value = {open:true, path, title:`${pod.name} / ${props.record.container_name}`}
}
</script>

<template>
  <a-button size="small" class="edo-button-soft" :disabled="disabled" :loading="loading" @click="open">
    <Boxes />{{ t('k8s.appPodResources') }}
  </a-button>
  <KubeResourceEditor v-if="detail" ref="editor" open :cluster="record.runtime_id" :cluster-name="clusterName || record.runtime_id"
    :namespace="record.namespace" :type="deploymentType" :object="detail.object"
    :resource-target="{ container:record.container_name, writable }"
    @update:open="!$event && close()" @saved="saved">
    <template #pods="{ disabled: busy }">
      <section class="application-pods">
        <header>
          <strong>{{ t('k8s.relatedPods') }}</strong>
          <a-button size="small" type="text" :disabled="busy || loading || loadingPods" :aria-label="t('k8s.refresh')" @click="refresh">
            <RefreshCw :size="14" />
          </a-button>
        </header>
        <p v-if="stale" role="status">{{ t('k8s.snapshotStale') }}</p>
        <p v-if="podError" role="status">{{ podError }}</p>
        <p v-else-if="waitingPods || pendingWrite" role="status">{{ t('k8s.snapshotPending') }}</p>
        <p v-else-if="!pods?.items.length" role="status">{{ t(loadingPods?'k8s.loading':'k8s.noPods') }}</p>
        <div v-for="pod in pods?.items" :key="pod.uid" class="pod-row">
          <span>{{ pod.name }} <small v-if="!pod.current">{{ t('k8s.appPodPrevious') }}</small></span>
          <span>{{ t('k8s.' + (status[pod.phase ?? ''] ?? 'state_unknown')) }}</span>
          <SessionAction kind="container-log" :path="logPath(pod)" :title="`${pod.name} / ${record.container_name}`" :disabled="busy || !logPath(pod)">
            <a-button size="small" :disabled="busy || !logPath(pod)" @click="logs(pod)">{{ t('k8s.logs') }}</a-button>
          </SessionAction>
        </div>
      </section>
    </template>
  </KubeResourceEditor>
  <ContainerLogDrawer v-if="stream.open" v-model:open="stream.open" :title="stream.title" :path="stream.path" />
</template>

<style scoped>
.application-pods { margin-top:16px; border-top:1px solid var(--edo-border); font-size:13px }
.application-pods header,.pod-row { display:flex; align-items:center; gap:10px; padding:10px 0 }
.application-pods header { justify-content:space-between }
.application-pods p,.pod-row small { color:var(--edo-muted); font-size:12px }
.pod-row { border-top:1px solid var(--edo-border) }
.pod-row > span:first-child { flex:1; min-width:0; overflow-wrap:anywhere }
</style>
