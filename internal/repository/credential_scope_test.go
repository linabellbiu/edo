package repository

import (
	"context"
	"errors"
	"testing"

	"edo/internal/account"
	"edo/internal/credential"
	"edo/internal/database"
	"edo/internal/model"
)

func TestPersonalCredentialAcrossExplicitProjectMembership(t *testing.T) {
	service, db := newRepositoryTestService(t)
	owner := "user-a"
	p := model.Project{ID: "cross-owner", Name: "跨部门令牌项目", DepartmentID: "cross-department", IsActive: true}
	if err := db.Create(&p).Error; err != nil {
		t.Fatal(err)
	}
	value := "isolated-cross-project"
	personal, err := service.credentials.Create(t.Context(), owner, credential.Input{
		Name: "my git", Provider: model.GitProviderGitHub, AuthType: model.GitAuthToken, Secret: &value,
	})
	if err != nil {
		t.Fatal(err)
	}
	scoped := database.WithDepartmentScope(t.Context(), database.DepartmentScope{UserID: owner, ProjectID: p.ID, DepartmentID: p.DepartmentID})
	input := Input{Name: "cross-department-source", CloneURL: "https://github.com/example/app.git", Provider: model.GitProviderGitHub, AuthType: model.GitAuthToken, CredentialID: &personal.ID}
	if _, err := service.Create(scoped, owner, input); !errors.Is(err, ErrInvalidCredential) {
		t.Fatalf("未加入的跨部门项目可以绑定令牌: %v", err)
	}
	if err := db.Create(&model.ProjectMember{ProjectID: p.ID, UserID: owner}).Error; err != nil {
		t.Fatal(err)
	}
	repo, err := service.Create(scoped, owner, input)
	if err != nil {
		t.Fatal(err)
	}
	if err := account.NewService(db).EnsureCredentialsUnreferenced(t.Context(), owner, ""); !errors.Is(err, account.ErrUserCredentialUsed) {
		t.Fatalf("跨部门仓库引用没有阻止删除: %v", err)
	}
	lister := &credentialCapturingRefLister{}
	service.git = lister
	for _, test := range []struct {
		title   string
		ctx     context.Context
		allowed bool
	}{
		{"无身份", context.Background(), false},
		{"所有者", scoped, true},
		{"其他用户", database.WithDepartmentScope(t.Context(), database.DepartmentScope{UserID: "user-b", DepartmentID: p.DepartmentID, ProjectID: p.ID}), false},
		{"创建人不匹配", credential.WithApplication(scoped, &model.Application{ID: "another-app", CreatedBy: "user-b", ProjectID: p.ID}), false},
		{"创建人匹配但项目不匹配", credential.WithApplication(scoped, &model.Application{ID: "other-project", CreatedBy: owner, ProjectID: "other"}), false},
		{"创建人匹配", credential.WithApplication(scoped, &model.Application{ID: "owner-app", CreatedBy: owner, ProjectID: p.ID}), true},
	} {
		t.Run(test.title, func(t *testing.T) {
			lister.cloneCredential = ""
			_, err := service.TestConnection(test.ctx, repo.ID)
			if test.allowed {
				if err != nil || lister.cloneCredential != value {
					t.Fatalf("允许的引用未交给测试客户端: %v", err)
				}
			} else if !errors.Is(err, credential.ErrApplicationCredentialScope) || lister.cloneCredential != "" {
				t.Fatalf("未阻断越界引用: %v", err)
			}
		})
	}
}
