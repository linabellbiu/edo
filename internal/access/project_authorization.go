package access

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"edo/internal/audit"
	"edo/internal/database"
	"edo/internal/model"
)

var (
	ErrProjectAuthorizationInvalid     = errors.New("项目授权配置无效，请检查成员、角色和项目权限")
	ErrProjectAuthorizationConflict    = errors.New("项目成员或授权已变化，请重新读取后确认")
	ErrProjectAuthorizationUnavailable = errors.New("项目授权暂时不可用，请稍后重试")
	ErrProjectAuthorizationSync        = errors.New("项目授权已保存，权限同步尚未完成，请刷新后查看")
)

const maxProjectAuthorizationMembers = 1000

type ProjectAuthorizationMember struct {
	UserID  string   `json:"user_id"`
	RoleIDs []string `json:"role_ids"`
	Allow   []string `json:"allow"`
	Deny    []string `json:"deny"`
}

type ProjectAuthorizationRole struct {
	ID          string   `json:"id"`
	Name        string   `json:"name"`
	DisplayName string   `json:"display_name"`
	Permissions []string `json:"permissions"`
}

type ProjectAuthorizationView struct {
	Revision string                       `json:"revision"`
	Mode     string                       `json:"mode"`
	Members  []ProjectAuthorizationMember `json:"members"`
	Roles    []ProjectAuthorizationRole   `json:"roles"`
	Catalog  []Permission                 `json:"catalog"`
}

type ProjectAuthorizationInput struct {
	Revision string                       `json:"revision"`
	Members  []ProjectAuthorizationMember `json:"members"`
	Audit    audit.RecordInput            `json:"-"`
}

// 单次批量加载授权输入；哈希包含原始授权和有效身份，而不只包含最终有效权限。
// 因而被 deny 遮蔽的角色规则变化也会作废旧确认。
type projectAuthorizationSnapshot struct {
	Project          model.Project
	State            []model.ProjectAuthorization
	Members          []model.ProjectMember
	Users            []model.User
	Roles            []model.Role
	Rules            []model.RolePermission
	GlobalRoles      []model.UserRole
	GlobalOverrides  []model.UserPermission
	ProjectRoles     []model.ProjectMemberRole
	ProjectOverrides []model.ProjectMemberPermission
}

func readProjectAuthorizationSnapshot(tx *gorm.DB, project *model.Project, actorID string, lock bool) (*projectAuthorizationSnapshot, error) {
	result := &projectAuthorizationSnapshot{Project: *project}
	query := func() *gorm.DB {
		q := tx.Session(&gorm.Session{})
		if lock {
			q = q.Clauses(clause.Locking{Strength: "UPDATE"})
		}
		return q
	}
	if err := query().Where("project_id = ?", project.ID).Find(&result.State).Error; err != nil {
		return nil, err
	}
	// 派生成员集合不加 FOR UPDATE；保存方已取得成员变更锁，所有成员写入遵守同一锁顺序。
	if err := database.EffectiveProjectMembers(tx).Where("project_id = ?", project.ID).Order("user_id ASC").Limit(maxProjectAuthorizationMembers + 1).Scan(&result.Members).Error; err != nil {
		return nil, err
	}
	if len(result.Members) > maxProjectAuthorizationMembers {
		return nil, ErrProjectAuthorizationInvalid
	}
	ids := []string{actorID}
	for _, member := range result.Members {
		ids = append(ids, member.UserID)
	}
	ids = uniqueSorted(ids)
	if err := query().Where("uuid IN ?", ids).Order("uuid ASC").Find(&result.Users).Error; err != nil {
		return nil, err
	}
	if err := query().Order("uuid ASC").Find(&result.Roles).Error; err != nil {
		return nil, err
	}
	if err := query().Order("role_id ASC, permission ASC").Find(&result.Rules).Error; err != nil {
		return nil, err
	}
	if err := query().Where("user_id IN ?", ids).Order("user_id ASC, role_id ASC").Find(&result.GlobalRoles).Error; err != nil {
		return nil, err
	}
	if err := query().Where("user_id IN ?", ids).Order("user_id ASC, permission ASC").Find(&result.GlobalOverrides).Error; err != nil {
		return nil, err
	}
	if err := query().Where("project_id = ?", project.ID).Order("user_id ASC, role_id ASC").Find(&result.ProjectRoles).Error; err != nil {
		return nil, err
	}
	if err := query().Where("project_id = ?", project.ID).Order("user_id ASC, permission ASC").Find(&result.ProjectOverrides).Error; err != nil {
		return nil, err
	}
	return result, nil
}

