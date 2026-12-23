package access

import (
	"context"
	"edo/internal/database"
	"edo/internal/model"
	"errors"
	"fmt"
	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	"slices"
	"strings"
	"time"
	"unicode/utf8"
)

var (
	ErrProjectNotFound          = errors.New("项目不存在或无权访问")
	ErrProjectInvalid           = errors.New("请输入有效的项目名称和说明")
	ErrProjectMember            = errors.New("成员必须是有效的启用用户")
	ErrProjectInUse             = errors.New("项目仍有业务资源，不能删除")
	ErrProjectConflict          = errors.New("本部门已存在同名项目")
	ErrProjectDefault           = errors.New("默认项目不能停用或删除")
	ErrProjectDefaultMembership = errors.New("默认项目成员由普通项目成员关系自动确定，不能手动增删")
)

func allDepartmentsContext(ctx context.Context, userID string) context.Context {
	return database.WithDepartmentScope(ctx, database.DepartmentScope{UserID: userID, AllDepartments: true})
}

// AccessibleProject 的所属部门用于区分同名项目，授权来源只描述当前用户。
type AccessibleProject struct {
	model.Project
	DepartmentName   string `json:"department_name"`
	DirectAccess     bool   `json:"direct_access"`
	DepartmentAccess bool   `json:"department_access"`
}

func (s *Service) Projects(ctx context.Context, user *model.User) ([]AccessibleProject, error) {
	db := s.db.WithContext(allDepartmentsContext(ctx, user.ID))
	query := db.Model(&model.Project{}).Joins("LEFT JOIN departments d ON d.uuid = projects.department_id")
	if user.IsSuperuser {
		query = query.Select("projects.*, d.name AS department_name")
	} else {
		// 用同一条有效成员记录确定可见范围和授权来源，默认项目兜底时两项均为否。
		members := database.EffectiveProjectMembers(db).Select("project_id, direct_access, department_access").Where("user_id = ?", user.ID)
		query = query.Joins("JOIN (?) AS m ON m.project_id = projects.uuid", members).
			Select("projects.*, d.name AS department_name, m.direct_access, m.department_access")
	}
	var result []AccessibleProject
	if err := query.Order("projects.is_default DESC, projects.name ASC, projects.uuid ASC").Find(&result).Error; err != nil {
		return nil, fmt.Errorf("查询项目空间失败: %w", err)
	}
	return result, nil
}

type ManageableProject struct {
	model.Project
	DepartmentName   string `json:"department_name"`
	HasAccess        bool   `json:"-" gorm:"->"`
	CanEnter         bool   `json:"can_enter"`
	CanInspect       bool   `json:"can_inspect"`
	CanViewResources bool   `json:"can_view_resources"`
}

// ManageableProjects 根据成员关系与部门管理权限返回项目和可用操作。
func (s *Service) ManageableProjects(ctx context.Context, user *model.User) ([]ManageableProject, error) {
	// 只核对平台权限，避免将当前业务项目的权限带入管理目录。
	queryCtx := allDepartmentsContext(ctx, user.ID)
	codes, err := s.CurrentUserPermissions(queryCtx, user)
	if err != nil {
		return nil, err
	}
	has := func(code string) bool { return user.IsSuperuser || slices.Contains(codes, code) }
	inspectDepartment := has("project.read") || has("project.update") || has("project.delete") || has("project.member.update")
	readResources := has(PermissionProjectResourceRead)
	manageDepartment := inspectDepartment || readResources || has(PermissionProjectResourceAssign)
	query := s.db.WithContext(queryCtx).Model(&model.Project{}).
		Joins("LEFT JOIN departments d ON d.uuid = projects.department_id")
	if user.IsSuperuser {
		query = query.Select("projects.*, d.name AS department_name, TRUE AS has_access")
	} else {
		members := database.EffectiveProjectMembers(s.db.WithContext(queryCtx)).Select("project_id").Where("user_id = ?", user.ID)
		query = query.Joins("LEFT JOIN (?) AS m ON m.project_id = projects.uuid", members).
			Select("projects.*, d.name AS department_name, (m.project_id IS NOT NULL) AS has_access")
		if manageDepartment && user.DepartmentID != "" {
			query = query.Where("m.project_id IS NOT NULL OR (projects.is_default = FALSE AND projects.department_id = ?)", user.DepartmentID)
		} else {
			query = query.Where("m.project_id IS NOT NULL")
		}
	}
	var result []ManageableProject
	if err := query.Order("projects.is_default DESC, projects.name ASC, projects.uuid ASC").Find(&result).Error; err != nil {
		return nil, fmt.Errorf("查询可管理项目空间失败: %w", err)
	}
	for i := range result {
		row := &result[i]
		ownDepartment := !row.IsDefault && user.DepartmentID != "" && row.DepartmentID == user.DepartmentID
		row.CanEnter = row.HasAccess && row.IsActive
		row.CanInspect = row.HasAccess || (ownDepartment && inspectDepartment)
		row.CanViewResources = readResources && row.IsActive && (row.HasAccess || ownDepartment)
	}
	return result, nil
}

