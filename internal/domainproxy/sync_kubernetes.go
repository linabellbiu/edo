package domainproxy

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/tls"
	"errors"
	"fmt"
	"maps"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"

	"edo/internal/database"
)

// SyncCluster 复用 kube.Service。调用方传入授权人的项目身份，保留原生权限校验。
type SyncCluster interface {
	RequireResourcePermission(ctx context.Context, clusterID, resource, namespace, action string, all bool) error
	Clientset(ctx context.Context, id string) (*kubernetes.Clientset, error)
}

const certificateDigest = "edo.dev/certificate-sha256"

func ownsTLSSecret(item *corev1.Secret, t SyncTarget, labels map[string]string) bool {
	if item == nil || item.Name != t.SecretName || item.Namespace != t.Namespace || item.ResourceVersion == "" || item.UID == "" ||
		item.DeletionTimestamp != nil || len(item.OwnerReferences) != 0 || item.Type != corev1.SecretTypeTLS || len(item.Data) != 2 {
		return false
	}
	for k, v := range labels {
		if item.Labels[k] != v {
			return false
		}
	}
	body := item.Data[corev1.TLSCertKey]
	if item.Annotations[certificateDigest] != fmt.Sprintf("%x", sha256.Sum256(body)) {
		return false
	}
	_, err := tls.X509KeyPair(body, item.Data[corev1.TLSPrivateKeyKey])
	return err == nil
}

func clusterSyncError(err error) error {
	switch {
	case apierrors.IsAlreadyExists(err), apierrors.IsConflict(err):
		return errors.Join(ErrSyncConflict, err)
	case apierrors.IsForbidden(err), apierrors.IsUnauthorized(err):
		return errors.Join(ErrSyncPermission, err)
	default:
		return err
	}
}

func syncKubernetes(ctx context.Context, t SyncTarget, cert *Certificate, cluster SyncCluster) error {
	scope, ok := database.DepartmentScopeFromContext(ctx)
	if !ok || scope.UserID == "" || scope.DepartmentID == "" || scope.ProjectID == "" || scope.AllDepartments || cluster == nil {
		return ErrSyncPermission
	}
	authorize := func(action string) error {
		if err := cluster.RequireResourcePermission(ctx, t.ClusterID, "secrets", t.Namespace, action, false); err != nil {
			return errors.Join(ErrSyncPermission, err)
		}
		return nil
	}
	if err := authorize("read"); err != nil {
		return err
	}
	client, err := cluster.Clientset(ctx, t.ClusterID)
	if err != nil {
		return err
	}
	if client == nil {
		return ErrSyncFailed
	}
	secrets := client.CoreV1().Secrets(t.Namespace)
	current, err := secrets.Get(ctx, t.SecretName, metav1.GetOptions{})
	create := apierrors.IsNotFound(err)
	if err != nil && !create {
		return clusterSyncError(err)
	}

	labels := map[string]string{"edo.dev/managed-by": "edo-certificate", "edo.dev/project": scope.ProjectID, "edo.dev/cluster": t.ClusterID, "edo.dev/certificate-target": t.ID}
	desired := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Namespace: t.Namespace, Name: t.SecretName, Labels: maps.Clone(labels), Annotations: map[string]string{}},
		Type:       corev1.SecretTypeTLS,
	}
	action := "create"
	if !create {
		if !ownsTLSSecret(current, t, labels) {
			return ErrSyncConflict
		}
		action = "update"
		// 保留 UID 和 resourceVersion，写入时同名对象被替换或发生并发更新则拒绝。
		desired = current.DeepCopy()
	}
	if err := authorize(action); err != nil {
		return err
	}
	matches := func(item *corev1.Secret) bool {
		return bytes.Equal(item.Data[corev1.TLSCertKey], []byte(cert.CertPEM)) && bytes.Equal(item.Data[corev1.TLSPrivateKeyKey], []byte(cert.KeyPEM))
	}
	if !create {
		if matches(current) {
			return nil
		}
		if current.Immutable != nil && *current.Immutable {
			return ErrSyncConflict
		}
	}
	desired.Data = map[string][]byte{corev1.TLSCertKey: []byte(cert.CertPEM), corev1.TLSPrivateKeyKey: []byte(cert.KeyPEM)}
	desired.Annotations[certificateDigest] = fmt.Sprintf("%x", sha256.Sum256(desired.Data[corev1.TLSCertKey]))
	var saved *corev1.Secret
	if create {
		saved, err = secrets.Create(ctx, desired, metav1.CreateOptions{})
	} else {
		saved, err = secrets.Update(ctx, desired, metav1.UpdateOptions{})
	}
	if err != nil {
		return clusterSyncError(err)
	}
	if !ownsTLSSecret(saved, t, labels) || !matches(saved) || !create && saved.UID != current.UID {
		return ErrSyncConflict
	}
	return nil
}
