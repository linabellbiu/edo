package notification

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"edo/internal/identity"
	"edo/internal/model"
)

func TestBotSignaturesAndPayloads(t *testing.T) {
	item := model.Notification{ID: "notice-id", Title: "测试", Message: "即将到期"}
	now := time.UnixMilli(1735689600123)
	for _, kind := range []model.NotificationChannelType{channelFeishu, channelDingTalk, channelWeCom} {
		token := "secret"
		if kind == channelWeCom {
			token = ""
		}
		req, err := buildRequest(t.Context(), kind, "https://notify.example.com/path?access_token=original", token, item, now)
		if err != nil {
			t.Fatal(err)
		}
		if req.Header.Get("Authorization") != "" || req.Header.Get("Idempotency-Key") != item.ID || req.URL.Query().Get("access_token") != "original" {
			t.Fatalf("机器人认证或幂等键无效: %s", kind)
		}
		var payload struct {
			MsgType    string `json:"msgtype"`
			FeishuType string `json:"msg_type"`
			Text       struct{ Content string }
			Content    struct{ Text string }
			Timestamp  string
			Sign       string
		}
		if err := json.NewDecoder(req.Body).Decode(&payload); err != nil {
			t.Fatal(err)
		}
		text := item.Title + "\n" + item.Message
		switch kind {
		case channelFeishu:
			if payload.FeishuType != "text" || payload.Content.Text != text || payload.Timestamp != "1735689600" || payload.Sign != "IyRT/D2mREpwJmdXR8c1nkhIB3RXu98BPs3MuExjky4=" {
				t.Fatalf("飞书请求或签名无效: %+v", payload)
			}
		default:
			if payload.MsgType != "text" || payload.Text.Content != text {
				t.Fatalf("钉钉或企业微信正文无效: %+v", payload)
			}
			if kind == channelDingTalk && (req.URL.Query().Get("timestamp") != "1735689600123" || req.URL.Query().Get("sign") != "FQz91ssDjPNb8+yvJmarvOdxOCzJE1CpogFX+Y+l7+U=") {
				t.Fatal("钉钉签名无效")
			}
			if kind == channelWeCom && req.URL.Query().Has("sign") {
				t.Fatal("企业微信不应发送签名")
			}
		}
	}
}

type botHTTP struct {
	body     string
	requests int
	fail     bool
}

func (c *botHTTP) Do(req *http.Request) (*http.Response, error) {
	c.requests++
	if c.fail {
		return nil, &url.Error{Op: "Post", URL: req.URL.String(), Err: fmt.Errorf("发送失败 %s", req.URL.String())}
	}
	return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(c.body))}, nil
}

