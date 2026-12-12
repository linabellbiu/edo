// Package monitoringrange 统一监控图表的查询范围和历史保留上限。
package monitoringrange

import "time"

const Retention = 72 * time.Hour

// Valid 判断以秒为单位的查询范围，不把 7 天的显示范围当作存储期限。
func Valid(seconds int) bool {
	switch seconds {
	case 300, 900, 1800, 3600, 10800, 21600, 43200, 86400, 259200, 604800:
		return true
	default:
		return false
	}
}

func ValidDuration(window time.Duration) bool {
	return window > 0 && window <= 7*24*time.Hour && window%time.Second == 0 && Valid(int(window/time.Second))
}
