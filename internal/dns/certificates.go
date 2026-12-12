package dnsmanager

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"edo/internal/access"
	"edo/internal/database"
	"edo/internal/domainproxy"
	"edo/internal/model"
)

var (
	ErrCertificate           = errors.New("请检查证书名称、邮箱和签发机构")
	ErrCertificateInUse      = errors.New("证书仍有关联，请先解除引用")
	ErrCertificateExists     = errors.New("当前项目已配置相同名称的证书")
	ErrCertificateBusy       = errors.New("正在签发或同步证书，请稍后重试")
	ErrCertificatePermission = errors.New("没有证书或同步目标的操作权限")
	ErrCertificateScope      = errors.New("请选择覆盖此域名范围的通配证书")
	ErrCertificatePending    = errors.New("等待关联证书签发或续期")
)

type CertificateInput struct {
	ID           string                   `json:"id"`
	Version      uint64                   `json:"version"`
	Prefix       string                   `json:"prefix"`
	Email        string                   `json:"email"`
	DirectoryURL string                   `json:"directory_url"`
	AcceptTerms  bool                     `json:"accept_terms"`
	Targets      []CertificateTargetInput `json:"targets"`
}

type CertificateTargetInput struct {
	ID         string `json:"id"`
	Kind       string `json:"kind"`
	HostID     string `json:"host_id"`
	CertPath   string `json:"cert_path"`
	KeyPath    string `json:"key_path"`
	AdminURL   string `json:"admin_url"`
	AdminKey   string `json:"admin_key"`
	ClusterID  string `json:"cluster_id"`
	Namespace  string `json:"namespace"`
	SecretName string `json:"secret_name"`
}

type CertificateView struct {
	Certificates []model.DomainCertificate `json:"certificates"`
	Hosts        []Option                  `json:"hosts"`
	Clusters     []Option                  `json:"clusters"`
}

func certificateName(prefix, zone string) (string, error) {
	var name string
	switch prefix {
	case "":
		return "", ErrLabel
	case "@":
		name = zone
	default:
		name = prefix + "." + zone
	}
	base := strings.TrimPrefix(name, "*.")
	if len("_acme-challenge."+base) > 253 || !validDomainName(base) {
		return "", ErrLabel
	}
	return name, nil
}

func certificateRows(db *gorm.DB, project, domain string, targets bool) ([]model.DomainCertificate, error) {
	list := []model.DomainCertificate{}
	q := db.Select("uuid", "version", "name", "prefix", "email", "directory_url", "status", "message", "expires_at", "renew_at").Where("project_id = ? AND domain_id = ?", project, domain)
	if err := q.Order("name").Find(&list).Error; err != nil || len(list) == 0 {
		return list, err
	}
	var used string
	if err := db.Model(&model.DomainRegistrationPolicy{}).Where("project_id = ? AND domain_id = ? AND certificate_id <> ''", project, domain).Pluck("certificate_id", &used).Error; err != nil {
		return nil, err
	}
	byID := make(map[string]*model.DomainCertificate, len(list))
	ids := make([]string, 0, len(list))
	for i := range list {
		c := &list[i]
		c.InUse = c.ID == used
		c.Targets = []model.CertificateTarget{}
		byID[c.ID] = c
		ids = append(ids, c.ID)
	}
	if targets {
		var rows []model.CertificateTarget
		if err := db.Where("project_id = ? AND certificate_id IN ?", project, ids).Order("id").Find(&rows).Error; err != nil {
			return nil, err
		}
		for _, t := range rows {
			t.HasAdminKey = t.AdminCipher != ""
			t.AdminCipher = ""
			c := byID[t.CertificateID]
			c.Targets = append(c.Targets, t)
		}
	}
	return list, nil
}

func (s *Service) Certificates(ctx context.Context, id string, user *model.User) (CertificateView, error) {
	view := CertificateView{Hosts: []Option{}, Clusters: []Option{}}
	d, err := s.FindDomain(ctx, id)
	if err != nil {
		return view, err
	}
	scope, ok := database.DepartmentScopeFromContext(ctx)
	if !ok || scope.ProjectID == "" || scope.DepartmentID != d.DepartmentID {
		return view, ErrUnavailable
	}
	db := s.db.WithContext(ctx)
	view.Certificates, err = certificateRows(db, scope.ProjectID, id, true)
	if err != nil {
		return view, err
	}
	if s.access == nil {
		return view, nil
	}
	allowed, err := s.access.HasPermission(ctx, user, access.PermissionClusterRead)
	if err != nil || !allowed {
		return view, err
	}
	visible := func(dest any) *gorm.DB {
		return db.Model(dest).Select("uuid", "name").Where("project_id = ? AND department_id = ? AND is_active = ?", scope.ProjectID, scope.DepartmentID, true).Order("name")
	}
	if err = visible(&model.Host{}).Where("mode = ?", model.HostModeSSH).Find(&view.Hosts).Error; err != nil {
		return view, err
	}
	err = visible(&model.KubernetesCluster{}).Find(&view.Clusters).Error
	return view, err
}

