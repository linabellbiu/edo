package realtime

import (
	"context"
	"encoding/json"
	"time"

	"edo/internal/model"
	"github.com/redis/go-redis/v9"
)

// Change 只携带定位变更需要的标识。任何业务内容都由原有读取接口重新鉴权。
type Change struct {
	Resource      string `json:"resource"`
	ID            string `json:"id,omitempty"`
	ApplicationID string `json:"application_id,omitempty"`
	WorkflowID    string `json:"workflow_id,omitempty"`
}

func (c Change) payload() string {
	if c.ID == "" {
		return c.Resource
	}
	data, _ := json.Marshal(c)
	return string(data)
}

func ParseChange(payload string) Change {
	if len(payload) == 0 || payload[0] != '{' {
		return Change{Resource: payload}
	}
	var event Change
	if json.Unmarshal([]byte(payload), &event) != nil {
		return Change{}
	}
	return event
}

// 项目可能属于其他部门。基础设施始终使用登录账号自身的部门，不能沿用项目部门。
func (b *Bus) SubscribeEvents(ctx context.Context, user *model.User) (*redis.PubSub, error) {
	department := "infra:department:" + user.DepartmentID
	personal := "infra:user:" + user.ID + ":" + user.DepartmentID
	if user.IsSuperuser {
		department = "infra:administrators"
		personal = "infra:user:" + user.ID + ":all"
	}
	return b.subscribeProject(ctx, []string{department, personal, "platform"})
}

func (b *Bus) invalidateAll() {
	ctx, cancel := context.WithTimeout(b.ctx, time.Second)
	defer cancel()
	if err := b.client.Publish(ctx, b.prefix+"platform", "resync").Err(); err != nil {
		b.logger.Warn("通知订阅者重新同步失败", "operation", "realtime_resync", "err", err)
	}
}

// 主机硬删除后不能再查归属，直接使用已完成授权与写入的主机记录。
func (b *Bus) HostListChanged(ctx context.Context, departmentID string) {
	if departmentID != "" {
		b.enqueue(ctx, "host_list", departmentID)
	}
}

func (b *Bus) publishInfrastructure(ctx context.Context, resource, id string, rows ...string) {
	ctx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	detail := Change{Resource: resource}
	var record any
	var targets []string
	switch resource {
	case "health", "assistant_settings":
		targets = []string{"platform"}
	case "host_list", "cluster_list":
		if id == "" {
			return
		}
		detail.Resource = "hosts"
		if resource == "cluster_list" {
			detail.Resource = "clusters"
		}
		targets = []string{"infra:department:" + id, "infra:administrators"}
	case "host_bandwidth":
		// 新带宽使用独立 UUID，原有策略仍按主机 UUID 通知。
		record = &model.Host{}
		if b.db != nil && id != "" {
			var pool model.HostBandwidthPolicy
			if err := b.db.WithContext(ctx).Select("department_id").Where("uuid = ? AND primary_id = uuid", id).Limit(1).Find(&pool).Error; err != nil {
				b.logger.WarnContext(ctx, "读取带宽通知范围失败", "operation", "host_bandwidth_scope", "bandwidth_id", id, "err", err)
				return
			}
			if pool.DepartmentID != "" {
				record = nil
				detail.ID = id
				targets = []string{"infra:department:" + pool.DepartmentID, "infra:administrators"}
			}
		}
	case "hosts", "host_resources":
		record = &model.Host{}
	case "docker_containers":
		record = &model.DockerEndpoint{}
	case "clusters", "cluster_rbac":
		record = &model.KubernetesCluster{}
	case "k3s_installations":
		record = &model.K3sInstallation{}
	default:
		return
	}
	if record != nil {
		if id == "" || b.db == nil {
			return
		}
		var row struct{ DepartmentID, CreatedBy string }
		columns := []string{"department_id"}
		if resource == "k3s_installations" {
			columns = append(columns, "created_by")
		}
		// ID 由后台采集器或完成权限检查的写操作提供，通知范围取持久化的真实归属。
		if err := b.db.WithContext(ctx).Unscoped().Model(record).Select(columns).Where("uuid = ?", id).Take(&row).Error; err != nil {
			b.logger.DebugContext(ctx, "读取基础设施通知范围失败", "operation", "realtime_infra_scope", "resource", resource, "resource_id", id, "err", err)
			return
		}
		if row.DepartmentID == "" {
			return
		}
		detail.ID = id
		if resource == "k3s_installations" {
			if row.CreatedBy == "" {
				return
			}
			personal := "infra:user:" + row.CreatedBy + ":"
			targets = []string{personal + row.DepartmentID, personal + "all"}
		} else {
			targets = []string{"infra:department:" + row.DepartmentID, "infra:administrators"}
		}
	}
	pipe := b.client.Pipeline()
	publish := func(event Change) {
		payload := event.payload()
		for _, channel := range targets {
			pipe.Publish(ctx, b.prefix+channel, payload)
		}
	}
	if len(rows) == 0 {
		publish(detail)
	} else {
		for _, row := range rows {
			detail.ID = id + "/" + row
			publish(detail)
		}
	}
	if _, err := pipe.Exec(ctx); err != nil {
		b.logger.WarnContext(ctx, "发送基础设施变更通知失败", "operation", "realtime_infra_publish", "resource", resource, "err", err)
	}
}

// 同批节点或主机身份变更只查一次集群归属。成员专属快照不能唤醒其他成员。
func (b *Bus) publishTopologyBatch(batch map[change]struct{}) {
	var ids []string
	seen := make(map[string]bool)
	for item := range batch {
		if item.resource == "cluster_topology" && item.id != "" && !seen[item.id] {
			seen[item.id] = true
			ids = append(ids, item.id)
		}
	}
	if len(ids) == 0 || b.db == nil {
		return
	}
	ctx, cancel := context.WithTimeout(b.ctx, time.Second)
	defer cancel()
	var clusters []model.KubernetesCluster
	if err := b.db.WithContext(ctx).Select("uuid", "department_id").Where("uuid IN ?", ids).Find(&clusters).Error; err != nil {
		b.logger.WarnContext(ctx, "读取节点拓扑通知范围失败", "operation", "realtime_topology_scope", "count", len(ids), "err", err)
		return
	}
	departments := make(map[string]string, len(clusters))
	for _, cluster := range clusters {
		departments[cluster.ID] = cluster.DepartmentID
	}
	pipe := b.client.Pipeline()
	for item := range batch {
		if item.resource != "cluster_topology" {
			continue
		}
		dept := departments[item.id]
		if dept == "" || (item.scope.DepartmentID != "" && item.scope.DepartmentID != dept) {
			continue
		}
		department, admin := "infra:department:"+dept, "infra:administrators"
		if user := item.scope.UserID; user != "" {
			personal := "infra:user:" + user + ":"
			department, admin = personal+dept, personal+"all"
		}
		payload := Change{Resource: item.resource, ID: item.id}.payload()
		pipe.Publish(ctx, b.prefix+department, payload)
		pipe.Publish(ctx, b.prefix+admin, payload)
	}
	if _, err := pipe.Exec(ctx); err != nil {
		b.logger.WarnContext(ctx, "发送节点拓扑变更通知失败", "operation", "realtime_topology_publish", "count", len(ids), "err", err)
	}
}
