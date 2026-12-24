<script setup lang="ts">
import { computed, onBeforeUnmount, ref, watch } from 'vue'
import { isAxiosError } from 'axios'
import { useI18n } from 'vue-i18n'
import { message } from 'ant-design-vue'
import { useAuthStore } from '@/stores/auth'
import { apiErrorMessage, isMutationAcknowledged } from '@/api/resources'
import { getInfrastructureAuthorization, saveInfrastructureAuthorization, type InfrastructureAuthorization, type InfrastructureClusterGrant, type InfrastructureAuthorizationInput } from '@/api/projectInfrastructureAuthorization'

const props = defineProps<{ open: boolean; projectId: string; projectName?: string }>()
const emit = defineEmits<{ 'update:open': [value: boolean]; saved: [] }>()
const { t } = useI18n()
const text = (key: string) => t(`projectInfrastructureAuthorization.${key}`)
const auth = useAuthStore(), preview = ref<InfrastructureAuthorization>()
const namespaceText = ref<Record<string, string>>({}), loading = ref(false), saving = ref(false), error = ref(''), conflict = ref(false), confirming = ref(false)
let openedSelectedProject = ''
const selectedProject = () => { try { return localStorage.getItem('edo.project') || '' } catch { return '' } }
let epoch = 0, disposed = false, reader: AbortController | undefined, writer: AbortController | undefined
let submitted: InfrastructureAuthorizationInput | undefined
const identity = () => JSON.stringify([auth.user?.id, auth.user?.department_id, auth.user?.project_id, auth.user?.is_superuser, [...(auth.user?.permissions || [])].sort(), props.projectId])
const ready = computed(() => props.open && !!props.projectId && auth.authorizationState === 'ready' && !disposed)
const pickerOpen = ref(false), hostSearch = ref(''), pendingHostIDs = ref<string[]>([])
const allHosts = computed(() => [...(preview.value?.hosts ?? []), ...(preview.value?.additional_hosts ?? [])])
const selectedHosts = computed(() => allHosts.value.filter(host => host.selected))
const candidates = computed(() => allHosts.value.filter(host => !host.selected && host.available))
const matchingHosts = computed(() => {
  const term = hostSearch.value.trim().toLowerCase()
  return candidates.value.filter(host => [host.name, host.department_name].some(value => value?.toLowerCase().includes(term)))
})
const editable = computed(() => ready.value && !loading.value && !saving.value && !conflict.value)
const canEditHosts = computed(() => editable.value && preview.value?.can_assign_hosts)
const canSave = computed(() => editable.value && !pickerOpen.value && !!preview.value && (preview.value.can_assign_hosts || preview.value.can_assign_clusters) && !selectedHosts.value.some(host => !host.available))
function closePicker() {
  pickerOpen.value = false
  hostSearch.value = ''
  pendingHostIDs.value = []
}
function toggleHost(id: string, checked: boolean) {
  if (!canEditHosts.value || !pickerOpen.value) return
  pendingHostIDs.value = pendingHostIDs.value.filter(value => value !== id)
  if (checked) pendingHostIDs.value.push(id)
}
function addHosts() {
  if (!canEditHosts.value || !pickerOpen.value) return
  const ids = new Set(pendingHostIDs.value)
  for (const host of candidates.value) {
    if (ids.has(host.id)) host.selected = true
  }
  closePicker()
}
function invalidate() { closePicker(); epoch++; reader?.abort(); writer?.abort(); reader = undefined; writer = undefined; submitted = undefined; loading.value = false; saving.value = false; preview.value = undefined; namespaceText.value = {}; error.value = ''; conflict.value = false; confirming.value = false }
function close() { if (!saving.value) { invalidate(); emit('update:open', false) } }
function cancelConfirmation() { if (!saving.value) confirming.value = false }
function current(version: number, key: string, controller: AbortController) { return ready.value && epoch === version && identity() === key && selectedProject() === openedSelectedProject && !controller.signal.aborted }
function finishSave(warning?: string) {
  if (warning) message.warning(warning)
  else message.success(text('saved'))
  emit('saved')
  invalidate()
  emit('update:open', false)
}
function matchesSubmission(result: InfrastructureAuthorization, body: InfrastructureAuthorizationInput) {
  if (result.mode !== 'independent' || result.revision === body.revision) return false
  const hosts = new Set([...body.hosts, ...(body.added_host_ids ?? [])])
  const clusters = new Map(body.clusters.map(row => [row.id, row]))
  for (const host of result.hosts) {
    if (host.selected && (!host.available || !hosts.delete(host.id))) return false
  }
  for (const cluster of result.clusters) {
    if (!cluster.selected) continue
    const expected = clusters.get(cluster.id)
    if (!expected || !cluster.available || expected.all_namespaces !== cluster.all_namespaces) return false
    const names = new Set(cluster.namespaces)
    if (names.size !== expected.namespaces.length || !expected.namespaces.every(name => names.has(name))) return false
    clusters.delete(cluster.id)
  }
  return !hosts.size && !clusters.size
}
async function load() {
  if (!ready.value || saving.value) return
  closePicker()
  reader?.abort(); const controller = new AbortController(), version = ++epoch, key = identity(), project = props.projectId
  reader = controller; loading.value = true; error.value = ''
  try {
    const result = await getInfrastructureAuthorization(project, controller.signal)
    if (!current(version, key, controller)) return
    if (result.project_id !== project) { error.value = text('projectChanged'); return }
    // 权限通知可能先于写入回执。只用新权限下的完整快照核对，不能重发写入或覆盖未确认的草稿。
    if (submitted) {
      if (matchesSubmission(result, submitted)) finishSave()
      else error.value = text('writeUnknown')
      return
    }
    preview.value = result; namespaceText.value = Object.fromEntries(result.clusters.map(cluster => [cluster.id, cluster.namespaces.join('\n')]))
    conflict.value = false; confirming.value = false
  } catch (cause) { if (current(version, key, controller)) error.value = apiErrorMessage(cause) }
  finally { if (reader === controller) { reader = undefined; submitted = undefined; loading.value = false } }
}
function namespaces(cluster: InfrastructureClusterGrant) { return [...new Set((namespaceText.value[cluster.id] || '').split(/[\s,，]+/).filter(Boolean))] }
function namespaceError(cluster: InfrastructureClusterGrant) {
  if (!cluster.selected || cluster.all_namespaces) return ''
  const values = namespaces(cluster)
  return !values.length ? text('namespaceRequired') : values.some(value => value.length > 63 || !/^[a-z0-9](?:[-a-z0-9]*[a-z0-9])?$/.test(value)) ? text('namespaceInvalid') : ''
}
function requestSave() {
  if (!canSave.value || !preview.value) return
  if (preview.value.clusters.some(cluster => namespaceError(cluster))) { error.value = text('fixNamespaces'); return }
  if (preview.value.mode === 'inherited') confirming.value = true
  else void save()
}
async function save() {
  if (!canSave.value || !preview.value) return
  const version = epoch, key = identity(), project = props.projectId, controller = new AbortController()
  const body: InfrastructureAuthorizationInput = { revision: preview.value.revision, hosts: preview.value.hosts.filter(host => host.selected).map(host => host.id), clusters: preview.value.clusters.filter(cluster => cluster.selected).map(cluster => ({ id: cluster.id, all_namespaces: cluster.all_namespaces, namespaces: cluster.all_namespaces ? [] : namespaces(cluster) })) }
  const added = preview.value.additional_hosts?.filter(host => host.selected).map(host => host.id)
  if (added?.length) body.added_host_ids = added
  writer = controller; submitted = body; saving.value = true; error.value = ''
  try {
    const response = await saveInfrastructureAuthorization(project, body, controller.signal)
    if (!current(version, key, controller)) return
    finishSave(response.status === 202 ? response.data.message : undefined)
  } catch (cause) {
    if (!current(version, key, controller)) return
    if (isMutationAcknowledged(cause)) { finishSave(); return }
    const unknown = isAxiosError(cause) && !cause.response
    error.value = unknown ? text('writeUnknown') : apiErrorMessage(cause)
    conflict.value = unknown || isAxiosError(cause) && cause.response?.status === 409
    confirming.value = false
  } finally { if (writer === controller) { writer = undefined; submitted = undefined; saving.value = false } }
}
watch([() => props.open, identity], () => { invalidate(); openedSelectedProject = selectedProject(); if (ready.value) void load() }, { immediate: true, flush: 'sync' })
watch(() => auth.authorizationState, state => {
  if (state !== 'ready') {
    epoch++; reader?.abort(); reader = undefined; loading.value = false; confirming.value = false
    if (writer) { writer.abort(); writer = undefined; saving.value = false; conflict.value = true }
    if (submitted && state === 'unavailable') { submitted = undefined; error.value = text('writeUnknown') }
  } else if (props.open && (!preview.value || submitted)) void load()
}, { flush: 'sync' })
function projectChanged() { if (props.open && selectedProject() !== openedSelectedProject) { invalidate(); emit('update:open', false) } }
function storageChanged(event: StorageEvent) { if (!event.key || event.key === 'edo.project') projectChanged() }
if (typeof window !== 'undefined') { window.addEventListener('edo:projects-changed', projectChanged); window.addEventListener('storage', storageChanged) }
onBeforeUnmount(() => { disposed = true; invalidate(); if (typeof window !== 'undefined') { window.removeEventListener('edo:projects-changed', projectChanged); window.removeEventListener('storage', storageChanged) } })
</script>

