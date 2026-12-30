package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"edo/internal/access"
	"edo/internal/applifetime"
	"edo/internal/cicd"
	"edo/internal/configfile"
	"edo/internal/credential"
	"edo/internal/deployment"
	dnsmanager "edo/internal/dns"
	"edo/internal/infrastructure"
	"edo/internal/kube"
	"edo/internal/model"
	"edo/internal/pipeline"
	"edo/internal/realtime"
)

type pipelineHandler struct {
	dns        *dnsmanager.Service
	realtime   *realtime.Bus
	streamAuth func(*gin.Context) func() bool
	service    *pipeline.Service
	logger     *slog.Logger
}

type applicationRequest struct {
	Name                string                      `json:"name" binding:"required,max=128"`
	Description         string                      `json:"description" binding:"max=500"`
	RepositoryID        string                      `json:"repository_id" binding:"required,max=36"`
	WorkflowTemplateID  string                      `json:"workflow_template_id" binding:"max=36"`
	SourceWorkflow      *pipeline.WorkflowReference `json:"source_workflow"`
	EmptyWorkflow       bool                        `json:"empty_workflow"`
	PollIntervalSeconds int                         `json:"poll_interval_seconds" binding:"omitempty,oneof=3 5 10 60"`
}

type workflowCreateRequest struct {
	Name                     string `json:"name" binding:"max=128"`
	WorkflowTemplateID       string `json:"workflow_template_id" binding:"max=36"`
	PresetKey                string `json:"preset_key" binding:"max=32"`
	Draft                    bool   `json:"draft"`
	ComposePath              string `json:"compose_path" binding:"max=64"`
	ExpectedTemplateRevision uint64 `json:"expected_template_revision"`
}

type workflowRequest struct {
	ReusableDeploymentPlanName string                `json:"reusable_deployment_plan_name" binding:"max=128"`
	SaveOnly                   bool                  `json:"save_only"`
	TaskID                     string                `json:"task_id" binding:"max=64"`
	SchemaVersion              uint16                `json:"schema_version" binding:"required,eq=1"`
	Name                       string                `json:"name" binding:"required_without=TaskID,max=128"`
	Revision                   uint64                `json:"revision"`
	Activate                   bool                  `json:"activate"`
	Source                     model.WorkflowNode    `json:"source" binding:"required"`
	Stages                     []model.WorkflowStage `json:"stages" binding:"max=50"`
}

type workflowTemplateRequest struct {
	ReusableDeploymentPlanName string                `json:"reusable_deployment_plan_name" binding:"max=128"`
	SaveOnly                   bool                  `json:"save_only"`
	TaskID                     string                `json:"task_id" binding:"max=64"`
	SchemaVersion              uint16                `json:"schema_version" binding:"required,eq=1"`
	Name                       string                `json:"name" binding:"required_without=TaskID,max=128"`
	Description                string                `json:"description" binding:"max=500"`
	Revision                   uint64                `json:"revision"`
	Activate                   bool                  `json:"activate"`
	Source                     model.WorkflowNode    `json:"source" binding:"required"`
	Stages                     []model.WorkflowStage `json:"stages" binding:"max=50"`
}

type workflowTemplatePresetRequest struct {
	PresetKey      string `json:"preset_key" binding:"required,max=64"`
	RuntimeVersion string `json:"runtime_version" binding:"max=32"`
}

type workflowRuntimePrepareRequest struct {
	Language string `json:"language" binding:"required,max=16"`
	Version  string `json:"version" binding:"required,max=32"`
}

type executeRunRequest struct {
	Ref          string `json:"ref" binding:"max=512"`
	CommitSHA    string `json:"commit_sha" binding:"max=64"`
	SourceNodeID string `json:"source_node_id" binding:"max=64"`
	ArtifactID   string `json:"artifact_id" binding:"max=36"`
}

type retryRunRequest struct {
	ArtifactIDs []string `json:"artifact_ids" binding:"omitempty,min=1,max=16,dive,required,max=36"`
}

type buildPlanRequest struct {
	Name                 string              `json:"name" binding:"required,max=128"`
	Kind                 model.BuildPlanKind `json:"kind" binding:"required,max=16"`
	Description          string              `json:"description" binding:"max=500"`
	Script               string              `json:"script" binding:"max=262144"`
	DockerfilePath       string              `json:"dockerfile_path" binding:"max=512"`
	ContextPath          string              `json:"context_path" binding:"max=512"`
	WorkingDirectory     string              `json:"working_directory" binding:"max=512"`
	ArtifactPath         string              `json:"artifact_path" binding:"max=512"`
	RuntimeImage         string              `json:"runtime_image" binding:"max=512"`
	ImageRegistryID      string              `json:"image_registry_id" binding:"max=36"`
	TargetStage          string              `json:"target_stage" binding:"max=128"`
	Platform             string              `json:"platform" binding:"max=64"`
	Pull                 *bool               `json:"pull"`
	CacheEnabled         *bool               `json:"cache_enabled"`
	BuildArgs            map[string]string   `json:"build_args" binding:"max=100"`
	EnvironmentVariables map[string]string   `json:"environment_variables" binding:"max=100"`
	TimeoutSeconds       int                 `json:"timeout_seconds" binding:"omitempty,min=30,max=7200"`
}

type registryRequest struct {
	ExpectedUpdatedAt time.Time              `json:"expected_updated_at"`
	Name              string                 `json:"name" binding:"required,max=128"`
	Provider          model.RegistryProvider `json:"provider" binding:"required,max=24"`
	Endpoint          string                 `json:"endpoint" binding:"max=1024"`
	Namespace         string                 `json:"namespace" binding:"max=255"`
	Username          string                 `json:"username" binding:"max=255"`
	Credential        *string                `json:"credential" binding:"omitempty,max=65536"`
	AllowInsecureHTTP bool                   `json:"allow_insecure_http"`
}

type deploymentPlanRequest struct {
	ExecutionConfig  *model.DeploymentExecutionConfig `json:"execution_config"`
	Reusable         bool                             `json:"reusable"`
	Name             string                           `json:"name" binding:"required,max=128"`
	Kind             model.DeploymentPlanKind         `json:"kind" binding:"required,max=16"`
	DeploymentTarget *deploymentTargetRequest         `json:"deployment_target"`
	Description      string                           `json:"description" binding:"max=500"`
	Script           string                           `json:"script" binding:"max=262144"`
	ComposeYAML      string                           `json:"compose_yaml" binding:"max=524288"`
	ServiceName      string                           `json:"service_name" binding:"max=255"`
	DockerConfig     model.DockerContainerConfig      `json:"docker_config"`
	TimeoutSeconds   int                              `json:"timeout_seconds" binding:"omitempty,min=30,max=3600"`
}

type imageRegistryResponse struct {
	model.ImageRegistry
	HasCredential bool `json:"has_credential"`
}

func (h pipelineHandler) listApplications(c *gin.Context) {
	ids, valid := inventoryIDs(c, h.logger, false)
	if !valid {
		return
	}
	applications, err := h.service.ListAccessibleApplications(c.Request.Context(), ids...)
	if err != nil {
		h.writeError(c, "application_list", err)
		return
	}
	response := gin.H{"applications": applications}
	if h.dns != nil {
		summaries, err := h.dns.Summaries(c.Request.Context(), applications)
		if err != nil {
			h.writeError(c, "application_domain_list", err)
			return
		}
		response["application_domains"] = summaries
	}
	c.JSON(http.StatusOK, response)
}

