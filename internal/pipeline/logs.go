package pipeline

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"gorm.io/gorm"

	"edo/internal/database"
	"edo/internal/model"
)

const (
	maximumRunLogMessageBytes  = 16 * 1024
	maximumPipelineRunLogBytes = 2 * 1024 * 1024
	maximumBuildLogBytes       = 2 * 1024 * 1024
	buildLogChunkBytes         = 8 * 1024
)

const pipelineRunLogTruncatedMessage = "…本次流水线日志已达到 2 MiB 上限，后续日志不再保存"

var ErrInvalidExecutionLogFilter = errors.New("日志查询条件无效")
var ErrPipelineLogNodeNotFound = errors.New("该任务不属于本次流水线运行")

type ExecutionLogFilter struct {
	BeforeID uint64
	Limit    int
	Level    string
	Query    string
}

type ExecutionLogView struct {
	ID              uint64    `json:"id"`
	PipelineRunID   string    `json:"pipeline_run_id"`
	ApplicationID   string    `json:"application_id"`
	ApplicationName string    `json:"application_name"`
	Stage           string    `json:"stage"`
	Level           string    `json:"level"`
	Message         string    `json:"message"`
	CreatedAt       time.Time `json:"created_at"`
}

func (s *Service) ListExecutionLogs(ctx context.Context, filter ExecutionLogFilter) ([]ExecutionLogView, error) {
	if filter.Limit < 1 || filter.Limit > 500 {
		filter.Limit = 100
	}
	filter.Level = strings.ToLower(strings.TrimSpace(filter.Level))
	if filter.Level != "" && filter.Level != "info" && filter.Level != "output" &&
		filter.Level != "warning" && filter.Level != "error" && filter.Level != "success" && filter.Level != "stderr" && filter.Level != "command" {
		return nil, fmt.Errorf("%w：日志级别无效", ErrInvalidExecutionLogFilter)
	}
	filter.Query = strings.TrimSpace(filter.Query)
	if len(filter.Query) > 128 {
		return nil, fmt.Errorf("%w：日志搜索内容过长", ErrInvalidExecutionLogFilter)
	}

	query := s.db.WithContext(ctx).Table("pipeline_run_logs AS log").
		Select(`log.id, log.pipeline_run_id, run.application_id,
			COALESCE(application.name, '') AS application_name,
			log.stage, log.level, log.message, log.created_at`).
		Joins("JOIN pipeline_runs AS run ON run.uuid = log.pipeline_run_id").
		Joins("LEFT JOIN applications AS application ON application.uuid = run.application_id").
		Order("log.id DESC").Limit(filter.Limit)
	if scope, ok := database.DepartmentScopeFromContext(ctx); ok && !scope.AllDepartments {
		if scope.DepartmentID == "" {
			return nil, database.ErrDepartmentScopeRequired
		}
		query = query.Where("run.department_id = ?", scope.DepartmentID)
	}
	if scope, ok := database.DepartmentScopeFromContext(ctx); ok && scope.ProjectID != "" {
		query = query.Where("run.project_id = ?", scope.ProjectID)
	}
	if filter.BeforeID > 0 {
		query = query.Where("log.id < ?", filter.BeforeID)
	}
	if filter.Level != "" {
		query = query.Where("log.level = ?", filter.Level)
	}
	if filter.Query != "" {
		pattern := "%" + strings.ToLower(filter.Query) + "%"
		query = query.Where("LOWER(log.message) LIKE ? OR LOWER(log.stage) LIKE ? OR LOWER(application.name) LIKE ? OR LOWER(log.pipeline_run_id) LIKE ?", pattern, pattern, pattern, pattern)
	}
	var logs []ExecutionLogView
	if err := query.Scan(&logs).Error; err != nil {
		return nil, fmt.Errorf("查询流水线日志失败: %w", err)
	}
	return logs, nil
}

func (s *Service) ListRunLogs(
	ctx context.Context,
	runID string,
	afterID uint64,
	limit int,
) ([]model.PipelineRunLog, model.PipelineRunStatus, error) {
	return s.ListNodeRunLogs(ctx, runID, "", afterID, limit)
}

// ListNodeRunLogs 按运行快照中的任务 ID 读取；空任务 ID 表示整个运行。
func (s *Service) ListNodeRunLogs(ctx context.Context, runID, nodeID string, afterID uint64, limit int) ([]model.PipelineRunLog, model.PipelineRunStatus, error) {
	page, err := s.ReadRunLogPage(ctx, runID, nodeID, afterID, limit)
	return page.Logs, page.Status, err
}