<template>
  <a-drawer :open="open" :width="'min(720px, 100vw)'" class="resource-detail-drawer infrastructure-authorization-drawer" :closable="!saving" :mask-closable="!saving" :keyboard="!saving && !pickerOpen && !confirming" :body-style="{ padding: 0, overflowY: 'auto', background: 'var(--edo-bg)' }" @close="close">
    <template #title><div class="edo-meta">{{ text('title') }}<span v-if="projectName" class="edo-tag">{{ projectName }}</span></div></template>
    <div class="authorization-body" :aria-busy="loading || saving">
      <p v-if="preview?.mode === 'inherited'" class="authorization-mode">{{ text('inherited') }}</p>
      <p v-else-if="preview" class="authorization-mode">{{ text('independent') }}</p>
      <div class="authorization-feedback" aria-live="polite"><span v-if="error" role="alert">{{ error }}</span><span v-else-if="loading">{{ text('loading') }}</span><span v-else-if="!ready">{{ text('checking') }}</span></div>
      <template v-if="preview">
        <section class="authorization-section" aria-labelledby="infrastructure-hosts-title">
          <div class="host-actions">
            <h3 id="infrastructure-hosts-title">{{ text('hosts') }} <span class="edo-tag">{{ selectedHosts.length }}</span></h3>
            <a-button v-if="preview.can_assign_hosts" size="small" class="edo-button-soft" data-tone="add" :disabled="!canEditHosts" @click="pickerOpen = true">{{ text('addHosts') }}</a-button>
          </div>
          <p v-if="!selectedHosts.length" class="authorization-empty">{{ text('noHosts') }}</p>
          <div v-for="host in selectedHosts" :key="host.id" class="authorization-row">
            <span class="host-name">{{ host.name }}</span>
            <span v-if="host.department_name" class="authorization-stale">{{ host.department_name }}</span>
            <span v-if="!host.available" class="authorization-stale">{{ text('staleHost') }}</span>
            <a-button v-if="preview.can_assign_hosts" type="link" size="small" :aria-label="text('remove') + ' ' + host.name" :disabled="!canEditHosts" @click="host.selected = false">{{ text('remove') }}</a-button>
          </div>
        </section>
        <section class="authorization-section" aria-labelledby="infrastructure-clusters-title">
          <h3 id="infrastructure-clusters-title">{{ text('clusters') }}</h3>
          <p v-if="!preview.clusters.length" class="authorization-empty">{{ text('noClusters') }}</p>
          <div v-for="cluster in preview.clusters" :key="cluster.id" class="authorization-cluster">
            <a-checkbox v-model:checked="cluster.selected" :disabled="saving || loading || conflict || !ready || !preview.can_assign_clusters || !cluster.available && !cluster.selected">{{ cluster.name }}</a-checkbox>
            <span v-if="!cluster.available" class="authorization-stale">{{ text('unavailable') }}</span>
            <div v-if="cluster.selected && cluster.available" class="authorization-namespace">
              <a-checkbox v-model:checked="cluster.all_namespaces" :disabled="saving || loading || conflict || !ready || !preview.can_assign_clusters">{{ text('allNamespaces') }}</a-checkbox>
              <template v-if="!cluster.all_namespaces">
                <label :for="`infrastructure-namespaces-${cluster.id}`">{{ text('namespaces') }}</label>
                <a-textarea :id="`infrastructure-namespaces-${cluster.id}`" v-model:value="namespaceText[cluster.id]" :auto-size="{ minRows: 2, maxRows: 5 }" :placeholder="text('namespacePlaceholder')" :disabled="saving || loading || conflict || !ready || !preview.can_assign_clusters" :aria-invalid="Boolean(namespaceError(cluster))" :aria-describedby="`infrastructure-namespace-error-${cluster.id}`" />
                <span :id="`infrastructure-namespace-error-${cluster.id}`" class="authorization-field-error">{{ namespaceError(cluster) }}</span>
              </template>
            </div>
          </div>
        </section>
      </template>
    </div>
    <template #footer><div class="authorization-footer"><a-button :disabled="saving" @click="close">{{ text('cancel') }}</a-button><a-button v-if="conflict || error" :disabled="saving || loading || !ready" @click="load">{{ text('reload') }}</a-button><a-button type="primary" :loading="saving" :disabled="!canSave" @click="requestSave">{{ text('save') }}</a-button></div></template>
  </a-drawer>
  <a-modal :open="pickerOpen" :title="text('addHosts')" centered @cancel="closePicker">
    <p class="host-impact">{{ text('hostImpact') }}</p>
    <a-input v-if="candidates.length" v-model:value="hostSearch" allow-clear :placeholder="text('searchHosts')" :aria-label="text('searchHosts')" />
    <div v-if="matchingHosts.length" class="host-picker" role="group" :aria-label="text('addHosts')">
      <a-checkbox v-for="host in matchingHosts" :key="host.id" :checked="pendingHostIDs.includes(host.id)" :disabled="!canEditHosts" @change="toggleHost(host.id, $event.target.checked)">
        <span class="host-name">{{ host.name }}</span><span class="host-department">{{ host.department_name }}</span>
      </a-checkbox>
    </div>
    <a-empty v-else :description="text(candidates.length ? 'noMatches' : 'noCandidates')" />
    <template #footer>
      <div class="authorization-footer">
        <a-button @click="closePicker">{{ text('cancel') }}</a-button>
        <a-button type="primary" :disabled="!canEditHosts || !pendingHostIDs.length" @click="addHosts">{{ text('add') }}<span v-if="pendingHostIDs.length"> ({{ pendingHostIDs.length }})</span></a-button>
      </div>
    </template>
  </a-modal>
  <a-modal :open="confirming" :title="text('enable')" centered :closable="!saving" :mask-closable="false" :keyboard="!saving" @cancel="cancelConfirmation">
    <p class="authorization-impact">{{ text('impact') }}</p>
    <p class="authorization-impact">{{ text('runningImpact') }}</p>
    <template #footer><a-button :disabled="saving" @click="cancelConfirmation">{{ text('cancel') }}</a-button><a-button type="primary" :disabled="!canSave" :loading="saving" @click="save">{{ text('confirmEnable') }}</a-button></template>
  </a-modal>