func (h pipelineHandler) createApplication(c *gin.Context) {
	var request applicationRequest
	if err := c.ShouldBindJSON(&request); err != nil {
		writeError(c, http.StatusBadRequest, "invalid_application", pipeline.ErrInvalidApplication.Error())
		return
	}
	actor, _ := currentUser(c)
	input := toApplicationInput(request)
	input.SourceWorkflow = request.SourceWorkflow
	application, err := h.service.CreateApplication(pipelineRequestContext(c), actor.ID, input)
	if err != nil {
		h.writeError(c, "application_create", err)
		return
	}
	setAuditResourceID(c, application.ID)
	c.JSON(http.StatusCreated, gin.H{"application": application})
}

func (h pipelineHandler) updateApplication(c *gin.Context) {
	var request applicationRequest
	if err := c.ShouldBindJSON(&request); err != nil {
		writeError(c, http.StatusBadRequest, "invalid_application", pipeline.ErrInvalidApplication.Error())
		return
	}
	application, err := h.service.UpdateApplication(pipelineRequestContext(c), c.Param("id"), toApplicationInput(request))
	if err != nil {
		h.writeError(c, "application_update", err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"application": application})
}

func (h pipelineHandler) setApplicationStatus(c *gin.Context) {
	var request runtimeStatusRequest
	if err := c.ShouldBindJSON(&request); err != nil || request.Active == nil {
		writeError(c, http.StatusBadRequest, "invalid_application_status", "应用状态格式无效")
		return
	}
	if err := h.service.SetApplicationActive(pipelineRequestContext(c), c.Param("id"), *request.Active); err != nil {
		h.writeError(c, "application_status", err)
		return
	}
	c.Status(http.StatusNoContent)
}

func (h pipelineHandler) deleteApplication(c *gin.Context) {
	id := c.Param("id")
	if err := h.service.DeleteApplication(pipelineRequestContext(c), id); err != nil {
		h.writeError(c, "application_delete", err)
		return
	}
	setAuditResourceID(c, id)
	c.Status(http.StatusNoContent)
}

func (h pipelineHandler) syncApplication(c *gin.Context) {
	application, run, err := h.service.SyncApplication(pipelineRequestContext(c), c.Param("id"), "manual_sync")
	if err != nil {
		h.writeError(c, "application_sync", err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"application": application, "pipeline_run": run})
}

func (h pipelineHandler) listApplicationRefs(c *gin.Context) {
	refs, err := h.service.ListWorkflowRefs(pipelineRequestContext(c), c.Param("id"), c.Param("workflow_id"), c.Query("manual_run") == "true")
	if err != nil {
		h.writeError(c, "application_refs", err)
		return
	}
	c.JSON(http.StatusOK, refs)
}

func (h pipelineHandler) prepareRun(c *gin.Context) {
	actor, _ := currentUser(c)
	run, err := h.service.PrepareWorkflowRun(pipelineRequestContext(c), c.Param("id"), c.Param("workflow_id"), actor.ID)
	if err != nil && !errors.Is(err, pipeline.ErrPipelineIncomplete) {
		h.writeError(c, "pipeline_prepare", err)
		return
	}
	if errors.Is(err, pipeline.ErrPipelineIncomplete) {
		message := err.Error()
		if run != nil && run.Message != "" {
			message = run.Message
		}
		c.JSON(http.StatusConflict, gin.H{"code": "pipeline_incomplete", "message": message, "pipeline_run": run, "request_id": requestIDFrom(c)})
		return
	}
	setAuditResourceID(c, run.ID)
	c.JSON(http.StatusCreated, gin.H{"pipeline_run": run})
}

func (h pipelineHandler) listWorkflows(c *gin.Context) {
	workflows, err := h.service.ListApplicationWorkflows(pipelineRequestContext(c), c.Param("id"))
	if err != nil {
		h.writeError(c, "workflow_list", err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"workflows": workflows})
}

func (h pipelineHandler) createWorkflow(c *gin.Context) {
	var request workflowCreateRequest
	if err := c.ShouldBindJSON(&request); err != nil {
		h.logger.WarnContext(c.Request.Context(), "创建流水线请求无效", "operation", "workflow_create_bind", "application_id", c.Param("id"), "err", err)
		writeError(c, http.StatusBadRequest, "invalid_workflow", pipeline.ErrInvalidWorkflow.Error())
		return
	}
	actor, _ := currentUser(c)
	result, err := h.service.CreateApplicationWorkflow(pipelineRequestContext(c), c.Param("id"), actor.ID, pipeline.WorkflowCreateInput{
		Name: request.Name, WorkflowTemplateID: request.WorkflowTemplateID, PresetKey: request.PresetKey,
		Draft: request.Draft, ComposePath: request.ComposePath, ExpectedTemplateRevision: request.ExpectedTemplateRevision,
	})
	if err != nil {
		h.writeError(c, "workflow_create", err)
		return
	}
	setAuditResourceID(c, result.Workflow.ID)
	c.JSON(http.StatusCreated, result)
}

func (h pipelineHandler) getWorkflow(c *gin.Context) {
	result, err := h.service.GetApplicationWorkflow(pipelineRequestContext(c), c.Param("id"), c.Param("workflow_id"))
	if err != nil {
		h.writeError(c, "workflow_get", err)
		return
	}
	c.JSON(http.StatusOK, result)
}

func (h pipelineHandler) validateWorkflow(c *gin.Context) {
	var request workflowRequest
	if err := c.ShouldBindJSON(&request); err != nil {
		writeError(c, http.StatusBadRequest, "invalid_workflow", pipeline.ErrInvalidWorkflow.Error())
		return
	}
	result, err := h.service.ValidateApplicationWorkflow(pipelineRequestContext(c), c.Param("id"), c.Param("workflow_id"), toWorkflowInput(request))
	if err != nil {
		h.writeError(c, "workflow_validate", err)
		return
	}
	c.JSON(http.StatusOK, result)
}

func (h pipelineHandler) saveWorkflow(c *gin.Context) {
	var request workflowRequest
	if err := c.ShouldBindJSON(&request); err != nil {
		writeError(c, http.StatusBadRequest, "invalid_workflow", pipeline.ErrInvalidWorkflow.Error())
		return
	}
	actor, _ := currentUser(c)
	result, err := h.service.SaveApplicationWorkflow(pipelineRequestContext(c), c.Param("id"), c.Param("workflow_id"), actor.ID, toWorkflowInput(request))
	if errors.Is(err, pipeline.ErrInvalidWorkflow) && result != nil {
		c.JSON(http.StatusUnprocessableEntity, gin.H{
			"code": "invalid_workflow", "message": err.Error(), "workflow": result.Workflow,
			"valid": result.Valid, "issues": result.Issues, "request_id": requestIDFrom(c),
		})
		return
	}
	if err != nil {
		h.writeError(c, "workflow_save", err)
		return
	}
	setAuditResourceID(c, result.Workflow.ID)
	if result.ReusableDeploymentPlanID != "" {
		setAuditMetadata(c, map[string]any{"created_deployment_plan_id": result.ReusableDeploymentPlanID})
	}
	c.JSON(http.StatusOK, result)
}

func (h pipelineHandler) deleteWorkflow(c *gin.Context) {
	if err := h.service.DeleteApplicationWorkflow(pipelineRequestContext(c), c.Param("id"), c.Param("workflow_id")); err != nil {
		h.writeError(c, "workflow_delete", err)
		return
	}
	setAuditResourceID(c, c.Param("workflow_id"))
	c.Status(http.StatusNoContent)
}

