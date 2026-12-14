package configuration

import (
	"context"
	"errors"

	"gorm.io/gorm"

	"edo/internal/model"
)

// 点号使该内部命名空间无法通过通用配置入口创建或解析。注册凭据只存摘要。
const agentNamespace = "edo.build-agents"

func (s *Service) BuildAgentConfig(ctx context.Context) (string, int, error) {
	var row model.Configuration
	err := s.db.WithContext(ctx).Where(map[string]any{"namespace": agentNamespace, "environment": model.EnvironmentGlobal, "key": "SETTINGS"}).First(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return "", 0, nil
	}
	if err != nil {
		return "", 0, err
	}
	if !row.IsActive || row.IsSecret || row.Value == "" {
		return "", 0, ErrInvalidConfiguration
	}
	return row.Value, row.Version, nil
}

func (s *Service) SaveBuildAgentConfig(ctx context.Context, actor, value string, version int) (int, error) {
	row, err := s.updateJSONSettings(ctx, actor, agentNamespace, "SETTINGS", value, version)
	return row.Version, err
}
