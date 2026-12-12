package domainproxy

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/google/uuid"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"

	"edo/internal/database"
)

// 使用 client-go 的真实序列化路径，所有集群请求仅送到本用例的内存传输层。
type tlsClusterFixture struct {
	t                       *testing.T
	client                  *kubernetes.Clientset
	target                  SyncTarget
	scope                   database.DepartmentScope
	item                    *corev1.Secret
	denied                  string
	actions                 []string
	reads, creates, updates int
	failRead, conflict      bool
}

func (f *tlsClusterFixture) RequireResourcePermission(ctx context.Context, id, resource, ns, action string, all bool) error {
	scope, ok := database.DepartmentScopeFromContext(ctx)
	if !ok || scope != f.scope || id != f.target.ClusterID || resource != "secrets" || ns != f.target.Namespace || all {
		f.t.Fatal("权限核对范围错误")
	}
	f.actions = append(f.actions, action)
	if action == f.denied {
		return errors.New("test-credential-hidden")
	}
	return nil
}
func (f *tlsClusterFixture) Clientset(_ context.Context, id string) (*kubernetes.Clientset, error) {
	if id != f.target.ClusterID {
		f.t.Fatal("集群标识错误")
	}
	return f.client, nil
}
func (f *tlsClusterFixture) RoundTrip(req *http.Request) (*http.Response, error) {
	reply := func(status int, value any) (*http.Response, error) {
		data, err := json.Marshal(value)
		if err != nil {
			f.t.Fatal(err)
		}
		return &http.Response{StatusCode: status, Status: http.StatusText(status), Request: req, Header: http.Header{"Content-Type": []string{"application/json"}}, Body: io.NopCloser(bytes.NewReader(data))}, nil
	}
	failure := func(status int, reason metav1.StatusReason) (*http.Response, error) {
		return reply(status, metav1.Status{TypeMeta: metav1.TypeMeta{APIVersion: "v1", Kind: "Status"}, Status: "Failure", Code: int32(status), Reason: reason, Message: "test-credential-hidden"})
	}
	base := "/api/v1/namespaces/" + f.target.Namespace + "/secrets"
	if req.Method != http.MethodPost {
		base += "/" + f.target.SecretName
	}
	if req.URL.Path != base {
		f.t.Fatalf("访问了未授权资源 %s", req.URL.Path)
	}
	switch req.Method {
	case http.MethodGet:
		f.reads++
		if f.failRead {
			return failure(403, metav1.StatusReasonForbidden)
		}
		if f.item == nil {
			return failure(404, metav1.StatusReasonNotFound)
		}
		return reply(200, f.item)
	case http.MethodPost, http.MethodPut:
		var item corev1.Secret
		if err := json.NewDecoder(req.Body).Decode(&item); err != nil {
			f.t.Fatal(err)
		}
		if item.Namespace != f.target.Namespace || item.Name != f.target.SecretName || item.Type != corev1.SecretTypeTLS || len(item.Data) != 2 {
			f.t.Fatal("Secret 类型、名称或命名空间错误")
		}
		if req.Method == http.MethodPost {
			f.creates++
			if f.item != nil {
				return failure(409, metav1.StatusReasonAlreadyExists)
			}
			item.UID = types.UID(uuid.NewString())
		} else {
			f.updates++
			if f.item == nil || item.ResourceVersion != f.item.ResourceVersion || item.UID != f.item.UID {
				f.t.Fatal("未保留原始版本或资源身份")
			}
			if f.conflict {
				return failure(409, metav1.StatusReasonConflict)
			}
		}
		item.ResourceVersion = strconv.Itoa(f.updates + f.creates)
		item.APIVersion, item.Kind = "v1", "Secret"
		f.item = &item
		return reply(200, f.item)
	default:
		f.t.Fatalf("不应执行 %s", req.Method)
		return nil, nil
	}
}

