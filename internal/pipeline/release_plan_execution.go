package pipeline

import (
	"context"
	"encoding/json"
	"errors"
	"sort"
	"strings"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"edo/internal/credential"
	"edo/internal/database"
	"edo/internal/model"
)

var (
	ErrInvalidReleasePlanExecution           = errors.New("发布计划执行配置无效，请刷新后重试")
	ErrReleasePlanExecutionExists            = errors.New("发布计划已有执行正在进行，请等待完成后重试")
	ErrReleasePlanExecutionNotFound          = errors.New("发布计划执行不存在")
	ErrReleasePlanExecutionPlanChanged       = errors.New("发布计划已经变更，请刷新后重试")
	ErrReleasePlanExecutionWorkflowChanged   = errors.New("应用流水线已经变更，请刷新后重试")
	ErrReleasePlanExecutionVersionChanged    = errors.New("所选代码版本已经变化，请重新选择")
	ErrReleasePlanExecutionArtifactChanged   = errors.New("所选制品已经不可用或与当前流水线不匹配，请重新选择")
	ErrReleasePlanExecutionTemporarilyFailed = errors.New("发布计划执行暂时不可用，请稍后重试")
)

type ReleasePlanExecutionSelection struct {
	ReleaseGroupApplicationID string
	WorkflowID                string
	ExpectedWorkflowRevision  uint64
	SourceNodeID              string
	Ref                       string
	CommitSHA                 string
	ArtifactID                string
}

type ReleasePlanExecutionInput struct {
	RequestID             string
	ExpectedPlanUpdatedAt time.Time
	Selections            []ReleasePlanExecutionSelection
}

type releasePlanExecutionSnapshot struct {
	Groups []releasePlanExecutionGroupSnapshot `json:"groups"`
}

type releasePlanExecutionGroupSnapshot struct {
	ID            string                          `json:"id"`
	Mode          model.ReleaseGroupMode          `json:"mode"`
	FailurePolicy model.ReleaseGroupFailurePolicy `json:"failure_policy"`
	SortOrder     int                             `json:"sort_order"`
	DependsOn     []string                        `json:"depends_on"`
	ItemIDs       []string                        `json:"item_ids"`
}

type preparedReleasePlanExecutionItem struct {
	item                    model.ReleasePlanExecutionItem
	source                  model.WorkflowNode
	run                     model.PipelineRun
	components              []model.PipelineRunRepository
	applicationRepositoryID string
	applicationDepartmentID string
	workflowUpdatedAt       time.Time
}

type preparedReleasePlanExecution struct {
	execution     model.ReleasePlanExecution
	items         []preparedReleasePlanExecutionItem
	planSignature string
}

type releasePlanExecutionPlanState struct {
	Groups []releasePlanExecutionPlanGroupState `json:"groups"`
}

type releasePlanExecutionPlanGroupState struct {
	ID            string                                     `json:"id"`
	Mode          model.ReleaseGroupMode                     `json:"mode"`
	FailurePolicy model.ReleaseGroupFailurePolicy            `json:"failure_policy"`
	SortOrder     int                                        `json:"sort_order"`
	Applications  []releasePlanExecutionPlanApplicationState `json:"applications"`
	Dependencies  []string                                   `json:"dependencies"`
}

type releasePlanExecutionPlanApplicationState struct {
	ID            string `json:"id"`
	ApplicationID string `json:"application_id"`
	SortOrder     int    `json:"sort_order"`
}

func (s *Service) FindReleasePlanExecution(ctx context.Context, id string) (*model.ReleasePlanExecution, error) {
	var execution model.ReleasePlanExecution
	err := s.db.WithContext(ctx).
		Preload("Items", func(db *gorm.DB) *gorm.DB { return db.Order("sort_order ASC, created_at ASC") }).
		First(&execution, "uuid = ?", strings.TrimSpace(id)).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, ErrReleasePlanExecutionNotFound
	}
	if err != nil {
		s.logReleasePlanExecutionError("release_plan_execution_find", id, err)
		return nil, ErrReleasePlanExecutionTemporarilyFailed
	}
	return &execution, nil
}

