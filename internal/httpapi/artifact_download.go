package httpapi

import (
	"context"
	"errors"
	"io"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"
)

type authorizedArtifactReader struct {
	ctx    context.Context
	reader io.Reader
}

func (r authorizedArtifactReader) Read(data []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	n, err := r.reader.Read(data)
	if cause := r.ctx.Err(); cause != nil {
		return 0, cause
	}
	return n, err
}

// 下载沿用上传的持续会话核验；撤权只终止传输，不向已发送的文件正文追加错误 JSON。
func (h artifactHandler) authorizedDownload(c *gin.Context, file io.ReadCloser) (io.Reader, func(), error) {
	if h.downloadAuthorization == nil {
		h.log().Error("下载授权检查未配置", "operation", "artifact_download_authorization", "artifact_id", c.Param("id"))
		return nil, nil, errRequestAuthorizationDenied
	}
	check := h.downloadAuthorization(c)
	ctx, cancel := context.WithCancelCause(c.Request.Context())
	if err := check(ctx); err != nil {
		cancel(err)
		return nil, nil, err
	}
	interrupted := make(chan struct{})
	stopInterrupt := context.AfterFunc(ctx, func() {
		defer close(interrupted)
		if err := http.NewResponseController(c.Writer).SetWriteDeadline(time.Now()); err != nil && !errors.Is(err, http.ErrNotSupported) {
			h.log().Warn("中断制品下载写入失败", "operation", "artifact_download_interrupt", "artifact_id", c.Param("id"), "err", err)
		}
		_ = file.Close()
	})
	done := make(chan struct{})
	go func() {
		defer close(done)
		ticker := time.NewTicker(2 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				if err := check(ctx); err != nil {
					h.log().Warn("制品下载授权已失效", "operation", "artifact_download_authorization", "artifact_id", c.Param("id"), "err", err)
					cancel(err)
					return
				}
			}
		}
	}()
	return authorizedArtifactReader{ctx: ctx, reader: file}, func() {
		if !stopInterrupt() {
			<-interrupted
		}
		cancel(context.Canceled)
		<-done
	}, nil
}
