<script setup lang="ts">
import { computed, onBeforeUnmount, ref, watch } from 'vue'
import { RefreshCw, Search } from 'lucide-vue-next'
import { message } from 'ant-design-vue'
import { isAxiosError } from 'axios'
import { useI18n } from 'vue-i18n'
import client from '@/api/client'
import { apiErrorMessage, isMutationAcknowledged } from '@/api/resources'
import { useAuthStore } from '@/stores/auth'
import KubeEditorSelect from '@/components/KubeEditorSelect.vue'
import type { ApplicationProjectAssignments, ApplicationProjectAssignmentInput, ApplicationProjectAssignmentResult, AssignableApplication, AssignmentProject } from '@/types/applicationProjectAssignment'

const props = withDefaults(defineProps<{ open: boolean; applicationID?: string }>(), { applicationID: '' })
const emit = defineEmits<{ 'update:open': [value: boolean]; completed: [result: ApplicationProjectAssignmentResult] }>()
const { t } = useI18n(), auth = useAuthStore()
const applications = ref<AssignableApplication[]>([]), selectedApplicationID = ref('')
const snapshot = ref<ApplicationProjectAssignments>(), selectedProjectIDs = ref<string[]>([]), query = ref('')
const applicationsLoading = ref(false), loading = ref(false), saving = ref(false), reloadRequired = ref(false), error = ref('')
let disposed = false, epoch = 0, openedIdentity = ''
let applicationsController: AbortController | undefined, readController: AbortController | undefined, saveController: AbortController | undefined
function selectedProject() { return typeof localStorage === 'undefined' ? '' : localStorage.getItem('edo.project') || '' }
function identity() { return JSON.stringify([auth.user?.id, auth.user?.department_id, auth.user?.project_id, auth.user?.is_superuser, [...(auth.user?.permissions || [])].sort(), auth.authorizationState, selectedProject()]) }
const allowed = computed(() => auth.authorizationState === 'ready' && auth.canAny(['application.assign']) && Boolean(auth.user?.project_id) && auth.user?.project_id === selectedProject())
const canChooseApplication = computed(() => allowed.value && auth.canAny(['application.read']))
function departmentLabel(project: AssignmentProject) { return project.is_default ? t('workspace.global') : project.department_name }
function projectLabel(project: AssignmentProject) { return [project.name, departmentLabel(project)].filter(Boolean).join(' ') }
const applicationOptions = computed(() => applications.value.map(item => ({ value: item.id, label: item.name })))
const owner = computed(() => snapshot.value?.application.owner_project)
const originalIDs = computed(() => new Set(snapshot.value?.assigned_project_ids || []))
const projectRows = computed(() => {
  const ownerID = snapshot.value?.application.owner_project.id
  const rows = new Map((snapshot.value?.projects || []).filter(item => item.id !== ownerID).map(item => [item.id, { ...item, unavailable: false }]))
  for (const id of originalIDs.value) if (id !== ownerID && !rows.has(id)) rows.set(id, { id, name: t('applicationAssignment.unavailableProject'), assignable: false, unavailable: true })
  return [...rows.values()]
})
const visibleProjects = computed(() => {
  const keyword = query.value.trim().toLocaleLowerCase()
  return projectRows.value.filter(item => !keyword || `${projectLabel(item)} ${item.unavailable ? item.id : ''}`.toLocaleLowerCase().includes(keyword))
})
function normalizedIDs(ids: string[], ownerID = snapshot.value?.application.owner_project.id) { return [...new Set(ids)].filter(id => Boolean(id) && id !== ownerID).sort() }
const changed = computed(() => JSON.stringify(normalizedIDs(selectedProjectIDs.value)) !== JSON.stringify(normalizedIDs(snapshot.value?.assigned_project_ids || [])))
function canManageOwner(ownerID?: string) { return Boolean(ownerID && (auth.user?.is_superuser || ownerID === selectedProject())) }
const canSave = computed(() => allowed.value && Boolean(snapshot.value?.revision) && snapshot.value?.application.id === selectedApplicationID.value && canManageOwner(snapshot.value?.application.owner_project.id) && changed.value && !loading.value && !applicationsLoading.value && !saving.value && !reloadRequired.value)
function current(requestEpoch: number, requestIdentity: string) { return !disposed && props.open && epoch === requestEpoch && openedIdentity === requestIdentity && identity() === requestIdentity && allowed.value }
function popupContainer(node: HTMLElement) { return node.parentElement || node.ownerDocument.body }
function reset() {
  epoch++; applicationsController?.abort(); readController?.abort(); saveController?.abort()
  applicationsController = undefined; readController = undefined; saveController = undefined; openedIdentity = ''
  applications.value = []; selectedApplicationID.value = ''; snapshot.value = undefined; selectedProjectIDs.value = []; query.value = ''
  applicationsLoading.value = false; loading.value = false; saving.value = false; reloadRequired.value = false; error.value = ''
}
function close() { if (!saving.value) { reset(); emit('update:open', false) } }
function selectApplication(value: unknown) {
  if (props.applicationID || saving.value || !canChooseApplication.value || typeof value !== 'string' || !applications.value.some(item => item.id === value)) return
  selectedApplicationID.value = value
}
function canToggleProject(id: string) { return allowed.value && !loading.value && !saving.value && !reloadRequired.value && projectRows.value.some(item => item.id === id && (item.assignable || originalIDs.value.has(id))) }
function toggleProject(id: string, checked: boolean) {
  if (!canToggleProject(id)) return
  selectedProjectIDs.value = checked ? normalizedIDs([...selectedProjectIDs.value, id]) : selectedProjectIDs.value.filter(value => value !== id)
}
async function loadApplications() {
  if (!props.open || props.applicationID || !canChooseApplication.value) return
  applicationsController?.abort(); const controller = new AbortController(), requestEpoch = epoch, requestIdentity = openedIdentity
  applicationsController = controller; applicationsLoading.value = true; error.value = ''
  try {
    const { data } = await client.get<{ applications: AssignableApplication[] }>('/applications', { headers: { 'X-EDO-Project-ID': selectedProject() }, signal: controller.signal })
    if (controller.signal.aborted || !current(requestEpoch, requestIdentity)) return
    const project = selectedProject()
    applications.value = data.applications.filter(item => canManageOwner(item.owner_project_id || item.project_id) && (!item.access_project_id || item.access_project_id === project))
  } catch (cause) { if (!controller.signal.aborted && current(requestEpoch, requestIdentity)) error.value = apiErrorMessage(cause) }
  finally { if (applicationsController === controller) { applicationsController = undefined; applicationsLoading.value = false } }
}
async function loadAssignments() {
  if (!props.open || !allowed.value || !selectedApplicationID.value || saving.value) return
  readController?.abort(); const controller = new AbortController(), requestEpoch = epoch, requestIdentity = openedIdentity, applicationID = selectedApplicationID.value
  readController = controller; loading.value = true; error.value = ''
  try {
    const { data } = await client.get<ApplicationProjectAssignments>(`/applications/${encodeURIComponent(applicationID)}/project-assignments`, { headers: { 'X-EDO-Project-ID': selectedProject() }, signal: controller.signal })
    if (controller.signal.aborted || !current(requestEpoch, requestIdentity) || applicationID !== selectedApplicationID.value) return
    if (data.application.id !== applicationID || !canManageOwner(data.application.owner_project.id) || !data.revision) { snapshot.value = undefined; selectedProjectIDs.value = []; error.value = t('applicationAssignment.contextChanged'); return }
    snapshot.value = data; selectedProjectIDs.value = normalizedIDs(data.assigned_project_ids, data.application.owner_project.id); reloadRequired.value = false
  } catch (cause) { if (!controller.signal.aborted && current(requestEpoch, requestIdentity) && applicationID === selectedApplicationID.value) error.value = apiErrorMessage(cause) }
  finally { if (readController === controller) { readController = undefined; loading.value = false } }
}
async function save() {
  if (!canSave.value || !snapshot.value || !current(epoch, openedIdentity)) return
  const requestEpoch = epoch, requestIdentity = openedIdentity, applicationID = selectedApplicationID.value, project = selectedProject(), ownerID = snapshot.value.application.owner_project.id, controller = new AbortController()
  const payload: ApplicationProjectAssignmentInput = { project_ids: normalizedIDs(selectedProjectIDs.value), revision: snapshot.value.revision }
  saveController = controller; saving.value = true; error.value = ''
  try {
    const { data } = await client.put<ApplicationProjectAssignments>(`/applications/${encodeURIComponent(applicationID)}/project-assignments`, payload, { headers: { 'X-EDO-Project-ID': project }, signal: controller.signal })
    if (controller.signal.aborted || !current(requestEpoch, requestIdentity) || applicationID !== selectedApplicationID.value) return
    if (data.application.id !== applicationID || data.application.owner_project.id !== ownerID || !canManageOwner(data.application.owner_project.id)) { reloadRequired.value = true; error.value = t('applicationAssignment.contextChanged'); return }
    message.success(t('applicationAssignment.saved')); emit('completed', { application_id: applicationID, access_project_id: project, assignments: data }); reset(); emit('update:open', false)
  } catch (cause) {
    if (!controller.signal.aborted && current(requestEpoch, requestIdentity)) { error.value = apiErrorMessage(cause); reloadRequired.value = isMutationAcknowledged(cause) || isAxiosError(cause) && cause.response?.status === 409 }
  } finally { if (saveController === controller) { saveController = undefined; saving.value = false } }
}
watch(selectedApplicationID, () => { readController?.abort(); snapshot.value = undefined; selectedProjectIDs.value = []; query.value = ''; error.value = ''; reloadRequired.value = false; if (selectedApplicationID.value) void loadAssignments() }, { flush: 'sync' })
watch([() => props.open, () => props.applicationID], ([open]) => {
  reset()
  if (open && allowed.value) { openedIdentity = identity(); if (props.applicationID) selectedApplicationID.value = props.applicationID; else void loadApplications() }
}, { immediate: true, flush: 'sync' })
function syncIdentity() { if (props.open && openedIdentity && identity() !== openedIdentity) { reset(); emit('update:open', false) } }
watch(identity, syncIdentity, { flush: 'sync' })
if (typeof window !== 'undefined') { window.addEventListener('edo:projects-changed', syncIdentity); window.addEventListener('storage', syncIdentity) }
onBeforeUnmount(() => { disposed = true; reset(); if (typeof window !== 'undefined') { window.removeEventListener('edo:projects-changed', syncIdentity); window.removeEventListener('storage', syncIdentity) } })
</script>