func (h pipelineHandler) listWorkflowTemplates(c *gin.Context) {
	templates, err := h.service.ListWorkflowTemplates(pipelineRequestContext(c))
	if err != nil {
		h.writeError(c, "workflow_template_list", err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"workflow_templates": templates})
}

func (h pipelineHandler) listWorkflowPresets(c *gin.Context) {
	c.JSON(http.StatusOK, gin.H{"workflow_presets": pipeline.ListWorkflowPresets()})
}

func (h pipelineHandler) listWorkflowRuntimeVersions(c *gin.Context) {
	versions, err := h.service.ListWorkflowRuntimeVersions(pipelineRequestContext(c), c.Query("language"))
	if err != nil {
		h.writeError(c, "workflow_runtime_list", err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"runtime_versions": versions})
}

func (h pipelineHandler) prepareWorkflowRuntimeVersion(c *gin.Context) {
	var request workflowRuntimePrepareRequest
	if err := c.ShouldBindJSON(&request); err != nil {
		writeError(c, http.StatusBadRequest, "invalid_workflow_runtime", pipeline.ErrInvalidWorkflowRuntime.Error())
		return
	}
	runtime, err := h.service.StartPrepareWorkflowRuntimeVersion(pipelineRequestContext(c), request.Language, request.Version)
	if err != nil {
		h.writeError(c, "workflow_runtime_prepare", err)
		return
	}
	status := http.StatusOK
	if !runtime.Installed {
		status = http.StatusAccepted
	}
	c.JSON(status, runtime)
}

func (h pipelineHandler) createWorkflowTemplateFromPreset(c *gin.Context) {
	var request workflowTemplatePresetRequest
	if err := c.ShouldBindJSON(&request); err != nil {
		writeError(c, http.StatusBadRequest, "invalid_workflow_preset", pipeline.ErrInvalidWorkflow.Error())
		return
	}
	actor, _ := currentUser(c)
	result, err := h.service.CreateWorkflowTemplateFromPreset(pipelineRequestContext(c), actor.ID, request.PresetKey, request.RuntimeVersion)
	if err != nil {
		h.writeError(c, "workflow_template_preset_create", err)
		return
	}
	setAuditResourceID(c, result.WorkflowTemplate.ID)
	c.JSON(http.StatusCreated, result)
}

func (h pipelineHandler) getWorkflowTemplate(c *gin.Context) {
	result, err := h.service.GetWorkflowTemplate(pipelineRequestContext(c), c.Param("id"))
	if err != nil {
		h.writeError(c, "workflow_template_get", err)
		return
	}
	c.JSON(http.StatusOK, result)
}

func (h pipelineHandler) validateWorkflowTemplate(c *gin.Context) {
	var request workflowTemplateRequest
	if err := c.ShouldBindJSON(&request); err != nil {
		writeError(c, http.StatusBadRequest, "invalid_workflow_template", pipeline.ErrInvalidWorkflow.Error())
		return
	}
	result, err := h.service.ValidateWorkflowTemplate(pipelineRequestContext(c), toWorkflowTemplateInput(request))
	if err != nil {
		h.writeError(c, "workflow_template_validate", err)
		return
	}
	c.JSON(http.StatusOK, result)
}

func (h pipelineHandler) createWorkflowTemplate(c *gin.Context) {
	var request workflowTemplateRequest
	if err := c.ShouldBindJSON(&request); err != nil {
		writeError(c, http.StatusBadRequest, "invalid_workflow_template", pipeline.ErrInvalidWorkflow.Error())
		return
	}
	actor, _ := currentUser(c)
	result, err := h.service.CreateWorkflowTemplate(pipelineRequestContext(c), actor.ID, toWorkflowTemplateInput(request))
	if errors.Is(err, pipeline.ErrInvalidWorkflow) && result != nil {
		c.JSON(http.StatusUnprocessableEntity, gin.H{"code": "invalid_workflow_template", "message": err.Error(), "workflow_template": result.WorkflowTemplate, "valid": false, "issues": result.Issues, "request_id": requestIDFrom(c)})
		return
	}
	if err != nil {
		h.writeError(c, "workflow_template_create", err)
		return
	}
	setAuditResourceID(c, result.WorkflowTemplate.ID)
	c.JSON(http.StatusCreated, result)
}

func (h pipelineHandler) saveWorkflowTemplate(c *gin.Context) {
	var request workflowTemplateRequest
	if err := c.ShouldBindJSON(&request); err != nil {
		writeError(c, http.StatusBadRequest, "invalid_workflow_template", pipeline.ErrInvalidWorkflow.Error())
		return
	}
	actor, _ := currentUser(c)
	result, err := h.service.SaveWorkflowTemplate(pipelineRequestContext(c), c.Param("id"), actor.ID, toWorkflowTemplateInput(request))
	if errors.Is(err, pipeline.ErrInvalidWorkflow) && result != nil {
		c.JSON(http.StatusUnprocessableEntity, gin.H{"code": "invalid_workflow_template", "message": err.Error(), "workflow_template": result.WorkflowTemplate, "valid": false, "issues": result.Issues, "request_id": requestIDFrom(c)})
		return
	}
	if err != nil {
		h.writeError(c, "workflow_template_save", err)
		return
	}
	setAuditResourceID(c, result.WorkflowTemplate.ID)
	if result.ReusableDeploymentPlanID != "" {
		setAuditMetadata(c, map[string]any{"created_deployment_plan_id": result.ReusableDeploymentPlanID})
	}
	c.JSON(http.StatusOK, result)
}

func (h pipelineHandler) deleteWorkflowTemplate(c *gin.Context) {
	if err := h.service.DeleteWorkflowTemplate(pipelineRequestContext(c), c.Param("id")); err != nil {
		h.writeError(c, "workflow_template_delete", err)
		return
	}
	setAuditResourceID(c, c.Param("id"))
	c.Status(http.StatusNoContent)
}

func (h pipelineHandler) advanceRun(c *gin.Context) {
	actor, _ := currentUser(c)
	run, err := h.service.AdvanceRun(pipelineRequestContext(c), c.Param("id"), actor.ID, "")
	if err != nil {
		h.writeError(c, "workflow_run_advance", err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"pipeline_run": run})
}

func (h pipelineHandler) executeRun(c *gin.Context) {
	var request executeRunRequest
	if c.Request.ContentLength > 0 {
		if err := c.ShouldBindJSON(&request); err != nil {
			writeError(c, http.StatusBadRequest, "invalid_manual_commit", pipeline.ErrManualCommitRequired.Error())
			return
		}
	}
	actor, _ := currentUser(c)
	run, err := h.service.ExecuteRunSelection(
		pipelineRequestContext(c), c.Param("id"), actor.ID, request.Ref, request.CommitSHA,
		request.SourceNodeID, request.ArtifactID,
	)
	if err != nil {
		h.writeError(c, "workflow_run_execute", err)
		return
	}
	setAuditResourceID(c, run.ID)
	c.JSON(http.StatusOK, gin.H{"pipeline_run": run})
}

func (h pipelineHandler) listRetryRunOptions(c *gin.Context) {
	options, err := h.service.ListRetryRunOptions(pipelineRequestContext(c), c.Param("id"))
	if err != nil {
		h.writeError(c, "workflow_run_retry_options", err)
		return
	}
	c.JSON(http.StatusOK, options)
}

