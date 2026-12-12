package dnsmanager

import (
	"errors"
	"testing"
	"time"

	"edo/internal/model"
	"github.com/google/uuid"
)

type workflowDomainRun struct {
	workflow model.ReleaseWorkflow
	run      model.PipelineRun
	node     model.WorkflowNode
	deploy   model.DeploymentRecord
}

func (f *domainFixture) workflowRun(t *testing.T, label string, port int, workflowID string, published ...int) workflowDomainRun {
	t.Helper()
	node := model.WorkflowNode{ID: "register", Name: "注册域名", Type: model.WorkflowNodeRegisterDomain, Config: model.WorkflowNodeConfig{Domain: &model.WorkflowDomainConfig{Label: label, DomainID: f.domain.ID, DeployNodeID: "publish", Port: port}}}
	stages := []model.WorkflowStage{{ID: "a", Tasks: []model.WorkflowNode{{ID: "publish", Type: model.WorkflowNodeDeploy}}}, {ID: "b", Tasks: []model.WorkflowNode{node}}}
	w := model.ReleaseWorkflow{ID: workflowID, Name: label, Stages: stages, ProjectID: f.app.ProjectID, DepartmentID: f.app.DepartmentID, ApplicationID: f.app.ID}
	if w.ID == "" {
		w.ID = uuid.NewString()
		mustDomain(t, f.db.Create(&w).Error)
	}
	run := model.PipelineRun{ID: uuid.NewString(), ApplicationID: f.app.ID, WorkflowID: w.ID, ProjectID: f.app.ProjectID, DepartmentID: f.app.DepartmentID, Status: model.PipelineRunRunning, CurrentNodeID: node.ID, ExecutionJobID: uuid.NewString(), Stage: "register_domain"}
	mustDomain(t, f.db.Create(&run).Error)
	plan, target := model.InlineDeploymentIdentity(w.ID, "publish")
	deploy := model.DeploymentRecord{ID: uuid.NewString(), ProjectID: run.ProjectID, DepartmentID: run.DepartmentID, ApplicationID: run.ApplicationID, PipelineRunID: run.ID, WorkflowNodeID: "publish", DeploymentPlanID: plan, TargetID: target, EnvironmentID: w.ID, HostID: f.host.ID, DeploymentPlanKind: model.DeploymentPlanDocker, WorkloadName: "web", Status: model.DeploymentSucceeded, Operation: model.DeploymentRelease}
	if len(published) == 0 {
		published = []int{8080, 9000}
	}
	for _, p := range published {
		deploy.DockerConfig.PortMappings = append(deploy.DockerConfig.PortMappings, model.DockerPortMapping{HostPort: p, ContainerPort: 80, Protocol: "tcp"})
	}
	mustDomain(t, f.db.Create(&deploy).Error)
	states := []model.PipelineNodeRun{
		{ID: uuid.NewString(), ProjectID: run.ProjectID, DepartmentID: run.DepartmentID, PipelineRunID: run.ID, NodeID: deploy.WorkflowNodeID, Type: model.WorkflowNodeDeploy, DeploymentID: deploy.ID, Status: model.PipelineRunSucceeded},
		{ID: uuid.NewString(), ProjectID: run.ProjectID, DepartmentID: run.DepartmentID, PipelineRunID: run.ID, NodeID: node.ID, Type: node.Type, Status: model.PipelineRunRunning, JobID: run.ExecutionJobID},
	}
	mustDomain(t, f.db.Create(&states).Error)
	return workflowDomainRun{w, run, node, deploy}
}

func (f *domainFixture) registerTask(r workflowDomainRun) (model.ApplicationDomain, error) {
	return f.RegisterWorkflowDomain(f.ctx, r.run, r.node, r.deploy.WorkflowNodeID, "admin")
}

