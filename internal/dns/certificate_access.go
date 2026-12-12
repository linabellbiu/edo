package dnsmanager

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"

	"gorm.io/gorm"

	"edo/internal/access"
	"edo/internal/database"
	"edo/internal/domainproxy"
	"edo/internal/model"
	"edo/internal/projectresource"
)

type certificateAccess interface {
	HasPermission(context.Context, *model.User, string) (bool, error)
	ResolveProject(context.Context, *model.User, string) (*model.Project, error)
}

func (s *Service) ConfigureCertificateAccess(auth certificateAccess, clusters domainproxy.SyncCluster) {
	s.access, s.clusters = auth, clusters
}

// 后台每次使用配置前复核实际授权。任务不会继承服务进程的内部集群访问权限。
func (s *Service) certificateActor(ctx context.Context, project, department, userID string) (*model.User, error) {
	if s.access == nil || userID == "" || department == "" || project == "" {
		return nil, ErrCertificatePermission
	}
	// 按已保存的操作者标识取得当前身份，部门范围由真实项目归属复核。
	var actor model.User
	if err := s.db.WithContext(ctx).Table("users").Select("uuid", "department_id", "is_active", "is_superuser", "must_change_password").Where("uuid = ? AND is_active = ?", userID, true).Limit(1).Scan(&actor).Error; err != nil {
		return nil, errors.Join(ErrCertificatePermission, err)
	}
	if actor.ID == "" || actor.MustChangePassword {
		return nil, ErrCertificatePermission
	}
	p, err := s.access.ResolveProject(ctx, &actor, project)
	if err != nil || p == nil || !p.IsActive {
		return nil, errors.Join(ErrCertificatePermission, err)
	}
	dept := p.DepartmentID
	if p.IsDefault && !actor.IsSuperuser {
		dept = actor.DepartmentID
	}
	if dept != department {
		return nil, ErrCertificatePermission
	}
	return &actor, nil
}

func (s *Service) require(ctx context.Context, user *model.User, permissions ...string) error {
	if s.access == nil || user == nil {
		return ErrCertificatePermission
	}
	for _, permission := range permissions {
		ok, err := s.access.HasPermission(ctx, user, permission)
		if err != nil || !ok {
			return errors.Join(ErrCertificatePermission, err)
		}
	}
	return nil
}

func (s *Service) targetAccess(ctx context.Context, user *model.User, kind string) error {
	switch kind {
	case "host", "nginx":
		return s.require(ctx, user, access.PermissionClusterRead, access.PermissionHostTerminalOpen, access.PermissionTerminalFileRead, access.PermissionTerminalFileUpload, access.PermissionTerminalFileEdit)
	case "kubernetes":
		return s.require(ctx, user, access.PermissionClusterRead, "kubernetes.config.read", "kubernetes.secret.read")
	case "apisix":
		return nil
	default:
		return domainproxy.ErrSyncTarget
	}
}

// 先确认目标 Secret 是否存在，再按实际动作核验平台权限和集群授权。
type certificateCluster struct {
	domainproxy.SyncCluster
	service *Service
	actor   *model.User
}

func (c certificateCluster) RequireResourcePermission(ctx context.Context, id, resource, namespace, action string, all bool) error {
	if action != "read" {
		if action != "create" && action != "update" {
			return ErrCertificatePermission
		}
		if err := c.service.require(ctx, c.actor, "kubernetes.config."+action); err != nil {
			return err
		}
	}
	return c.SyncCluster.RequireResourcePermission(ctx, id, resource, namespace, action, all)
}

func verifyTargetIdentity(tx *gorm.DB, t *model.CertificateTarget) (*model.Host, error) {
	var identity string
	var host *model.Host
	switch t.Kind {
	case "host", "nginx":
		h, err := gatewayHost(tx, &model.DomainRegistrationPolicy{Gateway: "nginx", HostID: t.HostID, HostIdentity: t.Identity, ProjectID: t.ProjectID, DepartmentID: t.DepartmentID})
		if err != nil {
			return nil, err
		}
		identity, host = hostIdentity(*h), h
	case "kubernetes":
		var cluster model.KubernetesCluster
		if err := tx.Where("uuid = ? AND project_id = ? AND department_id = ? AND is_active = ?", t.ClusterID, t.ProjectID, t.DepartmentID, true).Take(&cluster).Error; err != nil {
			return nil, errors.Join(domainproxy.ErrSyncTarget, err)
		}
		identity = fmt.Sprintf("%x", sha256.Sum256([]byte(cluster.ID+"\x00"+string(cluster.Mode)+"\x00"+cluster.APIServer+"\x00"+cluster.KubeconfigCiphertext)))
	case "apisix":
		return nil, nil
	default:
		return nil, domainproxy.ErrSyncTarget
	}
	if t.Kind == "kubernetes" {
		var uninstalling int64
		if err := tx.Session(&gorm.Session{NewDB: true}).Model(&model.K3sInstallation{}).Where("cluster_id = ? AND action = ? AND status IN ?", t.ClusterID, "uninstall", []string{"pending", "running"}).Count(&uninstalling).Error; err != nil {
			return nil, err
		}
		if uninstalling > 0 {
			return nil, domainproxy.ErrSyncTarget
		}
	}
	if t.Identity != "" && t.Identity != identity {
		return nil, domainproxy.ErrSyncTarget
	}
	t.Identity = identity
	return host, nil
}

func withCertificateResources(ctx context.Context, user *model.User, project string) context.Context {
	if user.IsSuperuser {
		return ctx
	}
	return database.WithProjectResourceVisibility(ctx, database.ProjectResourceVisibility{ProjectID: project, Tables: projectresource.VisibilityTables()})
}

func certificateContext(ctx context.Context, c *model.DomainCertificate) context.Context {
	return database.WithDepartmentScope(ctx, database.DepartmentScope{ProjectID: c.ProjectID, DepartmentID: c.DepartmentID, UserID: c.ManagedBy})
}
