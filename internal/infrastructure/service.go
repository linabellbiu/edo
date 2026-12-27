package infrastructure

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"log/slog"
	"slices"
	"sort"
	"strings"
	"time"

	"edo/internal/access"
	"edo/internal/database"
	"edo/internal/model"
	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	"k8s.io/apimachinery/pkg/util/validation"
)

var (
	ErrInvalid   = errors.New("基础设施授权参数无效，请核对主机、集群及命名空间")
	ErrForbidden = errors.New("没有管理此项目基础设施授权的权限")
	ErrConflict  = errors.New("项目授权或可用资源已变化，请重新读取后确认")
	ErrNotFound  = errors.New("项目不存在或已停用")
)

type HostItem struct {
	ID                 string `json:"id"`
	Name               string `json:"name"`
	DepartmentName     string `json:"department_name,omitempty"`
	sourceDepartmentID string
	Selected           bool `json:"selected"`
	Available          bool `json:"available"`
}
type ClusterItem struct {
	ID            string   `json:"id"`
	Name          string   `json:"name"`
	Selected      bool     `json:"selected"`
	Available     bool     `json:"available"`
	AllNamespaces bool     `json:"all_namespaces"`
	Namespaces    []string `json:"namespaces"`
}
type Catalog struct {
	ProjectID         string        `json:"project_id"`
	Revision          string        `json:"revision"`
	Mode              string        `json:"mode"`
	Hosts             []HostItem    `json:"hosts"`
	AdditionalHosts   []HostItem    `json:"additional_hosts,omitempty"`
	Clusters          []ClusterItem `json:"clusters"`
	CanAssignHosts    bool          `json:"can_assign_hosts"`
	CanAssignClusters bool          `json:"can_assign_clusters"`
}
type ClusterInput struct {
	ID            string   `json:"id"`
	AllNamespaces bool     `json:"all_namespaces"`
	Namespaces    []string `json:"namespaces"`
}
type Input struct {
	Revision     string         `json:"revision"`
	Hosts        []string       `json:"hosts"`
	AddedHostIDs []string       `json:"added_host_ids,omitempty"`
	Clusters     []ClusterInput `json:"clusters"`
}
type Service struct {
	db     *gorm.DB
	access *access.Service
	logger *slog.Logger
	key    [32]byte
}

func New(db *gorm.DB, permissions *access.Service, logger *slog.Logger, signingKey ...string) *Service {
	if logger == nil {
		logger = slog.Default()
	}
	s := &Service{db: db, access: permissions, logger: logger}
	rand.Read(s.key[:])
	if len(signingKey) > 0 && signingKey[0] != "" {
		mac := hmac.New(sha256.New, []byte(signingKey[0]))
		mac.Write([]byte("edo:project-infrastructure-preview:v1"))
		copy(s.key[:], mac.Sum(nil))
	}
	return s
}
func neutralContext(ctx context.Context, actorID string) context.Context {
	return database.WithDepartmentScope(ctx, database.DepartmentScope{UserID: actorID, AllDepartments: true})
}
func (s *Service) fail(ctx context.Context, operation, projectID string, err error) error {
	s.logger.WarnContext(ctx, "项目基础设施授权操作失败", "operation", operation, "project_id", projectID, "err", err)
	for _, known := range []error{ErrInvalid, ErrForbidden, ErrConflict, ErrNotFound, ErrDenied} {
		if errors.Is(err, known) {
			return known
		}
	}
	if errors.Is(err, access.ErrAccessDelegationDenied) {
		return ErrForbidden
	}
	return ErrUnavailable
}
func (s *Service) authorize(ctx context.Context, tx *gorm.DB, projectID string, actor *model.User, permission string) (model.Project, *access.FreshProjectAuthorization, bool, bool, error) {
	var project model.Project
	scope, _ := database.DepartmentScopeFromContext(ctx)
	if actor == nil || actor.ID == "" || scope.UserID != actor.ID || s.access == nil {
		return project, nil, false, false, ErrForbidden
	}
	if _, e := uuid.Parse(projectID); e != nil {
		return project, nil, false, false, ErrInvalid
	}
	neutral := neutralContext(ctx, actor.ID)
	if err := tx.WithContext(neutral).First(&project, "uuid = ?", projectID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			err = ErrNotFound
		}
		return project, nil, false, false, err
	}
	if !project.IsActive {
		return project, nil, false, false, ErrNotFound
	}
	current, err := s.manager(ctx, tx, actor, permission)
	if err != nil {
		return project, nil, false, false, err
	}
	if !current.User.IsSuperuser && (project.IsDefault || project.DepartmentID != current.User.DepartmentID) {
		return project, nil, false, false, ErrForbidden
	}
	return project, current, true, true, nil
}

