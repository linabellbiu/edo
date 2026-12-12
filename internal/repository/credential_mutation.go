package repository

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"edo/internal/credential"
	"edo/internal/database"
	"edo/internal/model"
)

func normalizedReferenceIDs(input normalizedInput) []string {
	ids := make([]string, 0, 2)
	for _, id := range []*string{input.credentialID, input.apiCredentialID} {
		if id != nil {
			ids = append(ids, *id)
		}
	}
	return ids
}

func lockRepositoryMutation(tx *gorm.DB, expected *model.GitRepository) error {
	// 无最终凭据的更新也先写后读，避免 SQLite 的读事务升级及 MySQL 旧快照。
	if err := tx.Model(&model.GitRepository{}).Where("uuid = ?", expected.ID).
		UpdateColumn("updated_at", gorm.Expr("updated_at")).Error; err != nil {
		return fmt.Errorf("锁定待修改代码仓库失败: %w", err)
	}
	var current model.GitRepository
	if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&current, "uuid = ?", expected.ID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return ErrRepositoryNotFound
		}
		return fmt.Errorf("读取当前代码仓库失败: %w", err)
	}
	if current.CloneURL != expected.CloneURL || current.Provider != expected.Provider || current.AuthType != expected.AuthType ||
		current.Username != expected.Username || current.CredentialCiphertext != expected.CredentialCiphertext ||
		current.AllowInsecureHTTP != expected.AllowInsecureHTTP ||
		referenceValue(current.CredentialID) != referenceValue(expected.CredentialID) || referenceValue(current.APICredentialID) != referenceValue(expected.APICredentialID) {
		return ErrRepositoryChanged
	}
	return nil
}

func validateLockedReferences(tx *gorm.DB, actorID string, existing *model.GitRepository, requested Input, normalized *normalizedInput) (err error) {
	defer func() {
		if err != nil {
			slog.WarnContext(tx.Statement.Context, "代码仓库凭据复核失败", "operation", "repository_reference_validate", "actor_user_id", actorID, "credential_ids", normalizedReferenceIDs(*normalized), "err", err)
		}
	}()
	scope, scoped := database.DepartmentScopeFromContext(tx.Statement.Context)
	projectID := scope.ProjectID
	if existing != nil {
		projectID = existing.ProjectID
	}
	owners := make(map[string]bool, 2)
	refs := make(map[string]*model.GitCredential, 2)
	read := func(id string) (*model.GitCredential, error) {
		if ref := refs[id]; ref != nil {
			return ref, nil
		}
		var value model.GitCredential
		if err := tx.Select("uuid", "user_id", "project_id", "provider", "auth_type", "username").
			Clauses(clause.Locking{Strength: "UPDATE"}).First(&value, "uuid = ?", id).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return nil, ErrInvalidCredential
			}
			return nil, fmt.Errorf("复核代码仓库凭据失败: %w", err)
		}
		refs[id] = &value
		if value.ProjectID != "" {
			if value.ProjectID != projectID || value.ProjectID != scope.ProjectID {
				return nil, ErrInvalidCredential
			}
			// 项目令牌独立于创建人的部门及在职状态。
			return &value, nil
		}
		if !owners[value.UserID] {
			var owner struct {
				ID                string `gorm:"column:uuid"`
				OwnerDepartmentID string
			}
			// 所有凭据写锁已取得；不反向锁用户，避免与删除/调部门的用户→凭据顺序冲突。
			if err := tx.Table("users").Select("uuid, department_id AS owner_department_id").Where("uuid = ?", value.UserID).Take(&owner).Error; err != nil {
				if errors.Is(err, gorm.ErrRecordNotFound) {
					return nil, ErrInvalidCredential
				}
				return nil, fmt.Errorf("复核代码仓库凭据所有者失败: %w", err)
			}
			if scoped && !scope.AllDepartments && (scope.DepartmentID == "" || owner.OwnerDepartmentID != scope.DepartmentID) {
				// 普通项目支持跨部门成员。默认项目仍要求当前部门匹配。
				if scope.DepartmentID == "" || projectID == "" || projectID == database.GlobalDefaultProjectID() {
					return nil, ErrInvalidCredential
				}
				var member bool
				memberships := database.EffectiveProjectMembers(tx).Select("project_id").Where("user_id = ? AND project_id = ?", value.UserID, projectID)
				if err := tx.Raw(`SELECT EXISTS (
					SELECT 1 FROM projects p WHERE p.uuid IN (?) AND p.department_id = ? AND p.is_active = ? AND p.is_default = ?
				)`, memberships, scope.DepartmentID, true, false).Scan(&member).Error; err != nil {
					return nil, fmt.Errorf("复核跨部门项目成员失败: %w", err)
				}
				if !member {
					return nil, ErrInvalidCredential
				}
			}
			owners[value.UserID] = true
		}
		return &value, nil
	}
	if normalized.credentialID != nil {
		value, err := read(*normalized.credentialID)
		if err != nil {
			return err
		}
		retained := existing != nil && requested.CredentialID == nil && requested.Credential == nil && referenceValue(existing.CredentialID) == value.ID
		if (!retained && value.ProjectID == "" && value.UserID != actorID) || value.AuthType != normalized.AuthType || !credentialProviderCompatible(value.Provider, normalized.Provider) {
			return ErrInvalidCredential
		}
		if !retained && strings.TrimSpace(requested.Username) == "" {
			normalized.Username = value.Username
		}
	}
	if normalized.apiCredentialID != nil {
		value, err := read(*normalized.apiCredentialID)
		if err != nil {
			return err
		}
		if (value.ProjectID == "" && value.UserID != actorID) || value.AuthType != model.GitAuthToken || value.Provider != normalized.Provider {
			return ErrInvalidCredential
		}
	}
	if existing != nil {
		// 应用先绑定仓库、后修改仓库令牌时，也要复核所有仍关联的应用。
		for id, ref := range refs {
			if ref.ProjectID != "" || id == referenceValue(existing.CredentialID) || id == referenceValue(existing.APICredentialID) {
				continue
			}
			var incompatible bool
			if err := tx.Raw(`SELECT EXISTS (
				SELECT 1 FROM applications a WHERE a.deleted_at IS NULL
				AND (a.project_id <> ? OR a.created_by <> ?)
				AND (a.repository_id = ? OR EXISTS (
					SELECT 1 FROM application_repositories ar WHERE ar.application_id = a.uuid AND ar.repository_id = ?
				))
			)`, projectID, ref.UserID, existing.ID, existing.ID).Scan(&incompatible).Error; err != nil {
				return fmt.Errorf("核对代码仓库关联应用失败: %w", err)
			}
			if incompatible {
				return credential.ErrApplicationCredentialScope
			}
		}
	}
	return nil
}

func referenceValue(id *string) string {
	if id == nil {
		return ""
	}
	return *id
}

func logRepositoryMutationError(ctx context.Context, operation, actorID, repositoryID string, err error) {
	if err != nil {
		slog.WarnContext(ctx, "代码仓库变更失败", "operation", operation, "actor_user_id", actorID, "repository_id", repositoryID, "err", err)
	}
}
