package credential

import (
	"context"
	"errors"
	"fmt"
	"log/slog"

	"gorm.io/gorm"

	"edo/internal/database"
	"edo/internal/model"
)

var ErrApplicationCredentialScope = errors.New("仓库令牌不适用于当前用户或应用，请改用同项目的项目令牌或由令牌所有者创建应用")

type applicationKey struct{}

type applicationIdentity struct {
	id, project, creator string
}

// WithApplication 只接受业务层已核实的应用，不能使用触发人、流水线创建人或请求中的项目代替。
func WithApplication(ctx context.Context, app *model.Application) context.Context {
	var identity applicationIdentity
	if app != nil {
		identity = applicationIdentity{app.ID, app.ProjectID, app.CreatedBy}
	}
	return context.WithValue(ctx, applicationKey{}, identity)
}

// WithApplicationID 用于只有应用标识的后台任务，在真正使用令牌时核实归属。
func WithApplicationID(ctx context.Context, id string) context.Context {
	return context.WithValue(ctx, applicationKey{}, applicationIdentity{id: id})
}

func allowsApplication(c *model.GitCredential, projectID, creatorID string) bool {
	if c.ProjectID != "" {
		return c.ProjectID == projectID
	}
	return creatorID != "" && c.UserID == creatorID
}

// ValidateApplicationRepository 复用已锁定的仓库，批量验证 Git 和平台 API 的引用，不读取密钥。
func ValidateApplicationRepository(tx *gorm.DB, repo *model.GitRepository, projectID, creatorID string) (err error) {
	if repo == nil {
		slog.WarnContext(tx.Statement.Context, "应用未指定代码仓库", "operation", "application_credential_reference", "project_id", projectID, "err", ErrApplicationCredentialScope)
		return ErrApplicationCredentialScope
	}
	ids := make([]string, 0, 2)
	for _, ref := range []*string{repo.CredentialID, repo.APICredentialID} {
		if ref != nil && *ref != "" && (len(ids) == 0 || ids[0] != *ref) {
			ids = append(ids, *ref)
		}
	}
	if len(ids) == 0 {
		return nil
	}
	defer func() {
		if err != nil {
			slog.WarnContext(tx.Statement.Context, "应用仓库令牌范围核验失败", "operation", "application_credential_reference", "repository_id", repo.ID, "project_id", projectID, "err", err)
		}
	}()
	if repo.ProjectID != projectID {
		return ErrApplicationCredentialScope
	}
	var refs []model.GitCredential
	if err := tx.Select("uuid", "project_id", "user_id").Where("uuid IN ?", ids).Find(&refs).Error; err != nil {
		return fmt.Errorf("读取应用仓库令牌范围失败: %w", err)
	}
	if len(refs) != len(ids) {
		return ErrApplicationCredentialScope
	}
	for i := range refs {
		if !allowsApplication(&refs[i], projectID, creatorID) {
			return ErrApplicationCredentialScope
		}
	}
	return nil
}

// ResolveForRepository 解密前按实际仓库、应用身份复核。没有应用上下文的交互操作只能使用本人的个人令牌或当前项目令牌。
func (s *Service) ResolveForRepository(ctx context.Context, repo *model.GitRepository, id string) (selected *model.GitCredential, plaintext string, err error) {
	defer func() {
		if err != nil {
			slog.WarnContext(ctx, "解析仓库令牌失败", "operation", "repository_credential_resolve", "repository_id", repo.ID, "credential_id", id, "err", err)
		}
	}()
	scope, _ := database.DepartmentScopeFromContext(ctx)
	app, application := ctx.Value(applicationKey{}).(applicationIdentity)
	if scope.ProjectID != "" && scope.ProjectID != repo.ProjectID {
		return nil, "", ErrApplicationCredentialScope
	}
	creator := scope.UserID
	if application {
		if app.id == "" {
			return nil, "", ErrApplicationCredentialScope
		}
		if app.project == "" || app.creator == "" {
			var record model.Application
			if err := s.db.WithContext(ctx).Select("uuid", "project_id", "created_by").Where("uuid = ?", app.id).Take(&record).Error; err != nil {
				if errors.Is(err, gorm.ErrRecordNotFound) {
					return nil, "", ErrApplicationCredentialScope
				}
				return nil, "", fmt.Errorf("读取应用令牌归属失败: %w", err)
			}
			app.project, app.creator = record.ProjectID, record.CreatedBy
		}
		if app.project != repo.ProjectID {
			return nil, "", ErrApplicationCredentialScope
		}
		creator = app.creator
	} else if creator == "" || scope.ProjectID == "" {
		return nil, "", ErrApplicationCredentialScope
	}
	var value model.GitCredential
	if err := s.db.WithContext(ctx).First(&value, "uuid = ?", id).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, "", ErrCredentialNotFound
		}
		return nil, "", fmt.Errorf("读取仓库令牌失败: %w", err)
	}
	if !allowsApplication(&value, repo.ProjectID, creator) {
		return nil, "", ErrApplicationCredentialScope
	}
	plaintext, err = s.decrypt(&value)
	if err != nil {
		return nil, "", err
	}
	return &value, plaintext, nil
}