// 两个授权入口均以当前数据库身份和有效的管理权限为准。
func (s *Service) manager(ctx context.Context, tx *gorm.DB, actor *model.User, permissions ...string) (*access.FreshProjectAuthorization, error) {
	scope, _ := database.DepartmentScopeFromContext(ctx)
	if actor == nil || actor.ID == "" || scope.UserID != actor.ID || s.access == nil {
		return nil, ErrForbidden
	}
	neutral := neutralContext(ctx, actor.ID)
	current, err := access.FreshPlatformPermissions(tx, neutral, actor.ID)
	if err != nil {
		return nil, err
	}
	if current.User.AuthVersion != actor.AuthVersion || current.User.DepartmentID != actor.DepartmentID || current.User.IsSuperuser != actor.IsSuperuser {
		return nil, ErrForbidden
	}
	for _, code := range append(permissions, access.PermissionClusterUpdate) {
		if !current.Permissions[code] {
			return nil, ErrForbidden
		}
		allowed, err := s.access.HasCasbinPermission(neutral, &current.User, code)
		if err != nil {
			return nil, err
		}
		if !allowed {
			return nil, ErrForbidden
		}
	}
	return current, nil
}

func (s *Service) Get(ctx context.Context, projectID string, actor *model.User) (result Catalog, err error) {
	defer func() {
		if err != nil {
			err = s.fail(ctx, "infrastructure_authorization_preview", projectID, err)
		}
	}()
	err = s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		project, current, ch, cc, e := s.authorize(ctx, tx, projectID, actor, access.PermissionProjectResourceRead)
		if e != nil {
			return e
		}
		result, e = s.catalog(ctx, tx, project, current, ch, cc)
		return e
	}, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
	return
}

