package account

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"gorm.io/gorm"

	"edo/internal/auth"
	"edo/internal/credential"
	"edo/internal/database"
	"edo/internal/model"
)

var usernamePattern = regexp.MustCompile(`^[a-z][a-z0-9_.-]{2,31}$`)

const (
	initialAdminUsername = "admin"
	initialAdminPassword = "123456"
)

var (
	ErrInvalidUser        = errors.New("用户信息无效")
	ErrInvalidPassword    = errors.New("密码格式无效")
	ErrPasswordUnchanged  = errors.New("新密码不能与当前密码相同")
	ErrUsernameExists     = errors.New("用户名已存在")
	ErrUserNotFound       = errors.New("用户不存在")
	ErrSuperuserImmutable = errors.New("不能通过接口修改超级管理员状态")
	ErrUserCredentialUsed = errors.New("该用户的个人 Git 令牌仍被代码仓库引用，请先为仓库更换凭据")
)

type Service struct {
	db            *gorm.DB
	invalidations *auth.Invalidations
}

func NewService(db *gorm.DB) *Service { return &Service{db: db} }

func (s *Service) SetInvalidations(invalidations *auth.Invalidations) {
	s.invalidations = invalidations
}

// EnsureInitialAdmin 仅在账户表为空时创建产品约定的默认管理员。
// 默认口令保持不变，但账户带有强制改密标记：改密成功前，只能访问改密、身份信息和登出接口。
func (s *Service) EnsureInitialAdmin(ctx context.Context) (*model.User, bool, error) {
	var count int64
	if err := s.db.WithContext(ctx).Model(&model.User{}).Count(&count).Error; err != nil {
		return nil, false, fmt.Errorf("检查初始化账户失败: %w", err)
	}
	if count > 0 {
		return nil, false, nil
	}

	passwordHash, err := auth.HashPassword(initialAdminPassword)
	if err != nil {
		return nil, false, fmt.Errorf("生成初始化账户密码摘要失败: %w", err)
	}
	var created *model.User
	err = s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := database.LockDefaultProjectMembership(tx); err != nil {
			return err
		}
		if err := tx.Model(&model.User{}).Count(&count).Error; err != nil {
			return fmt.Errorf("再次检查初始化账户失败: %w", err)
		}
		if count > 0 {
			return nil
		}
		now := time.Now().UTC()
		created = &model.User{
			ID: uuid.NewString(), Username: initialAdminUsername, Nickname: "管理员", PasswordHash: passwordHash,
			DepartmentID: database.DefaultDepartmentID, IsActive: true, IsSuperuser: true,
			MustChangePassword: true,
			AuthVersion:        1, CreatedAt: now, UpdatedAt: now,
		}
		if err := tx.Create(created).Error; err != nil {
			return fmt.Errorf("创建初始化账户失败: %w", err)
		}
		return nil
	})
	if err != nil {
		return nil, false, err
	}
	return created, created != nil, nil
}

func (s *Service) CreateAdmin(ctx context.Context, username, nickname, password string) (*model.User, error) {
	return s.create(ctx, username, nickname, password, database.DefaultDepartmentID, true)
}

func (s *Service) CreateUser(ctx context.Context, username, nickname, password string) (*model.User, error) {
	return s.CreateUserInDepartment(ctx, username, nickname, password, database.DefaultDepartmentID)
}

func (s *Service) CreateUserInDepartment(ctx context.Context, username, nickname, password, departmentID string) (*model.User, error) {
	return s.create(ctx, username, nickname, password, departmentID, false)
}