func (s *projectAuthorizationSnapshot) view(actorID string) *ProjectAuthorizationView {
	result := &ProjectAuthorizationView{Mode: "inherited", Members: []ProjectAuthorizationMember{}, Roles: []ProjectAuthorizationRole{}, Catalog: []Permission{}}
	if len(s.State) > 0 {
		result.Mode = "independent"
	}
	for _, permission := range Catalog() {
		if ProjectPermission(permission.Code) {
			result.Catalog = append(result.Catalog, permission)
		}
	}
	byRole := map[string][]string{}
	for _, rule := range s.Rules {
		if ProjectPermission(rule.Permission) {
			byRole[rule.RoleID] = append(byRole[rule.RoleID], rule.Permission)
		}
	}
	for _, role := range s.Roles {
		permissions := byRole[role.ID]
		if permissions == nil {
			permissions = []string{}
		}
		result.Roles = append(result.Roles, ProjectAuthorizationRole{ID: role.ID, Name: role.Name, DisplayName: role.DisplayName, Permissions: permissions})
	}
	byUser := map[string]*ProjectAuthorizationMember{}
	for _, member := range s.Members {
		byUser[member.UserID] = &ProjectAuthorizationMember{UserID: member.UserID, RoleIDs: []string{}, Allow: []string{}, Deny: []string{}}
	}
	appendRole := func(userID, roleID string) {
		if m := byUser[userID]; m != nil {
			m.RoleIDs = append(m.RoleIDs, roleID)
		}
	}
	appendOverride := func(userID, code string, effect model.PermissionEffect) {
		if m := byUser[userID]; m != nil && ProjectPermission(code) {
			if effect == model.PermissionAllow {
				m.Allow = append(m.Allow, code)
			} else if effect == model.PermissionDeny {
				m.Deny = append(m.Deny, code)
			}
		}
	}
	if result.Mode == "inherited" {
		for _, role := range s.GlobalRoles {
			appendRole(role.UserID, role.RoleID)
		}
		for _, item := range s.GlobalOverrides {
			appendOverride(item.UserID, item.Permission, item.Effect)
		}
	} else {
		for _, role := range s.ProjectRoles {
			appendRole(role.UserID, role.RoleID)
		}
		for _, item := range s.ProjectOverrides {
			appendOverride(item.UserID, item.Permission, item.Effect)
		}
	}
	for _, member := range s.Members {
		result.Members = append(result.Members, *byUser[member.UserID])
	}
	// 只取身份版本和启停等授权字段，不把密码摘要、个人凭据放进预览或摘要输入。
	type identity struct {
		ID, DepartmentID  string
		Version           uint64
		Active, Superuser bool
		UpdatedAt         time.Time
	}
	users := make([]identity, 0, len(s.Users))
	for _, user := range s.Users {
		users = append(users, identity{user.ID, user.DepartmentID, uint64(user.AuthVersion), user.IsActive, user.IsSuperuser, user.UpdatedAt})
	}
	encoded, _ := json.Marshal([]any{actorID, s.Project, s.State, s.Members, users, s.Roles, s.Rules, s.GlobalRoles, s.GlobalOverrides, s.ProjectRoles, s.ProjectOverrides, result.Catalog})
	digest := sha256.Sum256(encoded)
	result.Revision = hex.EncodeToString(digest[:])
	return result
}