type RunLogPage struct {
	Logs    []model.PipelineRunLog
	Status  model.PipelineRunStatus
	Trigger *RunTriggerSnapshot
}

func (s *Service) ReadRunLogPage(ctx context.Context, runID, nodeID string, afterID uint64, limit int) (RunLogPage, error) {
	if limit < 1 || limit > 500 {
		limit = 200
	}
	var page RunLogPage
	var run model.PipelineRun
	fields := []string{"uuid", "status"}
	if nodeID != "" {
		fields = append(fields, "workflow_snapshot", "current_node_id", "stage", "trigger", "trigger_action",
			"source_branch", "target_branch", "ref", "commit_sha", "commit_message", "created_at", "created_by",
			"retry_of_id", "release_plan_execution_id", "workflow_revision", "message")
	}
	if err := s.db.WithContext(ctx).Select(fields).First(&run, "uuid = ?", strings.TrimSpace(runID)).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return page, ErrPipelineRunNotFound
		}
		return page, err
	}
	query := s.db.WithContext(ctx).Where("pipeline_run_id = ? AND id > ?", run.ID, afterID)
	if nodeID != "" {
		snapshot, err := parseWorkflowSnapshot(&run)
		if err != nil {
			return page, err
		}
		if _, found := workflowFindNode(snapshot.Source, snapshot.Stages, nodeID); !found {
			return page, ErrPipelineLogNodeNotFound
		}
		query = query.Where("node_id = ?", nodeID)
		var task model.PipelineNodeRun
		err = s.db.WithContext(ctx).Select("status").Where("pipeline_run_id = ? AND node_id = ?", run.ID, nodeID).First(&task).Error
		if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
			return page, err
		}
		if snapshot.Source.ID == nodeID {
			page.Trigger = triggerSnapshot(&run, nodeID)
			// 代码源通常没有执行任务记录，进入下游后不继承下游任务的状态。
			if errors.Is(err, gorm.ErrRecordNotFound) && run.CurrentNodeID != nodeID &&
				(run.CurrentNodeID != "" || run.Stage != string(model.WorkflowNodeTrigger)) {
				run.Status = model.PipelineRunSucceeded
			}
		}
		if err == nil && (nodeFinished(task.Status) || !nodeFinished(run.Status)) {
			run.Status = task.Status
		}
	}
	if err := query.
		Order("id ASC").Limit(limit).Find(&page.Logs).Error; err != nil {
		return RunLogPage{}, err
	}
	page.Status = run.Status
	return page, nil
}

func (s *Service) appendRunLog(ctx context.Context, runID, stage, level, message string) {
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		return s.appendRunLogInTransaction(ctx, tx, runID, stage, level, message)
	})
	if err != nil && s.logger != nil {
		s.logger.Error("写入流水线执行日志失败", "operation", "pipeline_log_append", "pipeline_run_id", runID, "stage", stage, "err", err)
	}
	if err == nil {
		s.realtime.LogsChanged(ctx, runID)
	}
}

