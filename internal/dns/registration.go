package dnsmanager

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"net/netip"
	"strings"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"edo/internal/access"
	"edo/internal/applifetime"
	"edo/internal/database"
	"edo/internal/domainproxy"
	"edo/internal/model"
)

var (
	ErrPolicy       = errors.New("请检查网关、解析目标和证书配置")
	ErrTerms        = errors.New("请确认签发机构的服务条款")
	ErrInUse        = errors.New("自动注册仍在使用此配置，请先关闭注册并释放关联域名")
	ErrVersion      = errors.New("域名配置已变化，请刷新后重试")
	ErrUnavailable  = errors.New("当前域名未开放自动注册")
	ErrBinding      = errors.New("应用域名已存在或名称已被占用")
	ErrLabel        = errors.New("请输入有效的子域名标签")
	ErrLocalAddress = errors.New("请管理员在自动注册中填写网关可访问的本地主机地址")
	ErrTarget       = errors.New("请选择此应用已发布的端口")
	ErrInactive     = errors.New("应用已停用或不可用")
	ErrProtected    = errors.New("此记录由应用或证书管理，请先解除关联")
	ErrChanged      = errors.New("解析记录已变化，请管理员核对归属")
	ErrGatewayHost  = errors.New("网关主机已变更或不可用，请管理员核对")
	ErrRenew        = errors.New("证书申请或续期失败，请检查 DNS 验证和签发机构")
	ErrRouting      = errors.New("网关配置失败，请检查连接、权限及域名冲突")
)

func RegistrationError(err error) string {
	for _, e := range []error{domainproxy.ErrChallengeCleanup, domainproxy.ErrChallenge,
		ErrCertificate, ErrCertificateInUse, ErrCertificateExists, ErrCertificateBusy, ErrCertificatePermission, ErrCertificateScope, ErrCertificatePending,
		domainproxy.ErrSyncTarget, domainproxy.ErrSyncCertificate, domainproxy.ErrSyncConflict, domainproxy.ErrSyncPermission, domainproxy.ErrSyncReload, domainproxy.ErrSyncFailed,
		ErrPolicy, ErrTerms, ErrInUse, ErrVersion, ErrUnavailable, ErrBinding, ErrLabel, ErrLocalAddress, ErrTarget, ErrInactive, ErrProtected, ErrChanged, ErrGatewayHost, ErrRenew, ErrRouting, ErrDomainDisabled, ErrDomainNotFound, ErrProviderAccountOff, ErrTokenRebindRequired, ErrRecordExists} {
		if errors.Is(err, e) {
			return e.Error()
		}
	}
	return applifetime.PublicError(err)
}

type PolicyInput struct {
	Actor             *model.User `json:"-"`
	Enabled           bool        `json:"enabled"`
	Gateway           string      `json:"gateway"`
	HostID            string      `json:"host_id"`
	LocalUpstreamHost string      `json:"local_upstream_host"`
	ConfigDir         string      `json:"config_dir"`
	AdminURL          string      `json:"admin_url"`
	AdminKey          string      `json:"admin_key"`
	Subdomain         string      `json:"subdomain"`
	RecordType        string      `json:"record_type"`
	RecordValue       string      `json:"record_value"`
	CertificateID     string      `json:"certificate_id"`
	TLS               bool        `json:"tls"`
	Email             string      `json:"email"`
	DirectoryURL      string      `json:"directory_url"`
	AcceptTerms       bool        `json:"accept_terms"`
	Version           uint64      `json:"version"`
}
type Option struct {
	ID   string `json:"id" gorm:"column:uuid"`
	Name string `json:"name"`
}
type DomainOption struct {
	Option
	Gateway string `json:"gateway"`
	TLS     bool   `json:"tls"`
}
type PolicyView struct {
	Certificates []model.DomainCertificate      `json:"certificates"`
	Policy       model.DomainRegistrationPolicy `json:"policy"`
	Hosts        []Option                       `json:"hosts"`
	Bindings     []model.ApplicationDomain      `json:"bindings"`
}

