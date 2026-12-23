<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { AlertTriangle, ArrowRight, Box, ChevronRight, Info, RotateCcw } from 'lucide-vue-next'
import { useI18n } from 'vue-i18n'
import { isAxiosError } from 'axios'
import client from '@/api/client'
import { apiErrorMessage } from '@/api/resources'
import { vCopyFullText } from '@/directives/copyFullText'
import { deploymentRollbackEn, deploymentRollbackZh } from '@/locales/deploymentRollback'
import { formatDateTime } from '@/utils/time'
import { rollbackConfirmation, rollbackImagePair, rollbackInProgress, type RollbackPreview, type RollbackRecord } from '@/types/deploymentRollback'

type RollbackHistoryRecord = RollbackRecord & {
  image_display?: string; created_at?: string; namespace?: string; workload_name?: string; container_name?: string; runtime_id?: string
  target_id?: string; application_id?: string; kubernetes_uid?: string; platform?: string
}
const props = defineProps<{ open: boolean; sourceID: string; records: RollbackHistoryRecord[]; canExecute: boolean }>()
const emit = defineEmits<{ 'update:open': [value: boolean]; accepted: [record: RollbackRecord]; completed: [record: RollbackRecord] }>()
const { t, locale } = useI18n({ messages: { 'zh-CN': { rollback: deploymentRollbackZh }, 'en-US': { rollback: deploymentRollbackEn } } })
const preview = ref<RollbackPreview | null>(null), loading = ref(false), submitting = ref(false), error = ref('')
const task = ref<RollbackRecord | null>(null)
let requestID = 0
const running = computed(() => rollbackInProgress(task.value))
const canRollback = computed(() => props.canExecute && Boolean(preview.value?.can_rollback) && !loading.value && !submitting.value && !task.value)
// 预检目标未出现在已加载的历史中，仍可从预检结果确认同一个目标。
const previous = computed(() => history.value.find(entry => entry.rollbackable))
const needsHistorySelection = computed(() => Boolean(previous.value))
const isStack = computed(() => preview.value?.platform === 'ssh')
const canSubmit = computed(() => canRollback.value && (!isStack.value || Boolean(preview.value?.stack_fingerprint && preview.value.stack_changes?.length)) && (
  stage.value === 'confirm' ? Boolean(selectedEntry.value?.rollbackable) : !needsHistorySelection.value
))
const statusType = computed(() => task.value?.status === 'succeeded' ? 'success' : task.value?.status === 'failed' ? 'error' : 'info')
const isDocker = computed(() => preview.value?.platform === 'docker')
const stage = ref<'history' | 'confirm'>('history')
const selectedImage = ref('')
interface HistoryEntry { id: string; image: string; createdAt: string; rollbackable: boolean }
const sourceRecord = computed(() => props.records.find(record => record.id === preview.value?.source_deployment_id))
const historyTime = (value?: string) => Date.parse(value || '') || 0
const history = computed<HistoryEntry[]>(() => {
  const source = preview.value
  if (!source || isStack.value) return []
  const seen = new Set<string>()
  const matches = source.history ?? props.records.filter(record => {
    if (!record.image || record.status !== 'succeeded' || record.id === source.source_deployment_id ||
      record.runtime_id !== source.runtime_id || record.platform && record.platform !== source.platform ||
      record.target_id && sourceRecord.value?.target_id && record.target_id !== sourceRecord.value.target_id ||
      record.application_id && sourceRecord.value?.application_id && record.application_id !== sourceRecord.value.application_id) return false
    if (isDocker.value) return record.container_name === source.container_name
    return (!record.kubernetes_uid || !source.kubernetes_uid || record.kubernetes_uid === source.kubernetes_uid) &&
      record.namespace === source.namespace && record.workload_name === source.workload_name && record.container_name === source.container_name
  })
  return [...matches]
    .sort((a, b) => historyTime(b.created_at) - historyTime(a.created_at))
    .filter(record => {
      if (!record.image || seen.has(record.image)) return false
      seen.add(record.image)
      return true
    })
    .map(record => ({
      id: record.id,
      image: record.image,
      createdAt: record.created_at || '',
      rollbackable: Boolean(source.can_rollback) && record.image === source.target_image,
    }))
})
const selectedEntry = computed(() => previous.value?.image === selectedImage.value ? previous.value : undefined)
const earlierHistory = computed(() => history.value.filter(entry =>
  entry.image !== preview.value?.current_image && entry.image !== preview.value?.target_image,
))
const comparisons = computed(() => {
  const source = preview.value
  if (!source) return []
  if (isStack.value) return (source.stack_changes || []).map(item => ({
    service: item.service, replicas: item.replicas,
    versions: rollbackImagePair({ image: item.current }, { image: item.target }, false),
  }))
  if (!source.current_image && !source.target_image && !source.current_image_id && !source.target_image_id) return []
  const record = sourceRecord.value
  const target = history.value.find(entry => entry.image === source.target_image)
  const targetRecord = target && props.records.find(item => item.id === target.id && item.image === target.image)
  // Docker 的同一标签可能对应不同镜像，只有能核实的历史才显示发布时间。
  const sharedTag = source.current_image === source.target_image && source.current_image_id !== source.target_image_id
  const versions = rollbackImagePair({
    image: source.current_image, id: source.current_image_id,
    display: record?.image === source.current_image ? record.image_display : undefined, createdAt: record?.created_at,
  }, {
    image: source.target_image, id: source.target_image_id,
    display: sharedTag ? undefined : targetRecord?.image_display, createdAt: sharedTag ? undefined : target?.createdAt,
  }, !source.can_rollback)
  return [{ service: '', replicas: 0, versions }]
})
const context = computed(() => {
  const p = preview.value
  if (!p) return []
  if (isStack.value) return [['runtime', p.runtime_name], ['stackProject', p.stack_project]]
  if (isDocker.value) return [
    ['runtime', p.runtime_name || p.runtime_id],
    p.compose_service ? ['composeService', p.compose_service] : ['dockerContainer', p.workload_name || p.container_name],
  ]
  return [['cluster', p.cluster_name || p.runtime_id], ['namespace', p.namespace], ['workload', p.workload_name], ['container', p.container_name]]
})
function pickRollback(entry: HistoryEntry) {
  if (!entry.rollbackable || entry.image !== previous.value?.image || !canRollback.value) return
  selectedImage.value = entry.image
  stage.value = 'confirm'
}
function backToHistory() { stage.value = 'history'; selectedImage.value = '' }

