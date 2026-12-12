package httpapi

import (
	"bytes"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"
	"gorm.io/gorm"

	"edo/internal/access"
	"edo/internal/model"
)

func passwordResetCapabilities(t *testing.T, router http.Handler, actor *http.Cookie) map[string]bool {
	t.Helper()
	response := performJSONRequest(t, router, http.MethodGet, "/api/v1/users?limit=200", nil, actor)
	var payload struct {
		Users []struct {
			ID      string `json:"id"`
			Allowed *bool  `json:"can_reset_password"`
		}
	}
	if response.Code != http.StatusOK || json.Unmarshal(response.Body.Bytes(), &payload) != nil {
		t.Fatalf("读取用户列表失败: status=%d", response.Code)
	}
	result := make(map[string]bool, len(payload.Users))
	for _, user := range payload.Users {
		if user.Allowed == nil {
			t.Fatal("用户列表未返回密码修改权限")
		}
		result[user.ID] = *user.Allowed
	}
	return result
}

func TestUserPasswordResetInvalidatesOnlyTargetSessionsHTTP(t *testing.T) {
	var db *gorm.DB
	var logs bytes.Buffer
	router, cleanup := newAuthTestRouter(t, func(deps *Dependencies, value *gorm.DB) {
		db = value
		deps.Logger = slog.New(slog.NewJSONHandler(&logs, nil))
	})
	t.Cleanup(cleanup)
	admin := loginForDepartmentTest(t, router, "admin")
	adminID := currentUserIDFromResponse(t, sessionBoundaryRequest(t, router, "/api/v1/auth/me", admin).Body.Bytes())
	target := createUserForHTTPTest(t, router, admin, "password-target", "", nil)
	devices := []*http.Cookie{loginForDepartmentTest(t, router, "password-target"), loginForDepartmentTest(t, router, "password-target")}
	for _, cookie := range devices {
		if sessionBoundaryRequest(t, router, "/api/v1/auth/me", cookie).Code != http.StatusOK {
			t.Fatal("目标用户的旧会话不可用")
		}
	}
	const newPassword = "改密-HTTP-短"
	path := "/api/v1/users/" + target + "/password"
	logs.Reset()
	for _, invalid := range []string{"", strings.Repeat("密", 129)} {
		bad := performJSONRequest(t, router, http.MethodPut, path, map[string]string{"new_password": invalid}, admin)
		if bad.Code != http.StatusBadRequest {
			t.Fatalf("无效新密码未被拒绝: status=%d", bad.Code)
		}
	}
	if sessionBoundaryRequest(t, router, "/api/v1/auth/me", devices[0]).Code != http.StatusOK {
		t.Fatal("密码校验失败不应撤销会话")
	}
	changed := performJSONRequest(t, router, http.MethodPut, path, map[string]string{"new_password": newPassword}, admin)
	if changed.Code != http.StatusNoContent || changed.Body.Len() != 0 || len(changed.Result().Cookies()) != 0 {
		t.Fatalf("改密失败或错误地修改了操作者会话: status=%d", changed.Code)
	}
	for _, cookie := range devices {
		if sessionBoundaryRequest(t, router, "/api/v1/auth/me", cookie).Code != http.StatusUnauthorized {
			t.Fatal("目标用户旧会话仍然有效")
		}
	}
	if sessionBoundaryRequest(t, router, "/api/v1/auth/me", admin).Code != http.StatusOK {
		t.Fatal("他人改密影响了操作者的登录会话")
	}
	for _, check := range []struct {
		password string
		status   int
	}{
		{"correct horse battery staple", http.StatusUnauthorized},
		{newPassword, http.StatusOK},
	} {
		login := performJSONRequest(t, router, http.MethodPost, "/api/v1/auth/login", map[string]string{
			"username": "password-target", "password": check.password,
		}, nil)
		if login.Code != check.status {
			t.Fatalf("改密后登录结果错误: status=%d want=%d", login.Code, check.status)
		}
	}
	var records []model.AuditLog
	if err := db.Where("action = ? AND resource_id = ?", "user.password.reset", target).Order("id").Find(&records).Error; err != nil {
		t.Fatal(err)
	}
	expected := []model.AuditResult{model.AuditFailed, model.AuditFailed, model.AuditSucceeded}
	if len(records) != len(expected) {
		t.Fatalf("两次校验失败和一次成功应分别留审计记录: count=%d", len(records))
	}
	for i, record := range records {
		if record.ActorUserID == nil || *record.ActorUserID != adminID || record.ResourceType != "user" || record.Result != expected[i] {
			t.Fatalf("密码修改审计操作者或结果错误: index=%d", i)
		}
	}
	auditJSON, err := json.Marshal(records)
	if err != nil {
		t.Fatal(err)
	}
	for _, secret := range []string{newPassword, strings.Repeat("密", 12), "$argon2", "correct horse battery staple"} {
		if strings.Contains(logs.String(), secret) || bytes.Contains(auditJSON, []byte(secret)) {
			t.Fatal("密码修改日志或审计泄露了密码或摘要")
		}
	}
}

