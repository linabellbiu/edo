package dnsmanager

import (
	"strings"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"edo/internal/domainproxy"
	"edo/internal/model"
)

func targetAAD(t model.CertificateTarget) []byte {
	return []byte("certificate-target:" + t.CertificateID + ":" + t.ID + ":" + t.AdminURL)
}

func (s *Service) syncTarget(t model.CertificateTarget) (domainproxy.SyncTarget, error) {
	v := domainproxy.SyncTarget{ID: t.ID, Kind: t.Kind, HostID: t.HostID, CertPath: t.CertPath, KeyPath: t.KeyPath, AdminURL: t.AdminURL, ClusterID: t.ClusterID, Namespace: t.Namespace, SecretName: t.SecretName}
	if t.AdminCipher != "" {
		key, err := s.secrets.Decrypt(t.AdminCipher, targetAAD(t))
		if err != nil {
			return v, err
		}
		v.AdminKey = key
	}
	return v, domainproxy.ValidateSyncTarget(v)
}

func targetLocations(t model.CertificateTarget) []string {
	switch t.Kind {
	case "host", "nginx":
		return []string{"host:" + t.HostID + ":" + t.CertPath, "host:" + t.HostID + ":" + t.KeyPath}
	case "apisix":
		return []string{"apisix:" + t.AdminURL}
	case "kubernetes":
		return []string{"cluster:" + t.ClusterID + ":" + t.Namespace + ":" + t.SecretName}
	}
	return nil
}

func (s *Service) saveTargets(tx *gorm.DB, c *model.DomainCertificate, input []CertificateTargetInput) error {
	var existing []model.CertificateTarget
	if err := tx.Where("certificate_id = ?", c.ID).Find(&existing).Error; err != nil {
		return err
	}
	old := map[string]model.CertificateTarget{}
	for _, t := range existing {
		old[t.ID] = t
	}
	seen := map[string]bool{}
	for _, in := range input {
		t := model.CertificateTarget{ID: in.ID, CertificateID: c.ID, ProjectID: c.ProjectID, DepartmentID: c.DepartmentID, Kind: in.Kind, Status: "pending"}
		switch in.Kind {
		case "host", "nginx":
			t.HostID, t.CertPath, t.KeyPath = in.HostID, strings.TrimSpace(in.CertPath), strings.TrimSpace(in.KeyPath)
		case "apisix":
			t.AdminURL = strings.TrimSuffix(strings.TrimSpace(in.AdminURL), "/")
		case "kubernetes":
			t.ClusterID, t.Namespace, t.SecretName = in.ClusterID, strings.TrimSpace(in.Namespace), strings.TrimSpace(in.SecretName)
		default:
			return domainproxy.ErrSyncTarget
		}
		if in.ID == "" {
			t.ID = uuid.NewString()
		} else {
			prior, ok := old[in.ID]
			if !ok || prior.Kind != t.Kind || prior.HostID != t.HostID || prior.CertPath != t.CertPath || prior.KeyPath != t.KeyPath || prior.AdminURL != t.AdminURL || prior.ClusterID != t.ClusterID || prior.Namespace != t.Namespace || prior.SecretName != t.SecretName {
				return domainproxy.ErrSyncTarget
			}
			t.RowID, t.Identity, t.AdminCipher, t.SyncedAt = prior.RowID, prior.Identity, prior.AdminCipher, prior.SyncedAt
			delete(old, in.ID)
		}
		for _, location := range targetLocations(t) {
			if seen[location] {
				return domainproxy.ErrSyncConflict
			}
			seen[location] = true
		}
		if t.Kind == "apisix" && in.AdminKey != "" {
			cipher, err := s.secrets.Encrypt(in.AdminKey, targetAAD(t))
			if err != nil {
				return err
			}
			t.AdminCipher = cipher
		}
		if _, err := s.syncTarget(t); err != nil {
			return err
		}
		if _, err := verifyTargetIdentity(tx.Clauses(clause.Locking{Strength: "UPDATE"}), &t); err != nil {
			return err
		}
		if err := tx.Save(&t).Error; err != nil {
			return err
		}
	}
	if len(old) > 0 {
		ids := make([]string, 0, len(old))
		for id := range old {
			ids = append(ids, id)
		}
		return tx.Where("certificate_id = ? AND uuid IN ?", c.ID, ids).Delete(&model.CertificateTarget{}).Error
	}
	return nil
}
