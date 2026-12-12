package credential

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
	"gorm.io/gorm/clause"

	"edo/internal/database"
	"edo/internal/model"
	"edo/internal/secret"
)

var (
	ErrInvalidCredential  = errors.New("Git 令牌信息无效")
	ErrCredentialExists   = errors.New("Git 令牌名称已存在")
	ErrCredentialNotFound = errors.New("Git 令牌不存在")
	ErrCredentialInUse    = errors.New("Git 令牌正在被代码仓库使用，不能删除")
)

var credentialNamePattern = regexp.MustCompile(`^[\p{L}\p{N}][\p{L}\p{N}_. -]{1,127}$`)

type Input struct {
	Scope    string
	Name     string
	Provider model.GitProvider
	AuthType model.GitAuthType
	Username string
	Secret   *string
}

type Service struct {
	db      *gorm.DB
	secrets *secret.Manager
}

func NewService(db *gorm.DB, secrets *secret.Manager) *Service {
	return &Service{db: db, secrets: secrets}
}

// VisibleCredentials 仅使用服务端核验的项目范围。没有项目时，不能把空项目
// 当作一个共享范围，否则所有用户的个人令牌都会被选中。
func VisibleCredentials(tx *gorm.DB, userID string) *gorm.DB {
	scope, _ := database.DepartmentScopeFromContext(tx.Statement.Context)
	if userID == "" || scope.UserID != "" && scope.UserID != userID {
		return tx.Where("1 = 0")
	}
	if scope.ProjectID == "" {
		return tx.Where("project_id = '' AND user_id = ?", userID)
	}
	return tx.Where("((project_id = '' AND user_id = ?) OR project_id = ?)", userID, scope.ProjectID)
}

func (s *Service) List(ctx context.Context, userID string) ([]model.GitCredential, error) {
	var credentials []model.GitCredential
	if err := VisibleCredentials(s.db.WithContext(ctx), userID).Omit("SecretCiphertext").
		Order("name ASC, project_id ASC, uuid ASC").Find(&credentials).Error; err != nil {
		slog.ErrorContext(ctx, "查询 Git 令牌列表失败", "operation", "credential_list", "user_id", userID, "err", err)
		return nil, fmt.Errorf("查询 Git 令牌失败: %w", err)
	}
	return credentials, nil
}

func (s *Service) FindOwned(ctx context.Context, userID, id string) (*model.GitCredential, error) {
	var credential model.GitCredential
	if err := VisibleCredentials(s.db.WithContext(ctx), userID).First(&credential, "uuid = ?", id).Error; err != nil {
		slog.WarnContext(ctx, "查询 Git 令牌失败", "operation", "credential_find", "user_id", userID, "credential_id", id, "err", err)
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrCredentialNotFound
		}
		return nil, fmt.Errorf("查询 Git 令牌失败: %w", err)
	}
	return &credential, nil
}

func (s *Service) Create(ctx context.Context, userID string, input Input) (item *model.GitCredential, err error) {
	defer func() { s.logMutationError(ctx, "credential_create", userID, "", err) }()
	input, plaintext, err := normalizeInput(input, true)
	if err != nil {
		return nil, err
	}
	scope, _ := database.DepartmentScopeFromContext(ctx)
	if userID == "" || scope.UserID != "" && scope.UserID != userID {
		return nil, ErrInvalidCredential
	}
	projectID := ""
	if input.Scope == model.GitCredentialProject {
		projectID = scope.ProjectID
		if projectID == "" {
			return nil, ErrInvalidCredential
		}
	}
	id := uuid.NewString()
	ciphertext, err := s.secrets.Encrypt(plaintext, credentialAAD(id))
	if err != nil {
		return nil, fmt.Errorf("加密 Git 令牌失败: %w", err)
	}
	now := time.Now().UTC()
	credential := &model.GitCredential{
		ID: id, UserID: userID, ProjectID: projectID, Name: input.Name, Provider: input.Provider,
		AuthType: input.AuthType, Username: input.Username, SecretCiphertext: ciphertext,
		SecretHint: secretHint(plaintext), CreatedAt: now, UpdatedAt: now,
	}
	if err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := lockCredentialOwner(tx, userID, projectID); err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrCredentialNotFound
			}
			return err
		}
		return tx.Create(credential).Error
	}); err != nil {
		if errors.Is(err, gorm.ErrDuplicatedKey) {
			return nil, ErrCredentialExists
		}
		return nil, fmt.Errorf("创建 Git 令牌失败: %w", err)
	}
	return credential, nil
}

