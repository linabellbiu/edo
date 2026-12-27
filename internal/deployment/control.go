package deployment

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"edo/internal/access"
	"edo/internal/database"
	"edo/internal/dockerengine"
	"edo/internal/infrastructure"
	"edo/internal/kube"
	"edo/internal/model"
	"edo/internal/sshdeploy"
)

var (
	ErrRuntimeControlInvalid     = errors.New("运行控制参数无效")
	ErrRuntimeControlUnsupported = errors.New("当前部署方式不支持此操作")
	ErrDeploymentNotCurrent      = errors.New("只能操作应用当前最新的部署实例")
	ErrRuntimeInstanceRemoved    = errors.New("容器实例已删除，请等待下一次部署成功")
	ErrLifecycleScriptRequired   = errors.New("请先在该 Shell 部署实例中保存对应的停止或重启命令")
	ErrRuntimeControlFailed      = errors.New("运行资源操作失败，请检查当前状态后重试")
	ErrRuntimeRemovalFailed      = errors.New("删除容器实例失败，请检查当前状态后重试")
	ErrRuntimeStateUnavailable   = errors.New("无法读取当前运行资源状态")
)

type RuntimeControlInput struct {
	Action   string
	Replicas *int32
}

type RuntimeState struct {
	dockerengine.ContainerPlatform
	TerminalUnavailableReason string `json:"terminal_unavailable_reason,omitempty"`

	RuntimeID           string                             `json:"runtime_id,omitempty"`
	DeploymentID        string                             `json:"deployment_id"`
	Kind                string                             `json:"kind"`
	ResourceID          string                             `json:"resource_id,omitempty"`
	Name                string                             `json:"name"`
	Namespace           string                             `json:"namespace,omitempty"`
	State               string                             `json:"state"`
	Running             bool                               `json:"running"`
	Count               int                                `json:"count,omitempty"`
	Replicas            *int32                             `json:"replicas,omitempty"`
	ReadyReplicas       *int32                             `json:"ready_replicas,omitempty"`
	AvailableReplicas   *int32                             `json:"available_replicas,omitempty"`
	UnavailableReplicas *int32                             `json:"unavailable_replicas,omitempty"`
	RestartConfigured   bool                               `json:"restart_configured,omitempty"`
	StopConfigured      bool                               `json:"stop_configured,omitempty"`
	Output              string                             `json:"output,omitempty"`
	Services            []dockerengine.ComposeServiceState `json:"services,omitempty"`
	Usage               *RuntimeUsage                      `json:"usage,omitempty"`
	usageContainers     []string
	usageGeneration     string
	usageEpoch          int64
}

type InstanceControlConfigurationInput struct {
	RestartScript  string
	StopScript     string
	TimeoutSeconds int
}

type InstanceControlConfiguration struct {
	DeploymentID   string `json:"deployment_id"`
	RestartScript  string `json:"restart_script"`
	StopScript     string `json:"stop_script"`
	TimeoutSeconds int    `json:"timeout_seconds"`
}

func (s *Service) RuntimeConfiguration(ctx context.Context, deploymentID string) (*InstanceControlConfiguration, error) {
	record, err := s.currentDeployment(ctx, deploymentID)
	if err != nil {
		return nil, err
	}
	if !isShellRuntime(record) {
		return nil, ErrRuntimeControlUnsupported
	}
	configuration, err := s.findInstanceControl(ctx, record)
	if err != nil {
		s.logger.Error("读取 Shell 部署实例运行命令失败", "operation", "deployment_runtime_configuration_read",
			"deployment_id", record.ID, "application_id", record.ApplicationID, "deployment_plan_id", record.DeploymentPlanID,
			"target_id", record.TargetID, "err", err)
		return nil, ErrRuntimeControlFailed
	}
	return instanceControlResponse(record.ID, configuration), nil
}

