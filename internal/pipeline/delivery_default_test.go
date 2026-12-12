package pipeline

import (
	"context"
	"errors"
	"github.com/google/uuid"
	"strings"
	"testing"
	"time"

	"edo/internal/cicd"
	"edo/internal/database"
	"edo/internal/model"
)

func deliveryTestContext() context.Context {
	return database.WithDepartmentScope(context.Background(), database.DepartmentScope{ProjectID: database.DefaultProjectID(database.DefaultDepartmentID), DepartmentID: database.DefaultDepartmentID, UserID: "admin"})
}

func TestDeliveryDefaultsIsolationAndOptimisticUpdate(t *testing.T) {
	service, db, _, _ := newPipelineTestService(t)
	ctx := deliveryTestContext()
	rows, err := service.GetDeliveryDefaults(ctx)
	if err != nil || len(rows) != 4 {
		t.Fatalf("默认项不完整: %+v %v", rows, err)
	}
	var count int64
	db.Model(&model.DeliveryDefault{}).Count(&count)
	if count != 0 {
		t.Fatal("读取内置默认不应写数据库")
	}
	plan, err := service.CreateDeploymentPlan(ctx, "admin", DeploymentPlanInput{Name: "通用 Docker", Kind: model.DeploymentPlanDocker, Reusable: true, TimeoutSeconds: 600})
	if err != nil {
		t.Fatal(err)
	}
	if plan.DeploymentTargetID != "" {
		t.Fatal("可复用方案不应生成目标")
	}
	input := DeliveryDefaultInput{DeploymentPlanID: plan.ID}
	if err := service.SetDeliveryDefault(ctx, "admin", model.DeploymentPlanDocker, input); err != nil {
		t.Fatal(err)
	}
	if err := service.SetDeliveryDefault(ctx, "admin", model.DeploymentPlanDocker, input); !errors.Is(err, ErrDeliveryDefaultConflict) {
		t.Fatalf("过期版本应拒绝: %v", err)
	}
	if err := service.SetDeliveryDefault(ctx, "admin", model.DeploymentPlanKubernetes, input); !errors.Is(err, ErrInvalidDeliveryDefault) {
		t.Fatalf("错误部署类型应拒绝: %v", err)
	}
	otherProject := model.Project{ID: "another-delivery-project", DepartmentID: database.DefaultDepartmentID, Name: "另一项目", IsActive: true, CreatedAt: time.Now(), UpdatedAt: time.Now()}
	if err := db.Create(&otherProject).Error; err != nil {
		t.Fatal(err)
	}
	otherCtx := database.WithDepartmentScope(context.Background(), database.DepartmentScope{ProjectID: otherProject.ID, DepartmentID: database.DefaultDepartmentID, UserID: "admin"})
	rows, err = service.GetDeliveryDefaults(otherCtx)
	if err != nil || rows[0].Version != 0 || rows[0].DeploymentPlanID != "" {
		t.Fatalf("默认项跨项目泄漏: %+v %v", rows, err)
	}
	if err := service.SetDeliveryDefault(otherCtx, "admin", model.DeploymentPlanDocker, input); !errors.Is(err, ErrDeliveryDefaultUnavailable) {
		t.Fatalf("不应引用其他项目方案: %v", err)
	}
	if err := service.SetDeploymentPlanActive(ctx, plan.ID, false); err != nil {
		t.Fatal(err)
	}
	rows, err = service.GetDeliveryDefaults(ctx)
	if err != nil || rows[0].DeploymentAvailable {
		t.Fatalf("停用的默认方案应明确不可用: %+v %v", rows, err)
	}
}

