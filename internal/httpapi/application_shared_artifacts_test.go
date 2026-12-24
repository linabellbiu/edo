package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	"edo/internal/applicationassignment"
	"edo/internal/database"
	"edo/internal/model"
)

type sharedArtifactFixture struct {
	*streamBoundaryFixture
	adminCookie  *http.Cookie
	ownerProject string
	application  string
	assignment   applicationassignment.Snapshot
	sourceUserID string
	sourceCookie *http.Cookie
}

func newSharedArtifactFixture(t *testing.T) *sharedArtifactFixture {
	t.Helper()
	f := newStreamBoundaryFixture(t)
	admin := loginForDepartmentTest(t, f.router, f.admin.Username)
	role := createRoleForHTTPTest(t, f.router, admin, "artifact-collaboration-role", []string{"application.read", "artifact.read", "artifact.create"})
	if err := grantProjectRole(context.Background(), f.deps.Access, f.admin, f.project.ID, f.user.ID, role); err != nil {
		t.Fatal(err)
	}
	repo := createRepositoryForDepartmentTest(t, f.router, admin, "shared-artifact-repository")
	result := &sharedArtifactFixture{
		streamBoundaryFixture: f, adminCookie: admin, ownerProject: database.DefaultProjectID(f.admin.DepartmentID),
		application: createApplicationForDepartmentTest(t, f.router, admin, "shared_artifact_app", repo),
	}
	result.sourceUserID, result.sourceCookie = newSourceApplicationMember(t, f, admin, role)
	response := deliveryVariableProjectRequest(t, f, admin, http.MethodGet, result.assignmentPath(), result.ownerProject, nil)
	assertSharedArtifactStatus(t, response, http.StatusOK)
	if err := json.Unmarshal(response.Body.Bytes(), &result.assignment); err != nil || result.assignment.Revision == "" {
		t.Fatalf("读取初始分配版本失败: %v", err)
	}
	result.setAssignment(t, []string{f.project.ID})
	return result
}

func (f *sharedArtifactFixture) assignmentPath() string {
	return "/applications/" + f.application + "/project-assignments"
}

func (f *sharedArtifactFixture) artifactsPath() string {
	return "/applications/" + f.application + "/artifacts"
}

func (f *sharedArtifactFixture) setAssignment(t *testing.T, projectIDs []string) {
	t.Helper()
	response := deliveryVariableProjectRequest(t, f.streamBoundaryFixture, f.adminCookie, http.MethodPut, f.assignmentPath(), f.ownerProject,
		map[string]any{"revision": f.assignment.Revision, "project_ids": projectIDs})
	assertSharedArtifactStatus(t, response, http.StatusOK)
	if err := json.Unmarshal(response.Body.Bytes(), &f.assignment); err != nil || f.assignment.Revision == "" {
		t.Fatalf("保存分配未返回有效版本: %v", err)
	}
}

func assertSharedArtifactStatus(t *testing.T, response *httptest.ResponseRecorder, want int) {
	t.Helper()
	if response.Code != want {
		t.Fatalf("制品接口状态错误: got=%d want=%d body=%s", response.Code, want, response.Body.String())
	}
}