// fillProjectDepartmentNames 补齐项目所属部门名称，供跨部门选择时区分同名项目。
func (s *Service) fillProjectDepartmentNames(ctx context.Context, projects []model.Project) error {
	departmentIDs := make([]string, 0, len(projects))
	for _, project := range projects {
		departmentIDs = append(departmentIDs, project.DepartmentID)
	}
	if len(departmentIDs) == 0 {
		return nil
	}
	var departments []model.Department
	if err := s.db.WithContext(ctx).Select("uuid", "name").Where("uuid IN ?", departmentIDs).Find(&departments).Error; err != nil {
		return fmt.Errorf("读取项目所属部门失败: %w", err)
	}
	names := make(map[string]string, len(departments))
	for _, department := range departments {
		names[department.ID] = department.Name
	}
	for index := range projects {
		projects[index].DepartmentName = names[projects[index].DepartmentID]
	}
	return nil
}

func (s *Service) ResolveProject(ctx context.Context, user *model.User, id string) (*model.Project, error) {
	if id == "" {
		return nil, ErrProjectNotFound
	}
	queryCtx := allDepartmentsContext(ctx, user.ID)
	var project model.Project
	// 在读取项目时同时确认当前成员资格。
	query := s.db.WithContext(queryCtx).Where("uuid = ?", id)
	if !user.IsSuperuser {
		members := database.EffectiveProjectMembers(s.db.WithContext(queryCtx)).
			Select("project_id").Where("project_id = ? AND user_id = ?", id, user.ID)
		query = query.Where("uuid IN (?)", members)
	}
	if err := query.First(&project).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrProjectNotFound
		}
		return nil, fmt.Errorf("读取项目归属失败: %w", err)
	}
	return &project, nil
}

func projectContext(ctx context.Context, user *model.User, project *model.Project) context.Context {
	departmentID := project.DepartmentID
	if project.IsDefault && !user.IsSuperuser {
		departmentID = user.DepartmentID
	}
	return database.WithDepartmentScope(ctx, database.DepartmentScope{UserID: user.ID, DepartmentID: departmentID, ProjectID: project.ID, AllDepartments: user.IsSuperuser})
}

func (s *Service) CreateProject(ctx context.Context, user *model.User, name, description, departmentID string) (*model.Project, error) {
	name = strings.TrimSpace(name)
	description = strings.TrimSpace(description)
	if utf8.RuneCountInString(name) < 1 || utf8.RuneCountInString(name) > 96 || utf8.RuneCountInString(description) > 255 {
		return nil, ErrProjectInvalid
	}
	if !user.IsSuperuser || departmentID == "" {
		departmentID = user.DepartmentID
	}
	var department model.Department
	if err := s.db.WithContext(ctx).First(&department, "uuid = ? AND is_active = ?", departmentID, true).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrProjectInvalid
		}
		return nil, fmt.Errorf("校验项目部门失败: %w", err)
	}
	now := time.Now().UTC()
	project := model.Project{ID: uuid.NewString(), DepartmentID: departmentID, Name: name, Description: description, IsActive: true, CreatedAt: now, UpdatedAt: now}
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := lockDefaultProjectMembership(tx); err != nil {
			return err
		}
		if err := tx.Create(&project).Error; err != nil {
			return err
		}
		// 项目只建立访问范围；成员能做什么由管理员分配的角色决定。
		return tx.Create(&model.ProjectMember{ProjectID: project.ID, UserID: user.ID, CreatedAt: now}).Error
	})
	if errors.Is(err, gorm.ErrDuplicatedKey) {
		return nil, ErrProjectConflict
	}
	if err != nil {
		return nil, fmt.Errorf("创建项目失败: %w", err)
	}
	if err := s.syncPolicyAffecting("project_create", []string{user.ID}); err != nil {
		return nil, ErrPolicySync
	}
	return &project, nil
}

