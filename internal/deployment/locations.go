package deployment

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"

	"edo/internal/model"
)

type LocationRecord struct {
	model.DeploymentRecord
	WorkflowID     string `json:"workflow_id,omitempty"`
	WorkflowName   string `json:"workflow_name,omitempty"`
	Ref            string `json:"ref,omitempty"`
	Trigger        string `json:"trigger,omitempty"`
	SourceBranch   string `json:"source_branch,omitempty"`
	TargetBranch   string `json:"target_branch,omitempty"`
	CommitMessage  string `json:"commit_message,omitempty"`
	TaskName       string `json:"task_name,omitempty"`
	HostName       string `json:"host_name,omitempty"`
	ComposeProject string `json:"compose_project,omitempty"`

	// 回退后仅用恢复版本的运行快照展示来源，保留部署记录中的执行身份。
	restoredRunID  string
	restoredNodeID string
}

// ListApplicationLocations 每个实际位置只返回最近成功和最近尝试，删除标记同样参与选择。
func (s *Service) ListApplicationLocations(ctx context.Context, applicationIDs ...string) ([]LocationRecord, error) {
	if err := s.requireReadScope(ctx, "application_deployment_locations"); err != nil {
		return nil, err
	}
	const runJoin = "LEFT JOIN pipeline_runs AS r ON r.uuid = deployment_records.pipeline_run_id AND r.project_id = deployment_records.project_id AND r.department_id = deployment_records.department_id AND (deployment_records.application_id = '' OR deployment_records.application_id = r.application_id)"
	const app = "COALESCE(NULLIF(deployment_records.application_id, ''), r.application_id)"
	db := s.db.WithContext(ctx)
	groups := db.Model(&model.DeploymentRecord{}).Joins(runJoin).
		Where("deployment_records.pipeline_run_id <> '' AND deployment_records.deployment_plan_id <> '' AND "+app+" <> ''").
		Group("deployment_records.project_id, deployment_records.department_id, "+app+", deployment_records.deployment_plan_id, deployment_records.target_id, deployment_records.platform, deployment_records.environment_id, deployment_records.host_id, deployment_records.runtime_id, deployment_records.namespace, deployment_records.workload_name, deployment_records.container_name, deployment_records.compose_service").
		Select("MAX(deployment_records.id) AS attempt, MAX(CASE WHEN deployment_records.status = ? THEN deployment_records.id END) AS success", model.DeploymentSucceeded)
	if len(applicationIDs) > 0 {
		groups = groups.Where(app+" IN ?", applicationIDs)
	}
	// 只取展示字段，部署脚本、凭据和完整运行快照均不进入响应。
	const fields = "id, uuid, project_id, department_id, pipeline_run_id, workflow_node_id, target_id, target_name, platform, environment_id, host_id, runtime_id, namespace, workload_name, container_name, kubernetes_uid, deployment_plan_id, deployment_plan_kind, compose_service, operation, image, image_display, expected_image_id, previous_image, previous_image_id, status, error_message, warning_message, rollback_source_id, runtime_deleted_at, created_at, updated_at, finished_at"
	var rows []LocationRecord
	columns := "deployment_records." + strings.ReplaceAll(fields, ", ", ", deployment_records.")
	query := db.Model(&model.DeploymentRecord{}).
		Joins("JOIN (?) AS locations ON deployment_records.id = locations.attempt OR deployment_records.id = locations.success", groups).
		Joins(runJoin).
		Joins("LEFT JOIN release_workflows AS w ON w.uuid = r.workflow_id AND w.application_id = r.application_id AND w.project_id = r.project_id AND w.department_id = r.department_id").
		Joins("LEFT JOIN pipeline_node_runs AS n ON n.pipeline_run_id = r.uuid AND n.node_id = deployment_records.workflow_node_id AND n.project_id = r.project_id AND n.department_id = r.department_id")
	err := selectVersionCommit(query, "deployment_records", columns+", "+app+" AS application_id, r.workflow_id, w.name AS workflow_name, n.name AS task_name, r.ref, r.trigger, r.source_branch, r.target_branch").
		Order("deployment_records.id DESC").Find(&rows).Error
	if err == nil {
		err = s.attachRollbackSourceRefs(ctx, rows)
	}
	if err == nil {
		err = s.attachLocationNames(ctx, rows)
	}
	if err != nil {
		s.logger.ErrorContext(ctx, "读取应用部署位置失败", "operation", "application_deployment_locations", "err", err)
		return nil, errors.New("读取应用部署位置失败，请稍后重试")
	}
	return rows, nil
}

