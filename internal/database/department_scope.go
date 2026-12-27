package database

import (
	"context"
	"errors"
	"fmt"
	"reflect"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// DefaultDepartmentID 是旧数据迁移和首次安装使用的确定性默认部门。
// 使用固定值可以让 PostgreSQL 和 MySQL得到一致结果。
const DefaultDepartmentID = "00000000-0000-0000-0000-000000000001"

var ErrDepartmentScopeRequired = errors.New("当前账户尚未分配部门")

type DepartmentScope struct {
	ProjectID      string
	UserID         string
	DepartmentID   string
	AllDepartments bool
}

type departmentScopeContextKey struct{}

// WithDepartmentScope 把已经通过身份校验的数据范围写入请求上下文。
// 只有超级管理员可以使用 AllDepartments；普通请求缺少 DepartmentID 时按无数据处理。
func WithDepartmentScope(ctx context.Context, scope DepartmentScope) context.Context {
	return context.WithValue(ctx, departmentScopeContextKey{}, scope)
}

func DepartmentScopeFromContext(ctx context.Context) (DepartmentScope, bool) {
	if ctx == nil {
		return DepartmentScope{}, false
	}
	scope, ok := ctx.Value(departmentScopeContextKey{}).(DepartmentScope)
	return scope, ok
}

type deploymentInfrastructureKey struct{}

// WithDeploymentInfrastructure 仅在部署读取中放行项目显式添加的主机及其端点，主机组仍限定在当前部门。
// 集群沿用独立的管理员校验，不影响业务表、写操作或后续切换的身份。
func WithDeploymentInfrastructure(ctx context.Context) context.Context {
	scope, ok := DepartmentScopeFromContext(ctx)
	if !ok || scope.UserID == "" || scope.ProjectID == "" || scope.DepartmentID == "" {
		return ctx
	}
	return context.WithValue(ctx, deploymentInfrastructureKey{}, scope)
}

// 单独添加一台主机不开放其所在部门。项目或主机调部门、停用或撤销授权后，旧授权立即失效。
func deploymentHostScope(scope DepartmentScope, table string) clause.Expression {
	department := clause.Column{Table: clause.CurrentTable, Name: "department_id"}
	local := clause.Eq{Column: department, Value: scope.DepartmentID}
	if table == "environments" || scope.ProjectID == GlobalDefaultProjectID() {
		return local
	}
	key := "uuid"
	if table == "docker_endpoints" {
		key = "host_id"
	}
	return clause.Or(local, clause.Expr{
		SQL: `EXISTS (SELECT 1 FROM project_infrastructure_host_grants g
			JOIN project_infrastructure_authorizations a ON a.project_id = g.project_id
			JOIN projects p ON p.uuid = g.project_id AND p.department_id = g.target_department_id AND p.is_active = ?
			JOIN departments d ON d.uuid = g.source_department_id AND d.is_active = ?
			JOIN hosts h ON h.uuid = g.host_id AND h.department_id = g.source_department_id AND h.is_active = ?
			WHERE g.project_id = ? AND g.target_department_id = ? AND g.source_department_id = ? AND g.host_id = ?)`,
		Vars: []any{true, true, true, scope.ProjectID, scope.DepartmentID, department, clause.Column{Table: clause.CurrentTable, Name: key}},
	})
}

func registerDepartmentScope(db *gorm.DB) error {
	filter := func(tx *gorm.DB) {
		if tx.Statement == nil || tx.Statement.Schema == nil {
			return
		}
		if tx.Statement.Schema.LookUpField("DepartmentID") == nil {
			return
		}
		scope, scoped := DepartmentScopeFromContext(tx.Statement.Context)
		if !scoped || scope.AllDepartments {
			return
		}
		if scope.DepartmentID == "" {
			tx.AddError(ErrDepartmentScopeRequired)
			return
		}
		tx.Statement.AddClause(clause.Where{Exprs: []clause.Expression{clause.Eq{
			Column: clause.Column{Table: clause.CurrentTable, Name: "department_id"},
			Value:  scope.DepartmentID,
		}}})
	}

	assign := func(tx *gorm.DB) {
		if tx.Statement == nil || tx.Statement.Schema == nil || tx.Statement.Schema.LookUpField("DepartmentID") == nil {
			return
		}
		scope, scoped := DepartmentScopeFromContext(tx.Statement.Context)
		if !scoped {
			return
		}
		// 这些关联的授权目标由管理员显式选择，不从操作者的资源归属推断。
		if scope.AllDepartments {
			switch tx.Statement.Table {
			case "project_departments", "department_roles", "department_permissions":
				return
			}
		}
		if scope.DepartmentID == "" {
			tx.AddError(ErrDepartmentScopeRequired)
			return
		}
		if scope.AllDepartments {
			// 超级管理员可以显式创建其他部门的资源；未显式指定时仍归属
			// 管理员自己的部门，避免产生普通部门永远看不到的无归属数据。
			field := tx.Statement.Schema.LookUpField("DepartmentID")
			value := tx.Statement.ReflectValue
			for value.IsValid() && value.Kind() == reflect.Pointer {
				value = value.Elem()
			}
			switch value.Kind() {
			case reflect.Struct:
				if _, zero := field.ValueOf(tx.Statement.Context, value); !zero {
					return
				}
			case reflect.Slice, reflect.Array:
				for index := 0; index < value.Len(); index++ {
					item := value.Index(index)
					if _, zero := field.ValueOf(tx.Statement.Context, item); zero {
						tx.AddError(field.Set(tx.Statement.Context, item, scope.DepartmentID))
					}
				}
				return
			}
		}
		tx.Statement.SetColumn("DepartmentID", scope.DepartmentID)
	}

	if err := db.Callback().Create().Before("gorm:create").Register("edo:department_assign", assign); err != nil {
		return fmt.Errorf("注册部门创建范围失败: %w", err)
	}
	query := func(tx *gorm.DB) {
		if tx.Statement != nil && tx.Statement.Schema != nil {
			switch tx.Statement.Table {
			case "hosts", "environments", "docker_endpoints", "kubernetes_clusters":
				ctx := tx.Statement.Context
				bound, enabled := ctx.Value(deploymentInfrastructureKey{}).(DepartmentScope)
				if scope, ok := DepartmentScopeFromContext(ctx); enabled && ok && bound == scope {
					if tx.Statement.Table != "kubernetes_clusters" {
						tx.Statement.AddClause(clause.Where{Exprs: []clause.Expression{deploymentHostScope(scope, tx.Statement.Table)}})
						return
					}
					tx.Statement.AddClause(clause.Where{Exprs: []clause.Expression{clause.Or(
						clause.Eq{Column: clause.Column{Table: clause.CurrentTable, Name: "department_id"}, Value: scope.DepartmentID},
						clause.Expr{SQL: "EXISTS (SELECT 1 FROM users WHERE uuid = ? AND is_active = ? AND is_superuser = ?)", Vars: []any{scope.UserID, true, true}},
					)}})
					return
				}
			}
		}
		filter(tx)
	}
	if err := db.Callback().Query().Before("gorm:query").Register("edo:department_query", query); err != nil {
		return fmt.Errorf("注册部门查询范围失败: %w", err)
	}
	if err := db.Callback().Update().Before("gorm:update").Register("edo:department_update", filter); err != nil {
		return fmt.Errorf("注册部门更新范围失败: %w", err)
	}
	if err := db.Callback().Delete().Before("gorm:delete").Register("edo:department_delete", filter); err != nil {
		return fmt.Errorf("注册部门删除范围失败: %w", err)
	}
	if err := db.Callback().Row().Before("gorm:row").Register("edo:department_row", filter); err != nil {
		return fmt.Errorf("注册部门行查询范围失败: %w", err)
	}
	if err := registerProjectScope(db); err != nil {
		return err
	}
	return registerProjectResourceVisibility(db)
}