func (s *Service) resolveManagedProject(ctx context.Context, user *model.User, id string, permissions ...string) (*model.Project, error) {
	if id == "" {
		return nil, ErrProjectNotFound
	}
	queryCtx := allDepartmentsContext(ctx, user.ID)
	var project model.Project
	if err := s.db.WithContext(queryCtx).First(&project, "uuid = ?", id).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrProjectNotFound
		}
		return nil, fmt.Errorf("读取项目归属失败: %w", err)
	}
	if user.IsSuperuser {
		return &project, nil
	}
	if !project.IsDefault && project.DepartmentID == user.DepartmentID {
		for _, code := range permissions {
			allowed, err := s.HasPermission(ctx, user, code)
			if err != nil {
				return nil, err
			}
			if allowed {
				return &project, nil
			}
		}
	}
	var count int64
	if err := database.EffectiveProjectMembers(s.db.WithContext(queryCtx)).Where("project_id = ? AND user_id = ?", id, user.ID).Count(&count).Error; err != nil {
		return nil, fmt.Errorf("读取项目成员失败: %w", err)
	}
	if count == 0 {
		return nil, ErrProjectNotFound
	}
	return &project, nil
}

func (s *Service) UpdateProject(ctx context.Context, user *model.User, id, name, description string, active bool) error {
	project, err := s.resolveManagedProject(ctx, user, id, "project.update")
	if err != nil {
		return err
	}
	if err := s.authorizeProjectManagement(ctx, user, project, "project.update"); err != nil {
		return err
	}
	if project.IsDefault && !active {
		return ErrProjectDefault
	}
	name = strings.TrimSpace(name)
	description = strings.TrimSpace(description)
	if name == "" || utf8.RuneCountInString(name) > 96 || utf8.RuneCountInString(description) > 255 {
		return ErrProjectInvalid
	}
	updated := s.db.WithContext(projectContext(ctx, user, project)).Model(&model.Project{}).Where("uuid = ? AND is_default = ?", id, project.IsDefault).Updates(map[string]any{"name": name, "description": description, "is_active": active, "updated_at": time.Now().UTC()})
	if err := updated.Error; err != nil {
		if errors.Is(err, gorm.ErrDuplicatedKey) {
			return ErrProjectConflict
		}
		return fmt.Errorf("更新项目失败: %w", err)
	}
	if updated.RowsAffected == 0 {
		return ErrProjectNotFound
	}
	if project.IsActive != active {
		members, err := s.projectMemberUserIDs(ctx, id)
		if err != nil {
			return err
		}
		s.invalidations.Load().PolicyChangedFor(ctx, members...)
	}
	return nil
}

// projectMemberUserIDs 返回当前项目的成员，变更只通知这些用户重读权限。
func (s *Service) projectMemberUserIDs(ctx context.Context, projectID string) ([]string, error) {
	ids := make([]string, 0)
	if err := database.EffectiveProjectMembers(s.db.WithContext(ctx)).Where("project_id = ?", projectID).Order("user_id ASC").Pluck("user_id", &ids).Error; err != nil {
		return nil, fmt.Errorf("查询项目成员失败: %w", err)
	}
	return ids, nil
}

type ProjectMemberView struct {
	DirectAccess     bool `json:"direct_access"`
	DepartmentAccess bool `json:"department_access"`
	model.ProjectMember
	Username       string `json:"username"`
	Nickname       string `json:"nickname"`
	DepartmentName string `json:"department_name,omitempty"`
}
type ProjectUserChoice struct {
	ID             string `json:"id"`
	Username       string `json:"username"`
	Nickname       string `json:"nickname"`
	DepartmentName string `json:"department_name,omitempty"`
}
type ProjectAccessView struct {
	Departments []ProjectDepartmentChoice `json:"departments"`
	Catalog     []Permission              `json:"catalog"`
	Project     *model.Project            `json:"project"`
	Members     []ProjectMemberView       `json:"members"`
	Users       []ProjectUserChoice       `json:"users"`
	Permissions []string                  `json:"permissions"`
}

