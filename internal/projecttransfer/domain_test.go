package projecttransfer

import (
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"

	"edo/internal/applifetime"
	"edo/internal/database"
	"edo/internal/model"
	"edo/internal/testutil"
)

func TestGatewayAndReminderReferencesRecheckedOnMove(t *testing.T) {
	db := testutil.NewDatabase(t)
	svc := New(db, nil)
	source, target := database.DefaultProjectID(database.DefaultDepartmentID), uuid.NewString()
	host := model.Host{ID: uuid.NewString(), ProjectID: source, Name: "网关"}
	cluster := model.KubernetesCluster{ID: uuid.NewString(), ProjectID: source, Name: "集群"}
	account := model.DNSProviderAccount{ID: uuid.NewString(), ProjectID: source, Name: "解析", PublicConfig: []byte("{}"), ConfiguredSecretFields: []byte("[]")}
	domain := model.DNSDomain{ID: uuid.NewString(), ProjectID: source, AccountID: account.ID, Name: "gateway.example.test"}
	channel := model.NotificationChannel{ID: uuid.NewString(), ProjectID: source, Name: "到期提醒"}
	repo := model.GitRepository{ID: uuid.NewString(), ProjectID: source, Name: "应用仓库"}
	app := model.Application{ID: uuid.NewString(), ProjectID: source, RepositoryID: repo.ID, Name: "短期应用"}
	for _, row := range []any{
		&model.Project{ID: target, DepartmentID: database.DefaultDepartmentID, Name: "目标", IsActive: true},
		&host, &cluster, &account, &domain, &channel, &repo, &app,
	} {
		if err := db.Create(row).Error; err != nil {
			t.Fatal(err)
		}
	}
	ctx := database.WithDepartmentScope(t.Context(), database.DepartmentScope{ProjectID: source, DepartmentID: database.DefaultDepartmentID, UserID: uuid.NewString()})
	input := Input{TargetProjectID: target, Resources: []Resource{
		{Kind: "dns_domain", ID: domain.ID}, {Kind: "dns_provider_account", ID: account.ID},
		{Kind: "host", ID: host.ID}, {Kind: "cluster", ID: cluster.ID}, {Kind: "notification_channel", ID: channel.ID},
	}, Authorize: func(*gorm.DB) error { return nil }, Audit: func(*gorm.DB, Plan) error { return nil }}
	before, err := svc.Preview(ctx, source, input)
	if err != nil || before.Confirmation == "" {
		t.Fatalf("准备迁移计划失败: %v %+v", err, before.Blockers)
	}
	// 同一部门内其他项目也可能使用这个解析区域管理证书。
	cert := model.DomainCertificate{ID: uuid.NewString(), ProjectID: target, DepartmentID: database.DefaultDepartmentID, DomainID: domain.ID, Name: domain.Name, NextAttempt: time.Now().UTC()}
	refs := []any{
		&cert,
		&model.CertificateTarget{ID: uuid.NewString(), ProjectID: source, CertificateID: uuid.NewString(), Kind: "host", HostID: host.ID},
		&model.CertificateTarget{ID: uuid.NewString(), ProjectID: source, CertificateID: uuid.NewString(), Kind: "kubernetes", ClusterID: cluster.ID},
	}
	for _, row := range refs {
		if err := db.Create(row).Error; err != nil {
			t.Fatal(err)
		}
	}
	input.Confirmation = before.Confirmation
	blocked, err := svc.Move(ctx, source, input)
	remaining := map[string]bool{domain.ID: true, host.ID: true, cluster.ID: true}
	for _, b := range blocked.Blockers {
		delete(remaining, b.ID)
	}
	if !errors.Is(err, ErrConflict) || len(remaining) != 0 {
		t.Fatalf("证书引用未阻止移动: %v %+v", err, remaining)
	}
	for _, row := range refs {
		if err := db.Delete(row).Error; err != nil {
			t.Fatal(err)
		}
	}
	// 确认后才产生的关联同样不能被移走，暂停自动申请仍保留网关。
	policy := model.DomainRegistrationPolicy{ID: uuid.NewString(), ProjectID: source, DepartmentID: database.DefaultDepartmentID, DomainID: domain.ID, HostID: host.ID, Gateway: "nginx"}
	expiry := time.Now().Add(24 * time.Hour)
	life := model.ApplicationLifetime{ID: uuid.NewString(), ProjectID: source, DepartmentID: database.DefaultDepartmentID, ApplicationID: app.ID, ChannelIDs: []string{channel.ID}, Term: "1d", ExpiresAt: &expiry}
	for _, row := range []any{&policy, &life} {
		if err := db.Create(row).Error; err != nil {
			t.Fatal(err)
		}
	}
	plan, err := svc.Move(ctx, source, input)
	if !errors.Is(err, ErrConflict) {
		t.Fatalf("新增引用未阻止移动: %v %+v", err, plan)
	}
	required := map[string]bool{host.ID: true, domain.ID: true, channel.ID: true}
	for _, b := range plan.Blockers {
		delete(required, b.ID)
	}
	if len(required) != 0 {
		t.Fatalf("未阻止移动: %v %+v", required, plan.Blockers)
	}
	if err := db.Delete(&app).Error; err != nil {
		t.Fatal(err)
	}
	input.Resources = []Resource{{Kind: "notification_channel", ID: channel.ID}}
	if after, err := svc.Preview(ctx, source, input); err != nil || after.Confirmation == "" {
		t.Fatalf("已删除应用的期限历史不应阻止渠道移动: %v %+v", err, after.Blockers)
	}
}

