package assistant

import (
	"bytes"
	"encoding/base64"
	"image/jpeg"

	"github.com/cloudwego/eino/schema"
)

// MaxScreenshotLength bounds one base64-encoded JPEG. Clients resize before sending.
const MaxScreenshotLength = 1024 * 1024

// ValidScreenshot accepts only inline JPEG bytes, never a URL for a provider to fetch.
func ValidScreenshot(encoded string) bool {
	if encoded == "" {
		return true
	}
	if len(encoded) > MaxScreenshotLength {
		return false
	}
	data, err := base64.StdEncoding.Strict().DecodeString(encoded)
	if err != nil || !bytes.HasSuffix(data, []byte{0xff, 0xd9}) {
		return false
	}
	cfg, err := jpeg.DecodeConfig(bytes.NewReader(data))
	return err == nil && cfg.Width > 0 && cfg.Height > 0 && cfg.Width <= 1920 && cfg.Height <= 1920
}

// Keep the image out of the conversation, history search, titles and audit events.
func userInput(content, screenshot string) *schema.Message {
	if screenshot == "" {
		return schema.UserMessage(content)
	}
	return &schema.Message{Role: schema.User, UserInputMultiContent: []schema.MessageInputPart{
		{Type: schema.ChatMessagePartTypeText, Text: content},
		{Type: schema.ChatMessagePartTypeImageURL, Image: &schema.MessageInputImage{
			MessagePartCommon: schema.MessagePartCommon{Base64Data: &screenshot, MIMEType: "image/jpeg"},
			Detail:            schema.ImageURLDetailHigh,
		}},
	}}
}