// 项目可能属于其他部门，用户与项目按已核验的准确 UUID 锁定。先锁项目再锁用户，
// 避免与删除项目或移除成员并发时留下失效引用。
func lockCredentialOwner(tx *gorm.DB, userID, projectID string) error {
	ctx := database.WithDepartmentScope(tx.Statement.Context, database.DepartmentScope{UserID: userID, AllDepartments: true})
	locked := tx.WithContext(ctx)
	if projectID != "" {
		if err := locked.Model(&model.Project{}).Where("uuid = ?", projectID).
			UpdateColumn("updated_at", gorm.Expr("updated_at")).Error; err != nil {
			return err
		}
	}
	actor, err := database.LockUser(locked, userID)
	if err != nil {
		return err
	}
	if !actor.IsActive {
		return ErrCredentialNotFound
	}
	if projectID == "" {
		return nil
	}
	query := locked.Clauses(clause.Locking{Strength: "UPDATE"}).Select("uuid").
		Where("uuid = ? AND is_active = ?", projectID, true)
	if !actor.IsSuperuser {
		members := database.EffectiveProjectMembers(locked).Select("project_id").
			Where("project_id = ? AND user_id = ?", projectID, userID)
		query = query.Where("uuid IN (?)", members)
	}
	return query.Take(&model.Project{}).Error
}

func (s *Service) Update(ctx context.Context, userID, id string, input Input) (item *model.GitCredential, err error) {
	defer func() { s.logMutationError(ctx, "credential_update", userID, id, err) }()
	input, plaintext, err := normalizeInput(input, false)
	if err != nil {
		return nil, err
	}
	if err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := LockReferences(VisibleCredentials(tx, userID), []string{id}); err != nil {
			return err
		}
		var existing model.GitCredential
		if err := VisibleCredentials(tx, userID).Clauses(clause.Locking{Strength: "UPDATE"}).First(&existing, "uuid = ?", id).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrCredentialNotFound
			}
			return fmt.Errorf("查询待修改 Git 令牌失败: %w", err)
		}
		if input.Scope != "" && input.Scope != existing.Scope() {
			return ErrInvalidCredential
		}
		if input.Provider != existing.Provider || input.AuthType != existing.AuthType {
			used, err := ReferencesInUse(tx, []string{id}, "")
			if err != nil {
				return err
			}
			if used {
				return ErrCredentialInUse
			}
		}
		ciphertext, hint := existing.SecretCiphertext, existing.SecretHint
		if input.Secret != nil {
			var err error
			ciphertext, err = s.secrets.Encrypt(plaintext, credentialAAD(id))
			if err != nil {
				return fmt.Errorf("加密 Git 令牌失败: %w", err)
			}
			hint = secretHint(plaintext)
		} else if input.AuthType != existing.AuthType {
			return ErrInvalidCredential
		}
		now := time.Now().UTC()
		if err := tx.Model(&existing).Updates(map[string]any{
			"name": input.Name, "provider": input.Provider, "auth_type": input.AuthType,
			"username": input.Username, "secret_ciphertext": ciphertext, "secret_hint": hint, "updated_at": now,
		}).Error; err != nil {
			return err
		}
		existing.Name, existing.Provider, existing.AuthType, existing.Username = input.Name, input.Provider, input.AuthType, input.Username
		existing.SecretCiphertext, existing.SecretHint, existing.UpdatedAt = ciphertext, hint, now
		item = &existing
		return nil
	}); err != nil {
		if errors.Is(err, gorm.ErrDuplicatedKey) {
			return nil, ErrCredentialExists
		}
		return nil, fmt.Errorf("更新 Git 令牌失败: %w", err)
	}
	return item, nil
}

