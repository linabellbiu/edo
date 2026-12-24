package pipeline

import (
	"context"
	"errors"
	"testing"

	"edo/internal/access"
	"edo/internal/artifact"
	"edo/internal/cicd"
	"edo/internal/database"
	"edo/internal/model"
	"edo/internal/repository"
)

func TestApplicationBuildRequiresSourceProjectAndRejectsLegacyDelegation(t *testing.T) {
	for _, change := range []string{"来源项目执行", "有效分配", "提交代码版本前撤销分配", "撤销分配", "撤销后重新分配", "撤销目标项目执行权限", "撤销目标项目应用读权限"} {
		t.Run(change, func(t *testing.T) {
			service, db, secrets, repositoryID := newPipelineTestService(t)
			const ref = "refs/heads/main"
			const commit = "0123456789abcdef0123456789abcdef01234567"
			service.repositories = repository.NewService(db, secrets, nil, secretBuildCheckoutStub{
				buildExecutorCheckoutStub: buildExecutorCheckoutStub{files: map[string]string{"source.txt": "build source"}},
				refs:                      repository.RefResult{Branches: []repository.GitRef{{Name: "main", SHA: commit}}},
			})
			service.scriptRunner = buildExecutorScriptRunner{}
			store, err := artifact.NewService(db, t.TempDir(), 1024*1024, service.logger)
			if err != nil {
				t.Fatal(err)
			}
			service.ConfigureArtifacts(store)
			const owner = "application-owner"
			sourceScope := database.DepartmentScope{UserID: owner, ProjectID: database.DefaultProjectID(database.DefaultDepartmentID), DepartmentID: database.DefaultDepartmentID}
			sourceContext := database.WithDepartmentScope(context.Background(), sourceScope)
			plan, err := service.CreateBuildPlan(sourceContext, owner, BuildPlanInput{
				Name: "原项目脚本构建", Kind: model.BuildPlanScript, Script: "printf result > result.txt",
				WorkingDirectory: ".", ArtifactPath: "result.txt", RuntimeImage: model.DefaultRuntimeImage, TimeoutSeconds: 30,
			})
			if err != nil {
				t.Fatal(err)
			}
			app, err := service.CreateApplication(sourceContext, owner, ApplicationInput{Name: "shared_application", RepositoryID: repositoryID})
			if err != nil {
				t.Fatal(err)
			}
			trigger := model.WorkflowNode{ID: "source", Type: model.WorkflowNodeTrigger, Name: "源码", Config: model.WorkflowNodeConfig{Branch: "main", Events: []string{"manual"}}}
			task := model.WorkflowNode{ID: "build", Type: model.WorkflowNodeBuild, Name: "构建", Config: model.WorkflowNodeConfig{BuildPlanID: plan.ID}}
			saved, err := service.SaveApplicationWorkflow(sourceContext, app.ID, app.Workflow.ID, owner, WorkflowInput{
				SchemaVersion: model.WorkflowSchemaVersion, Name: app.Workflow.Name, Revision: app.Workflow.Revision, Activate: true,
				Source: trigger, Stages: []model.WorkflowStage{{ID: "build-stage", Name: "构建", Tasks: []model.WorkflowNode{task}}},
			})
			if err != nil || !saved.Valid {
				t.Fatalf("启用原项目流水线失败: %v", err)
			}
			department := model.Department{ID: "shared-build-target-department", Name: "目标部门", IsActive: true}
			target := model.Project{ID: "shared-build-target-project", DepartmentID: department.ID, Name: "目标项目", IsActive: true}
			actor := model.User{ID: "shared-build-operator", Username: "shared_build_operator", DepartmentID: department.ID, IsActive: true}
			role := model.Role{ID: "shared-build-execute-role", Name: "shared_build_execute", DisplayName: "目标项目构建角色"}
			member := model.ProjectMember{ProjectID: target.ID, UserID: actor.ID}
			memberRole := model.UserRole{UserID: actor.ID, RoleID: role.ID}
			permission := model.RolePermission{RoleID: role.ID, Permission: "pipeline_run.execute"}
			readPermission := model.RolePermission{RoleID: role.ID, Permission: "application.read"}
			assignment := model.ApplicationProjectAssignment{ID: "original-application-assignment", ApplicationID: app.ID, TargetProjectID: target.ID, CreatedBy: owner}
			for _, row := range []any{&department, &target, &actor, &role, &memberRole, &member, &permission, &readPermission, &assignment} {
				if err := db.Create(row).Error; err != nil {
					t.Fatal(err)
				}
			}
			accessService, err := access.NewService(db)
			if err != nil {
				t.Fatal(err)
			}
			service.ConfigureDeliveryAccess(accessService)
			ownerWorker := database.WithDepartmentScope(context.Background(), database.DepartmentScope{ProjectID: app.ProjectID, DepartmentID: app.DepartmentID})
			if _, err := access.FreshProjectPermissions(db, ownerWorker, actor.ID, app.ProjectID); !errors.Is(err, access.ErrAccessDelegationDenied) {
				t.Fatalf("测试操作者不应有原项目权限: %v", err)
			}
			sourceScope.UserID = actor.ID
			request := access.WithApplicationExecutionAccess(database.WithDepartmentScope(context.Background(), sourceScope), access.ApplicationExecutionAccess{
				ProjectID: target.ID, AssignmentID: assignment.ID, ApplicationID: app.ID,
			})
			if _, err := service.PrepareWorkflowRun(request, app.ID, saved.Workflow.ID, actor.ID); !errors.Is(err, cicd.ErrExecutionAuthorization) {
				t.Fatalf("目标项目不能发起来源构建: %v", err)
			}
			// 由原项目成员创建正常运行，再填入历史运行保存的分配身份，模拟升级前已入队的任务。
			if err := db.Create(&model.User{ID: owner, Username: "source_builder", DepartmentID: app.DepartmentID, IsActive: true, IsSuperuser: true}).Error; err != nil {
				t.Fatal(err)
			}
			run, err := service.PrepareWorkflowRun(sourceContext, app.ID, saved.Workflow.ID, owner)
			if err != nil || run.AccessProjectID != "" || run.ApplicationProjectAssignmentID != "" {
				t.Fatalf("来源项目应独立创建运行: %+v %v", run, err)
			}
			legacy := func() {
				t.Helper()
				if err := db.Model(&model.PipelineRun{}).Where("uuid = ?", run.ID).Updates(map[string]any{"created_by": actor.ID, "access_project_id": target.ID, "application_project_assignment_id": assignment.ID}).Error; err != nil {
					t.Fatal(err)
				}
			}
			if change == "提交代码版本前撤销分配" {
				legacy()
				if err := db.Delete(&model.ApplicationProjectAssignment{}, "uuid = ?", assignment.ID).Error; err != nil {
					t.Fatal(err)
				}
				if _, err := service.ExecuteRunSelection(request, run.ID, actor.ID, ref, commit, trigger.ID, ""); !errors.Is(err, cicd.ErrExecutionAuthorization) {
					t.Fatalf("撤销后仍能提交待选版本运行: %v", err)
				}
				var jobs int64
				if err := db.Model(&model.Job{}).Count(&jobs).Error; err != nil || jobs != 0 {
					t.Fatalf("撤销后仍投递执行: jobs=%d err=%v", jobs, err)
				}
				return
			}
			run, err = service.ExecuteRunSelection(sourceContext, run.ID, owner, ref, commit, trigger.ID, "")
			if err != nil || run.Status != model.PipelineRunRunning || run.ExecutionJobID == "" || run.ProjectID != app.ProjectID || run.CreatedBy != owner {
				t.Fatalf("来源项目未按原资源和实际身份开始构建: run=%+v err=%v", run, err)
			}
			if change != "来源项目执行" {
				legacy()
			}
			if change == "撤销分配" || change == "撤销后重新分配" {
				if err := db.Delete(&model.ApplicationProjectAssignment{}, "uuid = ?", assignment.ID).Error; err != nil {
					t.Fatal(err)
				}
				if change == "撤销后重新分配" {
					if err := db.Create(&model.ApplicationProjectAssignment{ID: "replacement-assignment", ApplicationID: app.ID, TargetProjectID: target.ID, CreatedBy: owner}).Error; err != nil {
						t.Fatal(err)
					}
				}
			} else if change == "撤销目标项目执行权限" {
				if err := db.Delete(&model.RolePermission{}, "role_id = ? AND permission = ?", role.ID, permission.Permission).Error; err != nil {
					t.Fatal(err)
				}
			} else if change == "撤销目标项目应用读权限" {
				if err := db.Delete(&model.RolePermission{}, "role_id = ? AND permission = ?", role.ID, readPermission.Permission).Error; err != nil {
					t.Fatal(err)
				}
			}
			err = service.ExecuteBuildTask(ownerWorker, BuildTaskPayload{PipelineRunID: run.ID, WorkflowNodeID: task.ID}, run.ExecutionJobID)
			var stored model.PipelineRun
			if readErr := db.First(&stored, "uuid = ?", run.ID).Error; readErr != nil {
				t.Fatal(readErr)
			}
			if change != "来源项目执行" {
				if !errors.Is(err, cicd.ErrExecutionAuthorization) || stored.Status != model.PipelineRunFailed || stored.ArtifactID != "" {
					t.Fatalf("撤销后运行没有拒绝执行: status=%s artifact=%s err=%v", stored.Status, stored.ArtifactID, err)
				}
				if change == "撤销后重新分配" {
					newRequest := access.WithApplicationExecutionAccess(request, access.ApplicationExecutionAccess{
						ProjectID: target.ID, AssignmentID: "replacement-assignment", ApplicationID: app.ID,
					})
					retried, retryErr := service.RetryRun(newRequest, stored.ID, actor.ID)
					if retryErr == nil || retried != nil {
						t.Fatalf("重新分配不能授权跨项目重试: run=%+v err=%v", retried, retryErr)
					}
				}
				return
			}
			if err != nil || stored.Status != model.PipelineRunSucceeded || stored.ArtifactID == "" {
				t.Fatalf("原项目构建未成功登记制品: status=%s artifact=%s err=%v", stored.Status, stored.ArtifactID, err)
			}
			produced, err := store.Find(ownerWorker, stored.ArtifactID)
			if err != nil || produced.ProjectID != app.ProjectID || produced.DepartmentID != app.DepartmentID || produced.ApplicationID != app.ID {
				t.Fatalf("制品未保留准确归属: artifact=%+v err=%v", produced, err)
			}
			var build model.BuildRun
			if err := db.First(&build, "uuid = ?", produced.BuildRunID).Error; err != nil || build.ProjectID != app.ProjectID || build.BuildPlanID != plan.ID || build.RepositoryID != repositoryID || build.CreatedBy != owner {
				t.Fatalf("构建记录未保留原项目绑定和实际操作者: build=%+v err=%v", build, err)
			}
		})
	}
}
