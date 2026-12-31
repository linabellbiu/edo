package projecttransfer

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	"gorm.io/gorm"

	"edo/internal/applifetime"
	"edo/internal/model"
)

type historyFilter struct {
	table string
	where string
	args  []any
	count int64
}

type historyPlan struct {
	rows         []historyFilter
	variableKeys map[string]string
}

func (p historyPlan) Fingerprint() []int64 {
	counts := make([]int64, 0, len(p.rows))
	for _, row := range p.rows {
		counts = append(counts, row.count)
	}
	return counts
}

func (p *historyPlan) track(tx *gorm.DB, source, table, where string, args ...any) (int64, error) {
	var count int64
	if err := scopedRows(tx, table, source, where, args...).Count(&count).Error; err != nil {
		return 0, fmt.Errorf("检查相关记录 %s: %w", table, err)
	}
	p.rows = append(p.rows, historyFilter{table, where, args, count})
	return count, nil
}

func scopedRows(tx *gorm.DB, table, source, where string, args ...any) *gorm.DB {
	return tx.Table(table).Where("project_id = ?", source).Where(where, args...)
}

func buildHistory(tx *gorm.DB, p *Plan, selected map[resourceKey]bool, add func(resourceKey, string)) error {
	source := p.SourceProjectID
	ids := map[string][]string{}
	for k := range selected {
		ids[k.kind] = append(ids[k.kind], k.id)
	}
	for k := range ids {
		slices.Sort(ids[k])
	}
	if p.SourceDepartmentID != p.TargetDepartmentID && len(ids["repository"]) > 0 {
		var privateReferences []string
		// 私人令牌的引用不能随仓库跨部门迁移，不以账户此刻的部门作为许可。
		if err := scopedRows(tx, "git_repositories", source, "uuid IN ?", ids["repository"]).
			Where("(credential_id <> '' OR api_credential_id <> '')").Pluck("uuid", &privateReferences).Error; err != nil {
			return fmt.Errorf("检查跨部门迁移的个人仓库凭据引用: %w", err)
		}
		for _, id := range privateReferences {
			add(resourceKey{"repository", id}, "仓库仍引用个人令牌，请先解除令牌引用，移动后在目标项目重新配置凭据")
		}
	}
	for _, kind := range kinds() {
		if len(ids[kind]) == 0 {
			continue
		}
		for _, child := range definitions[kind].owned {
			if _, err := p.history.track(tx, source, child.table, child.field+" IN ?", ids[kind]); err != nil {
				return err
			}
		}
	}
	check := func(kind, table, key, where, message string, args ...any) error {
		if len(ids[kind]) == 0 {
			return nil
		}
		var found []string
		rows := scopedRows(tx, table, source, key+" IN ?", ids[kind])
		// 部门目录里的同一解析区域可供多个项目使用，迁移前必须覆盖这些项目下的策略和证书。
		if kind == "dns_domain" && (table == "domain_registration_policies" || table == "domain_certificates") {
			rows = tx.Table(table).Where("domain_id IN ?", ids[kind])
		}
		if err := rows.Where(where, args...).Distinct(key).Pluck(key, &found).Error; err != nil {
			return fmt.Errorf("检查资源使用状态 %s: %w", table, err)
		}
		for _, id := range found {
			add(resourceKey{kind, id}, message)
		}
		return nil
	}
	// 即使暂停自动申请，已有域名仍需续期和回收。策略及绑定不得脱离原项目。
	if err := check("dns_domain", "domain_registration_policies", "domain_id", "", "域名仍有自动注册策略，无法移动"); err != nil {
		return err
	}
	if len(ids["host"]) > 0 {
		var bound []string
		if err := tx.Model(&model.HostBandwidthBinding{}).Where("host_id IN ?", ids["host"]).Pluck("host_id", &bound).Error; err != nil {
			return fmt.Errorf("检查主机动态限速关联失败: %w", err)
		}
		for _, id := range bound {
			add(resourceKey{"host", id}, "主机仍参与动态限速，请先停用策略并等待清理完成")
		}
	}
	if err := check("host", "domain_registration_policies", "host_id", "gateway = ?", "主机仍用于域名网关，请先修改网关设置", "nginx"); err != nil {
		return err
	}
	if err := check("dns_domain", "domain_certificates", "domain_id", "", "域名仍有关联证书，无法移动"); err != nil {
		return err
	}
	if err := check("host", "certificate_targets", "host_id", "kind IN ?", "主机仍用于证书同步，请先解除关联", []string{"host", "nginx"}); err != nil {
		return err
	}
	if err := check("cluster", "certificate_targets", "cluster_id", "kind = ?", "集群仍用于证书同步，请先解除关联", "kubernetes"); err != nil {
		return err
	}
	if err := check("application", "application_domains", "application_id", "", "应用仍绑定域名，请先释放域名"); err != nil {
		return err
	}
	if err := check("application", "application_lifetimes", "application_id", "term <> ? OR expires_at IS NOT NULL", "短期应用请先改为长期", applifetime.Permanent); err != nil {
		return err
	}
	if len(ids["notification_channel"]) > 0 {
		var terms []model.ApplicationLifetime
		// 已删除应用保留期限历史，但不再通过旧渠道发送提醒。
		if err := tx.Select("channel_ids").Where("project_id = ? AND expires_at IS NOT NULL", source).
			Where("NOT EXISTS (SELECT 1 FROM applications a WHERE a.uuid = application_lifetimes.application_id AND a.project_id = application_lifetimes.project_id AND a.deleted_at IS NOT NULL)").
			Find(&terms).Error; err != nil {
			return fmt.Errorf("检查应用到期提醒渠道: %w", err)
		}
		for _, term := range terms {
			for _, id := range term.ChannelIDs {
				key := resourceKey{"notification_channel", id}
				if _, ok := selected[key]; ok {
					add(key, "渠道仍用于应用到期提醒，请先修改提醒设置")
				}
			}
		}
	}
	if err := check("application", "pipeline_runs", "application_id", "status NOT IN ?", "应用仍有未结束的流水线运行", []model.PipelineRunStatus{model.PipelineRunSucceeded, model.PipelineRunFailed, model.PipelineRunSkipped, model.PipelineRunCanceled}); err != nil {
		return err
	}
	if err := check("application", "build_runs", "application_id", "status IN ?", "应用仍有排队或运行中的构建", []model.BuildRunStatus{model.BuildRunStatusQueued, model.BuildRunStatusRunning}); err != nil {
		return err
	}
	for _, r := range []struct{ kind, key string }{
		{"application", "application_id"}, {"deployment_plan", "deployment_plan_id"}, {"deployment_target", "target_id"}, {"host", "host_id"}, {"cluster", "runtime_id"}, {"docker_endpoint", "runtime_id"}, {"environment", "environment_id"},
	} {
		if err := check(r.kind, "deployment_records", r.key, "(status IN ? OR (status = ? AND runtime_deleted_at IS NULL))", "仍关联部署实例或未结束的部署，请先解除关联或结束部署",
			[]model.DeploymentStatus{model.DeploymentQueued, model.DeploymentRunning, model.DeploymentAwaitingApproval}, model.DeploymentSucceeded); err != nil {
			return err
		}
	}
	if err := check("release_plan", "release_plan_executions", "release_plan_id", "status IN ?", "发布计划仍有未结束的执行", []model.ReleasePlanExecutionStatus{model.ReleasePlanExecutionPending, model.ReleasePlanExecutionRunning}); err != nil {
		return err
	}
	if len(ids["release_plan"]) > 0 && len(ids["application"]) > 0 {
		var mixed []string
		if err := tx.Table("release_plan_executions e").Joins("JOIN release_plan_execution_items i ON i.release_plan_execution_id = e.uuid").
			Where("e.project_id = ? AND e.release_plan_id IN ? AND i.application_id NOT IN ?", source, ids["release_plan"], ids["application"]).
			Distinct("e.release_plan_id").Pluck("e.release_plan_id", &mixed).Error; err != nil {
			return fmt.Errorf("检查发布计划历史应用归属: %w", err)
		}
		for _, id := range mixed {
			add(resourceKey{"release_plan", id}, "发布计划的历史执行包含其他应用，请先处理关联历史")
		}
	}
	if err := check("application_database", "application_database_migrations", "database_id", "status IN ?", "应用数据库仍有未结束的迁移任务", []string{"pending", "running"}); err != nil {
		return err
	}
	if err := check("application", "applications", "uuid", "sync_status = ?", "应用正在同步代码仓库，请等待同步结束", model.ApplicationSyncChecking); err != nil {
		return err
	}
	if err := check("application", "sql_changes", "application_id", "deleted_at IS NULL", "应用仍有关联的 SQL 变更工单，需先处理工单"); err != nil {
		return err
	}
	if err := check("cluster", "k3s_installations", "cluster_id", "TRUE", "此集群有 EDO 安装或卸载记录，暂不支持移动"); err != nil {
		return err
	}
	if err := check("host", "k3s_installation_host_locks", "host_id", "TRUE", "主机有进行中的集群安装或卸载任务"); err != nil {
		return err
	}
	if len(ids["delivery_variable"]) > 0 {
		var variables []model.DeliveryVariable
		if err := scopedRows(tx, "delivery_variables", source, "uuid IN ?", ids["delivery_variable"]).Select("uuid", "application_id", "environment_id", "usage", "name").Find(&variables).Error; err != nil {
			return err
		}
		keys := map[string]string{}
		p.history.variableKeys = make(map[string]string, len(variables))
		for _, v := range variables {
			key := model.DeliveryVariableScopeKey(p.TargetProjectID, v.ApplicationID, v.EnvironmentID, v.Usage, v.Name)
			keys[key] = v.ID
			p.history.variableKeys[v.ID] = key
		}
		wanted := make([]string, 0, len(keys))
		for k := range keys {
			wanted = append(wanted, k)
		}
		var conflicts []string
		if err := tx.Table("delivery_variables").Where("scope_key IN ?", wanted).Pluck("scope_key", &conflicts).Error; err != nil {
			return err
		}
		for _, key := range conflicts {
			add(resourceKey{"delivery_variable", keys[key]}, "目标项目已有相同名称和作用范围的配置")
		}
	}
	if len(ids["application"]) > 0 {
		apps := ids["application"]
		// 通过应用归属包含已归档流水线和早期缺少 workflow_id 的运行。
		runWhere := "pipeline_run_id IN (SELECT uuid FROM pipeline_runs WHERE project_id = ? AND application_id IN ?)"
		for _, table := range []string{"pipeline_node_runs", "pipeline_check_reports", "repository_check_deliveries"} {
			if _, err := p.history.track(tx, source, table, runWhere, source, apps); err != nil {
				return err
			}
		}
		var pending int64
		if err := scopedRows(tx, "repository_check_deliveries", source, runWhere, source, apps).Where("status = ?", "pending").Count(&pending).Error; err != nil {
			return err
		}
		if pending > 0 {
			add(resourceKey{}, "仍有待回写的仓库检查结果，请等待后台处理")
		}
		for _, table := range []string{"artifacts", "build_runs", "deployment_records", "application_lifetimes"} {
			if _, err := p.history.track(tx, source, table, "application_id IN ?", apps); err != nil {
				return err
			}
		}
		// Job 的执行快照含冻结的项目范围，原运营审计保留；运行本身和日志仍随应用移动。
		count, err := p.history.track(tx, source, "pipeline_runs", "application_id IN ?", apps)
		if err != nil {
			return err
		}
		p.HistoryCount = count
	}
	return nil
}

