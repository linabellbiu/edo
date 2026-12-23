package buildagent

import (
	"compress/gzip"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"

	"edo/internal/cicd"
	"edo/internal/dockerengine"
	"edo/internal/repository"
)

const taskHeader = "X-EDO-Task"
const maxMetadata = 16 << 20

// 只标记写入连接的错误，不能把读取源码或打包失败误报为构建机断开。
type assignmentWriter struct{ io.Writer }

func (w assignmentWriter) Write(p []byte) (int, error) {
	n, err := w.Writer.Write(p)
	if err == nil && n != len(p) {
		err = io.ErrShortWrite
	}
	if err != nil {
		return n, errors.Join(ErrInterrupted, err)
	}
	return n, nil
}

// 元数据与归档分帧，源码和制品在传输过程中无需全部载入内存。
func writeFrame(w io.Writer, v any) error {
	data, err := json.Marshal(v)
	if err != nil {
		return err
	}
	if len(data) > maxMetadata {
		return ErrInvalid
	}
	if err = binary.Write(w, binary.BigEndian, uint32(len(data))); err != nil {
		return err
	}
	_, err = w.Write(data)
	return err
}
func readFrame(r io.Reader, v any) error {
	var size uint32
	if err := binary.Read(r, binary.BigEndian, &size); err != nil {
		return err
	}
	if size == 0 || size > maxMetadata {
		return ErrInvalid
	}
	data := make([]byte, size)
	if _, err := io.ReadFull(r, data); err != nil {
		return err
	}
	if json.Unmarshal(data, v) != nil {
		return ErrInvalid
	}
	return nil
}
func readArchive(r io.Reader, dir string, source bool) (string, error) {
	zip, err := gzip.NewReader(r)
	if err != nil {
		return "", err
	}
	defer zip.Close()
	root, err := dockerengine.ExtractAgentArchive(io.LimitReader(zip, 1200<<20), dir, source)
	if err != nil {
		return "", err
	}
	// 读到 gzip 校验和，连接中断不能被当成 tar 正常结束。
	if n, err := io.Copy(io.Discard, io.LimitReader(zip, 1)); err != nil || n != 0 {
		return "", io.ErrUnexpectedEOF
	}
	return root, nil
}

type logChunk struct {
	Sequence int64
	Stderr   bool
	Content  []byte
}

func (h *Hub) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	host, _, _ := net.SplitHostPort(r.RemoteAddr)
	h.ServeAgent(w, r, host)
}

// ServeAgent 对验证、心跳、长轮询及任务数据使用同一网络限制。
func (h *Hub) ServeAgent(w http.ResponseWriter, r *http.Request, clientIP string) {
	w.Header().Set("Cache-Control", "no-store")
	token, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	id := h.authenticate(token)
	action := path.Base(r.URL.Path)
	if !ok || id == "" || r.Method != http.MethodPost {
		h.logger.Warn("构建机身份验证失败", "operation", "agent_auth")
		http.Error(w, "构建机身份无效", http.StatusUnauthorized)
		return
	}
	if strings.HasPrefix(token, id+".v2."+privateNetwork+".") && !privateRequest(r, clientIP) {
		h.logger.WarnContext(r.Context(), "拒绝公网使用内网构建机令牌", "operation", "agent_auth", "agent_id", id, "err", errScope)
		http.Error(w, "内网令牌仅限内网接入", http.StatusForbidden)
		return
	}
	err := h.handle(w, r, action, id)
	if err == nil || r.Context().Err() != nil {
		return
	}
	h.logger.WarnContext(r.Context(), "处理构建机请求失败", "operation", "agent_"+action, "agent_id", id, "err", err)
	if w.Header().Get("Content-Type") == "application/octet-stream" {
		return
	}
	status := http.StatusBadRequest
	if errors.Is(err, ErrUnavailable) {
		status = http.StatusConflict
	}
	http.Error(w, "构建机请求未完成", status)
}

