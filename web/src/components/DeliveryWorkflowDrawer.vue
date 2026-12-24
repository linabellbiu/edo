<script setup lang="ts">
import ResourceCreateButton from '@/components/ResourceCreateButton.vue'
import type { CreatedResource } from '@/types/resourceCreation'
import { ownsProjectApplication } from '@/utils/applicationProject'
import {computed,onBeforeUnmount,onMounted,reactive,ref,watch} from 'vue'
import {useI18n} from 'vue-i18n'
import {message} from 'ant-design-vue'
import client from '@/api/client'
import {apiErrorMessage} from '@/api/resources'
import {deliveryKinds,getDeliveryDefaults,oneDeliveryTask,type DeliveryKind,type DeliveryDefault,type DeliveryPlan,type DeliveryTemplate} from '@/api/delivery'
import {deploymentInfrastructureOptions,deploymentNamespaceOptions,namespaceOutsideGrant} from '@/api/projectInfrastructureAuthorization'
import {capabilityOf,environmentIDsOf,type InfrastructureHost,type InfrastructureEnvironment,type InfrastructureCluster} from '@/api/infrastructure'
import type {PipelineBuildPlan,WorkflowResponse} from '@/types/pipeline'
import {kubernetesResourceName,kubernetesDeploymentTargetNameError} from '@/utils/kubernetesDeployment'
import ComposeDeliveryFields from '@/components/ComposeDeliveryFields.vue'
import HostRuntimeDot from '@/components/HostRuntimeDot.vue'
import KubernetesClusterSelect from '@/components/KubernetesClusterSelect.vue'
import {newComposeDeliveryForm} from '@/utils/composeDelivery'
import {useAuthStore} from '@/stores/auth'
const props=defineProps<{open:boolean;initialName?:string;applicationId?:string;applicationName?:string;initialKind?:DeliveryKind;initialCluster?:string;initialNamespace?:string;initialWorkload?:string;initialContainer?:string}>()
const emit=defineEmits<{'update:open':[boolean];created:[WorkflowResponse]}>()
const {t}=useI18n()
const auth=useAuthStore()
const composeForm=ref(newComposeDeliveryForm()),composeFields=ref<{validate:()=>boolean}>()
const existingCompose=computed(()=>form.kind==='compose_existing')
const canCreateCompose=computed(()=>Boolean(auth.canAny?.(['workflow.create'])&&auth.canAny?.(['deployment_plan.create'])))
const defaults=ref<DeliveryDefault[]>([]),plans=ref<DeliveryPlan[]>([]),templates=ref<DeliveryTemplate[]>([]),builds=ref<PipelineBuildPlan[]>([]),applications=ref<Array<{id:string;name:string}>>([])
const environments=ref<InfrastructureEnvironment[]>([]),hosts=ref<InfrastructureHost[]>([]),clusters=ref<InfrastructureCluster[]>([])
const loading=ref(false),saving=ref(false),ready=ref(false)
const form=reactive({application:'',kind:'docker' as DeliveryKind|'compose_existing',name:'',workflow:'',plan:'',build:'',environment:'',host:'',cluster:'',namespace:'default',workload:'',container:'',directory:''})
type Registry={id:string;project_id:string;name:string;is_active:boolean}
const registries=ref<Registry[]>([]),registryLoading=ref(false),registryError=ref('')
const registryChoice=ref<string>(),imageChoice=ref<string>(),tagChoice=ref<string>()
const currentDefault=computed(()=>defaults.value.find(item=>item.kind===form.kind))
const workflowOptions=computed(()=>[{value:'',label:t('delivery.builtin')},...templates.value.filter(item=>item.is_active&&oneDeliveryTask(item)).map(item=>({value:item.id,label:item.name}))])
const planOptions=computed(()=>[{value:'',label:t('delivery.builtin')},...plans.value.filter(item=>item.is_active&&item.kind===form.kind).map(item=>({value:item.id,label:item.name}))])
const buildOptions=computed(()=>builds.value.filter(item=>item.is_active&&(form.kind==='script'?item.kind==='script'&&Boolean(item.artifact_path):item.kind==='dockerfile'&&(form.kind!=='kubernetes'||Boolean(item.image_registry_id)))).map(item=>({value:item.id,label:item.name})))
const applicationName=computed(()=>props.applicationId?props.applicationName||'':applications.value.find(item=>item.id===form.application)?.name||'')
const showRegistry=computed(()=>form.kind!=='script')
const imageDelivery=computed(()=>!existingCompose.value&&showRegistry.value)
const registryRequired=computed(()=>imageDelivery.value||(existingCompose.value&&!!registryChoice.value))
const selectedBuild=computed(()=>builds.value.find(item=>item.id===form.build&&item.is_active))
const selectedPlan=computed(()=>form.plan?plans.value.find(item=>item.id===form.plan&&item.kind===form.kind&&item.is_active):currentDefault.value?.builtin?.deployment)
const templateOverride=computed(()=>templates.value.find(item=>item.id===form.workflow&&item.is_active)?.stages.flatMap(stage=>stage.tasks).find(task=>task.type==='deploy')?.config.deployment_override)
const planImage=computed(()=>selectedPlan.value?.execution_config?.deployment_inputs?.find(item=>item.kind==='registry'))
const kubeImage=computed(()=>templateOverride.value?.deployment_inputs?.find(item=>item.kind==='registry')||planImage.value)
const templateDeployment=computed(()=>!form.plan||Boolean(selectedPlan.value?.execution_config?.kubernetes))
const namespaceError=computed(()=>form.kind==='kubernetes'?kubernetesDeploymentTargetNameError('namespace',form.namespace):'')
const workloadError=computed(()=>form.kind==='kubernetes'?kubernetesDeploymentTargetNameError('workload_name',form.workload,templateDeployment.value):'')
const canUseRegistry=computed(()=>auth.canAny(['image_registry.read'])&&auth.canAny(['image_registry.execute']))
const registryOptions=computed(()=>canUseRegistry.value?registries.value.map(item=>({value:item.id,label:item.name})):[])
const buildRegistry=computed(()=>registryOptions.value.find(item=>item.value===selectedBuild.value?.image_registry_id))
const buildHint=computed(()=>{
 if(!imageDelivery.value)return t('delivery.scriptBuild')
 if(!selectedBuild.value)return form.kind==='kubernetes'?t('delivery.kubeBuild'):undefined
 const source=buildRegistry.value?.label||(!selectedBuild.value.image_registry_id?t('delivery.localBuild'):undefined)
 return source
})
// 多服务 Compose 仅保存本次明确选择的部署仓库，不从上游构建或部署方案推断。
const deploymentRegistry=computed({
 get(){
  if(existingCompose.value)return registryOptions.value.find(item=>item.value===registryChoice.value)?.value
  const plan=selectedPlan.value?.execution_config
  if(form.kind!=='kubernetes'&&planImage.value){
   const fixed=plan?.deployment_registry_id||planImage.value.registry_id
   return registryOptions.value.find(item=>item.value===fixed)?.value
  }
  const saved=form.kind==='kubernetes'?templateOverride.value?.deployment_registry_id||kubeImage.value?.registry_id:undefined
  const id=registryChoice.value??(saved||plan?.deployment_registry_id||(form.kind==='kubernetes'?undefined:buildRegistry.value?.value))
  return registryOptions.value.find(item=>item.value===id)?.value
 },
 set(id:string|undefined){registryChoice.value=id},
})
const deploymentImage=computed({
 get:()=>imageChoice.value??(kubeImage.value?.registry_id===deploymentRegistry.value&&kubeImage.value?.image||applicationName.value),
 set:(value:string)=>{imageChoice.value=value},
})
const deploymentTag=computed({
 get:()=>tagChoice.value??(kubeImage.value?.registry_id===deploymentRegistry.value&&kubeImage.value?.tag||'${EDO_IMAGE_TAG}'),
 set:(value:string)=>{tagChoice.value=value},
})
const registryIssue=computed(()=>{
 if(!showRegistry.value)return ''
 if(!canUseRegistry.value)return t('delivery.registryDenied')
 if(registryError.value)return registryError.value
 if(registryLoading.value||!ready.value)return ''
 if(!registryOptions.value.length)return t('delivery.registryEmpty')
 if(existingCompose.value)return registryChoice.value&&!deploymentRegistry.value?t('delivery.selectRegistry'):''
 if(selectedBuild.value?.image_registry_id&&!buildRegistry.value)return t('delivery.buildUnavailable')
 if(form.kind!=='kubernetes'&&planImage.value&&!deploymentRegistry.value)return t('delivery.planUnavailable')
 return ''
})
const composeRegistryHint=computed(()=>existingCompose.value&&!deploymentRegistry.value?t('delivery.composeRegistryHint'):'')
const environmentHosts=computed(()=>hosts.value.filter(host=>host.is_active&&(!form.environment||environmentIDsOf(host).includes(form.environment))))
const hostByID=computed(()=>new Map(environmentHosts.value.map(host=>[host.id,host])))
const hostOptions=computed(()=>{
 const options:Array<{value:string;label:string;disabled?:boolean;reason?:string}>=[]
 if(form.kind==='kubernetes')return options
 for(const host of environmentHosts.value){
  if(existingCompose.value&&host.mode!=='ssh')continue
  // 只用当前项目候选中的实际能力，区分“未配置”和“已配置但不可用”。
  const required=existingCompose.value?[capabilityOf(host,'ssh'),capabilityOf(host,'docker')]
   :form.kind==='script'?[capabilityOf(host,'ssh')??capabilityOf(host,'local_exec')]
   :[capabilityOf(host,'docker')]
  if(required.some(cap=>!cap||!['ready','unchecked','unreachable'].includes(cap.status)))continue
  const issue=required.find(cap=>cap?.status==='unreachable')??required.find(cap=>cap?.status==='unchecked')
  if(!issue){options.push({value:host.id,label:host.name});continue}
  const capability=issue.kind==='local_exec'?t('delivery.localExec'):issue.kind==='ssh'?'SSH':'Docker'
  const reason=t(issue.status==='unchecked'?'delivery.hostUnchecked':'delivery.hostUnreachable',{capability})
  options.push({value:host.id,label:host.name,reason,disabled:true})
 }
 return options
})
// 集群列表已由接口按项目和权限过滤，独立集群不依赖环境中的 SSH 主机。
const clusterOptions=computed(()=>clusters.value.filter(cluster=>cluster.is_active).map(cluster=>({value:cluster.id,label:cluster.name})))
const selectedCluster=computed(()=>clusters.value.find(cluster=>cluster.is_active&&cluster.id===form.cluster))
const namespaceOptions=computed(()=>deploymentNamespaceOptions(selectedCluster.value))
const namespaceDenied=computed(()=>namespaceOutsideGrant(namespaceOptions.value,form.namespace))
function selectKind(){registryChoice.value=undefined;imageChoice.value=undefined;tagChoice.value=undefined;form.environment='';form.workflow=currentDefault.value?.workflow_template_id||'';form.plan=currentDefault.value?.deployment_plan_id||'';form.build='';form.host='';form.cluster=''}
let epoch=0,disposed=false,controller:AbortController|undefined
const loadedIdentity=ref(''),loadedProject=ref('')
function identity(){return JSON.stringify([auth.user?.id,auth.user?.project_id,auth.user?.department_id,auth.user?.is_superuser,[...(auth.user?.permissions||[])].sort(),typeof localStorage==='undefined'?'':localStorage.getItem('edo.project')])}
function reset(){epoch++;controller?.abort();ready.value=false;loading.value=false;saving.value=false;loadedIdentity.value='';loadedProject.value='';registries.value=[];registryLoading.value=false;registryError.value='';defaults.value=[];plans.value=[];templates.value=[];builds.value=[];applications.value=[];environments.value=[];hosts.value=[];clusters.value=[];composeForm.value=newComposeDeliveryForm()}
function current(){return !disposed&&props.open&&loadedIdentity.value===identity()&&!!loadedProject.value}
function projectChanged(){if(loadedIdentity.value&&loadedIdentity.value!==identity()){reset();emit('update:open',false)}}
async function loadRegistries(){
 if(!current()||!showRegistry.value||!canUseRegistry.value||registryLoading.value||!controller)return
 const project=loadedProject.value,signal=controller.signal
 registryLoading.value=true;registryError.value=''
 try{
  const {data}=await client.get<{image_registries:Registry[]}>('/image-registries',{headers:{'X-EDO-Project-ID':project},signal})
  if(!signal.aborted&&current())registries.value=data.image_registries.filter(item=>item.is_active&&item.project_id===project)
 }catch(error){if(!signal.aborted&&current())registryError.value=apiErrorMessage(error)}
 finally{if(!signal.aborted)registryLoading.value=false}
}
watch([ready,showRegistry],()=>{if(ready.value&&showRegistry.value&&!registries.value.length)void loadRegistries()})
watch(applicationName,(name,previous)=>{
 if(!name)return
 if(!props.initialWorkload&&form.workload===kubernetesResourceName(previous))form.workload=kubernetesResourceName(name)
 if(!props.initialContainer&&form.container===kubernetesResourceName(previous))form.container=kubernetesResourceName(name)
})
function canSelectCreated(item: CreatedResource){
 return current()&&ready.value&&!saving.value&&loadedProject.value===item.project_id&&item.is_active
}
function applicationCreated(item: CreatedResource){
 if(!canSelectCreated(item)||props.applicationId)return
 applications.value=[item,...applications.value.filter(row=>row.id!==item.id)]
 form.application=item.id
}
function registryCreated(item: CreatedResource){
 if(!canSelectCreated(item)||!canUseRegistry.value||!existingCompose.value&&form.kind!=='kubernetes'&&planImage.value)return
 registries.value=[item,...registries.value.filter(row=>row.id!==item.id)]
 deploymentRegistry.value=item.id
}
function buildCreated(item: CreatedResource,index?:number){
 if(!canSelectCreated(item)||!item.build)return
 builds.value=[item.build,...builds.value.filter(row=>row.id!==item.id)]
 if(index!==undefined){
  const binding=composeForm.value.services[index]
  if(!binding||item.build.kind!=='dockerfile'||!item.build.image_registry_id){message.info(t('resourceCreate.unavailable'));return}
  binding.build_plan_id=item.id
 }else if(buildOptions.value.some(option=>option.value===item.id))form.build=item.id
 else {message.info(t('resourceCreate.unavailable'));return}
 if(item.build.image_registry_id&&showRegistry.value&&!registryOptions.value.some(option=>option.value===item.build?.image_registry_id))void loadRegistries()
}
async function planCreated(item: CreatedResource){
 if(!canSelectCreated(item)||!controller)return
 const request=epoch,kind=form.kind,signal=controller.signal
 try{
  const {data}=await client.get<{deployment_plans:DeliveryPlan[]}>('/deployment-plans',{headers:{'X-EDO-Project-ID':loadedProject.value},signal})
  if(request!==epoch||signal.aborted||!canSelectCreated(item)||kind!==form.kind)return
  plans.value=data.deployment_plans
  if(planOptions.value.some(option=>option.value===item.id))form.plan=item.id
  else message.info(t('resourceCreate.unavailable'))
 }catch(cause){if(!signal.aborted&&current())message.error(apiErrorMessage(cause))}
}
async function load(){
 const project=auth.user?.project_id
 if(!project||typeof localStorage==='undefined'||localStorage.getItem('edo.project')!==project)return
 const request=++epoch,scope=identity();controller?.abort();controller=new AbortController()
 const options={headers:{'X-EDO-Project-ID':project},signal:controller.signal}
 loading.value=true;ready.value=false
 try{
  const [d,p,w,b,a,infra]=await Promise.all([getDeliveryDefaults(options),client.get<{deployment_plans:DeliveryPlan[]}>('/deployment-plans',options),client.get<{workflow_templates:DeliveryTemplate[]}>('/workflow-templates',options),client.get<{build_plans:typeof builds.value}>('/build-plans',options),props.applicationId?Promise.resolve({data:{applications:[]}}):client.get<{applications:typeof applications.value}>('/applications',options),deploymentInfrastructureOptions(options.signal)])
  if(disposed||request!==epoch||scope!==identity()||!props.open)return
  defaults.value=d;plans.value=p.data.deployment_plans;templates.value=w.data.workflow_templates;builds.value=b.data.build_plans;applications.value=a.data.applications.filter(app=>ownsProjectApplication(app,project));environments.value=infra.environments;hosts.value=infra.hosts;clusters.value=infra.clusters
  const resourceName=props.applicationName?kubernetesResourceName(props.applicationName):''
  Object.assign(form,{application:props.applicationId||'',kind:props.initialKind&&deliveryKinds.includes(props.initialKind)?props.initialKind:'docker',name:props.initialName||'',environment:'',namespace:props.initialNamespace||'default',workload:props.initialWorkload||resourceName,container:props.initialContainer||resourceName,directory:''})
  selectKind();form.cluster=props.initialCluster||''
  loadedIdentity.value=scope;loadedProject.value=project;ready.value=true
 }catch(error){if(request===epoch&&scope===identity())message.error(apiErrorMessage(error))}finally{if(request===epoch)loading.value=false}
}
async function submit(path:string,body:unknown){
 if(!current())return
 const scope=identity();controller?.abort();controller=new AbortController();const signal=controller.signal
 registryLoading.value=false
 saving.value=true
 try{
  const result=await client.post<WorkflowResponse>(path,body,{headers:{'X-EDO-Project-ID':loadedProject.value},signal})
  if(signal.aborted||!current()||identity()!==scope)return
  message.success(t('delivery.created'));emit('created',result.data);emit('update:open',false)
 }catch(error){if(!signal.aborted&&current()&&identity()===scope)message.error(apiErrorMessage(error))}finally{if(identity()===scope)saving.value=false}
}
async function create(){
 if(saving.value||!current())return
 const kube=form.kind==='kubernetes'
 if(!ready.value||!form.application||(!existingCompose.value&&!form.build)||(kube?!selectedCluster.value||!form.namespace.trim()||!form.workload.trim()||!form.container.trim():!form.host)){message.error(t('delivery.required'));return}
 if(registryRequired.value&&(registryIssue.value||!deploymentRegistry.value)){message.error(registryIssue.value||t('delivery.selectRegistry'));return}
 if(kube&&(!deploymentImage.value.trim()||!deploymentTag.value.trim())){message.error(t('delivery.imageRequired'));return}
 if(kube&&(namespaceError.value||workloadError.value)){message.error(namespaceError.value||workloadError.value);return}
 if(kube&&namespaceDenied.value){message.error(t('delivery.namespaceDenied'));return}
 if(existingCompose.value){
  if(!canCreateCompose.value)return
  if(!composeFields.value?.validate())return
  await submit(`/applications/${form.application}/compose-delivery-workflows`,{...composeForm.value,name:form.name,
   ...(deploymentRegistry.value?{deployment_registry_id:deploymentRegistry.value}:{}),
   target:{name:'application_compose',platform:'ssh',environment_id:form.environment||'',host_id:form.host,working_directory:''}})
  return
 }
 const host=hosts.value.find(item=>item.id===form.host)
 const runtime=form.kind==='kubernetes'?form.cluster:form.kind==='script'?'':host?.capabilities.find(cap=>cap.kind==='docker')?.runtime_id||''
 await submit(`/applications/${form.application}/delivery-workflows`,{kind:form.kind,name:form.name,build_plan_id:form.build,
  ...(imageDelivery.value?{deployment_registry_id:deploymentRegistry.value}:{}),
  ...(kube?{deployment_image:deploymentImage.value.trim(),deployment_tag:deploymentTag.value.trim()}:{}),
  workflow_template_id:form.workflow||'builtin',deployment_plan_id:form.plan||'builtin',expected_default_version:currentDefault.value?.version||0,target:{name:'application_delivery',platform:form.kind==='kubernetes'?'kubernetes':form.kind==='script'?'ssh':'docker',environment_id:kube?'':form.environment||'',host_id:kube?'':form.host,runtime_id:runtime,namespace:kube?form.namespace.trim():'',workload_name:form.kind==='kubernetes'?form.workload:'',container_name:form.kind==='kubernetes'?form.container:'',working_directory:form.kind==='script'?form.directory:''}})
}
watch(()=>props.open,value=>{if(value)void load();else reset()})
watch(identity,()=>{if(props.open){reset();emit('update:open',false)}},{flush:'sync'})
onMounted(()=>window.addEventListener('edo:projects-changed',projectChanged))
onBeforeUnmount(()=>{disposed=true;reset();window.removeEventListener('edo:projects-changed',projectChanged)})
// 接管和提权由用户为当前目标明确选择，切换主机后不沿用旧主机的选择。
watch(()=>form.host,(_,previous)=>{
 if(!previous)return
 composeForm.value.use_sudo=false
 composeForm.value.adopt_existing=false
})
watch(()=>props.open,value=>{if(value)composeForm.value=newComposeDeliveryForm()})
</script>
<template>
<a-drawer :open="open" :title="t('delivery.configure')" width="min(760px, 100vw)" @update:open="(value:boolean)=>emit('update:open',value)">
<a-spin :spinning="loading"><a-alert type="info" show-icon :message="t('delivery.independent')" class="hint"/>
<a-alert v-if="currentDefault&&(!currentDefault.workflow_available||!currentDefault.deployment_available)" type="warning" :message="t('delivery.unavailable')" class="hint"/>
<a-form layout="vertical"><div class="grid">
<a-form-item v-if="!applicationId" class="wide" :label="t('delivery.application')" required><div class="edo-resource-picker"><a-select :aria-label="t('delivery.application')" v-model:value="form.application" :options="applications.map(item=>({value:item.id,label:item.name}))"/>
 <ResourceCreateButton resource="applications" :disabled="saving||!ready" @created="applicationCreated"/>