func TestDeliveryWorkflowFourKindsCreateIndependentDrafts(t *testing.T) {
	for _, kind := range deliveryKinds {
		t.Run(string(kind), func(t *testing.T) {
			service, db, _, repositoryID := newPipelineTestService(t)
			ctx := deliveryTestContext()
			buildInput := BuildPlanInput{Name: "构建", Kind: model.BuildPlanDockerfile, DockerfilePath: "Dockerfile"}
			if kind == model.DeploymentPlanScript {
				buildInput.Kind = model.BuildPlanScript
				buildInput.Script = "printf 'app' > app.tar"
				buildInput.ArtifactPath = "app.tar"
			}
			if kind == model.DeploymentPlanKubernetes {
				authorizeRegistryTestActors(t, service, "admin")
				registry := model.ImageRegistry{ID: "delivery-registry", Name: "发布镜像仓库", Provider: model.RegistryGeneric, Endpoint: "registry.example.com", Namespace: "apps", IsActive: true}
				if err := db.WithContext(ctx).Create(&registry).Error; err != nil {
					t.Fatal(err)
				}
				buildInput.ImageRegistryID = registry.ID
			}
			build, err := service.CreateBuildPlan(ctx, "admin", buildInput)
			if err != nil {
				t.Fatal(err)
			}
			target := model.DeploymentTarget{Platform: model.DeploymentDocker, RuntimeID: "local", Name: "测试位置", RolloutTimeout: 600}
			if kind == model.DeploymentPlanKubernetes {
				target.Platform = model.DeploymentKubernetes
				target.RuntimeID = "delivery-kube"
				target.Namespace = "test"
				target.WorkloadName = "api"
				target.ContainerName = "api"
			}
			if kind == model.DeploymentPlanScript {
				target.Platform = model.DeploymentSSH
				target.RuntimeID = ""
				target.EnvironmentID = "script-env"
				target.HostID = "script-host"
			}
			targetInput := deploymentPlanTargetInput(t, service, target)
			firstPlanID, firstTargetID := "", ""
			for _, name := range []string{"delivery_first", "delivery_second"} {
				app, err := service.CreateApplication(ctx, "admin", ApplicationInput{Name: name, RepositoryID: repositoryID, EmptyWorkflow: true})
				if err != nil {
					t.Fatal(err)
				}
				if len(app.Workflows) != 0 {
					t.Fatal("配置发布流程前不应生成含糊流水线")
				}
				result, err := service.CreateDeliveryWorkflow(ctx, app.ID, "admin", DeliveryWorkflowInput{Kind: kind, BuildPlanID: build.ID, Target: *targetInput})
				if err != nil {
					t.Fatal(err)
				}
				if result.Workflow.IsActive || result.Workflow.WorkflowTemplateID != "" || result.Workflow.ApplicationID != app.ID {
					t.Fatalf("应该创建独立草稿: %+v", result.Workflow)
				}
				needsRegistry := kind == model.DeploymentPlanKubernetes || model.RequiresDeploymentRegistry(kind)
				if kind != model.DeploymentPlanScript && !needsRegistry && !result.Valid {
					t.Fatalf("创建的流程无效: %+v", result.Issues)
				}
				if kind == model.DeploymentPlanScript && result.Valid {
					t.Fatal("示例脚本不能直接启用")
				}
				tasks := workflowTasks(result.Workflow.Stages)
				if len(tasks) != 2 || tasks[0].Config.BuildPlanID != build.ID {
					t.Fatalf("构建未绑定: %+v", tasks)
				}
				plan, err := deliveryTestPlan(t, service, ctx, tasks[1].Config.DeploymentPlanID)
				if err != nil {
					t.Fatal(err)
				}
				if plan.Kind != kind || plan.DeploymentTargetID == "" || plan.DeploymentTargetID == firstTargetID || plan.ID == firstPlanID {
					t.Fatalf("应用应拥有独立方案和目标: %+v", plan)
				}
				firstPlanID, firstTargetID = plan.ID, plan.DeploymentTargetID
				if kind == model.DeploymentPlanKubernetes && (plan.ExecutionConfig == nil || plan.ExecutionConfig.Kubernetes == nil || plan.ExecutionConfig.Kubernetes.CPURequest != "200m" || plan.ExecutionConfig.DeploymentInputVersion != 1) {
					t.Fatal("从通用默认创建的应用方案丢失了 Kubernetes 执行配置")
				}
				if kind != model.DeploymentPlanScript {
					if needsRegistry {
						if result.Valid || !hasWorkflowIssue(result.Issues, "missing_deployment_registry") {
							t.Fatal("未保存部署仓库的生成草稿不应有效")
						}
						selected := savedRegistryExecutionForTest(t, service, build.ID)
						if kind == model.DeploymentPlanKubernetes {
							// 选用方案后镜像绑定归当前部署阶段，修改库方案不再同步已有流水线。
							for i := range result.Workflow.Stages {
								for j := range result.Workflow.Stages[i].Tasks {
									node := &result.Workflow.Stages[i].Tasks[j]
									if node.Type != model.WorkflowNodeDeploy {
										continue
									}
									if node.Config.DeploymentOverride == nil {
										node.Config.DeploymentOverride = &model.WorkflowDeploymentOverride{}
									}
									node.Config.DeploymentOverride.DeploymentRegistryID = overrideTestPointer(selected.DeploymentRegistryID)
									node.Config.DeploymentOverride.DeploymentInputVersion = overrideTestPointer(1)
									node.Config.DeploymentOverride.DeploymentInputs = overrideTestPointer([]model.DeploymentInput{{Kind: "registry", RegistryID: selected.DeploymentRegistryID, Image: "api", Tag: "v1"}})
								}
							}
						} else {
							plan.ExecutionConfig = selected
							if err := db.Save(plan).Error; err != nil {
								t.Fatal(err)
							}
						}
						authorizeRegistryTestActors(t, service, "admin")
					}
					saved, err := service.SaveApplicationWorkflow(ctx, app.ID, result.Workflow.ID, "admin", WorkflowInput{Name: result.Workflow.Name, Revision: result.Workflow.Revision, SchemaVersion: model.WorkflowSchemaVersion, Source: result.Workflow.Source, Stages: result.Workflow.Stages, Activate: true})
					if err != nil {
						t.Fatal(err)
					}
					app, err = service.FindApplication(ctx, app.ID)
					if err != nil {
						t.Fatal(err)
					}
					run, err := service.newResolvedWorkflowRun(ctx, app, saved.Workflow, saved.Workflow.Source, "manual", "refs/heads/main", strings.Repeat("a", 40), "admin", "", time.Now())
					if err != nil {
						t.Fatal(err)
					}
					snap, err := parseWorkflowSnapshot(run)
					if err != nil {
						t.Fatal(err)
					}
					expectedPlanID := plan.ID
					if kind == model.DeploymentPlanKubernetes {
						expectedPlanID, _ = model.InlineDeploymentIdentity(saved.Workflow.ID, "deploy")
						if snap.DeploymentPlans["deploy"].SourcePlanID != plan.ID || snap.DeploymentPlans["deploy"].Kubernetes.CPURequest != "200m" {
							t.Fatal("阶段独立配置没有保留准确来源与初始资源")
						}
					}
					if snap.DeploymentPlans["deploy"].ID != expectedPlanID || snap.DeploymentTargets["deploy"].ID != plan.DeploymentTargetID {
						t.Fatal("运行未冻结独立部署配置")
					}
				}
			}
			for _, value := range []any{&model.PipelineRun{}, &model.DeploymentRecord{}, &model.Job{}} {
				var count int64
				if err := db.Model(value).Count(&count).Error; err != nil || count != 0 {
					t.Fatalf("配置流程不应触发运行: %T %d %v", value, count, err)
				}
			}
		})
	}
}