func moveRows(tx *gorm.DB, p Plan) error {
	source, target := p.SourceProjectID, p.TargetProjectID
	// 先处理用源项目条件查询的历史，再移动流水线运行和根资源。
	for _, r := range p.history.rows {
		if r.count == 0 {
			continue
		}
		result := scopedRows(tx, r.table, source, r.where, r.args...).Updates(map[string]any{"project_id": target, "department_id": p.TargetDepartmentID})
		if result.Error != nil {
			return fmt.Errorf("转移相关记录 %s: %w", r.table, result.Error)
		}
		if result.RowsAffected != r.count {
			return ErrConfirmation
		}
	}
	ids := rootIDs(p.records)
	for _, kind := range kinds() {
		if len(ids[kind]) == 0 {
			continue
		}
		d := definitions[kind]
		values := map[string]any{"project_id": target, "department_id": p.TargetDepartmentID}
		if kind == "delivery_variable" {
			var expr strings.Builder
			expr.WriteString("CASE uuid")
			args := make([]any, 0, len(ids[kind])*2)
			for _, id := range ids[kind] {
				key, ok := p.history.variableKeys[id]
				if !ok {
					return ErrConfirmation
				}
				expr.WriteString(" WHEN ? THEN ?")
				args = append(args, id, key)
			}
			expr.WriteString(" ELSE scope_key END")
			values["scope_key"] = gorm.Expr(expr.String(), args...)
		}
		result := rootQuery(tx, d, source, d.parentKind != "").Where("uuid IN ?", ids[kind]).Updates(values)
		if result.Error != nil {
			if errors.Is(result.Error, gorm.ErrDuplicatedKey) {
				return ErrConflict
			}
			return fmt.Errorf("移动项目资源 %s: %w", kind, result.Error)
		}
		if result.RowsAffected != int64(len(ids[kind])) {
			return ErrConfirmation
		}
	}
	return nil
}
