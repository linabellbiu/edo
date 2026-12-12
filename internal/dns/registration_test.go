package dnsmanager

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/libdns/libdns"

	"edo/internal/applifetime"
	"edo/internal/database"
	"edo/internal/dockerengine"
	"edo/internal/domainproxy"
	"edo/internal/model"
	"edo/internal/secret"
)

type domainFixture struct {
	*Controller
	ctx                      context.Context
	app                      model.Application
	host                     model.Host
	domain                   *model.DNSDomain
	policy                   PolicyInput
	dns                      *fakeDNSProvider
	applied, issued, removed int
	failApply, failRemove    bool
}

func mustDomain(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}
func newDomainFixture(t *testing.T, tls bool) *domainFixture {
	t.Helper()
	service, db, provider := newDNSTestService(t)
	ctx := database.WithDepartmentScope(t.Context(), database.DepartmentScope{DepartmentID: database.DefaultDepartmentID, ProjectID: database.GlobalDefaultProjectID(), UserID: "admin"})
	account, err := service.CreateProviderAccount(ctx, "admin", ProviderAccountInput{Name: "test", Provider: "test", Config: map[string]string{"token": "fixture"}})
	mustDomain(t, err)
	domain, err := service.CreateDomain(ctx, "admin", DomainInput{AccountID: account.ID, Name: "example.com"})
	mustDomain(t, err)
	f := &domainFixture{Controller: NewController(service), ctx: ctx, domain: domain, dns: provider}
	f.app = model.Application{ID: uuid.NewString(), Name: "Demo App", ProjectID: domain.ProjectID, DepartmentID: domain.DepartmentID, IsActive: true}
	f.host = model.Host{ID: uuid.NewString(), ProjectID: domain.ProjectID, DepartmentID: domain.DepartmentID, Name: "test", Mode: model.HostModeSSH, SSHHostKeyFingerprint: "fingerprint", Address: "192.0.2.20", IsActive: true}
	f.app.RepositoryID = uuid.NewString()
	mustDomain(t, db.WithContext(ctx).Create(&model.GitRepository{ID: f.app.RepositoryID, Name: "demo", CreatedBy: "admin"}).Error)
	mustDomain(t, db.Create(&f.app).Error)
	mustDomain(t, db.Create(&f.host).Error)
	f.policy = PolicyInput{Enabled: true, Subdomain: "demo", RecordType: "A", RecordValue: "192.0.2.1", Gateway: "apisix", AdminURL: "https://gateway.example.com", AdminKey: "fixture-admin-key"}
	mustDomain(t, service.SavePolicy(ctx, domain.ID, f.policy))
	if tls {
		// 模拟升级前已保存的按站点签发策略，继续覆盖原有续期和释放流程。
		var p model.DomainRegistrationPolicy
		mustDomain(t, db.Where("domain_id = ?", domain.ID).Take(&p).Error)
		p.TLS, p.Email = true, "test@example.com"
		p.AccountCipher, err = service.secrets.Encrypt("fixture-account", []byte("acme:"+p.ID))
		mustDomain(t, err)
		mustDomain(t, db.Save(&p).Error)
	}
	f.policy.Version = 1
	f.issue = func(_ context.Context, _ domainproxy.Config, name, zone string, _ domainproxy.RecordProvider, account string) (*domainproxy.Certificate, error) {
		if name != "app.demo.example.com" || zone != "example.com." || account == "" {
			t.Fatal("证书目标或账户无效")
		}
		f.issued++
		return &domainproxy.Certificate{CertPEM: "fixture-cert", KeyPEM: "fixture-secret", ExpiresAt: time.Now().UTC().Add(90 * 24 * time.Hour)}, nil
	}
	f.apply = func(_ context.Context, c domainproxy.Config, site domainproxy.Site, cert *domainproxy.Certificate, _ *model.Host, _ *secret.Manager) error {
		if site.Upstream != "http://192.0.2.20:8080" || c.AdminKey != "fixture-admin-key" || c.TLS != (cert != nil) {
			t.Fatalf("网关参数失配 %s", site.Upstream)
		}
		f.applied++
		if f.failApply {
			return errors.New("模拟网关不可用")
		}
		return nil
	}
	f.remove = func(context.Context, domainproxy.Config, domainproxy.Site, *model.Host, *secret.Manager) error {
		f.removed++
		if f.failRemove {
			return errors.New("模拟网关不可用")
		}
		return nil
	}
	return f
}

