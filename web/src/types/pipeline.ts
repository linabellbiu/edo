import type {KubernetesCommonOptions} from '@/utils/kubernetesCommonOptions'
export type WorkflowNodeType =
  | 'trigger'
  | 'build'
  | 'shell'
  | 'manual'
  | 'approval'
  | 'deploy'
  | 'register_domain'

export interface WorkflowNotificationRule {
  id: string
  channel_id: string
  on_success: boolean
  on_failure: boolean
  title?: string
  message?: string
}

export interface DeploymentInput {
 artifact_reference?:string
 kind: 'configuration'|'upstream'|'registry'
 path?:string
 configuration_id?:string
 artifact_node_id?:string
 artifact_build_plan_id?:string
 artifact_name?:string
 registry_id?:string
 image?:string
 tag?:string
}

export interface KubernetesDeploymentProbe {kind:'http'|'tcp';port:number;path?:string;scheme?:''|'HTTP'|'HTTPS';initial_delay_seconds?:number;period_seconds?:number;timeout_seconds?:number;failure_threshold?:number}

export type KubernetesDeploymentServiceType='ClusterIP'|'NodePort'|'LoadBalancer'|'ExternalName'
export interface KubernetesDeploymentSettings {
 hpa?:{enabled:boolean;min_replicas:number;max_replicas:number;cpu_utilization?:number;memory_utilization?:number}
 options?:KubernetesCommonOptions
 command?:string[];args?:string[];working_dir?:string;image_pull_policy?:''|'Always'|'IfNotPresent'|'Never';termination_grace_period_seconds?:number;strategy?:''|'RollingUpdate'|'Recreate';max_surge?:string;max_unavailable?:string;readiness_probe?:KubernetesDeploymentProbe;liveness_probe?:KubernetesDeploymentProbe;startup_probe?:KubernetesDeploymentProbe
 template:'web';replicas:number;cpu_request:string;memory_request:string;cpu_limit:string;memory_limit:string;node_port:boolean;service_type?:KubernetesDeploymentServiceType|'';external_name?:string;ports:Array<{name:string;enabled:boolean;port:number;target_port:number;node_port?:number;protocol?:''|'TCP'|'UDP'|'SCTP'}>
}

export interface WorkflowDeploymentOverride {
 plan_snapshot?:{name:string;kind:'kubernetes';timeout_seconds:number;execution_config?:DeploymentExecutionConfig;deployment_target_id?:string;deployment_target?:NonNullable<WorkflowDeploymentPlan['deployment_target']>}
 deployment_registry_id?:string
 deployment_input_version?:number
 deployment_inputs?:DeploymentInput[]
 deployment_target?:NonNullable<WorkflowDeploymentPlan['deployment_target']>
 kubernetes?:Record<string,unknown>
 timeout_seconds?:number
 artifact_node_id?:string
}

export interface WorkflowDomainConfig {
  deploy_node_id: string
  domain_id: string
  label: string
  port?: number
  service?: string
  host_id?: string
}

export interface DomainDeploymentChoice {
  id: string
  name: string
  hostIDs: string[]
  kind: WorkflowDeploymentPlan['kind']
}

export interface WorkflowNodeConfig {
  domain?: WorkflowDomainConfig
 deployment_override?:WorkflowDeploymentOverride
 kubernetes?:KubernetesDeploymentSettings
 // 仅保留历史任务关联，新运行不读取。
 image_build_node_id?: string
 compose_build_bindings?: Array<{service:string;build_node_id:string}>
 deployment_registry_id?: string
 inline_build?: PipelineBuildPlan
 build_outputs?: Array<{name:string;paths:string[]}>
 runtime_services?: Array<{name:string;restart_script:string;recreate_script:string}>
 compose_source?: {artifact_reference?:string;kind:'repository'|'configuration'|'upstream';path?:string;configuration_id?:string;artifact_node_id?:string;artifact_name?:string}

 artifact_build_plan_id?:string
 deployment_input_version?:number
 deployment_inputs?:DeploymentInput[]
 deployment_script?:string
 deployment_tag_reference?:string
	deployment_source?: 'inline' | 'plan'
	inline_deployment_plan?: WorkflowDeploymentPlan
  configuration_files?: Array<{id:string;path:string}>
  deployment_parameters?: string
  block_concurrent_runs?: boolean
  status_writeback?: boolean
  branch?: string
  events?: string[]
  tag_pattern?: string
  pr_target_pattern?: string
  pr_source_pattern?: string
  pr_actions?: string[]
  build_plan_id?: string
  image_name?: string
  image_tag?: string
  target_stage?: string
  build_platform?: string
  deployment_plan_id?: string
  script?: string
  runtime_image?: string
  toolchain_language?: 'go' | 'nodejs' | 'python'
  toolchain_version?: string
  timeout_seconds?: number
  working_directory?: string
  environment_variables?: Record<string, string>
  variable_names?: string[]
  variable_environment_id?: string
  artifact_node_id?: string
  artifact_node_ids?: string[]
  compose_images?: Array<{service:string;artifact_node_id:string}>
  compose?: {resolved_project_name?:string;services?:string[];env_file?:string;tag_variable:string;use_sudo:boolean;health_url?:string;adopt_existing:boolean}
  reports?: Array<{format:string;paths:string[];required:boolean;minimum_coverage?:number;fail_severity?:string}>
  check?: {tool:string;dialect?:string;path:string;config_path?:string}
  cache?: {key:string;lock_files:string[];paths:string[]}
  migration?: {database_id:string;directory:string}
  description?: string
  notifications?: WorkflowNotificationRule[]
}

