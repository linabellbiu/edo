package infrastructure

import (
	"context"
	"crypto/hmac"
	"database/sql"
	"slices"
	"time"

	"edo/internal/access"
	"edo/internal/database"
	"edo/internal/model"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type HostProject struct {
	ID             string `json:"id"`
	Name           string `json:"name"`
	DepartmentName string `json:"department_name"`
	IsDefault      bool   `json:"is_default"`
	Inherited      bool   `json:"inherited"`
	Selected       bool   `json:"selected"`
	DepartmentID   string `json:"-"`
}

type HostProjects struct {
	HostID   string        `json:"host_id"`
	Revision string        `json:"revision"`
	Projects []HostProject `json:"projects"`
}

type HostProjectInput struct {
	Revision string   `json:"revision"`
	Add      []string `json:"add"`
	Remove   []string `json:"remove"`
}

// 只需要身份和归属，不读主机连接或集群凭据。
type inventoryItem struct {
	ID           string `gorm:"column:uuid"`
	DepartmentID string
	UpdatedAt    time.Time
}

type hostProjectState struct {
	HostProjects
	host     inventoryItem
	hosts    []inventoryItem
	clusters []inventoryItem
}

func (s *Service) GetHostProjects(ctx context.Context, hostID string, actor *model.User) (result HostProjects, err error) {
	err = s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		state, e := s.hostProjects(ctx, tx, hostID, actor, nil)
		result = state.HostProjects
		return e
	}, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
	if err != nil {
		return HostProjects{}, s.fail(ctx, "host_projects_preview", "", err)
	}
	return result, nil
}

// 列表按操作者可管理的部门批量读取。项目已有的使用授权不能扩大主机管理范围。
func (s *Service) hostProjects(ctx context.Context, tx *gorm.DB, hostID string, actor *model.User, changes []string) (state hostProjectState, err error) {
	current, err := s.manager(ctx, tx, actor, access.PermissionProjectResourceRead, access.PermissionProjectResourceAssign)
	if err != nil {
		return state, err
	}
	// 路由已校验当前主机。当前打开项目的资源隐藏偏好不能裁掉目标项目继承的其他资源。
	q := tx.WithContext(database.WithoutProjectResourceVisibility(neutralContext(ctx, actor.ID)))
	projects := q.Model(&model.Project{}).Where("is_active = ?", true)
	inventory := q.Where("is_active = ?", true)
	if !current.User.IsSuperuser {
		projects = projects.Where("department_id = ? AND is_default = ?", current.User.DepartmentID, false)
		inventory = inventory.Where("department_id = ?", current.User.DepartmentID)
	}
	if len(changes) > 0 {
		// 与项目详情共用项目行锁，按固定顺序取得，包含首次启用独立授权的项目。
		for _, id := range changes {
			if err = projects.Session(&gorm.Session{}).Where("uuid = ?", id).UpdateColumn("updated_at", gorm.Expr("updated_at")).Error; err != nil {
				return state, err
			}
		}
		inventory = inventory.Clauses(clause.Locking{Strength: "SHARE"})
	}
	var departments []model.Department
	if err = q.Select("uuid", "name").Where("is_active = ?", true).Order("uuid").Find(&departments).Error; err != nil {
		return state, err
	}
	names := make(map[string]string, len(departments))
	for _, department := range departments {
		names[department.ID] = department.Name
	}
	read := inventory.Select("uuid", "department_id", "updated_at").Order("uuid").Session(&gorm.Session{})
	if err = read.Model(&model.Host{}).Find(&state.hosts).Error; err != nil {
		return state, err
	}
	for _, h := range state.hosts {
		if h.ID == hostID {
			state.host = h
			break
		}
	}
	if state.host.ID == "" || names[state.host.DepartmentID] == "" {
		return state, ErrForbidden
	}
	var rows []model.Project
	if err = projects.Order("uuid").Find(&rows).Error; err != nil {
		return state, err
	}
	ids := make([]string, 0, len(rows))
	for _, p := range rows {
		if names[p.DepartmentID] != "" {
			ids = append(ids, p.ID)
		}
	}
	var configs []model.ProjectInfrastructureAuthorization
	if err = q.Where("project_id IN ?", ids).Order("project_id").Find(&configs).Error; err != nil {
		return state, err
	}
	independent := make(map[string]bool, len(configs))
	for _, c := range configs {
		independent[c.ProjectID] = true
	}
	var grants []model.ProjectInfrastructureHostGrant
	if err = q.Where("host_id = ? AND project_id IN ?", hostID, ids).Order("project_id").Find(&grants).Error; err != nil {
		return state, err
	}
	assigned := make(map[string]model.ProjectInfrastructureHostGrant, len(grants))
	for _, g := range grants {
		assigned[g.ProjectID] = g
	}
	state.HostID = hostID
	state.Projects = make([]HostProject, 0, len(ids))
	for _, p := range rows {
		if names[p.DepartmentID] == "" {
			continue
		}
		local := p.IsDefault || p.DepartmentID == state.host.DepartmentID
		g, exists := assigned[p.ID]
		// 调部门后的旧记录不得被当成新授权。由项目详情清理失效记录。
		if exists && (local && g.SourceDepartmentID != "" || !local && (g.SourceDepartmentID != state.host.DepartmentID || g.TargetDepartmentID != p.DepartmentID)) {
			continue
		}
		state.Projects = append(state.Projects, HostProject{
			ID: p.ID, Name: p.Name, DepartmentName: names[p.DepartmentID], DepartmentID: p.DepartmentID,
			IsDefault: p.IsDefault, Inherited: !independent[p.ID], Selected: exists || !independent[p.ID] && local,
		})
	}
	if len(configs) < len(ids) {
		if err = read.Model(&model.KubernetesCluster{}).Find(&state.clusters).Error; err != nil {
			return state, err
		}
	}
	members, err := authorizationMembers(q, q, ids)
	if err != nil {
		return state, err
	}
	state.Revision, err = s.signPreview("host-projects", current.Digest, state.HostProjects, rows, configs, grants, state.hosts, state.clusters, members)
	return state, err
}

