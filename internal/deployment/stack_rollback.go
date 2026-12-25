package deployment

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"reflect"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"go.yaml.in/yaml/v3"

	"edo/internal/database"
	"edo/internal/dockerengine"
	"edo/internal/model"
	"edo/internal/sshdeploy"
)

type StackImageChange struct {
	Service  string `json:"service"`
	Current  string `json:"current"`
	Target   string `json:"target"`
	Replicas int    `json:"replicas"`
}

type stackRollbackService struct {
	StackImageChange
	CurrentID, TargetID string
	ConfigHash          string
	TargetConfigHash    string `json:",omitempty"`
	Containers          []string
}

type stackRollbackPlan struct {
	SourceID, PreviousID, Endpoint, Project, Directory            string
	SourceDigest, PreviousDigest, CurrentFileHash, TargetFileHash string
	Services                                                      []stackRollbackService
	Files                                                         []stackEnvFile                  `json:",omitempty"`
	Bindings                                                      []model.DeliveryVariableBinding `json:",omitempty"`
	UseSudo                                                       bool
	Timeout                                                       int
	previous                                                      model.DeploymentRecord
}

func (p *stackRollbackPlan) fingerprint() string {
	data, err := json.Marshal(p)
	if err != nil {
		return ""
	}
	return fmt.Sprintf("%x", sha256.Sum256(data))
}

var (
	errStackHistory  = errors.New("需要同一位置上连续两次成功发布的 Compose 配置快照")
	errStackDynamic  = errors.New("无法核实镜像或外部配置，请从流水线重新发布常驻服务")
	errStackChanged  = errors.New("项目、服务或镜像以外的配置已变化，请通过流水线重新发布")
	errStackBaseline = errors.New("无法核实当前项目、镜像或全部副本，请检查部署位置与运行状态")
	errStackImages   = errors.New("目标主机的镜像已丢失或标签指向已变化，不能回退")
	errStackNoChange = errors.New("两次发布的服务镜像相同，无需回退")
)

// 静态快照要求所有服务都有摘要，且没有需要再次求值的外部配置。不能运行历史脚本。
func staticStackSnapshot(record *model.DeploymentRecord, scope dockerengine.ComposeProjectScope) (map[string]any, map[string]string, string, error) {
	return readStackDefinition(record, scope, nil)
}

func readStackDefinition(record *model.DeploymentRecord, scope dockerengine.ComposeProjectScope, snapshot *stackReleaseSnapshot) (map[string]any, map[string]string, string, error) {
	if scope.CustomScript || scope.EnvFile != "" || len(scope.ConfigurationFiles) > 0 || len(scope.CompletionServices) > 0 || scope.RequiresHealthURL || scope.AdoptExisting ||
		snapshot == nil && (record.UsesDeliveryVariables || scope.ConfigurationParameters != "" || len(scope.VariableBindings) > 0) {
		return nil, nil, "", errStackDynamic
	}
	content, err := frozenComposeContent(record)
	if err != nil || uuid.Validate(record.ID) != nil {
		return nil, nil, "", errStackHistory
	}
	if snapshot == nil && strings.Contains(content, "$") {
		return nil, nil, "", errStackDynamic
	}
	var doc map[string]any
	decoder := yaml.NewDecoder(strings.NewReader(content))
	if err := decoder.Decode(&doc); err != nil || decoder.Decode(new(any)) != io.EOF {
		return nil, nil, "", errStackHistory
	}
	for _, key := range []string{"include", "secrets", "configs"} {
		if _, ok := doc[key]; ok {
			return nil, nil, "", errStackDynamic
		}
	}
	services, ok := doc["services"].(map[string]any)
	if !ok || len(services) != len(scope.Services) || len(services) == 0 {
		return nil, nil, "", errStackChanged
	}
	images := make(map[string]string)
	// 允许仓库 ENV 参与端口、容器环境插值。其他字段（尤其命令、卷、项目名）仍须为静态内容。
	fixed := maps.Clone(doc)
	delete(fixed, "services")
	unresolved := make(map[string]any, len(services))
	fixed["services"] = unresolved
	for _, name := range scope.Services {
		service, ok := services[name].(map[string]any)
		if !ok {
			return nil, nil, "", errStackChanged
		}
		for _, key := range []string{"build", "extends", "profiles", "post_start", "pre_stop", "secrets", "configs", "label_file", "provider", "develop"} {
			if _, ok := service[key]; ok {
				return nil, nil, "", errStackDynamic
			}
		}
		if files, ok := service["env_file"]; ok && !verifiedStackEnvFiles(files, snapshot) {
			return nil, nil, "", errStackDynamic
		}
		if env, ok := service["environment"]; ok && !staticStackEnvironment(env) {
			return nil, nil, "", errStackDynamic
		}
		image, _ := service["image"].(string)
		if _, err := validateImage(image, snapshot == nil); err != nil || strings.TrimSpace(image) != image {
			return nil, nil, "", errStackDynamic
		}
		images[name] = image
		delete(service, "image")
		check := maps.Clone(service)
		if snapshot != nil && (len(snapshot.Files) > 0 || len(snapshot.Bindings) > 0) {
			delete(check, "environment")
			delete(check, "ports")
		}
		unresolved[name] = check
	}
	if encoded, err := json.Marshal(fixed); err != nil || strings.Contains(string(encoded), "$") {
		return nil, nil, "", errStackDynamic
	}
	return doc, images, fmt.Sprintf("%x", sha256.Sum256([]byte(content+"\n"))), nil
}