func (f *domainFixture) deploy(t *testing.T, kind model.DeploymentPlanKind, ports ...int) model.DeploymentRecord {
	t.Helper()
	r := model.DeploymentRecord{ID: uuid.NewString(), ProjectID: f.app.ProjectID, DepartmentID: f.app.DepartmentID, ApplicationID: f.app.ID, HostID: f.host.ID, TargetID: "target", DeploymentPlanID: "plan", PipelineRunID: uuid.NewString(), DeploymentPlanKind: kind, ContainerName: "web", Status: model.DeploymentSucceeded}
	for _, p := range ports {
		r.DockerConfig.PortMappings = append(r.DockerConfig.PortMappings, model.DockerPortMapping{HostPort: p, ContainerPort: 80, Protocol: "tcp"})
	}
	mustDomain(t, f.db.Create(&r).Error)
	return r
}
func (f *domainFixture) register(t *testing.T) model.ApplicationDomain {
	t.Helper()
	// 模拟升级前已提交的应用级申请，确保没有流水线信息时原绑定仍可收敛。
	view, err := f.Workspace(f.ctx, f.app.ProjectID, f.app.ID)
	mustDomain(t, err)
	if len(view.Domains) != 1 {
		t.Fatalf("未找到开放注册的区域：%+v", view.Domains)
	}
	name := "app." + view.Domains[0].Name
	scheme := "http://"
	if view.Domains[0].TLS {
		scheme = "https://"
	}
	b := model.ApplicationDomain{ID: uuid.NewString(), ProjectID: f.app.ProjectID, DepartmentID: f.app.DepartmentID, ApplicationID: f.app.ID, DomainID: f.domain.ID, Name: name, URL: scheme + name, Status: "pending", NextAttempt: time.Now().UTC()}
	mustDomain(t, f.db.Create(&b).Error)
	return b
}
func (f *domainFixture) binding(t *testing.T) model.ApplicationDomain {
	t.Helper()
	var b model.ApplicationDomain
	mustDomain(t, f.db.Where("application_id = ?", f.app.ID).Find(&b).Error)
	return b
}
func (f *domainFixture) run(t *testing.T, b model.ApplicationDomain) error {
	t.Helper()
	mustDomain(t, f.db.Model(&b).Update("next_attempt", time.Now().UTC().Add(-time.Second)).Error)
	return f.process(t.Context(), b.ID)
}
func (f *domainFixture) change(t *testing.T, b model.ApplicationDomain, release bool) {
	t.Helper()
	mustDomain(t, f.ChangeBinding(f.ctx, f.app.ProjectID, f.app.ID, b.ID, "", release))
}

func TestPowerDNSOwnershipTXT(t *testing.T) {
	const zone = "example.com"
	marker := libdns.TXT{Name: "_edo.app", Text: "edo-verification=" + uuid.NewString(), TTL: 5 * time.Minute}
	quoted := `"` + marker.Text + `"`
	provider := &fakeDNSProvider{}
	m := managedRecords{provider: provider, domain: &model.DNSDomain{Name: zone, Account: model.DNSProviderAccount{Provider: model.DNSProviderPowerDNS}}, marker: marker, address: libdns.RR{Name: "app"}}
	for _, tc := range []struct {
		data, kind string
		ok         bool
	}{
		{marker.Text, "TXT", true}, {quoted, "TXT", true},
		{quoted, "CNAME", false}, {quoted + `"`, "TXT", false},
		{`"` + quoted + `"`, "TXT", false}, {quoted + " ", "TXT", false},
		{"edo-verification=" + uuid.NewString(), "TXT", false},
	} {
		record := libdns.RR{Name: marker.Name, Type: tc.kind, Data: tc.data, TTL: marker.TTL}
		provider.records = []libdns.Record{record}
		pair, err := m.read(t.Context())
		if tc.ok {
			if err != nil || pair.marker == nil || !sameRR(pair.marker.RR(), record) {
				t.Fatalf("未保留厂商原始记录 %q: %v", tc.data, err)
			}
		} else if !errors.Is(err, ErrChanged) {
			t.Fatalf("误认领记录 %q: %v", tc.data, err)
		}
	}
	provider.records = []libdns.Record{marker, libdns.TXT{Name: marker.Name, Text: quoted}}
	if _, err := m.read(t.Context()); !errors.Is(err, ErrChanged) {
		t.Fatal("重复标记应阻止回收")
	}
}

