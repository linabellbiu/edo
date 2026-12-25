package pipeline

import (
	"context"
	"crypto/sha256"
	"errors"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"

	"edo/internal/artifact"
	"edo/internal/deployment"
	"edo/internal/dockerengine"
	"edo/internal/model"
)

var (
	ErrPromotionUnavailable = errors.New("此版本没有可晋级的制品，或目标流水线未使用该制品")
	ErrPromotionTarget      = errors.New("请选择其他部署位置的流水线，并检查任务配置和权限")
	ErrPromotionChanged     = errors.New("制品或目标流水线已变化，请重新确认晋级")
)

// 每个成功的部署记录是一个可追溯版本。同一制品可在多个位置分别发布，不按 Tag 合并。
type ApplicationVersion struct {
	ID                 string                    `json:"id"`
	Number             uint64                    `json:"number"`
	PipelineRunID      string                    `json:"pipeline_run_id"`
	WorkflowID         string                    `json:"workflow_id"`
	WorkflowRevision   uint64                    `json:"workflow_revision"`
	WorkflowName       string                    `json:"workflow_name"`
	TargetID           string                    `json:"target_id"`
	TargetName         string                    `json:"target_name"`
	HostID             string                    `json:"host_id"`
	RuntimeID          string                    `json:"runtime_id"`
	Namespace          string                    `json:"namespace"`
	WorkloadName       string                    `json:"workload_name"`
	ContainerName      string                    `json:"container_name"`
	ComposeService     string                    `json:"compose_service"`
	DeploymentPlanKind model.DeploymentPlanKind  `json:"deployment_plan_kind"`
	Operation          model.DeploymentOperation `json:"operation"`
	ArtifactID         string                    `json:"artifact_id"`
	ArtifactName       string                    `json:"artifact_name"`
	ArtifactStatus     model.ArtifactStatus      `json:"artifact_status"`
	Digest             string                    `json:"digest"`
	Image              string                    `json:"image"`
	PreviousImage      string                    `json:"previous_image"`
	Ref                string                    `json:"ref"`
	CommitSHA          string                    `json:"commit_sha"`
	CreatedAt          time.Time                 `json:"created_at"`
	FinishedAt         *time.Time                `json:"finished_at"`
}

func (s *Service) ListApplicationVersions(ctx context.Context, appID string, before uint64) ([]ApplicationVersion, uint64, error) {
	const size = 30
	// 外部关联只选择版本展示字段。旧记录靠原运行定位应用，回退不能冒用被回退版本的代码来源。
	query := s.db.WithContext(ctx).Model(&model.DeploymentRecord{}).
		Joins("JOIN pipeline_runs r ON r.uuid = deployment_records.pipeline_run_id AND r.project_id = deployment_records.project_id AND r.department_id = deployment_records.department_id").
		Joins("LEFT JOIN release_workflows w ON w.uuid = r.workflow_id AND w.application_id = r.application_id AND w.project_id = r.project_id AND w.department_id = r.department_id").
		Joins("LEFT JOIN artifacts a ON a.uuid = deployment_records.artifact_id AND a.application_id = r.application_id AND a.project_id = r.project_id AND a.department_id = r.department_id").
		Joins("LEFT JOIN build_runs b ON b.uuid = a.build_run_id AND b.application_id = r.application_id AND b.project_id = r.project_id AND b.department_id = r.department_id").
		Where("r.application_id = ? AND (deployment_records.application_id = ? OR deployment_records.application_id = '') AND deployment_records.status = ?", appID, appID, model.DeploymentSucceeded)
	if before > 0 {
		query = query.Where("deployment_records.id < ?", before)
	}
	items := []ApplicationVersion{}
	err := query.Select(`deployment_records.uuid AS id, deployment_records.id AS number, deployment_records.pipeline_run_id,
		r.workflow_id, r.workflow_revision, w.name AS workflow_name, deployment_records.target_id, deployment_records.target_name,
		deployment_records.host_id, deployment_records.runtime_id, deployment_records.namespace, deployment_records.workload_name,
		deployment_records.container_name, deployment_records.compose_service, deployment_records.deployment_plan_kind, deployment_records.operation,
		a.uuid AS artifact_id, a.name AS artifact_name, a.status AS artifact_status, a.digest,
		CASE WHEN deployment_records.deployment_plan_kind = 'docker' AND deployment_records.image LIKE '%@sha256:%'
			THEN deployment_records.image ELSE COALESCE(NULLIF(deployment_records.expected_image_id, ''), deployment_records.image) END AS image,
		COALESCE(NULLIF(deployment_records.previous_image_id, ''), deployment_records.previous_image) AS previous_image,
		CASE WHEN deployment_records.operation = 'rollback' OR deployment_records.artifact_id <> '' THEN b.ref ELSE r.ref END AS ref,
		CASE WHEN deployment_records.operation = 'rollback' OR deployment_records.artifact_id <> '' THEN b.commit_sha ELSE r.commit_sha END AS commit_sha,
		deployment_records.created_at, deployment_records.finished_at`).
		Order("deployment_records.id DESC").Limit(size + 1).Find(&items).Error
	if err != nil {
		s.logger.ErrorContext(ctx, "读取应用版本失败", "operation", "application_versions", "application_id", appID, "err", err)
		return nil, 0, errors.New("读取应用版本失败，请稍后重试")
	}
	if len(items) > size {
		return items[:size], items[size-1].Number, nil
	}
	return items, 0, nil
}

