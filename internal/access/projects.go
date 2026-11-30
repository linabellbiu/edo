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
	ErrProjectNotFound = errors.New("项目不存在或无权访问")
	ErrProjectInvalid  = errors.New("请输入有效的项目名称和说明")
	ErrProjectMember   = errors.New("成员必须是项目所属部门的有效用户")
	ErrProjectInUse    = errors.New("项目仍有业务资源，不能删除")
	ErrProjectConflict = errors.New("本部门已存在同名项目")
	ErrProjectDefault  = errors.New("默认项目不能停用或删除")
)

func (s *Service) Projects(ctx context.Context, user *model.User) ([]model.Project, error) {
	query := s.db.WithContext(ctx).Model(&model.Project{})
	if !user.IsSuperuser {
		query = query.Where("department_id = ? AND (uuid IN (?))", user.DepartmentID, s.db.Model(&model.ProjectMember{}).Select("project_id").Where("user_id = ?", user.ID))
	}
	var result []model.Project
	if err := query.Order("is_default DESC, name ASC").Find(&result).Error; err != nil {
		return nil, fmt.Errorf("查询项目空间失败: %w", err)
	}
	if err := s.fillProjectDepartmentNames(ctx, result); err != nil {
		return nil, err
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
	var project model.Project
	if err := s.db.WithContext(ctx).First(&project, "uuid = ?", id).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrProjectNotFound
		}
		return nil, fmt.Errorf("读取项目归属失败: %w", err)
	}
	if !user.IsSuperuser {
		if user.DepartmentID != project.DepartmentID {
			return nil, ErrProjectNotFound
		}
		{
			var count int64
			if err := s.db.WithContext(ctx).Model(&model.ProjectMember{}).Where("project_id = ? AND user_id = ?", id, user.ID).Count(&count).Error; err != nil {
				return nil, fmt.Errorf("读取项目成员失败: %w", err)
			}
			if count == 0 {
				return nil, ErrProjectNotFound
			}
		}
	}
	return &project, nil
}

func projectContext(ctx context.Context, user *model.User, project *model.Project) context.Context {
	return database.WithDepartmentScope(ctx, database.DepartmentScope{UserID: user.ID, DepartmentID: project.DepartmentID, ProjectID: project.ID, AllDepartments: user.IsSuperuser})
}

func (s *Service) CreateProject(ctx context.Context, user *model.User, name, description, departmentID string) (*model.Project, error) {
	if err := s.EnsureProjectRoles(ctx); err != nil {
		return nil, err
	}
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
		if err := tx.Create(&project).Error; err != nil {
			return err
		}
		// 项目只建立访问范围；创建者获得内置项目管理员角色（全局角色），
		// 在项目内是否生效由成员资格决定。
		if err := tx.Create(&model.ProjectMember{ProjectID: project.ID, UserID: user.ID, CreatedAt: now}).Error; err != nil {
			return err
		}
		if user.IsSuperuser {
			return nil
		}
		return tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&model.UserRole{UserID: user.ID, RoleID: ProjectOwnerRoleID, CreatedAt: now}).Error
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

