// Package deliverymetrics 定义首页与监控共用的自然日口径。
package deliverymetrics

import (
	"time"

	"gorm.io/gorm"
)

type Window struct {
	Start, End time.Time
	Days       int
}

func NewWindow(now time.Time, days int) Window {
	// 与 EDO 数据库会话时区一致。统计截止请求时间，排除未来记录。
	loc := time.FixedZone("UTC+8", 8*60*60)
	now = now.In(loc)
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, loc)
	return Window{today.AddDate(0, 0, 1-days), now, days}
}

func (w Window) Range(q *gorm.DB) *gorm.DB {
	return q.Where("created_at >= ? AND created_at <= ?", w.Start, w.End)
}

func DaySQL(db *gorm.DB) string {
	switch db.Dialector.Name() {
	case "postgres":
		return "to_char(created_at, 'YYYY-MM-DD')"
	default:
		return "DATE_FORMAT(created_at, '%Y-%m-%d')"
	}
}
