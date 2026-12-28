package assistant

import (
	"context"
	"errors"
	"time"

	"edo/internal/access"
	"edo/internal/database"
	"edo/internal/model"
)

type healthRecord struct {
	ID        string    `gorm:"column:uuid" json:"id"`
	Status    string    `json:"status"`
	UpdatedAt time.Time `json:"updated_at"`
}

// 只汇总近期记录。检查日志和运行实例另走各自的权限及身份校验。
func (t *assistantTool) projectHealth(ctx context.Context) (any, error) {
	const sampleLimit = 30
	const exampleLimit = 3
	checks := map[string]any{}
	unavailable := []string{}
	for _, source := range []struct {
		name       string
		permission string
		table      any
	}{
		{name: "pipeline_runs", permission: "pipeline_run.read", table: &model.PipelineRun{}},
		{name: "deployments", permission: "deployment.read", table: &model.DeploymentRecord{}},
		{name: "tasks", permission: "task.read", table: &model.Job{}},
	} {
		if err := t.require(ctx, source.permission); err != nil {
			if !errors.Is(err, ErrForbidden) {
				return nil, err
			}
			unavailable = append(unavailable, source.name)
			continue
		}
		rows := []healthRecord{}
		err := t.diagnosticQuery(ctx).Model(source.table).
			Select("uuid", "status", "updated_at").Order("id DESC").Limit(sampleLimit + 1).Find(&rows).Error
		if err != nil {
			return nil, t.service.failure(ctx, "assistant_health", err, ErrDiagnosticRead, "source", source.name)
		}
		more := len(rows) > sampleLimit
		rows = rows[:min(len(rows), sampleLimit)]
		counts := map[string]int{}
		examples := []healthRecord{}
		for _, record := range rows {
			counts[record.Status]++
			if record.Status != "failed" && record.Status != "blocked" {
				continue
			}
			if len(examples) < exampleLimit {
				examples = append(examples, record)
			}
		}
		checks[source.name] = map[string]any{
			"sample_size": len(rows), "status_counts": counts, "truncated": more,
			"recent_failed_or_blocked": examples,
		}
	}
	return map[string]any{
		"checks": checks, "unavailable": unavailable,
		"coverage": "每类按创建顺序取最近30条，最多列举3条失败或阻塞记录。只反映历史记录，未检查实时健康状态。未授权的类别不计入。",
	}, nil
}

func (t *assistantTool) buildAgentDiagnostics(ctx context.Context) (any, error) {
	if err := t.require(ctx, access.PermissionConfigRead); err != nil {
		return nil, err
	}
	if t.service.deps.BuildAgents == nil {
		return map[string]any{"unavailable": true, "reason": "构建机状态服务尚未连接"}, nil
	}
	scope, _ := database.DepartmentScopeFromContext(ctx)
	view := t.service.deps.BuildAgents.View(scope.ProjectID)
	const limit = 20
	nodes := []map[string]any{}
	for _, node := range view.Nodes[:min(limit, len(view.Nodes))] {
		// 离线节点的上次负载已过期，不能作为实时值或补零。
		row := map[string]any{
			"id": node.ID, "name": safeText(redact(node.Name), 128), "online": node.Online,
			"enabled": node.Enabled, "last_seen": node.LastSeen, "capacity": node.Capacity,
			"effective_capacity": node.EffectiveCapacity, "active": node.Active, "load_limit": node.LoadLimit,
		}
		if node.Online {
			row["ready"], row["platform"] = node.Ready, node.Platform
			row["cpu_percent"], row["memory_percent"] = node.CPU, node.Memory
		}
		nodes = append(nodes, row)
	}
	return map[string]any{
		"enabled": view.Enabled, "required": view.Required, "queued": view.Queued,
		"offline_seconds": view.Offline, "nodes": nodes, "truncated": len(view.Nodes) > limit,
		"coverage": "仅当前项目的独立构建机。未启用时不能据此判断内置构建器状态。任务还需匹配平台等调度条件。",
	}, nil
}
