<script setup lang="ts">
import ResourceCreateButton from '@/components/ResourceCreateButton.vue'
import type { CreatedResource } from '@/types/resourceCreation'
import { ownsProjectApplication } from '@/utils/applicationProject'
import Sortable from 'sortablejs'
import {defaultKubernetesDeployment,kubernetesResourceName,kubernetesDeploymentRuntimeError,kubernetesDeploymentTargetNameError} from '@/utils/kubernetesDeployment'
import { v4 as uuidv4 } from 'uuid'
import { computed, nextTick, onBeforeUnmount, onMounted, reactive, ref, watch, type ComponentPublicInstance } from 'vue'
import { message, Modal } from 'ant-design-vue'
import { onBeforeRouteLeave, onBeforeRouteUpdate, useRoute, useRouter } from 'vue-router'
import {
  ArrowUpRight, Bell, CheckCircle2, ChevronLeft, CircleAlert, CircleDot, GitBranch, Globe2, GripVertical, History, Layers3, LibraryBig,
  Maximize2, Minimize2, Package, Pencil, Plus, Rocket, Save, Scan, Search,
  ShieldCheck, SlidersHorizontal, TerminalSquare, Trash2, X,
} from 'lucide-vue-next'

import client from '@/api/client'
import { provideApplicationOperationResources, mergeApplicationResourceOptions } from '@/composables/useApplicationOperationResources'
import { deploymentExecution, clearTaskDeploymentExecution } from '@/utils/deploymentExecution'
import PipelineTaskControls from '@/components/PipelineTaskControls.vue'
import { buildRuntimeImageError, DEFAULT_RUNTIME_IMAGE, dockerTargetError, dockerBuildPlatformError, runtimeImageOptions } from '@/utils/buildTarget'
import BuildPlanAdvancedFields from '@/components/BuildPlanAdvancedFields.vue'
import BuildRuntimeImageField from '@/components/BuildRuntimeImageField.vue'
import PipelineBuildFields from '@/components/PipelineBuildFields.vue'
import DeploymentFieldHelp from '@/components/DeploymentFieldHelp.vue'
import {effectiveKubernetesPlan,snapshotKubernetesPlan} from '@/utils/kubernetesPlanOverride'
import KubernetesPlanStageFields from '@/components/KubernetesPlanStageFields.vue'
import PipelineDomainFields from '@/components/PipelineDomainFields.vue'
import PipelineDeployFields from '@/components/PipelineDeployFields.vue'
import RuntimeBrandIcon from '@/components/RuntimeBrandIcon.vue'
import DeploymentPlanView from '@/views/DeploymentPlanView.vue'
import DeploymentPlanReferencePreview from '@/components/DeploymentPlanReferencePreview.vue'
import { apiErrorMessage } from '@/api/resources'
import WorkflowPresetModal from '@/components/WorkflowPresetModal.vue'
import { useAuthStore } from '@/stores/auth'
import type { ChannelType } from '@/types/applicationDomain'
import type { BuiltinVariableCatalog, BuiltinVariableDefinition } from '@/types/builtinVariables'
import type {
  DomainDeploymentChoice,
  PipelineBuildPlan,
  PipelineStageDraft,
  Workflow,
  WorkflowIssue,
  WorkflowNode,
  WorkflowNodeConfig,
  WorkflowNotificationRule,
  WorkflowNodeType,
  WorkflowResponse,
  WorkflowCatalogEntry,
  WorkflowTemplateResponse,
  WorkflowDeploymentPlan,
} from '@/types/pipeline'

type TaskNodeType = Exclude<WorkflowNodeType, 'trigger'>
type PanelMode = 'closed' | 'library' | 'properties' | 'stage'
type PropertyTab = 'common' | 'advanced'
type NotificationTemplateField = 'title' | 'message'
type DeploymentPlanKind = 'script' | 'kubernetes' | 'compose' | 'compose_stack' | 'docker'
type InlineDeploymentDraft = Pick<WorkflowNodeConfig, 'compose_source' | 'runtime_services'> & { inline_deployment_plan: WorkflowDeploymentPlan }
type TaskGroup = '构建' | '测试' | '扫描' | '发布' | '部署' | '工具'

interface ApplicationRecord {
  project_id?: string
  owner_project_id?: string
  access_project_id?: string
  id: string
  name: string
  description?: string
  repository_id?: string
  poll_interval_seconds?: number
  workflows?: Workflow[]
  repository?: { id: string; name: string; default_branch?: string }
}

interface DeploymentPlan extends WorkflowDeploymentPlan {
  id: string
  name: string
  kind: DeploymentPlanKind
  is_active: boolean
  deployment_target_id?: string
  deployment_target?: NonNullable<WorkflowDeploymentPlan['deployment_target']> & { id?: string; is_active?: boolean }
}

interface NotificationChannel {
  id: string
  name: string
  type: ChannelType
  has_token?: boolean
  is_active: boolean
}

interface TaskDefinition {
  id: string
  type: TaskNodeType
  label: string
  hint: string
  group: TaskGroup
  color: string
  icon: typeof GitBranch
  presetScript?: string
}

const taskDefinitions: TaskDefinition[] = [
  { id: 'build', type: 'build', label: '自定义构建', hint: '执行构建脚本，可暂存命名构建物并使用缓存', group: '构建', color: '#4f72f2', icon: Package },
  { id: 'image-build', type: 'build', label: '镜像构建', hint: '选择镜像仓库、Dockerfile 路径和 Context', group: '构建', color: '#4f72f2', icon: Package },
  { id: 'unit-test', type: 'shell', label: '单元测试', hint: '执行项目测试命令，失败时停止流水线', group: '测试', color: '#3985c6', icon: CheckCircle2, presetScript: 'set -eu\n# 在这里填写项目测试命令\n' },
  { id: 'quality-scan', type: 'shell', label: '质量扫描', hint: '执行 lint、依赖或安全扫描命令', group: '扫描', color: '#2f9e88', icon: Scan, presetScript: 'set -eu\n# 在这里填写项目扫描命令\n' },
  { id: 'approval', type: 'approval', label: '发布审核', hint: '等待其他成员审核通过后继续', group: '发布', color: '#df962e', icon: ShieldCheck },
  { id: 'manual', type: 'manual', label: '人工放行', hint: '由操作人员确认后继续执行', group: '发布', color: '#8a62d2', icon: CheckCircle2 },
  { id: 'deploy', type: 'deploy', label: '自定义部署', hint: '执行部署脚本，按需手动关联 Docker 服务', group: '部署', color: '#28a875', icon: Rocket },
  { id: 'compose-deploy', type: 'deploy', label: 'docker-compose 部署', hint: '读取仓库、上传或配置产物中的定义并解析服务', group: '部署', color: '#28a875', icon: Rocket },
  { id: 'kubernetes-deploy', type: 'deploy', label: 'Kubernetes 部署', hint: '将所选仓库镜像部署到集群', group: '部署', color: '#28a875', icon: Rocket },
  { id: 'register_domain', type: 'register_domain', label: '注册域名', hint: '部署成功后自动配置子域名和网关路由', group: '部署', color: '#28a875', icon: Globe2 },
  { id: 'shell', type: 'shell', label: 'Shell 脚本执行', hint: '在构建容器中运行脚本', group: '工具', color: '#3985c6', icon: TerminalSquare, presetScript: 'set -eu\n' },
]

const taskMeta = Object.fromEntries(
  (['build', 'shell', 'approval', 'manual', 'deploy', 'register_domain'] as TaskNodeType[]).map(type => [
    type,
    taskDefinitions.find(item => item.id === type) || taskDefinitions.find(item => item.type === type),
  ]),
) as Record<TaskNodeType, TaskDefinition>
const taskCategories = ['全部', '构建', '测试', '扫描', '发布', '部署', '工具'] as const
const DEFAULT_TAG_PATTERN = 'v*'
const deploymentKindNames: Record<DeploymentPlanKind, string> = {
  script: '自定义部署', docker: 'Docker 容器', compose: 'Docker Compose', compose_stack: 'Docker Compose', kubernetes: 'Kubernetes',
}
const defaultNotificationTitle = 'EDO｜{{application.name}}｜{{task.name}}｜{{task.status}}'
const defaultNotificationMessage = [
  '应用：{{application.name}}',
  '流水线：{{workflow.name}}',
  '任务：{{task.name}}',
  '结果：{{task.status}}',
  '版本：{{git.ref}}',
  '提交：{{git.commit}} {{git.message}}',
  '执行说明：{{detail}}',
].join('\n')

const route = useRoute()
const router = useRouter()
const auth = useAuthStore()
const applications = ref<ApplicationRecord[]>([])
const templates = ref<Workflow[]>([])
const projectBuildPlans = ref<PipelineBuildPlan[]>([])
const inlineBuildDrafts=new Map<string,Partial<WorkflowNodeConfig>>()
const libraryBuildDrafts=new Map<string,Partial<WorkflowNodeConfig>>()
const buildSourceDrafts=new Map<string,'inline'|'plan'>()
const changingBuildPlanNodeID=ref('')
const buildFieldErrors=reactive<Record<string,string>>({})
const deploymentValidationIssues=reactive<Record<string,string[]>>({})
const projectDeploymentPlans = ref<DeploymentPlan[]>([])
const inlineDeploymentOpen=ref(false),inlineDeploymentNodeID=ref('')
// 尚未选定替代方案时只切换面板，自动保存仍使用原配置。
const pendingDeploymentSource = ref<WorkflowNodeConfig['deployment_source']>()
// 自定义与各个库方案的任务参数分别保留，切换时不把执行目标带给另一份方案。
const deploymentDrafts = new Map<string, Partial<WorkflowNodeConfig>>()
const lastDeploymentPlans = new Map<string, string>()
const changingDeploymentPlanNodeID=ref('')
const projectNotificationChannels = ref<NotificationChannel[]>([])
const builtinVariables = ref<BuiltinVariableDefinition[]>([])
const builtinVariableLoading = ref(false)
const builtinVariableError = ref('')
const applicationID = ref(String(route.query.application || ''))
function currentApplicationProject() {
  const app = applications.value.find(item => item.id === applicationID.value)
  const project = selectedProject()
  return app && ownsProjectApplication(app, project) ? project : ''
}
const operationResources = provideApplicationOperationResources(() => applicationID.value, currentApplicationProject)
const buildPlans = computed(() => mergeApplicationResourceOptions<PipelineBuildPlan>(projectBuildPlans.value, operationResources.rows('build_plans'), operationResources.restricts()))
const notificationChannels = computed(() => mergeApplicationResourceOptions<NotificationChannel>(projectNotificationChannels.value, operationResources.rows('notification_channels'), operationResources.restricts()))
const deploymentPlans = computed(() => mergeApplicationResourceOptions<DeploymentPlan>(projectDeploymentPlans.value, operationResources.rows('deployment_plans'), operationResources.restricts()))
const workflowID = ref(String(route.query.workflow || ''))
const templateID = ref(String(route.query.template || ''))
const workflow = ref<Workflow | null>(null)
const sources = ref<WorkflowNode[]>([])
const stages = ref<PipelineStageDraft[]>([])
const selectedNodeID = ref('')
const issues = ref<WorkflowIssue[]>([])
const loading = ref(true)
type EditorResource = 'applications' | 'templates' | 'buildPlans' | 'deploymentPlans' | 'notifications'
const resourceLabels: Record<EditorResource, string> = { applications: '应用目录', templates: '流水线目录', buildPlans: '构建方案', deploymentPlans: '部署方案', notifications: '通知渠道' }
const resourceStates = reactive(Object.fromEntries(Object.keys(resourceLabels).map(key => [key, { loading: false, ready: false, error: '' }])) as Record<EditorResource, { loading: boolean; ready: boolean; error: string }>)
const resourceRequests = new Map<EditorResource, Promise<void>>()
const resourceErrors = computed(() => (Object.keys(resourceLabels) as EditorResource[]).filter(key => resourceStates[key].error))
const switching = ref(false)
const saving = ref(false)
const autoSaving = ref(false)
const saveConfirmOpen = ref(false)
const saveConfirmSubmitting = ref(false)
const deploymentShortcutTaskID = ref('')
const deploymentShortcutName = ref('')
const deploymentShortcutChoice = ref<'reusable' | 'task' | ''>('')
const dirty = ref(false)
const autoSaveFailed = ref(false)
const immersive = ref(false)
const presetOpen = ref(false)
const panelMode = ref<PanelMode>('closed')
const propertyTab = ref<PropertyTab>('common')
const deploymentBasicInfo = ref<HTMLElement>()
const libraryStageID = ref('')
const libraryIntent = ref<'initial' | 'parallel'>('parallel')
const selectedStageID = ref('')
const taskSearch = ref('')
const activeTaskCategory = ref<(typeof taskCategories)[number]>('全部')
const environmentVariableTexts = reactive<Record<string, string>>({})
const environmentVariableErrors = reactive<Record<string, string>>({})
const notificationTemplateTargets = reactive<Record<string, NotificationTemplateField>>({})
const notificationChannelModalOpen = ref(false)
const notificationChannelSubmitting = ref(false)
const notificationChannelTemplateTarget = ref<NotificationTemplateField>('message')
const notificationChannelForm = reactive({
  name: '', endpoint: '', token: '', allow_http: false,
  title: defaultNotificationTitle,
  message: defaultNotificationMessage,
})

let autoSaveTimer = 0
let editVersion = 0
let stageSortable: Sortable | null = null
let stageListElement: HTMLElement | null = null
const taskListElements = new Map<string, HTMLElement>()
const taskSortables = new Map<string, Sortable>()


type EditorScope = { identity:string; revision:number; projectID:string; signal:AbortSignal }
const loadedContext = ref(''), scopeError = ref('')
let disposed = false, mounted = false, scopeRevision = 0, graphRevision = 0, scopeController = new AbortController(), presetContext = ''
let stageRemovalDialog:ReturnType<typeof Modal.confirm>|undefined
let discardDialog:ReturnType<typeof Modal.confirm>|undefined, discardResolve:((value:boolean)=>void)|undefined
function selectedProject() { return typeof localStorage === 'undefined' ? '' : localStorage.getItem('edo.project') || '' }
function scopeIdentity() { return JSON.stringify([auth.user?.id,auth.user?.department_id,auth.user?.project_id,auth.user?.is_superuser,[...(auth.user?.permissions || [])].sort(),selectedProject()]) }
function scopeAllowed() { const selected=selectedProject(); return !!selected && selected===auth.user?.project_id && auth.canAny(['workflow.read']) }
function scopeCan(permission:string) { return scopeAllowed() && loadedContext.value===scopeIdentity() && auth.canAny([permission]) }
function captureScope():EditorScope { return {identity:scopeIdentity(),revision:scopeRevision,projectID:selectedProject(),signal:scopeController.signal} }
function currentScope(scope:EditorScope) { return !disposed && !scope.signal.aborted && scope.revision===scopeRevision && scope.identity===scopeIdentity() && scopeAllowed() }
function scopeOptions(scope:EditorScope) { return {headers:{'X-EDO-Project-ID':scope.projectID},signal:scope.signal} }
function failedScope(cause:unknown, scope:EditorScope) {
  if(!currentScope(scope))return true
  if((cause as {response?:{status?:number}})?.response?.status!==403)return false
  resetScope(false);scopeError.value=apiErrorMessage(cause);return true
}
function resetScope(reload=true) {
  scopeRevision++;graphRevision++;resourceRequests.clear();Object.values(resourceStates).forEach(state=>{state.loading=false;state.ready=false;state.error='' });scopeController.abort();scopeController=new AbortController();loadedContext.value=''
  window.clearTimeout(autoSaveTimer);destroySortables();stageRemovalDialog?.destroy();stageRemovalDialog=undefined;discardResolve?.(false);discardResolve=undefined;discardDialog?.destroy();discardDialog=undefined
  applications.value=[];templates.value=[];projectBuildPlans.value=[];projectDeploymentPlans.value=[];projectNotificationChannels.value=[];builtinVariables.value=[];workflow.value=null;sources.value=[];stages.value=[];issues.value=[]
  selectedNodeID.value='';selectedStageID.value='';libraryStageID.value='';panelMode.value='closed';propertyTab.value='common';presetOpen.value=false;presetContext='';saveConfirmOpen.value=false;saveConfirmSubmitting.value=false
  deploymentShortcutTaskID.value='';deploymentShortcutName.value='';deploymentShortcutChoice.value=''
  notificationChannelModalOpen.value=false;notificationChannelSubmitting.value=false;notificationChannelForm.name='';notificationChannelForm.endpoint='';notificationChannelForm.token='';notificationChannelForm.title=defaultNotificationTitle;notificationChannelForm.message=defaultNotificationMessage;notificationChannelForm.allow_http=false
  for(const values of [environmentVariableTexts,environmentVariableErrors,buildFieldErrors,notificationTemplateTargets,taskSaveErrors,deploymentValidationIssues])Object.keys(values).forEach(key=>delete values[key])
  dirty.value=false;editVersion++;saving.value=false;autoSaving.value=false;autoSaveFailed.value=false;switching.value=false;loading.value=false;builtinVariableLoading.value=false;builtinVariableError.value=''
  applicationID.value=typeof route.query.application==='string'?route.query.application:'';workflowID.value=typeof route.query.workflow==='string'?route.query.workflow:'';templateID.value=typeof route.query.template==='string'?route.query.template:''
  scopeError.value=!selectedProject()?'请先选择项目，再管理流水线。':selectedProject()!==auth.user?.project_id?'正在切换项目，请等待项目权限加载完成。':!auth.canAny(['workflow.read'])?'当前项目没有查看流水线的权限。':''
  if(reload&&mounted&&scopeAllowed())void loadResources()
}
function projectChanged(event:Event) { if(event.type==='storage'&&(event as StorageEvent).key!==null&&(event as StorageEvent).key!=='edo.project')return;resetScope() }

const canCreate = computed(() => scopeCan('workflow.create'))
// 从运行记录进入时固定应用实例，编辑已关联的流程应回到同一份定义，避免保存时意外断开关联。
const linkedDefinition = computed(() => {
  const flow = workflow.value
  if (!applicationID.value || !flow?.is_active || !flow.workflow_template_id) return ''
  return flow.workflow_template?.id === flow.workflow_template_id ? flow.workflow_template_id : ''
})
const canUpdate = computed(() => scopeCan('workflow.update') && !linkedDefinition.value)
const canEditDefinition = computed(() => !!linkedDefinition.value && scopeCan('workflow.update') &&
  templates.value.some(item => item.id === linkedDefinition.value))
function editDefinition() {
  if (scopeCan('workflow.update') && canEditDefinition.value && !saving.value)
    void router.push({ path: '/pipeline-plans/editor', query: { template: linkedDefinition.value } })
}
const canExecute = computed(() => scopeCan('workflow.execute'))
const canEdit = computed(() => canUpdate.value && (!saving.value || autoSaving.value))
const canCreateBuildPlan = computed(() => scopeCan('build_plan.create') && !operationResources.restricts())
const canReadBuildPlan = computed(() => scopeCan('build_plan.read'))
const selectedLibraryBuildPlan = computed(()=>canReadBuildPlan.value&&selectedNode.value?.type==='build'&&buildSource(selectedNode.value)==='plan'?buildPlans.value.find(plan=>plan.id===selectedNode.value?.config.build_plan_id):undefined)
const selectedBuildPlan=computed(()=>selectedNode.value?.config.inline_build||selectedLibraryBuildPlan.value)
const selectedBuildTarget=computed(()=>selectedNode.value?.config.target_stage??selectedBuildPlan.value?.target_stage??'')
const selectedBuildPlatform=computed(()=>selectedNode.value?.config.build_platform||selectedBuildPlan.value?.platform||'linux/amd64')
const canModifyBuildPlan=computed(()=>!!selectedLibraryBuildPlan.value&&scopeCan('build_plan.update')&&!operationResources.restricts()&&(auth.user?.is_superuser||operationResources.rows('build_plans').find(plan=>plan.id===selectedLibraryBuildPlan.value?.id)?.project_associated!==false))
const selectedBuildPlanOptions=computed(()=>{
 const options=canReadBuildPlan.value?buildPlanOptions.value:[]
 const id=selectedNode.value?.config.build_plan_id
 return id&&!options.some(option=>option.value===id)?[{value:id,label:selectedLibraryBuildPlan.value?.name||(canReadBuildPlan.value?resourceReferenceLabel('buildPlans','原构建方案不可用'):'无权查看原构建方案'),detail:'',disabled:true},...options]:options
})
const canCreateDeploymentPlan = computed(() => scopeCan('deployment_plan.create') && !operationResources.restricts())
const canReadDeploymentPlan = computed(() => scopeCan('deployment_plan.read'))
const selectedLibraryDeploymentPlan = computed(() => canReadDeploymentPlan.value && selectedNode.value?.type==='deploy' && deploymentSource(selectedNode.value)==='plan'
  ? stageSourcePlan(selectedNode.value) : undefined)
function stageSourcePlan(node:WorkflowNode){const source=deploymentPlans.value.find(plan=>plan.id===node.config.deployment_plan_id);return source&&node.config.deployment_override?.plan_snapshot?{...source,...node.config.deployment_override.plan_snapshot}:source}
const canModifyDeploymentPlan = computed(() => Boolean(selectedLibraryDeploymentPlan.value) && scopeCan('deployment_plan.update') && !operationResources.restricts() && (auth.user?.is_superuser || operationResources.rows('deployment_plans').find(plan=>plan.id===selectedLibraryDeploymentPlan.value?.id)?.project_associated !== false))
const canReadNotificationChannels = computed(() => scopeAllowed() && auth.canAny(['notification.read']))
const canCreateNotificationChannels = computed(() => scopeCan('notification.create') && !operationResources.restricts())
const canTestNotificationChannels = computed(() => scopeCan('notification.execute') && !operationResources.restricts())
const publicMode = computed(() => !applicationID.value)
// 运行记录固定当前应用与流水线身份，在新标签页打开，避免离开编辑器丢失未保存草稿。
const canReadPipelineRecords = computed(() => !publicMode.value && auth.canAny(['pipeline_run.read']))
const pipelineRecordsHref = computed(() => canReadPipelineRecords.value && applicationID.value && workflowID.value
  ? router.resolve({ path: '/release-plans', query: { view: 'runs', application: applicationID.value, workflow: workflowID.value } }).href
  : '')
const editorApplication = computed<ApplicationRecord | null>(() => {
  // 模板尚未绑定具体应用，展示标题不能用来推导镜像名或部署目标。
  if (publicMode.value) return null
  const app = applications.value.find(item => item.id === applicationID.value)
  if (!app) return null
  const repository = operationResources.rows('repositories').find(item => item.id === app.repository_id)
  return repository ? { ...app, repository } : app
})
const selectedTemplateID = computed(() => publicMode.value
  ? templateID.value
  : workflow.value?.workflow_template_id || '')
