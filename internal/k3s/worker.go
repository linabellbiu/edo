package k3s

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"sync"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"edo/internal/database"
	"edo/internal/kube"
	"edo/internal/model"
)

// 领取串行、执行并行。过期补偿独立运行，慢主机不阻塞其他主机领取安装任务。
func (s *Service) Run(ctx context.Context, queues *database.QueueEvents) error {
	var workers sync.WaitGroup
	workers.Go(func() {
		queues.Leases.Run(ctx, func() (time.Time, error) {
			started := time.Now().UTC()
			if err := s.recoverExpired(ctx); err != nil {
				slog.ErrorContext(ctx, "清理过期 K3s 安装任务失败", "operation", "k3s_lease_recovery", "err", err)
				return time.Time{}, err
			}
			next, err := s.nextRecovery(ctx, started)
			if err != nil {
				slog.ErrorContext(ctx, "读取 K3s 安装租约失败", "operation", "k3s_next_recovery", "err", err)
			}
			return next, err
		})
	})
	slots := make(chan struct{}, max(1, s.concurrency))
	queues.Installations.Run(ctx, func() (time.Time, error) {
		for {
			select {
			case slots <- struct{}{}:
			case <-ctx.Done():
				return time.Time{}, ctx.Err()
			}
			record, err := s.claim(ctx)
			if err != nil || record == nil {
				<-slots
				if err != nil {
					slog.ErrorContext(ctx, "读取 K3s 安装任务失败", "operation", "k3s_claim", "err", err)
				}
				return time.Time{}, err
			}
			workers.Go(func() {
				defer func() { <-slots }()
				s.runInstallation(ctx, *record)
			})
		}
	})
	workers.Wait()
	return ctx.Err()
}

// 以本次恢复开始时间为界，耗时清理期间到期的租约会立即进入下一轮。
func (s *Service) nextRecovery(ctx context.Context, started time.Time) (time.Time, error) {
	var next struct{ Lease, Pending *time.Time }
	err := s.db.WithContext(ctx).Model(&model.K3sInstallation{}).
		Select("min(lease_expires_at) FILTER (WHERE status <> 'pending') AS lease, min(updated_at) FILTER (WHERE status = 'pending') AS pending").
		Where("(status IN ? AND lease_expires_at >= ?) OR (status = ? AND updated_at >= ?)", []string{"running", "failed"}, started, "pending", started.Add(-executionTimeout)).
		Scan(&next).Error
	if next.Pending != nil {
		expiry := next.Pending.Add(executionTimeout)
		if next.Lease == nil || expiry.Before(*next.Lease) {
			return expiry, err
		}
	}
	if next.Lease != nil {
		return *next.Lease, err
	}
	return time.Time{}, err
}

func (s *Service) recoverExpired(ctx context.Context) error {
	now := time.Now().UTC()
	var records []model.K3sInstallation
	if err := s.db.WithContext(ctx).Where("(status IN ? AND lease_expires_at < ?) OR (status = ? AND updated_at < ?)", []string{"running", "failed"}, now, "pending", now.Add(-executionTimeout)).Find(&records).Error; err != nil {
		return err
	}
	jobs := make(chan model.K3sInstallation)
	failures := make(chan error, 1)
	var workers sync.WaitGroup
	for range min(max(1, s.concurrency), len(records)) {
		workers.Add(1)
		go func() {
			defer workers.Done()
			for record := range jobs {
				if err := s.recoverExpiredRecord(ctx, record); err != nil {
					slog.ErrorContext(ctx, "恢复过期 K3s 主机任务失败", "operation", "k3s_recover_installation", "installation_id", record.ID, "err", err)
					select {
					case failures <- err:
					default:
					}
				}
			}
		}()
	}
feed:
	for _, record := range records {
		select {
		case jobs <- record:
		case <-ctx.Done():
			break feed
		}
	}
	close(jobs)
	workers.Wait()
	select {
	case err := <-failures:
		return err
	default:
		return ctx.Err()
	}
}

