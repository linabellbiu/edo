package model

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"strconv"
	"strings"
	"time"

	"gorm.io/gorm"
)

type BuildPlanKind string

const (
	BuildPlanScript      BuildPlanKind = "script"
	BuildPlanDockerfile  BuildPlanKind = "dockerfile"
	DefaultRuntimeImage                = "alpine:3.22"
	DefaultBuildPlatform               = "linux/amd64"
)

type BuildPlan struct {
	RowID            uint64        `gorm:"column:id;primaryKey;autoIncrement" json:"row_id"`
	ID               string        `gorm:"column:uuid;type:varchar(36);not null;uniqueIndex" json:"id"`
	Name             string        `gorm:"type:varchar(128);not null;uniqueIndex:ux_build_plans_department_name,priority:2;uniqueIndex:ux_build_plans_project_name,priority:2" json:"name"`
	Kind             BuildPlanKind `gorm:"type:varchar(16);not null;index" json:"kind"`
	ConfigVersion    uint16        `gorm:"not null;default:1" json:"config_version"`
	Description      string        `gorm:"type:varchar(500);not null;default:''" json:"description"`
	Script           string        `gorm:"type:text;not null" json:"script,omitempty"`
	DockerfilePath   string        `gorm:"type:varchar(512);not null;default:''" json:"dockerfile_path,omitempty"`
	ContextPath      string        `gorm:"type:varchar(512);not null;default:'.'" json:"context_path"`
	WorkingDirectory string        `gorm:"type:varchar(512);not null;default:'.'" json:"working_directory"`
	ArtifactPath     string        `gorm:"type:varchar(512);not null;default:''" json:"artifact_path,omitempty"`
	RuntimeImage     string        `gorm:"type:varchar(512);not null;default:''" json:"runtime_image,omitempty"`
	ImageRegistryID  string        `gorm:"type:varchar(36);not null;default:'';index" json:"image_registry_id,omitempty"`
	TargetStage      string        `gorm:"type:varchar(128);not null;default:''" json:"target_stage,omitempty"`
	// Platform 指定产出镜像架构，未配置的新构建默认使用 linux/amd64。
	Platform             string            `gorm:"type:varchar(64);not null;default:''" json:"platform,omitempty"`
	Pull                 bool              `gorm:"not null" json:"pull"`
	CacheEnabled         bool              `gorm:"not null" json:"cache_enabled"`
	BuildArgs            map[string]string `gorm:"serializer:json;type:text;not null" json:"build_args"`
	EnvironmentVariables map[string]string `gorm:"serializer:json;type:text;not null" json:"environment_variables"`
	TimeoutSeconds       int               `gorm:"not null;default:1800" json:"timeout_seconds"`
	IsActive             bool              `gorm:"not null;default:true;index" json:"is_active"`
	DepartmentID         string            `gorm:"type:varchar(36);not null;default:'00000000-0000-0000-0000-000000000001';index;uniqueIndex:ux_build_plans_department_name,priority:1" json:"department_id"`
	ProjectID            string            `gorm:"type:varchar(36);not null;default:'';index;uniqueIndex:ux_build_plans_project_name,priority:1" json:"project_id"`
	CreatedBy            string            `gorm:"type:varchar(36);not null;index" json:"created_by"`
	CreatedAt            time.Time         `gorm:"not null" json:"created_at"`
	UpdatedAt            time.Time         `gorm:"not null" json:"updated_at"`
	DeletedAt            gorm.DeletedAt    `gorm:"index" json:"-"`
	ImageRegistry        *ImageRegistry    `gorm:"foreignKey:ImageRegistryID;references:ID;-:migration" json:"image_registry,omitempty"`
}

func (BuildPlan) TableName() string { return "build_plans" }

type RegistryProvider string

const (
	RegistryGeneric   RegistryProvider = "generic"
	RegistryHarbor    RegistryProvider = "harbor"
	RegistryDockerHub RegistryProvider = "docker_hub"

	// Docker Hub 的镜像引用使用 docker.io。实际 Registry DNS 和 Docker
	// 凭据键由客户端按这一标准名称解析，不能由用户改成其他仓库地址。
	DockerHubEndpoint = "https://docker.io"
)

