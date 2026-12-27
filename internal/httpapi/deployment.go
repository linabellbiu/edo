package httpapi

import (
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"

	"edo/internal/access"
	"edo/internal/database"
	"edo/internal/deployment"
	"edo/internal/dockerengine"
	"edo/internal/kube"
	"edo/internal/model"
	"edo/internal/pipeline"
)

type deploymentHandler struct {
	service   *deployment.Service
	access    *access.Service
	pipelines *pipeline.Service
	logger    *slog.Logger
}

type deploymentTargetRequest struct {
	HostIDs          []string                 `json:"host_ids" binding:"omitempty,max=100,dive,required,max=36"`
	Name             string                   `json:"name" binding:"required,max=128"`
	Description      string                   `json:"description" binding:"max=500"`
	Platform         model.DeploymentPlatform `json:"platform" binding:"required,max=16"`
	EnvironmentID    string                   `json:"environment_id" binding:"max=36"`
	HostID           string                   `json:"host_id" binding:"max=36"`
	RuntimeID        string                   `json:"runtime_id" binding:"max=36"`
	WorkingDirectory string                   `json:"working_directory" binding:"max=1024"`
	Namespace        string                   `json:"namespace" binding:"max=253"`
	WorkloadName     string                   `json:"workload_name" binding:"max=253"`
	ContainerName    string                   `json:"container_name" binding:"max=253"`
	RolloutTimeout   int                      `json:"rollout_timeout" binding:"omitempty,min=30,max=3600"`
}

type deploymentScaleRequest struct {
	Replicas *int32 `json:"replicas" binding:"required,min=0,max=1000"`
}

type deploymentInstanceControlRequest struct {
	RestartScript  string `json:"restart_script" binding:"max=262144"`
	StopScript     string `json:"stop_script" binding:"max=262144"`
	TimeoutSeconds int    `json:"timeout_seconds" binding:"required,min=30,max=3600"`
}

func (h deploymentHandler) list(c *gin.Context) {
	limit, _ := strconv.Atoi(c.DefaultQuery("limit", "50"))
	var records []model.DeploymentRecord
	var err error
	if pipelineRunID := c.Query("pipeline_run_id"); pipelineRunID != "" {
		records, err = h.service.ListForPipelineRun(c.Request.Context(), pipelineRunID, limit)
	} else {
		records, err = h.service.List(c.Request.Context(), limit)
	}
	if err != nil {
		h.logger.Error("查询发布记录失败", "operation", "deployment_list", "request_id", requestIDFrom(c),
			"pipeline_run_id", c.Query("pipeline_run_id"), "err", err)
		if errors.Is(err, deployment.ErrInvalidDeploymentState) {
			writeError(c, http.StatusBadRequest, "invalid_pipeline_run", "流水线运行标识无效")
			return
		}
		writeInternalError(c)
		return
	}
	c.JSON(http.StatusOK, gin.H{"deployments": records})
}

func (h deploymentHandler) locations(c *gin.Context) {
	actor, _ := currentUser(c)
	records, err := h.service.ListApplicationLocations(deployment.WithLocationReader(c.Request.Context(), actor))
	if err != nil {
		h.logger.ErrorContext(c.Request.Context(), "读取应用部署位置失败", "operation", "deployment_locations", "request_id", requestIDFrom(c), "err", err)
		writeInternalError(c)
		return
	}
	c.JSON(http.StatusOK, gin.H{"deployments": records})
}

func (h deploymentHandler) setLocationLabel(c *gin.Context) {
	// 空串表示未命名或清除名称，缺少字段时无法核对修改前后的值。
	var request struct {
		Label         *string `json:"location_label" binding:"required"`
		PreviousLabel *string `json:"previous_label" binding:"required"`
	}
	if err := c.ShouldBindJSON(&request); err != nil {
		h.logger.WarnContext(c.Request.Context(), "部署位置名称参数无效", "operation", "deployment_location_label_bind",
			"request_id", requestIDFrom(c), "deployment_id", c.Param("id"), "err", err)
		writeError(c, http.StatusBadRequest, "invalid_location_label", "请提供部署位置的原名称和新名称")
		return
	}
	actor, _ := currentUser(c)
	ctx := deployment.WithLocationReader(c.Request.Context(), actor)
	if err := h.service.SetLocationLabel(ctx, c.Param("id"), *request.Label, *request.PreviousLabel); err != nil {
		h.writeRuntimeError(c, "deployment_location_label_update", err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"location_label": strings.TrimSpace(*request.Label)})
}

