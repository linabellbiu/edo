package pipeline

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"edo/internal/cicd"
	"edo/internal/configfile"
	"edo/internal/database"
	"edo/internal/deployment"
	"edo/internal/model"
)

// 同一份已保存的方案分别用普通流水线执行者、获配置使用权的执行者及撤权后的身份运行。
func TestAppConfigDeploymentUse(t *testing.T) {
	s, db, manager, repo := newPipelineTestService(t)
	owner := deliveryTestContext()
	authorizeRegistryTestActors(t, s, "admin")
	app, err := s.CreateApplication(owner, "admin", ApplicationInput{Name: "config_example", RepositoryID: repo})
	if err != nil {
		t.Fatal(err)
	}
	const actor = "config-operator"
	configurePipelineExecutionTestAuthority(t, s, app.ProjectID, app.DepartmentID, actor)
	s.deployments.ConfigureReleaseVariables(manager, s.deliveryAccess)
	ctx := database.WithDepartmentScope(t.Context(), database.DepartmentScope{ProjectID: app.ProjectID, DepartmentID: app.DepartmentID, UserID: actor})
	if err := db.Create(&model.UserPermission{UserID: actor, Permission: "image_registry.execute", Effect: model.PermissionAllow}).Error; err != nil {
		t.Fatal(err)
	}
	target := deploymentPlanTargetInput(t, s, model.DeploymentTarget{
		Name: "验证主机", Platform: model.DeploymentSSH, EnvironmentID: "config-group",
		HostID: "config-host", WorkingDirectory: "/srv/example",
	})
	if err := db.WithContext(owner).Create(&model.HostCapability{HostID: target.HostID, Kind: model.HostCapabilityDocker, Status: model.HostCapabilityReady}).Error; err != nil {
		t.Fatal(err)
	}

	save := func(name, kind, group, value string, auto bool) string {
		t.Helper()
		row, err := s.Delivery().SaveVariable(owner, "admin", "", cicd.VariableInput{
			Name: name, ApplicationID: app.ID, EnvironmentID: group, Usage: "deploy", Kind: kind,
			IsSecret: true, IsActive: true, Value: &value, AutoDeploy: &auto,
		})
		if err != nil {
			t.Fatal(err)
		}
		return row.ID
	}
	// 同名 env 文本按整条记录选用。逐条添加的其他名称仍可使用通用配置。
	save("APPLICATION_ENVIRONMENT", "env_text", "", "APP_MODE=common\nCOMMON_ONLY=default", true)
	save("REGION", "env", "", "east", true)
	groupID := save("APPLICATION_ENVIRONMENT", "env_text", target.EnvironmentID, "APP_MODE=group-only", true)
	envID := save("release.env", "config_env", target.EnvironmentID, "APP_PORT=7135\nFILE_ONLY=unused-value\n", false)
	yamlID := save("settings.yaml", "config_yaml", "", "limit: 37\n", false)
	save("not-selected.ini", "config_ini", "", "[server]\nport=9459\n", false)

	execution := savedRegistryExecutionForTest(t, s, "")
	execution.Compose = &model.ComposeDeploymentSettings{TagVariable: "${EDO_IMAGE_TAG}"}
	execution.DeploymentInputVersion = 1
	execution.DeploymentInputs = []model.DeploymentInput{
		{Kind: "configuration", ConfigurationID: envID, Path: "prod/.env"},
		{Kind: "configuration", ConfigurationID: yamlID, Path: "app.yaml"},
	}
	execution.DeploymentParameters = "--env-file prod/.env"
	const source = `services:
  api:
    image: alpine:3.22
    command: ["sleep", "120"]
    environment:
      HTTP_PORT: ${APP_PORT}
    volumes:
      - ${EDO_APP_CONFIG_PATH}/app.yaml:/etc/app.yaml:ro
`
	plan, err := s.CreateDeploymentPlan(owner, "admin", DeploymentPlanInput{
		Name: "配置部署验证", Kind: model.DeploymentPlanComposeStack, ComposeYAML: source,
		ExecutionConfig: execution, DeploymentTarget: target,
	})
	if err != nil {
		t.Fatal(err)
	}
	workflow, err := s.GetWorkflow(owner, app.ID)
	if err != nil {
		t.Fatal(err)
	}
	trigger := model.WorkflowNode{ID: "source", Name: "代码源", Type: model.WorkflowNodeTrigger, Config: model.WorkflowNodeConfig{Events: []string{"manual"}, Branch: "main"}}
	node := model.WorkflowNode{ID: "publish", Name: "主机部署", Type: model.WorkflowNodeDeploy, Config: model.WorkflowNodeConfig{DeploymentPlanID: plan.ID}}
	saved, err := s.SaveWorkflow(owner, app.ID, "admin", WorkflowInput{
		SchemaVersion: model.WorkflowSchemaVersion, Name: workflow.Workflow.Name, Revision: workflow.Workflow.Revision,
		Activate: true, Source: trigger, Stages: []model.WorkflowStage{{ID: "deploy", Name: "部署", Tasks: []model.WorkflowNode{node}}},
	})
	if err != nil || !saved.Valid {
		t.Fatalf("保存部署任务失败 %v", err)
	}
	resolve := func() (*model.PipelineRun, error) {
		return s.newResolvedWorkflowRun(ctx, app, saved.Workflow, trigger, "manual", "refs/heads/main", strings.Repeat("a", 40), actor, "", time.Now())
	}
	assertBlocked := func() {
		t.Helper()
		denied, err := resolve()
		snap := assertTaskFailureCannotExecute(t, s, denied, err, node.ID)
		if len(snap.VariableBindings[node.ID]) != 0 || len(snap.ConfigurationBindings[node.ID]) != 0 {
			t.Fatal("未授权的部署任务不应绑定配置")
		}
	}
	assertBlocked()
	grant := model.UserPermission{UserID: actor, Permission: "delivery_variable.execute", Effect: model.PermissionAllow}
	if err := db.Create(&grant).Error; err != nil {
		t.Fatal(err)
	}
	for _, code := range []string{"delivery_variable.read", "delivery_variable.reveal", "delivery_variable.update"} {
		if !errors.Is(s.CheckDeliveryPermission(ctx, actor, code), cicd.ErrExecutionAuthorization) {
			t.Fatalf("执行角色不应获得 %s", code)
		}
	}
	run, err := resolve()
	if err != nil {
		t.Fatal(err)
	}
	snap, err := parseWorkflowSnapshot(run)
	if err != nil {
		t.Fatal(err)
	}
	if len(snap.TaskFailures) != 0 {
		t.Fatal("获权后部署仍被阻止")
	}
	for _, marker := range []string{"group-only", "unused-value", "limit: 37", "port=9459"} {
		if strings.Contains(run.WorkflowSnapshot, marker) {
			t.Fatal("运行快照保存了配置正文")
		}
	}
	bindings := snap.VariableBindings[node.ID]
	hasGroup := slices.ContainsFunc(bindings, func(b model.DeliveryVariableBinding) bool { return b.VariableID == groupID })
	if len(bindings) != 2 || !hasGroup || len(snap.ConfigurationBindings[node.ID]) != 2 {
		t.Fatal("部署未选中主机组覆盖值或文件范围不正确")
	}
	if err := db.WithContext(ctx).Create(run).Error; err != nil {
		t.Fatal(err)
	}
	record := model.DeploymentRecord{
		ProjectID: app.ProjectID, ApplicationID: app.ID, EnvironmentID: target.EnvironmentID,
		PipelineRunID: run.ID, WorkflowNodeID: node.ID, DeploymentPlanID: plan.ID,
	}
	cfg, err := s.deployments.ResolveDeploymentConfiguration(ctx, &record, false)
	if err != nil || cfg == nil || !cfg.FilesOnly || len(cfg.Files) != 2 || len(cfg.Values) != 0 || cfg.Directory != "~/edo/"+app.Name+"/config" {
		t.Fatalf("配置文件用途或目录不正确 %v", err)
	}
	if cfg.Files["app.yaml"] != "limit: 37\n" || cfg.Files["prod/.env"] != "APP_PORT=7135\nFILE_ONLY=unused-value\n" {
		t.Fatal("生成路径未对应选中的文件原文")
	}
	values, _, _, err := s.Delivery().ResolveVariables(ctx, app.ProjectID, run.Ref, bindings)
	if err != nil || len(values) != 2 || values["APP_MODE"] != "group-only" || values["REGION"] != "east" {
		t.Fatalf("未解析主机组对应的部署变量 %v", err)
	}
	t.Run("容器使用指定文件和自动变量", func(t *testing.T) {
		if os.Getenv("EDO_TEST_DOCKER_INTEGRATION") != "1" {
			t.Skip("未启用真实 Docker 集成测试")
		}
		verifyAppConfigCompose(t, snap.DeploymentPlans[node.ID].ComposeYAML, snap.Stages[0].Tasks[0].Config, cfg, values)
	})
	if err := db.Model(&model.UserPermission{}).Where("user_id = ? AND permission = ?", actor, grant.Permission).Update("effect", model.PermissionDeny).Error; err != nil {
		t.Fatal(err)
	}
	assertBlocked()
}

