package domainproxy

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

func TestAPISIXAdminWorkflow(t *testing.T) {
	s := demoSite()
	c := Config{Kind: "apisix", TLS: true, AdminKey: "integration-only"}
	var mu sync.Mutex
	items := map[string]map[string]any{}
	var mutations int
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		if r.Header.Get("X-API-KEY") != c.AdminKey {
			w.WriteHeader(401)
			return
		}
		endpoint := strings.TrimPrefix(r.URL.Path, "/apisix/admin/")
		kind, id, _ := strings.Cut(endpoint, "/")
		if kind != "ssls" && kind != "routes" {
			http.NotFound(w, r)
			return
		}
		response := json.NewEncoder(w)
		if id == "" {
			if r.Method != http.MethodGet || r.URL.Query().Get("page") != "1" || r.URL.Query().Get("page_size") != "100" {
				w.WriteHeader(400)
				return
			}
			list := []map[string]any{}
			for path, item := range items {
				if strings.HasPrefix(path, kind+"/") {
					list = append(list, map[string]any{"key": "/apisix/" + path, "value": item})
				}
			}
			_ = response.Encode(map[string]any{"list": list, "total": len(list)})
			return
		}
		if id != s.ID {
			w.WriteHeader(400)
			return
		}
		switch r.Method {
		case http.MethodGet:
			if items[endpoint] == nil {
				w.WriteHeader(404)
				return
			}
		case http.MethodPut:
			var body map[string]any
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				w.WriteHeader(400)
				return
			}
			mutations++
			body["id"] = id
			items[endpoint] = body
			w.WriteHeader(201)
		case http.MethodDelete:
			mutations++
			delete(items, endpoint)
			w.WriteHeader(200)
			return
		default:
			w.WriteHeader(400)
			return
		}
		_ = response.Encode(map[string]any{"key": "/apisix/" + endpoint, "value": items[endpoint]})
	}))
	defer server.Close()
	c.AdminURL = server.URL
	apply := func(cert *Certificate) error { return apisix(t.Context(), server.Client(), c, s, cert, false) }
	remove := func() error { return apisix(t.Context(), server.Client(), c, s, nil, true) }
	cert := certificate(t, s.Name)
	if err := apply(cert); err != nil {
		t.Fatal(err)
	}
	cert = certificate(t, s.Name)
	if err := apply(cert); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	route := items["routes/"+s.ID]
	ssl := items["ssls/"+s.ID]
	node := route["upstream"].(map[string]any)["nodes"].([]any)[0].(map[string]any)
	if route["host"] != s.Name || route["uri"] != "/*" || node["host"] != "upstream" || node["port"] != float64(8081) || ssl["key"] != cert.KeyPEM || ssl["cert"] != cert.CertPEM {
		t.Error("路由目标或续期后的证书内容不符")
	}
	mu.Unlock()
	if err := remove(); err != nil {
		t.Fatal(err)
	}
	if err := remove(); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	if len(items) != 0 || mutations != 6 {
		t.Error("重复释放不得再次删除")
	}
	items["routes/existing"] = map[string]any{"id": "existing", "hosts": []string{s.Name}}
	mu.Unlock()
	if err := apply(cert); !errors.Is(err, ErrConflict) {
		t.Fatal("不得接管同名域名", err)
	}
	mu.Lock()
	delete(items, "routes/existing")
	items["ssls/other"] = map[string]any{"id": "other", "snis": []string{s.Name}}
	mu.Unlock()
	if err := apply(cert); !errors.Is(err, ErrConflict) {
		t.Fatal("不得接管同名证书", err)
	}
	mu.Lock()
	items["routes/"+s.ID] = map[string]any{"id": s.ID, "host": s.Name}
	mu.Unlock()
	if err := remove(); !errors.Is(err, ErrConflict) {
		t.Fatal("不得删除标记丢失的路由", err)
	}
	mu.Lock()
	defer mu.Unlock()
	if mutations != 6 || len(items) != 2 {
		t.Error("不属于当前绑定的配置已被修改")
	}
}

func TestAPISIXAuthenticationFailureAndRedirect(t *testing.T) {
	for _, status := range []int{401, 302, 404, 500} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/redirected" {
					t.Error("网关请求不能跟随重定向")
				}
				w.Header().Set("Location", "/redirected")
				w.WriteHeader(status)
				_, _ = w.Write([]byte("secret-detail"))
			}))
			defer server.Close()
			client := server.Client()
			client.CheckRedirect = httpClient(true).CheckRedirect
			for _, remove := range []bool{false, true} {
				err := apisix(t.Context(), client, Config{AdminURL: server.URL, AdminKey: "synthetic-secret"}, demoSite(), nil, remove)
				if err == nil || strings.Contains(err.Error(), "secret") {
					t.Fatal("管理端错误不得误报成功或泄露响应正文和密钥")
				}
			}
		})
	}
}

func TestAPISIXEmptyResourceLists(t *testing.T) {
	for _, tc := range []struct {
		body  string
		valid bool
	}{
		{`{"total":0,"list":[]}`, true},
		{`{"total":0,"list":{}}`, true},
		{`{"total":1,"list":{}}`, false},
		{`{"total":0,"list":{"other":{}}}`, false},
		{`{"total":0,"list":null}`, false},
		{`{"total":0}`, false},
		{`{"list":[]}`, false},
	} {
		t.Run(tc.body, func(t *testing.T) {
			server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				_, _ = w.Write([]byte(tc.body))
			}))
			defer server.Close()
			a := adminAPI{client: server.Client(), base: server.URL + "/", site: demoSite()}
			if err := a.verifyList(t.Context(), "routes", false); (err == nil) != tc.valid {
				t.Fatalf("列表完整性校验有误: %v", err)
			}
		})
	}
}
