package dnsmanager

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"edo/internal/access"
	"edo/internal/database"
	"edo/internal/domainproxy"
	"edo/internal/model"
	"edo/internal/secret"
)

type certificateGrants map[string]bool

func TestCertificateChallengeErrorPrecedesRenewalSummary(t *testing.T) {
	err := errors.Join(ErrRenew, domainproxy.ErrChallenge, errors.New("internal"))
	if RegistrationError(err) != domainproxy.ErrChallenge.Error() {
		t.Fatal("证书状态应说明验证记录尚未生效")
	}
	if RegistrationError(errors.Join(err, domainproxy.ErrChallengeCleanup)) != domainproxy.ErrChallengeCleanup.Error() {
		t.Fatal("需要清理验证记录时应优先提示")
	}
}

func (g certificateGrants) HasPermission(_ context.Context, _ *model.User, p string) (bool, error) {
	return g[p], nil
}
func (g certificateGrants) ResolveProject(_ context.Context, _ *model.User, id string) (*model.Project, error) {
	return &model.Project{ID: id, DepartmentID: database.DefaultDepartmentID, IsActive: true}, nil
}

func certificateFixture(t *testing.T) (*domainFixture, *model.User, certificateGrants) {
	t.Helper()
	f := newDomainFixture(t, false)
	granted := certificateGrants{access.PermissionDNSCreate: true, access.PermissionDNSUpdate: true}
	f.ConfigureCertificateAccess(granted, nil)
	user := &model.User{ID: "admin", Username: "test-certs", IsActive: true, DepartmentID: f.domain.DepartmentID}
	mustDomain(t, f.db.Create(user).Error)
	f.issue = func(_ context.Context, config domainproxy.Config, name, zone string, _ domainproxy.RecordProvider, key string) (*domainproxy.Certificate, error) {
		if key == "" || config.Kind != "" || zone != "example.com." || config.Email != "ops@example.com" {
			t.Fatal("独立签发参数错误")
		}
		f.issued++
		return &domainproxy.Certificate{CertPEM: name, KeyPEM: "test-key-material", AccountKey: key, ExpiresAt: time.Now().UTC().Add(time.Duration(90+f.issued) * 24 * time.Hour)}, nil
	}
	return f, user, granted
}

func TestCertificateIndependentIssuanceAndRenewal(t *testing.T) {
	f, user, grants := certificateFixture(t)
	mustDomain(t, f.db.Where("domain_id = ?", f.domain.ID).Delete(&model.DomainRegistrationPolicy{}).Error)
	in := CertificateInput{Prefix: "*", Email: "ops@example.com", AcceptTerms: true}
	id, err := f.SaveCertificate(f.ctx, f.domain.ID, user, in)
	mustDomain(t, err)
	if _, err = f.SaveCertificate(f.ctx, f.domain.ID, user, in); !errors.Is(err, ErrCertificateExists) {
		t.Fatalf("相同证书重复下单 %v", err)
	}
	in.Prefix = "*.dev"
	second, err := f.SaveCertificate(f.ctx, f.domain.ID, user, in)
	mustDomain(t, err)
	mustDomain(t, f.processCertificate(t.Context(), id))
	mustDomain(t, f.processCertificate(t.Context(), second))
	view, err := f.Certificates(f.ctx, f.domain.ID, user)
	mustDomain(t, err)
	if len(view.Certificates) != 2 || f.issued != 2 || f.applied != 0 {
		t.Fatal("未独立申请两张证书")
	}
	for _, c := range view.Certificates {
		if c.Status != "ready" || c.RenewAt == nil || c.ExpiresAt == nil || c.InUse || len(c.Targets) != 0 {
			t.Fatalf("证书状态无效 %q", c.Status)
		}
	}
	if err = f.protect(f.ctx, f.domain, "_acme-challenge"); !errors.Is(err, ErrProtected) {
		t.Fatal("根区域验证记录未保护")
	}
	if err = f.protect(f.ctx, f.domain, "_acme-challenge.dev"); !errors.Is(err, ErrProtected) {
		t.Fatal("嵌套区域验证记录未保护")
	}
	if err = checkZoneFree(f.db, []string{f.domain.ID}); !errors.Is(err, ErrCertificateInUse) {
		t.Fatal("证书未阻止删除区域")
	}
	var stored model.DomainCertificate
	mustDomain(t, f.db.Where("uuid = ?", id).Take(&stored).Error)
	if strings.Contains(stored.CertificateCipher, "test-key-material") || stored.AccountCipher == "" {
		t.Fatal("证书密文无效")
	}
	cert, err := f.openCertificate(&stored)
	mustDomain(t, err)
	if cert.AccountKey != "" || cert.KeyPEM != "test-key-material" || cert.CertPEM != "*.example.com" {
		t.Fatal("证书内容或账户隔离不符")
	}
	mustDomain(t, f.ChangeCertificate(f.ctx, f.domain.ID, id, 1, false))
	mustDomain(t, f.processCertificate(t.Context(), id))
	if f.issued != 2 {
		t.Fatal("重试目标不应重新签发有效证书")
	}
	grants[access.PermissionDNSCreate] = false
	mustDomain(t, f.db.Model(&stored).Updates(map[string]any{"renew_at": time.Now().UTC().Add(-time.Minute), "next_attempt": time.Now().UTC().Add(-time.Second)}).Error)
	if err = f.processCertificate(t.Context(), id); !errors.Is(err, ErrCertificatePermission) || f.issued != 2 {
		t.Fatalf("撤权后仍可续期 err=%v issued=%d", err, f.issued)
	}
	mustDomain(t, f.ChangeCertificate(f.ctx, f.domain.ID, id, 2, true))
}

