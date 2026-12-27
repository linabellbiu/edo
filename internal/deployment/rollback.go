package deployment

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"gorm.io/gorm"

	"edo/internal/database"
	"edo/internal/dockerengine"
	"edo/internal/kube"
	"edo/internal/model"
)

var ErrRollbackTargetChanged = errors.New("发布目标或回退版本已变化，请重新确认")

type RollbackConfirmation struct {
	ExpectedStackFingerprint string `json:"expected_stack_fingerprint,omitempty"`
	ExpectedCurrentImage     string `json:"expected_current_image"`
	ExpectedTargetImage      string `json:"expected_target_image"`
	ExpectedKubernetesUID    string `json:"expected_kubernetes_uid"`
	ExpectedSourceUpdatedAt  string `json:"expected_source_updated_at"`
}

type RollbackPreview struct {
	ApplicationID      string                   `json:"-"`
	CurrentVersion     RollbackVersion          `json:"current_version"`
	StackPrevious      *RollbackVersion         `json:"stack_previous,omitempty"`
	StackProject       string                   `json:"stack_project,omitempty"`
	StackPreviousID    string                   `json:"stack_previous_id,omitempty"`
	StackFingerprint   string                   `json:"stack_fingerprint,omitempty"`
	StackChanges       []StackImageChange       `json:"stack_changes,omitempty"`
	ComposeService     string                   `json:"compose_service,omitempty"`
	Platform           model.DeploymentPlatform `json:"platform"`
	RuntimeName        string                   `json:"runtime_name"`
	CurrentImageID     string                   `json:"current_image_id,omitempty"`
	TargetImageID      string                   `json:"target_image_id,omitempty"`
	CanRollback        bool                     `json:"can_rollback"`
	Reason             string                   `json:"reason"`
	SourceDeploymentID string                   `json:"source_deployment_id"`
	SourceUpdatedAt    string                   `json:"source_updated_at"`
	CurrentImage       string                   `json:"current_image"`
	TargetImage        string                   `json:"target_image"`
	KubernetesUID      string                   `json:"kubernetes_uid"`
	ClusterName        string                   `json:"cluster_name"`
	RuntimeID          string                   `json:"runtime_id"`
	Namespace          string                   `json:"namespace"`
	WorkloadName       string                   `json:"workload_name"`
	ContainerName      string                   `json:"container_name"`
	History            []RollbackImage          `json:"history"`
}

// 版本说明只用于展示，不参与回退目标选择与确认。
type RollbackVersion struct {
	ImageDisplay  string    `json:"image_display,omitempty"`
	CommitMessage string    `json:"commit_message,omitempty" gorm:"-"`
	CreatedAt     time.Time `json:"created_at"`
}

type RollbackImage struct {
	RollbackVersion
	DeploymentID    string `json:"id"`
	Image           string `json:"image"`
	ExpectedImageID string `json:"expected_image_id,omitempty"`
}

