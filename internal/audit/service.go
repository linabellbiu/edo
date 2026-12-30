package audit

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"

	"edo/internal/model"
)

type RecordInput struct {
	ActorUserID  string
	Action       string
	ResourceType string
	ResourceID   string
	Result       model.AuditResult
	RequestID    string
	ClientIP     string
	UserAgent    string
	Metadata     map[string]any
}

type Service struct {
	db *gorm.DB
}

func NewService(db *gorm.DB) *Service { return &Service{db: db} }

func (s *Service) Record(ctx context.Context, input RecordInput) error {
	metadata, err := json.Marshal(input.Metadata)
	if err != nil {
		return fmt.Errorf("序列化审计元数据失败: %w", err)
	}
	var actorUserID *string
	if input.ActorUserID != "" {
		actorUserID = &input.ActorUserID
	}
	entry := model.AuditLog{
		ID: uuid.NewString(), ActorUserID: actorUserID, Action: input.Action,
		ResourceType: input.ResourceType, ResourceID: input.ResourceID,
		Result: input.Result, RequestID: input.RequestID, ClientIP: input.ClientIP,
		UserAgent: input.UserAgent, Metadata: json.RawMessage(metadata), CreatedAt: time.Now().UTC(),
	}
	if err := s.db.WithContext(ctx).Create(&entry).Error; err != nil {
		return fmt.Errorf("写入审计日志失败: %w", err)
	}
	return nil
}

func (s *Service) List(ctx context.Context, limit int, before time.Time) ([]model.AuditLog, error) {
	page, err := s.ListPage(ctx, limit, before, 0)
	if err != nil {
		return nil, err
	}
	return page.Logs, nil
}

type Page struct {
	Logs       []model.AuditLog `json:"audit_logs"`
	HasMore    bool             `json:"has_more"`
	NextCursor string           `json:"next_cursor"`
}

type NumberedPage struct {
	Page
	Number   int64  `json:"page"`
	Limit    int    `json:"limit"`
	Total    int64  `json:"total"`
	Snapshot string `json:"snapshot"`
}

func pageLimit(limit int) int {
	if limit < 1 || limit > 200 {
		return 50
	}
	return limit
}

func listQuery(db *gorm.DB, before time.Time) *gorm.DB {
	query := db.Model(&model.AuditLog{})
	if !before.IsZero() {
		query = query.Where("created_at < ?", before.UTC())
	}
	return query
}

func pageWithCursor(entries []model.AuditLog, hasMore bool) Page {
	page := Page{Logs: entries, HasMore: hasMore}
	if hasMore && len(entries) > 0 {
		// 使用实际返回末行的行号，不用时间作为游标，避免同时间戳或时间倒序时漏记录。
		page.NextCursor = strconv.FormatUint(entries[len(entries)-1].RowID, 10)
	}
	return page
}

func (s *Service) ListPage(ctx context.Context, limit int, before time.Time, cursor uint64) (*Page, error) {
	limit = pageLimit(limit)
	query := listQuery(s.db.WithContext(ctx), before).Order("id DESC").Limit(limit + 1)
	if cursor != 0 {
		query = query.Where("id < ?", cursor)
	}
	var entries []model.AuditLog
	if err := query.Find(&entries).Error; err != nil {
		return nil, fmt.Errorf("查询审计日志失败: %w", err)
	}
	return new(pageWithCursor(entries[:min(limit, len(entries))], len(entries) > limit)), nil
}

// ListNumberedPage 以首次查询的最高可见行号为上界，翻页时排除之后新增的日志。
func (s *Service) ListNumberedPage(ctx context.Context, number int64, limit int, before time.Time, snapshot uint64) (*NumberedPage, error) {
	result := &NumberedPage{Number: 1, Limit: pageLimit(limit)}
	// 同一次请求中的统计与明细必须读取同一批数据，并沿用模型的部门权限过滤。
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		query := listQuery(tx, before)
		if snapshot > 0 {
			query = query.Where("id <= ?", snapshot)
		}
		var summary struct {
			Total int64
			MaxID uint64
		}
		if err := query.Session(&gorm.Session{}).Select("COUNT(*) AS total, COALESCE(MAX(id), 0) AS max_id").Find(&summary).Error; err != nil {
			return fmt.Errorf("统计审计日志失败: %w", err)
		}
		if summary.Total == 0 {
			result.Logs = []model.AuditLog{}
			return nil
		}
		result.Total = summary.Total
		result.Snapshot = strconv.FormatUint(summary.MaxID, 10)
		// 先按总数收窄页码，再计算偏移量，避免超大页码溢出。
		size := int64(result.Limit)
		last := (result.Total-1)/size + 1
		result.Number = min(max(1, number), last)
		offset := (result.Number - 1) * size
		count := min(size, result.Total-offset)
		// 靠近末页时从最旧记录向前取一页，避免跳过几乎整张表。
		fromEnd := result.Total - offset - count
		reverse := fromEnd < offset
		order := "id DESC"
		if reverse {
			offset, order = fromEnd, "id ASC"
		}
		var entries []model.AuditLog
		if err := query.Order(order).Offset(int(offset)).Limit(int(count)).Find(&entries).Error; err != nil {
			return fmt.Errorf("查询审计日志明细失败: %w", err)
		}
		if reverse {
			slices.Reverse(entries)
		}
		result.Page = pageWithCursor(entries, result.Number < last)
		return nil
	}, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
	if err != nil {
		return nil, err
	}
	return result, nil
}
