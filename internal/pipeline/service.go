package pipeline

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"path"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	distributionreference "github.com/distribution/reference"
	"github.com/google/uuid"
	"github.com/regclient/regclient"
	registryconfig "github.com/regclient/regclient/config"
	"github.com/regclient/regclient/scheme/reg"
	registryerrors "github.com/regclient/regclient/types/errs"
	registryreference "github.com/regclient/regclient/types/ref"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"edo/internal/access"
	"edo/internal/applifetime"
	"edo/internal/artifact"
	"edo/internal/buildagent"
	"edo/internal/credential"
	"edo/internal/database"
	"edo/internal/deployment"
	"edo/internal/dockerengine"
	"edo/internal/model"
	"edo/internal/notification"
	"edo/internal/realtime"
	"edo/internal/repository"
	"edo/internal/secret"
	"edo/internal/variablecatalog"
)

var (
	ErrInvalidApplication             = errors.New("应用配置无效")
	ErrInvalidApplicationName         = errors.New("应用名必须以小写英文字母开头，只能使用小写英文字母和单个下划线")
	ErrApplicationExists              = errors.New("应用名称已存在")
	ErrApplicationNotFound            = errors.New("应用不存在")
	ErrInvalidBuildPlan               = errors.New("构建方案配置无效")
	errBuildRuntimeImage              = errors.New("运行镜像须指定版本标签或摘要，不能使用 latest")
	ErrInvalidBuildTarget             = errors.New("Docker target 只能填写一个阶段名，最多 128 个字符，只能包含字母、数字、下划线、点或连字符")
	ErrInvalidBuildPlatform           = errors.New("构建平台只能选择 linux/amd64 或 linux/arm64")
	ErrBuildPlanExists                = errors.New("构建方案名称已存在")
	ErrBuildPlanNotFound              = errors.New("构建方案不存在")
	ErrBuildPlanInUse                 = errors.New("构建方案仍被流水线或部署方案使用，请先更换相关引用")
	ErrInvalidScriptEnvironment       = errors.New("脚本环境变量无效；CI、HOME、TMPDIR 和 EDO 流水线元数据名称由系统保留")
	ErrInvalidRegistry                = errors.New("镜像仓库配置无效")
	ErrInvalidRegistryName            = errors.New("镜像仓库名称格式无效")
	ErrInvalidRegistryProvider        = errors.New("镜像仓库类型无效")
	ErrInvalidRegistryEndpoint        = errors.New("镜像仓库地址格式无效")
	ErrRegistryProviderEndpoint       = errors.New("Docker Hub 使用系统固定地址，其他仓库请选择 Harbor 或通用 Registry")
	ErrInsecureRegistryEndpoint       = errors.New("HTTP 镜像仓库需要显式允许不安全连接")
	ErrInvalidRegistryNamespace       = errors.New("镜像仓库命名空间格式无效")
	ErrInvalidRegistryUsername        = errors.New("镜像仓库用户名过长")
	ErrInvalidRegistrySecret          = errors.New("镜像仓库密码或 Token 过长")
	ErrRegistryLoginFailed            = errors.New("镜像仓库登录失败，请检查用户名和密码或 Token")
	ErrRegistryConnectionFailed       = errors.New("无法连接镜像仓库，请检查地址和网络")
	ErrRegistryExists                 = errors.New("镜像仓库名称已存在")
	ErrInvalidDeploymentPlan          = errors.New("部署方案配置无效")
	ErrDeploymentPlanExists           = errors.New("部署方案名称已存在")
	ErrDeploymentPlanNotFound         = errors.New("部署方案不存在")
	ErrDeploymentPlanInUse            = errors.New("部署方案仍被流水线使用，请先更换相关部署任务")
	ErrDeploymentPlanTargetMismatch   = errors.New("部署方案的执行方式与所选运行环境不匹配")
	ErrWorkflowTemplateNotFound       = errors.New("流水线方案不存在或未启用")
	ErrPipelineIncomplete             = errors.New("应用尚未绑定完整的构建与发布流程")
	ErrApplicationRepositoryInvariant = errors.New("应用代码仓库关联数据不完整")
	ErrRepositoryTriggerFailed        = errors.New("检测到代码变化，但自动启动流水线失败，将在下次检查时重新核验")
)

var resourceNamePattern = regexp.MustCompile(`^[A-Za-z0-9\p{Han}][A-Za-z0-9\p{Han}_. -]{0,127}$`)
var applicationNamePattern = regexp.MustCompile(`^[a-z]+(?:_[a-z]+)*$`)

// 镜像仓库名称是显示标签，也允许管理员直接使用 host/namespace 形式命名。
var registryNamePattern = regexp.MustCompile(`^[A-Za-z0-9\p{Han}][A-Za-z0-9\p{Han}_. /:-]{0,127}$`)

type ApplicationInput struct {
	Name                string
	Description         string
	RepositoryID        string
	PollIntervalSeconds int
	WorkflowTemplateID  string
	SourceWorkflow      *WorkflowReference
	EmptyWorkflow       bool
}

type BuildPlanInput struct {
	Name                 string
	Kind                 model.BuildPlanKind
	Description          string
	Script               string
	DockerfilePath       string
	ContextPath          string
	WorkingDirectory     string
	ArtifactPath         string
	RuntimeImage         string
	ImageRegistryID      string
	TargetStage          string
	Platform             string
	Pull                 *bool
	CacheEnabled         *bool
	BuildArgs            map[string]string
	EnvironmentVariables map[string]string
	TimeoutSeconds       int
}

type RegistryInput struct {
	Name              string
	Provider          model.RegistryProvider
	Endpoint          string
	Namespace         string
	Username          string
	Credential        *string
	AllowInsecureHTTP bool
}

type DeploymentPlanInput struct {
	ExecutionConfig  *model.DeploymentExecutionConfig
	Reusable         bool
	Name             string
	Kind             model.DeploymentPlanKind
	DeploymentTarget *deployment.TargetInput
	Description      string
	Script           string
	ComposeYAML      string
	ServiceName      string
	DockerConfig     model.DockerContainerConfig
	TimeoutSeconds   int
}

type Service struct {
	domains                domainRegistrar
	deliveryAccess         *access.Service
	deliveryLocks          deliveryLockManager
	deliveryLockPrefix     string
	db                     *gorm.DB
	repositories           *repository.Service
	secrets                *secret.Manager
	docker                 *dockerengine.Service
	agents                 *buildagent.Hub
	scriptRunner           scriptContainerRunner
	artifacts              *artifact.Service
	deployments            *deployment.Service
	notifications          workflowNotificationEnqueuer
	workflowRuntimes       WorkflowRuntimeManager
	logger                 *slog.Logger
	workflowRuntimeMu      sync.Mutex
	workflowRuntimeJobs    map[string]workflowRuntimePreparation
	releasePlanExecutionMu sync.Mutex
	realtime               *realtime.Bus
	pipelineAdvanceMu      sync.Mutex
	runningExecutions      map[string]*runExecutionControl
}

func NewService(db *gorm.DB, repositories *repository.Service, secrets *secret.Manager) *Service {
	return &Service{db: db, repositories: repositories, secrets: secrets, logger: slog.Default()}
}

func (s *Service) ConfigureRealtime(bus *realtime.Bus) { s.realtime = bus }

func (s *Service) ConfigureBuildAgents(hub *buildagent.Hub) { s.agents = hub }

func (s *Service) ConfigureExecution(docker *dockerengine.Service, deployments *deployment.Service, logger *slog.Logger) {
	s.docker, s.scriptRunner, s.workflowRuntimes, s.deployments = docker, docker, docker, deployments
	if logger != nil {
		s.logger = logger
	}
}

func (s *Service) ConfigureArtifacts(artifacts *artifact.Service) {
	s.artifacts = artifacts
}

type workflowNotificationEnqueuer interface {
	Enqueue(context.Context, notification.EnqueueInput) (*model.Notification, error)
}

func (s *Service) ConfigureNotifications(notifications workflowNotificationEnqueuer) {
	s.notifications = notifications
}

func (s *Service) ListApplications(ctx context.Context, ids ...string) ([]model.Application, error) {
	var applications []model.Application
	query := visibleApplicationRows(ctx, s.db.WithContext(ctx), "applications.uuid")
	if len(ids) > 0 {
		query = query.Where("applications.uuid IN ?", ids)
	}
	err := query.
		Preload("Repository").
		Preload("Workflows", func(db *gorm.DB) *gorm.DB { return db.Order("id ASC") }).
		Preload("Workflows.WorkflowTemplate").
		Preload("Repositories").
		Preload("Repositories.Observations").
		Preload("Repositories.Repository").
		Order("name ASC").Find(&applications).Error
	if err != nil {
		return nil, fmt.Errorf("查询应用失败: %w", err)
	}
	for i := range applications {
		setLegacyApplicationWorkflow(&applications[i])
		decorateVisibleApplication(ctx, &applications[i])
	}
	return applications, nil
}

func (s *Service) FindApplication(ctx context.Context, id string) (*model.Application, error) {
	var application model.Application
	err := s.db.WithContext(ctx).
		Preload("Repository").
		Preload("Workflows", func(db *gorm.DB) *gorm.DB { return db.Order("id ASC") }).
		Preload("Workflows.WorkflowTemplate").
		Preload("Repositories").
		Preload("Repositories.Observations").
		Preload("Repositories.Repository").
		First(&application, "uuid = ?", id).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, ErrApplicationNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("查询应用失败: %w", err)
	}
	setLegacyApplicationWorkflow(&application)
	return &application, nil
}

func setLegacyApplicationWorkflow(application *model.Application) {
	application.Workflow = nil
	application.WorkflowTemplateID = ""
	application.WorkflowTemplate = nil
	// 旧的包内单流水线调用只在结果唯一时才允许继续工作；多流水线应用必须
	// 显式携带 workflow_id，绝不能为兼容调用任取第一条流水线。
	if len(application.Workflows) == 1 {
		application.Workflow = &application.Workflows[0]
		application.WorkflowTemplateID = application.Workflow.WorkflowTemplateID
		application.WorkflowTemplate = application.Workflow.WorkflowTemplate
	}
}

func (s *Service) CreateApplication(ctx context.Context, actorID string, input ApplicationInput) (*model.Application, error) {
	if input.SourceWorkflow != nil {
		var created *model.Application
		err := s.withWorkflowDefinition(ctx, actorID, *input.SourceWorkflow, nil, func(service *Service, definition *model.ReleaseWorkflowTemplate) error {
			if input.WorkflowTemplateID != "" || input.EmptyWorkflow || input.SourceWorkflow.ApplicationID == "" {
				return ErrInvalidApplication
			}
			input.SourceWorkflow = nil
			input.WorkflowTemplateID = definition.ID
			var err error
			created, err = service.CreateApplication(ctx, actorID, input)
			return err
		})
		if err != nil {
			return nil, err
		}
		return created, nil
	}
	input, err := s.normalizeApplication(ctx, input, "")
	if err != nil {
		return nil, err
	}
	// 首条流水线在应用入库前校验，部署任务需要使用与入库时一致的项目和部门。
	scope, _ := database.DepartmentScopeFromContext(ctx)
	now := time.Now().UTC()
	application := &model.Application{
		ID: uuid.NewString(), Name: input.Name, Description: input.Description,
		ProjectID: cmp.Or(scope.ProjectID, database.GlobalDefaultProjectID()), DepartmentID: cmp.Or(scope.DepartmentID, database.DefaultDepartmentID),
		RepositoryID: input.RepositoryID, PollIntervalSeconds: input.PollIntervalSeconds,
		SyncStatus: model.ApplicationSyncIdle, IsActive: true,
		CreatedBy: actorID, CreatedAt: now, UpdatedAt: now,
	}
	application.WorkflowTemplateID = input.WorkflowTemplateID
	repositoryLink := buildApplicationRepositoryModel(application.ID, input.RepositoryID, now)
	var workflow *model.ReleaseWorkflow
	if !input.EmptyWorkflow || input.WorkflowTemplateID != "" {
		workflow, err = s.newApplicationWorkflow(ctx, application, actorID, now)
		if err != nil {
			return nil, err
		}
	}
	if err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := lockApplicationRepository(tx.WithContext(database.WithoutProjectResourceVisibility(ctx)), input.RepositoryID, application.ProjectID, application.CreatedBy); err != nil {
			return err
		}
		if err := lockApplicationProjectReferences(ctx, tx); err != nil {
			return err
		}
		validator := &Service{db: tx, logger: s.logger}
		if err := validator.ValidateApplicationProjectResourceInputs(ctx, "", map[string][]string{"repository": {input.RepositoryID}, "workflow_template": {input.WorkflowTemplateID}}); err != nil {
			return err
		}
		if workflow != nil {
			if err := validator.validateWorkflowProjectResourceInputs(ctx, "", workflow.Source, workflow.Stages); err != nil {
				return err
			}
		}
		if err := tx.Create(application).Error; err != nil {
			return err
		}
		if err := tx.Create(&repositoryLink).Error; err != nil {
			return err
		}
		if workflow != nil {
			return tx.Create(workflow).Error
		}
		return nil
	}); err != nil {
		if errors.Is(err, gorm.ErrDuplicatedKey) {
			return nil, ErrApplicationExists
		}
		return nil, fmt.Errorf("创建应用失败: %w", err)
	}
	return s.FindApplication(ctx, application.ID)
}

