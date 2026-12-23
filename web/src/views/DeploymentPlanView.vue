<script setup lang="ts">
import KubernetesDeploymentTemplateFields from '@/components/KubernetesDeploymentTemplateFields.vue'
import {defaultKubernetesDeployment,kubernetesResourceName,kubernetesDeploymentRuntimeError} from '@/utils/kubernetesDeployment'
import { computed, onBeforeUnmount, onMounted, reactive, ref, watch } from 'vue'
import { message } from 'ant-design-vue'
import { FileUp, Plus, RefreshCw, Trash2 } from 'lucide-vue-next'
import { useI18n } from 'vue-i18n'
import { useRoute, useRouter } from 'vue-router'

import client from '@/api/client'
import { useApplicationOperationResources, mergeApplicationResourceOptions } from '@/composables/useApplicationOperationResources'
import DeploymentFieldHelp from '@/components/DeploymentFieldHelp.vue'
import DeploymentExecutionFields from '@/components/DeploymentExecutionFields.vue'
import DeploymentScriptEditor from '@/components/DeploymentScriptEditor.vue'
import { deploymentInfrastructureOptions, deploymentNamespaceOptions, namespaceOutsideGrant } from '@/api/projectInfrastructureAuthorization'
import { environmentIDsOf, type InfrastructureEnvironment, type InfrastructureHost, type InfrastructureHostOption } from '@/api/infrastructure'
import DeploymentHostSelection from '@/components/DeploymentHostSelection.vue'
import {deploymentHostUnavailableReason} from '@/utils/deploymentHostAvailability'
import { savedDeploymentRegistry } from '@/utils/deploymentExecution'
import { apiErrorMessage, type ResourceRecord } from '@/api/resources'
import YamlCodeEditor from '@/components/YamlCodeEditor.vue'
import KubernetesClusterSelect from '@/components/KubernetesClusterSelect.vue'
import { readKubeYaml } from '@/utils/kubernetesYaml'
import DeliveryDefaultsDrawer from '@/components/DeliveryDefaultsDrawer.vue'
import PageToolbar from '@/components/PageToolbar.vue'
import ResourceDetailDrawer from '@/components/ResourceDetailDrawer.vue'
import ResourceRowActions from '@/components/ResourceRowActions.vue'
import { useResourceList } from '@/utils/resourceList'
import RuntimeBrandIcon from '@/components/RuntimeBrandIcon.vue'
import { useAuthStore } from '@/stores/auth'
import { formatDateTime } from '@/utils/time'
import { deploymentTargetEn, deploymentTargetZh } from '@/locales/deploymentTarget'
import { asyncConfirm } from '@/utils/asyncConfirm'
import '@/styles/plan-list.css'
import type {WorkflowDeploymentPlan, DeploymentExecutionConfig, WorkflowNode} from '@/types/pipeline'
const props=defineProps<{inline?:boolean;inlineOpen?:boolean;inlineValue?:WorkflowDeploymentPlan;inlineKinds?:string[];applicationID?:string;applicationName?:string;buildNodes?:WorkflowNode[]}>()
const registryHost=ref<HTMLElement>()
const legacySelectionID=ref('')
const emit=defineEmits<{'save-inline':[value:WorkflowDeploymentPlan];'update:inlineOpen':[value:boolean]}>()

type PlanKind = 'script' | 'docker' | 'compose' | 'compose_stack' | 'kubernetes'
type Platform = 'ssh' | 'docker' | 'kubernetes'

interface DeploymentTarget {
  host_ids?: string[]
  id: string
  platform: Platform
  environment_id: string
  host_id: string
  runtime_id: string
  working_directory: string
  namespace: string
  workload_name: string
  container_name: string
  rollout_timeout: number
}

interface DeploymentPlan extends ResourceRecord {
  execution_config?: DeploymentExecutionConfig
  id: string
  name: string
  kind: PlanKind
  description: string
  created_at?: string
  updated_at?: string
  script?: string
  compose_yaml?: string
  service_name?: string
  docker_config?: DockerContainerConfig
  timeout_seconds: number
  deployment_target_id?: string
  deployment_target?: DeploymentTarget
  is_active: boolean
}

interface DockerPortMapping {
  host_ip: string
  host_port?: number
  container_port?: number
  protocol: 'tcp' | 'udp'
}

interface DockerEnvironmentVariable {
  name: string
  value: string
}

interface DockerVolumeMount {
  type: 'volume'
  source: string
  target: string
  read_only: boolean
}

interface DockerHealthCheck {
  enabled: boolean
  command: string[]
  interval_seconds: number
  timeout_seconds: number
  retries: number
  start_period_seconds: number
}

interface DockerContainerConfig {
  port_mappings: Array<{ host_ip?: string; host_port: number; container_port: number; protocol?: string }>
  environment_variables: Record<string, string>
  volume_mounts: DockerVolumeMount[]
  network: string
  deployment_script?: string
  command?: string[]
  health_check: DockerHealthCheck
  restart_policy: string
}

interface Runtime {
  id: string
  name: string
  host_id?: string
  host?: string
  api_server?: string
  default_namespace?: string
  all_namespaces?: boolean
  namespaces?: string[]
  local?: boolean
  k3d?: boolean
  is_active: boolean
}

interface DeploymentDraft {
  host_ids?: string[]
  execution_config?: DeploymentExecutionConfig
  script: string
  compose_yaml: string
  service_name: string
  environment_id: string
  host_id: string
  working_directory: string
  runtime_id: string
  namespace: string
  workload_name: string
  container_name: string
  docker_port_mappings: DockerPortMapping[]
  docker_environment_variables: DockerEnvironmentVariable[]
  docker_volume_mounts: DockerVolumeMount[]
  docker_network: string
  docker_deployment_script: string
  docker_health_enabled: boolean
  docker_health_command: string
  docker_health_interval: number
  docker_health_timeout: number
  docker_health_retries: number
  docker_health_start_period: number
  timeout_seconds: number
}

const auth = useAuthStore()
const { t, locale } = useI18n()
const { t: targetT } = useI18n({ messages: { 'zh-CN': { deploymentTarget: deploymentTargetZh }, 'en-US': { deploymentTarget: deploymentTargetEn } } })
const route = useRoute()
const router = useRouter()
const plans = ref<DeploymentPlan[]>([])
const projectHosts = ref<InfrastructureHost[]>([])
const projectEnvironments = ref<InfrastructureEnvironment[]>([])
const projectDocker = ref<Runtime[]>([])
const projectClusters = ref<Runtime[]>([])
const operationResources = useApplicationOperationResources()
const assignedApplication = computed(() => Boolean(props.inline && operationResources?.restricts(props.applicationID)))
const hosts = computed(() => mergeApplicationResourceOptions<InfrastructureHostOption>(projectHosts.value, assignedApplication.value ? operationResources?.rows('hosts', props.applicationID) : [], assignedApplication.value))
const environments = computed(() => mergeApplicationResourceOptions<Omit<InfrastructureEnvironment,'hosts'> & {hosts:InfrastructureHostOption[]}>(projectEnvironments.value, assignedApplication.value ? operationResources?.rows('environments', props.applicationID) : [], assignedApplication.value))
const docker = computed(() => mergeApplicationResourceOptions<Runtime>(projectDocker.value, assignedApplication.value ? operationResources?.rows('docker_endpoints', props.applicationID) : [], assignedApplication.value))
const clusters = computed(() => mergeApplicationResourceOptions<Runtime>(projectClusters.value, assignedApplication.value ? operationResources?.rows('clusters', props.applicationID) : [], assignedApplication.value))
const { detailOpen, selected: detailPlan, openDetails } = useResourceList(() => plans.value)
const selectedPlanID = ref('')
const pageState = reactive({ current: 1, pageSize: 10 })
const tooltipDelay = 0.1
const planPagination = computed(() => ({
  ...pageState,
  showSizeChanger: true,
  pageSizeOptions: ['10', '20', '50', '100'],
  showTotal: (total: number) => t('planList.total', { count: total }),
}))
const planColumns = computed(() => [
  { key: 'name', title: t('planList.deploymentName'), width: 250 },
  { key: 'status', title: t('planList.status'), width: 90 },
  { key: 'kind', title: t('planList.mode'), width: 150 },
  { key: 'environment', title: t('deploymentList.environment'), width: 150 },
  { key: 'destination', title: t('planList.destination'), width: 200 },
  { key: 'configuration', title: t('deploymentList.configuration'), width: 260 },
  { key: 'timeout', title: t('planList.timeout'), width: 105 },
  { key: 'updated', title: t('planList.updated'), width: 155 },
  { key: 'actions', title: t('planList.actions'), width: 190, fixed: 'right' as const, align: 'right' as const },
])
let revealedPlanID = ''

function revealPlan(id: string) {
  const index = plans.value.findIndex(plan => plan.id === id)
  if (index < 0) return false
  pageState.current = Math.floor(index / pageState.pageSize) + 1
  selectedPlanID.value = id
  return true
}

function changePlanPage(page: { current?: number; pageSize?: number }) {
  const pageSize = page.pageSize || pageState.pageSize
  pageState.current = pageSize === pageState.pageSize ? page.current || 1 : 1
  pageState.pageSize = pageSize
  selectedPlanID.value = ''
}

function planRowClass(plan: DeploymentPlan) {
  return `plan-table-row${selectedPlanID.value === plan.id ? ' is-current' : ''}`
}

watch(() => ({ ids: plans.value.map(plan => plan.id), requested: route.query.plan }), ({ ids, requested }) => {
  if (!ids.includes(selectedPlanID.value)) selectedPlanID.value = ''
  pageState.current = Math.min(pageState.current, Math.max(1, Math.ceil(ids.length / pageState.pageSize)))
  if (typeof requested !== 'string' || !requested) revealedPlanID = ''
  else if (requested !== revealedPlanID && revealPlan(requested)) revealedPlanID = requested
})
const defaultsOpen = ref(false)
const defaultPlanID = ref('')
const defaultKind = ref<PlanKind>('docker')
const canDefaults = computed(() => auth.canAny(['workflow.read']) && auth.canAny(['deployment_plan.read']))
function openDefaults(plan?: DeploymentPlan) { if (plan?.kind === 'compose_stack') { message.info('Docker Compose 请在应用中配置发布流程'); return } defaultPlanID.value = plan?.id || ''; defaultKind.value = plan?.kind || 'docker'; defaultsOpen.value = true }
const formOpen = ref(false)
const kubernetesEditorError=ref('')
const editingID = ref('')
const loading = ref(false)
type PlanResource = 'plans' | 'hosts' | 'environments' | 'docker' | 'clusters'
const resourceLabels:Record<PlanResource,string>={plans:'部署方案',hosts:'执行主机',environments:'主机组',docker:'Docker 运行时',clusters:'Kubernetes 集群'}
const resourcePending=ref<Partial<Record<PlanResource,boolean>>>({}),resourceErrors=ref<Partial<Record<PlanResource,string>>>({})
const resourceRequests=new Map<PlanResource,{scope:string;controller:AbortController;promise:Promise<void>;again:boolean}>()
function cancelResourceReads(){for(const request of resourceRequests.values())request.controller.abort();resourceRequests.clear();resourcePending.value={};resourceErrors.value={}}

