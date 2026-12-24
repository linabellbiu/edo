<script setup lang="ts">
import { computed, onBeforeUnmount, ref, watch } from 'vue'
import { isAxiosError } from 'axios'
import { RefreshCw } from 'lucide-vue-next'
import { message } from 'ant-design-vue'
import { useI18n } from 'vue-i18n'
import client from '@/api/client'
import { apiErrorMessage, isMutationAcknowledged } from '@/api/resources'
import { useAuthStore } from '@/stores/auth'
import ResourceTable from '@/components/ResourceTable.vue'
import KubeEditorSelect from '@/components/KubeEditorSelect.vue'
import type { ProjectResource, ProjectResourceKind, ProjectResourceList } from '@/types/projectResources'

const props = defineProps<{ open: boolean; project?: { id: string; name: string } }>()
const emit = defineEmits<{ 'update:open': [value: boolean]; changed: [projectID: string] }>()
const { t, te } = useI18n(), auth = useAuthStore()
const rows = ref<ProjectResource[]>([]), kinds = ref<ProjectResourceKind[]>([]), total = ref(0)
const kind = ref(''), query = ref(''), search = ref(''), includeRemoved = ref(false), page = ref(1), pageSize = ref(10)
const loading = ref(false), refreshing = ref(false), saving = ref(false), error = ref(''), loadedIdentity = ref('')
const confirmation = ref<{ item: ProjectResource; projectID: string; projectName: string; identity: string }>()
const confirmationError = ref(''), reloadRequired = ref(false)
let disposed = false, epoch = 0, openedIdentity = '', readController: AbortController | undefined, writeController: AbortController | undefined
function selectedProject() { try { return localStorage.getItem('edo.project') || '' } catch { return '' } }
function identity() {
  return JSON.stringify([auth.user?.id, auth.user?.department_id, auth.user?.project_id, auth.user?.is_superuser, [...(auth.user?.permissions || [])].sort(), selectedProject(), props.project?.id])
}
function activeProject() {
  return Boolean(props.project?.id && props.project.id === auth.user?.project_id && props.project.id === selectedProject())
}
const ready = computed(() => !disposed && props.open && activeProject() && auth.authorizationState === 'ready' && auth.canAny(['project.resource.read']))
const listIdentity = () => JSON.stringify([identity(), kind.value, search.value, includeRemoved.value, page.value, pageSize.value])
const resourceRows = computed(() => rows.value.map(item => ({ ...item, resource_key: `${item.kind}:${item.id}` })))
const kindOptions = computed(() => [{ value: '', label: t('projectResources.allKinds') }, ...kinds.value.map(item => ({ value: item.kind, label: `${kindLabel(item.kind)} (${item.count})` }))])
const columns = computed(() => [{ key: 'name', label: t('projectResources.name') }, { key: 'kind', label: t('projectResources.kind'), width: '170px' }, { key: 'association', label: t('projectResources.association'), width: '150px' }])
function kindLabel(value: string) { const key = `projectResources.kinds.${value}`; return te?.(key) ? t(key) : kinds.value.find(item => item.kind === value)?.label || value }
function current(epochValue: number, identityValue: string) { return ready.value && epoch === epochValue && identity() === identityValue }
function cancelConfirmation() { if (!saving.value) { confirmation.value = undefined; confirmationError.value = ''; reloadRequired.value = false } }
function invalidate() {
  epoch++; readController?.abort(); writeController?.abort(); readController = undefined; writeController = undefined
  loading.value = false; refreshing.value = false; saving.value = false; rows.value = []; kinds.value = []; total.value = 0; loadedIdentity.value = ''; error.value = ''
  confirmation.value = undefined; confirmationError.value = ''; reloadRequired.value = false
}
function close() { if (!saving.value) { invalidate(); emit('update:open', false) } }
async function load(manual = false) {
  readController?.abort()
  if (!ready.value || !activeProject()) return
  const controller = new AbortController(), requestEpoch = epoch, requestIdentity = identity(), filterIdentity = listIdentity(), projectID = props.project!.id
  readController = controller; loading.value = true; refreshing.value = manual; error.value = ''
  const valid = () => !controller.signal.aborted && current(requestEpoch, requestIdentity) && filterIdentity === listIdentity()
  try {
    const { data } = await client.get<ProjectResourceList>(`/projects/${encodeURIComponent(projectID)}/resources`, {
      headers: { 'X-EDO-Project-ID': projectID },
      params: { kind: kind.value || undefined, q: search.value || undefined, page: page.value, page_size: pageSize.value, include_removed: includeRemoved.value }, signal: controller.signal,
    })
    if (!valid()) return
    if (data.project_id !== projectID) { error.value = t('projectResources.contextChanged'); return }
    rows.value = data.resources || []; kinds.value = data.kinds || []; total.value = data.total; loadedIdentity.value = filterIdentity
    if (data.page > 0 && data.page !== page.value) page.value = data.page
  } catch (cause) { if (valid()) error.value = apiErrorMessage(cause) }
  finally { if (readController === controller) { readController = undefined; loading.value = false; refreshing.value = false } }
}
function searchResources() { search.value = query.value.trim(); page.value = 1 }
function changeKind(value: unknown) { if (!saving.value) { kind.value = typeof value === 'string' ? value : ''; page.value = 1 } }
function changeRemoved(value: boolean) { if (!saving.value) { includeRemoved.value = value; page.value = 1 } }
function changePage(value: number, size: number) { if (!saving.value) { page.value = size === pageSize.value ? value : 1; pageSize.value = size } }
function requestAssociation(item: ProjectResource) {
  if (!ready.value || loading.value || saving.value || !item.can_change || !item.revision || loadedIdentity.value !== listIdentity()) return
  const saved = rows.value.find(row => row.kind === item.kind && row.id === item.id && row.revision === item.revision)
  if (!saved) return
  confirmation.value = { item: { ...saved }, projectID: props.project!.id, projectName: props.project!.name, identity: identity() }; confirmationError.value = ''; reloadRequired.value = false
}
async function saveAssociation() {
  const target = confirmation.value
  if (!target || saving.value || reloadRequired.value || !ready.value || identity() !== target.identity || !target.item.can_change) return
  const requestEpoch = epoch, controller = new AbortController(), associated = target.item.association === 'removed'
  writeController = controller; saving.value = true; confirmationError.value = ''
  const valid = () => !controller.signal.aborted && current(requestEpoch, target.identity) && confirmation.value === target
  try {
    await client.put(`/projects/${encodeURIComponent(target.projectID)}/resources/${encodeURIComponent(target.item.kind)}/${encodeURIComponent(target.item.id)}/association`, { associated, revision: target.item.revision }, { headers: { 'X-EDO-Project-ID': target.projectID }, signal: controller.signal })
    if (!valid()) return
    message.success(t(associated ? 'projectResources.restoredSuccess' : 'projectResources.removedSuccess'))
    confirmation.value = undefined; emit('changed', target.projectID)
    await load()
  } catch (cause) {
    if (valid()) { confirmationError.value = apiErrorMessage(cause); reloadRequired.value = isMutationAcknowledged(cause) || isAxiosError(cause) && cause.response?.status === 409 }
  } finally { if (writeController === controller) { writeController = undefined; saving.value = false } }
}
async function reloadConfirmation() { if (!saving.value) { cancelConfirmation(); await load(true) } }
watch(listIdentity, () => { if (ready.value) void load() }, { flush: 'post' })
watch(() => props.open, value => {
  invalidate()
  if (value) { openedIdentity = identity(); kind.value = ''; query.value = ''; search.value = ''; includeRemoved.value = false; page.value = 1; pageSize.value = 10; if (ready.value) void load() }
}, { immediate: true, flush: 'sync' })
watch(identity, (_value, previous) => { if (previous !== undefined && props.open) { invalidate(); emit('update:open', false) } }, { flush: 'sync' })
watch(() => auth.authorizationState, state => {
  if (state !== 'ready') { readController?.abort(); loading.value = false; refreshing.value = false; writeController?.abort(); confirmation.value = undefined }
  else if (props.open && loadedIdentity.value !== listIdentity()) void load()
}, { flush: 'sync' })
function checkStorage(event: Event) { if (event.type === 'storage' && (event as StorageEvent).key && (event as StorageEvent).key !== 'edo.project') return; if (props.open && openedIdentity !== identity()) { invalidate(); emit('update:open', false) } }
if (typeof window !== 'undefined') { window.addEventListener('edo:projects-changed', checkStorage); window.addEventListener('storage', checkStorage) }
onBeforeUnmount(() => { disposed = true; invalidate(); if (typeof window !== 'undefined') { window.removeEventListener('edo:projects-changed', checkStorage); window.removeEventListener('storage', checkStorage) } })
</script>