func (s *Service) Policy(ctx context.Context, id string, user *model.User) (PolicyView, error) {
	v := PolicyView{Hosts: []Option{}, Bindings: []model.ApplicationDomain{}}
	d, err := s.FindDomain(ctx, id)
	if err != nil {
		return v, err
	}
	scope, ok := database.DepartmentScopeFromContext(ctx)
	if !ok || scope.ProjectID == "" || scope.DepartmentID != d.DepartmentID {
		return v, ErrUnavailable
	}
	db := s.db.WithContext(ctx)
	if err := db.Where("domain_id = ? AND project_id = ?", id, scope.ProjectID).Find(&v.Policy).Error; err != nil {
		return v, err
	}
	if v.Policy.ID == "" {
		v.Policy.Subdomain = "*"
		v.Policy.Gateway = "nginx"
		v.Policy.ConfigDir = "/etc/nginx/conf.d"
		v.Policy.RecordType = "A"
	}
	v.Policy.HasAdminKey = v.Policy.AdminCipher != ""
	if user != nil && s.access != nil {
		visible, err := s.access.HasPermission(ctx, user, access.PermissionClusterRead)
		if err != nil {
			return v, err
		}
		if visible {
			if err := db.Model(&model.Host{}).Select("uuid", "name").Where("project_id = ? AND department_id = ? AND mode = ? AND is_active = ?", scope.ProjectID, scope.DepartmentID, model.HostModeSSH, true).Order("name").Find(&v.Hosts).Error; err != nil {
				return v, err
			}
		}
	}
	v.Certificates, err = certificateRows(db, scope.ProjectID, id, false)
	if err != nil {
		return v, err
	}
	err = db.Where("domain_id = ? AND project_id = ?", id, scope.ProjectID).Order("name").Find(&v.Bindings).Error
	return v, err
}

