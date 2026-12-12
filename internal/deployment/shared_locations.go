package deployment

import (
	"context"
	"errors"
	"maps"
	"slices"
	"strings"

	"gorm.io/gorm"

	"edo/internal/access"
	"edo/internal/database"
	"edo/internal/infrastructure"
	"edo/internal/kube"
	"edo/internal/model"
)

type locationReaderKey struct{}

type locationReader struct {
	id, departmentID string
	version          uint64
	superuser        bool
}

func locationIdentity(user *model.User) locationReader {
	if user == nil || !user.IsActive {
		return locationReader{}
	}
	return locationReader{user.ID, user.DepartmentID, user.AuthVersion, user.IsSuperuser}
}

// WithLocationReader 固定本次登录身份。在项目权限、平台权限和请求身份不一致时不能展示共享位置。
func WithLocationReader(ctx context.Context, actor *model.User) context.Context {
	return context.WithValue(ctx, locationReaderKey{}, locationIdentity(actor))
}

// 共享位置只用于列表和运行摘要。控制、回退、历史和配置仍只从原项目读取。
func (s *Service) sharedApplicationLocations(ctx context.Context, deploymentID string) ([]LocationRecord, error) {
	scope, ok := database.DepartmentScopeFromContext(ctx)
	if !ok || scope.ProjectID == "" || scope.DepartmentID == "" || scope.UserID == "" {
		return nil, nil
	}
	var rows []LocationRecord
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		// 仅此查询和下方按结果编号加载的绑定读取原项目，授权始终使用访问项目和登录人。
		ownerDB := tx.WithContext(database.WithDepartmentScope(ctx, database.DepartmentScope{UserID: scope.UserID, DepartmentID: scope.DepartmentID}))
		candidates, err := sharedLocationCandidates(ownerDB, scope, deploymentID)
		if err != nil || len(candidates) == 0 {
			return err
		}
		project, err := access.FreshProjectPermissions(tx, ctx, scope.UserID, scope.ProjectID)
		if err != nil || !project.Permissions["application.read"] || !project.Permissions[access.PermissionDeploymentRead] {
			return err
		}
		identity := locationIdentity(&project.User)
		if reader, ok := ctx.Value(locationReaderKey{}).(locationReader); ok && reader != identity {
			return nil
		}
		actor, err := access.FreshPlatformPermissions(tx, ctx, scope.UserID)
		if err != nil || locationIdentity(&actor.User) != identity || !actor.Permissions[access.PermissionClusterRead] ||
			!actor.User.IsSuperuser && (actor.User.DepartmentID != scope.DepartmentID || scope.AllDepartments) {
			return err
		}
		policy, err := infrastructure.LoadUsePolicy(tx, ctx, scope.ProjectID, scope.UserID, s.logger)
		if err != nil {
			return err
		}
		allowed, err := sharedLocationTargets(tx, candidates, actor, policy)
		if err != nil || len(allowed) == 0 {
			return err
		}
		rows, err = boundSharedLocations(ownerDB, allowed)
		return err
	})
	if errors.Is(err, access.ErrAccessDelegationDenied) || errors.Is(err, infrastructure.ErrDenied) {
		return nil, nil
	}
	if err != nil {
		s.logger.ErrorContext(ctx, "核验共享应用实例失败", "operation", "shared_application_locations", "project_id", scope.ProjectID, "user_id", scope.UserID, "deployment_id", deploymentID, "err", err)
		return nil, errors.New("读取应用部署位置失败，请稍后重试")
	}
	return rows, nil
}

func sharedLocationCandidates(db *gorm.DB, scope database.DepartmentScope, deploymentID string) ([]LocationRecord, error) {
	// 与 currentDeployment 保持相同的应用、方案和目标身份。删除、改绑及按编号读取均不能回退到更早的成功记录。
	const fields = "uuid, project_id, department_id, pipeline_run_id, workflow_node_id, target_id, target_name, platform, environment_id, host_id, runtime_id, namespace, workload_name, container_name, deployment_plan_id, deployment_plan_kind, compose_service, operation, image_display, status, created_at, updated_at, finished_at"
	columns := "d." + strings.ReplaceAll(fields, ", ", ", d.")
	q := db.Table("deployment_records AS d").
		Joins("JOIN pipeline_runs AS r ON r.uuid = d.pipeline_run_id AND r.project_id = d.project_id AND r.department_id = d.department_id AND (d.application_id = '' OR d.application_id = r.application_id)").
		Joins("JOIN applications AS app ON app.uuid = r.application_id AND app.project_id = d.project_id AND app.department_id = d.department_id AND app.deleted_at IS NULL AND app.is_active = ?", true).
		Joins("JOIN application_project_assignments AS a ON a.application_id = app.uuid AND a.target_project_id = ?", scope.ProjectID).
		Joins("JOIN projects AS owner ON owner.uuid = app.project_id AND owner.is_active = ? AND (owner.department_id = app.department_id OR owner.is_default = ?)", true, true).
		Where("d.department_id = ? AND d.project_id <> ?", scope.DepartmentID, scope.ProjectID).
		Where("d.status = ? AND d.runtime_deleted_at IS NULL AND d.deployment_plan_id <> '' AND d.target_id <> '' AND r.workflow_id <> ''", model.DeploymentSucceeded).
		Where(`NOT EXISTS (SELECT 1 FROM deployment_records newer
			WHERE newer.project_id = d.project_id AND newer.department_id = d.department_id AND newer.status = d.status
			AND newer.deployment_plan_id = d.deployment_plan_id AND newer.target_id = d.target_id AND newer.id > d.id
			AND (newer.application_id = app.uuid OR (newer.application_id = '' AND EXISTS (
				SELECT 1 FROM pipeline_runs legacy WHERE legacy.uuid = newer.pipeline_run_id
				AND legacy.project_id = d.project_id AND legacy.department_id = d.department_id AND legacy.application_id = app.uuid))))`)
	if deploymentID != "" {
		q = q.Where("d.uuid = ?", deploymentID)
		columns += ", d.kubernetes_uid"
	}
	var rows []LocationRecord
	err := q.Select(columns + ", app.uuid AS application_id, r.workflow_id").Order("d.id DESC").Find(&rows).Error
	return rows, err
}