const saving = ref(false)
const testing = ref(false)
const mutatingID = ref('')
const selectedProject = ref(typeof localStorage === 'undefined' ? '' : localStorage.getItem('edo.project') || '')
const planScope = computed(() => JSON.stringify([auth.user?.id, auth.user?.department_id, auth.user?.project_id, auth.user?.is_superuser, [...(auth.user?.permissions || [])].sort(), selectedProject.value]))
const editorIdentity = computed(() => JSON.stringify([auth.user?.id, auth.user?.department_id, auth.user?.project_id, selectedProject.value]))
let formRevision = 0
let formRequest: AbortController | undefined
let mutationDialog: ReturnType<typeof asyncConfirm> | undefined
let disposed = false, refreshRevision = 0
const loadedPlanScope = ref('')
function scopeKey() { return JSON.stringify([planScope.value, typeof localStorage === 'undefined' ? '' : localStorage.getItem('edo.project') || '']) }
function syncProject() { selectedProject.value = typeof localStorage === 'undefined' ? '' : localStorage.getItem('edo.project') || '' }
function resetMutation() { cancelResourceReads(); mutationDialog?.destroy(); mutationDialog = undefined; mutatingID.value = ''; refreshRevision++; loading.value = false }
watch([planScope, () => auth.authorizationReady], () => {
  resetMutation(); plans.value = []; projectHosts.value = []; projectEnvironments.value = []; projectDocker.value = []; projectClusters.value = []
  if (!disposed && selectedProject.value && auth.user?.project_id === selectedProject.value && auth.canAny([props.inline?'workflow.update':'deployment_plan.read'])) void refresh()
}, { flush: 'sync' })
const composeFileInput = ref<HTMLInputElement>()
const deploymentDrafts: Partial<Record<PlanKind, DeploymentDraft>> = {}
const defaultComposeYAML = 'services:\n  app:\n    restart: unless-stopped\n'

function emptyExecution(kind:PlanKind):DeploymentExecutionConfig { return kind==='kubernetes'?{kubernetes:defaultKubernetesDeployment(),deployment_input_version:1,deployment_inputs:[]}:kind==='compose_stack' ? {compose:{tag_variable:'${EDO_IMAGE_TAG}',use_sudo:false,adopt_existing:false}} : {} }
function cloneExecution(value?:DeploymentExecutionConfig):DeploymentExecutionConfig|undefined { return value===undefined ? undefined : JSON.parse(JSON.stringify(value)) }
const form = reactive({
  execution_config: {} as DeploymentExecutionConfig | undefined,
  reusable: true,
  name: '',
  description: '',
  kind: 'docker' as PlanKind,
  script: '',
  compose_yaml: defaultComposeYAML,
  service_name: '',
  environment_id: '',
  host_ids: undefined as string[] | undefined,
  host_id: '',
  working_directory: '',
  runtime_id: '',
  namespace: 'default',
  workload_name: '',
  container_name: '',
  docker_port_mappings: [emptyDockerPort()] as DockerPortMapping[],
  docker_environment_variables: [] as DockerEnvironmentVariable[],
  docker_volume_mounts: [] as DockerVolumeMount[],
  docker_network: 'bridge',
  docker_deployment_script: '',
  docker_health_enabled: false,
  docker_health_command: '',
  docker_health_interval: 30,
  docker_health_timeout: 5,
  docker_health_retries: 3,
  docker_health_start_period: 10,
  timeout_seconds: 600,
})

const kindOptions: Array<{ value: PlanKind; label: string; hint: string }> = [
  { value: 'script', label: '主机脚本', hint: '通过 SSH 执行部署脚本。上游文件制品先暂存到目标主机，脚本可用 ${EDO_ARTIFACT_PATH} 读取文件，并用 ${EDO_ARTIFACT_DIGEST} 校验摘要。' },
  { value: 'docker', label: 'Docker 容器', hint: '选择上游构建镜像，或从镜像仓库指定镜像与 Tag。部署时固定镜像 Digest，按已保存的参数创建或更新容器。' },
  { value: 'compose_stack', label: 'Docker Compose', hint: '按 compose.yaml 中配置的镜像和服务部署' },
  { value: 'kubernetes', label: 'Kubernetes', hint: '配置可复用的工作负载、资源、网络和健康检查参数；方案可设置默认镜像仓库，镜像与 Tag 在流水线部署阶段设置。' },
]
const kindNames: Record<PlanKind, string> = { ...Object.fromEntries(kindOptions.map(item => [item.value, item.label])), compose: 'Docker Compose' } as Record<PlanKind, string>
function planIcon(kind: PlanKind) { return kind === 'compose_stack' ? 'docker' : planPlatform(kind) }
function kindName(plan: DeploymentPlan) { return kindNames[plan.kind] }
function composeSourceKind(source: NonNullable<DeploymentExecutionConfig['compose_source']>) {
  return source.kind === 'repository' ? '代码仓库' : source.kind === 'upstream' ? '上游构建产物' : '配置文件'
}
function composeSourcePath(source: NonNullable<DeploymentExecutionConfig['compose_source']>) {
  return source.kind === 'upstream' ? `${source.artifact_reference}/${source.path}` : source.path
}
const canCreate = computed(() => auth.canAny([props.inline?'workflow.update':'deployment_plan.create']))
const canUpdate = computed(() => auth.canAny([props.inline?'workflow.update':'deployment_plan.update']))
const canDelete = computed(() => auth.canAny(['deployment_plan.delete']))
function canUseForm() {
  return !disposed && Boolean(auth.user?.id && selectedProject.value) && auth.user?.project_id === selectedProject.value
    && auth.canAny([props.inline?'workflow.read':'deployment_plan.read']) && (editingID.value ? canUpdate.value : canCreate.value)
}
watch([editorIdentity, () => auth.canAny(['deployment_plan.read']), canCreate, canUpdate], ([identity], [previousIdentity]) => {
  if (formOpen.value && (identity !== previousIdentity || !canUseForm())) formOpen.value = false
}, { flush: 'sync' })
watch(formOpen, open => { if (!open) { reset();if(props.inline&&props.inlineOpen)emit('update:inlineOpen',false) } }, { flush: 'sync' })
const platform = computed<Platform>(() => planPlatform(form.kind))
const canReadHosts = computed(() => auth.canAny(['cluster.read', 'deployment.read']))
const canReadEnvironments = computed(() => auth.canAny(['deployment.read']))
const canReadRuntimes = computed(() => auth.canAny(['cluster.read']))
const canTestInfrastructure = computed(() => auth.canAny(['cluster.execute']) && !assignedApplication.value)
const targetResourceKeys=computed<PlanResource[]>(()=>form.reusable?[]:form.kind==='kubernetes'?['clusters']:['hosts','environments',...(['docker','compose'].includes(form.kind)?['docker' as const]:[])])
const targetOptionsPending=computed(()=>assignedApplication.value ? Boolean(operationResources?.loading.value) : targetResourceKeys.value.some(key=>resourcePending.value[key]))
const targetOptionsFailed=computed(()=>assignedApplication.value ? Boolean(operationResources?.error.value) : targetResourceKeys.value.some(key=>resourceErrors.value[key]))

const environmentByID = computed(() => new Map(environments.value.map(item => [item.id, item])))
const hostByID = computed(() => new Map(hosts.value.map(item => [item.id, item])))
const dockerByID = computed(() => new Map(docker.value.filter(item => item.is_active).map(item => [item.id, item])))
const clusterByID = computed(() => new Map(clusters.value.filter(item => item.is_active).map(item => [item.id, item])))
const deploymentHostOptions = computed(()=>Object.fromEntries(environments.value.filter(group=>group.is_active).map(group=>[group.id,hosts.value.filter(host=>environmentIDsOf(host).includes(group.id))])))
const deploymentHostIssues = computed(()=>{const available=new Set(availableHosts.value.map(host=>host.id));return Object.fromEntries(hosts.value.filter(host=>!available.has(host.id)).map(host=>[host.id,deploymentHostUnavailableReason(host,form.kind)]))})
const environmentHosts = computed(() => hosts.value
  .filter(host => host.is_active && environmentIDsOf(host).includes(form.environment_id)))
const availableKindOptions = computed(() => kindOptions.map(option=>option.value==='compose_stack'&&form.kind==='compose'?{...option,value:'compose' as PlanKind}:option).filter(option=>(!props.inline||!props.inlineKinds||props.inlineKinds.includes(option.value))&&(form.reusable||environmentSupportsKind(option.value))))
const availableHosts = computed(()=>hosts.value.filter(host=>host.is_active&&hostSupportsKind(host,form.kind)))
const executionHosts = computed(() => {
  // 单主机方案已有明确目标。主机未分组或移组时，不能按当前组推断另一台主机。
  if (legacySelectionID.value && form.host_ids === undefined) {
    return availableHosts.value.filter(host => host.id === legacySelectionID.value)
  }
  return environmentHosts.value.filter(host => hostSupportsKind(host, form.kind))
})
const kubernetesRuntimeOptions = computed(() => {
  const options = [...clusterByID.value.values()].map(runtime => ({ value: runtime.id, label: runtime.name, disabled: false }))
  if (form.runtime_id && !clusterByID.value.has(form.runtime_id)) {
    const current = clusters.value.find(runtime => runtime.id === form.runtime_id)
    options.push({ value: form.runtime_id, label: current?.name || targetT('deploymentTarget.clusterUnavailable'), disabled: true })
  }
  return options
})
const namespaceOptions = computed(() => deploymentNamespaceOptions(clusterByID.value.get(form.runtime_id)))
const namespaceDenied = computed(() => namespaceOutsideGrant(namespaceOptions.value, form.namespace))
const executionTargetError = computed(() => {
  if (form.kind === 'kubernetes') {
    if (!canReadRuntimes.value) return targetT('deploymentTarget.clusterPermission')
    return form.runtime_id && !clusterByID.value.has(form.runtime_id) ? targetT('deploymentTarget.clusterUnavailable') : ''
  }
  const candidates = form.host_ids!==undefined ? availableHosts.value : executionHosts.value
  if (!candidates.length && legacySelectionID.value) return '原执行主机不可用，请重新选择执行主机'
  if (!candidates.length) return '当前主机组没有可用于所选部署方式的执行主机，请先调整主机组配置。'
  if (form.host_ids !== undefined) return form.host_ids.length && form.host_ids.every(id=>candidates.some(host=>host.id===id)) ? '' : '请选择可用的执行主机'
  if (candidates.length > 1) return '当前主机组有多台可用于所选部署方式的主机，无法唯一确定执行位置，请先调整主机组配置。'
  return ''
})

function planPlatform(kind: PlanKind): Platform {
  if (kind === 'script' || kind === 'compose_stack') return 'ssh'
  if (kind === 'kubernetes') return 'kubernetes'
  return 'docker'
}

function readyCapability(host: InfrastructureHostOption, kind: 'ssh' | 'docker' | 'kubernetes' | 'local_exec') {
  return host.capabilities.find(capability => capability.kind === kind && capability.status === 'ready')
}

function hostSupportsKind(host: InfrastructureHostOption, kind: PlanKind) {
  if (kind === 'compose_stack') return Boolean(readyCapability(host, host.mode === 'local' ? 'local_exec' : 'ssh') && readyCapability(host, 'docker')?.runtime_id)
  if (kind === 'script') return Boolean(readyCapability(host, host.mode === 'local' ? 'local_exec' : 'ssh'))
  if (kind === 'docker' || kind === 'compose') {
    const capability = readyCapability(host, 'docker')
    return Boolean(capability?.runtime_id && dockerByID.value.has(capability.runtime_id))
  }
  return false
}

function environmentSupportsKind(kind: PlanKind) {
  if (kind === 'kubernetes') return Boolean(clusterByID.value.size || (form.kind === kind && form.runtime_id))
  return hosts.value.some(host => host.is_active && hostSupportsKind(host, kind))
}

