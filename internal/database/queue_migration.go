package database

import "gorm.io/gorm"

// 只通知队列名。事务提交前、回滚后均不会唤醒消费者，同一事务的同名通知由 PostgreSQL 合并。
func migrateQueueNotifications(tx *gorm.DB) error {
	for _, statement := range []string{
		`CREATE FUNCTION edo_wake_queue() RETURNS trigger LANGUAGE plpgsql AS $$
			BEGIN
				PERFORM pg_catalog.pg_notify('edo_queue', TG_ARGV[0]);
				RETURN NULL;
			END $$`,
		`CREATE TRIGGER edo_outbox_insert AFTER INSERT ON outbox_events
			FOR EACH ROW WHEN (NEW.published_at IS NULL AND NEW.failed_at IS NULL)
			EXECUTE FUNCTION edo_wake_queue('outbox')`,
		`CREATE TRIGGER edo_outbox_reschedule AFTER UPDATE OF next_attempt_at, published_at, failed_at ON outbox_events
			FOR EACH ROW WHEN (NEW.published_at IS NULL AND NEW.failed_at IS NULL AND
				(OLD.failed_at IS NOT NULL OR OLD.published_at IS NOT NULL OR NEW.next_attempt_at < OLD.next_attempt_at))
			EXECUTE FUNCTION edo_wake_queue('outbox')`,
		`CREATE TRIGGER edo_install_pending AFTER INSERT OR UPDATE OF status ON k3s_installations
			FOR EACH ROW WHEN (NEW.status = 'pending') EXECUTE FUNCTION edo_wake_queue('install')`,
		`CREATE TRIGGER edo_install_lease_insert AFTER INSERT ON k3s_installations
			FOR EACH ROW WHEN (NEW.lease_expires_at IS NOT NULL) EXECUTE FUNCTION edo_wake_queue('lease')`,
		// 续租只延后截止时间，原定时器到期时会重新读取，不必随心跳唤醒。
		`CREATE TRIGGER edo_install_lease_update AFTER UPDATE OF status, lease_expires_at ON k3s_installations
			FOR EACH ROW WHEN (NEW.lease_expires_at IS NOT NULL AND (OLD.lease_expires_at IS NULL
				OR NEW.lease_expires_at < OLD.lease_expires_at OR NEW.status <> OLD.status))
			EXECUTE FUNCTION edo_wake_queue('lease')`,
		`CREATE TRIGGER edo_workflow_insert AFTER INSERT ON pipeline_runs
			FOR EACH ROW WHEN (NEW.stage = 'workflow_waiting') EXECUTE FUNCTION edo_wake_queue('workflow')`,
		`CREATE TRIGGER edo_workflow_update AFTER UPDATE OF stage, status ON pipeline_runs
			FOR EACH ROW WHEN ((NEW.stage = 'workflow_waiting' AND OLD.stage <> NEW.stage)
				OR (OLD.status IN ('running','awaiting_approval') AND NEW.status NOT IN ('running','awaiting_approval')))
			EXECUTE FUNCTION edo_wake_queue('workflow')`,
		`CREATE TRIGGER edo_workflow_delete AFTER DELETE ON pipeline_runs
			FOR EACH ROW WHEN (OLD.status IN ('running','awaiting_approval')) EXECUTE FUNCTION edo_wake_queue('workflow')`,
		`CREATE TRIGGER edo_release_pending AFTER INSERT OR UPDATE OF status ON release_plan_executions
			FOR EACH ROW WHEN (NEW.status IN ('pending','running')) EXECUTE FUNCTION edo_wake_queue('release')`,
		`CREATE TRIGGER edo_release_run AFTER UPDATE OF stage, status ON pipeline_runs
			FOR EACH ROW WHEN (NEW.release_plan_execution_id <> '' AND (OLD.status <> NEW.status OR OLD.stage <> NEW.stage))
			EXECUTE FUNCTION edo_wake_queue('release')`,
		// 不监听检查时间、同步状态等运行数据，避免每次 Git 检查都触发计划重读。
		`CREATE TRIGGER edo_repository_app AFTER UPDATE OF is_active, poll_interval_seconds, repository_id, project_id, department_id, deleted_at ON applications
			FOR EACH ROW WHEN (
				(NEW.is_active, NEW.poll_interval_seconds, NEW.repository_id, NEW.project_id, NEW.department_id, NEW.deleted_at)
				IS DISTINCT FROM (OLD.is_active, OLD.poll_interval_seconds, OLD.repository_id, OLD.project_id, OLD.department_id, OLD.deleted_at))
			EXECUTE FUNCTION edo_wake_queue('repository')`,
		`CREATE TRIGGER edo_repository_insert AFTER INSERT ON release_workflows
			FOR EACH ROW WHEN (NEW.is_active AND NEW.deleted_at IS NULL) EXECUTE FUNCTION edo_wake_queue('repository')`,
		`CREATE TRIGGER edo_repository_rule AFTER UPDATE OF source, is_active, application_id, project_id, department_id, deleted_at ON release_workflows
			FOR EACH ROW WHEN ((OLD.is_active OR NEW.is_active) AND
				(NEW.source, NEW.is_active, NEW.application_id, NEW.project_id, NEW.department_id, NEW.deleted_at)
				IS DISTINCT FROM (OLD.source, OLD.is_active, OLD.application_id, OLD.project_id, OLD.department_id, OLD.deleted_at))
			EXECUTE FUNCTION edo_wake_queue('repository')`,
		`CREATE TRIGGER edo_repository_delete AFTER DELETE ON release_workflows
			FOR EACH ROW WHEN (OLD.is_active AND OLD.deleted_at IS NULL) EXECUTE FUNCTION edo_wake_queue('repository')`,
		`CREATE TRIGGER edo_check_insert AFTER INSERT ON pipeline_runs
			FOR EACH ROW WHEN (NEW.status_writeback) EXECUTE FUNCTION edo_wake_queue('repository_check')`,
		`CREATE TRIGGER edo_check_status AFTER UPDATE OF status, status_writeback ON pipeline_runs
			FOR EACH ROW WHEN (NEW.status_writeback AND (NOT OLD.status_writeback OR OLD.status <> NEW.status))
			EXECUTE FUNCTION edo_wake_queue('repository_check')`,
		`CREATE TRIGGER edo_check_delivery AFTER INSERT ON repository_check_deliveries
			FOR EACH ROW WHEN (NEW.status = 'pending') EXECUTE FUNCTION edo_wake_queue('repository_check')`,
		`CREATE TRIGGER edo_check_retry AFTER UPDATE OF status, next_attempt_at ON repository_check_deliveries
			FOR EACH ROW WHEN (NEW.status = 'pending' AND (OLD.status <> 'pending' OR NEW.next_attempt_at < OLD.next_attempt_at))
			EXECUTE FUNCTION edo_wake_queue('repository_check')`,
		`CREATE TRIGGER edo_kube_clusters AFTER INSERT OR DELETE ON kubernetes_clusters
			FOR EACH ROW EXECUTE FUNCTION edo_wake_queue('kube')`,
		`CREATE TRIGGER edo_kube_cluster_update AFTER UPDATE ON kubernetes_clusters
			FOR EACH ROW WHEN (
				(NEW.uuid, NEW.name, NEW.mode, NEW.api_server, NEW.default_namespace, NEW.kubeconfig_ciphertext, NEW.is_active, NEW.project_id, NEW.department_id)
				IS DISTINCT FROM (OLD.uuid, OLD.name, OLD.mode, OLD.api_server, OLD.default_namespace, OLD.kubeconfig_ciphertext, OLD.is_active, OLD.project_id, OLD.department_id))
			EXECUTE FUNCTION edo_wake_queue('kube')`,
		`CREATE TRIGGER edo_kube_projects AFTER INSERT OR DELETE ON projects
			FOR EACH ROW EXECUTE FUNCTION edo_wake_queue('kube')`,
		`CREATE TRIGGER edo_kube_project_update AFTER UPDATE OF is_active, department_id, is_default ON projects
			FOR EACH ROW WHEN ((NEW.is_active, NEW.department_id, NEW.is_default) IS DISTINCT FROM (OLD.is_active, OLD.department_id, OLD.is_default))
			EXECUTE FUNCTION edo_wake_queue('kube')`,
		// 实际可领取时间取重试和租约到期中的较晚值，向后延长时沿用原定时器即可。
		`CREATE INDEX idx_edo_domain_due ON application_domains ((GREATEST(next_attempt, claim_until)), id) WHERE next_attempt IS NOT NULL`,
		`CREATE TRIGGER edo_domain_insert AFTER INSERT ON application_domains
			FOR EACH ROW WHEN (NEW.next_attempt IS NOT NULL) EXECUTE FUNCTION edo_wake_queue('domain')`,
		`CREATE TRIGGER edo_domain_reschedule AFTER UPDATE OF next_attempt, claim_until ON application_domains
			FOR EACH ROW WHEN (NEW.next_attempt IS NOT NULL AND (OLD.next_attempt IS NULL OR
				GREATEST(NEW.next_attempt, NEW.claim_until) < GREATEST(OLD.next_attempt, OLD.claim_until)))
			EXECUTE FUNCTION edo_wake_queue('domain')`,
		`CREATE INDEX idx_edo_certificate_due ON domain_certificates ((GREATEST(next_attempt, claim_until)), id) WHERE next_attempt IS NOT NULL`,
		`CREATE TRIGGER edo_certificate_insert AFTER INSERT ON domain_certificates
			FOR EACH ROW WHEN (NEW.next_attempt IS NOT NULL) EXECUTE FUNCTION edo_wake_queue('certificate')`,
		`CREATE TRIGGER edo_certificate_reschedule AFTER UPDATE OF next_attempt, claim_until ON domain_certificates
			FOR EACH ROW WHEN (NEW.next_attempt IS NOT NULL AND (OLD.next_attempt IS NULL OR
				GREATEST(NEW.next_attempt, NEW.claim_until) < GREATEST(OLD.next_attempt, OLD.claim_until)))
			EXECUTE FUNCTION edo_wake_queue('certificate')`,
	} {
		if err := tx.Exec(statement).Error; err != nil {
			return err
		}
	}
	return nil
}
