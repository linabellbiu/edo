package dnsmanager

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/netip"
	"sync"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"

	"edo/internal/access"
	"edo/internal/applifetime"
	"edo/internal/domainproxy"
	"edo/internal/model"
	"edo/internal/secret"
)

type Controller struct {
	*Service
	apply    func(context.Context, domainproxy.Config, domainproxy.Site, *domainproxy.Certificate, *model.Host, *secret.Manager) error
	remove   func(context.Context, domainproxy.Config, domainproxy.Site, *model.Host, *secret.Manager) error
	syncCert func(context.Context, domainproxy.SyncTarget, *domainproxy.Certificate, *model.Host, *secret.Manager, domainproxy.SyncCluster) error
	issue    func(context.Context, domainproxy.Config, string, string, domainproxy.RecordProvider, string) (*domainproxy.Certificate, error)
}

func NewController(s *Service, resolvers ...netip.AddrPort) *Controller {
	issuer := domainproxy.NewIssuer(resolvers...)
	return &Controller{Service: s, apply: domainproxy.Apply, remove: domainproxy.Remove, issue: issuer.Issue, syncCert: domainproxy.SyncCertificate}
}

// 每条绑定独立领取，不在数据库事务中等待网络操作。进程中断后由超时租约恢复。
func (c *Controller) Run(ctx context.Context) error {
	ticker := time.NewTicker(5 * time.Second)
	defer ticker.Stop()
	slots := make(chan struct{}, 4)
	var workers sync.WaitGroup
	defer workers.Wait()
	for {
		if free := cap(slots) - len(slots); free > 0 {
			var ids []string
			now := time.Now().UTC()
			err := c.db.WithContext(ctx).Model(&model.ApplicationDomain{}).Where("next_attempt <= ? AND (claim_until IS NULL OR claim_until <= ?)", now, now).Order("next_attempt, id").Limit(free).Pluck("uuid", &ids).Error
			if err != nil && ctx.Err() == nil {
				slog.ErrorContext(ctx, "读取待处理应用域名失败", "err", err)
			}
			for _, id := range ids {
				slots <- struct{}{}
				workers.Go(func() {
					defer func() { <-slots }()
					if err := c.process(ctx, id); err != nil && ctx.Err() == nil {
						slog.ErrorContext(ctx, "处理应用域名失败", "binding_id", id, "err", err)
					}
				})
			}
		}
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
		}
	}
}

func (s *Service) checkpoint(ctx context.Context, b *model.ApplicationDomain, values map[string]any) error {
	result := s.db.WithContext(ctx).Model(&model.ApplicationDomain{}).Where("uuid = ? AND claim = ?", b.ID, b.Claim).Updates(values)
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected != 1 {
		return ErrVersion
	}
	return nil
}

func (c *Controller) process(parent context.Context, id string) error {
	now := time.Now().UTC()
	ctx, cancel := context.WithTimeout(parent, 8*time.Minute)
	defer cancel()
	db := c.db.WithContext(ctx)
	token := uuid.NewString()
	result := db.Model(&model.ApplicationDomain{}).Where("uuid = ? AND next_attempt <= ? AND (claim_until IS NULL OR claim_until <= ?)", id, now, now).Updates(map[string]any{"claim": token, "claim_until": now.Add(10 * time.Minute)})
	if result.Error != nil || result.RowsAffected == 0 {
		return result.Error
	}
	var b model.ApplicationDomain
	if err := db.Take(&b, "uuid = ? AND claim = ?", id, token).Error; err != nil {
		return err
	}
	releasing := b.Status == "releasing"
	delay, err := c.reconcile(ctx, &b)
	finish, stop := context.WithTimeout(context.WithoutCancel(parent), 5*time.Second)
	defer stop()
	q := c.db.WithContext(finish).Where("uuid = ? AND claim = ?", id, token)
	if releasing && err == nil {
		return q.Delete(&model.ApplicationDomain{}).Error
	}
	if err != nil {
		b.Message = RegistrationError(err)
		if b.Message == "" {
			b.Message = "域名处理失败，请核对解析服务和网关"
		}
		delay = 5 * time.Minute
		if errors.Is(err, ErrRenew) {
			delay = time.Hour
		}
		if !releasing {
			b.Status = "failed"
		}
	}
	values := map[string]any{"claim": "", "claim_until": nil, "next_attempt": time.Now().UTC().Add(delay), "status": b.Status, "message": b.Message}
	// 申请或续期过程中用户可能已释放，绝不能把释放改回使用中。
	if !releasing {
		q = q.Where("status <> ?", "releasing")
	}
	done := q.Model(&model.ApplicationDomain{}).Updates(values)
	if done.Error != nil {
		return errors.Join(err, done.Error)
	}
	if done.RowsAffected == 0 {
		return errors.Join(err, c.checkpoint(finish, &b, map[string]any{"claim": "", "claim_until": nil}))
	}
	return err
}

