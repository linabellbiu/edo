package monitoringrange

import (
	"testing"
	"time"
)

func TestMonitoringRanges(t *testing.T) {
	for _, seconds := range []int{300, 900, 1800, 3600, 10800, 21600, 43200, 86400, 259200, 604800} {
		window := time.Duration(seconds) * time.Second
		if !Valid(seconds) || !ValidDuration(window) || ValidDuration(window+time.Nanosecond) {
			t.Fatalf("查询范围校验错误: %d 秒", seconds)
		}
	}
	for _, seconds := range []int{-1, 0, 60, 301, 7200, 172800, 604801, 1209600} {
		if Valid(seconds) || ValidDuration(time.Duration(seconds)*time.Second) {
			t.Fatalf("接受未支持的查询范围: %d 秒", seconds)
		}
	}
}