func staticStackEnvironment(value any) bool {
	switch entries := value.(type) {
	case map[string]any:
		for _, entry := range entries {
			if entry == nil {
				return false
			}
		}
	case []any:
		for _, entry := range entries {
			setting, ok := entry.(string)
			if !ok || !strings.Contains(setting, "=") {
				return false
			}
		}
	default:
		return false
	}
	return true
}

func sameStackLocation(a, b *model.DeploymentRecord) bool {
	return a.Platform == model.DeploymentSSH && a.DeploymentPlanKind == model.DeploymentPlanComposeStack &&
		a.ProjectID == b.ProjectID && a.DepartmentID == b.DepartmentID && a.ApplicationID == b.ApplicationID &&
		a.DeploymentPlanID == b.DeploymentPlanID && a.DeploymentPlanKind == b.DeploymentPlanKind && a.TargetID == b.TargetID &&
		a.RuntimeID == b.RuntimeID && a.HostID == b.HostID && a.EnvironmentID == b.EnvironmentID &&
		a.WorkingDirectory == b.WorkingDirectory && a.Platform == b.Platform
}

func (s *Service) buildStackRollback(ctx context.Context, source *model.DeploymentRecord) (*stackRollbackPlan, error) {
	if source.Status != model.DeploymentSucceeded || source.ApplicationID == "" || source.PipelineRunID == "" || source.TargetID == "" || source.DeploymentPlanID == "" || source.WorkflowNodeID == "" || s.ssh == nil || s.docker == nil {
		return nil, errStackHistory
	}
	if _, err := s.currentDeployment(ctx, source.ID); err != nil {
		return nil, errors.Join(errStackBaseline, err)
	}
	timeout, ok := effectiveSSHTimeout(source)
	if !ok || timeout < 60*time.Second {
		return nil, errStackHistory
	}
	var run model.PipelineRun
	db := s.db.WithContext(ctx)
	if err := db.Where("uuid = ? AND application_id = ? AND project_id = ? AND department_id = ?", source.PipelineRunID, source.ApplicationID, source.ProjectID, source.DepartmentID).First(&run).Error; err != nil {
		return nil, errors.Join(errStackHistory, err)
	}
	plan, target, err := s.rollbackPlanTarget(ctx, source, run)
	if err != nil || plan.Kind != model.DeploymentPlanComposeStack || target.Platform != source.Platform || target.ID != source.TargetID ||
		target.HostID != source.HostID || target.WorkingDirectory != source.WorkingDirectory || target.EnvironmentID != source.EnvironmentID {
		return nil, errors.Join(errStackChanged, err)
	}
	var previous model.DeploymentRecord
	err = db.Where("id < ? AND application_id = ? AND project_id = ? AND department_id = ? AND target_id = ? AND status = ?", source.RowID, source.ApplicationID, source.ProjectID, source.DepartmentID, source.TargetID, model.DeploymentSucceeded).Order("id DESC").First(&previous).Error
	if err != nil || previous.RuntimeDeletedAt != nil || previous.CommandTimeout != source.CommandTimeout || !sameStackLocation(source, &previous) {
		return nil, errors.Join(errStackHistory, err)
	}
	endpoint, scope, err := s.composeRuntimeScope(ctx, source)
	if err != nil {
		return nil, errors.Join(errStackBaseline, err)
	}
	priorEndpoint, priorScope, err := s.composeRuntimeScope(ctx, &previous)
	if err != nil || priorEndpoint != endpoint || scope.ProjectName != priorScope.ProjectName || scope.UseSudo != priorScope.UseSudo || !slices.Equal(scope.Services, priorScope.Services) {
		return nil, errors.Join(errStackChanged, err)
	}
	currentSnapshot, err := stackReleaseIdentity(source, endpoint, scope)
	if err != nil {
		return nil, err
	}
	priorSnapshot, err := stackReleaseIdentity(&previous, priorEndpoint, priorScope)
	if err != nil || !matchingStackInputs(currentSnapshot, priorSnapshot) {
		return nil, errors.Join(errStackChanged, err)
	}
	current, images, fileHash, err := readStackDefinition(source, scope, currentSnapshot)
	if err != nil {
		return nil, err
	}
	prior, old, priorHash, err := readStackDefinition(&previous, priorScope, priorSnapshot)
	if err != nil {
		return nil, err
	}
	if !reflect.DeepEqual(current, prior) {
		return nil, errStackChanged
	}
	refs := make([]string, 0, len(images)*2)
	frozen := make(map[string]string)
	for _, service := range scope.Services {
		refs = append(refs, images[service], old[service])
		if currentSnapshot != nil {
			if currentSnapshot.Services[service].Count != priorSnapshot.Services[service].Count {
				return nil, errStackChanged
			}
			for _, entry := range []struct{ ref, id string }{
				{images[service], currentSnapshot.Services[service].ImageID},
				{old[service], priorSnapshot.Services[service].ImageID},
			} {
				if id := frozen[entry.ref]; id != "" && id != entry.id {
					return nil, errStackImages
				}
				frozen[entry.ref] = entry.id
			}
		}
	}
	if maps.Equal(images, old) {
		return nil, errStackNoChange
	}
	readCtx, cancel := context.WithTimeout(database.WithDeploymentInfrastructure(ctx), 15*time.Second)
	defer cancel()
	var state dockerengine.RuntimeState
	var ids map[string]string
	if currentSnapshot == nil {
		state, ids, err = s.docker.ComposeRollbackImages(readCtx, endpoint, scope, refs)
	} else {
		state, ids, err = s.docker.VerifiedComposeRollbackImages(readCtx, endpoint, scope, refs, frozen)
	}
	if errors.Is(err, dockerengine.ErrComposeImageUnavailable) {
		return nil, errors.Join(errStackImages, err)
	}
	if err != nil || len(state.Services) != len(scope.Services) {
		return nil, errors.Join(errStackBaseline, err)
	}
	result := &stackRollbackPlan{SourceID: source.ID, PreviousID: previous.ID, Endpoint: endpoint, Project: scope.ProjectName, Directory: source.WorkingDirectory,
		SourceDigest: source.CommandDigest, PreviousDigest: previous.CommandDigest, CurrentFileHash: fileHash, TargetFileHash: priorHash, UseSudo: scope.UseSudo, Timeout: int(timeout / time.Second), previous: previous}
	if currentSnapshot != nil {
		result.Files, result.Bindings = currentSnapshot.Files, currentSnapshot.Bindings
	}
	for _, service := range state.Services {
		if service.Count < 1 || service.Count != service.ReadyCount || service.Count != len(service.Containers) {
			return nil, errStackBaseline
		}
		change := stackRollbackService{StackImageChange: StackImageChange{Service: service.Name, Current: images[service.Name], Target: old[service.Name], Replicas: service.Count},
			CurrentID: ids[images[service.Name]], TargetID: ids[old[service.Name]], ConfigHash: service.Containers[0].ConfigurationHash}
		if !validStackHash(change.ConfigHash) {
			return nil, errStackBaseline
		}
		if currentSnapshot != nil {
			expected := currentSnapshot.Services[service.Name]
			if expected.Hash != change.ConfigHash || expected.Count != service.Count {
				return nil, errStackBaseline
			}
			change.TargetConfigHash = priorSnapshot.Services[service.Name].Hash
			if change.Current == change.Target && change.ConfigHash != change.TargetConfigHash {
				return nil, errStackChanged
			}
		}
		for _, container := range service.Containers {
			if !validStackHash(container.ID) || !container.Running || container.ConfigurationHash != change.ConfigHash || container.Image != change.Current || container.ImageID != change.CurrentID {
				return nil, errStackBaseline
			}
			change.Containers = append(change.Containers, container.ID)
		}
		slices.Sort(change.Containers)
		result.Services = append(result.Services, change)
	}
	return result, nil
}

