package pipeline

import (
	"context"
	"errors"
	"strings"
	"time"

	"edo/internal/database"
	"edo/internal/model"
	"gorm.io/gorm"
)

var (
	ErrRegistryNotFound           = errors.New("镜像仓库不存在或未关联到当前项目")
	ErrRegistryChanged            = errors.New("镜像仓库已更新，请刷新后重新编辑")
	ErrRegistryCredentialRequired = errors.New("更换仓库地址、类型或用户名后，请重新填写密码或 Token")
)

// 仓库版本按 MySQL 的毫秒精度写入。同一毫秒内连续保存也必须使旧版本失效。
func nextRegistryVersion(previous time.Time) time.Time {
	now := time.Now().UTC().Truncate(time.Millisecond)
	if now.After(previous) {
		return now
	}
	return previous.UTC().Truncate(time.Millisecond).Add(time.Millisecond)
}

// 测试和保存共用同一份项目、版本及凭据校验，防止将已有凭据转发到新地址。
func (s *Service) registryForEdit(ctx context.Context, id string, expected time.Time, input *RegistryInput, testing bool) (*model.ImageRegistry, error) {
	scope, ok := database.DepartmentScopeFromContext(ctx)
	if !ok || scope.ProjectID == "" || id == "" {
		return nil, ErrRegistryNotFound
	}
	var current model.ImageRegistry
	err := s.db.WithContext(ctx).Where("uuid = ? AND project_id = ?", id, scope.ProjectID).First(&current).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, ErrRegistryNotFound
	}
	if err != nil {
		return nil, err
	}
	if expected.IsZero() || !current.UpdatedAt.Equal(expected) {
		return nil, ErrRegistryChanged
	}
	if current.CredentialCiphertext == "" || (input.Credential != nil && *input.Credential != "") {
		return &current, nil
	}
	if current.Endpoint != input.Endpoint || current.Provider != input.Provider || current.Username != input.Username {
		return nil, ErrRegistryCredentialRequired
	}
	// 密文绑定仓库名称。仅登录测试和改名需要读取旧凭据，其他修改直接保留原密文。
	if testing || current.Name != input.Name {
		auth, err := s.registryAuth(current)
		if err != nil {
			return nil, err
		}
		input.Credential = &auth.Credential
	}
	return &current, nil
}

func (s *Service) UpdateRegistry(ctx context.Context, id string, expected time.Time, input RegistryInput) (*model.ImageRegistry, error) {
	input, parsed, err := normalizeRegistryInput(input)
	if err != nil {
		return nil, err
	}
	input.Endpoint = strings.TrimSuffix(parsed.String(), "/")
	current, err := s.registryForEdit(ctx, id, expected, &input, false)
	if err != nil {
		return nil, err
	}
	updates := map[string]any{
		"name": input.Name, "provider": input.Provider, "endpoint": input.Endpoint,
		"namespace": input.Namespace, "username": input.Username, "allow_insecure_http": input.AllowInsecureHTTP,
		"updated_at": nextRegistryVersion(current.UpdatedAt),
	}
	if input.Credential != nil && *input.Credential != "" {
		ciphertext, err := s.encryptRegistryCredential(input)
		if err != nil {
			return nil, err
		}
		updates["credential_ciphertext"] = ciphertext
	}
	result := s.db.WithContext(ctx).Model(current).
		Where("uuid = ? AND project_id = ? AND updated_at = ?", id, current.ProjectID, current.UpdatedAt).
		Updates(updates)
	if errors.Is(result.Error, gorm.ErrDuplicatedKey) {
		return nil, ErrRegistryExists
	}
	if result.Error != nil {
		return nil, result.Error
	}
	if result.RowsAffected != 1 {
		return nil, ErrRegistryChanged
	}
	return current, nil
}

func (s *Service) TestRegistryEdit(ctx context.Context, id string, expected time.Time, input RegistryInput) error {
	input, parsed, err := normalizeRegistryInput(input)
	if err != nil {
		return err
	}
	input.Endpoint = strings.TrimSuffix(parsed.String(), "/")
	if _, err := s.registryForEdit(ctx, id, expected, &input, true); err != nil {
		return err
	}
	return testRegistryLogin(ctx, input, parsed)
}