// Compose 项目名及展开前的主机任务名由执行快照确定；只解码展示所需字段。
func (s *Service) attachLocationNames(ctx context.Context, rows []LocationRecord) error {
	byRun := make(map[string][]int)
	var ids []string
	for i := range rows {
		row := &rows[i]
		if row.WorkflowID == "" && row.WorkflowNodeID == "" {
			continue
		}
		runID := row.PipelineRunID
		if row.Operation == model.DeploymentRollback && row.Status == model.DeploymentSucceeded {
			runID = row.restoredRunID
		}
		if runID == "" {
			continue
		}
		if _, ok := byRun[runID]; !ok {
			ids = append(ids, runID)
		}
		byRun[runID] = append(byRun[runID], i)
	}
	for batch := range slices.Chunk(ids, 50) {
		var runs []model.PipelineRun
		if err := s.db.WithContext(ctx).Select("uuid", "project_id", "department_id", "application_id", "workflow_snapshot").Where("uuid IN ?", batch).Find(&runs).Error; err != nil {
			return err
		}
		for _, run := range runs {
			var snapshot struct {
				WorkflowName string `json:"workflow_name"`
				Stages       []struct {
					Tasks []struct {
						ID, Name string
						Config   struct {
							Task    string `json:"execution_task_name"`
							Host    string `json:"execution_host_name"`
							Compose struct {
								ProjectName string `json:"resolved_project_name"`
								LegacyName  string `json:"project_name"`
							} `json:"compose"`
						}
					}
				}
			}
			if run.WorkflowSnapshot == "" {
				continue
			}
			if err := json.Unmarshal([]byte(run.WorkflowSnapshot), &snapshot); err != nil {
				s.logger.WarnContext(ctx, "无法读取历史部署任务名称", "operation", "deployment_location_name", "run_id", run.ID, "err", err)
				continue
			}
			for _, index := range byRun[run.ID] {
				row := &rows[index]
				if row.ApplicationID != run.ApplicationID || row.ProjectID != run.ProjectID || row.DepartmentID != run.DepartmentID {
					continue
				}
				row.WorkflowName = cmp.Or(snapshot.WorkflowName, row.WorkflowName)
				nodeID := row.WorkflowNodeID
				if row.restoredRunID != "" {
					nodeID = row.restoredNodeID
				}
				for _, stage := range snapshot.Stages {
					for _, node := range stage.Tasks {
						if node.ID == nodeID {
							row.TaskName = cmp.Or(node.Config.Task, node.Name, row.TaskName)
							row.HostName = node.Config.Host
							row.ComposeProject = cmp.Or(node.Config.Compose.ProjectName, node.Config.Compose.LegacyName)
						}
					}
				}
			}
		}
	}
	return nil
}

// 已改到其他主机或集群的成功记录只用于历史展示。每次运行操作都重新读取当前应用的任务绑定。
func (s *Service) checkConfiguredLocation(ctx context.Context, record *model.DeploymentRecord) error {
	db := s.db.WithContext(ctx)
	var run model.PipelineRun
	result := db.Select("workflow_id").Where("uuid = ? AND project_id = ? AND department_id = ? AND application_id = ?",
		record.PipelineRunID, record.ProjectID, record.DepartmentID, record.ApplicationID).Limit(1).Find(&run)
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected == 0 && record.WorkflowNodeID != "" {
		return ErrDeploymentNotCurrent
	}
	if run.WorkflowID == "" {
		// 早期记录没有流水线身份，只能使用既有的最新成功记录校验。
		return nil
	}
	return s.checkApplicationBindings(ctx, record)
}

func (s *Service) checkApplicationBindings(ctx context.Context, record *model.DeploymentRecord) error {
	db := s.db.WithContext(ctx)
	var workflows []model.ReleaseWorkflow
	if err := db.Select("uuid", "stages").Where("application_id = ? AND project_id = ? AND department_id = ?", record.ApplicationID, record.ProjectID, record.DepartmentID).Find(&workflows).Error; err != nil {
		return err
	}
	inline, references := locationReferences(record, workflows)
	if inline {
		return nil
	}
	planIDs := make([]string, 0, len(references))
	for _, ref := range references {
		planIDs = append(planIDs, ref.task.Config.DeploymentPlanID)
	}
	if len(references) == 0 {
		return ErrDeploymentNotCurrent
	}
	var plans []model.DeploymentPlan
	if err := db.Select("uuid", "kind", "deployment_target_id", "service_name").Preload("DeploymentTarget", "project_id = ? AND department_id = ?", record.ProjectID, record.DepartmentID).
		Where("uuid IN ? AND project_id = ? AND department_id = ?", planIDs, record.ProjectID, record.DepartmentID).Find(&plans).Error; err != nil {
		return err
	}
	for _, ref := range references {
		for _, plan := range plans {
			if ref.matches(record, plan) {
				return nil
			}
		}
	}
	return ErrDeploymentNotCurrent
}