// 使用独立目录和 Compose 项目，镜像须提前准备，测试不触碰本机应用或仓库。
func verifyAppConfigCompose(t *testing.T, source string, node model.WorkflowNodeConfig, cfg *deployment.ConfigurationSet, values map[string]string) {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	project := fmt.Sprintf("edo-config-%d", time.Now().UnixNano())
	source, _, err = composeStackVariables(source, project, dir, "app-config-test", values, nil)
	if err != nil {
		t.Fatal(err)
	}
	yaml, write, err := composeConfiguration(source, cfg)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(dir, "compose.yaml"), []byte(yaml), 0600); err != nil {
		t.Fatal(err)
	}
	params, err := configurationComposeArguments(node)
	if err != nil {
		t.Fatal(err)
	}
	// 仅在生成文件时将目标用户的家目录指向测试目录。还原后 Docker CLI 沿用测试环境的连接。
	write = "original_home=$HOME\nHOME=$PWD\n" + write + "\nHOME=$original_home\n"
	cmd := func(ctx context.Context, script string) *exec.Cmd {
		c := exec.CommandContext(ctx, "sh", "-se")
		c.Dir = dir
		c.Stdin = strings.NewReader(script)
		c.Env = append(os.Environ(), "EDO_CONFIGURATION_REVISION="+configfile.RevisionDigest(cfg.Bindings))
		for name, value := range values {
			c.Env = append(c.Env, name+"="+value)
		}
		for name, value := range cfg.Files {
			c.Env = append(c.Env, configfile.TransportKey(name)+"="+value)
		}
		return c
	}
	compose := "docker compose --project-name " + project + " --file compose.yaml" + params
	configPath := "export EDO_APP_CONFIG_PATH=" + configfile.Quote(filepath.Join(dir, strings.TrimPrefix(cfg.Directory, "~/"))) + "\n"
	t.Cleanup(func() {
		cleanup, cancel := context.WithTimeout(context.WithoutCancel(t.Context()), 30*time.Second)
		defer cancel()
		if err := cmd(cleanup, configPath+compose+" down --timeout 1").Run(); err != nil {
			t.Errorf("清理测试项目 %s 失败 %v", project, err)
		}
	})
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	if err := cmd(ctx, write+compose+" up -d --no-build --pull never --wait").Run(); err != nil {
		t.Fatalf("启动测试项目 %s 失败 %v", project, err)
	}
	check := `test "$APP_MODE" = group-only
test "$REGION" = east
test "$HTTP_PORT" = 7135
test -z "${COMMON_ONLY+x}"
test -z "${APP_PORT+x}"
test -z "${FILE_ONLY+x}"
test "$(cat /etc/app.yaml)" = "limit: 37"`
	if err := cmd(ctx, configPath+compose+" exec -T api sh -ec "+configfile.Quote(check)).Run(); err != nil {
		t.Fatal("容器中自动变量、Compose 插值、未引用键或挂载文件的结果不符合预期", err)
	}
}