</div></a-form-item>
<h3 class="edo-drawer-section-heading">{{ t('drawerSection.basic') }}</h3>
<a-form-item :label="t('delivery.kind')"><a-select :aria-label="t('delivery.kind')" v-model:value="form.kind" :options="[...deliveryKinds.map(value=>({value,label:t(`delivery.${value}`)})),{value:'compose_existing',label:'Docker Compose 与 Tag',disabled:!canCreateCompose}]" @change="selectKind"/></a-form-item>
<a-form-item :label="t('delivery.name')"><a-input :aria-label="t('delivery.name')" v-model:value="form.name" :maxlength="128"/></a-form-item>
<a-form-item v-if="!existingCompose" :label="t('delivery.workflow')"><a-select :aria-label="t('delivery.workflow')" v-model:value="form.workflow" :options="workflowOptions"/></a-form-item>
<a-form-item v-if="!existingCompose" :label="t('delivery.deployment')"><div class="edo-resource-picker"><a-select :aria-label="t('delivery.deployment')" v-model:value="form.plan" :options="planOptions"/>
 <ResourceCreateButton resource="deployment-plans" :kind="form.kind" :disabled="saving||!ready||form.kind==='compose'" @created="planCreated"/>
</div></a-form-item>
<a-form-item v-if="!existingCompose" :class="{wide:!imageDelivery}" :label="t('delivery.build')" required>
 <div class="edo-resource-picker"><a-select :aria-label="t('delivery.build')" v-model:value="form.build" :options="buildOptions"/>
  <ResourceCreateButton resource="build-plans" :kind="form.kind==='script'?'script':'dockerfile'" :context="form.kind" :disabled="saving||!ready" @created="buildCreated"/>
 </div>
 <template v-if="buildHint || (imageDelivery && selectedBuild?.platform)" #help>
  <span class="edo-meta">{{buildHint}}<span v-if="imageDelivery && selectedBuild?.platform" class="edo-tag">{{ selectedBuild.platform }}</span></span>
 </template>