// 状态收敛可复用同一事务写入日志；配额通过条件更新原子预占，不再对流水线运行行加排他锁，
// 避免与状态机推进互相等待。通知由提交后的调用方发送。
func (s *Service) appendRunLogInTransaction(ctx context.Context, tx *gorm.DB, runID, stage, level, message string) error {
	if node, ok := ctx.Value(pipelineNodeLogKey{}).(pipelineNodeLog); ok && node.name != "" {
		message = "[" + node.name + "] " + message
	}
	message = normalizeRunLogMessage(message)
	if strings.TrimSpace(runID) == "" || message == "" {
		return nil
	}
	stage = truncateRunLogText(strings.TrimSpace(stage), 32)
	level = truncateRunLogText(strings.TrimSpace(level), 16)
	if level == "" {
		level = "info"
	}
	payloadLimit := maximumPipelineRunLogBytes - len(pipelineRunLogTruncatedMessage)
	node, _ := ctx.Value(pipelineNodeLogKey{}).(pipelineNodeLog)

	// 先按整条消息原子预占配额。条件更新同时校验"未截断"和"不超过上限"，
	// 并发写入即使读到相同的旧值，也只会有一方预占成功。
	stored := message
	reserved, err := reserveRunLogBytes(tx, runID, len(stored), payloadLimit)
	if err != nil {
		return err
	}
	if !reserved {
		// 剩余配额不足以放下整条消息：读取当前用量，决定截断还是部分写入。
		var run model.PipelineRun
		if err := tx.Select("uuid", "log_bytes", "log_truncated").First(&run, "uuid = ?", runID).Error; err != nil {
			return err
		}
		if run.LogTruncated {
			return nil
		}
		remaining := payloadLimit - int(run.LogBytes)
		if remaining > 0 {
			stored = truncateUTF8Bytes(message, remaining)
			if stored != "" {
				reserved, err = reserveRunLogBytes(tx, runID, len(stored), payloadLimit)
				if err != nil {
					return err
				}
			}
			if !reserved {
				stored = ""
			}
		}
		if err := insertRunLog(tx, runID, node.id, stage, level, stored); err != nil {
			return err
		}
		return markRunLogTruncated(tx, runID, node, stage)
	}

	if err := insertRunLog(tx, runID, node.id, stage, level, stored); err != nil {
		return err
	}
	// 配额刚好用尽时也要记录截断，避免后续消息悄悄丢失。
	var run model.PipelineRun
	if err := tx.Select("uuid", "log_bytes").First(&run, "uuid = ?", runID).Error; err != nil {
		return err
	}
	if int(run.LogBytes) >= payloadLimit {
		return markRunLogTruncated(tx, runID, node, stage)
	}
	return nil
}

// reserveRunLogBytes 以条件更新原子增加日志用量。只有未截断且不超过上限时才会成功。
func reserveRunLogBytes(tx *gorm.DB, runID string, size, payloadLimit int) (bool, error) {
	if size <= 0 {
		return true, nil
	}
	result := tx.Model(&model.PipelineRun{}).
		Where("uuid = ? AND log_truncated = ? AND log_bytes + ? <= ?", runID, false, size, payloadLimit).
		UpdateColumn("log_bytes", gorm.Expr("log_bytes + ?", size))
	if result.Error != nil {
		return false, result.Error
	}
	return result.RowsAffected == 1, nil
}

func insertRunLog(tx *gorm.DB, runID, nodeID, stage, level, message string) error {
	if message == "" {
		return nil
	}
	return tx.Create(&model.PipelineRunLog{
		NodeID: nodeID, PipelineRunID: runID, Stage: stage, Level: level,
		Message: message, CreatedAt: time.Now().UTC(),
	}).Error
}

// markRunLogTruncated 写入截断提示，并把运行标记为已截断。条件更新保证只写一次。
func markRunLogTruncated(tx *gorm.DB, runID string, node pipelineNodeLog, stage string) error {
	result := tx.Model(&model.PipelineRun{}).
		Where("uuid = ? AND log_truncated = ?", runID, false).
		UpdateColumns(map[string]any{
			"log_truncated": true,
			"log_bytes":     gorm.Expr("log_bytes + ?", len(pipelineRunLogTruncatedMessage)),
		})
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected != 1 {
		return nil
	}
	return insertRunLog(tx, runID, node.id, stage, "warning", pipelineRunLogTruncatedMessage)
}


func truncateUTF8Bytes(value string, limit int) string {
	if limit <= 0 {
		return ""
	}
	if len(value) <= limit {
		return value
	}
	value = value[:limit]
	for value != "" && !utf8.ValidString(value) {
		value = value[:len(value)-1]
	}
	return value
}

func normalizeRunLogMessage(message string) string {
	message = strings.ToValidUTF8(message, "�")
	message = strings.ReplaceAll(message, "\x00", "")
	if len(message) <= maximumRunLogMessageBytes {
		return message
	}
	message = message[:maximumRunLogMessageBytes]
	for !utf8.ValidString(message) {
		message = message[:len(message)-1]
	}
	return message + "\n…单条日志过长，已截断"
}

func truncateRunLogText(value string, limit int) string {
	if len(value) <= limit {
		return value
	}
	return value[:limit]
}

type buildLogWriter struct {
	service      *Service
	ctx          context.Context
	runID        string
	stage        string
	outputName   string
	mutex        sync.Mutex
	pending      []byte
	written      int
	truncated    bool
	lastFlush    time.Time
	redactions   [][]byte
	level        string
	flushLines   bool
	finalContext context.Context
	finalCancel  context.CancelFunc
	closed       bool
}