<template>
  <a-drawer :open="open" :width="'min(1060px, 96vw)'" class="resource-detail-drawer project-resources-drawer" :closable="!saving" :mask-closable="!saving" :keyboard="!saving" :body-style="{ padding: 0, background: 'var(--edo-bg)' }" @close="close">
    <template #title><div class="project-resource-title"><strong>{{ project?.name }}</strong><span>{{ t('projectResources.title') }}</span></div></template>
    <div class="project-resource-body">
      <div class="project-resource-filters">
        <KubeEditorSelect :active="open" :value="kind" :options="kindOptions" :aria-label="t('projectResources.kind')" class="project-resource-kind" :disabled="saving" @update:value="changeKind" />
        <a-input-search v-model:value="query" allow-clear :placeholder="t('projectResources.search')" :aria-label="t('projectResources.search')" :disabled="saving" @search="searchResources" />
        <a-checkbox :checked="includeRemoved" :disabled="saving" @update:checked="changeRemoved">{{ t('projectResources.includeRemoved') }}</a-checkbox>
        <a-button :disabled="saving || loading || !ready" :class="{ 'is-busy': refreshing }" :aria-busy="refreshing" :aria-label="t('projectResources.refresh')" @click="load(true)"><RefreshCw :size="15" aria-hidden="true" /></a-button>
      </div>
      <div class="project-resource-feedback" aria-live="polite"><span v-if="!ready" role="alert">{{ t('projectResources.noPermission') }}</span><template v-else-if="error"><span role="alert">{{ error }}</span><a-button type="link" size="small" :disabled="loading" @click="load(true)">{{ t('projectResources.retry') }}</a-button></template><span v-else-if="loading && !rows.length">{{ t('projectResources.loading') }}</span></div>
      <ResourceTable :rows="resourceRows" row-key="resource_key" :columns="columns" :details="false" :pagination="false" keep-header :empty-text="loading ? t('projectResources.loading') : t('projectResources.empty')" :aria-busy="loading">
        <template #cell-kind="{ row }">{{ kindLabel(String(row.kind)) }}</template>
        <template #cell-association="{ row }"><span class="project-association-tag" :class="{ removed: row.association === 'removed' }">{{ t(`projectResources.${row.association}`) }}</span></template>
        <template #actions="{ row }"><a-button v-if="row.can_change" size="small" :class="row.association === 'removed' ? 'edo-button-soft' : undefined" :data-tone="row.association === 'removed' ? 'success' : undefined" :disabled="saving || loading || !ready" @click="requestAssociation(row as ProjectResource)">{{ t(row.association === 'removed' ? 'projectResources.restore' : 'projectResources.remove') }}</a-button><span v-else class="project-resource-readonly">—</span></template>
      </ResourceTable>
      <div class="project-resource-pagination"><a-pagination :current="page" :page-size="pageSize" :total="total" show-size-changer :page-size-options="['10', '20', '50', '100']" :disabled="saving" :show-total="(count: number) => t('projectResources.total', { count })" @change="changePage" /></div>
    </div>
    <template #footer><div class="project-resource-footer"><a-button :disabled="saving" @click="close">{{ t('projectResources.close') }}</a-button></div></template>
  </a-drawer>
  <a-modal :open="Boolean(confirmation)" :title="t(confirmation?.item.association === 'removed' ? 'projectResources.confirmRestore' : 'projectResources.confirmRemove')" :closable="!saving" :mask-closable="false" :keyboard="!saving" @cancel="cancelConfirmation">
    <template v-if="confirmation"><dl class="project-resource-confirm-facts"><div><dt>{{ t('projectResources.project') }}</dt><dd>{{ confirmation.projectName }}</dd></div><div><dt>{{ t('projectResources.resource') }}</dt><dd>{{ confirmation.item.name }}</dd></div><div><dt>{{ t('projectResources.kind') }}</dt><dd>{{ kindLabel(confirmation.item.kind) }}</dd></div></dl><p class="project-resource-impact">{{ t(confirmation.item.association === 'removed' ? 'projectResources.restoreHint' : 'projectResources.removeHint') }}</p></template>
    <div class="project-resource-confirm-feedback" aria-live="polite"><span v-if="confirmationError" role="alert">{{ confirmationError }}</span></div>
    <template #footer><a-button :disabled="saving" @click="cancelConfirmation">{{ t('projectResources.cancel') }}</a-button><a-button v-if="reloadRequired" :disabled="saving" @click="reloadConfirmation">{{ t('projectResources.refresh') }}</a-button><a-button v-else type="primary" :loading="saving" :disabled="!ready" @click="saveAssociation">{{ t(confirmation?.item.association === 'removed' ? 'projectResources.restore' : 'projectResources.remove') }}</a-button></template>
  </a-modal>