function targetCapabilityMatches(kind: PlanKind, hostID: string, runtimeID = '') {
  if (kind === 'kubernetes') return Boolean(runtimeID && clusterByID.value.has(runtimeID))
  const host = hostByID.value.get(hostID)
  if (!host || !host.is_active) return false
  if (kind === 'script' || kind === 'compose_stack') return hostSupportsKind(host, kind)
  const capability = readyCapability(host, 'docker')
  return Boolean(capability?.runtime_id && capability.runtime_id === runtimeID && hostSupportsKind(host, kind))
}

function emptyDockerPort(): DockerPortMapping {
  return { host_ip: '127.0.0.1', host_port: undefined, container_port: undefined, protocol: 'tcp' }
}

function emptyDockerHealthCheck(): DockerHealthCheck {
  return { enabled: false, command: [], interval_seconds: 30, timeout_seconds: 5, retries: 3, start_period_seconds: 10 }
}

function cloneDockerPorts(items: DockerPortMapping[]) {
  return items.map(item => ({ ...item }))
}

function cloneDockerVariables(items: DockerEnvironmentVariable[]) {
  return items.map(item => ({ ...item }))
}

function cloneDockerVolumes(items: DockerVolumeMount[]) {
  return items.map(item => ({ ...item }))
}

function commandLines(value: string) {
  return value.split('\n').map(item => item.trim()).filter(Boolean)
}

function targetOf(plan: DeploymentPlan) {
  return plan.deployment_target
}

function runtimeOf(plan: DeploymentPlan) {
  const target = targetOf(plan)
  if (!target) return undefined
  return target.platform === 'docker'
    ? docker.value.find(item => item.id === target.runtime_id)
    : clusters.value.find(item => item.id === target.runtime_id)
}

function destinationName(plan: DeploymentPlan) {
  const target = targetOf(plan)
  if (!target) return '尚未配置运行位置'
  if(target.host_ids?.length)return target.host_ids.map(id=>hostByID.value.get(id)?.name||'原执行主机不可用').join('、')
  const hostName = hostByID.value.get(target.host_id)?.name
  if (target.platform !== 'kubernetes' && hostName) return hostName
  const runtimeName = runtimeOf(plan)?.name
  if (runtimeName) return runtimeName
  const environmentName = environmentByID.value.get(target.environment_id)?.name
  if (environmentName) return environmentName
  if (target.platform === 'ssh') return hostName || '主机不可用'
  return target.platform === 'docker' ? 'Docker 运行时不可用' : 'Kubernetes 集群不可用'
}

function environmentName(plan: DeploymentPlan) {
  const id = targetOf(plan)?.environment_id
  if (!id) return t('deploymentList.noEnvironment')
  return environmentByID.value.get(id)?.name || t('deploymentList.environmentUnavailable')
}

function destinationAddress(plan: DeploymentPlan) {
  const target = targetOf(plan)
  if (!target) return t('deploymentList.noLocation')
  const host = hostByID.value.get(target.host_id)
  if (host) return host.mode === 'local' ? t('deploymentList.localExecution') : [host.address,host.ssh_port].filter(Boolean).join(':') || t('deploymentList.locationUnavailable')
  const runtime = runtimeOf(plan)
  if (runtime?.local) return t('deploymentList.localExecution')
  return runtime?.api_server || runtime?.host || t('deploymentList.locationUnavailable')
}

function deploymentConfiguration(plan: DeploymentPlan) {
  const target = targetOf(plan)
  if (!target) return { summary: t('deploymentList.noLocation'), detail: '' }
  if (plan.kind === 'compose_stack') return { summary: 'compose.yaml', detail: plan.execution_config ? '按部署方案配置启动服务' : '沿用原任务的启动配置' }
  if (plan.kind === 'script') return {
    summary: t('deploymentList.directory', { value: target.working_directory || t('deploymentList.homeDirectory') }),
    detail: t('deploymentList.savedScript'),
  }
  if (plan.kind === 'compose') return {
    summary: t('deploymentList.service', { value: plan.service_name || t('deploymentList.notConfigured') }),
    detail: t('deploymentList.composeFile'),
  }
  if (plan.kind === 'kubernetes') return {
    summary: t('deploymentList.workload', { value: target.workload_name || t('deploymentList.notConfigured') }),
    detail: t('deploymentList.kubernetesScope', { namespace: target.namespace || 'default', container: target.container_name || t('deploymentList.notConfigured') }),
  }
  const config = plan.docker_config
  if (config?.deployment_script?.trim()) return {
    summary: t('deploymentList.customCommand'),
    detail: t('deploymentList.customCommandHint'),
  }
  const ports = (config?.port_mappings || []).map(port => `${port.host_ip || '127.0.0.1'}:${port.host_port} → ${port.container_port}/${(port.protocol || 'tcp').toUpperCase()}`)
  return {
    summary: ports.length ? t('deploymentList.ports', { value: ports.join('；') }) : t('deploymentList.noPorts'),
    detail: t('deploymentList.configCounts', { variables: Object.keys(config?.environment_variables || {}).length, volumes: config?.volume_mounts?.length || 0 }),
  }
}

function updatedTime(plan: DeploymentPlan) {
  return formatDateTime(plan.updated_at || plan.created_at, locale.value)
}

function reset() {
  kubernetesEditorError.value=''
  legacySelectionID.value=''
  formRevision++
  formRequest?.abort()
  formRequest = undefined
  saving.value = false
  Object.assign(form, {
    execution_config: emptyExecution('docker'), reusable: true, name: '', description: '', kind: 'docker', script: '', compose_yaml: defaultComposeYAML, service_name: '',
    environment_id: '', host_ids: undefined, host_id: '', working_directory: '', runtime_id: '',
    namespace: 'default', workload_name: '', container_name: '', timeout_seconds: 600,
    docker_port_mappings: [emptyDockerPort()], docker_environment_variables: [], docker_volume_mounts: [],
    docker_network: 'bridge', docker_deployment_script: '', docker_health_enabled: false, docker_health_command: '',
    docker_health_interval: 30, docker_health_timeout: 5, docker_health_retries: 3, docker_health_start_period: 10,
  })
  for (const kind of kindOptions) delete deploymentDrafts[kind.value]
  editingID.value = ''
}

function readPlanResource(key:PlanResource):Promise<void>{
  if(disposed || assignedApplication.value && key !== 'plans')return Promise.resolve()
  const scope=scopeKey(),previous=resourceRequests.get(key)
  if(previous?.scope===scope){previous.again=true;return previous.promise}
  previous?.controller.abort()
  const controller=new AbortController()
  const allowed=()=>key==='plans'?auth.canAny([props.inline?'workflow.update':'deployment_plan.read']):key==='hosts'?canReadHosts.value:key==='environments'?canReadEnvironments.value:canReadRuntimes.value
  const current=()=>!disposed&&!controller.signal.aborted&&scope===scopeKey()&&resourceRequests.get(key)?.controller===controller&&allowed()
  if(!allowed())return Promise.resolve()
  resourcePending.value[key]=true;delete resourceErrors.value[key]
  const options={signal:controller.signal,headers:{'X-EDO-Project-ID':selectedProject.value}}
  const promise=(async()=>{
    try{
      switch(key){
        case 'plans':{const data=props.inline?await Promise.resolve([]):(await client.get<{deployment_plans:DeploymentPlan[]}>('/deployment-plans',options)).data.deployment_plans;if(current()){plans.value=data||[];loadedPlanScope.value=scope}break}
        case 'hosts':{const data=(await deploymentInfrastructureOptions(controller.signal)).hosts;if(current())projectHosts.value=data;break}
        case 'environments':{const data=(await deploymentInfrastructureOptions(controller.signal)).environments;if(current())projectEnvironments.value=data;break}
        case 'docker':{const data=(await deploymentInfrastructureOptions(controller.signal)).endpoints;if(current())projectDocker.value=data||[];break}
        case 'clusters':{const data=(await deploymentInfrastructureOptions(controller.signal)).clusters;if(current())projectClusters.value=data||[];break}
      }
    }catch(error){if(current())resourceErrors.value[key]=apiErrorMessage(error)}
    finally{const request=resourceRequests.get(key);if(request?.controller===controller){const again=current()&&request.again;resourceRequests.delete(key);delete resourcePending.value[key];if(again)void readPlanResource(key)}}
  })()
  resourceRequests.set(key,{scope,controller,promise,again:false})
  return promise
}
async function refresh() {
  if (disposed || !auth.canAny([props.inline?'workflow.update':'deployment_plan.read'])) return
  const scope = scopeKey(), revision = ++refreshRevision
  const current = () => !disposed && scope === scopeKey() && revision === refreshRevision
  loading.value = true
  for(const key of ['hosts','environments','docker','clusters'] as PlanResource[])void readPlanResource(key)
  try{await readPlanResource('plans')}
  finally{if(current())loading.value=false}
}

function create() {
  if (disposed || !auth.canAny(['deployment_plan.read']) || !canCreate.value || !selectedProject.value || auth.user?.project_id !== selectedProject.value) return
  reset()
  formOpen.value = true
}

function resourceViewHref(path: string, query: Record<string, string>) {
  return router.resolve({ path, query }).href
}

function beginEdit(plan: DeploymentPlan | undefined) {
  if (!canUpdate.value || !plan) return
  const currentPlan = plans.value.find(item => item.id === plan.id)
  if (!currentPlan) return
  detailOpen.value = false
  edit(currentPlan)
}

