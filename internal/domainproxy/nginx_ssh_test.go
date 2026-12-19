package domainproxy

import (
	"bufio"
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/subtle"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"

	"edo/internal/hostcredential"
	"edo/internal/model"
	"edo/internal/secret"
	"edo/internal/sshclient"
)

// 网关与上游是两个独立的 Nginx 进程，只能通过容器内的回环地址通信。
const nginxFixtureScript = `set -eu
cat >/tmp/backend.conf <<'CONF'
worker_processes 1;
pid /tmp/backend.pid;
events {}
http {
    server {
        listen 127.0.0.1:8081;
        return 200 "$host|$http_x_forwarded_proto|$request_uri";
    }
}
CONF
nginx -c /tmp/backend.conf
mkdir /etc/nginx/edo.d
cat >/etc/nginx/nginx.conf <<'CONF'
worker_processes 1;
pid /tmp/gateway.pid;
events {}
http {
    server { listen 80 default_server; server_name legacy.example.test; return 200 "legacy"; }
    include /etc/nginx/edo.d/*.conf;
}
CONF
exec nginx -g 'daemon off;'`

func startNginxFixture(t *testing.T, ctx context.Context) string {
	t.Helper()
	image := os.Getenv("EDO_NGINX_TEST_IMAGE")
	if image == "" {
		t.Skip("真实 Nginx 验收需指定本机已有的 EDO_NGINX_TEST_IMAGE")
	}
	cmd := exec.CommandContext(ctx, "docker", "run", "--rm", "-d", "--pull", "never", "--network", "none", "--memory", "128m", "--cpus", "1", "--pids-limit", "64", "--user", "0:0", "--add-host", "upstream:127.0.0.1", "--entrypoint", "sh", image, "-c", nginxFixtureScript)
	raw, err := cmd.Output()
	if err != nil {
		t.Fatalf("无法启动独立测试网关: %v", err)
	}
	id := strings.TrimSpace(string(raw))
	if len(id) != 64 {
		t.Fatal("测试容器未返回完整 ID")
	}
	t.Cleanup(func() {
		cleanup, stop := context.WithTimeout(context.Background(), 10*time.Second)
		defer stop()
		if err := exec.CommandContext(cleanup, "docker", "rm", "-f", id).Run(); err != nil {
			t.Errorf("临时网关回收失败: %v", err)
		}
	})
	return id
}