func (s *Service) recoverExpiredRecord(ctx context.Context, record model.K3sInstallation) error {
	// 每条任务真正取得执行槽后再取时间，避免前一条慢清理耗尽后一条租约。
	now := time.Now().UTC()
	if handled, err := s.recoverK3d(ctx, record, now); handled || err != nil {
		return err
	}
	if record.Status == "failed" {
		// 终态恢复只用于带补偿租约的 k3d，不覆盖原生安装或卸载的失败原因。
		return nil
	}
	interrupted := "安装进程已中断，请先检查主机上的实际安装状态，再重新操作。"
	if record.Action == "uninstall" {
		interrupted = "卸载进程已中断，实际状态未知，请保留现场并检查，不会自动重试。"
	}
	changed := false
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		query := tx.Model(&model.K3sInstallation{}).Where("uuid = ? AND status = ?", record.ID, record.Status)
		if record.Status == "running" {
			query = query.Where("lease_expires_at < ?", now)
		} else {
			query = query.Where("updated_at < ?", now.Add(-executionTimeout))
		}
		updated := query.Updates(map[string]any{"status": "failed", "error_message": interrupted, "finished_at": now, "updated_at": now, "lease_owner": "", "lease_expires_at": nil})
		if updated.Error != nil {
			return updated.Error
		}
		if updated.RowsAffected == 0 {
			return nil
		}
		changed = true
		if record.Action == "uninstall" && uninstallDestructiveStage(record.Hosts) {
			return nil
		}
		return tx.Where("installation_id = ?", record.ID).Delete(&model.K3sInstallationHostLock{}).Error
	})
	if err == nil && changed {
		s.notifyInstallation(ctx, record.ID)
	}
	return err
}

func (s *Service) claim(ctx context.Context) (*model.K3sInstallation, error) {
	var record model.K3sInstallation
	now := time.Now().UTC()
	lease := now.Add(leaseTTL)
	pending := s.db.WithContext(ctx).Model(&model.K3sInstallation{}).Select("id").
		Where("status = ? AND updated_at >= ?", "pending", now.Add(-executionTimeout)).
		Order("created_at, id").Limit(1).Clauses(clause.Locking{Strength: "UPDATE"})
	updated := s.db.WithContext(ctx).Model(&record).Clauses(clause.Returning{}).
		Where("id = (?) AND status = ?", pending, "pending").
		Updates(map[string]any{"status": "running", "started_at": now, "updated_at": now, "lease_owner": s.owner, "lease_expires_at": lease})
	if updated.Error != nil {
		return nil, updated.Error
	}
	if updated.RowsAffected == 0 {
		return nil, nil
	}
	s.notifyInstallation(ctx, record.ID)
	return &record, nil
}