type ImageRegistry struct {
	RowID                uint64           `gorm:"column:id;primaryKey;autoIncrement" json:"row_id"`
	ID                   string           `gorm:"column:uuid;type:varchar(36);not null;uniqueIndex" json:"id"`
	Name                 string           `gorm:"type:varchar(128);not null;uniqueIndex:ux_image_registries_department_name,priority:2;uniqueIndex:ux_image_registries_project_name,priority:2" json:"name"`
	Provider             RegistryProvider `gorm:"type:varchar(24);not null;index" json:"provider"`
	Endpoint             string           `gorm:"type:varchar(1024);not null" json:"endpoint"`
	Namespace            string           `gorm:"type:varchar(255);not null;default:''" json:"namespace"`
	Username             string           `gorm:"type:varchar(255);not null;default:''" json:"username,omitempty"`
	CredentialCiphertext string           `gorm:"type:text;not null" json:"-"`
	AllowInsecureHTTP    bool             `gorm:"not null;default:false" json:"allow_insecure_http"`
	IsActive             bool             `gorm:"not null;default:true;index" json:"is_active"`
	DepartmentID         string           `gorm:"type:varchar(36);not null;default:'00000000-0000-0000-0000-000000000001';index;uniqueIndex:ux_image_registries_department_name,priority:1" json:"department_id"`
	ProjectID            string           `gorm:"type:varchar(36);not null;default:'';index;uniqueIndex:ux_image_registries_project_name,priority:1" json:"project_id"`
	CreatedBy            string           `gorm:"type:varchar(36);not null;index" json:"created_by"`
	CreatedAt            time.Time        `gorm:"not null" json:"created_at"`
	UpdatedAt            time.Time        `gorm:"not null" json:"updated_at"`
}

func (ImageRegistry) TableName() string { return "image_registries" }

type DeploymentPlanKind string

const (
	DeploymentPlanScript       DeploymentPlanKind = "script"
	DeploymentPlanKubernetes   DeploymentPlanKind = "kubernetes"
	DeploymentPlanCompose      DeploymentPlanKind = "compose"
	DeploymentPlanComposeStack DeploymentPlanKind = "compose_stack"
	DeploymentPlanDocker       DeploymentPlanKind = "docker"
)

type DockerPortMapping struct {
	HostIP        string `json:"host_ip,omitempty"`
	HostPort      int    `json:"host_port"`
	ContainerPort int    `json:"container_port"`
	Protocol      string `json:"protocol"`
}

type DockerVolumeMount struct {
	Type     string `json:"type"`
	Source   string `json:"source"`
	Target   string `json:"target"`
	ReadOnly bool   `json:"read_only"`
}

type DockerHealthCheck struct {
	Enabled            bool     `json:"enabled"`
	Command            []string `json:"command"`
	IntervalSeconds    int      `json:"interval_seconds"`
	TimeoutSeconds     int      `json:"timeout_seconds"`
	Retries            int      `json:"retries"`
	StartPeriodSeconds int      `json:"start_period_seconds"`
}

// DockerContainerConfig 是单容器部署方案的可执行配置。DeploymentScript 保存一条
// docker run 及其前后串联的命令，留空时由 EDO 通过 Docker API 创建容器。
// Command 仅用于兼容已有运行快照，新配置不再通过表单写入该字段。
type DockerContainerConfig struct {
	PortMappings         []DockerPortMapping `json:"port_mappings"`
	EnvironmentVariables map[string]string   `json:"environment_variables"`
	VolumeMounts         []DockerVolumeMount `json:"volume_mounts"`
	Network              string              `json:"network"`
	DeploymentScript     string              `json:"deployment_script,omitempty"`
	// 保留旧快照未设置时的 JSON 和摘要。只有显式关闭才禁止强制停止。
	ForceUpdate   *bool             `json:"force_update,omitempty"`
	UpdateScript  string            `json:"update_script,omitempty"`
	Command       []string          `json:"command"`
	HealthCheck   DockerHealthCheck `json:"health_check"`
	RestartPolicy string            `json:"restart_policy"`
}

