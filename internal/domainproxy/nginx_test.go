package domainproxy

import (
	"archive/tar"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/base64"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"math/big"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"edo/internal/model"
	"edo/internal/sshclient"
)

const siteID = "79ef65f3-7ca0-4910-92f7-14812c592ca4"

func demoSite() Site {
	return Site{ID: siteID, Name: "demo.example.test", Upstream: "http://upstream:8081"}
}
func demoConfig() Config {
	return Config{Kind: "nginx", HostID: "remote", ConfigDir: "/etc/nginx/conf.d", Email: "test@example.org", TLS: true}
}

func certificate(t *testing.T, name string) *Certificate {
	t.Helper()
	key, keyPEM, err := generateKey()
	if err != nil {
		t.Fatal(err)
	}
	der, err := signCertificate(&key.PublicKey, name)
	if err != nil {
		t.Fatal(err)
	}
	return &Certificate{CertPEM: string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})), KeyPEM: keyPEM}
}

func signCertificate(public any, name string) ([]byte, error) {
	ca, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, err
	}
	now := time.Now()
	template := &x509.Certificate{SerialNumber: big.NewInt(1), DNSNames: []string{name}, NotBefore: now.Add(-time.Minute), NotAfter: now.Add(3 * 24 * time.Hour)}
	return x509.CreateCertificate(rand.Reader, template, template, public, ca)
}

func TestGatewayValidation(t *testing.T) {
	c, s := demoConfig(), demoSite()
	if Validate(c) != nil || ValidateSite(s) != nil {
		t.Fatal("有效配置应通过")
	}
	for _, bad := range []string{"/", "/etc/../etc", "/etc/nginx;id", "directory", "/etc/nginx\n"} {
		c.ConfigDir = bad
		if Validate(c) == nil {
			t.Errorf("意外接受目录 %q", bad)
		}
	}
	c = Config{Kind: "apisix", AdminKey: "test", AdminURL: "https://10.0.0.8:9180"}
	if Validate(c) != nil {
		t.Fatal("内网 HTTPS 网关必须可用")
	}
	for _, bad := range []string{"http://admin.test", "https://user:pwd@admin.test", "https://127.0.0.1", "https://169.254.169.254", "https://host/other", "https://localhost", "https://host?key=value", "https://[::1]"} {
		c.AdminURL = bad
		if Validate(c) == nil {
			t.Errorf("意外接受管理地址 %q", bad)
		}
	}
	for _, bad := range []string{"*.org", "foo..com", "api;", "demo.example.test\n", "demo.example.test\x00", "'$demo.test"} {
		s.Name = bad
		if ValidateSite(s) == nil {
			t.Errorf("意外接受域名 %q", bad)
		}
	}
	s = demoSite()
	for _, bad := range []string{"https://backend;", "http://user@host", "http://backend/$var", "http://backend:65536", "https://x.com/%00", "https://backend\n", "ftp://backend"} {
		s.Upstream = bad
		if ValidateSite(s) == nil {
			t.Errorf("意外接受上游 %q", bad)
		}
	}
	c, s = demoConfig(), demoSite()
	if err := Apply(t.Context(), c, s, certificate(t, "other.example.test"), nil, nil); !errors.Is(err, errCert) {
		t.Fatal(err)
	}
	if err := Apply(t.Context(), c, s, certificate(t, s.Name), &model.Host{ID: "other"}, nil); !errors.Is(err, errApply) {
		t.Fatal(err)
	}
}

func TestNginxInputFraming(t *testing.T) {
	c, s := demoConfig(), demoSite()
	c.IPv6 = true
	cert := certificate(t, s.Name)
	sudo := sshclient.Bundle{UseSudo: true, SudoPassword: "testing-only"}
	command, reader, err := nginxCommand(c, s, cert, sudo, false)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(command, cert.KeyPEM) || strings.Contains(command, sudo.SudoPassword) {
		t.Fatal("命令行含凭据")
	}
	prefix := make([]byte, len(sudo.SudoPassword)+1)
	if _, err = io.ReadFull(reader, prefix); err != nil || string(prefix) != sudo.SudoPassword+"\n" {
		t.Fatal("sudo 输入分帧失败")
	}
	archive := tar.NewReader(reader)
	files := map[string]string{}
	for {
		h, err := archive.Next()
		if err == io.EOF {
			break
		}
		if err != nil || h.Mode != 0600 || strings.Contains(h.Name, "/") {
			t.Fatalf("文件归档不安全 %v", err)
		}
		data, err := io.ReadAll(archive)
		if err != nil {
			t.Fatal(err)
		}
		files[h.Name] = string(data)
	}
	stem := "edo-" + s.ID
	if len(files) != 3 || files[stem+".key"] != cert.KeyPEM || files[stem+".crt"] != cert.CertPEM || !strings.Contains(files[stem+".conf"], "proxy_pass "+s.Upstream+";") {
		t.Fatal("归档内容不正确")
	}
	if !strings.Contains(files[stem+".conf"], "listen [::]:80;") || !strings.Contains(files[stem+".conf"], "listen [::]:443 ssl;") {
		t.Fatal("AAAA 域名未配置 IPv6 监听")
	}
}

