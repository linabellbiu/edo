package pipeline

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"path"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"edo/internal/access"
	"edo/internal/cicd"
	"edo/internal/configfile"
	projectdatabase "edo/internal/database"
	"edo/internal/deployment"
	"edo/internal/dockerengine"
	"edo/internal/envtext"
	"edo/internal/model"
	"edo/internal/repository"
	"edo/internal/shellcheck"
	"edo/internal/task"
)

const defaultWorkflowTagPattern = "v*"

var (
	ErrInvalidWorkflow                = errors.New("流水线配置存在错误，请先修正代码源、阶段和任务")
	ErrWorkflowNotFound               = errors.New("应用流水线不存在")
	ErrWorkflowExists                 = errors.New("应用内已存在同名流水线")
	ErrWorkflowInUse                  = errors.New("流水线正在执行，不能删除")
	ErrWorkflowRevisionConflict       = errors.New("应用流水线已被其他人修改，请刷新后再保存")
	ErrWorkflowNotActive              = errors.New("应用流水线尚未启用")
	ErrInvalidWorkflowTransition      = errors.New("当前任务不能这样推进")
	ErrWorkflowApprovalRequired       = errors.New("该流水线运行需要先完成审核")
	ErrWorkflowSelfApproval           = errors.New("执行申请人不能审核自己的流水线运行")
	ErrPipelineRunNotFound            = errors.New("流水线运行不存在")
	ErrPipelineRunNotRetryable        = errors.New("仅失败运行或已开启手动执行的成功运行可以重新执行")
	ErrRetryArtifactInvalid           = errors.New("所选制品不是原运行已构建或已使用的可用制品，请重新选择")
	ErrRetryArtifactsUnavailable      = errors.New("该次运行固定的版本没有可沿用的可用制品，请按固定版本重新构建")
	ErrRetrySnapshotChanged           = errors.New("流水线配置已变化，请重新确认后再执行")
	ErrPipelineRunAwaitingReleasePlan = errors.New("流水线运行由发布计划统一调度")
)

type WorkflowInput struct {
	ReusableDeploymentPlanName string
	SaveOnly                   bool
	TaskID                     string
	SchemaVersion              uint16
	Name                       string
	Revision                   uint64
	Activate                   bool
	Source                     model.WorkflowNode
	Stages                     []model.WorkflowStage
}

type WorkflowCreateInput struct {
	Name                     string
	WorkflowTemplateID       string
	PresetKey                string
	Draft                    bool
	ComposePath              string
	ExpectedTemplateRevision uint64
}

type WorkflowIssue struct {
	Code    string `json:"code"`
	Message string `json:"message"`
	NodeID  string `json:"node_id,omitempty"`
	StageID string `json:"stage_id,omitempty"`
}

type WorkflowResult struct {
	ReusableDeploymentPlanID string                 `json:"reusable_deployment_plan_id,omitempty"`
	Workflow                 *model.ReleaseWorkflow `json:"workflow"`
	Valid                    bool                   `json:"valid"`
	Issues                   []WorkflowIssue        `json:"issues"`
	// BuildImages 与 BuildArtifacts 是构建任务静态确定的产物名称，部署阶段据此提供下拉选择。
	BuildImages    []WorkflowBuildImage    `json:"build_images"`
	BuildArtifacts []WorkflowBuildArtifact `json:"build_artifacts"`
}

type workflowSnapshot struct {
	TaskFailures                     map[string]string                           `json:"task_failures,omitempty"`
	TaskDiagnostics                  map[string]workflowTaskDiagnostic           `json:"task_diagnostics,omitempty"`
	DefaultTerminalTools             bool                                        `json:"default_terminal_tools,omitempty"`
	DefaultContainerInit             bool                                        `json:"default_container_init,omitempty"`
	PreserveComposeImageReferences   bool                                        `json:"preserve_compose_image_references,omitempty"`
	ImageTagIncludesName             bool                                        `json:"image_tag_includes_name,omitempty"` // 仅恢复曾使用完整镜像引用的历史运行。
	IndependentDeploymentImages      bool                                        `json:"independent_deployment_images,omitempty"`
	ExplicitDeploymentRegistries     bool                                        `json:"explicit_deployment_registries,omitempty"`
	DeferredKubernetesRegistryImages bool                                        `json:"deferred_kubernetes_registry_images,omitempty"`
	RegistryInputs                   map[string][]workflowRegistryInput          `json:"registry_inputs,omitempty"`
	ApplicationConfigDirectory       string                                      `json:"application_config_directory,omitempty"`
	DirectConfigurationPaths         bool                                        `json:"direct_configuration_paths,omitempty"`
	ConfigurationBindings            map[string][]model.DeploymentConfigBinding  `json:"configuration_bindings,omitempty"`
	ExecutionVersion                 int                                         `json:"execution_version,omitempty"`
	VariableBindings                 map[string][]model.DeliveryVariableBinding  `json:"variable_bindings,omitempty"`
	ReleasePolicies                  map[string]model.EnvironmentReleasePolicy   `json:"release_policies,omitempty"`
	AuthorityID                      string                                      `json:"authority_id,omitempty"`
	SchemaVersion                    uint16                                      `json:"schema_version"`
	Source                           model.WorkflowNode                          `json:"source"`
	Stages                           []model.WorkflowStage                       `json:"stages"`
	BuildPlans                       map[string]workflowBuildPlanSnapshot        `json:"build_plans,omitempty"`
	DeploymentPlans                  map[string]workflowDeploymentPlanSnapshot   `json:"deployment_plans,omitempty"`
	DeploymentTargets                map[string]workflowDeploymentTargetSnapshot `json:"deployment_targets,omitempty"`
	ApprovalEnabled                  bool                                        `json:"approval_enabled"`
}

type workflowBuildPlanSnapshot struct {
	Workspace        bool                        `json:"workspace,omitempty"`
	Outputs          []model.WorkflowBuildOutput `json:"outputs,omitempty"`
	ID               string                      `json:"id"`
	Kind             model.BuildPlanKind         `json:"kind"`
	ConfigVersion    uint16                      `json:"config_version"`
	Script           string                      `json:"script,omitempty"`
	DockerfilePath   string                      `json:"dockerfile_path,omitempty"`
	ContextPath      string                      `json:"context_path"`
	WorkingDirectory string                      `json:"working_directory"`
	ArtifactPath     string                      `json:"artifact_path,omitempty"`
	RuntimeImage     string                      `json:"runtime_image,omitempty"`
	ImageRegistryID  string                      `json:"image_registry_id,omitempty"`
	TargetStage      string                      `json:"target_stage,omitempty"`
	// Platform 冻结本次运行的任务覆盖值或方案平台，默认 linux/amd64。
	Platform             string            `json:"platform,omitempty"`
	Pull                 bool              `json:"pull"`
	CacheEnabled         bool              `json:"cache_enabled"`
	BuildArgs            map[string]string `json:"build_args,omitempty"`
	EnvironmentVariables map[string]string `json:"environment_variables,omitempty"`
	TimeoutSeconds       int               `json:"timeout_seconds"`
}

type workflowDeploymentPlanSnapshot struct {
	SourcePlanID   string                              `json:"source_plan_id,omitempty"`
	Kubernetes     *model.KubernetesDeploymentSettings `json:"kubernetes,omitempty"`
	ID             string                              `json:"id"`
	Kind           model.DeploymentPlanKind            `json:"kind"`
	Script         string                              `json:"script,omitempty"`
	ComposeYAML    string                              `json:"compose_yaml,omitempty"`
	ServiceName    string                              `json:"service_name,omitempty"`
	DockerConfig   model.DockerContainerConfig         `json:"docker_config,omitempty"`
	TimeoutSeconds int                                 `json:"timeout_seconds"`
}

type workflowDeploymentTargetSnapshot struct {
	ProjectID               string                   `json:"project_id,omitempty"`
	ID                      string                   `json:"id"`
	DepartmentID            string                   `json:"department_id,omitempty"`
	Name                    string                   `json:"name"`
	Platform                model.DeploymentPlatform `json:"platform"`
	EnvironmentID           string                   `json:"environment_id,omitempty"`
	HostID                  string                   `json:"host_id,omitempty"`
	Architecture            model.HostArchitecture   `json:"architecture,omitempty"`
	Architectures           []model.HostArchitecture `json:"architectures,omitempty"`
	RuntimeID               string                   `json:"runtime_id,omitempty"`
	WorkingDirectory        string                   `json:"working_directory,omitempty"`
	ManagedWorkingDirectory bool                     `json:"managed_working_directory,omitempty"`
	Namespace               string                   `json:"namespace,omitempty"`
	WorkloadName            string                   `json:"workload_name,omitempty"`
	ContainerName           string                   `json:"container_name,omitempty"`
	RolloutTimeout          int                      `json:"rollout_timeout"`
}

func (s *Service) GetWorkflow(ctx context.Context, applicationID string) (*WorkflowResult, error) {
	application, err := s.FindApplication(ctx, applicationID)
	if err != nil {
		return nil, err
	}
	workflow, err := s.ensureWorkflow(ctx, application)
	if err != nil {
		return nil, err
	}
	if err := s.freezeWorkflowPlanDefaults(ctx, s.db, workflow.Stages); err != nil {
		return nil, err
	}
	return s.workflowResultWithBuildProducts(ctx, application, workflow, workflow.Stages)
}

// workflowResultWithBuildProducts 在流水线结果中带上静态构建产物名称，供部署阶段选择镜像。
func (s *Service) workflowResultWithBuildProducts(ctx context.Context, application *model.Application, workflow *model.ReleaseWorkflow, stages []model.WorkflowStage) (*WorkflowResult, error) {
	issues := s.validateWorkflowWithMode(ctx, application, workflow.SchemaVersion, workflow.Source, stages, workflowValidationConfiguration)
	images, artifacts, buildIssues, err := s.workflowBuildProducts(ctx, application, stages)
	if err != nil {
		return nil, err
	}
	issues = uniqueIssues(append(issues, buildIssues...))
	return &WorkflowResult{
		Workflow: workflow, Valid: len(issues) == 0, Issues: issues,
		BuildImages: images, BuildArtifacts: artifacts,
	}, nil
}

func (s *Service) ListApplicationWorkflows(ctx context.Context, applicationID string) ([]model.ReleaseWorkflow, error) {
	if _, err := s.FindApplication(ctx, applicationID); err != nil {
		return nil, err
	}
	var workflows []model.ReleaseWorkflow
	if err := s.db.WithContext(ctx).Preload("WorkflowTemplate").
		Where("application_id = ?", applicationID).Order("id ASC").Find(&workflows).Error; err != nil {
		if s.logger != nil {
			s.logger.Error("查询应用流水线失败", "operation", "application_workflow_list", "application_id", applicationID, "err", err)
		}
		return nil, errors.New("查询应用流水线失败")
	}
	return workflows, nil
}

func (s *Service) FindApplicationWorkflow(ctx context.Context, applicationID, workflowID string) (*model.ReleaseWorkflow, error) {
	applicationID, workflowID = strings.TrimSpace(applicationID), strings.TrimSpace(workflowID)
	if applicationID == "" || workflowID == "" {
		return nil, ErrWorkflowNotFound
	}
	var workflow model.ReleaseWorkflow
	err := s.db.WithContext(ctx).Preload("WorkflowTemplate").
		First(&workflow, "uuid = ? AND application_id = ?", workflowID, applicationID).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, ErrWorkflowNotFound
	}
	if err != nil {
		if s.logger != nil {
			s.logger.Error("查询应用流水线失败", "operation", "application_workflow_find", "application_id", applicationID, "workflow_id", workflowID, "err", err)
		}
		return nil, errors.New("查询应用流水线失败")
	}
	return &workflow, nil
}

func (s *Service) GetApplicationWorkflow(ctx context.Context, applicationID, workflowID string) (*WorkflowResult, error) {
	application, err := s.FindApplication(ctx, applicationID)
	if err != nil {
		return nil, err
	}
	workflow, err := s.FindApplicationWorkflow(ctx, applicationID, workflowID)
	if err != nil {
		return nil, err
	}
	if err := s.freezeWorkflowPlanDefaults(ctx, s.db, workflow.Stages); err != nil {
		return nil, err
	}
	return s.workflowResultWithBuildProducts(ctx, application, workflow, workflow.Stages)
}

func (s *Service) CreateApplicationWorkflow(
	ctx context.Context,
	applicationID, actorID string,
	input WorkflowCreateInput,
) (*WorkflowResult, error) {
	application, err := s.FindApplication(ctx, applicationID)
	if err != nil {
		return nil, err
	}
	input.Name = strings.TrimSpace(input.Name)
	input.WorkflowTemplateID = strings.TrimSpace(input.WorkflowTemplateID)
	input.PresetKey = strings.ToLower(strings.TrimSpace(input.PresetKey))
	if access.ApplicationExecutionAccessFromContext(ctx) != (access.ApplicationExecutionAccess{}) && input.WorkflowTemplateID != "" {
		return nil, s.workflowMutationError(ctx, "shared_workflow_template_binding", applicationID, "", ErrAssignedApplicationResource)
	}
	if err := s.ValidateApplicationProjectResourceInputs(ctx, applicationID, map[string][]string{"workflow_template": {input.WorkflowTemplateID}}); err != nil {
		return nil, err
	}
	if input.Name != "" && !validResourceName(input.Name) {
		return nil, ErrInvalidWorkflow
	}
	if input.WorkflowTemplateID != "" && input.PresetKey != "" {
		return nil, ErrInvalidWorkflow
	}
	now := time.Now().UTC()
	copyApplication := *application
	copyApplication.WorkflowTemplateID = input.WorkflowTemplateID
	workflow, err := s.newApplicationWorkflow(ctx, &copyApplication, actorID, now)
	if err != nil {
		return nil, err
	}
	if input.PresetKey != "" {
		if err := applyWorkflowPreset(workflow, input.PresetKey); err != nil {
			return nil, err
		}
	}
	if err := s.configureDeliveryDraft(ctx, applicationID, workflow, input); err != nil {
		return nil, err
	}
	if err := s.freezeWorkflowPlanDefaults(ctx, s.db, workflow.Stages); err != nil {
		return nil, err
	}

	if err := s.validateWorkflowProjectResourceInputs(ctx, applicationID, workflow.Source, workflow.Stages); err != nil {
		return nil, err
	}

	err = s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := lockWorkflowApplication(tx, application.ID); err != nil {
			return err
		}
		if err := s.authorizeAssignedApplicationMutation(ctx, tx, application.ID, actorID, "workflow.create"); err != nil {
			return err
		}
		if err := (&Service{db: tx, logger: s.logger}).ValidateApplicationProjectResourceInputs(ctx, applicationID, map[string][]string{"workflow_template": {input.WorkflowTemplateID}}); err != nil {
			return err
		}
		if input.ExpectedTemplateRevision != 0 {
			var current model.ReleaseWorkflowTemplate
			if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Select("revision").Where("uuid = ? AND is_active = ?", input.WorkflowTemplateID, true).First(&current).Error; err != nil {
				if errors.Is(err, gorm.ErrRecordNotFound) {
					return ErrWorkflowRevisionConflict
				}
				return err
			}
			if current.Revision != input.ExpectedTemplateRevision {
				return ErrWorkflowRevisionConflict
			}
		}
		if err := lockApplicationProjectReferences(ctx, tx); err != nil {
			return err
		}
		validator := &Service{db: tx, logger: s.logger}
		if s.docker != nil {
			validator.docker = s.docker.WithTransaction(tx)
		}
		if err := validator.validateWorkflowProjectResourceInputs(ctx, applicationID, workflow.Source, workflow.Stages); err != nil {
			return err
		}
		if input.Name != "" {
			workflow.Name = input.Name
		} else {
			var err error
			workflow.Name, err = s.nextApplicationWorkflowName(ctx, tx, application.ID, "", workflow.Name)
			if err != nil {
				return err
			}
		}
		if err := workflowNameAvailable(tx, application.ID, "", workflow.Name); err != nil {
			return err
		}
		return tx.Create(workflow).Error
	})
	if err != nil {
		if errors.Is(err, gorm.ErrDuplicatedKey) {
			err = ErrWorkflowExists
		}
		return nil, s.workflowMutationError(ctx, "application_workflow_create", application.ID, workflow.ID, err)
	}
	if err := s.freezeWorkflowPlanDefaults(ctx, s.db, workflow.Stages); err != nil {
		return nil, err
	}
	issues := s.validateWorkflow(ctx, application, workflow.SchemaVersion, workflow.Source, workflow.Stages)
	return &WorkflowResult{Workflow: workflow, Valid: len(issues) == 0, Issues: issues}, nil
}

func (s *Service) nextApplicationWorkflowName(ctx context.Context, db *gorm.DB, applicationID, workflowID, base string) (string, error) {
	var names []string
	query := db.WithContext(ctx).Model(&model.ReleaseWorkflow{}).Clauses(clause.Locking{Strength: "UPDATE"}).
		Where("application_id = ?", applicationID)
	if workflowID != "" {
		query = query.Where("uuid <> ?", workflowID)
	}
	if err := query.Pluck("name", &names).Error; err != nil {
		if s.logger != nil {
			s.logger.Error("生成应用流水线默认名称失败", "operation", "application_workflow_name", "application_id", applicationID, "err", err)
		}
		return "", errors.New("创建应用流水线失败")
	}
	used := make(map[string]struct{}, len(names))
	for _, name := range names {
		used[name] = struct{}{}
	}
	baseRunes := []rune(base)
	if len(baseRunes) > 128 {
		baseRunes = baseRunes[:128]
		base = string(baseRunes)
	}
	if _, exists := used[base]; !exists {
		return base, nil
	}
	for suffix := 2; ; suffix++ {
		ending := fmt.Sprintf(" %d", suffix)
		prefix := baseRunes
		if maximum := 128 - utf8.RuneCountInString(ending); len(prefix) > maximum {
			prefix = prefix[:maximum]
		}
		candidate := string(prefix) + ending
		if _, exists := used[candidate]; !exists {
			return candidate, nil
		}
	}
}

func (s *Service) ValidateWorkflow(ctx context.Context, applicationID string, input WorkflowInput) (*WorkflowResult, error) {
	application, err := s.FindApplication(ctx, applicationID)
	if err != nil {
		return nil, err
	}
	if err := sanitizeWorkflowInput(&input); err != nil {
		return nil, err
	}
	if err := s.validateWorkflowProjectResourceInputs(ctx, application.ID, input.Source, input.Stages); err != nil {
		return nil, err
	}
	if err := s.freezeWorkflowPlanDefaults(ctx, s.db, input.Stages); err != nil {
		return nil, err
	}
	issues := s.validateWorkflow(ctx, application, input.SchemaVersion, input.Source, input.Stages)
	return &WorkflowResult{Workflow: &model.ReleaseWorkflow{
		ApplicationID: application.ID, SchemaVersion: input.SchemaVersion,
		Name: input.Name, Revision: input.Revision, Source: input.Source, Stages: input.Stages,
	}, Valid: len(issues) == 0, Issues: issues}, nil
}

func (s *Service) ValidateApplicationWorkflow(ctx context.Context, applicationID, workflowID string, input WorkflowInput) (*WorkflowResult, error) {
	application, err := s.FindApplication(ctx, applicationID)
	if err != nil {
		return nil, err
	}
	workflow, err := s.FindApplicationWorkflow(ctx, applicationID, workflowID)
	if err != nil {
		return nil, err
	}
	if err := sanitizeWorkflowInput(&input); err != nil {
		return nil, err
	}
	if err := s.validateWorkflowProjectResourceInputs(ctx, application.ID, input.Source, input.Stages); err != nil {
		return nil, err
	}
	if err := s.freezeWorkflowPlanDefaults(ctx, s.db, input.Stages); err != nil {
		return nil, err
	}
	issues := s.validateWorkflow(ctx, application, input.SchemaVersion, input.Source, input.Stages)
	return &WorkflowResult{Workflow: &model.ReleaseWorkflow{
		ID: workflow.ID, ApplicationID: application.ID, SchemaVersion: input.SchemaVersion,
		Name: input.Name, Revision: input.Revision, Source: input.Source, Stages: input.Stages,
	}, Valid: len(issues) == 0, Issues: issues}, nil
}