// catalog 只读数据库快照，不连接主机、不读取集群目录或凭据。
func (s *Service) catalog(ctx context.Context, tx *gorm.DB, project model.Project, current *access.FreshProjectAuthorization, ch, cc bool, lock ...bool) (result Catalog, err error) {
	q := tx.WithContext(neutralContext(ctx, current.User.ID))
	if len(lock) > 0 && lock[0] {
		q = q.Clauses(clause.Locking{Strength: "UPDATE"}).Session(&gorm.Session{})
	}
	result = Catalog{ProjectID: project.ID, Mode: "inherited", Hosts: []HostItem{}, Clusters: []ClusterItem{}, CanAssignHosts: ch && current.Permissions[access.PermissionProjectResourceAssign], CanAssignClusters: cc && current.Permissions[access.PermissionProjectResourceAssign]}
	var config model.ProjectInfrastructureAuthorization
	if err = q.First(&config, "project_id = ?", project.ID).Error; err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
		return result, err
	}
	if err == nil {
		result.Mode = "independent"
	}
	var hg []model.ProjectInfrastructureHostGrant
	var cg []model.ProjectInfrastructureClusterGrant
	if err = q.Where("project_id = ?", project.ID).Order("host_id").Find(&hg).Error; err != nil {
		return result, err
	}
	if err = q.Where("project_id = ?", project.ID).Order("cluster_id").Find(&cg).Error; err != nil {
		return result, err
	}
	hgrants := map[string]model.ProjectInfrastructureHostGrant{}
	cgrants := map[string]model.ProjectInfrastructureClusterGrant{}
	for _, g := range hg {
		hgrants[g.HostID] = g
	}
	for _, g := range cg {
		cgrants[g.ClusterID] = g
	}
	var hosts []model.Host
	var clusters []model.KubernetesCluster
	departments := map[string]string{}
	canAddExternal := result.CanAssignHosts && current.User.IsSuperuser && !project.IsDefault
	if ch {
		hostQuery := q.Select("uuid", "name", "department_id", "is_active", "updated_at")
		if !canAddExternal && !project.IsDefault {
			// 部门管理员只能保留或移除已分配的其他部门主机。
			var assigned []string
			for _, grant := range hg {
				if grant.TargetDepartmentID == project.DepartmentID && grant.SourceDepartmentID != "" {
					assigned = append(assigned, grant.HostID)
				}
			}
			hostQuery = hostQuery.Where("department_id = ? OR uuid IN ?", project.DepartmentID, assigned)
		}
		if err = hostQuery.Order("uuid").Find(&hosts).Error; err != nil {
			return result, err
		}
		var rows []model.Department
		if err = q.Select("uuid", "name").Where("is_active = ?", true).Order("uuid").Find(&rows).Error; err != nil {
			return result, err
		}
		for _, d := range rows {
			departments[d.ID] = d.Name
		}
	}
	if cc {
		if err = q.Select("uuid", "name", "department_id", "is_active", "updated_at").Where("department_id = ? OR ?", project.DepartmentID, project.IsDefault && current.User.IsSuperuser).Order("uuid").Find(&clusters).Error; err != nil {
			return result, err
		}
	}
	for _, h := range hosts {
		grant, granted := hgrants[h.ID]
		if !h.IsActive && !granted {
			continue
		}
		item := HostItem{ID: h.ID, Name: h.Name, DepartmentName: departments[h.DepartmentID], Available: h.IsActive}
		if !project.IsDefault && h.DepartmentID != project.DepartmentID {
			if item.DepartmentName == "" {
				continue
			}
			item.sourceDepartmentID = h.DepartmentID
			if !granted {
				if canAddExternal && h.IsActive {
					result.AdditionalHosts = append(result.AdditionalHosts, item)
				}
				continue
			}
			if grant.SourceDepartmentID != h.DepartmentID || grant.TargetDepartmentID != project.DepartmentID {
				continue
			}
		} else if granted && grant.SourceDepartmentID != "" {
			continue
		}
		item.Selected = granted || result.Mode == "inherited" && h.IsActive
		result.Hosts = append(result.Hosts, item)
		delete(hgrants, h.ID)
	}
	for id := range hgrants {
		result.Hosts = append(result.Hosts, HostItem{ID: id, Name: "已失效或无管理权限的主机", Selected: true})
	}
	for _, c := range clusters {
		g, selected := cgrants[c.ID]
		if !c.IsActive && !selected {
			continue
		}
		names := slices.Clone(g.Namespaces)
		if names == nil {
			names = []string{}
		}
		all := g.AllNamespaces
		if result.Mode == "inherited" {
			selected = c.IsActive
			all = true
		}
		result.Clusters = append(result.Clusters, ClusterItem{c.ID, c.Name, selected, c.IsActive, all, names})
		delete(cgrants, c.ID)
	}
	for id, g := range cgrants {
		names := slices.Clone(g.Namespaces)
		if names == nil {
			names = []string{}
		}
		result.Clusters = append(result.Clusters, ClusterItem{id, "已失效或无管理权限的集群", true, false, g.AllNamespaces, names})
	}
	sort.Slice(result.Hosts, func(i, j int) bool { return result.Hosts[i].ID < result.Hosts[j].ID })
	sort.Slice(result.Clusters, func(i, j int) bool { return result.Clusters[i].ID < result.Clusters[j].ID })
	// 预览绑定当前操作者、成员状态、真实资源版本及已保存授权，不能伪造或跨项目复用。
	memberState, err := authorizationMembers(q, tx.WithContext(neutralContext(ctx, current.User.ID)), []string{project.ID})
	if err != nil {
		return result, err
	}
	result.Revision, err = s.signPreview(project, config, current.Digest, result, hosts, clusters, hg, cg, memberState)
	return result, err
}

