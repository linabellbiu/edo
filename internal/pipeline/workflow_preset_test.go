package pipeline

import (
	"context"
	"errors"
	"log/slog"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"

	"edo/internal/database"
	"edo/internal/dockerengine"
	"edo/internal/model"
	"edo/internal/realtime"
)

type workflowRuntimeManagerStub struct {
	mu        sync.Mutex
	installed map[string]bool
}

func (s *workflowRuntimeManagerStub) InspectScriptRuntimeImage(_ context.Context, image string) (dockerengine.ScriptRuntimeImageStatus, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return dockerengine.ScriptRuntimeImageStatus{Image: image, Installed: s.installed[image]}, nil
}

func (s *workflowRuntimeManagerStub) PrepareScriptRuntimeImage(_ context.Context, image string) (dockerengine.ScriptRuntimeImageStatus, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.installed[image] = true
	return dockerengine.ScriptRuntimeImageStatus{Image: image, ImageID: "sha256:runtime", Installed: true}, nil
}

func presetTestService(t *testing.T) (*Service, *workflowRuntimeManagerStub) {
	t.Helper()
	service, _, _, _ := newPipelineTestService(t)
	runtimes := &workflowRuntimeManagerStub{installed: map[string]bool{
		"golang:1.26-alpine": true,
		"node:24-alpine":     true,
		"python:3.14-alpine": true,
	}}
	service.ConfigureWorkflowRuntimeManager(runtimes)
	return service, runtimes
}

func TestWorkflowPresetCatalogContainsDockerGoNodeJSPythonFlows(t *testing.T) {
	presets := ListWorkflowPresets()
	if len(presets) != 13 {
		t.Fatalf("流水线模板数量为 %d，期望空白模板、三份 Docker 模板和三种语言各三份模板", len(presets))
	}
	wanted := map[string]string{
		"blank": "quickstart", "docker-container": "docker", "docker-compose": "docker", "docker-kubernetes": "docker",
		"go-host": "go", "go-artifact-host": "go", "go-kubernetes": "go",
		"nodejs-host": "nodejs", "nodejs-artifact-host": "nodejs", "nodejs-kubernetes": "nodejs",
		"python-host": "python", "python-artifact-host": "python", "python-kubernetes": "python",
	}
	for _, preset := range presets {
		category, ok := wanted[preset.Key]
		if !ok {
			t.Fatalf("模板目录包含未知模板: %+v", preset)
		}
		if preset.Category != category || preset.Name == "" || preset.Description == "" {
			t.Fatalf("模板目录信息不完整: %+v", preset)
		}
		delete(wanted, preset.Key)
	}
	if len(wanted) != 0 {
		t.Fatalf("模板目录缺少项目: %+v", wanted)
	}
}

func TestCreateDockerWorkflowTemplateDoesNotRequireLanguageRuntime(t *testing.T) {
	service, _ := presetTestService(t)
	result, err := service.CreateWorkflowTemplateFromPreset(context.Background(), "admin", "docker-container", "")
	if err != nil {
		t.Fatalf("创建 Docker 容器流水线模板失败: %v", err)
	}
	stages := result.WorkflowTemplate.Stages
	if len(stages) != 2 || stages[0].Tasks[0].Name != "镜像构建" || stages[1].Tasks[0].Name != "Docker 容器部署" {
		t.Fatalf("Docker 容器模板任务不正确: %+v", stages)
	}
	build := stages[0].Tasks[0].Config
	if build.RuntimeImage != "" || build.ToolchainLanguage != "" || build.ToolchainVersion != "" {
		t.Fatalf("通用 Docker 模板不应绑定语言工具链: %+v", build)
	}
	plan := stages[1].Tasks[0].Config.InlineDeploymentPlan
	if plan == nil || plan.Kind != model.DeploymentPlanDocker || plan.DeploymentTarget == nil || plan.DeploymentTarget.Platform != model.DeploymentDocker || plan.Script != "" {
		t.Fatalf("Docker 容器模板应使用原生容器部署: %+v", plan)
	}
}