func TestApplicationHistoryHonorsBindingAndLifetime(t *testing.T) {
	db := testutil.NewDatabase(t)
	source, target := database.DefaultProjectID(database.DefaultDepartmentID), uuid.NewString()
	repo := model.GitRepository{ID: uuid.NewString(), ProjectID: source, Name: "仓库"}
	app := model.Application{ID: uuid.NewString(), ProjectID: source, RepositoryID: repo.ID, Name: "应用"}
	binding := model.ApplicationDomain{ID: uuid.NewString(), ProjectID: source, ApplicationID: app.ID, DomainID: uuid.NewString(), Name: "demo.example.test", NextAttempt: time.Now().UTC()}
	expiry := time.Now().Add(time.Hour)
	life := model.ApplicationLifetime{ID: uuid.NewString(), ProjectID: source, ApplicationID: app.ID, ChannelIDs: []string{}, Term: "1d", ExpiresAt: &expiry}
	for _, row := range []any{&repo, &app, &binding, &life} {
		if err := db.Create(row).Error; err != nil {
			t.Fatal(err)
		}
	}
	history := func(want int) Plan {
		p := Plan{SourceProjectID: source, TargetProjectID: target, TargetDepartmentID: uuid.NewString(), records: []rootRow{{Kind: "application", ID: app.ID}}}
		var blockers []string
		if err := buildHistory(db, &p, map[resourceKey]bool{{"application", app.ID}: false}, func(_ resourceKey, reason string) {
			blockers = append(blockers, reason)
		}); err != nil || len(blockers) != want {
			t.Fatalf("检查应用迁移失败: %v %+v", err, blockers)
		}
		return p
	}
	history(2)
	if err := db.Delete(&binding).Error; err != nil {
		t.Fatal(err)
	}
	history(1)
	if err := db.Model(&life).Updates(map[string]any{"term": applifetime.Permanent, "expires_at": nil}).Error; err != nil {
		t.Fatal(err)
	}
	if err := moveRows(db, history(0)); err != nil {
		t.Fatal(err)
	}
	var current model.ApplicationLifetime
	if err := db.Take(&current, "uuid = ?", life.ID).Error; err != nil || current.ProjectID != target || current.Term != applifetime.Permanent {
		t.Fatalf("长期记录未跟随原应用移动: %v %+v", err, current)
	}
}