func (s *Service) create(ctx context.Context, username, nickname, password, departmentID string, superuser bool) (*model.User, error) {
	username = strings.ToLower(strings.TrimSpace(username))
	nickname = strings.TrimSpace(nickname)
	departmentID = strings.TrimSpace(departmentID)
	if !usernamePattern.MatchString(username) || departmentID == "" {
		return nil, fmt.Errorf("%w：用户名须为 3 到 32 位小写字母、数字、点、横线或下划线，且以字母开头", ErrInvalidUser)
	}
	if nickname == "" {
		nickname = username
	}
	if utf8.RuneCountInString(nickname) > 64 {
		return nil, fmt.Errorf("%w：用户昵称不能超过 64 个字符", ErrInvalidUser)
	}
	if err := ValidatePassword(password); err != nil {
		return nil, err
	}
	passwordHash, err := auth.HashPassword(password)
	if err != nil {
		return nil, fmt.Errorf("生成管理员密码摘要失败: %w", err)
	}
	now := time.Now().UTC()
	user := &model.User{
		ID: uuid.NewString(), Username: username, Nickname: nickname, PasswordHash: passwordHash,
		DepartmentID: departmentID, IsActive: true, IsSuperuser: superuser, CreatedAt: now, UpdatedAt: now,
	}
	if err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := database.LockDefaultProjectMembership(tx); err != nil {
			return err
		}
		return tx.Create(user).Error
	}); err != nil {
		if errors.Is(err, gorm.ErrDuplicatedKey) {
			return nil, ErrUsernameExists
		}
		return nil, fmt.Errorf("创建用户失败: %w", err)
	}
	return user, nil
}

func (s *Service) SetDepartment(ctx context.Context, userID, departmentID string) (err error) {
	defer func() {
		if err != nil {
			slog.WarnContext(ctx, "调整用户部门失败", "operation", "user_department_update", "user_id", userID, "department_id", departmentID, "err", err)
		}
	}()
	departmentID = strings.TrimSpace(departmentID)
	if departmentID == "" {
		return ErrInvalidUser
	}
	if err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := database.LockDefaultProjectMembership(tx); err != nil {
			return err
		}
		user, err := database.LockUser(tx, userID)
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return ErrUserNotFound
		}
		if err != nil {
			return err
		}
		if user.IsSuperuser {
			return ErrSuperuserImmutable
		}
		if err := NewService(tx).EnsureCredentialsUnreferenced(ctx, user.ID, user.DepartmentID); err != nil {
			return err
		}
		var departmentCount int64
		if err := tx.Model(&model.Department{}).
			Where("uuid = ? AND is_active = ?", departmentID, true).Count(&departmentCount).Error; err != nil {
			return fmt.Errorf("查询目标部门失败: %w", err)
		}
		if departmentCount != 1 {
			return ErrInvalidUser
		}
		// 只在旧部门是唯一来源时清理原项目授权。调入部门也有同一项目时授权连续。
		if user.DepartmentID != departmentID {
			neutral := tx.WithContext(database.WithDepartmentScope(ctx, database.DepartmentScope{AllDepartments: true}))
			old := neutral.Model(&model.ProjectDepartment{}).Select("project_id").Where("department_id = ?", user.DepartmentID)
			next := neutral.Model(&model.ProjectDepartment{}).Select("project_id").Where("department_id = ?", departmentID)
			direct := neutral.Model(&model.ProjectMember{}).Select("project_id").Where("user_id = ?", user.ID)
			for _, item := range []any{&model.ProjectMemberRole{}, &model.ProjectMemberPermission{}} {
				if err := neutral.Where("user_id = ? AND project_id IN (?) AND project_id NOT IN (?) AND project_id NOT IN (?)", user.ID, old, next, direct).Delete(item).Error; err != nil {
					return fmt.Errorf("清理调出成员的原项目授权失败: %w", err)
				}
			}
		}
		return tx.Model(user).Updates(map[string]any{
			"department_id": departmentID, "auth_version": gorm.Expr("auth_version + ?", 1), "updated_at": time.Now().UTC(),
		}).Error
	}); err != nil {
		return err
	}
	s.invalidations.UserChanged(ctx, userID)
	return nil
}

