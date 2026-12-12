package dnsmanager

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"edo/internal/applifetime"
	"edo/internal/database"
	"edo/internal/model"
)

var (
	ErrPortSnapshot        = errors.New("正在等待本次部署的端口信息")
	ErrTaskBinding         = errors.New("此任务已绑定其他域名或部署目标，请先释放原域名")
	ErrTaskPort            = errors.New("请在本次部署发布的 TCP 端口中指定一个可用端口")
	ErrTaskDeployment      = errors.New("指定任务在本次运行中没有可用的成功部署")
	ErrWorkflowUnavailable = errors.New("流水线不存在或不可用")
)

// ValidateDomainTask 核对配置本身。可用区域、主机和真实发布端口在执行时再次确认。
func ValidateDomainTask(cfg *model.WorkflowDomainConfig) error {
	if cfg == nil || !validLabel(cfg.Label) {
		return ErrLabel
	}
	if len(cfg.DomainID) != 36 || uuid.Validate(cfg.DomainID) != nil {
		return ErrUnavailable
	}
	if len(cfg.DeployNodeID) == 0 || len(cfg.DeployNodeID) > 64 {
		return ErrTaskDeployment
	}
	if cfg.Port < 0 || cfg.Port > 65535 || len(cfg.Service) > 128 || cfg.HostID != "" && (len(cfg.HostID) != 36 || uuid.Validate(cfg.HostID) != nil) {
		return ErrTaskPort
	}
	return nil
}

func TaskError(err error) string {
	for _, e := range []error{ErrPortSnapshot, ErrTaskBinding, ErrTaskPort, ErrTaskDeployment} {
		if errors.Is(err, e) {
			return e.Error()
		}
	}
	if msg := RegistrationError(err); msg != "" {
		return msg
	}
	return "注册域名失败，请检查自动注册设置和部署结果"
}