async function loadPreview(keepError = false) {
  const id = ++requestID, sourceID = props.sourceID
  backToHistory()
  loading.value = true
  preview.value = null
  if (!keepError) error.value = ''
  try {
    const response = await client.get<{ rollback: RollbackPreview }>(`/deployments/${encodeURIComponent(sourceID)}/rollback-preview`, { timeout: 35_000 })
    if (id === requestID && props.open && props.sourceID === sourceID) preview.value = response.data.rollback
  } catch (cause) {
    if (id === requestID && props.open) error.value = apiErrorMessage(cause)
  } finally { if (id === requestID) loading.value = false }
}
async function submit() {
  if (!canSubmit.value || !preview.value) return
  const sourceID = props.sourceID, generation = requestID, confirmation = rollbackConfirmation(preview.value)
  submitting.value = true
  error.value = ''
  try {
    const response = await client.post<{ deployment: RollbackRecord }>(`/deployments/${encodeURIComponent(sourceID)}/rollback`, confirmation, { timeout: 35_000 })
    if (!props.open || props.sourceID !== sourceID || generation !== requestID) return
    task.value = response.data.deployment
    emit('accepted', response.data.deployment)
  } catch (cause) {
    if (!props.open || props.sourceID !== sourceID || generation !== requestID) return
    error.value = apiErrorMessage(cause)
    if (isAxiosError(cause) && cause.response?.status === 409) {
      const reloadGeneration = requestID + 1
      await loadPreview(true)
      if (props.open && props.sourceID === sourceID && requestID === reloadGeneration) error.value = `${error.value} ${t('rollback.stale')}`
    }
  } finally { submitting.value = false }
}
watch(() => [props.open, props.sourceID] as const, ([open]) => {
  ++requestID
  preview.value = null; task.value = null; error.value = ''; loading.value = false
  stage.value = 'history'; selectedImage.value = ''
  if (open && props.sourceID) void loadPreview()
}, { immediate: true })
watch(() => props.records, records => {
  if (!props.open || !task.value) return
  const updated = records.find(record => record.id === task.value?.id)
  if (!updated) return
  const completed = running.value && !rollbackInProgress(updated)
  task.value = updated
  if (completed) emit('completed', updated)
}, { deep: true })
</script>