func TestDockerPresetApplicationDrafts(t *testing.T) {
	service, db, _, repoID := newPipelineTestService(t)
	ctx := deliveryTestContext()
	app, err := service.CreateApplication(ctx, "admin", ApplicationInput{Name: "preset_drafts", RepositoryID: repoID, EmptyWorkflow: true})
	if err != nil {
		t.Fatal(err)
	}

	for _, test := range []struct {
		key      string
		name     string
		kind     model.DeploymentPlanKind
		platform model.DeploymentPlatform
	}{
		{"docker-container", "Docker", model.DeploymentPlanDocker, model.DeploymentDocker},
		{"docker-compose", "Docker Compose", model.DeploymentPlanComposeStack, model.DeploymentSSH},
		{"docker-kubernetes", "K8s", model.DeploymentPlanKubernetes, model.DeploymentKubernetes},
	} {
		t.Run(test.key, func(t *testing.T) {
			result, err := service.CreateApplicationWorkflow(ctx, app.ID, "admin", WorkflowCreateInput{PresetKey: test.key, Draft: true})
			if err != nil {
				t.Fatal(err)
			}
			var draft model.ReleaseWorkflow
			if err := db.First(&draft, "uuid = ?", result.Workflow.ID).Error; err != nil {
				t.Fatal(err)
			}
			if draft.Name != test.name {
				t.Fatalf("应用草稿默认名称为 %q，期望 %q", draft.Name, test.name)
			}
			tasks := workflowTasks(draft.Stages)
			if draft.IsActive || len(draft.Stages) != 2 || len(tasks) != 2 || tasks[0].Type != model.WorkflowNodeBuild || tasks[1].Type != model.WorkflowNodeDeploy {
				t.Fatal("应用发布草稿应停用并依次包含镜像构建和部署")
			}
			build := tasks[0].Config
			if build.InlineBuild == nil || build.InlineBuild.Kind != model.BuildPlanDockerfile || build.InlineBuild.DockerfilePath != "Dockerfile" ||
				build.InlineBuild.RuntimeImage != "" || build.RuntimeImage != "" || build.ToolchainLanguage != "" || build.ToolchainVersion != "" {
				t.Fatalf("通用镜像构建应使用 Dockerfile 且不绑定语言工具链: %+v", build)
			}
			if build.InlineBuild.Pull || !build.InlineBuild.CacheEnabled {
				t.Fatal("镜像构建模板应默认关闭总是拉取基础镜像并启用构建缓存")
			}
			deploy := tasks[1].Config
			plan := deploy.InlineDeploymentPlan
			if deploy.DeploymentSource != "inline" || plan == nil || plan.Kind != test.kind || plan.DeploymentTarget == nil || plan.DeploymentTarget.Platform != test.platform || plan.Script != "" {
				t.Fatalf("部署任务应使用 %s 方式和 %s 平台: %+v", test.kind, test.platform, plan)
			}
			want := &model.DeploymentExecutionConfig{DeploymentInputVersion: 1}
			var source *model.WorkflowComposeSource
			switch test.kind {
			case model.DeploymentPlanComposeStack:
				source = &model.WorkflowComposeSource{Kind: "repository", Path: "compose.yaml"}
				want.Compose = &model.ComposeDeploymentSettings{TagVariable: "${EDO_IMAGE_TAG}"}
			case model.DeploymentPlanKubernetes:
				want.Kubernetes = model.DefaultKubernetesDeploymentSettings()
			}
			if !reflect.DeepEqual(plan.ExecutionConfig, want) || !reflect.DeepEqual(deploy.ComposeSource, source) {
				t.Fatalf("草稿应保留对应部署默认值且不预绑定镜像: config=%+v source=%+v", plan.ExecutionConfig, deploy.ComposeSource)
			}

			customName := test.name + " 发布"
			custom, err := service.CreateApplicationWorkflow(ctx, app.ID, "admin", WorkflowCreateInput{PresetKey: test.key, Draft: true, Name: customName})
			if err != nil {
				t.Fatal(err)
			}
			if custom.Workflow.Name != customName {
				t.Fatalf("用户填写的流水线名称被改为 %q", custom.Workflow.Name)
			}
		})
	}
}