// CreateReleasePlanExecution 在一次远端预检全部通过后，原子固化计划、流水线和仓库快照。
// 事务内不会投递构建或部署任务；任务只会在 ReconcileReleasePlanExecution 领取执行槽后产生。
func (s *Service) CreateReleasePlanExecution(
	ctx context.Context,
	planID, actorID string,
	input ReleasePlanExecutionInput,
) (*model.ReleasePlanExecution, error) {
	planID, actorID = strings.TrimSpace(planID), strings.TrimSpace(actorID)
	input.RequestID = strings.TrimSpace(input.RequestID)
	if planID == "" || actorID == "" || input.RequestID == "" || len(input.RequestID) > 128 || input.ExpectedPlanUpdatedAt.IsZero() {
		return nil, ErrInvalidReleasePlanExecution
	}
	if existing, err := s.findReleasePlanExecutionByRequest(ctx, planID, input.RequestID); err == nil {
		return s.FindReleasePlanExecution(ctx, existing.ID)
	} else if !errors.Is(err, gorm.ErrRecordNotFound) {
		s.logReleasePlanExecutionError("release_plan_execution_idempotency_check", planID, err)
		return nil, ErrReleasePlanExecutionTemporarilyFailed
	}
	if _, err := s.findActiveReleasePlanExecution(ctx, planID); err == nil {
		return nil, ErrReleasePlanExecutionExists
	} else if !errors.Is(err, gorm.ErrRecordNotFound) {
		s.logReleasePlanExecutionError("release_plan_execution_active_check", planID, err)
		return nil, ErrReleasePlanExecutionTemporarilyFailed
	}

	prepared, err := s.prepareReleasePlanExecution(ctx, planID, actorID, input)
	if err != nil {
		return nil, err
	}

	s.releasePlanExecutionMu.Lock()
	defer s.releasePlanExecutionMu.Unlock()

	var existingID string
	err = s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var existing model.ReleasePlanExecution
		findExisting := tx.Where("release_plan_id = ? AND request_id = ?", planID, input.RequestID).First(&existing).Error
		if findExisting == nil {
			existingID = existing.ID
			return nil
		}
		if !errors.Is(findExisting, gorm.ErrRecordNotFound) {
			return findExisting
		}
		var activeExecution model.ReleasePlanExecution
		findActive := tx.Where("release_plan_id = ? AND status IN ?", planID, []model.ReleasePlanExecutionStatus{
			model.ReleasePlanExecutionPending, model.ReleasePlanExecutionRunning,
		}).First(&activeExecution).Error
		if findActive == nil {
			return ErrReleasePlanExecutionExists
		}
		if !errors.Is(findActive, gorm.ErrRecordNotFound) {
			return findActive
		}

		var plan model.ReleasePlan
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&plan, "uuid = ?", planID).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrReleasePlanNotFound
			}
			return err
		}
		if !plan.IsActive {
			return ErrReleasePlanDisabled
		}
		if (plan.Status != model.ReleasePlanDraft && plan.Status != model.ReleasePlanActive && plan.Status != model.ReleasePlanCompleted) ||
			!plan.UpdatedAt.Equal(input.ExpectedPlanUpdatedAt) {
			return ErrReleasePlanExecutionPlanChanged
		}
		var currentPlan model.ReleasePlan
		if err := releasePlanQuery(tx).First(&currentPlan, "uuid = ?", planID).Error; err != nil {
			return err
		}
		currentSignature, err := releasePlanExecutionPlanSignature(&currentPlan)
		if err != nil {
			return err
		}
		if currentSignature != prepared.planSignature {
			return ErrReleasePlanExecutionPlanChanged
		}
		lockOrder := make([]int, len(prepared.items))
		for i := range prepared.items {
			lockOrder[i] = i
		}
		sort.Slice(lockOrder, func(i, j int) bool {
			return prepared.items[lockOrder[i]].item.ApplicationID < prepared.items[lockOrder[j]].item.ApplicationID
		})
		repositories := make(runRepositoryOwners, len(prepared.items))
		for _, itemIndex := range lockOrder {
			item := &prepared.items[itemIndex]
			var application model.Application
			if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Select("uuid", "is_active", "repository_id", "department_id", "project_id", "created_by").
				First(&application, "uuid = ?", item.item.ApplicationID).Error; err != nil {
				if errors.Is(err, gorm.ErrRecordNotFound) {
					return ErrInvalidReleasePlanExecution
				}
				return err
			}
			// 仓库轮询会更新应用的同步状态、检查时间和 updated_at，这些运行状态变化
			// 不应让一次已经完成远端 Ref 校验的人工执行被误判为配置冲突。这里只锁定
			// 真正影响本次执行上下文的启用状态、仓库和部门；流水线配置由下方的
			// revision 与 updated_at 单独保护。
			if !application.IsActive || application.ProjectID != plan.ProjectID || application.RepositoryID != item.applicationRepositoryID ||
				application.DepartmentID != item.applicationDepartmentID {
				return ErrReleasePlanExecutionPlanChanged
			}
			repositories.add(&application, item.components)
			var workflow model.ReleaseWorkflow
			if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Select("uuid", "revision", "is_active", "updated_at").
				First(&workflow, "uuid = ? AND application_id = ?", item.run.WorkflowID, item.item.ApplicationID).Error; err != nil {
				if errors.Is(err, gorm.ErrRecordNotFound) {
					return ErrReleasePlanExecutionWorkflowChanged
				}
				return err
			}
			if !workflow.IsActive || workflow.Revision != item.run.WorkflowRevision ||
				!workflow.UpdatedAt.Equal(item.workflowUpdatedAt) {
				return ErrReleasePlanExecutionWorkflowChanged
			}
		}

		// 同一批次按仓库 UUID 统一排序加锁，避免不同应用共享仓库时交叉等待。
		if err := repositories.lock(tx); err != nil {
			return err
		}
		if err := tx.Create(&prepared.execution).Error; err != nil {
			return err
		}
		for i := range prepared.items {
			item := &prepared.items[i]
			if err := tx.Create(&item.run).Error; err != nil {
				return err
			}
			if err := s.appendTriggerLog(ctx, tx, &item.run, item.item.SourceNodeID); err != nil {
				return err
			}
			if len(item.components) > 0 {
				if err := tx.Create(&item.components).Error; err != nil {
					return err
				}
			}
			if err := tx.Create(&item.item).Error; err != nil {
				return err
			}
		}
		if plan.Status == model.ReleasePlanDraft || plan.Status == model.ReleasePlanCompleted {
			now := time.Now().UTC()
			result := tx.Model(&model.ReleasePlan{}).
				Where("uuid = ? AND status = ?", planID, plan.Status).
				Updates(map[string]any{
					"status": model.ReleasePlanActive, "updated_by": actorID, "updated_at": now,
				})
			if result.Error != nil {
				return result.Error
			}
			if result.RowsAffected != 1 {
				return ErrReleasePlanExecutionPlanChanged
			}
		}
		return nil
	})
	if err != nil {
		if errors.Is(err, gorm.ErrDuplicatedKey) {
			if existing, findErr := s.findReleasePlanExecutionByRequest(ctx, planID, input.RequestID); findErr == nil {
				return s.FindReleasePlanExecution(ctx, existing.ID)
			}
		}
		if isReleasePlanExecutionPublicError(err) {
			return nil, err
		}
		s.logReleasePlanExecutionError("release_plan_execution_create", planID, err)
		return nil, ErrReleasePlanExecutionTemporarilyFailed
	}
	if existingID != "" {
		return s.FindReleasePlanExecution(ctx, existingID)
	}
	for i := range prepared.items {
		item := &prepared.items[i]
		s.realtime.PipelineRunCreated(ctx, &item.run)
		s.notifyWorkflowTrigger(ctx, &item.run, item.source)
	}
	return s.FindReleasePlanExecution(ctx, prepared.execution.ID)
}