func (s *Service) checkPolicyHost(ctx context.Context, user *model.User) error {
	return s.targetAccess(ctx, user, "nginx")
}
func hostIdentity(h model.Host) string {
	return fmt.Sprintf("%x", sha256.Sum256(fmt.Appendf(nil, "%s/%s/%d/%s/%s", h.ID, h.Address, h.SSHPort, h.SSHUsername, h.SSHHostKeyFingerprint)))
}
func gatewayHost(db *gorm.DB, p *model.DomainRegistrationPolicy) (*model.Host, error) {
	if p.Gateway != "nginx" {
		return nil, nil
	}
	var h model.Host
	if err := db.Where("uuid = ? AND project_id = ? AND mode = ? AND is_active = ?", p.HostID, p.ProjectID, model.HostModeSSH, true).Take(&h).Error; err != nil {
		return nil, errors.Join(ErrGatewayHost, err)
	}
	if h.DepartmentID != p.DepartmentID || h.SSHHostKeyFingerprint == "" || (p.HostIdentity != "" && hostIdentity(h) != p.HostIdentity) {
		return nil, ErrGatewayHost
	}
	return &h, nil
}
func (s *Service) proxyConfig(p model.DomainRegistrationPolicy) (domainproxy.Config, error) {
	c := domainproxy.Config{Kind: p.Gateway, IPv6: p.RecordType == "AAAA", HostID: p.HostID, ConfigDir: p.ConfigDir, AdminURL: p.AdminURL, TLS: p.TLS, Email: p.Email, DirectoryURL: p.DirectoryURL}
	if p.AdminCipher != "" {
		key, err := s.secrets.Decrypt(p.AdminCipher, []byte("gateway:"+p.ID+":"+p.AdminURL))
		if err != nil {
			return c, err
		}
		c.AdminKey = key
	}
	return c, domainproxy.Validate(c)
}
func validLabel(v string) bool { return !strings.Contains(v, ".") && validDomainName(v+".test") }
func policyName(d model.DNSDomain, p model.DomainRegistrationPolicy) string {
	if p.Subdomain != "" && p.Subdomain != "*" {
		return p.Subdomain + "." + d.Name
	}
	return d.Name
}
func (s *Service) SavePolicy(ctx context.Context, id string, in PolicyInput) error {
	return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var d model.DNSDomain
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Preload("Account").Where("uuid = ?", id).Take(&d).Error; err != nil {
			return errors.Join(ErrDomainNotFound, err)
		}
		scope, ok := database.DepartmentScopeFromContext(ctx)
		if !ok || scope.ProjectID == "" || scope.DepartmentID != d.DepartmentID {
			return ErrUnavailable
		}
		var old model.DomainRegistrationPolicy
		if err := tx.Where("domain_id = ? AND project_id = ?", id, scope.ProjectID).Find(&old).Error; err != nil {
			return err
		}
		if old.Version != in.Version {
			return ErrVersion
		}
		if old.ID != "" && !in.Enabled && old.Enabled {
			// 即使网关已失联，也允许暂停新申请。不可在关闭开关时意外覆盖旧配置。
			return tx.Model(&old).Updates(map[string]any{"enabled": false, "version": old.Version + 1}).Error
		}
		if !d.IsActive || !d.Account.IsActive || d.DepartmentID != d.Account.DepartmentID {
			return ErrUnavailable
		}
		if old.TLS && old.CertificateID == "" && old.ID != "" && in.Gateway == "" && in.Enabled {
			// 已有的按站点签发策略仍可启用，不能借此创建新的签发配置。
			if old.Gateway == "nginx" {
				if err := s.checkPolicyHost(ctx, in.Actor); err != nil {
					return err
				}
			}
			return tx.Model(&old).Updates(map[string]any{"enabled": true, "managed_by": scope.UserID, "version": old.Version + 1}).Error
		}
		if in.TLS || in.Email != "" || in.DirectoryURL != "" || in.AcceptTerms {
			return ErrCertificateScope
		}
		p := model.DomainRegistrationPolicy{ID: old.ID, ProjectID: scope.ProjectID, DepartmentID: d.DepartmentID, DomainID: d.ID, Version: old.Version + 1, Enabled: in.Enabled, Subdomain: strings.ToLower(strings.TrimSpace(in.Subdomain)), Gateway: in.Gateway, RecordType: in.RecordType, RecordValue: strings.ToLower(strings.TrimSpace(in.RecordValue)), TLS: in.CertificateID != "", CertificateID: in.CertificateID, ManagedBy: scope.UserID}
		if p.ID == "" {
			p.ID = uuid.NewString()
		}
		if (p.Subdomain != "*" && !validLabel(p.Subdomain)) || len(policyName(d, p)) > 235 {
			return ErrLabel
		}
		switch p.RecordType {
		case "A", "AAAA":
			addr, err := netip.ParseAddr(p.RecordValue)
			if err != nil || addr.Zone() != "" || !addr.IsGlobalUnicast() || addr.Is4In6() || addr.Is4() != (p.RecordType == "A") {
				return ErrPolicy
			}
			p.RecordValue = addr.String()
		case "CNAME":
			p.RecordValue = strings.TrimSuffix(p.RecordValue, ".")
			if !validDomainName(p.RecordValue) {
				return ErrPolicy
			}
		default:
			return ErrPolicy
		}
		p.LocalUpstreamHost = strings.TrimSpace(in.LocalUpstreamHost)
		if p.LocalUpstreamHost != "" {
			if ip, err := netip.ParseAddr(p.LocalUpstreamHost); err == nil {
				if !ip.IsGlobalUnicast() || ip.Zone() != "" {
					return ErrPolicy
				}
			} else if !validDomainName(p.LocalUpstreamHost) {
				return ErrPolicy
			}
		}
		if p.Gateway == "nginx" {
			if err := s.checkPolicyHost(ctx, in.Actor); err != nil {
				return err
			}
			p.HostID = strings.TrimSpace(in.HostID)
			p.ConfigDir = strings.TrimSpace(in.ConfigDir)
			host, err := gatewayHost(tx.Clauses(clause.Locking{Strength: "UPDATE"}), &p)
			if err != nil {
				return err
			}
			p.HostIdentity = hostIdentity(*host)
		} else if p.Gateway == "apisix" {
			p.AdminURL = strings.TrimSuffix(strings.TrimSpace(in.AdminURL), "/")
			if in.AdminKey == "" {
				if old.AdminURL != p.AdminURL || old.AdminCipher == "" {
					return ErrTokenRebindRequired
				}
				p.AdminCipher = old.AdminCipher
			} else {
				cipher, err := s.secrets.Encrypt(in.AdminKey, []byte("gateway:"+p.ID+":"+p.AdminURL))
				if err != nil {
					return err
				}
				p.AdminCipher = cipher
			}
		} else {
			return ErrPolicy
		}
		if p.TLS {
			var cert model.DomainCertificate
			if err := tx.Select("name").Where("uuid = ? AND project_id = ? AND domain_id = ?", p.CertificateID, p.ProjectID, p.DomainID).Take(&cert).Error; err != nil {
				return errors.Join(ErrCertificateScope, err)
			}
			if cert.Name != "*."+policyName(d, p) {
				return ErrCertificateScope
			}
		}
		if _, err := s.proxyConfig(p); err != nil {
			return errors.Join(ErrPolicy, err)
		}
		if old.ID == "" {
			return tx.Create(&p).Error
		}
		p.RowID, p.CreatedAt, p.UpdatedAt = old.RowID, old.CreatedAt, old.UpdatedAt
		comparable := p
		comparable.Version, comparable.Enabled, comparable.AdminCipher = old.Version, old.Enabled, old.AdminCipher
		comparable.ManagedBy = old.ManagedBy
		if comparable != old {
			var n int64
			if err := tx.Model(&model.ApplicationDomain{}).Where("domain_id = ?", id).Count(&n).Error; err != nil {
				return err
			}
			if n > 0 {
				return ErrInUse
			}
		}
		return tx.Save(&p).Error
	})
}

