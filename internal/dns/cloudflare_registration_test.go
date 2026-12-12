package dnsmanager

import (
	"encoding/json"
	"errors"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/libdns/cloudflare"
	"github.com/libdns/libdns"

	"edo/internal/model"
)

type cloudflareTestRecord struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Type    string `json:"type"`
	Content string `json:"content"`
	TTL     int    `json:"ttl"`
}

// 仅替换 HTTP 传输，保留真实 SDK 的相对名、TXT 引号、查询过滤与按 ID 删除逻辑。
type cloudflareTestAPI struct {
	t       *testing.T
	records map[string]cloudflareTestRecord
	writes  []string
}

func (api *cloudflareTestAPI) Do(req *http.Request) (*http.Response, error) {
	api.t.Helper()
	const zones = "/client/v4/zones"
	const records = zones + "/test-zone/dns_records"
	if req.URL.Host != "api.cloudflare.com" || req.Header.Get("Authorization") != "Bearer test-only" {
		api.t.Fatal("Cloudflare 请求目标或身份错误")
	}
	response := httptest.NewRecorder()
	response.Header().Set("Content-Type", "application/json")
	q, path := req.URL.Query(), req.URL.Path
	var result any
	count := 0
	switch {
	case req.Method == http.MethodGet && path == zones:
		if strings.TrimSuffix(q.Get("name"), ".") != "example.com" {
			api.t.Fatalf("查询了错误区域: %v", q)
		}
		result = []map[string]string{{"id": "test-zone", "name": "example.com"}}
	case req.Method == http.MethodGet && path == records:
		var rows []cloudflareTestRecord
		for _, row := range api.records {
			if q.Has("name") && row.Name != strings.TrimSuffix(q.Get("name"), ".") ||
				q.Has("type") && row.Type != q.Get("type") ||
				q.Has("content.exact") && row.Content != q.Get("content.exact") ||
				q.Has("content.contains") && !strings.Contains(row.Content, q.Get("content.contains")) {
				continue
			}
			rows = append(rows, row)
		}
		result, count = rows, len(rows)
	case req.Method == http.MethodPost && path == records:
		var row cloudflareTestRecord
		if err := json.NewDecoder(req.Body).Decode(&row); err != nil {
			api.t.Fatal(err)
		}
		row.Name = strings.TrimSuffix(libdns.AbsoluteName(row.Name, "example.com"), ".")
		if row.Type != "A" && row.Type != "TXT" || row.TTL != 300 {
			api.t.Fatalf("意外的解析记录: %+v", row)
		}
		row.ID = uuid.NewString()
		api.records[row.ID] = row
		api.writes = append(api.writes, "添加 "+row.Type)
		result = row
	case req.Method == http.MethodDelete && strings.HasPrefix(path, records+"/"):
		id := strings.TrimPrefix(path, records+"/")
		row, ok := api.records[id]
		if !ok || strings.HasPrefix(id, "external") {
			api.t.Fatalf("删除不存在或外部管理的记录: %s", id)
		}
		delete(api.records, id)
		api.writes = append(api.writes, "删除 "+row.Type)
		result = map[string]string{"id": id}
	default:
		api.t.Fatalf("不应访问此接口: %s %s", req.Method, path)
	}
	if err := json.NewEncoder(response).Encode(map[string]any{"result": result, "success": true, "errors": []any{}, "result_info": map[string]int{"page": 1, "per_page": 100, "count": count, "total_count": count}}); err != nil {
		api.t.Fatal(err)
	}
	return response.Result(), nil
}

