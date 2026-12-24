<script setup lang="ts">
import ResourceCreateButton from '@/components/ResourceCreateButton.vue'
import type { CreatedResource } from '@/types/resourceCreation'
import { computed, onBeforeUnmount, ref, watch } from 'vue'
import client from '@/api/client'
import { useApplicationOperationResources, mergeApplicationResourceOptions } from '@/composables/useApplicationOperationResources'
import { apiErrorMessage } from '@/api/resources'
import ComposeTaskFields from '@/components/ComposeTaskFields.vue'
import { useAuthStore } from '@/stores/auth'
import type { DeploymentExecutionConfig, WorkflowDeploymentPlan, WorkflowNode, PipelineBuildPlan } from '@/types/pipeline'
import type { DeploymentCommandPlan } from '@/utils/deploymentCommandPreview'

const props = defineProps<{ reportValidation?:boolean; modelValue: DeploymentExecutionConfig; plan: WorkflowDeploymentPlan; disabled?: boolean; editPermission?: string; applicationID?: string; applicationName?: string; buildNodes?: WorkflowNode[]; hideScript?: boolean; hideComposeSettings?:boolean; registryOnly?:boolean; registryTarget?:HTMLElement; timeoutMin?:number }>()
const emit = defineEmits<{ 'update:modelValue': [value: DeploymentExecutionConfig]; 'update:timeoutSeconds':[value:number]; 'validation-change':[issues:string[]] }>()
const auth = useAuthStore(), projectVariables = ref<Array<{name:string;is_secret:boolean}>>([]), projectBuilds = ref<PipelineBuildPlan[]>([]), error = ref('')
const operationResources = useApplicationOperationResources()
const variables = computed(() => [...new Map([...(operationResources?.restricts(props.applicationID)?[]:projectVariables.value),...(operationResources?.rows('delivery_variables',props.applicationID)||[]).filter(item => !item.kind?.startsWith('config_') && (!item.usage || item.usage === 'deploy'))].map(item => [item.name,item])).values()])
const builds = computed(() => mergeApplicationResourceOptions(projectBuilds.value, operationResources?.rows('build_plans',props.applicationID).filter(item => item.is_active), operationResources?.restricts(props.applicationID)))
let controller: AbortController | undefined
const permission = computed(() => props.editPermission || 'deployment_plan.update')
const canEdit = computed(() => !props.disabled && auth.canAny([permission.value]) && Boolean(auth.user?.project_id) && auth.user?.project_id === localStorage.getItem('edo.project'))
const identity = () => JSON.stringify([auth.user?.id, auth.user?.project_id, auth.user?.permissions, auth.user?.is_superuser, props.applicationID, operationResources?.restricts(props.applicationID), localStorage.getItem('edo.project')])
watch(() => JSON.stringify([identity(),props.plan.kind]), async () => {
  controller?.abort(); controller = new AbortController()
  const {signal} = controller, scope = identity(), project = auth.user?.project_id
  projectVariables.value = []; projectBuilds.value = []; error.value = ''
  if (!project || localStorage.getItem('edo.project') !== project || operationResources?.restricts(props.applicationID)) return
  const options = { signal, headers: { 'X-EDO-Project-ID': project } }
  const result = await Promise.allSettled([
    auth.canAny(['delivery_variable.read']) ? client.get('/delivery-variables', options) : Promise.resolve({data:{variables:[]}}),
    props.plan.kind!=='kubernetes'&&auth.canAny(['build_plan.read']) ? client.get('/build-plans', options) : Promise.resolve({data:{build_plans:[]}}),
  ])
  if (signal.aborted || scope !== identity()) return
  if (result[0].status === 'fulfilled') projectVariables.value = result[0].value.data.variables.filter((item:{project_id:string;kind?:string;usage?:string}) => item.project_id === project && !item.kind?.startsWith('config_') && (!item.usage || item.usage === 'deploy'))
  if (result[1].status === 'fulfilled') projectBuilds.value = result[1].value.data.build_plans.filter((item:PipelineBuildPlan) => item.is_active)
  error.value = result.filter(item => item.status === 'rejected').map(item => apiErrorMessage((item as PromiseRejectedResult).reason)).join('；')
}, { immediate: true })
onBeforeUnmount(() => controller?.abort())
const node = computed<WorkflowNode>(() => ({id:'deployment-plan',type:'deploy',name:props.plan.name,config:props.modelValue}))
const commandPlan = computed(() => ({...props.plan,id:'deployment-plan'}) as DeploymentCommandPlan)
const sourceOptions = computed(() => [
  {value:'',label:'自动选择唯一的上游构建'},
  ...builds.value.map(item => ({value:`plan:${item.id}`,label:item.name})),
  ...(props.modelValue.artifact_node_id ? [{value:`node:${props.modelValue.artifact_node_id}`,label:props.buildNodes?.find(item=>item.id===props.modelValue.artifact_node_id)?.name || '原流水线构建任务'}] : []),
])
function change(patch: Partial<DeploymentExecutionConfig>) { if (canEdit.value && auth.user?.project_id === localStorage.getItem('edo.project') && auth.canAny([permission.value])) emit('update:modelValue', {...props.modelValue,...patch}) }
function buildCreated(item: CreatedResource) {
 if (!canEdit.value || !item.build?.is_active || item.project_id!==auth.user?.project_id) return
 projectBuilds.value = [item.build,...projectBuilds.value.filter(row=>row.id!==item.id)]
 selectSource('plan:'+item.id)
}
function variableCreated(item: CreatedResource) {
 if (!canEdit.value || !item.is_active || item.project_id!==auth.user?.project_id || item.usage!=='deploy' || item.kind?.startsWith('config_')) return
 projectVariables.value = [{name:item.name,is_secret:!!item.is_secret},...projectVariables.value.filter(row=>row.name!==item.name)]
 change({variable_names:[...new Set([...(props.modelValue.variable_names||[]),item.name])]})
}
function selectSource(value: string) { change({artifact_build_plan_id:value.startsWith('plan:') ? value.slice(5) : undefined,artifact_node_id:value.startsWith('node:') ? value.slice(5) : undefined}) }
function updateHealthURL(value:string) {
  change({compose:{...(props.modelValue.compose || {tag_variable:'${EDO_IMAGE_TAG}',use_sudo:false,adopt_existing:false}),health_url:value}})
}
function updateTimeout(value:number) { if(canEdit.value && auth.user?.project_id === localStorage.getItem('edo.project') && auth.canAny([permission.value]))emit('update:timeoutSeconds',value) }
const taskFieldIssues=ref<string[]>([])
const validationIssues=computed(()=>[...new Set([error.value,...taskFieldIssues.value].filter(Boolean))])
watch(()=>[props.reportValidation,validationIssues.value] as const,([report,issues])=>{if(report)emit('validation-change',issues)},{immediate:true})
</script>