func (s *Service) SaveRuntimeConfiguration(
	ctx context.Context,
	deploymentID, actorID string,
	input InstanceControlConfigurationInput,
) (*InstanceControlConfiguration, error) {
	input.RestartScript = strings.TrimSpace(input.RestartScript)
	input.StopScript = strings.TrimSpace(input.StopScript)
	if strings.TrimSpace(actorID) == "" || len(input.RestartScript) > 256*1024 || len(input.StopScript) > 256*1024 ||
		input.TimeoutSeconds < 30 || input.TimeoutSeconds > 3600 {
		return nil, ErrRuntimeControlInvalid
	}
	record, err := s.currentDeployment(ctx, deploymentID)
	if err != nil {
		return nil, err
	}
	if !isShellRuntime(record) {
		return nil, ErrRuntimeControlUnsupported
	}
	scope, _ := database.DepartmentScopeFromContext(ctx)
	if err := infrastructure.RequireTarget(s.db, ctx, model.DeploymentTarget{ProjectID: record.ProjectID, Platform: record.Platform, HostID: record.HostID, RuntimeID: record.RuntimeID, Namespace: record.Namespace}, scope.UserID); err != nil {
		return nil, s.executionAuthorizationDenied(ctx, record, "deployment_runtime_configuration_infrastructure", actorID, access.PermissionDeploymentExecute, err)
	}
	now := time.Now().UTC()
	configuration, err := s.findInstanceControl(ctx, record)
	if err != nil {
		s.logger.Error("读取待更新的 Shell 部署实例运行命令失败", "operation", "deployment_runtime_configuration_load",
			"deployment_id", record.ID, "application_id", record.ApplicationID, "deployment_plan_id", record.DeploymentPlanID,
			"target_id", record.TargetID, "err", err)
		return nil, ErrRuntimeControlFailed
	}
	configuration.RestartScript = input.RestartScript
	configuration.StopScript = input.StopScript
	configuration.TimeoutSeconds = input.TimeoutSeconds
	configuration.UpdatedBy = actorID
	configuration.UpdatedAt = now
	if configuration.ID == "" {
		configuration.ID = uuid.NewString()
		configuration.ApplicationID = record.ApplicationID
		configuration.DeploymentPlanID = record.DeploymentPlanID
		configuration.TargetID = record.TargetID
		configuration.CreatedAt = now
		if err := s.db.WithContext(ctx).Create(&configuration).Error; err != nil {
			s.logger.Error("创建 Shell 部署实例运行命令失败", "operation", "deployment_runtime_configuration_create",
				"deployment_id", record.ID, "application_id", record.ApplicationID, "deployment_plan_id", record.DeploymentPlanID,
				"target_id", record.TargetID, "err", err)
			return nil, ErrRuntimeControlFailed
		}
	} else if err := s.db.WithContext(ctx).Model(&model.DeploymentInstanceControl{}).
		Where("uuid = ?", configuration.ID).
		Updates(map[string]any{
			"restart_script": input.RestartScript, "stop_script": input.StopScript,
			"timeout_seconds": input.TimeoutSeconds, "updated_by": actorID, "updated_at": now,
		}).Error; err != nil {
		s.logger.Error("更新 Shell 部署实例运行命令失败", "operation", "deployment_runtime_configuration_update",
			"deployment_id", record.ID, "control_id", configuration.ID, "err", err)
		return nil, ErrRuntimeControlFailed
	}
	s.logger.Info("Shell 部署实例运行命令已更新", "operation", "deployment_runtime_configuration_update",
		"deployment_id", record.ID, "application_id", record.ApplicationID, "deployment_plan_id", record.DeploymentPlanID,
		"target_id", record.TargetID, "actor_id", actorID)
	return instanceControlResponse(record.ID, configuration), nil
}

func (s *Service) RuntimeState(ctx context.Context, deploymentID string) (*RuntimeState, error) {
	record, err := s.currentDeployment(ctx, deploymentID)
	if err != nil {
		return nil, err
	}
	state, err := s.readRuntimeState(ctx, record)
	if err != nil {
		s.logger.Error("读取应用部署实例运行状态失败", "operation", "deployment_runtime_state",
			"deployment_id", record.ID, "application_id", record.ApplicationID, "target_id", record.TargetID,
			"platform", record.Platform, "err", err)
		return nil, ErrRuntimeStateUnavailable
	}
	return state, nil
}