func TestDomainRegistrationRenewAndRelease(t *testing.T) {
	f := newDomainFixture(t, true)
	b := f.register(t)
	mustDomain(t, f.run(t, b))
	if f.binding(t).Status != "pending" || f.applied != 0 || len(f.dns.records) != 0 {
		t.Fatal("未部署就已发布域名")
	}
	f.deploy(t, model.DeploymentPlanDocker, 8080)
	f.failApply = true
	if err := f.run(t, b); !errors.Is(err, ErrRouting) || len(f.dns.records) != 1 {
		t.Fatalf("网关失败不应发布 A 记录 %v", err)
	}
	f.failApply = false
	f.change(t, b, false)
	mustDomain(t, f.run(t, b))
	b = f.binding(t)
	if f.issued != 1 || len(f.dns.records) != 2 || b.Status != "active" || b.CertificateCipher == "" || strings.Contains(b.CertificateCipher, "fixture-secret") || b.URL != "https://app.demo.example.com" {
		t.Fatalf("证书未复用或未发布 %d %d %s", f.issued, len(f.dns.records), b.Status)
	}
	view, err := f.Policy(f.ctx, f.domain.ID, nil)
	mustDomain(t, err)
	data, err := json.Marshal(view)
	mustDomain(t, err)
	if !view.Policy.HasAdminKey || strings.Contains(string(data), "fixture-") || strings.Contains(string(data), b.CertificateCipher) {
		t.Fatal("响应泄露网关或证书配置")
	}
	list, err := f.Summaries(f.ctx, []model.Application{f.app})
	mustDomain(t, err)
	if len(list[f.app.ID].Bindings) != 1 || list[f.app.ID].Bindings[0].ID != b.ID {
		t.Fatal("应用未返回域名")
	}
	records, err := f.ListRecords(f.ctx, f.domain.ID)
	mustDomain(t, err)
	for _, record := range records {
		if !record.ReadOnly || !errors.Is(f.DeleteRecord(f.ctx, f.domain.ID, record.ID), ErrProtected) {
			t.Fatal("手工删除未受保护")
		}
	}
	if _, err = f.CreateRecord(f.ctx, f.domain.ID, RecordInput{Name: "app.demo", Type: "AAAA", Value: "2001:db8::1", TTL: 300}); !errors.Is(err, ErrProtected) {
		t.Fatal(err)
	}
	if err = f.SavePolicy(f.ctx, f.domain.ID, PolicyInput{Enabled: false, Version: 1}); err != nil {
		t.Fatal(err)
	}
	if disabled, err := f.Workspace(f.ctx, f.app.ProjectID, f.app.ID); err != nil || len(disabled.Domains) != 0 {
		t.Fatal("关闭后仍可申请")
	}
	if !errors.Is(f.DeleteDomain(f.ctx, f.domain.ID), ErrInUse) || !errors.Is(f.SetProviderAccountActive(f.ctx, f.domain.AccountID, false), ErrInUse) {
		t.Fatal("有绑定时允许破坏厂商配置")
	}
	mustDomain(t, f.db.Model(&b).Update("renew_at", time.Now().UTC().Add(-time.Hour)).Error)
	mustDomain(t, f.run(t, b))
	if f.issued != 2 || len(f.dns.records) != 2 || f.removed != 0 {
		t.Fatal("关闭自动注册不应影响存量续签")
	}
	f.change(t, b, true)
	f.failRemove = true
	if err := f.run(t, b); !errors.Is(err, ErrRouting) || len(f.dns.records) != 0 || f.binding(t).Status != "releasing" {
		t.Fatalf("释放途中应保留重试状态 %v", err)
	}
	f.failRemove = false
	mustDomain(t, f.run(t, b))
	if f.binding(t).ID != "" || f.removed != 2 {
		t.Fatal("重试回收失败")
	}
	_, err = f.FindProviderAccount(f.ctx, f.domain.AccountID)
	mustDomain(t, err)
	mustDomain(t, f.DeleteDomain(f.ctx, f.domain.ID))
}
func TestReleaseDuringRegistrationCannotPublish(t *testing.T) {
	f := newDomainFixture(t, false)
	f.deploy(t, model.DeploymentPlanDocker, 8080)
	b := f.register(t)
	f.apply = func(context.Context, domainproxy.Config, domainproxy.Site, *domainproxy.Certificate, *model.Host, *secret.Manager) error {
		f.change(t, b, true)
		return nil
	}
	if err := f.run(t, b); !errors.Is(err, ErrVersion) {
		t.Fatalf("释放后不应继续发布 %v", err)
	}
	if current := f.binding(t); current.Status != "releasing" || current.Claim != "" || len(f.dns.records) != 1 {
		t.Fatal("释放状态或标记丢失")
	}
	mustDomain(t, f.run(t, b))
	if f.binding(t).ID != "" || len(f.dns.records) != 0 || f.removed != 1 {
		t.Fatal("残留网关资源或标记")
	}
}
func TestDomainOwnershipAndExpiry(t *testing.T) {
	f := newDomainFixture(t, false)
	f.deploy(t, model.DeploymentPlanDocker, 8080)
	b := f.register(t)
	f.dns.records = []libdns.Record{libdns.RR{Name: "app.demo", Type: "A", Data: "192.0.2.1", TTL: 5 * time.Minute}}
	if err := f.run(t, b); !errors.Is(err, ErrChanged) || f.applied != 0 {
		t.Fatal("不应接管同名记录")
	}
	f.change(t, b, true)
	mustDomain(t, f.run(t, b))
	if len(f.dns.records) != 1 {
		t.Fatal("误删手动记录")
	}
	f.dns.records = nil
	b = f.register(t)
	mustDomain(t, f.run(t, b))
	now := time.Now().UTC().Add(-time.Minute)
	lifetime := model.ApplicationLifetime{ID: uuid.NewString(), ProjectID: f.app.ProjectID, DepartmentID: f.app.DepartmentID, ApplicationID: f.app.ID, ExpiresAt: &now, Term: "1d", ChannelIDs: []string{"test"}}
	mustDomain(t, f.db.Create(&lifetime).Error)
	mustDomain(t, applifetime.NewService(f.db, nil).Sweep(t.Context()))
	if f.binding(t).Status != "releasing" {
		t.Fatal("应用到期未联动")
	}
	mustDomain(t, f.run(t, b))
	if f.binding(t).ID != "" || len(f.dns.records) != 0 {
		t.Fatal("到期未清理域名")
	}
}

