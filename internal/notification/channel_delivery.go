package notification

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"edo/internal/identity"
	"edo/internal/logredact"
	"edo/internal/model"
	"edo/internal/netguard"
)

const (
	channelFeishu   model.NotificationChannelType = "feishu"
	channelDingTalk model.NotificationChannelType = "dingtalk"
	channelWeCom    model.NotificationChannelType = "wecom"
	channelEmail    model.NotificationChannelType = "email"
)

var ErrEmailChannel = errors.New("请启用邮箱登录的发件服务，并确认收件域名在允许范围内")

type emailSender interface {
	Validate(context.Context, string) error
	Send(context.Context, string, string, string) error
}

func (s *Service) validateDestination(ctx context.Context, input ChannelInput, endpoint string) error {
	if endpoint == "" || len(endpoint) > 4096 {
		return ErrInvalidChannel
	}
	if input.Type == channelEmail {
		if err := s.mailer.Validate(ctx, endpoint); err != nil {
			if errors.Is(err, identity.ErrEmailUnavailable) {
				return ErrEmailChannel
			}
			return ErrInvalidChannel
		}
		return nil
	}
	parsed, err := url.Parse(endpoint)
	if err != nil || parsed.Host == "" || parsed.User != nil || parsed.Fragment != "" || netguard.ValidateHost(parsed.Hostname()) != nil {
		return ErrInvalidChannel
	}
	if parsed.Scheme != "https" && !(input.Type == model.NotificationChannelWebhook && input.AllowHTTP && parsed.Scheme == "http") {
		return ErrInvalidChannel
	}
	return nil
}

func signature(key, message string) string {
	mac := hmac.New(sha256.New, []byte(key))
	mac.Write([]byte(message))
	return base64.StdEncoding.EncodeToString(mac.Sum(nil))
}

func buildRequest(ctx context.Context, kind model.NotificationChannelType, endpoint, token string, item model.Notification, now time.Time) (*http.Request, error) {
	payload := map[string]any{}
	content := item.Title + "\n" + item.Message
	switch kind {
	case model.NotificationChannelWebhook:
		payload = map[string]any{"id": item.ID, "title": item.Title, "message": item.Message, "severity": item.Severity, "source": item.Source, "source_id": item.SourceID, "created_at": item.CreatedAt}
	case channelFeishu:
		payload["msg_type"] = "text"
		payload["content"] = map[string]string{"text": content}
		if token != "" {
			ts := strconv.FormatInt(now.Unix(), 10)
			payload["timestamp"] = ts
			payload["sign"] = signature(ts+"\n"+token, "")
		}
	case channelWeCom, channelDingTalk:
		payload["msgtype"] = "text"
		payload["text"] = map[string]string{"content": content}
		if kind == channelDingTalk && token != "" {
			target, err := url.Parse(endpoint)
			if err != nil {
				return nil, ErrInvalidChannel
			}
			query := target.Query()
			ts := strconv.FormatInt(now.UnixMilli(), 10)
			query.Set("timestamp", ts)
			query.Set("sign", signature(token, ts+"\n"+token))
			target.RawQuery = query.Encode()
			endpoint = target.String()
		}
	default:
		return nil, ErrInvalidChannel
	}
	data, err := json.Marshal(payload)
	if err != nil {
		return nil, ErrInvalidNotification
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(data))
	if err != nil {
		return nil, ErrInvalidChannel
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "edo-notifier")
	req.Header.Set("Idempotency-Key", item.ID)
	if kind == model.NotificationChannelWebhook && token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	return req, nil
}

// 群机器人可能在 HTTP 200 中报告拒绝发送；只解析错误码，不记录厂商回显的消息内容。
func accepted(kind model.NotificationChannelType, body io.Reader) (bool, error) {
	raw, err := io.ReadAll(io.LimitReader(body, 8192))
	if kind == model.NotificationChannelWebhook {
		return false, nil
	}
	if err != nil {
		return true, errors.New("读取通知回执失败")
	}
	var reply struct {
		Code    *int `json:"code"`
		Status  *int `json:"StatusCode"`
		Errcode *int `json:"errcode"`
	}
	if json.Unmarshal(raw, &reply) != nil {
		return true, errors.New("通知回执无效")
	}
	code := reply.Errcode
	if kind == channelFeishu {
		code = reply.Code
		if code == nil {
			code = reply.Status
		}
	}
	if code == nil {
		return true, errors.New("通知回执缺少结果")
	}
	if *code != 0 {
		retry := *code == -1 || *code == 45009 || *code == 45011 || *code == 9499 || *code == 19008 || *code == 130101
		return retry, fmt.Errorf("群机器人拒绝发送，渠道 %s，错误码 %d", kind, *code)
	}
	return false, nil
}

func (s *Service) deliver(ctx context.Context, channel model.NotificationChannel, endpoint, token string, item *model.Notification, jobID string) error {
	if channel.Type == channelEmail {
		if err := s.mailer.Send(ctx, endpoint, item.Title, item.Message); err != nil {
			return s.failDispatch(ctx, item, jobID, errors.Is(err, identity.ErrEmailUnavailable), "通知邮件发送失败，请检查邮箱配置", err)
		}
		return nil
	}
	request, err := buildRequest(ctx, channel.Type, endpoint, token, *item, time.Now())
	if err != nil {
		return s.failDispatch(ctx, item, jobID, false, "通知渠道配置无效", err)
	}
	response, err := s.httpClient.Do(request)
	if err != nil {
		// url.Error 中含完整的 Webhook 地址和签名，不传播到任务日志。
		var requestErr *url.Error
		if errors.As(err, &requestErr) {
			err = requestErr.Err
		}
		safe := logredact.Text(err.Error(), request.URL.String(), endpoint, request.URL.RequestURI(), token, request.URL.Query().Get("sign"))
		return s.failDispatch(ctx, item, jobID, true, "通知发送暂时失败", errors.New(safe))
	}
	defer response.Body.Close()
	if response.StatusCode < http.StatusOK || response.StatusCode >= http.StatusMultipleChoices {
		retryable := response.StatusCode == http.StatusRequestTimeout || response.StatusCode == http.StatusTooManyRequests || response.StatusCode >= 500
		return s.failDispatch(ctx, item, jobID, retryable, "通知渠道拒绝了本次发送", fmt.Errorf("Webhook HTTP 状态码 %d", response.StatusCode))
	}
	retry, err := accepted(channel.Type, response.Body)
	if err != nil {
		return s.failDispatch(ctx, item, jobID, retry, "通知渠道未确认发送成功", err)
	}
	return nil
}
