<script setup lang="ts">
import { computed, onBeforeUnmount, ref, watch } from 'vue'
import { message } from 'ant-design-vue'
import { Building2, Search, UserRound } from 'lucide-vue-next'
import { useI18n } from 'vue-i18n'
import client from '@/api/client'
import { apiErrorMessage, isMutationAcknowledged } from '@/api/resources'
import { projectSelectOptions, type ProjectOptionSource } from '@/utils/projectOptions'

interface Project extends ProjectOptionSource { is_active: boolean; assigned: boolean; direct_usernames?: string[] }

const props = defineProps<{department: {id:string; name:string; is_active?:boolean}; disabled:boolean}>()
const emit = defineEmits<{close:[]; saved:[]}>()
const {t} = useI18n()
const projects = ref<Project[]>([])
const selected = ref(new Set<string>())
const query = ref('')
const loading = ref(false), saving = ref(false), confirming = ref(false)
const failure = ref(''), reloadRequired = ref(false)
const previous = computed(() => projects.value.filter(row => row.assigned).map(row => row.id))
const labels = computed(() => new Map(projectSelectOptions(projects.value).map(item => [item.value, item.label])))
const visible = computed(() => {
  const keyword = query.value.trim().toLocaleLowerCase()
  return projects.value.filter(row => !keyword ||
    `${row.name} ${row.department_name || ''}`.toLocaleLowerCase().includes(keyword) ||
    row.direct_usernames?.some(account => account.toLocaleLowerCase().includes(keyword)))
})
const added = computed(() => projects.value.filter(row => !row.assigned && selected.value.has(row.id)))
const removed = computed(() => projects.value.filter(row => row.assigned && !selected.value.has(row.id)))
const locked = computed(() => props.disabled || loading.value || saving.value || reloadRequired.value)
const canSave = computed(() => !locked.value && Boolean(added.value.length || removed.value.length))
const path = computed(() => `/departments/${encodeURIComponent(props.department.id)}/projects`)
let controller: AbortController | undefined

function selectable(row: Project) {
  return !locked.value && !confirming.value && (row.assigned || (row.is_active && props.department.is_active !== false))
}
function toggle(id: string, checked: boolean) {
  const row = projects.value.find(item => item.id === id)
  if (!row || !selectable(row)) return
  if (checked) selected.value.add(id)
  else selected.value.delete(id)
}
async function load() {
  if (props.disabled || saving.value || !props.department.id) return
  controller?.abort()
  const request = controller = new AbortController()
  loading.value = true
  confirming.value = false
  failure.value = ''
  try {
    const { data } = await client.get<{projects: Project[]}>(path.value, {signal:request.signal})
    if (request.signal.aborted) return
    projects.value = data.projects.filter(row => !row.is_default)
    selected.value = new Set(previous.value)
    reloadRequired.value = false
  } catch (error) {
    if (request.signal.aborted) return
    failure.value = apiErrorMessage(error)
    reloadRequired.value = true
  } finally {
    if (controller === request) loading.value = false
  }
}
function requestSave() {
  if (canSave.value) confirming.value = true
}
async function save() {
  if (!confirming.value || !canSave.value) return
  const request = controller = new AbortController()
  const body = {project_ids:[...selected.value].sort(), previous_project_ids:[...previous.value].sort()}
  saving.value = true
  failure.value = ''
  try {
    await client.put(path.value, body, {signal:request.signal})
    if (request.signal.aborted) return
    message.success(t('workspace.saved'))
    emit('saved')
  } catch (error) {
    if (request.signal.aborted) return
    if (isMutationAcknowledged(error)) {
      message.info(apiErrorMessage(error))
      emit('saved')
      return
    }
    failure.value = apiErrorMessage(error)
    reloadRequired.value = (error as {response?:{status?:number}})?.response?.status === 409
    confirming.value = false
  } finally {
    if (controller === request) saving.value = false
  }
}
watch(() => props.disabled, disabled => {
  if (!disabled) {
    if (!projects.value.length && !reloadRequired.value) void load()
    return
  }
  // 同一身份短暂复核时等待写入回执，切换操作者或失权时由父级卸载并中止请求。
  if (saving.value) return
  controller?.abort()
  loading.value = confirming.value = false
}, {immediate:true, flush:'sync'})
onBeforeUnmount(() => controller?.abort())
</script>

