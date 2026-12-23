package pipeline

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http/cgi"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	git "github.com/go-git/go-git/v5"
	"github.com/go-git/go-git/v5/plumbing"
	"github.com/go-git/go-git/v5/plumbing/object"

	"github.com/containerd/errdefs"
	"github.com/google/uuid"
	"github.com/moby/moby/client"

	"edo/internal/buildagent"
	"edo/internal/config"
	"edo/internal/configuration"
	"edo/internal/dockerengine"
	"edo/internal/model"
)

// 使用临时 Git 智能 HTTP 服务，固定旧提交后再推进主分支。
func agentGitServer(t *testing.T) (*httptest.Server, string) {
	t.Helper()
	root := t.TempDir()
	dir := filepath.Join(root, "app")
	repo, err := git.PlainInitWithOptions(dir, &git.PlainInitOptions{InitOptions: git.InitOptions{DefaultBranch: plumbing.NewBranchReferenceName("main")}})
	if err != nil {
		t.Fatal(err)
	}
	tree, err := repo.Worktree()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "Dockerfile"), []byte("FROM scratch\nCOPY source /source\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := tree.Add("Dockerfile"); err != nil {
		t.Fatal(err)
	}
	commit := func(value string) string {
		if err := os.WriteFile(filepath.Join(dir, "source"), []byte(value), 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := tree.Add("source"); err != nil {
			t.Fatal(err)
		}
		sha, err := tree.Commit("source", &git.CommitOptions{Author: &object.Signature{Name: "测试", Email: "test@example.invalid", When: time.Now()}})
		if err != nil {
			t.Fatal(err)
		}
		return sha.String()
	}
	pinned := commit("generated-by-agent")
	commit("advanced-head")
	path, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(&cgi.Handler{Path: path, Args: []string{"http-backend"}, Env: []string{"GIT_PROJECT_ROOT=" + root, "GIT_HTTP_EXPORT_ALL=1"}})
	t.Cleanup(srv.Close)
	return srv, pinned
}

func TestAgentPipelineWorkspaceBuild(t *testing.T) {
	host := os.Getenv("EDO_TEST_AGENT_DOCKER_HOST")
	if host == "" {
		t.Skip("请指定隔离的本机测试引擎")
	}
	node := model.WorkflowNode{ID: "remote-script", Name: "构建机脚本", Type: model.WorkflowNodeBuild, Config: model.WorkflowNodeConfig{BuildPlanID: "plan", Cache: &model.WorkflowCacheConfig{Key: "dependencies", Paths: []string{".cache"}, LockFiles: []string{"source"}}}}
	snapshot := workflowSnapshot{SchemaVersion: model.WorkflowSchemaVersion, Source: model.WorkflowNode{ID: "source", Type: model.WorkflowNodeTrigger}, Stages: []model.WorkflowStage{{ID: "build", Tasks: []model.WorkflowNode{node}}}, BuildPlans: map[string]workflowBuildPlanSnapshot{node.ID: buildPlanSnapshot(model.BuildPlan{ID: "plan", Kind: model.BuildPlanScript, TimeoutSeconds: 45, Script: `set -eu
test -f /etc/alpine-release
test ! -e /run/secrets/edo-agent
test ! -e /run/secrets/edo-agent-git
test ! -e .git
mkdir output
cat source > output/result
if [ -f .cache/item ]; then
    cat .cache/item >> output/result
else
    mkdir .cache
    printf '%s' '-cached' > .cache/item
fi`, ArtifactPath: "output"})}}
	service, db, artifacts, run := newBuildExecutorTestRun(t, node, snapshot, map[string]string{"source": "control-checkout-must-not-run"})
	remote, component, _ := prepareTestPipelineAgent(t, service, &run, host)
	execute := func(expected string) {
		t.Helper()
		updated := executeTestAgentBuild(t, service, run, node)
		_, output, err := artifacts.OpenDownload(t.Context(), updated.ArtifactID)
		if err != nil {
			t.Fatal(err)
		}
		defer output.Close()
		if data := readTarGzipFile(t, output, "result"); data != expected {
			t.Fatal("接收的制品内容有误", data)
		}
		if _, err := os.Stat(filepath.Join(artifacts.BuildRoot(), "dependency-cache")); !os.IsNotExist(err) {
			t.Fatal("控制面不应创建依赖缓存")
		}
	}
	execute("generated-by-agent")
	// 停掉 Git 服务、重启构建机进程，二次运行只能使用本机的对象和依赖缓存。
	remote.Close()
	nextRun := func(suffix string) {
		t.Helper()
		run.ID += suffix
		run.ExecutionJobID += suffix
		run.RowID = 0
		component.RowID = 0
		component.ID += suffix
		component.PipelineRunID = run.ID
		if err := db.Create(&run).Error; err != nil {
			t.Fatal(err)
		}
		if err := db.Create(&component).Error; err != nil {
			t.Fatal(err)
		}
	}
	nextRun("-cached")
	execute("generated-by-agent-cached")

	// 同一台构建机、同一份源码，任务切换到 Node 镜像后不能复用 Alpine 的依赖缓存。
	var next workflowSnapshot
	if err := json.Unmarshal([]byte(run.WorkflowSnapshot), &next); err != nil {
		t.Fatal(err)
	}
	plan := next.BuildPlans[node.ID]
	plan.RuntimeImage = "node:24-bookworm-slim"
	plan.Script = "set -eu\ntest ! -f .cache/item\nmkdir -p .cache output\nnode -p 'process.versions.node.split(\".\")[0]' > output/result\n"
	next.BuildPlans[node.ID] = plan
	data, err := json.Marshal(next)
	if err != nil {
		t.Fatal(err)
	}
	run.WorkflowSnapshot = string(data)
	nextRun("-node")
	execute("24\n")
}