func (s *Service) UpdateProject(ctx context.Context, user *model.User, id, name, description string, active bool) error {
	project, err := s.ResolveProject(ctx, user, id)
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
	if err := s.db.WithContext(ctx).Model(&model.Project{}).Where("uuid = ?", id).Updates(map[string]any{"name": name, "description": description, "is_active": active, "updated_at": time.Now().UTC()}).Error; err != nil {
		if errors.Is(err, gorm.ErrDuplicatedKey) {
			return ErrProjectConflict
		}
		return fmt.Errorf("更新项目失败: %w", err)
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
	if err := s.db.WithContext(ctx).Model(&model.ProjectMember{}).Where("project_id = ?", projectID).Order("user_id ASC").Pluck("user_id", &ids).Error; err != nil {
		return nil, fmt.Errorf("查询项目成员失败: %w", err)
	}
	return ids, nil
}

type ProjectMemberView struct {
	model.ProjectMember
	Username string `json:"username"`
	Nickname string `json:"nickname"`
}
type ProjectUserChoice struct {
	ID       string `json:"id"`
	Username string `json:"username"`
	Nickname string `json:"nickname"`
}
type ProjectAccessView struct {
	Catalog     []Permission        `json:"catalog"`
	Project     *model.Project      `json:"project"`
	Members     []ProjectMemberView `json:"members"`
	Users       []ProjectUserChoice `json:"users"`
	Permissions []string            `json:"permissions"`
}

func (s *Service) ProjectAccess(ctx context.Context, user *model.User, id string) (*ProjectAccessView, error) {
	project, err := s.ResolveProject(ctx, user, id)
	if err != nil {
		return nil, err
	}
	permissions, err := s.UserPermissions(projectContext(ctx, user, project), user)
	if err != nil {
		return nil, err
	}
	result := &ProjectAccessView{Project: project, Members: []ProjectMemberView{}, Users: []ProjectUserChoice{}, Permissions: permissions}
	for _, item := range Catalog() {
		if ProjectPermission(item.Code) && !strings.HasPrefix(item.Code, "delivery.") {
			result.Catalog = append(result.Catalog, item)
		}
	}
	allowed, err := s.HasPermission(projectContext(ctx, user, project), user, "project.member.update")
	if err != nil {
		return nil, err
	}
	if !allowed {
		return result, nil
	}
	if err := s.db.WithContext(ctx).Table("project_members").Select("project_members.*, users.username, users.nickname").Joins("JOIN users ON users.uuid = project_members.user_id").Where("project_members.project_id = ?", id).Scan(&result.Members).Error; err != nil {
		return nil, fmt.Errorf("读取项目成员列表失败: %w", err)
	}
	if err := s.db.WithContext(ctx).Model(&model.User{}).Select("uuid AS id, username, nickname").Where("department_id = ? AND is_active = ?", project.DepartmentID, true).Find(&result.Users).Error; err != nil {
		return nil, fmt.Errorf("读取可选项目成员失败: %w", err)
	}
	return result, nil
}

// AddProjectMember 只建立项目访问关系。角色与项目互不绑定：
// 用户在该项目的权限来自其全局角色和个人例外，并始终要求成员资格。
func (s *Service) AddProjectMember(ctx context.Context, user *model.User, projectID, userID string) error {
	return s.changeProjectMember(ctx, user, projectID, userID, true)
}

// RemoveProjectMember 移除项目访问关系；移除后该用户的全局角色不再在该项目生效。
func (s *Service) RemoveProjectMember(ctx context.Context, user *model.User, projectID, userID string) error {
	return s.changeProjectMember(ctx, user, projectID, userID, false)
}

func (s *Service) changeProjectMember(ctx context.Context, user *model.User, projectID, userID string, add bool) (err error) {
	defer func() {
		if err != nil {
			s.logger.WarnContext(ctx, "修改项目成员失败", "operation", "project_member_update", "project_id", projectID, "user_id", user.ID, "target_user_id", userID, "add", add, "err", err)
		}
	}()
	project, err := s.ResolveProject(ctx, user, projectID)
	if err != nil {
		return err
	}
	scope := projectContext(ctx, user, project)
	allowed, err := s.HasPermission(scope, user, "project.member.update")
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
	err = s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		locked, err := lockProjectMembers(tx, projectID)
		if err != nil {
			return err
		}
		project = locked
		var currentActor model.User
		if err := tx.First(&currentActor, "uuid = ?", user.ID).Error; err != nil && !user.IsSuperuser {
			return ErrAccessDelegationDenied
		}
		actorPermissions, err := projectPermissionSetFromDB(tx, user.ID, projectID)
		if err != nil {
			return err
		}
		if !user.IsSuperuser {
			if !currentActor.IsActive || currentActor.DepartmentID != project.DepartmentID {
				return ErrAccessDelegationDenied
			}
			var membership model.ProjectMember
			if err := tx.Where("project_id = ? AND user_id = ?", project.ID, user.ID).First(&membership).Error; err != nil {
				if errors.Is(err, gorm.ErrRecordNotFound) {
					return ErrAccessDelegationDenied
				}
				return fmt.Errorf("复核当前项目成员失败: %w", err)
			}
			if !actorPermissions["project.member.update"] {
				return ErrAccessDelegationDenied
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
			if !user.IsSuperuser {
				if err := preserveProjectManager(tx, project, userID); err != nil {
					return err
				}
			}
			return tx.Where("project_id = ? AND user_id = ?", projectID, userID).Delete(&model.ProjectMember{}).Error
		}
		if target.DepartmentID != project.DepartmentID || !target.IsActive {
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
		if readErr := s.db.WithContext(ctx).First(&target, "uuid = ?", userID).Error; readErr == nil && target.IsSuperuser {
			return ErrPolicySync
		}
		return s.syncUserAccessOrDisable(ctx, userID, "project_member_update")
	}
	return nil
}

func (s *Service) DeleteProject(ctx context.Context, user *model.User, id string) error {
	project, err := s.ResolveProject(ctx, user, id)
	if err != nil {
		return err
	}
	if project.IsDefault {
		return ErrProjectDefault
	}
	if err := s.authorizeProjectManagement(ctx, user, project, "project.delete"); err != nil {
		return err
	}
	members, err := s.projectMemberUserIDs(ctx, id)
	if err != nil {
		return err
	}
	err = s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var locked model.Project
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&locked, "uuid = ?", id).Error; err != nil {
			return err
		}
		for _, table := range []string{"applications", "git_repositories", "build_plans", "image_registries", "deployment_plans", "release_plans", "release_workflow_templates", "hosts", "environments", "docker_endpoints", "kubernetes_clusters", "dns_provider_accounts", "notification_channels", "scheduled_tasks", "monitor_rules", "pipeline_runs", "artifacts", "jobs", "outbox_events", "release_workflows", "build_runs", "deployment_targets", "deployment_records", "release_plan_executions", "notifications"} {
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
		if err := tx.Where("project_id = ?", id).Delete(&model.ProjectMember{}).Error; err != nil {
			return err
		}
		if err := tx.Where("project_id = ?", id).Delete(&model.ProjectResourceExclusion{}).Error; err != nil {
			return err
		}
		return tx.Delete(&model.Project{}, "uuid = ?", id).Error
	})
	if err == nil {
		s.invalidations.Load().PolicyChangedFor(ctx, members...)
	}
	return err
}