func (c DockerContainerConfig) ForceUpdateEnabled() bool {
	return c.ForceUpdate == nil || *c.ForceUpdate
}

type DeploymentPlan struct {
	ExecutionConfig    *DeploymentExecutionConfig `gorm:"serializer:json;type:text" json:"execution_config,omitempty"`
	RowID              uint64                     `gorm:"column:id;primaryKey;autoIncrement" json:"row_id"`
	ID                 string                     `gorm:"column:uuid;type:varchar(36);not null;uniqueIndex" json:"id"`
	Name               string                     `gorm:"type:varchar(128);not null;uniqueIndex:ux_deployment_plans_department_name,priority:2;uniqueIndex:ux_deployment_plans_project_name,priority:2" json:"name"`
	Kind               DeploymentPlanKind         `gorm:"type:varchar(16);not null;index" json:"kind"`
	DeploymentTargetID string                     `gorm:"type:varchar(36);not null;default:'';index" json:"deployment_target_id,omitempty"`
	Description        string                     `gorm:"type:varchar(500);not null;default:''" json:"description"`
	Script             string                     `gorm:"type:text;not null" json:"script,omitempty"`
	ComposeYAML        string                     `gorm:"type:text;not null" json:"compose_yaml,omitempty"`
	ServiceName        string                     `gorm:"type:varchar(255);not null;default:''" json:"service_name,omitempty"`
	DockerConfig       DockerContainerConfig      `gorm:"serializer:json;type:text;not null" json:"docker_config"`
	TimeoutSeconds     int                        `gorm:"not null;default:600" json:"timeout_seconds"`
	IsActive           bool                       `gorm:"not null;default:true;index" json:"is_active"`
	DepartmentID       string                     `gorm:"type:varchar(36);not null;default:'00000000-0000-0000-0000-000000000001';index;uniqueIndex:ux_deployment_plans_department_name,priority:1" json:"department_id"`
	ProjectID          string                     `gorm:"type:varchar(36);not null;default:'';index;uniqueIndex:ux_deployment_plans_project_name,priority:1" json:"project_id"`
	CreatedBy          string                     `gorm:"type:varchar(36);not null;index" json:"created_by"`
	CreatedAt          time.Time                  `gorm:"not null" json:"created_at"`
	UpdatedAt          time.Time                  `gorm:"not null" json:"updated_at"`
	DeletedAt          gorm.DeletedAt             `gorm:"index" json:"-"`
	DeploymentTarget   *DeploymentTarget          `gorm:"foreignKey:DeploymentTargetID;references:ID;-:migration" json:"deployment_target,omitempty"`
}

func (DeploymentPlan) TableName() string { return "deployment_plans" }

func DeploymentPlanExecutionDigest(kind DeploymentPlanKind, script string, timeoutSeconds int) string {
	payload := string(kind) + "\x00" + strconv.Itoa(timeoutSeconds) + "\x00" + script
	digest := sha256.Sum256([]byte(payload))
	return hex.EncodeToString(digest[:])
}

func DeploymentPlanComposeExecutionDigest(composeYAML, serviceName string, timeoutSeconds int) string {
	payload := string(DeploymentPlanCompose) + "\x00" + strconv.Itoa(timeoutSeconds) + "\x00" + serviceName + "\x00" + composeYAML
	digest := sha256.Sum256([]byte(payload))
	return hex.EncodeToString(digest[:])
}

func DockerContainerConfigDigest(config DockerContainerConfig) string {
	payload, _ := json.Marshal(config)
	digest := sha256.Sum256(payload)
	return hex.EncodeToString(digest[:])
}

type ApplicationSyncStatus string

const (
	ApplicationSyncIdle     ApplicationSyncStatus = "idle"
	ApplicationSyncChecking ApplicationSyncStatus = "checking"
	ApplicationSyncSynced   ApplicationSyncStatus = "synced"
	ApplicationSyncChanged  ApplicationSyncStatus = "changed"
	ApplicationSyncFailed   ApplicationSyncStatus = "failed"
)