// EnsureCredentialsUnreferenced 防止调动或删除用户时破坏仍在运行的部门仓库。
// 个人令牌归用户所有；引用必须先在原部门仓库中解除或替换。
// 删除或调动的调用方必须已在同一事务持有用户锁，以阻止新增个人凭据遗漏。
// 独立读取本方法只能取得检查结果，不构成后续写操作的原子保证。
func (s *Service) EnsureCredentialsUnreferenced(ctx context.Context, userID, departmentID string) error {
	var credentialIDs []string
	if err := s.db.WithContext(ctx).Model(&model.GitCredential{}).
		Where("user_id = ? AND project_id = ?", userID, "").Pluck("uuid", &credentialIDs).Error; err != nil {
		slog.ErrorContext(ctx, "查询用户个人凭据失败", "operation", "user_credential_list", "user_id", userID, "err", err)
		return fmt.Errorf("查询用户个人 Git 令牌失败: %w", err)
	}
	if len(credentialIDs) == 0 {
		return nil
	}
	if err := credential.LockReferences(s.db.WithContext(ctx), credentialIDs); err != nil {
		return err
	}
	used, err := credential.ReferencesInUse(s.db.WithContext(ctx), credentialIDs, departmentID)
	if err != nil {
		return err
	}
	if used {
		return ErrUserCredentialUsed
	}
	return nil
}

type MemberSummary struct {
	ID           string `gorm:"column:uuid" json:"id"`
	Username     string `json:"username"`
	Nickname     string `json:"nickname"`
	DepartmentID string `json:"department_id"`
	IsActive     bool   `json:"is_active"`
}

// 组织树仅需要成员基本信息，不读取密码、角色和权限明细。
func (s *Service) ListMemberSummaries(ctx context.Context, limit, offset int) ([]MemberSummary, error) {
	if limit < 1 || limit > 200 {
		limit = 50
	}
	if offset < 0 {
		offset = 0
	}
	users := []MemberSummary{}
	if err := s.db.WithContext(ctx).Model(&model.User{}).
		Select("uuid", "username", "nickname", "department_id", "is_active").
		Order("id DESC").Limit(limit).Offset(offset).Find(&users).Error; err != nil {
		return nil, fmt.Errorf("查询部门成员失败: %w", err)
	}
	return users, nil
}

func (s *Service) List(ctx context.Context, limit, offset int) ([]model.User, error) {
	if limit < 1 || limit > 200 {
		limit = 50
	}
	if offset < 0 {
		offset = 0
	}
	var users []model.User
	if err := s.db.WithContext(ctx).Order("username ASC").Limit(limit).Offset(offset).Find(&users).Error; err != nil {
		return nil, fmt.Errorf("查询用户失败: %w", err)
	}
	return users, nil
}

func (s *Service) SetActive(ctx context.Context, userID string, active bool) (err error) {
	defer func() {
		if err != nil {
			slog.WarnContext(ctx, "修改用户启停状态失败", "operation", "user_status_update", "user_id", userID, "active", active, "err", err)
		}
	}()
	var user model.User
	if err := s.db.WithContext(ctx).First(&user, "uuid = ?", userID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return ErrUserNotFound
		}
		return fmt.Errorf("查询待修改用户失败: %w", err)
	}
	if user.IsSuperuser {
		return ErrSuperuserImmutable
	}
	updates := map[string]any{"is_active": active, "updated_at": time.Now().UTC()}
	if !active {
		// 停用与会话版本递增在同一条更新中完成，未访问的旧会话也不能在重新启用后复活。
		updates["auth_version"] = gorm.Expr("auth_version + ?", 1)
	}
	// 只更新实际状态转换；重复停用不反复递增，重新启用也不恢复旧认证版本。
	result := s.db.WithContext(ctx).Model(&model.User{}).
		Where("uuid = ? AND is_active = ? AND is_superuser = ?", userID, !active, false).
		Updates(updates)
	if result.Error != nil {
		return fmt.Errorf("修改用户状态失败: %w", result.Error)
	}
	if result.RowsAffected > 0 {
		s.invalidations.UserChanged(ctx, userID)
	}
	return nil
}

func (s *Service) FindByID(ctx context.Context, id string) (*model.User, error) {
	var user model.User
	if err := s.db.WithContext(ctx).First(&user, "uuid = ?", id).Error; err != nil {
		return nil, err
	}
	return &user, nil
}

func (s *Service) FindByUsername(ctx context.Context, username string) (*model.User, error) {
	var user model.User
	if err := s.db.WithContext(ctx).First(&user, "username = ?", strings.ToLower(strings.TrimSpace(username))).Error; err != nil {
		return nil, err
	}
	return &user, nil
}

