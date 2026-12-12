package deployment

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"sort"
	"strings"
	"time"

	"github.com/distribution/reference"
	"github.com/google/uuid"

	"edo/internal/access"
	"edo/internal/composeconfig"
	"edo/internal/configfile"
	"edo/internal/database"
	"edo/internal/dockerengine"
	"edo/internal/model"
	"edo/internal/sshdeploy"
)

var ErrContainerRecreateBaseline = errors.New("原发布配置或镜像已变化，请重新发布后再重建")
var ErrContainerControlBusy = errors.New("该 Compose 项目正在执行其他操作，请稍后重试")
var ErrComposeLockUnavailable = errors.New("Compose 文件锁不可用，请检查执行环境的 flock 工具、锁路径和文件系统权限")

type ContainerControlConfirmation struct {
	Digest string `json:"digest"`
}

type ContainerControlResult struct {
	Runtime *RuntimeState
	Plan    *dockerengine.ComposeContainerControlPlan
}

func ContainerControlPermission(action string) string {
	switch action {
	case "restart":
		return access.PermissionContainerRestart
	case "stop":
		return access.PermissionContainerStop
	case "recreate":
		return access.PermissionContainerRecreate
	}
	return ""
}

func (s *Service) requireComposeRuntimeActionPermission(ctx context.Context, record *model.DeploymentRecord, actorID, action string) error {
	if isShellRuntime(record) {
		return nil
	}
	if record.DeploymentPlanKind != model.DeploymentPlanComposeStack && record.DeploymentPlanKind != model.DeploymentPlanDocker && record.DeploymentPlanKind != model.DeploymentPlanCompose {
		return nil
	}
	permission := ContainerControlPermission(action)
	if permission == "" {
		return ErrRuntimeControlInvalid
	}
	return s.requireCurrentActorPermission(ctx, record, actorID, permission)
}

func (s *Service) requireContainerControl(ctx context.Context, record *model.DeploymentRecord, actorID, action string) error {
	scope, ok := database.DepartmentScopeFromContext(ctx)
	if !ok || scope.UserID != actorID || ContainerControlPermission(action) == "" {
		return s.executionAuthorizationDenied(ctx, record, "container_control_actor", actorID, ContainerControlPermission(action), ErrRuntimeControlInvalid)
	}
	for _, permission := range []string{access.PermissionDeploymentRead, ContainerControlPermission(action)} {
		if err := s.requireCurrentActorPermission(ctx, record, actorID, permission); err != nil {
			return err
		}
	}
	if action == "recreate" && record.UsesDeliveryVariables {
		return s.requireCurrentActorPermission(ctx, record, actorID, "delivery_variable.execute")
	}
	return nil
}

func (s *Service) ContainerControlPreview(ctx context.Context, deploymentID, containerID, actorID, action string) (*dockerengine.ComposeContainerControlPlan, error) {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	if ContainerControlPermission(action) == "" || len(containerID) != 64 {
		s.logger.Warn("容器运行操作参数无效", "operation", "container_control_preview", "deployment_id", deploymentID, "action", action)
		return nil, ErrRuntimeControlInvalid
	}
	record, err := s.currentDeployment(ctx, deploymentID)
	if err != nil {
		return nil, err
	}
	if err = s.requireContainerControl(ctx, record, actorID, action); err != nil {
		return nil, err
	}
	plan, _, err := s.containerControlPlan(ctx, record, containerID, actorID, action)
	if err != nil {
		return nil, s.containerControlError(record, containerID, action, err)
	}
	return plan, nil
}