function legacyExecutionHandoff(plan:DeploymentPlan):DeploymentExecutionConfig|undefined {
  const handoff = window.history?.state?.deployment_execution_handoff
  if (handoff?.plan_id!==plan.id || handoff.user_id!==auth.user?.id || handoff.project_id!==auth.user?.project_id || typeof handoff.config_json!=='string') return undefined
  try { return JSON.parse(handoff.config_json) } catch { return undefined }
}
const executionPermission = computed(()=>props.inline ? 'workflow.update' : editingID.value ? 'deployment_plan.update' : 'deployment_plan.create')
const executionPlan = computed<WorkflowDeploymentPlan>(()=>({name:form.name,kind:form.kind,timeout_seconds:form.timeout_seconds,compose_yaml:form.compose_yaml,script:form.script,deployment_target:{platform:platform.value,environment_id:form.environment_id,working_directory:form.working_directory}}))
// 容器名称不再单独填写：使用部署镜像产物名称，未配置镜像时回退到 Deployment 名称。
function containerFromExecution(value?:DeploymentExecutionConfig){const image=value?.deployment_inputs?.find(input=>input.kind==='registry')?.image||'';return image?kubernetesResourceName((image.split('/').at(-1)||'').split(/[:@]/)[0]||''):''}
function updateExecution(value:DeploymentExecutionConfig) { if(!canUseForm())return;form.execution_config=value;if(form.kind==='kubernetes')form.container_name=containerFromExecution(value)||kubernetesResourceName(form.workload_name||'') }
function edit(plan: DeploymentPlan) {
  reset()
  for (const kind of kindOptions) delete deploymentDrafts[kind.value]
  const target = targetOf(plan)
  legacySelectionID.value=target?.host_ids==null?target?.host_id||'':''
  const dockerConfig = plan.docker_config
  const healthCheck = dockerConfig?.health_check || emptyDockerHealthCheck()
  const dockerPorts = (dockerConfig?.port_mappings || []).map(item => ({
    host_ip: item.host_ip || '127.0.0.1', host_port: item.host_port, container_port: item.container_port,
    protocol: item.protocol === 'udp' ? 'udp' as const : 'tcp' as const,
  }))
  Object.assign(form, {
    execution_config: cloneExecution(plan.execution_config || legacyExecutionHandoff(plan)),
    reusable: !plan.deployment_target_id,
    name: plan.name,
    description: plan.description || '',
    kind: plan.kind,
    script: plan.kind==='script' ? (plan.execution_config || legacyExecutionHandoff(plan))?.deployment_script || plan.script || '' : plan.script || '',
    compose_yaml: plan.execution_config?.compose_source ? '' : plan.compose_yaml || defaultComposeYAML,
    service_name: plan.kind === 'compose' ? plan.service_name || '' : '',
    environment_id: plan.kind === 'kubernetes' ? '' : target?.environment_id || '',
    host_ids: target?.host_ids ? [...target.host_ids] : undefined,
    host_id: target?.host_id || '',
    working_directory: target?.working_directory || '',
    runtime_id: target?.runtime_id || '',
    namespace: target?.namespace || 'default',
    workload_name: plan.kind === 'compose' ? '' : target?.workload_name || plan.service_name || '',
    // 容器名称跟随镜像产物；没有配置镜像时保留原值，避免打开方案就改写目标。
    container_name: containerFromExecution(plan.execution_config || legacyExecutionHandoff(plan)) || target?.container_name || '',
    docker_port_mappings: dockerPorts.length ? dockerPorts : [emptyDockerPort()],
    docker_environment_variables: Object.entries(dockerConfig?.environment_variables || {}).map(([name, value]) => ({ name, value })),
    docker_volume_mounts: (dockerConfig?.volume_mounts || []).map(item => ({
      type: 'volume' as const, source: item.source, target: item.target, read_only: item.read_only,
    })),
    docker_network: 'bridge',
    docker_deployment_script: dockerConfig?.deployment_script || '',
    docker_health_enabled: healthCheck.enabled,
    docker_health_command: (healthCheck.command || []).join('\n'),
    docker_health_interval: healthCheck.interval_seconds || 30,
    docker_health_timeout: healthCheck.timeout_seconds || 5,
    docker_health_retries: healthCheck.retries || 3,
    docker_health_start_period: healthCheck.start_period_seconds ?? 10,
    timeout_seconds: plan.timeout_seconds || target?.rollout_timeout || 600,
  })
  reconcileExecutionTarget()
  rememberDeploymentDraft(plan.kind)
  editingID.value = plan.id
  formOpen.value = true
}

function confirmPlanMutation(plan: DeploymentPlan, remove: boolean) {
  if (mutationDialog || mutatingID.value) return
  const { id, name, is_active: wasActive } = plan, active = !wasActive
  const scope = scopeKey(), project = selectedProject.value
  const permission = remove ? 'deployment_plan.delete' : 'deployment_plan.update'
  const current = () => !disposed && scope === scopeKey() && Boolean(project) && auth.user?.project_id === project && auth.canAny([permission]) && plans.value.some(item => item.id === id)
  if (!current()) return
  const release = () => { if (mutationDialog === dialog) mutationDialog = undefined }
  const dialog = asyncConfirm({
    title: `${remove ? '删除' : active ? '启用' : '停用'}部署方案“${name}”？`,
    content: remove ? '仍被流水线引用的方案不能删除。删除后保留运行历史。' : active ? '启用后，新流水线可以再次选择该方案。' : '停用后不能用于新运行，正在执行的流水线不受影响。',
    okText: remove ? '删除' : active ? '启用' : '停用', okType: remove ? 'danger' : 'primary', cancelText: '取消',
    isCurrent: current, onCancel: release, afterClose: release, onError: error => message.error(apiErrorMessage(error)),
    action: async signal => {
      if (!remove && plans.value.find(item => item.id === id)?.is_active !== wasActive) { dialog.destroy(); release(); return }
      mutatingID.value = id
      try {
        const options = { headers: { 'X-EDO-Project-ID': project }, signal }
        if (remove) await client.delete(`/deployment-plans/${id}`, options)
        else await client.patch(`/deployment-plans/${id}/status`, { active }, options)
        if (signal.aborted || !current()) return
        message.success(remove ? '部署方案已删除' : active ? '部署方案已启用' : '部署方案已停用')
        await refresh()
      } finally { if (scope === scopeKey() && mutationDialog === dialog) mutatingID.value = '' }
    },
  })
  mutationDialog = dialog
}

function confirmPlanStatus(plan: DeploymentPlan) { confirmPlanMutation(plan, false) }
function confirmDeletePlan(plan: DeploymentPlan) { confirmPlanMutation(plan, true) }

function currentDeploymentDraft(): DeploymentDraft {
  return {
    execution_config: cloneExecution(form.execution_config),
    script: form.script,
    compose_yaml: form.compose_yaml,
    service_name: form.service_name,
    environment_id: form.environment_id,
    host_ids: form.host_ids ? [...form.host_ids] : undefined,
    host_id: form.host_id,
    working_directory: form.working_directory,
    runtime_id: form.runtime_id,
    namespace: form.namespace,
    workload_name: form.workload_name,
    container_name: form.container_name,
    docker_port_mappings: cloneDockerPorts(form.docker_port_mappings),
    docker_environment_variables: cloneDockerVariables(form.docker_environment_variables),
    docker_volume_mounts: cloneDockerVolumes(form.docker_volume_mounts),
    docker_network: form.docker_network,
    docker_deployment_script: form.docker_deployment_script,
    docker_health_enabled: form.docker_health_enabled,
    docker_health_command: form.docker_health_command,
    docker_health_interval: form.docker_health_interval,
    docker_health_timeout: form.docker_health_timeout,
    docker_health_retries: form.docker_health_retries,
    docker_health_start_period: form.docker_health_start_period,
    timeout_seconds: form.timeout_seconds,
  }
}

function rememberDeploymentDraft(kind: PlanKind) {
  deploymentDrafts[kind] = currentDeploymentDraft()
}

function emptyDeploymentDraft(kind: PlanKind): DeploymentDraft {
  return {
    execution_config: emptyExecution(kind),
    script: '',
    compose_yaml: kind === 'compose' || kind === 'compose_stack' ? defaultComposeYAML : '',
    service_name: kind === 'compose' ? 'app' : '',
    environment_id: '',
    host_ids: undefined,
    host_id: '',
    working_directory: '',
    runtime_id: '',
    namespace: kind==='kubernetes'?kubernetesResourceName(props.applicationName||''):'default',
    workload_name: kind==='kubernetes'?kubernetesResourceName(props.applicationName||''):'',
    container_name: '',
    docker_port_mappings: [emptyDockerPort()],
    docker_environment_variables: [],
    docker_volume_mounts: [],
    docker_network: 'bridge',
    docker_deployment_script: '',
    docker_health_enabled: false,
    docker_health_command: '',
    docker_health_interval: 30,
    docker_health_timeout: 5,
    docker_health_retries: 3,
    docker_health_start_period: 10,
    timeout_seconds: 600,
  }
}

function changeKind(kind: PlanKind) {
  if (kind === form.kind) return
  const environmentID = form.environment_id
  const previousKind = form.kind
  rememberDeploymentDraft(previousKind)
  const next = deploymentDrafts[kind] || emptyDeploymentDraft(kind)
  form.kind = kind
  Object.assign(form, {
    ...next,
    execution_config: cloneExecution(next.execution_config),
    docker_port_mappings: cloneDockerPorts(next.docker_port_mappings),
    docker_environment_variables: cloneDockerVariables(next.docker_environment_variables),
    docker_volume_mounts: cloneDockerVolumes(next.docker_volume_mounts),
  })
  form.environment_id = kind === 'kubernetes' ? '' : deploymentDrafts[kind]?.environment_id ?? environmentID
  reconcileExecutionTarget()
}

function selectDeploymentTarget(value:{groupID:string;hostIDs:string[]}) {
  form.environment_id=value.groupID
  legacySelectionID.value=''
  if(form.kind!=='kubernetes')form.host_ids=[...value.hostIDs]
  reconcileExecutionTarget()
}

function changeEnvironment(environmentID: unknown) {
  legacySelectionID.value=''
  const clusterID = form.kind === 'kubernetes' ? form.runtime_id : ''
  form.environment_id = typeof environmentID === 'string' ? environmentID : ''
  form.host_ids = undefined
  form.host_id = ''
  form.runtime_id = clusterID
  const firstAvailable = availableKindOptions.value[0]?.value
  if (firstAvailable && !availableKindOptions.value.some(option => option.value === form.kind)) changeKind(firstAvailable)
  else reconcileExecutionTarget()
}

function reconcileExecutionTarget() {
  // 候选项未就绪时保留已有目标，不能按临时空列表清空保存的关联。
  if (form.reusable || targetOptionsPending.value || targetOptionsFailed.value) return
  if (form.kind === 'kubernetes') {
    changeKubernetesRuntime(form.runtime_id)
    return
  }
  if (form.host_ids === undefined && executionHosts.value.length !== 1) {
    form.host_id = ''
    form.runtime_id = ''
    return
  }
  form.host_id = form.host_ids?.[0] || executionHosts.value[0]?.id || ''
  if (form.kind !== 'docker' && form.kind !== 'compose') {
    form.runtime_id = ''
    return
  }
  const host = hostByID.value.get(form.host_id)
  form.runtime_id = host ? readyCapability(host, 'docker')?.runtime_id || '' : ''
}

function changeKubernetesRuntime(runtimeID: unknown) {
  form.environment_id = ''
  form.host_ids = undefined
  form.runtime_id = typeof runtimeID === 'string' ? runtimeID : ''
  form.host_id = ''
}

function addDockerPort() {
  form.docker_port_mappings.push(emptyDockerPort())
}

function removeDockerPort(index: number) {
  if (index === 0) {
    form.docker_port_mappings.splice(0, 1, emptyDockerPort())
    return
  }
  form.docker_port_mappings.splice(index, 1)
}

function addDockerVariable() {
  form.docker_environment_variables.push({ name: '', value: '' })
}

function addDockerVolume() {
  form.docker_volume_mounts.push({ type: 'volume', source: '', target: '', read_only: true })
}

function formatCompose() {
  const parsed = readKubeYaml(form.compose_yaml)
  if (parsed.issues.length) { message.error('请先修正 YAML 中标记的行列错误'); return }
  if (parsed.formatted) form.compose_yaml = parsed.formatted
}

async function readComposeFile(event: Event) {
  const input = event.target as HTMLInputElement
  const file = input.files?.[0]
  input.value = ''
  if (!file) return
  if (!/\.ya?ml$/i.test(file.name) || file.size < 1 || file.size > 512 * 1024) {
    message.error('请选择不超过 512 KiB 的 .yml 或 .yaml 文件')
    return
  }
  try {
    const value = await file.text()
    if (!value.trim() || value.includes('\0')) {
      message.error('Docker Compose 文件内容无效')
      return
    }
    form.compose_yaml = value
    message.success('已读入表单；点击“保存部署方案”后才会生效')
  } catch {
    message.error('读取 Docker Compose 文件失败')
  }
}



function validWorkingDirectory(value: string) {
  value = value.trim()
  if (!value) return true
  if (!value.startsWith('/') || value.length > 1024 || /[\r\n\0]/.test(value)) return false
  return value === '/' || (!value.endsWith('/') && !value.includes('//') && !value.split('/').some(part => part === '.' || part === '..'))
}

