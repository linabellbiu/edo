<script setup lang="ts">
import ResourceCreateButton from '@/components/ResourceCreateButton.vue'
import type { CreatedResource } from '@/types/resourceCreation'
import { ownsProjectApplication } from '@/utils/applicationProject'
import { computed, onBeforeUnmount, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { message } from 'ant-design-vue'
import { Check, GitBranch, GitCommitHorizontal } from 'lucide-vue-next'
import client from '@/api/client'
import { apiErrorMessage } from '@/api/resources'
import RuntimeBrandIcon from '@/components/RuntimeBrandIcon.vue'
import { useAuthStore } from '@/stores/auth'
import type { ApplicationWorkflowDraft, Workflow, WorkflowResponse } from '@/types/pipeline'

interface ApplicationOption { id:string; name:string; is_active:boolean; repository_id:string; project_id?:string; owner_project_id?:string; access_project_id?:string }
interface Preset { key:string; steps:Array<{name:string}> }
const deploymentOptions = [
 { id:'docker-container', name:'Docker', icon:'docker' },
 { id:'docker-compose', name:'Docker Compose', icon:'docker' },
 { id:'docker-kubernetes', name:'K8s', icon:'kubernetes' },
] as const
interface Profile { ref:string; commit_sha:string; markers:string[]; compose_path?:string }
const props=defineProps<{
  forApplicationForm?:boolean
  applicationId?:string
  applications:ApplicationOption[]
  templates:Workflow[]
  templatesError?:string
  templatesPending?:boolean
  canConfigure:boolean
}>()
const emit=defineEmits<{'application-created':[];close:[]; draft:[ApplicationWorkflowDraft]; created:[WorkflowResponse]; configure:[applicationId:string,workflowName:string]; retry:[]}>()
const auth=useAuthStore()
const {t}=useI18n()
const scope=()=>JSON.stringify([auth.user?.id,auth.user?.project_id,auth.user?.department_id,auth.user?.is_superuser,[...(auth.user?.permissions||[])].sort(),localStorage.getItem('edo.project')])
const initial=scope(), project=auth.user?.project_id
const canCreate=computed(()=>['application.read','workflow.read','workflow.create'].every(code=>auth.canAny([code])))
const canDetect=computed(()=>canCreate.value&&auth.canAny(['repository.read']))
const newApps=ref<ApplicationOption[]>([])
const allowedApps=computed(()=>{
 const items=props.applications.filter(app=>app.is_active&&ownsProjectApplication(app,project))
 return [...items,...newApps.value.filter(app=>!items.some(row=>row.id===app.id))]
})
function applicationCreated(item:CreatedResource){
 if(!current()||saving.value||!item.is_active||!ownsProjectApplication(item,project))return
 newApps.value.push({...item,repository_id:item.repository_id||''})
 app.value=item.id
 emit('application-created')
}
const app=ref(props.applicationId||'')
const selectedApp=computed(()=>allowedApps.value.find(item=>item.id===app.value))
const name=ref(''), query=ref(''), group=ref('all'), selected=ref('')
const groups=[{id:'all',name:'全部'},{id:'preset',name:'内置示例'},{id:'project',name:'项目模板'}]
const presets=ref<Preset[]>([]), loading=ref(false), loadingError=ref('')
const profile=ref<Profile>(), detecting=ref(false), detectError=ref('')
const saving=ref(false)
const lifetime=new AbortController()
let lookup:AbortController|undefined
const current=()=>!lifetime.signal.aborted&&!!project&&localStorage.getItem('edo.project')===project&&scope()===initial&&canCreate.value
const options=(signal:AbortSignal)=>({signal,headers:{'X-EDO-Project-ID':project}})
watch(scope,()=>{if(!current())emit('close')},{flush:'sync'})
onBeforeUnmount(()=>{lookup?.abort();lifetime.abort()})

const hasDockerfile=computed(()=>profile.value?.markers.includes('Dockerfile'))
const detectedFiles=computed(()=>[hasDockerfile.value && 'Dockerfile',profile.value?.compose_path].filter(Boolean).join('、'))
const recommendedID=computed(()=>profile.value?.compose_path?'docker-compose':hasDockerfile.value?'docker-container':'')
function matches(...terms:string[]){
 return terms.join(' ').toLowerCase().includes(query.value.trim().toLowerCase())
}
const builtinOptions=computed(()=>{
 if(group.value==='project')return []
 return deploymentOptions.flatMap(option=>{
  const preset=presets.value.find(item=>item.key===option.id)
  if(!preset||!matches(option.name,option.icon,...preset.steps.map(step=>step.name)))return []
  return [{...option,kind:'preset' as const,key:'preset:'+option.id}]
 })
})
const projectOptions=computed(()=>group.value==='preset'?[]:props.templates
 .filter(item=>item.is_active)
 .map(item=>({
  key:'project:'+item.id+':'+item.revision, id:item.id, kind:'project' as const, name:item.name,
  steps:(item.stages||[]).map(stage=>stage.name), revision:item.revision,
 }))
 .filter(item=>matches(item.name,...item.steps)))
const choice=computed(()=>[...builtinOptions.value,...projectOptions.value].find(item=>item.key===selected.value))
const invalidName=computed(()=>!!name.value.trim()&&!/^[A-Za-z0-9\p{Script=Han}][A-Za-z0-9\p{Script=Han}_. -]{0,127}$/u.test(name.value.trim()))
async function loadPresets(){
 if(!current()||loading.value)return
 loading.value=true;loadingError.value=''
 try{
  const response=await client.get<{workflow_presets:Preset[]}>('/workflow-presets',options(lifetime.signal))
  if(current())presets.value=response.data.workflow_presets||[]
 }catch(error){if(current())loadingError.value=apiErrorMessage(error)}
 finally{if(current())loading.value=false}
}
async function detect(){
 if(!current()||!canDetect.value||!selectedApp.value||saving.value)return
 lookup?.abort();lookup=new AbortController()
 const request=lookup,id=selectedApp.value.id
 const active=()=>current()&&!request.signal.aborted&&selectedApp.value?.id===id
 detecting.value=true;detectError.value='';profile.value=undefined
 try{
  const response=await client.post<Profile>(`/applications/${encodeURIComponent(id)}/delivery-profile`,{},{...options(request.signal),timeout:35000})
  if(active())profile.value=response.data
 }catch(error){if(active())detectError.value=apiErrorMessage(error)}
 finally{if(active())detecting.value=false}
}
watch(()=>[selectedApp.value?.id,selectedApp.value?.repository_id].join('/'),()=>{
 lookup?.abort();detectError.value='';detecting.value=false;profile.value=undefined
})
void loadPresets()

function configure(){
 if(!current()||!props.canConfigure||!selectedApp.value||saving.value)return
 emit('configure',selectedApp.value.id,name.value.trim())
}
async function create(){
 const entry=choice.value,application=selectedApp.value
 if(!entry||!current()||saving.value||invalidName.value)return
 if(props.forApplicationForm){
  if(entry.kind==='preset')emit('draft',{presetKey:entry.id,presetName:entry.name,name:name.value.trim()})
  return
 }
 if(!application)return
 const body=entry.kind==='preset'
  ? {preset_key:entry.id,compose_path:entry.id==='docker-compose'?profile.value?.compose_path:undefined}
  : {workflow_template_id:entry.id,expected_template_revision:entry.revision}
 saving.value=true
 try{
  const response=await client.post<WorkflowResponse>(`/applications/${encodeURIComponent(application.id)}/workflows`,{...body,name:name.value.trim(),draft:true},options(lifetime.signal))
  if(!current()||selectedApp.value?.id!==application.id)return
  message.success('已创建发布草稿，请核对构建和部署配置后启用')
  emit('created',response.data)
 }catch(error){if(current())message.error(apiErrorMessage(error))}
 finally{if(current())saving.value=false}
}
</script>

<template>
 <a-drawer open :title="t('applicationCard.createWorkflow')" width="min(780px, 100vw)" :closable="!saving" :mask-closable="!saving" :keyboard="!saving" @close="!saving&&emit('close')">
  <a-form layout="vertical">
   <div :class="{'market-grid':!forApplicationForm}">
    <a-form-item v-if="!forApplicationForm" label="应用" required>
     <div class="edo-resource-picker"><a-select :value="app||undefined" @update:value="app=$event" aria-label="选择应用" show-search option-filter-prop="label" placeholder="选择当前项目的应用" :disabled="saving" :options="allowedApps.map(item=>({label:item.name,value:item.id}))" />
     <ResourceCreateButton resource="applications" :disabled="saving||!canCreate" @created="applicationCreated"/>
     </div>
    </a-form-item>
    <a-form-item label="流水线名称" :validate-status="invalidName?'error':undefined" :help="invalidName?t('applicationForm.invalidWorkflowName'):undefined"><a-input v-model:value="name" :maxlength="128" placeholder="默认使用模板名称" :disabled="saving"/></a-form-item>
   </div>
   <div v-if="selectedApp && canDetect" class="market-detection">
    <a-button size="small" :disabled="saving" :loading="detecting" @click="detect">{{ profile||detectError?'重新识别':'识别仓库' }}</a-button>
    <span v-if="profile" class="edo-meta">
     <span class="edo-tag"><GitBranch :size="13" aria-hidden="true"/>{{ profile.ref }}</span>
     <code class="edo-tag" :title="profile.commit_sha"><GitCommitHorizontal :size="14" aria-hidden="true"/>{{ profile.commit_sha.slice(0,8) }}</code>
     <span>{{ detectedFiles || '未识别到 Dockerfile 或 Compose 文件' }}</span>
    </span>
    <span v-else-if="detectError" role="alert">{{ detectError }}</span>
   </div>
   <div v-if="!forApplicationForm" class="market-filters">
    <div class="edo-segmented-tabs" role="group" aria-label="模板来源">
     <button v-for="item in groups" :key="item.id" type="button" class="edo-tab-item" :aria-pressed="group===item.id" :disabled="saving" @click="group=item.id">{{ item.name }}</button>
    </div>
    <a-input v-model:value="query" allow-clear aria-label="搜索模板" placeholder="搜索模板或阶段" :disabled="saving"/>
   </div>
   <div v-if="loadingError||templatesError" class="market-detection" role="alert">
    <span>{{ loadingError||templatesError }}</span><a-button size="small" @click="loadingError?loadPresets():emit('retry')">重试</a-button>
   </div>
   <div v-if="builtinOptions.length" class="market-platforms" role="group" aria-label="内置示例">
    <button v-for="item in builtinOptions" :key="item.key" type="button" class="market-option market-platform" :aria-pressed="selected===item.key" :disabled="saving" @click="selected=item.key">
     <RuntimeBrandIcon :kind="item.icon" :class="['platform-logo',item.icon]" />
     <strong>{{ item.name }}</strong>
     <span v-if="item.id===recommendedID" class="market-pick">仓库匹配</span>
     <Check v-if="selected===item.key" class="market-check" :size="16" aria-hidden="true"/>
    </button>
   </div>
   <div v-if="projectOptions.length" class="market-grid" role="group" aria-label="项目模板">
    <button v-for="item in projectOptions" :key="item.key" type="button" class="market-option" :aria-pressed="selected===item.key" :disabled="saving" @click="selected=item.key">
     <span class="edo-meta">项目模板<span class="edo-tag">v{{ item.revision }}</span></span>
     <strong>{{ item.name }}</strong>
     <span>{{ item.steps.join(' → ') || '仅代码源' }}</span>
    </button>
   </div>
   <a-empty v-if="!builtinOptions.length&&!projectOptions.length" :description="loading||templatesPending?'正在读取模板':'没有匹配的模板'"/>
  </a-form>
  <template #footer>
   <div class="edo-drawer-actions">
    <a-button v-if="canConfigure" :disabled="!selectedApp||saving" @click="configure">按方案配置</a-button>
    <a-button :disabled="saving" @click="emit('close')">取消</a-button>
    <a-button type="primary" :disabled="(!forApplicationForm&&!selectedApp)||!choice||!canCreate||invalidName" :loading="saving" @click="create">{{ forApplicationForm?t('applicationForm.addWorkflowDraft'):'创建发布草稿' }}</a-button>
   </div>
  </template>
 </a-drawer>
</template>

<style scoped>
.market-grid {display:grid;grid-template-columns:repeat(2,minmax(0,1fr));gap:10px}
.market-filters,.market-detection {display:flex;align-items:center;flex-wrap:wrap;gap:8px;margin-bottom:12px}
.market-detection span {overflow-wrap:anywhere}
.market-filters .ant-input-affix-wrapper {max-width:220px}
.market-option {display:grid;gap:4px;padding:12px;border:1px solid var(--edo-border);border-radius:8px;text-align:start;background:var(--edo-surface);color:inherit;cursor:pointer;overflow-wrap:anywhere}
.market-option span {font-size:12px;color:var(--edo-muted)}
.market-option:not(:disabled):hover {background:var(--edo-surface-soft)}
.market-option[aria-pressed=true],.market-option[aria-pressed=true]:hover {background:var(--edo-primary-soft);color:var(--edo-nav-selected-color)}
.market-option:disabled {cursor:not-allowed;opacity:.65}
.market-option:focus-visible {outline:2px solid var(--edo-primary);outline-offset:2px}
.market-platforms {display:grid;grid-template-columns:repeat(3,minmax(0,1fr));gap:10px}
.market-platforms + .market-grid {margin-top:16px}
.market-platform {position:relative;justify-items:center;align-content:center;min-height:100px;gap:6px}
.platform-logo {font-size:34px;color:#1685df}
.platform-logo.kubernetes {font-size:30px;color:#3971d9}
.market-check,.market-pick {position:absolute;top:8px}
.market-check {right:8px}
.market-option .market-pick {left:8px;color:var(--edo-nav-selected-color);font-size:11px}
@media(max-width:620px){.market-grid{grid-template-columns:minmax(0,1fr)}}
@media(max-width:560px){
 .market-platforms {grid-template-columns:minmax(0,1fr)}
 .market-platform {display:flex;align-items:center;min-height:54px;gap:10px;padding:8px 12px}
 .platform-logo {width:30px;height:30px}
 .market-pick,.market-check {position:static}
 .market-check {margin-left:auto}
}
</style>