type VersionPromotion struct {
	WorkflowID   string `json:"workflow_id" binding:"required,max=36"`
	Confirmation string `json:"confirmation" binding:"max=110"`
}

type PromotionPreview struct {
	Confirmation string            `json:"confirmation"`
	ArtifactID   string            `json:"artifact_id"`
	Digest       string            `json:"digest"`
	WorkflowName string            `json:"workflow_name"`
	Targets      []PromotionTarget `json:"targets"`
	Gates        []string          `json:"gates"`
}

type PromotionTarget struct {
	ID             string                   `json:"id"`
	Name           string                   `json:"name"`
	TaskName       string                   `json:"task_name"`
	Kind           model.DeploymentPlanKind `json:"kind"`
	Host           string                   `json:"host"`
	RuntimeID      string                   `json:"runtime_id"`
	Namespace      string                   `json:"namespace"`
	WorkloadName   string                   `json:"workload_name"`
	ContainerName  string                   `json:"container_name"`
	ComposeService string                   `json:"compose_service"`
}

// 只允许消费选中制品的流水线。不能把独立仓库输入、多个构建的组合或原部署位置误当作晋级。
func promotionPlan(snapshot *workflowSnapshot, source model.DeploymentRecord, stored model.Artifact) (PromotionPreview, model.WorkflowNode, error) {
	preview := PromotionPreview{ArtifactID: stored.ID, Digest: stored.Digest, Gates: []string{}}
	var build model.WorkflowNode
	if len(snapshot.TaskFailures) != 0 || snapshot.ExecutionVersion < 2 {
		return preview, build, ErrPromotionTarget
	}
	states := map[string]model.PipelineNodeRun{}
	for _, node := range workflowTasks(snapshot.Stages) {
		switch node.Type {
		case model.WorkflowNodeBuild:
			if build.ID != "" {
				return preview, build, ErrPromotionUnavailable
			}
			build = node
			states[node.ID] = model.PipelineNodeRun{Type: node.Type, Status: model.PipelineRunSkipped, ArtifactID: stored.ID}
		case model.WorkflowNodeApproval, model.WorkflowNodeManual:
			preview.Gates = append(preview.Gates, node.Name)
		case model.WorkflowNodeDeploy:
			plan, target := snapshot.DeploymentPlans[node.ID], snapshot.DeploymentTargets[node.ID]
			if target.ID == "" || target.ID == source.TargetID || plan.ID == "" ||
				(target.Platform == model.DeploymentKubernetes && source.RuntimeID == target.RuntimeID && source.Namespace == target.Namespace && source.WorkloadName == target.WorkloadName && source.ContainerName == target.ContainerName) ||
				(target.Platform == model.DeploymentDocker && plan.Kind == model.DeploymentPlanDocker && source.RuntimeID == target.RuntimeID && target.WorkloadName != "" && source.WorkloadName == target.WorkloadName) ||
				(target.Platform == model.DeploymentSSH && target.HostID == source.HostID && target.WorkingDirectory == source.WorkingDirectory) {
				return preview, build, ErrPromotionTarget
			}
			id, err := parallelUpstreamArtifact(snapshot, node, states, stored.ID)
			if err != nil || id != stored.ID || build.ID == "" || plan.Kind == model.DeploymentPlanComposeStack ||
				model.UsesRegistryDeploymentImage(node.Config) || len(snapshot.RegistryInputs[node.ID]) != 0 ||
				(model.RequiresDeploymentRegistry(plan.Kind) && (stored.StorageKind != model.ArtifactStorageKindRegistry || stored.ImageRegistryID == "" || node.Config.DeploymentRegistryID != stored.ImageRegistryID)) {
				return preview, build, ErrPromotionUnavailable
			}
			host := node.Config.ExecutionHostName
			if host == "" {
				host = target.HostID
			}
			preview.Targets = append(preview.Targets, PromotionTarget{ID: target.ID, Name: target.Name, TaskName: node.Name, Kind: plan.Kind, Host: host, RuntimeID: target.RuntimeID, Namespace: target.Namespace, WorkloadName: target.WorkloadName, ContainerName: target.ContainerName, ComposeService: plan.ServiceName})
		}
	}
	if len(preview.Targets) == 0 {
		return preview, build, ErrPromotionTarget
	}
	return preview, build, nil
}

