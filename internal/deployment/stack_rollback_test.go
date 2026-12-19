package deployment

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/google/uuid"
	"gorm.io/gorm"

	"edo/internal/dockerengine"
	"edo/internal/model"
	"edo/internal/sshdeploy"
)

func stackTestSnapshot(content string) model.DeploymentRecord {
	sum := sha256.Sum256([]byte(content))
	script := fmt.Sprintf("cat >\"$release/compose.yml\" <<'EDO_COMPOSE_%x'\n%s\nEDO_COMPOSE_%x\nexit 99\n", sum, content, sum)
	return model.DeploymentRecord{
		ID: uuid.NewString(), CommandScript: script, CommandTimeout: 120, RolloutTimeout: 120,
		CommandDigest: model.DeploymentPlanExecutionDigest(model.DeploymentPlanComposeStack, script, 120),
	}
}

func TestComposeStackRollbackRejectsUnverifiableSnapshots(t *testing.T) {
	scope := dockerengine.ComposeProjectScope{Services: []string{"api"}}
	content := "services:\n  api:\n    image: registry.example.test/edo/api@sha256:" + strings.Repeat("a", 64)
	record := stackTestSnapshot(content)
	if _, _, _, err := staticStackSnapshot(&record, scope); err != nil {
		t.Fatal(err)
	}
	for _, addition := range []string{"\n    build: .", "\n    env_file: .env", "\n    environment: [TOKEN]", "\n    environment: {TOKEN: null}", "\n    command: $VALUE", "\n  worker:\n    image: worker:latest", "\n---\nservices: {}"} {
		input := stackTestSnapshot(content + addition)
		if _, _, _, err := staticStackSnapshot(&input, scope); err == nil {
			t.Errorf("放行不完整的配置 %q", addition)
		}
	}
	mutable := stackTestSnapshot("services:\n  api:\n    image: api:latest")
	if _, _, _, err := staticStackSnapshot(&mutable, scope); !errors.Is(err, errStackDynamic) {
		t.Fatal("不能回退可变标签", err)
	}
	record.CommandScript += "modified"
	if _, _, _, err := staticStackSnapshot(&record, scope); !errors.Is(err, errStackHistory) {
		t.Fatal("未校验完整快照", err)
	}
}

// 只在本次临时目录中执行受控回退脚本。默认使用测试命令，集成用例显式使用本机 Docker。
type stackHostRunner struct {
	t           *testing.T
	directory   string
	localDocker bool
	calls       int
	code        int
}

func (r *stackHostRunner) RunHostDeploymentScript(ctx context.Context, in sshdeploy.Input) (sshdeploy.Result, error) {
	r.calls++
	if in.WorkingDirectory != r.directory || in.HostID != dockerTestHostID || strings.Contains(in.Script, "exit 99") {
		r.t.Fatal("执行了历史脚本或使用错误的主机目录")
	}
	cmd := exec.CommandContext(ctx, "sh", "-c", in.Script)
	cmd.Dir = r.directory
	if !r.localDocker {
		cmd.Env = []string{"PATH=" + r.directory + "/bin:/bin:/usr/bin", "COMPOSE_REMOVE_ORPHANS=1"}
		for key, value := range in.Environment {
			cmd.Env = append(cmd.Env, key+"="+value)
		}
	}
	out, err := cmd.CombinedOutput()
	if cmd.ProcessState == nil {
		r.t.Fatal(err)
	}
	r.code = cmd.ProcessState.ExitCode()
	if err != nil {
		r.t.Logf("受控脚本退出 %d %s", r.code, out)
	}
	return sshdeploy.Result{Started: true, ExitCode: r.code}, err
}