const (
	ProjectOwnerRoleID     = "bbf0404f-7165-5119-8620-194a3fab6c01"
	projectDeveloperRoleID = "bbf0404f-7165-5119-8620-194a3fab6c03"
)

func projectDeveloperWritePermission(code string) bool {
	// 开发角色只包含日常开发动作；新增的创建、修改或执行权限必须逐项评估。
	switch code {
	case "application.create", "application.update", "application.execute",
		"repository.create", "repository.update",
		"workflow.create", "workflow.update",
		"build_plan.create", "build_plan.update", "pipeline_run.execute":
		return true
	default:
		return false
	}
}

// 内置角色是全局权限集合，本身不绑定任何项目；说明只描述权限范围与生效条件。
const (
	legacyProjectRoleDescription = "仅包含项目内能力，不授予公司及账号管理权限"
	// previousProjectRoleDescription 是仅在角色默认权限还只含项目内动作时的说明。
	previousProjectRoleDescription = "只含项目内动作权限，不授予公司及账号管理权限；加入项目后才生效，角色不绑定项目"
	projectRoleDescription         = "含项目内动作和系统运行信息查看权限，不授予公司及账号管理权限；加入项目后才生效，角色不绑定项目"
)

// projectRoleDefaultPlatformReadPermissions 是内置项目角色默认拥有的平台只读权限。
// 项目成员需要查看系统版本和基础服务状态；公司、账号、系统配置等平台管理能力仍不授予。
var projectRoleDefaultPlatformReadPermissions = map[string]struct{}{
	PermissionSystemRead: {},
}

// projectRoleTemplatePermission 判断权限是否进入内置项目角色模板。
// 项目内权限沿用 ProjectPermission 的范围，平台侧只额外放行明确列出的只读项。
func projectRoleTemplatePermission(code string) bool {
	if ProjectPermission(code) {
		return true
	}
	_, ok := projectRoleDefaultPlatformReadPermissions[code]
	return ok
}

