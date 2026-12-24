<script setup lang="ts">
import ResourceCreateButton from '@/components/ResourceCreateButton.vue'
import type { CreatedResource } from '@/types/resourceCreation'
import {computed,nextTick,onBeforeUnmount,ref,toRaw,useId,watch} from 'vue'
import {PlusCircle,MinusCircle} from 'lucide-vue-next'
import client from '@/api/client'
import { useApplicationOperationResources, mergeApplicationResourceOptions } from '@/composables/useApplicationOperationResources'
import {apiErrorMessage} from '@/api/resources'
import {useAuthStore} from '@/stores/auth'
import {deploymentInfrastructureOptions,deploymentNamespaceOptions,namespaceOutsideGrant} from '@/api/projectInfrastructureAuthorization'
import {environmentIDsOf,type InfrastructureHost,type InfrastructureHostOption,type InfrastructureEnvironment,type InfrastructureCluster} from '@/api/infrastructure'
import DeploymentConfigurationFields from '@/components/DeploymentConfigurationFields.vue'
import DeploymentExecutionFields from '@/components/DeploymentExecutionFields.vue'
import KubernetesDeploymentTemplateFields from '@/components/KubernetesDeploymentTemplateFields.vue'
import {kubernetesResourceName,kubernetesDeploymentTargetNameError,kubernetesContainerDefault,workflowBuildImageNames,workflowBuildArtifactNames} from '@/utils/kubernetesDeployment'
import DeploymentHostSelection from '@/components/DeploymentHostSelection.vue'
import {deploymentDockerRuntime, deploymentHostUnavailableReason} from '@/utils/deploymentHostAvailability'
import DockerDeploymentFields from '@/components/DockerDeploymentFields.vue'
import {dockerConfigPayload, dockerDeploymentDraft, validateDockerConfig, type DockerContainerConfig, type DockerDeploymentDraft} from '@/utils/dockerDeployment'
import {deploymentExecution} from '@/utils/deploymentExecution'
import DeploymentScriptEditor from '@/components/DeploymentScriptEditor.vue'
import YamlCodeEditor from '@/components/YamlCodeEditor.vue'
import KubernetesClusterSelect from '@/components/KubernetesClusterSelect.vue'
import {deploymentParametersError} from '@/utils/deploymentCommandPreview'
import {readKubeYaml} from '@/utils/kubernetesYaml'
import type {WorkflowNode,WorkflowNodeConfig,WorkflowDeploymentPlan,DeploymentExecutionConfig,PipelineBuildPlan} from '@/types/pipeline'
const props=defineProps<{node:WorkflowNode;disabled:boolean;applicationID?:string;applicationName?:string;branch?:string;buildNodes:WorkflowNode[];buildPlans?:PipelineBuildPlan[];buildTaskLabels?:Record<string,string>;basicInfoTarget?:HTMLElement}>()
const emit=defineEmits<{change:[patch:Partial<WorkflowNodeConfig>];invalid:[error:string];'validation-change':[nodeID:string,issues:string[]]}>()
const auth=useAuthStore(),projectEnvironments=ref<InfrastructureEnvironment[]>([]),projectConfigs=ref<Array<{id:string;name:string}>>([]),projectClusters=ref<InfrastructureCluster[]>([]),error=ref(''),services=ref<string[]>([]),serviceError=ref(''),serviceLoading=ref(false),repoPreviewCommit=ref('')
const projectHosts=ref<InfrastructureHost[]>([])
type DockerEndpoint = {id:string;host_id?:string;is_active:boolean}
const projectDocker=ref<DockerEndpoint[]>([])
const operationResources=useApplicationOperationResources()
const allHosts=computed(()=>mergeApplicationResourceOptions<InfrastructureHostOption>(projectHosts.value,operationResources?.rows('hosts',props.applicationID),operationResources?.restricts(props.applicationID)))
const environments=computed(()=>mergeApplicationResourceOptions<Omit<InfrastructureEnvironment,'hosts'>&{hosts:InfrastructureHostOption[]}>(projectEnvironments.value,operationResources?.rows('environments',props.applicationID),operationResources?.restricts(props.applicationID)))
const clusters=computed(()=>mergeApplicationResourceOptions<Pick<InfrastructureCluster,'id'|'name'|'default_namespace'|'is_active'|'k3d'|'all_namespaces'|'namespaces'>>(projectClusters.value,operationResources?.rows('clusters',props.applicationID),operationResources?.restricts(props.applicationID)))
const configs=computed(()=>mergeApplicationResourceOptions(projectConfigs.value,operationResources?.rows('delivery_variables',props.applicationID).filter(item=>item.is_active&&item.kind==='config_yaml'&&!item.is_secret&&(!item.application_id||item.application_id===props.applicationID)),operationResources?.restricts(props.applicationID)))
const registryHost=ref<HTMLElement>(),projectGroupsReady=ref(false)
const groupsReady=computed(()=>operationResources?.restricts(props.applicationID)?Boolean(operationResources.snapshot.value)&&!operationResources.loading.value:projectGroupsReady.value)
const hostValidationError=ref(''),kubernetesFieldError=ref('')
const executionFieldIssues=ref<string[]>([])
const serviceValidationError=ref('')
const plan=computed(()=>props.node.config.inline_deployment_plan)
const dockerByID=computed(()=>new Map(mergeApplicationResourceOptions<DockerEndpoint>(projectDocker.value,operationResources?.rows('docker_endpoints',props.applicationID),operationResources?.restricts(props.applicationID)).map(endpoint=>[endpoint.id,endpoint])))
const availableHosts=computed(()=>allHosts.value.filter(host=>{
 if(plan.value?.kind==='docker')return Boolean(deploymentDockerRuntime(host,dockerByID.value))
 return host.is_active&&host.capabilities.some(cap=>cap.kind===(host.mode==='local'?'local_exec':'ssh')&&cap.status==='ready')&&(plan.value?.kind!=='compose_stack'||host.capabilities.some(cap=>cap.kind==='docker'&&cap.status==='ready'&&cap.runtime_id))
}))
const hostOptions=computed(()=>Object.fromEntries(environments.value.filter(group=>group.is_active).map(group=>[group.id,availableHosts.value.filter(host=>environmentIDsOf(host).includes(group.id))])))
const hostTreeOptions=computed(()=>Object.fromEntries(environments.value.filter(group=>group.is_active).map(group=>[group.id,allHosts.value.filter(host=>environmentIDsOf(host).includes(group.id))])))
const hostIssues=computed(()=>{const available=new Set(availableHosts.value.map(host=>host.id));return Object.fromEntries(allHosts.value.filter(host=>!available.has(host.id)).map(host=>[host.id,deploymentHostUnavailableReason(host,plan.value?.kind||'')]))})
const groupHosts=computed(()=>hostOptions.value[plan.value?.deployment_target?.environment_id||'']||[])
const execution=computed(()=>plan.value?.execution_config||(plan.value?.kind==='docker'?deploymentExecution(props.node.config,props.buildNodes):{}))
const targetNamesEditing = ref(false)
const targetNameID = useId()
const targetNames = [
 { key: 'namespace', label: '命名空间' },
 { key: 'workload_name', label: 'Deployment 名称' },
] as const
const selectedCluster=computed(()=>clusters.value.find(cluster=>cluster.is_active&&cluster.id===plan.value?.deployment_target?.runtime_id))
const namespaceOptions=computed(()=>deploymentNamespaceOptions(selectedCluster.value))
const targetNameFields = computed(() => targetNames.map(field => {
 const value = plan.value?.deployment_target?.[field.key] ?? ''
 const denied = field.key === 'namespace' && namespaceOutsideGrant(namespaceOptions.value, value)
 return { ...field, value, error: denied ? '请选择已获授权的命名空间' : kubernetesDeploymentTargetNameError(field.key, value, Boolean(execution.value.kubernetes)) }
}))
const parametersError=computed(()=>deploymentParametersError(execution.value))
const sourceKind=computed(()=>props.node.config.compose_source?.kind||'editor')
const runtimeServices=computed(()=>props.node.config.runtime_services||[])
const buildPlanFor=(node:WorkflowNode)=>node.config.inline_build||props.buildPlans?.find(plan=>plan.id===node.config.build_plan_id)
const fileBuildNodes=computed(()=>props.buildNodes.filter(node=>node.config.build_outputs?.length||buildPlanFor(node)?.kind==='script'&&Boolean(buildPlanFor(node)?.artifact_path)))
const imageBuildNodes=computed(()=>props.buildNodes.filter(node=>buildPlanFor(node)?.kind==='dockerfile'&&buildPlanFor(node)?.is_active!==false&&Boolean(buildPlanFor(node)?.image_registry_id)))
const selectedImageBuildID=computed(()=>{
 if(execution.value.artifact_node_id!==undefined)return execution.value.artifact_node_id||undefined
 const id=execution.value.artifact_build_plan_id;if(!id)return undefined
 const matches=imageBuildNodes.value.filter(node=>node.config.build_plan_id===id)
 return matches.length===1?matches[0].id:undefined
})
const selectedClusterK3d=computed(()=>Boolean(selectedCluster.value?.k3d))
// 上游镜像构建任务的产物名称：部署阶段只能从这里选择镜像。
const buildImages=computed(()=>workflowBuildImageNames(props.applicationName||'',props.buildNodes,props.buildPlans))
// 自定义构建的命名产物：Compose 来源与部署文件来源只能引用这些变量名。
const buildArtifacts=computed(()=>workflowBuildArtifactNames(props.buildNodes as Array<{id:string;name:string;config:{build_outputs?:Array<{name?:string}>}}>))
const buildArtifactOptions=computed(()=>{
 const options=buildArtifacts.value.map(item=>({value:'${'+item.name+'}',label:item.name,source:item.node_name||''}))
 const current=props.node.config.compose_source?.artifact_reference||(props.node.config.compose_source?.artifact_name?'${'+props.node.config.compose_source.artifact_name+'}':'')
 if(current&&!options.some(item=>item.value===current))options.push({value:current,label:current,source:'已保存'})
 return options
})
const registryImage=computed(()=>(execution.value.deployment_inputs?.find(input=>input.kind==='registry')?.image||'').trim())
// 容器名称不再单独填写：始终使用镜像产物名称，没有镜像时回退到上游构建产物或应用名。
const desiredContainerName=computed(()=>{
 if(plan.value?.kind!=='kubernetes')return ''
 const image=registryImage.value
 if(image)return kubernetesResourceName((image.split('/').at(-1)||'').split(/[:@]/)[0]||'')
 const build=imageBuildNodes.value.find(node=>node.id===selectedImageBuildID.value)||(imageBuildNodes.value.length===1?imageBuildNodes.value[0]:undefined)
 if(!execution.value.deployment_registry_id){
  const fallback=kubernetesContainerDefault(props.applicationName||'',build)
  if(fallback)return fallback
 }
 return props.applicationName?kubernetesResourceName(props.applicationName):''
})
const clusterOptions=computed(()=>{
 const options=clusters.value.filter(cluster=>cluster.is_active).map(cluster=>({value:cluster.id,label:cluster.name,disabled:false}))
 const selected=plan.value?.deployment_target?.runtime_id
 if(selected&&!options.some(option=>option.value===selected))options.push({value:selected,label:clusters.value.find(cluster=>cluster.id===selected)?.name||'原集群不可用，请重新选择',disabled:true})
 return options
})
let controller:AbortController|undefined,previewController:AbortController|undefined,timer:ReturnType<typeof setTimeout>|undefined
const identity=()=>JSON.stringify([auth.user?.id,auth.user?.project_id,auth.user?.permissions,localStorage.getItem('edo.project')])
const targetIdentity=()=>JSON.stringify([identity(),props.applicationID,props.node.id,plan.value?.kind,operationResources?.restricts(props.applicationID)])
watch([targetIdentity, () => props.node.config.deployment_plan_id, () => props.disabled], () => {
 targetNamesEditing.value = false
}, { flush: 'sync' })
watch(targetIdentity,async()=>{
 controller?.abort();previewController?.abort();controller=new AbortController()
 const current=targetIdentity(),signal=controller.signal,isKubernetes=plan.value?.kind==='kubernetes'
 projectEnvironments.value=[];projectHosts.value=[];projectDocker.value=[];projectConfigs.value=[];projectClusters.value=[];error.value='';projectGroupsReady.value=false
 if(operationResources?.restricts(props.applicationID))return
 const [infrastructure,configs]=await Promise.allSettled([
  isKubernetes&&!auth.canAny(['cluster.read'])?undefined:deploymentInfrastructureOptions(signal),
  plan.value?.kind==='compose_stack'&&auth.canAny(['delivery_variable.read'])?client.get<{variables:Array<{id:string;name:string;kind:string;is_active:boolean;is_secret?:boolean;project_id?:string;application_id?:string;environment_id?:string}>}>('/delivery-variables',{signal}):undefined,
 ])
 if(signal.aborted||current!==targetIdentity())return
 if(infrastructure.status==='rejected')error.value=apiErrorMessage(infrastructure.reason)
 else if(!infrastructure.value)error.value='需要集群查看权限才能选择 Kubernetes 部署目标'
 else{
  if(isKubernetes)projectClusters.value=infrastructure.value.clusters||[]
  else{
   projectEnvironments.value=infrastructure.value.environments||[]
   projectHosts.value=infrastructure.value.hosts||[]
   projectDocker.value=infrastructure.value.endpoints||[]
  }
  projectGroupsReady.value=true
 }
 if(configs.status==='rejected')error.value=[error.value,apiErrorMessage(configs.reason)].filter(Boolean).join('；')
 else if(configs.value)projectConfigs.value=configs.value.data.variables.filter(v=>v.is_active&&v.kind==='config_yaml'&&!v.is_secret&&(!v.project_id||v.project_id===auth.user?.project_id)&&(!v.application_id||!props.applicationID||v.application_id===props.applicationID))
},{immediate:true})
function change(patch:Partial<WorkflowNodeConfig>){if(!props.disabled)emit('change',patch)}
function update(patch:Partial<WorkflowDeploymentPlan>){if(plan.value)change({inline_deployment_plan:{...plan.value,...patch,name:props.node.config.deployment_source==='plan'?plan.value.name:props.node.name}})}
function updateExecution(patch:Partial<DeploymentExecutionConfig>){update({execution_config:{...execution.value,...patch}})}
function target(patch:Record<string,unknown>){if(plan.value?.deployment_target)update({deployment_target:{...plan.value.deployment_target,...patch}})}
function selectHosts(hostIDs:string[],groupID=plan.value?.deployment_target?.environment_id){
 const host=plan.value?.kind==='docker'?availableHosts.value.find(item=>item.id===hostIDs[0]):undefined
 target({environment_id:groupID,host_ids:hostIDs,host_id:host?.id,runtime_id:host?deploymentDockerRuntime(host,dockerByID.value):undefined})
}
function updateContainerName(name:string){
 if(plan.value?.kind!=='docker'||!plan.value.deployment_target)return
 update({service_name:name,deployment_target:{...plan.value.deployment_target,workload_name:name}})
}
// 草稿保留未填完的端口和同名变量，验证通过后再转换成任务配置。
const dockerDraft=ref<DockerDeploymentDraft>()
let emittedDockerConfig:DockerContainerConfig|undefined
watch([()=>plan.value?.kind,()=>plan.value?.docker_config],([kind,config])=>{
 if(kind!=='docker'){dockerDraft.value=undefined;return}
 if(emittedDockerConfig&&toRaw(config)===emittedDockerConfig)return
 dockerDraft.value=dockerDeploymentDraft(config as DockerContainerConfig|undefined)
},{immediate:true})
const draftError=computed(()=>{
 if(plan.value?.kind==='kubernetes')return kubernetesFieldError.value
 return plan.value?.kind==='docker'&&dockerDraft.value?validateDockerConfig(dockerDraft.value):''
})
// 仅未写回任务的草稿错误阻止离开，目标和执行参数的其他错误继续独立汇报。
watch(draftError,error=>{if(!props.disabled)emit('invalid',error)})
watch(dockerDraft,(draft,previous)=>{
 if(!draft||draft!==previous||props.disabled||draftError.value)return
 emittedDockerConfig=dockerConfigPayload(draft)
 update({docker_config:emittedDockerConfig})
},{deep:true})
function toggleTargetNames() {
 if (props.disabled || plan.value?.kind !== 'kubernetes') return
 if (targetNamesEditing.value && targetNameFields.value.some(field => field.error)) return
 targetNamesEditing.value = !targetNamesEditing.value
 if (targetNamesEditing.value) void nextTick(() => document.getElementById(`${targetNameID}-namespace`)?.focus())
}
function updateTargetName(field: typeof targetNames[number]['key'], value: string) {
 if (!targetNamesEditing.value || props.disabled || plan.value?.kind !== 'kubernetes') return
 target({ [field]: value })
}
watch(()=>JSON.stringify([props.node.id,props.applicationName,execution.value.artifact_node_id,execution.value.artifact_build_plan_id,execution.value.deployment_registry_id,execution.value.deployment_inputs,props.buildNodes,plan.value?.kind,plan.value?.deployment_target?.namespace,plan.value?.deployment_target?.workload_name,plan.value?.deployment_target?.container_name]),()=>{
 if(props.disabled||plan.value?.kind!=='kubernetes')return
 const current=plan.value.deployment_target;if(!current)return
 const patch:Record<string,unknown>={}
 if(props.applicationName){
  if(current.namespace===undefined)patch.namespace=kubernetesResourceName(props.applicationName)
  if(current.workload_name===undefined)patch.workload_name=kubernetesResourceName(props.applicationName)
 }
 const container=desiredContainerName.value
 if(container&&container!==(current.container_name||''))patch.container_name=container
 if(Object.keys(patch).length)target(patch)
},{immediate:true})
function composeConfigurationCreated(item:CreatedResource) {
 if(props.disabled||!auth.canAny(['workflow.update'])||sourceKind.value!=='configuration'||item.project_id!==auth.user?.project_id||
   !item.is_active||item.is_secret||item.kind!=='config_yaml'||item.application_id&&item.application_id!==props.applicationID)return
 projectConfigs.value=[item,...projectConfigs.value.filter(row=>row.id!==item.id)]
 change({compose_source:{kind:'configuration',configuration_id:item.id}})
}
function source(kind:string){services.value=[];serviceError.value='';change({compose_source:kind==='editor'?undefined:{kind:kind as 'repository',path:kind==='repository'?'':undefined}})}
const repositoryDetecting=ref(false),repositoryDetectionMessage=ref('')
let detectionController:AbortController|undefined,detectionRevision=0
const detectionScope=()=>JSON.stringify([identity(),props.applicationID,props.branch,props.node.id,sourceKind.value,plan.value?.kind,props.disabled,auth.canAny(['workflow.update'])])
function stopRepositoryDetection(){detectionRevision++;detectionController?.abort();repositoryDetecting.value=false;repositoryDetectionMessage.value=''}
function repositoryPath(value:string){stopRepositoryDetection();change({compose_source:{kind:'repository',path:value}})}
async function detectRepositoryPath(){
 stopRepositoryDetection()
 if(props.disabled||!auth.canAny(['workflow.update'])||plan.value?.kind!=='compose_stack'||sourceKind.value!=='repository'||!props.applicationID||props.node.config.compose_source?.path)return
 const revision=detectionRevision,scope=detectionScope(),appID=props.applicationID
 detectionController=new AbortController()
 const signal=detectionController.signal
 const current=()=>!signal.aborted&&revision===detectionRevision&&scope===detectionScope()&&!props.node.config.compose_source?.path
 repositoryDetecting.value=true
 try{
  const {data}=await client.post<{path:string;commit_sha:string}>(`/applications/${encodeURIComponent(appID)}/compose-file`,{ref:props.branch},{signal,timeout:35_000})
  if(!current())return
  if(data.path)change({compose_source:{kind:'repository',path:data.path}})
  else repositoryDetectionMessage.value='仓库根目录未找到 Compose 文件，请手动填写相对路径'
 }catch(e){if(current())repositoryDetectionMessage.value=apiErrorMessage(e)}
 finally{if(!signal.aborted&&revision===detectionRevision)repositoryDetecting.value=false}
}
watch(detectionScope,detectRepositoryPath,{immediate:true})
function yaml(value:string){update({compose_yaml:value})}
async function upload(file:File){if(file.size>128*1024){serviceError.value=serviceValidationError.value='compose.yaml 不能超过 128 KiB';return false}const scope=identity(),nodeID=props.node.id,value=await file.text();if(!props.disabled&&scope===identity()&&nodeID===props.node.id){source('editor');yaml(value)}return false}
async function preview(){
 previewController?.abort();previewController=new AbortController()
 const signal=previewController.signal,current=identity(),nodeID=props.node.id
 services.value=[];serviceError.value='';serviceValidationError.value='';repoPreviewCommit.value=''
 if(!plan.value||plan.value.kind!=='compose_stack')return
 const selected=props.node.config.compose_source
 let payload:Record<string,unknown>
 if(sourceKind.value==='editor'){
  const content=plan.value.compose_yaml||'',parsed=readKubeYaml(content)
  if(parsed.issues.length||!parsed.object?.services){serviceError.value=serviceValidationError.value='请填写有效的 compose.yaml，并检查编辑器诊断';return}
  payload={content}
 }else{
  if(!selected)return
  if(selected.kind==='upstream'){serviceError.value='本次上游产物生成后，部署前读取并解析服务；解析失败会阻断部署。';return}
  if(!props.applicationID){serviceError.value='关联应用后可读取并解析服务';return}
  if(selected.kind==='repository'&&!selected.path||selected.kind==='configuration'&&!selected.configuration_id)return
  payload={source:selected,environment_id:plan.value.deployment_target?.environment_id,ref:props.branch}
 }
 serviceLoading.value=true
 const path=props.applicationID?`/applications/${encodeURIComponent(props.applicationID)}/compose-services`:'/workflows/compose-services'
 try{
  const {data}=await client.post(path,payload,{signal,timeout:35_000})
  if(!signal.aborted&&current===identity()&&nodeID===props.node.id){services.value=data.services;repoPreviewCommit.value=data.commit_sha||''}
 }catch(e){if(!signal.aborted&&current===identity()&&nodeID===props.node.id)serviceError.value=serviceValidationError.value=apiErrorMessage(e)}
 finally{if(!signal.aborted&&nodeID===props.node.id)serviceLoading.value=false}
}