func (c *Controller) reconcile(ctx context.Context, b *model.ApplicationDomain) (time.Duration, error) {
	db := c.db.WithContext(ctx)
	if b.Status == "releasing" && !b.GatewayStarted && b.MarkerID == "" && b.RecordID == "" && b.DNSPhase == "" {
		return 0, nil
	}
	var p model.DomainRegistrationPolicy
	if err := db.Where("domain_id = ? AND project_id = ?", b.DomainID, b.ProjectID).Take(&p).Error; err != nil {
		return 0, err
	}
	if b.Status == "releasing" {
		return 0, c.release(ctx, b, p)
	}
	var app model.Application
	err := db.Select("uuid", "is_active").Where("uuid = ? AND project_id = ?", b.ApplicationID, b.ProjectID).Take(&app).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return 0, c.ChangeBinding(ctx, b.ProjectID, b.ApplicationID, b.ID, "", true)
	}
	if err != nil {
		return 0, err
	}
	var lifetime model.ApplicationLifetime
	if err = db.Select("expires_at").Where("application_id = ?", b.ApplicationID).Find(&lifetime).Error; err != nil {
		return 0, err
	}
	if lifetime.ExpiresAt != nil && !lifetime.ExpiresAt.After(time.Now()) {
		// 到期事务负责停用应用并提交释放状态。
		return 15 * time.Second, nil
	}
	if !app.IsActive && b.RecordID == "" {
		return 0, ErrInactive
	}
	source := *b
	if b.WorkflowID != "" {
		// 同一任务重发后可沿用原实例及端口，不能跨流水线、环境或部署节点接管。
		source.DeploymentID = ""
	}
	options, incomplete, err := c.deploymentTargets(db, b.ProjectID, b.ApplicationID, &source)
	if err != nil {
		return 0, err
	}
	t, ok := selectTarget(options, b.TargetID, p)
	if incomplete && (b.TargetID == "" || !ok) {
		return 15 * time.Second, nil
	}
	if !ok {
		if len(options) == 1 && options[0].local && p.LocalUpstreamHost == "" {
			return 0, ErrLocalAddress
		}
		if b.TargetID != "" && b.Upstream != "" {
			return 0, c.ChangeBinding(ctx, b.ProjectID, b.ApplicationID, b.ID, "", true)
		}
		if len(options) == 0 {
			b.Status = "pending"
			b.Message = "等待部署成功并发布可访问的端口"
			return 15 * time.Second, nil
		}
		return 0, ErrTarget
	}
	if b.TargetID == "" || b.Upstream == "" {
		b.TargetID, b.Upstream = t.ID, t.upstream
		if err := c.checkpoint(ctx, b, map[string]any{"target_id": b.TargetID, "source_plan_id": t.planID, "source_target_id": t.targetID, "upstream": b.Upstream}); err != nil {
			return 0, err
		}
	}
	if t.upstream != b.Upstream {
		return 0, c.ChangeBinding(ctx, b.ProjectID, b.ApplicationID, b.ID, "", true)
	}
	if b.Status == "active" && p.CertificateID != "" {
		var shared model.DomainCertificate
		if err := sharedCertificateQuery(db, p).Select("expires_at", "certificate_revision").Take(&shared).Error; err != nil {
			return 0, err
		}
		if shared.ExpiresAt != nil && shared.ExpiresAt.After(time.Now()) && b.CertificateRevision != "" && b.CertificateRevision == shared.CertificateRevision {
			return time.Minute, nil
		}
	}
	if b.Status == "active" && (!p.TLS || p.CertificateID == "" && b.RenewAt != nil && b.RenewAt.After(time.Now())) {
		return time.Minute, nil
	}
	site := domainproxy.Site{ID: b.ID, Name: b.Name, Upstream: b.Upstream}
	if err := domainproxy.ValidateSite(site); err != nil {
		return 0, errors.Join(ErrTarget, err)
	}
	if p.Gateway == "nginx" && p.ManagedBy != "" {
		actor, err := c.certificateActor(ctx, p.ProjectID, p.DepartmentID, p.ManagedBy)
		if err != nil {
			return 0, err
		}
		db = db.WithContext(withCertificateResources(ctx, actor, p.ProjectID))
		if err := c.require(ctx, actor, access.PermissionDNSUpdate); err != nil {
			return 0, err
		}
		if err := c.checkPolicyHost(ctx, actor); err != nil {
			return 0, err
		}
	}
	host, err := gatewayHost(db, &p)
	if err != nil {
		return 0, err
	}
	config, err := c.proxyConfig(p)
	if err != nil {
		return 0, err
	}
	records, err := c.managed(ctx, b, p)
	if err != nil {
		return 0, err
	}
	if err := records.ensure(ctx, false); err != nil {
		return 0, err
	}
	var cert *domainproxy.Certificate
	if p.TLS {
		cert, err = c.certificate(ctx, config, p, records)
		if errors.Is(err, ErrCertificatePending) {
			b.Status, b.Message = "pending", ErrCertificatePending.Error()
			return 15 * time.Second, nil
		}
		if err != nil {
			return 0, errors.Join(ErrRenew, err)
		}
	}
	if err := c.stillWanted(ctx, b); err != nil {
		return 0, err
	}
	if !b.GatewayStarted {
		b.GatewayStarted = true
		if err := c.checkpoint(ctx, b, map[string]any{"gateway_started": true}); err != nil {
			return 0, err
		}
	}
	if err := c.apply(ctx, config, site, cert, host, c.secrets); err != nil {
		return 0, errors.Join(ErrRouting, err)
	}
	if err := c.stillWanted(ctx, b); err != nil {
		return 0, err
	}
	if cert != nil {
		if err := c.checkpoint(ctx, b, map[string]any{"certificate_expires_at": cert.ExpiresAt, "certificate_revision": b.CertificateRevision}); err != nil {
			return 0, err
		}
	}
	if err := records.ensure(ctx, true); err != nil {
		return 0, err
	}
	b.Status = "active"
	b.Message = ""
	return time.Minute, nil
}
func (c *Controller) stillWanted(ctx context.Context, b *model.ApplicationDomain) error {
	var count int64
	db := c.db.WithContext(ctx)
	if err := db.Model(&model.ApplicationDomain{}).Where("uuid = ? AND claim = ? AND status <> ?", b.ID, b.Claim, "releasing").Count(&count).Error; err != nil {
		return err
	}
	if count != 1 {
		return ErrVersion
	}
	return applifetime.CheckActive(db, b.ApplicationID)
}