// ApplicationRepository 保存应用唯一代码仓库的监听基线。
type ApplicationRepository struct {
	RowID              uint64                             `gorm:"column:id;primaryKey;autoIncrement" json:"row_id"`
	ID                 string                             `gorm:"column:uuid;type:varchar(36);not null;uniqueIndex" json:"id"`
	ApplicationID      string                             `gorm:"type:varchar(36);not null;uniqueIndex" json:"application_id"`
	RepositoryID       string                             `gorm:"type:varchar(36);not null;index" json:"repository_id"`
	LastObservedRef    string                             `gorm:"type:varchar(512);not null;default:''" json:"last_observed_ref,omitempty"`
	LastObservedCommit string                             `gorm:"type:varchar(64);not null;default:''" json:"last_observed_commit,omitempty"`
	LastCheckedAt      *time.Time                         `json:"last_checked_at,omitempty"`
	CreatedAt          time.Time                          `gorm:"not null" json:"created_at"`
	UpdatedAt          time.Time                          `gorm:"not null" json:"updated_at"`
	Repository         GitRepository                      `gorm:"foreignKey:RepositoryID;references:ID" json:"repository"`
	Observations       []ApplicationRepositoryObservation `gorm:"foreignKey:ApplicationRepositoryID;references:ID" json:"observations,omitempty"`
}

func (ApplicationRepository) TableName() string { return "application_repositories" }

type ApplicationRepositoryObservation struct {
	RowID                   uint64     `gorm:"column:id;primaryKey;autoIncrement" json:"row_id"`
	ID                      string     `gorm:"column:uuid;type:varchar(36);not null;uniqueIndex" json:"id"`
	ApplicationRepositoryID string     `gorm:"type:varchar(36);not null;index;uniqueIndex:idx_repository_watch,priority:1" json:"application_repository_id"`
	WatchKey                string     `gorm:"type:varchar(64);not null;default:'';index;uniqueIndex:idx_repository_watch,priority:2" json:"watch_key"`
	WorkflowID              string     `gorm:"type:varchar(36);not null;index" json:"workflow_id"`
	SourceNodeID            string     `gorm:"type:varchar(64);not null;default:'';index" json:"source_node_id,omitempty"`
	Event                   string     `gorm:"type:varchar(16);not null;default:'';index" json:"event,omitempty"`
	Action                  string     `gorm:"type:varchar(16);not null;default:''" json:"action,omitempty"`
	Ref                     string     `gorm:"type:varchar(512);not null;default:''" json:"ref,omitempty"`
	CommitSHA               string     `gorm:"type:varchar(64);not null;default:''" json:"commit_sha,omitempty"`
	LastCheckedAt           *time.Time `json:"last_checked_at,omitempty"`
	CreatedAt               time.Time  `gorm:"not null" json:"created_at"`
	UpdatedAt               time.Time  `gorm:"not null" json:"updated_at"`
}

func (ApplicationRepositoryObservation) TableName() string {
	return "application_repository_observations"
}

// 实例环境按当前应用的流水线标识管理，不使用基础设施主机组或流水线模板标识。
type InstanceEnvironment struct {
	Name        string   `json:"name"`
	WorkflowIDs []string `json:"workflow_ids"`
}

type InstanceEnvironmentSettings struct {
	Revision     uint64                `json:"revision"`
	Environments []InstanceEnvironment `json:"environments"`
}