// 按项目批量读取授权影响范围，成员、角色、部门或个人授权发生变化后需重新确认。
func authorizationMembers(q, memberQuery *gorm.DB, projectIDs []string) (state []any, err error) {
	var members []model.ProjectMember
	if err = database.EffectiveProjectMembers(memberQuery).Where("project_id IN ?", projectIDs).Order("project_id,user_id").Find(&members).Error; err != nil {
		return nil, err
	}
	memberIDs := make([]string, 0, len(members))
	for _, member := range members {
		memberIDs = append(memberIDs, member.UserID)
	}
	sort.Strings(memberIDs)
	memberIDs = slices.Compact(memberIDs)
	var users []struct {
		ID           string
		DepartmentID string
		IsActive     bool
		IsSuperuser  bool
		AuthVersion  uint64
	}
	if err = q.Table("users").Select("uuid AS id, department_id, is_active, is_superuser, auth_version").Where("uuid IN ?", memberIDs).Order("uuid").Scan(&users).Error; err != nil {
		return nil, err
	}
	// 保存时 q 携带写锁。分表读取原始绑定，避免对合并结果加锁，并保留授权来源变化。
	departmentIDs := make([]string, 0, len(users))
	for _, user := range users {
		if !user.IsSuperuser {
			departmentIDs = append(departmentIDs, user.DepartmentID)
		}
	}
	var userRoles []model.UserRole
	var userPermissions []model.UserPermission
	var departmentRoles []model.DepartmentRole
	var departmentPermissions []model.DepartmentPermission
	if len(memberIDs) > 0 {
		if err = q.Where("user_id IN ?", memberIDs).Order("user_id,role_id").Find(&userRoles).Error; err != nil {
			return nil, err
		}
		if err = q.Where("user_id IN ?", memberIDs).Order("user_id,permission").Find(&userPermissions).Error; err != nil {
			return nil, err
		}
	}
	if len(departmentIDs) > 0 {
		sort.Strings(departmentIDs)
		activeDepartments := memberQuery.Model(&model.Department{}).Select("uuid").Where("uuid IN ? AND is_active = ?", slices.Compact(departmentIDs), true)
		if err = q.Where("department_id IN (?)", activeDepartments).Order("department_id,role_id").Find(&departmentRoles).Error; err != nil {
			return nil, err
		}
		if err = q.Where("department_id IN (?)", activeDepartments).Order("department_id,permission").Find(&departmentPermissions).Error; err != nil {
			return nil, err
		}
	}
	roleIDs := make([]string, 0, len(userRoles)+len(departmentRoles))
	for _, r := range userRoles {
		roleIDs = append(roleIDs, r.RoleID)
	}
	for _, r := range departmentRoles {
		roleIDs = append(roleIDs, r.RoleID)
	}
	var rolePermissions []model.RolePermission
	if len(roleIDs) > 0 {
		sort.Strings(roleIDs)
		if err = q.Where("role_id IN ?", slices.Compact(roleIDs)).Order("role_id,permission").Find(&rolePermissions).Error; err != nil {
			return nil, err
		}
	}
	return []any{members, users, userRoles, userPermissions, departmentRoles, departmentPermissions, rolePermissions}, nil
}