func (h pipelineHandler) retryRun(c *gin.Context) {
	var request retryRunRequest
	if c.Request.ContentLength != 0 {
		if err := c.ShouldBindJSON(&request); err != nil {
			h.logger.Warn("流水线重试参数无效", "operation", "workflow_run_retry_bind", "pipeline_run_id", c.Param("id"), "request_id", requestIDFrom(c), "err", err)
			writeError(c, http.StatusBadRequest, "invalid_retry_selection", pipeline.ErrRetryArtifactInvalid.Error())
			return
		}
	}
	actor, _ := currentUser(c)
	ctx, runID := pipelineRequestContext(c), c.Param("id")
	var run *model.PipelineRun
	var err error
	// 页面省略制品时请求重建。复用方法收到空列表会自动选择最新制品。
	if len(request.ArtifactIDs) == 0 {
		run, err = h.service.RetryRun(ctx, runID, actor.ID)
	} else {
		run, err = h.service.RetryRunWithArtifacts(ctx, runID, actor.ID, request.ArtifactIDs)
	}
	if err != nil {
		h.writeError(c, "workflow_run_retry", err)
		return
	}
	setAuditResourceID(c, run.ID)
	c.JSON(http.StatusCreated, gin.H{"pipeline_run": run})
}

func (h pipelineHandler) approveRun(c *gin.Context) {
	h.reviewRun(c, "workflow_run_approve", h.service.ApproveRunAtNode)
}

func (h pipelineHandler) rejectRun(c *gin.Context) {
	h.reviewRun(c, "workflow_run_reject", h.service.RejectRun)
}

// 路径决定审核动作。旧客户端可不传参数，拒绝把携带其他审核决定的请求误当作通过。
func reviewNodeID(c *gin.Context) (string, bool) {
	if c.Request.URL.Query().Has("decision") {
		return "", false
	}
	if c.Request.ContentLength == 0 {
		return "", true
	}
	body, err := io.ReadAll(http.MaxBytesReader(c.Writer, c.Request.Body, 4096))
	if err != nil {
		return "", false
	}
	if len(body) == 0 {
		return "", true
	}
	var fields map[string]string
	if err := json.Unmarshal(body, &fields); err != nil || fields == nil {
		return "", false
	}
	if len(fields) == 0 {
		return "", true
	}
	node := fields["expected_node_id"]
	return node, len(fields) == 1 && strings.TrimSpace(node) != ""
}

func (h pipelineHandler) reviewRun(c *gin.Context, operation string, review func(context.Context, string, string, string) (*model.PipelineRun, error)) {
	node, valid := reviewNodeID(c)
	if !valid {
		h.logger.Warn("流水线审核参数无效", "operation", operation, "pipeline_run_id", c.Param("id"), "request_id", requestIDFrom(c))
		writeError(c, http.StatusBadRequest, "invalid_workflow_review", "审核参数无效，请刷新后重试")
		return
	}
	actor, _ := currentUser(c)
	run, err := review(pipelineRequestContext(c), c.Param("id"), actor.ID, node)
	if err != nil {
		h.writeError(c, operation, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"pipeline_run": run})
}

func (h pipelineHandler) listBuildPlans(c *gin.Context) {
	plans, err := h.service.ListBuildPlans(pipelineRequestContext(c))
	if err != nil {
		h.writeError(c, "build_plan_list", err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"build_plans": plans})
}

func (h pipelineHandler) createBuildPlan(c *gin.Context) {
	var request buildPlanRequest
	if err := c.ShouldBindJSON(&request); err != nil {
		h.logger.Warn("创建构建方案参数无效", "operation", "build_plan_create_bind", "request_id", requestIDFrom(c), "err", err)
		writeError(c, http.StatusBadRequest, "invalid_build_plan", pipeline.ErrInvalidBuildPlan.Error())
		return
	}
	actor, _ := currentUser(c)
	plan, err := h.service.CreateBuildPlan(pipelineRequestContext(c), actor.ID, pipeline.BuildPlanInput{
		Name: request.Name, Kind: request.Kind, Description: request.Description, Script: request.Script,
		DockerfilePath: request.DockerfilePath, ContextPath: request.ContextPath,
		WorkingDirectory: request.WorkingDirectory, ArtifactPath: request.ArtifactPath, RuntimeImage: request.RuntimeImage,
		ImageRegistryID: request.ImageRegistryID, TargetStage: request.TargetStage, Platform: request.Platform,
		Pull: request.Pull, CacheEnabled: request.CacheEnabled, BuildArgs: request.BuildArgs,
		EnvironmentVariables: request.EnvironmentVariables, TimeoutSeconds: request.TimeoutSeconds,
	})
	if err != nil {
		h.writeError(c, "build_plan_create", err)
		return
	}
	setAuditResourceID(c, plan.ID)
	c.JSON(http.StatusCreated, gin.H{"build_plan": plan})
}

func (h pipelineHandler) updateBuildPlan(c *gin.Context) {
	var request buildPlanRequest
	if err := c.ShouldBindJSON(&request); err != nil {
		h.logger.Warn("更新构建方案参数无效", "operation", "build_plan_update_bind", "request_id", requestIDFrom(c), "build_plan_id", c.Param("id"), "err", err)
		writeError(c, http.StatusBadRequest, "invalid_build_plan", pipeline.ErrInvalidBuildPlan.Error())
		return
	}
	plan, err := h.service.UpdateBuildPlan(pipelineRequestContext(c), c.Param("id"), pipeline.BuildPlanInput{
		Name: request.Name, Kind: request.Kind, Description: request.Description, Script: request.Script,
		DockerfilePath: request.DockerfilePath, ContextPath: request.ContextPath,
		WorkingDirectory: request.WorkingDirectory, ArtifactPath: request.ArtifactPath, RuntimeImage: request.RuntimeImage,
		ImageRegistryID: request.ImageRegistryID, TargetStage: request.TargetStage, Platform: request.Platform,
		Pull: request.Pull, CacheEnabled: request.CacheEnabled, BuildArgs: request.BuildArgs,
		EnvironmentVariables: request.EnvironmentVariables, TimeoutSeconds: request.TimeoutSeconds,
	})
	if err != nil {
		h.writeError(c, "build_plan_update", err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"build_plan": plan})
}

func (h pipelineHandler) setBuildPlanStatus(c *gin.Context) {
	var request runtimeStatusRequest
	if err := c.ShouldBindJSON(&request); err != nil || request.Active == nil {
		writeError(c, http.StatusBadRequest, "invalid_build_plan_status", "构建方案状态格式无效")
		return
	}
	if err := h.service.SetBuildPlanActive(pipelineRequestContext(c), c.Param("id"), *request.Active); err != nil {
		h.writeError(c, "build_plan_status", err)
		return
	}
	c.Status(http.StatusNoContent)
}

func (h pipelineHandler) deleteBuildPlan(c *gin.Context) {
	if err := h.service.DeleteBuildPlan(pipelineRequestContext(c), c.Param("id")); err != nil {
		h.writeError(c, "build_plan_delete", err)
		return
	}
	c.Status(http.StatusNoContent)
}

func (h pipelineHandler) listRegistries(c *gin.Context) {
	registries, err := h.service.ListRegistries(pipelineRequestContext(c))
	if err != nil {
		h.writeError(c, "image_registry_list", err)
		return
	}
	result := make([]imageRegistryResponse, 0, len(registries))
	for i := range registries {
		result = append(result, imageRegistryResponse{ImageRegistry: registries[i], HasCredential: registries[i].CredentialCiphertext != ""})
	}
	c.JSON(http.StatusOK, gin.H{"image_registries": result})
}

