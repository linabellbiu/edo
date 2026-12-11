package access

import (
	"context"
	"fmt"
	"slices"
	"testing"

	"github.com/casbin/casbin/v3"

	"edo/internal/database"
	"edo/internal/model"
)

func TestAuthorizationMatcherEnforcesPlatformAndProjectBoundaries(t *testing.T) {
	policies := [][]string{
		{"role:platform", PermissionUserRead, "allow", "platform"},
		{"role:platform", "application.create", "allow", "project"},
		{"role:reader", "application.read", "allow", "project"},
		{"user:exception", "application.create", "allow", "direct"},
		{"user:denied", "application.read", "deny", "direct"},
		{"user:deny-other", PermissionUserDelete, "deny", "direct"},
	}
	for _, permission := range Catalog() {
		if ProjectPermission(permission.Code) {
			policies = append(policies, []string{"role:owner", permission.Code, "allow", "project"})
		}
	}
	groups := [][]string{
		{"user:platform", "role:platform", ""},
		{"user:reader", "role:reader", ""},
		{"user:owner", "role:owner", ""},
		{"user:exception", "role:reader", ""},
		{"user:denied", "role:owner", ""},
		{"user:deny-other", "role:platform", ""},
		{"user:reader", "project-member", "project-a"},
		{"user:owner", "project-member", "project-a"},
		{"user:owner", "project-member", "project-b"},
		{"user:exception", "project-member", "project-a"},
		{"user:denied", "project-member", "project-a"},
		{"user:deny-other", "project-member", "project-a"},
	}
	// 此夹具表示尚未启用独立授权的旧项目，明确投影继承成员关系。
	for _, group := range slices.Clone(groups) {
		if group[1] == projectMembershipSubject {
			groups = append(groups, []string{group[0], inheritedProjectMembershipSubject, group[2]})
		}
	}
	cases := []struct {
		name, user, permission, project string
		want                            bool
	}{
		{"平台角色授予平台权限", "platform", PermissionUserRead, "project-a", true},
		{"平台角色不能授予项目动作（非成员）", "platform", "application.create", "project-a", false},
		{"非成员不能使用项目角色", "reader", "application.read", "project-b", false},
		{"成员使用项目只读权限", "reader", "application.read", "project-a", true},
		{"无项目范围不授予项目权限", "reader", "application.read", "", false},
		{"只读角色不能创建", "reader", "application.create", "project-a", false},
		{"项目管理员可以创建", "owner", "application.create", "project-a", true},
		{"角色全局生效但需要项目成员资格", "owner", "application.create", "project-b", true},
		{"非成员无法继承管理员角色", "owner", "application.create", "project-c", false},
		{"项目管理员不能管理平台用户", "owner", PermissionUserRead, "project-a", false},
		{"个人拒绝覆盖项目角色", "denied", "application.read", "project-a", false},
		{"个人允许配合项目成员资格生效", "exception", "application.create", "project-a", true},
		{"其他动作的拒绝不影响当前动作", "deny-other", PermissionUserRead, "project-a", true},
		{"没有授权的用户", "unassigned", "application.read", "project-a", false},
		{"没有授权的动作", "reader", PermissionRepositoryExecute, "project-a", false},
		{"未知权限仍被拒绝", "owner", "unknown.read", "project-a", false},
	}
	// 拒绝语义不能依赖策略的插入顺序。
	for _, reverse := range []bool{false, true} {
		ordered := slices.Clone(policies)
		if reverse {
			slices.Reverse(ordered)
		}
		enforcer := matcherPerformanceService(t, "", ordered, groups)
		for _, tc := range cases {
			t.Run(fmt.Sprintf("%s/reverse_%t", tc.name, reverse), func(t *testing.T) {
				user := &model.User{ID: tc.user, DepartmentID: "department-a", IsActive: true}
				ctx := database.WithDepartmentScope(context.Background(), database.DepartmentScope{
					UserID: user.ID, DepartmentID: user.DepartmentID, ProjectID: tc.project,
				})
				allowed, err := enforcer.casbinPermission(ctx, user, tc.permission)
				if err != nil || allowed != tc.want {
					t.Fatalf("权限边界不符: allowed=%t want=%t err=%v", allowed, tc.want, err)
				}
			})
		}
	}
}

func matcherPerformanceService(tb testing.TB, matcher string, policies, groups [][]string) *Service {
	tb.Helper()
	authorization, err := newAuthorizationModel()
	if err != nil {
		tb.Fatal(err)
	}
	if matcher != "" && !authorization.AddDef("m", "m", matcher) {
		tb.Fatal("设置基准权限表达式失败")
	}
	enforcer, err := casbin.NewSyncedEnforcer(authorization)
	if err != nil {
		tb.Fatal(err)
	}
	enforcer.EnableAutoSave(false)
	if _, err := enforcer.AddPolicies(policies); err != nil {
		tb.Fatal(err)
	}
	if _, err := enforcer.AddNamedGroupingPolicies("g", groups); err != nil {
		tb.Fatal(err)
	}
	return &Service{enforcer: enforcer}
}

func BenchmarkAuthorizationMatcher(b *testing.B) {
	codes := make([]string, 0, 50)
	for _, permission := range Catalog() {
		if ProjectPermission(permission.Code) {
			codes = append(codes, permission.Code)
			if len(codes) == 50 {
				break
			}
		}
	}
	for _, roleCount := range []int{10, 100} {
		policies := make([][]string, 0, roleCount*len(codes))
		for role := range roleCount {
			for _, permission := range codes {
				policies = append(policies, []string{roleSubject(fmt.Sprintf("role-%d", role)), permission, "allow", "project"})
			}
		}
		groups := make([][]string, 0, 20)
		users := make([]*model.User, 0, 20)
		for user := range 20 {
			users = append(users, &model.User{ID: fmt.Sprintf("user-%d", user), DepartmentID: "department-a", IsActive: true})
			groups = append(groups, []string{userSubject(users[user].ID), roleSubject("role-0"), ""})
			groups = append(groups, []string{userSubject(users[user].ID), inheritedProjectMembershipSubject, "project-a"})
		}
		for _, matcher := range []struct{ name, value string }{
			{"permission_first", ""},
		} {
			b.Run(fmt.Sprintf("roles_%d/%s", roleCount, matcher.name), func(b *testing.B) {
				service := matcherPerformanceService(b, matcher.value, policies, groups)
				ctx := database.WithDepartmentScope(context.Background(), database.DepartmentScope{
					DepartmentID: "department-a", ProjectID: "project-a",
				})
				for _, user := range users {
					allowed, err := service.casbinPermission(ctx, user, codes[0])
					if err != nil || !allowed {
						b.Fatalf("预热权限检查失败: allowed=%t err=%v", allowed, err)
					}
				}
				b.ReportAllocs()
				index := 0
				for b.Loop() {
					allowed, err := service.casbinPermission(ctx, users[index%len(users)], codes[0])
					if err != nil || !allowed {
						b.Fatalf("权限检查失败: allowed=%t err=%v", allowed, err)
					}
					index++
				}
			})
		}
	}
}