func (s *Service) runInstallation(parent context.Context, record model.K3sInstallation) {
	timeout := executionTimeout
	if record.Action == "uninstall" {
		timeout = uninstallTimeout
	}
	ctx, cancel := context.WithTimeout(parent, timeout)
	defer cancel()
	// Scope is reconstructed from the saved project plus a fresh actor lookup;
	// no administrator flag from a browser request is trusted by the worker.
	var actor model.User
	if err := s.db.WithContext(ctx).First(&actor, "uuid = ?", record.CreatedBy).Error; err != nil {
		denied := ErrPermission
		if record.Action == "uninstall" {
			denied = ErrUninstallPermission
		}
		s.finish(parent, record, denied)
		return
	}
	ctx = database.WithDepartmentScope(ctx, database.DepartmentScope{ProjectID: record.ProjectID, DepartmentID: record.DepartmentID, UserID: record.CreatedBy, AllDepartments: actor.IsSuperuser})
	snapshot, err := s.decode(record)
	if err != nil {
		s.finish(parent, record, err)
		return
	}
	// 心跳只使用不可变授权快照，不并发读取安装过程中变化的 ClusterID 和 Hosts。
	installationID, actorID, action := record.ID, record.CreatedBy, record.Action
	heartbeatDone := make(chan struct{})
	heartbeatFailure := make(chan error, 1)
	go func() {
		defer close(heartbeatDone)
		ticker := time.NewTicker(10 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				if err := s.recheckInstallationAuthority(ctx, actorID, action, snapshot); err != nil {
					if ctx.Err() != nil {
						return
					}
					stage := "guard"
					if action == "uninstall" {
						stage = "uninstall_guard"
					}
					heartbeatFailure <- installationError(stage, err)
					cancel()
					return
				}
				lease := time.Now().UTC().Add(leaseTTL)
				updated := s.db.WithContext(ctx).Model(&model.K3sInstallation{}).Where("uuid = ? AND status = ? AND lease_owner = ?", installationID, "running", s.owner).Update("lease_expires_at", lease)
				if updated.Error != nil || updated.RowsAffected != 1 {
					if ctx.Err() != nil {
						return
					}
					slog.ErrorContext(ctx, "续租 K3s 安装任务失败", "operation", "k3s_heartbeat", "installation_id", installationID, "err", updated.Error)
					heartbeatFailure <- installationError("record", ErrRemote)
					cancel()
					return
				}
				if err := s.db.WithContext(ctx).Model(&model.K3sInstallationHostLock{}).Where("installation_id = ?", installationID).Update("expires_at", lease).Error; err != nil {
					if ctx.Err() != nil {
						return
					}
					slog.ErrorContext(ctx, "续租 K3s 安装主机锁失败", "operation", "k3s_heartbeat", "installation_id", installationID, "err", err)
					heartbeatFailure <- installationError("record", ErrRemote)
					cancel()
					return
				}
			}
		}
	}()
	err = s.perform(ctx, &record)
	cancel()
	<-heartbeatDone
	select {
	case heartbeatErr := <-heartbeatFailure:
		err = heartbeatErr
	default:
	}
	s.finish(context.WithoutCancel(parent), record, err)
}

func (s *Service) finish(ctx context.Context, record model.K3sInstallation, err error) {
	if snapshot, decodeErr := s.decode(record); record.Action == "create" && (decodeErr == nil && snapshot.Input.Mode == "k3d" || k3dRecordHint(record)) {
		s.finishK3d(ctx, record, err)
		return
	}
	now := time.Now().UTC()
	status, message := "succeeded", ""
	if err != nil {
		status = "failed"
		message = safeFailure(err)
		if record.Action == "uninstall" {
			var failure *installationFailure
			cleanupFailed := errors.As(err, &failure) && failure.stage == "uninstall_cleanup"
			if !cleanupFailed && errors.Is(err, context.Canceled) {
				message = "卸载连接已中断，实际状态未知，请保留现场并检查，不会自动重试。"
			}
			if !cleanupFailed && errors.Is(err, context.DeadlineExceeded) {
				message = "卸载超时，实际状态未知，请保留现场并检查，不会自动重试。"
			}
		}
		attributes := []any{"operation", "k3s_installation", "installation_id", record.ID, "err", err}
		var failure *installationFailure
		if errors.As(err, &failure) {
			attributes = append(attributes, "stage", failure.stage)
			if failure.code >= 0 {
				attributes = append(attributes, "exit_code", failure.code)
			}
		}
		slog.ErrorContext(ctx, "K3s 主机任务失败", append(attributes, "action", record.Action)...)
		var hosts []Host
		_ = json.Unmarshal(record.Hosts, &hosts)
		for index := range hosts {
			if hosts[index].Status == "succeeded" {
				continue
			}
			installedServer := hosts[index].Role == "server" && record.Action == "create" && record.ClusterID != ""
			if hosts[index].Status == "installing" || hosts[index].Status == "checking" || installedServer {
				hosts[index].Status = "failed"
				hosts[index].Message = message
				if installedServer {
					hosts[index].Message = "控制平面已安装，集群验收未通过：" + message
				}
			} else {
				hosts[index].Status = "not_started"
				hosts[index].Message = "前序步骤未完成"
			}
			hosts[index].ProgressUpdatedAt = &now
		}
		encoded, _ := json.Marshal(hosts)
		record.Hosts = json.RawMessage(encoded)
		operation := "安装"
		if record.Action == "uninstall" {
			operation = "卸载"
		}
		if record.Action == "uninstall" {
			record.Logs = appendInstallationLog(record.Logs, time.Now().Format("15:04:05")+" "+operation+"未完成："+message+"\n")
		}
	}
	updates := map[string]any{"status": status, "error_message": message, "finished_at": now, "updated_at": now, "lease_owner": "", "lease_expires_at": nil, "cluster_id": record.ClusterID, "logs": record.Logs, "hosts": record.Hosts}
	changed := false
	if err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		updated := tx.Model(&model.K3sInstallation{}).Where("uuid = ? AND lease_owner = ? AND status = ?", record.ID, s.owner, "running").Updates(updates)
		if updated.Error != nil {
			return updated.Error
		}
		if updated.RowsAffected == 0 {
			return nil
		}
		changed = true
		// SSH 断开不能证明官方 sudo 子进程已退出；未知破坏阶段保留永久互斥。
		if status == "failed" && record.Action == "uninstall" && uninstallDestructiveStage(record.Hosts) {
			return nil
		}
		return tx.Where("installation_id = ?", record.ID).Delete(&model.K3sInstallationHostLock{}).Error
	}); err != nil {
		slog.ErrorContext(ctx, "保存 K3s 安装结果失败", "operation", "k3s_finish", "installation_id", record.ID, "err", err)
	} else if changed {
		s.notifyInstallation(ctx, record.ID)
	}
}

