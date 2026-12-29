package assistant

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"sync/atomic"
	"time"

	"edo/internal/model"
	"github.com/cloudwego/eino-ext/components/model/openai"
	einomodel "github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/schema"
	"github.com/openai/openai-go/v3/option"
	"github.com/openai/openai-go/v3/responses"
)

const modelOutputTokens = 2048

// 一个实例只服务一次提问（含后续工具调用）或一次连接测试。
type openAIModel struct {
	chat         einomodel.BaseChatModel
	responses    responses.ResponseService
	name         string
	useResponses atomic.Bool
}

func newOpenAIModel(ctx context.Context, settings model.AssistantSettings, key string) (einomodel.BaseChatModel, error) {
	base := strings.TrimRight(settings.BaseURL, "/")
	u, err := url.Parse(base)
	if err != nil || u.Hostname() == "" || (u.Scheme != "https" && u.Scheme != "http") {
		return nil, ErrInvalidInput
	}
	client := &http.Client{
		Timeout:       time.Duration(settings.TimeoutSeconds) * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return errors.New("不允许模型服务重定向") },
	}
	m := &openAIModel{name: settings.Model}
	if strings.HasSuffix(u.EscapedPath(), "/responses") {
		base = strings.TrimSuffix(base, "/responses")
		m.useResponses.Store(true)
	} else {
		tokens := modelOutputTokens
		m.chat, err = openai.NewChatModel(ctx, &openai.ChatModelConfig{
			APIKey: key, BaseURL: base, Model: settings.Model, MaxCompletionTokens: &tokens, HTTPClient: client,
		})
		if err != nil {
			return nil, err
		}
	}
	// 只使用管理员配置的服务与凭据，不继承进程中的 OpenAI 环境变量。
	m.responses = responses.NewResponseService(option.WithBaseURL(base), option.WithAPIKey(key),
		option.WithHTTPClient(client), option.WithMaxRetries(0))
	return m, nil
}

// 仅在旧端点明确退役并指定 Responses 时切换。路径固定在原服务下，不跟随错误中的地址。
func (m *openAIModel) switchToResponses(ctx context.Context, err error) bool {
	var apiErr *openai.APIError
	if ctx.Err() != nil || !errors.As(err, &apiErr) || apiErr.HTTPStatusCode != http.StatusGone || !strings.Contains(apiErr.Message, "/responses") {
		return false
	}
	m.useResponses.Store(true)
	return true
}

func (m *openAIModel) Generate(ctx context.Context, messages []*schema.Message, opts ...einomodel.Option) (*schema.Message, error) {
	if !m.useResponses.Load() {
		msg, err := m.chat.Generate(ctx, messages, opts...)
		if !m.switchToResponses(ctx, err) {
			return msg, err
		}
	}
	params, err := m.responseParams(messages, opts...)
	if err != nil {
		return nil, err
	}
	response, err := m.responses.New(ctx, params)
	if err != nil {
		return nil, err
	}
	return responseMessage(response)
}

func (m *openAIModel) Stream(ctx context.Context, messages []*schema.Message, opts ...einomodel.Option) (*schema.StreamReader[*schema.Message], error) {
	if !m.useResponses.Load() {
		stream, err := m.chat.Stream(ctx, messages, opts...)
		if !m.switchToResponses(ctx, err) {
			return stream, err
		}
	}
	params, err := m.responseParams(messages, opts...)
	if err != nil {
		return nil, err
	}
	stream := m.responses.NewStreaming(ctx, params)
	defer stream.Close()
	// Ask Kit 按轮脱敏。只接受完成事件中的完整文本和工具参数，断流时绝不执行半条命令。
	for stream.Next() {
		event := stream.Current()
		switch event.Type {
		case "response.completed":
			msg, err := responseMessage(&event.Response)
			if err != nil {
				return nil, err
			}
			return schema.StreamReaderFromArray([]*schema.Message{msg}), nil
		case "response.failed", "response.incomplete", "error":
			return nil, errors.New("模型未完成本轮回复")
		}
	}
	if err := stream.Err(); err != nil {
		return nil, err
	}
	return nil, errors.New("模型响应流未正常结束")
}