type locationBinding struct {
	workflowID string
	task       model.WorkflowNode
}

func locationReferences(record *model.DeploymentRecord, workflows []model.ReleaseWorkflow) (bool, []locationBinding) {
	var references []locationBinding
	for _, workflow := range workflows {
		for _, stage := range workflow.Stages {
			for _, task := range stage.Tasks {
				if task.Type != model.WorkflowNodeDeploy {
					continue
				}
				if inline := task.Config.InlineDeploymentPlan; inline != nil {
					nodeID := task.ID
					if inline.DeploymentTarget != nil && inline.DeploymentTarget.HostIDs != nil {
						nodeID = model.DeploymentHostNodeID(task.ID, record.HostID)
					}
					planID, targetID := model.InlineDeploymentIdentity(workflow.ID, nodeID)
					if planID == record.DeploymentPlanID && targetID == record.TargetID && savedLocationMatches(record, inline.Kind, inline.DeploymentTarget, inline.ServiceName) {
						return true, nil
					}
					continue
				}
				id := task.Config.DeploymentPlanID
				derived, _ := model.InlineDeploymentIdentity(workflow.ID, task.ID)
				if id != "" && (record.DeploymentPlanID == id || record.DeploymentPlanID == derived) {
					references = append(references, locationBinding{workflow.ID, task})
				}
			}
		}
	}
	return false, references
}

func (ref locationBinding) matches(record *model.DeploymentRecord, plan model.DeploymentPlan) bool {
	if plan.ID != ref.task.Config.DeploymentPlanID {
		return false
	}
	override := ref.task.Config.DeploymentOverride
	base := model.WorkflowDeploymentSnapshotBase(plan, override)
	target := base.DeploymentTarget
	planID, targetID := base.ID, base.DeploymentTargetID
	if base.Kind == model.DeploymentPlanKubernetes && (target == nil || model.HasWorkflowDeploymentOverride(override)) {
		planID, targetID = model.InlineDeploymentIdentity(ref.workflowID, ref.task.ID)
		if override != nil && override.DeploymentTarget != nil {
			selected := *override.DeploymentTarget
			if target != nil {
				selected.EnvironmentID = target.EnvironmentID
			}
			target = &selected
		}
		if base.DeploymentTarget != nil && target != nil && sameKubernetesLocation(base.DeploymentTarget, target) {
			targetID = base.DeploymentTargetID
		}
	} else if target != nil && target.HostIDs != nil {
		targetID = model.DeploymentHostNodeID(target.ID, record.HostID)
	}
	return planID == record.DeploymentPlanID && targetID == record.TargetID && savedLocationMatches(record, base.Kind, target, base.ServiceName)
}

func sameKubernetesLocation(a, b *model.DeploymentTarget) bool {
	return a.RuntimeID == b.RuntimeID && a.Namespace == b.Namespace && a.WorkloadName == b.WorkloadName && a.ContainerName == b.ContainerName
}

func savedLocationMatches(record *model.DeploymentRecord, kind model.DeploymentPlanKind, target *model.DeploymentTarget, serviceName string) bool {
	if target == nil || target.Platform != record.Platform || record.DeploymentPlanKind != "" && record.DeploymentPlanKind != kind {
		return false
	}
	if kind == model.DeploymentPlanKubernetes {
		return target.EnvironmentID == record.EnvironmentID && target.RuntimeID == record.RuntimeID && target.Namespace == record.Namespace &&
			target.WorkloadName == record.WorkloadName && target.ContainerName == record.ContainerName
	}
	if target.HostIDs != nil {
		if !slices.Contains(target.HostIDs, record.HostID) {
			return false
		}
	} else if target.HostID != "" && target.HostID != record.HostID || target.RuntimeID != "" && target.RuntimeID != record.RuntimeID {
		return false
	}
	if target.EnvironmentID != record.EnvironmentID {
		return false
	}
	switch kind {
	case model.DeploymentPlanCompose:
		return serviceName == "" || serviceName == record.ComposeService
	case model.DeploymentPlanDocker:
		return target.WorkloadName == "" || target.WorkloadName == record.WorkloadName
	}
	return true
}

