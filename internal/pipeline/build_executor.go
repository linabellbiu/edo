package pipeline

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"maps"
	"net"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"gorm.io/gorm"

	"edo/internal/artifact"
	"edo/internal/buildagent"
	"edo/internal/cicd"
	"edo/internal/credential"
	"edo/internal/dockerengine"
	"edo/internal/envtext"
	"edo/internal/model"
	"edo/internal/repository"
)

var errProjectBuild = errors.New("项目构建器执行失败，请检查构建日志")

type buildExecutionContext struct {
	agent                bool
	run                  model.PipelineRun
	node                 model.WorkflowNode
	snapshot             workflowSnapshot
	application          model.Application
	component            model.PipelineRunRepository
	plan                 workflowBuildPlanSnapshot
	diagnosticRedactions []string
}

type scriptContainerRunner interface {
	RunScriptContainer(context.Context, dockerengine.ScriptContainerInput) (dockerengine.ScriptContainerResult, error)
}

type buildTaskExecutionError struct {
	cause     error
	retryable bool
}

func (e *buildTaskExecutionError) Error() string { return e.cause.Error() }
func (e *buildTaskExecutionError) Unwrap() error { return e.cause }

// completedBuildAdvanceError 表示构建或脚本本身已经成功并持久化，只剩下推进流水线失败。
// 这个阶段可以安全重试：下一次只会恢复 task_succeeded 状态，不会再次执行用户脚本。
type completedBuildAdvanceError struct{ cause error }

func (e *completedBuildAdvanceError) Error() string { return e.cause.Error() }
func (e *completedBuildAdvanceError) Unwrap() error { return e.cause }

func IsRetryableBuildTaskError(err error) bool {
	var executionError *buildTaskExecutionError
	return errors.As(err, &executionError) && executionError.retryable
}

func (s *Service) executeBuildTask(ctx context.Context, payload BuildTaskPayload, jobID string) error {
	defer s.realtime.Changed(ctx, "pipeline_runs", payload.PipelineRunID)
	prepared, err := s.loadBuildExecution(ctx, payload, jobID)
	if err != nil {
		if errors.Is(err, errPipelineExecutionComplete) {
			if s.hasNodeJob(ctx, payload.PipelineRunID, jobID) {
				return s.resumeNodeAdvance(ctx, payload.PipelineRunID)
			}
			return s.resumeCompletedBuildTask(ctx, payload, jobID)
		}
		if obsolete, obsoleteErr := s.executionTaskObsolete(ctx, payload.PipelineRunID, jobID, payload.WorkflowNodeID); obsoleteErr == nil && obsolete {
			return nil
		}
		return s.finishBuildTaskFailure(ctx,
			taskFailureState(payload.PipelineRunID, jobID, payload.WorkflowNodeID, model.PipelineRunRunning), false,
			"构建任务配置不完整，请检查流水线和构建方案", err)
	}
	ctx = withRunApplicationExecutionAccess(ctx, prepared.run)
	ctx = withPipelineNodeLog(ctx, prepared.node.ID, prepared.node.Name)
	ctx = withExecutionDiagnosticRedactions(ctx, func() []string {
		values := append([]string{}, prepared.diagnosticRedactions...)
		values = append(values, sensitiveVariableValues(prepared.node.Config.EnvironmentVariables)...)
		return append(values, sensitiveVariableValues(effectiveDockerBuildArgs(prepared.node.Config, prepared.plan.BuildArgs))...)
	})
	runningState := failureStateForRun(prepared.run)
	if err := s.requirePipelineExecutionPermission(ctx, prepared.run, prepared.snapshot); err != nil {
		return s.finishBuildTaskFailure(ctx, runningState, false, "流水线执行授权已失效，请检查当前项目角色权限", err)
	}
	if prepared.node.Type == model.WorkflowNodeBuild {
		recovered, recoverErr := s.recoverCompletedBuildArtifact(ctx, prepared)
		if recoverErr != nil {
			return s.finishBuildTaskFailure(ctx, runningState, false,
				"恢复已完成的构建制品失败，请重新执行流水线", recoverErr)
		}
		if recovered != nil {
			s.appendRunLog(ctx, prepared.run.ID, "build", "info", "检测到当前任务已登记的不可变制品，跳过重复构建并继续流水线")
			if err := s.completeBuildExecution(ctx, prepared, recovered); err != nil {
				var advanceError *completedBuildAdvanceError
				if errors.As(err, &advanceError) {
					return s.finishBuildTaskFailure(ctx,
						taskFailureState(prepared.run.ID, jobID, prepared.node.ID, model.PipelineRunReady), true,
						"任务已完成，但推进后续任务失败", err)
				}
				return s.finishBuildTaskFailure(ctx, runningState, false, "记录任务结果失败", err)
			}
			return nil
		}
	}
	// 已下发的任务可能仍在内网运行，重投消息只能恢复已有制品。
	if prepared.run.Stage == "agent_running" {
		return s.finishBuildTaskFailure(ctx, runningState, false, "构建机任务已下发，结果尚未确认，请核对构建机后手动重试", buildagent.ErrUnavailable)
	}
	prepared.agent = s.agents.Enabled(prepared.run.ProjectID) && prepared.node.Config.Migration == nil
	if prepared.agent && prepared.node.Type == model.WorkflowNodeBuild {
		switch {
		case prepared.plan.Kind == model.BuildPlanDockerfile && prepared.plan.ImageRegistryID == "":
			return s.finishBuildTaskFailure(ctx, runningState, false, "请先为独立构建机的镜像构建选择镜像仓库", buildagent.ErrInvalid)
		case strings.Contains(prepared.plan.Platform, ","):
			return s.finishBuildTaskFailure(ctx, runningState, false, "独立构建机每次支持一个目标架构，请拆分多架构任务", buildagent.ErrInvalid)
		}
	}
	var workspace string
	if !prepared.agent {
		if err := s.updateExecutionPhase(ctx, &prepared.run, "checkout", "正在准备已固定 Commit 的隔离工作区"); err != nil {
			return s.finishBuildTaskFailure(ctx, runningState, buildTaskCanRetry(prepared), "更新构建任务状态失败", err)
		}
		var checkout *repository.CheckoutLease
		checkoutCtx := credential.WithApplication(ctx, &prepared.application)
		if prepared.run.NodeExecution {
			checkout, err = s.repositories.AcquireTaskCheckout(checkoutCtx, prepared.component.RepositoryID, pipelineRunCheckoutRef(prepared.run), prepared.run.CommitSHA, prepared.run.ID+":"+prepared.node.ID)
		} else {
			checkout, err = s.repositories.AcquireCheckout(checkoutCtx, prepared.component.RepositoryID, pipelineRunCheckoutRef(prepared.run), prepared.run.CommitSHA)
		}
		if errors.Is(err, credential.ErrApplicationCredentialScope) {
			return s.finishBuildTaskFailure(ctx, runningState, false, credential.ErrApplicationCredentialScope.Error(), err)
		}
		if err != nil {
			return s.finishBuildTaskFailure(ctx, runningState, buildTaskCanRetry(prepared),
				cmp.Or(repository.RemoteErrorMessage(err), "获取代码失败，请检查仓库连接和所选 Commit"), err)
		}
		defer checkout.Release()
		// 检出和工作区准备可能长时间等待，开始新的执行动作前重新核验冻结授权。
		if err := s.requirePipelineExecutionPermission(ctx, prepared.run, prepared.snapshot); err != nil {
			return s.finishBuildTaskFailure(ctx, runningState, false, "流水线执行授权已失效，请检查当前项目角色权限", err)
		}
		workspace = checkout.Directory
		if !checkout.RepositoryCached {
			s.appendRunLog(ctx, prepared.run.ID, "checkout", "info", "首次 Clone 仓库并准备独立版本工作区 "+checkout.Version)
		} else if checkout.Cached {
			s.appendRunLog(ctx, prepared.run.ID, "checkout", "info", "已命中并复用本地版本工作区 "+checkout.Version)
		} else {
			s.appendRunLog(ctx, prepared.run.ID, "checkout", "info", "已 Pull 更新并准备独立版本工作区 "+checkout.Version)
		}
	}
	var produced *model.Artifact
	switch prepared.node.Type {
	case model.WorkflowNodeShell:
		if prepared.node.Config.Migration != nil {
			err = s.executeDatabaseTask(ctx, prepared, workspace)
			break
		}
		_, err = s.executePipelineShell(ctx, prepared, workspace, prepared.node.Config.RuntimeImage, prepared.node.Config.Script,
			prepared.node.Config.WorkingDirectory, prepared.node.Config.EnvironmentVariables,
			prepared.node.Config.TimeoutSeconds, "shell", "脚本", "", "")
	case model.WorkflowNodeBuild:
		produced, err = s.executePipelineBuild(ctx, prepared, workspace)
	default:
		err = ErrPipelineExecutionConfig
	}
	if err != nil {
		if errors.Is(err, buildagent.ErrInterrupted) {
			return s.finishBuildTaskFailure(ctx, runningState, false, buildagent.ErrInterrupted.Error(), err)
		}
		if errors.Is(err, dockerengine.ErrProjectBuilderUnavailable) || errors.Is(err, errProjectBuild) {
			// 已选定的项目构建器失败后不能把同一任务自动发送至其他端点。
			return s.finishBuildTaskFailure(ctx, runningState, false, "项目构建器排队或执行失败，请检查构建日志", err)
		}
		if errors.Is(err, cicd.ErrExecutionAuthorization) {
			return s.finishBuildTaskFailure(ctx, runningState, false, "流水线执行授权已失效，请检查当前项目角色权限", err)
		}
		return s.finishBuildTaskFailure(ctx, runningState, buildTaskCanRetry(prepared),
			"任务执行失败，请查看流水线日志", err)
	}
	if err := s.completeBuildExecution(ctx, prepared, produced); err != nil {
		var advanceError *completedBuildAdvanceError
		if errors.As(err, &advanceError) {
			return s.finishBuildTaskFailure(ctx,
				taskFailureState(prepared.run.ID, jobID, prepared.node.ID, model.PipelineRunReady), true,
				"任务已完成，但推进后续任务失败", err)
		}
		return s.finishBuildTaskFailure(ctx, runningState, buildTaskCanRetry(prepared), "记录任务结果失败", err)
	}
	return nil
}