func (s *Service) signPreview(parts ...any) (string, error) {
	data, err := json.Marshal(parts)
	if err != nil {
		return "", err
	}
	mac := hmac.New(sha256.New, s.key[:])
	mac.Write(data)
	return hex.EncodeToString(mac.Sum(nil)), nil
}

func normalize(input *Input) error {
	if len(input.Revision) != 64 || len(input.Hosts)+len(input.AddedHostIDs) > 1000 || len(input.Clusters) > 1000 {
		return ErrInvalid
	}
	seen := map[string]bool{}
	for _, id := range slices.Concat(input.Hosts, input.AddedHostIDs) {
		if id == "" || len(id) > 36 || seen[id] {
			return ErrInvalid
		}
		seen[id] = true
	}
	sort.Strings(input.Hosts)
	sort.Strings(input.AddedHostIDs)
	seen = map[string]bool{}
	for i := range input.Clusters {
		c := &input.Clusters[i]
		if _, err := uuid.Parse(c.ID); err != nil || seen[c.ID] {
			return ErrInvalid
		}
		seen[c.ID] = true
		if c.AllNamespaces && len(c.Namespaces) > 0 || !c.AllNamespaces && len(c.Namespaces) == 0 || len(c.Namespaces) > 1000 {
			return ErrInvalid
		}
		ns := map[string]bool{}
		for _, n := range c.Namespaces {
			if strings.TrimSpace(n) != n || len(validation.IsDNS1123Label(n)) > 0 || ns[n] {
				return ErrInvalid
			}
			ns[n] = true
		}
		sort.Strings(c.Namespaces)
		if c.Namespaces == nil {
			c.Namespaces = []string{}
		}
	}
	sort.Slice(input.Clusters, func(i, j int) bool { return input.Clusters[i].ID < input.Clusters[j].ID })
	return nil
}