type portSnapshot struct{ ready bool }

func (p *portSnapshot) CachedDomainPorts(context.Context, *model.DeploymentRecord) ([]dockerengine.ComposeServiceState, bool) {
	return []dockerengine.ComposeServiceState{{Name: "web", Containers: []dockerengine.ComposeContainerState{{Running: true, Ports: []dockerengine.ComposeContainerPort{{HostPort: "8080", HostIP: "0.0.0.0", ContainerPort: "80/tcp"}, {HostPort: "5000", HostIP: "127.0.0.1", ContainerPort: "5000/tcp"}, {HostPort: "53", HostIP: "::", ContainerPort: "53/udp"}}}}}}, p.ready
}
func TestStackTargetReleaseAndSnapshotGap(t *testing.T) {
	f := newDomainFixture(t, false)
	snapshot := &portSnapshot{true}
	f.ConfigureRuntimePorts(snapshot)
	r := f.deploy(t, model.DeploymentPlanComposeStack)
	b := f.register(t)
	mustDomain(t, f.run(t, b))
	snapshot.ready = false
	mustDomain(t, f.run(t, b))
	if f.binding(t).Status != "active" || f.applied != 1 {
		t.Fatal("快照缺失不应更改域名")
	}
	mustDomain(t, f.db.Model(&r).Update("runtime_deleted_at", time.Now()).Error)
	mustDomain(t, f.run(t, b))
	if f.binding(t).Status != "releasing" {
		t.Fatal("实例释放未触发域名回收")
	}
}
func TestDomainSelectOnlyPublishedAppPorts(t *testing.T) {
	f := newDomainFixture(t, false)
	b := f.register(t)
	f.deploy(t, model.DeploymentPlanDocker, 8080, 9000)
	if err := f.run(t, b); !errors.Is(err, ErrTarget) {
		t.Fatal("多端口不得自动选择")
	}
	if err := f.ChangeBinding(f.ctx, f.app.ProjectID, f.app.ID, b.ID, "unknown", false); !errors.Is(err, ErrTarget) {
		t.Fatal("未知端口未拒绝")
	}
	view, err := f.Workspace(f.ctx, f.app.ProjectID, f.app.ID)
	mustDomain(t, err)
	if len(view.Targets) != 2 || len(view.Domains) != 1 {
		t.Fatal("未返回当前可选端口和域名")
	}
	mustDomain(t, f.ChangeBinding(f.ctx, f.app.ProjectID, f.app.ID, b.ID, view.Targets[0].ID, false))
	mustDomain(t, f.run(t, b))
	if f.binding(t).Status != "active" {
		t.Fatal("补选端口后未自动发布")
	}
}