func (s *Service) prepareReleasePlanExecution(
	ctx context.Context,
	planID, actorID string,
	input ReleasePlanExecutionInput,
) (*preparedReleasePlanExecution, error) {
	var plan model.ReleasePlan
	if err := releasePlanQuery(s.db.WithContext(ctx)).First(&plan, "uuid = ?", planID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrReleasePlanNotFound
		}
		s.logReleasePlanExecutionError("release_plan_execution_preflight_plan", planID, err)
		return nil, ErrReleasePlanExecutionTemporarilyFailed
	}
	if !plan.IsActive {
		return nil, ErrReleasePlanDisabled
	}
	if (plan.Status != model.ReleasePlanDraft && plan.Status != model.ReleasePlanActive && plan.Status != model.ReleasePlanCompleted) ||
		!plan.UpdatedAt.Equal(input.ExpectedPlanUpdatedAt) {
		return nil, ErrReleasePlanExecutionPlanChanged
	}
	planSignature, err := releasePlanExecutionPlanSignature(&plan)
	if err != nil {
		s.logReleasePlanExecutionError("release_plan_execution_preflight_signature", planID, err)
		return nil, ErrReleasePlanExecutionTemporarilyFailed
	}

	selectionByApplication := make(map[string]ReleasePlanExecutionSelection, len(input.Selections))
	for i := range input.Selections {
		selection := input.Selections[i]
		selection.ReleaseGroupApplicationID = strings.TrimSpace(selection.ReleaseGroupApplicationID)
		selection.WorkflowID = strings.TrimSpace(selection.WorkflowID)
		selection.SourceNodeID = strings.TrimSpace(selection.SourceNodeID)
		selection.Ref = strings.TrimSpace(selection.Ref)
		selection.CommitSHA = strings.TrimSpace(selection.CommitSHA)
		selection.ArtifactID = strings.TrimSpace(selection.ArtifactID)
		codeSelected := selection.Ref != "" || selection.CommitSHA != ""
		artifactSelected := selection.ArtifactID != ""
		if selection.ReleaseGroupApplicationID == "" || selection.WorkflowID == "" || selection.SourceNodeID == "" ||
			codeSelected == artifactSelected || (codeSelected && (selection.Ref == "" || selection.CommitSHA == "")) {
			return nil, ErrInvalidReleasePlanExecution
		}
		if _, exists := selectionByApplication[selection.ReleaseGroupApplicationID]; exists {
			return nil, ErrInvalidReleasePlanExecution
		}
		selectionByApplication[selection.ReleaseGroupApplicationID] = selection
	}

	groupApplicationCount := 0
	for i := range plan.Groups {
		groupApplicationCount += len(plan.Groups[i].Applications)
	}
	if len(plan.Groups) != 1 || len(plan.Groups[0].Dependencies) != 0 || groupApplicationCount == 0 ||
		len(selectionByApplication) == 0 || len(selectionByApplication) > groupApplicationCount {
		return nil, ErrInvalidReleasePlanExecution
	}

	now := time.Now().UTC()
	executionID := uuid.NewString()
	prepared := &preparedReleasePlanExecution{
		execution: model.ReleasePlanExecution{
			ID: executionID, ReleasePlanID: plan.ID, RequestID: input.RequestID,
			Status: model.ReleasePlanExecutionPending, ProjectID: plan.ProjectID, DepartmentID: plan.DepartmentID,
			CreatedBy: actorID, CreatedAt: now, UpdatedAt: now,
		},
		items:         make([]preparedReleasePlanExecutionItem, 0, len(selectionByApplication)),
		planSignature: planSignature,
	}
	snapshot := releasePlanExecutionSnapshot{Groups: make([]releasePlanExecutionGroupSnapshot, 0, len(plan.Groups))}
	seenGroupApplications := make(map[string]struct{}, groupApplicationCount)
	seenApplications := make(map[string]struct{}, groupApplicationCount)

	sort.SliceStable(plan.Groups, func(i, j int) bool { return plan.Groups[i].SortOrder < plan.Groups[j].SortOrder })
	for groupIndex := range plan.Groups {
		group := &plan.Groups[groupIndex]
		if len(group.Applications) == 0 ||
			(group.Mode != model.ReleaseGroupParallel && group.Mode != model.ReleaseGroupSequential) ||
			(group.FailurePolicy != model.ReleaseGroupStopOnFailure && group.FailurePolicy != model.ReleaseGroupContinue) {
			return nil, ErrInvalidReleasePlanExecution
		}
		groupSnapshot := releasePlanExecutionGroupSnapshot{
			ID: group.ID, Mode: group.Mode, FailurePolicy: group.FailurePolicy, SortOrder: group.SortOrder,
			DependsOn: make([]string, 0, len(group.Dependencies)), ItemIDs: make([]string, 0, len(group.Applications)),
		}
		for i := range group.Dependencies {
			groupSnapshot.DependsOn = append(groupSnapshot.DependsOn, group.Dependencies[i].DependsOnGroupID)
		}
		sort.Strings(groupSnapshot.DependsOn)
		sort.SliceStable(group.Applications, func(i, j int) bool {
			return group.Applications[i].SortOrder < group.Applications[j].SortOrder
		})
		for applicationIndex := range group.Applications {
			groupApplication := &group.Applications[applicationIndex]
			selection, exists := selectionByApplication[groupApplication.ID]
			if !exists {
				continue
			}
			if _, duplicate := seenGroupApplications[groupApplication.ID]; duplicate {
				return nil, ErrInvalidReleasePlanExecution
			}
			seenGroupApplications[groupApplication.ID] = struct{}{}
			if _, duplicate := seenApplications[groupApplication.ApplicationID]; duplicate {
				return nil, ErrInvalidReleasePlanExecution
			}
			seenApplications[groupApplication.ApplicationID] = struct{}{}

			application, err := s.FindApplication(ctx, groupApplication.ApplicationID)
			if err != nil {
				if !errors.Is(err, ErrApplicationNotFound) {
					s.logReleasePlanExecutionError("release_plan_execution_preflight_application", groupApplication.ApplicationID, err)
				}
				return nil, ErrInvalidReleasePlanExecution
			}
			if application.DepartmentID != plan.DepartmentID || application.ProjectID != plan.ProjectID {
				return nil, ErrInvalidReleasePlanExecution
			}
			workflow, err := s.FindApplicationWorkflow(ctx, application.ID, selection.WorkflowID)
			if err != nil || !application.IsActive || !pipelineExecutionConfiguredForWorkflow(application, workflow) || !workflow.IsActive {
				return nil, ErrInvalidReleasePlanExecution
			}
			if workflow.Revision != selection.ExpectedWorkflowRevision {
				return nil, ErrReleasePlanExecutionWorkflowChanged
			}
			for _, issue := range s.validateWorkflowWithMode(ctx, application, workflow.SchemaVersion, workflow.Source, workflow.Stages, workflowValidationConfiguration) {
				if issue.NodeID == "" || issue.NodeID == workflow.Source.ID || issue.Code == "duplicate_node" {
					s.logger.WarnContext(ctx, "发布计划流水线结构不可执行", "operation", "release_plan_workflow_structure", "workflow_id", workflow.ID, "issue_code", issue.Code, "err", ErrInvalidReleasePlanExecution)
					return nil, ErrInvalidReleasePlanExecution
				}
			}
			source := releasePlanManualSource(workflow, selection.SourceNodeID, selection.Ref)
			if source == nil {
				return nil, ErrInvalidReleasePlanExecution
			}
			ref, commitSHA := selection.Ref, selection.CommitSHA
			var selectedArtifact *manualArtifactSelection
			if selection.ArtifactID != "" {
				selectedArtifact, err = s.validateManualArtifactSelection(ctx, application, workflow, selection.ArtifactID)
				if err != nil {
					s.logReleasePlanExecutionError("release_plan_execution_preflight_artifact", groupApplication.ApplicationID, err)
					return nil, ErrReleasePlanExecutionArtifactChanged
				}
				ref, commitSHA = selectedArtifact.build.Ref, selectedArtifact.build.CommitSHA
			} else {
				ref, commitSHA, err = s.validateManualSelection(ctx, application, selection.Ref, selection.CommitSHA)
				if err != nil {
					if errors.Is(err, credential.ErrApplicationCredentialScope) {
						return nil, credential.ErrApplicationCredentialScope
					}
					if errors.Is(err, ErrManualCommitNotFound) || errors.Is(err, ErrManualCommitRequired) {
						return nil, ErrReleasePlanExecutionVersionChanged
					}
					s.logReleasePlanExecutionError("release_plan_execution_preflight_ref", groupApplication.ApplicationID, err)
					return nil, ErrReleasePlanExecutionTemporarilyFailed
				}
			}

			itemID := uuid.NewString()
			// 分支不符时整个应用跳过。沿用制品只跳过构建和检查，后续部署仍需校验。
			branchMismatch := selectedArtifact == nil && !releasePlanRefMatchesSourceBranch(*source, ref)
			run, err := s.newStageResolvedWorkflowRunWithDatabase(
				ctx, s.db,
				application, workflow, *source, "release_plan", ref, commitSHA,
				actorID, "发布计划等待编排启动", now, !branchMismatch,
			)
			if err != nil {
				if errors.Is(err, ErrKubernetesTemplatePermission) {
					return nil, err
				}
				s.logReleasePlanExecutionError("release_plan_execution_snapshot_workflow", groupApplication.ApplicationID, err)
				return nil, ErrReleasePlanExecutionTemporarilyFailed
			}
			run.ReleasePlanExecutionID = executionID
			run.ReleasePlanExecutionItemID = itemID
			run.Status = model.PipelineRunBlocked
			run.Stage = string(source.Type)
			if ref != "" && commitSHA != "" {
				run.CommitMessage = s.resolveCommitMessage(ctx, application, application.RepositoryID, ref, commitSHA)
			}
			run.Message = "发布计划等待编排启动"
			if selectedArtifact != nil {
				run.CurrentNodeID = selectedArtifact.resumeNode.ID
				run.Stage = "task_succeeded"
				run.ArtifactID = selectedArtifact.artifact.ID
				run.Image = selectedArtifact.artifact.ImageRef
				run.Message = "发布计划已固定已有制品，等待编排启动"
			}
			components, err := pipelineRunRepositories(application, run.ID, ref, commitSHA, now)
			if err != nil {
				s.logReleasePlanExecutionError("release_plan_execution_repository_invariant", groupApplication.ApplicationID, err)
				return nil, ErrReleasePlanExecutionTemporarilyFailed
			}
			if selectedArtifact != nil {
				for i := range components {
					components[i].Status = model.PipelineRunRepositoryReady
				}
			}
			item := model.ReleasePlanExecutionItem{
				ID: itemID, ReleasePlanExecutionID: executionID,
				ReleaseGroupID: group.ID, ReleaseGroupApplicationID: groupApplication.ID,
				ApplicationID: application.ID, WorkflowID: workflow.ID, PipelineRunID: run.ID,
				Status: model.ReleasePlanExecutionItemPending, Ref: ref, CommitSHA: commitSHA,
				SourceNodeID: source.ID, SortOrder: groupApplication.SortOrder,
				Message: "等待发布计划开始", CreatedAt: now, UpdatedAt: now,
			}
			if branchMismatch {
				message := "所选分支不匹配流水线分支条件，后续任务已跳过"
				run.Status, run.Stage, run.Message = model.PipelineRunSkipped, "skipped", message
				item.Status, item.Message, item.StartedAt, item.FinishedAt = model.ReleasePlanExecutionItemSkipped, message, &now, &now
				for i := range components {
					components[i].Status = model.PipelineRunRepositoryReady
				}
			}
			prepared.items = append(prepared.items, preparedReleasePlanExecutionItem{
				item: item, source: *source, run: *run, components: components,
				applicationRepositoryID: application.RepositoryID, applicationDepartmentID: application.DepartmentID,
				workflowUpdatedAt: workflow.UpdatedAt,
			})
			groupSnapshot.ItemIDs = append(groupSnapshot.ItemIDs, itemID)
		}
		snapshot.Groups = append(snapshot.Groups, groupSnapshot)
	}
	if len(seenGroupApplications) != len(selectionByApplication) || !validReleasePlanExecutionDAG(snapshot) {
		return nil, ErrInvalidReleasePlanExecution
	}
	snapshotJSON, err := json.Marshal(snapshot)
	if err != nil {
		s.logReleasePlanExecutionError("release_plan_execution_snapshot_plan", planID, err)
		return nil, ErrReleasePlanExecutionTemporarilyFailed
	}
	prepared.execution.Snapshot = string(snapshotJSON)
	return prepared, nil
}