func validStackHash(value string) bool {
	_, err := hex.DecodeString(value)
	return err == nil && len(value) == 64
}

func (s *Service) previewStackRollback(ctx context.Context, source *model.DeploymentRecord, preview *RollbackPreview) (*RollbackPreview, error) {
	plan, err := s.buildStackRollback(ctx, source)
	if err != nil {
		s.logger.WarnContext(ctx, "Compose 项目回退预检未通过", "operation", "compose_stack_rollback_preview", "deployment_id", source.ID, "err", err)
		for _, reason := range []error{errStackHistory, errStackDynamic, errStackChanged, errStackBaseline, errStackImages, errStackNoChange} {
			if errors.Is(err, reason) {
				preview.Reason = reason.Error()
				return preview, nil
			}
		}
		return nil, s.rollbackValidationError(source, "compose_stack_rollback_preview", err)
	}
	preview.StackProject, preview.StackFingerprint, preview.StackPreviousID = plan.Project, plan.fingerprint(), plan.PreviousID
	preview.StackPrevious = &RollbackVersion{CreatedAt: plan.previous.CreatedAt}
	for _, change := range plan.Services {
		if change.Current != change.Target {
			preview.StackChanges = append(preview.StackChanges, change.StackImageChange)
		}
	}
	preview.CanRollback = preview.StackFingerprint != "" && len(preview.StackChanges) > 0
	return preview, nil
}

