package domainproxy

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"fmt"
	"log/slog"
	"path"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"k8s.io/apimachinery/pkg/util/validation"

	"edo/internal/model"
	"edo/internal/secret"
)

// SyncTarget 的 ID 是独立同步目标的稳定身份，与应用路由、证书内容及续期批次无关。
type SyncTarget struct {
	ID, Kind, HostID, CertPath, KeyPath, AdminURL string
	AdminKey                                      string `json:"-"`
	ClusterID, Namespace, SecretName              string
}

var (
	ErrSyncTarget      = errors.New("请检查证书同步目标配置")
	ErrSyncCertificate = errors.New("证书和私钥不匹配、已失效或域名无效")
	ErrSyncConflict    = errors.New("目标已被占用或托管内容已修改，请核对后重试")
	ErrSyncPermission  = errors.New("没有此命名空间的证书 Secret 操作权限")
	ErrSyncReload      = errors.New("Nginx 校验或重载失败，请核对配置和权限")
	ErrSyncFailed      = errors.New("证书同步失败，请检查目标连接和写入权限")
)

func validSyncPath(value string) bool {
	return directory.MatchString(value) && path.Clean(value) == value && path.Dir(value) != "/" &&
		len(value) <= 1024 && len(path.Base(value)) <= 255 && !strings.HasPrefix(path.Base(value), ".edo-")
}

func ValidateSyncTarget(t SyncTarget) error {
	id, err := uuid.Parse(t.ID)
	if err == nil && id != uuid.Nil && id.String() == t.ID {
		switch t.Kind {
		case "nginx", "host":
			if strings.TrimSpace(t.HostID) != "" && t.CertPath != t.KeyPath && validSyncPath(t.CertPath) && validSyncPath(t.KeyPath) {
				return nil
			}
		case "apisix":
			if Validate(Config{Kind: t.Kind, AdminURL: t.AdminURL, AdminKey: t.AdminKey}) == nil {
				return nil
			}
		case "kubernetes":
			if strings.TrimSpace(t.ClusterID) != "" && len(validation.IsDNS1123Label(t.Namespace)) == 0 && len(validation.IsDNS1123Subdomain(t.SecretName)) == 0 {
				return nil
			}
		}
	}
	slog.Warn("证书同步目标配置校验失败", "err", ErrSyncTarget)
	return ErrSyncTarget
}

// 整理实际证书链及单个私钥，防止把 CA 账户密钥或 PEM 之外的内容写入目标。
func syncMaterial(cert *Certificate) (*Certificate, []string, error) {
	if cert == nil {
		return nil, nil, ErrSyncCertificate
	}
	pair, err := tls.X509KeyPair([]byte(cert.CertPEM), []byte(cert.KeyPEM))
	if err != nil {
		return nil, nil, err
	}
	now := time.Now()
	if pair.Leaf == nil || now.Before(pair.Leaf.NotBefore) || !now.Before(pair.Leaf.NotAfter) || len(pair.Leaf.DNSNames) == 0 {
		return nil, nil, ErrSyncCertificate
	}
	names := make([]string, 0, len(pair.Leaf.DNSNames))
	for _, name := range pair.Leaf.DNSNames {
		name = strings.ToLower(name)
		if len(name) > 253 || !validName(strings.TrimPrefix(name, "*.")) {
			return nil, nil, ErrSyncCertificate
		}
		names = append(names, name)
	}
	slices.Sort(names)
	var chain bytes.Buffer
	for _, der := range pair.Certificate {
		if _, err = x509.ParseCertificate(der); err != nil {
			return nil, nil, err
		}
		if err = pem.Encode(&chain, &pem.Block{Type: "CERTIFICATE", Bytes: der}); err != nil {
			return nil, nil, err
		}
	}
	key, rest := pem.Decode([]byte(cert.KeyPEM))
	if key == nil || len(bytes.TrimSpace(rest)) > 0 || len(key.Headers) > 0 || (key.Type != "PRIVATE KEY" && key.Type != "RSA PRIVATE KEY" && key.Type != "EC PRIVATE KEY") {
		return nil, nil, ErrSyncCertificate
	}
	return &Certificate{CertPEM: chain.String(), KeyPEM: string(pem.EncodeToMemory(key)), ExpiresAt: pair.Leaf.NotAfter.UTC()}, slices.Compact(names), nil
}

// SyncCertificate 单次只处理一个已授权目标，不依赖注册策略，不删除任何目标。
func SyncCertificate(ctx context.Context, t SyncTarget, cert *Certificate, host *model.Host, secrets *secret.Manager, cluster SyncCluster) error {
	if err := ValidateSyncTarget(t); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	material, names, err := syncMaterial(cert)
	if err != nil {
		slog.ErrorContext(ctx, "校验证书同步材料失败", "target_id", t.ID, "err_type", fmt.Sprintf("%T", err))
		return ErrSyncCertificate
	}
	switch t.Kind {
	case "host", "nginx":
		err = syncHost(ctx, t, material, host, secrets)
	case "apisix":
		client := httpClient(true)
		defer client.CloseIdleConnections()
		err = syncAPISIX(ctx, client, t, material, names)
	case "kubernetes":
		err = syncKubernetes(ctx, t, material, cluster)
	}
	if err == nil {
		return nil
	}
	// API 错误正文、SSH 会话内容及上游校验信息均可能含有私钥。
	result := ErrSyncFailed
	switch {
	case errors.Is(err, ErrSyncPermission):
		result = ErrSyncPermission
	case errors.Is(err, ErrConflict), errors.Is(err, ErrSyncConflict):
		result = ErrSyncConflict
	case errors.Is(err, ErrSyncReload):
		result = ErrSyncReload
	}
	slog.ErrorContext(ctx, "同步证书失败", "operation", "certificate_sync", "target_id", t.ID, "kind", t.Kind, "err", result, "err_type", fmt.Sprintf("%T", err))
	return result
}
