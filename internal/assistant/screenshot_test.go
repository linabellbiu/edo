package assistant

import (
	"bytes"
	"context"
	"encoding/base64"
	"image"
	"image/jpeg"
	"strings"
	"testing"

	"edo/internal/model"
	einomodel "github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/schema"
)

func testScreenshot(t *testing.T, width int) string {
	t.Helper()
	var b bytes.Buffer
	if err := jpeg.Encode(&b, image.NewRGBA(image.Rect(0, 0, width, 32)), nil); err != nil {
		t.Fatal(err)
	}
	return base64.StdEncoding.EncodeToString(b.Bytes())
}

func TestScreenshotInput(t *testing.T) {
	for _, bad := range []string{"https://example.invalid/a.jpeg", "not-an-image", "eHl6", strings.Repeat("A", MaxScreenshotLength+1), testScreenshot(t, 1921)} {
		if ValidScreenshot(bad) {
			t.Fatal("unexpected attachment accepted")
		}
	}
	if !ValidScreenshot("") || !ValidScreenshot(testScreenshot(t, 1920)) || userInput("hello", "").Content != "hello" {
		t.Fatal("valid content rejected")
	}
}

func TestScreenshotOnlySentForCurrentTurn(t *testing.T) {
	s, db, user, ctx := assistantFixture(t)
	saveTestSettings(t, s, user, ctx, "test-provider-key")
	conversation, err := s.CreateConversation(ctx, user, "")
	if err != nil {
		t.Fatal(err)
	}
	picture := testScreenshot(t, 16)
	var seen int
	s.newModel = func(context.Context, model.AssistantSettings, string) (einomodel.BaseChatModel, error) {
		return &fakeModel{respond: func(_ context.Context, messages []*schema.Message) (*schema.Message, error) {
			for _, msg := range messages {
				parts := msg.UserInputMultiContent
				if len(parts) == 0 {
					continue
				}
				if msg.Role != schema.User || len(parts) != 2 || parts[0].Text != "检查截图" || parts[1].Image == nil || parts[1].Image.Base64Data == nil || *parts[1].Image.Base64Data != picture {
					t.Error("invalid multimodal input")
				}
				seen++
			}
			return schema.AssistantMessage("检查完成", nil), nil
		}}, nil
	}
	if err := s.ChatWithScreenshot(ctx, user, conversation.ID, "检查截图", picture, nil); err != nil {
		t.Fatal(err)
	}
	if err := s.Chat(ctx, user, conversation.ID, "继续", nil); err != nil {
		t.Fatal(err)
	}
	if seen != 1 {
		t.Fatalf("image sent %d times", seen)
	}
	var rows []model.AssistantMessage
	if err := db.Where("conversation_id = ?", conversation.ID).Find(&rows).Error; err != nil || len(rows) != 4 {
		t.Fatalf("invalid history: %v", err)
	}
	for _, row := range rows {
		if strings.Contains(row.Content, picture) {
			t.Fatal("stored image in history")
		}
	}
}