<template>
  <a-modal :open="true" :width="560"
    :mask-closable="false" :closable="!saving" :keyboard="!saving" @cancel="!saving && emit('close')">
    <template #title>
      <span class="edo-meta">
        {{ t('workspace.assignProjects') }}
        <span class="edo-tag"><Building2 :size="13" aria-hidden="true" />{{ department.name }}</span>
      </span>
    </template>
    <div class="project-filter">
      <a-input v-model:value="query" allow-clear :aria-label="t('workspace.searchProject')" :placeholder="t('workspace.searchProject')">
        <template #prefix><Search :size="14" aria-hidden="true" /></template>
      </a-input>
      <span v-if="!loading && !failure" aria-live="polite">{{ t('workspace.projectCount',{count:selected.size}) }}</span>
    </div>
    <p v-if="loading" role="status">{{ t('workspace.loading') }}</p>
    <ul v-else-if="visible.length" class="project-list">
      <li v-for="row in visible" :key="row.id">
        <a-checkbox :checked="selected.has(row.id)" :disabled="!selectable(row)"
          :aria-label="`${t('workspace.wholeDepartment')} ${labels.get(row.id)}`" @change="toggle(row.id,$event.target.checked)">
          {{ labels.get(row.id) }}
        </a-checkbox>
        <a-tag v-if="!row.is_active">{{ t('workspace.disabled') }}</a-tag>
        <a-tooltip v-if="row.direct_usernames?.length === 1" :title="t('workspace.directAccess')" :trigger="['hover','focus']">
          <span class="direct-grant edo-tag" tabindex="0">
            <UserRound :size="13" role="img" :aria-label="t('workspace.directAccess')" />
            <bdi>{{ row.direct_usernames[0] }}</bdi>
          </span>
        </a-tooltip>
        <details v-else-if="row.direct_usernames?.length" class="direct-grant">
          <a-tooltip :title="t('workspace.directMemberCount', {count:row.direct_usernames.length})" :trigger="['hover','focus']">
            <summary :aria-label="t('workspace.directMemberCount', {count:row.direct_usernames.length})">
              <span class="edo-tag"><UserRound :size="13" aria-hidden="true" />{{ row.direct_usernames.length }}</span>
            </summary>
          </a-tooltip>
          <div class="direct-accounts"><bdi class="edo-tag" v-for="account in row.direct_usernames" :key="account">{{ account }}</bdi></div>
        </details>
      </li>
    </ul>
    <a-empty v-else-if="!failure" :description="t(projects.length ? 'workspace.noProjectMatches' : 'workspace.noAssignableProjects')" />
    <div v-if="failure" class="project-error" role="alert">
      <span>{{ failure }}</span>
      <a-button v-if="reloadRequired" size="small" :disabled="disabled || loading" @click="load">{{ t('projectAuthorization.reload') }}</a-button>
    </div>
    <template #footer>
      <a-button :disabled="saving" @click="emit('close')">{{ t('workspace.cancel') }}</a-button>
      <a-button type="primary" :disabled="!canSave" @click="requestSave">{{ t('workspace.save') }}</a-button>
    </template>
    <a-modal :open="confirming" centered :body-style="{maxHeight:'56dvh',overflow:'auto'}"
      :title="t('workspace.confirmProjects')" :ok-text="t('workspace.save')"
      :cancel-text="t('workspace.cancel')" :confirm-loading="saving" :ok-button-props="{disabled:!canSave}"
      :mask-closable="false" :closable="!saving" :keyboard="!saving" :cancel-button-props="{disabled:saving}"
      @cancel="confirming=false" @ok="save">
      <span class="edo-tag"><Building2 :size="13" aria-hidden="true" />{{ department.name }}</span>
      <template v-if="added.length">
        <p class="edo-meta">{{ t('workspace.addedProjects') }}
          <span v-for="row in added" :key="row.id" class="edo-tag" data-tone="success">{{ labels.get(row.id) }}</span>
        </p>
        <p>{{ t('workspace.departmentGrantImpact') }}</p>
      </template>
      <template v-if="removed.length">
        <p class="edo-meta">{{ t('workspace.revokedProjects') }}
          <span v-for="row in removed" :key="row.id" class="edo-tag" data-tone="danger">{{ labels.get(row.id) }}</span>
        </p>
        <p>{{ t('workspace.departmentRevokeImpact') }}</p>
      </template>
    </a-modal>
  </a-modal>
</template>

<style scoped>
.project-filter, .project-error, .project-list li { display:flex; align-items:center; gap:10px; }
.project-filter > span:last-child { white-space:nowrap; color:var(--edo-muted); font-size:13px; }
.project-list { max-height:min(380px,48dvh); overflow:auto; margin:12px 0 0; padding:0; }
.project-list li + li { border-top:1px solid var(--edo-border); }
.project-list .ant-checkbox-wrapper { flex:1; min-width:0; padding:9px 2px; overflow-wrap:anywhere; }
.direct-grant { max-width:52%; font-size:12px; color:var(--edo-muted); overflow-wrap:anywhere; }
.direct-grant:focus-visible { outline:2px solid var(--edo-button-focus); outline-offset:2px; }
.direct-grant bdi { color:var(--edo-text); }
.direct-grant summary { cursor:pointer; }
.direct-accounts { display:flex; flex-wrap:wrap; gap:4px 10px; max-height:130px; overflow:auto; padding-top:4px; }
@media (max-width:520px) {
  .project-filter, .project-list li { flex-wrap:wrap; gap:4px; }
  .project-filter > :first-child { flex-basis:100%; }
  .direct-grant { margin:0 0 8px 26px; max-width:calc(100% - 26px); }
  .project-list .ant-checkbox-wrapper { flex-basis:75%; }
}
.project-error { margin-top:10px; color:var(--edo-button-danger-text); }
.project-error span { flex:1; }
p { margin:8px 0 0; overflow-wrap:anywhere; }
</style>
