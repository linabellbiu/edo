package deployment

import (
	"context"
	"edo/internal/database"
	"edo/internal/model"
	"errors"
	"github.com/google/uuid"
	"gorm.io/gorm"
	"testing"
)

func enableInfrastructurePolicy(t *testing.T, db *gorm.DB, project string) {
	t.Helper()
	if e := db.Create(&model.ProjectInfrastructureAuthorization{ID: uuid.NewString(), ProjectID: project, Revision: 1, UpdatedBy: "operator"}).Error; e != nil {
		t.Fatal(e)
	}
}
func TestInfrastructureAuthorizationGuardsSavedTarget(t *testing.T) {
	service, db, runtime := newDeploymentTestService(t)
	project := database.DefaultProjectID(database.DefaultDepartmentID)
	ctx := database.WithDepartmentScope(t.Context(), database.DepartmentScope{ProjectID: project, DepartmentID: database.DefaultDepartmentID, UserID: "operator"})
	enableInfrastructurePolicy(t, db, project)
	input := TargetInput{Name: "项目目标", Platform: model.DeploymentDocker, HostID: dockerTestHostID, RuntimeID: runtime, WorkloadName: "app"}
	if _, e := service.CreateTarget(ctx, "operator", input); !errors.Is(e, ErrInvalidTarget) {
		t.Fatalf("保存目标未检查项目grant: %v", e)
	}
	if e := db.Create(&model.ProjectInfrastructureHostGrant{ID: uuid.NewString(), ProjectID: project, HostID: dockerTestHostID}).Error; e != nil {
		t.Fatal(e)
	}
	target, e := service.CreateTarget(ctx, "operator", input)
	if e != nil {
		t.Fatal(e)
	}
	if e = db.Where("project_id = ?", project).Delete(&model.ProjectInfrastructureHostGrant{}).Error; e != nil {
		t.Fatal(e)
	}
	input.Name = "撤权后的修改"
	if _, e = service.UpdateTarget(ctx, target.ID, input); !errors.Is(e, ErrInvalidTarget) {
		t.Fatalf("撤权后仍可保存: %v", e)
	}
	var stored model.DeploymentTarget
	if e = db.WithContext(ctx).First(&stored, "uuid = ?", target.ID).Error; e != nil || stored.Name != "项目目标" {
		t.Fatalf("拒绝仍修改目标: %v %+v", e, stored)
	}
}
func TestInfrastructureAuthorizationRejectsQueuedAndPostClaimExecution(t *testing.T) {
	for _, afterClaim := range []bool{false, true} {
		t.Run(map[bool]string{false: "排队期间撤权", true: "取得目标锁后撤权"}[afterClaim], func(t *testing.T) {
			f := newKubernetesRollbackFixture(t, model.DeploymentQueued)
			enableInfrastructurePolicy(t, f.db, f.source.ProjectID)
			if afterClaim {
				if e := f.db.Create(&model.ProjectInfrastructureClusterGrant{ID: uuid.NewString(), ProjectID: f.source.ProjectID, ClusterID: f.source.RuntimeID, Namespaces: []string{f.source.Namespace}}).Error; e != nil {
					t.Fatal(e)
				}
				const callback = "test:revoke_infrastructure_after_claim"
				if e := f.db.Callback().Update().After("gorm:update").Register(callback, func(tx *gorm.DB) {
					if tx.Statement.Table != "deployment_records" {
						return
					}
					updates, ok := tx.Statement.Dest.(map[string]any)
					if !ok || updates["status"] != model.DeploymentRunning {
						return
					}
					if e := tx.Session(&gorm.Session{NewDB: true}).Where("project_id = ?", f.source.ProjectID).Delete(&model.ProjectInfrastructureClusterGrant{}).Error; e != nil {
						tx.AddError(e)
					}
				}); e != nil {
					t.Fatal(e)
				}
				t.Cleanup(func() { _ = f.db.Callback().Update().Remove(callback) })
			}
			e := f.service.Run(deploymentExecutionTestContext(f.source.ProjectID), f.source.ID)
			if !errors.Is(e, ErrExecutionAuthorization) || f.writes != 0 {
				t.Fatalf("已撤销基础设施授权仍执行: %v writes=%d", e, f.writes)
			}
			var stored model.DeploymentRecord
			if e = f.db.First(&stored, "uuid = ?", f.source.ID).Error; e != nil || stored.Status != model.DeploymentFailed || stored.ErrorCode != "deployment_authorization_revoked" {
				t.Fatalf("撤权未真实失败: %v %+v", e, stored)
			}
		})
	}
}
func TestInfrastructureAuthorizationRejectsCurrentInstanceWrite(t *testing.T) {
	f := newRuntimeAuthorizationFixture(t, model.DeploymentSSH)
	enableInfrastructurePolicy(t, f.db, f.record.ProjectID)
	if _, e := f.service.ControlRuntime(f.ctx, f.record.ID, "operator", RuntimeControlInput{Action: "restart"}); !errors.Is(e, ErrExecutionAuthorization) {
		t.Fatalf("撤权后实例重启仍允许: %v", e)
	}
	if f.runner.input.HostID != "" {
		t.Fatal("撤权后实际调用了主机脚本")
	}
	var stored model.DeploymentRecord
	if e := f.db.WithContext(context.Background()).First(&stored, "uuid = ?", f.record.ID).Error; e != nil || stored.Status != model.DeploymentSucceeded {
		t.Fatalf("撤权改写既有运行历史: %v %+v", e, stored)
	}
}
