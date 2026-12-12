package credential

import (
	"context"
	"encoding/base64"
	"errors"
	"testing"

	"edo/internal/database"
	"edo/internal/model"
	"edo/internal/secret"
	"edo/internal/testutil"
)

func TestCredentialScopesAndSharedLifecycle(t *testing.T) {
	db := testutil.NewDatabase(t)
	manager, err := secret.New(base64.StdEncoding.EncodeToString([]byte("0123456789abcdef0123456789abcdef")))
	if err != nil {
		t.Fatal(err)
	}
	s := NewService(db, manager)
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	for _, id := range []string{"owner", "member", "other"} {
		must(db.Create(&model.User{ID: id, Username: id, DepartmentID: database.DefaultDepartmentID, IsActive: true}).Error)
	}
	for _, id := range []string{"one", "two", "inactive"} {
		must(db.Create(&model.Project{ID: id, DepartmentID: "another-department", Name: id, IsActive: id != "inactive"}).Error)
		must(db.Create(&model.ProjectMember{UserID: "owner", ProjectID: id}).Error)
	}
	must(db.Create(&model.ProjectMember{UserID: "member", ProjectID: "one"}).Error)
	must(db.Create(&model.ProjectMember{UserID: "other", ProjectID: "two"}).Error)
	inProject := func(user, project string) context.Context {
		return database.WithDepartmentScope(t.Context(), database.DepartmentScope{
			UserID: user, DepartmentID: "another-department", ProjectID: project,
		})
	}
	ownerOne := inProject("owner", "one")
	ownerTwo := inProject("owner", "two")
	member := inProject("member", "one")
	other := inProject("other", "two")
	value := "unit-test-value"
	input := Input{Name: "deploy", Provider: model.GitProviderGitHub, AuthType: model.GitAuthToken, Secret: &value}
	personal, err := s.Create(ownerOne, "owner", input)
	must(err)
	if personal.Scope() != model.GitCredentialPersonal || personal.ProjectID != "" {
		t.Fatal("旧接口省略范围时必须保留个人归属")
	}
	input.Scope = model.GitCredentialPersonal
	mine, err := s.Create(member, "member", input)
	must(err)
	input.Scope = model.GitCredentialProject
	shared, err := s.Create(ownerOne, "owner", input)
	must(err)
	if shared.Scope() != model.GitCredentialProject || shared.ProjectID != "one" || shared.UserID != "owner" {
		t.Fatal("创建时没有使用已核验的项目或创建人")
	}
	otherShared, err := s.Create(ownerTwo, "owner", input)
	must(err)
	if _, err := s.Create(member, "member", input); !errors.Is(err, ErrCredentialExists) {
		t.Fatalf("允许项目成员重复创建同名项目令牌：%v", err)
	}
	list := func(ctx context.Context, user string, ids ...string) {
		t.Helper()
		items, err := s.List(ctx, user)
		must(err)
		if len(items) != len(ids) {
			t.Fatalf("用户 %s 预期 %d 条令牌，实际 %d 条", user, len(ids), len(items))
		}
		for i, item := range items {
			if item.ID != ids[i] || item.SecretCiphertext != "" {
				t.Fatalf("用户 %s 的第 %d 条令牌越界或读取了密文", user, i)
			}
		}
	}
	list(ownerOne, "owner", personal.ID, shared.ID)
	list(ownerTwo, "owner", personal.ID, otherShared.ID)
	list(member, "member", mine.ID, shared.ID)
	list(other, "other", otherShared.ID)
	list(t.Context(), "owner", personal.ID)
	list(member, "owner")
	for _, denied := range []struct {
		ctx      context.Context
		user, id string
	}{
		{member, "member", personal.ID}, {other, "other", shared.ID}, {ownerTwo, "owner", shared.ID},
		{t.Context(), "owner", shared.ID}, {member, "owner", personal.ID},
	} {
		if _, err := s.RevealOwned(denied.ctx, denied.user, denied.id); !errors.Is(err, ErrCredentialNotFound) {
			t.Fatalf("越权读取未拒绝：%v", err)
		}
		if _, err := s.Update(denied.ctx, denied.user, denied.id, input); !errors.Is(err, ErrCredentialNotFound) {
			t.Fatalf("越权修改未拒绝：%v", err)
		}
		if err := s.Delete(denied.ctx, denied.user, denied.id); !errors.Is(err, ErrCredentialNotFound) {
			t.Fatalf("越权删除未拒绝：%v", err)
		}
	}
	if _, err := s.Update(ownerOne, "owner", personal.ID, input); !errors.Is(err, ErrInvalidCredential) {
		t.Fatalf("允许个人令牌原地共享：%v", err)
	}
	input.Scope = model.GitCredentialPersonal
	if _, err := s.Update(member, "member", shared.ID, input); !errors.Is(err, ErrInvalidCredential) {
		t.Fatalf("允许成员接管项目令牌：%v", err)
	}
	input.Scope = ""
	input.Name = "rotated"
	replacement := "replacement-value"
	input.Secret = &replacement
	updated, err := s.Update(member, "member", shared.ID, input)
	must(err)
	if updated.UserID != "owner" || updated.ProjectID != "one" {
		t.Fatal("其他成员更新后令牌归属改变")
	}
	if got, err := s.RevealOwned(ownerOne, "owner", shared.ID); err != nil || got != replacement {
		t.Fatalf("未读取到项目令牌更新后的值：%v", err)
	}
	must(db.Create(&model.GitRepository{ID: "bound", Name: "bound", ProjectID: "one", APICredentialID: &shared.ID}).Error)
	if err := s.Delete(member, "member", shared.ID); !errors.Is(err, ErrCredentialInUse) {
		t.Fatalf("允许删除已绑定项目令牌：%v", err)
	}
	must(db.Model(&model.GitRepository{}).Where("uuid = ?", "bound").Update("api_credential_id", nil).Error)
	must(s.Delete(member, "member", shared.ID))
	list(ownerOne, "owner", personal.ID)
	list(ownerTwo, "owner", personal.ID, otherShared.ID)

	input.Scope = model.GitCredentialProject
	for _, project := range []string{"", "inactive", "gone", database.GlobalDefaultProjectID()} {
		if _, err := s.Create(inProject("owner", project), "owner", input); !errors.Is(err, ErrInvalidCredential) && !errors.Is(err, ErrCredentialNotFound) {
			t.Fatalf("项目 %q 缺失、停用或无成员资格，创建应失败：%v", project, err)
		}
	}
	input.Scope = "public"
	if _, err := s.Create(ownerOne, "owner", input); !errors.Is(err, ErrInvalidCredential) {
		t.Fatalf("未拒绝未知范围：%v", err)
	}
}
