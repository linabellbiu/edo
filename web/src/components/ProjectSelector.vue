<script setup lang="ts">
import { computed, onMounted, onBeforeUnmount, ref, useId, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { message } from 'ant-design-vue'
import client from '@/api/client'
import { useAuthStore } from '@/stores/auth'
import { apiErrorMessage } from '@/api/resources'
import type { ProjectOptionSource } from '@/utils/projectOptions'

interface Project extends ProjectOptionSource {
  is_active: boolean
  direct_access: boolean
  department_access: boolean
}

const props = defineProps<{ disabled?: boolean }>()
const { t } = useI18n(), auth = useAuthStore()
const selectID = `edo-project-${useId()}`
const items = ref<Project[]>([]), selected = ref(''), loading = ref(false)
const options = computed(() => items.value.map(item => {
  const owner = item.is_default ? t('workspace.global')
    : item.department_name ? `${t('workspace.projectOwnerDepartment')} ${item.department_name}` : ''
  const sources: string[] = []
  if (auth.user?.is_superuser) sources.push(t('workspace.superuser'))
  else if (item.is_default) sources.push(t('workspace.autoAccess'))
  else {
    if (item.direct_access) sources.push(t('workspace.directAccess'))
    if (item.department_access) sources.push(t('workspace.departmentAccess'))
  }
  return {
    value: item.id, label: item.name, owner, sources,
    'aria-label': [item.name, owner, ...sources].filter(Boolean).join(' '),
  }
}))
let revision=0,disposed=false,mounted=false,projectContext:string|undefined,controller:AbortController|undefined
const ready=()=>auth.authorizationState==='ready'
const switchDisabled = computed(() => props.disabled || !ready())
const subject=()=>JSON.stringify([auth.user?.id,auth.user?.department_id,auth.user?.project_id,auth.user?.is_superuser])
const allowedListQueryValues: Record<string, Record<string, readonly string[]>> = {
 '/release-plans': { view: ['plans', 'runs'] },
 '/hosts': { view: ['hosts', 'clusters', 'resources'] },
 '/kubernetes': {
  view: ['overview', 'nodes', 'namespaces', 'workloads', 'config', 'storage', 'network'],
  resource: [
   'deployments', 'statefulsets', 'daemonsets', 'jobs', 'cronjobs', 'pods',
   'configmaps', 'secrets', 'namespaces', 'limitranges', 'resourcequotas', 'serviceaccounts',
   'persistentvolumeclaims', 'persistentvolumes', 'storageclasses',
   'services', 'ingresses', 'networkpolicies',
  ],
 },
 '/delivery-variables': { category: ['all', 'config', 'variable'] },
 '/access': { view: ['roles', 'audit'] },
}
const preservedQueryKeys: Record<string, readonly string[]> = { '/settings': ['section'] }
const staticPages = new Set([
 '/', '/applications', '/repositories', '/credentials', '/application-databases',
 '/environment-policies', '/delivery-variables', '/domains', '/build-plans',
 '/image-registries', '/deployment-plans', '/hosts', '/kubernetes', '/pipeline-plans',
 '/release-plans', '/system-monitor', '/settings', '/projects', '/organization', '/access',
])
const pathFallbacks: Record<string, string> = {
 '/pipeline-plans/editor': '/pipeline-plans',
 '/configuration-files': '/delivery-variables',
 '/environments': '/hosts',
 '/infrastructure': '/hosts',
}
function switchTarget(projectID: string) {
 if (!projectID) return '/projects'
 const rawPath = (window.location?.pathname || '').trim()
 if (!rawPath || !rawPath.startsWith('/')) return '/projects'
 const normalizedPath = rawPath.length > 1 ? rawPath.replace(/\/+$/, '') : rawPath
 const targetPath = pathFallbacks[normalizedPath] ?? normalizedPath
 if (!staticPages.has(targetPath)) return '/projects'
 const search = typeof window.location?.search === 'string' ? window.location.search : ''
 if (!search) return targetPath
 const incoming = new URLSearchParams(search), kept = new URLSearchParams()
 const valueRules = allowedListQueryValues[targetPath]
 if (valueRules) {
  for (const [key, allowed] of Object.entries(valueRules)) {
   const value = incoming.get(key)
   if (value && allowed.includes(value)) kept.set(key, value)
  }
 }
 for (const key of preservedQueryKeys[targetPath] ?? []) {
  const value = incoming.get(key)
  if (value) kept.set(key, value)
 }
 const query = kept.toString()
 return query ? `${targetPath}?${query}` : targetPath
}
function cancelPending(){revision++;controller?.abort();controller=undefined;loading.value=false}
function reset(){cancelPending();items.value=[];selected.value=''}
async function reload() {
 projectContext=localStorage.getItem('edo.project')||''
 if(disposed||!ready()||!auth.user?.id){reset();return}
 const request=++revision
 controller?.abort();const pending=new AbortController();controller=pending
 const context=subject(), project=projectContext
 const current=()=>!disposed&&ready()&&request===revision&&context===subject()&&project===(localStorage.getItem('edo.project')||'')
 loading.value=true
 try {
  const projects=(await client.get<{projects:typeof items.value}>('/projects',{signal:pending.signal})).data.projects.filter(item=>item.is_active)
  if(!current())return
  items.value=projects
  const saved=localStorage.getItem('edo.project')||''
  selected.value=projects.some(item=>item.id===saved)?saved:projects[0]?.id||''
  projectContext=selected.value
  if(selected.value)localStorage.setItem('edo.project',selected.value)
  else localStorage.removeItem('edo.project')
  if (auth.user && (auth.user.project_id || '') !== selected.value) {
   window.location.assign(switchTarget(selected.value))
   return
  }
  await auth.refreshPermissions()
 }catch(error){if(current())message.error(apiErrorMessage(error))}
 finally{if(!disposed&&request===revision){loading.value=false;if(controller===pending)controller=undefined}}
}
// 只观察身份范围和授权状态，不观察profile对象，避免权限刷新后循环读取。
watch(()=>JSON.stringify([ready(),subject()]),()=>{reset();if(mounted&&ready()&&auth.user?.id)void reload()},{flush:'sync'})
function projectChanged(){void reload()}
function externalProjectChanged(event: StorageEvent) {
 if (event.key !== null && event.key !== 'edo.project') return
 const next=localStorage.getItem('edo.project') || ''
 if (next !== (projectContext??selected.value)) {
  reset()
  window.location.assign(switchTarget(next))
 }
}
onMounted(()=>{mounted=true;void reload();window.addEventListener('edo:projects-changed',projectChanged);window.addEventListener('storage',externalProjectChanged)})
onBeforeUnmount(()=>{disposed=true;mounted=false;reset();window.removeEventListener('edo:projects-changed',projectChanged);window.removeEventListener('storage',externalProjectChanged)})
function change(id: string) {
  if (disposed || switchDisabled.value || id === selected.value || !items.value.some(item => item.id === id)) return
  localStorage.setItem('edo.project', id)
  projectContext = id
  selected.value = id
  cancelPending()
  window.location.assign(switchTarget(id))
}
</script>
<template>
  <label :for="selectID" class="project-selector-label">{{ t('workspace.chooseProject') }}</label>
  <a-select :id="selectID" class="project-selector" :value="selected || undefined" :options="options"
    :loading="loading" :disabled="switchDisabled" show-search option-filter-prop="label"
    :dropdown-match-select-width="272" :dropdown-style="{maxWidth:'calc(100vw - 16px)'}"
    :placeholder="t('workspace.chooseProject')" :aria-label="t('workspace.chooseProject')"
    @change="(value:unknown)=>change(String(value))">
    <template #option="{ label, owner, sources }">
      <span class="project-option">
        <strong>{{ label }}</strong>
        <small v-if="owner" :title="owner">{{ owner }}</small>
        <span v-if="sources.length" class="edo-meta">
          <span v-for="source in sources" :key="source" class="edo-tag">{{ source }}</span>
        </span>
      </span>
    </template>
  </a-select>
</template>

<style scoped>
.project-selector-label{position:absolute;width:1px;height:1px;padding:0;margin:-1px;overflow:hidden;clip:rect(0,0,0,0);white-space:nowrap;border:0}
.project-selector{width:176px;flex-shrink:0}
@media(max-width:760px){.project-selector{width:132px}}
.project-option {
  display:grid;
  grid-template-columns:minmax(0, 1fr) auto;
  align-items:center;
  gap:2px 8px;
  line-height:1.5;
}
.project-option strong, .project-option small { grid-column:1; overflow:hidden; text-overflow:ellipsis; }
.project-option strong { font-weight:500; }
.project-option small { color:var(--edo-muted); font-size:12px; font-weight:400; }
.project-option .edo-meta { grid-column:2; grid-row:1 / span 2; display:grid; justify-items:end; row-gap:2px; }
</style>