func TestUserPasswordResetPermissionBoundariesHTTP(t *testing.T) {
	const permission = "user.password.reset"
	if !access.IsKnown(permission) || access.ProjectPermission(permission) || slices.Contains(access.ExpandLegacyPermission(access.PermissionUserManage), permission) {
		t.Fatal("修改密码必须是独立的平台权限")
	}
	var db *gorm.DB
	router, cleanup := newAuthTestRouter(t, func(_ *Dependencies, value *gorm.DB) { db = value })
	t.Cleanup(cleanup)
	admin := loginForDepartmentTest(t, router, "admin")
	adminID := currentUserIDFromResponse(t, sessionBoundaryRequest(t, router, "/api/v1/auth/me", admin).Body.Bytes())
	managerRole := createRoleForHTTPTest(t, router, admin, "password-manager", []string{access.PermissionUserRead, permission})
	editorRole := createRoleForHTTPTest(t, router, admin, "password-editor", []string{access.PermissionUserRead, access.PermissionUserUpdate})
	managerID := createUserForHTTPTest(t, router, admin, "password-manager", "", []string{managerRole})
	editorID := createUserForHTTPTest(t, router, admin, "password-editor", "", []string{editorRole})
	ordinary := createUserForHTTPTest(t, router, admin, "password-ordinary", "", nil)
	foreign := createUserForHTTPTest(t, router, admin, "password-foreign", createDepartmentForHTTPTest(t, router, admin, "异部门"), nil)
	external := createUserForHTTPTest(t, router, admin, "password-external", "", nil)
	if err := db.Create(&model.ExternalIdentity{ID: uuid.NewString(), ProviderID: uuid.NewString(), Subject: "external-user", UserID: external}).Error; err != nil {
		t.Fatal(err)
	}
	manager := loginForDepartmentTest(t, router, "password-manager")
	editor := loginForDepartmentTest(t, router, "password-editor")
	adminRows := passwordResetCapabilities(t, router, admin)
	managerRows := passwordResetCapabilities(t, router, manager)
	if adminRows[adminID] || adminRows[external] || !adminRows[foreign] || !adminRows[editorID] {
		t.Fatal("超管的密码操作范围错误")
	}
	if _, visible := managerRows[foreign]; visible || !managerRows[ordinary] || managerRows[external] || managerRows[managerID] || managerRows[editorID] || managerRows[adminID] {
		t.Fatal("普通管理员的密码操作超出部门或权限范围")
	}
	if passwordResetCapabilities(t, router, editor)[ordinary] {
		t.Fatal("仅修改用户权限不应开放密码操作")
	}
	reset := func(cookie *http.Cookie, id string, want int) {
		t.Helper()
		response := performJSONRequest(t, router, http.MethodPut, "/api/v1/users/"+id+"/password", map[string]string{"new_password": uuid.NewString()}, cookie)
		if response.Code != want {
			t.Fatalf("密码操作权限错误: id=%s status=%d want=%d", id, response.Code, want)
		}
	}
	reset(editor, ordinary, http.StatusForbidden)
	reset(manager, managerID, http.StatusForbidden)
	reset(manager, adminID, http.StatusForbidden)
	reset(manager, foreign, http.StatusForbidden)
	reset(manager, editorID, http.StatusForbidden)
	reset(admin, external, http.StatusForbidden)
	reset(admin, adminID, http.StatusForbidden)
	reset(manager, ordinary, http.StatusNoContent)
	// 目标在页面加载后新增了操作者没有的权限，提交时必须按最新权限检查。
	added := model.UserPermission{UserID: ordinary, Permission: access.PermissionAuditRead, Effect: model.PermissionAllow}
	if err := db.Create(&added).Error; err != nil {
		t.Fatal(err)
	}
	reset(manager, ordinary, http.StatusForbidden)
	if err := db.Delete(&added).Error; err != nil {
		t.Fatal(err)
	}
	// 模拟用户已打开弹窗，提交前个人拒绝刚刚生效，旧的角色缓存不能继续放行。
	if err := db.Create(&model.UserPermission{UserID: managerID, Permission: permission, Effect: model.PermissionDeny}).Error; err != nil {
		t.Fatal(err)
	}
	reset(manager, ordinary, http.StatusForbidden)
	if passwordResetCapabilities(t, router, manager)[ordinary] {
		t.Fatal("撤权后用户列表仍允许改密")
	}
	var denied int64
	if err := db.Model(&model.AuditLog{}).Where("action = ? AND resource_id = ? AND actor_user_id = ? AND result = ?", permission, ordinary, managerID, model.AuditDenied).Count(&denied).Error; err != nil || denied != 2 {
		t.Fatalf("权限变化后两次被拒的请求均需留审计: count=%d err=%v", denied, err)
	}
}