func pipelineRunCheckoutRef(run model.PipelineRun) string {
	if normalizePullRequestAction(run.TriggerAction) == "merged" {
		targetBranch := strings.TrimSpace(strings.TrimPrefix(run.TargetBranch, "refs/heads/"))
		if targetBranch != "" {
			return "refs/heads/" + targetBranch
		}
	}
	return run.Ref
}

func (s *Service) recoverCompletedBuildArtifact(
	ctx context.Context,
	prepared *buildExecutionContext,
) (*model.Artifact, error) {
	if prepared == nil || prepared.node.Type != model.WorkflowNodeBuild {
		return nil, nil
	}
	planJSON, err := json.Marshal(prepared.plan)
	if err != nil {
		return nil, ErrPipelineExecutionConfig
	}
	producer := model.BuildRunProducerScript
	expectedKind := model.ArtifactKindFileBundle
	expectedStorage := model.ArtifactStorageKindLocalFile
	if prepared.plan.Kind == model.BuildPlanDockerfile {
		producer = model.BuildRunProducerDockerfile
		expectedKind = model.ArtifactKindOCIImage
		if prepared.plan.ImageRegistryID == "" {
			expectedStorage = model.ArtifactStorageKindDockerDaemon
		} else {
			expectedStorage = model.ArtifactStorageKindRegistry
		}
	} else if prepared.plan.Kind != model.BuildPlanScript {
		return nil, ErrPipelineExecutionConfig
	}
	var build model.BuildRun
	err = s.db.WithContext(ctx).
		Where("pipeline_run_id = ? AND workflow_node_id = ?", prepared.run.ID, prepared.node.ID).
		First(&build).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if build.Status != model.BuildRunStatusSucceeded || build.ApplicationID != prepared.application.ID ||
		build.RepositoryID != prepared.component.RepositoryID || build.BuildPlanID != prepared.plan.ID ||
		build.ProducerKind != producer || build.Ref != prepared.run.Ref || build.CommitSHA != prepared.run.CommitSHA ||
		build.PlanSnapshot != string(planJSON) || build.PlanDigest != sha256Digest(planJSON) {
		return nil, artifact.ErrArtifactConflict
	}
	var existing model.Artifact
	if err := s.db.WithContext(ctx).Where("build_run_id = ?", build.ID).First(&existing).Error; err != nil {
		return nil, err
	}
	if existing.Status != model.ArtifactStatusAvailable || existing.ApplicationID != prepared.application.ID ||
		existing.PipelineRunID != prepared.run.ID || existing.Kind != expectedKind || existing.StorageKind != expectedStorage ||
		(expectedStorage == model.ArtifactStorageKindRegistry && existing.ImageRegistryID != prepared.plan.ImageRegistryID) {
		return nil, artifact.ErrArtifactConflict
	}
	return &existing, nil
}

