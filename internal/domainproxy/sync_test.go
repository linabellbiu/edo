package domainproxy

import (
	"archive/tar"
	"context"
	"errors"
	"io"
	"net/http"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"edo/internal/sshclient"
)

func TestSyncTargetAndMaterial(t *testing.T) {
	target := SyncTarget{ID: siteID, Kind: "host", HostID: "host", CertPath: "/srv/tls/fullchain.crt", KeyPath: "/srv/tls/private/key.pem"}
	if err := ValidateSyncTarget(target); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"/", target.KeyPath, "/etc/private/../tls.pem", "/srv/a;pwd", "/a/b\n", "/a/.edo-state", "file.pem"} {
		bad := target
		bad.CertPath = path
		if err := ValidateSyncTarget(bad); !errors.Is(err, ErrSyncTarget) {
			t.Errorf("意外允许证书路径 %q", path)
		}
	}
	for _, bad := range []SyncTarget{
		{ID: siteID, Kind: "apisix", AdminURL: "http://api.example.test", AdminKey: "x"},
		{ID: siteID, Kind: "kubernetes", ClusterID: "cluster", Namespace: "*", SecretName: "tls"},
		{ID: siteID, Kind: "kubernetes", ClusterID: "cluster", Namespace: "dev", SecretName: "../cert"},
		{ID: siteID, Kind: "unknown"},
	} {
		if err := ValidateSyncTarget(bad); !errors.Is(err, ErrSyncTarget) {
			t.Errorf("意外允许无效的 %s 目标", bad.Kind)
		}
	}
	cert := certificate(t, "*.example.test")
	cert.AccountKey = "sensitive-account-key"
	material, names, err := syncMaterial(cert)
	if err != nil || len(names) != 1 || names[0] != "*.example.test" || material.AccountKey != "" {
		t.Fatal("通配范围或账户密钥隔离异常", err)
	}
	ssh := sshclient.Bundle{UseSudo: true, SudoPassword: "synthetic-password"}
	command, _, err := syncHostCommand(target, material, ssh)
	if err != nil || strings.Contains(command, cert.KeyPEM) || strings.Contains(command, ssh.SudoPassword) {
		t.Fatal("命令包含敏感材料")
	}
	_, stream, err := syncHostCommand(target, material, sshclient.Bundle{})
	if err != nil {
		t.Fatal(err)
	}
	archive := tar.NewReader(stream)
	for range 2 {
		header, err := archive.Next()
		if err != nil || header.Mode != 0600 || (header.Name != "key.pem" && header.Name != "cert.pem") {
			t.Fatal("归档权限无效", err)
		}
		content, err := io.ReadAll(archive)
		if err != nil || strings.Contains(string(content), cert.AccountKey) {
			t.Fatal("混入账户密钥")
		}
	}
	cert.KeyPEM = certificate(t, "other.example.test").KeyPEM
	if err := SyncCertificate(t.Context(), target, cert, nil, nil, nil); !errors.Is(err, ErrSyncCertificate) {
		t.Fatal(err)
	}
}

func syncStandaloneAPISIX(t *testing.T, api adminAPI, c Config, site Site) *Certificate {
	t.Helper()
	ctx := t.Context()
	target := SyncTarget{ID: uuid.NewString(), Kind: "apisix", AdminURL: c.AdminURL, AdminKey: c.AdminKey}
	var cert *Certificate
	for range 2 {
		cert = apisixCertificate(t, "*.example.test")
		if err := SyncCertificate(ctx, target, cert, nil, nil, nil); err != nil {
			t.Fatal(err)
		}
		awaitGateway(t, "独立通配证书", func() error { return verifyAPISIXRoute(site, cert, http.StatusNotFound) })
	}
	if found, err := api.request(ctx, http.MethodGet, "routes/"+target.ID, nil, nil); found || err != nil {
		t.Fatalf("独立证书不应产生路由: %v", err)
	}
	target.ID = uuid.NewString()
	if err := SyncCertificate(ctx, target, cert, nil, nil, nil); !errors.Is(err, ErrSyncConflict) {
		t.Fatalf("未保护同名通配证书: %v", err)
	}
	t.Log("独立 APISIX 通配证书可完成首次同步和续期，未创建路由")
	return cert
}

