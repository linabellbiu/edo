package database

import (
	"context"
	"fmt"
	"maps"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// ProjectResourceVisibility 限定普通业务入口可读取和选择的项目根资源，不改变实际归属。
// 准确应用已授权后的依赖读取可明确清除标记；目录项不能直接使用客户端表名或类型。
type ProjectResourceVisibility struct {
	ProjectID string
	Kind      string
	Table     string
	Tables    map[string]string
}

type projectResourceVisibilityKey struct{}

func WithProjectResourceVisibility(ctx context.Context, visibility ProjectResourceVisibility) context.Context {
	visibility.Tables = maps.Clone(visibility.Tables)
	return context.WithValue(ctx, projectResourceVisibilityKey{}, visibility)
}

func ProjectResourceVisibilityFromContext(ctx context.Context) (ProjectResourceVisibility, bool) {
	if ctx == nil {
		return ProjectResourceVisibility{}, false
	}
	visibility, exists := projectResourceVisibility(ctx)
	visibility.Tables = maps.Clone(visibility.Tables)
	return visibility, exists
}

func projectResourceVisibility(ctx context.Context) (ProjectResourceVisibility, bool) {
	if ctx == nil {
		return ProjectResourceVisibility{}, false
	}
	visibility, exists := ctx.Value(projectResourceVisibilityKey{}).(ProjectResourceVisibility)
	return visibility, exists && visibility.ProjectID != "" && (visibility.Kind != "" && visibility.Table != "" || len(visibility.Tables) > 0)
}

// WithoutProjectResourceVisibility 用于已独立鉴权的依赖读取或执行，不能作为授权依据。
func WithoutProjectResourceVisibility(ctx context.Context) context.Context {
	return context.WithValue(ctx, projectResourceVisibilityKey{}, ProjectResourceVisibility{})
}

func registerProjectResourceVisibility(db *gorm.DB) error {
	filter := func(tx *gorm.DB) {
		if tx.Statement == nil || tx.Statement.Schema == nil {
			return
		}
		visibility, enabled := projectResourceVisibility(tx.Statement.Context)
		identity := tx.Statement.Schema.LookUpField("ID")
		if !enabled || identity == nil || identity.DBName != "uuid" {
			return
		}
		kind := visibility.Kind
		if tx.Statement.Schema.Table != visibility.Table {
			kind = visibility.Tables[tx.Statement.Schema.Table]
		}
		if kind == "" {
			return
		}
		// 使用当前表标识构造关联列，保留 GORM 对别名和数据库方言的引用处理。
		tx.Statement.AddClause(clause.Where{Exprs: []clause.Expression{clause.Expr{
			SQL: "NOT EXISTS (SELECT 1 FROM project_resource_exclusions AS edo_resource_exclusion " +
				"WHERE edo_resource_exclusion.project_id = ? AND edo_resource_exclusion.resource_kind = ? " +
				"AND edo_resource_exclusion.is_removed = ? AND edo_resource_exclusion.resource_id = ?)",
			Vars: []any{visibility.ProjectID, kind, true, clause.Column{Table: clause.CurrentTable, Name: "uuid"}},
		}}})
	}
	if err := db.Callback().Query().Before("gorm:query").Register("edo:project_resource_visibility", filter); err != nil {
		return fmt.Errorf("注册项目资源展示范围失败: %w", err)
	}
	return nil
}