const workflowOptions = computed(() => {
  const items = editorApplication.value?.workflows || []
  const current = workflow.value
  return (current && !items.some(item => item.id === current.id) ? [current, ...items] : items).map(item => ({
  value: item.id,
  label: item.workflow_template?.name || item.name,
  detail: `状态：${item.is_active ? '已启用' : '草稿'}`,
}))
})
const templateOptions = computed(() => {
  const current = publicMode.value ? workflow.value : null
  return (current && !templates.value.some(item => item.id === current.id) ? [current, ...templates.value] : templates.value).map(item => ({
  value: item.id,
  label: item.name,
  detail: `状态：${item.is_active ? '已启用' : '草稿'}`,
}))
})
const codeSourceName = computed(() => editorApplication.value?.repository?.name || (!resourceStates.applications.ready || resourceStates.applications.error || !auth.canAny(['application.read']) ? '代码源' : '未配置代码仓库'))
const allNodes = computed(() => [...sources.value, ...stages.value.flatMap(stage => stage.tasks)])
const selectedNode = computed(() => allNodes.value.find(item => item.id === selectedNodeID.value) || null)
const selectedTask = computed(() => selectedNode.value && isTaskType(selectedNode.value.type) ? selectedNode.value : null)
const taskSaveErrors = reactive<Record<string, string>>({})
const taskIssuesByID = computed(() => {
  const result: Record<string, WorkflowIssue[]> = {}
  for (const task of stages.value.flatMap(stage => stage.tasks)) {
    const messages = issues.value.filter(issue => issue.node_id === task.id).map(issue => issue.message)
    messages.push(...(deploymentValidationIssues[task.id] || []))
    const local = taskFormIssue(task)
    if (local) messages.push(local.error)
    if (taskSaveErrors[task.id]) messages.push(taskSaveErrors[task.id])
    const unique = [...new Set(messages)]
    if (unique.length) result[task.id] = unique.map(message => ({ code: 'task_configuration', node_id: task.id, message }))
  }
  return result
})
const selectedTaskIssues = computed(() => selectedTask.value ? taskIssuesByID.value[selectedTask.value.id] || [] : [])
const exceptionalTaskCount = computed(() => Object.keys(taskIssuesByID.value).length)
const selectedStage = computed(() => selectedTask.value
  ? stages.value.find(stage => stage.tasks.some(task => task.id === selectedTask.value?.id)) || null
  : null)
const selectedStageDraft = computed(() => stages.value.find(stage => stage.id === selectedStageID.value) || null)
function canSelectApplicationPlan(key:'build_plans'|'deployment_plans',id:string){
 return Boolean(auth.user?.is_superuser||operationResources.restricts()||operationResources.rows(key).find(plan=>plan.id===id)?.project_associated!==false)
}
const activeBuildPlans = computed(() => buildPlans.value.filter(item => item.is_active))
const buildPlanOptions = computed(() => activeBuildPlans.value.map(item => ({
  value: item.id,
  label: item.name,
  detail: `制品类型：${item.kind === 'dockerfile' ? 'OCI 镜像' : '文件制品'}`,
  disabled: !canSelectApplicationPlan('build_plans',item.id),
})))
const activeDeploymentPlans = computed(() => deploymentPlans.value.filter(item =>
  item.is_active && item.deployment_target?.is_active !== false))
const activeNotificationChannels = computed(() => notificationChannels.value.filter(item => item.is_active))
const notificationTemplateVariables = computed(() => builtinVariables.value
  .filter(item => item.kind === 'template' && item.scopes.includes('notification_template'))
  .map(item => ({ value: item.syntax, label: item.label })))
const reservedPipelineEnvironmentNames = computed(() => new Set(['CI','HOME','TMPDIR','GOOS','GOARCH','IMAGE_TAG','EDO_IMAGE_TAG', ...builtinVariables.value
  .filter(item => item.kind === 'environment' && item.scopes.includes('pipeline_script'))
  .map(item => item.name)]))
const builtinVariableCatalogReady = computed(() => !builtinVariableLoading.value && !builtinVariableError.value && builtinVariables.value.length > 0)
const notificationChannelOptions = computed(() => activeNotificationChannels.value.map(item => ({
  value: item.id,
  label: item.name,
  detail: ({webhook:'Webhook', feishu:'飞书', dingtalk:'钉钉', wecom:'企业微信', email:'邮件'})[item.type] ?? item.type,
})))
const draftStructureValid = computed(() => sources.value.length === 1 && stages.value.length > 0 && stages.value.every(stage => stage.tasks.length > 0))
const taskGroups = computed(() => {
  const keyword = taskSearch.value.trim().toLowerCase()
  let matches = keyword
    ? taskDefinitions.filter(item => `${item.label} ${item.hint} ${item.group}`.toLowerCase().includes(keyword))
    : taskDefinitions
  if (!domainTaskAllowed.value) matches = matches.filter(item => item.type !== 'register_domain')
  if (activeTaskCategory.value !== '全部') matches = matches.filter(item => item.group === activeTaskCategory.value)
  return taskCategories.slice(1).map(group => ({
    group,
    tasks: matches.filter(item => item.group === group),
  })).filter(item => item.tasks.length)
})
const saveState = computed(() => {
  if (saving.value) return workflow.value?.is_active ? '正在保存' : '正在自动保存'
  if (autoSaveFailed.value) return '自动保存失败'
  if (dirty.value) return workflow.value?.is_active ? '有未发布更改' : '等待自动保存'
  return workflow.value?.is_active ? '当前版本已发布' : '所有更改已保存'
})

function uid(prefix: string) {
  return `${prefix}-${uuidv4()}`
}

function isTaskType(type: WorkflowNodeType): type is TaskNodeType {
  return ['build', 'shell', 'approval', 'manual', 'deploy', 'register_domain'].includes(type)
}

function markDirty() {
  if (!canUpdate.value) return
  editVersion += 1
  dirty.value = true
  autoSaveFailed.value = false
  scheduleAutoSave()
}

function scheduleAutoSave() {
  window.clearTimeout(autoSaveTimer)
  if (!scopeCan('workflow.update') || !workflow.value || workflow.value.is_active || saving.value || deploymentShortcutTaskID.value) return
  autoSaveTimer = window.setTimeout(() => void save(false, true), 1200)
}

function createSourceNode(): WorkflowNode {
  const branch = editorApplication.value?.repository?.default_branch || 'main'
  return {
    id: uid('trigger'), type: 'trigger', name: '代码源',
    config: {
      branch,
      events: ['manual', 'push'],
      tag_pattern: DEFAULT_TAG_PATTERN,
      pr_target_pattern: branch,
      pr_source_pattern: '*',
      pr_actions: ['opened', 'updated', 'merged'],
    },
  }
}

function createDeploymentConfig(kind: Exclude<DeploymentPlanKind, 'compose'>, name: string): WorkflowNodeConfig {
  const resourceName = kind === 'kubernetes' ? kubernetesResourceName(editorApplication.value?.name || '') : ''
  return {
    deployment_source: 'inline',
    compose_source: kind === 'compose_stack' ? { kind: 'repository', path: '' } : undefined,
    inline_deployment_plan: {
      name, kind, timeout_seconds: 600, compose_yaml: '',
      script: kind === 'script' ? 'set -eu\n# 在这里填写部署命令\n' : undefined,
      docker_config: kind === 'docker' ? { network: 'bridge', restart_policy: 'unless-stopped' } : undefined,
      deployment_target: kind === 'kubernetes'
        ? { platform: 'kubernetes', environment_id: '', namespace: resourceName, workload_name: resourceName }
        : kind === 'docker' ? { platform: 'docker', environment_id: '' }
        : { platform: 'ssh', environment_id: '', working_directory: kind === 'script' ? '/tmp' : undefined },
      execution_config: {
        deployment_input_version: 1, deployment_inputs: [],
        kubernetes: kind === 'kubernetes' ? defaultKubernetesDeployment() : undefined,
        compose: kind === 'compose_stack' ? { tag_variable: '${EDO_IMAGE_TAG}', use_sudo: false, adopt_existing: false } : undefined,
      },
    },
  }
}

function createTaskNode(type: TaskNodeType, definition?: TaskDefinition): WorkflowNode {
  const config: WorkflowNodeConfig = {}
  if (type === 'build') config.inline_build = {id:'',name:definition?.label||'自定义构建',kind:definition?.id==='image-build'?'dockerfile':'script',script:'set -eu\n# 在这里填写构建命令\n',dockerfile_path:'Dockerfile',context_path:'.',working_directory:'.',runtime_image:definition?.id==='image-build'?undefined:DEFAULT_RUNTIME_IMAGE,cache_enabled:true,pull:false,timeout_seconds:1800,is_active:true}
  if (type === 'shell') {
    config.script = definition?.presetScript || 'set -eu\n'
    config.runtime_image = DEFAULT_RUNTIME_IMAGE
    config.timeout_seconds = 600
    config.working_directory = '.'
    config.environment_variables = {}
  }
  if (type === 'approval') config.description = '由其他成员审核通过后继续'
  if (type === 'register_domain') config.domain = {deploy_node_id:'', domain_id:'', label:''}
  if (type === 'manual') config.description = '人工确认后继续执行'
  if (type === 'deploy') {
    const kind=definition?.id==='compose-deploy'?'compose_stack':definition?.id==='kubernetes-deploy'?'kubernetes':'script'
    Object.assign(config, createDeploymentConfig(kind, definition?.label || deploymentKindNames[kind]))
  }
  const node: WorkflowNode = {
    id: uid(type), type, name: definition?.label || (type === 'deploy' ? '自定义部署' : taskMeta[type].label), disabled: false, config,
  }
  if (type === 'shell') environmentVariableTexts[node.id] = ''
  return node
}

function defaultDraft() {
  const buildStageID = uid('stage')
  const deployStageID = uid('stage')
  const build = createTaskNode('build')
  const deploy = createTaskNode('deploy')
  const defaultBuildPlan = activeBuildPlans.value.find(item => item.id === build.config.build_plan_id)
  if(!deploy.config.inline_deployment_plan)deploy.config.deployment_plan_id = activeDeploymentPlans.value.find(item => deploymentPlanAcceptsBuild(item, defaultBuildPlan))?.id
  return {
    sources: [createSourceNode()],
    stages: [
      { id: buildStageID, name: '构建', tasks: [build] },
      { id: deployStageID, name: '发布', tasks: [deploy] },
    ] satisfies PipelineStageDraft[],
  }
}

function graphToDraft(value: Workflow) {
  const source = value.source ? cloneWorkflowValue(value.source) : undefined
  if (source && !source.config.tag_pattern && !source.config.events?.includes('tag')) source.config.tag_pattern = DEFAULT_TAG_PATTERN
  sources.value = source ? [source] : []
  stages.value = (value.stages || []).map(stage => ({
    id: stage.id,
    name: stage.name,
    tasks: (stage.tasks || []).map(task => cloneWorkflowValue(task)),
  }))
  stages.value.flatMap(stage => stage.tasks).forEach(task => {
    if (task.type === 'shell') environmentVariableTexts[task.id] = formatEnvironmentVariables(task.config.environment_variables)
  })
}

function compileGraph(sourceNodes = sources.value, stageDrafts = stages.value) {
  return {
    source: cloneWorkflowValue(sourceNodes[0]),
    stages: stageDrafts.map((stage, index) => ({
      id: stage.id,
      name: stage.name.trim() || `阶段 ${index + 1}`,
      tasks: stage.tasks.map(task => ({
        ...cloneWorkflowValue(task),
        name: task.name.trim() || taskMeta[task.type as TaskNodeType]?.label || '未命名任务',
      })),
    })),
  }
}

function cloneWorkflowValue<T>(value: T): T {
  // 流水线定义最终通过 JSON API 传输。JSON 序列化会完整移除 Vue 的深层代理；
  // toRaw 只能解除最外层代理，嵌套的事件数组仍会让 structuredClone 抛出 DataCloneError。
  return JSON.parse(JSON.stringify(value)) as T
}

function loadGraph(value: Workflow, loadedIssues: WorkflowIssue[], scope = captureScope()) {
  if (!currentScope(scope)) return
  if (value.project_id && value.project_id !== scope.projectID) throw new Error('当前项目无法查看这条流水线')
  if(workflow.value?.id!==value.id)Object.keys(deploymentValidationIssues).forEach(key=>delete deploymentValidationIssues[key])
  deploymentDrafts.clear();lastDeploymentPlans.clear();changingDeploymentPlanNodeID.value=''
  inlineBuildDrafts.clear();libraryBuildDrafts.clear();buildSourceDrafts.clear();changingBuildPlanNodeID.value='';Object.keys(buildFieldErrors).forEach(key=>delete buildFieldErrors[key])
  loadedContext.value = scope.identity
  workflow.value = value
  Object.keys(environmentVariableTexts).forEach(key => delete environmentVariableTexts[key])
  Object.keys(environmentVariableErrors).forEach(key => delete environmentVariableErrors[key])
  Object.keys(taskSaveErrors).forEach(key => delete taskSaveErrors[key])
  graphToDraft(value)
  issues.value = loadedIssues || []
  selectedNodeID.value = ''
  selectedStageID.value = ''
  panelMode.value = 'closed'
  libraryStageID.value = stages.value[0]?.id || ''
  dirty.value = false
  autoSaveFailed.value = false
}

function draftReady(showMessage: boolean) {
  if (sources.value.length !== 1) {
    if (showMessage) message.warning('流水线必须且只能保留一个代码源。')
    return false
  }
  return true
}

function summarizeIssues(items: WorkflowIssue[]) {
  const first = items.slice(0, 3).map(issue => {
    const node = allNodes.value.find(item => item.id === issue.node_id)
    if (node && !issue.message.includes(node.name)) return `${node.name}：${issue.message}`
    const stage = stages.value.find(item => item.id === issue.stage_id)
    return stage && !issue.message.includes(stage.name) ? `${stage.name}：${issue.message}` : issue.message
  })
  if (items.length > first.length) first.push(`另有 ${items.length - first.length} 个问题`)
  return first.join('；')
}

async function loadBuiltinVariableCatalog(scope = captureScope()) {
  if(!currentScope(scope))return
  builtinVariableLoading.value = true
  builtinVariableError.value = ''
  try {
    const result = await client.get<BuiltinVariableCatalog>('/settings/builtin-variables',scopeOptions(scope))
    if(!currentScope(scope))return
    const variables = result.data.variables || []
    if (!variables.length) throw new Error('内置变量目录为空')
    builtinVariables.value = variables
  } catch (error) {
    if(failedScope(error,scope))return
    builtinVariables.value = []
    builtinVariableError.value = `内置变量目录暂时不可用：${apiErrorMessage(error)}`
    message.warning(builtinVariableError.value)
  } finally { if(currentScope(scope))builtinVariableLoading.value = false }
}

function resourceChoicesReady(key: EditorResource) { return resourceStates[key].ready || ['buildPlans', 'deploymentPlans'].includes(key) && Boolean(operationResources.snapshot.value) }
function resourceReferenceLabel(key: EditorResource, missing: string) {
  const state = resourceStates[key]
  return state.loading || ['buildPlans', 'deploymentPlans'].includes(key) && operationResources.loading.value ? `正在加载${resourceLabels[key]}…` : state.error ? `${resourceLabels[key]}加载失败` : missing
}

async function loadEditorResource(key: EditorResource, scope = captureScope()): Promise<void> {
  if (!currentScope(scope)) return
  const pending = resourceRequests.get(key)
  if (pending) return pending
  const state = resourceStates[key]
  state.loading = true
  state.error = ''
  const request = (async () => {
    const options = scopeOptions(scope)
    try {
      switch (key) {
        case 'applications': {
          if (auth.canAny(['application.read'])) {
            const { data } = await client.get<{ applications: ApplicationRecord[] }>('/applications', options)
            if (currentScope(scope)) applications.value = (data.applications || []).filter(app => ownsProjectApplication(app, scope.projectID)).map(app => ({ ...app, workflows: app.workflows?.filter(flow => (!flow.project_id || flow.project_id === scope.projectID) && (!flow.application_id || flow.application_id === app.id)) }))
          } else if (applicationID.value) {
            const { data } = await client.get<{ workflows: WorkflowCatalogEntry[] }>('/workflows', options)
            if (!currentScope(scope)) return
            const grouped = new Map<string, ApplicationRecord>()
            for (const item of data.workflows || []) {
              if (item.project_id !== scope.projectID || item.kind !== 'application' || !item.application_id) continue
              const app = grouped.get(item.application_id) || { id: item.application_id, project_id: item.project_id, name: item.application_name || '关联应用', workflows: [] }
              app.workflows!.push(item)
              grouped.set(app.id, app)
            }
            applications.value = [...grouped.values()]
          }
          // 目录晚于图返回时保留当前已经保存的版本。
          if (currentScope(scope) && workflow.value && applicationID.value) updateApplicationWorkflow(workflow.value)
          break
        }
        case 'templates': {
          const { data } = await client.get<{ workflow_templates: Workflow[] }>('/workflow-templates', options)
          if (currentScope(scope)) templates.value = (data.workflow_templates || []).filter(item => !item.project_id || item.project_id === scope.projectID).map(item => publicMode.value && item.id === workflow.value?.id ? workflow.value : item)
          break
        }
        case 'buildPlans': {
          if (!auth.canAny(['build_plan.read'])) break
          const { data } = await client.get<{ build_plans: PipelineBuildPlan[] }>('/build-plans', options)
          if (currentScope(scope)) projectBuildPlans.value = data.build_plans || []
          break
        }
        case 'deploymentPlans': {
          if (!auth.canAny(['deployment_plan.read'])) break
          const { data } = await client.get<{ deployment_plans: DeploymentPlan[] }>('/deployment-plans', options)
          if (currentScope(scope)) projectDeploymentPlans.value = data.deployment_plans || []
          break
        }
        case 'notifications': {
          if (!canReadNotificationChannels.value) break
          const { data } = await client.get<{ channels: NotificationChannel[] }>('/notification-channels', options)
          if (currentScope(scope)) projectNotificationChannels.value = data.channels || []
          break
        }
      }
      if (currentScope(scope)) state.ready = true
    } catch (error) {
      if (!failedScope(error, scope)) state.error = `${resourceLabels[key]}加载失败：${apiErrorMessage(error)}`
    } finally {
      if (currentScope(scope)) state.loading = false
    }
  })()
  resourceRequests.set(key, request)
  await request
  if (resourceRequests.get(key) === request) resourceRequests.delete(key)
}

async function loadResources() {
  const scope = captureScope()
  if (!currentScope(scope)) return
  loading.value = true
  scopeError.value = ''
  void loadBuiltinVariableCatalog(scope)
  // 目录各自更新；图只等待定位当前流水线必需的数据。
  for (const key of Object.keys(resourceLabels) as EditorResource[]) void loadEditorResource(key, scope)
  try {
    if (applicationID.value) {
      if (!workflowID.value) await loadEditorResource('applications', scope)
      if (!currentScope(scope)) return
      if (!workflowID.value && resourceStates.applications.error) throw new Error(resourceStates.applications.error)
      await loadApplication(applicationID.value, workflowID.value, scope)
      if (!currentScope(scope)) return
      if (workflowID.value && route.query.workflow !== workflowID.value) await router.replace({ query: { application: applicationID.value, workflow: workflowID.value } })
    } else if (templateID.value) {
      await loadTemplate(templateID.value, scope)
    } else {
      loadedContext.value = scope.identity
      if (route.query.create === '1' && canCreate.value) {
        presetContext = scope.identity
        presetOpen.value = true
        await router.replace({ path: '/pipeline-plans/editor' })
      } else {
        await loadEditorResource('templates', scope)
        if (!currentScope(scope)) return
        if (resourceStates.templates.error) throw new Error(resourceStates.templates.error)
        if (templates.value.length) {
          templateID.value = templates.value[0].id
          await router.replace({ query: { template: templateID.value } })
          if (currentScope(scope)) await loadTemplate(templateID.value, scope)
        }
      }
    }
  } catch (error) {
    if (!failedScope(error, scope)) scopeError.value = `流水线加载失败：${apiErrorMessage(error)}`
  } finally {
    if (currentScope(scope)) loading.value = false
  }
}

async function loadApplication(id: string, requestedWorkflowID = workflowID.value, scope = captureScope()) {
  if(!currentScope(scope))return
  const request=++graphRevision
  const application = applications.value.find(item => item.id === id)
  const selected = requestedWorkflowID ? { id: requestedWorkflowID } : application?.workflows?.[0]
  if (!selected) { workflowID.value = ''; workflow.value = null; sources.value = []; stages.value = []; scopeError.value = '当前应用没有这条可查看的流水线'; return }
  const result = await client.get<WorkflowResponse>(`/applications/${id}/workflows/${selected.id}`,scopeOptions(scope))
  if(!currentScope(scope)||request!==graphRevision)return
  workflowID.value = selected.id
  loadGraph(result.data.workflow, result.data.issues,scope)
}

async function loadTemplate(id: string, scope = captureScope()) {
  if(!currentScope(scope))return
  const request=++graphRevision
  const result = await client.get<WorkflowTemplateResponse>(`/workflow-templates/${id}`,scopeOptions(scope))
  if(currentScope(scope)&&request===graphRevision)loadGraph(result.data.workflow_template, result.data.issues,scope)
}

function updateApplicationWorkflow(saved: Workflow) {
  const application = editorApplication.value
  if (!application) return
  const workflows = [...(application.workflows || [])]
  const index = workflows.findIndex(item => item.id === saved.id)
  if (index >= 0) workflows[index] = saved
  else workflows.push(saved)
  application.workflows = workflows
}

function confirmDiscardChanges() {
  const scope=captureScope()
  return new Promise<boolean>(resolve => {
    discardResolve=resolve
    discardDialog=Modal.confirm({
      title: '放弃尚未保存的更改？', content: '这些更改还没有写入流水线，离开后无法恢复。', okText: '放弃更改', cancelText: '继续编辑', okType: 'danger',
      onOk: () => { if(currentScope(scope))window.clearTimeout(autoSaveTimer);resolve(currentScope(scope)) }, onCancel: () => resolve(false),
      afterClose:()=>{if(currentScope(scope)){discardResolve=undefined;discardDialog=undefined}},
    })
  })
}

async function settleDraftBeforeNavigation() {
  const scope=captureScope()
  if(!currentScope(scope))return false
  if (!dirty.value) return true
  if (canUpdate.value && workflow.value && !workflow.value.is_active && !autoSaveFailed.value && draftReady(false)) {
    if (await save(false, true) && currentScope(scope) && !dirty.value) return true
    if(!currentScope(scope))return false
  }
  return confirmDiscardChanges()
}

