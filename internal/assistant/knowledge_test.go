package assistant

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"edo/internal/model"
)

func TestManualKnowledgeRecognizesQuestionsAndProvidesMenuPaths(t *testing.T) {
	tests := []struct {
		name, query, id, path string
	}{
		{name: "onboarding", query: "第一次用，怎么部署应用？", id: "delivery", path: "/applications"},
		{name: "install mirror", query: "单机启动时拉取超时，怎么换国内镜像源？", id: "install", path: "/"},
		{name: "queue", query: "构建机明明在线，为什么还在排队？", id: "agents", path: "/settings"},
		{name: "registration", query: "怎么接入独立构建机？", id: "agent_setup", path: "/settings"},
		{name: "cluster", query: "如何添加集群", id: "clusters", path: "/hosts?view=clusters"},
		{name: "assistant", query: "助手设置里提示模型连接失败", id: "assistant", path: "/settings"},
		{name: "kit position", query: "拖动 Ask Kit 为什么会回弹", id: "kit_preferences", path: "/settings"},
		{name: "responses", query: "只支持 Responses 怎么配置", id: "assistant", path: "/settings"},
		{name: "checkout", query: "私有仓库检出失败应该检查什么", id: "repositories", path: "/repositories"},
		{name: "trigger", query: "推送代码后为什么没触发流水线", id: "trigger", path: "/pipeline-plans"},
		{name: "logs", query: "上次构建失败的运行日志在哪看？", id: "runs", path: "/release-plans?view=runs"},
		{name: "monitor", query: "怎么查平台的系统日志和监控？", id: "monitor", path: "/system-monitor"},
		{name: "pod", query: "K8S的Pod一直CrashLoopBackOff", id: "kubernetes", path: "/kubernetes?view=workloads"},
		{name: "registry", query: "ImagePullBackOff 是什么原因", id: "registries", path: "/image-registries"},
		{name: "pipeline", query: "怎么创建流水线", id: "pipeline", path: "/pipeline-plans"},
		{name: "roles", query: "如何创建角色并选择权限", id: "roles", path: "/access?view=roles"},
		{name: "cert", query: "本地证书怎么自动续期", id: "domain_certificates", path: "/domains"},
		{name: "approval", query: "发布计划审批怎么操作", id: "approval", path: "/release-plans?view=runs"},
		{name: "login", query: "暂时无法读取登录状态", id: "login", path: "/"},
		{name: "repository token", query: "Gitee 私有仓库怎么接入", id: "repositories", path: "/repositories"},
		{name: "no match", query: "digital"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			// 查询内置手册不应触碰数据库、其他会话或任何项目数据。
			result, err := (&assistantTool{}).knowledge(t.Context(), toolInput{Resource: "manual", Query: test.query})
			if err != nil {
				t.Fatal(err)
			}
			entries := result.(map[string]any)["entries"].([]knowledgeEntry)
			if test.id == "" {
				if len(entries) != 0 {
					t.Fatalf("无关单词命中手册: %+v", entries)
				}
				return
			}
			if len(entries) == 0 || entries[0].ID != test.id || entries[0].Path != test.path {
				if len(entries) == 0 {
					t.Fatalf("未命中手册 %s", test.id)
				}
				t.Fatalf("希望命中 %s %s，实际命中 %s %s", test.id, test.path, entries[0].ID, entries[0].Path)
			}
		})
	}
}

func TestKnowledgeProjectSkipsDeletedAndUnauthorizedResources(t *testing.T) {
	s, admin, ctx, deployment, _, _ := diagnosticDeploymentFixture(t)
	db := s.deps.Database
	var app model.Application
	if err := db.First(&app, "uuid = ?", deployment.ApplicationID).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Model(&app).Update("description", "应用说明 password=private-value").Error; err != nil {
		t.Fatal(err)
	}
	tool := diagnosticTool(t, s, admin, "knowledge_search")
	const input = `{"resource":"project","query":"帮我看看CHECKOUT这个应用"}`
	output, err := tool.InvokableRun(ctx, input)
	if err != nil || !strings.Contains(output, app.ID) || !strings.Contains(output, "应用说明") {
		t.Fatalf("没有返回可核对的项目说明: %s %v", output, err)
	}
	if strings.Contains(output, "private-value") {
		t.Fatal("项目说明没有脱敏")
	}
	reader, readerCtx := ordinaryAssistantUser(t, s, db, admin, ctx)
	output, err = diagnosticTool(t, s, reader, "knowledge_search").InvokableRun(readerCtx, input)
	if err != nil || strings.Contains(output, app.ID) || strings.Contains(output, "应用说明") {
		t.Fatalf("读取了未授权的应用说明: %s %v", output, err)
	}
	if err := db.Delete(&app).Error; err != nil {
		t.Fatal(err)
	}
	output, err = tool.InvokableRun(ctx, input)
	if err != nil || strings.Contains(output, app.ID) || strings.Contains(output, "应用说明") {
		t.Fatalf("已删除应用仍可检索: %s %v", output, err)
	}
}

func TestKnowledgeQueryBounds(t *testing.T) {
	s, _, user, ctx := assistantFixture(t)
	tool := diagnosticTool(t, s, user, "knowledge_search")
	for _, size := range []int{160, 161} {
		input, err := json.Marshal(toolInput{Resource: "manual", Query: strings.Repeat("中", size)})
		if err != nil {
			t.Fatal(err)
		}
		_, err = tool.InvokableRun(ctx, string(input))
		if size == 160 && err != nil || size == 161 && !errors.Is(err, ErrInvalidInput) {
			t.Fatalf("中文字符上限错误: %d %v", size, err)
		}
	}
}