watch(()=>JSON.stringify([identity(),props.node.id,props.node.config.compose_source,plan.value?.compose_yaml,plan.value?.deployment_target?.environment_id,props.applicationID,props.branch]),()=>{clearTimeout(timer);previewController?.abort();services.value=[];serviceValidationError.value='';serviceLoading.value=false;timer=setTimeout(preview,500)},{immediate:true})
const validationIssues=computed(()=>[...new Set([
 error.value,
 ...executionFieldIssues.value,
 draftError.value,
 plan.value?.kind!=='kubernetes'?hostValidationError.value:'',
 parametersError.value,
 plan.value?.kind==='compose_stack'?serviceValidationError.value:'',
 plan.value?.kind==='compose_stack'&&sourceKind.value==='repository'&&!props.node.config.compose_source?.path?repositoryDetectionMessage.value:'',
 plan.value?.kind==='kubernetes'&&groupsReady.value&&!error.value&&plan.value?.deployment_target?.runtime_id&&!selectedCluster.value?'原集群不可用，请重新选择':'',
 ...(plan.value?.kind==='kubernetes'?targetNameFields.value.map(field=>field.error):[]),
].filter(Boolean))])
watch(()=>[props.node.id,validationIssues.value] as const,([nodeID,issues])=>emit('validation-change',nodeID,issues),{immediate:true})
onBeforeUnmount(()=>{stopRepositoryDetection();controller?.abort();previewController?.abort();clearTimeout(timer)})
function binding(index:number,patch:Partial<{name:string;restart_script:string;recreate_script:string}>){change({runtime_services:runtimeServices.value.map((v,i)=>i===index?{...v,...patch}:v)})}
</script>
<template>
 <section v-if="plan" class="pipeline-deploy-fields">
  <a-alert v-if="error" type="warning" show-icon :message="error"/>
  <DeploymentHostSelection v-if="plan.kind!=='kubernetes'" :groupID="plan.deployment_target?.environment_id" :groups="environments.filter(group=>group.is_active)" :model-value="plan.deployment_target?.host_ids" :legacyHostID="plan.deployment_target?.host_id" :hosts="groupHosts" :all-hosts="allHosts" :host-options="hostTreeOptions" :host-issues="hostIssues" :ready="groupsReady" :disabled="disabled" @validation-change="hostValidationError=$event" @change="selectHosts($event.hostIDs,$event.groupID)" @update:model-value="selectHosts($event)"/>
  <div v-if="plan.kind!=='kubernetes'" ref="registryHost"/>
  <template v-if="plan.kind==='docker'">
   <a-form-item label="容器名称（可选）">
    <a-input :value="plan.deployment_target?.workload_name ?? plan.service_name" :disabled="disabled" placeholder="留空自动生成，例如 order_api-a1b2c3d4" @update:value="updateContainerName(String($event ?? ''))"/>
   </a-form-item>
   <DockerDeploymentFields v-if="dockerDraft" :form="dockerDraft" :disabled="disabled"/>
  </template>
  <template v-else-if="plan.kind==='compose_stack'">
   <a-form-item label="compose.yaml 来源" required><a-radio-group :value="sourceKind" :disabled="disabled" :options="[{value:'repository',label:'仓库文件'},{value:'editor',label:'上传 / 编辑'},{value:'configuration',label:'配置文件'},{value:'upstream',label:'上游产物'}]" @update:value="source(String($event))"/></a-form-item>
   <a-form-item v-if="sourceKind==='repository'" required :help="repositoryDetecting?'正在检测仓库根目录…':repositoryDetectionMessage||undefined" :validate-status="repositoryDetectionMessage?'warning':undefined"><template #label><span>仓库内文件路径 <a-tooltip title="自动检测根目录中的 compose.yaml、compose.yml、docker-compose.yml 或 docker-compose.yaml；也可手动填写仓库相对路径。预览读取当前分支，实际部署读取本次运行固定 Commit。所有来源都要解析 services，读取或解析失败会阻断部署。" :trigger="['hover','focus','click']"><button type="button" class="field-help" aria-label="仓库 Compose 文件说明">?</button></a-tooltip></span></template><a-input :value="node.config.compose_source?.path" :disabled="disabled" placeholder="自动检测根目录，也可输入 deploy/compose.yaml" @update:value="repositoryPath(String($event))"/></a-form-item>
   <template v-else-if="sourceKind==='editor'"><a-form-item required><YamlCodeEditor :model-value="plan.compose_yaml||''" :readonly="disabled" label="compose.yaml" fullscreen collapsible default-collapsed @update:model-value="yaml($event)"><template #toolbar><a-upload :show-upload-list="false" accept=".yaml,.yml" :before-upload="upload" :disabled="disabled"><a-button :disabled="disabled">上传compose.yaml</a-button></a-upload></template></YamlCodeEditor></a-form-item></template>
   <a-form-item v-else-if="sourceKind==='configuration'" required><template #label><span>配置文件 <a-tooltip title="选择 YAML 配置，EDO 只返回解析后的服务名。部署时固定所用版本；敏感值请放在单独的 ENV 配置或密钥变量中。" :trigger="['hover','focus','click']"><button type="button" class="field-help" aria-label="Compose 配置来源说明">?</button></a-tooltip></span></template><div class="edo-resource-picker"><a-select :value="node.config.compose_source?.configuration_id||undefined" :disabled="disabled" :options="configs.map(v=>({value:v.id,label:v.name}))" placeholder="选择 YAML 配置，自动解析服务" @update:value="change({compose_source:{kind:'configuration',configuration_id:String($event)}})"/>
    <ResourceCreateButton resource="configuration" compose :disabled="disabled||!auth.canAny(['workflow.update'])" :application-id="applicationID" :application-name="applicationName" :context="node.id" @created="composeConfigurationCreated"/>
   </div></a-form-item>
   <template v-else><a-form-item label="上游构建产物" required><a-auto-complete :value="node.config.compose_source?.artifact_reference || (node.config.compose_source?.artifact_name?'${'+node.config.compose_source.artifact_name+'}':'')" :disabled="disabled" :options="buildArtifactOptions" placeholder="选择上游构建产物，例如 ${BUILD_ARTIFACT}" @update:value="change({compose_source:{kind:'upstream',artifact_reference:String($event),path:node.config.compose_source?.path||'compose.yaml'}})">
      <template #option="{ label, source }"><span class="edo-meta">{{ label }}<span v-if="source" class="edo-tag">{{ source }}</span></span></template>
    </a-auto-complete></a-form-item><a-form-item label="产物内文件路径" required><a-input :value="node.config.compose_source?.path" :disabled="disabled" placeholder="deploy/compose.yaml" @update:value="change({compose_source:{...node.config.compose_source!,path:String($event)}})"/></a-form-item></template>
   <a-alert v-if="serviceError" :type="sourceKind==='upstream'?'info':'warning'" show-icon :message="serviceError"/>
  </template>
  <template v-else-if="plan.kind==='kubernetes'">
   <Teleport :to="basicInfoTarget || 'body'" :disabled="!basicInfoTarget">
    <div class="kubernetes-deployment-basics">
     <DeploymentConfigurationFields
      report-validation hide-script
      :config="execution" :deployment-plan="plan"
      :applicationID="applicationID" :applicationName="applicationName"
      :build-images="buildImages" :disabled="disabled" edit-permission="workflow.update"
      @validation-change="executionFieldIssues=$event"
      @change="updateExecution($event)"
     />
     <a-form-item label="集群" required>
      <KubernetesClusterSelect
       :value="plan.deployment_target?.runtime_id" :disabled="disabled||!auth.canAny(['cluster.read'])"
       :clusters="clusters" :options="clusterOptions" :read-connection-status="!operationResources?.restricts(applicationID)"
       @update:value="target({runtime_id:$event,environment_id:'',host_ids:undefined,host_id:undefined})"
      />
     </a-form-item>
     <div class="kubernetes-target-names">
      <a-form-item v-for="field in targetNameFields" :key="field.key" :label="field.label" required :html-for="`${targetNameID}-${field.key}`" :validate-status="field.error ? 'error' : undefined">
       <a-select v-if="field.key==='namespace' && namespaceOptions" show-search
        :id="`${targetNameID}-${field.key}`" :options="namespaceOptions"
        :value="field.value" :disabled="disabled || !targetNamesEditing"
        :aria-invalid="Boolean(field.error)" :aria-describedby="field.error ? `${targetNameID}-${field.key}-error` : undefined"
        @update:value="updateTargetName(field.key, String($event ?? ''))"
       />
       <a-input v-else
        :id="`${targetNameID}-${field.key}`"
        :value="field.value" :disabled="disabled || !targetNamesEditing"
        :aria-invalid="Boolean(field.error)" :aria-describedby="field.error ? `${targetNameID}-${field.key}-error` : undefined"
        autocomplete="off" :spellcheck="false"
        @update:value="updateTargetName(field.key, String($event ?? ''))"
       />
       <template v-if="field.error" #help><span :id="`${targetNameID}-${field.key}-error`">{{ field.error }}</span></template>
      </a-form-item>
      <a-button class="kubernetes-target-edit" html-type="button" :disabled="disabled || (targetNamesEditing && targetNameFields.some(field => field.error))" @click="toggleTargetNames">
       {{ targetNamesEditing ? '完成' : '修改' }}
      </a-button>
     </div>
    </div>
   </Teleport>
   <KubernetesDeploymentTemplateFields
    :model-value="execution.kubernetes" :disabled="disabled" :k3d="selectedClusterK3d"
    @invalid="kubernetesFieldError=$event"
    @update:model-value="updateExecution({kubernetes:$event})"
   />
  </template>
  <template v-else>
   <a-form-item required><DeploymentScriptEditor :model-value="plan.script||''" kind="script" :disabled="disabled" edit-permission="workflow.update" @update:model-value="update({script:$event})"/></a-form-item>
   <a-form-item label="工作目录"><a-input :value="plan.deployment_target?.working_directory" :disabled="disabled" placeholder="例如 /srv/my_app" @update:value="target({working_directory:String($event)})"/></a-form-item>
   <section class="runtime-bindings"><header><span>关联 Docker 服务 <a-tooltip title="可选。只有手动填写的容器名才会出现在该应用中，不自动发现同主机其他容器。重启和重建只执行本次成功部署保存的命令；命令修改需下一次部署成功后生效。配置正文会读取最新内容；更新容器环境时请使用你填写的重建命令。" :trigger="['hover','focus','click']"><button type="button" class="field-help" aria-label="关联 Docker 服务说明">?</button></a-tooltip></span><a-button type="link" :disabled="disabled||runtimeServices.length>=32" @click="change({runtime_services:[...runtimeServices,{name:'',restart_script:'',recreate_script:''}]})"><PlusCircle :size="15"/>添加</a-button></header>
    <a-collapse v-for="(service,index) in runtimeServices" :key="index" :default-active-key="['runtime']"><a-collapse-panel key="runtime" :header="service.name||'Docker 服务'"><template #extra><a-button type="text" :disabled="disabled" aria-label="取消服务关联" @click.stop="change({runtime_services:runtimeServices.filter((_,i)=>i!==index)})"><MinusCircle :size="16"/></a-button></template><a-form-item label="Docker 服务名（容器名）" required><a-input :value="service.name" :disabled="disabled" placeholder="例如 my_app_api" @update:value="binding(index,{name:String($event)})"/></a-form-item><a-form-item required><DeploymentScriptEditor :model-value="service.restart_script" label="重启命令" :example-text="'docker restart my_app_api'" kind="script" :disabled="disabled" edit-permission="workflow.update" @update:model-value="binding(index,{restart_script:$event})"/></a-form-item><a-form-item required><DeploymentScriptEditor :model-value="service.recreate_script" label="重建命令" :example-text="'docker compose up -d --force-recreate api'" kind="script" :disabled="disabled" edit-permission="workflow.update" @update:model-value="binding(index,{recreate_script:$event})"/></a-form-item></a-collapse-panel></a-collapse>
   </section>
  </template>
  <DeploymentExecutionFields report-validation @validation-change="executionFieldIssues=$event" v-if="plan.kind!=='kubernetes'" :model-value="execution" :plan="plan" :disabled="disabled" edit-permission="workflow.update" :applicationID="applicationID" :applicationName="applicationName" :build-nodes="buildNodes" hide-script hide-compose-settings :registry-target="registryHost" :timeout-min="60" @update:timeout-seconds="update({timeout_seconds:$event})" @update:model-value="update({execution_config:$event})">
   <template #before-advanced>
  <a-form-item v-if="plan.kind==='compose_stack'" :html-for="`deployment-parameters-${node.id}`" :validate-status="parametersError?'error':undefined">
   <template #label><span>自定义参数 <a-tooltip title="可重复填写 --env-file 相对路径，引用代码仓库或执行主机工作目录中的文件；引用生成配置可用 ${EDO_APP_CONFIG_PATH}/相对路径，所选配置也支持同名简写。参数随成功部署保存，重启或重建沿用。" :trigger="['hover','focus','click']"><button type="button" class="field-help" aria-label="Docker Compose 自定义参数说明">?</button></a-tooltip></span></template>
   <a-input :id="`deployment-parameters-${node.id}`" :value="execution.deployment_parameters" :disabled="disabled" :aria-invalid="Boolean(parametersError)" :aria-describedby="parametersError?`deployment-parameters-error-${node.id}`:undefined" placeholder="例如 --env-file .prod.env" @update:value="updateExecution({deployment_parameters:String($event)})"/>
   <template v-if="parametersError" #help><span :id="`deployment-parameters-error-${node.id}`">{{ parametersError }}</span></template>
  </a-form-item>
   </template>
  </DeploymentExecutionFields>
  <a-collapse v-if="plan.kind==='kubernetes'" class="deployment-advanced-options"><a-collapse-panel key="advanced" header="高级选项"><a-form-item label="超时（秒）"><a-input-number :value="plan.timeout_seconds" :disabled="disabled" :min="60" :max="3600" @update:value="update({timeout_seconds:Number($event)})"/></a-form-item></a-collapse-panel></a-collapse>
 </section>