func (s *Service) UpdateApplication(ctx context.Context, id string, input ApplicationInput) (*model.Application, error) {
	existing, err := s.FindApplication(ctx, id)
	if err != nil {
		return nil, err
	}
	if err := s.ValidateApplicationProjectResourceInputs(ctx, id, map[string][]string{"repository": {strings.TrimSpace(input.RepositoryID)}, "workflow_template": {strings.TrimSpace(input.WorkflowTemplateID)}}); err != nil {
		return nil, err
	}
	input, err = s.normalizeApplication(ctx, input, existing.RepositoryID)
	if err != nil {
		return nil, err
	}
	updates := map[string]any{
		"name": input.Name, "description": input.Description, "repository_id": input.RepositoryID,
		"poll_interval_seconds": input.PollIntervalSeconds,
		"updated_at":            time.Now().UTC(),
	}
	scope, _ := database.DepartmentScopeFromContext(ctx)
	if err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := lockWorkflowApplication(tx, id); err != nil {
			return err
		}
		if err := s.authorizeApplicationMutation(ctx, tx, id, scope.UserID, "application.update"); err != nil {
			return err
		}
		var current model.Application
		if err := tx.Preload("Repositories").First(&current, "uuid = ?", id).Error; err != nil {
			return err
		}
		if current.RepositoryID != input.RepositoryID {
			updates["sync_status"] = model.ApplicationSyncIdle
			updates["sync_message"] = ""
			updates["last_checked_at"] = nil
		}
		creatorID := current.CreatedBy
		repositoryTx := tx
		if current.RepositoryID == input.RepositoryID {
			// 只保留锁后仍一致的原绑定，项目、部门与令牌范围照常核对。
			repositoryTx = tx.WithContext(database.WithoutProjectResourceVisibility(ctx))
		} else if scope.UserID != current.CreatedBy {
			// 代为换仓不能新绑定应用创建人的个人令牌。
			creatorID = ""
		}
		if err := lockApplicationRepository(repositoryTx, input.RepositoryID, current.ProjectID, creatorID); err != nil {
			return err
		}
		if err := lockApplicationProjectReferences(ctx, tx); err != nil {
			return err
		}
		if err := (&Service{db: tx, logger: s.logger}).ValidateApplicationProjectResourceInputs(ctx, id, map[string][]string{"repository": {input.RepositoryID}, "workflow_template": {input.WorkflowTemplateID}}); err != nil {
			return err
		}
		if err := tx.Model(&model.Application{}).Where("uuid = ?", id).Updates(updates).Error; err != nil {
			return err
		}
		return saveApplicationRepository(tx, &current, input.RepositoryID, time.Now().UTC())
	}); err != nil {
		if errors.Is(err, gorm.ErrDuplicatedKey) {
			return nil, ErrApplicationExists
		}
		return nil, fmt.Errorf("更新应用失败: %w", err)
	}
	return s.FindApplication(ctx, id)
}

func (s *Service) SetApplicationActive(ctx context.Context, id string, active bool) error {
	scope, _ := database.DepartmentScopeFromContext(ctx)
	return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := lockWorkflowApplication(tx, id); err != nil {
			return err
		}
		if err := s.authorizeApplicationMutation(ctx, tx, id, scope.UserID, "application.update"); err != nil {
			return err
		}
		if active {
			if err := applifetime.CheckActive(tx, id); err != nil {
				return err
			}
		}
		result := tx.Model(&model.Application{}).Where("uuid = ?", id).
			Updates(map[string]any{"is_active": active, "updated_at": time.Now().UTC()})
		if result.Error != nil {
			return fmt.Errorf("修改应用状态失败: %w", result.Error)
		}
		if result.RowsAffected != 1 {
			return ErrApplicationNotFound
		}
		return nil
	})
}

func lockApplicationRepository(tx *gorm.DB, id, projectID, creatorID string) error {
	repo, err := repository.LockReferenceWithCredentials(tx, id)
	if err == nil && !repo.IsActive {
		err = ErrInvalidApplication
	}
	if err != nil {
		slog.WarnContext(tx.Statement.Context, "应用关联的仓库不可用", "operation", "application_repository_lock", "repository_id", id, "err", err)
		if errors.Is(err, repository.ErrRepositoryNotFound) {
			return ErrInvalidApplication
		}
		return err
	}
	return credential.ValidateApplicationRepository(tx, repo, projectID, creatorID)
}

func (s *Service) normalizeApplication(ctx context.Context, input ApplicationInput, retainedRepositoryID string) (ApplicationInput, error) {
	input.Name = strings.TrimSpace(input.Name)
	input.Description = strings.TrimSpace(input.Description)
	input.RepositoryID = strings.TrimSpace(input.RepositoryID)
	input.WorkflowTemplateID = strings.TrimSpace(input.WorkflowTemplateID)
	if len(input.Name) > 128 || !applicationNamePattern.MatchString(input.Name) {
		return input, ErrInvalidApplicationName
	}
	if input.RepositoryID == "" {
		return input, ErrInvalidApplication
	}
	repositoryCtx := ctx
	if retainedRepositoryID == input.RepositoryID {
		repositoryCtx = database.WithoutProjectResourceVisibility(ctx)
	}
	if err := s.db.WithContext(repositoryCtx).Select("uuid").First(&model.GitRepository{}, "uuid = ? AND is_active = ?", input.RepositoryID, true).Error; err != nil {
		slog.WarnContext(ctx, "应用仓库不可用", "operation", "application_repository_active", "repository_id", input.RepositoryID, "err", err)
		return input, ErrInvalidApplication
	}
	if input.WorkflowTemplateID != "" {
		var template model.ReleaseWorkflowTemplate
		if err := s.db.WithContext(ctx).First(&template, "uuid = ? AND is_active = ?", input.WorkflowTemplateID, true).Error; err != nil {
			return input, ErrWorkflowTemplateNotFound
		}
	}
	if utf8.RuneCountInString(input.Description) > 500 || input.RepositoryID == "" {
		return input, ErrInvalidApplication
	}
	if input.PollIntervalSeconds == 0 {
		input.PollIntervalSeconds = 3
	}
	if !validPollIntervalSeconds(input.PollIntervalSeconds) {
		return input, ErrInvalidApplication
	}
	return input, nil
}

func deploymentPlanSupportsTarget(kind model.DeploymentPlanKind, platform model.DeploymentPlatform) bool {
	switch kind {
	case model.DeploymentPlanScript, model.DeploymentPlanComposeStack:
		return platform == model.DeploymentSSH
	case model.DeploymentPlanKubernetes:
		return platform == model.DeploymentKubernetes
	case model.DeploymentPlanDocker, model.DeploymentPlanCompose:
		return platform == model.DeploymentDocker
	default:
		return false
	}
}

func buildApplicationRepositoryModel(applicationID, repositoryID string, now time.Time) model.ApplicationRepository {
	return model.ApplicationRepository{
		ID: uuid.NewString(), ApplicationID: applicationID, RepositoryID: repositoryID,
		CreatedAt: now, UpdatedAt: now,
	}
}

func saveApplicationRepository(tx *gorm.DB, application *model.Application, repositoryID string, now time.Time) error {
	if len(application.Repositories) > 1 {
		return ErrApplicationRepositoryInvariant
	}
	if len(application.Repositories) == 0 {
		repository := buildApplicationRepositoryModel(application.ID, repositoryID, now)
		return tx.Create(&repository).Error
	}
	link := application.Repositories[0]
	updates := map[string]any{"repository_id": repositoryID, "updated_at": now}
	if link.RepositoryID != repositoryID {
		updates["last_observed_ref"] = ""
		updates["last_observed_commit"] = ""
		updates["last_checked_at"] = nil
		if err := tx.Where("application_repository_id = ?", link.ID).
			Delete(&model.ApplicationRepositoryObservation{}).Error; err != nil {
			return err
		}
	}
	return tx.Model(&model.ApplicationRepository{}).Where("uuid = ?", link.ID).Updates(updates).Error
}

func (s *Service) ListBuildPlans(ctx context.Context) ([]model.BuildPlan, error) {
	var plans []model.BuildPlan
	if err := s.db.WithContext(ctx).Preload("ImageRegistry").Order("name ASC").Find(&plans).Error; err != nil {
		return nil, fmt.Errorf("查询构建方案失败: %w", err)
	}
	return plans, nil
}

func (s *Service) CreateBuildPlan(ctx context.Context, actorID string, input BuildPlanInput) (*model.BuildPlan, error) {
	input, err := normalizeBuildPlanInput(input)
	if err != nil {
		s.logger.WarnContext(ctx, "构建方案参数无效", "operation", "build_plan_create_normalize", "err", err)
		return nil, err
	}
	now := time.Now().UTC()
	plan := &model.BuildPlan{
		ID: uuid.NewString(), Name: input.Name, Kind: input.Kind, ConfigVersion: 1, Description: input.Description,
		Script: input.Script, DockerfilePath: input.DockerfilePath, ContextPath: input.ContextPath,
		WorkingDirectory: input.WorkingDirectory, ArtifactPath: input.ArtifactPath, RuntimeImage: input.RuntimeImage,
		ImageRegistryID: input.ImageRegistryID, TargetStage: input.TargetStage, Platform: input.Platform,
		Pull: *input.Pull, CacheEnabled: *input.CacheEnabled, BuildArgs: input.BuildArgs,
		EnvironmentVariables: input.EnvironmentVariables, TimeoutSeconds: input.TimeoutSeconds,
		IsActive: true, CreatedBy: actorID, CreatedAt: now, UpdatedAt: now,
	}
	if err := s.validateBuildPlanRegistry(ctx, plan.ImageRegistryID); err != nil {
		return nil, err
	}
	if err := s.db.WithContext(ctx).Create(plan).Error; err != nil {
		if errors.Is(err, gorm.ErrDuplicatedKey) {
			return nil, ErrBuildPlanExists
		}
		return nil, fmt.Errorf("创建构建方案失败: %w", err)
	}
	return plan, nil
}