func (h deploymentHandler) rollback(c *gin.Context) {
	actor, _ := currentUser(c)
	var request deployment.RollbackConfirmation
	if err := c.ShouldBindJSON(&request); err != nil && !errors.Is(err, io.EOF) {
		h.logger.Warn("镜像回退确认参数无效", "operation", "deployment_rollback_bind", "request_id", requestIDFrom(c), "deployment_id", c.Param("id"), "err", err)
		writeError(c, http.StatusBadRequest, "invalid_rollback_confirmation", "请重新确认镜像回退信息")
		return
	}
	record, err := h.service.RollbackChecked(c.Request.Context(), c.Param("id"), actor.ID, request)
	if err != nil {
		h.writeDeploymentError(c, "deployment_rollback", err)
		return
	}
	setAuditResourceID(c, record.ID)
	c.JSON(http.StatusAccepted, gin.H{"deployment": record})
}

func (h deploymentHandler) rollbackPreview(c *gin.Context) {
	preview, err := h.service.RollbackPreview(c.Request.Context(), c.Param("id"))
	if err != nil {
		h.writeDeploymentError(c, "deployment_rollback_preview", err)
		return
	}
	// 部署查看权不包含运行记录查看权。辅助查询失败时仍保留原来的回退预检。
	if actor, ok := currentUser(c); ok && h.pipelines != nil && h.access != nil && preview.ApplicationID != "" {
		allowed, checkErr := requestPermission(c, h.access, actor, "pipeline_run.read")
		if checkErr != nil {
			h.logger.WarnContext(c.Request.Context(), "核对版本提交说明权限失败", "operation", "rollback_commit_access", "deployment_id", preview.SourceDeploymentID, "err", checkErr)
		} else if allowed {
			_ = h.pipelines.AttachRollbackCommits(c.Request.Context(), preview)
		}
	}
	c.JSON(http.StatusOK, gin.H{"rollback": preview})
}

func (h deploymentHandler) locationObservation(c *gin.Context) {
	observation, err := h.service.LocationObservation(c.Request.Context(), c.Param("id"))
	if err != nil {
		h.writeRuntimeError(c, "deployment_location_observation", err)
		return
	}
	c.JSON(http.StatusOK, observation)
}

func (h deploymentHandler) runtimeState(c *gin.Context) {
	minutes := deployment.DefaultRuntimeUsageMinutes
	query, err := url.ParseQuery(c.Request.URL.RawQuery)
	if values := query["usage_minutes"]; err != nil || len(values) > 1 {
		h.writeRuntimeError(c, "deployment_runtime_state", deployment.ErrRuntimeUsageMinutes)
		return
	} else if len(values) == 1 {
		minutes, err = strconv.Atoi(values[0])
		if err != nil || strconv.Itoa(minutes) != values[0] {
			h.writeRuntimeError(c, "deployment_runtime_state", deployment.ErrRuntimeUsageMinutes)
			return
		}
	}
	actor, _ := currentUser(c)
	state, snapshot, err := h.service.CachedRuntimeStateForUsage(deployment.WithLocationReader(c.Request.Context(), actor), c.Param("id"), minutes)
	if err != nil {
		h.writeRuntimeError(c, "deployment_runtime_state", err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"runtime": state, "snapshot": snapshot})
}

func (h deploymentHandler) runtimeConfiguration(c *gin.Context) {
	configuration, err := h.service.RuntimeConfiguration(c.Request.Context(), c.Param("id"))
	if err != nil {
		h.writeRuntimeError(c, "deployment_runtime_configuration_read", err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"configuration": configuration})
}

