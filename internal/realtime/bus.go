package realtime

import (
	"context"
	"fmt"
	"log/slog"
	"strings"
	"sync/atomic"
	"time"

	"github.com/redis/go-redis/v9"
	"gorm.io/gorm"

	"edo/internal/database"
	"edo/internal/model"
)

// Bus 只传递失效通知；业务数据及日志仍从数据库按原权限读取。
// Pub/Sub 不保证补发，因此订阅建立、重连和队列溢出时通知页面重新读取快照。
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
	overflow     atomic.Bool
}

type change struct {
	resource, id, rows string
	scope              database.DepartmentScope
}

func New(db *gorm.DB, client *redis.Client, prefix string, logger *slog.Logger) *Bus {
	ctx, cancel := context.WithCancel(context.Background())
	bus := &Bus{db: db, client: client, prefix: fmt.Sprintf("%s:db%d:", prefix, client.Options().DB), logger: logger, ctx: ctx, cancel: cancel, done: make(chan struct{}), queue: make(chan change, 256)}
	go bus.run()
	return bus
}

func (b *Bus) Changed(ctx context.Context, resource, id string) {
	switch resource {
	case "applications", "application_sync", "pipeline_runs", "pipeline_run_list", "release_plans", "deployments", "deployment_plans", "cluster_list",
		"deployment_runtime", "artifacts", "workflow_runtime", "workflows", "workflow_templates", "application_domains", "domain_certificates", "k3s_installations", "cluster_rbac", "cluster_topology", "hosts", "host_resources", "host_bandwidth", "docker_containers", "clusters", "health", "assistant_settings":
		b.enqueue(ctx, resource, id)
	}
}

// 新运行既影响应用和流水线当前状态，也可能改变运行列表页。后者只发给订阅列表的页面。
func (b *Bus) PipelineRunCreated(ctx context.Context, run *model.PipelineRun) {
	if b == nil || run == nil || run.ID == "" {
		return
	}
	b.Changed(ctx, "pipeline_runs", run.ID)
	if run.ProjectID != "" && run.DepartmentID != "" {
		scope := database.DepartmentScope{ProjectID: run.ProjectID, DepartmentID: run.DepartmentID}
		b.Changed(database.WithDepartmentScope(ctx, scope), "pipeline_run_list", "")
	}
}

func (b *Bus) Close() { b.cancel(); <-b.done }

// 同一端点的一批容器变化共用一次归属校验。单个键只包含容器 ID 或筛选结果变化标记。
func (b *Bus) DockerContainerRowsChanged(ctx context.Context, endpoint string, rows []string) {
	if len(rows) != 0 {
		b.enqueue(ctx, "docker_containers", endpoint, rows...)
	}
}