</template>
<style scoped>
.compose-field-header{display:flex;align-items:center;flex-wrap:wrap;gap:12px;margin-bottom:8px}.pipeline-deploy-fields,.runtime-bindings{display:grid;gap:12px;min-width:0}.pipeline-deploy-fields :deep(.ant-form-item){margin-bottom:0}.pipeline-deploy-fields :deep(.ant-form-item-label){padding-bottom:4px}.runtime-bindings>header{display:flex;align-items:center;justify-content:space-between}.field-help{width:20px;height:20px;padding:0;border:1px solid var(--edo-border);border-radius:50%;background:transparent;color:var(--edo-muted);cursor:help}.field-help:focus-visible{outline:2px solid var(--edo-primary);outline-offset:2px}
.kubernetes-deployment-basics{display:grid;gap:12px;min-width:0}
.kubernetes-deployment-basics :deep(.ant-form-item){margin-bottom:0}
.kubernetes-deployment-basics :deep(.ant-form-item-label){padding-bottom:4px}
.kubernetes-deployment-basics :deep(.kubernetes-image-fields){margin-bottom:0}
.kubernetes-target-names{display:grid;grid-template-columns:repeat(2,minmax(0,1fr)) auto;align-items:start;gap:8px 12px;min-width:0}
.kubernetes-target-edit{margin-top:26px}
@media(max-width:360px){.kubernetes-target-names{grid-template-columns:repeat(2,minmax(0,1fr))}.kubernetes-target-edit{grid-column:2;justify-self:end;margin-top:0}}
</style>
