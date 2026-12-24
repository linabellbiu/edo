package httpapi

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"sync"
	"testing"
	"time"
)

// 第一段正文正常发出，后续写入阻塞到处理器主动设置连接截止时间。
type sharedArtifactDownloadGate struct {
	*httptest.ResponseRecorder
	wrote       bool
	blocked     chan struct{}
	interrupted chan struct{}
	stop        chan struct{}
	interrupt   sync.Once
}

func (w *sharedArtifactDownloadGate) Write(data []byte) (int, error) {
	if !w.wrote {
		w.wrote = true
		return w.ResponseRecorder.Write(data)
	}
	close(w.blocked)
	select {
	case <-w.interrupted:
	case <-w.stop:
	}
	return 0, os.ErrDeadlineExceeded
}

func (w *sharedArtifactDownloadGate) SetWriteDeadline(deadline time.Time) error {
	if !deadline.IsZero() {
		w.interrupt.Do(func() { close(w.interrupted) })
	}
	return nil
}

func TestArtifactDownloadStopsWritingWhenPermissionOrSessionIsRevoked(t *testing.T) {
	for _, reason := range []string{"撤销下载权限", "注销下载会话"} {
		t.Run(reason, func(t *testing.T) {
			f := newSharedArtifactFixture(t)
			content := bytes.Repeat([]byte("原项目下载正文\n"), 12*1024)
			item := decodeCreatedSharedArtifact(t, performArtifactUpload(t, f.router, "/api/v1"+f.artifactsPath()+"/upload", "download.bin", content, f.adminCookie))
			ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
			defer cancel()
			req := httptest.NewRequest(http.MethodGet, "/api/v1/artifacts/"+item.ID+"/download", nil).WithContext(ctx)
			req.AddCookie(f.sourceCookie)
			req.Header.Set("X-EDO-Project-ID", f.ownerProject)
			writer := &sharedArtifactDownloadGate{ResponseRecorder: httptest.NewRecorder(), blocked: make(chan struct{}), interrupted: make(chan struct{}), stop: make(chan struct{})}
			done := make(chan struct{})
			go func() {
				defer close(done)
				f.router.ServeHTTP(writer, req)
			}()
			defer func() {
				close(writer.stop)
				<-done
			}()
			select {
			case <-writer.blocked:
			case <-done:
				t.Fatalf("授权下载未到慢写栅栏: status=%d bytes=%d", writer.Code, writer.Body.Len())
			case <-ctx.Done():
				t.Fatal("等待下载第一段正文超时")
			}
			if reason == "撤销下载权限" {
				if err := f.deps.Access.SetUserRoles(t.Context(), f.sourceUserID, nil); err != nil {
					t.Fatal(err)
				}
			} else if err := f.deps.Sessions.Delete(context.Background(), f.sourceCookie.Value); err != nil {
				t.Fatal(err)
			}
			select {
			case <-done:
			case <-time.After(5 * time.Second):
				t.Fatal("撤销后仍阻塞写入，未主动中止下载")
			}
			select {
			case <-writer.interrupted:
			default:
				t.Fatal("未通过写截止时间停止正在传输的文件")
			}
			prefix := writer.Body.Bytes()
			if ctx.Err() != nil || writer.Code != http.StatusOK || writer.Header().Get("Digest") != item.Digest ||
				len(prefix) == 0 || len(prefix) >= len(content) || !bytes.Equal(prefix, content[:len(prefix)]) {
				t.Fatalf("撤销后下载不是原文件的准确前缀: status=%d bytes=%d err=%v", writer.Code, len(prefix), ctx.Err())
			}
		})
	}
}