func (s *Service) resumeCompletedBuildTask(ctx context.Context, payload BuildTaskPayload, jobID string) error {
	var run model.PipelineRun
	if err := s.db.WithContext(ctx).First(&run, "uuid = ? AND execution_job_id = ?", payload.PipelineRunID, jobID).Error; err != nil {
		if obsolete, obsoleteErr := s.executionTaskObsolete(ctx, payload.PipelineRunID, jobID, payload.WorkflowNodeID); obsoleteErr == nil && obsolete {
			return nil
		}
		return s.finishBuildTaskFailure(ctx,
			taskFailureState(payload.PipelineRunID, jobID, payload.WorkflowNodeID, model.PipelineRunReady), true,
			"读取已完成任务状态失败", err)
	}
	if run.Status == model.PipelineRunSucceeded {
		return nil
	}
	if run.Status != model.PipelineRunReady || run.Stage != "task_succeeded" || run.CurrentNodeID != payload.WorkflowNodeID {
		if obsolete, obsoleteErr := s.executionTaskObsolete(ctx, payload.PipelineRunID, jobID, payload.WorkflowNodeID); obsoleteErr == nil && obsolete {
			return nil
		}
		return s.finishBuildTaskFailure(ctx, failureStateForRun(run), false,
			"构建任务状态不一致，请重新执行流水线", ErrInvalidWorkflowTransition)
	}
	advanceContext, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	if _, err := s.AdvanceRun(advanceContext, run.ID, run.CreatedBy, ""); err != nil {
		return s.finishBuildTaskFailure(ctx, failureStateForRun(run), true, "任务已完成，但推进后续任务失败",
			&completedBuildAdvanceError{cause: err})
	}
	return nil
}

func buildTaskCanRetry(prepared *buildExecutionContext) bool {
	return prepared != nil && !prepared.agent && prepared.node.Type == model.WorkflowNodeBuild && prepared.plan.Kind == model.BuildPlanDockerfile
}

func (s *Service) finishBuildTaskFailure(
	ctx context.Context,
	expected executionFailureState,
	allowRetry bool,
	message string,
	cause error,
) error {
	retryable := allowRetry && transientBuildError(cause)
	if s.hasNodeJob(ctx, expected.runID, expected.jobID) {
		return s.finishNodeFailure(ctx, expected, allowRetry, message, cause)
	}
	if retryable {
		var job model.Job
		if err := s.db.WithContext(context.WithoutCancel(ctx)).First(&job, "uuid = ?", expected.jobID).Error; err == nil && job.Attempt < job.MaxAttempts {
			now := time.Now().UTC()
			retryMessage := message + "；系统将自动重试"
			updateContext, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
			defer cancel()
			updates := map[string]any{"message": retryMessage, "updated_at": now}
			if expected.status == model.PipelineRunRunning {
				updates["stage"] = "retrying"
			}
			result := s.db.WithContext(updateContext).Model(&model.PipelineRun{}).
				Where("stage <> ?", stoppingStage).
				Where("uuid = ? AND execution_job_id = ? AND current_node_id = ? AND status = ?",
					expected.runID, expected.jobID, expected.nodeID, expected.status).Updates(updates)
			if result.Error == nil && result.RowsAffected == 1 {
				s.appendRunLog(updateContext, expected.runID, "retrying", "warning", retryMessage)
				return &buildTaskExecutionError{cause: cause, retryable: true}
			}
			if result.Error != nil {
				cause = errors.Join(cause, result.Error)
			}
		}
	}
	failed := s.failExecution(ctx, expected, message, cause)
	return &buildTaskExecutionError{cause: failed, retryable: false}
}

func transientBuildError(err error) bool {
	var advanceError *completedBuildAdvanceError
	if errors.As(err, &advanceError) {
		return true
	}
	if dockerengine.IsRetryableBuildError(err) {
		return true
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return true
	}
	var networkError net.Error
	return errors.As(err, &networkError) && (networkError.Timeout() || networkError.Temporary())
}

