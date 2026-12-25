package pipeline

import (
	"context"
	"errors"

	"gorm.io/gorm"

	"edo/internal/deployment"
	"edo/internal/dockerengine"
	"edo/internal/model"
)

// 晋级、复用制品和回退时，执行部署的运行不一定是构建镜像的运行。
func deploymentVersionRows(db *gorm.DB, appID string) *gorm.DB {
	return db.Model(&model.DeploymentRecord{}).
		Joins("JOIN pipeline_runs r ON r.uuid = deployment_records.pipeline_run_id AND r.project_id = deployment_records.project_id AND r.department_id = deployment_records.department_id").
		Joins("LEFT JOIN artifacts a ON a.uuid = deployment_records.artifact_id AND a.application_id = r.application_id AND a.project_id = r.project_id AND a.department_id = r.department_id").
		Joins("LEFT JOIN build_runs b ON b.uuid = a.build_run_id AND b.application_id = r.application_id AND b.project_id = r.project_id AND b.department_id = r.department_id").
		Joins(`LEFT JOIN pipeline_runs producer ON producer.uuid = COALESCE(NULLIF(b.pipeline_run_id, ''), a.pipeline_run_id)
			AND producer.application_id = b.application_id AND producer.project_id = b.project_id AND producer.department_id = b.department_id
			AND b.commit_sha <> '' AND producer.commit_sha = b.commit_sha`).
		Where("r.application_id = ? AND (deployment_records.application_id = ? OR deployment_records.application_id = '')", appID, appID)
}

const versionCommitMessage = `CASE
	WHEN producer.commit_message <> '' THEN producer.commit_message
	WHEN deployment_records.operation = 'rollback' THEN ''
	WHEN deployment_records.artifact_id = '' OR (b.commit_sha <> '' AND b.commit_sha = r.commit_sha) THEN r.commit_message
	ELSE '' END AS commit_message`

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
	err := deploymentVersionRows(s.db.WithContext(ctx), preview.ApplicationID).
		Where("deployment_records.uuid IN ?", ids).
		Where("NOT EXISTS (SELECT 1 FROM project_resource_exclusions removed WHERE removed.project_id = r.project_id AND removed.resource_kind = 'application' AND removed.resource_id = r.application_id AND removed.is_removed = ?)", true).
		Select("deployment_records.uuid AS deployment_id, deployment_records.operation, deployment_records.expected_image_id, " + versionCommitMessage).
		Order("deployment_records.id ASC").Scan(&rows).Error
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