// Put 在项目行锁内复核签名、当前身份、资源归属与委派能力，并将审计和变更原子提交。
func (s *Service) Put(ctx context.Context, projectID string, actor *model.User, input Input, recordAudit func(*gorm.DB, Catalog, Input) error) (err error) {
	defer func() {
		if err != nil {
			err = s.fail(ctx, "infrastructure_authorization_save", projectID, err)
		}
	}()
	if err = normalize(&input); err != nil {
		return err
	}
	if actor == nil || recordAudit == nil {
		return ErrForbidden
	}
	if _, _, _, _, err = s.authorize(ctx, s.db, projectID, actor, access.PermissionProjectResourceAssign); err != nil {
		return err
	}
	err = s.db.WithContext(neutralContext(ctx, actor.ID)).Transaction(func(tx *gorm.DB) error {
		locked := tx.Model(&model.Project{}).Where("uuid = ?", projectID).UpdateColumn("updated_at", gorm.Expr("updated_at"))
		if locked.Error != nil {
			return locked.Error
		}
		// MySQL 默认报告实际改变的行数；无变化更新仍取得行锁，存在性由下方 First 核验。
		project, current, ch, cc, e := s.authorize(ctx, tx, projectID, actor, access.PermissionProjectResourceAssign)
		if e != nil {
			return e
		}
		// PUT 也须拥有读取预览所需权限。
		if !current.Permissions[access.PermissionProjectResourceRead] {
			return ErrForbidden
		}
		allowed, e := s.access.HasCasbinPermission(ctx, &current.User, access.PermissionProjectResourceRead)
		if e != nil {
			return e
		}
		if !allowed {
			return ErrForbidden
		}
		before, e := s.catalog(ctx, tx, project, current, ch, cc, true)
		if e != nil {
			return e
		}
		if before.Mode == "inherited" && (!ch || !cc) {
			return ErrForbidden
		}
		if !hmac.Equal([]byte(before.Revision), []byte(input.Revision)) {
			return ErrConflict
		}
		availableHosts := map[string]HostItem{}
		additionalHosts := map[string]HostItem{}
		availableClusters := map[string]bool{}
		previousHosts := []string{}
		previousClusters := []ClusterInput{}
		for _, h := range before.Hosts {
			availableHosts[h.ID] = h
			if h.Selected {
				previousHosts = append(previousHosts, h.ID)
			}
		}
		for _, h := range before.AdditionalHosts {
			additionalHosts[h.ID] = h
		}
		for _, c := range before.Clusters {
			availableClusters[c.ID] = c.Available
			if c.Selected {
				previousClusters = append(previousClusters, ClusterInput{c.ID, c.AllNamespaces, c.Namespaces})
			}
		}
		if !ch && !slices.Equal(previousHosts, input.Hosts) || len(input.AddedHostIDs) > 0 && (!ch || !current.User.IsSuperuser || project.IsDefault) {
			return ErrForbidden
		}
		if !cc {
			a, _ := json.Marshal(previousClusters)
			b, _ := json.Marshal(input.Clusters)
			if string(a) != string(b) {
				return ErrForbidden
			}
		}
		for _, id := range input.Hosts {
			if ch && !availableHosts[id].Available {
				return ErrInvalid
			}
		}
		for _, id := range input.AddedHostIDs {
			if !additionalHosts[id].Available {
				return ErrInvalid
			}
			availableHosts[id] = additionalHosts[id]
		}
		for _, c := range input.Clusters {
			if cc && !availableClusters[c.ID] {
				return ErrInvalid
			}
		}
		if e = saveAuthorizationRevision(tx, projectID, actor.ID); e != nil {
			return e
		}
		if e = tx.Where("project_id = ?", projectID).Delete(&model.ProjectInfrastructureHostGrant{}).Error; e != nil {
			return e
		}
		if e = tx.Where("project_id = ?", projectID).Delete(&model.ProjectInfrastructureClusterGrant{}).Error; e != nil {
			return e
		}
		hosts := make([]model.ProjectInfrastructureHostGrant, 0, len(input.Hosts)+len(input.AddedHostIDs))
		for _, id := range slices.Concat(input.Hosts, input.AddedHostIDs) {
			grant := model.ProjectInfrastructureHostGrant{ID: uuid.NewString(), ProjectID: projectID, HostID: id}
			if source := availableHosts[id].sourceDepartmentID; source != "" {
				grant.SourceDepartmentID = source
				grant.TargetDepartmentID = project.DepartmentID
			}
			hosts = append(hosts, grant)
		}
		clusters := make([]model.ProjectInfrastructureClusterGrant, 0, len(input.Clusters))
		for _, c := range input.Clusters {
			clusters = append(clusters, model.ProjectInfrastructureClusterGrant{ID: uuid.NewString(), ProjectID: projectID, ClusterID: c.ID, AllNamespaces: c.AllNamespaces, Namespaces: c.Namespaces})
		}
		if len(hosts) > 0 {
			if e = tx.CreateInBatches(hosts, 200).Error; e != nil {
				return e
			}
		}
		if len(clusters) > 0 {
			if e = tx.CreateInBatches(clusters, 200).Error; e != nil {
				return e
			}
		}
		return recordAudit(tx, before, input)
	}, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	return err
}

func saveAuthorizationRevision(tx *gorm.DB, projectID, actorID string) error {
	var config model.ProjectInfrastructureAuthorization
	e := tx.First(&config, "project_id = ?", projectID).Error
	now := time.Now().UTC()
	if errors.Is(e, gorm.ErrRecordNotFound) {
		config = model.ProjectInfrastructureAuthorization{ID: uuid.NewString(), ProjectID: projectID, Revision: 1, UpdatedBy: actorID, UpdatedAt: now}
		if e = tx.Create(&config).Error; e != nil {
			return e
		}
	} else if e != nil {
		return e
	} else {
		if e = tx.Model(&config).Updates(map[string]any{"revision": gorm.Expr("revision + 1"), "updated_by": actorID, "updated_at": now}).Error; e != nil {
			return e
		}
	}
	return nil
}
