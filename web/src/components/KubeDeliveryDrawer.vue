<script setup lang="ts">
import { computed, onBeforeUnmount, ref, watch } from 'vue'
import { message } from 'ant-design-vue'
import client from '@/api/client'
import { readKubeSnapshotMeta } from '@/api/kubernetes'
import { useKubeResourceEvents } from '@/composables/useKubeResourceEvents'
import { apiErrorMessage } from '@/api/resources'
import { useAuthStore } from '@/stores/auth'
import KubeEditorSelect from '@/components/KubeEditorSelect.vue'

type Resource='helmreleases'|'rollouts'
type Action='version'|'image'|'promote'|'abort'
interface Release {
 metadata:{name:string;namespace:string;uid:string;resourceVersion:string;generation:number}
 kind:string;phase:string;current:boolean;canChange:boolean;canPromote?:boolean;canAbort?:boolean
 chart?:string;repository?:string;version?:string;attempted?:string;history?:Array<{version:string;status:string}>
 containers?:Array<{name:string;image:string}>;strategy?:'blueGreen'|'canary';stable?:string;candidate?:string
 activeService?:string;previewService?:string;stableService?:string;canaryService?:string;step?:number;steps?:number;weight?:number
}
interface Change {uid:string;resource_version:string;action:Action;version:string;container:string}
const props=defineProps<{clusters:Array<{id:string;name:string}>;scopes:Array<{cluster:string;namespaces:string[]}>;catalogs:Record<string,{names:string[];ready?:boolean}>}>()
const emit=defineEmits<{close:[];catalog:[id:string]}>()
const auth=useAuthStore()
const modes=computed(()=>[
 {resource:'helmreleases' as const,title:'Helm Chart',code:'kubernetes.helm'},
 {resource:'rollouts' as const,title:'蓝绿与金丝雀',code:'kubernetes.rollout'},
].filter(item=>auth.canAny([item.code+'.read'])))
const resource=ref<Resource>(modes.value[0]?.resource||'helmreleases')
const mode=computed(()=>modes.value.find(item=>item.resource===resource.value))
const helm=computed(()=>resource.value==='helmreleases')
const cluster=ref(props.scopes.length===1?props.scopes[0]!.cluster:'')
const clusterName=computed(()=>props.clusters.find(row=>row.id===cluster.value)?.name)
const namespaceOptions=computed(()=>{
 const names=props.scopes.find(row=>row.cluster===cluster.value)?.namespaces||[]
 return names.includes('*')?props.catalogs[cluster.value]?.names||[]:names
})
const namespace=ref(namespaceOptions.value.length===1?namespaceOptions.value[0]!:''), selectedUID=ref('')
const results=ref<Release[]>([]),error=ref(''),stale=ref(false),refreshing=ref(false),pending=ref(false)
const selected=computed(()=>results.value.find(row=>row.metadata.uid===selectedUID.value))
const version=ref(''),container=ref(''),saving=ref(false),preview=ref<{target:string;name:string;body:Change}>()
const currentImage=computed(()=>selected.value?.containers?.find(item=>item.name===container.value)?.image)
const canUpdate=computed(()=>Boolean(mode.value&&auth.canAny([mode.value.code+'.update'])))
const actor=()=>JSON.stringify([auth.user?.id,auth.user?.project_id,auth.user?.department_id,auth.user?.is_superuser,[...(auth.user?.permissions||[])].sort(),localStorage.getItem('edo.project')])
const initial=actor(),project=auth.user?.project_id
const target=()=>JSON.stringify([actor(),cluster.value,namespace.value,resource.value])
const valid=()=>!closed&&actor()===initial&&project&&project===localStorage.getItem('edo.project')&&mode.value&&clusterName.value&&namespace.value&&namespaceOptions.value.includes(namespace.value)
const locked=computed(()=>saving.value||Boolean(preview.value))
const writable=computed(()=>canUpdate.value&&!locked.value&&!error.value&&!stale.value&&Boolean(selected.value))
const base=()=>`/deployments/clusters/${encodeURIComponent(cluster.value)}/${resource.value}`
const actions:Record<Action,string>={version:'更新 Chart 版本',image:'发布新镜像',promote:'推进到下一阶段',abort:'终止本次发布'}
const phases:Record<string,string>={Ready:'就绪',Healthy:'健康',Progressing:'发布中',Suspended:'已挂起',Paused:'暂停',Failed:'失败',Degraded:'异常',Unknown:'尚无状态'}
const describe=(item:Release)=>phases[item.phase]||item.phase||'尚无状态'
const options=(signal:AbortSignal)=>({headers:{'X-EDO-Project-ID':project},signal,params:{namespace:namespace.value}})
let read:AbortController|undefined,write:AbortController|undefined,closed=false
let dirty=false
async function load(manual=false){
 if(!valid()||locked.value||(!manual&&pending.value))return
 dirty=false
 read?.abort()
 const req=new AbortController(),scope=target()
 read=req;pending.value=true;refreshing.value=manual
 const active=()=>!req.signal.aborted&&valid()&&scope===target()
 try{
  let cursor='',expired=false
  const rows:Release[]=[]
  for(let page=0;page<20;page++){
   const response=await client.get<{items:Release[];continue?:string}>(base(),{...options(req.signal),params:{namespace:namespace.value,continue:cursor}})
   if(!active())return
   expired ||= Boolean(readKubeSnapshotMeta(response.headers).stale)
   rows.push(...response.data.items)
   cursor=response.data.continue||''
   if(!cursor)break
  }
  if(cursor){error.value='发布资源过多，请缩小范围后重试';return}
  results.value=rows;stale.value=expired;error.value=''
  if(selectedUID.value&&!selected.value)selectedUID.value=''
 }catch(e){
  if(active()){
   error.value=apiErrorMessage(e)
   const status=(e as {response?:{status:number}})?.response?.status
   if([401,403,404].includes(status||0)){results.value=[];selectedUID.value=''}
  }
 }finally{if(active()){pending.value=false;refreshing.value=false}}
}
function reset(){
 read?.abort();write?.abort()
 dirty=false
 results.value=[];error.value='';stale.value=false;pending.value=false;refreshing.value=false
 selectedUID.value='';preview.value=undefined;saving.value=false
}
watch(actor,()=>{if(initial!==actor()){reset();emit('close')}},{flush:'sync'})
watch(cluster,id=>{if(id&&props.scopes.find(row=>row.cluster===id)?.namespaces.includes('*')&&!props.catalogs[id]?.ready)emit('catalog',id)},{immediate:true})
watch(cluster,()=>{namespace.value=namespaceOptions.value.length===1?namespaceOptions.value[0]!:''},{flush:'sync'})
watch(namespaceOptions,names=>{if(!names.includes(namespace.value))namespace.value=names.length===1?names[0]!:''})
const streamScope=()=>valid()?target():''
watch(streamScope,reset)
useKubeResourceEvents({
 scope:streamScope,cluster:()=>cluster.value,namespaces:()=>[namespace.value],
 project:()=>project!,delivery:()=>resource.value,
 resources:()=>({[resource.value]:selected.value?[`${namespace.value}/${selected.value.metadata.name}`]:[]}),
 refresh(){dirty=true;void load()},
})
watch([pending,locked],()=>{if(dirty)void load()})
watch(selectedUID,()=>{
 preview.value=undefined;version.value=''
 const containers=selected.value?.containers
 container.value=containers?.length===1?containers[0]!.name:''
},{flush:'sync'})
watch(container,()=>{version.value=''})
onBeforeUnmount(()=>{closed=true;reset()})
async function change(action:Action,confirm=false){
 const item=selected.value
 if(!valid()||!item||!canUpdate.value||saving.value||stale.value||error.value)return
 const scope=target(),name=item.metadata.name
 const body:Change={action,uid:item.metadata.uid,resource_version:item.metadata.resourceVersion,version:['image','version'].includes(action)?version.value.trim():'',container:action==='image'?container.value:''}
 if(confirm&&(!preview.value||preview.value.target!==scope||preview.value.name!==name||JSON.stringify(body)!==JSON.stringify(preview.value.body)))return
 if(!confirm&&preview.value)return
 read?.abort();pending.value=false;refreshing.value=false
 const req=new AbortController()
 write=req;saving.value=true
 const active=()=>!req.signal.aborted&&valid()&&scope===target()&&canUpdate.value
 try{
  const path=base()+'/'+encodeURIComponent(name)
  if(confirm){
   await client.patch(path,body,options(req.signal))
   if(!active())return
   preview.value=undefined;version.value='';message.success('已提交，请查看控制器状态确认发布结果')
  }else{
   await client.post(path+'/preview',body,options(req.signal))
   if(active())preview.value={target:scope,name,body}
  }
 }catch(e){if(active()){preview.value=undefined;message.error(apiErrorMessage(e))}}
 finally{if(active()){saving.value=false;if(!preview.value)void load()}}
}
</script>
<template>
 <a-drawer open title="集群发布" width="min(720px, 100vw)" :closable="!saving" :mask-closable="!saving" :keyboard="!saving" @close="!saving&&emit('close')">
  <div class="delivery-tools">
   <div class="edo-segmented-tabs" role="group" aria-label="发布类型">
    <button v-for="item in modes" :key="item.resource" type="button" class="edo-tab-item" :aria-pressed="resource===item.resource" :disabled="locked" @click="resource=item.resource">{{ item.title }}</button>
   </div>
   <a-button :disabled="locked||!namespace" :loading="refreshing" @click="load(true)">刷新</a-button>
  </div>
  <a-form layout="vertical">
   <div class="delivery-grid">
    <a-form-item label="集群"><KubeEditorSelect active v-model:value="cluster" :disabled="locked" :options="clusters.filter(c=>scopes.some(scope=>scope.cluster===c.id)).map(c=>({value:c.id,label:c.name}))" placeholder="选择集群"/></a-form-item>
    <a-form-item label="命名空间"><KubeEditorSelect active show-search v-model:value="namespace" :disabled="locked||!cluster" :options="namespaceOptions.map(value=>({value,label:value}))" placeholder="选择命名空间"/></a-form-item>
   </div>
   <p class="delivery-note">{{ helm?'读取 Flux HelmRelease v2，可为同命名空间的 HelmRepository 切换 Chart 版本。':'读取 Argo Rollouts v1alpha1，沿用现有蓝绿或金丝雀策略。' }}</p>
   <div role="status" class="delivery-state">{{ error||(stale?'最近同步失败，当前快照已过期':pending&&!results.length?'正在读取发布快照':namespace&&!results.length?'没有匹配的发布资源':'') }}</div>
   <a-form-item :label="helm?'HelmRelease':'Rollout'">
    <KubeEditorSelect active show-search v-model:value="selectedUID" option-filter-prop="label" :disabled="locked||!namespace" :options="results.map(row=>({value:row.metadata.uid,label:row.metadata.name+' '+describe(row),resource:row}))" placeholder="选择发布资源">
     <template #option="{resource: row}"><span class="edo-meta">{{ row.metadata.name }}<span class="edo-tag">{{ describe(row) }}</span></span></template>
    </KubeEditorSelect>
   </a-form-item>
   <template v-if="selected">
    <dl class="delivery-summary">
     <dt>控制器状态</dt><dd>{{ describe(selected) }}</dd>
     <template v-if="helm">
      <dt>Chart</dt><dd>{{ selected.repository||'—' }} / {{ selected.chart||'—' }}</dd>
      <dt>目标版本</dt><dd>{{ selected.version||'仓库默认' }}</dd>
      <dt>最近尝试</dt><dd>{{ selected.attempted||'—' }}</dd>
      <dt>发布历史</dt><dd><template v-if="selected.history?.length"><div v-for="(row,index) in selected.history" :key="index"><span class="edo-meta">{{ row.version }}<span class="edo-tag">{{ row.status }}</span></span></div></template><template v-else>—</template></dd>
     </template>
     <template v-else>
      <dt>发布策略</dt><dd>{{ selected.strategy==='blueGreen'?'蓝绿':selected.strategy==='canary'?'金丝雀':'未知' }}</dd>
      <dt>稳定版 / 候选版</dt><dd>{{ selected.stable||'—' }} / {{ selected.candidate||'—' }}</dd>
      <template v-if="selected.strategy==='blueGreen'">
       <dt>正式 / 预览服务</dt><dd>{{ selected.activeService||'—' }} / {{ selected.previewService||'—' }}</dd>
      </template>
      <template v-else>
       <dt>稳定 / 金丝雀服务</dt><dd>{{ selected.stableService||'—' }} / {{ selected.canaryService||'—' }}</dd>
       <dt>当前步骤</dt><dd>{{ selected.steps?Math.min((selected.step??0)+1,selected.steps)+' / '+selected.steps:'—' }}</dd>
       <template v-if="selected.weight!==undefined"><dt>控制器权重</dt><dd>{{ selected.weight }}%</dd></template>
      </template>
      <dt>容器镜像</dt><dd><div v-for="row in selected.containers" :key="row.name"><span class="edo-meta"><span class="edo-tag">{{ row.name }}</span>{{ row.image }}</span></div></dd>
     </template>
    </dl>
    <template v-if="canUpdate&&selected.canChange">
     <a-form-item v-if="!helm" label="更新容器">
      <KubeEditorSelect active v-model:value="container" :disabled="locked" :options="selected.containers?.map(row=>({value:row.name,label:row.name}))"/>
     </a-form-item>
     <a-form-item :label="helm?'新 Chart 版本':'新镜像'">
      <a-input v-model:value="version" :disabled="locked||(!helm&&!currentImage)" :placeholder="helm?'填写完整版本号，如 1.2.3':'填写同一仓库镜像的完整地址和标签或摘要'"/>
     </a-form-item>
    </template>
   </template>
  </a-form>
  <a-alert v-if="preview" type="warning" show-icon :description="preview.body.action==='abort'?'控制器将停止推进并恢复稳定版本流量，目标镜像配置仍会保留。':preview.body.action==='promote'?'将结束当前暂停点，继续执行已配置的发布策略。':'已通过集群预检，确认后将发布 '+preview.body.version">
   <template #message><span class="edo-meta">{{ actions[preview.body.action] }}<span class="edo-tag">{{ clusterName }}</span><span class="edo-tag">{{ namespace }}</span>{{ preview.name }}</span></template>
  </a-alert>
  <template #footer>
   <div class="edo-drawer-actions">
    <template v-if="preview">
     <a-button :disabled="saving" @click="preview=undefined">取消</a-button>
     <a-button type="primary" :danger="preview.body.action==='abort'" :loading="saving" @click="change(preview.body.action,true)">确认{{ actions[preview.body.action] }}</a-button>
    </template>
    <template v-else>
     <a-button :disabled="saving" @click="emit('close')">关闭</a-button>
     <a-button v-if="canUpdate&&selected?.canAbort" danger :disabled="!writable" @click="change('abort')">终止发布</a-button>
     <a-button v-if="canUpdate&&selected?.canPromote" type="primary" :disabled="!writable" @click="change('promote')">推进发布</a-button>
     <a-button v-if="canUpdate&&selected?.canChange" type="primary" :disabled="!writable||!version.trim()||(!helm&&!currentImage)" :loading="saving" @click="change(helm?'version':'image')">预检变更</a-button>
    </template>
   </div>
  </template>
 </a-drawer>
</template>
<style scoped>
.delivery-tools,.delivery-grid{display:flex;align-items:center;flex-wrap:wrap;gap:10px;justify-content:space-between}
.delivery-tools{margin-bottom:16px}
.delivery-grid>*{min-width:150px;flex:1}
.delivery-summary{display:grid;grid-template-columns:auto minmax(0,1fr);gap:10px 18px;padding:12px;background:var(--edo-surface-soft);border-radius:8px}
.delivery-summary dt,.delivery-note{color:var(--edo-muted)}
.delivery-summary dd{margin:0;overflow-wrap:anywhere}
.delivery-note{margin:0}
.delivery-state{min-height:24px;color:var(--edo-muted);font-size:12px}
</style>
