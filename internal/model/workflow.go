package model

import (
	"time"

	"gorm.io/gorm"
)

type WorkflowNodeType string

const WorkflowSchemaVersion uint16 = 1

const (
	WorkflowNodeTrigger        WorkflowNodeType = "trigger"
	WorkflowNodeBuild          WorkflowNodeType = "build"
	WorkflowNodeShell          WorkflowNodeType = "shell"
	WorkflowNodeManual         WorkflowNodeType = "manual"
	WorkflowNodeApproval       WorkflowNodeType = "approval"
	WorkflowNodeDeploy         WorkflowNodeType = "deploy"
	WorkflowNodeRegisterDomain WorkflowNodeType = "register_domain"
)

// WorkflowDomainConfig 只允许引用本流水线前序部署任务的已发布端口。
type WorkflowDomainConfig struct {
	DomainID     string `json:"domain_id"`
	DeployNodeID string `json:"deploy_node_id"`
	Label        string `json:"label"`
	HostID       string `json:"host_id,omitempty"`
	Service      string `json:"service,omitempty"`
	Port         int    `json:"port,omitempty"`
}

type DeploymentConfigFile struct {
	ID   string `json:"id"`
	Path string `json:"path"`
}
type DeploymentConfigBinding struct {
	DeliveryVariableBinding
	Path string `json:"path"`
}

type WorkflowNodeConfig struct {
	Domain                 *WorkflowDomainConfig         `json:"domain,omitempty"`
	DeploymentOverride     *WorkflowDeploymentOverride   `json:"deployment_override,omitempty"`
	Kubernetes             *KubernetesDeploymentSettings `json:"kubernetes,omitempty"`
	DeploymentRegistryID   string                        `json:"deployment_registry_id,omitempty"`
	ExecutionHostID        string                        `json:"execution_host_id,omitempty"`   // 仅由运行快照生成，不接受用户指定。
	ExecutionTaskName      string                        `json:"execution_task_name,omitempty"` // 展开主机前的任务名称，仅由运行快照生成。
	ExecutionHostName      string                        `json:"execution_host_name,omitempty"` // 本次执行主机的冻结名称，不读取当前主机名称。
	ComposeSource          *WorkflowComposeSource        `json:"compose_source,omitempty"`
	InlineBuild            *BuildPlan                    `json:"inline_build,omitempty"`
	BuildOutputs           []WorkflowBuildOutput         `json:"build_outputs,omitempty"`
	RuntimeServices        []WorkflowRuntimeService      `json:"runtime_services,omitempty"`
	ArtifactBuildPlanID    string                        `json:"artifact_build_plan_id,omitempty"`
	DeploymentInputVersion int                           `json:"deployment_input_version,omitempty"`
	DeploymentInputs       []DeploymentInput             `json:"deployment_inputs,omitempty"`
	DeploymentScript       string                        `json:"deployment_script,omitempty"`
	DeploymentTagReference string                        `json:"deployment_tag_reference,omitempty"`
	ConfigurationFiles     []DeploymentConfigFile        `json:"configuration_files,omitempty"`
	ConfigurationDirectory string                        `json:"configuration_directory,omitempty"` // 仅用于读取旧运行快照。
	DeploymentParameters   string                        `json:"deployment_parameters,omitempty"`
	BlockConcurrentRuns    bool                          `json:"block_concurrent_runs,omitempty"`
	StatusWriteback        bool                          `json:"status_writeback,omitempty"`
	Branch                 string                        `json:"branch,omitempty"`
	Events                 []string                      `json:"events,omitempty"`
	TagPattern             string                        `json:"tag_pattern,omitempty"`
	PRTargetPattern        string                        `json:"pr_target_pattern,omitempty"`
	PRSourcePattern        string                        `json:"pr_source_pattern,omitempty"`
	PRActions              []string                      `json:"pr_actions,omitempty"`
	BuildPlanID            string                        `json:"build_plan_id,omitempty"`
	ImageName              string                        `json:"image_name,omitempty"`
	ImageTag               string                        `json:"image_tag,omitempty"`
	ImageBuildNodeID       string                        `json:"image_build_node_id,omitempty"`    // 仅保留历史配置与运行快照。
	ComposeBuildBindings   []ComposeBuildBinding         `json:"compose_build_bindings,omitempty"` // 仅保留历史配置与运行快照。
	TargetStage            *string                       `json:"target_stage,omitempty"`           // nil 沿用方案，空字符串明确构建最终阶段。
	BuildPlatform          string                        `json:"build_platform,omitempty"`         // 空值沿用构建方案的平台。
	DeploymentPlanID       string                        `json:"deployment_plan_id,omitempty"`
	InlineDeploymentPlan   *WorkflowDeploymentPlan       `json:"inline_deployment_plan,omitempty"`
	DeploymentSource       string                        `json:"deployment_source,omitempty"`
	Script                 string                        `json:"script,omitempty"`
	RuntimeImage           string                        `json:"runtime_image,omitempty"`
	ToolchainLanguage      string                        `json:"toolchain_language,omitempty"`
	ToolchainVersion       string                        `json:"toolchain_version,omitempty"`
	WorkingDirectory       string                        `json:"working_directory,omitempty"`
	TimeoutSeconds         int                           `json:"timeout_seconds,omitempty"`
	EnvironmentVariables   map[string]string             `json:"environment_variables,omitempty"`
	VariableNames          []string                      `json:"variable_names,omitempty"`
	VariableEnvironmentID  string                        `json:"variable_environment_id,omitempty"`
	ArtifactNodeID         string                        `json:"artifact_node_id,omitempty"`
	ArtifactNodeIDs        []string                      `json:"artifact_node_ids,omitempty"`
	ComposeImages          []ComposeImageBinding         `json:"compose_images,omitempty"`
	Compose                *ComposeDeploymentSettings    `json:"compose,omitempty"`
	Reports                []WorkflowReportConfig        `json:"reports,omitempty"`
	Check                  *WorkflowCheckConfig          `json:"check,omitempty"`
	Cache                  *WorkflowCacheConfig          `json:"cache,omitempty"`
	Migration              *WorkflowMigrationConfig      `json:"migration,omitempty"`
	Description            string                        `json:"description,omitempty"`
	Notifications          []WorkflowNotificationRule    `json:"notifications,omitempty"`
}

