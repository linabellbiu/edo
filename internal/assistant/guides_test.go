package assistant

import (
	"encoding/json"
	"strings"
	"testing"
	"testing/fstest"
)

func TestGuideCatalog(t *testing.T) {
	if manualErr != nil {
		t.Fatal(manualErr)
	}
	if len(manuals.entries) == 0 || len(manuals.summaries) != len(manuals.entries) {
		t.Fatal("手册索引不完整")
	}
	for _, entry := range manuals.entries {
		guide := manuals.details[entry.ID]
		if len(guide.Steps) < 2 || len(guide.Problems) < 1 || entry.Path != guide.Path || entry.Title != guide.Title {
			t.Errorf("条目内容缺失或与引导不一致: %s", entry.ID)
		}
		encoded, err := json.Marshal(entry)
		if err != nil || len(encoded) > maxToolBytes-1024 {
			t.Errorf("手册超过单次检索预算，请按任务拆分: %s", entry.ID)
		}
		for _, step := range guide.Steps {
			if !strings.Contains(entry.Content, step.Text) || strings.Contains(entry.Content, "["+step.Target+"]") {
				t.Errorf("引导文本错误或包含定位标记: %s", entry.ID)
			}
		}
		for _, problem := range guide.Problems {
			question, answer, ok := strings.Cut(strings.TrimPrefix(problem, "**"), "**")
			if !strings.HasPrefix(problem, "**") || !ok || question == "" || strings.TrimSpace(answer) == "" {
				t.Errorf("须有问题和解答: %s %s", entry.ID, problem)
			}
		}
	}
}

func TestGuideRejectsMalformedDocuments(t *testing.T) {
	const document = "---\nid: sample\ntitle: 示例\npath: /applications\nkeywords: 应用\n---\n## 操作步骤\n1. [actions] 点击新建\n2. [page](/projects) 核对内容\n## 常见问题\n- **找不到入口？** 检查权限\n## 验证\n检查结果"
	if _, _, err := parseGuide(strings.ReplaceAll(document, "\n", "\r\n")); err != nil {
		t.Fatal(err)
	}
	for _, change := range [][2]string{{"id:", "unknown:"}, {"/applications", "//example.com"}, {"/projects", "/settings?delete=1"}, {"[actions]", "[input[name=password]]"}, {"2. ", "3. "}, {"## 验证", "## 其他"}} {
		if _, _, err := parseGuide(strings.Replace(document, change[0], change[1], 1)); err == nil {
			t.Errorf("未拦截 %s", change[1])
		}
	}
	files := fstest.MapFS{"knowledge/a/sample.md": {Data: []byte(document)}, "knowledge/b/sample.md": {Data: []byte(document)}}
	if _, err := loadGuides(files); err == nil {
		t.Fatal("接受了重复标识")
	}
}

func TestGuideSuggestionFromManualTool(t *testing.T) {
	s, _, user, ctx := assistantFixture(t)
	search := diagnosticTool(t, s, user, "knowledge_search").(*assistantTool)
	var events []Event
	search.emit = func(e Event) { events = append(events, e) }
	result, err := search.InvokableRun(ctx, `{"resource":"manual","query":"怎么回退镜像"}`)
	if err != nil {
		t.Fatal(err)
	}
	if len(events) != 2 || events[1].Type != "tool_end" || events[1].Guide == nil || events[1].Guide.ID != "rollback" || !strings.Contains(result, "## 验证") {
		t.Fatalf("未给出实际命中的手册: %+v", events)
	}
	if _, err = search.InvokableRun(ctx, `{"resource":"history","query":"怎么回退镜像"}`); err != nil || events[len(events)-1].Guide != nil {
		t.Fatalf("历史不能作为页面引导: %v", err)
	}
}