func TestCreateWorkflowTemplateFromPresetCreatesEditableDraft(t *testing.T) {
	service, _ := presetTestService(t)
	ctx := context.Background()

	first, err := service.CreateWorkflowTemplateFromPreset(ctx, "admin", "go-kubernetes", "1.26")
	if err != nil {
		t.Fatalf("从 Go Kubernetes 模板创建方案失败: %v", err)
	}
	created := first.WorkflowTemplate
	if created.IsActive || created.Name != "Go 测试、镜像构建并部署到 Kubernetes" {
		t.Fatalf("模板应创建同名未启用草稿: %+v", created)
	}
	if len(created.Stages) != 3 || len(created.Stages[0].Tasks) != 1 {
		t.Fatalf("模板没有生成完整阶段: %+v", created.Stages)
	}
	testTask := created.Stages[0].Tasks[0]
	if testTask.Type != model.WorkflowNodeShell || testTask.Config.RuntimeImage != "golang:1.26-alpine" ||
		testTask.Config.ToolchainLanguage != "go" || testTask.Config.ToolchainVersion != "1.26" ||
		!strings.Contains(testTask.Config.Script, "go test ./...") {
		t.Fatalf("Go 单元测试任务不正确: %+v", testTask)
	}
	buildTask := created.Stages[1].Tasks[0]
	deployTask := created.Stages[2].Tasks[0]
	if buildTask.Type != model.WorkflowNodeBuild || buildTask.Name != "镜像构建" || buildTask.Config.BuildPlanID != "" ||
		buildTask.Config.RuntimeImage != "golang:1.26-alpine" || buildTask.Config.ToolchainVersion != "1.26" ||
		deployTask.Type != model.WorkflowNodeDeploy || deployTask.Name != "Kubernetes 部署" || deployTask.Config.DeploymentPlanID != "" {
		t.Fatalf("模板不应绑定具体资源且任务名称应说明用途: build=%+v deploy=%+v", buildTask, deployTask)
	}
	if first.Valid || hasWorkflowIssue(first.Issues, "missing_image_registry") || !hasWorkflowIssue(first.Issues, "invalid_inline_deployment") {
		t.Fatalf("模板草稿可保留本地镜像，部署仍应提示未配置: valid=%t issues=%+v", first.Valid, first.Issues)
	}
	if config := deployTask.Config.InlineDeploymentPlan.ExecutionConfig; config == nil || config.DeploymentInputVersion != 1 || config.Kubernetes == nil || config.DeploymentRegistryID != "" || len(config.DeploymentInputs) != 0 || config.ArtifactNodeID != "" {
		t.Fatal("新 Kubernetes 模板应等待用户配置仓库镜像，不自动绑定构建", config)
	}

	second, err := service.CreateWorkflowTemplateFromPreset(ctx, "admin", "go-kubernetes", "1.26")
	if err != nil {
		t.Fatalf("重复选择模板应自动使用不重复名称: %v", err)
	}
	if second.WorkflowTemplate.Name != created.Name+" 2" {
		t.Fatalf("重复模板名称未自动递增: %q", second.WorkflowTemplate.Name)
	}

	if _, err := service.CreateWorkflowTemplateFromPreset(ctx, "admin", "java", "21"); err != ErrInvalidWorkflow {
		t.Fatalf("未知模板应被拒绝: %v", err)
	}
}

func TestPythonHostPresetDoesNotAddUnsupportedTestStep(t *testing.T) {
	service, _ := presetTestService(t)
	result, err := service.CreateWorkflowTemplateFromPreset(context.Background(), "admin", "python-artifact-host", "3.14")
	if err != nil {
		t.Fatal(err)
	}
	if len(result.WorkflowTemplate.Stages) != 2 || result.WorkflowTemplate.Stages[0].Tasks[0].Type != model.WorkflowNodeBuild {
		t.Fatalf("Python 主机制品模板应从构建任务开始: %+v", result.WorkflowTemplate.Stages)
	}
}

