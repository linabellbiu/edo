<script setup lang="ts">
import ResourceCreateButton from '@/components/ResourceCreateButton.vue'
import type { CreatedResource } from '@/types/resourceCreation'
import { computed, nextTick, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { MinusCircle, PlusCircle } from 'lucide-vue-next'
import client from '@/api/client'
import { useApplicationOperationResources, mergeApplicationResourceOptions } from '@/composables/useApplicationOperationResources'
import { apiErrorMessage } from '@/api/resources'
import { useAuthStore } from '@/stores/auth'
import type { DeploymentInput, WorkflowNode, WorkflowNodeConfig } from '@/types/pipeline'
import type { DeploymentCommandPlan } from '@/utils/deploymentCommandPreview'
import { validConfigurationPath } from '@/utils/deploymentCommandPreview'
import { workflowBuildArtifactNames } from '@/utils/kubernetesDeployment'
import DeploymentFieldHelp from '@/components/DeploymentFieldHelp.vue'
import DeploymentScriptEditor from '@/components/DeploymentScriptEditor.vue'
const props = defineProps<{ reportValidation?:boolean; config: WorkflowNodeConfig; deploymentPlan?: Pick<DeploymentCommandPlan,'kind'>; buildNodes?: WorkflowNode[]; applicationID?: string; applicationName?: string; environmentID?: string; disabled: boolean; editPermission?: string; hideScript?: boolean; registryOnly?:boolean; registryTarget?:HTMLElement; buildPlans?: Array<{id:string;name:string;kind:string;artifact_path?:string;image_registry_id?:string}>; buildImages?: Array<{node_id:string;node_name:string;image_name:string}> }>()
const emit = defineEmits<{ change: [config: Partial<WorkflowNodeConfig>]; 'validation-change':[issues:string[]] }>()
const auth = useAuthStore()
type Configuration = { id: string; name: string; kind: string; version: number; is_active: boolean; project_id: string; application_id?: string; environment_id?: string }
type Registry = { id: string; name: string; namespace: string; project_id: string; is_active: boolean }
const projectConfigurations = ref<Configuration[]>([]), projectRegistries = ref<Registry[]>([]), projectLoading = ref(false), error = ref(''), loadedIdentity = ref('')
const operationResources = useApplicationOperationResources()
const loading = computed(() => operationResources?.restricts(props.applicationID) ? operationResources.loading.value : projectLoading.value)
const configurations = computed(() => mergeApplicationResourceOptions<Configuration>(projectConfigurations.value, operationResources?.rows('delivery_variables', props.applicationID).filter(item => item.kind.startsWith('config_') && item.is_active && (!item.application_id || item.application_id === props.applicationID) && (!item.environment_id || !props.environmentID || item.environment_id === props.environmentID)), operationResources?.restricts(props.applicationID)))
const registries = computed(() => mergeApplicationResourceOptions<Registry>(projectRegistries.value, operationResources?.rows('image_registries', props.applicationID).filter(item => item.is_active), operationResources?.restricts(props.applicationID)))
const optionsByRow = ref<Record<number, { images: string[]; tags: string[]; error: string; loading: boolean }>>({})
let revision = 0, controller: AbortController | undefined
const optionRequests = new Map<number, AbortController>()
function identity() { return JSON.stringify([auth.user?.id, auth.user?.project_id, auth.user?.permissions, auth.user?.is_superuser, auth.authorizationState, props.applicationID, props.environmentID, props.deploymentPlan?.kind, operationResources?.restricts(props.applicationID), localStorage.getItem('edo.project')]) }
const kubernetesImage = computed(() => props.deploymentPlan?.kind === 'kubernetes')
const kubernetesRegistryOnly = computed(() => kubernetesImage.value&&props.registryOnly)
const canRead = computed(() => !kubernetesImage.value && auth.authorizationState === 'ready' && auth.canAny(['delivery_variable.read']))
const canReadRegistry = computed(() => auth.canAny(['image_registry.read']) && auth.canAny(['image_registry.execute']))
const canEdit = computed(() => !props.disabled && auth.canAny([props.editPermission || 'workflow.update']) && !!auth.user?.project_id && auth.user.project_id === localStorage.getItem('edo.project'))
async function load() {
 const request = ++revision, scope = identity(), project = auth.user?.project_id
 controller?.abort(); controller = new AbortController(); const signal = controller.signal
 optionRequests.forEach(request => request.abort()); optionRequests.clear(); optionsByRow.value = {}
 projectConfigurations.value = []; projectRegistries.value = []; error.value = ''; loadedIdentity.value = ''; projectLoading.value = false
 if (!project || localStorage.getItem('edo.project') !== project) return
 if (operationResources?.restricts(props.applicationID)) { loadedIdentity.value = scope; return }
 projectLoading.value = true
 const options = { headers: { 'X-EDO-Project-ID': project }, signal }
 const results = await Promise.allSettled([canRead.value ? client.get('/delivery-variables', options) : Promise.resolve({ data: { variables: [] } }), canReadRegistry.value ? client.get('/image-registries', options) : Promise.resolve({ data: { image_registries: [] } })])
 if (signal.aborted || request !== revision || scope !== identity()) return
 const [configs, images] = results
 if (configs.status === 'fulfilled') projectConfigurations.value = configs.value.data.variables.filter((item: Configuration) => item.project_id === project && item.kind.startsWith('config_') && item.is_active && (!item.application_id || !props.applicationID || item.application_id === props.applicationID) && (!item.environment_id || !props.environmentID || item.environment_id === props.environmentID))
 if (images.status === 'fulfilled') projectRegistries.value = images.value.data.image_registries.filter((item: Registry) => item.project_id === project && item.is_active)
 error.value = results.filter(item => item.status === 'rejected').map(item => apiErrorMessage((item as PromiseRejectedResult).reason)).join('；')
 loadedIdentity.value = scope; projectLoading.value = false
}
watch(identity, load, { immediate: true })
function projectChanged() { void load() }
onMounted(() => { window.addEventListener('storage', projectChanged); window.addEventListener('edo:projects-changed', projectChanged) })
onBeforeUnmount(() => { revision++; controller?.abort(); optionRequests.forEach(request => request.abort()); window.removeEventListener('storage', projectChanged); window.removeEventListener('edo:projects-changed', projectChanged) })
const selected = computed<DeploymentInput[]>(() => props.config.deployment_input_version === 1 ? props.config.deployment_inputs || [] : (props.config.configuration_files || []).map(file => ({ kind: 'configuration', configuration_id: file.id, path: file.path })))
const configurationHelp = '修改配置正文后，下次重启或重建采用最新内容；需要更新容器环境时会确认重建。修改此处的引用和脚本，要等下一次部署成功后采用。'
function sourceTitle(input: DeploymentInput, index: number) {
 if (input.kind === 'registry') return input.image ? `${input.image}${input.tag ? ':' + input.tag : ''}` : '镜像仓库'
 return input.path || (input.kind === 'configuration' ? configurations.value.find(item => item.id === input.configuration_id)?.name : props.buildNodes?.find(item => item.id === input.artifact_node_id)?.name) || `文件来源 ${index + 1}`
}
function change(config: Partial<WorkflowNodeConfig>) {
 if (!canEdit.value || auth.user?.project_id !== localStorage.getItem('edo.project')) return
 const inputs = config.deployment_inputs || selected.value
 if(kubernetesImage.value&&inputs.some(input=>input.kind==='registry'))config={...config,artifact_node_id:undefined,artifact_build_plan_id:undefined,artifact_node_ids:undefined,compose_images:undefined}
 emit('change', { deployment_input_version: 1, deployment_inputs: inputs, configuration_files: inputs.filter(item => item.kind === 'configuration').map(item => ({ id: item.configuration_id || '', path: item.path || '' })), deployment_parameters: props.config.deployment_parameters, ...config })
}
function removeSource(index: number) { optionRequests.forEach(request=>request.abort()); optionRequests.clear(); optionsByRow.value={}; change({deployment_inputs:selected.value.filter((_,i)=>i!==index)}) }
function update(index: number, patch: Partial<DeploymentInput>) { if(selected.value[index]?.kind==='registry'&&!canReadRegistry.value)return;change({ deployment_inputs: selected.value.map((item, i) => i === index ? { ...item, ...patch } : item) }) }
function chooseKind(index: number, kind: DeploymentInput['kind']) { optionRequests.get(index)?.abort(); delete optionsByRow.value[index]; change({ deployment_inputs: selected.value.map((item, i) => i === index ? { kind, ...(kind === 'registry' ? { registry_id: '', image: '', tag: '' } : { path: '', ...(kind === 'configuration' ? { configuration_id: '' } : { artifact_node_id: '' }) }) } : item) }) }
function chooseConfiguration(index: number, id: string) { if (!canRead.value || loading.value || error.value || loadedIdentity.value !== identity()) return; const item = configurations.value.find(item => item.id === id); update(index, { configuration_id: id, ...(item ? { path: item.name } : {}) }) }
const managesRegistry = computed(() => ['docker','compose','compose_stack','kubernetes'].includes(props.deploymentPlan?.kind || ''))
const primaryRegistryIndex = computed(() => selected.value.findIndex(input => input.kind === 'registry'))
const savedRegistry = computed(()=>props.config.deployment_registry_id || (primaryRegistryIndex.value>=0 ? selected.value[primaryRegistryIndex.value]?.registry_id : '') || '')
// 上游构建产物名称优先，其次才是仓库里已有的镜像；已保存的旧值也要能继续显示。
const upstreamImageNames = computed(()=>(props.buildImages||[]).filter(item=>item.image_name))
const kubeImageOptions = computed(()=>{
 const options:Array<{value:string;label:string;source?:string}>=[]
 const seen=new Set<string>()
 for(const item of upstreamImageNames.value){if(seen.has(item.image_name))continue;seen.add(item.image_name);options.push({value:item.image_name,label:item.image_name,source:item.node_name})}
 for(const value of (optionsByRow.value[primaryRegistryIndex.value]?.images||[])){if(seen.has(value))continue;seen.add(value);options.push({value,label:value})}
 const current=(primaryRegistryInput.value?.image||'').trim()
 if(current&&!seen.has(current))options.push({value:current,label:current,source:'已保存'})
 return options
})
// 自定义构建的命名产物：部署任务只能引用这些变量名。
const upstreamArtifacts = computed(()=>workflowBuildArtifactNames((props.buildNodes||[]) as Array<{id:string;name:string;config:{build_outputs?:Array<{name?:string}>}}>))
const upstreamArtifactOptions = computed(()=>{
 const options=upstreamArtifacts.value.map(item=>({value:'${'+item.name+'}',label:item.name,source:item.node_name||''}))
 const current=(props.config.deployment_inputs||[]).map(input=>input.artifact_reference||(input.artifact_name?'${'+input.artifact_name+'}':'')).filter(Boolean)
 for(const value of current){if(value.includes('${')&&!options.some(item=>item.value===value))options.push({value,label:value,source:'已保存'})}
 return options
})
function upstreamNotFromBuild(value:string){return Boolean(value)&&upstreamArtifacts.value.length>0&&!upstreamArtifacts.value.some(item=>'${'+item.name+'}'===value||item.name===value)}
const kubeImageNotFromBuild = computed(()=>{
 const current=(primaryRegistryInput.value?.image||'').trim()
 if(!current||current.includes('${')||!upstreamImageNames.value.length)return false
 return !upstreamImageNames.value.some(item=>item.image_name===current)
})
const primaryRegistryInput = computed(() => primaryRegistryIndex.value>=0 ? selected.value[primaryRegistryIndex.value] : undefined)
const deploymentRegistry = computed(() => savedRegistry.value || undefined)
// 动态 Tag 可能要等本次构建结束才存在。仓库目录只提供候选，实际镜像由部署任务校验。
const deferredKubernetesTag = computed(() => {
 const input = primaryRegistryInput.value
 return kubernetesImage.value && !kubernetesRegistryOnly.value && canReadRegistry.value &&
  input?.registry_id === deploymentRegistry.value && registries.value.some(item => item.id === input?.registry_id) &&
  Boolean(input?.image?.trim()) && /\$\{[A-Za-z_][A-Za-z0-9_]*\}/.test(input?.tag || '')
})
const deploymentRegistryOptions = computed(() => {
 const options=registries.value.map(item=>({value:item.id,label:item.name}))
 if(deploymentRegistry.value&&!options.some(item=>item.value===deploymentRegistry.value))options.push({value:deploymentRegistry.value,label:'已保存的镜像仓库'})
 return options
})
function registryCreated(item: CreatedResource, index?: number) {
 if(!canEdit.value || !canReadRegistry.value || !item.is_active || item.project_id!==auth.user?.project_id || operationResources?.restricts(props.applicationID))return
 projectRegistries.value=[{...item,namespace:item.namespace||''}, ...projectRegistries.value.filter(row=>row.id!==item.id)]
 if(index===undefined)void setDeploymentRegistry(item.id)
 else if(selected.value[index]?.kind==='registry')void chooseRegistry(index,item.id)
}
function configurationCreated(item: CreatedResource, index: number) {
 if(!canEdit.value || !canRead.value || !item.is_active || item.project_id!==auth.user?.project_id || operationResources?.restricts(props.applicationID) ||
    !item.kind?.startsWith('config_') || item.version==null || selected.value[index]?.kind!=='configuration' ||
    (item.application_id && item.application_id!==props.applicationID) || (item.environment_id && props.environmentID && item.environment_id!==props.environmentID))return
 projectConfigurations.value=[{...item,kind:item.kind,version:item.version},...projectConfigurations.value.filter(row=>row.id!==item.id)]
 chooseConfiguration(index,item.id)
}
async function setDeploymentRegistry(id:string){
 if(!canEdit.value||!canReadRegistry.value||!registries.value.some(item=>item.id===id))return
 const index=primaryRegistryIndex.value
 if(kubernetesRegistryOnly.value){change({deployment_registry_id:id,...(index>=0&&selected.value[index]?.registry_id!==id?{deployment_inputs:selected.value.filter(input=>input.kind!=='registry')}:{} )});return}
 if(index>=0){
  const input=selected.value[index]!
  if(input.registry_id===id){change({deployment_registry_id:id});return}
  optionRequests.get(index)?.abort();delete optionsByRow.value[index]
  change({deployment_registry_id:id,deployment_inputs:selected.value.map((item,i)=>i===index?{...item,registry_id:id,image:'',tag:kubernetesImage.value?'${EDO_IMAGE_TAG}':''}:item)})
  await nextTick();await registryOptions(index,false);return
 }
 if(props.deploymentPlan?.kind==='docker'){
  const upstream=props.config.artifact_node_id||props.config.artifact_build_plan_id||(
   props.config.deployment_input_version!==1&&props.buildNodes?.some(node=>
    (node.config.inline_build||props.buildPlans?.find(plan=>plan.id===node.config.build_plan_id))?.kind==='dockerfile'))
  // 仅设置方案仓库或沿用上游构建时，保留原输入模式。切换成版本 1 会要求显式镜像。
  if(props.registryOnly||upstream){emit('change',{deployment_registry_id:id});return}
 }
 if(['compose','compose_stack'].includes(props.deploymentPlan?.kind||'')){change({deployment_registry_id:id});return}
 const indexToLoad=selected.value.length
 change({deployment_registry_id:id,deployment_inputs:[...selected.value,{kind:'registry',registry_id:id,image:'',tag:kubernetesImage.value?'${EDO_IMAGE_TAG}':''}]})
 await nextTick(); await registryOptions(indexToLoad,false)
}
async function addRegistryImage(){
 if(!deploymentRegistry.value||!canEdit.value||!canReadRegistry.value)return
 const index=selected.value.length
 change({deployment_registry_id:deploymentRegistry.value,deployment_inputs:[...selected.value,{kind:'registry',registry_id:deploymentRegistry.value,image:'',tag:''}]})
 await nextTick();await registryOptions(index,false)
}
function upstreamReference(input:DeploymentInput){return input.artifact_reference || (input.artifact_name?'${'+input.artifact_name+'}':'')}
function chooseUpstream(index:number,value:string){update(index,{artifact_reference:value,artifact_build_plan_id:undefined,artifact_node_id:undefined,artifact_name:undefined})}
function invalidUpstreamReference(value:string){return Boolean(value)&&(!/^\$\{[A-Za-z_][A-Za-z0-9_]{0,31}\}$/.test(value)||value.startsWith('${EDO_'))}
function configurationOptions(index: number) { return configurations.value.filter(item => !selected.value.some((reference, i) => i !== index && reference.configuration_id === item.id)).map(item => ({ value: item.id, label: item.name, format:item.kind.slice(7).toUpperCase(), version:item.version })) }
async function chooseRegistry(index: number, registry: string) { if(!canReadRegistry.value)return;optionRequests.get(index)?.abort(); delete optionsByRow.value[index]; if(managesRegistry.value&&index===primaryRegistryIndex.value)change({deployment_registry_id:registry,deployment_inputs:selected.value.map((item,i)=>i===index?{...item,registry_id:registry,image:'',tag:''}:item)});else update(index,{registry_id:registry,image:'',tag:''}); await nextTick(); await registryOptions(index,false) }
async function chooseImage(index: number, image: string) { if(!canReadRegistry.value)return;if(kubernetesImage.value&&index<0&&deploymentRegistry.value){change({deployment_registry_id:deploymentRegistry.value,deployment_inputs:[{kind:'registry',registry_id:deploymentRegistry.value,image,tag:'${EDO_IMAGE_TAG}'}]});return} optionRequests.get(index)?.abort(); if (optionsByRow.value[index]) optionsByRow.value[index]!.tags = []; update(index,{image,tag:kubernetesImage.value?(selected.value[index]?.tag||'${EDO_IMAGE_TAG}'):''}) }
async function registryOptions(index: number, tags: boolean) {
 if(!canReadRegistry.value||!canEdit.value)return
 if(kubernetesImage.value&&!kubernetesRegistryOnly.value&&index<0&&deploymentRegistry.value&&!tags){change({deployment_registry_id:deploymentRegistry.value,deployment_inputs:[{kind:'registry',registry_id:deploymentRegistry.value,image:'',tag:'${EDO_IMAGE_TAG}'}]});await nextTick();index=primaryRegistryIndex.value}
 const input = selected.value[index]; if (!input?.registry_id || !canReadRegistry.value || !canEdit.value || tags && !input.image) return
 optionRequests.get(index)?.abort(); const controller = new AbortController(); optionRequests.set(index, controller); const scope = identity(), source = JSON.stringify(input)
 optionsByRow.value[index] ||= { images: [], tags: [], error: '', loading: false }
 const state = optionsByRow.value[index]!
 state.loading = true; state.error = ''
 try {
  // 已取消独立项目关联的仓库仍可通过当前应用的准确引用读取镜像选项。
  const applicationRegistry = operationResources?.rows('image_registries', props.applicationID).some(item => item.id === input.registry_id)
  const endpoint = applicationRegistry && props.applicationID ? `/applications/${encodeURIComponent(props.applicationID)}/image-registries/${encodeURIComponent(input.registry_id)}/deployment-options` : `/image-registries/${encodeURIComponent(input.registry_id)}/deployment-options`
  const { data } = await client.get<{ options: string[] }>(endpoint, { params: tags ? { image: input.image } : {}, signal: controller.signal, headers: { 'X-EDO-Project-ID': auth.user!.project_id } })
  if (controller.signal.aborted || scope !== identity() || JSON.stringify(selected.value[index]) !== source) return
  if (tags) state.tags = data.options; else state.images = data.options
 } catch (cause) {
  if (!controller.signal.aborted && scope === identity() && JSON.stringify(selected.value[index]) === source) {
   state.error = tags ? apiErrorMessage(cause) : '此仓库无法列出镜像，请输入准确镜像名称后选择 Tag。'
  }
 }
 finally { if (optionRequests.get(index) === controller) state.loading = false }
}
const validationIssues=computed(()=>{
 const optionErrors = Object.entries(optionsByRow.value)
  .filter(([index]) => Number(index) !== primaryRegistryIndex.value || !deferredKubernetesTag.value)
  .map(([, row]) => row.error)
 const issues=[error.value,...optionErrors].filter(Boolean)
 if(!loading.value&&loadedIdentity.value===identity()){
  if(managesRegistry.value&&!kubernetesRegistryOnly.value&&!deploymentRegistry.value)issues.push('请选择部署镜像仓库')
  for(const [index,input] of selected.value.entries()){
   const label=`文件来源 ${index+1}`
   if(input.kind==='configuration'){
    if(!canRead.value)issues.push(`${label}：没有查看配置的权限`)
    else if(input.configuration_id&&!configurations.value.some(item=>item.id===input.configuration_id))issues.push(`${label}：原配置不可用，请检查适用范围或使用权限`)
   }
   if(input.kind==='upstream'&&invalidUpstreamReference(upstreamReference(input)))issues.push(`${label}：请使用变量引用，例如 \${BUILD_ARTIFACT}`)
   if(input.kind!=='registry'&&input.path&&!validConfigurationPath(input.path))issues.push(`${label}：只填写相对路径，不能使用绝对路径、~/、.. 或保留目录 .edo`)
  }
 }
 return [...new Set(issues)]
})
watch(()=>[props.reportValidation,validationIssues.value] as const,([report,issues])=>{if(report)emit('validation-change',issues)},{immediate:true})
</script>
<template>
 <section class="deployment-configuration" :aria-label="kubernetesImage?'部署镜像':'部署文件与脚本'">
  <Teleport :to="registryTarget || 'body'" :disabled="!registryTarget">
  <a-form-item v-if="managesRegistry" :required="!kubernetesRegistryOnly" :validate-status="!kubernetesRegistryOnly&&!deploymentRegistry&&!loading?'error':undefined" :help="!kubernetesRegistryOnly&&!savedRegistry&&!canEdit?'尚未保存镜像仓库，请修改部署方案并保存。':undefined">
   <template #label><span>镜像仓库<DeploymentFieldHelp text="选择并保存部署使用的镜像仓库；镜像名称从上游构建产物中选择，Tag 由本次运行的构建结果决定。" label="部署镜像仓库说明" /></span></template>
   <div class="registry-control edo-resource-picker"><a-select :value="deploymentRegistry" :loading="loading" :disabled="!canEdit||!canReadRegistry" :options="deploymentRegistryOptions" placeholder="选择镜像仓库" aria-label="部署镜像仓库" @update:value="setDeploymentRegistry(String($event))"/>
    <ResourceCreateButton resource="image-registries" :application-id="applicationID" :disabled="!canEdit||!canReadRegistry" :busy="loading" @created="registryCreated"/>
    <a-button v-if="!kubernetesImage&amp;&amp;primaryRegistryIndex&lt;0&amp;&amp;deploymentRegistry" type="link" size="small" :disabled="!canEdit||!canReadRegistry" @click="addRegistryImage">指定镜像与 Tag</a-button>
   </div>
  </a-form-item>
  <div v-if="kubernetesImage&&!kubernetesRegistryOnly" class="source-fields kubernetes-image-fields">
   <a-form-item label="镜像产物" required :validate-status="kubeImageNotFromBuild?'warning':undefined" :help="kubeImageNotFromBuild?`请从上游构建产物中选择：${upstreamImageNames.map(item=>item.image_name).join('、')}`:undefined"><a-auto-complete aria-label="部署镜像" :value="primaryRegistryInput?.image" :disabled="!canEdit||!canReadRegistry||!deploymentRegistry" :options="kubeImageOptions" placeholder="选择上游构建产物" @focus="registryOptions(primaryRegistryIndex,false)" @update:value="chooseImage(primaryRegistryIndex,String($event))">
      <template #option="{ label, source }"><span class="edo-meta">{{ label }}<span v-if="source" class="edo-tag">{{ source }}</span></span></template>
    </a-auto-complete></a-form-item>
   <a-form-item label="镜像 Tag" required><a-auto-complete aria-label="部署镜像 Tag" :value="primaryRegistryInput?.tag" :disabled="!canEdit||!canReadRegistry||!primaryRegistryInput?.image" :options="(optionsByRow[primaryRegistryIndex]?.tags||[]).map(value=>({value}))" placeholder="例如 v1.0.0 或 ${EDO_IMAGE_TAG}" @focus="registryOptions(primaryRegistryIndex,true)" @update:value="update(primaryRegistryIndex,{tag:String($event)})"/></a-form-item>
  </div>
  <p v-if="kubernetesImage&&(error||optionsByRow[primaryRegistryIndex]?.error)" :class="{'registry-error':error||!deferredKubernetesTag}" role="status">{{error||(deferredKubernetesTag?'无法读取仓库候选，部署时将校验镜像和 Tag。':optionsByRow[primaryRegistryIndex]?.error)}}</p>
  </Teleport>
  <section v-if="!kubernetesImage" class="deployment-inputs" aria-label="部署前下载上游产出文件或制品到主机">
   <header class="configuration-heading"><span class="configuration-title">部署前下载上游产出文件或制品到主机</span><a-tooltip :trigger="['hover','focus','click']"><template #title><div class="configuration-tooltip"><p><code>EDO_APP_CONFIG_PATH = ~/edo/{{ applicationName || '应用名称' }}/config</code></p><p>可用 <code>${EDO_APP_CONFIG_PATH}/相对路径</code> 引用生成文件。</p><p>{{ configurationHelp }}</p></div></template><button type="button" class="configuration-help" aria-label="配置目录与生效说明">?</button></a-tooltip><a-button type="link" class="source-add" :disabled="!canEdit||selected.length>=32" aria-label="添加文件来源" @click="change({deployment_inputs:[...selected,{kind:'configuration',configuration_id:'',path:''}]})"><PlusCircle :size="15" />添加</a-button></header>
   <div class="deployment-input-content">
   <a-alert v-if="error" :message="error" type="error" show-icon />
   <div v-if="!selected.length" class="source-empty">未添加文件来源</div>
   <a-collapse v-for="(input,index) in selected" :key="index" :default-active-key="['source']" class="input-source-card">
    <a-collapse-panel key="source" :header="sourceTitle(input,index)"><template #extra><a-button type="text" size="small" danger :disabled="!canEdit" :aria-label="`移除来源 ${index+1}`" @click.stop="removeSource(index)"><MinusCircle :size="17" /></a-button></template>
     <div class="input-source-row">
   <a-form-item label="文件来源"><a-radio-group :value="input.kind" :disabled="!canEdit" :options="[{value:'registry',label:'镜像仓库'},{value:'configuration',label:'配置文件'},{value:'upstream',label:'上游构建产出'}]" :aria-label="`文件来源 ${index+1}`" @update:value="chooseKind(index,$event as DeploymentInput['kind'])" /></a-form-item>
   <template v-if="input.kind==='registry'">
    <a-form-item v-if="!managesRegistry || index!==primaryRegistryIndex" label="镜像仓库"><div class="edo-resource-picker"><a-select :value="input.registry_id||undefined" :loading="loading" :disabled="!canEdit||!canReadRegistry" :options="registries.map(item=>({value:item.id,label:item.name}))" placeholder="选择镜像仓库" @update:value="chooseRegistry(index,String($event))" />
     <ResourceCreateButton resource="image-registries" :application-id="applicationID" :context="String(index)" :disabled="!canEdit||!canReadRegistry" :busy="loading" @created="registryCreated($event,index)"/>
    </div></a-form-item>
    <div class="source-fields"><a-form-item label="镜像"><a-auto-complete :value="input.image" :disabled="!canEdit||!input.registry_id" :options="(optionsByRow[index]?.images||[]).map(value=>({value}))" placeholder="选择或输入命名空间下的镜像" @update:value="chooseImage(index,String($event))" @blur="registryOptions(index,true)" /></a-form-item><a-form-item><template #label><span>实际 Tag<DeploymentFieldHelp :text="`本次运行固定 Digest，脚本用 \${EDO_INPUT_IMAGE_${index+1}} 引用该镜像。`" label="镜像来源说明" /></span></template><a-auto-complete :value="input.tag" :disabled="!canEdit||!input.image" :options="(optionsByRow[index]?.tags||[]).map(value=>({value}))" placeholder="选择或输入实际 Tag" @focus="registryOptions(index,true)" @update:value="update(index,{tag:String($event)})" /></a-form-item></div>
    <p v-if="optionsByRow[index]?.error" role="status">{{ optionsByRow[index]?.error }}</p>
   </template>
   <template v-else>
    <a-form-item v-if="input.kind==='configuration'" label="配置" :validate-status="input.configuration_id&&!configurations.some(item=>item.id===input.configuration_id)&&!loading?'error':undefined" :help="!canRead?'没有查看配置的权限':input.configuration_id&&!configurations.some(item=>item.id===input.configuration_id)&&!loading?'原配置不可用，请检查适用范围或使用权限':undefined"><div class="edo-resource-picker"><a-select :value="input.configuration_id||undefined" :loading="loading" :disabled="!canEdit||!canRead||loadedIdentity!==identity()" :options="configurationOptions(index)" placeholder="选择配置文件" :aria-label="`配置文件 ${index+1}`" @update:value="chooseConfiguration(index,String($event))">
      <template v-for="slot in ['option','optionLabel']" #[slot]="item">
        <span class="edo-meta"><span>{{ item?.label || input.configuration_id }}</span><span v-if="item?.format" class="edo-tag">{{ item.format }}</span><span v-if="item?.version != null" class="edo-tag">v{{ item.version }}</span></span>
      </template>
    </a-select>
    <ResourceCreateButton resource="configuration" :application-id="applicationID" :application-name="applicationName" :context="String(index)" :disabled="!canEdit||!canRead" :busy="loading||!!error||loadedIdentity!==identity()" @created="configurationCreated($event,index)"/>
    </div></a-form-item>
    <a-form-item v-else label="上游构建产物" required :validate-status="invalidUpstreamReference(upstreamReference(input))?'error':upstreamNotFromBuild(upstreamReference(input))?'warning':undefined" :help="invalidUpstreamReference(upstreamReference(input))?'请使用变量引用，例如 ${BUILD_ARTIFACT}':upstreamNotFromBuild(upstreamReference(input))?`请从前序构建的命名产物中选择：${upstreamArtifacts.map(item=>item.name).join('、')}`:undefined"><template #label><span>上游构建产物<DeploymentFieldHelp text="前序自定义构建里配置的暂存构建物名称；运行后按变量下载对应文件。" label="上游构建产物说明" /></span></template><a-auto-complete :value="upstreamReference(input)" :disabled="!canEdit" :options="upstreamArtifactOptions" placeholder="选择上游构建产物，例如 ${BUILD_ARTIFACT}" :aria-label="`上游构建产物 ${index+1}`" @update:value="chooseUpstream(index,String($event||''))">
      <template #option="{ label, source }"><span class="edo-meta">{{ label }}<span v-if="source" class="edo-tag">{{ source }}</span></span></template>
    </a-auto-complete></a-form-item>
    <a-form-item label="配置文件路径" :validate-status="input.path&&!validConfigurationPath(input.path)?'error':undefined" :help="input.path&&!validConfigurationPath(input.path)?'只填写相对路径，不能使用绝对路径、~/、.. 或保留目录 .edo':undefined"><a-input :value="input.path" :disabled="!canEdit" addon-before="${EDO_APP_CONFIG_PATH}/" placeholder="例如 settings/app.yaml 或 output.tar.gz" :aria-label="`配置文件路径 ${index+1}`" @update:value="update(index,{path:String($event||'')})" /></a-form-item>
   </template>
     </div>
    </a-collapse-panel>
   </a-collapse>
   </div>
  </section>
  <a-form-item v-if="!kubernetesImage&&!hideScript"><DeploymentScriptEditor :edit-permission="editPermission" :model-value="config.deployment_script||''" :kind="deploymentPlan?.kind" :disabled="!canEdit" @update:model-value="change({deployment_script:$event})"><template #label>部署脚本<DeploymentFieldHelp text="留空使用部署方案原有流程；填写或上传后执行此脚本。支持 ${EDO_IMAGE_TAG}、${EDO_IMAGE} 和 EDO 内置变量；自定义变量同样使用 ${变量名} 引用。" label="部署脚本使用说明" /></template></DeploymentScriptEditor></a-form-item>
 </section>
</template>
<style scoped>
.registry-error{margin:0;color:var(--edo-danger);font-size:12px}.kubernetes-image-fields{margin-bottom:12px}.deployment-configuration{display:grid;gap:12px;min-width:0}.registry-control>.ant-btn{flex-shrink:0}.deployment-inputs{min-width:0;border:1px solid var(--edo-border);border-radius:8px;overflow:hidden;background:var(--edo-surface)}.deployment-input-content{display:grid;gap:12px;min-width:0;padding:12px}.input-source-row{display:grid;gap:12px;min-width:0}.source-fields{display:grid;grid-template-columns:minmax(0,1fr) minmax(0,1fr);gap:12px;align-items:end}.input-source-row .ant-form-item{margin:0}.input-source-row :deep(.ant-radio-group){display:flex;flex-wrap:wrap;gap:6px 0}.input-source-card{border:1px solid var(--edo-border);border-radius:6px;background:var(--edo-bg)}.input-source-card :deep(.ant-collapse-header){align-items:center;padding:8px 12px}.input-source-card :deep(.ant-collapse-header-text){min-width:0;overflow-wrap:anywhere}.input-source-card :deep(.ant-collapse-content){border-top:1px solid var(--edo-border);background:var(--edo-surface)}.source-empty{padding:18px 4px;color:var(--edo-muted);font-size:12px}.deployment-configuration p{color:var(--edo-muted);font-size:12px;line-height:1.7;margin:0}.configuration-heading{display:flex;align-items:center;gap:6px;padding:10px 12px;border-bottom:1px solid var(--edo-border);background:color-mix(in srgb,var(--edo-primary) 6%,var(--edo-surface));white-space:nowrap;font-size:13px;min-width:0}.configuration-title{font-weight:600;min-width:0;overflow:hidden;text-overflow:ellipsis}.source-add{margin-left:auto;flex-shrink:0;padding:0 2px}.configuration-tooltip p{margin:0 0 8px;overflow-wrap:anywhere}.configuration-tooltip p:last-child{margin-bottom:0}.configuration-help{display:inline-flex;align-items:center;justify-content:center;width:20px;height:20px;padding:0;border:1px solid var(--edo-border);border-radius:50%;color:var(--edo-muted);background:transparent;font-size:12px;line-height:1;cursor:help;flex-shrink:0}.configuration-help:focus-visible{outline:2px solid var(--edo-primary);outline-offset:3px}@media(max-width:600px){.source-fields{grid-template-columns:minmax(0,1fr)}}@media(max-width:400px){.configuration-heading{font-size:12px;gap:4px}}
</style>