func (s *Service) SaveWorkflow(ctx context.Context, applicationID, actorID string, input WorkflowInput) (*WorkflowResult, error) {
	application, err := s.FindApplication(ctx, applicationID)
	if err != nil {
		return nil, err
	}
	workflow, err := s.ensureWorkflow(ctx, application)
	if err != nil {
		return nil, err
	}
	return s.SaveApplicationWorkflow(ctx, applicationID, workflow.ID, actorID, input)
}

func (s *Service) SaveApplicationWorkflow(ctx context.Context, applicationID, workflowID, actorID string, input WorkflowInput) (*WorkflowResult, error) {
	shared := access.ApplicationExecutionAccessFromContext(ctx) != (access.ApplicationExecutionAccess{})
	if shared && strings.TrimSpace(input.ReusableDeploymentPlanName) != "" {
		return nil, s.workflowMutationError(ctx, "shared_workflow_reusable_plan", applicationID, workflowID, ErrAssignedApplicationResource)
	}
	application, err := s.FindApplication(ctx, applicationID)
	if err != nil {
		return nil, err
	}
	workflow, err := s.FindApplicationWorkflow(ctx, applicationID, workflowID)
	if err != nil {
		return nil, err
	}
	if input.TaskID != "" {
		input.Name = workflow.Name
		if err := isolateWorkflowTaskSave(&input, workflow.Source, workflow.Stages); err != nil {
			return nil, s.workflowMutationError(ctx, "workflow_task_save", applicationID, workflowID, err)
		}
	}
	if err := sanitizeWorkflowInput(&input); err != nil {
		return nil, err
	}
	retainWorkflowPlanSnapshots(input.Stages, workflow.Stages)
	if err := s.validateWorkflowProjectResourceInputs(ctx, application.ID, input.Source, input.Stages); err != nil {
		return nil, s.workflowMutationError(ctx, "workflow_project_resources", applicationID, workflowID, err)
	}
	if shared {
		if err := s.ValidateAssignedWorkflowResources(ctx, application.ID, input.Source, input.Stages); err != nil {
			return nil, s.workflowMutationError(ctx, "shared_workflow_resources", applicationID, workflowID, err)
		}
	}

	if err := s.freezeWorkflowPlanDefaults(ctx, s.db, workflowSaveStages(input)); err != nil {
		return nil, err
	}
	mode := workflowValidationConfiguration
	if input.Activate {
		mode = workflowValidationTargets
	}
	issues := s.validateWorkflowWithMode(ctx, application, input.SchemaVersion, input.Source, input.Stages, mode)
	saveIssues := workflowTaskSaveIssues(input, issues)
	if hasWorkflowIssue(saveIssues, "deployment_override_permission_denied") {
		return &WorkflowResult{Valid: false, Issues: saveIssues}, ErrKubernetesTemplatePermission
	}
	if len(saveIssues) > 0 && (input.Activate || hasWorkflowSaveBlockingIssue(saveIssues)) {
		return &WorkflowResult{Workflow: &model.ReleaseWorkflow{
			ID: workflow.ID, ApplicationID: application.ID, SchemaVersion: input.SchemaVersion,
			Name: input.Name, Revision: input.Revision, Source: input.Source, Stages: input.Stages,
		}, Valid: false, Issues: saveIssues}, ErrInvalidWorkflow
	}

	now := time.Now().UTC()
	sourceJSON, err := json.Marshal(input.Source)
	if err != nil {
		return nil, ErrInvalidWorkflow
	}
	stagesJSON, err := json.Marshal(input.Stages)
	if err != nil {
		return nil, ErrInvalidWorkflow
	}
	var saved model.ReleaseWorkflow
	var reusablePlanID string
	err = s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := lockWorkflowApplication(tx, application.ID); err != nil {
			return err
		}
		if err := s.authorizeAssignedApplicationMutation(ctx, tx, application.ID, actorID, "workflow.update"); err != nil {
			return err
		}
		if err := lockApplicationProjectReferences(ctx, tx); err != nil {
			return err
		}
		var existing model.ReleaseWorkflow
		err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&existing, "uuid = ? AND application_id = ?", workflow.ID, application.ID).Error
		if err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrWorkflowNotFound
			}
			return err
		}
		if input.Revision != existing.Revision {
			return ErrWorkflowRevisionConflict
		}
		if shared && (workflowHasTaskType(existing.Stages, model.WorkflowNodeRegisterDomain) || workflowHasTaskType(input.Stages, model.WorkflowNodeRegisterDomain)) {
			return ErrAssignedApplicationResource
		}
		retainWorkflowPlanSnapshots(input.Stages, existing.Stages)
		validator := &Service{db: tx, logger: s.logger}
		if s.docker != nil {
			validator.docker = s.docker.WithTransaction(tx)
		}
		if err := validator.validateWorkflowProjectResourceInputs(ctx, application.ID, input.Source, input.Stages); err != nil {
			return err
		}
		if shared {
			// 只复用资源验证所需依赖，所有 SQL 留在持有应用写锁的事务内。
			validator := &Service{db: tx, logger: s.logger}
			if s.docker != nil {
				validator.docker = s.docker.WithTransaction(tx)
			}
			if err := validator.ValidateAssignedWorkflowResources(ctx, application.ID, input.Source, input.Stages); err != nil {
				return err
			}
		}
		if err := s.validateWorkflowNetworkChanges(ctx, tx, existing.Stages, input.Stages); err != nil {
			return err
		}
		stagesJSON, err = json.Marshal(input.Stages)
		if err != nil {
			return ErrInvalidWorkflow
		}
		if err := workflowNameAvailable(tx, application.ID, existing.ID, input.Name); err != nil {
			return err
		}
		result := tx.Model(&model.ReleaseWorkflow{}).
			Where("uuid = ? AND revision = ?", existing.ID, existing.Revision).
			Updates(map[string]any{
				"schema_version": input.SchemaVersion, "name": input.Name,
				"source": string(sourceJSON), "stages": string(stagesJSON), "is_active": workflowActiveAfterSave(existing.IsActive, input),
				"workflow_template_id": "", "workflow_template_revision": 0,
				"revision": existing.Revision + 1, "updated_by": actorID, "updated_at": now,
			})
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected != 1 {
			return ErrWorkflowRevisionConflict
		}
		if err := releaseRemovedDomainTasks(tx, existing, input.Stages, now); err != nil {
			return err
		}
		reusablePlanID, err = s.saveDeploymentShortcut(ctx, tx, actorID, input)
		if err != nil {
			return err
		}
		return tx.First(&saved, "uuid = ?", existing.ID).Error
	})
	if err != nil {
		return nil, s.workflowMutationError(ctx, "application_workflow_save", application.ID, workflow.ID, err)
	}
	images, artifacts, buildIssues, buildErr := s.workflowBuildProducts(ctx, application, saved.Stages)
	if buildErr != nil {
		return nil, buildErr
	}
	issues = uniqueIssues(append(issues, buildIssues...))
	return &WorkflowResult{
		ReusableDeploymentPlanID: reusablePlanID,
		Workflow:                 &saved, Valid: len(issues) == 0, Issues: issues,
		BuildImages: images, BuildArtifacts: artifacts,
	}, nil
}

func (s *Service) DeleteApplicationWorkflow(ctx context.Context, applicationID, workflowID string) error {
	workflow, err := s.FindApplicationWorkflow(ctx, applicationID, workflowID)
	if err != nil {
		return err
	}
	scope, _ := projectdatabase.DepartmentScopeFromContext(ctx)
	err = s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := lockWorkflowApplication(tx, workflow.ApplicationID); err != nil {
			return err
		}
		if err := s.authorizeAssignedApplicationMutation(ctx, tx, workflow.ApplicationID, scope.UserID, "workflow.delete"); err != nil {
			return err
		}
		var running int64
		if err := tx.Model(&model.PipelineRun{}).
			Where("workflow_id = ? AND status IN ?", workflow.ID, []model.PipelineRunStatus{
				model.PipelineRunDetected, model.PipelineRunReady, model.PipelineRunBlocked,
				model.PipelineRunAwaitingApproval, model.PipelineRunRunning,
			}).Count(&running).Error; err != nil {
			return fmt.Errorf("检查流水线执行状态失败: %w", err)
		}
		if running > 0 {
			return ErrWorkflowInUse
		}
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("uuid = ? AND application_id = ?", workflow.ID, workflow.ApplicationID).Take(workflow).Error; err != nil {
			return err
		}
		if access.ApplicationExecutionAccessFromContext(ctx) != (access.ApplicationExecutionAccess{}) && workflowHasTaskType(workflow.Stages, model.WorkflowNodeRegisterDomain) {
			return cicd.ErrExecutionAuthorization
		}
		if err := releaseRemovedDomainTasks(tx, *workflow, nil, time.Now().UTC()); err != nil {
			return err
		}
		result := tx.Delete(workflow, "application_id = ?", workflow.ApplicationID)
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected != 1 {
			return ErrWorkflowNotFound
		}
		return nil
	})
	if err == nil || errors.Is(err, ErrWorkflowNotFound) || errors.Is(err, ErrApplicationNotFound) || errors.Is(err, ErrWorkflowInUse) || errors.Is(err, cicd.ErrExecutionAuthorization) {
		return err
	}
	s.logger.ErrorContext(ctx, "删除应用流水线失败", "operation", "application_workflow_delete", "application_id", applicationID, "workflow_id", workflowID, "err", err)
	return errors.New("删除流水线失败")
}

func (s *Service) ensureWorkflow(ctx context.Context, application *model.Application) (*model.ReleaseWorkflow, error) {
	if application.Workflow != nil && application.Workflow.ID != "" {
		return application.Workflow, nil
	}
	if len(application.Workflows) > 0 {
		// 已经存在多条流水线时，旧调用没有足够信息选择目标，必须拒绝而不是
		// 新建或默认选择其中一条。
		return nil, ErrWorkflowNotFound
	}
	now := time.Now().UTC()
	workflow, err := s.newApplicationWorkflow(ctx, application, application.CreatedBy, now)
	if err != nil {
		return nil, err
	}
	err = s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := lockWorkflowApplication(tx, application.ID); err != nil {
			return err
		}
		var current []model.ReleaseWorkflow
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("application_id = ?", application.ID).Find(&current).Error; err != nil {
			return err
		}
		if len(current) > 1 {
			return ErrWorkflowNotFound
		}
		if len(current) == 1 {
			workflow = &current[0]
			return nil
		}
		return tx.Create(workflow).Error
	})
	if err != nil {
		return nil, s.workflowMutationError(ctx, "application_workflow_ensure", application.ID, workflow.ID, err)
	}
	return workflow, nil
}

func defaultWorkflow(application *model.Application, actorID string, now time.Time) *model.ReleaseWorkflow {
	branch := strings.TrimSpace(application.Repository.DefaultBranch)
	if branch == "" {
		branch = "main"
	}
	source := model.WorkflowNode{
		ID: "source", Type: model.WorkflowNodeTrigger, Name: "代码源",
		Config: model.WorkflowNodeConfig{Branch: branch, Events: []string{"manual", "push"}, TagPattern: defaultWorkflowTagPattern},
	}
	const suffix = "流水线"
	name := []rune(application.Name)
	if maximum := 128 - utf8.RuneCountInString(suffix); len(name) > maximum {
		name = name[:maximum]
	}
	return &model.ReleaseWorkflow{
		ID: uuid.NewString(), ApplicationID: application.ID, Name: string(name) + suffix,
		SchemaVersion: model.WorkflowSchemaVersion, Revision: 1, IsActive: false,
		Source: source, Stages: []model.WorkflowStage{},
		CreatedBy: actorID, UpdatedBy: actorID, CreatedAt: now, UpdatedAt: now,
	}
}

func sanitizeWorkflowInput(input *WorkflowInput) error {
	input.Name = strings.TrimSpace(input.Name)
	if input.SchemaVersion != model.WorkflowSchemaVersion || input.Name == "" ||
		utf8.RuneCountInString(input.Name) > 128 || len(input.Stages) > 50 {
		return ErrInvalidWorkflow
	}
	if err := sanitizeWorkflowNode(&input.Source); err != nil {
		return err
	}
	taskCount := 0
	for i := range input.Stages {
		stage := &input.Stages[i]
		stage.ID = strings.TrimSpace(stage.ID)
		stage.Name = strings.TrimSpace(stage.Name)
		if stage.ID == "" || len(stage.ID) > 64 || stage.Name == "" || utf8.RuneCountInString(stage.Name) > 128 {
			return ErrInvalidWorkflow
		}
		taskCount += len(stage.Tasks)
		if taskCount > 200 {
			return ErrInvalidWorkflow
		}
		for j := range stage.Tasks {
			if err := sanitizeWorkflowNode(&stage.Tasks[j]); err != nil {
				return err
			}
		}
	}
	return nil
}

func sanitizeWorkflowNode(node *model.WorkflowNode, deploymentKinds ...model.DeploymentPlanKind) error {
	if err := normalizeDomainTask(node); err != nil {
		slog.Warn("域名任务配置无效", "operation", "workflow_domain_configuration", "node_id", node.ID, "err", err)
		return ErrInvalidWorkflow
	}
	node.Config.ExecutionHostID = ""
	node.Config.ExecutionTaskName = ""
	node.Config.ExecutionHostName = ""
	node.Config.BuildPlatform = strings.TrimSpace(node.Config.BuildPlatform)
	if node.Config.BuildPlatform != "" {
		_, err := normalizeSelectedBuildPlatform(node.Config.BuildPlatform)
		if node.Type != model.WorkflowNodeBuild || err != nil {
			slog.Warn("流水线任务构建平台无效", "operation", "workflow_build_platform_validate", "node_id", node.ID, "err", ErrInvalidBuildPlatform)
			return ErrInvalidBuildPlatform
		}
	}
	if node.Config.TargetStage != nil {
		target := strings.TrimSpace(*node.Config.TargetStage)
		if node.Type != model.WorkflowNodeBuild || !validBuildTarget(target) {
			slog.Warn("流水线任务构建阶段覆盖值无效", "operation", "workflow_build_target_override", "node_id", node.ID, "err", ErrInvalidBuildTarget)
			return ErrInvalidBuildTarget
		}
		node.Config.TargetStage = &target
	}
	if err := normalizeTaskRuntimeServices(node); err != nil {
		slog.Warn("自定义部署服务关联无效", "operation", "workflow_runtime_service_validate", "node_id", node.ID, "err", err)
		return err
	}
	if !validComposeSource(node.Config.ComposeSource) || (node.Config.ComposeSource != nil && (node.Type != model.WorkflowNodeDeploy || node.Config.InlineDeploymentPlan == nil || node.Config.InlineDeploymentPlan.Kind != model.DeploymentPlanComposeStack)) {
		slog.Warn("Compose 文件来源无效", "operation", "workflow_compose_source_validate", "node_id", node.ID, "err", ErrInvalidWorkflow)
		return ErrInvalidWorkflow
	}
	if err := normalizeInlineBuild(node); err != nil {
		return err
	}
	if len(node.Config.DeploymentTagReference) > 131 || node.Config.DeploymentTagReference != "" && node.Type != model.WorkflowNodeDeploy {
		return ErrInvalidWorkflow
	}
	allowRegistryTagTemplates := len(deploymentKinds) > 0 && deploymentKinds[0] == model.DeploymentPlanKubernetes
	if err := sanitizeDeploymentInputs(node, allowRegistryTagTemplates); err != nil {
		return err
	}
	// 配置目录由应用确定；旧字段仅保留给已经存在的运行快照解码。
	node.Config.ConfigurationDirectory = ""
	if node.Config.Compose != nil {
		node.Config.Compose.EnvFile = ""
		node.Config.Compose.ProjectName = ""
	}
	if len(node.Config.ConfigurationFiles) > 32 {
		return ErrInvalidWorkflow
	}
	if len(node.Config.ConfigurationFiles) > 0 || node.Config.DeploymentParameters != "" {
		if node.Type != model.WorkflowNodeDeploy {
			return ErrInvalidWorkflow
		}
		if _, err := configfile.EnvFileParameters(node.Config.DeploymentParameters, node.Config.ConfigurationFiles); err != nil {
			slog.Warn("部署自定义参数校验失败", "operation", "deployment_parameters_validate", "node_id", node.ID, "err", err)
			return fmt.Errorf("%w：%w", ErrInvalidWorkflow, err)
		}
		paths := map[string]bool{}
		ids := map[string]bool{}
		for _, ref := range node.Config.ConfigurationFiles {
			if ref.ID == "" || !configfile.ValidPath(ref.Path) || paths[ref.Path] || ids[ref.ID] {
				return ErrInvalidWorkflow
			}
			paths[ref.Path] = true
			ids[ref.ID] = true
		}
	}

	if node.Config.Migration != nil {
		if node.Type != model.WorkflowNodeShell || node.Config.Check != nil || node.Config.Cache != nil || len(node.Config.Reports) > 0 || len(node.Config.VariableNames) > 0 || node.Config.Migration.DatabaseID == "" || !cicd.ValidRelativePath(node.Config.Migration.Directory) {
			return ErrInvalidWorkflow
		}
		node.Config.Script = "echo 数据库迁移由 EDO 执行"
		node.Config.RuntimeImage = model.DefaultRuntimeImage
	}

	if err := cicd.PrepareCheck(node); err != nil {
		return err
	}
	if err := cicd.ValidateCache(node.Config.Cache); err != nil {
		return err
	}
	if err := cicd.ValidateReportConfig(node.Config.Reports); err != nil {
		return err
	}
	if len(node.Config.VariableNames) > 100 {
		return ErrInvalidWorkflow
	}
	for _, name := range node.Config.VariableNames {
		if !buildVariableNamePattern.MatchString(name) && !(node.Type == model.WorkflowNodeDeploy && envtext.ValidReference(name)) {
			return ErrInvalidWorkflow
		}
	}

	node.ID = strings.TrimSpace(node.ID)
	node.Name = strings.TrimSpace(node.Name)
	node.Config.Branch = strings.TrimSpace(node.Config.Branch)
	node.Config.TagPattern = strings.TrimSpace(node.Config.TagPattern)
	node.Config.PRTargetPattern = strings.TrimSpace(node.Config.PRTargetPattern)
	node.Config.PRSourcePattern = strings.TrimSpace(node.Config.PRSourcePattern)
	node.Config.BuildPlanID = strings.TrimSpace(node.Config.BuildPlanID)
	node.Config.DeploymentPlanID = strings.TrimSpace(node.Config.DeploymentPlanID)
	if node.Config.DeploymentOverride != nil {
		if node.Type != model.WorkflowNodeDeploy || node.Config.DeploymentPlanID == "" || node.Config.InlineDeploymentPlan != nil {
			slog.Warn("部署阶段覆盖来源无效", "operation", "workflow_deployment_override_source", "node_id", node.ID, "err", model.ErrDeploymentOverride)
			return model.ErrDeploymentOverride
		}
		if err := model.ValidateWorkflowDeploymentOverride(node.Config.DeploymentOverride); err != nil {
			return err
		}
		if !model.HasWorkflowDeploymentOverride(node.Config.DeploymentOverride) {
			node.Config.DeploymentOverride = nil
		}
	}
	if source := node.Config.DeploymentSource; source != "" && (node.Type != model.WorkflowNodeDeploy || source != "inline" && source != "plan" || source == "plan" && node.Config.InlineDeploymentPlan != nil || source == "inline" && node.Config.DeploymentPlanID != "") {
		slog.Warn("流水线部署来源无效", "operation", "workflow_deployment_source", "node_id", node.ID, "err", ErrInvalidWorkflow)
		return ErrInvalidWorkflow
	}
	if node.Config.InlineDeploymentPlan != nil {
		if node.Type != model.WorkflowNodeDeploy || node.Config.DeploymentPlanID != "" {
			slog.Warn("流水线部署来源不能同时配置", "operation", "workflow_inline_deployment", "node_id", node.ID, "err", ErrInvalidWorkflow)
			return ErrInvalidWorkflow
		}
		if err := normalizeInlineDeploymentPlan(node.Config.InlineDeploymentPlan, node.Config.ComposeSource); err != nil {
			slog.Warn("流水线自定义部署方案无效", "operation", "workflow_inline_deployment", "node_id", node.ID, "err", err)
			return err
		}
	}
	node.Config.RuntimeImage = strings.TrimSpace(node.Config.RuntimeImage)
	if node.Type == model.WorkflowNodeBuild && node.Config.InlineBuild == nil && node.Config.RuntimeImage != "" && !dockerengine.ValidRuntimeImage(node.Config.RuntimeImage) {
		slog.Warn("构建任务运行镜像覆盖值无效", "operation", "workflow_build_runtime_override", "node_id", node.ID, "err", errBuildRuntimeImage)
		return fmt.Errorf("%w：%w", ErrInvalidWorkflow, errBuildRuntimeImage)
	}
	node.Config.ToolchainLanguage = strings.ToLower(strings.TrimSpace(node.Config.ToolchainLanguage))
	node.Config.ToolchainVersion = strings.TrimSpace(node.Config.ToolchainVersion)
	node.Config.WorkingDirectory = strings.TrimSpace(node.Config.WorkingDirectory)
	node.Config.Description = strings.TrimSpace(node.Config.Description)
	if (node.Config.Compose != nil || len(node.Config.ComposeImages) > 0) && (node.Type != model.WorkflowNodeDeploy || !validComposeNodeShape(node.Config)) {
		return ErrInvalidWorkflow
	}
	if len(node.Config.ImageName) > 255 || len(node.Config.ImageTag) > 512 || ((node.Config.ImageName != "" || node.Config.ImageTag != "") && node.Type != model.WorkflowNodeBuild) {
		return ErrInvalidWorkflow
	}
	if len(node.Config.ArtifactNodeIDs) > 64 || (len(node.Config.ArtifactNodeIDs) > 0 && node.Type != model.WorkflowNodeBuild && node.Type != model.WorkflowNodeDeploy) {
		return ErrInvalidWorkflow
	}
	seenArtifacts := map[string]bool{}
	for _, source := range node.Config.ArtifactNodeIDs {
		if source == "" || len(source) > 64 || seenArtifacts[source] {
			return ErrInvalidWorkflow
		}
		seenArtifacts[source] = true
	}
	if len(node.Config.Notifications) > 10 {
		return ErrInvalidWorkflow
	}
	for i := range node.Config.Notifications {
		rule := &node.Config.Notifications[i]
		rule.ID = strings.TrimSpace(rule.ID)
		rule.ChannelID = strings.TrimSpace(rule.ChannelID)
		rule.Title = strings.TrimSpace(rule.Title)
		rule.Message = strings.TrimSpace(rule.Message)
		if rule.ID == "" || len(rule.ID) > 64 || len(rule.ChannelID) > 36 ||
			utf8.RuneCountInString(rule.Title) > 255 || utf8.RuneCountInString(rule.Message) > 8192 {
			return ErrInvalidWorkflow
		}
	}
	for i := range node.Config.Events {
		node.Config.Events[i] = strings.TrimSpace(node.Config.Events[i])
	}
	for i := range node.Config.PRActions {
		node.Config.PRActions[i] = strings.ToLower(strings.TrimSpace(node.Config.PRActions[i]))
	}
	if node.Type == model.WorkflowNodeTrigger && containsEvent(node.Config.Events, "pr") {
		if node.Config.PRTargetPattern == "" {
			node.Config.PRTargetPattern = node.Config.Branch
		}
		if node.Config.PRSourcePattern == "" {
			node.Config.PRSourcePattern = "*"
		}
		if len(node.Config.PRActions) == 0 {
			node.Config.PRActions = []string{"opened", "updated", "merged"}
		}
	}
	if node.Type == model.WorkflowNodeShell {
		if node.Config.RuntimeImage == "" {
			node.Config.RuntimeImage = model.DefaultRuntimeImage
		}
		if node.Config.WorkingDirectory == "" {
			node.Config.WorkingDirectory = "."
		}
		if node.Config.TimeoutSeconds == 0 {
			node.Config.TimeoutSeconds = 600
		}
	}
	if node.ID == "" || len(node.ID) > 64 || node.Name == "" || utf8.RuneCountInString(node.Name) > 128 ||
		len(node.Config.Branch) > 512 || len(node.Config.TagPattern) > 512 ||
		len(node.Config.PRTargetPattern) > 512 || len(node.Config.PRSourcePattern) > 512 ||
		len(node.Config.BuildPlanID) > 36 || len(node.Config.DeploymentPlanID) > 36 ||
		len(node.Config.RuntimeImage) > 512 || len(node.Config.ToolchainLanguage) > 16 || len(node.Config.ToolchainVersion) > 32 ||
		len(node.Config.WorkingDirectory) > 512 || utf8.RuneCountInString(node.Config.Description) > 500 {
		return ErrInvalidWorkflow
	}
	if node.Config.ToolchainLanguage != "" || node.Config.ToolchainVersion != "" {
		runtime, ok := findWorkflowRuntimeVersion(node.Config.ToolchainLanguage, node.Config.ToolchainVersion)
		if !ok || runtime.Image != node.Config.RuntimeImage || (node.Type != model.WorkflowNodeBuild && node.Type != model.WorkflowNodeShell) {
			return ErrInvalidWorkflow
		}
	}
	return nil
}

