<script setup lang="ts">
import { computed, onBeforeUnmount, ref, watch } from 'vue'
import { message } from 'ant-design-vue'
import { isAxiosError } from 'axios'
import { Search, Server } from 'lucide-vue-next'
import { useI18n } from 'vue-i18n'
import { getHostProjects, saveHostProjects, type HostProjectAuthorization } from '@/api/projectInfrastructureAuthorization'
import { apiErrorMessage, isMutationAcknowledged } from '@/api/resources'

const props = defineProps<{ host: { id: string; name: string }; disabled: boolean }>()
const emit = defineEmits<{ close: [] }>()
const { t } = useI18n()
const text = (key: string) => t(`projectInfrastructureAuthorization.${key}`)
const snapshot = ref<HostProjectAuthorization>()
const selected = ref(new Set<string>())
const query = ref(''), failure = ref('')
const loading = ref(false), saving = ref(false), confirming = ref(false)
let request: AbortController | undefined

const projects = computed(() => snapshot.value?.projects ?? [])
const visible = computed(() => {
  const term = query.value.trim().toLocaleLowerCase()
  return projects.value.filter(row => [row.name, row.department_name].some(value => value.toLocaleLowerCase().includes(term)))
})
const added = computed(() => projects.value.filter(row => !row.selected && selected.value.has(row.id)))
const removed = computed(() => projects.value.filter(row => row.selected && !selected.value.has(row.id)))
const inherited = computed(() => [...added.value, ...removed.value].filter(row => row.inherited))
const locked = computed(() => props.disabled || loading.value || saving.value || !!failure.value || snapshot.value?.host_id !== props.host.id)
const canSave = computed(() => !locked.value && !!(added.value.length || removed.value.length))

function toggle(id: string, checked: boolean) {
  if (locked.value || confirming.value) return
  if (checked) selected.value.add(id)
  else selected.value.delete(id)
}
async function load() {
  if (props.disabled || saving.value || !props.host.id) return
  request?.abort()
  const controller = request = new AbortController()
  loading.value = true
  failure.value = ''
  confirming.value = false
  try {
    const result = await getHostProjects(props.host.id, controller.signal)
    if (controller.signal.aborted) return
    if (result.host_id !== props.host.id) { failure.value = text('hostChanged'); return }
    snapshot.value = result
    selected.value = new Set(result.projects.filter(row => row.selected).map(row => row.id))
  } catch (error) {
    if (!controller.signal.aborted) failure.value = apiErrorMessage(error)
  } finally {
    if (controller === request) loading.value = false
  }
}
async function save() {
  if (!canSave.value || !snapshot.value) return
  if (!confirming.value && (inherited.value.length || removed.value.length)) {
    confirming.value = true
    return
  }
  const hostID = props.host.id
  const controller = request = new AbortController()
  const body = { revision: snapshot.value.revision, add: added.value.map(row => row.id), remove: removed.value.map(row => row.id) }
  let warning = ''
  saving.value = true
  try {
    const response = await saveHostProjects(hostID, body, controller.signal)
    if (response.status === 202) warning = response.data.message
  } catch (error) {
    if (controller.signal.aborted || props.host.id !== hostID) return
    // 该接口提交事务后才通知权限变更。通知先到时只接收成功回执，不复用旧响应。
    if (!isMutationAcknowledged(error)) {
      confirming.value = false
      failure.value = isAxiosError(error) && !error.response ? text('writeUnknown') : apiErrorMessage(error)
      return
    }
  } finally {
    if (controller === request) saving.value = false
  }
  if (controller.signal.aborted || props.host.id !== hostID) return
  if (warning) message.warning(warning)
  else message.success(text('hostSaved'))
  emit('close')
}
watch(() => props.disabled, disabled => {
  if (disabled && !saving.value) {
    request?.abort()
    loading.value = confirming.value = false
  } else if (!disabled && !snapshot.value && !failure.value) void load()
}, { immediate: true, flush: 'sync' })
onBeforeUnmount(() => request?.abort())
</script>