func (s *Service) ControlRuntime(
	ctx context.Context,
	deploymentID, actorID string,
	input RuntimeControlInput,
) (*RuntimeState, error) {
	input.Action = strings.TrimSpace(input.Action)
	if strings.TrimSpace(actorID) == "" || (input.Action != "restart" && input.Action != "stop" && input.Action != "scale") {
		return nil, ErrRuntimeControlInvalid
	}
	if input.Action == "scale" && (input.Replicas == nil || *input.Replicas < 0 || *input.Replicas > 1000) {
		return nil, ErrRuntimeControlInvalid
	}
	record, err := s.currentDeployment(ctx, deploymentID)
	if err != nil {
		return nil, err
	}
	if err := s.requireRuntimeControlPermission(ctx, record, actorID); err != nil {
		return nil, err
	}
	if err := s.requireComposeRuntimeActionPermission(ctx, record, actorID, input.Action); err != nil {
		return nil, err
	}
	if input.Action == "scale" && record.Platform != model.DeploymentKubernetes {
		return nil, ErrRuntimeControlUnsupported
	}
	lockRecord := *record
	if isShellRuntime(record) {
		configuration, loadErr := s.findInstanceControl(ctx, record)
		if loadErr != nil {
			s.logger.Error("读取 Shell 运行控制锁超时配置失败", "operation", "deployment_runtime_control_lock_config",
				"deployment_id", record.ID, "application_id", record.ApplicationID, "action", input.Action, "err", loadErr)
			return nil, ErrRuntimeControlFailed
		}
		lockSeconds := configuration.TimeoutSeconds
		if lockSeconds < 30 || lockSeconds > 3600 {
			lockSeconds = 300
		}
		lockRecord.CommandTimeout, lockRecord.RolloutTimeout = lockSeconds, lockSeconds
	}
	lock, err := s.acquireTargetLock(ctx, &lockRecord)
	if err != nil {
		s.logger.Error("等待部署实例运行控制锁失败", "operation", "deployment_runtime_control_lock",
			"deployment_id", record.ID, "target_id", record.TargetID, "action", input.Action, "err", err)
		return nil, ErrRuntimeControlFailed
	}
	if lock != nil {
		defer func() {
			releaseContext, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
			defer cancel()
			if releaseErr := lock.Release(releaseContext); releaseErr != nil {
				s.logger.Error("释放部署实例运行控制锁失败", "operation", "deployment_runtime_control_unlock",
					"deployment_id", record.ID, "target_id", record.TargetID, "action", input.Action, "err", releaseErr)
			}
		}()
	}

	// 等锁期间可能有新部署上线，取得锁后必须重新确认操作对象。
	record, err = s.currentDeployment(ctx, deploymentID)
	if err != nil {
		return nil, err
	}
	if err := s.requireRuntimeControlPermission(ctx, record, actorID); err != nil {
		return nil, err
	}
	if err := s.requireComposeRuntimeActionPermission(ctx, record, actorID, input.Action); err != nil {
		return nil, err
	}
	snapshotKey := s.controlSnapshotKey(ctx, record)
	state, err := s.executeRuntimeControl(ctx, record, actorID, input)
	if err != nil {
		if errors.Is(err, ErrLifecycleScriptRequired) || errors.Is(err, ErrRuntimeControlUnsupported) || errors.Is(err, ErrRuntimeControlInvalid) {
			return nil, err
		}
		s.logger.Error("执行应用部署实例运行控制失败", "operation", "deployment_runtime_control",
			"deployment_id", record.ID, "application_id", record.ApplicationID, "target_id", record.TargetID,
			"platform", record.Platform, "plan_kind", record.DeploymentPlanKind, "action", input.Action, "err", err)
		return nil, ErrRuntimeControlFailed
	}
	s.saveControlSnapshot(ctx, record, snapshotKey, state)
	s.logger.Info("应用部署实例运行控制完成", "operation", "deployment_runtime_control",
		"deployment_id", record.ID, "application_id", record.ApplicationID, "target_id", record.TargetID,
		"platform", record.Platform, "plan_kind", record.DeploymentPlanKind, "action", input.Action, "actor_id", actorID)
	return state, nil
}

