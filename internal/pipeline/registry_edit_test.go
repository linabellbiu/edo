package pipeline

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"edo/internal/database"
	"edo/internal/model"
)

func TestRegistryEditKeepsIdentityAndRotatesCredential(t *testing.T) {
	s, db, _, _ := newPipelineTestService(t)
	ctx := deliveryTestContext()
	secret := "fixture-first"
	input := RegistryInput{Name: "原镜像仓库", Provider: model.RegistryGeneric, Endpoint: "https://registry.example/", Namespace: "app", Username: "robot", Credential: &secret}
	row, err := s.CreateRegistry(ctx, "admin", input)
	if err != nil {
		t.Fatal(err)
	}
	input.Credential = nil
	input.Namespace = "team"
	edited, err := s.UpdateRegistry(ctx, row.ID, row.UpdatedAt, input)
	if err != nil || edited.Namespace != "team" || edited.CredentialCiphertext != row.CredentialCiphertext {
		t.Fatalf("普通修改未保留凭据或未返回最新字段: %v", err)
	}
	input.Name = "改名后的仓库"
	empty := ""
	input.Credential = &empty
	renamed, err := s.UpdateRegistry(ctx, row.ID, edited.UpdatedAt, input)
	if err != nil {
		t.Fatal(err)
	}
	auth, err := s.registryAuth(*renamed)
	if err != nil || auth.Credential != secret || renamed.CredentialCiphertext == row.CredentialCiphertext {
		t.Fatalf("仓库改名后凭据未重新绑定: %v", err)
	}
	replacement := "fixture-second"
	input.Credential = &replacement
	if _, err := s.UpdateRegistry(ctx, row.ID, renamed.UpdatedAt, input); err != nil {
		t.Fatal(err)
	}
	var stored model.ImageRegistry
	if err := db.First(&stored, "uuid = ?", row.ID).Error; err != nil {
		t.Fatal(err)
	}
	auth, err = s.registryAuth(stored)
	if err != nil || stored.RowID != row.RowID || stored.CreatedBy != row.CreatedBy || !stored.IsActive || stored.Name != input.Name ||
		stored.CredentialCiphertext == replacement || auth.Credential != replacement {
		t.Fatalf("更新后的构建无法使用原仓库及新凭据: %v", err)
	}
}

func TestRegistryEditAdvancesVersionWhenClockIsBehind(t *testing.T) {
	s, db, _, _ := newPipelineTestService(t)
	ctx := deliveryTestContext()
	input := RegistryInput{Name: "连续编辑", Provider: model.RegistryGeneric, Endpoint: "https://registry.example", Namespace: "app"}
	row, err := s.CreateRegistry(ctx, "admin", input)
	if err != nil {
		t.Fatal(err)
	}
	if row.UpdatedAt != row.UpdatedAt.Truncate(time.Millisecond) {
		t.Fatal("新建仓库的版本应与数据库的毫秒精度一致")
	}
	// 模拟上次写入的时钟快于本次写入，避免依赖测试机的执行速度。
	previous := row.UpdatedAt.Add(time.Minute)
	if err := db.Model(row).UpdateColumn("updated_at", previous).Error; err != nil {
		t.Fatal(err)
	}
	edited, err := s.UpdateRegistry(ctx, row.ID, previous, input)
	if err != nil {
		t.Fatal(err)
	}
	if !edited.UpdatedAt.Equal(previous.Add(time.Millisecond)) {
		t.Fatal("版本必须按数据库精度递增")
	}
	if _, err := s.UpdateRegistry(ctx, row.ID, previous, input); !errors.Is(err, ErrRegistryChanged) {
		t.Fatalf("过期的仓库版本仍可提交: %v", err)
	}
}

func TestRegistryEditGuardsProjectAndRevision(t *testing.T) {
	s, _, _, _ := newPipelineTestService(t)
	ctx := deliveryTestContext()
	input := RegistryInput{Name: "项目镜像仓库", Provider: model.RegistryGeneric, Endpoint: "https://registry.example", Namespace: "app"}
	row, err := s.CreateRegistry(ctx, "admin", input)
	if err != nil {
		t.Fatal(err)
	}
	scope, _ := database.DepartmentScopeFromContext(ctx)
	scope.ProjectID = "another-project"
	other := database.WithDepartmentScope(ctx, scope)
	if _, err := s.UpdateRegistry(other, row.ID, row.UpdatedAt, input); !errors.Is(err, ErrRegistryNotFound) {
		t.Fatalf("不应跨项目修改: %v", err)
	}
	if err := s.TestRegistryEdit(other, row.ID, row.UpdatedAt, input); !errors.Is(err, ErrRegistryNotFound) {
		t.Fatalf("不应跨项目测试: %v", err)
	}
	if _, err := s.UpdateRegistry(ctx, row.ID, time.Time{}, input); !errors.Is(err, ErrRegistryChanged) {
		t.Fatalf("应拒绝缺失版本: %v", err)
	}
	input.Provider, input.Endpoint = model.RegistryDockerHub, ""
	updated, err := s.UpdateRegistry(ctx, row.ID, row.UpdatedAt, input)
	if err != nil || updated.Endpoint != model.DockerHubEndpoint {
		t.Fatalf("应沿用 Docker Hub 固定地址规则: %v", err)
	}
	if _, err := s.UpdateRegistry(ctx, row.ID, row.UpdatedAt, input); !errors.Is(err, ErrRegistryChanged) {
		t.Fatalf("不应覆盖已被他人更改的仓库: %v", err)
	}
}

func TestRegistryEditLoginUsesSavedSecretOnlyAtOriginalDestination(t *testing.T) {
	s, db, _, _ := newPipelineTestService(t)
	ctx := deliveryTestContext()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		user, secret, ok := r.BasicAuth()
		if !ok || user != "robot" || secret != "fixture" {
			w.Header().Set("WWW-Authenticate", `Basic realm="registry"`)
			w.WriteHeader(http.StatusUnauthorized)
		}
	}))
	defer server.Close()
	secret := "fixture"
	input := RegistryInput{Name: "凭据测试", Provider: model.RegistryGeneric, Endpoint: server.URL, AllowInsecureHTTP: true, Username: "robot", Credential: &secret}
	row, err := s.CreateRegistry(ctx, "admin", input)
	if err != nil {
		t.Fatal(err)
	}
	input.Credential = nil
	if err := s.TestRegistryEdit(ctx, row.ID, row.UpdatedAt, input); err != nil {
		t.Fatal(err)
	}
	input.Endpoint = "https://other.example"
	if err := s.TestRegistryEdit(ctx, row.ID, row.UpdatedAt, input); !errors.Is(err, ErrRegistryCredentialRequired) {
		t.Fatalf("不应将已保存凭据交给其他地址: %v", err)
	}
	if _, err := s.UpdateRegistry(ctx, row.ID, row.UpdatedAt, input); !errors.Is(err, ErrRegistryCredentialRequired) {
		t.Fatalf("更换地址应要求重新填写凭据: %v", err)
	}
	input.Endpoint = server.URL
	wrong := "different"
	input.Credential = &wrong
	if err := s.TestRegistryEdit(ctx, row.ID, row.UpdatedAt, input); !errors.Is(err, ErrRegistryLoginFailed) {
		t.Fatalf("测试应使用新填写的凭据: %v", err)
	}
	var stored model.ImageRegistry
	if err := db.First(&stored, "uuid = ?", row.ID).Error; err != nil || stored.CredentialCiphertext != row.CredentialCiphertext || !stored.UpdatedAt.Equal(row.UpdatedAt) {
		t.Fatalf("测试不应保存修改: %v", err)
	}
}