func releasePlanExecutionPlanSignature(plan *model.ReleasePlan) (string, error) {
	state := releasePlanExecutionPlanState{Groups: make([]releasePlanExecutionPlanGroupState, 0, len(plan.Groups))}
	for i := range plan.Groups {
		group := plan.Groups[i]
		groupState := releasePlanExecutionPlanGroupState{
			ID: group.ID, Mode: group.Mode, FailurePolicy: group.FailurePolicy, SortOrder: group.SortOrder,
			Applications: make([]releasePlanExecutionPlanApplicationState, 0, len(group.Applications)),
			Dependencies: make([]string, 0, len(group.Dependencies)),
		}
		for j := range group.Applications {
			application := group.Applications[j]
			groupState.Applications = append(groupState.Applications, releasePlanExecutionPlanApplicationState{
				ID: application.ID, ApplicationID: application.ApplicationID, SortOrder: application.SortOrder,
			})
		}
		for j := range group.Dependencies {
			groupState.Dependencies = append(groupState.Dependencies, group.Dependencies[j].DependsOnGroupID)
		}
		sort.Slice(groupState.Applications, func(i, j int) bool {
			if groupState.Applications[i].SortOrder == groupState.Applications[j].SortOrder {
				return groupState.Applications[i].ID < groupState.Applications[j].ID
			}
			return groupState.Applications[i].SortOrder < groupState.Applications[j].SortOrder
		})
		sort.Strings(groupState.Dependencies)
		state.Groups = append(state.Groups, groupState)
	}
	sort.Slice(state.Groups, func(i, j int) bool {
		if state.Groups[i].SortOrder == state.Groups[j].SortOrder {
			return state.Groups[i].ID < state.Groups[j].ID
		}
		return state.Groups[i].SortOrder < state.Groups[j].SortOrder
	})
	data, err := json.Marshal(state)
	if err != nil {
		return "", err
	}
	return string(data), nil
}