func TestNginxExistingGatewaySSH(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 75*time.Second)
	defer cancel()
	id := startNginxFixture(t, ctx)
	check := func(command string) {
		t.Helper()
		if err := exec.CommandContext(ctx, "docker", "exec", id, "sh", "-ec", command).Run(); err != nil {
			t.Fatalf("隔离网关文件检查失败: %v", err)
		}
	}
	expect := func(host string, cert *Certificate, want string) {
		t.Helper()
		limit := time.Now().Add(8 * time.Second)
		for {
			body, err := probeNginx(ctx, id, host, cert)
			if err == nil && body == want {
				return
			}
			if time.Now().After(limit) || ctx.Err() != nil {
				t.Fatalf("网关响应不符 host=%s tls=%t got=%q want=%q err=%v", host, cert != nil, body, want, err)
			}
			time.Sleep(100 * time.Millisecond)
		}
	}
	c, s := demoConfig(), demoSite()
	c.ConfigDir = "/etc/nginx/edo.d"
	first, second := certificate(t, s.Name), certificate(t, s.Name)
	host, secrets := nginxSSHFixture(t, ctx, id, c, s, first)
	expect("legacy.example.test", nil, "legacy")
	var previous *pem.Block
	for i, cert := range []*Certificate{first, second} {
		if err := Apply(ctx, c, s, cert, host, secrets); err != nil {
			t.Fatal(err)
		}
		// Nginx 异步重载时旧进程可能仍在接收连接。只允许上一次证书导致的握手失败，
		// 不重试已发出的 HEAD，不用 GET 预热，等待重载和请求共用一个截止时间。
		start := time.Now()
		headCtx, stop := context.WithTimeout(ctx, nginxProbeTimeout)
		body, err := probeNginxRequest(headCtx, id, s.Name, cert, http.MethodHead)
		for previous != nil && headCtx.Err() == nil {
			failed, ok := errors.AsType[*tls.CertificateVerificationError](err)
			if !ok || len(failed.UnverifiedCertificates) == 0 || !bytes.Equal(failed.UnverifiedCertificates[0].Raw, previous.Bytes) {
				break
			}
			time.Sleep(50 * time.Millisecond)
			body, err = probeNginxRequest(headCtx, id, s.Name, cert, http.MethodHead)
		}
		stop()
		elapsed := time.Since(start)
		if err != nil || body != "" || elapsed >= nginxProbeTimeout {
			t.Fatalf("第 %d 次应用后 HTTPS HEAD 异常 耗时=%s 响应体字节=%d err=%v", i+1, elapsed, len(body), err)
		}
		t.Logf("第 %d 次应用后 HTTPS HEAD 200 证书匹配 响应体为空 耗时=%s", i+1, elapsed)
		previous, _ = pem.Decode([]byte(cert.CertPEM))
		expect(s.Name, nil, s.Name+"|http|/demo?q=1")
		expect(s.Name, cert, s.Name+"|https|/demo?q=1")
		expect("legacy.example.test", nil, "legacy")
	}
	check(`cd /etc/nginx/edo.d; test "$(stat -c %a edo-*.key)" = 600; nginx -t`)
	// 管理员改动后拒绝覆盖与删除。恢复原文后正常释放。
	check(`cd /etc/nginx/edo.d; printf '# operator\n' >>edo-` + s.ID + `.conf`)
	if err := Apply(ctx, c, s, first, host, secrets); !errors.Is(err, ErrConflict) {
		t.Fatalf("未保护人工改写: %v", err)
	}
	if err := Remove(ctx, c, s, host, secrets); !errors.Is(err, ErrConflict) {
		t.Fatalf("误删人工改写: %v", err)
	}
	check(`cd /etc/nginx/edo.d; grep -q '^# operator$' edo-*.conf; sed -i '$d' edo-*.conf`)
	for range 2 {
		if err := Remove(ctx, c, s, host, secrets); err != nil {
			t.Fatal(err)
		}
	}
	check(`cd /etc/nginx/edo.d; test -z "$(ls -A)"; nginx -t`)
	expect(s.Name, nil, "legacy")
	check(`echo 'server { listen 80; server_name demo.example.test; return 200 "external"; }' >/etc/nginx/edo.d/old.conf; nginx -t; nginx -s reload`)
	expect(s.Name, nil, "external")
	if err := Apply(ctx, c, s, second, host, secrets); !errors.Is(err, ErrConflict) {
		t.Fatalf("同名站点未受保护: %v", err)
	}
	if err := Remove(ctx, c, s, host, secrets); err != nil {
		t.Fatal(err)
	}
	check(`cd /etc/nginx/edo.d; test "$(ls -A)" = old.conf; nginx -t`)
	expect(s.Name, nil, "external")
	expect("legacy.example.test", nil, "legacy")
}

// 只接受本用例新生成的回环 SSH 身份和已核验的命令。实际命令仅在临时容器内执行。
func nginxSSHFixture(t *testing.T, ctx context.Context, id string, c Config, s Site, cert *Certificate, targets ...SyncTarget) (*model.Host, *secret.Manager) {
	t.Helper()
	password := rand.Text()
	cfg := &ssh.ServerConfig{PasswordCallback: func(meta ssh.ConnMetadata, value []byte) (*ssh.Permissions, error) {
		if meta.User() != "fixture" || subtle.ConstantTimeCompare(value, []byte(password)) != 1 {
			return nil, errors.New("临时网关认证失败")
		}
		return nil, nil
	}}
	_, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := ssh.NewSignerFromKey(key)
	if err != nil {
		t.Fatal(err)
	}
	cfg.AddHostKey(signer)
	encryptionKey := make([]byte, 32)
	if _, err := rand.Read(encryptionKey); err != nil {
		t.Fatal(err)
	}
	secrets, err := secret.New(base64.StdEncoding.EncodeToString(encryptionKey))
	if err != nil {
		t.Fatal(err)
	}
	bundle := sshclient.Bundle{Password: password}
	data, err := json.Marshal(bundle)
	if err != nil {
		t.Fatal(err)
	}
	encrypted, err := secrets.Encrypt(string(data), hostcredential.AAD(c.HostID))
	if err != nil {
		t.Fatal(err)
	}
	allowed := map[string]bool{}
	for _, remove := range []bool{false, true} {
		command, _, err := nginxCommand(c, s, cert, bundle, remove)
		if err != nil {
			t.Fatal(err)
		}
		allowed[command] = true
	}
	for _, target := range targets {
		if err := ValidateSyncTarget(target); err != nil {
			t.Fatal(err)
		}
		command, _, err := syncHostCommand(target, cert, bundle)
		if err != nil {
			t.Fatal(err)
		}
		allowed[command] = true
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		for {
			raw, err := listener.Accept()
			if err != nil {
				return
			}
			serveNginxSSH(ctx, raw, cfg, id, allowed)
		}
	}()
	t.Cleanup(func() {
		listener.Close()
		select {
		case <-stopped:
		case <-time.After(5 * time.Second):
			t.Error("测试 SSH 会话未结束")
		}
	})
	return &model.Host{ID: c.HostID, Mode: model.HostModeSSH, IsActive: true, Address: "127.0.0.1", SSHPort: listener.Addr().(*net.TCPAddr).Port, SSHUsername: "fixture", SSHHostKeyFingerprint: ssh.FingerprintSHA256(signer.PublicKey()), SSHCredentialCiphertext: encrypted}, secrets
}