func TestNginxExistingGateway(t *testing.T) {
	image := os.Getenv("EDO_NGINX_TEST_IMAGE")
	if image == "" {
		t.Skip("真实 Nginx 验收需指定本机已有的 EDO_NGINX_TEST_IMAGE")
	}
	c, s := demoConfig(), demoSite()
	var script strings.Builder
	script.WriteString(`mkdir -p /etc/nginx/conf.d
cat >/etc/nginx/nginx.conf <<'CONF'
worker_processes 1;
pid /tmp/nginx.pid;
events {}
http {
  server { listen 8081; return 200 "demo-live"; }
  server { listen 80 default_server; return 200 "default"; }
  include /etc/nginx/conf.d/*.conf;
}
CONF
nginx
fetch() {
  for i in 1 2 3 4 5; do
    if [ "$(wget -q --no-check-certificate -O - "$1")" = "$2" ]; then return 0; fi
    sleep 1
  done
  exit 9
}
`)
	fmt.Fprintf(&script, "f=%s/edo-%s.conf\n", c.ConfigDir, s.ID)
	call := func(cert *Certificate, remove bool, status int) {
		command, stdin, err := nginxCommand(c, s, cert, sshclient.Bundle{}, remove)
		if err != nil {
			t.Fatal(err)
		}
		data, err := io.ReadAll(stdin)
		if err != nil {
			t.Fatal(err)
		}
		fmt.Fprintf(&script, "result=0\nprintf '%%s' '%s' | base64 -d | %s || result=$?\n[ \"$result\" = %d ] || { echo unexpected-status-$result; exit 10; }\n", base64.StdEncoding.EncodeToString(data), command, status)
	}
	cert := certificate(t, s.Name)
	call(cert, false, 0)
	script.WriteString("fetch http://demo.example.test demo-live\nfetch https://demo.example.test demo-live\nfirst=$(sha256sum \"${f%.conf}.crt\")\n")
	call(certificate(t, s.Name), false, 0)
	script.WriteString(`second=$(sha256sum "${f%.conf}.crt")
[ "$first" != "$second" ]
`)
	call(&Certificate{KeyPEM: "invalid", CertPEM: "invalid"}, false, 46)
	script.WriteString(`[ "$(sha256sum "${f%.conf}.crt")" = "$second" ]
nginx -t
`)
	call(nil, true, 0)
	call(nil, true, 0)
	script.WriteString(`[ ! -e "$f" ] && [ ! -e "${f%.conf}.key" ] || exit 11
fetch http://demo.example.test default
echo 'server { listen 80; server_name demo.example.test; return 200 "user"; }' >/etc/nginx/conf.d/other.conf
`)
	call(cert, false, 42)
	script.WriteString(`[ ! -e "$f" ] && [ -e /etc/nginx/conf.d/other.conf ] || exit 12
echo "# developer" >"$f"
`)
	call(nil, true, 42)
	script.WriteString("grep -q developer \"$f\"\n")
	ctx, cancel := context.WithTimeout(t.Context(), 35*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "docker", "run", "--rm", "-i", "--pull", "never", "--network", "none", "--cpus", "1", "--memory", "128m", "--pids-limit", "64", "--user", "0:0", "--add-host", "upstream:127.0.0.1", "--add-host", "demo.example.test:127.0.0.1", "--entrypoint", "sh", image, "-se")
	cmd.Stdin = strings.NewReader(script.String())
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("隔离 Nginx 验收失败 %v %s", err, output)
	}
}
