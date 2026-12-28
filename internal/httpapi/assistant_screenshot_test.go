package httpapi

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"image"
	"image/jpeg"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"edo/internal/assistant"
)

// Exercise Eino's OpenAI adapter, not just the in-process schema.Message.
func TestAssistantHTTPInlineScreenshot(t *testing.T) {
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, image.NewRGBA(image.Rect(0, 0, 8, 8)), nil); err != nil {
		t.Fatal(err)
	}
	encoded := base64.StdEncoding.EncodeToString(buf.Bytes())
	var calls atomic.Int32
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		var request struct {
			Messages []struct {
				Role    string          `json:"role"`
				Content json.RawMessage `json:"content"`
			} `json:"messages"`
		}
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil || len(request.Messages) < 2 {
			t.Error("missing model messages")
			http.Error(w, "invalid request", http.StatusBadRequest)
			return
		}
		last := request.Messages[len(request.Messages)-1]
		var parts []struct {
			Type  string `json:"type"`
			Text  string `json:"text"`
			Image struct {
				URL string `json:"url"`
			} `json:"image_url"`
		}
		if last.Role != "user" || json.Unmarshal(last.Content, &parts) != nil || len(parts) != 2 ||
			parts[0].Text != "看图" || parts[1].Type != "image_url" || parts[1].Image.URL != "data:image/jpeg;base64,"+encoded {
			t.Error("expected text followed by an inline JPEG")
		}
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprintln(w, `data: {"id":"shot","object":"chat.completion.chunk","choices":[{"index":0,"delta":{"role":"assistant","content":"收到图片"},"finish_reason":"stop"}]}`)
		fmt.Fprint(w, "\ndata: [DONE]\n\n")
	}))
	defer provider.Close()
	f := newAssistantHTTPFixture(t)
	f.save(t, assistant.SettingsInput{Enabled: true, BaseURL: provider.URL + "/v1", Model: "test-vision", APIKey: "fixture-http-secret", MaxSteps: 3, TimeoutSeconds: 10})
	path := "/api/v1/assistant/conversations/" + f.conversation(t) + "/messages"
	for _, bad := range []string{"https://example.invalid/image", "garbage", strings.Repeat("a", assistant.MaxScreenshotLength+1)} {
		response := performJSONRequest(t, f.router, http.MethodPost, path, map[string]string{"content": "看图", "screenshot": bad}, f.admin)
		if response.Code != http.StatusBadRequest || calls.Load() != 0 {
			t.Fatalf("invalid input should fail before the stream starts: %d", response.Code)
		}
	}
	response := performJSONRequest(t, f.router, http.MethodPost, path, map[string]string{"content": "看图", "screenshot": encoded}, f.admin)
	body := response.Body.String()
	if calls.Load() != 1 || response.Code != 200 || !strings.Contains(body, "收到图片") || strings.Contains(body, encoded) {
		t.Fatalf("unexpected SSE response: status=%d calls=%d", response.Code, calls.Load())
	}
}