// 发布历史与制品都必须指向同一份不可变内容。不能仅凭一个仍可用的制品 UUID 晋级。
func (s *Service) checkPromotionArtifact(ctx context.Context, source model.DeploymentRecord, stored model.Artifact) error {
	if source.DeploymentPlanKind == model.DeploymentPlanComposeStack || stored.ID == "" || source.ArtifactID != stored.ID || !dockerengine.IsValidImageID(stored.Digest) {
		return ErrPromotionUnavailable
	}
	switch stored.StorageKind {
	case model.ArtifactStorageKindRegistry:
		if stored.Kind != model.ArtifactKindOCIImage || stored.ImageRegistryID == "" ||
			(source.ExpectedImageID != "" && !deployment.HasResolvedRegistryImageID(&source)) {
			return ErrPromotionUnavailable
		}
		var registry model.ImageRegistry
		err := s.db.WithContext(ctx).Select("endpoint", "namespace").Where("uuid = ? AND is_active = ? AND project_id = ? AND department_id = ?", stored.ImageRegistryID, true, stored.ProjectID, stored.DepartmentID).First(&registry).Error
		if err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrPromotionUnavailable
			}
			return err
		}
		if !artifact.RegistryImageMatches(stored.ImageRef, stored.Digest, registry.Endpoint, registry.Namespace) ||
			!artifact.RegistryImageMatches(source.Image, stored.Digest, registry.Endpoint, registry.Namespace) {
			return ErrPromotionUnavailable
		}
	case model.ArtifactStorageKindDockerDaemon:
		if stored.Kind != model.ArtifactKindOCIImage || stored.LocalImageID != stored.Digest || source.ExpectedImageID != stored.Digest ||
			stored.RuntimeID != dockerengine.LocalEndpointID || !dockerengine.IsEDOLocalImage(stored.ImageRef) {
			return ErrPromotionUnavailable
		}
	case model.ArtifactStorageKindLocalFile:
		if stored.Kind != model.ArtifactKindFileBundle || source.Image != "" || source.ExpectedImageID != "" {
			return ErrPromotionUnavailable
		}
	default:
		return ErrPromotionUnavailable
	}
	return nil
}