func TestWorkflowDomainExactDeploymentAndIdempotence(t *testing.T) {
	f := newDomainFixture(t, false)
	test := f.workflowRun(t, "test", 8080, "")
	release := f.workflowRun(t, "prod", 9000, "")
	first, err := f.registerTask(test)
	mustDomain(t, err)
	if first.Name != "test.demo.example.com" || first.DeploymentID != test.deploy.ID || first.Upstream != "http://192.0.2.20:8080" || first.SourceEnvironmentID != test.deploy.EnvironmentID {
		t.Fatalf("未使用测试环境对应的成功部署：%+v", first)
	}
	mustDomain(t, f.run(t, first))
	second, err := f.registerTask(release)
	mustDomain(t, err)
	if second.ID == first.ID || second.DeploymentID != release.deploy.ID || second.Upstream != "http://192.0.2.20:9000" {
		t.Fatal("同一应用的不同流水线串用绑定或部署目标")
	}
	again, err := f.registerTask(test)
	mustDomain(t, err)
	if again.ID != first.ID || again.Status != "active" {
		t.Fatal("重复投递未复用本任务的现有域名")
	}
	view, err := f.WorkflowDomains(f.ctx, f.app.ProjectID, f.app.ID, release.workflow.ID)
	mustDomain(t, err)
	if len(view.Bindings) != 1 || view.Bindings[0].ID != second.ID {
		t.Fatal("工作流可见其他工作流的域名")
	}
	list, err := f.Summaries(f.ctx, []model.Application{f.app})
	mustDomain(t, err)
	if len(list[f.app.ID].Bindings) != 2 {
		t.Fatal("应用摘要未保留多个域名")
	}
	if err := f.ChangeBinding(f.ctx, f.app.ProjectID, f.app.ID, second.ID, first.TargetID, false); !errors.Is(err, ErrTarget) {
		t.Fatalf("允许请求绕开任务更换部署对象：%v", err)
	}
	redeployed := f.workflowRun(t, "test", 8080, test.workflow.ID)
	mustDomain(t, f.run(t, first))
	updated, err := f.registerTask(redeployed)
	mustDomain(t, err)
	if updated.ID != first.ID || updated.DeploymentID != redeployed.deploy.ID || updated.Status != "active" || f.applied != 1 {
		t.Fatal("重发后绑定未复用，或仍引用上次部署")
	}
	if _, err := f.registerTask(test); !errors.Is(err, ErrTaskDeployment) {
		t.Fatalf("旧任务重新接管了当前部署：%v", err)
	}
	f.change(t, second, true)
	if _, err := f.registerTask(release); !errors.Is(err, ErrTaskBinding) {
		t.Fatalf("释放中允许重复注册：%v", err)
	}
	mustDomain(t, f.run(t, second))
	if b := f.binding(t); b.ID != first.ID || b.Status != "active" {
		t.Fatal("释放影响了同应用其他流水线")
	}
	mustDomain(t, f.db.Model(&redeployed.deploy).Update("runtime_deleted_at", time.Now().UTC()).Error)
	mustDomain(t, f.run(t, updated))
	if f.binding(t).Status != "releasing" {
		t.Fatal("已删除部署的域名未进入回收")
	}
}

func TestWorkflowDomainRefusesMissingConflictingOrStaleResources(t *testing.T) {
	f := newDomainFixture(t, false)
	noPort := f.workflowRun(t, "many", 0, "")
	if _, err := f.registerTask(noPort); !errors.Is(err, ErrTaskPort) {
		t.Fatalf("多个端口不得猜测：%v", err)
	}
	for _, label := range []string{"", "*", "bad.name", "-invalid"} {
		noPort.node.Config.Domain.Label = label
		if _, err := f.registerTask(noPort); !errors.Is(err, ErrLabel) {
			t.Fatalf("无效标签被接受：%q %v", label, err)
		}
	}
	invalid := f.workflowRun(t, "stale", 8080, "")
	mustDomain(t, f.db.Model(&invalid.deploy).Update("status", model.DeploymentFailed).Error)
	if _, err := f.registerTask(invalid); !errors.Is(err, ErrTaskDeployment) {
		t.Fatalf("失败部署被错误选择：%v", err)
	}
	mustDomain(t, f.db.Model(&invalid.deploy).Updates(map[string]any{"status": model.DeploymentSucceeded, "pipeline_run_id": noPort.run.ID}).Error)
	if _, err := f.registerTask(invalid); !errors.Is(err, ErrTaskDeployment) {
		t.Fatalf("其他运行记录被错误选择：%v", err)
	}
	mustDomain(t, f.db.Model(&invalid.deploy).Updates(map[string]any{"pipeline_run_id": invalid.run.ID, "application_id": uuid.NewString()}).Error)
	if _, err := f.registerTask(invalid); !errors.Is(err, ErrTaskDeployment) {
		t.Fatalf("其他应用的部署被错误选择：%v", err)
	}
	conflict := f.workflowRun(t, "taken", 8080, "")
	if _, err := f.registerTask(conflict); err != nil {
		t.Fatal(err)
	}
	repeat := f.workflowRun(t, "taken", 8080, "")
	if _, err := f.registerTask(repeat); !errors.Is(err, ErrBinding) {
		t.Fatalf("其他任务抢用了已绑定的域名：%v", err)
	}
	mustDomain(t, f.db.Delete(&repeat.workflow).Error)
	if _, err := f.registerTask(repeat); !errors.Is(err, ErrVersion) {
		t.Fatalf("流水线删除后签发了域名：%v", err)
	}
	mustDomain(t, f.SavePolicy(f.ctx, f.domain.ID, PolicyInput{Enabled: false, Version: 1}))
	disabled := f.workflowRun(t, "closed", 8080, "")
	if _, err := f.registerTask(disabled); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("关闭自动注册后仍发放新域名：%v", err)
	}
	if _, err := f.registerTask(conflict); err != nil {
		t.Fatalf("关闭自动注册破坏了原绑定：%v", err)
	}
}
