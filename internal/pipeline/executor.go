package pipeline

import (
	"context"
	"errors"
	"net/url"
	"path"
	"regexp"
	"strings"
	"time"

	distributionreference "github.com/distribution/reference"
	"github.com/regclient/regclient"
	"gorm.io/gorm"

	"edo/internal/artifact"
	"edo/internal/cicd"
	"edo/internal/composeconfig"
	"edo/internal/database"
	"edo/internal/deployment"
	"edo/internal/dockerengine"
	"edo/internal/model"
	"edo/internal/sshdeploy"
)

var (
	ErrPipelineExecutionUnavailable = errors.New("流水线执行服务尚未就绪")
	ErrPipelineExecutionRunning     = errors.New("流水线正在执行，请稍后刷新")
	ErrPipelineExecutionConfig      = errors.New("流水线执行配置不完整，请检查任务、构建方案和部署方案")
	ErrPipelineExecutionState       = errors.New("流水线执行状态更新失败，请稍后重试")
	errPipelineExecutionComplete    = errors.New("流水线执行已经完成")
)

type DeployTaskPayload struct {
	PipelineRunID  string `json:"pipeline_run_id"`
	WorkflowNodeID string `json:"workflow_node_id"`
}

type BuildTaskPayload struct {
	PipelineRunID  string `json:"pipeline_run_id"`
	WorkflowNodeID string `json:"workflow_node_id"`
}

type executionContext struct {
	inputFiles          []sshdeploy.FileInput
	run                 model.PipelineRun
	node                model.WorkflowNode
	snapshot            workflowSnapshot
	application         model.Application
	component           model.PipelineRunRepository
	deploymentPlan      model.DeploymentPlan
	registry            model.ImageRegistry
	target              model.DeploymentTarget
	artifact            model.Artifact
	composeCandidates   map[string]model.Artifact
	composeArtifacts    map[string]model.Artifact
	selectedBuildImages map[string]model.Artifact
	variables           map[string]string
	composeEnvValues    map[string]string
	configuration       *deployment.ConfigurationSet
	variableFiles       map[string]string
	variableRedactions  []string
}

// executionFailureState 固定产生错误的任务身份。失败落库必须同时匹配任务、节点和状态，
// 避免旧消息重投时覆盖已经推进到后续任务的流水线状态。
type executionFailureState struct {
	runID  string
	jobID  string
	nodeID string
	status model.PipelineRunStatus
}

func taskFailureState(runID, jobID, nodeID string, status model.PipelineRunStatus) executionFailureState {
	return executionFailureState{runID: runID, jobID: jobID, nodeID: nodeID, status: status}
}

func failureStateForRun(run model.PipelineRun) executionFailureState {
	return taskFailureState(run.ID, run.ExecutionJobID, run.CurrentNodeID, run.Status)
}