<template>
  <a-modal :open="open" :title="t('applicationAssignment.title')" :width="680" :closable="!saving" :mask-closable="false" :keyboard="!saving" :destroy-on-close="true" wrap-class-name="application-assignment-modal" @cancel="close">
    <div class="assignment-fields">
      <div class="assignment-field"><label for="assignment-application">{{ t('applicationAssignment.application') }}</label>
        <strong v-if="applicationID">{{ snapshot?.application.name || t(loading ? 'workspace.loading' : 'applicationAssignment.unavailableApplication') }}</strong>
        <KubeEditorSelect v-else id="assignment-application" :active="open && allowed" :value="selectedApplicationID || undefined" :options="applicationOptions" show-search option-filter-prop="label" :placeholder="t('applicationAssignment.chooseApplication')" :aria-label="t('applicationAssignment.application')" :disabled="applicationsLoading || saving" :get-popup-container="popupContainer" @update:value="selectApplication" />
      </div>
      <div class="assignment-field">
        <span>{{ t('applicationAssignment.ownerProject') }}</span>
        <div class="edo-meta">
          <strong>{{ owner?.name || '—' }}</strong>
          <span v-if="owner && departmentLabel(owner)" class="edo-tag">{{ departmentLabel(owner) }}</span>
        </div>
      </div>
    </div>
    <section class="assignment-projects" :aria-label="t('applicationAssignment.projects')">
      <header><h3>{{ t('applicationAssignment.projects') }}</h3><span v-if="snapshot">{{ t('applicationAssignment.assigned', { count: selectedProjectIDs.length }) }}</span><a-button size="small" :disabled="saving || loading || applicationsLoading || !allowed" :class="{ 'is-busy': loading || applicationsLoading }" :aria-busy="loading || applicationsLoading" :aria-label="t('applicationAssignment.reload')" @click="selectedApplicationID ? loadAssignments() : loadApplications()"><RefreshCw :size="14" aria-hidden="true" /></a-button></header>
      <template v-if="snapshot">
        <a-input v-model:value="query" allow-clear :placeholder="t('applicationAssignment.search')" :aria-label="t('applicationAssignment.search')"><template #prefix><Search :size="14" aria-hidden="true" /></template></a-input>
        <ul v-if="visibleProjects.length" class="assignment-project-list">
          <li v-for="project in visibleProjects" :key="project.id"><label><input type="checkbox" :checked="selectedProjectIDs.includes(project.id)" :disabled="!canToggleProject(project.id)" :aria-label="t('applicationAssignment.selectProject', { name: project.unavailable ? project.id : projectLabel(project) })" @change="toggleProject(project.id, ($event.target as HTMLInputElement).checked)" /><span><strong>{{ project.name }}</strong><small v-if="project.unavailable">{{ project.id }}</small><small v-else-if="departmentLabel(project)" class="edo-tag">{{ departmentLabel(project) }}</small></span><small v-if="!project.assignable">{{ t(originalIDs.has(project.id) ? 'applicationAssignment.retained' : 'applicationAssignment.cannotAdd') }}</small></label></li>
        </ul>
        <p v-else class="assignment-empty">{{ t(projectRows.length ? 'applicationAssignment.noMatches' : 'applicationAssignment.emptyProjects') }}</p>
        <p class="assignment-impact">{{ t('applicationAssignment.accessHint') }}</p>
      </template>
      <p v-else class="assignment-empty">{{ t(loading || applicationsLoading ? 'workspace.loading' : !applicationID && !applications.length ? 'applicationAssignment.emptyApplications' : 'applicationAssignment.chooseApplication') }}</p>
    </section>
    <div class="assignment-feedback" aria-live="polite"><span v-if="!allowed" role="alert">{{ t('applicationAssignment.noPermission') }}</span><span v-else-if="error" role="alert">{{ error }}</span></div>
    <template #footer><div class="assignment-footer"><a-button :disabled="saving" @click="close">{{ t('applicationAssignment.cancel') }}</a-button><a-button type="primary" :loading="saving" :disabled="!canSave" @click="save">{{ t('applicationAssignment.save') }}</a-button></div></template>
  </a-modal>