<template>
  <a-modal :open="true" centered :width="540" :mask-closable="false" :closable="!saving" :keyboard="!saving"
    @cancel="!saving && emit('close')">
    <template #title>
      <span class="edo-meta">
        {{ text(confirming ? 'confirmProjects' : 'authorizeProjects') }}
        <span class="edo-tag host-label"><Server :size="13" aria-hidden="true" />{{ host.name }}</span>
      </span>
    </template>
    <div v-if="confirming" class="review">
      <template v-for="group in [{ label: t('workspace.addedProjects'), rows: added }, { label: t('workspace.revokedProjects'), rows: removed }]" :key="group.label">
        <div v-if="group.rows.length">
          <strong>{{ group.label }}</strong>
          <div v-for="row in group.rows" :key="row.id" class="project-row">
            <span>{{ row.name }}</span><small>{{ row.department_name }}</small>
          </div>
        </div>
      </template>
      <p v-if="inherited.length">{{ text('enableProjects') }}<span v-for="row in inherited" :key="row.id" class="edo-tag">{{ row.name }}</span></p>
      <p v-if="inherited.length">{{ text('enableImpact') }}</p>
      <p v-if="removed.length">{{ text('revokeImpact') }}</p>
    </div>
    <template v-else>
      <div class="filter">
        <a-input v-model:value="query" allow-clear :placeholder="text('searchProjects')" :aria-label="text('searchProjects')">
          <template #prefix><Search :size="14" aria-hidden="true" /></template>
        </a-input>
        <span v-if="snapshot" aria-live="polite">{{ t('projectInfrastructureAuthorization.projectCount', { count: selected.size }) }}</span>
      </div>
      <p v-if="loading" role="status">{{ text('loading') }}</p>
      <div v-else-if="visible.length" class="project-list" role="group" :aria-label="text('authorizeProjects')">
        <a-checkbox v-for="row in visible" :key="row.id" :checked="selected.has(row.id)" :disabled="locked" @change="toggle(row.id, $event.target.checked)">
          <span class="project-row">
            <span>{{ row.name }}</span>
            <small v-if="row.is_default" class="edo-tag">{{ text('defaultScope') }}</small>
            <small v-else-if="row.inherited && row.selected" class="edo-tag">{{ text('byDepartment') }}</small>
            <small>{{ row.department_name }}</small>
          </span>
        </a-checkbox>
      </div>
      <a-empty v-else-if="!failure" :description="t(projects.length ? 'workspace.noProjectMatches' : 'workspace.noAssignableProjects')" />
      <div v-if="failure" class="failure" role="alert">
        <span>{{ failure }}</span>
        <a-button size="small" :disabled="disabled || loading" @click="load">{{ text('reload') }}</a-button>
      </div>
    </template>
    <template #footer>
      <div class="actions">
        <a-button :disabled="saving" @click="confirming ? confirming = false : emit('close')">{{ text('cancel') }}</a-button>
        <a-button type="primary" :loading="saving" :disabled="!canSave" @click="save">{{ text(confirming && inherited.length ? 'confirmEnable' : 'save') }}</a-button>
      </div>
    </template>
  </a-modal>
</template>

<style scoped>
.filter, .failure, .project-row, .actions { display:flex; align-items:center; gap:8px; }
.filter > :first-child { flex:1; min-width:0; }
.filter > :last-child:not(:only-child), small, p { font-size:12px; color:var(--edo-muted); }
.project-list, .review { overflow:auto; max-height:min(380px, 48dvh); margin-top:12px; }
.project-list :deep(.ant-checkbox-wrapper) { display:flex; align-items:center; margin:0; padding:10px 8px; border-radius:6px; }
.project-list :deep(.ant-checkbox-wrapper:hover), .project-list :deep(.ant-checkbox-wrapper-checked) { background:var(--edo-bg); }
.project-list :deep(.ant-checkbox + span) { flex:1; min-width:0; padding-inline-end:0; }
.project-row, .host-label, .review, .failure { overflow-wrap:anywhere; min-width:0; }
.project-row { flex-wrap:wrap; gap:4px 8px; }
.project-row > :last-child { margin-inline-start:auto; }
.review .project-row { padding:6px 0; }
.review .edo-tag { margin-inline-start:6px; }
p { margin:8px 0 0; }
.failure { color:var(--edo-button-danger-text); margin-top:10px; }
.actions { justify-content:flex-end; flex-wrap:wrap; }
@media (max-width:480px) {
  .filter { flex-wrap:wrap; gap:6px; }
  .filter > :first-child { flex-basis:100%; }
}
</style>
