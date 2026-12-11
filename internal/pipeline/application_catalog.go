package pipeline

import (
	"context"
	"errors"
	"log/slog"
	"slices"

	"edo/internal/access"
	"edo/internal/configfile"
	"edo/internal/database"
	"edo/internal/dockerengine"
	"edo/internal/infrastructure"
	"edo/internal/model"
)

var ErrAssignedApplicationResource = errors.New("只能选择此应用已关联的资源，请在应用所属项目调整资源关联")

// ApplicationOperationResources 仅提供当前应用的操作候选项，不暴露所属项目的完整目录或连接凭据。
type ApplicationOperationResources struct {
	ApplicationID        string           `json:"application_id"`
	OwnerProjectID       string           `json:"owner_project_id"`
	AccessProjectID      string           `json:"access_project_id"`
	Repositories         []map[string]any `json:"repositories"`
	BuildPlans           []map[string]any `json:"build_plans"`
	ImageRegistries      []map[string]any `json:"image_registries"`
	DeploymentPlans      []map[string]any `json:"deployment_plans"`
	Environments         []map[string]any `json:"environments"`
	Clusters             []map[string]any `json:"clusters"`
	DeliveryVariables    []map[string]any `json:"delivery_variables"`
	Databases            []map[string]any `json:"databases"`
	Hosts                []map[string]any `json:"hosts"`
	NotificationChannels []map[string]any `json:"notification_channels"`
	DockerEndpoints      []map[string]any `json:"docker_endpoints"`
}

type applicationResourceSet map[string]map[string]bool