func TestDeliveryWorkflowExplicitRegistryCreatesReadyDraft(t *testing.T) {
	for _, kind := range []model.DeploymentPlanKind{model.DeploymentPlanDocker, model.DeploymentPlanCompose, model.DeploymentPlanKubernetes} {
		t.Run(string(kind), func(t *testing.T) {
			service, _, _, repositoryID := newPipelineTestService(t)
			ctx := deliveryTestContext()
			authorizeRegistryTestActors(t, service, "admin")
			registry := createTestImageRegistry(t, service, "发布仓库")
			build, err := service.CreateBuildPlan(ctx, "admin", BuildPlanInput{Name: "构建", Kind: model.BuildPlanDockerfile, DockerfilePath: "Dockerfile", ImageRegistryID: registry.ID, Platform: "linux/amd64"})
			if err != nil {
				t.Fatal(err)
			}
			app, err := service.CreateApplication(ctx, "admin", ApplicationInput{Name: "delivery_first", RepositoryID: repositoryID, EmptyWorkflow: true})
			if err != nil {
				t.Fatal(err)
			}
			target := model.DeploymentTarget{Platform: model.DeploymentDocker, RuntimeID: "local", Name: "测试位置", RolloutTimeout: 600}
			input := DeliveryWorkflowInput{Kind: kind, BuildPlanID: build.ID, DeploymentRegistryID: registry.ID}
			if kind == model.DeploymentPlanKubernetes {
				target.Platform, target.RuntimeID, target.Namespace = model.DeploymentKubernetes, "delivery-kube", "test"
				target.WorkloadName, target.ContainerName = "api", "api"
				input.DeploymentRegistryID = createTestImageRegistry(t, service, "部署仓库").ID
				input.DeploymentImage, input.DeploymentTag = "manual/image", "${EDO_IMAGE_TAG}"
			}
			input.Target = *deploymentPlanTargetInput(t, service, target)
			result, err := service.CreateDeliveryWorkflow(ctx, app.ID, "admin", input)
			if err != nil {
				t.Fatal(err)
			}
			if !result.Valid || result.Workflow.IsActive {
				t.Fatalf("明确选择仓库后应生成可启用的草稿: %+v", result.Issues)
			}
			deploy := workflowTasks(result.Workflow.Stages)[1]
			plan, err := deliveryTestPlan(t, service, ctx, deploy.Config.DeploymentPlanID)
			if err != nil {
				t.Fatal(err)
			}
			if kind == model.DeploymentPlanKubernetes {
				override := deploy.Config.DeploymentOverride
				if override == nil || override.DeploymentRegistryID == nil || *override.DeploymentRegistryID != input.DeploymentRegistryID || override.DeploymentInputs == nil || len(*override.DeploymentInputs) != 1 {
					t.Fatal("缺少 Kubernetes 阶段独立镜像配置")
				}
				image := (*override.DeploymentInputs)[0]
				if image.Image != input.DeploymentImage || image.Tag != input.DeploymentTag || image.RegistryID != input.DeploymentRegistryID || plan.ExecutionConfig.Kubernetes == nil || plan.ExecutionConfig.DeploymentRegistryID != "" || len(plan.ExecutionConfig.DeploymentInputs) != 0 {
					t.Fatal("未保留阶段的镜像、Tag 或标准工作负载模板")
				}
			} else if plan.ExecutionConfig == nil || plan.ExecutionConfig.DeploymentRegistryID != input.DeploymentRegistryID {
				t.Fatal("独立部署方案没有保存仓库")
			}
			saved, err := service.SaveApplicationWorkflow(ctx, app.ID, result.Workflow.ID, "admin", WorkflowInput{Name: result.Workflow.Name, Revision: result.Workflow.Revision, SchemaVersion: model.WorkflowSchemaVersion, Source: result.Workflow.Source, Stages: result.Workflow.Stages, Activate: true})
			if err != nil {
				t.Fatal(err)
			}
			run, err := service.newResolvedWorkflowRun(ctx, app, saved.Workflow, saved.Workflow.Source, "manual", "refs/heads/main", strings.Repeat("a", 40), "admin", "", time.Now())
			if err != nil {
				t.Fatal(err)
			}
			snapshot, err := parseWorkflowSnapshot(run)
			if err != nil {
				t.Fatal(err)
			}
			if snapshot.BuildPlans["build"].ImageRegistryID != registry.ID || snapshot.BuildPlans["build"].Platform != build.Platform || workflowTasks(snapshot.Stages)[1].Config.DeploymentRegistryID != input.DeploymentRegistryID {
				t.Fatal("运行未保留独立的构建仓库、平台和部署仓库")
			}
		})
	}
}