</a-form-item>
<a-form-item v-if="showRegistry" :class="{wide:existingCompose}" :label="t('delivery.registry')" :required="imageDelivery" :validate-status="registryIssue?'error':undefined">
 <div class="edo-resource-picker"><a-select v-model:value="deploymentRegistry" :aria-label="t('delivery.registry')" :placeholder="t('delivery.selectRegistry')" :options="registryOptions" :loading="registryLoading" :allow-clear="existingCompose" :disabled="!canUseRegistry||registryLoading||(!existingCompose&&form.kind!=='kubernetes'&&!!planImage)" show-search option-filter-prop="label"/>
  <ResourceCreateButton resource="image-registries" :context="form.kind" :busy="registryLoading"
   :disabled="saving||!ready||!canUseRegistry||(!existingCompose&&form.kind!=='kubernetes'&&!!planImage)" @created="registryCreated"/>
 </div>
 <template v-if="registryIssue||composeRegistryHint" #help>{{ registryIssue }} <a-button v-if="registryError" type="link" size="small" @click="loadRegistries">{{ t('delivery.retry') }}</a-button>{{ composeRegistryHint }}</template>
</a-form-item>
<template v-if="form.kind==='kubernetes'">
 <a-form-item :label="t('delivery.image')" required><a-input v-model:value="deploymentImage" :aria-label="t('delivery.image')" :maxlength="255"/></a-form-item>
 <a-form-item :label="t('delivery.tag')" required><a-input v-model:value="deploymentTag" :aria-label="t('delivery.tag')" :maxlength="128"/></a-form-item>