function validateDockerConfig() {
  const ports = form.docker_port_mappings.filter(item => item.host_port !== undefined || item.container_port !== undefined)
  for (const port of ports) {
    if (!Number.isInteger(port.host_port) || !Number.isInteger(port.container_port) ||
      Number(port.host_port) < 1 || Number(port.host_port) > 65535 ||
      Number(port.container_port) < 1 || Number(port.container_port) > 65535) return '端口映射必须同时填写 1 至 65535 的宿主机端口和容器端口'
    if (!port.host_ip.trim() || /[\s\0]/.test(port.host_ip)) return '端口监听地址格式无效'
  }
  const variables = new Set<string>()
  for (const item of form.docker_environment_variables) {
    const name = item.name.trim()
    if (!/^[A-Za-z_][A-Za-z0-9_]*$/.test(name) || variables.has(name) || item.value.includes('\0')) return '环境变量名称无效、重复或内容不安全'
    variables.add(name)
  }
  const mountTargets = new Set<string>()
  for (const item of form.docker_volume_mounts) {
    const source = item.source.trim()
    const target = item.target.trim()
    if (!/^[A-Za-z0-9][A-Za-z0-9_.-]{0,127}$/.test(source) || !target.startsWith('/') || target === '/' || mountTargets.has(target)) return '命名卷标识必须合法，容器绝对路径不能重复'
    mountTargets.add(target)
  }
  const dockerCommand = form.docker_deployment_script.trim()
  if (dockerCommand.length > 256 * 1024 || dockerCommand.includes('\0')) return '自定义 Docker 命令无效或超过 256 KiB'
  if (dockerCommand && !dockerCommand.includes('${EDO_IMAGE}')) return '自定义 Docker 命令必须使用 ${EDO_IMAGE} 引用流水线镜像'
  if (dockerCommand && (ports.length || form.docker_environment_variables.length || form.docker_volume_mounts.length || form.docker_health_enabled)) {
    return '自定义 Docker 命令会替代容器参数，请清空端口、环境变量、命名卷和自定义健康检查'
  }
  if (form.docker_health_enabled) {
    const healthCommand = commandLines(form.docker_health_command)
    if (!healthCommand.length || healthCommand.length > 32) return '启用健康检查后，请按每行一个参数填写检查命令'
    if (form.docker_health_interval < 2 || form.docker_health_interval > 3600 ||
      form.docker_health_timeout < 1 || form.docker_health_timeout >= form.docker_health_interval ||
      form.docker_health_retries < 1 || form.docker_health_retries > 20 ||
      form.docker_health_start_period < 0 || form.docker_health_start_period > 3600) return '健康检查时间或重试次数超出允许范围'
  }
  return ''
}

function validate() {
  if(targetOptionsPending.value)return '正在读取执行目标，请稍后重试'
  if(targetOptionsFailed.value)return '执行目标读取失败，请先重试'
  reconcileExecutionTarget()
  if (!form.name.trim()) return '请输入方案名称'
  if(form.kind==='kubernetes'&&kubernetesEditorError.value)return kubernetesEditorError.value
  if(form.kind==='kubernetes'&&form.execution_config?.kubernetes){const error=kubernetesDeploymentRuntimeError(form.execution_config.kubernetes);if(error)return error}
  if(['docker','compose','compose_stack'].includes(form.kind)&&!savedDeploymentRegistry(form.execution_config))return '请选择并保存镜像仓库'
  if (form.kind === 'compose_stack' && !form.execution_config?.compose_source) {
    const parsed = readKubeYaml(form.compose_yaml)
    if (parsed.issues.length) return `Docker Compose YAML 无效：第 ${parsed.issues[0]!.line} 行，第 ${parsed.issues[0]!.column} 列`
    if (!parsed.object?.services) return 'Docker Compose 必须包含 services'
  }
  if (form.reusable) {
    if (form.kind === 'script' && !form.script.trim()) return '请输入部署脚本'
    if (form.kind === 'compose' && (!form.service_name.trim() || !form.compose_yaml.trim())) return '请输入 Docker Compose 服务名称和 YAML'
    return form.kind === 'docker' ? validateDockerConfig() : ''
  }
  if (!availableKindOptions.value.some(option => option.value === form.kind)) return '当前主机组不支持所选部署方式'
  if (executionTargetError.value) return executionTargetError.value
  if (form.kind === 'script' && !form.host_id) return '当前主机组没有唯一可用的脚本执行主机'
  if (form.kind === 'script' && !targetCapabilityMatches(form.kind, form.host_id)) return '所选主机的执行能力不可用'
  if (form.kind === 'script' && !form.script.trim()) return '请输入部署脚本'
  if (form.kind === 'script' && !validWorkingDirectory(form.working_directory)) return '工作目录必须是规范化绝对路径，或留空使用执行用户主目录'
  if ((form.kind === 'docker' || form.kind === 'compose') && !form.host_id) return '当前主机组没有唯一可用的 Docker 执行主机'
  if ((form.kind === 'docker' || form.kind === 'compose') && !targetCapabilityMatches(form.kind, form.host_id, form.runtime_id)) return '当前主机组的 Docker 能力不可用'
  if (form.kind === 'docker') {
    const dockerConfigMessage = validateDockerConfig()
    if (dockerConfigMessage) return dockerConfigMessage
  }
  if (form.kind === 'compose' && !form.service_name.trim()) return '请输入 Docker Compose 目标服务名称'
  if (form.kind === 'compose' && !form.compose_yaml.trim()) return '请输入内联 Docker Compose YAML'
  if (form.kind === 'kubernetes' && (!form.runtime_id || !targetCapabilityMatches(form.kind, '', form.runtime_id))) return targetT('deploymentTarget.clusterPlaceholder')
  if (form.kind === 'kubernetes' && namespaceDenied.value) return '请选择已获授权的命名空间'
  if (form.kind === 'kubernetes' && (!form.namespace.trim() || !form.workload_name.trim())) return '请输入命名空间和 Deployment 名称'
  return ''
}

function savedTargetMatchesForm(plan: DeploymentPlan) {
  if (form.reusable) return !plan.deployment_target_id
  const target = plan.deployment_target
  if (!plan.deployment_target_id || !target || target.id !== plan.deployment_target_id || target.platform !== platform.value) return false
  if (JSON.stringify(target.host_ids||null)!==JSON.stringify(form.host_ids||null)) return false
  // 服务端会省略空主机组。已选组、主机和运行时仍须逐一匹配。
  if ((target.environment_id ?? '') !== form.environment_id || (platform.value !== 'kubernetes' && (target.host_id || '') !== form.host_id)) return false
  if (platform.value === 'ssh') return true
  return target.runtime_id === form.runtime_id
}

async function testConnection() {
  if (!canTestInfrastructure.value) return
  reconcileExecutionTarget()
  const validationMessage = executionTargetError.value
      ? executionTargetError.value
      : platform.value !== 'kubernetes' && !form.host_id
        ? '当前主机组没有唯一可用的执行主机'
      : platform.value === 'ssh' && !targetCapabilityMatches(form.kind, form.host_id)
        ? '所选主机的执行能力不可用'
        : platform.value !== 'ssh' && (!form.runtime_id || !targetCapabilityMatches(form.kind, form.host_id, form.runtime_id))
          ? platform.value === 'kubernetes' ? targetT('deploymentTarget.clusterPlaceholder') : '请选择当前主机组可用的 Docker 主机'
          : ''
  if (validationMessage) {
    message.error(validationMessage)
    return
  }
  testing.value = true
  try {
    if (platform.value === 'ssh') {
      const host = hostByID.value.get(form.host_id)
      const capability = host?.mode === 'local' ? 'local_exec' : 'ssh'
      await client.post(`/hosts/${form.host_id}/ping?capability=${capability}`)
    } else if (platform.value === 'docker') {
      await client.post(`/docker/endpoints/${form.runtime_id}/ping`)
    } else {
      await client.post(`/kubernetes/clusters/${form.runtime_id}/ping`)
    }
    message.success(platform.value === 'ssh'
      ? '主机连接正常'
      : platform.value === 'docker'
        ? form.kind === 'compose' ? '执行主机的 Docker 能力正常；部署时还会检查 Docker Compose 插件' : '执行主机的 Docker 能力正常'
        : 'Kubernetes 集群连接正常')
  } catch (error) {
    message.error(apiErrorMessage(error))
  } finally {
    testing.value = false
  }
}

function dockerConfigPayload(): DockerContainerConfig {
  return {
    port_mappings: form.docker_port_mappings
      .filter(item => item.host_port !== undefined || item.container_port !== undefined)
      .map(item => ({
        host_ip: item.host_ip.trim(), host_port: Number(item.host_port), container_port: Number(item.container_port), protocol: item.protocol,
      })),
    environment_variables: Object.fromEntries(form.docker_environment_variables.map(item => [item.name.trim(), item.value])),
    volume_mounts: form.docker_volume_mounts.map(item => ({
      type: 'volume', source: item.source.trim(), target: item.target.trim(), read_only: item.read_only,
    })),
    network: 'bridge',
    deployment_script: form.docker_deployment_script.trim(),
    command: [],
    health_check: form.docker_health_enabled
      ? {
          enabled: true, command: commandLines(form.docker_health_command), interval_seconds: form.docker_health_interval,
          timeout_seconds: form.docker_health_timeout, retries: form.docker_health_retries,
          start_period_seconds: form.docker_health_start_period,
        }
      : emptyDockerHealthCheck(),
    restart_policy: 'unless-stopped',
  }
}

async function save() {
  if (!formOpen.value || saving.value || testing.value || !canUseForm()) return
  const validationMessage = validate()
  if (validationMessage) {
    message.error(validationMessage)
    return
  }
  const revision = ++formRevision, identity = editorIdentity.value, planID = editingID.value
  const controller = new AbortController()
  formRequest = controller
  const current = () => formRequest === controller && formRevision === revision && formOpen.value
    && identity === editorIdentity.value && canUseForm()
  saving.value = true
  try {
    const target = {
      name: form.name.trim(),
      description: form.description.trim(),
      platform: platform.value,
      environment_id: platform.value === 'kubernetes' ? '' : form.environment_id,
      host_ids: platform.value === 'kubernetes' ? undefined : form.host_ids,
      host_id: platform.value === 'kubernetes' ? '' : form.host_id,
      working_directory: platform.value === 'ssh' ? form.working_directory.trim() : '',
      runtime_id: platform.value === 'ssh' ? '' : form.runtime_id,
      namespace: platform.value === 'kubernetes' ? form.namespace.trim() : '',
      workload_name: platform.value === 'ssh' || form.kind === 'compose' ? '' : form.workload_name.trim(),
      // 容器名称始终等于镜像产物名称；没有镜像时使用 Deployment 名称，保证目标仍可准确指向容器。
      container_name: platform.value === 'kubernetes' ? (containerFromExecution(form.execution_config) || kubernetesResourceName(form.workload_name.trim()) || form.container_name.trim()) : '',
      rollout_timeout: form.timeout_seconds,
    }
    const payload = {
      execution_config: form.execution_config===undefined ? undefined : form.kind==='script' ? {...form.execution_config,deployment_input_version:1,deployment_script:form.script} : form.execution_config,
      name: form.name.trim(),
      description: form.description.trim(),
      kind: form.kind,
      script: form.kind === 'script' ? form.script : '',
      compose_yaml: form.kind === 'compose' || form.kind === 'compose_stack' ? form.compose_yaml : '',
      service_name: form.kind === 'compose' ? form.service_name.trim() : form.kind === 'docker' ? form.workload_name.trim() : '',
      docker_config: form.kind === 'docker' ? dockerConfigPayload() : {},
      timeout_seconds: form.timeout_seconds,
      reusable: form.reusable,
      deployment_target: form.reusable ? undefined : target,
    }
    if(props.inline){
      if(!current())return
      emit('save-inline',payload)
      formOpen.value=false
      return
    }
    const response = planID
      ? await client.put<{ deployment_plan: DeploymentPlan }>(`/deployment-plans/${planID}`, payload, { signal: controller.signal })
      : await client.post<{ deployment_plan: DeploymentPlan }>('/deployment-plans', payload, { signal: controller.signal })
    if (!current()) return
    const savedPlan = response.data.deployment_plan
    if (!savedTargetMatchesForm(savedPlan)) {
      message.error('部署连接未保存，请确认后端已更新并重试')
      return
    }
    message.success(planID ? '部署方案已更新' : '部署方案已创建')
    formOpen.value = false
    const completionRevision = formRevision
    await refresh()
    if (!disposed && !formOpen.value && formRevision === completionRevision && identity === editorIdentity.value) revealPlan(savedPlan.id)
  } catch (error) {
    if (current()) message.error(apiErrorMessage(error))
  } finally {
    if (formRequest === controller) { formRequest = undefined; saving.value = false }
  }
}

