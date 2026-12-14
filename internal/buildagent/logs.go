package buildagent

import (
	"context"
	"sync"
	"time"
)

// 合并小块输出，短暂断网时本地构建仍可继续。超过缓冲上限后明确标记缺失。
type logBuffer struct {
	mu             sync.Mutex
	chunks         []logChunk
	size           int
	overflow, done bool
}
type logWriter struct {
	b      *logBuffer
	stderr bool
}

func (w logWriter) Write(p []byte) (int, error) {
	b := w.b
	b.mu.Lock()
	defer b.mu.Unlock()
	n := len(p)
	if n+b.size > 4<<20 || len(b.chunks) >= 4096 || b.overflow {
		b.overflow = true
		return n, nil
	}
	b.size += n
	for len(p) > 0 {
		i := len(b.chunks) - 1
		if i < 0 || b.chunks[i].Stderr != w.stderr || len(b.chunks[i].Content) >= 64<<10 {
			b.chunks = append(b.chunks, logChunk{Stderr: w.stderr})
			i++
		}
		chunk := &b.chunks[i]
		k := min(len(p), (64<<10)-len(chunk.Content))
		chunk.Content = append(chunk.Content, p[:k]...)
		p = p[k:]
	}
	return n, nil
}
func (b *logBuffer) finish() {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.done = true
}
func (b *logBuffer) flush(ctx context.Context, a *agent, key string) error {
	var seq int64
	for {
		b.mu.Lock()
		done, chunks := b.done, b.chunks
		if b.overflow {
			chunks = append(chunks, logChunk{Stderr: true, Content: []byte("\n构建机日志缓冲已满，部分输出缺失。\n")})
		}
		b.size, b.chunks, b.overflow = 0, nil, false
		b.mu.Unlock()
		for _, chunk := range chunks {
			seq++
			chunk.Sequence = seq
			if err := retry(ctx, func() error { return a.exchange(ctx, "log", key, chunk, nil, 10*time.Second) }); err != nil {
				return err
			}
		}
		if done {
			return nil
		}
		if !delay(ctx, 200*time.Millisecond) {
			return ctx.Err()
		}
	}
}