func (s *Service) RollbackPreview(ctx context.Context, sourceID string) (*RollbackPreview, error) {
	source, err := s.rollbackSource(ctx, sourceID)
	if err != nil {
		return nil, err
	}
	preview := rollbackPreviewFor(source)
	if source.DeploymentPlanKind == model.DeploymentPlanComposeStack && source.Platform == model.DeploymentSSH {
		return s.previewStackRollback(ctx, source, preview)
	}
	switch source.Platform {
	case model.DeploymentDocker:
		preview.Reason, err = s.validateDockerRollback(ctx, source, true)
		preview.CurrentImageID = source.ExpectedImageID
	case model.DeploymentKubernetes:
		preview.Reason, err = s.validateKubernetesRollback(ctx, source)
		if s.kube != nil {
			if cluster, findErr := s.kube.Find(ctx, source.RuntimeID); findErr == nil {
				preview.ClusterName = cluster.Name
			}
		}
	default:
		preview.Reason = "当前部署方式不支持此镜像回退入口"
		return preview, nil
	}
	preview.CanRollback = err == nil && preview.Reason == ""
	if err != nil || source.ApplicationID == "" || source.TargetID == "" {
		return preview, err
	}
	// 回退历史属于打开的部署位置，不依赖应用列表已加载哪些记录。
	db := s.db.WithContext(ctx)
	runs := db.Model(&model.PipelineRun{}).Select("uuid").Where("project_id = ? AND department_id = ? AND application_id = ?", source.ProjectID, source.DepartmentID, source.ApplicationID)
	query := db.Model(&model.DeploymentRecord{}).Where("project_id = ? AND department_id = ? AND target_id = ? AND platform = ? AND runtime_id = ? AND host_id = ? AND container_name = ?",
		source.ProjectID, source.DepartmentID, source.TargetID, source.Platform, source.RuntimeID, source.HostID, source.ContainerName).
		Where("application_id = ? OR (application_id = '' AND pipeline_run_id IN (?))", source.ApplicationID, runs).
		Where("id < ? AND status = ? AND image <> ''", source.RowID, model.DeploymentSucceeded)
	if source.DeploymentPlanKind == model.DeploymentPlanDocker {
		// 同一 Docker 目标可被多个方案复用，单容器的实际名称保存在 workload_name。
		query = query.Where("deployment_plan_id = ? AND deployment_plan_kind = ? AND workload_name = ?",
			source.DeploymentPlanID, source.DeploymentPlanKind, source.WorkloadName)
	}
	if source.DeploymentPlanKind == model.DeploymentPlanCompose {
		query = query.Where("deployment_plan_kind = ? AND compose_service = ?", model.DeploymentPlanCompose, source.ComposeService)
	}
	if source.Platform == model.DeploymentKubernetes {
		query = query.Where("namespace = ? AND workload_name = ?", source.Namespace, source.WorkloadName)
		if source.KubernetesUID != "" {
			query = query.Where("kubernetes_uid = ?", source.KubernetesUID)
		}
	}
	columns := "uuid AS deployment_id, image_display, expected_image_id, created_at, "
	if source.DeploymentPlanKind == model.DeploymentPlanCompose {
		columns += "COALESCE(NULLIF(expected_image_id, ''), image) AS image"
	} else {
		columns += "image"
	}
	if err = query.Select(columns).Order("id DESC").Limit(200).Scan(&preview.History).Error; err != nil {
		return nil, s.rollbackValidationError(source, "deployment_rollback_history", err)
	}
	return preview, nil
}

func rollbackPreviewFor(source *model.DeploymentRecord) *RollbackPreview {
	return &RollbackPreview{
		ApplicationID: source.ApplicationID, CurrentVersion: RollbackVersion{ImageDisplay: source.ImageDisplay, CreatedAt: source.CreatedAt},
		ComposeService: source.ComposeService, Platform: source.Platform, RuntimeName: source.TargetName, History: []RollbackImage{},
		CurrentImageID: source.ExpectedImageID, TargetImageID: source.PreviousImageID,
		SourceDeploymentID: source.ID, SourceUpdatedAt: source.UpdatedAt.Format(time.RFC3339Nano),
		CurrentImage: source.Image, TargetImage: rollbackTargetImage(source), KubernetesUID: source.KubernetesUID,
		RuntimeID: source.RuntimeID, Namespace: source.Namespace, WorkloadName: source.WorkloadName, ContainerName: source.ContainerName,
	}
}