func TestStandaloneCertificateOverSSH(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 75*time.Second)
	defer cancel()
	id := startNginxFixture(t, ctx)
	awaitGateway(t, "现有 Nginx", func() error {
		_, err := probeNginx(ctx, id, "legacy.example.test", nil)
		return err
	})
	check := func(script string) {
		t.Helper()
		if err := exec.CommandContext(ctx, "docker", "exec", id, "sh", "-ec", script).Run(); err != nil {
			t.Fatal(err)
		}
	}
	c, s := demoConfig(), demoSite()
	first, second := apisixCertificate(t, "*.example.test"), apisixCertificate(t, "*.example.test")
	target := SyncTarget{ID: uuid.NewString(), Kind: "host", HostID: c.HostID, CertPath: "/etc/nginx/edo.d/server.crt", KeyPath: "/etc/nginx/keys/server.key"}
	nginx := target
	nginx.Kind = "nginx"
	other := target
	other.ID = uuid.NewString()
	other.CertPath = "/etc/nginx/edo.d/other.crt"
	other.KeyPath = "/etc/nginx/keys/symlink"
	newPair := SyncTarget{ID: uuid.NewString(), Kind: "nginx", HostID: c.HostID, CertPath: "/etc/nginx/keys/new.crt", KeyPath: "/etc/nginx/keys/new.key"}
	host, secrets := nginxSSHFixture(t, ctx, id, c, s, first, target, nginx, other, newPair)
	check("mkdir -p /etc/nginx/keys")
	sync := func(destination SyncTarget, cert *Certificate) error {
		return SyncCertificate(ctx, destination, cert, host, secrets, nil)
	}
	if err := sync(target, first); err != nil {
		t.Fatal(err)
	}
	check("test $(stat -c %a /etc/nginx/keys/server.key) = 600; ln -s /etc/nginx/keys/server.key /etc/nginx/keys/symlink")
	if err := sync(other, second); !errors.Is(err, ErrSyncConflict) {
		t.Fatalf("不允许跟随符号链接: %v", err)
	}
	check("test ! -e /etc/nginx/edo.d/other.crt; echo 'server { listen 443 ssl; server_name demo.example.test; ssl_certificate /etc/nginx/edo.d/server.crt; ssl_certificate_key /etc/nginx/keys/server.key; return 200 standalone; }' >/etc/nginx/edo.d/standalone.conf")
	if err := sync(nginx, second); err != nil {
		t.Fatal(err)
	}
	expectSecond := func() {
		t.Helper()
		awaitGateway(t, "独立 Nginx 证书", func() error {
			body, err := probeNginx(ctx, id, s.Name, second)
			if err != nil {
				return err
			}
			if body != "standalone" {
				return errors.New("上游响应不符")
			}
			return nil
		})
	}
	expectSecond()
	check("cd /etc/nginx; sha256sum edo.d/server.crt keys/server.key edo.d/.edo-tls-*.sha256 >/tmp/prior; echo invalid >edo.d/broken.conf")
	if err := sync(nginx, first); !errors.Is(err, ErrSyncReload) {
		t.Fatalf("未报告校验失败: %v", err)
	}
	if err := sync(newPair, first); !errors.Is(err, ErrSyncReload) {
		t.Fatalf("新建时未报告校验失败: %v", err)
	}
	check("cd /etc/nginx; test ! -e keys/new.crt; test ! -e keys/new.key; rm edo.d/broken.conf; sha256sum -c /tmp/prior; nginx -t; mv /tmp/gateway.pid /tmp/saved.pid")
	if err := sync(nginx, first); !errors.Is(err, ErrSyncReload) {
		t.Fatalf("未报告重载失败: %v", err)
	}
	check("cd /etc/nginx; mv /tmp/saved.pid /tmp/gateway.pid; sha256sum -c /tmp/prior; echo operator >>keys/server.key")
	expectSecond()
	if err := sync(target, first); !errors.Is(err, ErrSyncConflict) {
		t.Fatalf("未保护手工修改: %v", err)
	}
	check("grep -q operator /etc/nginx/keys/server.key")
}