func releasePlanManualSource(workflow *model.ReleaseWorkflow, sourceNodeID, ref string) *model.WorkflowNode {
	if sourceNodeID == "" {
		return nil
	}
	return manualWorkflowSource(workflow, ref, sourceNodeID)
}

func releasePlanRefMatchesSourceBranch(source model.WorkflowNode, ref string) bool {
	if !strings.HasPrefix(ref, "refs/heads/") {
		return true
	}
	pattern := strings.TrimSpace(source.Config.Branch)
	return pattern == "" || matchWorkflowPattern(pattern, strings.TrimPrefix(ref, "refs/heads/"))
}

func validReleasePlanExecutionDAG(snapshot releasePlanExecutionSnapshot) bool {
	groups := make(map[string]releasePlanExecutionGroupSnapshot, len(snapshot.Groups))
	indegree := make(map[string]int, len(snapshot.Groups))
	outgoing := make(map[string][]string, len(snapshot.Groups))
	for i := range snapshot.Groups {
		group := snapshot.Groups[i]
		if group.ID == "" || len(group.ItemIDs) == 0 {
			return false
		}
		if _, exists := groups[group.ID]; exists {
			return false
		}
		groups[group.ID], indegree[group.ID] = group, 0
	}
	for i := range snapshot.Groups {
		group := snapshot.Groups[i]
		seen := make(map[string]struct{}, len(group.DependsOn))
		for _, dependencyID := range group.DependsOn {
			if dependencyID == group.ID {
				return false
			}
			if _, exists := groups[dependencyID]; !exists {
				return false
			}
			if _, duplicate := seen[dependencyID]; duplicate {
				return false
			}
			seen[dependencyID] = struct{}{}
			indegree[group.ID]++
			outgoing[dependencyID] = append(outgoing[dependencyID], group.ID)
		}
	}
	queue := make([]string, 0, len(groups))
	for id, degree := range indegree {
		if degree == 0 {
			queue = append(queue, id)
		}
	}
	visited := 0
	for len(queue) > 0 {
		id := queue[0]
		queue = queue[1:]
		visited++
		for _, targetID := range outgoing[id] {
			indegree[targetID]--
			if indegree[targetID] == 0 {
				queue = append(queue, targetID)
			}
		}
	}
	return visited == len(groups)
}