func (s *Service) validateDockerRollback(ctx context.Context, source *model.DeploymentRecord, inspectCompose bool) (string, error) {
	compose := source.DeploymentPlanKind == model.DeploymentPlanCompose
	if (!compose && source.DeploymentPlanKind != model.DeploymentPlanDocker) || source.Status != model.DeploymentSucceeded || source.PreviousImage == "" {
		return "暂无可回退的上一版本", nil
	}
	if compose && !composeRollbackSnapshot(source) {
		return "Compose 缺少完整发布快照或可回退的上一镜像", nil
	}
	legacyImage := ""
	if source.ExpectedImageID == "" && isRegistryDockerRelease(source) {
		legacyImage = source.Image
	}
	if !compose && (!dockerengine.IsValidImageID(source.PreviousImageID) || (legacyImage == "" && !dockerengine.IsValidImageID(source.ExpectedImageID))) {
		return "该记录缺少不可变镜像身份，无法安全回退", nil
	}
	if !compose && source.PreviousImageID == source.ExpectedImageID {
		return "上一镜像与当前镜像相同，无需回退", nil
	}
	if source.ApplicationID == "" || source.PipelineRunID == "" || source.DeploymentPlanID == "" {
		return "该记录缺少应用流水线归属，无法安全回退", nil
	}
	if _, err := s.currentDeployment(ctx, source.ID); err != nil {
		if errors.Is(err, ErrDeploymentNotCurrent) || errors.Is(err, ErrRuntimeInstanceRemoved) {
			return "该记录已不是当前部署，请查看最近发布", nil
		}
		return "", s.rollbackValidationError(source, "deployment_docker_rollback_current", err)
	}
	var run model.PipelineRun
	if err := s.db.WithContext(ctx).First(&run, "uuid = ? AND application_id = ? AND project_id = ? AND department_id = ?",
		source.PipelineRunID, source.ApplicationID, source.ProjectID, source.DepartmentID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return "发布记录的应用流水线归属已变化", nil
		}
		return "", s.rollbackValidationError(source, "deployment_docker_rollback_run", err)
	}
	plan, target, err := s.rollbackPlanTarget(ctx, source, run)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) || errors.Is(err, ErrInvalidTarget) {
			return "部署方案或目标已变化，无法回退历史目标", nil
		}
		return "", s.rollbackValidationError(source, "deployment_docker_rollback_plan", err)
	}
	if plan.Kind != source.DeploymentPlanKind || target.ID != source.TargetID || target.Platform != source.Platform ||
		target.RuntimeID != source.RuntimeID || target.HostID != source.HostID || target.EnvironmentID != source.EnvironmentID ||
		(strings.TrimSpace(target.WorkloadName) != "" && target.WorkloadName != source.WorkloadName) {
		return "部署方案的目标已变化，不能回退原位置", nil
	}
	if s.docker == nil {
		return "当前无法连接 Docker 发布能力", nil
	}
	ctx = database.WithDeploymentInfrastructure(ctx)
	if compose {
		return s.checkComposeRollback(ctx, source, plan, inspectCompose)
	}
	identity, err := s.docker.RollbackIdentity(ctx, source.RuntimeID, source.WorkloadName, source.PreviousImageID, legacyImage)
	if err != nil {
		s.logger.Warn("读取 Docker 回退目标身份失败", "operation", "deployment_docker_rollback_inspect", "deployment_id", source.ID, "runtime_id", source.RuntimeID, "target_id", source.TargetID, "err", err)
		return "无法确认容器当前身份，请检查 Docker 连接与部署实例", nil
	}
	if !identity.Managed || identity.TargetID != source.TargetID || identity.DeploymentID != source.ID {
		return "容器镜像或发布归属已变化，请查看最近发布", nil
	}
	if legacyImage != "" {
		if identity.ResolvedImageID == "" {
			return "无法核实当前容器与发布镜像摘要一致，无法安全回退", nil
		}
		// 仅用于本次预览或执行确认，不回写历史。再次请求时仍须从 Docker 核验。
		source.ExpectedImageID = identity.ResolvedImageID
	}
	if identity.ImageID != source.ExpectedImageID {
		return "容器镜像或发布归属已变化，请查看最近发布", nil
	}
	if identity.ImageID == source.PreviousImageID {
		return "上一镜像与当前镜像相同，无需回退", nil
	}
	if !identity.PreviousImageAvailable {
		return "上一镜像已不在当前 Docker 运行环境，无法回退", nil
	}
	return "", nil
}

func (s *Service) rollbackSource(ctx context.Context, sourceID string) (*model.DeploymentRecord, error) {
	var source model.DeploymentRecord
	if err := s.db.WithContext(ctx).First(&source, "uuid = ?", sourceID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrDeploymentNotFound
		}
		s.logger.Error("查询待回退发布记录失败", "operation", "deployment_rollback_source", "source_deployment_id", sourceID, "err", err)
		return nil, fmt.Errorf("查询待回退发布记录失败: %w", err)
	}
	return &source, nil
}