func TestSyncTLSSecretAuthorizationOwnershipAndVersion(t *testing.T) {
	f := &tlsClusterFixture{t: t, scope: database.DepartmentScope{UserID: uuid.NewString(), ProjectID: uuid.NewString(), DepartmentID: uuid.NewString()}, target: SyncTarget{ID: uuid.NewString(), Kind: "kubernetes", ClusterID: uuid.NewString(), Namespace: "dev", SecretName: "gateway-tls"}}
	client, err := kubernetes.NewForConfigAndClient(&rest.Config{Host: "https://cluster.example.test", ContentConfig: rest.ContentConfig{ContentType: "application/json", AcceptContentTypes: "application/json"}, QPS: -1}, &http.Client{Transport: f})
	if err != nil {
		t.Fatal(err)
	}
	f.client = client
	ctx := database.WithDepartmentScope(t.Context(), f.scope)
	first, second := certificate(t, "*.example.test"), certificate(t, "*.example.test")
	first.AccountKey = "test-credential-hidden"
	check := func(ctx context.Context, cert *Certificate, want error, actions ...string) {
		t.Helper()
		f.actions = nil
		err := SyncCertificate(ctx, f.target, cert, nil, nil, f)
		if !errors.Is(err, want) || !slices.Equal(f.actions, actions) || err != nil && strings.Contains(err.Error(), "test-credential-hidden") {
			t.Fatalf("授权或同步结果错误: %v %v", f.actions, err)
		}
	}
	check(t.Context(), first, ErrSyncPermission)
	f.denied = "read"
	check(ctx, first, ErrSyncPermission, "read")
	if f.reads != 0 {
		t.Fatal("无读取权限时发起了集群访问")
	}
	f.denied = "create"
	check(ctx, first, ErrSyncPermission, "read", "create")
	if f.creates != 0 {
		t.Fatal("无权创建 Secret")
	}
	f.denied = ""
	check(ctx, first, nil, "read", "create")
	if f.creates != 1 || string(f.item.Data["tls.crt"]) != first.CertPEM || string(f.item.Data["tls.key"]) != first.KeyPEM {
		t.Fatal("没有正确保存证书内容")
	}
	f.item.Annotations["operator-note"] = "preserve"
	check(ctx, first, nil, "read", "update")
	f.denied = "update"
	check(ctx, second, ErrSyncPermission, "read", "update")
	if f.updates != 0 {
		t.Fatal("重复同步或授权不足时发生了写入")
	}
	f.denied = ""
	f.conflict = true
	check(ctx, second, ErrSyncConflict, "read", "update")
	if f.creates != 1 || f.updates != 1 || string(f.item.Data["tls.crt"]) != first.CertPEM {
		t.Fatal("版本冲突后不应重建或覆盖")
	}
	f.conflict = false
	check(ctx, second, nil, "read", "update")
	if f.creates != 1 || f.updates != 2 || f.item.Annotations["operator-note"] != "preserve" || string(f.item.Data["tls.crt"]) != second.CertPEM {
		t.Fatal("更新未保留原有元数据")
	}
	f.failRead = true
	check(ctx, first, ErrSyncPermission, "read")
	f.failRead = false
	for _, change := range []func(*corev1.Secret){
		func(v *corev1.Secret) { v.Labels["edo.dev/project"] = uuid.NewString() },
		func(v *corev1.Secret) { v.Labels["edo.dev/certificate-target"] = uuid.NewString() },
		func(v *corev1.Secret) { v.Labels["edo.dev/cluster"] = uuid.NewString() },
		func(v *corev1.Secret) { v.Type = corev1.SecretTypeOpaque },
		func(v *corev1.Secret) { v.Data["tls.key"] = []byte("external") },
		func(v *corev1.Secret) { v.Data["other"] = []byte("external") },
		func(v *corev1.Secret) { v.Namespace = "other" },
	} {
		saved := f.item.DeepCopy()
		change(f.item)
		check(ctx, first, ErrSyncConflict, "read")
		f.item = saved
	}
	if f.creates != 1 || f.updates != 2 {
		t.Fatal("已失联或归属发生改变的目标被修改")
	}
}