type workflowValidationMode uint8

const (
	workflowValidationConfiguration workflowValidationMode = iota
	workflowValidationTargets
)

func (s *Service) validateWorkflow(
	ctx context.Context,
	application *model.Application,
	schemaVersion uint16,
	source model.WorkflowNode,
	stages []model.WorkflowStage,
) []WorkflowIssue {
	return s.validateWorkflowWithMode(ctx, application, schemaVersion, source, stages, workflowValidationTargets)
}

// 读取及保存配置保留结构、关联和权限校验；目标现场仅在显式校验、启用及实际执行时读取。
// 单个集群不可达不能阻止用户查看其他任务或修正本任务的配置。
func (s *Service) validateWorkflowWithMode(
	ctx context.Context,
	application *model.Application,
	schemaVersion uint16,
	source model.WorkflowNode,
	stages []model.WorkflowStage,
	mode workflowValidationMode,
) []WorkflowIssue {
	issues := workflowStructureIssues(source, stages)
	stages = enabledWorkflowStages(tagOnlyWorkflowStages(stages))
	if schemaVersion != model.WorkflowSchemaVersion {
		return []WorkflowIssue{{Code: "unsupported_schema_version", Message: "流水线结构版本无效"}}
	}
	tasks := workflowTasks(stages)
	buildPlanIDs := make([]string, 0)
	deploymentPlanIDs := make([]string, 0)
	notificationChannelIDs := make([]string, 0)
	for i := range tasks {
		for _, rule := range tasks[i].Config.Notifications {
			if rule.ChannelID != "" {
				notificationChannelIDs = append(notificationChannelIDs, rule.ChannelID)
			}
		}
		switch tasks[i].Type {
		case model.WorkflowNodeBuild:
			if tasks[i].Config.BuildPlanID != "" {
				buildPlanIDs = append(buildPlanIDs, tasks[i].Config.BuildPlanID)
			}
		case model.WorkflowNodeDeploy:
			if tasks[i].Config.DeploymentPlanID != "" {
				deploymentPlanIDs = append(deploymentPlanIDs, tasks[i].Config.DeploymentPlanID)
			}
		}
	}
	activeNotificationChannels := make(map[string]struct{}, len(notificationChannelIDs))
	if len(notificationChannelIDs) > 0 {
		var channels []model.NotificationChannel
		if err := s.db.WithContext(ctx).Where("uuid IN ? AND is_active = ?", notificationChannelIDs, true).Find(&channels).Error; err != nil {
			if s.logger != nil {
				s.logger.Error("校验流水线通知渠道失败", "operation", "pipeline_workflow_validate_notification_channel", "err", err)
			}
		} else {
			for i := range channels {
				activeNotificationChannels[channels[i].ID] = struct{}{}
			}
		}
	}
	activeBuildPlans := make(map[string]model.BuildPlan, len(buildPlanIDs))
	if len(buildPlanIDs) > 0 {
		var plans []model.BuildPlan
		if err := s.db.WithContext(ctx).Where("uuid IN ? AND is_active = ?", buildPlanIDs, true).Find(&plans).Error; err != nil {
			if s.logger != nil {
				s.logger.Error("校验流水线构建方案失败", "operation", "pipeline_workflow_validate_build_plan", "err", err)
			}
		} else {
			for i := range plans {
				activeBuildPlans[plans[i].ID] = plans[i]
			}
		}
	}
	for i := range stages {
		for j := range stages[i].Tasks {
			node := &stages[i].Tasks[j]
			if node.Type == model.WorkflowNodeBuild && node.Config.InlineBuild != nil {
				plan := *node.Config.InlineBuild
				plan.ID = inlineBuildIdentity("", node.ID)
				node.Config.BuildPlanID = plan.ID
				if len(node.Config.BuildOutputs) > 0 {
					plan.ArtifactPath = ".edo-build-outputs"
				}
				activeBuildPlans[plan.ID] = plan
				if plan.Kind == model.BuildPlanDockerfile && plan.ImageRegistryID == "" {
					issues = append(issues, WorkflowIssue{Code: "missing_image_registry", Message: "镜像构建必须关联镜像仓库", NodeID: node.ID})
				}
				if err := s.validateBuildPlanRegistry(ctx, plan.ImageRegistryID); err != nil {
					s.logger.Warn("校验流水线镜像仓库失败", "operation", "workflow_inline_build_registry", "node_id", node.ID, "err", err)
					issues = append(issues, WorkflowIssue{Code: "invalid_build_registry", Message: "镜像仓库不可用，请重新选择", NodeID: node.ID})
				}
			}
		}
	}
	tasks = workflowTasks(stages)
	activeDeploymentPlans := make(map[string]model.DeploymentPlan, len(deploymentPlanIDs))
	activeTargets := make(map[string]model.DeploymentTarget)
	if len(deploymentPlanIDs) > 0 {
		var plans []model.DeploymentPlan
		if err := s.db.WithContext(ctx).Where("uuid IN ? AND is_active = ?", deploymentPlanIDs, true).Find(&plans).Error; err != nil {
			if s.logger != nil {
				s.logger.Error("校验流水线部署方案失败", "operation", "pipeline_workflow_validate_deployment_plan", "err", err)
			}
		} else {
			targetIDs := make([]string, 0, len(plans))
			for i := range plans {
				activeDeploymentPlans[plans[i].ID] = plans[i]
				if plans[i].DeploymentTargetID != "" {
					targetIDs = append(targetIDs, plans[i].DeploymentTargetID)
				}
			}
			for _, node := range tasks {
				if node.Config.DeploymentOverride != nil && node.Config.DeploymentOverride.PlanSnapshot != nil && node.Config.DeploymentOverride.PlanSnapshot.DeploymentTargetID != "" {
					targetIDs = append(targetIDs, node.Config.DeploymentOverride.PlanSnapshot.DeploymentTargetID)
				}
			}
			if len(targetIDs) > 0 {
				var targets []model.DeploymentTarget
				if err := s.db.WithContext(ctx).Where("uuid IN ? AND is_active = ?", targetIDs, true).Find(&targets).Error; err == nil {
					for i := range targets {
						activeTargets[targets[i].ID] = targets[i]
					}
				}
			}
		}
	}
	freezeWorkflowPlanDefaults(stages, activeDeploymentPlans, activeTargets)
	tasks = workflowTasks(stages)
	for i := range tasks {
		if tasks[i].Type != model.WorkflowNodeDeploy || tasks[i].Config.InlineDeploymentPlan == nil {
			continue
		}
		plan, target, err := s.resolveInlineDeploymentPlan(ctx, application, "", tasks[i])
		if err != nil {
			s.logger.ErrorContext(ctx, "校验流水线自定义部署失败", "operation", "workflow_inline_validate", "node_id", tasks[i].ID, "err", err)
			message := "自定义部署方案的执行目标不可用"
			if errors.Is(err, ErrKubernetesTemplatePermission) {
				message = KubernetesTemplatePermissionMessage(err)
			}
			issues = append(issues, WorkflowIssue{Code: "invalid_inline_deployment", Message: message, NodeID: tasks[i].ID})
			continue
		}
		tasks[i].Config.DeploymentPlanID = plan.ID
		activeDeploymentPlans[plan.ID] = *plan
		activeTargets[target.ID] = *target
	}
	failedOverrides := make(map[string]bool)
	for i := range tasks {
		node := &tasks[i]
		if node.Type != model.WorkflowNodeDeploy || node.Config.InlineDeploymentPlan != nil || !model.HasWorkflowDeploymentOverride(node.Config.DeploymentOverride) {
			continue
		}
		base, ok := activeDeploymentPlans[node.Config.DeploymentPlanID]
		if !ok {
			continue
		}
		base = model.WorkflowDeploymentSnapshotBase(base, node.Config.DeploymentOverride)
		var originalTarget *model.DeploymentTarget
		if target, ok := activeTargets[base.DeploymentTargetID]; ok {
			copy := target
			originalTarget = &copy
		}
		plan, target, err := s.resolveWorkflowLibraryPlan(ctx, application, "", *node, base, originalTarget, s.db)
		if err != nil {
			failedOverrides[node.ID] = true
			code := "invalid_deployment_override"
			if errors.Is(err, ErrKubernetesTemplatePermission) {
				code = "deployment_override_permission_denied"
			}
			issues = append(issues, WorkflowIssue{Code: code, Message: err.Error(), NodeID: node.ID})
			continue
		}
		activeDeploymentPlans[plan.ID] = *plan
		if target != nil {
			activeTargets[target.ID] = *target
		}
	}
	for i := range stages {
		for j := range stages[i].Tasks {
			node := &stages[i].Tasks[j]
			if node.Type != model.WorkflowNodeDeploy {
				continue
			}
			if plan, ok := activeDeploymentPlans[workflowDeploymentPlanKey(*node)]; ok {
				model.ApplyDeploymentExecution(&node.Config, plan.ExecutionConfig)
				if node.Config.InlineDeploymentPlan != nil || model.HasWorkflowDeploymentOverride(node.Config.DeploymentOverride) {
					node.Config.DeploymentPlanID = plan.ID
				}
				if model.RequiresDeploymentRegistryForConfig(plan.Kind, node.Config) && model.SavedDeploymentRegistryID(node.Config) == "" {
					issues = append(issues, WorkflowIssue{Code: "missing_deployment_registry", Message: ErrDeploymentRegistryRequired.Error(), NodeID: node.ID})
				}
				if err := resolveDeploymentBuildBindings(node, stages); err != nil {
					issues = append(issues, WorkflowIssue{Code: "invalid_deployment_build_binding", Message: "部署方案的上游构建或产物变量必须在前序阶段唯一匹配，请检查引用", NodeID: node.ID})
				}
			}
		}
	}
	tasks = workflowTasks(stages)
	ids := map[string]struct{}{source.ID: {}}
	if source.Type != model.WorkflowNodeTrigger {
		issues = append(issues, WorkflowIssue{Code: "invalid_source_type", Message: "代码源类型无效", NodeID: source.ID})
	}
	if len(source.Config.Notifications) > 0 {
		issues = append(issues, WorkflowIssue{Code: "notification_on_source", Message: "通知只能配置在流水线任务中", NodeID: source.ID})
	}
	if len(source.Config.Events) == 0 {
		issues = append(issues, WorkflowIssue{Code: "missing_event", Message: "代码源至少选择一种启动方式", NodeID: source.ID})
	}
	seenEvents := make(map[string]struct{}, len(source.Config.Events))
	for _, event := range source.Config.Events {
		if event != "manual" && event != "push" && event != "pr" && event != "tag" {
			issues = append(issues, WorkflowIssue{Code: "invalid_event", Message: "代码源包含未知启动方式", NodeID: source.ID})
		}
		if _, duplicate := seenEvents[event]; duplicate {
			issues = append(issues, WorkflowIssue{Code: "duplicate_event", Message: "代码源启动方式不能重复", NodeID: source.ID})
		}
		seenEvents[event] = struct{}{}
	}
	if source.Config.Branch == "" && (containsEvent(source.Config.Events, "push") || containsEvent(source.Config.Events, "pr")) {
		issues = append(issues, WorkflowIssue{Code: "missing_branch", Message: "代码源需要填写监听分支", NodeID: source.ID})
	}
	if source.Config.TagPattern != "" {
		if _, err := path.Match(source.Config.TagPattern, "v1.0.0"); err != nil {
			issues = append(issues, WorkflowIssue{Code: "invalid_tag_pattern", Message: "Tag 匹配规则无效", NodeID: source.ID})
		}
	}
	if containsEvent(source.Config.Events, "pr") {
		if source.Config.PRTargetPattern == "" || source.Config.PRSourcePattern == "" {
			issues = append(issues, WorkflowIssue{Code: "missing_pr_filter", Message: "PR/MR 需要填写来源和目标分支匹配规则", NodeID: source.ID})
		}
		for _, pattern := range []string{source.Config.PRTargetPattern, source.Config.PRSourcePattern} {
			if _, err := path.Match(pattern, "main"); err != nil {
				issues = append(issues, WorkflowIssue{Code: "invalid_pr_pattern", Message: "PR/MR 分支匹配规则无效", NodeID: source.ID})
			}
		}
		seenActions := make(map[string]struct{}, len(source.Config.PRActions))
		if len(source.Config.PRActions) == 0 {
			issues = append(issues, WorkflowIssue{Code: "missing_pr_action", Message: "PR/MR 至少选择一种动作", NodeID: source.ID})
		}
		for _, action := range source.Config.PRActions {
			if action != "opened" && action != "updated" && action != "merged" {
				issues = append(issues, WorkflowIssue{Code: "invalid_pr_action", Message: "PR/MR 包含未知动作", NodeID: source.ID})
			}
			if _, duplicate := seenActions[action]; duplicate {
				issues = append(issues, WorkflowIssue{Code: "duplicate_pr_action", Message: "PR/MR 动作不能重复", NodeID: source.ID})
			}
			seenActions[action] = struct{}{}
		}
	}
	if len(tasks) == 0 {
		issues = append(issues, WorkflowIssue{Code: "missing_task", Message: "流水线至少需要一个已开启的任务"})
	}
	stageIDs := make(map[string]struct{}, len(stages))
	for stageIndex := range stages {
		stage := stages[stageIndex]
		if _, duplicate := stageIDs[stage.ID]; duplicate {
			issues = append(issues, WorkflowIssue{Code: "duplicate_stage", Message: "阶段标识重复", StageID: stage.ID})
		}
		stageIDs[stage.ID] = struct{}{}
		if len(stage.Tasks) == 0 {
			issues = append(issues, WorkflowIssue{Code: "empty_stage", Message: fmt.Sprintf("阶段“%s”至少需要一个任务", stage.Name), StageID: stage.ID})
		}
		for taskIndex := range stage.Tasks {
			node := stage.Tasks[taskIndex]
			if _, duplicate := ids[node.ID]; duplicate {
				issues = append(issues, WorkflowIssue{Code: "duplicate_node", Message: "任务标识重复", NodeID: node.ID, StageID: stage.ID})
				continue
			}
			ids[node.ID] = struct{}{}
			issues = append(issues, validateWorkflowNotificationRules(node, stage.ID, activeNotificationChannels)...)
			switch node.Type {
			case model.WorkflowNodeBuild:
				if plan, ok := activeBuildPlans[node.Config.BuildPlanID]; ok && plan.Kind == model.BuildPlanDockerfile {
					if _, err := workflowSelectedBuildPlatform(node.Config, plan); err != nil {
						s.logger.WarnContext(ctx, "构建平台无效", "operation", "workflow_build_platform_validate", "node_id", node.ID, "build_plan_id", plan.ID, "err", err)
						issues = append(issues, WorkflowIssue{Code: "invalid_build_platform", Message: ErrInvalidBuildPlatform.Error(), NodeID: node.ID, StageID: stage.ID})
					}
				}
				if plan, ok := activeBuildPlans[node.Config.BuildPlanID]; ok && plan.Kind == model.BuildPlanDockerfile && !validBuildTarget(workflowBuildTarget(node.Config, plan)) {
					s.logger.WarnContext(ctx, "构建目标阶段无效", "operation", "workflow_build_target_validate", "node_id", node.ID, "build_plan_id", plan.ID, "err", ErrInvalidBuildTarget)
					issues = append(issues, WorkflowIssue{Code: "invalid_build_target", Message: ErrInvalidBuildTarget.Error(), NodeID: node.ID, StageID: stage.ID})
				}
				if plan, ok := activeBuildPlans[node.Config.BuildPlanID]; ok && plan.Kind == model.BuildPlanDockerfile && (len(node.Config.Reports) > 0 || node.Config.Cache != nil) {
					issues = append(issues, WorkflowIssue{Code: "unsupported_build_controls", Message: "Dockerfile 构建使用构建方案中的镜像缓存；检查报告和依赖缓存请放在独立脚本任务中", NodeID: node.ID, StageID: stage.ID})
				}
				if _, ok := activeBuildPlans[node.Config.BuildPlanID]; !ok {
					issues = append(issues, WorkflowIssue{Code: "missing_build_plan", Message: fmt.Sprintf("构建任务“%s”需要选择可用的构建方案", node.Name), NodeID: node.ID, StageID: stage.ID})
				}
			case model.WorkflowNodeShell:
				if !validScriptEnvironmentVariables(node.Config.EnvironmentVariables) {
					issues = append(issues, WorkflowIssue{Code: "invalid_shell_task", Message: fmt.Sprintf("脚本任务“%s”的环境变量无效；CI、HOME、TMPDIR 和 EDO 流水线元数据名称由系统保留", node.Name), NodeID: node.ID, StageID: stage.ID})
				} else if strings.TrimSpace(node.Config.Script) == "" || len(node.Config.Script) > 256*1024 || node.Config.TimeoutSeconds < 30 || node.Config.TimeoutSeconds > 7200 ||
					!dockerengine.ValidRuntimeImage(node.Config.RuntimeImage) {
					issues = append(issues, WorkflowIssue{Code: "invalid_shell_task", Message: fmt.Sprintf("脚本任务“%s”的命令、超时或环境变量无效", node.Name), NodeID: node.ID, StageID: stage.ID})
				}
			case model.WorkflowNodeManual, model.WorkflowNodeApproval:
			case model.WorkflowNodeRegisterDomain:
				// 完成关联方案解析后统一校验区域和前序发布任务。
			case model.WorkflowNodeDeploy:
				plan, ok := activeDeploymentPlans[workflowDeploymentPlanKey(node)]
				if !ok {
					// 已找到方案但解析失败时，上方已记录具体原因。
					if node.Config.InlineDeploymentPlan != nil || failedOverrides[node.ID] {
						break
					}
					message := fmt.Sprintf("部署任务“%s”需要选择可用的部署方案", node.Name)
					if node.Config.DeploymentSource == "inline" {
						message = fmt.Sprintf("部署任务“%s”需要创建自定义方案", node.Name)
					}
					issues = append(issues, WorkflowIssue{Code: "missing_deployment_plan", Message: message, NodeID: node.ID, StageID: stage.ID})
					break
				}
				if ref := node.Config.DeploymentTagReference; ref != "" && ref != "${"+composeTagName(ref)+"}" {
					issues = append(issues, WorkflowIssue{Code: "invalid_deployment_tag_reference", Message: "镜像 Tag 请使用变量引用，例如 ${EDO_IMAGE_TAG}", NodeID: node.ID, StageID: stage.ID})
				}
				if node.Config.DeploymentInputVersion == 1 {
					if plan.Kind == model.DeploymentPlanKubernetes && validateKubernetesRegistryExecution(node.Config) != nil {
						issues = append(issues, WorkflowIssue{Code: "unsupported_deployment_inputs", Message: "Kubernetes 部署仅支持单个仓库镜像，请检查镜像仓库、镜像和 Tag", NodeID: node.ID, StageID: stage.ID})
					}
					if len(shellcheck.Check(node.Config.DeploymentScript)) > 0 {
						issues = append(issues, WorkflowIssue{Code: "invalid_deployment_script", Message: "部署脚本存在 Shell 语法错误，请检查标记位置", NodeID: node.ID, StageID: stage.ID})
					}
					if !validDeploymentScriptVariables(node.Config.EnvironmentVariables) {
						issues = append(issues, WorkflowIssue{Code: "invalid_deployment_variables", Message: "部署脚本变量无效，不能覆盖 EDO 内置变量", NodeID: node.ID, StageID: stage.ID})
					}
				}
				if plan.Kind == model.DeploymentPlanScript && strings.TrimSpace(node.Config.DeploymentScript) == "" && strings.TrimSpace(plan.Script) == strings.TrimSpace(builtinDeliveryScript) {
					issues = append(issues, WorkflowIssue{Code: "missing_deployment_script", Message: "请先编辑部署方案，将示例脚本替换为该应用的实际部署脚本", NodeID: node.ID, StageID: stage.ID})
				}
				if application == nil && plan.DeploymentTargetID == "" {
					break // 公共方案仅校验通用规则，实际目标由应用创建发布流程时绑定。
				}
				target, ok := activeTargets[plan.DeploymentTargetID]
				if !ok {
					issues = append(issues, WorkflowIssue{Code: "missing_deployment_target", Message: fmt.Sprintf("部署任务“%s”的部署方案配置不完整", node.Name), NodeID: node.ID, StageID: stage.ID})
				} else if !deploymentPlanSupportsTarget(plan.Kind, target.Platform) {
					issues = append(issues, WorkflowIssue{Code: "deployment_plan_target_mismatch", Message: fmt.Sprintf("部署任务“%s”的执行方式与目标不匹配", node.Name), NodeID: node.ID, StageID: stage.ID})
				} else {
					if mode == workflowValidationTargets && application != nil && plan.ExecutionConfig != nil && plan.ExecutionConfig.Kubernetes != nil {
						if err := s.deployments.KubernetesTemplateCheck(ctx, target, application.ID, plan.ExecutionConfig.Kubernetes); err != nil {
							issues = append(issues, WorkflowIssue{Code: "kubernetes_template_target_invalid", Message: err.Error(), NodeID: node.ID, StageID: stage.ID})
						}
					}
					available, err := s.deploymentEnvironmentAvailable(ctx, s.db, target, "pipeline_workflow_validate_environment")
					if err != nil {
						issues = append(issues, WorkflowIssue{Code: "deployment_environment_check_failed", Message: errDeploymentEnvironmentCheckFailed.Error(), NodeID: node.ID, StageID: stage.ID})
					} else if !available {
						issues = append(issues, WorkflowIssue{Code: "deployment_environment_unavailable", Message: "部署任务所选主机或集群不存在、已停用或不属于当前部门", NodeID: node.ID, StageID: stage.ID})
					}
				}
			case model.WorkflowNodeTrigger:
				issues = append(issues, WorkflowIssue{Code: "trigger_in_stage", Message: "代码源不能作为阶段任务", NodeID: node.ID, StageID: stage.ID})
			default:
				issues = append(issues, WorkflowIssue{Code: "invalid_node_type", Message: "任务类型无效", NodeID: node.ID, StageID: stage.ID})
			}
		}
	}
	_, sourceFailures := collectArtifactSourcesByTask(stages, true)
	for _, node := range tasks {
		if sourceFailures[node.ID] != nil {
			issues = append(issues, WorkflowIssue{Code: "ambiguous_artifact_source", Message: "部署任务需要选择已完成阶段的构建制品；并行构建时请明确选择来源任务", NodeID: node.ID})
		}
	}
	issues = append(issues, validateWorkflowArtifactFlow(tasks, activeBuildPlans, activeDeploymentPlans, activeTargets)...)
	issues = append(issues, s.domainTaskIssues(ctx, application, stages, activeDeploymentPlans, activeTargets)...)
	issues = append(issues, checkDuplicateKubernetesTargets(stages, activeDeploymentPlans, activeTargets)...)
	issues = append(issues, validateUpstreamArtifactStages(stages)...)
	_, _, productIssues, productErr := s.workflowBuildProducts(ctx, application, stages)
	if productErr != nil {
		if s.logger != nil {
			s.logger.Error("校验流水线构建产物名称失败", "operation", "pipeline_workflow_validate_build_products", "application_id", application.ID, "err", productErr)
		}
	} else {
		issues = append(issues, productIssues...)
	}
	return uniqueIssues(issues)
}