async function chooseTemplate(id: string) {
  if (!scopeAllowed()||loadedContext.value!==scopeIdentity()||!publicMode.value||id===templateID.value||!templates.value.some(item=>item.id===id)||loading.value||switching.value||saving.value)return
  const scope=captureScope()
  const request=++graphRevision
  switching.value = true
  try {
    if (!(await settleDraftBeforeNavigation())||!currentScope(scope)) return
    loading.value = true
    const result = await client.get<WorkflowTemplateResponse>(`/workflow-templates/${id}`,scopeOptions(scope))
    if(!currentScope(scope)||request!==graphRevision)return
    const previousTemplateID = templateID.value,previousApplicationID = applicationID.value
    templateID.value = id;applicationID.value = ''
    try { await router.replace({ query: { template: id } }) }
    catch(error) { if(currentScope(scope)){templateID.value = previousTemplateID;applicationID.value = previousApplicationID};throw error }
    if(currentScope(scope)&&request===graphRevision)loadGraph(result.data.workflow_template,result.data.issues,scope)
  } catch(error) { if(!failedScope(error,scope))message.error(apiErrorMessage(error)) }
  finally { if(currentScope(scope)&&request===graphRevision){switching.value=false;loading.value=false} }
}

async function chooseWorkflow(id: string) {
  if (!scopeAllowed()||loadedContext.value!==scopeIdentity()||!id||id===workflowID.value||loading.value||switching.value||saving.value)return
  if(!editorApplication.value?.workflows?.some(item=>item.id===id))return
  const scope=captureScope()
  switching.value = true
  const previousWorkflowID = workflowID.value
  try {
    if (!(await settleDraftBeforeNavigation())||!currentScope(scope)) return
    loading.value = true
    workflowID.value = id
    await router.replace({ query: { application: applicationID.value, workflow: id } })
    if(!currentScope(scope))return
    await loadApplication(applicationID.value,id,scope)
  } catch(error) { if(!failedScope(error,scope)){workflowID.value=previousWorkflowID;message.error(apiErrorMessage(error))} }
  finally { if(currentScope(scope)){switching.value=false;loading.value=false} }
}

async function openCreatedTemplate(result: WorkflowTemplateResponse) {
  if(!scopeCan('workflow.create')||!presetOpen.value||presetContext!==scopeIdentity())return
  const scope=captureScope(),created=result.workflow_template
  const existingIndex=templates.value.findIndex(item=>item.id===created.id)
  if(existingIndex>=0)templates.value[existingIndex]=created;else templates.value.push(created)
  templateID.value=created.id;applicationID.value=''
  await router.replace({query:{template:created.id}})
  if(currentScope(scope))loadGraph(created,result.issues||[],scope)
}

async function openPresetSelector() {
  if(!scopeCan('workflow.create'))return
  const scope=captureScope()
  if(dirty.value&&!(await confirmDiscardChanges()))return
  if(currentScope(scope)&&canCreate.value){presetContext=scope.identity;presetOpen.value=true}
}

function payload(activate: boolean, taskID = '') {
  const graph = compileGraph()
  const result: Record<string, unknown> = {
    schema_version: 1,
    ...(!taskID ? { name: workflow.value?.name || '' } : {}),
    revision: workflow.value?.revision || 0,
    activate,
    save_only: !activate,
    ...(taskID ? { task_id: taskID } : {}),
    source: taskID ? cloneWorkflowValue(workflow.value?.source) : graph.source,
    stages: taskID ? graph.stages.map(stage => ({ ...stage, tasks: stage.tasks.filter(task => task.id === taskID) })) : graph.stages,
  }
  if (publicMode.value && !taskID) result.description = workflow.value?.description || ''
  return result
}

const domainTaskAllowed = computed(() => Boolean(applicationID.value && workflow.value?.id && auth.canAny(['application.read']) &&
  !operationResources.restricts()))