type WorkflowDomains struct {
	Bindings []model.ApplicationDomain `json:"bindings"`
	Domains  []DomainOption            `json:"domains"`
}

type Workspace struct {
	WorkflowDomains
	Targets  []Option                    `json:"targets,omitempty"`
	Lifetime applifetime.View            `json:"lifetime"`
	Channels []applifetime.ChannelOption `json:"channels"`
}

func (s *Service) WorkflowDomains(ctx context.Context, project, app, workflow string) (WorkflowDomains, error) {
	var w model.ReleaseWorkflow
	err := s.db.WithContext(ctx).Select("uuid").Where("project_id = ? AND application_id = ? AND uuid = ?", project, app, workflow).Take(&w).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return WorkflowDomains{}, errors.Join(ErrWorkflowUnavailable, err)
		}
		return WorkflowDomains{}, err
	}
	return s.workspaceBindings(ctx, project, app, w.ID)
}

func registrationAccount(db *gorm.DB) *gorm.DB {
	return db.Select("uuid", "is_active", "department_id")
}

func (s *Service) workspaceBindings(ctx context.Context, project, app, workflow string) (WorkflowDomains, error) {
	v := WorkflowDomains{Bindings: []model.ApplicationDomain{}, Domains: []DomainOption{}}
	var policies []model.DomainRegistrationPolicy
	db := s.db.WithContext(ctx)
	if err := db.Select("domain_id", "department_id", "subdomain", "gateway", "tls").Where("enabled = ? AND project_id = ?", true, project).Order("domain_id").Find(&policies).Error; err != nil {
		return v, err
	}
	if len(policies) > 0 {
		ids := make([]string, 0, len(policies))
		for _, policy := range policies {
			ids = append(ids, policy.DomainID)
		}
		var domains []model.DNSDomain
		if err := db.Select("uuid", "account_id", "name", "is_active", "department_id").Preload("Account", registrationAccount).Where("uuid IN ?", ids).Find(&domains).Error; err != nil {
			return v, err
		}
		byID := map[string]model.DNSDomain{}
		for _, d := range domains {
			if d.IsActive && d.Account.IsActive && d.Account.DepartmentID == d.DepartmentID {
				byID[d.ID] = d
			}
		}
		for _, p := range policies {
			if d, ok := byID[p.DomainID]; ok && d.DepartmentID == p.DepartmentID {
				v.Domains = append(v.Domains, DomainOption{Option: Option{ID: d.ID, Name: policyName(d, p)}, Gateway: p.Gateway, TLS: p.TLS})
			}
		}
	}
	q := db.Where("application_id = ? AND project_id = ?", app, project)
	if workflow != "" {
		q = q.Where("workflow_id = ?", workflow)
	}
	err := q.Order("name").Find(&v.Bindings).Error
	return v, err
}

func (s *Service) Workspace(ctx context.Context, project, app string) (Workspace, error) {
	view, err := s.workspaceBindings(ctx, project, app, "")
	v := Workspace{WorkflowDomains: view}
	if err != nil {
		return v, err
	}
	// 仅为升级前未选定端口的申请提供补选，不向流水线任务开放跨实例改绑。
	for _, b := range v.Bindings {
		if b.WorkflowID != "" || b.TargetID != "" || b.Status == "releasing" {
			continue
		}
		targets, _, err := s.deploymentTargets(s.db.WithContext(ctx), project, app, nil)
		if err != nil {
			return v, err
		}
		for _, t := range targets {
			v.Targets = append(v.Targets, t.Option)
		}
		break
	}
	return v, nil
}