func validateWorkflowNotificationRules(
	node model.WorkflowNode,
	stageID string,
	activeChannels map[string]struct{},
) []WorkflowIssue {
	issues := make([]WorkflowIssue, 0)
	seen := make(map[string]struct{}, len(node.Config.Notifications))
	for _, rule := range node.Config.Notifications {
		if _, duplicate := seen[rule.ID]; duplicate {
			issues = append(issues, WorkflowIssue{
				Code: "duplicate_notification_rule", Message: fmt.Sprintf("任务“%s”的通知规则标识不能重复", node.Name),
				NodeID: node.ID, StageID: stageID,
			})
		}
		seen[rule.ID] = struct{}{}
		if rule.Title == "" || rule.Message == "" {
			issues = append(issues, WorkflowIssue{
				Code: "invalid_notification_template", Message: fmt.Sprintf("任务“%s”的通知规则需要填写通知标题和通知内容", node.Name),
				NodeID: node.ID, StageID: stageID,
			})
		}
		if rule.ChannelID == "" || (!rule.OnSuccess && !rule.OnFailure) {
			issues = append(issues, WorkflowIssue{
				Code: "invalid_notification_rule", Message: fmt.Sprintf("任务“%s”的通知规则需要选择渠道和至少一种发送时机", node.Name),
				NodeID: node.ID, StageID: stageID,
			})
			continue
		}
		if _, ok := activeChannels[rule.ChannelID]; !ok {
			issues = append(issues, WorkflowIssue{
				Code: "missing_notification_channel", Message: fmt.Sprintf("任务“%s”引用的通知渠道不存在或已停用", node.Name),
				NodeID: node.ID, StageID: stageID,
			})
		}
	}
	return issues
}

func validateWorkflowArtifactFlow(
	tasks []model.WorkflowNode,
	buildPlans map[string]model.BuildPlan,
	deploymentPlans map[string]model.DeploymentPlan,
	targets map[string]model.DeploymentTarget,
) []WorkflowIssue {
	issues := make([]WorkflowIssue, 0)
	priorBuilds := map[string]bool{}
	var artifactPlan *model.BuildPlan
	buildTaskSeen := false
	outputs := map[string]string{}
	for i := range tasks {
		next := tasks[i]
		switch next.Type {
		case model.WorkflowNodeBuild:
			for _, source := range next.Config.ArtifactNodeIDs {
				if !priorBuilds[source] {
					issues = append(issues, WorkflowIssue{Code: "invalid_upstream_artifact", Message: "汇总制品只能引用前序构建任务", NodeID: next.ID})
				}
			}
			priorBuilds[next.ID] = true
			buildTaskSeen = true
			plan, ok := buildPlans[next.Config.BuildPlanID]
			if !ok {
				artifactPlan = nil
			} else {
				artifactPlan = &plan
				if plan.Kind == model.BuildPlanDockerfile && next.Config.ImageTag != "" {
					key := plan.ImageRegistryID + "\x00" + strings.TrimSpace(next.Config.ImageName) + "\x00" + strings.TrimSpace(next.Config.ImageTag)
					if previous := outputs[key]; previous != "" {
						issues = append(issues, WorkflowIssue{Code: "duplicate_image_output", Message: "多个构建不能写入同一仓库、镜像名称和 Tag；共用镜像请引用同一构建任务", NodeID: previous})
						issues = append(issues, WorkflowIssue{Code: "duplicate_image_output", Message: "多个构建不能写入同一仓库、镜像名称和 Tag；共用镜像请引用同一构建任务", NodeID: next.ID})
					}
					outputs[key] = next.ID
				}
			}
		case model.WorkflowNodeDeploy:
			kind := deploymentPlans[next.Config.DeploymentPlanID].Kind
			if next.Config.DeploymentInputVersion == 1 && next.Config.DeploymentScript == "" && (kind == model.DeploymentPlanDocker || kind == model.DeploymentPlanCompose || kind == model.DeploymentPlanKubernetes) && !hasRegistryDeploymentInput(next.Config) && next.Config.ArtifactNodeID == "" {
				issues = append(issues, WorkflowIssue{Code: "missing_deployment_image", Message: "请选择镜像仓库、镜像与 Tag", NodeID: next.ID})
				if kind == model.DeploymentPlanKubernetes {
					continue
				}
			}
			for _, input := range next.Config.DeploymentInputs {
				if input.Kind == "upstream" {
					var sourcePlan model.BuildPlan
					for _, candidate := range tasks {
						if candidate.ID == input.ArtifactNodeID {
							sourcePlan = buildPlans[candidate.Config.BuildPlanID]
							break
						}
					}
					if !priorBuilds[input.ArtifactNodeID] || sourcePlan.Kind != model.BuildPlanScript || strings.TrimSpace(sourcePlan.ArtifactPath) == "" {
						issues = append(issues, WorkflowIssue{Code: "invalid_deployment_input_source", Message: "上游文件来源必须是前序已保存文件产物的构建任务", NodeID: next.ID})
					}
				}
			}
			if next.Config.DeploymentScript != "" || next.Config.DeploymentInputVersion == 1 && (hasRegistryDeploymentInput(next.Config) && deploymentPlans[next.Config.DeploymentPlanID].Kind != model.DeploymentPlanComposeStack || deploymentPlans[next.Config.DeploymentPlanID].Kind == model.DeploymentPlanScript) {
				continue
			}
			if plan, ok := deploymentPlans[next.Config.DeploymentPlanID]; ok && plan.Kind == model.DeploymentPlanComposeStack {
				config := independentComposeConfig(next.Config)
				if err := validateComposeBindingsYAML(plan.ComposeYAML, config); err != nil && next.Config.ComposeSource == nil {
					issues = append(issues, WorkflowIssue{Code: "invalid_compose_bindings", Message: "请检查 Compose 服务范围、镜像引用与 Tag 变量", NodeID: next.ID})
				}
				continue
			}
			if next.Config.ArtifactNodeID != "" {
				artifactPlan = nil
				for _, candidate := range tasks {
					if candidate.ID == next.Config.ArtifactNodeID && candidate.Type == model.WorkflowNodeBuild {
						if plan, ok := buildPlans[candidate.Config.BuildPlanID]; ok {
							artifactPlan = &plan
						}
						break
					}
				}
			}
			if artifactPlan == nil {
				// 构建任务已存在但方案无效时，前面的 missing_build_plan 已经给出准确原因，
				// 不再追加“缺少构建任务”这一条误导性的重复问题。
				if !buildTaskSeen {
					issues = append(issues, WorkflowIssue{
						Code: "missing_artifact_source", Message: fmt.Sprintf("部署任务“%s”前必须先执行构建制品任务", next.Name), NodeID: next.ID,
					})
				}
				break
			}
			deploymentPlan, planOK := deploymentPlans[next.Config.DeploymentPlanID]
			target, targetOK := targets[deploymentPlan.DeploymentTargetID]
			if planOK && deploymentPlan.DeploymentTargetID == "" {
				targetOK = true
				switch deploymentPlan.Kind {
				case model.DeploymentPlanScript, model.DeploymentPlanComposeStack:
					target.Platform = model.DeploymentSSH
				case model.DeploymentPlanKubernetes:
					target.Platform = model.DeploymentKubernetes
				default:
					target.Platform = model.DeploymentDocker
				}
			}
			if !planOK || !targetOK {
				break
			}
			if deploymentPlan.Kind != model.DeploymentPlanComposeStack && (next.Config.Compose != nil || len(next.Config.ComposeImages) > 0 || len(next.Config.ArtifactNodeIDs) > 0) {
				issues = append(issues, WorkflowIssue{Code: "compose_plan_required", Message: "多镜像配置需要选择 Compose 多镜像部署方案", NodeID: next.ID})
			}
			if target.Platform == model.DeploymentSSH && artifactPlan.Kind != model.BuildPlanScript {
				issues = append(issues, WorkflowIssue{
					Code: "artifact_kind_mismatch", Message: fmt.Sprintf("部署任务“%s”需要文件制品，请选择脚本构建方案", next.Name), NodeID: next.ID,
				})
			}
			if target.Platform == model.DeploymentSSH && artifactPlan.Kind == model.BuildPlanScript && strings.TrimSpace(artifactPlan.ArtifactPath) == "" {
				issues = append(issues, WorkflowIssue{
					Code: "artifact_not_saved", Message: fmt.Sprintf("部署任务“%s”需要文件制品，请在上游 Shell 构建方案中开启保存产物", next.Name), NodeID: next.ID,
				})
			}
			if (target.Platform == model.DeploymentDocker || target.Platform == model.DeploymentKubernetes) && artifactPlan.Kind != model.BuildPlanDockerfile {
				issues = append(issues, WorkflowIssue{
					Code: "artifact_kind_mismatch", Message: fmt.Sprintf("部署任务“%s”需要镜像制品，请选择 Dockerfile 构建方案", next.Name), NodeID: next.ID,
				})
			}
			if target.Platform == model.DeploymentKubernetes && artifactPlan.Kind == model.BuildPlanDockerfile && artifactPlan.ImageRegistryID == "" {
				issues = append(issues, WorkflowIssue{
					Code: "kubernetes_registry_required", Message: fmt.Sprintf("部署任务“%s”面向 Kubernetes，构建方案必须选择镜像仓库", next.Name), NodeID: next.ID,
				})
			}
		}
	}
	return issues
}

func workflowTasks(stages []model.WorkflowStage) []model.WorkflowNode {
	count := 0
	for i := range stages {
		count += len(stages[i].Tasks)
	}
	result := make([]model.WorkflowNode, 0, count)
	for i := range stages {
		result = append(result, stages[i].Tasks...)
	}
	return result
}

func hasWorkflowIssue(issues []WorkflowIssue, code string) bool {
	for i := range issues {
		if issues[i].Code == code {
			return true
		}
	}
	return false
}

func hasWorkflowSaveBlockingIssue(issues []WorkflowIssue) bool {
	for _, code := range []string{
		"deployment_plan_environment_mismatch",
		"deployment_plan_target_mismatch",
		"deployment_override_permission_denied",
		"invalid_domain_task",
	} {
		if hasWorkflowIssue(issues, code) {
			return true
		}
	}
	return false
}

