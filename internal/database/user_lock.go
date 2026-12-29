package database

import (
	"log/slog"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"edo/internal/model"
)

// LockUser 必须在调用方事务内使用，与用户删除、调部门及新增个人凭据共享写锁。
func LockUser(tx *gorm.DB, userID string) (*model.User, error) {
	var user model.User
	if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&user, "uuid = ?", userID).Error; err != nil {
		slog.WarnContext(tx.Statement.Context, "锁定用户失败", "operation", "user_reference_lock", "user_id", userID, "err", err)
		return nil, err
	}
	return &user, nil
}