func (s *Service) ControlContainer(ctx context.Context, deploymentID, containerID, actorID, action string, confirmation ContainerControlConfirmation) (*ContainerControlResult, error) {
	if len(confirmation.Digest) != 64 {
		s.logger.Warn("容器操作缺少有效确认", "operation", "container_control_validate", "deployment_id", deploymentID, "container_id", containerID, "action", action)
		return nil, ErrRuntimeControlInvalid
	}
	plan, err := s.ContainerControlPreview(ctx, deploymentID, containerID, actorID, action)
	if err != nil {
		return nil, err
	}
	if plan.Digest != confirmation.Digest {
		s.logger.Warn("容器或配置确认已失效", "operation", "container_control_confirmation", "deployment_id", deploymentID, "container_id", containerID, "action", action, "err", dockerengine.ErrContainerControlChanged)
		return nil, dockerengine.ErrContainerControlChanged
	}
	record, err := s.currentDeployment(ctx, deploymentID)
	if err != nil {
		return nil, err
	}
	lock, err := s.acquireTargetLock(ctx, record)
	if err != nil {
		return nil, s.containerControlError(record, containerID, action, err)
	}
	if lock != nil {
		defer func() {
			release, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
			defer cancel()
			if err := lock.Release(release); err != nil {
				s.logger.Error("释放容器操作锁失败", "operation", "container_control_unlock", "deployment_id", deploymentID, "err", err)
			}
		}()
	}
	// 锁内再次读取当前部署、权限及确认范围，旧确认和重复请求不能复用。
	record, err = s.currentDeployment(ctx, deploymentID)
	if err != nil {
		return nil, err
	}
	if err = s.requireContainerControl(ctx, record, actorID, action); err != nil {
		return nil, err
	}
	plan, configuration, err := s.containerControlPlan(ctx, record, containerID, actorID, action)
	if err != nil {
		return nil, s.containerControlError(record, containerID, action, err)
	}
	if plan.Digest != confirmation.Digest {
		s.logger.Warn("容器或配置确认已失效", "operation", "container_control_confirmation", "deployment_id", deploymentID, "container_id", containerID, "action", action, "err", dockerengine.ErrContainerControlChanged)
		return nil, dockerengine.ErrContainerControlChanged
	}
	timeout := time.Duration(record.RolloutTimeout) * time.Second
	if timeout < 30*time.Second || timeout > time.Hour {
		timeout = 5 * time.Minute
	}
	execution, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	var result dockerengine.RuntimeState
	effective := action
	if plan.EffectiveAction != "" {
		effective = plan.EffectiveAction
	}
	authorize := func() error {
		if err := s.requireContainerControl(execution, record, actorID, action); err != nil {
			return err
		}
		return s.authorizeConfigurationControl(execution, record, actorID, effective, configuration)
	}
	snapshotKey := s.controlSnapshotKey(ctx, record)
	if err = authorize(); err != nil {
		return nil, err
	}
	if plan.Kind == "custom" {
		result, err = s.controlCustomContainer(execution, record, plan, actorID, configuration)
	} else if plan.SingleCompose {
		if effective == "recreate" {
			result, err = s.recreateSingleCompose(execution, record, plan, configuration, actorID, timeout)
		} else {
			result, err = s.docker.ControlContainer(execution, record.RuntimeID, containerID, action)
			if err == nil {
				result, err = s.docker.ComposeRuntimeState(execution, record.RuntimeID, record.TargetID, record.ComposeService)
			}
		}
	} else if plan.Kind == "docker" {
		if effective == "recreate" {
			result, err = s.recreateNativeContainer(execution, record, plan, configuration, actorID, effective, timeout)
		} else {
			result, err = s.docker.ControlContainer(execution, record.RuntimeID, containerID, action)
		}
	} else {
		endpoint, scope, scopeErr := s.composeRuntimeScope(execution, record)
		if scopeErr != nil {
			return nil, s.containerControlError(record, containerID, action, scopeErr)
		}
		if effective == "recreate" {
			result, err = s.recreateComposeService(execution, record, endpoint, scope, plan, actorID, timeout, configuration)
		} else {
			digest := plan.Digest
			if plan.BaseDigest != "" {
				digest = plan.BaseDigest
			}
			result, err = s.docker.ControlComposeContainer(execution, endpoint, scope, containerID, action, digest, authorize)
		}
	}
	if err != nil {
		return &ContainerControlResult{Plan: plan}, s.containerControlError(record, containerID, action, err)
	}
	state := dockerSnapshotState(record, result)
	s.saveControlSnapshot(ctx, record, snapshotKey, state)
	s.logger.Info("容器运行操作完成", "operation", "container_control", "deployment_id", deploymentID, "container_id", containerID, "service", plan.Service, "action", action, "effective_action", effective, "actor_id", actorID, "affected_count", len(plan.Containers))
	return &ContainerControlResult{Runtime: state, Plan: plan}, nil
}