func (h pipelineHandler) createRegistry(c *gin.Context) {
	var request registryRequest
	if err := c.ShouldBindJSON(&request); err != nil {
		writeError(c, http.StatusBadRequest, "invalid_image_registry", pipeline.ErrInvalidRegistry.Error())
		return
	}
	actor, _ := currentUser(c)
	registry, err := h.service.CreateRegistry(pipelineRequestContext(c), actor.ID, toRegistryInput(request))
	if err != nil {
		h.writeError(c, "image_registry_create", err)
		return
	}
	setAuditResourceID(c, registry.ID)
	c.JSON(http.StatusCreated, gin.H{"image_registry": imageRegistryResponse{ImageRegistry: *registry, HasCredential: registry.CredentialCiphertext != ""}})
}

func (h pipelineHandler) updateRegistry(c *gin.Context) {
	var request registryRequest
	if err := c.ShouldBindJSON(&request); err != nil {
		h.logger.Warn("修改镜像仓库参数无效", "operation", "image_registry_update_bind", "resource_id", c.Param("id"), "err", err)
		writeError(c, http.StatusBadRequest, "invalid_image_registry", pipeline.ErrInvalidRegistry.Error())
		return
	}
	registry, err := h.service.UpdateRegistry(pipelineRequestContext(c), c.Param("id"), request.ExpectedUpdatedAt, toRegistryInput(request))
	if err != nil {
		h.writeError(c, "image_registry_update", err)
		return
	}
	setAuditResourceID(c, registry.ID)
	c.JSON(http.StatusOK, gin.H{"image_registry": imageRegistryResponse{ImageRegistry: *registry, HasCredential: registry.CredentialCiphertext != ""}})
}

func (h pipelineHandler) testRegistry(c *gin.Context) {
	var request registryRequest
	if err := c.ShouldBindJSON(&request); err != nil {
		h.logger.Warn("测试镜像仓库参数无效", "operation", "image_registry_test_bind", "resource_id", c.Param("id"), "err", err)
		writeError(c, http.StatusBadRequest, "invalid_image_registry", pipeline.ErrInvalidRegistry.Error())
		return
	}
	ctx, input := pipelineRequestContext(c), toRegistryInput(request)
	var err error
	if id := c.Param("id"); id != "" {
		setAuditResourceID(c, id)
		err = h.service.TestRegistryEdit(ctx, id, request.ExpectedUpdatedAt, input)
	} else {
		err = h.service.TestRegistry(ctx, input)
	}
	if err != nil {
		h.writeError(c, "image_registry_test", err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"message": "镜像仓库登录成功"})
}

func (h pipelineHandler) listDeploymentPlans(c *gin.Context) {
	ids, valid := inventoryIDs(c, h.logger, false)
	if !valid {
		return
	}
	plans, err := h.service.ListDeploymentPlans(pipelineRequestContext(c), ids...)
	if err != nil {
		h.writeError(c, "deployment_plan_list", err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"deployment_plans": plans})
}

func (h pipelineHandler) createDeploymentPlan(c *gin.Context) {
	var request deploymentPlanRequest
	if err := c.ShouldBindJSON(&request); err != nil {
		h.logger.Warn("创建部署方案参数无效", "operation", "deployment_plan_create_bind", "request_id", requestIDFrom(c), "err", err)
		writeError(c, http.StatusBadRequest, "invalid_deployment_plan", pipeline.ErrInvalidDeploymentPlan.Error())
		return
	}
	actor, _ := currentUser(c)
	var target *deployment.TargetInput
	if request.DeploymentTarget != nil {
		value := toDeploymentTargetInput(*request.DeploymentTarget)
		target = &value
	}
	plan, err := h.service.CreateDeploymentPlan(pipelineRequestContext(c), actor.ID, pipeline.DeploymentPlanInput{
		Name: request.Name, Kind: request.Kind, DeploymentTarget: target, Reusable: request.Reusable,
		Description: request.Description, Script: request.Script,
		ComposeYAML: request.ComposeYAML,
		ServiceName: request.ServiceName, DockerConfig: request.DockerConfig, TimeoutSeconds: request.TimeoutSeconds, ExecutionConfig: request.ExecutionConfig,
	})
	if err != nil {
		h.writeError(c, "deployment_plan_create", err)
		return
	}
	setAuditResourceID(c, plan.ID)
	c.JSON(http.StatusCreated, gin.H{"deployment_plan": plan})
}

func (h pipelineHandler) updateDeploymentPlan(c *gin.Context) {
	var request deploymentPlanRequest
	if err := c.ShouldBindJSON(&request); err != nil {
		h.logger.Warn("更新部署方案参数无效", "operation", "deployment_plan_update_bind", "request_id", requestIDFrom(c), "deployment_plan_id", c.Param("id"), "err", err)
		writeError(c, http.StatusBadRequest, "invalid_deployment_plan", pipeline.ErrInvalidDeploymentPlan.Error())
		return
	}
	var target *deployment.TargetInput
	if request.DeploymentTarget != nil {
		value := toDeploymentTargetInput(*request.DeploymentTarget)
		target = &value
	}
	plan, err := h.service.UpdateDeploymentPlan(pipelineRequestContext(c), c.Param("id"), pipeline.DeploymentPlanInput{
		Name: request.Name, Kind: request.Kind, DeploymentTarget: target, Reusable: request.Reusable,
		Description: request.Description, Script: request.Script,
		ComposeYAML: request.ComposeYAML,
		ServiceName: request.ServiceName, DockerConfig: request.DockerConfig, TimeoutSeconds: request.TimeoutSeconds, ExecutionConfig: request.ExecutionConfig,
	})
	if err != nil {
		h.writeError(c, "deployment_plan_update", err)
		return
	}
	setAuditResourceID(c, plan.ID)
	c.JSON(http.StatusOK, gin.H{"deployment_plan": plan})
}

func (h pipelineHandler) setDeploymentPlanStatus(c *gin.Context) {
	var request runtimeStatusRequest
	if err := c.ShouldBindJSON(&request); err != nil || request.Active == nil {
		h.logger.Warn("修改部署方案状态参数无效", "operation", "deployment_plan_status_bind", "request_id", requestIDFrom(c), "deployment_plan_id", c.Param("id"), "err", err)
		writeError(c, http.StatusBadRequest, "invalid_deployment_plan_status", "部署方案状态格式无效")
		return
	}
	if err := h.service.SetDeploymentPlanActive(pipelineRequestContext(c), c.Param("id"), *request.Active); err != nil {
		h.writeError(c, "deployment_plan_status", err)
		return
	}
	setAuditResourceID(c, c.Param("id"))
	c.Status(http.StatusNoContent)
}

func (h pipelineHandler) deleteDeploymentPlan(c *gin.Context) {
	if err := h.service.DeleteDeploymentPlan(pipelineRequestContext(c), c.Param("id")); err != nil {
		h.writeError(c, "deployment_plan_delete", err)
		return
	}
	setAuditResourceID(c, c.Param("id"))
	c.Status(http.StatusNoContent)
}

