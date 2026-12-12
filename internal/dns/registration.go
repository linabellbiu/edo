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
	ErrProtected    = errors.New("此记录由应用管理，请在应用中释放域名")
	ErrChanged      = errors.New("解析记录已变化，请管理员核对归属")
	ErrGatewayHost  = errors.New("网关主机已变更或不可用，请管理员核对")
	ErrRenew        = errors.New("证书申请或续期失败，请检查 DNS 验证和签发机构")
	ErrRouting      = errors.New("网关配置失败，请检查连接、权限及域名冲突")
)

func RegistrationError(err error) string {
	for _, e := range []error{ErrPolicy, ErrTerms, ErrInUse, ErrVersion, ErrUnavailable, ErrBinding, ErrLabel, ErrLocalAddress, ErrTarget, ErrInactive, ErrProtected, ErrChanged, ErrGatewayHost, ErrRenew, ErrRouting, ErrDomainDisabled, ErrDomainNotFound, ErrProviderAccountOff, ErrTokenRebindRequired, ErrRecordExists} {
		if errors.Is(err, e) {
			return e.Error()
		}
	}
	return applifetime.PublicError(err)
}

type PolicyInput struct {
	Enabled           bool   `json:"enabled"`
	Gateway           string `json:"gateway"`
	HostID            string `json:"host_id"`
	LocalUpstreamHost string `json:"local_upstream_host"`
	ConfigDir         string `json:"config_dir"`
	AdminURL          string `json:"admin_url"`
	AdminKey          string `json:"admin_key"`
	Subdomain         string `json:"subdomain"`
	RecordType        string `json:"record_type"`
	RecordValue       string `json:"record_value"`
	TLS               bool   `json:"tls"`
	Email             string `json:"email"`
	DirectoryURL      string `json:"directory_url"`
	AcceptTerms       bool   `json:"accept_terms"`
	Version           uint64 `json:"version"`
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
	Policy   model.DomainRegistrationPolicy `json:"policy"`
	Hosts    []Option                       `json:"hosts"`
	Bindings []model.ApplicationDomain      `json:"bindings"`
}