func (s *Service) executeDeployTask(ctx context.Context, payload DeployTaskPayload, jobID string) error {
	defer s.realtime.Changed(ctx, "pipeline_runs", payload.PipelineRunID)
	if s.deployments == nil || s.repositories == nil || s.secrets == nil {
		return ErrPipelineExecutionUnavailable
	}
	prepared, err := s.loadExecution(ctx, payload, jobID)
	if err != nil {
		if errors.Is(err, errPipelineExecutionComplete) {
			return nil
		}
		if obsolete, obsoleteErr := s.executionTaskObsolete(ctx, payload.PipelineRunID, jobID, payload.WorkflowNodeID); obsoleteErr == nil && obsolete {
			return nil
		}
		return s.failDeploymentExecution(ctx, taskFailureState(payload.PipelineRunID, jobID, payload.WorkflowNodeID, model.PipelineRunRunning),
			deploymentLoadFailureMessage(err), err)
	}
	ctx = withRunApplicationExecutionAccess(ctx, prepared.run)
	ctx = withPipelineNodeLog(ctx, prepared.node.ID, prepared.node.Name)
	ctx = withExecutionDiagnosticRedactions(ctx, func() []string { return composeExecutionLogRedactions(prepared) })
	failureState := failureStateForRun(prepared.run)
	if err := s.requirePipelineExecutionPermission(ctx, prepared.run, prepared.snapshot); err != nil {
		return s.failDeploymentExecution(ctx, failureState, "流水线执行授权已失效，请检查项目访问范围和账号权限", err)
	}
	// 队列只携带应用归属。镜像传输等部署准备也需要使用本次任务核验过的授权人。
	scope, _ := database.DepartmentScopeFromContext(ctx)
	if scope.UserID == "" || scope.UserID == prepared.snapshot.AuthorityID {
		scope.UserID = prepared.snapshot.AuthorityID
		ctx = database.WithDeploymentInfrastructure(database.WithDepartmentScope(ctx, scope))
	}
	if err := s.validateReleasePolicy(ctx, prepared.run, prepared.node, prepared.snapshot, prepared.target.EnvironmentID); err != nil {
		return s.failDeploymentExecution(ctx, failureState, "发布未满足环境保护规则", err)
	}
	if source := prepared.node.Config.ComposeSource; source != nil && source.Kind == "configuration" {
		if err := s.requireDeliveryPermission(ctx, prepared.snapshot.AuthorityID, "delivery_variable.execute"); err != nil {
			return s.failDeploymentExecution(ctx, failureState, "Compose 配置使用授权已失效", err)
		}
	}
	bindings := prepared.snapshot.VariableBindings[prepared.node.ID]
	if len(bindings) > 0 || len(prepared.snapshot.ConfigurationBindings[prepared.node.ID]) > 0 {
		if err := s.requireDeliveryPermission(ctx, prepared.snapshot.AuthorityID, "delivery_variable.execute"); err != nil {
			return s.failDeploymentExecution(ctx, failureState, "变量使用授权已失效", err)
		}
	}
	values, files, redactions, variableErr := s.Delivery().ResolveVariables(ctx, prepared.run.ProjectID, prepared.run.Ref, bindings)
	if variableErr != nil || (len(files) > 0 && prepared.deploymentPlan.Kind != model.DeploymentPlanComposeStack && prepared.deploymentPlan.Kind != model.DeploymentPlanCompose) {
		return s.failDeploymentExecution(ctx, failureState, "部署变量无法读取，请检查变量配置", errors.Join(variableErr, cicd.ErrVariableUnavailable))
	}
	prepared.variables, prepared.variableRedactions = values, redactions
	if len(prepared.snapshot.ConfigurationBindings[prepared.node.ID]) > 0 {
		config, configErr := s.deployments.ResolveDeploymentConfiguration(ctx, &model.DeploymentRecord{ProjectID: prepared.run.ProjectID, ApplicationID: prepared.run.ApplicationID, EnvironmentID: prepared.target.EnvironmentID, PipelineRunID: prepared.run.ID, WorkflowNodeID: prepared.node.ID, DeploymentPlanID: prepared.deploymentPlan.ID, WorkingDirectory: prepared.target.WorkingDirectory}, false)
		if configErr != nil {
			return s.failDeploymentExecution(ctx, failureState, "部署配置无法读取，请检查配置及使用权限", configErr)
		}
		prepared.configuration = config
		redactions = append(redactions, config.Redactions...)
		ctx = deployment.WithReleaseConfiguration(ctx, config)
	}
	prepared.variables, prepared.variableRedactions = values, redactions
	prepared.variableFiles = files
	ctx = deployment.WithReleaseEnvironment(ctx, values)
	ctx = deployment.WithReleaseEnvFiles(ctx, files)
	if prepared.node.Config.DeploymentInputVersion == 1 {
		s.appendRunLog(ctx, prepared.run.ID, "prepare", "info", "开始准备部署文件与制品")
	} else {
		s.appendRunLog(ctx, prepared.run.ID, "deploy", "info", "开始部署已构建制品")
	}
	approvedBy, err := s.latestExecutionApproval(ctx, prepared.run.ID)
	if err != nil {
		return s.failDeploymentExecution(ctx, failureState, "读取流水线审核状态失败，请稍后重试", err)
	}
	filesToClose, prepareErr := s.prepareDeploymentInputs(ctx, prepared)
	defer func() {
		for _, file := range filesToClose {
			_ = file.Close()
		}
	}()
	if prepareErr != nil {
		return s.failDeploymentExecution(ctx, failureState, "准备部署输入失败，请检查文件来源与使用权限", prepareErr)
	}
	if prepared.snapshot.IndependentDeploymentImages {
		if err := s.addDeploymentPipelineVariables(ctx, prepared); err != nil {
			return s.failDeploymentExecution(ctx, failureState, "读取流水线变量失败", err)
		}
	}
	if err := s.prepareComposeParameterFiles(ctx, prepared); err != nil {
		return s.failDeploymentExecution(ctx, failureState, "无法准备 --env-file 文件，请检查本次代码中的相对路径及文件格式", err)
	}
	ctx = deployment.WithPreparedFiles(ctx, prepared.inputFiles)
	if strings.TrimSpace(prepared.node.Config.DeploymentScript) != "" || prepared.deploymentPlan.Kind == model.DeploymentPlanScript && prepared.node.Config.DeploymentInputVersion == 1 {
		return s.executeCustomDeployment(ctx, prepared, approvedBy)
	}
	if prepared.target.Platform == model.DeploymentSSH {
		if prepared.deploymentPlan.Kind == model.DeploymentPlanComposeStack {
			return s.executeComposeStackDeployment(ctx, prepared, approvedBy)
		}
		return s.executeSSHDeployment(ctx, prepared, approvedBy)
	}
	image, expectedImageID, err := s.resolveDeploymentImage(ctx, prepared)
	if err != nil {
		return s.failDeploymentExecution(ctx, failureState, deploymentPreparationFailureMessage(err), err)
	}

	if err := s.updateExecutionPhase(ctx, &prepared.run, "deploy", "正在将制品部署到“"+prepared.target.Name+"”"); err != nil {
		return s.failDeploymentExecution(ctx, failureState, "更新流水线部署状态失败，请稍后重试", err)
	}
	request := deployment.RequestInput{
		UsesDeliveryVariables: len(bindings) > 0 || prepared.configuration != nil, TargetID: prepared.target.ID, ApplicationID: prepared.application.ID, ApplicationName: prepared.application.Name,
		ArtifactID: prepared.artifact.ID, Image: image, ImageDisplay: prepared.artifact.Name,
		ExpectedImageID: expectedImageID,
		PipelineRunID:   prepared.run.ID, WorkflowNodeID: prepared.node.ID, ApprovedBy: approvedBy,
		DeploymentPlanID: prepared.deploymentPlan.ID, PlanKind: prepared.deploymentPlan.Kind,
	}
	if prepared.artifact.StorageKind == model.ArtifactStorageKindRegistry {
		request.RegistryAuth, err = s.registryAuth(prepared.registry)
		if err != nil {
			return s.failDeploymentExecution(ctx, failureState, "读取镜像仓库认证失败，请检查构建方案使用的镜像仓库", err)
		}
		prepared.variableRedactions = append(prepared.variableRedactions, composeRegistryLogRedactions(request.RegistryAuth)...)
	}
	var output *executionLogStreams
	if prepared.deploymentPlan.Kind == model.DeploymentPlanCompose {
		output = s.newExecutionLogStreams(ctx, prepared.run.ID, "deploy", "Docker Compose", prepared.variableRedactions...)
		defer output.Close()
		request.ComposeYAML = prepared.deploymentPlan.ComposeYAML
		if prepared.snapshot.DefaultContainerInit {
			var services []string
			request.ComposeYAML, services, err = composeconfig.WithDefaultInit(request.ComposeYAML)
			if err != nil {
				return s.failDeploymentExecution(ctx, failureState, "Compose 默认终端运行配置准备失败", err)
			}
			if len(services) > 0 {
				s.appendRunLog(ctx, prepared.run.ID, "deploy", "info", "为服务启用默认 init："+strings.Join(services, "、"))
			}
		}
		if prepared.snapshot.DefaultTerminalTools {
			var services []string
			request.ComposeYAML, services, err = composeconfig.WithTerminalTools(request.ComposeYAML)
			if err != nil {
				return s.failDeploymentExecution(ctx, failureState, "Compose 终端工具挂载准备失败", err)
			}
			if len(services) > 0 {
				s.appendRunLog(ctx, prepared.run.ID, "deploy", "info", "为服务挂载 EDO 只读终端工具卷："+strings.Join(services, "、"))
			}
		}
		request.ComposeService = prepared.deploymentPlan.ServiceName
		request.TimeoutSeconds = prepared.deploymentPlan.TimeoutSeconds
		request.ComposeDigest = model.DeploymentPlanComposeExecutionDigest(
			request.ComposeYAML, request.ComposeService, request.TimeoutSeconds,
		)
		request.Stdout, request.Stderr = output, output.Stderr()
	} else if prepared.deploymentPlan.Kind == model.DeploymentPlanDocker {
		output = s.newExecutionLogStreams(ctx, prepared.run.ID, "deploy", "Docker", prepared.variableRedactions...)
		defer output.Close()
		request.DockerConfig = prepared.deploymentPlan.DockerConfig
		request.DockerConfigDigest = model.DockerContainerConfigDigest(request.DockerConfig)
		request.Stdout, request.Stderr = output, output.Stderr()
	}
	record, err := s.deployments.RequestSnapshotAndRun(ctx, prepared.run.CreatedBy, prepared.target, request)
	if output != nil {
		_ = output.Close()
	}
	if err != nil {
		return s.handleDeploymentExecutionError(ctx, failureState,
			deploymentFailureLogMessage(record, "发布执行失败，请检查目标环境和发布记录"), err)
	}
	return s.completeExecution(ctx, prepared, record)
}