func (s *Service) ReconcileReleasePlanExecution(ctx context.Context, executionID string) (*model.ReleasePlanExecution, error) {
	executionID = strings.TrimSpace(executionID)
	if executionID == "" {
		return nil, ErrReleasePlanExecutionNotFound
	}
	s.releasePlanExecutionMu.Lock()
	defer s.releasePlanExecutionMu.Unlock()

	execution, err := s.FindReleasePlanExecution(ctx, executionID)
	if err != nil {
		return nil, err
	}
	if execution.Status == model.ReleasePlanExecutionSucceeded || execution.Status == model.ReleasePlanExecutionFailed {
		return execution, nil
	}
	var snapshot releasePlanExecutionSnapshot
	if json.Unmarshal([]byte(execution.Snapshot), &snapshot) != nil || !validReleasePlanExecutionDAG(snapshot) {
		s.logReleasePlanExecutionError("release_plan_execution_reconcile_snapshot", executionID, errors.New("发布计划执行快照损坏"))
		return nil, ErrReleasePlanExecutionTemporarilyFailed
	}

	if err := s.syncReleasePlanExecutionItems(ctx, execution); err != nil {
		s.logReleasePlanExecutionError("release_plan_execution_reconcile_runs", executionID, err)
		return nil, ErrReleasePlanExecutionTemporarilyFailed
	}
	execution, err = s.FindReleasePlanExecution(ctx, executionID)
	if err != nil {
		return nil, err
	}
	itemByID := make(map[string]*model.ReleasePlanExecutionItem, len(execution.Items))
	for i := range execution.Items {
		itemByID[execution.Items[i].ID] = &execution.Items[i]
	}
	for i := range snapshot.Groups {
		for _, itemID := range snapshot.Groups[i].ItemIDs {
			if itemByID[itemID] == nil {
				s.logReleasePlanExecutionError("release_plan_execution_reconcile_item", executionID, errors.New("发布计划执行项缺失"))
				return nil, ErrReleasePlanExecutionTemporarilyFailed
			}
		}
	}

	blockedGroups, skips := releasePlanExecutionSkips(snapshot, itemByID)
	if len(skips) > 0 {
		now := time.Now().UTC()
		err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
			for itemID, message := range skips {
				item := itemByID[itemID]
				runResult := tx.Model(&model.PipelineRun{}).
					Where(
						"uuid = ? AND release_plan_execution_id = ? AND release_plan_execution_item_id = ? AND status = ?",
						item.PipelineRunID, execution.ID, item.ID, model.PipelineRunBlocked,
					).
					Updates(map[string]any{
						"status": model.PipelineRunSkipped, "stage": "skipped",
						"message": message, "updated_at": now,
					})
				if runResult.Error != nil {
					return runResult.Error
				}
				if runResult.RowsAffected != 1 {
					return ErrInvalidWorkflowTransition
				}
				result := tx.Model(&model.ReleasePlanExecutionItem{}).
					Where("uuid = ? AND status = ?", itemID, model.ReleasePlanExecutionItemPending).
					Updates(map[string]any{
						"status": model.ReleasePlanExecutionItemSkipped, "message": message,
						"finished_at": now, "updated_at": now,
					})
				if result.Error != nil {
					return result.Error
				}
				if result.RowsAffected != 1 {
					return ErrInvalidWorkflowTransition
				}
			}
			return nil
		})
		if err != nil {
			s.logReleasePlanExecutionError("release_plan_execution_reconcile_skip", executionID, err)
			return nil, ErrReleasePlanExecutionTemporarilyFailed
		}
		for itemID, message := range skips {
			item := itemByID[itemID]
			item.Status, item.Message, item.FinishedAt, item.UpdatedAt = model.ReleasePlanExecutionItemSkipped, message, &now, now
			s.realtime.Changed(ctx, "pipeline_runs", item.PipelineRunID)
		}
		blockedGroups, _ = releasePlanExecutionSkips(snapshot, itemByID)
	}

	if releasePlanExecutionAllTerminal(itemByID) {
		status := model.ReleasePlanExecutionSucceeded
		for _, item := range itemByID {
			if item.Status == model.ReleasePlanExecutionItemFailed || item.Status == model.ReleasePlanExecutionItemCanceled {
				status = model.ReleasePlanExecutionFailed
				break
			}
		}
		now := time.Now().UTC()
		updates := map[string]any{"status": status, "finished_at": now, "updated_at": now}
		if execution.StartedAt == nil {
			updates["started_at"] = now
		}
		if err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
			return tx.Model(&model.ReleasePlanExecution{}).Where("uuid = ? AND status IN ?", execution.ID, []model.ReleasePlanExecutionStatus{
				model.ReleasePlanExecutionPending, model.ReleasePlanExecutionRunning,
			}).Updates(updates).Error
		}); err != nil {
			s.logReleasePlanExecutionError("release_plan_execution_reconcile_complete", executionID, err)
			return nil, ErrReleasePlanExecutionTemporarilyFailed
		}
		s.realtime.Changed(ctx, "release_plans", execution.ReleasePlanID)
		return s.FindReleasePlanExecution(ctx, executionID)
	}

	startItemIDs := releasePlanExecutionStartItems(snapshot, itemByID, blockedGroups)
	if len(startItemIDs) == 0 {
		return s.FindReleasePlanExecution(ctx, executionID)
	}
	now := time.Now().UTC()
	claimed := make([]model.ReleasePlanExecutionItem, 0, len(startItemIDs))
	err = s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		for _, itemID := range startItemIDs {
			result := tx.Model(&model.ReleasePlanExecutionItem{}).
				Where("uuid = ? AND release_plan_execution_id = ? AND status = ?", itemID, execution.ID, model.ReleasePlanExecutionItemPending).
				Updates(map[string]any{
					"status": model.ReleasePlanExecutionItemRunning, "message": "流水线正在执行",
					"started_at": now, "finished_at": nil, "updated_at": now,
				})
			if result.Error != nil {
				return result.Error
			}
			if result.RowsAffected == 1 {
				item := *itemByID[itemID]
				item.Status, item.Message, item.StartedAt, item.FinishedAt = model.ReleasePlanExecutionItemRunning, "流水线正在执行", &now, nil
				claimed = append(claimed, item)
			}
		}
		if len(claimed) == 0 {
			return nil
		}
		updates := map[string]any{"status": model.ReleasePlanExecutionRunning, "updated_at": now}
		if execution.StartedAt == nil {
			updates["started_at"] = now
		}
		return tx.Model(&model.ReleasePlanExecution{}).Where("uuid = ?", execution.ID).Updates(updates).Error
	})
	if err != nil {
		s.logReleasePlanExecutionError("release_plan_execution_reconcile_claim", executionID, err)
		return nil, ErrReleasePlanExecutionTemporarilyFailed
	}
	var retry bool
	for i := range claimed {
		if _, err := s.startReleasePlanPipelineRun(ctx, claimed[i].PipelineRunID, execution.CreatedBy); err != nil {
			s.logReleasePlanExecutionError("release_plan_execution_start_run", claimed[i].PipelineRunID, err)
			if releasePlanExecutionPermanentAdvanceError(err) {
				if errors.Is(s.failCurrentExecution(ctx, claimed[i].PipelineRunID, "发布计划启动流水线失败", err), ErrPipelineExecutionState) {
					retry = true
				}
			} else {
				retry = true
			}
		}
	}
	if len(claimed) > 0 {
		s.realtime.Changed(ctx, "release_plans", execution.ReleasePlanID)
	}
	if retry {
		return nil, ErrReleasePlanExecutionTemporarilyFailed
	}
	return s.FindReleasePlanExecution(ctx, executionID)
}