</template>
<ComposeDeliveryFields v-if="existingCompose" ref="composeFields" v-model="composeForm" @build-created="buildCreated" :builds="builds" :disabled="saving||!ready"/>
<h3 class="edo-drawer-section-heading">{{ t('drawerSection.target') }}</h3>
<a-form-item v-if="form.kind!=='kubernetes'&&environments.some(item=>item.is_active)" :label="t('delivery.hostGroup')"><a-select allow-clear :aria-label="t('delivery.hostGroup')" v-model:value="form.environment" :options="environments.filter(item=>item.is_active).map(item=>({value:item.id,label:item.name}))" @change="()=>{form.host='';form.cluster=''}"/></a-form-item>
<a-form-item v-if="form.kind==='kubernetes'" :label="t('delivery.cluster')" required><KubernetesClusterSelect :aria-label="t('delivery.cluster')" v-model:value="form.cluster" :clusters="clusters" :options="clusterOptions"/></a-form-item>
<a-form-item v-else :label="t('delivery.host')" required><a-select :aria-label="t('delivery.host')" v-model:value="form.host" :options="hostOptions">
 <template #option="{value,label,reason}"><span class="edo-meta">{{label}}<HostRuntimeDot v-if="hostByID.has(value)" :host="hostByID.get(value)!" /><span v-if="reason" class="edo-tag" data-tone="warning">{{ reason }}</span></span></template>