// 只按业务错误身份给出安全提示，基础设施诊断继续由日志记录。
func deploymentLoadFailureMessage(err error) string {
	switch {
	case errors.Is(err, ErrKubernetesRegistryTag):
		return ErrKubernetesRegistryTag.Error()
	case errors.Is(err, cicd.ErrExecutionAuthorization):
		return "部署执行授权已失效，请检查当前项目的流水线、镜像仓库及变量使用权限"
	case errors.Is(err, ErrDeploymentRegistryRequired):
		return ErrDeploymentRegistryRequired.Error()
	case errors.Is(err, ErrDeploymentRegistryUnavailable):
		return ErrDeploymentRegistryUnavailable.Error()
	case errors.Is(err, ErrDeploymentInputs):
		return ErrDeploymentInputs.Error()
	default:
		return ErrPipelineExecutionConfig.Error()
	}
}

func (s *Service) resolveDeploymentImage(ctx context.Context, prepared *executionContext) (string, string, error) {
	if prepared.artifact.Status != model.ArtifactStatusAvailable || prepared.artifact.Kind != model.ArtifactKindOCIImage {
		return "", "", ErrPipelineExecutionConfig
	}
	switch prepared.artifact.StorageKind {
	case model.ArtifactStorageKindRegistry:
		if prepared.target.Platform != model.DeploymentDocker && prepared.target.Platform != model.DeploymentKubernetes {
			return "", "", ErrPipelineExecutionConfig
		}
		if !strings.Contains(prepared.artifact.ImageRef, "@sha256:") {
			return "", "", ErrPipelineExecutionConfig
		}
		return prepared.artifact.ImageRef, "", nil
	case model.ArtifactStorageKindDockerDaemon:
		if prepared.target.Platform != model.DeploymentDocker || prepared.artifact.RuntimeID != dockerengine.LocalEndpointID ||
			!dockerengine.IsEDOLocalImage(prepared.artifact.ImageRef) || !dockerengine.IsValidImageID(prepared.artifact.LocalImageID) {
			return "", "", ErrPipelineExecutionConfig
		}
		if dockerengine.IsLocalEndpointID(prepared.target.RuntimeID) {
			return prepared.artifact.ImageRef, prepared.artifact.LocalImageID, nil
		}
		if err := s.updateExecutionPhase(ctx, &prepared.run, "transfer", "正在通过 SSH 传输镜像到“"+prepared.target.Name+"”"); err != nil {
			return "", "", err
		}
		targetImageID, err := s.docker.TransferImageToSSH(
			ctx, prepared.target.RuntimeID, prepared.artifact.ImageRef, prepared.artifact.LocalImageID, 30*time.Minute,
		)
		if err != nil {
			return "", "", err
		}
		return prepared.artifact.ImageRef, targetImageID, nil
	default:
		return "", "", ErrPipelineExecutionConfig
	}
}

func (s *Service) executeSSHDeployment(ctx context.Context, prepared *executionContext, approvedBy string) error {
	failureState := failureStateForRun(prepared.run)
	if err := s.updateExecutionPhase(ctx, &prepared.run, "deploy", "正在执行命令脚本并发布到“"+prepared.target.Name+"”"); err != nil {
		return s.failDeploymentExecution(ctx, failureState, "更新流水线部署状态失败，请稍后重试", err)
	}
	output := s.newExecutionLogStreams(ctx, prepared.run.ID, "deploy", "命令部署", prepared.variableRedactions...)
	defer output.Close()
	if prepared.artifact.ID == "" || prepared.artifact.Kind != model.ArtifactKindFileBundle || s.artifacts == nil {
		return s.failDeploymentExecution(ctx, failureState, "主机脚本部署失败：当前流水线没有可用的上游文件制品", ErrPipelineExecutionConfig)
	}
	_, artifactFile, err := s.artifacts.OpenDownload(ctx, prepared.artifact.ID)
	if err != nil {
		return s.failDeploymentExecution(ctx, failureState, "主机脚本部署失败：无法读取上游文件制品", err)
	}
	defer artifactFile.Close()
	record, err := s.deployments.RequestCommandSnapshotAndRun(ctx, prepared.run.CreatedBy, prepared.target, deployment.CommandRequestInput{
		UsesDeliveryVariables: len(prepared.snapshot.VariableBindings[prepared.node.ID]) > 0, TargetID: prepared.target.ID, ApplicationID: prepared.application.ID, ArtifactID: prepared.artifact.ID,
		PipelineRunID: prepared.run.ID, WorkflowNodeID: prepared.node.ID,
		ApprovedBy: approvedBy, DeploymentPlanID: prepared.deploymentPlan.ID,
		PlanKind: prepared.deploymentPlan.Kind, Script: prepared.deploymentPlan.Script,
		ScriptDigest: model.DeploymentPlanExecutionDigest(
			prepared.deploymentPlan.Kind, prepared.deploymentPlan.Script, prepared.deploymentPlan.TimeoutSeconds,
		),
		TimeoutSeconds: prepared.deploymentPlan.TimeoutSeconds,
		Environment: mergeDeploymentVariables(prepared.variables, map[string]string{
			"EDO_PIPELINE_RUN_ID":      prepared.run.ID,
			"EDO_APPLICATION_ID":       prepared.application.ID,
			"EDO_APPLICATION_NAME":     prepared.application.Name,
			"EDO_GIT_REF":              prepared.run.Ref,
			"EDO_COMMIT_SHA":           prepared.run.ShortCommitSHA(),
			"EDO_DEPLOYMENT_TARGET_ID": prepared.target.ID,
		}),
		Artifact: artifactFile, ArtifactName: prepared.artifact.Name, ArtifactDigest: prepared.artifact.Digest,
		Stdout: output, Stderr: output.Stderr(),
	})
	_ = output.Close()
	if err != nil {
		return s.handleDeploymentExecutionError(ctx, failureState,
			deploymentFailureLogMessage(record, "命令脚本部署失败，请查看流水线日志"), err)
	}
	return s.completeExecution(ctx, prepared, record)
}

func deploymentFailureLogMessage(record *model.DeploymentRecord, fallback string) string {
	fallback = strings.TrimSpace(fallback)
	if record == nil || record.Status != model.DeploymentFailed {
		return fallback
	}
	message := strings.TrimSpace(record.ErrorMessage)
	if message == "" || len(message) > 255 || strings.ContainsAny(message, "\x00\r\n") {
		return fallback
	}
	return message
}

func (s *Service) handleDeploymentExecutionError(ctx context.Context, expected executionFailureState, message string, cause error) error {
	if errors.Is(cause, deployment.ErrPipelineReleaseRunning) {
		if s.logger != nil {
			s.logger.Error("流水线发布任务被重复投递，已有发布仍在执行", "operation", "pipeline_deploy_idempotency",
				"pipeline_run_id", expected.runID, "err", cause)
		}
		return cause
	}
	return s.failExecutionWithStageLog(ctx, expected, "deploy", message, cause)
}

func (s *Service) failDeploymentExecution(ctx context.Context, expected executionFailureState, message string, cause error) error {
	return s.failExecutionWithStageLog(ctx, expected, "deploy", message, cause)
}