func TestComposeStackRollbackVerifiesAndRestoresOnlyChangedServices(t *testing.T) {
	s, db, endpoint := newDeploymentTestService(t)
	directory, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	ctx := deploymentExecutionTestContext()
	runner := &stackHostRunner{t: t, directory: directory}
	s.ssh = runner
	write := stackTestWriter(t, directory)
	current := "registry.example.test/edo/api@sha256:" + strings.Repeat("a", 64)
	prior := "registry.example.test/edo/api@sha256:" + strings.Repeat("b", 64)
	cache := "registry.example.test/edo/cache@sha256:" + strings.Repeat("c", 64)
	content := func(api string) string {
		return "services:\n  api:\n    image: " + api + "\n  cache:\n    image: " + cache
	}
	apiID, cacheID, hash := strings.Repeat("1", 64), strings.Repeat("2", 64), strings.Repeat("3", 64)
	imageID := func(ref string) string { _, digest, _ := strings.Cut(ref, "@"); return digest }
	var drift atomic.Bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" && r.Method != "HEAD" {
			t.Error("预检改动了 Docker 资源")
			w.WriteHeader(500)
			return
		}
		w.Header().Set("API-Version", "1.54")
		w.Header().Set("Content-Type", "application/json")
		labels := func(name string) map[string]string {
			return map[string]string{"com.docker.compose.service": name, "com.docker.compose.project": "orders", "com.docker.compose.project.working_dir": directory, "com.docker.compose.config-hash": hash}
		}
		switch {
		case strings.HasSuffix(r.URL.Path, "/_ping"):
			return
		case strings.HasSuffix(r.URL.Path, "/containers/json"):
			_ = json.NewEncoder(w).Encode([]any{map[string]any{"Id": apiID, "Labels": labels("api")}, map[string]any{"Id": cacheID, "Labels": labels("cache")}})
		case strings.Contains(r.URL.Path, "/containers/"):
			id, service, image := apiID, "api", current
			if strings.Contains(r.URL.Path, cacheID) {
				id, service, image = cacheID, "cache", cache
			}
			if drift.Load() {
				image = prior
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"Id": id, "Image": imageID(image), "Config": map[string]any{"Image": image, "Labels": labels(service)}, "State": map[string]any{"Status": "running", "Running": true}})
		case strings.Contains(r.URL.Path, "/images/"):
			_ = json.NewEncoder(w).Encode(map[string]any{"Id": imageID(strings.TrimSuffix(r.URL.Path, "/json"))})
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(server.Close)
	if err := db.Model(&model.DockerEndpoint{}).Where("uuid = ?", endpoint).Update("host", server.URL).Error; err != nil {
		t.Fatal(err)
	}
	const state = ".edo/compose/orders/"
	release := stackRollbackHistory(t, db, directory, "orders", current, content)
	before := release(prior)
	if p, err := s.RollbackPreview(ctx, before.ID); err != nil || p.CanRollback || p.Reason != errStackHistory.Error() {
		t.Fatalf("首发无快照仍能回退 %+v %v", p, err)
	}
	source := release(current)
	preview, err := s.RollbackPreview(ctx, source.ID)
	if err != nil || !preview.CanRollback || preview.StackPreviousID != before.ID || len(preview.StackChanges) != 1 || preview.StackChanges[0].Service != "api" || preview.StackChanges[0].Target != prior {
		_, detail := s.buildStackRollback(ctx, &source)
		t.Fatalf("回退预检失败 %+v %v %v", preview, err, detail)
	}
	confirmation := RollbackConfirmation{ExpectedSourceUpdatedAt: preview.SourceUpdatedAt, ExpectedStackFingerprint: strings.Repeat("0", 64)}
	if _, err := s.RollbackChecked(ctx, source.ID, "operator", confirmation); !errors.Is(err, ErrRollbackTargetChanged) {
		t.Fatal("错误指纹未拒绝", err)
	}
	confirmation.ExpectedStackFingerprint = preview.StackFingerprint
	prepare := func() *model.DeploymentRecord {
		t.Helper()
		attempt, err := s.RollbackChecked(ctx, source.ID, "operator", confirmation)
		if err != nil {
			t.Fatal(err)
		}
		again, err := s.RollbackChecked(ctx, source.ID, "operator", confirmation)
		if err != nil || attempt.ID != again.ID {
			t.Fatal("重复请求未去重", err)
		}
		return attempt
	}
	write("bin/flock", "#!/bin/sh\nexit 0\n")
	if _, err := os.Stat("/usr/bin/sha256sum"); err != nil {
		write("bin/sha256sum", "#!/bin/sh\nexec /usr/bin/shasum -a 256 \"$@\"\n")
	}
	write("bin/docker", strings.NewReplacer("API_ID", apiID, "CACHE_ID", cacheID, "HASH", hash, "API_IMAGE", imageID(current), "CACHE_IMAGE", imageID(cache), "PRIOR_IMAGE", imageID(prior)).Replace(`#!/bin/sh
set -eu
[ "${COMPOSE_REMOVE_ORPHANS:-0}" = 0 ] || exit 12
for arg do last=$arg; done
case "$1" in
image) echo "${last#*@}";;
inspect)
 image=API_IMAGE
 if [ "$last" = CACHE_ID ]; then image=CACHE_IMAGE; elif [ -f switched ]; then image=PRIOR_IMAGE; fi
 case "$3" in *Config.Image*) echo "registry.example.test/edo/api@$image HASH";; *config-hash*) echo "$image true HASH";; *) echo "$image true healthy";; esac;;
compose)
 while [ "$1" != --file ]; do shift; done
 file=$2
 shift 2
 case "$1" in
 config) if [ "$2" = --hash ]; then echo "$3 HASH"; fi;;
 ps) if [ "$last" = api ]; then echo API_ID; else echo CACHE_ID; fi;;
 up)
  echo "$*" >>actions
  case "$file" in */current.yml)
   if [ -f fail_restore ]; then exit 1; fi
   : > restored;; *)
   if [ -f fail ]; then exit 1; fi
   : > switched;;
  esac;;
 *) exit 14;;
 esac;;
*) exit 15;;
esac
`))
	first := prepare()
	drift.Store(true)
	if err := s.Run(ctx, first.ID); err == nil || runner.calls != 0 {
		t.Fatal("现场镜像漂移时触发了脚本", err)
	}
	drift.Store(false)
	second := prepare()
	write(state+"current.yml", "changed")
	if err := s.Run(ctx, second.ID); err == nil || runner.code != 22 {
		t.Fatal("配置漂移时未停止", err, runner.code)
	}
	if _, err := os.Stat(filepath.Join(directory, "actions")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("配置漂移时启动了容器")
	}
	write(state+"current.yml", content(current)+"\n")
	write("fail", "")
	checkFailure := func(exit int, code string) {
		t.Helper()
		attempt := prepare()
		if err := s.Run(ctx, attempt.ID); err == nil || runner.code != exit {
			t.Fatal("回退恢复结果不一致", err, runner.code)
		}
		var saved model.DeploymentRecord
		if err := db.First(&saved, "uuid = ?", attempt.ID).Error; err != nil || saved.Status != model.DeploymentFailed || saved.ErrorCode != code || saved.CommandExitCode == nil || *saved.CommandExitCode != exit {
			t.Fatal("未区分恢复状态", err, saved.Status, saved.ErrorCode, saved.CommandExitCode)
		}
	}
	write("fail_restore", "")
	checkFailure(72, "compose_stack_rollback_restore_failed")
	if err := os.Remove(filepath.Join(directory, "fail_restore")); err != nil {
		t.Fatal(err)
	}
	checkFailure(71, "compose_stack_rollback_restored")
	read := func(file string) string {
		t.Helper()
		data, err := os.ReadFile(filepath.Join(directory, file))
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}
	if read(state+"current.yml") != content(current)+"\n" || read("restored") != "" {
		t.Fatal("恢复失败或配置文件被覆盖")
	}
	if err := os.Remove(filepath.Join(directory, "fail")); err != nil {
		t.Fatal(err)
	}
	attempt := prepare()
	if err := s.Run(ctx, attempt.ID); err != nil || runner.code != 0 {
		t.Fatal("回退未通过验收", err, runner.code)
	}
	if read(state+"current.yml") != content(prior)+"\n" {
		t.Fatal("验收通过后未保存回退镜像快照")
	}
	actions := read("actions")
	if strings.Count(actions, "up --detach --no-build --no-deps --pull never") != 5 || strings.Contains(actions, "cache") || strings.Count(actions, "--scale api=1 api") != 5 {
		t.Fatal("执行范围错误", actions)
	}
	var saved model.DeploymentRecord
	if err := db.First(&saved, "uuid = ?", attempt.ID).Error; err != nil || saved.Status != model.DeploymentSucceeded || saved.RollbackSourceID != source.ID {
		t.Fatal("回退结果异常", err, saved.Status)
	}
}