func uniqueIssues(issues []WorkflowIssue) []WorkflowIssue {
	result := make([]WorkflowIssue, 0, len(issues))
	seen := make(map[string]struct{}, len(issues))
	for i := range issues {
		key := issues[i].Code + "\x00" + issues[i].StageID + "\x00" + issues[i].NodeID
		if _, exists := seen[key]; exists {
			continue
		}
		seen[key] = struct{}{}
		result = append(result, issues[i])
	}
	return result
}

func containsEvent(events []string, expected string) bool {
	for _, event := range events {
		if event == expected {
			return true
		}
	}
	return false
}

func workflowNodeSupportsManualRelease(node model.WorkflowNode) bool {
	return node.Type == model.WorkflowNodeTrigger && containsEvent(node.Config.Events, "manual")
}

func workflowHasManualReleaseSource(workflow *model.ReleaseWorkflow) bool {
	return workflow != nil && workflowNodeSupportsManualRelease(workflow.Source)
}

func workflowHasApprovalNode(stages []model.WorkflowStage) bool {
	for i := range stages {
		for j := range stages[i].Tasks {
			if !stages[i].Tasks[j].Disabled && stages[i].Tasks[j].Type == model.WorkflowNodeApproval {
				return true
			}
		}
	}
	return false
}

func workflowFindNode(source model.WorkflowNode, stages []model.WorkflowStage, nodeID string) (model.WorkflowNode, bool) {
	if source.ID == nodeID {
		return source, true
	}
	for i := range stages {
		for j := range stages[i].Tasks {
			if stages[i].Tasks[j].ID == nodeID {
				return stages[i].Tasks[j], true
			}
		}
	}
	return model.WorkflowNode{}, false
}

func workflowNextNode(source model.WorkflowNode, stages []model.WorkflowStage, currentID string) (model.WorkflowNode, bool, bool) {
	tasks := workflowTasks(stages)
	if currentID == source.ID {
		if len(tasks) == 0 {
			return model.WorkflowNode{}, false, true
		}
		return tasks[0], true, false
	}
	for i := range tasks {
		if tasks[i].ID != currentID {
			continue
		}
		if i+1 == len(tasks) {
			return model.WorkflowNode{}, false, true
		}
		return tasks[i+1], true, false
	}
	return model.WorkflowNode{}, false, false
}

func cloneWorkflowStages(stages []model.WorkflowStage) []model.WorkflowStage {
	data, _ := json.Marshal(stages)
	var clone []model.WorkflowStage
	_ = json.Unmarshal(data, &clone)
	if clone == nil {
		clone = []model.WorkflowStage{}
	}
	return clone
}

func workflowStageForTask(stages []model.WorkflowStage, nodeID string) (model.WorkflowStage, bool) {
	for i := range stages {
		for j := range stages[i].Tasks {
			if stages[i].Tasks[j].ID == nodeID {
				return stages[i], true
			}
		}
	}
	return model.WorkflowStage{}, false
}

func workflowSnapshotJSON(workflow *model.ReleaseWorkflow) (string, error) {
	if workflow == nil || workflow.SchemaVersion != model.WorkflowSchemaVersion {
		return "", ErrInvalidWorkflow
	}
	data, err := json.Marshal(workflowSnapshot{
		SchemaVersion: workflow.SchemaVersion, Source: workflow.Source, Stages: workflow.Stages,
		ApprovalEnabled: workflowHasApprovalNode(workflow.Stages),
	})
	if err != nil {
		return "", fmt.Errorf("保存流水线快照失败: %w", err)
	}
	return string(data), nil
}

func workflowStageName(stages []model.WorkflowStage, nodeID string) string {
	for i := range stages {
		for j := range stages[i].Tasks {
			if stages[i].Tasks[j].ID == nodeID {
				return stages[i].Name
			}
		}
	}
	return ""
}

func workflowTaskCount(stages []model.WorkflowStage) int {
	count := 0
	for i := range stages {
		count += len(stages[i].Tasks)
	}
	return count
}

func workflowHasTaskType(stages []model.WorkflowStage, taskType model.WorkflowNodeType) bool {
	for i := range stages {
		for j := range stages[i].Tasks {
			if stages[i].Tasks[j].Type == taskType {
				return true
			}
		}
	}
	return false
}

func (s *Service) newResolvedWorkflowRun(
	ctx context.Context,
	application *model.Application,
	workflow *model.ReleaseWorkflow,
	node model.WorkflowNode,
	trigger, ref, commitSHA, actorID, message string,
	now time.Time,
) (*model.PipelineRun, error) {
	return s.newStageResolvedWorkflowRun(ctx, application, workflow, node, trigger, ref, commitSHA, actorID, message, now)
}

func (s *Service) newStageResolvedWorkflowRun(
	ctx context.Context,
	application *model.Application,
	workflow *model.ReleaseWorkflow,
	node model.WorkflowNode,
	trigger, ref, commitSHA, actorID, message string,
	now time.Time,
) (*model.PipelineRun, error) {
	return s.newStageResolvedWorkflowRunWithDatabase(ctx, s.db, application, workflow, node, trigger, ref, commitSHA, actorID, message, now, false)
}