func TestBotDispatchChecksAcknowledgement(t *testing.T) {
	client := &botHTTP{}
	svc, db := newNotificationTestService(t, client, 3)
	endpoint := "https://notify.example.com/path/bot-secret?key=hidden"
	ctx := t.Context()
	for i, tc := range []struct {
		kind      model.NotificationChannelType
		body      string
		ok, retry bool
	}{
		{channelFeishu, `{"code":0}`, true, false},
		{channelFeishu, `{"StatusCode":0}`, true, false},
		{channelDingTalk, `{"errcode":0}`, true, false},
		{channelWeCom, `{"errcode":0}`, true, false},
		{channelWeCom, `{"errcode":40014,"errmsg":"hidden"}`, false, false},
		{channelWeCom, `{"errcode":45009}`, false, true},
		{channelDingTalk, `{"code":0}`, false, true},
		{channelFeishu, `{"code":19021,"msg":"hidden"}`, false, false},
		{channelFeishu, `not-json`, false, true},
		{channelDingTalk, "", false, true},
	} {
		client.body, client.fail = tc.body, tc.body == ""
		channel, err := svc.CreateChannel(ctx, "admin", ChannelInput{Name: fmt.Sprintf("项目提醒 %d", i), Type: tc.kind, Endpoint: &endpoint})
		if err != nil {
			t.Fatal(err)
		}
		n, err := svc.Enqueue(ctx, EnqueueInput{Title: "应用提醒", Message: "即将到期", ChannelID: channel.ID, Severity: model.NotificationWarning})
		if err != nil {
			t.Fatal(err)
		}
		err = svc.Dispatch(ctx, n.ID, n.JobID)
		if (err == nil) != tc.ok || IsRetryable(err) != tc.retry || err != nil && (strings.Contains(err.Error(), "hidden") || strings.Contains(err.Error(), "bot-secret")) {
			t.Fatalf("回执状态错误或泄露凭据: %+v %v", tc, err)
		}
		if err := db.First(n, "uuid = ?", n.ID).Error; err != nil {
			t.Fatal(err)
		}
		if (n.SentAt != nil) != tc.ok || (n.Status == model.NotificationSucceeded) != tc.ok || strings.Contains(n.ErrorMessage, "hidden") {
			t.Fatalf("通知状态错误: %+v", n)
		}
		if tc.ok {
			before := client.requests
			if err := svc.Dispatch(ctx, n.ID, n.JobID); err != nil || client.requests != before {
				t.Fatalf("重复投递: %v", err)
			}
		}
	}
}

type testMailer struct {
	to, title, body string
	err             error
}

func (m *testMailer) Validate(context.Context, string) error { return m.err }
func (m *testMailer) Send(_ context.Context, to, title, body string) error {
	m.to, m.title, m.body = to, title, body
	return m.err
}

func TestChannelValidationAndEmailDispatch(t *testing.T) {
	ctx := t.Context()
	client := &botHTTP{}
	svc, _ := newNotificationTestService(t, client, 3)
	mailer := &testMailer{}
	svc.mailer = mailer
	email := "demo@example.com"
	token := "test-secret"
	plain, private, bot := "http://notify.example.com/hook", "https://127.0.0.1/hook", "https://notify.example.com/hook"
	for _, item := range []ChannelInput{
		{Name: "演示", Type: channelFeishu, Endpoint: &plain, AllowHTTP: true},
		{Name: "演示", Type: channelDingTalk, Endpoint: &private},
		{Name: "演示", Type: channelWeCom, Endpoint: &bot, Token: &token},
		{Name: "演示", Type: channelEmail, Endpoint: &email, Token: &token},
		{Name: "演示", Type: "other", Endpoint: &bot},
	} {
		if _, err := svc.CreateChannel(ctx, "demo", item); !errors.Is(err, ErrInvalidChannel) {
			t.Fatalf("非法渠道通过: %s, %v", item.Type, err)
		}
	}
	mailer.err = identity.ErrEmailUnavailable
	input := ChannelInput{Name: "邮箱提醒", Type: channelEmail, Endpoint: &email}
	if _, err := svc.CreateChannel(ctx, "demo", input); !errors.Is(err, ErrEmailChannel) {
		t.Fatalf("未检查可用发件配置: %v", err)
	}
	mailer.err = nil
	channel, err := svc.CreateChannel(ctx, "demo", input)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.UpdateChannel(ctx, channel.ID, ChannelInput{Name: input.Name, Type: channelFeishu}); !errors.Is(err, ErrInvalidChannel) {
		t.Fatalf("允许复用其他类型的凭据: %v", err)
	}
	n, err := svc.Enqueue(ctx, EnqueueInput{Title: "邮件测试", Message: "正文", ChannelID: channel.ID, Severity: model.NotificationInfo})
	if err != nil {
		t.Fatal(err)
	}
	if err := svc.Dispatch(ctx, n.ID, n.JobID); err != nil {
		t.Fatal(err)
	}
	if client.requests != 0 || mailer.to != email || mailer.title != n.Title || mailer.body != n.Message {
		t.Fatal("邮件渠道调用错误")
	}
}
