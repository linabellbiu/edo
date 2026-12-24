package infrastructure

import (
	"context"

	"edo/internal/access"
	"edo/internal/database"
	"edo/internal/dockerengine"
	"edo/internal/model"
)

type CapabilityOption struct {
	Kind      model.HostCapabilityKind   `json:"kind"`
	RuntimeID string                     `json:"runtime_id"`
	Status    model.HostCapabilityStatus `json:"status"`
	Version   string                     `json:"version"`
	UseSudo   bool                       `json:"use_sudo"`
}

type HostOption struct {
	ID             string                 `json:"id"`
	Name           string                 `json:"name"`
	Mode           model.HostMode         `json:"mode"`
	IsBuiltin      bool                   `json:"is_builtin"`
	IsActive       bool                   `json:"is_active"`
	Architecture   model.HostArchitecture `json:"architecture"`
	EnvironmentIDs []string               `json:"environment_ids"`
	Capabilities   []CapabilityOption     `json:"capabilities"`
	UseSudo        bool                   `json:"use_sudo"`
}
type GroupOption struct {
	ID       string       `json:"id"`
	Name     string       `json:"name"`
	ParentID string       `json:"parent_id"`
	IsActive bool         `json:"is_active"`
	Hosts    []HostOption `json:"hosts"`
}
type ClusterOption struct {
	ID               string   `json:"id"`
	Name             string   `json:"name"`
	IsActive         bool     `json:"is_active"`
	DefaultNamespace string   `json:"default_namespace"`
	AllNamespaces    bool     `json:"all_namespaces"`
	Namespaces       []string `json:"namespaces"`
}
type DockerOption struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	HostID   string `json:"host_id"`
	IsActive bool   `json:"is_active"`
}
type Candidates struct {
	Hosts        []HostOption    `json:"hosts"`
	Environments []GroupOption   `json:"environments"`
	Clusters     []ClusterOption `json:"clusters"`
	Endpoints    []DockerOption  `json:"endpoints"`
}

// ClusterCandidate 让项目列表和分配应用按同一份授权展示可用命名空间。
// 调用方先按实际部门和应用范围读取集群，执行时仍须重新核验目标。
func (p UsePolicy) ClusterCandidate(c model.KubernetesCluster) (ClusterOption, bool) {
	grant, selected := p.Clusters[c.ID]
	if p.Independent && !p.Superuser && (!selected || !c.IsActive || c.DepartmentID != p.DepartmentID) {
		return ClusterOption{}, false
	}
	all := !p.Independent || p.Superuser || grant.AllNamespaces
	names := grant.Namespaces
	if names == nil || all {
		names = []string{}
	}
	return ClusterOption{c.ID, c.Name, c.IsActive, c.DefaultNamespace, all, names}, true
}

// ClusterCandidates 同时生成主机能力可引用的集群集合，避免通过运行时暴露不可选集群。
func (p UsePolicy) ClusterCandidates(clusters []model.KubernetesCluster) ([]ClusterOption, map[string]bool) {
	options := make([]ClusterOption, 0, len(clusters))
	visible := make(map[string]bool, len(clusters))
	for _, c := range clusters {
		if candidate, ok := p.ClusterCandidate(c); ok {
			options = append(options, candidate)
			visible[c.ID] = true
		}
	}
	return options, visible
}

