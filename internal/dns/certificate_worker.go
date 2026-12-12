package dnsmanager

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"golang.org/x/sync/errgroup"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"edo/internal/access"
	"edo/internal/domainproxy"
	"edo/internal/model"
)

// 每个证书独立租约，签发与目标分发均在事务外执行。
func (c *Controller) RunCertificates(ctx context.Context) error {
	timer := time.NewTicker(5 * time.Second)
	defer timer.Stop()
	slots := make(chan struct{}, 3)
	var wg sync.WaitGroup
	defer wg.Wait()
	for {
		if n := cap(slots) - len(slots); n > 0 {
			now := time.Now().UTC()
			var ids []string
			err := c.db.WithContext(ctx).Model(&model.DomainCertificate{}).Where("next_attempt <= ? AND (claim_until IS NULL OR claim_until <= ?)", now, now).Order("next_attempt,id").Limit(n).Pluck("uuid", &ids).Error
			if err != nil && ctx.Err() == nil {
				slog.ErrorContext(ctx, "读取待签发及同步证书失败", "err", err)
			}
			for _, id := range ids {
				slots <- struct{}{}
				wg.Go(func() {
					defer func() { <-slots }()
					if err := c.processCertificate(ctx, id); err != nil && ctx.Err() == nil {
						slog.ErrorContext(ctx, "处理域名证书失败", "certificate_id", id, "err", err)
					}
				})
			}
		}
		select {
		case <-ctx.Done():
			return nil
		case <-timer.C:
		}
	}
}

func (c *Controller) processCertificate(parent context.Context, id string) error {
	ctx, cancel := context.WithTimeout(parent, 10*time.Minute)
	defer cancel()
	db := c.db.WithContext(ctx)
	var item model.DomainCertificate
	err := db.Transaction(func(tx *gorm.DB) error {
		now := time.Now().UTC()
		var pending model.DomainCertificate
		if err := tx.Where("uuid = ? AND next_attempt <= ? AND (claim_until IS NULL OR claim_until <= ?)", id, now, now).Find(&pending).Error; err != nil || pending.ID == "" {
			return err
		}
		// 根域名及其通配证书共享同一个 TXT 名称。只在领取时锁区域，网络请求在事务外执行。
		if pending.RenewAt == nil || !pending.RenewAt.After(now) {
			var zone model.DNSDomain
			if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Select("uuid").Where("uuid = ?", pending.DomainID).Take(&zone).Error; err != nil {
				return err
			}
			base := strings.TrimPrefix(pending.Name, "*.")
			var busy int64
			if err := tx.Model(&model.DomainCertificate{}).Where("domain_id = ? AND name IN ? AND claim_until > ?", zone.ID, []string{base, "*." + base}, now).Count(&busy).Error; err != nil {
				return err
			}
			if busy > 0 {
				return tx.Model(&pending).Where("version = ? AND next_attempt <= ? AND (claim_until IS NULL OR claim_until <= ?)", pending.Version, now, now).Update("next_attempt", now.Add(15*time.Second)).Error
			}
		}
		pending.Claim = uuid.NewString()
		res := tx.Model(&pending).Where("version = ? AND next_attempt <= ? AND (claim_until IS NULL OR claim_until <= ?)", pending.Version, now, now).Updates(map[string]any{"claim": pending.Claim, "claim_until": now.Add(12 * time.Minute)})
		if res.Error != nil || res.RowsAffected == 0 {
			return res.Error
		}
		item = pending
		return nil
	})
	if err != nil || item.ID == "" {
		return err
	}
	next, err := c.reconcileCertificate(certificateContext(ctx, &item), &item)
	if err != nil {
		item.Status, item.Message = "failed", RegistrationError(err)
		if item.Message == "" {
			item.Message = ErrRenew.Error()
		}
		next = time.Now().UTC().Add(time.Hour)
	}
	finish, stop := context.WithTimeout(context.WithoutCancel(parent), 5*time.Second)
	defer stop()
	result := c.db.WithContext(finish).Model(&item).Where("claim = ?", item.Claim).Updates(map[string]any{"claim": "", "claim_until": nil, "next_attempt": next, "status": item.Status, "message": item.Message})
	if result.Error != nil {
		return errors.Join(err, result.Error)
	}
	if result.RowsAffected != 1 {
		return errors.Join(err, ErrVersion)
	}
	return err
}