// 管理权限仍是平台权限；在同一个数据库事务内复核身份、项目范围及管理权限。
func (s *Service) authorizeProjectAuthorization(tx *gorm.DB, actor *model.User, project *model.Project) (*model.User, error) {
	current, err := s.projectMemberManager(tx, actor)
	if err != nil || current.IsSuperuser {
		return current, err
	}
	if project.IsDefault {
		return nil, ErrAccessDelegationDenied
	}
	if current.DepartmentID != project.DepartmentID {
		var count int64
		if err := database.EffectiveProjectMembers(tx).Where("project_id = ? AND user_id = ?", project.ID, current.ID).Count(&count).Error; err != nil {
			return nil, err
		}
		if count == 0 {
			return nil, ErrAccessDelegationDenied
		}
	}
	return current, nil
}

// 只复核平台成员管理权限，调用方还须在同一事务限定可管理项目。
func (s *Service) projectMemberManager(tx *gorm.DB, actor *model.User) (*model.User, error) {
	if actor == nil {
		return nil, ErrAccessDelegationDenied
	}
	var current model.User
	if err := tx.First(&current, "uuid = ?", actor.ID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrAccessDelegationDenied
		}
		return nil, err
	}
	if !current.IsActive || current.AuthVersion != actor.AuthVersion || current.IsSuperuser != actor.IsSuperuser || current.DepartmentID != actor.DepartmentID {
		return nil, ErrAccessDelegationDenied
	}
	if current.IsSuperuser {
		return &current, nil
	}
	permissions, err := platformPermissionSetFromDB(tx, current.ID)
	if err != nil {
		return nil, err
	}
	allowed, err := s.HasCasbinPermission(tx.Statement.Context, &current, "project.member.update")
	if err != nil {
		return nil, err
	}
	if !permissions["project.member.update"] || !allowed {
		return nil, ErrAccessDelegationDenied
	}
	return &current, nil
}

func (s *Service) projectAuthorizationError(ctx context.Context, actor *model.User, projectID, operation string, err error) error {
	if err == nil {
		return nil
	}
	userID := ""
	if actor != nil {
		userID = actor.ID
	}
	s.logger.WarnContext(ctx, "项目授权操作失败", "operation", operation, "project_id", projectID, "user_id", userID, "err", err)
	for _, known := range []error{ErrProjectNotFound, ErrAccessDelegationDenied, ErrProjectAuthorizationInvalid, ErrProjectAuthorizationConflict, ErrProjectLastOwner, ErrProjectAuthorizationSync} {
		if errors.Is(err, known) {
			return known
		}
	}
	return ErrProjectAuthorizationUnavailable
}

func (s *Service) ProjectAuthorization(ctx context.Context, actor *model.User, projectID string) (result *ProjectAuthorizationView, err error) {
	defer func() { err = s.projectAuthorizationError(ctx, actor, projectID, "project_authorization_read", err) }()
	if actor == nil {
		return nil, ErrAccessDelegationDenied
	}
	err = s.db.WithContext(allDepartmentsContext(ctx, actor.ID)).Transaction(func(tx *gorm.DB) error {
		var project model.Project
		if err := tx.First(&project, "uuid = ?", projectID).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrProjectNotFound
			}
			return err
		}
		if _, err := s.authorizeProjectAuthorization(tx, actor, &project); err != nil {
			return err
		}
		snapshot, err := readProjectAuthorizationSnapshot(tx, &project, actor.ID, false)
		if err != nil {
			return err
		}
		result = snapshot.view(actor.ID)
		return nil
	}, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
	if err != nil {
		return nil, err
	}
	return result, nil
}

func validateProjectAuthorizationInput(input ProjectAuthorizationInput) error {
	if len(input.Revision) != 64 || len(input.Members) > maxProjectAuthorizationMembers || input.Members == nil {
		return ErrProjectAuthorizationInvalid
	}
	if _, err := hex.DecodeString(input.Revision); err != nil {
		return ErrProjectAuthorizationInvalid
	}
	users := map[string]bool{}
	for _, member := range input.Members {
		if member.UserID == "" || users[member.UserID] || len(member.RoleIDs) > 100 || len(member.Allow) > len(catalog) || len(member.Deny) > len(catalog) {
			return ErrProjectAuthorizationInvalid
		}
		users[member.UserID] = true
		roles := map[string]bool{}
		for _, id := range member.RoleIDs {
			if id == "" || roles[id] {
				return ErrProjectAuthorizationInvalid
			}
			roles[id] = true
		}
		codes := map[string]bool{}
		for _, list := range [][]string{member.Allow, member.Deny} {
			for _, code := range list {
				if !ProjectPermission(code) || codes[code] {
					return ErrProjectAuthorizationInvalid
				}
				codes[code] = true
			}
		}
	}
	return nil
}