function domainDeployments(stageID: string): Array<DomainDeploymentChoice & { stageName: string }> {
  const index = stages.value.findIndex(stage => stage.id === stageID)
  if (index <= 0) return []
  return stages.value.slice(0,index).flatMap(stage => stage.tasks.flatMap(node => {
    if (node.disabled || node.type !== 'deploy') return []
    const plan = node.config.inline_deployment_plan || stageSourcePlan(node)
    if (!plan || !['docker','compose','compose_stack'].includes(plan.kind)) return []
    const target = plan.deployment_target
    const hostIDs = [...new Set(target?.host_ids?.length ? target.host_ids : target?.host_id ? [target.host_id] : [])]
    return [{id:node.id, name:node.name, stageName:stage.name, hostIDs, kind:plan.kind}]
  }))
}
const libraryDeployments = computed(() => domainDeployments(libraryStageID.value))
const domainTaskDeployments = computed(() => domainDeployments(selectedStage.value?.id || ''))
function domainTaskIssue(task: WorkflowNode) {
  const config = task.config.domain
  const stageID = stages.value.find(stage => stage.tasks.some(node => node.id===task.id))?.id
  const deployment = stageID && domainDeployments(stageID).find(node => node.id===config?.deploy_node_id)
  if (!deployment) return '请选择前序阶段已启用的 Docker 或 Compose 部署任务。'
  if (!config?.domain_id) return '请选择已开放注册的域名。'
  if (!/^[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?$/i.test(config.label || '')) return '请填写有效的子域名，限字母、数字和中间的短横线。'
  if ((deployment.hostIDs.length>1 || config.host_id) && !deployment.hostIDs.includes(config.host_id || '')) return '请选择该部署任务中的主机。'
  if (config.port != null && (!Number.isInteger(config.port) || config.port < 1 || config.port > 65535)) return '发布端口应为 1 至 65535 的整数。'
  return ''
}
function taskFormIssue(task: WorkflowNode) {
  if (task.type === 'register_domain' && !task.disabled) {
    const error = domainTaskIssue(task)
    return error ? { task,error,tab:'common' as const } : null
  }
  const plan = task.config.inline_build || buildPlans.value.find(plan => plan.id === task.config.build_plan_id)
  const targetError = task.type === 'build' && plan?.kind === 'dockerfile' ? dockerTargetError(task.config.target_stage ?? plan.target_stage) : ''
  const platformError = task.type === 'build' && plan?.kind === 'dockerfile' ? dockerBuildPlatformError(task.config.build_platform || plan.platform) : ''
  const imageError = task.type === 'build' && plan?.kind === 'script' ? buildRuntimeImageError(task.config.inline_build?.runtime_image ?? task.config.runtime_image) : ''
  if (task.type === 'deploy') {
    const base = deploymentPlans.value.find(plan => plan.id === task.config.deployment_plan_id)
    const deployment = task.config.inline_deployment_plan || (base && (task.config.deployment_override?.plan_snapshot?.kind || base.kind) === 'kubernetes' ? effectiveKubernetesPlan(base, task.config.deployment_override) : undefined)
    const cfg = deployment?.execution_config?.kubernetes
    if (deployment?.kind === 'kubernetes') {
      const target = deployment.deployment_target
      const defaultName = kubernetesResourceName(editorApplication.value?.name || '')
      const namespace = target?.namespace ?? defaultName
      const workloadName = target?.workload_name ?? defaultName
      // 公共流水线模板可以在绑定应用时再补齐部署目标。
      const namespaceError = namespace || !publicMode.value ? kubernetesDeploymentTargetNameError('namespace', namespace) : ''
      const workloadError = workloadName || !publicMode.value ? kubernetesDeploymentTargetNameError('workload_name', workloadName, Boolean(cfg)) : ''
      const nameError = namespaceError || workloadError
      if (nameError) return { task, error: nameError, tab: 'common' as const }
    }
    const runtimeError = cfg ? kubernetesDeploymentRuntimeError(cfg) : ''
    if (runtimeError) return { task, error: runtimeError, tab: 'common' as const }
  }
  const advancedError = targetError || platformError || imageError || environmentVariableErrors[task.id]
  const error = advancedError || buildFieldErrors[task.id]
  if (error) return { task, error, tab: advancedError ? 'advanced' as const : 'common' as const }
  return null
}

function firstEnvironmentVariableError(taskID = '') {
  for (const task of stages.value.flatMap(stage => stage.tasks)) {
    if (taskID && task.id !== taskID) continue
    const issue = taskFormIssue(task)
    if (issue) return issue
  }
  return null
}

function ensureEnvironmentVariablesValid(showMessage: boolean, taskID = '') {
  if (showMessage && pendingDeploymentSource.value && (!taskID || taskID === selectedNodeID.value)) {
    propertyTab.value = 'common'
    message.error(pendingDeploymentSource.value === 'inline' ? '请选择部署方式' : '请选择部署方案')
    return false
  }
  const invalid = firstEnvironmentVariableError(taskID)
  if (!invalid) return true
  if (showMessage) {
    selectNode(invalid.task.id)
    propertyTab.value = invalid.tab
    message.error(`${invalid.task.name}：${invalid.error}`)
  }
  return false
}

async function validateGraph() {
  if (!scopeCan('workflow.read') || !workflow.value || !draftReady(true) || !ensureEnvironmentVariablesValid(true)) return
  const scope=captureScope(),version=editVersion,id=workflow.value.id
  try {
    const result = publicMode.value
      ? await client.post<WorkflowTemplateResponse>('/workflow-templates/validate', payload(false),scopeOptions(scope))
      : await client.post<WorkflowResponse>(`/applications/${applicationID.value}/workflows/${workflowID.value}/validate`, payload(false),scopeOptions(scope))
    if(!currentScope(scope)||version!==editVersion||workflow.value?.id!==id)return
    issues.value = result.data.issues || []
    if (result.data.valid) message.success(canUpdate.value?'结构检查通过，可以启用这份流水线。':'结构检查通过。')
    else message.warning(`发现 ${issues.value.length} 个问题：${summarizeIssues(issues.value)}`)
  } catch (error) {
    if(!failedScope(error,scope))message.error(apiErrorMessage(error))
  }
}

async function save(activate: boolean, automatic = false, taskID = '', reusablePlanName = ''): Promise<boolean> {
  if (!scopeCan('workflow.update') || linkedDefinition.value || !workflow.value || saving.value || !draftReady(!automatic)) return false
  if (automatic && (activate || workflow.value.is_active || deploymentShortcutTaskID.value)) return false
  if (!ensureEnvironmentVariablesValid(!automatic, taskID)) {
    if (automatic) autoSaveFailed.value = true
    return false
  }
  const scope=captureScope(),isPublic=publicMode.value,requestTemplateID=templateID.value,requestApplicationID=applicationID.value,requestApplicationWorkflowID=workflowID.value
  const requestVersion = editVersion
  const requestWorkflowID = workflow.value.id
  const requestPayload = payload(activate, taskID)
  if (reusablePlanName) requestPayload.reusable_deployment_plan_name = reusablePlanName
  if (taskID) delete taskSaveErrors[taskID]
  const previousTemplateID = selectedTemplateID.value
  autoSaving.value = automatic
  saving.value = true
  window.clearTimeout(autoSaveTimer)
  let savedSuccessfully = false
  try {
    const result = isPublic
      ? await client.put<WorkflowTemplateResponse>(`/workflow-templates/${requestTemplateID}`, requestPayload,scopeOptions(scope))
      : await client.put<WorkflowResponse>(`/applications/${requestApplicationID}/workflows/${requestApplicationWorkflowID}`, requestPayload,scopeOptions(scope))
    if(!currentScope(scope)||!canUpdate.value)return false
    const saved = isPublic
      ? (result.data as WorkflowTemplateResponse).workflow_template
      : (result.data as WorkflowResponse).workflow
    if (saved.project_id && saved.project_id !== scope.projectID) throw new Error('流水线项目已变化，请重新读取')
    if (isPublic) {
      const templateIndex = templates.value.findIndex(item => item.id === saved.id)
      if (templateIndex >= 0) templates.value[templateIndex] = saved
    } else updateApplicationWorkflow(saved)
    if (taskID && workflow.value?.id === requestWorkflowID) {
      const name = workflow.value.name, description = workflow.value.description
      workflow.value = { ...saved, name, description }
      if (editVersion === requestVersion) {
        const savedTask = saved.stages.flatMap(stage => stage.tasks).find(task => task.id === taskID)
        if (savedTask) {
          for (const stage of stages.value) {
            const index = stage.tasks.findIndex(task => task.id === taskID)
            if (index >= 0) stage.tasks[index] = cloneWorkflowValue(savedTask)
          }
        }
      }
      dirty.value = draftDiffersFromSaved(saved)
      issues.value = result.data.issues || []
      autoSaveFailed.value = false
    } else if (automatic && workflow.value?.id === requestWorkflowID) {
      // 自动保存只同步持久化元数据，保留输入控件和尚未提交的新草稿。
      workflow.value = { ...saved, name: workflow.value.name, description: workflow.value.description }
      dirty.value = editVersion !== requestVersion
      if (!dirty.value) issues.value = result.data.issues || []
      autoSaveFailed.value = false
    } else if (editVersion === requestVersion && workflow.value?.id === requestWorkflowID) {
      loadGraph(saved, result.data.issues || [])
    } else if (workflow.value?.id === requestWorkflowID) {
      workflow.value = {
        ...workflow.value,
        revision: saved.revision,
        is_active: saved.is_active,
      }
      dirty.value = true
    }
    if (!automatic) {
      if (taskID) {
        if (reusablePlanName && !result.data.reusable_deployment_plan_id) {
          taskSaveErrors[taskID] = '任务已保存，快捷部署方案未创建，请确认后端已更新后重试。'
          message.error(taskSaveErrors[taskID])
          return false
        }
        message.success(reusablePlanName ? '任务和快捷部署方案已保存' : '任务已保存')
        if (reusablePlanName && canReadDeploymentPlan.value) {
          const pending = resourceRequests.get('deploymentPlans')
          if (pending) void pending.then(() => loadEditorResource('deploymentPlans', scope))
          else void loadEditorResource('deploymentPlans', scope)
        }
      } else if (!isPublic && previousTemplateID && !saved.workflow_template_id) {
        message.success('已另存为新流水线，仅关联当前应用。')
      } else {
        message.success(activate ? '流水线已启用，新运行将按当前阶段顺序执行。' : '流水线已保存')
      }
    }
    savedSuccessfully = true
    return true
  } catch (error) {
    const errorData = (error as { response?: { data?: { code?: string; issues?: WorkflowIssue[] } } }).response?.data
    if(!currentScope(scope) || errorData?.code !== 'deployment_shortcut_permission_denied' && failedScope(error,scope))return false
    const responseIssues = errorData?.issues
    if (responseIssues?.length) {
      if (editVersion === requestVersion && workflow.value?.id === requestWorkflowID) issues.value = responseIssues
      if (!automatic) {
        const nodeIssue = responseIssues.find(item => item.node_id)
        if (nodeIssue?.node_id) selectNode(nodeIssue.node_id)
        else {
          const stageIssue = responseIssues.find(item => item.stage_id)
          if (stageIssue?.stage_id) selectStage(stageIssue.stage_id)
        }
      }
      message.error(`${activate ? '无法启用' : '无法保存'}：${summarizeIssues(responseIssues)}`)
    } else {
      if (taskID) taskSaveErrors[taskID] = apiErrorMessage(error)
      message.error(apiErrorMessage(error))
    }
    if (automatic) autoSaveFailed.value = true
    return false
  } finally {
    if(currentScope(scope)){
      saving.value=false;autoSaving.value=false
      // 失败保留草稿，等再次编辑或手动保存；只有成功期间的新输入才继续防抖保存。
      if(savedSuccessfully&&dirty.value&&!taskID)scheduleAutoSave()
    }
  }
}

function draftDiffersFromSaved(saved: Workflow) {
  const source = cloneWorkflowValue(saved.source)
  if (!source.config.tag_pattern && !source.config.events?.includes('tag')) source.config.tag_pattern = DEFAULT_TAG_PATTERN
  const signature = (value: unknown) => JSON.stringify(value, (_key, item) => {
    if (!item || typeof item !== 'object' || Array.isArray(item)) return item
    return Object.fromEntries(Object.entries(item).filter(([key, value]) => !(key === 'disabled' && value === false)).sort(([a], [b]) => a.localeCompare(b)))
  })
  return signature({ name: workflow.value?.name, description: workflow.value?.description || '', ...compileGraph() }) !==
    signature({ name: saved.name, description: saved.description || '', ...compileGraph([source], saved.stages) })
}

function requestTaskSave() {
  if (saving.value || deploymentShortcutTaskID.value || !canUpdate.value) return
  const task = selectedTask.value
  if (!task) {
    requestSave()
    return
  }
  if (task.type !== 'deploy' || deploymentSource(task) !== 'inline' || !task.config.inline_deployment_plan) {
    void save(false, false, task.id)
    return
  }
  if (!draftReady(true) || !ensureEnvironmentVariablesValid(true, task.id)) return
  window.clearTimeout(autoSaveTimer)
  delete taskSaveErrors[task.id]
  deploymentShortcutName.value = task.name.trim()
  deploymentShortcutTaskID.value = task.id
}

function closeDeploymentShortcut() {
  if (deploymentShortcutChoice.value) return
  deploymentShortcutTaskID.value = ''
  deploymentShortcutName.value = ''
}

async function confirmDeploymentShortcut(choice: 'reusable' | 'task') {
  const taskID = deploymentShortcutTaskID.value
  const planName = choice === 'reusable' ? deploymentShortcutName.value.trim() : ''
  if (!canUpdate.value || saving.value || deploymentShortcutChoice.value || !taskID || selectedTask.value?.id !== taskID ||
    deploymentSource(selectedTask.value) !== 'inline' || !selectedTask.value.config.inline_deployment_plan || choice === 'reusable' && (!canCreateDeploymentPlan.value || !planName)) return
  const scope = captureScope()
  deploymentShortcutChoice.value = choice
  try {
    if (await save(false, false, taskID, planName) && currentScope(scope)) {
      deploymentShortcutTaskID.value = ''
      deploymentShortcutName.value = ''
    }
  } finally {
    if (currentScope(scope)) deploymentShortcutChoice.value = ''
  }
}

watch(selectedNodeID, closeDeploymentShortcut, { flush: 'sync' })

function focusFirstTaskIssue() {
  const task = stages.value.flatMap(stage => stage.tasks).find(task => taskIssuesByID.value[task.id]?.length)
  if (task) selectNode(task.id)
}

function requestSave() {
  if(!scopeCan('workflow.update')||linkedDefinition.value||saving.value||deploymentShortcutTaskID.value)return
  if (!workflow.value?.is_active) {
    void save(false)
    return
  }
  saveConfirmOpen.value = true
}

async function confirmSaveUpdate() {
  if (!saveConfirmOpen.value||!scopeCan('workflow.update')||saveConfirmSubmitting.value) return
  const scope=captureScope()
  saveConfirmSubmitting.value = true
  try {
    if (await save(false)&&currentScope(scope)) saveConfirmOpen.value = false
  } finally {
    if(currentScope(scope))saveConfirmSubmitting.value = false
  }
}

function updateWorkflowMeta() {
  markDirty()
}

function replaceNode(id: string, update: Partial<WorkflowNode>, config?: Partial<WorkflowNodeConfig>) {
  if (!scopeCan('workflow.update') || !canEdit.value) return
  const sourceIndex = sources.value.findIndex(item => item.id === id)
  if (sourceIndex >= 0) {
    const current = sources.value[sourceIndex]
    sources.value[sourceIndex] = { ...current, ...update, config: config ? { ...current.config, ...config } : current.config }
  } else {
    for (const stage of stages.value) {
      const taskIndex = stage.tasks.findIndex(item => item.id === id)
      if (taskIndex < 0) continue
      const current = stage.tasks[taskIndex]
      stage.tasks[taskIndex] = { ...current, ...update, config: config ? { ...current.config, ...config } : current.config }
      break
    }
  }
  markDirty()
}

function updateSelectedNode(update: Partial<WorkflowNode>, config?: Partial<WorkflowNodeConfig>) {
  if (!selectedNode.value) return
  replaceNode(selectedNode.value.id, update, config)
}

function updateSelectedBuildTarget(value: string) {
  const node = selectedNode.value
  if (!canEdit.value || node?.type !== 'build' || selectedBuildPlan.value?.kind !== 'dockerfile') return
  updateSelectedNode({}, { target_stage: value })
}

function updateSelectedBuildPlatform(value: string) {
  if (!canEdit.value || selectedNode.value?.type !== 'build' || selectedBuildPlan.value?.kind !== 'dockerfile') return
  updateSelectedNode({}, { build_platform: value })
}

function updateSelectedBuildRuntimeImage(value: string) {
  const node = selectedNode.value
  if (!canEdit.value || node?.type !== 'build' || selectedBuildPlan.value?.kind !== 'script') return
  const inline = node.config.inline_build
  if (inline && inline.runtime_image === value) return
  updateSelectedNode({}, {
    inline_build: inline ? { ...inline, runtime_image: value } : undefined,
    runtime_image: inline ? undefined : value || undefined,
    toolchain_language: undefined,
    toolchain_version: undefined,
  })
}

function appendNotificationRule(
  channelID: string,
  template: { title?: string, message?: string } = {},
) {
  const node = selectedNode.value
  if (!canEdit.value || !node) return
  const rules = node.config.notifications || []
  if (rules.length >= 10) {
    message.warning('每个任务最多配置 10 条通知规则。')
    return
  }
  const ruleID = uid('notification')
  updateSelectedNode({}, {
    notifications: [...rules, {
      id: ruleID, channel_id: channelID,
      on_success: node.type === 'trigger', on_failure: node.type !== 'trigger',
      title: template.title ?? defaultNotificationTitle,
      message: template.message ?? defaultNotificationMessage,
    }],
  })
  notificationTemplateTargets[ruleID] = 'message'
}

function addNotificationRule() {
  const channelID = activeNotificationChannels.value[0]?.id
  if (!channelID) {
    message.warning(canReadNotificationChannels.value ? '请先创建并启用一个通知渠道。' : '当前账号没有读取通知渠道的权限。')
    return
  }
  appendNotificationRule(channelID)
}

function updateNotificationRule(ruleID: string, update: Partial<WorkflowNotificationRule>) {
  const node = selectedNode.value
  if (!canEdit.value || !node) return
  const changes = node.type === 'trigger' ? { ...update, on_success: true, on_failure: false } : update
  updateSelectedNode({}, {
    notifications: (node.config.notifications || []).map(rule =>
      rule.id === ruleID ? { ...rule, ...changes } : rule),
  })
}

function removeNotificationRule(ruleID: string) {
  if (!canEdit.value || !selectedNode.value) return
  updateSelectedNode({}, {
    notifications: (selectedNode.value.config.notifications || []).filter(rule => rule.id !== ruleID),
  })
  delete notificationTemplateTargets[ruleID]
}

function selectNotificationTemplateField(ruleID: string, field: NotificationTemplateField) {
  notificationTemplateTargets[ruleID] = field
}

function insertNotificationVariable(rule: WorkflowNotificationRule, variable: string) {
  if (!scopeCan('workflow.update') || !canEdit.value) return
  const field = notificationTemplateTargets[rule.id] || 'message'
  const current = rule[field] || ''
  const separator = current && !current.endsWith(' ') && !current.endsWith('\n')
    ? field === 'message' ? '\n' : ' '
    : ''
  updateNotificationRule(rule.id, { [field]: `${current}${separator}${variable}` })
}

function insertNotificationChannelVariable(variable: string) {
  const field = notificationChannelTemplateTarget.value
  const current = notificationChannelForm[field]
  const separator = current && !current.endsWith(' ') && !current.endsWith('\n')
    ? field === 'message' ? '\n' : ' '
    : ''
  notificationChannelForm[field] = `${current}${separator}${variable}`
}

let notificationTarget: { nodeID: string; ruleID?: string } | undefined
function openNotificationChannelModal(rule?: WorkflowNotificationRule) {
  if (!selectedNode.value || !scopeCan('workflow.update') || !canCreateNotificationChannels.value || !canEdit.value) return
  notificationChannelForm.name = ''
  notificationChannelForm.endpoint = ''
  notificationChannelForm.token = ''
  notificationChannelForm.allow_http = false
  notificationTarget = { nodeID: selectedNode.value.id, ruleID: rule?.id }
  notificationChannelForm.title = rule?.title || defaultNotificationTitle
  notificationChannelForm.message = rule?.message || defaultNotificationMessage
  notificationChannelTemplateTarget.value = 'message'
  notificationChannelModalOpen.value = true
}

async function createNotificationChannel() {
  const target = notificationTarget
  if (!target || !notificationChannelModalOpen.value || notificationChannelSubmitting.value || !scopeCan('workflow.update') || !canCreateNotificationChannels.value || !canEdit.value) return
  const scope = captureScope()
  const name = notificationChannelForm.name.trim()
  const endpoint = notificationChannelForm.endpoint.trim()
  const title = notificationChannelForm.title.trim()
  const content = notificationChannelForm.message.trim()
  if (!name || !endpoint || !title || !content) {
    message.warning('请填写渠道名称、Webhook 地址、通知标题和通知内容。')
    return
  }
  notificationChannelSubmitting.value = true
  try {
    const result = await client.post<{ channel: NotificationChannel }>('/notification-channels', {
      name,
      type: 'webhook',
      endpoint,
      token: notificationChannelForm.token.trim() || undefined,
      allow_http: notificationChannelForm.allow_http,
    },scopeOptions(scope))
    if(!currentScope(scope)||!canCreateNotificationChannels.value)return
    notificationChannelForm.token=''
    projectNotificationChannels.value = [...projectNotificationChannels.value, result.data.channel]
    notificationChannelModalOpen.value = false
    const node = selectedNode.value
    if (node?.id === target.nodeID && canEdit.value) {
      if (target.ruleID && node.config.notifications?.some(rule => rule.id === target.ruleID)) {
        updateNotificationRule(target.ruleID, { channel_id: result.data.channel.id, title, message: content })
      } else if (!target.ruleID && (node.config.notifications?.length || 0) < 10) {
        appendNotificationRule(result.data.channel.id, { title, message: content })
        message.success('通知渠道已创建，通知模板已添加到当前任务。')
        return
      }
    }
    message.success('通知渠道已创建。')
  } catch (error) {
    if(!failedScope(error,scope))message.error(apiErrorMessage(error))
  } finally {
    if(currentScope(scope))notificationChannelSubmitting.value = false
  }
}

async function testNotificationChannel(channelID: string) {
  if (!channelID||!canTestNotificationChannels.value||!notificationChannels.value.some(item=>item.id===channelID&&item.is_active)) return
  const scope=captureScope()
  try {
    await client.post(`/notification-channels/${encodeURIComponent(channelID)}/test`,undefined,scopeOptions(scope))
    if(!currentScope(scope)||!canTestNotificationChannels.value)return
    message.success('测试通知已进入发送队列。')
  } catch (error) {
    if(!failedScope(error,scope))message.error(apiErrorMessage(error))
  }
}

function canLeaveDeploymentDraft(){
 const node=selectedNode.value,error=node?.type==='deploy'?buildFieldErrors[node.id]:''
 if(error){message.error(error);return false}
 return true
}
function deploymentFieldError(error:string){const node=selectedNode.value;if(node?.type!=='deploy')return;buildFieldErrors[node.id]=error;if(error)markDirty()}
function deploymentValidationChanged(nodeID:string,messages:string[]){
 if(!scopeAllowed()||loadedContext.value!==scopeIdentity()||!stages.value.some(stage=>stage.tasks.some(task=>task.id===nodeID&&task.type==='deploy')))return
 if(messages.length)deploymentValidationIssues[nodeID]=[...new Set(messages)]
 else delete deploymentValidationIssues[nodeID]
}
function selectNode(id: string) {
  if(id!==selectedNodeID.value&&!canLeaveDeploymentDraft())return
  selectedNodeID.value = id
  selectedStageID.value = ''
  propertyTab.value = 'common'
  panelMode.value = 'properties'
}

function addStage(afterIndex = stages.value.length - 1) {
  if (!scopeCan('workflow.update') || !canEdit.value) return
  const stage: PipelineStageDraft = { id: uid('stage'), name: '未命名阶段', tasks: [] }
  stages.value.splice(Math.max(0, afterIndex + 1), 0, stage)
  selectStage(stage.id)
  markDirty()
}

function updateStageName(stage: PipelineStageDraft, value: string) {
  if (!scopeCan('workflow.update') || !canEdit.value) return
  stage.name = value
  markDirty()
}

function confirmRemoval(title: string, content: string, action: () => void, okText = '删除') {
  if (stageRemovalDialog) return
  const scope = captureScope(), workflowID = workflow.value?.id
  stageRemovalDialog = Modal.confirm({
    title, content, okText, cancelText: '取消', okType: 'danger',
    afterClose() { if (currentScope(scope)) stageRemovalDialog = undefined },
    onOk() {
      if (!currentScope(scope) || !canEdit.value || workflow.value?.id !== workflowID) return
      action()
    },
  })
}

function removeStage(stage: PipelineStageDraft) {
  if (!canEdit.value || !stages.value.includes(stage)) return
  const impact = stage.tasks.some(task => task.type === 'register_domain') ? '保存后将释放这些任务注册的域名和网关路由。' : ''
  confirmRemoval(`删除阶段“${stage.name}”？`, `阶段中的 ${stage.tasks.length} 个任务也会一并移除。${impact}`, () => {
    if (!stages.value.includes(stage)) return
    if (selectedStage.value?.id === stage.id) selectedNodeID.value = ''
    stages.value = stages.value.filter(item => item.id !== stage.id)
    if (selectedStageID.value === stage.id) selectedStageID.value = ''
    if (libraryStageID.value === stage.id) libraryStageID.value = stages.value[0]?.id || ''
    panelMode.value = 'closed'
    markDirty()
  })
}

function selectStage(stageID: string) {
  if(!canLeaveDeploymentDraft())return
  selectedNodeID.value = ''
  selectedStageID.value = stageID
  panelMode.value = 'stage'
}

function closePanel() {
  if(!canLeaveDeploymentDraft())return
  propertyTab.value = 'common'
  panelMode.value = 'closed'
  changingDeploymentPlanNodeID.value = ''
}

function clearBoardSelection() {
  if(!canLeaveDeploymentDraft())return
  selectedNodeID.value = ''
  selectedStageID.value = ''
  closePanel()
}

function handleBoardClick(event: MouseEvent) {
  const target = event.target
  if (!(target instanceof Element)) return
  if (target.closest('button, a, input, textarea, select, [role="button"], [role="combobox"]')) return
  clearBoardSelection()
}

function cancelParallelTaskCreation() {
  if (libraryIntent.value !== 'parallel') return
  clearBoardSelection()
}

function openTaskLibrary(stageID?: string, intent: 'initial' | 'parallel' = 'parallel') {
  if (stageID) libraryStageID.value = stageID
  else if (!stages.value.some(stage => stage.id === libraryStageID.value)) libraryStageID.value = stages.value.at(-1)?.id || ''
  libraryIntent.value = intent
  const targetStage = stages.value.find(stage => stage.id === libraryStageID.value)
  const keepSelectedTask = intent === 'parallel'
    && Boolean(targetStage?.tasks.some(task => task.id === selectedNodeID.value))
  if (!keepSelectedTask) selectedNodeID.value = ''
  selectedStageID.value = ''
  panelMode.value = 'library'
  taskSearch.value = ''
  activeTaskCategory.value = '全部'
}

function addTask(definition: TaskDefinition) {
  if (!scopeCan('workflow.update') || !canEdit.value) return
  if (definition.type==='register_domain' && (!domainTaskAllowed.value || !libraryDeployments.value.length)) return
  let stage = stages.value.find(item => item.id === libraryStageID.value)
  if (!stage) {
    stage = { id: uid('stage'), name: '未命名阶段', tasks: [] }
    stages.value.push(stage)
    libraryStageID.value = stage.id
  }
  const task = createTaskNode(definition.type, definition)
  if (task.config.domain && libraryDeployments.value.length===1) task.config.domain.deploy_node_id=libraryDeployments.value[0].id
  stage.tasks.push(task)
  selectNode(task.id)
  markDirty()
}

function stageCanvasWidth(stage: PipelineStageDraft) {
  return stage.tasks.length ? 360 : 300
}

function stageHasSelectedTask(stage: PipelineStageDraft) {
  return stage.tasks.some(task => task.id === selectedNodeID.value)
}

function removeTask(id: string) {
  if (!scopeCan('workflow.update') || !canEdit.value) return
  const stage = stages.value.find(item => item.tasks.some(task => task.id === id))
  const task = stage?.tasks.find(item => item.id === id)
  if (!stage || !task) return
  const remove = () => {
    if (!stages.value.includes(stage) || !stage.tasks.includes(task)) return
    stage.tasks = stage.tasks.filter(item => item.id !== id)
    delete environmentVariableTexts[id]
    delete environmentVariableErrors[id]
    selectedNodeID.value = ''
    panelMode.value = 'closed'
    markDirty()
  }
  if (task.type === 'register_domain') {
    confirmRemoval(`删除任务“${task.name}”？`, '保存后将释放该任务注册的域名和网关路由。要保留域名，请关闭任务。', remove)
  } else remove()
}

function applyTemplate(compact: boolean) {
  if (!scopeCan('workflow.update') || !canEdit.value) return
  if (stages.value.some(stage => stage.tasks.some(task => task.type === 'register_domain'))) {
    confirmRemoval('用模板替换当前流程？', '保存后将移除现有任务，释放这些任务注册的域名和网关路由。', () => replaceWithTemplate(compact), '替换')
  } else replaceWithTemplate(compact)
}

function replaceWithTemplate(compact: boolean) {
  const draft = defaultDraft()
  if (!compact) {
    const approvalStageID = uid('stage')
    const approval = createTaskNode('approval')
    draft.stages.splice(1, 0, { id: approvalStageID, name: '审核', tasks: [approval] })
  }
  sources.value = draft.sources
  stages.value = draft.stages
  selectedNodeID.value = ''
  selectedStageID.value = ''
  panelMode.value = 'closed'
  libraryStageID.value = stages.value[0]?.id || ''
  issues.value = []
  markDirty()
}

function toggleEvent(eventName: string, checked: boolean) {
  const events = selectedNode.value?.config.events || []
  updateSelectedNode({}, { events: checked ? [...new Set([...events, eventName])] : events.filter(item => item !== eventName) })
}

function togglePRAction(action: string, checked: boolean) {
  const actions = selectedNode.value?.config.pr_actions || []
  updateSelectedNode({}, { pr_actions: checked ? [...new Set([...actions, action])] : actions.filter(item => item !== action) })
}

function triggerUsesBranch(events?: string[]) {
  return Boolean(events?.includes('push'))
}

function triggerEventSummary(events?: string[]) {
  const labels: Record<string, string> = { push: '分支变更', pr: 'PR / MR', tag: 'Tag', manual: '手动发布' }
  return events?.map(event => labels[event] || event).join('、') || '未选择启动方式'
}

function triggerVersionSummary(node: WorkflowNode) {
  if (triggerUsesBranch(node.config.events)) return node.config.branch || '未配置分支'
  if (node.config.events?.includes('pr')) return `PR → ${node.config.pr_target_pattern || '*'}`
  if (node.config.events?.includes('manual')) return '运行时选择分支或 Tag'
  return '仅监听 Tag'
}

function priorBuildTasks(taskID:string){const result:WorkflowNode[]=[];for(const stage of stages.value){if(stage.tasks.some(node=>node.id===taskID))break;result.push(...stage.tasks.filter(node=>node.type==='build'))}return result}
function priorBuildTaskLabels(taskID:string){
 const labels:Record<string,string>={}
 for(const [stageIndex,stage] of stages.value.entries()){
  if(stage.tasks.some(node=>node.id===taskID))break
  stage.tasks.forEach((node,index)=>{if(node.type==='build')labels[node.id]=`${node.name}（阶段 ${stageIndex+1} ${stage.name}，任务 ${index+1}）`})
 }
 return labels
}
function taskSummary(node: WorkflowNode) {
  if (node.type === 'build') {
    const plan = node.config.inline_build || buildPlans.value.find(item => item.id === node.config.build_plan_id)
    if(node.config.inline_build)return plan?.kind==='dockerfile'?`使用 ${plan.dockerfile_path||'Dockerfile'} 构建，上下文为 ${plan.context_path||'.'}`:'自定义构建'
    const summary = `构建方案：${plan?.name || (node.config.build_plan_id ? resourceReferenceLabel('buildPlans', '原方案不可用') : '未选择')}`
    if (!node.config.toolchain_language || !node.config.toolchain_version) return summary
    return `${summary}；版本：${toolchainName(node.config.toolchain_language)} ${node.config.toolchain_version}`
  }
  if (node.type === 'shell') {
    if (node.config.toolchain_language && node.config.toolchain_version) {
      return `版本：${toolchainName(node.config.toolchain_language)} ${node.config.toolchain_version}`
    }
    return `运行镜像：${node.config.runtime_image || DEFAULT_RUNTIME_IMAGE}`
  }
  if (node.type === 'register_domain') {
    const deployment = allNodes.value.find(item => item.id === node.config.domain?.deploy_node_id)
    const prefix = node.config.domain?.label
    if (deployment?.name && prefix) return `为 ${deployment.name} 注册子域 ${prefix}`
    return prefix || deployment?.name || taskMeta.register_domain.hint
  }
  if (node.type === 'deploy') {
    if (!node.config.deployment_plan_id && node.config.inline_deployment_plan) return deploymentKindNames[node.config.inline_deployment_plan.kind]
    const plan = canReadDeploymentPlan.value ? stageSourcePlan(node) : undefined
    return `部署方案：${plan?.name || (node.config.deployment_plan_id ? resourceReferenceLabel('deploymentPlans', '原方案不可用') : '未选择')}`
  }
  return node.config.description || taskMeta[node.type as TaskNodeType]?.hint || ''
}

function deploymentPlanOptions(taskID: string) {
  const items=canReadDeploymentPlan.value?compatibleDeploymentPlans(taskID):[]
  const selectableIDs=new Set(items.map(item=>item.id))
  const currentNode=allNodes.value.find(node=>node.id===taskID)
  const currentID=currentNode?.config.deployment_plan_id
  const current=currentID&&canReadDeploymentPlan.value?deploymentPlans.value.find(plan=>plan.id===currentID):undefined
  if(current&&!items.some(item=>item.id===current.id))items.unshift(current)
  const options=items.map(item => ({
    value: item.id,
    label: item.id===currentID?currentNode?.config.deployment_override?.plan_snapshot?.name||item.name:item.name,
    platform: deploymentKindNames[item.kind],
    detail: !item.deployment_target_id && !item.deployment_target && item.kind !== 'kubernetes' ? '套用后选择执行目标' : '',
    disabled: !selectableIDs.has(item.id)||!canSelectApplicationPlan('deployment_plans',item.id),
  }))
  if(currentID&&!current)options.unshift({value:currentID,label:canReadDeploymentPlan.value?resourceReferenceLabel('deploymentPlans','原部署方案不可用'):'无权查看原部署方案',platform:'',detail:'',disabled:true})
  return options
}

function toolchainName(language?: string) {
  if (language === 'go') return 'Go'
  if (language === 'nodejs') return 'Node.js'
  if (language === 'python') return 'Python'
  return language || ''
}

function toolchainBuildArgument(language?: string) {
  if (language === 'go') return 'GO_VERSION'
  if (language === 'nodejs') return 'NODE_VERSION'
  if (language === 'python') return 'PYTHON_VERSION'
  return ''
}

function deploymentPlanAcceptsBuild(plan: Pick<DeploymentPlan, 'kind'>, buildPlan?: PipelineBuildPlan) {
  if (plan.kind === 'kubernetes') return true
  if (!buildPlan) return false
  if (plan.kind === 'script') return buildPlan.kind === 'script'
  if (buildPlan.kind !== 'dockerfile') return false
  return true
}

function buildPlanBeforeTask(taskID: string) {
  let current: PipelineBuildPlan | undefined
  for (const task of stages.value.flatMap(stage => stage.tasks)) {
    if (task.id === taskID) return current
    if (task.type === 'build') current = task.config.inline_build || activeBuildPlans.value.find(item => item.id === task.config.build_plan_id)
  }
  return current
}

function hasBuildTaskBeforeTask(taskID: string) {
  for (const task of stages.value.flatMap(stage => stage.tasks)) {
    if (task.id === taskID) return false
    if (task.type === 'build') return true
  }
  return false
}

function compatibleDeploymentPlans(taskID: string) {
  const buildPlan = buildPlanBeforeTask(taskID)
  return activeDeploymentPlans.value.filter(item => item.kind !== 'kubernetes' || deploymentPlanAcceptsBuild(item, buildPlan))
}


function formatEnvironmentVariables(value?: Record<string, string>) {
  return Object.entries(value || {}).map(([key, item]) => `${key}=${item}`).join('\n')
}

function parseEnvironmentVariables(value: string) {
  const result: Record<string, string> = {}
  const reserved = reservedPipelineEnvironmentNames.value
  const lines = value.split(/\r?\n/)
  for (let index = 0; index < lines.length; index += 1) {
    const line = lines[index]
    const normalized = line.trim()
    if (!normalized || normalized.startsWith('#')) continue
    const separator = normalized.indexOf('=')
    if (separator <= 0) return { values: result, error: `第 ${index + 1} 行格式无效，请使用 KEY=value` }
    const key = normalized.slice(0, separator).trim()
    const item = normalized.slice(separator + 1)
    if (!/^[A-Za-z_][A-Za-z0-9_]{0,127}$/.test(key)) return { values: result, error: `第 ${index + 1} 行的环境变量名无效` }
    if (reserved.has(key)) return { values: result, error: `第 ${index + 1} 行使用了系统保留变量 ${key}` }
    if (Object.hasOwn(result, key)) return { values: result, error: `第 ${index + 1} 行的环境变量 ${key} 重复` }
    if (item.includes('\0') || item.length > 16 * 1024) return { values: result, error: `第 ${index + 1} 行的环境变量值无效或过长` }
    result[key] = item
  }
  if (Object.keys(result).length > 100) return { values: result, error: '环境变量最多配置 100 项' }
  return { values: result, error: '' }
}

function updateEnvironmentVariables(value: string) {
  if (!canEdit.value || !builtinVariableCatalogReady.value || !selectedTask.value || selectedTask.value.type !== 'shell') return
  const taskID = selectedTask.value.id
  environmentVariableTexts[taskID] = value
  const parsed = parseEnvironmentVariables(value)
  if (parsed.error) {
    environmentVariableErrors[taskID] = parsed.error
    markDirty()
    return
  }
  delete environmentVariableErrors[taskID]
  updateSelectedNode({}, { environment_variables: parsed.values })
}

function buildSource(node:WorkflowNode){return node.config.inline_build?'inline':node.config.build_plan_id?'plan':buildSourceDrafts.get(node.id)||'inline'}
function changeBuildSource(value:'inline'|'plan'){
 const node=selectedNode.value
 if(!node||node.type!=='build'||!canEdit.value||buildSource(node)===value)return
 const {inline_build,build_outputs,cache,build_plan_id,runtime_image,toolchain_language,toolchain_version}=node.config
 const runtime={runtime_image,toolchain_language,toolchain_version}
 if(inline_build)inlineBuildDrafts.set(node.id,cloneWorkflowValue({inline_build,build_outputs,cache,...runtime}))
 if(build_plan_id)libraryBuildDrafts.set(node.id,{build_plan_id,...runtime})
 buildSourceDrafts.set(node.id,value);changingBuildPlanNodeID.value='';delete buildFieldErrors[node.id]
 const kind=selectedBuildPlan.value?.kind||'dockerfile'
 const draft=inlineBuildDrafts.get(node.id)||{inline_build:{id:'',name:node.name,kind,script:kind==='script'?'set -eu\n# 在这里填写构建命令\n':undefined,runtime_image:kind==='script'?DEFAULT_RUNTIME_IMAGE:undefined,dockerfile_path:'Dockerfile',context_path:'.',pull:false,cache_enabled:true,timeout_seconds:1800,is_active:true}}
 updateSelectedNode({},{inline_build:undefined,build_outputs:undefined,cache:undefined,build_plan_id:undefined,runtime_image:undefined,toolchain_language:undefined,toolchain_version:undefined,...(value==='inline'?draft:libraryBuildDrafts.get(node.id))})
}
function changeLibraryBuildPlan(value:string){
 const node=selectedNode.value
 if(!node||node.type!=='build'||!canEdit.value||!canReadBuildPlan.value||buildSource(node)!=='plan'||node.config.build_plan_id===value)return
 if(node.config.build_plan_id&&changingBuildPlanNodeID.value!==node.id)return
 if(!activeBuildPlans.value.some(plan=>plan.id===value)||!canSelectApplicationPlan('build_plans',value))return
 const draft={build_plan_id:value,runtime_image:undefined,toolchain_language:undefined,toolchain_version:undefined}
 libraryBuildDrafts.set(node.id,draft);changingBuildPlanNodeID.value=''
 updateSelectedNode({},{...draft,inline_build:undefined})
}
function unlockBuildPlanSelection(){if(canEdit.value&&canReadBuildPlan.value&&selectedNode.value?.type==='build')changingBuildPlanNodeID.value=selectedNode.value.id}
function modifyLinkedBuildPlan(){if(canModifyBuildPlan.value)void router.push({path:'/build-plans',query:{plan:selectedLibraryBuildPlan.value!.id,edit:'1',return_to:route.fullPath}})}
watch(()=>[selectedNodeID.value,scopeIdentity(),canEdit.value],()=>{changingBuildPlanNodeID.value=''})
watch(scopeIdentity,()=>{inlineBuildDrafts.clear();libraryBuildDrafts.clear();buildSourceDrafts.clear();Object.keys(buildFieldErrors).forEach(key=>delete buildFieldErrors[key])})

async function selectCreatedPlan(key: 'buildPlans'|'deploymentPlans', item: CreatedResource) {
  const scope = captureScope(), node = selectedNode.value
  if (!node || !canEdit.value || item.project_id !== scope.projectID) return
  const field = key === 'buildPlans' ? 'build_plan_id' : 'deployment_plan_id'
  const previous = node.config[field]
  await loadEditorResource(key, scope)
  if (!currentScope(scope) || !canEdit.value || selectedNode.value?.id !== node.id || selectedNode.value.config[field] !== previous) return
  if (key === 'buildPlans') changeLibraryBuildPlan(item.id)
  else changeLibraryDeploymentPlan(item.id)
  if (selectedNode.value?.config[field] !== item.id) message.info('方案已创建，当前任务无法选用，请检查方案类型和适用范围。')
}

function deploymentSource(node: WorkflowNode) {
  if (node.id === selectedNodeID.value && pendingDeploymentSource.value) return pendingDeploymentSource.value
  return node.config.deployment_plan_id ? 'plan' : node.config.inline_deployment_plan ? 'inline' : node.config.deployment_source || 'inline'
}
function inlineDeploymentKinds(taskID: string) {
  const build = buildPlanBeforeTask(taskID)
  return (['script', 'docker', 'compose_stack', 'kubernetes', 'compose'] as DeploymentPlanKind[])
    .filter(kind => kind !== 'kubernetes' || deploymentPlanAcceptsBuild({ kind }, build))
}
function inlineDeploymentDraft(value: WorkflowDeploymentPlan): InlineDeploymentDraft {
  const plan = cloneWorkflowValue(value)
  // 方案库将文件来源放在执行参数中，流水线任务则直接保存在节点配置上。
  const compose_source = plan.kind === 'compose_stack' ? plan.execution_config?.compose_source : undefined
  if (compose_source) delete plan.execution_config?.compose_source
  return { inline_deployment_plan: plan, compose_source }
}
function rememberDeploymentDraft(node: WorkflowNode) {
  const { deployment_plan_id, deployment_override, inline_deployment_plan, compose_source, runtime_services } = node.config
  if (!deployment_plan_id && !inline_deployment_plan) return
  if (deployment_plan_id) lastDeploymentPlans.set(node.id, deployment_plan_id)
  deploymentDrafts.set(node.id + '/' + (deployment_plan_id || ''), cloneWorkflowValue({
    ...deploymentExecution(node.config), deployment_override, inline_deployment_plan, compose_source, runtime_services,
  }))
}
function applyDeploymentDraft(planID: string | undefined, draft: Partial<WorkflowNodeConfig>) {
  pendingDeploymentSource.value = undefined
  changingDeploymentPlanNodeID.value = ''
  delete deploymentValidationIssues[selectedNodeID.value]
  updateSelectedNode({}, {
    ...clearTaskDeploymentExecution(), deployment_override: undefined, inline_deployment_plan: undefined,
    compose_source: undefined, runtime_services: undefined, ...cloneWorkflowValue(draft),
    deployment_source: planID ? 'plan' : 'inline', deployment_plan_id: planID,
  })
}
function startInlineDeployment(kind: DeploymentPlanKind) {
  const node = selectedNode.value
  if (!node || node.type !== 'deploy' || !canEdit.value || deploymentSource(node) !== 'inline') return
  if (node.config.inline_deployment_plan && !pendingDeploymentSource.value) return
  if (kind === 'compose' || !inlineDeploymentKinds(node.id).includes(kind) || !canLeaveDeploymentDraft()) return
  applyDeploymentDraft(undefined, createDeploymentConfig(kind, node.name.trim() || deploymentKindNames[kind]))
}
function changeDeploymentSource(value: 'inline' | 'plan') {
  const node = selectedNode.value
  if (!node || node.type !== 'deploy' || !canEdit.value || deploymentSource(node) === value || !canLeaveDeploymentDraft()) return
  changingDeploymentPlanNodeID.value = ''
  if (pendingDeploymentSource.value) {
    pendingDeploymentSource.value = undefined
    return
  }
  rememberDeploymentDraft(node)
  const planID = value === 'plan' ? lastDeploymentPlans.get(node.id) : undefined
  const draft = value === 'inline' || planID ? deploymentDrafts.get(node.id + '/' + (planID || '')) : undefined
  if (draft) {
    applyDeploymentDraft(planID, draft)
    return
  }
  if (value === 'inline' && selectedLibraryDeploymentPlan.value) {
    // 第一次从已保存的方案转为自定义时，以任务实际参数为起点，解除库关联。
    const base = selectedLibraryDeploymentPlan.value
    const { inline_deployment_plan, compose_source, runtime_services, deployment_override } = node.config
    const initial = inline_deployment_plan ? { inline_deployment_plan, compose_source, runtime_services }
      : inlineDeploymentDraft(base.kind === 'kubernetes' ? effectiveKubernetesPlan(base, deployment_override) : base)
    applyDeploymentDraft(undefined, initial)
    return
  }
  pendingDeploymentSource.value = value
}
function libraryTaskDraft(plan: DeploymentPlan): Partial<WorkflowNodeConfig> {
  if (plan.kind === 'kubernetes') return { deployment_override: { plan_snapshot: snapshotKubernetesPlan(plan) } }
  if (plan.deployment_target_id || plan.deployment_target) return {}
  const { name, kind, description, script, compose_yaml, service_name, docker_config, timeout_seconds, execution_config } = plan
  return inlineDeploymentDraft({
    name, kind, description, script, compose_yaml, service_name, docker_config, timeout_seconds, execution_config,
    deployment_target: { platform: kind === 'script' || kind === 'compose_stack' ? 'ssh' : 'docker', environment_id: '' },
  })
}
function changeLibraryDeploymentPlan(value: string) {
  const node = selectedNode.value
  if (!node || node.type !== 'deploy' || !canEdit.value || !canReadDeploymentPlan.value || !canLeaveDeploymentDraft()) return
  if (deploymentSource(node) !== 'plan' || node.config.deployment_plan_id === value) return
  if (node.config.deployment_plan_id && changingDeploymentPlanNodeID.value !== node.id) return
  const plan = compatibleDeploymentPlans(node.id).find(item => item.id === value)
  if (!plan || !canSelectApplicationPlan('deployment_plans', value)) return
  rememberDeploymentDraft(node)
  const draft = deploymentDrafts.get(node.id + '/' + value)
  applyDeploymentDraft(value, draft || libraryTaskDraft(plan))
}
function unlockDeploymentPlanSelection(){if(canEdit.value&&canReadDeploymentPlan.value&&selectedNode.value?.type==='deploy')changingDeploymentPlanNodeID.value=selectedNode.value.id}
function modifyLinkedDeploymentPlan(){
  const plan=selectedLibraryDeploymentPlan.value
  if(!plan||!canModifyDeploymentPlan.value)return
  void router.push({path:'/deployment-plans',query:{plan:plan.id,edit:'1'},state:{deployment_execution_handoff:{plan_id:plan.id,user_id:auth.user?.id,project_id:auth.user?.project_id,config_json:JSON.stringify(deploymentExecution(selectedNode.value!.config,stages.value.flatMap(stage=>stage.tasks).filter(task=>task.type==='build')))}}})
}
function editInlineDeployment(){
  if(!selectedNode.value||selectedNode.value.type!=='deploy'||!canEdit.value)return
  inlineDeploymentNodeID.value=selectedNode.value.id;inlineDeploymentOpen.value=true
}
const inlineDeploymentValue = computed(()=>{
 const node=selectedNode.value;const plan=node?.config.inline_deployment_plan
 return plan ? {...plan,execution_config:plan.execution_config || deploymentExecution(node!.config,stages.value.flatMap(stage=>stage.tasks).filter(task=>task.type==='build'))} : undefined
})
function applyInlineDeployment(value: WorkflowDeploymentPlan) {
  const node = selectedNode.value
  if (!canEdit.value || !node || node.id !== inlineDeploymentNodeID.value) return
  const planID = deploymentSource(node) === 'plan' ? node.config.deployment_plan_id : undefined
  if (planID && (!selectedLibraryDeploymentPlan.value || value.kind !== node.config.inline_deployment_plan?.kind)) return
  applyDeploymentDraft(planID, inlineDeploymentDraft(value))
}
watch([selectedNodeID, panelMode, scopeIdentity, canUpdate], () => { pendingDeploymentSource.value = undefined }, { flush: 'sync' })
watch(()=>[selectedNodeID.value,scopeIdentity(),canEdit.value],()=>{inlineDeploymentOpen.value=false;inlineDeploymentNodeID.value='';changingDeploymentPlanNodeID.value=''})
watch(scopeIdentity,()=>{deploymentDrafts.clear();lastDeploymentPlans.clear()})

function resourceViewHref(path: string, queryKey: string, id: string) {
  return router.resolve({ path, query: { [queryKey]: id } }).href
}

function elementOf(target: Element | ComponentPublicInstance | null) {
  if (target instanceof HTMLElement) return target
  if (target && '$el' in target && target.$el instanceof HTMLElement) return target.$el
  return null
}

function setStageListRef(target: Element | ComponentPublicInstance | null) {
  const element = elementOf(target)
  if (element === stageListElement) return
  stageSortable?.destroy()
  stageSortable = null
  stageListElement = element
  if (!element) return
  const scope=captureScope(),workflowID=workflow.value?.id
  stageSortable = Sortable.create(element, {
    animation: 160,
    direction: 'horizontal',
    disabled: !canUpdate.value || saving.value,
    handle: '.stage-drag-handle',
    draggable: '.pipeline-stage',
    ghostClass: 'pipeline-stage-ghost',
    chosenClass: 'pipeline-stage-chosen',
    onEnd(event) {
      if(!currentScope(scope)||!canEdit.value||workflow.value?.id!==workflowID)return
      const oldIndex = event.oldDraggableIndex
      const newIndex = event.newDraggableIndex
      if (oldIndex == null || newIndex == null || oldIndex === newIndex) return
      const [moved] = stages.value.splice(oldIndex, 1)
      if (moved) stages.value.splice(newIndex, 0, moved)
      markDirty()
    },
  })
}

function setTaskListRef(stageID: string, target: Element | ComponentPublicInstance | null) {
  const element = elementOf(target)
  const previous = taskListElements.get(stageID)
  if (previous === element) return
  taskSortables.get(stageID)?.destroy()
  taskSortables.delete(stageID)
  taskListElements.delete(stageID)
  if (!element) return
  taskListElements.set(stageID, element)
  const scope=captureScope(),workflowID=workflow.value?.id
  taskSortables.set(stageID, Sortable.create(element, {
    animation: 160,
    direction: 'vertical',
    disabled: !canUpdate.value || saving.value,
    handle: '.task-drag-handle',
    draggable: '.parallel-task-row',
    group: { name: 'pipeline-stage-tasks', pull: true, put: true },
    ghostClass: 'pipeline-task-ghost',
    chosenClass: 'pipeline-task-chosen',
    onEnd(event) {
      if(!currentScope(scope)||!canEdit.value||workflow.value?.id!==workflowID)return
      const taskID = (event.item as HTMLElement).dataset.taskId || ''
      const fromStageID = (event.from as HTMLElement).dataset.stageId || ''
      const toStageID = (event.to as HTMLElement).dataset.stageId || ''
      const fromStage = stages.value.find(stage => stage.id === fromStageID)
      const toStage = stages.value.find(stage => stage.id === toStageID)
      if (!taskID || !fromStage || !toStage) return
      const sourceIndex = fromStage.tasks.findIndex(task => task.id === taskID)
      if (sourceIndex < 0) return
      const [moved] = fromStage.tasks.splice(sourceIndex, 1)
      if (!moved) return
      const targetIndex = Math.max(0, Math.min(event.newDraggableIndex ?? toStage.tasks.length, toStage.tasks.length))
      toStage.tasks.splice(targetIndex, 0, moved)
      markDirty()
    },
  }))
}

function destroySortables() {
  stageSortable?.destroy()
  stageSortable = null
  stageListElement = null
  taskSortables.forEach(sortable => sortable.destroy())
  taskSortables.clear()
  taskListElements.clear()
}

function toggleImmersive() {
  immersive.value = !immersive.value
}

function handleKeydown(event: KeyboardEvent) {
  if (deploymentShortcutTaskID.value) return
  if (event.key === 'Escape' && immersive.value) {
    event.preventDefault()
    immersive.value = false
    return
  }
  if (event.key.toLowerCase() === 's' && (event.metaKey || event.ctrlKey) && canUpdate.value) {
    event.preventDefault()
    requestSave()
  }
}

function handleBeforeUnload(event: BeforeUnloadEvent) {
  if (!dirty.value) return
  event.preventDefault()
  event.returnValue = ''
}

watch(immersive, value => document.body.classList.toggle('pipeline-immersive-open', value))
watch([saving, canUpdate], ([isSaving, manageable]) => {
  stageSortable?.option('disabled', !manageable || isSaving)
  taskSortables.forEach(sortable => sortable.option('disabled', !manageable || isSaving))
})
watch(scopeIdentity,()=>resetScope(),{flush:'sync'})
onMounted(async () => {
  mounted=true
  window.addEventListener('keydown', handleKeydown)
  window.addEventListener('beforeunload', handleBeforeUnload)
  window.addEventListener('storage',projectChanged);window.addEventListener('edo:projects-changed',projectChanged)
  resetScope()
  await nextTick()
})
onBeforeUnmount(() => {
  disposed=true;mounted=false;resetScope(false)
  window.removeEventListener('storage',projectChanged);window.removeEventListener('edo:projects-changed',projectChanged)
  window.clearTimeout(autoSaveTimer)
  document.body.classList.remove('pipeline-immersive-open')
  window.removeEventListener('keydown', handleKeydown)
  window.removeEventListener('beforeunload', handleBeforeUnload)
  destroySortables()
})
onBeforeRouteUpdate(async to => {
  const scope=captureScope()
  if(!currentScope(scope))return false
  const nextApplicationID = typeof to.query.application === 'string' ? to.query.application : ''
  const nextWorkflowID = nextApplicationID && typeof to.query.workflow === 'string' ? to.query.workflow : ''
  const nextTemplateID = nextApplicationID ? '' : typeof to.query.template === 'string' ? to.query.template : ''
  if(nextApplicationID===applicationID.value&&nextWorkflowID===workflowID.value&&nextTemplateID===templateID.value)return true
  if(switching.value)return false
  if(saving.value){message.warning('流水线正在保存，请稍后再切换。');return false}
  if(!nextApplicationID&&!nextTemplateID)return false
  if(!(await settleDraftBeforeNavigation())||!currentScope(scope))return false
  const request=++graphRevision
  loading.value=true;switching.value=true
  try {
    if(nextApplicationID){
      if(!nextWorkflowID)return false
      const selected={id:nextWorkflowID}
      const result=await client.get<WorkflowResponse>(`/applications/${nextApplicationID}/workflows/${selected.id}`,scopeOptions(scope))
      if(!currentScope(scope)||request!==graphRevision)return false
      loadGraph(result.data.workflow,result.data.issues,scope);applicationID.value=nextApplicationID;workflowID.value=selected.id;templateID.value=''
    }else{
      if(!nextTemplateID)return false
      const result=await client.get<WorkflowTemplateResponse>(`/workflow-templates/${nextTemplateID}`,scopeOptions(scope))
      if(!currentScope(scope)||request!==graphRevision)return false
      loadGraph(result.data.workflow_template,result.data.issues,scope);templateID.value=nextTemplateID;applicationID.value='';workflowID.value=''
    }
    return true
  }catch(error){if(!failedScope(error,scope))message.error(apiErrorMessage(error));return false}
  finally{if(currentScope(scope)&&request===graphRevision){switching.value=false;loading.value=false}}
})

onBeforeRouteLeave(async () => {
  if(!scopeAllowed()||loadedContext.value!==scopeIdentity())return true
  if (saving.value) {
    message.warning('流水线正在保存，请稍后再离开。')
    return false
  }
  return settleDraftBeforeNavigation()
})
</script>

<template>
  <section class="pipeline-editor-page">
    <a-alert v-if="scopeError" type="error" show-icon :message="scopeError"><template #action><a-button v-if="scopeAllowed()" size="small" :loading="loading" @click="loadResources">重试</a-button></template></a-alert>
    <div v-for="key in resourceErrors" :key="key" class="resource-load-error" role="alert">
      <span>{{ resourceStates[key].error }}</span><a-button type="link" size="small" :loading="resourceStates[key].loading" @click="loadEditorResource(key)">重试</a-button>
    </div>
    <div class="pipeline-command vben-card">
      <div class="pipeline-command-main">
        <a-button type="text" :disabled="saving" @click="router.push(publicMode ? '/pipeline-plans' : '/applications')"><ChevronLeft :size="17" />返回</a-button>
        <span class="command-divider" />
        <label v-if="!publicMode" class="plan-switcher">
          <span>流水线</span>
          <a-select :value="workflowID || undefined" :options="workflowOptions" :loading="loading" :disabled="saving || switching" placeholder="选择流水线" @change="chooseWorkflow(String($event))">
            <template #option="{ label, detail }"><span class="named-option"><strong>{{ label }}</strong><small>{{ detail }}</small></span></template>
          </a-select>
        </label>
        <label v-else class="plan-switcher">
          <span>流水线</span>
          <a-select :value="selectedTemplateID || undefined" :options="templateOptions" :loading="loading" :disabled="saving || switching" placeholder="选择流水线" @change="chooseTemplate(String($event))">
            <template #option="{ label, detail }"><span class="named-option"><strong>{{ label }}</strong><small>{{ detail }}</small></span></template>
          </a-select>
        </label>
        <a-tag v-if="workflow" :color="workflow.is_active ? 'success' : 'default'">{{ workflow.is_active ? '已启用' : '草稿' }}</a-tag>
        <button v-if="exceptionalTaskCount" type="button" class="pipeline-task-issues-entry" :disabled="saving" @click="focusFirstTaskIssue"><CircleAlert :size="14" aria-hidden="true" />存在异常任务（{{ exceptionalTaskCount }}）</button>
        <span v-if="workflow" class="save-indicator" :class="{ failed: autoSaveFailed, pending: dirty }"><i />{{ saveState }}</span>
      </div>
      <div class="pipeline-command-actions">
        <a-input
          v-if="workflow"
          v-model:value="workflow.name"
          class="pipeline-name-input"
          :disabled="!canEdit"
          placeholder="流水线名称"
          aria-label="流水线名称"
          @change="updateWorkflowMeta"
        />
        <a-button v-if="canEditDefinition" type="primary" @click="editDefinition">编辑流水线</a-button>
        <a-button v-if="canCreate && publicMode" :disabled="saving" @click="openPresetSelector"><Plus :size="15" />新建流水线</a-button>
        <a-button v-if="workflow" :disabled="saving" @click="validateGraph"><Scan :size="15" />检查</a-button>
        <a-button v-if="workflow && canUpdate" :loading="saving" @click="requestSave"><Save :size="15" />{{ workflow.is_active ? '保存并更新' : '保存草稿' }}</a-button>
        <a-button v-if="workflow && canUpdate && !workflow.is_active" type="primary" :loading="saving" @click="save(true)">启用流水线</a-button>
      </div>
    </div>

    <a-skeleton v-if="loading && !workflow" active :paragraph="{ rows: 12 }" />
    <a-empty v-else-if="!workflow && !scopeError" class="pipeline-empty" :description="publicMode ? '还没有可编辑的流水线' : '这个应用还没有流水线'">
      <a-button v-if="canCreate && publicMode" type="primary" :disabled="saving" @click="openPresetSelector">创建第一条流水线</a-button>
      <a-button v-else-if="!publicMode" type="primary" @click="router.push('/applications')">返回应用配置</a-button>
    </a-empty>

    <div v-else-if="workflow" class="pipeline-studio" :class="{ immersive, 'panel-open': panelMode !== 'closed' }" :inert="saving && !autoSaving">
      <main class="pipeline-board-shell vben-card">
        <header class="board-toolbar">
          <div>
            <strong>流程编排</strong>
            <span>代码源触发后，阶段从左到右推进，任务按分支直观呈现</span>
          </div>
          <div>
            <span class="graph-view-pill"><GitBranch :size="14" />图形视图</span>
            <a-button size="small" @click="toggleImmersive"><component :is="immersive ? Minimize2 : Maximize2" :size="15" />{{ immersive ? '退出全屏 Esc' : '全屏编辑' }}</a-button>
          </div>
        </header>

        <div class="pipeline-board-scroll" @click="handleBoardClick">
          <div class="pipeline-flow">
            <section class="pipeline-source-column">
              <header><strong>源</strong></header>
              <button
                v-for="source in sources"
                :key="source.id"
                type="button"
                class="source-card"
                :class="{ selected: selectedNodeID === source.id, issue: issues.some(item => item.node_id === source.id) }"
                @click="selectNode(source.id)"
              >
                <span class="source-title"><strong>{{ source.name }}</strong><Pencil :size="13" /></span>
                <span v-if="publicMode" class="source-repository"><i><Layers3 :size="17" /></i>应用入口</span>
                <span v-else class="source-repository"><i><GitBranch :size="17" /></i>{{ codeSourceName }}</span>
                <span class="source-meta"><small>版本：{{ triggerVersionSummary(source) }}</small><small>触发：{{ triggerEventSummary(source.config.events) }}</small></span>
              </button>
            </section>

            <div :ref="setStageListRef" class="pipeline-stage-list">
              <button v-if="canUpdate && stages.length" class="stage-insert" type="button" title="在这里添加阶段" aria-label="在代码源后添加阶段" @click="addStage(-1)"><Plus :size="14" /></button>
              <template v-for="(stage, stageIndex) in stages" :key="stage.id">
                <article
                  class="pipeline-stage"
                  :class="{ selected: selectedStageID === stage.id, issue: issues.some(item => item.stage_id === stage.id) }"
                  :data-stage-id="stage.id"
                  :style="{ width: `${stageCanvasWidth(stage)}px` }"
                >
                  <header>
                    <div>
                      <button v-if="canUpdate" class="stage-drag-handle" type="button" aria-label="拖动阶段"><GripVertical :size="16" /></button>
                      <strong>{{ stage.name || '未命名阶段' }}</strong>
                      <button class="stage-edit" type="button" :aria-label="`编辑阶段 ${stage.name}`" @click="selectStage(stage.id)"><Pencil :size="14" /></button>
                    </div>
                    <small>阶段 {{ stageIndex + 1 }}</small>
                  </header>
                  <div
                    :ref="target => setTaskListRef(stage.id, target)"
                    class="pipeline-task-list"
                    :class="{ 'show-parallel-entry': stageHasSelectedTask(stage) }"
                    :data-stage-id="stage.id"
                  >
                    <span v-if="stage.tasks.length > 1 || stageHasSelectedTask(stage)" class="parallel-branch-frame" aria-hidden="true" />
                    <template v-for="task in stage.tasks" :key="task.id">
                      <div class="parallel-task-row" :data-task-id="task.id">
                        <article
                          class="pipeline-task-card"
                          :class="{ selected: selectedNodeID === task.id, issue: taskIssuesByID[task.id]?.length, disabled: task.disabled }"
                          :data-task-id="task.id"
                          :style="{ '--task-color': taskMeta[task.type as TaskNodeType]?.color || '#718096' }"
                          :title="taskSummary(task)"
                          role="button"
                          tabindex="0"
                          @click="selectNode(task.id)"
                          @keydown.enter.prevent="selectNode(task.id)"
                          @keydown.space.prevent="selectNode(task.id)"
                        >
                          <span v-if="taskIssuesByID[task.id]?.length" class="task-card-issue"><CircleAlert :size="12" aria-hidden="true" />配置异常</span>
                          <button v-if="canUpdate" class="task-drag-handle" type="button" aria-label="拖动任务" @click.stop><GripVertical :size="14" /></button>
                          <span class="task-icon"><component :is="taskMeta[task.type as TaskNodeType]?.icon || CircleDot" :size="17" /></span>
                          <span class="task-copy">
                            <strong :title="task.name">{{ task.name }}</strong>
                            <small>{{ task.disabled ? '已关闭' : taskSummary(task) }}</small>
                          </span>
                        </article>
                      </div>
                    </template>
                    <button
                      v-if="canUpdate && stage.tasks.length && stageHasSelectedTask(stage)"
                      class="new-parallel-task-slot"
                      :class="{ active: panelMode === 'library' && libraryStageID === stage.id && libraryIntent === 'parallel' }"
                      type="button"
                      :aria-expanded="panelMode === 'library' && libraryStageID === stage.id && libraryIntent === 'parallel'"
                      :aria-label="`向阶段 ${stage.name || '未命名阶段'} 添加并行任务`"
                      @click="openTaskLibrary(stage.id, 'parallel')"
                    >
                      新建并行任务
                    </button>
                    <button
                      v-else-if="canUpdate && !stage.tasks.length"
                      class="new-task-slot"
                      :class="{ active: panelMode === 'library' && libraryStageID === stage.id }"
                      type="button"
                      :aria-label="`向阶段 ${stage.name || '未命名阶段'} 添加第一个任务`"
                      @click="openTaskLibrary(stage.id, 'initial')"
                    >
                      <Plus :size="18" /><strong>新的任务</strong>
                    </button>
                    <span v-else-if="!stage.tasks.length" class="empty-task-readonly">暂无任务</span>
                  </div>
                  <p class="stage-mode-note">并行分支</p>
                </article>
                <button v-if="canUpdate" class="stage-insert" type="button" title="在这里添加阶段" :aria-label="`在阶段 ${stage.name} 后添加阶段`" @click="addStage(stageIndex)"><Plus :size="14" /></button>
              </template>
              <button v-if="!stages.length && canUpdate" class="first-stage" type="button" @click="addStage(-1)"><Layers3 :size="24" /><strong>创建第一个阶段</strong><span>再从任务库添加常用任务</span></button>
            </div>
          </div>
        </div>

        <footer class="board-footer">
          <div><a-tag :color="exceptionalTaskCount || issues.length || !draftStructureValid ? 'warning' : 'success'">{{ exceptionalTaskCount ? `存在异常任务（${exceptionalTaskCount}）` : issues.length ? `${issues.length} 个问题` : draftStructureValid ? '结构正常' : '流程尚未完成' }}</a-tag><span>{{ saveState }}</span></div>
          <div class="board-footer-tail">
            <small v-if="canUpdate">拖动阶段可调整执行顺序，拖动任务可调整并行分支的位置。</small>
            <a
              v-if="pipelineRecordsHref"
              class="pipeline-records-link"
              :href="pipelineRecordsHref"
              target="_blank"
              rel="noopener noreferrer"
              title="在新标签页打开这条流水线的运行记录"
            ><History :size="13" aria-hidden="true" />流水线记录<ArrowUpRight :size="12" aria-hidden="true" /></a>
          </div>
        </footer>
      </main>

      <Transition name="pipeline-panel">
        <aside v-if="panelMode !== 'closed'" class="pipeline-side-panel vben-card" :class="{ 'has-property-actions': panelMode === 'properties' && selectedNode }">
        <template v-if="panelMode === 'library'">
          <header>
            <div>
              <small>添加到 {{ stages.find(item => item.id === libraryStageID)?.name || '当前阶段' }}</small>
              <strong>{{ libraryIntent === 'parallel' ? '选择并行任务' : '选择新的任务' }}</strong>
            </div>
            <div class="panel-header-actions">
              <a-button
                v-if="libraryIntent === 'parallel' && selectedTask"
                type="text"
                danger
                title="取消新建并行任务"
                aria-label="取消新建并行任务"
                @click="cancelParallelTaskCreation"
              >
                <Trash2 :size="16" />
              </a-button>
              <a-button type="text" aria-label="关闭任务库" @click="closePanel"><X :size="17" /></a-button>
            </div>
          </header>
          <a-input v-model:value="taskSearch" allow-clear placeholder="搜索任务">
            <template #prefix><Search :size="15" /></template>
          </a-input>
          <a-segmented v-model:value="activeTaskCategory" class="task-category-tabs" :options="[...taskCategories]" aria-label="任务分类" />
          <a-alert v-if="!stages.length" class="panel-alert" type="info" show-icon message="请先创建一个阶段，再添加任务。" />
          <div class="task-library">
            <section v-for="group in taskGroups" :key="group.group">
              <h4>{{ group.group }}</h4>
              <div class="task-library-grid">
              <button v-for="task in group.tasks" :key="task.id" type="button" :disabled="!canUpdate || !stages.length || (task.type==='register_domain' && !libraryDeployments.length)" @click="addTask(task)">
                <span :style="{ color: task.color, background: `color-mix(in srgb, ${task.color} 12%, var(--edo-surface))` }"><component :is="task.icon" :size="19" /></span>
                <span><strong>{{ task.label }}</strong><small>{{ task.type==='register_domain' && !libraryDeployments.length ? '请在 Docker 或 Compose 部署后的新阶段添加' : task.hint }}</small></span>
                <Plus :size="17" />
              </button>
              </div>
            </section>
            <a-empty v-if="!taskGroups.length" :image-style="{ height: '42px' }" description="没有匹配的任务" />
          </div>
          <div class="template-shortcuts">
            <strong>常用模板</strong>
            <button type="button" :disabled="!canUpdate" @click="applyTemplate(true)"><Package :size="16" /><span><b>构建并发布</b><small>代码源 → 构建 → 发布</small></span></button>
            <button type="button" :disabled="!canUpdate" @click="applyTemplate(false)"><ShieldCheck :size="16" /><span><b>审核后发布</b><small>代码源 → 构建 → 审核 → 发布</small></span></button>
          </div>
        </template>

        <template v-else-if="panelMode === 'stage' && selectedStageDraft">
          <header>
            <div><small>流程阶段</small><strong>编辑阶段</strong></div>
            <div class="panel-header-actions">
              <a-button v-if="canUpdate" type="text" danger aria-label="删除阶段" @click="removeStage(selectedStageDraft)"><Trash2 :size="15" /></a-button>
              <a-button type="text" aria-label="关闭阶段配置" @click="closePanel"><X :size="17" /></a-button>
            </div>
          </header>
          <h3 class="panel-section-title">常规配置</h3>
          <section class="panel-section">
            <h4><Layers3 :size="15" />基础信息</h4>
            <a-form layout="vertical">
              <a-form-item label="阶段名称" required>
                <a-input :value="selectedStageDraft.name" :maxlength="64" :disabled="!canUpdate" placeholder="例如：构建、测试、发布" @update:value="updateStageName(selectedStageDraft, String($event))" />
              </a-form-item>
            </a-form>
          </section>
          <a-alert
            v-for="(issue, index) in issues.filter(item => item.stage_id === selectedStageDraft?.id && !item.node_id)"
            :key="`${issue.code}-${index}`"
            class="panel-alert"
            type="warning"
            :message="issue.message"
            show-icon
          />
        </template>

        <template v-else-if="panelMode === 'properties' && selectedNode">
          <header>
            <div><small>{{ selectedNode.type === 'trigger' ? '代码源' : '流水线任务' }}</small><strong>{{ selectedNode.type === 'trigger' ? '编辑代码源' : '编辑任务' }}</strong></div>
            <div class="panel-header-actions">
              <span v-if="selectedTask" class="task-enabled-control">
                <span>{{ selectedTask.disabled ? '已关闭' : '已开启' }}</span>
                <a-switch :checked="!selectedTask.disabled" :disabled="!canEdit" aria-label="启用当前任务" @update:checked="updateSelectedNode({ disabled: !$event })" />
              </span>
              <a-button v-if="selectedTask" class="task-library-entry" @click="openTaskLibrary(selectedStage?.id)"><LibraryBig :size="15" aria-hidden="true" />任务库</a-button>
              <a-button v-if="canUpdate && selectedNode.type !== 'trigger'" type="text" danger aria-label="删除任务" @click="removeTask(selectedNode.id)"><Trash2 :size="15" /></a-button>
              <a-button type="text" aria-label="关闭任务配置" @click="closePanel"><X :size="17" /></a-button>
            </div>
          </header>
          <div class="panel-property-body">
          <div v-if="operationResources?.applicable.value" class="operation-resources-status" aria-live="polite"><span v-if="operationResources.loading.value">正在读取应用引用资源…</span><template v-else-if="operationResources.error.value"><span role="alert">{{ operationResources.error.value }}</span><a-button type="link" size="small" @click="operationResources.reload">重试</a-button></template><span v-else-if="operationResources.restricts()">资源关联由所属项目管理</span></div>
          <section v-if="selectedTaskIssues.length" class="task-config-issues" role="alert" aria-label="当前任务配置异常">
            <div><CircleAlert :size="16" aria-hidden="true" /><strong>任务配置异常</strong></div>
            <ul><li v-for="issue in selectedTaskIssues" :key="issue.message">{{ issue.message }}</li></ul>
          </section>
          <div class="panel-tabs edo-segmented-tabs" role="tablist" aria-label="任务配置分区">
            <button type="button" class="edo-tab-item" role="tab" :aria-selected="propertyTab === 'common'" @click="propertyTab = 'common'">{{ selectedNode.type === 'deploy' ? '部署配置' : selectedNode.type === 'build' ? '构建配置' : '常规配置' }}</button>
            <button type="button" class="edo-tab-item" role="tab" :aria-selected="propertyTab === 'advanced'" @click="canLeaveDeploymentDraft() && (propertyTab = 'advanced')">{{ selectedNode.type==='deploy' ? '通知' : '通知及高级配置' }}</button>
          </div>
          <a-form v-if="propertyTab === 'common'" layout="vertical">
            <h3 v-if="selectedNode.type === 'deploy' || selectedNode.type === 'build'" class="edo-drawer-section-heading with-icon"><CircleDot :size="15" aria-hidden="true" />基本信息</h3>
            <a-form-item :label="selectedNode.type === 'trigger' ? '来源名称' : '任务名称'">
              <a-input :value="selectedNode.name" :disabled="!canUpdate" @update:value="updateSelectedNode({ name: String($event) })" />
            </a-form-item>
            <div v-if="selectedNode.type === 'deploy'" ref="deploymentBasicInfo" class="deployment-basic-info" />
            <h3 v-if="selectedNode.type === 'deploy' || selectedNode.type === 'build'" class="edo-drawer-section-heading with-icon"><Layers3 :size="15" aria-hidden="true" />任务信息</h3>

            <template v-if="selectedNode.type === 'trigger'">
              <a-form-item label="启动方式">
                <a-checkbox :checked="selectedNode.config.events?.includes('push')" :disabled="!canUpdate" @change="toggleEvent('push', $event.target.checked)">分支变更</a-checkbox>
                <a-checkbox :checked="selectedNode.config.events?.includes('pr')" :disabled="!canUpdate" @change="toggleEvent('pr', $event.target.checked)">PR / MR</a-checkbox>
                <a-checkbox :checked="selectedNode.config.events?.includes('tag')" :disabled="!canUpdate" @change="toggleEvent('tag', $event.target.checked)">Tag</a-checkbox>
                <a-checkbox :checked="selectedNode.config.events?.includes('manual')" :disabled="!canUpdate" @change="toggleEvent('manual', $event.target.checked)">手动发布</a-checkbox>
              </a-form-item>
              <a-form-item label="重复触发">
                <a-radio-group :value="!!selectedNode.config.block_concurrent_runs" :disabled="!canEdit"
                  @change="updateSelectedNode({}, { block_concurrent_runs: $event.target.value })">
                  <a-radio-button :value="false">非阻塞</a-radio-button>
                  <a-radio-button :value="true">阻塞</a-radio-button>
                </a-radio-group>
                <small class="field-hint workflow-trigger-hint">{{ selectedNode.config.block_concurrent_runs
                  ? '前一次运行结束后按顺序执行，阶段内仍可并行。'
                  : '同一流水线可同时运行多次。' }}</small>
              </a-form-item>
              <a-form-item><a-checkbox :checked="selectedNode.config.status_writeback" :disabled="!canEdit" @change="updateSelectedNode({},{status_writeback:$event.target.checked})">回写 Commit / PR 检查结果</a-checkbox><small class="field-hint">需要仓库的平台 API 令牌；SSH 私钥只用于获取代码。</small></a-form-item>
              <a-form-item v-if="triggerUsesBranch(selectedNode.config.events)" label="监听分支">
                <a-input :value="selectedNode.config.branch" :disabled="!canUpdate" placeholder="main 或 release/*" @update:value="updateSelectedNode({}, { branch: String($event) })" />
              </a-form-item>
              <template v-if="selectedNode.config.events?.includes('pr')">
                <a-form-item label="PR / MR 目标分支">
                  <a-input :value="selectedNode.config.pr_target_pattern" :disabled="!canUpdate" placeholder="main 或 release/*" @update:value="updateSelectedNode({}, { pr_target_pattern: String($event) })" />
                </a-form-item>
                <a-form-item label="PR / MR 来源分支">
                  <a-input :value="selectedNode.config.pr_source_pattern" :disabled="!canUpdate" placeholder="* 或 feature/*" @update:value="updateSelectedNode({}, { pr_source_pattern: String($event) })" />
                </a-form-item>
                <a-form-item label="PR / MR 动作">
                  <a-checkbox :checked="selectedNode.config.pr_actions?.includes('opened')" :disabled="!canUpdate" @change="togglePRAction('opened', $event.target.checked)">新建</a-checkbox>
                  <a-checkbox :checked="selectedNode.config.pr_actions?.includes('updated')" :disabled="!canUpdate" @change="togglePRAction('updated', $event.target.checked)">更新</a-checkbox>
                  <a-checkbox :checked="selectedNode.config.pr_actions?.includes('merged')" :disabled="!canUpdate" @change="togglePRAction('merged', $event.target.checked)">合并</a-checkbox>
                </a-form-item>
              </template>
              <a-form-item v-if="selectedNode.config.events?.includes('tag')" label="Tag 规则">
                <a-input :value="selectedNode.config.tag_pattern" :disabled="!canUpdate" :placeholder="DEFAULT_TAG_PATTERN" @update:value="updateSelectedNode({}, { tag_pattern: String($event) })" />
              </a-form-item>
            </template>

            <template v-else-if="selectedNode.type === 'build'">
              <a-form-item label="配置来源"><a-radio-group :value="buildSource(selectedNode)" :disabled="!canEdit" @update:value="changeBuildSource($event)"><a-radio-button value="inline">当前任务配置</a-radio-button><a-radio-button value="plan">选择构建方案</a-radio-button></a-radio-group></a-form-item>
              <template v-if="buildSource(selectedNode)==='plan'">
                <a-form-item label="构建方案" required>
                  <div class="resource-picker"><a-select :value="selectedNode.config.build_plan_id" :loading="resourceStates.buildPlans.loading" :disabled="!canEdit||!canReadBuildPlan||!resourceChoicesReady('buildPlans')||!!selectedNode.config.build_plan_id&&changingBuildPlanNodeID!==selectedNode.id" :options="selectedBuildPlanOptions" placeholder="选择构建方案" @update:value="changeLibraryBuildPlan(String($event||''))"/>
                    <a-button v-if="selectedNode.config.build_plan_id&&canEdit&&canReadBuildPlan" type="link" @click="unlockBuildPlanSelection">更换</a-button>
                    <a-button v-if="canModifyBuildPlan" type="link" :href="resourceViewHref('/build-plans','plan',selectedLibraryBuildPlan!.id)+'&amp;edit=1'" aria-label="修改构建方案" @click.prevent="modifyLinkedBuildPlan">修改</a-button>
                    <ResourceCreateButton resource="build-plans" :context="selectedNode.id"
                      :disabled="!canEdit||!canReadBuildPlan||!canCreateBuildPlan||!!selectedNode.config.build_plan_id&&changingBuildPlanNodeID!==selectedNode.id"
                      :busy="resourceStates.buildPlans.loading" @created="selectCreatedPlan('buildPlans',$event)"/>
                  </div>
                </a-form-item>
                <a-alert v-if="!resourceStates.buildPlans.loading&&!resourceStates.buildPlans.error&&(!selectedLibraryBuildPlan||!selectedLibraryBuildPlan.is_active)" type="warning" show-icon :message="!canReadBuildPlan?'无权查看原构建方案，原关联继续保留':selectedLibraryBuildPlan?'原构建方案已停用，请修改或更换方案':'请选择可用构建方案；原有失效关联会继续保留'"/>
              </template>
              <PipelineBuildFields v-if="buildSource(selectedNode)==='plan'&&selectedLibraryBuildPlan" :key="selectedNode.id+':plan:'+selectedLibraryBuildPlan.id" :node="selectedNode" :build-plan="selectedLibraryBuildPlan" disabled/>
              <PipelineBuildFields v-else-if="buildSource(selectedNode)==='inline'" :key="selectedNode.id+':inline'" :node="selectedNode" :disabled="!canEdit" @change="updateSelectedNode({},$event)" @invalid="buildFieldErrors[selectedNode!.id]=$event"/>
            </template>

            <template v-else-if="selectedNode.type === 'shell' && !selectedNode.config.check && !selectedNode.config.migration">
              <a-alert
                v-if="selectedNode.config.toolchain_language && selectedNode.config.toolchain_version"
                class="panel-alert"
                type="info"
                show-icon
                :message="`隔离工具链：${toolchainName(selectedNode.config.toolchain_language)} ${selectedNode.config.toolchain_version}`"
                :description="`任务使用 ${selectedNode.config.runtime_image} 运行，不读写宿主机语言版本。`"
              />
              <a-form-item label="脚本" required><a-textarea :value="selectedNode.config.script" :rows="10" :disabled="!canUpdate" placeholder="填写非交互式 Shell 脚本" @update:value="updateSelectedNode({}, { script: String($event) })" /></a-form-item>
            </template>

            <template v-else-if="selectedNode.type === 'approval' || selectedNode.type === 'manual'">
              <a-form-item label="说明"><a-textarea :value="selectedNode.config.description" :rows="5" :disabled="!canUpdate" @update:value="updateSelectedNode({}, { description: String($event) })" /></a-form-item>
            </template>

            <template v-else-if="selectedNode.type === 'register_domain'">
              <PipelineDomainFields v-if="domainTaskAllowed && workflow" :key="applicationID+workflow.id+selectedNode.id"
                :applicationID="applicationID" :workflowID="workflow.id" :node="selectedNode" :deployments="domainTaskDeployments"
                :hosts="operationResources.rows('hosts',applicationID)" :disabled="!canEdit" @change="updateSelectedNode({}, {domain:$event})"/>
              <p v-else class="resource-hint">请在应用所属项目配置注册域名任务。</p>
            </template>

            <template v-else-if="selectedNode.type === 'deploy'">
              <a-form-item label="配置来源"><a-radio-group :value="deploymentSource(selectedNode)" :disabled="!canEdit" :options="[{value:'inline',label:'自定义方案'},{value:'plan',label:'选择部署方案'}]" @update:value="changeDeploymentSource($event)"/></a-form-item>
              <template v-if="deploymentSource(selectedNode) === 'plan'">
                <a-form-item><template #label><span class="linked-deployment-label">部署方案<a-button v-if="selectedNode.config.deployment_plan_id" type="link" size="small" :disabled="!canEdit||!canReadDeploymentPlan" @click="unlockDeploymentPlanSelection">更换方案</a-button><a v-if="canModifyDeploymentPlan" :href="'/deployment-plans?plan='+encodeURIComponent(selectedLibraryDeploymentPlan?.id||'')+'&amp;edit=1'" aria-label="修改通用部署方案" @click.prevent="modifyLinkedDeploymentPlan">修改方案</a></span></template><div class="edo-resource-picker"><a-select :value="selectedNode.config.deployment_plan_id||undefined" :options="deploymentPlanOptions(selectedNode.id)" :loading="resourceStates.deploymentPlans.loading" show-search option-filter-prop="label" :disabled="!canEdit||!canReadDeploymentPlan||!resourceChoicesReady('deploymentPlans')||Boolean(selectedNode.config.deployment_plan_id&&changingDeploymentPlanNodeID!==selectedNode.id)" placeholder="选择通用部署方案" @update:value="changeLibraryDeploymentPlan(String($event))">
                  <template #option="{label,platform,detail}">
                    <span class="named-option">
                      <span class="edo-meta"><strong>{{label}}</strong><span v-if="platform" class="edo-tag">{{platform}}</span></span>
                      <small v-if="detail">{{detail}}</small>
                    </span>
                  </template>
                </a-select>
                <ResourceCreateButton resource="deployment-plans" :context="selectedNode.id"
                  :disabled="!canEdit||!canReadDeploymentPlan||!canCreateDeploymentPlan||!!selectedNode.config.deployment_plan_id&&changingDeploymentPlanNodeID!==selectedNode.id"
                  :busy="resourceStates.deploymentPlans.loading" @created="selectCreatedPlan('deploymentPlans',$event)"/>
                </div></a-form-item>
                <template v-if="selectedNode.config.deployment_plan_id">
                  <p v-if="!selectedLibraryDeploymentPlan" :class="resourceStates.deploymentPlans.ready && !resourceStates.deploymentPlans.error ? 'field-error' : 'panel-note'" role="status">{{ resourceReferenceLabel('deploymentPlans', '原部署方案不可用') }}</p>
                  <KubernetesPlanStageFields @invalid="deploymentFieldError" @validation-change="deploymentValidationChanged" v-if="selectedLibraryDeploymentPlan?.kind==='kubernetes' && !selectedNode.config.inline_deployment_plan" :key="selectedNode.id" :node="selectedNode" :plan="selectedLibraryDeploymentPlan" :disabled="!canUpdate" :applicationID="applicationID" :applicationName="editorApplication?.name" :branch="sources[0]?.config.branch" :build-nodes="priorBuildTasks(selectedNode.id)" :build-task-labels="priorBuildTaskLabels(selectedNode.id)" :build-plans="buildPlans" :basic-info-target="deploymentBasicInfo" @change="updateSelectedNode({},$event)"/>
                  <DeploymentPlanReferencePreview v-else-if="selectedLibraryDeploymentPlan && !selectedNode.config.inline_deployment_plan" :plan="selectedLibraryDeploymentPlan" :legacy-config="selectedNode.config" :applicationID="applicationID" :applicationName="editorApplication?.name"/>
                </template>
              </template>
              <template v-if="deploymentSource(selectedNode) === 'inline' || (selectedLibraryDeploymentPlan && selectedNode.config.inline_deployment_plan)">
                <PipelineDeployFields @invalid="deploymentFieldError" @validation-change="deploymentValidationChanged"
                  v-if="!pendingDeploymentSource && selectedNode.config.inline_deployment_plan && selectedNode.config.inline_deployment_plan.kind !== 'compose'"
                  :key="selectedNode.id + '/' + (selectedNode.config.deployment_plan_id || '')"
                  :node="selectedNode" :disabled="!canUpdate" :applicationID="applicationID" :applicationName="editorApplication?.name" :branch="sources[0]?.config.branch"
                  :build-nodes="priorBuildTasks(selectedNode.id)" :build-task-labels="priorBuildTaskLabels(selectedNode.id)" :build-plans="buildPlans"
                  :basic-info-target="deploymentBasicInfo" @change="updateSelectedNode({},$event)"/>
                <template v-else-if="!pendingDeploymentSource && selectedNode.config.inline_deployment_plan">
                  <a-form-item><template #label><span class="linked-deployment-label">任务配置<a-button type="link" size="small" :disabled="!canUpdate" @click="editInlineDeployment">修改</a-button></span></template><span>{{selectedNode.config.inline_deployment_plan.name}}</span></a-form-item>
                  <DeploymentPlanReferencePreview :plan="{...selectedNode.config.inline_deployment_plan,id:'inline'}" :legacy-config="selectedNode.config" :applicationID="applicationID" :applicationName="editorApplication?.name"/>
                </template>
                <div v-else-if="canUpdate" class="deployment-start-options" role="group" aria-label="选择部署方式">
                  <a-button v-for="kind in inlineDeploymentKinds(selectedNode.id).filter(item => item !== 'compose')" :key="kind"
                    :disabled="!canEdit" @click="startInlineDeployment(kind)">
                    <RuntimeBrandIcon :kind="kind === 'script' ? 'ssh' : kind === 'kubernetes' ? 'kubernetes' : 'docker'" />
                    {{ deploymentKindNames[kind] }}
                  </a-button>
                </div>
                <p v-else class="panel-note" role="status">未配置部署方案</p>
              </template>
            </template>
          </a-form>
          <a-form v-else layout="vertical">
            <section class="node-notification-section">
              <header class="edo-drawer-section-heading with-icon node-notification-header">
                <Bell :size="15" aria-hidden="true" />通知<small>{{ selectedNode.type === 'trigger' ? '触发成功时发送，不受后续任务结果影响' : '任务结束后发送' }}</small>
                <span>
                  <a-button v-if="canEdit && canCreateNotificationChannels && (!activeNotificationChannels.length || !selectedNode.config.notifications?.length)" type="link" size="small" @click="openNotificationChannelModal()"><Plus :size="14"/>新建渠道</a-button>
                  <a-button type="link" size="small" :disabled="!canEdit || !activeNotificationChannels.length || (selectedNode.config.notifications?.length || 0) >= 10" @click="addNotificationRule"><Plus :size="14" />添加</a-button>
                </span>
              </header>
              <a-alert
                v-if="!canReadNotificationChannels"
                class="node-notification-alert"
                type="warning"
                show-icon
                message="当前账号没有读取通知渠道的权限"
                description="已有规则会继续保留，但不能在这里查看或修改通知渠道。"
              />
              <p v-else-if="resourceStates.notifications.loading" class="panel-note" role="status">正在加载通知渠道…</p>
              <div v-else-if="activeNotificationChannels.length && selectedNode.config.notifications?.length" class="node-notification-list">
                <article v-for="rule in selectedNode.config.notifications" :key="rule.id" class="node-notification-rule">
                  <div class="node-notification-rule-head">
                    <div class="edo-resource-picker">
                    <a-select
                      :value="rule.channel_id"
                      :disabled="!canEdit"
                      :options="notificationChannelOptions"
                      placeholder="选择通知渠道"
                      @update:value="updateNotificationRule(rule.id, { channel_id: String($event || '') })"
                    />
                    <a-button v-if="canEdit&&canCreateNotificationChannels" class="resource-create" html-type="button" title="新建通知渠道" aria-label="新建通知渠道" @click="openNotificationChannelModal(rule)"><Plus :size="16"/></a-button>
                    </div>
                    <a-button v-if="canTestNotificationChannels" type="text" size="small" :disabled="!rule.channel_id" @click="testNotificationChannel(rule.channel_id)">测试</a-button>
                    <a-button type="text" size="small" danger :disabled="!canEdit" aria-label="删除通知规则" @click="removeNotificationRule(rule.id)"><Trash2 :size="14" /></a-button>
                  </div>
                  <div v-if="selectedNode.type !== 'trigger'" class="node-notification-timing">
                    <span>发送时机</span>
                    <a-checkbox :checked="rule.on_failure" :disabled="!canEdit" @change="updateNotificationRule(rule.id, { on_failure: $event.target.checked })">失败</a-checkbox>
                    <a-checkbox :checked="rule.on_success" :disabled="!canEdit" @change="updateNotificationRule(rule.id, { on_success: $event.target.checked })">成功</a-checkbox>
                  </div>
                  <a-form-item label="通知标题" required>
                    <a-input :value="rule.title" :maxlength="255" :disabled="!canEdit" placeholder="请输入通知标题" @focus="selectNotificationTemplateField(rule.id, 'title')" @update:value="updateNotificationRule(rule.id, { title: String($event) })" />
                  </a-form-item>
                  <a-form-item label="通知内容" required>
                    <a-textarea :value="rule.message" :rows="9" :maxlength="8192" :disabled="!canEdit" placeholder="请输入通知内容" @focus="selectNotificationTemplateField(rule.id, 'message')" @update:value="updateNotificationRule(rule.id, { message: String($event) })" />
                  </a-form-item>
                  <section class="node-notification-variables">
                    <header><strong>流水线变量</strong><small>点击变量插入通知标题或内容。</small></header>
                    <div v-if="notificationTemplateVariables.length">
                      <button v-for="variable in notificationTemplateVariables" :key="variable.value" type="button" :disabled="!canEdit" :title="`插入${variable.label}`" @click="insertNotificationVariable(rule, variable.value)">
                        <code>{{ variable.value }}</code><span>{{ variable.label }}</span>
                      </button>
                    </div>
                    <small v-else>{{ builtinVariableLoading ? '正在加载内置变量目录…' : (builtinVariableError || '当前没有可用的通知模板变量。') }}</small>
                  </section>
                </article>
              </div>
              <div v-else-if="canReadNotificationChannels && activeNotificationChannels.length" class="node-notification-empty">{{ selectedNode.type === 'trigger' ? '尚未配置触发通知' : '当前任务尚未配置通知，建议至少添加失败通知。' }}</div>
            </section>
            <section v-if="selectedTask&&selectedNode.type==='build'&&selectedBuildPlan" class="build-advanced-fields">
              <h3 class="edo-drawer-section-heading with-icon"><SlidersHorizontal :size="15" aria-hidden="true" />高级配置</h3>
              <template v-if="selectedBuildPlan.kind==='dockerfile'">
                <a-form-item label="镜像名称"><a-input :value="selectedNode.config.image_name" :disabled="!canEdit" :placeholder="editorApplication?.name||'留空使用应用名'" aria-label="镜像名称" @update:value="updateSelectedNode({},{image_name:String($event||'')})"/></a-form-item>
                <BuildPlanAdvancedFields :target="selectedBuildTarget" :platform="selectedBuildPlatform" :disabled="!canEdit" @change="updateSelectedBuildTarget" @platform-change="updateSelectedBuildPlatform"/>
              </template>
              <BuildRuntimeImageField v-else
                :value="selectedNode.config.inline_build?.runtime_image ?? selectedNode.config.runtime_image"
                :inherited-image="selectedNode.config.inline_build ? undefined : selectedBuildPlan.runtime_image || DEFAULT_RUNTIME_IMAGE"
                :disabled="!canEdit" @change="updateSelectedBuildRuntimeImage"
              />
            </section>
            <PipelineTaskControls v-if="selectedTask && !['build','deploy','register_domain'].includes(selectedNode.type)" :key="selectedNode.id" :node="selectedNode" :applicationID="applicationID" :applicationName="publicMode ? undefined : editorApplication?.name" :disabled="!canEdit" :script-build="(selectedNode.config.inline_build||activeBuildPlans.find(plan=>plan.id===selectedNode?.config.build_plan_id))?.kind==='script'" :build-nodes="stages.flatMap(stage=>stage.tasks).filter(task=>task.type==='build')" @change="updateSelectedNode({},$event)"/>
            <a-divider v-if="selectedTask && !['build','deploy','register_domain'].includes(selectedNode.type)" class="node-notification-divider" />
            <template v-if="selectedNode.type === 'shell' && !selectedNode.config.check && !selectedNode.config.migration">
              <a-form-item label="运行镜像"><a-auto-complete :value="selectedNode.config.runtime_image || DEFAULT_RUNTIME_IMAGE" :options="runtimeImageOptions" :disabled="!canUpdate || Boolean(selectedNode.config.toolchain_language)" placeholder="alpine:3.22" @update:value="updateSelectedNode({}, { runtime_image: String($event) })" /><small class="field-hint">{{ selectedNode.config.toolchain_language ? '运行镜像由模板中所选语言版本固定。' : '镜像需包含 /bin/sh，并指定版本 Tag 或 Digest，不能使用 latest。' }}</small></a-form-item>
              <a-form-item label="工作目录"><a-input :value="selectedNode.config.working_directory" :disabled="!canUpdate" placeholder="." @update:value="updateSelectedNode({}, { working_directory: String($event) })" /></a-form-item>
              <a-form-item label="超时（秒）"><a-input-number :value="selectedNode.config.timeout_seconds || 600" :min="30" :max="7200" :disabled="!canUpdate" @update:value="updateSelectedNode({}, { timeout_seconds: Number($event || 600) })" /></a-form-item>
              <a-form-item
                label="环境变量"
                :validate-status="environmentVariableErrors[selectedNode.id] ? 'error' : (builtinVariableError ? 'warning' : undefined)"
                :help="environmentVariableErrors[selectedNode.id] || (builtinVariableLoading ? '正在加载系统保留变量目录…' : builtinVariableError)"
              >
                <a-textarea :value="environmentVariableTexts[selectedNode.id] ?? formatEnvironmentVariables(selectedNode.config.environment_variables)" :rows="7" :disabled="!canEdit || !builtinVariableCatalogReady" placeholder="NODE_ENV=production&#10;FEATURE_FLAG=true" @update:value="updateEnvironmentVariables(String($event))" />
              </a-form-item>
              <p class="panel-note">每行一个 KEY=value。密码、令牌等敏感值应使用凭据或 Secret 引用，不要直接填写。</p>
            </template>
            <a-alert
              v-else-if="selectedNode.type === 'trigger'"
              class="panel-alert"
              type="info"
              show-icon
              message="代码检查由 EDO 后台主动执行"
              description="检查间隔在应用中设置。"
            />
            <a-alert v-else-if="!['build','deploy','register_domain'].includes(selectedNode.type) && !selectedNode.config.check && !selectedNode.config.migration" class="panel-alert" type="info" show-icon message="当前任务没有额外高级配置" />
          </a-form>
          <template v-if="!selectedTask"><a-alert v-for="(issue, index) in issues.filter(item => item.node_id === selectedNode?.id)" :key="`${issue.code}-${index}`" type="warning" :message="issue.message" show-icon /></template>
          </div>
          <footer v-if="canUpdate" class="panel-property-actions" aria-label="任务配置操作">
            <span class="panel-save-state" role="status">{{ saveState }}</span>
            <a-button html-type="button" :disabled="saving" @click="closePanel">关闭</a-button>
            <a-button type="primary" html-type="button" :loading="saving" @click="requestTaskSave">保存</a-button>
          </footer>
        </template>

        <div v-else class="panel-empty"><CircleDot :size="28" /><strong>没有可编辑的内容</strong><p>关闭后重新选择阶段或任务。</p></div>
        </aside>
      </Transition>
    </div>

    <a-modal
      v-model:open="saveConfirmOpen"
      title="保存并更新已启用流水线？"
      centered
      :closable="!saveConfirmSubmitting"
      :keyboard="!saveConfirmSubmitting"
      :mask-closable="!saveConfirmSubmitting"
    >
      <p class="save-confirm-copy">{{ publicMode ? '更改将用于所有关联应用的新运行，正在执行的任务不受影响。' : '保存后对新运行生效，不影响正在执行的流水线。' }}</p>
      <template #footer>
        <a-button html-type="button" :disabled="saveConfirmSubmitting" @click="saveConfirmOpen = false">取消</a-button>
        <a-button type="primary" html-type="button" :loading="saveConfirmSubmitting" :disabled="!canUpdate" @click.stop="confirmSaveUpdate">保存并更新</a-button>
      </template>
    </a-modal>
    <a-modal
      :open="Boolean(deploymentShortcutTaskID)"
      title="是否保存为快捷部署方案？"
      centered
      :width="460"
      :closable="!deploymentShortcutChoice"
      :keyboard="!deploymentShortcutChoice"
      :mask-closable="false"
      @cancel="closeDeploymentShortcut"
    >
      <p class="save-confirm-copy">保存后可在其他部署任务中复用。</p>
      <a-form v-if="canCreateDeploymentPlan" layout="vertical">
        <a-form-item label="方案名称" html-for="deployment-shortcut-name" required>
          <a-input id="deployment-shortcut-name" v-model:value="deploymentShortcutName" :maxlength="128" :disabled="Boolean(deploymentShortcutChoice)" @pressEnter.prevent="confirmDeploymentShortcut('reusable')" />
        </a-form-item>
      </a-form>
      <p v-else class="save-confirm-copy">当前权限只允许保存任务。</p>
      <p v-if="taskSaveErrors[deploymentShortcutTaskID]" class="field-error" role="alert">{{ taskSaveErrors[deploymentShortcutTaskID] }}</p>
      <template #footer>
        <a-button html-type="button" :disabled="Boolean(deploymentShortcutChoice)" @click="closeDeploymentShortcut">取消</a-button>
        <a-button html-type="button" :loading="deploymentShortcutChoice === 'task'" :disabled="!canUpdate || deploymentShortcutChoice === 'reusable'" @click="confirmDeploymentShortcut('task')">直接保存（不需要）</a-button>
        <a-button type="primary" html-type="button" :loading="deploymentShortcutChoice === 'reusable'" :disabled="!canUpdate || !canCreateDeploymentPlan || !deploymentShortcutName.trim() || deploymentShortcutChoice === 'task'" @click="confirmDeploymentShortcut('reusable')">是</a-button>
      </template>
    </a-modal>
    <a-modal
      v-model:open="notificationChannelModalOpen"
      title="新建 Webhook 通知渠道"
      centered
      :width="720"
      :confirm-loading="notificationChannelSubmitting"
      ok-text="创建"
      cancel-text="取消"
      @ok="createNotificationChannel"
    >
      <a-form layout="vertical">
        <a-form-item label="渠道名称" required><a-input v-model:value="notificationChannelForm.name" :maxlength="128" placeholder="例如：研发群机器人" /></a-form-item>
        <a-form-item label="Webhook 地址" required><a-input v-model:value="notificationChannelForm.endpoint" placeholder="https://example.com/webhook" /></a-form-item>
        <a-form-item label="Bearer Token（可选）"><a-input-password v-model:value="notificationChannelForm.token" autocomplete="new-password" placeholder="只会加密保存，不会在页面回显" /></a-form-item>
        <a-checkbox v-model:checked="notificationChannelForm.allow_http">允许使用不安全的 HTTP 地址</a-checkbox>
        <a-divider class="notification-channel-template-divider">当前任务通知模板</a-divider>
        <a-form-item label="通知标题" required>
          <a-input v-model:value="notificationChannelForm.title" :maxlength="255" placeholder="请输入通知标题" @focus="notificationChannelTemplateTarget = 'title'" />
        </a-form-item>
        <a-form-item label="通知内容" required>
          <a-textarea v-model:value="notificationChannelForm.message" :rows="7" :maxlength="8192" placeholder="请输入通知内容" @focus="notificationChannelTemplateTarget = 'message'" />
        </a-form-item>
        <section class="node-notification-variables notification-channel-variables">
          <header><strong>流水线变量</strong><small>点击插入到最近编辑的标题或内容。未在模板中引用的变量不会加入通知内容。</small></header>
          <div>
            <button v-for="variable in notificationTemplateVariables" :key="variable.value" type="button" :title="`插入${variable.label}`" @click="insertNotificationChannelVariable(variable.value)">
              <code>{{ variable.value }}</code><span>{{ variable.label }}</span>
            </button>
          </div>
        </section>
        <p class="notification-channel-note">流水线执行时只会替换标题和内容中实际引用的变量。Webhook 请求还会包含投递所需的级别、来源和运行标识，不会包含仓库凭据或部署密钥。</p>
      </a-form>
    </a-modal>
    <DeploymentPlanView v-if="inlineDeploymentOpen&&selectedNode?.id===inlineDeploymentNodeID" :key="inlineDeploymentNodeID" inline v-model:inline-open="inlineDeploymentOpen" :inline-value="inlineDeploymentValue" :applicationID="applicationID" :applicationName="publicMode ? undefined : editorApplication?.name" :build-nodes="stages.flatMap(stage=>stage.tasks).filter(task=>task.type==='build')" :inline-kinds="selectedNode.config.deployment_plan_id && selectedNode.config.inline_deployment_plan ? [selectedNode.config.inline_deployment_plan.kind] : inlineDeploymentKinds(inlineDeploymentNodeID)" @save-inline="applyInlineDeployment"/>
    <WorkflowPresetModal :key="scopeIdentity()" v-model:open="presetOpen" :can-create="canCreate" :can-execute="canExecute" @created="openCreatedTemplate" />
  </section>
</template>

<style scoped>
.workflow-trigger-hint { display: block; margin-top: 6px; line-height: 1.5; color: var(--edo-muted); }
.operation-resources-status{display:flex;align-items:center;gap:8px;min-height:28px;font-size:12px;color:var(--edo-muted);overflow-wrap:anywhere}.operation-resources-status>[role="alert"]{color:var(--edo-button-danger-text)}
.linked-deployment-label{display:inline-flex;align-items:center;gap:8px}.linked-deployment-label>a{color:var(--edo-primary);text-decoration:none}.linked-deployment-label>a:hover{text-decoration:underline}.linked-deployment-label>a:focus-visible{outline:2px solid var(--edo-primary);outline-offset:3px}

.pipeline-editor-page { --pipeline-issue-color: #b42332; display: flex; height: calc(100dvh - 124px); min-height: 0; flex-direction: column; overflow: hidden; }
.resource-load-error { display: flex; flex: none; align-items: center; gap: 8px; padding: 6px 12px; color: var(--pipeline-issue-color); overflow-wrap: anywhere; }
:global([data-theme="dark"] .pipeline-editor-page) { --pipeline-issue-color: #ff929b; }
.pipeline-task-issues-entry { display: inline-flex; align-items: center; gap: 5px; min-height: 30px; padding: 3px 7px; border: 1px solid var(--edo-border); border-radius: 5px; color: var(--pipeline-issue-color); background: var(--edo-surface); cursor: pointer; font-size: 12px; }
.pipeline-task-issues-entry:focus-visible { outline: 2px solid var(--edo-primary); outline-offset: 2px; }
.pipeline-task-issues-entry:disabled { cursor: default; opacity: .6; }
.task-card-issue { grid-column: 1 / -1; display: flex; align-items: center; gap: 4px; padding: 0 2px 5px; border-bottom: 1px solid var(--edo-border); color: var(--pipeline-issue-color); font-size: 11px; }
.task-config-issues { padding: 12px 16px; border-bottom: 1px solid var(--edo-border); color: var(--pipeline-issue-color); }
.task-config-issues > div { display: flex; align-items: center; gap: 6px; font-size: 13px; }
.task-config-issues ul { margin: 6px 0 0; padding-left: 22px; font-size: 12px; line-height: 1.6; }
.task-config-issues li { overflow-wrap: anywhere; }
.pipeline-command { display: flex; min-height: 52px; align-items: center; justify-content: space-between; flex-wrap: wrap; gap: 8px 12px; padding: 7px 10px; }
.pipeline-command-main, .pipeline-command-actions, .board-toolbar > div { display: flex; align-items: center; gap: 8px; }
.pipeline-command { flex: 0 0 auto; }
.pipeline-command-main { min-width: 0; flex: 1 1 620px; flex-wrap: wrap; }
.pipeline-command-actions { min-width: 0; flex: 0 1 auto; flex-wrap: wrap; }
.pipeline-name-input { width: clamp(180px,22vw,300px); }
.pipeline-command svg, .board-toolbar svg { margin-right: 4px; vertical-align: -2px; }
.command-divider { width: 1px; height: 22px; background: var(--edo-border); }
.plan-switcher { display: flex; flex: 0 0 auto; align-items: center; gap: 8px; color: var(--edo-muted); font-size: 12px; white-space: nowrap; }
.plan-switcher :deep(.ant-select) { width: 230px; }
.named-option { display: grid; min-width: 0; gap: 2px; line-height: 1.35; }
.named-option strong, .named-option small { overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.named-option strong { color: var(--edo-text); font-size: 12px; font-weight: 600; }
.named-option small { color: var(--edo-muted); font-size: 10px; }
.save-indicator { display: flex; align-items: center; gap: 6px; color: var(--edo-muted); font-size: 12px; white-space: nowrap; }
.save-indicator i { width: 7px; height: 7px; border-radius: 50%; background: #2ab36d; }
.save-indicator.pending i { background: #e7a23b; animation: save-pulse 1.5s ease-in-out infinite; }
.save-indicator.failed i { background: #ed5c5c; }
.save-confirm-copy { margin: 8px 0 2px; color: var(--edo-muted); line-height: 1.7; }
.pipeline-studio { position: relative; min-height: 0; flex: 1 1 auto; margin-top: 10px; overflow: hidden; }
.pipeline-board-shell { display: grid; height: 100%; min-width: 0; overflow: hidden; grid-template-rows: 48px minmax(0,1fr) 40px; }
.board-toolbar, .board-footer { display: flex; align-items: center; justify-content: space-between; gap: 14px; padding: 0 12px; border-bottom: 1px solid var(--edo-border); }
.board-toolbar > div:first-child { min-width: 0; align-items: baseline; }
.board-toolbar strong { white-space: nowrap; }
.board-toolbar span, .board-footer { color: var(--edo-muted); font-size: 12px; }
.graph-view-pill { display: inline-flex; height: 28px; align-items: center; gap: 5px; padding: 0 10px; border: 1px solid var(--edo-primary); border-radius: 6px; color: var(--edo-primary) !important; background: var(--edo-primary-soft); font-weight: 600; }
.board-footer { border-top: 1px solid var(--edo-border); border-bottom: 0; }
.board-footer > div { display: flex; align-items: center; gap: 8px; }
.board-footer-tail { min-width: 0; justify-content: flex-end; }
.pipeline-records-link { display: inline-flex; flex: none; align-items: center; gap: 5px; padding: 4px 9px; border: 1px solid var(--edo-border); border-radius: 8px; color: var(--edo-primary); background: var(--edo-surface); text-decoration: none; }
.pipeline-records-link:hover { border-color: var(--edo-primary); background: var(--edo-primary-soft); }
.pipeline-records-link:focus-visible { outline: 2px solid var(--edo-primary); outline-offset: 2px; }
.pipeline-board-scroll { min-width: 0; overflow: auto; background: var(--edo-surface-soft); }
.pipeline-flow { --pipeline-insert-width: 28px; display: flex; width: max-content; min-width: 100%; min-height: 100%; align-items: stretch; padding-right: calc(var(--pipeline-insert-width) / 2); background: var(--edo-surface); }
.pipeline-source-column { width: 300px; flex: 0 0 300px; padding: 18px 20px; border-right: 1px solid var(--edo-border); background: var(--edo-surface-soft); }
.pipeline-source-column > header { display: flex; height: 34px; align-items: center; margin-bottom: 16px; }
.pipeline-source-column > header strong { font-size: 15px; }
.pipeline-source-column > p { margin: 12px 2px 0; color: var(--edo-muted); font-size: 11px; line-height: 1.55; }
.source-card { display: grid; width: 100%; min-width: 0; gap: 13px; padding: 16px; border: 1px solid var(--edo-border); border-radius: 7px; color: var(--edo-text); background: var(--edo-surface); box-shadow: 0 3px 10px rgb(25 35 55 / 7%); cursor: pointer; text-align: left; }
.source-card:hover, .source-card.selected { border-color: var(--edo-primary); box-shadow: 0 0 0 2px color-mix(in srgb,var(--edo-primary) 12%,transparent); }
.source-card.issue { box-shadow: inset 0 0 0 1px #e7a23b; }
.source-title, .source-repository { display: flex; min-width: 0; align-items: center; }
.source-title { justify-content: space-between; gap: 8px; }
.source-title strong, .source-card small { overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.source-title svg { flex: 0 0 auto; color: var(--edo-muted); }
.source-repository { gap: 9px; color: var(--edo-muted); }
.source-repository i { display: grid; width: 30px; height: 30px; place-items: center; border-radius: 6px; color: var(--edo-primary); background: var(--edo-primary-soft); }
.source-card small { display: block; color: var(--edo-muted); font-size: 11px; }
.source-meta { display: grid; min-width: 0; gap: 3px; }
.pipeline-stage-list {
  --pipeline-stage-header-height: 58px;
  --pipeline-task-line-offset: 51px;
  --pipeline-mainline-y: calc(var(--pipeline-stage-header-height) + var(--pipeline-task-line-offset));
  display: flex;
  min-height: 100%;
  align-items: stretch;
}
.pipeline-stage { position: relative; min-width: 270px; flex: 0 0 auto; border-right: 1px solid var(--edo-border); background: var(--edo-surface); transition: background .16s ease; }
.pipeline-stage.selected { background: color-mix(in srgb,var(--edo-primary) 3%,var(--edo-surface)); }
.pipeline-stage.issue { box-shadow: inset 0 2px 0 #e7a23b; }
.pipeline-stage > header { display: flex; height: var(--pipeline-stage-header-height); align-items: center; justify-content: space-between; gap: 12px; padding: 0 18px; }
.pipeline-stage > header > div { display: flex; min-width: 0; align-items: center; gap: 6px; }
.pipeline-stage > header strong { overflow: hidden; max-width: 240px; font-size: 14px; text-overflow: ellipsis; white-space: nowrap; }
.pipeline-stage > header small { color: var(--edo-muted); font-size: 10px; white-space: nowrap; }
.stage-drag-handle, .task-drag-handle { display: grid; padding: 2px; border: 0; color: var(--edo-muted); background: transparent; cursor: grab; }
.stage-edit { display: grid; padding: 3px; border: 0; color: var(--edo-muted); background: transparent; cursor: pointer; }
.stage-edit:hover { color: var(--edo-primary); }
.stage-insert { position: relative; z-index: 3; flex: 0 0 var(--pipeline-insert-width); width: var(--pipeline-insert-width); min-width: var(--pipeline-insert-width); align-self: stretch; margin: 0 calc(var(--pipeline-insert-width) / -2); padding: 0; border: 0; color: #fff; background: transparent; cursor: pointer; }
.stage-insert svg { position: absolute; z-index: 1; top: var(--pipeline-mainline-y); left: 50%; box-sizing: content-box; padding: 2px; border-radius: 3px; background: var(--edo-primary); transform: translate(-50%, -50%); }
.pipeline-task-list { position: relative; display: flex; min-height: 168px; align-items: center; flex-direction: column; gap: 22px; padding: 20px 38px 32px; }
.pipeline-task-list::before { position: absolute; top: var(--pipeline-task-line-offset); right: 0; left: 0; height: 1px; background: var(--edo-border); content: ''; }
.parallel-branch-frame { position: absolute; z-index: 0; top: var(--pipeline-task-line-offset); right: 38px; bottom: 63px; left: 38px; border: 1px solid var(--edo-border); border-top: 0; border-radius: 0 0 28px 28px; pointer-events: none; }
.pipeline-task-list.show-parallel-entry .parallel-branch-frame { bottom: 49px; }
.parallel-task-row { position: relative; z-index: 2; display: flex; width: 100%; min-height: 62px; align-items: center; justify-content: center; }
.parallel-task-row::before { position: absolute; z-index: -1; top: 50%; right: 0; left: 0; height: 1px; background: var(--edo-border); content: ''; }
.parallel-task-row:first-of-type::before,
.pipeline-task-list:not(.show-parallel-entry) .parallel-task-row:last-of-type::before { content: none; }
.pipeline-task-card { --task-color:var(--edo-primary); position: relative; z-index: 2; display: grid; width: min(100%, 224px); min-width: 0; min-height: 62px; align-items: center; grid-template-columns: max-content minmax(0, 1fr); gap: 8px; padding: 8px 11px; border: 1px solid var(--edo-border); border-radius: 7px; background: var(--edo-surface-soft); box-shadow: 0 3px 10px rgb(25 35 55 / 6%); cursor: pointer; }
.pipeline-task-card:has(> .task-drag-handle) { grid-template-columns: max-content max-content minmax(0, 1fr); padding-left: 5px; }
.pipeline-task-card:hover, .pipeline-task-card.selected { border-color: var(--task-color); background: var(--edo-surface); box-shadow: 0 0 0 2px color-mix(in srgb,var(--task-color) 12%,transparent); }
.pipeline-task-card:focus-visible { outline: 2px solid var(--edo-primary); outline-offset: 2px; }
.pipeline-task-card.disabled .task-icon { color: var(--edo-muted); background: var(--edo-surface-soft); }
.task-enabled-control { display: inline-flex; align-items: center; gap: 8px; color: var(--edo-muted); font-size: 12px; white-space: nowrap; }
.task-icon { display: grid; width: 32px; height: 32px; place-items: center; border-radius: 7px; color: var(--task-color); background: color-mix(in srgb,var(--task-color) 12%,var(--edo-surface)); }
.task-copy { min-width: 0; }
.task-copy small, .task-copy strong { display: block; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.task-copy strong { font-size: 12.5px; }
.task-copy small { margin-top: 4px; color: var(--edo-muted); font-size: 11px; }
.new-parallel-task-slot { position: relative; z-index: 3; width: 142px; height: 36px; padding: 0 14px; border: 1px solid color-mix(in srgb,var(--edo-primary) 32%,var(--edo-border)); border-radius: 6px; color: var(--edo-primary); background: var(--edo-surface); box-shadow: 0 4px 12px rgb(25 35 55 / 8%); cursor: pointer; font-size: 11.5px; font-weight: 600; animation: parallel-entry-in .18s ease-out; }
.new-parallel-task-slot:hover,.new-parallel-task-slot:focus-visible,.new-parallel-task-slot.active { outline: 0; border-color: var(--edo-primary); background: var(--edo-primary-soft); box-shadow: 0 0 0 2px color-mix(in srgb,var(--edo-primary) 10%,transparent),0 5px 14px rgb(25 35 55 / 10%); }
.new-task-slot { position: relative; z-index: 2; display: flex; width: 154px; min-width: 154px; min-height: 62px; align-items: center; justify-content: center; gap: 7px; padding: 8px 12px; border: 1px dashed color-mix(in srgb,var(--edo-muted) 38%,var(--edo-border)); border-radius: 7px; color: var(--edo-muted); background: color-mix(in srgb,var(--edo-surface) 92%,transparent); cursor: pointer; transition: border-color .16s ease,color .16s ease,background-color .16s ease,box-shadow .16s ease; }
.new-task-slot strong { font-size: 12.5px; font-weight: 600; }
.new-task-slot:hover,.new-task-slot:focus-visible,.new-task-slot.active { border-color: var(--edo-primary); outline: 0; color: var(--edo-primary); background: var(--edo-primary-soft); box-shadow: 0 0 0 2px color-mix(in srgb,var(--edo-primary) 10%,transparent); }
.empty-task-readonly { position: relative; z-index: 2; display: grid; width: 154px; min-height: 62px; place-items: center; border: 1px dashed var(--edo-border); border-radius: 7px; color: var(--edo-muted); background: var(--edo-surface); font-size: 11px; }
.stage-mode-note { margin: -16px 0 14px; color: var(--edo-muted); font-size: 10px; text-align: center; }
.first-stage { display: grid; width: 250px; min-height: 170px; place-items: center; align-content: center; align-self: flex-start; gap: 5px; margin: 18px; border: 1px dashed var(--edo-border); border-radius: 8px; color: var(--edo-muted); background: var(--edo-surface); cursor: pointer; }
.first-stage:hover { border-color: var(--edo-primary); color: var(--edo-primary); background: var(--edo-primary-soft); }
.first-stage strong, .first-stage span { display: block; }
.first-stage span { font-size: 11px; }
.pipeline-stage-ghost, .pipeline-task-ghost { opacity: .35; }
.pipeline-stage-chosen, .pipeline-task-chosen .pipeline-task-card { box-shadow: 0 12px 30px rgb(30 45 80 / 16%); }
.pipeline-side-panel { position: absolute; top: 0; right: 0; bottom: 0; z-index: 20; width: min(560px,calc(100% - 48px)); min-width: 0; overflow-x: hidden; overflow-y: auto; overscroll-behavior: contain; padding: 0; border-radius: 0 10px 10px 0; box-shadow: -12px 0 28px rgb(25 35 55 / 14%); }
.pipeline-side-panel.has-property-actions { display: flex; flex-direction: column; overflow: hidden; }
.pipeline-side-panel.has-property-actions > header { flex-shrink: 0; }
.panel-property-body { flex: 1; min-height: 0; overflow: auto; overscroll-behavior: contain; padding-bottom: 16px; }
.panel-property-body > :deep(.ant-form) { padding: 0 16px; }
.panel-property-body > :deep(.ant-alert) { margin: 12px 16px 0; }
.panel-property-actions { display: flex; flex-shrink: 0; align-items: center; gap: 8px; padding: 12px 16px; border-top: 1px solid var(--edo-border); background: var(--edo-surface); }
.panel-save-state { flex: 1; min-width: 0; color: var(--edo-muted); font-size: 12px; }
.pipeline-side-panel :deep(.build-plan-fields .ant-form-item) { margin-bottom: 0; }
.pipeline-panel-enter-active,.pipeline-panel-leave-active { transition: opacity .18s ease,transform .22s cubic-bezier(.22,.61,.36,1); }
.pipeline-panel-enter-from,.pipeline-panel-leave-to { opacity: 0; transform: translateX(24px); }
.pipeline-side-panel > header { position: sticky; top: 0; z-index: 4; display: flex; min-height: 58px; align-items: center; justify-content: space-between; gap: 10px; margin-bottom: 14px; padding: 10px 16px; border-bottom: 1px solid var(--edo-border); background: var(--edo-surface); }
.pipeline-side-panel > header small, .pipeline-side-panel > header strong { display: block; }
.pipeline-side-panel > header small { margin-bottom: 2px; color: var(--edo-muted); font-size: 10px; }
.panel-header-actions { display: flex; align-items: center; }
.task-library-entry { margin-inline: 12px 6px; }
@media (max-width: 430px) {
  .pipeline-side-panel > header:has(.task-enabled-control) { padding-inline: 12px; flex-wrap: wrap; }
  .task-enabled-control > span { display: none; }
  .panel-header-actions:has(.task-enabled-control) .ant-btn-text { padding-inline: 8px; }
}
.pipeline-side-panel > :deep(.ant-input-affix-wrapper) { width: calc(100% - 32px); margin: 0 16px; }
.task-category-tabs { max-width: calc(100% - 32px); margin: 12px 16px 2px; overflow-x: auto; scrollbar-width: none; }
.task-library { margin-top: 14px; padding: 0 16px; }
.task-library section + section { margin-top: 16px; }
.task-library h4 { margin: 0 0 7px; color: var(--edo-muted); font-size: 11px; font-weight: 600; }
.task-library-grid { display: grid; grid-template-columns: repeat(2,minmax(0,1fr)); gap: 9px; }
.task-library button { display: grid; width: 100%; min-height: 80px; align-items: center; grid-template-columns: 38px minmax(0,1fr) 20px; gap: 9px; padding: 10px; border: 1px solid var(--edo-border); border-radius: 7px; color: var(--edo-text); background: var(--edo-surface); cursor: pointer; text-align: left; }
.task-library button:hover { border-color: var(--edo-primary); background: var(--edo-primary-soft); }
.task-library button:disabled { cursor: not-allowed; opacity: .5; }
.task-library button > span:first-child { display: grid; width: 38px; height: 38px; place-items: center; border-radius: 9px; }
.task-library button strong, .task-library button small { display: block; }
.task-library button small { margin-top: 3px; color: var(--edo-muted); font-size: 10.5px; line-height: 1.35; }
.task-library button > svg { color: var(--edo-primary); }
.template-shortcuts { display: grid; gap: 7px; margin: 18px 16px; padding-top: 14px; border-top: 1px solid var(--edo-border); }
.template-shortcuts > strong { color: var(--edo-muted); font-size: 11px; }
.template-shortcuts button { display: grid; align-items: center; grid-template-columns: 24px minmax(0,1fr); gap: 7px; padding: 7px 8px; border: 0; border-radius: 7px; color: var(--edo-text); background: var(--edo-surface-soft); cursor: pointer; text-align: left; }
.template-shortcuts button:hover { color: var(--edo-primary); background: var(--edo-primary-soft); }
.template-shortcuts button:disabled { cursor: not-allowed; opacity: .5; }
.template-shortcuts b, .template-shortcuts small { display: block; }
.template-shortcuts small { color: var(--edo-muted); font-size: 10px; }
.panel-tabs { max-width: calc(100% - 32px); margin: 0 16px 16px; }
.panel-section-title { margin: 0 16px 14px; color: var(--edo-text); font-size: 13px; font-weight: 600; }
.deployment-start-options { display: flex; flex-wrap: wrap; gap: 6px; }
.deployment-start-options :deep(.ant-btn) { display: inline-flex; align-items: center; gap: 6px; padding-inline: 9px; }
@media (max-width: 559px) {
  .deployment-start-options { display: grid; grid-template-columns: repeat(auto-fit, minmax(min(100%, 155px), 1fr)); max-width: 400px; }
}
.pipeline-side-panel .edo-drawer-section-heading { margin-top: 0; }
.deployment-basic-info :deep(.kubernetes-deployment-basics) { margin-bottom: 14px; }
.panel-section { padding: 0 16px; }
.panel-section h4 { display: flex; align-items: center; gap: 6px; margin: 0 -16px 14px; padding: 9px 16px; color: var(--edo-text); background: var(--edo-primary-soft); }
.pipeline-side-panel > :deep(.ant-form) { padding: 0 16px; }
.pipeline-side-panel :deep(.ant-form-item) { margin-bottom: 13px; }
.pipeline-side-panel :deep(.pipeline-deploy-fields .ant-form-item), .pipeline-side-panel :deep(.deployment-plan-reference .ant-form-item) { margin-bottom: 0; }
.pipeline-side-panel :deep(.ant-checkbox-wrapper) { display: flex; margin: 5px 0; }
.resource-picker { display: flex; align-items: center; gap: 6px; }
.resource-picker :deep(.ant-select) { min-width: 0; flex: 1; }
.resource-picker :deep(.ant-btn) { flex-shrink: 0; }
.resource-picker :deep(.ant-btn-link) { padding-inline: 4px; }
.resource-create { width: 34px; flex: 0 0 34px; padding: 0; }
.node-notification-section { margin: 0 -16px; }
.node-notification-section .node-notification-header { margin: 0; min-height: 43px; padding-block: 8px; flex-wrap: wrap; }
.node-notification-header > span { display: flex; align-items: center; gap: 7px; margin-left: auto; }
.node-notification-header small { color: var(--edo-muted); font-size: 11px; font-weight: 400; }
.build-advanced-fields { margin-top: 14px; }
.node-notification-alert { margin: 12px 16px 0; }
.node-notification-list { display: grid; gap: 10px; padding: 12px 16px 0; }
.node-notification-rule { padding: 11px 12px; border: 1px solid var(--edo-border); border-radius: 7px; background: var(--edo-surface-soft); }
.node-notification-rule-head { display: grid; align-items: center; grid-template-columns: minmax(0,1fr) auto auto; gap: 5px; margin-bottom: 9px; }
.node-notification-timing { display: flex; align-items: center; gap: 12px; margin-bottom: 10px; color: var(--edo-muted); font-size: 11px; }
.node-notification-timing :deep(.ant-checkbox-wrapper) { margin: 0; }
.node-notification-rule :deep(.ant-form-item) { margin-bottom: 9px; }
.node-notification-variables { overflow: hidden; border: 1px solid var(--edo-border); border-radius: 7px; background: var(--edo-surface); }
.node-notification-variables > header { padding: 8px 9px 7px; border-bottom: 1px solid var(--edo-border); }
.node-notification-variables > header strong, .node-notification-variables > header small { display: block; }
.node-notification-variables > header strong { color: var(--edo-text); font-size: 11px; }
.node-notification-variables > header small { margin-top: 2px; color: var(--edo-muted); font-size: 9.5px; line-height: 1.45; }
.node-notification-variables > div { display: grid; grid-template-columns: repeat(2,minmax(0,1fr)); gap: 5px; padding: 8px; }
.node-notification-variables button { min-width: 0; padding: 6px 7px; border: 1px solid transparent; border-radius: 6px; color: var(--edo-text); background: var(--edo-surface-soft); cursor: pointer; text-align: left; transition: border-color 140ms ease,background-color 140ms ease; }
.node-notification-variables button:hover { border-color: color-mix(in srgb,var(--edo-primary) 36%,var(--edo-border)); background: var(--edo-primary-soft); }
.node-notification-variables button:disabled { cursor: not-allowed; opacity: .5; }
.node-notification-variables code, .node-notification-variables button span { display: block; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.node-notification-variables code { color: var(--edo-primary); font-size: 9.5px; }
.node-notification-variables button span { margin-top: 2px; color: var(--edo-muted); font-size: 9px; }
.notification-channel-template-divider { margin: 20px 0 16px; }
.notification-channel-variables { margin-top: -2px; }
.notification-channel-variables > div { grid-template-columns: repeat(3,minmax(0,1fr)); }
.node-notification-empty { margin: 12px 16px 0; padding: 18px 12px; border: 1px dashed var(--edo-border); border-radius: 7px; color: var(--edo-muted); background: var(--edo-surface-soft); font-size: 11px; text-align: center; }
.node-notification-divider { margin: 16px 0; }
.notification-channel-note { margin: 12px 0 0; color: var(--edo-muted); font-size: 11px; line-height: 1.6; }
@media (max-width: 760px) { .notification-channel-variables > div { grid-template-columns: repeat(2,minmax(0,1fr)); } }
.panel-alert { margin: 12px 16px; }
.panel-note { margin: 0 16px 16px; color: var(--edo-muted); font-size: 11px; line-height: 1.55; }
.panel-empty { display: grid; min-height: 360px; place-items: center; align-content: center; color: var(--edo-muted); text-align: center; }
.panel-empty strong { margin-top: 12px; color: var(--edo-text); }
.panel-empty p { margin: 5px 8px 16px; }
.pipeline-empty { min-height: 260px; padding: 24px; }
.pipeline-studio.immersive { position: fixed; inset: 0; z-index: 1000; height: 100vh; min-height: 0; margin: 0; background: var(--edo-bg); }
.pipeline-studio.immersive .pipeline-board-shell, .pipeline-studio.immersive .pipeline-side-panel { border-radius: 0; }
@keyframes save-pulse { 50% { opacity: .35; transform: scale(.7); } }
@keyframes parallel-entry-in { from { opacity: 0; transform: translate(-50%,-5px); } }
@media(prefers-reduced-motion:reduce){.new-parallel-task-slot{animation:none}.pipeline-panel-enter-active,.pipeline-panel-leave-active{transition:none}}
@media(max-width:1200px){.plan-switcher>span{display:none}.plan-switcher:deep(.ant-select){width:210px}.pipeline-name-input{width:180px}}
@media(max-width:1000px){.pipeline-side-panel{top:0;right:0;bottom:0;width:min(560px,100%);max-height:none;border-radius:0 10px 10px 0}.pipeline-studio.immersive .pipeline-side-panel{border-radius:0}}
@media(max-width:760px){.pipeline-editor-page{height:calc(100dvh - 108px)}.pipeline-command{align-items:flex-start;flex-direction:column}.pipeline-command-main{flex:0 1 auto}.pipeline-command-main,.pipeline-command-actions{width:100%;flex-wrap:wrap}.pipeline-name-input{width:min(100%,260px)}.plan-switcher:deep(.ant-select){width:180px}.board-toolbar>div:first-child span,.board-footer small{display:none}.pipeline-source-column{width:245px;flex-basis:245px}.pipeline-side-panel{width:100%;border-radius:0}.task-library-grid{grid-template-columns:1fr}}
</style>