func (s *Service) loadBuildExecution(ctx context.Context, payload BuildTaskPayload, jobID string) (*buildExecutionContext, error) {
	if payload.PipelineRunID == "" || payload.WorkflowNodeID == "" || jobID == "" || s.repositories == nil {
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
	if run.CurrentNodeID == payload.WorkflowNodeID && (run.Stage == "task_succeeded" || run.Status == model.PipelineRunSucceeded) {
		return nil, errPipelineExecutionComplete
	}
	if run.Status != model.PipelineRunRunning || run.CurrentNodeID != payload.WorkflowNodeID {
		return nil, ErrInvalidWorkflowTransition
	}
	snapshot, err := parseWorkflowSnapshot(&run)
	if err != nil {
		return nil, err
	}
	node, found := workflowFindNode(snapshot.Source, snapshot.Stages, payload.WorkflowNodeID)
	if !found || (node.Type != model.WorkflowNodeBuild && node.Type != model.WorkflowNodeShell) {
		return nil, ErrPipelineExecutionConfig
	}
	result := &buildExecutionContext{run: run, node: node, snapshot: *snapshot}
	if err := s.db.WithContext(ctx).First(&result.application, "uuid = ? AND is_active = ?", run.ApplicationID, true).Error; err != nil {
		return nil, err
	}
	if err := s.db.WithContext(ctx).First(&result.component, "pipeline_run_id = ?", run.ID).Error; err != nil {
		return nil, err
	}
	if node.Type == model.WorkflowNodeBuild {
		plan, ok := snapshot.BuildPlans[node.ID]
		if !ok || plan.ID == "" || plan.ID != node.Config.BuildPlanID {
			return nil, ErrPipelineExecutionConfig
		}
		platform, platformErr := workflowBuildPlatform(*snapshot, node.ID, plan)
		if platformErr != nil {
			return nil, platformErr
		}
		plan.Platform = platform
		result.plan = plan
	}
	return result, nil
}

// workflowBuildPlatform 优先采用本次运行冻结的构建平台；旧快照缺少该字段时沿用原解析规则。
// 遇到下一次构建即停止，避免把后续独立制品的部署架构错误合并到当前制品。
func workflowBuildPlatform(snapshot workflowSnapshot, buildNodeID string, plan workflowBuildPlanSnapshot) (string, error) {
	tasks := workflowTasks(snapshot.Stages)
	buildIndex := -1
	for index := range tasks {
		if tasks[index].ID == buildNodeID {
			buildIndex = index
			break
		}
	}
	if buildIndex < 0 {
		return "", ErrPipelineExecutionConfig
	}
	if plan.Kind == model.BuildPlanDockerfile && plan.Platform != "" {
		platform, platforms, err := dockerengine.NormalizeBuildPlatforms(plan.Platform)
		if err != nil || (len(platforms) > 1 && plan.ImageRegistryID == "") {
			return "", ErrPipelineExecutionConfig
		}
		return platform, nil
	}
	platformSet := make(map[string]struct{}, 2)
	for index := buildIndex + 1; index < len(tasks); index++ {
		if tasks[index].Type == model.WorkflowNodeBuild && snapshot.ExecutionVersion < 2 {
			break
		}
		if tasks[index].Type != model.WorkflowNodeDeploy {
			continue
		}
		// 独立镜像配置不再绑定构建制品，构建平台仍覆盖后续 Docker 部署主机。
		independentImages := snapshot.IndependentDeploymentImages && plan.Kind == model.BuildPlanDockerfile && model.RequiresDeploymentRegistry(snapshot.DeploymentPlans[tasks[index].ID].Kind)
		if snapshot.ExecutionVersion >= 2 && !independentImages {
			sources, err := artifactSources(snapshot.Stages)
			if err != nil {
				return "", err
			}
			sourceID := sources[tasks[index].ID]
			dependsOnBuild := sourceID == buildNodeID
			for _, dependency := range tasks[index].Config.ArtifactNodeIDs {
				dependsOnBuild = dependsOnBuild || dependency == buildNodeID
			}
			for _, upstream := range tasks {
				if upstream.ID == sourceID {
					for _, dependency := range upstream.Config.ArtifactNodeIDs {
						dependsOnBuild = dependsOnBuild || dependency == buildNodeID
					}
				}
			}
			if !dependsOnBuild {
				continue
			}
		}
		target, exists := snapshot.DeploymentTargets[tasks[index].ID]
		if !exists {
			return "", ErrPipelineExecutionConfig
		}
		architectures := target.Architectures
		if len(architectures) == 0 {
			architectures = []model.HostArchitecture{target.Architecture}
		}
		for _, architecture := range architectures {
			platform := architecture.OCIPlatform()
			if platform == "" {
				return "", ErrPipelineExecutionConfig
			}
			platformSet[platform] = struct{}{}
		}
	}
	platforms := make([]string, 0, len(platformSet))
	for platform := range platformSet {
		platforms = append(platforms, platform)
	}
	sort.Strings(platforms)
	if len(platforms) > 1 && (plan.Kind != model.BuildPlanDockerfile || plan.ImageRegistryID == "") {
		return "", ErrPipelineExecutionConfig
	}
	return strings.Join(platforms, ","), nil
}

func (s *Service) executePipelineBuild(ctx context.Context, prepared *buildExecutionContext, workspace string) (*model.Artifact, error) {
	if s.artifacts == nil {
		return nil, ErrPipelineExecutionUnavailable
	}
	planJSON, err := json.Marshal(prepared.plan)
	if err != nil {
		return nil, ErrPipelineExecutionConfig
	}
	metadata := artifact.BuildMetadata{
		ProjectID: prepared.run.ProjectID, DepartmentID: prepared.run.DepartmentID,
		ApplicationID: prepared.application.ID, PipelineRunID: prepared.run.ID,
		RepositoryID: prepared.component.RepositoryID, WorkflowNodeID: prepared.node.ID,
		BuildPlanID: prepared.plan.ID, Ref: prepared.run.Ref, CommitSHA: prepared.run.CommitSHA,
		PlanSnapshot: string(planJSON), PlanDigest: sha256Digest(planJSON), CreatedBy: executionActor(prepared.run.CreatedBy),
	}
	switch prepared.plan.Kind {
	case model.BuildPlanScript:
		artifactPath := strings.TrimSpace(prepared.plan.ArtifactPath)
		outputDirectory := ""
		var buildDirectory *artifact.BuildDirectoryLease
		if artifactPath != "" {
			buildDirectory, err = s.artifacts.AcquireBuildDirectory("edo-script-output-")
			if err != nil {
				return nil, err
			}
			defer buildDirectory.Release()
			outputDirectory = buildDirectory.Directory
		}
		runtimeImage := effectiveBuildRuntimeImage(prepared.node.Config, prepared.plan)
		result, err := s.executePipelineShell(ctx, prepared, workspace, runtimeImage, prepared.plan.Script,
			prepared.plan.WorkingDirectory, prepared.plan.EnvironmentVariables,
			prepared.plan.TimeoutSeconds, "build", "构建", artifactPath, outputDirectory)
		if err != nil {
			return nil, err
		}
		if artifactPath == "" {
			s.appendRunLog(ctx, prepared.run.ID, "build", "success", "自定义构建已完成，本次构建未配置保存文件制品")
			return nil, nil
		}
		outputPath := result.ArtifactPath
		if len(prepared.node.Config.BuildOutputs) > 0 {
			outputPath, err = packageNamedOutputs(ctx, result.ArtifactPath, outputDirectory, prepared.node.Config.BuildOutputs)
			if err != nil {
				return nil, err
			}
		}
		outputInfo, err := os.Lstat(outputPath)
		if err != nil {
			return nil, err
		}
		metadata.ProducerKind = model.BuildRunProducerScript
		return s.artifacts.CreateFileFromPath(ctx, artifact.BuildOutputInput{
			BuildMetadata: metadata, SourcePath: outputPath,
			Name: artifactName(prepared.application.Name, prepared.run.CommitSHA, artifactPath, outputInfo.IsDir()),
		})
	case model.BuildPlanDockerfile:
		contextDirectory, dockerfile := prepared.plan.ContextPath, prepared.plan.DockerfilePath
		if !prepared.agent {
			if s.docker == nil {
				return nil, ErrPipelineExecutionUnavailable
			}
			contextDirectory, dockerfile, err = cicd.BuildPaths(workspace, contextDirectory, dockerfile)
			if err != nil {
				return nil, ErrInvalidBuildPlan
			}
		}
		metadata.ProducerKind = model.BuildRunProducerDockerfile
		var builder *dockerengine.BuilderLease
		if !prepared.agent && prepared.plan.ImageRegistryID != "" && s.docker.HasProjectBuilders(prepared.run.ProjectID) {
			if err = s.updateExecutionPhase(ctx, &prepared.run, "build", "正在等待项目构建器"); err != nil {
				return nil, err
			}
			waitCtx, cancel := context.WithTimeout(ctx, min(90*time.Second, time.Duration(prepared.plan.TimeoutSeconds)*time.Second))
			builder, err = s.docker.AcquireProjectBuilder(waitCtx, prepared.run.ProjectID)
			cancel()
			if err != nil {
				return nil, errors.Join(dockerengine.ErrProjectBuilderUnavailable, err)
			}
			defer builder.Release(nil)
			prepared.diagnosticRedactions = append(prepared.diagnosticRedactions, builder.ConnectionRedactions()...)
			s.appendRunLog(ctx, prepared.run.ID, "build", "info", "已分配项目构建器 #"+strconv.Itoa(builder.Number()))
		}
		buildArgs := effectiveDockerBuildArgs(prepared.node.Config, prepared.plan.BuildArgs)
		if len(prepared.snapshot.VariableBindings[prepared.node.ID]) > 0 {
			if err := s.requireDeliveryPermission(ctx, prepared.snapshot.AuthorityID, "delivery_variable.execute"); err != nil {
				return nil, err
			}
		}
		values, files, variableRedactions, variableErr := s.Delivery().ResolveVariables(ctx, prepared.run.ProjectID, prepared.run.Ref, prepared.snapshot.VariableBindings[prepared.node.ID])
		if variableErr != nil {
			return nil, variableErr
		}
		prepared.diagnosticRedactions = append(prepared.diagnosticRedactions, variableRedactions...)
		buildSecrets := maps.Clone(files)
		if buildSecrets == nil {
			buildSecrets = map[string]string{}
		}
		if buildArgs == nil {
			buildArgs = map[string]string{}
		}
		for _, binding := range prepared.snapshot.VariableBindings[prepared.node.ID] {
			if binding.Kind == "file" {
				continue
			}
			if binding.IsSecret {
				buildSecrets[binding.Name] = values[binding.Name]
			} else {
				buildArgs[binding.Name] = values[binding.Name]
			}
		}
		execution := &executionContext{run: prepared.run, node: prepared.node, application: prepared.application}
		var image string
		var auth dockerengine.RegistryAuth
		if prepared.plan.ImageRegistryID == "" {
			image, err = localExecutionImage(execution)
		} else {
			if err = s.db.WithContext(ctx).First(&execution.registry, "uuid = ? AND is_active = ?", prepared.plan.ImageRegistryID, true).Error; err != nil {
				return nil, err
			}
			execution.component.ImageRegistryID = execution.registry.ID
			image, auth, err = s.executionImage(ctx, execution)
		}
		if err != nil {
			return nil, err
		}
		prepared.diagnosticRedactions = append(prepared.diagnosticRedactions, composeRegistryLogRedactions(auth)...)
		imageValue := image
		if !prepared.snapshot.ImageTagIncludesName {
			imageValue, err = executionNodeImageTag(execution)
			if err != nil {
				return nil, err
			}
		}
		for key, value := range buildArgs {
			buildArgs[key] = expandPipelineBuildArgument(value, prepared.run, imageValue)
		}

		options := dockerengine.BuildOptions{
			Pull: prepared.plan.Pull, CacheEnabled: prepared.plan.CacheEnabled,
			TargetStage: prepared.plan.TargetStage, Platform: prepared.plan.Platform,
			BuildArgs: buildArgs, Secrets: buildSecrets,
			Labels: map[string]string{
				"io.edo.application.id":  prepared.application.ID,
				"io.edo.pipeline.run.id": prepared.run.ID,
				"io.edo.commit":          prepared.run.CommitSHA,
			},
		}
		if options.Platform != "" {
			s.appendRunLog(ctx, prepared.run.ID, "build", "info", "本次镜像构建平台："+options.Platform)
		}
		timeout := time.Duration(prepared.plan.TimeoutSeconds) * time.Second
		if prepared.plan.ImageRegistryID == "" {
			output := s.newBuildLogWriter(ctx, prepared.run.ID, "build", append(sensitiveVariableValues(buildArgs), variableRedactions...)...)
			defer output.Close()
			if err := s.updateExecutionPhase(ctx, &prepared.run, "build", "正在构建本地 OCI 镜像 "+image); err != nil {
				return nil, err
			}
			if err := s.requirePipelineExecutionPermission(ctx, prepared.run, prepared.snapshot); err != nil {
				return nil, err
			}
			builtImage, err := s.docker.BuildLocalArtifactWithOptions(ctx, contextDirectory, dockerfile, image, options, timeout, output)
			if err != nil {
				return nil, err
			}
			return s.artifacts.CreateImage(ctx, artifact.ImageInput{
				BuildMetadata: metadata, Name: image, StorageKind: model.ArtifactStorageKindDockerDaemon,
				Digest: builtImage.ImageID, ImageRef: image, RuntimeID: dockerengine.LocalEndpointID,
				LocalImageID: builtImage.ImageID, SizeBytes: builtImage.SizeBytes,
			})
		}
		redactions := append(sensitiveVariableValues(buildArgs), variableRedactions...)
		if builder != nil {
			redactions = append(redactions, builder.ConnectionRedactions()...)
		}
		if auth.Credential != "" {
			redactions = append(redactions, auth.Credential)
		}
		output := s.newBuildLogWriter(ctx, prepared.run.ID, "build", redactions...)
		defer output.Close()
		if err := s.updateExecutionPhase(ctx, &prepared.run, "build", "正在构建并推送 OCI 镜像 "+image); err != nil {
			return nil, err
		}
		if err := s.requirePipelineExecutionPermission(ctx, prepared.run, prepared.snapshot); err != nil {
			return nil, err
		}
		var builtImage dockerengine.BuiltImage
		if prepared.agent {
			var res buildagent.Result
			res, err = s.executeOnAgent(ctx, prepared, buildagent.Work{
				Out: output, Definition: buildagent.Definition{
					ContextPath: contextDirectory,
					Image:       image, Dockerfile: dockerfile, Registry: auth, Options: options, Timeout: timeout,
				},
			})
			builtImage = res.Image
		} else {
			build := s.docker.BuildAndPushArtifactWithOptions
			if builder != nil {
				build = builder.BuildAndPushArtifactWithOptions
			}
			builtImage, err = build(ctx, contextDirectory, dockerfile, image, auth, options, timeout, output)
		}
		if builder != nil {
			builder.Release(err)
			if err != nil {
				return nil, errors.Join(errProjectBuild, err)
			}
		}
		if err != nil {
			return nil, err
		}
		return s.artifacts.CreateImage(ctx, artifact.ImageInput{
			BuildMetadata: metadata, Name: image, StorageKind: model.ArtifactStorageKindRegistry,
			ImageRef: builtImage.ImageRef, ImageRegistryID: execution.registry.ID, SizeBytes: builtImage.SizeBytes,
		})
	default:
		return nil, ErrPipelineExecutionConfig
	}
}

func effectiveBuildRuntimeImage(config model.WorkflowNodeConfig, plan workflowBuildPlanSnapshot) string {
	image := strings.TrimSpace(plan.RuntimeImage)
	if config.InlineBuild == nil {
		if override := strings.TrimSpace(config.RuntimeImage); override != "" {
			return override
		}
	} else if image == "" && plan.Workspace {
		// 旧工作区快照未复制运行镜像，内联任务仍保留当时的配置。
		image = strings.TrimSpace(config.InlineBuild.RuntimeImage)
	}
	if image == "" && plan.Workspace {
		return model.DefaultRuntimeImage
	}
	return image
}

func expandPipelineBuildArgument(value string, run model.PipelineRun, imageReference ...string) string {
	image := pipelineGitTag(run)
	if len(imageReference) > 0 {
		image = imageReference[0]
	}
	return strings.NewReplacer(
		"${EDO_IMAGE_TAG}", image,
		"${EDO_GIT_TAG}", pipelineGitTag(run),
		"${EDO_COMMIT_SHA}", run.ShortCommitSHA(),
		"${EDO_GIT_REF}", run.Ref,
		"${EDO_PIPELINE_RUN_ID}", run.ID,
		"${EDO_APPLICATION_ID}", run.ApplicationID,
	).Replace(value)
}

func effectiveDockerBuildArgs(config model.WorkflowNodeConfig, configured map[string]string) map[string]string {
	result := maps.Clone(configured)
	argument := workflowRuntimeBuildArg(config.ToolchainLanguage)
	if argument == "" || config.ToolchainVersion == "" {
		return result
	}
	if result == nil {
		result = make(map[string]string, 1)
	}
	result[argument] = config.ToolchainVersion
	return result
}

func (s *Service) executePipelineShell(
	ctx context.Context,
	prepared *buildExecutionContext,
	workspace, runtimeImage, script, workingDirectory string,
	environment map[string]string,
	timeoutSeconds int,
	stage, outputName, artifactPath, outputDirectory string,
) (dockerengine.ScriptContainerResult, error) {
	workspaceBuild := prepared.node.Type == model.WorkflowNodeBuild && prepared.plan.Workspace
	if s.scriptRunner == nil && !workspaceBuild && !prepared.agent {
		return dockerengine.ScriptContainerResult{}, ErrPipelineExecutionUnavailable
	}
	if strings.TrimSpace(script) == "" || timeoutSeconds < 30 || timeoutSeconds > 7200 ||
		!validScriptEnvironmentVariables(environment) {
		return dockerengine.ScriptContainerResult{}, ErrPipelineExecutionConfig
	}
	if !prepared.agent {
		directory, err := secureWorkspacePath(workspace, workingDirectory)
		if err != nil {
			return dockerengine.ScriptContainerResult{}, err
		}
		info, err := os.Stat(directory)
		if err != nil || !info.IsDir() {
			return dockerengine.ScriptContainerResult{}, ErrPipelineExecutionConfig
		}
	}
	if err := s.updateExecutionPhase(ctx, &prepared.run, stage, "正在执行“"+prepared.node.Name+"”"); err != nil {
		return dockerengine.ScriptContainerResult{}, err
	}
	if len(prepared.snapshot.VariableBindings[prepared.node.ID]) > 0 {
		if err := s.requireDeliveryPermission(ctx, prepared.snapshot.AuthorityID, "delivery_variable.execute"); err != nil {
			return dockerengine.ScriptContainerResult{}, err
		}
	}
	injected, files, redactions, variableErr := s.Delivery().ResolveVariables(ctx, prepared.run.ProjectID, prepared.run.Ref, prepared.snapshot.VariableBindings[prepared.node.ID])
	if variableErr != nil {
		return dockerengine.ScriptContainerResult{}, variableErr
	}
	prepared.diagnosticRedactions = append(prepared.diagnosticRedactions, redactions...)
	prepared.diagnosticRedactions = append(prepared.diagnosticRedactions, sensitiveVariableValues(injected)...)
	environment = maps.Clone(environment)
	if environment == nil {
		environment = map[string]string{}
	}
	for key, value := range injected {
		environment[key] = value
	}
	redactions = append(redactions, sensitiveVariableValues(environment)...)
	var reportPaths []string
	if err := cicd.ValidateReportConfig(prepared.node.Config.Reports); err != nil {
		return dockerengine.ScriptContainerResult{}, err
	}
	for _, config := range prepared.node.Config.Reports {
		reportPaths = append(reportPaths, config.Paths...)
	}
	cacheKey, cacheRoot, cacheOutput := "", "", ""
	if workspaceBuild && prepared.agent {
		if !dockerengine.ValidRuntimeImage(runtimeImage) {
			s.logger.WarnContext(ctx, "自定义构建运行镜像无效", "operation", "build_runtime_image", "node_id", prepared.node.ID, "run_id", prepared.run.ID, "err", errBuildRuntimeImage)
			return dockerengine.ScriptContainerResult{}, errBuildRuntimeImage
		}
		s.appendRunLog(ctx, prepared.run.ID, stage, "info", "自定义构建运行镜像 "+runtimeImage)
	} else if workspaceBuild {
		runtimeImage = workspaceBuildCacheIdentity()
	}
	if err := cicd.ValidateCache(prepared.node.Config.Cache); err != nil {
		return dockerengine.ScriptContainerResult{}, err
	}
	if config := prepared.node.Config.Cache; config != nil && !prepared.agent {
		if s.artifacts == nil {
			return dockerengine.ScriptContainerResult{}, ErrPipelineExecutionUnavailable
		}
		key, keyErr := cicd.CacheKey(ctx, prepared.run.ProjectID, prepared.component.RepositoryID, prepared.plan.Platform, runtimeImage, workspace, *config)
		if keyErr != nil {
			return dockerengine.ScriptContainerResult{}, keyErr
		}
		cacheKey = key
		cacheLease, leaseErr := s.artifacts.AcquireDependencyCache()
		if leaseErr != nil {
			return dockerengine.ScriptContainerResult{}, leaseErr
		}
		defer cacheLease.Release()
		cacheRoot = cacheLease.Directory
		export, exportErr := s.artifacts.AcquireBuildDirectory("edo-cache-output-")
		if exportErr != nil {
			return dockerengine.ScriptContainerResult{}, exportErr
		}
		defer export.Release()
		cacheOutput = export.Directory
		hit, restoreErr := cicd.RestoreCache(cacheRoot, cacheKey, workspace, *config)
		if restoreErr != nil {
			s.logger.Warn("恢复依赖缓存失败", "operation", "pipeline_cache_restore", "run_id", prepared.run.ID, "err", restoreErr)
			return dockerengine.ScriptContainerResult{}, cicd.ErrInvalidCache
		}
		if hit {
			s.appendRunLog(ctx, prepared.run.ID, stage, "info", "已恢复当前项目的依赖缓存")
		} else {
			s.appendRunLog(ctx, prepared.run.ID, stage, "info", "未命中依赖缓存，将在任务成功后保存")
		}
	}
	output := s.newExecutionLogStreams(ctx, prepared.run.ID, stage, outputName, redactions...)
	defer output.Close()
	// 变量、依赖缓存和运行环境准备结束后，不沿用开始检出时的授权。
	if err := s.requirePipelineExecutionPermission(ctx, prepared.run, prepared.snapshot); err != nil {
		return dockerengine.ScriptContainerResult{}, err
	}
	systemEnvironment := pipelineCommandEnvironment(prepared)
	upstream, err := s.upstreamArtifactsJSON(ctx, prepared)
	if err != nil {
		s.logger.Error("读取流水线上游制品清单失败", "operation", "pipeline_upstream_artifacts", "pipeline_run_id", prepared.run.ID, "node_id", prepared.node.ID, "err", err)
		return dockerengine.ScriptContainerResult{}, ErrPipelineExecutionConfig
	}
	systemEnvironment["EDO_UPSTREAM_ARTIFACTS_JSON"] = upstream
	run := runWorkspaceBuild
	if prepared.agent {
		run = func(taskCtx context.Context, input dockerengine.ScriptContainerInput) (dockerengine.ScriptContainerResult, error) {
			r, err := s.executeOnAgent(taskCtx, prepared, buildagent.Work{Definition: buildagent.Definition{Script: &input, Timeout: input.Timeout, Cache: prepared.node.Config.Cache}})
			return r.Script, err
		}
	} else if !workspaceBuild {
		run = s.scriptRunner.RunScriptContainer
	} else {
		s.appendRunLog(ctx, prepared.run.ID, stage, "info", "在本次任务的独立工作区执行，使用 EDO 所在环境已有工具链")
	}
	result, err := run(ctx, dockerengine.ScriptContainerInput{
		NamedOutputs: func() []dockerengine.ScriptOutput {
			if prepared.node.Type != model.WorkflowNodeBuild {
				return nil
			}
			result := []dockerengine.ScriptOutput{}
			for _, o := range prepared.node.Config.BuildOutputs {
				result = append(result, dockerengine.ScriptOutput{Name: o.Name, Paths: o.Paths})
			}
			return result
		}(),
		Image:            runtimeImage,
		Platform:         prepared.plan.Platform,
		Script:           script,
		SourceDirectory:  workspace,
		WorkingDirectory: workingDirectory,
		ArtifactPath:     artifactPath,
		OutputDirectory:  outputDirectory,
		Environment:      environment,
		FileVariables:    files, ReportPaths: reportPaths,
		CacheOutputDirectory: cacheOutput,
		CachePaths: func() []string {
			if prepared.node.Config.Cache != nil {
				return prepared.node.Config.Cache.Paths
			}
			return nil
		}(),
		SystemEnvironment: systemEnvironment,
		Labels: map[string]string{
			"io.edo.application.id":   prepared.application.ID,
			"io.edo.pipeline.run.id":  prepared.run.ID,
			"io.edo.workflow.node.id": prepared.node.ID,
			"io.edo.commit":           prepared.run.CommitSHA,
		},
		Timeout: time.Duration(timeoutSeconds) * time.Second,
		Stdout:  output,
		Stderr:  output.Stderr(),
	})
	if err == nil && cacheKey != "" {
		if cacheErr := cicd.SaveCache(cacheRoot, cacheKey, result.CachePaths); cacheErr != nil {
			s.logger.Warn("保存依赖缓存失败", "operation", "pipeline_cache_save", "run_id", prepared.run.ID, "err", cacheErr)
			s.appendRunLog(ctx, prepared.run.ID, stage, "warning", "依赖缓存未保存，本次任务结果不受影响")
		}
	}
	if ctx.Err() != nil {
		return result, errors.Join(err, ctx.Err())
	}
	reportErr := s.Delivery().SaveReports(context.WithoutCancel(ctx), prepared.run, prepared.node.ID, prepared.node.Config.Reports, result.Reports, redactions)
	if reportErr != nil {
		return result, errors.Join(err, reportErr)
	}
	if err != nil {
		return result, err
	}
	if result.ImageID != "" {
		s.appendRunLog(ctx, prepared.run.ID, stage, "info", "脚本运行镜像已固定为 "+result.ImageID)
	}
	return result, nil
}

func (s *Service) executeOnAgent(ctx context.Context, p *buildExecutionContext, w buildagent.Work) (buildagent.Result, error) {
	if err := s.updateExecutionPhase(ctx, &p.run, "agent_waiting", "正在等待项目内可用的构建机"); err != nil {
		return buildagent.Result{}, err
	}
	w.Start = func(name string) error {
		if err := s.requirePipelineExecutionPermission(ctx, p.run, p.snapshot); err != nil {
			return err
		}
		return s.updateExecutionPhase(ctx, &p.run, "agent_running", "已分配构建机 "+name)
	}
	w.Checkout = func(taskCtx context.Context, bindings []string) (*repository.AgentSource, *repository.CheckoutLease, error) {
		source, lease, err := s.repositories.PrepareAgentCheckout(credential.WithApplication(taskCtx, &p.application),
			p.run.ProjectID, p.component.RepositoryID, pipelineRunCheckoutRef(p.run), p.run.CommitSHA, p.run.ID+":"+p.node.ID, bindings)
		if err != nil {
			s.logger.ErrorContext(taskCtx, "准备构建机源码失败", "operation", "pipeline_agent_checkout", "run_id", p.run.ID, "repository_id", p.component.RepositoryID, "err", err)
			s.appendRunLog(taskCtx, p.run.ID, "checkout", "error", cmp.Or(repository.RemoteErrorMessage(err), "获取代码失败，请检查仓库连接、应用凭据授权和所选 Commit"))
			return nil, nil, err
		}
		if lease != nil {
			if err := s.requirePipelineExecutionPermission(taskCtx, p.run, p.snapshot); err != nil {
				lease.Release()
				return nil, nil, err
			}
			s.appendRunLog(taskCtx, p.run.ID, "checkout", "info", "仓库未配置构建机直连，已由控制面检出固定提交并传输源码")
		} else {
			s.appendRunLog(taskCtx, p.run.ID, "checkout", "info", "由构建机检出固定提交 "+p.run.ShortCommitSHA())
		}
		return source, lease, nil
	}
	r, err := s.agents.Execute(ctx, p.run.ProjectID, w)
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) {
			s.appendRunLog(ctx, p.run.ID, "build", "error", "构建机等待或执行超时，请检查在线状态、目标架构和可用并发")
		}
		return r, errors.Join(errProjectBuild, err)
	}
	if err = s.requirePipelineExecutionPermission(ctx, p.run, p.snapshot); err != nil {
		return buildagent.Result{}, err
	}
	return r, nil
}