func (s *Service) ChangeBinding(ctx context.Context, project, app, id, targetID string, release bool) error {
	now := time.Now().UTC()
	db := s.db.WithContext(ctx)
	q := db.Model(&model.ApplicationDomain{}).Where("project_id = ? AND application_id = ? AND uuid = ?", project, app, id)
	updates := map[string]any{"next_attempt": now}
	if release {
		updates["status"] = "releasing"
		updates["message"] = "正在释放域名"
	} else {
		var current model.ApplicationDomain
		if err := db.Select("status", "workflow_id").Where("uuid = ? AND application_id = ? AND project_id = ?", id, app, project).Take(&current).Error; err != nil {
			return errors.Join(ErrVersion, err)
		}
		if current.Status != "releasing" {
			var active int64
			if err := db.Model(&model.Application{}).Where("uuid = ? AND project_id = ? AND is_active = ?", app, project, true).Count(&active).Error; err != nil {
				return err
			}
			if active != 1 {
				return ErrInactive
			}
			if err := applifetime.CheckActive(db, app); err != nil {
				return err
			}
			updates["status"] = "pending"
			updates["message"] = "正在重试"
			q = q.Where("status IN ?", []string{"pending", "failed"})
		} else {
			q = q.Where("status = ?", "releasing")
		}
		if targetID != "" {
			if current.WorkflowID != "" {
				return ErrTarget
			}
			targets, _, err := s.deploymentTargets(db, project, app, nil)
			if err != nil {
				return err
			}
			found := false
			for _, t := range targets {
				if t.ID == targetID {
					updates["source_plan_id"] = t.planID
					updates["source_target_id"] = t.targetID
					found = true
					break
				}
			}
			if !found {
				return ErrTarget
			}
			q = q.Where("target_id = ? AND status <> ?", "", "releasing")
			updates["target_id"] = targetID
		}
		q = q.Where("claim_until IS NULL OR claim_until <= ?", now)
	}
	result := q.Updates(updates)
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected != 1 {
		return ErrVersion
	}
	return nil
}

func (s *Service) EnabledRegistrations(ctx context.Context, domains []model.DNSDomain) (map[string]bool, error) {
	out := make(map[string]bool)
	scope, ok := database.DepartmentScopeFromContext(ctx)
	if !ok || scope.ProjectID == "" || len(domains) == 0 {
		return out, nil
	}
	ids := make([]string, 0, len(domains))
	for _, d := range domains {
		ids = append(ids, d.ID)
	}
	var enabled []string
	err := s.db.WithContext(ctx).Model(&model.DomainRegistrationPolicy{}).Where("domain_id IN ? AND enabled = ?", ids, true).Pluck("domain_id", &enabled).Error
	for _, id := range enabled {
		out[id] = true
	}
	return out, err
}

type LifetimeSummary struct {
	Term      string     `json:"term"`
	ExpiresAt *time.Time `json:"expires_at,omitempty"`
	Expired   bool       `json:"expired"`
}
type Summary struct {
	Bindings []model.ApplicationDomain `json:"bindings"`
	Lifetime *LifetimeSummary          `json:"lifetime,omitempty"`
}

func (s *Service) Summaries(ctx context.Context, apps []model.Application) (map[string]Summary, error) {
	result := map[string]Summary{}
	ids := make([]string, 0, len(apps))
	for _, app := range apps {
		if !app.IsShared {
			ids = append(ids, app.ID)
		}
	}
	if len(ids) == 0 {
		return result, nil
	}
	db := s.db.WithContext(ctx)
	var bindings []model.ApplicationDomain
	if err := db.Select("uuid", "application_id", "name", "url", "status", "message", "certificate_expires_at", "target_id", "workflow_id", "node_id", "deployment_id", "pipeline_run_id", "deploy_node_id", "domain_id").Where("application_id IN ?", ids).Order("name").Find(&bindings).Error; err != nil {
		return nil, err
	}
	for _, binding := range bindings {
		entry := result[binding.ApplicationID]
		entry.Bindings = append(entry.Bindings, binding)
		result[binding.ApplicationID] = entry
	}
	var terms []model.ApplicationLifetime
	if err := db.Select("application_id", "term", "expires_at").Where("application_id IN ?", ids).Find(&terms).Error; err != nil {
		return nil, err
	}
	now := time.Now()
	for _, t := range terms {
		entry := result[t.ApplicationID]
		if entry.Bindings == nil {
			entry.Bindings = []model.ApplicationDomain{}
		}
		entry.Lifetime = &LifetimeSummary{t.Term, t.ExpiresAt, t.ExpiresAt != nil && !t.ExpiresAt.After(now)}
		result[t.ApplicationID] = entry
	}
	return result, nil
}