func (h deploymentHandler) saveRuntimeConfiguration(c *gin.Context) {
	var request deploymentInstanceControlRequest
	if err := c.ShouldBindJSON(&request); err != nil {
		writeError(c, http.StatusBadRequest, "invalid_runtime_configuration", deployment.ErrRuntimeControlInvalid.Error())
		return
	}
	actor, _ := currentUser(c)
	configuration, err := h.service.SaveRuntimeConfiguration(c.Request.Context(), c.Param("id"), actor.ID,
		deployment.InstanceControlConfigurationInput{
			RestartScript: request.RestartScript, StopScript: request.StopScript, TimeoutSeconds: request.TimeoutSeconds,
		})
	if err != nil {
		h.writeRuntimeError(c, "deployment_runtime_configuration_update", err)
		return
	}
	setAuditResourceID(c, c.Param("id"))
	c.JSON(http.StatusOK, gin.H{"configuration": configuration})
}

func (h deploymentHandler) restart(c *gin.Context) {
	h.controlRuntime(c, deployment.RuntimeControlInput{Action: "restart"})
}

func (h deploymentHandler) containerControlPreview(c *gin.Context) {
	actor, _ := currentUser(c)
	plan, err := h.service.ContainerControlPreview(c.Request.Context(), c.Param("id"), c.Param("container_id"), actor.ID, c.Query("action"))
	if err != nil {
		h.writeRuntimeError(c, "container_control_preview", err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"preview": plan})
}

func (h deploymentHandler) containerControl(c *gin.Context, action string) {
	setAuditResourceID(c, c.Param("container_id"))
	setAuditMetadata(c, map[string]any{"deployment_id": c.Param("id"), "container_id": c.Param("container_id")})
	var request deployment.ContainerControlConfirmation
	if err := c.ShouldBindJSON(&request); err != nil {
		h.logger.Warn("容器运行操作确认参数无效", "operation", "container_control_validate", "deployment_id", c.Param("id"), "container_id", c.Param("container_id"), "action", action, "err", err)
		writeError(c, http.StatusBadRequest, "invalid_container_confirmation", deployment.ErrRuntimeControlInvalid.Error())
		return
	}
	actor, _ := currentUser(c)
	result, err := h.service.ControlContainer(c.Request.Context(), c.Param("id"), c.Param("container_id"), actor.ID, action, request)
	if result != nil && result.Plan != nil {
		ids := []string{}
		for _, container := range result.Plan.Containers {
			ids = append(ids, container.ID)
		}
		setAuditMetadata(c, map[string]any{"service": result.Plan.Service, "affected_container_ids": ids, "confirmation_digest": request.Digest, "effective_action": result.Plan.EffectiveAction, "configuration_files": result.Plan.ConfigurationFiles})
	}
	if err != nil {
		h.writeRuntimeError(c, "container_control_"+action, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"runtime": result.Runtime})
}

func (h deploymentHandler) stop(c *gin.Context) {
	h.controlRuntime(c, deployment.RuntimeControlInput{Action: "stop"})
}

func (h deploymentHandler) removeRuntime(c *gin.Context) {
	actor, _ := currentUser(c)
	if err := h.service.RemoveRuntime(c.Request.Context(), c.Param("id"), actor.ID); err != nil {
		h.writeRuntimeError(c, "deployment_runtime_remove", err)
		return
	}
	setAuditResourceID(c, c.Param("id"))
	c.Status(http.StatusNoContent)
}

func (h deploymentHandler) scale(c *gin.Context) {
	var request deploymentScaleRequest
	if err := c.ShouldBindJSON(&request); err != nil || request.Replicas == nil {
		writeError(c, http.StatusBadRequest, "invalid_runtime_scale", deployment.ErrRuntimeControlInvalid.Error())
		return
	}
	h.controlRuntime(c, deployment.RuntimeControlInput{Action: "scale", Replicas: request.Replicas})
}