func deploymentPreparationFailureMessage(err error) string {
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		return "部署制品传输超时：未在规定时间内完成镜像导出或目标主机加载"
	case errors.Is(err, context.Canceled):
		return "部署制品传输已取消"
	case errors.Is(err, ErrPipelineExecutionConfig):
		return "部署制品不可用：流水线固定制品与部署目标不匹配"
	case errors.Is(err, dockerengine.ErrEndpointNotFound), errors.Is(err, dockerengine.ErrSSHUnreachable):
		return "部署制品传输失败：无法连接目标 Docker 主机，请检查主机状态和 SSH 配置"
	case errors.Is(err, dockerengine.ErrSSHDockerDenied):
		return "部署制品传输失败：目标主机拒绝 Docker 操作，请检查 Docker 或 sudo 权限"
	default:
		return "部署制品传输失败：镜像未能完成导出、传输、加载或身份校验，请检查目标主机和系统日志"
	}
}

func (s *Service) loadExecution(ctx context.Context, payload DeployTaskPayload, jobID string) (*executionContext, error) {
	return s.loadArtifactDeploymentExecution(ctx, payload, jobID)
}

func (s *Service) loadArtifactDeploymentExecution(ctx context.Context, payload DeployTaskPayload, jobID string) (*executionContext, error) {
	if payload.PipelineRunID == "" || payload.WorkflowNodeID == "" || jobID == "" {
		return nil, ErrPipelineExecutionConfig
	}
	var run model.PipelineRun
	if nodeRun, found, err := s.loadNodeExecution(ctx, payload.PipelineRunID, jobID, payload.WorkflowNodeID); err != nil {
		return nil, err
	} else if found {
		run = *nodeRun
	} else if err := s.db.WithContext(ctx).First(&run, "uuid = ? AND execution_job_id = ?", payload.PipelineRunID, jobID).Error; err != nil {
		return nil, err
	}
	if run.Status == model.PipelineRunSucceeded && run.DeploymentID != "" {
		return nil, errPipelineExecutionComplete
	}
	if run.Status != model.PipelineRunRunning || run.CurrentNodeID != payload.WorkflowNodeID {
		return nil, ErrInvalidWorkflowTransition
	}
	ctx = withRunApplicationExecutionAccess(ctx, run)
	snapshot, err := parseWorkflowSnapshot(&run)
	if err != nil {
		return nil, err
	}
	if run.AccessProjectID != "" || run.ApplicationProjectAssignmentID != "" {
		if err := s.requirePipelineExecutionPermission(ctx, run, *snapshot); err != nil {
			return nil, err
		}
	}
	node, found := workflowFindNode(snapshot.Source, snapshot.Stages, payload.WorkflowNodeID)
	if !found || node.Type != model.WorkflowNodeDeploy || node.Config.DeploymentPlanID == "" {
		return nil, ErrPipelineExecutionConfig
	}
	plan, hasPlan := snapshot.DeploymentPlans[node.ID]
	target, hasTarget := snapshot.DeploymentTargets[node.ID]
	if !hasPlan || !hasTarget || plan.ID != node.Config.DeploymentPlanID || target.ID == "" {
		return nil, ErrPipelineExecutionConfig
	}
	if target.DepartmentID != "" && target.DepartmentID != run.DepartmentID || target.ProjectID != "" && target.ProjectID != run.ProjectID {
		return nil, ErrPipelineExecutionConfig
	}
	if snapshot.IndependentDeploymentImages && (plan.Kind == model.DeploymentPlanComposeStack || node.Config.DeploymentInputVersion == 1 && node.Config.ArtifactNodeID == "") {
		// 父运行可能保存了上一构建产物，独立部署不能把它当作用户选择。
		run.ArtifactID = ""
	}
	result := &executionContext{run: run, node: node, snapshot: *snapshot}
	result.deploymentPlan = model.DeploymentPlan{
		ID: plan.ID, Kind: plan.Kind, Script: plan.Script,
		ComposeYAML: plan.ComposeYAML, ServiceName: plan.ServiceName,
		DockerConfig:   plan.DockerConfig,
		TimeoutSeconds: plan.TimeoutSeconds,
	}
	result.target = model.DeploymentTarget{
		ID: target.ID, ProjectID: run.ProjectID, DepartmentID: run.DepartmentID,
		Name: target.Name, Platform: target.Platform, EnvironmentID: target.EnvironmentID,
		HostID: target.HostID, RuntimeID: target.RuntimeID, WorkingDirectory: target.WorkingDirectory,
		Namespace: target.Namespace, WorkloadName: target.WorkloadName, ContainerName: target.ContainerName,
		RolloutTimeout: target.RolloutTimeout, IsActive: true,
	}
	if !deploymentPlanSupportsTarget(result.deploymentPlan.Kind, result.target.Platform) {
		return nil, ErrDeploymentPlanTargetMismatch
	}
	if result.deploymentPlan.Kind == model.DeploymentPlanCompose &&
		!validComposeDeploymentPlanSnapshot(&result.deploymentPlan, &result.target) {
		return nil, ErrPipelineExecutionConfig
	}
	if result.deploymentPlan.Kind == model.DeploymentPlanDocker &&
		!normalizeDockerDeploymentPlanSnapshot(&result.deploymentPlan, &result.target) {
		return nil, ErrPipelineExecutionConfig
	}
	if err := s.db.WithContext(ctx).First(&result.application, "uuid = ? AND is_active = ?", run.ApplicationID, true).Error; err != nil {
		return nil, err
	}
	if err := s.db.WithContext(ctx).First(&result.component, "pipeline_run_id = ?", run.ID).Error; err != nil {
		return nil, err
	}
	if result.deploymentPlan.Kind == model.DeploymentPlanKubernetes && model.UsesRegistryDeploymentImage(result.node.Config) {
		if err := s.loadKubernetesRegistryImage(ctx, result); err != nil {
			return nil, err
		}
		return result, nil
	}
	if snapshot.ExplicitDeploymentRegistries && model.RequiresDeploymentRegistryForConfig(result.deploymentPlan.Kind, result.node.Config) {
		if err := s.freezeSavedDeploymentRegistry(ctx, s.db, &result.node, result.deploymentPlan.Kind, snapshot.AuthorityID); err != nil {
			return nil, err
		}
	}
	if snapshot.ImageTagIncludesName && node.Config.ImageBuildNodeID != "" && (result.deploymentPlan.Kind == model.DeploymentPlanDocker || result.deploymentPlan.Kind == model.DeploymentPlanCompose) {
		if err := s.loadSelectedBuildImages(ctx, result); err != nil {
			return nil, err
		}
		result.artifact = result.selectedBuildImages[node.Config.ImageBuildNodeID]
		if err := s.db.WithContext(ctx).Where("uuid = ? AND project_id = ? AND is_active = ?", result.artifact.ImageRegistryID, run.ProjectID, true).First(&result.registry).Error; err != nil {
			return nil, err
		}
		if !artifact.RegistryImageMatches(result.artifact.ImageRef, result.artifact.Digest, result.registry.Endpoint, result.registry.Namespace) {
			return nil, ErrPipelineExecutionConfig
		}
		return result, nil
	}
	if node.Config.DeploymentScript != "" && result.deploymentPlan.Kind != model.DeploymentPlanComposeStack {
		if run.ArtifactID != "" {
			if s.artifacts == nil {
				return nil, ErrPipelineExecutionUnavailable
			}
			stored, err := s.artifacts.Find(ctx, run.ArtifactID)
			if err != nil || stored.ApplicationID != run.ApplicationID || stored.ProjectID != run.ProjectID || !artifactAvailableToPipelineRun(run, stored) || stored.Status != model.ArtifactStatusAvailable {
				return nil, ErrPipelineExecutionConfig
			}
			if snapshot.ExplicitDeploymentRegistries && model.RequiresDeploymentRegistry(result.deploymentPlan.Kind) && stored.Kind == model.ArtifactKindOCIImage && (stored.StorageKind != model.ArtifactStorageKindRegistry || stored.ImageRegistryID != node.Config.DeploymentRegistryID) {
				s.logger.WarnContext(ctx, "自定义 Docker 部署镜像与已保存仓库不匹配", "operation", "deployment_script_saved_registry", "node_id", node.ID, "err", ErrPipelineExecutionConfig)
				return nil, ErrPipelineExecutionConfig
			}
			result.artifact = *stored
		}
		return result, nil
	}
	if len(snapshot.RegistryInputs[node.ID]) > 0 && (result.deploymentPlan.Kind == model.DeploymentPlanDocker || result.deploymentPlan.Kind == model.DeploymentPlanCompose) {
		image := snapshot.RegistryInputs[node.ID][0]
		if snapshot.ExplicitDeploymentRegistries && image.RegistryID != node.Config.DeploymentRegistryID {
			s.logger.WarnContext(ctx, "部署镜像与已保存仓库不匹配", "operation", "deployment_registry_input_binding", "node_id", node.ID, "err", ErrPipelineExecutionConfig)
			return nil, ErrPipelineExecutionConfig
		}
		result.artifact = model.Artifact{Kind: model.ArtifactKindOCIImage, Status: model.ArtifactStatusAvailable, StorageKind: model.ArtifactStorageKindRegistry, ImageRegistryID: image.RegistryID, ImageRef: image.ImageRef, Name: image.Tag}
		if err := s.db.WithContext(ctx).First(&result.registry, "uuid = ? AND is_active = ?", image.RegistryID, true).Error; err != nil {
			return nil, err
		}
		return result, nil
	}
	if result.target.Platform == model.DeploymentSSH {
		if result.deploymentPlan.Kind == model.DeploymentPlanComposeStack {
			if snapshot.IndependentDeploymentImages {
				result.node.Config = independentComposeConfig(result.node.Config)
			}
			if err := s.resolveProducedCompose(ctx, result); err != nil {
				return nil, s.composeSourceError(ctx, "compose_upstream_parse", run.ApplicationID, err)
			}
			if _, err := parseComposeStack(result.deploymentPlan.ComposeYAML); err != nil {
				return nil, err
			}
			if err := s.loadComposeStackArtifacts(ctx, result); err != nil {
				return nil, err
			}
			return result, nil
		}
		if !validSSHDeploymentPlanSnapshot(&result.deploymentPlan, &result.target) {
			return nil, ErrPipelineExecutionConfig
		}
		if run.ArtifactID == "" && node.Config.DeploymentInputVersion == 1 {
			return result, nil
		}
		if run.ArtifactID == "" {
			return nil, ErrPipelineExecutionConfig
		}
		if s.artifacts == nil {
			return nil, ErrPipelineExecutionUnavailable
		}
		stored, err := s.artifacts.Find(ctx, run.ArtifactID)
		if err != nil || stored.ApplicationID != run.ApplicationID || !artifactAvailableToPipelineRun(run, stored) ||
			stored.Status != model.ArtifactStatusAvailable || stored.Kind != model.ArtifactKindFileBundle {
			return nil, ErrPipelineExecutionConfig
		}
		result.artifact = *stored
		return result, nil
	}
	if s.docker == nil || s.artifacts == nil || run.ArtifactID == "" {
		return nil, ErrPipelineExecutionUnavailable
	}
	stored, err := s.artifacts.Find(ctx, run.ArtifactID)
	if err != nil || stored.ApplicationID != run.ApplicationID || !artifactAvailableToPipelineRun(run, stored) ||
		stored.Status != model.ArtifactStatusAvailable || stored.Kind != model.ArtifactKindOCIImage {
		return nil, ErrPipelineExecutionConfig
	}
	result.artifact = *stored
	if preparedRegistry := result.node.Config.DeploymentRegistryID; result.snapshot.ExplicitDeploymentRegistries && model.RequiresDeploymentRegistry(result.deploymentPlan.Kind) && (stored.StorageKind != model.ArtifactStorageKindRegistry || preparedRegistry == "" || stored.ImageRegistryID != preparedRegistry) {
		s.logger.WarnContext(ctx, "构建镜像与已保存的部署仓库不匹配", "operation", "deployment_saved_registry_binding", "pipeline_run_id", run.ID, "node_id", node.ID, "err", ErrPipelineExecutionConfig)
		return nil, ErrPipelineExecutionConfig
	}
	if stored.StorageKind == model.ArtifactStorageKindRegistry {
		if stored.ImageRegistryID == "" || s.db.WithContext(ctx).
			First(&result.registry, "uuid = ? AND is_active = ?", stored.ImageRegistryID, true).Error != nil {
			return nil, ErrPipelineExecutionConfig
		}
		if !artifact.RegistryImageMatches(stored.ImageRef, stored.Digest, result.registry.Endpoint, result.registry.Namespace) {
			if s.logger != nil {
				s.logger.Error("镜像制品与登记仓库不匹配", "operation", "pipeline_registry_artifact_binding",
					"pipeline_run_id", run.ID, "artifact_id", stored.ID,
					"image_registry_id", stored.ImageRegistryID, "err", ErrPipelineExecutionConfig)
			}
			return nil, ErrPipelineExecutionConfig
		}
	}
	return result, nil
}