func (s *Service) newStageResolvedWorkflowRunWithDatabase(
	ctx context.Context,
	database *gorm.DB,
	application *model.Application,
	workflow *model.ReleaseWorkflow,
	node model.WorkflowNode,
	trigger, ref, commitSHA, actorID, message string,
	now time.Time,
	blockDeploymentDenials bool,
) (*model.PipelineRun, error) {
	if application == nil || workflow == nil || application.DepartmentID == "" ||
		(workflow.DepartmentID != "" && workflow.DepartmentID != application.DepartmentID) || (workflow.ProjectID != "" && workflow.ProjectID != application.ProjectID) {
		return nil, ErrInvalidWorkflow
	}
	if workflow.SchemaVersion != model.WorkflowSchemaVersion || node.ID != workflow.Source.ID || node.Type != model.WorkflowNodeTrigger {
		return nil, ErrInvalidWorkflow
	}
	resolved := *workflow
	taskFailures := map[string]string{}
	ctx, taskDiagnostics := withWorkflowTaskDiagnostics(ctx, workflow)
	for _, issue := range workflowStructureIssues(workflow.Source, workflow.Stages) {
		if issue.Code != "disabled_upstream_task" {
			s.logger.WarnContext(ctx, "流水线结构无效", "operation", "workflow_run_structure", "workflow_id", workflow.ID, "issue_code", issue.Code, "err", ErrInvalidWorkflow)
			return nil, ErrInvalidWorkflow
		}
		taskFailures[issue.NodeID] = issue.Message
	}
	resolved.Stages = enabledWorkflowStages(tagOnlyWorkflowStages(cloneWorkflowStages(workflow.Stages)))
	if len(resolved.Stages) == 0 {
		s.logger.WarnContext(ctx, "流水线没有已开启的任务", "operation", "workflow_run_enabled_tasks", "workflow_id", workflow.ID, "err", ErrInvalidWorkflow)
		return nil, ErrInvalidWorkflow
	}
	for i := range resolved.Stages {
		for j := range resolved.Stages[i].Tasks {
			resolved.Stages[i].Tasks[j].Config.ConfigurationDirectory = ""
			if resolved.Stages[i].Tasks[j].Config.Compose != nil {
				resolved.Stages[i].Tasks[j].Config.Compose.EnvFile = ""
			}
			for _, file := range resolved.Stages[i].Tasks[j].Config.ConfigurationFiles {
				if !configfile.ValidPath(file.Path) {
					validationErr := fmt.Errorf("%w：配置文件路径只能填写应用配置目录下的相对路径", ErrInvalidWorkflow)
					s.logger.ErrorContext(ctx, "配置文件路径不是相对路径", "operation", "configuration_relative_path", "application_id", application.ID, "node_id", resolved.Stages[i].Tasks[j].ID, "err", validationErr)
					s.recordWorkflowTaskFailure(ctx, taskFailures, resolved.Stages[i].Tasks[j].ID, "workflow_configuration_path", "配置文件路径只能填写应用配置目录下的相对路径", validationErr)
					break
				}
			}
		}
	}
	// 代码事件和调度从已读取的应用恢复项目范围；请求携带的范围必须与应用一致。
	variableContext := ctx
	if scope, ok := projectdatabase.DepartmentScopeFromContext(ctx); ok && scope.ProjectID != "" {
		if scope.ProjectID != application.ProjectID || scope.DepartmentID != application.DepartmentID {
			s.logger.Error("应用环境配置范围不一致", "operation", "application_environment_scope", "application_id", application.ID, "err", cicd.ErrScope)
			return nil, cicd.ErrScope
		}
	} else {
		variableContext = projectdatabase.WithDepartmentScope(ctx, projectdatabase.DepartmentScope{ProjectID: application.ProjectID, DepartmentID: application.DepartmentID})
	}
	delivery := cicd.New(database, s.secrets, s.logger)
	variableBindings := make(map[string][]model.DeliveryVariableBinding)
	configurationBindings := make(map[string][]model.DeploymentConfigBinding)
	policies := make(map[string]model.EnvironmentReleasePolicy)
	authorityID := actorID
	if authorityID == "" || authorityID == "system" {
		authorityID = workflow.UpdatedBy
		if authorityID == "" {
			authorityID = workflow.CreatedBy
		}
	}
	authorityScope, _ := projectdatabase.DepartmentScopeFromContext(variableContext)
	authorityScope.UserID = authorityID
	variableContext = projectdatabase.WithDepartmentScope(variableContext, authorityScope)
	grant := access.ApplicationExecutionAccessFromContext(ctx)
	if grant != (access.ApplicationExecutionAccess{}) && workflowHasTaskType(resolved.Stages, model.WorkflowNodeRegisterDomain) {
		s.logger.WarnContext(ctx, "仅应用所属项目可执行注册域名任务", "operation", "workflow_domain_owner", "application_id", application.ID, "err", cicd.ErrExecutionAuthorization)
		return nil, cicd.ErrExecutionAuthorization
	}
	if err := s.checkApplicationExecutionGrant(variableContext, database, application.ID, authorityID, "pipeline_run.execute", grant); err != nil {
		return nil, err
	}
	variableContext = projectdatabase.WithDeploymentInfrastructure(variableContext)
	if err := s.expandDeploymentHostsForRun(variableContext, database, &resolved, taskFailures); err != nil {
		return nil, err
	}
	buildPlans := make(map[string]workflowBuildPlanSnapshot)
	deploymentPlans := make(map[string]workflowDeploymentPlanSnapshot)
	deploymentTargets := make(map[string]workflowDeploymentTargetSnapshot)
	resolvedBuildPlans := make(map[string]model.BuildPlan)
	resolvedDeploymentPlans := make(map[string]model.DeploymentPlan)
	resolvedDeploymentTargets := make(map[string]model.DeploymentTarget)
	for i := range resolved.Stages {
		for j := range resolved.Stages[i].Tasks {
			current := &resolved.Stages[i].Tasks[j]
			if taskFailures[current.ID] != "" {
				continue
			}
			resource := "任务配置"
			resolveErr := func() error {
				switch current.Type {
				case model.WorkflowNodeBuild:
					resource = "构建方案"
					var plan model.BuildPlan
					if current.Config.InlineBuild != nil {
						plan = *current.Config.InlineBuild
						plan.ID = inlineBuildIdentity(workflow.ID, current.ID)
						plan.ProjectID, plan.DepartmentID = application.ProjectID, application.DepartmentID
						current.Config.BuildPlanID = plan.ID
						if len(current.Config.BuildOutputs) > 0 {
							plan.ArtifactPath = ".edo-build-outputs"
						}
						if plan.Kind == model.BuildPlanDockerfile && plan.ImageRegistryID == "" {
							resource = "构建镜像仓库"
							return ErrInvalidWorkflow
						}
						resource = "构建镜像仓库"
						if err := s.validateBuildPlanRegistry(ctx, plan.ImageRegistryID); err != nil {
							return err
						}
					} else {
						if current.Config.BuildPlanID == "" {
							return ErrInvalidWorkflow
						}
						readErr := s.readWorkflowSnapshotResource(ctx, database.WithContext(ctx).Where("uuid = ? AND is_active = ?", current.Config.BuildPlanID, true), &plan)
						if readErr != nil {
							if errors.Is(readErr, errWorkflowSnapshotUnavailable) {
								return readErr
							}
							return ErrBuildPlanNotFound
						}
						if plan.DepartmentID != application.DepartmentID || plan.ProjectID != application.ProjectID {
							return ErrInvalidWorkflow
						}
					}
					if plan.Kind == model.BuildPlanDockerfile {
						resource = "构建平台"
						plan.TargetStage = workflowBuildTarget(current.Config, plan)
						var platformErr error
						plan.Platform, platformErr = workflowSelectedBuildPlatform(current.Config, plan)
						if platformErr != nil {
							s.logger.WarnContext(ctx, "构建平台无效", "operation", "workflow_build_platform_resolve", "node_id", current.ID, "build_plan_id", plan.ID, "err", platformErr)
							return platformErr
						}
					}
					if plan.Kind == model.BuildPlanDockerfile && !validBuildTarget(plan.TargetStage) {
						resource = "Docker 构建阶段"
						s.logger.WarnContext(ctx, "构建目标阶段无效", "operation", "workflow_build_target_resolve", "node_id", current.ID, "build_plan_id", plan.ID, "err", ErrInvalidBuildTarget)
						return ErrInvalidBuildTarget
					}
					entry := buildPlanSnapshot(plan)
					if plan.Kind == model.BuildPlanScript {
						resource = "自定义构建运行镜像"
						entry.RuntimeImage = effectiveBuildRuntimeImage(current.Config, entry)
						if !dockerengine.ValidRuntimeImage(entry.RuntimeImage) {
							return errBuildRuntimeImage
						}
					}
					entry.Outputs = current.Config.BuildOutputs
					buildPlans[current.ID] = entry
					resolvedBuildPlans[plan.ID] = plan
				case model.WorkflowNodeDeploy:
					resource = "部署方案"
					var plan model.DeploymentPlan
					var target model.DeploymentTarget
					managedWorkingDirectory := false
					sourcePlanID := ""
					if current.Config.InlineDeploymentPlan != nil {
						inlinePlan, inlineTarget, resolveErr := s.resolveInlineDeploymentPlan(variableContext, application, workflow.ID, *current, database)
						if resolveErr != nil {
							return resolveErr
						}
						plan, target = *inlinePlan, *inlineTarget
						current.Config.DeploymentPlanID = plan.ID
					} else {
						if current.Config.DeploymentPlanID == "" {
							return ErrInvalidWorkflow
						}
						readErr := s.readWorkflowSnapshotResource(ctx, database.WithContext(ctx).Where("uuid = ? AND is_active = ?", current.Config.DeploymentPlanID, true), &plan)
						if readErr != nil {
							if errors.Is(readErr, errWorkflowSnapshotUnavailable) {
								return readErr
							}
							return ErrDeploymentPlanNotFound
						}
						if plan.DepartmentID != application.DepartmentID || plan.ProjectID != application.ProjectID {
							return ErrInvalidWorkflow
						}
						plan = model.WorkflowDeploymentSnapshotBase(plan, current.Config.DeploymentOverride)
						var originalTarget *model.DeploymentTarget
						if plan.DeploymentTargetID != "" {
							resource = "部署目标"
							readErr := s.readWorkflowSnapshotResource(ctx, database.WithContext(ctx).Where("uuid = ? AND is_active = ?", plan.DeploymentTargetID, true), &target)
							if readErr != nil {
								if errors.Is(readErr, errWorkflowSnapshotUnavailable) {
									return readErr
								}
								return deployment.ErrTargetNotFound
							}
							if target.DepartmentID != application.DepartmentID || target.ProjectID != application.ProjectID || !deploymentPlanSupportsTarget(plan.Kind, target.Platform) {
								return ErrInvalidWorkflow
							}
							originalTarget = &target
						}
						resource = "部署方案配置"
						effective, resolvedTarget, resolveErr := s.resolveWorkflowLibraryPlan(variableContext, application, workflow.ID, *current, plan, originalTarget, database)
						if resolveErr != nil || resolvedTarget == nil {
							if resolveErr != nil {
								return resolveErr
							}
							return ErrInvalidWorkflow
						}
						if effective.ID != plan.ID {
							sourcePlanID = plan.ID
						}
						plan, target = *effective, *resolvedTarget
						current.Config.DeploymentPlanID = plan.ID
					}
					if current.Config.InlineDeploymentPlan == nil && current.Config.ExecutionHostID != "" {
						resource = "执行主机"
						resolvedTarget, err := s.deployments.WithTransaction(database).ResolveHostTarget(variableContext, target, current.Config.ExecutionHostID)
						if err != nil {
							return err
						}
						target = *resolvedTarget
						plan.DeploymentTargetID, plan.DeploymentTarget = target.ID, &target
					}
					if current.Config.ComposeSource != nil && current.Config.ComposeSource.Kind != "upstream" {
						resource = "Compose 文件来源"
						content, sourceErr := s.runtimeComposeDefinition(ctx, *application, *current, target.EnvironmentID, ref, commitSHA, authorityID)
						if sourceErr != nil {
							return sourceErr
						}
						plan.ComposeYAML = content
					}
					model.ApplyDeploymentExecution(&current.Config, plan.ExecutionConfig)
					resource = "部署镜像仓库"
					if err := s.freezeSavedDeploymentRegistry(variableContext, database, current, plan.Kind, authorityID); err != nil {
						return err
					}
					resource = "上游构建关联"
					if err := resolveDeploymentBuildBindings(current, resolved.Stages); err != nil {
						return err
					}
					if current.Config.Kubernetes != nil {
						resource = "Kubernetes 部署配置"
						authScope, _ := projectdatabase.DepartmentScopeFromContext(variableContext)
						authScope.UserID = authorityID
						checkCtx := projectdatabase.WithDepartmentScope(variableContext, authScope)
						if err := s.validateKubernetesTemplateConfiguration(checkCtx, database, current.Config.Kubernetes); err != nil {
							return err
						}
						// 现场重名及资源权限由本任务实际执行的 DeployTemplate 在写入前复核，
						// 不在创建整条流水线时重复探测下游集群。
					}
					resource = "执行主机或集群"
					available, environmentErr := s.deploymentEnvironmentAvailable(variableContext, database, target, "pipeline_run_environment_validate")
					if environmentErr != nil {
						return environmentErr
					}
					if !available {
						return ErrInvalidWorkflow
					}
					if len(current.Config.RuntimeServices) > 0 {
						resource = "执行主机 Docker 能力"
						var capability model.HostCapability
						if err := database.WithContext(ctx).Where("host_id = ? AND kind = ? AND status = ?", target.HostID, model.HostCapabilityDocker, model.HostCapabilityReady).First(&capability).Error; err != nil {
							s.logger.Warn("关联服务的 Docker 运行时不可用", "operation", "workflow_custom_runtime_freeze", "node_id", current.ID, "host_id", target.HostID, "err", err)
							return ErrInvalidWorkflow
						}
						target.RuntimeID = capability.RuntimeID
					}
					if plan.Kind == model.DeploymentPlanComposeStack && target.WorkingDirectory == "" {
						resource = "Compose 部署目录"
						directory, directoryErr := s.deployments.ResolveComposeWorkingDirectory(variableContext, target, application.Name)
						if directoryErr != nil {
							return directoryErr
						}
						target.WorkingDirectory, managedWorkingDirectory = directory, true
					}
					resource = "部署节点架构"
					architectures, architectureErr := s.deploymentTargetArchitectures(variableContext, database, target)
					if architectureErr != nil {
						if s.logger != nil {
							s.logger.Error("部署目标架构不可用", "operation", "pipeline_target_architecture_resolve",
								"application_id", application.ID, "workflow_id", workflow.ID,
								"deployment_target_id", target.ID, "host_id", target.HostID, "runtime_id", target.RuntimeID, "err", architectureErr)
						}
						return architectureErr
					}
					dockerConfig := plan.DockerConfig
					if plan.Kind == model.DeploymentPlanDocker {
						resource = "Docker 容器配置"
						normalized, configErr := dockerengine.NormalizeContainerConfig(dockerConfig)
						if configErr != nil {
							return ErrInvalidWorkflow
						}
						dockerConfig = normalized
						resource = "Docker 容器名称"
						workloadName, nameErr := deployment.ResolveDockerWorkloadName(
							target.WorkloadName, application.Name, application.ID, plan.ID, target.ID,
						)
						if nameErr != nil {
							return ErrInvalidWorkflow
						}
						target.WorkloadName = workloadName
					}
					deploymentPlans[current.ID] = workflowDeploymentPlanSnapshot{
						ID: plan.ID, Kind: plan.Kind, Script: plan.Script, Kubernetes: current.Config.Kubernetes, SourcePlanID: sourcePlanID,
						ComposeYAML: plan.ComposeYAML, ServiceName: plan.ServiceName,
						DockerConfig:   dockerConfig,
						TimeoutSeconds: plan.TimeoutSeconds,
					}
					deploymentTargets[current.ID] = workflowDeploymentTargetSnapshot{
						ID: target.ID, ProjectID: target.ProjectID, DepartmentID: target.DepartmentID, Name: target.Name, Platform: target.Platform,
						EnvironmentID: target.EnvironmentID, HostID: target.HostID, Architecture: singleTargetArchitecture(architectures), Architectures: architectures, RuntimeID: target.RuntimeID,
						WorkingDirectory: target.WorkingDirectory, ManagedWorkingDirectory: managedWorkingDirectory, Namespace: target.Namespace,
						WorkloadName: target.WorkloadName, ContainerName: target.ContainerName,
						RolloutTimeout: target.RolloutTimeout,
					}
					resolvedDeploymentPlans[plan.ID] = plan
					resolvedDeploymentTargets[target.ID] = target
				}
				return nil
			}()
			if resolveErr != nil {
				if errors.Is(resolveErr, errWorkflowSnapshotUnavailable) {
					return nil, resolveErr
				}
				// 发布计划要在创建任何运行前发现明确的缺权。读取失败等不确定错误仍由原任务处理。
				var denied kubernetesPermissionDenied
				if blockDeploymentDenials && current.Type == model.WorkflowNodeDeploy && errors.As(resolveErr, &denied) {
					s.logger.WarnContext(ctx, "发布计划部署权限不足", "operation", "release_plan_deployment_permission",
						"application_id", application.ID, "workflow_id", workflow.ID, "node_id", current.ID, "actor_id", authorityID, "err", resolveErr)
					return nil, kubernetesPermissionDenied(fmt.Sprintf("应用“%s”的部署任务“%s”%s。", application.Name, current.Name, denied))
				}
				s.recordWorkflowTaskFailure(ctx, taskFailures, current.ID, "workflow_task_resources", workflowResourceFailureMessage(resource, resolveErr), resolveErr)
			}

		}
	}
	for _, stage := range resolved.Stages {
		for _, task := range stage.Tasks {
			if taskFailures[task.ID] != "" {
				continue
			}
			bindingErr := func() error {
				if len(task.Config.VariableNames) == 0 && task.Type != model.WorkflowNodeDeploy {
					return nil
				}
				usage, envID := "build", task.Config.VariableEnvironmentID
				if task.Type == model.WorkflowNodeDeploy {
					usage = "deploy"
					envID = deploymentTargets[task.ID].EnvironmentID
				}
				if task.Type == model.WorkflowNodeDeploy && len(task.Config.ConfigurationFiles) > 0 {
					kind := deploymentPlans[task.ID].Kind
					if kind == model.DeploymentPlanDocker && deploymentPlans[task.ID].DockerConfig.DeploymentScript != "" && task.Config.DeploymentInputVersion == 0 {
						s.logger.Warn("Docker 完整命令不能混用配置注入", "operation", "configuration_docker_script", "node_id", task.ID)
						return fmt.Errorf("%w：选择配置文件时请使用结构化 Docker 部署方案", ErrInvalidWorkflow)
					}
					if kind != model.DeploymentPlanDocker && kind != model.DeploymentPlanCompose && kind != model.DeploymentPlanComposeStack && kind != model.DeploymentPlanScript {
						return ErrInvalidWorkflow
					}
					if permissionErr := s.requireDeliveryPermissionWithDatabase(variableContext, database, authorityID, "delivery_variable.execute"); permissionErr != nil {
						return permissionErr
					}
					configs, freezeErr := delivery.FreezeConfigFiles(variableContext, application.ProjectID, application.ID, envID, ref, task.Config.ConfigurationFiles)
					if freezeErr != nil {
						return freezeErr
					}
					configurationBindings[task.ID] = configs
				}
				var binding []model.DeliveryVariableBinding
				var bindingErr error
				if task.Type == model.WorkflowNodeDeploy {
					binding, bindingErr = delivery.FreezeDeploymentVariables(variableContext, application.ProjectID, application.ID, envID, ref, task.Config.VariableNames)
				} else {
					binding, bindingErr = delivery.FreezeVariables(variableContext, application.ProjectID, application.ID, envID, usage, ref, task.Config.VariableNames)
				}
				if bindingErr != nil {
					return bindingErr
				}
				if len(binding) > 0 {
					if permissionErr := s.requireDeliveryPermissionWithDatabase(variableContext, database, authorityID, "delivery_variable.execute"); permissionErr != nil {
						return permissionErr
					}
				}
				for _, variable := range binding {
					if variable.Kind == "env_file" && deploymentPlans[task.ID].Kind != model.DeploymentPlanComposeStack && deploymentPlans[task.ID].Kind != model.DeploymentPlanCompose {
						s.logger.Error("env 文件只能用于 Compose 部署", "operation", "workflow_env_file_target", "node_id", task.ID, "err", ErrInvalidWorkflow)
						return ErrInvalidWorkflow
					}
				}
				if len(binding) > 0 {
					variableBindings[task.ID] = binding
				}
				return nil
			}()
			if bindingErr != nil {
				s.recordWorkflowTaskFailure(ctx, taskFailures, task.ID, "workflow_task_bindings", "任务变量或配置文件不可用，请检查配置及使用权限", bindingErr)
			}
		}
	}

	for i := range resolved.Stages {
		for j := range resolved.Stages[i].Tasks {
			task := &resolved.Stages[i].Tasks[j]
			if buildPlans[task.ID].Kind == model.BuildPlanDockerfile && strings.TrimSpace(task.Config.ImageTag) == "" {
				// 自动版本只冻结到本次运行，保留已保存的工作流及历史运行。
				task.Config.ImageTag = "${EDO_GIT_TAG}"
			}
			if deploymentPlans[task.ID].Kind == model.DeploymentPlanComposeStack {
				task.Config = independentComposeConfig(task.Config)
			}
		}
	}
	sources, sourceFailures := collectArtifactSourcesByTask(resolved.Stages, true)
	for nodeID, sourceErr := range sourceFailures {
		s.recordWorkflowTaskFailure(ctx, taskFailures, nodeID, "workflow_task_artifact_source", "上游制品来源无效，请检查此任务引用的构建任务", sourceErr)
	}
	for i := range resolved.Stages {
		for j := range resolved.Stages[i].Tasks {
			task := &resolved.Stages[i].Tasks[j]
			if source := sources[task.ID]; source != "" {
				task.Config.ArtifactNodeID = source
			}
		}
	}
	// 制品依赖仍在创建快照时核验；异常只冻结到消费该制品的任务。
	for _, issue := range append(validateUpstreamArtifactStages(resolved.Stages), validateWorkflowArtifactFlow(
		workflowTasks(resolved.Stages), resolvedBuildPlans, resolvedDeploymentPlans, resolvedDeploymentTargets,
	)...) {
		s.recordWorkflowTaskFailure(ctx, taskFailures, issue.NodeID, "workflow_task_artifact_flow", issue.Message, ErrInvalidWorkflow)
	}

	for i := range resolved.Stages {
		var tasks []model.WorkflowNode
		for _, task := range resolved.Stages[i].Tasks {
			if taskFailures[task.ID] != "" {
				tasks = append(tasks, task)
				continue
			}
			policyErr := func() error {
				envID := task.Config.VariableEnvironmentID
				if task.Type == model.WorkflowNodeDeploy {
					envID = deploymentTargets[task.ID].EnvironmentID
				}
				if task.Config.Migration != nil {
					if permissionErr := s.requireDeliveryPermissionWithDatabase(ctx, database, authorityID, "application_database.execute"); permissionErr != nil {
						return permissionErr
					}
					target, err := delivery.FindDatabase(ctx, application.ProjectID, application.ID, task.Config.Migration.DatabaseID)
					if err != nil {
						return err
					}
					task.Config.Migration.Version = target.Version
					task.Config.Migration.Fingerprint = target.Fingerprint
					envID = target.EnvironmentID
				}
				if task.Type == model.WorkflowNodeDeploy || task.Config.Migration != nil {
					policy, policyErr := delivery.Policy(ctx, application.ProjectID, envID, ref, now)
					if policyErr != nil {
						return policyErr
					}
					if policy != nil {
						policies[task.ID] = *policy
						if policy.RequireApproval {
							gateID := "policy-" + sha256Digest([]byte(task.ID))[:24]
							tasks = append(tasks, model.WorkflowNode{ID: gateID, Name: "主机组发布审核", Type: model.WorkflowNodeApproval})
							policies[gateID] = *policy
						}
					}
					if task.Config.Migration != nil {
						gateID := "database-" + sha256Digest([]byte(task.ID))[:24]
						tasks = append(tasks, model.WorkflowNode{ID: gateID, Name: "数据库变更审核", Type: model.WorkflowNodeApproval})
					}
				}

				return nil
			}()
			if policyErr != nil {
				s.recordWorkflowTaskFailure(ctx, taskFailures, task.ID, "workflow_task_release_policy", "任务发布策略或数据库授权不可用，请检查配置及执行权限", policyErr)
			}
			tasks = append(tasks, task)
		}
		resolved.Stages[i].Tasks = tasks
	}
	for _, issue := range checkDuplicateKubernetesTargets(resolved.Stages, resolvedDeploymentPlans, resolvedDeploymentTargets) {
		s.recordWorkflowTaskFailure(ctx, taskFailures, issue.NodeID, "workflow_task_duplicate_target", issue.Message, ErrInvalidWorkflow)
	}
	run, err := newWorkflowRun(application, &resolved, node, trigger, ref, commitSHA, actorID, message, now)
	if err != nil {
		return nil, err
	}
	run.AccessProjectID, run.ApplicationProjectAssignmentID = grant.ProjectID, grant.AssignmentID
	outputs := map[string]string{}
	for i := range resolved.Stages {
		for j := range resolved.Stages[i].Tasks {
			task := &resolved.Stages[i].Tasks[j]
			plan, ok := buildPlans[task.ID]
			if !ok || plan.Kind != model.BuildPlanDockerfile || taskFailures[task.ID] != "" {
				continue
			}
			prepared := &executionContext{run: *run, application: *application, node: *task}
			name, nameErr := executionNodeImageName(prepared)
			tag, tagErr := executionNodeImageTag(prepared)
			key := plan.ImageRegistryID + "/" + name + ":" + tag
			if nameErr != nil || tagErr != nil || outputs[key] != "" {
				if s.logger != nil {
					s.logger.Error("流水线构建镜像名称或 Tag 无效或重复", "operation", "pipeline_image_output_validate", "application_id", application.ID, "workflow_node_id", task.ID, "err", errors.Join(nameErr, tagErr, ErrInvalidWorkflow))
				}
				s.recordWorkflowTaskFailure(ctx, taskFailures, task.ID, "workflow_task_image_output", "镜像名称、Tag 无效或与其他构建任务重复，请检查配置", errors.Join(nameErr, tagErr, ErrInvalidWorkflow))
				if previous := outputs[key]; previous != "" {
					taskFailures[previous] = taskFailures[task.ID]
				}
				continue
			}
			// 默认名称与用户变量都在创建运行时解析，应用改名不改变本次构建的镜像身份。
			task.Config.ImageName = name
			outputs[key] = task.ID
		}
	}
	configurationDirectory := ""
	hasDeploymentInputs := false
	directoryTasks := map[string]bool{}
	for _, stage := range resolved.Stages {
		for _, node := range stage.Tasks {
			if node.Config.DeploymentInputVersion == 1 {
				hasDeploymentInputs = true
				directoryTasks[node.ID] = true
			}
			parameters, _ := configfile.ParseEnvFileParameters(node.Config.DeploymentParameters, node.Config.ConfigurationFiles)
			for _, parameter := range parameters {
				if parameter.Configuration {
					hasDeploymentInputs = true
					directoryTasks[node.ID] = true
				}
			}
		}
	}
	if len(configurationBindings) > 0 || hasDeploymentInputs {
		var directoryErr error
		configurationDirectory, directoryErr = configfile.ApplicationDirectory(application.Name)
		if directoryErr != nil {
			s.logger.ErrorContext(ctx, "生成应用配置目录失败", "operation", "application_configuration_directory", "application_id", application.ID, "err", directoryErr)
			for nodeID := range directoryTasks {
				s.recordWorkflowTaskFailure(ctx, taskFailures, nodeID, "workflow_task_configuration_directory", "应用配置目录不可用，请检查应用名称", directoryErr)
			}
			for nodeID := range configurationBindings {
				taskFailures[nodeID] = "应用配置目录不可用，请检查应用名称"
			}
		}
	}
	registryInputs := map[string][]workflowRegistryInput{}
	for _, stage := range resolved.Stages {
		for _, node := range stage.Tasks {
			if taskFailures[node.ID] != "" {
				continue
			}
			if deploymentPlans[node.ID].Kind == model.DeploymentPlanKubernetes && model.UsesRegistryDeploymentImage(node.Config) {
				continue // 镜像可能由前序构建生成；在部署节点开始后解析 Tag 并冻结摘要。
			}
			bindings, inputErr := s.freezeDeploymentRegistryInputs(variableContext, database, node, authorityID)
			if inputErr != nil {
				s.recordWorkflowTaskFailure(ctx, taskFailures, node.ID, "workflow_task_registry_inputs", "镜像输入不可用，请检查镜像仓库、Tag 及使用权限", inputErr)
				continue
			}
			if len(bindings) > 0 {
				registryInputs[node.ID] = bindings
			}
		}
	}
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	snapshot, err := json.Marshal(workflowSnapshot{
		TaskFailures:                     taskFailures,
		TaskDiagnostics:                  taskDiagnostics.entries,
		DefaultTerminalTools:             true,
		DefaultContainerInit:             true,
		PreserveComposeImageReferences:   true,
		IndependentDeploymentImages:      true,
		RegistryInputs:                   registryInputs,
		ApplicationConfigDirectory:       configurationDirectory,
		DirectConfigurationPaths:         true,
		ExplicitDeploymentRegistries:     true,
		DeferredKubernetesRegistryImages: true,
		SchemaVersion:                    resolved.SchemaVersion, Source: resolved.Source, Stages: resolved.Stages,
		ExecutionVersion: 2, VariableBindings: variableBindings, ConfigurationBindings: configurationBindings, ReleasePolicies: policies, AuthorityID: authorityID,
		BuildPlans:      buildPlans,
		DeploymentPlans: deploymentPlans, DeploymentTargets: deploymentTargets,
		ApprovalEnabled: workflowHasApprovalNode(resolved.Stages),
	})
	if err != nil {
		return nil, fmt.Errorf("保存流水线快照失败: %w", err)
	}
	run.WorkflowSnapshot = string(snapshot)
	return run, nil
}

func deploymentTargetArchitecture(ctx context.Context, database *gorm.DB, hostID string) (model.HostArchitecture, error) {
	if database == nil || strings.TrimSpace(hostID) == "" {
		return "", errors.New("部署目标未关联主机")
	}
	var host model.Host
	if err := database.WithContext(ctx).Select("uuid", "architecture", "is_active").
		First(&host, "uuid = ? AND is_active = ?", strings.TrimSpace(hostID), true).Error; err != nil {
		return "", fmt.Errorf("读取部署目标主机失败: %w", err)
	}
	architecture, valid := model.NormalizeHostArchitecture(string(host.Architecture))
	if !valid {
		return "", errors.New("部署目标主机尚未检测架构")
	}
	return architecture, nil
}

func workflowSelectedBuildPlatform(config model.WorkflowNodeConfig, plan model.BuildPlan) (string, error) {
	if config.BuildPlatform != "" {
		return normalizeSelectedBuildPlatform(config.BuildPlatform)
	}
	return normalizeSelectedBuildPlatform(plan.Platform)
}

func workflowBuildTarget(config model.WorkflowNodeConfig, plan model.BuildPlan) string {
	if config.TargetStage != nil {
		return strings.TrimSpace(*config.TargetStage)
	}
	return strings.TrimSpace(plan.TargetStage)
}

func buildPlanSnapshot(plan model.BuildPlan) workflowBuildPlanSnapshot {
	snapshot := workflowBuildPlanSnapshot{
		ID: plan.ID, Kind: plan.Kind, ConfigVersion: plan.ConfigVersion,
		Script: plan.Script, DockerfilePath: plan.DockerfilePath, ContextPath: plan.ContextPath,
		WorkingDirectory: plan.WorkingDirectory, ArtifactPath: plan.ArtifactPath, RuntimeImage: plan.RuntimeImage,
		ImageRegistryID: plan.ImageRegistryID, TargetStage: strings.TrimSpace(plan.TargetStage),
		Platform: plan.Platform,
		Pull:     plan.Pull, CacheEnabled: plan.CacheEnabled, BuildArgs: plan.BuildArgs,
		EnvironmentVariables: plan.EnvironmentVariables, TimeoutSeconds: plan.TimeoutSeconds,
	}
	if plan.Kind == model.BuildPlanScript {
		snapshot.Platform = ""
		snapshot.TargetStage = ""
		snapshot.Workspace = true
		snapshot.WorkingDirectory = "."
	}
	return snapshot
}

func newWorkflowRun(application *model.Application, workflow *model.ReleaseWorkflow, node model.WorkflowNode, trigger, ref, commitSHA, actorID, message string, now time.Time) (*model.PipelineRun, error) {
	approvalRequired := workflowHasApprovalNode(workflow.Stages)
	snapshot, err := workflowSnapshotJSON(workflow)
	if err != nil {
		return nil, err
	}
	return &model.PipelineRun{
		ID: uuid.NewString(), ProjectID: application.ProjectID, DepartmentID: application.DepartmentID,
		StatusWriteback: workflow.Source.Config.StatusWriteback,
		ApplicationID:   application.ID, Trigger: trigger,
		Ref: ref, CommitSHA: commitSHA, Status: model.PipelineRunDetected,
		Stage: string(node.Type), Environment: "",
		WorkflowID: workflow.ID, WorkflowRevision: workflow.Revision,
		CurrentNodeID: node.ID, WorkflowSnapshot: snapshot,
		ApprovalRequired: approvalRequired,
		Message:          message, CreatedBy: actorID, CreatedAt: now, UpdatedAt: now,
	}, nil
}

type workflowSourceBinding struct {
	Workflow *model.ReleaseWorkflow
	Source   model.WorkflowNode
}

