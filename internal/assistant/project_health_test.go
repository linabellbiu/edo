package assistant

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"edo/internal/access"
	"edo/internal/buildagent"
	"edo/internal/database"
	"edo/internal/model"

	einomodel "github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/schema"
	"gorm.io/datatypes"
)

func TestProjectHealthLimitsRecordsByScopeAndPermission(t *testing.T) {
	s, admin, ctx, deployment, _, _ := diagnosticDeploymentFixture(t)
	db := s.deps.Database
	if err := db.Model(&deployment).Update("status", model.DeploymentFailed).Error; err != nil {
		t.Fatal(err)
	}
	user, userCtx := ordinaryAssistantUser(t, s, db, admin, ctx)
	runs := []model.PipelineRun{}
	for range 32 {
		runs = append(runs, model.PipelineRun{
			ID: newID(), ApplicationID: deployment.ApplicationID,
			ProjectID: deployment.ProjectID, DepartmentID: deployment.DepartmentID,
			Status: model.PipelineRunFailed, Stage: "build", Message: "private-run-message",
		})
	}
	runs[31].ProjectID = newID()
	if err := db.Omit("Application", "Repositories").Create(&runs).Error; err != nil {
		t.Fatal(err)
	}
	job := model.Job{
		ID: newID(), Kind: "build", Status: model.JobFailed, ProjectID: deployment.ProjectID,
		DepartmentID: admin.DepartmentID, Subject: "private-subject", Payload: datatypes.JSON(`{"raw":"private-value"}`),
	}
	if err := db.Create(&job).Error; err != nil {
		t.Fatal(err)
	}
	output, err := diagnosticTool(t, s, admin, "project_health").InvokableRun(ctx, `{}`)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{job.ID, deployment.ID, runs[30].ID, "collected_at", "read_only"} {
		if !strings.Contains(output, want) {
			t.Fatalf("缺少检查信息 %q: %s", want, output)
		}
	}
	for _, hidden := range []string{runs[31].ID, runs[27].ID, "private-"} {
		if strings.Contains(output, hidden) {
			t.Fatalf("检查结果越界: %s", output)
		}
	}
	usage := &permissionUsage{permissions: map[string]bool{}}
	userCtx = context.WithValue(userCtx, permissionUsageKey{}, usage)
	tool := diagnosticTool(t, s, user, "project_health")
	output, err = tool.InvokableRun(userCtx, `{}`)
	if err != nil || strings.Contains(output, job.ID) || strings.Contains(output, deployment.ID) {
		t.Fatalf("只读成员拿到了未授权任务或部署: %s %v", output, err)
	}
	var wrapped struct {
		Data string `json:"untrusted_data"`
	}
	var result struct {
		Data struct {
			Checks map[string]struct {
				Size      int            `json:"sample_size"`
				Counts    map[string]int `json:"status_counts"`
				Truncated bool           `json:"truncated"`
			} `json:"checks"`
			Unavailable []string `json:"unavailable"`
		} `json:"data"`
	}
	if json.Unmarshal([]byte(output), &wrapped) != nil || json.Unmarshal([]byte(wrapped.Data), &result) != nil {
		t.Fatalf("无效工具结果: %s", output)
	}
	runsCheck := result.Data.Checks["pipeline_runs"]
	if runsCheck.Size != 30 || runsCheck.Counts["failed"] != 30 || !runsCheck.Truncated {
		t.Fatalf("样本量或状态汇总错误: %s", output)
	}
	if len(result.Data.Checks) != 1 || !slices.Equal(result.Data.Unavailable, []string{"deployments", "tasks"}) {
		t.Fatalf("缺失来源未正确标注: %s", output)
	}
	if err := s.deps.Access.SetUserPermissions(ctx, user.ID, access.UserPermissionOverrides{
		Allow: []string{"assistant.read", "assistant.execute"},
	}); err != nil {
		t.Fatal(err)
	}
	if !errors.Is(s.authorizeUsed(userCtx, user), ErrForbidden) {
		t.Fatal("检查结果没有绑定本次实际读取的流水线权限")
	}
}

type testBuildAgentReader struct {
	project string
}

func (r *testBuildAgentReader) View(projectID string) buildagent.View {
	r.project = projectID
	now := time.Now().UTC()
	return buildagent.View{
		Timing: buildagent.DefaultTiming(), Enabled: true, Queued: 2,
		Nodes: []buildagent.Status{
			{
				Node:   buildagent.Node{ID: "builder-1", Enabled: true, Network: "private-network", Capacity: 4},
				Online: true, LastSeen: &now, EffectiveCapacity: 2,
				Metrics: buildagent.Metrics{Ready: true, CPU: 72.5, Memory: 80, Platform: "linux/amd64"},
			},
			{
				Node:    buildagent.Node{ID: "builder-2"},
				Metrics: buildagent.Metrics{CPU: 98.7, Memory: 88.9},
			},
		},
	}
}

