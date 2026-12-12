package realtime

import (
	"context"
	"fmt"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"

	"github.com/redis/go-redis/v9"
	"gorm.io/gorm"

	"edo/internal/database"
	"edo/internal/model"
)

// Bus 只传递失效通知；业务数据及日志仍从数据库按原权限读取。
// Pub/Sub 不保证补发，因此订阅建立、重连和低频校准都必须重新读取快照。
type Bus struct {
	db           *gorm.DB
	client       *redis.Client
	prefix       string
	logger       *slog.Logger
	ctx          context.Context
	cancel       context.CancelFunc
	done         chan struct{}
	queue        chan change
	lastOverflow atomic.Int64
}

type change struct {
	resource, id string
	scope        database.DepartmentScope
}

func New(db *gorm.DB, client *redis.Client, prefix string, logger *slog.Logger) *Bus {
	ctx, cancel := context.WithCancel(context.Background())
	bus := &Bus{db: db, client: client, prefix: fmt.Sprintf("%s:db%d:", prefix, client.Options().DB), logger: logger, ctx: ctx, cancel: cancel, done: make(chan struct{}), queue: make(chan change, 256)}
	go bus.run()
	return bus
}

func (b *Bus) Changed(ctx context.Context, resource, id string) {
	switch resource {
	case "applications", "application_sync", "pipeline_runs", "release_plans", "deployments", "deployment_plans":
		b.enqueue(ctx, resource, id)
	}
}

func (b *Bus) Close() { b.cancel(); <-b.done }

func (b *Bus) enqueue(ctx context.Context, resource, id string) {
	if b == nil {
		return
	}
	scope, _ := database.DepartmentScopeFromContext(ctx)
	select {
	case <-b.ctx.Done():
	case b.queue <- change{resource: resource, id: id, scope: scope}:
	default:
		now := time.Now().Unix()
		previous := b.lastOverflow.Load()
		if now-previous >= 60 && b.lastOverflow.CompareAndSwap(previous, now) {
			b.logger.Warn("实时通知缓冲已满，将由低频同步补齐", "operation", "realtime_overflow")
		}
	}
}

func (b *Bus) run() {
	defer close(b.done)
	for {
		select {
		case <-b.ctx.Done():
			return
		case first := <-b.queue:
			// 合并同一资源的突发输出，Redis 故障不得阻塞构建和发布。
			batch := map[change]struct{}{first: {}}
			timer := time.NewTimer(100 * time.Millisecond)
		collect:
			for len(batch) < 256 {
				select {
				case <-b.ctx.Done():
					timer.Stop()
					return
				case next := <-b.queue:
					batch[next] = struct{}{}
				case <-timer.C:
					break collect
				}
			}
			timer.Stop()
			// 只有部门、没有具体资源的通知才需要兜底。每批最多读一次，不跨批缓存。
			defaultProject := sync.OnceValue(func() string {
				ctx, cancel := context.WithTimeout(b.ctx, 250*time.Millisecond)
				defer cancel()
				id, err := database.CurrentDefaultProjectID(ctx, b.db)
				if err != nil {
					b.logger.WarnContext(ctx, "读取实时通知默认项目失败", "operation", "realtime_default_project", "err", err)
					return ""
				}
				return id
			})
			for item := range batch {
				if b.ctx.Err() != nil {
					return
				}
				if item.id == "" && item.scope.ProjectID == "" && item.scope.DepartmentID != "" && b.db != nil {
					item.scope.ProjectID = defaultProject()
				}
				ctx := database.WithDepartmentScope(b.ctx, item.scope)
				// 无请求范围的 Worker 使用资源自身已冻结的部门。
				if item.scope == (database.DepartmentScope{}) {
					ctx = b.ctx
				}
				if item.resource == "logs" {
					b.publishLogs(ctx, item.id)
				} else {
					b.publishChanged(ctx, item.resource, item.id)
				}
			}
		}
	}
}