func applicationPollSources(application *model.Application) []workflowSourceBinding {
	result := make([]workflowSourceBinding, 0, len(application.Workflows))
	for i := range application.Workflows {
		workflow := &application.Workflows[i]
		if !workflow.IsActive {
			continue
		}
		node := workflow.Source
		// Push、PR 和 Tag 均由远端状态发现。
		if node.Type == model.WorkflowNodeTrigger &&
			(containsEvent(node.Config.Events, "push") || containsEvent(node.Config.Events, "pr") || containsEvent(node.Config.Events, "tag")) {
			result = append(result, workflowSourceBinding{Workflow: workflow, Source: node})
		}
	}
	return result
}

func matchWorkflowPattern(pattern, value string) bool {
	// Git 分支和 Tag 名中的斜杠是名称的一部分。将它替换为普通字符后再匹配，
	// 让用户填写的 `*` 可以直观地匹配 `feature/payment` 等完整引用名。
	const slashPlaceholder = "\x00"
	pattern = strings.ReplaceAll(strings.TrimSpace(pattern), "/", slashPlaceholder)
	value = strings.ReplaceAll(strings.TrimSpace(value), "/", slashPlaceholder)
	matched, err := path.Match(pattern, value)
	return err == nil && matched
}

func normalizePullRequestAction(action string) string {
	switch strings.ToLower(strings.TrimSpace(action)) {
	case "open", "opened", "reopen", "reopened":
		return "opened"
	case "update", "updated", "synchronize", "synchronized":
		return "updated"
	case "merge", "merged":
		return "merged"
	default:
		return ""
	}
}

type workflowPollCandidate struct {
	Event        string
	Ref          string
	Commit       string
	SourceBranch string
	TargetBranch string
	Action       string
	RawTagOID    string
}

func workflowPollCandidates(source model.WorkflowNode, refs repository.RefResult) []workflowPollCandidate {
	result := make([]workflowPollCandidate, 0)
	if containsEvent(source.Config.Events, "push") {
		for i := range refs.Branches {
			if matchWorkflowPattern(source.Config.Branch, refs.Branches[i].Name) {
				result = append(result, workflowPollCandidate{
					Event: "push", Ref: "refs/heads/" + refs.Branches[i].Name, Commit: refs.Branches[i].SHA,
				})
			}
		}
	}
	if containsEvent(source.Config.Events, "pr") {
		for i := range refs.PullRequests {
			pullRequest := refs.PullRequests[i]
			sourceBranch := strings.TrimSpace(pullRequest.SourceBranch)
			targetBranch := strings.TrimSpace(pullRequest.TargetBranch)
			if sourceBranch == "" || targetBranch == "" {
				continue
			}
			if matchWorkflowPattern(source.Config.PRTargetPattern, targetBranch) &&
				matchWorkflowPattern(source.Config.PRSourcePattern, sourceBranch) {
				result = append(result, workflowPollCandidate{
					Event: "pr", Ref: pullRequest.Ref, Commit: pullRequest.SHA,
					SourceBranch: sourceBranch, TargetBranch: targetBranch, Action: pullRequest.Action,
				})
			}
		}
	}
	if containsEvent(source.Config.Events, "tag") {
		for i := range refs.Tags {
			if matchTag(source.Config.TagPattern, refs.Tags[i].Name) {
				result = append(result, workflowPollCandidate{
					Event: "tag", Ref: "refs/tags/" + refs.Tags[i].Name, Commit: refs.Tags[i].SHA, RawTagOID: refs.Tags[i].RawTagOID,
				})
			}
		}
	}
	return result
}

func polledRunTrigger(event string) string {
	return map[string]string{"push": "poll_push", "pr": "poll_pr", "tag": "poll_tag"}[event]
}

func (s *Service) runFromSource(ctx context.Context, application *model.Application, workflow *model.ReleaseWorkflow, source model.WorkflowNode, trigger, ref, commitSHA, actorID, message string, now time.Time) (*model.PipelineRun, error) {
	if workflow == nil || !workflow.IsActive {
		return nil, ErrWorkflowNotActive
	}
	return s.newResolvedWorkflowRun(ctx, application, workflow, source, trigger, ref, commitSHA, actorID, message, now)
}

func (s *Service) runFromSourceWithDatabase(ctx context.Context, database *gorm.DB, application *model.Application, workflow *model.ReleaseWorkflow, source model.WorkflowNode, trigger, ref, commitSHA, actorID, message string, now time.Time) (*model.PipelineRun, error) {
	if workflow == nil || !workflow.IsActive {
		return nil, ErrWorkflowNotActive
	}
	return s.newStageResolvedWorkflowRunWithDatabase(ctx, database, application, workflow, source, trigger, ref, commitSHA, actorID, message, now, false)
}

func parseWorkflowSnapshot(run *model.PipelineRun) (*workflowSnapshot, error) {
	var snapshot workflowSnapshot
	if run.WorkflowSnapshot == "" || json.Unmarshal([]byte(run.WorkflowSnapshot), &snapshot) != nil ||
		snapshot.SchemaVersion != model.WorkflowSchemaVersion || snapshot.Source.Type != model.WorkflowNodeTrigger ||
		snapshot.Source.ID == "" || len(workflowTasks(snapshot.Stages)) == 0 {
		return nil, ErrInvalidWorkflowTransition
	}
	snapshot.ApprovalEnabled = workflowHasApprovalNode(snapshot.Stages)
	return &snapshot, nil
}

type RetryRunOptions struct {
	Ref           string               `json:"ref"`
	CommitSHA     string               `json:"commit_sha"`
	CommitMessage string               `json:"commit_message,omitempty"`
	BuildNodes    []RetryArtifactGroup `json:"build_nodes"`
}

// RetryArtifactGroup 是一个构建节点上可沿用的历史制品，最新在前。
type RetryArtifactGroup struct {
	NodeID    string              `json:"node_id"`
	NodeName  string              `json:"node_name"`
	Artifacts []ManualRunArtifact `json:"artifacts"`
}

// ListRetryRunOptions 只返回原运行已经固定的代码版本，以及该次运行实际构建成功的可用制品。
func (s *Service) ListRetryRunOptions(ctx context.Context, runID string) (RetryRunOptions, error) {
	var failed model.PipelineRun
	if err := s.db.WithContext(ctx).First(&failed, "uuid = ?", strings.TrimSpace(runID)).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return RetryRunOptions{}, ErrPipelineRunNotFound
		}
		if s.logger != nil {
			s.logger.Error("读取流水线重试选项失败", "operation", "pipeline_retry_options_run", "pipeline_run_id", runID, "err", err)
		}
		return RetryRunOptions{}, err
	}
	if failed.Status != model.PipelineRunFailed && failed.Status != model.PipelineRunSucceeded {
		return RetryRunOptions{}, ErrPipelineRunNotRetryable
	}
	if failed.Ref == "" || failed.CommitSHA == "" {
		return RetryRunOptions{}, ErrManualCommitRequired
	}
	application, err := s.FindApplication(ctx, failed.ApplicationID)
	if err != nil {
		return RetryRunOptions{}, err
	}
	workflow, err := s.FindApplicationWorkflow(ctx, application.ID, failed.WorkflowID)
	if err != nil {
		return RetryRunOptions{}, err
	}
	if !pipelineRunRetryAllowed(&failed, workflow) {
		s.logger.Warn("流水线未开启成功后手动重新执行", "operation", "pipeline_retry_options", "pipeline_run_id", failed.ID, "workflow_id", workflow.ID, "status", failed.Status, "err", ErrPipelineRunNotRetryable)
		return RetryRunOptions{}, ErrPipelineRunNotRetryable
	}
	groups, err := s.listRunReusableArtifactGroups(ctx, application, workflow, &failed)
	if err != nil {
		return RetryRunOptions{}, err
	}
	options := make([]RetryArtifactGroup, 0, len(groups))
	for i := range groups {
		if len(runReuseSkipNodes(workflow, []runReusableBuildArtifact{groups[i].options[0]})) == 0 {
			// 该构建节点之后没有可以继续的部署，沿用没有意义。
			continue
		}
		artifacts := make([]ManualRunArtifact, 0, len(groups[i].options))
		for j := range groups[i].options {
			artifacts = append(artifacts, manualRunArtifactSummary(groups[i].options[j].artifact, groups[i].options[j].build))
		}
		options = append(options, RetryArtifactGroup{
			NodeID: groups[i].node.ID, NodeName: groups[i].node.Name, Artifacts: artifacts,
		})
	}
	return RetryRunOptions{
		Ref: failed.Ref, CommitSHA: failed.CommitSHA, CommitMessage: failed.CommitMessage, BuildNodes: options,
	}, nil
}

// RetryRun 保留原记录，并使用相同代码版本和应用当前有效配置重新构建一条新的可审计运行。
func (s *Service) RetryRun(ctx context.Context, runID, actorID string) (*model.PipelineRun, error) {
	return s.retryRun(ctx, runID, actorID, nil, false, "", false)
}

// RetryRunWithArtifacts 不接受新的分支或 Commit，只沿用该固定版本上已经构建的可用制品并跳过
// 对应构建。artifactIDs 为空时每个构建节点取最新一份；指定时只接受该版本上的可用制品。
func (s *Service) RetryRunWithArtifacts(ctx context.Context, runID, actorID string, artifactIDs []string) (*model.PipelineRun, error) {
	return s.retryRun(ctx, runID, actorID, artifactIDs, true, "", false)
}

// PreviewRetryRun 只解析重试配置，不创建运行或投递任务。
func (s *Service) PreviewRetryRun(ctx context.Context, runID, actorID string, reuseArtifacts bool) (string, error) {
	run, err := s.retryRun(ctx, runID, actorID, nil, reuseArtifacts, "", true)
	if err != nil {
		return "", err
	}
	return retryRunFingerprint(run)
}

// RetryRunExpected 只执行与已确认指纹一致的解析结果，不再二次读取方案。
func (s *Service) RetryRunExpected(ctx context.Context, runID, actorID string, reuseArtifacts bool, expectedFingerprint string) (*model.PipelineRun, error) {
	if expectedFingerprint == "" {
		if s.logger != nil {
			s.logger.Warn("流水线重试缺少确认指纹", "operation", "pipeline_retry_expected", "pipeline_run_id", runID, "err", ErrRetrySnapshotChanged)
		}
		return nil, ErrRetrySnapshotChanged
	}
	return s.retryRun(ctx, runID, actorID, nil, reuseArtifacts, expectedFingerprint, false)
}

func retryRunFingerprint(run *model.PipelineRun) (string, error) {
	stable := *run
	stable.ID, stable.Message = "", ""
	stable.CreatedAt, stable.UpdatedAt = time.Time{}, time.Time{}
	stable.Repositories = append([]model.PipelineRunRepository(nil), run.Repositories...)
	for i := range stable.Repositories {
		item := &stable.Repositories[i]
		item.ID, item.PipelineRunID = "", ""
		item.CreatedAt, item.UpdatedAt = time.Time{}, time.Time{}
	}
	data, err := json.Marshal(struct {
		Run             model.PipelineRun `json:"run"`
		Snapshot        string            `json:"snapshot"`
		AccessProjectID string            `json:"access_project_id,omitempty"`
		AssignmentID    string            `json:"application_project_assignment_id,omitempty"`
	}{Run: stable, Snapshot: stable.WorkflowSnapshot, AccessProjectID: stable.AccessProjectID, AssignmentID: stable.ApplicationProjectAssignmentID})
	if err != nil {
		return "", fmt.Errorf("生成流水线重试指纹失败: %w", err)
	}
	digest := sha256.Sum256(data)
	return hex.EncodeToString(digest[:]), nil
}

func (s *Service) retryRun(ctx context.Context, runID, actorID string, artifactIDs []string, reuseArtifacts bool, expectedFingerprint string, preview bool) (*model.PipelineRun, error) {
	var failed model.PipelineRun
	if err := s.db.WithContext(ctx).First(&failed, "uuid = ?", runID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrPipelineRunNotFound
		}
		return nil, fmt.Errorf("读取待重新执行的流水线运行失败: %w", err)
	}
	if err := s.checkRunApplicationRequest(ctx, s.db, failed, actorID, "pipeline_run.execute"); err != nil {
		return nil, err
	}
	if failed.Status != model.PipelineRunFailed && failed.Status != model.PipelineRunSucceeded {
		return nil, ErrPipelineRunNotRetryable
	}
	if failed.Ref == "" || failed.CommitSHA == "" {
		return nil, ErrManualCommitRequired
	}
	application, err := s.FindApplication(ctx, failed.ApplicationID)
	if err != nil {
		return nil, err
	}
	if failed.WorkflowID == "" {
		return nil, ErrWorkflowNotFound
	}
	workflow, err := s.FindApplicationWorkflow(ctx, application.ID, failed.WorkflowID)
	if err != nil {
		return nil, err
	}
	if !pipelineRunRetryAllowed(&failed, workflow) {
		s.logger.Warn("流水线未开启成功后手动重新执行", "operation", "pipeline_retry", "pipeline_run_id", failed.ID, "workflow_id", workflow.ID, "status", failed.Status, "err", ErrPipelineRunNotRetryable)
		return nil, ErrPipelineRunNotRetryable
	}
	if !application.IsActive || !pipelineExecutionConfiguredForWorkflow(application, workflow) {
		return nil, fmt.Errorf("%w：%s", ErrPipelineIncomplete, pipelineExecutionIncompleteMessageForWorkflow(application, workflow))
	}
	if !workflow.IsActive {
		return nil, ErrWorkflowNotActive
	}
	source := retryWorkflowSource(workflow, &failed)
	if source == nil {
		return nil, ErrInvalidWorkflow
	}
	var skipped []runReuseSkipNode
	if reuseArtifacts || len(artifactIDs) > 0 {
		groups, groupErr := s.listRunReusableArtifactGroups(ctx, application, workflow, &failed)
		if groupErr != nil {
			return nil, groupErr
		}
		reused, selectErr := selectRunReusableArtifacts(groups, artifactIDs)
		if selectErr != nil {
			if s.logger != nil {
				s.logger.Warn("流水线重新执行沿用制品无效", "operation", "pipeline_retry_artifacts",
					"pipeline_run_id", failed.ID, "artifact_count", len(artifactIDs), "err", selectErr)
			}
			return nil, selectErr
		}
		skipped = runReuseSkipNodes(workflow, reused)
		if len(skipped) == 0 {
			if s.logger != nil {
				s.logger.Warn("流水线重新执行没有可沿用的制品", "operation", "pipeline_retry_artifacts",
					"pipeline_run_id", failed.ID, "artifact_count", len(reused))
			}
			return nil, ErrRetryArtifactsUnavailable
		}
	}
	now := time.Now().UTC()
	run, err := s.newResolvedWorkflowRun(
		ctx,
		application, workflow, *source, "retry", failed.Ref, failed.CommitSHA,
		actorID, "重新执行流水线运行 "+failed.ID, now,
	)
	if err != nil {
		return nil, err
	}
	run.RetryOfID = failed.ID
	run.CommitMessage = failed.CommitMessage
	run.TriggerAction = failed.TriggerAction
	run.SourceBranch = failed.SourceBranch
	run.TargetBranch = failed.TargetBranch
	if len(skipped) > 0 {
		pinned, imageRef := 0, ""
		for _, item := range skipped {
			if item.artifactID == "" {
				continue
			}
			pinned++
			run.ArtifactID = item.artifactID
			if item.imageRef != "" {
				imageRef = item.imageRef
			}
		}
		run.CurrentNodeID = skipped[len(skipped)-1].node.ID
		run.Status = model.PipelineRunReady
		run.Stage = "task_succeeded"
		run.Image = imageRef
		run.Message = fmt.Sprintf("重试沿用原运行固定版本已构建的 %d 个可用制品，跳过构建和构建后的脚本检查", pinned)
	}
	components, err := pipelineRunRepositories(application, run.ID, run.Ref, run.CommitSHA, now)
	if err != nil {
		return nil, err
	}
	run.Repositories = components
	if preview {
		return run, nil
	}
	if expectedFingerprint != "" {
		fingerprint, err := retryRunFingerprint(run)
		if err != nil {
			return nil, err
		}
		if fingerprint != expectedFingerprint {
			if s.logger != nil {
				s.logger.Warn("流水线重试配置与确认内容不一致", "operation", "pipeline_retry_expected", "pipeline_run_id", runID, "err", ErrRetrySnapshotChanged)
			}
			return nil, ErrRetrySnapshotChanged
		}
	}
	// 关联记录显式写入，避免 GORM 自动保存已解析对象时重复创建仓库条目。
	run.Repositories = nil
	skipRecords := make([]model.PipelineNodeRun, 0, len(skipped))
	if len(skipped) > 0 {
		snapshot, snapshotErr := parseWorkflowSnapshot(run)
		if snapshotErr != nil {
			return nil, snapshotErr
		}
		recordedAt := time.Now().UTC()
		for _, item := range skipped {
			record := newNodeRecord(*run, item.node, snapshot, recordedAt)
			record.Status = model.PipelineRunSkipped
			record.Stage = "skipped"
			record.FinishedAt = &recordedAt
			record.Message = "本次沿用原运行已构建的制品，跳过重新构建"
			record.ArtifactID = item.artifactID
			skipRecords = append(skipRecords, record)
		}
	}
	if err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := lockWorkflowApplication(tx, run.ApplicationID); err != nil {
			return err
		}
		if err := s.bindApplicationExecutionGrant(ctx, tx, run, actorID); err != nil {
			return err
		}
		if err := tx.Create(run).Error; err != nil {
			return err
		}
		if err := createPipelineRunRepositories(tx, application, components); err != nil {
			return err
		}
		if len(skipRecords) == 0 {
			return nil
		}
		return tx.Create(&skipRecords).Error
	}); err != nil {
		return nil, fmt.Errorf("创建重新执行的流水线运行失败: %w", err)
	}
	run.Repositories = components
	for _, item := range skipped {
		if item.artifactID == "" {
			continue
		}
		s.appendRunLog(ctx, run.ID, "configured", "info", "重试已沿用原运行已构建的制品 "+item.name+"（"+item.artifactID+"）")
	}
	advanced, err := s.AdvanceRun(ctx, run.ID, actorID, "")
	if err != nil {
		return nil, err
	}
	return s.FindRun(ctx, advanced.ID)
}

func (s *Service) AdvanceRun(ctx context.Context, runID, actorID, targetNodeID string) (*model.PipelineRun, error) {
	s.pipelineAdvanceMu.Lock()
	defer s.pipelineAdvanceMu.Unlock()
	var run model.PipelineRun
	if err := s.db.WithContext(ctx).First(&run, "uuid = ?", runID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrInvalidWorkflowTransition
		}
		return nil, err
	}
	if err := s.checkRunApplicationContinuation(ctx, s.db, run, actorID); err != nil {
		return nil, err
	}
	if err := s.ensureReleasePlanRunAdvanceAllowed(ctx, &run); err != nil {
		return nil, err
	}
	return s.advanceLoadedRun(ctx, &run, actorID, targetNodeID)
}

