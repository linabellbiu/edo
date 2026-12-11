<script setup lang="ts">
import { computed, onBeforeUnmount, ref, watch } from 'vue'
import { isAxiosError } from 'axios'
import { useI18n } from 'vue-i18n'
import { message } from 'ant-design-vue'
import { useAuthStore } from '@/stores/auth'
import { apiErrorMessage, isMutationAcknowledged } from '@/api/resources'
import { getInfrastructureAuthorization, saveInfrastructureAuthorization, type InfrastructureAuthorization, type InfrastructureClusterGrant, type InfrastructureAuthorizationInput } from '@/api/projectInfrastructureAuthorization'

const props = defineProps<{ open: boolean; projectId: string }>()
const emit = defineEmits<{ 'update:open': [value: boolean]; saved: [] }>()
const { t } = useI18n()
const text = (key: string) => t(`projectInfrastructureAuthorization.${key}`)
const auth = useAuthStore(), preview = ref<InfrastructureAuthorization>()
const namespaceText = ref<Record<string, string>>({}), loading = ref(false), saving = ref(false), error = ref(''), conflict = ref(false), confirming = ref(false)
let openedSelectedProject = ''
const selectedProject = () => { try { return localStorage.getItem('edo.project') || '' } catch { return '' } }
let epoch = 0, disposed = false, reader: AbortController | undefined, writer: AbortController | undefined
const identity = () => JSON.stringify([auth.user?.id, auth.user?.department_id, auth.user?.project_id, auth.user?.is_superuser, [...(auth.user?.permissions || [])].sort(), props.projectId])
const ready = computed(() => props.open && !!props.projectId && auth.authorizationState === 'ready' && !disposed)
const canSave = computed(() => ready.value && !!preview.value && !loading.value && !saving.value && !conflict.value && (preview.value.can_assign_hosts || preview.value.can_assign_clusters))
function invalidate() { epoch++; reader?.abort(); writer?.abort(); reader = undefined; writer = undefined; loading.value = false; saving.value = false; preview.value = undefined; namespaceText.value = {}; error.value = ''; conflict.value = false; confirming.value = false }
function close() { if (!saving.value) { invalidate(); emit('update:open', false) } }
function cancelConfirmation() { if (!saving.value) confirming.value = false }
function current(version: number, key: string, controller: AbortController) { return ready.value && epoch === version && identity() === key && !controller.signal.aborted }
async function load() {
  if (!ready.value || saving.value) return
  reader?.abort(); const controller = new AbortController(), version = ++epoch, key = identity(), project = props.projectId
  reader = controller; loading.value = true; error.value = ''
  try {
    const result = await getInfrastructureAuthorization(project, controller.signal)
    if (!current(version, key, controller)) return
    if (result.project_id !== project) { error.value = text('projectChanged'); return }
    preview.value = result; namespaceText.value = Object.fromEntries(result.clusters.map(cluster => [cluster.id, cluster.namespaces.join('\n')]))
    conflict.value = false; confirming.value = false
  } catch (cause) { if (current(version, key, controller)) error.value = apiErrorMessage(cause) }
  finally { if (reader === controller) { reader = undefined; loading.value = false } }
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
  writer = controller; saving.value = true; error.value = ''
  try {
    await saveInfrastructureAuthorization(project, body, controller.signal)
    if (!current(version, key, controller)) return
    message.success(text('saved')); emit('saved'); invalidate(); emit('update:open', false)
  } catch (cause) {
    if (current(version, key, controller)) { error.value = apiErrorMessage(cause); conflict.value = isMutationAcknowledged(cause) || isAxiosError(cause) && (!cause.response || cause.response.status === 409); if (isAxiosError(cause) && !cause.response) error.value = text('writeUnknown'); confirming.value = false }
  } finally { if (writer === controller) { writer = undefined; saving.value = false } }
}
watch([() => props.open, identity], () => { invalidate(); openedSelectedProject = selectedProject(); if (ready.value) void load() }, { immediate: true, flush: 'sync' })
watch(() => auth.authorizationState, state => {
  if (state !== 'ready') {
    epoch++; reader?.abort(); reader = undefined; loading.value = false; confirming.value = false
    if (writer) { writer.abort(); writer = undefined; saving.value = false; conflict.value = true; error.value = text('writeUnknown') }
  } else if (props.open && !preview.value) void load()
}, { flush: 'sync' })
function projectChanged() { if (props.open && selectedProject() !== openedSelectedProject) { invalidate(); emit('update:open', false) } }
function storageChanged(event: StorageEvent) { if (!event.key || event.key === 'edo.project') projectChanged() }
if (typeof window !== 'undefined') { window.addEventListener('edo:projects-changed', projectChanged); window.addEventListener('storage', storageChanged) }
onBeforeUnmount(() => { disposed = true; invalidate(); if (typeof window !== 'undefined') { window.removeEventListener('edo:projects-changed', projectChanged); window.removeEventListener('storage', storageChanged) } })
</script>