func serveNginxSSH(ctx context.Context, raw net.Conn, cfg *ssh.ServerConfig, id string, allowed map[string]bool) {
	defer raw.Close()
	stop := context.AfterFunc(ctx, func() { _ = raw.Close() })
	defer stop()
	_ = raw.SetDeadline(time.Now().Add(12 * time.Second))
	conn, channels, requests, err := ssh.NewServerConn(raw, cfg)
	if err != nil {
		return
	}
	defer conn.Close()
	go ssh.DiscardRequests(requests)
	incoming, ok := <-channels
	if !ok || incoming.ChannelType() != "session" {
		return
	}
	ch, events, err := incoming.Accept()
	if err != nil {
		return
	}
	defer ch.Close()
	req, ok := <-events
	var payload struct{ Command string }
	if !ok || req.Type != "exec" || ssh.Unmarshal(req.Payload, &payload) != nil || !allowed[payload.Command] {
		return
	}
	_ = req.Reply(true, nil)
	cmd := exec.CommandContext(ctx, "docker", "exec", "-i", id, "sh", "-c", payload.Command)
	cmd.Stdin = ch
	var code uint32
	if err := cmd.Run(); err != nil {
		code = 1
		if e, ok := errors.AsType[*exec.ExitError](err); ok && (e.ExitCode() == 42 || e.ExitCode() == 46 || e.ExitCode() == 47) {
			code = uint32(e.ExitCode())
		}
	}
	_, _ = ch.SendRequest("exit-status", false, ssh.Marshal(struct{ Code uint32 }{code}))
}

const nginxProbeTimeout = 3 * time.Second

func probeNginx(ctx context.Context, id, host string, cert *Certificate) (string, error) {
	return probeNginxRequest(ctx, id, host, cert, http.MethodGet)
}

// nc 只转发容器内回环端口的字节，客户端实际校验本次临时证书和 SNI 域名。
func probeNginxRequest(ctx context.Context, id, host string, cert *Certificate, method string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, nginxProbeTimeout)
	defer cancel()
	port := "80"
	scheme := "http"
	if cert != nil {
		port = "443"
		scheme = "https"
	}
	raw, peer := net.Pipe()
	defer peer.Close()
	defer raw.Close()
	deadline, _ := ctx.Deadline()
	_ = raw.SetDeadline(deadline)
	cmd := exec.CommandContext(ctx, "docker", "exec", "-i", id, "nc", "127.0.0.1", port)
	cmd.Stdin, cmd.Stdout = peer, peer
	if err := cmd.Start(); err != nil {
		return "", err
	}
	defer func() { _ = raw.Close(); _ = cmd.Wait() }()
	var rw io.ReadWriter = raw
	if cert != nil {
		roots := x509.NewCertPool()
		if !roots.AppendCertsFromPEM([]byte(cert.CertPEM)) {
			return "", errors.New("测试证书无效")
		}
		client := tls.Client(raw, &tls.Config{ServerName: host, RootCAs: roots, MinVersion: tls.VersionTLS12})
		if err := client.HandshakeContext(ctx); err != nil {
			return "", err
		}
		rw = client
	}
	req, err := http.NewRequestWithContext(ctx, method, scheme+"://"+host+"/demo?q=1", nil)
	if err != nil {
		return "", err
	}
	req.Close = true
	if err := req.Write(rw); err != nil {
		return "", err
	}
	// HEAD 可以带有 GET 的 Content-Length。按请求方法解析消息边界，不等待连接 EOF。
	reader := bufio.NewReader(rw)
	res, err := http.ReadResponse(reader, req)
	if err != nil {
		return "", err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return "", errors.New(res.Status)
	}
	if method == http.MethodHead && (res.Body != http.NoBody || reader.Buffered() > 0) {
		return "", errors.New("HEAD 响应头后有多余数据")
	}
	body, err := io.ReadAll(io.LimitReader(res.Body, 1024))
	return string(body), err
}