func TestCloudflareManagedRegistration(t *testing.T) {
	ctx := t.Context()
	s, db, _ := newDNSTestService(t)
	domain := &model.DNSDomain{ID: uuid.NewString(), Name: "example.com", Account: model.DNSProviderAccount{Provider: model.DNSProviderCloudflare}}
	b := model.ApplicationDomain{ID: uuid.NewString(), ApplicationID: uuid.NewString(), DomainID: domain.ID, Name: "demo.preview.example.com", Status: "pending", Claim: uuid.NewString(), NextAttempt: time.Now().UTC()}
	if err := db.Create(&b).Error; err != nil {
		t.Fatal(err)
	}
	const ip = "192.0.2.10"
	api := &cloudflareTestAPI{t: t, records: map[string]cloudflareTestRecord{
		"external-a":   {ID: "external-a", Name: "other.preview.example.com", Type: "A", Content: ip, TTL: 300},
		"external-txt": {ID: "external-txt", Name: "_edo.other.preview.example.com", Type: "TXT", Content: `"edo-verification=external"`, TTL: 300},
	}}
	before := maps.Clone(api.records)
	cf := &cloudflare.Provider{APIToken: "test-only", HTTPClient: api}
	m := &managedRecords{service: s, binding: &b, domain: domain, provider: cf,
		marker:  libdns.TXT{Name: "_edo.demo.preview", Text: "edo-verification=" + b.ID, TTL: 5 * time.Minute},
		address: libdns.Address{Name: "demo.preview", IP: netip.MustParseAddr(ip), TTL: 5 * time.Minute},
	}
	// 即使地址内容相同，也不能接管同名外部记录。
	api.records["external-existing"] = cloudflareTestRecord{ID: "external-existing", Name: b.Name, Type: "A", Content: ip, TTL: 300}
	if err := m.ensure(ctx, false); !errors.Is(err, ErrChanged) || len(api.writes) > 0 {
		t.Fatalf("接管既有记录: %v %v", api.writes, err)
	}
	delete(api.records, "external-existing")
	if err := m.ensure(ctx, false); err != nil {
		t.Fatalf("写入并验证归属标记失败: %v", err)
	}
	if b.MarkerID == "" || b.RecordID != "" || !slices.Equal(api.writes, []string{"添加 TXT"}) {
		t.Fatalf("未完成网关配置前不应写入 A 记录: %v", api.writes)
	}
	if err := m.ensure(ctx, true); err != nil {
		t.Fatalf("发布 A 记录失败: %v", err)
	}
	var persisted model.ApplicationDomain
	if err := db.Take(&persisted, "uuid = ?", b.ID).Error; err != nil || persisted.RecordID == "" || persisted.RecordID != b.RecordID || persisted.MarkerID != b.MarkerID {
		t.Fatalf("读取持久化解析指纹失败: %v", err)
	}
	m.binding = &persisted
	if err := m.ensure(ctx, true); err != nil || len(api.writes) != 2 {
		t.Fatalf("重试重复写入解析: %v %v", api.writes, err)
	}
	var address, marker cloudflareTestRecord
	for _, row := range api.records {
		switch row.Name {
		case b.Name:
			address = row
		case "_edo." + b.Name:
			marker = row
		}
	}
	if address.Content != ip || address.Type != "A" || marker.Content != `"edo-verification=`+b.ID+`"` || marker.Type != "TXT" {
		t.Fatalf("解析值不符: %+v %+v", address, marker)
	}
	for _, row := range []cloudflareTestRecord{address, marker} {
		changed := row
		changed.TTL = 600
		api.records[row.ID] = changed
		if err := m.cleanup(ctx); !errors.Is(err, ErrChanged) || len(api.writes) != 2 {
			t.Fatalf("外部修改后仍删除解析: %s %v %v", row.Type, api.writes, err)
		}
		api.records[row.ID] = row
	}
	for range 2 {
		if err := m.cleanup(ctx); err != nil {
			t.Fatalf("释放域名失败: %v", err)
		}
	}
	if !maps.Equal(api.records, before) || !slices.Equal(api.writes, []string{"添加 TXT", "添加 A", "删除 A", "删除 TXT"}) {
		t.Fatalf("释放时未精确删除托管记录: %+v %v", api.records, api.writes)
	}
}