type Application struct {
	AccessProjectID     string                  `gorm:"-" json:"access_project_id,omitempty"`
	OwnerProjectID      string                  `gorm:"-" json:"owner_project_id,omitempty"`
	IsShared            bool                    `gorm:"-" json:"is_shared"`
	AssignmentRevision  uint64                  `gorm:"not null;default:0" json:"-"`
	RowID               uint64                  `gorm:"column:id;primaryKey;autoIncrement" json:"row_id"`
	ID                  string                  `gorm:"column:uuid;type:varchar(36);not null;uniqueIndex" json:"id"`
	Name                string                  `gorm:"type:varchar(128);not null;uniqueIndex:ux_applications_department_name,priority:2;uniqueIndex:ux_applications_project_name,priority:2" json:"name"`
	Description         string                  `gorm:"type:varchar(500);not null;default:''" json:"description"`
	RepositoryID        string                  `gorm:"type:varchar(36);not null;index" json:"repository_id"`
	PollIntervalSeconds int                     `gorm:"not null;default:3" json:"poll_interval_seconds"`
	SyncStatus          ApplicationSyncStatus   `gorm:"type:varchar(16);not null;index" json:"sync_status"`
	SyncMessage         string                  `gorm:"type:varchar(255);not null;default:''" json:"sync_message,omitempty"`
	LastCheckedAt       *time.Time              `json:"last_checked_at,omitempty"`
	IsActive            bool                    `gorm:"not null;default:true;index" json:"is_active"`
	DepartmentID        string                  `gorm:"type:varchar(36);not null;default:'00000000-0000-0000-0000-000000000001';index;uniqueIndex:ux_applications_department_name,priority:1" json:"department_id"`
	ProjectID           string                  `gorm:"type:varchar(36);not null;default:'';index;uniqueIndex:ux_applications_project_name,priority:1" json:"project_id"`
	CreatedBy           string                  `gorm:"type:varchar(36);not null;index" json:"created_by"`
	CreatedAt           time.Time               `gorm:"not null" json:"created_at"`
	UpdatedAt           time.Time               `gorm:"not null" json:"updated_at"`
	DeletedAt           gorm.DeletedAt          `gorm:"index" json:"-"`
	Repository          GitRepository           `gorm:"foreignKey:RepositoryID;references:ID" json:"repository,omitempty"`
	Workflows           []ReleaseWorkflow       `gorm:"foreignKey:ApplicationID;references:ID" json:"workflows"`
	Repositories        []ApplicationRepository `gorm:"foreignKey:ApplicationID;references:ID" json:"-"`

	InstanceEnvironments InstanceEnvironmentSettings `gorm:"serializer:json;type:text" json:"-"`

	// Workflow 只为包内旧测试和渐进迁移保留，不参与持久化或接口序列化；
	// 业务代码必须通过 Workflows 或明确的 workflow_id 访问流水线。
	Workflow           *ReleaseWorkflow         `gorm:"-" json:"-"`
	WorkflowTemplateID string                   `gorm:"-" json:"-"`
	WorkflowTemplate   *ReleaseWorkflowTemplate `gorm:"-" json:"-"`
}

func (Application) TableName() string { return "applications" }

type PipelineRunStatus string

const (
	PipelineRunDetected         PipelineRunStatus = "detected"
	PipelineRunReady            PipelineRunStatus = "ready"
	PipelineRunBlocked          PipelineRunStatus = "blocked"
	PipelineRunAwaitingApproval PipelineRunStatus = "awaiting_approval"
	PipelineRunRunning          PipelineRunStatus = "running"
	PipelineRunSucceeded        PipelineRunStatus = "succeeded"
	PipelineRunFailed           PipelineRunStatus = "failed"
	PipelineRunSkipped          PipelineRunStatus = "skipped"
	PipelineRunCanceled         PipelineRunStatus = "canceled"
)

// PipelineRunGraph 是运行列表使用的只读结构化流程快照。
// 它保持代码源、阶段和任务顺序，但不暴露执行方案中的敏感配置。
type PipelineRunGraph struct {
	SchemaVersion uint16                  `json:"schema_version"`
	Source        PipelineRunGraphNode    `json:"source"`
	Stages        []PipelineRunGraphStage `json:"stages"`
}

type PipelineRunGraphStage struct {
	Batches [][]string             `json:"batches,omitempty"`
	ID      string                 `json:"id"`
	Name    string                 `json:"name"`
	Tasks   []PipelineRunGraphNode `json:"tasks"`
	Timing  *PipelineStageTiming   `json:"timing,omitempty"`
}