func sharedArtifactMultipart(t *testing.T, content []byte) (body []byte, contentType string, fileStart int) {
	t.Helper()
	var encoded bytes.Buffer
	writer := multipart.NewWriter(&encoded)
	part, err := writer.CreateFormFile("file", "shared-build.txt")
	if err != nil {
		t.Fatal(err)
	}
	fileStart = encoded.Len()
	if _, err := part.Write(content); err != nil {
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	return encoded.Bytes(), writer.FormDataContentType(), fileStart
}

func decodeCreatedSharedArtifact(t *testing.T, response *httptest.ResponseRecorder) model.Artifact {
	t.Helper()
	assertSharedArtifactStatus(t, response, http.StatusCreated)
	var payload struct{ Artifact model.Artifact }
	if err := json.Unmarshal(response.Body.Bytes(), &payload); err != nil || payload.Artifact.ID == "" {
		t.Fatalf("上传未返回真实制品标识: %v", err)
	}
	return payload.Artifact
}

func TestAssignedApplicationArtifactsStayInOwnerProjectAndRevokePrecisely(t *testing.T) {
	f := newSharedArtifactFixture(t)
	owner := func(method, path string) *httptest.ResponseRecorder {
		return deliveryVariableProjectRequest(t, f.streamBoundaryFixture, f.adminCookie, method, path, f.ownerProject, nil)
	}
	target := func(method, path string) *httptest.ResponseRecorder {
		return deliveryVariableProjectRequest(t, f.streamBoundaryFixture, f.cookie, method, path, f.project.ID, nil)
	}
	original := []byte("同一应用的真实制品内容")
	shared := decodeCreatedSharedArtifact(t, performArtifactUpload(t, f.router, "/api/v1"+f.artifactsPath()+"/upload", "original.bin", original, f.adminCookie))
	hiddenRepo := createRepositoryForDepartmentTest(t, f.router, f.adminCookie, "isolated-artifact-repository")
	hiddenApp := createApplicationForDepartmentTest(t, f.router, f.adminCookie, "isolated_artifact_app", hiddenRepo)
	hidden := decodeCreatedSharedArtifact(t, performArtifactUpload(t, f.router, "/api/v1/applications/"+hiddenApp+"/artifacts/upload", "private.bin", []byte("其他应用制品"), f.adminCookie))

	listed := owner(http.MethodGet, f.artifactsPath())
	assertSharedArtifactStatus(t, listed, http.StatusOK)
	var list struct{ Artifacts []model.Artifact }
	if err := json.Unmarshal(listed.Body.Bytes(), &list); err != nil || len(list.Artifacts) != 1 || list.Artifacts[0].ID != shared.ID {
		t.Fatalf("来源项目制品列表没有限定同一应用: %s err=%v", listed.Body.String(), err)
	}
	assertSharedArtifactStatus(t, owner(http.MethodGet, "/artifacts/"+shared.ID), http.StatusOK)
	downloadPath := "/artifacts/" + shared.ID + "/download"
	downloaded := owner(http.MethodGet, downloadPath)
	assertSharedArtifactStatus(t, downloaded, http.StatusOK)
	if !bytes.Equal(downloaded.Body.Bytes(), original) || downloaded.Header().Get("Digest") != shared.Digest {
		t.Fatal("来源项目下载未返回制品正文或摘要")
	}
	for _, path := range []string{f.artifactsPath(), "/artifacts/" + shared.ID, downloadPath, "/applications/" + hiddenApp + "/artifacts", "/artifacts/" + hidden.ID, "/artifacts/" + hidden.ID + "/download"} {
		assertSharedArtifactStatus(t, target(http.MethodGet, path), http.StatusNotFound)
		assertSharedArtifactStatus(t, deliveryVariableProjectRequest(t, f.streamBoundaryFixture, f.adminCookie, http.MethodGet, path, f.project.ID, nil), http.StatusNotFound)
	}

	raw, contentType, _ := sharedArtifactMultipart(t, []byte("来源项目成员上传的制品"))
	upload := func(cookie *http.Cookie, project string) *httptest.ResponseRecorder {
		request := httptest.NewRequest(http.MethodPost, "/api/v1"+f.artifactsPath()+"/upload", bytes.NewReader(raw))
		request.AddCookie(cookie)
		request.Header.Set("X-EDO-Project-ID", project)
		request.Header.Set("Content-Type", contentType)
		response := httptest.NewRecorder()
		f.router.ServeHTTP(response, request)
		return response
	}
	assertSharedArtifactStatus(t, upload(f.cookie, f.project.ID), http.StatusNotFound)
	var count int64
	if err := f.db.Model(&model.Artifact{}).Where("application_id = ?", f.application).Count(&count).Error; err != nil || count != 1 {
		t.Fatalf("拒绝跨项目上传后制品数量错误: %d %v", count, err)
	}
	uploaded := decodeCreatedSharedArtifact(t, upload(f.sourceCookie, f.ownerProject))
	var stored model.Artifact
	if err := f.db.First(&stored, "uuid = ?", uploaded.ID).Error; err != nil || stored.ApplicationID != f.application ||
		stored.ProjectID != f.ownerProject || stored.DepartmentID != f.admin.DepartmentID || stored.CreatedBy != f.sourceUserID {
		t.Fatalf("来源项目上传没有按应用原归属和真实成员入库: %+v err=%v", stored, err)
	}
	var build model.BuildRun
	if err := f.db.First(&build, "uuid = ?", uploaded.BuildRunID).Error; err != nil || build.ApplicationID != f.application ||
		build.ProjectID != f.ownerProject || build.DepartmentID != f.admin.DepartmentID || build.CreatedBy != f.sourceUserID {
		t.Fatalf("来源项目上传的构建记录归属或成员不准确: %+v err=%v", build, err)
	}

	projectPath := "/projects/" + f.project.ID
	assertSharedArtifactStatus(t, owner(http.MethodDelete, projectPath), http.StatusConflict)
	f.setAssignment(t, []string{})
	for _, path := range []string{f.artifactsPath(), "/artifacts/" + shared.ID, downloadPath, "/artifacts/" + uploaded.ID + "/download"} {
		assertSharedArtifactStatus(t, target(http.MethodGet, path), http.StatusNotFound)
	}
	var app model.Application
	if err := f.db.First(&app, "uuid = ?", f.application).Error; err != nil || app.ProjectID != f.ownerProject {
		t.Fatalf("撤销分配删除或改写了应用原件: %v", err)
	}
	assertSharedArtifactStatus(t, owner(http.MethodGet, downloadPath), http.StatusOK)

	// 用仍有活跃分配的原应用验证删除事务会清理分配，同时保留历史制品。
	f.setAssignment(t, []string{f.project.ID})
	history := model.PipelineRun{ID: "shared-archive-history", ApplicationID: f.application, ProjectID: f.ownerProject, DepartmentID: f.admin.DepartmentID, Status: model.PipelineRunSucceeded}
	if err := f.db.Create(&history).Error; err != nil {
		t.Fatal(err)
	}
	assertSharedArtifactStatus(t, owner(http.MethodDelete, "/applications/"+f.application), http.StatusNoContent)
	var grants int64
	if err := f.db.Model(&model.ApplicationProjectAssignment{}).Where("application_id = ?", f.application).Count(&grants).Error; err != nil || grants != 0 {
		t.Fatalf("删除应用没有撤销活动分配: grants=%d err=%v", grants, err)
	}
	if err := f.db.Unscoped().First(&app, "uuid = ?", f.application).Error; err != nil || !app.DeletedAt.Valid {
		t.Fatalf("原应用没有正常软删除: %v", err)
	}
	assertSharedArtifactStatus(t, target(http.MethodGet, downloadPath), http.StatusNotFound)
	assertSharedArtifactStatus(t, owner(http.MethodGet, "/pipeline-runs/"+history.ID), http.StatusOK)
	assertSharedArtifactStatus(t, owner(http.MethodGet, downloadPath), http.StatusOK)
	assertSharedArtifactStatus(t, owner(http.MethodDelete, projectPath), http.StatusNoContent)
}

func TestSharedArtifactUploadCancelOrRevocationLeavesNoRows(t *testing.T) {
	for _, trigger := range []string{"取消请求", "撤销上传权限"} {
		t.Run(trigger, func(t *testing.T) {
			f := newSharedArtifactFixture(t)
			type state struct {
				Artifacts []model.Artifact
				BuildRuns []model.BuildRun
			}
			snapshot := func() state {
				t.Helper()
				var result state
				if err := f.db.Order("id").Find(&result.Artifacts).Error; err != nil {
					t.Fatal(err)
				}
				if err := f.db.Order("id").Find(&result.BuildRuns).Error; err != nil {
					t.Fatal(err)
				}
				return result
			}
			before := snapshot()
			raw, contentType, fileStart := sharedArtifactMultipart(t, bytes.Repeat([]byte("A"), 128*1024))
			ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
			defer cancel()
			body := &artifactUploadInFlightBody{data: raw, gate: fileStart + 64*1024,
				entered: make(chan struct{}), release: make(chan struct{}), closed: make(chan struct{}), ctx: ctx}
			req := httptest.NewRequest(http.MethodPost, "/api/v1"+f.artifactsPath()+"/upload", body).WithContext(ctx)
			req.ContentLength = int64(len(raw))
			req.AddCookie(f.sourceCookie)
			req.Header.Set("X-EDO-Project-ID", f.ownerProject)
			req.Header.Set("Content-Type", contentType)
			response, done := httptest.NewRecorder(), make(chan struct{})
			go func() {
				defer close(done)
				f.router.ServeHTTP(response, req)
			}()
			defer func() {
				_ = body.Close()
				select {
				case <-done:
				case <-time.After(3 * time.Second):
					t.Error("来源项目上传请求没有按期退出")
				}
			}()
			select {
			case <-body.entered:
			case <-done:
				t.Fatalf("授权成功的上传没有处理到文件前缀: status=%d body=%s", response.Code, response.Body.String())
			case <-ctx.Done():
				t.Fatal("等待上传前缀超时")
			}
			if trigger == "撤销上传权限" {
				if err := f.deps.Access.SetUserRoles(t.Context(), f.sourceUserID, nil); err != nil {
					t.Fatal(err)
				}
			} else {
				cancel()
			}
			select {
			case <-done:
			case <-time.After(5 * time.Second):
				t.Fatal("取消或撤销权限后上传仍在接收文件")
			}
			if trigger == "撤销上传权限" && (response.Code != http.StatusForbidden || !strings.Contains(response.Body.String(), "permission_denied") || ctx.Err() != nil) {
				t.Fatalf("撤销权限未中止当前有效会话的上传: status=%d body=%s err=%v", response.Code, response.Body.String(), ctx.Err())
			}
			if response.Code == http.StatusCreated || !reflect.DeepEqual(snapshot(), before) {
				t.Fatalf("被中止的上传仍新增了制品或构建记录: status=%d", response.Code)
			}
		})
	}
}