<template>
  <a-modal :open="open" :title="t(isStack ? 'rollback.stackTitle' : 'rollback.title')" centered :width="600"
    :mask-closable="!submitting" :closable="!submitting" :keyboard="!submitting" @cancel="emit('update:open', false)">
    <a-spin :spinning="loading">
      <div class="rollback-content">
        <div v-if="error" class="rollback-notice is-error" role="alert"><AlertTriangle :size="16" aria-hidden="true" />{{ error }}</div>
        <div v-if="!canExecute && !task" class="rollback-notice" role="status">{{ t('rollback.permission') }}</div>
        <template v-if="preview">
          <div v-if="task" class="rollback-notice" :class="'is-' + statusType" role="status">
            <AlertTriangle v-if="statusType === 'error'" :size="16" aria-hidden="true" />
            <span>{{ t('rollback.' + task.status) }}</span>
          </div>
          <div v-else-if="!preview.can_rollback" class="rollback-notice" role="status">
            <Info :size="16" aria-hidden="true" /><span>{{ preview.reason || t('rollback.unavailable') }}</span>
          </div>
          <p v-if="task?.error_message" class="is-error">{{ task.error_message }}</p>
          <dl class="rollback-context">
            <div v-for="[key, value] in context" :key="key">
              <dt>{{ t('rollback.' + key) }}</dt><dd v-copy-full-text>{{ value || '—' }}</dd>
            </div>
          </dl>
          <section v-for="item in comparisons" :key="item.service" class="rollback-service">
            <strong v-if="item.service" class="edo-meta">{{ item.service }}<span class="edo-tag">{{ t('rollback.replicas', { count: item.replicas }) }}</span></strong>
            <div class="rollback-compare">
              <template v-for="version in item.versions" :key="version.side">
                <ArrowRight v-if="version.side === 'target'" :size="16" class="rollback-arrow" aria-hidden="true" />
                <div class="rollback-version" :class="{ 'is-target': version.side === 'target' && preview.can_rollback }">
                  <span><Box :size="14" aria-hidden="true" />{{ t('rollback.' + version.side) }}</span>
                  <code>{{ version.label }}</code>
                  <small v-if="version.digest">{{ t('rollback.digest') }} <code>{{ version.digest }}</code></small>
                  <time v-if="version.createdAt" :datetime="version.createdAt">{{ formatDateTime(version.createdAt, locale) }}</time>
                </div>
              </template>
            </div>
          </section>
          <div v-if="!task && preview.can_rollback && canExecute" class="rollback-impact" :class="{ confirming: stage === 'confirm' }" role="status">
            <strong v-if="stage === 'confirm'">{{ t('rollback.confirmStep') }}</strong>
            <p>{{ t(isStack ? 'rollback.stackImpact' : preview.compose_service ? 'rollback.composeImpact' : isDocker ? 'rollback.dockerImpact' : 'rollback.impact') }}</p>
          </div>
          <details :key="preview.source_deployment_id" class="rollback-details">
            <summary><ChevronRight :size="14" aria-hidden="true" />{{ t('rollback.details') }}</summary>
            <dl>
              <template v-for="item in comparisons" :key="item.service">
                <template v-for="version in item.versions" :key="version.side">
                  <dt>{{ item.service }} {{ t('rollback.' + version.side) }}</dt>
                  <dd>
                    <code v-copy-full-text>{{ version.image || '—' }}</code>
                    <small v-if="version.id && version.id !== version.image">{{ t('rollback.imageID') }} <code v-copy-full-text>{{ version.id }}</code></small>
                  </dd>
                </template>
              </template>
              <dt>{{ t('rollback.source') }}</dt><dd v-copy-full-text>{{ preview.source_deployment_id }}</dd>
              <template v-if="preview.stack_previous_id"><dt>{{ t('rollback.stackPrevious') }}</dt><dd v-copy-full-text>{{ preview.stack_previous_id }}</dd></template>
              <template v-if="task"><dt>{{ t('rollback.task') }}</dt><dd v-copy-full-text>{{ task.id }}</dd></template>
            </dl>
          </details>
          <details v-if="!task && earlierHistory.length" class="rollback-details">
            <summary><ChevronRight :size="14" aria-hidden="true" />{{ t('rollback.history') }} ({{ earlierHistory.length }})</summary>
            <p>{{ t('rollback.onlyPrevious') }}</p>
            <ol class="rollback-history">
              <li v-for="entry in earlierHistory" :key="entry.id">
                <time v-if="entry.createdAt" :datetime="entry.createdAt">{{ formatDateTime(entry.createdAt, locale) }}</time>
                <code v-copy-full-text>{{ entry.image }}</code>
              </li>
            </ol>
          </details>
        </template>
      </div>
    </a-spin>
    <template #footer>
      <a-button v-if="stage === 'confirm' && !task && canExecute" :disabled="submitting" @click="backToHistory">{{ t('rollback.back') }}</a-button>
      <a-button v-else :disabled="submitting" @click="emit('update:open', false)">{{ t(task || !preview?.can_rollback || !canExecute ? 'rollback.close' : 'rollback.cancel') }}</a-button>
      <template v-if="!task && canExecute">
        <a-button v-if="error && !preview" :loading="loading" :disabled="submitting" @click="loadPreview()">{{ t('rollback.retry') }}</a-button>
        <a-button v-else-if="previous && stage === 'history'" class="edo-button-soft" data-tone="warning" :disabled="!canRollback" @click="pickRollback(previous)">
          <RotateCcw :size="14" aria-hidden="true" />{{ t('rollback.rollbackAction') }}
        </a-button>
        <a-button v-else-if="canSubmit || submitting" type="primary" danger :loading="submitting" :disabled="!canSubmit" @click="submit">{{ t('rollback.confirm') }}</a-button>
      </template>
    </template>
  </a-modal>