func (s *Service) Policy(ctx context.Context, id string) (PolicyView, error) {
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
	if err := db.Where("domain_id = ?", id).Find(&v.Policy).Error; err != nil {
		return v, err
	}
	if v.Policy.ID == "" {
		v.Policy.Gateway = "nginx"
		v.Policy.ConfigDir = "/etc/nginx/conf.d"
		v.Policy.RecordType = "A"
	}
	v.Policy.HasAdminKey = v.Policy.AdminCipher != ""
	if err := db.Model(&model.Host{}).Select("uuid", "name").Where("project_id = ? AND mode = ? AND is_active = ?", scope.ProjectID, model.HostModeSSH, true).Order("name").Find(&v.Hosts).Error; err != nil {
		return v, err
	}
	err = db.Where("domain_id = ?", id).Order("name").Find(&v.Bindings).Error
	return v, err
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
	if h.SSHHostKeyFingerprint == "" || (p.HostIdentity != "" && hostIdentity(h) != p.HostIdentity) {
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
	if p.Subdomain != "" {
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
		if err := tx.Where("domain_id = ?", id).Find(&old).Error; err != nil {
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
		p := model.DomainRegistrationPolicy{ID: old.ID, ProjectID: scope.ProjectID, DepartmentID: d.DepartmentID, DomainID: d.ID, Version: old.Version + 1, Enabled: in.Enabled, Subdomain: strings.ToLower(strings.TrimSpace(in.Subdomain)), Gateway: in.Gateway, RecordType: in.RecordType, RecordValue: strings.ToLower(strings.TrimSpace(in.RecordValue)), TLS: in.TLS}
		if p.ID == "" {
			p.ID = uuid.NewString()
		}
		if (p.Subdomain != "" && !validLabel(p.Subdomain)) || len(policyName(d, p)) > 235 {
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
			p.Email = strings.TrimSpace(in.Email)
			p.DirectoryURL = strings.TrimSpace(in.DirectoryURL)
			if !old.TLS || p.Email != old.Email || p.DirectoryURL != old.DirectoryURL {
				if !in.AcceptTerms {
					return ErrTerms
				}
				key, err := domainproxy.NewAccountKey()
				if err != nil {
					return err
				}
				p.AccountCipher, err = s.secrets.Encrypt(key, []byte("acme:"+p.ID))
				if err != nil {
					return err
				}
			} else {
				p.AccountCipher = old.AccountCipher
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

type BindingInput struct {
	DomainID string `json:"domain_id"`
	Label    string `json:"label"`
	TargetID string `json:"target_id"`
}
type Workspace struct {
	Binding  *model.ApplicationDomain    `json:"binding,omitempty"`
	Domains  []DomainOption              `json:"domains"`
	Targets  []Option                    `json:"targets"`
	Lifetime applifetime.View            `json:"lifetime"`
	Channels []applifetime.ChannelOption `json:"channels"`
}

func (s *Service) Workspace(ctx context.Context, project, app string) (Workspace, error) {
	v := Workspace{Domains: []DomainOption{}, Targets: []Option{}}
	var policies []model.DomainRegistrationPolicy
	db := s.db.WithContext(ctx)
	if err := db.Where("enabled = ? AND project_id = ?", true, project).Order("domain_id").Find(&policies).Error; err != nil {
		return v, err
	}
	if len(policies) > 0 {
		domains, err := s.ListDomains(ctx)
		if err != nil {
			return v, err
		}
		byID := map[string]model.DNSDomain{}
		for _, d := range domains {
			if d.IsActive && d.Account.IsActive {
				byID[d.ID] = d
			}
		}
		for _, p := range policies {
			if d, ok := byID[p.DomainID]; ok && d.DepartmentID == p.DepartmentID {
				v.Domains = append(v.Domains, DomainOption{Option: Option{ID: d.ID, Name: policyName(d, p)}, Gateway: p.Gateway, TLS: p.TLS})
			}
		}
	}
	var b model.ApplicationDomain
	if err := db.Where("application_id = ? AND project_id = ?", app, project).Find(&b).Error; err != nil {
		return v, err
	}
	if b.ID != "" {
		v.Binding = &b
	}
	targets, _, err := s.deploymentTargets(db, project, app, nil)
	if err != nil {
		return v, err
	}
	for _, t := range targets {
		v.Targets = append(v.Targets, t.Option)
	}
	return v, nil
}

func (s *Service) Register(ctx context.Context, project, app, actor string, in BindingInput) error {
	return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var a model.Application
		lock := clause.Locking{Strength: "UPDATE"}
		if err := tx.Clauses(lock).Where("project_id = ? AND uuid = ?", project, app).Take(&a).Error; err != nil {
			return errors.Join(ErrInactive, err)
		}
		if !a.IsActive {
			return ErrInactive
		}
		if err := applifetime.CheckActive(tx, app); err != nil {
			return err
		}
		var d model.DNSDomain
		if err := tx.Clauses(lock).Preload("Account").Where("uuid = ?", in.DomainID).Take(&d).Error; err != nil {
			return errors.Join(ErrUnavailable, err)
		}
		var p model.DomainRegistrationPolicy
		if err := tx.Where("domain_id = ? AND project_id = ? AND enabled = ?", d.ID, project, true).Take(&p).Error; err != nil {
			return errors.Join(ErrUnavailable, err)
		}
		if !d.Account.IsActive || !d.IsActive || d.DepartmentID != a.DepartmentID || p.DepartmentID != a.DepartmentID {
			return ErrUnavailable
		}
		label := strings.ToLower(strings.TrimSpace(in.Label))
		if label == "" {
			prefix := strings.Trim(nonLabel.ReplaceAllString(strings.ToLower(a.Name), "-"), "-")
			if prefix == "" {
				prefix = "app"
			}
			label = prefix[:min(len(prefix), 36)] + "-" + uuid.NewString()[:8]
		}
		name := label + "." + policyName(d, p)
		if !validLabel(label) || !validDomainName(name) || len(name) > 237 || name == p.RecordValue {
			return ErrLabel
		}
		targets, incomplete, err := s.deploymentTargets(tx, project, app, nil)
		if err != nil {
			return err
		}
		if incomplete && in.TargetID == "" {
			targets = nil
		}
		target, ok := selectTarget(targets, in.TargetID, p)
		if !ok && len(targets) == 1 && targets[0].local && p.LocalUpstreamHost == "" {
			return ErrLocalAddress
		}
		if !ok && (in.TargetID != "" || len(targets) > 0) {
			return ErrTarget
		}
		scheme := "http"
		if p.TLS {
			scheme = "https"
		}
		b := model.ApplicationDomain{ID: uuid.NewString(), ApplicationID: app, ProjectID: project, DepartmentID: a.DepartmentID, RequestedBy: actor, DomainID: d.ID, Name: name, URL: scheme + "://" + name, TargetID: target.ID, SourcePlanID: target.planID, SourceTargetID: target.targetID, Upstream: target.upstream, NextAttempt: time.Now().UTC(), Status: "pending", Message: "等待部署成功并发布可访问的端口"}
		if ok {
			b.Message = "正在配置域名"
		}
		if err := tx.Create(&b).Error; err != nil {
			if errors.Is(err, gorm.ErrDuplicatedKey) {
				return ErrBinding
			}
			return err
		}
		return nil
	})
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
		if err := db.Select("status").Where("uuid = ? AND application_id = ? AND project_id = ?", id, app, project).Take(&current).Error; err != nil {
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
	Binding  *model.ApplicationDomain `json:"binding,omitempty"`
	Lifetime *LifetimeSummary         `json:"lifetime,omitempty"`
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
	if err := db.Select("uuid", "application_id", "name", "url", "status", "message", "certificate_expires_at", "target_id").Where("application_id IN ?", ids).Find(&bindings).Error; err != nil {
		return nil, err
	}
	for i := range bindings {
		result[bindings[i].ApplicationID] = Summary{Binding: &bindings[i]}
	}
	var terms []model.ApplicationLifetime
	if err := db.Select("application_id", "term", "expires_at").Where("application_id IN ?", ids).Find(&terms).Error; err != nil {
		return nil, err
	}
	now := time.Now()
	for _, t := range terms {
		entry := result[t.ApplicationID]
		entry.Lifetime = &LifetimeSummary{t.Term, t.ExpiresAt, t.ExpiresAt != nil && !t.ExpiresAt.After(now)}
		result[t.ApplicationID] = entry
	}
	return result, nil
}