func (h pipelineHandler) latestWorkflowRuns(c *gin.Context) {
	ids, valid := inventoryIDs(c, h.logger, false)
	if !valid {
		return
	}
	if c.Query("view") == "commits" {
		commits, err := h.service.LatestWorkflowCommits(c.Request.Context(), ids...)
		if err != nil {
			h.writeError(c, "latest_workflow_commits", err)
			return
		}
		c.JSON(http.StatusOK, gin.H{"pipeline_runs": commits})
		return
	}
	runs, err := h.service.LatestAccessibleWorkflowRuns(c.Request.Context(), ids...)
	if err != nil {
		h.writeError(c, "latest_workflow_runs", err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"pipeline_runs": runs})
}

func (h pipelineHandler) listRuns(c *gin.Context) {
	ids, valid := inventoryIDs(c, h.logger, false)
	if !valid {
		return
	}
	options := pipeline.RunQueryOptions{ApplicationIDs: ids, Status: model.PipelineRunStatus(c.Query("status")), Order: c.Query("order"), Page: 1, PageSize: 50}
	options.ReleasePlanExecutionID = c.Query("release_plan_execution_id")
	options.ApplicationID, options.WorkflowID, options.StatusGroup = c.Query("application_id"), c.Query("workflow_id"), c.Query("status_group")
	invalid := func(field string, err error) {
		h.logger.WarnContext(c.Request.Context(), "流水线运行筛选参数无效", "operation", "pipeline_run_list", "request_id", requestIDFrom(c), "field", field, "err", err)
		writeError(c, http.StatusBadRequest, "invalid_run_query", pipeline.ErrInvalidRunQuery.Error())
	}
	for _, field := range []struct {
		name  string
		value *int
	}{{"page", &options.Page}, {"page_size", &options.PageSize}} {
		if value, exists := c.GetQuery(field.name); exists {
			parsed, err := strconv.Atoi(value)
			if err != nil || parsed < 1 {
				invalid(field.name, pipeline.ErrInvalidRunQuery)
				return
			}
			*field.value = parsed
		}
	}
	if _, exists := c.GetQuery("page_size"); !exists {
		if limit, err := strconv.Atoi(c.Query("limit")); err == nil && limit >= 1 && limit <= 200 {
			options.PageSize = limit
		}
	}
	for _, field := range []struct {
		name  string
		value **time.Time
	}{{"from", &options.From}, {"to", &options.To}} {
		if value, exists := c.GetQuery(field.name); exists {
			parsed, err := time.Parse(time.RFC3339Nano, value)
			if err != nil {
				invalid(field.name, pipeline.ErrInvalidRunQuery)
				return
			}
			*field.value = &parsed
		}
	}
	result, err := h.service.QueryAccessibleRuns(c.Request.Context(), options)
	if err != nil {
		if errors.Is(err, pipeline.ErrInvalidRunQuery) {
			invalid("query", err)
			return
		}
		h.writeError(c, "pipeline_run_list", err)
		return
	}
	c.JSON(http.StatusOK, result)
}

func (h pipelineHandler) getRun(c *gin.Context) {
	run, err := h.service.FindRunView(pipelineRequestContext(c), c.Param("id"))
	if err != nil {
		h.writeError(c, "pipeline_run_get", err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"pipeline_run": run})
}