func safeFailure(err error) string {
	var failure *installationFailure
	if errors.As(err, &failure) {
		return failure.Error()
	}
	if errors.Is(err, ErrPreflightFailed) {
		return preflightFailureMessage(err)
	}
	for _, safe := range []error{ErrUninstallPermission, ErrUninstallUnsupported, ErrUninstallChanged, ErrUninstallConfirmation, ErrUninstallIncomplete, ErrPermission, ErrHostChanged, ErrTargetVersionChanged, ErrPreflightRequired, ErrHostBusy, ErrExistingInstallation, ErrRemote, ErrReadiness, ErrInvalidInput, kube.ErrJoinUnsupported, kube.ErrHostClusterOccupied} {
		if errors.Is(err, safe) {
			return safe.Error()
		}
	}
	if errors.Is(err, context.Canceled) {
		return "安装连接已中断，请检查主机上的实际状态。"
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return "安装超时，请检查主机上的实际状态。"
	}
	return "安装未完成，请检查主机服务、集群连接和安装配置。"
}

func (s *Service) persistProgress(record *model.K3sInstallation, updates map[string]any) error {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return s.persistProgressContext(ctx, record, updates)
}

func (s *Service) persistProgressContext(ctx context.Context, record *model.K3sInstallation, updates map[string]any) error {
	result := s.db.WithContext(ctx).Model(&model.K3sInstallation{}).Where("uuid = ? AND lease_owner = ? AND status = ?", record.ID, s.owner, "running").Updates(updates)
	if result.Error != nil || result.RowsAffected != 1 {
		err := result.Error
		if err == nil {
			err = ErrHostChanged
		}
		slog.Error("保存 K3s 安装进度失败", "operation", "k3s_progress", "installation_id", record.ID, "err", err)
		return installationError("record", ErrRemote)
	}
	s.notifyInstallation(ctx, record.ID)
	return nil
}

func (s *Service) log(record *model.K3sInstallation, message string) error {
	if record.Action != "uninstall" {
		slog.Info("K3s 安装状态", "installation_id", record.ID, "message", message)
		return nil
	}
	line := time.Now().Format("15:04:05") + " " + message + "\n"
	record.Logs = appendInstallationLog(record.Logs, line)
	return s.persistProgress(record, map[string]any{"logs": record.Logs})
}

