package deployment

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"path"
	"reflect"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/bsm/redislock"
	"github.com/distribution/reference"
	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	"k8s.io/apimachinery/pkg/util/validation"

	"edo/internal/cache"
	"edo/internal/configfile"
	"edo/internal/database"
	"edo/internal/dockerengine"
	"edo/internal/envtext"
	"edo/internal/infrastructure"
	"edo/internal/kube"
	"edo/internal/model"
	"edo/internal/realtime"
	"edo/internal/sshdeploy"
	"edo/internal/task"
)

// targetLockRenewTTL 是发布执行期间目标锁的有效期。续期协程每 TTL/3 延长一次，
// 因此只要进程存活，锁不会因为执行时间超过首次估算而过期。
const targetLockRenewTTL = 60 * time.Second

var (
	ErrInvalidTarget                = errors.New("部署配置无效")
	ErrEnvironmentTargetUnavailable = errors.New("所选执行主机不存在、已停用或能力不可用")
	ErrEnvironmentTargetAmbiguous   = errors.New("主机组中有多个可用主机，请明确选择执行主机")
	ErrTargetExists                 = errors.New("部署配置名称已存在")
	ErrTargetNotFound               = errors.New("部署配置不存在")
	ErrInvalidImage                 = errors.New("容器镜像引用无效")
	ErrImmutableImageRequired       = errors.New("通过镜像仓库或 Kubernetes 发布时，镜像地址必须包含 Digest")
	ErrDeploymentNotFound           = errors.New("发布记录不存在")
	ErrInvalidDeploymentState       = errors.New("发布记录当前状态不允许此操作")
	ErrRollbackUnavailable          = errors.New("该发布记录没有可回滚的上一镜像")
	ErrCommandPipelineRequired      = errors.New("命令脚本发布必须从流水线部署节点发起")
	ErrPipelineReleaseIdentity      = errors.New("缺少流水线发布请求标识")
	ErrPipelineReleaseRunning       = errors.New("该流水线节点已有发布正在执行，不能重复发布")
	ErrPipelineReleaseFailed        = errors.New("该流水线节点的发布已经失败，请重新执行流水线")
	ErrPipelineReleaseConflict      = errors.New("该流水线节点已经创建发布记录，不能重复发布")
)