func sensitiveVariableValues(values map[string]string) []string {
	return envtext.SensitiveValues(values)
}

func pipelineCommandEnvironment(prepared *buildExecutionContext) map[string]string {
	environment := map[string]string{
		"EDO_PIPELINE_RUN_ID": prepared.run.ID,
		"EDO_APPLICATION_ID":  prepared.application.ID,
		"EDO_GIT_REF":         prepared.run.Ref,
		"EDO_COMMIT_SHA":      prepared.run.ShortCommitSHA(),
		"EDO_GIT_TAG":         pipelineGitTag(prepared.run),
	}
	imageTag := pipelineGitTag(prepared.run)
	if prepared.plan.Kind == model.BuildPlanDockerfile {
		imageTag, _ = executionNodeImageTag(&executionContext{run: prepared.run, node: prepared.node, application: prepared.application})
	}
	if imageTag != "" && !prepared.snapshot.ImageTagIncludesName {
		environment["EDO_IMAGE_TAG"] = imageTag
	}
	if prepared.plan.Platform != "" {
		environment["EDO_TARGET_PLATFORM"] = prepared.plan.Platform
		if strings.HasPrefix(prepared.plan.Platform, "linux/") && !strings.Contains(prepared.plan.Platform, ",") {
			architecture := strings.TrimPrefix(prepared.plan.Platform, "linux/")
			environment["EDO_TARGET_ARCH"] = architecture
			if prepared.node.Config.ToolchainLanguage == workflowPresetGo {
				environment["EDO_GOOS"], environment["EDO_GOARCH"] = "linux", architecture
				environment["GOOS"], environment["GOARCH"] = "linux", architecture
			}
		}
	}
	return environment
}

