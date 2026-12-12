package database

import (
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"

	"edo/internal/model"
)

// 固定 094 的关键列和唯一索引，避免当前模型预先创建工作流字段掩盖升级错误。
type applicationDomain094 struct {
	RowID                uint64 `gorm:"column:id;primaryKey;autoIncrement"`
	ID                   string `gorm:"column:uuid;type:varchar(36);not null;uniqueIndex"`
	ProjectID            string `gorm:"size:36;not null;index"`
	DepartmentID         string `gorm:"size:36;not null;index"`
	ApplicationID        string `gorm:"size:36;not null;uniqueIndex"`
	DomainID             string `gorm:"size:36;not null;index"`
	Name                 string `gorm:"size:253;not null;uniqueIndex"`
	TargetID             string `gorm:"size:96"`
	Upstream             string `gorm:"type:text"`
	Status               string `gorm:"size:24;index"`
	SourcePlanID         string `gorm:"size:36"`
	SourceTargetID       string `gorm:"size:36"`
	DNSPhase             string `gorm:"size:16"`
	RecordID             string `gorm:"size:64"`
	MarkerID             string `gorm:"size:64"`
	GatewayStarted       bool
	CertificateCipher    string `gorm:"type:text"`
	CertificateExpiresAt *time.Time
	CreatedAt            time.Time
	UpdatedAt            time.Time
}

func (applicationDomain094) TableName() string { return "application_domains" }

type domainRegistrationPolicy094 struct {
	RowID         uint64 `gorm:"column:id;primaryKey;autoIncrement"`
	ID            string `gorm:"column:uuid;type:varchar(36);not null;uniqueIndex"`
	ProjectID     string `gorm:"size:36;not null;uniqueIndex:ux_registration_project_zone,priority:1"`
	DepartmentID  string `gorm:"size:36;not null;index"`
	DomainID      string `gorm:"size:36;not null;uniqueIndex:ux_registration_project_zone,priority:2;index"`
	Subdomain     string `gorm:"size:63"`
	AdminCipher   string `gorm:"type:text"`
	AccountCipher string `gorm:"type:text"`
	Enabled       bool
	TLS           bool
	Version       uint64
	CreatedAt     time.Time
	UpdatedAt     time.Time
}

func (domainRegistrationPolicy094) TableName() string { return "domain_registration_policies" }