func (s *Service) SetProjectAuthorization(ctx context.Context, actor *model.User, projectID string, input ProjectAuthorizationInput) (result *ProjectAuthorizationView, err error) {
	defer func() { err = s.projectAuthorizationError(ctx, actor, projectID, "project_authorization_save", err) }()
	if actor == nil {
		return nil, ErrAccessDelegationDenied
	}
	if err = validateProjectAuthorizationInput(input); err != nil {
		return nil, err
	}
	affected := []string{}
	err = s.db.WithContext(allDepartmentsContext(ctx, actor.ID)).Transaction(func(tx *gorm.DB) error {
		project, err := lockProjectMembers(tx, projectID)
		if err != nil {
			return err
		}
		// 先拒绝无权请求，避免其通过预览校验锁定角色目录；取得授权输入锁后再次复核。
		if _, err := s.authorizeProjectAuthorization(tx, actor, project); err != nil {
			return err
		}
		// 固定所有可变授权输入的行锁，和现有角色/用户写入使用同一锁定对象。
		snapshot, err := readProjectAuthorizationSnapshot(tx, project, actor.ID, true)
		if err != nil {
			return err
		}
		current, err := s.authorizeProjectAuthorization(tx, actor, project)
		if err != nil {
			return err
		}
		before := snapshot.view(actor.ID)
		if before.Revision != input.Revision {
			return ErrProjectAuthorizationConflict
		}
		if len(input.Members) != len(snapshot.Members) {
			return ErrProjectAuthorizationInvalid
		}
		members := map[string]bool{}
		users := map[string]bool{}
		roles := map[string][]string{}
		for _, member := range snapshot.Members {
			members[member.UserID] = true
			affected = append(affected, member.UserID)
		}
		for _, user := range snapshot.Users {
			users[user.ID] = true
		}
		for _, role := range before.Roles {
			roles[role.ID] = role.Permissions
		}
		ceiling := map[string]bool{}
		if !current.IsSuperuser {
			ceiling, err = projectPermissionSetFromDB(tx, current.ID, projectID)
			if err != nil {
				return err
			}
			// Casbin 尚未收到新增授权时不能据此继续转授。
			projectCtx := database.WithDepartmentScope(ctx, database.DepartmentScope{UserID: current.ID, ProjectID: projectID, DepartmentID: project.DepartmentID})
			for code := range ceiling {
				allowed, err := s.HasCasbinPermission(projectCtx, current, code)
				if err != nil {
					return err
				}
				if !allowed {
					delete(ceiling, code)
				}
			}
		}
		for _, member := range input.Members {
			if !members[member.UserID] || !users[member.UserID] {
				return ErrProjectAuthorizationInvalid
			}
			for _, id := range member.RoleIDs {
				permissions, ok := roles[id]
				if !ok {
					return ErrProjectAuthorizationInvalid
				}
				for _, code := range permissions {
					if !current.IsSuperuser && !ceiling[code] {
						return ErrAccessDelegationDenied
					}
				}
			}
			for _, code := range member.Allow {
				if !current.IsSuperuser && !ceiling[code] {
					return ErrAccessDelegationDenied
				}
			}
		}
		// 仅替换本次快照中的成员，暂时不具备兜底资格的原成员仍保留独立授权。
		if err := tx.Where("project_id = ? AND user_id IN ?", projectID, affected).Delete(&model.ProjectMemberRole{}).Error; err != nil {
			return err
		}
		if err := tx.Where("project_id = ? AND user_id IN ?", projectID, affected).Delete(&model.ProjectMemberPermission{}).Error; err != nil {
			return err
		}
		now := time.Now().UTC()
		bindings := []model.ProjectMemberRole{}
		overrides := []model.ProjectMemberPermission{}
		for _, member := range input.Members {
			for _, roleID := range member.RoleIDs {
				bindings = append(bindings, model.ProjectMemberRole{ID: uuid.NewString(), ProjectID: projectID, UserID: member.UserID, RoleID: roleID, CreatedAt: now})
			}
			for _, code := range member.Allow {
				overrides = append(overrides, model.ProjectMemberPermission{ID: uuid.NewString(), ProjectID: projectID, UserID: member.UserID, Permission: code, Effect: model.PermissionAllow, CreatedAt: now})
			}
			for _, code := range member.Deny {
				overrides = append(overrides, model.ProjectMemberPermission{ID: uuid.NewString(), ProjectID: projectID, UserID: member.UserID, Permission: code, Effect: model.PermissionDeny, CreatedAt: now})
			}
		}
		if len(bindings) > 0 {
			if err := tx.CreateInBatches(&bindings, 100).Error; err != nil {
				return err
			}
		}
		if len(overrides) > 0 {
			if err := tx.CreateInBatches(&overrides, 100).Error; err != nil {
				return err
			}
		}
		state := model.ProjectAuthorization{ID: uuid.NewString(), ProjectID: projectID, Revision: uuid.NewString(), UpdatedAt: now}
		if err := tx.Clauses(clause.OnConflict{Columns: []clause.Column{{Name: "project_id"}}, DoUpdates: clause.AssignmentColumns([]string{"revision", "updated_at"})}).Create(&state).Error; err != nil {
			return err
		}
		record := input.Audit
		record.ActorUserID = current.ID
		record.Action = "project.member.update"
		record.ResourceType = "project"
		record.ResourceID = projectID
		record.Result = model.AuditSucceeded
		record.Metadata = map[string]any{"operation": "project_authorization_save", "project_id": projectID, "before_mode": before.Mode, "after_mode": "independent", "before_revision": before.Revision, "member_count": len(input.Members), "before_members": before.Members, "after_members": input.Members}
		auditCtx := database.WithDepartmentScope(ctx, database.DepartmentScope{UserID: current.ID, DepartmentID: project.DepartmentID, ProjectID: projectID, AllDepartments: current.IsSuperuser})
		if err := audit.NewService(tx).Record(auditCtx, record); err != nil {
			return err
		}
		after, err := readProjectAuthorizationSnapshot(tx, project, actor.ID, false)
		if err != nil {
			return err
		}
		result = after.view(actor.ID)
		return nil
	})
	if err != nil {
		return nil, err
	}
	if err = s.syncPolicyAffecting("project_authorization_save", affected); err != nil {
		return result, ErrProjectAuthorizationSync
	}
	return result, nil
}