func normalizeBuildPlanInput(input BuildPlanInput) (BuildPlanInput, error) {
	input.Name, input.Description = strings.TrimSpace(input.Name), strings.TrimSpace(input.Description)
	input.DockerfilePath = strings.TrimSpace(input.DockerfilePath)
	input.ContextPath, input.WorkingDirectory = strings.TrimSpace(input.ContextPath), strings.TrimSpace(input.WorkingDirectory)
	input.ArtifactPath, input.RuntimeImage = strings.TrimSpace(input.ArtifactPath), strings.TrimSpace(input.RuntimeImage)
	input.ImageRegistryID = strings.TrimSpace(input.ImageRegistryID)
	input.TargetStage = strings.TrimSpace(input.TargetStage)
	if input.ContextPath == "" {
		input.ContextPath = "."
	}
	if input.WorkingDirectory == "" {
		input.WorkingDirectory = "."
	}
	if input.TimeoutSeconds == 0 {
		input.TimeoutSeconds = 1800
	}
	if input.Pull == nil {
		input.Pull = boolPointer(false)
	}
	if input.CacheEnabled == nil {
		input.CacheEnabled = boolPointer(true)
	}
	if input.BuildArgs == nil {
		input.BuildArgs = map[string]string{}
	}
	if input.EnvironmentVariables == nil {
		input.EnvironmentVariables = map[string]string{}
	}
	switch input.Kind {
	case model.BuildPlanDockerfile:
		var err error
		input.Platform, err = normalizeSelectedBuildPlatform(input.Platform)
		if err != nil {
			return input, err
		}
		if !validBuildTarget(input.TargetStage) {
			return input, ErrInvalidBuildTarget
		}
		input.Script = ""
		input.WorkingDirectory = "."
		input.ArtifactPath, input.RuntimeImage = "", ""
		input.EnvironmentVariables = map[string]string{}
		if input.DockerfilePath == "" {
			input.DockerfilePath = "Dockerfile"
		}
	case model.BuildPlanScript:
		input.Platform = ""
		input.DockerfilePath, input.ImageRegistryID = "", ""
		input.TargetStage = ""
		input.BuildArgs = map[string]string{}
		if input.RuntimeImage == "" {
			input.RuntimeImage = model.DefaultRuntimeImage
		}
		if !dockerengine.ValidRuntimeImage(input.RuntimeImage) {
			return input, fmt.Errorf("%w：%w", ErrInvalidBuildPlan, errBuildRuntimeImage)
		}
		if !validScriptEnvironmentVariables(input.EnvironmentVariables) {
			return input, ErrInvalidScriptEnvironment
		}
		if !dockerengine.ValidScriptContainerRelativePath(input.WorkingDirectory) ||
			(input.ArtifactPath != "" && !dockerengine.ValidScriptContainerRelativePath(input.ArtifactPath)) {
			return input, ErrInvalidBuildPlan
		}
	}
	validKind := (input.Kind == model.BuildPlanScript && strings.TrimSpace(input.Script) != "") ||
		(input.Kind == model.BuildPlanDockerfile && input.DockerfilePath != "")
	if !validResourceName(input.Name) || !validKind || input.TimeoutSeconds < 30 || input.TimeoutSeconds > 7200 ||
		len(input.Script) > 256*1024 || utf8.RuneCountInString(input.Description) > 500 ||
		len(input.DockerfilePath) > 512 || len(input.ContextPath) > 512 || len(input.WorkingDirectory) > 512 ||
		len(input.ArtifactPath) > 512 || len(input.RuntimeImage) > 512 || len(input.ImageRegistryID) > 36 ||
		!validBuildVariables(input.BuildArgs) ||
		(input.Kind == model.BuildPlanDockerfile && !dockerengine.ValidBuildArgs(input.BuildArgs)) {
		return input, ErrInvalidBuildPlan
	}
	return input, nil
}

func boolPointer(value bool) *bool { return &value }