func TestUserPasswordResetPreservesDisabledStatusAndRollsBackWriteFailureHTTP(t *testing.T) {
	var db *gorm.DB
	router, cleanup := newAuthTestRouter(t, func(_ *Dependencies, value *gorm.DB) { db = value })
	t.Cleanup(cleanup)
	admin := loginForDepartmentTest(t, router, "admin")
	id := createUserForHTTPTest(t, router, admin, "password-inactive", "", nil)
	path := "/api/v1/users/" + id
	disabled := performJSONRequest(t, router, http.MethodPatch, path+"/status", map[string]bool{"active": false}, admin)
	if disabled.Code != http.StatusNoContent {
		t.Fatalf("停用目标用户失败: status=%d", disabled.Code)
	}
	read := func() model.User {
		t.Helper()
		var user model.User
		if err := db.First(&user, "uuid = ?", id).Error; err != nil {
			t.Fatal(err)
		}
		return user
	}
	before := read()
	response := performJSONRequest(t, router, http.MethodPut, path+"/password", map[string]string{"new_password": strings.Repeat("密", 128)}, admin)
	after := read()
	if response.Code != http.StatusNoContent || after.IsActive || after.AuthVersion != before.AuthVersion+1 || after.PasswordHash == before.PasswordHash {
		t.Fatalf("改密时未保留停用状态或未正确更新认证版本: status=%d", response.Code)
	}
	const private = "internal-password-write-error"
	checkFailure := func(t *testing.T) {
		t.Helper()
		failed := performJSONRequest(t, router, http.MethodPut, path+"/password", map[string]string{"new_password": "写入失败"}, admin)
		retained := read()
		if failed.Code != http.StatusInternalServerError || strings.Contains(failed.Body.String(), private) || retained.IsActive || retained.AuthVersion != after.AuthVersion || retained.PasswordHash != after.PasswordHash {
			t.Fatalf("写入失败后认证状态改变或泄露了内部错误: status=%d", failed.Code)
		}
	}
	t.Run("更新用户失败", func(t *testing.T) {
		const callback = "test:password_reset_failure"
		if err := db.Callback().Update().Before("gorm:update").Register(callback, func(tx *gorm.DB) {
			if tx.Statement.Table == "users" {
				tx.AddError(errors.New(private))
			}
		}); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = db.Callback().Update().Remove(callback) })
		checkFailure(t)
	})
	t.Run("成功审计失败回滚密码及认证版本", func(t *testing.T) {
		const callback = "test:password_reset_audit_failure"
		if err := db.Callback().Create().Before("gorm:create").Register(callback, func(tx *gorm.DB) {
			row, ok := tx.Statement.Dest.(*model.AuditLog)
			if ok && row.Action == "user.password.reset" && row.Result == model.AuditSucceeded {
				tx.AddError(errors.New(private))
			}
		}); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = db.Callback().Create().Remove(callback) })
		checkFailure(t)
		var count int64
		if err := db.Model(&model.AuditLog{}).Where("action = ? AND resource_id = ? AND result = ?", "user.password.reset", id, model.AuditSucceeded).Count(&count).Error; err != nil || count != 1 {
			t.Fatalf("失败的操作不能记录为改密成功: count=%d err=%v", count, err)
		}
	})
}