func (s *Service) requestStackRollback(ctx context.Context, source *model.DeploymentRecord, actor string, expected *RollbackConfirmation) (*model.DeploymentRecord, error) {
	if expected == nil || !validStackHash(expected.ExpectedStackFingerprint) || expected.ExpectedSourceUpdatedAt != source.UpdatedAt.Format(time.RFC3339Nano) {
		s.logger.WarnContext(ctx, "缺少 Compose 项目回退确认", "operation", "compose_stack_rollback_confirm", "deployment_id", source.ID, "err", ErrRollbackTargetChanged)
		return nil, ErrRollbackTargetChanged
	}
	key, _ := rollbackIdempotencyKey(source.ID, 1)
	latest, err := findLatestRollbackAttempt(s.db.WithContext(ctx), source.ID, key)
	if err != nil {
		return nil, s.rollbackValidationError(source, "compose_stack_rollback_latest", err)
	}
	if latest != nil && latest.Status != model.DeploymentFailed {
		if !sameStackLocation(source, latest) || latest.PipelineRunID != source.PipelineRunID || latest.WorkflowNodeID != source.WorkflowNodeID || latest.ComposeDigest != expected.ExpectedStackFingerprint || latest.RollbackSourceID != source.ID {
			s.logger.WarnContext(ctx, "Compose 项目回退记录与确认内容不一致", "operation", "compose_stack_rollback_match", "deployment_id", source.ID, "err", ErrRollbackTargetChanged)
			return nil, ErrRollbackTargetChanged
		}
		return latest, nil
	}
	plan, err := s.buildStackRollback(ctx, source)
	if err != nil || plan.fingerprint() != expected.ExpectedStackFingerprint {
		s.logger.WarnContext(ctx, "Compose 项目回退快照已变化", "operation", "compose_stack_rollback_validate", "deployment_id", source.ID, "err", errors.Join(err, ErrRollbackTargetChanged))
		return nil, ErrRollbackTargetChanged
	}
	now := time.Now().UTC()
	prior := plan.previous
	prototype := &model.DeploymentRecord{ProjectID: source.ProjectID, DepartmentID: source.DepartmentID, ApplicationID: source.ApplicationID, PipelineRunID: source.PipelineRunID, WorkflowNodeID: source.WorkflowNodeID,
		DeploymentPlanID: source.DeploymentPlanID, DeploymentPlanKind: source.DeploymentPlanKind, TargetID: source.TargetID, Operation: model.DeploymentRollback, Status: model.DeploymentQueued,
		CommandScript: prior.CommandScript, CommandDigest: prior.CommandDigest, CommandTimeout: prior.CommandTimeout, ComposeDigest: expected.ExpectedStackFingerprint,
		UsesDeliveryVariables: prior.UsesDeliveryVariables, ComposeRollbackSnapshot: prior.ComposeRollbackSnapshot,
		ArtifactID: prior.ArtifactID, Image: prior.Image, RequestedBy: actor, ApprovedBy: &actor, ApprovedAt: &now, CreatedAt: now, UpdatedAt: now}
	copyTargetSnapshot(prototype, source)
	record, _, err := s.createRollbackAttempt(ctx, source, prototype)
	if err != nil {
		return nil, s.rollbackValidationError(source, "compose_stack_rollback_enqueue", err)
	}
	if !sameStackLocation(source, record) || record.PipelineRunID != source.PipelineRunID || record.WorkflowNodeID != source.WorkflowNodeID || record.ComposeDigest != prototype.ComposeDigest || record.RollbackSourceID != source.ID {
		s.logger.WarnContext(ctx, "Compose 项目回退任务与确认内容不一致", "operation", "compose_stack_rollback_check_task", "deployment_id", source.ID, "err", ErrRollbackTargetChanged)
		return nil, ErrRollbackTargetChanged
	}
	return record, nil
}