func TestDomainCertificateMigration095(t *testing.T) {
	db := identityTestDatabase(t)
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(db.AutoMigrate(&applicationDomain094{}, &domainRegistrationPolicy094{}, &model.DeploymentRecord{}))
	const old = "idx_application_domains_application_id"
	if !db.Migrator().HasIndex(&applicationDomain094{}, old) || db.Migrator().HasColumn(&applicationDomain094{}, "workflow_id") {
		t.Fatal("旧表夹具未复现应用单列唯一约束")
	}
	then := time.Now().UTC().Truncate(time.Second)
	expiry := then.Add(30 * 24 * time.Hour)
	project, department := uuid.NewString(), uuid.NewString()
	policies := []domainRegistrationPolicy094{}
	for i, prefix := range []string{"", "", "preview", "*"} {
		p := domainRegistrationPolicy094{
			ID: uuid.NewString(), DomainID: uuid.NewString(), ProjectID: project, DepartmentID: department, Subdomain: prefix,
			AccountCipher: "account-cipher", AdminCipher: "admin-cipher", TLS: true, Enabled: i != 1, Version: 9, CreatedAt: then, UpdatedAt: then,
		}
		must(db.Create(&p).Error)
		if i == 1 {
			must(db.Model(&p).UpdateColumn("subdomain", nil).Error)
		}
		policies = append(policies, p)
	}
	deployment := model.DeploymentRecord{
		ID: uuid.NewString(), ApplicationID: uuid.NewString(), ProjectID: project, DepartmentID: department,
		DeploymentPlanID: uuid.NewString(), TargetID: uuid.NewString(), EnvironmentID: uuid.NewString(), HostID: uuid.NewString(),
		PipelineRunID: uuid.NewString(), WorkflowNodeID: "deploy", Platform: model.DeploymentDocker, Status: model.DeploymentSucceeded,
		CreatedAt: then, UpdatedAt: then,
	}
	must(db.Create(&deployment).Error)
	binding := applicationDomain094{
		ID: uuid.NewString(), ProjectID: project, DepartmentID: department, ApplicationID: deployment.ApplicationID,
		DomainID: policies[0].DomainID, Name: "legacy.example.test", TargetID: "legacy-target", Upstream: "http://app:8080", Status: "active",
		SourcePlanID: deployment.DeploymentPlanID, SourceTargetID: deployment.TargetID, GatewayStarted: true,
		DNSPhase: "active", RecordID: "address-record", MarkerID: "owner-record", CertificateCipher: "cert-cipher", CertificateExpiresAt: &expiry,
		CreatedAt: then, UpdatedAt: then,
	}
	must(db.Create(&binding).Error)
	var upgrade func(*gorm.DB) error
	for _, step := range migrations {
		if step.version == "202612130095" {
			upgrade = step.up
			break
		}
	}
	if upgrade == nil {
		t.Fatal("未登记证书同步迁移")
	}
	for range 2 {
		must(db.Transaction(upgrade))
	}
	if db.Migrator().HasIndex(&model.ApplicationDomain{}, old) || !db.Migrator().HasIndex(&model.ApplicationDomain{}, "ux_workflow_domain_task") {
		t.Fatal("未完成工作流任务唯一索引切换")
	}
	for _, table := range []any{&model.DomainCertificate{}, &model.CertificateTarget{}} {
		var count int64
		must(db.Model(table).Count(&count).Error)
		if count != 0 {
			t.Fatal("不应为旧域名推断独立证书或同步目标")
		}
	}
	for i, policy := range policies {
		var got model.DomainRegistrationPolicy
		must(db.Take(&got, "uuid = ?", policy.ID).Error)
		want := policy.Subdomain
		if want == "" {
			want = "*"
		}
		if got.RowID != policy.RowID || got.Subdomain != want || got.DomainID != policy.DomainID || got.ProjectID != project || got.DepartmentID != department ||
			got.Enabled != policy.Enabled || !got.TLS || got.AccountCipher != policy.AccountCipher || got.AdminCipher != policy.AdminCipher || got.Version != policy.Version ||
			got.CertificateID != "" || got.ManagedBy != "" || !got.UpdatedAt.Equal(then) {
			t.Fatalf("第 %d 个策略前缀或身份、凭据及授权发生变化", i)
		}
	}
	var got model.ApplicationDomain
	must(db.Take(&got, "uuid = ?", binding.ID).Error)
	if got.RowID != binding.RowID || got.Name != binding.Name || got.DomainID != binding.DomainID || got.ApplicationID != deployment.ApplicationID ||
		got.ProjectID != project || got.DepartmentID != department || got.TargetID != binding.TargetID || got.Upstream != binding.Upstream ||
		got.SourcePlanID != deployment.DeploymentPlanID || got.SourceTargetID != deployment.TargetID || got.Status != binding.Status || !got.GatewayStarted ||
		got.DNSPhase != binding.DNSPhase || got.RecordID != binding.RecordID || got.MarkerID != binding.MarkerID || got.CertificateCipher != binding.CertificateCipher ||
		got.CertificateExpiresAt == nil || !got.CertificateExpiresAt.Equal(expiry) || !got.UpdatedAt.Equal(then) {
		t.Fatal("升级改变了旧应用绑定、部署来源或解析及证书记录")
	}
	if got.WorkflowID != "" || got.NodeID != "" || got.PipelineRunID != "" || got.DeployNodeID != "" || got.DeploymentID != "" || got.SourceEnvironmentID != "" {
		t.Fatal("旧绑定不能凭同应用的部署记录推断工作流任务或环境")
	}
	var deployed model.DeploymentRecord
	must(db.Take(&deployed, "uuid = ?", deployment.ID).Error)
	if deployed.RowID != deployment.RowID || deployed.ApplicationID != deployment.ApplicationID || deployed.Status != deployment.Status || deployed.TargetID != deployment.TargetID ||
		deployed.EnvironmentID != deployment.EnvironmentID || deployed.WorkflowNodeID != deployment.WorkflowNodeID || deployed.PipelineRunID != deployment.PipelineRunID ||
		deployed.RuntimeDeletedAt != nil || !deployed.UpdatedAt.Equal(then) {
		t.Fatal("迁移不应改变实际部署")
	}
	add := func(workflow, node, name string, want error) {
		t.Helper()
		row := model.ApplicationDomain{ID: uuid.NewString(), ApplicationID: deployment.ApplicationID, ProjectID: project, DepartmentID: department, DomainID: binding.DomainID, WorkflowID: workflow, NodeID: node, Name: name, NextAttempt: then}
		if err := db.Create(&row).Error; !errors.Is(err, want) {
			t.Fatalf("工作流和任务唯一约束错误 %s/%s: %v", workflow, node, err)
		}
	}
	one, two := uuid.NewString(), uuid.NewString()
	add("", "", "duplicate.example.test", gorm.ErrDuplicatedKey)
	add(one, "api", "first.example.test", nil)
	add(one, "web", "second.example.test", nil)
	add(two, "api", "third.example.test", nil)
	add(one, "api", "duplicate.example.test", gorm.ErrDuplicatedKey)
	add(two, "web", binding.Name, gorm.ErrDuplicatedKey)
}