func TestDeliveryWorkflowRejectsUnavailableRegistryBeforeWriting(t *testing.T) {
	service, db, _, repositoryID := newPipelineTestService(t)
	ctx := deliveryTestContext()
	authorizeRegistryTestActors(t, service, "admin")
	registry := createTestImageRegistry(t, service, "项目仓库")
	disabled := createTestImageRegistry(t, service, "停用仓库")
	if err := db.Model(disabled).Update("is_active", false).Error; err != nil {
		t.Fatal(err)
	}
	foreign := createTestImageRegistry(t, service, "其他项目仓库")
	if err := db.Model(foreign).Update("project_id", uuid.NewString()).Error; err != nil {
		t.Fatal(err)
	}
	build, err := service.CreateBuildPlan(ctx, "admin", BuildPlanInput{Name: "构建", Kind: model.BuildPlanDockerfile, DockerfilePath: "Dockerfile", ImageRegistryID: registry.ID})
	if err != nil {
		t.Fatal(err)
	}
	app, err := service.CreateApplication(ctx, "admin", ApplicationInput{Name: "delivery_guard", RepositoryID: repositoryID, EmptyWorkflow: true})
	if err != nil {
		t.Fatal(err)
	}
	target := deploymentPlanTargetInput(t, service, model.DeploymentTarget{Platform: model.DeploymentDocker, RuntimeID: "local", Name: "测试位置", RolloutTimeout: 600})
	for _, test := range []struct {
		name, actor, registry, image, tag string
		kind                              model.DeploymentPlanKind
		want                              error
	}{
		{"跨项目", "admin", foreign.ID, "", "", model.DeploymentPlanDocker, ErrDeploymentRegistryUnavailable},
		{"停用", "admin", disabled.ID, "api", "v1", model.DeploymentPlanKubernetes, ErrDeploymentRegistryUnavailable},
		{"无权使用", "not-authorized", registry.ID, "", "", model.DeploymentPlanDocker, cicd.ErrExecutionAuthorization},
		{"缺少镜像", "admin", registry.ID, "", "v1", model.DeploymentPlanKubernetes, ErrDeploymentInputs},
		{"缺少版本", "admin", registry.ID, "api", "", model.DeploymentPlanKubernetes, ErrDeploymentInputs},
		{"镜像格式", "admin", registry.ID, "api:v1", "v1", model.DeploymentPlanKubernetes, ErrDeploymentInputs},
	} {
		t.Run(test.name, func(t *testing.T) {
			_, err := service.CreateDeliveryWorkflow(ctx, app.ID, test.actor, DeliveryWorkflowInput{
				Kind: test.kind, BuildPlanID: build.ID, Target: *target,
				DeploymentRegistryID: test.registry, DeploymentImage: test.image, DeploymentTag: test.tag,
			})
			if !errors.Is(err, test.want) {
				t.Fatalf("期望 %v，实际 %v", test.want, err)
			}
		})
	}
	for _, resource := range []any{&model.DeploymentPlan{}, &model.DeploymentTarget{}, &model.ReleaseWorkflow{}} {
		var count int64
		if err := db.WithContext(ctx).Model(resource).Count(&count).Error; err != nil || count != 0 {
			t.Fatalf("无效选择不应创建部署资源: %T %d %v", resource, count, err)
		}
	}
}