func TestCertificateSharingAndScope(t *testing.T) {
	f, user, _ := certificateFixture(t)
	for _, bad := range []string{"", "*.*", "dev.*", "**", "*.", "*.a..b", "dev/example", "@" + "."} {
		if _, err := certificateName(bad, f.domain.Name); !errors.Is(err, ErrLabel) {
			t.Errorf("不应允许名称 %q", bad)
		}
	}
	for prefix, want := range map[string]string{"@": "example.com", "*": "*.example.com", "*.dev": "*.dev.example.com", "app.dev": "app.dev.example.com"} {
		name, err := certificateName(prefix, f.domain.Name)
		if err != nil || name != want {
			t.Errorf("域名生成错误 %q", prefix)
		}
	}
	in := CertificateInput{Prefix: "*", Email: "ops@example.com", AcceptTerms: true}
	id, err := f.SaveCertificate(f.ctx, f.domain.ID, user, in)
	mustDomain(t, err)
	f.policy.CertificateID = id
	if err = f.SavePolicy(f.ctx, f.domain.ID, f.policy); !errors.Is(err, ErrCertificateScope) {
		t.Fatalf("通配证书跨层复用 %v", err)
	}
	f.policy.Subdomain = ""
	if err = f.SavePolicy(f.ctx, f.domain.ID, f.policy); !errors.Is(err, ErrLabel) {
		t.Fatal("留空不应作为通配范围")
	}
	f.policy.Subdomain = "*"
	mustDomain(t, f.SavePolicy(f.ctx, f.domain.ID, f.policy))
	if err = f.ChangeCertificate(f.ctx, f.domain.ID, id, 1, true); !errors.Is(err, ErrCertificateInUse) {
		t.Fatal("使用中的证书不能删除")
	}
	b := f.register(t)
	f.deploy(t, model.DeploymentPlanDocker, 8080)
	mustDomain(t, f.run(t, b))
	if f.binding(t).Status != "pending" || f.applied != 0 || f.issued != 0 {
		t.Fatal("等待签发时不应发布或发起单站点签发")
	}
	mustDomain(t, f.processCertificate(t.Context(), id))
	mustDomain(t, f.run(t, b))
	mustDomain(t, f.run(t, b))
	b = f.binding(t)
	if f.applied != 1 || f.issued != 1 || b.Status != "active" || b.CertificateCipher != "" || b.URL != "https://app.example.com" {
		t.Fatalf("未复用通配证书 签发 %d 下发 %d 状态 %s", f.issued, f.applied, b.Status)
	}
	mustDomain(t, f.SavePolicy(f.ctx, f.domain.ID, PolicyInput{Version: 2, Enabled: false}))
	mustDomain(t, f.db.Model(&model.DomainCertificate{}).Where("uuid = ?", id).Updates(map[string]any{"renew_at": time.Now().UTC().Add(-time.Minute), "next_attempt": time.Now().UTC().Add(-time.Minute)}).Error)
	mustDomain(t, f.processCertificate(t.Context(), id))
	mustDomain(t, f.run(t, b))
	if f.applied != 2 || f.issued != 2 || !f.binding(t).CertificateExpiresAt.After(*b.CertificateExpiresAt) {
		t.Fatalf("暂停新注册后存量路由仍应轮换证书 签发 %d 下发 %d", f.issued, f.applied)
	}
	f.change(t, b, true)
	mustDomain(t, f.run(t, b))
	view, err := f.Certificates(f.ctx, f.domain.ID, user)
	mustDomain(t, err)
	if len(view.Certificates) != 1 || !view.Certificates[0].InUse {
		t.Fatal("释放站点时不应删除共享证书")
	}
}