export type DeploymentExecutionConfig = Pick<WorkflowNodeConfig,
  | 'deployment_input_version' | 'deployment_inputs' | 'deployment_script' | 'deployment_tag_reference'
  | 'deployment_registry_id' | 'configuration_files' | 'deployment_parameters' | 'environment_variables' | 'variable_names'
  | 'artifact_node_id' | 'artifact_build_plan_id' | 'artifact_node_ids' | 'compose_images' | 'compose' | 'compose_source' | 'kubernetes'>

export interface WorkflowDeploymentPlan {
  execution_config?:DeploymentExecutionConfig
  name:string
  kind:'script'|'docker'|'compose'|'compose_stack'|'kubernetes'
  description?:string
  script?:string
  compose_yaml?:string
  service_name?:string
  docker_config?:unknown
  timeout_seconds:number
  deployment_target?:{platform:'ssh'|'docker'|'kubernetes';environment_id:string;host_ids?:string[]|null;host_id?:string;runtime_id?:string;working_directory?:string;namespace?:string;workload_name?:string;container_name?:string;rollout_timeout?:number}
}

export interface WorkflowNode {
  disabled?: boolean
  id: string
  type: WorkflowNodeType
  name: string
  config: WorkflowNodeConfig
}

export interface WorkflowStage {
  id: string
  name: string
  tasks: WorkflowNode[]
}

export interface Workflow {
  project_id?: string
  schema_version: 1
  id: string
  application_id?: string
  workflow_template_id?: string
  workflow_template_revision?: number
  workflow_template?: { id: string; name: string }
  name: string
  description?: string
  revision: number
  is_active: boolean
  source: WorkflowNode
  stages: WorkflowStage[]
}

export interface WorkflowCatalogEntry extends Workflow {
  kind: 'template' | 'application'
  project_id: string
  application_name?: string
  application_count: number
  updated_at: string
}

export interface WorkflowIssue {
  code: string
  message: string
  node_id?: string
  stage_id?: string
}

export interface ApplicationWorkflowDraft {
  presetKey: string
  presetName: string
  name: string
}

export interface WorkflowResponse {
  reusable_deployment_plan_id?: string
  workflow: Workflow
  valid: boolean
  issues: WorkflowIssue[]
}

export interface WorkflowTemplateResponse {
  reusable_deployment_plan_id?: string
  workflow_template: Workflow
  valid: boolean
  issues: WorkflowIssue[]
}

export interface PipelineRunGraphNode {
  id: string
  type: WorkflowNodeType
  name: string
  execution_task_name?: string
  execution_host_name?: string
  execution_host_id?: string
  environment?: string
}

export interface PipelineExecutionStage {
 batches?:string[][]
  id: string
  name: string
  tasks: PipelineRunGraphNode[]
  timing?: PipelineStageTiming
}

export interface PipelineStageTiming {
  state: string
  started_at?: string
  finished_at?: string
  duration_ms: number | null
  running: boolean
}

export interface PipelineExecutionGraph {
  schema_version: 1
  source: PipelineRunGraphNode
  stages: PipelineExecutionStage[]
}

export interface PipelineTriggerInfo {
  trigger: string
  ref: string
  commit_sha: string
  commit_message?: string
  commit_author?: string
  created_at: string
  created_by?: string
  retry_of_id?: string
  release_plan_execution_id?: string
  workflow_revision?: number
  trigger_action?: string
  source_branch?: string
  target_branch?: string
}

export interface PipelineLogTrigger extends PipelineTriggerInfo {
  run_id: string
  node_id: string
  message?: string
}

export interface ApplicationWorkflowRunRecord extends PipelineTriggerInfo {
  id: string
  commit_message_full?: string
  row_id?: number
  application_id: string
  workflow_id?: string
  status: string
  stage?: string
  current_node_id?: string
  execution_graph?: PipelineExecutionGraph
  timing?: PipelineStageTiming
  updated_at?: string
  message?: string
}

export type PipelineStageDraft = WorkflowStage

export interface PipelineBuildPlan {
  id: string
  name: string
  kind: 'dockerfile' | 'script'
  description?: string
  script?: string
  dockerfile_path?: string
  context_path?: string
  working_directory?: string
  artifact_path?: string
  runtime_image?: string
  image_registry_id?: string
  target_stage?: string
  platform?: string
  pull?: boolean
  cache_enabled?: boolean
  build_args?: Record<string, string>
  environment_variables?: Record<string, string>
  timeout_seconds: number
  is_active: boolean
  created_at?: string
  updated_at?: string
}
