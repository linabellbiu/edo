package assistant

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
)

func TestResponsesChatSwitchesOnceAndReturnsToolResult(t *testing.T) {
	s, _, user, ctx := assistantFixture(t)
	const key = "mock-responses-key"
	const toolName = "list_pipeline_runs"
	var probes, rounds atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.Header.Get("Authorization") != "Bearer "+key {
			t.Error("模型请求方法或认证错误")
		}
		if r.URL.Path == "/v1/chat/completions" {
			probes.Add(1)
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusGone)
			io.WriteString(w, `{"error":{"message":"仅支持 /v1/responses"}}`)
			return
		}
		if r.URL.Path != "/v1/responses" {
			t.Errorf("意外的模型请求路径 %q", r.URL.Path)
			http.NotFound(w, r)
			return
		}
		var req struct {
			Model  string
			Stream bool
			Tools  []struct{ Type, Name string }
			Input  []struct {
				Type, Name, Arguments, Output string
				CallID                        string `json:"call_id"`
			}
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.Model != "fixture-model" || !req.Stream {
			t.Errorf("Responses 流式请求不符合配置，解码错误 %v", err)
		}
		w.Header().Set("Content-Type", "text/event-stream")
		var item string
		switch rounds.Add(1) {
		case 1:
			if !slices.ContainsFunc(req.Tools, func(tool struct{ Type, Name string }) bool {
				return tool.Type == "function" && tool.Name == toolName
			}) {
				t.Error("未注册只读流水线工具")
			}
			item = `{"type":"function_call","id":"fc_1","call_id":"call_1","name":"list_pipeline_runs","arguments":"{}","status":"completed"}`
		case 2:
			// 两个 ID 故意不同，工具结果必须通过 call_id 关联。
			if n := len(req.Input); n < 2 {
				t.Error("缺少工具调用和结果")
			} else {
				call, result := req.Input[n-2], req.Input[n-1]
				if call.Type != "function_call" || call.CallID != "call_1" || call.Name != toolName || call.Arguments != "{}" {
					t.Error("第二轮缺少原始工具调用")
				}
				var payload struct {
					Data string `json:"untrusted_data"`
				}
				if result.Type != "function_call_output" || result.CallID != "call_1" || json.Unmarshal([]byte(result.Output), &payload) != nil || payload.Data != "[]" {
					t.Error("未回传当前空项目的流水线查询结果")
				}
			}
			item = `{"type":"message","id":"msg_1","status":"completed","role":"assistant","content":[{"type":"output_text","text":"暂无运行记录 mock-responses-key","annotations":[]}]}`
		default:
			t.Error("多余的模型请求")
			return
		}
		fmt.Fprintf(w, "event: response.completed\ndata: "+`{"type":"response.completed","response":{"id":"resp_%d","object":"response","status":"completed","output":[%s]}}`+"\n\n", rounds.Load(), item)
	}))
	defer server.Close()

	_, err := s.SaveSettings(ctx, user.ID, SettingsInput{Enabled: true, BaseURL: server.URL + "/v1", Model: "fixture-model", APIKey: key, MaxSteps: 3})
	if err != nil {
		t.Fatal(err)
	}
	conversation, err := s.CreateConversation(ctx, user, "")
	if err != nil {
		t.Fatal(err)
	}
	var events []string
	var answer strings.Builder
	err = s.Chat(ctx, user, conversation.ID, "查询流水线运行", func(event Event) {
		switch event.Type {
		case "tool_start", "tool_end":
			events = append(events, event.Type+"/"+event.ToolName)
		case "delta":
			answer.WriteString(event.Text)
		case "done":
			events = append(events, event.Type)
			if event.Message == nil || event.Message.Content != answer.String() {
				t.Error("最终消息与流式输出不一致")
			}
		}
	})
	if err != nil || probes.Load() != 1 || rounds.Load() != 2 {
		t.Fatalf("协议切换或工具调用失败，探测 %d 次，推理 %d 轮，错误 %v", probes.Load(), rounds.Load(), err)
	}
	if !slices.Equal(events, []string{"tool_start/" + toolName, "tool_end/" + toolName, "done"}) {
		t.Fatalf("工具执行事件异常 %v", events)
	}
	if !strings.Contains(answer.String(), "暂无运行记录") || strings.Contains(answer.String(), key) {
		t.Fatal("回复缺失或未脱敏")
	}
}