var targetNamePattern = regexp.MustCompile(`^[\p{L}\p{N}][\p{L}\p{N}_. -]{0,127}$`)
var workloadNamePattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,252}$`)

type TargetInput struct {
	HostIDs          []string
	Name             string
	Description      string
	Platform         model.DeploymentPlatform
	EnvironmentID    string
	RuntimeID        string
	HostID           string
	WorkingDirectory string
	Namespace        string
	WorkloadName     string
	ContainerName    string
	RolloutTimeout   int
}

type RequestInput struct {
	UsesDeliveryVariables bool
	TargetID              string
	ApplicationID         string
	ApplicationName       string
	ArtifactID            string
	Image                 string
	ImageDisplay          string
	ExpectedImageID       string
	PipelineRunID         string
	WorkflowNodeID        string
	ApprovedBy            string
	DeploymentPlanID      string
	PlanKind              model.DeploymentPlanKind
	ComposeYAML           string
	ComposeService        string
	ComposeDigest         string
	DockerConfig          model.DockerContainerConfig
	DockerConfigDigest    string
	RegistryAuth          dockerengine.RegistryAuth
	TimeoutSeconds        int
	Stdout                io.Writer
	Stderr                io.Writer
}

type CommandRequestInput struct {
	ComposeDockerSudo       bool
	ManagedWorkingDirectory bool
	UsesDeliveryVariables   bool
	TargetID                string
	ApplicationID           string
	ArtifactID              string
	Image                   string
	PipelineRunID           string
	WorkflowNodeID          string
	ApprovedBy              string
	DeploymentPlanID        string
	PlanKind                model.DeploymentPlanKind
	Script                  string
	ScriptDigest            string
	TimeoutSeconds          int
	Environment             map[string]string
	Artifact                io.Reader
	ArtifactName            string
	ArtifactDigest          string
	Stdout                  io.Writer
	Stderr                  io.Writer
}

type TaskPayload struct {
	DeploymentID string `json:"deployment_id"`
}

type hostScriptRunner interface {
	RunHostDeploymentScript(context.Context, sshdeploy.Input) (sshdeploy.Result, error)
}

func (s *Service) ConfigureRealtime(bus *realtime.Bus) { s.realtime = bus }

type Service struct {
	realtime         *realtime.Bus
	variables        *releaseVariablesResolver
	db               *gorm.DB
	docker           *dockerengine.Service
	kube             *kube.Service
	ssh              hostScriptRunner
	locks            *redislock.Client
	lockKeyPrefix    string
	logger           *slog.Logger
	runtimePublishMu *sync.Mutex
	runtimeSnapshots *cache.SnapshotStore[*RuntimeState]
	runtimeUsage     *cache.SnapshotStore[[]model.RuntimeUsageSample]
	usageHistory     *usageHistoryStore
}

func NewService(
	db *gorm.DB,
	docker *dockerengine.Service,
	kubeService *kube.Service,
	sshService hostScriptRunner,
	locks *redislock.Client,
	lockKeyPrefix string,
	logger *slog.Logger,
) *Service {
	if logger == nil {
		logger = slog.Default()
	}
	return &Service{
		db:               db,
		docker:           docker,
		kube:             kubeService,
		ssh:              sshService,
		locks:            locks,
		lockKeyPrefix:    strings.TrimSuffix(strings.TrimSpace(lockKeyPrefix), ":"),
		logger:           logger,
		runtimePublishMu: &sync.Mutex{},
		runtimeSnapshots: cache.NewSnapshotStore[*RuntimeState](2048, 45*time.Second, 5*time.Minute),
		runtimeUsage:     cache.NewSnapshotStore[[]model.RuntimeUsageSample](2048, usageFreshFor, usageRetainFor),
	}
}

// WithTransaction 让部署位置与上层聚合资源共享同一个数据库事务。
// 返回的是浅拷贝，不会改变正在处理其他请求的 Service。
func (s *Service) WithTransaction(tx *gorm.DB) *Service {
	if s == nil || tx == nil {
		return s
	}
	clone := *s
	clone.db = tx
	if s.docker != nil {
		clone.docker = s.docker.WithTransaction(tx)
	}
	if s.kube != nil {
		clone.kube = s.kube.WithTransaction(tx)
	}
	return &clone
}

// 用户读取必须明确指定项目，避免使用后台任务的无项目查询范围。
func (s *Service) requireReadScope(ctx context.Context, operation string) error {
	scope, ok := database.DepartmentScopeFromContext(ctx)
	if !ok || scope.ProjectID == "" || scope.DepartmentID == "" {
		s.logger.WarnContext(ctx, "读取部署资源缺少项目范围", "operation", operation, "project_id", scope.ProjectID, "department_id", scope.DepartmentID, "err", database.ErrProjectScope)
		return database.ErrProjectScope
	}
	return nil
}

func (s *Service) ListTargets(ctx context.Context) ([]model.DeploymentTarget, error) {
	if err := s.requireReadScope(ctx, "deployment_target_list"); err != nil {
		return nil, err
	}
	var targets []model.DeploymentTarget
	if err := s.db.WithContext(ctx).Order("name ASC").Find(&targets).Error; err != nil {
		return nil, fmt.Errorf("查询发布目标失败: %w", err)
	}
	return targets, nil
}

func (s *Service) CreateTarget(ctx context.Context, actorID string, input TargetInput) (*model.DeploymentTarget, error) {
	input, err := s.normalizeTarget(ctx, input)
	if err != nil {
		return nil, err
	}
	now := time.Now().UTC()
	target := &model.DeploymentTarget{
		ID: uuid.NewString(), Name: input.Name, Description: input.Description,
		Platform:      input.Platform,
		EnvironmentID: input.EnvironmentID, HostID: input.HostID, HostIDs: input.HostIDs,
		RuntimeID: input.RuntimeID, WorkingDirectory: input.WorkingDirectory,
		Namespace: input.Namespace, WorkloadName: input.WorkloadName,
		ContainerName: input.ContainerName, RolloutTimeout: input.RolloutTimeout,
		IsActive: true, CreatedBy: actorID, CreatedAt: now, UpdatedAt: now,
	}
	if err := s.db.WithContext(ctx).Create(target).Error; err != nil {
		if errors.Is(err, gorm.ErrDuplicatedKey) {
			return nil, ErrTargetExists
		}
		return nil, fmt.Errorf("创建发布目标失败: %w", err)
	}
	return target, nil
}

func (s *Service) UpdateTarget(ctx context.Context, id string, input TargetInput) (*model.DeploymentTarget, error) {
	var existing model.DeploymentTarget
	if err := s.db.WithContext(ctx).First(&existing, "uuid = ?", id).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrTargetNotFound
		}
		return nil, fmt.Errorf("查询发布目标失败: %w", err)
	}
	input, err := s.normalizeTarget(ctx, input)
	if err != nil {
		return nil, err
	}
	now := time.Now().UTC()
	if err := s.db.WithContext(ctx).Model(&existing).Updates(map[string]any{
		"name": input.Name, "description": input.Description,
		"platform":       input.Platform,
		"environment_id": input.EnvironmentID, "host_id": input.HostID, "host_ids": encodedHostIDs(input.HostIDs),
		"runtime_id": input.RuntimeID, "working_directory": input.WorkingDirectory, "namespace": input.Namespace,
		"workload_name": input.WorkloadName, "container_name": input.ContainerName,
		"rollout_timeout": input.RolloutTimeout, "updated_at": now,
	}).Error; err != nil {
		if errors.Is(err, gorm.ErrDuplicatedKey) {
			return nil, ErrTargetExists
		}
		return nil, fmt.Errorf("更新发布目标失败: %w", err)
	}
	existing.Name, existing.Description = input.Name, input.Description
	existing.Platform = input.Platform
	existing.EnvironmentID, existing.HostID, existing.HostIDs = input.EnvironmentID, input.HostID, input.HostIDs
	existing.RuntimeID, existing.WorkingDirectory, existing.Namespace = input.RuntimeID, input.WorkingDirectory, input.Namespace
	existing.WorkloadName, existing.ContainerName = input.WorkloadName, input.ContainerName
	existing.RolloutTimeout, existing.UpdatedAt = input.RolloutTimeout, now
	return &existing, nil
}

func (s *Service) SetTargetActive(ctx context.Context, id string, active bool) error {
	result := s.db.WithContext(ctx).Model(&model.DeploymentTarget{}).Where("uuid = ?", id).
		Updates(map[string]any{"is_active": active, "updated_at": time.Now().UTC()})
	if result.Error != nil {
		return fmt.Errorf("修改发布目标状态失败: %w", result.Error)
	}
	if result.RowsAffected != 1 {
		return ErrTargetNotFound
	}
	return nil
}

func (s *Service) List(ctx context.Context, limit int) ([]model.DeploymentRecord, error) {
	return s.list(ctx, "", limit)
}

func (s *Service) ListForPipelineRun(ctx context.Context, pipelineRunID string, limit int) ([]model.DeploymentRecord, error) {
	normalizedID := strings.TrimSpace(pipelineRunID)
	if normalizedID == "" || normalizedID != pipelineRunID || len(normalizedID) > 36 || strings.ContainsAny(normalizedID, "\x00\r\n") {
		return nil, ErrInvalidDeploymentState
	}
	return s.list(ctx, normalizedID, limit)
}

func (s *Service) list(ctx context.Context, pipelineRunID string, limit int) ([]model.DeploymentRecord, error) {
	if err := s.requireReadScope(ctx, "deployment_list"); err != nil {
		return nil, err
	}
	if limit < 1 || limit > 200 {
		limit = 50
	}
	var records []model.DeploymentRecord
	query := s.db.WithContext(ctx)
	if pipelineRunID != "" {
		query = query.Where("pipeline_run_id = ?", pipelineRunID)
	}
	if err := query.Order("id DESC").Limit(limit).Find(&records).Error; err != nil {
		return nil, fmt.Errorf("查询发布记录失败: %w", err)
	}
	return records, nil
}

func (s *Service) Request(ctx context.Context, actorID string, input RequestInput) (*model.DeploymentRecord, error) {
	target, err := s.findTarget(ctx, input.TargetID)
	if err != nil {
		return nil, err
	}
	if target.Platform == model.DeploymentSSH {
		return nil, ErrCommandPipelineRequired
	}
	scope, _ := database.DepartmentScopeFromContext(ctx)
	if err := infrastructure.RequireTarget(s.db, ctx, *target, scope.UserID); err != nil {
		return nil, err
	}
	image, err := validateImage(input.Image, true)
	if err != nil {
		return nil, err
	}
	now := time.Now().UTC()
	record := &model.DeploymentRecord{
		ID: uuid.NewString(), ProjectID: target.ProjectID, DepartmentID: target.DepartmentID,
		PipelineRunID: input.PipelineRunID, WorkflowNodeID: input.WorkflowNodeID,
		ArtifactID: input.ArtifactID, TargetID: target.ID, Operation: model.DeploymentRelease,
		Image: image, Status: model.DeploymentQueued, RequestedBy: actorID, CreatedAt: now, UpdatedAt: now,
	}
	applyTargetSnapshot(record, target)
	err = s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Create(record).Error; err != nil {
			return err
		}
		return s.enqueue(ctx, tx, record, "deploy.runtime")
	})
	if err != nil {
		return nil, fmt.Errorf("创建发布申请失败: %w", err)
	}
	return record, nil
}

// RequestAndRun 用于流水线部署节点的单次执行任务。审核人仅在上游实际经过审核节点时作为审计快照写入。
// 发布任务自身不自动重试，避免重复产生外部副作用。
func (s *Service) RequestAndRun(ctx context.Context, actorID string, input RequestInput) (*model.DeploymentRecord, error) {
	target, err := s.findTarget(ctx, input.TargetID)
	if err != nil {
		return nil, err
	}
	return s.requestAndRun(ctx, actorID, input, target)
}

// RequestSnapshotAndRun 供流水线执行器使用。target 使用运行创建时保存的配置，
// 不重新读取部署目标，以免中途修改配置影响本次部署。
func (s *Service) RequestSnapshotAndRun(
	ctx context.Context,
	actorID string,
	target model.DeploymentTarget,
	input RequestInput,
) (*model.DeploymentRecord, error) {
	return s.requestAndRun(ctx, actorID, input, &target)
}

func (s *Service) requestAndRun(
	ctx context.Context,
	actorID string,
	input RequestInput,
	target *model.DeploymentTarget,
) (*model.DeploymentRecord, error) {
	if !validExecutionTargetSnapshot(input.TargetID, target) {
		return nil, ErrInvalidTarget
	}
	if target.Platform == model.DeploymentSSH {
		return nil, ErrCommandPipelineRequired
	}
	image, err := validatePipelineImage(input.Image, input.ExpectedImageID, target)
	if err != nil {
		return nil, err
	}
	input.ImageDisplay = strings.TrimSpace(input.ImageDisplay)
	if len(input.ImageDisplay) > 255 || strings.ContainsAny(input.ImageDisplay, "\x00\r\n") {
		return nil, ErrInvalidImage
	}
	if input.PlanKind == model.DeploymentPlanCompose {
		input.DeploymentPlanID = strings.TrimSpace(input.DeploymentPlanID)
		input.ComposeYAML = strings.TrimSpace(input.ComposeYAML)
		if input.ComposeYAML != "" {
			input.ComposeYAML += "\n"
		}
		input.ComposeService = strings.TrimSpace(input.ComposeService)
		input.ComposeDigest = strings.TrimSpace(input.ComposeDigest)
		expectedDigest := model.DeploymentPlanComposeExecutionDigest(input.ComposeYAML, input.ComposeService, input.TimeoutSeconds)
		if target.Platform != model.DeploymentDocker || input.DeploymentPlanID == "" ||
			input.TimeoutSeconds < 30 || input.TimeoutSeconds > 3600 || input.ComposeDigest == "" ||
			input.ComposeDigest != expectedDigest || s.docker == nil ||
			dockerengine.ValidateComposeYAML(input.ComposeYAML, input.ComposeService) != nil {
			return nil, ErrInvalidTarget
		}
		input.DockerConfig, input.DockerConfigDigest = model.DockerContainerConfig{}, ""
	} else if input.PlanKind == model.DeploymentPlanDocker {
		input.DeploymentPlanID = strings.TrimSpace(input.DeploymentPlanID)
		input.DockerConfigDigest = strings.TrimSpace(input.DockerConfigDigest)
		normalized, configErr := dockerengine.NormalizeContainerConfig(input.DockerConfig)
		expectedDigest := model.DockerContainerConfigDigest(normalized)
		if target.Platform != model.DeploymentDocker || input.DeploymentPlanID == "" || configErr != nil ||
			input.DockerConfigDigest == "" || input.DockerConfigDigest != expectedDigest || s.docker == nil {
			return nil, ErrInvalidTarget
		}
		input.DockerConfig = normalized
		input.ComposeYAML, input.ComposeService, input.ComposeDigest, input.TimeoutSeconds = "", "", "", 0
	} else {
		input.ComposeYAML, input.ComposeService, input.ComposeDigest, input.TimeoutSeconds = "", "", "", 0
		input.DockerConfig, input.DockerConfigDigest = model.DockerContainerConfig{}, ""
	}
	if target.Platform == model.DeploymentDocker && input.PlanKind == model.DeploymentPlanDocker {
		workloadName, nameErr := ResolveDockerWorkloadName(
			target.WorkloadName, input.ApplicationName, input.ApplicationID, input.DeploymentPlanID, target.ID,
		)
		if nameErr != nil {
			return nil, nameErr
		}
		targetSnapshot := *target
		targetSnapshot.WorkloadName = workloadName
		target = &targetSnapshot
	} else if target.Platform == model.DeploymentDocker && input.PlanKind != model.DeploymentPlanCompose && strings.TrimSpace(target.WorkloadName) == "" {
		return nil, ErrInvalidTarget
	}
	input.PipelineRunID = strings.TrimSpace(input.PipelineRunID)
	input.WorkflowNodeID = strings.TrimSpace(input.WorkflowNodeID)
	idempotencyKey, err := pipelineReleaseIdempotencyKey(input.PipelineRunID, input.WorkflowNodeID)
	if err != nil {
		s.logger.Error("生成流水线发布幂等标识失败", "operation", "pipeline_release_idempotency",
			"pipeline_run_id", input.PipelineRunID, "workflow_node_id", input.WorkflowNodeID, "err", err)
		return nil, err
	}
	now := time.Now().UTC()
	record := &model.DeploymentRecord{
		ID: uuid.NewString(), ProjectID: target.ProjectID, DepartmentID: target.DepartmentID, IdempotencyKey: &idempotencyKey,
		UsesDeliveryVariables: input.UsesDeliveryVariables, PipelineRunID: input.PipelineRunID, ApplicationID: strings.TrimSpace(input.ApplicationID), WorkflowNodeID: input.WorkflowNodeID,
		ArtifactID: input.ArtifactID, TargetID: target.ID, Operation: model.DeploymentRelease,
		Image: image, ImageDisplay: strings.TrimSpace(input.ImageDisplay),
		ExpectedImageID: strings.TrimSpace(input.ExpectedImageID),
		Status:          model.DeploymentQueued, RequestedBy: actorID, CreatedAt: now, UpdatedAt: now,
		DeploymentPlanID: input.DeploymentPlanID, DeploymentPlanKind: input.PlanKind,
		ComposeYAML: input.ComposeYAML, ComposeService: input.ComposeService,
		ComposeDigest: input.ComposeDigest, ComposeTimeout: input.TimeoutSeconds,
		DockerConfig: input.DockerConfig, DockerConfigDigest: input.DockerConfigDigest,
	}
	if input.ApprovedBy != "" {
		record.ApprovedBy, record.ApprovedAt = &input.ApprovedBy, &now
	}
	applyTargetSnapshot(record, target)
	record, created, err := s.createPipelineReleaseRecord(ctx, record)
	if err != nil {
		return record, err
	}
	if !created {
		return record, nil
	}
	executionErr := s.run(ctx, record.ID, input.ExpectedImageID, &commandExecution{
		registryAuth: input.RegistryAuth, stdout: input.Stdout, stderr: input.Stderr,
	})
	return s.loadPipelineReleaseResult(ctx, record, executionErr)
}

type commandExecution struct {
	composeDockerSudo       bool
	managedWorkingDirectory bool
	environment             map[string]string
	artifact                io.Reader
	artifactName            string
	artifactDigest          string
	stdout                  io.Writer
	stderr                  io.Writer
	registryAuth            dockerengine.RegistryAuth
}

func (s *Service) RequestCommandAndRun(ctx context.Context, actorID string, input CommandRequestInput) (*model.DeploymentRecord, error) {
	if input.ComposeDockerSudo {
		s.logger.ErrorContext(ctx, "手动命令不能使用 Compose 主机认证", "operation", "deployment_compose_auth", "target_id", input.TargetID, "err", ErrInvalidTarget)
		return nil, ErrInvalidTarget
	}
	// 只有流水线冻结的 Compose 自动目录允许创建，手动目标始终要求目录已存在。
	if input.ManagedWorkingDirectory {
		s.logger.ErrorContext(ctx, "手动部署目标不允许自动创建工作目录", "operation", "deployment_directory_validate", "target_id", input.TargetID, "err", ErrInvalidTarget)
		return nil, ErrInvalidTarget
	}
	target, err := s.findTarget(ctx, input.TargetID)
	if err != nil {
		return nil, err
	}
	return s.requestCommandAndRun(ctx, actorID, input, target)
}

// RequestCommandSnapshotAndRun 执行目标主机脚本，也用于 Docker / Compose 的自定义部署脚本。
func (s *Service) RequestCommandSnapshotAndRun(
	ctx context.Context,
	actorID string,
	target model.DeploymentTarget,
	input CommandRequestInput,
) (*model.DeploymentRecord, error) {
	return s.requestCommandAndRun(ctx, actorID, input, &target)
}

func (s *Service) requestCommandAndRun(
	ctx context.Context,
	actorID string,
	input CommandRequestInput,
	target *model.DeploymentTarget,
) (*model.DeploymentRecord, error) {
	if !validExecutionTargetSnapshot(input.TargetID, target) {
		return nil, ErrInvalidTarget
	}
	input.ScriptDigest = strings.TrimSpace(input.ScriptDigest)
	if input.ComposeDockerSudo && (input.PlanKind != model.DeploymentPlanComposeStack || target.Platform != model.DeploymentSSH) {
		s.logger.ErrorContext(ctx, "Compose 主机认证与部署方式不符", "operation", "deployment_compose_auth", "target_id", input.TargetID, "err", ErrInvalidTarget)
		return nil, ErrInvalidTarget
	}
	if input.ManagedWorkingDirectory && (input.PlanKind != model.DeploymentPlanComposeStack || !validWorkingDirectory(target.WorkingDirectory)) {
		s.logger.ErrorContext(ctx, "自动部署目录快照无效", "operation", "deployment_directory_validate", "target_id", input.TargetID, "err", ErrInvalidTarget)
		return nil, ErrInvalidTarget
	}
	input.DeploymentPlanID = strings.TrimSpace(input.DeploymentPlanID)
	expectedDigest := model.DeploymentPlanExecutionDigest(input.PlanKind, input.Script, input.TimeoutSeconds)
	if (input.PlanKind == model.DeploymentPlanComposeStack && ((input.Image != "" || input.ArtifactID != "") && (!immutableImageReference(input.Image) || input.ArtifactID == ""))) || (input.PlanKind == model.DeploymentPlanScript && input.Image != "") {
		return nil, ErrInvalidTarget
	}
	supported := target.Platform == model.DeploymentSSH && (input.PlanKind == model.DeploymentPlanScript || input.PlanKind == model.DeploymentPlanComposeStack) || target.Platform == model.DeploymentDocker && target.HostID != "" && (input.PlanKind == model.DeploymentPlanDocker || input.PlanKind == model.DeploymentPlanCompose)
	if !supported ||
		input.DeploymentPlanID == "" || strings.TrimSpace(input.Script) == "" || len(input.Script) > 256*1024 ||
		input.TimeoutSeconds < 30 || input.TimeoutSeconds > 3600 || input.ScriptDigest == "" ||
		input.ScriptDigest != expectedDigest || s.ssh == nil {
		return nil, ErrInvalidTarget
	}
	input.PipelineRunID = strings.TrimSpace(input.PipelineRunID)
	input.WorkflowNodeID = strings.TrimSpace(input.WorkflowNodeID)
	idempotencyKey, err := pipelineReleaseIdempotencyKey(input.PipelineRunID, input.WorkflowNodeID)
	if err != nil {
		s.logger.Error("生成命令脚本流水线发布幂等标识失败", "operation", "pipeline_release_idempotency",
			"pipeline_run_id", input.PipelineRunID, "workflow_node_id", input.WorkflowNodeID, "err", err)
		return nil, err
	}
	now := time.Now().UTC()
	record := &model.DeploymentRecord{
		ID: uuid.NewString(), ProjectID: target.ProjectID, DepartmentID: target.DepartmentID, IdempotencyKey: &idempotencyKey,
		UsesDeliveryVariables: input.UsesDeliveryVariables, PipelineRunID: input.PipelineRunID, ApplicationID: strings.TrimSpace(input.ApplicationID), WorkflowNodeID: input.WorkflowNodeID,
		ArtifactID: input.ArtifactID, TargetID: target.ID, Operation: model.DeploymentRelease, Status: model.DeploymentQueued,
		Image:       input.Image,
		RequestedBy: actorID, CreatedAt: now, UpdatedAt: now,
		DeploymentPlanID: input.DeploymentPlanID, DeploymentPlanKind: input.PlanKind,
		CommandScript: input.Script, CommandDigest: input.ScriptDigest, CommandTimeout: input.TimeoutSeconds,
	}
	if input.ApprovedBy != "" {
		record.ApprovedBy, record.ApprovedAt = &input.ApprovedBy, &now
	}
	applyTargetSnapshot(record, target)
	record, created, err := s.createPipelineReleaseRecord(ctx, record)
	if err != nil {
		return record, err
	}
	if !created {
		return record, nil
	}
	environment := make(map[string]string, len(input.Environment)+1)
	for key, value := range input.Environment {
		environment[key] = value
	}
	environment["EDO_DEPLOYMENT_ID"] = record.ID
	executionErr := s.run(ctx, record.ID, "", &commandExecution{
		composeDockerSudo:       input.ComposeDockerSudo,
		managedWorkingDirectory: input.ManagedWorkingDirectory,
		environment:             environment, artifact: input.Artifact, artifactName: input.ArtifactName,
		artifactDigest: input.ArtifactDigest, stdout: input.Stdout, stderr: input.Stderr,
	})
	return s.loadPipelineReleaseResult(ctx, record, executionErr)
}

func (s *Service) loadPipelineReleaseResult(
	ctx context.Context,
	record *model.DeploymentRecord,
	executionErr error,
) (*model.DeploymentRecord, error) {
	if record == nil || record.ID == "" {
		if executionErr != nil {
			return record, executionErr
		}
		return nil, ErrDeploymentNotFound
	}
	loadContext := ctx
	cancel := func() {}
	if executionErr != nil {
		loadContext, cancel = context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	}
	defer cancel()
	if err := s.db.WithContext(loadContext).First(record, "uuid = ?", record.ID).Error; err != nil {
		if executionErr != nil {
			s.logger.Error("读取流水线发布失败结果失败", "operation", "pipeline_release_result_load",
				"deployment_id", record.ID, "err", err, "cause", executionErr)
			return record, executionErr
		}
		return nil, fmt.Errorf("读取流水线发布结果失败: %w", err)
	}
	return record, executionErr
}

func validExecutionTargetSnapshot(targetID string, target *model.DeploymentTarget) bool {
	if target == nil || strings.TrimSpace(targetID) == "" || target.ID != strings.TrimSpace(targetID) ||
		target.RolloutTimeout < 30 || target.RolloutTimeout > 3600 {
		return false
	}
	switch target.Platform {
	case model.DeploymentSSH:
		return target.HostID != ""
	case model.DeploymentDocker:
		return target.RuntimeID != "" && (strings.TrimSpace(target.WorkloadName) == "" || workloadNamePattern.MatchString(target.WorkloadName))
	case model.DeploymentKubernetes:
		return target.RuntimeID != "" && len(validation.IsDNS1123Label(target.Namespace)) == 0 &&
			len(validation.IsDNS1123Subdomain(target.WorkloadName)) == 0 &&
			len(validation.IsDNS1123Label(target.ContainerName)) == 0
	default:
		return false
	}
}

func pipelineReleaseIdempotencyKey(pipelineRunID, workflowNodeID string) (string, error) {
	pipelineRunID = strings.TrimSpace(pipelineRunID)
	workflowNodeID = strings.TrimSpace(workflowNodeID)
	if pipelineRunID == "" || workflowNodeID == "" || len(pipelineRunID) > 36 || len(workflowNodeID) > 64 ||
		strings.ContainsAny(pipelineRunID, "\r\n\x00") || strings.ContainsAny(workflowNodeID, "\r\n\x00") {
		return "", ErrPipelineReleaseIdentity
	}
	digest := sha256.Sum256([]byte(string(model.DeploymentRelease) + "\x00" + pipelineRunID + "\x00" + workflowNodeID))
	return fmt.Sprintf("%x", digest), nil
}

func (s *Service) createPipelineReleaseRecord(
	ctx context.Context,
	record *model.DeploymentRecord,
) (*model.DeploymentRecord, bool, error) {
	if record == nil || record.IdempotencyKey == nil || *record.IdempotencyKey == "" ||
		record.Operation != model.DeploymentRelease {
		s.logger.Error("创建流水线发布记录时幂等上下文无效", "operation", "pipeline_release_create", "err", ErrPipelineReleaseIdentity)
		return nil, false, ErrPipelineReleaseIdentity
	}
	var infrastructureConfig model.ProjectInfrastructureAuthorization
	neutral := database.WithDepartmentScope(ctx, database.DepartmentScope{AllDepartments: true})
	check := s.db.WithContext(neutral).Where("project_id = ?", record.ProjectID).Limit(1).Find(&infrastructureConfig)
	if check.Error != nil {
		s.logger.ErrorContext(ctx, "读取发布目标使用授权失败", "operation", "pipeline_release_infrastructure", "err", check.Error)
		return nil, false, infrastructure.ErrUnavailable
	}
	if check.RowsAffected > 0 {
		if _, err := s.executionAuthority(ctx, record); err != nil {
			return nil, false, err
		}
	}
	if err := s.db.WithContext(ctx).Create(record).Error; err == nil {
		return record, true, nil
	} else if !errors.Is(err, gorm.ErrDuplicatedKey) {
		s.logger.Error("创建流水线发布记录失败", "operation", "pipeline_release_create",
			"pipeline_run_id", record.PipelineRunID, "workflow_node_id", record.WorkflowNodeID, "err", err)
		return nil, false, fmt.Errorf("创建流水线发布记录失败: %w", err)
	}

	var existing model.DeploymentRecord
	if err := s.db.WithContext(ctx).Where("idempotency_key = ?", *record.IdempotencyKey).First(&existing).Error; err != nil {
		s.logger.Error("读取已存在的流水线发布记录失败", "operation", "pipeline_release_idempotency",
			"pipeline_run_id", record.PipelineRunID, "workflow_node_id", record.WorkflowNodeID, "err", err)
		return nil, false, fmt.Errorf("读取流水线发布记录失败: %w", err)
	}
	if !samePipelineReleaseSemantics(&existing, record) {
		s.logger.Error("同一流水线发布请求的配置不一致", "operation", "pipeline_release_idempotency",
			"pipeline_run_id", record.PipelineRunID, "workflow_node_id", record.WorkflowNodeID,
			"deployment_id", existing.ID, "err", ErrPipelineReleaseConflict)
		return &existing, false, ErrPipelineReleaseConflict
	}
	if existing.Status == model.DeploymentSucceeded {
		s.logger.Info("复用已成功的流水线发布记录", "operation", "pipeline_release_idempotency",
			"pipeline_run_id", existing.PipelineRunID, "workflow_node_id", existing.WorkflowNodeID,
			"deployment_id", existing.ID)
		return &existing, false, nil
	}

	conflict := ErrPipelineReleaseConflict
	if existing.Status == model.DeploymentQueued || existing.Status == model.DeploymentRunning {
		conflict = ErrPipelineReleaseRunning
	} else if existing.Status == model.DeploymentFailed {
		conflict = ErrPipelineReleaseFailed
	}
	s.logger.Error("拒绝重复执行流水线发布", "operation", "pipeline_release_idempotency",
		"pipeline_run_id", existing.PipelineRunID, "workflow_node_id", existing.WorkflowNodeID,
		"deployment_id", existing.ID, "deployment_status", existing.Status, "err", conflict)
	return &existing, false, conflict
}

func isRegistryDockerRelease(record *model.DeploymentRecord) bool {
	return record.Platform == model.DeploymentDocker && record.DeploymentPlanKind == model.DeploymentPlanDocker &&
		record.Operation == model.DeploymentRelease && immutableImageReference(record.Image) && !dockerengine.IsEDOLocalImage(record.Image)
}

// HasResolvedRegistryImageID 判断镜像 ID 是否是仓库发布成功后核验的运行结果，避免把它当作本地构建输入。
func HasResolvedRegistryImageID(record *model.DeploymentRecord) bool {
	return record != nil && record.Status == model.DeploymentSucceeded && dockerengine.IsValidImageID(record.ExpectedImageID) &&
		isRegistryDockerRelease(record)
}

func samePipelineReleaseSemantics(existing, requested *model.DeploymentRecord) bool {
	if existing == nil || requested == nil {
		return false
	}
	return existing.UsesDeliveryVariables == requested.UsesDeliveryVariables && existing.DepartmentID == requested.DepartmentID && existing.Operation == requested.Operation &&
		existing.PipelineRunID == requested.PipelineRunID && existing.WorkflowNodeID == requested.WorkflowNodeID &&
		existing.ArtifactID == requested.ArtifactID && existing.TargetID == requested.TargetID &&
		existing.TargetName == requested.TargetName && existing.Platform == requested.Platform &&
		existing.EnvironmentID == requested.EnvironmentID && existing.HostID == requested.HostID &&
		existing.RuntimeID == requested.RuntimeID && existing.WorkingDirectory == requested.WorkingDirectory &&
		existing.Namespace == requested.Namespace && existing.WorkloadName == requested.WorkloadName &&
		existing.ContainerName == requested.ContainerName && existing.RolloutTimeout == requested.RolloutTimeout &&
		existing.Image == requested.Image && existing.ImageDisplay == requested.ImageDisplay &&
		(existing.ExpectedImageID == requested.ExpectedImageID || requested.ExpectedImageID == "" && HasResolvedRegistryImageID(existing)) &&
		existing.DeploymentPlanID == requested.DeploymentPlanID && existing.DeploymentPlanKind == requested.DeploymentPlanKind &&
		existing.CommandScript == requested.CommandScript && existing.CommandDigest == requested.CommandDigest &&
		existing.CommandTimeout == requested.CommandTimeout && existing.ComposeYAML == requested.ComposeYAML &&
		existing.ComposeService == requested.ComposeService && existing.ComposeDigest == requested.ComposeDigest &&
		existing.ComposeTimeout == requested.ComposeTimeout && existing.DockerConfigDigest == requested.DockerConfigDigest &&
		reflect.DeepEqual(existing.DockerConfig, requested.DockerConfig)
}

func (s *Service) Rollback(ctx context.Context, sourceID, actorID string) (*model.DeploymentRecord, error) {
	return s.rollback(ctx, sourceID, actorID, nil)
}

func (s *Service) RollbackChecked(ctx context.Context, sourceID, actorID string, expected RollbackConfirmation) (*model.DeploymentRecord, error) {
	return s.rollback(ctx, sourceID, actorID, &expected)
}

func (s *Service) rollback(ctx context.Context, sourceID, actorID string, expected *RollbackConfirmation) (*model.DeploymentRecord, error) {
	if err := s.requireExecutionContext(ctx, sourceID); err != nil {
		return nil, err
	}
	stored, err := s.rollbackSource(ctx, sourceID)
	if err != nil {
		return nil, err
	}
	source := *stored
	stack := source.DeploymentPlanKind == model.DeploymentPlanComposeStack && source.Platform == model.DeploymentSSH
	if !stack && (source.Platform == model.DeploymentSSH ||
		(source.Status != model.DeploymentSucceeded && !(source.Platform == model.DeploymentKubernetes && source.Status == model.DeploymentFailed)) || source.PreviousImage == "") {
		return nil, ErrRollbackUnavailable
	}
	authorizationRecord := source
	authorizationRecord.Operation, authorizationRecord.RequestedBy = model.DeploymentRollback, actorID
	if err := s.requireExecutionPermission(ctx, &authorizationRecord); err != nil {
		return nil, err
	}
	if stack {
		return s.requestStackRollback(ctx, &source, actorID, expected)
	}
	image := strings.TrimSpace(source.PreviousImage)
	expectedImageID := ""
	switch source.Platform {
	case model.DeploymentDocker:
		compose := source.DeploymentPlanKind == model.DeploymentPlanCompose
		if compose && (!composeRollbackSnapshot(&source) || expected == nil) {
			s.logger.WarnContext(ctx, "缺少 Compose 回退快照或确认信息", "operation", "compose_rollback_confirm", "deployment_id", source.ID, "err", ErrRollbackUnavailable)
			return nil, ErrRollbackUnavailable
		}
		if !compose && !dockerengine.IsValidImageID(source.PreviousImageID) {
			return nil, ErrRollbackUnavailable
		}
		if expected != nil && !rollbackConfirmationMatches(&source, expected) {
			return nil, ErrRollbackTargetChanged
		}
		legacyKey, _ := rollbackIdempotencyKey(source.ID, 1)
		latest, findErr := findLatestRollbackAttempt(s.db.WithContext(ctx), source.ID, legacyKey)
		if findErr != nil {
			return nil, s.rollbackValidationError(&source, "deployment_docker_rollback_existing", findErr)
		}
		if latest != nil && latest.Status != model.DeploymentFailed {
			if compose {
				if !composeRollbackMatches(&source, latest) {
					s.logger.WarnContext(ctx, "既有 Compose 回退记录与来源不一致", "operation", "compose_rollback_existing", "deployment_id", source.ID, "err", ErrRollbackTargetChanged)
					return nil, ErrRollbackTargetChanged
				}
				return latest, nil
			}
			if latest.ApplicationID != source.ApplicationID || latest.PipelineRunID != source.PipelineRunID ||
				latest.ProjectID != source.ProjectID || latest.DepartmentID != source.DepartmentID || latest.ExpectedImageID != source.PreviousImageID ||
				latest.TargetID != source.TargetID || latest.RuntimeID != source.RuntimeID || latest.WorkloadName != source.WorkloadName {
				s.logger.Warn("既有 Docker 回退记录与来源归属不一致", "operation", "deployment_docker_rollback_existing_identity", "source_deployment_id", source.ID, "rollback_deployment_id", latest.ID)
				return nil, ErrRollbackTargetChanged
			}
			return latest, nil
		}
		reason, validationErr := s.validateDockerRollback(ctx, &source, true)
		if validationErr != nil {
			return nil, validationErr
		}
		if reason != "" {
			s.logger.Warn("拒绝不安全的 Docker 镜像回退", "operation", "deployment_docker_rollback_validate", "deployment_id", source.ID, "reason", reason)
			return nil, ErrRollbackTargetChanged
		}
		if compose {
			if dockerengine.IsValidImageID(image) {
				expectedImageID = image
			}
			break
		}
		// Docker 回滚直接按上一容器实际使用的 Image ID 执行；标签只用于历史展示，
		// 不能再次成为回滚时的可变解析入口。
		image = source.PreviousImageID
		expectedImageID = source.PreviousImageID
	case model.DeploymentKubernetes:
		var err error
		image, err = validateImage(image, true)
		if err != nil {
			return nil, ErrRollbackUnavailable
		}
		if !rollbackConfirmationMatches(&source, expected) {
			return nil, ErrRollbackTargetChanged
		}
		legacyKey, _ := rollbackIdempotencyKey(source.ID, 1)
		latest, err := findLatestRollbackAttempt(s.db.WithContext(ctx), source.ID, legacyKey)
		if err != nil {
			return nil, s.rollbackValidationError(&source, "deployment_rollback_existing", err)
		}
		if latest != nil && latest.Status != model.DeploymentFailed {
			if latest.ApplicationID != source.ApplicationID || latest.PipelineRunID != source.PipelineRunID ||
				latest.ProjectID != source.ProjectID || latest.DepartmentID != source.DepartmentID ||
				latest.Image != image || latest.KubernetesUID != source.KubernetesUID || latest.TargetID != source.TargetID {
				s.logger.Warn("既有回退记录与来源归属不一致", "operation", "deployment_rollback_existing_identity", "source_deployment_id", source.ID, "rollback_deployment_id", latest.ID)
				return nil, ErrRollbackTargetChanged
			}
			return latest, nil
		}
		reason, err := s.validateKubernetesRollback(ctx, &source)
		if err != nil {
			return nil, err
		}
		if reason != "" {
			s.logger.Warn("拒绝不安全的 Kubernetes 镜像回退", "operation", "deployment_rollback_validate", "deployment_id", source.ID, "reason", reason)
			return nil, ErrRollbackTargetChanged
		}
	default:
		return nil, ErrRollbackUnavailable
	}
	now := time.Now().UTC()
	prototype := &model.DeploymentRecord{
		ProjectID: source.ProjectID, DepartmentID: source.DepartmentID,
		UsesDeliveryVariables: source.UsesDeliveryVariables, ApplicationID: source.ApplicationID, PipelineRunID: source.PipelineRunID, WorkflowNodeID: source.WorkflowNodeID,
		KubernetesUID: source.KubernetesUID,
		TargetID:      source.TargetID, Operation: model.DeploymentRollback,
		Image: image, ExpectedImageID: expectedImageID, Status: model.DeploymentQueued,
		DeploymentPlanID: source.DeploymentPlanID, DeploymentPlanKind: source.DeploymentPlanKind,
		DockerConfig: source.DockerConfig, DockerConfigDigest: source.DockerConfigDigest,
		RequestedBy: actorID, ApprovedBy: &actorID, ApprovedAt: &now,
		CreatedAt: now, UpdatedAt: now,
	}
	if source.DeploymentPlanKind == model.DeploymentPlanCompose {
		prototype.ComposeService, prototype.ComposeYAML = source.ComposeService, source.ComposeYAML
		prototype.ComposeTimeout, prototype.ComposeDigest = source.ComposeTimeout, source.ComposeDigest
	}
	if source.Platform == model.DeploymentKubernetes || source.DeploymentPlanKind == model.DeploymentPlanCompose {
		prototype.ArtifactID, err = s.rollbackArtifactID(ctx, &source, image)
		if err != nil {
			return nil, err
		}
	}
	copyTargetSnapshot(prototype, &source)

	record, created, err := s.createRollbackAttempt(ctx, &source, prototype)
	if err != nil {
		s.logger.Error("创建回滚任务失败", "operation", "deployment_rollback_create", "source_deployment_id", source.ID, "err", err)
		return nil, fmt.Errorf("创建回滚任务失败: %w", err)
	}
	if !created {
		s.logger.Info("复用已有的回滚任务", "operation", "deployment_rollback_idempotency",
			"source_deployment_id", source.ID, "deployment_id", record.ID,
			"rollback_attempt", record.RollbackAttempt, "deployment_status", record.Status)
	}
	return record, nil
}

func (s *Service) createRollbackAttempt(
	ctx context.Context,
	source *model.DeploymentRecord,
	prototype *model.DeploymentRecord,
) (*model.DeploymentRecord, bool, error) {
	if source == nil || prototype == nil {
		return nil, false, ErrInvalidDeploymentState
	}
	legacyKey, err := rollbackIdempotencyKey(source.ID, 1)
	if err != nil {
		return nil, false, err
	}
	var selected *model.DeploymentRecord
	created := false
	if err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		// 读取最近尝试前锁定来源行，幂等键唯一索引继续提供并发保护。
		if err := tx.Model(&model.DeploymentRecord{}).Where("uuid = ?", source.ID).
			UpdateColumn("updated_at", gorm.Expr("updated_at")).Error; err != nil {
			return fmt.Errorf("锁定回滚来源发布记录失败: %w", err)
		}
		latest, err := findLatestRollbackAttempt(tx, source.ID, legacyKey)
		if err != nil {
			return err
		}
		attempt := 1
		if latest != nil {
			if latest.RollbackAttempt < 1 {
				return fmt.Errorf("回滚尝试次数无效: deployment_id=%s", latest.ID)
			}
			if latest.Status != model.DeploymentFailed {
				selected = latest
				return nil
			}
			attempt = latest.RollbackAttempt + 1
			if attempt <= latest.RollbackAttempt {
				return fmt.Errorf("回滚尝试次数溢出: deployment_id=%s", latest.ID)
			}
		}
		idempotencyKey, err := rollbackIdempotencyKey(source.ID, attempt)
		if err != nil {
			return err
		}
		record := *prototype
		record.ID = uuid.NewString()
		record.RowID = 0
		record.IdempotencyKey = &idempotencyKey
		record.RollbackSourceID = source.ID
		record.RollbackAttempt = attempt
		result := tx.Clauses(clause.OnConflict{
			Columns:   []clause.Column{{Name: "idempotency_key"}},
			DoNothing: true,
		}).Create(&record)
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected == 0 {
			var existing model.DeploymentRecord
			if err := tx.Where("idempotency_key = ?", idempotencyKey).First(&existing).Error; err != nil {
				return fmt.Errorf("读取并发创建的回滚任务失败: %w", err)
			}
			if existing.Operation != model.DeploymentRollback || existing.RollbackSourceID != source.ID ||
				existing.RollbackAttempt != attempt {
				return fmt.Errorf("同一回滚请求的配置不一致: deployment_id=%s", existing.ID)
			}
			selected = &existing
			return nil
		}
		created = true
		selected = &record
		return s.enqueue(ctx, tx, &record, "rollback.runtime")
	}); err != nil {
		return nil, false, err
	}
	if selected == nil {
		return nil, false, errors.New("回滚任务状态异常")
	}
	return selected, created, nil
}

func findLatestRollbackAttempt(tx *gorm.DB, sourceID, legacyKey string) (*model.DeploymentRecord, error) {
	var latest model.DeploymentRecord
	err := tx.Where("rollback_source_id = ? AND operation = ?", sourceID, model.DeploymentRollback).
		Order("rollback_attempt DESC").First(&latest).Error
	if err == nil {
		return &latest, nil
	}
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, fmt.Errorf("查询最近一次回滚任务失败: %w", err)
	}

	// 202607300051 之前的回滚只保存了来源发布的哈希幂等键。该键能够精确
	// 定位第 1 次尝试，惰性补齐关联可保留历史记录，并允许失败后创建第 2 次尝试。
	var legacy model.DeploymentRecord
	err = tx.Where("idempotency_key = ? AND operation = ?", legacyKey, model.DeploymentRollback).First(&legacy).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("查询历史回滚任务失败: %w", err)
	}
	if legacy.RollbackSourceID == "" && legacy.RollbackAttempt == 0 {
		result := tx.Model(&model.DeploymentRecord{}).
			Where("uuid = ? AND rollback_source_id = ? AND rollback_attempt = ?", legacy.ID, "", 0).
			Updates(map[string]any{"rollback_source_id": sourceID, "rollback_attempt": 1})
		if result.Error != nil {
			return nil, fmt.Errorf("补齐历史回滚任务关联失败: %w", result.Error)
		}
		legacy.RollbackSourceID = sourceID
		legacy.RollbackAttempt = 1
	}
	if legacy.RollbackSourceID != sourceID || legacy.RollbackAttempt != 1 {
		return nil, fmt.Errorf("历史回滚请求的配置不一致: deployment_id=%s", legacy.ID)
	}
	return &legacy, nil
}

func rollbackIdempotencyKey(sourceID string, attempt int) (string, error) {
	sourceID = strings.TrimSpace(sourceID)
	if sourceID == "" || len(sourceID) > 36 || strings.ContainsAny(sourceID, "\r\n\x00") {
		return "", ErrDeploymentNotFound
	}
	if attempt < 1 {
		return "", ErrInvalidDeploymentState
	}
	seed := string(model.DeploymentRollback) + "\x00" + sourceID
	// 第 1 次尝试保持旧算法，确保升级后仍能识别并复用既有回滚记录。
	if attempt > 1 {
		seed += "\x00" + strconv.Itoa(attempt)
	}
	digest := sha256.Sum256([]byte(seed))
	return fmt.Sprintf("%x", digest), nil
}

func (s *Service) Run(ctx context.Context, deploymentID string) error {
	return s.run(ctx, deploymentID, "", nil)
}

func (s *Service) run(ctx context.Context, deploymentID, expectedImageID string, command *commandExecution) error {
	if err := s.requireExecutionContext(ctx, deploymentID); err != nil {
		return err
	}
	var record model.DeploymentRecord
	if err := s.db.WithContext(ctx).First(&record, "uuid = ?", deploymentID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return ErrDeploymentNotFound
		}
		return fmt.Errorf("读取待执行发布记录失败: %w", err)
	}
	if err := s.requireExecutionScope(ctx, &record); err != nil {
		return err
	}
	// 成功任务的重投只确认已完成结果，撤权不能把既有成功任务改为失败。
	if record.Status == model.DeploymentSucceeded {
		return nil
	}
	if record.Status != model.DeploymentQueued {
		return ErrInvalidDeploymentState
	}
	defer s.realtime.Changed(ctx, "deployments", record.ID)
	actorID, err := s.executionAuthority(ctx, &record)
	if err != nil {
		return s.failExecutionAuthorization(ctx, &record, err)
	}
	scope, _ := database.DepartmentScopeFromContext(ctx)
	scope.UserID = actorID
	ctx = database.WithDeploymentInfrastructure(database.WithDepartmentScope(ctx, scope))
	ctx, err = deploymentRequesterContext(ctx, record)
	if err != nil {
		return err
	}
	lock, err := s.acquireTargetLock(ctx, &record)
	if err != nil {
		internalErr := fmt.Errorf("获取发布环境并发锁失败: %w", err)
		s.logger.Error("获取发布环境并发锁失败", "operation", "deployment_lock", "deployment_id", deploymentID, "target_id", record.TargetID, "err", err)
		return s.markFailed(ctx, deploymentID, "deployment_lock_failed", "等待部署运行环境可用失败，请稍后重试", internalErr, "", nil)
	}
	if lock != nil {
		// 锁 TTL 只覆盖首次估算；文件传输与命令执行可能合计超过它，因此在执行期间周期续期。
		stopRenewal := s.renewTargetLock(ctx, lock, deploymentID, record.TargetID)
		defer func() {
			stopRenewal()
			releaseCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
			defer cancel()
			if err := lock.Release(releaseCtx); err != nil && !errors.Is(err, redislock.ErrLockNotHeld) {
				s.logger.Error("释放发布环境并发锁失败", "operation", "deployment_unlock", "deployment_id", deploymentID, "target_id", record.TargetID, "err", err)
			}
		}()
	}

	now := time.Now().UTC()
	result := s.db.WithContext(ctx).Model(&model.DeploymentRecord{}).
		Where("uuid = ? AND status = ?", deploymentID, model.DeploymentQueued).
		Updates(map[string]any{"status": model.DeploymentRunning, "started_at": now, "updated_at": now})
	if result.Error != nil {
		return fmt.Errorf("领取发布任务失败: %w", result.Error)
	}
	if result.RowsAffected != 1 {
		var existing model.DeploymentRecord
		if err := s.db.WithContext(ctx).First(&existing, "uuid = ?", deploymentID).Error; err != nil {
			return ErrDeploymentNotFound
		}
		if existing.Status == model.DeploymentSucceeded {
			return nil
		}
		return ErrInvalidDeploymentState
	}

	if err := s.db.WithContext(ctx).First(&record, "uuid = ?", deploymentID).Error; err != nil {
		return s.markFailed(ctx, deploymentID, "deployment_record_missing", "发布记录读取失败", err, "", nil)
	}
	if record.UsesDeliveryVariables && (releaseEnvironment(ctx) == nil || record.Operation == model.DeploymentRollback && record.DeploymentPlanKind == model.DeploymentPlanComposeStack) {
		values, files, resolveErr := s.resolveRecordVariableSet(ctx, &record)
		if resolveErr != nil {
			s.logger.Error("恢复发布变量失败", "operation", "deployment_variables_resolve", "deployment_id", record.ID, "err", resolveErr)
			return s.markFailed(ctx, record.ID, "deployment_variables_unavailable", "发布变量已撤销或授权失效，请检查原运行", resolveErr, "", nil)
		}
		ctx = WithReleaseEnvironment(ctx, values)
		ctx = WithReleaseEnvFiles(ctx, files)
	}
	configuration := releaseConfiguration(ctx)
	if record.UsesDeliveryVariables && configuration == nil {
		var configErr error
		configuration, configErr = s.ResolveDeploymentConfiguration(ctx, &record, false)
		if configErr != nil {
			return s.markFailed(ctx, record.ID, "configuration_unavailable", "部署配置不可用，请检查原运行", configErr, "", nil)
		}
	}
	if configuration != nil {
		if err := s.requireExecutionPermission(ctx, &record); err != nil {
			return s.failExecutionAuthorization(ctx, &record, err)
		}
		if record.Platform == model.DeploymentDocker && record.CommandScript == "" {
			if err := s.docker.WriteConfigurationFiles(ctx, record.RuntimeID, configuration.Directory, configuration.Files); err != nil {
				return s.markFailed(ctx, record.ID, "configuration_write_failed", "生成部署配置文件失败", err, "", nil)
			}
			values := releaseEnvironment(ctx)
			if values == nil {
				values = map[string]string{}
			}
			for key, value := range configuration.Values {
				values[key] = value
			}
			ctx = WithReleaseEnvironment(ctx, values)
			ctx = dockerengine.WithConfigurationRevision(ctx, configfile.RevisionDigest(configuration.Bindings))
		}
	}
	if files, _ := ctx.Value(preparedFilesKey{}).([]sshdeploy.FileInput); len(files) > 0 {
		if err := s.requireExecutionPermission(ctx, &record); err != nil {
			return s.failExecutionAuthorization(ctx, &record, err)
		}
		if s.ssh == nil {
			return s.markFailed(ctx, record.ID, "input_transport_unavailable", "部署文件传输服务不可用", ErrInvalidTarget, "", nil)
		}
		_, prepareErr := s.ssh.RunHostDeploymentScript(ctx, sshdeploy.Input{
			HostID: record.HostID, EnvironmentID: record.EnvironmentID, WorkingDirectory: record.WorkingDirectory,
			ManagedWorkingDirectory: command != nil && command.managedWorkingDirectory,
			Script:                  ":", Timeout: time.Duration(record.RolloutTimeout) * time.Second, Files: files,
		})
		if prepareErr != nil {
			return s.markFailed(ctx, record.ID, "deployment_input_transfer_failed", "下载部署文件失败，请检查文件来源和目标主机", prepareErr, "", nil)
		}
	}
	expectedImageID = strings.TrimSpace(expectedImageID)
	if record.ExpectedImageID != "" {
		if expectedImageID != "" && expectedImageID != record.ExpectedImageID {
			internalErr := errors.New("执行请求中的镜像身份与发布记录不一致")
			s.logger.Error("拒绝使用不一致的镜像身份执行发布", "operation", "deployment_image_identity",
				"deployment_id", deploymentID, "target_id", record.TargetID, "err", internalErr)
			return s.markFailed(ctx, deploymentID, "deployment_image_identity_mismatch", "待发布镜像身份校验失败", internalErr, "", nil)
		}
		expectedImageID = record.ExpectedImageID
	}
	if record.Operation == model.DeploymentRollback {
		validRollbackIdentity := (record.Platform == model.DeploymentSSH && record.DeploymentPlanKind == model.DeploymentPlanComposeStack && record.RollbackSourceID != "" && validStackHash(record.ComposeDigest)) || (record.Platform == model.DeploymentDocker && (dockerengine.IsValidImageID(expectedImageID) ||
			(record.DeploymentPlanKind == model.DeploymentPlanCompose && expectedImageID == "" && immutableImageReference(record.Image)))) ||
			(record.Platform == model.DeploymentKubernetes && expectedImageID == "" && immutableImageReference(record.Image))
		if !validRollbackIdentity {
			internalErr := errors.New("回滚记录缺少不可变镜像身份")
			s.logger.Error("拒绝执行无法验证镜像身份的回滚", "operation", "deployment_rollback_identity",
				"deployment_id", deploymentID, "target_id", record.TargetID, "err", internalErr)
			return s.markFailed(ctx, deploymentID, "rollback_image_identity_missing", "回滚镜像身份不可验证", internalErr, "", nil)
		}
	}
	timeout := time.Duration(record.RolloutTimeout) * time.Second
	var previousImage string
	var previousImageID string
	var warning error
	var commandExitCode *int
	switch {
	case record.Operation == model.DeploymentRollback && record.DeploymentPlanKind == model.DeploymentPlanComposeStack:
		commandExitCode, err = s.executeStackRollback(ctx, &record)
	case record.CommandScript != "":
		commandTimeout, validTimeout := effectiveSSHTimeout(&record)
		if command == nil || s.ssh == nil || record.CommandScript == "" || !validTimeout {
			err = ErrInvalidTarget
			break
		}
		if err := s.requireExecutionPermission(ctx, &record); err != nil {
			return s.failExecutionAuthorization(ctx, &record, err)
		}
		for name, content := range releaseEnvFiles(ctx) {
			if command.environment == nil {
				command.environment = map[string]string{}
			}
			command.environment[envtext.TransportKey(name)] = content
		}
		if configuration != nil {
			if command.environment == nil {
				command.environment = map[string]string{}
			}
			for name, content := range configuration.Files {
				command.environment[configfile.TransportKey(name)] = content
			}
			command.environment["EDO_CONFIGURATION_REVISION"] = configfile.RevisionDigest(configuration.Bindings)
		}
		result, commandErr := s.ssh.RunHostDeploymentScript(ctx, sshdeploy.Input{
			HostID: record.HostID, EnvironmentID: record.EnvironmentID,
			ComposeDockerSudo:       command.composeDockerSudo,
			ManagedWorkingDirectory: command.managedWorkingDirectory,
			WorkingDirectory:        record.WorkingDirectory, Script: record.CommandScript,
			Timeout: commandTimeout, Environment: command.environment,
			Artifact: command.artifact, ArtifactName: command.artifactName, ArtifactDigest: command.artifactDigest,
			Stdout: command.stdout, Stderr: command.stderr,
		})
		if result.ExitCode >= 0 {
			commandExitCode = &result.ExitCode
		}
		err = commandErr
	case record.Platform == model.DeploymentDocker:
		if record.DeploymentPlanKind == model.DeploymentPlanCompose {
			composeTimeout, validTimeout := effectiveComposeTimeout(&record)
			expectedDigest := model.DeploymentPlanComposeExecutionDigest(record.ComposeYAML, record.ComposeService, record.ComposeTimeout)
			if !validTimeout || record.ComposeDigest == "" || record.ComposeDigest != expectedDigest || s.docker == nil {
				err = ErrInvalidTarget
				break
			}
			if err := s.requireExecutionPermission(ctx, &record); err != nil {
				return s.failExecutionAuthorization(ctx, &record, err)
			}
			var source *dockerengine.ComposeRollbackSource
			if record.Operation == model.DeploymentRollback {
				source, err = s.composeRollbackExecutionSource(ctx, &record)
				if err != nil {
					break
				}
			}
			previousImage, err = s.docker.DeployCompose(ctx, dockerengine.ComposeDeployInput{
				RollbackSource: source,
				EndpointID:     record.RuntimeID, TargetID: record.TargetID,
				ServiceName: record.ComposeService, YAML: record.ComposeYAML,
				Image: record.Image, ExpectedImageID: expectedImageID,
				DeploymentID: record.ID, Timeout: composeTimeout,
				RegistryAuth: executionRegistryAuth(command),
				Environment:  releaseEnvironment(ctx),
				EnvFiles:     releaseEnvFiles(ctx),
				Stdout:       executionOutput(command, true), Stderr: executionOutput(command, false),
			})
		} else {
			var rollbackIdentity *dockerengine.ContainerRollbackIdentity
			if record.Operation == model.DeploymentRollback {
				identity, identityErr := s.dockerRollbackExecutionIdentity(ctx, &record)
				if identityErr != nil {
					err = identityErr
					break
				}
				rollbackIdentity = &identity
			}
			dockerConfig, configErr := dockerengine.NormalizeContainerConfig(record.DockerConfig)
			if record.DeploymentPlanKind == model.DeploymentPlanDocker &&
				(configErr != nil || record.DockerConfigDigest == "" || record.DockerConfigDigest != model.DockerContainerConfigDigest(dockerConfig)) {
				err = ErrInvalidTarget
				break
			}
			if configErr != nil {
				err = ErrInvalidTarget
				break
			}
			if values := releaseEnvironment(ctx); len(values) > 0 {
				if dockerConfig.EnvironmentVariables == nil {
					dockerConfig.EnvironmentVariables = map[string]string{}
				}
				for key, value := range values {
					dockerConfig.EnvironmentVariables[key] = value
				}
			}
			if err := s.requireExecutionPermission(ctx, &record); err != nil {
				return s.failExecutionAuthorization(ctx, &record, err)
			}
			ctx = dockerengine.WithContainerDeployment(ctx, &record)
			if expectedImageID == "" {
				previous, deployWarning, deployErr := s.docker.DeployContainer(
					ctx, record.RuntimeID, record.TargetID, record.WorkloadName, record.Image, record.ImageDisplay,
					record.ID, timeout, dockerConfig,
					executionRegistryAuth(command), executionOutput(command, true), executionOutput(command, false),
				)
				previousImage, previousImageID, warning, err = previous.PreviousReference, previous.PreviousID, deployWarning, deployErr
				if deployErr == nil && isRegistryDockerRelease(&record) {
					record.ExpectedImageID = previous.CurrentID
				}
			} else if rollbackIdentity != nil {
				previous, deployWarning, deployErr := s.docker.DeployPreparedContainerIfCurrent(
					ctx, record.RuntimeID, record.TargetID, record.WorkloadName, record.Image, record.ImageDisplay,
					expectedImageID, record.ID, timeout, dockerConfig, *rollbackIdentity,
					executionRegistryAuth(command), executionOutput(command, true), executionOutput(command, false),
				)
				previousImage, previousImageID, warning, err = previous.PreviousReference, previous.PreviousID, deployWarning, deployErr
			} else {
				previous, deployWarning, deployErr := s.docker.DeployPreparedContainer(
					ctx, record.RuntimeID, record.TargetID, record.WorkloadName, record.Image, record.ImageDisplay,
					expectedImageID, record.ID, timeout, dockerConfig,
					executionRegistryAuth(command), executionOutput(command, true), executionOutput(command, false),
				)
				previousImage, previousImageID, warning, err = previous.PreviousReference, previous.PreviousID, deployWarning, deployErr
			}
		}
	case record.Platform == model.DeploymentKubernetes:
		cfg, configErr := s.kubernetesTemplateSnapshot(ctx, &record)
		if configErr != nil {
			err = configErr
			break
		}
		if cfg != nil {
			if values := releaseEnvironment(ctx); values != nil {
				ctx = kube.WithReleaseVariables(ctx, values)
			}
			if err = s.requireExecutionPermission(ctx, &record); err != nil {
				return s.failExecutionAuthorization(ctx, &record, err)
			}
			previousImage, err = s.runKubernetesTemplate(ctx, &record, cfg, command)
			break
		}
		var identity kube.DeploymentImageIdentity
		identity, err = s.kubernetesExecutionIdentity(ctx, &record)
		if err != nil {
			break
		}
		if values := releaseEnvironment(ctx); values != nil {
			ctx = kube.WithReleaseVariables(ctx, values)
		}
		if err := s.requireExecutionPermission(ctx, &record); err != nil {
			return s.failExecutionAuthorization(ctx, &record, err)
		}
		previousImage, err = s.kube.DeployImageIfCurrent(
			ctx, record.RuntimeID, record.Namespace, record.WorkloadName,
			record.ContainerName, record.Image, record.ID, timeout, identity,
		)
	default:
		err = ErrInvalidTarget
	}
	if err != nil {
		message := "发布执行失败，需人工确认目标状态"
		code := "deployment_execution_failed"
		if record.Operation == model.DeploymentRollback && record.DeploymentPlanKind == model.DeploymentPlanComposeStack {
			code, message = stackRollbackFailureDetails(err, commandExitCode)
			s.logger.ErrorContext(ctx, "Compose 项目回退失败", "operation", "compose_stack_rollback_execute", "deployment_id", record.ID, "host_id", record.HostID, "err", err)
		} else if record.CommandScript != "" {
			code, message = sshCommandFailureDetails(&record, err, commandExitCode)
			s.logger.ErrorContext(ctx, message, "operation", "command_deployment_execute", "deployment_id", deploymentID,
				"target_id", record.TargetID, "host_id", record.HostID, "exit_code", commandExitCode, "err", err)
		} else if record.DeploymentPlanKind == model.DeploymentPlanCompose {
			code, message = dockerComposeFailureDetails(err)
			s.logger.Error("Docker Compose 部署失败", "operation", "compose_deployment_execute", "deployment_id", deploymentID,
				"target_id", record.TargetID, "runtime_id", record.RuntimeID, "service", record.ComposeService, "err", err)
		} else if record.Platform == model.DeploymentDocker {
			code, message = dockerContainerFailureDetails(err)
			s.logger.Error("Docker 容器部署失败", "operation", "docker_container_deployment_execute",
				"deployment_id", deploymentID, "target_id", record.TargetID, "runtime_id", record.RuntimeID,
				"container_name", record.WorkloadName, "err", err)
		} else if record.Platform == model.DeploymentKubernetes {
			code, message = kubernetesFailureDetails(err)
			s.logger.Error("Kubernetes 部署失败", "operation", "kubernetes_deployment_execute",
				"deployment_id", deploymentID, "target_id", record.TargetID, "cluster_id", record.RuntimeID,
				"namespace", record.Namespace, "workload_name", record.WorkloadName, "err", err)
		}
		return s.markFailed(ctx, deploymentID, code, message, err, previousImage, commandExitCode)
	}
	warningMessage := ""
	if warning != nil {
		warningMessage = "发布已完成，但旧资源自动清理失败，请人工检查"
		s.logger.Warn("发布成功后清理旧资源失败", "operation", "deployment_post_cleanup", "deployment_id", deploymentID, "target_id", record.TargetID, "err", warning)
	}
	if previousImageID != "" && !dockerengine.IsValidImageID(previousImageID) {
		s.logger.Warn("旧 Docker 镜像身份无效，后续将不允许自动回滚", "operation", "deployment_previous_image_identity",
			"deployment_id", deploymentID, "target_id", record.TargetID)
		previousImageID = ""
	}
	if record.Operation == model.DeploymentRelease && record.DeploymentPlanKind == model.DeploymentPlanComposeStack && record.Platform == model.DeploymentSSH {
		s.recordStackRelease(ctx, &record)
	}
	finishedAt := time.Now().UTC()
	if err := s.db.WithContext(ctx).Model(&model.DeploymentRecord{}).Where("uuid = ?", deploymentID).
		Updates(map[string]any{
			"status": model.DeploymentSucceeded, "expected_image_id": record.ExpectedImageID,
			"compose_rollback_snapshot": record.ComposeRollbackSnapshot,
			"previous_image":            previousImage, "previous_image_id": previousImageID,
			"finished_at": finishedAt, "updated_at": finishedAt,
			"error_code": "", "error_message": "", "warning_message": warningMessage,
			"command_exit_code": commandExitCode,
		}).Error; err != nil {
		return fmt.Errorf("记录发布成功状态失败: %w", err)
	}
	return nil
}

func dockerContainerFailureDetails(err error) (string, string) {
	switch {
	case errors.Is(err, dockerengine.ErrContainerRollbackFailed):
		return "docker_container_rollback_failed", "Docker 容器发布失败：新容器未就绪且旧容器恢复失败，请立即检查目标容器"
	case errors.Is(err, dockerengine.ErrContainerStopTimeout):
		return "docker_previous_container_stop_timeout", "Docker 容器发布失败：停止旧容器超时，未继续替换容器"
	case errors.Is(err, dockerengine.ErrContainerStopFailed):
		return "docker_previous_container_stop_failed", "Docker 容器发布失败：无法停止旧容器，未继续替换容器"
	case errors.Is(err, dockerengine.ErrContainerPortAllocated):
		return "docker_container_port_allocated", "Docker 容器启动失败：主机端口已被占用，请修改部署方案的端口映射后重试"
	case errors.Is(err, dockerengine.ErrContainerRuntimeUnavailable), errors.Is(err, dockerengine.ErrEndpointNotFound), errors.Is(err, dockerengine.ErrSSHUnreachable):
		return "docker_runtime_unavailable", "Docker 容器部署失败：无法连接目标 Docker 运行时，请检查主机连接和 Docker 服务状态"
	case errors.Is(err, dockerengine.ErrSSHDockerDenied):
		return "docker_runtime_permission_denied", "Docker 容器部署失败：目标主机拒绝 Docker 操作，请检查 Docker 或 sudo 权限"
	case errors.Is(err, dockerengine.ErrContainerImageUnavailable):
		return "docker_image_unavailable", "Docker 容器部署失败：目标主机无法读取待发布镜像，请检查镜像传输或仓库访问"
	case errors.Is(err, dockerengine.ErrContainerImageMismatch):
		return "docker_image_mismatch", "Docker 容器部署失败：目标主机镜像与流水线固定制品不一致"
	case errors.Is(err, dockerengine.ErrContainerOwnershipConflict):
		return "docker_container_name_conflict", "Docker 容器部署失败：同名容器不属于当前部署目标，请修改容器名称或清理冲突资源"
	case errors.Is(err, dockerengine.ErrContainerVolumeFailed):
		return "docker_volume_prepare_failed", "Docker 容器部署失败：无法准备 EDO 管理的命名卷，请检查目标 Docker 存储状态"
	case errors.Is(err, dockerengine.ErrContainerCreateFailed):
		return "docker_container_create_failed", "Docker 容器部署失败：目标 Docker 未能创建容器，请检查容器配置和目标主机资源"
	case errors.Is(err, dockerengine.ErrContainerStartFailed):
		return "docker_container_start_failed", "Docker 容器启动失败：目标 Docker 拒绝启动请求，请检查端口、网络和运行配置"
	case errors.Is(err, dockerengine.ErrContainerCommandFailed):
		return "docker_command_failed", "Docker 容器部署失败：自定义 Docker 部署命令执行失败，请查看部署控制台输出"
	case errors.Is(err, dockerengine.ErrContainerUpdateCommandFailed):
		return "docker_update_command_failed", "自定义更新命令执行失败，未继续部署，请查看命令输出"
	case errors.Is(err, dockerengine.ErrContainerInspectFailed):
		return "docker_container_inspect_failed", "Docker 容器部署失败：无法读取目标容器状态，请检查 Docker 服务和目标主机连接"
	case errors.Is(err, dockerengine.ErrContainerReplaceFailed):
		return "docker_container_replace_failed", "Docker 容器部署失败：无法安全替换旧容器，已停止继续发布"
	case errors.Is(err, dockerengine.ErrContainerVerificationFailed):
		return "docker_container_verification_failed", "Docker 容器部署失败：部署命令执行后没有生成可验证的目标容器"
	case errors.Is(err, dockerengine.ErrContainerRestarted):
		return "docker_container_restarted", "Docker 容器启动失败：容器启动后退出并进入重启，请查看容器日志"
	case errors.Is(err, dockerengine.ErrContainerNotRunning):
		return "docker_container_not_running", "Docker 容器启动失败：容器未保持运行，请查看容器日志"
	case errors.Is(err, dockerengine.ErrContainerUnhealthy):
		return "docker_container_unhealthy", "Docker 容器启动失败：健康检查未通过，请查看容器日志"
	case errors.Is(err, dockerengine.ErrContainerReadinessTimeout):
		return "docker_container_readiness_timeout", "Docker 容器启动超时：未在规定时间内就绪，请查看容器日志"
	case errors.Is(err, ErrInvalidTarget), errors.Is(err, dockerengine.ErrContainerConfigInvalid), errors.Is(err, dockerengine.ErrInvalidContainerConfig):
		return "docker_deployment_config_invalid", "Docker 部署配置无效，请检查部署方案"
	case errors.Is(err, context.DeadlineExceeded):
		return "docker_deployment_timeout", "Docker 容器部署超时：目标 Docker 未在规定时间内完成操作"
	case errors.Is(err, context.Canceled):
		return "docker_deployment_canceled", "Docker 容器部署已取消"
	default:
		return "docker_deployment_failed", "Docker 容器部署失败：目标 Docker 未完成发布操作，请检查部署方案、主机状态和系统日志"
	}
}

func dockerComposeFailureDetails(err error) (string, string) {
	switch {
	case errors.Is(err, dockerengine.ErrComposeRollbackFailed):
		return "compose_rollback_failed", "Docker Compose 发布失败：服务未就绪且旧服务恢复失败，请立即检查目标容器"
	case errors.Is(err, dockerengine.ErrContainerRestarted):
		return "compose_container_restarted", "Docker Compose 服务启动失败：容器启动后退出并进入重启，请查看容器日志"
	case errors.Is(err, dockerengine.ErrContainerNotRunning):
		return "compose_container_not_running", "Docker Compose 服务启动失败：容器未保持运行，请查看容器日志"
	case errors.Is(err, dockerengine.ErrContainerUnhealthy):
		return "compose_container_unhealthy", "Docker Compose 服务启动失败：健康检查未通过，请查看容器日志"
	case errors.Is(err, dockerengine.ErrContainerReadinessTimeout), errors.Is(err, context.DeadlineExceeded), errors.Is(err, context.Canceled):
		return "compose_container_readiness_timeout", "Docker Compose 服务启动超时：未在规定时间内就绪，请查看容器日志"
	case errors.Is(err, dockerengine.ErrComposeRuntimeUnavailable), errors.Is(err, dockerengine.ErrEndpointNotFound), errors.Is(err, dockerengine.ErrSSHUnreachable):
		return "compose_runtime_unavailable", "Docker Compose 部署失败：无法连接目标 Docker 运行时，请检查主机连接和 Docker 服务状态"
	case errors.Is(err, dockerengine.ErrSSHDockerDenied):
		return "compose_runtime_permission_denied", "Docker Compose 部署失败：目标主机拒绝 Docker 操作，请检查 Docker 或 sudo 权限"
	case errors.Is(err, dockerengine.ErrComposePluginUnavailable):
		return "compose_plugin_unavailable", "Docker Compose 部署失败：目标主机未安装或无法运行 Docker Compose 插件"
	case errors.Is(err, dockerengine.ErrComposeImageUnavailable):
		return "compose_image_unavailable", "Docker Compose 部署失败：目标主机无法读取待发布镜像，请检查镜像传输或仓库访问"
	case errors.Is(err, dockerengine.ErrComposeExecutionFailed):
		return "compose_command_failed", "Docker Compose 部署失败：Compose 命令执行失败，请查看部署控制台输出"
	case errors.Is(err, dockerengine.ErrComposeVerificationFailed):
		return "compose_verification_failed", "Docker Compose 部署失败：服务没有使用流水线固定的镜像或结果无法验证"
	case errors.Is(err, ErrInvalidTarget), errors.Is(err, dockerengine.ErrInvalidComposeYAML):
		return "compose_deployment_config_invalid", "Docker Compose 部署配置无效，请检查部署方案"
	default:
		return "compose_deployment_failed", "Docker Compose 部署失败：目标主机未完成 Compose 发布，请检查部署控制台和系统日志"
	}
}

func sshCommandFailureDetails(record *model.DeploymentRecord, err error, exitCode *int) (string, string) {
	// 内置 Compose 与用户脚本共用主机执行通道，展示时按本次发布快照区分。
	deployment, command := "命令脚本部署", "脚本"
	if record.DeploymentPlanKind == model.DeploymentPlanComposeStack && !isCustomScriptRuntime(record) {
		deployment, command = "Docker Compose 部署", "命令"
	}
	switch {
	case errors.Is(err, sshdeploy.ErrComposeDockerSudo):
		return "compose_docker_sudo_unavailable", sshdeploy.ErrComposeDockerSudo.Error()
	case errors.Is(err, context.DeadlineExceeded):
		return "ssh_command_timeout", deployment + "超时：目标主机未在规定时间内执行完成"
	case errors.Is(err, context.Canceled):
		return "ssh_command_canceled", deployment + "已取消"
	case errors.Is(err, sshdeploy.ErrInvalidScript):
		return "ssh_command_config_invalid", deployment + "失败：部署" + command + "或工作目录配置无效"
	case errors.Is(err, sshdeploy.ErrHostUnavailable):
		return "ssh_host_unavailable", deployment + "失败：无法连接目标主机，请检查主机状态和 SSH 配置"
	case errors.Is(err, sshdeploy.ErrLocalExecUnsupported):
		return "ssh_local_execution_unsupported", deployment + "失败：当前 EDO 运行方式不支持本地" + command + "执行"
	case errors.Is(err, sshdeploy.ErrCommandFailed):
		if exitCode != nil {
			return "ssh_command_failed", fmt.Sprintf("%s失败：%s退出码为 %d，请查看部署控制台输出", deployment, command, *exitCode)
		}
		return "ssh_command_failed", deployment + "失败：" + command + "返回非零退出状态，请查看部署控制台输出"
	default:
		return "ssh_deployment_failed", deployment + "失败：目标主机未完成" + command + "执行，请检查部署控制台和系统日志"
	}
}

func kubernetesFailureDetails(err error) (string, string) {
	switch {
	case errors.Is(err, kube.ErrDeploymentTemplateConflict):
		return "kubernetes_target_conflict", kube.ErrDeploymentTemplateConflict.Error()
	case errors.Is(err, kube.ErrDeploymentTemplateReference):
		return "kubernetes_template_reference_unavailable", kube.ErrDeploymentTemplateReference.Error()
	case errors.Is(err, kube.ErrDeploymentTemplateHeadlessType):
		return "kubernetes_service_type_change_blocked", kube.ErrDeploymentTemplateHeadlessType.Error()
	case errors.Is(err, kube.ErrDeploymentTemplateExternalNamePorts):
		return "kubernetes_service_ports_required", kube.ErrDeploymentTemplateExternalNamePorts.Error()
	case errors.Is(err, kube.ErrDeploymentTemplateCheck):
		return "kubernetes_template_check_failed", kube.ErrDeploymentTemplateCheck.Error()
	case errors.Is(err, kube.ErrRBACForbidden), errors.Is(err, kube.ErrResourceForbidden):
		return "kubernetes_permission_denied", "没有 Kubernetes 模板所需的资源操作权限，请检查 RBAC 授权"
	case errors.Is(err, kube.ErrDeploymentConfigInvalid), errors.Is(err, kube.ErrInvalidCluster), errors.Is(err, kube.ErrClusterNotFound), errors.Is(err, kube.ErrKubeconfigRequired), errors.Is(err, kube.ErrUnsafeKubeconfig), errors.Is(err, ErrInvalidTarget):
		return "kubernetes_deployment_config_invalid", "Kubernetes 部署配置无效，请检查集群、命名空间、工作负载和容器配置"
	case errors.Is(err, kube.ErrClusterUnreachable):
		return "kubernetes_cluster_unreachable", "Kubernetes 部署失败：无法连接集群 API，请检查集群网络和凭据"
	case errors.Is(err, kube.ErrDeploymentContainerNotFound):
		return "kubernetes_container_not_found", "Kubernetes 部署失败：工作负载中找不到目标容器"
	case errors.Is(err, kube.ErrDeploymentTargetChanged), errors.Is(err, ErrRollbackTargetChanged):
		return "kubernetes_target_changed", "Kubernetes 工作负载或镜像已变化，请重新确认发布目标"
	case errors.Is(err, kube.ErrDeploymentUpdateFailed):
		return "kubernetes_update_failed", "Kubernetes 部署失败：集群拒绝更新目标工作负载，请检查权限和资源状态"
	case errors.Is(err, kube.ErrDeploymentStatusUnavailable):
		return "kubernetes_status_unavailable", "Kubernetes 部署失败：更新后无法读取工作负载状态，请检查集群连接"
	case errors.Is(err, kube.ErrDeploymentProgressDeadline):
		return "kubernetes_progress_deadline_exceeded", "Kubernetes 部署失败：工作负载已超过发布进度期限，请检查 Pod 状态和事件"
	case errors.Is(err, kube.ErrDeploymentRolloutTimeout):
		return "kubernetes_rollout_timeout", "Kubernetes 部署超时：工作负载未在规定时间内就绪"
	case errors.Is(err, context.DeadlineExceeded):
		return "kubernetes_deployment_timeout", "Kubernetes 部署超时：执行任务已超过规定期限，请核对工作负载状态"
	case errors.Is(err, context.Canceled):
		return "kubernetes_deployment_canceled", "Kubernetes 部署已取消"
	default:
		return "kubernetes_deployment_failed", "Kubernetes 部署失败：集群未完成工作负载更新，请检查工作负载事件和系统日志"
	}
}

// renewTargetLock 在发布执行期间周期性延长目标锁的 TTL，返回的函数会同步等待续期协程结束，
// 保证锁释放之后不会再有续期请求把已经交给其他发布的锁延长。续期失败只记录告警，
// 不取消正在进行的远程操作：中途取消会留下比锁丢失更难恢复的半完成状态，需要运维根据日志确认目标状态。
func (s *Service) renewTargetLock(ctx context.Context, lock *redislock.Lock, deploymentID, targetID string) func() {
	if lock == nil {
		return func() {}
	}
	ttl := targetLockRenewTTL
	interval := ttl / 3
	stop := make(chan struct{})
	done := make(chan struct{})
	go func() {
		defer close(done)
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-stop:
				return
			case <-ctx.Done():
				return
			case <-ticker.C:
				renewCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
				err := lock.Refresh(renewCtx, ttl, nil)
				cancel()
				if err != nil {
					s.logger.Error("续期发布环境并发锁失败，同一环境的其他发布可能并发执行",
						"operation", "deployment_lock_refresh", "deployment_id", deploymentID, "target_id", targetID, "err", err)
					return
				}
			}
		}
	}()
	return func() {
		close(stop)
		<-done
	}
}

func (s *Service) acquireTargetLock(ctx context.Context, record *model.DeploymentRecord) (*redislock.Lock, error) {
	if s.locks == nil {
		return nil, nil
	}
	if record == nil || record.TargetID == "" || s.lockKeyPrefix == "" {
		return nil, ErrInvalidTarget
	}
	rolloutTimeout := time.Duration(record.RolloutTimeout) * time.Second
	if record.Platform == model.DeploymentSSH || record.CommandScript != "" {
		var valid bool
		rolloutTimeout, valid = effectiveSSHTimeout(record)
		if !valid {
			return nil, ErrInvalidTarget
		}
	} else if record.DeploymentPlanKind == model.DeploymentPlanCompose {
		var valid bool
		rolloutTimeout, valid = effectiveComposeTimeout(record)
		if !valid {
			return nil, ErrInvalidTarget
		}
	}
	if rolloutTimeout < 30*time.Second {
		rolloutTimeout = 30 * time.Second
	}
	return s.locks.Obtain(
		ctx,
		s.lockKeyPrefix+":"+deploymentRuntimeLockIdentity(record),
		rolloutTimeout+2*time.Minute,
		&redislock.Options{
			RetryStrategy: redislock.ExponentialBackoff(50*time.Millisecond, time.Second),
			Metadata:      record.ID,
		},
	)
}

func deploymentRuntimeLockIdentity(record *model.DeploymentRecord) string {
	if record.Platform != model.DeploymentKubernetes {
		return record.TargetID
	}
	namespace := record.Namespace
	if namespace == "" {
		namespace = "default"
	}
	identity := record.RuntimeID + "\x00" + namespace + "\x00" + record.WorkloadName
	return fmt.Sprintf("kubernetes:%x", sha256.Sum256([]byte(identity)))
}

func effectiveSSHTimeout(record *model.DeploymentRecord) (time.Duration, bool) {
	if record == nil || record.CommandTimeout < 30 || record.CommandTimeout > 3600 ||
		record.RolloutTimeout < 30 || record.RolloutTimeout > 3600 {
		return 0, false
	}
	seconds := record.CommandTimeout
	if record.RolloutTimeout < seconds {
		seconds = record.RolloutTimeout
	}
	return time.Duration(seconds) * time.Second, true
}

func effectiveComposeTimeout(record *model.DeploymentRecord) (time.Duration, bool) {
	if record == nil || record.ComposeTimeout < 30 || record.ComposeTimeout > 3600 ||
		record.RolloutTimeout < 30 || record.RolloutTimeout > 3600 {
		return 0, false
	}
	seconds := record.ComposeTimeout
	if record.RolloutTimeout < seconds {
		seconds = record.RolloutTimeout
	}
	return time.Duration(seconds) * time.Second, true
}

func executionOutput(execution *commandExecution, stdout bool) io.Writer {
	if execution == nil {
		return io.Discard
	}
	if stdout {
		if execution.stdout != nil {
			return execution.stdout
		}
	} else if execution.stderr != nil {
		return execution.stderr
	}
	return io.Discard
}

func executionRegistryAuth(execution *commandExecution) dockerengine.RegistryAuth {
	if execution == nil {
		return dockerengine.RegistryAuth{}
	}
	return execution.registryAuth
}

func (s *Service) enqueue(ctx context.Context, tx *gorm.DB, record *model.DeploymentRecord, kind string) error {
	job, err := task.NewService(tx, 1).Create(ctx, task.CreateInput{
		ProjectID: record.ProjectID, DepartmentID: record.DepartmentID,
		Kind: kind, Subject: "edo.task." + kind, Payload: TaskPayload{DeploymentID: record.ID},
		IdempotencyKey: "deployment:" + record.ID,
	})
	if err != nil {
		return err
	}
	record.JobID = job.ID
	return tx.Model(record).Update("job_id", job.ID).Error
}

func (s *Service) findTarget(ctx context.Context, id string) (*model.DeploymentTarget, error) {
	var target model.DeploymentTarget
	if err := s.db.WithContext(ctx).First(&target, "uuid = ? AND is_active = ?", id, true).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrTargetNotFound
		}
		return nil, fmt.Errorf("查询发布目标失败: %w", err)
	}
	return &target, nil
}

// ReconcileEnvironmentTargets 仅补齐尚未固定主机的旧目标，已选主机不随分类变化。
func (s *Service) ReconcileEnvironmentTargets(ctx context.Context, tx *gorm.DB, environmentID string) error {
	environmentID = strings.TrimSpace(environmentID)
	if environmentID == "" || tx == nil {
		return ErrInvalidTarget
	}
	service := s.WithTransaction(tx)
	var targetIDs []string
	if err := service.db.WithContext(ctx).
		Model(&model.DeploymentPlan{}).
		Where("deployment_target_id <> ?", "").
		Distinct().
		Pluck("deployment_target_id", &targetIDs).Error; err != nil {
		service.logger.Error("查询环境关联部署方案失败", "operation", "deployment_target_reconcile", "environment_id", environmentID, "err", err)
		return fmt.Errorf("查询环境关联部署方案失败: %w", err)
	}
	if len(targetIDs) == 0 {
		return nil
	}

	var targets []model.DeploymentTarget
	if err := service.db.WithContext(ctx).
		Where("environment_id = ? AND uuid IN ?", environmentID, targetIDs).
		Order("id ASC").
		Find(&targets).Error; err != nil {
		service.logger.Error("查询环境关联部署目标失败", "operation", "deployment_target_reconcile", "environment_id", environmentID, "err", err)
		return fmt.Errorf("查询环境关联部署目标失败: %w", err)
	}
	now := time.Now().UTC()
	for i := range targets {
		target := &targets[i]
		// 已固定的主机不随组成员变化重新选择，也不因主机暂时离线阻止分类调整。
		if target.Platform != model.DeploymentKubernetes && (target.HostID != "" || target.HostIDs != nil) {
			continue
		}
		selected := ""
		if target.HostIDs != nil {
			if len(target.HostIDs) == 0 {
				return ErrInvalidTarget
			}
			for _, hostID := range target.HostIDs {
				if _, _, err := service.resolveEnvironmentTarget(ctx, environmentID, target.Platform, "", hostID); err != nil {
					return err
				}
			}
			selected = target.HostIDs[0]
		}
		host, capability, err := service.resolveEnvironmentTarget(ctx, environmentID, target.Platform, target.RuntimeID, selected)
		if err == nil && target.Platform != model.DeploymentKubernetes && host.DepartmentID != target.DepartmentID {
			err = ErrEnvironmentTargetUnavailable
		}
		if err != nil {
			service.logger.Warn(
				"调整环境后重新解析部署目标失败",
				"operation", "deployment_target_reconcile",
				"environment_id", environmentID,
				"deployment_target_id", target.ID,
				"platform", target.Platform,
				"err", err,
			)
			return err
		}
		updates := map[string]any{"host_id": host.ID, "updated_at": now}
		switch target.Platform {
		case model.DeploymentSSH:
			updates["runtime_id"] = ""
		case model.DeploymentDocker, model.DeploymentKubernetes:
			updates["runtime_id"] = capability.RuntimeID
		default:
			service.logger.Warn("部署目标类型无效", "operation", "deployment_target_reconcile", "environment_id", environmentID, "deployment_target_id", target.ID, "platform", target.Platform)
			return ErrInvalidTarget
		}
		if err := service.db.WithContext(ctx).Model(target).Updates(updates).Error; err != nil {
			service.logger.Error("更新环境关联部署目标失败", "operation", "deployment_target_reconcile", "environment_id", environmentID, "deployment_target_id", target.ID, "err", err)
			return fmt.Errorf("更新环境关联部署目标失败: %w", err)
		}
	}
	return nil
}

func (s *Service) normalizeTarget(ctx context.Context, input TargetInput) (TargetInput, error) {
	ctx = database.WithDeploymentInfrastructure(ctx)
	input.Name = strings.TrimSpace(input.Name)
	input.Description = strings.TrimSpace(input.Description)
	input.EnvironmentID = strings.TrimSpace(input.EnvironmentID)
	input.HostID = strings.TrimSpace(input.HostID)
	input.RuntimeID = strings.TrimSpace(input.RuntimeID)
	input.WorkingDirectory = strings.TrimSpace(input.WorkingDirectory)
	input.Namespace = strings.TrimSpace(input.Namespace)
	input.WorkloadName = strings.TrimSpace(input.WorkloadName)
	input.ContainerName = strings.TrimSpace(input.ContainerName)
	if input.RolloutTimeout == 0 {
		input.RolloutTimeout = 300
	}
	if !targetNamePattern.MatchString(input.Name) || len([]rune(input.Description)) > 500 ||
		input.RolloutTimeout < 30 || input.RolloutTimeout > 3600 {
		return TargetInput{}, ErrInvalidTarget
	}
	if input.Platform != model.DeploymentKubernetes && input.HostID == "" && input.EnvironmentID == "" && input.HostIDs == nil {
		return TargetInput{}, ErrInvalidTarget
	}
	selected := input.HostID
	if input.HostIDs != nil {
		if input.Platform == model.DeploymentKubernetes || len(input.HostIDs) == 0 || len(input.HostIDs) > 100 {
			return TargetInput{}, ErrInvalidTarget
		}
		seen := map[string]bool{}
		for _, hostID := range input.HostIDs {
			if strings.TrimSpace(hostID) != hostID || hostID == "" || len(hostID) > 36 || seen[hostID] {
				return TargetInput{}, ErrInvalidTarget
			}
			seen[hostID] = true
			if _, _, err := s.resolveEnvironmentTarget(ctx, input.EnvironmentID, input.Platform, "", hostID); err != nil {
				return TargetInput{}, err
			}
		}
		selected = input.HostIDs[0]
	}
	resolvedHost, resolvedCapability, err := s.resolveEnvironmentTarget(ctx, input.EnvironmentID, input.Platform, input.RuntimeID, selected)
	if err != nil {
		return TargetInput{}, err
	}
	input.HostID = resolvedHost.ID
	switch input.Platform {
	case model.DeploymentSSH:
		if input.WorkingDirectory != "" && !validWorkingDirectory(input.WorkingDirectory) {
			return TargetInput{}, ErrInvalidTarget
		}
		input.RuntimeID, input.Namespace, input.WorkloadName, input.ContainerName = "", "", "", ""
	case model.DeploymentDocker:
		input.RuntimeID = resolvedCapability.RuntimeID
		if input.WorkloadName != "" && !workloadNamePattern.MatchString(input.WorkloadName) {
			return TargetInput{}, ErrInvalidTarget
		}
		input.WorkingDirectory = ""
		input.Namespace = ""
		input.ContainerName = ""
		endpoint, err := s.docker.Find(ctx, input.RuntimeID)
		if err != nil || !endpoint.IsActive || endpoint.HostID != input.HostID || endpoint.DepartmentID != resolvedHost.DepartmentID {
			s.logger.WarnContext(ctx, "部署主机与 Docker 连接不匹配", "operation", "deployment_target_docker", "host_id", input.HostID, "runtime_id", input.RuntimeID, "err", errors.Join(ErrInvalidTarget, err))
			return TargetInput{}, ErrInvalidTarget
		}
	case model.DeploymentKubernetes:
		if input.RuntimeID == "" || len(validation.IsDNS1123Label(input.Namespace)) > 0 ||
			len(validation.IsDNS1123Subdomain(input.WorkloadName)) > 0 ||
			len(validation.IsDNS1123Label(input.ContainerName)) > 0 {
			return TargetInput{}, ErrInvalidTarget
		}
		cluster, err := s.kube.Find(ctx, input.RuntimeID)
		if err != nil || !cluster.IsActive {
			return TargetInput{}, ErrInvalidTarget
		}
		input.WorkingDirectory = ""
	default:
		return TargetInput{}, ErrInvalidTarget
	}
	scope, _ := database.DepartmentScopeFromContext(ctx)
	if err := infrastructure.RequireTarget(s.db, ctx, model.DeploymentTarget{ProjectID: scope.ProjectID, Platform: input.Platform, HostIDs: input.HostIDs, HostID: input.HostID, RuntimeID: input.RuntimeID, Namespace: input.Namespace}, scope.UserID); err != nil {
		s.logger.WarnContext(ctx, "部署目标不在项目使用授权范围内", "operation", "deployment_target_infrastructure", "project_id", scope.ProjectID, "host_id", input.HostID, "cluster_id", input.RuntimeID, "namespace", input.Namespace, "err", err)
		return TargetInput{}, fmt.Errorf("%w：%s", ErrInvalidTarget, err.Error())
	}
	return input, nil
}

// resolveEnvironmentTarget 按明确保存的主机身份解析能力；分组仅组织候选项，不改变已选目标。
// Kubernetes 直接核验独立集群；仅未固定主机的历史配置按原主机组唯一解析。
func (s *Service) resolveEnvironmentTarget(
	ctx context.Context,
	environmentID string,
	platform model.DeploymentPlatform,
	runtimeID string,
	selectedHostIDs ...string,
) (model.Host, model.HostCapability, error) {
	if platform == model.DeploymentKubernetes {
		if s.kube == nil || strings.TrimSpace(runtimeID) == "" {
			s.logger.WarnContext(ctx, "独立集群部署配置无效", "operation", "deployment_cluster_resolve", "environment_id", environmentID, "err", ErrInvalidTarget)
			return model.Host{}, model.HostCapability{}, ErrInvalidTarget
		}
		cluster, err := s.kube.Find(ctx, runtimeID)
		scope, scoped := database.DepartmentScopeFromContext(ctx)
		if err != nil || !cluster.IsActive ||
			(scoped && !scope.AllDepartments && cluster.DepartmentID != scope.DepartmentID && !infrastructure.CanUseForeignTarget(s.db, ctx, scope.ProjectID)) {
			if err == nil {
				err = ErrInvalidTarget
			}
			s.logger.WarnContext(ctx, "所选集群不可用于当前部署", "operation", "deployment_cluster_resolve", "environment_id", environmentID, "cluster_id", runtimeID, "err", err)
			return model.Host{}, model.HostCapability{}, ErrInvalidTarget
		}
		return model.Host{}, model.HostCapability{Kind: model.HostCapabilityKubernetes, RuntimeID: cluster.ID, Status: model.HostCapabilityReady}, nil
	}
	var hostIDs []string
	var groupDepartmentID string
	if len(selectedHostIDs) > 0 && selectedHostIDs[0] != "" {
		hostIDs = []string{selectedHostIDs[0]}
	} else if environmentID != "" {
		var group model.Environment
		if err := s.db.WithContext(ctx).First(&group, "uuid = ?", environmentID).Error; err != nil {
			s.logger.WarnContext(ctx, "执行主机组不可用", "operation", "deployment_target_resolve", "environment_id", environmentID, "err", err)
			return model.Host{}, model.HostCapability{}, ErrInvalidTarget
		}
		groupDepartmentID = group.DepartmentID
		var memberships []model.EnvironmentHost
		if err := s.db.WithContext(ctx).Where("environment_id = ?", environmentID).Find(&memberships).Error; err != nil {
			s.logger.ErrorContext(ctx, "查询主机组成员失败", "operation", "deployment_target_resolve", "environment_id", environmentID, "err", err)
			return model.Host{}, model.HostCapability{}, errors.New("读取执行主机失败，请稍后重试")
		}
		for _, membership := range memberships {
			hostIDs = append(hostIDs, membership.HostID)
		}
	}

	if len(hostIDs) == 0 {
		s.logger.Warn("未选择执行主机", "operation", "deployment_target_resolve", "environment_id", environmentID, "platform", platform)
		return model.Host{}, model.HostCapability{}, ErrEnvironmentTargetUnavailable
	}
	var hosts []model.Host
	if err := s.db.WithContext(ctx).Where("uuid IN ? AND is_active = ?", hostIDs, true).Order("id ASC").Find(&hosts).Error; err != nil {
		s.logger.Error("查询环境可用主机失败", "operation", "deployment_target_resolve", "environment_id", environmentID, "platform", platform, "err", err)
		return model.Host{}, model.HostCapability{}, fmt.Errorf("查询环境执行主机失败: %w", err)
	}
	var capabilities []model.HostCapability
	if err := s.db.WithContext(ctx).Where("host_id IN ? AND status = ?", hostIDs, model.HostCapabilityReady).Find(&capabilities).Error; err != nil {
		s.logger.Error("查询环境主机能力失败", "operation", "deployment_target_resolve", "environment_id", environmentID, "platform", platform, "err", err)
		return model.Host{}, model.HostCapability{}, fmt.Errorf("查询环境执行能力失败: %w", err)
	}
	capabilitiesByHost := make(map[string][]model.HostCapability, len(hosts))
	for i := range capabilities {
		capabilitiesByHost[capabilities[i].HostID] = append(capabilitiesByHost[capabilities[i].HostID], capabilities[i])
	}
	type candidate struct {
		host       model.Host
		capability model.HostCapability
	}
	candidates := make([]candidate, 0, len(hosts))
	scope, scoped := database.DepartmentScopeFromContext(ctx)
	for i := range hosts {
		// 部署上下文已按主机授权过滤。无操作者的后台组解析仍只允许本部门。
		if scoped && scope.ProjectID != "" && scope.UserID == "" && hosts[i].DepartmentID != scope.DepartmentID {
			continue
		}
		if groupDepartmentID != "" && hosts[i].DepartmentID != groupDepartmentID {
			s.logger.WarnContext(ctx, "执行主机与主机组归属不一致", "operation", "deployment_target_resolve", "host_id", hosts[i].ID, "environment_id", environmentID, "err", ErrInvalidTarget)
			return model.Host{}, model.HostCapability{}, ErrInvalidTarget
		}
		expectedKind := model.HostCapabilityKind("")
		switch platform {
		case model.DeploymentSSH:
			switch hosts[i].Mode {
			case model.HostModeLocal:
				if hosts[i].IsBuiltin && hosts[i].ID == model.BuiltinLocalHostID {
					expectedKind = model.HostCapabilityLocalExec
				}
			case model.HostModeSSH:
				if !hosts[i].IsBuiltin {
					expectedKind = model.HostCapabilitySSH
				}
			}
		case model.DeploymentDocker:
			expectedKind = model.HostCapabilityDocker
		case model.DeploymentKubernetes:
			expectedKind = model.HostCapabilityKubernetes
		default:
			return model.Host{}, model.HostCapability{}, ErrInvalidTarget
		}
		for _, capability := range capabilitiesByHost[hosts[i].ID] {
			if capability.Kind != expectedKind {
				continue
			}
			if platform != model.DeploymentSSH && capability.RuntimeID == "" {
				continue
			}
			if platform == model.DeploymentKubernetes && capability.RuntimeID != strings.TrimSpace(runtimeID) {
				continue
			}
			if platform == model.DeploymentDocker {
				if s.docker == nil {
					continue
				}
				endpoint, findErr := s.docker.Find(ctx, capability.RuntimeID)
				if findErr != nil || !endpoint.IsActive || endpoint.HostID != hosts[i].ID || endpoint.DepartmentID != hosts[i].DepartmentID {
					continue
				}
			}
			if platform == model.DeploymentKubernetes {
				if s.kube == nil {
					continue
				}
				cluster, findErr := s.kube.Find(ctx, capability.RuntimeID)
				if findErr != nil || !cluster.IsActive {
					continue
				}
			}
			candidates = append(candidates, candidate{host: hosts[i], capability: capability})
			break
		}
	}
	if len(candidates) == 0 {
		s.logger.Warn("所选主机没有匹配部署方式的可用能力", "operation", "deployment_target_resolve", "environment_id", environmentID, "platform", platform, "runtime_id", runtimeID)
		return model.Host{}, model.HostCapability{}, ErrEnvironmentTargetUnavailable
	}
	if len(candidates) > 1 {
		s.logger.Warn("主机组存在多个匹配部署方式的可用主机", "operation", "deployment_target_resolve", "environment_id", environmentID, "platform", platform, "runtime_id", runtimeID, "candidate_count", len(candidates))
		return model.Host{}, model.HostCapability{}, ErrEnvironmentTargetAmbiguous
	}
	return candidates[0].host, candidates[0].capability, nil
}

// ResolveDockerWorkloadName 固定 Docker 容器部署在本次运行中使用的容器名称。
// 名称留空时，根据应用、部署方案和目标生成固定名称。
// 运行配置和发布记录共用这个名称，保证后续更新命中同一容器。
func ResolveDockerWorkloadName(configuredName, applicationName, applicationID, deploymentPlanID, targetID string) (string, error) {
	configuredName = strings.TrimSpace(configuredName)
	if configuredName != "" {
		if !workloadNamePattern.MatchString(configuredName) {
			return "", ErrInvalidTarget
		}
		return configuredName, nil
	}
	applicationName = strings.TrimSpace(applicationName)
	applicationID = strings.TrimSpace(applicationID)
	deploymentPlanID = strings.TrimSpace(deploymentPlanID)
	targetID = strings.TrimSpace(targetID)
	if applicationName == "" || applicationID == "" || deploymentPlanID == "" || targetID == "" ||
		!workloadNamePattern.MatchString(applicationName) {
		return "", ErrInvalidTarget
	}
	digest := sha256.Sum256([]byte(applicationID + "\x00" + deploymentPlanID + "\x00" + targetID))
	name := fmt.Sprintf("%s-%x", applicationName, digest[:4])
	if !workloadNamePattern.MatchString(name) {
		return "", ErrInvalidTarget
	}
	return name, nil
}

func validWorkingDirectory(value string) bool {
	value = strings.TrimSpace(value)
	return value != "" && len(value) <= 1024 && strings.HasPrefix(value, "/") &&
		!strings.ContainsAny(value, "\r\n\x00") && path.Clean(value) == value
}

func (s *Service) markFailed(ctx context.Context, id, code, message string, cause error, previousImage string, commandExitCode *int) error {
	now := time.Now().UTC()
	updateContext, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	if err := s.db.WithContext(updateContext).Model(&model.DeploymentRecord{}).Where("uuid = ?", id).
		Updates(map[string]any{
			"status": model.DeploymentFailed, "previous_image": previousImage,
			"error_code": code, "error_message": message,
			"command_exit_code": commandExitCode,
			"finished_at":       now, "updated_at": now,
		}).Error; err != nil {
		return fmt.Errorf("记录发布失败状态时发生错误: %v；原始错误: %w", err, cause)
	}
	return cause
}

func applyTargetSnapshot(record *model.DeploymentRecord, target *model.DeploymentTarget) {
	record.DepartmentID = target.DepartmentID
	record.TargetName = target.Name
	record.Platform = target.Platform
	record.EnvironmentID = target.EnvironmentID
	record.HostID = target.HostID
	record.RuntimeID = target.RuntimeID
	record.WorkingDirectory = target.WorkingDirectory
	record.Namespace = target.Namespace
	record.WorkloadName = target.WorkloadName
	record.ContainerName = target.ContainerName
	record.RolloutTimeout = target.RolloutTimeout
}

func copyTargetSnapshot(destination, source *model.DeploymentRecord) {
	destination.DepartmentID = source.DepartmentID
	destination.TargetName = source.TargetName
	destination.Platform = source.Platform
	destination.EnvironmentID = source.EnvironmentID
	destination.HostID = source.HostID
	destination.RuntimeID = source.RuntimeID
	destination.WorkingDirectory = source.WorkingDirectory
	destination.Namespace = source.Namespace
	destination.WorkloadName = source.WorkloadName
	destination.ContainerName = source.ContainerName
	destination.RolloutTimeout = source.RolloutTimeout
}

func validateImage(value string, immutable bool) (string, error) {
	value = strings.TrimSpace(value)
	if value == "" || len(value) > 1024 {
		return "", ErrInvalidImage
	}
	named, err := reference.ParseNormalizedNamed(value)
	if err != nil {
		return "", ErrInvalidImage
	}
	if immutable {
		if _, ok := named.(reference.Digested); !ok {
			return "", ErrImmutableImageRequired
		}
	}
	return reference.FamiliarString(named), nil
}

func immutableImageReference(value string) bool {
	_, err := validateImage(value, true)
	return err == nil
}

func validatePipelineImage(value, expectedImageID string, target *model.DeploymentTarget) (string, error) {
	expectedImageID = strings.TrimSpace(expectedImageID)
	if expectedImageID == "" {
		return validateImage(value, true)
	}
	if target.Platform != model.DeploymentDocker || !dockerengine.IsEDOLocalImage(value) || !dockerengine.IsValidImageID(expectedImageID) {
		return "", ErrInvalidImage
	}
	return validateImage(value, false)
}

func encodedHostIDs(ids []string) string { value, _ := json.Marshal(ids); return string(value) }

// ResolveHostTarget 只解析已在方案中勾选的主机，逐主机目标身份保持稳定。
func (s *Service) ResolveHostTarget(ctx context.Context, target model.DeploymentTarget, hostID string) (*model.DeploymentTarget, error) {
	selected := false
	for _, id := range target.HostIDs {
		if id == hostID {
			selected = true
		}
	}
	if !selected {
		s.logger.WarnContext(ctx, "主机未被部署方案选择", "operation", "deployment_host_target", "host_id", hostID, "err", ErrInvalidTarget)
		return nil, ErrInvalidTarget
	}
	normalized, err := s.normalizeTarget(ctx, TargetInput{Name: target.Name, Description: target.Description, Platform: target.Platform, EnvironmentID: target.EnvironmentID, HostIDs: []string{hostID}, WorkingDirectory: target.WorkingDirectory, WorkloadName: target.WorkloadName, ContainerName: target.ContainerName, Namespace: target.Namespace, RolloutTimeout: target.RolloutTimeout})
	if err != nil {
		return nil, err
	}
	target.ID = model.DeploymentHostNodeID(target.ID, hostID)
	target.HostIDs, target.HostID, target.RuntimeID = normalized.HostIDs, normalized.HostID, normalized.RuntimeID
	return &target, nil
}