type executionLogStreams struct{ stdout, stderr io.WriteCloser }

func (s *executionLogStreams) Write(value []byte) (int, error) { return s.stdout.Write(value) }
func (s *executionLogStreams) Stderr() io.Writer               { return s.stderr }
func (s *executionLogStreams) Close() error                    { return errors.Join(s.stdout.Close(), s.stderr.Close()) }

// stderr 记录输出来源；任务是否失败仍由真实退出结果决定，不猜测文本含义。
func (s *Service) newExecutionLogStreams(ctx context.Context, runID, stage, name string, redactions ...string) *executionLogStreams {
	stdout := s.newLeveledExecutionLogWriter(ctx, runID, stage, name, "output", redactions...)
	stderr := s.newLeveledExecutionLogWriter(ctx, runID, stage, name, "stderr", redactions...)
	stdout.flushLines, stderr.flushLines = true, true
	return &executionLogStreams{stdout: stdout, stderr: stderr}
}

func (s *Service) newBuildLogWriter(ctx context.Context, runID, stage string, redactions ...string) io.WriteCloser {
	return s.newExecutionLogWriter(ctx, runID, stage, "构建", redactions...)
}

func (s *Service) newExecutionLogWriter(
	ctx context.Context,
	runID, stage, outputName string,
	redactions ...string,
) io.WriteCloser {
	return s.newLeveledExecutionLogWriter(ctx, runID, stage, outputName, "output", redactions...)
}

func (s *Service) newLeveledExecutionLogWriter(ctx context.Context, runID, stage, outputName, level string, redactions ...string) *buildLogWriter {
	outputName = strings.TrimSpace(outputName)
	if outputName == "" {
		outputName = "任务"
	}
	return &buildLogWriter{
		service: s, ctx: ctx, runID: runID, stage: stage,
		outputName: outputName, lastFlush: time.Now(), redactions: normalizeLogRedactions(redactions),
		level: level,
	}
}

func (w *buildLogWriter) Write(value []byte) (int, error) {
	w.mutex.Lock()
	defer w.mutex.Unlock()
	originalLength := len(value)
	if w.closed || w.truncated || originalLength == 0 {
		return originalLength, nil
	}
	remaining := maximumBuildLogBytes - w.written
	if remaining <= 0 {
		w.markTruncated()
		return originalLength, nil
	}
	if len(value) > remaining {
		value = value[:remaining]
		w.truncated = true
	}
	w.written += len(value)
	w.pending = append(w.pending, value...)
	w.flushCompleteChunks()
	if w.truncated {
		w.flushFinal()
		w.append("warning", w.outputName+"输出超过 2 MiB，后续日志已截断。\n")
	}
	return originalLength, nil
}

func (w *buildLogWriter) Close() error {
	w.mutex.Lock()
	defer w.mutex.Unlock()
	if w.closed {
		return nil
	}
	w.beginFinalFlush()
	defer w.finalCancel()
	w.flushFinal()
	w.closed = true
	return nil
}

func (w *buildLogWriter) flushCompleteChunks() {
	for len(w.pending) >= buildLogChunkBytes {
		cut := bytes.LastIndexByte(w.pending[:buildLogChunkBytes], '\n')
		if cut < 0 {
			cut = buildLogChunkBytes
		} else {
			cut++
		}
		cut = w.safeFlushLength(cut)
		if cut == 0 {
			break
		}
		w.flush(cut)
	}
	if len(w.pending) > 0 && bytes.IndexByte(w.pending, '\n') >= 0 && (w.flushLines || time.Since(w.lastFlush) >= 250*time.Millisecond) {
		cut := bytes.LastIndexByte(w.pending, '\n') + 1
		if cut = w.safeFlushLength(cut); cut > 0 {
			w.flush(cut)
		}
	}
}