func (s *Service) validateKubernetesRollback(ctx context.Context, source *model.DeploymentRecord) (string, error) {
	if source.Status != model.DeploymentSucceeded && source.Status != model.DeploymentFailed {
		return "当前发布状态不支持镜像回退", nil
	}
	if source.KubernetesUID == "" {
		return "该历史记录未保存工作负载身份，无法安全回退", nil
	}
	if !immutableImageReference(source.PreviousImage) || !immutableImageReference(source.Image) {
		return "没有可安全回退的上一镜像 Digest", nil
	}
	if rollbackTargetImage(source) == source.Image {
		return "上一镜像与当前镜像相同，无需回退", nil
	}
	if source.ApplicationID == "" || source.PipelineRunID == "" || source.DeploymentPlanID == "" {
		return "该记录缺少应用流水线归属，无法安全回退", nil
	}
	var run model.PipelineRun
	if err := s.db.WithContext(ctx).First(&run, "uuid = ? AND application_id = ? AND project_id = ? AND department_id = ?",
		source.PipelineRunID, source.ApplicationID, source.ProjectID, source.DepartmentID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return "发布记录的应用流水线归属已变化", nil
		}
		return "", s.rollbackValidationError(source, "deployment_rollback_run", err)
	}
	if run.WorkflowID != "" {
		if err := s.checkApplicationBindings(ctx, source); err != nil {
			if errors.Is(err, ErrDeploymentNotCurrent) {
				return "部署位置已变更，无法回退历史目标", nil
			}
			return "", s.rollbackValidationError(source, "deployment_rollback_location", err)
		}
	}
	plan, target, err := s.rollbackPlanTarget(ctx, source, run)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) || errors.Is(err, ErrInvalidTarget) {
			return "部署方案或目标已变化，无法回退历史目标", nil
		}
		return "", s.rollbackValidationError(source, "deployment_rollback_plan", err)
	}
	if plan.Kind != model.DeploymentPlanKubernetes || target.ID != source.TargetID ||
		target.Platform != source.Platform || target.RuntimeID != source.RuntimeID || target.EnvironmentID != source.EnvironmentID ||
		target.HostID != source.HostID || target.Namespace != source.Namespace || target.WorkloadName != source.WorkloadName || target.ContainerName != source.ContainerName {
		return "部署方案的目标已变化，不能回退原位置", nil
	}
	if s.kube == nil {
		return "当前无法连接 Kubernetes 发布能力", nil
	}
	identity, err := s.kube.DeploymentImageIdentity(ctx, source.RuntimeID, source.Namespace, source.WorkloadName, source.ContainerName)
	if err != nil {
		s.logger.Warn("读取回退目标身份失败", "operation", "deployment_rollback_inspect", "deployment_id", source.ID,
			"cluster_id", source.RuntimeID, "namespace", source.Namespace, "workload_name", source.WorkloadName, "err", err)
		return "无法确认工作负载当前身份，请检查集群和目标容器", nil
	}
	if identity.UID != source.KubernetesUID {
		return "同名工作负载已被重建，不能回退旧对象", nil
	}
	if identity.Image != source.Image || identity.DeploymentID != source.ID {
		return "工作负载镜像或发布归属已变化，请查看最近发布", nil
	}
	return "", nil
}

func (s *Service) rollbackValidationError(source *model.DeploymentRecord, operation string, err error) error {
	s.logger.Error("校验镜像回退来源失败", "operation", operation, "deployment_id", source.ID, "application_id", source.ApplicationID, "err", err)
	return errors.New("校验镜像回退来源失败，请稍后重试")
}

func rollbackConfirmationMatches(source *model.DeploymentRecord, expected *RollbackConfirmation) bool {
	return expected != nil && expected.ExpectedCurrentImage == source.Image && expected.ExpectedTargetImage == rollbackTargetImage(source) &&
		expected.ExpectedKubernetesUID == source.KubernetesUID && expected.ExpectedSourceUpdatedAt == source.UpdatedAt.Format(time.RFC3339Nano)
}

func rollbackTargetImage(source *model.DeploymentRecord) string {
	if source.DeploymentPlanKind == model.DeploymentPlanCompose {
		return source.PreviousImage
	}
	if image, err := validateImage(source.PreviousImage, true); err == nil {
		return image
	}
	return source.PreviousImage
}