<template>
  <section class="deployment-execution-fields" aria-label="部署执行配置">
    <a-alert v-if="error" type="warning" show-icon :message="error" />

    <ComposeTaskFields :report-validation="reportValidation" @validation-change="taskFieldIssues=$event" :registry-only="registryOnly" :node="node" :plan="commandPlan" :build-nodes="buildNodes || []" :build-plans="builds" :disabled="!canEdit" :edit-permission="permission" :applicationID="applicationID" :applicationName="applicationName" :hide-script="hideScript" :hide-compose-settings="hideComposeSettings" :registry-target="registryTarget" hide-advanced @change="change" />
    <a-form-item v-if="plan.kind!=='kubernetes' && plan.kind!=='compose_stack' && !modelValue.deployment_script && modelValue.deployment_input_version!==1" label="构建制品来源">
      <div class="edo-resource-picker"><a-select :value="modelValue.artifact_build_plan_id ? `plan:${modelValue.artifact_build_plan_id}` : modelValue.artifact_node_id ? `node:${modelValue.artifact_node_id}` : ''" :disabled="!canEdit" :options="sourceOptions" @update:value="selectSource(String($event || ''))" />
      <ResourceCreateButton resource="build-plans" :disabled="!canEdit" :context="plan.kind" :kind="plan.kind==='script'?'script':'dockerfile'" @created="buildCreated"/>
      </div>
    </a-form-item>
    <slot name="before-advanced" />
    <a-collapse class="deployment-advanced-options"><a-collapse-panel key="advanced" header="高级选项">
      <a-form-item v-if="plan.kind==='compose_stack'" label="健康检查地址"><a-input aria-label="健康检查地址" :value="modelValue.compose?.health_url || ''" :disabled="!canEdit" @update:value="updateHealthURL(String($event||''))"/></a-form-item>
    <a-form-item label="引用共享变量与密钥">
      <div class="edo-resource-picker"><a-select aria-label="引用共享变量与密钥" mode="tags" :value="modelValue.variable_names || []" :disabled="!canEdit" :options="variables.map(item=>({value:item.name,label:item.name,secret:item.is_secret}))" placeholder="选择或输入当前项目的变量名称" @update:value="change({variable_names:$event as string[]})">
        <template #option="{label,secret,value}"><span class="edo-meta">{{ label || value }}<span v-if="secret" class="edo-tag" data-tone="warning">密钥</span></span></template>
      </a-select>
      <ResourceCreateButton resource="variable" usage="deploy" :disabled="!canEdit" @created="variableCreated"/>
      </div>
    </a-form-item>
      <a-form-item label="超时（秒）"><a-input-number aria-label="超时（秒）" :value="plan.timeout_seconds" :disabled="!canEdit" :min="timeoutMin||30" :max="3600" @update:value="updateTimeout(Number($event))"/></a-form-item>
    </a-collapse-panel></a-collapse>
  </section>
</template>

<style scoped>
.deployment-execution-fields{display:grid;gap:12px;min-width:0}.deployment-execution-fields :deep(.ant-form-item){margin-bottom:0}.deployment-execution-fields :deep(.ant-form-item-label){padding-bottom:4px}.deployment-execution-fields :deep(.deployment-advanced-options .ant-collapse-content-box){display:grid;gap:12px}
</style>