func TestDeliveryCustomDefaultCopiesRulesWithoutOriginalTarget(t *testing.T) {
	service, db, _, repositoryID := newPipelineTestService(t)
	ctx := deliveryTestContext()
	build, err := service.CreateBuildPlan(ctx, "admin", BuildPlanInput{Name: "构建", Kind: model.BuildPlanDockerfile, DockerfilePath: "Dockerfile"})
	if err != nil {
		t.Fatal(err)
	}
	originalTarget := deploymentPlanTargetInput(t, service, model.DeploymentTarget{Name: "旧应用位置", Platform: model.DeploymentDocker, RuntimeID: "local", WorkloadName: "old_app", RolloutTimeout: 300})
	original, err := service.CreateDeploymentPlan(ctx, "admin", DeploymentPlanInput{Name: "自定义 Docker 规则", Kind: model.DeploymentPlanDocker, ExecutionConfig: savedRegistryExecutionForTest(t, service, build.ID), DeploymentTarget: originalTarget, TimeoutSeconds: 300})
	if err != nil {
		t.Fatal(err)
	}
	definition, _ := BuiltinDelivery(model.DeploymentPlanDocker)
	definition.Stages[0].Tasks[0].Config.BuildPlanID = build.ID
	definition.Stages[1].Tasks[0].Config.DeploymentPlanID = original.ID
	template, err := service.CreateWorkflowTemplate(ctx, "admin", WorkflowTemplateInput{WorkflowInput: WorkflowInput{Name: "自定义发布流程", SchemaVersion: model.WorkflowSchemaVersion, Source: definition.Source, Stages: definition.Stages, Activate: true}})
	if err != nil {
		t.Fatal(err)
	}
	if err := service.SetDeliveryDefault(ctx, "admin", model.DeploymentPlanDocker, DeliveryDefaultInput{WorkflowTemplateID: template.WorkflowTemplate.ID, DeploymentPlanID: original.ID}); err != nil {
		t.Fatal(err)
	}
	app, err := service.CreateApplication(ctx, "admin", ApplicationInput{Name: "default_copy_app", RepositoryID: repositoryID, EmptyWorkflow: true})
	if err != nil {
		t.Fatal(err)
	}
	nextTarget := *originalTarget
	nextTarget.WorkloadName = ""
	result, err := service.CreateDeliveryWorkflow(ctx, app.ID, "admin", DeliveryWorkflowInput{Kind: model.DeploymentPlanDocker, BuildPlanID: build.ID, Target: nextTarget, ExpectedDefaultVersion: 1})
	if err != nil {
		t.Fatal(err)
	}
	planID := workflowTasks(result.Workflow.Stages)[1].Config.DeploymentPlanID
	plan, err := deliveryTestPlan(t, service, ctx, planID)
	if err != nil {
		t.Fatal(err)
	}
	if plan.DeploymentTargetID == original.DeploymentTargetID || plan.DeploymentTarget.WorkloadName != "" || plan.TimeoutSeconds != 300 || result.Workflow.Name != "自定义发布流程" {
		t.Fatalf("默认规则复制了旧目标或丢失自定义配置: %+v", plan)
	}
	if err := service.SetDeliveryDefault(ctx, "admin", model.DeploymentPlanDocker, DeliveryDefaultInput{ExpectedVersion: 1}); err != nil {
		t.Fatal(err)
	}
	unchanged, err := service.GetApplicationWorkflow(ctx, app.ID, result.Workflow.ID)
	if err != nil || workflowTasks(unchanged.Workflow.Stages)[1].Config.DeploymentPlanID != planID || unchanged.Workflow.Revision != 1 {
		t.Fatal("切换默认改写了已有流水线")
	}
	if _, err := service.CreateDeliveryWorkflow(ctx, app.ID, "admin", DeliveryWorkflowInput{Kind: model.DeploymentPlanDocker, BuildPlanID: build.ID, Target: nextTarget, ExpectedDefaultVersion: 1}); !errors.Is(err, ErrDeliveryDefaultConflict) {
		t.Fatalf("旧默认版本应拒绝: %v", err)
	}
	var before, after int64
	db.Model(&model.DeploymentPlan{}).Count(&before)
	// 固定主机不受分组删除影响；真实无效目标应使用已移出当前部门的准确主机。
	if err := db.Model(&model.Host{}).Where("uuid = ?", nextTarget.HostID).Update("department_id", uuid.NewString()).Error; err != nil {
		t.Fatal(err)
	}
	if _, err := service.CreateDeliveryWorkflow(ctx, app.ID, "admin", DeliveryWorkflowInput{Kind: model.DeploymentPlanDocker, BuildPlanID: build.ID, Target: nextTarget, ExpectedDefaultVersion: 2}); err == nil {
		t.Fatal("无效目标应拒绝")
	}
	db.Model(&model.DeploymentPlan{}).Count(&after)
	if before != after {
		t.Fatal("失败创建残留部署方案")
	}
}