// artifactAvailableToPipelineRun 检查制品是否属于本次运行或用户选择的历史制品。
// 手动执行可复用旧制品，自动构建的制品必须属于当前运行。
func artifactAvailableToPipelineRun(run model.PipelineRun, stored *model.Artifact) bool {
	if stored == nil || run.ArtifactID == "" || stored.ID != run.ArtifactID {
		return false
	}
	return stored.PipelineRunID == run.ID || run.Trigger == "manual" || run.Trigger == "release_plan" ||
		(run.Trigger == "retry" && run.RetryOfID != "" && stored.PipelineRunID == run.RetryOfID)
}

func validSSHDeploymentPlanSnapshot(plan *model.DeploymentPlan, target *model.DeploymentTarget) bool {
	return plan != nil && target != nil && target.Platform == model.DeploymentSSH &&
		plan.ID != "" && plan.Kind == model.DeploymentPlanScript &&
		strings.TrimSpace(plan.Script) != "" && len(plan.Script) <= 256*1024 &&
		plan.TimeoutSeconds >= 30 && plan.TimeoutSeconds <= 3600 &&
		target.HostID != ""
}

func validComposeDeploymentPlanSnapshot(plan *model.DeploymentPlan, target *model.DeploymentTarget) bool {
	return plan != nil && target != nil && plan.ID != "" && plan.Kind == model.DeploymentPlanCompose &&
		target.Platform == model.DeploymentDocker && plan.TimeoutSeconds >= 30 && plan.TimeoutSeconds <= 3600 &&
		dockerengine.ValidateComposeYAML(plan.ComposeYAML, plan.ServiceName) == nil
}