func (c *Controller) authorizedCertificate(ctx context.Context, item *model.DomainCertificate) (*model.User, error) {
	actor, err := c.certificateActor(ctx, item.ProjectID, item.DepartmentID, item.ManagedBy)
	if err != nil {
		return nil, err
	}
	if item.Permission != access.PermissionDNSCreate && item.Permission != access.PermissionDNSUpdate {
		return nil, ErrCertificatePermission
	}
	if err = c.require(ctx, actor, item.Permission); err != nil {
		return nil, err
	}
	return actor, nil
}

func (c *Controller) reconcileCertificate(ctx context.Context, item *model.DomainCertificate) (time.Time, error) {
	actor, err := c.authorizedCertificate(ctx, item)
	if err != nil {
		return time.Time{}, err
	}
	ctx = withCertificateResources(ctx, actor, item.ProjectID)
	var cert *domainproxy.Certificate
	if item.CertificateCipher == "" || item.RenewAt == nil || !item.RenewAt.After(time.Now()) {
		cert, err = c.issueCertificate(ctx, item)
		if err != nil {
			return time.Time{}, err
		}
		// DNS 验证可能耗时数分钟，分发前重新检查授权。
		actor, err = c.authorizedCertificate(ctx, item)
		if err != nil {
			return time.Time{}, err
		}
	} else {
		cert, err = c.openCertificate(item)
		if err != nil {
			return time.Time{}, err
		}
	}
	item.Status, item.Message = "ready", ""
	var targets []model.CertificateTarget
	if err = c.db.WithContext(ctx).Where("certificate_id = ? AND status <> ?", item.ID, "ready").Find(&targets).Error; err != nil {
		return time.Time{}, err
	}
	next := *item.RenewAt
	var group errgroup.Group
	group.SetLimit(4)
	for _, t := range targets {
		group.Go(func() error {
			err := c.distribute(ctx, actor, &t, cert)
			values := map[string]any{"status": "ready", "message": "", "synced_at": time.Now().UTC()}
			if err != nil {
				slog.ErrorContext(ctx, "分发证书失败", "certificate_id", item.ID, "target_id", t.ID, "err", err)
				msg := RegistrationError(err)
				if msg == "" {
					msg = domainproxy.ErrSyncFailed.Error()
				}
				values = map[string]any{"status": "failed", "message": msg}
			}
			save := c.db.WithContext(ctx).Model(&t).Where("certificate_id = ?", item.ID).Updates(values)
			if save.Error != nil {
				slog.ErrorContext(ctx, "记录证书同步结果失败", "target_id", t.ID, "err", save.Error)
			}
			return errors.Join(err, save.Error)
		})
	}
	if err := group.Wait(); err != nil {
		if retry := time.Now().UTC().Add(5 * time.Minute); retry.Before(next) {
			next = retry
		}
	}
	return next, nil
}

func (c *Controller) distribute(ctx context.Context, actor *model.User, t *model.CertificateTarget, cert *domainproxy.Certificate) error {
	if err := c.targetAccess(ctx, actor, t.Kind); err != nil {
		return err
	}
	host, err := verifyTargetIdentity(c.db.WithContext(ctx), t)
	if err != nil {
		return err
	}
	dest, err := c.syncTarget(*t)
	if err != nil {
		return err
	}
	var cluster domainproxy.SyncCluster
	if t.Kind == "kubernetes" {
		if c.clusters == nil {
			return domainproxy.ErrSyncTarget
		}
		cluster = certificateCluster{c.clusters, c.Service, actor}
	}
	return c.syncCert(ctx, dest, cert, host, c.secrets, cluster)
}