// RemoveRuntime 删除当前最新成功部署对应的 Docker 单容器，并将这条历史记录退出运行监控。
// 历史发布记录继续保留；后续成功部署会生成新的记录并自动恢复监控。
func (s *Service) RemoveRuntime(ctx context.Context, deploymentID, actorID string) error {
	if strings.TrimSpace(actorID) == "" {
		return ErrRuntimeControlInvalid
	}
	record, err := s.currentDeployment(ctx, deploymentID)
	if err != nil {
		return err
	}
	if err := s.requireRuntimeControlPermission(ctx, record, actorID); err != nil {
		return err
	}
	if isShellRuntime(record) || record.Platform != model.DeploymentDocker || record.DeploymentPlanKind != model.DeploymentPlanDocker || s.docker == nil {
		return ErrRuntimeControlUnsupported
	}
	lock, err := s.acquireTargetLock(ctx, record)
	if err != nil {
		s.logger.Error("等待删除容器实例锁失败", "operation", "deployment_runtime_remove_lock",
			"deployment_id", record.ID, "target_id", record.TargetID, "err", err)
		return ErrRuntimeRemovalFailed
	}
	if lock != nil {
		defer func() {
			releaseContext, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
			defer cancel()
			if releaseErr := lock.Release(releaseContext); releaseErr != nil {
				s.logger.Error("释放删除容器实例锁失败", "operation", "deployment_runtime_remove_unlock",
					"deployment_id", record.ID, "target_id", record.TargetID, "err", releaseErr)
			}
		}()
	}
	// 等锁期间可能已有新部署完成，删除前再次确认，避免移除刚上线的新容器。
	record, err = s.currentDeployment(ctx, deploymentID)
	if err != nil {
		return err
	}
	if err := s.requireRuntimeControlPermission(ctx, record, actorID); err != nil {
		return err
	}
	timeout := time.Duration(record.RolloutTimeout) * time.Second
	if timeout < 30*time.Second || timeout > time.Hour {
		timeout = 5 * time.Minute
	}
	removeContext, cancel := context.WithTimeout(database.WithDeploymentInfrastructure(ctx), timeout)
	defer cancel()
	if err := s.docker.RemoveContainer(removeContext, record.RuntimeID, record.WorkloadName); err != nil {
		s.logger.Error("删除应用 Docker 容器实例失败", "operation", "deployment_runtime_remove",
			"deployment_id", record.ID, "application_id", record.ApplicationID, "target_id", record.TargetID,
			"runtime_id", record.RuntimeID, "container_name", record.WorkloadName, "err", err)
		return ErrRuntimeRemovalFailed
	}
	deletedAt := time.Now().UTC()
	result := s.db.WithContext(ctx).Model(&model.DeploymentRecord{}).
		Where("uuid = ? AND runtime_deleted_at IS NULL", record.ID).
		Update("runtime_deleted_at", deletedAt)
	if result.Error != nil || result.RowsAffected != 1 {
		s.logger.Error("保存容器实例退出监控状态失败", "operation", "deployment_runtime_remove_persist",
			"deployment_id", record.ID, "rows_affected", result.RowsAffected, "err", result.Error)
		return ErrRuntimeRemovalFailed
	}
	s.logger.Info("应用 Docker 容器实例已删除并退出监控", "operation", "deployment_runtime_remove",
		"deployment_id", record.ID, "application_id", record.ApplicationID, "target_id", record.TargetID,
		"runtime_id", record.RuntimeID, "container_name", record.WorkloadName, "actor_id", actorID)
	return nil
}

func (s *Service) requireRuntimeControlPermission(ctx context.Context, record *model.DeploymentRecord, actorID string) error {
	scope, ok := database.DepartmentScopeFromContext(ctx)
	if !ok || scope.UserID != actorID {
		return s.executionAuthorizationDenied(ctx, record, "deployment_runtime_actor", actorID, access.PermissionDeploymentExecute, ErrExecutionAuthorization)
	}
	return s.requireCurrentActorPermission(ctx, record, actorID, access.PermissionDeploymentExecute)
}

