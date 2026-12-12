<script setup lang="ts">
import { computed, onBeforeUnmount, ref, watch } from 'vue'
import { message } from 'ant-design-vue'
import client from '@/api/client'
import { apiErrorMessage } from '@/api/resources'
import { useAuthStore } from '@/stores/auth'
import type { Workflow, WorkflowResponse } from '@/types/pipeline'

interface ApplicationOption { id:string; name:string; is_active:boolean; repository_id:string; project_id?:string; owner_project_id?:string; access_project_id?:string }
interface Preset { key:string; name:string; category:string; steps:Array<{name:string}> }
interface Profile { ref:string; commit_sha:string; markers:string[]; compose_path?:string }
const props=defineProps<{
  mode:'quick'|'templates'
  applicationId?:string
  applications:ApplicationOption[]
  templates:Workflow[]
  templatesError?:string
  templatesPending?:boolean
  canConfigure:boolean
}>()
const emit=defineEmits<{close:[]; created:[WorkflowResponse]; configure:[applicationId:string,workflowName:string]; retry:[]}>()
const auth=useAuthStore()
const scope=()=>JSON.stringify([auth.user?.id,auth.user?.project_id,auth.user?.department_id,auth.user?.is_superuser,[...(auth.user?.permissions||[])].sort(),localStorage.getItem('edo.project')])
const initial=scope(), project=auth.user?.project_id
const canCreate=computed(()=>['application.read','workflow.read','workflow.create'].every(code=>auth.canAny([code])))
const canDetect=computed(()=>canCreate.value&&auth.canAny(['repository.read']))
const allowedApps=computed(()=>props.applications.filter(app=>app.is_active&&(app.owner_project_id||app.project_id)===project&&(!app.access_project_id||app.access_project_id===project)))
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

const recommendations=computed(()=>{
 const result=new Set<string>(), detected=profile.value
 if(!detected)return result
 if(detected.compose_path)result.add('docker-compose')
 if(detected.markers.includes('Dockerfile'))result.add('docker-container')
 const language:Record<string,string>={'go.mod':'go','package.json':'nodejs','pyproject.toml':'python','requirements.txt':'python','setup.py':'python'}
 for(const file of detected.markers){
  const key=language[file]
  if(key)result.add(key+(detected.markers.includes('Dockerfile')?'-kubernetes':'-host'))
 }
 return result
})
const entries=computed(()=>{
 const builtin=presets.value.map(item=>({
  key:'preset:'+item.key, id:item.key, kind:'preset', name:item.name, steps:item.steps.map(step=>step.name), revision:0, recommended:recommendations.value.has(item.key),
 }))
 const templates=props.templates.filter(item=>item.is_active).map(item=>({
  key:'project:'+item.id+':'+item.revision, id:item.id, kind:'project', name:item.name, steps:(item.stages||[]).map(stage=>stage.name), revision:item.revision, recommended:false,
 }))
 const order=[...recommendations.value]
 return [...builtin,...templates].sort((a,b)=>Number(b.recommended)-Number(a.recommended)||(a.recommended?order.indexOf(a.id)-order.indexOf(b.id):0))
})
const visible=computed(()=>entries.value.filter(item=>(group.value==='all'||group.value===item.kind)&&[item.name,...item.steps].join(' ').toLowerCase().includes(query.value.trim().toLowerCase())))
const choice=computed(()=>visible.value.find(item=>item.key===selected.value))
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
 if(props.mode==='quick')void detect()
},{immediate:true})
void loadPresets()

function configure(){
 if(!current()||!props.canConfigure||!selectedApp.value||saving.value)return
 emit('configure',selectedApp.value.id,name.value.trim())
}
async function create(){
 const entry=choice.value,application=selectedApp.value
 if(!entry||!application||!current()||saving.value)return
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
 <a-drawer open :title="mode==='quick'?'快速发布':'应用模板市场'" width="min(780px, 100vw)" :closable="!saving" :mask-closable="!saving" :keyboard="!saving" @close="!saving&&emit('close')">
  <a-form layout="vertical">
   <div class="market-grid">
    <a-form-item label="应用" required>
     <a-select :value="app||undefined" @update:value="app=$event" aria-label="选择应用" show-search option-filter-prop="label" placeholder="选择当前项目的应用" :disabled="saving" :options="allowedApps.map(item=>({label:item.name,value:item.id}))" />
    </a-form-item>
    <a-form-item label="流水线名称"><a-input v-model:value="name" :maxlength="128" placeholder="默认使用模板名称" :disabled="saving"/></a-form-item>
   </div>
   <div v-if="selectedApp && canDetect" class="market-detection">
    <a-button size="small" :disabled="saving" :loading="detecting" @click="detect">{{ profile||detectError?'重新识别':'识别仓库' }}</a-button>
    <span v-if="profile">{{ profile.ref }} · {{ profile.commit_sha.slice(0,8) }} · {{ [...profile.markers,profile.compose_path].filter(Boolean).join('、') || '未识别出常用构建文件' }}</span>
    <span v-else-if="detectError" role="alert">{{ detectError }}</span>
   </div>
   <div class="market-filters">
    <div class="edo-segmented-tabs" role="group" aria-label="模板来源">
     <button v-for="item in groups" :key="item.id" type="button" class="edo-tab-item" :aria-pressed="group===item.id" :disabled="saving" @click="group=item.id">{{ item.name }}</button>
    </div>
    <a-input v-model:value="query" allow-clear aria-label="搜索模板" placeholder="搜索模板或阶段" :disabled="saving"/>
   </div>
   <div v-if="loadingError||templatesError" class="market-detection" role="alert">
    <span>{{ loadingError||templatesError }}</span><a-button size="small" @click="loadingError?loadPresets():emit('retry')">重试</a-button>
   </div>
   <div v-if="visible.length" class="market-grid" role="group" aria-label="应用模板">
    <button v-for="item in visible" :key="item.key" type="button" class="market-option" :aria-pressed="selected===item.key" :disabled="saving" @click="selected=item.key">
     <span v-if="item.recommended" class="market-pick">仓库匹配</span>
     <span v-else-if="item.kind==='project'">项目模板 · v{{ item.revision }}</span>
     <strong>{{ item.name }}</strong>
     <span>{{ item.steps.join(' → ') || '仅代码源' }}</span>
    </button>
   </div>
   <a-empty v-else :description="loading||templatesPending?'正在读取模板':'没有匹配的模板'"/>
  </a-form>
  <template #footer>
   <div class="edo-drawer-actions">
    <a-button v-if="canConfigure" :disabled="!selectedApp||saving" @click="configure">按方案配置</a-button>
    <a-button :disabled="saving" @click="emit('close')">取消</a-button>
    <a-button type="primary" :disabled="!selectedApp||!choice||!canCreate" :loading="saving" @click="create">创建发布草稿</a-button>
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
.market-option:hover,.market-option[aria-pressed=true] {border-color:var(--edo-primary)}
.market-option[aria-pressed=true] {background:color-mix(in srgb,var(--edo-primary) 9%,var(--edo-surface))}
.market-option:focus-visible {outline:2px solid var(--edo-primary);outline-offset:2px}
.market-option .market-pick {color:var(--edo-nav-selected-color)}
@media(max-width:620px){.market-grid{grid-template-columns:minmax(0,1fr)}}
</style>
