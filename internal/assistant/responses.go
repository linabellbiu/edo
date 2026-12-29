package assistant

import (
	"encoding/json"
	"errors"

	einomodel "github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/schema"
	"github.com/openai/openai-go/v3/packages/param"
	"github.com/openai/openai-go/v3/responses"
)

// Eino 的 ChatModelAgent 使用 schema.Message。将本轮已授权的上下文显式传入，
// 不依赖服务商保存会话或凭 previous_response_id 取回旧权限下的内容。
func (m *openAIModel) responseParams(messages []*schema.Message, opts ...einomodel.Option) (responses.ResponseNewParams, error) {
	params := responses.ResponseNewParams{
		Model: m.name, Store: param.NewOpt(false), MaxOutputTokens: param.NewOpt(int64(modelOutputTokens)),
	}
	input := make(responses.ResponseInputParam, 0, len(messages))
	for _, msg := range messages {
		switch {
		case msg.Role == schema.Tool:
			input = append(input, responses.ResponseInputItemParamOfFunctionCallOutput(msg.ToolCallID, msg.Content))
		case len(msg.UserInputMultiContent) != 0:
			var parts responses.ResponseInputMessageContentListParam
			for _, part := range msg.UserInputMultiContent {
				switch part.Type {
				case schema.ChatMessagePartTypeText:
					parts = append(parts, responses.ResponseInputContentParamOfInputText(part.Text))
				case schema.ChatMessagePartTypeImageURL:
					if part.Image == nil || part.Image.Base64Data == nil {
						return params, ErrInvalidInput
					}
					image := responses.ResponseInputContentParamOfInputImage(responses.ResponseInputImageDetailHigh)
					image.OfInputImage.ImageURL = param.NewOpt("data:" + part.Image.MIMEType + ";base64," + *part.Image.Base64Data)
					parts = append(parts, image)
				default:
					return params, ErrInvalidInput
				}
			}
			input = append(input, responses.ResponseInputItemParamOfMessage(parts, responses.EasyInputMessageRoleUser))
		default:
			if msg.Content != "" {
				input = append(input, responses.ResponseInputItemParamOfMessage(msg.Content, responses.EasyInputMessageRole(msg.Role)))
			}
			for _, call := range msg.ToolCalls {
				input = append(input, responses.ResponseInputItemParamOfFunctionCall(call.Function.Arguments, call.ID, call.Function.Name))
			}
		}
	}
	params.Input.OfInputItemList = input
	for _, tool := range einomodel.GetCommonOptions(&einomodel.Options{}, opts...).Tools {
		spec, err := tool.ToJSONSchema()
		if err != nil {
			return params, err
		}
		parameters := map[string]any{"type": "object"}
		if spec != nil {
			data, err := json.Marshal(spec)
			if err != nil {
				return params, err
			}
			if err := json.Unmarshal(data, &parameters); err != nil {
				return params, err
			}
		}
		fn := responses.ToolParamOfFunction(tool.Name, parameters, false)
		fn.OfFunction.Description = param.NewOpt(tool.Desc)
		params.Tools = append(params.Tools, fn)
	}
	return params, nil
}

func responseMessage(response *responses.Response) (*schema.Message, error) {
	if response == nil || response.Status != responses.ResponseStatusCompleted {
		return nil, errors.New("模型未完成本轮回复")
	}
	msg := schema.AssistantMessage(response.OutputText(), nil)
	if len(msg.Content) > maxReplyBytes {
		return nil, ErrOutputLimit
	}
	for _, item := range response.Output {
		if item.Type != "function_call" {
			continue
		}
		call := item.AsFunctionCall()
		if (call.Status != "" && call.Status != "completed") || call.CallID == "" || call.Name == "" || !json.Valid([]byte(call.Arguments)) {
			return nil, errors.New("模型返回的工具调用不完整")
		}
		index := len(msg.ToolCalls)
		msg.ToolCalls = append(msg.ToolCalls, schema.ToolCall{
			ID: call.CallID, Index: &index, Type: "function",
			Function: schema.FunctionCall{Name: call.Name, Arguments: call.Arguments},
		})
	}
	if msg.Content == "" && len(msg.ToolCalls) == 0 {
		return nil, errors.New("模型未返回有效内容")
	}
	return msg, nil
}