</template>

<style scoped>
:global(.application-assignment-modal .ant-modal){top:24px;padding-bottom:24px}:global(.application-assignment-modal .ant-modal-body){max-height:calc(100dvh - 184px);overflow-y:auto;overflow-x:hidden}
.assignment-fields{display:grid;grid-template-columns:repeat(2,minmax(0,1fr));gap:20px;padding:4px 0 20px}.assignment-field{display:grid;align-content:start;gap:8px;min-width:0}.assignment-field>span,.assignment-field>label{font-size:12px;color:var(--edo-muted)}.assignment-field strong{font-size:14px;font-weight:500;overflow-wrap:anywhere}.assignment-field :deep(.ant-select){width:100%}
.assignment-projects{padding-top:16px;border-top:1px solid var(--edo-border)}.assignment-projects>header{display:flex;align-items:center;gap:12px;margin-bottom:12px}.assignment-projects h3{font-size:13px;font-weight:600;margin:0}.assignment-projects>header>span{font-size:12px;color:var(--edo-muted);margin-left:auto}.assignment-projects>header>.ant-btn{margin-left:auto}.assignment-projects>header>span+.ant-btn{margin-left:0}
.assignment-project-list{padding:0;margin:12px 0 0;list-style:none;max-height:300px;overflow:auto}.assignment-project-list li+li{border-top:1px solid var(--edo-border)}.assignment-project-list label{display:flex;align-items:center;gap:10px;padding:12px 2px;cursor:pointer}.assignment-project-list input{width:16px;height:16px;margin:0;flex:none;accent-color:var(--edo-primary)}.assignment-project-list input:focus-visible{outline:2px solid var(--edo-primary);outline-offset:3px}.assignment-project-list label>span{display:flex;align-items:center;flex-wrap:wrap;gap:4px 6px;min-width:0;flex:1}.assignment-project-list strong{font-size:13px;font-weight:500;overflow-wrap:anywhere}.assignment-project-list small{font-size:12px;color:var(--edo-muted);overflow-wrap:anywhere}.assignment-project-list input:disabled{cursor:not-allowed}.assignment-impact,.assignment-empty{font-size:12px;line-height:1.6;color:var(--edo-muted);margin:14px 0 0}.assignment-feedback{min-height:30px;padding-top:10px;font-size:12px;line-height:20px;color:var(--edo-button-danger-text)}.assignment-footer{display:flex;justify-content:flex-end;gap:8px}@media(max-width:560px){.assignment-fields{grid-template-columns:minmax(0,1fr);gap:14px}.assignment-project-list label>small{max-width:84px}.assignment-footer>.ant-btn{min-height:36px}}
</style>
