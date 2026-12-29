package assistant

import (
	"context"
	"errors"
	"net/url"
	"slices"
	"strings"
	"time"

	"edo/internal/access"
	"edo/internal/audit"
	"edo/internal/model"
	"github.com/cloudwego/eino/schema"
	"github.com/google/uuid"
	"gorm.io/gorm"
)

func newID() string { return uuid.NewString() }

func defaultSettings() model.AssistantSettings {
	return model.AssistantSettings{ID: settingsID, Enabled: false, BaseURL: "https://api.openai.com/v1", MaxSteps: 12, TimeoutSeconds: 90}
}

func (s *Service) settings(ctx context.Context) (model.AssistantSettings, error) {
	row := defaultSettings()
	err := s.deps.Database.WithContext(ctx).First(&row, "uuid = ?", settingsID).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return defaultSettings(), nil
	}
	if err != nil {
		return row, s.failure(ctx, "assistant_settings_read", err, ErrStorage)
	}
	return row, nil
}

func settingsView(row model.AssistantSettings) SettingsView {
	return SettingsView{Enabled: row.Enabled, BaseURL: row.BaseURL, Model: row.Model, HasAPIKey: row.APIKeyCiphertext != "", Version: row.Version, MaxSteps: row.MaxSteps, TimeoutSeconds: row.TimeoutSeconds}
}

func (s *Service) Settings(ctx context.Context) (SettingsView, error) {
	row, err := s.settings(ctx)
	return settingsView(row), err
}

const RevealAPIKeyAction = "assistant.settings.api_key.reveal"

// RevealAPIKey 独立于设置读写和助手工具，仅向当前仍有三项权限的操作者提供已核对版本的密钥。
func (s *Service) RevealAPIKey(ctx context.Context, actor *model.User, expectedVersion uint64) (string, error) {
	if actor == nil || s.deps.Access == nil {
		return "", s.failure(ctx, "assistant_key_actor", ErrForbidden, ErrForbidden)
	}
	// 在同一快照复核身份、角色和个人拒绝，避免分次鉴权拼出从未同时拥有的权限。
	permissions, err := s.deps.Access.CurrentUserPermissions(ctx, actor)
	if err != nil {
		return "", s.failure(ctx, "assistant_key_permissions", err, ErrForbidden, "actor_id", actor.ID)
	}
	if !slices.Contains(permissions, "*") {
		for _, code := range []string{access.PermissionConfigRead, access.PermissionConfigUpdate, access.PermissionAssistantAPIKeyRead} {
			if !slices.Contains(permissions, code) {
				return "", s.failure(ctx, "assistant_key_permission", ErrForbidden, ErrForbidden, "actor_id", actor.ID, "permission", code)
			}
		}
	}
	row, err := s.settings(ctx)
	if err != nil {
		return "", err
	}
	if row.Version != expectedVersion {
		return "", s.failure(ctx, "assistant_key_version", ErrConflict, ErrConflict, "actor_id", actor.ID, "expected_version", expectedVersion)
	}
	if row.APIKeyCiphertext == "" {
		return "", s.failure(ctx, "assistant_key_missing", ErrUnavailable, ErrUnavailable, "actor_id", actor.ID)
	}
	key, err := s.deps.Secrets.Decrypt(row.APIKeyCiphertext, []byte("assistant:global:api_key"))
	if err != nil {
		return "", s.failure(ctx, "assistant_key_reveal", err, ErrUnavailable, "actor_id", actor.ID)
	}
	if err := s.audit(ctx, actor.ID, RevealAPIKeyAction, settingsID, model.AuditSucceeded, map[string]any{"version": row.Version}); err != nil {
		return "", err
	}
	return key, nil
}

func (s *Service) Status(ctx context.Context) (StatusView, error) {
	row, err := s.settings(ctx)
	if err != nil {
		return StatusView{}, err
	}
	view := StatusView{Enabled: row.Enabled, Configured: row.APIKeyCiphertext != "" && row.Model != "" && row.BaseURL != "" && s.deps.Secrets.Available()}
	if !row.Enabled {
		view.Reason = ErrDisabled.Error()
	} else if !view.Configured {
		view.Reason = ErrUnavailable.Error()
	}
	return view, nil
}

func normalizeSettings(input SettingsInput) (SettingsInput, error) {
	input.BaseURL, input.Model, input.APIKey = strings.TrimSpace(input.BaseURL), strings.TrimSpace(input.Model), strings.TrimSpace(input.APIKey)
	if input.BaseURL == "" {
		input.BaseURL = defaultSettings().BaseURL
	}
	u, err := url.Parse(input.BaseURL)
	if err != nil || u.Hostname() == "" || (u.Scheme != "https" && u.Scheme != "http") || u.User != nil || u.RawQuery != "" || u.Fragment != "" || len(input.BaseURL) > 1024 || len(input.Model) > 128 || strings.ContainsAny(input.Model, "\r\n") || len(input.APIKey) > 8192 || strings.ContainsAny(input.APIKey, "\r\n") || (input.ClearAPIKey && input.APIKey != "") {
		return input, ErrInvalidInput
	}
	input.BaseURL = strings.TrimRight(input.BaseURL, "/")
	if input.MaxSteps == 0 {
		input.MaxSteps = 12
	}
	if input.TimeoutSeconds == 0 {
		input.TimeoutSeconds = 90
	}
	if input.MaxSteps < 1 || input.MaxSteps > 20 || input.TimeoutSeconds < 10 || input.TimeoutSeconds > 180 || (input.Enabled && input.Model == "") {
		return input, ErrInvalidInput
	}
	return input, nil
}