func (h deploymentHandler) controlRuntime(c *gin.Context, input deployment.RuntimeControlInput) {
	actor, _ := currentUser(c)
	state, err := h.service.ControlRuntime(c.Request.Context(), c.Param("id"), actor.ID, input)
	if err != nil {
		h.writeRuntimeError(c, "deployment_runtime_"+input.Action, err)
		return
	}
	setAuditResourceID(c, c.Param("id"))
	c.JSON(http.StatusOK, gin.H{"runtime": state})
}

func (h deploymentHandler) writeRuntimeError(c *gin.Context, operation string, err error) {
	message := "部署实例运行操作失败"
	if operation == "deployment_runtime_state" || operation == "deployment_location_observation" {
		message = "读取部署实例运行状态失败"
	} else if operation == "deployment_location_label_update" {
		message = "修改部署位置名称失败"
	}
	h.logger.Warn(message, "operation", operation, "request_id", requestIDFrom(c),
		"deployment_id", c.Param("id"), "container_id", c.Param("container_id"), "err", err)
	switch {
	case errors.Is(err, deployment.ErrInvalidLocationLabel):
		writeError(c, http.StatusBadRequest, "invalid_location_label", deployment.ErrInvalidLocationLabel.Error())
	case errors.Is(err, deployment.ErrLocationLabelConflict):
		writeError(c, http.StatusConflict, "location_label_conflict", deployment.ErrLocationLabelConflict.Error())
	case errors.Is(err, deployment.ErrLocationLabelSave):
		writeError(c, http.StatusInternalServerError, "location_label_save_failed", deployment.ErrLocationLabelSave.Error())
	case operation == "deployment_location_label_update" && errors.Is(err, database.ErrProjectScope):
		writeError(c, http.StatusForbidden, "permission_denied", "没有执行此操作的权限")
	case errors.Is(err, deployment.ErrRuntimeUsageMinutes):
		writeError(c, http.StatusBadRequest, "invalid_usage_minutes", deployment.ErrRuntimeUsageMinutes.Error())
	case errors.Is(err, deployment.ErrContainerControlBusy):
		writeError(c, http.StatusConflict, "container_control_busy", deployment.ErrContainerControlBusy.Error())
	case errors.Is(err, deployment.ErrComposeLockUnavailable):
		writeError(c, http.StatusConflict, "compose_lock_unavailable", deployment.ErrComposeLockUnavailable.Error())
	case errors.Is(err, deployment.ErrContainerRecreateBaseline):
		writeError(c, http.StatusConflict, "container_recreate_baseline_changed", deployment.ErrContainerRecreateBaseline.Error())
	case errors.Is(err, dockerengine.ErrContainerControlChanged):
		writeError(c, http.StatusConflict, "container_control_changed", dockerengine.ErrContainerControlChanged.Error())
	case errors.Is(err, deployment.ErrExecutionAuthorization):
		writeError(c, http.StatusForbidden, "deployment_authorization_revoked", deployment.ErrExecutionAuthorization.Error())
	case errors.Is(err, deployment.ErrDeploymentNotFound):
		writeError(c, http.StatusNotFound, "deployment_not_found", deployment.ErrDeploymentNotFound.Error())
	case errors.Is(err, deployment.ErrDeploymentNotCurrent):
		writeError(c, http.StatusConflict, "deployment_not_current", deployment.ErrDeploymentNotCurrent.Error())
	case errors.Is(err, deployment.ErrRuntimeInstanceRemoved):
		writeError(c, http.StatusConflict, "runtime_instance_removed", deployment.ErrRuntimeInstanceRemoved.Error())
	case errors.Is(err, deployment.ErrLifecycleScriptRequired):
		writeError(c, http.StatusConflict, "lifecycle_script_required", deployment.ErrLifecycleScriptRequired.Error())
	case errors.Is(err, deployment.ErrRuntimeControlUnsupported):
		writeError(c, http.StatusUnprocessableEntity, "runtime_control_unsupported", deployment.ErrRuntimeControlUnsupported.Error())
	case errors.Is(err, deployment.ErrRuntimeControlInvalid):
		writeError(c, http.StatusBadRequest, "invalid_runtime_control", deployment.ErrRuntimeControlInvalid.Error())
	case errors.Is(err, deployment.ErrRuntimeStateUnavailable):
		writeError(c, http.StatusBadGateway, "runtime_state_unavailable", deployment.ErrRuntimeStateUnavailable.Error())
	case errors.Is(err, kube.ErrRBACForbidden), errors.Is(err, kube.ErrResourceForbidden):
		writeError(c, http.StatusForbidden, "runtime_state_forbidden", "没有查看此 Kubernetes 运行资源的权限")
	case errors.Is(err, kube.ErrResourceConflict):
		writeError(c, http.StatusConflict, "runtime_state_changed", "Kubernetes 工作负载已变化")
	case errors.Is(err, kube.ErrResourceNotFound), errors.Is(err, kube.ErrClusterNotFound):
		writeError(c, http.StatusNotFound, "runtime_state_missing", "Kubernetes 工作负载或集群不存在")
	case errors.Is(err, deployment.ErrRuntimeControlFailed):
		writeError(c, http.StatusBadGateway, "runtime_control_failed", deployment.ErrRuntimeControlFailed.Error())
	case errors.Is(err, deployment.ErrRuntimeRemovalFailed):
		writeError(c, http.StatusBadGateway, "runtime_removal_failed", deployment.ErrRuntimeRemovalFailed.Error())
	default:
		writeInternalError(c)
	}
}