func (s *Service) containerControlError(record *model.DeploymentRecord, containerID, action string, cause error) error {
	s.logger.Error("容器运行操作失败", "operation", "container_control", "deployment_id", record.ID, "target_id", record.TargetID, "container_id", containerID, "action", action, "err", cause)
	if errors.Is(cause, dockerengine.ErrContainerControlChanged) {
		return dockerengine.ErrContainerControlChanged
	}
	if errors.Is(cause, ErrExecutionAuthorization) {
		return ErrExecutionAuthorization
	}
	if errors.Is(cause, ErrContainerRecreateBaseline) {
		return ErrContainerRecreateBaseline
	}
	if errors.Is(cause, ErrContainerControlBusy) {
		return ErrContainerControlBusy
	}
	if errors.Is(cause, ErrComposeLockUnavailable) {
		return ErrComposeLockUnavailable
	}
	if errors.Is(cause, ErrRuntimeControlUnsupported) {
		return ErrRuntimeControlUnsupported
	}
	return ErrRuntimeControlFailed
}

// frozenComposeContent 仅解码 EDO 自身生成的定界格式，并同时核验整个命令快照及正文摘要。
// 不执行历史脚本，不解析或接收用户提供的 Shell，也不从当前可编辑方案恢复配置。
func frozenComposeContent(record *model.DeploymentRecord) (string, error) {
	if record.CommandDigest == "" || record.CommandDigest != model.DeploymentPlanExecutionDigest(model.DeploymentPlanComposeStack, record.CommandScript, record.CommandTimeout) {
		return "", ErrRuntimeControlUnsupported
	}
	prefix := "cat >\"$release/compose.yml\" <<'EDO_COMPOSE_"
	if strings.Count(record.CommandScript, prefix) != 1 {
		return "", ErrRuntimeControlUnsupported
	}
	_, tail, _ := strings.Cut(record.CommandScript, prefix)
	marker, body, ok := strings.Cut(tail, "'\n")
	digest := strings.TrimRight(marker, "_")
	if !ok || len(digest) != 64 {
		return "", ErrRuntimeControlUnsupported
	}
	content, _, ok := strings.Cut(body, "\nEDO_COMPOSE_"+marker+"\n")
	sum := sha256.Sum256([]byte(content))
	if !ok || len(content) > 128*1024 || hex.EncodeToString(sum[:]) != digest {
		return "", ErrRuntimeControlUnsupported
	}
	return content, nil
}

