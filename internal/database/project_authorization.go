package database

import (
	"edo/internal/model"
	"gorm.io/gorm"
)

// 只新增空表，不复制或改写旧项目、成员和全局授权。
func migrateIndependentProjectAuthorization(tx *gorm.DB) error {
	return tx.AutoMigrate(&model.ProjectAuthorization{}, &model.ProjectMemberRole{}, &model.ProjectMemberPermission{})
}
