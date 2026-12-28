package deployment

import (
	"gorm.io/gorm"

	"edo/internal/model"
)

// RollbackVersionCommitRows 仅查询指定应用回退预检已核定的部署，按发布时间顺序匹配镜像。
func RollbackVersionCommitRows(db *gorm.DB, appID string, ids []string) *gorm.DB {
	query := db.Model(&model.DeploymentRecord{}).
		Joins("JOIN pipeline_runs r ON r.uuid = deployment_records.pipeline_run_id AND r.project_id = deployment_records.project_id AND r.department_id = deployment_records.department_id").
		Where("r.application_id = ? AND (deployment_records.application_id = ? OR deployment_records.application_id = '')", appID, appID).
		Where("deployment_records.uuid IN ?", ids).
		Where("removed.uuid IS NULL").
		Order("deployment_records.id ASC")
	return selectVersionCommit(query, "deployment_records", "deployment_records.uuid AS deployment_id, deployment_records.operation, deployment_records.expected_image_id")
}

// 复用制品时从构建运行取提交说明，不能套用部署运行的提交。r 为对应发布运行，record 为已核定的部署记录表别名。
func selectVersionCommit(query *gorm.DB, record, columns string) *gorm.DB {
	return query.
		Joins("LEFT JOIN project_resource_exclusions removed ON removed.project_id = r.project_id AND removed.resource_kind = 'application' AND removed.resource_id = r.application_id AND removed.is_removed = ?", true).
		Joins("LEFT JOIN artifacts a ON a.uuid = " + record + ".artifact_id AND a.application_id = r.application_id AND a.project_id = r.project_id AND a.department_id = r.department_id").
		Joins("LEFT JOIN build_runs b ON b.uuid = a.build_run_id AND b.application_id = r.application_id AND b.project_id = r.project_id AND b.department_id = r.department_id").
		Joins(`LEFT JOIN pipeline_runs producer ON producer.uuid = COALESCE(NULLIF(b.pipeline_run_id, ''), a.pipeline_run_id)
			AND producer.application_id = b.application_id AND producer.project_id = b.project_id AND producer.department_id = b.department_id
			AND b.commit_sha <> '' AND producer.commit_sha = b.commit_sha`).
		Select(columns + `, CASE
			WHEN removed.uuid IS NOT NULL THEN ''
			WHEN producer.commit_message <> '' THEN producer.commit_message
			WHEN ` + record + `.operation = 'rollback' THEN ''
			WHEN ` + record + `.artifact_id = '' OR (b.commit_sha <> '' AND b.commit_sha = r.commit_sha) THEN r.commit_message
			ELSE '' END AS commit_message`)
}