// Candidates 按部署执行权限读取主机，集群仍按项目原有部门范围和独立授权过滤。
// 仅返回选择目标所需元数据，不能从中获取终端、凭据或管理权限。
func (s *Service) Candidates(ctx context.Context, actor *model.User) (result Candidates, err error) {
	scope, _ := database.DepartmentScopeFromContext(ctx)
	defer func() {
		if err != nil {
			err = s.fail(ctx, "infrastructure_candidates", scope.ProjectID, err)
		}
	}()
	result = Candidates{Hosts: []HostOption{}, Environments: []GroupOption{}, Clusters: []ClusterOption{}, Endpoints: []DockerOption{}}
	if actor == nil || scope.UserID != actor.ID || scope.ProjectID == "" || s.access == nil {
		return result, ErrForbidden
	}
	current, e := access.FreshProjectPermissions(s.db, ctx, actor.ID, scope.ProjectID)
	if e != nil {
		return result, e
	}
	if current.User.AuthVersion != actor.AuthVersion || current.User.IsSuperuser != actor.IsSuperuser || current.User.DepartmentID != actor.DepartmentID {
		return result, ErrForbidden
	}
	allowed := false
	for _, permission := range []string{"deployment.read", "deployment_plan.read", "workflow.update", "workflow.create"} {
		if !current.Permissions[permission] {
			continue
		}
		yes, e := s.access.HasCasbinPermission(ctx, &current.User, permission)
		if e != nil {
			return result, e
		}
		if yes {
			allowed = true
			break
		}
	}
	if !allowed {
		return result, ErrForbidden
	}
	policy, e := LoadUsePolicy(s.db, ctx, scope.ProjectID, actor.ID)
	if e != nil {
		return result, e
	}
	q := s.db.WithContext(neutralContext(ctx, actor.ID))
	var project model.Project
	if e = q.First(&project, "uuid = ? AND is_active = ?", scope.ProjectID, true).Error; e != nil {
		return result, e
	}
	departmentID := project.DepartmentID
	if project.IsDefault {
		departmentID = current.User.DepartmentID
	}
	policy.HostDepartmentID = departmentID
	allClusterDepartments := project.IsDefault && current.User.IsSuperuser
	var clusters []model.KubernetesCluster
	if e = q.Select("uuid", "name", "department_id", "is_active", "default_namespace").Where("(department_id = ? OR ?) AND is_active = ?", departmentID, allClusterDepartments, true).Find(&clusters).Error; e != nil {
		return result, e
	}
	var visibleClusters map[string]bool
	result.Clusters, visibleClusters = policy.ClusterCandidates(clusters)
	var hosts []model.Host
	if e = policy.ScopeHosts(q, departmentID).Select("uuid", "name", "department_id", "mode", "is_builtin", "is_active", "architecture").
		Where("is_active = ?", true).Order("is_builtin DESC, name, uuid").Find(&hosts).Error; e != nil {
		return result, e
	}
	ids := []string{}
	byID := map[string]int{}
	owners := map[string]string{}
	// 归属字段不进入响应，但仍参与判定。
	for _, h := range hosts {
		if !policy.AllowsHost(h) {
			continue
		}
		byID[h.ID] = len(result.Hosts)
		owners[h.ID] = h.DepartmentID
		ids = append(ids, h.ID)
		result.Hosts = append(result.Hosts, HostOption{ID: h.ID, Name: h.Name, Mode: h.Mode, IsBuiltin: h.IsBuiltin, IsActive: h.IsActive, Architecture: h.Architecture, EnvironmentIDs: []string{}, Capabilities: []CapabilityOption{}})
	}
	var endpoints []model.DockerEndpoint
	if len(ids) > 0 {
		if e = q.Select("uuid", "name", "host_id", "department_id", "is_active").Where("host_id IN ? AND is_active = ?", ids, true).Find(&endpoints).Error; e != nil {
			return result, e
		}
	}
	endpointHosts := make(map[string]string, len(endpoints))
	for _, ep := range endpoints {
		if ep.DepartmentID != owners[ep.HostID] {
			continue
		}
		endpointHosts[ep.ID] = ep.HostID
		result.Endpoints = append(result.Endpoints, DockerOption{ep.ID, ep.Name, ep.HostID, ep.IsActive})
	}
	// 内置本地 Docker 连接只保存在主机能力中，没有独立的端点记录。
	if i, ok := byID[model.BuiltinLocalHostID]; ok && result.Hosts[i].IsBuiltin && result.Hosts[i].Mode == model.HostModeLocal {
		endpointHosts[dockerengine.LocalEndpointID] = model.BuiltinLocalHostID
	}
	var caps []model.HostCapability
	if len(ids) > 0 {
		if e = q.Where("host_id IN ?", ids).Find(&caps).Error; e != nil {
			return result, e
		}
	}
	for _, c := range caps {
		if c.Kind == model.HostCapabilityKubernetes && !visibleClusters[c.RuntimeID] ||
			c.Kind == model.HostCapabilityDocker && c.RuntimeID != "" && endpointHosts[c.RuntimeID] != c.HostID {
			continue
		}
		i := byID[c.HostID]
		result.Hosts[i].Capabilities = append(result.Hosts[i].Capabilities, CapabilityOption{c.Kind, c.RuntimeID, c.Status, c.Version, c.UseSudo})
		if c.Kind == model.HostCapabilitySSH || c.Kind == model.HostCapabilityLocalExec {
			result.Hosts[i].UseSudo = c.UseSudo
		}
	}
	var links []model.EnvironmentHost
	if len(ids) > 0 {
		if e = q.Where("host_id IN ?", ids).Find(&links).Error; e != nil {
			return result, e
		}
	}
	groupIDs := []string{}
	groupHosts := map[string][]string{}
	for _, l := range links {
		if _, ok := groupHosts[l.EnvironmentID]; !ok {
			groupIDs = append(groupIDs, l.EnvironmentID)
		}
		groupHosts[l.EnvironmentID] = append(groupHosts[l.EnvironmentID], l.HostID)
	}
	var groups []model.Environment
	if len(groupIDs) > 0 {
		if e = q.Where("uuid IN ? AND department_id = ? AND is_active = ?", groupIDs, departmentID, true).Find(&groups).Error; e != nil {
			return result, e
		}
	}
	for _, g := range groups {
		for _, id := range groupHosts[g.ID] {
			i := byID[id]
			result.Hosts[i].EnvironmentIDs = append(result.Hosts[i].EnvironmentIDs, g.ID)
		}
	}
	for _, g := range groups {
		item := GroupOption{g.ID, g.Name, g.ParentID, g.IsActive, []HostOption{}}
		for _, id := range groupHosts[g.ID] {
			item.Hosts = append(item.Hosts, result.Hosts[byID[id]])
		}
		result.Environments = append(result.Environments, item)
	}
	return result, nil
}
