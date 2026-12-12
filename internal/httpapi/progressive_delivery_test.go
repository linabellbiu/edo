package httpapi

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"edo/internal/database"
	jsonpatch "gopkg.in/evanphx/json-patch.v4"
)

func TestProgressiveDeliveryHelmVersionDryRunConflictAndAudit(t *testing.T) {
	var reads, previews, writes atomic.Int32
	const release = `{"apiVersion":"helm.toolkit.fluxcd.io/v2","kind":"HelmRelease","metadata":{"name":"demo","namespace":"default","uid":"uid-1","generation":2,"resourceVersion":"3","annotations":{"secret":"hidden-secret"}},"spec":{"chart":{"spec":{"chart":"api","version":"2.0.0","sourceRef":{"kind":"HelmRepository","name":"release"}}},"values":{"token":"hidden-secret"}},"status":{"observedGeneration":2,"conditions":[{"type":"Ready","status":"True","message":"hidden-secret"}],"history":[{"chartVersion":"2.0.0","status":"deployed"}]}}`
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		base := "/apis/helm.toolkit.fluxcd.io/v2/namespaces/default/helmreleases"
		switch r.URL.Path {
		case "/version":
			fmt.Fprint(w, `{"gitVersion":"v1.35.5"}`)
		case base:
			fmt.Fprintf(w, `{"apiVersion":"helm.toolkit.fluxcd.io/v2","kind":"HelmReleaseList","metadata":{"resourceVersion":"4"},"items":[%s]}`, release)
		case base + "/demo":
			if r.Method == "GET" {
				reads.Add(1)
				fmt.Fprint(w, release)
				return
			}
			if r.Method != "PATCH" {
				t.Errorf("unexpected method %s", r.Method)
				w.WriteHeader(405)
				return
			}
			if r.URL.Query().Get("dryRun") == "All" {
				previews.Add(1)
			} else {
				writes.Add(1)
			}
			raw, _ := io.ReadAll(r.Body)
			patch, err := jsonpatch.DecodePatch(raw)
			if err != nil {
				t.Error(err)
				w.WriteHeader(400)
				return
			}
			result, err := patch.Apply([]byte(release))
			if err != nil {
				t.Error(err)
				w.WriteHeader(400)
				return
			}
			_, _ = w.Write(result)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()
	router, cleanup := newAuthTestRouter(t)
	defer cleanup()
	admin := loginForDepartmentTest(t, router, "admin")
	created := performJSONRequest(t, router, http.MethodPost, "/api/v1/kubernetes/clusters", map[string]any{"name": "helm-test", "mode": "kubeconfig", "default_namespace": "default", "kubeconfig": kubeconfigForHTTPTest(server)}, admin)
	var identity struct{ Cluster struct{ ID string } }
	if created.Code != 201 || json.Unmarshal(created.Body.Bytes(), &identity) != nil {
		t.Fatal(created.Code, created.Body.String())
	}
	role := createRoleForHTTPTest(t, router, admin, "helm-reader", []string{"kubernetes.helm.read"})
	createUserForHTTPTest(t, router, admin, "helm-reader", database.DefaultDepartmentID, []string{role})
	reader := loginForDepartmentTest(t, router, "helm-reader")
	path := "/api/v1/deployments/clusters/" + identity.Cluster.ID + "/helmreleases"
	foreign := performJSONRequest(t, router, http.MethodGet, path+"?namespace=default&project_id=00000000-0000-0000-0000-000000000099", nil, reader)
	if foreign.Code != http.StatusForbidden || reads.Load() != 0 {
		t.Fatalf("未拒绝跨项目访问 %d %s", foreign.Code, foreign.Body.String())
	}
	response := performJSONRequest(t, router, http.MethodGet, path+"?namespace=default", nil, reader)
	if response.Code != 200 || strings.Contains(response.Body.String(), "hidden-secret") || !strings.Contains(response.Body.String(), `"version":"2.0.0"`) {
		t.Fatal(response.Code, response.Body.String())
	}
	change := map[string]string{"uid": "uid-1", "resource_version": "3", "action": "version", "version": "2.1.0"}
	response = performJSONRequest(t, router, http.MethodPatch, path+"/demo?namespace=default", change, reader)
	if response.Code != 403 || reads.Load() != 0 || previews.Load() != 0 || writes.Load() != 0 {
		t.Fatal("只读身份触发发布", response.Code, response.Body.String())
	}
	response = performJSONRequest(t, router, http.MethodPost, path+"/demo/preview?namespace=default", change, admin)
	if response.Code != 200 || !strings.Contains(response.Body.String(), `"version":"2.1.0"`) || strings.Contains(response.Body.String(), "hidden-secret") || previews.Load() != 1 || writes.Load() != 0 {
		t.Fatal("预览写入或泄密", response.Code, response.Body.String())
	}
	change["resource_version"] = "2"
	response = performJSONRequest(t, router, http.MethodPatch, path+"/demo?namespace=default", change, admin)
	if response.Code != 409 || writes.Load() != 0 {
		t.Fatal("未拒绝过期修改", response.Code, response.Body.String())
	}
	change["resource_version"] = "3"
	response = performJSONRequest(t, router, http.MethodPatch, path+"/demo?namespace=default", change, admin)
	if response.Code != 200 || previews.Load() != 2 || writes.Load() != 1 || strings.Contains(response.Body.String(), "hidden-secret") {
		t.Fatal("执行未重新校验", response.Code, response.Body.String())
	}
	audit := performJSONRequest(t, router, http.MethodGet, "/api/v1/audit-logs", nil, admin)
	if !strings.Contains(audit.Body.String(), "kubernetes.helm.update") || !strings.Contains(audit.Body.String(), "helmreleases/default/demo") || strings.Contains(audit.Body.String(), "hidden-secret") {
		t.Fatal("审计异常", audit.Body.String())
	}
}