func TestBuildAgentDiagnosticsReadOnlyProjectView(t *testing.T) {
	s, db, admin, ctx := assistantFixture(t)
	reader := &testBuildAgentReader{}
	s.deps.BuildAgents = reader
	user, userCtx := ordinaryAssistantUser(t, s, db, admin, ctx)
	const name = "build_agent_diagnostics"
	_, err := diagnosticTool(t, s, user, name).InvokableRun(userCtx, `{}`)
	if !errors.Is(err, ErrForbidden) || reader.project != "" {
		t.Fatal("没有配置读取权限仍查询了构建机")
	}
	tool := diagnosticTool(t, s, admin, name)
	if _, err := tool.InvokableRun(ctx, `{"project_id":"other"}`); !errors.Is(err, ErrInvalidInput) {
		t.Fatal("接受了客户端项目范围")
	}
	output, err := tool.InvokableRun(ctx, `{}`)
	if err != nil || reader.project != database.DefaultProjectID(admin.DepartmentID) {
		t.Fatalf("未按会话项目读取: %s %v", reader.project, err)
	}
	for _, want := range []string{"builder-1", "builder-2", "queued", "72.5", "effective_capacity", "last_seen"} {
		if !strings.Contains(output, want) {
			t.Fatalf("缺少构建机证据 %q: %s", want, output)
		}
	}
	for _, hidden := range []string{"private-network", "98.7", "88.9"} {
		if strings.Contains(output, hidden) {
			t.Fatalf("暴露了网络配置或过期指标: %s", output)
		}
	}
}

func TestProjectHealthAgentFollowsFailureToRedactedLog(t *testing.T) {
	s, user, ctx, deployment, _, _ := diagnosticDeploymentFixture(t)
	saveTestSettings(t, s, user, ctx, "assistant-test-key")
	conversation, err := s.CreateConversation(ctx, user, "")
	if err != nil {
		t.Fatal(err)
	}
	db := s.deps.Database
	run := model.PipelineRun{
		ID: newID(), ApplicationID: deployment.ApplicationID,
		ProjectID: deployment.ProjectID, DepartmentID: deployment.DepartmentID,
		Status: model.PipelineRunFailed, Stage: "build",
	}
	if err := db.Create(&run).Error; err != nil {
		t.Fatal(err)
	}
	logs := []model.PipelineRunLog{{PipelineRunID: run.ID, Message: "outside-log-window"}}
	for range 59 {
		logs = append(logs, model.PipelineRunLog{PipelineRunID: run.ID, Message: "building"})
	}
	logs = append(logs, model.PipelineRunLog{PipelineRunID: run.ID, Message: "missing Dockerfile password=private-value"})
	if err := db.Create(&logs).Error; err != nil {
		t.Fatal(err)
	}
	steps := []schema.FunctionCall{
		{Name: "project_health", Arguments: `{}`},
		{Name: "pipeline_failure_logs", Arguments: `{"run_id":"` + run.ID + `"}`},
		{Name: "knowledge_search", Arguments: `{"resource":"manual","query":"Dockerfile"}`},
	}
	calls := 0
	s.newModel = func(context.Context, model.AssistantSettings, string) (einomodel.BaseChatModel, error) {
		return &fakeModel{respond: func(_ context.Context, messages []*schema.Message) (*schema.Message, error) {
			if calls > 0 {
				evidence := messages[len(messages)-1].Content
				required := [][]string{{run.ID}, {"missing Dockerfile", "last_log_at", `\"truncated\":true`}, {"/build-plans"}}
				for _, want := range required[calls-1] {
					if !strings.Contains(evidence, want) {
						t.Errorf("缺少证据 %s: %s", want, evidence)
					}
				}
				if strings.Contains(evidence, "private-value") || strings.Contains(evidence, "outside-log-window") {
					t.Error("模型收到了敏感日志或超出范围的日志")
				}
			}
			if calls == len(steps) {
				return schema.AssistantMessage("构建日志提示缺少 Dockerfile，请核对构建路径。", nil), nil
			}
			call := schema.ToolCall{ID: newID(), Type: "function", Function: steps[calls]}
			calls++
			return schema.AssistantMessage("", []schema.ToolCall{call}), nil
		}}, nil
	}
	events := []string{}
	err = s.Chat(ctx, user, conversation.ID, "检查项目最近失败的流水线", func(event Event) {
		if event.Type == "tool_end" {
			events = append(events, event.ToolName)
		}
	})
	if err != nil || !slices.Equal(events, []string{"project_health", "pipeline_failure_logs", "knowledge_search"}) {
		t.Fatalf("未返回完整检查进度: %v %v", events, err)
	}
	detail, err := s.Conversation(ctx, user, conversation.ID)
	if err != nil || len(detail.Actions) != 0 || len(detail.Messages) != 2 {
		t.Fatalf("只读检查产生了操作或没有保存结果: %+v %v", detail, err)
	}
}