// 只在进入链接时所属的权限与项目范围内打开精确指定的方案。
let editLinkScope = scopeKey()
watch(() => [route.query.plan, route.query.edit], () => { editLinkScope = scopeKey() }, { flush: 'sync' })
watch(() => [route.query.plan, route.query.edit, loading.value, loadedPlanScope.value, planScope.value, plans.value] as const, ([id, requested]) => {
  if (props.inline || disposed || requested !== '1' || typeof id !== 'string' || !id || loading.value || loadedPlanScope.value !== scopeKey() || editLinkScope !== scopeKey()) return
  if (!selectedProject.value || auth.user?.project_id !== selectedProject.value || !auth.canAny(['deployment_plan.read']) || !canUpdate.value) return
  const plan = plans.value.find(item => item.id === id)
  if (plan) beginEdit(plan)
  const query = { ...route.query }
  delete query.edit
  void router.replace({ query })
})

watch([() => route.query.create, () => auth.loaded], ([value]) => {
  if (props.inline || value !== '1' || !canCreate.value) return
  create()
  const query = { ...route.query }
  delete query.create
  void router.replace({ query })
}, { immediate: true })

let inlineRevision=0
watch(()=>[props.inlineOpen,props.inlineValue] as const,async([open])=>{
  const revision=++inlineRevision
  if(!props.inline)return
  if(!open){formOpen.value=false;return}
  await refresh()
  if(disposed||revision!==inlineRevision||!props.inlineOpen||!canCreate.value||!auth.canAny(['workflow.read']))return
  if(props.inlineValue){
    const value=props.inlineValue
    edit({...value,id:'inline',deployment_target_id:'inline-target',deployment_target:{...value.deployment_target,id:'inline-target'},is_active:true} as DeploymentPlan)
  }else{reset();form.name='自定义部署';form.reusable=false;formOpen.value=true}
  form.reusable=false
},{immediate:true})
onMounted(() => { window.addEventListener('edo:projects-changed', syncProject); if(!props.inline)void refresh() })
onBeforeUnmount(() => { disposed = true; resetMutation(); reset(); window.removeEventListener('edo:projects-changed', syncProject) })
</script>

