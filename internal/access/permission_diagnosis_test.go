package access

import (
	"errors"
	"github.com/google/uuid"
	"slices"
	"testing"
)

func TestPermissionDiagnosisFollowsSavedRules(t *testing.T) {
	f := independentFixture(t)
	check := func(mode, reason string, allowed bool) {
		t.Helper()
		result, err := f.service.DiagnoseProjectPermission(t.Context(), f.admin, f.projectA.ID, f.member.ID, "application.update")
		if err != nil || result.Mode != mode || result.Allowed != allowed || result.Reason != reason {
			t.Fatalf("诊断结果不一致: %+v %v", result, err)
		}
		actual, err := f.service.HasPermission(f.ctx(f.member, f.projectA), f.member, "application.update")
		if err != nil || actual != allowed {
			t.Fatalf("实际授权与诊断不一致: %v %v", actual, err)
		}
		if reason == "role" && !slices.Contains(result.RoleIDs, f.writer.Role.ID) {
			t.Fatal("缺少角色来源")
		}
	}
	check("inherited", "role", true)
	f.save(t, f.projectA, f.reader.Role.ID)
	check("independent", "missing", false)
	view := f.save(t, f.projectA, f.writer.Role.ID)
	check("independent", "role", true)
	for i := range view.Members {
		if view.Members[i].UserID == f.member.ID {
			view.Members[i].Deny = []string{"application.update"}
		}
	}
	if _, err := f.service.SetProjectAuthorization(t.Context(), f.admin, f.projectA.ID, ProjectAuthorizationInput{Revision: view.Revision, Members: view.Members}); err != nil {
		t.Fatal(err)
	}
	check("independent", "project_deny", false)
	f.save(t, f.projectA, f.writer.Role.ID)
	if err := f.service.SetUserPermissions(t.Context(), f.member.ID, UserPermissionOverrides{Deny: []string{"application.update"}}); err != nil {
		t.Fatal(err)
	}
	check("independent", "global_deny", false)
	if _, err := f.service.DiagnoseProjectPermission(t.Context(), f.admin, f.projectA.ID, f.member.ID, "user.update"); !errors.Is(err, ErrProjectAuthorizationInvalid) {
		t.Fatal("平台操作不属于项目诊断", err)
	}
	if result, err := f.service.DiagnoseProjectPermission(t.Context(), f.admin, f.projectA.ID, uuid.NewString(), "application.read"); err != nil || result.Reason != "not_member" || len(result.RoleIDs) != 0 || result.GlobalEffect != "" {
		t.Fatalf("不应返回非成员授权信息: %+v %v", result, err)
	}
}
