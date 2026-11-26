package access

import (
	"slices"
	"testing"
)

func TestApplicationAssignmentIsIndependentDangerousProjectPermission(t *testing.T) {
	if !IsKnown(PermissionApplicationAssign) || !ProjectPermission(PermissionApplicationAssign) {
		t.Fatal("应用分配必须登记为独立项目权限")
	}
	for _, permission := range Catalog() {
		if permission.Code == PermissionApplicationAssign && (permission.Scope != "project" || permission.Resource != "application" || permission.Action != "assign" || !permission.Dangerous) {
			t.Fatalf("应用分配的权限目录语义不正确：%+v", permission)
		}
	}
	for legacy, permissions := range LegacyPermissionExpansions {
		if slices.Contains(permissions, PermissionApplicationAssign) {
			t.Fatalf("旧聚合权限不能隐含应用分配：%s", legacy)
		}
	}
}