func deliveryTestPlan(t *testing.T, s *Service, ctx context.Context, id string) (*model.DeploymentPlan, error) {
	t.Helper()
	var plan model.DeploymentPlan
	err := s.db.WithContext(ctx).Preload("DeploymentTarget").First(&plan, "uuid = ?", id).Error
	return &plan, err
}

func TestReusableDeploymentPlanCanActivatePublicTemplateButNotApplication(t *testing.T) {
	service, _, _, repositoryID := newPipelineTestService(t)
	ctx := deliveryTestContext()
	build, err := service.CreateBuildPlan(ctx, "admin", BuildPlanInput{Name: "构建", Kind: model.BuildPlanDockerfile, DockerfilePath: "Dockerfile"})
	if err != nil {
		t.Fatal(err)
	}
	plan, err := service.CreateDeploymentPlan(ctx, "admin", DeploymentPlanInput{Name: "通用规则", Kind: model.DeploymentPlanDocker, ExecutionConfig: savedRegistryExecutionForTest(t, service, build.ID), Reusable: true, TimeoutSeconds: 300})
	if err != nil {
		t.Fatal(err)
	}
	definition, _ := BuiltinDelivery(model.DeploymentPlanDocker)
	definition.Stages[0].Tasks[0].Config.BuildPlanID = build.ID
	definition.Stages[1].Tasks[0].Config.DeploymentPlanID = plan.ID
	template, err := service.CreateWorkflowTemplate(ctx, "admin", WorkflowTemplateInput{WorkflowInput: WorkflowInput{Name: "通用发布编排", SchemaVersion: model.WorkflowSchemaVersion, Source: definition.Source, Stages: definition.Stages, Activate: true}})
	if err != nil || !template.Valid {
		t.Fatalf("公共方案应允许通用规则: %+v %v", template, err)
	}
	app, err := service.CreateApplication(ctx, "admin", ApplicationInput{Name: "unbound_target", RepositoryID: repositoryID})
	if err != nil {
		t.Fatal(err)
	}
	result, err := service.SaveApplicationWorkflow(ctx, app.ID, app.Workflows[0].ID, "admin", WorkflowInput{Name: app.Workflows[0].Name, Revision: app.Workflows[0].Revision, SchemaVersion: model.WorkflowSchemaVersion, Source: definition.Source, Stages: definition.Stages, Activate: true})
	if !errors.Is(err, ErrInvalidWorkflow) || result == nil || result.Valid {
		t.Fatalf("应用缺少具体运行位置时不得启用: %+v %v", result, err)
	}
}