func (s *Service) EnsureProjectRoles(ctx context.Context) error {
	var roleID string
	changed := false
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		for _, preset := range []struct{ id, name, label string }{{ProjectOwnerRoleID, "edo_project_owner", "项目管理员"}, {"bbf0404f-7165-5119-8620-194a3fab6c02", "edo_project_viewer", "项目只读成员"}, {projectDeveloperRoleID, "edo_project_developer", "项目开发成员"}} {
			roleID = preset.id
			var count int64
			if err := tx.Model(&model.Role{}).Where("uuid = ?", preset.id).Count(&count).Error; err != nil {
				return err
			}
			now := time.Now().UTC()
			if count == 0 {
				role := model.Role{ID: preset.id, Name: preset.name, DisplayName: preset.label, Description: projectRoleDescription, CreatedAt: now, UpdatedAt: now}
				if err := tx.Create(&role).Error; err != nil {
					return err
				}
				changed = true
			} else {
				// 仅更新仍是内置历史原文的说明，保留管理员自定义过的文案。
				if err := tx.Model(&model.Role{}).Where("uuid = ? AND description IN ?", preset.id, []string{legacyProjectRoleDescription, previousProjectRoleDescription}).Update("description", projectRoleDescription).Error; err != nil {
					return err
				}
			}
			if count > 0 && preset.id != projectDeveloperRoleID {
				continue
			}
			var permissions []string
			for _, item := range catalog {
				if !projectRoleTemplatePermission(item.Code) || strings.HasPrefix(item.Code, "delivery.") || item.Code == PermissionK3sUninstall {
					continue
				}
				include := preset.id == ProjectOwnerRoleID || item.Action == "read" && !item.Dangerous || preset.id == projectDeveloperRoleID && projectDeveloperWritePermission(item.Code)
				if include {
					permissions = append(permissions, item.Code)
				}
			}
			permissions = uniqueSorted(permissions)
			if count > 0 {
				// 只收敛固定 UUID 的内置开发模板，保留角色本体及成员、自定义角色关联。
				var existing []string
				if err := tx.Model(&model.RolePermission{}).Where("role_id = ?", preset.id).Order("permission ASC").Pluck("permission", &existing).Error; err != nil {
					return err
				}
				// 数据库排序规则可能忽略标点，使用相同字节序比较以保留稳定权限行。
				slices.Sort(existing)
				if slices.Equal(existing, permissions) {
					continue
				}
			}
			if err := replacePermissions(tx, preset.id, permissions, now); err != nil {
				return err
			}
			changed = true
		}
		return nil
	})
	if err != nil {
		s.logger.Error("初始化项目角色失败", "operation", "project_role_bootstrap", "role_id", roleID, "err", err)
		return err
	}
	// 内置角色已经就绪时不做任何策略重载，避免每次创建项目都通知全部在线身份。
	if !changed {
		return nil
	}
	return s.syncPolicy("project_role_bootstrap")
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

func projectPermissionSetFromDB(tx *gorm.DB, userID, projectID string) (map[string]bool, error) {
	result := make(map[string]bool)
	if userID == "" || projectID == "" {
		return result, nil
	}
	var membership int64
	if err := tx.Model(&model.ProjectMember{}).Where("project_id = ? AND user_id = ?", projectID, userID).Count(&membership).Error; err != nil {
		return nil, fmt.Errorf("读取项目成员资格失败: %w", err)
	}
	// 项目权限必须同时具备项目成员资格；角色本身不携带任何项目范围。
	if membership == 0 {
		return result, nil
	}
	var codes []string
	if err := tx.Model(&model.RolePermission{}).Select("role_permissions.permission").
		Joins("JOIN user_roles ON user_roles.role_id = role_permissions.role_id").
		Where("user_roles.user_id = ?", userID).Pluck("role_permissions.permission", &codes).Error; err != nil {
		return nil, fmt.Errorf("读取用户角色项目权限失败: %w", err)
	}
	for _, code := range codes {
		if ProjectPermission(code) {
			result[code] = true
		}
	}
	var overrides []model.UserPermission
	if err := tx.Where("user_id = ?", userID).Find(&overrides).Error; err != nil {
		return nil, fmt.Errorf("读取项目委派例外失败: %w", err)
	}
	for _, item := range overrides {
		if item.Effect == model.PermissionAllow && ProjectPermission(item.Permission) {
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