// ComposeBuildBinding 是当前流水线中的显式构建关联，不修改公共部署方案。
type ComposeBuildBinding struct {
	Service     string `json:"service"`
	BuildNodeID string `json:"build_node_id"`
}

// WorkflowComposeSource 只保存 Compose 来源，部署前读取并解析实际正文。
type WorkflowComposeSource struct {
	ArtifactReference string `json:"artifact_reference,omitempty"`
	Kind              string `json:"kind"`
	Path              string `json:"path,omitempty"`
	ConfigurationID   string `json:"configuration_id,omitempty"`
	ArtifactNodeID    string `json:"artifact_node_id,omitempty"`
	ArtifactName      string `json:"artifact_name,omitempty"`
}

// WorkflowBuildOutput 定义本次构建需要暂存的命名文件包，正文仍由制品存储管理。
type WorkflowBuildOutput struct {
	Name  string   `json:"name"`
	Paths []string `json:"paths"`
}

// WorkflowRuntimeService 只显式关联用户指定的容器，不扫描或接管同主机其他服务。
type WorkflowRuntimeService struct {
	Name           string `json:"name"`
	RestartScript  string `json:"restart_script"`
	RecreateScript string `json:"recreate_script"`
}

// DeploymentInput 只保存来源和相对路径，不保存文件正文或仓库凭据。
type DeploymentInput struct {
	ArtifactReference   string `json:"artifact_reference,omitempty"`
	ArtifactName        string `json:"artifact_name,omitempty"`
	ArtifactBuildPlanID string `json:"artifact_build_plan_id,omitempty"`
	Kind                string `json:"kind"`
	Path                string `json:"path,omitempty"`
	ConfigurationID     string `json:"configuration_id,omitempty"`
	RegistryID          string `json:"registry_id,omitempty"`
	Image               string `json:"image,omitempty"`
	Tag                 string `json:"tag,omitempty"`
	ArtifactNodeID      string `json:"artifact_node_id,omitempty"`
}

type ComposeImageBinding struct {
	Service        string `json:"service"`
	ArtifactNodeID string `json:"artifact_node_id"`
}

// ComposeDeploymentSettings 的执行选项由部署方案保存，自动项目名只在本次运行中确定。
type ComposeDeploymentSettings struct {
	Services []string `json:"services,omitempty"`
	// ProjectName 只记录本次运行自动解析的身份，不接受部署方案中的手填值。
	ProjectName   string `json:"resolved_project_name,omitempty"`
	EnvFile       string `json:"env_file,omitempty"`
	TagVariable   string `json:"tag_variable"`
	UseSudo       bool   `json:"use_sudo"`
	HealthURL     string `json:"health_url,omitempty"`
	AdoptExisting bool   `json:"adopt_existing"`
}

// WorkflowNotificationRule 定义单个任务结束后需要发送的通知。规则属于任务配置，
// 因此会和任务一起保存到流水线运行快照，后续修改流水线不会改变已经启动的运行。
type WorkflowNotificationRule struct {
	ID        string `json:"id"`
	ChannelID string `json:"channel_id"`
	OnSuccess bool   `json:"on_success"`
	OnFailure bool   `json:"on_failure"`
	Title     string `json:"title,omitempty"`
	Message   string `json:"message,omitempty"`
}

type WorkflowNode struct {
	Disabled bool               `json:"disabled,omitempty"`
	ID       string             `json:"id"`
	Type     WorkflowNodeType   `json:"type"`
	Name     string             `json:"name"`
	Config   WorkflowNodeConfig `json:"config"`
}

type WorkflowStage struct {
	ID    string         `json:"id"`
	Name  string         `json:"name"`
	Tasks []WorkflowNode `gorm:"serializer:json" json:"tasks"`
}