// RegisterWorkflowDomain 仅登记期望状态。外部操作由通用域名控制器领取，避免在事务内等待网关。
func (s *Service) RegisterWorkflowDomain(ctx context.Context, run model.PipelineRun, node model.WorkflowNode, deployNodeID, actor string) (model.ApplicationDomain, error) {
	var b model.ApplicationDomain
	cfg := node.Config.Domain
	if err := ValidateDomainTask(cfg); err != nil {
		return b, err
	}
	scope, ok := database.DepartmentScopeFromContext(ctx)
	if !ok || run.ProjectID == "" || run.ProjectID != scope.ProjectID || run.DepartmentID != scope.DepartmentID ||
		run.WorkflowID == "" || run.ID == "" || run.ExecutionJobID == "" || actor == "" || scope.UserID != actor ||
		run.AccessProjectID != "" || run.ApplicationProjectAssignmentID != "" || node.ID == "" || node.Type != model.WorkflowNodeRegisterDomain || node.Disabled || deployNodeID == "" {
		return b, ErrUnavailable
	}
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		lock := clause.Locking{Strength: "UPDATE"}
		var app model.Application
		if err := tx.Clauses(lock).Select("uuid", "project_id", "department_id", "is_active").Where("uuid = ? AND project_id = ? AND department_id = ?", run.ApplicationID, run.ProjectID, run.DepartmentID).Take(&app).Error; err != nil {
			return errors.Join(ErrInactive, err)
		}
		if !app.IsActive {
			return ErrInactive
		}
		if err := applifetime.CheckActive(tx, app.ID); err != nil {
			return err
		}
		// 任务移除、流水线删除与登记共用应用锁，迟到的运行不得重新创建已回收的绑定。
		var workflow model.ReleaseWorkflow
		if err := tx.Select("uuid", "stages").Where("uuid = ? AND application_id = ? AND project_id = ?", run.WorkflowID, app.ID, app.ProjectID).Take(&workflow).Error; err != nil {
			return errors.Join(ErrVersion, err)
		}
		if !currentDomainTask(workflow.Stages, node) {
			return ErrVersion
		}
		var current model.PipelineRun
		if err := tx.Clauses(lock).Select("uuid").Where("uuid = ? AND application_id = ? AND workflow_id = ? AND project_id = ? AND status = ? AND stage <> ?", run.ID, app.ID, workflow.ID, app.ProjectID, model.PipelineRunRunning, "stopping").Take(&current).Error; err != nil {
			return errors.Join(ErrVersion, err)
		}
		var states []model.PipelineNodeRun
		if err := tx.Select("node_id", "type", "status", "deployment_id", "job_id").Where("pipeline_run_id = ? AND project_id = ? AND department_id = ? AND node_id IN ?", run.ID, run.ProjectID, run.DepartmentID, []string{node.ID, deployNodeID}).Find(&states).Error; err != nil {
			return err
		}
		var deploymentID string
		var executing bool
		for _, state := range states {
			if state.NodeID == deployNodeID && state.Type == model.WorkflowNodeDeploy && state.Status == model.PipelineRunSucceeded {
				deploymentID = state.DeploymentID
			}
			if state.NodeID == node.ID && state.Type == node.Type && state.JobID == run.ExecutionJobID && state.Status == model.PipelineRunRunning {
				executing = true
			}
		}
		if !executing || deploymentID == "" {
			return ErrTaskDeployment
		}
		var d model.DNSDomain
		if err := tx.Clauses(lock).Select("uuid", "account_id", "is_active", "name", "department_id").Preload("Account", registrationAccount).Where("uuid = ? AND department_id = ?", cfg.DomainID, app.DepartmentID).Take(&d).Error; err != nil {
			return errors.Join(ErrUnavailable, err)
		}
		var p model.DomainRegistrationPolicy
		if err := tx.Where("domain_id = ? AND project_id = ? AND department_id = ?", d.ID, app.ProjectID, app.DepartmentID).Take(&p).Error; err != nil {
			return errors.Join(ErrUnavailable, err)
		}
		if !d.Account.IsActive || !d.IsActive || d.Account.DepartmentID != d.DepartmentID {
			return ErrUnavailable
		}
		name := cfg.Label + "." + policyName(d, p)
		if !validDomainName(name) || len(name) > 237 || name == p.RecordValue {
			return ErrLabel
		}
		var saved model.ApplicationDomain
		if err := tx.Clauses(lock).Where("project_id = ? AND application_id = ? AND workflow_id = ? AND node_id = ?", run.ProjectID, app.ID, run.WorkflowID, node.ID).Find(&saved).Error; err != nil {
			return err
		}
		if saved.ID == "" && !p.Enabled {
			return ErrUnavailable
		}
		if saved.ID != "" && (saved.Status == "releasing" || saved.DomainID != d.ID || saved.Name != name || saved.DeployNodeID != deployNodeID) {
			return ErrTaskBinding
		}
		b = model.ApplicationDomain{ProjectID: app.ProjectID, DepartmentID: app.DepartmentID, ApplicationID: app.ID, WorkflowID: run.WorkflowID, NodeID: node.ID, PipelineRunID: run.ID, DeployNodeID: deployNodeID, DeploymentID: deploymentID, DomainID: d.ID, Name: name, RequestedBy: actor}
		targets, incomplete, err := s.deploymentTargets(tx, app.ProjectID, app.ID, &b)
		if err != nil {
			return err
		}
		if incomplete {
			return ErrPortSnapshot
		}
		var candidates []target
		for _, t := range targets {
			if cfg.HostID != "" && cfg.HostID != t.hostID || cfg.Port != 0 && cfg.Port != t.port || cfg.Service != "" && t.service != cfg.Service {
				continue
			}
			if deployNodeID != cfg.DeployNodeID && model.DeploymentHostNodeID(cfg.DeployNodeID, t.hostID) != deployNodeID {
				return ErrTaskDeployment
			}
			candidates = append(candidates, t)
		}
		t, ok := selectTarget(candidates, "", p)
		if !ok {
			if len(candidates) == 1 && candidates[0].local && p.LocalUpstreamHost == "" {
				return ErrLocalAddress
			}
			return ErrTaskPort
		}
		now := time.Now().UTC()
		if saved.ID != "" {
			if saved.TargetID != t.ID || saved.Upstream != t.upstream || saved.SourceEnvironmentID != t.environmentID {
				return ErrTaskBinding
			}
			if saved.Status == "active" && saved.DeploymentID == deploymentID {
				b = saved
				return nil
			}
			if saved.ClaimUntil != nil && saved.ClaimUntil.After(now) {
				if saved.DeploymentID != deploymentID {
					return ErrPortSnapshot
				}
				b = saved
				return nil
			}
			updates := map[string]any{"pipeline_run_id": run.ID, "deployment_id": deploymentID, "requested_by": actor}
			saved.DeploymentID, saved.PipelineRunID, saved.RequestedBy = deploymentID, run.ID, actor
			if saved.Status == "failed" {
				saved.Status, saved.Message = "pending", "正在重新配置域名"
				updates["status"], updates["message"], updates["next_attempt"] = saved.Status, saved.Message, now
			}
			b = saved
			return tx.Model(&saved).Updates(updates).Error
		}
		b.ID, b.NextAttempt, b.Status, b.Message = uuid.NewString(), now, "pending", "正在配置域名"
		b.TargetID, b.SourcePlanID, b.SourceTargetID, b.Upstream, b.SourceEnvironmentID = t.ID, t.planID, t.targetID, t.upstream, t.environmentID
		b.URL = "http://" + name
		if p.TLS {
			b.URL = "https://" + name
		}
		insert := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&b)
		if insert.Error != nil {
			return insert.Error
		}
		if insert.RowsAffected != 1 {
			return ErrBinding
		}
		return nil
	})
	return b, err
}

func currentDomainTask(stages []model.WorkflowStage, expected model.WorkflowNode) bool {
	deployed := false
	for _, stage := range stages {
		found := false
		for _, task := range stage.Tasks {
			if task.Disabled {
				continue
			}
			if task.ID == expected.ID {
				return deployed && task.Type == model.WorkflowNodeRegisterDomain && task.Config.Domain != nil && *task.Config.Domain == *expected.Config.Domain
			}
			if task.ID == expected.Config.Domain.DeployNodeID && task.Type == model.WorkflowNodeDeploy {
				found = true
			}
		}
		deployed = deployed || found
	}
	return false
}
