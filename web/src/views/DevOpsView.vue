<script setup lang="ts">
import { vCopyFullText } from '@/directives/copyFullText'
import ResourceCreateButton from '@/components/ResourceCreateButton.vue'
import type { CreatedResource } from '@/types/resourceCreation'
import { ownsProjectApplication, assignedToProject } from '@/utils/applicationProject'
import { buildRuntimeImageError, DEFAULT_RUNTIME_IMAGE, dockerTargetError, dockerBuildPlatformError } from '@/utils/buildTarget'
import BuildPlanFields from '@/components/BuildPlanFields.vue'
import type {PipelineBuildPlan} from '@/types/pipeline'
import DeliveryVariablesView from './DeliveryVariablesView.vue'
import { computed, nextTick, onActivated, onBeforeUnmount, onDeactivated, onMounted, reactive, ref, shallowReactive, shallowRef, toRef, watch, type Ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { useRoute, useRouter } from 'vue-router'
import { Modal, message } from 'ant-design-vue'
import { isAxiosError } from 'axios'
import { v4 as uuidv4 } from 'uuid'
import { ArrowUpRight, Box, Boxes, ChevronDown, ChevronRight, Clock3, FileText, FolderInput, GitBranch, Globe2, Layers3, MessageSquareText, Minus, Plus, Power, RefreshCw, RotateCw, Search, Server, Settings2, TerminalSquare, Trash2, Workflow } from 'lucide-vue-next'

import client from '@/api/client'
import { subscribeDeliveryEvents, type DeliveryEvent, type DeliveryScope } from '@/utils/deliveryEvents'
import { apiErrorMessage, isMutationAcknowledged, type ResourceRecord } from '@/api/resources'
import DeliveryWorkflowDrawer from '@/components/DeliveryWorkflowDrawer.vue'
import ApplicationTemplateMarket from '@/components/ApplicationTemplateMarket.vue'
import DeploymentRollbackModal from '@/components/DeploymentRollbackModal.vue'
import WorkloadScalePanel from '@/components/WorkloadScalePanel.vue'
import ApplicationWorkloadResources from '@/components/ApplicationWorkloadResources.vue'
import { applicationPodLogPath, readApplicationPods, workloadIdentity, type ApplicationWorkload } from '@/utils/applicationWorkload'
import { kubeErrorMessage, kubeSnapshotPending } from '@/api/kubernetes'
import {deliveryKinds, type DeliveryKind} from '@/api/delivery'
import type {ApplicationWorkflowDraft,WorkflowResponse} from '@/types/pipeline'
import BuildPlanWorkspace from '@/components/BuildPlanWorkspace.vue'
import ResourceDetailDrawer from '@/components/ResourceDetailDrawer.vue'
import ResourceRowActions from '@/components/ResourceRowActions.vue'
import SessionAction from '@/components/SessionAction.vue'
import ContainerLogDrawer from '@/components/ContainerLogDrawer.vue'
import ComposeRuntimeServices from '@/components/ComposeRuntimeServices.vue'
import ContainerArchitecture from '@/components/ContainerArchitecture.vue'
import DeploymentComposeResources from '@/components/DeploymentComposeResources.vue'
import ComposeContainerControlModal from '@/components/ComposeContainerControlModal.vue'
import GitCredentialDrawer from '@/components/GitCredentialDrawer.vue'
import PageToolbar from '@/components/PageToolbar.vue'
import EdoPagination from '@/components/EdoPagination.vue'
import { usePageSizePreference } from '@/composables/usePageSizePreference'
import { idBatches, pageRows, readPageSize, savePageSize } from '@/utils/pagination'
import RefreshControl from '@/components/RefreshControl.vue'
import { APPLICATION_STATUS_FILTERS, applicationRefreshInterval, readApplicationBrowsingPreferences, writeApplicationBrowsingPreferences, type ApplicationRefreshMode, type ApplicationStatusFilter } from '@/utils/applicationBrowsingPreferences'
import ApplicationInstanceUsage from '@/components/ApplicationInstanceUsage.vue'
import ApplicationInstanceEnvironments from '@/components/ApplicationInstanceEnvironments.vue'
import ResourceLoadStatus from '@/components/ResourceLoadStatus.vue'
import ApplicationDomainDrawer from '@/components/ApplicationDomainDrawer.vue'
import ApplicationDomainSummary from '@/components/ApplicationDomainSummary.vue'
import type { DomainSummary } from '@/types/applicationDomain'
import ApplicationProjectAssignmentModal from '@/components/ApplicationProjectAssignmentModal.vue'
import type { ApplicationProjectAssignmentResult } from '@/types/applicationProjectAssignment'
import PipelineLogDrawer from '@/components/PipelineLogDrawer.vue'
import PipelineTaskHistory from '@/components/PipelineTaskHistory.vue'
import ApplicationTableColumns from '@/components/ApplicationTableColumns.vue'
import ApplicationLatestRun from '@/components/ApplicationLatestRun.vue'
import PipelineRunProgress from '@/components/PipelineRunProgress.vue'
import ApplicationWorkflowRuns from '@/components/ApplicationWorkflowRuns.vue'
import ApplicationWorkflowTasks from '@/components/ApplicationWorkflowTasks.vue'
import type { PipelineRunProgressRecord } from '@/utils/pipelineRunProgress'
import ReleasePlanEditorDrawer from '@/components/ReleasePlanEditorDrawer.vue'
import ReleasePlanExecuteModal from '@/components/ReleasePlanExecuteModal.vue'
import ReleasePlanWorkspace from '@/components/ReleasePlanWorkspace.vue'
import ResourceTable from '@/components/ResourceTable.vue'
import TerminalDrawer from '@/components/TerminalDrawer.vue'
import { useAuthStore } from '@/stores/auth'
import type { GitCredential as Credential } from '@/types/credential'
import type { PipelineExecutionGraph, Workflow as PipelineWorkflow } from '@/types/pipeline'
import { formatGitReference, parseGitReference } from '@/utils/gitReference'
import { applicationDeploymentLocations, deploymentHostNodeID, kubernetesInstancePlan, retainCurrentDeploymentState, selectCurrentDeploymentInstances, workflowDeploymentIDs, type InstancePlan } from '@/utils/deploymentInstances'
import DeploymentLocationHistory from '@/components/DeploymentLocationHistory.vue'
import type { RollbackRecord } from '@/types/deploymentRollback'
import type { PipelineRunApproval } from '@/types/pipelineApproval'
import { deploymentRollbackEn, deploymentRollbackZh } from '@/locales/deploymentRollback'
import { formatDateTime, formatElapsedTime, formatRelativeTime } from '@/utils/time'
import { composeRuntimeStatus, composeContainerCanTerminal, servicePlatforms, type ContainerPlatform } from '@/utils/composeRuntime'
import type { ContainerControlAction, DeploymentRuntimeResponse, DeploymentRuntimeState } from '@/types/deploymentRuntime'
import type { ResourceSnapshot } from '@/types/resourceSnapshot'
import { parsePipelineRunFilters, pipelineRunDateBounds, pipelineRunDateRange, pipelineRunRequestParams, pipelineRunRouteQuery, type PipelineRunFilters } from '@/utils/pipelineRunFilters'
import { asyncConfirm } from '@/utils/asyncConfirm'

type Section='applications'|'repositories'|'build-plans'|'image-registries'|'release-plans'
const emit=defineEmits<{created:[item:CreatedResource];close:[]}>()
const props=defineProps<{section:Section;createOnly?:boolean;initialKind?:string}>(),route=useRoute(),router=useRouter(),auth=useAuthStore()
const {t,locale}=useI18n()
const {t:rollbackT}=useI18n({messages:{'zh-CN':{rollback:deploymentRollbackZh},'en-US':{rollback:deploymentRollbackEn}}})
const deliveryOpen=ref(false), deliveryApplicationID=ref(''), deliveryWorkflowName=ref('')
const canConfigureDelivery=computed(()=>['application.read','application.update','workflow.read','workflow.create','deployment_plan.create','deployment_plan.read','build_plan.read','cluster.read','deployment.read'].every(permission=>auth.canAny([permission])))
const templateMarketOpen=ref(false)
const canUseMarket=computed(()=>['application.read','workflow.read','workflow.create'].every(permission=>auth.canAny([permission])))
function configureDelivery(applicationID='',workflowName=''){
 templateMarketOpen.value=false
 deliveryApplicationID.value=applicationID
 deliveryWorkflowName.value=workflowName
 deliveryOpen.value=true
}
async function deliveryCreated(result:WorkflowResponse){templateMarketOpen.value=false;await refresh();await router.push({path:'/pipeline-plans/editor',query:{application:result.workflow.application_id,workflow:result.workflow.id}})}
function consumeDeliveryRequest(){
 if(props.section!=='applications')return
 const kind=route.query.delivery_kind,app=typeof route.query.application==='string'?route.query.application:''
 if(app&&!applications.value.some(item=>item.id===app&&ownsApplication(item)))return
 if(kind==='templates'){
  if(canUseMarket.value){
   deliveryApplicationID.value=app
   templateMarketOpen.value=true
  }
  const query={...route.query};delete query.delivery_kind;void router.replace({query})
 }else if(typeof kind==='string'&&deliveryKinds.some(value=>value===kind)&&canConfigureDelivery.value)configureDelivery(app)
}

interface Repository extends ResourceRecord{id:string;name:string;provider:string;clone_url:string;default_branch:string;is_active:boolean;auth_type:string;username?:string;allow_insecure_http:boolean;has_credential?:boolean;credential_id?:string;api_credential_id?:string}
interface BuildPlan extends ResourceRecord{id:string;name:string;kind:'dockerfile'|'script';description:string;script?:string;dockerfile_path?:string;context_path:string;working_directory:string;artifact_path?:string;runtime_image?:string;image_registry_id?:string;pull:boolean;cache_enabled:boolean;build_args:Record<string,string>;environment_variables:Record<string,string>;timeout_seconds:number;is_active:boolean;created_at:string;updated_at:string;image_registry?:Registry}
type RegistryProvider='harbor'|'docker_hub'|'generic'
interface Registry extends ResourceRecord{id:string;name:string;provider:RegistryProvider;endpoint:string;namespace:string;username?:string;allow_insecure_http:boolean;has_credential:boolean;is_active:boolean;updated_at:string}
interface Artifact extends ResourceRecord{id:string;application_id:string;build_run_id:string;pipeline_run_id?:string;kind:'oci_image'|'file_bundle';status:'available'|'expired'|'corrupt';name:string;original_name?:string;media_type?:string;digest:string;size_bytes:number;storage_kind:'local_file'|'registry'|'docker_daemon';image_ref?:string;created_at:string;updated_at:string}
interface ApplicationWorkflow extends PipelineWorkflow{workflow_template?:{id:string;name:string}}
interface WorkflowSource {id:string;application_id:string;revision:number}
interface WorkflowTemplate extends PipelineWorkflow{description?:string;sourceWorkflow?:WorkflowSource;applicationName?:string}
interface Application extends ResourceRecord{id:string;name:string;project_id?:string;owner_project_id?:string;access_project_id?:string;is_shared?:boolean;description:string;repository_id:string;poll_interval_seconds:number;last_observed_commit?:string;sync_status:string;sync_message?:string;last_checked_at?:string;is_active:boolean;repository?:Repository;workflows:ApplicationWorkflow[]}
interface Run extends ResourceRecord,PipelineRunProgressRecord{retry_allowed?:boolean;approval?:PipelineRunApproval;row_id?:number;id:string;application_id:string;workflow_id?:string;deployment_id?:string;release_plan_id?:string;release_plan_execution_id?:string;release_plan_execution_item_id?:string;retry_of_id?:string;artifact_id?:string;selected_artifact?:{id:string;name:string;kind:'oci_image'|'file_bundle';digest:string};selected_artifacts?:Array<{id:string;name:string;kind:'oci_image'|'file_bundle';digest:string}>;trigger:string;ref:string;commit_sha:string;commit_message?:string;commit_message_full?:string;commit_author?:string;status:string;stage:string;message?:string;created_at:string;updated_at?:string;application?:Application;environment?:string;current_node_id?:string;current_node_name?:string;created_by?:string;image?:string;execution_graph?:PipelineExecutionGraph}
interface DeploymentTarget extends ResourceRecord{id:string;platform:string;environment_id:string;host_ids?:string[]|null;host_id:string;runtime_id:string;namespace?:string;workload_name?:string;container_name?:string}
interface DeploymentPlan extends ResourceRecord{id:string;kind?:string;service_name?:string;deployment_target_id:string;deployment_target?:DeploymentTarget}
interface DeploymentRecord extends ResourceRecord,ApplicationWorkload{id:string;row_id?:number;project_id?:string;pipeline_run_id?:string;application_id?:string;workflow_id?:string;workflow_name?:string;commit_message?:string;ref?:string;trigger?:string;source_branch?:string;target_branch?:string;task_name?:string;host_name?:string;compose_project?:string;target_id:string;target_name:string;platform:string;environment_id:string;host_id:string;deployment_plan_id?:string;deployment_plan_kind?:string;compose_service?:string;operation:string;image:string;image_display?:string;status:string;error_message?:string;runtime_deleted_at?:string;created_at:string;updated_at:string;finished_at?:string}
interface DockerContainerRecord extends ResourceRecord, ContainerPlatform{id:string;names:string[];state:string;status:string}
interface ShellControlConfiguration{deployment_id:string;restart_script:string;stop_script:string;timeout_seconds:number}
type StatusTone='neutral'|'info'|'success'|'warning'|'danger'
interface StatusMeta{tone:StatusTone;label:string;live:boolean}
interface ReleasePlanExecutionRecordItem{id:string;release_plan_execution_id?:string;release_group_application_id:string;application_id:string;pipeline_run_id:string;status:string}
interface ReleasePlanExecutionRecord{id:string;release_plan_id:string;status:string;created_at:string;finished_at?:string;items?:ReleasePlanExecutionRecordItem[]}
 interface ReleasePlan extends ResourceRecord{id:string;name:string;version:string;description:string;status:string;is_active?:boolean;created_at:string;updated_at?:string;latest_execution?:{id:string;status:string;created_at:string;finished_at?:string;items?:ReleasePlanExecutionRecordItem[]};groups?:Array<{id:string;name:string;mode:string;failure_policy:string;sort_order?:number;dependencies?:Array<{depends_on_group_id:string}>;applications:Array<{id:string;application_id:string;application?:Application;manual_deploy?:boolean;source_type?:string;source_value?:string;sort_order?:number}>}>}
type ReleasePlanGroup=NonNullable<ReleasePlan['groups']>[number]
type ReleasePlanGroupApplication=ReleasePlanGroup['applications'][number]
interface GitRef{name:string;sha:string}
interface ManualArtifact{id:string;name:string;kind:'oci_image'|'file_bundle';digest:string;build_plan_id:string;ref?:string;commit_sha?:string;created_at:string}
interface RefResult{branches:GitRef[];tags:GitRef[];manual_sources?:Array<{id:string;name:string;environment?:string}>;artifacts?:ManualArtifact[];reference_error?:string;permission_warnings?:string[];permission_denied?:boolean;release_skipped_refs?:string[]}
interface RetryArtifactGroup{node_id:string;node_name:string;artifacts:ManualArtifact[]}
interface RetryRunOptions{ref:string;commit_sha:string;commit_message?:string;build_nodes:RetryArtifactGroup[]}
type PlanExecutionLoadState='idle'|'loading'|'ready'|'blocked'|'error'
interface PlanExecutionReference{kind:'branch'|'tag';ref:string;name:string;sha:string}
interface PlanExecutionSource{id:string;name:string;environment?:string}
interface PlanExecutionItem{membershipID:string;applicationID:string;applicationName:string;workflowID:string;workflowRevision:number;workflows:Array<{id:string;name:string;revision:number}>;loadState:PlanExecutionLoadState;reason?:string;staticBlocked:boolean;sources:PlanExecutionSource[];refs:PlanExecutionReference[];artifacts:ManualArtifact[];executionMode:'code'|'artifact';selectedSourceID:string;selectedRef:string;selectedArtifactID:string;referenceError?:string;permissionCheck?:{message:string;denied:boolean;skippedRefs:string[]};permissionBlocked?:boolean}
interface PlanExecutionGroup{id:string;name:string;mode:string;failurePolicy:string;dependencies:string[];items:PlanExecutionItem[]}
interface PlanExecutionScope{identity:string;projectID:string;epoch:number}
interface ReleasePlanEditorValue{id:string;description:string;groups:Array<{id:string;name:string;mode:'parallel'|'sequential';failure_policy:'stop'|'continue';depends_on_group_ids:string[];applications:Array<{application_id:string;manual_deploy:boolean;source_type:string;source_value:string}>}>}

const applications=ref<Application[]>([]),repositories=ref<Repository[]>([]),credentials=ref<Credential[]>([]),workflowTemplates=ref<WorkflowTemplate[]>([]),buildPlans=ref<BuildPlan[]>([]),registries=ref<Registry[]>([]),runs=ref<Run[]>([]),releasePlans=ref<ReleasePlan[]>([]),deployments=ref<DeploymentRecord[]>([]),deploymentPlans=ref<DeploymentPlan[]>([]),artifacts=ref<Artifact[]>([])
const loading=ref(false),saving=ref(false),workflowRemovalID=ref(''),resourceMutationID=ref(''),formOpen=ref(false),editingID=ref(''),selectedWorkflowTemplateID=ref(''),registryTested=ref(false),testing=ref(false),repositoryTestingID=ref(''),manualApplicationID=ref(''),manualWorkflowID=ref(''),commitOpen=ref(false),commitOptions=ref<Array<{ref:string;name:string;sha:string;kind:'branch'|'tag'}>>([]),manualArtifacts=ref<ManualArtifact[]>([]),manualExecutionMode=ref<'code'|'artifact'>('code'),selectedArtifactID=ref(''),manualReferenceError=ref(''),selectedRef=ref(''),selectedSource=ref(''),manualSources=ref<Array<{id:string;name:string;environment?:string}>>([]),currentRun=ref<Run|null>(null),currentRunSelectionKey=ref(''),selectedRunID=ref(''),log=ref({open:false,runID:'',nodeID:'',title:'',status:''})
const expandedApplications=ref<Record<string,boolean>>({}),expandedDeployments=ref<Record<string,boolean>>({}),dockerRuntimeContainers=ref<Record<string,DockerContainerRecord[]>>({}),dockerRuntimeLoading=ref<Record<string,boolean>>({}),dockerRuntimeLoaded=ref<Record<string,boolean>>({}),dockerRuntimeErrors=ref<Record<string,string>>({})
type ApplicationDetailTab='workflows'|'deployments'|'environment'
const applicationDomains=ref<Record<string,DomainSummary>>({})
const domainAppID=ref(''),domainTab=ref<'domain'|'lifetime'>('domain')
const domainApp=computed(()=>applications.value.find(item=>item.id===domainAppID.value))
const applicationSearch=ref(''),applicationFilter=ref<ApplicationStatusFilter>('all')
const applicationRefreshMode=ref<ApplicationRefreshMode>('auto'),applicationManualRefreshing=ref(false)
let applicationManualRefreshRevision=0
const applicationDetailTabs=ref<Record<string,ApplicationDetailTab>>({}),checkingApplicationIDs=ref<Record<string,boolean>>({})
const deploymentRuntimeStates=ref<Record<string,DeploymentRuntimeState>>({}),deploymentRuntimeLoading=ref<Record<string,boolean>>({}),deploymentRuntimeErrors=ref<Record<string,string>>({}),deploymentRuntimeAction=ref('')
const deploymentRuntimeSnapshots=ref<Record<string,ResourceSnapshot>>({}),dockerRuntimeSnapshots=ref<Record<string,ResourceSnapshot>>({})
const scaleDialog=reactive({open:false,record:null as DeploymentRecord|null,replicas:null as number|null,submitting:false})
const scaleAutoscaler=reactive({loading:false,error:'',exists:false,min:undefined as number|undefined,max:undefined as number|undefined,current:undefined as number|undefined,cpu:''})
const scaleRuntime=computed(()=>scaleDialog.record?deploymentRuntimeStates.value[scaleDialog.record.id]:undefined)
watch(() => scaleRuntime.value?.replicas, replicas => {
 if(scaleDialog.open&&scaleDialog.replicas===null&&replicas!==undefined)scaleDialog.replicas=replicas
})
let scaleAutoscalerRequest:AbortController|undefined
const canReadKubernetesWorkload=computed(()=>auth.canAny(['kubernetes.workload.read']))
const kubernetesLogOpening=ref('')
const shellControlDialog=reactive({open:false,record:null as DeploymentRecord|null,restart_script:'',stop_script:'',timeout_seconds:300,loading:false,saving:false})
const lifecycleOutput=reactive({open:false,title:'',output:''})
const dockerRuntimeRequests=new Map<string,Promise<void>>()
const dirtyDeployments=new Set<string>(),dirtyDockerRuntimes=new Set<string>()
const containerLogs=ref({open:false,title:'',path:''}),terminal=ref({open:false,title:'',path:''})
const composeContainerOpening=ref('')
const composeStream=ref<{deploymentID:string;containerID:string;scope:string}|null>(null)
const containerControlDialog=reactive({open:false,deploymentID:'',containerID:'',action:'restart' as ContainerControlAction})
let composeContainerController:AbortController|undefined,composeActionDeploymentID='',composeActionScope=''
const releasePlanResources=reactive({open:false,loading:false,planID:'',applicationID:'',pipelineRunID:'',title:'',error:'',records:[] as DeploymentRecord[]})
const runDeploymentRecords=ref<Record<string,DeploymentRecord[]>>({}),runDeploymentLoading=ref<Record<string,boolean>>({}),runDeploymentErrors=ref<Record<string,string>>({})
const runDeploymentRequests=new Map<string,AbortController>()
let releasePlanResourcesController:AbortController|null=null
const buildSaveArtifact=ref(false),buildArgsText=ref(''),buildEnvironmentText=ref(''),selectedBuildPlanID=ref(''),buildPlanView=ref<'overview'|'artifacts'>(route.query.view==='artifacts'?'artifacts':'overview'),artifactApplicationID=ref(''),artifactLoading=ref(false),artifactUploading=ref(false),artifactDownloadingID=ref('')
const planExecutionOpen=ref(false),planExecutionPlanID=ref(''),planExecutionTitle=ref(''),planExecutionApplication=ref(''),planExecutionExpectedUpdatedAt=ref(''),planExecutionRequestID=ref(''),planExecutionGroups=ref<PlanExecutionGroup[]>([])
const executingReleasePlanIDs=ref<string[]>([])
const retryOpen=ref(false),retryLoading=ref(false),retrySubmitting=ref(false),retryRunID=ref(''),retryOptions=ref<RetryRunOptions|null>(null),retryMode=ref<'rebuild'|'artifact'>('rebuild'),retryArtifactChoices=ref<Record<string,string>>({})
let retryRequestRevision=0
const stoppingRunID=ref('')
const manualPicker=reactive({open:false,applicationID:'',workflowID:''})
const manualPermissionWarnings=ref<string[]>([])
const rollbackDialog=reactive({open:false,sourceID:'',pipelineRunID:''})
const releasePlanEditorOpen=ref(false),releasePlanEditorPlan=ref<ReleasePlan|null>(null),releasePlanMutationID=ref('')
const releasePlanAddApplicationOpen=ref(false),releasePlanAddApplicationPlanID=ref(''),releasePlanAddApplicationGroupID=ref(''),releasePlanAddApplicationIDs=ref<string[]>([])
let relativeTimeTimer=0
let stopDeliveryEvents: (()=>void)|undefined
let deliverySuspended=false
let deliveryRefreshTimer: ReturnType<typeof setTimeout>|undefined
// 未提供资源范围代表完整校准。单类资源无明细时，仅校准该类。
type DeliveryChanges=Map<string,Set<string>|null>
let pendingDelivery:{scope:string;automatic:boolean;changes?:DeliveryChanges;pageChanged?:boolean}|undefined
const relativeTimeNow=ref(Date.now())
let planExecutionController:AbortController|null=null
function selectedResourceProject(){return typeof localStorage==='undefined'?'':localStorage.getItem?.('edo.project')||''}
const planExecutionSelectedProject=ref(selectedResourceProject())
const planExecutionScopeIdentity=computed(()=>JSON.stringify([auth.user?.id,auth.user?.department_id,auth.user?.project_id,auth.user?.is_superuser,[...(auth.user?.permissions||[])].sort(),planExecutionSelectedProject.value,props.section]))
const planExecutionRequests=new Set<AbortController>()
let planExecutionOpenedScope:PlanExecutionScope|undefined
let planExecutionEpoch=0,planExecutionDisposed=false
let resourceLoadedScope='',resourceLoadingScope='',resourceRefreshRevision=0
const resourceErrors=ref<Record<string,string>>({}),resourcePending=ref<Record<string,boolean>>({})
const locationHosts=ref<{id:string;name:string}[]>([]),locationClusters=ref<{id:string;name:string}[]>([])
const hostsByID=computed(()=>new Map(locationHosts.value.map(item=>[item.id,item.name])))
const clustersByID=computed(()=>new Map(locationClusters.value.map(item=>[item.id,item.name])))
const locationCatalogPermissions=['cluster.read','kubernetes.workload.read','kubernetes.node.read','kubernetes.network.read','kubernetes.storage.read','kubernetes.config.read','kubernetes.namespace_policy.read','kubernetes.service_account.read','kubernetes.rbac.read','kubernetes.rbac.manage']
const resourceReady=ref<Record<string,boolean>>({})
const resourceRequests=new Map<string,{scope:string;controller:AbortController;promise:Promise<void>;again?:Set<string>|null}>()
const resourceLabels:Record<string,string>={applications:'应用',repositories:'代码仓库','git-credentials':'仓库凭据','build-plans':'构建方案','image-registries':'镜像仓库','pipeline-runs':'流水线运行','run-list':'流水线运行','release-plans':'发布计划',deployments:'部署记录','deployment-plans':'部署方案','workflow-templates':'流水线模板',hosts:'主机名称','kubernetes/clusters':'集群名称'}
function cancelResourceReads(){for(const request of resourceRequests.values())request.controller.abort();resourceRequests.clear();resourcePending.value={};resourceErrors.value={}}
let resourceStatusDialog:ReturnType<typeof Modal.confirm>|undefined
function resourceScopeKey(){return JSON.stringify([planExecutionScopeIdentity.value,planExecutionEpoch,selectedResourceProject()])}
function resourceReadOptions(){return {headers:{'X-EDO-Project-ID':planExecutionSelectedProject.value}}}
function resetResourceStatus(){cancelResourceReads();domainAppID.value='';applicationDomains.value={};runListError.value='';if(resourceStatusDialog)resourceMutationID.value='';resourceStatusDialog?.destroy();resourceStatusDialog=undefined;resourceLoadedScope='';resourceLoadingScope='';resourceRefreshRevision++;loading.value=false;resourceReady.value={};locationHosts.value=[];locationClusters.value=[];if(['applications','repositories'].includes(props.section)){applications.value=[];repositories.value=[];deployments.value=[];deploymentPlans.value=[];runs.value=[];closeApplicationDetails()}}
const DEFAULT_APPLICATION_POLL_INTERVAL=3
const workflowPickerOpen=ref(false)
const workflowDraftOpen=ref(false)
const workflowDraft=ref<ApplicationWorkflowDraft>()
const appForm=reactive({name:'',description:'',repository_id:'',workflow_template_id:'',poll_interval_seconds:DEFAULT_APPLICATION_POLL_INTERVAL})
const repoForm=reactive({name:'',provider:'github',clone_url:'',default_branch:'main',auth_type:'none',username:'',credential_id:'',api_credential_id:'',allow_insecure_http:false})
let initialRepositoryForm:typeof repoForm|undefined
const repositoryUsesHTTP=computed(()=>/^http:\/\//i.test(repoForm.clone_url.trim()))
const repositoryPlatforms=[
 {value:'github',label:'GitHub',host:'github.com'},
 {value:'gitlab',label:'GitLab',host:'gitlab.com'},
 {value:'gitea',label:'Gitea',host:'gitea.com'},
 {value:'gitee',label:'Gitee',host:'gitee.com'},
 {value:'generic',label:'Git'},
]
const repositoryEndpoint=computed(()=>{
 const address=repoForm.clone_url.trim()
 const scp=/^[\w.-]+@([\w.-]+):\S+$/.exec(address)
 if(scp)return {protocol:'ssh:',hostname:scp[1].toLowerCase()}
 if(!/^(?:https?|ssh):\/\//i.test(address))return
 try{
  const {protocol,hostname}=new URL(address)
  return {protocol,hostname:hostname.toLowerCase()}
 }catch{return undefined}
})
const suggestedRepositoryPlatform=computed(()=>{
 const host=repositoryEndpoint.value?.hostname
 if(!host||repoForm.provider==='generic')return
 return repositoryPlatforms.find(item=>item.host===host&&item.value!==repoForm.provider)
})
function useSuggestedRepositoryPlatform(){
 const platform=suggestedRepositoryPlatform.value
 if(!platform||saving.value||testing.value)return
 repoForm.provider=platform.value
 repoForm.credential_id=''
 repoForm.api_credential_id=''
}
const repositoryAuthError=computed(()=>{
 const protocol=repositoryEndpoint.value?.protocol
 if(protocol==='ssh:'&&repoForm.auth_type==='token')return t('repositoryForm.tokenOnSSH')
 if((protocol==='https:'||protocol==='http:')&&repoForm.auth_type==='ssh_key')return t('repositoryForm.keyOnHTTP')
 return ''
})
const creatingApplicationRepository=ref(false)
const credentialCreation=reactive({open:false,target:'git' as 'git'|'api',provider:'github',authType:'token' as Credential['auth_type']})
const formSection=computed(()=>creatingApplicationRepository.value?'repositories':props.section)
const formEditingID=computed(()=>creatingApplicationRepository.value?'':editingID.value)
const buildForm=reactive({name:'',kind:'dockerfile' as 'dockerfile'|'script',description:'',script:'',dockerfile_path:'Dockerfile',context_path:'.',working_directory:'.',artifact_path:'',runtime_image:DEFAULT_RUNTIME_IMAGE,image_registry_id:'',target_stage:'',platform:'linux/amd64',pull:false,cache_enabled:true,timeout_seconds:1800})
const registryForm=reactive({name:'',provider:'generic' as RegistryProvider,endpoint:'https://',namespace:'',username:'',credential:'',allow_insecure_http:false})
const originalRegistry=ref<Registry>()
const registryCredentialRequired=computed(()=>{
 const original=originalRegistry.value
 return Boolean(original?.has_credential && (original.provider!==registryForm.provider
  || (original.username||'')!==registryForm.username.trim()
  || (registryForm.provider!=='docker_hub' && original.endpoint!==registryForm.endpoint.trim().replace(/\/$/,''))))
})
const missingRegistryCredential=computed(()=>registryCredentialRequired.value&&!registryForm.credential)
const buildPlanNameError=computed(()=>{
 // 与服务端 strings.TrimSpace 和 validResourceName 一致，按 Unicode 字符计数。
 const name=buildForm.name.replace(/^\p{White_Space}+|\p{White_Space}+$/gu,'')
 if(!name)return t('buildPlanName.required')
 if([...name].length>128)return t('buildPlanName.tooLong')
 if(!/^[A-Za-z0-9\p{Script=Han}]/u.test(name))return t('buildPlanName.invalidStart')
 return /[^A-Za-z0-9\p{Script=Han}_. -]/u.test(name)?t('buildPlanName.invalidCharacter'):''
})
const dockerHubRegistry=computed(()=>registryForm.provider==='docker_hub')
const releaseView=computed(()=>route.query.view==='runs'?'runs':'plans')
const requestedRunID=computed(()=>typeof route.query.run==='string'?route.query.run:'')
const sectionPermission=computed(()=>props.section==='build-plans'?'build_plan':props.section==='image-registries'?'image_registry':props.section==='release-plans'?(route.query.view==='runs'?'pipeline_run':'release_plan'):'application')
const canCreate=computed(()=>props.section==='repositories'?auth.canAny(['repository.create']):auth.canAny([`${sectionPermission.value}.create`]))
const canUpdate=computed(()=>props.section==='repositories'?auth.canAny(['repository.update']):auth.canAny([`${sectionPermission.value}.update`]))
const canDelete=computed(()=>props.section==='repositories'?auth.canAny(['repository.delete']):auth.canAny([`${sectionPermission.value}.delete`]))
const canExecute=computed(()=>props.section==='repositories'?auth.canAny(['repository.execute']):auth.canAny([`${sectionPermission.value}.execute`]))
const canAssignApplications=computed(()=>props.section==='applications'&&auth.authorizationReady&&auth.canAny(['application.assign'])&&resourceFormIdentityReady())
const hasApplicationMoreActions=computed(()=>canUpdate.value||canDelete.value||canAssignApplications.value)
const applicationAssignmentOpen=ref(false),applicationAssignmentID=ref('')
let applicationAssignmentScope=''
function ownsApplication(application:Application){return ownsProjectApplication(application,planExecutionSelectedProject.value)}
function canManageDomain(application:Application){
 return props.section==='applications'&&canUpdate.value&&auth.canAny(['application.read'])&&ownsApplication(application)
}
function openApplicationDomain(application:Application,tab:'domain'|'lifetime'='domain'){
 if(!resourceFormIdentityReady()||resourceLoadedScope!==resourceScopeKey()||!canManageDomain(application)){
  message.warning(t('applicationDomain.forbidden'));return
 }
 closeApplicationDetails()
 domainTab.value=tab
 domainAppID.value=application.id
}
function canAssignApplication(application:Application){return canAssignApplications.value&&ownsApplication(application)}
function canDeleteApplication(application:Application){return canDelete.value&&ownsApplication(application)}
function openApplicationAssignment(application:Application){
 if(!canAssignApplication(application)||resourceMutationID.value||resourceLoadedScope!==resourceScopeKey()||!applications.value.some(item=>item.id===application.id))return
 applicationAssignmentScope=resourceScopeKey();applicationAssignmentID.value=application.id;applicationAssignmentOpen.value=true
}
function closeApplicationAssignment(){applicationAssignmentOpen.value=false;applicationAssignmentID.value='';applicationAssignmentScope=''}
function applicationProjectsAssigned(result:ApplicationProjectAssignmentResult){
 if(applicationAssignmentScope!==resourceScopeKey()||result.access_project_id!==planExecutionSelectedProject.value||result.application_id!==applicationAssignmentID.value||!canAssignApplications.value)return
 // 分配只更新项目访问关系；保留同一应用、流水线及运行实例，刷新授权后的实际列表。
 cancelResourceReads();resourceRefreshRevision++;resourceLoadingScope='';loading.value=false
 closeApplicationAssignment();void refresh()
}
const canSaveCurrent=computed(()=>creatingApplicationRepository.value?auth.canAny(['repository.create']):editingID.value?canUpdate.value:canCreate.value)
const resourceFormIdentity=computed(()=>JSON.stringify([auth.user?.id,auth.user?.department_id,auth.user?.project_id,auth.user?.is_superuser,planExecutionSelectedProject.value,props.section]))
const resourceFormReadPermission=computed(()=>props.section==='repositories'?'repository.read':`${sectionPermission.value}.read`)
const resourceFormRequiredPermission=ref('')
let resourceFormRevision=0,resourceFormRequest:AbortController|undefined
function resourceFormIdentityReady(){
 const projectID=planExecutionSelectedProject.value
 return !planExecutionDisposed&&Boolean(auth.user?.id&&projectID)&&auth.user?.project_id===projectID
  &&selectedResourceProject()===projectID
  &&auth.canAny([resourceFormReadPermission.value])
}
function canOpenResourceForm(editing:boolean){return resourceFormIdentityReady()&&(editing?canUpdate.value:canCreate.value)}
function canUseResourceForm(){return resourceFormIdentityReady()&&canSaveCurrent.value&&(props.section!=='applications'||!editingID.value||Boolean(editingApplication.value&&ownsApplication(editingApplication.value)))}
// 从创建回执直接补齐选项，避免列表尚未同步时显示仓库标识。
const newBuildRegistries=ref<CreatedResource[]>([])
const buildRegistryOptions=computed(()=>{
 if(!auth.canAny(['image_registry.read']))return []
 const active=registries.value.filter(item=>item.is_active)
 return [...active,...newBuildRegistries.value.filter(item=>item.project_id===auth.user?.project_id&&!active.some(row=>row.id===item.id))]
})
function resetResourceForm(){
 newBuildRegistries.value=[]
 resourceFormRevision++
 resourceFormRequest?.abort();resourceFormRequest=undefined;resourceFormRequiredPermission.value=''
 saving.value=false;testing.value=false;resetForms()
}
function startResourceFormRequest(permission=''){
 const revision=++resourceFormRevision,identity=resourceFormIdentity.value,section=formSection.value,id=formEditingID.value
 const controller=new AbortController(),projectID=planExecutionSelectedProject.value
 resourceFormRequest=controller;resourceFormRequiredPermission.value=permission
 const current=()=>resourceFormRequest===controller&&resourceFormRevision===revision&&formOpen.value
  &&identity===resourceFormIdentity.value&&section===formSection.value&&id===formEditingID.value&&canUseResourceForm()
  &&(!permission||auth.canAny([permission]))
 return {controller,current,identity,options:{headers:{'X-EDO-Project-ID':projectID},signal:controller.signal}}
}
function finishResourceFormRequest(controller:AbortController){
 if(resourceFormRequest!==controller)return
 resourceFormRequest=undefined;resourceFormRequiredPermission.value='';saving.value=false;testing.value=false
}
watch([resourceFormIdentity,()=>auth.canAny([resourceFormReadPermission.value]),canSaveCurrent,
 ()=>!resourceFormRequiredPermission.value||auth.canAny([resourceFormRequiredPermission.value])],([identity], [previousIdentity])=>{
 if(formOpen.value&&(identity!==previousIdentity||!canUseResourceForm()||(resourceFormRequiredPermission.value&&!auth.canAny([resourceFormRequiredPermission.value]))))formOpen.value=false
},{flush:'sync'})
watch(formOpen,open=>{if(!open){resetResourceForm();if(props.createOnly)emit('close')}},{flush:'sync'})
const releasePlanAddApplicationTarget=computed(()=>{
 const plan=releasePlans.value.find(item=>item.id===releasePlanAddApplicationPlanID.value)
 const group=plan?.groups?.find(item=>item.id===releasePlanAddApplicationGroupID.value)
 return plan&&group?{plan,group}:null
})
const createdGroupApplications=ref<CreatedResource[]>([])
function groupApplicationCreated(item:CreatedResource){
 const target=releasePlanAddApplicationTarget.value
 if(!releasePlanAddApplicationOpen.value||!target||releasePlanMutationBlocked(target.plan)||!ownsProjectApplication(item,planExecutionSelectedProject.value))return
 createdGroupApplications.value.push(item)
 releasePlanAddApplicationIDs.value=[...new Set([...releasePlanAddApplicationIDs.value,item.id])]
 void resourceReaders.applications()
}
const releasePlanAddApplicationOptions=computed(()=>{
 const target=releasePlanAddApplicationTarget.value
 if(!target)return []
 const usedIDs=new Set((target.plan.groups||[]).flatMap(group=>group.applications.map(item=>item.application_id)))
 const additions=createdGroupApplications.value.filter(item=>ownsProjectApplication(item,planExecutionSelectedProject.value)&&!applications.value.some(row=>row.id===item.id))
 return [...applications.value,...additions].filter(item=>item.is_active&&!usedIDs.has(item.id)).map(item=>({value:item.id,label:item.name}))
})
interface RunExecutionGroup{id:string;executionGroup:true;release_plan_id:string;release_plan_execution_id:string;created_at:string;runs:Run[]}
type RunListEntry=Run|RunExecutionGroup
const runListEntries=computed<RunListEntry[]>(()=>{
 const entries:RunListEntry[]=[],groups=new Map<string,RunExecutionGroup>()
 for(const run of runs.value){
  if(!run.release_plan_id||!run.release_plan_execution_id){entries.push(run);continue}
  const id=`execution:${run.release_plan_id}:${run.release_plan_execution_id}`
  let group=groups.get(id)
  if(!group){
   group={id,executionGroup:true,release_plan_id:run.release_plan_id,release_plan_execution_id:run.release_plan_execution_id,created_at:run.created_at,runs:[]}
   groups.set(id,group);entries.push(group)
  }
  group.runs.push(run)
  if(Date.parse(run.created_at)>Date.parse(group.created_at))group.created_at=run.created_at
 }
 return entries
})
const runFilters=computed(()=>parsePipelineRunFilters(route.query,
 props.section==='release-plans'&&releaseView.value==='runs'
  ?readPageSize(auth.user?.id,planExecutionSelectedProject.value,'pipeline-runs'):10))
const runDateRange=computed(()=>pipelineRunDateRange(runFilters.value))
const runTotal=ref(0),runListLoading=ref(false),runListError=ref('')
let runQueryRevision=0,runListController:AbortController|undefined,executionRevision=0,executionController:AbortController|undefined,lastRunQuery=''
// 从某条流水线打开时只读取该应用与流水线的运行；筛选和分页沿用同一作用域，直到显式查看全部记录。
const runScopeActive=computed(()=>Boolean(runFilters.value.application||runFilters.value.workflow))
const runScopeApplication=computed(()=>runFilters.value.application?applications.value.find(item=>item.id===runFilters.value.application):undefined)
const runScopeWorkflow=computed(()=>runFilters.value.workflow?runScopeApplication.value?.workflows?.find(item=>item.id===runFilters.value.workflow):undefined)
const runScopeApplicationName=computed(()=>runFilters.value.application ? runScopeApplication.value?.name||'所选应用' : '')
const runScopeWorkflowName=computed(()=>runFilters.value.workflow ? (runScopeWorkflow.value?workflowDisplayName(runScopeWorkflow.value):'所选流水线') : '')
function clearRunScope(){
 if(!runScopeActive.value)return
 void router.push({query:pipelineRunRouteQuery(route.query,{...runFilters.value,application:'',workflow:'',page:1})})
}
const runQueryKey=computed(()=>`${props.section}:${releaseView.value}:${JSON.stringify(pipelineRunRequestParams(runFilters.value))}`)
const expandedRunIDs=ref<string[]>([])
const expandedExecutionIDs=ref<string[]>([])
const expandedRunListKeys=computed(()=>[...expandedExecutionIDs.value,...expandedRunIDs.value])
const runDrawerEntryID=ref('')
const detachedRun=ref<Run|null>(null),executionDrawer=ref<RunExecutionGroup|null>(null),executionDrawerLoading=ref(false),executionDrawerError=ref('')
const runDrawerEntry=computed(()=>executionDrawer.value?.id===runDrawerEntryID.value?executionDrawer.value:runListEntries.value.find(entry=>entry.id===runDrawerEntryID.value)||(detachedRun.value?.id===runDrawerEntryID.value?detachedRun.value:undefined))
const runDrawerOpen=computed({get:()=>Boolean(runDrawerEntryID.value&&runDrawerEntry.value),set:(open:boolean)=>{if(!open){runDrawerEntryID.value='';collapseAllRuns()}}})
const runWorkspace=ref<HTMLElement|null>(null)
const runColumns=[
 {title:'发布计划',key:'release_plan',width:180},
 {title:'发布应用',key:'application',width:150},
 {title:'流水线',key:'workflow',width:180},
 {title:'提交 / 版本',key:'version'},
 {title:'状态 / 当前任务',key:'status',width:160},
 {title:'总耗时 / 当前阶段',key:'progress',width:240},
 {title:'执行时间',key:'created_at',width:180},
 {title:'操作',key:'actions',width:245,fixed:'right' as const},
]
const activeRunCount=computed(()=>runs.value.filter(item=>['running','awaiting_approval'].includes(item.status)).length)
const canReadDeployments=computed(()=>auth.canAny(['deployment.read']))
const canReadContainerLogs=computed(()=>auth.canAny(['cluster.read']))
const canOpenContainerTerminal=computed(()=>auth.canAny(['terminal.open']))
const canUpdateDeployments=computed(()=>auth.canAny(['deployment.update']))
const canControlDeployments=computed(()=>auth.canAny(['deployment.execute']))
const runApprovals=ref<Record<string,PipelineRunApproval>>({}),runApprovalLoading=ref<Record<string,boolean>>({}),runApprovalErrors=ref<Record<string,string>>({}),approvingRunID=ref('')
const runApprovalRequests=new Map<string,AbortController>()
function approvalScope(){return [auth.user?.id||'',auth.user?.project_id||'',...(auth.user?.permissions||[])].join('|')}
function visibleApprovalRuns(){
 if(props.section!=='release-plans'||releaseView.value!=='runs'||!runDrawerOpen.value||!runDrawerEntry.value)return []
 return runEntryRecords(runDrawerEntry.value).filter(run=>expandedRunIDs.value.includes(run.id)&&run.status==='awaiting_approval')
}
function currentRunApproval(run:Run){const approval=runApprovals.value[run.id];return run.status==='awaiting_approval'&&approval?.node_id===run.current_node_id?approval:undefined}
function canApproveRun(run:Run){return auth.canAny(['deployment.review'])&&Boolean(currentRunApproval(run)?.can_approve)&&!runApprovalLoading.value[run.id]&&!approvingRunID.value}
async function loadRunApproval(runID:string){
 if(!visibleApprovalRuns().some(run=>run.id===runID)||runApprovalLoading.value[runID])return
 const controller=new AbortController(),scope=approvalScope()
 runApprovalRequests.set(runID,controller);runApprovalLoading.value[runID]=true;delete runApprovalErrors.value[runID]
 try{
  const detail=(await client.get<{pipeline_run:Run}>(`/pipeline-runs/${encodeURIComponent(runID)}`,{signal:controller.signal})).data.pipeline_run
  if(controller.signal.aborted||scope!==approvalScope()||detail.id!==runID)return
  runs.value=runs.value.map(run=>run.id===runID?{...run,...detail}:run)
  if(detachedRun.value?.id===runID)detachedRun.value=detail
  if(executionDrawer.value)executionDrawer.value.runs=executionDrawer.value.runs.map(run=>run.id===runID?{...run,...detail}:run)
  delete runApprovals.value[runID]
  if(detail.status==='awaiting_approval'){
   if(detail.approval&&detail.approval.node_id===detail.current_node_id)runApprovals.value[runID]=detail.approval
   else runApprovalErrors.value[runID]='无法读取最新审核状态，请重试'
  }
 }catch(error){if(!controller.signal.aborted&&scope===approvalScope()){delete runApprovals.value[runID];runApprovalErrors.value[runID]=apiErrorMessage(error)}}
 finally{if(runApprovalRequests.get(runID)===controller){runApprovalRequests.delete(runID);runApprovalLoading.value[runID]=false}}
}
async function refreshRunApprovals(){await Promise.all(visibleApprovalRuns().map(run=>loadRunApproval(run.id)))}
const reviewAction=ref<'approve'|'reject'>('approve')
function confirmRejectRun(run:Run){
 if(!canApproveRun(run))return
 const scope=approvalScope(),node=run.current_node_id
 Modal.confirm({
  title:t('pipelineReview.title',{name:applicationName(run)}),
  content:t('pipelineReview.hint'),okType:'danger',okText:t('pipelineReview.reject'),cancelText:t('pipelineReview.cancel'),
  onOk:()=>approveRun(run,'reject',scope,node),
 })
}
async function approveRun(run:Run,decision:'approve'|'reject'='approve',scope=approvalScope(),node=run.current_node_id){
 const isCurrent=()=>scope===approvalScope()&&visibleApprovalRuns().some(row=>row.id===run.id&&row.current_node_id===node)
 if(!node||!canApproveRun(run)||!isCurrent())return
 approvingRunID.value=run.id
 reviewAction.value=decision
 try{
  await loadRunApproval(run.id)
  if(!isCurrent()||!auth.canAny(['deployment.review'])||!currentRunApproval(run)?.can_approve)return
  await client.post(`/pipeline-runs/${encodeURIComponent(run.id)}/${decision}`,{expected_node_id:node},{timeout:35000})
  if(scope!==approvalScope())return
  delete runApprovals.value[run.id]
  await refresh()
  await loadRunApproval(run.id)
 }catch(error){
  if(scope!==approvalScope())return
  message.error(apiErrorMessage(error));await loadRunApproval(run.id)
  if(decision==='reject')throw error
 }
 finally{approvingRunID.value=''}
}
function visibleDeploymentRunIDs(){
 if(props.section!=='release-plans'||releaseView.value!=='runs'||!canReadDeployments.value||!runDrawerOpen.value||!runDrawerEntry.value)return []
 return runEntryRecords(runDrawerEntry.value).filter(run=>expandedRunIDs.value.includes(run.id)).map(run=>run.id)
}
function runHasDeployments(runID:string){return canReadDeployments.value&&Boolean(runDeploymentRecords.value[runID]?.length)}
function mergeDeploymentRecords(records:DeploymentRecord[]){
 const incoming=new Map(records.map(record=>[record.id,record]))
 const retained:DeploymentRecord[]=[]
 for(const previous of deployments.value){
  const next=incoming.get(previous.id)
  if(next)incoming.set(next.id,{...previous,...next,application_id:next.application_id||previous.application_id})
  else retained.push(previous)
 }
 const merged=[...incoming.values()]
 deployments.value=[...merged,...retained]
 return merged
}
async function loadRunDeploymentRecords(runID:string){
 if(!visibleDeploymentRunIDs().includes(runID))return
 if(runDeploymentRequests.has(runID))return
 const controller=new AbortController()
 runDeploymentRequests.set(runID,controller)
 runDeploymentLoading.value[runID]=true
 delete runDeploymentErrors.value[runID]
 const current=()=>runDeploymentRequests.get(runID)===controller&&!controller.signal.aborted&&visibleDeploymentRunIDs().includes(runID)
 try{
  const response=await client.get<{deployments:DeploymentRecord[]}>(`/deployments?pipeline_run_id=${encodeURIComponent(runID)}&limit=200`,{signal:controller.signal,timeout:35_000})
  if(!current())return
  const records=(response.data.deployments||[]).filter(record=>record.pipeline_run_id===runID)
  runDeploymentRecords.value[runID]=mergeDeploymentRecords(records)
 }catch(error){
  if(!current())return
  runDeploymentRecords.value[runID]=[]
  runDeploymentErrors.value[runID]=apiErrorMessage(error)
 }finally{
  if(runDeploymentRequests.get(runID)===controller){runDeploymentRequests.delete(runID);delete runDeploymentLoading.value[runID]}
 }
}
async function refreshVisibleRunDeployments(){await Promise.all(visibleDeploymentRunIDs().map(loadRunDeploymentRecords))}
watch(()=>visibleDeploymentRunIDs().join(','),()=>{
 const visible=new Set(visibleDeploymentRunIDs())
 for(const [runID,controller] of runDeploymentRequests)if(!visible.has(runID)){controller.abort();runDeploymentRequests.delete(runID);delete runDeploymentLoading.value[runID]}
 for(const runID of Object.keys(runDeploymentRecords.value))if(!visible.has(runID))delete runDeploymentRecords.value[runID]
 for(const runID of Object.keys(runDeploymentErrors.value))if(!visible.has(runID))delete runDeploymentErrors.value[runID]
 for(const runID of visible)if(!runDeploymentLoading.value[runID]&&!runDeploymentRecords.value[runID])void loadRunDeploymentRecords(runID)
},{immediate:true})
watch(()=>releasePlanResources.open,open=>{if(!open){releasePlanResourcesController?.abort();releasePlanResourcesController=null;releasePlanResources.loading=false}})
onBeforeUnmount(()=>{for(const controller of runDeploymentRequests.values())controller.abort();runDeploymentRequests.clear();releasePlanResourcesController?.abort();releasePlanResourcesController=null})
const activeRows=computed<ResourceRecord[]>(()=>props.section==='applications'?applications.value:props.section==='repositories'?repositories.value:props.section==='image-registries'?registries.value:[])
const editingApplication=computed(()=>applications.value.find(item=>item.id===editingID.value))
function credentialInProject(item:Credential){return item.scope!=='project'||Boolean(planExecutionSelectedProject.value&&item.project_id===planExecutionSelectedProject.value)}
const repositoryCredentials=computed(()=>credentials.value.filter(credentialInProject))
const availableWorkflowTemplates=computed<WorkflowTemplate[]>(()=>{
 const associatedIDs=new Set((editingApplication.value?.workflows||[]).map(item=>item.workflow_template_id||item.workflow_template?.id).filter(Boolean))
 const choices:WorkflowTemplate[]=workflowTemplates.value.filter(item=>item.is_active&&!associatedIDs.has(item.id))
 if(!auth.canAny(['workflow.read'])||!auth.canAny(['workflow.update'])||!auth.canAny(['workflow.create']))return choices
 for(const app of applications.value){
  if(app.id===editingID.value||!ownsApplication(app))continue
  for(const flow of app.workflows||[]){
   if(!flow.is_active||!flow.revision||flow.workflow_template_id||flow.workflow_template||flow.stages?.some(stage=>stage.tasks.some(task=>task.type==='register_domain')))continue
   choices.push({...flow,id:'source:'+flow.id+':'+flow.revision,applicationName:app.name,sourceWorkflow:{id:flow.id,application_id:app.id,revision:flow.revision}})
  }
 }
 return choices
})
const repositoryOptions=computed(()=>{
 const application=editingApplication.value
 const options=repositories.value.filter(item=>item.is_active).map(item=>({value:item.id,label:item.name,details:[`默认分支：${item.default_branch||'未设置'}`],disabled:false}))
 // 已保存的仓库引用继续回显；取消项目关联不清空应用配置，也不将其作为新增候选。
 if(application?.repository_id&&!options.some(item=>item.value===application.repository_id))options.unshift({value:application.repository_id,label:application.repository?.name||application.repository_id,details:[],disabled:true})
 return options
})
function credentialOption(item:Credential){
 const scope=t(item.scope==='project'?'gitCredential.project':'gitCredential.personal')
 return {value:item.id,label:item.name,scope,search:[item.name,scope].join(' '),details:item.secret_hint?[`${t('gitCredential.hint')} ${item.secret_hint}`]:[]}
}
const cloneCredentialOptions=computed(()=>repositoryCredentials.value
 .filter(item=>item.auth_type===repoForm.auth_type&&(item.provider===repoForm.provider||item.provider==='generic'||repoForm.provider==='generic'))
 .map(credentialOption))
const apiCredentialOptions=computed(()=>repositoryCredentials.value
 .filter(item=>item.auth_type==='token'&&item.provider===repoForm.provider)
 .map(credentialOption))
const manualSourceOptions=computed(()=>manualSources.value.map(item=>({
 value:item.id,label:item.name,details:item.environment?[`环境：${item.environment}`]:[],
})))
const manualArtifactOptions=computed(()=>manualArtifacts.value.map(artifactSelectOption))
const activeResourceID=computed(()=>props.section==='image-registries'&&typeof route.query.registry==='string'?route.query.registry:'')
const activeApplicationID=computed(()=>props.section==='applications'&&typeof route.query.application==='string'?route.query.application:'')
const activeReleasePlanID=computed(()=>props.section==='release-plans'&&typeof route.query.plan==='string'?route.query.plan:'')
const activeColumns=computed(()=>props.section==='applications'?[{key:'name',label:'应用'},{key:'repository',label:'代码仓库'},{key:'workflows',label:'流水线'},{key:'sync_status',label:'代码状态'},{key:'last_checked_at',label:'最近检查'}]:props.section==='repositories'?[{key:'name',label:'名称'},{key:'provider',label:'平台'},{key:'clone_url',label:'Git 地址'},{key:'default_branch',label:'默认分支'},{key:'is_active',label:'状态'}]:props.section==='image-registries'?[{key:'name',label:'名称'},{key:'provider',label:'类型'},{key:'endpoint',label:'地址'},{key:'namespace',label:'命名空间'},{key:'has_credential',label:'凭据'}]:[])

function applicationInstanceScope(application:Application,records:DeploymentRecord[]){
 const plans:InstancePlan[]=[]
 const ids=new Set<string>(),unresolved=new Set<string>()
 if(!ownsApplication(application))return {plans,ids,unresolved}
 const recordsByTarget=new Map<string,DeploymentRecord[]>()
 for(const record of [...records].sort((a,b)=>(b.row_id||0)-(a.row_id||0)||Date.parse(b.created_at)-Date.parse(a.created_at))){
  if(record.application_id&&record.application_id!==application.id)continue
  const key=JSON.stringify([record.deployment_plan_id,record.target_id])
  const group=recordsByTarget.get(key)
  if(group)group.push(record)
  else recordsByTarget.set(key,[record])
 }
 const latest=(planID:string,targetID:string,hostID?:string,successOnly=true)=>recordsByTarget.get(JSON.stringify([planID,targetID]))?.find(record=>(!successOnly||record.status==='succeeded')&&(!hostID||record.host_id===hostID))
 for(const workflow of application.workflows||[])for(const stage of workflow.stages||[])for(const task of stage.tasks){
  if(task.type!=='deploy')continue
  const add=(plan:InstancePlan)=>plans.push({...plan,workflowID:workflow.id,workflowName:workflow.name,taskName:task.name})
  const inline=task.config.inline_deployment_plan
  if(inline){
   const target=inline.deployment_target
   const hostIDs=target?.host_ids
   const targets=hostIDs==null?[{nodeID:task.id,hostID:undefined}]:[...new Set(hostIDs)].map(hostID=>({nodeID:deploymentHostNodeID(task.id,hostID),hostID}))
   for(const {nodeID,hostID} of targets){
    const {planID,targetID}=workflowDeploymentIDs(workflow.id,nodeID)
    ids.add(planID)
    if(!target)continue
    if(inline.kind==='kubernetes'){
     if(target.runtime_id&&target.namespace&&target.workload_name&&target.container_name)
      add({id:planID,kind:inline.kind,deployment_target:{...target,id:targetID,platform:'kubernetes'}})
     continue
    }
    const current=latest(planID,targetID,hostID||target.host_id,!hostID&&!target.host_id)
    if(hostID||target.host_id||target.runtime_id){
     add({id:planID,kind:inline.kind,service_name:inline.service_name,deployment_target:{...target,id:targetID,platform:target.platform,host_id:hostID||target.host_id,environment_id:target.environment_id??current?.environment_id,runtime_id:target.runtime_id||current?.runtime_id}})
    }else if(current){
     // 旧任务只保存了主机组，实际执行位置只能由成功发布记录确定。
     add({id:planID,kind:inline.kind,deployment_target:{...current,id:targetID}})
    }
   }
  }else if(task.config.deployment_plan_id){
   ids.add(task.config.deployment_plan_id)
   const plan=deploymentPlans.value.find(plan=>plan.id===task.config.deployment_plan_id)
   if(!plan){unresolved.add(task.config.deployment_plan_id);unresolved.add(workflowDeploymentIDs(workflow.id,task.id).planID);continue}
   if(plan.kind==='kubernetes'||task.config.deployment_override?.plan_snapshot?.kind==='kubernetes'){
    const effective=kubernetesInstancePlan(workflow.id,task.id,plan,task.config.deployment_override)
    if(effective){
     ids.add(effective.id)
     add(effective)
    }
    continue
   }
   const target=plan.deployment_target
   if(target?.host_ids==null){if(target)add(plan);continue}
   for(const hostID of new Set(target.host_ids)){
    const targetID=deploymentHostNodeID(target.id,hostID)
    const current=latest(plan.id,targetID,hostID)
    add({...plan,deployment_target:{...target,id:targetID,host_id:hostID,runtime_id:current?.runtime_id||''}})
   }
  }
 }
 return {plans,ids,unresolved}
}
const applicationCards=computed(()=>applications.value.map(application=>{
 const assigned=!ownsApplication(application)
 const related=assigned||!auth.canAny(['pipeline_run.read'])?[]:runs.value.filter(run=>run.application_id===application.id).sort((left,right)=>(right.row_id||0)-(left.row_id||0)||Date.parse(right.created_at)-Date.parse(left.created_at))
 const run=related[0]
 const repository=assigned?undefined:application.repository?.id?application.repository:repositories.value.find(item=>item.id===application.repository_id)
 const workflowSummaries=(assigned?[]:application.workflows||[]).map(workflow=>{
  const latestRun=related.find(item=>item.workflow_id===workflow.id)
  return {
   workflow,
   latestRun,
   state:applicationRunStatus(latestRun),
   source:workflowSourceLabel(workflow),
  }
 })
 const currentWorkflow=run?workflowSummaries.find(item=>item.workflow.id===run.workflow_id)?.workflow:workflowSummaries[0]?.workflow
 const runIDs=new Set(related.map(item=>item.id))
 const showInstances=!assigned&&canReadDeployments.value
 const records=!showInstances?[]:deployments.value.filter(record=>!record.shared_read_only&&
  (record.application_id?record.application_id===application.id:runIDs.has(record.pipeline_run_id||'')))
 const {plans,ids,unresolved}=applicationInstanceScope(application,records)
 const deploymentInstances=!showInstances?[]:selectCurrentDeploymentInstances(application.id,records,runIDs,ids,plans)
 const locations=!showInstances?{waiting:[],history:[]}:applicationDeploymentLocations(application.id,records,runIDs,plans,deploymentInstances,unresolved)
 const countReady=showInstances&&resourceReady.value.deployments&&(!application.workflows?.some(workflow=>workflow.stages?.some(stage=>stage.tasks.some(task=>task.config?.deployment_plan_id)))||resourceReady.value['deployment-plans'])
 return {
  application,run,repository,workflowSummaries,deploymentInstances,locations,assigned,countReady,deploymentPlanIDs:ids,
  otherWorkflowCount:workflowSummaries.length-(currentWorkflow?1:0),
  latestWorkflowName:currentWorkflow?workflowDisplayName(currentWorkflow):run?.workflow_id?`${t('applicationCard.workflow')} ${run.workflow_id.slice(0,8)}`:'',
  enabledWorkflowCount:workflowSummaries.filter(item=>item.workflow.is_active).length,
  state:applicationRunStatus(run),sync:applicationSyncStatus(application.sync_status),
 }
}))
type ApplicationCard=(typeof applicationCards.value)[number]
function matchesApplicationFilter(card:ApplicationCard,filter:ApplicationStatusFilter){
 if(filter==='running')return card.state.live
 if(filter==='inactive')return !card.application.is_active
 return true
}
const searchedApplicationCards=computed(()=>{
 const query=applicationSearch.value.trim().toLocaleLowerCase()
 return applicationCards.value.filter(card=>!query||[
  card.application.name,card.application.description,...(applicationDomains.value[card.application.id]?.bindings??[]).map(item=>item.name),
  card.repository?.name,...card.workflowSummaries.map(item=>item.workflow.name),
  ...(card.countReady&&canReadDeployments.value?card.deploymentInstances.flatMap(instanceResources):[]),
 ].some(value=>value?.toLocaleLowerCase().includes(query)))
})
const applicationFilters=computed(()=>APPLICATION_STATUS_FILTERS.map(key=>({key,label:t(`applicationWorkspace.filters.${key}`),count:searchedApplicationCards.value.filter(card=>matchesApplicationFilter(card,key)).length})))
const applicationFilterOptions=computed(()=>applicationFilters.value.map(filter=>({value:filter.key,label:`${filter.label} (${filter.count})`})))
const visibleApplicationCards=computed(()=>searchedApplicationCards.value.filter(card=>matchesApplicationFilter(card,applicationFilter.value)))
const canReadApplicationConfiguration=computed(()=>auth.canAny(['delivery_variable.read']))
const applicationDrawerID=ref('')
const applicationHistoryID=ref('')
const applicationDrawerTab=computed(()=>applicationDetailTab(applicationDrawerID.value))
const applicationDrawerTitle=computed(()=>{
 if(applicationDrawerTab.value==='deployments')return t('applicationCard.deploymentInstances')
 if(applicationDrawerTab.value==='environment')return t('applicationWorkspace.environmentConfiguration')
 return t('applicationCard.linkedWorkflows')
})
// 仅保留同一抽屉的主机组选择。切走时卸载配置编辑器，返回时按当前权限重新读取。
const applicationConfigGroup=ref('')
const applicationDrawerCard=computed(()=>applicationCards.value.find(card=>!card.assigned&&card.application.id===applicationDrawerID.value))
const applicationDrawerOpen=computed({get:()=>Boolean(applicationDrawerCard.value&&applicationDrawerID.value),set:(value:boolean)=>{if(!value)closeApplicationDetails()}})
const deploymentEnvironment=shallowRef<{matches:(workflowID?:string)=>boolean;selected?:string}>()
function setDeploymentEnvironment(panel:unknown){deploymentEnvironment.value=panel as typeof deploymentEnvironment.value}
const instancePage=reactive({current:1,pageSize:10})
const workflowPage=reactive({current:1,pageSize:10})
watch(()=>deploymentEnvironment.value?.selected,()=>{instancePage.current=1})
usePageSizePreference(()=>props.section==='applications'?'application-instances':'',toRef(instancePage,'pageSize'))
usePageSizePreference(()=>props.section==='applications'?'application-workflows':'',toRef(workflowPage,'pageSize'))
function changeInstancePage(current:number,pageSize:number){Object.assign(instancePage,{current,pageSize})}
function changeWorkflowPage(current:number,pageSize:number){Object.assign(workflowPage,{current,pageSize})}
const filteredDeploymentInstances=computed(()=>{
 if(!canReadDeployments.value||!applicationDrawerOpen.value||applicationDrawerTab.value!=='deployments')return []
 const records=applicationDrawerCard.value?.deploymentInstances??[]
 const environment=deploymentEnvironment.value
 return environment?records.filter(record=>environment.matches(record.workflow_id)):records
})
const visibleDeploymentInstances=computed(()=>pageRows(filteredDeploymentInstances.value,instancePage))
function locationIDs(key:'hosts'|'kubernetes/clusters'){
 const kubernetes=key==='kubernetes/clusters'
 return [...new Set(visibleDeploymentInstances.value.flatMap(record=>{
  if((record.platform==='kubernetes')!==kubernetes)return []
  return (kubernetes?record.runtime_id:record.host_id)||[]
 }))].sort()
}
watch([()=>filteredDeploymentInstances.value.length,()=>instancePage.pageSize],([count,size])=>{
 instancePage.current=Math.min(instancePage.current,Math.max(1,Math.ceil(count/size)))
})
const applicationPageState=reactive({current:1,pageSize:10})
usePageSizePreference(()=>props.section==='applications'?'applications':'',toRef(applicationPageState,'pageSize'))
const pagedApplicationCards=computed(()=>pageRows(visibleApplicationCards.value,applicationPageState))
const releasePlanWorkspace=ref<InstanceType<typeof ReleasePlanWorkspace>>()
function changeApplicationPage(current:number,pageSize:number){
 applicationPageState.current=current
 applicationPageState.pageSize=pageSize
}
function closeApplicationDetails(){expandedApplications.value={};applicationHistoryID.value='';applicationDrawerID.value='';applicationConfigGroup.value=''}
watch([()=>visibleApplicationCards.value.length,()=>applicationPageState.pageSize],([count,size])=>{
 applicationPageState.current=Math.min(applicationPageState.current,Math.max(1,Math.ceil(count/size)))
})
watch([applicationSearch,applicationFilter],()=>{applicationPageState.current=1})
// 本地分页期间，刚进入当前页的行可能错过了后台更新。合并连续输入，只校准最终选择。
watch([applicationSearch,applicationFilter,()=>applicationPageState.current,()=>applicationPageState.pageSize],()=>{
 if(props.section==='applications'&&stopDeliveryEvents&&resourceReady.value.applications)queueDeliveryRefresh({type:'changed'},true,true)
})
watch(()=>releasePlanWorkspace.value?.planPagination,(page,previous)=>{
 if(page&&previous&&stopDeliveryEvents)queueDeliveryRefresh({type:'changed'},true,true)
})
watch(()=>applicationCards.value.map(card=>card.application.id).join(','),()=>{if(applicationDrawerID.value&&!applicationDrawerCard.value)closeApplicationDetails()})
const expandedApplicationIDs=computed(()=>visibleApplicationCards.value.filter(card=>applicationDetailsOpen(card.application.id)).map(card=>card.application.id))
const applicationColumns=computed(()=>[
 {key:'application',title:t('applicationWorkspace.columns.application'),width:164,minWidth:112},
 {key:'repository',title:t('applicationCard.repository'),width:156,minWidth:120},
 {key:'run',title:t('applicationCard.latestRun'),width:242,minWidth:170},
 {key:'resources',title:t('applicationWorkspace.columns.resources'),width:(canReadApplicationConfiguration.value?144:112)+(canReadDeployments.value?82:0),minWidth:100},
 {key:'actions',title:t('applicationWorkspace.columns.actions'),width:canExecute.value?150:70,minWidth:canExecute.value?(locale.value==='en-US'?150:136):64,fixed:'right' as const,align:'right' as const},
].filter(column=>column.key!=='actions'||(canExecute.value||hasApplicationMoreActions.value)&&applications.value.some(ownsApplication)))
const applicationWorkflowColumns=computed(()=>[
 {key:'name',title:t('applicationCard.workflow'),width:300},
 {key:'enabled',title:t('applicationWorkspace.columns.status'),width:75},
 {key:'source',title:t('applicationWorkspace.columns.source'),width:200},
 {key:'tasks',title:t('applicationWorkspace.columns.tasks'),width:175},
 {key:'actions',title:t('applicationWorkspace.columns.actions'),width:190,fixed:'right' as const,align:'right' as const},
].filter(column=>!compactWorkflows.value||['name','actions'].includes(column.key)).map(column=>compactWorkflows.value
 ? {...column,width:column.key==='actions'?112:undefined,fixed:undefined} : column))
const compactWorkflows=ref(false)
let workflowMedia:MediaQueryList|undefined
function syncWorkflowWidth(){compactWorkflows.value=Boolean(workflowMedia?.matches)}
onMounted(()=>{
 workflowMedia=window.matchMedia?.('(max-width: 760px)')
 syncWorkflowWidth()
 workflowMedia?.addEventListener('change',syncWorkflowWidth)
})
onBeforeUnmount(()=>workflowMedia?.removeEventListener('change',syncWorkflowWidth))
const workflowRunPanels=shallowReactive(new Map<string,InstanceType<typeof ApplicationWorkflowRuns>>())
function setWorkflowRunPanel(workflowID:string,panel:unknown){
 if(panel)workflowRunPanels.set(workflowID,panel as InstanceType<typeof ApplicationWorkflowRuns>)
 else workflowRunPanels.delete(workflowID)
}
function applicationTableRow(card:ApplicationCard){return {id:`application-${card.application.id}`}}
function applicationTableRowClass(card:ApplicationCard){return ['apps-table-row',applicationDetailsOpen(card.application.id)?'is-expanded':'',activeApplicationID.value===card.application.id?'is-linked':''].join(' ')}
function resetApplicationFilters(persist=false){
 applicationSearch.value='';applicationFilter.value='all'
 if(persist)persistApplicationBrowsingPreferences()
}
const currentDeploymentRecords=computed(()=>applicationCards.value.flatMap(card=>card.deploymentInstances))
const currentDeploymentIDs=computed(()=>new Set(currentDeploymentRecords.value.map(record=>record.id)))
const localDeploymentIDs=computed(()=>new Set(currentDeploymentRecords.value.filter(record=>!record.shared_read_only).map(record=>record.id)))
const staleDeploymentIDs=new Set<string>()
// 只为正在查看长时间趋势的实例扩大读取范围，沿用原有刷新与权限检查。
const deploymentUsageRanges=new Map<string,number>()

function clearStaleDeploymentState(){
 const ids=currentDeploymentIDs.value
 expandedDeployments.value=retainCurrentDeploymentState(expandedDeployments.value,ids)
 deploymentRuntimeStates.value=retainCurrentDeploymentState(deploymentRuntimeStates.value,ids)
 deploymentRuntimeSnapshots.value=retainCurrentDeploymentState(deploymentRuntimeSnapshots.value,ids)
 deploymentRuntimeErrors.value=retainCurrentDeploymentState(deploymentRuntimeErrors.value,ids)
 // 正在进行的请求保留 loading 标记，响应回来时再检查当前实例，避免并发重复请求。
 for(const id of staleDeploymentIDs)if(!ids.has(id))staleDeploymentIDs.delete(id)
 for(const id of deploymentUsageRanges.keys())if(!ids.has(id))deploymentUsageRanges.delete(id)
}
watch(currentDeploymentIDs,clearStaleDeploymentState)
const releasePlanRunnableCounts=computed<Record<string,number>>(()=>Object.fromEntries(releasePlans.value.map(plan=>[plan.id,releasePlanManualApplicationCount(plan)])))
const releasePlanRunnableApplicationIDs=computed(()=>applications.value.filter(applicationCanManualRelease).map(application=>application.id))

function applicationRunStatus(run?:Run):StatusMeta{
 if(!run)return {tone:'neutral',label:t('applicationCard.runStatus.none'),live:false}
 if(run.stage==='rejected')return {tone:'danger',label:t('pipelineReview.rejected'),live:false}
 if(run.stage==='stopping')return {tone:'warning',label:t('pipelineStop.stopping'),live:true}
 if(run.status==='canceled')return {tone:'neutral',label:t('pipelineStop.stopped'),live:false}
 const states:Record<string,StatusMeta>={
  detected:{tone:'info',label:t('applicationCard.runStatus.detected'),live:false},ready:{tone:'warning',label:t('applicationCard.runStatus.ready'),live:true},
  running:{tone:'info',label:t('applicationCard.runStatus.running'),live:true},awaiting_approval:{tone:'warning',label:t('applicationCard.runStatus.awaitingApproval'),live:true},
  succeeded:{tone:'success',label:t('applicationCard.runStatus.succeeded'),live:false},failed:{tone:'danger',label:t('applicationCard.runStatus.failed'),live:false},skipped:{tone:'neutral',label:t('applicationCard.runStatus.skipped'),live:false},
  blocked:{tone:'danger',label:t('applicationCard.runStatus.blocked'),live:false},canceled:{tone:'neutral',label:t('applicationCard.runStatus.canceled'),live:false},
 }
 return states[run.status]||{tone:'neutral',label:run.status,live:false}
}
function validApplicationName(value:string){return /^[a-z]+(?:_[a-z]+)*$/.test(value)}
function applicationSyncStatus(status:string):StatusMeta{
 const states:Record<string,StatusMeta>={
  checking:{tone:'info',label:t('applicationCard.syncStatus.checking'),live:true},synced:{tone:'success',label:t('applicationCard.syncStatus.synced'),live:false},
  changed:{tone:'warning',label:t('applicationCard.syncStatus.changed'),live:false},failed:{tone:'danger',label:t('applicationCard.syncStatus.failed'),live:false},
  idle:{tone:'neutral',label:t('applicationCard.syncStatus.idle'),live:false},
 }
 return states[status]||{tone:'neutral',label:status||t('applicationCard.syncStatus.idle'),live:false}
}
function workflowSourceLabel(workflow:ApplicationWorkflow){
 const branch=workflow.source.config.branch||'*'
 const events=(workflow.source.config.events||[]).map(event=>t(`applicationCard.trigger.${event}`)).join('、')
 return `分支：${branch}；触发：${events||t('applicationCard.trigger.none')}`
}
function workflowDisplayName(workflow?:ApplicationWorkflow){return workflow?.name||workflow?.workflow_template?.name||t('applicationCard.workflow')}
const canDraftWorkflow=computed(()=>formOpen.value&&formSection.value==='applications'&&canUseMarket.value&&canUseResourceForm()
 &&(!editingID.value||editingApplication.value?.is_active===true))
watch(canDraftWorkflow,allowed=>{if(!allowed)workflowDraftOpen.value=false},{flush:'sync'})
// 待创建的流水线仅保留在本次表单内，不把草稿当作已启用的项目流水线提交。
const draftChoice='pending-draft'
const applicationWorkflowChoice=computed({
 get:()=>workflowDraft.value?draftChoice:(editingID.value?selectedWorkflowTemplateID.value:appForm.workflow_template_id)||undefined,
 set:(value:string|undefined)=>{
  if(value===draftChoice)return
  workflowDraft.value=undefined
  if(editingID.value)selectedWorkflowTemplateID.value=value||''
  else appForm.workflow_template_id=value||''
 },
})
const workflowChoices=computed(()=>{
 const counts=new Map<string,number>()
 for(const item of availableWorkflowTemplates.value)counts.set(item.name,(counts.get(item.name)||0)+1)
 const choices=availableWorkflowTemplates.value.map(item=>({
  value:item.id,label:item.applicationName&&(counts.get(item.name)||0)>1?item.name+'（'+item.applicationName+'）':item.name,
 }))
 const draft=workflowDraft.value
 if(draft)choices.unshift({value:draftChoice,label:t('applicationForm.pendingWorkflow',{name:draft.name||draft.presetName})})
 return choices
})
function deploymentKind(record:DeploymentRecord){
 const kind=record.deployment_plan_kind||record.platform
 if(kind==='compose_stack')return 'compose'
 return ['docker','compose','kubernetes','script'].includes(kind)?kind:'script'
}
function deploymentKindLabel(record:DeploymentRecord){return record.deployment_plan_kind==='compose_stack'?'Docker Compose':t(`applicationCard.deploymentKind.${deploymentKind(record)}`)}
function usesProjectDocker(record:DeploymentRecord){return !record.shared_read_only&&deploymentKind(record)==='docker'}
function deploymentInstanceName(record:DeploymentRecord){return record.container_name||record.compose_service||record.workload_name||record.target_name||t('applicationCard.unknownInstance')}
function infrastructureName(target:NonNullable<InstancePlan['deployment_target']>,snapshotName?:string){
 return target.platform==='kubernetes'?clustersByID.value.get(target.runtime_id||'')||target.runtime_id:
  hostsByID.value.get(target.host_id||'')||snapshotName||target.host_id||target.runtime_id
}
function targetInfrastructure(target:NonNullable<InstancePlan['deployment_target']>,snapshotName?:string){
 const name=infrastructureName(target,snapshotName)
 return name?t(target.platform==='kubernetes'?'applicationWorkspace.cluster':'applicationWorkspace.host')+' '+name:''
}
function instanceResources(record:DeploymentRecord){
 const stack=record.deployment_plan_kind==='compose_stack'
 const project=record.compose_project||(stack?deploymentRuntimeStates.value[record.id]?.name:'')
 const parts=record.platform==='kubernetes'?[record.workload_name,record.namespace]:
  [project,record.compose_service||record.container_name||record.workload_name]
 const resources=parts.filter((value):value is string=>Boolean(value))
 return resources.length?resources:[record.task_name||t('applicationCard.unknownInstance')]
}
function instanceContext(record:DeploymentRecord){
 return [...instanceResources(record),targetInfrastructure(record,record.host_name)].filter(Boolean)
}
function recordPipeline(card:ApplicationCard,record:DeploymentRecord){
 const workflow=record.workflow_name||card.workflowSummaries.find(item=>item.workflow.id===record.workflow_id)?.workflow.name||record.workflow_id
 return [workflow,record.task_name].filter(Boolean).join(' / ')||t('instanceEnvironments.unknown')
}
function instanceVersion(record:DeploymentRecord){
 if(!auth.canAny(['pipeline_run.read']))return ''
 const ref=parseGitReference(record)
 const branch=record.source_branch?.replace(/^refs\/heads\//,'')
 const target=record.target_branch?.replace(/^refs\/heads\//,'')
 if(branch&&ref.kind!=='tag')return t('instanceEnvironments.branch')+' '+[branch,target].filter(Boolean).join(' → ')
 return ref.name?t('instanceEnvironments.'+ref.kind)+' '+ref.name:''
}
function recordSource(card:ApplicationCard,record:DeploymentRecord){
 return [recordPipeline(card,record),instanceVersion(record),record.operation==='rollback'?t('instanceEnvironments.rollback'):''].filter(Boolean).join(' / ')
}
function waitingStatus(record?:DeploymentRecord):StatusMeta{
 if(!record||record.status==='succeeded')return {tone:'neutral',label:'待部署',live:false}
 if(record.status==='awaiting_approval')return {tone:'warning',label:'待审核',live:false}
 if(record.status==='canceled')return {tone:'neutral',label:'已取消',live:false}
 return deploymentStatus(record)
}
function deploymentImageLabel(record:DeploymentRecord){return record.image_display||record.image||t('applicationCard.noImage')}
function deploymentStatus(record:DeploymentRecord):StatusMeta{
 const states:Record<string,StatusMeta>={
  queued:{tone:'warning',label:t('applicationCard.deploymentStatus.queued'),live:true},
  running:{tone:'info',label:t('applicationCard.deploymentStatus.running'),live:true},
  succeeded:{tone:'success',label:t('applicationCard.deploymentStatus.succeeded'),live:false},
  failed:{tone:'danger',label:'部署失败',live:false},
 }
 return states[record.status]||{tone:'neutral',label:record.status,live:false}
}
function currentDeploymentStatus(record:DeploymentRecord):StatusMeta{
 const runtime=deploymentRuntimeStates.value[record.id]
 const snapshot=deploymentRuntimeSnapshots.value[record.id]
 if(snapshot?.state==='stale')return {tone:'warning',label:'上次同步结果',live:false}
 if(deploymentRuntimeErrors.value[record.id]||snapshot?.state==='unavailable')return {tone:'warning',label:'状态不可用',live:false}
 if(snapshot?.state==='pending'||deploymentRuntimeLoading.value[record.id]&&!runtime)return {tone:'neutral',label:'等待后台同步',live:false}
 if(runtime){
  if(runtime.kind==='kubernetes'){
   if(runtime.state==='stopped')return {tone:'neutral',label:'已停止',live:false}
   if(runtime.state==='progressing')return {tone:'warning',label:'调整中',live:true}
   if(runtime.running)return {tone:'success',label:'运行中',live:true}
  }
  if(runtime.kind==='compose')return composeRuntimeStatus(runtime.state,runtime.running)
  if(runtime.kind==='docker'){
   if(runtime.running)return {tone:'success',label:'运行中',live:true}
   return {tone:'neutral',label:'已停止',live:false}
  }
 }
 if(!usesProjectDocker(record)||!canReadContainerLogs.value)return deploymentStatus(record)
 if(dockerRuntimeSnapshots.value[record.runtime_id]?.state==='pending')return {tone:'neutral',label:'等待后台同步',live:false}
 if(dockerRuntimeSnapshots.value[record.runtime_id]?.state==='stale')return {tone:'warning',label:'上次同步结果',live:false}
 if(dockerRuntimeErrors.value[record.runtime_id]||dockerRuntimeSnapshots.value[record.runtime_id]?.state==='unavailable')return {tone:'warning',label:t('applicationCard.containerState.unavailable'),live:false}
 if(!dockerRuntimeLoaded.value[record.runtime_id])return deploymentStatus(record)
 const container=dockerContainerForDeployment(record)
 if(!container)return {tone:'danger',label:t('applicationCard.containerState.missing'),live:false}
 const states:Record<string,StatusMeta>={
  running:{tone:'success',label:t('applicationCard.containerState.running'),live:true},
  restarting:{tone:'warning',label:t('applicationCard.containerState.restarting'),live:true},
  created:{tone:'warning',label:t('applicationCard.containerState.created'),live:false},
  paused:{tone:'warning',label:t('applicationCard.containerState.paused'),live:false},
  exited:{tone:'danger',label:t('applicationCard.containerState.exited'),live:false},
  dead:{tone:'danger',label:t('applicationCard.containerState.dead'),live:false},
 }
 return states[container.state]||{tone:'neutral',label:t('applicationCard.containerState.unknown'),live:false}
}
function applicationDetailsOpen(applicationID:string){return Boolean(expandedApplications.value[applicationID])}
function applicationDetailTab(applicationID:string){
 const tab=applicationDetailTabs.value[applicationID]
 if(tab==='environment'&&!canReadApplicationConfiguration.value)return 'workflows'
 return tab||'workflows'
}
function toggleApplicationDetails(card:ApplicationCard,tab:ApplicationDetailTab=applicationDetailTab(card.application.id)){
 if(card.assigned||!ownsApplication(card.application)||(tab==='deployments'&&!canReadDeployments.value))return
 const applicationID=card.application.id
 if(applicationDrawerID.value!==applicationID||tab!=='workflows')applicationHistoryID.value=''
 if(applicationDrawerID.value!==applicationID)applicationConfigGroup.value=''
 applicationDrawerID.value=applicationID
 applicationDetailTabs.value[applicationID]=tab
 expandedApplications.value={[applicationID]:true}
 instancePage.current=1
 workflowPage.current=1
}
function openApplicationRuns(card:ApplicationCard){
 if(!ownsApplication(card.application))return
 toggleApplicationDetails(card,'workflows')
 const id=card.run?.workflow_id
 // 固定点击时的流水线。后台刷新或历史关联已解除时，不替用户展开另一条。
 applicationHistoryID.value=id&&auth.canAny(['pipeline_run.read'])&&card.workflowSummaries.some(item=>item.workflow.id===id)?id:''
}
const drawerWorkflows=computed(()=>{
 const items=applicationDrawerCard.value?.workflowSummaries||[]
 const index=items.findIndex(item=>item.workflow.id===applicationHistoryID.value)
 const ordered=index>0?[items[index]!,...items.slice(0,index),...items.slice(index+1)]:items
 return pageRows(ordered,workflowPage)
})
watch([()=>applicationDrawerCard.value?.workflowSummaries.length??0,()=>workflowPage.pageSize],([count,size])=>{
 workflowPage.current=Math.min(workflowPage.current,Math.max(1,Math.ceil(count/size)))
})
async function checkApplicationUpdates(application:Application){
 if(!ownsApplication(application)||!canExecute.value||checkingApplicationIDs.value[application.id]||application.sync_status==='checking')return
 checkingApplicationIDs.value[application.id]=true
 try{
  await client.post(`/applications/${encodeURIComponent(application.id)}/sync`,undefined,{timeout:35000})
  await refreshApplicationState()
 }catch(error){message.error(apiErrorMessage(error))}
 finally{delete checkingApplicationIDs.value[application.id]}
}
function deploymentDetailsOpen(record:DeploymentRecord){return Boolean(expandedDeployments.value[record.id])&&deploymentDetailsAvailable(record)}
function lifecycleScriptAvailable(record:DeploymentRecord,action:'restart'|'stop'){
 if(record.deployment_plan_kind==='compose_stack'){
  const runtime=deploymentRuntimeStates.value[record.id]
  return !deploymentRuntimeErrors.value[record.id]&&deploymentRuntimeSnapshots.value[record.id]?.state!=='stale'&&runtime?.kind==='compose'&&!!runtime.services?.length&&runtime.services.some(service=>!service.run_to_completion)&&runtime.services.every(service=>service.count>0&&(!service.run_to_completion||service.state==='completed'))
 }
 if(deploymentKind(record)!=='script')return true
 const runtime=deploymentRuntimeStates.value[record.id]
 return Boolean(action==='restart'?runtime?.restart_configured:runtime?.stop_configured)
}
function runtimeActionKey(record:DeploymentRecord,action:string){return `${record.id}:${action}`}
function supportsImageRollback(record:DeploymentRecord){
 if(record.shared_read_only)return false
 return ['docker','kubernetes'].includes(deploymentKind(record))||record.status==='succeeded'&&(record.deployment_plan_kind==='compose'&&Boolean(record.compose_service)||record.deployment_plan_kind==='compose_stack'&&record.platform==='ssh')
}
function deploymentRollbackTitle(record:DeploymentRecord){
 return record.deployment_plan_kind==='compose_stack'?rollbackT('rollback.stackTitle'):rollbackT('rollback.title')
}
function openDeploymentRollback(record:DeploymentRecord){
 if(!canReadDeployments.value||!canControlDeployments.value||!supportsImageRollback(record))return
 rollbackDialog.sourceID=record.id;rollbackDialog.pipelineRunID=record.pipeline_run_id||'';rollbackDialog.open=true
}
function acceptRollbackRecord(record:RollbackRecord){
 const existing=deployments.value.find(item=>item.id===record.id)
 deployments.value=[{...existing,...record} as DeploymentRecord,...deployments.value.filter(item=>item.id!==record.id)]
 if(releasePlanResources.open&&record.pipeline_run_id===releasePlanResources.pipelineRunID){
  releasePlanResources.records=[{...existing,...record} as DeploymentRecord,...releasePlanResources.records.filter(item=>item.id!==record.id)]
 }
 queueDeliveryRefresh()
}
function completeRollbackRecord(record:RollbackRecord){
 if(record.status==='succeeded'&&props.section==='applications')expandedDeployments.value[record.id]=true
 queueDeliveryRefresh()
}
async function refreshRollbackRecords(){
 const pipelineRunID=rollbackDialog.open?rollbackDialog.pipelineRunID:releasePlanResources.open?releasePlanResources.pipelineRunID:''
 if(!canReadDeployments.value||!pipelineRunID)return
 const scope=resourceScopeKey()
 const response=await client.get<{deployments:DeploymentRecord[]}>(`/deployments?pipeline_run_id=${encodeURIComponent(pipelineRunID)}&limit=200`,resourceReadOptions())
 if(scope!==resourceScopeKey()||!canReadDeployments.value||!(rollbackDialog.open&&rollbackDialog.pipelineRunID===pipelineRunID||releasePlanResources.open&&releasePlanResources.pipelineRunID===pipelineRunID))return
 const records=mergeDeploymentRecords((response.data.deployments||[]).filter(record=>record.pipeline_run_id===pipelineRunID))
 if(releasePlanResources.open&&pipelineRunID===releasePlanResources.pipelineRunID)releasePlanResources.records=records
}
function needsDeploymentUsage(requested:number,provided:number){
 // 3 天与 7 天共用保留期内的数据。缩回 3 至 24 小时时需要更细的历史峰值。
 return Math.min(requested,4320)>provided||(requested>60&&requested<=1440&&provided>1440)
}
function setDeploymentUsageRange(record:DeploymentRecord,minutes:number){
 const previous=deploymentUsageRanges.get(record.id)??15
 const next=Math.max(minutes,15)
 if(next>15)deploymentUsageRanges.set(record.id,next)
 else deploymentUsageRanges.delete(record.id)
 if(!needsDeploymentUsage(next,previous))return
 const cached=deploymentRuntimeStates.value[record.id]?.usage
 if(!cached?.history_partial&&cached?.from&&cached.to&&!needsDeploymentUsage(next,Math.round((Date.parse(cached.to)-Date.parse(cached.from))/60_000)))return
 void loadDeploymentRuntime(record,true)
}
async function loadDeploymentRuntime(record:DeploymentRecord,force=false){
 if(record.shared_read_only)return
 if(record.runtime_deleted_at||!currentDeploymentIDs.value.has(record.id)||staleDeploymentIDs.has(record.id)||!canReadDeployments.value||deploymentRuntimeLoading.value[record.id]||(!force&&deploymentRuntimeStates.value[record.id]))return
 const scope=resourceScopeKey()
 // 控制回执可能先于快照返回，旧请求不能再覆盖操作结果。
 const previous=deploymentRuntimeStates.value[record.id]
 const minutes=deploymentUsageRanges.get(record.id)??15
 const current=()=>!planExecutionDisposed&&scope===resourceScopeKey()&&canReadDeployments.value&&currentDeploymentIDs.value.has(record.id)&&deploymentRuntimeStates.value[record.id]===previous
 deploymentRuntimeLoading.value[record.id]=true
 try{
  const {data}=await client.get<DeploymentRuntimeResponse>(`/deployments/${encodeURIComponent(record.id)}/runtime`,{
   ...resourceReadOptions(),timeout:35_000,params:minutes>15?{usage_minutes:minutes}:undefined,
  })
  if(current()){
   if(data.snapshot)deploymentRuntimeSnapshots.value[record.id]=data.snapshot
   if(data.runtime)deploymentRuntimeStates.value[record.id]=data.runtime
   else delete deploymentRuntimeStates.value[record.id]
   delete deploymentRuntimeErrors.value[record.id]
  }
 }catch(error){
  if(!current())return
  deploymentRuntimeErrors.value[record.id]=apiErrorMessage(error)
  const code=isAxiosError(error)?error.response?.data?.code:''
  if(code==='deployment_not_current'||code==='runtime_instance_removed'){
   delete deploymentRuntimeStates.value[record.id]
   delete deploymentRuntimeSnapshots.value[record.id]
   staleDeploymentIDs.add(record.id)
   // 检查期间可能已完成新部署，重新加载列表，不再请求旧实例。
   void refreshApplicationState()
  }
 }finally{
  if(scope===resourceScopeKey()){
   delete deploymentRuntimeLoading.value[record.id]
   // 在途请求只补读最后一次选择所需的范围和精度。
   const changed=dirtyDeployments.delete(record.id)&&canRefreshVisibleRuntime()&&visibleDeploymentInstances.value.some(item=>item.id===record.id)
   if(!planExecutionDisposed&&(changed||needsDeploymentUsage(deploymentUsageRanges.get(record.id)??15,minutes)))void loadDeploymentRuntime(record,true)
  }
 }
}
async function executeDeploymentRuntimeAction(record:DeploymentRecord,action:'restart'|'stop',replicas?:number){
 if(record.shared_read_only)return
 const key=runtimeActionKey(record,action)
 deploymentRuntimeAction.value=key
 try{
  const response=await client.post<{runtime:DeploymentRuntimeState}>(`/deployments/${encodeURIComponent(record.id)}/runtime/${action}`,replicas===undefined?undefined:{replicas},{timeout:3700_000})
  deploymentRuntimeStates.value[record.id]=response.data.runtime
  delete deploymentRuntimeSnapshots.value[record.id]
  delete deploymentRuntimeErrors.value[record.id]
  if(deploymentKind(record)==='docker')await loadDockerRuntime(record.runtime_id,true)
  const actionLabel=action==='restart'?'重启':'停止'
  message.success(`${deploymentInstanceName(record)}已${actionLabel}`)
  if(response.data.runtime.output){lifecycleOutput.open=true;lifecycleOutput.title=`${actionLabel}命令输出：${deploymentInstanceName(record)}`;lifecycleOutput.output=response.data.runtime.output}
 }catch(error){message.error(apiErrorMessage(error))}finally{deploymentRuntimeAction.value=''}
}
function confirmDeploymentRuntimeAction(record:DeploymentRecord,action:'restart'|'stop'){
 if(record.shared_read_only)return
 if(record.deployment_plan_kind==='docker'){
  const containerID=deploymentRuntimeStates.value[record.id]?.resource_id||dockerContainerForDeployment(record)?.id
  if(containerID)openComposeContainerControl(record,containerID,action)
  return
 }
 if(!canControlDeployments.value||!localDeploymentIDs.value.has(record.id)||deploymentRuntimeAction.value)return
 if(record.deployment_plan_kind==='compose_stack'&&!canComposeContainerControl(action))return
 if(!lifecycleScriptAvailable(record,action)){message.warning(deploymentKind(record)==='script'?`请先在该 Shell 部署实例中保存${action==='restart'?'重启':'停止'}命令`:'请先确认当前 Compose 服务状态完整可用');return}
 const actionLabel=action==='restart'?'重启':'停止'
 Modal.confirm({
  title:`确认${actionLabel}${deploymentInstanceName(record)}？`,
  content:record.deployment_plan_kind==='compose_stack'?`将${actionLabel}本次部署范围内的 Compose 服务：${deploymentRuntimeStates.value[record.id]?.services?.filter(service=>!service.run_to_completion).map(service=>service.name).join('、')}。镜像、配置及数据卷保持不变。`:deploymentKind(record)==='script'?`将执行该部署实例中已经保存的${actionLabel} Shell 命令。`:`操作当前${deploymentKindLabel(record)}运行资源。`,
  okText:actionLabel,cancelText:'取消',okType:action==='stop'?'danger':'primary',
 onOk:()=>executeDeploymentRuntimeAction(record,action),
 })
}
async function removeDeploymentRuntime(record:DeploymentRecord){
 if(record.shared_read_only)return
 const key=runtimeActionKey(record,'remove')
 deploymentRuntimeAction.value=key
 try{
  await client.delete(`/deployments/${encodeURIComponent(record.id)}/runtime`,{timeout:3700_000})
  const deletedAt=new Date().toISOString()
  deployments.value=deployments.value.map(item=>item.id===record.id?{...item,runtime_deleted_at:deletedAt}:item)
  delete expandedDeployments.value[record.id]
  delete deploymentRuntimeStates.value[record.id]
  delete deploymentRuntimeSnapshots.value[record.id]
  delete deploymentRuntimeErrors.value[record.id]
  delete deploymentRuntimeLoading.value[record.id]
  message.success('容器实例已删除；下一次部署成功后将自动恢复监控')
 }catch(error){message.error(apiErrorMessage(error))}finally{deploymentRuntimeAction.value=''}
}
function confirmDeploymentRuntimeRemoval(record:DeploymentRecord){
 if(record.shared_read_only)return
 Modal.confirm({
  title:`确认删除容器实例 ${deploymentInstanceName(record)}？`,
  content:'容器会被强制停止并删除，但不会删除镜像和数据卷。删除后不再监控这条实例，直到下一次部署成功。',
  okText:'删除实例',cancelText:'取消',okType:'danger',
  onOk:()=>removeDeploymentRuntime(record),
 })
}
async function openShellControlConfiguration(record:DeploymentRecord){
 if(record.shared_read_only)return
 shellControlDialog.open=true;shellControlDialog.record=record;shellControlDialog.loading=true
 shellControlDialog.restart_script='';shellControlDialog.stop_script='';shellControlDialog.timeout_seconds=300
 try{
  const response=await client.get<{configuration:ShellControlConfiguration}>(`/deployments/${encodeURIComponent(record.id)}/runtime/configuration`)
  const configuration=response.data.configuration
  shellControlDialog.restart_script=configuration.restart_script||''
  shellControlDialog.stop_script=configuration.stop_script||''
  shellControlDialog.timeout_seconds=configuration.timeout_seconds||300
 }catch(error){message.error(apiErrorMessage(error));shellControlDialog.open=false;shellControlDialog.record=null}finally{shellControlDialog.loading=false}
}
async function saveShellControlConfiguration(){
 const record=shellControlDialog.record
 if(!record||record.shared_read_only)return
 shellControlDialog.saving=true
 try{
  await client.put(`/deployments/${encodeURIComponent(record.id)}/runtime/configuration`,{
   restart_script:shellControlDialog.restart_script,stop_script:shellControlDialog.stop_script,
   timeout_seconds:shellControlDialog.timeout_seconds,
  })
  await loadDeploymentRuntime(record,true)
  message.success('Shell 部署实例运行命令已保存')
  shellControlDialog.open=false;shellControlDialog.record=null
 }catch(error){message.error(apiErrorMessage(error))}finally{shellControlDialog.saving=false}
}
function deploymentDetailsAvailable(record:DeploymentRecord){
 if(record.shared_read_only)return false
 return Boolean(deploymentRuntimeErrors.value[record.id])||Boolean(deploymentRuntimeStates.value[record.id]?.services?.length)
}
function dockerContainerTone(record:DeploymentRecord){
 const state=dockerContainerState(record)
 return state==='running'?'is-ready':/missing|unavailable|unchecked|noPermission/.test(state)||state==='—'?'is-unknown':'is-idle'
}
let podLogRequest:AbortController|undefined
onBeforeUnmount(()=>podLogRequest?.abort())
async function openKubernetesDeploymentLogs(record:DeploymentRecord){
 if(record.shared_read_only||!canReadKubernetesWorkload.value||!localDeploymentIDs.value.has(record.id))return
 const project=planExecutionSelectedProject.value,scope=resourceScopeKey(),identity=workloadIdentity(record)
 if(!identity||!project){message.warning(t('k8s.appPodUnavailable'));return}
 podLogRequest?.abort()
 const request=new AbortController()
 podLogRequest=request
 const current=()=>!request.signal.aborted&&scope===resourceScopeKey()&&canReadKubernetesWorkload.value
   &&applicationDetailTab(applicationDrawerID.value)==='deployments'
   &&applicationDrawerCard.value?.deploymentInstances.some(item=>workloadIdentity(item)===identity)
 kubernetesLogOpening.value=record.id
 try{
  const result=await readApplicationPods(record,request.signal,t('k8s.resourceChanged'))
  if(!current())return
  if(result.stale||result.state!=='ok'){message.warning(t(result.stale?'k8s.snapshotStale':result.state==='pending'?'k8s.snapshotPending':'k8s.unavailable'));return}
  const pod=result.items.find(item=>item.current&&item.phase==='Running')
  if(!pod){message.warning(t('k8s.appPodNotRunning'));return}
  composeStream.value=null
  containerLogs.value={open:true,title:pod.name+' / '+record.container_name,path:applicationPodLogPath(record,pod,project)}
 }catch(error){if(current())message.error(kubeSnapshotPending(error)?t('k8s.snapshotPending'):kubeErrorMessage(error))}
 finally{if(podLogRequest===request){podLogRequest=undefined;kubernetesLogOpening.value=''}}
}
function deploymentReplicasLabel(record:DeploymentRecord){
 const runtime=deploymentRuntimeStates.value[record.id]
 if(!runtime)return '—'
 const ready=runtime.ready_replicas, replicas=runtime.replicas
 if(ready===undefined||replicas===undefined)return '—'
 return ready+' / '+replicas+' 就绪'
}
function deploymentReplicasTone(record:DeploymentRecord){
 const runtime=deploymentRuntimeStates.value[record.id]
 if(!runtime||runtime.replicas===undefined||runtime.ready_replicas===undefined)return 'is-unknown'
 if(runtime.replicas===0)return 'is-idle'
 return runtime.ready_replicas<runtime.replicas?'is-warning':'is-ready'
}
function openInstanceLogs(record:DeploymentRecord){
 if(deploymentKind(record)==='kubernetes')return openKubernetesDeploymentLogs(record)
 return openDeploymentLogs(record)
}
async function loadScaleAutoscaler(){
 const record=scaleDialog.record, runtime=record?deploymentRuntimeStates.value[record.id]:undefined
 scaleAutoscalerRequest?.abort()
 const request=new AbortController()
 scaleAutoscalerRequest=request
 const scope=resourceScopeKey()
 const current=()=>!request.signal.aborted&&scaleDialog.open&&scaleDialog.record?.id===record?.id&&resourceScopeKey()===scope
 const cluster=record?.runtime_id, namespace=record?.namespace||runtime?.namespace, workload=record?.workload_name||runtime?.name
 scaleAutoscaler.loading=false;scaleAutoscaler.error='';scaleAutoscaler.exists=false;scaleAutoscaler.min=undefined;scaleAutoscaler.max=undefined;scaleAutoscaler.current=undefined;scaleAutoscaler.cpu=''
 if(!record||!cluster||!namespace||!workload){scaleAutoscaler.error='缺少集群或工作负载信息';return}
 scaleAutoscaler.loading=true
 try{
  const {data}=await client.get<{object?:Record<string,any>}>('/kubernetes/clusters/'+encodeURIComponent(cluster)+'/resources/horizontalpodautoscalers/'+encodeURIComponent(workload),{params:{namespace},signal:request.signal})
  if(!current())return
  const object=data.object
  if(!object){scaleAutoscaler.error='未能读取自动伸缩信息';return}
  const spec=(object.spec||{}) as Record<string,any>, status=(object.status||{}) as Record<string,any>
  if(spec.scaleTargetRef?.kind!=='Deployment'||spec.scaleTargetRef.name!==workload)return
  scaleAutoscaler.exists=true
  scaleAutoscaler.min=typeof spec.minReplicas==='number'?spec.minReplicas:1
  scaleAutoscaler.max=typeof spec.maxReplicas==='number'?spec.maxReplicas:undefined
  scaleAutoscaler.current=typeof status.currentReplicas==='number'?status.currentReplicas:undefined
  const metric=(Array.isArray(spec.metrics)?spec.metrics:[]).find((item:Record<string,any>)=>item?.type==='Resource'&&item?.resource?.name==='cpu')
  scaleAutoscaler.cpu=metric?.resource?.target?.averageUtilization?String(metric.resource.target.averageUtilization)+'%':'未设置'
 }catch(error){
  if(!current())return
  const status=isAxiosError(error)?error.response?.status:undefined
  if(status!==404)scaleAutoscaler.error=apiErrorMessage(error)
 }finally{if(current())scaleAutoscaler.loading=false}
}
watch([() => scaleDialog.open, resourceScopeKey], ([open, scope], [, previousScope]) => {
 if (!open || scope !== previousScope) scaleAutoscalerRequest?.abort()
 if (scope !== previousScope) {
  deploymentRuntimeStates.value={};deploymentRuntimeSnapshots.value={};deploymentRuntimeErrors.value={};deploymentRuntimeLoading.value={}
  dockerRuntimeContainers.value={};dockerRuntimeSnapshots.value={};dockerRuntimeErrors.value={};dockerRuntimeLoaded.value={};dockerRuntimeLoading.value={};dockerRuntimeRequests.clear()
  dirtyDeployments.clear();dirtyDockerRuntimes.clear()
  staleDeploymentIDs.clear()
  deploymentUsageRanges.clear()
  scaleDialog.open=false;scaleDialog.record=null;scaleDialog.replicas=null
  rollbackDialog.open=false;rollbackDialog.sourceID='';rollbackDialog.pipelineRunID=''
 }
}, { flush:'sync' })
function openScaleDialog(record:DeploymentRecord){
 if(!canControlDeployments.value||deploymentRuntimeAction.value||scaleDialog.submitting||!localDeploymentIDs.value.has(record.id))return
 const runtime=deploymentRuntimeStates.value[record.id]
 scaleDialog.record=record;scaleDialog.replicas=runtime?.replicas??null;scaleDialog.open=true
 if(runtime?.replicas===undefined)void loadDeploymentRuntime(record,true)
 void loadScaleAutoscaler()
}
async function submitScale(){
 const record=scaleDialog.record,replicas=scaleDialog.replicas,scope=resourceScopeKey(),desired=scaleRuntime.value?.replicas
 if(!scaleDialog.open||!record||!canControlDeployments.value||!localDeploymentIDs.value.has(record.id)||deploymentRuntimeAction.value||scaleDialog.submitting||desired===undefined||
  replicas===null||!Number.isInteger(replicas)||replicas<0||replicas>1000||replicas===desired)return
 scaleDialog.submitting=true
 const current=()=>scaleDialog.open&&scaleDialog.record?.id===record.id&&resourceScopeKey()===scope&&canControlDeployments.value
 try{
  const response=await client.post<{runtime:DeploymentRuntimeState}>(`/deployments/${encodeURIComponent(record.id)}/runtime/scale`,{replicas},{timeout:3700_000})
  if(!current())return
  deploymentRuntimeStates.value[record.id]=response.data.runtime
  delete deploymentRuntimeSnapshots.value[record.id]
  message.success(`副本数已调整为 ${replicas}`);scaleDialog.open=false
 }catch(error){if(current())message.error(apiErrorMessage(error))}finally{scaleDialog.submitting=false}
}
function normalizeContainerName(value:string){return value.trim().replace(/^\/+/, '')}
function deploymentContainerName(record:DeploymentRecord){return normalizeContainerName(record.container_name||record.workload_name||'')}
function dockerContainerForDeployment(record:DeploymentRecord){
 if(record.shared_read_only)return undefined
 const runtime=deploymentRuntimeStates.value[record.id]
 const containers=dockerRuntimeContainers.value[record.runtime_id]||[]
 if(runtime?.kind==='docker'&&runtime.resource_id)return containers.find(container=>container.id===runtime.resource_id)
 const name=deploymentContainerName(record)
 if(!name)return undefined
 return containers.find(container=>container.id===name||(container.names||[]).some(item=>normalizeContainerName(item)===name))
}
function instancePlatforms(record:DeploymentRecord):ContainerPlatform[]{
 if(record.shared_read_only)return []
 const runtime=deploymentRuntimeStates.value[record.id]
 if(runtime?.services?.length)return servicePlatforms(runtime.services)
 if(!usesProjectDocker(record))return []
 const container=dockerContainerForDeployment(record)
 return [{
  image_architecture:runtime?.image_architecture || container?.image_architecture,
  host_architecture:runtime?.host_architecture || container?.host_architecture,
 }]
}
function dockerTerminalReason(record:DeploymentRecord){
 const container=dockerContainerForDeployment(record)
 if(!container)return t('applicationCard.terminalRunningOnly')
 const runtime=deploymentRuntimeStates.value[record.id]
 if(runtime?.resource_id===container.id&&runtime.terminal_unavailable_reason)return runtime.terminal_unavailable_reason
 return container.state==='running'?'':t('applicationCard.terminalRunningOnly')
}
function dockerContainerState(record:DeploymentRecord){
 if(!canReadContainerLogs.value)return t('applicationCard.containerState.noPermission')
 if(dockerRuntimeErrors.value[record.runtime_id]||dockerRuntimeSnapshots.value[record.runtime_id]?.state==='unavailable')return t('applicationCard.containerState.unavailable')
 if(dockerRuntimeSnapshots.value[record.runtime_id]?.state==='stale')return '上次同步结果'
 const container=dockerContainerForDeployment(record)
 if(!container)return dockerRuntimeLoaded.value[record.runtime_id]?t('applicationCard.containerState.missing'):t('applicationCard.containerState.unchecked')
 const key=['running','created','restarting','paused','exited','dead'].includes(container.state)?container.state:'unknown'
 return t(`applicationCard.containerState.${key}`)
}
async function loadDockerRuntime(runtimeID:string,force=false,silent=false){
 if(!canReadContainerLogs.value||!runtimeID||(!force&&dockerRuntimeLoaded.value[runtimeID]))return
 const pending=dockerRuntimeRequests.get(runtimeID)
 if(pending){await pending;return}
 if(!silent)dockerRuntimeLoading.value[runtimeID]=true
 const scope=resourceScopeKey()
 const current=()=>!planExecutionDisposed&&scope===resourceScopeKey()&&canReadContainerLogs.value
 const request=(async()=>{
  try{
   const response=await client.get<{containers:DockerContainerRecord[]; snapshot?:ResourceSnapshot}>(`/docker/endpoints/${encodeURIComponent(runtimeID)}/containers?all=true`,{...resourceReadOptions(),timeout:35_000})
   if(!current())return
   dockerRuntimeContainers.value[runtimeID]=response.data.containers||[]
   const snapshot=response.data.snapshot
   if(snapshot)dockerRuntimeSnapshots.value[runtimeID]=snapshot
   dockerRuntimeLoaded.value[runtimeID]=!snapshot||snapshot.state==='ok'||snapshot.state==='stale'
   delete dockerRuntimeErrors.value[runtimeID]
  }catch(error){
   if(!current())return
   dockerRuntimeErrors.value[runtimeID]=apiErrorMessage(error)
  }
 })()
 dockerRuntimeRequests.set(runtimeID,request)
 try{await request}finally{
  if(dockerRuntimeRequests.get(runtimeID)===request){
   dockerRuntimeRequests.delete(runtimeID)
   if(dirtyDockerRuntimes.delete(runtimeID)&&current()&&canRefreshVisibleRuntime()&&visibleDeploymentInstances.value.some(record=>record.runtime_id===runtimeID&&usesProjectDocker(record)))void loadDockerRuntime(runtimeID,true,true)
  }
  if(!silent&&scope===resourceScopeKey())dockerRuntimeLoading.value[runtimeID]=false
 }
}
function toggleDeploymentDetails(record:DeploymentRecord){
 if(record.shared_read_only)return
 const open=!expandedDeployments.value[record.id]
 expandedDeployments.value[record.id]=open
 if(open)void loadDeploymentRuntime(record)
 if(open&&deploymentKind(record)==='docker'&&canReadContainerLogs.value)void loadDockerRuntime(record.runtime_id)
}
function deploymentStreamPath(record:DeploymentRecord,terminal=false){
 const container=dockerContainerForDeployment(record)
 if(!record.runtime_id||!container?.id)return ''
 const endpoint=encodeURIComponent(record.runtime_id),id=encodeURIComponent(container.id)
 return terminal?`/api/v1/terminals/docker/${endpoint}/containers/${id}/ws`:`/api/v1/docker/endpoints/${endpoint}/containers/${id}/logs/ws`
}
async function openDeploymentLogs(record:DeploymentRecord){
 if(record.shared_read_only)return
 if(!canReadContainerLogs.value){message.warning('没有读取容器日志的权限');return}
 await loadDockerRuntime(record.runtime_id,true)
 const container=dockerContainerForDeployment(record)
 if(!container){message.warning('未在当前 Docker 运行时中找到对应容器');return}
 const name=deploymentContainerName(record)||container.names?.[0]||container.id
 composeStream.value=null
 containerLogs.value={
  open:true,
  title:t('containerLogs.title',{name}),
  path:`/api/v1/docker/endpoints/${encodeURIComponent(record.runtime_id)}/containers/${encodeURIComponent(container.id)}/logs/ws`,
 }
}
async function openDeploymentTerminal(record:DeploymentRecord){
 if(record.shared_read_only)return
 if(!canReadContainerLogs.value||!canOpenContainerTerminal.value){message.warning('没有打开容器终端的权限');return}
 await loadDockerRuntime(record.runtime_id,true)
 const container=dockerContainerForDeployment(record)
 if(!container){message.warning('未在当前 Docker 运行时中找到对应容器');return}
 const reason=dockerTerminalReason(record)
 if(reason){message.warning(reason);return}
 composeStream.value=null
 terminal.value={
  open:true,
  title:`容器终端：${deploymentContainerName(record)||container.names?.[0]||container.id}`,
  path:`/api/v1/terminals/docker/${encodeURIComponent(record.runtime_id)}/containers/${encodeURIComponent(container.id)}/ws`,
 }
}
function containerInstanceVisible(deploymentID:string,containerID?:string){
 if(props.section!=='applications'||!applicationDrawerOpen.value||applicationDetailTab(applicationDrawerID.value)!=='deployments'||!localDeploymentIDs.value.has(deploymentID))return false
 const record=applicationDrawerCard.value?.deploymentInstances.find(item=>item.id===deploymentID)
 if(!record||record.shared_read_only)return false
 // 单容器操作就在实例行上。只有服务列表中的容器需要展开后才能操作。
 if(record.deployment_plan_kind==='docker'){
  const runtime=deploymentRuntimeStates.value[deploymentID]
  return !!containerID&&runtime?.kind==='docker'&&runtime.resource_id===containerID
 }
 return Boolean(expandedDeployments.value[deploymentID])
}
function composeContainerAccess(deploymentID:string,action:'logs'|'terminal'){
 return auth.authorizationState==='ready'&&canReadDeployments.value&&canReadContainerLogs.value&&(action==='logs'||canOpenContainerTerminal.value)&&containerInstanceVisible(deploymentID)
}
async function openComposeContainerStream(record:DeploymentRecord,containerID:string,action:'logs'|'terminal'){
 if(!['compose','custom'].includes(deploymentRuntimeStates.value[record.id]?.kind||'')||!composeContainerAccess(record.id,action)||composeContainerOpening.value)return
 const previousRuntimeID=deploymentRuntimeStates.value[record.id]?.runtime_id
 if(!previousRuntimeID)return
 const scope=resourceScopeKey(),controller=new AbortController()
 composeContainerController=controller;composeActionDeploymentID=record.id;composeActionScope=scope;composeContainerOpening.value=containerID
 const current=()=>!planExecutionDisposed&&!controller.signal.aborted&&composeContainerController===controller&&scope===resourceScopeKey()&&composeContainerAccess(record.id,action)
 try{
  // 重新读取冻结范围，只接受原容器 ID；容器重建后不按名称替换连接目标。
  const {data}=await client.get<DeploymentRuntimeResponse>(`/deployments/${encodeURIComponent(record.id)}/runtime`,{...resourceReadOptions(),timeout:35_000,signal:controller.signal})
  if(!current())return
  const runtime=data.runtime
  if(!runtime||data.snapshot?.state==='stale'){message.warning('容器状态暂未同步，请稍后重试');return}
  deploymentRuntimeStates.value[record.id]=runtime
  delete deploymentRuntimeErrors.value[record.id]
  const container=runtime.services?.flatMap(service=>service.containers||[]).find(item=>item.id===containerID)
  if(!['compose','custom'].includes(runtime.kind)||runtime.runtime_id!==previousRuntimeID||!container){message.warning('容器或所属运行时已变化，请重新选择容器');return}
  if(action==='terminal'&&!composeContainerCanTerminal(container)){message.warning(container.terminal_unavailable_reason||'容器当前未运行，不能打开终端');return}
  composeStream.value={deploymentID:record.id,containerID:container.id,scope}
  if(action==='logs')containerLogs.value={open:true,title:`容器日志：${container.name||container.id}`,path:`/api/v1/docker/endpoints/${encodeURIComponent(runtime.runtime_id)}/containers/${encodeURIComponent(container.id)}/logs/ws`}
  else terminal.value={open:true,title:`容器终端：${container.name||container.id}`,path:`/api/v1/terminals/docker/${encodeURIComponent(runtime.runtime_id)}/containers/${encodeURIComponent(container.id)}/ws`}
 }catch(error){if(current())message.error(apiErrorMessage(error))}
 finally{if(composeContainerController===controller){composeContainerController=undefined;composeContainerOpening.value='';composeActionDeploymentID=''}}
}
function syncComposeContainerContext(){
 if(containerControlDialog.open&&(!containerInstanceVisible(containerControlDialog.deploymentID,containerControlDialog.containerID)||!canComposeContainerControl(containerControlDialog.action)))containerControlDialog.open=false
 if(composeContainerController&&(composeActionScope!==resourceScopeKey()||!composeContainerAccess(composeActionDeploymentID,'logs'))){composeContainerController.abort();composeContainerController=undefined;composeContainerOpening.value=''}
 const stream=composeStream.value
 if(stream){
  const runtime=deploymentRuntimeStates.value[stream.deploymentID]
  const exists=runtime?.services?.some(service=>service.containers?.some(container=>container.id===stream.containerID))
  if(stream.scope!==resourceScopeKey()||!composeContainerAccess(stream.deploymentID,'logs')||!exists){
   containerLogs.value={open:false,title:'',path:''};terminal.value={open:false,title:'',path:''};composeStream.value=null
  }
 }
}
function canComposeContainerControl(action:ContainerControlAction){return canReadDeployments.value&&auth.authorizationState==='ready'&&auth.canAny([`deployment.container.${action}`])}
function openComposeContainerControl(record:DeploymentRecord,containerID:string,action:ContainerControlAction){
 if(deploymentRuntimeAction.value||!containerInstanceVisible(record.id,containerID)||!canComposeContainerControl(action))return
 Object.assign(containerControlDialog,{deploymentID:record.id,containerID,action,open:true})
}
function containerControlCompleted(runtime:DeploymentRuntimeState){
 if(!localDeploymentIDs.value.has(runtime.deployment_id))return
 deploymentRuntimeStates.value[runtime.deployment_id]=runtime;delete deploymentRuntimeErrors.value[runtime.deployment_id]
 delete deploymentRuntimeSnapshots.value[runtime.deployment_id]
 message.success('容器操作完成')
 const record=applicationDrawerCard.value?.deploymentInstances.find(record=>record.id===runtime.deployment_id)
 if(record&&deploymentKind(record)==='docker')void loadDockerRuntime(record.runtime_id,true)
}
function workflowSupportsManualRelease(workflow?:PipelineWorkflow){return Boolean(workflow?.is_active&&workflow.source?.type==='trigger'&&workflow.source.config?.events?.includes('manual'))}
function applicationManualWorkflows(application?:Application){return (application?.workflows||[]).filter(workflowSupportsManualRelease)}
function applicationCanManualRelease(application?:Application){return Boolean(application?.is_active&&applicationManualWorkflows(application).length)}
function manualWorkflowUnavailableReason(application?:Application,workflow?:ApplicationWorkflow){
 if(!auth.canAny(['pipeline_run.execute']))return t('manualRun.permissionDenied')
 if(!application)return t('releasePlanExecution.reason.applicationMissing')
 if(!application.is_active)return t('releasePlanExecution.reason.applicationDisabled')
 if(!workflow)return t('manualRun.workflowMissing')
 if(!workflow.is_active)return t('manualRun.workflowDisabled')
 if(!workflowSupportsManualRelease(workflow))return t('releasePlanExecution.reason.manualSourceMissing')
 return ''
}
function releasePlanManualApplicationCount(plan:ReleasePlan){
 return (plan.groups||[]).flatMap(group=>group.applications||[]).filter(item=>applicationCanManualRelease(applications.value.find(application=>application.id===item.application_id))).length
}
function formatApplicationTime(value?:string){return value?new Date(value).toLocaleString(locale.value==='en-US'?'en-US':'zh-CN',{hour12:false}):t('applicationCard.noTime')}
function openApplicationLink(card:(typeof applicationCards.value)[number]){
 const target=card.repository
 if(!target||!auth.canAny(['repository.read']))return
 void router.push('/repositories')
}
function openApplicationWorkflow(applicationID:string,workflowID:string){void router.push(`/pipeline-plans/editor?application=${applicationID}&workflow=${workflowID}`)}
function editApplicationWorkflow(applicationID:string,workflowID:string){
 const app=editingApplication.value
 const linked=app?.workflows?.find(flow=>flow.id===workflowID)?.workflow_template_id
 formOpen.value=false
 if(linked&&app&&ownsApplication(app)&&workflowTemplates.value.some(item=>item.id===linked)){
  void router.push({path:'/pipeline-plans/editor',query:{template:linked}})
  return
 }
 openApplicationWorkflow(applicationID,workflowID)
}
function resourceViewHref(path:string,queryKey:string,id:string){return router.resolve({path,query:{[queryKey]:id}}).href}

let requestedRunRequestID='',revealedRunID=''
async function revealRequestedRun(refreshDetail=false){
 const runID=requestedRunID.value
 if(props.section!=='release-plans'||releaseView.value!=='runs')return
 if(!runID){selectedRunID.value='';expandedRunIDs.value=[];runDrawerEntryID.value='';detachedRun.value=null;executionDrawer.value=null;revealedRunID='';return}
 if(revealedRunID===runID&&!refreshDetail)return
 const existing=runs.value.find(item=>item.id===runID)||executionDrawer.value?.runs.find(item=>item.id===runID)
 if(existing){revealPipelineRun(runID);return}
 if(!auth.canAny(['pipeline_run.read']))return
 const scope=resourceScopeKey(),request=JSON.stringify([scope,runID])
 if(requestedRunRequestID===request)return
 requestedRunRequestID=request
 const current=()=>!planExecutionDisposed&&scope===resourceScopeKey()&&requestedRunRequestID===request&&requestedRunID.value===runID&&releaseView.value==='runs'&&auth.canAny(['pipeline_run.read'])
 try{
  const run=(await client.get<{pipeline_run:Run}>(`/pipeline-runs/${encodeURIComponent(runID)}`,resourceReadOptions())).data.pipeline_run
  if(!current()||run?.id!==runID||!currentProjectRun(run))return
  detachedRun.value=run
  runDrawerEntryID.value=run.id
  selectedRunID.value=run.id
  expandedRunIDs.value=[run.id]
  revealedRunID=run.id
 }catch(error){if(current())message.error(`无法定位流水线运行：${apiErrorMessage(error)}`)}
 finally{if(requestedRunRequestID===request)requestedRunRequestID=''}
}
function revealPipelineRun(runID:string){
 selectedRunID.value=runID
 revealedRunID=runID
 const entry=runListEntries.value.find(item=>isRunExecutionGroup(item)?item.runs.some(run=>run.id===runID):item.id===runID)
 if(entry){
  runDrawerEntryID.value=entry.id
  if(isRunExecutionGroup(entry)){
   if(!expandedExecutionIDs.value.includes(entry.id))expandedExecutionIDs.value.push(entry.id)
   void loadExecutionGroup(entry)
  }
 }
 if(!expandedRunIDs.value.includes(runID))expandedRunIDs.value.push(runID)
}
function currentProjectRun(run:Run){
 const project=planExecutionSelectedProject.value
 return (!run.project_id||run.project_id===project)&&(!run.application||ownsProjectApplication(run.application,project))
}
async function loadExecutionGroup(group:RunExecutionGroup){
 executionController?.abort()
 const controller=new AbortController(),request=++executionRevision,scope=resourceScopeKey()
 const current=()=>!planExecutionDisposed&&request===executionRevision&&scope===resourceScopeKey()&&!controller.signal.aborted&&auth.canAny(['pipeline_run.read'])
 executionController=controller
 executionDrawer.value=group
 executionDrawerLoading.value=true;executionDrawerError.value=''
 try{
  const records:Run[]=[]
  for(let page=1;;page++){
   const {data}=await client.get<{pipeline_runs:Run[];total:number}>('/pipeline-runs',{params:{release_plan_execution_id:group.release_plan_execution_id,order:'desc',page,page_size:200},signal:controller.signal,...resourceReadOptions()})
   if(!current()||!data.pipeline_runs.every(currentProjectRun))return
   records.push(...data.pipeline_runs)
   if(records.length>=data.total||!data.pipeline_runs.length)break
  }
  if(current()&&runDrawerEntryID.value===group.id)executionDrawer.value={...group,runs:records}
 }catch(error){if(current())executionDrawerError.value=apiErrorMessage(error)}
 finally{if(request===executionRevision)executionDrawerLoading.value=false}
}
async function loadRunPage(scope?:PlanExecutionScope,refreshDetail=false){
 if(props.section!=='release-plans'||releaseView.value!=='runs'||!auth.canAny(['pipeline_run.read'])||(scope&&!currentPlanExecutionScope(scope)))return
 runListController?.abort()
 const controller=new AbortController(),request=++runQueryRevision,key=runQueryKey.value
 if(scope)planExecutionRequests.add(controller)
 runListController=controller;runListLoading.value=true
 const requestedScope=resourceScopeKey()
 const current=()=>request===runQueryRevision&&key===runQueryKey.value&&!controller.signal.aborted&&requestedScope===resourceScopeKey()&&auth.canAny(['pipeline_run.read'])&&(!scope||currentPlanExecutionScope(scope))
 if(lastRunQuery!==key){runs.value=[];runTotal.value=0;runListError.value='';lastRunQuery=key}
 try{
  const result=await readResourceAfterAuthorization(()=>client.get<{pipeline_runs:Run[];total:number}>('/pipeline-runs',{params:pipelineRunRequestParams(runFilters.value),signal:controller.signal,...(scope?{headers:{'X-EDO-Project-ID':scope.projectID}}:resourceReadOptions())}),controller.signal,current)
  if(!result||!current())return
  const {data}=result
  runListError.value=''
  const previousDetail=runDrawerEntry.value
  runs.value=data.pipeline_runs.filter(currentProjectRun)
  // 新运行挤出当前页时，已打开的单条运行仍是可见详情。
  if(previousDetail&&!isRunExecutionGroup(previousDetail)&&previousDetail.id===requestedRunID.value&&!runs.value.some(item=>item.id===previousDetail.id))detachedRun.value=previousDetail
  runTotal.value=runs.value.length===data.pipeline_runs.length?data.total:runs.value.length
  const finalPage=Math.max(1,Math.ceil(data.total/runFilters.value.pageSize))
  if(runFilters.value.page>finalPage){void router.replace({query:pipelineRunRouteQuery(route.query,{...runFilters.value,page:finalPage})});return}
  if(executionDrawer.value&&runDrawerEntryID.value===executionDrawer.value.id)void loadExecutionGroup(executionDrawer.value)
  if(requestedRunID.value)void revealRequestedRun(refreshDetail&&detachedRun.value?.id===requestedRunID.value)
 }catch(error){
  if(!current())return
  runListError.value=apiErrorMessage(error)
 }finally{if(scope)planExecutionRequests.delete(controller);if(request===runQueryRevision)runListLoading.value=false}
}
function changeRunFilters(patch:Partial<PipelineRunFilters>){
 const filters={...runFilters.value,...patch,page:1}
 void router.push({query:pipelineRunRouteQuery(route.query,filters)})
}
function changeRunDates(_value:unknown,dates:string[]){changeRunFilters(pipelineRunDateBounds(dates))}
function resetRunFilters(){changeRunFilters({status:'',from:'',to:'',order:'desc'})}
function isRunExecutionGroup(entry:RunListEntry):entry is RunExecutionGroup{return entry.executionGroup===true}
function runEntryRecords(entry:RunListEntry){return isRunExecutionGroup(entry)?entry.runs:[entry]}
function runEntryPlanName(entry:RunListEntry){return runReleasePlanName(runEntryRecords(entry)[0]!)}
function executionApplicationCount(group:RunExecutionGroup){return new Set(group.runs.map(run=>run.application_id)).size}
function executionRunCounts(group:RunExecutionGroup){
 const counts=new Map<string,number>()
 for(const run of group.runs){const label=runStatusLabel(run.status,run.stage);counts.set(label,(counts.get(label)||0)+1)}
 return Array.from(counts,([label,count])=>`${label} ${count}`).join('、')
}
function runListRowClass(entry:RunListEntry){
 return [expandedRunListKeys.value.includes(entry.id)?'run-row-expanded':'',runEntryRecords(entry).some(run=>run.id===selectedRunID.value)?'run-row-current':'',isRunExecutionGroup(entry)?'run-execution-row':''].join(' ')
}
function expandRunListEntry(expanded:boolean,entry:RunListEntry){
 if(expanded)runDrawerEntryID.value=entry.id
 if(!isRunExecutionGroup(entry)){expandPipelineRun(expanded,entry);return}
 if(expanded){
  if(!expandedExecutionIDs.value.includes(entry.id))expandedExecutionIDs.value.push(entry.id)
  void loadExecutionGroup(entry)
  const first=entry.runs[0]
  if(first){selectedRunID.value=first.id;revealedRunID=first.id;void router.push({query:{...route.query,view:'runs',run:first.id}})}
 }else{
  expandedExecutionIDs.value=expandedExecutionIDs.value.filter(id=>id!==entry.id)
  const childIDs=new Set(entry.runs.map(run=>run.id))
  expandedRunIDs.value=expandedRunIDs.value.filter(id=>!childIDs.has(id))
  if(childIDs.has(selectedRunID.value)){
   selectedRunID.value=expandedRunIDs.value.at(-1)||''
   revealedRunID=selectedRunID.value
   void router.replace({path:'/release-plans',query:{...route.query,view:'runs',run:selectedRunID.value||undefined}})
  }
 }
}
function expandPipelineRun(expanded:boolean,run:Run){
 if(expanded){
  runDrawerEntryID.value=runListEntries.value.find(entry=>runEntryRecords(entry).some(item=>item.id===run.id))?.id||run.id
  if(!expandedRunIDs.value.includes(run.id))expandedRunIDs.value.push(run.id)
  selectedRunID.value=run.id
 }else{
  expandedRunIDs.value=expandedRunIDs.value.filter(id=>id!==run.id)
  if(selectedRunID.value===run.id)selectedRunID.value=expandedRunIDs.value.at(-1)||''
 }
 revealedRunID=selectedRunID.value
 void router.replace({path:'/release-plans',query:{...route.query,view:'runs',run:selectedRunID.value||undefined}})
}
async function collapseRunDetail(run:Run){
 expandPipelineRun(false,run)
 await nextTick()
 const row=Array.from(runWorkspace.value?.querySelectorAll<HTMLElement>('.ant-table-row,.run-group-row')||[]).find(item=>item.dataset.rowKey===run.id)
 row?.querySelector<HTMLButtonElement>('.run-row-toggle')?.focus({preventScroll:true})
 row?.scrollIntoView({block:'nearest',behavior:'instant'})
}
function collapseAllRuns(){
 runDrawerEntryID.value=''
 expandedExecutionIDs.value=[]
 expandedRunIDs.value=[]
 selectedRunID.value=''
 revealedRunID=''
 executionController?.abort();executionRevision++;executionDrawer.value=null;detachedRun.value=null
 if(requestedRunID.value)void router.replace({path:'/release-plans',query:{...route.query,view:'runs',run:undefined}})
}
async function changeRunPage(current:number,pageSize:number){
 const scope=resourceScopeKey()
 const previous=runFilters.value
 const sizeChanged=pageSize!==previous.pageSize
 if(route.query.page_size!==String(previous.pageSize)){
  // 先补全旧页的条数，回退时按当时的范围读取。
  const failure=await router.replace({query:{...route.query,page_size:String(previous.pageSize)}})
  if(failure||planExecutionDisposed||scope!==resourceScopeKey()||releaseView.value!=='runs')return
 }
 const filters={...previous,pageSize,page:sizeChanged?1:current}
 const failure=await router.push({query:pipelineRunRouteQuery(route.query,filters)})
 if(!failure&&sizeChanged&&!planExecutionDisposed&&scope===resourceScopeKey()){
  savePageSize(auth.user?.id,planExecutionSelectedProject.value,'pipeline-runs',pageSize)
 }
}

async function readResourceAfterAuthorization<T>(read:()=>Promise<T>,signal:AbortSignal,current:()=>boolean):Promise<T|undefined>{
 for(let attempt=0;attempt<2;attempt++){
  try{return await read()}
  catch(error){
   if(!(error instanceof Error)||!('code' in error)||!['EDO_AUTHORIZATION_PENDING','EDO_AUTHORIZATION_CHANGED'].includes(String(error.code)))throw error
   // 授权校准只重读普通列表，不复用旧响应，也不重放任何写操作。
   if(attempt>0||signal.aborted||!await auth.waitForAuthorization(signal)||!current())return
  }
 }
}
function projectApplications(rows:Application[]){
 const project=planExecutionSelectedProject.value
 return rows.filter(app=>ownsApplication(app)||props.section==='applications'&&assignedToProject(app,project)).map(app=>{
  if(!ownsApplication(app))return {...app,repository:undefined,repository_id:'',workflows:[]}
  const workflows=app.workflows?.filter(flow=>(!flow.project_id||flow.project_id===project)&&(!flow.application_id||flow.application_id===app.id))
  return {...app,workflows}
 })
}
function readResourceList<T extends {id:string;application_id?:string}>(key:string,field:string,target:Ref<T[]>,permission:string|string[],path='/'+key,select?:(rows:T[])=>T[],ids?:readonly string[]):Promise<void>{
 const permissions=Array.isArray(permission)?permission:[permission]
 if(!auth.canAny(permissions)){target.value=[];delete resourceReady.value[key];return Promise.resolve()}
 if(ids&&!ids.length)return Promise.resolve()
 const scope=JSON.stringify([resourceScopeKey(),props.section,releaseView.value]),existing=resourceRequests.get(key)
 if(existing?.scope===scope){
  // 在途快照之后只补读积累的对象。用户手动刷新或目录增删需要重新核对成员。
  if(!ids)existing.again=null
  else if(existing.again!==null){
   existing.again??=new Set()
   for(const id of ids)existing.again.add(id)
  }
  return existing.promise
 }
 existing?.controller.abort()
 const controller=new AbortController()
 const current=()=>!planExecutionDisposed&&!controller.signal.aborted&&resourceRequests.get(key)?.controller===controller&&scope===JSON.stringify([resourceScopeKey(),props.section,releaseView.value])&&auth.canAny(permissions)
 resourcePending.value[key]=true
 const promise=(async()=>{
  try{
   const rows:T[]=[],domains:Record<string,DomainSummary>={}
   for(const batch of ids?idBatches(ids):[undefined]){
    const result=await readResourceAfterAuthorization(()=>client.get<Record<string,T[]>>(path,{...resourceReadOptions(),signal:controller.signal,params:batch?{ids:batch.join(',')}:undefined}),controller.signal,current)
    if(!result||!current())return
    rows.push(...(result.data[field]||[]))
    if(key==='applications')Object.assign(domains,result.data.application_domains)
   }
   if(current()){
    const selected=select?select(rows):rows.filter(row=>!row||typeof row!=='object'||!('project_id' in row)||!row.project_id||row.project_id===planExecutionSelectedProject.value)
    const subset=ids&&new Set(ids)
    if(!subset)target.value=selected
    else if(field==='hosts'||field==='clusters')target.value=selected.filter(row=>subset.has(row.id))
    else if(field==='pipeline_runs'||field==='deployments'){
     // 一个应用可有多条流水线、多个部署目标。整组替换，已失效的旧实例随之移除。
     target.value=[...target.value.filter(row=>!subset.has(row.application_id||'')),...selected.filter(row=>subset.has(row.application_id||''))]
    }else{
     const updated=new Map(selected.map(row=>[row.id,row]))
     target.value=target.value.flatMap(row=>!subset.has(row.id)?[row]:updated.has(row.id)?[updated.get(row.id)!]:[])
    }
    if(key==='applications'&&props.section==='applications'){
     if(subset)for(const [id,summary] of Object.entries(applicationDomains.value))if(!subset.has(id))domains[id]=summary
     applicationDomains.value=Object.fromEntries(applications.value.filter(app=>ownsApplication(app)&&domains[app.id]).map(app=>[app.id,domains[app.id]]))
    }
    resourceReady.value[key]=true;delete resourceErrors.value[key];if(key===props.section)resourceLoadedScope=resourceScopeKey()
   }
  }catch(error){if(current()){resourceErrors.value[key]=apiErrorMessage(error);if(key===props.section)resourceLoadedScope=''}}
  finally{
   const request=resourceRequests.get(key)
   if(request?.controller===controller){
    const again=current()?request.again:undefined
    resourceRequests.delete(key)
    delete resourcePending.value[key]
    if(again!==undefined)void resourceReaders[key]?.(again?[...again]:undefined)
   }
  }
 })()
 resourceRequests.set(key,{scope,controller,promise})
 return promise
}
const resourceReaders:Record<string,(ids?:readonly string[])=>Promise<void>>={
 applications:ids=>readResourceList('applications','applications',applications,'application.read','/applications',projectApplications,ids),
 repositories:()=>readResourceList('repositories','repositories',repositories,'repository.read'),
 'git-credentials':()=>readResourceList('git-credentials','credentials',credentials,'credential.read'),
 'build-plans':()=>readResourceList('build-plans','build_plans',buildPlans,'build_plan.read'),
 'image-registries':()=>readResourceList('image-registries','image_registries',registries,'image_registry.read'),
 // 发布计划按实际执行定位，不能用同一流水线后来的一次独立运行覆盖计划记录。
 'pipeline-runs':ids=>readResourceList('pipeline-runs','pipeline_runs',runs,'pipeline_run.read',props.section==='applications'?'/pipeline-runs/latest-by-workflow':'/pipeline-runs?limit=200',undefined,ids),
 'release-plans':ids=>readResourceList('release-plans','release_plans',releasePlans,'release_plan.read',undefined,undefined,ids),
 deployments:ids=>readResourceList('deployments','deployments',deployments,'deployment.read',props.section==='applications'?'/deployments/locations':'/deployments?limit=200',undefined,ids),
 hosts:()=>props.section==='applications'&&canReadDeployments.value?readResourceList('hosts','hosts',locationHosts,'deployment.read',undefined,undefined,locationIDs('hosts')):Promise.resolve(),
 'kubernetes/clusters':()=>props.section==='applications'&&canReadDeployments.value?readResourceList('kubernetes/clusters','clusters',locationClusters,locationCatalogPermissions,undefined,undefined,locationIDs('kubernetes/clusters')):Promise.resolve(),
 'deployment-plans':ids=>readResourceList('deployment-plans','deployment_plans',deploymentPlans,'deployment_plan.read',undefined,undefined,ids),
 'workflow-templates':()=>readResourceList('workflow-templates','workflow_templates',workflowTemplates,'workflow.read'),
}
const resourceStatusErrors=computed(()=>props.section==='release-plans'&&releaseView.value==='runs'&&runListError.value?{...resourceErrors.value,'run-list':runListError.value}:resourceErrors.value)
const resourceStatusPending=computed(()=>props.section==='release-plans'&&releaseView.value==='runs'?{...resourcePending.value,'run-list':runListLoading.value}:resourcePending.value)
function retryResourceReads(keys:string[]){
 for(const key of keys){
  if(!resourceStatusErrors.value[key]||resourceStatusPending.value[key])continue
  if(key==='run-list')void loadRunPage()
  else void resourceReaders[key]?.()
 }
}
// 共享工作区只加载当前页面使用的数据。运行详情与实例名称由实际展开的行决定。
const sectionResources:Record<Section,string[]>={
 applications:['applications','repositories','workflow-templates','pipeline-runs','deployments','deployment-plans'],
 repositories:['repositories','git-credentials'],
 'build-plans':['build-plans','applications','image-registries'],
 'image-registries':['image-registries'],
 'release-plans':['release-plans','applications','pipeline-runs'],
}
async function refresh(){
 const section=props.section,view=releaseView.value,scope=resourceScopeKey(),revision=++resourceRefreshRevision
 const readPermission=resourceFormReadPermission.value,primaryReadRequested=auth.canAny([readPermission])
 resourceLoadingScope=primaryReadRequested?scope:'';loading.value=true
 if(!primaryReadRequested)resourceLoadedScope=''
 // 每类数据独立回填；页面主体不等待候选项、运行资源或其他区域。
 const requests=new Map<string,Promise<void>>()
 for(const key of sectionResources[section]){
  if(key==='pipeline-runs'&&section==='release-plans'&&view==='runs')continue
  requests.set(key,resourceReaders[key]!())
 }
 try{
  if(section==='release-plans'&&view==='runs')await loadRunPage()
  else await requests.get(section)
  if(section!==props.section||view!==releaseView.value||scope!==resourceScopeKey()||revision!==resourceRefreshRevision)return
  resourceLoadedScope=primaryReadRequested&&auth.canAny([readPermission])&&resourceReady.value[section]&&!resourceErrors.value[section]?scope:''
  if(requestedRunID.value)void revealRequestedRun()
  void refreshVisibleRunDeployments();void refreshRunApprovals()
 }finally{if(revision===resourceRefreshRevision){loading.value=false;resourceLoadingScope='';if(!primaryReadRequested)refreshAuthorizedResourceScope()}}
}
function refreshAuthorizedResourceScope(){
 if(props.createOnly)return
 if(!['applications','repositories','build-plans','image-registries'].includes(props.section)||!auth.authorizationReady||!resourceFormIdentityReady())return
 const scope=resourceScopeKey()
 if(resourceLoadedScope!==scope&&resourceLoadingScope!==scope)void refresh()
}
// 事件可能在翻页前排队。发请求前再次与当前页求交，空交集不发请求。
function affectedRows(changes:DeliveryChanges|undefined,resources:string[],visible:readonly string[]=[],pageChanged=false){
 if(!changes||resources.some(resource=>changes.get(resource)===null))return undefined
 return visible.filter(id=>pageChanged||resources.some(resource=>changes.get(resource)?.has(id)))
}
async function refreshApplicationState(changes?:DeliveryChanges,pageChanged=false){
 if(!auth.canAny(['application.read']))return
 const visible=applicationEventScope()
 const affected=(names:string[],ids?:readonly string[])=>affectedRows(changes,names,ids,pageChanged)
 if(!changes||pageChanged||changes.has('pipeline_runs')||changes.has('pipeline_run_list'))void resourceReaders['pipeline-runs'](affected(['pipeline_runs','pipeline_run_list'],visible.application_sync))
 if(!changes||pageChanged||changes.has('deployment_plans'))void resourceReaders['deployment-plans'](affected(['deployment_plans'],visible.deployment_plans))
 if(!changes||pageChanged||changes.has('deployments'))void resourceReaders.deployments(affected(['deployments'],visible.application_sync)).then(clearStaleDeploymentState)
 if(!changes||pageChanged||changes.has('applications')||changes.has('application_sync')||changes.has('workflows')||changes.has('workflow_templates')){
  const ids=affectedRows(changes,['applications','application_sync'],visible.applications,pageChanged||changes?.has('workflows')||changes?.has('workflow_templates'))
  await resourceReaders.applications(ids)
 }
}
function canRefreshVisibleRuntime(){
 return !deliverySuspended&&!document.hidden&&applicationAutomaticRefreshAllowed()&&applicationDrawerOpen.value&&applicationDrawerTab.value==='deployments'
}
function refreshVisibleDeploymentRuntime(changes?:DeliveryChanges){
 if(changes&&!changes.has('docker_containers')&&!changes.has('deployment_runtime'))return
 if(!applicationDrawerOpen.value||applicationDrawerTab.value!=='deployments')return
 const visibleRecords=visibleDeploymentInstances.value
 if(!changes||changes.has('docker_containers')){
  const ids=changes?.get('docker_containers')
  const runtimeIDs=new Set(visibleRecords.filter(usesProjectDocker).map(record=>record.runtime_id).filter(Boolean))
  for(const runtimeID of runtimeIDs){
   if(ids&&!ids.has(runtimeID))continue
   if(dockerRuntimeRequests.has(runtimeID))dirtyDockerRuntimes.add(runtimeID)
   else void loadDockerRuntime(runtimeID,true,true)
  }
 }
 const ids=changes?.get('deployment_runtime')
 if(!changes||changes.has('deployment_runtime'))for(const record of visibleRecords)if(!ids||ids.has(record.id)){
  if(deploymentRuntimeLoading.value[record.id])dirtyDeployments.add(record.id)
  else void loadDeploymentRuntime(record,true)
 }
}
for(const key of ['hosts','kubernetes/clusters'] as const){
 watch(()=>locationIDs(key).join(','),(ids)=>{
  // 翻页时撤销旧范围，不能把旧主机或集群的名称、失败记录带到新页。
  resourceRequests.get(key)?.controller.abort()
  resourceRequests.delete(key)
  delete resourcePending.value[key];delete resourceErrors.value[key]
  const target=key==='hosts'?locationHosts:locationClusters
  const wanted=new Set(locationIDs(key))
  target.value=target.value.filter(row=>wanted.has(row.id))
  if(ids&&target.value.length<wanted.size&&!deliverySuspended&&!document.hidden)void resourceReaders[key]!()
 })
}
watch(()=>visibleDeploymentInstances.value.map(record=>record.id).join(','),(visible,previous)=>{
 if(!visible||deliverySuspended||document.hidden)return
 const previousIDs=new Set(previous?.split(','))
 for(const record of visibleDeploymentInstances.value){
  if(previousIDs.has(record.id))continue
  void loadDeploymentRuntime(record,true)
  if(usesProjectDocker(record))void loadDockerRuntime(record.runtime_id,true)
 }
},{immediate:true})
async function refreshReleasePlanState(scope?:PlanExecutionScope,_options?:{headers:{'X-EDO-Project-ID':string};signal:AbortSignal}){
 if(!auth.canAny([`${sectionPermission.value}.read`])||(scope&&!currentPlanExecutionScope(scope)))return
 void resourceReaders.applications()
 if(releaseView.value==='runs'){void resourceReaders['release-plans']();await loadRunPage(scope)}
 else{void resourceReaders['pipeline-runs']();await resourceReaders['release-plans']()}
}
async function refreshRunState(changes?:DeliveryChanges){
 if(!auth.canAny(['pipeline_run.read']))return
 if(!changes||changes.has('deployments')){
  void refreshVisibleRunDeployments()
  if(rollbackDialog.open||releasePlanResources.open)void refreshRollbackRecords()
 }
 if(!changes||changes.has('pipeline_runs')||changes.has('pipeline_run_list')){
  const ids=changes?.get('pipeline_runs')
  for(const run of visibleApprovalRuns())if(!ids||ids.has(run.id))void loadRunApproval(run.id)
  if(!runListLoading.value)await loadRunPage(undefined,!ids||ids.has(requestedRunID.value))
 }
}

function formatVariableText(values?:Record<string,string>){return Object.entries(values||{}).map(([name,value])=>`${name}=${value}`).join('\n')}
function parseVariableText(source:string,label:string){
 const values:Record<string,string>={}
 const reservedEnvironmentNames=new Set(['EDO_CI','EDO_HOME','EDO_TMPDIR','EDO_IMAGE_TAG','EDO_GOOS','EDO_GOARCH','CI','HOME','TMPDIR','IMAGE_TAG','EDO_PIPELINE_RUN_ID','EDO_APPLICATION_ID','EDO_GIT_REF','EDO_COMMIT_SHA','EDO_TARGET_PLATFORM','EDO_TARGET_ARCH','GOOS','GOARCH'])
 const lines=source.split(/\r?\n/)
 for(let index=0;index<lines.length;index+=1){
  const line=lines[index].trim()
  if(!line||line.startsWith('#'))continue
  const separator=line.indexOf('=')
  const name=separator<0?'':line.slice(0,separator).trim()
  const value=separator<0?'':line.slice(separator+1)
  if(!/^[A-Za-z_][A-Za-z0-9_]{0,127}$/.test(name))return {values,error:`${label}第 ${index+1} 行格式无效，请使用 KEY=value`}
  if(Object.hasOwn(values,name))return {values,error:`${label}第 ${index+1} 行的 ${name} 重复`}
  if(label==='环境变量'&&reservedEnvironmentNames.has(name))return {values,error:`${label}第 ${index+1} 行使用了系统保留变量 ${name}`}
  values[name]=value
 }
 if(Object.keys(values).length>100)return {values,error:`${label}最多配置 100 项`}
 return {values,error:''}
}
function resetForms(){
 initialRepositoryForm=undefined
 originalRegistry.value=undefined
 workflowDraftOpen.value=false
 workflowDraft.value=undefined
	 credentialCreation.open=false
	 creatingApplicationRepository.value=false
	 editingID.value='';selectedWorkflowTemplateID.value='';workflowPickerOpen.value=false;workflowRemovalID.value='';registryTested.value=false;buildSaveArtifact.value=false;buildArgsText.value='';buildEnvironmentText.value=''
 Object.assign(appForm,{name:'',description:'',repository_id:'',workflow_template_id:'',poll_interval_seconds:DEFAULT_APPLICATION_POLL_INTERVAL})
	 Object.assign(repoForm,{name:'',provider:'github',clone_url:'',default_branch:'main',auth_type:'none',username:'',credential_id:'',api_credential_id:'',allow_insecure_http:false})
	 Object.assign(buildForm,{name:'',kind:'dockerfile',description:'',script:'',dockerfile_path:'Dockerfile',context_path:'.',working_directory:'.',artifact_path:'',runtime_image:DEFAULT_RUNTIME_IMAGE,image_registry_id:'',target_stage:'',platform:'linux/amd64',pull:false,cache_enabled:true,timeout_seconds:1800})
 Object.assign(registryForm,{name:'',provider:'generic',endpoint:'https://',namespace:'',username:'',credential:'',allow_insecure_http:false})
}
function create(){
 if(saving.value||testing.value||(props.section!=='release-plans'&&!canOpenResourceForm(false)))return
 resetResourceForm()
 if(props.section==='release-plans'){
  releasePlanEditorPlan.value={
   id:'',name:'',version:'',description:'',status:'draft',is_active:true,created_at:'',
	   groups:[{id:'',name:'应用列表',mode:'parallel',failure_policy:'stop',sort_order:0,dependencies:[],applications:[]}],
  }
  releasePlanEditorOpen.value=true
  return
 }
 if(props.section==='applications'&&!applications.value.length){
  const activeRepositories=repositories.value.filter(item=>item.is_active)
  if(activeRepositories.length===1){
   appForm.repository_id=activeRepositories[0].id
   if(validApplicationName(activeRepositories[0].name))appForm.name=activeRepositories[0].name
  }
 }
 formOpen.value=true
}
function createApplicationRepository(){
 if(saving.value||!auth.canAny(['repository.create']))return
 // 只切换仓库子表单，应用草稿和编辑中的应用 ID 保持不变。
 Object.assign(repoForm,{name:'',provider:'github',clone_url:'',default_branch:'main',auth_type:'none',username:'',credential_id:'',api_credential_id:'',allow_insecure_http:false})
 creatingApplicationRepository.value=true
 if(!resourcePending.value['git-credentials'])void resourceReaders['git-credentials']()
}
function closeForm(){
 if(saving.value||testing.value||workflowDraftOpen.value)return
 if(credentialCreation.open){credentialCreation.open=false;return}
 if(creatingApplicationRepository.value)creatingApplicationRepository.value=false
 else formOpen.value=false
}
function createRepositoryCredential(target:'git'|'api'){
 if(saving.value||testing.value||formSection.value!=='repositories'||!auth.canAny(['credential.create']))return
 if(target==='git'&&repoForm.auth_type==='none')return
 if(target==='api'&&repoForm.provider==='generic')return
 Object.assign(credentialCreation,{open:true,target,provider:repoForm.provider,authType:target==='api'?'token':repoForm.auth_type})
}
function repositoryCredentialSaved(credential:Credential){
 if(!credentialInProject(credential))return
 credentials.value=[credential,...credentials.value.filter(item=>item.id!==credential.id)]
 // 保存过程中若仓库上下文已关闭或改变，只更新列表，不改写其他仓库草稿。
 if(!credentialCreation.open||formSection.value!=='repositories'||credential.provider!==repoForm.provider)return
 if(credentialCreation.target==='api'){
  if(credential.auth_type==='token')repoForm.api_credential_id=credential.id
 }else if(credential.auth_type===repoForm.auth_type){
  repoForm.credential_id=credential.id
 }
}
function edit(row:ResourceRecord){
 if(saving.value||testing.value||!canOpenResourceForm(true))return
 if(props.section==='applications'&&!ownsApplication(row as Application))return
 if(props.section==='image-registries'&&(!row.id||!row.updated_at||row.project_id!==auth.user?.project_id))return
 resetResourceForm()
 editingID.value=String(row.id)
 selectedWorkflowTemplateID.value=''
 workflowRemovalID.value=''
 if(props.section==='applications'){
  const item=row as Application
  Object.assign(appForm,{name:item.name,description:item.description||'',repository_id:item.repository_id,workflow_template_id:'',poll_interval_seconds:item.poll_interval_seconds||DEFAULT_APPLICATION_POLL_INTERVAL})
 }
 if(props.section==='repositories'){
  const item=row as Repository
	  Object.assign(repoForm,{name:item.name,provider:item.provider,clone_url:item.clone_url,default_branch:item.default_branch,auth_type:item.auth_type,username:item.username||'',credential_id:item.credential_id||'',api_credential_id:item.api_credential_id||'',allow_insecure_http:item.allow_insecure_http})
  initialRepositoryForm={...repoForm}
 }
 if(props.section==='image-registries'){
  const item=row as Registry
  originalRegistry.value={...item}
  Object.assign(registryForm,{name:item.name,provider:item.provider,endpoint:item.provider==='docker_hub'?'':item.endpoint,
   namespace:item.namespace,username:item.username||'',credential:'',allow_insecure_http:item.allow_insecure_http})
 }
 if(props.section==='build-plans'){
  const item=row as BuildPlan
	  Object.assign(buildForm,{name:item.name,kind:item.kind,description:item.description||'',script:item.script||'',dockerfile_path:item.dockerfile_path||'Dockerfile',context_path:item.context_path||'.',working_directory:item.working_directory||'.',artifact_path:item.artifact_path||'',runtime_image:item.runtime_image||DEFAULT_RUNTIME_IMAGE,image_registry_id:item.image_registry_id||'',target_stage:item.target_stage||'',platform:item.platform||'linux/amd64',pull:item.pull===true,cache_enabled:item.cache_enabled!==false,timeout_seconds:item.timeout_seconds||1800})
	  buildSaveArtifact.value=item.kind==='script'&&Boolean(item.artifact_path)
  buildArgsText.value=formatVariableText(item.build_args)
  buildEnvironmentText.value=formatVariableText(item.environment_variables)
 }
 formOpen.value=true
}
async function createSavedApplicationWorkflowDraft(app:Application|undefined,draft:ApplicationWorkflowDraft,request:ReturnType<typeof startResourceFormRequest>){
 if(!app?.id||(editingID.value&&app.id!==editingID.value)||!ownsApplication(app)||!app.is_active||!canDraftWorkflow.value){
  message.error(t('applicationForm.draftFailed',{reason:t('applicationForm.draftUnavailable')}))
  return
 }
 try{
  const {data}=await client.post<WorkflowResponse>('/applications/'+encodeURIComponent(app.id)+'/workflows',
   {preset_key:draft.presetKey,name:draft.name,draft:true},request.options)
  if(!request.current())return
  const flow=data.workflow
  if(flow?.id&&flow.application_id===app.id&&(!flow.project_id||flow.project_id===app.project_id)){
   return {applicationID:app.id,workflowID:flow.id}
  }
  message.info(t('applicationForm.draftUnconfirmed'))
 }catch(error){
  if(!request.current())return
  if(isMutationAcknowledged(error))message.info(t('applicationForm.draftUnconfirmed'))
  else message.error(t('applicationForm.draftFailed',{reason:apiErrorMessage(error)}))
 }
}
async function save(){
 if(saving.value||testing.value||credentialCreation.open||workflowDraftOpen.value||!formOpen.value||!canUseResourceForm())return
 if(missingRegistryCredential.value)return
 if(formSection.value==='repositories'&&repositoryAuthError.value)return
 const draft=formSection.value==='applications'?workflowDraft.value:undefined
 if(draft&&!canDraftWorkflow.value){message.error(t('applicationForm.draftUnavailable'));return}
 const request=startResourceFormRequest()
 saving.value=true
 try{
  const section=formSection.value
  const resourceID=formEditingID.value
  let endpoint='',payload:unknown={},method:'post'|'put'='post'
  let pendingWorkflowTemplateID=''
  let pendingWorkflow:WorkflowTemplate|undefined
  if(section==='applications'){
   if(!validApplicationName(appForm.name)){message.error('应用名必须以小写英文字母开头，只能使用小写英文字母和单个下划线');return}
   if(!appForm.repository_id){message.error('请选择代码仓库');return}
   endpoint=editingID.value?`/applications/${editingID.value}`:'/applications'
   const selection=draft?'':applicationWorkflowChoice.value||''
   pendingWorkflow=availableWorkflowTemplates.value.find(item=>item.id===selection)
   if(selection&&!pendingWorkflow){message.error('流水线已变化，请重新选择');return}
   const fields={name:appForm.name,description:appForm.description,repository_id:appForm.repository_id,poll_interval_seconds:appForm.poll_interval_seconds}
   payload=editingID.value?fields:{...fields,...(pendingWorkflow?.sourceWorkflow?{source_workflow:pendingWorkflow.sourceWorkflow}:{workflow_template_id:selection||''}),empty_workflow:!selection}
   pendingWorkflowTemplateID=editingID.value?selection:''
   method=editingID.value?'put':'post'
  }
  if(section==='repositories'){
   endpoint=resourceID?`/repositories/${resourceID}`:'/repositories'
   payload=repositoryRequestPayload()
   method=resourceID?'put':'post'
  }
  if(props.section==='build-plans'){
   if(buildPlanNameError.value){message.error(buildPlanNameError.value);return}
   if(buildForm.kind==='dockerfile'&&(!buildForm.dockerfile_path.trim()||!buildForm.context_path.trim())){message.error('请填写 Dockerfile 路径和构建上下文');return}
	   if(buildForm.kind==='script'&&!buildForm.script.trim()){message.error('请填写构建脚本');return}
	   if(buildForm.kind==='script'&&buildSaveArtifact.value&&!buildForm.artifact_path.trim()){message.error('开启保存产物后，请填写产物路径');return}
   const runtimeImageError=buildForm.kind==='script'?buildRuntimeImageError(buildForm.runtime_image):''
   if(runtimeImageError){message.error(runtimeImageError);return}
   if(buildForm.kind==='dockerfile'&&dockerTargetError(buildForm.target_stage)){message.error(dockerTargetError(buildForm.target_stage));return}
   if(buildForm.kind==='dockerfile'&&dockerBuildPlatformError(buildForm.platform)){message.error(dockerBuildPlatformError(buildForm.platform));return}
   const buildArgs=buildForm.kind==='dockerfile'?parseVariableText(buildArgsText.value,'构建参数'):{values:{},error:''}
   const environmentVariables=buildForm.kind==='script'?parseVariableText(buildEnvironmentText.value,'环境变量'):{values:{},error:''}
   if(buildArgs.error||environmentVariables.error){message.error(buildArgs.error||environmentVariables.error);return}
   endpoint=editingID.value?`/build-plans/${editingID.value}`:'/build-plans'
   payload={
    ...buildForm,
    dockerfile_path:buildForm.kind==='dockerfile'?buildForm.dockerfile_path:'',
    working_directory:'.',
	    artifact_path:buildForm.kind==='script'&&buildSaveArtifact.value?buildForm.artifact_path:'',
    runtime_image:buildForm.kind==='script'?(buildForm.runtime_image.trim()||DEFAULT_RUNTIME_IMAGE):'',
    target_stage:buildForm.kind==='dockerfile'?buildForm.target_stage.trim():'',
    platform:buildForm.kind==='dockerfile'?(buildForm.platform||'linux/amd64'):'',
    image_registry_id:buildForm.kind==='dockerfile'?buildForm.image_registry_id:'',
    build_args:buildForm.kind==='dockerfile'?buildArgs.values:{},
    environment_variables:buildForm.kind==='script'?environmentVariables.values:{},
   }
   method=editingID.value?'put':'post'
  }
  if(props.section==='image-registries'){
   endpoint=registryEndpoint()
   method=resourceID?'put':'post'
   payload=registryRequestPayload()
  }
  const creatingDeliveryApplication=section==='applications'&&!editingID.value&&!appForm.workflow_template_id&&!draft
  const response=await client[method](endpoint,payload,request.options)
  if(!request.current())return
  // 应用已保存，即使后续草稿创建失败也不能重放创建应用的请求。
  const created=draft?await createSavedApplicationWorkflowDraft((response.data as {application?:Application}).application,draft,request):undefined
  if(draft&&!request.current())return
  if(section==='applications'&&resourceID&&pendingWorkflowTemplateID){
   const source=pendingWorkflow?.sourceWorkflow
   if(pendingWorkflow?.revision){
    const id=source?.id||pendingWorkflowTemplateID
    await client.post('/workflows/'+encodeURIComponent(id)+'/applications',{source_application_id:source?.application_id,revision:pendingWorkflow.revision,application_ids:[resourceID]},request.options)
   }else{
    await client.post('/applications/'+resourceID+'/workflows',{workflow_template_id:pendingWorkflowTemplateID,expected_template_revision:pendingWorkflow?.revision},request.options)
   }
   if(!request.current())return
  }
  const savedRepository=section==='repositories'?(response.data as {repository?:Repository}).repository:undefined
  if(props.createOnly&&section===props.section){
   const key=section==='image-registries'?'image_registry':section==='build-plans'?'build_plan':'application'
   if(!draft||created)message.success('配置已保存')
   const item=(response.data as Record<string,CreatedResource>)[key]
   if(key==='build_plan'&&item){
    const {id,name,kind,timeout_seconds,is_active,artifact_path,image_registry_id,platform}=response.data.build_plan as PipelineBuildPlan
    emit('created',{id,name,kind,is_active,project_id:item.project_id,build:{id,name,kind,timeout_seconds,is_active,artifact_path,image_registry_id,platform}})
   }else emit('created',item)
   formOpen.value=false
   return
  }
  let completionRevision=resourceFormRevision
  if(creatingApplicationRepository.value&&savedRepository){
   repositories.value=[savedRepository,...repositories.value.filter(item=>item.id!==savedRepository.id)]
   appForm.repository_id=savedRepository.id
   creatingApplicationRepository.value=false
   message.success(t('applicationForm.repositoryCreated'))
  }else{
   if(!draft||created)message.success('配置已保存')
   formOpen.value=false;completionRevision=resourceFormRevision;await refresh()
  }
  if(planExecutionDisposed||request.identity!==resourceFormIdentity.value||completionRevision!==resourceFormRevision)return
  if(created&&canUseMarket.value)openApplicationWorkflow(created.applicationID,created.workflowID)
  if(creatingDeliveryApplication&&canConfigureDelivery.value){configureDelivery((response.data as {application:Application}).application.id)}
 }catch(error){
  if(!request.current())return
  if(isMutationAcknowledged(error)){formOpen.value=false;message.info('请求已受理，请重新查看结果，勿重复提交。')}
  else message.error(apiErrorMessage(error))
 }finally{finishResourceFormRequest(request.controller)}
}

function openWorkflowPicker(){
 if(saving.value||testing.value||!editingID.value||!formOpen.value||!canUseResourceForm()||!editingApplication.value||!ownsApplication(editingApplication.value))return
 workflowPickerOpen.value=true
}
function stageApplicationWorkflow(draft:ApplicationWorkflowDraft){
 if(!workflowDraftOpen.value||!canDraftWorkflow.value||saving.value||testing.value)return
 applicationWorkflowChoice.value=undefined
 workflowDraft.value=draft
 workflowDraftOpen.value=false
}
function cancelWorkflowPicker(){
 if(saving.value||testing.value)return
 applicationWorkflowChoice.value=undefined
 workflowDraftOpen.value=false
 workflowPickerOpen.value=false
}
function removeApplicationWorkflow(workflow:ApplicationWorkflow){
 const applicationID=editingID.value,revision=resourceFormRevision,identity=resourceFormIdentity.value
 const canRemove=()=>applicationID&&applicationID===editingID.value&&revision===resourceFormRevision&&identity===resourceFormIdentity.value
  &&formOpen.value&&!saving.value&&!testing.value&&!workflowRemovalID.value&&canUseResourceForm()&&auth.canAny(['workflow.delete'])
  &&editingApplication.value?.workflows?.some(item=>item.id===workflow.id&&item.revision===workflow.revision&&item.workflow_template_id===workflow.workflow_template_id)
 if(!canRemove())return
 const templateLinked=Boolean(workflow.workflow_template_id)
 Modal.confirm({
  title:templateLinked?'解除流水线关联？':'删除流水线？',
  content:templateLinked?'仅解除当前应用与“'+workflowDisplayName(workflow)+'”的关联，保留流水线、其他应用和历史运行记录。':'删除“'+workflowDisplayName(workflow)+'”将释放已注册域名和网关路由，历史运行记录保留。',
  okText:templateLinked?'解除关联':'删除流水线',cancelText:'取消',okType:'danger',
  async onOk(){
   if(!canRemove())return
   const request=startResourceFormRequest('workflow.delete')
   saving.value=true
   workflowRemovalID.value=workflow.id
   try{
    await client.delete(`/applications/${applicationID}/workflows/${workflow.id}`,request.options)
    if(!request.current())return
    await refresh()
    if(request.current())message.success(templateLinked?'流水线关联已解除':'流水线已删除')
   }catch(error){
    if(request.current())message.error(apiErrorMessage(error))
   }finally{
    if(resourceFormRequest===request.controller)workflowRemovalID.value=''
    finishResourceFormRequest(request.controller)
   }
  },
 })
}
function registryProviderLabel(provider:RegistryProvider){return ({harbor:'Harbor',docker_hub:'Docker Hub',generic:'通用 Registry'} as const)[provider]||provider}
function registryEndpointLabel(registry:Registry){return registry.provider==='docker_hub'?'docker.io（系统固定）':registry.endpoint}
function registryEndpoint(){return formEditingID.value?'/image-registries/'+encodeURIComponent(formEditingID.value):'/image-registries'}
function registryRequestPayload(){
 return {...registryForm,endpoint:dockerHubRegistry.value?'':registryForm.endpoint,
  allow_insecure_http:dockerHubRegistry.value?false:registryForm.allow_insecure_http,
  credential:registryForm.credential||null,
  ...(originalRegistry.value?{expected_updated_at:originalRegistry.value.updated_at}:{})}
}
type ArtifactRequestKind='list'|'upload'|'download'
const artifactRequests=new Map<ArtifactRequestKind,AbortController>()
const artifactIdentity=computed(()=>JSON.stringify([auth.user?.id,auth.user?.department_id,auth.user?.project_id,auth.user?.is_superuser,planExecutionSelectedProject.value,props.section]))
function artifactScopeKey(){return JSON.stringify([artifactIdentity.value,selectedBuildPlanID.value,artifactApplicationID.value,buildPlanView.value,selectedResourceProject()])}
function canUseArtifacts(upload=false){
 if(props.section!=='build-plans'||buildPlanView.value!=='artifacts'||!resourceFormIdentityReady()||!auth.canAny(['artifact.read']))return false
 const plan=buildPlans.value.find(item=>item.id===selectedBuildPlanID.value)
 if(!plan)return false
 return !upload||Boolean(plan.is_active&&auth.canAny(['artifact.create'])&&applications.value.some(item=>item.id===artifactApplicationID.value&&item.is_active))
}
function cancelArtifactRequest(kind:ArtifactRequestKind){
 artifactRequests.get(kind)?.abort();artifactRequests.delete(kind)
 if(kind==='list')artifactLoading.value=false
 else if(kind==='upload')artifactUploading.value=false
 else artifactDownloadingID.value=''
}
function resetArtifactRequests(){for(const kind of ['list','upload','download'] as const)cancelArtifactRequest(kind);artifacts.value=[]}
function startArtifactRequest(kind:ArtifactRequestKind){
 cancelArtifactRequest(kind)
 const controller=new AbortController(),scope=artifactScopeKey(),projectID=planExecutionSelectedProject.value
 artifactRequests.set(kind,controller)
 return {controller,options:{headers:{'X-EDO-Project-ID':projectID},signal:controller.signal},current:()=>artifactRequests.get(kind)===controller&&!controller.signal.aborted&&scope===artifactScopeKey()&&canUseArtifacts(kind==='upload')}
}
async function loadArtifacts(){
 const buildPlanID=selectedBuildPlanID.value
 const applicationID=artifactApplicationID.value
 if(!canUseArtifacts()){cancelArtifactRequest('list');artifacts.value=[];return}
 const request=startArtifactRequest('list')
 artifactLoading.value=true
 try{
  const result=await client.get<{artifacts:Artifact[]}>(`/build-plans/${buildPlanID}/artifacts`,{...request.options,params:applicationID?{application_id:applicationID}:undefined})
  if(request.current())artifacts.value=result.data.artifacts||[]
 }catch(error){
  if(request.current()){artifacts.value=[];message.error(apiErrorMessage(error))}
 }finally{if(artifactRequests.get('list')===request.controller){artifactRequests.delete('list');artifactLoading.value=false}}
}
async function uploadArtifact(file:File){
 if(!canUseArtifacts(true)||artifactUploading.value)return
 const buildPlanID=selectedBuildPlanID.value,applicationID=artifactApplicationID.value,request=startArtifactRequest('upload')
 artifactUploading.value=true
 try{
  const body=new FormData()
  body.append('file',file,file.name)
  await client.post(`/build-plans/${buildPlanID}/applications/${applicationID}/artifacts/upload`,body,{...request.options,timeout:120_000})
  if(!request.current())return
  message.success('制品上传完成，已记录到当前构建方案')
  await loadArtifacts()
 }catch(error){
  if(!request.current())return
  if(isMutationAcknowledged(error))message.info('请求已受理，请重新查看制品，勿重复上传。')
  else message.error(apiErrorMessage(error))
 }finally{if(artifactRequests.get('upload')===request.controller){artifactRequests.delete('upload');artifactUploading.value=false}}
}
async function downloadArtifact(item:Pick<Artifact,'id'|'name'|'original_name'|'storage_kind'|'status'>){
 if(!canUseArtifacts()||item.storage_kind!=='local_file'||item.status!=='available'||!artifacts.value.some(row=>row.id===item.id&&row.storage_kind==='local_file'&&row.status==='available'))return
 const request=startArtifactRequest('download')
 artifactDownloadingID.value=item.id
 try{
  const response=await client.get<Blob>(`/artifacts/${item.id}/download`,{...request.options,responseType:'blob',timeout:120_000})
  if(!request.current())return
  const url=URL.createObjectURL(response.data)
  const link=document.createElement('a')
  link.href=url;link.download=item.original_name||item.name;link.click()
  window.setTimeout(()=>URL.revokeObjectURL(url),1000)
 }catch(error){if(request.current())message.error(apiErrorMessage(error))}
 finally{if(artifactRequests.get('download')===request.controller){artifactRequests.delete('download');artifactDownloadingID.value=''}}
}
function confirmBuildPlanStatus(plan:Pick<BuildPlan,'id'|'name'|'is_active'>){
 const enabling=!plan.is_active
 Modal.confirm({
  title:`${enabling?'启用':'停用'}构建方案“${plan.name}”？`,
  content:enabling?'启用后，流水线构建任务可以选择并执行该方案。':'停用后，引用该方案的流水线任务将不能开始新的构建；历史运行不受影响。',
  okText:enabling?'启用':'停用',cancelText:'取消',
  onOk:async()=>{
   resourceMutationID.value=plan.id
   try{await client.patch(`/build-plans/${plan.id}/status`,{active:enabling});message.success(`构建方案已${enabling?'启用':'停用'}`);await refresh()}
   catch(error){message.error(apiErrorMessage(error));throw error}
   finally{resourceMutationID.value=''}
  },
 })
}
function confirmResourceStatus(row:Pick<Application|Repository,'id'|'name'|'is_active'>){
 const section=props.section,scope=resourceScopeKey(),projectID=planExecutionSelectedProject.value,id=row.id,wasActive=row.is_active
 if(!['applications','repositories'].includes(section)||resourceStatusDialog||resourceMutationID.value)return
 const permission=section==='applications'?'application.update':'repository.update'
 const current=()=>{
  const rows=section==='applications'?applications.value.filter(ownsApplication):repositories.value
  return !planExecutionDisposed&&props.section===section&&scope===resourceScopeKey()&&resourceLoadedScope===scope&&auth.user?.project_id===projectID&&Boolean(projectID)&&auth.canAny([permission])&&rows.some(item=>item.id===id)
 }
 if(!current())return
 const active=!wasActive,action=t(active?'delivery.enable':'delivery.disable'),name=row.name
 const release=()=>{if(resourceStatusDialog===dialog)resourceStatusDialog=undefined}
 const dialog=asyncConfirm({
  title:t('delivery.statusTitle',{action,name}),
  content:t(active?'delivery.enableHint':'delivery.disableHint'),okText:action,cancelText:t('delivery.cancel'),
  isCurrent:current,onCancel:release,afterClose:release,onError:error=>message.error(apiErrorMessage(error)),
  action:async signal=>{
   if((section==='applications'?applications.value:repositories.value).find(item=>item.id===id)?.is_active!==wasActive){dialog.destroy();release();return}
   resourceMutationID.value=id
   try{
    await client.patch(`/${section}/${id}/status`,{active},{headers:{'X-EDO-Project-ID':projectID},signal})
    if(signal.aborted||!current())return
    message.success(t('delivery.statusSaved',{name,action}))
    await refresh()
   }finally{if(scope===resourceScopeKey()&&resourceStatusDialog===dialog)resourceMutationID.value=''}
  },
 })
 resourceStatusDialog=dialog
}
function confirmDeleteBuildPlan(plan:Pick<BuildPlan,'id'|'name'>){
 if(props.section!=='build-plans'||resourceStatusDialog||resourceMutationID.value)return
 const scope=resourceScopeKey(),projectID=planExecutionSelectedProject.value,id=plan.id
 const current=()=>!planExecutionDisposed&&props.section==='build-plans'&&scope===resourceScopeKey()&&resourceLoadedScope===scope&&Boolean(projectID)&&auth.user?.project_id===projectID&&auth.canAny(['build_plan.delete'])&&buildPlans.value.some(item=>item.id===id)
 if(!current())return
 const release=()=>{if(resourceStatusDialog===dialog)resourceStatusDialog=undefined}
 const dialog=asyncConfirm({
  title:`删除构建方案“${plan.name}”？`,content:'删除后将从构建方案列表隐藏，历史流水线记录继续保留。仍被流水线任务引用时系统会拒绝删除。',
  okText:'删除',okType:'danger',cancelText:'取消',
  isCurrent:current,onCancel:release,afterClose:release,onError:error=>message.error(apiErrorMessage(error)),
  action:async signal=>{
   resourceMutationID.value=id
   try{
    await client.delete(`/build-plans/${id}`,{headers:{'X-EDO-Project-ID':projectID},signal})
    if(signal.aborted||!current())return
    message.success('构建方案已删除')
    await refresh()
   }finally{if(scope===resourceScopeKey()&&resourceStatusDialog===dialog)resourceMutationID.value=''}
  },
 })
 resourceStatusDialog=dialog
}
function confirmDeleteApplication(application:Application){
 if(props.section!=='applications'||resourceStatusDialog||resourceMutationID.value)return
 const scope=resourceScopeKey(),projectID=planExecutionSelectedProject.value,id=application.id
 const authorized=()=>!planExecutionDisposed&&props.section==='applications'&&scope===resourceScopeKey()&&Boolean(projectID)&&auth.user?.project_id===projectID&&auth.canAny(['application.delete'])
 const selectable=()=>resourceLoadedScope===scope&&applications.value.some(item=>item.id===id&&canDeleteApplication(item))
 if(!authorized()||!selectable())return
 const release=()=>{if(resourceStatusDialog===dialog)resourceStatusDialog=undefined}
 const dialog=asyncConfirm({
  title:t('applicationCard.deleteTitle',{name:application.name}),
  content:t('applicationCard.deleteHint'),okText:t('applicationCard.delete'),okType:'danger',cancelText:t('delivery.cancel'),
  isCurrent:authorized,onCancel:release,afterClose:release,onError:error=>message.error(apiErrorMessage(error)),
  action:async signal=>{
   if(!selectable()){dialog.destroy();release();return}
   resourceMutationID.value=id
   try{
    await client.delete(`/applications/${id}`,{headers:{'X-EDO-Project-ID':projectID},signal})
    if(signal.aborted||!authorized())return
    resourceRequests.get('applications')?.controller.abort()
    resourceRequests.delete('applications')
    applications.value=applications.value.filter(item=>item.id!==id)
    message.success(t('applicationCard.deleted'))
    await resourceReaders.applications()
   }finally{if(scope===resourceScopeKey()&&resourceStatusDialog===dialog)resourceMutationID.value=''}
  },
 })
 resourceStatusDialog=dialog
}
function confirmDeleteRepository(repository:Repository){
 if(props.section!=='repositories'||resourceStatusDialog||resourceMutationID.value)return
 const scope=resourceScopeKey(),projectID=planExecutionSelectedProject.value,id=repository.id
 const authorized=()=>!planExecutionDisposed&&props.section==='repositories'&&scope===resourceScopeKey()&&Boolean(projectID)&&auth.user?.project_id===projectID&&auth.canAny(['repository.delete'])
 const selectable=()=>resourceLoadedScope===scope&&repositories.value.some(item=>item.id===id)
 if(!authorized()||!selectable())return
 const release=()=>{if(resourceStatusDialog===dialog)resourceStatusDialog=undefined}
 const dialog=asyncConfirm({
  title:t('repositoryActions.deleteTitle',{name:repository.name}),
  content:t('repositoryActions.deleteHint'),okText:t('repositoryActions.delete'),okType:'danger',cancelText:t('delivery.cancel'),
  isCurrent:authorized,onCancel:release,afterClose:release,onError:error=>message.error(apiErrorMessage(error)),
  action:async signal=>{
   if(!selectable()){dialog.destroy();release();return}
   resourceMutationID.value=id
   try{
    await client.delete(`/repositories/${encodeURIComponent(id)}`,{headers:{'X-EDO-Project-ID':projectID},signal})
    if(signal.aborted||!authorized())return
    resourceRequests.get('repositories')?.controller.abort()
    resourceRequests.delete('repositories')
    repositories.value=repositories.value.filter(item=>item.id!==id)
    message.success(t('repositoryActions.deleted'))
    void resourceReaders.repositories()
   }finally{if(scope===resourceScopeKey()&&resourceStatusDialog===dialog)resourceMutationID.value=''}
  },
 })
 resourceStatusDialog=dialog
}
function repositoryRequestPayload(){
 const credentialID=repoForm.auth_type==='none'?null:repoForm.credential_id||null
 // 切换凭据时由后端读取新凭据的用户名，避免沿用上一次的账号。
 const username=repoForm.auth_type==='none'||credentialID&&credentialID!==initialRepositoryForm?.credential_id?'':repoForm.username
 return {...repoForm,username,credential_id:credentialID,api_credential_id:repoForm.provider==='generic'?'':repoForm.api_credential_id||''}
}
function repositoryAddressChanged(){
 if(!initialRepositoryForm)return
 repoForm.credential_id=''
 repoForm.api_credential_id=''
}
async function testRepository(){
 if(testing.value||saving.value||!formOpen.value||!canUseResourceForm()||!auth.canAny(['repository.execute'])||repositoryAuthError.value)return
 const request=startResourceFormRequest('repository.execute')
 testing.value=true
 try{
  const payload=repositoryRequestPayload()
  const saved=initialRepositoryForm
  // 仅未修改连接信息时使用服务端已保存的凭据，未保存的编辑按当前草稿测试。
  const unchanged=formEditingID.value&&saved&&saved.clone_url===repoForm.clone_url&&saved.provider===repoForm.provider
   &&saved.auth_type===repoForm.auth_type&&saved.credential_id===repoForm.credential_id&&saved.username===repoForm.username
   &&saved.allow_insecure_http===repoForm.allow_insecure_http
  const options={...request.options,timeout:35000}
  const result=unchanged
   ?await client.post<RefResult>(`/repositories/${formEditingID.value}/test`,undefined,options)
   :await client.post<RefResult>('/repositories/test',{...payload,credential:null},options)
  if(request.current())message.success(`连接成功：${result.data.branches?.length||0} 个分支，${result.data.tags?.length||0} 个标签`)
 }catch(error){if(request.current())message.error(apiErrorMessage(error))}finally{finishResourceFormRequest(request.controller)}
}
async function testStoredRepository(repository:Repository){repositoryTestingID.value=repository.id;try{const result=await client.post<RefResult>(`/repositories/${repository.id}/test`,undefined,{timeout:35000});message.success(`连接成功：${result.data.branches?.length||0} 个分支，${result.data.tags?.length||0} 个标签`);await refresh()}catch(error){message.error(apiErrorMessage(error))}finally{repositoryTestingID.value=''}}
async function testRegistry(){
 if(testing.value||saving.value||missingRegistryCredential.value||!formOpen.value||!canUseResourceForm()||!auth.canAny(['image_registry.execute']))return
 const request=startResourceFormRequest('image_registry.execute'),payload=registryRequestPayload(),snapshot=JSON.stringify(payload)
 testing.value=true;registryTested.value=false
 try{
  await client.post(registryEndpoint()+'/test',payload,{...request.options,timeout:35000})
  if(!request.current()||snapshot!==JSON.stringify(registryRequestPayload()))return
  registryTested.value=true
 }catch(error){
  if(request.current()&&snapshot===JSON.stringify(registryRequestPayload()))message.error(apiErrorMessage(error))
 }finally{finishResourceFormRequest(request.controller)}
}
async function action(path:string){try{await client.post(path,undefined,{timeout:35000});await refresh()}catch(error){message.error(apiErrorMessage(error))}}
function canStopRun(run:Run){return ['detected','ready','blocked','awaiting_approval','running'].includes(run.status)}
function confirmStopRun(run:Run){
 if(!auth.canAny(['pipeline_run.execute'])||!canStopRun(run)||run.stage==='stopping'||stoppingRunID.value)return
 const runID=run.id
 Modal.confirm({
  title:t('pipelineStop.title'),content:t('pipelineStop.hint'),okText:t('pipelineStop.confirm'),cancelText:t('pipelineStop.cancel'),okType:'danger',
  onOk:async()=>{
   if(stoppingRunID.value)return
   stoppingRunID.value=runID
   try{
    const stopped=(await client.post<{pipeline_run:Run}>(`/pipeline-runs/${encodeURIComponent(runID)}/stop`)).data.pipeline_run
    runs.value=runs.value.map(item=>item.id===runID?stopped:item)
    message.success(t(stopped.stage==='stopping'?'pipelineStop.accepted':'pipelineStop.stopped'))
    queueDeliveryRefresh()
   }catch(error){message.error(apiErrorMessage(error));throw error}
   finally{stoppingRunID.value=''}
  },
 })
}
function canRetryRun(entry:RunListEntry):entry is Run{return !isRunExecutionGroup(entry)&&(entry.status==='failed'||entry.status==='succeeded'&&entry.retry_allowed===true)&&auth.canAny(['pipeline_run.execute'])}
function resetRetry(){retryRequestRevision++;retryOpen.value=false;retryLoading.value=false;retrySubmitting.value=false;retryRunID.value='';retryOptions.value=null;retryMode.value='rebuild';retryArtifactChoices.value={}}
async function openRetry(run:Run){
 if(!canRetryRun(run)||retryLoading.value||retrySubmitting.value)return
 resetRetry();retryOpen.value=true;retryLoading.value=true;retryRunID.value=run.id
 const revision=retryRequestRevision
 try{
  const options=(await client.get<RetryRunOptions>(`/pipeline-runs/${run.id}/retry-options`,{timeout:35000})).data
  if(revision!==retryRequestRevision)return
  retryOptions.value=options
  retryMode.value=options.build_nodes.length?'artifact':'rebuild'
  const choices:Record<string,string>={}
  for(const group of options.build_nodes)if(group.artifacts[0])choices[group.node_id]=group.artifacts[0].id
  retryArtifactChoices.value=choices
 }catch(error){if(revision===retryRequestRevision){message.error(apiErrorMessage(error));resetRetry()}}
 finally{if(revision===retryRequestRevision)retryLoading.value=false}
}
async function executeRetry(){
 const options=retryOptions.value
 if(!auth.canAny(['pipeline_run.execute'])||retrySubmitting.value||retryLoading.value||!retryRunID.value||!options)return
 const mode=retryMode.value
 const artifactIDs=mode==='artifact'?options.build_nodes.map(group=>retryArtifactChoices.value[group.node_id]||''):[]
 if(mode==='artifact'&&(artifactIDs.length!==options.build_nodes.length||artifactIDs.some(id=>!id)))return
 const revision=retryRequestRevision,scope=resourceScopeKey(),reusedCount=artifactIDs.length
 retrySubmitting.value=true
 try{
  const retried=(await client.post<{pipeline_run:Run}>(`/pipeline-runs/${retryRunID.value}/retry`,mode==='artifact'?{artifact_ids:artifactIDs}:{},{timeout:35000})).data.pipeline_run
  if(revision!==retryRequestRevision)return
  message.success(mode==='artifact'?`已沿用所选的 ${reusedCount} 个历史制品重新执行`:'已按原固定版本重新构建')
  resetRetry();await refresh()
  if(scope!==resourceScopeKey())return
  detachedRun.value=retried
  void router.replace({path:'/release-plans',query:{...route.query,view:'runs',run:retried.id}})
 }catch(error){if(revision===retryRequestRevision)message.error(apiErrorMessage(error))}
 finally{if(revision===retryRequestRevision)retrySubmitting.value=false}
}
watch(planExecutionScopeIdentity,resetRetry,{flush:'sync'})
onBeforeUnmount(resetRetry)
function openTaskLogs(run:Pick<Run,'id'|'status'>,node:{id:string;name:string}){log.value={open:true,runID:run.id,nodeID:node.id,title:`任务日志：${node.name}`,status:run.status}}
function openLogs(run:Pick<Run,'id'|'status'|'application_id'|'application'>){log.value={open:true,runID:run.id,nodeID:'',title:`流水线日志：${applicationName(run)}`,status:run.status}}
function resetManualFlow(){
 commitOpen.value=false
 manualPermissionWarnings.value=[]
 manualApplicationID.value=''
 manualWorkflowID.value=''
	 commitOptions.value=[]
	 manualArtifacts.value=[]
	 manualExecutionMode.value='code'
	 selectedArtifactID.value=''
	 manualReferenceError.value=''
	 selectedRef.value=''
 selectedSource.value=''
 manualSources.value=[]
 currentRun.value=null
 currentRunSelectionKey.value=''
}
const manualApplicationOptions=computed(()=>applications.value.filter(applicationCanManualRelease).map(application=>({value:application.id,label:application.name})))
const manualWorkflowOptions=computed(()=>applicationManualWorkflows(applications.value.find(application=>application.id===manualPicker.applicationID)).map(workflow=>({value:workflow.id,label:workflowDisplayName(workflow)})))
function openManualPicker(){
 if(!auth.canAny(['pipeline_run.execute'])||!auth.canAny(['application.read'])||saving.value)return
 resetManualFlow();manualPicker.applicationID='';manualPicker.workflowID='';manualPicker.open=false
 if(props.section==='release-plans'&&releaseView.value==='runs'&&runFilters.value.application){
  const {application,workflow}=runFilters.value
  // 仅使用当前目录中的准确归属和状态；版本选择、制品选择和最终确认仍走同一入口。
  if(workflow)return openManual(application,workflow)
  if(applicationCanManualRelease(runScopeApplication.value))manualPicker.applicationID=application
 }
 manualPicker.open=true
}
function changeManualApplication(applicationID:string){manualPicker.applicationID=applicationID;manualPicker.workflowID=''}
async function continueManualPicker(){
 if(!manualPicker.applicationID||!manualPicker.workflowID)return
 await openManual(manualPicker.applicationID,manualPicker.workflowID)
 if(commitOpen.value)manualPicker.open=false
}
async function openManual(applicationID:string,workflowID:string){
 if(saving.value)return
 const application=applications.value.find(item=>item.id===applicationID)
 const workflow=application?.workflows?.find(item=>item.id===workflowID)
 const reason=manualWorkflowUnavailableReason(application,workflow)
 if(reason){message.warning(reason);return}
 resetManualFlow()
 manualApplicationID.value=applicationID
 manualWorkflowID.value=workflowID
 await nextManual()
}
async function nextManual(){
	if(!manualApplicationID.value||!manualWorkflowID.value||saving.value)return
 const applicationID=manualApplicationID.value,workflowID=manualWorkflowID.value,scope=resourceScopeKey()
 const current=()=>!planExecutionDisposed&&scope===resourceScopeKey()&&applicationID===manualApplicationID.value&&workflowID===manualWorkflowID.value
 saving.value=true
 try{
  const data=(await client.get<RefResult>(`/applications/${applicationID}/workflows/${workflowID}/repository-refs`,{timeout:35000,params:{manual_run:true}})).data
  if(!current())return
  const application=applications.value.find(item=>item.id===applicationID)
  const reason=manualWorkflowUnavailableReason(application,application?.workflows?.find(item=>item.id===workflowID))
  if(reason){message.warning(reason);return}
	  commitOptions.value=[...(data.branches||[]).map(item=>({ref:`refs/heads/${item.name}`,name:item.name,sha:item.sha,kind:'branch' as const})),...(data.tags||[]).map(item=>({ref:`refs/tags/${item.name}`,name:item.name,sha:item.sha,kind:'tag' as const}))]
	  manualArtifacts.value=data.artifacts||[]
	  manualReferenceError.value=data.reference_error||''
  manualPermissionWarnings.value=data.permission_warnings||[]
	  manualSources.value=(data.manual_sources||[]).map(item=>({id:item.id,name:item.name,environment:item.environment}))
  selectedRef.value=commitOptions.value.find(item=>item.kind==='branch'&&item.name===application?.repository?.default_branch)?.ref||commitOptions.value.find(item=>item.kind==='branch')?.ref||commitOptions.value[0]?.ref||''
	  selectedSource.value=manualSources.value[0]?.id||''
	  manualExecutionMode.value=commitOptions.value.length?'code':'artifact'
	  selectedArtifactID.value=manualArtifacts.value.length===1?manualArtifacts.value[0].id:''
	  if((!commitOptions.value.length&&!manualArtifacts.value.length)||!manualSources.value.length){message.warning(t('manualRun.noVersionOrSource'));return}
  commitOpen.value=true
 }catch(error){if(current())message.error(apiErrorMessage(error))}finally{saving.value=false}
}
watch([planExecutionScopeIdentity,()=>route.query.application,()=>route.query.workflow,releaseView],()=>{
 manualPicker.open=false
 resetManualFlow()
},{flush:'sync'})
async function executeCommit(){
 if(saving.value)return
 const applicationID=manualApplicationID.value,workflowID=manualWorkflowID.value,scope=resourceScopeKey()
 const current=()=>!planExecutionDisposed&&scope===resourceScopeKey()&&applicationID===manualApplicationID.value&&workflowID===manualWorkflowID.value
 const application=applications.value.find(item=>item.id===manualApplicationID.value)
 const reason=manualWorkflowUnavailableReason(application,application?.workflows?.find(item=>item.id===manualWorkflowID.value))
 if(reason){message.warning(reason);return}
	 const selected=commitOptions.value.find(item=>item.ref===selectedRef.value)
	 const selectedArtifact=manualArtifacts.value.find(item=>item.id===selectedArtifactID.value)
		if(!selectedSource.value||!manualApplicationID.value||!manualWorkflowID.value||
		 (manualExecutionMode.value==='code'&&!selected)||(manualExecutionMode.value==='artifact'&&!selectedArtifact))return
	 saving.value=true
	 try{
  const selectionKey=[applicationID,workflowID,manualExecutionMode.value,selected?.ref||'',selected?.sha||'',selectedArtifact?.id||'',selectedSource.value].join('\u0000')
  const selection=manualExecutionMode.value==='artifact'?{artifact_id:selectedArtifact?.id,source_node_id:selectedSource.value}:{ref:selected?.ref,commit_sha:selected?.sha,source_node_id:selectedSource.value}
  if(!currentRun.value||currentRunSelectionKey.value!==selectionKey){
   const run=(await client.post<{pipeline_run:Run}>(`/applications/${applicationID}/workflows/${workflowID}/pipeline-runs`)).data.pipeline_run
   if(!current())return
   currentRun.value=run
   currentRunSelectionKey.value=selectionKey
  }
  await client.post(`/pipeline-runs/${currentRun.value.id}/execute`,selection)
  if(!current())return
  message.success(t('manualRun.started'))
  resetManualFlow()
  await refresh()
 }catch(error){if(current())message.error(apiErrorMessage(error))}finally{saving.value=false}
}
function releasePlanTitle(plan:ReleasePlan){
 const legacyName=plan.name?.trim()
 return plan.description?.trim()||(legacyName&&!/^发布计划-[0-9a-f]{8}$/i.test(legacyName)?legacyName:'')||t('releasePlan.unnamed')
}
function openReleasePlanFromRun(run:Run){
 if(!run.release_plan_id)return
 void router.push({path:'/release-plans',query:{view:'plans',plan:run.release_plan_id}})
}
function openApplicationFromRun(run:Run){
 if(!run.application_id)return
 void router.push({path:'/applications',query:{application:run.application_id}})
}
async function revealActiveApplication(){
 const applicationID=activeApplicationID.value
 if(!applicationID)return
 const access=route.query.access==='1'
 if(access&&route.query.project!==planExecutionSelectedProject.value){message.warning(t('applicationDomain.project'));return}
 if(!applications.value.some(item=>item.id===applicationID)){
  if(access&&!loading.value)message.warning(t('applicationDomain.forbidden'))
  return
 }
 if(!visibleApplicationCards.value.some(card=>card.application.id===applicationID))resetApplicationFilters()
 const card=applicationCards.value.find(item=>item.application.id===applicationID)
 if(card){
  applicationPageState.current=Math.floor(visibleApplicationCards.value.indexOf(card)/applicationPageState.pageSize)+1
  if(access){
   if(!ownsApplication(card.application)){message.warning(t('applicationDomain.project'));return}
   openApplicationDomain(card.application,'lifetime')
  }else toggleApplicationDetails(card)
 }
 await nextTick()
 document.getElementById(`application-${applicationID}`)?.scrollIntoView({behavior:'instant',block:'nearest'})
}
async function loadReleasePlanApplicationResources(){
 if(!canReadDeployments.value||!releasePlanResources.pipelineRunID)return
 const pipelineRunID=releasePlanResources.pipelineRunID,applicationID=releasePlanResources.applicationID
 releasePlanResourcesController?.abort()
 const controller=new AbortController()
 releasePlanResourcesController=controller
 const current=()=>releasePlanResourcesController===controller&&!controller.signal.aborted&&releasePlanResources.open&&releasePlanResources.pipelineRunID===pipelineRunID&&releasePlanResources.applicationID===applicationID
 releasePlanResources.loading=true
 releasePlanResources.error=''
 try{
  const response=await client.get<{deployments:DeploymentRecord[]}>(`/deployments?pipeline_run_id=${encodeURIComponent(pipelineRunID)}&limit=200`,{signal:controller.signal,timeout:35_000})
  if(!current())return
  releasePlanResources.records=(response.data.deployments||[]).filter(record=>record.pipeline_run_id===pipelineRunID)
  if(canReadContainerLogs.value){
   const runtimeIDs=new Set(releasePlanResources.records.filter(record=>deploymentKind(record)==='docker').map(record=>record.runtime_id).filter(Boolean))
   for(const runtimeID of runtimeIDs)void loadDockerRuntime(runtimeID,true)
  }
 }catch(error){
  if(!current())return
  releasePlanResources.records=[]
  releasePlanResources.error=apiErrorMessage(error)
 }finally{if(releasePlanResourcesController===controller){releasePlanResourcesController=null;releasePlanResources.loading=false}}
}
function openReleasePlanApplicationRun(planID:string,applicationID:string,pipelineRunID:string){
 const plan=releasePlans.value.find(item=>item.id===planID)
 const member=plan?.groups?.[0]?.applications.find(item=>item.application_id===applicationID)
 const execution=plan?.latest_execution
 const current=execution?.id&&execution.items?.find(item=>item&&item.release_plan_execution_id===execution.id&&item.release_group_application_id===member?.id&&item.application_id===applicationID)
 const latest=runs.value.filter(item=>item.application_id===applicationID).reduce<Run|undefined>((current,item)=>!current||Date.parse(item.created_at)>Date.parse(current.created_at)?item:current,undefined)
 const linked=member&&Boolean(pipelineRunID?.trim())&&(current?current.pipeline_run_id===pipelineRunID:latest?.id===pipelineRunID)
 if(!linked){message.error('该发布计划应用没有可定位的流水线运行');return}
 selectedRunID.value=pipelineRunID
 void router.push({path:'/release-plans',query:{view:'runs',run:pipelineRunID}})
}
function openReleasePlanApplicationResources(planID:string,applicationID:string,pipelineRunID:string){
 const application=applications.value.find(item=>item.id===applicationID)
 Object.assign(releasePlanResources,{
  open:true,
  loading:false,
  planID,
  applicationID,
  pipelineRunID,
  title:`部署资源：${application?.name||'应用'}`,
  error:'',
  records:[],
 })
 void loadReleasePlanApplicationResources()
}
function releasePlanMutationBlocked(plan:ReleasePlan){
 return plan.latest_execution?.status==='pending'||plan.latest_execution?.status==='running'
}
function openReleasePlanEditor(planID:string){
 const plan=releasePlans.value.find(item=>item.id===planID)
 if(!plan||releasePlanMutationBlocked(plan))return
 releasePlanEditorPlan.value=plan
 releasePlanEditorOpen.value=true
}
async function saveReleasePlanEditor(value:ReleasePlanEditorValue){
 const creating=!value.id
 if(!creating&&!releasePlans.value.some(item=>item.id===value.id))return
 saving.value=true
 releasePlanMutationID.value=value.id||'creating'
 try{
  if(creating)await client.post('/release-plans',{
   description:value.description,
	   groups:value.groups.map(group=>({
	    name:'应用列表',mode:group.mode,failure_policy:group.failure_policy,applications:group.applications,
   })),
  })
  else await client.put(`/release-plans/${value.id}/configuration`,{description:value.description,groups:value.groups})
  message.success(t('releasePlan.editor.saved'))
  releasePlanEditorOpen.value=false
  releasePlanEditorPlan.value=null
  await refresh()
 }catch(error){message.error(apiErrorMessage(error))}finally{saving.value=false;releasePlanMutationID.value=''}
}
async function toggleReleasePlan(planID:string,enabled:boolean){
 releasePlanMutationID.value=planID
 try{
  await client.patch(`/release-plans/${planID}/status`,{active:enabled})
  message.success(enabled?t('releasePlan.editor.enabled'):t('releasePlan.editor.disabled'))
  await refresh()
 }catch(error){message.error(apiErrorMessage(error))}finally{releasePlanMutationID.value=''}
}
function removeReleasePlan(planID:string){
 const plan=releasePlans.value.find(item=>item.id===planID)
 if(!plan||releasePlanMutationBlocked(plan))return
 Modal.confirm({
  title:t('releasePlan.editor.removePlanConfirm'),
  content:t('releasePlan.editor.removePlanHint'),
  okText:t('releasePlan.editor.remove'),cancelText:t('releasePlan.editor.cancel'),okType:'danger',
  async onOk(){
   releasePlanMutationID.value=planID
   try{await client.delete(`/release-plans/${planID}`);message.success(t('releasePlan.editor.removed'));await refresh()}
   catch(error){message.error(apiErrorMessage(error))}finally{releasePlanMutationID.value=''}
  },
 })
}
function openReleaseGroupApplicationPicker(planID:string,groupID:string){
 const plan=releasePlans.value.find(item=>item.id===planID)
 const group=plan?.groups?.find(item=>item.id===groupID)
 if(!plan||!group||releasePlanMutationBlocked(plan))return
 releasePlanAddApplicationPlanID.value=planID
 releasePlanAddApplicationGroupID.value=groupID
 releasePlanAddApplicationIDs.value=[]
 releasePlanAddApplicationOpen.value=true
}
function resetReleaseGroupApplicationPicker(){
 createdGroupApplications.value=[]
 releasePlanAddApplicationOpen.value=false
 releasePlanAddApplicationPlanID.value=''
 releasePlanAddApplicationGroupID.value=''
 releasePlanAddApplicationIDs.value=[]
}
async function addReleaseGroupApplications(){
 const target=releasePlanAddApplicationTarget.value
 const selectedIDs=[...releasePlanAddApplicationIDs.value]
 if(!target||!selectedIDs.length||releasePlanMutationBlocked(target.plan))return
 const additions:ReleasePlanGroupApplication[]=selectedIDs.map(applicationID=>({id:'',application_id:applicationID,manual_deploy:false,source_type:'',source_value:''}))
 releasePlanMutationID.value=target.plan.id
 try{
  const result=await client.put<{release_plan:ReleasePlan}>(`/release-plans/${target.plan.id}/groups/${target.group.id}`,releaseGroupPayload(target.group,[...target.group.applications,...additions]))
  const planIndex=releasePlans.value.findIndex(item=>item.id===target.plan.id)
  if(planIndex>=0)releasePlans.value[planIndex]=result.data.release_plan
  message.success(t('releasePlan.addApplicationDialog.added',{count:selectedIDs.length}))
  resetReleaseGroupApplicationPicker()
 }catch(error){message.error(apiErrorMessage(error))}finally{releasePlanMutationID.value=''}
}
async function removeReleaseGroupApplication(planID:string,groupID:string,applicationID:string){
 const plan=releasePlans.value.find(item=>item.id===planID)
 const group=plan?.groups?.find(item=>item.id===groupID)
 if(!plan||!group||releasePlanMutationBlocked(plan))return
 releasePlanMutationID.value=planID
 try{
  const result=await client.put<{release_plan:ReleasePlan}>(`/release-plans/${planID}/groups/${groupID}`,releaseGroupPayload(group,group.applications.filter(item=>item.application_id!==applicationID)))
  const planIndex=releasePlans.value.findIndex(item=>item.id===planID)
  if(planIndex>=0)releasePlans.value[planIndex]=result.data.release_plan
  message.success(t('releasePlan.editor.applicationRemoved'))
 }catch(error){message.error(apiErrorMessage(error))}finally{releasePlanMutationID.value=''}
}
function releaseGroupPayload(group:ReleasePlanGroup,groupApplications:ReleasePlanGroupApplication[]){
 return {
	  name:'应用列表',mode:group.mode,failure_policy:group.failure_policy,
	  depends_on_group_ids:[],
  applications:groupApplications.map(item=>({
   application_id:item.application_id,manual_deploy:Boolean(item.manual_deploy),source_type:item.source_type||'',source_value:item.source_value||'',
  })),
 }
}
function resetPlanExecution(){
 planExecutionController?.abort()
 planExecutionController=null
 planExecutionOpen.value=false
 planExecutionPlanID.value=''
 planExecutionTitle.value=''
 planExecutionApplication.value=''
 planExecutionExpectedUpdatedAt.value=''
 planExecutionRequestID.value=''
 planExecutionGroups.value=[]
 planExecutionOpenedScope=undefined
}
function capturePlanExecutionScope():PlanExecutionScope|undefined{
 const projectID=planExecutionSelectedProject.value
 if(planExecutionDisposed||props.section!=='release-plans'||!auth.user||!projectID||auth.user.project_id!==projectID||selectedResourceProject()!==projectID||!auth.canAny(['release_plan.execute'])||!auth.canAny(['application.read']))return
 return {identity:planExecutionScopeIdentity.value,projectID,epoch:planExecutionEpoch}
}
function currentPlanExecutionScope(scope:PlanExecutionScope){
 const current=capturePlanExecutionScope()
 return Boolean(current&&scope.epoch===current.epoch&&scope.identity===current.identity&&scope.projectID===current.projectID)
}
function resetPlanExecutionScope(){
 planExecutionEpoch++
 if(props.section==='release-plans'){
  runListController?.abort();runQueryRevision++;runListLoading.value=false
  executionController?.abort();executionRevision++;executionDrawerLoading.value=false
  requestedRunRequestID='';revealedRunID='';detachedRun.value=null;executionDrawer.value=null
  runs.value=[];runTotal.value=0;runDrawerEntryID.value='';expandedRunIDs.value=[];expandedExecutionIDs.value=[];selectedRunID.value=''
  releasePlans.value=[];applications.value=[];releasePlanResources.open=false
 }
 resetPlanExecution()
 for(const controller of planExecutionRequests)controller.abort()
 planExecutionRequests.clear()
 executingReleasePlanIDs.value=[]
}
function syncPlanExecutionProject(){planExecutionSelectedProject.value=selectedResourceProject()}
function releasePlanSubmissionBlocked(plan:ReleasePlan){return plan.is_active===false||plan.status==='canceled'||executingReleasePlanIDs.value.includes(plan.id)||['pending','running'].includes(plan.latest_execution?.status||'')}
function planExecutionItems(){return planExecutionGroups.value.flatMap(group=>group.items)}
function planApplicationBlockReason(application?:Application){
 if(!application)return t('releasePlanExecution.reason.applicationMissing')
 if(!application.is_active)return t('releasePlanExecution.reason.applicationDisabled')
 const workflows=applicationManualWorkflows(application)
 if(!workflows.length)return t('releasePlanExecution.reason.manualSourceMissing')
 if(workflows.length>1)return t('releasePlanExecution.reason.workflowAmbiguous')
 return ''
}
function buildPlanExecutionGroups(plan:ReleasePlan){
	 if(plan.groups?.length!==1)return []
	 const applicationCounts=new Map<string,number>()
	 for(const membership of plan.groups[0].applications||[])applicationCounts.set(membership.application_id,(applicationCounts.get(membership.application_id)||0)+1)
	 return plan.groups.map(group=>({
  id:group.id,
  name:group.name,
  mode:group.mode,
  failurePolicy:group.failure_policy,
	  dependencies:[],
  items:[...(group.applications||[])].sort((left,right)=>(left.sort_order||0)-(right.sort_order||0)).map(membership=>{
   const application=applications.value.find(item=>item.id===membership.application_id)
   const relationMissing=!membership.id
   const duplicated=(applicationCounts.get(membership.application_id)||0)>1
   const reason=relationMissing?t('releasePlanExecution.reason.membershipMissing'):duplicated?t('releasePlanExecution.reason.duplicateApplication'):planApplicationBlockReason(application)
   const workflows=applicationManualWorkflows(application).map(item=>({id:item.id,name:workflowDisplayName(item),revision:item.revision}))
   const selectedWorkflow=workflows.length===1?workflows[0]:undefined
   return {
    membershipID:membership.id||`${group.id}:${membership.application_id}`,
    applicationID:membership.application_id,
    applicationName:application?.name||membership.application?.name||t('releasePlan.unknownApplication'),
    workflowID:selectedWorkflow?.id||'',
    workflowRevision:selectedWorkflow?.revision||0,
    workflows,
    loadState:reason?'blocked' as const:'idle' as const,
    reason,
    staticBlocked:Boolean(reason),
	    sources:[],
	    refs:[],
	    artifacts:[],
	    executionMode:'code' as const,
	    selectedSourceID:'',
	    selectedRef:'',
	    selectedArtifactID:'',
	    referenceError:'',
   }
  }),
 }))
}
function syncPlanExecutionPermission(item:PlanExecutionItem){
 const check=item.permissionCheck
 if(!check||item.staticBlocked||(item.loadState!=='ready'&&!item.permissionBlocked))return
 // 仅代码分支可以按后端的触发条件跳过部署，复用制品仍会执行部署任务。
 const skipped=item.executionMode==='code'&&check.skippedRefs.includes(item.selectedRef)
 item.permissionBlocked=!skipped&&check.denied
 item.loadState=item.permissionBlocked?'blocked':'ready'
 item.reason=skipped?'':check.message
}
async function loadPlanExecutionItem(membershipID:string,signal:AbortSignal){
 const scope=planExecutionOpenedScope
 const item=planExecutionItems().find(candidate=>candidate.membershipID===membershipID)
 if(!scope||!currentPlanExecutionScope(scope)||!item||item.staticBlocked||!item.workflowID)return
 const requestedWorkflowID=item.workflowID
 item.permissionCheck=undefined;item.permissionBlocked=false
 const application=applications.value.find(candidate=>candidate.id===item.applicationID)
 const blockedReason=planApplicationBlockReason(application)
 if(blockedReason){item.loadState='blocked';item.reason=blockedReason;return}
 item.loadState='loading';item.reason=''
 try{
  const data=(await client.get<RefResult>(`/applications/${item.applicationID}/workflows/${item.workflowID}/repository-refs`,{timeout:35000,signal,params:{manual_run:true},headers:{'X-EDO-Project-ID':scope.projectID}})).data
  if(signal.aborted||!currentPlanExecutionScope(scope)||item.workflowID!==requestedWorkflowID)return
	  const sources=(data.manual_sources||[]).map(item=>({id:item.id,name:item.name,environment:item.environment}))
	  const refs:PlanExecutionReference[]=[...(data.branches||[]).map(item=>({kind:'branch' as const,ref:`refs/heads/${item.name}`,name:item.name,sha:item.sha})),...(data.tags||[]).map(item=>({kind:'tag' as const,ref:`refs/tags/${item.name}`,name:item.name,sha:item.sha}))]
	  const availableArtifacts=data.artifacts||[]
	  if(!sources.length||(!refs.length&&!availableArtifacts.length)){
	   const reason=!sources.length?t('releasePlanExecution.reason.manualSourceMissing'):t('releasePlanExecution.reason.referenceOrArtifactMissing')
	   item.loadState='blocked';item.reason=reason;item.sources=sources;item.refs=refs;item.artifacts=availableArtifacts
	   return
	  }
	  const defaultRef=refs.find(item=>item.kind==='branch'&&item.name===application?.repository?.default_branch)?.ref||''
	  item.loadState='ready';item.reason='';item.sources=sources;item.refs=refs;item.artifacts=availableArtifacts;item.referenceError=data.reference_error||''
	  item.executionMode=refs.length?'code':'artifact'
	  item.selectedSourceID=sources[0]?.id||'';item.selectedRef=defaultRef
	  item.selectedArtifactID=availableArtifacts.length===1?availableArtifacts[0].id:''
  if(data.permission_warnings?.length){
   item.permissionCheck={message:data.permission_warnings.join(' '),denied:!!data.permission_denied,skippedRefs:data.release_skipped_refs||[]}
   syncPlanExecutionPermission(item)
  }
 }catch(error){
  if(signal.aborted||!currentPlanExecutionScope(scope)||item.workflowID!==requestedWorkflowID)return
  item.loadState='error';item.reason=apiErrorMessage(error)
 }
}
async function loadPlanExecutionItems(membershipIDs:string[],signal:AbortSignal){
 const queue=[...new Set(membershipIDs)]
 const worker=async()=>{for(;;){const membershipID=queue.shift();if(!membershipID||signal.aborted)return;await loadPlanExecutionItem(membershipID,signal)}}
 await Promise.all(Array.from({length:Math.min(4,queue.length)},()=>worker()))
}
function openReleasePlan(planID:string,membershipID=''){
 const scope=capturePlanExecutionScope()
 const plan=releasePlans.value.find(item=>item.id===planID)
 if(!scope||!plan||plan.project_id!==scope.projectID||releasePlanSubmissionBlocked(plan))return
 resetPlanExecution()
 planExecutionOpenedScope=scope
 planExecutionPlanID.value=plan.id
 planExecutionExpectedUpdatedAt.value=plan.updated_at||plan.created_at
 planExecutionRequestID.value=uuidv4()
 const groups=buildPlanExecutionGroups(plan)
 if(membershipID){
  const selected=groups.flatMap(group=>group.items).find(item=>item.membershipID===membershipID)
  if(!selected)return
  planExecutionGroups.value=groups.map(group=>({...group,items:group.items.filter(item=>item.membershipID===membershipID)})).filter(group=>group.items.length)
  planExecutionApplication.value=selected.applicationName
 }else{
  planExecutionGroups.value=groups
 }
 planExecutionTitle.value=releasePlanTitle(plan)
 planExecutionOpen.value=true
 planExecutionController=new AbortController()
 const loadable=planExecutionItems().filter(item=>item.loadState==='idle'&&item.workflowID).map(item=>item.membershipID)
 void loadPlanExecutionItems(loadable,planExecutionController.signal)
}
function openReleasePlanApplication(planID:string,membershipID:string){openReleasePlan(planID,membershipID)}
function updatePlanExecutionRef(membershipID:string,value:string){const item=planExecutionItems().find(candidate=>candidate.membershipID===membershipID);if(item){item.selectedRef=value;syncPlanExecutionPermission(item)}}
function updatePlanExecutionMode(membershipID:string,value:'code'|'artifact'){const item=planExecutionItems().find(candidate=>candidate.membershipID===membershipID);if(item){item.executionMode=value;syncPlanExecutionPermission(item)}}
function updatePlanExecutionArtifact(membershipID:string,value:string){const item=planExecutionItems().find(candidate=>candidate.membershipID===membershipID);if(item)item.selectedArtifactID=value}
function retryPlanExecutionApplication(membershipID:string){if(planExecutionController)void loadPlanExecutionItem(membershipID,planExecutionController.signal)}
function setReleasePlanExecuting(planID:string,executing:boolean){
 executingReleasePlanIDs.value=executing
  ? [...new Set([...executingReleasePlanIDs.value,planID])]
  : executingReleasePlanIDs.value.filter(id=>id!==planID)
}
async function applyAcceptedReleasePlanExecution(planID:string,execution:ReleasePlanExecutionRecord,scope:PlanExecutionScope,options:{headers:{'X-EDO-Project-ID':string};signal:AbortSignal}){
 if(!currentPlanExecutionScope(scope)||options.signal.aborted)return
 const plan=releasePlans.value.find(item=>item.id===planID)
 if(plan)plan.latest_execution={id:execution.id,status:execution.status,created_at:execution.created_at,finished_at:execution.finished_at,items:execution.items||[]}
 const runIDs=[...new Set((execution.items||[]).map(item=>item.pipeline_run_id).filter(Boolean))]
 if(!runIDs.length){
  message.error(t('releasePlanExecution.acceptedWithoutRuns'))
  await refreshReleasePlanState(scope,options)
  return
 }
 const results=await Promise.allSettled(runIDs.map(runID=>client.get<{pipeline_run:Run}>(`/pipeline-runs/${encodeURIComponent(runID)}`,options)))
 if(!currentPlanExecutionScope(scope)||options.signal.aborted)return
 const acceptedRuns=results.flatMap(result=>result.status==='fulfilled'&&result.value.data.pipeline_run?[result.value.data.pipeline_run]:[])
 if(acceptedRuns.length){
  const acceptedIDs=new Set(acceptedRuns.map(run=>run.id))
  if(releaseView.value==='runs'){await loadRunPage(scope);return}
  runs.value=[...acceptedRuns,...runs.value.filter(run=>!acceptedIDs.has(run.id))].sort((left,right)=>new Date(right.created_at).getTime()-new Date(left.created_at).getTime())
 }
}
function executeReleasePlan(){
 const scope=planExecutionOpenedScope
 if(!planExecutionOpen.value||!scope||!currentPlanExecutionScope(scope))return
 const plan=releasePlans.value.find(item=>item.id===planExecutionPlanID.value)
 if(!plan||plan.project_id!==scope.projectID||releasePlanSubmissionBlocked(plan))return
 const items=planExecutionItems()
 // 弹窗状态和当前流水线都要复核，不能仅依赖按钮禁用或已有输入值。
 if(!items.length||items.some(item=>{
  syncPlanExecutionPermission(item)
  const application=applications.value.find(application=>application.id===item.applicationID)
  const workflows=applicationManualWorkflows(application)
  return item.loadState!=='ready'||item.staticBlocked||!application?.is_active||application.project_id!==scope.projectID||workflows.length!==1||workflows[0]?.id!==item.workflowID||workflows[0]?.revision!==item.workflowRevision||!item.sources.some(source=>source.id===item.selectedSourceID)||(item.executionMode==='artifact'?!item.artifacts.some(artifact=>artifact.id===item.selectedArtifactID):!item.refs.some(reference=>reference.ref===item.selectedRef&&reference.sha))
 })){
  message.error(t('releasePlanExecution.selectionInvalid'))
  return
 }
	 const selections=items.map(item=>{
	  const reference=item.refs.find(candidate=>candidate.ref===item.selectedRef)
	  return {release_group_application_id:item.membershipID,workflow_id:item.workflowID,expected_workflow_revision:item.workflowRevision,source_node_id:item.selectedSourceID,ref:item.executionMode==='code'?item.selectedRef:'',commit_sha:item.executionMode==='code'?reference?.sha||'':'',artifact_id:item.executionMode==='artifact'?item.selectedArtifactID:''}
	 })
	 if(!planExecutionPlanID.value||selections.some(item=>!item.workflow_id||!item.source_node_id||(!item.artifact_id&&(!item.ref||!item.commit_sha)))){
  message.error(t('releasePlanExecution.selectionInvalid'))
  return
 }
 const planID=planExecutionPlanID.value
 const request={request_id:planExecutionRequestID.value,expected_plan_updated_at:planExecutionExpectedUpdatedAt.value,selections}
 const controller=new AbortController(),options={headers:{'X-EDO-Project-ID':scope.projectID},signal:controller.signal}
 planExecutionRequests.add(controller)
 setReleasePlanExecuting(planID,true)
 resetPlanExecution()
 message.success(t('releasePlanExecution.submitted'))
 void client.post<{release_plan_execution:ReleasePlanExecutionRecord}>(`/release-plans/${planID}/executions`,request,{...options,timeout:60000}).then(async result=>{
  if(!currentPlanExecutionScope(scope)||controller.signal.aborted)return
  await applyAcceptedReleasePlanExecution(planID,result.data.release_plan_execution,scope,options)
 }).catch(async error=>{
  if(!currentPlanExecutionScope(scope)||controller.signal.aborted)return
  message.error({content:t('releasePlanExecution.submitFailed',{message:apiErrorMessage(error)}),duration:8})
  await refreshReleasePlanState(scope,options)
 }).finally(()=>{
  planExecutionRequests.delete(controller)
  if(currentPlanExecutionScope(scope))setReleasePlanExecuting(planID,false)
 })
}
function applicationName(run:Pick<Run,'application_id'|'application'>){return applications.value.find(item=>item.id===run.application_id)?.name||run.application?.name||'未命名应用'}
function applicationForRun(run:Run){return applications.value.find(item=>item.id===run.application_id)||run.application}
function workflowForRun(run:Run){return applicationForRun(run)?.workflows?.find(item=>item.id===run.workflow_id)}
function runWorkflowName(run:Run){
 const workflow=workflowForRun(run)
 if(workflow)return workflowDisplayName(workflow)
 return run.workflow_id?`流水线 ${run.workflow_id.slice(0,8)}`:'未关联流水线'
}
function releasePlanForRun(run:Run){return releasePlans.value.find(item=>item.id===run.release_plan_id)}
function runReleasePlanName(run:Run){
 if(!run.release_plan_id)return '未关联发布计划'
 const plan=releasePlanForRun(run)
 return plan?releasePlanTitle(plan):`发布计划 ${run.release_plan_id.slice(0,8)}`
}
function runReferenceLabel(run?:Run){
 if(!run)return '—'
 const source=formatGitReference({ref:run.ref,sha:run.commit_sha,trigger:run.trigger})
 const artifacts=run.selected_artifacts?.length?run.selected_artifacts:(run.selected_artifact?[run.selected_artifact]:[])
 if(artifacts.length)return `已有制品：${artifacts.map(item=>item.name).join('、')}${source&&source!=='—'?`；原始版本：${source}`:''}`
 return source
}
function artifactSelectOption(artifact:ManualArtifact){
 const reference=artifact.ref?.trim()||''
 const source=reference.startsWith('refs/heads/')?`来源：分支 ${reference.slice('refs/heads/'.length)}`:
  reference.startsWith('refs/tags/')?`来源：Tag ${reference.slice('refs/tags/'.length)}`:
  reference?`来源：版本 ${reference.replace(/^refs\//,'')}`:'来源：手工上传'
 const details=[`制品类型：${artifact.kind==='oci_image'?'OCI 镜像':'文件制品'}`,source]
 if(artifact.commit_sha)details.push(`提交：${artifact.commit_sha.slice(0,8)}`)
 if(artifact.created_at)details.push(`构建：${formatRunTime(artifact.created_at)}`)
 details.push(`摘要：${artifact.digest.slice(0,19)}…`)
 return {value:artifact.id,label:artifact.name,details}
}
function retryArtifactOptionsFor(group:RetryArtifactGroup){return group.artifacts.map(artifactSelectOption)}
function formatRunTime(value:string){return formatDateTime(value,locale.value==='en-US'?'en-US':'zh-CN')}
function formatRunRelativeTime(value:string){return formatRelativeTime(value,relativeTimeNow.value,locale.value==='en-US'?'en-US':'zh-CN')}
function runStatusLabel(status:string,stage?:string){if(stage==='rejected')return t('pipelineReview.rejected');if(stage==='stopping')return t('pipelineStop.stopping');if(stage==='workflow_waiting')return t('pipelineRunGraph.state.workflowWaiting');return ({detected:'已发现',ready:'准备就绪',blocked:'已阻塞',awaiting_approval:'等待审核',running:'执行中',succeeded:'已成功',failed:'已失败',skipped:'已跳过',canceled:t('pipelineStop.stopped')} as Record<string,string>)[status]||status}
function runStatusColor(status:string){return status==='succeeded'?'success':status==='failed'||status==='blocked'?'error':status==='running'?'processing':status==='awaiting_approval'?'warning':'default'}
function refreshVisibleState(){
 if(!document.hidden&&!deliverySuspended)relativeTimeNow.value=Date.now()
}
function applicationAutomaticRefreshAllowed(){return props.section!=='applications'||applicationRefreshMode.value!=='off'}
function persistApplicationBrowsingPreferences(){
 if(props.section!=='applications')return
 writeApplicationBrowsingPreferences(auth.user?.id||'',planExecutionSelectedProject.value,{filter:applicationFilter.value,refreshMode:applicationRefreshMode.value})
}
function restoreApplicationBrowsingPreferences(){
 if(props.section!=='applications')return
 const preferences=readApplicationBrowsingPreferences(auth.user?.id||'',planExecutionSelectedProject.value)
 applicationFilter.value=preferences.filter;applicationRefreshMode.value=preferences.refreshMode
}
function setApplicationRefreshMode(mode:ApplicationRefreshMode){
 if(applicationRefreshMode.value===mode)return
 const previous=applicationRefreshMode.value
 applicationRefreshMode.value=mode
 persistApplicationBrowsingPreferences()
 if(mode==='off'||previous==='off')connectDeliveryEvents(true,()=>queueDeliveryRefresh({type:'resync'},true))
 else if(pendingDelivery?.automatic)scheduleDeliveryRefresh()
}
async function manuallyRefreshApplications(){
 if(loading.value||applicationManualRefreshing.value||!auth.canAny(['application.read']))return
 const revision=++applicationManualRefreshRevision,scope=resourceScopeKey()
 applicationManualRefreshing.value=true
 clearDeliveryRefresh()
 try{
  if(visibleDeploymentInstances.value.length){
   void resourceReaders.hosts()
   void resourceReaders['kubernetes/clusters']()
  }
  await refresh()
  if(revision!==applicationManualRefreshRevision||scope!==resourceScopeKey())return
  refreshVisibleDeploymentRuntime()
  for(const panel of workflowRunPanels.values())panel.refresh()
 }
 finally{if(revision===applicationManualRefreshRevision)applicationManualRefreshing.value=false}
}
function clearDeliveryRefresh(){
 clearTimeout(deliveryRefreshTimer);deliveryRefreshTimer=undefined
 pendingDelivery=undefined
}
function queueDeliveryRefresh(event?:DeliveryEvent,automatic=false,pageChanged=false){
 if(deliverySuspended||planExecutionDisposed||!['applications','release-plans','build-plans'].includes(props.section))return
 if(automatic&&!applicationAutomaticRefreshAllowed())return
 const scope=resourceScopeKey()
 if(pendingDelivery&&pendingDelivery.scope!==scope)clearDeliveryRefresh()
 pendingDelivery??={scope,automatic,changes:new Map()}
 pendingDelivery.automatic&&=automatic
 pendingDelivery.pageChanged||=pageChanged
 const changes=pendingDelivery.changes
 if(event?.type!=='changed')pendingDelivery.changes=undefined
 else if(changes)for(const name of event.resources??[]){
  if(changes.get(name)===null)continue
  const byApplication=(name==='pipeline_runs'||name==='deployments')&&(props.section==='applications'||props.section==='release-plans'&&releaseView.value==='plans')
  const ids=event.changes?.filter(change=>change.resource===name).map(change=>byApplication?change.application_id:name==='docker_containers'?change.id?.split('/',1)[0]:change.id)
  if(!ids?.length||ids.some(id=>!id)){changes.set(name,null);continue}
  const changed=changes.get(name)??new Set<string>()
  for(const id of ids)if(id)changed.add(id)
  changes.set(name,changed)
 }
 if(!deliveryRefreshTimer||pageChanged||event?.type!=='changed')scheduleDeliveryRefresh()
}
function deliveryReadPending(){
 return loading.value||props.section==='build-plans'&&artifactLoading.value||props.section==='release-plans'&&releaseView.value==='runs'&&runListLoading.value
}
watch(deliveryReadPending,busy=>{if(!busy&&pendingDelivery&&!deliveryRefreshTimer)scheduleDeliveryRefresh()})
function scheduleDeliveryRefresh(){
 clearTimeout(deliveryRefreshTimer);deliveryRefreshTimer=undefined
 if(!pendingDelivery||document.hidden)return
 // 固定间隔限制有变化时的读取频率。空闲时不创建定时器，手动操作和重连校准不等待长间隔。
 const interval=!pendingDelivery.pageChanged&&pendingDelivery.automatic&&pendingDelivery.changes&&props.section==='applications'?applicationRefreshInterval(applicationRefreshMode.value):null
 async function flush(){
  deliveryRefreshTimer=undefined
  if(!pendingDelivery||document.hidden)return
  if(deliverySuspended||pendingDelivery.scope!==resourceScopeKey()||pendingDelivery.automatic&&!applicationAutomaticRefreshAllowed()){clearDeliveryRefresh();return}
  // 在途期间继续合并同一范围内的变化，不中断正在返回的列表。
  if(deliveryReadPending())return
  const {changes,pageChanged}=pendingDelivery
  clearDeliveryRefresh()
  if(props.section==='applications'){
   refreshVisibleDeploymentRuntime(changes)
   await refreshApplicationState(changes,pageChanged)
  }else if(props.section==='build-plans'){
   const ids=changes?.get('artifacts')
   if(canUseArtifacts()&&(!ids||ids.has(selectedBuildPlanID.value)))await loadArtifacts()
  }else if(releaseView.value==='runs')await refreshRunState(changes)
  else if(!changes)await refreshReleasePlanState()
  else if(auth.canAny(['release_plan.read'])){
   const visible=releaseEventScope()
   if(pageChanged||changes.has('applications')||changes.has('workflows'))void resourceReaders.applications(affectedRows(changes,['applications'],visible.applications,pageChanged||changes.has('workflows')))
   if(pageChanged||changes.has('pipeline_runs'))void resourceReaders['pipeline-runs'](affectedRows(changes,['pipeline_runs'],visible.pipeline_runs?.map(key=>key.slice('app:'.length)),pageChanged))
   if(pageChanged||changes.has('release_plans'))await resourceReaders['release-plans'](affectedRows(changes,['release_plans'],visible.release_plans,pageChanged))
  }
 }
 deliveryRefreshTimer=setTimeout(flush,interval??300)
}
function onDeliveryPageVisible(){
 if(deliverySuspended)return
 if(!document.hidden&&visibleDeploymentInstances.value.length){
  void resourceReaders.hosts()
  void resourceReaders['kubernetes/clusters']()
 }
 relativeTimeNow.value=Date.now()
 scheduleDeliveryRefresh()
}
function applicationEventScope():DeliveryScope{
 const visible=new Set(pagedApplicationCards.value)
 if(applicationDrawerCard.value)visible.add(applicationDrawerCard.value)
 const scope:DeliveryScope={applications:[...visible].map(card=>card.application.id)}
 // 当前没有进行中的应用时，新运行也可能使应用进入筛选结果。
 if(applicationFilter.value==='running'&&auth.canAny(['pipeline_run.read']))scope.pipeline_run_list=[]
 // 分配到当前项目的应用只有基本信息，不能订阅来源项目的交付记录。
 const owned=[...visible].filter(card=>!card.assigned)
 if(!owned.length)return scope
 const ids=owned.map(card=>card.application.id)
 scope.application_sync=ids
 const keys=ids.map(id=>'app:'+id)
 if(auth.canAny(['pipeline_run.read']))scope.pipeline_runs=keys
 if(auth.canAny(['workflow.read'])){
  const workflows=owned.flatMap(card=>{
   const latest=card.workflowSummaries.find(item=>item.workflow.id===card.run?.workflow_id)??card.workflowSummaries[0]
   return latest?[latest.workflow]:[]
  })
  if(applicationDrawerOpen.value&&applicationDrawerTab.value==='workflows')workflows.push(...drawerWorkflows.value.map(item=>item.workflow))
  scope.workflows=[...new Set(workflows.map(item=>item.id))]
  scope.workflow_templates=[...new Set(workflows.flatMap(item=>item.workflow_template_id||item.workflow_template?.id||[]))]
 }
 if(canReadDeployments.value){
  scope.deployments=keys
  if(auth.canAny(['deployment_plan.read']))scope.deployment_plans=[...new Set(owned.flatMap(card=>card.workflowSummaries.flatMap(({workflow})=>
   (workflow.stages??[]).flatMap(stage=>stage.tasks.flatMap(task=>task.type==='deploy'&&task.config.deployment_plan_id||[])))))]
  const records=visibleDeploymentInstances.value
  if(records.length){
   scope.deployment_runtime=records.map(record=>record.id)
   if(canReadContainerLogs.value){
    const endpoints=new Set<string>()
    for(const record of records){
     if(!usesProjectDocker(record)||!record.runtime_id)continue
     endpoints.add(record.runtime_id)
     const id=dockerContainerForDeployment(record)?.id
     if(id)endpoints.add(record.runtime_id+'/'+id)
    }
    if(endpoints.size)scope.docker_containers=[...endpoints]
   }
  }
 }
 return scope
}
function releaseEventScope():DeliveryScope{
 if(releaseView.value==='runs'){
  // 运行列表由服务端分页，抽屉还可能展示深链接定位的运行或整次发布的其他运行。
  const drawer=runDrawerEntry.value?runEntryRecords(runDrawerEntry.value):[]
  const scope:DeliveryScope={pipeline_runs:[...new Set([...runs.value,...drawer].map(run=>run.id))],pipeline_run_list:[]}
  if(canReadDeployments.value){
   const applications=new Set(drawer.filter(run=>expandedRunIDs.value.includes(run.id)).map(run=>run.application_id))
   if(releasePlanResources.open)applications.add(releasePlanResources.applicationID)
   const ids=[...applications].filter(Boolean).map(id=>'app:'+id)
   if(rollbackDialog.open&&rollbackDialog.sourceID)ids.push(rollbackDialog.sourceID)
   if(ids.length)scope.deployments=ids
  }
  return scope
 }
 const ids=releasePlanWorkspace.value?.visiblePlanIDs??[]
 const visible=new Set(ids)
 const members=new Set(releasePlans.value.filter(plan=>visible.has(plan.id)).flatMap(plan=>
  (plan.groups??[]).flatMap(group=>group.applications.map(item=>item.application_id))))
 const scope:DeliveryScope={release_plans:ids}
 if(members.size){
  if(auth.canAny(['application.read']))scope.applications=[...members]
  if(auth.canAny(['workflow.read']))scope.workflows=applications.value.filter(app=>members.has(app.id)).flatMap(app=>(app.workflows??[]).map(flow=>flow.id))
  if(auth.canAny(['pipeline_run.read']))scope.pipeline_runs=[...members].map(id=>'app:'+id)
 }
 return scope
}
function deliveryEventScope():DeliveryScope{
 if(deliverySuspended||!applicationAutomaticRefreshAllowed()||!auth.canAny([`${sectionPermission.value}.read`]))return {}
 if(props.section==='applications')return applicationEventScope()
 if(props.section==='release-plans')return releaseEventScope()
 return canUseArtifacts()?{artifacts:[selectedBuildPlanID.value]}:{}
}
function connectDeliveryEvents(modeChanged=false,initial?:()=>void){
 stopDeliveryEvents?.();stopDeliveryEvents=undefined
 // 切换刷新频率只取消自动更新，仍需回填刚完成的用户操作。
 if(!modeChanged||pendingDelivery?.automatic)clearDeliveryRefresh()
 if(deliverySuspended)return
 if(!['applications','release-plans','build-plans'].includes(props.section)||!auth.canAny([`${sectionPermission.value}.read`])||!applicationAutomaticRefreshAllowed()){
  initial?.();return
 }
 stopDeliveryEvents=subscribeDeliveryEvents({
  scope:deliveryEventScope,
  initial,
  event:event=>{
   if(props.section==='applications'&&event.type==='changed'&&!event.resources?.some(name=>
     ['applications','application_sync','workflows','workflow_templates','pipeline_runs','pipeline_run_list','deployment_plans','deployments'].includes(name)
     ||['docker_containers','deployment_runtime'].includes(name)&&applicationDrawerOpen.value&&applicationDrawerTab.value==='deployments'))return
   if(props.section==='build-plans'&&(!canUseArtifacts()||event.type==='changed'&&!event.resources?.includes('artifacts')))return
   if(props.section==='release-plans'&&event.type==='changed'&&!event.resources?.some(name=>releaseView.value==='runs'
     ?name==='pipeline_runs'||name==='pipeline_run_list'||name==='deployments'&&(rollbackDialog.open||releasePlanResources.open||visibleDeploymentRunIDs().length>0)
     :['applications','workflows','pipeline_runs','release_plans'].includes(name)))return
   queueDeliveryRefresh(event,true)
  },
  state(){},
 })
}
function resetApplicationRefreshScope(initial?:()=>void){
 applicationManualRefreshRevision++;applicationManualRefreshing.value=false
 restoreApplicationBrowsingPreferences();connectDeliveryEvents(false,initial)
}
function syncBuildPlanSelection(){
 if(props.section!=='build-plans'){
  selectedBuildPlanID.value=''
  buildPlanView.value='overview'
  artifactApplicationID.value=''
  artifacts.value=[]
  return
 }
 const requested=typeof route.query.plan==='string'?route.query.plan:''
 if(requested&&buildPlans.value.some(item=>item.id===requested))selectedBuildPlanID.value=requested
 else if(!buildPlans.value.some(item=>item.id===selectedBuildPlanID.value)){
  if(selectedBuildPlanID.value){buildPlanView.value='overview';artifactApplicationID.value=''}
  selectedBuildPlanID.value=buildPlans.value[0]?.id||''
 }
 if(artifactApplicationID.value&&!applications.value.some(item=>item.id===artifactApplicationID.value))artifactApplicationID.value=''
}
function selectBuildPlan(id:string){
 selectedBuildPlanID.value=id
 buildPlanView.value='overview'
}
function consumeBuildEditRequest(){
 if(props.createOnly)return
 if(props.section!=='build-plans'||route.query.edit!=='1'||typeof route.query.plan!=='string'||!canUpdate.value||formOpen.value)return
 const plan=buildPlans.value.find(item=>item.id===route.query.plan)
 if(!plan)return
 edit(plan)
 const query={...route.query};delete query.edit;void router.replace({query})
}
function consumeBuildCreateRequest(){
 if(props.createOnly)return
 if(!['applications','build-plans','image-registries'].includes(props.section)||route.query.create!=='1'||!canCreate.value)return
 create()
 const query={...route.query}
 delete query.create
 void router.replace({query})
}

watch(()=>props.section,()=>{formOpen.value=false;resetForms();resetManualFlow();resetPlanExecution();syncBuildPlanSelection();void refresh().then(()=>{syncBuildPlanSelection();consumeBuildEditRequest();consumeBuildCreateRequest();consumeDeliveryRequest();void revealActiveApplication()})})
watch(()=>registryForm,()=>registryTested.value=false,{deep:true})
watch(()=>registryForm.provider,(provider,previous)=>{
 if(provider==='docker_hub'){
  registryForm.endpoint=''
  registryForm.allow_insecure_http=false
 }else if(previous==='docker_hub'&&!registryForm.endpoint){
  registryForm.endpoint='https://'
 }
})
watch(()=>buildForm.kind,(kind)=>{if(kind==='dockerfile'){buildForm.dockerfile_path||='Dockerfile';buildForm.context_path||='.'}else{buildForm.working_directory||='.';buildForm.runtime_image||=DEFAULT_RUNTIME_IMAGE}})
watch(()=>repoForm.provider,(provider)=>{
 if(repoForm.credential_id&&!repositoryCredentials.value.some(item=>item.id===repoForm.credential_id&&item.auth_type===repoForm.auth_type&&(item.provider===provider||item.provider==='generic'||provider==='generic')))repoForm.credential_id=''
 if(repoForm.api_credential_id&&!repositoryCredentials.value.some(item=>item.id===repoForm.api_credential_id&&item.auth_type==='token'&&item.provider===provider))repoForm.api_credential_id=''
})
watch(()=>repoForm.auth_type,(authType)=>{if(authType==='none'||!repositoryCredentials.value.some(item=>item.id===repoForm.credential_id&&item.auth_type===authType))repoForm.credential_id=''})
watch(()=>buildPlans.value.map(item=>item.id).join(','),syncBuildPlanSelection)
watch(()=>[route.query.plan,route.query.edit],()=>{syncBuildPlanSelection();consumeBuildEditRequest()})
watch(()=>applications.value.map(item=>item.id).join(','),syncBuildPlanSelection)
watch(artifactIdentity,()=>{resetArtifactRequests();if(props.section==='build-plans')buildPlanView.value='overview'},{flush:'sync'})
watch([()=>auth.authorizationReady,()=>auth.canAny(['build_plan.read']),()=>auth.canAny(['artifact.read']),()=>auth.canAny(['artifact.create']),()=>buildPlans.value.find(item=>item.id===selectedBuildPlanID.value)?.is_active,()=>applications.value.find(item=>item.id===artifactApplicationID.value)?.is_active],()=>{
 if(!canUseArtifacts()){resetArtifactRequests();if(props.section==='build-plans')buildPlanView.value='overview'}
 else if(!canUseArtifacts(true))cancelArtifactRequest('upload')
},{flush:'sync'})
watch([selectedBuildPlanID,artifactApplicationID,buildPlanView],()=>{resetArtifactRequests();void loadArtifacts()})
watch(()=>route.query.create,consumeBuildCreateRequest)
watch([()=>route.query.application,()=>route.query.access,()=>route.query.project],()=>{domainAppID.value='';void revealActiveApplication()})
watch(()=>route.query.delivery_kind,consumeDeliveryRequest)
watch(()=>route.query.run,()=>{void revealRequestedRun()})
watch(releaseView,(view,previous)=>{if(props.section==='release-plans'&&previous==='runs'&&view==='plans')queueDeliveryRefresh()})
watch(runQueryKey,()=>{runDrawerEntryID.value='';expandedRunIDs.value=[];expandedExecutionIDs.value=[];selectedRunID.value='';revealedRunID='';detachedRun.value=null;executionDrawer.value=null;executionController?.abort();executionRevision++;void loadRunPage()})
watch(()=>visibleApprovalRuns().map(run=>`${run.id}:${run.current_node_id}`).join(','),()=>{void refreshRunApprovals()})
watch(approvalScope,()=>{for(const controller of runApprovalRequests.values())controller.abort();runApprovalRequests.clear();runApprovals.value={};runApprovalLoading.value={};runApprovalErrors.value={};void refreshRunApprovals()})
watch(planExecutionScopeIdentity,resetPlanExecutionScope,{flush:'sync'})
watch(planExecutionScopeIdentity,resetResourceStatus,{flush:'sync'})
watch(planExecutionScopeIdentity,closeApplicationAssignment,{flush:'sync'})
watch(()=>JSON.stringify([resourceScopeKey(),auth.authorizationState,applicationDrawerOpen.value,applicationDrawerID.value,applicationDetailTab(applicationDrawerID.value),expandedDeployments.value,[...localDeploymentIDs.value],
 containerControlDialog.open&&deploymentRuntimeStates.value[containerControlDialog.deploymentID]?.resource_id,
 composeStream.value,composeStream.value&&deploymentRuntimeStates.value[composeStream.value.deploymentID]?.services?.map(service=>service.containers?.map(container=>container.id))]),syncComposeContainerContext,{flush:'sync'})
watch([planExecutionScopeIdentity,()=>auth.authorizationReady],refreshAuthorizedResourceScope,{flush:'post'})
onMounted(()=>{
 window.addEventListener('edo:projects-changed',syncPlanExecutionProject)
 if(props.createOnly){
  create()
  if(!formOpen.value){emit('close');return}
  if(props.section==='build-plans'){
   if(props.initialKind==='script')buildForm.kind='script'
   void resourceReaders['image-registries']()
  }
  if(props.section==='applications'){
   for(const key of ['repositories','workflow-templates'])void resourceReaders[key]()
  }
  return
 }
 watch(planExecutionScopeIdentity,()=>resetApplicationRefreshScope(props.section==='release-plans'?()=>{
  if(auth.canAny([`${sectionPermission.value}.read`])&&auth.user?.project_id===planExecutionSelectedProject.value)queueDeliveryRefresh({type:'resync'},true)
 }:undefined))
 resetApplicationRefreshScope(()=>void refresh().then(()=>{syncBuildPlanSelection();consumeBuildEditRequest();consumeBuildCreateRequest();consumeDeliveryRequest();void revealActiveApplication()}))
 relativeTimeTimer=window.setInterval(refreshVisibleState,30_000)
 document.addEventListener('visibilitychange',onDeliveryPageVisible)
})
function stopDeliveryUpdates(){
 deliverySuspended=true
 stopDeliveryEvents?.();stopDeliveryEvents=undefined
 clearDeliveryRefresh()
}
onDeactivated(stopDeliveryUpdates)
onActivated(()=>{
 if(!deliverySuspended||props.createOnly)return
 deliverySuspended=false
 connectDeliveryEvents(false,()=>queueDeliveryRefresh({type:'resync'},true))
})
onBeforeUnmount(()=>{for(const controller of runApprovalRequests.values())controller.abort();runListController?.abort();executionController?.abort();runQueryRevision++;executionRevision++;stopDeliveryUpdates();resetPlanExecution();clearInterval(relativeTimeTimer);document.removeEventListener('visibilitychange',onDeliveryPageVisible)})
onBeforeUnmount(()=>{planExecutionDisposed=true;scaleAutoscalerRequest?.abort();composeContainerController?.abort();resetArtifactRequests();formOpen.value=false;resetResourceForm();resetPlanExecutionScope();resetResourceStatus();window.removeEventListener('edo:projects-changed',syncPlanExecutionProject)})
</script>

<template><section :class="{'applications-page':props.section==='applications'}">
<div v-if="!createOnly&&props.section==='applications'" class="apps-workspace">
  <PageToolbar class="apps-filter-bar">
    <template #filters>
      <a-input v-model:value="applicationSearch" allow-clear :placeholder="t('applicationWorkspace.search')" :aria-label="t('applicationWorkspace.search')" class="apps-search"><template #prefix><Search :size="16"/></template></a-input>
      <a-select v-model:value="applicationFilter" :options="applicationFilterOptions" :aria-label="t('applicationWorkspace.filterLabel')" class="apps-status-filter" @change="persistApplicationBrowsingPreferences"/>
    </template>
    <RefreshControl :model-value="applicationRefreshMode" :refreshing="applicationManualRefreshing" :refresh-disabled="loading" :errors="resourceStatusErrors" :pending="resourceStatusPending" :labels="resourceLabels" @update:model-value="setApplicationRefreshMode" @refresh="manuallyRefreshApplications" @retry="retryResourceReads"/>
    <a-button data-kit-id="application-create" v-if="canCreate" type="primary" @click="create"><Plus :size="15"/>{{ t('applicationWorkspace.create') }}</a-button>
  </PageToolbar>
  <ApplicationTableColumns v-if="visibleApplicationCards.length" class="apps-table-card" :columns="applicationColumns" :user-id="auth.user?.id"
    :project-id="planExecutionSelectedProject" v-slot="{columns,scrollX,resize}">
  <a-table class="apps-table resource-list-table" size="small" table-layout="fixed"
    :columns="columns" :data-source="pagedApplicationCards" :row-key="(card:ApplicationCard)=>card.application.id"
    :pagination="false" :scroll="{x:scrollX}" @resize-column="resize"
    :row-class-name="applicationTableRowClass" :custom-row="applicationTableRow">
    <template #bodyCell="{column,record:card}">
      <div v-if="column.key==='application'" class="apps-identity">
        <span class="apps-mark"><Boxes :size="18"/></span>
        <div class="apps-identity-copy">
          <div class="apps-title">
            <strong v-copy-full-text :title="card.application.name">{{ card.application.name }}</strong>
            <span v-if="card.assigned" class="edo-tag">{{ t('applicationAssignment.fromAssignment') }}</span>
            <span v-if="!card.application.is_active" class="apps-inactive">{{ t('applicationCard.inactive') }}</span>
          </div>
          <ApplicationDomainSummary v-if="applicationDomains[card.application.id]?.bindings?.length || applicationDomains[card.application.id]?.lifetime?.expires_at" :summary="applicationDomains[card.application.id]"/>
          <p v-if="card.application.description" v-copy-full-text class="apps-description" :title="card.application.description">{{ card.application.description }}</p>
        </div>
      </div>
      <span v-else-if="card.assigned">—</span>
      <div v-else-if="column.key==='repository'" class="apps-cell-stack">
        <a-tooltip :title="card.repository?.name" :mouse-enter-delay="0.1">
          <button type="button" class="apps-link apps-repository" :disabled="!card.repository||!auth.canAny(['repository.read'])" @click="openApplicationLink(card)">
            <GitBranch :size="14"/><span>{{ card.repository?.name||(card.application.repository_id?t('applicationCard.repository'):t('applicationCard.unbound')) }}</span>
            <ArrowUpRight v-if="card.repository&&auth.canAny(['repository.read'])" :size="12"/>
          </button>
        </a-tooltip>
        <div v-if="card.application.repository_id||card.repository" class="apps-sync">
          <a-tooltip :title="card.application.sync_message" :mouse-enter-delay="0.1"><span class="apps-status" :class="[`tone-${card.sync.tone}`,{'is-live':card.sync.live}]"><i/>{{ card.sync.label }}</span></a-tooltip>
          <a-tooltip v-if="card.application.last_checked_at" :title="t('applicationCard.lastChecked')+'：'+formatApplicationTime(card.application.last_checked_at)" :mouse-enter-delay="0.1">
            <time class="apps-time" :datetime="card.application.last_checked_at">{{ formatElapsedTime(card.application.last_checked_at,relativeTimeNow,locale) }}</time>
          </a-tooltip>
        </div>
      </div>
      <a-tooltip v-else-if="column.key==='run'" :trigger="['hover','focus']" :mouse-enter-delay="0.25"
        :open="!card.run || applicationDetailsOpen(card.application.id) ? false : undefined"
        :overlay-style="{maxWidth:'min(460px, calc(100vw - 24px))'}">
        <template v-if="card.run" #title>
          <div class="apps-run-hint">
            <div class="apps-run-hint-meta">
              <strong v-if="card.latestWorkflowName">{{ card.latestWorkflowName }}</strong>
              <span v-if="card.run.commit_author?.trim()">{{ t('pipelineRunGraph.triggerDetails.author') }} {{ card.run.commit_author }}</span>
            </div>
            <div class="apps-run-message">
              <MessageSquareText v-if="card.run.commit_message_full?.trim() || card.run.commit_message?.trim()" :size="14" aria-hidden="true"/>
              <span>{{ card.run.commit_message_full?.trim() || card.run.commit_message?.trim() || t('applicationCard.noCommitMessage') }}</span>
            </div>
            <div class="apps-run-hint-meta">
              <span>{{ runReferenceLabel(card.run) }}</span>
              <time :datetime="card.run.created_at">{{ formatApplicationTime(card.run.created_at) }}</time>
            </div>
          </div>
        </template>
        <button type="button" class="apps-run-open"
          :aria-label="[card.latestWorkflowName,card.run?.status?card.state.label:'',t('applicationCard.allWorkflows',{name:card.application.name,count:card.workflowSummaries.length})].filter(Boolean).join(' ')"
          :aria-expanded="applicationDetailsOpen(card.application.id)&&applicationDetailTab(card.application.id)==='workflows'"
          :aria-controls="applicationDetailsOpen(card.application.id)?`application-details-${card.application.id}`:undefined"
          :aria-description="card.run?[runReferenceLabel(card.run),card.run.commit_author,card.run.commit_message_full||card.run.commit_message,formatApplicationTime(card.run.created_at)].filter(Boolean).join(' '):undefined"
          @click="openApplicationRuns(card)">
          <span class="apps-run-heading">
            <span v-if="card.run" class="apps-status" :class="[`tone-${card.state.tone}`,{'is-live':card.state.live}]"><i/>{{ card.state.label }}</span>
            <Workflow v-else :size="14" aria-hidden="true"/>
            <span class="apps-run-name" :title="card.run?undefined:card.latestWorkflowName">{{ card.latestWorkflowName||t('applicationCard.noWorkflows') }}</span>
            <span v-if="card.otherWorkflowCount" class="apps-run-count">+{{ card.otherWorkflowCount }}</span>
            <ChevronRight :size="13" aria-hidden="true"/>
          </span>
          <ApplicationLatestRun v-if="card.run" :run="card.run" />
          <span v-else-if="card.latestWorkflowName" class="apps-time">{{ t('applicationCard.noRun') }}</span>
        </button>
      </a-tooltip>
      <div v-else-if="column.key==='resources'" class="apps-resource-switch" :lang="locale">
        <button v-if="canReadDeployments" type="button" :title="t('applicationCard.deploymentInstances')"
          :aria-label="[t('applicationCard.deploymentInstances'),card.application.name,card.countReady?card.deploymentInstances.length:''].join(' ')"
          :aria-expanded="applicationDetailsOpen(card.application.id)&&applicationDetailTab(card.application.id)==='deployments'"
          :aria-controls="applicationDetailsOpen(card.application.id)?`application-details-${card.application.id}`:undefined"
          @click="toggleApplicationDetails(card,'deployments')">
          <Box :size="14" aria-hidden="true"/>
          <span class="apps-resource-label apps-instances-full">{{ t('applicationCard.deploymentInstances') }}</span>
          <span class="apps-resource-label apps-instances-short">{{ t('applicationWorkspace.instance') }}</span>
          <span class="apps-instance-count">{{ card.countReady?card.deploymentInstances.length:'—' }}</span>
        </button>
        <button v-if="canReadApplicationConfiguration" type="button" :title="t('applicationWorkspace.environmentConfiguration')"
          :class="{'is-selected':applicationDetailsOpen(card.application.id)&&applicationDetailTab(card.application.id)==='environment'}"
          :aria-label="t('applicationWorkspace.environmentConfiguration')+'：'+card.application.name"
          :aria-expanded="applicationDetailsOpen(card.application.id)&&applicationDetailTab(card.application.id)==='environment'"
          :aria-controls="applicationDetailsOpen(card.application.id)?`application-details-${card.application.id}`:undefined"
          @click="toggleApplicationDetails(card,'environment')">
          <Settings2 :size="14" aria-hidden="true"/>
          <span class="apps-resource-label">{{ t('applicationWorkspace.environmentVariables') }}</span>
        </button>
        <button v-if="canManageDomain(card.application)" type="button" :title="t('applicationDomain.title')"
          :aria-label="t('applicationDomain.title')+' '+card.application.name"
          @click="openApplicationDomain(card.application)">
          <Globe2 :size="14" aria-hidden="true"/>
          <span class="apps-resource-label apps-domain-full">{{ t('applicationDomain.title') }}</span>
          <span class="apps-resource-label apps-domain-short">{{ t('applicationDomain.zone') }}</span>
        </button>
      </div>
      <ResourceRowActions v-else-if="column.key==='actions'" :more="hasApplicationMoreActions" :loading="resourceMutationID===card.application.id">
        <a-button v-if="canExecute" size="small" :loading="checkingApplicationIDs[card.application.id]" :disabled="card.sync.live" @click="checkApplicationUpdates(card.application)">{{ t('applicationCard.checkUpdates') }}</a-button>
        <template #more>
          <a-menu-item v-if="canUpdate" @click="edit(card.application)">{{ t('applicationCard.modify') }}</a-menu-item>
          <a-menu-item v-if="canUpdate" :disabled="Boolean(resourceMutationID)" @click="confirmResourceStatus(card.application)"><Power :size="14" aria-hidden="true"/>{{ t(card.application.is_active?'delivery.disable':'delivery.enable') }}</a-menu-item>
          <a-menu-item v-if="canAssignApplication(card.application)" :disabled="Boolean(resourceMutationID)" @click="openApplicationAssignment(card.application)"><FolderInput :size="14" aria-hidden="true"/>{{ t('applicationAssignment.title') }}</a-menu-item>
          <a-menu-item v-if="canDeleteApplication(card.application)" danger :disabled="Boolean(resourceMutationID)" @click="confirmDeleteApplication(card.application)"><Trash2 :size="14" aria-hidden="true"/>{{ t('applicationCard.delete') }}</a-menu-item>
        </template>
      </ResourceRowActions>
    </template>
  </a-table>
  <EdoPagination :current="applicationPageState.current" :page-size="applicationPageState.pageSize"
    :total="visibleApplicationCards.length" @change="changeApplicationPage" />
  </ApplicationTableColumns>
  <ResourceDetailDrawer v-model:open="applicationDrawerOpen">
    <template v-if="applicationDrawerCard" #title>
      <span class="edo-meta">
        <span>{{ applicationDrawerTitle }}<template v-if="applicationDrawerTab==='workflows'"> ({{ applicationDrawerCard.workflowSummaries.length }})</template></span>
        <span class="edo-tag">{{ applicationDrawerCard.application.name }}</span>
      </span>
    </template>
    <template v-for="card in applicationDrawerCard ? [applicationDrawerCard] : []" :key="card.application.id">

      <section v-if="applicationDetailsOpen(card.application.id)" :id="`application-details-${card.application.id}`" class="apps-details-content resource-detail-section" :class="{'apps-instance-section':applicationDetailTab(card.application.id)==='deployments'}" :aria-label="card.application.name+' '+applicationDrawerTitle">
        <template v-if="applicationDetailTab(card.application.id)==='workflows'">
          <a-table v-if="card.workflowSummaries.length" class="apps-workflow-table" size="small" table-layout="fixed"
            :columns="applicationWorkflowColumns" :data-source="drawerWorkflows" :row-key="(item:ApplicationCard['workflowSummaries'][number])=>item.workflow.id" :pagination="false" :scroll="{x:compactWorkflows?'100%':920}" :expanded-row-keys="drawerWorkflows.map(item=>item.workflow.id)" :show-expand-column="false">
            <template #expandedRowRender="{record:item}">
              <ApplicationWorkflowRuns :pause-events="applicationRefreshMode==='off'" :event-interval="applicationRefreshInterval(applicationRefreshMode)" :initial-history="applicationHistoryID===item.workflow.id" :ref="panel=>setWorkflowRunPanel(item.workflow.id,panel)" :application-id="card.application.id" :workflow-id="item.workflow.id"
                :workflow-name="workflowDisplayName(item.workflow)" :scope-key="resourceScopeKey()" @logs="openLogs" @task-logs="openTaskLogs"/>
            </template>
            <template #bodyCell="{column:workflowColumn,record:item}">
              <template v-if="workflowColumn.key==='name'"><a-tooltip :title="workflowDisplayName(item.workflow)" :mouse-enter-delay="0.1"><button type="button" class="apps-workflow-name" @click="openApplicationWorkflow(card.application.id,item.workflow.id)"><Workflow :size="15"/><span>{{ workflowDisplayName(item.workflow) }}</span></button></a-tooltip><span v-if="auth.canAny(['pipeline_run.read'])" class="apps-workflow-latest"><span class="apps-status" :class="[`tone-${item.state.tone}`,{'is-live':item.state.live}]"><i/>{{ item.state.label }}</span><time>{{ formatApplicationTime(item.latestRun?.created_at) }}</time></span><span v-else class="apps-workflow-latest">无权查看运行记录</span>
               <span v-if="auth.canAny(['pipeline_run.read']) && item.latestRun?.commit_message" v-copy-full-text class="apps-cell-ellipsis" :title="item.latestRun.commit_message">{{ item.latestRun.commit_message }}</span>
                <details v-if="compactWorkflows" class="apps-workflow-facts-mobile">
                  <summary>流水线信息</summary>
                  <p><span class="edo-meta">
                    <span class="edo-tag" :data-tone="item.workflow.is_active?'success':undefined">{{ item.workflow.is_active?t('applicationCard.active'):t('applicationCard.inactive') }}</span>
                  </span></p>
                  <p>{{ item.source }}</p>
                  <ApplicationWorkflowTasks :workflow="item.workflow" compact/>
                </details>
              </template>
              <span v-else-if="workflowColumn.key==='enabled'" class="apps-enabled" :class="{'is-inactive':!item.workflow.is_active}">{{ item.workflow.is_active?t('applicationCard.active'):t('applicationCard.inactive') }}</span>
              <a-tooltip v-else-if="workflowColumn.key==='source'" :title="item.source" :mouse-enter-delay="0.1"><span class="apps-cell-ellipsis">{{ item.source }}</span></a-tooltip>
              <ApplicationWorkflowTasks v-else-if="workflowColumn.key==='tasks'" :workflow="item.workflow"/>
              <span v-else-if="workflowColumn.key==='status'" class="apps-status" :class="[`tone-${item.state.tone}`,{'is-live':item.state.live}]"><i/>{{ item.state.label }}</span>
              <time v-else-if="workflowColumn.key==='time'" class="apps-time">{{ formatApplicationTime(item.latestRun?.created_at) }}</time>
              <ResourceRowActions v-else-if="workflowColumn.key==='actions'" :more="compactWorkflows&&Boolean(item.latestRun&&canRetryRun(item.latestRun))">
                <a-button v-if="auth.authorizationState==='ready'&&auth.canAny(['pipeline_run.read'])" size="small" class="apps-history-trigger"
                  :aria-label="t('applicationCard.historyFor',{name:workflowDisplayName(item.workflow)})"
                  :aria-expanded="workflowRunPanels.get(item.workflow.id)?.historyExpanded ?? false"
                  :aria-controls="workflowRunPanels.get(item.workflow.id)?.historyExpanded ? `workflow-history-${item.workflow.id}` : undefined"
                  @click="workflowRunPanels.get(item.workflow.id)?.toggleHistory($event)">
                  {{ t(compactWorkflows?'applicationCard.historyShort':'applicationCard.history') }}<ChevronDown :size="14" aria-hidden="true"/>
                </a-button>
                <a-button v-if="!compactWorkflows&&item.latestRun&&canRetryRun(item.latestRun)" size="small" type="primary" :loading="retryRunID===item.latestRun.id&&(retryLoading||retrySubmitting)" :disabled="retryLoading||retrySubmitting" @click="openRetry(item.latestRun)">重新执行</a-button>
                <template #more><a-menu-item v-if="item.latestRun&&canRetryRun(item.latestRun)" :disabled="retryLoading||retrySubmitting" @click="openRetry(item.latestRun)">重新执行</a-menu-item></template>
              </ResourceRowActions>
            </template>
          </a-table>
          <div v-else class="apps-empty-inline">
            <span class="edo-meta"><Workflow :size="20" aria-hidden="true"/>{{ t('applicationCard.noWorkflows') }}</span>
          </div>
          <EdoPagination v-if="card.workflowSummaries.length>10" :current="workflowPage.current" :page-size="workflowPage.pageSize" :total="card.workflowSummaries.length" @change="changeWorkflowPage"/>
        </template>
        <DeliveryVariablesView v-else-if="applicationDetailTab(card.application.id)==='environment'" :key="card.application.id" :application-id="card.application.id" :application-name="card.application.name" :initial-host-group="applicationConfigGroup" @host-group-change="applicationConfigGroup=$event"/>
        <div v-else class="apps-deployments">
        <p v-if="!canReadDeployments" class="apps-empty-inline">{{ t('applicationCard.deploymentPermissionDenied') }}</p>
        <ApplicationInstanceEnvironments v-else :key="resourceScopeKey()+card.application.id" :ref="setDeploymentEnvironment"
          :applicationID="card.application.id" :projectID="planExecutionSelectedProject" :workflows="card.application.workflows||[]"
          :editable="resourceFormIdentityReady()&&auth.canAny(['application.update'])&&auth.canAny(['workflow.read'])&&!resourceErrors.applications"
          :instances="card.deploymentInstances" :waiting="card.locations.waiting" :history="card.locations.history" :ready="card.countReady"
          v-slot="{instances,waiting,history,environmentName,environmentTone}">
        <div v-if="instances.length" class="application-deployment-list">
          <div class="application-instance-head application-instance-labels" aria-hidden="true">
            <div class="application-deployment-columns">
              <span>{{ t('applicationWorkspace.instance') }}</span><span>类型</span><span>状态</span><span>部署时间</span>
            </div>
            <span class="application-usage-label">{{ t('applicationCard.usageTitle') }}</span>
          </div>
          <div v-for="record in visibleDeploymentInstances" :key="record.id" class="application-deployment-item">
            <div class="application-instance-head">
            <component :is="deploymentDetailsAvailable(record)?'button':'div'" :type="deploymentDetailsAvailable(record)?'button':undefined" :class="['application-deployment-summary',{'is-static':!deploymentDetailsAvailable(record)}]" :aria-expanded="deploymentDetailsAvailable(record)?deploymentDetailsOpen(record):undefined"
              :aria-controls="deploymentDetailsOpen(record)?`application-instance-${record.id}`:undefined" @click="deploymentDetailsAvailable(record)&&toggleDeploymentDetails(record)">
              <span class="application-deployment-identity">
                <span class="application-instance-icon" aria-hidden="true"><Box v-if="deploymentKind(record)==='docker'||deploymentKind(record)==='compose'"/><Layers3 v-else-if="deploymentKind(record)==='kubernetes'"/><Server v-else/></span>
                <span class="application-instance-name">
                  <strong class="edo-meta">
                    <span v-if="environmentName(record.workflow_id)" class="edo-tag instance-environment-badge"
                      :data-environment="environmentTone(record.workflow_id)">{{ environmentName(record.workflow_id) }}</span>
                    <span v-for="(place,index) in instanceResources(record)" :key="index" :class="{'edo-tag':index>0}">{{ place }}</span>
                  </strong>
                  <span class="instance-source">
                    <span v-if="record.operation==='rollback'" class="edo-tag">{{ t('instanceEnvironments.rollback') }}</span>
                    <span class="source-pipeline">
                      <Workflow :size="13" role="img" :aria-label="t('instanceEnvironments.workflow')"/>
                      <span v-copy-full-text :title="recordPipeline(card,record)">{{ recordPipeline(card,record) }}</span>
                    </span>
                    <span v-if="instanceVersion(record)" class="source-version">
                      <GitBranch :size="13" aria-hidden="true"/>
                      <span v-copy-full-text :title="instanceVersion(record)">{{ instanceVersion(record) }}</span>
                    </span>
                  </span>
                  <a-tooltip v-if="auth.canAny(['pipeline_run.read']) && record.commit_message?.trim()" :title="record.commit_message" :trigger="['hover','focus']">
                    <span v-copy-full-text class="source-commit" tabindex="0">
                      <MessageSquareText :size="13" role="img" :aria-label="t('applicationCard.commitMessage')"/>
                      <span>{{ record.commit_message }}</span>
                    </span>
                  </a-tooltip>
                </span>
              </span>
              <span class="application-instance-kind">{{ deploymentKindLabel(record) }}</span>
              <span class="apps-status" :class="`tone-${currentDeploymentStatus(record).tone}`"><i aria-hidden="true"/>{{ currentDeploymentStatus(record).label }}</span>
              <time :datetime="record.finished_at||record.updated_at||record.created_at">{{ formatApplicationTime(record.finished_at||record.updated_at||record.created_at) }}</time>
              <ChevronDown v-if="deploymentDetailsAvailable(record)" :class="{expanded:deploymentDetailsOpen(record)}" aria-hidden="true"/>
            </component>
              <ApplicationInstanceUsage
                :key="resourceScopeKey()+record.id" :instance="instanceContext(record).join(' / ')"
                :user-id="auth.user?.id" :project-id="planExecutionSelectedProject"
                :usage="deploymentRuntimeStates[record.id]?.usage"
                :snapshot="deploymentRuntimeSnapshots[record.id]"
                :failed="!!deploymentRuntimeErrors[record.id]"
                :loading="deploymentRuntimeLoading[record.id]"
                @range-change="setDeploymentUsageRange(record,$event)"
              />
            </div>
            <div class="application-deployment-inline">
              <dl class="application-instance-meta">
                <div v-if="infrastructureName(record,record.host_name)">
                  <dt>{{ t(record.platform==='kubernetes'?'applicationWorkspace.cluster':'applicationWorkspace.host') }}</dt>
                  <dd>{{ infrastructureName(record,record.host_name) }}</dd>
                </div>
                <div v-if="usesProjectDocker(record)||(!record.shared_read_only&&deploymentRuntimeStates[record.id]?.services?.length)">
                  <dt>镜像架构</dt>
                  <dd><ContainerArchitecture :platforms="instancePlatforms(record)" show-host /></dd>
                </div>
                <div v-if="record.deployment_plan_kind==='compose_stack'&&deploymentRuntimeStates[record.id]?.kind==='compose'&&deploymentRuntimeStates[record.id]?.name"><dt>Compose 项目</dt><dd>{{ deploymentRuntimeStates[record.id]?.name }}</dd></div>
                <div v-if="deploymentKind(record)==='kubernetes'&&record.namespace"><dt>命名空间</dt><dd>{{ record.namespace }}</dd></div>
                <div v-if="deploymentKind(record)==='kubernetes'&&record.workload_name"><dt>工作负载</dt><dd>{{ record.workload_name }}</dd></div>
                <div v-if="deploymentKind(record)==='kubernetes'"><dt>副本</dt><dd class="meta-replicas" :class="deploymentReplicasTone(record)" :title="deploymentRuntimeErrors[record.id] || ''">{{ deploymentReplicasLabel(record) }}</dd></div>
                <div v-if="usesProjectDocker(record)&&deploymentRuntimeStates[record.id]?.kind!=='docker'"><dt>容器</dt><dd class="meta-replicas" :class="dockerContainerTone(record)">{{ dockerContainerState(record) }}</dd></div>
                <div v-if="!record.shared_read_only&&deploymentKind(record)==='script'"><dt>运行命令</dt><dd>{{ lifecycleScriptAvailable(record,'stop')||lifecycleScriptAvailable(record,'restart')?'已配置':'未配置' }}</dd></div>
                <div v-if="deploymentKind(record)!=='script'&&record.deployment_plan_kind!=='compose_stack'" class="meta-image"><dt>镜像</dt><dd :title="deploymentImageLabel(record)">{{ deploymentImageLabel(record) }}</dd></div>
              </dl>
              <span v-if="record.shared_read_only" class="application-instance-kind">{{ t('applicationCard.sharedReadOnly') }}</span>
              <div v-else class="application-deployment-actions resource-row-actions">
                  <ApplicationWorkloadResources v-if="canReadKubernetesWorkload&&deploymentKind(record)==='kubernetes'"
                    :key="resourceScopeKey()+workloadIdentity(record)" :record="record" :project="planExecutionSelectedProject"
                    :cluster-name="clustersByID.get(record.runtime_id)" :writable="auth.canAny(['kubernetes.workload.update'])"
                    :disabled="Boolean(deploymentRuntimeAction)" @saved="loadDeploymentRuntime(record,true)" />
                  <a-button v-if="canReadKubernetesWorkload&&deploymentKind(record)==='kubernetes'" size="small" :loading="kubernetesLogOpening===record.id" @click="openInstanceLogs(record)"><FileText/>日志</a-button>
                  <SessionAction v-if="deploymentKind(record)==='docker'&&canReadContainerLogs" kind="container-log" :path="deploymentStreamPath(record)" :title="`容器日志：${deploymentContainerName(record)}`" :disabled="dockerRuntimeLoading[record.runtime_id]||!dockerContainerForDeployment(record)" ><a-button v-if="deploymentKind(record)==='docker'&&canReadContainerLogs" size="small" :loading="dockerRuntimeLoading[record.runtime_id]" :disabled="!dockerContainerForDeployment(record)" @click="openDeploymentLogs(record)"><FileText/>{{ t('containerLogs.button') }}</a-button></SessionAction>
                  <SessionAction v-if="deploymentKind(record)==='docker'&&canOpenContainerTerminal&&canReadContainerLogs" kind="terminal" :path="deploymentStreamPath(record,true)" :disabled-reason="dockerTerminalReason(record)" :title="`容器终端：${deploymentContainerName(record)}`" :disabled="dockerRuntimeLoading[record.runtime_id]||!!dockerTerminalReason(record)" ><a-button v-if="deploymentKind(record)==='docker'&&canOpenContainerTerminal&&canReadContainerLogs" size="small" :disabled="dockerRuntimeLoading[record.runtime_id]||!!dockerTerminalReason(record)" :title="dockerTerminalReason(record)" @click="openDeploymentTerminal(record)"><TerminalSquare/>{{ t('applicationCard.terminal') }}</a-button></SessionAction>
                  <a-button v-if="canUpdateDeployments&&deploymentKind(record)==='script'&&deploymentRuntimeStates[record.id]?.kind!=='custom'" size="small" @click="openShellControlConfiguration(record)"><Settings2/>配置命令</a-button>
                  <a-button v-if="record.deployment_plan_kind==='docker'?canComposeContainerControl('stop'):canControlDeployments&&!['compose','compose_stack'].includes(record.deployment_plan_kind||'')&&deploymentRuntimeStates[record.id]?.kind!=='custom'" size="small" danger :loading="deploymentRuntimeAction===runtimeActionKey(record,'stop')" :disabled="Boolean(deploymentRuntimeAction)||!lifecycleScriptAvailable(record,'stop')||(record.deployment_plan_kind==='docker'&&!deploymentRuntimeStates[record.id]?.resource_id)" :title="lifecycleScriptAvailable(record,'stop')?'':deploymentKind(record)==='script'?'请先在该 Shell 部署实例中保存停止命令':'当前服务状态不完整，暂不可操作'" @click="confirmDeploymentRuntimeAction(record,'stop')"><Power/>停止</a-button>
                  <a-button v-if="record.deployment_plan_kind==='docker'?canComposeContainerControl('restart'):canControlDeployments&&!['compose','compose_stack'].includes(record.deployment_plan_kind||'')&&deploymentRuntimeStates[record.id]?.kind!=='custom'" size="small" :loading="deploymentRuntimeAction===runtimeActionKey(record,'restart')" :disabled="Boolean(deploymentRuntimeAction)||!lifecycleScriptAvailable(record,'restart')||(record.deployment_plan_kind==='docker'&&!deploymentRuntimeStates[record.id]?.resource_id)" :title="lifecycleScriptAvailable(record,'restart')?'':deploymentKind(record)==='script'?'请先在该 Shell 部署实例中保存重启命令':'当前服务状态不完整，暂不可操作'" @click="confirmDeploymentRuntimeAction(record,'restart')"><RotateCw/>重启</a-button>
                  <a-button v-if="record.deployment_plan_kind==='docker'&&canComposeContainerControl('recreate')" size="small" :disabled="!deploymentRuntimeStates[record.id]?.resource_id||Boolean(deploymentRuntimeAction)" @click="openComposeContainerControl(record,deploymentRuntimeStates[record.id]?.resource_id||'','recreate')"><RotateCw/>重建</a-button>
                  <a-button v-if="canControlDeployments&&deploymentKind(record)==='kubernetes'" size="small" :disabled="Boolean(deploymentRuntimeAction)" @click="openScaleDialog(record)"><Minus/>扩缩容</a-button>
                  <a-button v-if="canReadDeployments&&canControlDeployments&&supportsImageRollback(record)" size="small" :disabled="Boolean(deploymentRuntimeAction)" @click="openDeploymentRollback(record)"><RotateCw/>{{ deploymentRollbackTitle(record) }}</a-button>
                  <a-button v-if="canControlDeployments&&deploymentKind(record)==='docker'" size="small" danger :loading="deploymentRuntimeAction===runtimeActionKey(record,'remove')" :disabled="Boolean(deploymentRuntimeAction)" @click="confirmDeploymentRuntimeRemoval(record)"><Trash2/>删除实例</a-button>
                </div>
            </div>
<Transition name="deployment-details">
              <div v-if="deploymentDetailsOpen(record)" :id="`application-instance-${record.id}`" class="application-deployment-details">
                <a-alert v-if="deploymentRuntimeErrors[record.id]" type="warning" show-icon :message="deploymentRuntimeErrors[record.id]"/>
                <dl class="application-instance-facts">
                  <div v-if="record.deployment_plan_kind==='compose_stack'&&deploymentRuntimeStates[record.id]?.kind==='compose'&&deploymentRuntimeStates[record.id]?.name"><dt>Compose 项目</dt><dd>{{ deploymentRuntimeStates[record.id]?.name }}</dd></div>
                  <div v-if="deploymentKind(record)!=='script'&&record.deployment_plan_kind!=='compose_stack'"><dt>{{ t('applicationCard.image') }}</dt><dd>{{ deploymentImageLabel(record) }}</dd></div>
                  <div v-if="deploymentKind(record)==='docker'&&dockerContainerState(record)!==currentDeploymentStatus(record).label"><dt>{{ t('applicationCard.containerStatus') }}</dt><dd>{{ dockerContainerState(record) }}</dd></div>
                  <div v-if="deploymentKind(record)==='script'"><dt>停止命令</dt><dd>{{ lifecycleScriptAvailable(record,'stop')?'已配置':'未配置' }}</dd></div>
                  <div v-if="deploymentKind(record)==='script'"><dt>重启命令</dt><dd>{{ lifecycleScriptAvailable(record,'restart')?'已配置':'未配置' }}</dd></div>
                </dl>
                <ComposeRuntimeServices v-if="deploymentRuntimeStates[record.id]?.services?.length" :key="record.id" :services="deploymentRuntimeStates[record.id]?.services || []" :runtimeID="deploymentRuntimeStates[record.id]?.runtime_id" :sourceDeploymentID="record.id" :can-logs="['compose','custom'].includes(deploymentRuntimeStates[record.id]?.kind||'')&&canReadContainerLogs" :can-terminal="['compose','custom'].includes(deploymentRuntimeStates[record.id]?.kind||'')&&canOpenContainerTerminal" :can-restart="canComposeContainerControl('restart')" :can-stop="canComposeContainerControl('stop')" :can-recreate="canComposeContainerControl('recreate')" :opening="Boolean(composeContainerOpening)||Boolean(deploymentRuntimeAction)" @control="(id,action)=>openComposeContainerControl(record,id,action)" @logs="openComposeContainerStream(record,$event,'logs')" @terminal="openComposeContainerStream(record,$event,'terminal')" />
                
              </div>
            </Transition>
          </div>
        </div>
        <p v-else-if="!waiting.length&&!history.length" class="apps-empty-inline">{{ card.countReady?t('applicationCard.noDeployments'):resourceErrors.deployments||resourceErrors['deployment-plans']?'部署实例暂不可用':resourcePending.deployments||resourcePending['deployment-plans']?'正在读取部署实例…':'暂无可查看的部署实例' }}</p>
        <EdoPagination v-if="instances.length>10" :current="instancePage.current" :page-size="instancePage.pageSize" :total="instances.length" @change="changeInstancePage"/>
        <template v-if="canReadDeployments&&resourceReady.deployments">
          <article v-for="item in waiting" :key="item.key" class="application-pending-target">
            <header><strong class="edo-meta">
              {{ item.plan.service_name||item.plan.deployment_target?.workload_name||item.plan.deployment_target?.container_name||item.plan.taskName }}
              <span v-if="item.plan.deployment_target?.namespace" class="edo-tag">{{ item.plan.deployment_target.namespace }}</span>
              <span v-if="item.plan.deployment_target&&targetInfrastructure(item.plan.deployment_target)" class="edo-tag">{{ targetInfrastructure(item.plan.deployment_target) }}</span>
            </strong>
             <span class="apps-status" :class="`tone-${waitingStatus(item.attempt).tone}`"><i aria-hidden="true"/>{{ waitingStatus(item.attempt).label }}</span></header>
            <small v-for="(binding,index) in item.bindings" :key="index" class="edo-meta">
              <span v-if="environmentName(binding.id)" class="edo-tag instance-environment-badge"
                :data-environment="environmentTone(binding.id)">{{ environmentName(binding.id) }}</span>
              {{ item.attempt&&item.attempt.workflow_id===binding.id&&item.attempt.status!=='succeeded'?recordSource(card,item.attempt):binding.name }}
            </small>
            <template v-if="item.attempt?.status==='failed'">
              <span class="target-error">{{ item.attempt.error_message||rollbackT('rollback.failureFallback') }}</span>
              <div class="resource-row-actions">
                <a-button v-if="canControlDeployments&&deploymentKind(item.attempt)==='kubernetes'" size="small" @click="openDeploymentRollback(item.attempt)">{{ rollbackT('rollback.title') }}</a-button>
                <a-button v-if="item.attempt.pipeline_run_id" size="small" @click="openReleasePlanApplicationResources('',card.application.id,item.attempt.pipeline_run_id)">{{ rollbackT('rollback.viewRecords') }}</a-button>
              </div>
            </template>
          </article>
          <DeploymentLocationHistory v-if="history.length" :key="resourceScopeKey()+card.application.id" :scope-key="resourceScopeKey()"
            :rows="history.map(record=>({id:record.id,location:instanceContext(record),source:recordSource(card,record),deployedAt:record.finished_at||record.created_at,removedAt:record.runtime_deleted_at}))"/>
        </template>
        </ApplicationInstanceEnvironments>
        </div>
      </section>

    </template>
  </ResourceDetailDrawer>
  <div v-if="loading&&!applicationCards.length" class="apps-loading"><a-skeleton active :paragraph="{rows:3}"/></div>
  <div v-else-if="!visibleApplicationCards.length" class="apps-empty">
    <Search v-if="applicationCards.length" :size="28"/><Boxes v-else :size="28"/>
    <strong>{{ applicationCards.length?t('applicationWorkspace.noResults'):t('applicationCard.empty') }}</strong>
    <p v-if="!applicationCards.length">{{ t('applicationWorkspace.emptyHint') }}</p>
    <a-button v-if="applicationCards.length" @click="resetApplicationFilters(true)">{{ t('applicationWorkspace.clearFilters') }}</a-button>
  </div>
</div>
<template v-else-if="!createOnly">
<BuildPlanWorkspace
 v-if="props.section==='build-plans'"
 :plans="buildPlans"
 :applications="applications"
 :artifacts="artifacts"
 :registries="registries"
 :selectedID="selectedBuildPlanID"
 :requestedID="typeof route.query.plan === 'string' ? route.query.plan : ''"
 :activeView="buildPlanView"
 :selectedApplicationID="artifactApplicationID"
 :loading="loading"
 :artifactLoading="artifactLoading"
 :artifactUploading="artifactUploading"
 :artifactDownloadingID="artifactDownloadingID"
 :can-read-artifacts="auth.canAny(['artifact.read'])"
 :can-upload-artifacts="auth.canAny(['artifact.create'])"
 :mutationID="resourceMutationID"
 :can-create="auth.canAny([`${sectionPermission}.create`])"
 :can-update="auth.canAny([`${sectionPermission}.update`])"
 :can-delete="auth.canAny([`${sectionPermission}.delete`])"
 @select-plan="selectBuildPlan"
 @select-view="buildPlanView=$event"
 @update:selectedApplicationID="artifactApplicationID=$event"
 @edit="edit"
 @toggle="confirmBuildPlanStatus"
 @remove="confirmDeleteBuildPlan"
 @refresh="refresh"
 @create="create"
 @refresh-artifacts="loadArtifacts"
 @upload="uploadArtifact"
 @download="downloadArtifact"
><template #toolbar-status><ResourceLoadStatus :errors="resourceStatusErrors" :pending="resourceStatusPending" :labels="resourceLabels" @retry="retryResourceReads" /></template></BuildPlanWorkspace>
<div v-else-if="props.section!=='release-plans'" class="resource-section-stack">
 <div class="vben-card resources-list-card">
  <PageToolbar><ResourceLoadStatus :errors="resourceStatusErrors" :pending="resourceStatusPending" :labels="resourceLabels" @retry="retryResourceReads" /><a-button :loading="loading" @click="refresh"><RefreshCw :size="15"/>刷新</a-button><a-button data-kit-id="resource-create" v-if="canCreate" type="primary" @click="create"><Plus :size="15"/>新建</a-button></PageToolbar>
  <ResourceTable :rows="activeRows" :columns="activeColumns" :loading="loading&&!activeRows.length" :active-row-key="activeResourceID">
   <template #cell-sync_status="{value}"><a-tag :color="value==='changed'?'warning':value==='synced'?'success':'default'">{{ value }}</a-tag></template>
   <template #cell-provider="{value}"><a-tag>{{ registryProviderLabel(value as RegistryProvider) }}</a-tag></template>
   <template #cell-endpoint="{row}">{{ registryEndpointLabel(row as Registry) }}</template>
   <template #cell-has_credential="{value}"><a-tag v-if="typeof value==='boolean'" :color="value?'success':'default'">{{ value?'已配置':props.section==='image-registries'?'匿名':'未配置' }}</a-tag><span v-else>—</span></template>
   <template v-if="props.section==='image-registries'" #detail-provider="{value}">{{ typeof value==='string'&&value?registryProviderLabel(value as RegistryProvider):'—' }}</template>
   <template v-if="props.section==='image-registries'" #detail-has_credential="{value}">{{ typeof value==='boolean'?(value?'已配置':'匿名'):'—' }}</template>
   <template #cell-description="{value}"><span :title="String(value||'')">{{ value||'—' }}</span></template>
   <template #cell-timeout_seconds="{value}">{{ value }} 秒</template>
   <template #actions="{row}">
    <a-button v-if="props.section==='image-registries'&&canUpdate" size="small" :disabled="saving||testing" @click="edit(row)">{{ t('planList.edit') }}</a-button>
    <ResourceRowActions v-if="props.section==='repositories'" :more="canUpdate||canDelete" :loading="resourceMutationID===String(row.id)">
     <a-button v-if="canExecute" type="link" :loading="repositoryTestingID===String(row.id)" :disabled="Boolean(repositoryTestingID)&&repositoryTestingID!==String(row.id)" @click="testStoredRepository(row as Repository)">测试</a-button>
     <template #more>
      <a-menu-item v-if="canUpdate" @click="edit(row)">{{ t('applicationCard.configure') }}</a-menu-item>
      <a-menu-item v-if="canUpdate" :disabled="Boolean(resourceMutationID)" @click="confirmResourceStatus(row as Repository)"><Power :size="14"/>{{ t((row as Repository).is_active?'delivery.disable':'delivery.enable') }}</a-menu-item>
      <a-menu-item v-if="canDelete" danger :disabled="Boolean(resourceMutationID)" @click="confirmDeleteRepository(row as Repository)"><Trash2 :size="14" aria-hidden="true"/>{{ t('repositoryActions.delete') }}</a-menu-item>
     </template>
    </ResourceRowActions>
   </template>
  </ResourceTable>
 </div>
</div>
<div v-else-if="releaseView==='runs'" ref="runWorkspace" class="run-workspace vben-card">
  <PageToolbar><ResourceLoadStatus :errors="resourceStatusErrors" :pending="resourceStatusPending" :labels="resourceLabels" @retry="retryResourceReads" /><a-button :loading="loading" @click="refresh"><RefreshCw :size="15"/>刷新</a-button><a-button data-kit-id="run-manual" v-if="props.section==='release-plans'&&releaseView==='runs'&&auth.canAny(['pipeline_run.execute'])&&auth.canAny(['application.read'])" type="primary" :disabled="saving" @click="openManualPicker">{{ t('manualRun.execute') }}</a-button></PageToolbar>
  <div v-if="runScopeActive" class="run-scope-bar">
    <span class="edo-meta" role="group" aria-label="仅显示所选范围">
      <span v-if="runScopeApplicationName" class="edo-tag"><Boxes :size="13" role="img" aria-label="应用"/>{{ runScopeApplicationName }}</span>
      <span v-if="runScopeWorkflowName" class="edo-tag"><Workflow :size="13" role="img" aria-label="流水线"/>{{ runScopeWorkflowName }}</span>
    </span>
    <a-button type="link" size="small" @click="clearRunScope">查看全部记录</a-button>
  </div>
  <div class="run-filter-toolbar" data-kit-id="run-filters">
    <label>状态<a-select :value="runFilters.status" aria-label="运行状态" :options="[{value:'',label:'全部状态'},{value:'succeeded',label:'成功'},{value:'failed',label:'失败'}]" @change="(value: unknown)=>changeRunFilters({status:value as PipelineRunFilters['status']})" /></label>
    <label>时间<a-range-picker :value="runDateRange" value-format="YYYY-MM-DD" :placeholder="['开始日期','结束日期']" aria-label="运行时间范围" @change="changeRunDates" /></label>
    <label>排序<a-select :value="runFilters.order" aria-label="运行记录排序" :options="[{value:'desc',label:'最新在前'},{value:'asc',label:'最早在前'}]" @change="(value: unknown)=>changeRunFilters({order:value as PipelineRunFilters['order']})" /></label>
    <a-button @click="resetRunFilters">重置</a-button>
  </div>
  <header class="run-list-heading"><span>共 {{ runTotal }} 条流水线记录<a-tag v-if="activeRunCount" color="processing">{{ activeRunCount }} 个进行中</a-tag></span><small class="resource-secondary">同次发布归为一组</small></header>
  <a-table
    class="run-table resource-list-table"
    row-key="id"
    table-layout="fixed"
    :columns="runColumns"
    :data-source="runListEntries"
    :loading="(runListLoading||loading)&&!runs.length"
    :pagination="false"
    :scroll="{x:1580}"
    :row-class-name="runListRowClass"
  >
    <template #emptyText><a-empty :description="runFilters.status||runFilters.from||runFilters.to?'没有符合条件的运行记录':runScopeActive?'这条流水线还没有运行记录':'还没有流水线运行'"/></template>
    <template #bodyCell="{column,record}">
      <ResourceRowActions v-if="column.key==='actions'" :more="false">
        <a-button size="small" @click="expandRunListEntry(true,record)">详情</a-button>
        <SessionAction v-if="!record.executionGroup" kind="pipeline-log" :runID="record.id" :title="`流水线日志：${applicationName(record)}`" ><a-button v-if="!record.executionGroup" size="small" @click="openLogs(record)">日志</a-button></SessionAction>
        <a-button v-if="canRetryRun(record)" size="small" type="primary" :loading="retryRunID===record.id&&(retryLoading||retrySubmitting)" :disabled="retryLoading||retrySubmitting" @click="openRetry(record)">重新执行</a-button>
      </ResourceRowActions>
      <template v-else-if="record.executionGroup">
        <template v-if="column.key==='release_plan'"><button type="button" class="run-resource-link" :title="runEntryPlanName(record)" @click.stop="openReleasePlanFromRun(record.runs[0])">{{ runEntryPlanName(record) }}</button><span class="run-cell-secondary">发布计划执行</span></template>
        <template v-else-if="column.key==='application'"><button class="resource-name" @click="expandRunListEntry(true,record)">{{ executionApplicationCount(record) }} 个应用</button><span class="run-cell-secondary">查看本次发布</span></template>
        <template v-else-if="column.key==='workflow'"><strong class="run-cell-title">{{ record.runs.length }} 条流水线记录</strong><span class="run-cell-secondary">各应用独立执行</span></template>
        <template v-else-if="column.key==='version'"><span class="run-cell-muted">各应用使用各自的代码版本或制品</span></template>
        <template v-else-if="column.key==='status'"><span class="run-group-counts"><span v-for="count in executionRunCounts(record).split('、')" :key="count">{{ count }}</span></span></template>
        <template v-else-if="column.key==='progress'"><span class="run-cell-muted">展开查看各应用总耗时和阶段</span></template>
        <template v-else-if="column.key==='created_at'"><time class="run-cell-time" :datetime="record.created_at">{{ formatRunTime(record.created_at) }}</time><span class="run-cell-secondary">最近运行</span></template>
      </template>
      <template v-else-if="column.key==='release_plan'">
        <button v-if="record.release_plan_id" type="button" class="run-resource-link" :title="runReleasePlanName(record)" @click.stop="openReleasePlanFromRun(record)">{{ runReleasePlanName(record) }}</button>
        <span v-else class="run-cell-muted">未关联发布计划</span>
      </template>
      <template v-else-if="column.key==='application'">
        <button type="button" class="run-resource-link" :disabled="!record.application_id" :title="applicationName(record)" @click.stop="openApplicationFromRun(record)">{{ applicationName(record) }}</button>
      </template>
      <template v-else-if="column.key==='workflow'">
        <button type="button" class="run-resource-link run-workflow-link" :disabled="!record.application_id||!record.workflow_id" :title="runWorkflowName(record)" @click.stop="openApplicationWorkflow(record.application_id||'',record.workflow_id||'')">{{ runWorkflowName(record) }}</button>
      </template>
      <template v-else-if="column.key==='version'">
        <button class="resource-name" :title="record.commit_message" @click="expandRunListEntry(true,record)">{{ record.commit_message||'未记录提交说明' }}</button>
        <span class="run-cell-secondary" :title="runReferenceLabel(record)">{{ runReferenceLabel(record) }}</span>
      </template>
      <template v-else-if="column.key==='status'">
        <a-tag :color="runStatusColor(record.status)">{{ runStatusLabel(record.status,record.stage) }}</a-tag>
        <span class="run-cell-secondary" :title="record.current_node_name||record.current_node_id">{{ record.current_node_name||record.current_node_id||'尚未开始' }}</span>
      </template>
      <template v-else-if="column.key==='created_at'">
        <time class="run-cell-time" :datetime="record.created_at">{{ formatRunTime(record.created_at) }}</time>
        <span class="run-cell-secondary">{{ formatRunRelativeTime(record.created_at) }}</span>
      </template>
      <PipelineRunProgress v-else-if="column.key==='progress'" :run="record"/>
    </template>
  </a-table>
  <EdoPagination :current="runFilters.page" :page-size="runFilters.pageSize" :total="runTotal" @change="changeRunPage" />
  <ResourceDetailDrawer v-model:open="runDrawerOpen" :title="runDrawerEntry ? (isRunExecutionGroup(runDrawerEntry) ? runEntryPlanName(runDrawerEntry) : applicationName(runDrawerEntry)) : '运行详情'">
    <a-alert v-if="executionDrawerError" type="error" show-icon :message="executionDrawerError" />
    <a-spin v-if="executionDrawerLoading" />
    <template v-for="record in runDrawerEntry ? [runDrawerEntry] : []" :key="record.id">
      <div :id="`run-entry-${record.id}`" :class="{'run-execution-detail':record.executionGroup}">
        <header v-if="isRunExecutionGroup(record)" class="run-group-caption"><span><Layers3 :size="15"/>本次发布的应用</span><small :title="record.release_plan_execution_id">执行编号：{{ record.release_plan_execution_id.slice(0,8) }}；已加载 {{ record.runs.length }} 条运行记录</small></header>
        <article v-for="run in runEntryRecords(record)" :key="run.id" :class="{'run-group-item':record.executionGroup,'is-open':record.executionGroup&&expandedRunIDs.includes(run.id)}">
          <div v-if="record.executionGroup" class="run-group-row" :class="{'is-current':selectedRunID===run.id}" :data-row-key="run.id" @click="expandPipelineRun(!expandedRunIDs.includes(run.id),run)">
            <button type="button" class="run-row-toggle" :aria-expanded="expandedRunIDs.includes(run.id)" :aria-controls="`run-detail-${run.id}`" :aria-label="expandedRunIDs.includes(run.id)?'收起运行详情':'展开运行详情'" @click.stop="expandPipelineRun(!expandedRunIDs.includes(run.id),run)"><ChevronRight :size="15" :class="{expanded:expandedRunIDs.includes(run.id)}"/></button>
            <div><small>应用</small><button type="button" class="run-resource-link" :title="applicationName(run)" @click.stop="openApplicationFromRun(run)">{{ applicationName(run) }}</button></div>
            <div><small>流水线</small><button type="button" class="run-resource-link" :disabled="!run.workflow_id" :title="runWorkflowName(run)" @click.stop="openApplicationWorkflow(run.application_id,run.workflow_id||'')">{{ runWorkflowName(run) }}</button></div>
            <div><strong class="run-cell-title" :title="run.commit_message||'未记录提交说明'">{{ run.commit_message||'未记录提交说明' }}</strong><span class="run-cell-secondary" :title="runReferenceLabel(run)">{{ runReferenceLabel(run) }}</span></div>
            <div><a-tag :color="runStatusColor(run.status)">{{ runStatusLabel(run.status,run.stage) }}</a-tag><span class="run-cell-secondary">{{ run.current_node_name||run.current_node_id||'尚未开始' }}</span></div>
            <div><time class="run-cell-time" :datetime="run.created_at">{{ formatRunTime(run.created_at) }}</time><span class="run-cell-secondary">{{ formatRunRelativeTime(run.created_at) }}</span><PipelineRunProgress :run="run"/></div>
          </div>
          <section v-if="expandedRunIDs.includes(run.id)" :id="`run-detail-${run.id}`" class="run-detail" :class="{'is-current':selectedRunID===run.id}" :aria-label="`运行详情：${formatRunTime(run.created_at)}`">
            <header class="run-detail-heading">
              <div class="run-detail-identity"><span class="run-detail-label">{{ selectedRunID===run.id?'当前查看':'运行详情' }}</span><time :datetime="run.created_at">{{ formatRunTime(run.created_at) }}</time><span class="run-detail-version">{{ runReferenceLabel(run) }}</span></div>
              <a-button size="small" @click="runDrawerOpen=false">关闭详情</a-button>
            </header>
            <PipelineTaskHistory :key="run.id" :run-id="run.id" :updated-at="run.updated_at" :graph="run.execution_graph" :current-node-id="run.current_node_id" :status="run.status" :stage="run.stage" :trigger-run="run" @task-logs="openTaskLogs(run,$event)"/>
            <dl class="run-facts">
              <div><dt>发布应用</dt><dd>{{ applicationName(run) }}</dd></div>
              <div><dt>应用流水线</dt><dd>{{ runWorkflowName(run) }}</dd></div>
              <div><dt>发布计划</dt><dd>{{ run.release_plan_id ? runReleasePlanName(run) : '未关联发布计划' }}</dd></div>
              <div><dt>当前任务</dt><dd>{{ run.current_node_name||run.current_node_id||'尚未开始' }}</dd></div>
              <div><dt>状态说明</dt><dd :title="run.message||runStatusLabel(run.status,run.stage)">{{ run.message||runStatusLabel(run.status,run.stage) }}</dd></div>
              <div><dt>运行编号</dt><dd :title="run.id">{{ run.id }}</dd></div>
            </dl>
            <a-alert v-if="canReadDeployments&&runDeploymentErrors[run.id]" type="error" show-icon :message="rollbackT('rollback.recordsReadFailed')" :description="runDeploymentErrors[run.id]">
              <template #action><a-button size="small" :loading="runDeploymentLoading[run.id]" @click="loadRunDeploymentRecords(run.id)">{{ rollbackT('rollback.retryRecords') }}</a-button></template>
            </a-alert>
            <footer class="run-actions">
              <SessionAction kind="pipeline-log" :runID="run.id" :title="`流水线日志：${applicationName(run)}`" ><a-button @click="openLogs(run)">查看实时日志</a-button></SessionAction>
              <a-button v-if="canStopRun(run)&&auth.canAny(['pipeline_run.execute'])" danger :loading="stoppingRunID===run.id||run.stage==='stopping'" :disabled="!!stoppingRunID||run.stage==='stopping'" @click="confirmStopRun(run)">{{ t(run.stage==='stopping'?'pipelineStop.stopping':'pipelineStop.confirm') }}</a-button>
              <a-button v-if="canRetryRun(run)" type="primary" :loading="retryRunID===run.id&&(retryLoading||retrySubmitting)" :disabled="retryLoading||retrySubmitting" @click="openRetry(run)">重新执行</a-button>
              <a-button v-if="runHasDeployments(run.id)" @click="openReleasePlanApplicationResources('',run.application_id,run.id)">{{ rollbackT('rollback.recordsAndRollback') }}</a-button>
              <span v-else-if="canReadDeployments&&runDeploymentLoading[run.id]" class="resource-secondary">{{ rollbackT('rollback.recordsLoading') }}</span>
              <div v-if="run.status==='awaiting_approval'" class="resource-secondary" role="status">
                <span v-if="currentRunApproval(run)" class="edo-meta">
                  <span class="edo-tag">已审核 {{ currentRunApproval(run)!.approved_count }} / {{ currentRunApproval(run)!.required_approvals }} 人</span>
                  <span v-if="currentRunApproval(run)!.reason">{{ currentRunApproval(run)!.reason }}</span>
                </span>
                <span v-else-if="runApprovalLoading[run.id]">正在检查审核状态</span>
                <span v-else>{{ runApprovalErrors[run.id] || '等待最新审核状态' }} <a-button size="small" type="link" @click="loadRunApproval(run.id)">重新检查</a-button></span>
              </div>
              <template v-if="run.status==='awaiting_approval'&&auth.canAny(['deployment.review'])">
                <a-button v-if="currentRunApproval(run)?.can_approve" danger :loading="approvingRunID===run.id&&reviewAction==='reject'" :disabled="!canApproveRun(run)" @click="confirmRejectRun(run)">{{ t('pipelineReview.reject') }}</a-button>
                <a-button type="primary" :loading="approvingRunID===run.id&&reviewAction==='approve'||runApprovalLoading[run.id]&&!approvingRunID" :disabled="!canApproveRun(run)" @click="approveRun(run)">{{ currentRunApproval(run)?.approved_by_me?'已审核':'通过审核' }}</a-button>
              </template>
              <a-button v-if="run.stage==='manual'&&auth.canAny(['pipeline_run.execute'])" type="primary" @click="action(`/pipeline-runs/${run.id}/advance`)">放行并继续</a-button>
            </footer>
          </section>
        </article>
      </div>
    </template>
  </ResourceDetailDrawer>
</div>
<ReleasePlanWorkspace
 v-else
 ref="releasePlanWorkspace"
 :plans="releasePlans"
 :applications="applications"
 :pipeline-runs="runs"
 :loading="loading"
 @refresh="refresh"
 :can-create="auth.canAny([`${sectionPermission}.create`])"
 :can-update="auth.canAny([`${sectionPermission}.update`])"
 :can-delete="auth.canAny([`${sectionPermission}.delete`])"
 :can-execute="auth.canAny([`${sectionPermission}.execute`])"
 :can-read-deployments="canReadDeployments"
 :activePlanID="activeReleasePlanID"
 :runnable-counts="releasePlanRunnableCounts"
 :runnable-application-ids="releasePlanRunnableApplicationIDs"
 :executing-plan-ids="executingReleasePlanIDs"
 :relative-now="relativeTimeNow"
 :mutatingPlanID="releasePlanMutationID"
 @create="create"
 @execute="openReleasePlan"
 @execute-application="openReleasePlanApplication"
 @edit="openReleasePlanEditor"
 @add-application="openReleaseGroupApplicationPicker"
 @toggle="toggleReleasePlan"
 @remove="removeReleasePlan"
 @remove-application="removeReleaseGroupApplication"
 @open-application-run="openReleasePlanApplicationRun"
 @open-application-resources="openReleasePlanApplicationResources"
><template #toolbar-status><ResourceLoadStatus :errors="resourceStatusErrors" :pending="resourceStatusPending" :labels="resourceLabels" @retry="retryResourceReads" /></template></ReleasePlanWorkspace>

</template>
<a-drawer :open="formOpen" :title="formSection==='image-registries' ? t(editingID?'registryEdit.title':'resourceCreate.image-registries') : creatingApplicationRepository?t('applicationForm.createRepository'):createOnly?t('resourceCreate.'+props.section):props.section==='applications'?(editingID?'编辑应用':'创建应用'):(editingID?'编辑配置':'新建配置')" width="min(700px, 100vw)" :closable="!saving&&!testing" :mask-closable="!saving&&!testing" :keyboard="!saving&&!testing" @close="closeForm"><a-form layout="vertical">
<template v-if="formSection==='applications'">
 <section class="application-form-section" data-kit-id="application-info">
  <header><strong>应用信息</strong></header>
  <div class="form-grid">
   <a-form-item label="应用名称" required><a-input v-model:value="appForm.name" :maxlength="128" placeholder="例如 order_service"/><small class="field-hint">应用名同时作为镜像仓库名；以小写英文字母开头，仅使用小写英文字母和单个下划线。</small></a-form-item>
   <a-form-item label="说明"><a-input v-model:value="appForm.description"/></a-form-item>
   <a-form-item class="span2" label="代码仓库" required>
    <div class="resource-picker">
     <a-select v-model:value="appForm.repository_id" show-search option-filter-prop="label" :options="repositoryOptions">
      <template #option="{label,details}"><span class="resource-option"><strong>{{ label }}</strong><small v-for="detail in details" :key="detail">{{ detail }}</small></span></template>
     </a-select>
     <a-button v-if="auth.canAny(['repository.create'])" class="resource-create" :aria-label="t('applicationForm.createRepository')" :title="t('applicationForm.createRepository')" @click="createApplicationRepository"><Plus :size="16"/></a-button>
    </div>
   </a-form-item>
  </div>
 </section>
 <section class="application-form-section application-workflow-association" data-kit-id="application-workflows" :aria-label="editingID?'已关联流水线':'关联流水线'">
  <header>
   <div><strong class="workflow-association-heading">{{ editingID?'已关联流水线':'关联流水线' }}<span v-if="editingID&&editingApplication?.workflows" class="workflow-association-count">{{editingApplication.workflows.length}} 条</span></strong></div>
   <a-button v-if="editingID&&!workflowPickerOpen&&!selectedWorkflowTemplateID&&auth.canAny(['workflow.read'])&&auth.canAny(['workflow.create'])" type="link" size="small" :disabled="saving||testing" @click="openWorkflowPicker"><Plus :size="15"/>添加流水线</a-button>
  </header>
  <template v-if="editingID">
   <div v-if="editingApplication?.workflows?.length" class="workflow-association-list">
    <div v-for="workflow in editingApplication.workflows" :key="workflow.id" class="workflow-association-item">
     <span class="workflow-association-icon"><Workflow/></span>
     <span class="workflow-association-copy"><strong>{{ workflowDisplayName(workflow) }}</strong></span>
     <span class="workflow-association-actions">
      <a-tag :color="workflow.is_active?'green':'default'">{{ workflow.is_active?'已启用':'未启用' }}</a-tag>
      <a-button v-if="auth.canAny(['workflow.update'])" size="small" @click="editApplicationWorkflow(editingID,workflow.id)">编辑</a-button>
      <a-button v-if="auth.canAny(['workflow.delete'])" size="small" danger :loading="workflowRemovalID===workflow.id" :disabled="Boolean(workflowRemovalID)&&workflowRemovalID!==workflow.id" @click="removeApplicationWorkflow(workflow)"><Trash2/>{{ workflow.workflow_template_id?'解除':'删除' }}</a-button>
     </span>
    </div>
   </div>
   <div v-else-if="editingApplication?.workflows" class="workflow-association-empty">尚未关联流水线</div>
   <a-alert v-else type="warning" show-icon message="流水线信息暂不可用，请刷新后重试"/>
  </template>
  <div v-if="!editingID||workflowPickerOpen||selectedWorkflowTemplateID" :class="{'workflow-association-add':editingID}">
   <header v-if="editingID"><strong>添加流水线</strong><a-tag v-if="selectedWorkflowTemplateID" color="processing">待保存</a-tag><a-button type="text" size="small" :disabled="saving||testing" @click="cancelWorkflowPicker">取消添加</a-button></header>
   <a-form-item :label="editingID?'选择要添加的流水线':'选择流水线'">
    <div class="resource-picker">
     <a-select v-model:value="applicationWorkflowChoice" allow-clear show-search option-filter-prop="label"
      :disabled="saving||testing||Boolean(editingID&&!workflowChoices.length)"
      :placeholder="!editingID?'不选择则在保存应用后配置发布流程。':workflowChoices.length?'选择已启用的流水线':'没有可添加的已启用流水线'" :options="workflowChoices"/>
     <a-button v-if="canDraftWorkflow" class="resource-create" :aria-label="t('applicationCard.createWorkflow')" :title="t('applicationCard.createWorkflow')"
      :disabled="saving||testing" @click="workflowDraftOpen=true"><Plus :size="16" aria-hidden="true"/></a-button>
    </div>
   </a-form-item>
  </div>
 </section>
 <section class="application-form-section">
  <header><strong>代码检查</strong><small>分支、PR/MR、Tag 和手动启动规则在流水线的代码源中配置。</small></header>
  <div class="form-grid">
   <a-form-item label="检查间隔"><a-select v-model:value="appForm.poll_interval_seconds" :options="[3,5,10,60].map(value=>({value,label:`${value} 秒`}))"/></a-form-item>
  </div>
 </section>
</template>
<template v-if="formSection==='repositories'">
 <div class="form-grid">
  <a-form-item label="名称" required><a-input v-model:value="repoForm.name"/></a-form-item>
  <a-form-item label="平台" :validate-status="suggestedRepositoryPlatform?'warning':undefined">
   <a-select v-model:value="repoForm.provider" :options="repositoryPlatforms"/>
   <template v-if="suggestedRepositoryPlatform" #help>
    {{ suggestedRepositoryPlatform.host }}
    <a-button type="link" size="small" :disabled="saving||testing" @click="useSuggestedRepositoryPlatform">{{ t('repositoryForm.switchProvider',{provider:suggestedRepositoryPlatform.label}) }}</a-button>
   </template>
  </a-form-item>
  <a-form-item class="span2" label="Git 地址" required :help="repositoryAuthError||undefined" :validate-status="repositoryAuthError?'error':undefined">
   <a-input v-model:value="repoForm.clone_url" @change="repositoryAddressChanged"/>
  </a-form-item>
  <a-form-item v-if="repositoryUsesHTTP" class="span2">
   <a-checkbox v-model:checked="repoForm.allow_insecure_http">{{ t('repositoryForm.allowHttp') }}</a-checkbox>
   <small class="field-hint">{{ t('repositoryForm.httpWarning') }}</small>
  </a-form-item>
  <a-form-item label="默认分支"><a-input v-model:value="repoForm.default_branch"/></a-form-item>
  <a-form-item :label="t('repositoryForm.gitAuthentication')"><a-select v-model:value="repoForm.auth_type" :options="[{value:'none',label:'无需认证'},{value:'token',label:'访问令牌'},{value:'ssh_key',label:'SSH 私钥'}]"/></a-form-item>
  <a-form-item v-if="repoForm.auth_type!=='none'" class="span2" :label="t('repositoryForm.gitCredential')">
   <div class="resource-picker">
    <a-select v-model:value="repoForm.credential_id" show-search option-filter-prop="search" :options="cloneCredentialOptions">
     <template #option="{label,scope,details}">
      <span class="resource-option">
       <span class="edo-meta"><strong>{{ label }}</strong><span class="edo-tag">{{ scope }}</span></span>
       <small v-for="detail in details" :key="detail">{{ detail }}</small>
      </span>
     </template>
     <template #optionLabel="item">
      <span class="edo-meta">{{ item?.label || repoForm.credential_id }}<span v-if="item?.scope" class="edo-tag">{{item.scope}}</span></span>
     </template>
    </a-select>
    <a-button v-if="auth.canAny(['credential.create'])" class="resource-create" :aria-label="t('gitCredential.create')" :title="t('gitCredential.create')" @click="createRepositoryCredential('git')"><Plus :size="16"/></a-button>
   </div>
   <small>{{ t('repositoryForm.gitCredentialHint') }}</small>
  </a-form-item>
  <a-form-item v-if="repoForm.provider!=='generic'" class="span2" :label="t('repositoryForm.apiToken')">
   <div class="resource-picker">
    <a-select v-model:value="repoForm.api_credential_id" allow-clear show-search option-filter-prop="search" :placeholder="t(repoForm.auth_type==='token'?'repositoryForm.apiReusePlaceholder':'repositoryForm.apiTokenPlaceholder')" :options="apiCredentialOptions">
     <template #option="{label,scope,details}">
      <span class="resource-option">
       <span class="edo-meta"><strong>{{ label }}</strong><span class="edo-tag">{{ scope }}</span></span>
       <small v-for="detail in details" :key="detail">{{ detail }}</small>
      </span>
     </template>
     <template #optionLabel="item">
      <span class="edo-meta">{{ item?.label || repoForm.api_credential_id }}<span v-if="item?.scope" class="edo-tag">{{item.scope}}</span></span>
     </template>
    </a-select>
    <a-button v-if="auth.canAny(['credential.create'])" class="resource-create" :aria-label="t('repositoryForm.createApiToken')" :title="t('repositoryForm.createApiToken')" @click="createRepositoryCredential('api')"><Plus :size="16"/></a-button>
   </div>
   <small>{{ t(repoForm.auth_type==='token'?'repositoryForm.apiReuseHint':'repositoryForm.apiTokenHint') }}</small>
  </a-form-item>
 </div>
</template>
<template v-if="props.section==='build-plans'">
 <a-form-item label="名称" required :validate-status="buildForm.name&&buildPlanNameError?'error':undefined" :help="buildForm.name&&buildPlanNameError||undefined">
  <a-input v-model:value="buildForm.name" placeholder="例如 API 服务构建" :aria-invalid="Boolean(buildForm.name&&buildPlanNameError)"/>
 </a-form-item>
 <BuildPlanFields :plan="buildForm as PipelineBuildPlan" :disabled="saving" :registries="buildRegistryOptions" v-model:save-artifact="buildSaveArtifact" v-model:build-args-text="buildArgsText" v-model:environment-text="buildEnvironmentText" :edit-permission="editingID?'build_plan.update':'build_plan.create'" @change="Object.assign(buildForm,$event)" @registry-created="newBuildRegistries.push($event)"/>
 <a-form-item label="说明"><a-input v-model:value="buildForm.description" placeholder="说明适用应用或制品用途"/></a-form-item>
</template>
<template v-if="props.section==='image-registries'">
 <div class="form-grid">
  <a-form-item label="名称" required><a-input v-model:value="registryForm.name"/></a-form-item>
  <a-form-item label="类型" required><a-select v-model:value="registryForm.provider" :options="[{value:'generic',label:'通用 Registry（阿里云 ACR 等）'},{value:'harbor',label:'Harbor'},{value:'docker_hub',label:'Docker Hub（官方）'}]"/></a-form-item>
  <a-alert v-if="dockerHubRegistry" class="span2" type="info" show-icon message="Docker Hub 使用系统固定地址" description="固定使用 docker.io，无需填写仓库地址；命名空间请填写 Docker Hub 用户名或组织名。"/>
  <a-form-item v-else class="span2" label="地址" required><a-input v-model:value="registryForm.endpoint" placeholder="例如 https://registry.cn-shenzhen.aliyuncs.com"/><small class="field-hint">填写 OCI Registry 服务地址，不要填写具体镜像仓库或镜像名称。</small></a-form-item>
  <a-form-item label="命名空间" required><a-input v-model:value="registryForm.namespace" :placeholder="dockerHubRegistry?'用户名或组织名':'例如 linabellbiu'"/></a-form-item>
  <a-form-item label="用户名"><a-input v-model:value="registryForm.username"/></a-form-item>
  <a-form-item class="span2" label="密码或 Token" :required="registryCredentialRequired" :validate-status="missingRegistryCredential?'error':undefined" :help="missingRegistryCredential?t('registryEdit.credentialRequired'):undefined">
   <a-input-password v-model:value="registryForm.credential" autocomplete="new-password" :placeholder="originalRegistry?.has_credential&&!registryCredentialRequired?t('registryEdit.keepCredential'):undefined"/>
  </a-form-item>
  <a-checkbox v-if="!dockerHubRegistry" v-model:checked="registryForm.allow_insecure_http">允许 HTTP（仅可信内网）</a-checkbox>
 </div>
 <a-alert v-if="registryTested" type="success" show-icon message="镜像仓库登录测试成功"/>
</template>
</a-form>
<template #footer>
 <div class="drawer-actions">
  <a-button :disabled="saving||testing" @click="closeForm">{{ creatingApplicationRepository?t('applicationForm.backToApplication'):'取消' }}</a-button>
  <a-button v-if="formSection==='repositories'&&auth.canAny(['repository.execute'])" :loading="testing" :disabled="saving||!!repositoryAuthError" @click="testRepository">测试连接</a-button>
  <a-button v-if="formSection==='image-registries'&&canExecute" :loading="testing" :disabled="saving||missingRegistryCredential" @click="testRegistry">测试登录</a-button>
  <a-button v-if="canSaveCurrent" type="primary" :loading="saving" :disabled="testing||missingRegistryCredential||(formSection==='repositories'&&!!repositoryAuthError)" @click="save">保存</a-button>
 </div>
</template>
</a-drawer>
<ApplicationTemplateMarket v-if="workflowDraftOpen&&canDraftWorkflow" for-application-form :applications="[]" :templates="[]" :can-configure="false"
 @close="workflowDraftOpen=false" @draft="stageApplicationWorkflow"/>
<GitCredentialDrawer v-model:open="credentialCreation.open" :provider="credentialCreation.provider" :auth-type="credentialCreation.authType" lock-context @saved="repositoryCredentialSaved"/>
<template v-if="!createOnly">
<ApplicationTemplateMarket v-if="templateMarketOpen&&canUseMarket&&section==='applications'" :application-id="deliveryApplicationID" :applications="applications" :templates="workflowTemplates" :templates-pending="resourcePending['workflow-templates']" :templates-error="resourceErrors['workflow-templates']" :can-configure="canConfigureDelivery" @retry="retryResourceReads(['workflow-templates'])" @close="templateMarketOpen=false" @application-created="resourceReaders.applications()" @configure="configureDelivery" @created="deliveryCreated"/>
<DeliveryWorkflowDrawer v-model:open="deliveryOpen" :application-id="deliveryApplicationID" :application-name="applications.find(item=>item.id===deliveryApplicationID)?.name" :initial-name="deliveryWorkflowName" :initial-kind="typeof route.query.delivery_kind==='string'?route.query.delivery_kind as DeliveryKind:undefined" :initial-cluster="typeof route.query.cluster==='string'?route.query.cluster:undefined" :initial-namespace="typeof route.query.namespace==='string'?route.query.namespace:undefined" :initial-workload="typeof route.query.workload==='string'?route.query.workload:undefined" :initial-container="typeof route.query.container==='string'?route.query.container:undefined" @created="deliveryCreated"/>
<DeploymentRollbackModal v-model:open="rollbackDialog.open" :sourceID="rollbackDialog.sourceID" :records="deployments" :canExecute="canReadDeployments&&canControlDeployments" @accepted="acceptRollbackRecord" @completed="completeRollbackRecord"/>
<a-modal v-model:open="manualPicker.open" :title="t('manualRun.title')" :confirm-loading="saving" :ok-button-props="{disabled:!manualPicker.applicationID||!manualPicker.workflowID}" :ok-text="t('manualRun.chooseVersion')" @ok="continueManualPicker" @cancel="resetManualFlow">
 <a-form layout="vertical">
  <a-form-item :label="t('manualRun.application')" required><a-select :value="manualPicker.applicationID||undefined" show-search option-filter-prop="label" :options="manualApplicationOptions" @change="changeManualApplication"/></a-form-item>
  <a-form-item :label="t('applicationCard.workflow')" required><a-select v-model:value="manualPicker.workflowID" :disabled="!manualPicker.applicationID" show-search option-filter-prop="label" :options="manualWorkflowOptions"/></a-form-item>
  <a-alert v-if="!manualApplicationOptions.length" type="info" show-icon :message="t('manualRun.noApplication')"/>
 </a-form>
</a-modal>
<a-modal v-model:open="commitOpen" :title="t('manualRun.versionTitle')" :confirm-loading="saving" :ok-button-props="{disabled:!selectedSource||(manualExecutionMode==='code'?!selectedRef:!selectedArtifactID)}" :ok-text="t('manualRun.confirm')" @ok="executeCommit" @cancel="resetManualFlow">
 <a-form layout="vertical">
  <a-form-item :label="t('manualRun.title')"><strong>{{ applications.find(item=>item.id===manualApplicationID)?.name }} / {{ workflowDisplayName(applications.find(item=>item.id===manualApplicationID)?.workflows?.find(item=>item.id===manualWorkflowID)) }}</strong></a-form-item>
  <a-alert v-if="manualPermissionWarnings.length" class="manual-release-note" type="warning" show-icon :message="manualPermissionWarnings.join(' ')"/>
  <a-alert class="manual-release-note" type="info" show-icon :message="manualExecutionMode==='artifact'?t('manualRun.artifactHint'):t('manualRun.executionHint')"/>
  <a-form-item v-if="manualSources.length" :label="t('manualRun.source')">
   <a-select v-model:value="selectedSource" :options="manualSourceOptions">
    <template #option="{label,details}"><span class="resource-option"><strong>{{ label }}</strong><small v-for="detail in details" :key="detail">{{ detail }}</small></span></template>
   </a-select>
  </a-form-item>
  <a-form-item label="执行内容"><a-radio-group v-model:value="manualExecutionMode" button-style="solid"><a-radio-button value="code" :disabled="!commitOptions.length">代码版本</a-radio-button><a-radio-button value="artifact" :disabled="!manualArtifacts.length">已有制品</a-radio-button></a-radio-group></a-form-item>
  <a-alert v-if="manualReferenceError&&manualExecutionMode==='artifact'" class="manual-release-note" type="warning" show-icon :message="manualReferenceError"/>
  <a-form-item v-if="manualExecutionMode==='code'" :label="t('manualRun.ref')">
   <a-select v-model:value="selectedRef">
    <a-select-opt-group :label="t('manualRun.branch')"><a-select-option v-for="item in commitOptions.filter(item=>item.kind==='branch')" :key="item.ref" :value="item.ref" :label="item.name"><span class="resource-option"><strong>{{ item.name }}</strong><small>类型：分支；提交：{{ item.sha.slice(0,8) }}</small></span></a-select-option></a-select-opt-group>
    <a-select-opt-group :label="t('manualRun.tag')"><a-select-option v-for="item in commitOptions.filter(item=>item.kind==='tag')" :key="item.ref" :value="item.ref" :label="item.name"><span class="resource-option"><strong>{{ item.name }}</strong><small>类型：Tag；提交：{{ item.sha.slice(0,8) }}</small></span></a-select-option></a-select-opt-group>
   </a-select>
  </a-form-item>
  <a-form-item v-else label="历史制品"><a-select v-model:value="selectedArtifactID" show-search option-filter-prop="label" placeholder="选择之前构建或手工上传的可用制品" :options="manualArtifactOptions"><template #option="{label,details}"><span class="resource-option"><strong>{{ label }}</strong><small v-for="detail in details" :key="detail">{{ detail }}</small></span></template></a-select></a-form-item>
 </a-form>
</a-modal>
<a-modal :open="retryOpen" title="重新执行流水线" :confirm-loading="retrySubmitting" :cancel-button-props="{disabled:retrySubmitting}" :mask-closable="!retrySubmitting" :keyboard="!retrySubmitting" :ok-button-props="{disabled:retryLoading||!retryOptions||(retryMode==='artifact'&&(!retryOptions.build_nodes.length||retryOptions.build_nodes.some(group=>!retryArtifactChoices[group.node_id])))}" ok-text="确认执行" @ok="executeRetry" @cancel="resetRetry">
 <a-spin :spinning="retryLoading">
  <a-form v-if="retryOptions" layout="vertical">
   <a-form-item label="固定代码版本"><a-input :value="formatGitReference({ref:retryOptions.ref,sha:retryOptions.commit_sha})" readonly/><div v-if="retryOptions.commit_message" v-copy-full-text class="retry-commit" :title="retryOptions.commit_message">{{ retryOptions.commit_message }}</div></a-form-item>
   <a-form-item label="执行方式"><a-radio-group v-model:value="retryMode" button-style="solid"><a-radio-button value="rebuild">按固定版本重新构建</a-radio-button><a-radio-button value="artifact" :disabled="!retryOptions.build_nodes.length">沿用历史构建制品</a-radio-button></a-radio-group></a-form-item>
   <template v-if="retryMode==='artifact'"><a-form-item v-for="group in retryOptions.build_nodes" :key="group.node_id" :label="group.node_name"><a-select v-model:value="retryArtifactChoices[group.node_id]" show-search option-filter-prop="label" :options="retryArtifactOptionsFor(group)"><template #option="{label,details}"><span class="resource-option"><strong>{{ label }}</strong><small v-for="detail in details" :key="detail">{{ detail }}</small></span></template></a-select></a-form-item></template>
  </a-form>
 </a-spin>
</a-modal>
<a-modal
 :open="releasePlanAddApplicationOpen"
	 :title="t('releasePlan.addApplicationDialog.title')"
 :ok-text="t('releasePlan.addApplicationDialog.confirm')"
 :cancel-text="t('releasePlan.editor.cancel')"
 :confirm-loading="releasePlanMutationID === releasePlanAddApplicationPlanID"
 :closable="releasePlanMutationID !== releasePlanAddApplicationPlanID"
 :mask-closable="releasePlanMutationID !== releasePlanAddApplicationPlanID"
 :keyboard="releasePlanMutationID !== releasePlanAddApplicationPlanID"
 :ok-button-props="{ disabled: !releasePlanAddApplicationIDs.length || !releasePlanAddApplicationOptions.length }"
 :cancel-button-props="{ disabled: releasePlanMutationID === releasePlanAddApplicationPlanID }"
 @ok="addReleaseGroupApplications"
 @cancel="resetReleaseGroupApplicationPicker"
>
 <a-form layout="vertical">
  <a-form-item :label="t('releasePlan.addApplicationDialog.field')" required>
   <div class="edo-resource-picker">
   <a-select
    v-model:value="releasePlanAddApplicationIDs"
    mode="multiple"
    show-search
    allow-clear
    option-filter-prop="label"
    :disabled="!releasePlanAddApplicationOptions.length"
    :placeholder="t('releasePlan.addApplicationDialog.placeholder')"
    :options="releasePlanAddApplicationOptions"
   />
   <ResourceCreateButton resource="applications" :context="releasePlanAddApplicationGroupID"
    :disabled="!releasePlanAddApplicationOpen||!releasePlanAddApplicationTarget||releasePlanMutationBlocked(releasePlanAddApplicationTarget.plan)" @created="groupApplicationCreated"/>
   </div>
   <small class="release-plan-add-hint">{{ t('releasePlan.addApplicationDialog.hint') }}</small>
  </a-form-item>
  <a-alert v-if="!releasePlanAddApplicationOptions.length" type="info" show-icon :message="t('releasePlan.addApplicationDialog.empty')" />
 </a-form>
</a-modal>
<ReleasePlanExecuteModal
 :open="planExecutionOpen"
 :plan-title="planExecutionTitle"
 :selected-application="planExecutionApplication"
 :groups="planExecutionGroups"
 @cancel="resetPlanExecution"
 @submit="executeReleasePlan"
 @retry="retryPlanExecutionApplication"
	 @update-ref="updatePlanExecutionRef"
	 @update-mode="updatePlanExecutionMode"
	 @update-artifact="updatePlanExecutionArtifact"
/>
<ReleasePlanEditorDrawer
 v-model:open="releasePlanEditorOpen"
 :plan="releasePlanEditorPlan"
 :applications="applications"
 :saving="saving"
 @application-created="resourceReaders.applications()"
 @save="saveReleasePlanEditor"
/>
<a-modal v-model:open="scaleDialog.open" title="扩缩容" centered :width="780" :footer="null" :closable="!scaleDialog.submitting" :keyboard="!scaleDialog.submitting" :mask-closable="!scaleDialog.submitting">
 <div class="scale-dialog">
  <WorkloadScalePanel v-model="scaleDialog.replicas" :desired="scaleRuntime?.replicas" :ready="scaleRuntime?.ready_replicas"
    :unavailable="scaleRuntime?.unavailable_replicas" :submitting="scaleDialog.submitting"
    :disabled="!canControlDeployments || !scaleDialog.record || !localDeploymentIDs.has(scaleDialog.record.id)" @submit="submitScale">
    <p v-if="scaleDialog.record && deploymentRuntimeErrors[scaleDialog.record.id]" class="scale-error" role="alert">{{ deploymentRuntimeErrors[scaleDialog.record.id] }}</p>
    <p v-if="scaleDialog.replicas===0" class="scale-hint">设置为 0 会停止工作负载。</p>
  </WorkloadScalePanel>
  <section class="scale-panel" aria-label="自动伸缩">
   <header><h3>自动伸缩</h3><a-button size="small" :loading="scaleAutoscaler.loading" @click="loadScaleAutoscaler"><RefreshCw/>刷新</a-button></header>
   <p v-if="scaleAutoscaler.loading" class="scale-muted">正在读取 HorizontalPodAutoscaler…</p>
   <p v-else-if="scaleAutoscaler.error" class="scale-error">{{ scaleAutoscaler.error }}</p>
   <dl v-else-if="scaleAutoscaler.exists" class="scale-facts">
    <div><dt>最小副本数</dt><dd>{{ scaleAutoscaler.min ?? '—' }}</dd></div>
    <div><dt>最大副本数</dt><dd>{{ scaleAutoscaler.max ?? '—' }}</dd></div>
    <div><dt>当前副本数</dt><dd>{{ scaleAutoscaler.current ?? '—' }}</dd></div>
    <div><dt>CPU 目标利用率</dt><dd>{{ scaleAutoscaler.cpu || '—' }}</dd></div>
   </dl>
   <p v-else class="scale-muted">未找到指向此工作负载的同名 HPA。</p>
  </section>
 </div>
 <div class="scale-footer"><a-button :disabled="scaleDialog.submitting" @click="scaleDialog.open=false">关闭</a-button></div>
</a-modal>
<a-modal v-model:open="shellControlDialog.open" title="配置 Shell 部署实例运行命令" ok-text="保存" cancel-text="取消" width="720" :confirm-loading="shellControlDialog.saving" :ok-button-props="{disabled:shellControlDialog.loading}" @ok="saveShellControlConfiguration">
 <a-spin :spinning="shellControlDialog.loading">
  <a-alert type="info" show-icon message="配置只作用于当前部署实例" description="同一应用使用其他部署方案或目标位置时会使用独立配置；运行时只能执行这里保存的非交互式命令。"/>
  <a-form layout="vertical" style="margin-top:16px">
   <a-form-item label="停止命令"><a-textarea v-model:value="shellControlDialog.stop_script" :rows="5" :maxlength="262144" placeholder="例如：systemctl --user stop my-service"/><small class="field-hint">留空会禁用该部署实例的停止操作。</small></a-form-item>
   <a-form-item label="重启命令"><a-textarea v-model:value="shellControlDialog.restart_script" :rows="5" :maxlength="262144" placeholder="例如：systemctl --user restart my-service"/><small class="field-hint">留空会禁用该部署实例的重启操作。</small></a-form-item>
   <a-form-item label="命令超时" required><a-input-number v-model:value="shellControlDialog.timeout_seconds" :min="30" :max="3600" :step="30" addon-after="秒"/></a-form-item>
  </a-form>
 </a-spin>
</a-modal>
<a-modal v-model:open="lifecycleOutput.open" :title="lifecycleOutput.title" :footer="null" width="720">
 <pre class="lifecycle-command-output">{{ lifecycleOutput.output }}</pre>
</a-modal>
<a-drawer v-model:open="releasePlanResources.open" :title="releasePlanResources.title" width="min(1180px, 96vw)">
 <div class="release-plan-resource-toolbar">
  <span>流水线运行 {{ releasePlanResources.pipelineRunID.slice(0,12) }}</span>
  <a-button :loading="releasePlanResources.loading" @click="loadReleasePlanApplicationResources"><RefreshCw :size="14"/>刷新状态</a-button>
 </div>
 <a-alert v-if="!canReadDeployments" type="warning" show-icon message="没有查看部署记录的权限" description="需要 deployment.read 权限后才能查看该应用本次执行产生的部署资源。"/>
 <a-spin v-else :spinning="releasePlanResources.loading">
  <a-alert v-if="releasePlanResources.error" type="error" show-icon :message="releasePlanResources.error"/>
  <div v-else-if="releasePlanResources.records.length" class="release-plan-resource-list">
   <article v-for="record in releasePlanResources.records" :key="record.id" class="release-plan-resource-item">
    <header>
     <span class="application-deployment-icon" :class="`kind-${deploymentKind(record)}`"><Box v-if="deploymentKind(record)==='docker'||deploymentKind(record)==='compose'"/><Layers3 v-else-if="deploymentKind(record)==='kubernetes'"/><Server v-else/></span>
     <span class="release-plan-resource-copy"><strong>{{ deploymentInstanceName(record) }}</strong><small class="edo-meta">{{ deploymentKindLabel(record) }} <span v-if="record.target_name">部署目标 {{ record.target_name }}</span></small></span>
     <span class="application-deployment-state" :class="[`tone-${deploymentStatus(record).tone}`,{'is-live':deploymentStatus(record).live}]"><i/><strong>{{ deploymentStatus(record).label }}</strong><time>{{ formatApplicationTime(record.finished_at||record.updated_at||record.created_at) }}</time></span>
    </header>
    <dl>
     <div v-if="record.deployment_plan_kind!=='compose_stack'"><dt>镜像</dt><dd :title="deploymentImageLabel(record)">{{ deploymentImageLabel(record) }}</dd></div>
     <div v-if="deploymentKind(record)==='docker'"><dt>容器实时状态</dt><dd>{{ dockerContainerState(record) }}</dd></div>
     <div v-if="record.error_message"><dt>失败原因</dt><dd :title="record.error_message">{{ record.error_message }}</dd></div>
    </dl>
    <DeploymentComposeResources v-if="releasePlanResources.open&&deploymentKind(record)==='compose'" :key="`${resourceScopeKey()}:${releasePlanResources.pipelineRunID}:${record.id}`" :record="record" :scope-key="resourceScopeKey()" :project-id="planExecutionSelectedProject" />
    <div v-if="deploymentKind(record)==='docker'" class="release-plan-resource-actions">
     <SessionAction v-if="canReadContainerLogs" kind="container-log" :path="deploymentStreamPath(record)" :title="`容器日志：${deploymentContainerName(record)}`" :disabled="dockerRuntimeLoading[record.runtime_id]||!dockerContainerForDeployment(record)" ><a-button v-if="canReadContainerLogs" :loading="dockerRuntimeLoading[record.runtime_id]" :disabled="!dockerContainerForDeployment(record)" @click="openDeploymentLogs(record)"><FileText :size="14"/>查看日志</a-button></SessionAction>
     <SessionAction v-if="canOpenContainerTerminal&&canReadContainerLogs" kind="terminal" :path="deploymentStreamPath(record,true)" :disabled-reason="dockerTerminalReason(record)" :title="`容器终端：${deploymentContainerName(record)}`" :disabled="dockerRuntimeLoading[record.runtime_id]||!!dockerTerminalReason(record)" ><a-button v-if="canOpenContainerTerminal&&canReadContainerLogs" :disabled="dockerRuntimeLoading[record.runtime_id]||!!dockerTerminalReason(record)" :title="dockerTerminalReason(record)" @click="openDeploymentTerminal(record)"><TerminalSquare :size="14"/>打开终端</a-button></SessionAction>
     <a-button v-if="canReadDeployments&&canControlDeployments" @click="openDeploymentRollback(record)"><RotateCw :size="14"/>{{ deploymentRollbackTitle(record) }}</a-button>
     <span v-if="!canReadContainerLogs" class="release-plan-resource-permission">没有 cluster.read 权限，无法读取容器实时状态和日志。</span>
     <span v-else-if="!canOpenContainerTerminal" class="release-plan-resource-permission">没有 terminal.open 权限，无法打开容器终端。</span>
    </div>
    <div v-else-if="supportsImageRollback(record)" class="release-plan-resource-actions">
     <a-button v-if="canReadDeployments&&canControlDeployments" @click="openDeploymentRollback(record)"><RotateCw :size="14"/>{{ deploymentRollbackTitle(record) }}</a-button>
    </div>
   </article>
  </div>
  <a-empty v-else-if="!releasePlanResources.loading" description="该应用本次流水线运行还没有部署记录"/>
 </a-spin>
</a-drawer>
<PipelineLogDrawer v-model:open="log.open" :runID="log.runID" :nodeID="log.nodeID" :title="log.title" :initial-status="log.status"/>
<ComposeContainerControlModal v-model:open="containerControlDialog.open" :deploymentID="containerControlDialog.deploymentID" :containerID="containerControlDialog.containerID" :action="containerControlDialog.action" @completed="containerControlCompleted"/>
<ContainerLogDrawer :source-deployment-i-d="composeStream?.deploymentID" v-model:open="containerLogs.open" :title="containerLogs.title" :path="containerLogs.path"/>
<TerminalDrawer :source-deployment-i-d="composeStream?.deploymentID" v-model:open="terminal.open" :title="terminal.title" :path="terminal.path"/>
<ApplicationDomainDrawer v-if="domainApp && canManageDomain(domainApp)" :key="resourceScopeKey()+domainApp.id" :application="domainApp" :initial-tab="domainTab"
  :can-create-channel="ownsApplication(domainApp)&&auth.canAny(['notification.create'])" @close="domainAppID=''" @changed="resourceReaders.applications()"/>
<ApplicationProjectAssignmentModal v-if="applicationAssignmentOpen" v-model:open="applicationAssignmentOpen" :applicationID="applicationAssignmentID" @completed="applicationProjectsAssigned" />
</template>
</section></template>

<style scoped>
.run-scope-bar{display:flex;align-items:center;justify-content:space-between;gap:12px;padding:9px 16px 9px;border-bottom:1px solid var(--edo-border);color:var(--edo-muted);font-size:12px}
.run-scope-bar .ant-btn{flex:none}
.run-filter-toolbar{display:flex;flex-wrap:wrap;align-items:flex-end;gap:12px;padding:16px;border-bottom:1px solid var(--edo-border)}.run-filter-toolbar label{display:flex;align-items:center;gap:8px;color:var(--edo-muted);font-size:13px}.run-filter-toolbar :deep(.ant-select){min-width:140px}@media(max-width:640px){.run-filter-toolbar label{width:100%;justify-content:space-between}.run-filter-toolbar :deep(.ant-select),.run-filter-toolbar :deep(.ant-picker){flex:1;min-width:0}}


.resource-option{display:grid;gap:2px;padding-block:2px}.resource-option strong{overflow:hidden;color:var(--edo-text);font-weight:600;text-overflow:ellipsis;white-space:nowrap}.resource-option small{overflow:hidden;color:var(--edo-muted);font-size:11px;text-overflow:ellipsis;white-space:nowrap}
.form-grid{display:grid;grid-template-columns:1fr 1fr;gap:0 14px}.span2{grid-column:1/-1}.drawer-actions{display:flex;justify-content:flex-end;gap:8px}.release-plan-add-hint{display:block;margin-top:6px;color:var(--edo-muted);font-size:11px}
.lifecycle-command-output{max-height:420px;margin:0;overflow:auto;padding:12px;border-radius:9px;color:var(--edo-text);background:#111827;font:12px/1.6 ui-monospace,SFMono-Regular,Menlo,monospace;white-space:pre-wrap;word-break:break-word}
.release-plan-resource-toolbar{display:flex;align-items:center;justify-content:space-between;gap:12px;margin-bottom:14px;color:var(--edo-muted);font-size:11px}.release-plan-resource-toolbar :deep(.ant-btn),.release-plan-resource-actions :deep(.ant-btn){display:inline-flex;align-items:center;gap:5px}.release-plan-resource-list{display:grid;grid-template-columns:minmax(0,1fr);gap:10px}.release-plan-resource-item{min-width:0;padding:13px;border:1px solid var(--edo-border);border-radius:12px;background:var(--edo-surface-soft)}.release-plan-resource-item>header{display:grid;align-items:center;grid-template-columns:36px minmax(0,1fr) auto;gap:10px}.release-plan-resource-copy{min-width:0}.release-plan-resource-copy strong,.release-plan-resource-copy small{display:block;overflow:hidden;text-overflow:ellipsis;white-space:nowrap}.release-plan-resource-copy strong{font-size:13px}.release-plan-resource-copy small{margin-top:2px;color:var(--edo-muted);font-size:10px}.release-plan-resource-item>dl{display:grid;grid-template-columns:repeat(2,minmax(0,1fr));gap:7px;margin:11px 0 0}.release-plan-resource-item>dl>div{min-width:0;padding:8px 9px;border-radius:8px;background:var(--edo-surface)}.release-plan-resource-item dt{color:var(--edo-muted);font-size:9px}.release-plan-resource-item dd{overflow:hidden;margin:3px 0 0;text-overflow:ellipsis;white-space:nowrap;font-size:11px}.release-plan-resource-actions{display:flex;align-items:center;flex-wrap:wrap;gap:7px;margin-top:10px}.release-plan-resource-permission,.release-plan-resource-hint{color:var(--edo-muted);font-size:10px}.release-plan-resource-hint{display:block;margin-top:9px}
.resource-section-stack{display:grid;grid-template-columns:minmax(0,1fr);gap:14px}
.build-form-section,.application-form-section{margin-bottom:16px;padding:15px 15px 0;border:1px solid var(--edo-border);border-radius:12px;background:var(--edo-surface-soft)}.build-form-section>header,.application-form-section>header{margin-bottom:13px}.build-form-section>header strong,.build-form-section>header small,.application-form-section>header strong,.application-form-section>header small{display:block}.build-form-section>header strong,.application-form-section>header strong{font-size:14px}.build-form-section>header small,.application-form-section>header small{margin-top:3px;color:var(--edo-muted);font-size:11px}.resource-picker{display:flex;align-items:stretch;gap:8px}.resource-picker :deep(.ant-select){min-width:0;flex:1}.resource-create{width:34px;flex:0 0 34px;padding:0}.build-advanced{margin-bottom:12px;border:1px solid var(--edo-border);border-radius:12px;background:var(--edo-surface-soft)}.build-advanced :deep(.ant-collapse-header){align-items:center!important}.build-advanced :deep(.ant-collapse-content-box){padding-top:4px!important}.build-advanced-title{display:flex;align-items:baseline;gap:9px}.build-advanced-title small,.field-hint{color:var(--edo-muted);font-size:11px}.field-hint{display:block;margin-top:5px}.build-form-section :deep(.ant-alert),.application-form-section :deep(.ant-alert){margin-bottom:16px}
.application-workflow-association>header{display:flex;align-items:center;justify-content:space-between;gap:12px}.application-workflow-association>header .workflow-association-heading{display:flex;align-items:center;gap:8px;flex-wrap:wrap}.workflow-association-count{display:inline-flex;align-items:center;justify-content:center;min-width:24px;height:20px;padding:0 7px;border-radius:10px;background:var(--edo-primary-soft);color:var(--edo-primary);font-size:12px;font-weight:500}.workflow-association-list{display:grid;gap:8px;margin-bottom:14px}.workflow-association-add{margin-top:12px;padding-top:12px;border-top:1px solid var(--edo-border)}.workflow-association-add>header{display:flex;align-items:center;gap:8px;margin-bottom:10px;font-size:13px}.workflow-association-add>header>.ant-btn{margin-left:auto}.application-workflow-association>header>.ant-btn{display:inline-flex;align-items:center;gap:4px;flex-shrink:0}.workflow-association-add :deep(.ant-form-item){margin-bottom:12px}.workflow-association-item{display:grid;min-width:0;align-items:center;grid-template-columns:34px minmax(0,1fr) auto;gap:9px;padding:9px;border:1px solid var(--edo-border);border-radius:10px;background:var(--edo-surface)}.workflow-association-icon{display:grid;width:34px;height:34px;place-items:center;border-radius:9px;color:var(--edo-primary);background:var(--edo-primary-soft)}.workflow-association-icon svg{width:17px}.workflow-association-copy{min-width:0}.workflow-association-copy strong,.workflow-association-copy small{display:block;overflow:hidden;text-overflow:ellipsis;white-space:nowrap}.workflow-association-copy strong{font-size:13px}.workflow-association-copy small{margin-top:2px;color:var(--edo-muted);font-size:11px}.workflow-association-actions{display:flex;align-items:center;gap:6px}.workflow-association-actions :deep(.ant-tag){margin-inline-end:0}.workflow-association-actions :deep(.ant-btn){display:inline-flex;align-items:center;gap:4px}.workflow-association-actions svg{width:13px}.workflow-association-empty{margin-bottom:16px;padding:15px;border:1px dashed var(--edo-border);border-radius:10px;color:var(--edo-muted);background:var(--edo-surface);text-align:center}.application-workflow-association .resource-picker :deep(.ant-btn){display:inline-flex;align-items:center;gap:5px}.application-workflow-association .resource-picker svg{width:14px}@media(max-width:560px){.workflow-association-item{grid-template-columns:34px minmax(0,1fr)}.workflow-association-actions{grid-column:2;flex-wrap:wrap}}
.image-path-preview{margin:0 0 16px;overflow-wrap:anywhere;color:var(--edo-muted);font-size:12px;line-height:1.6}.image-path-preview code{color:inherit;background:transparent;font-size:inherit}.application-deployment-icon{display:grid;width:30px;height:30px;place-items:center;border-radius:8px;color:var(--edo-primary);background:var(--edo-primary-soft)}.application-deployment-icon svg{width:15px}.application-deployment-state{display:grid;min-width:70px;grid-template-columns:7px auto;align-items:center;column-gap:5px;color:#949aa5}.application-deployment-state>i{width:6px;height:6px;border-radius:50%;background:currentColor}.application-deployment-state strong{font-size:10px;white-space:nowrap}.application-deployment-state time{grid-column:1/-1;margin-top:2px;color:var(--edo-muted);font-size:9px;white-space:nowrap}.application-deployment-state.tone-info{color:#4f7df3}.application-deployment-state.tone-success{color:#2ab573}.application-deployment-state.tone-warning{color:#dfa126}.application-deployment-state.tone-danger{color:#ed5965}.application-deployment-state.is-live>i{animation:application-pulse 2s ease-out infinite}.application-deployment-icon.kind-compose{color:#1677ff;background:color-mix(in srgb,#1677ff 10%,var(--edo-surface))}.application-deployment-icon.kind-kubernetes{color:#326ce5;background:color-mix(in srgb,#326ce5 10%,var(--edo-surface))}.application-deployment-icon.kind-script{color:#596273;background:color-mix(in srgb,#596273 10%,var(--edo-surface))}
.run-workspace{min-width:0;overflow:hidden;background:var(--edo-surface)}
.run-list-heading{display:flex;align-items:center;justify-content:space-between;gap:12px;padding:10px 14px;border-bottom:1px solid var(--edo-border)}
.run-list-heading>span{display:flex;align-items:center;gap:12px;font-size:13px}.run-list-heading small{color:var(--edo-muted);font-size:12px}
.run-list-controls{display:flex;align-items:center;gap:12px}
.run-table :deep(.ant-table){font-size:13px}.run-table :deep(.ant-table-thead>tr>th){padding:10px;color:var(--edo-muted);background:var(--edo-surface-soft);font-weight:500;white-space:nowrap}
.run-table :deep(.ant-table-tbody>tr.ant-table-row>td){height:64px;padding:8px 10px;border-bottom:1px solid var(--edo-border);cursor:pointer}
.run-table :deep(.ant-table-row){scroll-margin-block:102px 16px}
.run-table :deep(.ant-table-tbody>tr.run-row-expanded>td){background:color-mix(in srgb,var(--edo-primary) 5%,var(--edo-surface));border-bottom-color:color-mix(in srgb,var(--edo-primary) 22%,var(--edo-border))}
.run-table :deep(.ant-table-tbody>tr.run-row-current>td){background:var(--edo-primary-soft)}
.run-table :deep(.ant-table-expanded-row>td){padding:10px 12px 14px 36px;border-bottom:2px solid var(--edo-border);background:color-mix(in srgb,var(--edo-border) 45%,var(--edo-bg))}
.run-table :deep(.ant-tag){margin-inline-end:0}
.run-row-toggle{display:grid;width:28px;height:28px;place-items:center;padding:0;border:0;border-radius:6px;color:var(--edo-muted);background:transparent;cursor:pointer}
.run-row-toggle:hover{color:var(--edo-primary);background:var(--edo-primary-soft)}.run-row-toggle:focus-visible,.run-resource-link:focus-visible{outline:2px solid var(--edo-primary);outline-offset:2px}
.run-row-toggle svg{transition:transform 160ms ease}.run-row-toggle svg.expanded{transform:rotate(90deg)}
.run-resource-link{display:-webkit-box;max-width:100%;overflow:hidden;padding:2px 0;border:0;color:var(--edo-primary);background:transparent;cursor:pointer;font:inherit;line-height:1.5;text-align:left;overflow-wrap:anywhere;-webkit-box-orient:vertical;-webkit-line-clamp:2}
.run-resource-link:hover{text-decoration:underline}.run-resource-link:disabled{color:var(--edo-muted);cursor:default;text-decoration:none}
.run-workflow-link{display:block;overflow:visible;-webkit-line-clamp:unset;white-space:normal}
.retry-commit{margin-top:5px;color:var(--edo-muted);font-size:13px;overflow-wrap:anywhere;white-space:pre-line}
.run-cell-title,.run-cell-secondary{display:block;overflow:hidden;text-overflow:ellipsis;white-space:nowrap}.run-cell-title{font-weight:600}
.run-cell-muted,.run-cell-secondary{color:var(--edo-muted);font-size:12px}.run-cell-secondary{margin-top:3px}.run-cell-time{white-space:nowrap;font-variant-numeric:tabular-nums}
.run-detail{min-width:0;padding:12px;border:1px solid var(--edo-border);border-radius:8px;background:var(--edo-surface);box-shadow:var(--edo-shadow)}
.run-detail.is-current{border-color:color-mix(in srgb,var(--edo-primary) 55%,var(--edo-border))}
.run-detail-heading{display:flex;align-items:center;justify-content:space-between;gap:12px;margin-bottom:10px;padding-bottom:8px;border-bottom:1px solid var(--edo-border)}
.run-detail-identity{display:flex;flex-wrap:wrap;align-items:center;gap:8px 14px;min-width:0;font-size:13px}
.run-detail-label{padding:3px 8px;border-radius:5px;color:var(--edo-muted);background:var(--edo-surface-soft);font-weight:600}
.is-current .run-detail-label{color:var(--edo-primary);background:var(--edo-primary-soft)}
.run-detail-identity time{font-weight:600;font-variant-numeric:tabular-nums}.run-detail-version{color:var(--edo-muted);overflow-wrap:anywhere}
.run-detail-heading :deep(.ant-btn){display:inline-flex;flex-shrink:0;align-items:center;gap:5px}.run-collapse-icon{transform:rotate(180deg)}
.run-facts{display:grid;grid-template-columns:minmax(150px,.7fr) minmax(200px,1.4fr) minmax(240px,1fr);gap:8px;margin:10px 0 0}
.run-facts>div{min-width:0;padding:8px 10px;border:1px solid var(--edo-border);border-radius:6px;background:var(--edo-surface)}
.run-facts dt{color:var(--edo-muted);font-size:12px}.run-facts dd{overflow-wrap:anywhere;margin:3px 0 0;font-size:12px}
.run-actions{display:flex;flex-wrap:wrap;gap:8px;margin-top:10px}.run-actions .run-collapse{display:inline-flex;align-items:center;gap:5px;margin-left:auto;color:var(--edo-muted)}.run-collapse svg{transform:rotate(180deg)}
.run-group-caption{display:flex;align-items:center;justify-content:space-between;gap:12px;padding:0 0 9px}.run-group-caption>span{display:flex;align-items:center;gap:6px;font-weight:600}.run-group-caption small{color:var(--edo-muted);font-size:12px}
.run-group-counts{display:flex;flex-wrap:wrap;gap:2px 8px;font-size:12px;line-height:1.7}.run-group-counts>span{white-space:nowrap}.run-group-item{overflow:hidden;margin-top:6px;border:1px solid var(--edo-border);border-radius:8px;background:var(--edo-surface)}
.run-group-row{display:grid;min-height:64px;grid-template-columns:28px minmax(100px,.8fr) minmax(150px,1fr) minmax(180px,1.4fr) 130px 170px;align-items:center;gap:10px;padding:8px 10px;cursor:pointer;scroll-margin-block:102px 16px}
.run-group-row>div{min-width:0}.run-group-row small{color:var(--edo-muted);font-size:12px}.run-group-row:hover{background:var(--edo-surface-soft)}.run-group-row.is-current{background:var(--edo-primary-soft)}
.run-group-item>.run-detail{margin:0 10px 10px 38px;box-shadow:none}.run-group-item.is-open{border-color:color-mix(in srgb,var(--edo-primary) 30%,var(--edo-border))}
@media(prefers-reduced-motion:reduce){.run-row-toggle svg{transition:none}}
.manual-release-note{margin-bottom:16px}
.retry-artifact-list{display:grid;gap:6px}.retry-artifact-item{display:flex;align-items:baseline;gap:8px;padding:6px 10px;border:1px solid var(--edo-border);border-radius:7px;background:var(--edo-surface-soft)}.retry-artifact-item strong{overflow:hidden;color:var(--edo-text);font-weight:600;font-size:13px;text-overflow:ellipsis;white-space:nowrap}.retry-artifact-item small{color:var(--edo-muted);font-size:12px;white-space:nowrap}
@keyframes application-pulse{0%{box-shadow:0 0 0 0 color-mix(in srgb,currentColor 32%,transparent)}70%{box-shadow:0 0 0 7px transparent}100%{box-shadow:0 0 0 0 transparent}}
@media(max-width:1100px){.run-facts{grid-template-columns:repeat(2,minmax(0,1fr))}}
@media(max-width:640px){.form-grid{grid-template-columns:1fr}.span2{grid-column:auto}.build-advanced-title{align-items:flex-start;flex-direction:column;gap:2px}.workflow-association-item{align-items:start;grid-template-columns:34px minmax(0,1fr)}.workflow-association-actions{grid-column:2;flex-wrap:wrap}.run-facts{grid-template-columns:1fr}.release-plan-resource-item>header{grid-template-columns:36px minmax(0,1fr)}.release-plan-resource-item>header .application-deployment-state{grid-column:2}.release-plan-resource-item>dl{grid-template-columns:1fr}}
@media(prefers-reduced-motion:reduce){.application-deployment-state.is-live>i{animation:none}}
</style>
<style scoped src="../styles/application-workspace.css"></style>