<template>
  <section>
    <template v-if="!inline&&!formOpen"><a-alert v-for="(error,key) in resourceErrors" :key="key" class="resource-load-error" type="error" show-icon :message="`${resourceLabels[key]}：${error}`"><template #action><a-button size="small" :loading="resourcePending[key]" @click="readPlanResource(key)">重试</a-button></template></a-alert></template>
    <div v-if="!inline" class="expandable-plan-list deployment-plan-list vben-card">
      <PageToolbar>
        <a-button v-if="canDefaults" @click="openDefaults()">{{ t('delivery.defaults') }}</a-button>
        <a-button :loading="loading" @click="refresh"><RefreshCw :size="15" />刷新</a-button>
        <a-button v-if="canCreate" type="primary" @click="create"><Plus :size="15" />新建部署方案</a-button>
      </PageToolbar>
      <a-table
        class="plan-table resource-list-table" row-key="id" size="small" table-layout="fixed" :columns="planColumns" :data-source="plans"
        :loading="loading&&!plans.length" :pagination="planPagination" :scroll="{ x: 1520 }" :row-class-name="planRowClass"
        :locale="{ emptyText: t('planList.deploymentEmpty') }"
        @change="changePlanPage"
      >
        <template #bodyCell="{ column, record: plan }">
          <div v-if="column.key === 'name'" class="plan-cell">
            <a-tooltip :title="plan.name" :mouse-enter-delay="tooltipDelay"><button class="resource-name" @click="openDetails(plan)">{{ plan.name }}</button></a-tooltip>
            <a-tooltip v-if="plan.description" :title="plan.description" :mouse-enter-delay="tooltipDelay" :trigger="['hover', 'focus']">
              <small class="deployment-description" tabindex="0">{{ plan.description }}</small>
            </a-tooltip>
            <small v-else>{{ t('planList.descriptionEmpty') }}</small>
          </div>
          <a-tag v-else-if="column.key === 'status'" :color="plan.is_active ? 'success' : 'default'">
            {{ plan.is_active ? t('planList.enabled') : t('planList.disabled') }}
          </a-tag>
          <div v-else-if="column.key === 'kind'" class="deployment-kind"><RuntimeBrandIcon :kind="planIcon(plan.kind)" /><span>{{ kindName(plan) }}</span></div>
          <div v-else-if="column.key === 'environment'" class="plan-cell">
            <a-tooltip :title="environmentName(plan)" :mouse-enter-delay="tooltipDelay"><strong>{{ environmentName(plan) }}</strong></a-tooltip>
          </div>
          <div v-else-if="column.key === 'destination'" class="plan-cell">
            <a-tooltip :title="destinationName(plan)" :mouse-enter-delay="tooltipDelay"><strong>{{ plan.deployment_target_id ? destinationName(plan) : t('delivery.reusable') }}</strong></a-tooltip>
            <a-tooltip :title="destinationAddress(plan)" :mouse-enter-delay="tooltipDelay"><small>{{ destinationAddress(plan) }}</small></a-tooltip>
          </div>
          <div v-else-if="column.key === 'configuration'" class="plan-cell deployment-configuration">
            <a-tooltip :title="deploymentConfiguration(plan).summary" :mouse-enter-delay="tooltipDelay"><span>{{ deploymentConfiguration(plan).summary }}</span></a-tooltip>
            <a-tooltip :title="deploymentConfiguration(plan).detail" :mouse-enter-delay="tooltipDelay"><small>{{ deploymentConfiguration(plan).detail }}</small></a-tooltip>
          </div>
          <span v-else-if="column.key === 'timeout'">{{ t('planList.seconds', { count: plan.timeout_seconds }) }}</span>
          <div v-else-if="column.key === 'updated'" class="plan-cell">
            <time :datetime="plan.updated_at || plan.created_at">{{ updatedTime(plan) }}</time>
          </div>
          <ResourceRowActions v-else-if="column.key === 'actions'" :more="canUpdate || canDelete" :loading="mutatingID === plan.id">
            <a-button size="small" @click="openDetails(plan)">{{ t('resourceList.details') }}</a-button>
            <a-button v-if="canUpdate" size="small" @click="beginEdit(plan)">{{ t('planList.edit') }}</a-button>
            <template #more>
              <a-menu-item v-if="canDefaults && canUpdate && auth.canAny(['workflow.update']) && plan.is_active" @click="openDefaults(plan)">{{ t('delivery.setDefault') }}</a-menu-item>
              <a-menu-item v-if="canUpdate" :disabled="mutatingID === plan.id" @click="confirmPlanStatus(plan)">{{ plan.is_active ? t('planList.disable') : t('planList.enable') }}</a-menu-item>
              <a-menu-item v-if="canDelete" danger :disabled="mutatingID === plan.id" @click="confirmDeletePlan(plan)">{{ t('planList.remove') }}</a-menu-item>
            </template>
          </ResourceRowActions>
        </template>
      </a-table>
    </div>

    <ResourceDetailDrawer v-model:open="detailOpen" :title="detailPlan?.name">
      <template #actions><a-tag v-if="detailPlan" :color="detailPlan.is_active ? 'success' : 'default'">{{ detailPlan.is_active ? t('planList.enabled') : t('planList.disabled') }}</a-tag><a-button v-if="detailPlan && canUpdate" size="small" @click="beginEdit(detailPlan)">{{ t('planList.edit') }}</a-button></template>
      <section v-if="detailPlan" class="resource-detail-section">
        <h4>{{ t('resourceList.configuration') }}</h4>
        <dl class="resource-facts">
          <div><dt>{{ t('planList.mode') }}</dt><dd>{{ kindName(detailPlan) }}</dd></div>
          <div><dt>{{ t('deploymentList.environment') }}</dt><dd>{{ environmentName(detailPlan) }}</dd></div>
          <div><dt>{{ t('planList.destination') }}</dt><dd>{{ destinationName(detailPlan) }}</dd></div>
          <div><dt>{{ t('planList.timeout') }}</dt><dd>{{ t('planList.seconds', { count: detailPlan.timeout_seconds }) }}</dd></div>
          <div><dt>{{ t('resourceList.updated') }}</dt><dd>{{ updatedTime(detailPlan) }}</dd></div>
          <div><dt>{{ t('deploymentList.configuration') }}</dt><dd>{{ deploymentConfiguration(detailPlan).summary }}</dd></div>
          <div class="resource-facts-wide"><dt>{{ t('resourceList.description') }}</dt><dd>{{ detailPlan.description || '—' }}</dd></div>
        </dl>
      </section>
      <section v-if="detailPlan && (detailPlan.script || detailPlan.compose_yaml || detailPlan.execution_config?.compose_source)" class="resource-detail-section">
        <h4>{{ t('deploymentList.configuration') }}</h4>
        <YamlCodeEditor v-if="detailPlan.compose_yaml" :model-value="detailPlan.compose_yaml" readonly fullscreen collapsible default-collapsed label="compose.yaml"/>
        <p v-else-if="detailPlan.execution_config?.compose_source" class="edo-meta">
          <span class="edo-tag">{{ composeSourceKind(detailPlan.execution_config.compose_source) }}</span>
          <code>{{ composeSourcePath(detailPlan.execution_config.compose_source) }}</code>
        </p>
        <pre v-else class="resource-code">{{ detailPlan.script }}</pre>
      </section>
      <a-form v-if="detailPlan?.execution_config" layout="vertical"><KubernetesDeploymentTemplateFields v-if="detailPlan.kind==='kubernetes'" :model-value="detailPlan.execution_config.kubernetes" disabled/><DeploymentExecutionFields registry-only :model-value="detailPlan.execution_config" :plan="detailPlan" disabled :hide-script="detailPlan.kind==='script' && !detailPlan.execution_config.deployment_script" /></a-form>
    </ResourceDetailDrawer>

    <a-drawer v-model:open="formOpen" :title="inline?'流水线自定义部署方案':editingID ? '编辑部署方案' : '新建部署方案'" width="min(720px, 100vw)">
      <a-form layout="vertical" class="deployment-form">
        <div v-if="assignedApplication" class="assigned-resource-status" aria-live="polite"><template v-if="operationResources?.error.value"><span role="alert">{{operationResources.error.value}}</span><a-button size="small" type="link" @click="operationResources.reload">重试</a-button></template><span v-else>资源关联由所属项目管理</span></div>
        <template v-for="key in targetResourceKeys" :key="key"><a-alert v-if="resourceErrors[key]" class="resource-load-error" type="error" show-icon :message="`${resourceLabels[key]}：${resourceErrors[key]}`"><template #action><a-button size="small" :loading="resourcePending[key]" @click="readPlanResource(key)">重试</a-button></template></a-alert></template>
        <p v-if="targetOptionsPending" class="target-loading" role="status">正在读取执行目标…</p>
        <div class="form-section">
          <header><b>1</b><div><strong>方案信息<DeploymentFieldHelp text="使用能直接辨认用途和主机组的名称。" label="方案信息说明" /></strong></div></header>
          <div class="form-grid">
            <a-form-item class="span-2" label="方案名称" required><a-input v-model:value="form.name" placeholder="例如：生产后端部署" /></a-form-item>
            <a-form-item class="span-2" label="说明"><a-input v-model:value="form.description" placeholder="这套方案用于哪些应用或场景" /></a-form-item>
          </div>
        </div>

        <div v-if="!form.reusable&&form.kind!=='kubernetes'" class="host-target-section">
          <DeploymentHostSelection :groupID="form.environment_id" :groups="environments.filter(group=>group.is_active)" :model-value="form.host_ids" :legacyHostID="legacySelectionID" :hosts="executionHosts" :all-hosts="hosts" :host-options="deploymentHostOptions" :host-issues="deploymentHostIssues" :ready="assignedApplication ? Boolean(operationResources?.snapshot.value) && !targetOptionsPending && !targetOptionsFailed : !resourcePending.hosts&&!resourcePending.environments&&!resourceErrors.hosts&&!resourceErrors.environments" :disabled="saving||!canReadEnvironments||!canReadHosts" @change="selectDeploymentTarget" @update:model-value="form.host_ids=$event;reconcileExecutionTarget()">
            <template #extra><a-button v-if="auth.canAny(['deployment.create'])" aria-label="创建主机组" title="创建主机组" @click="router.push('/hosts?create_group=1')"><Plus :size="15" /></a-button></template>
          </DeploymentHostSelection>
          <div v-if="!canReadEnvironments" class="permission-note">需要发布记录查看权限才能选择执行主机组。</div>
        </div>

        <div class="form-section">
          <header><b>2</b><div><strong>执行方式与配置<DeploymentFieldHelp :text="targetT('deploymentTarget.configurationHint')" label="执行配置说明" /></strong></div></header>
          <a-alert v-if="!availableKindOptions.length" type="warning" show-icon message="当前主机组没有可用的执行方式" :description="targetT('deploymentTarget.emptyHint')" />
          <a-form-item v-else label="部署方式" required>
            <a-radio-group :value="form.kind" class="kind-picker">
              <div v-for="option in availableKindOptions" :key="option.value" class="kind-choice">
                <a-radio-button :value="option.value" @click.prevent="changeKind(option.value)">
                  <RuntimeBrandIcon :kind="planIcon(option.value)" />
                  <strong>{{ option.label }}</strong>
                </a-radio-button>
                <DeploymentFieldHelp :text="option.hint" :label="`${option.label}说明`" />
              </div>
            </a-radio-group>
          </a-form-item>
          <template v-if="availableKindOptions.length">
            <div ref="registryHost"/>
            <a-alert
              v-if="!form.reusable && executionTargetError"
              class="span-2"
              type="warning"
              show-icon
              :message="targetT('deploymentTarget.targetUnavailable')"
              :description="executionTargetError"
            />
            <div class="form-grid">
              <a-form-item v-if="!form.reusable && platform === 'kubernetes'" class="span-2" label="Kubernetes 集群" required>
                <div :class="{ 'resource-select': auth.canAny(['cluster.create']) }">
                  <KubernetesClusterSelect :value="form.runtime_id" :disabled="!canReadRuntimes" :clusters="clusters" :options="kubernetesRuntimeOptions" :read-connection-status="!assignedApplication" :placeholder="targetT('deploymentTarget.clusterPlaceholder')" @change="changeKubernetesRuntime">
                    <template v-if="!assignedApplication" #option-action="{ value }"><a class="managed-resource-option-view" :href="resourceViewHref('/hosts', { view: 'clusters', cluster: String(value) })" target="_blank" rel="noopener noreferrer" @mousedown.stop @click.stop>查看</a></template>
                  </KubernetesClusterSelect>
                  <a-button
                    v-if="auth.canAny(['cluster.create'])"
                    :aria-label="t('kubernetesCluster.action.add')"
                    :title="t('kubernetesCluster.action.add')"
                    @click="router.push('/hosts?create=kubernetes')"
                  ><Plus :size="15" /></a-button>
                </div>
              </a-form-item>

              <a-form-item v-if="!form.reusable && form.kind === 'script'" class="span-2" label="工作目录">
                <a-input v-model:value="form.working_directory" placeholder="例如：/srv/apps/edo；留空使用执行用户主目录" />
              </a-form-item>
              <a-form-item v-if="form.kind === 'compose'" class="span-2" label="Docker Compose 目标服务名称" required>
                <a-input v-model:value="form.service_name" placeholder="例如：app（必须与 services 下的名称一致）" />
              </a-form-item>
              <template v-if="!form.reusable && platform === 'kubernetes'">
                <a-form-item label="命名空间" required :validate-status="namespaceDenied?'error':undefined" :help="namespaceDenied?'请选择已获授权的命名空间':undefined">
                  <a-select v-if="namespaceOptions" show-search v-model:value="form.namespace" :options="namespaceOptions" />
                  <a-input v-else v-model:value="form.namespace" placeholder="default" />
                </a-form-item>
                <a-form-item label="Deployment 名称" required><a-input v-model:value="form.workload_name" placeholder="例如：backend-web" /></a-form-item>
              </template>
            </div>
            <div v-if="!form.reusable && (platform === 'kubernetes' ? !canReadRuntimes : !canReadHosts)" class="permission-note">需要主机与集群查看权限才能读取当前主机组的执行能力。</div>
            <template v-if="form.kind === 'docker'">

            <div class="runtime-inputs">
              <div v-if="!form.reusable" class="runtime-input-block">
                <header><span><strong>Docker 容器名称<DeploymentFieldHelp text="可选；留空时使用应用名加短隔离标识，同一应用可在同一主机部署多次。" label="Docker 容器名称说明" /></strong></span></header>
                <a-form-item label="容器名称（可选）">
                  <a-input v-model:value="form.workload_name" placeholder="留空自动生成，例如 order_api-a1b2c3d4" />
                </a-form-item>
              </div>

              <div class="runtime-input-block">
                <header>
                  <span><strong>端口映射<DeploymentFieldHelp text="不配置则不发布端口；默认监听地址为 127.0.0.1。单容器固定使用 bridge 网络；多服务网络互联请使用 Docker Compose。" label="端口映射说明" /></strong></span>
                  <a-button class="edo-button-soft" size="small" @click="addDockerPort"><Plus :size="14" />添加端口</a-button>
                </header>
                <div v-for="(port, index) in form.docker_port_mappings" :key="`port-${index}`" class="docker-row docker-port-input-row">
                  <a-input v-model:value="port.host_ip" placeholder="监听地址" />
                  <a-input-number v-model:value="port.host_port" :min="1" :max="65535" placeholder="宿主机端口" />
                  <a-input-number v-model:value="port.container_port" :min="1" :max="65535" placeholder="容器端口" />
                  <a-select v-model:value="port.protocol" :options="[{ value: 'tcp', label: 'TCP' }, { value: 'udp', label: 'UDP' }]" />
                  <a-button type="text" danger aria-label="删除端口" @click="removeDockerPort(index)"><Trash2 :size="15" /></a-button>
                </div>
              </div>

              <a-collapse class="docker-advanced" :bordered="false">
                <a-collapse-panel key="advanced" header="高级配置">
              <div class="runtime-input-block">
                <header>
                  <span><strong>环境变量<DeploymentFieldHelp text="填写变量名和值。配置会随方案保存，请勿填写密码、令牌等敏感信息。" label="环境变量说明" /></strong></span>
                  <a-button class="edo-button-soft" size="small" @click="addDockerVariable"><Plus :size="14" />添加变量</a-button>
                </header>
                <div v-for="(item, index) in form.docker_environment_variables" :key="`env-${index}`" class="docker-row docker-key-value-row">
                  <a-input v-model:value="item.name" placeholder="变量名，例如 APP_ENV" />
                  <a-input v-model:value="item.value" placeholder="变量值" />
                  <a-button type="text" danger aria-label="删除环境变量" @click="form.docker_environment_variables.splice(index, 1)"><Trash2 :size="15" /></a-button>
                </div>
                <p v-if="!form.docker_environment_variables.length" class="input-empty">未设置环境变量</p>
              </div>

              <div class="runtime-input-block">
                <header>
                  <span><strong>命名卷<DeploymentFieldHelp text="只允许由 EDO 隔离创建的 Docker 命名卷；不允许配置宿主机目录或 Docker Socket 挂载。" label="命名卷说明" /></strong></span>
                  <a-button class="edo-button-soft" size="small" @click="addDockerVolume"><Plus :size="14" />添加挂载</a-button>
                </header>
                <div v-for="(item, index) in form.docker_volume_mounts" :key="`volume-${index}`" class="docker-volume-row">
                  <a-input v-model:value="item.source" placeholder="卷标识，例如 data" />
                  <a-input v-model:value="item.target" placeholder="容器路径，例如 /data" />
                  <a-checkbox v-model:checked="item.read_only">只读</a-checkbox>
                  <a-button type="text" danger aria-label="删除卷挂载" @click="form.docker_volume_mounts.splice(index, 1)"><Trash2 :size="15" /></a-button>
                </div>
                <p v-if="!form.docker_volume_mounts.length" class="input-empty">未挂载命名卷</p>
              </div>

              <div class="runtime-input-block">
                <header><span><strong>自定义 Docker 命令<DeploymentFieldHelp text="在目标主机执行，填写后替代 EDO 内置的容器参数和创建命令。${EDO_IMAGE} 由流水线替换为已校验镜像；${EDO_CONTAINER_NAME} 可选。仅允许单条 docker run，Shell 串联、特权模式和宿主机目录挂载会被拒绝。" label="自定义 Docker 命令说明" /></strong></span></header>
                <a-form-item label="Docker run 命令（可选）">
                  <a-textarea v-model:value="form.docker_deployment_script" :rows="5" placeholder="docker run -d --name ${EDO_CONTAINER_NAME} ${EDO_IMAGE}" />
                </a-form-item>
              </div>

              <div class="runtime-input-block">
                <div class="health-toggle"><span><strong>自定义健康检查<DeploymentFieldHelp text="关闭时优先使用镜像内置 HEALTHCHECK；否则只确认容器持续运行。" label="自定义健康检查说明" /></strong></span><a-switch v-model:checked="form.docker_health_enabled" /></div>
                <template v-if="form.docker_health_enabled">
                  <a-form-item label="检查命令参数（每行一个）" required>
                    <a-textarea v-model:value="form.docker_health_command" :rows="3" placeholder="例如：&#10;wget&#10;--spider&#10;http://127.0.0.1:8080/health" />
                  </a-form-item>
                  <div class="health-grid">
                    <a-form-item label="间隔（秒）"><a-input-number v-model:value="form.docker_health_interval" :min="2" :max="3600" /></a-form-item>
                    <a-form-item label="超时（秒）"><a-input-number v-model:value="form.docker_health_timeout" :min="1" :max="300" /></a-form-item>
                    <a-form-item label="失败次数"><a-input-number v-model:value="form.docker_health_retries" :min="1" :max="20" /></a-form-item>
                    <a-form-item label="启动宽限（秒）"><a-input-number v-model:value="form.docker_health_start_period" :min="0" :max="3600" /></a-form-item>
                  </div>
                </template>
              </div>
                </a-collapse-panel>
              </a-collapse>
            </div>
            <a-alert type="info" show-icon message="内置方式固定使用 bridge 网络和 unless-stopped 重启策略；自定义命令同样禁止特权模式、主机网络和宿主机目录挂载。" />
          </template>
          <template v-if="form.kind === 'script'">
            <a-form-item required>
              <DeploymentScriptEditor v-model="form.script" kind="script" :disabled="!canUseForm()" :edit-permission="executionPermission" />
            </a-form-item>

          </template>
          <template v-if="form.kind === 'compose' || form.kind === 'compose_stack'">

            <a-form-item v-if="form.execution_config?.compose_source" label="Compose 文件来源">
              <a-input :value="composeSourcePath(form.execution_config.compose_source)" :addon-before="composeSourceKind(form.execution_config.compose_source)" readonly />
            </a-form-item>
            <a-form-item v-else required>
              <YamlCodeEditor v-model="form.compose_yaml" fullscreen collapsible default-collapsed label="compose.yaml" @format="formatCompose"><template #toolbar>
                <span>compose.yaml<DeploymentFieldHelp v-if="form.kind==='compose'" text="镜像来自上游构建制品；部署时自动填入流水线镜像，无需填写 image，请勿填写固定镜像地址或 build 配置。" label="Compose 镜像配置说明" /></span>
                <input ref="composeFileInput" class="file-input" type="file" accept=".yml,.yaml,application/yaml,text/yaml" @change="readComposeFile" />
                <a-button @click="composeFileInput?.click()"><FileUp :size="15" />上传compose.yaml</a-button><a-button @click="formatCompose">格式化</a-button>
              </template></YamlCodeEditor>
            </a-form-item>

          </template>
          <KubernetesDeploymentTemplateFields @invalid="kubernetesEditorError=$event" v-if="form.kind==='kubernetes'" :model-value="form.execution_config?.kubernetes" :disabled="!canUseForm()" :k3d="Boolean(clusterByID.get(form.runtime_id)?.k3d)" @update:model-value="updateExecution({...form.execution_config,kubernetes:$event})"/>
          <DeploymentExecutionFields registry-only :model-value="form.execution_config || {}" :plan="executionPlan" :disabled="!canUseForm()" :edit-permission="executionPermission" :applicationID="applicationID" :applicationName="applicationName" :build-nodes="buildNodes" :hide-script="form.kind==='script'" :registry-target="registryHost" @update:timeout-seconds="form.timeout_seconds=$event" @update:model-value="updateExecution" />
          </template>
        </div>
      </a-form>
      <template #footer>
        <div class="drawer-actions">
          <a-button :disabled="saving || testing" @click="formOpen = false">取消</a-button>
          <a-button v-if="!form.reusable && canTestInfrastructure" :loading="testing" :disabled="saving" @click="testConnection">检查连接</a-button>
          <a-button type="primary" :loading="saving" :disabled="saving || testing || !canUseForm() || targetOptionsPending || targetOptionsFailed" @click="save">{{inline?'使用此方案':'保存部署方案'}}</a-button>
        </div>
      </template>
    </a-drawer>
    <DeliveryDefaultsDrawer v-model:open="defaultsOpen" :plan-id="defaultPlanID" :initial-kind="defaultKind === 'compose_stack' ? undefined : defaultKind"/>
  </section>
