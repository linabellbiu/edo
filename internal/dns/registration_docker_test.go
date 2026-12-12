package dnsmanager

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"io"
	"net"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"edo/internal/database"
	"edo/internal/model"
	"edo/internal/secret"
	"edo/internal/testutil"
)

// 仅使用配套脚本创建的封闭 Docker 网络、临时数据库和保留测试区域。
func TestApplicationDomainDocker(t *testing.T) {
	if os.Getenv("EDO_DOMAIN_DOCKER_TEST") != "1" {
		t.Skip("由 registration_docker_test.sh 启动 PowerDNS 和 APISIX 后运行")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 80*time.Second)
	defer cancel()
	scope := database.DepartmentScope{DepartmentID: database.DefaultDepartmentID, ProjectID: database.GlobalDefaultProjectID(), UserID: uuid.NewString()}
	user := database.WithDepartmentScope(ctx, scope)
	db := testutil.NewDatabase(t)
	key := make([]byte, 32)
	rand.Read(key)
	manager, err := secret.New(base64.StdEncoding.EncodeToString(key))
	mustDomain(t, err)
	service := NewService(db, manager, NewRegistry())
	readKey := func(name string) string {
		data, err := os.ReadFile("/verify/" + name + ".key")
		mustDomain(t, err)
		if len(data) < 32 {
			t.Fatal("未提供隔离验收密钥")
		}
		return strings.TrimSpace(string(data))
	}
	ip := func(host string) string {
		ips, err := net.DefaultResolver.LookupIP(ctx, "ip4", host)
		mustDomain(t, err)
		if len(ips) != 1 || !ips[0].IsPrivate() {
			t.Fatalf("目标 %s 不在独立验收网络", host)
		}
		return ips[0].String()
	}
	dnsIP, gatewayIP, originIP := ip("pdns"), ip("apisix"), ip("demo")
	account, err := service.CreateProviderAccount(user, scope.UserID, ProviderAccountInput{Name: "EDO 本地验收", Provider: model.DNSProviderPowerDNS, Config: map[string]string{"server_url": "http://pdns:8081", "server_id": "localhost", "api_token": readKey("pdns")}})
	mustDomain(t, err)
	zone, err := service.CreateDomain(user, scope.UserID, DomainInput{AccountID: account.ID, Name: "edo.test"})
	mustDomain(t, err)
	records, err := service.ListRecords(user, zone.ID)
	mustDomain(t, err)
	if len(records) == 0 {
		t.Fatal("权威区域缺少初始化记录")
	}
	t.Log("EDO 已使用加密保存的 PowerDNS 凭据读取隔离区域")
	policy := PolicyInput{Enabled: true, Subdomain: "preview", RecordType: "A", RecordValue: gatewayIP, Gateway: "apisix", AdminURL: "https://apisix:9180", AdminKey: readKey("admin")}
	waitForAPISIXAdmin(t, ctx, policy)
	mustDomain(t, service.SavePolicy(user, zone.ID, policy))
	f := &domainFixture{Controller: NewController(service), ctx: user, domain: zone}
	repo := model.GitRepository{ID: uuid.NewString(), Name: "demo", CreatedBy: scope.UserID}
	f.app = model.Application{ID: uuid.NewString(), ProjectID: scope.ProjectID, DepartmentID: scope.DepartmentID, Name: "Demo", RepositoryID: repo.ID, IsActive: true, CreatedBy: scope.UserID}
	f.host = model.Host{ID: uuid.NewString(), ProjectID: scope.ProjectID, DepartmentID: scope.DepartmentID, Name: "demo", Mode: model.HostModeSSH, Address: originIP, IsActive: true}
	for _, row := range []any{&repo, &f.app, &f.host} {
		mustDomain(t, db.WithContext(user).Create(row).Error)
	}
	release := f.workflowRun(t, "app", 80, "", 80)
	mustDomain(t, db.Model(&release.deploy).Update("status", model.DeploymentRunning).Error)
	if _, err := service.RegisterWorkflowDomain(user, release.run, release.node, release.deploy.WorkflowNodeID, scope.UserID); !errors.Is(err, ErrTaskDeployment) || f.binding(t).ID != "" {
		t.Fatal("运行中的部署不应对外发布")
	}
	mustDomain(t, db.Model(&release.deploy).Update("status", model.DeploymentSucceeded).Error)
	b, err := service.RegisterWorkflowDomain(user, release.run, release.node, release.deploy.WorkflowNodeID, scope.UserID)
	mustDomain(t, err)
	mustDomain(t, f.run(t, b))
	b = f.binding(t)
	if b.Status != "active" || b.Name != "app.preview.edo.test" {
		t.Fatalf("申请未生效 %s %s", b.Status, b.Message)
	}
	// 查询实际权威 DNS 的 UDP 端口，再用返回的地址访问 APISIX 数据面。
	resolver := &net.Resolver{PreferGo: true, Dial: func(ctx context.Context, network, _ string) (net.Conn, error) {
		return (&net.Dialer{Timeout: 2 * time.Second}).DialContext(ctx, network, net.JoinHostPort(dnsIP, "53"))
	}}
	lookup := func(enabled bool) {
		t.Helper()
		ips, err := resolver.LookupIP(ctx, "ip4", b.Name+".")
		var missing *net.DNSError
		if enabled {
			if err != nil || len(ips) != 1 || ips[0].String() != gatewayIP {
				t.Fatalf("权威 A 记录错误 %v %v", ips, err)
			}
		} else if !errors.As(err, &missing) || !missing.IsNotFound {
			t.Fatalf("权威 A 记录仍存在 %v %v", ips, err)
		}
		txt, err := resolver.LookupTXT(ctx, "_edo."+b.Name+".")
		if enabled {
			if err != nil || len(txt) != 1 || txt[0] != "edo-verification="+b.ID {
				t.Fatalf("权威归属标记错误 %v", err)
			}
		} else if !errors.As(err, &missing) || !missing.IsNotFound {
			t.Fatalf("归属标记没有清理 %v", err)
		}
	}
	request := func(want int) {
		t.Helper()
		target := gatewayIP
		if want == 200 {
			ips, err := resolver.LookupIP(ctx, "ip4", b.Name+".")
			if err != nil || len(ips) != 1 || ips[0].String() != gatewayIP {
				t.Fatal("域名解析未指向独立网关")
			}
			target = ips[0].String()
		}
		client := http.Client{Timeout: 3 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
		var status int
		for deadline := time.Now().Add(12 * time.Second); time.Now().Before(deadline); {
			req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+net.JoinHostPort(target, "9080")+"/demo", nil)
			mustDomain(t, err)
			req.Host = b.Name
			res, err := client.Do(req)
			if err == nil {
				body, readErr := io.ReadAll(io.LimitReader(res.Body, 4096))
				res.Body.Close()
				mustDomain(t, readErr)
				status = res.StatusCode
				if status == want && (want != 200 || strings.TrimSpace(string(body)) == "edo-domain-upstream") {
					return
				}
			}
			time.Sleep(250 * time.Millisecond)
		}
		t.Fatalf("网关转发未达到预期 %d，实际状态 %d", want, status)
	}
	lookup(true)
	request(200)
	t.Log("EDO 注册后权威 A、TXT 已生效，访问 APISIX 返回真实 Nginx 上游内容")
	mustDomain(t, service.SavePolicy(user, zone.ID, PolicyInput{Version: 1, Enabled: false}))
	mustDomain(t, f.run(t, b))
	lookup(true)
	request(200)
	t.Log("关闭注册后应用域名继续可用")
	f.change(t, b, true)
	mustDomain(t, f.run(t, b))
	lookup(false)
	request(404)
	after, err := service.ListRecords(user, zone.ID)
	mustDomain(t, err)
	if len(after) != len(records) || f.binding(t).ID != "" {
		t.Fatal("区域或绑定仍有残留")
	}
	t.Log("释放后 A、TXT 和路由已回收，原始区域记录保留")
}

// 容器启动后管理端可能仍在连接 etcd。只重试读取路由，不重放注册或写入操作。
func waitForAPISIXAdmin(t *testing.T, ctx context.Context, policy PolicyInput) {
	t.Helper()
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	client := http.Client{
		Transport:     &http.Transport{DisableKeepAlives: true},
		Timeout:       2 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	ticker := time.NewTicker(250 * time.Millisecond)
	defer ticker.Stop()
	for {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, policy.AdminURL+"/apisix/admin/routes", nil)
		mustDomain(t, err)
		req.Header.Set("X-API-KEY", policy.AdminKey)
		resp, err := client.Do(req)
		if err == nil {
			_ = resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				t.Log("APISIX 管理接口已就绪")
				return
			}
			err = errors.New(resp.Status)
		}
		select {
		case <-ctx.Done():
			t.Fatalf("APISIX 管理接口未就绪: %v", err)
		case <-ticker.C:
		}
	}
}