func stackRollbackHistory(t *testing.T, db *gorm.DB, directory, project, current string, content func(string) string) func(string) model.DeploymentRecord {
	t.Helper()
	repo := model.GitRepository{ID: uuid.NewString(), Name: "项目回退仓库", CloneURL: "https://example.test/orders.git", IsActive: true}
	app := model.Application{ID: uuid.NewString(), Name: "orders", RepositoryID: repo.ID, IsActive: true}
	target := model.DeploymentTarget{ID: uuid.NewString(), Platform: model.DeploymentSSH, HostID: dockerTestHostID, EnvironmentID: dockerTestEnvironmentID, WorkingDirectory: directory, IsActive: true}
	plan := model.DeploymentPlan{ID: uuid.NewString(), Kind: model.DeploymentPlanComposeStack, DeploymentTargetID: target.ID, IsActive: true, ComposeYAML: content(current)}
	for _, resource := range []any{&repo, &app, &target, &plan} {
		if err := db.Create(resource).Error; err != nil {
			t.Fatal(err)
		}
	}
	write := stackTestWriter(t, directory)
	state := ".edo/compose/" + project + "/"
	return func(image string) model.DeploymentRecord {
		t.Helper()
		record := stackTestSnapshot(content(image))
		record.ApplicationID, record.PipelineRunID, record.WorkflowNodeID = app.ID, uuid.NewString(), "deploy"
		record.DeploymentPlanID, record.TargetID, record.Platform, record.DeploymentPlanKind = plan.ID, target.ID, target.Platform, plan.Kind
		record.HostID, record.EnvironmentID, record.WorkingDirectory = target.HostID, target.EnvironmentID, target.WorkingDirectory
		record.Status, record.Operation = model.DeploymentSucceeded, model.DeploymentRelease
		if err := db.Create(&record).Error; err != nil {
			t.Fatal(err)
		}
		node := model.WorkflowNode{ID: "deploy", Type: model.WorkflowNodeDeploy, Config: model.WorkflowNodeConfig{DeploymentPlanID: record.DeploymentPlanID, Compose: &model.ComposeDeploymentSettings{ProjectName: project, Services: []string{"api", "cache"}}}}
		snapshot := map[string]any{"schema_version": model.WorkflowSchemaVersion, "stages": []model.WorkflowStage{{ID: "release", Tasks: []model.WorkflowNode{node}}},
			"deployment_plans":   map[string]any{"deploy": map[string]any{"id": plan.ID, "kind": plan.Kind, "compose_yaml": content(image)}},
			"deployment_targets": map[string]any{"deploy": map[string]any{"id": target.ID, "project_id": record.ProjectID, "department_id": record.DepartmentID, "host_id": target.HostID, "environment_id": target.EnvironmentID, "working_directory": directory, "platform": target.Platform}}}
		encoded, err := json.Marshal(snapshot)
		if err != nil {
			t.Fatal(err)
		}
		run := model.PipelineRun{ID: record.PipelineRunID, ApplicationID: app.ID, WorkflowSnapshot: string(encoded)}
		if err := db.Create(&run).Error; err != nil {
			t.Fatal(err)
		}
		write(state+record.ID+"/compose.yml", content(image)+"\n")
		write(state+"current.yml", content(image)+"\n")
		return record
	}
}

func stackTestWriter(t *testing.T, directory string) func(string, string) {
	return func(path, body string) {
		t.Helper()
		file := filepath.Join(directory, path)
		if err := os.MkdirAll(filepath.Dir(file), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, []byte(body), 0700); err != nil {
			t.Fatal(err)
		}
	}
}