// PipelineStageTiming 由本次运行的任务记录聚合，不修改流程快照或持久化结构。
type PipelineStageTiming struct {
	State      string     `json:"state"`
	StartedAt  *time.Time `json:"started_at,omitempty"`
	FinishedAt *time.Time `json:"finished_at,omitempty"`
	DurationMS *int64     `json:"duration_ms"`
	Running    bool       `json:"running"`
}

type PipelineRunGraphNode struct {
	ID                string           `json:"id"`
	Type              WorkflowNodeType `json:"type"`
	Name              string           `json:"name"`
	Environment       string           `json:"environment,omitempty"`
	EnvironmentID     string           `json:"environment_id,omitempty"`
	ExecutionTaskName string           `json:"execution_task_name,omitempty"`
	ExecutionHostName string           `json:"execution_host_name,omitempty"`
	ExecutionHostID   string           `json:"execution_host_id,omitempty"`
}

// PipelineRunSelectedArtifact 只表示本次运行明确选择的历史或手工上传制品。
// 当前运行自身构建产生的 Artifact 不填入该字段，避免界面把代码构建误报为制品复用。
type PipelineRunSelectedArtifact struct {
	ID     string       `json:"id"`
	Name   string       `json:"name"`
	Kind   ArtifactKind `json:"kind"`
	Digest string       `json:"digest"`
}