func (s *Service) certificateTx(ctx context.Context, domainID, id string, version uint64, fn func(*gorm.DB, *model.DNSDomain, *model.DomainCertificate) error) error {
	scope, ok := database.DepartmentScopeFromContext(ctx)
	if !ok || scope.ProjectID == "" || scope.UserID == "" {
		return ErrUnavailable
	}
	return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		lock := clause.Locking{Strength: "UPDATE"}
		var d model.DNSDomain
		if err := tx.Clauses(lock).Preload("Account").Where("uuid = ?", domainID).Take(&d).Error; err != nil {
			return errors.Join(ErrDomainNotFound, err)
		}
		if scope.DepartmentID != d.DepartmentID {
			return ErrUnavailable
		}
		c := model.DomainCertificate{ProjectID: scope.ProjectID, DomainID: d.ID, DepartmentID: scope.DepartmentID}
		if id != "" {
			if err := tx.Clauses(lock).Where("uuid = ? AND domain_id = ? AND project_id = ?", id, d.ID, scope.ProjectID).Take(&c).Error; err != nil {
				return errors.Join(ErrVersion, err)
			}
			if c.ClaimUntil != nil && c.ClaimUntil.After(time.Now()) {
				return ErrCertificateBusy
			}
		}
		if c.Version != version {
			return ErrVersion
		}
		return fn(tx, &d, &c)
	})
}

func (s *Service) SaveCertificate(ctx context.Context, domainID string, user *model.User, in CertificateInput) (string, error) {
	scope, _ := database.DepartmentScopeFromContext(ctx)
	if user == nil || user.ID != scope.UserID {
		return "", ErrCertificatePermission
	}
	if len(in.Targets) > 24 {
		return "", domainproxy.ErrSyncTarget
	}
	checked := map[string]bool{}
	for _, t := range in.Targets {
		if !checked[t.Kind] {
			if err := s.targetAccess(ctx, user, t.Kind); err != nil {
				return "", err
			}
			checked[t.Kind] = true
		}
	}
	var certID string
	err := s.certificateTx(ctx, domainID, in.ID, in.Version, func(tx *gorm.DB, d *model.DNSDomain, c *model.DomainCertificate) error {
		if !d.IsActive || !d.Account.IsActive || d.Account.DepartmentID != d.DepartmentID {
			return ErrUnavailable
		}
		prefix := strings.ToLower(strings.TrimSpace(in.Prefix))
		name, err := certificateName(prefix, d.Name)
		if err != nil {
			return err
		}
		email, dir := strings.TrimSpace(in.Email), strings.TrimSpace(in.DirectoryURL)
		if err = domainproxy.ValidateIssuer(email, dir); err != nil {
			return errors.Join(ErrCertificate, err)
		}
		if c.ID == "" {
			var count int64
			if err = tx.Model(c).Where("project_id = ? AND name = ?", c.ProjectID, name).Count(&count).Error; err != nil {
				return err
			}
			if count != 0 {
				return ErrCertificateExists
			}
			c.ID, c.Prefix, c.Name = uuid.NewString(), prefix, name
			c.Permission = access.PermissionDNSCreate
		} else {
			if name != c.Name {
				return ErrCertificate
			}
			c.Permission = access.PermissionDNSUpdate
		}
		if email != c.Email || dir != c.DirectoryURL || c.AccountCipher == "" {
			if !in.AcceptTerms {
				return ErrTerms
			}
			key, err := domainproxy.NewAccountKey()
			if err != nil {
				return err
			}
			c.AccountCipher, err = s.secrets.Encrypt(key, []byte("acme:"+c.ID))
			if err != nil {
				return err
			}
			c.Email, c.DirectoryURL = email, dir
			c.Status, c.Message, c.RenewAt = "pending", "", nil
		}
		c.Version++
		c.ManagedBy = user.ID
		c.Claim, c.ClaimUntil, c.NextAttempt = "", nil, time.Now().UTC()
		certID = c.ID
		if err = tx.Save(c).Error; err != nil {
			return err
		}
		return s.saveTargets(tx, c, in.Targets)
	})
	return certID, err
}

func (s *Service) ChangeCertificate(ctx context.Context, domainID, id string, version uint64, remove bool) error {
	if id == "" {
		return ErrVersion
	}
	return s.certificateTx(ctx, domainID, id, version, func(tx *gorm.DB, d *model.DNSDomain, c *model.DomainCertificate) error {
		if remove {
			var n int64
			if err := tx.Model(&model.DomainRegistrationPolicy{}).Where("certificate_id = ?", id).Count(&n).Error; err != nil {
				return err
			}
			if n > 0 {
				return ErrCertificateInUse
			}
			if err := tx.Where("certificate_id = ?", id).Delete(&model.CertificateTarget{}).Error; err != nil {
				return err
			}
			return tx.Delete(c).Error
		}
		if err := tx.Model(&model.CertificateTarget{}).Where("certificate_id = ? AND status = ?", id, "failed").Updates(map[string]any{"status": "pending", "message": ""}).Error; err != nil {
			return err
		}
		return tx.Model(c).Updates(map[string]any{"version": c.Version + 1, "next_attempt": time.Now().UTC(), "claim": "", "claim_until": nil}).Error
	})
}