func (s *Service) executeRuntimeControl(
	ctx context.Context,
	record *model.DeploymentRecord,
	actorID string,
	input RuntimeControlInput,
) (*RuntimeState, error) {
	if record.Platform != model.DeploymentKubernetes {
		ctx = database.WithDeploymentInfrastructure(ctx)
	}
	hasConfiguration := false
	if input.Action == "restart" && record.UsesDeliveryVariables && !isShellRuntime(record) {
		var err error
		hasConfiguration, err = s.recordUsesConfiguration(ctx, record)
		if err != nil {
			return nil, err
		}
	}
	if hasConfiguration {
		if err := s.requireCurrentActorPermission(ctx, record, actorID, "delivery_variable.execute"); err != nil {
			return nil, err
		}
		configuration, err := s.ResolveDeploymentConfiguration(ctx, record, true)
		if err != nil {
			return nil, err
		}
		if configuration != nil {
			s.logger.Warn("有配置文件的实例须逐容器确认最新配置", "operation", "runtime_configuration_confirmation", "deployment_id", record.ID)
			return nil, errors.New("请使用容器的重启入口，确认最新配置和受影响副本")
		}
	}
	if isShellRuntime(record) {
		return s.executeLifecycleScript(ctx, record, actorID, input.Action)
	}
	timeout := time.Duration(record.RolloutTimeout) * time.Second
	if timeout < 30*time.Second || timeout > time.Hour {
		timeout = 5 * time.Minute
	}
	controlContext, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	switch {
	case record.Platform == model.DeploymentSSH && record.DeploymentPlanKind == model.DeploymentPlanComposeStack:
		endpoint, scope, err := s.composeRuntimeScope(controlContext, record)
		if err != nil {
			return nil, err
		}
		result, err := s.docker.ControlComposeProject(controlContext, endpoint, scope, input.Action)
		return dockerSnapshotState(record, result), err
	case record.Platform == model.DeploymentDocker && record.DeploymentPlanKind == model.DeploymentPlanCompose:
		if s.docker == nil {
			return nil, ErrRuntimeControlUnsupported
		}
		result, err := s.docker.ControlCompose(controlContext, record.RuntimeID, record.TargetID, record.ComposeService, input.Action)
		return dockerSnapshotState(record, result), err
	case record.Platform == model.DeploymentDocker:
		if s.docker == nil {
			return nil, ErrRuntimeControlUnsupported
		}
		result, err := s.docker.ControlContainer(controlContext, record.RuntimeID, record.WorkloadName, input.Action)
		return dockerSnapshotState(record, result), err
	case record.Platform == model.DeploymentKubernetes:
		if s.kube == nil {
			return nil, ErrRuntimeControlUnsupported
		}
		replicas := int32(0)
		if input.Replicas != nil {
			replicas = *input.Replicas
		}
		result, err := s.kube.ControlDeployment(
			controlContext, record.RuntimeID, record.Namespace, record.WorkloadName, input.Action, replicas, timeout,
		)
		return kubernetesRuntimeState(record.ID, result), err
	default:
		return nil, ErrRuntimeControlUnsupported
	}
}

func (s *Service) readRuntimeState(ctx context.Context, record *model.DeploymentRecord) (*RuntimeState, error) {
	switch {
	case isShellRuntime(record):
		if custom, err := s.customRuntimeState(ctx, record); err != nil || custom != nil {
			return custom, err
		}
		configuration, err := s.findInstanceControl(ctx, record)
		if err != nil {
			return nil, err
		}
		return &RuntimeState{
			DeploymentID: record.ID, Kind: "script", Name: record.TargetName, State: "unverified",
			RestartConfigured: strings.TrimSpace(configuration.RestartScript) != "",
			StopConfigured:    strings.TrimSpace(configuration.StopScript) != "",
		}, nil
	case record.Platform == model.DeploymentSSH && record.DeploymentPlanKind == model.DeploymentPlanComposeStack:
		readContext, cancel := context.WithTimeout(ctx, 20*time.Second)
		defer cancel()
		endpoint, scope, err := s.composeRuntimeScope(readContext, record)
		if err != nil {
			return nil, err
		}
		result, err := s.docker.ComposeProjectRuntimeState(readContext, endpoint, scope)
		return dockerSnapshotState(record, result), err
	case record.Platform == model.DeploymentDocker && record.DeploymentPlanKind == model.DeploymentPlanCompose:
		if s.docker == nil {
			return nil, ErrRuntimeControlUnsupported
		}
		result, err := s.docker.ComposeRuntimeState(ctx, record.RuntimeID, record.TargetID, record.ComposeService)
		return dockerSnapshotState(record, result), err
	case record.Platform == model.DeploymentDocker:
		if s.docker == nil {
			return nil, ErrRuntimeControlUnsupported
		}
		result, err := s.docker.ContainerRuntimeState(ctx, record.RuntimeID, record.WorkloadName)
		return dockerSnapshotState(record, result), err
	case record.Platform == model.DeploymentKubernetes:
		if s.kube == nil {
			return nil, ErrRuntimeControlUnsupported
		}
		result, err := s.kube.DeploymentRuntimeState(ctx, record.RuntimeID, record.Namespace, record.WorkloadName)
		return kubernetesRuntimeState(record.ID, result), err
	default:
		return nil, ErrRuntimeControlUnsupported
	}
}

