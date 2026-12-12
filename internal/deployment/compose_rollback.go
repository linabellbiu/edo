package deployment

import (
	"context"
	"errors"
	"strings"

	"edo/internal/dockerengine"
	"edo/internal/model"
)

// 运行中的本地制品使用真实 Image ID，仓库制品使用完整 Digest 引用。
func composeRunningImage(record *model.DeploymentRecord) string {
	if dockerengine.IsValidImageID(record.ExpectedImageID) {
		return record.ExpectedImageID
	}
	if record.ExpectedImageID == "" && immutableImageReference(record.Image) {
		return record.Image
	}
	return ""
}

func composeRollbackSnapshot(source *model.DeploymentRecord) bool {
	if source.DeploymentPlanKind != model.DeploymentPlanCompose || source.CommandScript != "" ||
		source.ComposeService == "" || source.ComposeYAML == "" || source.ComposeTimeout < 30 || source.ComposeTimeout > 3600 ||
		model.DeploymentPlanComposeExecutionDigest(source.ComposeYAML, source.ComposeService, source.ComposeTimeout) != source.ComposeDigest {
		return false
	}
	current := composeRunningImage(source)
	return current != "" && current != source.PreviousImage &&
		(dockerengine.IsValidImageID(source.PreviousImage) || immutableImageReference(source.PreviousImage))
}

func composeRollbackMatches(source, attempt *model.DeploymentRecord) bool {
	return attempt.RollbackSourceID == source.ID && attempt.Operation == model.DeploymentRollback &&
		attempt.Status != model.DeploymentFailed && attempt.Platform == model.DeploymentDocker && source.Platform == attempt.Platform &&
		source.ApplicationID == attempt.ApplicationID && source.PipelineRunID == attempt.PipelineRunID &&
		source.ProjectID == attempt.ProjectID && source.DepartmentID == attempt.DepartmentID &&
		source.WorkflowNodeID == attempt.WorkflowNodeID && source.DeploymentPlanID == attempt.DeploymentPlanID &&
		source.TargetID == attempt.TargetID && source.RuntimeID == attempt.RuntimeID && source.HostID == attempt.HostID &&
		source.EnvironmentID == attempt.EnvironmentID && source.UsesDeliveryVariables == attempt.UsesDeliveryVariables &&
		attempt.CommandScript == "" && attempt.DeploymentPlanKind == model.DeploymentPlanCompose &&
		source.ComposeService == attempt.ComposeService && source.ComposeDigest == attempt.ComposeDigest &&
		source.ComposeYAML == attempt.ComposeYAML && source.ComposeTimeout == attempt.ComposeTimeout &&
		attempt.Image == source.PreviousImage && composeRunningImage(attempt) == source.PreviousImage
}

func (s *Service) checkComposeRollback(ctx context.Context, source *model.DeploymentRecord, plan *model.DeploymentPlan, inspect bool) (string, error) {
	// 发布时已按运行配置注入 init 和终端工具，回退始终使用校验过的执行快照。
	if strings.TrimSpace(plan.ServiceName) != source.ComposeService {
		return "Compose 服务或部署配置已变化，请重新发布", nil
	}
	if !inspect {
		// 执行阶段由 Docker 在 compose up 前使用同一个客户端复核。
		return "", nil
	}
	err := s.docker.CheckComposeRollback(ctx, source.RuntimeID, source.TargetID, source.ComposeService,
		dockerengine.ComposeRollbackSource{DeploymentID: source.ID, Image: composeRunningImage(source)}, source.PreviousImage)
	if err == nil {
		return "", nil
	}
	s.logger.WarnContext(ctx, "校验 Compose 回退目标失败", "operation", "compose_rollback_inspect", "deployment_id", source.ID, "target_id", source.TargetID, "err", err)
	if errors.Is(err, dockerengine.ErrComposeImageUnavailable) {
		return "目标主机缺少上一镜像，无法回退", nil
	}
	return "无法核实 Compose 服务的运行状态、镜像或发布归属", nil
}

func (s *Service) composeRollbackExecutionSource(ctx context.Context, record *model.DeploymentRecord) (*dockerengine.ComposeRollbackSource, error) {
	source, err := s.rollbackSource(ctx, record.RollbackSourceID)
	if err != nil {
		return nil, err
	}
	if !composeRollbackMatches(source, record) || source.UpdatedAt.After(record.CreatedAt) {
		s.logger.WarnContext(ctx, "Compose 回退快照不一致", "operation", "compose_rollback_snapshot", "deployment_id", record.ID, "err", ErrRollbackTargetChanged)
		return nil, ErrRollbackTargetChanged
	}
	reason, err := s.validateDockerRollback(ctx, source, false)
	if err != nil {
		return nil, err
	}
	if reason != "" {
		s.logger.WarnContext(ctx, "Compose 回退目标已变化", "operation", "compose_rollback_revalidate", "deployment_id", record.ID, "reason", reason, "err", ErrRollbackTargetChanged)
		return nil, ErrRollbackTargetChanged
	}
	return &dockerengine.ComposeRollbackSource{DeploymentID: source.ID, Image: composeRunningImage(source)}, nil
}
