package pipeline

import (
	"context"
	"errors"
	"slices"
	"strings"
	"time"

	"gorm.io/gorm"

	"edo/internal/access"
	"edo/internal/applifetime"
	"edo/internal/cicd"
	"edo/internal/database"
	dnsmanager "edo/internal/dns"
	"edo/internal/model"
)

type DomainTaskPayload struct {
	PipelineRunID  string `json:"pipeline_run_id"`
	WorkflowNodeID string `json:"workflow_node_id"`
}

type domainRegistrar interface {
	RegisterWorkflowDomain(context.Context, model.PipelineRun, model.WorkflowNode, string, string) (model.ApplicationDomain, error)
}

func (s *Service) ConfigureDomainRegistration(registrar domainRegistrar) { s.domains = registrar }

func normalizeDomainTask(node *model.WorkflowNode) error {
	cfg := node.Config.Domain
	if node.Type != model.WorkflowNodeRegisterDomain {
		if cfg != nil {
			return ErrInvalidWorkflow
		}
		return nil
	}
	if cfg == nil {
		return ErrInvalidWorkflow
	}
	cfg.DomainID = strings.TrimSpace(cfg.DomainID)
	cfg.DeployNodeID = strings.TrimSpace(cfg.DeployNodeID)
	cfg.HostID = strings.TrimSpace(cfg.HostID)
	cfg.Service = strings.TrimSpace(cfg.Service)
	cfg.Label = strings.ToLower(strings.TrimSpace(cfg.Label))
	if err := dnsmanager.ValidateDomainTask(cfg); err != nil {
		return err
	}
	node.Config = model.WorkflowNodeConfig{Domain: cfg, Description: node.Config.Description, Notifications: node.Config.Notifications}
	return nil
}

func domainDeploymentKind(kind model.DeploymentPlanKind) bool {
	return kind == model.DeploymentPlanDocker || kind == model.DeploymentPlanCompose || kind == model.DeploymentPlanComposeStack
}

func (s *Service) domainTaskIssues(ctx context.Context, app *model.Application, stages []model.WorkflowStage, plans map[string]model.DeploymentPlan, targets map[string]model.DeploymentTarget) []WorkflowIssue {
	if !workflowHasTaskType(stages, model.WorkflowNodeRegisterDomain) {
		return nil
	}
	allowed := map[string]bool{}
	owner := app != nil && access.ApplicationExecutionAccessFromContext(ctx) == (access.ApplicationExecutionAccess{})
	if owner {
		var ids []string
		for _, node := range workflowTasks(stages) {
			if node.Type == model.WorkflowNodeRegisterDomain && node.Config.Domain != nil {
				ids = append(ids, node.Config.Domain.DomainID)
			}
		}
		var active []string
		if err := s.db.WithContext(ctx).Model(&model.DomainRegistrationPolicy{}).Where("project_id = ? AND department_id = ? AND enabled = ? AND domain_id IN ?", app.ProjectID, app.DepartmentID, true, ids).Pluck("domain_id", &active).Error; err != nil {
			s.logger.ErrorContext(ctx, "查询流水线可用自动注册配置失败", "operation", "workflow_domain_policy", "application_id", app.ID, "err", err)
		}
		for _, id := range active {
			allowed[id] = true
		}
	}
	prior := map[string]model.WorkflowNode{}
	labels := map[string]bool{}
	var issues []WorkflowIssue
	for _, stage := range stages {
		for _, node := range stage.Tasks {
			if node.Type != model.WorkflowNodeRegisterDomain {
				continue
			}
			check := func() string {
				cfg := node.Config.Domain
				if !owner {
					return "请在应用所属项目的流水线中配置注册域名任务"
				}
				if err := dnsmanager.ValidateDomainTask(cfg); err != nil {
					return dnsmanager.TaskError(err)
				}
				if !allowed[cfg.DomainID] {
					return dnsmanager.ErrUnavailable.Error()
				}
				deploy, found := prior[cfg.DeployNodeID]
				plan, known := plans[workflowDeploymentPlanKey(deploy)]
				if !found || !known || !domainDeploymentKind(plan.Kind) {
					return "请选择前序阶段已启用的 Docker 或 Compose 部署任务"
				}
				t := targets[plan.DeploymentTargetID]
				if len(t.HostIDs) > 1 && cfg.HostID == "" {
					return "请选择接收域名流量的部署主机"
				}
				if cfg.HostID != "" && (len(t.HostIDs) > 0 && !slices.Contains(t.HostIDs, cfg.HostID) || len(t.HostIDs) == 0 && t.HostID != cfg.HostID) {
					return "所选主机不属于此部署任务"
				}
				key := cfg.DomainID + "/" + cfg.Label
				if labels[key] {
					return "同一域名不能重复注册"
				}
				labels[key] = true
				return ""
			}
			if message := check(); message != "" {
				issues = append(issues, WorkflowIssue{Code: "invalid_domain_task", Message: message, StageID: stage.ID, NodeID: node.ID})
			}
		}
		for _, node := range stage.Tasks {
			if node.Type == model.WorkflowNodeDeploy && !node.Disabled {
				prior[node.ID] = node
			}
		}
	}
	return issues
}