func (h pipelineHandler) writeError(c *gin.Context, operation string, err error) {
	h.logger.Warn("持续交付操作失败", "operation", operation, "request_id", requestIDFrom(c), "resource_id", c.Param("id"), "err", err)
	switch {
	case errors.Is(err, pipeline.ErrInstanceEnvironmentName):
		writeError(c, http.StatusBadRequest, "invalid_instance_environment_name", pipeline.ErrInstanceEnvironmentName.Error())
	case errors.Is(err, pipeline.ErrInstanceEnvironmentWorkflow):
		writeError(c, http.StatusBadRequest, "invalid_instance_environment_workflow", pipeline.ErrInstanceEnvironmentWorkflow.Error())
	case errors.Is(err, pipeline.ErrInstanceEnvironmentConflict):
		writeError(c, http.StatusConflict, "instance_environment_conflict", pipeline.ErrInstanceEnvironmentConflict.Error())
	case errors.Is(err, credential.ErrApplicationCredentialScope):
		writeError(c, http.StatusForbidden, "credential_scope_denied", credential.ErrApplicationCredentialScope.Error())
	case errors.Is(err, infrastructure.ErrDenied):
		writeError(c, http.StatusForbidden, "project_infrastructure_denied", infrastructure.ErrDenied.Error())
	case errors.Is(err, infrastructure.ErrUnavailable):
		writeError(c, http.StatusServiceUnavailable, "project_infrastructure_unavailable", infrastructure.ErrUnavailable.Error())
	case errors.Is(err, pipeline.ErrApplicationProjectResourceRemoved):
		writeError(c, http.StatusForbidden, "application_project_resource_removed", pipeline.ErrApplicationProjectResourceRemoved.Error())
	case errors.Is(err, pipeline.ErrApplicationProjectResourceUnavailable):
		writeError(c, http.StatusServiceUnavailable, "application_project_resource_unavailable", pipeline.ErrApplicationProjectResourceUnavailable.Error())
	case errors.Is(err, pipeline.ErrAssignedApplicationResource), errors.Is(err, access.ErrAccessDelegationDenied):
		writeError(c, http.StatusForbidden, "application_resource_denied", "当前项目无权使用此应用资源，请检查项目权限及应用关联")
	case errors.Is(err, cicd.ErrExecutionAuthorization):
		writeError(c, http.StatusForbidden, "delivery_execution_denied", cicd.ErrExecutionAuthorization.Error())
	case errors.Is(err, cicd.ErrVariableUnavailable), errors.Is(err, cicd.ErrInvalidVariable), errors.Is(err, cicd.ErrInvalidDatabase), errors.Is(err, cicd.ErrInvalidCheck), errors.Is(err, cicd.ErrInvalidCache), errors.Is(err, cicd.ErrInvalidReport):
		writeError(c, http.StatusBadRequest, "invalid_delivery_configuration", err.Error())

	case errors.Is(err, pipeline.ErrReleasePlanNotFound), errors.Is(err, pipeline.ErrReleaseGroupNotFound), errors.Is(err, pipeline.ErrReleasePlanExecutionNotFound):
		writeError(c, http.StatusNotFound, "release_plan_not_found", err.Error())
	case errors.Is(err, pipeline.ErrReleasePlanNotEditable), errors.Is(err, pipeline.ErrReleasePlanDisabled),
		errors.Is(err, pipeline.ErrReleaseApplicationAssigned),
		errors.Is(err, pipeline.ErrReleasePlanSingleGroup),
		errors.Is(err, pipeline.ErrReleasePlanExecutionExists),
		errors.Is(err, pipeline.ErrReleasePlanExecutionPlanChanged), errors.Is(err, pipeline.ErrReleasePlanExecutionWorkflowChanged),
		errors.Is(err, pipeline.ErrReleasePlanExecutionVersionChanged), errors.Is(err, pipeline.ErrReleasePlanExecutionArtifactChanged):
		writeError(c, http.StatusConflict, "release_plan_not_editable", err.Error())
	case errors.Is(err, pipeline.ErrReleasePlanExists), errors.Is(err, pipeline.ErrReleaseGroupExists):
		writeError(c, http.StatusConflict, "release_plan_exists", err.Error())
	case errors.Is(err, pipeline.ErrInvalidReleasePlan), errors.Is(err, pipeline.ErrInvalidReleaseGroup), errors.Is(err, pipeline.ErrReleaseGroupDependency),
		errors.Is(err, pipeline.ErrInvalidReleasePlanExecution):
		writeError(c, http.StatusBadRequest, "invalid_release_plan", err.Error())
	case errors.Is(err, pipeline.ErrReleasePlanExecutionTemporarilyFailed):
		writeError(c, http.StatusServiceUnavailable, "release_plan_execution_unavailable", err.Error())
	case errors.Is(err, pipeline.ErrRegistryNotFound):
		writeError(c, http.StatusNotFound, "image_registry_not_found", pipeline.ErrRegistryNotFound.Error())
	case errors.Is(err, pipeline.ErrRegistryChanged):
		writeError(c, http.StatusConflict, "image_registry_changed", pipeline.ErrRegistryChanged.Error())
	case errors.Is(err, pipeline.ErrRegistryCredentialRequired):
		writeError(c, http.StatusBadRequest, "image_registry_credential_required", pipeline.ErrRegistryCredentialRequired.Error())
	case errors.Is(err, pipeline.ErrRegistryLoginFailed):
		writeError(c, http.StatusUnprocessableEntity, "image_registry_login_failed", pipeline.ErrRegistryLoginFailed.Error())
	case errors.Is(err, pipeline.ErrRegistryConnectionFailed):
		writeError(c, http.StatusBadGateway, "image_registry_connection_failed", pipeline.ErrRegistryConnectionFailed.Error())
	case errors.Is(err, pipeline.ErrKubernetesTemplatePermission):
		writeError(c, http.StatusForbidden, "kubernetes_template_permission_denied", pipeline.KubernetesTemplatePermissionMessage(err))
	case errors.Is(err, pipeline.ErrDeploymentShortcutPermission):
		writeError(c, http.StatusForbidden, "deployment_shortcut_permission_denied", pipeline.ErrDeploymentShortcutPermission.Error())
	case errors.Is(err, pipeline.ErrDeploymentShortcutUpstream):
		writeError(c, http.StatusBadRequest, "invalid_deployment_shortcut_upstream", pipeline.ErrDeploymentShortcutUpstream.Error())
	case errors.Is(err, configfile.ErrParameters):
		writeError(c, http.StatusBadRequest, "invalid_deployment_parameters", configfile.ErrParameters.Error())
	case errors.Is(err, model.ErrDeploymentOverride):
		writeError(c, http.StatusBadRequest, "invalid_deployment_override", model.ErrDeploymentOverride.Error())
	case errors.Is(err, model.ErrKubernetesDeploymentSettings):
		writeError(c, http.StatusBadRequest, "invalid_kubernetes_template", model.ErrKubernetesDeploymentSettings.Error())
	case errors.Is(err, kube.ErrDeploymentTemplateConflict):
		writeError(c, http.StatusConflict, "kubernetes_target_conflict", kube.ErrDeploymentTemplateConflict.Error())
	case errors.Is(err, kube.ErrDeploymentTemplateHeadlessType):
		writeError(c, http.StatusConflict, "kubernetes_service_type_change_blocked", kube.ErrDeploymentTemplateHeadlessType.Error())
	case errors.Is(err, kube.ErrDeploymentTemplateExternalNamePorts):
		writeError(c, http.StatusBadRequest, "kubernetes_service_ports_required", kube.ErrDeploymentTemplateExternalNamePorts.Error())
	case errors.Is(err, kube.ErrDeploymentTemplateCheck):
		writeError(c, http.StatusBadRequest, "kubernetes_template_check_failed", kube.ErrDeploymentTemplateCheck.Error())
	case errors.Is(err, kube.ErrDeploymentTemplateHPA):
		writeError(c, http.StatusBadRequest, "kubernetes_hpa_configuration_failed", kube.ErrDeploymentTemplateHPA.Error())
	case errors.Is(err, pipeline.ErrDeploymentRegistryRequired):
		writeError(c, http.StatusBadRequest, "deployment_registry_required", pipeline.ErrDeploymentRegistryRequired.Error())
	case errors.Is(err, pipeline.ErrDeploymentRegistryUnavailable):
		writeError(c, http.StatusBadRequest, "deployment_registry_unavailable", pipeline.ErrDeploymentRegistryUnavailable.Error())
	case errors.Is(err, pipeline.ErrInvalidApplication), errors.Is(err, pipeline.ErrInvalidApplicationName), errors.Is(err, pipeline.ErrInvalidBuildPlan),
		errors.Is(err, pipeline.ErrInvalidBuildTarget),
		errors.Is(err, pipeline.ErrInvalidBuildPlatform),
		errors.Is(err, pipeline.ErrInvalidScriptEnvironment),
		errors.Is(err, pipeline.ErrInvalidRegistry), errors.Is(err, pipeline.ErrInvalidRegistryName),
		errors.Is(err, pipeline.ErrInvalidRegistryProvider), errors.Is(err, pipeline.ErrInvalidRegistryEndpoint), errors.Is(err, pipeline.ErrRegistryProviderEndpoint),
		errors.Is(err, pipeline.ErrInsecureRegistryEndpoint), errors.Is(err, pipeline.ErrInvalidRegistryNamespace),
		errors.Is(err, pipeline.ErrInvalidRegistryUsername), errors.Is(err, pipeline.ErrInvalidRegistrySecret),
		errors.Is(err, pipeline.ErrInvalidDeploymentPlan), errors.Is(err, pipeline.ErrDeploymentPlanTargetMismatch),
		errors.Is(err, pipeline.ErrComposeSource), errors.Is(err, pipeline.ErrDeploymentInputs), errors.Is(err, pipeline.ErrInvalidWorkflow), errors.Is(err, pipeline.ErrInvalidWorkflowRuntime):
		writeError(c, http.StatusBadRequest, "invalid_delivery_config", err.Error())
	case errors.Is(err, pipeline.ErrWorkflowRuntimeNotPrepared):
		writeError(c, http.StatusConflict, "workflow_runtime_not_prepared", err.Error())
	case errors.Is(err, pipeline.ErrWorkflowRuntimeUnavailable):
		writeError(c, http.StatusServiceUnavailable, "workflow_runtime_unavailable", err.Error())
	case errors.Is(err, deployment.ErrEnvironmentTargetUnavailable):
		writeError(c, http.StatusBadRequest, "environment_target_unavailable", deployment.ErrEnvironmentTargetUnavailable.Error())
	case errors.Is(err, deployment.ErrEnvironmentTargetAmbiguous):
		writeError(c, http.StatusBadRequest, "environment_target_ambiguous", deployment.ErrEnvironmentTargetAmbiguous.Error())
	case errors.Is(err, deployment.ErrInvalidTarget):
		writeError(c, http.StatusBadRequest, "invalid_deployment_target", deployment.ErrInvalidTarget.Error())
	case errors.Is(err, deployment.ErrTargetExists):
		writeError(c, http.StatusConflict, "deployment_target_exists", deployment.ErrTargetExists.Error())
	case errors.Is(err, deployment.ErrTargetNotFound):
		writeError(c, http.StatusNotFound, "deployment_target_not_found", deployment.ErrTargetNotFound.Error())
	case errors.Is(err, pipeline.ErrApplicationExists), errors.Is(err, pipeline.ErrBuildPlanExists),
		errors.Is(err, pipeline.ErrRegistryExists), errors.Is(err, pipeline.ErrDeploymentPlanExists),
		errors.Is(err, pipeline.ErrWorkflowExists), errors.Is(err, pipeline.ErrWorkflowTemplateExists):
		writeError(c, http.StatusConflict, "delivery_config_exists", err.Error())
	case errors.Is(err, pipeline.ErrBuildPlanInUse):
		writeError(c, http.StatusConflict, "build_plan_in_use", err.Error())
	case errors.Is(err, pipeline.ErrDeploymentPlanInUse):
		writeError(c, http.StatusConflict, "deployment_plan_in_use", err.Error())
	case errors.Is(err, pipeline.ErrApplicationNotFound):
		writeError(c, http.StatusNotFound, "application_not_found", err.Error())
	case errors.Is(err, applifetime.ErrExpired):
		writeError(c, http.StatusConflict, "application_expired", applifetime.ErrExpired.Error())
	case errors.Is(err, pipeline.ErrApplicationRunning):
		writeError(c, http.StatusConflict, "application_running", pipeline.ErrApplicationRunning.Error())
	case errors.Is(err, pipeline.ErrApplicationInUse):
		writeError(c, http.StatusConflict, "application_in_use", pipeline.ErrApplicationInUse.Error())
	case errors.Is(err, pipeline.ErrBuildPlanNotFound):
		writeError(c, http.StatusNotFound, "build_plan_not_found", err.Error())
	case errors.Is(err, pipeline.ErrDeploymentPlanNotFound):
		writeError(c, http.StatusNotFound, "deployment_plan_not_found", err.Error())
	case errors.Is(err, pipeline.ErrWorkflowNotFound), errors.Is(err, pipeline.ErrWorkflowTemplateNotFound):
		writeError(c, http.StatusNotFound, "workflow_not_found", err.Error())
	case errors.Is(err, pipeline.ErrPipelineRunNotFound):
		writeError(c, http.StatusNotFound, "pipeline_run_not_found", err.Error())
	case errors.Is(err, pipeline.ErrPipelineRunNotRetryable):
		writeError(c, http.StatusConflict, "pipeline_run_not_retryable", err.Error())
	case errors.Is(err, pipeline.ErrPipelineRepositoryUnavailable):
		writeError(c, http.StatusConflict, "pipeline_repository_unavailable", pipeline.ErrPipelineRepositoryUnavailable.Error())
	case errors.Is(err, pipeline.ErrRetryArtifactInvalid):
		writeError(c, http.StatusConflict, "retry_artifact_unavailable", err.Error())
	case errors.Is(err, pipeline.ErrRetryArtifactsUnavailable):
		writeError(c, http.StatusConflict, "retry_artifacts_unavailable", err.Error())
	case errors.Is(err, pipeline.ErrPipelineRunAwaitingReleasePlan):
		writeError(c, http.StatusConflict, "pipeline_run_managed_by_release_plan", err.Error())
	case errors.Is(err, pipeline.ErrManualCommitRequired):
		writeError(c, http.StatusBadRequest, "manual_commit_required", err.Error())
	case errors.Is(err, pipeline.ErrManualCommitNotFound):
		writeError(c, http.StatusConflict, "manual_commit_changed", err.Error())
	case errors.Is(err, pipeline.ErrManualSelectionInvalid):
		writeError(c, http.StatusBadRequest, "manual_selection_invalid", err.Error())
	case errors.Is(err, pipeline.ErrManualArtifactInvalid):
		writeError(c, http.StatusConflict, "manual_artifact_unavailable", err.Error())
	case errors.Is(err, pipeline.ErrManualReleaseDisabled):
		writeError(c, http.StatusConflict, "manual_release_disabled", err.Error())
	case errors.Is(err, pipeline.ErrPipelineIncomplete):
		writeError(c, http.StatusUnprocessableEntity, "pipeline_incomplete", err.Error())
	case errors.Is(err, pipeline.ErrWorkflowAlreadyLinked), errors.Is(err, pipeline.ErrWorkflowDomainLink):
		writeError(c, http.StatusConflict, "workflow_association_conflict", err.Error())
	case errors.Is(err, pipeline.ErrWorkflowRevisionConflict), errors.Is(err, pipeline.ErrWorkflowTemplateRevisionConflict):
		writeError(c, http.StatusConflict, "workflow_revision_conflict", err.Error())
	case errors.Is(err, pipeline.ErrWorkflowInUse), errors.Is(err, pipeline.ErrWorkflowTemplateInUse):
		writeError(c, http.StatusConflict, "workflow_template_in_use", err.Error())
	case errors.Is(err, pipeline.ErrWorkflowNotActive), errors.Is(err, pipeline.ErrInvalidWorkflowTransition),
		errors.Is(err, pipeline.ErrWorkflowApprovalRequired), errors.Is(err, pipeline.ErrWorkflowSelfApproval), errors.Is(err, cicd.ErrReleaseProtected):
		writeError(c, http.StatusConflict, "workflow_transition_denied", err.Error())
	case errors.Is(err, pipeline.ErrPipelineExecutionRunning):
		writeError(c, http.StatusConflict, "pipeline_execution_running", err.Error())
	case errors.Is(err, pipeline.ErrPipelineExecutionConfig):
		writeError(c, http.StatusUnprocessableEntity, "pipeline_execution_config_invalid", err.Error())
	case errors.Is(err, pipeline.ErrPipelineExecutionUnavailable):
		writeError(c, http.StatusServiceUnavailable, "pipeline_execution_unavailable", err.Error())
	case errors.Is(err, pipeline.ErrRunApprovalUnavailable):
		writeError(c, http.StatusServiceUnavailable, "pipeline_approval_unavailable", err.Error())
	default:
		if !writeRepositoryConnectionError(c, err) {
			writeInternalError(c)
		}
	}
}