type ReleaseWorkflow struct {
	RowID                    uint64                   `gorm:"column:id;primaryKey;autoIncrement" json:"row_id"`
	ID                       string                   `gorm:"column:uuid;type:varchar(36);not null;uniqueIndex" json:"id"`
	ApplicationID            string                   `gorm:"type:varchar(36);not null;index" json:"application_id"`
	WorkflowTemplateID       string                   `gorm:"type:varchar(36);not null;default:'';index" json:"workflow_template_id,omitempty"`
	WorkflowTemplateRevision uint64                   `gorm:"not null;default:0" json:"workflow_template_revision,omitempty"`
	SchemaVersion            uint16                   `gorm:"not null;default:1" json:"schema_version"`
	Name                     string                   `gorm:"type:varchar(128);not null" json:"name"`
	Revision                 uint64                   `gorm:"not null;default:1" json:"revision"`
	IsActive                 bool                     `gorm:"not null;default:false;index" json:"is_active"`
	Source                   WorkflowNode             `gorm:"serializer:json;type:text;not null" json:"source"`
	Stages                   []WorkflowStage          `gorm:"serializer:json;type:text;not null" json:"stages"`
	DepartmentID             string                   `gorm:"type:varchar(36);not null;default:'00000000-0000-0000-0000-000000000001';index" json:"department_id"`
	ProjectID                string                   `gorm:"type:varchar(36);not null;default:'';index" json:"project_id"`
	CreatedBy                string                   `gorm:"type:varchar(36);not null;index" json:"created_by"`
	UpdatedBy                string                   `gorm:"type:varchar(36);not null;index" json:"updated_by"`
	CreatedAt                time.Time                `gorm:"not null" json:"created_at"`
	UpdatedAt                time.Time                `gorm:"not null" json:"updated_at"`
	DeletedAt                gorm.DeletedAt           `gorm:"index" json:"-"`
	WorkflowTemplate         *ReleaseWorkflowTemplate `gorm:"foreignKey:WorkflowTemplateID;references:ID;-:migration" json:"workflow_template,omitempty"`
}

func (ReleaseWorkflow) TableName() string { return "release_workflows" }

// ReleaseWorkflowTemplate 是可以被多个应用复用的流水线方案。
// 已关联的应用跟随启用版本；直接修改应用流水线时解除关联，保留独立配置。
type ReleaseWorkflowTemplate struct {
	RowID         uint64          `gorm:"column:id;primaryKey;autoIncrement" json:"row_id"`
	ID            string          `gorm:"column:uuid;type:varchar(36);not null;uniqueIndex" json:"id"`
	SchemaVersion uint16          `gorm:"not null;default:1" json:"schema_version"`
	Name          string          `gorm:"type:varchar(128);not null;uniqueIndex:ux_release_workflow_templates_department_name,priority:2;uniqueIndex:ux_release_workflow_templates_project_name,priority:2" json:"name"`
	Description   string          `gorm:"type:varchar(500);not null;default:''" json:"description"`
	Revision      uint64          `gorm:"not null;default:1" json:"revision"`
	IsActive      bool            `gorm:"not null;default:false;index" json:"is_active"`
	Source        WorkflowNode    `gorm:"serializer:json;type:text;not null" json:"source"`
	Stages        []WorkflowStage `gorm:"serializer:json;type:text;not null" json:"stages"`
	DepartmentID  string          `gorm:"type:varchar(36);not null;default:'00000000-0000-0000-0000-000000000001';index;uniqueIndex:ux_release_workflow_templates_department_name,priority:1" json:"department_id"`
	ProjectID     string          `gorm:"type:varchar(36);not null;default:'';index;uniqueIndex:ux_release_workflow_templates_project_name,priority:1" json:"project_id"`
	CreatedBy     string          `gorm:"type:varchar(36);not null;index" json:"created_by"`
	UpdatedBy     string          `gorm:"type:varchar(36);not null;index" json:"updated_by"`
	CreatedAt     time.Time       `gorm:"not null" json:"created_at"`
	UpdatedAt     time.Time       `gorm:"not null" json:"updated_at"`
}

func (ReleaseWorkflowTemplate) TableName() string { return "release_workflow_templates" }

type PipelineRunApproval struct {
	RowID         uint64    `gorm:"column:id;primaryKey;autoIncrement" json:"row_id"`
	ID            string    `gorm:"column:uuid;type:varchar(36);not null;uniqueIndex" json:"id"`
	PipelineRunID string    `gorm:"type:varchar(36);not null;uniqueIndex:idx_run_approval_node" json:"pipeline_run_id"`
	NodeID        string    `gorm:"type:varchar(64);not null;uniqueIndex:idx_run_approval_node" json:"node_id"`
	RequestedBy   string    `gorm:"type:varchar(36);not null;default:'';index" json:"requested_by,omitempty"`
	ApprovedBy    string    `gorm:"type:varchar(36);not null;index;uniqueIndex:idx_run_approval_node" json:"approved_by"`
	ApprovedAt    time.Time `gorm:"not null;index" json:"approved_at"`
}

func (PipelineRunApproval) TableName() string { return "pipeline_run_approvals" }
