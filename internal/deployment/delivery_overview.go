package deployment

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"gorm.io/gorm"

	"edo/internal/deliverymetrics"
	"edo/internal/model"
)

type DeliveryDay struct {
	Date       string  `gorm:"column:day_key" json:"date"`
	Total      int64   `json:"total"`
	Succeeded  int64   `json:"succeeded"`
	Failed     int64   `json:"failed"`
	Rollbacks  int64   `json:"rollbacks"`
	Timed      int64   `json:"timed"`
	DurationMS float64 `json:"duration_ms"`
}

type RecentDelivery struct {
	ApplicationID   string                    `json:"application_id,omitempty"`
	ApplicationName string                    `json:"application_name,omitempty"`
	PipelineRunID   string                    `json:"pipeline_run_id,omitempty"`
	TargetName      string                    `json:"target_name"`
	Version         string                    `json:"version"`
	RequestedBy     string                    `json:"requested_by"`
	Status          model.DeploymentStatus    `json:"status"`
	Operation       model.DeploymentOperation `json:"operation"`
	CreatedAt       time.Time                 `json:"created_at"`
}

type DeliveryOverview struct {
	Days   []DeliveryDay    `json:"days"`
	Recent []RecentDelivery `json:"recent"`
}

func deliveryDurationSQL(db *gorm.DB) string {
	switch db.Dialector.Name() {
	case "postgres":
		return "EXTRACT(EPOCH FROM (finished_at - started_at)) * 1000"
	case "mysql":
		return "TIMESTAMPDIFF(MICROSECOND, started_at, finished_at) / 1000.0"
	default:
		return "ROUND((" + deliverymetrics.SQLiteDay("finished_at") + " - " + deliverymetrics.SQLiteDay("started_at") + ") * 86400000)"
	}
}

// 兼容应用 ID 仅记录在流水线上的部署。关联时同时约束项目和部门。
const deliveryRunJoin = "LEFT JOIN pipeline_runs AS r ON r.uuid = deployment_records.pipeline_run_id AND r.project_id = deployment_records.project_id AND r.department_id = deployment_records.department_id AND (deployment_records.application_id = '' OR deployment_records.application_id = r.application_id)"
const deliveryApplication = "COALESCE(NULLIF(deployment_records.application_id, ''), r.application_id)"

func deliveryOverviewError(ctx context.Context, operation string, err error) error {
	slog.Default().ErrorContext(ctx, "读取发布概览失败", "operation", operation, "err", err)
	return errors.New("读取发布概览失败，请稍后重试")
}

// DeliveryOverview 统计发布和回退请求。已结束且有完整有效时间的成功、失败记录才计入平均耗时。
func (s *Service) DeliveryOverview(ctx context.Context, window deliverymetrics.Window, applications, users bool) (DeliveryOverview, error) {
	db := s.db.WithContext(ctx)
	duration := deliveryDurationSQL(db)
	valid := "(status IN ('succeeded','failed') AND started_at IS NOT NULL AND finished_at IS NOT NULL AND " + duration + " >= 0)"
	var counts []DeliveryDay
	err := window.Range(db.Model(&model.DeploymentRecord{})).
		Select(deliverymetrics.DaySQL(db) + ` AS day_key, COUNT(*) AS total,
			SUM(CASE WHEN status = 'succeeded' THEN 1 ELSE 0 END) AS succeeded,
			SUM(CASE WHEN status = 'failed' THEN 1 ELSE 0 END) AS failed,
			SUM(CASE WHEN operation = 'rollback' THEN 1 ELSE 0 END) AS rollbacks,
			SUM(CASE WHEN ` + valid + ` THEN 1 ELSE 0 END) AS timed,
			SUM(CASE WHEN ` + valid + ` THEN ` + duration + ` ELSE 0 END) AS duration_ms`).
		Group("day_key").Find(&counts).Error
	if err != nil {
		return DeliveryOverview{}, deliveryOverviewError(ctx, "delivery_overview", err)
	}
	result := DeliveryOverview{Days: make([]DeliveryDay, window.Days), Recent: make([]RecentDelivery, 0, 6)}
	byDate := make(map[string]DeliveryDay, len(counts))
	for _, count := range counts {
		byDate[count.Date] = count
	}
	for i := range result.Days {
		date := window.Start.AddDate(0, 0, i).Format(time.DateOnly)
		result.Days[i] = byDate[date]
		result.Days[i].Date = date
	}
	q := db.Model(&model.DeploymentRecord{})
	columns := "deployment_records.target_name, deployment_records.pipeline_run_id, deployment_records.status, deployment_records.operation, deployment_records.created_at, COALESCE(NULLIF(deployment_records.image_display, ''), deployment_records.image) AS version"
	if applications {
		visible := db.Model(&model.Application{}).Select("uuid, name, project_id, department_id")
		q = q.Joins(deliveryRunJoin).Joins("LEFT JOIN (?) AS a ON a.uuid = "+deliveryApplication+" AND a.project_id = deployment_records.project_id AND a.department_id = deployment_records.department_id", visible)
		columns += ", a.uuid AS application_id, a.name AS application_name"
	}
	if users {
		q = q.Joins("LEFT JOIN users AS actor ON actor.uuid = deployment_records.requested_by AND actor.department_id = deployment_records.department_id")
		columns += ", COALESCE(NULLIF(actor.nickname,''), actor.username, deployment_records.requested_by) AS requested_by"
	} else {
		columns += ", deployment_records.requested_by"
	}
	if err := q.Select(columns).Order("deployment_records.created_at DESC, deployment_records.id DESC").Limit(6).Find(&result.Recent).Error; err != nil {
		return DeliveryOverview{}, deliveryOverviewError(ctx, "delivery_recent", err)
	}
	return result, nil
}

type ApplicationDelivery struct {
	State string `json:"state"`
	Total int64  `json:"total"`
}

// ApplicationDeliveryStates 以所属项目中每个应用的最后一次部署为准，发布结果不代表实时实例健康。
func (s *Service) ApplicationDeliveryStates(ctx context.Context) ([]ApplicationDelivery, error) {
	db := s.db.WithContext(ctx)
	latest := db.Model(&model.DeploymentRecord{}).Joins(deliveryRunJoin).
		Select(deliveryApplication + " AS app_id, MAX(deployment_records.id) AS attempt").
		Group(deliveryApplication)
	var result []ApplicationDelivery
	err := db.Model(&model.Application{}).
		Joins("LEFT JOIN (?) AS last_attempt ON last_attempt.app_id = applications.uuid", latest).
		Joins("LEFT JOIN deployment_records AS d ON d.id = last_attempt.attempt AND d.project_id = applications.project_id AND d.department_id = applications.department_id").
		Select(`CASE WHEN applications.is_active = FALSE THEN 'disabled'
			WHEN d.id IS NULL THEN 'undeployed'
			WHEN d.runtime_deleted_at IS NOT NULL THEN 'removed'
			ELSE d.status END AS state, COUNT(*) AS total`).
		Group("state").Find(&result).Error
	if err != nil {
		return nil, deliveryOverviewError(ctx, "delivery_application_states", err)
	}
	return result, nil
}