func TestAgentPipelineDoesNotDispatchStartedJobAgain(t *testing.T) {
	node := model.WorkflowNode{ID: "known", Name: "已下发", Type: model.WorkflowNodeShell, Config: model.WorkflowNodeConfig{Script: "echo never", RuntimeImage: model.DefaultRuntimeImage, WorkingDirectory: ".", TimeoutSeconds: 30}}
	snapshot := workflowSnapshot{SchemaVersion: model.WorkflowSchemaVersion, Source: model.WorkflowNode{ID: "source", Type: model.WorkflowNodeTrigger}, Stages: []model.WorkflowStage{{ID: "shell", Tasks: []model.WorkflowNode{node}}}}
	service, db, _, run := newBuildExecutorTestRun(t, node, snapshot, nil)
	if err := db.Model(&run).Update("stage", "agent_running").Error; err != nil {
		t.Fatal(err)
	}
	err := service.ExecuteBuildTask(pipelineExecutionTestContext(t.Context(), run), BuildTaskPayload{PipelineRunID: run.ID, WorkflowNodeID: node.ID}, run.ExecutionJobID)
	if IsRetryableBuildTaskError(err) {
		t.Fatal("重启后任务不应再次派发")
	}
	var updated model.PipelineRun
	if err := db.Where("uuid = ?", run.ID).First(&updated).Error; err != nil || updated.Status != model.PipelineRunFailed {
		t.Fatal("未保留结果待核对状态", err, updated.Status)
	}
}