func (w *buildLogWriter) flushFinal() {
	if len(w.pending) == 0 {
		return
	}
	pending := w.pending
	if w.truncated || w.ctx.Err() != nil {
		// 配额或取消可能切断一段秘密；完整替换之前先保护未完成的尾部，正常关闭不改写普通文本。
		cut := len(pending)
		for _, secret := range w.redactions {
			for prefix := min(len(secret), len(pending)); prefix > 0; prefix-- {
				if bytes.HasSuffix(pending, secret[:prefix]) {
					cut = min(cut, len(pending)-prefix)
					break
				}
			}
		}
		if cut < len(pending) {
			// 尾部秘密可能与前面的完整秘密重叠；继续收缩到安全边界，避免裁剪后留下其前缀。
			cut = w.safeFlushLength(cut)
			pending = append(append([]byte(nil), pending[:cut]...), []byte("[已脱敏]")...)
		}
	}
	message := redactLogBytes(pending, w.redactions)
	w.pending = nil
	for len(message) > 0 {
		cut := min(len(message), buildLogChunkBytes)
		if safe := ansiFrameBoundary(message, cut); safe > 0 {
			cut = safe
		}
		w.lastFlush = time.Now()
		w.append(w.logLevel(), string(message[:cut]))
		message = message[cut:]
	}
}

func (w *buildLogWriter) flush(length int) {
	message := string(redactLogBytes(w.pending[:length], w.redactions))
	w.pending = w.pending[length:]
	w.lastFlush = time.Now()
	w.append(w.logLevel(), message)
}

// 执行超时后仍归档已经收到的尾部输出，保留项目与节点范围，并限制数据库等待时间。
func (w *buildLogWriter) append(level, message string) {
	if w.ctx.Err() != nil {
		w.beginFinalFlush()
	}
	if w.finalContext != nil {
		if w.finalContext.Err() == nil {
			w.service.appendRunLog(w.finalContext, w.runID, w.stage, level, message)
		}
		return
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(w.ctx), 5*time.Second)
	defer cancel()
	w.service.appendRunLog(ctx, w.runID, w.stage, level, message)
}

func (w *buildLogWriter) beginFinalFlush() {
	if w.finalContext == nil {
		w.finalContext, w.finalCancel = context.WithTimeout(context.WithoutCancel(w.ctx), 5*time.Second)
	}
}

func (w *buildLogWriter) logLevel() string {
	if w.level == "" {
		return "output"
	}
	return w.level
}

func (w *buildLogWriter) markTruncated() {
	w.truncated = true
	w.append("warning", w.outputName+"输出超过 2 MiB，后续日志已截断。\n")
}

func (w *buildLogWriter) safeFlushLength(length int) int {
	length = ansiFrameBoundary(w.pending, length)
	if length <= 0 || len(w.redactions) == 0 {
		return length
	}
	for {
		original := length
		for _, secret := range w.redactions {
			maximumPrefix := min(len(secret)-1, length)
			for prefixLength := maximumPrefix; prefixLength > 0; prefixLength-- {
				start := length - prefixLength
				if bytes.Equal(w.pending[start:length], secret[:prefixLength]) {
					length = start
					break
				}
			}
		}
		length = ansiFrameBoundary(w.pending, length)
		if length == original || length == 0 {
			return length
		}
	}
}

// 日志记录边界不得切开 CSI 帧；颜色及装饰的语义由前端标准 ANSI 库解析。
func ansiFrameBoundary(value []byte, limit int) int {
	if limit <= 0 {
		return limit
	}
	start := bytes.LastIndexByte(value[:limit], 0x1b)
	if start < 0 {
		return limit
	}
	if start+1 == limit {
		return start
	}
	if value[start+1] != '[' {
		return limit
	}
	for _, code := range value[start+2 : limit] {
		if code >= 0x40 && code <= 0x7e {
			return limit
		}
	}
	return start
}

func normalizeLogRedactions(values []string) [][]byte {
	unique := make(map[string]struct{}, len(values))
	for _, value := range values {
		if value != "" {
			unique[value] = struct{}{}
		}
	}
	result := make([][]byte, 0, len(unique))
	for value := range unique {
		result = append(result, []byte(value))
	}
	sort.Slice(result, func(i, j int) bool { return len(result[i]) > len(result[j]) })
	return result
}

func redactLogBytes(message []byte, redactions [][]byte) []byte {
	result := append([]byte(nil), message...)
	for _, secret := range redactions {
		result = bytes.ReplaceAll(result, secret, []byte("[已脱敏]"))
	}
	return result
}

type pipelineNodeLogKey struct{}
type pipelineNodeLog struct{ id, name string }

func withPipelineNodeLog(ctx context.Context, id, name string) context.Context {
	return context.WithValue(ctx, pipelineNodeLogKey{}, pipelineNodeLog{id: id, name: name})
}