func (s *Service) executeLifecycleScript(
	ctx context.Context,
	record *model.DeploymentRecord,
	actorID, action string,
) (*RuntimeState, error) {
	if s.ssh == nil || record.ApplicationID == "" || (action != "restart" && action != "stop") {
		return nil, ErrRuntimeControlUnsupported
	}
	configuration, err := s.findInstanceControl(ctx, record)
	if err != nil {
		return nil, fmt.Errorf("读取部署实例生命周期命令失败: %w", err)
	}
	script := configuration.RestartScript
	if action == "stop" {
		script = configuration.StopScript
	}
	if strings.TrimSpace(script) == "" {
		return nil, ErrLifecycleScriptRequired
	}
	timeout := time.Duration(configuration.TimeoutSeconds) * time.Second
	if timeout < 30*time.Second || timeout > time.Hour {
		timeout = 5 * time.Minute
	}
	output := &limitedControlOutput{maximum: 64 * 1024}
	commandContext, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	applicationName := ""
	var application model.Application
	if err := s.db.WithContext(ctx).Select("name").First(&application, "uuid = ?", record.ApplicationID).Error; err == nil {
		applicationName = application.Name
	}
	environment := map[string]string{
		"EDO_APPLICATION_ID": record.ApplicationID, "EDO_APPLICATION_NAME": applicationName,
		"EDO_DEPLOYMENT_ID": record.ID, "EDO_LIFECYCLE_ACTION": action, "EDO_ACTOR_ID": actorID,
	}
	var commandOutput io.Writer = output
	if isCustomScriptRuntime(record) {
		prepared, transports, prepareErr := s.prepareCustomLifecycle(commandContext, record, actorID, action, script)
		if prepareErr != nil {
			return nil, prepareErr
		}
		script = prepared
		for key, value := range transports {
			environment[key] = value
		}
		// 生命周期输出不具备流水线的流式脱敏器，不回显可能读取到的配置正文。
		commandOutput = io.Discard
	}
	result, err := s.ssh.RunHostDeploymentScript(commandContext, sshdeploy.Input{
		HostID: record.HostID, EnvironmentID: record.EnvironmentID, WorkingDirectory: record.WorkingDirectory,
		Script: script, Timeout: timeout,
		Environment: environment,
		Stdout:      commandOutput, Stderr: commandOutput,
	})
	if err != nil {
		return nil, fmt.Errorf("生命周期命令执行失败 exit_code=%d: %w", result.ExitCode, err)
	}
	return &RuntimeState{
		DeploymentID: record.ID, Kind: "script", Name: record.TargetName,
		State: action + "_command_completed", Output: output.String(),
	}, nil
}

func (s *Service) findInstanceControl(ctx context.Context, record *model.DeploymentRecord) (model.DeploymentInstanceControl, error) {
	configuration := model.DeploymentInstanceControl{TimeoutSeconds: 300}
	err := s.db.WithContext(ctx).Where(
		"application_id = ? AND deployment_plan_id = ? AND target_id = ?",
		record.ApplicationID, record.DeploymentPlanID, record.TargetID,
	).First(&configuration).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return configuration, nil
	}
	return configuration, err
}

func instanceControlResponse(deploymentID string, configuration model.DeploymentInstanceControl) *InstanceControlConfiguration {
	timeout := configuration.TimeoutSeconds
	if timeout < 30 || timeout > 3600 {
		timeout = 300
	}
	return &InstanceControlConfiguration{
		DeploymentID: deploymentID, RestartScript: configuration.RestartScript,
		StopScript: configuration.StopScript, TimeoutSeconds: timeout,
	}
}

func isShellRuntime(record *model.DeploymentRecord) bool {
	return isCustomScriptRuntime(record) || record.Platform == model.DeploymentSSH && record.DeploymentPlanKind == model.DeploymentPlanScript
}