func (s *Service) ProjectAccess(ctx context.Context, user *model.User, id string) (*ProjectAccessView, error) {
	project, err := s.resolveManagedProject(ctx, user, id, "project.read", "project.update", "project.delete", "project.member.update")
	if err != nil {
		return nil, err
	}
	permissions, err := s.UserPermissions(projectContext(ctx, user, project), user)
	if err != nil {
		return nil, err
	}
	result := &ProjectAccessView{Project: project, Members: []ProjectMemberView{}, Users: []ProjectUserChoice{}, Departments: []ProjectDepartmentChoice{}, Permissions: permissions}
	for _, item := range Catalog() {
		if ProjectPermission(item.Code) && !strings.HasPrefix(item.Code, "delivery.") {
			result.Catalog = append(result.Catalog, item)
		}
	}
	allowed, err := s.HasPermission(ctx, user, "project.member.update")
	if err != nil {
		return nil, err
	}
	if !allowed || (project.IsDefault && !user.IsSuperuser) {
		return result, nil
	}
	queryCtx := allDepartmentsContext(ctx, user.ID)
	members := database.EffectiveProjectMembers(s.db.WithContext(queryCtx))
	if !user.IsSuperuser {
		// 普通管理员只能查看普通项目的成员目录。
		members = members.Joins("JOIN projects managed ON managed.uuid = project_members.project_id AND managed.is_default = FALSE")
	}
	if err := members.
		Select("project_members.*, users.username, users.nickname, departments.name AS department_name").
		Joins("JOIN users ON users.uuid = project_members.user_id").
		Joins("LEFT JOIN departments ON departments.uuid = users.department_id").
		Where("project_members.project_id = ?", id).Order("users.username").Scan(&result.Members).Error; err != nil {
		return nil, fmt.Errorf("读取项目成员列表失败: %w", err)
	}
	if !project.IsDefault {
		if err := s.db.WithContext(queryCtx).Table("departments d").
			Select("d.uuid AS id, d.name, d.is_active, (pd.id IS NOT NULL) AS assigned").
			Joins("LEFT JOIN project_departments pd ON pd.department_id = d.uuid AND pd.project_id = ?", id).
			Where("d.is_active = TRUE OR pd.id IS NOT NULL").Order("d.name, d.uuid").Scan(&result.Departments).Error; err != nil {
			return nil, fmt.Errorf("读取项目部门列表失败: %w", err)
		}
	}
	if err := s.db.WithContext(queryCtx).Table("users").
		Select("users.uuid AS id, users.username, users.nickname, departments.name AS department_name").
		Joins("LEFT JOIN departments ON departments.uuid = users.department_id").
		Where("users.is_active = ?", true).
		Order("users.username ASC").
		Scan(&result.Users).Error; err != nil {
		return nil, fmt.Errorf("读取可选项目成员失败: %w", err)
	}
	return result, nil
}

// AddProjectMember 只建立项目访问关系，不分配角色。
// 独立模式中新成员需要显式授权；继承模式继续使用全局业务角色与个人例外。
func (s *Service) AddProjectMember(ctx context.Context, user *model.User, projectID, userID string) error {
	return s.changeProjectMember(ctx, user, projectID, userID, true)
}

// RemoveProjectMember 只撤销个人直授，仍由部门继承时保留项目授权。
func (s *Service) RemoveProjectMember(ctx context.Context, user *model.User, projectID, userID string) error {
	return s.changeProjectMember(ctx, user, projectID, userID, false)
}