func (s *Service) hostProgress(record *model.K3sInstallation, hosts []Host, index int, status, message string) error {
	now := time.Now().UTC()
	hosts[index].Status = status
	hosts[index].Message = message
	hosts[index].ProgressUpdatedAt = &now
	encoded, _ := json.Marshal(hosts)
	record.Hosts = json.RawMessage(encoded)
	return s.persistProgress(record, map[string]any{"hosts": record.Hosts})
}

func (s *Service) perform(ctx context.Context, record *model.K3sInstallation) error {
	snapshot, err := s.decode(*record)
	if err != nil {
		return err
	}
	if record.Action == "uninstall" {
		return s.performUninstall(ctx, record, snapshot)
	}
	if err := s.recheckRuntime(ctx, *record, snapshot); err != nil {
		return err
	}
	input := snapshot.Input
	if input.Mode == "k3d" {
		return s.performK3d(ctx, record, snapshot)
	}
	var hosts []Host
	if json.Unmarshal(record.Hosts, &hosts) != nil {
		return ErrInvalidInput
	}
	serverIndex := -1
	if input.Action == "create" {
		for index, host := range hosts {
			if host.Role == "server" {
				serverIndex = index
				break
			}
		}
		host := hosts[serverIndex]
		installInput, err := s.beforeHostInstall(ctx, *record, snapshot, host)
		if err != nil {
			return err
		}
		if err := s.log(record, "安装控制平面："+host.Name); err != nil {
			return err
		}
		if err := s.hostProgress(record, hosts, serverIndex, "installing", ""); err != nil {
			return err
		}
		current, bundle, err := s.loadReviewedHost(ctx, snapshot, host.ID)
		if err != nil {
			return err
		}
		key := make([]byte, 32)
		if _, err := rand.Read(key); err != nil {
			return err
		}
		token := base64.RawURLEncoding.EncodeToString(key)
		script, err := installScript(host, installInput, record.ID, token)
		if err != nil {
			return err
		}
		if err := s.recheckRuntime(ctx, *record, snapshot); err != nil {
			return err
		}
		if err := s.runHostOperation(ctx, record, hosts, serverIndex, "ssh", func(ctx context.Context, output io.Writer) error {
			return s.withTerminalObservations(ctx, current, bundle, []terminalObservation{nativeTerminalObservation(host.Role, installInput)}, output, func(ctx context.Context) error { return s.transport.Run(ctx, current, bundle, script, output) })
		}, installationLogSecrets(installInput, bundle, token)...); err != nil {
			return err
		}
		importRecord := *record
		var cluster *model.KubernetesCluster
		if err := s.runHostOperation(ctx, record, hosts, serverIndex, "import", func(ctx context.Context, _ io.Writer) error {
			kubeconfig, err := s.transport.Read(ctx, current, bundle, "set -eu\ncat /etc/rancher/k3s/k3s.yaml\n")
			if err != nil {
				return err
			}
			value, err := rewriteKubeconfigEndpoint([]byte(kubeconfig), input.Endpoint)
			if err != nil {
				return err
			}
			if err := s.recheckRuntime(ctx, importRecord, snapshot); err != nil {
				return err
			}
			cluster, err = s.kubernetes.Create(ctx, importRecord.CreatedBy, kube.Input{Name: input.Name, Mode: model.KubernetesKubeconfig, DefaultNamespace: "default", Kubeconfig: &value})
			return err
		}); err != nil {
			return installationError("import", err)
		}
		record.ClusterID = cluster.ID
		if err := s.persistProgress(record, map[string]any{"cluster_id": record.ClusterID}); err != nil {
			return err
		}
		if disabled, _ := input.ServerOptions["disable-agent"].(bool); !disabled {
			installationID := record.ID
			if err := s.runHostOperation(ctx, record, hosts, serverIndex, "node", func(ctx context.Context, _ io.Writer) error {
				return s.waitForNode(ctx, cluster.ID, installationID, host.ID)
			}); err != nil {
				return installationError("node", err)
			}
			if err := s.recheckRuntime(ctx, *record, snapshot); err != nil {
				return err
			}
			if err := s.kubernetes.AppendHosts(ctx, cluster.ID, []string{host.ID}); err != nil {
				return installationError("association", err)
			}
		}
		if err := s.hostProgress(record, hosts, serverIndex, "ready", "控制平面已安装，等待集群验收"); err != nil {
			return err
		}
		if err := s.log(record, "集群已接入 EDO，等待系统组件就绪"); err != nil {
			return err
		}
	}
	if isServerJoin(input) {
		host := hosts[0]
		if err := s.log(record, "安装加入控制平面："+host.Name); err != nil {
			return err
		}
		if err := s.hostProgress(record, hosts, 0, "installing", ""); err != nil {
			return err
		}
		installInput, err := s.beforeHostInstall(ctx, *record, snapshot, host)
		if err != nil {
			return err
		}
		current, bundle, err := s.loadReviewedHost(ctx, snapshot, host.ID)
		if err != nil {
			return err
		}
		script, err := installScript(host, installInput, record.ID, installInput.ServerToken)
		if err != nil {
			return err
		}
		if err := s.recheckRuntime(ctx, *record, snapshot); err != nil {
			return err
		}
		if err := s.runHostOperation(ctx, record, hosts, 0, "ssh", func(ctx context.Context, output io.Writer) error {
			return s.withTerminalObservations(ctx, current, bundle, []terminalObservation{nativeTerminalObservation(host.Role, installInput)}, output, func(ctx context.Context) error { return s.transport.Run(ctx, current, bundle, script, output) })
		}, installationLogSecrets(installInput, bundle, installInput.ServerToken)...); err != nil {
			return err
		}
		readyRecord := *record
		if err := s.runHostOperation(ctx, record, hosts, 0, "node", func(ctx context.Context, _ io.Writer) error {
			return s.waitForJoinedServer(ctx, &readyRecord, snapshot, host)
		}); err != nil {
			return installationError("node", err)
		}
		// Membership now contains the reviewed node. Do not compare it against
		// the pre-install set; waitForJoinedServer verified the exact addition.
		if err := s.recheck(ctx, *record, snapshot); err != nil {
			return err
		}
		if err := s.kubernetes.AppendHosts(ctx, record.ClusterID, []string{host.ID}); err != nil {
			return installationError("association", err)
		}
		if err := s.hostProgress(record, hosts, 0, "succeeded", "Master 已就绪，etcd 成员已加入并关联"); err != nil {
			return err
		}
		return s.log(record, "Master 加入完成")
	}
	// Mint short-lived, CA-bound bootstrap credentials, never read the original
	// server token. Revoke this task's credential even when a node fails to join.
	for index, host := range hosts {
		if host.Role != "agent" {
			continue
		}
		if err := s.recheckRuntime(ctx, *record, snapshot); err != nil {
			return err
		}
		if err := s.log(record, "安装工作节点："+host.Name); err != nil {
			return err
		}
		if err := s.hostProgress(record, hosts, index, "installing", ""); err != nil {
			return err
		}
		join, err := s.kubernetes.CreateNodeJoin(ctx, record.ClusterID, kube.NodeJoinInput{Provider: "k3s", Endpoint: input.Endpoint, Minutes: 15})
		if err != nil {
			return err
		}
		err = s.installAgent(ctx, record, snapshot, hosts, index, join)
		revokeCtx, cancel := context.WithTimeout(kube.WithInternalClusterAccess(context.WithoutCancel(ctx), "node-bootstrap-cleanup"), 10*time.Second)
		revokeErr := s.kubernetes.RevokeNodeJoin(revokeCtx, record.ClusterID, join.ID, join.ResourceIdentity)
		cancel()
		if err != nil {
			return err
		}
		if revokeErr != nil {
			return revokeErr
		}
		if err := s.recheckRuntime(ctx, *record, snapshot); err != nil {
			return err
		}
		if err := s.kubernetes.AppendHosts(ctx, record.ClusterID, []string{host.ID}); err != nil {
			return installationError("association", err)
		}
		if err := s.hostProgress(record, hosts, index, "succeeded", "节点已就绪并关联"); err != nil {
			return err
		}
	}
	if input.Action == "create" {
		readyRecord := *record
		if err := s.runHostOperation(ctx, record, hosts, serverIndex, "components", func(ctx context.Context, _ io.Writer) error {
			return s.waitForCreatedComponents(ctx, &readyRecord, snapshot)
		}); err != nil {
			return err
		}
	}
	if serverIndex >= 0 {
		if err := s.hostProgress(record, hosts, serverIndex, "succeeded", "控制平面和系统组件已就绪"); err != nil {
			return err
		}
	}
	return s.log(record, "K3s 安装完成")
}

