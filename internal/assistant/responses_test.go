package assistant

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"edo/internal/model"
	"github.com/cloudwego/eino/schema"
)

func TestResponsesConnectionUsesDraftAndOriginalDestination(t *testing.T) {
	s, _, _, ctx := assistantFixture(t)
	var chat, responses atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.Method != http.MethodPost || r.Header.Get("Authorization") != "Bearer example-key" {
			t.Error("请求方式或凭据有误")
		}
		switch r.URL.Path {
		case "/gateway/v1/chat/completions":
			chat.Add(1)
			w.WriteHeader(http.StatusGone)
			io.WriteString(w, `{"error":{"message":"当前仅支持 /v1/responses"}}`)
		case "/gateway/v1/responses":
			responses.Add(1)
			var req struct {
				Input           []struct{ Role, Content string }
				Model           string
				Store           *bool
				MaxOutputTokens int `json:"max_output_tokens"`
			}
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.Model != "fixture-model" ||
				req.Store == nil || *req.Store || req.MaxOutputTokens != 2048 || len(req.Input) != 1 ||
				req.Input[0].Role != "user" || req.Input[0].Content != "请仅回复：连接正常" {
				t.Error("连接测试应仅发送测试问题并关闭服务商会话存储")
			}
			io.WriteString(w, `{"id":"resp_1","object":"response","status":"completed","output":[{"type":"message","role":"assistant","content":[{"type":"output_text","text":"连接正常"}]}]}`)
		default:
			t.Errorf("意外请求路径 %q", r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	for _, path := range []string{"/gateway/v1", "/gateway/v1/responses/"} {
		result, err := s.TestSettings(ctx, SettingsInput{BaseURL: server.URL + path, Model: "fixture-model", APIKey: "example-key"})
		if err != nil || !result.Success {
			t.Fatalf("连接测试 %s 失败 %v", path, err)
		}
	}
	settings, err := s.Settings(ctx)
	if err != nil || settings.HasAPIKey || settings.Version != 0 || chat.Load() != 1 || responses.Load() != 2 {
		t.Fatalf("连接测试不应保存设置或重复请求，chat=%d responses=%d err=%v", chat.Load(), responses.Load(), err)
	}
}

func TestResponsesNoReplayOnProviderErrors(t *testing.T) {
	for _, tc := range []struct {
		status     int
		body, hint string
	}{
		{401, "/responses", "认证失败"}, {403, "/responses", "拒绝访问"},
		{410, "模型已下线", "接口不可用"}, {429, "/responses", "限流"}, {500, "/responses", "请求失败"},
	} {
		for _, path := range []string{"/v1", "/v1/responses"} {
			t.Run(fmt.Sprintf("%d%s", tc.status, path), func(t *testing.T) {
				var count atomic.Int32
				server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					count.Add(1)
					w.Header().Set("Content-Type", "application/json")
					w.WriteHeader(tc.status)
					fmt.Fprintf(w, `{"error":{"message":"private-info %s"}}`, tc.body)
				}))
				defer server.Close()
				m, err := newOpenAIModel(t.Context(), model.AssistantSettings{BaseURL: server.URL + path, Model: "example-model", TimeoutSeconds: 10}, "example-key")
				if err != nil {
					t.Fatal(err)
				}
				_, err = m.Generate(t.Context(), []*schema.Message{schema.UserMessage("检查")})
				if err == nil || count.Load() != 1 {
					t.Fatalf("服务错误不得重发，次数 %d", count.Load())
				}
				public := modelRequestFailure(err)
				hint := ModelRequestMessage(fmt.Errorf("private-info: %w", public))
				if !errors.Is(public, ErrModelRequest) || !strings.Contains(hint, tc.hint) || strings.Contains(hint, "private-info") {
					t.Errorf("错误提示不符合预期 %q", hint)
				}
			})
		}
	}
	if !strings.Contains(ModelRequestMessage(modelRequestFailure(context.DeadlineExceeded)), "超时") {
		t.Fatal("超时提示缺失")
	}
}

func TestResponsesBlocksRedirectAndIncompleteStream(t *testing.T) {
	var followed atomic.Bool
	other := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { followed.Store(true) }))
	defer other.Close()
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) == 1 {
			http.Redirect(w, r, other.URL, http.StatusTemporaryRedirect)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		io.WriteString(w, "data: "+`{"type":"response.output_text.delta","delta":"partial"}`+"\n\n")
	}))
	defer server.Close()
	m, err := newOpenAIModel(t.Context(), model.AssistantSettings{BaseURL: server.URL + "/v1/responses", Model: "test", TimeoutSeconds: 10}, "example-key")
	if err != nil {
		t.Fatal(err)
	}
	msgs := []*schema.Message{schema.UserMessage("检查")}
	if _, err := m.Generate(t.Context(), msgs); err == nil || followed.Load() {
		t.Fatal("不应跟随重定向")
	}
	if stream, err := m.Stream(t.Context(), msgs); err == nil || stream != nil || calls.Load() != 2 {
		t.Fatal("断流时不得返回部分内容或重复请求")
	}
}

func TestResponsesScreenshotAndHistory(t *testing.T) {
	m := &openAIModel{name: "test"}
	params, err := m.responseParams([]*schema.Message{
		schema.SystemMessage("指令"), schema.UserMessage("上次提问"), schema.AssistantMessage("上次回复", nil), userInput("查看截图", "QUJD"),
	})
	if err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(params)
	if err != nil {
		t.Fatal(err)
	}
	for _, fragment := range []string{`"role":"system"`, `"role":"assistant"`, `"type":"input_text"`, `"type":"input_image"`, `"image_url":"data:image/jpeg;base64,QUJD"`} {
		if !strings.Contains(string(data), fragment) {
			t.Errorf("请求缺少 %s", fragment)
		}
	}
}