func sharedLocationTargets(tx *gorm.DB, rows []LocationRecord, actor *access.FreshProjectAuthorization, policy infrastructure.UsePolicy) ([]LocationRecord, error) {
	clusters, hosts := map[string]bool{}, map[string]bool{}
	for _, row := range rows {
		switch row.Platform {
		case model.DeploymentKubernetes:
			if row.RuntimeID != "" && row.WorkloadName != "" {
				clusters[row.RuntimeID] = true
			}
		case model.DeploymentDocker:
			if row.HostID != "" && row.RuntimeID != "" {
				hosts[row.HostID] = true
			}
		}
	}
	canRead, err := kube.DeploymentReadFilter(tx, slices.Collect(maps.Keys(clusters)), actor, policy)
	if err != nil {
		return nil, err
	}
	type dockerLocation struct{ HostID, RuntimeID, DepartmentID, ProjectID string }
	endpoints := map[dockerLocation]bool{}
	if len(hosts) > 0 {
		var targets []dockerLocation
		err := tx.Model(&model.Host{}).
			Select("hosts.uuid AS host_id, ep.uuid AS runtime_id, hosts.department_id, hosts.project_id").
			Joins("JOIN docker_endpoints AS ep ON ep.host_id = hosts.uuid AND ep.project_id = hosts.project_id AND ep.department_id = hosts.department_id AND ep.is_active = ?", true).
			Where("hosts.uuid IN ? AND hosts.is_active = ?", slices.Collect(maps.Keys(hosts)), true).Find(&targets).Error
		if err != nil {
			return nil, err
		}
		for _, target := range targets {
			if policy.AllowsHost(model.Host{ID: target.HostID, DepartmentID: target.DepartmentID, IsActive: true}) {
				endpoints[target] = true
			}
		}
	}
	return slices.DeleteFunc(rows, func(row LocationRecord) bool {
		switch row.Platform {
		case model.DeploymentKubernetes:
			return row.HostID != "" || row.WorkloadName == "" || !canRead(row.RuntimeID, row.Namespace)
		case model.DeploymentDocker:
			return !endpoints[dockerLocation{row.HostID, row.RuntimeID, row.DepartmentID, row.ProjectID}]
		}
		return true
	}), nil
}

// 一次读取实际流水线，按需批量读取引用方案及目标。共享记录必须仍由原流水线绑定。
func boundSharedLocations(db *gorm.DB, rows []LocationRecord) ([]LocationRecord, error) {
	ids := map[string]bool{}
	for _, r := range rows {
		ids[r.WorkflowID] = true
	}
	var flows []model.ReleaseWorkflow
	if err := db.Select("uuid", "project_id", "department_id", "application_id", "stages").Where("uuid IN ?", slices.Collect(maps.Keys(ids))).Find(&flows).Error; err != nil {
		return nil, err
	}
	byID := make(map[string]model.ReleaseWorkflow, len(flows))
	for _, flow := range flows {
		byID[flow.ID] = flow
	}
	refs := map[string][]locationBinding{}
	planIDs := map[string]bool{}
	for i := range rows {
		row := &rows[i]
		flow := byID[row.WorkflowID]
		if flow.ProjectID != row.ProjectID || flow.DepartmentID != row.DepartmentID || flow.ApplicationID != row.ApplicationID {
			continue
		}
		inline, bindings := locationReferences(&row.DeploymentRecord, []model.ReleaseWorkflow{flow})
		row.SharedReadOnly = inline
		refs[row.ID] = bindings
		for _, ref := range bindings {
			planIDs[ref.task.Config.DeploymentPlanID] = true
		}
	}
	plans := map[string]model.DeploymentPlan{}
	if len(planIDs) > 0 {
		var values []model.DeploymentPlan
		if err := db.Select("uuid", "project_id", "department_id", "kind", "deployment_target_id", "service_name").
			Preload("DeploymentTarget", "is_active = ?", true).Where("uuid IN ? AND is_active = ?", slices.Collect(maps.Keys(planIDs)), true).Find(&values).Error; err != nil {
			return nil, err
		}
		for _, plan := range values {
			if t := plan.DeploymentTarget; plan.DeploymentTargetID != "" && (t == nil || t.ProjectID != plan.ProjectID || t.DepartmentID != plan.DepartmentID) {
				continue
			}
			plans[plan.ID] = plan
		}
	}
	for i := range rows {
		row := &rows[i]
		for _, ref := range refs[row.ID] {
			plan := plans[ref.task.Config.DeploymentPlanID]
			if plan.ProjectID == row.ProjectID && plan.DepartmentID == row.DepartmentID && ref.matches(&row.DeploymentRecord, plan) {
				row.SharedReadOnly = true
				break
			}
		}
	}
	return slices.DeleteFunc(rows, func(row LocationRecord) bool { return !row.SharedReadOnly }), nil
}