func prepareTestPipelineAgent(t *testing.T, service *Service, run *model.PipelineRun, host string) (*httptest.Server, model.PipelineRunRepository, string) {
	t.Helper()
	db := service.db
	remote, sha := agentGitServer(t)
	var component model.PipelineRunRepository
	if err := db.Where("pipeline_run_id = ?", run.ID).First(&component).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Model(&model.GitRepository{}).Where("uuid = ?", component.RepositoryID).Updates(map[string]any{"clone_url": remote.URL + "/app", "allow_insecure_http": true}).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Model(&component).Update("commit_sha", sha).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Model(run).Update("commit_sha", sha).Error; err != nil {
		t.Fatal(err)
	}
	t.Setenv("EDO_AGENT_CACHE_DIRECTORY", t.TempDir())
	t.Setenv("EDO_AGENT_GIT_DIRECTORY", "")
	hub, err := buildagent.New(t.Context(), configuration.NewService(db, nil), slog.Default(), true)
	if err != nil {
		t.Fatal(err)
	}
	service.ConfigureBuildAgents(hub)
	service.scriptRunner = nil
	issued, err := hub.Mutate(t.Context(), run.ProjectID, run.CreatedBy, "add", "", buildagent.Update{Name: "local", Capacity: 1, Enabled: new(true), Version: new(0)})
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(hub)
	t.Cleanup(srv.Close)
	file := filepath.Join(t.TempDir(), "agent-token")
	if err = os.WriteFile(file, []byte(issued.Token+"\n"+srv.URL), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("EDO_AGENT_URL", "")
	t.Setenv("EDO_AGENT_TOKEN_FILE", file)
	t.Setenv("EDO_DOCKER_BUILDER_HOST", host)
	t.Setenv("EDO_DOCKER_BUILDER_TLS_CERT_PATH", "")
	t.Setenv("EDO_DOCKER_BUILDER_GC_INTERVAL", "0s")
	return remote, component, hub.View(run.ProjectID).Nodes[0].ID
}

func executeTestAgentBuild(t *testing.T, service *Service, run model.PipelineRun, node model.WorkflowNode) model.PipelineRun {
	t.Helper()
	db := service.db
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	done := make(chan error, 1)
	go func() { done <- buildagent.Run(ctx, slog.Default()) }()
	defer func() {
		cancel()
		if err := <-done; err != nil {
			t.Error(err)
		}
	}()
	if err := service.ExecuteBuildTask(pipelineExecutionTestContext(ctx, run), BuildTaskPayload{PipelineRunID: run.ID, WorkflowNodeID: node.ID}, run.ExecutionJobID); err != nil {
		t.Fatal(err)
	}
	var updated model.PipelineRun
	if err := db.Where("uuid = ?", run.ID).First(&updated).Error; err != nil {
		t.Fatal(err)
	}
	if updated.Status != model.PipelineRunSucceeded || updated.ArtifactID == "" {
		t.Fatal("任务结果未落库", updated.Status, updated.Message)
	}
	return updated
}

func TestAgentPipelineRetainsLocalImageWithoutRegistry(t *testing.T) {
	host := os.Getenv("EDO_TEST_AGENT_DOCKER_HOST")
	if host == "" {
		t.Skip("请指定隔离的本机测试引擎")
	}
	name := "agent-local-" + uuid.NewString()
	node := model.WorkflowNode{ID: "remote-image", Name: "镜像构建", Type: model.WorkflowNodeBuild,
		Config: model.WorkflowNodeConfig{BuildPlanID: "plan", ImageName: name, ImageTag: "verify"}}
	snapshot := workflowSnapshot{
		SchemaVersion: model.WorkflowSchemaVersion, Source: model.WorkflowNode{ID: "source", Type: model.WorkflowNodeTrigger},
		Stages: workflowBuildProductTestStages(node),
		BuildPlans: map[string]workflowBuildPlanSnapshot{node.ID: buildPlanSnapshot(model.BuildPlan{
			ID: "plan", Kind: model.BuildPlanDockerfile, DockerfilePath: "Dockerfile", ContextPath: ".", Platform: "linux/amd64", TimeoutSeconds: 60,
		})},
	}
	service, db, _, run := newBuildExecutorTestRun(t, node, snapshot, nil)
	_, _, agentID := prepareTestPipelineAgent(t, service, &run, host)
	cfg, err := config.AgentRuntime()
	if err != nil {
		t.Fatal(err)
	}
	api, err := dockerengine.NewService(nil, nil, cfg).BuilderClient()
	if err != nil {
		t.Fatal(err)
	}
	defer api.Close()
	ref := "edo.local/" + name + ":verify"
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if _, err := api.ImageRemove(ctx, ref, client.ImageRemoveOptions{}); err != nil && !errdefs.IsNotFound(err) {
			t.Error("清理本轮临时镜像失败", err)
		}
	}()
	updated := executeTestAgentBuild(t, service, run, node)
	built, err := api.ImageInspect(t.Context(), ref)
	if err != nil {
		t.Fatal(err)
	}
	var item model.Artifact
	if err := db.Where("uuid = ?", updated.ArtifactID).First(&item).Error; err != nil {
		t.Fatal(err)
	}
	if item.StorageKind != model.ArtifactStorageKindDockerDaemon || item.RuntimeID != agentID || item.ImageRegistryID != "" ||
		item.ImageRef != ref || item.LocalImageID != built.ID || item.Digest != built.ID || item.SizeBytes != built.Size {
		t.Fatalf("制品未绑定实际构建机及本地镜像: %+v", item)
	}
}