func (s *Service) syncReleasePlanExecutionItems(ctx context.Context, execution *model.ReleasePlanExecution) error {
	if len(execution.Items) == 0 {
		return errors.New("发布计划执行没有应用")
	}
	runIDs := make([]string, 0, len(execution.Items))
	for i := range execution.Items {
		runIDs = append(runIDs, execution.Items[i].PipelineRunID)
	}
	var runs []model.PipelineRun
	if err := s.db.WithContext(ctx).Where("uuid IN ?", runIDs).Find(&runs).Error; err != nil {
		return err
	}
	runByID := make(map[string]model.PipelineRun, len(runs))
	for i := range runs {
		runByID[runs[i].ID] = runs[i]
	}
	if len(runByID) != len(execution.Items) {
		return errors.New("发布计划关联的流水线运行缺失")
	}
	now := time.Now().UTC()
	automaticRuns := make([]model.PipelineRun, 0)
	for i := range execution.Items {
		item := &execution.Items[i]
		if releasePlanExecutionItemTerminal(item.Status) {
			continue
		}
		run := runByID[item.PipelineRunID]
		status, message := item.Status, item.Message
		var finishedAt *time.Time
		switch run.Status {
		case model.PipelineRunSucceeded:
			status, message, finishedAt = model.ReleasePlanExecutionItemSucceeded, "流水线执行成功", &now
		case model.PipelineRunSkipped:
			status, message, finishedAt = model.ReleasePlanExecutionItemSkipped, run.Message, &now
		case model.PipelineRunFailed:
			status, message, finishedAt = model.ReleasePlanExecutionItemFailed, "流水线执行失败", &now
			if run.Stage == rejectedRunStage {
				message = rejectedRunMessage
			}
		case model.PipelineRunCanceled:
			status, message, finishedAt = model.ReleasePlanExecutionItemCanceled, "流水线已取消", &now
		case model.PipelineRunAwaitingApproval:
			status, message = model.ReleasePlanExecutionItemRunning, "等待其他成员审核"
		case model.PipelineRunRunning:
			status, message = model.ReleasePlanExecutionItemRunning, "流水线正在执行"
		case model.PipelineRunBlocked:
			if item.Status == model.ReleasePlanExecutionItemRunning {
				status, message = model.ReleasePlanExecutionItemPending, "等待恢复启动"
			}
		default:
			if item.Status == model.ReleasePlanExecutionItemPending {
				status, message = model.ReleasePlanExecutionItemRunning, "流水线正在执行"
			}
		}
		if releasePlanRunNeedsAutomaticAdvance(&run) {
			automaticRuns = append(automaticRuns, run)
		}
		if status == item.Status && message == item.Message {
			continue
		}
		updates := map[string]any{"status": status, "message": message, "updated_at": now}
		if finishedAt != nil {
			updates["finished_at"] = finishedAt
		}
		if status == model.ReleasePlanExecutionItemPending {
			updates["started_at"] = nil
			updates["finished_at"] = nil
		}
		if err := s.db.WithContext(ctx).Model(&model.ReleasePlanExecutionItem{}).
			Where("uuid = ? AND status = ?", item.ID, item.Status).Updates(updates).Error; err != nil {
			return err
		}
	}
	var retry error
	for i := range automaticRuns {
		if _, _, err := s.advanceRunIfCurrent(ctx, automaticRuns[i], execution.CreatedBy, ""); err != nil {
			if releasePlanExecutionPermanentAdvanceError(err) {
				if errors.Is(s.failExecution(ctx, failureStateForRun(automaticRuns[i]), "流水线继续执行失败", err), ErrPipelineExecutionState) {
					retry = ErrPipelineExecutionState
				}
			} else {
				retry = err
			}
		}
	}
	return retry
}

func releasePlanExecutionSkips(
	snapshot releasePlanExecutionSnapshot,
	items map[string]*model.ReleasePlanExecutionItem,
) (map[string]bool, map[string]string) {
	blocked := make(map[string]bool, len(snapshot.Groups))
	skips := make(map[string]string)
	changed := true
	for changed {
		changed = false
		for i := range snapshot.Groups {
			group := snapshot.Groups[i]
			ownFailure, canceled := false, false
			for _, itemID := range group.ItemIDs {
				status := items[itemID].Status
				if status == model.ReleasePlanExecutionItemCanceled {
					ownFailure, canceled = true, true
					break
				}
				if group.FailurePolicy == model.ReleaseGroupStopOnFailure && status == model.ReleasePlanExecutionItemFailed {
					ownFailure = true
				}
			}
			dependencyFailure := false
			for _, dependencyID := range group.DependsOn {
				if blocked[dependencyID] {
					dependencyFailure = true
					break
				}
			}
			if !ownFailure && !dependencyFailure {
				continue
			}
			if !blocked[group.ID] {
				blocked[group.ID], changed = true, true
			}
			message := "同组应用失败，已按停止策略跳过"
			if canceled {
				message = "同组应用已取消，已跳过"
			} else if dependencyFailure {
				message = "发布计划前置执行失败，已跳过"
			}
			for _, itemID := range group.ItemIDs {
				if items[itemID].Status == model.ReleasePlanExecutionItemPending {
					skips[itemID] = message
					items[itemID].Status = model.ReleasePlanExecutionItemSkipped
					changed = true
				}
			}
		}
	}
	// 上面的传播需要临时改变内存状态；数据库尚未更新时恢复为 pending，
	// 由调用方在事务成功后再写入最终状态。
	for itemID := range skips {
		items[itemID].Status = model.ReleasePlanExecutionItemPending
	}
	return blocked, skips
}

func releasePlanExecutionStartItems(
	snapshot releasePlanExecutionSnapshot,
	items map[string]*model.ReleasePlanExecutionItem,
	blockedGroups map[string]bool,
) []string {
	groups := make(map[string]releasePlanExecutionGroupSnapshot, len(snapshot.Groups))
	for i := range snapshot.Groups {
		groups[snapshot.Groups[i].ID] = snapshot.Groups[i]
	}
	result := make([]string, 0)
	for i := range snapshot.Groups {
		group := snapshot.Groups[i]
		if blockedGroups[group.ID] {
			continue
		}
		ready := true
		for _, dependencyID := range group.DependsOn {
			dependency := groups[dependencyID]
			if blockedGroups[dependencyID] || !releasePlanExecutionGroupTerminal(dependency, items) {
				ready = false
				break
			}
		}
		if !ready {
			continue
		}
		if group.Mode == model.ReleaseGroupParallel {
			for _, itemID := range group.ItemIDs {
				if items[itemID].Status == model.ReleasePlanExecutionItemPending {
					result = append(result, itemID)
				}
			}
			continue
		}
		running := false
		for _, itemID := range group.ItemIDs {
			if items[itemID].Status == model.ReleasePlanExecutionItemRunning {
				running = true
				break
			}
		}
		if running {
			continue
		}
		for _, itemID := range group.ItemIDs {
			if items[itemID].Status == model.ReleasePlanExecutionItemPending {
				result = append(result, itemID)
				break
			}
		}
	}
	return result
}