</template>

<style scoped>
.project-resource-title{display:flex;align-items:baseline;gap:12px;min-width:0}.project-resource-title strong{font-size:14px;font-weight:600;overflow-wrap:anywhere}.project-resource-title span{font-size:12px;font-weight:400;color:var(--edo-muted);flex:none}.project-resource-body{padding:16px}.project-resource-filters{display:flex;align-items:center;flex-wrap:wrap;gap:10px}.project-resource-kind{width:190px;flex:0 1 190px}.project-resource-filters>.ant-input-search{width:290px;flex:1 1 200px;max-width:360px}.project-resource-filters>.ant-checkbox-wrapper{margin-inline:0;color:var(--edo-muted);font-size:12px}.project-resource-filters>.ant-btn{margin-inline-start:auto}.project-resource-feedback{display:flex;align-items:center;gap:8px;min-height:38px;font-size:12px;color:var(--edo-muted)}.project-resource-feedback [role=alert],.project-resource-confirm-feedback{color:var(--edo-button-danger-text)}.project-association-tag{display:inline-flex;align-items:center;min-height:24px;padding:2px 8px;border-radius:5px;background:var(--edo-surface);font-size:12px;color:var(--edo-text);white-space:nowrap}.project-association-tag.removed{color:var(--edo-muted)}.project-resource-readonly{font-size:12px;color:var(--edo-muted)}.project-resource-pagination{display:flex;justify-content:flex-end;min-height:54px;align-items:center;padding-top:10px;overflow-x:auto}.project-resource-footer{display:flex;justify-content:flex-end;gap:8px}.project-resource-confirm-facts{margin:0;display:grid;gap:12px}.project-resource-confirm-facts>div{display:grid;grid-template-columns:65px minmax(0,1fr);gap:12px}.project-resource-confirm-facts dt{font-size:12px;color:var(--edo-muted)}.project-resource-confirm-facts dd{margin:0;font-size:13px;font-weight:600;overflow-wrap:anywhere}.project-resource-impact{margin:20px 0 0;font-size:13px;line-height:1.7;color:var(--edo-text)}.project-resource-confirm-feedback{min-height:30px;padding-top:10px;font-size:12px;line-height:20px}@media(max-width:600px){.project-resource-body{padding:12px}.project-resource-kind{flex:1 1 140px}.project-resource-filters>.ant-input-search{flex:1 1 100%;max-width:none}.project-resource-filters>.ant-checkbox-wrapper{order:2}.project-resource-filters>.ant-btn{order:3}.project-resource-title{gap:8px;flex-wrap:wrap}}
</style>