func TestGoNodeJSPythonPresetTasksMatchCatalog(t *testing.T) {
	service, _ := presetTestService(t)
	tests := []struct {
		key          string
		stageCount   int
		runtimeImage string
		script       string
	}{
		{key: "go-artifact-host", stageCount: 3, runtimeImage: "golang:1.26-alpine", script: "go test ./..."},
		{key: "nodejs-artifact-host", stageCount: 3, runtimeImage: "node:24-alpine", script: "npm test"},
		{key: "python-artifact-host", stageCount: 2},
	}
	for _, test := range tests {
		t.Run(test.key, func(t *testing.T) {
			version := "3.14"
			if strings.HasPrefix(test.key, "go-") {
				version = "1.26"
			} else if strings.HasPrefix(test.key, "nodejs-") {
				version = "24"
			}
			result, err := service.CreateWorkflowTemplateFromPreset(context.Background(), "admin", test.key, version)
			if err != nil {
				t.Fatal(err)
			}
			stages := result.WorkflowTemplate.Stages
			if len(stages) != test.stageCount {
				t.Fatalf("阶段数量为 %d，期望 %d: %+v", len(stages), test.stageCount, stages)
			}
			if test.runtimeImage != "" {
				task := stages[0].Tasks[0]
				if task.Type != model.WorkflowNodeShell || task.Config.RuntimeImage != test.runtimeImage || !strings.Contains(task.Config.Script, test.script) {
					t.Fatalf("默认测试任务不正确: %+v", task)
				}
			}
			build := stages[len(stages)-2].Tasks[0]
			deploy := stages[len(stages)-1].Tasks[0]
			if build.Type != model.WorkflowNodeBuild || deploy.Type != model.WorkflowNodeDeploy {
				t.Fatalf("模板必须生成真实构建和部署任务: build=%+v deploy=%+v", build, deploy)
			}
		})
	}
}

func TestWorkflowRuntimeMustBePreparedBeforeTemplateCreation(t *testing.T) {
	service, runtimes := presetTestService(t)
	ctx := context.Background()

	versions, err := service.ListWorkflowRuntimeVersions(ctx, "go")
	if err != nil || len(versions) != 5 || !versions[0].Recommended || !versions[0].Installed || versions[1].Installed || !versions[3].Legacy {
		t.Fatalf("构建版本目录状态不正确: versions=%+v err=%v", versions, err)
	}
	if _, err := service.CreateWorkflowTemplateFromPreset(ctx, "admin", "go-host", "1.25"); !errors.Is(err, ErrWorkflowRuntimeNotPrepared) {
		t.Fatalf("未下载的构建版本应阻止创建: %v", err)
	}
	prepared, err := service.PrepareWorkflowRuntimeVersion(ctx, "go", "1.25")
	if err != nil || !prepared.Installed || !runtimes.installed["golang:1.25-alpine"] {
		t.Fatalf("下载后版本未就绪: runtime=%+v err=%v", prepared, err)
	}
	created, err := service.CreateWorkflowTemplateFromPreset(ctx, "admin", "go-host", "1.25")
	if err != nil {
		t.Fatalf("版本就绪后仍无法创建: %v", err)
	}
	build := created.WorkflowTemplate.Stages[0].Tasks[0]
	if build.Config.ToolchainVersion != "1.25" || build.Config.RuntimeImage != "golang:1.25-alpine" {
		t.Fatalf("所选版本未写入构建任务: %+v", build.Config)
	}
}

type blockingWorkflowRuntimeManager struct {
	mu        sync.Mutex
	installed bool
	started   chan struct{}
	release   chan struct{}
	failure   error
}

func (m *blockingWorkflowRuntimeManager) InspectScriptRuntimeImage(_ context.Context, image string) (dockerengine.ScriptRuntimeImageStatus, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return dockerengine.ScriptRuntimeImageStatus{Image: image, Installed: m.installed}, nil
}

func (m *blockingWorkflowRuntimeManager) PrepareScriptRuntimeImage(_ context.Context, image string) (dockerengine.ScriptRuntimeImageStatus, error) {
	select {
	case m.started <- struct{}{}:
	default:
	}
	<-m.release
	if m.failure != nil {
		return dockerengine.ScriptRuntimeImageStatus{}, m.failure
	}
	m.mu.Lock()
	m.installed = true
	m.mu.Unlock()
	return dockerengine.ScriptRuntimeImageStatus{Image: image, ImageID: "sha256:runtime", Installed: true}, nil
}