func normalizeDockerDeploymentPlanSnapshot(plan *model.DeploymentPlan, target *model.DeploymentTarget) bool {
	if plan == nil || target == nil || plan.ID == "" || plan.Kind != model.DeploymentPlanDocker ||
		target.Platform != model.DeploymentDocker || plan.TimeoutSeconds < 30 || plan.TimeoutSeconds > 3600 {
		return false
	}
	normalized, err := dockerengine.NormalizeContainerConfig(plan.DockerConfig)
	if err != nil {
		return false
	}
	// 早期快照可能保留空数组、空映射和未展开的默认值。执行前固定为规范形式，
	// 确保流水线与部署服务计算的是同一份配置摘要。
	plan.DockerConfig = normalized
	return true
}

var imageNamePartPattern = regexp.MustCompile(`[^a-z0-9._-]+`)

func (s *Service) executionImage(ctx context.Context, prepared *executionContext) (string, dockerengine.RegistryAuth, error) {
	parsed, err := url.Parse(prepared.registry.Endpoint)
	if err != nil || parsed.Host == "" {
		return "", dockerengine.RegistryAuth{}, ErrInvalidRegistryEndpoint
	}
	name, err := executionNodeImageName(prepared)
	if err != nil {
		return "", dockerengine.RegistryAuth{}, err
	}
	parts := make([]string, 0, 4)
	if prefix := strings.Trim(parsed.Path, "/"); prefix != "" {
		parts = append(parts, prefix)
	}
	if prepared.registry.Namespace != "" {
		parts = append(parts, strings.Trim(prepared.registry.Namespace, "/"))
	}
	parts = append(parts, name)
	tag, err := executionNodeImageTag(prepared)
	if err != nil {
		return "", dockerengine.RegistryAuth{}, err
	}
	image := parsed.Host + "/" + path.Join(parts...) + ":" + tag
	_ = ctx
	auth, err := s.registryAuth(prepared.registry)
	return image, auth, err
}

func (s *Service) registryAuth(registry model.ImageRegistry) (dockerengine.RegistryAuth, error) {
	parsed, err := url.Parse(registry.Endpoint)
	if err != nil || parsed.Host == "" {
		return dockerengine.RegistryAuth{}, ErrInvalidRegistryEndpoint
	}
	credential := ""
	if registry.CredentialCiphertext != "" {
		credential, err = s.secrets.Decrypt(registry.CredentialCiphertext, []byte("image_registry:"+registry.Name+":credential"))
		if err != nil {
			return dockerengine.RegistryAuth{}, err
		}
	}
	serverAddress := registry.Endpoint
	if registry.Provider == model.RegistryDockerHub {
		serverAddress = regclient.DockerRegistryAuth
	}
	return dockerengine.RegistryAuth{
		ServerAddress: serverAddress, Host: parsed.Host,
		Username: registry.Username, Credential: credential,
	}, nil
}

func localExecutionImage(prepared *executionContext) (string, error) {
	name, err := executionNodeImageName(prepared)
	if err != nil {
		return "", err
	}
	tag, err := executionNodeImageTag(prepared)
	if err != nil {
		return "", ErrPipelineExecutionConfig
	}
	return "edo.local/" + name + ":" + tag, nil
}

func executionImageName(application model.Application) (string, error) {
	applicationID := strings.TrimSpace(application.ID)
	if applicationID == "" {
		return "", ErrInvalidApplication
	}
	name := strings.TrimSpace(application.Name)
	if applicationNamePattern.MatchString(name) {
		return name, nil
	}
	// 旧数据可能包含中文或空格。新建和修改已经强制使用合法应用名；
	// 这个退化路径只用于避免历史流水线在应用重命名前立即中断。
	name = strings.Trim(imageNamePartPattern.ReplaceAllString(strings.ToLower(application.Name), "-"), "-._")
	if len(name) > 48 {
		name = strings.Trim(name[:48], "-._")
	}
	if name == "" {
		name = "app"
	}
	digest := strings.TrimPrefix(sha256Digest([]byte(applicationID)), "sha256:")
	return name + "-" + digest[:8], nil
}

func executionNodeImageName(prepared *executionContext) (string, error) {
	value := strings.TrimSpace(prepared.node.Config.ImageName)
	if value == "" {
		return executionImageName(prepared.application)
	}
	value = expandPipelineImageVariable(value, prepared.run, prepared.application)
	named, err := distributionreference.ParseNormalizedNamed("registry.example.com/" + value)
	if err != nil || named.Name() != "registry.example.com/"+value || len(value) > 255 || strings.ContainsAny(value, ":@") {
		return "", ErrPipelineExecutionConfig
	}
	return value, nil
}