func (s *Service) executeStackRollback(ctx context.Context, record *model.DeploymentRecord) (*int, error) {
	source, err := s.rollbackSource(ctx, record.RollbackSourceID)
	if err != nil {
		return nil, err
	}
	if !sameStackLocation(source, record) || record.PipelineRunID != source.PipelineRunID || record.WorkflowNodeID != source.WorkflowNodeID || record.RolloutTimeout != source.RolloutTimeout || source.UpdatedAt.After(record.CreatedAt) {
		return nil, ErrRollbackTargetChanged
	}
	plan, err := s.buildStackRollback(ctx, source)
	if err != nil || plan.fingerprint() != record.ComposeDigest || record.CommandScript != plan.previous.CommandScript || record.CommandDigest != plan.PreviousDigest ||
		record.Image != plan.previous.Image || record.ArtifactID != plan.previous.ArtifactID || record.CommandTimeout != plan.previous.CommandTimeout ||
		record.UsesDeliveryVariables != plan.previous.UsesDeliveryVariables || record.ComposeRollbackSnapshot != plan.previous.ComposeRollbackSnapshot {
		return nil, errors.Join(ErrRollbackTargetChanged, err)
	}
	script, err := stackRollbackScript(plan, record.ID)
	if err != nil {
		return nil, err
	}
	if err := s.requireExecutionPermission(ctx, record); err != nil {
		return nil, err
	}
	var environment map[string]string
	if record.UsesDeliveryVariables {
		environment = releaseEnvironment(ctx)
		if len(environment) != len(plan.Bindings) || len(releaseEnvFiles(ctx)) > 0 || releaseConfiguration(ctx) != nil {
			return nil, ErrRollbackTargetChanged
		}
		for _, binding := range plan.Bindings {
			if _, ok := environment[binding.Name]; !ok {
				return nil, ErrRollbackTargetChanged
			}
		}
	}
	result, err := s.ssh.RunHostDeploymentScript(ctx, sshdeploy.Input{
		HostID: source.HostID, EnvironmentID: source.EnvironmentID, WorkingDirectory: source.WorkingDirectory,
		ComposeDockerSudo: plan.UseSudo, Script: script, Timeout: time.Duration(plan.Timeout) * time.Second, Environment: environment,
	})
	if !result.Started {
		return nil, errors.Join(errors.New("Compose 项目回退未启动"), err)
	}
	if err != nil || result.ExitCode != 0 {
		return &result.ExitCode, errors.Join(fmt.Errorf("Compose 项目回退未通过验收，退出码 %d", result.ExitCode), err)
	}
	return &result.ExitCode, nil
}

func stackRollbackFailureDetails(err error, exitCode *int) (string, string) {
	if errors.Is(err, ErrRollbackTargetChanged) {
		return "compose_stack_rollback_drift", "项目、配置或运行实例已变化，请重新预检"
	}
	if exitCode != nil {
		switch *exitCode {
		case 20, 21, 22, 29:
			return "compose_stack_rollback_snapshot", "主机上的发布目录或配置快照不匹配，请检查发布记录与目录"
		case 23, 74:
			return "compose_stack_rollback_lock", "无法取得 Compose 项目锁，请确认主机支持文件锁且没有其他任务在执行"
		case 24, 25, 26, 27, 28:
			return "compose_stack_rollback_verification", "项目配置、镜像或副本未通过核验，请检查运行状态与本地镜像"
		case 71:
			return "compose_stack_rollback_restored", "回退未通过验收，原镜像已恢复并通过检查"
		case 72:
			return "compose_stack_rollback_restore_failed", "回退失败，无法确认原镜像已恢复，请立即检查服务状态"
		}
	}
	return "compose_stack_rollback_failed", "Compose 项目回退失败，请核对发布快照、镜像和当前服务状态"
}