// 同一实例可由多条流水线交替更新。只从该实例匹配不可变版本的成功发布恢复来源。
func (s *Service) attachRollbackSourceRefs(ctx context.Context, rows []LocationRecord) error {
	indices := make(map[string]int)
	var ids []string
	for i := range rows {
		row := &rows[i]
		if row.Operation != model.DeploymentRollback {
			continue
		}
		row.Ref, row.Trigger, row.SourceBranch, row.TargetBranch = "", "", "", ""
		row.CommitMessage = ""
		if row.Status != model.DeploymentSucceeded {
			continue
		}
		if row.RollbackSourceID != "" && row.WorkflowID != "" {
			ids = append(ids, row.ID)
			indices[row.ID] = i
		}
		row.WorkflowID, row.WorkflowName, row.TaskName = "", "", ""
	}
	for batch := range slices.Chunk(ids, 100) {
		var refs []struct {
			ID, RunID, NodeID, WorkflowID, WorkflowName, TaskName   string
			Ref, Trigger, SourceBranch, TargetBranch, CommitMessage string
		}
		query := s.db.WithContext(ctx).Model(&model.DeploymentRecord{}).
			Where("deployment_records.uuid IN ?", batch).
			Joins(`JOIN deployment_records AS src ON src.uuid = deployment_records.rollback_source_id
				AND src.application_id = deployment_records.application_id AND src.project_id = deployment_records.project_id
				AND src.department_id = deployment_records.department_id AND src.pipeline_run_id = deployment_records.pipeline_run_id`).
			Joins(`JOIN deployment_records AS prior ON prior.id = (
				SELECT MAX(d.id) FROM deployment_records AS d
				WHERE d.id < src.id AND d.status = ? AND d.operation = ?
				AND d.project_id = src.project_id AND d.department_id = src.department_id AND d.application_id = src.application_id
				AND d.deployment_plan_id = src.deployment_plan_id AND d.target_id = src.target_id
				AND d.platform = src.platform AND d.environment_id = src.environment_id AND d.runtime_id = src.runtime_id AND d.host_id = src.host_id
				AND d.namespace = src.namespace AND d.workload_name = src.workload_name AND d.kubernetes_uid = src.kubernetes_uid
				AND d.container_name = src.container_name AND d.compose_service = src.compose_service
				AND ((deployment_records.expected_image_id <> '' AND d.expected_image_id = deployment_records.expected_image_id)
				OR (deployment_records.artifact_id <> '' AND d.artifact_id = deployment_records.artifact_id AND d.image = deployment_records.image)
				OR (deployment_records.platform = ? AND d.image = deployment_records.image AND d.image LIKE '%@sha256:%')
				OR (deployment_records.deployment_plan_kind = ? AND d.command_digest = deployment_records.command_digest
					AND d.command_digest <> '' AND d.working_directory = src.working_directory))
			)`, model.DeploymentSucceeded, model.DeploymentRelease, model.DeploymentKubernetes, model.DeploymentPlanComposeStack).
			Joins(`JOIN pipeline_runs AS r ON r.uuid = prior.pipeline_run_id AND r.project_id = src.project_id
				AND r.department_id = src.department_id AND r.application_id = src.application_id AND r.workflow_id <> ''`).
			Joins(`LEFT JOIN release_workflows AS w ON w.uuid = r.workflow_id AND w.application_id = r.application_id
				AND w.project_id = r.project_id AND w.department_id = r.department_id`).
			Joins(`LEFT JOIN pipeline_node_runs AS n ON n.pipeline_run_id = r.uuid AND n.node_id = prior.workflow_node_id
				AND n.project_id = r.project_id AND n.department_id = r.department_id`)
		err := selectVersionCommit(query, "prior", `deployment_records.uuid AS id, r.uuid AS run_id, prior.workflow_node_id AS node_id,
				r.workflow_id, w.name AS workflow_name, n.name AS task_name,
				r.ref, r.trigger, r.source_branch, r.target_branch`).
			Scan(&refs).Error
		if err != nil {
			return err
		}
		for _, ref := range refs {
			row := &rows[indices[ref.ID]]
			row.restoredRunID, row.restoredNodeID = ref.RunID, ref.NodeID
			row.WorkflowID, row.WorkflowName, row.TaskName = ref.WorkflowID, ref.WorkflowName, ref.TaskName
			row.Ref, row.Trigger, row.SourceBranch, row.TargetBranch = ref.Ref, ref.Trigger, ref.SourceBranch, ref.TargetBranch
			row.CommitMessage = ref.CommitMessage
		}
	}
	return nil
}