func (s *Service) installAgent(ctx context.Context, record *model.K3sInstallation, snapshot savedInput, hosts []Host, index int, join *kube.NodeJoin) error {
	host := hosts[index]
	if join.Token == "" {
		return kube.ErrJoinUnsupported
	}
	input, err := s.beforeHostInstall(ctx, *record, snapshot, host)
	if err != nil {
		return err
	}
	current, bundle, err := s.loadReviewedHost(ctx, snapshot, host.ID)
	if err != nil {
		return err
	}
	script, err := installScript(host, input, record.ID, join.Token)
	if err != nil {
		return err
	}
	if err := s.recheckRuntime(ctx, *record, snapshot); err != nil {
		return err
	}
	if err := s.runHostOperation(ctx, record, hosts, index, "ssh", func(ctx context.Context, output io.Writer) error {
		return s.withTerminalObservations(ctx, current, bundle, []terminalObservation{nativeTerminalObservation(host.Role, input)}, output, func(ctx context.Context) error { return s.transport.Run(ctx, current, bundle, script, output) })
	}, installationLogSecrets(input, bundle, join.Token)...); err != nil {
		return err
	}
	clusterID, installationID := record.ClusterID, record.ID
	return s.runHostOperation(ctx, record, hosts, index, "node", func(ctx context.Context, _ io.Writer) error {
		return installationError("node", s.waitForNode(ctx, clusterID, installationID, host.ID))
	})
}