</template>

<style scoped>
.authorization-body{padding:16px;color:var(--edo-text);font-size:13px}.authorization-mode{margin:0;line-height:1.7;color:var(--edo-muted)}.authorization-feedback{min-height:40px;display:flex;align-items:center;color:var(--edo-muted);overflow-wrap:anywhere}.authorization-feedback [role=alert],.authorization-field-error{color:var(--edo-button-danger-text)}.authorization-section{border-top:1px solid var(--edo-border);padding:16px 0}.authorization-section h3{margin:0 0 12px;font-size:13px;font-weight:600}.authorization-row{display:flex;flex-wrap:wrap;align-items:center;gap:8px;padding:8px 0}.authorization-row :deep(.ant-checkbox-wrapper),.authorization-cluster :deep(.ant-checkbox-wrapper){font-size:13px;color:var(--edo-text);overflow-wrap:anywhere}.authorization-stale,.authorization-empty{font-size:12px;color:var(--edo-muted)}.authorization-cluster{padding:12px 0;border-bottom:1px solid var(--edo-border)}.authorization-cluster:last-child{border-bottom:0}.authorization-namespace{display:grid;gap:8px;margin:12px 0 0 24px}.authorization-namespace label{font-size:12px;color:var(--edo-muted)}.authorization-field-error{min-height:20px;font-size:12px;line-height:1.6}.authorization-footer{display:flex;justify-content:flex-end;gap:8px}.authorization-impact{line-height:1.8;color:var(--edo-text)}@media(max-width:600px){.authorization-body{padding:12px}.authorization-namespace{margin-left:12px}}
.authorization-feedback:empty{min-height:12px}
.host-actions{display:flex;align-items:center;justify-content:space-between;gap:8px;flex-wrap:wrap;margin-bottom:8px}
.host-actions h3{display:flex;align-items:center;gap:6px;margin:0}
.authorization-row{padding:8px 10px;background:var(--edo-surface);border-radius:6px;margin-bottom:4px}
.authorization-row .ant-btn{margin-inline-start:auto}
.host-name,.authorization-stale,.host-department,.edo-tag{overflow-wrap:anywhere;min-width:0}
.host-impact,.host-department{font-size:12px;line-height:1.6;color:var(--edo-muted)}
.host-picker{display:flex;flex-direction:column;gap:4px;margin-top:12px;max-height:min(360px,45vh);overflow-y:auto;width:100%}
.host-picker :deep(.ant-checkbox-wrapper){display:flex;align-items:center;padding:9px 10px;margin:0;border-radius:6px;font-size:13px}
.host-picker :deep(.ant-checkbox-wrapper:hover),.host-picker :deep(.ant-checkbox-wrapper-checked){background:var(--edo-bg)}
.host-picker :deep(.ant-checkbox + span){flex:1;display:flex;justify-content:space-between;gap:8px;flex-wrap:wrap;min-width:0}
</style>