func independentProjectAuthorization(tx *gorm.DB, projectID string) (bool, error) {
	var count int64
	err := tx.Model(&model.ProjectAuthorization{}).Where("project_id = ?", projectID).Count(&count).Error
	return count > 0, err
}

func projectRoleIDs(tx *gorm.DB, userID, projectID string) ([]string, error) {
	independent, err := independentProjectAuthorization(tx, projectID)
	if err != nil {
		return nil, err
	}
	ids := []string{}
	if independent {
		err = tx.Model(&model.ProjectMemberRole{}).Where("project_id = ? AND user_id = ?", projectID, userID).Order("role_id ASC").Pluck("role_id", &ids).Error
	} else {
		err = tx.Model(&model.UserRole{}).Where("user_id = ?", userID).Order("role_id ASC").Pluck("role_id", &ids).Error
	}
	return ids, err
}

// 删除当前授权关系，不删除任何运行快照和审计。
func deleteProjectMemberAuthorization(tx *gorm.DB, projectID, userID string) error {
	query := func() *gorm.DB {
		q := tx.WithContext(allDepartmentsContext(tx.Statement.Context, ""))
		if projectID != "" {
			q = q.Where("project_id = ?", projectID)
		}
		if userID != "" {
			q = q.Where("user_id = ?", userID)
		}
		return q
	}
	if err := query().Delete(&model.ProjectMemberRole{}).Error; err != nil {
		return err
	}
	return query().Delete(&model.ProjectMemberPermission{}).Error
}