func (s *Service) PutHostProjects(ctx context.Context, hostID string, actor *model.User, input HostProjectInput, audit func(*gorm.DB, HostProject) error) (err error) {
	defer func() {
		if err != nil {
			err = s.fail(ctx, "host_projects_save", "", err)
		}
	}()
	ids := slices.Concat(input.Add, input.Remove)
	if len(input.Revision) != 64 || len(ids) == 0 || len(ids) > 1000 || audit == nil || actor == nil {
		return ErrInvalid
	}
	updates := make(map[string]bool, len(ids))
	for index, id := range ids {
		_, exists := updates[id]
		if _, e := uuid.Parse(id); e != nil || exists {
			return ErrInvalid
		}
		updates[id] = index < len(input.Add)
	}
	slices.Sort(ids)
	return s.db.WithContext(neutralContext(ctx, actor.ID)).Transaction(func(tx *gorm.DB) error {
		state, err := s.hostProjects(ctx, tx, hostID, actor, ids)
		if err != nil {
			return err
		}
		if !hmac.Equal([]byte(state.Revision), []byte(input.Revision)) {
			return ErrConflict
		}
		for _, project := range state.Projects {
			selected, changed := updates[project.ID]
			if !changed {
				continue
			}
			if project.Selected == selected {
				return ErrInvalid
			}
			if err = state.changeProject(tx, project, actor.ID, selected); err != nil {
				return err
			}
			if err = audit(tx, project); err != nil {
				return err
			}
			delete(updates, project.ID)
		}
		if len(updates) != 0 {
			return ErrForbidden
		}
		return nil
	}, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
}

func (state hostProjectState) changeProject(tx *gorm.DB, project HostProject, actorID string, selected bool) error {
	if err := saveAuthorizationRevision(tx, project.ID, actorID); err != nil {
		return err
	}
	// 已独立授权的项目只增删当前主机，不重写其他主机、集群或命名空间。
	if !project.Inherited && !selected {
		result := tx.Where("project_id = ? AND host_id = ?", project.ID, state.HostID).Delete(&model.ProjectInfrastructureHostGrant{})
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected != 1 {
			return ErrConflict
		}
		return nil
	}
	var hosts []model.ProjectInfrastructureHostGrant
	if selected {
		g := model.ProjectInfrastructureHostGrant{ID: uuid.NewString(), ProjectID: project.ID, HostID: state.HostID}
		if !project.IsDefault && project.DepartmentID != state.host.DepartmentID {
			g.SourceDepartmentID, g.TargetDepartmentID = state.host.DepartmentID, project.DepartmentID
		}
		hosts = append(hosts, g)
	}
	// 首次独立授权沿用项目详情的默认选择，保留其他继承中的主机及集群。
	if project.Inherited {
		for _, h := range state.hosts {
			if h.ID != state.HostID && (project.IsDefault || h.DepartmentID == project.DepartmentID) {
				hosts = append(hosts, model.ProjectInfrastructureHostGrant{ID: uuid.NewString(), ProjectID: project.ID, HostID: h.ID})
			}
		}
		var clusters []model.ProjectInfrastructureClusterGrant
		for _, c := range state.clusters {
			if project.IsDefault || c.DepartmentID == project.DepartmentID {
				clusters = append(clusters, model.ProjectInfrastructureClusterGrant{ID: uuid.NewString(), ProjectID: project.ID, ClusterID: c.ID, AllNamespaces: true, Namespaces: []string{}})
			}
		}
		if len(clusters) > 0 {
			if err := tx.CreateInBatches(clusters, 200).Error; err != nil {
				return err
			}
		}
	}
	if len(hosts) > 0 {
		return tx.CreateInBatches(hosts, 200).Error
	}
	return nil
}