func sharedCertificateQuery(db *gorm.DB, p model.DomainRegistrationPolicy) *gorm.DB {
	return db.Where("uuid = ? AND project_id = ? AND domain_id = ? AND department_id = ?", p.CertificateID, p.ProjectID, p.DomainID, p.DepartmentID)
}

func (c *Controller) certificate(ctx context.Context, config domainproxy.Config, p model.DomainRegistrationPolicy, records *managedRecords) (*domainproxy.Certificate, error) {
	b := records.binding
	if p.CertificateID != "" {
		var shared model.DomainCertificate
		if err := sharedCertificateQuery(c.db.WithContext(ctx), p).Take(&shared).Error; err != nil {
			return nil, err
		}
		if shared.Name != "*."+policyName(*records.domain, p) {
			return nil, ErrCertificateScope
		}
		b.CertificateRevision = shared.CertificateRevision
		return c.openCertificate(&shared)
	}
	aad := []byte("cert:" + b.ID)
	if b.CertificateCipher != "" && b.RenewAt != nil && b.RenewAt.After(time.Now()) {
		raw, err := c.secrets.Decrypt(b.CertificateCipher, aad)
		if err != nil {
			return nil, err
		}
		var cert domainproxy.Certificate
		if err := json.Unmarshal([]byte(raw), &cert); err != nil {
			return nil, err
		}
		return &cert, nil
	}
	account, err := c.secrets.Decrypt(p.AccountCipher, []byte("acme:"+p.ID))
	if err != nil {
		return nil, err
	}
	cert, err := c.issue(ctx, config, b.Name, records.domain.Name+".", records.provider, account)
	if err != nil {
		return nil, err
	}
	cert.AccountKey = ""
	raw, err := json.Marshal(cert)
	if err != nil {
		return nil, err
	}
	cipher, err := c.secrets.Encrypt(string(raw), aad)
	if err != nil {
		return nil, err
	}
	renew := cert.ExpiresAt.Add(-min(30*24*time.Hour, time.Until(cert.ExpiresAt)/3))
	err = c.checkpoint(ctx, b, map[string]any{"certificate_cipher": cipher, "renew_at": renew})
	return cert, err
}

func (c *Controller) release(ctx context.Context, b *model.ApplicationDomain, p model.DomainRegistrationPolicy) error {
	// 一侧暂不可用时，仍尽力关闭另一侧的入口。只有两侧都成功才移除绑定。
	var recordErr error
	if b.MarkerID != "" || b.RecordID != "" || b.DNSPhase != "" {
		records, err := c.managed(ctx, b, p)
		if err == nil {
			err = records.cleanup(ctx)
		}
		if err == nil {
			err = c.checkpoint(ctx, b, map[string]any{"marker_id": "", "record_id": "", "dns_phase": ""})
		}
		recordErr = err
	}
	if !b.GatewayStarted {
		return recordErr
	}
	host, err := gatewayHost(c.db.WithContext(ctx), &p)
	if err != nil {
		return errors.Join(recordErr, err)
	}
	config, err := c.proxyConfig(p)
	if err != nil {
		return errors.Join(recordErr, err)
	}
	site := domainproxy.Site{ID: b.ID, Name: b.Name, Upstream: b.Upstream}
	if err := c.remove(ctx, config, site, host, c.secrets); err != nil {
		return errors.Join(recordErr, ErrRouting, err)
	}
	return errors.Join(recordErr, c.checkpoint(ctx, b, map[string]any{"gateway_started": false}))
}