// 模拟厂商已落盘但调用方未收到响应，下一轮必须核对标记与指纹，不能重复添加。
type timeoutAfterAppend struct {
	*fakeDNSProvider
	failType string
}

func (p *timeoutAfterAppend) AppendRecords(ctx context.Context, zone string, items []libdns.Record) ([]libdns.Record, error) {
	created, err := p.fakeDNSProvider.AppendRecords(ctx, zone, items)
	if len(items) == 1 && items[0].RR().Type == p.failType {
		p.failType = ""
		return nil, context.DeadlineExceeded
	}
	return created, err
}
func TestDomainRecoveryAfterUnknownWrite(t *testing.T) {
	for _, recordType := range []string{"A", "TXT"} {
		t.Run(recordType, func(t *testing.T) {
			f := newDomainFixture(t, false)
			f.deploy(t, model.DeploymentPlanDocker, 8080)
			provider := &timeoutAfterAppend{f.dns, recordType}
			f.registry.factories["test"] = func(map[string]string) RecordProvider { return provider }
			b := f.register(t)
			if err := f.run(t, b); !errors.Is(err, ErrProviderRequest) {
				t.Fatalf("未记录超时 %v", err)
			}
			if recordType == "A" {
				mustDomain(t, f.run(t, b))
				if f.binding(t).Status != "active" || len(f.dns.records) != 2 {
					t.Fatal("重试未核对已写记录")
				}
			}
			f.change(t, b, true)
			mustDomain(t, f.run(t, b))
			if f.binding(t).ID != "" || len(f.dns.records) != 0 {
				t.Fatal("写入结果未知时残留记录")
			}
		})
	}
}

func TestDomainLocalAndComposePortForms(t *testing.T) {
	r := model.DeploymentRecord{DeploymentPlanKind: model.DeploymentPlanCompose, ComposeService: "web", ComposeYAML: "services:\n  db:\n    ports: ['5432:5432']\n  web:\n    ports:\n      - '8080:80'\n      - target: 81\n        published: '8081'\n      - target: 82\n        published: 8082\n"}
	ports := publishedPorts(r)
	if len(ports) != 3 || ports[0].published != 8080 || ports[1].published != 8081 || ports[2].published != 8082 {
		t.Fatalf("Compose 端口解析错误 %v", ports)
	}
	local := []target{{Option: Option{ID: "web"}, local: true, port: 8080}}
	if _, ok := selectTarget(local, "", model.DomainRegistrationPolicy{}); ok {
		t.Fatal("未配置网关可达的本地主机仍允许发布")
	}
	got, ok := selectTarget(local, "", model.DomainRegistrationPolicy{LocalUpstreamHost: "2001:db8::1"})
	if !ok || got.upstream != "http://[2001:db8::1]:8080" {
		t.Fatal("本机上游未使用管理员的配置")
	}
}