func (h *Hub) handle(w http.ResponseWriter, r *http.Request, action, id string) error {
	ctl := http.NewResponseController(w)
	ctx := r.Context()
	respond := func(value any) error {
		w.Header().Set("Content-Type", "application/json")
		return json.NewEncoder(w).Encode(value)
	}
	switch action {
	case "verify":
		// 登记只校验身份，不更新心跳、领取任务或打断已运行的构建机。
		return respond(verification{ID: id})
	case "heartbeat":
		var b heartbeat
		if json.NewDecoder(http.MaxBytesReader(w, r.Body, 8192)).Decode(&b) != nil {
			return ErrInvalid
		}
		reply, err := h.beat(id, b)
		if err != nil {
			return err
		}
		return respond(reply)
	case "poll":
		_ = ctl.SetWriteDeadline(time.Now().Add(70 * time.Second))
		next, err := h.poll(ctx, id)
		if err != nil {
			return err
		}
		return respond(next)
	case "start", "log", "result":
	default:
		return ErrInvalid
	}
	j, name, err := h.assigned(id, r.Header.Get(taskHeader), action == "start")
	if err != nil {
		return err
	}
	deadline, _ := j.ctx.Deadline()
	_ = ctl.SetWriteDeadline(deadline)
	if action == "result" {
		_ = ctl.SetReadDeadline(deadline)
	}
	j.ioMu.Lock()
	defer j.ioMu.Unlock()
	if j.closed || j.ctx.Err() != nil {
		return ErrUnavailable
	}
	// 取消时中断慢连接，避免工作区一直等到构建超时才释放。
	if action == "start" || action == "result" {
		stopped := make(chan struct{})
		stop := context.AfterFunc(j.ctx, func() {
			_ = ctl.SetReadDeadline(time.Now())
			_ = ctl.SetWriteDeadline(time.Now())
			close(stopped)
		})
		defer func() {
			if !stop() {
				<-stopped
			}
		}()
	}
	finish := func(res Result) {
		j.closed = true
		j.done <- res
	}
	switch action {
	case "start":
		if err := j.Start(name); err != nil {
			finish(Result{Failed: true})
			return err
		}
		data := j.Definition
		directory := j.Directory
		if j.Checkout != nil {
			var bindings []string
			if json.NewDecoder(http.MaxBytesReader(w, r.Body, 80<<10)).Decode(&bindings) != nil || len(bindings) > 1024 {
				finish(Result{Failed: true})
				return ErrInvalid
			}
			var lease *repository.CheckoutLease
			data.Source, lease, err = j.Checkout(j.ctx, bindings)
			if lease != nil {
				defer lease.Release()
				directory = lease.Directory
				if data.Script == nil && err == nil {
					// 控制面代检出时只传输实际构建上下文，不能扩大已授权的源码范围。
					directory, data.Dockerfile, err = cicd.BuildPaths(directory, data.ContextPath, data.Dockerfile)
					data.ContextPath = "."
				}
			}
			if err != nil || data.Source == nil || data.Source.ProjectID != j.project || (data.Source.CloneURL == "") != (directory != "") || j.ctx.Err() != nil {
				finish(Result{Failed: true})
				return errors.Join(ErrInvalid, err)
			}
		}
		data.Timeout = time.Until(deadline)
		w.Header().Set("Content-Type", "application/octet-stream")
		stream := assignmentWriter{w}
		if err = writeFrame(stream, data); err == nil && directory != "" {
			zip, _ := gzip.NewWriterLevel(stream, gzip.BestSpeed)
			err = dockerengine.WriteAgentSource(j.ctx, zip, directory)
			if err == nil {
				err = zip.Close()
			}
		}
		// 小任务可能完全留在 HTTP 缓冲区，显式刷新才能及时发现对端断开。
		if err == nil {
			if flushErr := ctl.Flush(); flushErr != nil && !errors.Is(flushErr, http.ErrNotSupported) {
				err = errors.Join(ErrInterrupted, flushErr)
			}
		}
		if errors.Is(err, ErrInterrupted) && j.ctx.Err() == nil {
			// 连接断开时请求上下文通常已取消，须在退出处理器前记录原始原因。
			h.logger.WarnContext(ctx, "向构建机下发任务或源码中断", "operation", "agent_transfer", "agent_id", id, "task_id", j.id, "err", err)
			j.closed = true
			close(j.done)
			return nil
		}
		if err != nil {
			finish(Result{Failed: true})
		}
		return err
	case "log":
		var chunk logChunk
		if json.NewDecoder(http.MaxBytesReader(w, r.Body, 128<<10)).Decode(&chunk) != nil || chunk.Sequence < 1 || chunk.Sequence > j.logSequence+1 {
			return ErrInvalid
		}
		if chunk.Sequence > j.logSequence {
			dest := j.Out
			if chunk.Stderr && j.Err != nil {
				dest = j.Err
			}
			if dest != nil {
				if _, err := dest.Write(chunk.Content); err != nil {
					return err
				}
			}
			j.logSequence = chunk.Sequence
		}
	case "result":
		result, err := j.readResult(http.MaxBytesReader(w, r.Body, 1250<<20))
		if err != nil {
			if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) || errors.Is(err, context.Canceled) || ctx.Err() != nil {
				w.WriteHeader(http.StatusServiceUnavailable)
				return nil
			}
			finish(Result{Failed: true})
			return err
		}
		// 本地镜像的运行时身份只取自通过认证并领取本次任务的构建机。
		result.AgentID = id
		finish(result)
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func (j *task) readResult(body io.Reader) (Result, error) {
	var r Result
	if err := readFrame(body, &r); err != nil {
		return Result{}, err
	}
	r.Script.ArtifactPath = ""
	r.Script.CachePaths = nil
	if r.Failed {
		return r, nil
	}
	if j.Script == nil {
		if j.LocalImage != "" {
			if r.Image.ImageRef != j.LocalImage || !dockerengine.IsValidImageID(r.Image.ImageID) || r.Image.SizeBytes < 0 {
				return Result{}, ErrInvalid
			}
		} else if !dockerengine.MatchesAgentImage(j.Image, r.Image) {
			return Result{}, ErrInvalid
		}
		return r, nil
	}
	if r.Script.ExitCode != 0 {
		return Result{}, ErrInvalid
	}
	if j.OutputDirectory == "" && j.CacheDirectory == "" {
		return r, nil
	}
	parent := j.OutputDirectory
	if parent == "" {
		parent = j.CacheDirectory
	}
	dir, err := os.MkdirTemp(parent, "transfer-")
	if err != nil {
		return Result{}, err
	}
	ok := false
	defer func() {
		if !ok {
			_ = os.RemoveAll(dir)
		}
	}()
	root, err := readArchive(body, dir, false)
	if err != nil {
		return Result{}, err
	}
	if j.OutputDirectory != "" {
		if len(j.Script.NamedOutputs) > 0 {
			r.Script.ArtifactPath = filepath.Join(root, "artifact", "groups")
			if info, e := os.Stat(r.Script.ArtifactPath); e != nil || !info.IsDir() {
				return Result{}, ErrInvalid
			}
		} else {
			r.Script.ArtifactPath, err = singleEntry(filepath.Join(root, "artifact"))
		}
		if err != nil {
			return Result{}, err
		}
	}
	if j.CacheDirectory == "" {
		ok = true
		return r, nil
	}
	r.Script.CachePaths = map[string]string{}
	for i, key := range j.Script.CachePaths {
		cache, err := singleEntry(filepath.Join(root, "cache", fmt.Sprintf("cache-%d", i)))
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return Result{}, err
		}
		r.Script.CachePaths[key] = cache
	}
	ok = true
	return r, nil
}
func singleEntry(dir string) (string, error) {
	items, err := os.ReadDir(dir)
	if err != nil {
		return "", err
	}
	if len(items) != 1 {
		return "", ErrInvalid
	}
	return filepath.Join(dir, items[0].Name()), nil
}