func (s *Service) dockerRollbackExecutionIdentity(ctx context.Context, record *model.DeploymentRecord) (dockerengine.ContainerRollbackIdentity, error) {
	identity := dockerengine.ContainerRollbackIdentity{}
	source, err := s.rollbackSource(ctx, record.RollbackSourceID)
	if err != nil {
		return identity, err
	}
	if source.ApplicationID != record.ApplicationID || source.PipelineRunID != record.PipelineRunID ||
		source.ProjectID != record.ProjectID || source.DepartmentID != record.DepartmentID || source.Platform != record.Platform ||
		source.PreviousImageID != record.ExpectedImageID || record.Image != source.PreviousImageID ||
		source.TargetID != record.TargetID || source.RuntimeID != record.RuntimeID || source.HostID != record.HostID ||
		source.EnvironmentID != record.EnvironmentID || source.WorkloadName != record.WorkloadName ||
		source.DeploymentPlanID != record.DeploymentPlanID || source.DockerConfigDigest != record.DockerConfigDigest || source.UpdatedAt.After(record.CreatedAt) {
		s.logger.Warn("Docker 回退来源快照已变化", "operation", "deployment_docker_rollback_source_changed", "deployment_id", record.ID, "source_deployment_id", source.ID)
		return identity, ErrRollbackTargetChanged
	}
	reason, err := s.validateDockerRollback(ctx, source, true)
	if err != nil {
		return identity, err
	}
	if reason != "" {
		s.logger.Warn("Docker 回退执行前目标校验失败", "operation", "deployment_docker_rollback_revalidate", "deployment_id", record.ID, "source_deployment_id", source.ID, "reason", reason)
		return identity, ErrRollbackTargetChanged
	}
	identity, err = s.docker.RollbackIdentity(ctx, source.RuntimeID, source.WorkloadName, source.PreviousImageID, "")
	if err != nil {
		return identity, err
	}
	if !identity.Managed || identity.TargetID != source.TargetID || identity.DeploymentID != source.ID || identity.ImageID != source.ExpectedImageID || !identity.PreviousImageAvailable {
		s.logger.Warn("Docker 回退执行前容器身份已变化", "operation", "deployment_docker_rollback_container_changed", "deployment_id", record.ID, "source_deployment_id", source.ID)
		return identity, ErrRollbackTargetChanged
	}
	return identity, nil
}

func (s *Service) rollbackArtifactID(ctx context.Context, source *model.DeploymentRecord, image string) (string, error) {
	var artifact model.Artifact
	err := s.db.WithContext(ctx).Where("application_id = ? AND project_id = ? AND department_id = ? AND image_ref = ? AND kind = ? AND status = ?",
		source.ApplicationID, source.ProjectID, source.DepartmentID, image, model.ArtifactKindOCIImage, model.ArtifactStatusAvailable).
		Order("id DESC").First(&artifact).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return "", nil
	}
	if err != nil {
		return "", s.rollbackValidationError(source, "deployment_rollback_artifact", err)
	}
	return artifact.ID, nil
}

func (s *Service) kubernetesExecutionIdentity(ctx context.Context, record *model.DeploymentRecord) (kube.DeploymentImageIdentity, error) {
	if record.Operation == model.DeploymentRollback {
		source, err := s.rollbackSource(ctx, record.RollbackSourceID)
		if err != nil {
			return kube.DeploymentImageIdentity{}, err
		}
		if source.ApplicationID != record.ApplicationID || source.PipelineRunID != record.PipelineRunID ||
			source.ProjectID != record.ProjectID || source.DepartmentID != record.DepartmentID || source.KubernetesUID != record.KubernetesUID ||
			rollbackTargetImage(source) != record.Image || source.TargetID != record.TargetID || source.RuntimeID != record.RuntimeID ||
			source.Namespace != record.Namespace || source.WorkloadName != record.WorkloadName || source.ContainerName != record.ContainerName {
			return kube.DeploymentImageIdentity{}, ErrRollbackTargetChanged
		}
		reason, err := s.validateKubernetesRollback(ctx, source)
		if err != nil {
			return kube.DeploymentImageIdentity{}, err
		}
		if reason != "" {
			s.logger.Warn("回退执行前目标校验失败", "operation", "deployment_rollback_revalidate", "deployment_id", record.ID, "source_deployment_id", source.ID, "reason", reason)
			return kube.DeploymentImageIdentity{}, ErrRollbackTargetChanged
		}
		return kube.DeploymentImageIdentity{UID: source.KubernetesUID, Image: source.Image, DeploymentID: source.ID}, nil
	}
	identity, err := s.kube.DeploymentImageIdentity(ctx, record.RuntimeID, record.Namespace, record.WorkloadName, record.ContainerName)
	if err != nil {
		return kube.DeploymentImageIdentity{}, err
	}
	// 小范围增量字段只为新发布保存真实 UID；历史记录保持空值且禁止猜测补齐。
	if err := s.db.WithContext(ctx).Model(&model.DeploymentRecord{}).Where("uuid = ?", record.ID).Update("kubernetes_uid", identity.UID).Error; err != nil {
		return kube.DeploymentImageIdentity{}, s.rollbackValidationError(record, "deployment_kubernetes_identity_save", err)
	}
	record.KubernetesUID = identity.UID
	return identity, nil
}