func (s *Service) recreateComposeService(ctx context.Context, record *model.DeploymentRecord, endpoint string, scope dockerengine.ComposeProjectScope, plan *dockerengine.ComposeContainerControlPlan, actorID string, timeout time.Duration, configuration *ConfigurationSet) (dockerengine.RuntimeState, error) {
	if s.ssh == nil {
		return dockerengine.RuntimeState{}, ErrRuntimeControlUnsupported
	}
	content, err := frozenComposeContent(record)
	if err != nil {
		return dockerengine.RuntimeState{}, err
	}
	environment := map[string]string{}
	if record.UsesDeliveryVariables {
		environment, err = s.resolveRecordVariablesAsActor(ctx, record, actorID)
		if err != nil {
			return dockerengine.RuntimeState{}, err
		}
	}
	if environment == nil {
		environment = map[string]string{}
	}
	var run model.PipelineRun
	if err = s.db.WithContext(ctx).First(&run, "uuid = ?", record.PipelineRunID).Error; err != nil {
		return dockerengine.RuntimeState{}, err
	}
	pipelineValues, independent, err := s.recordPipelineEnvironment(ctx, record, run)
	if err != nil {
		return dockerengine.RuntimeState{}, err
	}
	delete(environment, "EDO_IMAGE_TAG")
	delete(environment, "IMAGE_TAG")
	for name, value := range pipelineValues {
		environment[name] = value
	}
	var application model.Application
	if err = s.db.WithContext(ctx).Select("name").First(&application, "uuid = ?", record.ApplicationID).Error; err != nil {
		return dockerengine.RuntimeState{}, err
	}
	environment["EDO_APPLICATION_NAME"] = application.Name
	if !independent && record.ArtifactID != "" {
		var artifact model.Artifact
		if err = s.db.WithContext(ctx).Where("uuid = ? AND project_id = ? AND application_id = ?", record.ArtifactID, record.ProjectID, record.ApplicationID).First(&artifact).Error; err != nil {
			return dockerengine.RuntimeState{}, err
		}
		name, parseErr := reference.ParseNormalizedNamed(artifact.Name)
		if parseErr != nil {
			return dockerengine.RuntimeState{}, parseErr
		}
		if tagged, ok := name.(reference.NamedTagged); ok {
			environment["EDO_IMAGE_TAG"], environment["IMAGE_TAG"] = tagged.Tag(), tagged.Tag()
			if scope.TagVariable != "" {
				environment[scope.TagVariable] = tagged.Tag()
			}
		}
	}
	if configuration != nil {
		for name, value := range configuration.Files {
			environment[configfile.TransportKey(name)] = value
		}
		environment["EDO_CONFIGURATION_REVISION"] = configfile.RevisionDigest(configuration.Bindings)
	}
	if configuration != nil {
		scope.ConfigurationDirectory = configuration.Directory
	}
	script, err := composeRecreateScript(record.ID, scope, plan, content)
	if err != nil {
		return dockerengine.RuntimeState{}, err
	}
	if err = s.requireContainerControl(ctx, record, actorID, plan.Action); err != nil {
		return dockerengine.RuntimeState{}, err
	}
	if err = s.authorizeConfigurationControl(ctx, record, actorID, "recreate", configuration); err != nil {
		return dockerengine.RuntimeState{}, err
	}
	if configuration != nil {
		writes, writeErr := configfile.WriteScript(configuration.Directory, configurationPaths(configuration))
		if writeErr != nil {
			return dockerengine.RuntimeState{}, writeErr
		}
		writes += "export EDO_CONFIGURATION_DIRECTORY=\"$edo_configuration_directory\"\n"
		script = strings.Replace(script, "# EDO_CONFIGURATION_WRITES", writes, 1)
	}
	result, err := s.ssh.RunHostDeploymentScript(ctx, sshdeploy.Input{
		HostID: record.HostID, EnvironmentID: record.EnvironmentID, WorkingDirectory: record.WorkingDirectory,
		ComposeDockerSudo: scope.UseSudo, Script: script, Timeout: timeout, Environment: environment,
		Stdout: io.Discard, Stderr: io.Discard,
	})
	if err != nil || result.ExitCode != 0 {
		if result.ExitCode == 23 {
			return dockerengine.RuntimeState{}, errors.Join(ErrContainerControlBusy, err)
		}
		if result.ExitCode == 74 {
			return dockerengine.RuntimeState{}, errors.Join(ErrComposeLockUnavailable, err)
		}
		if result.ExitCode == 24 {
			return dockerengine.RuntimeState{}, errors.Join(dockerengine.ErrContainerControlChanged, err)
		}
		if result.ExitCode >= 20 && result.ExitCode <= 27 {
			return dockerengine.RuntimeState{}, errors.Join(fmt.Errorf("%w: exit_code=%d", ErrContainerRecreateBaseline, result.ExitCode), err)
		}
		if err == nil {
			return dockerengine.RuntimeState{}, fmt.Errorf("Compose 重建失败 exit_code=%d", result.ExitCode)
		}
		return dockerengine.RuntimeState{}, fmt.Errorf("Compose 重建失败 exit_code=%d: %w", result.ExitCode, err)
	}
	return s.docker.VerifyComposeRecreated(ctx, endpoint, scope, plan)
}

