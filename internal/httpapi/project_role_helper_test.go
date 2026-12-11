package httpapi

import (
	"context"

	"edo/internal/access"
	"edo/internal/database"
	"edo/internal/model"
)

func grantProjectRole(ctx context.Context, service *access.Service, actor *model.User, projectID, userID, roleID string) error {
	if roleID == "" {
		return service.RemoveProjectMember(ctx, actor, projectID, userID)
	}
	roles, err := service.UserRoleIDs(ctx, userID)
	if err != nil {
		return err
	}
	has := false
	for _, id := range roles {
		if id == roleID {
			has = true
			break
		}
	}
	// 角色与项目互不绑定：先让用户持有全局角色，再单独授予项目访问范围。
	// 需要"只保留某角色"的用例请直接调用 SetUserRoles，本函数只负责追加。
	if !has {
		roles = append(roles, roleID)
		if err := service.SetUserRoles(ctx, userID, roles); err != nil {
			return err
		}
	}
	if projectID == database.GlobalDefaultProjectID() {
		return nil
	}
	return service.AddProjectMember(ctx, actor, projectID, userID)
}