<template>
  <a-drawer :open="open" :title="text('title')" :width="'min(720px, 100vw)'" class="resource-detail-drawer infrastructure-authorization-drawer" :closable="!saving" :mask-closable="!saving" :keyboard="!saving" :body-style="{ padding: 0, overflowY: 'auto', background: 'var(--edo-bg)' }" @close="close">
    <div class="authorization-body" :aria-busy="loading || saving">
      <p v-if="preview?.mode === 'inherited'" class="authorization-mode">{{ text('inherited') }}</p>
      <p v-else-if="preview" class="authorization-mode">{{ text('independent') }}</p>
      <div class="authorization-feedback" aria-live="polite"><span v-if="error" role="alert">{{ error }}</span><span v-else-if="loading">{{ text('loading') }}</span><span v-else-if="!ready">{{ text('checking') }}</span></div>
      <template v-if="preview">
        <section class="authorization-section" aria-labelledby="infrastructure-hosts-title">
          <h3 id="infrastructure-hosts-title">{{ text('hosts') }}</h3>
          <p v-if="!preview.hosts.length" class="authorization-empty">{{ text('noHosts') }}</p>
          <div v-for="host in preview.hosts" :key="host.id" class="authorization-row">
            <a-checkbox v-model:checked="host.selected" :disabled="saving || loading || conflict || !ready || !preview.can_assign_hosts || !host.available && !host.selected">{{ host.name }}</a-checkbox>
            <span v-if="!host.available" class="authorization-stale">{{ text('unavailable') }}</span>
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
  <a-modal :open="confirming" :title="text('enable')" centered :closable="!saving" :mask-closable="false" :keyboard="!saving" @cancel="cancelConfirmation">
    <p class="authorization-impact">{{ text('impact') }}</p>
    <p class="authorization-impact">{{ text('runningImpact') }}</p>
    <template #footer><a-button :disabled="saving" @click="cancelConfirmation">{{ text('cancel') }}</a-button><a-button type="primary" :disabled="!canSave" :loading="saving" @click="save">{{ text('confirmEnable') }}</a-button></template>
  </a-modal>
</template>

<style scoped>
.authorization-body{padding:16px;color:var(--edo-text);font-size:13px}.authorization-mode{margin:0;line-height:1.7;color:var(--edo-muted)}.authorization-feedback{min-height:40px;display:flex;align-items:center;color:var(--edo-muted);overflow-wrap:anywhere}.authorization-feedback [role=alert],.authorization-field-error{color:var(--edo-button-danger-text)}.authorization-section{border-top:1px solid var(--edo-border);padding:16px 0}.authorization-section h3{margin:0 0 12px;font-size:13px;font-weight:600}.authorization-row{display:flex;flex-wrap:wrap;align-items:center;gap:8px;padding:8px 0}.authorization-row :deep(.ant-checkbox-wrapper),.authorization-cluster :deep(.ant-checkbox-wrapper){font-size:13px;color:var(--edo-text);overflow-wrap:anywhere}.authorization-stale,.authorization-empty{font-size:12px;color:var(--edo-muted)}.authorization-cluster{padding:12px 0;border-bottom:1px solid var(--edo-border)}.authorization-cluster:last-child{border-bottom:0}.authorization-namespace{display:grid;gap:8px;margin:12px 0 0 24px}.authorization-namespace label{font-size:12px;color:var(--edo-muted)}.authorization-field-error{min-height:20px;font-size:12px;line-height:1.6}.authorization-footer{display:flex;justify-content:flex-end;gap:8px}.authorization-impact{line-height:1.8;color:var(--edo-text)}@media(max-width:600px){.authorization-body{padding:12px}.authorization-namespace{margin-left:12px}}
</style>