func (s *Service) configuredInput(ctx context.Context, input SettingsInput) (model.AssistantSettings, string, error) {
	row, err := s.settings(ctx)
	if err != nil {
		return row, "", err
	}
	if strings.TrimSpace(input.BaseURL) == "" {
		input.BaseURL = row.BaseURL
	}
	input, err = normalizeSettings(input)
	if err != nil {
		return model.AssistantSettings{}, "", s.failure(ctx, "assistant_settings_validate", err, err)
	}
	if row.APIKeyCiphertext != "" && strings.TrimRight(row.BaseURL, "/") != input.BaseURL && input.APIKey == "" && !input.ClearAPIKey {
		return row, "", s.failure(ctx, "assistant_key_destination", ErrAPIKeyRebindRequired, ErrAPIKeyRebindRequired)
	}
	row.Enabled, row.BaseURL, row.Model, row.MaxSteps, row.TimeoutSeconds = input.Enabled, input.BaseURL, input.Model, input.MaxSteps, input.TimeoutSeconds
	key := input.APIKey
	if input.ClearAPIKey {
		row.APIKeyCiphertext = ""
	} else if key != "" {
		row.APIKeyCiphertext, err = s.deps.Secrets.Encrypt(key, []byte("assistant:global:api_key"))
		if err != nil {
			return row, "", s.failure(ctx, "assistant_key_encrypt", err, ErrUnavailable)
		}
	}
	if key == "" && row.APIKeyCiphertext != "" {
		key, err = s.deps.Secrets.Decrypt(row.APIKeyCiphertext, []byte("assistant:global:api_key"))
		if err != nil {
			return row, "", s.failure(ctx, "assistant_key_decrypt", err, ErrUnavailable)
		}
	}
	return row, key, nil
}

func (s *Service) SaveSettings(ctx context.Context, actorID string, input SettingsInput) (SettingsView, error) {
	var actor model.User
	if err := s.deps.Database.WithContext(ctx).First(&actor, "uuid = ? AND is_active = ?", actorID, true).Error; err != nil {
		return SettingsView{}, s.failure(ctx, "assistant_settings_actor", err, ErrForbidden)
	}
	if s.deps.Access == nil {
		return SettingsView{}, s.failure(ctx, "assistant_settings_permission", ErrForbidden, ErrForbidden)
	}
	allowed, err := s.deps.Access.HasPermission(ctx, &actor, "config.update")
	if err != nil || !allowed {
		return SettingsView{}, s.failure(ctx, "assistant_settings_permission", err, ErrForbidden)
	}
	row, _, err := s.configuredInput(ctx, input)
	if err != nil {
		return SettingsView{}, err
	}
	if row.Version != input.ExpectedVersion {
		return SettingsView{}, s.failure(ctx, "assistant_settings_version", ErrConflict, ErrConflict)
	}
	row.Version, row.UpdatedBy, row.UpdatedAt = row.Version+1, actorID, time.Now().UTC()
	err = s.deps.Database.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if input.ExpectedVersion == 0 {
			if err := tx.Create(&row).Error; err != nil {
				return s.failure(ctx, "assistant_settings_create", err, ErrConflict)
			}
		} else {
			result := tx.Model(&model.AssistantSettings{}).Where("uuid = ? AND version = ?", settingsID, input.ExpectedVersion).Select("*").Updates(&row)
			if result.Error != nil {
				return s.failure(ctx, "assistant_settings_save", result.Error, ErrStorage)
			}
			if result.RowsAffected != 1 {
				return s.failure(ctx, "assistant_settings_save", ErrConflict, ErrConflict)
			}
		}
		clone := *s
		clone.deps.Audits = audit.NewService(tx)
		return clone.audit(ctx, actorID, "assistant.settings.update", settingsID, model.AuditSucceeded, map[string]any{"enabled": row.Enabled, "has_api_key": row.APIKeyCiphertext != ""})
	})
	if err != nil {
		if errors.Is(err, ErrConflict) || errors.Is(err, ErrStorage) {
			return SettingsView{}, err
		}
		return SettingsView{}, s.failure(ctx, "assistant_settings_transaction", err, ErrStorage)
	}
	return settingsView(row), nil
}

func (s *Service) TestSettings(ctx context.Context, input SettingsInput) (TestResult, error) {
	row, key, err := s.configuredInput(ctx, input)
	if err != nil {
		return TestResult{}, err
	}
	if key == "" || row.Model == "" {
		return TestResult{}, s.failure(ctx, "assistant_model_test", ErrUnavailable, ErrUnavailable)
	}
	ctx, cancel := context.WithTimeout(ctx, time.Duration(row.TimeoutSeconds)*time.Second)
	defer cancel()
	provider, err := s.newModel(ctx, row, key)
	if err == nil {
		_, err = provider.Generate(ctx, []*schema.Message{schema.UserMessage("请仅回复：连接正常")})
	}
	if err != nil {
		return TestResult{}, s.modelFailure(ctx, "assistant_model_test", err, key)
	}
	return TestResult{Success: true, Message: "模型连接正常", Model: row.Model}, nil
}