var pipelineImageTagPattern = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_.-]{0,127}$`)

func executionNodeImageTag(prepared *executionContext) (string, error) {
	value := strings.TrimSpace(prepared.node.Config.ImageTag)
	if value == "" {
		return executionImageTag(prepared.run)
	}
	value = expandPipelineImageVariable(value, prepared.run, prepared.application)
	if !pipelineImageTagPattern.MatchString(value) {
		return "", ErrPipelineExecutionConfig
	}
	return value, nil
}

func expandPipelineImageVariable(value string, run model.PipelineRun, app model.Application) string {
	return strings.NewReplacer("${EDO_GIT_TAG}", pipelineGitTag(run), "${EDO_COMMIT_SHA}", run.ShortCommitSHA(), "${EDO_APPLICATION_NAME}", app.Name, "${EDO_PIPELINE_RUN_ID}", run.ID).Replace(value)
}

// 没有 Git Tag 时使用本次运行固定的短提交，不改变原始 Ref 或 Commit。
func pipelineGitTag(run model.PipelineRun) string {
	return run.GitTag()
}

func executionImageTag(run model.PipelineRun) (string, error) {
	commit := run.ShortCommitSHA()
	if commit == "" {
		return "", ErrPipelineExecutionConfig
	}
	if run.NodeExecution {
		commit += "-" + strings.TrimPrefix(sha256Digest([]byte(run.ID+":"+run.CurrentNodeID)), "sha256:")[:16]
	}
	return commit, nil
}

func (s *Service) latestExecutionApproval(ctx context.Context, runID string) (string, error) {
	var approval model.PipelineRunApproval
	if err := s.db.WithContext(ctx).Where("pipeline_run_id = ?", runID).Order("approved_at DESC").First(&approval).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return "", nil
		}
		return "", err
	}
	return approval.ApprovedBy, nil
}

func (s *Service) updateExecutionPhase(ctx context.Context, run *model.PipelineRun, stage, message string) error {
	defer s.realtime.Changed(ctx, "pipeline_runs", run.ID)
	if run.NodeExecution {
		return s.updateNodePhase(ctx, run, stage, message)
	}
	now := time.Now().UTC()
	result := s.db.WithContext(ctx).Model(&model.PipelineRun{}).
		Where("stage <> ?", stoppingStage).
		Where("uuid = ? AND execution_job_id = ? AND status = ?", run.ID, run.ExecutionJobID, model.PipelineRunRunning).
		Updates(map[string]any{"stage": stage, "message": message, "updated_at": now})
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected != 1 {
		return ErrInvalidWorkflowTransition
	}
	run.Stage, run.Message, run.UpdatedAt = stage, message, now
	s.appendRunLog(ctx, run.ID, stage, "info", message)
	return nil
}

func (s *Service) completeExecution(ctx context.Context, prepared *executionContext, record *model.DeploymentRecord) error {
	if !completedDeploymentMatches(prepared, record) {
		if s.logger != nil {
			s.logger.Error("发布记录与流水线执行快照不一致", "operation", "pipeline_deployment_complete",
				"pipeline_run_id", prepared.run.ID, "workflow_node_id", prepared.node.ID, "err", ErrPipelineExecutionConfig)
		}
		return ErrPipelineExecutionConfig
	}
	if prepared.run.NodeExecution {
		return s.completeNodeExecution(ctx, prepared.run, prepared.node, nil, record)
	}
	_, hasNext, terminal := workflowNextNode(prepared.snapshot.Source, prepared.snapshot.Stages, prepared.node.ID)
	if !hasNext && !terminal {
		return ErrInvalidWorkflowTransition
	}
	message := "当前任务：" + prepared.node.Name + "；状态：已完成"
	status, stage := model.PipelineRunReady, "deploy_succeeded"
	componentStatus := model.PipelineRunRepositoryReady
	if !hasNext {
		status, stage = model.PipelineRunSucceeded, "completed"
		componentStatus = model.PipelineRunRepositorySucceeded
	}
	now := time.Now().UTC()
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		result := tx.Model(&model.PipelineRun{}).
			Where("stage <> ?", stoppingStage).
			Where("uuid = ? AND execution_job_id = ? AND status = ?", prepared.run.ID, prepared.run.ExecutionJobID, model.PipelineRunRunning).
			Updates(map[string]any{
				"status": status, "stage": stage, "message": message,
				"deployment_id": record.ID, "image": record.Image, "updated_at": now,
			})
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected != 1 {
			return ErrInvalidWorkflowTransition
		}
		return tx.Model(&model.PipelineRunRepository{}).Where("pipeline_run_id = ?", prepared.run.ID).
			Updates(map[string]any{"status": componentStatus, "updated_at": now}).Error
	})
	if err != nil {
		return err
	}
	s.appendRunLog(ctx, prepared.run.ID, stage, "success", message)
	if !hasNext || prepared.run.ReleasePlanExecutionID != "" || prepared.run.ReleasePlanExecutionItemID != "" {
		s.notifyWorkflowNode(ctx, &prepared.run, prepared.node, workflowNotificationSucceeded, message)
		return nil
	}
	advanceContext, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	if _, err := s.AdvanceRun(advanceContext, prepared.run.ID, prepared.run.CreatedBy, ""); err != nil {
		return s.failExecution(advanceContext,
			taskFailureState(prepared.run.ID, prepared.run.ExecutionJobID, prepared.node.ID, model.PipelineRunReady),
			"部署已完成，但推进后续任务失败", err)
	}
	s.notifyWorkflowNode(ctx, &prepared.run, prepared.node, workflowNotificationSucceeded, message)
	return nil
}

func completedDeploymentMatches(prepared *executionContext, record *model.DeploymentRecord) bool {
	if prepared == nil || record == nil || record.Status != model.DeploymentSucceeded ||
		record.Operation != model.DeploymentRelease || record.PipelineRunID != prepared.run.ID ||
		record.WorkflowNodeID != prepared.node.ID || record.ArtifactID != prepared.artifact.ID ||
		record.TargetID != prepared.target.ID || record.TargetName != prepared.target.Name ||
		record.Platform != prepared.target.Platform || record.EnvironmentID != prepared.target.EnvironmentID ||
		record.HostID != prepared.target.HostID || record.RuntimeID != prepared.target.RuntimeID ||
		record.WorkingDirectory != prepared.target.WorkingDirectory || record.Namespace != prepared.target.Namespace ||
		record.WorkloadName != prepared.target.WorkloadName || record.ContainerName != prepared.target.ContainerName ||
		record.RolloutTimeout != prepared.target.RolloutTimeout || record.DeploymentPlanID != prepared.deploymentPlan.ID ||
		record.DeploymentPlanKind != prepared.deploymentPlan.Kind {
		return false
	}
	if prepared.node.Config.DeploymentScript != "" || prepared.node.Config.DeploymentInputVersion == 1 && prepared.deploymentPlan.Kind == model.DeploymentPlanScript {
		return record.CommandDigest == model.DeploymentPlanExecutionDigest(prepared.deploymentPlan.Kind, prepared.deploymentPlan.Script, prepared.deploymentPlan.TimeoutSeconds)
	}
	if prepared.target.Platform == model.DeploymentSSH {
		if prepared.deploymentPlan.Kind == model.DeploymentPlanComposeStack {
			return record.Image == prepared.artifact.ImageRef && record.ExpectedImageID == "" && record.CommandDigest == model.DeploymentPlanExecutionDigest(prepared.deploymentPlan.Kind, prepared.deploymentPlan.Script, prepared.deploymentPlan.TimeoutSeconds)
		}
		return record.Image == "" && record.ExpectedImageID == "" &&
			record.CommandDigest == model.DeploymentPlanExecutionDigest(
				prepared.deploymentPlan.Kind, prepared.deploymentPlan.Script, prepared.deploymentPlan.TimeoutSeconds,
			)
	}
	if record.Image != prepared.artifact.ImageRef {
		return false
	}
	switch prepared.artifact.StorageKind {
	case model.ArtifactStorageKindRegistry:
		if record.ExpectedImageID != "" && !deployment.HasResolvedRegistryImageID(record) {
			return false
		}
	case model.ArtifactStorageKindDockerDaemon:
		if !dockerengine.IsValidImageID(record.ExpectedImageID) {
			return false
		}
	default:
		return false
	}
	switch prepared.deploymentPlan.Kind {
	case model.DeploymentPlanCompose:
		return record.ComposeDigest == model.DeploymentPlanComposeExecutionDigest(
			prepared.deploymentPlan.ComposeYAML, prepared.deploymentPlan.ServiceName, prepared.deploymentPlan.TimeoutSeconds,
		)
	case model.DeploymentPlanDocker:
		return record.DockerConfigDigest == model.DockerContainerConfigDigest(prepared.deploymentPlan.DockerConfig)
	case model.DeploymentPlanKubernetes:
		return prepared.target.Platform == model.DeploymentKubernetes
	default:
		return false
	}
}

var errExecutionFailureStateChanged = errors.New("流水线任务身份已经变化")

func (s *Service) failExecution(ctx context.Context, expected executionFailureState, message string, cause error) error {
	return s.failExecutionWithStageLog(ctx, expected, "", message, cause)
}

func (s *Service) failExecutionWithStageLog(
	ctx context.Context,
	expected executionFailureState,
	logStage string,
	message string,
	cause error,
) error {
	if s.hasNodeJob(ctx, expected.runID, expected.jobID) {
		return s.finishNodeFailure(ctx, expected, false, message, cause)
	}
	now := time.Now().UTC()
	updateContext, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	err := s.db.WithContext(updateContext).Transaction(func(tx *gorm.DB) error {
		result := tx.Model(&model.PipelineRun{}).
			Where("stage <> ?", stoppingStage).
			Where("uuid = ? AND execution_job_id = ? AND current_node_id = ? AND status = ?",
				expected.runID, expected.jobID, expected.nodeID, expected.status).
			Updates(map[string]any{"status": model.PipelineRunFailed, "stage": "failed", "message": message, "updated_at": now})
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected != 1 {
			return errExecutionFailureStateChanged
		}
		return tx.Model(&model.PipelineRunRepository{}).Where("pipeline_run_id = ?", expected.runID).
			Updates(map[string]any{"status": model.PipelineRunRepositoryFailed, "updated_at": now}).Error
	})
	if errors.Is(err, errExecutionFailureStateChanged) {
		if s.logger != nil {
			s.logger.Warn("忽略已经过期的流水线任务失败结果", "operation", "pipeline_execute_stale_failure",
				"pipeline_run_id", expected.runID, "execution_job_id", expected.jobID,
				"workflow_node_id", expected.nodeID, "expected_status", expected.status, "err", cause)
		}
		return cause
	}
	if err != nil {
		if s.logger != nil {
			s.logger.Error("记录流水线执行失败状态失败", "operation", "pipeline_execute_failure_update",
				"pipeline_run_id", expected.runID, "execution_job_id", expected.jobID,
				"workflow_node_id", expected.nodeID, "err", err, "cause", cause)
		}
		return ErrPipelineExecutionState
	}
	if s.logger != nil {
		s.logger.Error("流水线执行失败", "operation", "pipeline_execute", "pipeline_run_id", expected.runID,
			"execution_job_id", expected.jobID, "workflow_node_id", expected.nodeID, "err", cause)
	}
	if logStage != "" && logStage != "failed" {
		s.appendRunLog(updateContext, expected.runID, logStage, "error", message)
	}
	s.appendRunLog(updateContext, expected.runID, "failed", "error", message)
	s.appendExecutionFailureDiagnostic(updateContext, expected, message, cause)
	s.notifyFailedWorkflowNode(updateContext, expected.runID, expected.nodeID, message)
	return cause
}

func (s *Service) notifyFailedWorkflowNode(ctx context.Context, runID, nodeID, detail string) {
	var run model.PipelineRun
	if err := s.db.WithContext(ctx).First(&run, "uuid = ?", runID).Error; err != nil {
		if s.logger != nil {
			s.logger.Error("读取失败任务通知快照失败", "operation", "pipeline_task_notification_failure_context",
				"pipeline_run_id", runID, "workflow_node_id", nodeID, "err", err)
		}
		return
	}
	snapshot, err := parseWorkflowSnapshot(&run)
	if err != nil {
		if s.logger != nil {
			s.logger.Error("解析失败任务通知快照失败", "operation", "pipeline_task_notification_failure_context",
				"pipeline_run_id", runID, "workflow_node_id", nodeID, "err", err)
		}
		return
	}
	node, ok := workflowFindNode(snapshot.Source, snapshot.Stages, nodeID)
	if !ok {
		if s.logger != nil {
			s.logger.Error("失败任务在运行快照中不存在", "operation", "pipeline_task_notification_failure_context",
				"pipeline_run_id", runID, "workflow_node_id", nodeID, "err", ErrInvalidWorkflowTransition)
		}
		return
	}
	s.notifyWorkflowNode(ctx, &run, node, workflowNotificationFailed, detail)
}

func (s *Service) failCurrentExecution(ctx context.Context, runID, message string, cause error) error {
	var run model.PipelineRun
	if err := s.db.WithContext(ctx).Select("uuid", "execution_job_id", "current_node_id", "status").First(&run, "uuid = ?", runID).Error; err != nil {
		if s.logger != nil {
			s.logger.Error("读取流水线失败状态前置条件失败", "operation", "pipeline_execute_failure_state",
				"pipeline_run_id", runID, "err", err)
		}
		return ErrPipelineExecutionState
	}
	return s.failExecution(ctx, failureStateForRun(run), message, cause)
}

func (s *Service) executionTaskObsolete(ctx context.Context, runID, jobID, nodeID string) (bool, error) {
	if s.hasNodeJob(ctx, runID, jobID) {
		_, _, err := s.loadNodeExecution(ctx, runID, jobID, nodeID)
		if errors.Is(err, errPipelineExecutionComplete) || errors.Is(err, ErrInvalidWorkflowTransition) {
			return true, nil
		}
		return false, err
	}
	var run model.PipelineRun
	if err := s.db.WithContext(ctx).Select("uuid", "execution_job_id", "current_node_id", "status").First(&run, "uuid = ?", runID).Error; err != nil {
		return false, err
	}
	if run.ExecutionJobID != jobID || run.CurrentNodeID != nodeID {
		return true, nil
	}
	switch run.Status {
	case model.PipelineRunSucceeded, model.PipelineRunFailed, model.PipelineRunSkipped, model.PipelineRunCanceled:
		return true, nil
	default:
		return false, nil
	}
}

func mergeDeploymentVariables(values, system map[string]string) map[string]string {
	result := map[string]string{}
	for key, value := range values {
		result[key] = value
	}
	for key, value := range system {
		result[key] = value
	}
	return result
}
func (s *Service) validateReleasePolicy(ctx context.Context, run model.PipelineRun, node model.WorkflowNode, snapshot workflowSnapshot, environmentID string) error {
	live, err := s.Delivery().Policy(ctx, run.ProjectID, environmentID, run.Ref, time.Now())
	if err != nil {
		return err
	}
	frozen, exists := snapshot.ReleasePolicies[node.ID]
	if !exists {
		if live != nil {
			return cicd.ErrReleaseProtected
		}
		return nil
	}
	if live == nil || live.Version != frozen.Version {
		return cicd.ErrReleaseProtected
	}
	return nil
}
