package httpapi

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"

	dnsmanager "edo/internal/dns"
)

func TestCertificateMemberRBACAndIsolation(t *testing.T) {
	var deps Dependencies
	f := newOperationsContractFixture(t, func(d *Dependencies, _ *gorm.DB) {
		d.DNS.ConfigureCertificateAccess(d.Access, d.Kubernetes)
		deps = *d
	})
	ctx := t.Context()
	admin, err := deps.Accounts.FindByUsername(ctx, "admin")
	if err != nil {
		t.Fatal(err)
	}
	project, err := deps.Access.CreateProject(ctx, admin, "证书项目", "", admin.DepartmentID)
	if err != nil {
		t.Fatal(err)
	}
	member := func(name string, permissions ...string) *http.Cookie {
		t.Helper()
		u, err := deps.Accounts.CreateUser(ctx, name, name, "correct horse battery staple")
		if err != nil {
			t.Fatal(err)
		}
		role := createRoleForHTTPTest(t, f.router, f.cookie, name, permissions)
		if err = grantProjectRole(ctx, deps.Access, admin, project.ID, u.ID, role); err != nil {
			t.Fatal(err)
		}
		return loginForDepartmentTest(t, f.router, name)
	}
	reader := member("cert-reader", "dns.read")
	creator := member("cert-create", "dns.read", "dns.create")
	editor := member("cert-editor", "dns.read", "dns.update", "dns.execute", "dns.delete")
	stream := &streamBoundaryFixture{router: f.router.(*gin.Engine)}
	account := f.request(t, http.MethodPost, "/api/v1/dns/accounts", map[string]any{"name": "cert-issuer", "provider": "cloudflare", "config": map[string]string{"api_token": "mock-api-token"}}, http.StatusCreated)
	domain := f.request(t, http.MethodPost, "/api/v1/dns/domains", map[string]any{"name": "example.org", "account_id": operationsID(t, account, "account")}, http.StatusCreated)
	root := "/dns/domains/" + operationsID(t, domain, "domain")
	path := root + "/certificates"
	req := func(cookie *http.Cookie, method, url string, body any, want int) dnsmanager.CertificateView {
		t.Helper()
		r := deliveryVariableProjectRequest(t, stream, cookie, method, url, project.ID, body)
		if r.Code != want {
			t.Fatalf("%s %s 返回 %d，期望 %d：%s", method, url, r.Code, want, r.Body.String())
		}
		assertOperationsRedacted(t, r, "mock-api-token", "mock-admin-key", "account_cipher", "certificate_cipher", "admin_cipher", "PRIVATE KEY")
		var view dnsmanager.CertificateView
		if method == http.MethodGet && want == http.StatusOK {
			if err := json.Unmarshal(r.Body.Bytes(), &view); err != nil {
				t.Fatal(err)
			}
		}
		return view
	}
	create := map[string]any{"prefix": "*", "version": 0, "email": "ops@example.org", "accept_terms": true}
	req(reader, http.MethodGet, path, nil, http.StatusOK)
	req(reader, http.MethodPost, path, create, http.StatusForbidden)
	req(editor, http.MethodPut, path, create, http.StatusConflict)
	req(creator, http.MethodPost, path, create, http.StatusNoContent)
	list := req(reader, http.MethodGet, path, nil, http.StatusOK)
	if len(list.Certificates) != 1 || list.Certificates[0].Name != "*.example.org" || len(list.Hosts) != 0 || len(list.Clusters) != 0 {
		t.Fatal("域名只读权限的证书范围有误")
	}
	other := f.request(t, http.MethodGet, "/api/v1"+path, nil, http.StatusOK)
	assertOperationsRedacted(t, other, "ops@example.org", list.Certificates[0].ID)
	id := list.Certificates[0].ID
	edit := map[string]any{"id": id, "version": 1, "prefix": "*", "email": "ops@example.org", "targets": []map[string]any{{"kind": "apisix", "admin_url": "https://gateway.example.org", "admin_key": "mock-admin-key"}}}
	req(creator, http.MethodPost, path, edit, http.StatusConflict)
	req(creator, http.MethodPut, path, edit, http.StatusForbidden)
	req(editor, http.MethodPut, path, edit, http.StatusNoContent)
	req(editor, http.MethodPut, path, edit, http.StatusConflict)
	list = req(reader, http.MethodGet, path, nil, http.StatusOK)
	if len(list.Certificates[0].Targets) != 1 || !list.Certificates[0].Targets[0].HasAdminKey {
		t.Fatal("未保留目标密钥状态")
	}
	req(editor, http.MethodPut, root+"/registration", map[string]any{"enabled": true, "gateway": "nginx", "subdomain": "*", "record_type": "A", "record_value": "192.0.2.1"}, http.StatusForbidden)
	req(reader, http.MethodPut, root+"/registration", map[string]any{"enabled": true}, http.StatusForbidden)
	req(creator, http.MethodPost, path+"/"+id+"/retry", map[string]int{"version": 2}, http.StatusForbidden)
	req(editor, http.MethodPost, path+"/"+id+"/retry", map[string]int{"version": 2}, http.StatusNoContent)
	req(creator, http.MethodDelete, path+"/"+id, map[string]int{"version": 3}, http.StatusForbidden)
	req(editor, http.MethodDelete, path+"/"+id, map[string]int{"version": 3}, http.StatusNoContent)
	if len(req(reader, http.MethodGet, path, nil, http.StatusOK).Certificates) != 0 {
		t.Fatal("证书配置未移除")
	}
}
