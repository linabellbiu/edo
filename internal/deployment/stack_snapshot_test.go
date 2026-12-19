package deployment

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"edo/internal/access"
	"edo/internal/cicd"
	"edo/internal/database"
	"edo/internal/dockerengine"
	"edo/internal/model"
	"edo/internal/secret"
	"edo/internal/sshdeploy"
)

func TestStackReleaseRejectsUnfrozenEnvAndCommands(t *testing.T) {
	scope := dockerengine.ComposeProjectScope{Services: []string{"app"}, WorkingDirectory: "/opt/app", ConfigurationParameters: "--env-file .env"}
	if _, err := stackInputFiles(t.Context(), scope); !errors.Is(err, errStackDynamic) {
		t.Fatal("不应信任主机中未随本次发布上传的文件")
	}
	snapshot := &stackReleaseSnapshot{Files: []stackEnvFile{{Path: ".env", Hash: strings.Repeat("a", 64)}}}
	record := stackTestSnapshot("services:\n  app:\n    image: app:v1\n    env_file: .env\n    command: $RUN")
	if _, _, _, err := readStackDefinition(&record, scope, snapshot); !errors.Is(err, errStackDynamic) {
		t.Fatal("不应允许动态命令", err)
	}
	if verifiedStackEnvFiles([]any{"./.env", "../different.env"}, snapshot) {
		t.Fatal("不应允许混入未核验路径")
	}
	record.UsesDeliveryVariables = true
	scope.VariableBindings = []model.DeliveryVariableBinding{{Name: "IMAGE_NAMESPACE", Kind: "env", VariableID: "namespace", Version: 1, IsSecret: true}}
	if validStackBindings(&record, scope) {
		t.Fatal("不应允许密钥变量")
	}
	if matchingStackInputs(snapshot, &stackReleaseSnapshot{Files: []stackEnvFile{{Path: ".env", Hash: strings.Repeat("b", 64)}}}) {
		t.Fatal("两次发布的仓库文件内容不一致")
	}
}