func (b *Bus) publishChanged(ctx context.Context, resource, id string) {
	if b == nil {
		return
	}
	var record any
	switch resource {
	case "applications", "application_sync":
		record = &model.Application{}
	case "pipeline_runs":
		record = &model.PipelineRun{}
	case "release_plans":
		record = &model.ReleasePlan{}
	case "deployments":
		record = &model.DeploymentRecord{}
	case "deployment_plans":
		record = &model.DeploymentPlan{}
	default:
		return
	}
	ctx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	scope, _ := database.DepartmentScopeFromContext(ctx)
	departmentID := scope.DepartmentID
	projectID := scope.ProjectID
	applicationID := ""
	if id != "" {
		// 软删除后仍从原资源读取冻结的部门，不能按管理员当前部门推断。
		var row struct{ DepartmentID, ProjectID, ApplicationID string }
		columns := "department_id, project_id"
		switch resource {
		case "applications", "application_sync":
			columns += ", uuid AS application_id"
		case "pipeline_runs", "deployments":
			columns += ", application_id"
		}
		if err := b.db.WithContext(ctx).Unscoped().Model(record).Select(columns).Where("uuid = ?", id).Take(&row).Error; err != nil {
			if err != gorm.ErrRecordNotFound {
				b.logger.Warn("读取实时通知归属失败", "operation", "realtime_scope", "resource", resource, "resource_id", id, "err", err)
			}
			return
		}
		departmentID = row.DepartmentID
		projectID = row.ProjectID
		applicationID = row.ApplicationID
	}
	if departmentID == "" {
		return
	}
	pipe := b.client.Pipeline()
	if projectID != "" {
		b.publishProjectState(ctx, pipe, projectID, departmentID, resource)
	}
	// 共享通知仅失效此应用的访问项目，不把原项目其他应用或配置正文广播出去。
	for _, target := range b.applicationAccessProjects(ctx, applicationID, departmentID, projectID) {
		if target.ID != projectID {
			// 普通项目按项目部门访问共享应用；全局默认项目按应用原部门隔离。
			targetDepartment := target.DepartmentID
			if target.IsDefault {
				targetDepartment = departmentID
			}
			b.publishProjectState(ctx, pipe, target.ID, targetDepartment, resource)
		}
	}
	pipe.Publish(ctx, b.prefix+"department:"+departmentID, resource)
	pipe.Publish(ctx, b.prefix+"administrators", resource)
	if _, err := pipe.Exec(ctx); err != nil {
		b.logger.Warn("发送状态变更通知失败", "operation", "realtime_publish", "resource", resource, "resource_id", id, "err", err)
	}
	if resource == "pipeline_runs" && id != "" {
		b.publishLogs(ctx, id)
	}
}

func (b *Bus) publishProjectState(ctx context.Context, pipe redis.Pipeliner, projectID, departmentID, resource string) {
	channel := b.prefix + "project:" + projectID
	pipe.Publish(ctx, channel, resource)
	// 根频道始终只供超管订阅，避免切换默认项目时旧连接接收其他部门的通知。
	pipe.Publish(ctx, channel+":department:"+departmentID, resource)
}

func (b *Bus) applicationAccessProjects(ctx context.Context, applicationID, departmentID, projectID string) []model.Project {
	if applicationID == "" || projectID == "" || b.db == nil {
		return nil
	}
	// 额外目录查询在原异步队列中有独立短期限，失败不消耗原项目通知的全部发送期限。
	ctx, cancel := context.WithTimeout(ctx, 250*time.Millisecond)
	defer cancel()
	neutral := database.WithDepartmentScope(ctx, database.DepartmentScope{AllDepartments: true})
	var targets []model.Project
	err := b.db.WithContext(neutral).Table("application_project_assignments AS assignment").
		Joins("JOIN applications AS app ON app.uuid = assignment.application_id").
		Joins("JOIN projects AS target ON target.uuid = assignment.target_project_id").
		Where("assignment.application_id = ? AND app.project_id = ? AND app.department_id = ?", applicationID, projectID, departmentID).
		Where("app.deleted_at IS NULL AND target.is_active = ?", true).
		Distinct("target.uuid", "target.department_id", "target.is_default").Find(&targets).Error
	if err != nil {
		b.logger.WarnContext(ctx, "读取应用访问项目通知范围失败", "operation", "realtime_application_access", "application_id", applicationID, "owner_project_id", projectID, "err", err)
		return nil
	}
	return targets
}

func (b *Bus) LogsChanged(ctx context.Context, runID string) {
	if runID != "" {
		b.enqueue(ctx, "logs", runID)
	}
}

func (b *Bus) publishLogs(ctx context.Context, runID string) {
	if b == nil || runID == "" {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	if err := b.client.Publish(ctx, b.prefix+"logs:"+runID, "changed").Err(); err != nil {
		b.logger.Warn("发送日志变更通知失败", "operation", "realtime_log_publish", "pipeline_run_id", runID, "err", err)
	}
}

func (b *Bus) SubscribeProject(ctx context.Context) (*redis.PubSub, error) {
	scope, _ := database.DepartmentScopeFromContext(ctx)
	if scope.ProjectID == "" {
		return nil, fmt.Errorf("项目范围未指定")
	}
	channel := "project:" + scope.ProjectID
	if !scope.AllDepartments {
		if scope.DepartmentID == "" {
			return nil, fmt.Errorf("部门范围未指定")
		}
		channel += ":department:" + scope.DepartmentID
	}
	return b.subscribe(ctx, channel)
}

func (b *Bus) SubscribeState(ctx context.Context, departmentID string, administrator bool) (*redis.PubSub, error) {
	channel := "department:" + departmentID
	if administrator {
		channel = "administrators"
	}
	return b.subscribe(ctx, channel)
}

// 调用方必须在订阅前校验运行的部门归属与读取权限。
func (b *Bus) SubscribeLogs(ctx context.Context, runID string) (*redis.PubSub, error) {
	return b.subscribe(ctx, "logs:"+runID)
}

func (b *Bus) subscribe(ctx context.Context, channel string) (*redis.PubSub, error) {
	if b == nil {
		return nil, fmt.Errorf("实时通知服务未配置")
	}
	subscription := b.client.Subscribe(ctx, b.prefix+channel)
	readyCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	if _, err := subscription.Receive(readyCtx); err != nil {
		_ = subscription.Close()
		return nil, err
	}
	return subscription, nil
}
