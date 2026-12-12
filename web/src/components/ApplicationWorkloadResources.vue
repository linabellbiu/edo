<script setup lang="ts">
import { computed, defineAsyncComponent, onBeforeUnmount, ref, shallowRef } from 'vue'
import { onBeforeRouteLeave, onBeforeRouteUpdate } from 'vue-router'
import { useI18n } from 'vue-i18n'
import { message } from 'ant-design-vue'
import { Boxes, RefreshCw } from 'lucide-vue-next'
import { kubeErrorMessage, kubeSnapshotPending } from '@/api/kubernetes'
import {
  applicationPodLogPath, deploymentType, readApplicationPods, readApplicationWorkload, workloadIdentity,
  type ApplicationPod, type ApplicationWorkload,
} from '@/utils/applicationWorkload'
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
let request: AbortController | undefined, podsRequest: AbortController | undefined
const stale = computed(() => detail.value?.stale || pods.value?.stale)
const status: Record<string,string> = {Running:'state_running', Succeeded:'state_completed', Pending:'state_pending', Failed:'state_failed'}
const errorText = (err: unknown) => kubeSnapshotPending(err) ? t('k8s.snapshotPending') : kubeErrorMessage(err)

function close() {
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
  const controller = new AbortController()
  request = controller
  loading.value = true
  void loadPods()
  try {
    const result = await readApplicationWorkload(props.record, controller.signal, t('k8s.resourceChanged'))
    if (!controller.signal.aborted) detail.value = result
  } catch (err) {
    if (!controller.signal.aborted) { close(); message.warning(errorText(err)) }
  } finally {
    if (request === controller) loading.value = false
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
    if (result.state === 'pods_unavailable') podError.value = t('k8s.unavailable')
    else if (result.state === 'partial') podError.value = t('k8s.relatedPartial')
    else if (result.state === 'pending') podError.value = t('k8s.snapshotPending')
  } catch (err) {
    if (!controller.signal.aborted) podError.value = errorText(err)
  } finally {
    if (podsRequest === controller) loadingPods.value = false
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
    :resource-target="{ container:record.container_name, writable:writable && !detail.stale && !disabled }"
    @update:open="!$event && close()" @saved="emit('saved')">
    <template #pods="{ disabled: busy }">
      <section class="application-pods">
        <header>
          <strong>{{ t('k8s.relatedPods') }}</strong>
          <a-button size="small" type="text" :disabled="busy || loadingPods" :aria-label="t('k8s.refresh')" @click="loadPods">
            <RefreshCw :size="14" />
          </a-button>
        </header>
        <p v-if="stale" role="status">{{ t('k8s.snapshotStale') }}</p>
        <p v-if="podError" role="status">{{ podError }}</p>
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