func (s *Service) Delete(ctx context.Context, userID, id string) (err error) {
	defer func() { s.logMutationError(ctx, "credential_delete", userID, id, err) }()
	return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := LockReferences(VisibleCredentials(tx, userID), []string{id}); err != nil {
			return err
		}
		var credential model.GitCredential
		if err := VisibleCredentials(tx, userID).Clauses(clause.Locking{Strength: "UPDATE"}).First(&credential, "uuid = ?", id).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrCredentialNotFound
			}
			return fmt.Errorf("查询待删除 Git 令牌失败: %w", err)
		}
		used, err := ReferencesInUse(tx, []string{id}, "")
		if err != nil {
			return err
		}
		if used {
			return ErrCredentialInUse
		}
		if err := tx.Delete(&credential).Error; err != nil {
			return fmt.Errorf("删除 Git 令牌失败: %w", err)
		}
		return nil
	})
}

func (s *Service) logMutationError(ctx context.Context, operation, userID, credentialID string, err error) {
	if err != nil {
		scope, _ := database.DepartmentScopeFromContext(ctx)
		slog.WarnContext(ctx, "Git 令牌变更失败", "operation", operation, "user_id", userID, "project_id", scope.ProjectID, "credential_id", credentialID, "err", err)
	}
}

func (s *Service) RevealOwned(ctx context.Context, userID, id string) (string, error) {
	credential, err := s.FindOwned(ctx, userID, id)
	if err != nil {
		return "", err
	}
	return s.decrypt(credential)
}

func (s *Service) decrypt(credential *model.GitCredential) (string, error) {
	plaintext, err := s.secrets.Decrypt(credential.SecretCiphertext, credentialAAD(credential.ID))
	if err != nil {
		return "", fmt.Errorf("解密 Git 令牌失败: %w", err)
	}
	return plaintext, nil
}

func normalizeInput(input Input, requireSecret bool) (Input, string, error) {
	input.Name = strings.TrimSpace(input.Name)
	input.Username = strings.TrimSpace(input.Username)
	if (input.Scope != "" && input.Scope != model.GitCredentialPersonal && input.Scope != model.GitCredentialProject) ||
		!credentialNamePattern.MatchString(input.Name) || utf8.RuneCountInString(input.Username) > 255 ||
		!validProvider(input.Provider) || (input.AuthType != model.GitAuthToken && input.AuthType != model.GitAuthSSHKey) {
		return Input{}, "", ErrInvalidCredential
	}
	if requireSecret && input.Secret == nil {
		return Input{}, "", ErrInvalidCredential
	}
	plaintext := ""
	if input.Secret != nil {
		plaintext = strings.TrimSpace(*input.Secret)
		if len(plaintext) < 8 || len(plaintext) > 64*1024 ||
			(input.AuthType == model.GitAuthSSHKey && !strings.Contains(plaintext, "PRIVATE KEY")) {
			return Input{}, "", ErrInvalidCredential
		}
	}
	return input, plaintext, nil
}

func validProvider(provider model.GitProvider) bool {
	switch provider {
	case model.GitProviderGeneric, model.GitProviderGitHub, model.GitProviderGitLab, model.GitProviderGitea, model.GitProviderGitee:
		return true
	default:
		return false
	}
}

func secretHint(value string) string {
	runes := []rune(value)
	if len(runes) <= 4 {
		return "••••"
	}
	return "••••" + string(runes[len(runes)-4:])
}

func credentialAAD(id string) []byte { return []byte("git_credential:" + id + ":secret") }