func composeRecreateScript(deploymentID string, scope dockerengine.ComposeProjectScope, plan *dockerengine.ComposeContainerControlPlan, content string) (string, error) {
	if uuid.Validate(deploymentID) != nil {
		return "", ErrRuntimeControlInvalid
	}
	if len(plan.Containers) == 0 || len(plan.Containers) > 256 || (plan.Action != "recreate" && plan.EffectiveAction != "recreate") {
		return "", ErrRuntimeControlInvalid
	}
	quote := func(value string) string { return "'" + strings.ReplaceAll(value, "'", "'\"'\"'") + "'" }
	docker := "docker"
	if scope.UseSudo {
		docker = "sudo -n docker"
	}
	args := "--ansi never --project-name " + quote(scope.ProjectName) + " --project-directory " + quote(scope.WorkingDirectory)
	if scope.EnvFile != "" {
		args += " --env-file " + quote(scope.EnvFile)
	}
	extra, err := configfile.ParseEnvFileParameters(scope.ConfigurationParameters, scope.ConfigurationFiles)
	if err != nil {
		return "", err
	}
	usesConfigurationDirectory := len(scope.ConfigurationFiles) > 0
	for _, parameter := range extra {
		usesConfigurationDirectory = usesConfigurationDirectory || parameter.Configuration
		argument, err := parameter.Argument()
		if err != nil {
			return "", err
		}
		args += " --env-file " + argument
	}
	file := ".edo/compose/" + scope.ProjectName + "/" + deploymentID + "/compose.yml"
	args += " --file " + quote(file)
	sum := sha256.Sum256([]byte(content + "\n"))
	ids := []string{}
	imageID := plan.Containers[0].ImageID
	for _, container := range plan.Containers {
		if len(container.ID) != 64 || container.ImageID != imageID {
			return "", ErrRuntimeControlUnsupported
		}
		ids = append(ids, container.ID)
	}
	sort.Strings(ids)
	lockScript, lockErr := composeconfig.ProjectLockScript(0, 23)
	if lockErr != nil {
		return "", lockErr
	}
	var script strings.Builder
	fmt.Fprintf(&script, "set -eu\numask 077\nstate=%s\nfile_hash() { if command -v sha256sum >/dev/null 2>&1; then sha256sum \"$1\"; elif command -v shasum >/dev/null 2>&1; then shasum -a 256 \"$1\"; else return 1; fi | cut -d ' ' -f 1; }\nfor dir in .edo .edo/compose \"$state\" %s; do [ -d \"$dir\" ] && [ ! -L \"$dir\" ] || exit 20; done\n[ -f %s ] && [ ! -L %s ] || exit 21\n[ \"$(file_hash %s)\" = %s ] || exit 22\n%sdocker_command() { %s \"$@\"; }\ndc() { docker_command compose %s \"$@\"; }\nservice=%s\nlog=%s\n", quote(".edo/compose/"+scope.ProjectName), quote(".edo/compose/"+scope.ProjectName+"/"+deploymentID), quote(file), quote(file), quote(file), quote(hex.EncodeToString(sum[:])), lockScript, docker, args, quote(plan.Service), quote(".edo/compose/"+scope.ProjectName+"/"+deploymentID+"/container-recreate.log"))
	if usesConfigurationDirectory {
		// 目录来自冻结发布；HOME 在目标登录用户的 Shell 内展开。
		directory := scope.ConfigurationDirectory
		if directory == "" {
			return "", ErrRuntimeControlInvalid
		}
		if directory == "~" {
			script.WriteString("export EDO_CONFIGURATION_DIRECTORY=\"${HOME:?}\"\n")
		} else if strings.HasPrefix(directory, "~/") {
			fmt.Fprintf(&script, "export EDO_CONFIGURATION_DIRECTORY=\"${HOME:?}/\"%s\n", quote(strings.TrimPrefix(directory, "~/")))
		} else {
			fmt.Fprintf(&script, "export EDO_CONFIGURATION_DIRECTORY=%s\n", quote(directory))
		}
		script.WriteString("export EDO_CONFIGURATION_HOME=\"${HOME-}\"\n")
		script.WriteString("export EDO_APP_CONFIG_PATH=\"$EDO_CONFIGURATION_DIRECTORY\"\n")
	}
	script.WriteString("[ ! -L \"$log\" ] && [ ! -d \"$log\" ] || exit 21\n")
	script.WriteString(composeCaptureScript)
	fmt.Fprintf(&script, `capture_docker dc ps --all --quiet "$service" 2>>"$log" || exit 24
actual=$(printf '%%s\n' "$edo_output" | LC_ALL=C sort) || exit 24
[ "$actual" = %s ] || exit 24
`, quote(strings.Join(ids, "\n")))
	if len(scope.ConfigurationFiles) == 0 {
		script.WriteString("capture_docker dc config --hash \"$service\" 2>>\"$log\" || exit 25\nhash=${edo_output#* }\n")
	}
	for _, container := range plan.Containers {
		expectedHash := "\"$hash\""
		if len(scope.ConfigurationFiles) > 0 {
			if len(container.ConfigurationHash) != 64 {
				return "", ErrContainerRecreateBaseline
			}
			expectedHash = quote(container.ConfigurationHash)
		}
		fmt.Fprintf(&script, `capture_docker docker_command inspect --format '{{index .Config.Labels "com.docker.compose.config-hash"}}' %s && [ "$edo_output" = %s ] || exit 26
capture_docker docker_command inspect --format '{{.Config.Image}}' %s || exit 27
capture_docker docker_command image inspect --format '{{.Id}}' "$edo_output" && [ "$edo_output" = %s ] || exit 27
`, quote(container.ID), expectedHash, quote(container.ID), quote(container.ImageID))
	}
	if len(scope.ConfigurationFiles) > 0 {
		script.WriteString("# EDO_CONFIGURATION_WRITES\n")
	}
	fmt.Fprintf(&script, "dc up -d --no-deps --no-build --pull never --force-recreate --scale %s \"$service\" >>\"$log\" 2>&1\n", quote(fmt.Sprintf("%s=%d", plan.Service, len(plan.Containers))))
	return script.String(), nil
}
