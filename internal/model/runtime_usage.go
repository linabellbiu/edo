package model

import "time"

// RuntimeUsageSample 记录同一运行位置的一次完整实测值，At 取参与汇总的最早采样时间。
type RuntimeUsageSample struct {
	At            time.Time `json:"at"`
	CPUMillicores float64   `json:"cpu_millicores"`
	MemoryBytes   uint64    `json:"memory_bytes"`
}
