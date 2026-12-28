package pipeline

import (
	"context"
	"errors"

	"edo/internal/deployment"
	"edo/internal/dockerengine"
	"edo/internal/model"
)

// 只批量补充本次预检已核定的部署记录，不按标签或流水线名称推断版本。
func (s *Service) AttachRollbackCommits(ctx context.Context, preview *deployment.RollbackPreview) error {
	if preview.ApplicationID == "" {
		return nil
	}
	versions := map[string]*deployment.RollbackVersion{preview.SourceDeploymentID: &preview.CurrentVersion}
	if preview.StackPrevious != nil {
		versions[preview.StackPreviousID] = preview.StackPrevious
	}
	for i := range preview.History {
		entry := &preview.History[i]
		versions[entry.DeploymentID] = &entry.RollbackVersion
	}
	ids := make([]string, 0, len(versions))
	for id := range versions {
		ids = append(ids, id)
	}
	var rows []struct {
		DeploymentID    string
		Operation       model.DeploymentOperation
		ExpectedImageID string
		CommitMessage   string
	}
	err := deployment.RollbackVersionCommitRows(s.db.WithContext(ctx), preview.ApplicationID, ids).Scan(&rows).Error
	if err != nil {
		s.logger.ErrorContext(ctx, "查询回退版本提交说明失败", "operation", "rollback_version_commits", "deployment_id", preview.SourceDeploymentID, "err", err)
		return errors.New("读取版本提交说明失败")
	}
	// Docker 回退按镜像 ID 执行，记录上的运行属于被撤销的版本。只从同位置已成功的原发布找回说明。
	byImage := make(map[string]*deployment.RollbackVersion)
	for _, row := range rows {
		version := versions[row.DeploymentID]
		version.CommitMessage = row.CommitMessage
		if preview.Platform != model.DeploymentDocker || !dockerengine.IsValidImageID(row.ExpectedImageID) {
			continue
		}
		if row.Operation != model.DeploymentRollback {
			byImage[row.ExpectedImageID] = version
		} else if prior := byImage[row.ExpectedImageID]; prior != nil && version.CommitMessage == "" {
			version.CommitMessage = prior.CommitMessage
			if version.ImageDisplay == "" {
				version.ImageDisplay = prior.ImageDisplay
			}
		}
	}
	return nil
}
