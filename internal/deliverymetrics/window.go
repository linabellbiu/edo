// Package deliverymetrics 定义首页与监控共用的自然日口径。
package deliverymetrics

import (
	"fmt"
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
	if q.Dialector.Name() == "sqlite" {
		// SQLite 文本时间可以带不同偏移量，不能直接按字符串比较。
		return q.Where(SQLiteDay("created_at")+" BETWEEN julianday(?) AND julianday(?)", w.Start.Format(time.RFC3339Nano), w.End.Format(time.RFC3339Nano))
	}
	return q.Where("created_at >= ? AND created_at <= ?", w.Start, w.End)
}

func DaySQL(db *gorm.DB) string {
	switch db.Dialector.Name() {
	case "postgres":
		return "to_char(created_at, 'YYYY-MM-DD')"
	case "mysql":
		return "DATE_FORMAT(created_at, '%Y-%m-%d')"
	default:
		return "date(" + SQLiteDay("created_at") + ", '+8 hours')"
	}
}

// SQLiteDay 兼容标准时间和项目 SQLite 驱动写入的 Go 时间（含可变精度小数及 ±HHMM 时区）。
// 列名由调用处固定，不能传入请求参数。
func SQLiteDay(column string) string {
	return fmt.Sprintf(`COALESCE(julianday(%[1]s), julianday(
  substr(%[1]s, 1, instr(substr(%[1]s, 12), ' ') + 10) ||
  substr(%[1]s, instr(substr(%[1]s, 12), ' ') + 12, 3) || ':' ||
  substr(%[1]s, instr(substr(%[1]s, 12), ' ') + 15, 2)
 ))`, column)
}