// advanceRunIfCurrent 只在运行仍处于调用方观察到的节点和状态时推进。
// 调和器借此避免在用户已经进入人工放行节点后，再依据过期状态多推进一步。
func (s *Service) advanceRunIfCurrent(
	ctx context.Context,
	expected model.PipelineRun,
	actorID, targetNodeID string,
) (*model.PipelineRun, bool, error) {
	s.pipelineAdvanceMu.Lock()
	defer s.pipelineAdvanceMu.Unlock()
	var run model.PipelineRun
	if err := s.db.WithContext(ctx).First(&run, "uuid = ?", expected.ID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, false, ErrInvalidWorkflowTransition
		}
		return nil, false, err
	}
	if run.Status != expected.Status || run.Stage != expected.Stage || run.CurrentNodeID != expected.CurrentNodeID ||
		!run.UpdatedAt.Equal(expected.UpdatedAt) {
		return &run, false, nil
	}
	if run.Stage == workflowWaiting {
		if err := s.checkRunApplicationContinuation(ctx, s.db, run, actorID); err != nil {
			return nil, false, err
		}
	}
	if err := s.ensureReleasePlanRunAdvanceAllowed(ctx, &run); err != nil {
		return nil, false, err
	}
	advanced, err := s.advanceLoadedRun(ctx, &run, actorID, targetNodeID)
	return advanced, true, err
}

func (s *Service) ensureReleasePlanRunAdvanceAllowed(ctx context.Context, run *model.PipelineRun) error {
	if run.ReleasePlanExecutionID == "" && run.ReleasePlanExecutionItemID == "" {
		return nil
	}
	if run.ReleasePlanExecutionID == "" || run.ReleasePlanExecutionItemID == "" {
		return ErrPipelineRunAwaitingReleasePlan
	}
	var count int64
	if err := s.db.WithContext(ctx).Model(&model.ReleasePlanExecutionItem{}).
		Where(
			"uuid = ? AND release_plan_execution_id = ? AND pipeline_run_id = ? AND status = ?",
			run.ReleasePlanExecutionItemID, run.ReleasePlanExecutionID, run.ID, model.ReleasePlanExecutionItemRunning,
		).Count(&count).Error; err != nil {
		if s.logger != nil {
			s.logger.Error("检查发布计划流水线调度状态失败", "operation", "pipeline_advance_release_plan_guard", "pipeline_run_id", run.ID, "err", err)
		}
		return ErrPipelineRunAwaitingReleasePlan
	}
	if count != 1 {
		return ErrPipelineRunAwaitingReleasePlan
	}
	return nil
}

func (s *Service) advanceLoadedRun(ctx context.Context, run *model.PipelineRun, actorID, targetNodeID string) (*model.PipelineRun, error) {
	defer s.realtime.Changed(ctx, "pipeline_runs", run.ID)
	if run.Stage == stoppingStage || run.Status == model.PipelineRunCanceled || run.Status == model.PipelineRunFailed || run.Status == model.PipelineRunSkipped || run.Status == model.PipelineRunSucceeded {
		return nil, ErrInvalidWorkflowTransition
	}
	snapshot, err := parseWorkflowSnapshot(run)
	if err != nil {
		return nil, err
	}
	if snapshot.ExecutionVersion >= 2 {
		return s.advanceParallelRun(ctx, run, snapshot, actorID, targetNodeID)
	}
	current, ok := workflowFindNode(snapshot.Source, snapshot.Stages, run.CurrentNodeID)
	if !ok {
		return nil, ErrInvalidWorkflowTransition
	}
	if current.Type == model.WorkflowNodeApproval && snapshot.ApprovalEnabled {
		var approvalCount int64
		if err := s.db.WithContext(ctx).Model(&model.PipelineRunApproval{}).
			Where("pipeline_run_id = ? AND node_id = ?", run.ID, current.ID).Count(&approvalCount).Error; err != nil {
			return nil, err
		}
		if approvalCount == 0 {
			return nil, ErrWorkflowApprovalRequired
		}
	}
	if (current.Type == model.WorkflowNodeBuild || current.Type == model.WorkflowNodeShell) && run.Stage != "task_succeeded" {
		if run.Status == model.PipelineRunRunning && run.ExecutionJobID != "" {
			return nil, ErrPipelineExecutionRunning
		}
		return s.enqueueBuildExecution(ctx, run, current)
	}
	if current.Type == model.WorkflowNodeDeploy && run.Stage != "deploy_succeeded" {
		if run.Status == model.PipelineRunRunning {
			return nil, ErrPipelineExecutionRunning
		}
		return s.enqueueDeployExecution(ctx, run, current)
	}
	target, hasNext, terminal := workflowNextNode(snapshot.Source, snapshot.Stages, current.ID)
	if !hasNext {
		if !terminal {
			return nil, ErrInvalidWorkflowTransition
		}
		if (current.Type == model.WorkflowNodeBuild || current.Type == model.WorkflowNodeShell) && run.Stage != "task_succeeded" {
			return nil, ErrInvalidWorkflowTransition
		}
		if current.Type == model.WorkflowNodeDeploy && run.Stage != "deploy_succeeded" {
			return nil, ErrInvalidWorkflowTransition
		}
		now := time.Now().UTC()
		message := "当前任务：" + current.Name + "；状态：已完成"
		if err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
			result := tx.Model(run).Where("status = ? AND stage = ? AND current_node_id = ? AND execution_job_id = ?", run.Status, run.Stage, run.CurrentNodeID, run.ExecutionJobID).Updates(map[string]any{
				"status": model.PipelineRunSucceeded, "stage": "completed",
				"message": message, "updated_at": now,
			})
			if result.Error != nil {
				return result.Error
			}
			if result.RowsAffected != 1 {
				return ErrInvalidWorkflowTransition
			}
			return tx.Model(&model.PipelineRunRepository{}).Where("pipeline_run_id = ?", run.ID).
				Updates(map[string]any{"status": model.PipelineRunRepositorySucceeded, "updated_at": now}).Error
		}); err != nil {
			return nil, err
		}
		run.Status, run.Stage, run.Message, run.UpdatedAt = model.PipelineRunSucceeded, "completed", message, now
		s.notifyWorkflowNode(ctx, run, current, workflowNotificationSucceeded, message)
		return run, nil
	}
	if targetNodeID != "" && targetNodeID != target.ID {
		return nil, ErrInvalidWorkflowTransition
	}
	if current.Type != model.WorkflowNodeTrigger && current.Type != model.WorkflowNodeBuild &&
		current.Type != model.WorkflowNodeShell && current.Type != model.WorkflowNodeDeploy {
		s.notifyWorkflowNode(ctx, run, current, workflowNotificationSucceeded, "当前任务："+current.Name+"；状态：已完成")
	}
	status, stage, message := model.PipelineRunRunning, string(target.Type), "已进入“"+target.Name+"”"
	if target.Type == model.WorkflowNodeApproval && snapshot.ApprovalEnabled {
		status, message = model.PipelineRunAwaitingApproval, "等待其他成员审核"
	}
	if target.Type == model.WorkflowNodeDeploy {
		run.CurrentNodeID, run.Environment = target.ID, ""
		return s.enqueueDeployExecution(ctx, run, target)
	}
	if target.Type == model.WorkflowNodeBuild || target.Type == model.WorkflowNodeShell {
		run.CurrentNodeID, run.Environment = target.ID, ""
		return s.enqueueBuildExecution(ctx, run, target)
	}
	now := time.Now().UTC()
	updates := map[string]any{
		"current_node_id": target.ID, "environment": "",
		"status": status, "stage": stage, "message": message, "updated_at": now,
	}
	result := s.db.WithContext(ctx).Model(run).Where("status = ? AND stage = ? AND current_node_id = ? AND execution_job_id = ?", run.Status, run.Stage, run.CurrentNodeID, run.ExecutionJobID).Updates(updates)
	if result.Error != nil {
		return nil, result.Error
	}
	if result.RowsAffected != 1 {
		return nil, ErrInvalidWorkflowTransition
	}
	run.CurrentNodeID, run.Environment, run.Status = target.ID, "", status
	run.Stage, run.Message, run.UpdatedAt = stage, message, now
	_ = actorID
	return run, nil
}

func (s *Service) enqueueBuildExecution(ctx context.Context, run *model.PipelineRun, node model.WorkflowNode) (*model.PipelineRun, error) {
	if node.Type != model.WorkflowNodeBuild && node.Type != model.WorkflowNodeShell {
		return nil, ErrInvalidWorkflowTransition
	}
	// 脚本重复执行可能影响外部服务，因此不自动重试。
	// Dockerfile 构建使用固定 Commit，制品登记会去重，可以重试。
	maxAttempts, idempotent := 1, false
	if node.Type == model.WorkflowNodeBuild {
		snapshot, err := parseWorkflowSnapshot(run)
		if err != nil {
			return nil, err
		}
		plan, ok := snapshot.BuildPlans[node.ID]
		if !ok || plan.ID != node.Config.BuildPlanID {
			return nil, ErrPipelineExecutionConfig
		}
		// Dockerfile 构建最多尝试 4 次，脚本只执行一次。
		if plan.Kind == model.BuildPlanDockerfile {
			maxAttempts, idempotent = 4, true
		}
	}
	now := time.Now().UTC()
	var jobID string
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		job, err := task.NewService(tx, 4).Create(ctx, task.CreateInput{
			ProjectID: run.ProjectID, DepartmentID: run.DepartmentID,
			Kind: "pipeline.build", Subject: "edo.task.pipeline.build",
			Payload:        BuildTaskPayload{PipelineRunID: run.ID, WorkflowNodeID: node.ID},
			IdempotencyKey: "pipeline:" + run.ID + ":task:" + node.ID,
			MaxAttempts:    maxAttempts, Idempotent: idempotent,
		})
		if err != nil {
			return err
		}
		jobID = job.ID
		result := tx.Model(&model.PipelineRun{}).Where("uuid = ? AND status NOT IN ? AND stage <> ?", run.ID, []model.PipelineRunStatus{model.PipelineRunSucceeded, model.PipelineRunFailed, model.PipelineRunSkipped, model.PipelineRunCanceled}, stoppingStage).
			Updates(map[string]any{
				"current_node_id": node.ID, "status": model.PipelineRunRunning, "stage": "queued",
				"execution_job_id": job.ID, "message": "当前任务：" + node.Name + "；状态：等待执行", "updated_at": now,
			})
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected != 1 {
			return ErrInvalidWorkflowTransition
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	run.CurrentNodeID, run.Status, run.Stage = node.ID, model.PipelineRunRunning, "queued"
	run.ExecutionJobID, run.Message, run.UpdatedAt = jobID, "当前任务："+node.Name+"；状态：等待执行", now
	return run, nil
}

func (s *Service) enqueueDeployExecution(ctx context.Context, run *model.PipelineRun, node model.WorkflowNode) (*model.PipelineRun, error) {
	snapshot, snapshotErr := parseWorkflowSnapshot(run)
	hasPlan, hasTarget := false, false
	if snapshotErr == nil {
		_, hasPlan = snapshot.DeploymentPlans[node.ID]
		_, hasTarget = snapshot.DeploymentTargets[node.ID]
	}
	if snapshotErr != nil || node.Config.DeploymentPlanID == "" || !hasPlan || !hasTarget {
		message := "部署任务“" + node.Name + "”的部署方案快照不完整，流水线没有执行"
		if err := s.failCurrentExecution(ctx, run.ID, message, ErrPipelineExecutionConfig); err != nil && !errors.Is(err, ErrPipelineExecutionConfig) {
			return nil, err
		}
		run.Status, run.Stage, run.Message = model.PipelineRunFailed, "failed", message
		run.UpdatedAt = time.Now().UTC()
		return run, nil
	}
	now := time.Now().UTC()
	var jobID string
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		job, err := task.NewService(tx, 1).Create(ctx, task.CreateInput{
			ProjectID: run.ProjectID, DepartmentID: run.DepartmentID,
			Kind: "pipeline.deploy", Subject: "edo.task.pipeline.deploy",
			Payload:        DeployTaskPayload{PipelineRunID: run.ID, WorkflowNodeID: node.ID},
			IdempotencyKey: "pipeline:" + run.ID + ":deploy:" + node.ID,
			MaxAttempts:    1, Idempotent: false,
		})
		if err != nil {
			return err
		}
		jobID = job.ID
		result := tx.Model(&model.PipelineRun{}).Where("uuid = ? AND status NOT IN ? AND stage <> ?", run.ID, []model.PipelineRunStatus{model.PipelineRunSucceeded, model.PipelineRunFailed, model.PipelineRunSkipped, model.PipelineRunCanceled}, stoppingStage).
			Updates(map[string]any{
				"current_node_id": node.ID, "environment": "",
				"status": model.PipelineRunRunning, "stage": "queued",
				"execution_job_id": job.ID, "deployment_id": "", "image": "",
				"message": "当前任务：" + node.Name + "；状态：等待执行", "updated_at": now,
			})
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected != 1 {
			return ErrInvalidWorkflowTransition
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	run.CurrentNodeID, run.Environment = node.ID, ""
	run.Status, run.Stage = model.PipelineRunRunning, "queued"
	run.ExecutionJobID, run.DeploymentID, run.Image = jobID, "", ""
	run.Message, run.UpdatedAt = "当前任务："+node.Name+"；状态：等待执行", now
	return run, nil
}

func (s *Service) ApproveRun(ctx context.Context, runID, actorID string) (*model.PipelineRun, error) {
	return s.ApproveRunAtNode(ctx, runID, actorID, "")
}

func (s *Service) ApproveRunAtNode(ctx context.Context, runID, actorID, expectedNodeID string) (*model.PipelineRun, error) {
	run, err := s.recordRunReview(ctx, runID, actorID, expectedNodeID, false)
	if err != nil {
		return nil, err
	}
	if run.Status == model.PipelineRunAwaitingApproval {
		s.realtime.Changed(ctx, "pipeline_runs", run.ID)
		return s.FindRun(ctx, run.ID)
	}
	advanceContext, cancel := context.WithTimeout(context.WithoutCancel(access.WithApplicationExecutionAccess(ctx, access.ApplicationExecutionAccess{})), 10*time.Second)
	defer cancel()
	advanced, err := s.AdvanceRun(advanceContext, run.ID, actorID, "")
	if err == nil {
		return advanced, nil
	}
	cause := fmt.Errorf("审核任务 %s 通过后自动推进失败: %w", run.CurrentNodeID, err)
	return nil, s.failExecution(advanceContext, failureStateForRun(*run), "审核通过后未能进入下一任务", cause)
}

const rejectedRunStage = "rejected"
const rejectedRunMessage = "审批已驳回"

func (s *Service) RejectRun(ctx context.Context, runID, actorID, expectedNodeID string) (*model.PipelineRun, error) {
	run, err := s.recordRunReview(ctx, runID, actorID, expectedNodeID, true)
	if err != nil {
		return nil, err
	}
	s.realtime.Changed(ctx, "pipeline_runs", run.ID)
	s.realtime.LogsChanged(ctx, run.ID)
	return s.FindRun(ctx, run.ID)
}

// 审核、驳回和停止共用调度锁，数据库行锁保证多实例下按同一节点串行计票。
func (s *Service) recordRunReview(ctx context.Context, runID, actorID, expectedNodeID string, reject bool) (*model.PipelineRun, error) {
	s.pipelineAdvanceMu.Lock()
	defer s.pipelineAdvanceMu.Unlock()
	var run model.PipelineRun
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&run, "uuid = ?", runID).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrInvalidWorkflowTransition
			}
			return err
		}
		if err := s.checkRunApplicationRequest(ctx, tx, run, actorID, access.PermissionDeploymentReview); err != nil {
			return err
		}
		if err := s.checkFrozenApplicationExecutionGrant(ctx, tx, run); err != nil {
			return err
		}
		snapshot, err := parseWorkflowSnapshot(&run)
		if err != nil {
			return err
		}
		current, found := workflowFindNode(snapshot.Source, snapshot.Stages, run.CurrentNodeID)
		if !found || current.Type != model.WorkflowNodeApproval || !snapshot.ApprovalEnabled || run.Status != model.PipelineRunAwaitingApproval ||
			actorID == "" || expectedNodeID != "" && current.ID != expectedNodeID {
			return ErrInvalidWorkflowTransition
		}
		if (run.CreatedBy != "" && run.CreatedBy == actorID) || (snapshot.AuthorityID != "" && snapshot.AuthorityID == actorID) {
			return ErrWorkflowSelfApproval
		}
		policy, protected := snapshot.ReleasePolicies[current.ID]
		if protected && !cicd.PolicyReviewer(policy, actorID) {
			return cicd.ErrReleaseProtected
		}
		now := time.Now().UTC()
		if reject {
			return s.rejectApprovalNode(ctx, tx, &run, current, actorID, snapshot.ExecutionVersion >= 2, now)
		}
		approval := model.PipelineRunApproval{
			ID: uuid.NewString(), PipelineRunID: run.ID, NodeID: current.ID,
			RequestedBy: run.CreatedBy, ApprovedBy: actorID, ApprovedAt: now,
		}
		if err := tx.Create(&approval).Error; err != nil {
			if errors.Is(err, gorm.ErrDuplicatedKey) {
				return ErrInvalidWorkflowTransition
			}
			return err
		}
		if protected && policy.MinimumApprovals > 1 {
			var approvals int64
			if err := tx.Model(&model.PipelineRunApproval{}).Where("pipeline_run_id = ? AND node_id = ?", run.ID, current.ID).Count(&approvals).Error; err != nil {
				return err
			}
			if approvals < int64(policy.MinimumApprovals) {
				return nil
			}
		}
		result := tx.Model(&model.PipelineRun{}).
			Where("uuid = ? AND status = ? AND current_node_id = ?", run.ID, model.PipelineRunAwaitingApproval, current.ID).
			Updates(map[string]any{
				"status": model.PipelineRunRunning, "approved_by": actorID, "approved_at": now,
				"message": "审核通过", "updated_at": now,
			})
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected != 1 {
			return ErrInvalidWorkflowTransition
		}
		run.Status, run.ApprovedBy, run.ApprovedAt = model.PipelineRunRunning, &actorID, &now
		run.Message, run.UpdatedAt = "审核通过", now
		return nil
	})
	if err != nil {
		s.logger.WarnContext(ctx, "处理流水线审核失败", "operation", "workflow_run_review", "pipeline_run_id", runID, "actor_id", actorID, "node_id", run.CurrentNodeID, "reject", reject, "err", err)
		return nil, err
	}
	return &run, nil
}

// 驳回与通过票分开记录。运行、当前节点和日志同一事务结束，后续调度无法再次通过该关。
func (s *Service) rejectApprovalNode(ctx context.Context, tx *gorm.DB, run *model.PipelineRun, node model.WorkflowNode, actorID string, hasNodeRuns bool, now time.Time) error {
	var voted int64
	if err := tx.Model(&model.PipelineRunApproval{}).
		Where("pipeline_run_id = ? AND node_id = ? AND approved_by = ?", run.ID, node.ID, actorID).
		Count(&voted).Error; err != nil {
		return err
	}
	if voted != 0 {
		return ErrInvalidWorkflowTransition
	}
	result := tx.Model(run).
		Where("status = ? AND current_node_id = ?", model.PipelineRunAwaitingApproval, node.ID).
		Updates(map[string]any{
			"status": model.PipelineRunFailed, "stage": rejectedRunStage, "message": rejectedRunMessage,
			"approved_by": nil, "approved_at": nil, "updated_at": now,
		})
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected != 1 {
		return ErrInvalidWorkflowTransition
	}
	if hasNodeRuns {
		result = tx.Model(&model.PipelineNodeRun{}).
			Where("pipeline_run_id = ? AND node_id = ? AND status = ?", run.ID, node.ID, model.PipelineRunAwaitingApproval).
			Updates(map[string]any{
				"status": model.PipelineRunFailed, "stage": rejectedRunStage, "message": rejectedRunMessage,
				"updated_at": now, "finished_at": now,
			})
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected != 1 {
			return ErrInvalidWorkflowTransition
		}
	}
	logCtx := withPipelineNodeLog(ctx, node.ID, node.Name)
	return s.appendRunLogInTransaction(logCtx, tx, run.ID, rejectedRunStage, "warning", rejectedRunMessage)
}