// 仅在移除任务或删除流水线时回收，停用任务和关闭注册开关均不影响已有路由。
func releaseRemovedDomainTasks(tx *gorm.DB, workflow model.ReleaseWorkflow, next []model.WorkflowStage, now time.Time) error {
	keep := map[string]bool{}
	for _, node := range workflowTasks(next) {
		if node.Type == model.WorkflowNodeRegisterDomain {
			keep[node.ID] = true
		}
	}
	var removed []string
	for _, node := range workflowTasks(workflow.Stages) {
		if node.Type == model.WorkflowNodeRegisterDomain && !keep[node.ID] {
			removed = append(removed, node.ID)
		}
	}
	if len(removed) == 0 {
		return nil
	}
	return applifetime.MarkDomainReleasing(tx.Where("workflow_id = ? AND node_id IN ?", workflow.ID, removed), workflow.ApplicationID, now)
}

// 部署组在运行快照里按主机拆分。只接受身份匹配的唯一前序任务，不依赖任务名或执行顺序。
func domainDeploymentNode(snapshot *workflowSnapshot, node model.WorkflowNode) (string, error) {
	cfg := node.Config.Domain
	if err := dnsmanager.ValidateDomainTask(cfg); err != nil {
		return "", err
	}
	var candidates []string
	for _, stage := range snapshot.Stages {
		for _, task := range stage.Tasks {
			if task.ID == node.ID {
				if len(candidates) != 1 {
					return "", dnsmanager.ErrTaskDeployment
				}
				return candidates[0], nil
			}
		}
		for _, task := range stage.Tasks {
			if task.Type != model.WorkflowNodeDeploy || task.Disabled {
				continue
			}
			id := cfg.DeployNodeID
			if host := task.Config.ExecutionHostID; host != "" {
				id = model.DeploymentHostNodeID(id, host)
			}
			if task.ID != id {
				continue
			}
			t, ok := snapshot.DeploymentTargets[id]
			if !ok || t.HostID == "" || cfg.HostID != "" && cfg.HostID != t.HostID || !domainDeploymentKind(snapshot.DeploymentPlans[id].Kind) {
				continue
			}
			candidates = append(candidates, id)
		}
	}
	return "", dnsmanager.ErrTaskDeployment
}

func (s *Service) ExecuteDomainTask(ctx context.Context, payload DomainTaskPayload, jobID string) error {
	return s.withRunCancellation(ctx, payload.PipelineRunID, jobID, func(ctx context.Context) error { return s.executeDomainTask(ctx, payload, jobID) })
}