func (s *Service) changeProjectMember(ctx context.Context, user *model.User, projectID, userID string, add bool) (err error) {
	defer func() {
		if err != nil {
			s.logger.WarnContext(ctx, "修改项目成员失败", "operation", "project_member_update", "project_id", projectID, "user_id", user.ID, "target_user_id", userID, "add", add, "err", err)
		}
	}()
	project, err := s.resolveManagedProject(ctx, user, projectID, "project.member.update")
	if err != nil {
		return err
	}
	if project.IsDefault {
		return ErrProjectDefaultMembership
	}
	allowed, err := s.HasPermission(ctx, user, "project.member.update")
	if err != nil {
		return err
	}
	if !allowed {
		return ErrAccessDelegationDenied
	}
	// 普通管理员不能通过调整自己的项目访问提权；超级管理员始终保留恢复入口。
	if !user.IsSuperuser && userID == user.ID {
		return ErrSelfAccessUpdate
	}
	allDeptCtx := allDepartmentsContext(ctx, user.ID)
	err = s.db.WithContext(allDeptCtx).Transaction(func(tx *gorm.DB) error {
		locked, err := lockProjectMembers(tx, projectID)
		if err != nil {
			return err
		}
		project = locked
		if project.IsDefault {
			return ErrProjectDefaultMembership
		}
		var currentActor model.User
		if err := tx.First(&currentActor, "uuid = ?", user.ID).Error; err != nil && !user.IsSuperuser {
			return ErrAccessDelegationDenied
		}
		actorPermissions, err := platformPermissionSetFromDB(tx, user.ID)
		if err != nil {
			return err
		}
		if !user.IsSuperuser {
			if !currentActor.IsActive || !actorPermissions["project.member.update"] {
				return ErrAccessDelegationDenied
			}
			if project.DepartmentID != currentActor.DepartmentID {
				var membership model.ProjectMember
				if err := database.EffectiveProjectMembers(tx).Where("project_id = ? AND user_id = ?", project.ID, user.ID).Take(&membership).Error; err != nil {
					if errors.Is(err, gorm.ErrRecordNotFound) {
						return ErrAccessDelegationDenied
					}
					return fmt.Errorf("复核当前项目成员失败: %w", err)
				}
			}
		}
		var target model.User
		if err := tx.First(&target, "uuid = ?", userID).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrProjectMember
			}
			return err
		}
		if !add {
			deleted := tx.Where("project_id = ? AND user_id = ?", projectID, userID).Delete(&model.ProjectMember{})
			if deleted.Error != nil || deleted.RowsAffected == 0 {
				return deleted.Error
			}
			var inherited int64
			if err := database.EffectiveProjectMembers(tx).Where("project_id = ? AND user_id = ?", projectID, userID).Count(&inherited).Error; err != nil {
				return err
			}
			if inherited > 0 {
				return nil
			}
			if !user.IsSuperuser {
				if err := preserveProjectManagers(tx, []string{project.ID}, userID); err != nil {
					return err
				}
			}
			return deleteProjectMemberAuthorization(tx, projectID, userID)
		}
		if !target.IsActive {
			return ErrProjectMember
		}
		member := model.ProjectMember{ProjectID: projectID, UserID: userID, CreatedAt: time.Now().UTC()}
		return tx.Clauses(clause.OnConflict{Columns: []clause.Column{{Name: "project_id"}, {Name: "user_id"}}, DoNothing: true}).Create(&member).Error
	})
	if err != nil {
		return err
	}
	// 成员关系在每次请求和长连接授权时重读；同步失败也不能继续访问已移除项目。
	if err := s.syncPolicyAffecting("project_member_update", []string{userID}); err != nil {
		var target model.User
		if readErr := s.db.WithContext(allDeptCtx).First(&target, "uuid = ?", userID).Error; readErr == nil && target.IsSuperuser {
			return ErrPolicySync
		}
		return s.syncUserAccessOrDisable(ctx, userID, "project_member_update")
	}
	return nil
}