</a-select></a-form-item>
<template v-if="form.kind==='kubernetes'">
<a-form-item :label="t('delivery.namespace')" required :validate-status="namespaceDenied||namespaceError?'error':undefined" :help="namespaceDenied?t('delivery.namespaceDenied'):namespaceError||undefined">
<a-select v-if="namespaceOptions" show-search :aria-label="t('delivery.namespace')" v-model:value="form.namespace" :options="namespaceOptions"/>
<a-input v-else :aria-label="t('delivery.namespace')" v-model:value="form.namespace"/></a-form-item><a-form-item :label="t('delivery.workload')" required :validate-status="workloadError?'error':undefined" :help="workloadError||undefined"><a-input :aria-label="t('delivery.workload')" v-model:value="form.workload"/></a-form-item><a-form-item v-if="!templateDeployment||initialContainer" class="wide" :label="t('delivery.container')" required><a-input :aria-label="t('delivery.container')" v-model:value="form.container"/></a-form-item>
</template>
<a-form-item v-if="form.kind==='script'&&!existingCompose" class="wide" :label="t('delivery.directory')"><a-input :aria-label="t('delivery.directory')" v-model:value="form.directory" placeholder="目标主机上的绝对路径"/></a-form-item>
</div>
<p v-if="form.kind==='kubernetes'" class="hint">{{ t(templateDeployment?'delivery.templateTarget':'delivery.targetHint') }}</p>
<a-alert v-if="form.kind==='script'" type="info" :message="t('delivery.scriptHint')" class="hint"/>

</a-form></a-spin>
  <template #footer><div class="edo-drawer-actions"><a-button :disabled="saving" @click="emit('update:open',false)">取消</a-button><a-button type="primary" :disabled="!ready||(registryRequired&&(registryLoading||!!registryIssue))" :loading="saving" @click="create">{{ t('delivery.create') }}</a-button></div></template>
</a-drawer>
</template>
<style scoped>.grid{display:grid;grid-template-columns:repeat(2,minmax(0,1fr));gap:0 16px}.grid>*{min-width:0}.wide{grid-column:1/-1}.hint{margin-bottom:20px}@media(max-width:600px){.grid{grid-template-columns:minmax(0,1fr)}}</style>