func (s *Service) waitForNode(ctx context.Context, clusterID, installationID, hostID string) error {
	if err := s.kubernetes.RequireClusterPermission(ctx, clusterID, "", "kubernetes.node.create"); err != nil {
		return err
	}
	client, err := s.kubernetes.Clientset(kube.WithInternalClusterAccess(ctx, "node-bootstrap"), clusterID)
	if err != nil || client == nil {
		if err == nil {
			err = ErrRemote
		}
		return err
	}
	readyCtx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	ticker := time.NewTicker(3 * time.Second)
	defer ticker.Stop()
	for {
		if err := s.kubernetes.RequireClusterPermission(readyCtx, clusterID, "", "kubernetes.node.create"); err != nil {
			return err
		}
		list, err := client.CoreV1().Nodes().List(readyCtx, metav1.ListOptions{LabelSelector: "edo.dev/installation=" + installationID + ",edo.dev/host=" + hostID})
		if terminalReadinessError(err) {
			return ErrPermission
		}
		if err == nil {
			for _, node := range list.Items {
				for _, condition := range node.Status.Conditions {
					if condition.Type == "Ready" && condition.Status == "True" {
						return nil
					}
				}
			}
		}
		select {
		case <-readyCtx.Done():
			return fmt.Errorf("%w: %v", ErrReadiness, readyCtx.Err())
		case <-ticker.C:
		}
	}
}