func (s *Service) currentDeployment(ctx context.Context, deploymentID string) (*model.DeploymentRecord, error) {
	return s.loadCurrentDeployment(ctx, deploymentID, false)
}

func (s *Service) loadCurrentDeployment(ctx context.Context, deploymentID string, lock bool) (*model.DeploymentRecord, error) {
	deploymentID = strings.TrimSpace(deploymentID)
	if deploymentID == "" || len(deploymentID) > 36 {
		return nil, ErrDeploymentNotFound
	}
	var record model.DeploymentRecord
	db := s.db.WithContext(ctx)
	if lock {
		db = db.Clauses(clause.Locking{Strength: "UPDATE"})
	}
	if err := db.First(&record, "uuid = ?", deploymentID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrDeploymentNotFound
		}
		return nil, fmt.Errorf("读取部署实例失败: %w", err)
	}
	if record.RuntimeDeletedAt != nil {
		return nil, ErrRuntimeInstanceRemoved
	}
	if record.Status != model.DeploymentSucceeded || record.PipelineRunID == "" || record.DeploymentPlanID == "" {
		return nil, ErrDeploymentNotCurrent
	}
	if record.ApplicationID == "" {
		var run model.PipelineRun
		if err := s.db.WithContext(ctx).Select("application_id").First(&run, "uuid = ?", record.PipelineRunID).Error; err != nil || run.ApplicationID == "" {
			return nil, ErrDeploymentNotCurrent
		}
		record.ApplicationID = run.ApplicationID
	}
	// 新旧数据共同参与排序，不能在存在带 application_id 的记录时漏掉更晚的旧格式记录。
	legacyRuns := s.db.WithContext(ctx).Model(&model.PipelineRun{}).Select("uuid").
		Where("department_id = ? AND application_id = ?", record.DepartmentID, record.ApplicationID)
	var latest model.DeploymentRecord
	query := s.db.WithContext(ctx).Model(&model.DeploymentRecord{}).
		Where("department_id = ? AND deployment_plan_id = ? AND target_id = ? AND status = ?",
			record.DepartmentID, record.DeploymentPlanID, record.TargetID, model.DeploymentSucceeded).
		Where("application_id = ? OR (application_id = ? AND pipeline_run_id IN (?))", record.ApplicationID, "", legacyRuns).
		Order("id DESC").Limit(1).Find(&latest)
	if query.Error != nil {
		return nil, fmt.Errorf("确认当前部署实例失败: %w", query.Error)
	}
	if latest.ID != record.ID {
		return nil, ErrDeploymentNotCurrent
	}
	if err := s.checkConfiguredLocation(ctx, &record); err != nil {
		return nil, err
	}
	return &record, nil
}

func dockerRuntimeState(deploymentID string, input dockerengine.RuntimeState) *RuntimeState {
	return &RuntimeState{
		ContainerPlatform: input.ContainerPlatform, TerminalUnavailableReason: input.TerminalUnavailableReason,
		DeploymentID: deploymentID, Kind: input.Kind, ResourceID: input.ResourceID, RuntimeID: input.RuntimeID,
		Name: input.Name, State: input.State, Running: input.Running, Count: input.Count, Services: input.Services,
	}
}

func kubernetesRuntimeState(deploymentID string, input kube.RuntimeState) *RuntimeState {
	return &RuntimeState{
		DeploymentID: deploymentID, Kind: input.Kind, Name: input.Name, Namespace: input.Namespace,
		State: input.State, Running: input.Running, Replicas: &input.Replicas,
		ReadyReplicas: &input.ReadyReplicas, AvailableReplicas: &input.AvailableReplicas, UnavailableReplicas: &input.UnavailableReplicas,
	}
}

type limitedControlOutput struct {
	mu      sync.Mutex
	value   strings.Builder
	maximum int
}

func (w *limitedControlOutput) Write(payload []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	remaining := w.maximum - w.value.Len()
	if remaining > 0 {
		_, _ = w.value.Write(payload[:min(len(payload), remaining)])
	}
	return len(payload), nil
}

func (w *limitedControlOutput) String() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return strings.TrimSpace(w.value.String())
}

func isCustomScriptRuntime(record *model.DeploymentRecord) bool {
	return record != nil && strings.HasPrefix(record.CommandScript, "# EDO 用户部署脚本 v1\n")
}