func TestComposeStackRollbackUsesActualTaggedImagesAndRepositoryEnv(t *testing.T) {
	s, db, endpoint := newDeploymentTestService(t)
	directory, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	ctx := deploymentExecutionTestContext()
	runner := &stackHostRunner{t: t, directory: directory}
	s.ssh = runner
	write := stackTestWriter(t, directory)
	const namespace = "registry.example.test/qa"
	const env = "IMAGE_NAMESPACE=registry.example.test/origin\nEDO_IMAGE_TAG=local\nHTTP_PORT=18090\nAPP_MESSAGE=private-content\n"
	write(".env", env)
	template := `name: orders
services:
  api:
    image: ${IMAGE_NAMESPACE}/api:${EDO_IMAGE_TAG}
    env_file: [.env]
  cache:
    image: ${IMAGE_NAMESPACE}/cache:${EDO_IMAGE_TAG}
    env_file: [./.env]
    ports: ["${HTTP_BIND:-0.0.0.0}:${HTTP_PORT:-18090}:8080"]
    depends_on: [api]`
	content := func(tag string) string {
		return strings.NewReplacer("${IMAGE_NAMESPACE}", namespace, "${EDO_IMAGE_TAG}", tag, "env_file:", "environment: {IMAGE_NAMESPACE: '${IMAGE_NAMESPACE}'}\n    env_file:").Replace(template)
	}
	manager, err := secret.New(base64.StdEncoding.EncodeToString([]byte(strings.Repeat("m", 32))))
	if err != nil {
		t.Fatal(err)
	}
	permissions, err := access.NewService(db)
	if err != nil {
		t.Fatal(err)
	}
	s.ConfigureReleaseVariables(manager, permissions)
	project := database.DefaultProjectID(database.DefaultDepartmentID)
	configureDeploymentAuthorizationTestActor(t, db, project, database.DefaultDepartmentID, "operator", "delivery_variable.execute")
	variables := cicd.New(db, manager, nil)
	value := namespace
	if _, err := variables.SaveVariable(ctx, "operator", "", cicd.VariableInput{Name: "IMAGE_NAMESPACE", Kind: "env", Usage: "deploy", Value: &value, IsActive: true}); err != nil {
		t.Fatal(err)
	}
	bindings, err := variables.FreezeVariables(ctx, project, "", "", "deploy", "refs/tags/v1", []string{"IMAGE_NAMESPACE"})
	if err != nil || len(bindings) != 1 {
		t.Fatal(err)
	}
	apiID, cacheID := strings.Repeat("a", 64), strings.Repeat("b", 64)
	hash := func(ref string) string { return fmt.Sprintf("%x", sha256.Sum256([]byte(ref))) }
	imageID := func(ref string) string { return "sha256:" + hash("image:"+ref) }
	ref := func(name, tag string) string { return namespace + "/" + name + ":" + tag }
	var active atomic.Value
	var retag atomic.Bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			t.Error("镜像检查不应写入")
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		w.Header().Set("API-Version", "1.54")
		w.Header().Set("Content-Type", "application/json")
		current := active.Load().(string)
		labels := func(name string) map[string]string {
			return map[string]string{"com.docker.compose.service": name, "com.docker.compose.project": "orders", "com.docker.compose.project.working_dir": directory, "com.docker.compose.config-hash": hash(ref(name, current))}
		}
		switch {
		case strings.HasSuffix(r.URL.Path, "/_ping"):
		case strings.HasSuffix(r.URL.Path, "/containers/json"):
			_ = json.NewEncoder(w).Encode([]any{map[string]any{"Id": apiID, "Labels": labels("api")}, map[string]any{"Id": cacheID, "Labels": labels("cache")}})
		case strings.Contains(r.URL.Path, "/containers/"):
			id, name := apiID, "api"
			if strings.Contains(r.URL.Path, cacheID) {
				id, name = cacheID, "cache"
			}
			image := ref(name, current)
			_ = json.NewEncoder(w).Encode(map[string]any{"Id": id, "Image": imageID(image), "Config": map[string]any{"Image": image, "Labels": labels(name)}, "State": map[string]any{"Status": "running", "Running": true}})
		case strings.Contains(r.URL.Path, "/images/"):
			_, raw, _ := strings.Cut(r.URL.Path, "/images/")
			image := strings.TrimSuffix(raw, "/json")
			if retag.Load() && image == ref("api", "v1") {
				image = ref("api", "other")
			}
			_ = json.NewEncoder(w).Encode(map[string]string{"Id": imageID(image)})
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(server.Close)
	if err := db.Model(&model.DockerEndpoint{}).Where("uuid = ?", endpoint).Update("host", server.URL).Error; err != nil {
		t.Fatal(err)
	}
	release := stackRollbackHistory(t, db, directory, "orders", "v2", content)
	deploy := func(tag string) model.DeploymentRecord {
		t.Helper()
		active.Store(tag)
		record := release(tag)
		record.UsesDeliveryVariables = true
		var run model.PipelineRun
		if err := db.First(&run, "uuid = ?", record.PipelineRunID).Error; err != nil {
			t.Fatal(err)
		}
		var snapshot map[string]any
		if err := json.Unmarshal([]byte(run.WorkflowSnapshot), &snapshot); err != nil {
			t.Fatal(err)
		}
		snapshot["authority_id"] = "operator"
		snapshot["variable_bindings"] = map[string]any{"deploy": bindings}
		snapshot["deployment_plans"].(map[string]any)["deploy"].(map[string]any)["compose_yaml"] = template
		node := model.WorkflowNode{ID: "deploy", Type: model.WorkflowNodeDeploy, Config: model.WorkflowNodeConfig{
			DeploymentPlanID: record.DeploymentPlanID, DeploymentParameters: "--env-file .env",
			Compose: &model.ComposeDeploymentSettings{ProjectName: "orders"},
		}}
		snapshot["stages"] = []model.WorkflowStage{{ID: "release", Tasks: []model.WorkflowNode{node}}}
		encoded, err := json.Marshal(snapshot)
		if err != nil {
			t.Fatal(err)
		}
		if err := db.Model(&run).Updates(map[string]any{"workflow_snapshot": string(encoded), "ref": "refs/tags/" + tag}).Error; err != nil {
			t.Fatal(err)
		}
		staged := WithPreparedFiles(ctx, []sshdeploy.FileInput{{Directory: directory, Path: ".env", Digest: "sha256:" + hash(env)}})
		record.ComposeRollbackSnapshot, err = s.captureStackRelease(staged, &record)
		if err != nil || record.ComposeRollbackSnapshot == "" || strings.Contains(record.ComposeRollbackSnapshot, "private-content") || strings.Contains(record.ComposeRollbackSnapshot, namespace) {
			t.Fatal("快照未保存或泄露变量", err)
		}
		if err := db.Model(&record).Updates(map[string]any{"compose_rollback_snapshot": record.ComposeRollbackSnapshot, "uses_delivery_variables": true}).Error; err != nil {
			t.Fatal(err)
		}
		return record
	}
	first := deploy("v1")
	second := deploy("v2")
	retag.Store(true)
	if preview, err := s.RollbackPreview(ctx, second.ID); err != nil || preview.CanRollback || preview.Reason != errStackImages.Error() {
		t.Fatal("不应回退到重打标签后的镜像", err, preview)
	}
	retag.Store(false)
	preview, err := s.RollbackPreview(ctx, second.ID)
	if err != nil || !preview.CanRollback || len(preview.StackChanges) != 2 || preview.StackPreviousID != first.ID {
		t.Fatal("应允许回退两个镜像", err, preview)
	}
	request := func() *model.DeploymentRecord {
		t.Helper()
		attempt, err := s.RollbackChecked(ctx, second.ID, "operator", RollbackConfirmation{
			ExpectedSourceUpdatedAt: preview.SourceUpdatedAt, ExpectedStackFingerprint: preview.StackFingerprint,
		})
		if err != nil {
			t.Fatal(err)
		}
		return attempt
	}
	write("bin/flock", "#!/bin/sh\nexit 0\n")
	if _, err := os.Stat("/usr/bin/sha256sum"); err != nil {
		write("bin/sha256sum", "#!/bin/sh\nexec /usr/bin/shasum -a 256 \"$@\"\n")
	}
	for _, service := range []string{"api", "cache"} {
		for _, tag := range []string{"v1", "v2"} {
			image := ref(service, tag)
			write(service+":"+tag, image+" "+imageID(image)+" "+hash(image))
		}
	}
	write("bin/docker", strings.NewReplacer("API_ID", apiID, "CACHE_ID", cacheID).Replace(`#!/bin/sh
set -eu
[ "$IMAGE_NAMESPACE" = registry.example.test/qa ] || exit 1
for arg do last=$arg; done
case "$1" in
image) read -r image id hash <"${last##*/}" || :; echo "$id";;
inspect)
 case "$last" in API_ID) name=api;; CACHE_ID) name=cache;; *) exit 2;; esac
 tag=v2; [ ! -f switched ] || tag=v1
 read -r image id hash <"$name:$tag" || :
 case "$3" in *Config.Image*) echo "$image $hash";; *config-hash*) echo "$id true $hash";; *) echo "$id true healthy";; esac;;
compose)
 [ "$4" = --env-file ] && [ "$5" = .env ] || exit 3
 while [ "$1" != --file ]; do shift; done
 file=$2
 shift 2
 case "$1" in
 config)
  if [ "$2" = --hash ]; then
   tag=v1; case "$file" in */current.yml) tag=v2;; esac
   read -r image id hash <"$last:$tag" || :
   echo "$last $hash"
  fi;;
 ps) if [ "$last" = api ]; then echo API_ID; else echo CACHE_ID; fi;;
 up) echo "$*" >switched;;
 *) exit 4;;
 esac;;
*) exit 5;;
esac
`))
	write(".env", env+"CHANGED=true\n")
	if err := s.Run(ctx, request().ID); err == nil || runner.code != 22 {
		t.Fatalf("未拦截主机文件漂移 %v %d", err, runner.code)
	}
	if _, err := os.Stat(filepath.Join(directory, "switched")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("文件漂移仍执行回退")
	}
	write(".env", env)
	attempt := request()
	if err := s.Run(ctx, attempt.ID); err != nil || runner.code != 0 || attempt.ComposeRollbackSnapshot != first.ComposeRollbackSnapshot {
		t.Fatalf("回退未通过镜像与配置验收 %v %d", err, runner.code)
	}
	if actual, err := os.ReadFile(filepath.Join(directory, ".edo/compose/orders/current.yml")); err != nil || string(actual) != content("v1")+"\n" {
		t.Fatal("回退后未保留原始镜像标签与配置", err)
	}
}