func (h deploymentHandler) writeDeploymentError(c *gin.Context, operation string, err error) {
	h.logger.Warn("发布操作失败", "operation", operation, "request_id", requestIDFrom(c), "deployment_id", c.Param("id"), "err", err)
	switch {
	case errors.Is(err, deployment.ErrExecutionAuthorization):
		writeError(c, http.StatusForbidden, "deployment_authorization_revoked", deployment.ErrExecutionAuthorization.Error())
	case errors.Is(err, deployment.ErrTargetNotFound):
		writeError(c, http.StatusNotFound, "deployment_target_not_found", deployment.ErrTargetNotFound.Error())
	case errors.Is(err, deployment.ErrInvalidImage):
		writeError(c, http.StatusBadRequest, "invalid_image", deployment.ErrInvalidImage.Error())
	case errors.Is(err, deployment.ErrImmutableImageRequired):
		writeError(c, http.StatusBadRequest, "immutable_image_required", deployment.ErrImmutableImageRequired.Error())
	case errors.Is(err, deployment.ErrDeploymentNotFound):
		writeError(c, http.StatusNotFound, "deployment_not_found", deployment.ErrDeploymentNotFound.Error())
	case errors.Is(err, deployment.ErrInvalidDeploymentState):
		writeError(c, http.StatusConflict, "invalid_deployment_state", deployment.ErrInvalidDeploymentState.Error())
	case errors.Is(err, deployment.ErrRollbackUnavailable):
		writeError(c, http.StatusConflict, "rollback_unavailable", deployment.ErrRollbackUnavailable.Error())
	case errors.Is(err, deployment.ErrRollbackTargetChanged):
		writeError(c, http.StatusConflict, "rollback_target_changed", deployment.ErrRollbackTargetChanged.Error())
	case errors.Is(err, deployment.ErrCommandPipelineRequired):
		writeError(c, http.StatusConflict, "ssh_command_pipeline_required", deployment.ErrCommandPipelineRequired.Error())
	default:
		writeInternalError(c)
	}
}

func toDeploymentTargetInput(request deploymentTargetRequest) deployment.TargetInput {
	return deployment.TargetInput{
		Name: request.Name, Description: request.Description,
		Platform:      request.Platform,
		EnvironmentID: request.EnvironmentID, HostID: request.HostID, HostIDs: request.HostIDs,
		RuntimeID: request.RuntimeID, WorkingDirectory: request.WorkingDirectory,
		Namespace:    request.Namespace,
		WorkloadName: request.WorkloadName, ContainerName: request.ContainerName,
		RolloutTimeout: request.RolloutTimeout,
	}
}