</template>

<style scoped>
.assigned-resource-status{display:flex;align-items:center;gap:8px;min-height:28px;font-size:12px;color:var(--edo-muted);overflow-wrap:anywhere}
.resource-load-error{margin-bottom:12px}.target-loading{color:var(--edo-muted);font-size:12px}
.host-target-section{margin:0 0 12px}.deployment-form :deep(.ant-form-item){margin-bottom:12px}.deployment-form :deep(.deployment-execution-fields .ant-form-item){margin-bottom:0}.deployment-form :deep(.ant-form-item-label){padding-bottom:4px}.deployment-kind{display:flex;align-items:center;white-space:nowrap;gap:7px;font-size:12px}.deployment-kind :deep(svg){width:18px;height:18px;flex:0 0 18px}
.deployment-plan-list :deep(.plan-table-row){cursor:default}
.deployment-plan-list .plan-cell .deployment-description{display:-webkit-box;overflow:hidden;-webkit-box-orient:vertical;-webkit-line-clamp:2;white-space:normal;overflow-wrap:anywhere;line-height:1.5;cursor:help}
.deployment-plan-list .deployment-description:focus-visible{outline:2px solid var(--edo-primary);outline-offset:2px;border-radius:3px}
.deployment-configuration>span{display:block;overflow:hidden;text-overflow:ellipsis;white-space:nowrap;font-size:12px}
.form-section{margin-bottom:12px;padding:12px 14px 0;border:1px solid var(--edo-border);border-radius:8px;background:var(--edo-surface)}.form-section>header{display:flex;align-items:center;gap:10px;margin:-12px -14px 12px;padding:8px 14px;border-bottom:1px solid var(--edo-border);border-radius:8px 8px 0 0;background:color-mix(in srgb,var(--edo-primary) 6%,var(--edo-surface))}.form-section>header b{display:grid;width:26px;height:26px;flex:0 0 26px;place-items:center;border-radius:8px;color:var(--edo-primary);background:var(--edo-primary-soft)}.form-section>header strong{display:flex;align-items:center}.form-section>header small{margin-top:1px;color:var(--edo-muted);font-size:11px}.form-subtitle{margin:3px 0 12px;padding-top:12px;border-top:1px solid var(--edo-border);color:var(--edo-muted);font-size:12px;font-weight:600}.form-grid{display:grid;grid-template-columns:1fr 1fr;gap:0 14px}.span-2{grid-column:1/-1}.form-grid :deep(.ant-input-number){width:100%}.resource-select{display:grid;grid-template-columns:minmax(0,1fr) 34px;gap:8px}.resource-select>.ant-btn{padding:0}.runtime-option-copy{min-width:0;flex:1}.runtime-option-copy strong,.runtime-option-copy small{display:block;overflow:hidden;text-overflow:ellipsis;white-space:nowrap}.runtime-option-copy small{color:var(--edo-muted);font-size:11px}.permission-note,.field-help{margin:-4px 0 13px;color:var(--edo-muted);font-size:12px}.kind-picker{display:grid!important;width:100%;grid-template-columns:repeat(2,minmax(0,1fr));gap:8px}.kind-picker :deep(.ant-radio-button-wrapper){display:flex;width:100%;height:50px;align-items:center;gap:8px;padding:8px 38px 8px 11px;border:1px solid var(--edo-border)!important;border-radius:10px!important;background:var(--edo-surface);box-shadow:none!important;line-height:1.3}.kind-choice{position:relative;min-width:0}.kind-choice :deep(.deployment-field-help){position:absolute;z-index:2;right:10px;top:14px;margin:0}.kind-picker :deep(.ant-radio-button-wrapper>span:last-child){display:flex;align-items:center;gap:8px;min-width:0}.kind-picker :deep(.ant-radio-button-wrapper>span:last-child svg){width:24px;height:24px;flex:0 0 24px}.kind-picker :deep(.ant-radio-button-wrapper::before){display:none}.kind-picker :deep(.ant-radio-button-wrapper-checked){border-color:color-mix(in srgb,var(--edo-primary) 65%,var(--edo-border))!important;background:var(--edo-primary-soft)}.kind-picker :deep(.ant-radio-button-wrapper>svg){width:24px;height:24px;flex:0 0 24px}.kind-picker :deep(.ant-radio-button-wrapper span){min-width:0}.kind-picker :deep(.ant-radio-button-wrapper strong),.kind-picker :deep(.ant-radio-button-wrapper small){display:block;overflow:hidden;text-overflow:ellipsis;white-space:nowrap}.kind-picker :deep(.ant-radio-button-wrapper small){margin-top:3px;color:var(--edo-muted);font-size:10px}.artifact-image-notice{margin-bottom:12px}.runtime-inputs{display:grid;gap:10px;margin-bottom:12px}.runtime-input-block{padding:13px 14px 2px;border:1px solid var(--edo-border);border-radius:10px;background:var(--edo-surface)}.runtime-input-block>header{display:flex;align-items:flex-start;justify-content:space-between;gap:12px;margin-bottom:10px}.runtime-input-block>header span strong,.runtime-input-block>header span small{display:block}.runtime-input-block>header span small{margin-top:2px;color:var(--edo-muted);font-size:11px}.runtime-input-block>header>.ant-btn{height:24px;padding:0}.runtime-input-block>.ant-form-item{margin-bottom:12px}.docker-row{display:grid;align-items:center;gap:8px;margin-bottom:8px}.docker-port-input-row{grid-template-columns:minmax(0,1fr) 112px 112px 86px 32px}.docker-port-input-row :deep(.ant-input-number){width:100%}.docker-key-value-row{grid-template-columns:minmax(0,1fr) minmax(0,1.4fr) 32px}.docker-volume-row{display:grid;align-items:center;grid-template-columns:minmax(0,1fr) minmax(0,1.35fr) auto 32px;gap:8px;margin-bottom:8px}.input-empty{margin:4px 0 10px;padding:12px;border:1px dashed var(--edo-border);border-radius:8px;color:var(--edo-muted);background:var(--edo-surface-soft);font-size:12px;text-align:center}.input-block-help{margin:4px 0 10px}.docker-advanced{border:1px solid var(--edo-border);border-radius:10px;background:var(--edo-surface-soft)}.docker-advanced :deep(.ant-collapse-header){align-items:center!important;padding:13px 14px!important;font-weight:650}.docker-advanced :deep(.ant-collapse-content-box){display:grid;gap:10px;padding:0 10px 10px!important}.health-toggle{display:flex;align-items:flex-start;justify-content:space-between;gap:16px;margin:2px 0 12px}.health-toggle span strong,.health-toggle span small{display:block}.health-toggle span small{margin-top:3px;color:var(--edo-muted);font-size:11px}.health-grid{display:grid;grid-template-columns:repeat(4,minmax(0,1fr));gap:8px}.health-grid :deep(.ant-input-number){width:100%}.compose-field-header{display:flex;align-items:center;flex-wrap:wrap;gap:12px;margin-bottom:8px}.compose-import{display:flex;align-items:center;gap:8px;margin-bottom:10px}.compose-import span{color:var(--edo-text);font-size:14px}.file-input{display:none!important}.drawer-actions{display:flex;justify-content:flex-end;gap:8px}@media(max-width:760px){.form-grid,.kind-picker,.health-grid{grid-template-columns:1fr}.span-2{grid-column:auto}.docker-port-input-row,.docker-volume-row{grid-template-columns:1fr}.docker-key-value-row{grid-template-columns:1fr 32px}.docker-key-value-row>:nth-child(2){grid-column:1/-1}.compose-field-header{display:flex;align-items:center;flex-wrap:wrap;gap:12px;margin-bottom:8px}.compose-import{align-items:center;flex-direction:row}}
</style>