type PipelineRun struct {
	RowID         uint64 `gorm:"column:id;primaryKey;autoIncrement" json:"row_id"`
	ID            string `gorm:"column:uuid;type:varchar(36);not null;uniqueIndex" json:"id"`
	DepartmentID  string `gorm:"type:varchar(36);not null;default:'00000000-0000-0000-0000-000000000001';index" json:"department_id"`
	ProjectID     string `gorm:"type:varchar(36);not null;default:'';index" json:"project_id"`
	ApplicationID string `gorm:"type:varchar(36);not null;index" json:"application_id"`

	AccessProjectID                string `gorm:"type:varchar(36);not null;default:'';index" json:"-"`
	ApplicationProjectAssignmentID string `gorm:"type:varchar(36);not null;default:'';index" json:"-"`

	ReleasePlanExecutionID     string                        `gorm:"type:varchar(36);not null;default:'';index" json:"release_plan_execution_id,omitempty"`
	ReleasePlanExecutionItemID string                        `gorm:"type:varchar(36);not null;default:'';index" json:"release_plan_execution_item_id,omitempty"`
	ReleasePlanID              string                        `gorm:"-" json:"release_plan_id,omitempty"`
	Trigger                    string                        `gorm:"type:varchar(24);not null;index" json:"trigger"`
	TriggerAction              string                        `gorm:"type:varchar(16);not null;default:'';index" json:"trigger_action,omitempty"`
	SourceBranch               string                        `gorm:"type:varchar(255);not null;default:''" json:"source_branch,omitempty"`
	TargetBranch               string                        `gorm:"type:varchar(255);not null;default:''" json:"target_branch,omitempty"`
	EventDedupKey              *string                       `gorm:"type:varchar(64);uniqueIndex" json:"-"`
	Ref                        string                        `gorm:"type:varchar(512);not null" json:"ref"`
	CommitSHA                  string                        `gorm:"type:varchar(64);not null" json:"commit_sha"`
	CommitMessage              string                        `gorm:"type:varchar(255);not null;default:''" json:"commit_message,omitempty"`
	CommitMessageFull          string                        `gorm:"-" json:"commit_message_full,omitempty"`
	CommitAuthor               string                        `gorm:"-" json:"commit_author,omitempty"`
	Status                     PipelineRunStatus             `gorm:"type:varchar(32);not null;index" json:"status"`
	Stage                      string                        `gorm:"type:varchar(32);not null" json:"stage"`
	Environment                string                        `gorm:"type:varchar(16);not null;default:'';index" json:"environment,omitempty"`
	WorkflowID                 string                        `gorm:"type:varchar(36);not null;default:'';index" json:"workflow_id,omitempty"`
	WorkflowRevision           uint64                        `gorm:"not null;default:0" json:"workflow_revision,omitempty"`
	RetryOfID                  string                        `gorm:"type:varchar(36);not null;default:'';index" json:"retry_of_id,omitempty"`
	CurrentNodeID              string                        `gorm:"type:varchar(64);not null;default:'';index" json:"current_node_id,omitempty"`
	WorkflowSnapshot           string                        `gorm:"type:text;not null" json:"-"`
	ExecutionJobID             string                        `gorm:"type:varchar(36);not null;default:'';index" json:"execution_job_id,omitempty"`
	LogBytes                   uint64                        `gorm:"not null;default:0" json:"-"`
	LogTruncated               bool                          `gorm:"not null;default:false" json:"-"`
	ArtifactID                 string                        `gorm:"type:varchar(36);not null;default:'';index" json:"artifact_id,omitempty"`
	DeploymentID               string                        `gorm:"type:varchar(36);not null;default:'';index" json:"deployment_id,omitempty"`
	Image                      string                        `gorm:"type:varchar(1024);not null;default:''" json:"image,omitempty"`
	Message                    string                        `gorm:"type:varchar(255);not null;default:''" json:"message,omitempty"`
	CreatedBy                  string                        `gorm:"type:varchar(36);not null;default:'';index" json:"created_by,omitempty"`
	ApprovedBy                 *string                       `gorm:"type:varchar(36);index" json:"approved_by,omitempty"`
	ApprovedAt                 *time.Time                    `json:"approved_at,omitempty"`
	ApprovalRequired           bool                          `gorm:"-" json:"approval_required"`
	RetryAllowed               bool                          `gorm:"-" json:"retry_allowed"`
	CurrentNodeName            string                        `gorm:"-" json:"current_node_name,omitempty"`
	ExecutionGraph             *PipelineRunGraph             `gorm:"-" json:"execution_graph,omitempty"`
	Timing                     *PipelineStageTiming          `gorm:"-" json:"timing,omitempty"`
	SelectedArtifact           *PipelineRunSelectedArtifact  `gorm:"-" json:"selected_artifact,omitempty"`
	SelectedArtifacts          []PipelineRunSelectedArtifact `gorm:"-" json:"selected_artifacts,omitempty"`
	StatusWriteback            bool                          `gorm:"not null;default:false;index" json:"status_writeback"`
	RepositoryCheckState       string                        `gorm:"type:varchar(16);not null;default:''" json:"repository_check_state"`
	NodeExecution              bool                          `gorm:"-" json:"-"`
	CreatedAt                  time.Time                     `gorm:"not null;index" json:"created_at"`
	UpdatedAt                  time.Time                     `gorm:"not null" json:"updated_at"`
	Application                Application                   `gorm:"foreignKey:ApplicationID;references:ID" json:"application,omitempty"`
	Repositories               []PipelineRunRepository       `gorm:"foreignKey:PipelineRunID;references:ID" json:"repositories"`
}

func (PipelineRun) TableName() string { return "pipeline_runs" }

// ShortCommitSHA 用于内置环境变量，运行身份和代码检出继续使用完整 CommitSHA。
func (run PipelineRun) ShortCommitSHA() string {
	commit := strings.TrimSpace(run.CommitSHA)
	return commit[:min(len(commit), 12)]
}

// GitTag 返回固定运行版本，不读取当前仓库或已修改的流水线。
func (run PipelineRun) GitTag() string {
	if tag, tagged := strings.CutPrefix(run.Ref, "refs/tags/"); tagged && tag != "" {
		return tag
	}
	return run.ShortCommitSHA()
}