func TestCertificateTargetIdentityAndRedaction(t *testing.T) {
	f, user, grants := certificateFixture(t)
	in := CertificateInput{Prefix: "app", Email: "ops@example.com", AcceptTerms: true, Targets: []CertificateTargetInput{{Kind: "apisix", AdminURL: "https://gateway.example.com", AdminKey: "fixture-write-only"}, {Kind: "host", HostID: f.host.ID, CertPath: "/etc/certs/site.crt", KeyPath: "/etc/certs/site.key"}}}
	if _, err := f.SaveCertificate(f.ctx, f.domain.ID, user, in); !errors.Is(err, ErrCertificatePermission) {
		t.Fatal("DNS 权限不能直接写主机")
	}
	for _, p := range []string{access.PermissionClusterRead, access.PermissionHostTerminalOpen, access.PermissionTerminalFileRead, access.PermissionTerminalFileEdit, access.PermissionTerminalFileUpload} {
		grants[p] = true
	}
	id, err := f.SaveCertificate(f.ctx, f.domain.ID, user, in)
	mustDomain(t, err)
	view, err := f.Certificates(f.ctx, f.domain.ID, user)
	mustDomain(t, err)
	data, err := json.Marshal(view)
	mustDomain(t, err)
	if strings.Contains(string(data), "fixture-write-only") || len(view.Certificates) != 1 || len(view.Certificates[0].Targets) != 2 || !view.Certificates[0].Targets[0].HasAdminKey {
		t.Fatal("同步目标或脱敏不符")
	}
	in.ID, in.Version, in.AcceptTerms = id, 1, false
	for i, v := range view.Certificates[0].Targets {
		in.Targets[i].ID = v.ID
	}
	in.Targets[0].AdminKey = ""
	_, err = f.SaveCertificate(f.ctx, f.domain.ID, user, in)
	mustDomain(t, err)
	in.Version = 2
	in.Targets[0].AdminURL = "https://elsewhere.example.com"
	if _, err = f.SaveCertificate(f.ctx, f.domain.ID, user, in); !errors.Is(err, domainproxy.ErrSyncTarget) {
		t.Fatal("变更地址后复用了旧凭据")
	}
	in.Targets = nil
	_, err = f.SaveCertificate(f.ctx, f.domain.ID, user, in)
	mustDomain(t, err)
	view, err = f.Certificates(f.ctx, f.domain.ID, user)
	mustDomain(t, err)
	if len(view.Certificates[0].Targets) != 0 {
		t.Fatal("移除同步目标失败")
	}
}
func TestCertificateTargetsRetryIndependently(t *testing.T) {
	f, user, _ := certificateFixture(t)
	in := CertificateInput{Prefix: "*.dev", Email: "ops@example.com", AcceptTerms: true, Targets: []CertificateTargetInput{
		{Kind: "apisix", AdminURL: "https://first.example.com", AdminKey: "fixture-first"},
		{Kind: "apisix", AdminURL: "https://second.example.com", AdminKey: "fixture-second"},
	}}
	id, err := f.SaveCertificate(f.ctx, f.domain.ID, user, in)
	mustDomain(t, err)
	attempts := map[string]int{}
	var mu sync.Mutex
	f.syncCert = func(ctx context.Context, target domainproxy.SyncTarget, cert *domainproxy.Certificate, _ *model.Host, _ *secret.Manager, _ domainproxy.SyncCluster) error {
		mu.Lock()
		defer mu.Unlock()
		if cert.AccountKey != "" || cert.CertPEM != "*.dev.example.com" || cert.KeyPEM != "test-key-material" {
			t.Error("同步内容超出签发范围")
		}
		attempts[target.AdminKey]++
		if target.AdminKey == "fixture-first" && attempts[target.AdminKey] == 1 {
			return domainproxy.ErrSyncFailed
		}
		return nil
	}
	mustDomain(t, f.processCertificate(t.Context(), id))
	view, err := f.Certificates(f.ctx, f.domain.ID, user)
	mustDomain(t, err)
	targets := view.Certificates[0].Targets
	if targets[0].Status != "failed" || targets[1].Status != "ready" || targets[1].SyncedAt == nil {
		t.Fatalf("目标同步结果 %q %q", targets[0].Status, targets[1].Status)
	}
	mustDomain(t, f.ChangeCertificate(f.ctx, f.domain.ID, id, 1, false))
	mustDomain(t, f.processCertificate(t.Context(), id))
	if attempts["fixture-first"] != 2 || attempts["fixture-second"] != 1 || f.issued != 1 {
		t.Fatal("重试导致重复下单或重复写入成功目标")
	}
	mustDomain(t, f.db.Model(&model.DomainCertificate{}).Where("uuid = ?", id).Updates(map[string]any{"renew_at": time.Now().UTC().Add(-time.Minute), "next_attempt": time.Now().UTC().Add(-time.Minute)}).Error)
	mustDomain(t, f.processCertificate(t.Context(), id))
	if attempts["fixture-first"] != 3 || attempts["fixture-second"] != 2 || f.issued != 2 {
		t.Fatal("续期后未重新分发所有目标")
	}
}
func TestCertificateSharedChallengeLease(t *testing.T) {
	f, user, _ := certificateFixture(t)
	in := CertificateInput{Prefix: "@", Email: "ops@example.com", AcceptTerms: true}
	apex, err := f.SaveCertificate(f.ctx, f.domain.ID, user, in)
	mustDomain(t, err)
	in.Prefix = "*"
	wildcard, err := f.SaveCertificate(f.ctx, f.domain.ID, user, in)
	mustDomain(t, err)
	mustDomain(t, f.db.Model(&model.DomainCertificate{}).Where("uuid = ?", apex).Updates(map[string]any{"claim": "busy", "claim_until": time.Now().UTC().Add(time.Minute)}).Error)
	mustDomain(t, f.processCertificate(t.Context(), wildcard))
	var waiting model.DomainCertificate
	mustDomain(t, f.db.Where("uuid = ?", wildcard).Take(&waiting).Error)
	if f.issued != 0 || waiting.Status != "pending" || waiting.Claim != "" || !waiting.NextAttempt.After(time.Now()) {
		t.Fatal("同一个 TXT 验证名称被同时使用")
	}
	mustDomain(t, f.db.Model(&model.DomainCertificate{}).Where("uuid = ?", apex).Update("claim_until", time.Now().UTC().Add(-time.Second)).Error)
	mustDomain(t, f.db.Model(&waiting).Update("next_attempt", time.Now().UTC().Add(-time.Second)).Error)
	mustDomain(t, f.processCertificate(t.Context(), wildcard))
	if f.issued != 1 {
		t.Fatal("过期租约阻塞后续签发")
	}
}