func certificateAAD(item *model.DomainCertificate) []byte {
	return []byte("domain-certificate:" + item.ID + ":" + item.Name)
}

func (c *Controller) openCertificate(item *model.DomainCertificate) (*domainproxy.Certificate, error) {
	if item.CertificateCipher == "" || item.ExpiresAt == nil || !item.ExpiresAt.After(time.Now()) {
		return nil, ErrCertificatePending
	}
	raw, err := c.secrets.Decrypt(item.CertificateCipher, certificateAAD(item))
	if err != nil {
		return nil, err
	}
	var cert domainproxy.Certificate
	if err = json.Unmarshal([]byte(raw), &cert); err != nil {
		return nil, err
	}
	return &cert, nil
}

func (c *Controller) issueCertificate(ctx context.Context, item *model.DomainCertificate) (*domainproxy.Certificate, error) {
	db := c.db.WithContext(ctx)
	d, dns, zone, err := c.domainProvider(ctx, item.DomainID)
	if err != nil {
		return nil, err
	}
	name, err := certificateName(item.Prefix, d.Name)
	if err != nil || d.DepartmentID != item.DepartmentID || d.Account.DepartmentID != item.DepartmentID || name != item.Name {
		return nil, ErrCertificateScope
	}
	key, err := c.secrets.Decrypt(item.AccountCipher, []byte("acme:"+item.ID))
	if err != nil {
		return nil, err
	}
	result := db.Model(item).Where("claim = ?", item.Claim).Updates(map[string]any{"status": "issuing", "message": ""})
	if result.Error != nil {
		return nil, result.Error
	}
	if result.RowsAffected != 1 {
		return nil, ErrVersion
	}
	config := domainproxy.Config{TLS: true, Email: item.Email, DirectoryURL: item.DirectoryURL}
	cert, err := c.issue(ctx, config, item.Name, zone, dns, key)
	if err != nil {
		return nil, errors.Join(ErrRenew, err)
	}
	if cert == nil || !cert.ExpiresAt.After(time.Now()) {
		return nil, ErrRenew
	}
	cert.AccountKey = ""
	raw, err := json.Marshal(cert)
	if err != nil {
		return nil, err
	}
	cipher, err := c.secrets.Encrypt(string(raw), certificateAAD(item))
	if err != nil {
		return nil, err
	}
	renew := cert.ExpiresAt.Add(-min(30*24*time.Hour, time.Until(cert.ExpiresAt)/3))
	err = db.Transaction(func(tx *gorm.DB) error {
		result := tx.Model(item).Where("claim = ?", item.Claim).Updates(map[string]any{"certificate_cipher": cipher, "certificate_revision": item.Claim, "expires_at": cert.ExpiresAt, "renew_at": renew, "status": "ready", "message": ""})
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected != 1 {
			return ErrVersion
		}
		if err := tx.Model(&model.CertificateTarget{}).Where("certificate_id = ?", item.ID).Updates(map[string]any{"status": "pending", "message": ""}).Error; err != nil {
			return err
		}
		// 使用此证书的站点在下一轮刷新，暂停新注册不影响存量站点。
		policies := tx.Model(&model.DomainRegistrationPolicy{}).Select("domain_id").Where("certificate_id = ?", item.ID)
		return tx.Model(&model.ApplicationDomain{}).Where("project_id = ? AND domain_id IN (?) AND status <> ?", item.ProjectID, policies, "releasing").Update("next_attempt", time.Now().UTC()).Error
	})
	if err != nil {
		return nil, err
	}
	item.ExpiresAt, item.RenewAt = &cert.ExpiresAt, &renew
	return cert, nil
}