func TestWorkflowRuntimePreparationNotifiesWaitingProjects(t *testing.T) {
	for _, failure := range []error{nil, ErrWorkflowRuntimeUnavailable} {
		t.Run(map[bool]string{true: "failure", false: "success"}[failure != nil], func(t *testing.T) {
			server := miniredis.RunT(t)
			client := redis.NewClient(&redis.Options{Addr: server.Addr()})
			defer client.Close()
			bus := realtime.New(nil, client, "runtime-test", slog.Default())
			defer bus.Close()
			manager := &blockingWorkflowRuntimeManager{started: make(chan struct{}, 1), release: make(chan struct{}), failure: failure}
			service := &Service{workflowRuntimes: manager, realtime: bus}
			project := func(id string) context.Context {
				return database.WithDepartmentScope(t.Context(), database.DepartmentScope{ProjectID: id, DepartmentID: "department"})
			}
			subscribe := func(id string) <-chan *redis.Message {
				sub, err := bus.SubscribeProject(project(id))
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { _ = sub.Close() })
				return sub.Channel()
			}
			first, observer, unrelated := subscribe("first"), subscribe("observer"), subscribe("other")
			ctx, cancel := context.WithCancel(project("first"))
			_, err := service.StartPrepareWorkflowRuntimeVersion(ctx, "go", "1.25")
			cancel()
			if err != nil {
				t.Fatal(err)
			}
			versions, err := service.ListWorkflowRuntimeVersions(project("observer"), "go")
			close(manager.release)
			if err != nil || versions[1].PreparationStatus != workflowRuntimePreparing {
				t.Fatalf("准备状态未返回: %v, %v", versions, err)
			}
			for _, events := range []<-chan *redis.Message{first, observer} {
				select {
				case msg := <-events:
					if change := realtime.ParseChange(msg.Payload); change.Resource != "workflow_runtime" || change.ID != "go:1.25" {
						t.Fatalf("错误的运行时变更: %+v", change)
					}
				case <-time.After(2 * time.Second):
					t.Fatal("等待项目没有收到运行时变更")
				}
			}
			versions, err = service.ListWorkflowRuntimeVersions(project("first"), "go")
			if err != nil || versions[1].Installed != (failure == nil) || (versions[1].PreparationStatus == workflowRuntimeFailed) != (failure != nil) {
				t.Fatalf("变更发出时尚未写入最终状态: %v, %v", versions, err)
			}
			select {
			case msg := <-unrelated:
				t.Fatalf("未参与项目收到运行时变更: %+v", msg)
			default:
			}
		})
	}
}

func TestStartPrepareWorkflowRuntimeReturnsBeforeImagePullCompletes(t *testing.T) {
	service, _, _, _ := newPipelineTestService(t)
	manager := &blockingWorkflowRuntimeManager{started: make(chan struct{}, 1), release: make(chan struct{})}
	service.ConfigureWorkflowRuntimeManager(manager)

	started, err := service.StartPrepareWorkflowRuntimeVersion(context.Background(), "nodejs", "20")
	if err != nil || started.Installed || started.PreparationStatus != workflowRuntimePreparing {
		t.Fatalf("启动异步下载返回不正确: runtime=%+v err=%v", started, err)
	}
	select {
	case <-manager.started:
	case <-time.After(time.Second):
		t.Fatal("后台镜像拉取没有启动")
	}
	versions, err := service.ListWorkflowRuntimeVersions(context.Background(), "nodejs")
	if err != nil || versions[3].PreparationStatus != workflowRuntimePreparing {
		t.Fatalf("下载中状态没有对外返回: versions=%+v err=%v", versions, err)
	}
	close(manager.release)
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		versions, err = service.ListWorkflowRuntimeVersions(context.Background(), "nodejs")
		if err == nil && versions[3].Installed && versions[3].PreparationStatus == "" {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("后台镜像拉取完成后状态未更新: versions=%+v err=%v", versions, err)
}
