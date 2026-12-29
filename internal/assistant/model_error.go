package assistant

import (
	"context"
	"errors"
	"net/http"

	"github.com/cloudwego/eino-ext/components/model/openai"
	openaisdk "github.com/openai/openai-go/v3"
)

type modelRequestHint struct{ message string }

func (e *modelRequestHint) Error() string { return e.message }
func (e *modelRequestHint) Unwrap() error { return ErrModelRequest }

// ModelRequestMessage 仅允许返回本地生成的提示，不向客户端透传上游错误或包装信息。
func ModelRequestMessage(err error) string {
	if hint, ok := errors.AsType[*modelRequestHint](err); ok {
		return hint.message
	}
	return ErrModelRequest.Error()
}

func modelRequestFailure(cause error) error {
	if errors.Is(cause, context.DeadlineExceeded) {
		return &modelRequestHint{"模型响应超时，请稍后重试或调大请求超时时间"}
	}
	var status int
	if chat, ok := errors.AsType[*openai.APIError](cause); ok {
		status = chat.HTTPStatusCode
	} else if response, ok := errors.AsType[*openaisdk.Error](cause); ok {
		status = response.StatusCode
	}
	switch status {
	case http.StatusUnauthorized:
		return &modelRequestHint{"模型服务认证失败，请检查 API Key 是否有效"}
	case http.StatusForbidden:
		return &modelRequestHint{"模型服务拒绝访问，请确认当前 API Key 有权使用所选模型"}
	case http.StatusTooManyRequests:
		return &modelRequestHint{"模型服务已限流，请检查可用额度或稍后重试"}
	case http.StatusNotFound, http.StatusGone:
		return &modelRequestHint{"模型或接口不可用，请核对服务地址和模型名称"}
	default:
		return ErrModelRequest
	}
}