func (r applicationResourceSet) add(kind, id string) {
	if id == "" {
		return
	}
	if r[kind] == nil {
		r[kind] = map[string]bool{}
	}
	r[kind][id] = true
}
func (r applicationResourceSet) ids(kind string) []string {
	ids := make([]string, 0, len(r[kind]))
	for id := range r[kind] {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	return ids
}

type applicationVariableReference struct{ name, usage, environmentID, planID string }
type applicationReferences struct {
	ids       applicationResourceSet
	variables []applicationVariableReference
	targets   []model.DeploymentTarget
}

func newApplicationReferences() *applicationReferences {
	return &applicationReferences{ids: applicationResourceSet{}}
}
func (r *applicationReferences) target(t *model.DeploymentTarget) {
	if t == nil {
		return
	}
	r.targets = append(r.targets, *t)
	r.ids.add("environment", t.EnvironmentID)
	r.ids.add("host", t.HostID)
	for _, id := range t.HostIDs {
		r.ids.add("host", id)
	}
	switch t.Platform {
	case model.DeploymentKubernetes:
		r.ids.add("cluster", t.RuntimeID)
	case model.DeploymentDocker:
		r.ids.add("docker_endpoint", t.RuntimeID)
	}
}
func (r *applicationReferences) inputs(inputs []model.DeploymentInput) {
	for _, input := range inputs {
		r.ids.add("delivery_variable", input.ConfigurationID)
		r.ids.add("image_registry", input.RegistryID)
		r.ids.add("build_plan", input.ArtifactBuildPlanID)
	}
}
func (r *applicationReferences) node(kind model.WorkflowNodeType, c model.WorkflowNodeConfig, environmentID string, depth int) error {
	if depth > 16 {
		return ErrAssignedApplicationResource
	}
	r.ids.add("build_plan", c.BuildPlanID)
	r.ids.add("build_plan", c.ArtifactBuildPlanID)
	r.ids.add("deployment_plan", c.DeploymentPlanID)
	r.ids.add("image_registry", c.DeploymentRegistryID)
	r.ids.add("environment", c.VariableEnvironmentID)
	r.ids.add("host", c.ExecutionHostID)
	if c.InlineBuild != nil {
		r.ids.add("image_registry", c.InlineBuild.ImageRegistryID)
	}
	if c.InlineDeploymentPlan != nil {
		p := c.InlineDeploymentPlan
		r.target(p.DeploymentTarget)
		if p.DeploymentTarget != nil {
			environmentID = p.DeploymentTarget.EnvironmentID
		}
		if p.ExecutionConfig != nil {
			if err := r.node(kind, p.ExecutionConfig.NodeConfig(), environmentID, depth+1); err != nil {
				return err
			}
		}
	}
	if o := c.DeploymentOverride; o != nil {
		if o.DeploymentTarget != nil {
			target := *o.DeploymentTarget
			if target.Platform == "" {
				target.Platform = model.DeploymentKubernetes
			}
			r.target(&target)
			environmentID = target.EnvironmentID
		}
		if o.DeploymentRegistryID != nil {
			r.ids.add("image_registry", *o.DeploymentRegistryID)
		}
		if o.DeploymentInputs != nil {
			r.inputs(*o.DeploymentInputs)
		}
		if p := o.PlanSnapshot; p != nil {
			r.ids.add("deployment_target", p.DeploymentTargetID)
			r.target(p.DeploymentTarget)
			if p.DeploymentTarget != nil {
				environmentID = p.DeploymentTarget.EnvironmentID
			}
			if p.ExecutionConfig != nil {
				if err := r.node(kind, p.ExecutionConfig.NodeConfig(), environmentID, depth+1); err != nil {
					return err
				}
			}
		}
	}
	for _, rule := range c.Notifications {
		r.ids.add("notification_channel", rule.ChannelID)
	}
	if c.Migration != nil {
		r.ids.add("application_database", c.Migration.DatabaseID)
	}
	for _, file := range c.ConfigurationFiles {
		r.ids.add("delivery_variable", file.ID)
	}
	if c.ComposeSource != nil {
		r.ids.add("delivery_variable", c.ComposeSource.ConfigurationID)
	}
	r.inputs(c.DeploymentInputs)
	usage := "build"
	if kind == model.WorkflowNodeDeploy {
		usage = "deploy"
	} else {
		environmentID = c.VariableEnvironmentID
	}
	for _, name := range c.VariableNames {
		r.variables = append(r.variables, applicationVariableReference{name, usage, environmentID, c.DeploymentPlanID})
	}
	return nil
}
func (r *applicationReferences) workflow(source model.WorkflowNode, stages []model.WorkflowStage) error {
	if err := r.node(source.Type, source.Config, "", 0); err != nil {
		return err
	}
	for _, stage := range stages {
		for _, task := range stage.Tasks {
			if err := r.node(task.Type, task.Config, "", 0); err != nil {
				return err
			}
		}
	}
	return nil
}

type applicationResourceSnapshot struct {
	app              model.Application
	refs             *applicationReferences
	allowed          applicationResourceSet
	repositories     []model.GitRepository
	builds           []model.BuildPlan
	registries       []model.ImageRegistry
	plans            []model.DeploymentPlan
	targets          []model.DeploymentTarget
	environments     []model.Environment
	clusters         []model.KubernetesCluster
	variables        []model.DeliveryVariable
	databases        []model.ApplicationDatabase
	hosts            []model.Host
	channels         []model.NotificationChannel
	environmentHosts []model.EnvironmentHost
	capabilities     []model.HostCapability
	dockerEndpoints  []model.DockerEndpoint
}

func (s *Service) applicationCatalogAuthorization(ctx context.Context, appID string) (*access.FreshProjectAuthorization, error) {
	if err := authorizeApplicationSuperuser(ctx, s.db, appID, "application.read"); err != nil {
		return nil, err
	}
	scope, _ := database.DepartmentScopeFromContext(ctx)
	grant := access.ApplicationExecutionAccessFromContext(ctx)
	if grant.ApplicationID != "" && grant.ApplicationID != appID {
		return nil, access.ErrAccessDelegationDenied
	}
	auth, err := access.FreshApplicationExecutionPermissions(s.db, ctx, scope.UserID, grant)
	if err != nil {
		return nil, err
	}
	if !auth.Permissions["application.read"] {
		return nil, access.ErrAccessDelegationDenied
	}
	return auth, nil
}
func (s *Service) catalogError(ctx context.Context, appID, operation string, err error) {
	logger := s.logger
	if logger == nil {
		logger = slog.Default()
	}
	scope, _ := database.DepartmentScopeFromContext(ctx)
	logger.WarnContext(ctx, "读取应用操作资源失败", "operation", operation, "application_id", appID, "owner_project_id", scope.ProjectID, "access_project_id", access.ApplicationExecutionAccessFromContext(ctx).ProjectID, "err", err)
}

// AllowedApplicationResourceIDs 重新读取准确应用当前引用；不使用项目迁移图或未结束任务作为阻塞条件。
func (s *Service) AllowedApplicationResourceIDs(ctx context.Context, appID string) (map[string]map[string]bool, error) {
	if _, err := s.applicationCatalogAuthorization(ctx, appID); err != nil {
		s.catalogError(ctx, appID, "application_resource_authorization", err)
		return nil, err
	}
	snapshot, err := s.applicationResourceSnapshot(ctx, appID)
	if err != nil {
		s.catalogError(ctx, appID, "application_resource_references", err)
		return nil, err
	}
	return snapshot.allowed, nil
}

func (s *Service) applicationResourceSnapshot(ctx context.Context, appID string) (*applicationResourceSnapshot, error) {
	d := &applicationResourceSnapshot{refs: newApplicationReferences(), allowed: applicationResourceSet{}}
	scope, ok := database.DepartmentScopeFromContext(ctx)
	if !ok || scope.ProjectID == "" {
		return nil, access.ErrAccessDelegationDenied
	}
	db := s.db.WithContext(ctx)
	if err := db.Select("uuid", "project_id", "department_id", "repository_id").Where("uuid = ? AND project_id = ? AND department_id = ?", appID, scope.ProjectID, scope.DepartmentID).First(&d.app).Error; err != nil {
		return nil, err
	}
	if _, superuser := ctx.Value(applicationSuperuserKey{}).(ApplicationResourceAccess); superuser {
		return s.applicationOwnerResourceSnapshot(ctx, d)
	}
	d.refs.ids.add("repository", d.app.RepositoryID)
	var associations []model.ApplicationRepository
	if err := db.Where("application_id = ?", appID).Find(&associations).Error; err != nil {
		return nil, err
	}
	for _, item := range associations {
		d.refs.ids.add("repository", item.RepositoryID)
	}
	var workflows []model.ReleaseWorkflow
	if err := db.Select("uuid", "source", "stages").Where("application_id = ?", appID).Find(&workflows).Error; err != nil {
		return nil, err
	}
	for _, w := range workflows {
		if err := d.refs.workflow(w.Source, w.Stages); err != nil {
			return nil, err
		}
	}
	// 方案和目标按每层新增编号批量展开，不逐条查询 SQL。
	visited := applicationResourceSet{}
	for round := 0; round < 16; round++ {
		progress := false
		for _, kind := range []string{"build_plan", "deployment_plan", "deployment_target", "docker_endpoint"} {
			ids := []string{}
			for _, id := range d.refs.ids.ids(kind) {
				if !visited[kind][id] {
					ids = append(ids, id)
					visited.add(kind, id)
				}
			}
			if len(ids) == 0 {
				continue
			}
			if len(ids) > 5000 {
				return nil, ErrAssignedApplicationResource
			}
			progress = true
			switch kind {
			case "build_plan":
				var rows []model.BuildPlan
				if err := db.Where("uuid IN ?", ids).Order("name, uuid").Find(&rows).Error; err != nil {
					return nil, err
				}
				for _, row := range rows {
					d.allowed.add(kind, row.ID)
					d.refs.ids.add("image_registry", row.ImageRegistryID)
				}
				d.builds = append(d.builds, rows...)
			case "deployment_plan":
				var rows []model.DeploymentPlan
				if err := db.Where("uuid IN ?", ids).Order("name, uuid").Find(&rows).Error; err != nil {
					return nil, err
				}
				for _, row := range rows {
					d.allowed.add(kind, row.ID)
					d.refs.ids.add("deployment_target", row.DeploymentTargetID)
					if row.ExecutionConfig != nil {
						config := row.ExecutionConfig.NodeConfig()
						config.DeploymentPlanID = row.ID
						if err := d.refs.node(model.WorkflowNodeDeploy, config, "", 0); err != nil {
							return nil, err
						}
					}
				}
				d.plans = append(d.plans, rows...)
			case "deployment_target":
				var rows []model.DeploymentTarget
				if err := db.Where("uuid IN ?", ids).Order("name, uuid").Find(&rows).Error; err != nil {
					return nil, err
				}
				for _, row := range rows {
					d.allowed.add(kind, row.ID)
					d.refs.target(&row)
				}
				d.targets = append(d.targets, rows...)
			case "docker_endpoint":
				ownerIDs := []string{}
				for _, id := range ids {
					if dockerengine.IsLocalEndpointID(id) {
						if s.docker != nil {
							endpoint, err := s.docker.Find(ctx, id)
							if err != nil && !errors.Is(err, dockerengine.ErrEndpointNotFound) {
								return nil, err
							}
							if endpoint != nil {
								d.allowed.add(kind, endpoint.ID)
								d.refs.ids.add("host", endpoint.HostID)
								d.dockerEndpoints = append(d.dockerEndpoints, *endpoint)
							}
						}
					} else {
						ownerIDs = append(ownerIDs, id)
					}
				}
				if len(ownerIDs) > 0 {
					var rows []model.DockerEndpoint
					if err := db.Select("uuid", "host_id", "name", "is_active").Where("uuid IN ?", ownerIDs).Find(&rows).Error; err != nil {
						return nil, err
					}
					for _, row := range rows {
						d.allowed.add(kind, row.ID)
						d.refs.ids.add("host", row.HostID)
					}
					d.dockerEndpoints = append(d.dockerEndpoints, rows...)
				}
			}
		}
		if !progress {
			break
		}
		if round == 15 {
			return nil, ErrAssignedApplicationResource
		}
	}
	// 变量只读取元数据；名称引用按实际用途和环境解析，不能把同名的其他应用配置加入目录。
	names := []string{}
	for _, ref := range d.refs.variables {
		names = append(names, ref.name)
	}
	if err := db.Where("application_id = ? OR (application_id = '' AND (uuid IN ? OR name IN ?))", appID, d.refs.ids.ids("delivery_variable"), names).Order("name, uuid").Find(&d.variables).Error; err != nil {
		return nil, err
	}
	d.resolveVariableEnvironments()
	d.variables = slices.DeleteFunc(d.variables, func(v model.DeliveryVariable) bool {
		wanted := v.ApplicationID == appID || d.refs.ids["delivery_variable"][v.ID]
		for _, ref := range d.refs.variables {
			if variableMatchesReference(v, ref) {
				wanted = true
				break
			}
		}
		if wanted {
			d.allowed.add("delivery_variable", v.ID)
			d.refs.ids.add("environment", v.EnvironmentID)
		}
		return !wanted
	})
	if ids := d.refs.ids.ids("application_database"); len(ids) > 0 {
		if err := db.Select("uuid", "name", "driver", "application_id", "environment_id", "is_active", "project_id").Where("uuid IN ? AND application_id = ?", ids, appID).Order("name, uuid").Find(&d.databases).Error; err != nil {
			return nil, err
		}
		for _, row := range d.databases {
			d.allowed.add("application_database", row.ID)
			d.refs.ids.add("environment", row.EnvironmentID)
		}
	}
	// 环境仅补全目录祖先；关联主机仍限定为应用显式选定的主机，不扩展兄弟资源。
	for round := 0; round < 32; round++ {
		ids := []string{}
		for _, id := range d.refs.ids.ids("environment") {
			if !visited["environment"][id] {
				ids = append(ids, id)
				visited.add("environment", id)
			}
		}
		if len(ids) == 0 {
			break
		}
		var rows []model.Environment
		if err := db.Where("uuid IN ?", ids).Order("name, uuid").Find(&rows).Error; err != nil {
			return nil, err
		}
		for _, row := range rows {
			d.allowed.add("environment", row.ID)
			d.refs.ids.add("environment", row.ParentID)
		}
		d.environments = append(d.environments, rows...)
		if round == 31 {
			return nil, ErrAssignedApplicationResource
		}
	}
	for _, item := range []struct {
		kind    string
		dst     any
		columns string
	}{
		{"repository", &d.repositories, "uuid,name,provider,default_branch"},
		{"image_registry", &d.registries, "uuid,name,provider,endpoint,namespace,is_active,project_id"},
		{"cluster", &d.clusters, "uuid,name,department_id,default_namespace,is_active"},
		{"host", &d.hosts, "uuid,name,department_id,mode,is_builtin,is_active,architecture"},
		{"notification_channel", &d.channels, "uuid,name,type,is_active"},
	} {
		ids := d.refs.ids.ids(item.kind)
		if len(ids) == 0 {
			continue
		}
		if err := db.Select(item.columns).Where("uuid IN ?", ids).Order("name, uuid").Find(item.dst).Error; err != nil {
			return nil, err
		}
	}
	for _, r := range d.repositories {
		d.allowed.add("repository", r.ID)
	}
	for _, r := range d.registries {
		d.allowed.add("image_registry", r.ID)
	}
	for _, r := range d.clusters {
		d.allowed.add("cluster", r.ID)
	}
	for _, r := range d.hosts {
		d.allowed.add("host", r.ID)
	}
	for _, r := range d.channels {
		d.allowed.add("notification_channel", r.ID)
	}
	if ids := d.allowed.ids("host"); len(ids) > 0 {
		if err := db.Where("host_id IN ?", ids).Find(&d.environmentHosts).Error; err != nil {
			return nil, err
		}
		if err := db.Where("host_id IN ?", ids).Find(&d.capabilities).Error; err != nil {
			return nil, err
		}
	}
	return d, nil
}

// 超管使用应用所属项目的完整候选；普通分配访问仍只读取应用已有关联。
func (s *Service) applicationOwnerResourceSnapshot(ctx context.Context, d *applicationResourceSnapshot) (*applicationResourceSnapshot, error) {
	db := s.db.WithContext(ctx)
	for _, item := range []struct {
		dst     any
		columns string
	}{
		{&d.repositories, "uuid,name,provider,default_branch"},
		{&d.builds, "*"}, {&d.plans, "*"}, {&d.targets, "*"},
		{&d.registries, "uuid,name,provider,endpoint,namespace,is_active,project_id"},
		{&d.environments, "*"},
		{&d.clusters, "uuid,name,department_id,default_namespace,is_active"},
		{&d.hosts, "uuid,name,department_id,mode,is_builtin,is_active,architecture"},
		{&d.channels, "uuid,name,type,is_active"},
	} {
		if err := db.Select(item.columns).Order("name, uuid").Find(item.dst).Error; err != nil {
			return nil, err
		}
	}
	if err := db.Where("application_id IN ?", []string{"", d.app.ID}).Find(&d.variables).Error; err != nil {
		return nil, err
	}
	if err := db.Select("uuid,name,driver,application_id,environment_id,is_active,project_id").Where("application_id = ?", d.app.ID).Find(&d.databases).Error; err != nil {
		return nil, err
	}
	for _, environment := range d.environments {
		d.allowed.add("environment", environment.ID)
	}
	hostIDs := make([]string, 0, len(d.hosts))
	for _, host := range d.hosts {
		hostIDs = append(hostIDs, host.ID)
	}
	if len(hostIDs) > 0 {
		if err := db.Where("host_id IN ?", hostIDs).Find(&d.environmentHosts).Error; err != nil {
			return nil, err
		}
		if err := db.Where("host_id IN ?", hostIDs).Find(&d.capabilities).Error; err != nil {
			return nil, err
		}
	}
	if s.docker != nil {
		endpoints, err := s.docker.List(ctx)
		if err != nil {
			return nil, err
		}
		d.dockerEndpoints = endpoints
	}
	return d, nil
}
func (d *applicationResourceSnapshot) resolveVariableEnvironments() {
	environments := map[string]string{}
	for _, plan := range d.plans {
		for _, target := range d.targets {
			if target.ID == plan.DeploymentTargetID {
				environments[plan.ID] = target.EnvironmentID
			}
		}
	}
	for i := range d.refs.variables {
		ref := &d.refs.variables[i]
		if ref.environmentID == "" && ref.planID != "" {
			ref.environmentID = environments[ref.planID]
		}
	}
}
func variableMatchesReference(v model.DeliveryVariable, ref applicationVariableReference) bool {
	return !configfile.ValidKind(v.Kind) && v.Name == ref.name && v.Usage == ref.usage && (v.EnvironmentID == "" || v.EnvironmentID == ref.environmentID)
}

// ValidateAssignedWorkflowResources 允许新增内联参数，但其中的外部资源仍须来自应用当前的准确关联。
func (s *Service) ValidateAssignedWorkflowResources(ctx context.Context, appID string, source model.WorkflowNode, stages []model.WorkflowStage) (err error) {
	if access.ApplicationExecutionAccessFromContext(ctx) == (access.ApplicationExecutionAccess{}) {
		return nil
	}
	defer func() {
		if err != nil {
			s.catalogError(ctx, appID, "validate_assigned_workflow_resources", err)
		}
	}()
	if _, err = s.applicationCatalogAuthorization(ctx, appID); err != nil {
		return err
	}
	existing, err := s.applicationResourceSnapshot(ctx, appID)
	if err != nil {
		return err
	}
	proposed := newApplicationReferences()
	if err = proposed.workflow(source, stages); err != nil {
		return err
	}
	for kind, ids := range proposed.ids {
		for id := range ids {
			if !existing.allowed[kind][id] {
				return ErrAssignedApplicationResource
			}
		}
	}
	for _, target := range proposed.targets {
		if target.Platform == model.DeploymentKubernetes || target.EnvironmentID == "" || target.HostID != "" || len(target.HostIDs) != 0 || target.RuntimeID != "" {
			continue
		}
		// 仅给出分组会在执行时解析主机；新配置不能借目录祖先隐式取得其他主机。
		if !slices.ContainsFunc(existing.refs.targets, func(saved model.DeploymentTarget) bool {
			return saved.Platform == target.Platform && saved.EnvironmentID == target.EnvironmentID && saved.HostID == "" && len(saved.HostIDs) == 0 && saved.RuntimeID == ""
		}) {
			return ErrAssignedApplicationResource
		}
	}
	savedRefs := existing.refs
	existing.refs = proposed
	existing.resolveVariableEnvironments()
	existing.refs = savedRefs
	var candidates []model.DeliveryVariable
	if len(proposed.variables) > 0 {
		names := make([]string, 0, len(proposed.variables))
		for _, ref := range proposed.variables {
			names = append(names, ref.name)
		}
		if err := s.db.WithContext(ctx).Select("uuid", "name", "kind", "usage", "environment_id", "application_id").
			Where("application_id IN ? AND name IN ?", []string{"", appID}, names).Find(&candidates).Error; err != nil {
			return err
		}
	}
	for _, ref := range proposed.variables {
		found := false
		for _, v := range candidates {
			if variableMatchesReference(v, ref) {
				// 同名环境覆盖也属于准确资源，不能借已关联的全局名称读取其他环境值。
				if !existing.allowed["delivery_variable"][v.ID] {
					return ErrAssignedApplicationResource
				}
				found = true
			}
		}
		if !found {
			return ErrAssignedApplicationResource
		}
	}
	return nil
}

func (s *Service) ListApplicationOperationResources(ctx context.Context, appID string) (result ApplicationOperationResources, err error) {
	result = ApplicationOperationResources{ApplicationID: appID, Repositories: []map[string]any{}, BuildPlans: []map[string]any{}, ImageRegistries: []map[string]any{}, DeploymentPlans: []map[string]any{}, Environments: []map[string]any{}, Clusters: []map[string]any{}, DeliveryVariables: []map[string]any{}, Databases: []map[string]any{}, Hosts: []map[string]any{}, NotificationChannels: []map[string]any{}, DockerEndpoints: []map[string]any{}}
	defer func() {
		if err != nil {
			s.catalogError(ctx, appID, "list_application_operation_resources", err)
		}
	}()
	auth, err := s.applicationCatalogAuthorization(ctx, appID)
	if err != nil {
		return result, err
	}
	d, err := s.applicationResourceSnapshot(ctx, appID)
	if err != nil {
		return result, err
	}
	result.OwnerProjectID = d.app.ProjectID
	result.AccessProjectID = d.app.ProjectID
	if grant := access.ApplicationExecutionAccessFromContext(ctx); grant.ProjectID != "" {
		result.AccessProjectID = grant.ProjectID
	}
	if resource, superuser := ctx.Value(applicationSuperuserKey{}).(ApplicationResourceAccess); superuser {
		result.AccessProjectID = resource.AccessProjectID
	}
	scope, _ := database.DepartmentScopeFromContext(ctx)
	infrastructurePolicy, err := infrastructure.LoadUsePolicy(s.db, ctx, d.app.ProjectID, scope.UserID)
	if err != nil {
		return result, err
	}
	platform, err := access.FreshPlatformPermissions(s.db, ctx, auth.User.ID)
	if err != nil {
		return result, err
	}
	if platform.User.AuthVersion != auth.User.AuthVersion || platform.User.DepartmentID != auth.User.DepartmentID || platform.User.IsSuperuser != auth.User.IsSuperuser {
		return result, access.ErrAccessDelegationDenied
	}
	canReadInfrastructure := platform.Permissions[access.PermissionClusterRead]
	if canReadInfrastructure {
		if s.deliveryAccess == nil {
			return result, access.ErrAccessDelegationDenied
		}
		canReadInfrastructure, err = s.deliveryAccess.HasCasbinPermission(ctx, &platform.User, access.PermissionClusterRead)
		if err != nil {
			return result, err
		}
	}
	p := auth.Permissions
	if p["repository.read"] {
		for _, r := range d.repositories {
			result.Repositories = append(result.Repositories, map[string]any{"id": r.ID, "name": r.Name, "provider": r.Provider, "default_branch": r.DefaultBranch})
		}
	}
	if p["build_plan.read"] {
		for _, r := range d.builds {
			result.BuildPlans = append(result.BuildPlans, map[string]any{"id": r.ID, "name": r.Name, "kind": r.Kind, "description": r.Description, "script": r.Script, "dockerfile_path": r.DockerfilePath, "context_path": r.ContextPath, "working_directory": r.WorkingDirectory, "artifact_path": r.ArtifactPath, "runtime_image": r.RuntimeImage, "image_registry_id": r.ImageRegistryID, "target_stage": r.TargetStage, "platform": r.Platform, "pull": r.Pull, "cache_enabled": r.CacheEnabled, "build_args": r.BuildArgs, "environment_variables": r.EnvironmentVariables, "timeout_seconds": r.TimeoutSeconds, "is_active": r.IsActive})
		}
	}
	if p["image_registry.read"] {
		for _, r := range d.registries {
			result.ImageRegistries = append(result.ImageRegistries, map[string]any{"id": r.ID, "name": r.Name, "provider": r.Provider, "endpoint": r.Endpoint, "namespace": r.Namespace, "project_id": r.ProjectID, "is_active": r.IsActive})
		}
	}
	if p["deployment_plan.read"] {
		targets := map[string]model.DeploymentTarget{}
		for _, t := range d.targets {
			targets[t.ID] = t
		}
		for _, r := range d.plans {
			item := map[string]any{"id": r.ID, "name": r.Name, "kind": r.Kind, "description": r.Description, "script": r.Script, "compose_yaml": r.ComposeYAML, "service_name": r.ServiceName, "docker_config": r.DockerConfig, "timeout_seconds": r.TimeoutSeconds, "is_active": r.IsActive, "execution_config": r.ExecutionConfig}
			if target, ok := targets[r.DeploymentTargetID]; ok {
				item["deployment_target"] = map[string]any{"platform": target.Platform, "environment_id": target.EnvironmentID, "host_ids": target.HostIDs, "host_id": target.HostID, "runtime_id": target.RuntimeID, "working_directory": target.WorkingDirectory, "namespace": target.Namespace, "workload_name": target.WorkloadName, "container_name": target.ContainerName, "rollout_timeout": target.RolloutTimeout}
			}
			result.DeploymentPlans = append(result.DeploymentPlans, item)
		}
	}
	hostItems := map[string]map[string]any{}
	if canReadInfrastructure || p["deployment.read"] {
		for _, r := range d.hosts {
			if !infrastructurePolicy.AllowsHost(r) {
				continue
			}
			envIDs := []string{}
			for _, link := range d.environmentHosts {
				if link.HostID == r.ID && d.allowed["environment"][link.EnvironmentID] {
					envIDs = append(envIDs, link.EnvironmentID)
				}
			}
			caps := []map[string]any{}
			for _, cap := range d.capabilities {
				if cap.HostID == r.ID {
					caps = append(caps, map[string]any{"kind": cap.Kind, "status": cap.Status, "runtime_id": cap.RuntimeID, "version": cap.Version, "use_sudo": cap.UseSudo})
				}
			}
			item := map[string]any{"id": r.ID, "name": r.Name, "mode": r.Mode, "is_active": r.IsActive, "is_builtin": r.IsBuiltin, "architecture": r.Architecture, "environment_ids": envIDs, "capabilities": caps}
			hostItems[r.ID] = item
			result.Hosts = append(result.Hosts, item)
		}
	}
	if p["deployment.read"] {
		for _, r := range d.environments {
			hosts := []map[string]any{}
			for _, link := range d.environmentHosts {
				if link.EnvironmentID == r.ID {
					if host := hostItems[link.HostID]; host != nil {
						hosts = append(hosts, host)
					}
				}
			}
			result.Environments = append(result.Environments, map[string]any{"id": r.ID, "name": r.Name, "description": r.Description, "parent_id": r.ParentID, "is_active": r.IsActive, "hosts": hosts})
		}
	}
	if canReadInfrastructure {
		for _, r := range d.dockerEndpoints {
			if infrastructurePolicy.Independent && !infrastructurePolicy.Superuser && hostItems[r.HostID] == nil {
				continue
			}
			result.DockerEndpoints = append(result.DockerEndpoints, map[string]any{"id": r.ID, "name": r.Name, "is_active": r.IsActive})
		}
		for _, r := range d.clusters {
			if infrastructurePolicy.Independent && !infrastructurePolicy.Superuser {
				if _, ok := infrastructurePolicy.Clusters[r.ID]; !ok || r.DepartmentID != infrastructurePolicy.DepartmentID || !r.IsActive {
					continue
				}
			}
			result.Clusters = append(result.Clusters, map[string]any{"id": r.ID, "name": r.Name, "default_namespace": r.DefaultNamespace, "is_active": r.IsActive})
		}
	}
	if p["delivery_variable.read"] {
		for _, r := range d.variables {
			result.DeliveryVariables = append(result.DeliveryVariables, map[string]any{"id": r.ID, "name": r.Name, "project_id": r.ProjectID, "application_id": r.ApplicationID, "environment_id": r.EnvironmentID, "kind": r.Kind, "usage": r.Usage, "version": r.Version, "is_active": r.IsActive, "is_secret": r.IsSecret, "auto_deploy": r.AutoDeploy})
		}
	}
	if p["application_database.read"] {
		for _, r := range d.databases {
			result.Databases = append(result.Databases, map[string]any{"id": r.ID, "name": r.Name, "driver": r.Driver, "application_id": r.ApplicationID, "environment_id": r.EnvironmentID, "is_active": r.IsActive})
		}
	}
	if p["notification.read"] {
		for _, r := range d.channels {
			result.NotificationChannels = append(result.NotificationChannels, map[string]any{"id": r.ID, "name": r.Name, "type": r.Type, "is_active": r.IsActive})
		}
	}
	if err := s.decorateApplicationOperationAssociations(ctx, &result); err != nil {
		return result, err
	}
	return result, nil
}

// 补充独立项目入口状态；已授权应用仍可回显和使用原有引用。
func (s *Service) decorateApplicationOperationAssociations(ctx context.Context, result *ApplicationOperationResources) error {
	groups := map[string][]map[string]any{"repository": result.Repositories, "build_plan": result.BuildPlans, "image_registry": result.ImageRegistries, "deployment_plan": result.DeploymentPlans, "environment": result.Environments, "cluster": result.Clusters, "delivery_variable": result.DeliveryVariables, "application_database": result.Databases, "host": result.Hosts, "notification_channel": result.NotificationChannels, "docker_endpoint": result.DockerEndpoints}
	ids := []string{}
	for _, rows := range groups {
		for _, row := range rows {
			if id, ok := row["id"].(string); ok {
				ids = append(ids, id)
			}
		}
	}
	removed := map[string]map[string]bool{}
	if len(ids) > 0 && result.OwnerProjectID == result.AccessProjectID {
		var exclusions []model.ProjectResourceExclusion
		if err := s.db.WithContext(ctx).Select("resource_kind", "resource_id").Where("project_id = ? AND is_removed = ? AND resource_id IN ?", result.AccessProjectID, true, ids).Find(&exclusions).Error; err != nil {
			return err
		}
		for _, item := range exclusions {
			if removed[item.ResourceKind] == nil {
				removed[item.ResourceKind] = map[string]bool{}
			}
			removed[item.ResourceKind][item.ResourceID] = true
		}
	}
	for kind, rows := range groups {
		for _, row := range rows {
			id, _ := row["id"].(string)
			row["project_associated"] = result.OwnerProjectID == result.AccessProjectID && !removed[kind][id]
		}
	}
	return nil
}