func (s *Service) MarkLogin(ctx context.Context, userID string, at time.Time) error {
	return s.db.WithContext(ctx).Model(&model.User{}).Where("uuid = ?", userID).
		Updates(map[string]any{"last_login_at": at, "updated_at": at}).Error
}

// ResetPassword 由离线管理员命令调用，同时重新启用完成身份确认的账户。
func (s *Service) ResetPassword(ctx context.Context, username, password string) (*model.User, error) {
	username = strings.ToLower(strings.TrimSpace(username))
	if !usernamePattern.MatchString(username) {
		return nil, ErrInvalidUser
	}
	if err := ValidatePassword(password); err != nil {
		return nil, err
	}
	passwordHash, err := auth.HashPassword(password)
	if err != nil {
		return nil, fmt.Errorf("生成用户密码摘要失败: %w", err)
	}
	now := time.Now().UTC()
	result := s.db.WithContext(ctx).Model(&model.User{}).Where("username = ?", username).Updates(map[string]any{
		"password_hash":        passwordHash,
		"is_active":            true,
		"auth_version":         gorm.Expr("auth_version + ?", 1),
		"must_change_password": false,
		"updated_at":           now,
	})
	if result.Error != nil {
		return nil, fmt.Errorf("重置用户密码失败: %w", result.Error)
	}
	if result.RowsAffected != 1 {
		return nil, ErrUserNotFound
	}
	var user model.User
	// 更新已成功时，后续结果重读失败也必须通知在线身份重新验证。
	defer func() {
		if user.ID != "" {
			s.invalidations.UserChanged(ctx, user.ID)
		} else {
			s.invalidations.PolicyChanged(ctx)
		}
	}()
	if err := s.db.WithContext(ctx).First(&user, "username = ?", username).Error; err != nil {
		return nil, fmt.Errorf("读取密码重置结果失败: %w", err)
	}
	return &user, nil
}

// ChangePassword 只允许用户修改自己的本地密码。修改成功后递增认证版本，
// 使其他设备和当前设备的旧会话统一失效。
func (s *Service) ChangePassword(ctx context.Context, userID, newPassword string) error {
	if strings.TrimSpace(userID) == "" {
		return ErrUserNotFound
	}
	if err := ValidatePassword(newPassword); err != nil {
		return err
	}

	var user model.User
	if err := s.db.WithContext(ctx).First(&user, "uuid = ?", userID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return ErrUserNotFound
		}
		return fmt.Errorf("读取当前用户失败: %w", err)
	}
	matched, err := auth.ComparePassword(newPassword, user.PasswordHash)
	if err != nil {
		return fmt.Errorf("校验新密码失败: %w", err)
	}
	if matched {
		return ErrPasswordUnchanged
	}
	passwordHash, err := auth.HashPassword(newPassword)
	if err != nil {
		return fmt.Errorf("生成新密码摘要失败: %w", err)
	}
	now := time.Now().UTC()
	result := s.db.WithContext(ctx).Model(&model.User{}).
		Where("uuid = ? AND auth_version = ?", user.ID, user.AuthVersion).
		Updates(map[string]any{
			"password_hash":        passwordHash,
			"auth_version":         gorm.Expr("auth_version + ?", 1),
			"must_change_password": false,
			"updated_at":           now,
		})
	if result.Error != nil {
		return fmt.Errorf("修改当前用户密码失败: %w", result.Error)
	}
	if result.RowsAffected != 1 {
		return errors.New("用户信息已发生变化，请重新登录后再试")
	}
	s.invalidations.UserChanged(ctx, user.ID)
	return nil
}

func ValidatePassword(password string) error {
	length := utf8.RuneCountInString(password)
	if length == 0 {
		slog.Warn("账户密码校验失败", "operation", "account_password_validate", "reason", "empty")
		return fmt.Errorf("%w：密码不能为空", ErrInvalidPassword)
	}
	if length > 128 || len(password) > 512 {
		return fmt.Errorf("%w：密码不能超过 128 个字符", ErrInvalidPassword)
	}
	return nil
}