func (s *Service) DeleteProject(ctx context.Context, user *model.User, id string) error {
	project, err := s.resolveManagedProject(ctx, user, id, "project.delete")
	if err != nil {
		return err
	}
	if project.IsDefault {
		return ErrProjectDefault
	}
	if err := s.authorizeProjectManagement(ctx, user, project, "project.delete"); err != nil {
		return err
	}
	var members []string
	err = s.db.WithContext(projectContext(ctx, user, project)).Transaction(func(tx *gorm.DB) error {
		locked, err := lockProjectMembers(tx, id)
		if err != nil {
			return err
		}
		if locked.IsDefault {
			return ErrProjectDefault
		}
		if err := database.EffectiveProjectMembers(tx).Where("project_id = ?", id).Pluck("user_id", &members).Error; err != nil {
			return err
		}
		for _, table := range []string{"applications", "git_repositories", "git_credentials", "build_plans", "image_registries", "deployment_plans", "release_plans", "release_workflow_templates", "hosts", "environments", "docker_endpoints", "kubernetes_clusters", "dns_provider_accounts", "notification_channels", "scheduled_tasks", "monitor_rules", "pipeline_runs", "artifacts", "jobs", "outbox_events", "release_workflows", "build_runs", "deployment_targets", "deployment_records", "release_plan_executions", "notifications"} {
			var count int64
			if err := tx.Table(table).Where("project_id = ?", id).Count(&count).Error; err != nil {
				return fmt.Errorf("检查项目资源失败: %w", err)
			}
			if count > 0 {
				return ErrProjectInUse
			}
		}
		var assignments int64
		if err := tx.Model(&model.ApplicationProjectAssignment{}).Where("target_project_id = ?", id).Count(&assignments).Error; err != nil {
			return fmt.Errorf("检查项目应用分配失败: %w", err)
		}
		if assignments > 0 {
			return ErrProjectInUse
		}
		var activeAssistant int64
		if err := tx.Model(&model.AssistantConversation{}).Where("project_id = ? AND lease_until > ?", id, time.Now().UTC()).Count(&activeAssistant).Error; err != nil {
			return fmt.Errorf("检查助手运行状态失败: %w", err)
		}
		if activeAssistant > 0 {
			return ErrProjectInUse
		}
		if err := tx.Model(&model.AssistantAction{}).Where("project_id = ? AND (status = ? OR (status = ? AND expires_at > ?))", id, "executing", "pending", time.Now().UTC()).Count(&activeAssistant).Error; err != nil {
			return fmt.Errorf("检查助手确认状态失败: %w", err)
		}
		if activeAssistant > 0 {
			return ErrProjectInUse
		}
		if err := deleteProjectMemberAuthorization(tx, id, ""); err != nil {
			return err
		}
		if err := tx.Where("project_id = ?", id).Delete(&model.ProjectAuthorization{}).Error; err != nil {
			return err
		}
		if err := tx.Where("project_id = ?", id).Delete(&model.ProjectMember{}).Error; err != nil {
			return err
		}
		if err := tx.WithContext(allDepartmentsContext(ctx, user.ID)).Where("project_id = ?", id).Delete(&model.ProjectDepartment{}).Error; err != nil {
			return err
		}
		if err := tx.Where("project_id = ?", id).Delete(&model.ProjectResourceExclusion{}).Error; err != nil {
			return err
		}
		return tx.Delete(&model.Project{}, "uuid = ?", id).Error
	})
	if err == nil && len(members) > 0 {
		// 失去最后一个普通项目的用户需要立即得到默认项目的策略。
		return s.syncPolicyAffecting("project_delete", members)
	}
	return err
}

func (s *Service) Organization(ctx context.Context) (*model.Organization, error) {
	var result model.Organization
	if err := s.db.WithContext(ctx).First(&result, "uuid = ?", database.DefaultDepartmentID).Error; err != nil {
		return nil, fmt.Errorf("读取公司资料失败: %w", err)
	}
	return &result, nil
}
func (s *Service) UpdateOrganization(ctx context.Context, name, description string) error {
	name = strings.TrimSpace(name)
	description = strings.TrimSpace(description)
	if name == "" || utf8.RuneCountInString(name) > 96 || utf8.RuneCountInString(description) > 255 {
		return ErrProjectInvalid
	}
	if err := s.db.WithContext(ctx).Model(&model.Organization{}).Where("uuid = ?", database.DefaultDepartmentID).Updates(map[string]any{"name": name, "description": description, "updated_at": time.Now().UTC()}).Error; err != nil {
		return fmt.Errorf("保存公司资料失败: %w", err)
	}
	return nil
}

func platformPermissionSetFromDB(tx *gorm.DB, userID string) (map[string]bool, error) {
	result := make(map[string]bool)
	if userID == "" {
		return result, nil
	}
	var codes []string
	if err := tx.Model(&model.RolePermission{}).Select("role_permissions.permission").
		Joins("JOIN user_roles ON user_roles.role_id = role_permissions.role_id").
		Where("user_roles.user_id = ?", userID).Pluck("role_permissions.permission", &codes).Error; err != nil {
		return nil, fmt.Errorf("读取用户角色平台权限失败: %w", err)
	}
	for _, code := range codes {
		if IsKnown(code) && !ProjectPermission(code) {
			result[code] = true
		}
	}
	var overrides []model.UserPermission
	if err := tx.Where("user_id = ?", userID).Find(&overrides).Error; err != nil {
		return nil, fmt.Errorf("读取用户平台权限例外失败: %w", err)
	}
	for _, item := range overrides {
		if item.Effect == model.PermissionAllow && IsKnown(item.Permission) && !ProjectPermission(item.Permission) {
			result[item.Permission] = true
		}
	}
	for _, item := range overrides {
		if item.Effect == model.PermissionDeny {
			delete(result, item.Permission)
		}
	}
	return result, nil
}

func projectPermissionSetFromDB(tx *gorm.DB, userID, projectID string) (map[string]bool, error) {
	sets, err := ProjectPermissionSetsFromDB(tx, userID, []string{projectID})
	if err != nil {
		return nil, err
	}
	if set := sets[projectID]; set != nil {
		return set, nil
	}
	return map[string]bool{}, nil
}
