package database

import (
	"edo/internal/model"
	"gorm.io/gorm"
)

// MigrateInfrastructureAuthorization 仅建立授权表，缺少记录的旧项目继续继承部门范围。
// 不生成隐式 grant，不改动主机、集群、运行快照或个人凭据。
func MigrateInfrastructureAuthorization(db *gorm.DB) error {
	return db.AutoMigrate(&model.ProjectInfrastructureAuthorization{}, &model.ProjectInfrastructureHostGrant{}, &model.ProjectInfrastructureClusterGrant{})
}