</template>

<style scoped>
.rollback-content {
  display: grid;
  grid-template-columns: minmax(0, 1fr);
  gap: 12px;
  min-height: 76px;
  max-height: min(64dvh, calc(100dvh - 154px));
  overflow: auto;
  padding: 4px 2px;
  color: var(--edo-text);
  font-size: 13px;
  overflow-wrap: anywhere;
}
.rollback-content :is(dl, dt, dd, p, ol) { margin: 0; }
.rollback-content code { color: inherit; font-size: 12px; white-space: normal; overflow-wrap: anywhere; }
.rollback-notice { display: flex; gap: 8px; align-items: flex-start; font-size: 14px; font-weight: 500; }
.rollback-notice svg { flex: none; margin-top: 3px; color: var(--edo-tabs-selected-color); }
.is-error, .is-error svg { color: var(--edo-button-danger-text); }
.is-success { color: var(--edo-button-soft-green-text); }
.rollback-context { display: flex; flex-wrap: wrap; gap: 5px 16px; }
.rollback-context > div { display: flex; gap: 6px; align-items: baseline; min-width: 0; }
.rollback-context dd { font-weight: 500; }
.rollback-content dt, .rollback-content time, .rollback-details p { flex: none; font-size: 12px; color: var(--edo-muted); }
.rollback-service { display: grid; gap: 6px; grid-template-columns: minmax(0, 1fr); }
.rollback-compare { display: flex; align-items: stretch; gap: 8px; }
.rollback-arrow { align-self: center; flex: none; color: var(--edo-muted); }
.rollback-version { flex: 1; min-width: 0; display: grid; gap: 4px; align-content: start; padding: 10px 12px; border-radius: 8px; background: var(--edo-surface-soft); }
.rollback-version span { display: flex; gap: 6px; align-items: center; font-size: 12px; }
.rollback-version code { font-size: 14px; font-weight: 600; }
.rollback-version.is-target { background: var(--edo-primary-soft); color: var(--edo-tabs-selected-color); }
.rollback-version small code { font-size: inherit; }
.rollback-version small, .rollback-version time { font-size: 12px; color: color-mix(in srgb, var(--edo-muted) 75%, var(--edo-text)); font-variant-numeric: tabular-nums; }
.rollback-impact.confirming { padding: 8px 12px; border-radius: 6px; background: var(--edo-button-soft-amber-bg); color: var(--edo-button-soft-amber-text); }
.rollback-details { min-width: 0; font-size: 12px; }
.rollback-details summary { display: flex; align-items: center; gap: 4px; min-height: 26px; width: fit-content; list-style: none; color: var(--edo-tabs-selected-color); cursor: pointer; }
.rollback-details summary::-webkit-details-marker { display: none; }
.rollback-details summary:focus-visible { outline: 2px solid var(--edo-primary); border-radius: 4px; }
.rollback-details[open] summary svg { transform: rotate(90deg); }
.rollback-details dl { display: grid; grid-template-columns: fit-content(32%) minmax(0, 1fr); gap: 6px 12px; padding-block: 6px; }
.rollback-details small { display: block; font-size: inherit; }
.rollback-history { padding: 0; list-style: none; }
.rollback-history li { display: grid; gap: 2px; padding-block: 6px; border-bottom: 1px solid var(--edo-border); }
@media (pointer: coarse) {
  .rollback-details summary { min-height: 44px; }
}
@media (max-width: 540px) {
  .rollback-compare { flex-direction: column; gap: 4px; }
  .rollback-arrow { transform: rotate(90deg); }
  .rollback-version { flex: auto; }
  .rollback-details dl { grid-template-columns: minmax(0, 1fr); }
}
</style>