func (s *Service) PromoteVersion(ctx context.Context, appID, deploymentID, actorID string, input VersionPromotion, previewOnly bool) (*PromotionPreview, *model.PipelineRun, error) {
	app, err := s.FindApplication(ctx, appID)
	if err != nil {
		return nil, nil, err
	}
	var workflow *model.ReleaseWorkflow
	for index := range app.Workflows {
		candidate := &app.Workflows[index]
		if candidate.ID == input.WorkflowID && candidate.ApplicationID == app.ID && candidate.DepartmentID == app.DepartmentID && candidate.ProjectID == app.ProjectID {
			workflow = candidate
			break
		}
	}
	if !app.IsActive || workflow == nil || !workflow.IsActive || !pipelineExecutionConfiguredForWorkflow(app, workflow) {
		return nil, nil, ErrPromotionTarget
	}
	var source model.DeploymentRecord
	runs := s.db.WithContext(ctx).Model(&model.PipelineRun{}).Select("uuid").Where("application_id = ? AND department_id = ? AND project_id = ?", app.ID, app.DepartmentID, app.ProjectID)
	if err := s.db.WithContext(ctx).Select("uuid", "application_id", "artifact_id", "image", "expected_image_id", "platform", "operation", "status", "deployment_plan_kind", "target_id", "host_id", "runtime_id", "namespace", "workload_name", "container_name", "working_directory", "updated_at").
		Where("pipeline_run_id IN (?)", runs).
		Where("uuid = ? AND application_id = ? AND department_id = ? AND project_id = ? AND status = ?", deploymentID, app.ID, app.DepartmentID, app.ProjectID, model.DeploymentSucceeded).First(&source).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, nil, ErrPromotionUnavailable
		}
		return nil, nil, err
	}
	selection, err := s.validateManualArtifactSelection(ctx, app, workflow, source.ArtifactID)
	if err != nil {
		return nil, nil, ErrPromotionUnavailable
	}
	stored, producer := selection.artifact, selection.build
	if stored.ProjectID != app.ProjectID || stored.DepartmentID != app.DepartmentID || producer.ProjectID != app.ProjectID || producer.DepartmentID != app.DepartmentID ||
		stored.Digest == "" || producer.CommitSHA == "" || producer.Ref == "" || source.TargetID == "" {
		return nil, nil, ErrPromotionUnavailable
	}
	if err := s.checkPromotionArtifact(ctx, source, stored); err != nil {
		return nil, nil, err
	}
	trigger := manualWorkflowSource(workflow, producer.Ref, "")
	if trigger == nil {
		return nil, nil, ErrManualReleaseDisabled
	}
	now := time.Now().UTC()
	run, err := s.newResolvedWorkflowRun(ctx, app, workflow, *trigger, "manual", producer.Ref, producer.CommitSHA, actorID, "已固定晋级制品", now)
	if err != nil {
		return nil, nil, err
	}
	snapshot, err := parseWorkflowSnapshot(run)
	if err != nil {
		return nil, nil, err
	}
	preview, build, err := promotionPlan(snapshot, source, stored)
	if err != nil {
		return nil, nil, err
	}
	preview.WorkflowName = workflow.Name
	run.ArtifactID, run.Image = stored.ID, stored.ImageRef
	run.CurrentNodeID, run.Status, run.Stage = build.ID, model.PipelineRunReady, "task_succeeded"
	run.Repositories, err = pipelineRunRepositories(app, run.ID, producer.Ref, producer.CommitSHA, now)
	if err != nil {
		return nil, nil, err
	}
	if producer.RepositoryID != "" && producer.RepositoryID != run.Repositories[0].RepositoryID {
		return nil, nil, ErrPromotionUnavailable
	}
	fingerprint, err := retryRunFingerprint(run)
	if err != nil {
		return nil, nil, err
	}
	// 确认绑定来源、制品、操作者和实际执行快照。一次预览仅生成一个运行身份。
	nonce, _, _ := strings.Cut(input.Confirmation, ".")
	if previewOnly {
		nonce = uuid.NewString()
	}
	if _, err := uuid.Parse(nonce); err != nil || len(nonce) != 36 {
		return nil, nil, ErrPromotionChanged
	}
	binding := strings.Join([]string{nonce, app.ID, actorID, source.ID, strconv.FormatInt(source.UpdatedAt.UnixNano(), 10), stored.ID, stored.Digest, fingerprint}, "\x00")
	preview.Confirmation = nonce + "." + strings.TrimPrefix(sha256Digest([]byte(binding)), "sha256:")
	if previewOnly {
		return &preview, nil, nil
	}
	if input.Confirmation != preview.Confirmation {
		return nil, nil, ErrPromotionChanged
	}
	run.ID = uuid.NewHash(sha256.New(), uuid.NameSpaceOID, []byte(binding), 5).String()
	components := run.Repositories
	run.Repositories = nil
	for i := range components {
		components[i].PipelineRunID = run.ID
	}
	record := newNodeRecord(*run, build, snapshot, now)
	record.ArtifactID, record.Status, record.Stage, record.FinishedAt = stored.ID, model.PipelineRunSkipped, "skipped", &now
	record.Message = "已采用发布版本的制品，跳过重新构建"
	created := false
	err = s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := lockWorkflowApplication(tx, app.ID); err != nil {
			return err
		}
		if err := s.checkRunApplicationRequest(ctx, tx, *run, actorID, "pipeline_run.execute"); err != nil {
			return err
		}
		var count int64
		if err := tx.Model(&model.PipelineRun{}).Where("uuid = ? AND application_id = ? AND created_by = ?", run.ID, app.ID, actorID).Count(&count).Error; err != nil || count != 0 {
			return err
		}
		if err := tx.Model(&model.ReleaseWorkflow{}).Where("uuid = ? AND application_id = ? AND is_active = ? AND revision = ?", workflow.ID, app.ID, true, workflow.Revision).Count(&count).Error; err != nil {
			return err
		}
		if count != 1 {
			return ErrPromotionChanged
		}
		if err := tx.Model(&model.DeploymentRecord{}).Where("uuid = ? AND application_id = ? AND status = ? AND target_id = ? AND artifact_id = ? AND image = ? AND expected_image_id = ?", source.ID, app.ID, model.DeploymentSucceeded, source.TargetID, stored.ID, source.Image, source.ExpectedImageID).Count(&count).Error; err != nil {
			return err
		}
		if count != 1 {
			return ErrPromotionChanged
		}
		if err := tx.Model(&model.Artifact{}).Where("uuid = ? AND application_id = ? AND digest = ? AND status = ?", stored.ID, app.ID, stored.Digest, model.ArtifactStatusAvailable).
			Where("build_run_id = ? AND storage_kind = ? AND image_ref = ? AND image_registry_id = ? AND local_image_id = ?", stored.BuildRunID, stored.StorageKind, stored.ImageRef, stored.ImageRegistryID, stored.LocalImageID).Count(&count).Error; err != nil {
			return err
		}
		if count != 1 {
			return ErrPromotionChanged
		}
		if err := tx.Create(run).Error; err != nil {
			return err
		}
		if err := s.appendTriggerLog(ctx, tx, run, trigger.ID); err != nil {
			return err
		}
		if err := createPipelineRunRepositories(tx, app, components); err != nil {
			return err
		}
		created = true
		return tx.Create(&record).Error
	})
	if err != nil {
		return nil, nil, err
	}
	if created {
		s.appendRunLog(ctx, run.ID, "configured", "info", "从发布记录 "+source.ID+" 晋级制品 "+stored.ID+"（"+stored.Digest+"）")
		run, err = s.advanceManualWorkflowEntry(ctx, run.ID, actorID, workflow)
	} else {
		run, err = s.FindRun(ctx, run.ID)
	}
	return &preview, run, err
}