func releasePlanExecutionGroupTerminal(
	group releasePlanExecutionGroupSnapshot,
	items map[string]*model.ReleasePlanExecutionItem,
) bool {
	for _, itemID := range group.ItemIDs {
		if !releasePlanExecutionItemTerminal(items[itemID].Status) {
			return false
		}
	}
	return true
}

func releasePlanExecutionAllTerminal(items map[string]*model.ReleasePlanExecutionItem) bool {
	if len(items) == 0 {
		return false
	}
	for _, item := range items {
		if !releasePlanExecutionItemTerminal(item.Status) {
			return false
		}
	}
	return true
}

func releasePlanExecutionItemTerminal(status model.ReleasePlanExecutionItemStatus) bool {
	return status == model.ReleasePlanExecutionItemSucceeded || status == model.ReleasePlanExecutionItemFailed ||
		status == model.ReleasePlanExecutionItemSkipped || status == model.ReleasePlanExecutionItemCanceled
}

// startReleasePlanPipelineRun 只读取 PipelineRun.WorkflowSnapshot，因此计划创建后修改当前流水线
// 不会改变本次执行路径。选择代码版本时从代码源开始；选择已有制品时从构建后的审核或部署继续。
func (s *Service) startReleasePlanPipelineRun(ctx context.Context, runID, actorID string) (*model.PipelineRun, error) {
	var run model.PipelineRun
	if err := s.db.WithContext(ctx).First(&run, "uuid = ?", runID).Error; err != nil {
		return nil, err
	}
	snapshot, err := parseWorkflowSnapshot(&run)
	if err != nil {
		return nil, err
	}
	current, exists := workflowFindNode(snapshot.Source, snapshot.Stages, run.CurrentNodeID)
	codeEntry := exists && workflowNodeSupportsManualRelease(current) && run.Stage == string(model.WorkflowNodeTrigger)
	artifactEntry := exists && run.ArtifactID != "" && run.Stage == "task_succeeded" &&
		(current.Type == model.WorkflowNodeBuild || current.Type == model.WorkflowNodeShell)
	if run.Status != model.PipelineRunBlocked || (!codeEntry && !artifactEntry) {
		return nil, ErrInvalidWorkflowTransition
	}
	advanced, _, err := s.advanceRunIfCurrent(ctx, run, actorID, "")
	return advanced, err
}

func releasePlanRunNeedsAutomaticAdvance(run *model.PipelineRun) bool {
	if run.Status == model.PipelineRunReady && run.Stage == "deploy_succeeded" {
		return true
	}
	if run.Status != model.PipelineRunRunning || run.Stage != string(model.WorkflowNodeTrigger) {
		return false
	}
	snapshot, err := parseWorkflowSnapshot(run)
	if err != nil {
		return false
	}
	return snapshot.Source.ID == run.CurrentNodeID && snapshot.Source.Type == model.WorkflowNodeTrigger
}

func releasePlanExecutionPermanentAdvanceError(err error) bool {
	return errors.Is(err, ErrInvalidWorkflowTransition) || errors.Is(err, ErrPipelineExecutionConfig)
}

func (s *Service) ReconcileReleasePlanExecutions(ctx context.Context) error {
	var executionIDs []string
	if err := s.db.WithContext(ctx).Model(&model.ReleasePlanExecution{}).
		Where("status IN ?", []model.ReleasePlanExecutionStatus{
			model.ReleasePlanExecutionPending, model.ReleasePlanExecutionRunning,
		}).Order("id ASC").Pluck("uuid", &executionIDs).Error; err != nil {
		s.logReleasePlanExecutionError("release_plan_execution_reconcile_list", "", err)
		return ErrReleasePlanExecutionTemporarilyFailed
	}
	var result error
	for _, executionID := range executionIDs {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if _, err := s.ReconcileReleasePlanExecution(ctx, executionID); err != nil {
			result = errors.Join(result, err)
		}
	}
	return result
}

func (s *Service) RunReleasePlanExecutionReconciler(ctx context.Context, wake database.QueueSignal) {
	wake.Run(ctx, func() (time.Time, error) {
		err := s.ReconcileReleasePlanExecutions(ctx)
		if err != nil && !errors.Is(err, context.Canceled) {
			s.logReleasePlanExecutionError("release_plan_execution_reconcile", "", err)
		}
		return time.Time{}, err
	})
}

func (s *Service) findReleasePlanExecutionByRequest(ctx context.Context, planID, requestID string) (*model.ReleasePlanExecution, error) {
	var execution model.ReleasePlanExecution
	if err := s.db.WithContext(ctx).First(&execution, "release_plan_id = ? AND request_id = ?", planID, requestID).Error; err != nil {
		return nil, err
	}
	return &execution, nil
}

func (s *Service) findActiveReleasePlanExecution(ctx context.Context, planID string) (*model.ReleasePlanExecution, error) {
	var execution model.ReleasePlanExecution
	if err := s.db.WithContext(ctx).First(&execution, "release_plan_id = ? AND status IN ?", planID, []model.ReleasePlanExecutionStatus{
		model.ReleasePlanExecutionPending, model.ReleasePlanExecutionRunning,
	}).Error; err != nil {
		return nil, err
	}
	return &execution, nil
}

func (s *Service) logReleasePlanExecutionError(operation, id string, err error) {
	if s.logger == nil || err == nil {
		return
	}
	s.logger.Error("发布计划执行失败", "operation", operation, "resource_id", id, "err", err)
}

func isReleasePlanExecutionPublicError(err error) bool {
	return errors.Is(err, ErrReleasePlanNotFound) || errors.Is(err, ErrReleasePlanDisabled) || errors.Is(err, ErrInvalidReleasePlanExecution) ||
		errors.Is(err, ErrReleasePlanExecutionExists) || errors.Is(err, ErrReleasePlanExecutionPlanChanged) ||
		errors.Is(err, ErrReleasePlanExecutionWorkflowChanged) || errors.Is(err, ErrReleasePlanExecutionVersionChanged) ||
		errors.Is(err, ErrReleasePlanExecutionArtifactChanged) || errors.Is(err, ErrPipelineRepositoryUnavailable) ||
		errors.Is(err, credential.ErrApplicationCredentialScope)
}