// PipelineRunLog 是流水线运行的追加式日志。自增 ID 同时作为跨数据库兼容的游标，
// WebSocket 重连时可以从最后一条继续读取，避免重复或遗漏构建输出。
type PipelineRunLog struct {
	NodeID        string    `gorm:"type:varchar(64);not null;default:'';index" json:"node_id,omitempty"`
	ID            uint64    `gorm:"primaryKey;autoIncrement;index:idx_pipeline_run_log_cursor,priority:2" json:"id"`
	PipelineRunID string    `gorm:"type:varchar(36);not null;index:idx_pipeline_run_log_cursor,priority:1" json:"pipeline_run_id"`
	Stage         string    `gorm:"type:varchar(32);not null;default:'';index" json:"stage"`
	Level         string    `gorm:"type:varchar(16);not null;default:'info'" json:"level"`
	Message       string    `gorm:"type:text;not null" json:"message"`
	CreatedAt     time.Time `gorm:"not null;index" json:"created_at"`
}

func (PipelineRunLog) TableName() string { return "pipeline_run_logs" }

type PipelineRunRepositoryStatus string

const (
	PipelineRunRepositoryPending   PipelineRunRepositoryStatus = "pending"
	PipelineRunRepositoryReady     PipelineRunRepositoryStatus = "ready"
	PipelineRunRepositorySucceeded PipelineRunRepositoryStatus = "succeeded"
	PipelineRunRepositoryFailed    PipelineRunRepositoryStatus = "failed"
)

// PipelineRunRepository 保存运行创建时的仓库、版本和方案，后续修改应用配置不影响此记录。
type PipelineRunRepository struct {
	RowID                        uint64                      `gorm:"column:id;primaryKey;autoIncrement" json:"row_id"`
	ID                           string                      `gorm:"column:uuid;type:varchar(36);not null;uniqueIndex" json:"id"`
	PipelineRunID                string                      `gorm:"type:varchar(36);not null;index;uniqueIndex:idx_run_repository,priority:1" json:"pipeline_run_id"`
	RepositoryID                 string                      `gorm:"type:varchar(36);not null;index;uniqueIndex:idx_run_repository,priority:2" json:"repository_id"`
	SortOrder                    int                         `gorm:"not null;default:0;index" json:"sort_order"`
	Ref                          string                      `gorm:"type:varchar(512);not null;default:''" json:"ref,omitempty"`
	CommitSHA                    string                      `gorm:"type:varchar(64);not null;default:''" json:"commit_sha,omitempty"`
	BuildPlanID                  string                      `gorm:"type:varchar(36);not null;default:'';index" json:"build_plan_id,omitempty"`
	ImageRegistryID              string                      `gorm:"type:varchar(36);not null;default:'';index" json:"image_registry_id,omitempty"`
	DeploymentPlanID             string                      `gorm:"column:release_plan_id;type:varchar(36);not null;default:'';index" json:"deployment_plan_id,omitempty"`
	DeploymentPlanKind           DeploymentPlanKind          `gorm:"type:varchar(16);not null;default:''" json:"deployment_plan_kind,omitempty"`
	DeploymentPlanScript         string                      `gorm:"type:text;not null" json:"-"`
	DeploymentPlanTimeoutSeconds int                         `gorm:"not null;default:0" json:"deployment_plan_timeout_seconds,omitempty"`
	DeploymentPlanDigest         string                      `gorm:"type:varchar(64);not null;default:''" json:"deployment_plan_digest,omitempty"`
	Status                       PipelineRunRepositoryStatus `gorm:"type:varchar(16);not null;default:'pending';index" json:"status"`
	CreatedAt                    time.Time                   `gorm:"not null" json:"created_at"`
	UpdatedAt                    time.Time                   `gorm:"not null" json:"updated_at"`
	Repository                   GitRepository               `gorm:"foreignKey:RepositoryID;references:ID" json:"repository"`
	BuildPlan                    *BuildPlan                  `gorm:"foreignKey:BuildPlanID;references:ID;-:migration" json:"build_plan,omitempty"`
	ImageRegistry                *ImageRegistry              `gorm:"foreignKey:ImageRegistryID;references:ID;-:migration" json:"image_registry,omitempty"`
	DeploymentPlan               *DeploymentPlan             `gorm:"foreignKey:DeploymentPlanID;references:ID;-:migration" json:"deployment_plan,omitempty"`
}

func (PipelineRunRepository) TableName() string { return "pipeline_run_repositories" }