func (s *Service) executeDomainTask(ctx context.Context, payload DomainTaskPayload, jobID string) error {
	defer s.realtime.Changed(ctx, "pipeline_runs", payload.PipelineRunID)
	run, found, err := s.loadNodeExecution(ctx, payload.PipelineRunID, jobID, payload.WorkflowNodeID)
	if errors.Is(err, errPipelineExecutionComplete) || err == nil && !found {
		return nil
	}
	if err != nil {
		s.logger.ErrorContext(ctx, "读取注册域名任务失败", "operation", "workflow_domain_load", "pipeline_run_id", payload.PipelineRunID, "job_id", jobID, "err", err)
		return err
	}
	ctx = withRunApplicationExecutionAccess(ctx, *run)
	fail := func(message string, cause error) error {
		s.logger.ErrorContext(ctx, "注册域名任务失败", "operation", "workflow_domain_register", "pipeline_run_id", run.ID, "node_id", payload.WorkflowNodeID, "err", cause)
		// 运行日志可被项目成员读取，不附带服务商或数据库的原始错误。
		return s.finishNodeFailure(ctx, failureStateForRun(*run), false, message, errors.New(message))
	}
	snapshot, err := parseWorkflowSnapshot(run)
	if err != nil {
		return fail("读取流水线任务失败", err)
	}
	node, ok := workflowFindNode(snapshot.Source, snapshot.Stages, payload.WorkflowNodeID)
	if !ok || node.Type != model.WorkflowNodeRegisterDomain || s.domains == nil {
		return fail("注册域名任务不可用", ErrPipelineExecutionConfig)
	}
	ctx = withPipelineNodeLog(ctx, node.ID, node.Name)
	if access.RunApplicationExecutionAccess(*run) != (access.ApplicationExecutionAccess{}) {
		return fail("请在应用所属项目中执行注册域名任务", cicd.ErrExecutionAuthorization)
	}
	deployID, err := domainDeploymentNode(snapshot, node)
	if err != nil {
		return fail(dnsmanager.TaskError(err), err)
	}
	if err := s.updateNodePhase(ctx, run, "register_domain", "正在核对部署实例和域名"); err != nil {
		return fail("更新注册域名任务状态失败", err)
	}
	scope, _ := database.DepartmentScopeFromContext(ctx)
	scope.UserID = snapshot.AuthorityID
	ctx = database.WithDepartmentScope(ctx, scope)
	waitCtx, cancel := context.WithTimeout(ctx, 9*time.Minute)
	defer cancel()
	tick := time.NewTicker(2 * time.Second)
	defer tick.Stop()
	var binding model.ApplicationDomain
	for {
		if binding.ID == "" {
			if err := s.requirePipelineExecutionPermission(waitCtx, *run, *snapshot); err != nil {
				return fail("流水线执行授权已失效", err)
			}
			b, err := s.domains.RegisterWorkflowDomain(waitCtx, *run, node, deployID, snapshot.AuthorityID)
			if err == nil {
				binding = b
				if b.Status != "active" {
					s.appendRunLog(ctx, run.ID, "register_domain", "info", "等待域名解析和网关配置生效："+b.Name)
				}
			} else if !errors.Is(err, dnsmanager.ErrPortSnapshot) {
				return fail(dnsmanager.TaskError(err), err)
			}
		} else {
			var current model.ApplicationDomain
			err := s.db.WithContext(waitCtx).Select("status", "message").Where("uuid = ? AND project_id = ? AND application_id = ? AND workflow_id = ? AND node_id = ? AND pipeline_run_id = ?", binding.ID, run.ProjectID, run.ApplicationID, run.WorkflowID, node.ID, run.ID).Take(&current).Error
			if err != nil {
				return fail("域名绑定已变化，请查看当前域名状态", err)
			}
			binding.Status, binding.Message = current.Status, current.Message
		}
		switch binding.Status {
		case "active":
			s.appendRunLog(ctx, run.ID, "register_domain", "success", "域名已生效："+binding.URL)
			return s.completeNodeExecution(ctx, *run, node, nil, nil)
		case "failed":
			return fail(binding.Message, errors.New("自动注册未生效"))
		case "releasing":
			return fail("域名正在释放", dnsmanager.ErrTaskBinding)
		}
		select {
		case <-waitCtx.Done():
			if binding.ID == "" {
				return fail("未能及时获取本次部署的端口，请检查部署实例", waitCtx.Err())
			}
			return fail("等待域名生效超时，请查看域名状态", waitCtx.Err())
		case <-tick.C:
		}
	}
}