func secureWorkspacePath(workspace, relative string) (string, error) {
	path, err := cicd.WorkspacePath(workspace, relative)
	if errors.Is(err, cicd.ErrInvalidWorkspace) {
		return "", ErrPipelineExecutionConfig
	}
	return path, err
}

func (s *Service) completeBuildExecution(ctx context.Context, prepared *buildExecutionContext, produced *model.Artifact) error {
	if prepared.run.NodeExecution {
		return s.completeNodeExecution(ctx, prepared.run, prepared.node, produced, nil)
	}
	_, hasNext, terminal := workflowNextNode(prepared.snapshot.Source, prepared.snapshot.Stages, prepared.node.ID)
	if !hasNext && !terminal {
		return ErrInvalidWorkflowTransition
	}
	status, stage := model.PipelineRunReady, "task_succeeded"
	componentStatus := model.PipelineRunRepositoryReady
	if !hasNext {
		status, stage, componentStatus = model.PipelineRunSucceeded, "completed", model.PipelineRunRepositorySucceeded
	}
	message := "当前任务：" + prepared.node.Name + "；状态：已完成"
	updates := map[string]any{"status": status, "stage": stage, "message": message, "updated_at": time.Now().UTC()}
	if produced != nil {
		updates["artifact_id"] = produced.ID
		if produced.Kind == model.ArtifactKindOCIImage {
			updates["image"] = produced.ImageRef
		}
	}
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		result := tx.Model(&model.PipelineRun{}).
			Where("stage <> ?", stoppingStage).
			Where("uuid = ? AND execution_job_id = ? AND status = ?", prepared.run.ID, prepared.run.ExecutionJobID, model.PipelineRunRunning).
			Updates(updates)
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected != 1 {
			return ErrInvalidWorkflowTransition
		}
		return tx.Model(&model.PipelineRunRepository{}).Where("pipeline_run_id = ?", prepared.run.ID).
			Updates(map[string]any{"status": componentStatus, "updated_at": time.Now().UTC()}).Error
	})
	if err != nil {
		return err
	}
	s.appendRunLog(ctx, prepared.run.ID, stage, "success", message)
	if !hasNext {
		s.notifyWorkflowNode(ctx, &prepared.run, prepared.node, workflowNotificationSucceeded, message)
		return nil
	}
	advanceContext, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	_, err = s.AdvanceRun(advanceContext, prepared.run.ID, prepared.run.CreatedBy, "")
	if err != nil {
		return &completedBuildAdvanceError{cause: err}
	}
	s.notifyWorkflowNode(ctx, &prepared.run, prepared.node, workflowNotificationSucceeded, message)
	return nil
}

func executionActor(actor string) string {
	actor = strings.TrimSpace(actor)
	if actor == "" {
		return "system"
	}
	return actor
}

func sha256Digest(payload []byte) string {
	digest := sha256.Sum256(payload)
	return "sha256:" + hex.EncodeToString(digest[:])
}

func artifactName(applicationName, commit, artifactPath string, directory bool) string {
	commit = strings.TrimSpace(commit)
	if len(commit) > 12 {
		commit = commit[:12]
	}
	extension := filepath.Ext(strings.TrimSpace(artifactPath))
	if directory {
		extension = ".tar.gz"
	}
	return strings.TrimSpace(applicationName) + "-" + commit + extension
}