func (b *Bus) enqueue(ctx context.Context, resource, id string, rows ...string) {
	if b == nil {
		return
	}
	scope, _ := database.DepartmentScopeFromContext(ctx)
	select {
	case <-b.ctx.Done():
	case b.queue <- change{resource: resource, id: id, scope: scope, rows: strings.Join(rows, ",")}:
	default:
		b.overflow.Store(true)
		now := time.Now().Unix()
		previous := b.lastOverflow.Load()
		if now-previous >= 60 && b.lastOverflow.CompareAndSwap(previous, now) {
			b.logger.Warn("实时通知缓冲已满，将通知订阅者重新同步", "operation", "realtime_overflow")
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
			if b.overflow.Swap(false) {
				b.invalidateAll()
			}
			b.publishTopologyBatch(batch)
			for item := range batch {
				if item.resource == "cluster_topology" {
					continue
				}
				if b.ctx.Err() != nil {
					return
				}
				ctx := database.WithDepartmentScope(b.ctx, item.scope)
				// 无请求范围的 Worker 使用资源自身已冻结的部门。
				if item.scope == (database.DepartmentScope{}) {
					ctx = b.ctx
				}
				if item.resource == "logs" {
					b.publishLogs(ctx, item.id)
				} else if item.rows != "" {
					b.publishInfrastructure(ctx, item.resource, item.id, strings.Split(item.rows, ",")...)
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
	detail := Change{Resource: resource}
	var record any
	switch resource {
	case "applications", "application_sync":
		record = &model.Application{}
	case "pipeline_runs":
		record = &model.PipelineRun{}
	case "release_plans":
		record = &model.ReleasePlan{}
	case "deployments", "deployment_runtime":
		record = &model.DeploymentRecord{}
	case "artifacts":
		record = &model.BuildPlan{}
	case "workflows":
		record = &model.ReleaseWorkflow{}
	case "workflow_templates":
		record = &model.ReleaseWorkflowTemplate{}
	case "pipeline_run_list":
		scope, ok := database.DepartmentScopeFromContext(ctx)
		if !ok || scope.ProjectID == "" || scope.DepartmentID == "" {
			return
		}
		id = ""
	case "application_domains", "domain_certificates", "workflow_runtime":
		// 由写入方传入已核验的项目和部门，适用于已释放的绑定和运行时准备结果。
		scope, ok := database.DepartmentScopeFromContext(ctx)
		if !ok || scope.ProjectID == "" || scope.DepartmentID == "" {
			return
		}
		detail.ID = id
		id = ""
	case "deployment_plans":
		record = &model.DeploymentPlan{}
	default:
		b.publishInfrastructure(ctx, resource, id)
		return
	}
	ctx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	scope, _ := database.DepartmentScopeFromContext(ctx)
	departmentID := scope.DepartmentID
	projectID := scope.ProjectID
	if id == "" && departmentID != "" && projectID == "" {
		projectID = database.GlobalDefaultProjectID()
	}
	if id != "" {
		// 软删除后仍从原资源读取冻结的部门，不能按管理员当前部门推断。
		var row struct {
			DepartmentID, ProjectID, ApplicationID, WorkflowID string
			DeletedAt                                          *time.Time
		}
		columns := []string{"department_id", "project_id"}
		switch resource {
		case "pipeline_runs":
			columns = append(columns, "application_id", "workflow_id")
		case "deployments", "deployment_runtime":
			columns = append(columns, "application_id")
		case "applications", "workflows", "release_plans", "deployment_plans":
			columns = append(columns, "deleted_at")
		}
		if err := b.db.WithContext(ctx).Unscoped().Model(record).Select(columns).Where("uuid = ?", id).Take(&row).Error; err != nil {
			if err != gorm.ErrRecordNotFound {
				b.logger.Warn("读取实时通知归属失败", "operation", "realtime_scope", "resource", resource, "resource_id", id, "err", err)
			}
			return
		}
		departmentID = row.DepartmentID
		projectID = row.ProjectID
		// 仅来源项目可获得定位字段。旧运行没有绑定流水线时仍可定位运行和应用。
		if row.DeletedAt == nil {
			detail.ID, detail.ApplicationID, detail.WorkflowID = id, row.ApplicationID, row.WorkflowID
		}
	}
	if departmentID == "" {
		return
	}
	pipe := b.client.Pipeline()
	if projectID != "" {
		b.publishProjectState(ctx, pipe, projectID, departmentID, detail.payload())
	}
	// 应用分配只通知应用本身变化。代码同步、流水线运行和部署事件留在原项目。
	if resource == "applications" {
		for _, target := range b.applicationAccessProjects(ctx, id, departmentID, projectID) {
			if target.ID == projectID {
				continue
			}
			targetDepartment := target.DepartmentID
			if target.ID == database.GlobalDefaultProjectID() {
				targetDepartment = departmentID
			}
			b.publishProjectState(ctx, pipe, target.ID, targetDepartment, resource)
		}
	}
	if resource != "pipeline_run_list" {
		pipe.Publish(ctx, b.prefix+"department:"+departmentID, resource)
		pipe.Publish(ctx, b.prefix+"administrators", resource)
	}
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
	// 项目根频道只供超管订阅，普通用户仅接收本部门的通知。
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
		Distinct("target.uuid", "target.department_id").Find(&targets).Error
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
	return b.subscribeProject(ctx, nil)
}

func (b *Bus) subscribeProject(ctx context.Context, extra []string) (*redis.PubSub, error) {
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
	return b.subscribe(ctx, append([]string{channel}, extra...)...)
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

func (b *Bus) subscribe(ctx context.Context, channels ...string) (*redis.PubSub, error) {
	if b == nil {
		return nil, fmt.Errorf("实时通知服务未配置")
	}
	for i := range channels {
		channels[i] = b.prefix + channels[i]
	}
	subscription := b.client.Subscribe(ctx, channels...)
	readyCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	for range channels {
		if _, err := subscription.Receive(readyCtx); err != nil {
			_ = subscription.Close()
			return nil, err
		}
	}
	return subscription, nil
}