var buildVariableNamePattern = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]{0,127}$`)
var buildTargetPattern = regexp.MustCompile(`^[A-Za-z0-9_.-]{1,128}$`)

func validBuildTarget(value string) bool {
	value = strings.TrimSpace(value)
	return value == "" || buildTargetPattern.MatchString(value)
}

func normalizeSelectedBuildPlatform(value string) (string, error) {
	value = strings.TrimSpace(value)
	if value == "" {
		return model.DefaultBuildPlatform, nil
	}
	if value != "linux/amd64" && value != "linux/arm64" {
		return "", ErrInvalidBuildPlatform
	}
	return value, nil
}

func validBuildVariables(values map[string]string) bool {
	if len(values) > 100 {
		return false
	}
	for name, value := range values {
		if !buildVariableNamePattern.MatchString(name) || len(value) > 16*1024 {
			return false
		}
	}
	return true
}

var reservedScriptEnvironmentNames = variablecatalog.ReservedScriptEnvironmentNames()

// 脚本运行元数据和受控目录由执行器固定注入。保存阶段直接拒绝同名变量，
// 避免用户配置看似成功、运行时却被系统静默覆盖。
func validScriptEnvironmentVariables(values map[string]string) bool {
	if !validBuildVariables(values) {
		return false
	}
	for name := range values {
		if _, reserved := reservedScriptEnvironmentNames[name]; reserved {
			return false
		}
	}
	return true
}

func (s *Service) validateBuildPlanRegistry(ctx context.Context, registryID string) error {
	if registryID == "" {
		return nil
	}
	var count int64
	if err := s.db.WithContext(ctx).Model(&model.ImageRegistry{}).
		Where("uuid = ? AND is_active = ?", registryID, true).Count(&count).Error; err != nil {
		return fmt.Errorf("校验构建镜像仓库失败: %w", err)
	}
	if count != 1 {
		return ErrInvalidBuildPlan
	}
	return nil
}

func (s *Service) UpdateBuildPlan(ctx context.Context, id string, input BuildPlanInput) (*model.BuildPlan, error) {
	input, err := normalizeBuildPlanInput(input)
	if err != nil {
		s.logger.WarnContext(ctx, "构建方案参数无效", "operation", "build_plan_update_normalize", "build_plan_id", id, "err", err)
		return nil, err
	}
	var existing model.BuildPlan
	if err := s.db.WithContext(ctx).First(&existing, "uuid = ?", id).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrBuildPlanNotFound
		}
		return nil, fmt.Errorf("读取待更新构建方案失败: %w", err)
	}
	if err := s.validateBuildPlanRegistry(ctx, input.ImageRegistryID); err != nil {
		return nil, err
	}
	buildArgsJSON, err := json.Marshal(input.BuildArgs)
	if err != nil {
		return nil, ErrInvalidBuildPlan
	}
	environmentJSON, err := json.Marshal(input.EnvironmentVariables)
	if err != nil {
		return nil, ErrInvalidBuildPlan
	}
	result := s.db.WithContext(ctx).Model(&model.BuildPlan{}).Where("uuid = ?", id).Updates(map[string]any{
		"name": input.Name, "kind": input.Kind, "description": input.Description,
		"script": input.Script, "dockerfile_path": input.DockerfilePath, "context_path": input.ContextPath,
		"working_directory": input.WorkingDirectory, "artifact_path": input.ArtifactPath, "runtime_image": input.RuntimeImage,
		"image_registry_id": input.ImageRegistryID, "target_stage": input.TargetStage, "platform": input.Platform,
		"pull": *input.Pull, "cache_enabled": *input.CacheEnabled, "build_args": string(buildArgsJSON),
		"environment_variables": string(environmentJSON), "timeout_seconds": input.TimeoutSeconds,
		"config_version": existing.ConfigVersion + 1, "updated_at": time.Now().UTC(),
	})
	if result.Error != nil {
		err = result.Error
		if errors.Is(err, gorm.ErrDuplicatedKey) {
			return nil, ErrBuildPlanExists
		}
		return nil, fmt.Errorf("更新构建方案失败: %w", err)
	}
	var plan model.BuildPlan
	if err := s.db.WithContext(ctx).Preload("ImageRegistry").First(&plan, "uuid = ?", id).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrBuildPlanNotFound
		}
		return nil, fmt.Errorf("读取更新后的构建方案失败: %w", err)
	}
	return &plan, nil
}

func (s *Service) SetBuildPlanActive(ctx context.Context, id string, active bool) error {
	var plan model.BuildPlan
	if err := s.db.WithContext(ctx).First(&plan, "uuid = ?", id).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return ErrBuildPlanNotFound
		}
		return fmt.Errorf("读取待修改状态的构建方案失败: %w", err)
	}
	result := s.db.WithContext(ctx).Model(&model.BuildPlan{}).Where("uuid = ?", id).
		Updates(map[string]any{"is_active": active, "updated_at": time.Now().UTC()})
	if result.Error != nil {
		return fmt.Errorf("修改构建方案状态失败: %w", result.Error)
	}
	return nil
}

func (s *Service) DeleteBuildPlan(ctx context.Context, id string) error {
	return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var plan model.BuildPlan
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&plan, "uuid = ?", id).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrBuildPlanNotFound
			}
			return fmt.Errorf("读取待删除构建方案失败: %w", err)
		}
		inUse, err := workflowResourceInUse(tx, model.WorkflowNodeBuild, plan.ID)
		if err != nil {
			return fmt.Errorf("检查构建方案流水线关联失败: %w", err)
		}
		if inUse {
			return ErrBuildPlanInUse
		}
		var deployments []model.DeploymentPlan
		if err := tx.Find(&deployments).Error; err != nil {
			s.logger.ErrorContext(ctx, "检查构建方案的部署引用失败", "operation", "build_plan_deployment_reference", "build_plan_id", id, "err", err)
			return ErrInvalidBuildPlan
		}
		for _, deployment := range deployments {
			if executionReferencesBuild(deployment.ExecutionConfig, id) {
				s.logger.WarnContext(ctx, "构建方案仍被部署方案引用", "operation", "build_plan_deployment_reference", "build_plan_id", id, "deployment_plan_id", deployment.ID, "err", ErrBuildPlanInUse)
				return ErrBuildPlanInUse
			}
		}
		if err := tx.Delete(&plan).Error; err != nil {
			return fmt.Errorf("删除构建方案失败: %w", err)
		}
		return nil
	})
}

// workflowResourceInUse 在调用者的同一事务中检查所有应用流水线和公共方案。
// 停用、草稿配置也可能之后重新启用，因此不能绕过引用保护。
func workflowResourceInUse(tx *gorm.DB, nodeType model.WorkflowNodeType, resourceID string) (bool, error) {
	var workflows []model.ReleaseWorkflow
	if err := tx.Find(&workflows).Error; err != nil {
		return false, err
	}
	for i := range workflows {
		if workflowStagesReference(workflows[i].Stages, nodeType, resourceID) {
			return true, nil
		}
	}
	var templates []model.ReleaseWorkflowTemplate
	if err := tx.Find(&templates).Error; err != nil {
		return false, err
	}
	for i := range templates {
		if workflowStagesReference(templates[i].Stages, nodeType, resourceID) {
			return true, nil
		}
	}
	return false, nil
}

func workflowStagesReference(stages []model.WorkflowStage, nodeType model.WorkflowNodeType, resourceID string) bool {
	for i := range stages {
		for j := range stages[i].Tasks {
			task := stages[i].Tasks[j]
			if nodeType == model.WorkflowNodeBuild && task.Config.InlineDeploymentPlan != nil && executionReferencesBuild(task.Config.InlineDeploymentPlan.ExecutionConfig, resourceID) {
				return true
			}
			if task.Type != nodeType {
				continue
			}
			if nodeType == model.WorkflowNodeBuild && task.Config.BuildPlanID == resourceID {
				return true
			}
			if nodeType == model.WorkflowNodeDeploy && task.Config.DeploymentPlanID == resourceID {
				return true
			}
		}
	}
	return false
}

func (s *Service) ListRegistries(ctx context.Context) ([]model.ImageRegistry, error) {
	var registries []model.ImageRegistry
	if err := s.db.WithContext(ctx).Order("name ASC").Find(&registries).Error; err != nil {
		return nil, fmt.Errorf("查询镜像仓库失败: %w", err)
	}
	return registries, nil
}

func (s *Service) CreateRegistry(ctx context.Context, actorID string, input RegistryInput) (*model.ImageRegistry, error) {
	input, parsed, err := normalizeRegistryInput(input)
	if err != nil {
		return nil, err
	}
	credentialCiphertext, err := s.encryptRegistryCredential(input)
	if err != nil {
		return nil, err
	}
	now := nextRegistryVersion(time.Time{})
	registry := &model.ImageRegistry{
		ID: uuid.NewString(), Name: input.Name, Provider: input.Provider, Endpoint: strings.TrimSuffix(parsed.String(), "/"),
		Namespace: input.Namespace, Username: input.Username, CredentialCiphertext: credentialCiphertext,
		AllowInsecureHTTP: input.AllowInsecureHTTP, IsActive: true, CreatedBy: actorID, CreatedAt: now, UpdatedAt: now,
	}
	if err := s.db.WithContext(ctx).Create(registry).Error; err != nil {
		if errors.Is(err, gorm.ErrDuplicatedKey) {
			return nil, ErrRegistryExists
		}
		return nil, fmt.Errorf("创建镜像仓库失败: %w", err)
	}
	return registry, nil
}

func (s *Service) encryptRegistryCredential(input RegistryInput) (string, error) {
	if input.Credential == nil || *input.Credential == "" {
		return "", nil
	}
	ciphertext, err := s.secrets.Encrypt(*input.Credential, []byte("image_registry:"+input.Name+":credential"))
	if err != nil {
		return "", fmt.Errorf("加密镜像仓库凭据失败: %w", err)
	}
	return ciphertext, nil
}

// TestRegistry 使用与创建相同的配置校验，但不会持久化配置或凭据。
func (s *Service) TestRegistry(ctx context.Context, input RegistryInput) error {
	input, parsed, err := normalizeRegistryInput(input)
	if err != nil {
		return err
	}
	return testRegistryLogin(ctx, input, parsed)
}

func testRegistryLogin(ctx context.Context, input RegistryInput, parsed *url.URL) error {
	tlsConfig := registryconfig.TLSEnabled
	if parsed.Scheme == "http" {
		tlsConfig = registryconfig.TLSDisabled
	}
	credential := ""
	if input.Credential != nil {
		credential = *input.Credential
	}
	host := registryconfig.HostNewName(parsed.Host)
	host.TLS = tlsConfig
	host.PathPrefix = strings.Trim(parsed.Path, "/")
	host.User = input.Username
	if input.Username == "" {
		host.Token = credential
	} else {
		host.Pass = credential
	}
	reference, err := registryreference.NewHost(host.Name)
	if err != nil {
		return ErrInvalidRegistryEndpoint
	}
	testContext, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	client := regclient.New(
		regclient.WithConfigHost(*host),
		regclient.WithRegOpts(reg.WithDelay(100*time.Millisecond, 500*time.Millisecond), reg.WithRetryLimit(1)),
		regclient.WithUserAgent("edo"),
	)
	if _, err := client.Ping(testContext, reference); err != nil {
		if errors.Is(err, registryerrors.ErrHTTPUnauthorized) || errors.Is(err, registryerrors.ErrNoLogin) {
			return fmt.Errorf("%w: %v", ErrRegistryLoginFailed, err)
		}
		return fmt.Errorf("%w: %v", ErrRegistryConnectionFailed, err)
	}
	return nil
}

func normalizeRegistryInput(input RegistryInput) (RegistryInput, *url.URL, error) {
	input.Name, input.Endpoint = strings.TrimSpace(input.Name), strings.TrimSpace(input.Endpoint)
	input.Namespace, input.Username = strings.Trim(strings.TrimSpace(input.Namespace), "/"), strings.TrimSpace(input.Username)
	if !registryNamePattern.MatchString(input.Name) {
		return input, nil, ErrInvalidRegistryName
	}
	if !validRegistryProvider(input.Provider) {
		return input, nil, ErrInvalidRegistryProvider
	}
	if input.Provider == model.RegistryDockerHub {
		if input.Endpoint != "" && !isDockerHubEndpoint(input.Endpoint) {
			return input, nil, ErrRegistryProviderEndpoint
		}
		input.Endpoint = model.DockerHubEndpoint
		input.AllowInsecureHTTP = false
	}
	if !validRegistryNamespace(input.Namespace) {
		return input, nil, ErrInvalidRegistryNamespace
	}
	if utf8.RuneCountInString(input.Username) > 255 {
		return input, nil, ErrInvalidRegistryUsername
	}
	parsed, err := url.Parse(input.Endpoint)
	if err != nil || parsed.Host == "" || parsed.User != nil || parsed.RawQuery != "" || parsed.Fragment != "" ||
		(parsed.Scheme != "https" && parsed.Scheme != "http") {
		return input, nil, ErrInvalidRegistryEndpoint
	}
	if parsed.Scheme == "http" && !input.AllowInsecureHTTP {
		return input, nil, ErrInsecureRegistryEndpoint
	}
	if input.Credential != nil && len(*input.Credential) > 64*1024 {
		return input, nil, ErrInvalidRegistrySecret
	}
	return input, parsed, nil
}

func isDockerHubEndpoint(value string) bool {
	parsed, err := url.Parse(strings.TrimSpace(value))
	if err != nil || parsed.User != nil || parsed.RawQuery != "" || parsed.Fragment != "" ||
		(parsed.Scheme != "https" && parsed.Scheme != "http") {
		return false
	}
	host, endpointPath := strings.ToLower(parsed.Host), strings.Trim(parsed.Path, "/")
	switch host {
	case "docker.io", "registry-1.docker.io":
		return endpointPath == ""
	case "index.docker.io":
		return endpointPath == "" || endpointPath == "v1"
	default:
		return false
	}
}

func (s *Service) ListDeploymentPlans(ctx context.Context, ids ...string) ([]model.DeploymentPlan, error) {
	var plans []model.DeploymentPlan
	query := s.db.WithContext(ctx).Preload("DeploymentTarget")
	if len(ids) > 0 {
		query = query.Where("uuid IN ?", ids)
	}
	if err := query.Order("name ASC").Find(&plans).Error; err != nil {
		return nil, fmt.Errorf("查询部署方案失败: %w", err)
	}
	return plans, nil
}

func normalizeDeploymentPlanInput(input DeploymentPlanInput) (DeploymentPlanInput, error) {
	input.Name, input.Description = strings.TrimSpace(input.Name), strings.TrimSpace(input.Description)
	input.ComposeYAML, input.ServiceName = strings.TrimSpace(input.ComposeYAML), strings.TrimSpace(input.ServiceName)
	if input.ComposeYAML != "" {
		input.ComposeYAML += "\n"
	}
	if input.TimeoutSeconds == 0 {
		input.TimeoutSeconds = 600
	}
	validKind := (input.Kind == model.DeploymentPlanScript && strings.TrimSpace(input.Script) != "") ||
		(input.Kind == model.DeploymentPlanComposeStack && (input.ComposeYAML != "" || input.Reusable && input.ExecutionConfig != nil && input.ExecutionConfig.ComposeSource != nil)) ||
		input.Kind == model.DeploymentPlanKubernetes ||
		(input.Kind == model.DeploymentPlanCompose && input.ComposeYAML != "" && input.ServiceName != "") ||
		input.Kind == model.DeploymentPlanDocker
	if (!input.Reusable && input.DeploymentTarget == nil) || (input.Reusable && input.DeploymentTarget != nil) || !validResourceName(input.Name) || !validKind || input.TimeoutSeconds < 30 || input.TimeoutSeconds > 3600 ||
		len(input.Script) > 256*1024 || len(input.ComposeYAML) > dockerengine.MaximumComposeYAMLBytes ||
		utf8.RuneCountInString(input.Description) > 500 {
		return input, ErrInvalidDeploymentPlan
	}
	switch input.Kind {
	case model.DeploymentPlanComposeStack:
		input.Script, input.ServiceName, input.DockerConfig = "", "", model.DockerContainerConfig{}
		if input.TimeoutSeconds < 60 {
			return input, ErrInvalidDeploymentPlan
		}
		if input.ExecutionConfig != nil && input.ExecutionConfig.ComposeSource != nil {
			if !input.Reusable || input.ComposeYAML != "" {
				return input, ErrInvalidDeploymentPlan
			}
		} else {
			if _, err := parseComposeStack(input.ComposeYAML); err != nil {
				return input, err
			}
		}
	case model.DeploymentPlanScript:
		input.ComposeYAML, input.ServiceName, input.DockerConfig = "", "", model.DockerContainerConfig{}
	case model.DeploymentPlanKubernetes:
		input.Script, input.ComposeYAML, input.ServiceName, input.DockerConfig = "", "", "", model.DockerContainerConfig{}
	case model.DeploymentPlanCompose:
		input.Script, input.DockerConfig = "", model.DockerContainerConfig{}
		if err := dockerengine.ValidateComposeYAML(input.ComposeYAML, input.ServiceName); err != nil {
			return input, ErrInvalidDeploymentPlan
		}
	case model.DeploymentPlanDocker:
		input.Script, input.ComposeYAML = "", ""
		var err error
		input.DockerConfig, err = dockerengine.NormalizeContainerConfig(input.DockerConfig)
		if err != nil {
			return input, ErrInvalidDeploymentPlan
		}
	}
	if err := normalizeDeploymentExecution(input.Kind, input.ComposeYAML, input.ExecutionConfig); err != nil {
		return input, err
	}
	return input, nil
}

func (s *Service) CreateDeploymentPlan(ctx context.Context, actorID string, input DeploymentPlanInput) (*model.DeploymentPlan, error) {
	return s.createDeploymentPlan(ctx, s.db, actorID, input)
}

func (s *Service) createDeploymentPlan(ctx context.Context, db *gorm.DB, actorID string, input DeploymentPlanInput) (*model.DeploymentPlan, error) {
	input, err := normalizeDeploymentPlanInput(input)
	if err != nil {
		s.logger.WarnContext(ctx, "部署方案参数无效", "operation", "deployment_plan_normalize", "err", err)
		return nil, err
	}
	if err := s.validateDeploymentExecutionReferences(ctx, input.ExecutionConfig, db); err != nil {
		return nil, err
	}
	now := time.Now().UTC()
	plan := &model.DeploymentPlan{
		ID: uuid.NewString(), Name: input.Name, Kind: input.Kind, Description: input.Description,
		Script:      input.Script,
		ComposeYAML: input.ComposeYAML, ServiceName: input.ServiceName, TimeoutSeconds: input.TimeoutSeconds,
		DockerConfig: input.DockerConfig, ExecutionConfig: input.ExecutionConfig,
		IsActive: true, CreatedBy: actorID, CreatedAt: now, UpdatedAt: now,
	}
	err = db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if input.Reusable {
			return tx.Create(plan).Error
		}
		if s.deployments == nil || !deploymentPlanSupportsTarget(input.Kind, input.DeploymentTarget.Platform) {
			return ErrDeploymentPlanTargetMismatch
		}
		target, createErr := s.deployments.WithTransaction(tx).CreateTarget(ctx, actorID, *input.DeploymentTarget)
		if createErr != nil {
			return createErr
		}
		plan.DeploymentTargetID, plan.DeploymentTarget = target.ID, target
		return tx.Create(plan).Error
	})
	if err != nil {
		if errors.Is(err, gorm.ErrDuplicatedKey) {
			return nil, ErrDeploymentPlanExists
		}
		if errors.Is(err, ErrDeploymentPlanTargetMismatch) || errors.Is(err, deployment.ErrInvalidTarget) ||
			errors.Is(err, deployment.ErrTargetExists) || errors.Is(err, deployment.ErrTargetNotFound) {
			return nil, err
		}
		return nil, fmt.Errorf("创建部署方案失败: %w", err)
	}
	return plan, nil
}

func (s *Service) UpdateDeploymentPlan(ctx context.Context, id string, input DeploymentPlanInput) (*model.DeploymentPlan, error) {
	input, err := normalizeDeploymentPlanInput(input)
	if err != nil {
		s.logger.WarnContext(ctx, "部署方案参数无效", "operation", "deployment_plan_normalize", "err", err)
		return nil, err
	}
	if err := s.validateDeploymentExecutionReferences(ctx, input.ExecutionConfig); err != nil {
		return nil, err
	}
	var plan model.DeploymentPlan
	err = s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if findErr := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&plan, "uuid = ?", strings.TrimSpace(id)).Error; findErr != nil {
			if errors.Is(findErr, gorm.ErrRecordNotFound) {
				return ErrDeploymentPlanNotFound
			}
			return findErr
		}
		if err := s.freezeDeploymentPlanConsumers(ctx, tx, plan); err != nil {
			return err
		}

		if input.ExecutionConfig == nil && plan.ExecutionConfig != nil {
			if err := normalizeDeploymentExecution(input.Kind, input.ComposeYAML, plan.ExecutionConfig); err != nil {
				return err
			}
		}
		nextConfig := plan.ExecutionConfig
		if input.ExecutionConfig != nil {
			nextConfig = input.ExecutionConfig
		}
		if input.Kind != model.DeploymentPlanKubernetes {
			nextConfig = nil
		}
		if err := s.validateDeploymentOverrideNetworkPermission(ctx, tx, plan, &model.DeploymentPlan{ExecutionConfig: nextConfig}); err != nil {
			return err
		}
		targetID := plan.DeploymentTargetID
		if input.Reusable {
			if targetID != "" {
				return ErrInvalidDeploymentPlan
			}
			plan.Name, plan.Kind, plan.Description = input.Name, input.Kind, input.Description
			plan.Script, plan.ComposeYAML, plan.ServiceName = input.Script, input.ComposeYAML, input.ServiceName
			if input.ExecutionConfig != nil {
				plan.ExecutionConfig = input.ExecutionConfig
			}
			plan.DockerConfig, plan.TimeoutSeconds, plan.UpdatedAt = input.DockerConfig, input.TimeoutSeconds, time.Now().UTC()
			return tx.Save(&plan).Error
		}
		if s.deployments == nil || !deploymentPlanSupportsTarget(input.Kind, input.DeploymentTarget.Platform) {
			return ErrDeploymentPlanTargetMismatch
		}
		deploymentService := s.deployments.WithTransaction(tx)
		var target *model.DeploymentTarget
		if targetID == "" {
			created, createErr := deploymentService.CreateTarget(ctx, plan.CreatedBy, *input.DeploymentTarget)
			if createErr != nil {
				return createErr
			}
			target = created
		} else {
			updated, updateErr := deploymentService.UpdateTarget(ctx, targetID, *input.DeploymentTarget)
			if updateErr != nil {
				return updateErr
			}
			target = updated
		}
		targetID = target.ID
		plan.Name, plan.Kind, plan.Description = input.Name, input.Kind, input.Description
		plan.DeploymentTargetID, plan.DeploymentTarget = targetID, target
		plan.Script = input.Script
		plan.ComposeYAML, plan.ServiceName = input.ComposeYAML, input.ServiceName
		plan.DockerConfig = input.DockerConfig
		if input.ExecutionConfig != nil {
			plan.ExecutionConfig = input.ExecutionConfig
		}
		plan.TimeoutSeconds, plan.UpdatedAt = input.TimeoutSeconds, time.Now().UTC()
		return tx.Save(&plan).Error
	})
	if err != nil {
		if errors.Is(err, gorm.ErrDuplicatedKey) {
			return nil, ErrDeploymentPlanExists
		}
		if errors.Is(err, ErrDeploymentPlanNotFound) || errors.Is(err, ErrDeploymentPlanTargetMismatch) ||
			errors.Is(err, deployment.ErrInvalidTarget) || errors.Is(err, deployment.ErrTargetExists) ||
			errors.Is(err, deployment.ErrTargetNotFound) {
			return nil, err
		}
		return nil, fmt.Errorf("更新部署方案失败: %w", err)
	}
	return &plan, nil
}

func (s *Service) SetDeploymentPlanActive(ctx context.Context, id string, active bool) error {
	return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var plan model.DeploymentPlan
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&plan, "uuid = ?", strings.TrimSpace(id)).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrDeploymentPlanNotFound
			}
			return fmt.Errorf("读取待修改状态的部署方案失败: %w", err)
		}
		if plan.IsActive == active {
			return nil
		}
		if active && plan.DeploymentTargetID != "" {
			var target model.DeploymentTarget
			if err := tx.First(&target, "uuid = ? AND project_id = ? AND department_id = ?",
				plan.DeploymentTargetID, plan.ProjectID, plan.DepartmentID).Error; err != nil {
				if s.logger != nil {
					s.logger.ErrorContext(ctx, "读取待启用部署方案的执行目标失败", "operation", "pipeline_deployment_plan_activate_target",
						"deployment_plan_id", plan.ID, "deployment_target_id", plan.DeploymentTargetID,
						"project_id", plan.ProjectID, "department_id", plan.DepartmentID, "err", err)
				}
				if errors.Is(err, gorm.ErrRecordNotFound) {
					return ErrInvalidDeploymentPlan
				}
				return errDeploymentEnvironmentCheckFailed
			}
			available, err := s.deploymentEnvironmentAvailable(ctx, tx, target, "pipeline_deployment_plan_activate_environment")
			if err != nil {
				return err
			}
			if !available {
				return ErrInvalidDeploymentPlan
			}
		}
		if err := tx.Model(&model.DeploymentPlan{}).Where("uuid = ?", plan.ID).
			Updates(map[string]any{"is_active": active, "updated_at": time.Now().UTC()}).Error; err != nil {
			return fmt.Errorf("修改部署方案状态失败: %w", err)
		}
		return nil
	})
}

func (s *Service) DeleteDeploymentPlan(ctx context.Context, id string) error {
	return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var plan model.DeploymentPlan
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&plan, "uuid = ?", strings.TrimSpace(id)).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrDeploymentPlanNotFound
			}
			return fmt.Errorf("读取待删除部署方案失败: %w", err)
		}
		inUse, err := workflowResourceInUse(tx, model.WorkflowNodeDeploy, plan.ID)
		if err != nil {
			return fmt.Errorf("检查部署方案流水线关联失败: %w", err)
		}
		if inUse {
			return ErrDeploymentPlanInUse
		}
		if err := tx.Delete(&plan).Error; err != nil {
			return fmt.Errorf("删除部署方案失败: %w", err)
		}
		// DeploymentTarget 是部署方案的内部执行位置，不是用户可独立管理的资源。
		// 历史发布已在 DeploymentRecord 保存完整快照；继续保留孤儿 target 反而会
		// 永久阻止环境或主机删除。
		if plan.DeploymentTargetID != "" {
			var otherPlans int64
			if err := tx.Model(&model.DeploymentPlan{}).
				Where("deployment_target_id = ?", plan.DeploymentTargetID).Count(&otherPlans).Error; err != nil {
				return fmt.Errorf("检查部署位置关联失败: %w", err)
			}
			if otherPlans == 0 {
				if err := tx.Delete(&model.DeploymentTarget{}, "uuid = ?", plan.DeploymentTargetID).Error; err != nil {
					return fmt.Errorf("清理部署方案执行位置失败: %w", err)
				}
			}
		}
		return nil
	})
}

func (s *Service) ListRuns(ctx context.Context, limit int) ([]model.PipelineRun, error) {
	if limit < 1 || limit > 200 {
		limit = 50
	}
	var runs []model.PipelineRun
	if err := pipelineRunQuery(s.db.WithContext(ctx)).
		Order("id DESC").Limit(limit).Find(&runs).Error; err != nil {
		return nil, fmt.Errorf("查询流水线运行失败: %w", err)
	}
	if err := s.enrichPipelineRuns(ctx, runs, 0); err != nil {
		return nil, err
	}
	return runs, nil
}

func (s *Service) FindRun(ctx context.Context, id string) (*model.PipelineRun, error) {
	var run model.PipelineRun
	if err := pipelineRunQuery(s.db.WithContext(ctx)).First(&run, "uuid = ?", strings.TrimSpace(id)).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrPipelineRunNotFound
		}
		return nil, fmt.Errorf("读取流水线运行失败: %w", err)
	}
	runs := []model.PipelineRun{run}
	if err := s.enrichPipelineRuns(ctx, runs, 0); err != nil {
		return nil, err
	}
	return &runs[0], nil
}

func pipelineRunQuery(db *gorm.DB) *gorm.DB {
	return db.Preload("Application", func(db *gorm.DB) *gorm.DB { return db.Unscoped() }).
		Preload("Repositories", func(db *gorm.DB) *gorm.DB { return db.Order("sort_order ASC") }).
		Preload("Repositories.Repository", func(db *gorm.DB) *gorm.DB { return db.Unscoped() }).
		Preload("Repositories.BuildPlan").Preload("Repositories.DeploymentPlan")
}

func (s *Service) enrichPipelineRuns(ctx context.Context, runs []model.PipelineRun, messageBudget int) error {
	s.attachRunCommitMetadata(ctx, runs, messageBudget)
	if err := s.attachRunRetryEligibility(ctx, runs); err != nil {
		return err
	}
	if err := s.attachRunReleasePlanIDs(ctx, runs); err != nil {
		return err
	}
	if err := s.attachRunSelectedArtifacts(ctx, runs); err != nil {
		return err
	}
	for i := range runs {
		if runs[i].WorkflowSnapshot == "" {
			continue
		}
		var snapshot workflowSnapshot
		if json.Unmarshal([]byte(runs[i].WorkflowSnapshot), &snapshot) == nil && snapshot.SchemaVersion == model.WorkflowSchemaVersion {
			snapshot.ApprovalEnabled = workflowHasApprovalNode(snapshot.Stages)
			runs[i].ApprovalRequired = snapshot.ApprovalEnabled
			graph := &model.PipelineRunGraph{
				SchemaVersion: snapshot.SchemaVersion,
				Source: model.PipelineRunGraphNode{
					ID: snapshot.Source.ID, Type: snapshot.Source.Type, Name: snapshot.Source.Name,
				},
				Stages: make([]model.PipelineRunGraphStage, 0, len(snapshot.Stages)),
			}
			if snapshot.Source.ID == runs[i].CurrentNodeID {
				runs[i].CurrentNodeName = snapshot.Source.Name
			}
			for _, stage := range snapshot.Stages {
				graphStage := model.PipelineRunGraphStage{ID: stage.ID, Name: stage.Name, Tasks: make([]model.PipelineRunGraphNode, 0, len(stage.Tasks))}
				for _, node := range stage.Tasks {
					graphNode := model.PipelineRunGraphNode{
						ID: node.ID, Type: node.Type, Name: node.Name,
						ExecutionTaskName: node.Config.ExecutionTaskName,
						ExecutionHostName: node.Config.ExecutionHostName,
						ExecutionHostID:   node.Config.ExecutionHostID,
					}
					if target, ok := snapshot.DeploymentTargets[node.ID]; ok {
						graphNode.EnvironmentID = target.EnvironmentID
					}
					graphStage.Tasks = append(graphStage.Tasks, graphNode)
					if node.ID == runs[i].CurrentNodeID {
						runs[i].CurrentNodeName = node.Name
					}
				}
				if snapshot.ExecutionVersion >= 2 {
					for _, batch := range executionBatches([]model.WorkflowStage{stage}) {
						ids := make([]string, 0, len(batch))
						for _, node := range batch {
							ids = append(ids, node.ID)
						}
						graphStage.Batches = append(graphStage.Batches, ids)
					}
				}
				graph.Stages = append(graph.Stages, graphStage)
			}
			runs[i].ExecutionGraph = graph
		}
	}
	return s.attachRunStageTimings(ctx, runs)
}

func (s *Service) attachRunCommitMetadata(ctx context.Context, runs []model.PipelineRun, messageBudget int) {
	if s.repositories == nil {
		return
	}
	type commitKey struct {
		projectID, departmentID, applicationID, repositoryID, sha string
	}
	cache := make(map[commitKey]repository.CommitMetadata)
	for i := range runs {
		if ctx.Err() != nil {
			return
		}
		run := &runs[i]
		if len(run.Repositories) == 0 || run.CommitSHA == "" {
			continue
		}
		repositoryID := run.Repositories[0].RepositoryID
		if repositoryID == "" {
			continue
		}
		key := commitKey{run.ProjectID, run.DepartmentID, run.ApplicationID, repositoryID, run.CommitSHA}
		metadata, seen := cache[key]
		if !seen {
			metadata, _ = s.repositories.CachedCommitMetadata(credential.WithApplicationID(ctx, run.ApplicationID), repositoryID, run.CommitSHA, messageBudget > 0)
			if len(metadata.Message) > messageBudget {
				metadata.Message = ""
			}
			cache[key] = metadata
		}
		run.CommitAuthor = metadata.Author
		// 同一提交可能用于多条流水线，每条响应都要单独计算正文开销。
		if metadata.Message != "" && metadata.Message != run.CommitMessage && len(metadata.Message) <= messageBudget {
			run.CommitMessageFull = metadata.Message
			messageBudget -= len(metadata.Message)
		}
	}
}

func (s *Service) attachRunSelectedArtifacts(ctx context.Context, runs []model.PipelineRun) error {
	if len(runs) == 0 {
		return nil
	}
	runIDs := make([]string, 0, len(runs))
	for i := range runs {
		runIDs = append(runIDs, runs[i].ID)
	}
	var nodeRuns []model.PipelineNodeRun
	if err := s.db.WithContext(ctx).
		Select("pipeline_run_id", "artifact_id").
		Where("pipeline_run_id IN ? AND artifact_id <> ''", runIDs).
		Where("status IN ?", []model.PipelineRunStatus{model.PipelineRunSucceeded, model.PipelineRunSkipped}).
		Order("id ASC").Find(&nodeRuns).Error; err != nil {
		return fmt.Errorf("读取流水线节点制品失败: %w", err)
	}
	perRun := make(map[string][]string, len(runs))
	seenPerRun := make(map[string]map[string]struct{}, len(runs))
	addPerRun := func(runID, artifactID string) {
		artifactID = strings.TrimSpace(artifactID)
		if artifactID == "" {
			return
		}
		if seenPerRun[runID] == nil {
			seenPerRun[runID] = make(map[string]struct{})
		}
		if _, exists := seenPerRun[runID][artifactID]; exists {
			return
		}
		seenPerRun[runID][artifactID] = struct{}{}
		perRun[runID] = append(perRun[runID], artifactID)
	}
	for i := range nodeRuns {
		addPerRun(nodeRuns[i].PipelineRunID, nodeRuns[i].ArtifactID)
	}
	artifactIDs := make([]string, 0, len(runs))
	for i := range runs {
		addPerRun(runs[i].ID, runs[i].ArtifactID)
		artifactIDs = append(artifactIDs, perRun[runs[i].ID]...)
	}
	if len(artifactIDs) == 0 {
		return nil
	}
	var artifacts []model.Artifact
	if err := s.db.WithContext(ctx).Where("uuid IN ?", artifactIDs).Find(&artifacts).Error; err != nil {
		return fmt.Errorf("读取流水线选择制品失败: %w", err)
	}
	artifactByID := make(map[string]model.Artifact, len(artifacts))
	for i := range artifacts {
		artifactByID[artifacts[i].ID] = artifacts[i]
	}
	for i := range runs {
		for _, artifactID := range perRun[runs[i].ID] {
			artifact, exists := artifactByID[artifactID]
			if !exists || artifact.PipelineRunID == runs[i].ID {
				continue
			}
			item := model.PipelineRunSelectedArtifact{
				ID: artifact.ID, Name: artifact.Name, Kind: artifact.Kind, Digest: artifact.Digest,
			}
			runs[i].SelectedArtifacts = append(runs[i].SelectedArtifacts, item)
			if runs[i].SelectedArtifact == nil || artifact.ID == runs[i].ArtifactID {
				selected := item
				runs[i].SelectedArtifact = &selected
			}
		}
	}
	return nil
}

func (s *Service) attachRunReleasePlanIDs(ctx context.Context, runs []model.PipelineRun) error {
	executionIDs := make([]string, 0, len(runs))
	seen := make(map[string]struct{}, len(runs))
	for i := range runs {
		id := strings.TrimSpace(runs[i].ReleasePlanExecutionID)
		if id == "" {
			continue
		}
		if _, exists := seen[id]; exists {
			continue
		}
		seen[id] = struct{}{}
		executionIDs = append(executionIDs, id)
	}
	if len(executionIDs) == 0 {
		return nil
	}
	var executions []model.ReleasePlanExecution
	if err := s.db.WithContext(ctx).Select("uuid", "release_plan_id").Where("uuid IN ?", executionIDs).Find(&executions).Error; err != nil {
		return fmt.Errorf("查询流水线关联发布计划失败: %w", err)
	}
	planIDs := make(map[string]string, len(executions))
	for i := range executions {
		planIDs[executions[i].ID] = executions[i].ReleasePlanID
	}
	for i := range runs {
		runs[i].ReleasePlanID = planIDs[runs[i].ReleasePlanExecutionID]
	}
	return nil
}

func (s *Service) PrepareRun(ctx context.Context, applicationID, actorID string) (*model.PipelineRun, error) {
	application, err := s.FindApplication(ctx, applicationID)
	if err != nil {
		return nil, err
	}
	if application.Workflow == nil || !application.Workflow.IsActive {
		return nil, ErrWorkflowNotActive
	}
	return s.prepareWorkflowRun(ctx, application, application.Workflow, actorID)
}

func (s *Service) PrepareWorkflowRun(ctx context.Context, applicationID, workflowID, actorID string) (*model.PipelineRun, error) {
	application, err := s.FindApplication(ctx, applicationID)
	if err != nil {
		return nil, err
	}
	workflow, err := s.FindApplicationWorkflow(ctx, applicationID, workflowID)
	if err != nil {
		return nil, err
	}
	return s.prepareWorkflowRun(ctx, application, workflow, actorID)
}

func (s *Service) prepareWorkflowRun(ctx context.Context, application *model.Application, workflow *model.ReleaseWorkflow, actorID string) (*model.PipelineRun, error) {
	if workflow == nil || !workflow.IsActive {
		return nil, ErrWorkflowNotActive
	}
	if !workflowHasManualReleaseSource(workflow) {
		return nil, ErrManualReleaseDisabled
	}
	if !pipelineExecutionConfiguredForWorkflow(application, workflow) {
		return s.createBlockedRun(ctx, application, workflow, actorID, pipelineExecutionIncompleteMessageForWorkflow(application, workflow))
	}
	return s.createManualSelectionRun(ctx, application, workflow, actorID)
}

func (s *Service) createBlockedRun(ctx context.Context, application *model.Application, workflow *model.ReleaseWorkflow, actorID, message string) (*model.PipelineRun, error) {
	run, err := s.createPendingRun(ctx, application, workflow, actorID, message)
	if err != nil {
		return nil, err
	}
	return run, ErrPipelineIncomplete
}

func (s *Service) createManualSelectionRun(ctx context.Context, application *model.Application, workflow *model.ReleaseWorkflow, actorID string) (*model.PipelineRun, error) {
	return s.createPendingRun(ctx, application, workflow, actorID, "请选择每个代码仓库要发布的 Commit")
}

func (s *Service) createPendingRun(ctx context.Context, application *model.Application, workflow *model.ReleaseWorkflow, actorID, message string) (*model.PipelineRun, error) {
	now := time.Now().UTC()
	run := &model.PipelineRun{
		ID: uuid.NewString(), ProjectID: application.ProjectID, DepartmentID: application.DepartmentID,
		ApplicationID: application.ID, Trigger: "manual",
		WorkflowID: workflow.ID, WorkflowRevision: workflow.Revision,
		Ref: "", CommitSHA: "",
		Status: model.PipelineRunBlocked, Stage: "configured", Message: message,
		CreatedBy: actorID, CreatedAt: now, UpdatedAt: now,
	}
	components, err := pipelineRunRepositories(application, run.ID, "", "", now)
	if err != nil {
		return nil, err
	}
	for i := range components {
		components[i].Status = model.PipelineRunRepositoryPending
	}
	if err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := lockWorkflowApplication(tx, application.ID); err != nil {
			return err
		}
		if err := s.checkRunApplicationRequest(ctx, tx, *run, actorID, "pipeline_run.execute"); err != nil {
			return err
		}
		if err := tx.Create(run).Error; err != nil {
			return err
		}
		return createPipelineRunRepositories(tx, application, components)
	}); err != nil {
		return nil, fmt.Errorf("创建流水线运行失败: %w", err)
	}
	s.realtime.PipelineRunCreated(ctx, run)
	run.Repositories = components
	return run, nil
}

func (s *Service) SyncApplication(ctx context.Context, applicationID, trigger string) (*model.Application, *model.PipelineRun, error) {
	application, err := s.FindApplication(ctx, applicationID)
	if err != nil {
		return nil, nil, err
	}
	if !application.IsActive {
		return application, nil, ErrApplicationNotFound
	}
	return s.syncApplication(ctx, application, applicationPollSources(application))
}

func (s *Service) syncApplication(ctx context.Context, application *model.Application, pollSources []workflowSourceBinding) (*model.Application, *model.PipelineRun, error) {
	actorID := "system"
	if err := s.rejectDelegatedExecution(ctx, application.ID, actorID, "application.execute", access.ApplicationExecutionAccessFromContext(ctx)); err != nil {
		return nil, nil, err
	}
	// 后台探测保持上次确定的状态，不把 checking 和每次检查时间当成业务变化。
	previousStatus, previousMessage := application.SyncStatus, application.SyncMessage
	defer func() {
		if previousStatus != application.SyncStatus || previousMessage != application.SyncMessage || application.SyncStatus == model.ApplicationSyncChanged {
			s.realtime.Changed(ctx, "application_sync", application.ID)
		}
	}()
	now := time.Now().UTC()
	link, err := applicationRepositoryLink(application)
	if err != nil {
		s.logger.Error("应用代码仓库关联违反数据不变量", "operation", "pipeline_sync_application", "application_id", application.ID, "repository_id", application.RepositoryID, "err", err)
		return application, nil, err
	}
	links := []model.ApplicationRepository{*link}
	status, message := model.ApplicationSyncSynced, "代码已是最新状态"
	var lastRun *model.PipelineRun
	found := false
	pullRequestSyncFailed := false
	configurationChanged := applicationConfigurationChangedSinceLastCheck(application)
	includePullRequests := false
	for i := range pollSources {
		if containsEvent(pollSources[i].Source.Config.Events, "pr") {
			includePullRequests = true
			break
		}
	}
	for linkIndex := range links {
		link := &links[linkIndex]
		refs, err := s.repositories.PollState(credential.WithApplication(ctx, application), link.RepositoryID, includePullRequests)
		if err != nil {
			s.logger.Error("检查应用代码仓库失败", "operation", "pipeline_sync_repository",
				"application_id", application.ID, "repository_id", link.RepositoryID,
				"transient", repository.IsTransientGitError(err), "err", err)
			application.SyncStatus, application.SyncMessage = model.ApplicationSyncFailed, s.markSyncFailure(ctx, application.ID, err)
			return application, nil, fmt.Errorf("读取仓库“%s”失败: %w", link.Repository.Name, err)
		}
		if refs.PullRequestError != nil {
			pullRequestSyncFailed = true
			s.logger.Warn("同步代码仓库 PR/MR 元数据失败", "operation", "pipeline_sync_pull_requests", "application_id", application.ID, "repository_id", link.RepositoryID, "err", refs.PullRequestError)
		}
		if len(pollSources) == 0 {
			continue
		}
		linkHadBaseline := link.LastCheckedAt != nil || application.LastCheckedAt != nil
		observedByWatchKey := make(map[string]model.ApplicationRepositoryObservation, len(link.Observations))
		observedByEventRef := make(map[string]model.ApplicationRepositoryObservation, len(link.Observations))
		for i := range link.Observations {
			observation := link.Observations[i]
			observedByWatchKey[observation.WatchKey] = observation
			observedByEventRef[observationEventRefKey(observation.WorkflowID, observation.Event, observation.Ref)] = observation
		}
		seenWatchKeys := make([]string, 0)
		triggerFailed := false
		for _, binding := range pollSources {
			workflow, source := binding.Workflow, binding.Source
			for _, candidate := range workflowPollCandidates(source, refs) {
				if candidate.Commit == "" {
					continue
				}
				found = true
				watchKey := repositoryObservationWatchKey(workflow.ID, source.ID, candidate.Event, candidate.Ref)
				seenWatchKeys = append(seenWatchKeys, watchKey)
				observation, exists := observedByWatchKey[watchKey]
				if !exists {
					if _, sameRefExists := observedByEventRef[observationEventRefKey(workflow.ID, candidate.Event, candidate.Ref)]; sameRefExists {
						// 新增、复制或切换触发节点时，已有 Ref 只建立该节点自己的基线，
						// 不能因为节点 ID 变化而重复发布同一个 Commit。
						observation = model.ApplicationRepositoryObservation{
							ID: uuid.NewString(), ApplicationRepositoryID: link.ID, CreatedAt: now,
						}
						exists = true
					}
				}
				candidateAction := ""
				if candidate.Event == "pr" {
					remoteAction := normalizePullRequestAction(candidate.Action)
					switch {
					case remoteAction == "merged":
						candidateAction = "merged"
					case !exists:
						candidateAction = "opened"
					case observation.CommitSHA != candidate.Commit:
						candidateAction = "updated"
					default:
						candidateAction = normalizePullRequestAction(observation.Action)
						if candidateAction == "" || candidateAction == "merged" {
							candidateAction = "opened"
						}
					}
				}
				if candidate.Event == "tag" && candidate.RawTagOID != "" && exists && observation.CommitSHA == candidate.RawTagOID {
					// 只有当前同一标签对象的 peeled 配对可以规范旧游标；不把表示变化当发布事件。
					updated := s.db.WithContext(ctx).Model(&model.ApplicationRepositoryObservation{}).
						Where("uuid = ? AND commit_sha = ?", observation.ID, candidate.RawTagOID).
						Updates(map[string]any{"commit_sha": candidate.Commit, "last_checked_at": now, "updated_at": now})
					if updated.Error != nil {
						return application, nil, fmt.Errorf("规范标签监听状态失败: %w", updated.Error)
					}
					if updated.RowsAffected > 0 {
						observation.CommitSHA, observation.LastCheckedAt, observation.UpdatedAt = candidate.Commit, &now, now
						observedByWatchKey[watchKey] = observation
						observedByEventRef[observationEventRefKey(workflow.ID, candidate.Event, candidate.Ref)] = observation
						if err := s.db.WithContext(ctx).Model(&model.ApplicationRepository{}).
							Where("uuid = ? AND last_observed_ref = ? AND last_observed_commit = ?", link.ID, candidate.Ref, candidate.RawTagOID).
							Updates(map[string]any{"last_observed_commit": candidate.Commit, "last_checked_at": now, "updated_at": now}).Error; err != nil {
							return application, nil, fmt.Errorf("规范应用标签状态失败: %w", err)
						}
					}
					continue
				}
				changed := exists && observation.CommitSHA != "" && observation.CommitSHA != candidate.Commit
				if candidate.Event == "pr" && exists && observation.CommitSHA != "" && candidateAction == "merged" &&
					normalizePullRequestAction(observation.Action) != "merged" {
					// Fast-forward 合并时 merge commit 可能等于 PR head；动作游标仍须识别
					// opened/updated -> merged 的状态变化。
					changed = true
				}
				if !exists && linkHadBaseline && !configurationChanged {
					// 完成过基线后出现的新分支、Tag 或 PR 都是新的远端事件。
					changed = true
				}
				if !exists {
					observation = model.ApplicationRepositoryObservation{
						ID: uuid.NewString(), ApplicationRepositoryID: link.ID, CreatedAt: now,
					}
				}
				if changed && (candidate.Event != "pr" || containsEvent(source.Config.PRActions, candidateAction)) {
					candidate.Action = candidateAction
					status, message = model.ApplicationSyncChanged, pollChangeMessage(candidate.Event)
					// 先持久化运行，再推进监听游标；配置解析或主机预检失败不能吞掉事件。
					run, createErr := s.createObservedRun(ctx, application, workflow, *link, source, candidate, polledRunTrigger(candidate.Event), actorID, message, now)
					if createErr != nil {
						s.logger.ErrorContext(ctx, "仓库变化自动启动流水线失败", "operation", "pipeline_sync_trigger",
							"application_id", application.ID, "repository_id", link.RepositoryID, "workflow_id", workflow.ID,
							"event", candidate.Event, "ref", candidate.Ref, "commit_sha", candidate.Commit, "err", createErr)
						// 保留这条流水线的失败游标和后续事件顺序，继续调度同一应用的其他流水线。
						triggerFailed = true
						break
					}
					if run != nil {
						lastRun = run
					}
				}
				observation.WatchKey, observation.WorkflowID, observation.SourceNodeID = watchKey, workflow.ID, source.ID
				observation.Event, observation.Action = candidate.Event, candidateAction
				observation.Ref, observation.CommitSHA = candidate.Ref, candidate.Commit
				observation.LastCheckedAt, observation.UpdatedAt = &now, now
				if err := s.db.WithContext(ctx).Save(&observation).Error; err != nil {
					return application, nil, fmt.Errorf("更新仓库监听状态失败: %w", err)
				}
				observedByWatchKey[watchKey] = observation
				observedByEventRef[observationEventRefKey(workflow.ID, candidate.Event, candidate.Ref)] = observation
				link.LastObservedRef, link.LastObservedCommit, link.LastCheckedAt = candidate.Ref, candidate.Commit, &now
				if err := s.db.WithContext(ctx).Model(&model.ApplicationRepository{}).Where("uuid = ?", link.ID).Updates(map[string]any{
					"last_observed_ref": candidate.Ref, "last_observed_commit": candidate.Commit, "last_checked_at": now, "updated_at": now,
				}).Error; err != nil {
					return application, nil, fmt.Errorf("更新应用仓库监听状态失败: %w", err)
				}
			}
			if triggerFailed && ctx.Err() != nil {
				break
			}
		}
		if triggerFailed {
			// 失败时存在尚未遍历的引用，不清理游标。请求超时后仍限时保存失败状态。
			failureCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
			application.SyncStatus, application.SyncMessage = model.ApplicationSyncFailed, ErrRepositoryTriggerFailed.Error()
			s.markSyncFailureMessage(failureCtx, application.ID, application.SyncMessage)
			cancel()
			return application, nil, ErrRepositoryTriggerFailed
		}
		stale := s.db.WithContext(ctx).Where("application_repository_id = ?", link.ID)
		if len(seenWatchKeys) > 0 {
			stale = stale.Where("watch_key NOT IN ?", seenWatchKeys)
		}
		// 最近合并列表是有界窗口。合并记录离开窗口后仍保留动作游标，避免旧 PR
		// 因评论等原因重新进入“最近更新”列表时被误当作新的合并事件。
		stale = stale.Where("NOT (event = ? AND action = ?)", "pr", "merged")
		if refs.PullRequestError != nil {
			// API 暂时不可用不代表远端 PR 已删除；保留全部 PR 游标，避免恢复后重放。
			stale = stale.Where("event <> ?", "pr")
		}
		if err := stale.Delete(&model.ApplicationRepositoryObservation{}).Error; err != nil {
			return application, nil, fmt.Errorf("清理失效仓库监听状态失败: %w", err)
		}
	}
	if len(pollSources) == 0 {
		message = "所有仓库均可读取；当前流水线没有可定时检查的分支、PR 或 Tag 规则"
		if err := s.markSyncReadable(ctx, application, now, message); err != nil {
			return application, nil, err
		}
		return application, nil, nil
	}
	if pullRequestSyncFailed {
		const partialFailure = "分支与 Tag 已检查；PR/MR 同步失败，请检查平台 API 令牌、仓库地址或网络"
		if status == model.ApplicationSyncChanged {
			message += "；PR/MR 同步失败，请检查平台 API 令牌、仓库地址或网络"
		} else {
			status, message = model.ApplicationSyncFailed, partialFailure
		}
	}
	if !found && !pullRequestSyncFailed {
		message = "所有仓库均可读取；未找到流水线配置的分支、PR 或 Tag"
		if err := s.markSyncReadable(ctx, application, now, message); err != nil {
			return application, nil, err
		}
		return application, nil, nil
	}
	updates := map[string]any{
		"last_checked_at": now, "sync_status": status,
		"sync_message": message, "updated_at": now,
	}
	if err := s.db.WithContext(ctx).Model(&model.Application{}).Where("uuid = ?", application.ID).Updates(updates).Error; err != nil {
		return application, nil, fmt.Errorf("更新应用监听状态失败: %w", err)
	}
	application.LastCheckedAt, application.SyncStatus, application.SyncMessage = &now, status, message
	return application, lastRun, nil
}

func repositoryObservationWatchKey(workflowID, sourceNodeID, event, ref string) string {
	digest := sha256.Sum256([]byte(workflowID + "\x00" + sourceNodeID + "\x00" + event + "\x00" + ref))
	return fmt.Sprintf("%x", digest[:])
}

func observationEventRefKey(workflowID, event, ref string) string {
	return workflowID + "\x00" + event + "\x00" + ref
}

func pipelineCandidateCheckoutRef(candidate workflowPollCandidate) string {
	if candidate.Event == "pr" && normalizePullRequestAction(candidate.Action) == "merged" {
		targetBranch := strings.TrimSpace(strings.TrimPrefix(candidate.TargetBranch, "refs/heads/"))
		if targetBranch != "" {
			return "refs/heads/" + targetBranch
		}
	}
	return candidate.Ref
}

func applicationConfigurationChangedSinceLastCheck(application *model.Application) bool {
	if application.LastCheckedAt == nil {
		return false
	}
	if application.UpdatedAt.After(*application.LastCheckedAt) {
		return true
	}
	for i := range application.Workflows {
		if application.Workflows[i].UpdatedAt.After(*application.LastCheckedAt) {
			return true
		}
	}
	return false
}

func pollChangeMessage(event string) string {
	return map[string]string{
		"push": "定时检查检测到分支变更",
		"pr":   "定时检查检测到 PR 变更",
		"tag":  "定时检查检测到新 Tag",
	}[event]
}

func (s *Service) resolveCommitMessage(ctx context.Context, application *model.Application, repositoryID, ref, commitSHA string) string {
	if repositoryID == "" || ref == "" || commitSHA == "" {
		return ""
	}
	message, err := s.repositories.CommitMessage(credential.WithApplication(ctx, application), repositoryID, ref, commitSHA)
	if err != nil {
		s.logger.Warn("读取流水线提交说明失败", "operation", "pipeline_commit_message", "repository_id", repositoryID, "ref", ref, "commit_sha", commitSHA, "err", err)
		return ""
	}
	return strings.TrimSpace(message)
}

func (s *Service) createObservedRun(
	ctx context.Context,
	application *model.Application,
	workflow *model.ReleaseWorkflow,
	link model.ApplicationRepository,
	source model.WorkflowNode,
	candidate workflowPollCandidate,
	trigger, actorID, message string,
	now time.Time,
) (*model.PipelineRun, error) {
	run, err := s.runFromSource(ctx, application, workflow, source, trigger, candidate.Ref, candidate.Commit, actorID, message, now)
	if err != nil {
		return nil, err
	}
	setRepositoryEventMetadata(run, candidate.Event, candidate.Ref, candidate.Commit, candidate.SourceBranch, candidate.TargetBranch, candidate.Action)
	run.CommitMessage = s.resolveCommitMessage(ctx, application, link.RepositoryID, pipelineCandidateCheckoutRef(candidate), candidate.Commit)
	component := pipelineRunRepositoryForLink(run.ID, link, candidate.Ref, candidate.Commit, now)
	created := false
	if err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := lockWorkflowApplication(tx, application.ID); err != nil {
			return err
		}
		if err := s.checkRunApplicationRequest(ctx, tx, *run, actorID, "pipeline_run.execute"); err != nil {
			return err
		}
		if candidate.Event == "tag" && candidate.RawTagOID != "" {
			existing, err := tagEventRecorded(tx, application.ID, workflow.ID, candidate.Ref, candidate.Commit, candidate.RawTagOID)
			if err != nil {
				return err
			}
			if existing {
				return nil
			}
		}
		result := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(run)
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected == 0 {
			return nil
		}
		if err := s.appendTriggerLog(ctx, tx, run, source.ID); err != nil {
			return err
		}
		created = true
		return createPipelineRunRepositories(tx, application, []model.PipelineRunRepository{component})
	}); err != nil {
		return nil, fmt.Errorf("记录代码变更失败: %w", err)
	}
	if !created {
		return nil, nil
	}
	s.realtime.PipelineRunCreated(ctx, run)
	s.notifyWorkflowTrigger(ctx, run, source)
	run.Repositories = []model.PipelineRunRepository{component}
	if workflow == nil || !workflow.IsActive {
		return run, nil
	}
	advanced, err := s.AdvanceRun(ctx, run.ID, actorID, "")
	if err == nil {
		return advanced, nil
	}
	const failureMessage = "检测到代码变化，但自动执行流水线失败"
	_ = s.failCurrentExecution(ctx, run.ID, failureMessage, err)
	return nil, fmt.Errorf("自动执行流水线失败: %w", err)
}

func setRepositoryEventMetadata(run *model.PipelineRun, event, ref, commit, sourceBranch, targetBranch, action string) {
	if run == nil {
		return
	}
	event = strings.TrimSpace(event)
	ref = strings.TrimSpace(ref)
	commit = strings.TrimSpace(commit)
	action = normalizePullRequestAction(action)
	sourceBranch = strings.TrimSpace(sourceBranch)
	targetBranch = strings.TrimSpace(targetBranch)
	if event == "push" && targetBranch == "" {
		targetBranch = strings.TrimPrefix(ref, "refs/heads/")
	}
	run.TriggerAction = action
	run.SourceBranch = sourceBranch
	run.TargetBranch = targetBranch
	key := repositoryEventDedupKey(run.ApplicationID, run.WorkflowID, event, ref, commit, targetBranch, action)
	run.EventDedupKey = &key
}

func repositoryEventDedupKey(applicationID, workflowID, event, ref, commit, targetBranch, action string) string {
	category, identity := event, ref
	switch event {
	case "push":
		category, identity = "branch_commit", strings.TrimPrefix(ref, "refs/heads/")
	case "pr":
		if normalizePullRequestAction(action) == "merged" {
			category, identity = "branch_commit", targetBranch
		} else {
			category = "pr_commit"
		}
	case "tag":
		category = "tag_commit"
	}
	digest := sha256.Sum256([]byte(strings.Join([]string{
		strings.TrimSpace(applicationID), strings.TrimSpace(workflowID), strings.TrimSpace(category), strings.TrimSpace(identity), strings.TrimSpace(commit),
	}, "\x00")))
	return fmt.Sprintf("%x", digest[:])
}

func pipelineRunRepositoryForLink(runID string, link model.ApplicationRepository, ref, commit string, now time.Time) model.PipelineRunRepository {
	return model.PipelineRunRepository{
		ID: uuid.NewString(), PipelineRunID: runID, RepositoryID: link.RepositoryID,
		SortOrder: 0, Ref: ref, CommitSHA: commit,
		Status: model.PipelineRunRepositoryReady, CreatedAt: now, UpdatedAt: now,
	}
}

func tagEventRecorded(database *gorm.DB, applicationID, workflowID, ref, commit string, rawTagOIDs ...string) (bool, error) {
	keys := []string{repositoryEventDedupKey(applicationID, workflowID, "tag", ref, commit, "", "")}
	for _, raw := range rawTagOIDs {
		if raw != "" && raw != commit {
			keys = append(keys, repositoryEventDedupKey(applicationID, workflowID, "tag", ref, raw, "", ""))
		}
	}
	var count int64
	err := database.Model(&model.PipelineRun{}).Where("event_dedup_key IN ?", keys).Count(&count).Error
	return count > 0, err
}

func (s *Service) RunWatcher(ctx context.Context, wake database.QueueSignal) {
	var schedule map[string]time.Time
	wake.RunScheduled(ctx, func(changed bool) (time.Time, error) {
		if changed {
			var err error
			schedule, err = s.repositorySchedule(ctx)
			if err != nil {
				return time.Time{}, err
			}
		}
		return s.scanDueApplications(ctx, schedule), nil
	})
}

func validPollIntervalSeconds(value int) bool {
	switch value {
	case 3, 5, 10, 60:
		return true
	default:
		return false
	}
}

func repositoryCheckTime(checked *time.Time, seconds int, failed bool) time.Time {
	if checked == nil {
		return time.Time{}
	}
	if failed {
		seconds = max(30, seconds)
	}
	return checked.Add(time.Duration(max(3, seconds)) * time.Second)
}

func (s *Service) repositorySchedule(ctx context.Context) (map[string]time.Time, error) {
	var applications []struct {
		UUID                string
		LastCheckedAt       *time.Time
		PollIntervalSeconds int
		SyncStatus          model.ApplicationSyncStatus
	}
	// 只有声明了远端事件的启用工作流才需主动发现变更。手动检查仍走完整的凭据校验。
	due := s.db.WithContext(ctx).Model(&model.ReleaseWorkflow{}).Select("1").
		Where("release_workflows.application_id = applications.uuid AND release_workflows.is_active").
		Where("release_workflows.project_id = applications.project_id AND release_workflows.department_id = applications.department_id").
		Where("source::jsonb->>'disabled' IS DISTINCT FROM 'true'").
		Where("source::jsonb->>'type' = ? AND jsonb_exists_any(source::jsonb->'config'->'events', ARRAY['push','pr','tag'])", model.WorkflowNodeTrigger)
	if err := s.db.WithContext(ctx).Model(&model.Application{}).
		Select("uuid", "last_checked_at", "poll_interval_seconds", "sync_status").
		Where("applications.is_active AND EXISTS (?)", due).Find(&applications).Error; err != nil {
		s.logger.ErrorContext(ctx, "读取待检查的应用失败", "operation", "pipeline_poll_due", "err", err)
		return nil, err
	}
	schedule := make(map[string]time.Time, len(applications))
	for _, app := range applications {
		schedule[app.UUID] = repositoryCheckTime(app.LastCheckedAt, app.PollIntervalSeconds, app.SyncStatus == model.ApplicationSyncFailed)
	}
	return schedule, nil
}

func (s *Service) scanDueApplications(ctx context.Context, schedule map[string]time.Time) time.Time {
	var next time.Time
	for id, due := range schedule {
		if ctx.Err() != nil {
			return time.Time{}
		}
		if !due.After(time.Now()) {
			due = s.pollApplication(ctx, id)
			if due.IsZero() {
				delete(schedule, id)
				continue
			}
			schedule[id] = due
		}
		if next.IsZero() || due.Before(next) {
			next = due
		}
	}
	return next
}

func (s *Service) pollApplication(ctx context.Context, id string) time.Time {
	// 等待期间可能停用、撤销规则或已手动检查。沿用本次读取的快照，不重复加载应用。
	app, err := s.FindApplication(ctx, id)
	if errors.Is(err, ErrApplicationNotFound) {
		return time.Time{}
	}
	if err != nil {
		s.logger.ErrorContext(ctx, "读取定时检查应用失败", "operation", "pipeline_poll_load", "application_id", id, "err", err)
		return time.Now().Add(30 * time.Second)
	}
	sources := slices.DeleteFunc(applicationPollSources(app), func(binding workflowSourceBinding) bool {
		return binding.Source.Disabled || binding.Workflow.ProjectID != app.ProjectID || binding.Workflow.DepartmentID != app.DepartmentID
	})
	if !app.IsActive || len(sources) == 0 {
		return time.Time{}
	}
	if due := repositoryCheckTime(app.LastCheckedAt, app.PollIntervalSeconds, app.SyncStatus == model.ApplicationSyncFailed); due.After(time.Now()) {
		return due
	}
	_, _, err = s.syncApplication(ctx, app, sources)
	if err != nil && ctx.Err() == nil {
		s.logger.ErrorContext(ctx, "定时检查应用代码失败", "operation", "pipeline_poll", "application_id", id, "err", err)
	}
	finished := time.Now()
	return repositoryCheckTime(&finished, app.PollIntervalSeconds, err != nil || app.SyncStatus == model.ApplicationSyncFailed)
}

func (s *Service) markSyncFailure(ctx context.Context, applicationID string, syncErr error) string {
	message := "代码仓库检查失败，请检查仓库地址或凭据"
	if errors.Is(syncErr, credential.ErrApplicationCredentialScope) {
		message = credential.ErrApplicationCredentialScope.Error()
	} else if repository.IsTransientGitError(syncErr) {
		message = "代码仓库暂时不可用，将在下次检查时重试"
	} else if remoteMessage := repository.RemoteErrorMessage(syncErr); remoteMessage != "" {
		message = remoteMessage
	}
	s.markSyncFailureMessage(ctx, applicationID, message)
	return message
}

func (s *Service) markSyncFailureMessage(ctx context.Context, applicationID, message string) {
	now := time.Now().UTC()
	if err := s.db.WithContext(ctx).Model(&model.Application{}).Where("uuid = ?", applicationID).Updates(map[string]any{
		"sync_status": model.ApplicationSyncFailed, "sync_message": message,
		"last_checked_at": now, "updated_at": now,
	}).Error; err != nil {
		s.logger.Error("保存应用代码检查失败状态失败", "operation", "pipeline_sync_failure_save",
			"application_id", applicationID, "err", err)
	}
}

func (s *Service) markSyncReadable(ctx context.Context, application *model.Application, now time.Time, message string) error {
	if err := s.db.WithContext(ctx).Model(&model.Application{}).Where("uuid = ?", application.ID).Updates(map[string]any{
		"sync_status": model.ApplicationSyncSynced, "sync_message": message,
		"last_checked_at": now, "updated_at": now,
	}).Error; err != nil {
		return fmt.Errorf("更新应用检查状态失败: %w", err)
	}
	application.SyncStatus = model.ApplicationSyncSynced
	application.SyncMessage = message
	application.LastCheckedAt = &now
	return nil
}

func pipelineComplete(application *model.Application) bool {
	links := applicationRepositoryLinks(application)
	return pipelineExecutionConfigured(application) && len(links) == 1 && links[0].LastObservedCommit != ""
}

func pipelineExecutionConfigured(application *model.Application) bool {
	return pipelineExecutionConfiguredForWorkflow(application, application.Workflow)
}

func pipelineExecutionConfiguredForWorkflow(application *model.Application, workflow *model.ReleaseWorkflow) bool {
	if !applicationRepositoriesComplete(application) || workflow == nil || !workflow.IsActive {
		return false
	}
	return workflow.SchemaVersion == model.WorkflowSchemaVersion &&
		workflow.Source.Type == model.WorkflowNodeTrigger && workflowTaskCount(enabledWorkflowStages(workflow.Stages)) > 0
}

func pipelineExecutionIncompleteMessage(application *model.Application) string {
	return pipelineExecutionIncompleteMessageForWorkflow(application, application.Workflow)
}

func pipelineExecutionIncompleteMessageForWorkflow(application *model.Application, workflow *model.ReleaseWorkflow) string {
	missing := make([]string, 0, 4)
	if !applicationRepositoriesComplete(application) {
		missing = append(missing, "代码仓库")
	}
	if workflow == nil || !workflow.IsActive {
		missing = append(missing, "已启用的流水线")
	} else if workflowTaskCount(enabledWorkflowStages(workflow.Stages)) == 0 {
		missing = append(missing, "已开启的流水线任务")
	}
	if len(missing) == 0 {
		return ErrPipelineIncomplete.Error()
	}
	return "流水线不会执行：缺少" + strings.Join(missing, "、")
}

func pipelineIncompleteMessage(application *model.Application) string {
	missing := make([]string, 0, 4)
	if !applicationRepositoriesComplete(application) {
		missing = append(missing, "代码仓库")
	}
	if application.Workflow == nil || !application.Workflow.IsActive {
		missing = append(missing, "已启用的流水线")
	} else if workflowTaskCount(application.Workflow.Stages) == 0 {
		missing = append(missing, "流水线任务")
	}
	links := applicationRepositoryLinks(application)
	if len(links) != 1 || links[0].LastObservedCommit == "" {
		missing = append(missing, "代码版本")
	}
	if len(missing) == 0 {
		return ErrPipelineIncomplete.Error()
	}
	return "缺少：" + strings.Join(missing, "、")
}

func applicationRepositoriesComplete(application *model.Application) bool {
	links := applicationRepositoryLinks(application)
	return application.RepositoryID != "" && application.Repository.ID != "" && len(links) == 1
}

func validResourceName(name string) bool { return resourceNamePattern.MatchString(name) }

func validRegistryProvider(provider model.RegistryProvider) bool {
	return provider == model.RegistryGeneric || provider == model.RegistryHarbor || provider == model.RegistryDockerHub
}

func validRegistryNamespace(namespace string) bool {
	if namespace == "" {
		return true
	}
	_, err := distributionreference.ParseNamed("registry.invalid/" + namespace)
	return err == nil
}

func matchTag(pattern, tag string) bool {
	if pattern == "" {
		return true
	}
	matched, err := path.Match(pattern, tag)
	return err == nil && matched
}