func toRegistryInput(request registryRequest) pipeline.RegistryInput {
	return pipeline.RegistryInput{
		Name: request.Name, Provider: request.Provider, Endpoint: request.Endpoint,
		Namespace: request.Namespace, Username: request.Username, Credential: request.Credential,
		AllowInsecureHTTP: request.AllowInsecureHTTP,
	}
}

func toApplicationInput(request applicationRequest) pipeline.ApplicationInput {
	return pipeline.ApplicationInput{
		Name: request.Name, Description: request.Description, RepositoryID: request.RepositoryID,
		WorkflowTemplateID: request.WorkflowTemplateID, EmptyWorkflow: request.EmptyWorkflow, PollIntervalSeconds: request.PollIntervalSeconds,
	}
}

func toWorkflowTemplateInput(request workflowTemplateRequest) pipeline.WorkflowTemplateInput {
	return pipeline.WorkflowTemplateInput{
		Description: request.Description,
		WorkflowInput: pipeline.WorkflowInput{
			ReusableDeploymentPlanName: request.ReusableDeploymentPlanName,
			SaveOnly:                   request.SaveOnly, TaskID: request.TaskID,
			SchemaVersion: request.SchemaVersion, Name: request.Name, Revision: request.Revision, Activate: request.Activate,
			Source: request.Source, Stages: request.Stages,
		},
	}
}

func toWorkflowInput(request workflowRequest) pipeline.WorkflowInput {
	return pipeline.WorkflowInput{
		ReusableDeploymentPlanName: request.ReusableDeploymentPlanName,
		SaveOnly:                   request.SaveOnly, TaskID: request.TaskID,
		SchemaVersion: request.SchemaVersion, Name: request.Name, Revision: request.Revision, Activate: request.Activate,
		Source: request.Source, Stages: request.Stages,
	}
}
