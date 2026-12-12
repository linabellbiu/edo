package domainproxy

import (
	"bytes"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
)

// 由 apisix_docker_test.sh 在独立的 Compose 网络内调用，无需访问已有网关。
func TestAPISIXDocker(t *testing.T) {
	if os.Getenv("EDO_APISIX_DOCKER_TEST") != "1" {
		t.Skip("通过 sh internal/domainproxy/apisix_docker_test.sh 启动容器验收")
	}
	key, err := os.ReadFile("/verify/admin.key")
	if err != nil {
		t.Fatal(err)
	}
	c := Config{Kind: "apisix", TLS: true, AdminURL: "https://apisix:9180", AdminKey: strings.TrimSpace(string(key)), Email: "verify@example.test"}
	s := demoSite()
	s.Upstream = apisixTestUpstream(t, s.Name)
	ctx := t.Context()
	client := httpClient(true)
	defer client.CloseIdleConnections()
	api := adminAPI{client: client, base: c.AdminURL + "/apisix/admin/", key: c.AdminKey, site: s}
	awaitGateway(t, "管理端 HTTPS", func() error {
		return api.verifyList(ctx, "routes", false)
	})
	wildcard := syncStandaloneAPISIX(t, api, c, s)
	checkSite := func(cert *Certificate) {
		t.Helper()
		if err := Apply(ctx, c, s, cert, nil, nil); err != nil {
			t.Fatal(err)
		}
		awaitGateway(t, "HTTP 上游", func() error { return verifyAPISIXRoute(s, nil, http.StatusOK) })
		awaitGateway(t, "HTTPS 证书及上游", func() error { return verifyAPISIXRoute(s, cert, http.StatusOK) })
	}
	checkSite(apisixCertificate(t, s.Name))
	t.Log("HTTP 和 HTTPS 均已转发至测试服务")
	second := apisixCertificate(t, s.Name)
	checkSite(second)
	t.Log("换证后在新的 TLS 连接上确认了证书原文")
	other := s
	other.ID = uuid.NewString()
	if err := Apply(ctx, c, other, second, nil, nil); !errors.Is(err, ErrConflict) {
		t.Fatalf("同名冲突未被拦截: %v", err)
	}
	if err := verifyAPISIXRoute(s, second, http.StatusOK); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := Remove(ctx, c, s, nil, nil); err != nil {
			t.Fatal(err)
		}
	}
	for _, kind := range []string{"routes", "ssls"} {
		if err := api.verifyList(ctx, kind, true); err != nil {
			t.Fatal(err)
		}
	}
	awaitGateway(t, "释放后不再转发", func() error { return verifyAPISIXRoute(s, nil, http.StatusNotFound) })
	awaitGateway(t, "释放后保留独立通配证书", func() error { return verifyAPISIXRoute(s, wildcard, http.StatusNotFound) })
	t.Log("同名申请被拦截，重复释放后路由和证书均已清理")
	// 模拟管理员手工创建的同名配置。即使 ID 恰好相同，也不能覆盖或删除。
	path := "routes/" + s.ID
	payload := map[string]any{"host": s.Name, "uri": "/*", "plugins": map[string]any{"redirect": map[string]any{"http_to_https": true}}}
	if ok, err := api.request(ctx, http.MethodPut, path, payload, nil); err != nil || !ok {
		t.Fatalf("创建未托管路由失败: %v", err)
	}
	if err := Apply(ctx, c, s, second, nil, nil); !errors.Is(err, ErrConflict) {
		t.Fatalf("未保护手工路由: %v", err)
	}
	if err := Remove(ctx, c, s, nil, nil); !errors.Is(err, ErrConflict) {
		t.Fatalf("误删手工路由: %v", err)
	}
	var saved apiItem
	if ok, err := api.request(ctx, http.MethodGet, path, nil, &saved); err != nil || !ok || saved.Value.Host != s.Name || api.owned(saved, "routes") {
		t.Fatal("手工路由已改变")
	}
	t.Log("同标识未托管路由未被覆盖或删除")
}

func awaitGateway(t *testing.T, operation string, check func() error) {
	t.Helper()
	deadline := time.Now().Add(16 * time.Second)
	for {
		err := check()
		if err == nil {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("%s 未就绪: %v", operation, err)
		}
		time.Sleep(250 * time.Millisecond)
	}
}

func apisixTestUpstream(t *testing.T, name string) string {
	t.Helper()
	addresses, err := net.InterfaceAddrs()
	if err != nil {
		t.Fatal(err)
	}
	for _, addr := range addresses {
		ip, ok := addr.(*net.IPNet)
		if !ok || ip.IP.To4() == nil || !ip.IP.IsGlobalUnicast() {
			continue
		}
		listener, err := net.Listen("tcp4", net.JoinHostPort(ip.IP.String(), "0"))
		if err != nil {
			t.Fatal(err)
		}
		srv := &http.Server{ReadHeaderTimeout: 3 * time.Second, Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Host != name || r.URL.RequestURI() != "/probe?q=1" {
				http.Error(w, "unexpected", http.StatusBadRequest)
				return
			}
			_, _ = w.Write([]byte("edo-demo"))
		})}
		t.Cleanup(func() { _ = srv.Close() })
		go func() { _ = srv.Serve(listener) }()
		return "http://" + listener.Addr().String()
	}
	t.Fatal("隔离容器缺少上游地址")
	return ""
}

func apisixCertificate(t *testing.T, name string) *Certificate {
	t.Helper()
	key, keyPEM, err := generateKey()
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	template := &x509.Certificate{SerialNumber: big.NewInt(now.UnixNano()), DNSNames: []string{name}, NotBefore: now.Add(-time.Minute), NotAfter: now.Add(24 * time.Hour)}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	return &Certificate{CertPEM: string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})), KeyPEM: keyPEM}
}

func verifyAPISIXRoute(s Site, cert *Certificate, status int) error {
	base := "http://apisix:9080"
	transport := &http.Transport{DisableKeepAlives: true}
	var raw []byte
	if cert != nil {
		base = "https://apisix:9443"
		block, _ := pem.Decode([]byte(cert.CertPEM))
		raw = block.Bytes
		roots := x509.NewCertPool()
		roots.AppendCertsFromPEM([]byte(cert.CertPEM))
		transport.TLSClientConfig = &tls.Config{ServerName: s.Name, RootCAs: roots}
	}
	req, err := http.NewRequest(http.MethodGet, base+"/probe?q=1", nil)
	if err != nil {
		return err
	}
	req.Host = s.Name
	cl := &http.Client{Transport: transport, Timeout: 2 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := cl.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 128))
	if err != nil {
		return err
	}
	if resp.StatusCode != status || status == http.StatusOK && string(body) != "edo-demo" {
		return fmt.Errorf("数据面响应不符，状态 %d", resp.StatusCode)
	}
	if cert != nil && (resp.TLS == nil || len(resp.TLS.PeerCertificates) == 0 || !bytes.Equal(resp.TLS.PeerCertificates[0].Raw, raw)) {
		return errors.New("实际使用的证书未更新")
	}
	return nil
}
